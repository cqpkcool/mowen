package services

import (
	"fmt"
	"runtime/debug"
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
		e.indexRunCancel(workerID, run.ID, opts.CancelCh, opts.CancelKey)
	}

	execute := func() {
		abort := e.runGraph(run, loop, host, nodes, edges, task, opts, ls, req, chatSessionID != "")
		e.unindexRunCancel(workerID, run.ID, opts.CancelKey)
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
		e.indexRunInterject(opts.CancelKey, st)
		defer e.unindexRunInterject(opts.CancelKey, st)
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
