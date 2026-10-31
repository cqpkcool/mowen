package handler

import (
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/schedule"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// ScheduledTaskHandler 通用定时任务（任务画布）的 HTTP 层入口。
//
// 语义（2026-10-14 泛化裁定）：定时任务不再只服务微信，而是 cron 驱动一张工作流画布
// （触发器 / 微信消息读取 / 通知节点）。本 handler 只管任务的 CRUD、启停、立即运行与执行记录；
// 真正「到点触发画布」由 schedule.Scheduler 在后端周期执行（进程级单例），不在 HTTP 请求内跑整轮。
type ScheduledTaskHandler struct {
	store     *schedule.Store
	scheduler *schedule.Scheduler
}

// NewScheduledTaskHandler 构造。
func NewScheduledTaskHandler(store *schedule.Store, scheduler *schedule.Scheduler) *ScheduledTaskHandler {
	return &ScheduledTaskHandler{store: store, scheduler: scheduler}
}

func (h *ScheduledTaskHandler) register(r *services.Router) {
	r.Get("/api/ai/scheduled-tasks", h.list)
	r.Post("/api/ai/scheduled-tasks", h.create)
	r.Get("/api/ai/scheduled-tasks/:id", h.get)
	r.Put("/api/ai/scheduled-tasks/:id", h.update)
	r.Delete("/api/ai/scheduled-tasks/:id", h.delete)
	r.Post("/api/ai/scheduled-tasks/:id/toggle", h.toggle)
	r.Post("/api/ai/scheduled-tasks/:id/run", h.runNow)
	r.Get("/api/ai/scheduled-tasks/:id/runs", h.runs)
}

// ready 未装配（store 为 nil）时统一降级返回 503。
func (h *ScheduledTaskHandler) ready() bool { return h.store != nil }

// list 任务列表（含上次运行信息与下次触发）。
func (h *ScheduledTaskHandler) list(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "SCHEDULER_NOT_READY", "定时任务模块未装配")
		return nil
	}
	tasks, err := h.store.List()
	if err != nil {
		c.Fail(500, "TASK_LIST_FAILED", err.Error())
		return nil
	}
	arr := jsonx.NewArray()
	for i := range tasks {
		arr.Add(h.taskJSON(&tasks[i]))
	}
	c.Ok(jsonx.NewObject().Put("tasks", arr))
	return nil
}

// create 新建任务（带默认画布：触发器 → 通知）。
func (h *ScheduledTaskHandler) create(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "SCHEDULER_NOT_READY", "定时任务模块未装配")
		return nil
	}
	body := c.Body()
	name := body.Str("name")
	if name == "" {
		name = "新定时任务"
	}
	graph := parseGraph(body.Obj("graph"))
	if len(graph.Nodes) == 0 {
		graph = defaultGraph()
	}
	t := &schedule.Task{
		Name:            name,
		Enabled:         true,
		Cron:            c.QOr("cron", body.Str("cron")),
		Timezone:        body.Str("timezone"),
		SessionStrategy: body.Str("sessionStrategy"),
		Graph:           graph,
	}
	if t.Cron == "" {
		t.Cron = "0 9 * * *"
	}
	if t.SessionStrategy == "" {
		t.SessionStrategy = schedule.StrategyNew
	}
	if err := h.validateCron(t.Cron); err != nil {
		c.Fail(400, "TASK_CRON_INVALID", err.Error())
		return nil
	}
	if err := h.store.Save(t); err != nil {
		c.Fail(500, "TASK_SAVE_FAILED", err.Error())
		return nil
	}
	if h.scheduler != nil {
		h.scheduler.Refresh()
	}
	c.Ok(h.taskJSON(t))
	return nil
}

// get 任务详情。
func (h *ScheduledTaskHandler) get(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "SCHEDULER_NOT_READY", "定时任务模块未装配")
		return nil
	}
	t, err := h.store.Get(c.Param("id"))
	if err != nil {
		c.Fail(500, "TASK_GET_FAILED", err.Error())
		return nil
	}
	if t == nil {
		c.Fail(404, "TASK_NOT_FOUND", "任务不存在")
		return nil
	}
	c.Ok(h.taskJSON(t))
	return nil
}

// update 更新任务（名称 / 启用 / cron / 时区 / 会话策略 / 画布）。
func (h *ScheduledTaskHandler) update(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "SCHEDULER_NOT_READY", "定时任务模块未装配")
		return nil
	}
	t, err := h.store.Get(c.Param("id"))
	if err != nil {
		c.Fail(500, "TASK_GET_FAILED", err.Error())
		return nil
	}
	if t == nil {
		c.Fail(404, "TASK_NOT_FOUND", "任务不存在")
		return nil
	}
	body := c.Body()
	if v := body.Str("name"); v != "" {
		t.Name = v
	}
	if body.Has("enabled") {
		t.Enabled = body.Bool("enabled")
	}
	if v := body.Str("cron"); v != "" {
		t.Cron = v
	}
	if body.Has("timezone") {
		t.Timezone = body.Str("timezone")
	}
	if v := body.Str("sessionStrategy"); v != "" {
		t.SessionStrategy = v
	}
	if g := parseGraph(body.Obj("graph")); len(g.Nodes) > 0 {
		t.Graph = g
	}
	if err := h.validateCron(t.Cron); err != nil {
		c.Fail(400, "TASK_CRON_INVALID", err.Error())
		return nil
	}
	if err := h.store.Save(t); err != nil {
		c.Fail(500, "TASK_SAVE_FAILED", err.Error())
		return nil
	}
	if h.scheduler != nil {
		h.scheduler.Refresh()
	}
	c.Ok(h.taskJSON(t))
	return nil
}

// delete 删除任务。
func (h *ScheduledTaskHandler) delete(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "SCHEDULER_NOT_READY", "定时任务模块未装配")
		return nil
	}
	if err := h.store.Delete(c.Param("id")); err != nil {
		c.Fail(500, "TASK_DELETE_FAILED", err.Error())
		return nil
	}
	c.OkEmpty()
	return nil
}

// toggle 启停（body {enabled}）。
func (h *ScheduledTaskHandler) toggle(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "SCHEDULER_NOT_READY", "定时任务模块未装配")
		return nil
	}
	t, err := h.store.Get(c.Param("id"))
	if err != nil || t == nil {
		c.Fail(404, "TASK_NOT_FOUND", "任务不存在")
		return nil
	}
	enabled := !t.Enabled
	if c.Body().Has("enabled") {
		enabled = c.Body().Bool("enabled")
	}
	t.Enabled = enabled
	if err := h.store.Save(t); err != nil {
		c.Fail(500, "TASK_SAVE_FAILED", err.Error())
		return nil
	}
	if h.scheduler != nil {
		h.scheduler.Refresh()
	}
	c.Ok(h.taskJSON(t))
	return nil
}

// runNow 手动立即运行。
func (h *ScheduledTaskHandler) runNow(c *services.Ctx) error {
	if h.scheduler == nil {
		c.Fail(503, "SCHEDULER_NOT_READY", "调度器未就绪")
		return nil
	}
	if err := h.scheduler.RunNow(c.Param("id")); err != nil {
		c.Fail(500, "TASK_RUN_FAILED", err.Error())
		return nil
	}
	c.OkEmpty()
	return nil
}

// runs 近期执行记录。
func (h *ScheduledTaskHandler) runs(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "SCHEDULER_NOT_READY", "定时任务模块未装配")
		return nil
	}
	rs, err := h.store.ListRuns(c.Param("id"), 50)
	if err != nil {
		c.Fail(500, "TASK_RUNS_FAILED", err.Error())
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

// validateCron 校验表达式（非空时才要求合法）。
func (h *ScheduledTaskHandler) validateCron(cron string) error {
	if cron == "" {
		return nil
	}
	_, err := schedule.ParseCron(cron)
	return err
}

// defaultGraph 触发器 → 通知 的出厂画布（无微信读取，适合纯 cron 派工场景）。
func defaultGraph() schedule.TaskGraph {
	return schedule.TaskGraph{
		Nodes: []schedule.GraphNode{
			{ID: "n_trigger", Type: schedule.NodeTypeTrigger, Name: "定时任务触发器", X: 80, Y: 120, Config: map[string]any{}},
			{ID: "n_notify", Type: schedule.NodeTypeNotify, Name: "通知", X: 420, Y: 120, Config: map[string]any{
				"workerIds":      []any{},
				"promptTemplate": "请执行任务：{{task}}",
			}},
		},
		Edges: []schedule.GraphEdge{
			{ID: "e1", From: "n_trigger", To: "n_notify"},
		},
	}
}

// parseGraph 从 jsonx.Object 解析画布（宽松：缺字段时不报错，交由执行器校验连通性）。
func parseGraph(o jsonx.Object) schedule.TaskGraph {
	var g schedule.TaskGraph
	if o == nil {
		return g
	}
	nodes := o.Arr("nodes")
	for i := 0; i < nodes.Size(); i++ {
		obj := nodes.Obj(i)
		cfg := obj.Obj("config")
		g.Nodes = append(g.Nodes, schedule.GraphNode{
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
		g.Edges = append(g.Edges, schedule.GraphEdge{
			ID:   obj.Str("id"),
			From: obj.Str("from"),
			To:   obj.Str("to"),
		})
	}
	return g
}

// taskJSON 把任务序列化为前端需要的形状（含下次触发与上次运行摘要）。
func (h *ScheduledTaskHandler) taskJSON(t *schedule.Task) jsonx.Object {
	nodes := jsonx.NewArray()
	for _, n := range t.Graph.Nodes {
		nodes.Add(jsonx.NewObject().
			Put("id", n.ID).Put("type", n.Type).Put("name", n.Name).
			Put("x", n.X).Put("y", n.Y).Put("config", jsonx.Object(n.Config)))
	}
	edges := jsonx.NewArray()
	for _, e := range t.Graph.Edges {
		edges.Add(jsonx.NewObject().Put("id", e.ID).Put("from", e.From).Put("to", e.To))
	}
	return jsonx.NewObject().
		Put("id", t.ID).Put("name", t.Name).Put("enabled", t.Enabled).
		Put("cron", t.Cron).Put("timezone", t.Timezone).
		Put("sessionStrategy", t.SessionStrategy).
		Put("nodes", nodes).Put("edges", edges).
		Put("lastRunAt", t.LastRunAt).Put("lastStatus", t.LastStatus).
		Put("lastSummary", t.LastSummary).Put("nextRunAt", t.NextRunAt)
}
