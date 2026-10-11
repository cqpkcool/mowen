package compaction

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// queriesText 取消息列表里的 [原始需求] 文本（无则空串）。
func queriesText(ms []model.ChatMessage) string {
	for _, m := range ms {
		if m.Role == model.RoleSystem && strings.HasPrefix(m.Content, queriesPrefix) {
			return m.Content
		}
	}
	return ""
}

// TestUserQueries_InjectedOnFullReplace fullReplace 此前完全没有 <user_queries> 保留（P0-5 缺口 G3），
// 现在必须注入独立的 [原始需求] 块。
func TestUserQueries_InjectedOnFullReplace(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage("帮我做一个太阳系动画，要求用纯 HTML，不得引入外部依赖"),
		model.AssistantMessage(strings.Repeat("好的，我来写。", 300), nil),
		model.UserMessage("再加一个火星轨道"),
	}
	req := buildmessage.Request{CharBudget: 100, CompactMode: buildmessage.CompactModeFullReplace, Summarizer: stubSummarizer{text: "摘要：用户在做太阳系动画"}}
	out, rpt := NewDefaultCompactor().Compact(hist, req)
	q := queriesText(out)
	if q == "" {
		t.Fatalf("fullReplace 后应注入 [原始需求] 块，out=%d 条", len(out))
	}
	// 原始请求与具体约束（「不得引入外部依赖」）必须逐字保留，而非被摘要改写
	if !strings.Contains(q, "太阳系动画") || !strings.Contains(q, "不得引入外部依赖") {
		t.Fatalf("原始需求与约束应逐字保留，got %q", q)
	}
	if !strings.Contains(q, "火星轨道") {
		t.Fatalf("后续追问也应保留，got %q", q)
	}
	if rpt == nil || rpt.UserQueriesKept != 2 {
		t.Fatalf("buildmessage.Report.UserQueriesKept 应为 2，got %v", rpt)
	}
}

// TestUserQueries_CrossCompression 第二次压缩后原始需求仍须存在——这正是 P0-5 要根治的场景：
// 「第 2 次压缩后最初需求与约束丢失」。
func TestUserQueries_CrossCompression(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage("原始需求：写一个编译器，必须支持泛型"),
		model.AssistantMessage(strings.Repeat("实现中……", 400), nil),
	}
	req := buildmessage.Request{CharBudget: 100, CompactMode: buildmessage.CompactModeFullReplace, Summarizer: stubSummarizer{text: "摘要"}}
	c := NewDefaultCompactor()
	first, _ := c.Compact(hist, req)
	if queriesText(first) == "" {
		t.Fatal("第一次压缩后应含 [原始需求]")
	}
	// 第二轮：在第一次输出基础上追加新内容后再压一次（模拟长任务继续跑）
	second := append(append([]model.ChatMessage(nil), first...),
		model.AssistantMessage(strings.Repeat("继续写代码……", 400), nil),
		model.ToolMessage("x1", "read_file", "内容"),
	)
	req2 := buildmessage.Request{CharBudget: 100, CompactMode: buildmessage.CompactModeFullReplace, Summarizer: stubSummarizer{text: "摘要2"}}
	after, _ := c.Compact(second, req2)
	q := queriesText(after)
	if q == "" {
		t.Fatal("第二次压缩后 [原始需求] 不应丢失")
	}
	if !strings.Contains(q, "原始需求：写一个编译器") || !strings.Contains(q, "必须支持泛型") {
		t.Fatalf("第二次压缩后原始需求与约束应仍逐字保留，got %q", q)
	}
	// 且不得重复叠加
	if n := strings.Count(q, "原始需求：写一个编译器"); n != 1 {
		t.Fatalf("[原始需求] 不应重复叠加，出现 %d 次", n)
	}
}

// TestUserQueries_FromEmbeddedUserQueriesBlock structuralCompact 路径产出的是内嵌
// <user_queries> 块；两条路径会交替发生（摘要器失败时回退），必须互相识别，否则切换时需求丢失。
func TestUserQueries_FromEmbeddedUserQueriesBlock(t *testing.T) {
	embedded := model.SystemMessage("[历史摘要]\n旧摘要\n\n<user_queries>\n写一个解析器\n支持增量解析\n</user_queries>")
	hist := []model.ChatMessage{
		embedded,
		model.AssistantMessage(strings.Repeat("实现中……", 400), nil),
	}
	qs := collectUserQueries(hist)
	if len(qs) != 2 {
		t.Fatalf("应从内嵌 <user_queries> 还原 2 条需求，got %v", qs)
	}
	if !strings.Contains(qs[0], "写一个解析器") {
		t.Fatalf("还原内容不正确，got %v", qs)
	}
}

// TestUserQueries_NotInjectedWhenNoUser 无 user 消息时不应注入（避免噪声）。
func TestUserQueries_NotInjectedWhenNoUser(t *testing.T) {
	hist := []model.ChatMessage{
		model.AssistantMessage(strings.Repeat("a", 2000), nil),
	}
	out := (&DefaultCompactor{}).attachUserQueries(hist, hist, nil)
	if queriesText(out) != "" {
		t.Fatalf("无 user 消息时不应注入 [原始需求]")
	}
}

// TestUserQueries_NoDuplicateOnRepeatedAttach 重复注入不得叠加多条。
func TestUserQueries_NoDuplicateOnRepeatedAttach(t *testing.T) {
	hist := []model.ChatMessage{model.UserMessage("需求A")}
	c := &DefaultCompactor{}
	once := c.attachUserQueries(append([]model.ChatMessage(nil), hist...), hist, nil)
	twice := c.attachUserQueries(once, once, nil)
	n := 0
	for _, m := range twice {
		if m.Role == model.RoleSystem && strings.HasPrefix(m.Content, queriesPrefix) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("重复注入后应恰好 1 条 [原始需求]，got %d", n)
	}
}
