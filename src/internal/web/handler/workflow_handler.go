package handler

import (
	"errors"
	"sort"
	"strings"
	"time"

	cfg "github.com/mowen/mowen-go/src/internal/config"

	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/schedule"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// WorkflowHandler 工作流模块的 HTTP 层入口（模仿定时任务 ScheduledTaskHandler）。
//
// 语义：工作流 = 一张带触发策略的画布（默认工作流 / 自动投简历等内置件 + 用户自建件）。
// 本 handler 只管工作流的 CRUD、启停、立即运行与执行记录；真正「到点触发画布」由
// workflow.Scheduler 在后端周期执行（进程级单例，无任值守），不在 HTTP 请求内跑整轮。
//
// ap 是投递引擎（可为 nil）：出预设画布与人工审核队列两条读路径、以及「审核通过真投递」
// 一条写路径。没有它，pending 记录只能躺在库里，人工审核在产品里并不存在。
type WorkflowHandler struct {
	store     *workflow.Store
	scheduler *workflow.Scheduler
	ap        *applypilot.AutoPilot
	// cand / candCfg：AI 求职员工档案的读写与提取，以及取 UploadsDir 的配置。
	// 为 nil 时三条档案出口统一 503（档案面板打不开，但工作流其余部分照跑）。
	cand    CandidateService
	candCfg cfg.ConfigService
	// boards：招聘源清单（boards.json）的读写与试抓。为 nil 时那三条出口统一 503，
	// 与档案同一形状——招聘源面板打不开，工作流其余部分照跑。
	boards BoardService
	// siteGen / siteFlows 站点工作流（一个招聘源一份已验证序列）的生成链与读侧。
	// siteFlowCause 装配时建表失败的那句病因：非空时三条出口统一 503 并把它带回界面，
	// 不许读成「这个招聘源还没生成过工作流」。
	siteGen       SiteFlowGeneratorService
	siteFlows     SiteFlowStoreService
	siteFlowCause string
	// workers 员工名册（可为 nil）：运行摘要是落库文本，里面写的是派发给哪个员工 ID。
	// 读记录时按名册把 ID 解析成可读名称；没装配就照原样显示 ID，绝不让整页挂掉。
	workers daosvc.IWorkersDao
	// workerFingerprint 取某员工当前模型的 provider/model（不含密钥）。
	// 回放工作流生成时把同一枚指纹固化进 playbook，读侧比对后点名「环境变了」。
	workerFingerprint func(workerID string) string
	// initCause 装配期建表/迁移失败的原句；store 为 nil 时把这句带回 503，
	// 别让用户对着「未装配」三个字猜数据库出了什么事。
	initCause string
}

// withWorkerFingerprint 注入模型指纹读取器（注册点用 WorkerHandler 那一份，避免另开配置入口）。
func (h *WorkflowHandler) withWorkerFingerprint(fn func(workerID string) string) *WorkflowHandler {
	h.workerFingerprint = fn
	return h
}

func (h *WorkflowHandler) withInitCause(cause string) *WorkflowHandler {
	h.initCause = cause
	return h
}

// notReadyMsg 模块降级时给界面的那句话。病因优先，其次才是含糊的「未装配」。
func (h *WorkflowHandler) notReadyMsg() string {
	if h != nil && strings.TrimSpace(h.initCause) != "" {
		return "工作流模块启动失败：" + h.initCause + "（修好数据后重启服务；详见日志）"
	}
	return "工作流模块未装配"
}

// executionDriftOf 回放工作流的「执行包漂移」提示。
//
// 快照摄于生成时刻，模型却恒取员工当前配置（nodes/override.go 不覆盖模型）。换模型、
// 换绑员工之后回放结果会变，而界面过去一律写「已按固化节点回放」，静默得像没发生过。
// 这里只做提示，不改执行：用户看到的仍是同一张固化图，只是知道了结果为什么会不同。
func (h *WorkflowHandler) executionDriftOf(w *workflow.Workflow) string {
	if w == nil || h.workerFingerprint == nil {
		return ""
	}
	p, ok := workflow.PlaybookFromWorkflow(w)
	if !ok {
		return ""
	}
	b := p.Source.Execution
	if b.SnapshotTakenAt == 0 {
		return "旧格式经验工作流：生成时没有记录执行环境，重新提炼一次可获得输入与环境指纹"
	}
	want := strings.TrimSpace(b.ModelFingerprint)
	cur := strings.TrimSpace(h.workerFingerprint(w.WorkerID))
	if want == "" || cur == "" || want == cur {
		return ""
	}
	return "⚠ 生成时模型 " + want + "，当前绑定员工的模型是 " + cur +
		"：节点与工具白名单仍按固化图回放，但模型输出会与上次不同。"
}

// NewWorkflowHandler 构造。
func NewWorkflowHandler(store *workflow.Store, scheduler *workflow.Scheduler, ap *applypilot.AutoPilot) *WorkflowHandler {
	return &WorkflowHandler{store: store, scheduler: scheduler, ap: ap}
}

// withWorkers 注入员工名册（注册点用 WorkerHandler 已装配的那一份 DAO，不另开 factory setter）。
func (h *WorkflowHandler) withWorkers(w daosvc.IWorkersDao) *WorkflowHandler {
	h.workers = w
	return h
}

// workerNameMap 每次现读名册：员工改名后，历史运行记录也要跟着显示新名字。
// 名册读失败时返回空表——摘要照原样显示 ID，不把「名册坏了」伪装成「没有员工」。
func (h *WorkflowHandler) workerNameMap() map[string]string {
	out := make(map[string]string)
	if h.workers == nil {
		return out
	}
	ws, err := h.workers.List()
	if err != nil {
		return out
	}
	for _, w := range ws {
		if w == nil {
			continue
		}
		id, name := strings.TrimSpace(w.ID), strings.TrimSpace(w.Name)
		if id != "" && name != "" {
			out[id] = name
		}
	}
	return out
}

// substituteWorkerNames 把摘要里的内部员工 ID 换成名称。
// 查不到的 ID（例如员工已被删除）一律原样保留：空白比一串 ID 更难归因。
// 只换长度 >= 6 的 ID——生产 id 形如 w-mow69f9h3764；单测里的 w1 这种短串
// 很可能是普通文本的子串，盲替换会把一句人话改坏。长 ID 优先，避免前缀互相吃掉。
func substituteWorkerNames(text string, names map[string]string) string {
	if text == "" || len(names) == 0 {
		return text
	}
	ids := make([]string, 0, len(names))
	for id, name := range names {
		if len(id) >= 6 && strings.TrimSpace(name) != "" {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return len(ids[i]) > len(ids[j]) })
	for _, id := range ids {
		text = replaceIDTokens(text, id, names[id])
	}
	return text
}

// isIDChar 内部 ID 允许的字符（本项目 IDOf 生成的是 w-xxxx 这类小写字母数字串）。
func isIDChar(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '-' || b == '_'
}

// replaceIDTokens 只换独立的 ID 串，不碰复合 ID 里的那一段。
// 会话默认 id 是 `default-w-xxxx`：盲 ReplaceAll 会把它改成 `default-员工名`，
// 那种「看着像名字其实不是 id」的文本比原来的 ID 更难排查。
func replaceIDTokens(text, id, name string) string {
	var b strings.Builder
	rest := text
	for {
		i := strings.Index(rest, id)
		if i < 0 {
			b.WriteString(rest)
			break
		}
		right := i + len(id)
		leftFree := i == 0 || !isIDChar(rest[i-1])
		rightFree := right == len(rest) || !isIDChar(rest[right])
		b.WriteString(rest[:i])
		if leftFree && rightFree {
			b.WriteString(name)
		} else {
			b.WriteString(id)
		}
		rest = rest[right:]
	}
	return b.String()
}

// requestNameMap 一次请求只取名册一次（列表里每条工作流都走 wfJSON，逐行 List() 会放大成 N 次 SQL）。
func (h *WorkflowHandler) requestNameMap(given []map[string]string) map[string]string {
	if len(given) > 0 && given[0] != nil {
		return given[0]
	}
	return h.workerNameMap()
}

func (h *WorkflowHandler) register(r *services.Router) {
	// 字面段路由在前：Router 按段数匹配，但保持「具体段先于 :id」这条本仓既有口径。
	// 档案三条必须先注册：/api/ai/workflows/candidate 与 /:id 同段数，字面段要排在通配之前。
	h.registerCandidateRoutes(r)
	h.registerBoardRoutes(r)
	// 站点预设清单：与 /api/ai/workflows/:id 同段数（四段），字面段必须排在通配之前，否则被 :id 吃掉。
	r.Get("/api/ai/workflows/site-presets", h.listSitePresets)
	r.Get("/api/ai/workflows/applications", h.applications)
	r.Post("/api/ai/workflows/applications/:appId/approve", h.approveApp)
	r.Post("/api/ai/workflows/applications/:appId/skip", h.skipApp)
	r.Get("/api/ai/workflows", h.list)
	r.Post("/api/ai/workflows", h.create)
	// 目录四条必须排在 /:id 之前：/folders 与 /:id 同段数，字面段先注册才不会被通配吃掉。
	r.Get("/api/ai/workflows/folders", h.listFolders)
	r.Post("/api/ai/workflows/folders", h.createFolder)
	r.Put("/api/ai/workflows/folders/:fid", h.updateFolder)
	r.Delete("/api/ai/workflows/folders/:fid", h.deleteFolder)
	r.Get("/api/ai/workflows/:id", h.get)
	r.Put("/api/ai/workflows/:id", h.update)
	r.Delete("/api/ai/workflows/:id", h.delete)
	r.Post("/api/ai/workflows/:id/toggle", h.toggle)
	r.Post("/api/ai/workflows/:id/run", h.runNow)
	r.Get("/api/ai/workflows/:id/runs", h.runs)
	// 运行记录的删除两条：/:id/runs 清空、/:id/runs/:rid 删单条。字面段 runs 与 folders 同段数，
	// 但 match() 逐段判字面值，folders/:fid 那条先注册且第 5 段是参数，不会互吃。
	r.Delete("/api/ai/workflows/:id/runs", h.clearRuns)
	r.Delete("/api/ai/workflows/:id/runs/:rid", h.deleteRun)
	h.registerSiteFlowRoutes(r)
}

// ready 未装配（store 为 nil）时统一降级返回 503。
func (h *WorkflowHandler) ready() bool { return h.store != nil }

// list 工作流列表（含上次运行信息与下次触发）。
func (h *WorkflowHandler) list(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", h.notReadyMsg())
		return nil
	}
	wfs, err := h.store.List()
	if err != nil {
		c.Fail(500, "WORKFLOW_LIST_FAILED", err.Error())
		return nil
	}
	arr := jsonx.NewArray()
	names := h.workerNameMap()
	for i := range wfs {
		arr.Add(h.wfJSON(&wfs[i], names))
	}
	// 左栏是「任意目录树」：目录必须与工作流一起下发，否则前端拼不出层次。
	// 目录读失败不许当成「没有目录」（否则用户建的分类会凭空消失），单独回 500 点名。
	folders, ferr := h.store.ListFolders()
	if ferr != nil {
		c.Fail(500, "WORKFLOW_FOLDERS_FAILED", ferr.Error())
		return nil
	}
	farr := jsonx.NewArray()
	for i := range folders {
		farr.Add(folderJSON(&folders[i]))
	}
	c.Ok(jsonx.NewObject().Put("workflows", arr).Put("folders", farr))
	return nil
}

// folderJSON 目录的外部形状：前端按 parentId 组建任意层级树。
func folderJSON(f *workflow.Folder) jsonx.Object {
	return jsonx.NewObject().Put("id", f.ID).Put("name", f.Name).Put("parentId", f.ParentID)
}

// listFolders 单独列目录（列表接口已一并下发，这条留给「只刷新目录」的场合）。
func (h *WorkflowHandler) listFolders(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", h.notReadyMsg())
		return nil
	}
	fs, err := h.store.ListFolders()
	if err != nil {
		c.Fail(500, "WORKFLOW_FOLDERS_FAILED", err.Error())
		return nil
	}
	arr := jsonx.NewArray()
	for i := range fs {
		arr.Add(folderJSON(&fs[i]))
	}
	c.Ok(jsonx.NewObject().Put("folders", arr))
	return nil
}

// createFolder 新建目录（name + 可选 parentId，parentId 空=根层）。
func (h *WorkflowHandler) createFolder(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", h.notReadyMsg())
		return nil
	}
	body := c.Body()
	name := strings.TrimSpace(body.Str("name"))
	if name == "" {
		c.Fail(400, "WORKFLOW_FOLDER_NAME_EMPTY", "目录名不能为空")
		return nil
	}
	f := &workflow.Folder{Name: name, ParentID: body.Str("parentId")}
	if err := h.store.SaveFolder(f); err != nil {
		c.Fail(common.ErrHTTPStatus(err), "WORKFLOW_FOLDER_SAVE_FAILED", err.Error())
		return nil
	}
	c.Ok(folderJSON(f))
	return nil
}

// updateFolder 重命名目录（parentId 不在这条里改：左栏菜单只给「重命名」，移动另开入口再说）。
func (h *WorkflowHandler) updateFolder(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", h.notReadyMsg())
		return nil
	}
	f, err := h.store.GetFolder(c.Param("fid"))
	if err != nil {
		c.Fail(common.ErrHTTPStatus(err), "WORKFLOW_FOLDER_GET_FAILED", err.Error())
		return nil
	}
	if f == nil {
		c.Fail(404, "WORKFLOW_FOLDER_NOT_FOUND", "目录不存在")
		return nil
	}
	if v := strings.TrimSpace(c.Body().Str("name")); v != "" {
		f.Name = v
	}
	if err := h.store.SaveFolder(f); err != nil {
		c.Fail(common.ErrHTTPStatus(err), "WORKFLOW_FOLDER_SAVE_FAILED", err.Error())
		return nil
	}
	c.Ok(folderJSON(f))
	return nil
}

// deleteFolder 删除空目录（非空时 400 点名让用户先清空，见 store.DeleteFolder）。
func (h *WorkflowHandler) deleteFolder(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", h.notReadyMsg())
		return nil
	}
	if err := h.store.DeleteFolder(c.Param("fid")); err != nil {
		c.Fail(common.ErrHTTPStatus(err), "WORKFLOW_FOLDER_DELETE_FAILED", err.Error())
		return nil
	}
	c.Ok(jsonx.NewObject().Put("ok", true))
	return nil
}

// create 新建工作流（带默认画布：开始 → 模型 → 结束）。
func (h *WorkflowHandler) create(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", h.notReadyMsg())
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
		Enabled:     true,
		Trigger:     body.Str("trigger"),
		Cron:        body.Str("cron"),
		IntervalSec: body.IntOr("intervalSec", 0),
		WorkerID:    body.Str("workerId"),
		FolderID:    body.Str("folderId"),
		Graph:       graph,
	}
	if w.Trigger == "" {
		w.Trigger = workflow.TriggerManual
	}
	if msg := validateWorkflowTrigger(w.Trigger, w.Cron, w.IntervalSec); msg != "" {
		c.Fail(400, "WORKFLOW_TRIGGER_INVALID", msg)
		return nil
	}
	if err := h.store.Save(w); err != nil {
		c.Fail(500, "WORKFLOW_SAVE_FAILED", err.Error())
		return nil
	}
	if h.scheduler != nil {
		h.scheduler.RefreshOne(w.ID)
	}
	c.Ok(h.wfJSON(w))
	return nil
}

// get 工作流详情。
func (h *WorkflowHandler) get(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", h.notReadyMsg())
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
		c.Fail(503, "WORKFLOW_NOT_READY", h.notReadyMsg())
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
	// 这两格用 Has 判有没有表达、而不是判非空：用户把下拉清回「未绑定」时要能存成空串，
	// 若按 Str()!="" 判，清空操作会被当成「没传」而保留旧值，界面上怎么清都清不掉。
	if body.Has("workerId") {
		w.WorkerID = body.Str("workerId")
	}
	// folderId 同 workerId：Has 判有没有表达，空串 = 移回根层。
	if body.Has("folderId") {
		w.FolderID = body.Str("folderId")
	}
	// 画布按「有没有传这一格」判，而不是「传过来有没有节点」：与上面 workerId/folderId 同口径。
	// 旧写法 len(g.Nodes)>0 会把「存一份空画布」当成「没传」而保留旧图——将来若有清空白板的入口，
	// 界面会表现为「怎么清都清不掉」，而接口层面看是保存成功。
	if body.Has("graph") {
		w.Graph = parseWorkflowGraph(body.Obj("graph"))
	}
	if msg := validateWorkflowTrigger(w.Trigger, w.Cron, w.IntervalSec); msg != "" {
		c.Fail(400, "WORKFLOW_TRIGGER_INVALID", msg)
		return nil
	}
	if err := h.store.Save(w); err != nil {
		c.Fail(500, "WORKFLOW_SAVE_FAILED", err.Error())
		return nil
	}
	if h.scheduler != nil {
		h.scheduler.RefreshOne(w.ID)
	}
	c.Ok(h.wfJSON(w))
	return nil
}

// delete 删除工作流。
func (h *WorkflowHandler) delete(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", h.notReadyMsg())
		return nil
	}
	id := c.Param("id")
	if err := h.store.Delete(id); err != nil {
		c.Fail(500, "WORKFLOW_DELETE_FAILED", err.Error())
		return nil
	}
	// ap_site_flows 无外键指向工作流，级联不会自动发生：不显式删就留孤儿行，
	// 而表上 UNIQUE(workflow_id,node_id) 会让下次同名新建读到上一份序列。
	// 失败只记日志不回 500——定义与记录已经删掉了，为一个附属表把「删除成功」说成失败更糟。
	if h.siteFlows != nil {
		if err := h.siteFlows.DeleteSiteFlowsByWorkflow(id); err != nil {
			common.LogOf("workflow").Warnf("删除工作流 %s 的站点序列失败（定义已删）：%v", id, err)
		}
	}
	c.OkEmpty()
	return nil
}

// toggle 启停（body {enabled}）。
func (h *WorkflowHandler) toggle(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", h.notReadyMsg())
		return nil
	}
	w, err := h.store.Get(c.Param("id"))
	if err != nil {
		// 读失败不是「不存在」：库在坏的时候回 404，用户会去查自己是不是打错了 id，而该查的是库。
		c.Fail(500, "WORKFLOW_LOAD_FAILED", err.Error())
		return nil
	}
	if w == nil {
		c.Fail(404, "WORKFLOW_NOT_FOUND", "工作流不存在")
		return nil
	}
	enabled := !w.Enabled
	if c.Body().Has("enabled") {
		enabled = c.Body().Bool("enabled")
	}
	w.Enabled = enabled
	if enabled {
		if msg := validateWorkflowTrigger(w.Trigger, w.Cron, w.IntervalSec); msg != "" {
			c.Fail(400, "WORKFLOW_TRIGGER_INVALID", msg)
			return nil
		}
	}
	if err := h.store.Save(w); err != nil {
		c.Fail(500, "WORKFLOW_SAVE_FAILED", err.Error())
		return nil
	}
	if h.scheduler != nil {
		h.scheduler.RefreshOne(w.ID)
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
	// 聊天录入节点：本轮的新需求只走这一趟 ctx，不写回 workflow_defs（流程定义不能被一次运行改掉）。
	if err := h.scheduler.RunNow(c.Param("id"), c.Body().Str("inputText")); err != nil {
		if errors.Is(err, workflow.ErrWorkflowNotFound) {
			c.Fail(404, "WORKFLOW_NOT_FOUND", "工作流不存在")
			return nil
		}
		// 上一轮还在真跑（inflight 现在一直占到 OnComplete），不能回 200「已触发」：
		// 用户会以为又跑了一轮，实际这一轮被并发策略跳过了。
		if errors.Is(err, workflow.ErrWorkflowInFlight) {
			c.Fail(409, "WORKFLOW_IN_FLIGHT", err.Error())
			return nil
		}
		c.Fail(500, "WORKFLOW_RUN_FAILED", err.Error())
		return nil
	}
	c.OkEmpty()
	return nil
}

// runs 近期执行记录。
func (h *WorkflowHandler) runs(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", h.notReadyMsg())
		return nil
	}
	rs, err := h.store.ListRuns(c.Param("id"), 50)
	if err != nil {
		c.Fail(500, "WORKFLOW_RUNS_FAILED", err.Error())
		return nil
	}
	arr := jsonx.NewArray()
	names := h.workerNameMap()
	for _, r := range rs {
		arr.Add(jsonx.NewObject().
			Put("id", r.ID).Put("triggerAt", r.TriggerAt).Put("triggerReason", r.TriggerReason).
			Put("status", r.Status).
			// 执行台账三列：phase 让状态条能直接读「这条工作流有没有在飞」，
			// loopRunId 让终止按钮精确 cancel 这一轮而不是扫员工全部 run，finishedAt 见真实耗时。
			Put("phase", r.Phase).Put("loopRunId", r.LoopRunID).Put("finishedAt", r.FinishedAt).
			// 摘要是落库文本，旧记录里存的是员工 ID；展示时按名册换成名称（员工已删则保留 ID）。
			Put("summary", substituteWorkerNames(r.Summary, names)).Put("durationMs", r.DurationMs))
	}
	c.Ok(jsonx.NewObject().Put("runs", arr))
	return nil
}

// deleteRun 删单条运行记录。归属由 Store.DeleteRun 的 (id, workflow_id) 联合条件保证，
// 删不到回 404 而不是静默成功：用户点「删除」后列表没变，必须知道是「已经没了」还是「没删动」。
func (h *WorkflowHandler) deleteRun(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", h.notReadyMsg())
		return nil
	}
	rid := strings.TrimSpace(c.Param("rid"))
	if rid == "" {
		c.Fail(400, "WORKFLOW_RUN_ID_REQUIRED", "缺少运行记录 id")
		return nil
	}
	ok, err := h.store.DeleteRun(c.Param("id"), rid)
	if err != nil {
		c.Fail(500, "WORKFLOW_RUN_DELETE_FAILED", err.Error())
		return nil
	}
	if !ok {
		c.Fail(404, "WORKFLOW_RUN_NOT_FOUND", "运行记录不存在，或不属于这条工作流")
		return nil
	}
	c.OkEmpty()
	return nil
}

// clearRuns 清空这条工作流的全部运行记录，回包带实际删掉的行数（前端 toast 说得出删了几条）。
func (h *WorkflowHandler) clearRuns(c *services.Ctx) error {
	if !h.ready() {
		c.Fail(503, "WORKFLOW_NOT_READY", h.notReadyMsg())
		return nil
	}
	n, err := h.store.ClearRuns(c.Param("id"))
	if err != nil {
		c.Fail(500, "WORKFLOW_RUNS_CLEAR_FAILED", err.Error())
		return nil
	}
	c.Ok(jsonx.NewObject().Put("deleted", n))
	return nil
}

// applicationsDefaultLimit / applicationsMaxLimit 审核队列一页的条数：缺省 50，封顶 200。
//
// 封顶是护栏不是审美：ap_application 跨轮累积，一次「limit=999999」会把整库连职位摘要一起吐出去。
const (
	applicationsDefaultLimit = 50
	applicationsMaxLimit     = 200
)

// reviewOpenStatuses 审核队列缺省要看的那三类——还能被「通过/跳过」操作的记录。
// 其余（applied / rejected / stale）是终态，只有显式带 status=all 或点名时才出现。
var reviewOpenStatuses = []string{applypilot.AppPending, applypilot.AppNeedsHuman, applypilot.AppApproved}

// parseStatusFilter 把 status 查询参数翻成仓储要的状态列表。
//
// 空串 = 缺省三类（这就是「审核队列」而不是「全部记录」）；"all" = 不限状态；
// 其余按逗号分隔逐个取（去空白、丢空项）。过滤真值交给仓储做，客户端名单不参与 SQL 拼接。
func parseStatusFilter(q string) []string {
	q = strings.TrimSpace(q)
	if q == "" {
		return append([]string(nil), reviewOpenStatuses...)
	}
	if strings.EqualFold(q, "all") {
		return nil
	}
	out := make([]string, 0, 4)
	for _, p := range strings.Split(q, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return append([]string(nil), reviewOpenStatuses...)
	}
	return out
}

// applications 投递记录 + 职位摘要（人工审核队列与已投递读数），按状态过滤 + 分页。
//
// 参数（前端 16g-workflow-reviews.js 只认这几个名字，改动要同步过去）：
//   - status：缺省 = 可操作的三类；all = 不限；也可逗号点名（pending,applied…）。
//   - limit：缺省 50、封顶 200；offset：缺省 0（负数按 0）。
//   - 回包里的 total 是**命中过滤的全量条数**，前端按它算页码，不是本页条数。
//   - readPartial 非空 = 这一页是部分读数（有坏行被跳过，或总数那条查询坏了）。
//     这时 applications 仍可操作、但 total 不可信，前端不许按它算页码，也不许写「共 N 条」。
//
// 排序口径住在仓储（ListApplicationPage：created_at 倒序、同毫秒按 id 倒序），不在这里再排一遍：
// 一处一份是最新的、另一处一份是旧翻页，两边迟早分叉。
func (h *WorkflowHandler) applications(c *services.Ctx) error {
	if h.ap == nil {
		c.Fail(503, "WORKFLOW_NOT_READY", "投递引擎未装配")
		return nil
	}
	statuses := parseStatusFilter(c.Q("status"))
	limit := c.QInt("limit", applicationsDefaultLimit)
	if limit < 1 {
		limit = applicationsDefaultLimit
	}
	if limit > applicationsMaxLimit {
		limit = applicationsMaxLimit
	}
	offset := maxInt(c.QInt("offset", 0), 0)
	list, total, err := h.ap.ApplicationsPage(statuses, limit, offset)
	// 「一条也没读到」和「读到几条但这一页不可信」是两件事，得分开归因：
	//   - 零行 + 有错 = 队列没读出来，回空表会被读成「这一轮什么都没投」，只能 500；
	//   - 有行 + 有错 = 部分读数（坏行被跳过或总数没读出来），已读到的待办正是人要操作的东西，
	//     整页判死等于「读出来也不给看」，所以回 200 并把病因放进 readPartial 让页面点名。
	partial := ""
	if err != nil {
		if len(list) == 0 {
			c.Fail(500, "APPLICATIONS_LOAD_FAILED", "投递记录读不出来："+err.Error())
			return nil
		}
		partial = err.Error()
	}
	arr := jsonx.NewArray()
	for _, a := range list {
		o := jsonx.NewObject().
			Put("id", a.ID).Put("candidateId", a.CandidateID).Put("jobId", a.JobID).
			Put("status", a.Status).Put("channel", a.Channel).Put("notes", queueNotes(a)).
			Put("resumeVersion", a.ResumeVersion).
			Put("appliedAt", a.AppliedAt).Put("createdAt", a.CreatedAt).
			Put("score", a.Score.Final)
		j, jobFound, jobErr := h.ap.Job(a.JobID)
		if jobErr != nil {
			// 「读不出来」与「库里没有」分两说：前者重试可能好，后者要人去补抓。
			// 并成一句「职位库里没有这条记录」就是把库故障伪装成数据缺失（口径②）。
			o.Put("jobMissing", "职位快照读不出来（"+jobErr.Error()+"），这一行的公司/标题暂时取不到——不是库里没有它，重试或刷新可能恢复")
		} else if jobFound {
			o.Put("job", jsonx.NewObject().
				Put("id", j.ID).Put("source", j.Source).Put("company", j.Company).
				Put("title", j.Title).Put("location", j.Location).
				Put("url", j.URL).Put("applyUrl", j.ApplyURL).
				Put("remote", j.Remote).Put("salaryMin", j.SalaryMin).Put("salaryMax", j.SalaryMax))
		} else {
			// 职位快照查不到：这一行只有投递记录，标题/公司/地点全无从显示。
			// 不回病因的话前端只能挂一句「（职位标题缺失）」，用户会把账算在画布没抓到位上。
			o.Put("jobMissing", "职位库里没有 "+a.JobID+" 这条职位记录（投递记录带的是当时的 jobId，职位表已被清掉或从未落库）")
		}
		arr.Add(o)
	}
	c.Ok(jsonx.NewObject().
		Put("applications", arr).Put("total", total).
		Put("limit", limit).Put("offset", offset).
		Put("readPartial", partial))
	return nil
}

// approveApp 人工确认投递：真正执行一次投递，失败留在 needs_human 并如实回错。
func (h *WorkflowHandler) approveApp(c *services.Ctx) error {
	if h.ap == nil {
		c.Fail(503, "WORKFLOW_NOT_READY", "投递引擎未装配")
		return nil
	}
	app, err := h.ap.Approve(c.R.Context(), c.Param("appId"))
	if err != nil {
		h.failApp(c, err)
		return nil
	}
	c.Ok(h.appJSON(app))
	return nil
}

// skipApp 人工跳过：不投递，转 rejected。
func (h *WorkflowHandler) skipApp(c *services.Ctx) error {
	if h.ap == nil {
		c.Fail(503, "WORKFLOW_NOT_READY", "投递引擎未装配")
		return nil
	}
	app, err := h.ap.Skip(c.Param("appId"))
	if err != nil {
		h.failApp(c, err)
		return nil
	}
	c.Ok(h.appJSON(app))
	return nil
}

// failApp 投递动作的错误映射：不存在 404 / 状态不允许 409 / 浏览器未装配 409（要用户先配环境）/
// 站点要求人工 409（Workday 那类多步向导，配好浏览器也投不动，别再让前端重试）。
func (h *WorkflowHandler) failApp(c *services.Ctx, err error) {
	switch {
	case errors.Is(err, applypilot.ErrAppNotFound):
		c.Fail(404, "APPLICATION_NOT_FOUND", err.Error())
	case errors.Is(err, applypilot.ErrAppState):
		c.Fail(409, "APPLICATION_STATE", err.Error())
	case errors.Is(err, applypilot.ErrBrowserUnavailable):
		c.Fail(409, "APPLYPILOT_BROWSER_UNAVAILABLE", err.Error())
	case errors.Is(err, applypilot.ErrManualApplyRequired):
		c.Fail(409, "APPLYPILOT_MANUAL_REQUIRED", err.Error())
	default:
		c.Fail(500, "APPLICATION_ACTION_FAILED", err.Error())
	}
}

// appJSON 单条投递记录的回包形状（审核动作的返回值）。
//
// notes 单独一行是刻意的：这一行要和列表页那一行各自被台账点名（两处出回包的地方漏改一处，
// 页面上就只有一半的记录带着病因），锚点必须能逐 site 命中。
func (h *WorkflowHandler) appJSON(a applypilot.Application) jsonx.Object {
	return jsonx.NewObject().
		Put("id", a.ID).Put("candidateId", a.CandidateID).Put("jobId", a.JobID).
		Put("status", a.Status).Put("channel", a.Channel).
		Put("notes", queueNotes(a)).
		Put("appliedAt", a.AppliedAt).Put("createdAt", a.CreatedAt).
		Put("score", a.Score.Final)
}

// queueNotes 审核队列里这条记录的备注 = 库里的备注 + 只在读侧存在的「列病因」（如评分快照读不出来）。
//
// 病因故意不落库（Application.ColumnErrs 是 `json:"-"`）：这一列下次读还是坏的，落库就会每轮重复追加同一条。
// 但只在出回包这一刻并进备注，人就会看见「这条显示 0 分是因为我们没读出来」，而不是当成「匹配得最差」。
func queueNotes(a applypilot.Application) string {
	if len(a.ColumnErrs) == 0 {
		return a.Notes
	}
	joined := strings.Join(a.ColumnErrs, "；")
	if strings.TrimSpace(a.Notes) == "" {
		return joined
	}
	return a.Notes + "（" + joined + "）"
}

// validateWorkflowTrigger 保存/启用前校验触发策略：cron 必须是合法 5 段表达式；
// auto 必须有 cron 或正间隔。不校验的话，「已启用」的工作流会永远等不到 next_run_at，
// 界面上看起来就是调度器坏了——一条永远不被触发的启用记录比一句 400 更贵。
func validateWorkflowTrigger(trigger, cron string, intervalSec int) string {
	// trigger 无白名单时，写入任何非法值都会被 scheduler 的 `!= auto` 分支静默跳过：
	// 界面显示「已启用」却永不触发，连一句病因都没有。空串按 manual 兼容老库行。
	switch trigger {
	case "", workflow.TriggerManual, workflow.TriggerAuto:
	default:
		return "触发方式只能是 manual 或 auto（实得 " + strings.TrimSpace(trigger) +
			"）：其它取值会被调度器静默跳过，界面显示已启用却永不触发"
	}
	expr := strings.TrimSpace(cron)
	if expr != "" {
		if _, err := schedule.ParseCron(expr); err != nil {
			return "cron 表达式不合法：" + err.Error()
		}
	}
	if trigger == workflow.TriggerAuto && expr == "" && intervalSec <= 0 {
		return "自动触发需要填 cron 表达式，或设置一个大于 0 的间隔（秒）"
	}
	return ""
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
			Seq:  obj.IntOr("seq", 0), // workloop 回放画布：同一源节点多出边的求值顺序
		})
	}
	return g
}

// wfJSON 把工作流序列化为前端需要的形状（含下次触发与上次运行摘要）。
// wfJSON 的 names 是可选的请求级名册：列表一次请求复用同一份，单条读取时内部现取。
func (h *WorkflowHandler) wfJSON(w *workflow.Workflow, names ...map[string]string) jsonx.Object {
	nodes := jsonx.NewArray()
	for _, n := range w.Graph.Nodes {
		nodes.Add(jsonx.NewObject().
			Put("id", n.ID).Put("type", n.Type).Put("name", n.Name).
			Put("x", n.X).Put("y", n.Y).Put("config", jsonx.Object(n.Config)))
	}
	edges := jsonx.NewArray()
	for _, e := range w.Graph.Edges {
		edges.Add(jsonx.NewObject().Put("id", e.ID).Put("from", e.From).Put("to", e.To).Put("seq", e.Seq))
	}
	// nextRunCause 是**读时派生**的病因（不入库）：cron / 间隔是用户随时会改的两格，
	// 落库的那句话必然滞后。为空 = 触发策略正常；非空 = 这一条自动触发退化了，界面必须原样画出，
	// 否则「写法合法却永不命中的 cron」在界面上和「还没到点」长得一模一样（口径②：降级要点名）。
	_, cause := workflow.NextTriggerWithCause(w, time.Now())
	return jsonx.NewObject().
		Put("id", w.ID).Put("name", w.Name).Put("enabled", w.Enabled).
		Put("trigger", w.Trigger).Put("cron", w.Cron).Put("intervalSec", w.IntervalSec).
		Put("workerId", w.WorkerID).Put("folderId", w.FolderID).
		Put("nodes", nodes).Put("edges", edges).
		Put("graphUnreadable", w.GraphUnreadable).Put("graphErr", w.GraphErr).
		Put("lastRunAt", w.LastRunAt).Put("lastStatus", w.LastStatus).
		Put("lastSummary", substituteWorkerNames(w.LastSummary, h.requestNameMap(names))).
		Put("nextRunAt", w.NextRunAt).
		Put("nextRunCause", cause).
		Put("executionDrift", h.executionDriftOf(w)).
		Put("executionBoundary", workflowExecutionBoundaryOf(w)).
		// 聊天录入节点：运行弹窗据此预填默认内容；hasInputNode 决定要不要弹录入窗
		// （老一代纯回放工作流没有这枚节点，点「立即运行」仍按原任务直接重放）。
		Put("hasInputNode", workflow.HasInputNode(w)).
		Put("inputDefault", workflow.InputDefaultFromWorkflow(w)).
		// 哪一代形状：pipeline＝真实调用轨迹的线性流水线；legacy＝旧 workloop 配置图
		// （整体替换后只可查看、不再按图回放）；generic＝手建画布。界面据此标「旧格式」。
		Put("format", workflow.WorkflowFormat(w)).
		Put("legacyReplay", workflow.WorkflowFormat(w) == workflow.FormatLegacy).
		// 一次提炼会落「录制式 / 智能式」两条；老行没有这一格一律按录制式读。
		Put("flowKind", workflow.FlowKindOf(w.Graph))
}

// workflowExecutionBoundaryOf 只在带执行包的工作流上给出那句固定边界说明（编辑器现画）。
func workflowExecutionBoundaryOf(w *workflow.Workflow) string {
	if w == nil {
		return ""
	}
	p, ok := workflow.PlaybookFromWorkflow(w)
	if !ok || p.Source.Execution.SnapshotTakenAt == 0 {
		return ""
	}
	note := p.Source.Execution.Boundary
	if note == "" {
		note = workflow.ExecutionBoundary
	}
	return note
}
