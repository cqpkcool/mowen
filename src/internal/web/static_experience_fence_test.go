package web

// 「提炼成功执行经验」的接线围栏。
//
// 这条链有五个落点，断在任何一处的外观都一样：按钮点了没反应 / 生成了却不在列表里 /
// 列表里认不出哪条是经验 / 编辑器里没有「应用到当前会话」。单测管后端形状，e2e 管真机，
// 这里只钉「五处接线都还在」——尤其是新分片被删掉时，函数提升会让其它分片静默少一个入口。

import (
	"strings"
	"testing"
)

const (
	expShard       = "static/split/app.js/16w-workflow-experience.js"
	expTaskShard   = "static/split/app.js/08-files-trace.js"
	expSessShard   = "static/split/app.js/03-roles-dir-session-render.js"
	expTreeShard   = "static/split/app.js/16k-workflow-tree.js"
	expCanvasShard = "static/split/app.js/16f-workflow.js"
	expModalShard  = "static/split/index.html/01d-workflow-modal"
	expCSSShard    = "static/split/style.css/23-workflow.css"
)

// TestStatic_ExperienceEntryPointsAreWired 两个入口（任务行 / 会话行）都要接同一扇弹窗。
// 只有一处时「从会话提炼」会变成点了没反应，而后端接口是好的，接口测试全绿也看不出来。
func TestStatic_ExperienceEntryPointsAreWired(t *testing.T) {
	task := readSplitShard(t, expTaskShard)
	countNeedle(t, task, "openExperienceDialog({", 1)
	countNeedle(t, task, "'pdel-btn exp-btn'", 1)
	countNeedle(t, task, "taskId: t.id", 1)

	sess := readSplitShard(t, expSessShard)
	countNeedle(t, sess, "mkBtn('提炼'", 1)
	countNeedle(t, sess, "openExperienceDialog({", 1)
	countNeedle(t, sess, "sessionId: s.id", 1)
}

// TestStatic_ExperienceDialogHitsAllThreeRoutes 预览→生成→打开列表，三步少一步就白提炼：
// 只预览不落库是「关掉窗什么都没留下」，落库不打开列表是「后台有行、界面看不见」。
func TestStatic_ExperienceDialogHitsAllThreeRoutes(t *testing.T) {
	src := readSplitShard(t, expShard)
	countNeedle(t, src, "function openExperienceDialog(scope) {", 1)
	countNeedle(t, src, "'/api/ai/workflows/experience/preview'", 1)
	countNeedle(t, src, "'/api/ai/workflows/experience/apply'", 1)
	countNeedle(t, src, "'/api/ai/workflows/experience',", 1)
	countNeedle(t, src, "openWorkflowModal();", 1)
	countNeedle(t, src, "wfLoadWfs().then(function () { wfSelectWf(wf.id); })", 1)
	// 规则兜底的病因必须画出来，不许把「模型没参与」包装成「提炼成功」。
	countNeedle(t, src, "d.fallbackCause", 1)
	countNeedle(t, src, "按轨迹直接整理", 1)
}

// TestStatic_ExperienceBadgeAndToolbarAreWired 列表徽标 + 编辑器按钮：
// 前者让人在列表里认出生成的工作流，后者是「手动应用」唯一的入口。
func TestStatic_ExperienceBadgeAndToolbarAreWired(t *testing.T) {
	src := readSplitShard(t, expShard)
	countNeedle(t, src, "function wfExperienceOf(wf) {", 1)
	countNeedle(t, src, "function wfExperienceBadge(wf) {", 1)
	countNeedle(t, src, "function wfRenderExperienceToolbar() {", 1)
	countNeedle(t, src, "function wfExperienceApplyDialog(wf) {", 1)
	countNeedle(t, src, "btn.hidden = !p;", 1)
	countNeedle(t, src, "S.sessionId", 2) // 工具栏判空 + 应用弹窗取当前会话

	tree := readSplitShard(t, expTreeShard)
	countNeedle(t, tree, "tag += wfExperienceBadge(w);", 1)

	canvas := readSplitShard(t, expCanvasShard)
	// 开窗重置与换选中各刷一次：少前者会残留上一条的按钮，少后者会永远不亮。
	countNeedle(t, canvas, "wfRenderExperienceToolbar();", 2)

	modal := readSplitShard(t, expModalShard)
	countNeedle(t, modal, "id=\"wfApplyExp\"", 1)

	// 本仓无全局 [hidden] 兜底，.wf-toolbar .btn 自写 display；这条不配按钮 hidden 了还占一格。
	css := readSplitShard(t, expCSSShard)
	countNeedle(t, css, "#wfApplyExp[hidden] { display: none; }", 1)
}

// TestStatic_ExperiencePipelineChainIsWired 「提炼 → 线性调用流水线 → 立即运行按序执行」
// 这条链跨 8 个文件，断在任何一处都不会报错，只会安静地退回旧形状：把 workloop 配置图
// 交回 agentloop 让模型重新思考、重新决定调什么工具（用户 2026-11-07 明确否决）。
// 单测管数据形状，e2e 管真机，这里钉每一处接线与两条反向围栏。
func TestStatic_ExperiencePipelineChainIsWired(t *testing.T) {
	pipe := readRepoFile(t, "../workflow/pipeline.go")
	countNeedle(t, pipe, `PipelineStepConfigKey = "pipelineStep"`, 1)
	countNeedle(t, pipe, "func BuildPipeline(", 1)
	countNeedle(t, pipe, "func PipelineGraph(", 1)
	countNeedle(t, pipe, "func PipelineFromWorkflow(", 1)
	countNeedle(t, pipe, "func WorkflowFormat(", 1)
	// 画布严格线性：一步一节点，边只从 i-1 到 i，不许有回边。
	countNeedle(t, pipe, "Seq: i,", 1)
	countNeedle(t, pipe, "ReplayNodeConfigKey", 1) // 只在 WorkflowFormat 里认旧行

	runner := readRepoFile(t, "../workflow/runner_applypilot.go")
	countNeedle(t, runner, "case FormatPipeline:", 1)
	countNeedle(t, runner, "return r.runPipeline(ctx, wf, bp)", 1)
	countNeedle(t, runner, "case FormatLegacy:", 1)
	// 反向围栏：RunWorkflow 不许再把旧配置图派回 agentloop 思考循环。
	countNeedle(t, runner, "ReplaySnapshotFromWorkflow(wf)", 0)
	countNeedle(t, runner, "LinearizeReplayGraph(snap)", 0)
	// runReplay / replayRunOptions 仍是旧 helper（被单测直接调、被站点/通用画布复用），
	// 但生产分派只走 pipeline / legacy 两档。
	countNeedle(t, runner, "func (r *ApplyPilotRunner) runReplay(", 1)
	countNeedle(t, runner, "replayRunOptions(wf, workerID, p)", 2)

	exec := readRepoFile(t, "../workflow/runner_pipeline.go")
	countNeedle(t, exec, "type PipelineExecutor interface", 1)
	countNeedle(t, exec, "func (r *ApplyPilotRunner) runPipeline(", 1)
	countNeedle(t, exec, "r.pipelineExec.InvokeTool(ctx, workerID, s.Tool, s.Args)", 1)
	countNeedle(t, exec, "r.pipelineExec.CallModel(ctx, workerID, s.Request, entry)", 1)
	countNeedle(t, exec, "p.beginDispatch(base)", 1)
	countNeedle(t, exec, "opts.GraphOverride", 0) // 流水线不许再走 agentloop 覆盖画布

	bridge := readRepoFile(t, "workflow_pipeline_executor.go")
	countNeedle(t, bridge, "var _ workflow.PipelineExecutor", 1)
	countNeedle(t, bridge, "func pipelineChatRequest(", 1)
	countNeedle(t, bridge, "e.tools.Invoke(name, o, c)", 1)
	countNeedle(t, bridge, "clientimpl.Create(mc)", 1)
	// tools / tool_choice 必须整体丢掉：带上它们模型会再返回 tool_calls，流水线又变成思考循环。
	countNeedle(t, bridge, `o.Put("tools"`, 0)
	factory := readRepoFile(t, "factory.go")
	countNeedle(t, factory, "Pipeline: newWorkflowPipelineExecutor(", 1)

	xh := readRepoFile(t, "handler/workflow_experience_handler.go")
	countNeedle(t, xh, "x.pipelineOf(ev)", 2) // preview + create
	countNeedle(t, xh, "workflow.PipelineGraph(bp, p)", 1)
	countNeedle(t, xh, "EXPERIENCE_NO_TRAJECTORY", 2)
	// 反向围栏：生成侧绝不再固化员工当前那张 workloop 画布配置。
	countNeedle(t, xh, "NewExperienceWorkflowWithGraph(", 0)
	countNeedle(t, xh, "ExperienceReplayGraph(", 0)
	wh := readRepoFile(t, "handler/workflow_handler.go")
	countNeedle(t, wh, "workflow.WorkflowFormat(w)", 2) // format + legacyReplay

	ui := readSplitShard(t, expShard)
	countNeedle(t, ui, "WF_PIPELINE_META", 3) // 定义 + Object.keys + 注册进 WF_NODE_META
	countNeedle(t, ui, "function wfPipelineNodePropsHtml(", 1)
	countNeedle(t, ui, "function wfPipelineNodePropsBind(", 1)
	countNeedle(t, ui, "function wfPipelineOf(", 1)
	countNeedle(t, ui, "提交给模型的数据", 1)
	countNeedle(t, ui, "模型返回的具体数据", 1)
	countNeedle(t, ui, "提交给工具的参数", 1)
	countNeedle(t, ui, "d.pipelineSteps", 1)
	countNeedle(t, ui, "wf.pipelineSteps", 1)
	countNeedle(t, ui, "wfEdit.legacyReplay", 1)

	canvas := readSplitShard(t, expCanvasShard)
	countNeedle(t, canvas, "wfPipelineNodePropsHtml(node)", 1)
	countNeedle(t, canvas, "wfPipelineNodePropsBind(node)", 1)
	countNeedle(t, canvas, "wfIsStartNode(n)", 3) // BFS 入口 + 起点计数 + 孤儿过滤
	countNeedle(t, canvas, "format: t.format", 1)
	countNeedle(t, canvas, "wfEdit.legacyReplay", 1)
	countNeedle(t, canvas, "wfSolidType(type)", 1) // 调色板不许拖出固化空壳
	ops := readSplitShard(t, "static/split/app.js/16x-workflow-runs-ops.js")
	countNeedle(t, ops, "indexOf('pipe-')", 2) // 合成 run id 不进 agentloop 取消索引
}

// TestStatic_ExperienceNodeRunDaoIsInjectedBeforeRegister 节点运行 DAO 必须在 Register 之前注入。
// 真机事故（2026-11-07）：经验 handler 在 Register 里就把 DAO 收进字段，而 factory 原先只在
// Register 之后才 SetLoopEngine，于是 expNodeRunsOf 恒拿到 nil —— 预览有草稿、创建回 400
// 「读不到那次执行的逐步请求与返回」。这条钉的是装配次序，不是有没有那一行。
func TestStatic_ExperienceNodeRunDaoIsInjectedBeforeRegister(t *testing.T) {
	f := readRepoFile(t, "factory.go")
	countNeedle(t, f, "workerHandler.SetLoopNodeRunDao(d.LoopNodeRuns)", 1)
	i := strings.Index(f, "workerHandler.SetLoopNodeRunDao(")
	j := strings.Index(f, "workerHandler.Register(router)")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("注入要排在 Register 之前：inject=%d register=%d", i, j)
	}
	wh := readRepoFile(t, "handler/worker_handler.go")
	countNeedle(t, wh, "func (h *WorkerHandler) SetLoopNodeRunDao(", 1)
	xh := readRepoFile(t, "handler/workflow_experience_handler.go")
	countNeedle(t, xh, "if h.loopNodeRuns != nil", 1)
}

// TestStatic_ExperienceRoutesAreDeclared 三条字面段都在 RouteTable 里。
// TestRouteTableSync 管「表 ↔ 真实注册」，这条管「产品要求的三条一条都不能少」。
func TestStatic_ExperienceRoutesAreDeclared(t *testing.T) {
	want := map[string]bool{
		"POST /api/ai/workflows/experience/preview": false,
		"POST /api/ai/workflows/experience":         false,
		"POST /api/ai/workflows/experience/apply":   false,
	}
	for _, r := range RouteTable {
		key := r.Method + " " + r.Pattern
		if _, ok := want[key]; ok {
			want[key] = true
		}
	}
	for k, found := range want {
		if !found {
			t.Errorf("RouteTable 少了 %s：前端点了会静默 404", k)
		}
	}
}

// TestStatic_ChatInputRunIsWired 聊天录入节点整条接线：画布认得这枚节点 → 属性窗能改默认
// 内容 → 立即运行弹录入窗 → POST 带 inputText → 后端把它递给调度器。
// 漏任何一处，用户改了录入内容仍会按原任务重放，而后端接口测试照样全绿。
func TestStatic_ChatInputRunIsWired(t *testing.T) {
	canvas := readSplitShard(t, expCanvasShard)
	countNeedle(t, canvas, "wf_input:", 1)
	countNeedle(t, canvas, "id=\"wfInputDefault\"", 1)
	countNeedle(t, canvas, "hasInputNode: t.hasInputNode === true", 1)
	countNeedle(t, canvas, "wfInputRunDialog(wfEdit.inputDefault || '')", 1)
	countNeedle(t, canvas, "{ inputText: text || '' }", 1)

	ops := readSplitShard(t, "static/split/app.js/16x-workflow-runs-ops.js")
	countNeedle(t, ops, "function wfInputRunDialog(", 1)
	countNeedle(t, ops, "ta.id = 'wfRunInputTa'", 1)
	countNeedle(t, ops, "resolve(ta.value)", 1)
	countNeedle(t, ops, "resolve('')", 1) // 「按原任务执行（重放）」不能被当成取消

	h := readRepoFile(t, "handler/workflow_handler.go")
	countNeedle(t, h, "c.Body().Str(\"inputText\")", 1)
}

// TestStatic_ExperienceVerifyGateAndToolsAreWired 生成前试跑闸 + 四枚辅助工具整条接线。
// 断在任何一处的外观都很像「提炼成功了」：不试跑就落库、试跑失败照样交付、工具没进管理面板。
func TestStatic_ExperienceVerifyGateAndToolsAreWired(t *testing.T) {
	f := readRepoFile(t, "factory.go")
	countNeedle(t, f, "workerHandler.RegisterExperienceTools(d.Ext.Tools)", 1)
	i := strings.Index(f, "workerHandler.Register(router)")
	j := strings.Index(f, "workerHandler.RegisterExperienceTools(")
	if i < 0 || j < 0 || i > j {
		t.Fatalf("工具注册必须排在 Register 之后（经验 handler 那时才构造出来）：%d / %d", i, j)
	}

	wh := readRepoFile(t, "handler/worker_handler.go")
	countNeedle(t, wh, "h.experience = NewWorkflowExperienceHandler(h)", 1)
	// 工具注册单独成片（worker_handler.go 已顶到 1000 行体量围栏），仍必须是同一个 handler 的方法。
	wt := readRepoFile(t, "handler/worker_handler_experience_tools.go")
	countNeedle(t, wt, "func (h *WorkerHandler) RegisterExperienceTools(", 1)
	countNeedle(t, wt, "h.experience.ExperienceTools()", 1)

	xh := readRepoFile(t, "handler/workflow_experience_handler.go")
	countNeedle(t, xh, "x.verifyAndHeal(w, bp, p, ev)", 1)
	countNeedle(t, xh, "EXPERIENCE_VERIFY_FAILED", 1)
	countNeedle(t, xh, "verifyRun func(*workflow.Workflow, string)", 1)

	tools := readRepoFile(t, "handler/workflow_experience_tools.go")
	for _, name := range []string{
		"experience_read_trajectory", "experience_build_pipeline",
		"experience_verify_pipeline", "experience_fix_pipeline",
	} {
		countNeedle(t, tools, name, 1)
	}

	ui := readSplitShard(t, expShard)
	countNeedle(t, ui, "正在生成并试跑…", 1)
	countNeedle(t, ui, "wf.verifyAttempts", 1)
	countNeedle(t, ui, "wf.verified", 2)

	tree := readSplitShard(t, "static/split/app.js/14c-cap-tool-tree.js")
	countNeedle(t, tree, "experience: '经验提炼'", 1)
	countNeedle(t, tree, "'mcp', 'experience'", 1)
}

// TestStatic_ExperienceRefineAgentLoopIsWired 2026-11-08 裁定：提炼过程本身也是一轮
// agentloop，模型连不上要能回退，试跑失败要有不依赖 LLM 的确定性兜底。
// 断在任何一处的外观都是「点了生成、跑 3 次同样的失败、红字里全是 connection refused」。
func TestStatic_ExperienceRefineAgentLoopIsWired(t *testing.T) {
	xh := readRepoFile(t, "handler/workflow_experience_handler.go")
	countNeedle(t, xh, "x.refinePipelineWithLoop(refineInput{", 1)
	countNeedle(t, xh, "hydrateRefinedSteps(refined.Steps, bp.Steps)", 1)
	countNeedle(t, xh, "Put(\"refined\", refinedOK)", 1)
	countNeedle(t, xh, "Put(\"refineModelNote\", refineModel)", 1)
	countNeedle(t, xh, "workerModelOf func(string) cfg.ModelConfig", 1)

	loop := readRepoFile(t, "handler/workflow_experience_loop.go")
	countNeedle(t, loop, "\"【流水线提炼器】\"", 1)
	countNeedle(t, loop, "func (r *experienceRefiner) Refine(", 1)
	countNeedle(t, loop, "clientmodel.ToolMessage(tc.ID, tc.Name, text)", 2)
	countNeedle(t, loop, "func (x *WorkflowExperienceHandler) newRefineChat(", 1)
	countNeedle(t, loop, "x.experienceModelCandidates(workerID)", 1)
	countNeedle(t, loop, "if verifyUsed >= experienceLoopVerifyBudget", 1)
	countNeedle(t, loop, "func hydrateRefinedSteps(", 1)

	det := readRepoFile(t, "handler/workflow_experience_deterministic.go")
	countNeedle(t, det, "func normalizeExperienceSteps(", 1)
	countNeedle(t, det, "func deterministicFix(", 1)
	countNeedle(t, det, "\"路径越权\"", 1)

	verify := readRepoFile(t, "handler/workflow_experience_verify.go")
	countNeedle(t, verify, "normalizeExperienceStepsWith(bp.Steps, snapshotText)", 1)
	countNeedle(t, verify, "deterministicFixWith(bp.Steps, sum, snapshotText)", 1)

	ui := readSplitShard(t, expShard)
	countNeedle(t, ui, "wf.refined", 1)
	countNeedle(t, ui, "wf.refineRounds", 1)
	countNeedle(t, ui, "wf.refineModelNote", 2)
	countNeedle(t, ui, "确定性自愈兜底", 1)
}

// TestStatic_ExperienceKeepsUserActionsAndVerifiesTerminalExit 2026-11-08 第三个现场：
// 「工作流能打开，但搜索 java 的动作没有执行」。断两处都会退化成假成功——
// 模型把 fill/click 合并成直达结果页 URL，以及终端工具吞掉非零退出码。
func TestStatic_ExperienceKeepsUserActionsAndVerifiesTerminalExit(t *testing.T) {
	exec := readRepoFile(t, "workflow_pipeline_executor.go")
	countNeedle(t, exec, "func terminalOutputFailure(", 1)
	countNeedle(t, exec, "terminalOutputFailure(name, res.Output)", 1)
	countNeedle(t, exec, "func isTerminalTool(", 1)

	acts := readRepoFile(t, "handler/workflow_experience_actions.go")
	countNeedle(t, acts, "func experienceActionVerbsOf(", 1)
	countNeedle(t, acts, "func isCriticalActionStep(", 1)
	countNeedle(t, acts, "func missingCriticalActions(", 1)
	countNeedle(t, acts, "func restoreCriticalActions(", 1)

	loop := readRepoFile(t, "handler/workflow_experience_loop.go")
	countNeedle(t, loop, "用户任务里的真实动作必须逐格保留", 1)
	countNeedle(t, loop, "missingCriticalActions(steps, in.Draft)", 1)
	countNeedle(t, loop, "restoreCriticalActions(steps, in.Draft)", 1)
	countNeedle(t, loop, "results[stepKey(out[i])]", 1)

	det := readRepoFile(t, "handler/workflow_experience_deterministic.go")
	countNeedle(t, det, "if isCriticalActionStep(s) {", 1)

	tools := readRepoFile(t, "handler/workflow_experience_tools.go")
	countNeedle(t, tools, "Put(\"result\", result)", 1)

	verify := readRepoFile(t, "handler/workflow_experience_verify.go")
	countNeedle(t, verify, "上次返回=", 1)
}

// TestStatic_ExperienceRefRelocationAndFixModelFallbackIsWired 2026-11-08 第四个现场：
// 「生成前试跑 3 次都没跑通，工作流没落库」。两处病因必须都钉住——
//
//	① 一次性 @eNNN 在重放时必然失效，生成时要按快照里的 role/名称换成语义定位；
//	② 修复器只打全局默认模型（没启动的 3425），3 轮自愈全是同一条 connection refused。
//
// 断任何一处，界面现象都是「试跑 3 次失败」，但根因完全不同，不能靠猜。
func TestStatic_ExperienceRefRelocationAndFixModelFallbackIsWired(t *testing.T) {
	refs := readRepoFile(t, "handler/workflow_experience_refs.go")
	countNeedle(t, refs, "func buildSnapshotRefIndex(", 1)
	countNeedle(t, refs, "func relocateRefsInCommand(", 1)
	countNeedle(t, refs, "func relocateExperienceRefs(", 1)
	countNeedle(t, refs, "func relocateExperienceRefsWith(", 1)
	countNeedle(t, refs, "func experienceSnapshotText(", 1)
	countNeedle(t, refs, "func isRefStaleCause(", 1)
	countNeedle(t, refs, `return "find role " + d.role`, 2)
	countNeedle(t, refs, `return "find text " + name`, 1)

	det := readRepoFile(t, "handler/workflow_experience_deterministic.go")
	countNeedle(t, det, "relocateExperienceRefsWith(renum, extraSnapshot)", 1)
	countNeedle(t, det, "isRefStaleCause(cause)", 1)
	countNeedle(t, det, "func normalizeExperienceStepsWith(", 1)
	countNeedle(t, det, "func deterministicFixWith(", 1)

	verify := readRepoFile(t, "handler/workflow_experience_verify.go")
	countNeedle(t, verify, "experienceModelCandidates(workerID)", 1)
	countNeedle(t, verify, "snapshotText := experienceSnapshotText(ev)", 1)
	countNeedle(t, verify, "askPipelineFix(bp, sum, ev, history, workerID)", 1)
	countNeedle(t, verify, "代码侧已会按快照行把 @eNNN 换成 find role / find text", 1)

	tools := readRepoFile(t, "handler/workflow_experience_tools.go")
	countNeedle(t, tools, "if isRefStaleCause(cause) {", 1)
	countNeedle(t, tools, "relocateExperienceRefs(steps)", 1)
}
