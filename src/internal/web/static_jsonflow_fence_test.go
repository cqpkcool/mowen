package web

// jsonflow → AI 整理 → 两条独立工作流 的接线围栏（2026-11-08）。
//
// 这条链断在任何一处，外观都很有迷惑性：接口照样 200、列表照样多一条工作流，
// 但用户拿到的是「又一条只会照抄旧参数的回放」，或者「AI 整理过」其实是规则兜底。
// 这里钉住：完整过程确实被提取、确实交给模型、结论确实派生两条独立流程、
// 智能参数确实在执行缝里被问一次、界面确实把两种流程区分开。

import (
	"strings"
	"testing"
)

// 生成链：试跑通过后的骨架 → jsonflow → AI 整理 → 两条独立流程 → 两条都落库。
func TestStatic_JSONFlowGenerationChainIsWired(t *testing.T) {
	h := readRepoFile(t, "handler/workflow_experience_handler.go")
	// 预览只算不写；生成侧必须基于 verifyAndHeal 之后那份骨架，否则 seq 会错位。
	countNeedle(t, h, "flowPairPreview(o, ev, bp)", 1)
	countNeedle(t, h, "x.buildFlowPair(ev, verifiedBP, sourceWorker)", 1)
	if i, j := strings.Index(h, "verifyAndHeal(w, bp, p, ev)"),
		strings.Index(h, "x.buildFlowPair(ev, verifiedBP"); !(i >= 0 && j > i) {
		t.Fatalf("jsonflow 必须基于试跑通过的骨架来造：verifyAt=%d buildAt=%d", i, j)
	}
	countNeedle(t, h, "attachFlowMeta(&w.Graph, pair, workflow.FlowKindRecorded)", 1)
	countNeedle(t, h, "x.saveSmartWorkflow(", 1)
	countNeedle(t, h, "flowPairResponse(", 1)

	f := readRepoFile(t, "handler/workflow_experience_flows.go")
	countNeedle(t, f, "workflow.BuildJSONFlow(traj, bp)", 1)
	countNeedle(t, f, "workflow.ApplyFlowPlan(bp, org.Plan)", 1)
	countNeedle(t, f, "workflow.FlowKindSmart", 1)
	countNeedle(t, f, "workflow.FlowConfig(pair.Flow)", 1)
	countNeedle(t, f, "workflow.FlowPlanJSON(pair.Plan)", 1)
	// 两条流程：预览与生成回包都要自报 paired；智能流程绝不冒充「已验证」，也不二次试跑。
	countNeedle(t, f, `Put("flowMode", "paired")`, 2)
	countNeedle(t, f, `smartWorkflowVerified", false`, 1)
	countNeedle(t, f, "未二次试跑", 1)
	countNeedle(t, f, "workflow.RuleJSONFlowPlan(flow, bp)", 1)
	countNeedle(t, f, "jsonFlowPreview", 1)

	j := readRepoFile(t, "handler/workflow_experience_jsonflow.go")
	countNeedle(t, j, "workflow.JSONFlowSummary(flow)", 1)   // 整份 jsonflow 交给 AI，不是摘要文字
	countNeedle(t, j, "workflow.ValidateFlowPlan(p, bp)", 1) // 不信任模型自述
	countNeedle(t, j, "workflow.RuleJSONFlowPlan(flow, bp)", 2)
	countNeedle(t, j, "(&flowOrganizer{chat: chat}).Organize(flow, bp)", 1)

	wh := readRepoFile(t, "handler/workflow_handler.go")
	countNeedle(t, wh, "workflow.FlowKindOf(w.Graph)", 1) // 列表 / 编辑器要分得出两条
}

// 执行缝：智能步骤每格各问一次模型；录制式那条「原参数直调」一个字都不许改。
func TestStatic_JSONFlowSmartRuntimeIsWired(t *testing.T) {
	r := readRepoFile(t, "../workflow/runner_pipeline.go")
	countNeedle(t, r, "r.pipelineExec.(PipelineStepPlanner)", 1)
	countNeedle(t, r, "planner.PlanStepParams(ctx, workerID, entry", 1)
	countNeedle(t, r, "r.pipelineExec.InvokeTool(ctx, workerID, s.Tool, s.Args)", 1)
	countNeedle(t, r, "［智能参数降级：", 1) // 软失败必须如实上屏

	p := readRepoFile(t, "workflow_pipeline_planner.go")
	countNeedle(t, p, "func (e *workflowPipelineExecutor) PlanStepParams(", 1)
	countNeedle(t, p, "soft(", 4) // 模型不可用/无输出/非法输出都只降级，不静默吞
}

// 界面：预览摊开完整过程、生成后说清两条、列表徽标分得出智能式。
func TestStatic_JSONFlowUIExplainsTwoFlows(t *testing.T) {
	ui := readSplitShard(t, expShard)
	countNeedle(t, ui, "d.flowMode === 'paired'", 1)
	countNeedle(t, ui, "wf.flowMode === 'paired'", 1)
	countNeedle(t, ui, "wf.flowKind === 'smart'", 1)
	countNeedle(t, ui, "d.flowEstimatedSmartTotal", 1)
	countNeedle(t, ui, "jsonflow · 执行步骤与参数", 1)
	countNeedle(t, ui, "经验·智能", 1)
	countNeedle(t, ui, "d.pipelineSteps", 1) // 与既有围栏同口径，避免展示口径分叉
	css := readSplitShard(t, expCSSShard)
	countNeedle(t, css, "wf-ttag-smart", 1)
}

// 用户 2026-11-09「jsonflow 推理过程不要」：数据层不产、回包不报、整理提示词不读、
// 界面不显示。少钉一层，推理原文就会从另一条缝里回到 config.jsonFlow 或模型提示词。
func TestStatic_JSONFlowHasNoReasoningData(t *testing.T) {
	flow := readRepoFile(t, "../workflow/jsonflow.go")
	for _, banned := range []string{
		"JSONFlowThought", "JSONFlowDrop", `json:"thoughts"`, `json:"dropped"`,
		`resp.Str("reasoning_content")`, "f.Thoughts", "f.Dropped",
		"f.Stats.Thoughts", "f.Stats.DroppedCount",
	} {
		countNeedle(t, flow, banned, 0)
	}
	countNeedle(t, flow, "只读 TaskText", 1)
	countNeedle(t, readRepoFile(t, "../workflow/jsonflow_plan.go"), "f.Dropped", 0)

	resp := readRepoFile(t, "handler/workflow_experience_flows.go")
	countNeedle(t, resp, `Put("flowThoughts"`, 0)
	countNeedle(t, resp, "flow.Stats.DroppedCount", 0)

	org := readRepoFile(t, "handler/workflow_experience_jsonflow.go")
	countNeedle(t, org, "不含模型推理过程", 1)
	countNeedle(t, org, "thoughts =", 0)
	countNeedle(t, org, "dropped  =", 0)

	ui := readSplitShard(t, expShard)
	countNeedle(t, ui, "d.flowThoughts", 0)
	countNeedle(t, ui, "d.flowDroppedCount", 0)
	countNeedle(t, ui, "不含模型推理过程", 1)
}

// 用户 2026-11-09 第二轮「最终答案这些也不要，能去的都去了」：
// jsonflow 只留生成必需字段。少钉一层，最终答复 / 统计 / 工具返回原文就会从
// 数据层、回包、整理提示词或界面文案里重新长回来。
func TestStatic_JSONFlowOnlyKeepsGenerationFields(t *testing.T) {
	flow := readRepoFile(t, "../workflow/jsonflow.go")
	// 数据层：允许出现的只有 version / taskText / steps(seq,kind,tool,args,params(key,origin))。
	for _, allowed := range []string{
		`json:"version"`, `json:"taskText"`, `json:"steps"`, `json:"seq"`,
		`json:"kind"`, `json:"tool,omitempty"`, `json:"args,omitempty"`,
		`json:"params,omitempty"`, `json:"key"`, `json:"origin"`,
	} {
		countNeedle(t, flow, allowed, 1)
	}
	for _, banned := range []string{
		`json:"finalAnswer"`, `json:"sourceRunId"`, `json:"tools"`, `json:"stats"`,
		`json:"label"`, `json:"round"`, `json:"text"`, `json:"result"`,
		`json:"hasModelData"`, `json:"value"`, `json:"reason"`,
		"JSONFlowStats", "f.Stats", "flowToolNames",
		"in.NodeRuns", "in.Rounds", "in.FinalAnswer", "in.SourceRunID", "in.ToolEvents",
	} {
		countNeedle(t, flow, banned, 0)
	}
	// 判定理由仍要供规则兜底拼 hint，但只能住在内部 ParamVerdict 里。
	countNeedle(t, flow, "type ParamVerdict struct {", 1)
	countNeedle(t, flow, "type JSONFlowParam struct {", 1)

	resp := readRepoFile(t, "handler/workflow_experience_flows.go")
	for _, banned := range []string{
		`Put("flowRounds"`, `Put("flowToolSteps"`, `Put("flowAIParams"`,
		`Put("flowFixedParams"`, `Put("flowEnvParams"`, "pair.Flow.Stats", "flow.Stats",
	} {
		countNeedle(t, resp, banned, 0)
	}
	countNeedle(t, resp, `flowEstimatedSmartTotal`, 1) // 两条流程的预计格数仍要给界面
	countNeedle(t, resp, "jsonFlowPreview", 1)         // 只读浏览窗仍挂最小生成集

	org := readRepoFile(t, "handler/workflow_experience_jsonflow.go")
	countNeedle(t, org, "taskText =", 1)
	for _, banned := range []string{"stats  =", "args 与 result", "与理由"} {
		countNeedle(t, org, banned, 0)
	}

	ui := readSplitShard(t, expShard)
	for _, banned := range []string{
		"d.flowRounds", "d.flowToolSteps", "d.flowAIParams",
		"d.flowFixedParams", "d.flowEnvParams",
	} {
		countNeedle(t, ui, banned, 0)
	}
}
