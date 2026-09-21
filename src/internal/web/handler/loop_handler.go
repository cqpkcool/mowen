package handler

import (
	"encoding/json"
	"strings"
	"sync"

	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// graphSnap 整图快照（节点 + 连线），用于服务端撤销/重做。
// 快照取自已落库的真实实体（含未脱敏的模型配置），因此撤销不会丢失真实 apiKey。
type graphSnap struct {
	nodes []*loopdao.LoopNode
	edges []*loopdao.LoopEdge
}

// WORKER_LOOP_PREFIX worker agent loop 画布路由前缀（1:1 挂在 worker 下，无图列表）。
var WORKER_LOOP_PREFIX = "/api/ai/workers"

// AgentLoopHandler worker agent loop 画布 HTTP 层入口。
//
// 仅做参数解析与响应包络；编排逻辑委托 loopsvc.Engine；全部路由按 :workerId 寻址，
// 画布为 worker 的「一对一属性」（无 is_default、无图列表、无复制图）。
type AgentLoopHandler struct {
	engine   *loopsvc.Engine
	owner    *WorkerHandler
	loops    loopdao.AgentLoopDao
	nodes    loopdao.LoopNodeDao
	edges    loopdao.LoopEdgeDao
	runs     loopdao.LoopRunDao
	nodeRuns loopdao.LoopNodeRunDao
	convDao  daosvc.IConversationDao

	// 撤销/重做：服务端快照缓冲（按 worker 隔离），撤销存「变更前」整图、重做存「变更后」整图。
	// 用服务端快照而非前端回传，避免前端 ToJSON 脱敏的模型配置在恢复时丢失真实 apiKey。
	bufMu   sync.Mutex
	undoBuf map[string][]*graphSnap
	redoBuf map[string][]*graphSnap
}

// NewAgentLoopHandler 构造。
func NewAgentLoopHandler(engine *loopsvc.Engine, owner *WorkerHandler,
	loops loopdao.AgentLoopDao, nodes loopdao.LoopNodeDao, edges loopdao.LoopEdgeDao,
	runs loopdao.LoopRunDao, nodeRuns loopdao.LoopNodeRunDao,
	convDao daosvc.IConversationDao) *AgentLoopHandler {
	return &AgentLoopHandler{engine: engine, owner: owner, loops: loops, nodes: nodes, edges: edges,
		runs: runs, nodeRuns: nodeRuns, convDao: convDao}
}

// Register 编排注册路由（全部按 :workerId 寻址，singular）。
func (h *AgentLoopHandler) Register(r *services.Router) {
	p := WORKER_LOOP_PREFIX + "/:workerId/agentloop"

	r.Get(p, h.getLoop)
	r.Put(p, h.updateLoop)
	// 节点 CRUD（singular：worker 下直接增删改查，无图 id）。
	r.Post(p+"/nodes", h.createNode)
	r.Put(p+"/nodes/:nid", h.updateNode)
	r.Delete(p+"/nodes/:nid", h.deleteNode)
	// 单节点测试：从入口沿真实路由跑到目标节点（非持久化），返回该节点「提交了什么/返回了什么/流入下个节点什么」。
	r.Post(p+"/nodes/:nid/test", h.testNode)
	// 连线 CRUD。
	r.Post(p+"/edges", h.createEdge)
	r.Put(p+"/edges/:eid", h.updateEdge)
	r.Delete(p+"/edges/:eid", h.deleteEdge)
	// 重置为内置默认画布 / 自动布局（拓扑分层，覆盖全部节点坐标）/ 切换默认类型 / 运行触发与历史。
	r.Post(p+"/reset", h.resetLoop)
	r.Post(p+"/type", h.changeLoopType)
	r.Get(p+"/templates", h.listTemplates)
	r.Post(p+"/relayout", h.relayoutLoop)
	r.Post(p+"/run", h.runLoop)
	r.Post(p+"/runs/:rid/cancel", h.cancelRun)
	r.Get(p+"/runs", h.listRuns)
	r.Get(p+"/runs/:rid", h.runDetail)
	r.Delete(p+"/runs/:rid", h.deleteRun)
	// 任务运行统计：通过 agentloop_runs / agentloop_node_runs / chat_events 三表聚合某任务的运行摘要与步骤轨迹。
	r.Get(WORKER_LOOP_PREFIX+"/:workerId/tasks/:taskId/run-stats", h.getTaskRunStats)
	// 撤销 / 重做（服务端快照，保护真实模型配置不被脱敏回传覆盖）。
	r.Post(p+"/undo", h.undoLoop)
	r.Post(p+"/redo", h.redoLoop)
	// 批量保存坐标（一次拖拽多个节点只打一个请求）。
	r.Put(p+"/positions", h.updatePositions)
}

// ---------------------------------------------------------- 画布

// ensureLoop 取画布；若不存在则 seeds 一份内置默认画布（保证 GET 永远有内容）。
func (h *AgentLoopHandler) ensureLoop(wid string) (*loopdao.AgentLoop, error) {
	g, err := h.loops.GetByWorker(wid)
	if err != nil {
		return nil, err
	}
	if g == nil {
		g = &loopdao.AgentLoop{WorkerID: wid, Enabled: true, Mode: loopdao.LoopModeStrict,
			MaxIterations: 0, Status: loopdao.LoopStatusIdle, LoopType: loopdao.LoopTypeStandard}
		if _, err = h.loops.Upsert(g); err != nil {
			return nil, err
		}
		if err = h.seedDefaultGraph(wid); err != nil {
			return nil, err
		}
		g, _ = h.loops.GetByWorker(wid)
	}
	return g, nil
}

func (h *AgentLoopHandler) seedDefaultGraph(wid string) error {
	// 单一事实来源：与 worker 创建种子（dao.SeedDefaultAgentLoop）同一份 5 节点真实 loop
	// （start→model→branch→tools→end，tools→model 回环）。禁止 handler 自定义默认图。
	return loopdao.SeedDefaultGraph(h.nodes, h.edges, wid, h.workerConfigOf(wid))
}

func (h *AgentLoopHandler) attach(g *loopdao.AgentLoop) {
	ns, _ := h.nodes.ListByWorker(g.WorkerID)
	es, _ := h.edges.ListByWorker(g.WorkerID)
	g.Nodes = ns
	g.Edges = es
}

// ---------------------------------------------------------- 撤销 / 重做（服务端快照）

// pushUndo 在「变更前」调用：捕获当前整图真实状态进撤销栈，并清空重做栈。
func (h *AgentLoopHandler) pushUndo(wid string) {
	snap := h.captureGraph(wid)
	h.bufMu.Lock()
	if h.undoBuf == nil {
		h.undoBuf = map[string][]*graphSnap{}
		h.redoBuf = map[string][]*graphSnap{}
	}
	h.undoBuf[wid] = append(h.undoBuf[wid], snap)
	if len(h.undoBuf[wid]) > 60 {
		h.undoBuf[wid] = h.undoBuf[wid][1:]
	}
	h.redoBuf[wid] = nil
	h.bufMu.Unlock()
}

// captureGraph 深拷贝当前画布的真实实体（含未脱敏的模型配置）。
func (h *AgentLoopHandler) captureGraph(wid string) *graphSnap {
	ns, _ := h.nodes.ListByWorker(wid)
	es, _ := h.edges.ListByWorker(wid)
	cp := &graphSnap{nodes: make([]*loopdao.LoopNode, 0, len(ns)), edges: make([]*loopdao.LoopEdge, 0, len(es))}
	for _, n := range ns {
		c := *n
		cp.nodes = append(cp.nodes, &c)
	}
	for _, e := range es {
		c := *e
		cp.edges = append(cp.edges, &c)
	}
	return cp
}

// undo 弹出撤销栈顶快照并应用；应用「前」的当前态压入重做栈，供 redo 还原。
func (h *AgentLoopHandler) undo(wid string) (bool, error) {
	h.bufMu.Lock()
	if h.undoBuf == nil || len(h.undoBuf[wid]) == 0 {
		h.bufMu.Unlock()
		return false, nil
	}
	snap := h.undoBuf[wid][len(h.undoBuf[wid])-1]
	h.undoBuf[wid] = h.undoBuf[wid][:len(h.undoBuf[wid])-1]
	// 关键：先保存「撤销前」的当前态到重做栈——redo 才能还原回这一刻。
	cur := h.captureGraph(wid)
	if h.redoBuf == nil {
		h.redoBuf = map[string][]*graphSnap{}
	}
	h.redoBuf[wid] = append(h.redoBuf[wid], cur)
	if len(h.redoBuf[wid]) > 60 {
		h.redoBuf[wid] = h.redoBuf[wid][1:]
	}
	h.bufMu.Unlock()

	if err := h.applySnapshot(wid, snap); err != nil {
		return false, err
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	return true, nil
}

// redo 弹出重做栈顶快照并应用；应用「前」的当前态压回撤销栈，保证可继续 undo。
func (h *AgentLoopHandler) redo(wid string) (bool, error) {
	h.bufMu.Lock()
	if h.redoBuf == nil || len(h.redoBuf[wid]) == 0 {
		h.bufMu.Unlock()
		return false, nil
	}
	snap := h.redoBuf[wid][len(h.redoBuf[wid])-1]
	h.redoBuf[wid] = h.redoBuf[wid][:len(h.redoBuf[wid])-1]
	cur := h.captureGraph(wid)
	if h.undoBuf == nil {
		h.undoBuf = map[string][]*graphSnap{}
	}
	h.undoBuf[wid] = append(h.undoBuf[wid], cur)
	if len(h.undoBuf[wid]) > 60 {
		h.undoBuf[wid] = h.undoBuf[wid][1:]
	}
	h.bufMu.Unlock()

	if err := h.applySnapshot(wid, snap); err != nil {
		return false, err
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	return true, nil
}

// applySnapshot 用快照全量对账替换当前画布：仅删/增差异部分，已存在节点整行更新（保留真实配置）。
func (h *AgentLoopHandler) applySnapshot(wid string, snap *graphSnap) error {
	curN, _ := h.nodes.ListByWorker(wid)
	curE, _ := h.edges.ListByWorker(wid)
	curNByID := map[string]*loopdao.LoopNode{}
	for _, n := range curN {
		curNByID[n.ID] = n
	}
	snapNByID := map[string]*loopdao.LoopNode{}
	for _, n := range snap.nodes {
		snapNByID[n.ID] = n
	}
	// 删除 db 有、快照无的节点
	for id := range curNByID {
		if _, ok := snapNByID[id]; !ok {
			if e := h.nodes.Delete(id); e != nil {
				return e
			}
		}
	}
	// 删除 db 有、快照无的边
	curEKey := map[string]*loopdao.LoopEdge{}
	for _, e := range curE {
		curEKey[e.FromNode+"->"+e.ToNode] = e
	}
	snapEKey := map[string]*loopdao.LoopEdge{}
	for _, e := range snap.edges {
		snapEKey[e.FromNode+"->"+e.ToNode] = e
	}
	for k, e := range curEKey {
		if _, ok := snapEKey[k]; !ok {
			if e2 := h.edges.Delete(e.ID); e2 != nil {
				return e2
			}
		}
	}
	// 增/改节点
	for _, n := range snap.nodes {
		if _, ok := curNByID[n.ID]; ok {
			if _, e := h.nodes.Update(n); e != nil {
				return e
			}
		} else {
			if _, e := h.nodes.Create(n); e != nil {
				return e
			}
		}
	}
	// 增/改边
	for _, e := range snap.edges {
		if _, ok := curEKey[e.FromNode+"->"+e.ToNode]; ok {
			if _, e2 := h.edges.Update(e); e2 != nil {
				return e2
			}
		} else {
			if _, e2 := h.edges.Create(e); e2 != nil {
				return e2
			}
		}
	}
	return nil
}

func (h *AgentLoopHandler) getLoop(c *services.Ctx) error {
	wid := c.Param("workerId")
	g, err := h.ensureLoop(wid)
	if err != nil {
		rethrow(err, "查询 agent loop 画布失败")
	}
	h.attach(g)
	loopdao.ApplyLoopDefaultPositions(g.Nodes, g.Edges)
	c.Ok(g.ToJSON())
	return nil
}

func (h *AgentLoopHandler) updateLoop(c *services.Ctx) error {
	wid := c.Param("workerId")
	g, err := h.ensureLoop(wid)
	if err != nil {
		rethrow(err, "查询 agent loop 画布失败")
	}
	b := c.Body()
	if v := b.Get("enabled"); v != nil {
		g.Enabled = toBool(v)
	}
	if has(b, "mode") {
		g.Mode = c.Str("mode")
	}
	if v := b.Get("maxIterations"); v != nil {
		g.MaxIterations = c.Num("maxIterations", g.MaxIterations)
	} else if v := b.Get("max_iterations"); v != nil {
		g.MaxIterations = c.Num("max_iterations", g.MaxIterations)
	}
	updated, err := h.loops.Update(g)
	if err != nil {
		rethrow(err, "更新 agent loop 画布失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.Ok(updated.ToJSON())
	return nil
}

func (h *AgentLoopHandler) resetLoop(c *services.Ctx) error {
	wid := c.Param("workerId")
	g, err := h.loops.GetByWorker(wid)
	if err != nil {
		rethrow(err, "查询 agent loop 画布失败")
	}
	// 重置为请求指定类型；未指定则回退「当前 loop_type」；仍无则 standard。
	loopType := c.Str("type", "loopType")
	if loopType == "" {
		if g != nil && g.LoopType != "" {
			loopType = g.LoopType
		} else {
			loopType = loopdao.LoopTypeStandard
		}
	}
	loopType = loopdao.NormalizeLoopType(loopType)
	h.pushUndo(wid)
	// 清掉原有节点/连线，重新 seeds 选定类型的默认画布。
	if ns, _ := h.nodes.ListByWorker(wid); ns != nil {
		for _, n := range ns {
			h.nodes.Delete(n.ID)
		}
	}
	if es, _ := h.edges.ListByWorker(wid); es != nil {
		for _, e := range es {
			h.edges.Delete(e.ID)
		}
	}
	if err := loopdao.SeedTemplateGraph(h.nodes, h.edges, wid, loopType, h.workerConfigOf(wid)); err != nil {
		rethrow(err, "重置 agent loop 画布失败")
	}
	// 同步更新画布当前类型。
	if g, err = h.loops.GetByWorker(wid); err == nil && g != nil {
		g.LoopType = loopType
		if _, err := h.loops.Update(g); err != nil {
			rethrow(err, "写入 agentloop 类型失败")
		}
	}
	if g == nil {
		g, _ = h.loops.GetByWorker(wid)
	}
	h.attach(g)
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.Ok(g.ToJSON())
	return nil
}

// listTemplates 返回支持的默认 agentloop 模板类型清单（供「加载默认画布」弹窗选择）。
func (h *AgentLoopHandler) listTemplates(c *services.Ctx) error {
	c.Ok(loopdao.LoopTemplateTypes())
	return nil
}

// changeLoopType 切换 worker agentloop 画布的「默认类型」：清空并重 seeds 对应模板图，并写入 loop_type。
//
// 这是「可选不同默认类型对应不同 agentloop」的核心入口。语义上等同于重 seeds 一份规范画布——
// 引擎只认图、不认类型，因此不同模板图 = 不同 agentloop（引擎零改动）。
// 调用方（前端）应在确认「会丢弃当前手绘」后再发起；本端仍做二次确认校验（仅接受已知类型）。
func (h *AgentLoopHandler) changeLoopType(c *services.Ctx) error {
	wid := c.Param("workerId")
	reqType := c.Str("type")
	if !loopdao.IsValidLoopType(reqType) {
		panic(common.ErrBadRequest("不支持的 agentloop 类型: " + reqType))
	}
	if _, err := h.loops.GetByWorker(wid); err != nil {
		rethrow(err, "查询 agent loop 画布失败")
	}
	h.pushUndo(wid)
	// 清空旧节点/连线。
	if ns, _ := h.nodes.ListByWorker(wid); ns != nil {
		for _, n := range ns {
			h.nodes.Delete(n.ID)
		}
	}
	if es, _ := h.edges.ListByWorker(wid); es != nil {
		for _, e := range es {
			h.edges.Delete(e.ID)
		}
	}
	// 重 seeds 选定类型的默认图。
	if err := loopdao.SeedTemplateGraph(h.nodes, h.edges, wid, reqType, h.workerConfigOf(wid)); err != nil {
		rethrow(err, "切换 agentloop 类型失败")
	}
	// 持久化当前类型。
	if g, err := h.loops.GetByWorker(wid); err == nil && g != nil {
		g.LoopType = reqType
		if _, err := h.loops.Update(g); err != nil {
			rethrow(err, "写入 agentloop 类型失败")
		}
	}
	g, _ := h.loops.GetByWorker(wid)
	h.attach(g)
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.Ok(g.ToJSON())
	return nil
}

// relayoutLoop 按拓扑分层重算全部节点坐标并持久化（前端「自动布局」按钮与重置默认画布共用，
// 保证前后端布局完全一致——避免前端 JS 布局与后端 ApplyLoopDefaultPositions 因回边切割方式不同而产生分歧）。
func (h *AgentLoopHandler) relayoutLoop(c *services.Ctx) error {
	wid := c.Param("workerId")
	if _, err := h.loops.GetByWorker(wid); err != nil {
		rethrow(err, "查询 agent loop 画布失败")
	}
	h.pushUndo(wid)
	ns, _ := h.nodes.ListByWorker(wid)
	es, _ := h.edges.ListByWorker(wid)
	if len(ns) == 0 {
		c.Ok(&loopdao.AgentLoop{WorkerID: wid})
		return nil
	}
	pos := loopdao.LoopDefaultPositions(ns, es)
	for _, n := range ns {
		if p, ok := pos[n.ID]; ok {
			n.PosX, n.PosY = p[0], p[1]
			if _, err := h.nodes.Update(n); err != nil {
				rethrow(err, "自动布局保存节点坐标失败")
			}
		}
	}
	g, _ := h.loops.GetByWorker(wid)
	h.attach(g)
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.Ok(g.ToJSON())
	return nil
}

// undoLoop / redoLoop 撤销 / 重做：服务端快照回放，保护真实模型配置不被脱敏回传覆盖。
func (h *AgentLoopHandler) undoLoop(c *services.Ctx) error {
	wid := c.Param("workerId")
	ok, err := h.undo(wid)
	if err != nil {
		rethrow(err, "撤销失败")
	}
	if !ok {
		c.Ok(emptyLoopJSON(wid))
		return nil
	}
	g, _ := h.loops.GetByWorker(wid)
	h.attach(g)
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.Ok(g.ToJSON())
	return nil
}

func (h *AgentLoopHandler) redoLoop(c *services.Ctx) error {
	wid := c.Param("workerId")
	ok, err := h.redo(wid)
	if err != nil {
		rethrow(err, "重做失败")
	}
	if !ok {
		c.Ok(emptyLoopJSON(wid))
		return nil
	}
	g, _ := h.loops.GetByWorker(wid)
	h.attach(g)
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.Ok(g.ToJSON())
	return nil
}

// emptyLoopJSON 空画布响应（无可撤销/重做时返回，前端据此提示）。
func emptyLoopJSON(wid string) jsonx.Object {
	return (&loopdao.AgentLoop{WorkerID: wid}).ToJSON()
}

// updatePositions 批量保存节点坐标（一次拖拽多个节点只打一个请求）。
// 请求体：{ positions: [{id, posX, posY}, ...] }。
func (h *AgentLoopHandler) updatePositions(c *services.Ctx) error {
	wid := c.Param("workerId")
	if _, err := h.loops.GetByWorker(wid); err != nil {
		rethrow(err, "查询 agent loop 画布失败")
	}
	h.pushUndo(wid)
	b := c.Body()
	type pos struct {
		ID   string `json:"id"`
		PosX int    `json:"posX"`
		PosY int    `json:"posY"`
	}
	var positions []pos
	if raw := b.Get("positions"); raw != nil {
		if bs, e := json.Marshal(raw); e == nil {
			_ = json.Unmarshal(bs, &positions)
		}
	}
	for _, p := range positions {
		if p.ID == "" {
			continue
		}
		n, err := h.nodes.FindByID(p.ID)
		if err != nil || n == nil || n.WorkerID != wid {
			continue
		}
		n.PosX, n.PosY = p.PosX, p.PosY
		if _, err := h.nodes.Update(n); err != nil {
			rethrow(err, "保存坐标失败")
		}
	}
	g, _ := h.loops.GetByWorker(wid)
	h.attach(g)
	c.Ok(g.ToJSON())
	return nil
}

// ---------------------------------------------------------- 节点

// copyWorkerConfig 新建节点时，未显式提供的干活配置从 worker 上复制（节点级覆写默认等于 worker 现状）。
//
// 只补空字段，不覆盖前端显式传入的值；modelConfig / memoryConfig 为 JSON 字符串，
// 空 / "{}" 视为未提供。复制在服务端用 workers 表明文完成——前端拿到的 modelConfig 已脱敏，
// 绝不能经前端回传明文。
// workerConfigOf 取 worker 的可继承配置（供节点干活配置复制）。查不到返回零值。
func (h *AgentLoopHandler) workerConfigOf(wid string) loopdao.WorkerConfig {
	w, err := h.owner.WorkersDao().FindByID(wid)
	if err != nil || w == nil {
		return loopdao.WorkerConfig{}
	}
	return loopdao.WorkerConfig{
		Role:         w.Role,
		SystemPrompt: w.SystemPrompt,
		Mode:         w.Mode,
		ModelConfig:  w.ModelConfig,
		MemoryConfig: w.MemoryConfig,
		Config:       w.Config,
		UserMemory:   w.UserMemory,
		ClientConfig: w.ClientConfig,
		// 反思配置默认等于 worker 自身的干活配置；节点可在弹窗里覆写。
		ReflectRole:   w.Role,
		ReflectPrompt: w.SystemPrompt,
		ReflectModel:  w.ModelConfig,
	}
}

func (h *AgentLoopHandler) copyWorkerConfig(wid string, n *loopdao.LoopNode) {
	h.workerConfigOf(wid).Apply(n)
}

// workerModelJSON 取 worker 落库的明文模型配置（含真实 apiKey），查不到返回空串。
//
// 只能用于服务端内部合并——worker 出口给前端的 modelConfig 一律经 MaskModelConfigJSON 脱敏，
// 绝不能拿前端回传的脱敏值当基座，否则明文密钥会被掩码串覆盖。
func (h *AgentLoopHandler) workerModelJSON(wid string) string {
	w, err := h.owner.WorkersDao().FindByID(wid)
	if err != nil || w == nil {
		return ""
	}
	return w.ModelConfig
}

// nodeModelBase 取节点模型配置的合并基座：优先节点自身已落库的明文配置，
// 为空（未单独配置）则回落 worker 的明文配置，保证「留空不修改」时密钥不丢。
func (h *AgentLoopHandler) nodeModelBase(wid, existing string) string {
	if !emptyJSON(existing) {
		return existing
	}
	if base := h.workerModelJSON(wid); base != "" {
		return base
	}
	return existing
}

// emptyJSON JSON 字符串是否为空（"" / "{}" / 空白）。
func emptyJSON(s string) bool {
	s = strings.TrimSpace(s)
	return s == "" || s == "{}"
}

// mergeModelJSONKeepKey 把前端传入的模型配置叠加到 base 上，并保留 base 的明文 apiKey。
//
// 语义与 worker 的 mergeModelConfig 一致：节点模型配置含明文 apiKey，而出口给前端一律脱敏
// （apiKey 变掩码串 + apiKeySet 标志），前端编辑时「留空不修改」即不回传 apiKey。
// 若此处整体覆盖，用户改一次温度就会把真实密钥抹成掩码串或空值，模型调用随即鉴权失败。
// override 中 apiKey 缺失 / 空串 / 恰为 base 密钥的掩码值，三种情况都保留 base 的明文。
func mergeModelJSONKeepKey(base, incoming string) string {
	if emptyJSON(incoming) {
		return base
	}
	bo, io := jsonx.ParseObject(base), jsonx.ParseObject(incoming)
	if io == nil {
		return base
	}
	if bo == nil {
		return incoming
	}
	out := bo.Copy()
	out.PutAll(io)
	keepBaseKey := true
	if av := io.Get("apiKey"); av != nil {
		if s, ok := av.(string); ok && strings.TrimSpace(s) != "" {
			// 脱敏串回传（等于 base 密钥的掩码）视为「未修改」，同样保留明文
			if bv, ok2 := bo.Get("apiKey").(string); ok2 && s == cfg.MaskKey(bv) {
				keepBaseKey = true
			} else {
				keepBaseKey = false
			}
		}
	}
	if keepBaseKey {
		if ev := bo.Get("apiKey"); ev != nil {
			out.Put("apiKey", ev)
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return base
	}
	return string(b)
}

func (h *AgentLoopHandler) createNode(c *services.Ctx) error {
	wid := c.Param("workerId")
	if _, err := h.ensureLoop(wid); err != nil {
		rethrow(err, "查询 agent loop 画布失败")
	}
	h.pushUndo(wid)
	b := c.Body()
	n := &loopdao.LoopNode{
		WorkerID:             wid,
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
		PassScore:            c.Num("passScore", 0),
		BranchCondJSON:       jsonField(b, "branchCond", "branch_cond"),
		PosX:                 c.Num("posX", 0),
		PosY:                 c.Num("posY", 0),
	}
	if v := b.Get("enableReflect"); v != nil {
		n.EnableReflect = toBool(v)
	} else if v := b.Get("enable_reflect"); v != nil {
		n.EnableReflect = toBool(v)
	} else if n.Type == loopdao.LoopNodeJudge || n.Type == loopdao.LoopNodeValidate {
		// 判定节点默认启用独立反思配置（与模板 seeds 行为一致），
		// 使「给判定节点单独配审查模型/提示词」在画布手动新增时也能开箱即用。
		n.EnableReflect = true
	}
	h.copyWorkerConfig(wid, n)
	// 前端显式传了模型配置时，与 worker 明文配置合并（保留 apiKey，见 mergeModelJSONKeepKey）。
	// 必须在 copyWorkerConfig 之后：先按「填空白」语义继承 worker 配置，再做密钥保全合并。
	if has(b, "workModel", "work_model") {
		n.WorkModelJSON = mergeModelJSONKeepKey(h.workerModelJSON(wid), jsonField(b, "workModel", "work_model"))
	}
	if has(b, "reflectModel", "reflect_model") {
		n.ReflectModelJSON = mergeModelJSONKeepKey(h.workerModelJSON(wid), jsonField(b, "reflectModel", "reflect_model"))
	}
	created, err := h.nodes.Create(n)
	if err != nil {
		rethrow(err, "创建节点失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.Ok(created.ToJSON())
	return nil
}

func (h *AgentLoopHandler) updateNode(c *services.Ctx) error {
	wid := c.Param("workerId")
	nid := c.Param("nid")
	n, err := h.nodes.FindByID(nid)
	if err != nil {
		rethrow(err, "查询节点失败")
	}
	if n == nil || n.WorkerID != wid {
		panic(common.ErrNotFound("节点不存在: " + nid))
	}
	h.pushUndo(wid)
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
		n.WorkModelJSON = mergeModelJSONKeepKey(h.nodeModelBase(wid, n.WorkModelJSON), jsonField(b, "workModel", "work_model"))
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
		n.ReflectModelJSON = mergeModelJSONKeepKey(h.nodeModelBase(wid, n.ReflectModelJSON), jsonField(b, "reflectModel", "reflect_model"))
	}
	if has(b, "passScore") {
		n.PassScore = c.Num("passScore", n.PassScore)
	}
	if has(b, "branchCond", "branch_cond") {
		n.BranchCondJSON = jsonField(b, "branchCond", "branch_cond")
	}
	if v := b.Get("enableReflect"); v != nil {
		n.EnableReflect = toBool(v)
	} else if v := b.Get("enable_reflect"); v != nil {
		n.EnableReflect = toBool(v)
	}
	if has(b, "posX", "pos_x") {
		n.PosX = c.Num("posX", n.PosX)
	}
	if has(b, "posY", "pos_y") {
		n.PosY = c.Num("posY", n.PosY)
	}
	updated, err := h.nodes.Update(n)
	if err != nil {
		rethrow(err, "更新节点失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.Ok(updated.ToJSON())
	return nil
}

func (h *AgentLoopHandler) deleteNode(c *services.Ctx) error {
	wid := c.Param("workerId")
	nid := c.Param("nid")
	n, err := h.nodes.FindByID(nid)
	if err != nil {
		rethrow(err, "查询节点失败")
	}
	if n == nil || n.WorkerID != wid {
		panic(common.ErrNotFound("节点不存在: " + nid))
	}
	h.pushUndo(wid)
	if n.Type == loopdao.LoopNodeStart || n.Type == loopdao.LoopNodeEnd {
		// 允许删除多余的开始 / 结束节点，但至少要保留一个，避免入口 / 出口被全部破坏。
		all, err := h.nodes.ListByWorker(wid)
		if err != nil {
			rethrow(err, "查询节点失败")
		}
		count := 0
		for _, node := range all {
			if node.Type == n.Type {
				count++
			}
		}
		if count <= 1 {
			panic(common.ErrBadRequest("必须保留至少一个" + n.Type + "节点"))
		}
	}
	if err := h.nodes.Delete(nid); err != nil {
		rethrow(err, "删除节点失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.OkEmpty()
	return nil
}

// testNode 单节点测试：从画布入口沿真实路由跑到目标节点（非持久化运行），
// 捕获每个节点对下游 LLM 的调用，返回「提交了什么数据 / 返回了什么数据 / 流入下个节点什么」。
// 与整轮运行（/run）共享引擎逻辑，但只跑到目标节点、不落库、带 I/O 探针。
func (h *AgentLoopHandler) testNode(c *services.Ctx) error {
	wid := c.Param("workerId")
	nid := c.Param("nid")
	task := c.Str("task")
	if task == "" {
		panic(common.ErrBadRequest("缺少测试任务 task"))
	}
	n, err := h.nodes.FindByID(nid)
	if err != nil {
		rethrow(err, "查询节点失败")
	}
	if n == nil || n.WorkerID != wid {
		panic(common.ErrNotFound("节点不存在: " + nid))
	}
	if h.engine == nil {
		panic(common.ErrBadRequest("agent loop 引擎未初始化"))
	}
	res, e := h.engine.TestNode(wid, nid, task)
	if e != nil {
		// ErrLoopDisabled 等是非致命错误：仍把错误信息回传给前端（便于在测试面板提示），
		// 而不是抛 500。其它错误照常上抛。
		if e == loopsvc.ErrLoopDisabled {
			c.Ok(jsonx.NewObject().
				Put("workerId", wid).
				Put("nodeId", nid).
				Put("reached", false).
				Put("error", "agent loop 画布未启用（请先在画布开关打开严格模式）"))
			return nil
		}
		rethrow(e, "测试节点失败")
	}
	c.Ok(res.ToJSON())
	return nil
}

// ---------------------------------------------------------- 连线

func (h *AgentLoopHandler) createEdge(c *services.Ctx) error {
	wid := c.Param("workerId")
	if _, err := h.ensureLoop(wid); err != nil {
		rethrow(err, "查询 agent loop 画布失败")
	}
	h.pushUndo(wid)
	from := c.Require("fromNode", "fromNode", "from")
	to := c.Require("toNode", "toNode", "to")
	fn, _ := h.nodes.FindByID(from)
	tn, _ := h.nodes.FindByID(to)
	if fn == nil || fn.WorkerID != wid || tn == nil || tn.WorkerID != wid {
		panic(common.ErrBadRequest("连线端点不属于该 worker 画布: " + from + " -> " + to))
	}
	if fn.Type == loopdao.LoopNodeEnd {
		panic(common.ErrBadRequest("「结束」节点不能作为连线源"))
	}
	if tn.Type == loopdao.LoopNodeStart {
		panic(common.ErrBadRequest("「开始」节点不能作为连线目标"))
	}
	if cnt, e := h.edges.CountBetween(wid, from, to); e == nil && cnt > 0 {
		panic(common.ErrBadRequest("已存在相同连线: " + from + " -> " + to))
	}
	e := &loopdao.LoopEdge{WorkerID: wid, FromNode: from, ToNode: to, Seq: 1}
	created, err := h.edges.Create(e)
	if err != nil {
		rethrow(err, "创建连线失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.Ok(created.ToJSON())
	return nil
}

func (h *AgentLoopHandler) updateEdge(c *services.Ctx) error {
	wid := c.Param("workerId")
	eid := c.Param("eid")
	e, err := h.edges.FindByID(eid)
	if err != nil {
		rethrow(err, "查询连线失败")
	}
	if e == nil || e.WorkerID != wid {
		panic(common.ErrNotFound("连线不存在: " + eid))
	}
	h.pushUndo(wid)
	b := c.Body()
	if v := b.Get("seq"); v != nil {
		e.Seq = c.Num("seq", e.Seq)
	}
	updated, err := h.edges.Update(e)
	if err != nil {
		rethrow(err, "更新连线失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.Ok(updated.ToJSON())
	return nil
}

func (h *AgentLoopHandler) deleteEdge(c *services.Ctx) error {
	wid := c.Param("workerId")
	eid := c.Param("eid")
	e, err := h.edges.FindByID(eid)
	if err != nil {
		rethrow(err, "查询连线失败")
	}
	if e == nil || e.WorkerID != wid {
		panic(common.ErrNotFound("连线不存在: " + eid))
	}
	h.pushUndo(wid)
	if err := h.edges.Delete(eid); err != nil {
		rethrow(err, "删除连线失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.OkEmpty()
	return nil
}

// ---------------------------------------------------------- 运行

func (h *AgentLoopHandler) runLoop(c *services.Ctx) error {
	wid := c.Param("workerId")
	task := c.Str("task")
	if task == "" {
		panic(common.ErrBadRequest("缺少运行任务 task"))
	}
	// 异步运行：立即返回 status=running 的 run 句柄，真正的整轮 loop 在后台 goroutine 执行，
	// 避免 HTTP 请求被多次 LLM 调用长时间阻塞；完成时通过 OnComplete 发布 SSE 事件让前端刷新。
	run, err := h.engine.RunForWorkerAsync(wid, task, "", loopsvc.RunOptions{
		CancelCh: make(chan struct{}),
		OnComplete: func(r *loopdao.LoopRun) {
			h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
		},
	})
	if err != nil {
		if run != nil {
			c.Ok(run.ToJSON())
			return nil
		}
		rethrow(err, "触发 agent loop 运行失败")
	}
	c.Ok(run.ToJSON())
	return nil
}

// cancelRun 中止一个正在运行的 agent loop（按 runID）。调用 Engine.Cancel 关闭对应 cancel 通道。
func (h *AgentLoopHandler) cancelRun(c *services.Ctx) error {
	rid := c.Param("rid")
	if rid == "" {
		panic(common.ErrBadRequest("缺少 run id"))
	}
	h.engine.Cancel(rid)
	c.OkEmpty()
	return nil
}

func (h *AgentLoopHandler) listRuns(c *services.Ctx) error {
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

func (h *AgentLoopHandler) runDetail(c *services.Ctx) error {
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
	nrsArr := jsonx.NewArray()
	for _, nr := range nrs {
		nrsArr.Add(nr.ToJSON())
	}
	c.Ok(r.ToJSON().Put("nodeRuns", nrsArr))
	return nil
}

func (h *AgentLoopHandler) deleteRun(c *services.Ctx) error {
	wid := c.Param("workerId")
	rid := c.Param("rid")
	r, err := h.runs.FindByID(rid)
	if err != nil {
		rethrow(err, "查询运行失败")
	}
	if r == nil || r.WorkerID != wid {
		panic(common.ErrNotFound("运行不存在: " + rid))
	}
	if err := h.runs.Delete(rid); err != nil {
		rethrow(err, "删除运行失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.OkEmpty()
	return nil
}

// getTaskRunStats 通过 agentloop_runs / agentloop_node_runs / chat_events 三表，聚合某任务的一次运行摘要与步骤轨迹。
//
// 关联策略（兼容「未落 task_id 的历史 run」与「经引擎的新 run」）：
//   - 优先按 worker_id + run.started_at 时间窗（任务创建时刻 ±2min）匹配：run 的 started_at 即 runOne 开始处理该任务的时刻，
//     与 tasks.created_at 毫秒级一致（已用真实数据验证）。
//   - 兜底按 run.task 文本与任务 user_text 完全相等匹配（worker 内唯一长文本，碰撞概率极低）。
//
// 指标口径：
//   - 模型调用次数 = model 类型节点运行数（每个 model 节点执行 = 一次 LLM 调用）。
//   - 完成步数 = 非 pending 的节点运行总数（每个节点执行 = 一步）。
//   - 使用模型 = worker 当前生效模型配置（引擎修复后 model 节点恒跟随 worker，故即实际所用模型）。
//   - 无 run（如内置 loop 路径未走引擎）→ 全部指标改由 chat_events 推导，保证「用 chat_events 统计」的诉求成立。
func (h *AgentLoopHandler) getTaskRunStats(c *services.Ctx) error {
	wid := c.Param("workerId")
	tid := c.Param("taskId")

	task, err := h.owner.Tasks().FindByID(tid)
	if err != nil {
		rethrow(err, "查询任务失败")
	}

	result := jsonx.NewObject()
	result.Put("taskId", tid)
	result.Put("workerId", wid)

	summary := jsonx.NewObject()
	stepArr := jsonx.NewArray()
	msgArr := jsonx.NewArray()
	hasRun := false

	// 1) 关联 run：task_id 精确匹配优先，其次 worker_id + 时间窗，最后 run.task 文本兜底。
	var run *loopdao.LoopRun
	if task != nil && task.WorkerID == wid {
		if runs, rerr := h.runs.ListByTaskID(task.ID); rerr == nil && len(runs) > 0 {
			run = runs[0] // ListByTaskID 按 started_at 降序，首条即最新
		}
		if run == nil {
			runs, rerr := h.runs.ListByWorker(wid)
			if rerr == nil {
				for _, r := range runs {
					if r.StartedAt >= task.CreatedAt-120000 && r.StartedAt <= task.CreatedAt+120000 {
						run = r
						break
					}
				}
			}
			if run == nil {
				for _, r := range runs {
					if strings.TrimSpace(r.Task) == strings.TrimSpace(task.UserText) {
						run = r
						break
					}
				}
			}
		}
	}

	// 2) worker 当前生效模型（用于「使用模型」）。
	model := ""
	if w, werr := h.owner.WorkersDao().FindByID(wid); werr == nil && w != nil {
		mc := cfg.DefaultModelConfig().Merge(w.ModelConfigJSON())
		model = mc.Model
	}

	// 3) 步骤轨迹 + 计数（来自 agentloop_node_runs）。
	var startTime, endTime int64
	modelCalls, steps := 0, 0
	var nrs []*loopdao.LoopNodeRun
	var nerr error
	if run != nil {
		hasRun = true
		startTime = run.StartedAt
		endTime = run.EndedAt
		nrs, nerr = h.nodeRuns.ListByRun(run.ID)
		if nerr == nil {
			for _, nr := range nrs {
				if nr.Status == "pending" {
					continue
				}
				steps++
				if nr.NodeType == "model" {
					modelCalls++
				}
				stepArr.Add(nr.ToJSON())
			}
		}
	}

	// 4) chat_events 时间线（兜底推导 + 交叉验证「用 chat_events 统计」）。
	var chatFirst, chatLast int64
	msgRoles := make([]string, 0, 8)
	if task != nil && task.SessionID != "" {
		if msgs, merr := h.owner.Conversations().ListChatLogByTask(task.SessionID, tid); merr == nil {
			for _, m := range msgs {
				preview := m.Content
				if len(preview) > 160 {
					preview = preview[:160] + "…"
				}
				o := jsonx.NewObject()
				o.Put("role", m.Role)
				o.Put("createdAt", m.CreatedAt)
				o.Put("preview", preview)
				msgArr.Add(o)
				msgRoles = append(msgRoles, m.Role)
				if chatFirst == 0 || m.CreatedAt < chatFirst {
					chatFirst = m.CreatedAt
				}
				if m.CreatedAt > chatLast {
					chatLast = m.CreatedAt
				}
			}
		}
	}

	// 5) 无 run 路径（内置 loop 未走引擎）：用 chat_events 推导指标。
	if !hasRun {
		startTime = chatFirst
		endTime = chatLast
		for _, role := range msgRoles {
			switch role {
			case "assistant":
				modelCalls++
				steps++
			case "tool":
				steps++
			}
		}
	}

	durationMs := int64(0)
	if startTime > 0 && endTime > startTime {
		durationMs = endTime - startTime
	}

	runID, status, exitReason := "", "", ""
	if run != nil {
		runID = run.ID
		status = run.Status
		exitReason = run.ErrorMsg
	}

	summary.Put("runId", runID)
	summary.Put("startTime", startTime)
	summary.Put("endTime", endTime)
	summary.Put("durationMs", durationMs)
	summary.Put("status", status)
	summary.Put("exitReason", exitReason)
	summary.Put("modelCalls", modelCalls)
	summary.Put("steps", steps)
	summary.Put("model", model)

	// 6) 该任务最近一次真正提交给下游 LLM 的完整请求（model 节点运行时捕获）。
	latestModelRequest := jsonx.NewObject()
	if run != nil {
		var latest *loopdao.LoopNodeRun
		for _, nr := range nrs {
			if nr.NodeType != loopdao.LoopNodeModel {
				continue
			}
			if nr.RequestJSON == "" || nr.RequestJSON == "{}" {
				continue
			}
			if latest == nil || nr.StartedAt > latest.StartedAt {
				latest = nr
			}
		}
		if latest != nil {
			latestModelRequest = jsonx.ParseObject(latest.RequestJSON)
			if latestModelRequest == nil {
				latestModelRequest = jsonx.NewObject()
			}
			latestModelRequest.Put("_nodeRunId", latest.ID)
			latestModelRequest.Put("_startedAt", latest.StartedAt)
		}
	}

	result.Put("hasRun", hasRun)
	result.Put("summary", summary)
	result.Put("stepTrajectory", stepArr)
	result.Put("messages", msgArr)
	result.Put("latestModelRequest", latestModelRequest)

	c.Ok(result)
	return nil
}
