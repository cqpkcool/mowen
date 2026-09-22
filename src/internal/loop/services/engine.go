package services

import (
	"encoding/json"
	"errors"
	"fmt"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopnodes "github.com/mowen/mowen-go/src/internal/loop/nodes"
)

var log = common.LogOf("AgentLoopEngine")

// ErrLoopDisabled 画布未启用 / 不存在 / 处于关闭模式。
//
// 历史语义是「调用方回退内置 loop（DefaultAgent.Run）」。内置 loop 已彻底移除：
// 引擎现在会为不可用的画布自动 seeds 默认图（见 ensureRunnableGraph），
// 因此正常路径不再返回本错误；仅保留定义以兼容既有引用与测试断言。
var ErrLoopDisabled = errors.New("worker agent loop 未启用")

// Params agent loop 引擎可调参数（集中定义数值）。
type Params struct {
	CallLimit    int   // 模型调用次数上限（兜底防死循环）
	TimeLimitMs  int64 // 总时长上限（毫秒）
	ExecLimit    int   // 节点执行次数熔断上限；0 = 由 runGraph 按画布宽度自动推导
	RunRetention int   // 每 worker 保留最近运行记录数
}

// DefaultParams 默认参数（兜底硬编码，运行时由 app/impl.go 按 ConfigService 的 48h 配置覆盖）。
// CallLimit/TimeLimitMs 直接对齐「24 小时以上长任务」默认：48h 时长上限 + 20000 次模型调用上限；
// ExecLimit 留 0，交给 runGraph 按「调用上限 × 每轮节点数」推导，避免宽画布还没跑够轮数就先撞熔断。
func DefaultParams() Params {
	return Params{CallLimit: 20000, TimeLimitMs: 48 * 60 * 60 * 1000, RunRetention: 20}
}

// RunOptions agent loop 运行的可选附加项。
// 手动 run 时留空即可；聊天主链路注入 Publish（把节点事件推到 SSE 总线）、CancelCh（停止信号）、
// Images/Attachments（用户消息的图片与附件）、UserPersisted（用户消息是否已由调度器落库，避免重复落库）。
// OnComplete 仅在异步运行（RunForWorkerAsync）完成时回调，用于通知上层刷新（如发布 SSE 事件）。
type RunOptions struct {
	CancelCh      chan struct{}
	Publish       func(agentsvc.AgentEvent)
	Images        []model.ImageRef
	Attachments   []jsonx.Object
	UserPersisted bool
	OnComplete    func(run *loopdao.LoopRun)
	// Stream 聊天主链路的流式偏好（逐 token SSE）。由 RunChat 从聊天请求透传；
	// 手动画布运行不传（false），保持非流式一次性输出。
	Stream bool
	// TaskID 触发本次运行的任务 id（聊天主链路由 RequestFromTask 注入），
	// 写入 LoopRun.TaskID，使「删除任务 / 清空会话」能精确级联清理运行记录，避免孤儿数据残留。
	TaskID string
	// CancelKey 给调用方一个「不按 worker、不按 runID」的取消寻址方式：主链路传
	// CancelKey(workerID, sid)，这样引擎成为该通道的**唯一关闭者**（见 Engine.closeCancel）。
	// 空 = 不登记此索引。留空且自己 close(CancelCh) 就是 close-of-closed channel panic 的来源：
	// 引擎的 CancelByWorker 与调用方的轮询会各自关掉同一个通道。
	CancelKey string
}

// CancelKey 取消索引的键。必须带 worker 前缀：会话 id 只在 worker 内唯一，
// 只按 sid 寻址会跨 worker 撞键（停 A 的会话顺手打掉 B 的同名会话在飞 run）。
func CancelKey(workerID, sessionID string) string {
	return workerID + "|" + sessionID
}

// publishListener 把 agent 事件转发到外部 publish 回调；聊天主链路用它把节点事件推到 SSE 总线。
//
// 它同时承担「停止信号向 LoopSession 透传」的职责：Cancelled() 直接读 opts.CancelCh。
// 关键（2026-09-11 修复）：早期实现把 Cancelled() 硬编码为 false，画布路径下 LoopSession
// （模型流式读取、步进间隙的取消轮询）永远看不到取消信号，引擎只在**当前节点返回后**的
// mustAbort 检查点才生效。于是一个正在流式生成数万 token 的 model 节点会把「停止」拖后数分钟，
// 前端一直停在「生成中」。透传后停止可在流式读取中途即时生效。
type publishListener struct {
	fn       func(agentsvc.AgentEvent)
	cancelCh chan struct{}
}

func (l *publishListener) OnEvent(e agentsvc.AgentEvent) {
	if l.fn != nil {
		l.fn(e)
	}
}

// Cancelled 非阻塞读取消通道；未接停止信号（nil）时恒为 false。
func (l *publishListener) Cancelled() bool { return cancelled(l.cancelCh) }

// cancelled 非阻塞判断取消通道是否已关闭（nil 视为未取消）。
func cancelled(cancelCh chan struct{}) bool {
	if cancelCh == nil {
		return false
	}
	select {
	case <-cancelCh:
		return true
	default:
		return false
	}
}

// Deps agent loop 引擎依赖（全部为既有模块）。
type Deps struct {
	Agent    agentsvc.Agent
	Workers  daosvc.IWorkersDao
	Sessions daosvc.IWorkerSessionDao
	Config   cfg.ConfigService
	Loops    loopdao.AgentLoopDao
	Nodes    loopdao.LoopNodeDao
	Edges    loopdao.LoopEdgeDao
	Runs     loopdao.LoopRunDao
	NodeRuns loopdao.LoopNodeRunDao
	// NotifyLoopStatus 画布展示态（running / idle）**落库后**的对外广播钩子，装配层用它发 SSE 的
	// agent_loops 事件。聊天主链路的 run 不经过 web 层 handler，原先没人替它广播，于是开着的画布
	// 弹窗会一直停在开窗那一刻的锁状态（「已停止却仍显示运行中」就是这条）。
	// 必须落库后再调：前端收到事件会立刻 GET 回读 status，先推后写会读到旧值。
	// 允许为 nil（测试、以及不需要 SSE 的独立二进制）。
	NotifyLoopStatus func(workerID, status string)
}

// Engine worker agent loop 编排引擎。
//
// 关键：引擎按画布节点/连线**逐步驱动** worker 的 agent loop——每个 model 节点调一次模型（不执行工具），
// 每个 tools 节点执行上一 model 节点产出的工具调用，branch 节点按规则（含 toolcalls 条件）控制走向。
// 这样「模型↔工具」的循环完全由画布描述，实现「每个 worker 按自己的画布流程执行」。
// 复用的底层能力是 DefaultAgent 暴露的 LoopSession（单步模型调用 / 工具执行），Run 路径保持不变作回退。
//
// 节点执行逻辑已下沉到 src/internal/loop/nodes：每种节点类型有独立实现类 + Factory。
type Engine struct {
	deps   Deps
	params Params
	mu     sync.Mutex
	cancel map[string]chan struct{}
	// workerCancel: workerID -> (runID -> cancelCh)，供按 worker 批量取消（对话区「停止」）。
	workerCancel map[string]map[string]chan struct{}
	// keyCancel: RunOptions.CancelKey -> (runID -> cancelCh)，供调用方按自己给的键取消。
	// 与上面两个索引一起由 e.mu 保护，close 只发生在 closeCancel 一处。
	keyCancel map[string]map[string]chan struct{}
	// workerRuns: workerID -> 在飞 run 数。agentloop_graphs.status 是**画布级**展示态，
	// 而一个 worker 可以同时在飞多个 run（对话 inbox 的 (worker,session) 单飞只管同一会话；
	// 手动「运行画布」与任务派发各开各的 run）。没有这个计数，先完成的 run 会把仍在运行的
	// 另一个 run 的画布状态覆盖成 idle。
	workerRuns map[string]int
	// inter: RunOptions.CancelKey -> 在飞 run 的运行态，供「插话」在 run 收尾前排话进去。
	// 与上面三个取消索引同为 e.mu 保护；登记的只有 runState 指针，写入仍需过 runState.extMu，
	// 因为 pendingInject 本身归 run 的 goroutine 独占（见 runState.extMu 的注释）。
	inter   map[string]*runState
	factory *loopnodes.Factory
}

// NodeRuns 返回节点运行 DAO（供外部查询用）。
func (e *Engine) NodeRuns() loopdao.LoopNodeRunDao {
	return e.deps.NodeRuns
}

// Nodes 返回画布节点 DAO（供外部按 worker 查询节点名等布局信息用）。
func (e *Engine) Nodes() loopdao.LoopNodeDao {
	return e.deps.Nodes
}

// Runs 返回运行记录 DAO（供外部按任务链查询运行及节点运行用）。
func (e *Engine) Runs() loopdao.LoopRunDao {
	return e.deps.Runs
}

// NewEngine 构造。
func NewEngine(deps Deps, params Params) *Engine {
	return &Engine{deps: deps, params: params, cancel: map[string]chan struct{}{}, workerCancel: map[string]map[string]chan struct{}{}, keyCancel: map[string]map[string]chan struct{}{}, workerRuns: map[string]int{}, inter: map[string]*runState{}, factory: loopnodes.NewFactory()}
}

// RunForWorker 同步驱动某 worker 的 agent loop 画布（一次用户消息触发的整轮 loop）。
// 返回 (run, nil) 表示已按画布跑完；返回 (nil, ErrLoopDisabled) 表示画布未启用，调用方应回退内置 loop。
// 聊天主链路使用此同步版本（需要拿到最终 run 结果回填 ChatResult）。
func (e *Engine) RunForWorker(workerID, task, chatSessionID string, opts RunOptions) (*loopdao.LoopRun, error) {
	return e.startRun(workerID, task, chatSessionID, opts, true)
}

// RunForWorkerAsync 异步驱动画布：立即返回（status=running）的 run 句柄，真正的整轮 loop 在后台 goroutine 执行。
// 用于「手动运行」按钮——避免 HTTP 请求被整轮 LLM 调用长时间阻塞（长循环会超时/假死）。
// 运行完成后回调 opts.OnComplete（如发布 SSE 事件让前端刷新）。取消仍走 Engine.Cancel(runID)。
func (e *Engine) RunForWorkerAsync(workerID, task, chatSessionID string, opts RunOptions) (*loopdao.LoopRun, error) {
	return e.startRun(workerID, task, chatSessionID, opts, false)
}

// ensureRunnableGraph 保证 worker 手上有「一份可运行的画布」，返回 (画布, 节点, 连线)。
//
// 画布缺失 / 未启用 / 模式为 closed / 校验不通过时，自动 seeds 一份内置默认图并置为启用。
// 这是「彻底移除 DefaultAgent.Run 回退、所有对话统一走画布」的前提：历史 worker 与新建
// worker 都不会因为没有画布而无法对话，也不再有第二条执行路径可走。
//
// seeds 类型优先沿用画布自身的 loop_type（用户选定的默认类型），回退 standard；
// seeds 后仍校验不通过时再用 standard 兜底 seeds 一次。
func (e *Engine) ensureRunnableGraph(workerID string) (*loopdao.AgentLoop, []*loopdao.LoopNode, []*loopdao.LoopEdge, error) {
	loop, err := e.deps.Loops.GetByWorker(workerID)
	if err != nil {
		return nil, nil, nil, err
	}
	nodes, err := e.deps.Nodes.ListByWorker(workerID)
	if err != nil {
		return nil, nil, nil, err
	}
	edges, err := e.deps.Edges.ListByWorker(workerID)
	if err != nil {
		return nil, nil, nil, err
	}
	broken := loop == nil || !loop.Enabled || loop.Mode == loopdao.LoopModeClosed ||
		len(ValidateForRun(loop, nodes, edges)) > 0
	if !broken {
		return loop, nodes, edges, nil
	}

	// 清掉旧节点/连线后重新 seeds（与「重置为内置默认画布」同口径）。
	for _, n := range nodes {
		_ = e.deps.Nodes.Delete(n.ID)
	}
	for _, ed := range edges {
		_ = e.deps.Edges.Delete(ed.ID)
	}
	wc := e.workerConfigOf(workerID)
	loopType := loopdao.LoopTypeStandard
	if loop != nil {
		loopType = loopdao.NormalizeLoopType(loop.LoopType)
	}
	// 先 upsert 画布元信息，再 seeds 节点/连线：agentloop_nodes / agentloop_edges 的
	// worker_id 外键引用 agentloop_graphs(worker_id)，若先插节点而父行尚不存在（全新 worker
	// 从未建过画布），会直接触发 FOREIGN KEY constraint failed，导致该 worker 无法对话。
	if loop == nil {
		loop = &loopdao.AgentLoop{}
	}
	loop.WorkerID = workerID
	// 不存在则建，存在则强制置为启用 + strict（closed 也要拉起来，
	// 否则「关闭画布」会让该 worker 彻底无法对话）。
	loop.Enabled = true
	loop.Mode = loopdao.LoopModeStrict
	loop.LoopType = loopType
	loop.Status = loopdao.LoopStatusIdle
	loop.UpdatedAt = nowMs()
	saved, err := e.deps.Loops.Upsert(loop)
	if err != nil {
		return nil, nil, nil, err
	}
	if saved != nil {
		loop = saved
	}
	if err := loopdao.SeedTemplateGraph(e.deps.Nodes, e.deps.Edges, workerID, loopType, wc); err != nil {
		return nil, nil, nil, err
	}
	nodes, err = e.deps.Nodes.ListByWorker(workerID)
	if err != nil {
		return nil, nil, nil, err
	}
	edges, err = e.deps.Edges.ListByWorker(workerID)
	if err != nil {
		return nil, nil, nil, err
	}
	if v := ValidateForRun(loop, nodes, edges); len(v) > 0 && loopType != loopdao.LoopTypeStandard {
		// 选定类型的模板仍不可用 → standard 兜底再 seeds 一次。
		for _, n := range nodes {
			_ = e.deps.Nodes.Delete(n.ID)
		}
		for _, ed := range edges {
			_ = e.deps.Edges.Delete(ed.ID)
		}
		if err := loopdao.SeedDefaultGraph(e.deps.Nodes, e.deps.Edges, workerID, wc); err != nil {
			return nil, nil, nil, err
		}
		loop.LoopType = loopdao.LoopTypeStandard
		loop.UpdatedAt = nowMs()
		if saved, err := e.deps.Loops.Upsert(loop); err == nil && saved != nil {
			loop = saved
		}
		if nodes, err = e.deps.Nodes.ListByWorker(workerID); err != nil {
			return nil, nil, nil, err
		}
		if edges, err = e.deps.Edges.ListByWorker(workerID); err != nil {
			return nil, nil, nil, err
		}
	}
	log.Infof("[agentloop] worker=%s 画布不可用，已自动 seeds 默认图（type=%s，节点 %d / 连线 %d）",
		workerID, loop.LoopType, len(nodes), len(edges))
	return loop, nodes, edges, nil
}

// workerConfigOf 取 worker 配置，供默认图 seeds 时把 worker 的角色/模型/提示词/运行参数
// 复制到每个节点的干活配置（与 web 层「重置为内置默认画布」同口径）。
func (e *Engine) workerConfigOf(workerID string) loopdao.WorkerConfig {
	if e.deps.Workers == nil {
		return loopdao.WorkerConfig{}
	}
	w, err := e.deps.Workers.FindByID(workerID)
	if err != nil || w == nil {
		return loopdao.WorkerConfig{}
	}
	return loopdao.WorkerConfig{
		Role:          w.Role,
		SystemPrompt:  w.SystemPrompt,
		Mode:          w.Mode,
		ModelConfig:   w.ModelConfig,
		MemoryConfig:  w.MemoryConfig,
		Config:        w.Config,
		UserMemory:    w.UserMemory,
		ClientConfig:  w.ClientConfig,
		ReflectRole:   w.Role,
		ReflectPrompt: w.SystemPrompt,
		ReflectModel:  w.ModelConfig,
	}
}

// startRun 同步/异步统一的运行入口：先完成校验与会话构造，再按 sync 决定是原地执行还是后台执行。
func (e *Engine) startRun(workerID, task, chatSessionID string, opts RunOptions, sync bool) (*loopdao.LoopRun, error) {
	loop, nodes, edges, err := e.ensureRunnableGraph(workerID)
	if err != nil {
		return nil, err
	}
	host, err := e.deps.Workers.FindByID(workerID)
	if err != nil {
		return nil, err
	}
	if host == nil {
		return nil, common.ErrNotFound("worker 不存在: " + workerID)
	}

	// 会话：聊天主链路复用真实会话；手动运行新建会话。
	sessionID := chatSessionID
	if sessionID == "" {
		sessionID = e.newSession(host.ID)
	}
	sess := e.ensureSession(sessionID, host.ID)

	// 构造底层请求（与 runAgent 一致），供 LoopSession 复用 worker 的 model/mode/工具策略。
	modelCfg := cfg.DefaultModelConfig().Merge(host.ModelConfigJSON())
	wmode := host.Mode
	if wmode == "" {
		wmode = "assistant"
	}
	req := &agentsvc.AgentRequest{
		Worker:        host,
		Session:       sess,
		Model:         modelCfg,
		Mode:          wmode,
		Stream:        opts.Stream,
		UserPersisted: opts.UserPersisted,
		Images:        opts.Images,
		Attachments:   opts.Attachments,
	}
	listener := agentsvc.AgentListener(agentsvc.NOOP)
	// Publish 与 CancelCh 任一存在都走 publishListener：后者把停止信号透传进 LoopSession，
	// 使「停止」能在模型流式读取中途生效（见 publishListener 文档）。缺了它会退化成
	// 「等当前节点整轮跑完才停止」，长模型调用下表现为前端长时间停在「生成中」。
	if opts.Publish != nil || opts.CancelCh != nil {
		listener = &publishListener{fn: opts.Publish, cancelCh: opts.CancelCh}
	}
	ls, err := e.deps.Agent.NewLoopSession(req, listener, sessionID)
	if err != nil {
		return nil, err
	}

	run := &loopdao.LoopRun{WorkerID: workerID, Task: task, TaskID: opts.TaskID, Mode: loop.Mode, Status: loopdao.LoopStatusRunning}
	run.StartedAt, run.CreatedAt = nowMs(), nowMs()
	if _, err = e.deps.Runs.Create(run); err != nil {
		ls.Close()
		return nil, err
	}
	e.countWorkerRun(workerID, 1)
	e.updateLoopStatus(loop, loopdao.LoopStatusRunning)
	// 仅注册非 nil 的取消通道：nil 通道进入索引后 Cancel 会 close(nil) panic，且其本身
	// 也无法承载任何取消信号（未提供通道的运行按不可取消处理）。
	if opts.CancelCh != nil {
		e.mu.Lock()
		e.cancel[run.ID] = opts.CancelCh
		wm := e.workerCancel[workerID]
		if wm == nil {
			wm = map[string]chan struct{}{}
			e.workerCancel[workerID] = wm
		}
		wm[run.ID] = opts.CancelCh
		if opts.CancelKey != "" {
			km := e.keyCancel[opts.CancelKey]
			if km == nil {
				km = map[string]chan struct{}{}
				e.keyCancel[opts.CancelKey] = km
			}
			km[run.ID] = opts.CancelCh
		}
		e.mu.Unlock()
	}

	execute := func() {
		abort := e.runGraph(run, loop, host, nodes, edges, task, opts, ls, req, chatSessionID != "")
		e.mu.Lock()
		delete(e.cancel, run.ID)
		if wm := e.workerCancel[workerID]; wm != nil {
			delete(wm, run.ID)
			if len(wm) == 0 {
				delete(e.workerCancel, workerID)
			}
		}
		if km := e.keyCancel[opts.CancelKey]; km != nil {
			delete(km, run.ID)
			if len(km) == 0 {
				delete(e.keyCancel, opts.CancelKey)
			}
		}
		e.mu.Unlock()
		// 只有该 worker 最后一个在飞 run 结束才把画布收回 idle：否则并发 run 的展示态会被
		// 先完成者覆盖（表现为「明明还在跑，画布已显示空闲」）。
		e.finalizeRun(run, loop, abort, e.countWorkerRun(workerID, -1))
		if opts.OnComplete != nil {
			opts.OnComplete(run)
		}
	}

	if sync {
		defer ls.Close()
		execute()
		return run, nil
	}
	go func() {
		defer ls.Close()
		execute()
	}()
	return run, nil
}

// DeleteRunsByTaskID 级联清理某任务关联的运行记录（节点运行随外键 ON DELETE CASCADE 自动删除）。
// 供「删除任务 / 清空会话」调用；loopEngine 为 nil 时调用方已跳过，这里再判一次空防御。
func (e *Engine) DeleteRunsByTaskID(taskID string) (int, error) {
	if e == nil || e.deps.Runs == nil {
		return 0, nil
	}
	return e.deps.Runs.DeleteByTaskID(taskID)
}

// DeleteRunsBySessionID 级联清理某会话关联的运行记录（含手动运行产生的 run，其 task_id 为空）。
// 按 node_runs.session_id 反查 run_id 后删除（节点运行随外键级联删除）。
func (e *Engine) DeleteRunsBySessionID(sessionID string) (int, error) {
	if e == nil || e.deps.Runs == nil {
		return 0, nil
	}
	return e.deps.Runs.DeleteBySessionID(sessionID)
}

// runGraph 编排执行主体。panic 安全：即使节点异常退出也 finalizeRun，避免画布卡在 running。
func (e *Engine) runGraph(run *loopdao.LoopRun, loop *loopdao.AgentLoop, host *daosvc.Worker,
	nodes []*loopdao.LoopNode, edges []*loopdao.LoopEdge, task string, opts RunOptions,
	ls agentsvc.LoopSession, req *agentsvc.AgentRequest, sessionReused bool) (abort string) {

	defer func() {
		if r := recover(); r != nil {
			common.LogOf("AgentLoopEngine").Errorf("agent loop 运行异常退出 runID=%s: %v\n%s", run.ID, r, debug.Stack())
			abort = loopdao.LoopStatusError
		}
	}()

	// worker 生效的引擎上限（全局默认叠加 workers.config 覆盖）：使 worker 弹窗里配置的
	// 「agent loop 模型调用上限 / 总时长上限」对画布真正生效，而非恒用启动期烘焙的全局值。
	// deps.Config 不存在时（单测/回退路径）沿用启动期烘焙的 params.CallLimit/TimeLimitMs，保持兼容。
	callLimit := e.params.CallLimit
	timeLimitMs := e.params.TimeLimitMs
	execLimit := e.params.ExecLimit
	if e.deps.Config != nil {
		wc := cfg.NewMergedConfig(e.deps.Config, host.ConfigJSON())
		callLimit = wc.LoopMaxModelCalls()
		timeLimitMs = wc.LoopTimeLimitMs()
		execLimit = wc.LoopMaxNodeExecs()
	}

	// 建图模型：节点索引 + 出边（按 seq 升序）。
	nodeByID := map[string]*loopdao.LoopNode{}
	outEdges := map[string][]*loopdao.LoopEdge{}
	for _, n := range nodes {
		nodeByID[n.ID] = n
	}
	for _, ed := range edges {
		outEdges[ed.FromNode] = append(outEdges[ed.FromNode], ed)
	}
	for k := range outEdges {
		sortEdges(outEdges[k])
	}

	// 入口：start 节点优先；否则第一个 model/tools 节点。
	entry := ""
	for _, n := range nodes {
		if n.Type == loopdao.LoopNodeStart {
			entry = n.ID
			break
		}
	}
	if entry == "" {
		for _, n := range nodes {
			if n.Type == loopdao.LoopNodeModel || n.Type == loopdao.LoopNodeTools {
				entry = n.ID
				break
			}
		}
	}
	if entry == "" {
		entry = nodes[0].ID
	}

	// 运行态：一次 run 的可变状态统一收在 runState（见 runstate.go）——
	// 模型调用计数、上游产出/判定、产物清单，以及 e2e/plan/reflect/dialog/counts/kernel 六块
	// 跨节点共享状态（由 bind 挂到每个 NodeContext）。
	// e2e 迭代上限取配置 ai.agent.e2eMaxIterations（默认 12，worker 级可覆盖），
	// Config 缺失（测试路径）时由 NewE2EState 回落内置兜底值。
	startTime := time.Now()
	lastEndOutput := ""
	e2eMaxIter := 0
	if e.deps.Config != nil {
		e2eMaxIter = e.deps.Config.E2EMaxIterations()
	}
	st := newRunState(e2eMaxIter)
	// repl 节点起的常驻解释器进程必须随 run 收口，否则每跑一轮泄漏一个 node/python 子进程。
	defer st.kernel.CloseAll()
	// 登记「插话」索引：只有聊天主链路会带 CancelKey（手动运行画布不带，也就没有插话对象）。
	// 摘除时按指针比对，避免误删同键上后到的 run（runGraph 正常是单飞，但索引生命周期不该假设）。
	if opts.CancelKey != "" {
		e.mu.Lock()
		e.inter[opts.CancelKey] = st
		e.mu.Unlock()
		defer func() {
			e.mu.Lock()
			if e.inter[opts.CancelKey] == st {
				delete(e.inter, opts.CancelKey)
			}
			e.mu.Unlock()
		}()
	}

	// 顺序单路径漫游（控制流语义）：从入口执行当前节点 → 按路由选「下一条出边」→ 移动到该节点 →
	// 抵达 end 节点或耗尽上限即停止。这正对应「每个 worker 按自己的画布流程执行」：画布描述的就是
	// 一次 agent loop 的顺序控制流（model→tools→branch 回环…），而非 BFS 全图遍历。
	// 成环（model→branch→tools→model）在此模型下天然收敛：模型不再产出工具调用时，branch 路由到 end。
	cur := entry
	execCount := 0
	// round：画布循环「轮次」计数，仅模型节点执行时 +1；工具 / 判断 / 验证 / E2E 节点沿用上一模型轮次。
	// 落库到 agentloop_node_runs.round，供逐轮明细弹窗标题行显示「第 N 轮」（见 docs 逐轮明细树形改造需求 4.2）。
	round := 0
	// budgetTier：剩余模型调用预算已提示到第几档（见 budgetNotice），避免每轮重复注入。
	budgetTier := 0
	// nodeCap：节点执行次数熔断（见 nodeExecCap）。
	nodeCap := nodeExecCap(len(nodes), loop.MaxIterations, callLimit, execLimit)

	// 详细日志：记录本轮 agent loop 运行起点，便于事后从 server.log 还原「走了哪些节点、为何退出」。
	common.LogOf("AgentLoop").Infof("[run:start] worker=%s run=%s mode=%s task(%d字) nodes=%d edges=%d entry=%s nodeCap=%d",
		run.WorkerID, run.ID, loop.Mode, len([]rune(task)), len(nodes), len(edges), entry, nodeCap)

	for cur != "" {
		if r := e.mustAbort(opts.CancelCh, &st.calls, startTime, callLimit, timeLimitMs); r != "" {
			// 退出条件：用户取消 / 调用次数或时长超限。区分具体是哪种上限，便于事后判断。
			reason := "limit"
			switch {
			case r == loopdao.LoopStatusAborted:
				reason = "abort(用户取消)"
			case callLimit > 0 && st.calls >= callLimit:
				reason = fmt.Sprintf("limit(调用次数超限 calls=%d>=%d)", st.calls, callLimit)
			default:
				reason = fmt.Sprintf("limit(时长超限 time>=%dms)", timeLimitMs)
			}
			common.LogOf("AgentLoop").Infof("[run:exit] worker=%s run=%s reason=%s calls=%d 耗时=%s",
				run.WorkerID, run.ID, reason, st.calls, time.Since(startTime).Round(time.Millisecond))
			abort = r
			break
		}
		execCount++
		// nodeCap<=0 表示不封顶（callLimit=0 即「不限调用次数」时的推导结果），此时只由时长上限收口。
		if nodeCap > 0 && execCount > nodeCap {
			// 退出条件：节点执行次数超过上限（疑似画布成环未收敛）。
			common.LogOf("AgentLoop").Errorf("[run:exit] worker=%s run=%s reason=nodeCap(疑似画布成环未收敛) execCount=%d > cap=%d",
				run.WorkerID, run.ID, execCount, nodeCap)
			abort = loopdao.LoopStatusLimit
			run.ErrorMsg = "运行节点执行次数超过上限（疑似画布成环未收敛）"
			break
		}
		node := nodeByID[cur]
		if node == nil {
			// 退出条件：当前指针指向的节点已不存在（数据不一致）。
			common.LogOf("AgentLoop").Errorf("[run:exit] worker=%s run=%s reason=nodeNotFound cur=%s", run.WorkerID, run.ID, cur)
			break
		}
		// 轮次号必须在「节点进入」帧之前确定：ROUND 帧要等 ModelStep 开头才下发（比这里晚一次模型
		// 往返），若本帧不带轮次，前端只能靠「入口节点名重出现」猜边界 —— 意图路由画布的入口节点
		// 只跑第 1 轮，猜不出来，于是本轮模型节点的 running 行被画进上一块、它的 done 行又在新块
		// 里另起一行（同一次执行渲染两遍，且本轮推理落在上一块）。
		tcBefore := len(st.lastToolCalls)
		if node.Type == loopdao.LoopNodeModel {
			round++
			// 剩余预算告知：只在这一步确实要调模型前注入，由 model 节点随本次请求一次性带走。
			if msg := budgetNotice(callLimit, st.calls, &budgetTier); msg != "" {
				st.inject(msg)
			}
			// 插话：把 run 之外投进来的话转投给这一次模型生成。
			// 必须在这里（run 自己的 goroutine、且确认下一步真的要调模型）排空，
			// pendingInject 才仍然只有单一所有者。
			for _, t := range st.takeExternal() {
				st.inject(t)
			}
		}
		// 详细日志：进入某节点执行。
		common.LogOf("AgentLoop").Infof("[node:enter] worker=%s run=%s step=%d node=%s(%s)", run.WorkerID, run.ID, execCount, node.ID, node.Type)
		// 轨迹事件（实时）：节点进入即下发 running 态，供前端显示「当前执行节点」并加呼吸动效。
		// 规则 R1：[开始] 节点不渲染、不计入轨迹，跳过下发。
		if node.Type != loopdao.LoopNodeStart && opts.Publish != nil {
			e.publishNodeRun(opts, run.ID, node, loopdao.LoopStatusRunning, execCount, nowMs(), 0, "", "", "", false, false, round)
		}
		// 按节点执行计数（供 count 分支规则做「同一路径走过几次就走降级边」的收敛语义）。
		st.counts.Bump(node.ID)
		output, nr, finish, persistFailed := e.executeNode(run, loop, host, node, ls, req, task, startTime, opts, st, execCount, round, sessionReused)
		// 轨迹事件（完成）：节点结束下发终态与产出，供前端渲染产出、状态与条件分支选择。
		// 规则 R1：同样跳过 [开始] 节点。
		if node.Type != loopdao.LoopNodeStart && opts.Publish != nil && nr != nil {
			nodeStatus := nr.Status
			if nodeStatus == "" {
				nodeStatus = loopdao.LoopStatusDone
			}
			// hasToolCalls：本模型节点是否实际产生了工具调用（按节点级计数，非全轮累计）。
			// 前端据此区分「中间过程」与「最终答复」—— 中间过程（有工具调用）的模型输出归位到
			// 「模型思考」轨迹节点，最终答复（无工具调用）留在回复气泡。
			nodeHadTools := node.Type == loopdao.LoopNodeModel && len(st.lastToolCalls) > tcBefore
			// 最终答复模型节点：其产出已作为本轮答复落入回复气泡，轨迹节点体不再重复展示（置空）。
			nodeOutput := capOutput(nr.Output)
			if node.Type == loopdao.LoopNodeModel && !nodeHadTools {
				nodeOutput = ""
			}
			e.publishNodeRun(opts, run.ID, node, nodeStatus, execCount, nr.StartedAt, nr.EndedAt, nodeOutput, nr.JudgeJSON, nr.ErrorMsg, nodeHadTools, persistFailed, round)
		}
		if finish == "error" {
			if cancelled(opts.CancelCh) {
				// 用户主动「停止」导致的中断：流式读取中的模型调用会返回 context canceled /
				// 「用户已取消」，这属预期结果而非运行错误。按 aborted 干净收尾，避免记成
				// status=error——那会污染运行记录，并把「异常结束」语义误判（评审钩子等）。
				abort = loopdao.LoopStatusAborted
				run.ErrorMsg = "用户已停止"
				common.LogOf("AgentLoop").Infof("[run:exit] worker=%s run=%s reason=abort(用户停止) node=%s(%s)",
					run.WorkerID, run.ID, node.ID, node.Type)
				break
			}
			abort = loopdao.LoopStatusError
			// 把节点执行的真实失败原因落库到 run.ErrorMsg，
			// 否则 RunChat 与前端只能看到 status=error 而拿不到原因（根因 #2）。
			if nr != nil && nr.ErrorMsg != "" {
				run.ErrorMsg = nr.ErrorMsg
			}
			// 退出条件：节点执行失败。
			common.LogOf("AgentLoop").Errorf("[run:exit] worker=%s run=%s reason=nodeError node=%s(%s) err=%s",
				run.WorkerID, run.ID, node.ID, node.Type, run.ErrorMsg)
			break
		}
		if finish == "stopped" {
			// 退出条件：工具护栏（重复调用/停滞/取消）触发的停止。属「正常终止」而非运行错误，
			// 标记 loop 为 aborted（带具体原因，已透传自 ToolStep 的 EXIT_*），避免一次工具护栏
			// 把整个 agent loop 判死（status=error）。具体原因见 run.ErrorMsg（及 handleToolCalls 的 [loop:guard] 行）。
			abort = loopdao.LoopStatusAborted
			if nr != nil && nr.ErrorMsg != "" {
				run.ErrorMsg = nr.ErrorMsg
			}
			common.LogOf("AgentLoop").Infof("[run:exit] worker=%s run=%s reason=stopped(护栏/取消终止) node=%s(%s) cause=%s",
				run.WorkerID, run.ID, node.ID, node.Type, run.ErrorMsg)
			break
		}
		if node.Type == loopdao.LoopNodeEnd {
			// 退出条件：抵达结束节点，整轮 agent loop 正常完成。
			if output != "" {
				lastEndOutput = output
			}
			common.LogOf("AgentLoop").Infof("[run:exit] worker=%s run=%s reason=end(正常完成) finalOutput(%d字) calls=%d 耗时=%s",
				run.WorkerID, run.ID, len([]rune(lastEndOutput)), st.calls, time.Since(startTime).Round(time.Millisecond))
			break
		}
		// 路由下游：与「测试此节点」共用同一条选边逻辑（routeNextNode），真实运行与试跑零漂移。
		// env 是本节点执行完一刻的运行态快照（判定/输出/工具数/计划进度/反思与轮次计数）。
		env := st.ruleEnv(node.ID)
		next := routeNextNode(node, outEdges, nodeByID, env)
		// 详细日志：记录分支/路由选择结果（供排查「为何走到某个节点、回环是否收敛」）。
		if next != "" {
			common.LogOf("AgentLoop").Infof("[route] worker=%s run=%s from=%s(%s) -> next=%s(%s)",
				run.WorkerID, run.ID, node.ID, node.Type, next, nodeByID[next].Type)
		} else {
			common.LogOf("AgentLoop").Infof("[route] worker=%s run=%s from=%s(%s) -> next=(无合法出边，本轮结束)",
				run.WorkerID, run.ID, node.ID, node.Type)
		}
		cur = next
		// 轨迹事件（条件分支）：branch/intent 节点按运行时条件选中某条出边后下发「走了哪条」，
		// 承载选中边标签与判定理由（需求 FR-4 / §3）。意图分流的分错路必须可见——它是最好的
		// 意图分布数据集（见 docs/8种ai agent架构.md Router 一节）。
		if (node.Type == loopdao.LoopNodeBranch || node.Type == loopdao.LoopNodeIntent) && opts.Publish != nil && next != "" {
			label, reason := e.branchDecisionInfo(node, next, env)
			opts.Publish(agentsvc.Of(agentsvc.EDGE_TAKEN,
				"runId", run.ID,
				"fromNodeId", node.ID,
				"fromNodeType", node.Type,
				"fromDesc", nodeDisplayName(node),
				"toNodeId", next,
				"toDesc", nodeDisplayName(nodeByID[next]),
				"label", label,
				"reason", reason,
			))
			// 把分支路由决策一并落库到该节点的 node_run（ResponseJSON），
			// 供逐轮明细弹窗「路由决策」子项读取（见 docs 逐轮明细树形改造需求 4.3 / 4.4.6）。
			// 注意：intent 节点的 ResponseJSON 已含分类模型的完整返回，这里增量合并而非覆盖。
			if nr != nil {
				obj := jsonx.ParseObject(nr.ResponseJSON)
				if obj == nil {
					obj = jsonx.NewObject()
				}
				obj.Put("nextNode", next).Put("label", label).Put("reason", reason)
				nr.ResponseJSON = obj.JSON()
				e.deps.NodeRuns.Update(nr)
			}
		}
	}

	if lastEndOutput == "" {
		lastEndOutput = st.lastOutput
	}
	// 回写本轮实际模型调用次数（model/judge/e2e 各自产生调用时经 *Calls 自增），
	// 否则运行记录的 totalCalls 恒为 0。
	run.TotalCalls = st.calls
	run.LastOutput = lastEndOutput
	return abort
}

// executeNode 执行单个节点：创建 nodeRun，交给 loopnodes.Factory 对应的 Executor 执行，
// 然后落库。节点逻辑已全部下沉到 src/internal/loop/nodes 各实现类。
func (e *Engine) executeNode(run *loopdao.LoopRun, loop *loopdao.AgentLoop, host *daosvc.Worker,
	node *loopdao.LoopNode, ls agentsvc.LoopSession, req *agentsvc.AgentRequest, task string,
	startTime time.Time, opts RunOptions, st *runState, step int, round int, sessionReused bool) (string, *loopdao.LoopNodeRun, string, bool) {

	nr := &loopdao.LoopNodeRun{RunID: run.ID, NodeID: node.ID, NodeType: node.Type, SessionID: ls.SessionID(), Status: loopdao.LoopStatusRunning, Round: round}
	nr.StartedAt = nowMs()

	ctx := &loopnodes.NodeContext{
		Node:           node,
		NodeRun:        nr,
		Run:            run,
		Loop:           loop,
		Host:           host,
		LS:             ls,
		Req:            req,
		Task:           task,
		Step:           step,
		UserPersisted:  opts.UserPersisted,
		SessionReused:  sessionReused,
		Images:         opts.Images,
		Attachments:    opts.Attachments,
		Agent:          e.deps.Agent,
		NowMs:          nowMs,
		Persist:        true,
		NewEvalSession: e.deps.Agent.NewLoopSession,
		// model 节点在「提交前」即时落库 request_json（见 NodeContext.PersistNow）。
		PersistNodeRun: func(nr *loopdao.LoopNodeRun) { e.deps.NodeRuns.Update(nr) },
	}
	// 运行期共享状态（上游产出/判定/工具调用、产物清单、plan/reflect/dialog/counts/kernel）。
	st.bind(ctx, startTime, opts.CancelCh)
	// 节点测试模式下 Persist=false，不落库（详见 Engine.TestNode）。
	// persistFailed：Create/Update 落库失败标记，随轨迹事件以 persistError 下发——该行在库里
	// 缺失或停留在旧状态，逐轮明细会读不到本节点，需要可见而非只留在日志里。
	persistFailed := false
	if ctx.Persist {
		if _, err := e.deps.NodeRuns.Create(nr); err != nil {
			persistFailed = true
			log.Warnf("[agentloop] node_run 落库失败(create) node=%s(%s) session=%s: %v", node.ID, node.Type, ls.SessionID(), err)
		}
	}

	executor, err := e.factory.Get(node.Type)
	if err != nil {
		nr.Status = loopdao.LoopStatusError
		nr.ErrorMsg = err.Error()
		nr.EndedAt = nowMs()
		if ctx.Persist {
			if _, uerr := e.deps.NodeRuns.Update(nr); uerr != nil {
				persistFailed = true
				log.Warnf("[agentloop] node_run 落库失败(update) node=%s(%s): %v", node.ID, node.Type, uerr)
			}
		}
		return "", nr, "error", persistFailed
	}

	output, finish, execErr := executor.Execute(ctx)
	// 契约违例显式兜底：内置执行器一律经 finish="error"|"stopped"（MarkError/MarkStopped）表达失败、
	// err 恒为 nil；若某执行器返回非 nil err 却未置终态，按 error 收口，避免失败被 runGraph 吞掉继续路由。
	if execErr != nil && finish != "error" && finish != "stopped" {
		finish = "error"
		if nr.ErrorMsg == "" {
			nr.ErrorMsg = execErr.Error()
		}
		nr.Status = loopdao.LoopStatusError
	}

	if nr.Status == "" {
		nr.Status = loopdao.LoopStatusDone
	}
	nr.EndedAt = nowMs()
	if ctx.Persist {
		if _, uerr := e.deps.NodeRuns.Update(nr); uerr != nil {
			persistFailed = true
			log.Warnf("[agentloop] node_run 落库失败(update) node=%s(%s): %v", node.ID, node.Type, uerr)
		}
	}
	return output, nr, finish, persistFailed
}

// ----------------------------------------------------------- 分支路由

// branchRule 单条分支路由规则（解析自 node.BranchCondJSON.rules）。
//
// 类型与语义：
//   - always：无条件命中（兜底出口，如「无工具调用则结束」）。
//   - toolcalls：按上一 model 节点产出的工具调用数量判断（控制「模型↔工具」回环）。
//     when=any(默认) 表示有工具调用即命中；when=none 表示无工具调用才命中。
//   - judge：按最近一次判定结果（judge/validate 节点产出）的 verdict(pass/fail) 命中。
//   - score：按判定分数 >= min 命中。
//   - output：按上一节点输出包含某子串命中。
//   - intent：按意图分流节点（intent）最近一次分类标签命中（is=标签，忽略大小写）。
//   - steps：按 plan 节点的步骤队列进度选边（架构 2 Plan-and-Execute）。when=pending(默认) 仍有待办，
//     done 队列已跑完；min 可要求「至少还剩 N 步」。
//   - count：按运行期计数限轮（见 countRuleTarget）。of=exec 某节点已执行次数（node 省略时取本分支节点），
//     attempts 某判定节点累计失败次数，streak 某判定节点连续通过次数（Peer 共识），turns 多角色讨论轮数。
//     op=lt(默认)/le/gt/ge/eq 与 max（省略时取 min）比较。
type branchRule struct {
	To       string `json:"to"`
	Type     string `json:"type"`
	When     string `json:"when"`
	Min      int    `json:"min"`
	Verdict  string `json:"verdict"`
	Contains string `json:"contains"`
	Is       string `json:"is"`
	// Of/Op/Node/Max 供 count 规则使用。
	Of   string `json:"of,omitempty"`
	Op   string `json:"op,omitempty"`
	Node string `json:"node,omitempty"`
	Max  int    `json:"max,omitempty"`
}

// branchCondJSON branch 节点的条件配置（BranchCondJSON 列）。
type branchCondJSON struct {
	Rules   []branchRule `json:"rules"`
	Default string       `json:"default"`
}

// parseBranchCond 解析 branch 节点的条件配置。解析失败返回零值（无规则）。
func parseBranchCond(raw string) branchCondJSON {
	var c branchCondJSON
	if raw == "" {
		return c
	}
	_ = json.Unmarshal([]byte(raw), &c)
	return c
}

// filterBranchEdges 按 branch_cond_json 的规则，筛选命中的出边（按顺序首条命中）。
// env 为本节点执行完一刻的运行态快照（判定 / 上游输出 / 工具调用数 / 计划进度 / 计数）。
func filterBranchEdges(node *loopdao.LoopNode, outs []*loopdao.LoopEdge, env *ruleEnv) []*loopdao.LoopEdge {
	rules := parseBranchCond(node.BranchCondJSON).Rules
	if len(rules) == 0 {
		return outs // 无规则：全部放行
	}
	var hit []*loopdao.LoopEdge
	for _, ed := range outs {
		for i := range rules {
			if rules[i].To != ed.ToNode {
				continue
			}
			// 命中规则（多条规则指向同一目标时，任一命中即视为该出边命中）。
			if matchRule(&rules[i], env) {
				hit = append(hit, ed)
				break
			}
		}
	}
	return hit
}

// defaultEdge 取 branch 节点的 default 指向的出边（无则返回 nil）。
func defaultEdge(node *loopdao.LoopNode, outs []*loopdao.LoopEdge) *loopdao.LoopEdge {
	def := parseBranchCond(node.BranchCondJSON).Default
	if def == "" {
		return nil
	}
	for _, ed := range outs {
		if ed.ToNode == def {
			return ed
		}
	}
	return nil
}

// matchRule 单条分支规则是否命中。env 为运行态快照；对 nil 字段一律按「不命中」处理。
func matchRule(r *branchRule, env *ruleEnv) bool {
	if r == nil {
		return false
	}
	if env == nil {
		env = newRuleEnv(nil, "", 0)
	}
	switch r.Type {
	case "always":
		return true
	case "judge":
		return verdictHit(env.judge, r.Verdict)
	case "score":
		if env.judge == nil {
			return false
		}
		return env.judge.Score >= r.Min
	case "output":
		if r.Contains == "" {
			return true
		}
		return strings.Contains(strings.ToLower(env.output), strings.ToLower(r.Contains))
	case "toolcalls":
		// 按上一 model 节点产出的工具调用数量判断（控制「模型↔工具」回环）。
		switch r.When {
		case "none":
			return env.toolCalls == 0
		case "any", "":
			if r.Min > 0 {
				return env.toolCalls >= r.Min
			}
			return env.toolCalls > 0
		}
		if r.Min > 0 {
			return env.toolCalls >= r.Min
		}
		return env.toolCalls > 0
	case "e2e":
		// 按 E2E 测试节点的判定结果路由（pass → 通过 / fail → 回 model 修复 / skip → 不适用）。
		// E2EExecutor 执行后把 Judgment 写入 lastJudge，此处与 judge 规则语义一致。
		// skip 态：本次评估根本不适用（如非前端/JS 项目），由 normalizeJudgment 强制 Pass=true，
		// 默认模板（仅配 pass/fail）下会命中 pass→end 自动结束；用户也可显式配 verdict=skip 单独路由。
		return verdictHit(env.judge, r.Verdict)
	case "intent":
		// 按意图分流节点的分类标签路由（IntentExecutor 把结果写入 lastJudge.Intent）。
		// 未识别（标签为空）时规则不命中 → 引擎走 default/首条边兜底。
		if env.judge == nil || r.Is == "" {
			return false
		}
		return strings.EqualFold(strings.TrimSpace(env.judge.Intent), strings.TrimSpace(r.Is))
	case "steps":
		// 按 plan 节点的步骤队列进度选边：pending=还有待办（回炉做下一步），done=队列跑完（收尾）。
		// 无计划（未配 plan 节点，或 plan 未产出步骤）时 remaining=0 → 只命中 done，
		// 于是画布不会因为「没规划」而卡在等待下一步的边上。
		rem := env.plan.Remaining()
		switch r.When {
		case "done":
			return rem == 0
		case "pending", "":
			if r.Min > 0 {
				return rem >= r.Min
			}
			return rem > 0
		}
		return false
	case "count":
		// 限轮规则常与判定结论复合使用（「失败且还没到 3 轮 → 回炉」），故 verdict 可选前置门。
		if r.Verdict != "" && !verdictHit(env.judge, r.Verdict) {
			return false
		}
		got, want := countRuleTarget(r, env), r.Max
		if want == 0 {
			want = r.Min
		}
		op := r.Op
		if op == "" {
			op = "lt"
		}
		switch op {
		case "lt":
			return got < want
		case "le":
			return got <= want
		case "gt":
			return got > want
		case "ge":
			return got >= want
		case "eq":
			return got == want
		}
		return false
	default:
		return false
	}
}

// verdictHit 判定结论是否满足 verdict（pass/fail/skip，与 judge、e2e 规则同语义）。
func verdictHit(j *loopnodes.Judgment, verdict string) bool {
	if j == nil {
		return false
	}
	switch verdict {
	case "pass":
		return j.Pass
	case "fail":
		return !j.Pass
	case "skip":
		return j.Skipped
	}
	return false
}

// countRuleTarget 取 count 规则的左值（按 of 选择计数来源）。
//
// of=exec 默认目标为本分支节点自身——「这条判断被走过几次」正是限轮想要的语义；
// of=attempts/streak 目标是判定节点，node 省略时汇总所有判定节点的失败数（streak 取本分支
// 无法汇总，必须显式配 node）。
func countRuleTarget(r *branchRule, env *ruleEnv) int {
	nodeID := strings.TrimSpace(r.Node)
	switch r.Of {
	case "attempts":
		return env.reflect.TotalAttempts(nodeID)
	case "streak":
		return env.reflect.StreakOf(nodeID)
	case "turns":
		return env.dialog.TurnsOf()
	case "exec", "":
		if nodeID == "" {
			nodeID = env.nodeID
		}
		return env.counts.Of(nodeID)
	}
	return 0
}

// ----------------------------------------------------------- 轨迹事件辅助

// publishNodeRun 下发单个节点的运行轨迹事件（实时）。
// persistError=true 表示本节点的 node_run 行落库失败（Create/Update 出错），前端据此标注该行
// 在逐轮明细里可能缺失或停留在旧状态，而非静默丢失。
//
// round = 本次执行所属的模型轮次（running 与 done 两帧取同一个值）。前端按它切「第 N / M 轮」
// 轨迹块，录制器按它给轨迹行打 round —— 两者都不必再等 ROUND 帧，见调用点注释。
func (e *Engine) publishNodeRun(opts RunOptions, runID string, node *loopdao.LoopNode, status string, step int, startedAt, endedAt int64, output, judge, errMsg string, hasToolCalls, persistError bool, round int) {
	opts.Publish(agentsvc.Of(agentsvc.NODE_RUN,
		"runId", runID,
		"nodeId", node.ID,
		"nodeType", node.Type,
		"taskDesc", nodeDisplayName(node),
		"status", status,
		"step", step,
		"startedAt", startedAt,
		"endedAt", endedAt,
		"output", output,
		"judge", judge,
		"errorMsg", errMsg,
		"hasToolCalls", hasToolCalls,
		"persistError", persistError,
		"round", round,
	))
}

// capOutput 截断过长的节点产出，控制 SSE 体积（轨迹展示只需摘要，全文仍以 nodeRun 落库）。
func capOutput(s string) string {
	const capN = 1200
	r := []rune(s)
	if len(r) > capN {
		return string(r[:capN]) + "…"
	}
	return s
}

// nodeDisplayName 节点显示名：优先 taskDesc（节点级独立显示名），缺失回退类型中文标签。
// 对应需求 §6.2：名称读取自节点级独立字段，不依赖 worker config 原定义。
func nodeDisplayName(n *loopdao.LoopNode) string {
	if n == nil {
		return ""
	}
	if d := strings.TrimSpace(n.TaskDesc); d != "" {
		return d
	}
	return loopNodeTypeLabel(n.Type)
}

func loopNodeTypeLabel(t string) string {
	switch t {
	case loopdao.LoopNodeStart:
		return "开始"
	case loopdao.LoopNodeEnd:
		return "结束"
	case loopdao.LoopNodeModel:
		return "模型思考"
	case loopdao.LoopNodeTools:
		return "执行工具"
	case loopdao.LoopNodeJudge:
		return "判定"
	case loopdao.LoopNodeBranch:
		return "条件分支"
	case loopdao.LoopNodeIntent:
		return "意图分流"
	case loopdao.LoopNodeValidate:
		return "校验"
	case loopdao.LoopNodeE2E:
		return "E2E 测试"
	case loopdao.LoopNodePlan:
		return "规划"
	case loopdao.LoopNodeSummarize:
		return "观察摘要"
	case loopdao.LoopNodeCompact:
		return "上下文压缩"
	case loopdao.LoopNodeRepl:
		return "代码执行"
	}
	return t
}

// branchDecisionInfo 计算分支命中边的展示标签与判定理由。
func (e *Engine) branchDecisionInfo(node *loopdao.LoopNode, toNode string, env *ruleEnv) (string, string) {
	rules := parseBranchCond(node.BranchCondJSON).Rules
	for i := range rules {
		if rules[i].To != toNode {
			continue
		}
		if matchRule(&rules[i], env) {
			return branchRuleLabel(&rules[i]), branchRuleReason(&rules[i], env)
		}
	}
	if parseBranchCond(node.BranchCondJSON).Default == toNode {
		return "默认", "default 兜底分支"
	}
	return "分支", ""
}

// branchRuleLabel 把一条分支规则渲染成连线标签文案（对齐前端 alBranchEdgeLabel）。
func branchRuleLabel(r *branchRule) string {
	switch r.Type {
	case "toolcalls":
		if r.When == "any" {
			return "有工具"
		}
		if r.When == "none" {
			return "无工具"
		}
		return "工具"
	case "steps":
		// 进度边的读法就是「还剩几步 / 做完了没」，直接写中文而不是 steps:pending。
		if r.When == "done" {
			return "步骤已完成"
		}
		if r.Min > 0 {
			return "还剩>=" + strconv.Itoa(r.Min) + "步"
		}
		return "有待办步骤"
	case "count":
		return countRuleLabel(r)
	}
	m := map[string]string{"judge": "判定", "score": "分数", "output": "输出", "e2e": "E2E 测试", "always": "无条件", "intent": "意图", "steps": "步骤", "count": "轮次"}
	base := m[r.Type]
	if base == "" {
		base = r.Type
		if base == "" {
			base = "判定"
		}
	}
	v := ""
	if r.Verdict != "" {
		v = r.Verdict
	} else if r.Min != 0 {
		v = strconv.Itoa(r.Min)
	} else if r.Contains != "" {
		v = r.Contains
	} else if r.Is != "" {
		v = r.Is
	}
	if v != "" {
		return base + ":" + v
	}
	return base
}

// branchRuleReason 生成命中理由（便于前端展示「为什么走这条」）。
func branchRuleReason(r *branchRule, env *ruleEnv) string {
	if env == nil {
		env = newRuleEnv(nil, "", 0)
	}
	j := env.judge
	toolCalls := env.toolCalls
	switch r.Type {
	case "toolcalls":
		switch r.When {
		case "none":
			return "tool_calls=" + strconv.Itoa(toolCalls) + " == 0（无工具调用）"
		default:
			return "tool_calls=" + strconv.Itoa(toolCalls) + " > 0（有工具调用）"
		}
	case "judge":
		if j == nil {
			return "judge 结果缺失"
		}
		return "judge.pass=" + strconv.FormatBool(j.Pass) + "（score=" + strconv.Itoa(j.Score) + "）"
	case "score":
		if j == nil {
			return "judge 结果缺失"
		}
		return "score=" + strconv.Itoa(j.Score) + " >= " + strconv.Itoa(r.Min)
	case "output":
		return "output 包含 " + strconv.Quote(r.Contains)
	case "e2e":
		if j == nil {
			return "e2e 结果缺失"
		}
		return "e2e.pass=" + strconv.FormatBool(j.Pass)
	case "intent":
		if j == nil || j.Intent == "" {
			return "意图未识别（分类结果为空，走 default 兜底）"
		}
		return "intent=" + strconv.Quote(j.Intent)
	case "steps":
		rem := env.plan.Remaining()
		if r.When == "done" {
			return "计划剩余步骤=" + strconv.Itoa(rem) + "（已跑完）"
		}
		return "计划剩余步骤=" + strconv.Itoa(rem) + "（仍有待办）"
	case "count":
		op := r.Op
		if op == "" {
			op = "lt"
		}
		want := r.Max
		if want == 0 {
			want = r.Min
		}
		return countRuleDesc(r) + "=" + strconv.Itoa(countRuleTarget(r, env)) + " " + op + " " + strconv.Itoa(want)
	case "always":
		return "无条件命中"
	}
	return ""
}

// countRuleLabel count 规则的连线标签：一句话说明「在限第几轮」。
func countRuleLabel(r *branchRule) string {
	want := r.Max
	if want == 0 {
		want = r.Min
	}
	op := r.Op
	if op == "" {
		op = "lt"
	}
	unit := map[string]string{"exec": "执行", "attempts": "失败", "streak": "连过", "turns": "讨论"}[r.Of]
	if unit == "" {
		unit = "执行"
	}
	sym := map[string]string{"lt": "<", "le": "≤", "gt": ">", "ge": "≥", "eq": "="}[op]
	return unit + "轮" + sym + strconv.Itoa(want)
}

// countRuleDesc count 规则的计数来源描述（判定理由前缀）。
func countRuleDesc(r *branchRule) string {
	of := r.Of
	if of == "" {
		of = "exec"
	}
	if r.Node != "" {
		return of + "(" + r.Node + ")"
	}
	return of
}

// ----------------------------------------------------------- 助手

func (e *Engine) newSession(workerID string) string {
	id := common.IDOf("ls")
	e.ensureSession(id, workerID)
	return id
}

func (e *Engine) ensureSession(sessionID, workerID string) *daosvc.WorkerSession {
	e.deps.Sessions.Ensure(sessionID, workerID, "agent loop 运行会话", "loop_scratch")
	s, _ := e.deps.Sessions.FindByID(sessionID)
	return s
}

// nodeExecCap 推导「节点执行次数熔断」上限：引擎每执行一个节点计数 +1（含 branch/start 这类
// 不消耗模型调用的节点）。它拦的是「一圈都不调模型的画布死循环」——那种循环 calls 永远不涨，
// callLimit / timeLimit 之外的次数与时长闸门都触发不了，只能靠这道熔断。
//
// 换算关系：一轮循环往往要触碰好几个节点（model→tools→judge→branch 就是 4 次执行、1 次调用），
// 所以每轮预算 factor 至少取历史系数 8，画布更宽时取节点总数。曾经的实现是 nodeCap 直接等于
// callLimit，于是一次调用摊 3~4 次执行的默认画布跑不到 1/3 的调用预算就以「疑似画布成环」终止，
// 24h 长任务根本撑不到时长与调用次数上限。
//
// execLimit > 0（ai.loop.maxNodeExecs / worker.loopMaxNodeExecs）时以显式配置为准；
// 返回 0 表示不封顶（callLimit=0 即「不限调用次数」时的自然结果，此时由时长上限收口）。
func nodeExecCap(nodeCount, maxIterations, callLimit, execLimit int) int {
	if execLimit > 0 {
		return execLimit
	}
	factor := 8
	if nodeCount > factor {
		factor = nodeCount
	}
	if maxIterations > 0 {
		return maxIterations * factor
	}
	return callLimit * factor
}

func (e *Engine) mustAbort(cancelCh chan struct{}, calls *int, startTime time.Time, callLimit int, timeLimitMs int64) string {
	select {
	case <-cancelCh:
		return loopdao.LoopStatusAborted
	default:
	}
	if callLimit > 0 && *calls >= callLimit {
		return loopdao.LoopStatusLimit
	}
	if timeLimitMs > 0 && time.Since(startTime) >= time.Duration(timeLimitMs)*time.Millisecond {
		return loopdao.LoopStatusLimit
	}
	return ""
}

// budgetNotice 剩余模型调用预算告知：模型不知道本轮还能调几次，只会被 mustAbort 在半途硬截断，
// 留下没有结论的上下文。接近上限时提前提示，让 agent 主动收尾（长任务下表现为「提前交付 +
// 列明未尽事项」而不是「limit 中断」）。分两档（用量达 75% / 90%），每档整轮只提示一次——
// tier 由调用方持有，重复注入既占上下文也会诱导模型反复重开收尾。callLimit<=0 表示不限调用，
// 此时无预算可言，恒返回空串。
func budgetNotice(callLimit, calls int, tier *int) string {
	if callLimit <= 0 || tier == nil {
		return ""
	}
	want := 0
	switch {
	case calls*100 >= callLimit*90:
		want = 2
	case calls*100 >= callLimit*75:
		want = 1
	}
	if want <= *tier {
		return ""
	}
	*tier = want
	remain := callLimit - calls
	if remain < 0 {
		remain = 0
	}
	if want == 2 {
		return fmt.Sprintf("【预算告警】本轮 agent loop 的模型调用仅剩 %d/%d 次，即将被强制中断。"+
			"请立即收敛：在本轮就给出可直接交付的最终答复（已完成的改动清单 + 未尽事项与阻塞点），不要再发起新的工具调用。",
			remain, callLimit)
	}
	return fmt.Sprintf("【预算提醒】本轮 agent loop 的模型调用已用去 %d/%d 次（剩 %d 次）。"+
		"请开始收尾：优先把手上的步骤做完，不要开启新的探索；若无法全部完成，准备输出已完成部分与剩余事项。",
		calls, callLimit, remain)
}

// Cancel 中止正在运行的 loop（按 runID）。
func (e *Engine) Cancel(runID string) {
	e.mu.Lock()
	ch := e.cancel[runID]
	e.mu.Unlock()
	e.closeCancel(ch)
}

// CancelByWorker 中止某 worker 当前全部在飞 loop 运行（含画布手动 run）。
// 供「停止」按钮使用：对话区停止（stop-task）同时广播到该 worker 的画布运行，
// 使停止对后台 agentloop 立即生效。
func (e *Engine) CancelByWorker(workerID string) {
	e.mu.Lock()
	chans := collectChans(e.workerCancel[workerID])
	e.mu.Unlock()
	e.closeAll(chans)
}

// CancelByKey 中止某 (worker, session) 的在飞运行（键由 RunOptions.CancelKey 登记）。
//
// 与 CancelByWorker 的区别是**爆炸半径**：停一个会话不该顺手打掉同 worker 其他会话的
// 画布运行。键不存在（run 还没注册上、或已经收尾）时是空操作，因此调用方可以在
// 「取消标记已置位」之后反复调用它，等到 run 注册成功那一刻自然生效。
func (e *Engine) CancelByKey(key string) {
	if key == "" {
		return
	}
	e.mu.Lock()
	chans := collectChans(e.keyCancel[key])
	e.mu.Unlock()
	e.closeAll(chans)
}

// Interject 向某键（RunOptions.CancelKey，聊天主链路即 CancelKey(worker,session)）的在飞 run
// 投一句话，供「插话」使用：话在该 run 的**下一次模型生成**时随用户文本一起送出。
//
// 返回 false 表示这个键当前没有在飞 run（还没起来 / 已经收尾），调用方应回落成普通发送，
// 绝不能静默丢掉用户的话。真正的投递细节见 runState.pushExternal（外部信箱 vs 单所有者的
// pendingInject）。
func (e *Engine) Interject(key, text string) bool {
	if key == "" {
		return false
	}
	e.mu.Lock()
	st := e.inter[key]
	e.mu.Unlock()
	if st == nil {
		return false
	}
	return st.pushExternal(text)
}

func collectChans(m map[string]chan struct{}) []chan struct{} {
	out := make([]chan struct{}, 0, len(m))
	for _, ch := range m {
		out = append(out, ch)
	}
	return out
}

func (e *Engine) closeAll(chans []chan struct{}) {
	for _, ch := range chans {
		e.closeCancel(ch)
	}
}

// closeCancel 关闭取消通道，全进程只有这一处 close。
//
// 幂等性来自「先从索引上摘掉、再 close，两步同在 e.mu 里」：谁摘到谁关，摘不到说明这个
// 通道已被别的取消者关过（或 run 已收尾注销），直接返回。
// 反面教材（2026-09-21 panic 现场）：调用方拿到自己 make 的通道后也去 close，
// 与这里的 CancelByWorker 撞在一起 —— select{<-ch; default: close(ch)} 那类「先看再关」
// 在并发下同样会双关，只有把 close 收拢到一个持锁路径上才不会。
func (e *Engine) closeCancel(ch chan struct{}) {
	if ch == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.unindexCancelLocked(ch) {
		close(ch)
	}
}

// unindexCancelLocked 按通道身份从三个索引里摘除它，返回是否真的摘到过（= 是否该由我 close）。
// 必须在持有 e.mu 时调用。
func (e *Engine) unindexCancelLocked(ch chan struct{}) bool {
	taken := false
	for id, c := range e.cancel {
		if c == ch {
			delete(e.cancel, id)
			taken = true
		}
	}
	for wid, wm := range e.workerCancel {
		for id, c := range wm {
			if c == ch {
				delete(wm, id)
				taken = true
			}
		}
		if len(wm) == 0 {
			delete(e.workerCancel, wid)
		}
	}
	for key, km := range e.keyCancel {
		for id, c := range km {
			if c == ch {
				delete(km, id)
				taken = true
			}
		}
		if len(km) == 0 {
			delete(e.keyCancel, key)
		}
	}
	return taken
}

func (e *Engine) updateLoopStatus(loop *loopdao.AgentLoop, status string) {
	loop.Status = status
	loop.UpdatedAt = nowMs()
	e.deps.Loops.Update(loop)
	if e.deps.NotifyLoopStatus != nil {
		e.deps.NotifyLoopStatus(loop.WorkerID, status)
	}
}

// countWorkerRun 登记(delta=+1)/注销(delta=-1)一个在飞 run，返回该 worker 是否已无在飞 run。
// 引擎在测试里也可能以 &Engine{...} 直接构造（无计数图），故此处惰性建表。
func (e *Engine) countWorkerRun(workerID string, delta int) (idleNow bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.workerRuns == nil {
		e.workerRuns = map[string]int{}
	}
	e.workerRuns[workerID] += delta
	if e.workerRuns[workerID] > 0 {
		return false
	}
	delete(e.workerRuns, workerID)
	return true
}

// finalizeRun 收口一次 run：写运行记录终态，并在该 worker 已无在飞 run 时把画布收回 idle。
func (e *Engine) finalizeRun(run *loopdao.LoopRun, loop *loopdao.AgentLoop, abort string, lastWorkerRun bool) {
	switch abort {
	case loopdao.LoopStatusError:
		run.Status = loopdao.LoopStatusError
	case loopdao.LoopStatusAborted:
		run.Status = loopdao.LoopStatusAborted
	case loopdao.LoopStatusLimit:
		run.Status = loopdao.LoopStatusLimit
		// 已有具体原因（如节点执行熔断在 runGraph 里写明「疑似画布成环」）时保留，
		// 否则回落成笼统的「调用次数/时长」——覆盖掉具体原因会让运维看不出撞了哪道闸门。
		if run.ErrorMsg == "" {
			run.ErrorMsg = "运行超限（调用次数/时长）"
		}
	default:
		run.Status = loopdao.LoopStatusDone
	}
	run.EndedAt = nowMs()
	e.deps.Runs.Update(run)
	if lastWorkerRun {
		e.updateLoopStatus(loop, loopdao.LoopStatusIdle)
	}
	if _, err := e.deps.Runs.Prune(loop.WorkerID, e.params.RunRetention); err != nil {
		common.LogOf("AgentLoopEngine").Warnf("agent loop 运行记录淘汰失败 worker=%s: %v", loop.WorkerID, err)
	}
}

// sortEdges 按 seq 升序排序（确定性）。
func sortEdges(es []*loopdao.LoopEdge) {
	for i := 1; i < len(es); i++ {
		for j := i; j > 0; j-- {
			if es[j-1].Seq <= es[j].Seq {
				break
			}
			es[j-1], es[j] = es[j], es[j-1]
		}
	}
}

func nowMs() int64 { return time.Now().UnixMilli() }
