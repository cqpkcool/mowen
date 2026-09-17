package orchestration

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
)

// ----------------------------------------------------------------- fake agent

// fakeAgent 可编程的 Agent 实现：按 worker id 返回预设结果，可注入延迟与并发观测。
type fakeAgent struct {
	mu       sync.Mutex
	byWorker map[string]*agentsvc.ChatResult
	calls    []string // 调用顺序（worker id）
	cur      int
	maxPar   int
	delay    time.Duration
}

func newFakeAgent() *fakeAgent {
	return &fakeAgent{byWorker: map[string]*agentsvc.ChatResult{}}
}

// ok 让某 worker 成功并返回正文。
func (f *fakeAgent) ok(workerID, content string) *fakeAgent {
	f.byWorker[workerID] = &agentsvc.ChatResult{Success: true, Content: content, SessionID: "s"}
	return f
}

// fail 让某 worker 失败并返回原因。
func (f *fakeAgent) fail(workerID, reason string) *fakeAgent {
	f.byWorker[workerID] = &agentsvc.ChatResult{Success: false, Error: reason}
	return f
}

// exec 一次委派的真实行为（记录调用顺序、并发峰值、延迟），返回结果。
// Run 与 LoopRunner 两条入口共用，保证测试语义在「内置 loop → 画布」切换后完全一致。
func (f *fakeAgent) exec(workerID string) *agentsvc.ChatResult {
	f.mu.Lock()
	f.calls = append(f.calls, workerID)
	f.cur++
	if f.cur > f.maxPar {
		f.maxPar = f.cur
	}
	f.mu.Unlock()

	if f.delay > 0 {
		time.Sleep(f.delay)
	}

	f.mu.Lock()
	f.cur--
	f.mu.Unlock()

	if r, ok := f.byWorker[workerID]; ok {
		out := *r
		return &out
	}
	return &agentsvc.ChatResult{Success: true, Content: "default:" + workerID}
}

func (f *fakeAgent) Run(req *agentsvc.AgentRequest, _ agentsvc.AgentListener) *agentsvc.ChatResult {
	return f.exec(req.WorkerID())
}

func (f *fakeAgent) NewLoopSession(*agentsvc.AgentRequest, agentsvc.AgentListener, string) (agentsvc.LoopSession, error) {
	return nil, common.ErrInternal("fake agent 不支持 loop session", nil)
}

// fakeLoopRunner 把 fakeAgent 包装成画布引擎的形状（LoopRunner），
// 供编排器在「内置 Run 已移除」后驱动成员/Manager 委派。
type fakeLoopRunner struct{ a *fakeAgent }

func (l *fakeLoopRunner) RunForWorker(workerID, task, chatSessionID string, opts loopsvc.RunOptions) (*loopdao.LoopRun, error) {
	res := l.a.exec(workerID)
	run := &loopdao.LoopRun{WorkerID: workerID, Task: task, TotalCalls: 1, StartedAt: 1, EndedAt: 2}
	if !res.Success {
		run.Status = loopdao.LoopStatusError
		run.ErrorMsg = res.Error
		if run.ErrorMsg == "" {
			run.ErrorMsg = "成员执行失败"
		}
		return run, nil
	}
	run.Status = loopdao.LoopStatusDone
	run.LastOutput = res.Content
	return run, nil
}

// ----------------------------------------------------------------- 测试脚手架

type harness struct {
	factory *dao.Factory
	agent   *fakeAgent
	engine  *Engine
	team    *daosvc.Team
}

// newHarness 建临时库 + 团队 + 成员（memberNames 为成员名，manager 固定为第一个）。
func newHarness(t *testing.T, memberNames ...string) *harness {
	t.Helper()
	factory, err := dao.NewFactory(t.TempDir() + "/orch.db")
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { factory.Close() })

	ids := make([]string, 0, len(memberNames))
	for _, n := range memberNames {
		w, e := factory.Workers.Create(&daosvc.Worker{Name: n})
		if e != nil {
			t.Fatalf("创建 worker 失败: %v", e)
		}
		ids = append(ids, w.ID)
	}
	team, err := factory.Teams.Create(&daosvc.Team{Name: "orch-" + strings.Join(memberNames, ",")})
	if err != nil {
		t.Fatalf("创建团队失败: %v", err)
	}

	agent := newFakeAgent()
	engine := NewEngine(Deps{
		Teams:    factory.Teams,
		Members:  factory.TeamMembers,
		Workers:  factory.Workers,
		Sessions: factory.Sessions,
		Runs:     factory.Orchestration,
		Agent:    agent,
		// 内置 Run 已移除：编排必须经画布引擎委派。
		LoopEngine: &fakeLoopRunner{a: agent},
	})
	return &harness{factory: factory, agent: agent, engine: engine, team: team}
}

// addMembers 把指定 worker 加入团队，并把首个成员设为 manager。
// 说明：handler 层的「首个成员自动成为 manager」推举逻辑不在 DAO 里，这里手工对齐该语义。
func (h *harness) addMembers(t *testing.T, workerIDs ...string) {
	t.Helper()
	for _, id := range workerIDs {
		h.factory.TeamMembers.Save(&daosvc.TeamMember{TeamID: h.team.ID, WorkerID: id, Priority: 1})
	}
	if len(workerIDs) > 0 {
		if _, err := h.factory.Teams.Update(&daosvc.Team{
			ID: h.team.ID, Name: h.team.Name, ManagerWorkerID: workerIDs[0],
		}); err != nil {
			t.Fatalf("设置 manager 失败: %v", err)
		}
	}
	h.team = h.factory.Teams.FindByID(h.team.ID)
}

func (h *harness) workerIDByName(t *testing.T, name string) string {
	t.Helper()
	list, err := h.factory.Workers.List()
	if err != nil {
		t.Fatalf("列出 worker 失败: %v", err)
	}
	for _, w := range list {
		if w.Name == name {
			return w.ID
		}
	}
	t.Fatalf("未找到 worker %s", name)
	return ""
}

// ----------------------------------------------------------------- 用例

func TestOrchestrator_AllSucceed(t *testing.T) {
	h := newHarness(t, "mgr", "a", "b")
	mgr, wa, wb := h.workerIDByName(t, "mgr"), h.workerIDByName(t, "a"), h.workerIDByName(t, "b")
	h.addMembers(t, mgr, wa, wb)
	h.agent.ok(mgr, "最终汇总：都做完了").ok(wa, "A 的产出").ok(wb, "B 的产出")

	var seen []string
	res, err := h.engine.Run(context.Background(), &RunRequest{
		TeamID:   h.team.ID,
		UserText: "把登录页做完",
		OnItem:   func(it *daosvc.TeamRunItem) { seen = append(seen, it.Status) },
	})
	if err != nil {
		t.Fatalf("编排失败: %v", err)
	}
	if res.Status != daosvc.RunStatusDone {
		t.Fatalf("状态应为 done，实际 %s", res.Status)
	}
	if res.Summary != "最终汇总：都做完了" {
		t.Fatalf("汇总不符: %q", res.Summary)
	}
	if len(res.Items) != 3 {
		t.Fatalf("派发项应为 3，实际 %d", len(res.Items))
	}
	for _, it := range res.Items {
		if it.Status != daosvc.ItemStatusDone {
			t.Fatalf("成员 %s 应成功，实际 %s / %s", it.WorkerID, it.Status, it.Error)
		}
	}
	if len(seen) != 3 {
		t.Fatalf("OnItem 应回调 3 次，实际 %d", len(seen))
	}

	// 落库可回查
	stored := h.factory.Orchestration.FindRun(res.RunID)
	if stored == nil || stored.Summary != "最终汇总：都做完了" {
		t.Fatalf("落库不符: %+v", stored)
	}
	if n := h.factory.Orchestration.CountItems(res.RunID); n != 3 {
		t.Fatalf("落库派发项应为 3，实际 %d", n)
	}
	// 成员应各自拿到临时会话（不污染用户会话）
	if len(h.factory.Orchestration.ListItems(res.RunID)) != 3 {
		t.Fatal("派发项列表不符")
	}
	// manager 汇总的输入应包含各成员产出（直接校验 prompt 构造函数）
	prompt := buildSummaryPrompt("把登录页做完", res.Items)
	if !strings.Contains(prompt, "A 的产出") || !strings.Contains(prompt, "B 的产出") {
		t.Fatalf("汇总输入应包含各成员产出:\n%s", prompt)
	}
}

func TestBuildSummaryPrompt(t *testing.T) {
	p := buildSummaryPrompt("原始需求", []*daosvc.TeamRunItem{
		{WorkerID: "w1", Title: "前端", Status: daosvc.ItemStatusDone, Output: "表单完成"},
		{WorkerID: "w2", Title: "后端", Status: daosvc.ItemStatusFailed, Error: "模型 401"},
	})
	if !strings.Contains(p, "原始需求") || !strings.Contains(p, "表单完成") || !strings.Contains(p, "模型 401") {
		t.Fatalf("汇总 prompt 内容不全:\n%s", p)
	}
	if !strings.Contains(p, "失败") {
		t.Fatal("失败成员应标注失败状态")
	}
}

func TestOrchestrator_PartialFailure(t *testing.T) {
	h := newHarness(t, "mgr", "a", "b")
	mgr, wa, wb := h.workerIDByName(t, "mgr"), h.workerIDByName(t, "a"), h.workerIDByName(t, "b")
	h.addMembers(t, mgr, wa, wb)
	h.agent.ok(mgr, "已汇总").ok(wa, "A 的产出").fail(wb, "模型 401")

	res, err := h.engine.Run(context.Background(), &RunRequest{TeamID: h.team.ID, UserText: "x"})
	if err != nil {
		t.Fatalf("编排失败: %v", err)
	}
	// 部分失败仍算 done：用户不该因为一个成员挂掉就丢掉其余成员的工作。
	if res.Status != daosvc.RunStatusDone {
		t.Fatalf("部分失败应为 done，实际 %s", res.Status)
	}
	var failed, done int
	for _, it := range res.Items {
		switch it.Status {
		case daosvc.ItemStatusFailed:
			failed++
			if it.Error != "模型 401" {
				t.Fatalf("失败原因不符: %q", it.Error)
			}
		case daosvc.ItemStatusDone:
			done++
		}
	}
	if failed != 1 || done != 2 {
		t.Fatalf("应 1 失败 2 成功，实际 %d 失败 %d 成功", failed, done)
	}
}

func TestOrchestrator_AllFailed(t *testing.T) {
	h := newHarness(t, "mgr", "a")
	mgr, wa := h.workerIDByName(t, "mgr"), h.workerIDByName(t, "a")
	h.addMembers(t, mgr, wa)
	h.agent.fail(mgr, "汇总挂了").fail(wa, "成员挂了")

	res, err := h.engine.Run(context.Background(), &RunRequest{TeamID: h.team.ID, UserText: "x"})
	if err != nil {
		t.Fatalf("编排失败: %v", err)
	}
	if res.Status != daosvc.RunStatusFailed {
		t.Fatalf("全员失败应为 failed，实际 %s", res.Status)
	}
	if res.Error != "汇总挂了" {
		t.Fatalf("错误应记录汇总失败原因，实际 %q", res.Error)
	}
}

func TestOrchestrator_NoManager(t *testing.T) {
	h := newHarness(t, "lonely")
	h.factory.TeamMembers.Save(&daosvc.TeamMember{TeamID: h.team.ID, WorkerID: h.workerIDByName(t, "lonely")})
	// 未触发自动推举（直接写 DAO 不会走 handler 的推举逻辑），故 manager 为空
	_, err := h.engine.Run(context.Background(), &RunRequest{TeamID: h.team.ID, UserText: "x"})
	if err == nil {
		t.Fatal("无 manager 应报错")
	}
	if !strings.Contains(err.Error(), "Manager") {
		t.Fatalf("错误文案应提示 Manager，实际: %v", err)
	}
	if len(h.agent.calls) != 0 {
		t.Fatal("无 manager 时不应发起任何 LLM 调用")
	}
}

func TestOrchestrator_NoMembers(t *testing.T) {
	h := newHarness(t, "boss")
	// manager 已设但成员为空（经 setManager 指派非成员 worker 可达此状态）
	if _, err := h.factory.Teams.Update(&daosvc.Team{
		ID: h.team.ID, Name: h.team.Name, ManagerWorkerID: h.workerIDByName(t, "boss"),
	}); err != nil {
		t.Fatalf("设置 manager 失败: %v", err)
	}
	h.team = h.factory.Teams.FindByID(h.team.ID)
	_, err := h.engine.Run(context.Background(), &RunRequest{TeamID: h.team.ID, UserText: "x"})
	if err == nil || !strings.Contains(err.Error(), "暂无成员") {
		t.Fatalf("无成员应报「暂无成员」，实际: %v", err)
	}
}

func TestOrchestrator_Cancelled(t *testing.T) {
	h := newHarness(t, "mgr", "a", "b")
	mgr, wa, wb := h.workerIDByName(t, "mgr"), h.workerIDByName(t, "a"), h.workerIDByName(t, "b")
	h.addMembers(t, mgr, wa, wb)
	h.agent.ok(mgr, "汇总").ok(wa, "A").ok(wb, "B")

	res, err := h.engine.Run(context.Background(), &RunRequest{
		TeamID: h.team.ID, UserText: "x",
		Cancel: func() bool { return true }, // 立即取消
	})
	if err != nil {
		t.Fatalf("编排失败: %v", err)
	}
	if res.Status != daosvc.RunStatusCancelled {
		t.Fatalf("应为 cancelled，实际 %s", res.Status)
	}
	for _, it := range res.Items {
		if it.Status != daosvc.ItemStatusCancelled {
			t.Fatalf("取消后所有派发项应为 cancelled，实际 %s", it.Status)
		}
	}
}

func TestOrchestrator_ConcurrencyLimit(t *testing.T) {
	names := []string{"mgr"}
	for i := 0; i < 8; i++ {
		names = append(names, "m"+string(rune('a'+i)))
	}
	h := newHarness(t, names...)
	ids := []string{h.workerIDByName(t, "mgr")}
	for i := 0; i < 8; i++ {
		ids = append(ids, h.workerIDByName(t, "m"+string(rune('a'+i))))
	}
	h.addMembers(t, ids...)
	h.agent.delay = 20 * time.Millisecond
	h.agent.ok(h.workerIDByName(t, "mgr"), "汇总")

	res, err := h.engine.Run(context.Background(), &RunRequest{TeamID: h.team.ID, UserText: "x"})
	if err != nil {
		t.Fatalf("编排失败: %v", err)
	}
	if len(res.Items) != 9 {
		t.Fatalf("派发项应为 9，实际 %d", len(res.Items))
	}
	if h.agent.maxPar > maxConcurrentMembers {
		t.Fatalf("并发上限应为 %d，实际峰值 %d", maxConcurrentMembers, h.agent.maxPar)
	}
	if h.agent.maxPar < 2 {
		t.Fatalf("应确实并发执行，实际峰值 %d", h.agent.maxPar)
	}
}

func TestOrchestrator_ExplicitMembers(t *testing.T) {
	h := newHarness(t, "mgr", "a", "b")
	mgr, wa, wb := h.workerIDByName(t, "mgr"), h.workerIDByName(t, "a"), h.workerIDByName(t, "b")
	h.addMembers(t, mgr, wa, wb)
	h.agent.ok(mgr, "汇总").ok(wa, "A").ok(wb, "B")

	res, err := h.engine.Run(context.Background(), &RunRequest{
		TeamID:   h.team.ID,
		UserText: "原始需求",
		// 显式只派发给 a
		Members: []MemberTask{{WorkerID: wa, Title: "只给 A", Instruction: "专属指令"}},
	})
	if err != nil {
		t.Fatalf("编排失败: %v", err)
	}
	if len(res.Items) != 1 || res.Items[0].WorkerID != wa {
		t.Fatalf("应只派发给 A，实际 %+v", res.Items)
	}
	if res.Items[0].Instruction != "专属指令" {
		t.Fatalf("指令不符: %q", res.Items[0].Instruction)
	}
	if len(h.agent.calls) != 2 { // 1 成员 + 1 汇总
		t.Fatalf("应调用 2 次，实际 %d: %v", len(h.agent.calls), h.agent.calls)
	}
}
