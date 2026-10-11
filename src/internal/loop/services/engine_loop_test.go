package services_test

import (
	"errors"
	"strconv"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/compaction"
	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// stubCompact 测试桩的「节点压缩入口」能力位：内嵌进各受控 LoopSession，记下 model 节点交来的
// 压缩口径（模式 + 参数覆盖 + 审计归属）。
//
// 为什么桩需要它：model 节点的压缩入口靠能力探测（compaction.Configurer）拿口径，探测不到时那一轮
// 只是「没有画布归属的压缩」（回落 worker 口径与 auto），节点不会报错——所以这一位不是为了让画布跑通，
// 而是**唯一能断言「面板上填的参数有没有真的走到压缩入口」的出口**（引擎级用例见
// engine_compact_canvas_test.go）。删掉它，「填了等于没填」这个本轮改造的起因就重新没人报警了。
//
// 反过来：**不要**为了让测试好写而把节点改成「探测不到就报错」以外的形态（例如替桩造一份配置），
// 那等于把判据的第二份实现塞进测试。
type stubCompact struct {
	compactCalls []stubCompactCall
}

type stubCompactCall struct {
	Mode      string
	Overrides jsonx.Object
	Scope     compaction.Scope
}

func (s *stubCompact) SetNodeCompaction(in compaction.NodeConfig) {
	s.compactCalls = append(s.compactCalls, stubCompactCall{Mode: in.Mode, Overrides: in.Overrides, Scope: in.Scope})
}

// CompactionEffective 回零值：桩没有真实配置层，「覆盖后到底生效成什么数」由 agent/impl 那侧的
// 判据用例覆盖，这里再造一份就是把假数据当真值。
func (s *stubCompact) CompactionEffective() compaction.Effective { return compaction.Effective{} }

// TakeLastCompaction 恒 nil：桩会话没真压过历史，也就没有摘要调用要向 run 级计数交代。
func (s *stubCompact) TakeLastCompaction() *compaction.Report { return nil }

var _ compaction.Configurer = (*stubCompact)(nil)

// scriptedLS 受控 LoopSession：第 1 次 ModelStep 产出工具调用，第 2 次产出纯文本；记录调用序列。
// 用于验证「画布真正驱动 agent loop」——而非把整轮循环甩给 DefaultAgent.Run。
type scriptedLS struct {
	stubCompact
	calls []string
	n     int
}

func (s *scriptedLS) ModelStep(userText string) (*model.ChatResponse, error) {
	s.n++
	s.calls = append(s.calls, "model#"+strconv.Itoa(s.n))
	if s.n == 1 {
		return &model.ChatResponse{Content: "让我查一下", ToolCalls: []model.ToolCall{{ID: "c1", Name: "search", Arguments: "{}"}}}, nil
	}
	return &model.ChatResponse{Content: "最终答案"}, nil
}
func (s *scriptedLS) ToolStep(calls []model.ToolCall) (bool, string, error) {
	s.calls = append(s.calls, "tool#"+strconv.Itoa(len(calls)))
	return false, "", nil
}
func (s *scriptedLS) SessionID() string { return "sess-test" }
func (s *scriptedLS) Close()            {}

type fakeAgentLoop struct{ ls agentsvc.LoopSession }

func (a *fakeAgentLoop) NewLoopSession(req *agentsvc.AgentRequest, l agentsvc.AgentListener, sid string) (agentsvc.LoopSession, error) {
	return a.ls, nil
}

type fakeWorkers struct {
	daosvc.IWorkersDao
	w *daosvc.Worker
}

func (f *fakeWorkers) FindByID(id string) (*daosvc.Worker, error) { return f.w, nil }

type fakeSessions struct {
	daosvc.IWorkerSessionDao
	// ensureErr 非空时让 Ensure 如实失败，用来验「会话行建不出来就别开跑」。
	// failFirst 把失败限定在**第一次**调用上：手动运行那条路上 newSession 与 startRun
	// 会连着确认同一个会话，两处各是一道闸 —— 让第一次失败、第二次成功，才分得清漏的是哪一道。
	ensureErr error
	failFirst bool
	calls     int
}

func (f *fakeSessions) Ensure(sid, wid, title, mode string) (*daosvc.WorkerSession, error) {
	f.calls++
	if f.ensureErr != nil && (!f.failFirst || f.calls == 1) {
		return nil, f.ensureErr
	}
	return &daosvc.WorkerSession{ID: sid, WorkerID: wid}, nil
}
func (f *fakeSessions) FindByID(sid string) (*daosvc.WorkerSession, error) {
	return &daosvc.WorkerSession{ID: sid}, nil
}

// TestEngineDrivesCanvasLoop 验证：默认 agent loop 画布（start→model→branch→{tools,end}，tools→model 回环）
// 被引擎按图真实驱动——model 被调用两次（首轮带工具调用→tools 节点执行→回环到 model→次轮无工具→end），
// 而不是由某个节点一把跑完整个内置 loop。这正是「每个 worker 按自己的画布流程执行」的落点。
func TestEngineDrivesCanvasLoop(t *testing.T) {
	dir := t.TempDir()
	// 用生产 DataStore 打开 DB（DSN 含 WAL + busy_timeout，单连接 + 全局互斥锁，
	// 与运行期完全一致，避免裸 sql.Open 在单连接下死锁）。
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()
	// 测试绕过 Windows WAL -shm 单句柄锁在「纯 CPU 回环写（无 LLM 网络 I/O 间隔）」下的竞争死锁：
	// 生产环境 MaxOpenConns(1) 因真实 LLM 调用天然插入 I/O 间隔而稳定；单元测试里受控 LoopSession
	// 瞬时返回，需放开连接池让驱动可用多句柄规避该竞争。不影响被测引擎逻辑。
	db.SetMaxOpenConns(4)

	// agentloop_graphs.worker_id 外键引用 workers.id，需先有父行。
	wid := "w-test"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "test-worker", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}

	g, n, e, r, rn := loopdao.NewSqliteLoopDaos(db)
	if err := loopdao.SeedDefaultAgentLoop(db, wid, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}

	ls := &scriptedLS{}
	agent := &fakeAgentLoop{ls: ls}
	w := &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}
	workers := &fakeWorkers{w: w}
	sessions := &fakeSessions{}

	eng := services.NewEngine(services.Deps{
		Agent: agent, Workers: workers, Sessions: sessions,
		Loops: g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, services.DefaultParams())

	run, err := eng.RunForWorker(wid, "任务", "", services.RunOptions{})
	if err != nil {
		t.Fatalf("RunForWorker error: %v", err)
	}
	if run.Status != loopdao.LoopStatusDone {
		t.Fatalf("期望 run 完成(done)，实际=%s err=%s", run.Status, run.ErrorMsg)
	}

	// 关键断言：画布真正驱动了「模型↔工具」循环。
	// 序列必须是 model#1 → tool#1 → model#2：首轮 model 产出工具调用，branch 路由到 tools 执行，
	// 回环到 model 做次轮（无工具调用），branch 路由到 end。
	want := []string{"model#1", "tool#1", "model#2"}
	if len(ls.calls) != len(want) {
		t.Fatalf("调用序列应为 %v，实际 %v", want, ls.calls)
	}
	for i := range want {
		if ls.calls[i] != want[i] {
			t.Fatalf("调用序列应为 %v，实际 %v（画布未真正驱动循环）", want, ls.calls)
		}
	}
}

// stoppingLS 受控 LoopSession：ModelStep 首轮产出工具调用，ToolStep 直接返回 stop=true，
// 模拟「工具护栏（重复调用/停滞/取消）触发终止」的底层信号。
type stoppingLS struct {
	calls []string
	n     int
}

func (s *stoppingLS) ModelStep(userText string) (*model.ChatResponse, error) {
	s.n++
	s.calls = append(s.calls, "model#"+strconv.Itoa(s.n))
	return &model.ChatResponse{Content: "让我查一下", ToolCalls: []model.ToolCall{{ID: "c1", Name: "search", Arguments: "{}"}}}, nil
}
func (s *stoppingLS) ToolStep(calls []model.ToolCall) (bool, string, error) {
	s.calls = append(s.calls, "tool#stop")
	return true, "loop_detected", nil // 模拟护栏触发停止（透传 EXIT 原因）
}
func (s *stoppingLS) SessionID() string { return "sess-stop" }
func (s *stoppingLS) Close()            {}

// TestEngineToolStopIsCleanAbort 验证：工具护栏触发 stop 时，整轮 agent loop 以「干净终止」
// （status=aborted，带原因）收尾，而不会被判死为 status=error。修复前 tools 节点把 stop 当成
// 运行错误，导致一次工具护栏就把整个 agent loop 中断（status=error）。
func TestEngineToolStopIsCleanAbort(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()
	db.SetMaxOpenConns(4)

	wid := "w-stop"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "test-worker", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}

	g, n, e, r, rn := loopdao.NewSqliteLoopDaos(db)
	if err := loopdao.SeedDefaultAgentLoop(db, wid, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}

	ls := &stoppingLS{}
	agent := &fakeAgentLoop{ls: ls}
	w := &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}
	workers := &fakeWorkers{w: w}
	sessions := &fakeSessions{}

	eng := services.NewEngine(services.Deps{
		Agent: agent, Workers: workers, Sessions: sessions,
		Loops: g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, services.DefaultParams())

	run, err := eng.RunForWorker(wid, "任务", "", services.RunOptions{})
	if err != nil {
		t.Fatalf("RunForWorker error: %v", err)
	}
	if run.Status == loopdao.LoopStatusError {
		t.Fatalf("工具护栏 stop 不应被判死为 error，实际 status=%s err=%s", run.Status, run.ErrorMsg)
	}
	if run.Status != loopdao.LoopStatusAborted {
		t.Fatalf("期望 run 干净终止(aborted)，实际=%s err=%s", run.Status, run.ErrorMsg)
	}
	if run.ErrorMsg == "" {
		t.Fatalf("干净终止应保留原因（工具执行触发停滞/取消，已终止），实际 ErrorMsg 为空")
	}
}

// blockingLS 受控 LoopSession：ModelStep 进入后阻塞，直到测试放行。
// 用于在「模型调用进行中」这一时刻断言停止信号是否已透传到 LoopSession 的 listener。
type blockingLS struct {
	entered chan struct{}
	release chan struct{}
}

func (s *blockingLS) ModelStep(string) (*model.ChatResponse, error) {
	select {
	case s.entered <- struct{}{}:
	default:
	}
	<-s.release
	return &model.ChatResponse{Content: "ok"}, nil
}
func (s *blockingLS) ToolStep([]model.ToolCall) (bool, string, error) { return false, "", nil }
func (s *blockingLS) SessionID() string                               { return "sess-cancel" }
func (s *blockingLS) Close()                                          {}

// capturingAgent 记录引擎下发给 LoopSession 的 listener，供取消透传断言。
type capturingAgent struct {
	ls       agentsvc.LoopSession
	listener agentsvc.AgentListener
}

func (a *capturingAgent) Run(req *agentsvc.AgentRequest, l agentsvc.AgentListener) *agentsvc.ChatResult {
	return &agentsvc.ChatResult{Success: true}
}
func (a *capturingAgent) NewLoopSession(req *agentsvc.AgentRequest, l agentsvc.AgentListener, sid string) (agentsvc.LoopSession, error) {
	a.listener = l
	return a.ls, nil
}

// TestEngineCancelProbeReachesLoopSession 守护「停止信号必须透传到 LoopSession」。
// 回归背景（2026-09-11）：引擎曾给 LoopSession 下发一个 Cancelled() 恒为 false 的 listener，
// 于是用户点「停止」后，正在流式生成的 model 节点要整轮跑完才生效（前端长时间停在「生成中」）。
func TestEngineCancelProbeReachesLoopSession(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()
	db.SetMaxOpenConns(4)

	wid := "w-cancel-probe"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "test-worker", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	g, n, e, r, rn := loopdao.NewSqliteLoopDaos(db)
	if err := loopdao.SeedDefaultAgentLoop(db, wid, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}

	ls := &blockingLS{entered: make(chan struct{}, 1), release: make(chan struct{})}
	agent := &capturingAgent{ls: ls}
	w := &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}
	eng := services.NewEngine(services.Deps{
		Agent: agent, Workers: &fakeWorkers{w: w}, Sessions: &fakeSessions{},
		Loops: g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, services.DefaultParams())

	cancelCh := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = eng.RunForWorker(wid, "任务", "", services.RunOptions{CancelCh: cancelCh})
	}()

	select {
	case <-ls.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("ModelStep 未在 5s 内进入（引擎未驱动到 model 节点）")
	}
	if agent.listener == nil {
		t.Fatal("引擎未向 NewLoopSession 下发 listener")
	}
	if agent.listener.Cancelled() {
		t.Fatal("尚未请求停止，listener.Cancelled() 不应为 true")
	}
	// 关闭停止通道 = 用户点「停止」。引擎下发给 LoopSession 的 listener 必须立刻可见取消，
	// 这是模型流式读取（readSSE）能即时中断、前端不再久挂「生成中」的前提。
	close(cancelCh)
	if !agent.listener.Cancelled() {
		t.Fatal("关闭 CancelCh 后 listener.Cancelled() 应立刻为 true：停止信号未透传到 LoopSession")
	}
	close(ls.release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunForWorker 未在停止后及时返回")
	}
}

// cancelErrLS 受控 LoopSession：ModelStep 进入后阻塞，放行后返回「取消类错误」——
// 模拟流式读取中途被取消时，底层模型客户端返回的 context canceled / 用户已取消。
type cancelErrLS struct {
	entered chan struct{}
	release chan struct{}
}

func (s *cancelErrLS) ModelStep(string) (*model.ChatResponse, error) {
	select {
	case s.entered <- struct{}{}:
	default:
	}
	<-s.release
	return nil, errors.New("context canceled")
}
func (s *cancelErrLS) ToolStep([]model.ToolCall) (bool, string, error) { return false, "", nil }
func (s *cancelErrLS) SessionID() string                               { return "sess-cancel-err" }
func (s *cancelErrLS) Close()                                          {}

// TestEngineUserCancelEndsAsAborted 守护「用户停止≠运行错误」。
// 回归背景（2026-09-11）：停止信号透传后，流式模型调用会立刻返回 context canceled，
// 若不加区分会把整轮 loop 记成 status=error，污染运行记录并误触「异常结束」语义。
func TestEngineUserCancelEndsAsAborted(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()
	db.SetMaxOpenConns(4)

	wid := "w-cancel-abort"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "test-worker", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	g, n, e, r, rn := loopdao.NewSqliteLoopDaos(db)
	if err := loopdao.SeedDefaultAgentLoop(db, wid, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}

	ls := &cancelErrLS{entered: make(chan struct{}, 1), release: make(chan struct{})}
	agent := &capturingAgent{ls: ls}
	w := &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}
	eng := services.NewEngine(services.Deps{
		Agent: agent, Workers: &fakeWorkers{w: w}, Sessions: &fakeSessions{},
		Loops: g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, services.DefaultParams())

	cancelCh := make(chan struct{})
	type res struct {
		run *loopdao.LoopRun
		err error
	}
	done := make(chan res, 1)
	go func() {
		run, err := eng.RunForWorker(wid, "任务", "", services.RunOptions{CancelCh: cancelCh})
		done <- res{run: run, err: err}
	}()

	select {
	case <-ls.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("ModelStep 未在 5s 内进入")
	}
	close(cancelCh) // 用户点「停止」
	close(ls.release)

	var got res
	select {
	case got = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunForWorker 未在停止后及时返回")
	}
	if got.err != nil {
		t.Fatalf("RunForWorker error: %v", got.err)
	}
	if got.run.Status != loopdao.LoopStatusAborted {
		t.Fatalf("用户停止应干净终止(aborted)，实际 status=%s err=%s", got.run.Status, got.run.ErrorMsg)
	}
	if got.run.ErrorMsg != "用户已停止" {
		t.Fatalf("用户停止的 run.ErrorMsg 应为「用户已停止」，实际=%q", got.run.ErrorMsg)
	}
}
