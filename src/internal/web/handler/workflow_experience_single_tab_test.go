package handler

// 「一次提炼只打开一个页面、并把打开 → 填词 → 点击走完」的生成链路回归（2026-11-09 现场）。
//
// 现场症状：点了提炼生成，浏览器冒出 4 个标签（1 个空白 + 2 个「填了 Java 没点搜索」
// + 1 个「只打开页面」），期望却是单页面上一条完整动作链。根因不在 function calling 的
// 并行调用（两条 agentloop 都串行、parallel_tool_calls=false），而是：
//   ① 提炼 agentloop 的 experience_verify_pipeline 允许模型反复**真跑**，与 create 的
//      verifyAndHeal 互不共享状态，一次生成最多真跑 5 遍完整浏览器流程；
//   ② 轨迹里固化的 fill && click 是一格复合命令，前一条失败就 && 短路，点击永远没执行；
//   ③ 每轮试跑都从 seq=0 的 open 重放，冷启动又造新 page，标签越攒越多。
//
// 这里钉住三件修好的事：提炼阶段 verify 零副作用、复合动作逐格拆开、生成链路只剩一处真跑。

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// TestRefineToolset_VerifyNeverRunsThePipeline 模型在提炼循环里调 verify 工具，
// 拿到的必须是静态自检结论，绝不能触发一次真试跑（那会再开一轮浏览器）。
func TestRefineToolset_VerifyNeverRunsThePipeline(t *testing.T) {
	trials := 0
	x := &WorkflowExperienceHandler{
		verifyRun: func(*workflow.Workflow, string) (string, string) {
			trials++
			return workflow.RunOK, "不该被调到"
		},
	}
	specs, invoke := x.refineToolset("w1", "s1")
	if specs.Size() != 4 {
		t.Fatalf("提炼循环仍该开放四枚 experience_* 工具，实得 %d", specs.Size())
	}
	specText := specs.JSON()
	if !strings.Contains(specText, "不执行任何浏览器") ||
		strings.Contains(specText, "有真实副作用") {
		t.Fatalf("verify 工具对模型可见的描述没换成静态自检：%s", clipSingleTabTest(specText, 400))
	}

	steps := []workflow.PipelineStep{
		{Seq: 0, Kind: workflow.StepKindInput, Text: "打开51job搜索java相关工作"},
		{Seq: 1, Kind: workflow.StepKindTool, Tool: "run_terminal_cmd", Label: "填词并搜索",
			Args: map[string]string{"command": `agent-browser --session job51 fill @e218 "Java" && ` +
				`agent-browser --session job51 click @e187`}},
		{Seq: 2, Kind: workflow.StepKindOutput, Text: "第 1 页 Java 职位"},
	}
	raw, err := json.Marshal(steps)
	if err != nil {
		t.Fatal(err)
	}
	out, err := invoke("experience_verify_pipeline", jsonx.NewObject().
		Put("workerId", "w1").Put("steps", string(raw)))
	if err != nil {
		t.Fatalf("静态自检不该报错：%v", err)
	}
	if trials != 0 {
		t.Fatalf("提炼阶段的 verify 竟然真跑了流水线（%d 次），会重复开页面", trials)
	}
	// jsonx 走 encoding/json，&& 会被写成 \u0026\u0026，这里按文案判而不是按原文判。
	for _, want := range []string{`"staticCheck":true`, "串了多条命令", "@eNNN", "本次没有执行任何工具"} {
		if !strings.Contains(out, want) {
			t.Fatalf("静态自检回包缺 %q：%s", want, out)
		}
	}
	// 全局注册的那枚工具描述保持「真试跑」语义：管理工具面板 /api/tools/execute 仍要用它。
	var globalDesc string
	for _, tool := range x.ExperienceTools() {
		if tool.Name() == "experience_verify_pipeline" {
			globalDesc = tool.Description()
		}
	}
	if !strings.Contains(globalDesc, "有真实副作用") {
		t.Fatalf("全局 verify 工具被误改成只读：%s", globalDesc)
	}
}

func clipSingleTabTest(s string, n int) string {
	if len(s) < n {
		return s
	}
	return s[:n]
}

// TestSplitCompoundActionSteps_FillAndClickBecomeSeparateSteps 复合命令必须拆成
// 逐格单条：前一条失败不再短路掉点击，每格也能被开页去重钩子单独接管。
func TestSplitCompoundActionSteps_FillAndClickBecomeSeparateSteps(t *testing.T) {
	steps := []workflow.PipelineStep{
		{Seq: 0, Kind: workflow.StepKindInput, Text: "打开51job搜索java相关工作"},
		{Seq: 1, Kind: workflow.StepKindTool, Label: "填词并搜索", Tool: "run_terminal_cmd",
			Args: map[string]string{"command": `agent-browser --session job51 fill @e218 "Java" && ` +
				`agent-browser --session job51 click @e187`},
			Result: "第 1 页 20 条 Java 职位"},
		{Seq: 2, Kind: workflow.StepKindOutput, Text: "产出核对"},
	}
	next, notes := splitCompoundActionSteps(steps)
	if len(next) != 4 || len(notes) != 1 {
		t.Fatalf("一格两条命令该拆成两格：steps=%d notes=%v", len(next), notes)
	}
	for i, s := range next {
		if s.Seq != i {
			t.Fatalf("拆完 seq 没重排：%d → %d", i, s.Seq)
		}
	}
	fillCmd, clickCmd := next[1].Args["command"], next[2].Args["command"]
	if !strings.Contains(fillCmd, "fill") || strings.Contains(fillCmd, "click") ||
		!strings.Contains(clickCmd, "click") || strings.Contains(clickCmd, "fill") {
		t.Fatalf("fill / click 没各自独占一格：%q / %q", fillCmd, clickCmd)
	}
	if strings.Contains(fillCmd, "&&") || strings.Contains(clickCmd, "&&") {
		t.Fatalf("拆完还留着 && 串联：%q / %q", fillCmd, clickCmd)
	}
	if next[1].Result != "" || next[2].Result != "第 1 页 20 条 Java 职位" {
		t.Fatalf("一次调用的返回只该留在最后一格：%q / %q", next[1].Result, next[2].Result)
	}
	// 普通 shell 串联不许被误拆（不是 agent-browser 动作命令）。
	plain := []workflow.PipelineStep{
		{Seq: 0, Kind: workflow.StepKindInput, Text: "x"},
		{Seq: 1, Kind: workflow.StepKindTool, Tool: "run_terminal_cmd",
			Args: map[string]string{"command": "npm install && npm run build"}},
		{Seq: 2, Kind: workflow.StepKindOutput, Text: "done"},
	}
	if untouched, n := splitCompoundActionSteps(plain); len(untouched) != 3 || len(n) != 0 {
		t.Fatalf("普通 shell 串联被误拆：steps=%d notes=%v", len(untouched), n)
	}
	// 幂等：拆过一次的第二轮归一不该再裂一次。
	again, againNotes := splitCompoundActionSteps(next)
	if len(again) != 4 || len(againNotes) != 0 {
		t.Fatalf("拆分不幂等：steps=%d notes=%v", len(again), againNotes)
	}
}

// TestNormalizeExperienceSteps_SplitsThenRelocatesBothActions 生成前那一轮归一里，
// 拆格与语义定位要一起生效：fill 格、click 格都换成可重放的 find 写法。
func TestNormalizeExperienceSteps_SplitsThenRelocatesBothActions(t *testing.T) {
	norm, notes := normalizeExperienceSteps(refStepsForTest())
	joined := strings.Join(notes, " / ")
	if !strings.Contains(joined, "拆成逐格单条") || !strings.Contains(joined, "可重放的语义定位") {
		t.Fatalf("拆格或语义定位没记进验证账：%s", joined)
	}
	var fillCmd, clickCmd string
	for _, s := range norm {
		if s.Kind != workflow.StepKindTool {
			continue
		}
		cmd := s.Args["command"]
		if strings.Contains(cmd, "fill") {
			fillCmd = cmd
		}
		if strings.Contains(cmd, "click") {
			clickCmd = cmd
		}
	}
	if !strings.Contains(fillCmd, "find role textbox") || !strings.Contains(fillCmd, `"Java"`) {
		t.Fatalf("填词格没换成语义定位或丢了关键词：%q", fillCmd)
	}
	if !strings.Contains(clickCmd, `find text "搜索" click`) {
		t.Fatalf("点击格没换成语义定位：%q", clickCmd)
	}
	if strings.Contains(fillCmd, "&&") || strings.Contains(clickCmd, "&&") {
		t.Fatalf("归一后仍有复合命令：%q / %q", fillCmd, clickCmd)
	}
	if norm[0].Kind != workflow.StepKindInput ||
		norm[len(norm)-1].Kind != workflow.StepKindOutput {
		t.Fatal("归一破坏了线性画布的入口 / 产出格")
	}
}
