package buildmessage

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// ---- 归一化：孤儿工具对修复 ----

func TestRepairOrphanToolPairs_StubMissing(t *testing.T) {
	in := []model.ChatMessage{
		model.UserMessage("hi"),
		model.AssistantMessage("let me call", []model.ToolCall{{ID: "c1", Name: "ls", Arguments: "{}"}}),
		model.UserMessage("next"),
	}
	out, fixed := repairOrphanToolPairs(in)
	if fixed != 1 {
		t.Fatalf("期望补 1 个缺失工具结果，实际 fixed=%d", fixed)
	}
	// assistant 之后应紧跟一条 tool 结果（stub）
	if out[1].Role != model.RoleAssistant {
		t.Fatalf("out[1] 应为 assistant")
	}
	if out[2].Role != model.RoleTool || out[2].ToolCallID != "c1" {
		t.Fatalf("out[2] 应为 c1 的 stub tool 结果，实际 %+v", out[2])
	}
}

func TestRepairOrphanToolPairs_DropOrphanResult(t *testing.T) {
	in := []model.ChatMessage{
		model.UserMessage("hi"),
		model.ToolMessage("ghost", "x", "orphan result"),
	}
	out, fixed := repairOrphanToolPairs(in)
	if fixed != 1 {
		t.Fatalf("期望丢弃 1 个孤儿结果，实际 fixed=%d", fixed)
	}
	for _, m := range out {
		if m.Role == model.RoleTool {
			t.Fatalf("不应保留孤儿 tool 结果: %+v", m)
		}
	}
}

// ---- 归一化：合并相邻 user ----

func TestMergeConsecutiveUsers(t *testing.T) {
	in := []model.ChatMessage{
		model.UserMessage("a"),
		model.UserMessage("b"),
		model.AssistantMessage("ok", nil),
		model.UserMessage("c"),
	}
	out := mergeConsecutiveUsers(in)
	if len(out) != 3 {
		t.Fatalf("期望 3 条，实际 %d", len(out))
	}
	if out[0].Content != "a\n\nb" {
		t.Fatalf("前两条 user 应合并，实际 %q", out[0].Content)
	}
}

// ---- 归一化：多模态降级 ----

func TestMultimodalDowngrade(t *testing.T) {
	in := []model.ChatMessage{
		model.UserMessage("see"),
	}
	in[0].Images = []model.ImageRef{{URL: "http://x/y.png"}}
	out := multimodalDowngrade(in)
	if len(out[0].Images) != 0 {
		t.Fatalf("图片应被剥离")
	}
	if !strings.Contains(out[0].Content, "已移除 1 张图片") {
		t.Fatalf("应有降级说明，实际 %q", out[0].Content)
	}
}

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

	req := Request{CharBudget: 2000, HeadProtect: 2, TailRatio: 20, ToolResultMax: 1000}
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
	req := Request{CharBudget: 100000, HeadProtect: 3, TailRatio: 20, ToolResultMax: 1000}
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
	b := NewOptimizedBuilder(nil)
	hist := []model.ChatMessage{
		model.UserMessage("q1"),
		model.AssistantMessage("a1", nil),
		model.UserMessage("q2"),
	}
	out, _, err := b.BuildContext(Request{SystemPrompt: "SYS", History: hist, Model: ModelSpec{SupportsImages: true}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) > 0 && out[0].Role == model.RoleSystem {
		t.Fatalf("BuildContext 不应注入系统提示（应在 BuildRequest 时注入），实际首条为 system")
	}
	// 工具对无异常
}

func TestOptimizedBuilder_BuildRequestInjectsSystemOnce(t *testing.T) {
	b := NewOptimizedBuilder(nil)
	conv := []model.ChatMessage{
		model.UserMessage("q1"),
		model.AssistantMessage("a1", nil),
	}
	req := Request{SystemPrompt: "SYS", Model: ModelSpec{Model: "m", SupportsImages: true}}
	cr1, err := b.BuildRequest(conv, req)
	if err != nil {
		t.Fatal(err)
	}
	cr2, err := b.BuildRequest(conv, req)
	if err != nil {
		t.Fatal(err)
	}
	for _, cr := range []*model.ChatRequest{cr1, cr2} {
		if len(cr.Messages) == 0 || cr.Messages[0].Role != model.RoleSystem {
			t.Fatalf("首条应为 system")
		}
		if cr.Messages[0].Content != "SYS" {
			t.Fatalf("系统提示内容应为 SYS")
		}
		// system 只出现一次
		cnt := 0
		for _, m := range cr.Messages {
			if m.Role == model.RoleSystem {
				cnt++
			}
		}
		if cnt != 1 {
			t.Fatalf("系统提示应只出现一次，实际 %d", cnt)
		}
	}
	// 缓存命中：两次系统消息对象内容一致（hermes 式稳定前缀）
	if cr1.Messages[0].Content != cr2.Messages[0].Content {
		t.Fatalf("系统提示应在多次调用间保持稳定")
	}
}

func TestOptimizedBuilder_BuildRequestRepairsOrphans(t *testing.T) {
	b := NewOptimizedBuilder(nil)
	// 带一个无结果的 tool_call（模拟刚生成的 assistant 尚未补结果前的脏数据）
	conv := []model.ChatMessage{
		model.UserMessage("q"),
		model.AssistantMessage("let me", []model.ToolCall{{ID: "z1", Name: "f", Arguments: "{}"}}),
	}
	cr, err := b.BuildRequest(conv, Request{SystemPrompt: "S", Model: ModelSpec{SupportsImages: true}})
	if err != nil {
		t.Fatal(err)
	}
	// assistant 之后应紧跟补的 stub tool 结果（保证不破 OpenAI 约束）
	hasStub := false
	for i, m := range cr.Messages {
		if m.Role == model.RoleAssistant && m.HasToolCalls() {
			if i+1 < len(cr.Messages) && cr.Messages[i+1].Role == model.RoleTool {
				hasStub = true
			}
		}
	}
	if !hasStub {
		t.Fatalf("BuildRequest 应为缺失工具结果补 stub")
	}
}

// ---- 工厂 ----

func TestFactory_Default(t *testing.T) {
	b := Default()
	if b == nil {
		t.Fatal("Default() 不应返回 nil")
	}
	// 默认 builder 应可正常 BuildContext
	out, _, err := b.BuildContext(Request{SystemPrompt: "S", History: []model.ChatMessage{model.UserMessage("hi")}})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 1 {
		t.Fatalf("期望 1 条，实际 %d", len(out))
	}
}

func TestFactory_WithCustomCompactor(t *testing.T) {
	called := false
	custom := &stubCompactor{fn: func(hist []model.ChatMessage, req Request) ([]model.ChatMessage, *Report) {
		called = true
		return hist, &Report{Kept: len(hist)}
	}}
	b := NewBuilder(WithCompactor(custom))
	if _, _, err := b.BuildContext(Request{History: []model.ChatMessage{model.UserMessage("x")}}); err != nil {
		t.Fatal(err)
	}
	if !called {
		t.Fatal("自定义压缩引擎应被调用")
	}
}

// stubCompactor 测试用桩。
type stubCompactor struct{ fn func([]model.ChatMessage, Request) ([]model.ChatMessage, *Report) }

func (s *stubCompactor) Compact(h []model.ChatMessage, req Request) ([]model.ChatMessage, *Report) {
	return s.fn(h, req)
}

// TestTwoPhaseFlow 端到端验证 agent 实际走的通路：
// BuildContext（压缩+归一化，无 system）→ BuildRequest（注入系统提示+组装）。
func TestTwoPhaseFlow(t *testing.T) {
	b := NewOptimizedBuilder(nil)
	// 超预算历史：head + 中段大量废消息 + tail 工具组（必须原子保留）
	hist := []model.ChatMessage{
		model.UserMessage(strings.Repeat("head", 50)),
	}
	for i := 0; i < 30; i++ {
		hist = append(hist, model.UserMessage(strings.Repeat("junk", 400)))
	}
	hist = append(hist, model.AssistantMessage("call", []model.ToolCall{{ID: "k1", Name: "run", Arguments: "{}"}}))
	hist = append(hist, model.ToolMessage("k1", "run", strings.Repeat("out", 100)))

	conv, rpt, err := b.BuildContext(Request{
		SystemPrompt: "YOU ARE HELPER",
		History:      hist,
		Model:        ModelSpec{Model: "gpt", SupportsImages: true},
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
	// 组装：应注入 system 且 tail 工具组原子保留
	cr, err := b.BuildRequest(conv, Request{SystemPrompt: "YOU ARE HELPER", Model: ModelSpec{Model: "gpt", SupportsImages: true}})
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

// TestToolChoicePassthrough 验证 Request.ToolChoice 透传到 ChatRequest（auto-reviewer 用 "required"）。
func TestToolChoicePassthrough(t *testing.T) {
	b := NewBuilder()
	cr, err := b.BuildRequest(
		[]model.ChatMessage{model.UserMessage("hi")},
		Request{
			Model:      ModelSpec{Model: "gpt", MaxTokens: 8192},
			ToolChoice: "required",
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if cr.ToolChoice != "required" {
		t.Fatalf("ToolChoice 应透传 required，实际=%q", cr.ToolChoice)
	}
	if cr.Model != "gpt" || cr.MaxTokens != 8192 {
		t.Fatalf("模型规格应透传")
	}
	// 空 ToolChoice 不设置（下游序列化默认 auto），保证 worker 路径行为不变
	cr2, _ := b.BuildRequest([]model.ChatMessage{model.UserMessage("hi")}, Request{Model: ModelSpec{Model: "gpt"}})
	if cr2.ToolChoice != "" {
		t.Fatalf("空 ToolChoice 应保持空串，实际=%q", cr2.ToolChoice)
	}
}

// TestToolChoicePassthrough2 验证带工具的 request 正常携带 tool specs。
func TestToolChoicePassthrough2(t *testing.T) {
	b := NewBuilder()
	toolSpecs := jsonx.NewArray()
	toolSpecs.Add(jsonx.NewObject().Put("type", "function"))
	cr, err := b.BuildRequest(
		[]model.ChatMessage{model.UserMessage("hi")},
		Request{Model: ModelSpec{Model: "gpt", MaxTokens: 8192}, ToolSpecs: toolSpecs, ToolChoice: "required"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if cr.ToolChoice != "required" || cr.Tools == nil || cr.Tools.Size() != 1 {
		t.Fatalf("ToolChoice 与 ToolSpecs 应同时透传")
	}
}

// ---- 压缩引擎：token 预算模式（对齐 grok-build/hermes 的 token 预算语义）----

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
	req := Request{TokenBudget: 100, HeadProtect: 1, TailRatio: 20, ToolResultMax: 1000}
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
	out, rpt := c.Compact(hist, Request{TokenBudget: 500, HeadProtect: 1, TailRatio: 20, ToolResultMax: 1000})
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

// TestDefaultCompactor_ReSummaryChain 验证（P3 语义）：
//  1. 摘要器输入仅含原始中段 feed，旧摘要不再回喂（避免「摘要的摘要」链式退化）；
//  2. 旧摘要以原文形式原样保留在输出摘要块中；
//  3. 中段 user 查询被抽离为 <user_queries> 块保留，防止元数据雪崩；
//  4. 输出仅含一条 [历史摘要] 消息，内含旧摘要原文 + 新摘要 + <user_queries>。
func TestDefaultCompactor_ReSummaryChain(t *testing.T) {
	sum := &fakeSummarizer{}
	hist := []model.ChatMessage{
		model.UserMessage("head-q"),                              // head（保护）
		model.SystemMessage("[历史摘要]\nOLD SUMMARY"),            // 既有旧摘要（中段，应回喂）
		model.UserMessage("q-mid-1"),                             // user 查询（中段，应进 <user_queries>）
		model.UserMessage("q-mid-2"),                             // user 查询（中段）
		model.AssistantMessage("a-mid", nil),                    // feed（中段）
	}
	for i := 0; i < 20; i++ {
		hist = append(hist, model.UserMessage(strings.Repeat("j", 300))) // 大块中段，撑破预算
	}
	hist = append(hist, model.AssistantMessage("call", []model.ToolCall{{ID: "k1", Name: "run", Arguments: "{}"}}))
	hist = append(hist, model.ToolMessage("k1", "run", "r")) // tail 工具组（原子保留）

	req := Request{TokenBudget: 5000, HeadProtect: 1, TailRatio: 20, ToolResultMax: 1000, Summarizer: sum}
	out, rpt := NewDefaultCompactor(func(s string) int { return len(s) }).Compact(hist, req)

	if !sum.called {
		t.Fatal("应调用摘要器进行可再摘要")
	}
	if !rpt.Truncated || rpt.Compacted == 0 {
		t.Fatalf("应触发摘要折叠，Compacted=%d", rpt.Compacted)
	}
	// P3：摘要器输入应只含原始中段 feed（a-mid），不含旧摘要（旧摘要原样保留、不再二次摘要），不含 user 查询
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
	if foundQueryInInput {
		t.Fatal("user 查询不应进入摘要器输入（应单独保留为 <user_queries>）")
	}

	// 输出仅一条 [历史摘要] 系统消息，且其内包含新摘要与 <user_queries> 块
	summaryCount, summaryContent := 0, ""
	for _, m := range out {
		if m.Role == model.RoleSystem && strings.HasPrefix(m.Content, "[历史摘要]") {
			summaryCount++
			summaryContent = m.Content
		}
	}
	if summaryCount != 1 {
		t.Fatalf("输出应仅含 1 条 [历史摘要]，实际 %d", summaryCount)
	}
	if !strings.Contains(summaryContent, "NEW SUMMARY") {
		t.Fatal("摘要消息应包含新摘要文本")
	}
	if !strings.Contains(summaryContent, "<user_queries>") {
		t.Fatal("摘要消息应保留 <user_queries> 块")
	}
	for _, q := range []string{"q-mid-1", "q-mid-2"} {
		if !strings.Contains(summaryContent, q) {
			t.Fatalf("user 查询 %q 应保留在 <user_queries> 块中", q)
		}
	}
	if !strings.Contains(summaryContent, "OLD SUMMARY") {
		t.Fatal("旧摘要应以原文形式保留在输出摘要块中（P3：原样并入，不二次摘要）")
	}
}

// ---- 工厂：WithTokenEstimator 注入 ----

func TestFactory_WithTokenEstimator(t *testing.T) {
	est := func(s string) int { return len(s) }
	b := NewBuilder(WithTokenEstimator(est))
	hist := []model.ChatMessage{
		model.UserMessage("head"),
		model.UserMessage(strings.Repeat("m", 200)),
		model.AssistantMessage("c", []model.ToolCall{{ID: "t1", Name: "x", Arguments: "{}"}}),
		model.ToolMessage("t1", "x", "r"),
	}
	_, rpt, err := b.BuildContext(Request{History: hist, TokenBudget: 100, HeadProtect: 1, TailRatio: 20, ToolResultMax: 1000})
	if err != nil {
		t.Fatal(err)
	}
	if !rpt.Truncated {
		t.Fatal("WithTokenEstimator 应使 token 模式（len 估算）生效并触发压缩")
	}

	// 默认工厂（len/4 估算）对同一输入不应压缩，反向证明估算器被注入
	b2 := Default()
	_, rpt2, _ := b2.BuildContext(Request{History: hist, TokenBudget: 100, HeadProtect: 1, TailRatio: 20, ToolResultMax: 1000})
	if rpt2.Truncated {
		t.Fatal("默认工厂（len/4 估算）下 200 字符=50 token < 预算 100，不应压缩")
	}
}

