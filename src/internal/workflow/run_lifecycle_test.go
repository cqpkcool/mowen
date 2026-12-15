package workflow

import (
	"strings"
	"sync"
	"testing"
	"time"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// 执行台账的在飞句柄：状态闭环最核心的一条不变量是「派发成功不写 ok，
// agentloop 的终态才决定 workflow_runs.status」。下面这组单测把映射、竞态、
// 会话隔离、中断互斥逐条钉住——它们都在纯函数层，不需要起引擎。

func TestMapLoopRunStatusCoversEveryEngineTerminalState(t *testing.T) {
	cases := []struct {
		loop string
		want string
		hint string
	}{
		{loopdao.LoopStatusDone, RunOK, "执行完成"},
		{loopdao.LoopStatusError, RunFailed, "执行失败"},
		{loopdao.LoopStatusAborted, RunAborted, "已被终止"},
		{loopdao.LoopStatusLimit, RunLimit, "运行超限"},
		{"running", RunFailed, "未识别"},
	}
	for _, c := range cases {
		got, note := mapLoopRunStatus(c.loop)
		if got != c.want || !strings.Contains(note, c.hint) {
			t.Fatalf("agentloop 终态 %q → (%s,%s)，期望 (%s, 含 %s)", c.loop, got, note, c.want, c.hint)
		}
	}
}

func TestRunProgress_FinishMapsRealResultAndNeverLooksLikeDispatch(t *testing.T) {
	p := newRunProgress()
	p.attach("lr-1", "已按 5 个节点回放")
	if !p.IsAsync() || p.LoopRunID() != "lr-1" {
		t.Fatal("派发后句柄应处于在飞态并记住 agentloop run id")
	}
	time.Sleep(2 * time.Millisecond) // 让耗时不是 0，验证 DurationMs 取的是真实执行时长
	p.finish(&loopdao.LoopRun{ID: "lr-1", Status: loopdao.LoopStatusError, ErrorMsg: "模型 401 未授权"})
	if p.IsAsync() {
		t.Fatal("收到 OnComplete 后不能还停在在飞态")
	}
	status, summary, dur, finishedAt := p.Snapshot()
	if status != RunFailed {
		t.Fatalf("模型失败必须记 failed，实得 %s（旧实现一律 ok）", status)
	}
	if !strings.Contains(summary, "模型 401 未授权") || !strings.Contains(summary, "已按 5 个节点回放") {
		t.Fatalf("摘要要同时留住派发内容与实际病因：%s", summary)
	}
	if dur < 1 || finishedAt == 0 {
		t.Fatalf("耗时/收尾时刻没落库：dur=%d finishedAt=%d", dur, finishedAt)
	}
	select {
	case <-p.Done():
	default:
		t.Fatal("Done 通道没关，drain 会永远等下去")
	}
}

func TestRunProgress_SetCompletionAfterFinishStillRunsExactlyOnce(t *testing.T) {
	// 极快的 run 会在调度器注册收尾回调之前就 finish；不补跑的话台账永远停在「派发中」。
	p := newRunProgress()
	p.attach("lr-2", "派发")
	p.finish(&loopdao.LoopRun{ID: "lr-2", Status: loopdao.LoopStatusDone})
	var mu sync.Mutex
	calls := 0
	p.SetCompletion(func(*RunProgress) {
		mu.Lock()
		calls++
		mu.Unlock()
	})
	mu.Lock()
	defer mu.Unlock()
	if calls != 1 {
		t.Fatalf("收尾回调应恰好补跑一次，实得 %d", calls)
	}
}

func TestRunProgress_OnCompleteBeforeAttachKeepsDispatchSummary(t *testing.T) {
	// 引擎 goroutine 可能在 RunForWorkerAsync 返回（attach）之前就回调 OnComplete。
	// beginDispatch 提前把基础摘要放好；即便旧调用点没来得及调它，迟到的 attach
	// 也必须把这句补回终态摘要，且不能把已完成的句柄改回「在飞」。
	p := newRunProgress()
	p.finish(&loopdao.LoopRun{ID: "lr-late", Status: loopdao.LoopStatusDone, LastOutput: "DONE"})
	p.attach("lr-late", "已按 5 个节点回放")
	status, summary, _, _ := p.Snapshot()
	if status != RunOK || p.IsAsync() {
		t.Fatalf("迟到的 attach 不许把终态改回在飞：status=%s async=%v", status, p.IsAsync())
	}
	if !strings.Contains(summary, "已按 5 个节点回放") || !strings.Contains(summary, "执行完成") {
		t.Fatalf("终态摘要缺了派发内容或真实结果：%s", summary)
	}
	if p.LoopRunID() != "lr-late" {
		t.Fatalf("迟到的 attach 没接住 agentloop run id：%q", p.LoopRunID())
	}
}

func TestRunProgress_MarkInterruptedWinsOverLateOnComplete(t *testing.T) {
	p := newRunProgress()
	p.attach("lr-3", "派发")
	p.markInterrupted("服务关停，这一轮没等到执行结果")
	p.finish(&loopdao.LoopRun{ID: "lr-3", Status: loopdao.LoopStatusDone})
	status, summary, _, _ := p.Snapshot()
	if status != RunInterrupted || !strings.Contains(summary, "服务关停") {
		t.Fatalf("迟到的 OnComplete 不许把已中断的一行改回成功：%s / %s", status, summary)
	}
}

func TestRunProgress_SessionKeyIsPerRound(t *testing.T) {
	a, b := newRunProgress(), newRunProgress()
	if a.SessionKey("wf_1") == b.SessionKey("wf_1") {
		t.Fatal("两轮复用了同一个会话：第 N 轮会带着前 N-1 轮的问答与工具轨迹起手")
	}
	if !strings.HasPrefix(a.SessionKey("wf_1"), "wf-wf_1-") {
		t.Fatalf("会话键形状不对：%s", a.SessionKey("wf_1"))
	}
}

func TestRunProgress_SnapshotOfNilIsInterrupted(t *testing.T) {
	status, _, _, _ := (*RunProgress)(nil).Snapshot()
	if status != RunInterrupted {
		t.Fatalf("nil 句柄应安全降级成中断，实得 %s", status)
	}
}

// 终态钩子是追加语义：调度器随后 SetCompletion 覆盖业务回调，也不许把 ctx 释放顶掉。
// 否则后台流水线会一直占着那个 WithTimeout 直到 30 分钟自动到期。
func TestRunProgress_OnFinishHooksSurviveSetCompletion(t *testing.T) {
	p := newRunProgress()
	a, b := 0, 0
	p.OnFinish(func() { a++ })
	p.OnFinish(func() { b++ })
	p.SetCompletion(func(*RunProgress) {})
	p.finish(&loopdao.LoopRun{ID: "lr-hooks", Status: loopdao.LoopStatusDone})
	if a != 1 || b != 1 {
		t.Fatalf("两个终态钩子必须各跑一次，实得 a=%d b=%d", a, b)
	}
	// 已经收敛的句柄再挂钩子必须当场执行，不能挂到永不 finish 的地方。
	c := 0
	p.OnFinish(func() { c++ })
	if c != 1 {
		t.Fatalf("已完成句柄上的钩子没立刻跑：c=%d", c)
	}
	p.markInterrupted("迟到的中断")
	if a != 1 || b != 1 {
		t.Fatalf("终态钩子不许重复执行，实得 a=%d b=%d", a, b)
	}
}

// 关停 / 超时收成 interrupted 时也必须释放 ctx，否则后台流水线会脱离服务继续调工具与模型。
func TestRunProgress_MarkInterruptedRunsFinishHooks(t *testing.T) {
	p := newRunProgress()
	n := 0
	p.OnFinish(func() { n++ })
	p.markInterrupted("服务关停，这一轮没等到执行结果")
	if n != 1 {
		t.Fatalf("中断路径没跑终态钩子：n=%d", n)
	}
}
