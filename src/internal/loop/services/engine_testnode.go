package services

import (
	"fmt"
	"strings"
	"sync"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/compaction"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopnodes "github.com/mowen/mowen-go/src/internal/loop/nodes"
)

// chatRequestExposer 与 agent/impl.loopSessionState 暴露的 LastRequest 同义：读取最近一次
// ModelStep 组装出的请求。这里重新声明一份接口，避免跨包依赖未导出符号（测试桩无需实现也不报错）。
type chatRequestExposer interface {
	LastRequest() *model.ChatRequest
}

// ----------------------------------------------------------- 节点测试探针

// testRecorder 节点测试探针：把每个节点对下游 LLM 的调用按节点归属记录下来，供前端「测试此节点」展示。
type testRecorder struct {
	mu          sync.Mutex
	currentNode string
	steps       map[string][]*traceStep
}

func (r *testRecorder) SetNode(nodeID string) {
	r.mu.Lock()
	r.currentNode = nodeID
	r.mu.Unlock()
}

func (r *testRecorder) AddModel(userText string, req *model.ChatRequest, resp *model.ChatResponse, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.steps == nil {
		r.steps = map[string][]*traceStep{}
	}
	r.steps[r.currentNode] = append(r.steps[r.currentNode], &traceStep{Kind: "model", UserText: userText, Request: req, Response: resp, Err: err})
}

func (r *testRecorder) AddTool(calls []model.ToolCall, stop bool, reason string, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.steps == nil {
		r.steps = map[string][]*traceStep{}
	}
	r.steps[r.currentNode] = append(r.steps[r.currentNode], &traceStep{Kind: "tool", ToolCalls: calls, Stop: stop, Err: err})
}

func (r *testRecorder) stepsFor(nodeID string) []*traceStep {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.steps[nodeID]
}

// traceStep 单次对下游 LLM 的调用记录。
type traceStep struct {
	Kind      string // "model" | "tool"
	UserText  string
	Request   *model.ChatRequest
	Response  *model.ChatResponse
	ToolCalls []model.ToolCall
	Stop      bool
	Err       error
}

// tracingSession 包装底层 LoopSession：每次 ModelStep/ToolStep 都通过 *testRecorder 记录，
// 从而把「提交了什么数据 / 返回了什么数据」完整暴露给节点测试功能。生产运行不使用本包装。
type tracingSession struct {
	inner agentsvc.LoopSession
	rec   *testRecorder
}

func (t *tracingSession) ModelStep(userText string) (*model.ChatResponse, error) {
	resp, err := t.inner.ModelStep(userText)
	var req *model.ChatRequest
	if ex, ok := t.inner.(chatRequestExposer); ok {
		req = ex.LastRequest()
	}
	t.rec.AddModel(userText, req, resp, err)
	return resp, err
}

func (t *tracingSession) ToolStep(calls []model.ToolCall) (bool, string, error) {
	stop, reason, err := t.inner.ToolStep(calls)
	t.rec.AddTool(calls, stop, reason, err)
	return stop, reason, err
}

func (t *tracingSession) SessionID() string { return t.inner.SessionID() }
func (t *tracingSession) Close()            { t.inner.Close() }

// SetNodeCompaction / CompactionEffective / TakeLastCompaction 把模型节点那三条压缩出口原样转发给
// 被包装的真会话。
//
// 不转发会怎样：试跑时模型节点的压缩入口静默失效——面板上那个开关在「测试此节点」里按了没反应，
// 而正式跑一次真的会压。测试与真实运行给出两种答案，正是试跑探针存在的意义所在。
// 真会话不支持时（测试桩）跳过，语义与执行器里的能力探测一致。
func (t *tracingSession) SetNodeCompaction(in compaction.NodeConfig) {
	if c, ok := t.inner.(compaction.Configurer); ok {
		c.SetNodeCompaction(in)
	}
}

func (t *tracingSession) CompactionEffective() compaction.Effective {
	if c, ok := t.inner.(compaction.Configurer); ok {
		return c.CompactionEffective()
	}
	return compaction.Effective{}
}

func (t *tracingSession) TakeLastCompaction() *compaction.Report {
	if c, ok := t.inner.(compaction.Configurer); ok {
		return c.TakeLastCompaction()
	}
	return nil
}

// 编译期确保探针包装层始终满足模型节点压缩入口的探测接口（签名漂移会在这里直接编译失败，
// 而不是等到某个节点的试跑静默变红）。
var _ compaction.Configurer = (*tracingSession)(nil)

// AppendCompactionAudit 把「节点压了一份文本」的审计行转给被包装的真会话去落。
//
// 不转发会怎样：试跑路径下模型节点的压缩入口照常压了文本、照常花了一次模型调用，审计表里却一行都没有——
// 「压缩入口到底动过什么」在测试与真实运行之间给出两种答案。真会话没有 DAO 时安静跳过
// （TestNode 的 Persist=false，本就不该写真实运行历史）。
func (t *tracingSession) AppendCompactionAudit(row *daosvc.ContextCompactionRow) {
	if a, ok := t.inner.(compaction.AuditReporter); ok {
		a.AppendCompactionAudit(row)
	}
}

var _ compaction.AuditReporter = (*tracingSession)(nil)

// ----------------------------------------------------------- 结果类型

// NodeIOTrace 单节点的 I/O 追踪（提交给下游的数据 / 从下游返回的数据 / 流入下个节点的数据）。
type NodeIOTrace struct {
	NodeID    string
	NodeType  string
	TaskDesc  string
	Status    string
	ErrorMsg  string
	Submitted jsonx.Object
	Returned  jsonx.Object
	Flowing   jsonx.Object
}

// TestNodeResult 单节点测试结果：从入口走到目标节点的路径追踪 + 目标节点聚焦（提交/返回/流入）。
type TestNodeResult struct {
	WorkerID  string
	NodeID    string
	NodeType  string
	Task      string
	Reached   bool
	Error     string
	Path      []*NodeIOTrace
	Submitted jsonx.Object
	Returned  jsonx.Object
	Flowing   jsonx.Object
}

func (r *TestNodeResult) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("workerId", r.WorkerID)
	o.Put("nodeId", r.NodeID)
	o.Put("nodeType", r.NodeType)
	o.Put("task", r.Task)
	o.Put("reached", r.Reached)
	o.Put("error", r.Error)
	pa := jsonx.NewArray()
	for _, t := range r.Path {
		pa.Add(t.ToJSON())
	}
	o.Put("path", pa)
	o.Put("submitted", r.Submitted)
	o.Put("returned", r.Returned)
	o.Put("flowing", r.Flowing)
	return o
}

func (t *NodeIOTrace) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("nodeId", t.NodeID)
	o.Put("nodeType", t.NodeType)
	o.Put("taskDesc", t.TaskDesc)
	o.Put("status", t.Status)
	o.Put("errorMsg", t.ErrorMsg)
	o.Put("submitted", t.Submitted)
	o.Put("returned", t.Returned)
	o.Put("flowing", t.Flowing)
	return o
}

// ----------------------------------------------------------- 路由辅助

// routeNextNode 与 runGraph 完全一致的「单路径选边」逻辑：从当前节点按出边 + 分支/工具规则选出下一节点。
// 抽出来供 TestNode 与 buildNodeTrace 共用，确保测试路由与真实运行路由一字不差。
func routeNextNode(node *loopdao.LoopNode, outEdges map[string][]*loopdao.LoopEdge,
	nodeByID map[string]*loopdao.LoopNode, env *ruleEnv) string {
	outs := outEdges[node.ID]
	switch node.Type {
	case loopdao.LoopNodeBranch, loopdao.LoopNodeIntent:
		// intent 节点的分类结果已由 IntentExecutor 写入 lastJudge.Intent，选边与 branch 同机制。
		outs = filterBranchEdges(node, outs, env)
		if len(outs) == 0 {
			if d := defaultEdge(node, outEdges[node.ID]); d != nil {
				outs = []*loopdao.LoopEdge{d}
			} else if len(outEdges[node.ID]) > 0 {
				outs = outEdges[node.ID][:1]
			}
		}
	case loopdao.LoopNodeModel:
		hasTC := env.toolCalls > 0
		var kept []*loopdao.LoopEdge
		for _, ed := range outs {
			tgt := nodeByID[ed.ToNode]
			if tgt != nil && tgt.Type == loopdao.LoopNodeTools && !hasTC {
				continue
			}
			kept = append(kept, ed)
		}
		outs = kept
	}
	for _, ed := range outs {
		if _, ok := nodeByID[ed.ToNode]; ok {
			return ed.ToNode
		}
	}
	return ""
}

// ----------------------------------------------------------- 主入口

// TestNode 测试单个节点：从画布入口沿真实路由走到目标节点（含目标），非持久化运行，
// 全程用 tracingSession 捕获每个节点对下游 LLM 的调用。返回路径追踪 + 目标节点聚焦（提交/返回/流入）。
//
// 与 RunForWorker 的区别：① 只跑到目标节点为止，不跑完整轮；② 节点运行记录不落库（Persist=false）；
// ③ 包裹 LoopSession 记录 I/O 探针。其余建图、路由、节点执行逻辑与真实运行完全一致。
func (e *Engine) TestNode(workerID, nodeID, task string) (*TestNodeResult, error) {
	loop, err := e.deps.Loops.GetByWorker(workerID)
	if err != nil {
		return nil, err
	}
	if loop == nil || !loop.Enabled || loop.Mode == loopdao.LoopModeClosed {
		return nil, ErrLoopDisabled
	}
	nodes, err := e.deps.Nodes.ListByWorker(workerID)
	if err != nil {
		return nil, err
	}
	edges, err := e.deps.Edges.ListByWorker(workerID)
	if err != nil {
		return nil, err
	}
	targetFound := false
	for _, n := range nodes {
		if n.ID == nodeID {
			targetFound = true
			break
		}
	}
	if !targetFound {
		return nil, common.ErrNotFound("节点不存在: " + nodeID)
	}
	if v := ValidateForRun(loop, nodes, edges); len(v) > 0 {
		msgs := make([]string, 0, len(v))
		for _, x := range v {
			msgs = append(msgs, x.Code+": "+x.Message)
		}
		return nil, fmt.Errorf("画布校验未通过：%s", strings.Join(msgs, "；"))
	}
	host, err := e.deps.Workers.FindByID(workerID)
	if err != nil {
		return nil, err
	}
	if host == nil {
		return nil, common.ErrNotFound("worker 不存在: " + workerID)
	}

	modelCfg := cfg.DefaultModelConfig().Merge(host.ModelConfigJSON())
	wmode := host.Mode
	if wmode == "" {
		wmode = "assistant"
	}
	req := &agentsvc.AgentRequest{Worker: host, Model: modelCfg, Mode: wmode, Stream: false}

	rec := &testRecorder{}
	ls, err := e.deps.Agent.NewLoopSession(req, agentsvc.NOOP, common.IDOf("test"))
	if err != nil {
		return nil, err
	}
	ls = &tracingSession{inner: ls, rec: rec}

	run := &loopdao.LoopRun{ID: common.IDOf("test"), WorkerID: workerID, Task: task, Mode: loop.Mode}

	// 建图模型（与 runGraph 一致）。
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

	// 入口：start 优先，否则第一个 model/tools，否则首节点。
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

	res := &TestNodeResult{WorkerID: workerID, NodeID: nodeID, NodeType: nodeByID[nodeID].Type, Task: task}

	startTime := time.Now()
	// 与真实运行同一套运行态容器；节点测试强制视为「已产出产物」，
	// 使 e2e 节点走真实 eval 路径（不被 R-18·A 零成本闸门误跳过）。
	st := newRunState(0)
	st.artifactsProduced = true
	defer st.kernel.CloseAll()

	cur := entry
	execCount := 0
	// 节点执行次数熔断：与 runGraph 同一套推导（见 nodeExecCap），避免「试跑」比正式跑更早撞 cap。
	nodeCap := nodeExecCap(len(nodes), loop.MaxIterations, e.params.CallLimit, e.params.ExecLimit)

	var pathTraces []*NodeIOTrace

	for cur != "" {
		if nodeCap > 0 && execCount > nodeCap {
			res.Error = "运行节点执行次数超过上限（疑似画布成环未收敛）"
			break
		}
		execCount++
		node := nodeByID[cur]
		if node == nil {
			break
		}

		rec.SetNode(node.ID)
		st.counts.Bump(node.ID)
		nr := &loopdao.LoopNodeRun{RunID: run.ID, NodeID: node.ID, NodeType: node.Type, SessionID: ls.SessionID(), Status: loopdao.LoopStatusRunning}
		nr.StartedAt = nowMs()
		ctx := &loopnodes.NodeContext{
			Node:          node,
			NodeRun:       nr,
			Run:           run,
			Loop:          loop,
			Host:          host,
			WorkspaceRoot: e.workspaceRoot(),
			DataRoot:      e.dataRoot(),
			LS:            ls,
			Req:           req,
			Task:          task,
			Step:          execCount,
			Agent:         e.deps.Agent,
			NowMs:         nowMs,
			Persist:       false,
			NewEvalSession: func(r *agentsvc.AgentRequest, l agentsvc.AgentListener, sid string) (agentsvc.LoopSession, error) {
				inner, e2 := e.deps.Agent.NewLoopSession(r, l, sid)
				if e2 != nil {
					return nil, e2
				}
				return &tracingSession{inner: inner, rec: rec}, nil
			},
		}
		// 共享运行态与真实运行同源（见 runState.bind）：试跑也能读到 plan 进度、反思计数。
		st.bind(ctx, startTime, nil)
		executor, eerr := e.factory.Get(node.Type)
		if eerr != nil {
			nr.Status = loopdao.LoopStatusError
			nr.ErrorMsg = eerr.Error()
		} else {
			if _, _, e2 := executor.Execute(ctx); e2 != nil && nr.Status == "" {
				nr.Status = loopdao.LoopStatusError
				nr.ErrorMsg = e2.Error()
			}
			if nr.Status == "" {
				nr.Status = loopdao.LoopStatusDone
			}
		}
		nr.EndedAt = nowMs()

		tr := e.buildNodeTrace(node, nr, rec, st, nodeByID, outEdges)
		pathTraces = append(pathTraces, tr)

		// 目标节点：记录聚焦数据后停止（不再路由到后继）。
		if cur == nodeID {
			res.Reached = true
			res.Submitted = tr.Submitted
			res.Returned = tr.Returned
			res.Flowing = tr.Flowing
			break
		}
		// 节点出错无法继续推进。
		if nr.Status == loopdao.LoopStatusError {
			res.Error = nr.ErrorMsg
			break
		}
		// 路由到下一节点（与 runGraph 一致）。
		cur = routeNextNode(node, outEdges, nodeByID, st.ruleEnv(node.ID))
	}

	res.Path = pathTraces
	if !res.Reached && res.Error == "" {
		res.Error = "未能从入口走到目标节点（检查连线/分支条件）"
	}
	return res, nil
}

// buildNodeTrace 把单个节点的 I/O 整理成结构化追踪：提交给下游的数据 / 从下游返回的数据 / 流入下个节点的数据。
func (e *Engine) buildNodeTrace(node *loopdao.LoopNode, nr *loopdao.LoopNodeRun, rec *testRecorder,
	st *runState, nodeByID map[string]*loopdao.LoopNode, outEdges map[string][]*loopdao.LoopEdge) *NodeIOTrace {

	tr := &NodeIOTrace{NodeID: node.ID, NodeType: node.Type, TaskDesc: node.TaskDesc, Status: nr.Status, ErrorMsg: nr.ErrorMsg}
	steps := rec.stepsFor(node.ID)
	lastOutput := st.lastOutput
	lastToolCalls := st.lastToolCalls
	env := st.ruleEnv(node.ID)

	submitted := jsonx.NewObject()
	returned := jsonx.NewObject()
	flowing := jsonx.NewObject()

	switch node.Type {
	case loopdao.LoopNodeModel:
		for _, s := range steps {
			if s.Kind == "model" {
				if s.Request != nil {
					submitted = chatRequestToJSON(s.Request)
				}
				if s.Response != nil {
					returned = s.Response.ToJSON()
				} else if s.Err != nil {
					returned.Put("error", s.Err.Error())
				}
				break
			}
		}
		flowing.Put("output", lastOutput)
		tca := jsonx.NewArray()
		for _, tc := range lastToolCalls {
			tca.Add(tc.ToJSON())
		}
		flowing.Put("toolCalls", tca)

	case loopdao.LoopNodeTools:
		for _, s := range steps {
			if s.Kind == "tool" {
				ca := jsonx.NewArray()
				for _, tc := range s.ToolCalls {
					ca.Add(tc.ToJSON())
				}
				submitted.Put("toolCalls", ca)
				returned.Put("stop", s.Stop)
				if s.Err != nil {
					returned.Put("error", s.Err.Error())
				}
				break
			}
		}
		if len(steps) == 0 {
			submitted.Put("note", "无工具调用（tools 节点直接透传上一节点输出）")
		}
		flowing.Put("output", lastOutput)

	case loopdao.LoopNodeJudge, loopdao.LoopNodeValidate, loopdao.LoopNodeE2E, loopdao.LoopNodeIntent:
		for _, s := range steps {
			if s.Kind == "model" {
				if s.Request != nil {
					submitted = chatRequestToJSON(s.Request)
				}
				if s.Response != nil {
					returned = s.Response.ToJSON()
				} else if s.Err != nil {
					returned.Put("error", s.Err.Error())
				}
				break
			}
		}
		flowing.Put("output", lastOutput)
		if nr.JudgeJSON != "" {
			j := jsonx.ParseObject(nr.JudgeJSON)
			flowing.Put("judge", j)
			returned.Put("judge", j)
		}

	case loopdao.LoopNodePlan, loopdao.LoopNodeSummarize:
		// 两类节点都在独立 eval 会话上跑单次调用（探针已捕获），产出重点是 ResponseJSON
		// （步骤队列 / 摘要结果）而非判定，故不与 judge 同组。
		for _, s := range steps {
			if s.Kind == "model" {
				if s.Request != nil {
					submitted = chatRequestToJSON(s.Request)
				}
				if s.Response != nil {
					returned = s.Response.ToJSON()
				} else if s.Err != nil {
					returned.Put("error", s.Err.Error())
				}
				break
			}
		}
		if nr.ResponseJSON != "" {
			returned.Put("state", jsonx.ParseObject(nr.ResponseJSON))
		}
		flowing.Put("output", lastOutput)

	case loopdao.LoopNodeCompress:
		// 分层压缩一次执行发「段数 + 1」次调用：逐段抽要点都不占 request_json，只有最后那次归并占
		// （见 nodes/compress.go 里 promptOnce 的 recordRequest）。追踪跟着这个口径取**最后一次**模型步骤，
		// 取第一次的话面板上提交的是某一段的抽取提示词，而节点落库的那一份是归并——两屏对不上。
		for i := len(steps) - 1; i >= 0; i-- {
			s := steps[i]
			if s.Kind != "model" {
				continue
			}
			if s.Request != nil {
				submitted = chatRequestToJSON(s.Request)
			}
			if s.Response != nil {
				returned = s.Response.ToJSON()
			} else if s.Err != nil {
				returned.Put("error", s.Err.Error())
			}
			break
		}
		modelCalls := 0
		for _, s := range steps {
			if s.Kind == "model" {
				modelCalls++
			}
		}
		submitted.Put("modelCalls", modelCalls)
		returned.Put("modelCalls", modelCalls)
		if nr.ResponseJSON != "" {
			returned.Put("state", jsonx.ParseObject(nr.ResponseJSON))
		}
		flowing.Put("output", lastOutput)

	case loopdao.LoopNodeRepl:
		submitted.Put("note", "代码执行节点不调用 LLM，把上游代码交给常驻内核")
		if nr.ResponseJSON != "" {
			returned = jsonx.ParseObject(nr.ResponseJSON)
		}
		flowing.Put("output", lastOutput)

	case loopdao.LoopNodeKnowledge:
		// 检索节点也不调 LLM，但它有一份 repl 没有的产出：投给下一次模型生成的资料块。
		// 那一格必须出现在追踪里——「只写了 lastOutput、没 Inject」是这批节点历史上踩过的同一个坑，
		// 少了这一格，单节点试跑的两屏看起来都正常，而下游模型其实什么都没收到。
		submitted.Put("note", "知识库检索节点不调用 LLM，把查询交给向量库召回片段")
		if nr.ResponseJSON != "" {
			returned = jsonx.ParseObject(nr.ResponseJSON)
		}
		flowing.Put("output", lastOutput)
		flowing.Put("injected", st.pendingInject)

	case loopdao.LoopNodeWordTemplate:
		// 模板节点也不调 LLM，它全部的产出就是投给下一次模型生成的那份样式表。
		// injected 这一格必须出现在试跑投影里：少了它，单节点试跑两屏看着都正常，
		// 而下游模型其实什么都没收到——与上面 knowledge 那条同一个坑，别再各修一半。
		submitted.Put("note", "Word 模板节点不调用 LLM，把这份 .docx 的样式表读成下一次生成可用的清单")
		if nr.ResponseJSON != "" {
			returned = jsonx.ParseObject(nr.ResponseJSON)
		}
		flowing.Put("output", lastOutput)
		flowing.Put("injected", st.pendingInject)

	case loopdao.LoopNodeModelConstraint:
		// 约束节点可能跑「1 + maxRepair」次调用，而 node_run.request_json 只有一份、写的是**最后一次**
		// （见 nodes/model_constraint.go 里 promptOnce 的 recordRequest）。追踪跟着这个口径取最后一次模型步骤，
		// 取第一次的话面板上提交的是那份首轮提示词，而实际促成产出的那一问没人看得见——与上面 compress 同一条理由。
		for i := len(steps) - 1; i >= 0; i-- {
			s := steps[i]
			if s.Kind != "model" {
				continue
			}
			if s.Request != nil {
				submitted = chatRequestToJSON(s.Request)
			}
			if s.Response != nil {
				returned = s.Response.ToJSON()
			} else if s.Err != nil {
				returned.Put("error", s.Err.Error())
			}
			break
		}
		modelCalls := 0
		for _, s := range steps {
			if s.Kind == "model" {
				modelCalls++
			}
		}
		submitted.Put("modelCalls", modelCalls)
		returned.Put("modelCalls", modelCalls)
		flowing.Put("output", lastOutput)
		flowing.Put("injected", st.pendingInject)
		if nr.JudgeJSON != "" {
			j := jsonx.ParseObject(nr.JudgeJSON)
			flowing.Put("judge", j)
			returned.Put("judge", j)
		}

	case loopdao.LoopNodeTemplateRender:
		// 本类不调 LLM，产出是落盘的文件 + 一份递给下游模型的收据。
		// artifacts 这一格是它唯一的产品：不列出来，试跑两屏看着都正常，
		// 而「四种交付到底出不出来」这件事在追踪里完全看不见。
		submitted.Put("note", "渲染并导出节点不调用 LLM：用上游 JSON + HTML 模板跑 stdlib html/template 落盘网页简历，并就地转出 pdf / docx / pptx（逐格式独立成单）")
		if nr.ResponseJSON != "" {
			returned = jsonx.ParseObject(nr.ResponseJSON)
		}
		flowing.Put("output", lastOutput)
		flowing.Put("injected", st.pendingInject)
		ca := jsonx.NewArray()
		for _, p := range st.artifacts {
			ca.Add(p)
		}
		flowing.Put("artifacts", ca)
		// 判定一并摆出来：这一格「过没过」=「勾的几种格式是不是都真出来了」，只看产物清单
		// 会漏掉「少转了一种而页面上每一步都绿」。
		if nr.JudgeJSON != "" {
			j := jsonx.ParseObject(nr.JudgeJSON)
			flowing.Put("judge", j)
			returned.Put("judge", j)
		}

	case loopdao.LoopNodeBranch:
		submitted.Put("note", "分支节点不调用 LLM，仅按 branch_cond_json 选边")
		returned.Put("note", "分支节点不调用 LLM")
		flowing.Put("output", lastOutput)
		next := routeNextNode(node, outEdges, nodeByID, env)
		if next != "" {
			flowing.Put("nextNode", next)
			if n := nodeByID[next]; n != nil {
				flowing.Put("nextNodeType", n.Type)
			}
		}
	case loopdao.LoopNodeStart, loopdao.LoopNodeEnd:
		submitted.Put("note", "本节点不调用 LLM")
		returned.Put("note", "本节点不调用 LLM")
		flowing.Put("output", lastOutput)
	}

	// intent 节点：除 I/O 外还要呈现选边结果（分类标签 → 下游流程），与真实路由一字不差。
	if node.Type == loopdao.LoopNodeIntent {
		next := routeNextNode(node, outEdges, nodeByID, env)
		if next != "" {
			flowing.Put("nextNode", next)
			if n := nodeByID[next]; n != nil {
				flowing.Put("nextNodeType", n.Type)
			}
		}
	}

	tr.Submitted = submitted
	tr.Returned = returned
	tr.Flowing = flowing
	return tr
}

// ----------------------------------------------------------- JSON 序列化辅助

// chatRequestToJSON 把提交给下游 LLM 的请求整理成可展示的 JSON（消息列表 + 模型 + 工具名，避免下发整段工具 schema）。
func chatRequestToJSON(cr *model.ChatRequest) jsonx.Object {
	o := jsonx.NewObject()
	o.Put("model", cr.Model)
	msgs := jsonx.NewArray()
	for _, m := range cr.Messages {
		mo := jsonx.NewObject()
		mo.Put("role", m.Role)
		mo.Put("content", m.Content)
		if len(m.ToolCalls) > 0 {
			ta := jsonx.NewArray()
			for _, tc := range m.ToolCalls {
				ta.Add(tc.ToJSON())
			}
			mo.Put("toolCalls", ta)
		}
		msgs.Add(mo)
	}
	o.Put("messages", msgs)
	if cr.Tools != nil {
		o.Put("toolCount", cr.Tools.Size())
		names := jsonx.NewArray()
		for i := 0; i < cr.Tools.Size(); i++ {
			if fn := cr.Tools.Obj(i).Obj("function"); fn != nil {
				if nm := fn.Str("name"); nm != "" {
					names.Add(nm)
				}
			}
		}
		o.Put("toolNames", names)
	}
	o.Put("temperature", cr.Temperature)
	if cr.MaxTokens > 0 {
		o.Put("maxTokens", cr.MaxTokens)
	}
	return o
}
