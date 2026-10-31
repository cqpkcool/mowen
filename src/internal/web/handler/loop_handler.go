package handler

import (
	"sync"

	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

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

	// tools 全局工具注册表：只服务「上传一份文档 → 整理成模板」那一趟（它不走画布，
	// 拿不到 agent 那侧的会话装配），其余路由一个都不碰它。nil＝那一趟的工具那一维不开
	// （见 newResumeTplTools 的第一道判据），形状与没有这一维时逐字节相同。
	tools tsvc.ToolRegistry

	// 撤销/重做：服务端快照缓冲（按 worker 隔离），撤销存「变更前」整图、重做存「变更后」整图。
	// 用服务端快照而非前端回传，避免前端 ToJSON 脱敏的模型配置在恢复时丢失真实 apiKey。
	bufMu   sync.Mutex
	undoBuf map[string][]*graphSnap
	redoBuf map[string][]*graphSnap

	// tplMigrateOnce 简历模板库「旧址 → 全局库」的搬迁只跑一趟（见 migrateResumeTemplates）。
	//
	// 为什么是进程级而不是请求级：搬迁要列全部员工的工作目录，每次列模板都重跑一遍等于
	// 把 N 次目录扫描挂在每一次面板打开上；而搬失败必须允许下一趟再试——所以错误只记不抛，
	// 这一枚 Once 只保证「成功之前不重复做无用功」。
	tplMigrateOnce sync.Once
}

// NewAgentLoopHandler 构造。
func NewAgentLoopHandler(engine *loopsvc.Engine, owner *WorkerHandler,
	loops loopdao.AgentLoopDao, nodes loopdao.LoopNodeDao, edges loopdao.LoopEdgeDao,
	runs loopdao.LoopRunDao, nodeRuns loopdao.LoopNodeRunDao,
	convDao daosvc.IConversationDao, tools tsvc.ToolRegistry) *AgentLoopHandler {
	return &AgentLoopHandler{engine: engine, owner: owner, loops: loops, nodes: nodes, edges: edges,
		runs: runs, nodeRuns: nodeRuns, convDao: convDao, tools: tools}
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
	// Word 样式上传：全仓唯一一条为模板开的写路由，上传即读样式快照递回面板、不落盘，无对应读路由。
	r.Post(p+"/word-template/uploads", h.uploadTemplates)
	// 简历模板库：列模板 / 预览渲染 / 上传 HTML 文档（交后台 agent 整理成模板+配套数据）/ 删除用户模板。
	r.Get(p+"/template-library", h.listResumeTemplates)
	// 模板库改树之后那一栏真正的读口：列成一棵树（目录 + 模板，可多层嵌套）。
	r.Get(p+"/template-library/tree", h.listResumeTemplateTree)
	r.Post(p+"/template-library/preview", h.previewResumeTemplate)
	r.Post(p+"/template-library/uploads", h.uploadResumeTemplates)
	// 上传弹窗里那格「怎么写」说明书的缺省正文（页面 GET 它填进文本框、用户改完随 uploads 的 spec 那格发回）。
	r.Get(p+"/template-library/upload-spec", h.getResumeTemplateUploadSpec)
	// 「改模板」那一页（2026-10-24 新增）：读模板源码 / 手改代码写回 / 一句提示词交给后台 agent 改。
	r.Get(p+"/template-library/source", h.getResumeTemplateSource)
	// 一份模板的数据规则（顶层栏目 + 骨架 + 规则正文）：面板「数据规则」那一页与
	// 「必须写出内容的栏目」那一格的读口；盘上有 <id>.schema.json 就交那一版，没有才按模板现推。
	r.Get(p+"/template-library/schema", h.getResumeTemplateSchema)
	// 面板「数据规则」那一页改完写回盘上那一枚 <id>.schema.json（2026-10-26：规则可改、每模板一份文件）。
	r.Post(p+"/template-library/schema", h.saveResumeTemplateSchema)
	r.Post(p+"/template-library/source", h.saveResumeTemplateSource)
	r.Post(p+"/template-library/revise", h.reviseResumeTemplate)
	// 树形目录的增删 + 移动一份模板（出厂与用户上传同一条路：改的是盘上那个文件的所在位置）。
	r.Post(p+"/template-library/dirs", h.createTemplateDir)
	r.Delete(p+"/template-library/dirs", h.deleteTemplateDir)
	r.Post(p+"/template-library/move", h.moveTemplate)
	// 右键那一行「在资源管理器中打开」：把树上一枚节点在系统文件管理器里露出来（与右侧文件面板同一个 act 名）。
	r.Post(p+"/template-library/reveal", h.openTemplateFolder)
	// 删用户模板：path 走 query（模板 id 含 /，`:id` 路径参数只能吃单段）。
	r.Delete(p+"/template-library/templates", h.deleteResumeTemplate)
	// 连线 CRUD。
	r.Post(p+"/edges", h.createEdge)
	r.Put(p+"/edges/:eid", h.updateEdge)
	r.Delete(p+"/edges/:eid", h.deleteEdge)
	// 重置为内置默认画布 / 自动布局（拓扑分层，覆盖全部节点坐标）/ 切换默认类型 / 运行触发与历史。
	r.Post(p+"/reset", h.resetLoop)
	r.Post(p+"/type", h.changeLoopType)
	r.Get(p+"/templates", h.listTemplates)
	// 逐类节点的输入/输出接口声明 + 全对连线兼容矩阵（只读、纯静态，供画布「接口」页签与拖线拦截查表）。
	r.Get(p+"/node-interfaces", h.nodeInterfaces)
	r.Post(p+"/relayout", h.relayoutLoop)
	r.Post(p+"/run", h.runLoop)
	r.Post(p+"/runs/:rid/cancel", h.cancelRun)
	r.Get(p+"/runs", h.listRuns)
	r.Get(p+"/runs/:rid", h.runDetail)
	r.Delete(p+"/runs/:rid", h.deleteRun)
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

// emptyLoopJSON 空画布响应（无可撤销/重做时返回，前端据此提示）。
func emptyLoopJSON(wid string) jsonx.Object {
	return (&loopdao.AgentLoop{WorkerID: wid}).ToJSON()
}
