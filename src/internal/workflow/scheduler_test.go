package workflow

import (
	"context"
	"sync"
	"testing"
	"time"
)

// stubRunner 记录被执行的工作流与次数，满足 workflow.Runner 接口。
type stubRunner struct {
	mu       sync.Mutex
	calls    int
	lastWfID string
}

func (r *stubRunner) RunWorkflow(_ context.Context, wf *Workflow, _ string) (string, string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	r.lastWfID = wf.ID
	return RunOK, "stub-ok"
}

func TestScheduler_RunNowRecordsRun(t *testing.T) {
	s := newTestStore(t)
	if err := s.SeedBuiltins(); err != nil {
		t.Fatalf("SeedBuiltins: %v", err)
	}
	stub := &stubRunner{}
	exec := NewExecutor(stub)
	sched := NewScheduler(s, exec)

	// 立即运行内置「自动投简历」。
	if err := sched.RunNow(BuiltinAutoApplyID); err != nil {
		t.Fatalf("RunNow: %v", err)
	}
	// 等异步 goroutine 收尾。
	deadline := time.Now().Add(2 * time.Second)
	for {
		runs, _ := s.ListRuns(BuiltinAutoApplyID, 10)
		if len(runs) >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("RunNow 未写入执行记录")
		}
		time.Sleep(20 * time.Millisecond)
	}
	runs, _ := s.ListRuns(BuiltinAutoApplyID, 10)
	if runs[0].Status != RunOK || runs[0].TriggerReason != "manual" {
		t.Fatalf("执行记录不符: %+v", runs[0])
	}
	wf, _ := s.Get(BuiltinAutoApplyID)
	if wf.LastStatus != RunOK {
		t.Fatalf("lastStatus 未回填: %+v", wf)
	}
}

func TestScheduler_TickFiresAuto(t *testing.T) {
	s := newTestStore(t)
	if err := s.SeedBuiltins(); err != nil {
		t.Fatalf("SeedBuiltins: %v", err)
	}
	app, _ := s.Get(BuiltinAutoApplyID)
	app.IntervalSec = 60 // 间隔足够大，避免与下方手工置过去时间冲突
	_ = s.Save(app)
	// 把下次触发设为过去，使 tick 立即触发（确定性，不依赖定时器时序）。
	if err := s.SetNextRunAt(BuiltinAutoApplyID, time.Now().Add(-time.Second).UnixMilli()); err != nil {
		t.Fatalf("SetNextRunAt: %v", err)
	}

	stub := &stubRunner{}
	exec := NewExecutor(stub)
	sched := NewScheduler(s, exec)
	sched.tick() // 同包可直接驱动一次扫描（不启定时器，避免 15s 真实 tick 时序抖动）。
	// 等待 fire 的异步 goroutine 收尾。
	deadline := time.Now().Add(2 * time.Second)
	for {
		runs, _ := s.ListRuns(BuiltinAutoApplyID, 50)
		if len(runs) >= 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("tick 未触发自动工作流")
		}
		time.Sleep(20 * time.Millisecond)
	}
	runs, _ := s.ListRuns(BuiltinAutoApplyID, 50)
	if runs[0].TriggerReason != "auto" || runs[0].Status != RunOK {
		t.Fatalf("自动触发记录不符: %+v", runs[0])
	}
}
