package handler

// 「一次提炼 → 两条独立工作流」的编排层回归（2026-11-08）。
//
// 数据层 / 执行层的单测管「怎么派生两条」，这里管「生成接口到底有没有把两条派出去、
// 界面读不读得到、模型走不通时还出不出两条」——这三件事断掉时接口仍然 200。

import (
	"strings"
	"testing"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

func jsonFlowBlueprintForHandler() *workflow.PipelineBlueprint {
	return &workflow.PipelineBlueprint{
		Steps: []workflow.PipelineStep{
			{Seq: 0, Kind: workflow.StepKindInput, Text: "打开百度搜索 muse"},
			{Seq: 1, Kind: workflow.StepKindTool, Tool: "run_terminal_cmd",
				Args: map[string]string{"command": "agent-browser open https://www.baidu.com"}},
			{Seq: 2, Kind: workflow.StepKindModel, Request: `{"messages":[]}`},
			{Seq: 3, Kind: workflow.StepKindOutput, Text: "搜到了"},
		},
		Cleanup: workflow.PipelineCleanup{ToolCalls: 1, ModelCalls: 1},
	}
}

func TestSmartFlowNameIsStableAndReadable(t *testing.T) {
	cases := map[string]string{
		"经验·周报导出":    "经验·周报导出·智能",
		"经验·周报导出·智能": "经验·周报导出·智能",
		"   ":        "已验证执行经验·智能",
	}
	for in, want := range cases {
		if got := smartFlowName(in); got != want {
			t.Fatalf("%q → %q，期望 %q", in, got, want)
		}
	}
}

// 生成回包只追加字段：两条流程的 id / 名字 / 整理者 / 拒绝原因都在，
// 智能流程没落库时给 cause，绝不给一个假 id。
// ⚠ 2026-11-09「能去的都去了」：纯统计字段（轮数 / 参数来源计数）一律不再回报。
func TestFlowPairResponseContract(t *testing.T) {
	bp := jsonFlowBlueprintForHandler()
	pair := &flowPair{
		Flow:     &workflow.JSONFlow{TaskText: "打开百度搜索 muse"},
		Plan:     &workflow.JSONFlowPlan{DroppedReasons: []string{"第 1 轮是空转"}},
		Recorded: bp, Smart: bp,
		OrganizeBy: "llm", Reason: "复核完毕", DroppedCount: 1,
		SmartParams: 2, SmartSteps: 1, Rejected: []string{"第 9 步不存在"},
	}
	o := flowPairResponse(jsonx.NewObject(), pair, nil, "智能流程蓝图为空")
	if o.Str("flowMode") != "paired" || o.Str("flowKind") != workflow.FlowKindRecorded ||
		o.Str("flowOrganizeBy") != "llm" || o.Str("flowReason") != "复核完毕" {
		t.Fatalf("回包头信息不对：%s", o.JSON())
	}
	for k, want := range map[string]int{
		"flowDroppedCount": 1,
		"flowSmartParams":  2, "flowSmartSteps": 1,
		"recordedSteps": 4, "smartStepsTotal": 4,
	} {
		if got := o.Int(k); got != want {
			t.Errorf("字段 %s = %d，期望 %d", k, got, want)
		}
	}
	// 2026-11-09：推理过程与纯统计都不再回报（这些不影响生成，只喂界面文案）。
	for _, k := range []string{"flowThoughts", "flowRounds", "flowToolSteps",
		"flowAIParams", "flowFixedParams", "flowEnvParams"} {
		if o.Has(k) {
			t.Fatalf("生成回包仍带着 %s：%s", k, o.JSON())
		}
	}
	if o.Str("smartWorkflowCause") != "智能流程蓝图为空" || o.Has("smartWorkflowId") {
		t.Fatalf("第二条没落库时该给 cause、不给 id：%s", o.JSON())
	}
	if o.Arr("flowRejected").Size() != 1 || o.Arr("flowDroppedReasons").Size() != 1 {
		t.Fatalf("拒绝原因 / 裁剪原因没带给界面：%s", o.JSON())
	}
	// 老调用方（没有 pair）仍走单条语义，不能被新字段带坏。
	if single := flowPairResponse(nil, nil, nil, ""); single.Str("flowMode") != "single" {
		t.Fatalf("无 pair 时应降级成 single：%s", single.JSON())
	}
}

// 预览只算不写：不调模型、不落库，把最小 jsonflow 与两条流程的预计格数算出来。
func TestFlowPairPreviewIsReadOnly(t *testing.T) {
	if o := flowPairPreview(jsonx.NewObject(), nil, nil); o.Str("flowMode") != "single" {
		t.Fatal("没有轨迹时预览该老实说 single")
	}
	bp := jsonFlowBlueprintForHandler()
	o := flowPairPreview(jsonx.NewObject(),
		&experienceEvidence{TaskText: "打开百度搜索 muse"}, bp)
	if o.Str("flowMode") != "paired" || o.Has("smartWorkflowId") {
		t.Fatalf("预览不许提前落第二条：%s", o.JSON())
	}
	if o.Int("flowEstimatedSmartTotal") < 3 {
		t.Fatalf("预览没算出两条流程预计格数：%s", o.JSON())
	}
	// 预览回包与 jsonFlowPreview 都不许再带推理过程 / 裁剪轮次 / 纯统计（用户 2026-11-09）。
	for _, k := range []string{"flowThoughts", "flowDroppedCount", "flowRounds",
		"flowToolSteps", "flowAIParams", "flowFixedParams", "flowEnvParams"} {
		if o.Has(k) {
			t.Fatalf("预览仍回报 %s：%s", k, o.JSON())
		}
	}
	cfg := o.Obj("jsonFlowPreview")
	if cfg.Int("version") != 1 || cfg.Str("taskText") != "打开百度搜索 muse" ||
		cfg.Arr("steps").Size() != len(bp.Steps) {
		t.Fatalf("jsonFlowPreview 结构不对：%s", cfg.JSON())
	}
	// 最小生成集：顶层只有 version / taskText / steps。
	for _, k := range []string{"thoughts", "dropped", "stats", "tools",
		"finalAnswer", "sourceRunId"} {
		if cfg.Has(k) {
			t.Fatalf("jsonFlowPreview 仍带着 %s：%s", k, cfg.JSON())
		}
	}
	if strings.Contains(cfg.JSON(), `"label"`) || strings.Contains(cfg.JSON(), `"result"`) ||
		strings.Contains(cfg.JSON(), `"reason"`) || strings.Contains(cfg.JSON(), `"text"`) {
		t.Fatalf("jsonFlowPreview 的步骤里仍带着解释性内容：%s", cfg.JSON())
	}
}

// 整理提示词只允许把「taskText + 调用序列 + 参数来源」当成输入字段。
func TestFlowOrganizerPromptHasNoReasoningFields(t *testing.T) {
	sys := flowOrganizerSystemPrompt()
	if !strings.Contains(sys, "不含模型推理过程") ||
		strings.Contains(sys, "thoughts =") || strings.Contains(sys, "dropped  =") {
		t.Fatalf("整理提示词仍把 thoughts/dropped 当输入字段：%s", sys)
	}
	for _, banned := range []string{"stats  =", "args 与 result", "与理由"} {
		if strings.Contains(sys, banned) {
			t.Fatalf("整理提示词仍在描述已移除的字段：%s", sys)
		}
	}
	user := flowOrganizerUserPrompt(&workflow.JSONFlow{TaskText: "任务",
		Steps: []workflow.JSONFlowStep{{Seq: 0, Kind: workflow.StepKindInput}}}, nil)
	for _, banned := range []string{`"thoughts"`, `"dropped"`, "reasoning_content",
		`"stats"`, `"finalAnswer"`, `"tools"`, `"label"`, `"result"`, `"reason"`, `"text"`} {
		if strings.Contains(user, banned) {
			t.Fatalf("喂给整理模型的 jsonflow 混进了 %s：%s", banned, user)
		}
	}
}

// 入口节点上那三格元数据是列表 / 编辑器区分两条流程的唯一出处，必须能 round-trip。
func TestAttachFlowMetaRoundTrips(t *testing.T) {
	g := workflow.WorkflowGraph{Nodes: []workflow.GraphNode{{ID: "n0"}}}
	pair := &flowPair{Flow: &workflow.JSONFlow{TaskText: "打开百度搜索 muse"},
		Plan: &workflow.JSONFlowPlan{GeneratedBy: workflow.FlowPlanByRules}}
	attachFlowMeta(&g, pair, workflow.FlowKindSmart)
	n := g.Nodes[0].Config
	if n[workflow.FlowKindConfigKey] != workflow.FlowKindSmart ||
		n[workflow.JSONFlowConfigKey] == nil || n[workflow.JSONFlowPlanConfigKey] == nil {
		t.Fatalf("三格元数据没挂全：%v", n)
	}
	kind, flow := flowMetaOf(g)
	if kind != workflow.FlowKindSmart || flow == nil || flow.TaskText != "打开百度搜索 muse" {
		t.Fatalf("flowMetaOf 读不回来：kind=%s flow=%+v", kind, flow)
	}
	if kind, _ := flowMetaOf(workflow.WorkflowGraph{}); kind != workflow.FlowKindRecorded {
		t.Fatal("老行没有这一格必须按录制式读")
	}
}

// AI 把流程删到跑不出产出时，兜底版只保留参数标注、一格不删，两条都可用。
func TestConservativeFlowPairKeepsEveryStep(t *testing.T) {
	bp := jsonFlowBlueprintForHandler()
	plan := &workflow.JSONFlowPlan{DropSeqs: []int{0, 1, 2, 3},
		SmartBySeq: map[int][]workflow.PipelineSmartParam{1: {{Key: "command"}}}}
	if _, _, err := workflow.ApplyFlowPlan(bp, plan); err == nil {
		t.Fatal("这份整理结论本该被拒，兜底分支就没有靶子了")
	}
	r, s := conservativeFlowPair(bp, plan)
	if len(r.Steps) != 4 || len(s.Steps) != 4 {
		t.Fatalf("兜底版必须一格不删：录制 %d / 智能 %d", len(r.Steps), len(s.Steps))
	}
	if len(r.Steps[1].Smart) != 0 || len(s.Steps[1].Smart) != 1 {
		t.Fatalf("只有智能式该带参数标注：%v / %v", r.Steps[1].Smart, s.Steps[1].Smart)
	}
	s.Steps[1].Args["command"] = "被改坏"
	if r.Steps[1].Args["command"] == "被改坏" || bp.Steps[1].Args["command"] == "被改坏" {
		t.Fatal("两条流程没深拷贝隔离")
	}
}

// 整理器：模型给出合法结论就用它，给不出就把病因带回界面（由上层退规则兜底）。
func TestFlowOrganizerReportsCauseInsteadOfPretending(t *testing.T) {
	bp := jsonFlowBlueprintForHandler()
	flow := &workflow.JSONFlow{TaskText: "打开百度搜索 muse"}
	stub := func(content string) experienceLoopChat {
		return func(*clientmodel.ChatRequest) (*clientmodel.ChatResponse, error) {
			return &clientmodel.ChatResponse{Content: content}, nil
		}
	}
	ok := (&flowOrganizer{chat: stub(`{"reason":"复核完毕","smart":[],"dropSeqs":[]}`)}).
		Organize(flow, bp)
	if ok.Plan == nil || ok.Plan.GeneratedBy != workflow.FlowPlanByLLM || ok.Cause != "" {
		t.Fatalf("合法结论没被采用：%+v", ok)
	}
	bad := (&flowOrganizer{chat: stub("DONE 123")}).Organize(flow, bp)
	if bad.Plan != nil || !strings.Contains(bad.Cause, "不合法") {
		t.Fatalf("解析失败该交回病因、绝不假装 AI 整理过：%+v", bad)
	}
	// nil receiver 装配不全时也要有两条流程可用：规则初判 + 如实病因。
	var x *WorkflowExperienceHandler
	out := x.organizeJSONFlow("w1", flow, bp)
	if out.Plan == nil || out.Plan.GeneratedBy != workflow.FlowPlanByRules || out.Cause == "" {
		t.Fatalf("装配不全时没退规则兜底：%+v", out)
	}
}
