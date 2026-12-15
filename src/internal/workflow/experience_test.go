package workflow

import (
	"strings"
	"testing"
)

func testPlaybook() *ExperiencePlaybook {
	return &ExperiencePlaybook{
		Version:  ExperienceVersion,
		Title:    "批量导出周报",
		Summary:  "把一周的产出整理成一份周报并导出",
		Steps:    []string{"先读全部产出", "按主题归并", "导出成文档"},
		Pitfalls: []string{"别把失败任务算进产出"},
		Tools:    []string{"doc_read", "doc_write", "doc_read"},
		Source: ExperienceSource{
			WorkerID: "w1", SessionID: "s1", TaskID: "t1",
			TaskText: "整理本周周报", TaskCount: 1, RoundCount: 4, ProvenAt: 1700000000000,
		},
		GeneratedBy: GeneratedByLLM,
	}
}

func TestExperienceGraphRoundTrip(t *testing.T) {
	in := testPlaybook()
	w, err := NewExperienceWorkflow("", "w1", "", in)
	if err != nil {
		t.Fatalf("NewExperienceWorkflow: %v", err)
	}
	if w.Name != "批量导出周报" {
		t.Fatalf("名称应回落到经验标题，实际 %q", w.Name)
	}
	if w.Trigger != TriggerManual || !w.Enabled {
		t.Fatalf("经验工作流必须是手动触发且启用，实际 trigger=%q enabled=%v", w.Trigger, w.Enabled)
	}
	// 老三节点 SOP 画布前面还有一枚「聊天录入」入口（所有提炼生成的工作流都有）。
	if len(w.Graph.Nodes) != 4 || len(w.Graph.Edges) != 3 {
		t.Fatalf("经验画布应是 3 枚 SOP 节点 + 1 枚聊天录入 / 3 边，实际 %d 节点 %d 边",
			len(w.Graph.Nodes), len(w.Graph.Edges))
	}
	if !HasInputNode(w) || InputDefaultFromWorkflow(w) != "整理本周周报" {
		t.Fatalf("聊天录入节点的默认内容应是原会话输入的任务原文：%q", InputDefaultFromWorkflow(w))
	}
	out, ok := PlaybookFromWorkflow(w)
	if !ok {
		t.Fatal("刚生成的经验工作流读不出 playbook")
	}
	if out.Title != in.Title || len(out.Steps) != 3 || out.Steps[1] != "按主题归并" {
		t.Fatalf("步骤往返丢了：%q / %v", out.Title, out.Steps)
	}
	if out.Source.TaskID != "t1" || out.Source.RoundCount != 4 {
		t.Fatalf("来源信息往返丢了：%+v", out.Source)
	}
	if len(out.Tools) != 2 {
		t.Fatalf("工具应去重，实际 %v", out.Tools)
	}
	if !IsExperienceWorkflow(w) {
		t.Fatal("IsExperienceWorkflow 应为 true")
	}
}

func TestExperienceGraphIgnoresOrdinaryCanvas(t *testing.T) {
	g := WorkflowGraph{Nodes: []GraphNode{
		{ID: "n_start", Type: NodeStart, Config: map[string]any{}},
		{ID: "n_model", Type: NodeModel, Config: map[string]any{"prompt": "普通节点"}},
		{ID: "n_end", Type: NodeEnd, Config: map[string]any{}},
	}}
	if _, ok := PlaybookFromGraph(g); ok {
		t.Fatal("手建的普通画布不能被认成经验工作流")
	}
	if _, ok := PlaybookFromWorkflow(nil); ok {
		t.Fatal("nil 工作流必须安全返回 false")
	}
	// 坏形状（有 playbook 键但版本不对 / 没步骤）也不能放行，否则列表会给出假徽标。
	g.Nodes[1].Config = map[string]any{"playbook": map[string]any{"version": 99, "steps": []any{}}}
	if _, ok := PlaybookFromGraph(g); ok {
		t.Fatal("坏版本/空步骤的 playbook 不该被认成经验")
	}
}

func TestParsePlaybookJSONHandlesFencesAndNoise(t *testing.T) {
	src := ExperienceSource{TaskText: "导出报告", TaskCount: 2}
	raw := "好的，这是归纳结果：\n```json\n" +
		`{"title":"导出报告","summary":"先读后写","steps":["读取源数据","生成文档"],"pitfalls":["别漏附件"],"tools":["doc_read","doc_write"]}` +
		"\n```\n以上。"
	p, err := ParsePlaybookJSON(raw, src, GeneratedByLLM)
	if err != nil {
		t.Fatalf("带围栏与解释文字的输出应能解析：%v", err)
	}
	if p.Title != "导出报告" || len(p.Steps) != 2 || p.GeneratedBy != GeneratedByLLM {
		t.Fatalf("解析结果不对：%+v", p)
	}
	if p.Source.TaskText != "导出报告" || p.Version != ExperienceVersion {
		t.Fatalf("来源 / 版本没回填：%+v", p)
	}
	if _, err := ParsePlaybookJSON("模型只说了一句「完成」", src, GeneratedByLLM); err == nil {
		t.Fatal("没有 JSON 的输出必须报错，好让调用方退化到规则兜底")
	}
	if _, err := ParsePlaybookJSON(`{"title":"空步骤","steps":[],"summary":"x"}`, src, GeneratedByLLM); err == nil {
		t.Fatal("没有步骤的经验必须报错")
	}
}

func TestPlaybookFromRulesAlwaysUsable(t *testing.T) {
	p := PlaybookFromRules(ExperienceRuleInput{
		TaskText:    "把三份 PDF 汇总成一份报告",
		Tools:       []string{"doc_read", "doc_read", "doc_write", ""},
		Rounds:      3,
		FinalAnswer: "报告已生成",
		Source:      ExperienceSource{TaskText: "汇总 PDF", TaskCount: 1},
	})
	if p.GeneratedBy != GeneratedByRules || len(p.Steps) < 2 {
		t.Fatalf("规则兜底必须给出至少两条步骤：%+v", p)
	}
	if len(p.Tools) != 2 {
		t.Fatalf("工具应去重且丢掉空串，实际 %v", p.Tools)
	}
	guidance := RenderExperienceGuidance(p, "wf_1")
	if !ExperienceMarkerMatch(guidance) {
		t.Fatal("指引必须以标记开头，否则撤销时精确认不了行")
	}
	if !strings.Contains(guidance, "doc_write") || !strings.Contains(guidance, "推荐步骤") {
		t.Fatalf("指引缺工具或步骤：%s", guidance)
	}
	if ExperienceMarkerMatch("[工作台账] 压缩摘要") {
		t.Fatal("压缩摘要绝不能被当成本功能写的指引")
	}
	if RenderExperienceGuidance(nil, "wf_1") != "" {
		t.Fatal("nil 经验应返回空串")
	}
}

func TestTruncateRunesDoesNotSplitChinese(t *testing.T) {
	got := TruncateRunes("中文中文中文", 4)
	if got != "中文中文…" {
		t.Fatalf("按 rune 截断，实际 %q", got)
	}
	if TruncateRunes("abc", 10) != "abc" {
		t.Fatal("未超长时不应改写")
	}
}
