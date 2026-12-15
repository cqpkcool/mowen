package web

// 「提炼读取可切换的 agentloop 画布」的接线围栏（2026-11-09 用户裁定）。
//
// 这条链跨 6 个文件，断在任何一处的外观都还是「预览能开、生成能跑」，只是画布
// 悄悄退回写死配置：切换了画布却对提炼毫无影响，用户会以为功能坏了却查不到原因。
// 单测管数据形状，e2e 管真机，这里只钉每一处接线与两条边界。

import (
	"strings"
	"testing"
)

func TestStatic_ExperienceCanvasReadsLiveGraph(t *testing.T) {
	canvas := readRepoFile(t, "handler/workflow_experience_canvas.go")
	for _, needle := range []string{
		"func (x *WorkflowExperienceHandler) canvasProfileOf(",
		"x.graphOf(strings.TrimSpace(workerID))",
		"p.Model = p.Model.Merge(wm)",                // 画布模型覆盖以员工配置为基线
		"experienceCanvasRounds(snap.MaxIterations)", // 画布迭代上限 → 提炼轮数
		"func experienceCanvasPromptBlock(",
		"func (x *WorkflowExperienceHandler) canvasProfile(",
		"func experienceCanvasTemplates()",
		`o.Put("templates", experienceCanvasTemplates())`,
	} {
		countNeedle(t, canvas, needle, 1)
	}
	// 档案回包只给 modelName，apiKey 绝不出包。
	countNeedle(t, canvas, `o.Put("apiKey"`, 0)
	countNeedle(t, canvas, `o.Put("modelName", name)`, 1)
	// 画布取向段不许写成「覆盖提炼规则」：线性 / 动作保真是硬约束。
	countNeedle(t, canvas, "硬约束，画布不覆盖它们", 1)
}

func TestStatic_ExperienceCanvasDrivesRefineLoop(t *testing.T) {
	loop := readRepoFile(t, "handler/workflow_experience_loop.go")
	for _, needle := range []string{
		"promptExtra string",
		"experienceLoopSystemPrompt() + r.promptExtra",
		"x.newRefineChat(in.WorkerID, canvas)",
		"maxRounds: canvas.MaxRounds",
		"promptExtra: experienceCanvasPromptBlock(canvas)",
		"Canvas *experienceCanvasProfile",
	} {
		countNeedle(t, loop, needle, 1)
	}
	// 画布模型必须是候选（不是只挂在档案上没人用）。
	countNeedle(t, loop, "merged := []cfg.ModelConfig{canvas.Model}", 1)

	xh := readRepoFile(t, "handler/workflow_experience_handler.go")
	countNeedle(t, xh, `r.Post("/api/ai/workflows/experience/canvas", x.canvasProfile)`, 1)
	countNeedle(t, xh, `Put("loopCanvas", x.canvasProfileOf(body.Str("workerId")).ToJSON())`, 1)
	countNeedle(t, xh, `Put("loopCanvas", canvas.ToJSON())`, 1)
	countNeedle(t, xh, "Canvas: canvas", 1)
	countNeedle(t, xh, `body.Str("canvasWorkerId")`, 1)
	// 反向边界：读画布只作配置输入，产物仍是按真实轨迹整理出来的线性流水线。
	countNeedle(t, xh, "workflow.PipelineGraph(bp, p)", 1)
	countNeedle(t, xh, "NewExperienceWorkflowWithGraph(", 0)
	countNeedle(t, xh, "ExperienceReplayGraph(", 0)

	routes := readRepoFile(t, "routes.go")
	countNeedle(t, routes, `"/api/ai/workflows/experience/canvas"`, 1)
}

func TestStatic_ExperienceCanvasDialogHasViewAndSwitch(t *testing.T) {
	ui := readSplitShard(t, "static/split/app.js/16w-workflow-experience.js")
	for _, needle := range []string{
		`id="wfExpCanvasInfo"`,
		`id="wfExpOpenCanvas"`,
		`id="wfExpCanvasType"`,
		`id="wfExpSwitchCanvas"`,
		`id="wfExpReloadCanvas"`,
		`'/api/ai/workflows/experience/canvas'`,
		"window.openAgentLoopCanvas(wid)",
		"window.setAgentLoopType(wid, type)",
		"canvasWorkerId: wid",
	} {
		countNeedle(t, ui, needle, 1)
	}
	if !strings.Contains(ui, "wf.loopCanvas") {
		t.Error("生成回包的 loopCanvas 没上屏：用户看不出这次用了哪张画布")
	}
	css := readSplitShard(t, "static/split/style.css/23-workflow.css")
	countNeedle(t, css, "#wfExpCanvasType", 1)

	doc := readRepoFile(t, "../../../docs/project-function-map.md")
	for _, needle := range []string{
		"/api/ai/workflows/experience/canvas",
		"提炼读取可切换的 agentloop 画布",
		"最多 8 轮",
	} {
		if !strings.Contains(doc, needle) {
			t.Errorf("功能地图少了 %q：F-6 双向核对会红", needle)
		}
	}
}

// 用户 2026-11-09 要求把「失败只跑三次」放宽到 8 次。
func TestStatic_ExperienceVerifyAttemptsAreEight(t *testing.T) {
	verify := readRepoFile(t, "handler/workflow_experience_verify.go")
	countNeedle(t, verify, "var maxVerifyAttempts = 8", 1)
	countNeedle(t, verify, "attempt <= maxVerifyAttempts", 1)
	countNeedle(t, verify, "attempt == maxVerifyAttempts", 1)
}
