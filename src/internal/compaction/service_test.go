package compaction

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// ---- 压缩引擎：head/tail 保护 + 工具组原子 ----

func TestDefaultCompactor_TailKeptToolGroupAtomic(t *testing.T) {
	// 构造超预算历史：开头 2 条（head）、中间若干大 user、结尾 assistant+tool 组（tail）
	hist := []model.ChatMessage{
		model.UserMessage(strings.Repeat("h", 100)),
		model.UserMessage(strings.Repeat("h", 100)),
	}
	for i := 0; i < 20; i++ {
		hist = append(hist, model.UserMessage(strings.Repeat("m", 500)))
	}
	// tail：assistant 调用 + 对应 tool 结果（必须原子保留）
	hist = append(hist, model.AssistantMessage("calling", []model.ToolCall{{ID: "t1", Name: "run", Arguments: "{}"}}))
	hist = append(hist, model.ToolMessage("t1", "run", strings.Repeat("r", 200)))

	req := buildmessage.Request{CharBudget: 2000, HeadProtect: 2, TailRatio: 20, ToolResultMax: 1000}
	c := NewDefaultCompactor()
	out, rpt := c.Compact(hist, req)

	// head 保留：首条应是开头那条 head 用户消息
	if out[0].Content != strings.Repeat("h", 100) {
		t.Fatalf("head 应保留")
	}
	// tail 工具组原子：assistant(tool_calls) 后应紧跟 tool 结果，且都仍在
	foundAssist, foundTool := false, false
	for _, m := range out {
		if m.Role == model.RoleAssistant && m.HasToolCalls() {
			foundAssist = true
		}
		if m.Role == model.RoleTool && m.ToolCallID == "t1" {
			foundTool = true
		}
	}
	if !foundAssist || !foundTool {
		t.Fatalf("tail 工具组应原子保留，assist=%v tool=%v", foundAssist, foundTool)
	}
	if !rpt.Truncated {
		t.Fatalf("应触发压缩 Truncated=true")
	}
}

func TestDefaultCompactor_WithinBudgetNoOp(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage("small"),
		model.AssistantMessage("ok", nil),
	}
	req := buildmessage.Request{CharBudget: 100000, HeadProtect: 3, TailRatio: 20, ToolResultMax: 1000}
	c := NewDefaultCompactor()
	out, rpt := c.Compact(hist, req)
	if rpt.Truncated {
		t.Fatalf("预算内不应压缩")
	}
	if len(out) != 2 {
		t.Fatalf("预算内应原样返回，实际 %d", len(out))
	}
}

// ---- Builder 集成 ----

func TestOptimizedBuilder_BuildContextNoSystem(t *testing.T) {
	b := New()
	hist := []model.ChatMessage{
		model.UserMessage("q1"),
		model.AssistantMessage("a1", nil),
		model.UserMessage("q2"),
	}
	out, _, err := b.BuildContext(buildmessage.Request{SystemPrompt: "SYS", History: hist, Model: buildmessage.ModelSpec{SupportsImages: true}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) > 0 && out[0].Role == model.RoleSystem {
		t.Fatalf("BuildContext 不应注入系统提示（应在 BuildRequest 时注入），实际首条为 system")
	}
	// 工具对无异常
}

// ---- 工厂 ----

func TestFactory_Default(t *testing.T) {
	b := New()
	if b == nil {
		t.Fatal("New() 不应返回 nil")
	}
	// 默认 builder 应可正常 BuildContext
	out, _, err := b.BuildContext(buildmessage.Request{SystemPrompt: "S", History: []model.ChatMessage{model.UserMessage("hi")}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 {
		t.Fatalf("期望 1 条，实际 %d", len(out))
	}
}

func TestFactory_WithCustomCompactor(t *testing.T) {
	called := false
	custom := &stubCompactor{fn: func(hist []model.ChatMessage, req buildmessage.Request) ([]model.ChatMessage, *buildmessage.Report) {
		called = true
		return hist, &buildmessage.Report{Kept: len(hist)}
	}}
	b := New(WithEngine(custom))
	if _, _, err := b.BuildContext(buildmessage.Request{History: []model.ChatMessage{model.UserMessage("x")}}); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("自定义压缩引擎应被调用")
	}
}

// stubCompactor 测试用桩。
type stubCompactor struct {
	fn func([]model.ChatMessage, buildmessage.Request) ([]model.ChatMessage, *buildmessage.Report)
}

func (s *stubCompactor) Compact(h []model.ChatMessage, req buildmessage.Request) ([]model.ChatMessage, *buildmessage.Report) {
	return s.fn(h, req)
}

// TestTwoPhaseFlow 端到端验证 agent 实际走的通路（跨越拆分后的两个包）：
// compaction.Service.BuildContext（压缩+归一化，无 system）→ buildmessage.BuildRequest（注入系统提示+组装）。
func TestTwoPhaseFlow(t *testing.T) {
	b := New()
	// 超预算历史：head + 中段大量废消息 + tail 工具组（必须原子保留）
	hist := []model.ChatMessage{
		model.UserMessage(strings.Repeat("head", 50)),
	}
	for i := 0; i < 30; i++ {
		hist = append(hist, model.UserMessage(strings.Repeat("junk", 400)))
	}
	hist = append(hist, model.AssistantMessage("call", []model.ToolCall{{ID: "k1", Name: "run", Arguments: "{}"}}))
	hist = append(hist, model.ToolMessage("k1", "run", strings.Repeat("out", 100)))

	conv, rpt, err := b.BuildContext(buildmessage.Request{
		SystemPrompt: "YOU ARE HELPER",
		History:      hist,
		Model:        buildmessage.ModelSpec{Model: "gpt", SupportsImages: true},
		CharBudget:   3000, HeadProtect: 1, TailRatio: 25, ToolResultMax: 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rpt.Truncated {
		t.Logf("压缩触发：保留=%d 丢弃=%d", rpt.Kept, rpt.Dropped)
	}
	// BuildContext 输出不含 system
	if len(conv) > 0 && conv[0].Role == model.RoleSystem {
		t.Fatalf("BuildContext 不应含 system")
	}
	// 组装：由 buildmessage 侧完成（注入 system + 拼装），断言两包之间的接缝
	cr, err := buildmessage.Default().BuildRequest(conv, buildmessage.Request{SystemPrompt: "YOU ARE HELPER", Model: buildmessage.ModelSpec{Model: "gpt", SupportsImages: true}})
	if err != nil {
		t.Fatal(err)
	}
	if cr.Messages[0].Role != model.RoleSystem || cr.Messages[0].Content != "YOU ARE HELPER" {
		t.Fatalf("首条应为系统提示")
	}
	// tail 工具组应仍在
	ok := false
	for i, m := range cr.Messages {
		if m.Role == model.RoleAssistant && m.HasToolCalls() {
			if i+1 < len(cr.Messages) && cr.Messages[i+1].Role == model.RoleTool && cr.Messages[i+1].ToolCallID == "k1" {
				ok = true
			}
		}
	}
	if !ok {
		t.Fatalf("tail 工具组应在组装后原子保留")
	}
}

// TestDefaultCompactor_TokenBudgetMode 验证 TokenBudget>0 时走 token 估算尺寸，
// 且与默认 len/4 字符估算在临界处行为相反（证明 token 模式确实生效）。
func TestDefaultCompactor_TokenBudgetMode(t *testing.T) {
	// 1 char = 1 token 的可控估算器
	est := func(s string) int { return len(s) }
	c := NewDefaultCompactor(est)
	hist := []model.ChatMessage{
		model.UserMessage("head"),
		model.UserMessage(strings.Repeat("m", 200)), // 中段 200 字符
		model.AssistantMessage("c", []model.ToolCall{{ID: "t1", Name: "x", Arguments: "{}"}}),
		model.ToolMessage("t1", "x", "r"),
	}
	req := buildmessage.Request{TokenBudget: 100, HeadProtect: 1, TailRatio: 20, ToolResultMax: 1000}
	if _, rpt := c.Compact(hist, req); !rpt.Truncated {
		t.Fatal("token 估算（len）下 200 字符=200 token > 预算 100，应触发压缩")
	}

	// 反向对照：默认 len/4 估算器下 200 字符=50 token < 100 → 不应压缩
	c2 := NewDefaultCompactor()
	if _, rpt2 := c2.Compact(hist, req); rpt2.Truncated {
		t.Fatal("默认 len/4 估算器下 200 字符=50 token < 预算 100，不应压缩")
	}
}

// TestDefaultCompactor_TokenEstimatorWired 验证自定义 token 估算器被实际用于尺寸计算。
func TestDefaultCompactor_TokenEstimatorWired(t *testing.T) {
	// 估算器把每条非空消息记 1000 token，使极小内容也远超预算
	est := func(s string) int {
		if s == "" {
			return 0
		}
		return 1000
	}
	c := NewDefaultCompactor(est)
	hist := []model.ChatMessage{
		model.UserMessage("h"),
		model.UserMessage("m"),
		model.AssistantMessage("c", []model.ToolCall{{ID: "t1", Name: "x", Arguments: "{}"}}),
		model.ToolMessage("t1", "x", "r"),
	}
	out, rpt := c.Compact(hist, buildmessage.Request{TokenBudget: 500, HeadProtect: 1, TailRatio: 20, ToolResultMax: 1000})
	if !rpt.Truncated {
		t.Fatal("每条 1000 token 估算下应触发压缩")
	}
	// head+tail 至少保留 3 条（head 1 + tail 工具组 2），但中段被丢弃
	if len(out) >= len(hist) {
		t.Fatalf("应丢弃部分中段，实际保留 %d / %d", len(out), len(hist))
	}
}

// ---- 压缩引擎：可再摘要链（grok-build separate_prior_user_queries）----

type fakeSummarizer struct {
	called bool
	in     []model.ChatMessage
}

func (f *fakeSummarizer) Summarize(m []model.ChatMessage) string {
	f.called = true
	f.in = append([]model.ChatMessage(nil), m...)
	return "NEW SUMMARY"
}

// TestDefaultCompactor_ReSummaryChain 验证（P3 + D-31 语义）：
//  1. 摘要器输入仅含原始中段 feed，旧摘要不再回喂（避免「摘要的摘要」链式退化）；
//  2. 旧摘要以原文形式原样保留（每轮各自成一条 [历史摘要] 消息）；
//  3. D-31：中段 user 查询**留在 feed 里由摘要器正常吸收**，逐字保留交给有上界的
//     [原始需求] 独立块——不再有内嵌 <user_queries> 副本（那份无上界、每轮再抄一遍）；
//  4. 输出的 [原始需求] 块逐字带上中段查询，且整份输出里没有 <user_queries>。
func TestDefaultCompactor_ReSummaryChain(t *testing.T) {
	sum := &fakeSummarizer{}
	hist := []model.ChatMessage{
		model.UserMessage("head-q"),                // head（保护）
		model.SystemMessage("[历史摘要]\nOLD SUMMARY"), // 既有旧摘要（中段，应回喂）
		model.UserMessage("q-mid-1"),               // user 查询（中段，应进 <user_queries>）
		model.UserMessage("q-mid-2"),               // user 查询（中段）
		model.AssistantMessage("a-mid", nil),       // feed（中段）
	}
	for i := 0; i < 20; i++ {
		hist = append(hist, model.UserMessage(strings.Repeat("j", 300))) // 大块中段，撑破预算
	}
	hist = append(hist, model.AssistantMessage("call", []model.ToolCall{{ID: "k1", Name: "run", Arguments: "{}"}}))
	hist = append(hist, model.ToolMessage("k1", "run", "r")) // tail 工具组（原子保留）

	req := buildmessage.Request{TokenBudget: 5000, HeadProtect: 1, TailRatio: 20, ToolResultMax: 1000, Summarizer: sum}
	out, rpt := NewDefaultCompactor(func(s string) int { return len(s) }).Compact(hist, req)

	if !sum.called {
		t.Fatal("应调用摘要器进行可再摘要")
	}
	if !rpt.Truncated || rpt.Compacted == 0 {
		t.Fatalf("应触发摘要折叠，Compacted=%d", rpt.Compacted)
	}
	// P3：摘要器输入应只含原始中段 feed（a-mid），不含旧摘要（旧摘要原样保留、不再二次摘要）。
	// D-31：user 查询**要**在 feed 里——逐字保留另有 [原始需求] 独立块兜着，摘要器照单吸收。
	foundOld, foundFeed, foundQueryInInput := false, false, false
	for _, m := range sum.in {
		if m.Role == model.RoleSystem && strings.Contains(m.Content, "OLD SUMMARY") {
			foundOld = true
		}
		if m.Role == model.RoleAssistant && strings.Contains(m.Content, "a-mid") {
			foundFeed = true
		}
		if m.Role == model.RoleUser && strings.Contains(m.Content, "q-mid-1") {
			foundQueryInInput = true
		}
	}
	if foundOld {
		t.Fatal("P3：旧摘要不应进入摘要器输入（仅摘要原始中段，旧摘要原样保留）")
	}
	if !foundFeed {
		t.Fatal("摘要器输入应包含中段 feed（a-mid）")
	}
	if !foundQueryInInput {
		t.Fatal("D-31：user 查询应留在 feed 中由摘要器吸收（逐字保留另有 [原始需求] 独立块，不再从 feed 抽离）")
	}

	// D-31 后的输出形状：每轮摘要各自成一条 [历史摘要]（旧摘要原样保留一条 + 新摘要一条），
	// user 查询的逐字保留在独立的 [原始需求] 块里——内嵌 <user_queries> 副本整族退场。
	var summaryBodies []string
	queriesContent := ""
	for _, m := range out {
		if m.Role == model.RoleSystem && strings.HasPrefix(m.Content, "[历史摘要]") {
			summaryBodies = append(summaryBodies, m.Content)
		}
		if m.Role == model.RoleSystem && strings.HasPrefix(m.Content, "[原始需求]") {
			queriesContent = m.Content
		}
	}
	if len(summaryBodies) != 2 {
		t.Fatalf("输出应含 2 条 [历史摘要]（原样保留的旧摘要 + 本轮新摘要，各自成一条），实际 %d 条：%v", len(summaryBodies), summaryBodies)
	}
	joined := strings.Join(summaryBodies, "\n")
	if !strings.Contains(joined, "NEW SUMMARY") {
		t.Fatal("应有一条摘要消息包含新摘要文本")
	}
	if !strings.Contains(joined, "OLD SUMMARY") {
		t.Fatal("旧摘要应以原文形式原样保留在输出中（P3：不二次摘要）")
	}
	if queriesContent == "" {
		t.Fatal("应注入 [原始需求] 独立块（D-31 后 user 查询逐字保留的唯一载体）")
	}
	for _, q := range []string{"q-mid-1", "q-mid-2"} {
		if !strings.Contains(queriesContent, q) {
			t.Fatalf("user 查询 %q 应逐字保留在 [原始需求] 块中", q)
		}
	}
	if strings.Contains(strings.Join(outContent(out), " "), "<user_queries>") {
		t.Fatal("内嵌 <user_queries> 副本已随 D-31 退场：出现即说明每轮再抄一遍的无上界块复活了")
	}
}

// outContent 输出消息的正文列表（供围栏做整串包含判断）。
func outContent(ms []model.ChatMessage) []string {
	out := make([]string, 0, len(ms))
	for _, m := range ms {
		out = append(out, m.Content)
	}
	return out
}

// ---- 工厂：WithTokenEstimator 注入 ----

func TestFactory_WithTokenEstimator(t *testing.T) {
	est := func(s string) int { return len(s) }
	b := New(WithTokenEstimator(est))
	hist := []model.ChatMessage{
		model.UserMessage("head"),
		model.UserMessage(strings.Repeat("m", 200)),
		model.AssistantMessage("c", []model.ToolCall{{ID: "t1", Name: "x", Arguments: "{}"}}),
		model.ToolMessage("t1", "x", "r"),
	}
	_, rpt, err := b.BuildContext(buildmessage.Request{History: hist, TokenBudget: 100, HeadProtect: 1, TailRatio: 20, ToolResultMax: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if !rpt.Truncated {
		t.Fatal("WithTokenEstimator 应使 token 模式（len 估算）生效并触发压缩")
	}

	// 默认工厂（len/4 估算）对同一输入不应压缩，反向证明估算器被注入
	b2 := New()
	_, rpt2, _ := b2.BuildContext(buildmessage.Request{History: hist, TokenBudget: 100, HeadProtect: 1, TailRatio: 20, ToolResultMax: 1000})
	if rpt2.Truncated {
		t.Fatal("默认工厂（len/4 估算）下 200 字符=50 token < 预算 100，不应压缩")
	}
}

// TestBuildContext_OrphanRepairSurfacesInReport 归一化修掉的孤儿工具对必须计入返回的诊断，
// 否则「为什么少了这条」在压缩审计里永久不可见（审计行只看这份 Report）。
func TestBuildContext_OrphanRepairSurfacesInReport(t *testing.T) {
	out, rpt, err := New().BuildContext(buildmessage.Request{
		History: []model.ChatMessage{
			model.UserMessage("问题"),
			model.ToolMessage("ghost", "x", "没有人调用过这条结果"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if rpt.OrphanToolPairsFixed < 1 {
		t.Fatalf("孤儿工具结果应被修复并计入诊断，实际 OrphanToolPairsFixed=%d", rpt.OrphanToolPairsFixed)
	}
	for _, m := range out {
		if m.Role == model.RoleTool && m.ToolCallID == "ghost" {
			t.Fatalf("孤儿工具结果未被丢弃，会被上游判为 400")
		}
	}
}

// TestBuildContext_UserTextReachesRequest 本轮用户输入必须由 BuildContext 追加为最后一条 user 消息，
// 并原样进到组装后的请求。模型节点与 loop 都靠这条把「用户这句话」带进上下文；
// 漏传 UserText 不会报错，表现是模型收不到本轮输入、自顾自接着上一轮说。
func TestBuildContext_UserTextReachesRequest(t *testing.T) {
	conv, _, err := New().BuildContext(buildmessage.Request{
		History:  []model.ChatMessage{model.UserMessage("早前的一句话")},
		UserText: "本轮的新输入",
	})
	if err != nil {
		t.Fatal(err)
	}
	cr, err := buildmessage.Default().BuildRequest(conv, buildmessage.Request{
		SystemPrompt: "sys", Model: buildmessage.ModelSpec{Model: "gpt", SupportsImages: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	last := cr.Messages[len(cr.Messages)-1]
	// 相邻 user 会被归一化合并成一条，因此断言「最后一条是 user 且带着本轮输入」而不是逐条比对。
	if last.Role != model.RoleUser || !strings.Contains(last.Content, "本轮的新输入") {
		t.Fatalf("本轮输入必须进入最后一条 user 消息，实际 role=%s content=%q", last.Role, last.Content)
	}
}
