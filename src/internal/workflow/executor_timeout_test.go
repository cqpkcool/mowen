package workflow

// 执行体超时这一族：一轮执行必须有天花板。
//
// 后果不是「这一轮慢」，而是 Scheduler.inflight 里那个名额永远不收回——这条工作流从此不再自动
// 触发，界面上连「上一轮还在跑」都不说（那条跳过记录属于在飞轮次，卡死的这轮既不结束也不产出记录）。
// 真实引擎里挂住的通常是 Playwright 起的 node 子进程。

import (
	"context"
	"strings"
	"testing"
	"time"
)

// slowRunner 睡到 delay 才回，且无论 ctx 有没有被取消都回 ok（模拟「执行体自己没察觉超时」）。
type slowRunner struct{ delay time.Duration }

func (r *slowRunner) RunWorkflow(_ context.Context, wf *Workflow, _ string) (string, string) {
	time.Sleep(r.delay)
	return RunOK, "跑完了"
}

// deadlineProbeRunner 只回答一个问题：交给执行体的 ctx 有没有带截止时间。
type deadlineProbeRunner struct{ hadDeadline bool }

func (r *deadlineProbeRunner) RunWorkflow(ctx context.Context, wf *Workflow, _ string) (string, string) {
	_, ok := ctx.Deadline()
	r.hadDeadline = ok
	return RunOK, "ok"
}

// withTimeout 把包级时限压到毫秒级并在用例结束后还原（单测不陪跑半小时）。
func withTimeout(t *testing.T, d time.Duration) {
	t.Helper()
	saved := workflowRunTimeout
	workflowRunTimeout = d
	t.Cleanup(func() { workflowRunTimeout = saved })
}

func TestExecutor_GivesRunnerDeadlineCtx(t *testing.T) {
	withTimeout(t, time.Hour)
	probe := &deadlineProbeRunner{}
	res := NewExecutor(probe).Execute(&Workflow{ID: "w1", Name: "带时限"}, "manual")
	if !probe.hadDeadline {
		t.Fatal("执行体的 ctx 必须带截止时间，否则挂住的子进程没人收")
	}
	if res.Status != RunOK {
		t.Fatalf("远未超时的一轮应保持 ok，实得 %+v", res)
	}
}

// TestExecutor_ObliviousRunnerIsNotRecordedOK 执行体跑过时限却照样回 ok 时，这一轮必须记成失败：
// 被切断的那一轮结果不完整，写成 ok 就等于宣称「这一轮投递跑完了」。
func TestExecutor_ObliviousRunnerIsNotRecordedOK(t *testing.T) {
	withTimeout(t, 30*time.Millisecond)
	res := NewExecutor(&slowRunner{delay: 120 * time.Millisecond}).Execute(&Workflow{ID: "w1", Name: "挂住的一轮"}, "auto")
	if res.Status != RunFailed {
		t.Fatalf("超时的轮次不许记成 ok：%+v", res)
	}
	if !strings.Contains(res.Summary, "被切断") {
		t.Fatalf("摘要要点名是被时限切断的：%q", res.Summary)
	}
}
