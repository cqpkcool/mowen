package handler

// 「一次性浏览器 ref」回归（2026-11-08 现场：生成前试跑 3 次都死在 Unknown ref: e218，
// 工作流没落库）。钉住四件容易悄悄退化的事：
//   ① 定位必须换成可重放的语义写法，且依据只取轨迹里真实返回过的快照行；
//   ② 动作格与原始填充数据一字不改（fill "Java" / click 搜索都要还在）；
//   ③ 换不成时不许瞎猜，也不许靠删工具格「跑通」；
//   ④ 带 [ref=eNNN] 的正常产出不能被误判成定位失效。

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/workflow"
)

const snapshotForRefTest = "$ agent-browser --session job51 snapshot -i -c\n" +
	"(cwd=D:\\work, exit=0, 173ms)\n" +
	"- link \"典范雇主\" [ref=e213]\n" +
	"- textbox \"请输入公司/职位\" [ref=e218]\n" +
	"- generic \"搜索\" [ref=e187] clickable [cursor:pointer]\n" +
	"- generic \"外贸\" [ref=e188] clickable [cursor:pointer]\n"

func refStepsForTest() []workflow.PipelineStep {
	return []workflow.PipelineStep{
		{Seq: 0, Kind: workflow.StepKindInput, Label: "聊天录入", Text: "打开51job搜索java相关工作"},
		{Seq: 1, Kind: workflow.StepKindTool, Label: "打开站点", Tool: "run_terminal_cmd",
			Args: map[string]string{"command": "agent-browser --session job51 open https://www.51job.com/"}},
		{Seq: 2, Kind: workflow.StepKindTool, Label: "快照首页", Tool: "run_terminal_cmd",
			Args:   map[string]string{"command": "agent-browser --session job51 snapshot -i -c"},
			Result: snapshotForRefTest},
		{Seq: 3, Kind: workflow.StepKindTool, Label: "填词并搜索", Tool: "run_terminal_cmd",
			Args: map[string]string{"command": "agent-browser --session job51 fill @e218 \"Java\" && " +
				"agent-browser --session job51 click @e187"}},
		{Seq: 4, Kind: workflow.StepKindOutput, Label: "上次的产出", Text: "第 1 页 20 条 Java 职位"},
	}
}

func TestRelocateExperienceRefs_KeepsSearchActionReplayable(t *testing.T) {
	steps := refStepsForTest()
	next, notes := relocateExperienceRefs(steps)
	if len(next) == 0 || len(notes) == 0 {
		t.Fatalf("应按快照把 ref 换成语义定位：next=%d notes=%v", len(next), notes)
	}
	cmd := next[3].Args["command"]
	for _, want := range []string{
		`find role textbox fill "Java" --name "请输入公司/职位"`,
		`find text "搜索" click`,
		"--session job51",
		" && ",
	} {
		if !strings.Contains(cmd, want) {
			t.Fatalf("替换后的命令缺 %q：%s", want, cmd)
		}
	}
	if strings.Contains(cmd, "@e218") || strings.Contains(cmd, "@e187") {
		t.Fatalf("一次性 ref 还在命令里：%s", cmd)
	}
	if !isCriticalActionStep(next[3]) {
		t.Fatalf("换定位后这一格不再被认成用户动作格：%s", cmd)
	}
	// 幂等：第二轮归一不该再动这份命令。
	if again, _ := relocateExperienceRefs(next); len(again) != 0 {
		t.Fatalf("语义化不是幂等的，第二轮又改了一次：%+v", again)
	}
	// 不许就地污染入参（args 是 map，浅拷贝会让调用方拿到半改状态）。
	if strings.Contains(steps[3].Args["command"], "find role") {
		t.Fatalf("入参的 args 被就地改写了：%s", steps[3].Args["command"])
	}
	for i, s := range next {
		if s.Seq != i {
			t.Fatalf("重定位后 seq 没重排：%d 步 seq=%d", i, s.Seq)
		}
	}
}

func TestRelocateExperienceRefs_NoSnapshotEvidenceLeavesCommandAlone(t *testing.T) {
	steps := refStepsForTest()
	steps[2].Result = "" // 上次快照输出没贴回来 ⇒ 没有可核对的 role/名称
	next, notes := relocateExperienceRefs(steps)
	if len(next) != 0 || len(notes) != 0 {
		t.Fatalf("没有快照依据时不许瞎猜选择器：next=%d notes=%v", len(next), notes)
	}
	if strings.Contains(steps[3].Args["command"], "find ") {
		t.Fatalf("没有依据却改写了命令：%s", steps[3].Args["command"])
	}
}

func TestIsRefStaleCause_OnlyMatchesRealLocatorErrors(t *testing.T) {
	cases := map[string]bool{
		"第 16 步工具「run_terminal_cmd」失败：命令没有成功执行（exit=1）：✗ Unknown ref: e218": true,
		"✗ Element not found: @e218": true,
		"找不到元素 @e187":                true,
		// 试跑摘要里会原样带本轮 snapshot 产出，不能因为出现 ref=e 就误判。
		"本轮产出：- generic \"全国[切换]\" [ref=e988] clickable [cursor:pointer]": false,
		"第 3 步工具「list_dir」失败：路径越权":                                        false,
		"第 2 步工具失败：命令被沙箱拒绝":                                               false,
	}
	for cause, want := range cases {
		if got := isRefStaleCause(cause); got != want {
			t.Fatalf("病因判定错 %q：got=%v want=%v", cause, got, want)
		}
	}
}

func TestDeterministicFix_RefStaleRelocatesInsteadOfDroppingTools(t *testing.T) {
	cause := "第 4 步工具「run_terminal_cmd」失败：命令没有成功执行（exit=1）：✗ Unknown ref: e218"
	next, note := deterministicFix(refStepsForTest(), cause)
	if len(next) != 5 {
		t.Fatalf("定位失效不该删任何一格（动作格更不能删）：got %d 步", len(next))
	}
	if !strings.Contains(next[3].Args["command"], "find role textbox") ||
		!strings.Contains(next[3].Args["command"], `fill "Java"`) {
		t.Fatalf("没换语义定位或把填充数据弄丢了：%s", next[3].Args["command"])
	}
	if !strings.Contains(note, "确定性自愈") || !strings.Contains(note, "可重放") {
		t.Fatalf("自愈账没写明做了什么：%s", note)
	}
	// 没依据时既不删格也不编理由，交给 LLM 补丁。
	noEvidence := refStepsForTest()
	noEvidence[2].Result = ""
	if got, why := deterministicFix(noEvidence, cause); len(got) != 0 || why != "" {
		t.Fatalf("没快照依据时不许靠删工具收敛：steps=%d why=%s", len(got), why)
	}
}

func TestNormalizeExperienceSteps_RelocatesRefsBeforeFirstTrial(t *testing.T) {
	norm, notes := normalizeExperienceSteps(refStepsForTest())
	joined := strings.Join(notes, " / ")
	if !strings.Contains(joined, "可重放的语义定位") {
		t.Fatalf("生成时那轮归一没把语义化记进账：%s", joined)
	}
	if !strings.Contains(norm[3].Args["command"], "find role textbox") {
		t.Fatalf("第 1 轮试跑前就应换好定位，别白跑一次：%s", norm[3].Args["command"])
	}
	// 归一仍然保住入口与产出格，不能把画布形状弄坏。
	if norm[0].Kind != workflow.StepKindInput || norm[len(norm)-1].Kind != workflow.StepKindOutput {
		t.Fatalf("归一破坏了线性形状：first=%s last=%s", norm[0].Kind, norm[len(norm)-1].Kind)
	}
}

// 现场那条 38 步长链里，_tv 事件一旦错位，快照输出就不会贴在正确的 Result 上。
// 生成侧必须能把原始工具事件里的快照行递进来当兜底，否则重定位会静默失效。
func TestNormalizeExperienceStepsWith_FallsBackToRawToolEvents(t *testing.T) {
	steps := refStepsForTest()
	steps[2].Result = ""
	extra := "$ agent-browser --session job51 snapshot -i -c\n" +
		"(cwd=D:\\work, exit=0, 173ms)\n" +
		"- textbox \"请输入公司/职位\" [ref=e218]\n" +
		"- generic \"搜索\" [ref=e187] clickable [cursor:pointer]\n"

	norm, notes := normalizeExperienceStepsWith(steps, extra)
	if !strings.Contains(strings.Join(notes, " / "), "可重放的语义定位") ||
		!strings.Contains(norm[3].Args["command"], "find role textbox") {
		t.Fatalf("原始工具事件里的快照行没被用作兜底：notes=%v cmd=%s",
			notes, norm[3].Args["command"])
	}
	// 病因兜底链同样要吃到这份文本（而非只看贴错的 Result）。
	next, why := deterministicFixWith(steps,
		"第 4 步工具「run_terminal_cmd」失败：✗ Unknown ref: e218", extra)
	if len(next) != 5 || why == "" || !strings.Contains(next[3].Args["command"], `find text "搜索"`) {
		t.Fatalf("自愈分支没用上原始快照文本：steps=%d why=%s", len(next), why)
	}
	ev := &experienceEvidence{ToolEvents: []workflow.PipelineToolEvent{{Output: extra}}}
	if got := experienceSnapshotText(ev); !strings.Contains(got, "[ref=e218]") {
		t.Fatalf("没从 ToolEvents 收出快照文本：%q", got)
	}
	if got := experienceSnapshotText(nil); got != "" {
		t.Fatalf("空证据不该编出快照文本：%q", got)
	}
}
