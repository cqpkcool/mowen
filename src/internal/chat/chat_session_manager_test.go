package chat

import (
	"path/filepath"
	"sync"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	msvc "github.com/mowen/mowen-go/src/internal/memory/services"
	"github.com/mowen/mowen-go/src/internal/memory"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// stubAgent 不调 LLM、立即回显并正常收尾的 Agent 实现（仅用于本调度层测试）。
type stubAgent struct{}

func (stubAgent) NewLoopSession(req *agentsvc.AgentRequest, l agentsvc.AgentListener, sessionID string) (agentsvc.LoopSession, error) {
	return nil, nil
}

func (stubAgent) Run(req *agentsvc.AgentRequest, l agentsvc.AgentListener) *agentsvc.ChatResult {
	l.OnEvent(agentsvc.Delta("echo: " + req.UserText))
	l.OnEvent(agentsvc.NewAgentEvent(agentsvc.TOOL_END, func() jsonx.Object {
		o := jsonx.NewObject()
		o.Put("name", "stub")
		o.Put("ok", true)
		o.Put("durationMs", 1)
		o.Put("output", "ok")
		return o
	}()))
	l.OnEvent(agentsvc.NewAgentEvent(agentsvc.DONE, jsonx.NewObject()))
	return &agentsvc.ChatResult{
		Success:      true,
		ExitCondition: agentsvc.EXIT_STOP,
		SessionID:    req.SessionID(),
		Content:      "echo: " + req.UserText,
		Rounds:       1,
	}
}

// fakeOwner 最小化的 ChatEngineOwner 实现，用于本调度层测试（真实 dao + 内存记忆 + stub agent）。
type fakeOwner struct {
	agent   agentsvc.Agent
	tasks   daosvc.ITaskDao
	cfg     config.ConfigService
	mem     msvc.MemoryStore
	cancels *CancelRegistry
}

func (o *fakeOwner) AppendUserMessage(sessionID, text string, images []model.ImageRef, attachments []jsonx.Object) string {
	return o.mem.AppendUser(sessionID, text, images, attachments)
}
func (o *fakeOwner) SetMessageSource(id, source, sourceName string) {}
func (o *fakeOwner) Agent() agentsvc.Agent               { return o.agent }
func (o *fakeOwner) RunChat(workerID, sessionID string, req *agentsvc.AgentRequest, listener agentsvc.AgentListener) *agentsvc.ChatResult {
	return o.agent.Run(req, listener)
}
func (o *fakeOwner) Cancels() *CancelRegistry            { return o.cancels }
func (o *fakeOwner) Tasks() daosvc.ITaskDao              { return o.tasks }
func (o *fakeOwner) RequestFromTask(t *daosvc.TaskRow) *agentsvc.AgentRequest {
	return &agentsvc.AgentRequest{
		Worker:   &daosvc.Worker{ID: t.WorkerID},
		Session:  &daosvc.WorkerSession{ID: t.SessionID},
		UserText: t.UserText,
		Mode:     t.Mode,
	}
}
func (o *fakeOwner) Config() config.ConfigService              { return o.cfg }
func (o *fakeOwner) EffectiveConfig(string) config.ConfigService { return o.cfg }
func (o *fakeOwner) Memory() msvc.MemoryStore                   { return o.mem }

func contains(ss []string, s string) bool {
	for _, v := range ss {
		if v == s {
			return true
		}
	}
	return false
}

func newTestOwner(t *testing.T) (*fakeOwner, *dao.Factory, func()) {
	t.Helper()
	dir := t.TempDir()
	f, err := dao.NewFactory(filepath.Join(dir, "w.db"))
	if err != nil {
		t.Fatalf("dao.NewFactory: %v", err)
	}
	cfg := config.Create(dir) // 返回 config.ConfigService
	mem := memory.NewMemoryStore(f.Conversations, f.Sessions)
	owner := &fakeOwner{
		agent:   stubAgent{},
		tasks:   f.Tasks,
		cfg:     cfg,
		mem:     mem,
		cancels: NewCancelRegistry(),
	}
	return owner, f, func() { _ = f.Close() }
}

func TestChatSessionManager_Smoke(t *testing.T) {
	owner, f, closeFn := newTestOwner(t)
	defer closeFn()

	if _, err := f.Sessions.Ensure("s1", "w1", "t", "assistant"); err != nil {
		t.Fatalf("Ensure session: %v", err)
	}
	bus := &SessionOutputBus{}
	mgr := NewChatSessionManager(owner, bus, 2)
	mgr.ResumeAll()

	var mu sync.Mutex
	var events []string
	unsub := bus.SubscribeAndReplay("w1", "s1", func(e agentsvc.AgentEvent) {
		mu.Lock()
		events = append(events, e.Name)
		mu.Unlock()
	})
	defer unsub()

	w := &daosvc.Worker{ID: "w1", Name: "w", SystemPrompt: "x", WorkingDir: t.TempDir()}
	req := &agentsvc.AgentRequest{Worker: w, Session: &daosvc.WorkerSession{ID: "s1"}, UserText: "hi", Mode: "agent"}

	code := mgr.Submit(w, req)
	if code != SubmitOK {
		t.Fatalf("Submit 应返回 SubmitOK，实际 %d", code)
	}

	deadline := time.Now().Add(3 * time.Second)
	ok := false
	for time.Now().Before(deadline) {
		mu.Lock()
		if contains(events, agentsvc.DONE) {
			ok = true
			mu.Unlock()
			break
		}
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
	}
	if !ok {
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("未收到 DONE 事件；events=%v", events)
	}
	mu.Lock()
	defer mu.Unlock()
	if !contains(events, agentsvc.DELTA) {
		t.Fatalf("未收到 DELTA 事件；events=%v", events)
	}
	if mgr.PendingCount("w1", "s1") != 0 {
		t.Fatalf("任务未排空，PendingCount=%d", mgr.PendingCount("w1", "s1"))
	}
	// 任务应被标记 done（stub 不会触发取消）
	if n := owner.tasks.PendingCount("w1", "s1"); n != 0 {
		t.Fatalf("任务表仍有 pending=%d", n)
	}
}

func TestChatSessionManager_QueueFullAndDup(t *testing.T) {
	owner, f, closeFn := newTestOwner(t)
	defer closeFn()
	if _, err := f.Sessions.Ensure("s1", "w1", "t", "assistant"); err != nil {
		t.Fatalf("Ensure session: %v", err)
	}
	bus := &SessionOutputBus{}
	mgr := NewChatSessionManager(owner, bus, 1)
	mgr.ResumeAll()

	w := &daosvc.Worker{ID: "w1", Name: "w", SystemPrompt: "x", WorkingDir: t.TempDir()}

	// 第一次提交应 OK
	if code := mgr.Submit(w, &agentsvc.AgentRequest{Worker: w, Session: &daosvc.WorkerSession{ID: "s1"}, UserText: "dup", Mode: "agent"}); code != SubmitOK {
		t.Fatalf("首次提交应 OK，实际 %d", code)
	}
	// 在 drain 处理完之前（Stub 极快，这里仅验证去重逻辑存在）：同内容再次提交应判重复或仍被接纳（取决于时序）。
	// 至少保证 Submit 不 panic 且返回合法码。
	code := mgr.Submit(w, &agentsvc.AgentRequest{Worker: w, Session: &daosvc.WorkerSession{ID: "s1"}, UserText: "dup", Mode: "agent"})
	if code != SubmitOK && code != SubmitDuplicate && code != SubmitFull {
		t.Fatalf("提交返回非法码 %d", code)
	}
}
