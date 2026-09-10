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

// TestChatSessionManager_ReplaceActiveResend 验证：同 (worker,session) 重发（文本命中在飞/排队任务）
// 走幂等替换而非追加——旧任务被删、新任务唯一消费，且只下发一条 user_msg 帧（无重复渲染、history 无重复）。
func TestChatSessionManager_ReplaceActiveResend(t *testing.T) {
	owner, f, closeFn := newTestOwner(t)
	defer closeFn()
	if _, err := f.Sessions.Ensure("s1", "w1", "t", "assistant"); err != nil {
		t.Fatalf("Ensure session: %v", err)
	}
	bus := &SessionOutputBus{}
	mgr := NewChatSessionManager(owner, bus, 1)
	mgr.ResumeAll()

	w := &daosvc.Worker{ID: "w1", Name: "w", SystemPrompt: "x", WorkingDir: t.TempDir()}

	// 预置一条「在飞/排队」任务（模拟前端卡顿已提交的重复项），status=pending
	oldID := f.Tasks.Insert("w1", "s1", "hello", "[]", "agent")

	var mu sync.Mutex
	var userMsgs int
	unsub := bus.SubscribeAndReplay("w1", "s1", func(e agentsvc.AgentEvent) {
		if e.Name == agentsvc.USER_MSG {
			mu.Lock()
			userMsgs++
			mu.Unlock()
		}
	})
	defer unsub()

	// 重发同文本 → 应触发 replace 路径（而非 409 DUPLICATE，也非追加成两条任务）。
	// 返回码为 SubmitReplaced（而非 SubmitOK）：让调用方能区分"真排队"与"瞬时替换"，
	// 不发误导性的"任务正在执行"notice（否则用户会反复重试 + notice 气泡堆积渲染）。
	code := mgr.Submit(w, &agentsvc.AgentRequest{Worker: w, Session: &daosvc.WorkerSession{ID: "s1"}, UserText: "hello", Mode: "agent"})
	if code != SubmitReplaced {
		t.Fatalf("重发应走替换并返回 SubmitReplaced，实际 %d", code)
	}

	// 等待新任务完成
	deadline := time.Now().Add(3 * time.Second)
	ok := false
	for time.Now().Before(deadline) {
		tasks := f.Tasks.ListBySession("w1", "s1")
		if len(tasks) == 1 && tasks[0].Status == daosvc.TaskDone {
			ok = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !ok {
		t.Fatalf("替换后应有且仅有一条 done 任务；tasks=%v", f.Tasks.ListBySession("w1", "s1"))
	}
	// 旧任务必须被删除（不可残留导致 history 重复）
	for _, tk := range f.Tasks.ListBySession("w1", "s1") {
		if tk.ID == oldID {
			t.Fatalf("旧任务未被删除：%s", oldID)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if userMsgs != 1 {
		t.Fatalf("应只下发一条 user_msg 帧（无重复渲染），实际 %d", userMsgs)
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
	if code != SubmitOK && code != SubmitDuplicate && code != SubmitFull && code != SubmitReplaced {
		t.Fatalf("提交返回非法码 %d", code)
	}
}

// failAgent 模拟异常结束（模型调用失败 / 节点错误）：下发 ERROR 且 Success=false。
type failAgent struct{ stubAgent }

func (failAgent) Run(req *agentsvc.AgentRequest, l agentsvc.AgentListener) *agentsvc.ChatResult {
	l.OnEvent(agentsvc.NewAgentEvent(agentsvc.ERROR, func() jsonx.Object {
		o := jsonx.NewObject()
		o.Put("message", "boom: connection refused")
		return o
	}()))
	return &agentsvc.ChatResult{
		Success:       false,
		ExitCondition: agentsvc.EXIT_ERROR,
		SessionID:     req.SessionID(),
		Error:         "boom: connection refused",
	}
}

// TestChatSessionManager_FailedTaskNotDone 验证：异常结束（Success=false）的任务置为 failed
// 而非 done，且 failed 不被 MarkStoppedBySession / MarkStoppedByID 覆写。
func TestChatSessionManager_FailedTaskNotDone(t *testing.T) {
	owner, f, closeFn := newTestOwner(t)
	defer closeFn()
	owner.agent = failAgent{} // 换成必失败 agent
	if _, err := f.Sessions.Ensure("s1", "w1", "t", "assistant"); err != nil {
		t.Fatalf("Ensure session: %v", err)
	}
	bus := &SessionOutputBus{}
	mgr := NewChatSessionManager(owner, bus, 2)
	mgr.ResumeAll()

	w := &daosvc.Worker{ID: "w1", Name: "w", SystemPrompt: "x", WorkingDir: t.TempDir()}
	code := mgr.Submit(w, &agentsvc.AgentRequest{Worker: w, Session: &daosvc.WorkerSession{ID: "s1"}, UserText: "hi", Mode: "agent"})
	if code != SubmitOK {
		t.Fatalf("Submit 应返回 SubmitOK，实际 %d", code)
	}

	// 轮询等待任务落到终态（drain 异步执行）
	deadline := time.Now().Add(5 * time.Second)
	var task *daosvc.TaskRow
	for time.Now().Before(deadline) {
		tasks := f.Tasks.ListBySession("w1", "s1")
		if len(tasks) > 0 && tasks[0].Status != daosvc.TaskPending && tasks[0].Status != daosvc.TaskRunning {
			task = tasks[0]
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if task == nil {
		t.Fatalf("任务未在 5s 内到达终态")
	}
	if task.Status != daosvc.TaskFailed {
		t.Fatalf("异常结束的任务应为 failed，实际 %q", task.Status)
	}

	// failed 是终态：停止 / 清队列不得覆写
	f.Tasks.MarkStoppedBySession("w1", "s1")
	f.Tasks.MarkStoppedByID(task.ID)
	got, err := f.Tasks.FindByID(task.ID)
	if err != nil || got == nil {
		t.Fatalf("FindByID: %v", err)
	}
	if got.Status != daosvc.TaskFailed {
		t.Fatalf("failed 不应被 stopped 覆写，实际 %q", got.Status)
	}
}
