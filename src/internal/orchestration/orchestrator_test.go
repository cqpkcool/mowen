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

// fakeAgent 可编程的假执行器：按 worker id 返回预设结果，可注入延迟与并发观测。
// 只被 fakeLoopRunner 驱动（编排器唯一的执行入口是画布引擎），不再实现 Agent 接口。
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
type fakeLoopRunner struct {
	a *fakeAgent
	// gate 非空时 RunForWorker 会一直等到 CancelByKey 被调用才放行（模拟「画布正在跑，
	// 取消信号从外面进来」）。用它盯住「编排器有没有把取消转达给引擎」：一旦编排器退回
	// 自己 close(opts.CancelCh) 的老路，本 fake 收不到 CancelByKey，测试就是超时报错而不是悄悄通过。
	gate chan struct{}
	once sync.Once

	mu       sync.Mutex
	cancelCh []chan struct{}
	sawKeys  []string
}

func (l *fakeLoopRunner) RunForWorker(workerID, task, chatSessionID string, opts loopsvc.RunOptions) (*loopdao.LoopRun, error) {
	l.mu.Lock()
	l.cancelCh = append(l.cancelCh, opts.CancelCh)
	l.mu.Unlock()
	if l.gate != nil {
		select {
		case <-l.gate:
			// 真引擎收到取消后是以 aborted 收尾的，这里对齐，别让编排器误判成「跑完了」。
			return &loopdao.LoopRun{WorkerID: workerID, Task: task, Status: loopdao.LoopStatusAborted,
				ErrorMsg: "用户停止", StartedAt: 1, EndedAt: 2}, nil
		case <-time.After(8 * time.Second):
			return nil, common.ErrInternal("fakeLoopRunner: 编排器没把取消转达给引擎（CancelByKey 未触发）", nil)
		}
	}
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

// CancelByKey 记录引擎收到的取消键；gate 模式下同时放行那个卡住的 run。
func (l *fakeLoopRunner) CancelByKey(key string) {
	l.mu.Lock()
	l.sawKeys = append(l.sawKeys, key)
	l.mu.Unlock()
	if l.gate != nil {
		l.once.Do(func() { close(l.gate) })
	}
}

// seen 快照：收到的取消键，与引擎交回来的通道是否已被编排器擅自关闭。
func (l *fakeLoopRunner) seen() (keys []string, closedByCaller int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	keys = append(keys, l.sawKeys...)
	for _, ch := range l.cancelCh {
		if ch == nil {
			continue
		}
		select {
		case <-ch:
			closedByCaller++
		default:
		}
	}
	return
}

// ----------------------------------------------------------------- 测试脚手架

type harness struct {
	factory *dao.Factory
	agent   *fakeAgent
	engine  *Engine
	team    *daosvc.Team
	runner  *fakeLoopRunner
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
	runner := &fakeLoopRunner{a: agent}
	engine := NewEngine(Deps{
		Teams:    factory.Teams,
		Members:  factory.TeamMembers,
		Workers:  factory.Workers,
		Sessions: factory.Sessions,
		// 内置 Run 已移除：编排必须经画布引擎委派。
		LoopEngine: runner,
	})
	return &harness{factory: factory, agent: agent, engine: engine, team: team, runner: runner}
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
		OnItem:   func(it *Item) { seen = append(seen, it.Status) },
	})
	if err != nil {
		t.Fatalf("编排失败: %v", err)
	}
	if res.Status != StatusDone {
		t.Fatalf("状态应为 done，实际 %s", res.Status)
	}
	if res.Summary != "最终汇总：都做完了" {
		t.Fatalf("汇总不符: %q", res.Summary)
	}
	if len(res.Items) != 3 {
		t.Fatalf("派发项应为 3，实际 %d", len(res.Items))
	}
	for _, it := range res.Items {
		if it.Status != ItemDone {
			t.Fatalf("成员 %s 应成功，实际 %s / %s", it.WorkerID, it.Status, it.Error)
		}
	}
	if len(seen) != 3 {
		t.Fatalf("OnItem 应回调 3 次，实际 %d", len(seen))
	}

	// 运行态不落库：一次请求内完成，UI 直接消费返回值。
	// 这里改为校验派发用的独立临时会话（不污染成员主会话/用户会话）：
	// 每个成员各 1 个；manager 同时也是成员，故为「派发 1 + 汇总 1」。
	for _, tc := range []struct {
		workerID string
		want     int
	}{
		{mgr, 2}, {wa, 1}, {wb, 1},
	} {
		if n := h.factory.Sessions.CountByWorker(tc.workerID); n != tc.want {
			t.Fatalf("worker %s 的临时会话数应为 %d，实际 %d", tc.workerID, tc.want, n)
		}
	}
	byWorker := map[string]string{}
	for _, it := range res.Items {
		byWorker[it.WorkerID] = it.Output
	}
	if byWorker[wa] != "A 的产出" || byWorker[wb] != "B 的产出" {
		t.Fatalf("成员产出不符: %+v", byWorker)
	}
	// manager 汇总的输入应包含各成员产出（直接校验 prompt 构造函数）
	prompt := buildSummaryPrompt("把登录页做完", res.Items)
	if !strings.Contains(prompt, "A 的产出") || !strings.Contains(prompt, "B 的产出") {
		t.Fatalf("汇总输入应包含各成员产出:\n%s", prompt)
	}
}

func TestBuildSummaryPrompt(t *testing.T) {
	p := buildSummaryPrompt("原始需求", []*Item{
		{WorkerID: "w1", Title: "前端", Status: ItemDone, Output: "表单完成"},
		{WorkerID: "w2", Title: "后端", Status: ItemFailed, Error: "模型 401"},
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
	if res.Status != StatusDone {
		t.Fatalf("部分失败应为 done，实际 %s", res.Status)
	}
	var failed, done int
	for _, it := range res.Items {
		switch it.Status {
		case ItemFailed:
			failed++
			if it.Error != "模型 401" {
				t.Fatalf("失败原因不符: %q", it.Error)
			}
		case ItemDone:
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
	if res.Status != StatusFailed {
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
	if res.Status != StatusCancelled {
		t.Fatalf("应为 cancelled，实际 %s", res.Status)
	}
	for _, it := range res.Items {
		if it.Status != ItemCancelled {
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

// TestCancelGoesThroughEngineAndNeverClosesChannel 团队委派的取消必须「转达给引擎」，
// 而不是编排器自己 close(RunOptions.CancelCh)。
//
// 那个通道同时登记在引擎的 worker/key 索引里，worker 级「停止」(CancelByWorker) 也会关它。
// 两处都关就是 `panic: close of closed channel`，而 panic 在 goroutine 里 → 整个进程退出码 2，
// 所有在飞会话一起没了（2026-09-21 现场）。所以这里两头都钉住：
//   - CancelByKey 必须被调到，且键是 worker|session（能精确寻址，不是整 worker 扫射）；
//   - 编排器交回来的那个通道在编排侧绝不能处于已关闭状态。
func TestCancelGoesThroughEngineAndNeverClosesChannel(t *testing.T) {
	h := newHarness(t, "mgr", "a")
	mgr, wa := h.workerIDByName(t, "mgr"), h.workerIDByName(t, "a")
	h.addMembers(t, mgr, wa)
	h.agent.ok(mgr, "汇总").ok(wa, "A 的产出")

	h.runner.gate = make(chan struct{}) // 让画布运行卡住在飞态，直到取消转达到引擎
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := h.engine.Run(ctx, &RunRequest{TeamID: h.team.ID, UserText: "做点事"})
		done <- err
	}()

	time.Sleep(80 * time.Millisecond) // run 已进入 RunForWorker（gate 未开，必然还卡着）
	cancel()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("编排不应报错，实际 %v", err)
		}
	case <-time.After(12 * time.Second):
		t.Fatal("取消后编排没有收尾：CancelByKey 未把 run 放行")
	}

	keys, closed := h.runner.seen()
	if len(keys) == 0 {
		t.Fatal("取消没有转达到引擎（CancelByKey 一次都没被调用）")
	}
	for _, k := range keys {
		if !strings.HasPrefix(k, mgr+"|") && !strings.HasPrefix(k, wa+"|") {
			t.Fatalf("取消键必须是 CancelKey(workerID, sessionID)，实际 %q（worker=%s/%s）", k, mgr, wa)
		}
	}
	if closed > 0 {
		t.Fatalf("编排器自己 close 了 %d 个引擎的取消通道：与 CancelByWorker 撞成双关 panic", closed)
	}
}
