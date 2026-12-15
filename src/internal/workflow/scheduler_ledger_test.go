package workflow

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// lifecycleRunner 模拟「真派发」：接住 ctx 上的在飞句柄、登记 loopRunId、回 dispatched，
// 但不立刻完成——真正的完成由测试在任意时刻手动触发（模拟 agentloop 的 OnComplete）。
type lifecycleRunner struct {
	mu    sync.Mutex
	p     *RunProgress
	calls int
}

func (r *lifecycleRunner) RunWorkflow(ctx context.Context, _ *Workflow, _ string) (string, string) {
	p := RunProgressFrom(ctx)
	r.mu.Lock()
	r.p, r.calls = p, r.calls+1
	r.mu.Unlock()
	if p == nil {
		return RunFailed, "执行体没拿到在飞句柄"
	}
	p.attach("lr-ledger", "已按固化图派发")
	return RunDispatched, "已按固化图派发；等 agentloop 跑完才知道结果"
}

func (r *lifecycleRunner) progress() *RunProgress {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.p
}

func (r *lifecycleRunner) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func waitForRun(t *testing.T, s *Store, wfID string, pred func(Run) bool) Run {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for {
		rows, err := s.ListRuns(wfID, 10)
		// 扫全部而不是只看 rows[0]：并发策略会另写一条 skipped 记录，它可能排在最前。
		if err == nil {
			for _, r := range rows {
				if pred(r) {
					return r
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("没等到预期的执行台账；最后读到 %+v", rows)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestScheduler_DispatchedRowIsNotASuccess 全模块最贵的一条不变量：
// 派发成功只写 dispatched，模型失败后台账必须变成 failed 并带上病因。
func TestScheduler_DispatchedRowIsNotASuccess(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "回放", Enabled: true, Trigger: TriggerAuto, IntervalSec: 3600}
	if err := s.Save(w); err != nil {
		t.Fatal(err)
	}
	runner := &lifecycleRunner{}
	sched := NewScheduler(s, NewExecutor(runner))
	if err := sched.RunNow(w.ID); err != nil {
		t.Fatalf("RunNow: %v", err)
	}
	row := waitForRun(t, s, w.ID, func(r Run) bool { return r.Phase == PhaseDispatched })
	if row.Status != RunDispatched || row.LoopRunID != "lr-ledger" || row.FinishedAt != 0 {
		t.Fatalf("派发后应只写「在飞」，实得 %+v", row)
	}
	wf, _ := s.Get(w.ID)
	if wf.LastStatus == RunOK {
		t.Fatal("派发返回那几毫秒就把 last_status 写成 ok —— 旧版正是这么假报成功的")
	}
	if err := sched.RunNow(w.ID); err != ErrWorkflowInFlight {
		t.Fatalf("上一轮真在飞时手动运行应回 ErrWorkflowInFlight，实得 %v", err)
	}

	runner.progress().finish(&loopdao.LoopRun{
		ID: "lr-ledger", Status: loopdao.LoopStatusError, ErrorMsg: "模型 401 未授权",
	})
	final := waitForRun(t, s, w.ID, func(r Run) bool {
		return r.Phase == PhaseFinal && r.LoopRunID == "lr-ledger"
	})
	if final.Status != RunFailed || final.LoopRunID != "lr-ledger" || final.FinishedAt == 0 {
		t.Fatalf("模型失败后台账没收成 failed：%+v", final)
	}
	if final.DurationMs < 0 || !containsText(final.Summary, "模型 401 未授权") {
		t.Fatalf("摘要没带上真实病因 / 耗时不对：%+v", final)
	}
	wf, _ = s.Get(w.ID)
	if wf.LastStatus != RunFailed || !containsText(wf.LastSummary, "401") {
		t.Fatalf("last_status/last_summary 没跟着终态走：%+v", wf)
	}
	if wf.NextRunAt < time.Now().Add(3500*time.Second).UnixMilli() {
		t.Fatalf("next_run_at 不是从「本轮跑完」往后推（追赶风暴会回来）：%d", wf.NextRunAt)
	}
	// inflight 必须一直占到收尾才释放，收尾后要能再跑一轮。
	if err := sched.RunNow(w.ID); err != nil {
		t.Fatalf("收尾后 inflight 没释放：%v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for runner.callCount() < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if runner.callCount() != 2 {
		t.Fatalf("应恰好真派发两次，实得 %d", runner.callCount())
	}
}

// fastFinishRunner 复刻真机上「引擎比调度器还快」的一轮：派发返回前 OnComplete 已回调。
// 假模型 / 缓存命中 / 一次都不用迭代就到 end 时这一档很常见。
type fastFinishRunner struct{}

func (r *fastFinishRunner) RunWorkflow(ctx context.Context, _ *Workflow, _ string) (string, string) {
	p := RunProgressFrom(ctx)
	if p == nil {
		return RunFailed, "执行体没拿到在飞句柄"
	}
	p.beginDispatch("已按固化图派发")
	p.attach("lr-fast", "已按固化图派发")
	p.finish(&loopdao.LoopRun{ID: "lr-fast", Status: loopdao.LoopStatusDone, LastOutput: "DONE"})
	return RunDispatched, "已派发，等 agentloop 跑完才知道结果"
}

// TestScheduler_FastFinishDoesNotLeaveAZombieDispatchedRow 极快的一轮也必须收成真终态。
//
// 旧实现用 IsAsync()（dispatched && !finished）判分支：finish 先跑就走同步收尾，
// 把 RunDispatched 直接写进 phase=final 的行。FinishRun 只收 phase=dispatched，
// 于是这行永远不会再变，last_status 也写成 dispatched，界面一直显示「派发中」。
func TestScheduler_FastFinishDoesNotLeaveAZombieDispatchedRow(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "极快回放", Enabled: true, Trigger: TriggerManual}
	if err := s.Save(w); err != nil {
		t.Fatal(err)
	}
	sched := NewScheduler(s, NewExecutor(&fastFinishRunner{}))
	if err := sched.RunNow(w.ID); err != nil {
		t.Fatalf("RunNow: %v", err)
	}
	final := waitForRun(t, s, w.ID, func(r Run) bool {
		return r.Phase == PhaseFinal && r.LoopRunID == "lr-fast"
	})
	if final.Status != RunOK || final.FinishedAt == 0 {
		t.Fatalf("已经跑完的一轮被写成了非终态：%+v", final)
	}
	if !containsText(final.Summary, "agentloop 终态 done") || !containsText(final.Summary, "已按固化图派发") {
		t.Fatalf("终态摘要丢了派发内容或真实终态：%s", final.Summary)
	}
	wf, _ := s.Get(w.ID)
	if wf.LastStatus != RunOK {
		t.Fatalf("last_status 没跟着真终态走，实得 %q", wf.LastStatus)
	}
	// inflight 必须由 completeRun 释放，否则这条工作流从此点「立即运行」一直回 409。
	if err := sched.RunNow(w.ID); err != nil {
		t.Fatalf("极快的一轮收尾后 inflight 没释放：%v", err)
	}
}

// TestScheduler_StopDrainsInFlight 关停不再让在飞那一轮凭空消失。
func TestScheduler_StopDrainsInFlight(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "关停", Enabled: true, Trigger: TriggerAuto, IntervalSec: 3600}
	if err := s.Save(w); err != nil {
		t.Fatal(err)
	}
	sched := NewScheduler(s, NewExecutor(&lifecycleRunner{}))
	sched.Start(50 * time.Millisecond)
	if err := sched.RunNow(w.ID); err != nil {
		t.Fatal(err)
	}
	waitForRun(t, s, w.ID, func(r Run) bool { return r.Phase == PhaseDispatched })
	// 等调度器把句柄登记进 active（它排在 AddRun 之后）。
	deadline := time.Now().Add(2 * time.Second)
	for {
		sched.mu.Lock()
		ready := sched.active[w.ID] != nil
		sched.mu.Unlock()
		if ready {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("句柄没登记进 active，Stop 的 drain 无从触发")
		}
		time.Sleep(10 * time.Millisecond)
	}
	sched.Stop()
	row := waitForRun(t, s, w.ID, func(r Run) bool { return r.Phase == PhaseFinal })
	if row.Status != RunInterrupted || !containsText(row.Summary, "服务关停") {
		t.Fatalf("关停时应把在飞行收成 interrupted 并点名原因，实得 %+v", row)
	}
}

func containsText(s, sub string) bool { return strings.Contains(s, sub) }
