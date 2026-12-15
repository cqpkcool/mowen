package workflow

// 「提炼生成时试跑一次」的执行侧回归。
//
// 试跑必须等到后台真跑完才回话（不能把「已派发」当成功），且不许写台账；
// 挂住的一轮要有天花板，超时顺手把后台 ctx 掐掉。

import (
	"strings"
	"testing"
	"time"
)

func TestExecutor_VerifyWaitsForRealTerminalState(t *testing.T) {
	probe := &ctxProbePipelineExec{
		started: make(chan struct{}), release: make(chan struct{}),
	}
	runner := NewApplyPilotRunner(ApplyPilotRunnerDeps{Pipeline: probe, Log: testLogger{}})
	wf := pipelineWorkflowForTest(t)
	type outcome struct{ status, summary string }
	done := make(chan outcome, 1)
	go func() {
		st, sum := NewExecutor(runner).Verify(wf, "新需求")
		done <- outcome{st, sum}
	}()
	select {
	case <-probe.started:
	case <-time.After(2 * time.Second):
		close(probe.release)
		t.Fatal("试跑根本没起第一步")
	}
	// 闸门还关着：Verify 必须挂在等终态上，绝不能拿「派发成功」充数。
	select {
	case got := <-done:
		close(probe.release)
		t.Fatalf("工具还没放行就报了终态：%+v", got)
	case <-time.After(80 * time.Millisecond):
	}
	close(probe.release)
	select {
	case got := <-done:
		if got.status != RunOK || !strings.Contains(got.summary, "本轮产出") {
			t.Fatalf("真跑完该收成 ok 并带产出，实得 %+v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("工具放行后 Verify 没等到终态")
	}
}

func TestExecutor_VerifyInterruptsHungRun(t *testing.T) {
	saved := verifyTimeout
	verifyTimeout = 60 * time.Millisecond
	t.Cleanup(func() { verifyTimeout = saved })

	probe := &ctxProbePipelineExec{
		started: make(chan struct{}), release: make(chan struct{}), // 故意永不放行
	}
	runner := NewApplyPilotRunner(ApplyPilotRunnerDeps{Pipeline: probe, Log: testLogger{}})
	wf := pipelineWorkflowForTest(t)
	st, sum := NewExecutor(runner).Verify(wf, "")
	if st != RunFailed || !strings.Contains(sum, "试跑超过") {
		t.Fatalf("挂住的一轮该报试跑超时，实得 %s / %s", st, sum)
	}
	// markInterrupted 触发终态钩子把 ctx 掐掉，后台工具不许脱离服务继续等。
	deadline := time.After(2 * time.Second)
	for !probe.wasCanceled() {
		select {
		case <-deadline:
			t.Fatal("超时中断没把后台流水线用的 ctx 取消")
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
}
