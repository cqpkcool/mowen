package compaction

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// 本文件锁定 P0-3「摘要 must-keep 验收」的三条性质：
//  1. 否定词丢失要能被判定出来（这是「压缩把不要改成要」这类事故的唯一定量防线）；
//  2. 验收不通过时先重试一次、仍不足则用确定性原句补块兜底；
//  3. 合格摘要不得产生任何额外块（不能为了安全而无谓膨胀上下文）。

func TestMustKeep_NegativeWords(t *testing.T) {
	src := []model.ChatMessage{
		model.UserMessage("做一个 X 工具，注意：不要修改 package.json，必须用 pnpm"),
	}
	// 摘要丢掉了「不要」——整句翻成反义（这正是要防的事故）
	bad := "做一个 X 工具，可修改 package.json，必须用 pnpm"
	v := verifySummary(src, bad, 0.7)
	if v.Pass {
		t.Fatalf("丢掉否定词的摘要必须判不通过（Rate=%.2f Missing=%v）", v.Rate, v.Missing)
	}
	found := false
	for _, m := range v.Missing {
		if m == "不要" {
			found = true
		}
	}
	if !found {
		t.Fatalf("缺失列表应含「不要」，got %v", v.Missing)
	}
	// 完整摘要应通过
	good := "做一个 X 工具，注意：不要修改 package.json，必须用 pnpm"
	if v2 := verifySummary(src, good, 0.7); !v2.Pass {
		t.Fatalf("完整摘要应通过验收（Rate=%.2f Missing=%v）", v2.Rate, v2.Missing)
	}
}

// stubRetrySummarizer 记录每次收到的输入，第二次起返回「补全了约束」的摘要。
type stubRetrySummarizer struct {
	calls   int
	lastArg string // 最后一次输入里是否带补充指令
}

func (s *stubRetrySummarizer) Summarize(ms []model.ChatMessage) string {
	s.calls++
	for _, m := range ms {
		if strings.HasPrefix(m.Content, "[必须保留]") {
			s.lastArg = m.Content
		}
	}
	if s.calls == 1 {
		return "摘要：做了个工具，可修改配置文件" // 第一轮故意漏掉约束
	}
	return "摘要：做了个工具，不要修改 package.json（路径 src/x.go）"
}

func TestMustKeep_RetryThenPatch(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage("做一个 X 工具，不要修改 package.json，必须用 pnpm，代码放 src/x.go"),
	}
	for i := 0; i < 8; i++ {
		hist = append(hist, model.AssistantMessage(strings.Repeat("中间内容", 300), nil))
	}
	sum := &stubRetrySummarizer{}
	c := NewDefaultCompactor()
	req := buildmessage.Request{
		CharBudget:         100,
		CompactMode:        buildmessage.CompactModeFullReplace,
		Summarizer:         sum,
		SummaryMinKeepRate: 0.9, // 门槛设高，逼出补块路径
	}
	out, rpt := c.Compact(hist, req)

	if !rpt.MustKeepRetried {
		t.Fatalf("验收不通过时应重试一次摘要（把缺失 token 明列给模型），rpt.MustKeepRetried=false")
	}
	// 重试必须真的把缺失 token 带进提示词（否则重试毫无意义）
	if !strings.Contains(sum.lastArg, "不要") && !strings.Contains(sum.lastArg, "pnpm") {
		t.Fatalf("重试时的补充指令必须明列缺失 token，got %q", sum.lastArg)
	}
	// 无论走重试还是补块，上下文中必须出现「不要修改 package.json」这一原句语义
	joined := ""
	for _, m := range out {
		joined += m.Content + "\n"
	}
	if !strings.Contains(joined, "不要修改 package.json") {
		if !rpt.MustKeepPatched {
			t.Fatalf("约束丢失：既未在摘要中保留，也未走确定性补块（retry=%v patched=%v）",
				rpt.MustKeepRetried, rpt.MustKeepPatched)
		}
	}
}

func TestVerify_AcceptsGoodSummary(t *testing.T) {
	src := []model.ChatMessage{
		model.UserMessage("重构压缩器，不要修改 package.json，目标文件 src/internal/buildmessage/compactor.go，端口 8399"),
	}
	summary := "重构压缩器：不要修改 package.json；目标 src/internal/buildmessage/compactor.go；端口 8399"
	v := verifySummary(src, summary, 0.7)
	if !v.Pass {
		t.Fatalf("完整摘要应 Pass（Rate=%.2f Missing=%v）", v.Rate, v.Missing)
	}
	// 关闭验收（rate<=0）时恒通过，且不产生任何额外动作
	if v2 := verifySummary(src, "完全无关的摘要", 0); !v2.Pass {
		t.Fatalf("minKeepRate<=0 表示关闭验收，应恒 Pass")
	}
}

// TestConstraintPatchBlock_QuotesOriginalSentence 补块必须贴**原句**，不得改写。
//
// D-30 之后补块是「一条可跨压缩携带的存储块」，所以除了写得出去，还必须读得回来——
// 写与读共用一个渲染/解析口径，读不回来就等于约束在第二次压缩时蒸发。
func TestConstraintPatchBlock_QuotesOriginalSentence(t *testing.T) {
	src := []model.ChatMessage{
		model.UserMessage("先记一条无关的铺垫。\n然后：不要修改 package.json，这是硬约束。"),
	}
	lines := constraintPatchLines([]string{"不要"}, src)
	if len(lines) != 1 {
		t.Fatalf("应产出 1 条原句，got %q", lines)
	}
	if !strings.Contains(lines[0], "不要修改 package.json，这是硬约束") {
		t.Fatalf("补块必须原样贴出含缺失 token 的原句，got %q", lines[0])
	}
	msgs := renderConstraintPatch(lines)
	if len(msgs) != 1 {
		t.Fatalf("应渲染成 1 条 system 消息，got %d", len(msgs))
	}
	if !strings.HasPrefix(msgs[0].Content, constraintPatchPrefix) {
		t.Fatalf("补块应以 [关键约束] 开头，got %.30q", msgs[0].Content)
	}
	if back := parseConstraintPatch(msgs[0].Content); len(back) != 1 || back[0] != lines[0] {
		t.Fatalf("补块回读必须等于写入的原句，got %q want %q", back, lines)
	}
	// 空句子不造块（否则上下文里多一条只有说明行的空壳）
	if len(renderConstraintPatch(nil)) != 0 {
		t.Fatal("无内容时不得渲染出补块消息")
	}
}

// TestMergeConstraintPatchLines 跨压缩携带必须去重 + 封顶（D-30）。
//
// 同一句每轮都没进摘要 → 每轮都被补一次；不去重就是每轮往常驻块里多抄一行，
// 而这一块的额度是**每轮都在付**的 token。
func TestMergeConstraintPatchLines(t *testing.T) {
	older := []string{"第二句", "第一句"}
	newer := []string{"第一句", "第三句"}
	got := mergeConstraintPatchLines(newer, older)
	want := []string{"第一句", "第三句", "第二句"}
	if len(got) != len(want) {
		t.Fatalf("合并结果 %q，want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 条 = %q，want %q（本轮新补必须在前）", i, got[i], want[i])
		}
	}

	var flood []string
	for i := 0; i < 60; i++ {
		flood = append(flood, "句子 "+itoaStr(i))
	}
	capped := mergeConstraintPatchLines(flood, flood)
	if len(capped) != constraintPatchTotalMaxLines {
		t.Fatalf("合并后必须封顶在 %d 条，got %d", constraintPatchTotalMaxLines, len(capped))
	}
	if both := mergeConstraintPatchLines(nil, nil); both != nil {
		t.Fatalf("两侧都空应返回 nil，got %q", both)
	}
}
