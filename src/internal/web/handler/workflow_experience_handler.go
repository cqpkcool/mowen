// 「从任务 / 会话提取成功执行经验 → 生成工作流 → 手动应用到当前会话」的 HTTP 层。
//
// 三条出口：
//
//	POST /api/ai/workflows/experience/preview  聚合成功轨迹并归纳（不落库，给弹窗预览/编辑）
//	POST /api/ai/workflows/experience         落一条普通 workflow_defs 行（列表立刻可见）
//	POST /api/ai/workflows/experience/apply   把经验写/撤出当前会话的模型上下文
//
// 刻意只写数据、不改执行链：应用时往 messages 里落一条 role=system 的指引行。
// buildmessage.Normalize 会保留 system（只有 notice/error 被过滤），因此下一个任务的请求
// 自然带上它，无需改动 chat / agent / buildmessage 任何一行代码。撤销走 FoldOutOfContext
// 软移出，原文留在库里、气泡仍可见。
package handler

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// 会话级提炼最多看多少条成功任务 / 多少条轨迹行。经验是可复用的方法论，
// 不是轨迹归档：把整段历史塞给模型只会让它复述日志。
const (
	experienceMaxTasks     = 8
	experienceMaxTraceRows = 120
	experienceSourceTag    = "workflow-experience"
)

// WorkflowExperienceHandler 直接复用 WorkerHandler 已装配好的 DAO，不新增 factory setter：
// Register 是唯一装配点，少一处接线就少一处「nil 装配下静默 404」。
type WorkflowExperienceHandler struct {
	store    *workflow.Store
	tasks    daosvc.ITaskDao
	conv     daosvc.IConversationDao
	sessions daosvc.IWorkerSessionDao
	loopRuns loopdao.LoopRunDao
	// nodeRuns 读一次成功执行里每个节点**真实发生了什么**（request_json / response_json）。
	// 生成线性流水线靠的是它，不是员工当前那张 agentloop 画布。
	nodeRuns loopdao.LoopNodeRunDao
	modelCfg func() cfg.ModelConfig
	// workerModelOf 读会话员工那份生效模型配置。提炼 agentloop 优先用它，连不上再回退
	// 到 modelCfg（全局默认）；收成函数是为了单测能塞两份可控配置。
	workerModelOf func(string) cfg.ModelConfig
	// modelFingerprintOf 生成时记下「当时那位员工用的哪款模型」，只含 provider/model。
	// 回放时若换了模型，界面据此点名漂移，不让它静默发生。
	modelFingerprintOf func(workerID string) string
	// graphOf 读某员工当前那张 agentloop 画布的完整快照。生成工作流时整份固化，
	// 让「立即运行」能按原节点回放；单独收成函数是为了单测能塞一张固定画布。
	graphOf func(workerID string) (*loopdao.GraphSnapshot, error)
	// initCause 装配期工作流建表/迁移失败的原句。store 为 nil 时优先报它，
	// 否则「经验提炼模块未装配」会把真正的病因（多半在日志里）藏得严严实实。
	initCause string
	// verifyRun 落库前那一次同步试跑（不写台账、等真终态）。
	// ⚠ 必须存闭包、不能构造时快照：WorkerHandler.Register 早于 factory 的 SetWorkflow，
	// 构造这一刻 h.wfScheduler 恒为 nil（与 expNodeRunsOf 同一处装配顺序坑）。
	verifyRun func(*workflow.Workflow, string) (string, string)
}

func NewWorkflowExperienceHandler(h *WorkerHandler) *WorkflowExperienceHandler {
	return &WorkflowExperienceHandler{
		store:              h.wfStore,
		tasks:              h.tasks,
		conv:               h.conversations,
		sessions:           h.sessions,
		loopRuns:           h.loopRuns,
		nodeRuns:           expNodeRunsOf(h),
		modelCfg:           h.defaultModel,
		workerModelOf:      h.experienceWorkerModel,
		modelFingerprintOf: h.workerModelFingerprint,
		initCause:          h.wfInitCause,
		verifyRun: func(w *workflow.Workflow, input string) (string, string) {
			if h == nil || h.wfScheduler == nil {
				return workflow.RunFailed, "工作流调度器未装配，这条流水线一次都没跑"
			}
			return h.wfScheduler.VerifyWorkflow(w, input)
		},
		graphOf: func(workerID string) (*loopdao.GraphSnapshot, error) {
			if h.loopEngine == nil {
				return nil, fmt.Errorf("agentloop 引擎未装配，读不到 workloop 画布")
			}
			return h.loopEngine.GraphSnapshotOf(workerID)
		},
	}
}

// expNodeRunsOf 从 WorkerHandler 上那条**独立注入**的 DAO 取节点运行记录。
//
// ⚠ 不能改成从 loopEngine 取：WorkerHandler.Register 里构造本 handler 时，
// factory 还没调 SetLoopEngine（那一行排在 Register 之后），彼时 h.loopEngine 恒为 nil，
// 于是生成侧一律报「节点运行 DAO 未装配」，预览有草稿、创建回 400。
// 引擎那条只留作没单独注入时的兜底（旧裁剪构建 / 单测）。
func expNodeRunsOf(h *WorkerHandler) loopdao.LoopNodeRunDao {
	if h == nil {
		return nil
	}
	if h.loopNodeRuns != nil {
		return h.loopNodeRuns
	}
	if h.loopEngine == nil {
		return nil
	}
	return h.loopEngine.NodeRuns()
}

// register 无条件注册：RouteTableSync 用 nil 依赖重建路由，注册本身不能因未装配而跳过。
// 字面段 experience* 必须排在 workflow 的 /:id 之前，故由 WorkerHandler.Register 先调本方法。
func (x *WorkflowExperienceHandler) register(r *services.Router) {
	r.Post("/api/ai/workflows/experience/preview", x.preview)
	r.Post("/api/ai/workflows/experience", x.create)
	r.Post("/api/ai/workflows/experience/apply", x.apply)
	// 只读：切换画布后弹窗据此刷新「这一轮提炼实际用哪张画布」，不重跑轨迹预览。
	r.Post("/api/ai/workflows/experience/canvas", x.canvasProfile)
}

func (x *WorkflowExperienceHandler) ready() bool {
	return x != nil && x.store != nil && x.tasks != nil && x.conv != nil && x.sessions != nil
}

// notReadyCause 503 的病因说明：优先讲装配期失败的原句，其次点名到底缺哪个依赖。
// 一句「模块未装配」既不说库迁移坏了，也不说是哪个 DAO 没接上，排查只能靠翻日志。
func (x *WorkflowExperienceHandler) notReadyCause() string {
	if x == nil {
		return "经验提炼模块未装配"
	}
	if strings.TrimSpace(x.initCause) != "" {
		return "工作流模块启动失败，经验提炼随之不可用：" + x.initCause + "（修好数据后重启服务；详见日志）"
	}
	var missing []string
	if x.store == nil {
		missing = append(missing, "工作流存储")
	}
	if x.tasks == nil {
		missing = append(missing, "任务台账")
	}
	if x.conv == nil {
		missing = append(missing, "对话记录")
	}
	if x.sessions == nil {
		missing = append(missing, "会话台账")
	}
	if len(missing) == 0 {
		return "经验提炼模块未装配"
	}
	return "经验提炼模块未装配：缺 " + strings.Join(missing, "、")
}

// experienceEvidence 聚合出来给模型 / 规则兜底看的一份轨迹摘要。
//
// 2026-11-07 起它同时是「线性流水线」的原料：Text 只供 LLM 归纳文字经验，
// NodeRunRows / RoundRows / ToolEvents 才是真正用来固化的运行期数据，两者不许混用。
type experienceEvidence struct {
	TaskText    string
	Tools       []string
	Rounds      int
	FinalAnswer string
	Source      workflow.ExperienceSource
	Text        string

	TaskIDs      []string
	SourceRunID  string
	NodeRunRows  []*loopdao.LoopNodeRun
	NodeRunCause string
	RoundRows    []*daosvc.RoundTrace
	ToolEvents   []workflow.PipelineToolEvent
}

// preview 只算不写：返回可编辑的 playbook 草稿 + 「模型是否退化为规则」的病因。
func (x *WorkflowExperienceHandler) preview(c *services.Ctx) error {
	if !x.ready() {
		c.Fail(503, "EXPERIENCE_NOT_READY", x.notReadyCause())
		return nil
	}
	body := c.Body()
	ev, err := x.collect(body.Str("workerId"), body.Str("sessionId"), body.Str("taskId"))
	if err != nil {
		c.Fail(400, "EXPERIENCE_NO_EVIDENCE", err.Error())
		return nil
	}
	p, cause := x.summarize(ev)
	// 预览也要按真实轨迹试算一次：告诉用户「会固化几步、其中几次调模型、几次直调工具、
	// 省掉了多少轮决策」。这些数不是 LLM 归纳出来的文字，是逐步记录整理出来的。
	bp, pipeCause := x.pipelineOf(ev)
	steps, modelCalls, toolCalls, dropped := 0, 0, 0, 0
	if bp != nil {
		steps = len(bp.Steps)
		modelCalls = bp.Cleanup.ModelCalls
		toolCalls = bp.Cleanup.ToolCalls
		dropped = bp.Cleanup.Dropped
	}
	o := jsonx.NewObject().
		Put("playbook", p).
		Put("generatedBy", p.GeneratedBy).
		Put("fallbackCause", cause).
		Put("taskCount", ev.Source.TaskCount).
		Put("roundCount", ev.Source.RoundCount).
		Put("tools", ev.Tools).
		Put("pipelineSteps", steps).
		Put("pipelineModelCalls", modelCalls).
		Put("pipelineToolCalls", toolCalls).
		Put("pipelineDropped", dropped).
		Put("pipelineCause", pipeCause).
		Put("replayAvailable", bp != nil).
		// 下面三格是老字段名，界面那一版仍照它读数；语义已换成「整理出来的步数」。
		Put("canvasNodeCount", steps).
		Put("canvasEdgeCount", maxInt(0, steps-1)).
		Put("canvasCause", pipeCause).
		// 本轮提炼实际依据的 agentloop 画布（可切换）：弹窗据此显示类型 / 节点 / 模型 / 轮数。
		Put("loopCanvas", x.canvasProfileOf(body.Str("workerId")).ToJSON())
	// 预览把 jsonflow 的确定性格数先算出来（思考轮数 / 参数来源 / 预计两条流程），
	// 真正的 AI 整理留到生成那一步，预览不额外调模型、不拖慢弹窗。
	c.Ok(flowPairPreview(o, ev, bp))
	return nil
}

// parsePipelineToolEvents 从 trace_output 行的 _tv 信封里取出每一枚工具调用的真实参数与返回。
// 信封形状只有一处出处（trace_recorder.go 的 outContent）：{"_tv":1,"items":[{kind:"tool",...}]}。
func parsePipelineToolEvents(content string) []workflow.PipelineToolEvent {
	env := jsonx.ParseObject(content)
	items := env.Arr("items")
	out := make([]workflow.PipelineToolEvent, 0, len(items))
	for _, raw := range items {
		d := jsonx.ToObject(raw)
		if d.Str("kind") != "tool" {
			continue
		}
		ok := true
		if d.Has("ok") {
			ok = d.Bool("ok")
		}
		out = append(out, workflow.PipelineToolEvent{
			Name: strings.TrimSpace(d.Str("name")), Args: d.Str("args"),
			Output: d.Str("output"), OK: ok,
		})
	}
	return out
}

// pipelineOf 把聚合到的运行期读数交给整理器，产出线性流水线。
// 没有节点级逐步数据时必须报错：那正是旧的「固化画布配置」会悄悄回落到的东西。
func (x *WorkflowExperienceHandler) pipelineOf(ev *experienceEvidence) (*workflow.PipelineBlueprint, string) {
	if ev == nil {
		return nil, "没有取到这次执行的证据"
	}
	if ev.NodeRunCause != "" {
		return nil, ev.NodeRunCause
	}
	if len(ev.NodeRunRows) == 0 {
		return nil, "这次执行没留下节点级逐步数据（agentloop_node_runs 里没有实发请求与模型返回），" +
			"整理不出「提交了什么 / 返回了什么 / 调了什么工具」的流水线"
	}
	// 与 jsonflow 共用一份运行期读数（trajectoryOf），避免两条链各拼 rounds 造成顺序分叉。
	bp, err := workflow.BuildPipeline(trajectoryOf(ev))
	if err != nil {
		return nil, err.Error()
	}
	return bp, ""
}

// canvasSnapshot 读原任务那位员工的 workloop 画布。取不到不阻断提炼（SOP 文字经验仍有用），
// 但病因必须原样上屏，不能把「没有固化画布」包装成「可回放」。
func (x *WorkflowExperienceHandler) canvasSnapshot(workerID string) (*loopdao.GraphSnapshot, string) {
	if x.graphOf == nil {
		return nil, "画布快照读取器未装配"
	}
	s, err := x.graphOf(strings.TrimSpace(workerID))
	if err != nil {
		return nil, err.Error()
	}
	if s == nil || len(s.Nodes) == 0 {
		return nil, "这位员工还没有 agentloop 画布节点"
	}
	return s, ""
}

// create 把预览（可编辑）落成一条普通工作流。名称/员工缺省时从 playbook 里取，
// 保证「从别处 POST 过来也能建出一条能跑的行」。
func (x *WorkflowExperienceHandler) create(c *services.Ctx) error {
	if !x.ready() {
		c.Fail(503, "EXPERIENCE_NOT_READY", x.notReadyCause())
		return nil
	}
	body := c.Body()
	p, err := workflow.ParsePlaybook(body.Obj("playbook"))
	if err != nil {
		c.Fail(400, "EXPERIENCE_PLAYBOOK_INVALID", "经验内容不合法："+err.Error())
		return nil
	}
	workerID := body.Str("workerId")
	if workerID == "" {
		workerID = p.Source.WorkerID
	}
	// 固化的是「上一次真实跑过的那条调用序列」，不是这位员工**当前**那张 agentloop 画布。
	// 提炼窗允许把这行指派给别人执行，轨迹仍从原任务那位员工那次成功执行里取。
	sourceWorker := strings.TrimSpace(p.Source.WorkerID)
	if sourceWorker == "" {
		sourceWorker = workerID
	}
	sessionID := strings.TrimSpace(p.Source.SessionID)
	if sessionID == "" {
		sessionID = body.Str("sessionId")
	}
	taskID := strings.TrimSpace(p.Source.TaskID)
	if taskID == "" {
		taskID = body.Str("taskId")
	}
	ev, evErr := x.collect(sourceWorker, sessionID, taskID)
	if evErr != nil {
		c.Fail(400, "EXPERIENCE_NO_TRAJECTORY", "生成流水线要先读到那次成功执行的真实轨迹："+evErr.Error())
		return nil
	}
	bp, pipeCause := x.pipelineOf(ev)
	if bp == nil {
		// 整体替换：**绝不**回落到旧的「固化画布配置」或 SOP 文字图。没有逐步数据就如实报错，
		// 否则生成出来又是一张让模型重新思考的 workloop，正是这次要去掉的东西。
		c.Fail(400, "EXPERIENCE_NO_TRAJECTORY", pipeCause)
		return nil
	}
	// 2026-11-08 用户裁定：提炼过程本身也是一轮 agentloop。让模型拿着四枚 experience_*
	// 工具自己读轨迹、审阅规则初稿、按病因裁剪，最后交出一份它认为能跑通的 steps。
	// 模型这条路走不通**不阻断**：退回规则初稿，由 verifyAndHeal 的确定性自愈继续兜底，
	// 代码侧最后还要独立试跑把关（不信任模型自述）。
	// ⚠ 2026-11-09 单标签修复：这一轮里的 verify 工具是零副作用的静态自检，
	// 真试跑**只在下面 verifyAndHeal 一处**。两条链若各跑一遍完整浏览器动作，
	// 一次生成最多真跑 5 次，窗口就会攒出「一个空白 + 三个半截业务页」。
	// 2026-11-09 用户裁定：提炼读取可切换的 agentloop 画布。画布按「弹窗打开时那位员工」
	// 读（前端传 canvasWorkerId），没传才退回执行员工；它只决定提炼循环的模型 / 取向 / 轮数，
	// 产物仍是按真实轨迹整理出来的线性流水线，绝不把这张画布固化成产物图。
	canvasWorker := strings.TrimSpace(body.Str("canvasWorkerId"))
	if canvasWorker == "" {
		canvasWorker = workerID
	}
	canvas := x.canvasProfileOf(canvasWorker)
	refined := x.refinePipelineWithLoop(refineInput{
		WorkerID: sourceWorker, SessionID: sessionID, TaskID: taskID,
		TaskText: ev.TaskText, Draft: bp.Steps, Canvas: canvas,
	})
	if refined != nil && len(refined.Steps) > 0 {
		// 模型常省略/截断 request 原文以省 token；执行时要按原文重放，必须用规则初稿补全。
		bp.Steps = hydrateRefinedSteps(refined.Steps, bp.Steps)
		bp.Cleanup.ToolCalls = countPipelineTools(bp.Steps)
		bp.Cleanup.ModelCalls = countPipelineModels(bp.Steps)
	}
	// 补齐执行包的环境侧：模型指纹 / 流水线规模 / 拍摄时刻 / 固定边界说明。
	// 前端回传的 playbook 已经带着 Source.Execution 的输入侧，这里只允许补，不覆盖已有值。
	b := &p.Source.Execution
	if b.Boundary == "" {
		b.Boundary = workflow.ExecutionBoundary
	}
	if b.SnapshotTakenAt == 0 {
		b.SnapshotTakenAt = time.Now().UnixMilli()
	}
	if x.modelFingerprintOf != nil {
		b.ModelFingerprint = x.modelFingerprintOf(sourceWorker)
	}
	b.GraphNodeCount, b.GraphEdgeCount = len(bp.Steps), len(bp.Steps)-1
	g, gerr := workflow.PipelineGraph(bp, p)
	if gerr != nil {
		c.Fail(400, "EXPERIENCE_PLAYBOOK_INVALID", gerr.Error())
		return nil
	}
	name := strings.TrimSpace(body.Str("name"))
	if name == "" {
		name = p.Title
	}
	w := &workflow.Workflow{
		Name: name, Enabled: true, Trigger: workflow.TriggerManual,
		WorkerID: workerID, FolderID: body.Str("folderId"), Graph: g,
		CreatedAt: time.Now().UnixMilli(),
	}
	// 落库前先真跑一次；跑不通把病因交给 LLM 调整流水线再跑，始终不通过就不落库。
	// 试跑不写运行记录（verifyAndHeal 走 VerifyWorkflow），所以跑通后没有冗余记录要清。
	verifiedBP, rep, verifyCause := x.verifyAndHeal(w, bp, p, ev)
	if verifyCause != "" {
		c.Fail(400, "EXPERIENCE_VERIFY_FAILED", verifyCause)
		return nil
	}
	// 造 jsonflow → 交 AI 整理 → 派生「录制式 + 智能式」两条流程。
	// ⚠ 必须用 verifyAndHeal 返回的那份骨架：它会就地归一/裁剪步骤，先造 jsonflow
	// 的话整理结论里的 seq 会与最终落库的步骤错位，参数标注和删除都会落错格子。
	pair := x.buildFlowPair(ev, verifiedBP, sourceWorker)
	attachFlowMeta(&w.Graph, pair, workflow.FlowKindRecorded)
	if err := x.store.Save(w); err != nil {
		c.Fail(500, "EXPERIENCE_SAVE_FAILED", "工作流落库失败："+err.Error())
		return nil
	}
	// 第二条（智能式）单独落一行：独立 id / 名称，可单独运行、编辑、删除。
	// 刻意不二次试跑——它的参数本就在运行时按新提示词生成，生成期再跑一遍只会
	// 重复触发浏览器/终端副作用；两条共用主流程那次试跑通过的调用序列。
	smartWf, smartCause := x.saveSmartWorkflow(w, pair, name, workerID, body.Str("folderId"))
	adjustments := jsonx.NewArray()
	for _, s := range rep.Adjustments {
		adjustments.Add(s)
	}
	refineNotes := jsonx.NewArray()
	refinedOK, refineCause, refineModel := false, "", ""
	if refined != nil {
		refinedOK = len(refined.Steps) > 0
		refineCause, refineModel = refined.Cause, refined.ModelNote
		for _, n := range refined.Notes {
			refineNotes.Add(n)
		}
	}
	// 走 WorkflowHandler 那一份 wfJSON：列表/编辑器读到的字段形状只有一处出处。
	// 生成回包按**落库那份**重判（中间轨迹可能变了），界面照它报，不能照预览的记忆报。
	format := workflow.WorkflowFormat(w)
	c.Ok(flowPairResponse((&WorkflowHandler{}).wfJSON(w), pair, smartWf, smartCause).
		Put("verified", true).
		Put("verifyAttempts", rep.Attempts).
		Put("verifyAdjustments", adjustments).
		Put("verifySummary", rep.FinalSummary).
		Put("refined", refinedOK).
		Put("refineRounds", refinedRounds(refined)).
		Put("refineToolCalls", refinedToolCalls(refined)).
		Put("refineNotes", refineNotes).
		Put("refineCause", refineCause).
		Put("refineModelNote", refineModel).
		Put("format", format).
		Put("replayNodeCount", len(bp.Steps)).
		Put("replayAvailable", format == workflow.FormatPipeline).
		Put("pipelineSteps", len(bp.Steps)).
		Put("pipelineModelCalls", bp.Cleanup.ModelCalls).
		Put("pipelineToolCalls", bp.Cleanup.ToolCalls).
		Put("pipelineDropped", bp.Cleanup.Dropped).
		Put("canvasNodeCount", len(bp.Steps)).
		Put("canvasEdgeCount", len(bp.Steps)-1).
		Put("canvasCause", pipeCause).
		Put("loopCanvas", canvas.ToJSON()))
	return nil
}

// apply 应用到当前会话（remove=true 则撤销）。重复应用不会在上下文里堆出多条：
// 先把本功能写过的旧指引软移出，再落一条新的。
func (x *WorkflowExperienceHandler) apply(c *services.Ctx) error {
	if !x.ready() {
		c.Fail(503, "EXPERIENCE_NOT_READY", x.notReadyCause())
		return nil
	}
	body := c.Body()
	wfID := body.Str("workflowId")
	sessionID := body.Str("sessionId")
	remove := body.Bool("remove")
	if wfID == "" || sessionID == "" {
		c.Fail(400, "EXPERIENCE_APPLY_INVALID", "工作流 id 与会话 id 都要给")
		return nil
	}
	w, err := x.store.Get(wfID)
	if err != nil || w == nil {
		c.Fail(404, "EXPERIENCE_WORKFLOW_MISSING", "工作流不存在或读不出来")
		return nil
	}
	p, ok := workflow.PlaybookFromWorkflow(w)
	if !ok {
		c.Fail(400, "EXPERIENCE_NOT_A_PLAYBOOK", "这条工作流不是从执行经验生成的")
		return nil
	}
	sess, err := x.sessions.FindByID(sessionID)
	if err != nil || sess == nil {
		c.Fail(404, "EXPERIENCE_SESSION_MISSING", "会话不存在")
		return nil
	}

	// 只认「在上下文里、且以本功能标记开头」的 system 行：压缩摘要也是 system，
	// 一刀切移出去会把用户手动压缩留下的 [历史摘要] 弄丢。
	rows, err := x.conv.ListInContextRows(sessionID)
	if err != nil {
		c.Fail(500, "EXPERIENCE_APPLY_READ_FAILED", "读取会话上下文失败："+err.Error())
		return nil
	}
	old := make([]string, 0)
	for _, r := range rows {
		if r != nil && r.Role == clientmodel.RoleSystem && workflow.ExperienceMarkerMatch(r.Content) {
			old = append(old, r.ID)
		}
	}
	removed := 0
	if len(old) > 0 {
		removed, err = x.conv.FoldOutOfContext(sessionID, old)
		if err != nil {
			c.Fail(500, "EXPERIENCE_APPLY_FOLD_FAILED", "清理旧指引失败："+err.Error())
			return nil
		}
	}
	if remove {
		c.Ok(jsonx.NewObject().Put("applied", false).Put("removed", removed).
			Put("workflowId", wfID).Put("sessionId", sessionID))
		return nil
	}

	msg := &daosvc.MessageRow{
		SessionID:  sessionID,
		Role:       clientmodel.RoleSystem,
		Source:     experienceSourceTag,
		SourceName: "执行经验",
		Content:    workflow.RenderExperienceGuidance(p, wfID),
		InContext:  true,
	}
	if err := x.conv.AppendMessageTx(msg, sess.MessageCount+1); err != nil {
		c.Fail(500, "EXPERIENCE_APPLY_WRITE_FAILED", "写入会话指引失败："+err.Error())
		return nil
	}
	c.Ok(jsonx.NewObject().Put("applied", true).Put("removed", removed).
		Put("messageId", msg.ID).Put("workflowId", wfID).Put("sessionId", sessionID).
		Put("title", p.Title))
	return nil
}

// collect 按「一条任务」或「整个会话」把成功轨迹聚成一份摘要。
// 成功判据只认 tasks.status=done：failed / cancelled / stopped / pending 一律不进经验，
// 否则「失败的尝试」会被模型归纳成推荐步骤，正好与需求相反。
func (x *WorkflowExperienceHandler) collect(workerID, sessionID, taskID string) (*experienceEvidence, error) {
	if workerID == "" || sessionID == "" {
		return nil, fmt.Errorf("workerId 与 sessionId 都要给")
	}
	sess, err := x.sessions.FindByID(sessionID)
	if err != nil || sess == nil {
		return nil, fmt.Errorf("会话不存在或读不出来")
	}
	if sess.WorkerID != "" && sess.WorkerID != workerID {
		return nil, fmt.Errorf("会话不属于这位员工")
	}

	var done []*daosvc.TaskRow
	if taskID != "" {
		t, ferr := x.tasks.FindByID(taskID)
		if ferr != nil || t == nil || t.SessionID != sessionID {
			return nil, fmt.Errorf("这条任务不在所选会话里")
		}
		// 点名「这一条」时先单独判它自己：整条链里另有成功子任务也不该放行，
		// 否则用户点着一条 failed 任务提炼，拿到的却是同链另一条的经验（张冠李戴）。
		if t.Status != daosvc.TaskDone {
			return nil, fmt.Errorf("这条任务不是成功完成（%s），提炼只认跑通的那几次", t.Status)
		}
		root := x.tasks.RootTaskID(taskID)
		if root == "" {
			root = taskID
		}
		ids := x.tasks.ListChain(root)
		if len(ids) == 0 {
			ids = []string{taskID}
		}
		done = x.successfulTasks(ids)
		// 老库没回填 root_task_id 时 ListChain 可能是空的，至少把用户点的这一条放进去。
		if len(done) == 0 {
			done = []*daosvc.TaskRow{t}
		}
	} else {
		all := x.tasks.ListBySession(workerID, sessionID)
		// 会话级取最近几条成功任务：ListBySession 按 seq 升序，倒着取。
		for i := len(all) - 1; i >= 0 && len(done) < experienceMaxTasks; i-- {
			if all[i] != nil && all[i].Status == daosvc.TaskDone {
				done = append([]*daosvc.TaskRow{all[i]}, done...)
			}
		}
	}
	if len(done) == 0 {
		return nil, fmt.Errorf("这个范围里没有成功完成（done）的任务，提炼只认跑通的那几次")
	}

	ids := make([]string, 0, len(done))
	for _, t := range done {
		ids = append(ids, t.ID)
	}
	// 执行包的输入侧：来源任务 id、原任务附件的**名字**（正文不落工作流，见 ExecutionBoundary）。
	// 工具名在下面聚合完轨迹后补上；模型指纹与快照计数在 create 里补（那里才知道最终绑给谁）。
	execution := workflow.ExecutionBundle{
		SourceTaskIDs:   append([]string(nil), ids...),
		AttachmentNames: attachmentNamesOf(done),
		Boundary:        workflow.ExecutionBoundary,
	}
	ev := &experienceEvidence{
		TaskText: done[0].UserText,
		Source: workflow.ExperienceSource{
			WorkerID:     workerID,
			SessionID:    sessionID,
			SessionTitle: sess.Title,
			TaskID:       taskID,
			TaskText:     done[0].UserText,
			TaskCount:    len(done),
			ProvenAt:     time.Now().UnixMilli(),
			Execution:    execution,
		},
	}
	ev.TaskIDs = append([]string(nil), ids...)

	// 聊天记录：补任务原文（会话级第一条成功任务的 userText 可能为空）与最终答复。
	if chatRows, e := x.conv.ListChatLogByTasks(sessionID, ids); e == nil {
		for _, m := range chatRows {
			if m == nil {
				continue
			}
			switch m.Role {
			case clientmodel.RoleUser:
				if ev.TaskText == "" && strings.TrimSpace(m.Content) != "" {
					ev.TaskText = m.Content
				}
			case clientmodel.RoleAssistant:
				if strings.TrimSpace(m.Content) != "" {
					ev.FinalAnswer = m.Content
				}
			}
		}
	}
	ev.Source.TaskText = ev.TaskText

	// 逐轮轨迹：轮数 + 工具序列（按首次出现顺序去重）。
	var traceLines []string
	if traces, e := x.conv.ListRoundTracesByTasks(sessionID, "", ids, 200); e == nil {
		ev.RoundRows = traces
		ev.Rounds = len(traces)
		for _, t := range traces {
			if t == nil {
				continue
			}
			tools := parseToolNames(t.ToolsExecuted)
			ev.Tools = append(ev.Tools, tools...)
			out := workflow.TruncateRunes(strings.TrimSpace(t.ReturnedContent), 160)
			line := fmt.Sprintf("- 第 %d 轮：工具 [%s]", t.Round, strings.Join(tools, ", "))
			if out != "" {
				line += "；模型输出：" + strings.ReplaceAll(out, "\n", " ")
			}
			if t.LoopDetected {
				line += "；⚠ 本轮检出空转"
			}
			traceLines = append(traceLines, line)
		}
	}
	ev.Tools = dedupStrings(ev.Tools)
	ev.Source.RoundCount = ev.Rounds
	ev.Source.Execution.ToolNames = append([]string(nil), ev.Tools...)

	// 轨迹输出行：工具结果摘要（错误结果也照实带上，模型据此写「避坑点」）。
	var nodeLines []string
	if nodeRows, e := x.conv.ListTraceRowsByTasks(sessionID, ids); e == nil {
		for _, m := range nodeRows {
			if m == nil || m.Role != daosvc.RoleTraceOutput {
				continue
			}
			c := strings.TrimSpace(m.Content)
			if c == "" {
				continue
			}
			// _tv 信封里的 items 就是「这一枚工具调用的真实参数与返回」，
			// 流水线要靠它把「调了什么 → 拿到什么」配上；文字摘要只给归纳模型看。
			ev.ToolEvents = append(ev.ToolEvents, parsePipelineToolEvents(c)...)
			nodeLines = append(nodeLines, "- "+workflow.TruncateRunes(strings.ReplaceAll(c, "\n", " "), 220))
			if len(nodeLines) >= experienceMaxTraceRows {
				break
			}
		}
	}

	// 画布运行：status / last_output / error_msg 是「真的跑通没有」最硬的一格证据。
	var runLines []string
	if x.loopRuns != nil {
		for _, id := range ids {
			runs, e := x.loopRuns.ListByTaskID(id)
			if e != nil || len(runs) == 0 {
				continue
			}
			r := runs[0]
			// 一条流水线只固化**一次**成功执行：会话级收了多条 done 任务时，
			// 把几次执行的节点混成一条链会比不固化更糟。取第一条跑通的那次。
			if ev.SourceRunID == "" && ev.NodeRunCause == "" {
				if x.nodeRuns == nil {
					ev.NodeRunCause = "节点运行 DAO 未装配（读不到那次执行的逐步请求与返回）"
				} else if rows, ne := x.nodeRuns.ListByRun(r.ID); ne != nil {
					ev.NodeRunCause = "节点运行记录读不出来：" + ne.Error()
				} else {
					ev.SourceRunID = r.ID
					ev.NodeRunRows = rows
				}
			}
			line := fmt.Sprintf("- 任务 %s：status=%s，模型调用 %d 次", id, r.Status, r.TotalCalls)
			if r.ErrorMsg != "" {
				line += "；报错：" + workflow.TruncateRunes(r.ErrorMsg, 160)
			}
			if r.LastOutput != "" {
				line += "；末次输出：" + workflow.TruncateRunes(strings.ReplaceAll(r.LastOutput, "\n", " "), 240)
			}
			runLines = append(runLines, line)
		}
	}
	if ev.FinalAnswer == "" && len(runLines) > 0 {
		// 没有 assistant 行（例如画布直跑）时，末次输出就是这次的产出。
		ev.FinalAnswer = runLines[len(runLines)-1]
	}

	var b strings.Builder
	b.WriteString("【任务原文】\n" + workflow.TruncateRunes(ev.TaskText, 1200) + "\n")
	b.WriteString("\n【逐轮轨迹】共 " + fmt.Sprint(ev.Rounds) + " 轮\n")
	b.WriteString(strings.Join(limitLines(traceLines, experienceMaxTraceRows), "\n") + "\n")
	if len(nodeLines) > 0 {
		b.WriteString("\n【节点输出】\n" + strings.Join(limitLines(nodeLines, experienceMaxTraceRows), "\n") + "\n")
	}
	if len(runLines) > 0 {
		b.WriteString("\n【画布运行】\n" + strings.Join(runLines, "\n") + "\n")
	}
	b.WriteString("\n【最终答复】\n" + workflow.TruncateRunes(ev.FinalAnswer, 1600) + "\n")
	ev.Text = b.String()

	if ev.Rounds == 0 && len(ev.Tools) == 0 && strings.TrimSpace(ev.FinalAnswer) == "" && len(runLines) == 0 {
		return nil, fmt.Errorf("这些成功任务没有留下可提炼的轨迹（没有逐轮记录、工具调用或最终答复）")
	}
	return ev, nil
}

func (x *WorkflowExperienceHandler) successfulTasks(ids []string) []*daosvc.TaskRow {
	out := make([]*daosvc.TaskRow, 0, len(ids))
	for _, id := range ids {
		if len(out) >= experienceMaxTasks {
			break
		}
		t, ferr := x.tasks.FindByID(id)
		if ferr == nil && t != nil && t.Status == daosvc.TaskDone {
			out = append(out, t)
		}
	}
	return out
}

// summarize 先请模型归纳，任何一环不给力就退规则兜底，并把病因原样带回界面：
// 「没配模型」与「模型返回不合法」在界面上必须是两句话，不能都显示成「提炼成功」。
func (x *WorkflowExperienceHandler) summarize(ev *experienceEvidence) (*workflow.ExperiencePlaybook, string) {
	rules := func(cause string) (*workflow.ExperiencePlaybook, string) {
		return workflow.PlaybookFromRules(workflow.ExperienceRuleInput{
			TaskText:    ev.TaskText,
			Tools:       ev.Tools,
			Rounds:      ev.Rounds,
			FinalAnswer: ev.FinalAnswer,
			Source:      ev.Source,
		}), cause
	}
	mc := cfg.ModelConfig{}
	if x.modelCfg != nil {
		mc = x.modelCfg()
	}
	cli, err := modelClientFactory(mc)
	if err != nil || cli == nil {
		return rules("模型未配置或客户端不可用（" + errText(err) + "），已按轨迹直接整理")
	}
	cr := &clientmodel.ChatRequest{
		Model: mc.Model,
		Messages: []clientmodel.ChatMessage{
			clientmodel.SystemMessage(workflow.ExperienceSystemPrompt()),
			clientmodel.UserMessage(workflow.ExperienceUserPrompt(ev.TaskText, ev.Text)),
		},
		Temperature: 0.2,
		MaxTokens:   2048,
	}
	resp, err := cli.Chat(cr)
	if err != nil {
		return rules("模型调用失败（" + err.Error() + "），已按轨迹直接整理")
	}
	if resp == nil || strings.TrimSpace(resp.Content) == "" {
		return rules("模型没有返回内容，已按轨迹直接整理")
	}
	p, err := workflow.ParsePlaybookJSON(resp.Content, ev.Source, workflow.GeneratedByLLM)
	if err != nil {
		return rules("模型输出不是合法经验 JSON（" + err.Error() + "），已按轨迹直接整理")
	}
	return p, ""
}

// attachmentNamesOf 从成功任务行里抽出附件**名字**（去重、保序）。
//
// 刻意不抽 content：tasks.attachments_json 里可能装着整份 PDF 正文（几万字），
// 把那份塞进 graph_json 会让每次列表读取都拖着它。名字只用于回放时点名
// 「上次有这些输入，本工作流没保存正文」，避免静默把带附件的任务当纯文本跑。
func attachmentNamesOf(rows []*daosvc.TaskRow) []string {
	seen := map[string]bool{}
	out := make([]string, 0)
	for _, t := range rows {
		if t == nil || strings.TrimSpace(t.AttachmentsJS) == "" {
			continue
		}
		var arr []map[string]any
		if err := json.Unmarshal([]byte(t.AttachmentsJS), &arr); err != nil {
			continue
		}
		for _, a := range arr {
			name, _ := a["name"].(string)
			name = strings.TrimSpace(name)
			if name != "" && !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	return out
}

func parseToolNames(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var arr []any
	if err := json.Unmarshal([]byte(raw), &arr); err != nil {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, v := range arr {
		if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func dedupStrings(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func limitLines(in []string, n int) []string {
	if len(in) <= n {
		return in
	}
	return in[:n]
}

func errText(err error) string {
	if err == nil {
		return "未知原因"
	}
	return err.Error()
}
