package handler

import (
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// WorkflowHandler 工作流模块的 HTTP 层入口（模仿定时任务 ScheduledTaskHandler）。
//
// 语义：工作流 = 一张带触发策略的画布（默认工作流 / 自动投简历等内置件 + 用户自建件）。
// 本 handler 只管工作流的 CRUD、启停、立即运行与执行记录；真正「到点触发画布」由
// workflow.Scheduler 在后端周期执行（进程级单例，无任值守），不在 HTTP 请求内跑整轮。
type WorkflowHandler struct {
	store     *workflow.Store
	scheduler *workflow.Scheduler
}

// NewWorkflowHandler 构造。
func NewWorkflowHandler(store *workflow.Store, scheduler *workflow.Scheduler) *WorkflowHandler {
	return &WorkflowHandler{store: store, scheduler: scheduler}
}

func (h *WorkflowHandler) register(r *services.Router) {
	r.Get("/api/ai/workflows", h.list)
	r.Post("/api/ai/workflows", h.create)
	r.Get("/api/ai/workflows/:id", h.get)
	r.Put("/api/ai/workflows/:id", h.update)
	r.Delete("/api/ai/workflows/:id", h.delete)
	r.Post("/api/ai/workflows/:id/toggle", h.toggle)
	r.Post("/api/ai/workflows/:id/run", h.runNow)
	r.Get("/api/ai/workflows/:id/runs", h.runs)
}

// ready 未装配（store 为 nil）时统一降级返回 503。
func (h *WorkflowHandler) ready() bool { return h.store != nil }

// list 工作流列表（含上次运行信息与下次触发）。
func (h *WorkflowHandler) list(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", "工作流模块未装配")
		return nil
	}
	wfs, err := h.store.List()
	if err != nil {
		c.Fail(500, "WORKFLOW_LIST_FAILED", err.Error())
		return nil
	}
	arr := jsonx.NewArray()
	for i := range wfs {
		arr.Add(h.wfJSON(&wfs[i]))
	}
	c.Ok(jsonx.NewObject().Put("workflows", arr))
	return nil
}

// create 新建工作流（带默认画布：开始 → 模型 → 结束）。
func (h *WorkflowHandler) create(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", "工作流模块未装配")
		return nil
	}
	body := c.Body()
	name := body.Str("name")
	if name == "" {
		name = "新工作流"
	}
	graph := parseWorkflowGraph(body.Obj("graph"))
	if len(graph.Nodes) == 0 {
		graph = defaultWorkflowGraph()
	}
	w := &workflow.Workflow{
		Name:        name,
		Builtin:     false,
		Enabled:     true,
		Trigger:     body.Str("trigger"),
		Cron:        body.Str("cron"),
		IntervalSec: body.IntOr("intervalSec", 0),
		Graph:       graph,
	}
	if w.Trigger == "" {
		w.Trigger = workflow.TriggerManual
	}
	if err := h.store.Save(w); err != nil {
		c.Fail(500, "WORKFLOW_SAVE_FAILED", err.Error())
		return nil
	}
	if h.scheduler != nil {
		h.scheduler.Refresh()
	}
	c.Ok(h.wfJSON(w))
	return nil
}

// get 工作流详情。
func (h *WorkflowHandler) get(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", "工作流模块未装配")
		return nil
	}
	w, err := h.store.Get(c.Param("id"))
	if err != nil {
		c.Fail(500, "WORKFLOW_GET_FAILED", err.Error())
		return nil
	}
	if w == nil {
		c.Fail(404, "WORKFLOW_NOT_FOUND", "工作流不存在")
		return nil
	}
	c.Ok(h.wfJSON(w))
	return nil
}

// update 更新工作流（名称 / 启用 / 触发 / cron / 间隔 / 画布）。
func (h *WorkflowHandler) update(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", "工作流模块未装配")
		return nil
	}
	w, err := h.store.Get(c.Param("id"))
	if err != nil {
		c.Fail(500, "WORKFLOW_GET_FAILED", err.Error())
		return nil
	}
	if w == nil {
		c.Fail(404, "WORKFLOW_NOT_FOUND", "工作流不存在")
		return nil
	}
	body := c.Body()
	if v := body.Str("name"); v != "" {
		w.Name = v
	}
	if body.Has("enabled") {
		w.Enabled = body.Bool("enabled")
	}
	if v := body.Str("trigger"); v != "" {
		w.Trigger = v
	}
	if body.Has("cron") {
		w.Cron = body.Str("cron")
	}
	if body.Has("intervalSec") {
		w.IntervalSec = body.IntOr("intervalSec", 0)
	}
	if g := parseWorkflowGraph(body.Obj("graph")); len(g.Nodes) > 0 {
		w.Graph = g
	}
	if err := h.store.Save(w); err != nil {
		c.Fail(500, "WORKFLOW_SAVE_FAILED", err.Error())
		return nil
	}
	if h.scheduler != nil {
		h.scheduler.Refresh()
	}
	c.Ok(h.wfJSON(w))
	return nil
}

// delete 删除工作流（内置件不可删）。
func (h *WorkflowHandler) delete(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", "工作流模块未装配")
		return nil
	}
	w, err := h.store.Get(c.Param("id"))
	if err != nil {
		c.Fail(500, "WORKFLOW_GET_FAILED", err.Error())
		return nil
	}
	if w != nil && w.Builtin {
		c.Fail(400, "WORKFLOW_BUILTIN_PROTECTED", "内置工作流不可删除")
		return nil
	}
	if err := h.store.Delete(c.Param("id")); err != nil {
		c.Fail(500, "WORKFLOW_DELETE_FAILED", err.Error())
		return nil
	}
	c.OkEmpty()
	return nil
}

// toggle 启停（body {enabled}）。
func (h *WorkflowHandler) toggle(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", "工作流模块未装配")
		return nil
	}
	w, err := h.store.Get(c.Param("id"))
	if err != nil || w == nil {
		c.Fail(404, "WORKFLOW_NOT_FOUND", "工作流不存在")
		return nil
	}
	enabled := !w.Enabled
	if c.Body().Has("enabled") {
		enabled = c.Body().Bool("enabled")
	}
	w.Enabled = enabled
	if err := h.store.Save(w); err != nil {
		c.Fail(500, "WORKFLOW_SAVE_FAILED", err.Error())
		return nil
	}
	if h.scheduler != nil {
		h.scheduler.Refresh()
	}
	c.Ok(h.wfJSON(w))
	return nil
}

// runNow 手动立即运行。
func (h *WorkflowHandler) runNow(c *services.Ctx) error {
	if h.scheduler == nil {
		c.Fail(503, "WORKFLOW_NOT_READY", "调度器未就绪")
		return nil
	}
	if err := h.scheduler.RunNow(c.Param("id")); err != nil {
		c.Fail(500, "WORKFLOW_RUN_FAILED", err.Error())
		return nil
	}
	c.OkEmpty()
	return nil
}

// runs 近期执行记录。
func (h *WorkflowHandler) runs(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", "工作流模块未装配")
		return nil
	}
	rs, err := h.store.ListRuns(c.Param("id"), 50)
	if err != nil {
		c.Fail(500, "WORKFLOW_RUNS_FAILED", err.Error())
		return nil
	}
	arr := jsonx.NewArray()
	for _, r := range rs {
		arr.Add(jsonx.NewObject().
			Put("id", r.ID).Put("triggerAt", r.TriggerAt).Put("triggerReason", r.TriggerReason).
			Put("status", r.Status).Put("summary", r.Summary).Put("durationMs", r.DurationMs))
	}
	c.Ok(jsonx.NewObject().Put("runs", arr))
	return nil
}

// defaultWorkflowGraph 新建用户工作流的出厂画布：开始 → 模型 → 结束（最小可用骨架）。
func defaultWorkflowGraph() workflow.WorkflowGraph {
	return workflow.WorkflowGraph{
		Nodes: []workflow.GraphNode{
			{ID: "n_start", Type: workflow.NodeStart, Name: "开始", X: 60, Y: 160, Config: map[string]any{}},
			{ID: "n_model", Type: workflow.NodeModel, Name: "模型思考", X: 320, Y: 160, Config: map[string]any{}},
			{ID: "n_end", Type: workflow.NodeEnd, Name: "结束", X: 580, Y: 160, Config: map[string]any{}},
		},
		Edges: []workflow.GraphEdge{
			{ID: "e1", From: "n_start", To: "n_model"},
			{ID: "e2", From: "n_model", To: "n_end"},
		},
	}
}

// parseWorkflowGraph 从 jsonx.Object 解析画布（宽松：缺字段时不报错，交由执行器校验连通性）。
func parseWorkflowGraph(o jsonx.Object) workflow.WorkflowGraph {
	var g workflow.WorkflowGraph
	if o == nil {
		return g
	}
	nodes := o.Arr("nodes")
	for i := 0; i < nodes.Size(); i++ {
		obj := nodes.Obj(i)
		cfg := obj.Obj("config")
		g.Nodes = append(g.Nodes, workflow.GraphNode{
			ID:     obj.Str("id"),
			Type:   obj.Str("type"),
			Name:   obj.Str("name"),
			X:      obj.IntOr("x", 0),
			Y:      obj.IntOr("y", 0),
			Config: map[string]any(cfg),
		})
	}
	edges := o.Arr("edges")
	for i := 0; i < edges.Size(); i++ {
		obj := edges.Obj(i)
		g.Edges = append(g.Edges, workflow.GraphEdge{
			ID:   obj.Str("id"),
			From: obj.Str("from"),
			To:   obj.Str("to"),
		})
	}
	return g
}

// wfJSON 把工作流序列化为前端需要的形状（含下次触发与上次运行摘要）。
func (h *WorkflowHandler) wfJSON(w *workflow.Workflow) jsonx.Object {
	nodes := jsonx.NewArray()
	for _, n := range w.Graph.Nodes {
		nodes.Add(jsonx.NewObject().
			Put("id", n.ID).Put("type", n.Type).Put("name", n.Name).
			Put("x", n.X).Put("y", n.Y).Put("config", jsonx.Object(n.Config)))
	}
	edges := jsonx.NewArray()
	for _, e := range w.Graph.Edges {
		edges.Add(jsonx.NewObject().Put("id", e.ID).Put("from", e.From).Put("to", e.To))
	}
	return jsonx.NewObject().
		Put("id", w.ID).Put("name", w.Name).Put("builtin", w.Builtin).Put("enabled", w.Enabled).
		Put("trigger", w.Trigger).Put("cron", w.Cron).Put("intervalSec", w.IntervalSec).
		Put("nodes", nodes).Put("edges", edges).
		Put("lastRunAt", w.LastRunAt).Put("lastStatus", w.LastStatus).
		Put("lastSummary", w.LastSummary).Put("nextRunAt", w.NextRunAt)
}
