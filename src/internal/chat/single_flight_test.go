package chat

import (
	"sync"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 本文件锁定「单任务请求」不变量：同一 worker 任意时刻至多一个在途 LLM 请求，
// 不同 worker 之间仍可并行（不牺牲并发）。
// countingAgent 用 hold 撑开每次调用的时间窗，使重叠若发生必然被计数抓到。

type countingAgent struct {
	mu      sync.Mutex
	cur     int
	max     int
	curPerW map[string]int
	maxPerW map[string]int
	calls   int
	hold    time.Duration
}

func newCountingAgent(hold time.Duration) *countingAgent {
	return &countingAgent{curPerW: map[string]int{}, maxPerW: map[string]int{}, hold: hold}
}

func (a *countingAgent) enter(workerID string) {
	a.mu.Lock()
	a.calls++
	a.cur++
	if a.cur > a.max {
		a.max = a.cur
	}
	a.curPerW[workerID]++
	if a.curPerW[workerID] > a.maxPerW[workerID] {
		a.maxPerW[workerID] = a.curPerW[workerID]
	}
	a.mu.Unlock()
	if a.hold > 0 {
		time.Sleep(a.hold)
	}
}

func (a *countingAgent) leave(workerID string) {
	a.mu.Lock()
	a.cur--
	a.curPerW[workerID]--
	a.mu.Unlock()
}

func (a *countingAgent) NewLoopSession(req *agentsvc.AgentRequest, l agentsvc.AgentListener, sessionID string) (agentsvc.LoopSession, error) {
	return nil, nil
}

// runStub 测试桩执行体（接口已移除 Run，调度层经 RunChat 调用桩方法）。
func (a *countingAgent) runStub(req *agentsvc.AgentRequest, l agentsvc.AgentListener) *agentsvc.ChatResult {
	wid := ""
	if req.Worker != nil {
		wid = req.Worker.ID
	}
	a.enter(wid)
	defer a.leave(wid)

	l.OnEvent(agentsvc.Delta("echo: " + req.UserText))
	l.OnEvent(agentsvc.NewAgentEvent(agentsvc.DONE, jsonx.NewObject()))
	return &agentsvc.ChatResult{
		Success:       true,
		ExitCondition: agentsvc.EXIT_STOP,
		SessionID:     req.SessionID(),
		Content:       "echo: " + req.UserText,
		Rounds:        1,
	}
}

func (a *countingAgent) snapshot() (int, map[string]int, int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	cp := map[string]int{}
	for k, v := range a.maxPerW {
		cp[k] = v
	}
	return a.max, cp, a.calls
}

// waitCalls 等待累计调用数达到 want（全部跑完）。
func waitCalls(a *countingAgent, want int, deadline time.Time) bool {
	for time.Now().Before(deadline) {
		_, _, calls := a.snapshot()
		if calls >= want {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

// TestSingleFlight_SameWorkerNeverOverlaps 同一 worker 的多个会话并发提交时，
// 在途 LLM 请求数必须始终为 1（此前按 (worker,session) 分桶，多会话会同时打模型）。
func TestSingleFlight_SameWorkerNeverOverlaps(t *testing.T) {
	owner, f, closeFn := newTestOwner(t)
	agent := newCountingAgent(60 * time.Millisecond)
	owner.agent = agent
	defer closeFn()

	sids := []string{"s1", "s2", "s3"}
	for _, sid := range sids {
		if _, err := f.Sessions.Ensure(sid, "w1", "t-"+sid, "assistant"); err != nil {
			t.Fatalf("Ensure %s: %v", sid, err)
		}
	}

	bus := &SessionOutputBus{}
	// threads 给足 4：若仍出现同 worker 重叠，说明缺的是 worker 级闸门而非线程数。
	mgr := NewChatSessionManager(owner, bus, 4)
	mgr.ResumeAll()

	w := &daosvc.Worker{ID: "w1", Name: "w1", SystemPrompt: "x", WorkingDir: t.TempDir()}

	var wg sync.WaitGroup
	for i, sid := range sids {
		wg.Add(1)
		go func(idx int, sessionID string) {
			defer wg.Done()
			req := &agentsvc.AgentRequest{Worker: w, Session: &daosvc.WorkerSession{ID: sessionID}, UserText: "msg-" + sessionID, Mode: "agent"}
			if code, _ := mgr.Submit(w, req); code != SubmitOK {
				t.Errorf("Submit %s 应 OK，实际 %d", sessionID, code)
			}
			_ = idx
		}(i, sid)
	}
	wg.Wait()

	if !waitCalls(agent, len(sids), time.Now().Add(8*time.Second)) {
		_, perW, calls := agent.snapshot()
		t.Fatalf("3 个会话未全部执行完：calls=%d perWorker=%v", calls, perW)
	}

	maxAll, perW, calls := agent.snapshot()
	if perW["w1"] > 1 {
		t.Errorf("同一 worker 出现并发 LLM 请求：maxConcurrentPerWorker=%d maxOverall=%d calls=%d", perW["w1"], maxAll, calls)
	}
	if calls != len(sids) {
		t.Errorf("每个任务应各执行一次：calls=%d want=%d", calls, len(sids))
	}
}

// TestSingleFlight_DifferentWorkersStillParallel 单任务请求是 worker 级而非全局锁：
// 两个不同 worker 必须仍能并行，否则吞吐被无谓砍半。
func TestSingleFlight_DifferentWorkersStillParallel(t *testing.T) {
	owner, f, closeFn := newTestOwner(t)
	agent := newCountingAgent(120 * time.Millisecond)
	owner.agent = agent
	defer closeFn()

	if _, err := f.Sessions.Ensure("s1", "w1", "t1", "assistant"); err != nil {
		t.Fatalf("Ensure s1: %v", err)
	}
	if _, err := f.Sessions.Ensure("s2", "w2", "t2", "assistant"); err != nil {
		t.Fatalf("Ensure s2: %v", err)
	}

	bus := &SessionOutputBus{}
	mgr := NewChatSessionManager(owner, bus, 4)
	mgr.ResumeAll()

	w1 := &daosvc.Worker{ID: "w1", Name: "w1", SystemPrompt: "x", WorkingDir: t.TempDir()}
	w2 := &daosvc.Worker{ID: "w2", Name: "w2", SystemPrompt: "x", WorkingDir: t.TempDir()}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		mgr.Submit(w1, &agentsvc.AgentRequest{Worker: w1, Session: &daosvc.WorkerSession{ID: "s1"}, UserText: "W1", Mode: "agent"})
	}()
	go func() {
		defer wg.Done()
		mgr.Submit(w2, &agentsvc.AgentRequest{Worker: w2, Session: &daosvc.WorkerSession{ID: "s2"}, UserText: "W2", Mode: "agent"})
	}()
	wg.Wait()

	if !waitCalls(agent, 2, time.Now().Add(8*time.Second)) {
		_, _, calls := agent.snapshot()
		t.Fatalf("两个 worker 未全部执行：calls=%d", calls)
	}

	maxAll, perW, calls := agent.snapshot()
	if maxAll < 2 {
		t.Errorf("不同 worker 被串行化了：maxOverall=%d perWorker=%v calls=%d", maxAll, perW, calls)
	}
	for wid, n := range perW {
		if n > 1 {
			t.Errorf("worker %s 出现并发 LLM 请求：max=%d", wid, n)
		}
	}
}
