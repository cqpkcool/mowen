package workflow

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

// stubRunner 记录被执行的工作流与次数，满足 workflow.Runner 接口。
type stubRunner struct {
	mu       sync.Mutex
	calls    int
	lastWfID string
	delay    time.Duration
}

func (r *stubRunner) RunWorkflow(_ context.Context, wf *Workflow, _ string) (string, string) {
	if r.delay > 0 {
		time.Sleep(r.delay)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.lastWfID = wf.ID
	return RunOK, "stub-ok"
}

// TestScheduler_RunNowRecordsRun 手动运行一条工作流：执行记录、收尾回填、下次触发点各钉一条。
//
// 夹具自建（内置工作流已在 2026-11-04 整族删除，播种入口随之消失）。
func TestScheduler_RunNowRecordsRun(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "自动投简历", Enabled: true, Trigger: TriggerAuto, IntervalSec: 3600}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	stub := &stubRunner{delay: 20 * time.Millisecond}
	exec := NewExecutor(stub)
	sched := NewScheduler(s, exec)

	// 立即运行这一条。
	if err := sched.RunNow(w.ID); err != nil {
		t.Fatalf("RunNow: %v", err)
	}
	// 等异步 goroutine 收尾。
	deadline := time.Now().Add(2 * time.Second)
	for {
		runs, _ := s.ListRuns(w.ID, 10)
		if len(runs) >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("RunNow 未写入执行记录")
		}
		time.Sleep(20 * time.Millisecond)
	}
	runs, _ := s.ListRuns(w.ID, 10)
	if runs[0].Status != RunOK || runs[0].TriggerReason != "manual" {
		t.Fatalf("执行记录不符: %+v", runs[0])
	}
	if runs[0].DurationMs < 15 {
		t.Fatalf("执行耗时未落库（DurationMs=%d）", runs[0].DurationMs)
	}
	wf, _ := s.Get(w.ID)
	if wf.LastStatus != RunOK {
		t.Fatalf("lastStatus 未回填: %+v", wf)
	}
	// 自动工作流的 next_run_at 必须从「本轮结束」往后推（否则跑得比间隔久会立刻再跑）。
	if wf.NextRunAt < time.Now().Add(3500*time.Second).UnixMilli() {
		t.Fatalf("next_run_at 未按完成时刻 + 间隔推算：%d", wf.NextRunAt)
	}
}

// TestScheduler_TickFiresAuto 到点的自动工作流必须被 tick 派发，且记录写成 auto 触发。
func TestScheduler_TickFiresAuto(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "自动投简历", Enabled: true, Trigger: TriggerAuto, IntervalSec: 60} // 间隔足够大，避免与下方手工置过去时间冲突
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	// 把下次触发设为过去，使 tick 立即触发（确定性，不依赖定时器时序）。
	if err := s.SetNextRunAt(w.ID, time.Now().Add(-time.Second).UnixMilli()); err != nil {
		t.Fatalf("SetNextRunAt: %v", err)
	}

	stub := &stubRunner{}
	exec := NewExecutor(stub)
	sched := NewScheduler(s, exec)
	sched.tick() // 同包可直接驱动一次扫描（不启定时器，避免 15s 真实 tick 时序抖动）。
	// 等待 fire 的异步 goroutine 收尾。
	deadline := time.Now().Add(2 * time.Second)
	for {
		runs, _ := s.ListRuns(w.ID, 50)
		if len(runs) >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("tick 未触发自动工作流")
		}
		time.Sleep(20 * time.Millisecond)
	}
	runs, _ := s.ListRuns(w.ID, 50)
	if runs[0].TriggerReason != "auto" || runs[0].Status != RunOK {
		t.Fatalf("自动触发记录不符: %+v", runs[0])
	}
}

// 保存/启停后只重算被改的那一条：间隔从 1 小时改成 60 秒要立刻生效，
// 改回 manual 要把残留的下次触发点清掉（否则停用的工作流看上去仍在倒计时）。
func TestScheduler_RefreshOneAppliesEditedInterval(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "改间隔", Enabled: true, Trigger: TriggerAuto, IntervalSec: 3600}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	sched := NewScheduler(s, NewExecutor(&stubRunner{}))
	sched.RefreshOne(w.ID)
	first, _ := s.Get(w.ID)
	if first.NextRunAt < time.Now().Add(3500*time.Second).UnixMilli() {
		t.Fatalf("首次重算未按 1 小时档：next=%d", first.NextRunAt)
	}

	first.IntervalSec = 60
	if err := s.Save(first); err != nil {
		t.Fatalf("Save#2: %v", err)
	}
	sched.RefreshOne(w.ID)
	second, _ := s.Get(w.ID)
	delta := second.NextRunAt - time.Now().UnixMilli()
	if delta <= 0 || delta > 70_000 {
		t.Fatalf("改间隔后仍按旧触发点等待：delta=%dms（应为约 60s）", delta)
	}

	second.Trigger = TriggerManual
	if err := s.Save(second); err != nil {
		t.Fatalf("Save#3: %v", err)
	}
	sched.RefreshOne(w.ID)
	final, _ := s.Get(w.ID)
	if final.NextRunAt != 0 {
		t.Fatalf("改回 manual 后残留下次触发点：%d", final.NextRunAt)
	}
}

// cron 优先于 interval：填了 cron 就按日历点排下一次（整分、命中表达式），
// 而不是按间隔从 now 往后推；存量库里的坏表达式退回 interval，不让整条工作流停摆。
func TestScheduler_CronDrivesNextTrigger(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "按 cron 跑", Enabled: true, Trigger: TriggerAuto, Cron: "*/5 * * * *", IntervalSec: 3600}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	sched := NewScheduler(s, NewExecutor(&stubRunner{}))
	sched.RefreshOne(w.ID)

	got, _ := s.Get(w.ID)
	next := time.UnixMilli(got.NextRunAt)
	if next.Minute()%5 != 0 || next.Second() != 0 {
		t.Fatalf("cron 下次触发不是整分命中时刻：%v", next)
	}
	if d := time.Until(next); d <= 0 || d > 5*time.Minute {
		t.Fatalf("cron 下次触发不在未来 5 分钟内：delta=%v", d)
	}

	got.Cron = "not-a-cron"
	got.IntervalSec = 60
	if err := s.Save(got); err != nil {
		t.Fatalf("Save#2: %v", err)
	}
	sched.RefreshOne(w.ID)
	fallback, _ := s.Get(w.ID)
	delta := fallback.NextRunAt - time.Now().UnixMilli()
	if delta <= 0 || delta > 70_000 {
		t.Fatalf("非法 cron 未退回 interval：delta=%dms", delta)
	}
}

// 停止过的调度器必须能再起来：Stop 关掉的通道若被下一次 Start 复用，新的 loop goroutine
// 一进去就选中 <-stop 立刻返回——Start 回来说「已启动」，实际一次都不扫（重启调度器时整模块静默）。
func TestScheduler_RestartActuallyTicksAgain(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "重启还要跑", Enabled: true, Trigger: TriggerAuto, IntervalSec: 1}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	stub := &stubRunner{}
	sched := NewScheduler(s, NewExecutor(stub))

	sched.Start(20 * time.Millisecond)
	first := sched.stop // 记住第一次 Start 用的通道，Stop 之后要能认出它已关闭
	waitRuns(t, s, w.ID, 1)
	sched.Stop()
	select {
	case <-first:
	default:
		t.Fatal("Stop 之后旧通道必须处于关闭态，否则上一轮的 loop 永远不会退出")
	}
	// 重启：这条 loop 必须真的在扫——只比通道身份不算证据，要看得见第二次触发。
	sched.Start(20 * time.Millisecond)
	waitRuns(t, s, w.ID, 2)
	sched.Stop()

	stub.mu.Lock()
	defer stub.mu.Unlock()
	if stub.calls < 2 {
		t.Fatalf("重启后至少再触发一次，实得 calls=%d", stub.calls)
	}
}

// waitRuns 等到该工作流的执行记录数达到 want；超时即失败（不靠 sleep 猜时序）。
func waitRuns(t *testing.T, s *Store, wfID string, want int) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for {
		runs, _ := s.ListRuns(wfID, 50)
		if len(runs) >= want {
			return
		}
		if time.Now().After(deadline) {
			runs, _ := s.ListRuns(wfID, 50)
			t.Fatalf("等到第 %d 次执行记录超时，实得 %d 条", want, len(runs))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestScheduler_RunNowUnknownID 手动运行未知 id 要回点名错误，而不是 (nil, nil)：
// HTTP 层拿到 nil 只会回 200，界面上按钮转一圈什么也没发生，读起来像「这一轮跑完了」。
func TestScheduler_RunNowUnknownID(t *testing.T) {
	s := newTestStore(t)
	sched := NewScheduler(s, NewExecutor(&stubRunner{}))
	if err := sched.RunNow("wf_missing"); !errors.Is(err, ErrWorkflowNotFound) {
		t.Fatalf("未知 id 应回 ErrWorkflowNotFound，实得 %v", err)
	}
}
