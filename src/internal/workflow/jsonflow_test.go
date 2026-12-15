package workflow

// jsonflow 回归（2026-11-08 建立；2026-11-09 两轮瘦身「推理过程不要」「能去的都去了」）。
//
// 这里钉住三件不能回退的事：
//  1. **最小生成集**：jsonflow 只允许 version / taskText / steps[seq,kind,tool,args,
//     params(key,origin)]。轨迹里就算有 reasoning_content / 决策 tool_calls / 失败轮 /
//     空转轮 / 最终答复 / 工具返回原文，也一格都不许进 jsonflow；
//  2. 每枚工具参数都要带确定性来源初判，环境绑定值绝不能被标成「换任务由 AI 重写」；
//  3. AI 整理结论不许删真实动作、不许编造参数名，两条流程必须互相隔离、互不污染。

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

func jfBlueprint() *PipelineBlueprint {
	return &PipelineBlueprint{
		Steps: []PipelineStep{
			{Seq: 0, Kind: StepKindInput, Label: "聊天录入", Text: "打开百度搜索 muse"},
			{Seq: 1, Kind: StepKindTool, Label: "打开站点", Tool: "run_terminal_cmd",
				Args: map[string]string{"command": "agent-browser open https://www.baidu.com", "cwd": "/home/u/muse"}},
			{Seq: 2, Kind: StepKindTool, Label: "探一下环境", Tool: "run_terminal_cmd",
				Args: map[string]string{"command": "pwd"}},
			{Seq: 3, Kind: StepKindTool, Label: "填搜索词", Tool: "run_terminal_cmd",
				Args: map[string]string{"command": "agent-browser fill @e1 muse", "session": "s-1"}},
			{Seq: 4, Kind: StepKindModel, Label: "生成答复", Request: pipeRequest, Response: pipeTextResponse("已搜到 muse")},
			{Seq: 5, Kind: StepKindOutput, Label: "上次的产出", Text: "已搜到 muse"},
		},
		Cleanup: PipelineCleanup{ToolCalls: 3, ModelCalls: 1, Dropped: 3,
			Reasons: []string{"第 1 轮是决策轮，已优化掉"}},
	}
}

func jfDecisionResponse() string {
	fn := jsonx.NewObject()
	fn.Put("name", "run_terminal_cmd")
	fn.Put("arguments", `{"command":"agent-browser open https://www.baidu.com"}`)
	c := jsonx.NewObject()
	c.Put("id", "call_1")
	c.Put("type", "function")
	c.Put("function", fn)
	a := jsonx.NewArray()
	a.Add(c)
	r := jsonx.NewObject()
	r.Put("reasoning_content", "用户要打开百度，先决定调浏览器命令")
	r.Put("content", "")
	r.Put("toolCalls", a)
	return r.JSON()
}

func jfTrajectory() TrajectoryInput {
	failed := pipeNodeRun(3, loopdao.LoopNodeModel, "error", "", "")
	failed.ErrorMsg = "本轮工具超时，已重试"
	return TrajectoryInput{
		TaskText: "打开百度搜索 muse", FinalAnswer: "已搜到 muse", SourceRunID: "lr-jf",
		NodeRuns: []*loopdao.LoopNodeRun{
			pipeNodeRun(1, loopdao.LoopNodeModel, loopdao.LoopStatusDone, pipeRequest, jfDecisionResponse()),
			pipeNodeRun(1, loopdao.LoopNodeTools, loopdao.LoopStatusDone, "", ""),
			pipeNodeRun(2, loopdao.LoopNodeModel, loopdao.LoopStatusDone, pipeRequest, pipeTextResponse("再确认一次")),
			failed,
			pipeNodeRun(4, loopdao.LoopNodeModel, loopdao.LoopStatusDone, pipeRequest, pipeTextResponse("已搜到 muse")),
		},
		Rounds: []PipelineRound{{Round: 1}, {Round: 2, LoopDetected: true}, {Round: 3}, {Round: 4}},
		ToolEvents: []PipelineToolEvent{
			{Name: "run_terminal_cmd", Args: `{"command":"agent-browser open https://www.baidu.com"}`, Output: "ok", OK: true},
		},
	}
}

// 只留生成必需字段：jfTrajectory() 里故意放了 reasoning_content、决策 tool_calls、
// 失败轮、空转轮、最终答复与来源 run id，这里逐个确认它们**一格都没进** jsonflow。
func TestBuildJSONFlow_OnlyKeepsGenerationFields(t *testing.T) {
	bp := jfBlueprint()
	f := BuildJSONFlow(jfTrajectory(), bp)
	if f.Version != 1 || f.TaskText != "打开百度搜索 muse" {
		t.Fatalf("抬头字段不对：%+v", f)
	}
	if len(f.Steps) != len(bp.Steps) {
		t.Fatalf("jsonflow 步骤必须与流水线骨架一一对应：%d vs %d", len(f.Steps), len(bp.Steps))
	}
	for i, s := range f.Steps {
		if s.Seq != bp.Steps[i].Seq || s.Kind != bp.Steps[i].Kind {
			t.Fatalf("第 %d 格与流水线错位：%+v vs %+v", i, s, bp.Steps[i])
		}
		if s.Tool != bp.Steps[i].Tool {
			t.Fatalf("第 %d 格丢了工具名", i)
		}
		if bp.Steps[i].Kind == StepKindTool {
			if len(s.Args) != len(bp.Steps[i].Args) {
				t.Fatalf("第 %d 格丢了确切参数：%+v", i, s.Args)
			}
			if len(s.Params) != len(bp.Steps[i].Args) {
				t.Fatalf("第 %d 格没逐枚带参数来源：%+v", i, s.Params)
			}
			for _, p := range s.Params {
				if p.Key == "" || p.Origin == "" {
					t.Fatalf("参数来源形状不对：%+v", p)
				}
			}
		}
	}
	raw := JSONFlowJSON(f)
	for _, banned := range []string{
		`"thoughts"`, `"dropped"`, `"droppedCount"`, `"finalAnswer"`, `"sourceRunId"`,
		`"tools"`, `"stats"`, `"label"`, `"round"`, `"text"`, `"result"`, `"hasModelData"`,
		`"value"`, `"reason"`,
		"reasoning_content", "用户要打开百度，先决定调浏览器命令",
		"本轮工具超时，已重试", "第 1 轮是决策轮", "loop_detected",
		"已搜到 muse", "lr-jf", "聊天录入",
	} {
		if strings.Contains(raw, banned) {
			t.Fatalf("jsonflow 混进了不该带的字段/内容 %q：%s", banned, raw)
		}
	}
	if !strings.Contains(raw, `"origin":"ai"`) || !strings.Contains(raw, `"origin":"env"`) {
		t.Fatal("jsonflow 原文里没有参数来源")
	}
	// 落画布的那份必须与原文同口径：顶层只有三格，步骤里只有五个键。
	cfg := FlowConfig(f)
	if len(cfg) != 3 {
		t.Fatalf("jsonflow 顶层多了字段：%v", cfg)
	}
	for _, k := range []string{"version", "taskText", "steps"} {
		if _, ok := cfg[k]; !ok {
			t.Fatalf("FlowConfig 少了必需字段 %s", k)
		}
	}
	steps, _ := cfg["steps"].([]any)
	if len(steps) != len(bp.Steps) {
		t.Fatalf("FlowConfig 步骤数与骨架不符：%d", len(steps))
	}
	for _, rawStep := range steps {
		m, ok := rawStep.(map[string]any)
		if !ok {
			t.Fatalf("步骤不是对象：%v", rawStep)
		}
		for k := range m {
			switch k {
			case "seq", "kind", "tool", "args", "params":
			default:
				t.Fatalf("步骤里混进了非生成字段 %q：%v", k, m)
			}
		}
		if ps, ok := m["params"].([]any); ok {
			for _, rp := range ps {
				pm := rp.(map[string]any)
				for k := range pm {
					if k != "key" && k != "origin" {
						t.Fatalf("参数里混进了非生成字段 %q：%v", k, pm)
					}
				}
			}
		}
	}
}

// 只剩最小生成集后，紧凑版就是整份原文，步骤与参数一格不少。
func TestJSONFlowSummary_KeepsFullStructure(t *testing.T) {
	f := &JSONFlow{TaskText: "任务",
		Steps: []JSONFlowStep{{Seq: 0, Kind: StepKindInput},
			{Seq: 1, Kind: StepKindTool, Tool: "x",
				Args: map[string]string{"command": "agent-browser open https://www.baidu.com"}}},
	}
	var got struct {
		Steps []JSONFlowStep `json:"steps"`
	}
	if err := json.Unmarshal([]byte(JSONFlowSummary(f)), &got); err != nil {
		t.Fatalf("紧凑版不是合法 JSON：%v", err)
	}
	if len(got.Steps) != 2 || got.Steps[1].Seq != 1 || got.Steps[1].Args["command"] == "" {
		t.Fatalf("紧凑版动了步骤或参数：%+v", got.Steps)
	}
	if JSONFlowSummary(f) != JSONFlowJSON(f) {
		t.Fatal("紧凑版不该再截短任何字段")
	}
	if JSONFlowJSON(nil) != "{}" || JSONFlowSummary(nil) != "{}" || len(FlowConfig(nil)) != 0 {
		t.Fatal("nil 入参必须安全降级")
	}
}

// 参数来源初判：动作命令＝AI；路径/会话＝环境；语法骨架＝固定。
func TestClassifyParams_ActionFidelity(t *testing.T) {
	args := map[string]string{
		"command":  "agent-browser open https://www.baidu.com",
		"cwd":      "/home/u/muse",
		"session":  "s-1",
		"selector": "#kw",
		"path":     "/home/u/muse",
	}
	got := map[string]string{}
	for _, p := range ClassifyParams("打开百度搜索 muse", "run_terminal_cmd", args) {
		got[p.Key] = p.Origin
		if p.Value == "" {
			t.Fatalf("参数 %q 的值丢了", p.Key)
		}
	}
	for key, want := range map[string]string{
		"command": ParamOriginAI, "cwd": ParamOriginEnv, "session": ParamOriginEnv,
		"selector": ParamOriginFixed, "path": ParamOriginEnv,
	} {
		if got[key] != want {
			t.Fatalf("参数 %q 判成 %q，期望 %q（全部：%v）", key, got[key], want, got)
		}
	}
	// 值里带任务关键词，但键是环境绑定 → 仍不能被当成可重写参数。
	for _, p := range ClassifyParams("查 muse", "read_file", map[string]string{"path": "/tmp/muse/a.md"}) {
		if p.Origin != ParamOriginEnv {
			t.Fatalf("环境绑定参数被误标：%+v", p)
		}
	}
}

// 模型常把 seq 写成字符串、把数组写成单值、给 JSON 套 markdown 围栏。
func TestParseFlowPlan_AcceptsLooseModelJSON(t *testing.T) {
	raw := "整理结论如下：\n```json\n" +
		`{"reason":"去掉一次探目录","smart":{"seq":"3","params":{"key":"command","hint":"按新任务重写搜索词"}},` +
		`"dropSeqs":"2","droppedReasons":"第 2 轮只是探环境"}` + "\n```"
	p, err := ParseFlowPlan(raw)
	if err != nil {
		t.Fatalf("宽松形状应能解析：%v", err)
	}
	if p.GeneratedBy != FlowPlanByLLM || p.Reason != "去掉一次探目录" {
		t.Fatalf("抬头不对：%+v", p)
	}
	if len(p.DropSeqs) != 1 || p.DropSeqs[0] != 2 {
		t.Fatalf("dropSeqs 没宽松解析：%v", p.DropSeqs)
	}
	if len(p.SmartBySeq[3]) != 1 || p.SmartBySeq[3][0].Key != "command" {
		t.Fatalf("smart 没宽松解析：%v", p.SmartBySeq)
	}
	if len(p.DroppedReasons) != 1 {
		t.Fatalf("droppedReasons 丢了：%v", p.DroppedReasons)
	}
	for _, bad := range []string{"", "没有 JSON", "{oops"} {
		if _, err := ParseFlowPlan(bad); err == nil {
			t.Fatalf("%q 应解析失败并交回规则兜底", bad)
		}
	}
}

// 动作保真红线：入口/产出/模型格与真实 UI 动作格一律不许被 AI 删掉；
// 不存在的参数名、模型格上的智能声明一律拒掉，但其余可用结论要留下。
func TestValidateFlowPlan_RejectsUnsafeDropsAndInventedKeys(t *testing.T) {
	bp := jfBlueprint()
	p := &JSONFlowPlan{Version: 1,
		SmartBySeq: map[int][]PipelineSmartParam{
			0: {{Key: "text"}},                      // 入口格不是工具格
			1: {{Key: "不存在的键"}},                     // 编造参数名
			3: {{Key: "command"}, {Key: "command"}}, // 重复声明只留一枚
		},
		DropSeqs: []int{0, 1, 2, 3, 4, 5, 99},
	}
	rejected := ValidateFlowPlan(p, bp)
	if len(rejected) < 6 {
		t.Fatalf("越界结论没被逐条挡掉：%v", rejected)
	}
	if len(p.DropSeqs) != 1 || p.DropSeqs[0] != 2 {
		t.Fatalf("只有一次性探环境的第 2 格可删，实得 %v", p.DropSeqs)
	}
	if len(p.SmartBySeq) != 1 || len(p.SmartBySeq[3]) != 1 {
		t.Fatalf("智能声明应只留第 3 格一枚：%v", p.SmartBySeq)
	}
	if p.SmartBySeq[3][0].Original != "agent-browser fill @e1 muse" ||
		p.SmartBySeq[3][0].Hint == "" {
		t.Fatalf("没给模型补录制原值与提示：%+v", p.SmartBySeq[3][0])
	}
	if len(rejected) > 0 && !strings.Contains(strings.Join(rejected, " "), "动作保真") {
		t.Fatalf("拒绝真实动作时没点名红线：%v", rejected)
	}
}

// 规则兜底：参数来源取确定初判、只删一次性环境探测，真实动作一格不动。
func TestRuleJSONFlowPlan_OnlyDropsProbeSteps(t *testing.T) {
	bp := jfBlueprint()
	f := BuildJSONFlow(jfTrajectory(), bp)
	p := RuleJSONFlowPlan(f, bp)
	if p.GeneratedBy != FlowPlanByRules || p.Reason == "" {
		t.Fatalf("规则兜底必须自报家门与理由：%+v", p)
	}
	if len(p.DropSeqs) != 1 || p.DropSeqs[0] != 2 {
		t.Fatalf("只该删掉 pwd 那一格：%v", p.DropSeqs)
	}
	for _, seq := range []int{1, 3} {
		if len(p.SmartBySeq[seq]) == 0 {
			t.Fatalf("第 %d 格的动作命令应标成运行时由 AI 生成：%v", seq, p.SmartBySeq)
		}
	}
	// 删步原因只来自整理结论自己判出的 DropSeqs，不再抄轨迹里的推理/裁剪轮次。
	if len(p.DroppedReasons) != 1 || !strings.Contains(p.DroppedReasons[0], "第 2 步") {
		t.Fatalf("删步原因没按 seq 生成：%v", p.DroppedReasons)
	}
	if strings.Contains(strings.Join(p.DroppedReasons, " "), "第 1 轮是决策轮") {
		t.Fatal("删步原因里混进了已移除的轨迹裁剪记录")
	}
}

// 一次整理派生两条独立流程：录制式参数一字不改且无 Smart；智能式删冗余、重排 Seq、
// 智能参数仍贴在原来那一格；两份深拷贝，改一份不污染另一份。
func TestApplyFlowPlan_ProducesTwoIndependentFlows(t *testing.T) {
	bp := jfBlueprint()
	p := &JSONFlowPlan{Version: 1, GeneratedBy: FlowPlanByLLM,
		DropSeqs: []int{2},
		SmartBySeq: map[int][]PipelineSmartParam{
			3: {{Key: "command", Hint: "按新任务重写搜索词"}},
		},
	}
	if rejected := ValidateFlowPlan(p, bp); len(rejected) != 0 {
		t.Fatalf("这份合法整理结论不该被拒：%v", rejected)
	}
	recorded, smart, err := ApplyFlowPlan(bp, p)
	if err != nil {
		t.Fatalf("派生失败：%v", err)
	}
	if len(recorded.Steps) != 6 || len(smart.Steps) != 5 {
		t.Fatalf("两条流程格数不对：录制 %d / 智能 %d", len(recorded.Steps), len(smart.Steps))
	}
	for i, s := range recorded.Steps {
		if len(s.Smart) != 0 {
			t.Fatalf("录制式第 %d 格混进了智能参数", i)
		}
		if s.Seq != i {
			t.Fatalf("录制式 Seq 被改了：%d", s.Seq)
		}
	}
	if recorded.Cleanup.ToolCalls != 3 || smart.Cleanup.ToolCalls != 2 {
		t.Fatalf("两份整理报告要各算各的工具数：%d / %d",
			recorded.Cleanup.ToolCalls, smart.Cleanup.ToolCalls)
	}
	for i, s := range smart.Steps {
		if s.Seq != i {
			t.Fatalf("智能式删格后 Seq 没重排：%d 位置上是 %d", i, s.Seq)
		}
	}
	if smart.Steps[0].Kind != StepKindInput || smart.Steps[4].Kind != StepKindOutput {
		t.Fatal("删格把入口/产出弄丢了")
	}
	if smart.Steps[2].Tool != "run_terminal_cmd" || len(smart.Steps[2].Smart) != 1 {
		t.Fatalf("智能参数没贴回原格（原 seq3 → 新 seq2）：%+v", smart.Steps[2])
	}
	if smart.Steps[2].Smart[0].Original != "agent-browser fill @e1 muse" {
		t.Fatalf("没补录制原值：%+v", smart.Steps[2].Smart[0])
	}
	// 深拷贝：任何一份的 args / Smart 被改动，另一份与源骨架都不许跟着变。
	smart.Steps[2].Args["command"] = "被改坏的命令"
	smart.Steps[2].Smart[0].Key = "被改坏的键"
	if recorded.Steps[3].Args["command"] != "agent-browser fill @e1 muse" ||
		bp.Steps[3].Args["command"] != "agent-browser fill @e1 muse" {
		t.Fatal("改智能流程污染了录制式或源骨架")
	}
	if len(recorded.Steps[3].Smart) != 0 || len(bp.Steps[3].Smart) != 0 {
		t.Fatal("智能参数漏进了录制式或源骨架")
	}
	// 整理结论把流程删到跑不出产出时必须拒，而不是落一条空壳。
	_, _, err = ApplyFlowPlan(bp, &JSONFlowPlan{DropSeqs: []int{1, 2, 3, 4, 5}})
	if err == nil || !strings.Contains(err.Error(), "拒绝生成") {
		t.Fatalf("删过头应拒绝：%v", err)
	}
	if _, _, err := ApplyFlowPlan(nil, p); err == nil {
		t.Fatal("空骨架应拒绝")
	}
}
