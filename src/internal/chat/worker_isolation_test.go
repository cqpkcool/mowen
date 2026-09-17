package chat

import (
	"sync"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 本文件验证「多 worker 并发」下的隔离性（用户关注点：每个 worker 是否独立、互不干扰）。
// 使用即时回显的 stubAgent，不依赖真实 LLM，纯验证调度/总线层的串扰边界。

// 带标记的 stubAgent：把 worker 维度编码进输出，便于断言「事件没有串到别的 worker」。
type taggedStubAgent struct{}

func (taggedStubAgent) NewLoopSession(req *agentsvc.AgentRequest, l agentsvc.AgentListener, sessionID string) (agentsvc.LoopSession, error) {
	return nil, nil
}

// runStub 测试桩执行体（接口已移除 Run，调度层经 RunChat 调用桩方法）。
func (taggedStubAgent) runStub(req *agentsvc.AgentRequest, l agentsvc.AgentListener) *agentsvc.ChatResult {
	tag := ""
	if req.Worker != nil {
		tag = req.Worker.ID
	}
	l.OnEvent(agentsvc.Delta("[EVT:" + tag + "] echo: " + req.UserText))
	l.OnEvent(agentsvc.NewAgentEvent(agentsvc.DONE, jsonx.NewObject()))
	return &agentsvc.ChatResult{
		Success:       true,
		ExitCondition: agentsvc.EXIT_STOP,
		SessionID:     req.SessionID(),
		Content:       "echo: " + req.UserText,
		Rounds:        1,
	}
}

func collectEvents(bus *SessionOutputBus, workerID, sessionID string, evs *[]string, mu *sync.Mutex) func() {
	unsub := bus.SubscribeAndReplay(workerID, sessionID, func(e agentsvc.AgentEvent) {
		mu.Lock()
		*evs = append(*evs, e.Name+"|"+e.Data.Str("text"))
		mu.Unlock()
	})
	return unsub
}

func waitForDone(evs *[]string, mu *sync.Mutex, deadline time.Time) bool {
	for time.Now().Before(deadline) {
		mu.Lock()
		found := false
		for _, e := range *evs {
			if len(e) >= 4 && e[:4] == "done" {
				found = true
				break
			}
		}
		mu.Unlock()
		if found {
			return true
		}
		time.Sleep(15 * time.Millisecond)
	}
	return false
}

func TestWorkerIsolation_NoCrosstalk(t *testing.T) {
	owner, f, closeFn := newTestOwner(t)
	owner.agent = taggedStubAgent{} // 用带标记的 agent 覆盖默认 stubAgent
	defer closeFn()

	if _, err := f.Sessions.Ensure("s1", "w1", "t1", "assistant"); err != nil {
		t.Fatalf("Ensure s1: %v", err)
	}
	if _, err := f.Sessions.Ensure("s2", "w2", "t2", "assistant"); err != nil {
		t.Fatalf("Ensure s2: %v", err)
	}

	bus := &SessionOutputBus{}
	mgr := NewChatSessionManager(owner, bus, 2)
	mgr.ResumeAll()

	var mu1, mu2 sync.Mutex
	var evs1, evs2 []string
	unsub1 := collectEvents(bus, "w1", "s1", &evs1, &mu1)
	defer unsub1()
	unsub2 := collectEvents(bus, "w2", "s2", &evs2, &mu2)
	defer unsub2()

	w1 := &daosvc.Worker{ID: "w1", Name: "w1", SystemPrompt: "x", WorkingDir: t.TempDir()}
	w2 := &daosvc.Worker{ID: "w2", Name: "w2", SystemPrompt: "x", WorkingDir: t.TempDir()}

	// 并发提交两个 worker 的任务（真正并行，制造串扰窗口）
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		if code, _ := mgr.Submit(w1, &agentsvc.AgentRequest{Worker: w1, Session: &daosvc.WorkerSession{ID: "s1"}, UserText: "W1-message", Mode: "agent"}); code != SubmitOK {
			t.Errorf("w1 Submit 应 OK，实际 %d", code)
		}
	}()
	go func() {
		defer wg.Done()
		if code, _ := mgr.Submit(w2, &agentsvc.AgentRequest{Worker: w2, Session: &daosvc.WorkerSession{ID: "s2"}, UserText: "W2-message", Mode: "agent"}); code != SubmitOK {
			t.Errorf("w2 Submit 应 OK，实际 %d", code)
		}
	}()
	wg.Wait()

	deadline := time.Now().Add(3 * time.Second)
	if !waitForDone(&evs1, &mu1, deadline) {
		t.Fatalf("w1 未收到 DONE")
	}
	if !waitForDone(&evs2, &mu2, deadline) {
		t.Fatalf("w2 未收到 DONE")
	}

	mu1.Lock()
	defer mu1.Unlock()
	mu2.Lock()
	defer mu2.Unlock()

	// 关键：w1 的流只能含 w1 的标记文本，绝不能含 w2 的标记文本（反之亦然）。
	// 这是「事件不会串到别的 worker」的硬断言。
	if containsStr(evs1, "W2-message") {
		t.Errorf("w1 流泄露了 w2 的文本 W2-message；events=%v", evs1)
	}
	if containsStr(evs2, "W1-message") {
		t.Errorf("w2 流泄露了 w1 的文本 W1-message；events=%v", evs2)
	}
	if !containsStr(evs1, "W1-message") {
		t.Errorf("w1 流未收到自己的文本 W1-message；events=%v", evs1)
	}
	if !containsStr(evs2, "W2-message") {
		t.Errorf("w2 流未收到自己的文本 W2-message；events=%v", evs2)
	}
}

func containsStr(list []string, sub string) bool {
	for _, s := range list {
		if len(s) >= len(sub) && indexOf(s, sub) >= 0 {
			return true
		}
	}
	return false
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// TestWorkerIsolation_StopIsScoped 验证「停止某个 worker 的会话」不会误伤另一个 worker 的会话。
func TestWorkerIsolation_StopIsScoped(t *testing.T) {
	owner, f, closeFn := newTestOwner(t)
	owner.agent = taggedStubAgent{}
	defer closeFn()
	if _, err := f.Sessions.Ensure("s1", "w1", "t1", "assistant"); err != nil {
		t.Fatalf("Ensure s1: %v", err)
	}
	if _, err := f.Sessions.Ensure("s2", "w2", "t2", "assistant"); err != nil {
		t.Fatalf("Ensure s2: %v", err)
	}
	bus := &SessionOutputBus{}
	mgr := NewChatSessionManager(owner, bus, 2)
	mgr.ResumeAll()

	// 直接验证 CancelRegistry 维度隔离：两个 worker 同时 running，仅取消 w1 的会话
	owner.cancels.MarkRunning("w1", "s1")
	owner.cancels.MarkRunning("w2", "s2")

	// 仅取消 w1 的会话（与前端 StopSession 行为一致：按 sessionId 取消）
	mgr.StopSession("w1", "s1")

	if !owner.cancels.Cancelled("w1", "s1") {
		t.Errorf("w1/s1 应被取消")
	}
	if owner.cancels.Cancelled("w2", "s2") {
		t.Errorf("w2/s2 不应被 w1 的停止误伤（跨 worker 串扰）")
	}
}

// TestWorkerIsolation_CancelRegistryNamespace 验证取消标记按 (worker,session) 维度独立，
// 即「取消 wA 的会话 sA」不会误伤另一个 worker wB 的会话 sB；「按 worker 维度取消 wB」
// 也不会误伤第三个 worker wC。
func TestWorkerIsolation_CancelRegistryNamespace(t *testing.T) {
	r := NewCancelRegistry()
	r.MarkRunning("wA", "sA")
	r.MarkRunning("wB", "sB")
	r.MarkRunning("wC", "sC")

	// 只取消 wA 的会话（按 sessionId 取消，与前端 StopSession 行为一致）
	r.Cancel("sA")
	if !r.Cancelled("wA", "sA") {
		t.Errorf("sA 应已取消")
	}
	if r.Cancelled("wB", "sB") {
		t.Errorf("wB/sB 不应被 wA 的会话取消误伤（跨 worker 串扰）")
	}
	if r.Cancelled("wC", "sC") {
		t.Errorf("wC/sC 不应被 wA 的会话取消误伤")
	}

	// 仅按 worker 维度取消 wB
	r.Cancel("wB")
	if !r.Cancelled("wB", "sB") {
		t.Errorf("wB 维度取消应覆盖 sB")
	}
	if r.Cancelled("wC", "sC") {
		t.Errorf("wB 维度取消不应误伤 wC（跨 worker 串扰）")
	}
}
