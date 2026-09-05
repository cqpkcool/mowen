package services

import (
	"encoding/json"
	"fmt"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	msvc "github.com/mowen/mowen-go/src/internal/memory/services"
	"github.com/mowen/mowen-go/src/internal/reflect/dao"
)

// Params 反思模块可调参数（对齐需求附录 A 的 P-*，仅此一处集中定义数值）。
type Params struct {
	MaxReviewsDefault int    // P-1=3
	PassScoreDefault  int    // P-2=80
	IssueLimit        int    // P-3=3
	ExhaustAction     string // P-7=continue
	ParseRetry        int    // P-18=1
	CallLimit         int    // P-19 总模型调用次数上限
	TimeLimitMs       int64  // P-19 总时长上限（毫秒）
	RunRetention      int    // P-9=20
	SmartModel        string // P-8 智能判断模型（空=沿用员工模型）
}

// DefaultParams 见需求附录 A 默认值的「建议起点」。
func DefaultParams() Params {
	return Params{
		MaxReviewsDefault: 3,
		PassScoreDefault:  80,
		IssueLimit:        3,
		ExhaustAction:     "continue",
		ParseRetry:        1,
		CallLimit:         60,
		TimeLimitMs:       20 * 60 * 1000,
		RunRetention:      20,
		SmartModel:        "",
	}
}

// Deps 编排引擎依赖。全部为既有模块，不新建执行体（X-1）。
type Deps struct {
	Agent       agentsvc.Agent
	Memory      msvc.MemoryStore
	Sessions    daosvc.IWorkerSessionDao
	Workers     daosvc.IWorkersDao
	Config      cfg.ConfigService
	Graphs      dao.GraphDao
	Nodes       dao.NodeDao
	Edges       dao.EdgeDao
	Runs        dao.RunDao
	NodeRuns    dao.NodeRunDao
	Reflections dao.ReflectionDao
}

// Engine 反思编排引擎。复用 worker 的 agent loop（agentsvc.Agent.Run），
// 仅按节点切换 Worker 配置 + 同一 Session 累积上下文（R-2/X-1）。
type Engine struct {
	deps   Deps
	params Params
	mu     sync.Mutex
	cancel map[string]chan struct{}
	// dynamicSkips 运行中途人工指定跳过（R-80）：runID -> (nodeID -> reason)。
	// 仅在节点尚未开始执行时由 SkipNode 写入；executeNode 到达该节点时按 R-53 直通。
	// 由 mu 保护；runGraph 收尾时清理对应 runID 的条目。
	dynamicSkips map[string]map[string]string
}

// NewEngine 构造。
func NewEngine(deps Deps, params Params) *Engine {
	return &Engine{deps: deps, params: params, cancel: map[string]chan struct{}{}, dynamicSkips: map[string]map[string]string{}}
}

// ExecuteOptions 一次图运行的输入。
type ExecuteOptions struct {
	WorkerID string
	GraphID  string
	Task     string
	// ChatSessionID 非空时，图跑在该聊天会话上（R-71：答案回流、上下文共享）；
	// 为空则每分支新建独立会话。
	ChatSessionID string
	// CloneSessionID 非空且 ChatSessionID 为空时，主分支跑在「该会话的克隆」上：
	// 继承 worker 刚跑完的上下文继续干活（反思接力 R-61），但不把接力的中间过程写回人的聊天记录。
	CloneSessionID string
	// Mode 覆盖图自身模式（智能模式判断失败降级为严格时由调用方传入 strict）。
	Mode string
	// OnProgress 可选回调：反思执行过程中在关键节点调用，用于将进度事件转发到主会话 SSE 总线，
	// 让前端聊天窗体能实时展示自检过程内容（而非只显示 start/done 两帧）。
	// eventType 为 "node_start" / "revise_done" / "judge_done" / "node_done" / "error"；
	// data 携带节点信息、产出内容、判定结果等上下文。可为 nil（不转发进度）。
	OnProgress func(eventType string, data jsonx.Object)
	// StreamTarget 非空时，反思 agent loop 的流式帧（content/reasoning/tool_call 等）
	// 会通过此函数发布到原始会话 SSE 总线，前端复用现有帧渲染管线实时展示完整自检过程
	// （工具调用可折叠、内容逐字输出、推理过程等），而非仅显示进度标签。
	// DB 层面中间轮次仍落在克隆会话上（不污染人的聊天记录）。
	StreamTarget func(agentsvc.AgentEvent)
}

// WithProgressCallback 构造 ExecuteAfterWorker / Execute 的选项：注入进度回调。
// 回调参数 eventType 为 "node_start" / "revise_done" / "judge_done" / "node_done" / "error"；
// data 携带节点信息、产出内容、判定结果等上下文。
func WithProgressCallback(cb func(eventType string, data jsonx.Object)) func(*ExecuteOptions) {
	return func(o *ExecuteOptions) {
		o.OnProgress = cb
	}
}

// WithStreamTarget 构造选项：注入流式输出目标，让反思 agent loop 的帧发布到原始会话 SSE 总线。
func WithStreamTarget(fn func(agentsvc.AgentEvent)) func(*ExecuteOptions) {
	return func(o *ExecuteOptions) {
		o.StreamTarget = fn
	}
}

// runPlan 一次图运行的预计算产物（beginRun 算出，runGraph 消费）。
type runPlan struct {
	graph         *dao.Graph
	host          *daosvc.Worker
	nodes         []*dao.Node
	edges         []*dao.Edge
	mode          string
	skipSet       map[string]string
	cancelCh      chan struct{}
	chatSessionID string // 非空则主分支跑在聊天会话上（R-71）
	cloneSessionID string // 非空（且 chatSessionID 为空）则主分支跑在该会话的克隆上（R-61 接力）
	onProgress    func(eventType string, data jsonx.Object) // 进度回调（可为 nil）
	streamTarget  func(agentsvc.AgentEvent)                // 流式输出目标（可为 nil；非空时 agent loop 帧发布到原始会话 SSE 总线）
}

// Execute 同步执行一次图运行（测试 / 直接调用）。返回最终运行记录。
func (e *Engine) Execute(opts ExecuteOptions) (*dao.Run, error) {
	run, plan, err := e.beginRun(opts)
	if err != nil {
		return run, err
	}
	e.runGraph(run, plan)
	return run, nil
}

// Submit 异步提交一次图运行：立即返回已落库的 run（status=running），编排在 goroutine 内完成。
// HTTP 触发应走此路径，避免阻塞请求线程；前端通过轮询 /runs 或 SSE 事件观察进度。
func (e *Engine) Submit(opts ExecuteOptions) (*dao.Run, error) {
	run, plan, err := e.beginRun(opts)
	if err != nil {
		return run, err
	}
	go e.runGraph(run, plan)
	return run, nil
}

// PreviewSmart 仅做智能模式的开工前裁剪预览（R-55），不真正运行。
// 返回会被跳过的节点 id→原因，以及是否整图跳过；降级严格时返回空跳过（无跳过）。
func (e *Engine) PreviewSmart(opts ExecuteOptions) (map[string]string, bool, error) {
	graph, err := e.deps.Graphs.FindByID(opts.GraphID)
	if err != nil {
		return nil, false, err
	}
	if graph == nil {
		return nil, false, common.ErrNotFound("反思图不存在: " + opts.GraphID)
	}
	if graph.Mode != dao.GraphModeSmart {
		return nil, false, common.ErrBadRequest("仅智能模式支持裁剪预览")
	}
	host, err := e.deps.Workers.FindByID(graph.WorkerID)
	if err != nil {
		return nil, false, err
	}
	if host == nil {
		return nil, false, common.ErrNotFound("宿主员工不存在: " + graph.WorkerID)
	}
	nodes, err := e.deps.Nodes.ListByGraph(graph.ID)
	if err != nil {
		return nil, false, err
	}
	skip, skipAll, degraded := e.smartDecision(&dao.Run{WorkerID: graph.WorkerID, GraphID: graph.ID, Task: opts.Task, Mode: graph.Mode}, graph, host, nodes, opts.Task)
	if degraded {
		return map[string]string{}, false, nil
	}
	return skip, skipAll, nil
}

// beginRun 预校验 + 建运行记录 + 智能裁剪决策，返回 (run, plan, err)。
// err != nil 时 run 可能非 nil（如校验未过已落库 rejected 记录），调用方据此返回。
func (e *Engine) beginRun(opts ExecuteOptions) (*dao.Run, *runPlan, error) {
	graph, err := e.deps.Graphs.FindByID(opts.GraphID)
	if err != nil {
		return nil, nil, err
	}
	if graph == nil {
		return nil, nil, common.ErrNotFound("反思图不存在: " + opts.GraphID)
	}
	nodes, err := e.deps.Nodes.ListByGraph(graph.ID)
	if err != nil {
		return nil, nil, err
	}
	edges, err := e.deps.Edges.ListByGraph(graph.ID)
	if err != nil {
		return nil, nil, err
	}

	mode := opts.Mode
	if mode == "" {
		mode = graph.Mode
	}
	if mode == dao.GraphModeClosed {
		return nil, nil, common.ErrBadRequest("图处于关闭模式，不能运行")
	}

	// E1：运行前校验。
	violations := ValidateForRun(graph, nodes, edges)
	if len(violations) > 0 {
		run := &dao.Run{WorkerID: graph.WorkerID, GraphID: graph.ID, Task: opts.Task, Mode: mode, Status: dao.GraphStatusRejected}
		msgs := make([]string, 0, len(violations))
		for _, v := range violations {
			msgs = append(msgs, v.Code+": "+v.Message)
		}
		run.ErrorMsg = strings.Join(msgs, "；")
		run.StartedAt, run.EndedAt, run.CreatedAt = nowMs(), nowMs(), nowMs()
		if _, e2 := e.deps.Runs.Create(run); e2 != nil {
			return nil, nil, e2
		}
		e.updateGraphStatus(graph, dao.GraphStatusRejected, run.Status)
		return run, nil, common.ErrBadRequest("图校验未通过：" + run.ErrorMsg)
	}

	host, err := e.deps.Workers.FindByID(graph.WorkerID)
	if err != nil {
		return nil, nil, err
	}
	if host == nil {
		return nil, nil, common.ErrNotFound("宿主员工不存在: " + graph.WorkerID)
	}

	// 建运行记录，置图运行中（R-6 只读）。
	run := &dao.Run{WorkerID: graph.WorkerID, GraphID: graph.ID, Task: opts.Task, Mode: mode, Status: dao.GraphStatusRunning}
	run.StartedAt, run.CreatedAt = nowMs(), nowMs()
	if _, err = e.deps.Runs.Create(run); err != nil {
		return nil, nil, err
	}
	e.updateGraphStatus(graph, dao.GraphStatusRunning, "")

	cancelCh := make(chan struct{})
	e.mu.Lock()
	e.cancel[run.ID] = cancelCh
	e.mu.Unlock()

	// 智能模式：开工前裁剪（R-51/R-52/R-54）。失败降级为严格（E4）。
	skipSet := map[string]string{}
	skipAll := false
	if mode == dao.GraphModeSmart {
		skipSet, skipAll, _ = e.smartDecision(run, graph, host, nodes, opts.Task)
	}
	if skipAll {
		run.Status = dao.GraphStatusSkipped
		run.EndedAt = nowMs()
		e.deps.Runs.Update(run)
		e.updateGraphStatus(graph, dao.GraphStatusSkipped, run.Status)
		e.prune(graph.WorkerID)
		e.mu.Lock()
		delete(e.cancel, run.ID)
		e.mu.Unlock()
		return run, nil, nil
	}

	plan := &runPlan{graph: graph, host: host, nodes: nodes, edges: edges, mode: mode, skipSet: skipSet,
		cancelCh: cancelCh, chatSessionID: opts.ChatSessionID, cloneSessionID: opts.CloneSessionID,
		onProgress: opts.OnProgress, streamTarget: opts.StreamTarget}
	return run, plan, nil
}

// runGraph 编排图执行主体（同步）。由 Execute 直接调，或 Submit 在 goroutine 内调。
// 结束时清理 cancel 注册并收尾。panic 安全：即使节点执行异常退出也会 finalizeRun 防止图状态卡在 running。
func (e *Engine) runGraph(run *dao.Run, plan *runPlan) {
	var abort string
	finalized := false
	defer func() {
		if r := recover(); r != nil {
			common.LogOf("ReflectEngine").Errorf("反思图运行异常退出 runID=%s: %v\n%s", run.ID, r, debug.Stack())
			if abort == "" {
				abort = dao.GraphStatusError
			}
		}
		e.mu.Lock()
		delete(e.cancel, run.ID)
		delete(e.dynamicSkips, run.ID)
		e.mu.Unlock()
		if !finalized {
			e.finalizeRun(run, plan.graph, abort, "", "")
		}
	}()

	graph := plan.graph
	host := plan.host
	nodes := plan.nodes
	edges := plan.edges
	skipSet := plan.skipSet
	cancelCh := plan.cancelCh

	model := buildModel(graph, nodes, edges)
	calls := 0
	startTime := time.Now()
	abort = ""
	lastEndOutput := ""
	// exhaustNode E5「用尽即停」时记录是哪一站用尽（R-36/A-37），供摘要如实标注。
	exhaustNode := ""
	branchCounter := 0

	// 多开始节点：主分支若指定了聊天会话则跑在该会话上（R-71），其余分支各自独立会话。
	// 队列按「先进先出」消费（R-30/R-4）：开始节点按节点顺序逐个启动，分叉的分支按
	// 连线序号 seq 升序逐个跑。此处不可用栈（后进先出）——那会让开始节点与分支全部
	// 逆序执行，并使 R-32「取最后跑完的结束节点」取到错误的分支。
	type task struct {
		nodeID        string
		sessionID     string
		branchIndex   int
		currentAnswer string // 本节点开工前「当前答案」，修订节点的输入与透传值
	}
	queue := make([]task, 0, 8)
	starts := startNodes(model)
	for i, sn := range starts {
		sid := ""
		switch {
		case i > 0:
			sid = e.newSession(graph.WorkerID) // 其余开始节点各自独立会话（R-71）
		case plan.chatSessionID != "":
			sid = plan.chatSessionID // 直接跑在人的聊天会话上（R-71）
		case plan.cloneSessionID != "":
			sid = e.cloneSession(plan.cloneSessionID, graph.WorkerID) // 继承 worker 上下文接力（R-61）
		default:
			sid = e.newSession(graph.WorkerID)
		}
		queue = append(queue, task{nodeID: sn.ID, sessionID: sid, branchIndex: branchCounter, currentAnswer: ""})
		branchCounter++
	}

	for head := 0; head < len(queue); head++ {
		t := queue[head]

		if r := e.mustAbort(cancelCh, &calls, startTime); r != "" {
			abort = r
			break
		}
		node := model.nodeByID[t.nodeID]
		if node == nil {
			continue
		}
		_, finish, answer := e.executeNode(run, plan, graph, host, node, t.sessionID, t.branchIndex, t.currentAnswer, model, &calls, startTime, cancelCh, skipSet, &abort)
		if abort != "" {
			break
		}
		if node.Type == dao.NodeTypeEnd && finish != "error" && answer != "" {
			// 结束节点输出（R-32：串行下最后完成的结束节点胜出）。
			lastEndOutput = answer
		}
		if finish == "exhausted" && node.ExhaustAction == "stop" {
			// E5（R-36/A-37）：用尽即停是策略选择，不是故障。产物与记录照常保留，
			// 但必须标出是哪一站用尽，否则摘要只会显示「已终止（）」。
			abort = dao.GraphStatusExhausted
			exhaustNode = nodeLabel(node)
			break
		}
		// 推进下游（按连线序号串行；分叉各起副本，R-41）。下游承接本节点产出 / 透传的答案。
		outs := model.outEdges[node.ID]
		for i, ed := range outs {
			childSession := t.sessionID
			childBranch := t.branchIndex
			if i > 0 {
				childSession = e.cloneSession(t.sessionID, graph.WorkerID)
				childBranch = branchCounter
				branchCounter++
			}
			queue = append(queue, task{nodeID: ed.ToNode, sessionID: childSession, branchIndex: childBranch, currentAnswer: answer})
		}
	}

	finalized = true
	e.finalizeRun(run, graph, abort, lastEndOutput, exhaustNode)
}

// nodeLabel 节点的人可读标识：优先任务说明（GV-9 要求必填），缺省退回节点 ID。
func nodeLabel(n *dao.Node) string {
	if n.TaskDesc != "" {
		return n.TaskDesc
	}
	return n.ID
}

// executeNode 跑单个节点：干活 →（反思 → 改 → 再审视）→ 通过/带病交付/跳过/出错。
// 返回刚落库的 NodeRun 与 finish 状态串；若需中止整图（出错/超限/取消）则写 *abort 并返回。
func (e *Engine) executeNode(run *dao.Run, plan *runPlan, graph *dao.Graph, host *daosvc.Worker,
	node *dao.Node, sessionID string, branchIndex int, currentAnswer string, model *graphModel,
	calls *int, startTime time.Time, cancelCh chan struct{}, skipSet map[string]string, abort *string) (*dao.NodeRun, string, string) {

	// 智能模式跳过（仅中间节点，R-51；开始/结束不可跳过）。
		if reason, ok := skipSet[node.ID]; ok && node.Type != dao.NodeTypeStart && node.Type != dao.NodeTypeEnd {
		nr := &dao.NodeRun{RunID: run.ID, NodeID: node.ID, NodeType: node.Type, SessionID: sessionID,
			BranchIndex: branchIndex, Status: dao.NodeRunSkipped, SkipReason: reason, MarkerSkip: true}
			nr.StartedAt, nr.EndedAt = nowMs(), nowMs()
		e.deps.NodeRuns.Create(nr)
		return nil, "skipped", currentAnswer
	}

	// 运行中途人工指定跳过（R-80）：节点尚未开始执行、且非开始/结束节点时，
	// 引擎到达该节点按 R-53 直通——不执行、直接标"已跳过 + 动态指定原因"。
	// 仅人工触发、不自动重判、不改已发聊天回复、不引入第二执行体（X-1）。
	if reason, ok := e.dynamicSkipOf(run.ID, node.ID); ok && node.Type != dao.NodeTypeStart && node.Type != dao.NodeTypeEnd {
		nr := &dao.NodeRun{RunID: run.ID, NodeID: node.ID, NodeType: node.Type, SessionID: sessionID,
			BranchIndex: branchIndex, Status: dao.NodeRunSkipped, SkipReason: reason, MarkerSkip: true}
		nr.StartedAt, nr.EndedAt = nowMs(), nowMs()
		e.deps.NodeRuns.Create(nr)
		return nil, "skipped", currentAnswer
	}

	// 选定本节点基 worker（借用配置则取被借用员工，R-15/R-11）。
	base := host
	crossDir := false
	if node.BorrowWorkerID != "" {
		if bw, err := e.deps.Workers.FindByID(node.BorrowWorkerID); err == nil && bw != nil {
			base = bw
			if bw.WorkingDir != host.WorkingDir {
				crossDir = true // R-16/R-38/A-40
			}
		}
	}

	nr := &dao.NodeRun{RunID: run.ID, NodeID: node.ID, NodeType: node.Type, SessionID: sessionID,
		BranchIndex: branchIndex, Status: dao.NodeRunWorking}
	nr.StartedAt = nowMs()
	if crossDir {
		nr.MarkerCrossdir = true
	}
	e.deps.NodeRuns.Create(nr)

	// 进度回调：节点开始执行（让前端聊天窗体能展示自检过程）
	nodeInfo := jsonx.NewObject()
	nodeInfo.Put("nodeId", node.ID)
	nodeInfo.Put("nodeLabel", nodeLabel(node))
	nodeInfo.Put("nodeType", node.Type)
	nodeInfo.Put("taskDesc", node.TaskDesc)
	plan.emitProgress("node_start", nodeInfo)

	// 辅助：节点结束时统一发 node_done（确保所有出口路径都不遗漏）
	emitNodeDone := func(status string, output string) {
		d := jsonx.NewObject()
		d.Put("nodeId", node.ID)
		d.Put("status", status)
		d.Put("output", output)
		if nr.ErrorMsg != "" {
			d.Put("error", nr.ErrorMsg)
		}
		plan.emitProgress("node_done", d)
	}

	workCopy, workModel := e.phaseWorker(base, node, false)
	workMode := node.WorkMode
	if workMode == "" {
		workMode = base.Mode
	}
	if workMode == "" {
		workMode = "assistant"
	}

	// 开始节点：宿主以自身配置产出初稿 v0（R-3）。不切修订人设、不判定。
	if node.Type == dao.NodeTypeStart {
		res := e.runPhase(sessionID, workCopy, workModel, workMode, run.Task, cancelCh, calls, startTime, abort, plan.streamTarget)
		if *abort != "" {
			nr.Status = dao.NodeRunError
			nr.ErrorMsg = "初稿阶段中止：" + *abort
			nr.EndedAt = nowMs()
			e.deps.NodeRuns.Update(nr)
			emitNodeDone("error", "")
			return nr, "error", ""
		}
		if !res.Success {
			nr.Status = dao.NodeRunError
			nr.ErrorMsg = "初稿阶段失败（E2）：" + res.Error
			nr.EndedAt = nowMs()
			e.deps.NodeRuns.Update(nr)
			emitNodeDone("error", "")
			*abort = dao.GraphStatusError
			return nr, "error", ""
		}
		nr.Output = res.Content
		nr.Status = dao.NodeRunPassed
		nr.EndedAt = nowMs()
		e.deps.NodeRuns.Update(nr)
		emitNodeDone("passed", res.Content)
		return nr, "passed", res.Content
	}

	// 不反思：当前答案原样传下游（R-14 / P-6）。无修订、无判定、无轮次、无带病标记。
	if !node.EnableReflect {
		nr.Output = currentAnswer
		nr.Status = dao.NodeRunPassed
		nr.EndedAt = nowMs()
		e.deps.NodeRuns.Update(nr)
		emitNodeDone("passed", currentAnswer)
		return nr, "passed", currentAnswer
	}

	// 未换眼光标记（R-73）：修订角色 / 角度 / 模型三项全空。
	if node.ReflectRole == "" && node.ReflectPrompt == "" && len(node.ReflectModel()) == 0 {
		nr.MarkerNovision = true
		e.deps.NodeRuns.Update(nr)
	}

	// 中间 / 收尾节点：切换为节点配置（修订人设）进行修订（R-20 第 2 步，主行动）。
	reviseCopy, reviseModel := e.phaseWorker(base, node, true)
	nr.ReflectRole = node.ReflectRole
	nr.ReflectModel = modelName(reviseModel)
	maxRevs := node.MaxReviews
	if maxRevs <= 0 {
		maxRevs = e.params.MaxReviewsDefault
	}
	passScore := node.PassScore
	if passScore <= 0 {
		passScore = e.params.PassScoreDefault
	}

	answer := currentAnswer
	// 修订循环（R-20 第 2~4 步，R-22 轮次语义）：修订（主行动）→ 判定（闸门）→ 不够好则再修订。
	for round := 1; round <= maxRevs; round++ {
		if r := e.mustAbort(cancelCh, calls, startTime); r != "" {
			*abort = r
			nr.Status = dao.NodeRunError
			nr.ErrorMsg = "修订阶段中止：" + r
			nr.EndedAt = nowMs()
			e.deps.NodeRuns.Update(nr)
			return nr, "error", ""
		}
		nr.Round = round
		// 修订（主行动，节点配置）：基于「用户提问 + 当前答案」改写一版更好的。
		nr.Status = dao.NodeRunRevising
		e.deps.NodeRuns.Update(nr)
		reviseText := revisePrompt(node.TaskDesc)
		rres := e.runPhase(sessionID, reviseCopy, reviseModel, workMode, reviseText, cancelCh, calls, startTime, abort, plan.streamTarget)
		if *abort != "" {
			nr.Status = dao.NodeRunError
			nr.ErrorMsg = "修订阶段中止：" + *abort
			nr.EndedAt = nowMs()
			e.deps.NodeRuns.Update(nr)
			return nr, "error", ""
		}
		if !rres.Success {
			nr.Status = dao.NodeRunError
			nr.ErrorMsg = "修订阶段失败（E2）：" + rres.Error
			nr.EndedAt = nowMs()
			e.deps.NodeRuns.Update(nr)
			*abort = dao.GraphStatusError
			return nr, "error", ""
		}
		answer = rres.Content
		nr.Output = answer
		e.deps.NodeRuns.Update(nr)

		// 进度回调：修订完成，输出本轮修订内容
		revData := jsonx.NewObject()
		revData.Put("nodeId", node.ID)
		revData.Put("round", round)
		revData.Put("content", rres.Content)
		plan.emitProgress("revise_done", revData)

		// 判定（可选闸门，同节点配置，R-20 第 3 步 / R-25）：够好 / 不够好。
		nr.Status = dao.NodeRunJudging
		e.deps.NodeRuns.Update(nr)
		judgeText := judgePrompt(e.params.IssueLimit, passScore, maxRevs)
		jres := e.runPhase(sessionID, reviseCopy, reviseModel, workMode, judgeText, cancelCh, calls, startTime, abort, plan.streamTarget)
		if *abort != "" {
			nr.Status = dao.NodeRunError
			nr.ErrorMsg = "判定阶段中止：" + *abort
			nr.EndedAt = nowMs()
			e.deps.NodeRuns.Update(nr)
			return nr, "error", ""
		}
		if !jres.Success {
			nr.Status = dao.NodeRunError
			nr.ErrorMsg = "判定阶段失败（E2）：" + jres.Error
			nr.EndedAt = nowMs()
			e.deps.NodeRuns.Update(nr)
			*abort = dao.GraphStatusError
			return nr, "error", ""
		}
		judgment := ParseJudgment(jres.Content, e.params.IssueLimit)
		// R-27：解析失败先重试。
		if !judgment.OK {
			retried := false
			for i := 0; i < e.params.ParseRetry; i++ {
				if r := e.mustAbort(cancelCh, calls, startTime); r != "" {
					*abort = r
					nr.Status = dao.NodeRunError
					nr.EndedAt = nowMs()
					e.deps.NodeRuns.Update(nr)
					return nr, "error", ""
				}
				rr := e.runPhase(sessionID, reviseCopy, reviseModel, workMode, judgeText, cancelCh, calls, startTime, abort, plan.streamTarget)
				if *abort != "" {
					nr.Status = dao.NodeRunError
					nr.EndedAt = nowMs()
					e.deps.NodeRuns.Update(nr)
					return nr, "error", ""
				}
				if !rr.Success {
					nr.Status = dao.NodeRunError
					nr.ErrorMsg = "判定阶段失败（E2）：" + rr.Error
					nr.EndedAt = nowMs()
					e.deps.NodeRuns.Update(nr)
					*abort = dao.GraphStatusError
					return nr, "error", ""
				}
				j2 := ParseJudgment(rr.Content, e.params.IssueLimit)
				e.persistReflection(run, nr, node, round, reviseCopy, reviseModel, j2, rr.Content)
				if j2.OK {
					judgment = j2
					retried = true
					break
				}
			}
			if !retried {
				// 重试仍失败 → E2：整图停止，如实上报（R-27 / X-3）。
				nr.Status = dao.NodeRunError
				nr.ErrorMsg = "判定输出无法解析（E2）"
				nr.EndedAt = nowMs()
				e.deps.NodeRuns.Update(nr)
				*abort = dao.GraphStatusError
				return nr, "error", ""
			}
		} else {
			e.persistReflection(run, nr, node, round, reviseCopy, reviseModel, judgment, jres.Content)
		}

		if judgment.Resolve() { // 够好
			nr.Status = dao.NodeRunPassed
			nr.EndedAt = nowMs()
			e.deps.NodeRuns.Update(nr)
			// 进度回调：判定通过
			jData := jsonx.NewObject()
			jData.Put("nodeId", node.ID)
			jData.Put("round", round)
			jData.Put("verdict", "pass")
			jData.Put("score", judgment.Score)
			plan.emitProgress("judge_done", jData)
			doneData := jsonx.NewObject()
			doneData.Put("nodeId", node.ID)
			doneData.Put("status", "passed")
			doneData.Put("output", answer)
			plan.emitProgress("node_done", doneData)
			return nr, "passed", answer
		}
		// 不够好 → 下一轮修订（仍在本节点 loop 内，R-20 第 3 步）。
		// 进度回调：判定不够好，将继续修订
		jDataFail := jsonx.NewObject()
		jDataFail.Put("nodeId", node.ID)
		jDataFail.Put("round", round)
		jDataFail.Put("verdict", "fail")
		jDataFail.Put("score", judgment.Score)
		if len(judgment.Issues) > 0 {
			jDataFail.Put("issues", strings.Join(judgment.Issues, "\n"))
		}
		plan.emitProgress("judge_done", jDataFail)
	}
	// 用尽 → 带病交付（R-20 第 4 步 / X-2）。
	nr.MarkerBad = true
	nr.Status = dao.NodeRunExhausted
	nr.EndedAt = nowMs()
	e.deps.NodeRuns.Update(nr)
	exData := jsonx.NewObject()
	exData.Put("nodeId", node.ID)
	exData.Put("status", "exhausted")
	exData.Put("output", answer)
	plan.emitProgress("node_done", exData)
	return nr, "exhausted", answer
}

// runPhase 调一次 agent（复用 worker loop），计入调用次数与取消/上限检查。
// streamTarget 非空时启用流式输出：agent loop 的 content/reasoning/tool_call 等帧
// 通过 streamTarget 发布到原始会话 SSE 总线，前端复用现有帧渲染管线实时展示完整自检过程。
func (e *Engine) runPhase(sessionID string, w *daosvc.Worker, model cfg.ModelConfig, mode, userText string,
	cancelCh chan struct{}, calls *int, startTime time.Time, abort *string,
	streamTarget func(agentsvc.AgentEvent)) *agentsvc.ChatResult {
	if r := e.mustAbort(cancelCh, calls, startTime); r != "" {
		*abort = r
		return &agentsvc.ChatResult{Success: false, Error: r}
	}
	sess := e.ensureSession(sessionID, w.ID)
	req := &agentsvc.AgentRequest{
		Worker:        w,
		Session:       sess,
		Model:         model,
		Mode:          mode,
		UserText:      userText,
		Stream:        streamTarget != nil,
		UserPersisted: false,
	}
	*calls++
	var listener agentsvc.AgentListener = newCancelListener(cancelCh)
	if streamTarget != nil {
		listener = &reflectStreamListener{
			publish:   streamTarget,
			cancelled: listener.Cancelled,
		}
	}
	res := e.deps.Agent.Run(req, listener)
	if res == nil {
		return &agentsvc.ChatResult{Success: false, Error: "agent 返回空结果"}
	}
	if res.ExitCondition == agentsvc.EXIT_CANCELLED {
		*abort = dao.GraphStatusAborted
	}
	return res
}

// reflectStreamListener 将反思 agent loop 的流式帧转发到指定发布函数（通常是原始会话 SSE 总线）。
type reflectStreamListener struct {
	publish   func(agentsvc.AgentEvent)
	cancelled func() bool
}
func (l *reflectStreamListener) OnEvent(e agentsvc.AgentEvent) { l.publish(e) }
func (l *reflectStreamListener) Cancelled() bool               { return l.cancelled() }

// phaseWorker 按阶段构造 worker 副本与生效模型配置（R-12/R-13：只换 worker 既有配置项）。
//
// reflect=true（修订 / 判定阶段）：用节点的修订人设配置覆盖角色/系统提示词/模型 —— 这就是
// 「换眼镜 / 换脑子」去修订答案，是节点主行动所在（R-14/R-20）。
//
// reflect=false（初稿阶段）：原样返回进入聊天的那个 worker（宿主自身配置），不做任何覆盖；
// 概念对齐红线 X-1：节点不另起执行体，初稿由宿主以自身配置产出（R-3）。
func (e *Engine) phaseWorker(base *daosvc.Worker, node *dao.Node, reflect bool) (*daosvc.Worker, cfg.ModelConfig) {
	baseModel := cfg.DefaultModelConfig().Merge(base.ModelConfigJSON())
	if reflect {
		w := *base
		if node.ReflectRole != "" {
			w.Role = node.ReflectRole
		}
		if node.ReflectPrompt != "" {
			w.SystemPrompt = node.ReflectPrompt
		}
		m := baseModel.Merge(node.ReflectModel())
		w.ModelConfig = m.ToJSON().String()
		return &w, m
	}
	// 干活阶段：节点只是思考路径上的一个检查点，不改写 worker 的任何配置。
	w := *base
	return &w, baseModel
}

// persistReflection 落库单轮反思记录（R-70 留痕）。
func (e *Engine) persistReflection(run *dao.Run, nr *dao.NodeRun, node *dao.Node, round int,
	w *daosvc.Worker, model cfg.ModelConfig, j Judgment, content string) {
	rf := &dao.Reflection{
		RunID:      run.ID,
		NodeRunID:  nr.ID,
		NodeID:     node.ID,
		SessionID:  nr.SessionID,
		Round:      round,
		Role:       node.ReflectRole,
		Model:      modelName(model),
		Pass:       j.Resolve(),
		Score:      j.Score,
		Issues:     j.Issues,
		Content:    content,
		CreatedAt:  nowMs(),
	}
	e.deps.Reflections.Create(rf)
}

// smartDecision 智能模式开工前裁剪（R-51/R-52/R-54）。失败/解析异常 → 降级严格（无跳过，E4）。
func (e *Engine) smartDecision(run *dao.Run, graph *dao.Graph, host *daosvc.Worker, nodes []*dao.Node, task string) (map[string]string, bool, bool) {
	skip := map[string]string{}
	// 构造节点清单给模型判断。
	type nodeBrief struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		TaskDesc string `json:"taskDesc"`
	}
	briefs := make([]nodeBrief, 0, len(nodes))
	for _, n := range nodes {
		briefs = append(briefs, nodeBrief{ID: n.ID, Type: n.Type, TaskDesc: n.TaskDesc})
	}
	b, _ := json.Marshal(briefs)
	mc := cfg.DefaultModelConfig().Merge(host.ModelConfigJSON())
	if e.params.SmartModel != "" {
		mc = mc.Merge(jsonStrObject("model", e.params.SmartModel))
	}
	prompt := "你是一个调度判断器。根据下方任务与反思图节点清单，决定哪些「中间节点」可以跳过（不切那一档配置）。\n" +
		"规则：开始节点与结束节点不可跳过；只对不相关的「中间节点」跳过；太简单的任务（问候/闲聊/一句话问答）可整图跳过。\n" +
		"严格只输出一行 JSON，不要解释：{\"skipAll\":bool,\"skip\":[\"节点id\",...],\"reasons\":{\"节点id\":\"跳过原因\"}}\n\n" +
		"任务：\n" + task + "\n\n节点清单：\n" + string(b)
	w := *host
	w.SystemPrompt = "你是反思调度判断器，只输出 JSON。"
	sess := e.newSession(graph.WorkerID)
	res := e.runPhaseDirect(sess, &w, mc, "assistant", prompt)
	if res == nil || !res.Success {
		return skip, false, true // 降级严格（E4）
	}
	var dec struct {
		SkipAll bool              `json:"skipAll"`
		Skip     []string          `json:"skip"`
		Reasons  map[string]string `json:"reasons"`
	}
	if err := json.Unmarshal([]byte(res.Content), &dec); err != nil {
		return skip, false, true // 解析失败 → 降级严格（E4）
	}
	for _, id := range dec.Skip {
		reason := dec.Reasons[id]
		if reason == "" {
			reason = "智能判断：与本次任务不相关"
		}
		skip[id] = reason
	}
	return skip, dec.SkipAll, false
}

// runPhaseDirect 直接发起一次 agent（不经过 executeNode 的复杂流程），用于智能判断。
func (e *Engine) runPhaseDirect(sessionID string, w *daosvc.Worker, model cfg.ModelConfig, mode, userText string) *agentsvc.ChatResult {
	sess := e.ensureSession(sessionID, w.ID)
	req := &agentsvc.AgentRequest{Worker: w, Session: sess, Model: model, Mode: mode, UserText: userText, Stream: false}
	return e.deps.Agent.Run(req, agentsvc.NOOP)
}

// ----------------------------------------------------------- 会话 / 取消 / 收尾

func (e *Engine) newSession(workerID string) string {
	id := common.IDOf("rs")
	e.ensureSession(id, workerID)
	return id
}

func (e *Engine) ensureSession(sessionID, workerID string) *daosvc.WorkerSession {
	e.deps.Sessions.Ensure(sessionID, workerID, "反思运行会话", "reflect_scratch")
	s, _ := e.deps.Sessions.FindByID(sessionID)
	return s
}

func (e *Engine) cloneSession(from, workerID string) string {
	id := e.newSession(workerID)
	if err := e.deps.Runs.CloneMessages(from, id); err != nil {
		common.LogOf("ReflectEngine").Warnf("分支会话拷贝失败 from=%s to=%s: %v", from, id, err)
	}
	return id
}

func (e *Engine) mustAbort(cancelCh chan struct{}, calls *int, startTime time.Time) string {
	select {
	case <-cancelCh:
		return dao.GraphStatusAborted
	default:
	}
	if *calls >= e.params.CallLimit || time.Since(startTime) >= time.Duration(e.params.TimeLimitMs)*time.Millisecond {
		return dao.GraphStatusLimit
	}
	return ""
}

// Cancel 中止正在运行的图（R-35/R-65）。
func (e *Engine) Cancel(runID string) {
	e.mu.Lock()
	ch, ok := e.cancel[runID]
	e.mu.Unlock()
	if ok {
		select {
		case <-ch:
		default:
			close(ch)
		}
	}
}

// SkipNode 运行中途人工指定跳过某节点（R-80）。
//
// 约束（对应 A-54 / P-26）：
//   - 运行必须处于进行中（status=running），运行已结束（含已完成/出错/中止/整图跳过）则拒绝；
//   - 节点必须属于该 run 的图（node.GraphID == run.GraphID）；
//   - 开始 / 结束节点不可跳过；
//   - 节点尚未开工（无 NodeRun 记录）才可跳，已开工（含正在执行）则拒绝；
//   - 全程仅人工触发、不自动重判、不引入第二执行体（X-1）、不改已发聊天回复。
//
// 通过校验后：写 DB（dynamic_skips JSON 单字段，幂等覆盖）+ 写内存（供 executeNode 到达时消费）。
func (e *Engine) SkipNode(runID, nodeID, reason string) error {
	run, err := e.deps.Runs.FindByID(runID)
	if err != nil {
		return err
	}
	if run == nil {
		return common.ErrNotFound("运行不存在: " + runID)
	}
	// 结构性校验优先（无论运行状态，非法 / 开始 / 结束节点都不该跳）→ 400。
	node, err := e.deps.Nodes.FindByID(nodeID)
	if err != nil {
		return err
	}
	if node == nil || node.GraphID != run.GraphID {
		return common.ErrBadRequest("节点不存在或不属于该运行的图")
	}
	if node.Type == dao.NodeTypeStart || node.Type == dao.NodeTypeEnd {
		return common.ErrBadRequest("开始 / 结束节点不可跳过")
	}
	// 状态校验：仅运行途中可指定（已完成 / 出错 / 中止 / 整图跳过 → 409）。
	if run.Status != dao.GraphStatusRunning {
		return common.ErrConflict("运行不在进行中，无法指定跳过（当前状态：" + run.Status + "）")
	}
	// 已开工（含正在执行）不可跳 → 409。
	if started, _ := e.deps.NodeRuns.FindByRunNode(runID, nodeID); started != nil {
		return common.ErrConflict("该节点已开始执行，无法跳过")
	}
	if reason == "" {
		reason = "运行途中人工指定跳过"
	}
	if err := e.deps.Runs.AddDynamicSkip(runID, nodeID, reason); err != nil {
		return err
	}
	e.mu.Lock()
	if e.dynamicSkips[runID] == nil {
		e.dynamicSkips[runID] = map[string]string{}
	}
	e.dynamicSkips[runID][nodeID] = reason
	e.mu.Unlock()
	return nil
}

// dynamicSkipOf 读取某运行下某节点的动态跳过原因（R-80）；由 mu 保护。
func (e *Engine) dynamicSkipOf(runID, nodeID string) (string, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if m, ok := e.dynamicSkips[runID]; ok {
		if r, ok2 := m[nodeID]; ok2 {
			return r, true
		}
	}
	return "", false
}

// DefaultGraphForChat 取员工当前可用于聊天的默认图（R-61）：必须 is_default=1、enabled、
// 且模式非 closed。无则返回 nil —— 调用方据此走普通对话。
func (e *Engine) DefaultGraphForChat(workerID string) (*dao.Graph, error) {
	g, err := e.deps.Graphs.FindDefault(workerID)
	if err != nil {
		return nil, err
	}
	if g == nil || !g.Enabled || g.Mode == dao.GraphModeClosed {
		return nil, nil
	}
	return g, nil
}

// ExecuteForChat 聊天自动挂载运行（R-61）：在外部 cancelCh 控制下同步跑默认图，返回 run。
// 返回 (run, mounted=true, nil) 表示已挂载并跑完；返回 (nil, false, nil) 表示无默认图或图不可用
// （E1 校验拒绝 / 智能模式整图跳过），调用方应退化为普通对话。
func (e *Engine) ExecuteForChat(workerID, chatSessionID, task string, cancelCh chan struct{}) (*dao.Run, bool, error) {
	g, err := e.DefaultGraphForChat(workerID)
	if err != nil {
		return nil, false, err
	}
	if g == nil {
		return nil, false, nil
	}
	run, plan, berr := e.beginRun(ExecuteOptions{WorkerID: workerID, GraphID: g.ID, Task: task, ChatSessionID: chatSessionID})
	if berr != nil {
		if run != nil {
			// E1 校验拒绝：图不可运行，退化为「未挂载」，调用方走普通对话。
			return nil, false, nil
		}
		return nil, false, berr
	}
	if plan == nil {
		// 智能模式整图跳过（skipAll）：按 R-51 退化为普通对话。
		return nil, false, nil
	}
	// 接管取消信道：聊天停止时由调用方关闭 cancelCh（R-65）。
	plan.cancelCh = cancelCh
	e.takeOverCancel(run.ID, cancelCh)
	e.runGraph(run, plan)
	return run, true, nil
}

// ExecuteAfterWorker worker 跑完人的消息之后的反思接力（R-61）：从 worker 的聊天会话克隆上下文
// 作为主分支会话，按图流程逐站把 worker 的配置切换成该节点的配置继续干活 —— 优化的是 worker 刚
// 产出的上游结果，而不是另起一个执行体（X-1）。
//
// 返回 (run, mounted=true, nil) 表示已接力并跑完；(nil, false, nil) 表示无默认图 / 图不可用 /
// 智能模式整图跳过，调用方应保持 worker 原有回复不动。
// 取消信道由调用方提供（聊天「停止」时关闭，R-65）。
func (e *Engine) ExecuteAfterWorker(workerID, fromSessionID, task string, cancelCh chan struct{}, opts ...func(*ExecuteOptions)) (*dao.Run, bool, error) {
	g, err := e.DefaultGraphForChat(workerID)
	if err != nil {
		return nil, false, err
	}
	if g == nil {
		return nil, false, nil
	}
	execOpts := ExecuteOptions{WorkerID: workerID, GraphID: g.ID, Task: task, CloneSessionID: fromSessionID}
	for _, opt := range opts {
		opt(&execOpts)
	}
	run, plan, berr := e.beginRun(execOpts)
	if berr != nil {
		if run != nil {
			// E1 校验拒绝：图不可运行，本次不接力。
			return nil, false, nil
		}
		return nil, false, berr
	}
	if plan == nil {
		// 智能模式整图跳过（skipAll）：按 R-51 本次不接力。
		return nil, false, nil
	}
	plan.cancelCh = cancelCh
	e.takeOverCancel(run.ID, cancelCh)
	e.runGraph(run, plan)
	return run, true, nil
}

// takeOverCancel 把某运行当前生效的取消信道换成调用方提供的那个，并同步 runID 注册。
//
// beginRun 会为每次运行建一条内部信道并登记到 e.cancel；若后续（如聊天挂载）换成外部
// 信道却不更新登记，Cancel(runID) 关掉的会是那条已经没人监听的内部信道 —— 表现为
// 「叫停没反应」。因此换信道必须一并换登记（R-35）。
func (e *Engine) takeOverCancel(runID string, ch chan struct{}) {
	e.mu.Lock()
	e.cancel[runID] = ch
	e.mu.Unlock()
}

// emitProgress 安全调用进度回调（若为 nil 则静默跳过）。
func (p *runPlan) emitProgress(eventType string, data jsonx.Object) {
	if p.onProgress != nil {
		p.onProgress(eventType, data)
	}
}

// RunSummary 运行产出摘要（R-62/R-66）：供聊天回复折叠展示与兜底文案使用。
type RunSummary struct {
	RunID    string            `json:"runId"`
	Status   string            `json:"status"`
	Markers  map[string]bool   `json:"markers"`
	Passed   int               `json:"passed"`
	Skipped  int               `json:"skipped"`
	Exhausted int              `json:"exhausted"`
	Errored  int               `json:"errored"`
	Error    string            `json:"error"`
	Summary  string            `json:"summary"`
}

// Summarize 汇总一次运行的节点统计与五类标记，生成聊天摘要文本（R-62）。
func (e *Engine) Summarize(runID string) (*RunSummary, error) {
	run, err := e.deps.Runs.FindByID(runID)
	if err != nil {
		return nil, err
	}
	if run == nil {
		return nil, common.ErrNotFound("运行不存在: " + runID)
	}
	s := &RunSummary{RunID: run.ID, Status: run.Status, Markers: map[string]bool{
		"bad": run.MarkerBad, "skip": run.MarkerSkip, "novision": run.MarkerNovision,
		"crossdir": run.MarkerCrossdir, "limit": run.MarkerLimit,
	}}
	if nrs, e2 := e.deps.NodeRuns.ListByRun(runID); e2 == nil {
		for _, nr := range nrs {
			switch nr.Status {
			case dao.NodeRunPassed:
				s.Passed++
			case dao.NodeRunSkipped:
				s.Skipped++
			case dao.NodeRunExhausted:
				s.Exhausted++
			case dao.NodeRunError:
				s.Errored++
				if s.Error == "" && nr.ErrorMsg != "" {
					s.Error = nr.ErrorMsg
				}
			}
		}
	}
	s.Summary = buildSummaryText(run, s)
	return s, nil
}

// buildSummaryText 生成聊天摘要 / 兜底文案（R-62/R-66）。
func buildSummaryText(run *dao.Run, s *RunSummary) string {
	if run.Status == dao.GraphStatusDone {
		t := "本次反思"
		if s.Passed > 0 {
			t += sprintf(" %d 站打磨", s.Passed)
		}
		if s.Skipped > 0 {
			t += sprintf("、跳过 %d 站", s.Skipped)
		}
		if s.Exhausted > 0 {
			t += sprintf("、%d 站反思用尽", s.Exhausted)
		}
		if run.MarkerNovision {
			t += "、存在未换眼光"
		}
		if run.MarkerCrossdir {
			t += "、存在跨目录借用"
		}
		return t + "。"
	}
	// 未正常收尾（R-66）：如实说明在哪一步、因何停止。
	switch run.Status {
	case dao.GraphStatusExhausted:
		return sprintf("反思图在某一站因反思次数用尽且配置为整图停止，已终止（%s）。", run.ErrorMsg)
	case dao.GraphStatusLimit:
		return "反思图因运行超限（调用次数/时长）提前收尾，产物可能不完整。"
	case dao.GraphStatusAborted:
		return "反思图已被叫停，产物可能不完整。"
	case dao.GraphStatusError:
		return sprintf("反思图运行出错停止：%s", run.ErrorMsg)
	case dao.GraphStatusSkipped:
		return "智能模式判定本次无需反思，已按普通对话处理。"
	default:
		return "反思图运行结束（状态：" + run.Status + "）。"
	}
}

func sprintf(format string, args ...interface{}) string {
	return fmt.Sprintf(format, args...)
}

func (e *Engine) updateGraphStatus(graph *dao.Graph, status, lastRun string) {
	graph.Status = status
	if lastRun != "" {
		graph.LastRunStatus = lastRun
	}
	graph.UpdatedAt = nowMs()
	e.deps.Graphs.Update(graph)
}

// finalizeRun 收尾：写最终状态、聚合五类标记、更新图状态、淘汰旧记录（R-70/P-9）。
func (e *Engine) finalizeRun(run *dao.Run, graph *dao.Graph, abort string, lastEndOutput string, exhaustNode string) {
	switch abort {
	case dao.GraphStatusError:
		run.Status = dao.GraphStatusError
	case dao.GraphStatusAborted:
		run.Status = dao.GraphStatusAborted
	case dao.GraphStatusLimit:
		run.Status = dao.GraphStatusLimit
		run.MarkerLimit = true
	case dao.GraphStatusExhausted:
		// E5：用尽停止 ≠ 出错停止（A-37）。产物与记录保留，仅标注用尽站点。
		run.Status = dao.GraphStatusExhausted
		run.MarkerBad = true
		if exhaustNode != "" {
			run.ErrorMsg = "用尽站点：" + exhaustNode
		}
	default:
		run.Status = dao.GraphStatusDone
	}
	run.EndedAt = nowMs()
	run.LastOutput = lastEndOutput
	// 聚合节点级标记到运行级（R-38）。
	if nrs, err := e.deps.NodeRuns.ListByRun(run.ID); err == nil {
		for _, nr := range nrs {
			if nr.MarkerBad {
				run.MarkerBad = true
			}
			if nr.MarkerSkip {
				run.MarkerSkip = true
			}
			if nr.MarkerNovision {
				run.MarkerNovision = true
			}
			if nr.MarkerCrossdir {
				run.MarkerCrossdir = true
			}
		}
	}
	// 合并运行途中被单字段接口更新的列（feedback / chosen_branch / dynamic_skips），
	// 避免整行 Update 用内存里滞后的空值覆盖掉运行途中已落库的内容。
	if cur, e2 := e.deps.Runs.FindByID(run.ID); e2 == nil && cur != nil {
		run.Feedback = cur.Feedback
		run.ChosenBranch = cur.ChosenBranch
		run.DynamicSkips = cur.DynamicSkips
	}
	e.deps.Runs.Update(run)
	e.updateGraphStatus(graph, dao.GraphStatusIdle, run.Status)
	e.prune(graph.WorkerID)
}

func (e *Engine) prune(workerID string) {
	if _, err := e.deps.Runs.Prune(workerID, e.params.RunRetention); err != nil {
		common.LogOf("ReflectEngine").Warnf("反思运行记录淘汰失败 worker=%s: %v", workerID, err)
	}
}

// ----------------------------------------------------------- 助手

func modelName(m cfg.ModelConfig) string { return m.Model }

func jsonStrObject(k, v string) map[string]interface{} {
	return map[string]interface{}{k: v}
}

// judgeMarker 用于让假 Agent / 调试识别「本轮是质量判定而非产出」（R-25）。
const judgeMarker = "【判定】"

// revisePrompt 修订主行动的提示词（R-20 第 2 步）：以当前节点配置（修订人设）基于
// 「用户提问 + 当前答案」改写一版更好的完整答案。taskDesc 即本节点任务说明（朝哪个方向改）。
func revisePrompt(taskDesc string) string {
	var sb strings.Builder
	sb.WriteString("请你以当前身份，基于对话里已有的【用户提问】与【当前答案】，对答案做一轮修订优化，产出一版更好的完整答案。")
	if taskDesc != "" {
		sb.WriteString("\n这一轮你重点朝这个方向改：" + taskDesc)
	}
	sb.WriteString("\n直接产出修订后的完整答案（可继续调用工具、改文件），不要复述全貌说明。")
	return sb.String()
}

// judgePrompt 质量判定提示词（R-20 第 3 步 / R-25）：对刚修订出的答案给「够好 / 不够好」判定。
func judgePrompt(issueLimit, passScore, maxReviews int) string {
	return judgeMarker + "你正在对上一轮刚修订出的答案做质量判定。请严格按三段式输出：\n" +
		"1. 结论：第一行明确写「够好」或「不够好」。\n" +
		"2. 待改进点：若有，列出最多 " + itoa(issueLimit) + " 条（每条一行，以「- 」开头），每条说明「还差在哪 + 为什么不够好」；若够好则不要列。\n" +
		"3. 参考分数：给出 0-100 的参考分数（如「分数：85」），仅作展示，不作门控。\n" +
		"注意：只判定、不修改。参考通过分数线为 " + itoa(passScore) + "（分数不作判定依据）。最多修订 " + itoa(maxReviews) + " 轮。"
}

func itoa(n int) string {
	return strconv.Itoa(n)
}
