package workflow

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

func pipeNodeRun(round int, typ, status, request, response string) *loopdao.LoopNodeRun {
	return &loopdao.LoopNodeRun{
		ID: "nr" + itoa(round) + typ, NodeID: "n_" + typ, NodeType: typ,
		Status: status, Round: round, StartedAt: int64(round*1000 + len(typ)),
		RequestJSON: request, ResponseJSON: response,
	}
}

func pipeToolResponse(name, args string) string {
	fn := jsonx.NewObject()
	fn.Put("name", name)
	fn.Put("arguments", args)
	c := jsonx.NewObject()
	c.Put("id", "call_" + name)
	c.Put("type", "function")
	c.Put("function", fn)
	a := jsonx.NewArray()
	a.Add(c)
	r := jsonx.NewObject()
	r.Put("content", "")
	r.Put("toolCalls", a)
	r.Put("finishReason", "tool_calls")
	return r.JSON()
}

func pipeTextResponse(text string) string {
	r := jsonx.NewObject()
	r.Put("content", text)
	r.Put("toolCalls", jsonx.NewArray())
	r.Put("finishReason", "stop")
	return r.JSON()
}

const pipeRequest = `{"model":"fake","messages":[{"role":"system","content":"你是助手"},{"role":"user","content":"请整理本周周报"}],"temperature":0.2}`

// 用户裁定的核心：模型「只决定调工具」的那几轮不许再调一次模型，工具调用按原参数固化；
// 只有最后产出文本的那一次模型调用保留。整条链线性、无回边、没有思考循环。
func TestBuildPipeline_DecisionRoundsAreOptimizedAway(t *testing.T) {
	in := TrajectoryInput{
		TaskText: "请整理本周周报", FinalAnswer: "周报已生成", SourceRunID: "lr-1",
		NodeRuns: []*loopdao.LoopNodeRun{
			pipeNodeRun(1, loopdao.LoopNodeStart, loopdao.LoopStatusDone, "", ""),
			pipeNodeRun(1, loopdao.LoopNodeModel, loopdao.LoopStatusDone, pipeRequest,
				pipeToolResponse("list_dir", `{"path":"."}`)),
			pipeNodeRun(1, loopdao.LoopNodeTools, loopdao.LoopStatusDone, "", ""),
			pipeNodeRun(2, loopdao.LoopNodeModel, loopdao.LoopStatusDone, pipeRequest,
				pipeToolResponse("read_file", `{"path":"a.md"}`)),
			pipeNodeRun(2, loopdao.LoopNodeTools, loopdao.LoopStatusDone, "", ""),
			pipeNodeRun(3, loopdao.LoopNodeModel, loopdao.LoopStatusDone, pipeRequest,
				pipeTextResponse("周报已生成")),
			pipeNodeRun(3, loopdao.LoopNodeEnd, loopdao.LoopStatusDone, "", ""),
		},
		ToolEvents: []PipelineToolEvent{
			{Name: "list_dir", Args: `{"path":"."}`, Output: "a.md\nb.md", OK: true},
			{Name: "read_file", Args: `{"path":"a.md"}`, Output: "# 周报素材", OK: true},
		},
	}
	bp, err := BuildPipeline(in)
	if err != nil {
		t.Fatalf("整理失败：%v", err)
	}
	kinds := []string{}
	for _, s := range bp.Steps {
		kinds = append(kinds, s.Kind)
	}
	want := "input,tool,tool,model,output"
	if strings.Join(kinds, ",") != want {
		t.Fatalf("步骤形状不对：%v，期望 %s", kinds, want)
	}
	if bp.Cleanup.ModelCalls != 1 {
		t.Fatalf("模型调用次数应为 1（只有最终产出那一轮），实得 %d", bp.Cleanup.ModelCalls)
	}
	if bp.Cleanup.ToolCalls != 2 {
		t.Fatalf("工具调用应为 2，实得 %d", bp.Cleanup.ToolCalls)
	}
	if bp.Cleanup.Dropped < 4 {
		t.Fatalf("两次决策轮 + start/end 至少省掉 4 轮，实得 %d", bp.Cleanup.Dropped)
	}
	if !strings.Contains(strings.Join(bp.Cleanup.Reasons, " "), "决策轮") {
		t.Fatalf("整理报告没点名「决策轮被优化掉」：%v", bp.Cleanup.Reasons)
	}
	if bp.Steps[1].Tool != "list_dir" || bp.Steps[1].Args["path"] != "." {
		t.Fatalf("第一枚工具的参数没固化：%+v", bp.Steps[1])
	}
	if bp.Steps[1].Result != "a.md\nb.md" || bp.Steps[2].Result != "# 周报素材" {
		t.Fatalf("工具结果没按 _tv 事件贴回：%+v / %+v", bp.Steps[1], bp.Steps[2])
	}
	if !strings.Contains(bp.Steps[3].Request, "你是助手") {
		t.Fatalf("模型步骤没带完整实发 request：%s", bp.Steps[3].Request)
	}
	for i, s := range bp.Steps {
		if s.Seq != i {
			t.Fatalf("步骤 seq 不连续：第 %d 步 seq=%d", i, s.Seq)
		}
	}
}

// 出错 / 空转 / 连续重试 / 不产生数据的节点，一律不进流水线。
func TestBuildPipeline_DropsErrorsLoopsAndRedundancy(t *testing.T) {
	in := TrajectoryInput{
		TaskText: "任务", FinalAnswer: "完成",
		Rounds: []PipelineRound{{Round: 4, LoopDetected: true}},
		NodeRuns: []*loopdao.LoopNodeRun{
			pipeNodeRun(1, loopdao.LoopNodeModel, loopdao.LoopStatusDone, pipeRequest,
				pipeToolResponse("list_dir", `{"path":"."}`)),
			pipeNodeRun(2, loopdao.LoopNodeModel, loopdao.LoopStatusError, pipeRequest,
				pipeToolResponse("bad_tool", `{}`)),
			pipeNodeRun(3, loopdao.LoopNodeModel, loopdao.LoopStatusDone, pipeRequest,
				pipeToolResponse("list_dir", `{"path":"."}`)),
			pipeNodeRun(4, loopdao.LoopNodeModel, loopdao.LoopStatusDone, pipeRequest,
				pipeToolResponse("spin", `{}`)),
			pipeNodeRun(5, loopdao.LoopNodeBranch, loopdao.LoopStatusDone, "", ""),
			pipeNodeRun(6, loopdao.LoopNodeModel, loopdao.LoopStatusDone, pipeRequest,
				pipeTextResponse("完成")),
		},
	}
	bp, err := BuildPipeline(in)
	if err != nil {
		t.Fatalf("整理失败：%v", err)
	}
	for _, s := range bp.Steps {
		if s.Tool == "bad_tool" || s.Tool == "spin" {
			t.Fatalf("出错轮 / 空转轮的工具混进了流水线：%+v", s)
		}
	}
	tools := 0
	for _, s := range bp.Steps {
		if s.Kind == StepKindTool {
			tools++
		}
	}
	if tools != 1 {
		t.Fatalf("连续重复的 list_dir 应只留 1 枚，实得 %d", tools)
	}
	if bp.Cleanup.Dropped < 4 {
		t.Fatalf("省掉的轮数不对：%d / %v", bp.Cleanup.Dropped, bp.Cleanup.Reasons)
	}
}

func TestBuildPipeline_EmptyTrajectoryIsAnError(t *testing.T) {
	_, err := BuildPipeline(TrajectoryInput{TaskText: "任务"})
	if err == nil || !strings.Contains(err.Error(), "没整理出任何可重放的调用") {
		t.Fatalf("空轨迹必须报错，不许生成一条什么也不做的流水线：%v", err)
	}
}

// 画布必须严格线性：一步一节点、seq 递增、绝不出现回到前面节点的回边。
func TestPipelineGraph_IsStrictlyLinear(t *testing.T) {
	bp := &PipelineBlueprint{Steps: []PipelineStep{
		{Seq: 0, Kind: StepKindInput, Label: "聊天录入", Text: "任务"},
		{Seq: 1, Kind: StepKindTool, Label: "list_dir", Tool: "list_dir"},
		{Seq: 2, Kind: StepKindModel, Label: "生成答复", Request: pipeRequest},
		{Seq: 3, Kind: StepKindOutput, Label: "上次的产出", Text: "完成"},
	}}
	g, err := PipelineGraph(bp, &ExperiencePlaybook{Title: "经验", Summary: "摘要"})
	if err != nil {
		t.Fatalf("构图失败：%v", err)
	}
	if len(g.Nodes) != 4 || len(g.Edges) != 3 {
		t.Fatalf("节点/边数不对：%d / %d", len(g.Nodes), len(g.Edges))
	}
	for i, e := range g.Edges {
		if e.From != g.Nodes[i].ID || e.To != g.Nodes[i+1].ID {
			t.Fatalf("第 %d 条边不是首尾相连：%+v", i, e)
		}
		// 回边 = 目标节点在源节点之前（含自环）。线性图里一条都不许有。
		for j := 0; j <= i; j++ {
			if e.To == g.Nodes[j].ID {
				t.Fatalf("第 %d 条边是回边：%+v", i, e)
			}
		}
	}
	if g.Nodes[0].Type != NodeInput {
		t.Fatalf("第 1 步必须是聊天录入节点，实得 %s", g.Nodes[0].Type)
	}
	if g.Nodes[0].Config[InputConfigKey] != "任务" {
		t.Fatalf("入口默认文本没写进录入节点：%v", g.Nodes[0].Config[InputConfigKey])
	}
	for i := 1; i < len(g.Nodes); i++ {
		if !strings.HasPrefix(g.Nodes[i].Type, PipelineTypePrefix) {
			t.Fatalf("第 %d 个节点不是流水线类型：%s", i, g.Nodes[i].Type)
		}
	}
}

func TestPipelineFromWorkflow_RoundTrip(t *testing.T) {
	bp := &PipelineBlueprint{
		Steps: []PipelineStep{
			{Seq: 0, Kind: StepKindInput, Label: "聊天录入", Text: "任务"},
			{Seq: 1, Kind: StepKindTool, Label: "list_dir", Tool: "list_dir", Args: map[string]string{"path": "."}},
			{Seq: 2, Kind: StepKindModel, Label: "生成答复", Request: pipeRequest},
			{Seq: 3, Kind: StepKindOutput, Label: "上次的产出", Text: "完成"},
		},
		Cleanup: PipelineCleanup{Dropped: 3, ModelCalls: 1, ToolCalls: 1},
	}
	g, err := PipelineGraph(bp, &ExperiencePlaybook{Title: "经验", Summary: "摘要"})
	if err != nil {
		t.Fatal(err)
	}
	wf := &Workflow{Graph: g}
	got, err := PipelineFromWorkflow(wf)
	if err != nil {
		t.Fatalf("往返读不出来：%v", err)
	}
	if got == nil || len(got.Steps) != 4 {
		t.Fatalf("往返步骤数不对：%v", got)
	}
	if got.Steps[1].Tool != "list_dir" || got.Steps[1].Args["path"] != "." {
		t.Fatalf("工具参数往返丢了：%+v", got.Steps[1])
	}
	if !strings.Contains(got.Steps[2].Request, "你是助手") {
		t.Fatalf("实发 request 往返丢了：%s", got.Steps[2].Request)
	}
	if got.Cleanup.Dropped != 3 {
		t.Fatalf("整理报告往返丢了：%+v", got.Cleanup)
	}
}

// 整体替换：新行是 pipeline，旧的 workloop 配置图行只能被认成 legacy，不再按图回放。
func TestWorkflowFormat_DistinguishesPipelineFromLegacy(t *testing.T) {
	pipe, _ := PipelineGraph(&PipelineBlueprint{Steps: []PipelineStep{
		{Seq: 0, Kind: StepKindInput, Text: "任务"},
		{Seq: 1, Kind: StepKindTool, Tool: "list_dir"},
	}}, &ExperiencePlaybook{Title: "t", Summary: "s"})
	if got := WorkflowFormat(&Workflow{Graph: pipe}); got != FormatPipeline {
		t.Fatalf("新生成的工作流应认成 pipeline，实得 %s", got)
	}
	legacy := WorkflowGraph{Nodes: []GraphNode{{ID: "n1", Type: "loop_model",
		Config: map[string]any{ReplayNodeConfigKey: map[string]any{"id": "n1"}}}}}
	if got := WorkflowFormat(&Workflow{Graph: legacy}); got != FormatLegacy {
		t.Fatalf("旧配置图行应认成 legacy，实得 %s", got)
	}
	if got := WorkflowFormat(&Workflow{Graph: WorkflowGraph{Nodes: []GraphNode{{ID: "a", Type: NodeStart}}}}); got != FormatGeneric {
		t.Fatalf("手建画布应认成 generic，实得 %s", got)
	}
}
