package services

import (
	"fmt"
	"strings"
	"sync"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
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
	Kind     string // "model" | "tool"
	UserText string
	Request  *model.ChatRequest
	Response *model.ChatResponse
	ToolCalls []model.ToolCall
	Stop     bool
	Err      error
}

// tracingSession 包装底层 LoopSession：每次 ModelStep/ToolStep 都通过 StepRecorder 记录，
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
func (t *tracingSession) Close()             { t.inner.Close() }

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
	WorkerID string
	NodeID   string
	NodeType string
	Task     string
	Reached  bool
	Error    string
	Path     []*NodeIOTrace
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
	nodeByID map[string]*loopdao.LoopNode, lastJudge *loopnodes.Judgment,
	lastOutput string, toolCalls int) string {
	outs := outEdges[node.ID]
	switch node.Type {
	case loopdao.LoopNodeBranch:
		outs = filterBranchEdges(node, outs, lastJudge, lastOutput, toolCalls)
		if len(outs) == 0 {
			if d := defaultEdge(node, outEdges[node.ID]); d != nil {
				outs = []*loopdao.LoopEdge{d}
			} else if len(outEdges[node.ID]) > 0 {
				outs = outEdges[node.ID][:1]
			}
		}
	case loopdao.LoopNodeModel:
		hasTC := toolCalls > 0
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

	calls := 0
	startTime := time.Now()
	lastOutput := ""
	lastJudge := (*loopnodes.Judgment)(nil)
	lastToolCalls := []model.ToolCall{}
	taskInjected := false
	// R-18·A：节点测试模式强制视为「已产出产物」，使 e2e 节点走真实 eval 路径（不被零成本闸门误跳过）。
	artifactsProducedTest := true
	artifactsTest := []string{}

	cur := entry
	execCount := 0
	nodeCap := e.params.CallLimit
	if loop.MaxIterations > 0 {
		nodeCap = loop.MaxIterations * 8
	}

	var pathTraces []*NodeIOTrace

	for cur != "" {
		if execCount > nodeCap {
			res.Error = "运行节点执行次数超过上限（疑似画布成环未收敛）"
			break
		}
		execCount++
		node := nodeByID[cur]
		if node == nil {
			break
		}

		rec.SetNode(node.ID)
		nr := &loopdao.LoopNodeRun{RunID: run.ID, NodeID: node.ID, NodeType: node.Type, SessionID: ls.SessionID(), Status: loopdao.LoopStatusRunning}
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
			TaskInjected:   &taskInjected,
			LastOutput:     &lastOutput,
			LastJudge:      &lastJudge,
			LastToolCalls:  &lastToolCalls,
			ArtifactsProduced: &artifactsProducedTest,
			Artifacts:         &artifactsTest,
			Calls:          &calls,
			StartTime:      startTime,
			Step:           execCount,
			Agent:          e.deps.Agent,
			NowMs:          nowMs,
			Persist:        false,
			NewEvalSession: func(r *agentsvc.AgentRequest, l agentsvc.AgentListener, sid string) (agentsvc.LoopSession, error) {
				inner, e2 := e.deps.Agent.NewLoopSession(r, l, sid)
				if e2 != nil {
					return nil, e2
				}
				return &tracingSession{inner: inner, rec: rec}, nil
			},
		}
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

		tr := e.buildNodeTrace(node, nr, rec, lastOutput, lastJudge, lastToolCalls, nodeByID, outEdges)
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
		cur = routeNextNode(node, outEdges, nodeByID, lastJudge, lastOutput, len(lastToolCalls))
	}

	res.Path = pathTraces
	if !res.Reached && res.Error == "" {
		res.Error = "未能从入口走到目标节点（检查连线/分支条件）"
	}
	return res, nil
}

// buildNodeTrace 把单个节点的 I/O 整理成结构化追踪：提交给下游的数据 / 从下游返回的数据 / 流入下个节点的数据。
func (e *Engine) buildNodeTrace(node *loopdao.LoopNode, nr *loopdao.LoopNodeRun, rec *testRecorder,
	lastOutput string, lastJudge *loopnodes.Judgment, lastToolCalls []model.ToolCall,
	nodeByID map[string]*loopdao.LoopNode, outEdges map[string][]*loopdao.LoopEdge) *NodeIOTrace {

	tr := &NodeIOTrace{NodeID: node.ID, NodeType: node.Type, TaskDesc: node.TaskDesc, Status: nr.Status, ErrorMsg: nr.ErrorMsg}
	steps := rec.stepsFor(node.ID)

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

	case loopdao.LoopNodeJudge, loopdao.LoopNodeValidate, loopdao.LoopNodeE2E:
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

	case loopdao.LoopNodeBranch:
		submitted.Put("note", "分支节点不调用 LLM，仅按 branch_cond_json 选边")
		returned.Put("note", "分支节点不调用 LLM")
		flowing.Put("output", lastOutput)
		next := routeNextNode(node, outEdges, nodeByID, lastJudge, lastOutput, len(lastToolCalls))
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
