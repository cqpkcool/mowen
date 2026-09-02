package impl

import (
	"testing"
	"time"
)

// TestReapEvictsFinishedTasks 验证：已结束任务超过 ttl 后被 reaper 回收。
func TestReapEvictsFinishedTasks(t *testing.T) {
	s := NewInMemoryBackgroundStore()
	s.ttl = 20 * time.Millisecond
	s.maxEntries = 1000
	ids := make([]string, 0, 5)
	for i := 0; i < 5; i++ {
		e := s.Start("sess", `cmd /c "exit 0"`, "")
		ids = append(ids, e.ID)
	}
	for _, id := range ids {
		if !s.WaitFor(id, 5000, nil) {
			t.Fatalf("task %s did not finish", id)
		}
	}
	time.Sleep(60 * time.Millisecond) // 超过 ttl
	s.reap()
	if n := len(s.tasks); n != 0 {
		t.Fatalf("expected 0 finished tasks after reap, got %d", n)
	}
}

// TestReapCapacityCap 验证：超过容量上限时只保留最久近的已结束任务（running 不被删）。
func TestReapCapacityCap(t *testing.T) {
	s := NewInMemoryBackgroundStore()
	s.ttl = time.Hour // 关闭 ttl 淘汰，仅测容量
	s.maxEntries = 2
	ids := make([]string, 0, 5)
	for i := 0; i < 5; i++ {
		e := s.Start("sess", `cmd /c "exit 0"`, "")
		ids = append(ids, e.ID)
	}
	for _, id := range ids {
		s.WaitFor(id, 5000, nil)
	}
	s.reap()
	if n := len(s.tasks); n > s.maxEntries {
		t.Fatalf("expected <= %d tasks, got %d", s.maxEntries, n)
	}
}

// TestRunningTasksNotReaped 验证：running 状态的后台任务（run_in_background 常驻）永不被自动回收。
func TestRunningTasksNotReaped(t *testing.T) {
	s := NewInMemoryBackgroundStore()
	s.ttl = 20 * time.Millisecond
	s.maxEntries = 1000
	e := s.Start("sess", `cmd /c "ping -n 30 127.0.0.1 > nul"`, "")
	time.Sleep(60 * time.Millisecond)
	s.reap()
	if _, ok := s.tasks[e.ID]; !ok {
		t.Fatalf("running background task must NOT be reaped")
	}
	s.Kill(e.ID)
}
