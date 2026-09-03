package handler

import (
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	reflectdao "github.com/mowen/mowen-go/src/internal/reflect/dao"
	reflectsvc "github.com/mowen/mowen-go/src/internal/reflect/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// WORKER_REFLECT_PREFIX 反思模块路由前缀：图挂在员工下（X-5）。
var WORKER_REFLECT_PREFIX = "/api/ai/workers"

// ReflectionHandler 员工反思模块 HTTP 层入口。
//
// 仅做参数解析与响应包络；编排逻辑委托 reflectsvc.Engine（复用 worker 的 agent loop，X-1）。
// 路由全部按 :workerId 寻址，与评审委员会同层（员工维度）。
type ReflectionHandler struct {
	engine     *reflectsvc.Engine
	owner      *WorkerHandler
	graphs     reflectdao.GraphDao
	nodes      reflectdao.NodeDao
	edges      reflectdao.EdgeDao
	runs       reflectdao.RunDao
	nodeRuns   reflectdao.NodeRunDao
	reflections reflectdao.ReflectionDao
}

// NewReflectionHandler 构造。
func NewReflectionHandler(engine *reflectsvc.Engine, owner *WorkerHandler,
	graphs reflectdao.GraphDao, nodes reflectdao.NodeDao, edges reflectdao.EdgeDao,
	runs reflectdao.RunDao, nodeRuns reflectdao.NodeRunDao, reflections reflectdao.ReflectionDao) *ReflectionHandler {
	return &ReflectionHandler{engine: engine, owner: owner, graphs: graphs, nodes: nodes, edges: edges,
		runs: runs, nodeRuns: nodeRuns, reflections: reflections}
}

// Register 编排注册路由（全部按 :workerId 寻址）。
func (h *ReflectionHandler) Register(r *services.Router) {
	p := WORKER_REFLECT_PREFIX + "/:workerId/reflections"

	// 智能生成图草稿（R-55）：必须在 graphs/:gid 之前注册，避免被 :gid 形参路由遮蔽。
	r.Post(p+"/graphs/generate", h.generateDraft)

	// 图 CRUD。
	r.Get(p+"/graphs", h.listGraphs)
	r.Post(p+"/graphs", h.createGraph)
	r.Get(p+"/graphs/:gid", h.getGraph)
	r.Put(p+"/graphs/:gid", h.updateGraph)
	r.Delete(p+"/graphs/:gid", h.deleteGraph)
	r.Post(p+"/graphs/:gid/default", h.setDefaultGraph)
	// 另存副本（R-6 / A-3：图运行中只读，人想改只能另存一份副本）。与 :gid 段数不同，不被遮蔽。
	r.Post(p+"/graphs/:gid/copy", h.copyGraph)

	// 节点 CRUD（挂在图下）。
	r.Post(p+"/graphs/:gid/nodes", h.createNode)
	r.Put(p+"/graphs/:gid/nodes/:nid", h.updateNode)
	r.Delete(p+"/graphs/:gid/nodes/:nid", h.deleteNode)

	// 连线 CRUD（挂在图下）。
	r.Post(p+"/graphs/:gid/edges", h.createEdge)
	r.Put(p+"/graphs/:gid/edges/:eid", h.updateEdge)
	r.Delete(p+"/graphs/:gid/edges/:eid", h.deleteEdge)

	// 运行（触发 / 列表 / 详情 / 取消 / 删除 / 清空）。
	r.Get(p+"/runs", h.listRuns)
	r.Post(p+"/graphs/:gid/run", h.runGraph)
	r.Get(p+"/runs/:rid", h.runDetail)
	r.Post(p+"/runs/:rid/feedback", h.submitRunFeedback)
	r.Post(p+"/runs/:rid/choose-branch", h.chooseRunBranch)
	r.Post(p+"/runs/:rid/skip-node", h.skipRunNode)
	r.Post(p+"/runs/:rid/cancel", h.cancelRun)
	r.Delete(p+"/runs/:rid", h.deleteRun)
	r.Delete(p+"/runs", h.clearRuns)

	// 智能模式裁剪预览（R-55，不真正运行）。
	r.Post(p+"/graphs/:gid/smart-preview", h.smartPreview)
}

// ---------------------------------------------------------- 图

func (h *ReflectionHandler) listGraphs(c *services.Ctx) error {
	wid := c.Param("workerId")
	gs, err := h.graphs.ListByWorker(wid)
	if err != nil {
		rethrow(err, "列出反思图失败")
	}
	arr := jsonx.NewArray()
	for _, g := range gs {
		h.attach(g)
		arr.Add(g.ToJSON())
	}
	c.Ok(arr)
	return nil
}

func (h *ReflectionHandler) getGraph(c *services.Ctx) error {
	wid := c.Param("workerId")
	gid := c.Param("gid")
	g, err := h.graphs.FindByID(gid)
	if err != nil {
		rethrow(err, "查询反思图失败")
	}
	if g == nil || g.WorkerID != wid {
		panic(common.ErrNotFound("反思图不存在: " + gid))
	}
	h.attach(g)
	// 画布默认布局：未定位(0,0)的节点按拓扑自动铺开（R-78）。不持久化，仅用于响应。
	reflectdao.ApplyDefaultPositions(g.Nodes, g.Edges)
	c.Ok(g.ToJSON())
	return nil
}

func (h *ReflectionHandler) createGraph(c *services.Ctx) error {
	wid := c.Param("workerId")
	b := c.Body()
	name := c.Require("name", "name")
	mode := c.Str("mode")
	if mode == "" {
		mode = reflectdao.GraphModeStrict
	}
	enabled := true
	if v := b.Get("enabled"); v != nil {
		enabled = toBool(v)
	}
	isDefault := false
	if v := b.Get("isDefault"); v != nil {
		isDefault = toBool(v)
	}
	g := &reflectdao.Graph{WorkerID: wid, Name: name, Enabled: enabled, Mode: mode,
		IsDefault: isDefault, Status: reflectdao.GraphStatusIdle}
	g.CreatedAt, g.UpdatedAt = nowMs(), nowMs()
	created, err := h.graphs.Create(g)
	if err != nil {
		rethrow(err, "创建反思图失败")
	}
	if isDefault {
		if err := h.graphs.SetDefault(wid, created.ID); err != nil {
			rethrow(err, "设为默认图失败")
		}
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReflections, WorkerID: wid})
	c.Ok(created.ToJSON())
	return nil
}

func (h *ReflectionHandler) updateGraph(c *services.Ctx) error {
	wid := c.Param("workerId")
	gid := c.Param("gid")
	g, err := h.graphs.FindByID(gid)
	if err != nil {
		rethrow(err, "查询反思图失败")
	}
	if g == nil || g.WorkerID != wid {
		panic(common.ErrNotFound("反思图不存在: " + gid))
	}
	b := c.Body()
	if has(b, "name") {
		g.Name = c.Str("name")
	}
	if has(b, "mode") {
		g.Mode = c.Str("mode")
	}
	if v := b.Get("enabled"); v != nil {
		g.Enabled = toBool(v)
	}
	if v := b.Get("isDefault"); v != nil && toBool(v) {
		if err := h.graphs.SetDefault(wid, gid); err != nil {
			rethrow(err, "设为默认图失败")
		}
	}
	g.UpdatedAt = nowMs()
	updated, err := h.graphs.Update(g)
	if err != nil {
		rethrow(err, "更新反思图失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReflections, WorkerID: wid})
	c.Ok(updated.ToJSON())
	return nil
}

func (h *ReflectionHandler) deleteGraph(c *services.Ctx) error {
	wid := c.Param("workerId")
	gid := c.Param("gid")
	g, err := h.graphs.FindByID(gid)
	if err != nil {
		rethrow(err, "查询反思图失败")
	}
	if g == nil || g.WorkerID != wid {
		panic(common.ErrNotFound("反思图不存在: " + gid))
	}
	// R-72：历史运行记录保留（标注 graph_deleted=1），图本体与节点/连线级联删。
	if err := h.runs.MarkGraphDeleted(gid); err != nil {
		rethrow(err, "标注历史运行失败")
	}
	if err := h.graphs.Delete(gid); err != nil {
		rethrow(err, "删除反思图失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReflections, WorkerID: wid})
	c.OkEmpty()
	return nil
}

// copyGraph 复制图（另存副本）。
//
// R-6 / A-3：图运行中处于只读，人想改只能另存一份副本——因此本接口对运行中的图同样可用，
// 且副本是一张全新的、可自由编辑的图（status=idle），不改变原图的任何内容。
//
// 复制范围：图配置 + 全部节点（含画布坐标与全部配置档）+ 全部连线（按新节点 ID 重连）。
// 不复制：默认图资格（副本 isDefault=false，避免抢占自动挂载名额）、运行状态与历史运行记录。
// 采用结构体值拷贝，后续新增的节点字段自动纳入复制，无需同步维护字段清单。
func (h *ReflectionHandler) copyGraph(c *services.Ctx) error {
	wid := c.Param("workerId")
	gid := c.Param("gid")
	g, err := h.graphs.FindByID(gid)
	if err != nil {
		rethrow(err, "查询反思图失败")
	}
	if g == nil || g.WorkerID != wid {
		panic(common.ErrNotFound("反思图不存在: " + gid))
	}
	ns, err := h.nodes.ListByGraph(gid)
	if err != nil {
		rethrow(err, "查询节点失败")
	}
	es, err := h.edges.ListByGraph(gid)
	if err != nil {
		rethrow(err, "查询连线失败")
	}

	name := g.Name + " 副本"
	if v := c.Body().Get("name"); v != nil {
		if s := c.Str("name"); s != "" {
			name = s
		}
	}

	now := nowMs()
	ng := *g
	ng.ID = ""                                // 新 ID 由 DAO 分配
	ng.WorkerID = wid
	ng.Name = name
	ng.IsDefault = false                      // 副本不继承默认图资格
	ng.Status = reflectdao.GraphStatusIdle    // 副本可自由编辑
	ng.LastRunStatus = ""                     // 副本没有历史运行
	ng.Nodes, ng.Edges = nil, nil
	ng.CreatedAt, ng.UpdatedAt = now, now
	created, err := h.graphs.Create(&ng)
	if err != nil {
		rethrow(err, "复制反思图失败")
	}

	// 节点：逐个复制并记下 旧ID → 新ID 映射，供连线重连。
	idMap := make(map[string]string, len(ns))
	for _, n := range ns {
		nn := *n
		nn.ID = ""
		nn.GraphID = created.ID
		nn.CreatedAt, nn.UpdatedAt = now, now
		sn, err := h.nodes.Create(&nn)
		if err != nil {
			rethrow(err, "复制节点失败")
		}
		idMap[n.ID] = sn.ID
	}
	// 连线：按映射重连两端；任一端缺失（数据异常）则跳过该连线，不产生悬空引用。
	for _, e := range es {
		from, ok1 := idMap[e.FromNode]
		to, ok2 := idMap[e.ToNode]
		if !ok1 || !ok2 {
			continue
		}
		ne := *e
		ne.ID = ""
		ne.GraphID = created.ID
		ne.FromNode, ne.ToNode = from, to
		ne.CreatedAt = now
		if _, err := h.edges.Create(&ne); err != nil {
			rethrow(err, "复制连线失败")
		}
	}

	h.attach(created)
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReflections, WorkerID: wid})
	c.Ok(created.ToJSON())
	return nil
}

func (h *ReflectionHandler) setDefaultGraph(c *services.Ctx) error {
	wid := c.Param("workerId")
	gid := c.Param("gid")
	if err := h.graphs.SetDefault(wid, gid); err != nil {
		rethrow(err, "设为默认图失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReflections, WorkerID: wid})
	c.OkEmpty()
	return nil
}

func (h *ReflectionHandler) attach(g *reflectdao.Graph) {
	ns, _ := h.nodes.ListByGraph(g.ID)
	es, _ := h.edges.ListByGraph(g.ID)
	g.Nodes = ns
	g.Edges = es
}

// ---------------------------------------------------------- 节点

func (h *ReflectionHandler) createNode(c *services.Ctx) error {
	wid := c.Param("workerId")
	gid := c.Param("gid")
	g, err := h.graphs.FindByID(gid)
	if err != nil {
		rethrow(err, "查询反思图失败")
	}
	if g == nil || g.WorkerID != wid {
		panic(common.ErrNotFound("反思图不存在: " + gid))
	}
	b := c.Body()
	n := &reflectdao.Node{
		GraphID:              gid,
		Type:                 c.Str("type"),
		OrderNo:              c.Num("orderNo", 0),
		TaskDesc:             c.Str("taskDesc", "task_desc"),
		WorkModelJSON:        jsonField(b, "workModel", "work_model"),
		WorkRole:             c.Str("workRole", "work_role"),
		WorkSystemPrompt:     c.Str("workSystemPrompt", "work_system_prompt"),
		WorkMode:             c.Str("workMode", "work_mode"),
		WorkMemoryConfigJSON: jsonField(b, "workMemoryConfig", "work_memory_config"),
		WorkConfigJSON:       jsonField(b, "workConfig", "work_config"),
		WorkUserMemory:       c.Str("workUserMemory", "work_user_memory"),
		WorkClientConfig:     c.Str("workClientConfig", "work_client_config"),
		ReflectRole:          c.Str("reflectRole", "reflect_role"),
		ReflectPrompt:        c.Str("reflectPrompt", "reflect_prompt"),
		ReflectModelJSON:     jsonField(b, "reflectModel", "reflect_model"),
		MaxReviews:           c.Num("maxReviews", 0),
		PassScore:            c.Num("passScore", 0),
		ExhaustAction:        c.Str("exhaustAction", "exhaust_action"),
		BorrowWorkerID:       c.Str("borrowWorkerId", "borrow_worker_id"),
		PosX:                 c.Num("posX", 0),
		PosY:                 c.Num("posY", 0),
	}
	if v := b.Get("enableReflect"); v != nil {
		n.EnableReflect = toBool(v)
	} else if v := b.Get("enable_reflect"); v != nil {
		n.EnableReflect = toBool(v)
	}
	n.CreatedAt, n.UpdatedAt = nowMs(), nowMs()
	created, err := h.nodes.Create(n)
	if err != nil {
		rethrow(err, "创建节点失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReflections, WorkerID: wid})
	c.Ok(created.ToJSON())
	return nil
}

func (h *ReflectionHandler) updateNode(c *services.Ctx) error {
	wid := c.Param("workerId")
	gid := c.Param("gid")
	nid := c.Param("nid")
	g, err := h.graphs.FindByID(gid)
	if err != nil {
		rethrow(err, "查询反思图失败")
	}
	if g == nil || g.WorkerID != wid {
		panic(common.ErrNotFound("反思图不存在: " + gid))
	}
	n, err := h.nodes.FindByID(nid)
	if err != nil {
		rethrow(err, "查询节点失败")
	}
	if n == nil || n.GraphID != gid {
		panic(common.ErrNotFound("节点不存在: " + nid))
	}
	b := c.Body()
	if has(b, "type") {
		n.Type = c.Str("type")
	}
	if has(b, "orderNo") {
		n.OrderNo = c.Num("orderNo", n.OrderNo)
	}
	if has(b, "taskDesc", "task_desc") {
		n.TaskDesc = c.Str("taskDesc", "task_desc")
	}
	if has(b, "workModel", "work_model") {
		n.WorkModelJSON = jsonField(b, "workModel", "work_model")
	}
	if has(b, "workRole", "work_role") {
		n.WorkRole = c.Str("workRole", "work_role")
	}
	if has(b, "workSystemPrompt", "work_system_prompt") {
		n.WorkSystemPrompt = c.Str("workSystemPrompt", "work_system_prompt")
	}
	if has(b, "workMode", "work_mode") {
		n.WorkMode = c.Str("workMode", "work_mode")
	}
	if has(b, "workMemoryConfig", "work_memory_config") {
		n.WorkMemoryConfigJSON = jsonField(b, "workMemoryConfig", "work_memory_config")
	}
	if has(b, "workConfig", "work_config") {
		n.WorkConfigJSON = jsonField(b, "workConfig", "work_config")
	}
	if has(b, "workUserMemory", "work_user_memory") {
		n.WorkUserMemory = c.Str("workUserMemory", "work_user_memory")
	}
	if has(b, "workClientConfig", "work_client_config") {
		n.WorkClientConfig = c.Str("workClientConfig", "work_client_config")
	}
	if has(b, "reflectRole", "reflect_role") {
		n.ReflectRole = c.Str("reflectRole", "reflect_role")
	}
	if has(b, "reflectPrompt", "reflect_prompt") {
		n.ReflectPrompt = c.Str("reflectPrompt", "reflect_prompt")
	}
	if has(b, "reflectModel", "reflect_model") {
		n.ReflectModelJSON = jsonField(b, "reflectModel", "reflect_model")
	}
	if has(b, "maxReviews") {
		n.MaxReviews = c.Num("maxReviews", n.MaxReviews)
	}
	if has(b, "passScore") {
		n.PassScore = c.Num("passScore", n.PassScore)
	}
	if has(b, "exhaustAction", "exhaust_action") {
		n.ExhaustAction = c.Str("exhaustAction", "exhaust_action")
	}
	if has(b, "borrowWorkerId", "borrow_worker_id") {
		n.BorrowWorkerID = c.Str("borrowWorkerId", "borrow_worker_id")
	}
	if has(b, "posX", "pos_x") {
		if v := b.Get("posX"); v != nil {
			n.PosX = c.Num("posX", n.PosX)
		} else {
			n.PosX = c.Num("pos_x", n.PosX)
		}
	}
	if has(b, "posY", "pos_y") {
		if v := b.Get("posY"); v != nil {
			n.PosY = c.Num("posY", n.PosY)
		} else {
			n.PosY = c.Num("pos_y", n.PosY)
		}
	}
	if v := b.Get("enableReflect"); v != nil {
		n.EnableReflect = toBool(v)
	} else if v := b.Get("enable_reflect"); v != nil {
		n.EnableReflect = toBool(v)
	}
	n.UpdatedAt = nowMs()
	updated, err := h.nodes.Update(n)
	if err != nil {
		rethrow(err, "更新节点失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReflections, WorkerID: wid})
	c.Ok(updated.ToJSON())
	return nil
}

func (h *ReflectionHandler) deleteNode(c *services.Ctx) error {
	wid := c.Param("workerId")
	gid := c.Param("gid")
	nid := c.Param("nid")
	g, err := h.graphs.FindByID(gid)
	if err != nil {
		rethrow(err, "查询反思图失败")
	}
	if g == nil || g.WorkerID != wid {
		panic(common.ErrNotFound("反思图不存在: " + gid))
	}
	n, err := h.nodes.FindByID(nid)
	if err != nil {
		rethrow(err, "查询节点失败")
	}
	if n == nil || n.GraphID != gid {
		panic(common.ErrNotFound("节点不存在: " + nid))
	}
	if err := h.nodes.Delete(nid); err != nil {
		rethrow(err, "删除节点失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReflections, WorkerID: wid})
	c.OkEmpty()
	return nil
}

// ---------------------------------------------------------- 连线

func (h *ReflectionHandler) createEdge(c *services.Ctx) error {
	wid := c.Param("workerId")
	gid := c.Param("gid")
	g, err := h.graphs.FindByID(gid)
	if err != nil {
		rethrow(err, "查询反思图失败")
	}
	if g == nil || g.WorkerID != wid {
		panic(common.ErrNotFound("反思图不存在: " + gid))
	}
	from := c.Require("fromNode", "fromNode", "from")
	to := c.Require("toNode", "toNode", "to")
	// 端点必须属于本图（GV 边界）。
	fn, _ := h.nodes.FindByID(from)
	tn, _ := h.nodes.FindByID(to)
	if fn == nil || fn.GraphID != gid || tn == nil || tn.GraphID != gid {
		panic(common.ErrBadRequest("连线端点不属于该图: " + from + " -> " + to))
	}
	// GV-7 去重连线。
	if cnt, e := h.edges.CountBetween(gid, from, to); e == nil && cnt > 0 {
		panic(common.ErrBadRequest("已存在相同连线: " + from + " -> " + to))
	}
	seq := 1
	if mx, e := h.edges.MaxSeq(gid, from); e == nil && mx >= 1 {
		seq = mx + 1
	}
	e := &reflectdao.Edge{GraphID: gid, FromNode: from, ToNode: to, Seq: seq}
	e.CreatedAt = nowMs()
	created, err := h.edges.Create(e)
	if err != nil {
		rethrow(err, "创建连线失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReflections, WorkerID: wid})
	c.Ok(created.ToJSON())
	return nil
}

func (h *ReflectionHandler) updateEdge(c *services.Ctx) error {
	wid := c.Param("workerId")
	gid := c.Param("gid")
	eid := c.Param("eid")
	g, err := h.graphs.FindByID(gid)
	if err != nil {
		rethrow(err, "查询反思图失败")
	}
	if g == nil || g.WorkerID != wid {
		panic(common.ErrNotFound("反思图不存在: " + gid))
	}
	e, err := h.edges.FindByID(eid)
	if err != nil {
		rethrow(err, "查询连线失败")
	}
	if e == nil || e.GraphID != gid {
		panic(common.ErrNotFound("连线不存在: " + eid))
	}
	b := c.Body()
	if v := b.Get("seq"); v != nil {
		e.Seq = c.Num("seq", e.Seq)
	}
	updated, err := h.edges.Update(e)
	if err != nil {
		rethrow(err, "更新连线失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReflections, WorkerID: wid})
	c.Ok(updated.ToJSON())
	return nil
}

func (h *ReflectionHandler) deleteEdge(c *services.Ctx) error {
	wid := c.Param("workerId")
	gid := c.Param("gid")
	eid := c.Param("eid")
	g, err := h.graphs.FindByID(gid)
	if err != nil {
		rethrow(err, "查询反思图失败")
	}
	if g == nil || g.WorkerID != wid {
		panic(common.ErrNotFound("反思图不存在: " + gid))
	}
	e, err := h.edges.FindByID(eid)
	if err != nil {
		rethrow(err, "查询连线失败")
	}
	if e == nil || e.GraphID != gid {
		panic(common.ErrNotFound("连线不存在: " + eid))
	}
	if err := h.edges.Delete(eid); err != nil {
		rethrow(err, "删除连线失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReflections, WorkerID: wid})
	c.OkEmpty()
	return nil
}

// ---------------------------------------------------------- 运行

func (h *ReflectionHandler) runGraph(c *services.Ctx) error {
	wid := c.Param("workerId")
	gid := c.Param("gid")
	g, err := h.graphs.FindByID(gid)
	if err != nil {
		rethrow(err, "查询反思图失败")
	}
	if g == nil || g.WorkerID != wid {
		panic(common.ErrNotFound("反思图不存在: " + gid))
	}
	task := c.Str("task")
	if task == "" {
		panic(common.ErrBadRequest("缺少运行任务 task"))
	}
	mode := c.Str("mode")
	run, rerr := h.engine.Submit(reflectsvc.ExecuteOptions{WorkerID: wid, GraphID: gid, Task: task, Mode: mode})
	if rerr != nil && run == nil {
		rethrow(rerr, "触发反思图运行失败")
	}
	// 即使被 E1 校验拒绝（run 已落库为 rejected），也把 run 返回给前端展示。
	if rerr != nil {
		c.Ok(run.ToJSON())
		return nil
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReflections, WorkerID: wid})
	c.Ok(run.ToJSON())
	return nil
}

func (h *ReflectionHandler) listRuns(c *services.Ctx) error {
	wid := c.Param("workerId")
	rs, err := h.runs.ListByWorker(wid)
	if err != nil {
		rethrow(err, "列出运行失败")
	}
	arr := jsonx.NewArray()
	for _, r := range rs {
		arr.Add(r.ToJSON())
	}
	c.Ok(arr)
	return nil
}

func (h *ReflectionHandler) runDetail(c *services.Ctx) error {
	wid := c.Param("workerId")
	rid := c.Param("rid")
	r, err := h.runs.FindByID(rid)
	if err != nil {
		rethrow(err, "查询运行失败")
	}
	if r == nil || r.WorkerID != wid {
		panic(common.ErrNotFound("运行不存在: " + rid))
	}
	nrs, err := h.nodeRuns.ListByRun(rid)
	if err != nil {
		rethrow(err, "查询节点运行失败")
	}
	rfs, err := h.reflections.ListByRun(rid)
	if err != nil {
		rethrow(err, "查询反思记录失败")
	}
	nodes, err := h.nodes.ListByGraph(r.GraphID)
	if err != nil {
		rethrow(err, "查询图节点失败")
	}
	nrsArr := jsonx.NewArray()
	// 反思记录按 NodeRunID 分组挂到各 nodeRun.reflections（smoke/e2e 按节点断言反思轮次）；
	// 顶层 reflections 数组保留（运行详情弹窗按整体展示）。
	rfByNodeRun := map[string]*jsonx.Array{}
	for _, rf := range rfs {
		arr := rfByNodeRun[rf.NodeRunID]
		if arr == nil {
			a := jsonx.NewArray()
			arr = &a
			rfByNodeRun[rf.NodeRunID] = arr
		}
		arr.Add(rf.ToJSON())
	}
	for _, nr := range nrs {
		obj := nr.ToJSON()
		if arr := rfByNodeRun[nr.ID]; arr != nil {
			obj = obj.Put("reflections", arr)
		}
		nrsArr.Add(obj)
	}
	rfArr := jsonx.NewArray()
	for _, rf := range rfs {
		rfArr.Add(rf.ToJSON())
	}
	nodesArr := jsonx.NewArray()
	for _, n := range nodes {
		nodesArr.Add(n.ToJSON())
	}
	c.Ok(r.ToJSON().Put("nodeRuns", nrsArr).Put("reflections", rfArr).Put("nodes", nodesArr))
	return nil
}

// submitRunFeedback 提交运行的人工反馈（M-5 赞/踩）。
//
// 仅更新 reflect_runs.feedback 单字段（""/up/down），不影响运行结果、节点运行或反思记录。
// 用于第 15 节 M-5「人工采纳率」轻量统计：人在运行详情页查看后，认可「这次反思有价值」的比例。
func (h *ReflectionHandler) submitRunFeedback(c *services.Ctx) error {
	wid := c.Param("workerId")
	rid := c.Param("rid")
	r, err := h.runs.FindByID(rid)
	if err != nil {
		rethrow(err, "查询运行失败")
	}
	if r == nil || r.WorkerID != wid {
		panic(common.ErrNotFound("运行不存在: " + rid))
	}
	fb := c.Str("feedback")
	if fb != "up" && fb != "down" {
		panic(common.ErrBadRequest("feedback 仅支持 up / down"))
	}
	if err := h.runs.SetFeedback(rid, fb); err != nil {
		rethrow(err, "提交反馈失败")
	}
	r.Feedback = fb
	c.Ok(r.ToJSON())
	return nil
}

// chooseRunBranch 指定某结束分支产出为该运行的最终产出（R-79）。
//
// 仅更新 reflect_runs.chosen_branch 单字段并同步重算 last_output（见 dao.SetChosenBranch），
// 不影响聊天已发出的回复、不重跑、不引入第二执行体（X-1）。需先经 runDetail 取得各结束分支 NodeRun 的 id。
func (h *ReflectionHandler) chooseRunBranch(c *services.Ctx) error {
	wid := c.Param("workerId")
	rid := c.Param("rid")
	r, err := h.runs.FindByID(rid)
	if err != nil {
		rethrow(err, "查询运行失败")
	}
	if r == nil || r.WorkerID != wid {
		panic(common.ErrNotFound("运行不存在: " + rid))
	}
	branchID := c.Str("branchNodeRunId")
	if branchID == "" {
		panic(common.ErrBadRequest("branchNodeRunId 不能为空"))
	}
	if err := h.runs.SetChosenBranch(rid, branchID); err != nil {
		rethrow(err, "指定结束分支失败")
	}
	updated, err := h.runs.FindByID(rid)
	if err != nil {
		rethrow(err, "刷新运行失败")
	}
	c.Ok(updated.ToJSON())
	return nil
}

// skipRunNode 运行中途人工指定跳过某节点（R-80）。
//
// 委托 engine.SkipNode 做全部约束校验（运行进行中 + 节点属于该 run 的图 + 非开始/结束节点 + 尚未开工），
// 通过则写 DB（dynamic_skips）并通知运行中的引擎在到达该节点时按 R-53 直通。不影响已发聊天回复、不重跑、不引入第二执行体。
func (h *ReflectionHandler) skipRunNode(c *services.Ctx) error {
	wid := c.Param("workerId")
	rid := c.Param("rid")
	r, err := h.runs.FindByID(rid)
	if err != nil {
		rethrow(err, "查询运行失败")
	}
	if r == nil || r.WorkerID != wid {
		panic(common.ErrNotFound("运行不存在: " + rid))
	}
	nodeID := c.Str("nodeId")
	if nodeID == "" {
		panic(common.ErrBadRequest("nodeId 不能为空"))
	}
	reason := c.Str("reason")
	if err := h.engine.SkipNode(rid, nodeID, reason); err != nil {
		rethrow(err, "指定跳过失败")
	}
	updated, err := h.runs.FindByID(rid)
	if err != nil {
		rethrow(err, "刷新运行失败")
	}
	c.Ok(updated.ToJSON())
	return nil
}

func (h *ReflectionHandler) cancelRun(c *services.Ctx) error {
	wid := c.Param("workerId")
	rid := c.Param("rid")
	r, err := h.runs.FindByID(rid)
	if err != nil {
		rethrow(err, "查询运行失败")
	}
	if r == nil || r.WorkerID != wid {
		panic(common.ErrNotFound("运行不存在: " + rid))
	}
	h.engine.Cancel(rid)
	c.OkEmpty()
	return nil
}

func (h *ReflectionHandler) deleteRun(c *services.Ctx) error {
	wid := c.Param("workerId")
	rid := c.Param("rid")
	r, err := h.runs.FindByID(rid)
	if err != nil {
		rethrow(err, "查询运行失败")
	}
	if r == nil || r.WorkerID != wid {
		panic(common.ErrNotFound("运行不存在: " + rid))
	}
	if err := h.runs.Delete(rid); err != nil { // nodeRuns / reflections 级联删
		rethrow(err, "删除运行失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReflections, WorkerID: wid})
	c.OkEmpty()
	return nil
}

func (h *ReflectionHandler) clearRuns(c *services.Ctx) error {
	wid := c.Param("workerId")
	if _, err := h.runs.Prune(wid, 0); err != nil { // keep=0 → 清空全部
		rethrow(err, "清空运行失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReflections, WorkerID: wid})
	c.OkEmpty()
	return nil
}

func (h *ReflectionHandler) smartPreview(c *services.Ctx) error {
	wid := c.Param("workerId")
	gid := c.Param("gid")
	g, err := h.graphs.FindByID(gid)
	if err != nil {
		rethrow(err, "查询反思图失败")
	}
	if g == nil || g.WorkerID != wid {
		panic(common.ErrNotFound("反思图不存在: " + gid))
	}
	task := c.Str("task")
	if task == "" {
		panic(common.ErrBadRequest("缺少 task"))
	}
	skip, skipAll, err := h.engine.PreviewSmart(reflectsvc.ExecuteOptions{WorkerID: wid, GraphID: gid, Task: task})
	if err != nil {
		rethrow(err, "智能裁剪预览失败")
	}
	skipObj := jsonx.NewObject()
	for k, v := range skip {
		skipObj.Put(k, v)
	}
	c.Ok(jsonx.NewObject().Put("skipAll", skipAll).Put("skip", skipObj))
	return nil
}

// generateDraft 智能生成反思图草稿（R-55）。不落库，返回可编辑草稿 + 校验结论。
func (h *ReflectionHandler) generateDraft(c *services.Ctx) error {
	wid := c.Param("workerId")
	description := c.Str("description", "desc", "text")
	if description == "" {
		panic(common.ErrBadRequest("缺少 description"))
	}
	draft, err := h.engine.GenerateDraft(wid, description)
	if err != nil {
		rethrow(err, "智能生成反思图草稿失败")
	}
	// 把 Draft 结构转成对外 JSON（复用 jsonx 以保证字段命名与既有响应一致）。
	nodesArr := jsonx.NewArray()
	for _, n := range draft.Nodes {
		no := jsonx.NewObject()
		no.Put("tempId", n.TempID)
		no.Put("type", n.Type)
		no.Put("taskDesc", n.TaskDesc)
		no.Put("workRole", n.WorkRole)
		no.Put("workSystemPrompt", n.WorkSystemPrompt)
		no.Put("reflectRole", n.ReflectRole)
		no.Put("reflectPrompt", n.ReflectPrompt)
		no.Put("reflectModel", n.ReflectModel)
		no.Put("enableReflect", n.EnableReflect)
		no.Put("maxReviews", n.MaxReviews)
		no.Put("passScore", n.PassScore)
		no.Put("exhaustAction", n.ExhaustAction)
		nodesArr.Add(no)
	}
	edgesArr := jsonx.NewArray()
	for _, e := range draft.Edges {
		eo := jsonx.NewObject()
		eo.Put("from", e.From)
		eo.Put("to", e.To)
		eo.Put("seq", e.Seq)
		edgesArr.Add(eo)
	}
	violArr := jsonx.NewArray()
	for _, v := range draft.Violations {
		violArr.Add(jsonx.NewObject().Put("code", v.Code).Put("message", v.Message))
	}
	c.Ok(jsonx.NewObject().
		Put("name", draft.Name).
		Put("nodes", nodesArr).
		Put("edges", edgesArr).
		Put("valid", draft.Valid).
		Put("violations", violArr))
	return nil
}
