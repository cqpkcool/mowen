package workflow

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

// panicRunner 前 panicCalls 次调用当场 panic，之后回 ok —— 用于「崩一次、下一轮照常」这类断言。
type panicRunner struct {
	mu         sync.Mutex
	calls      int
	panicCalls int
}

func (r *panicRunner) RunWorkflow(_ context.Context, wf *Workflow, _ string) (string, string) {
	r.mu.Lock()
	r.calls++
	n := r.calls
	r.mu.Unlock()
	if n <= r.panicCalls {
		panic("简历定制阶段炸了")
	}
	return RunOK, "stub-ok-after-panic"
}

// valuePanicRunner 只 panic 一个非字符串值（error）：验兜底取文本时不会二次 panic。
type valuePanicRunner struct{ err error }

func (r *valuePanicRunner) RunWorkflow(context.Context, *Workflow, string) (string, string) {
	panic(r.err)
}

// recovered 跑 fn 并回传 panic 值（nil = 没崩）。
// 用它是为了直接断言「panic 有没有冒到 Execute 外面」这种形状，而不是靠测试进程当场死。
func recovered(fn func()) (v any) {
	defer func() { v = recover() }()
	fn()
	return nil
}

// TestExecutor_ExecuteAbsorbsRunnerPanic 执行体当场 panic 必须被 Execute 收成一条 failed 结果。
//
// 两层判据：① Execute 不许把 panic 冒给调用方（冒出去就意味着无任值守的一轮把整个服务带走——
// 聊天会话、托盘、别的工作流全没，且界面上一条记录都不留）；
// ② 结果要点名「崩溃」与 panic 文本，否则用户在运行记录里只看到一句失败，分不清是站点挂了还是我们崩了。
func TestExecutor_ExecuteAbsorbsRunnerPanic(t *testing.T) {
	exec := NewExecutor(&panicRunner{panicCalls: 99})
	wf := &Workflow{ID: "wf_p", Name: "自动投简历"}

	if escaped := recovered(func() { exec.Execute(wf, "auto") }); escaped != nil {
		t.Fatalf("Execute 把 panic 冒给了调用方：%v", escaped)
	}
	res := exec.Execute(wf, "auto")
	if res.Status != RunFailed {
		t.Fatalf("panic 应归一成 failed，实得 %s", res.Status)
	}
	if !strings.Contains(res.Summary, "崩溃") || !strings.Contains(res.Summary, "简历定制阶段炸了") {
		t.Fatalf("失败摘要必须点名崩溃与 panic 文本：%s", res.Summary)
	}
}

// TestExecutor_AliveAfterOnePanic recover 不许把执行器弄成一次性的：崩过一轮后下一轮照常跑。
func TestExecutor_AliveAfterOnePanic(t *testing.T) {
	exec := NewExecutor(&panicRunner{panicCalls: 1})
	wf := &Workflow{ID: "wf_a", Name: "自动投简历"}
	if res := exec.Execute(wf, "auto"); res.Status != RunFailed {
		t.Fatalf("第一轮应记为 failed，实得 %s", res.Status)
	}
	res2 := exec.Execute(wf, "auto")
	if res2.Status != RunOK || res2.Summary != "stub-ok-after-panic" {
		t.Fatalf("崩过一次之后执行器应照常工作，实得 %s / %s", res2.Status, res2.Summary)
	}
}

// TestExecutor_ExecuteAbsorbsNonStringPanic panic 值未必是字符串（这里是一条 error）：
// 兜底取文本若写成 .(string)，就会崩在兜底里，比原来更糟。
func TestExecutor_ExecuteAbsorbsNonStringPanic(t *testing.T) {
	exec := NewExecutor(&valuePanicRunner{err: errors.New("看板返回了没见过的形状")})
	wf := &Workflow{ID: "wf_v", Name: "自动投简历"}
	if escaped := recovered(func() { exec.Execute(wf, "auto") }); escaped != nil {
		t.Fatalf("非字符串 panic 没被兜住：%v", escaped)
	}
	res := exec.Execute(wf, "auto")
	if res.Status != RunFailed || !strings.Contains(res.Summary, "看板返回了没见过的形状") {
		t.Fatalf("非字符串 panic 也要点名原因：%s / %s", res.Status, res.Summary)
	}
}

// TestScheduler_PanickingRunStillRecordsAndReschedules 无任值守的三条硬要求，一次崩轮全验：
// 崩了要留记录（否则「运行记录」空着像没跑，用户手动再点一次就把同一批职位投两遍）、
// 在飞位要释放（漏了这条，这条工作流从此每轮都记「上一轮仍在运行」）、
// next_run_at 要照常往后推（不推的话每次 tick 立刻再崩一次，把执行记录刷满）。
func TestScheduler_PanickingRunStillRecordsAndReschedules(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "自动投简历", Enabled: true, Trigger: TriggerAuto, IntervalSec: 3600,
		Graph: WorkflowGraph{Nodes: []GraphNode{{ID: "n1", Type: NodeStart, Name: "开始", Config: map[string]any{}}}}}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	sched := NewScheduler(s, NewExecutor(&panicRunner{panicCalls: 1}))
	before := time.Now().UnixMilli()
	if err := sched.RunNow(w.ID); err != nil {
		t.Fatalf("RunNow: %v", err)
	}

	waitRuns(t, s, w.ID, 1)
	runs, _ := s.ListRuns(w.ID, 20)
	if runs[0].Status != RunFailed || !strings.Contains(runs[0].Summary, "简历定制阶段炸了") {
		t.Fatalf("执行记录应为点名崩溃的 failed：%+v", runs[0])
	}

	got, err := s.Get(w.ID)
	if err != nil || got == nil {
		t.Fatalf("Get: err=%v got=%v", err, got)
	}
	if got.NextRunAt <= before {
		t.Fatalf("崩掉的那一轮必须照常推进下次触发（否则每 15s 再崩一次），实得 next_run_at=%d now=%d", got.NextRunAt, before)
	}

	// 在飞位已释放：再手动跑一次要真的执行（回 ok 那条 stub），而不是记「上一轮仍在运行」。
	if err := sched.RunNow(w.ID); err != nil {
		t.Fatalf("RunNow 第二次: %v", err)
	}
	waitRuns(t, s, w.ID, 2)
	// 两条记录同毫秒时 ListRuns 的 DESC 无 tie-break，故按内容判而不按下标：
	// 「上一轮仍在运行」一旦出现就是 inflight 泄漏的铁证。
	runs, _ = s.ListRuns(w.ID, 20)
	var okCount, stuckCount int
	for _, r := range runs {
		if r.Status == RunOK {
			okCount++
		}
		if strings.Contains(r.Summary, "上一轮仍在运行") {
			stuckCount++
		}
	}
	if stuckCount > 0 {
		t.Fatalf("崩掉的那一轮没释放在飞位，后续触发全被记成跳过：%+v", runs)
	}
	if okCount != 1 {
		t.Fatalf("第二轮应正常执行并留下一条 ok，实得 %d 条（共 %d 条记录）", okCount, len(runs))
	}
}
