package buildmessage

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
)

// stubSummarizer 测试用摘要器：返回固定文本（空串用于验证退化 fallback）。
type stubSummarizer struct{ text string }

func (s stubSummarizer) Summarize([]model.ChatMessage) string { return s.text }

// countInjectedBlocks 统计 out 中「压缩层确定性注入」的系统块数量（原始需求 / 工作台账 /
// 已读文件 / 任务进度）。这些块**源历史里并不存在**，是压缩新造出来的，故计算
// 「Compacted + 保留条数 = 原始条数」恒等式时必须排除（P0-3~P0-5 引入注入块后新增）。
// 注意不含 [历史摘要]——摘要是「被折叠内容的替代品」，历来计入该恒等式。
func countInjectedBlocks(ms []model.ChatMessage) int {
	n := 0
	for _, m := range ms {
		if m.Role != model.RoleSystem {
			continue
		}
		switch {
		case strings.HasPrefix(m.Content, queriesPrefix),
			strings.HasPrefix(m.Content, ledgerPrefix),
			strings.HasPrefix(m.Content, readPrefix),
			strings.HasPrefix(m.Content, todoPrefix):
			n++
		}
	}
	return n
}

// TestCompactFullReplace 整段一次性摘要（对齐 grok-build FullReplace）：
// 摘要器可用时把整段对话折叠为单条 system 摘要消息，替换全部历史。
func TestCompactFullReplace(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage(strings.Repeat("u", 1000)),
		model.AssistantMessage(strings.Repeat("a", 1000), nil),
		model.UserMessage(strings.Repeat("u", 1000)),
		model.AssistantMessage(strings.Repeat("a", 1000), nil),
	}
	req := Request{CharBudget: 100, CompactMode: CompactModeFullReplace, Summarizer: stubSummarizer{text: "摘要"}}
	c := NewDefaultCompactor()
	out, rpt := c.Compact(hist, req)

	if len(out) < 1 {
		t.Fatalf("fullreplace 应至少返回摘要，got %d 条", len(out))
	}
	if out[0].Role != model.RoleSystem {
		t.Fatalf("摘要应为 system 角色，got %s", out[0].Role)
	}
	if !strings.HasPrefix(out[0].Content, "[历史摘要]") {
		t.Fatalf("摘要应以 [历史摘要] 开头，got %q", out[0].Content)
	}
	// Compacted = 被折叠掉的源消息数；out 中的确定性注入块（原始需求/台账/已读/进度）并非来自源历史，
	// 需从 len(out) 里扣掉后再对齐恒等式（扣掉后本断言与注入块引入前完全等价）。
	injected := countInjectedBlocks(out)
	if rpt.Compacted != len(hist)-(len(out)-injected) {
		t.Fatalf("Compacted 应为 %d，got %d（注入块 %d）", len(hist)-(len(out)-injected), rpt.Compacted, injected)
	}
	if rpt.Kept != len(out) {
		t.Fatalf("Kept 应为 %d，got %d", len(out), rpt.Kept)
	}
	if !rpt.Truncated {
		t.Fatal("fullreplace 应置 Truncated=true")
	}
}

// TestCompactFullReplaceKeepsUserQuery 回归：fullreplace 折叠历史后必须仍保留 user 角色消息。
//
// 历史 bug：压缩把整段历史（含唯一 user 消息）替换为 1 条 system 摘要，
// 导致 OpenAI 兼容端直接 400 "Chat template error: No user query found in messages."。
func TestCompactFullReplaceKeepsUserQuery(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage(strings.Repeat("u", 1000)),
		model.AssistantMessage(strings.Repeat("a", 1000), nil),
		model.UserMessage("当前待回答的问题"),
	}
	req := Request{CharBudget: 100, CompactMode: CompactModeFullReplace, Summarizer: stubSummarizer{text: "摘要"}}
	out, _ := NewDefaultCompactor().Compact(hist, req)

	users := 0
	last := ""
	for _, m := range out {
		if m.Role == model.RoleUser {
			users++
			last = m.Content
		}
	}
	if users == 0 {
		t.Fatal("fullreplace 压缩后不得丢失全部 user 消息（会导致模型端 400 无用户查询）")
	}
	if last != "当前待回答的问题" {
		t.Fatalf("应保留末尾的当前用户查询，got %q", last)
	}
	if out[0].Role != model.RoleSystem {
		t.Fatalf("首条应为摘要 system，got %s", out[0].Role)
	}
}

// TestCompactFullReplaceKeepsUserQueryWhenTailNotUser 末尾停在 tool 结果上时，
// 应回退保留「最后一条 user 消息」，确保上下文中仍有 user 角色。
func TestCompactFullReplaceKeepsUserQueryWhenTailNotUser(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage("最初的问题"),
		model.AssistantMessage(strings.Repeat("a", 1000), nil),
		model.ToolMessage("call-1", "read_file", strings.Repeat("z", 1000)),
	}
	req := Request{CharBudget: 100, CompactMode: CompactModeFullReplace, Summarizer: stubSummarizer{text: "摘要"}}
	out, _ := NewDefaultCompactor().Compact(hist, req)

	for _, m := range out {
		if m.Role == model.RoleUser {
			return // 存在 user 角色即通过
		}
	}
	t.Fatal("末尾非 user 时也应回退保留最后一条 user 消息，否则模型端报无用户查询")
}

// TestEnsureSystemPrefixKeepsSummary 回归：系统提示词注入时不得顶掉已有的 [历史摘要] system 消息。
//
// 历史 bug：conv[0] 为 system 且内容不同时被整体丢弃（append(sys, conv[1:]...)），
// 一旦历史被压缩成单条摘要，上下文就退化成「仅 1 条 system」，没有任何 user 消息。
func TestEnsureSystemPrefixKeepsSummary(t *testing.T) {
	sum := model.SystemMessage("[历史摘要]\n旧对话摘要")
	conv := []model.ChatMessage{sum, model.UserMessage("当前问题")}
	out := ensureSystemPrefix(conv, model.SystemMessage("系统提示词"))

	if len(out) != 3 {
		t.Fatalf("应保留摘要并前置系统提示词，共 3 条，got %d", len(out))
	}
	if out[0].Content != "系统提示词" {
		t.Fatalf("首条应为系统提示词，got %q", out[0].Content)
	}
	if out[1].Content != sum.Content {
		t.Fatalf("第 2 条应为原摘要，got %q", out[1].Content)
	}
	if out[2].Role != model.RoleUser {
		t.Fatalf("第 3 条应为 user，got %s", out[2].Role)
	}
}

// TestEnsureSystemPrefixDedupsIdenticalSystem 内容一致时保持去重语义（不产生重复 system）。
func TestEnsureSystemPrefixDedupsIdenticalSystem(t *testing.T) {
	conv := []model.ChatMessage{model.SystemMessage("系统提示词"), model.UserMessage("hi")}
	out := ensureSystemPrefix(conv, model.SystemMessage("系统提示词"))
	if len(out) != 2 {
		t.Fatalf("一致时应去重保持 2 条，got %d", len(out))
	}
}

// TestCompactFullReplaceKeepsRecentWorkTail 回归：整段摘要后必须保留尾部最近的工作成果
// （最后一条 tool 结果），否则模型从摘要重启后会重做同一工作（如重复写同一个 solar-system.html）。
//
// 实例：长任务压缩后模型丢失「刚创建了 solar-system.html」的进度，又新建同名文件并反复覆盖写。
func TestCompactFullReplaceKeepsRecentWorkTail(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage("用html模拟太阳系"),
		model.AssistantMessage(strings.Repeat("a", 1000), nil),
		model.ToolMessage("c1", "write_file", "已创建 solar-system/index.html 40KB"),
		model.AssistantMessage(strings.Repeat("a", 1000), nil),
		model.ToolMessage("c2", "write_file", "已创建 solar-system.html 933行"),
	}
	req := Request{CharBudget: 100, CompactMode: CompactModeFullReplace, Summarizer: stubSummarizer{text: "摘要"}}
	out, _ := NewDefaultCompactor().Compact(hist, req)

	joined := ""
	for _, m := range out {
		joined += m.Content
	}
	if !strings.Contains(joined, "solar-system.html 933行") {
		t.Fatalf("fullreplace 必须保留尾部最近的工作成果，避免重做同一文件；实际=%q", joined)
	}
	hasUser := false
	for _, m := range out {
		if m.Role == model.RoleUser {
			hasUser = true
			break
		}
	}
	if !hasUser {
		t.Fatal("fullreplace 压缩后不得丢失 user 角色")
	}
}

// TestCompactFullReplaceKeepsWholeCurrentRound 对齐 grok-build recent_messages 语义：
// 多轮对话压缩后，必须原样保留「最后一条 user 起的全部当前轮」（不止最近 N 条），
// 而更早的轮被摘要。若只保留固定条数，长当前轮（海量工具调用）会丢最早的工具结果 → 模型重做。
func TestCompactFullReplaceKeepsWholeCurrentRound(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage("第一轮：搭脚手架"),
		model.AssistantMessage(strings.Repeat("a", 1000), nil),
		model.ToolMessage("c0", "write_file", "已创建 scaffold.txt"),
		model.UserMessage("第二轮：实现太阳系"), // 最后一条 user → 当前轮起点
		model.AssistantMessage("当前轮：写太阳系主逻辑", nil),
		model.ToolMessage("c1", "write_file", "已创建 solar-system.html 933行"),
		model.AssistantMessage("当前轮：补样式", nil),
		model.ToolMessage("c2", "write_file", "已创建 solar-system.css 200行"),
		model.AssistantMessage("当前轮：补动画", nil),
		model.ToolMessage("c3", "write_file", "已创建 solar-system.js 150行"),
	}
	req := Request{CharBudget: 100, CompactMode: CompactModeFullReplace, Summarizer: stubSummarizer{text: "摘要"}}
	out, _ := NewDefaultCompactor().Compact(hist, req)

	joined := ""
	for _, m := range out {
		joined += m.Content
	}
	// 当前轮（5 条：user+4 工作消息）必须完整保留，不得被截断成「最近若干条」。
	for _, want := range []string{
		"第二轮：实现太阳系",
		"当前轮：写太阳系主逻辑",
		"已创建 solar-system.html 933行",
		"已创建 solar-system.css 200行",
		"已创建 solar-system.js 150行",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("当前轮工作成果必须完整保留（对齐 grok-build recent_messages），丢失：%q\\n实际=%q", want, joined)
		}
	}
	// 首轮标记可出现在摘要或工作台账里（台账刻意列出全部已产出文件），
	// 但不应作为「未压缩的工作窗口（原样保留的当前轮消息）」残留——验证确实是摘要而非照搬。
	workOnly := ""
	for _, m := range out {
		if m.Role == model.RoleSystem && (strings.HasPrefix(m.Content, "[历史摘要]") || strings.HasPrefix(m.Content, ledgerPrefix)) {
			continue
		}
		workOnly += m.Content
	}
	if strings.Contains(workOnly, "已创建 scaffold.txt") {
		t.Fatalf("首轮工具结果应进入摘要/台账，不应作为原样工作窗口保留：%q", workOnly)
	}
}

// TestCompactFullReplaceFallbackOnEmptySummary 摘要器返回空（失败/退化）时，
// fullreplace 必须退化为结构压缩，绝不产出「空摘要」单条消息、绝不丢消息。
func TestCompactFullReplaceFallbackOnEmptySummary(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage(strings.Repeat("u", 1000)),
		model.AssistantMessage(strings.Repeat("a", 1000), nil),
	}
	req := Request{CharBudget: 100, CompactMode: CompactModeFullReplace, Summarizer: stubSummarizer{text: ""}}
	c := NewDefaultCompactor()
	out, _ := c.Compact(hist, req)

	isSingleEmptySummary := len(out) == 1 && out[0].Role == model.RoleSystem && strings.HasPrefix(out[0].Content, "[历史摘要]")
	if isSingleEmptySummary {
		t.Fatal("空摘要不应产生单条 [历史摘要] 消息，应退化为结构压缩")
	}
	if len(out) == 0 {
		t.Fatal("退化 fallback 不得丢空消息")
	}
}

// TestFitForSummarizerTruncatesOversizedToolResults fit ladder 段 2：单条超长工具结果在摘要前被裁到 budget/4，
// 避免长对话撑爆摘要 prompt（对齐 grok-build ToolTruncated）。
func TestFitForSummarizerTruncatesOversizedToolResults(t *testing.T) {
	hist := []model.ChatMessage{
		model.ToolMessage("call-1", "read_file", strings.Repeat("z", 20000)),
	}
	c := NewDefaultCompactor()
	budget := 1000 // token
	fitted := c.fitForSummarizer(hist, budget)

	if len(fitted) != 1 {
		t.Fatalf("fit 后应保留该工具消息，got %d 条", len(fitted))
	}
	if len(fitted[0].Content) >= 20000 {
		t.Fatalf("超长工具结果应被截断，实际仍 %d 字符", len(fitted[0].Content))
	}
	if !strings.Contains(fitted[0].Content, "结果过长已截断") {
		t.Fatalf("截断应带省略标记，got %q", fitted[0].Content)
	}
}

// TestFitForSummarizer_KeepsFirstUser P1-3：fit ladder 段 1「丢最旧」不得丢掉原始 user 请求。
//
// 旧实现里段 1 从下标 0 开始右移，砍掉的第一条往往就是原始 user 请求。对单轮长任务而言
// 它就是唯一的任务说明——丢掉后摘要器无从知晓任务目标，产出必然是「无目标的流水账」，
// 模型据此重推计划、重做已完成步骤。注意：此缺陷此前因预算错配（段 1 从不触发）而休眠，
// P0-1 把预算修正到窗口级后会被立即激活，故必须与 P0-1 同批落地。
func TestFitForSummarizer_KeepsFirstUser(t *testing.T) {
	c := NewDefaultCompactor()
	const origin = "原始任务：写一个支持泛型的编译器，必须零依赖"
	hist := []model.ChatMessage{model.UserMessage(origin)}
	for i := 0; i < 40; i++ {
		hist = append(hist, model.AssistantMessage(strings.Repeat("中间内容", 200), nil))
	}
	// 预算远小于总量 → 强制触发段 1（丢最旧）
	fitted := c.fitForSummarizer(hist, 500)
	if len(fitted) >= len(hist) {
		t.Fatalf("预算极小时段 1 应真的丢弃了开头消息，fitted=%d hist=%d", len(fitted), len(hist))
	}
	found := false
	for _, m := range fitted {
		if m.Role == model.RoleUser && strings.Contains(m.Content, origin) {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("拟合片段必须保留原始 user 请求（否则摘要器看不到任务目标），fitted=%d 条", len(fitted))
	}
}

// TestFitForSummarizer_InBudgetNoOp 预算充足时原样返回（段 0），且不得无谓补入重复消息。
func TestFitForSummarizer_InBudgetNoOp(t *testing.T) {
	c := NewDefaultCompactor()
	hist := []model.ChatMessage{
		model.UserMessage("hi"),
		model.AssistantMessage("hello", nil),
	}
	fitted := c.fitForSummarizer(hist, 100000)
	if len(fitted) != len(hist) {
		t.Fatalf("预算充足时应原样返回，got %d 条", len(fitted))
	}
}
