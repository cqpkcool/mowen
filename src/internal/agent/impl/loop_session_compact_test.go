package impl

import (
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 本文件守护「agent loop 长任务上下文压缩」（2026-09-09）：
// loop 路径历史上只在会话启动时压缩一次，长任务上下文无上限增长（实测单请求 97k tokens 后上游报错）。
// 以下用例覆盖：超预算触发、定期触发节奏、预算内不动、工具组原子性、推理链计入估算。

// countingBuilder 包装真实 builder，统计 BuildContext 调用次数（用于验证定期压缩节奏）。
type countingBuilder struct {
	inner buildmessage.MessageBuilder
	n     int
}

func (c *countingBuilder) BuildContext(req buildmessage.Request) ([]model.ChatMessage, *buildmessage.Report, error) {
	c.n++
	return c.inner.BuildContext(req)
}

func (c *countingBuilder) BuildRequest(msgs []model.ChatMessage, req buildmessage.Request) (*model.ChatRequest, error) {
	return c.inner.BuildRequest(msgs, req)
}

// newCompactSession 构造一个只用于压缩测试的最小 loopSessionState。
func newCompactSession(cfgSvc config.ConfigService, b buildmessage.MessageBuilder, msgs []model.ChatMessage) *loopSessionState {
	return &loopSessionState{
		agent:     &DefaultAgent{builder: b, tools: stubRegistry{}},
		req:       &agentsvc.AgentRequest{Worker: &daosvc.Worker{SystemPrompt: "sys"}, Session: &daosvc.WorkerSession{ID: "s1"}, Model: config.DefaultModelConfig(), Mode: "assistant"},
		out:       agentsvc.NOOP,
		sessionID: "s1",
		messages:  msgs,
		content:   &strings.Builder{},
		reasoning: &strings.Builder{},
		ctxCfg:    cfgSvc,
		cs:        newCompactState(cfgSvc),
	}
}

// bigDialogue 生成 n 轮「assistant(带工具调用) + tool 结果」的对话，每条约 size 字符。
func bigDialogue(n, size int) []model.ChatMessage {
	msgs := make([]model.ChatMessage, 0, n*2+1)
	msgs = append(msgs, model.UserMessage(strings.Repeat("任", size)))
	for i := 0; i < n; i++ {
		id := "call-" + itoa(i)
		msgs = append(msgs, model.ChatMessage{
			Role:      model.RoleAssistant,
			Content:   strings.Repeat("思", size/2),
			Reasoning: strings.Repeat("推理链", size/4),
			ToolCalls: []model.ToolCall{{ID: id, Type: "function", Name: "read_file", Arguments: `{"path":"` + strings.Repeat("a", size/2) + `"}`}},
		})
		msgs = append(msgs, model.ToolMessage(id, "read_file", strings.Repeat("结", size)))
	}
	return msgs
}

// assertNoOrphanToolResults 断言：任何 tool 结果消息都能在它之前找到对应的 assistant tool_calls。
// 拼错会直接导致 OpenAI 系接口 400，是压缩最危险的副作用。
func assertNoOrphanToolResults(t *testing.T, msgs []model.ChatMessage) {
	t.Helper()
	pending := map[string]bool{}
	for _, m := range msgs {
		if m.Role == model.RoleAssistant {
			for _, tc := range m.ToolCalls {
				pending[tc.ID] = true
			}
			continue
		}
		if m.Role != model.RoleTool {
			continue
		}
		if !pending[m.ToolCallID] {
			t.Fatalf("压缩后出现孤儿工具结果：toolCallID=%s 找不到对应的 assistant tool_calls", m.ToolCallID)
		}
	}
}

// TestMaybeCompactContext_OverBudget 超预算时必须压缩：条数与估算量均下降，且工具组不被拆散。
func TestMaybeCompactContext_OverBudget(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 400) // 极小预算，强制超预算
	ov.Put("contextCompactEvery", 0)  // 关闭定期，单独验证「超预算」分支
	cfgSvc := config.NewMergedConfig(base, ov)

	msgs := bigDialogue(12, 400)
	s := newCompactSession(cfgSvc, buildmessage.Default(), msgs)
	before := len(s.messages)
	beforeEst := buildmessage.EstimateMessagesTokens(s.messages)
	if beforeEst <= 400 {
		t.Fatalf("测试数据构造失败：估算 %d 应远超预算 400", beforeEst)
	}

	s.round = 1
	s.maybeCompactContext()

	if s.cs.compactCount != 1 {
		t.Fatalf("超预算应触发 1 次压缩，实际 cs.compactCount=%d", s.cs.compactCount)
	}
	if len(s.messages) >= before {
		t.Fatalf("压缩后条数应下降：before=%d after=%d", before, len(s.messages))
	}
	if got := buildmessage.EstimateMessagesTokens(s.messages); got >= beforeEst {
		t.Fatalf("压缩后估算量应下降：before=%d after=%d", beforeEst, got)
	}
	assertNoOrphanToolResults(t, s.messages)
	// 最近一条（最新工具结果）必须仍在 tail 保护内，否则模型会「失忆」刚做完的事。
	last := s.messages[len(s.messages)-1]
	if last.Role != model.RoleTool {
		t.Fatalf("压缩后最后一条应为最近的工具结果，实际 role=%s", last.Role)
	}
}

// TestMaybeCompactContext_NotDueWithinBudget 预算内且未到压缩间隔时，不得改动任何消息。
func TestMaybeCompactContext_NotDueWithinBudget(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 5_000_000) // 极大预算：永不超
	ov.Put("contextCompactEvery", 5)
	cfgSvc := config.NewMergedConfig(base, ov)

	msgs := bigDialogue(6, 200)
	s := newCompactSession(cfgSvc, buildmessage.Default(), msgs)
	before := len(s.messages)
	s.round = 1 // 1 - 0 < 5，未到期
	s.maybeCompactContext()
	if s.cs.compactCount != 0 || len(s.messages) != before {
		t.Fatalf("预算内且未到期不应压缩：cs.compactCount=%d, %d→%d", s.cs.compactCount, before, len(s.messages))
	}
}

// TestMaybeCompactContext_PeriodicCadence 定期压缩节奏：每 N 轮才调用一次 BuildContext，不重复压。
func TestMaybeCompactContext_PeriodicCadence(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 5_000_000) // 预算内，只验证定期分支
	ov.Put("contextCompactEvery", 3)
	cfgSvc := config.NewMergedConfig(base, ov)

	cb := &countingBuilder{inner: buildmessage.Default()}
	// 对话需超过 minCompactableTokens(5000) 下限，否则周期性 tick 也会因「无需压缩」而跳过（对齐 grok-build）。
	s := newCompactSession(cfgSvc, cb, bigDialogue(14, 200))

	// round=1,2：未到期 → 不调用；round=3：到期 → 调用一次；
	// round=4：距上次 1 轮 → 不调用；round=6：距上次 3 轮 → 再调用一次。
	want := []struct {
		round int
		calls int
	}{
		{1, 0}, {2, 0}, {3, 1}, {4, 1}, {6, 2},
	}
	for _, w := range want {
		s.round = w.round
		s.maybeCompactContext()
		if cb.n != w.calls {
			t.Fatalf("round=%d 时 BuildContext 调用次数应为 %d，实际 %d", w.round, w.calls, cb.n)
		}
	}
}

// TestMaybeCompactContext_RespectsZeroBudget 预算为 0（配置缺失）时压缩护栏整体关闭，不误伤消息。
func TestMaybeCompactContext_RespectsZeroBudget(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 0)
	ov.Put("contextCharBudget", 0)
	cfgSvc := config.NewMergedConfig(base, ov)

	s := newCompactSession(cfgSvc, buildmessage.Default(), bigDialogue(6, 400))
	before := len(s.messages)
	s.round = 99
	s.maybeCompactContext()
	if s.cs.compactCount != 0 || len(s.messages) != before {
		t.Fatalf("预算为 0 时不应压缩：cs.compactCount=%d, %d→%d", s.cs.compactCount, before, len(s.messages))
	}
}

// TestEstimateMessagesTokensCountsReasoning 估算必须计入推理链：
// 此前 reasoning 完全漏算，是「估算 9k < 预算 48k 而实际 prompt 已 97k」的直接成因。
func TestEstimateMessagesTokensCountsReasoning(t *testing.T) {
	body := strings.Repeat("a", 4000)
	withReasoning := []model.ChatMessage{{
		Role:      model.RoleAssistant,
		Content:   body,
		Reasoning: body,
	}}
	without := []model.ChatMessage{{Role: model.RoleAssistant, Content: body}}
	if got, want := buildmessage.EstimateMessagesTokens(withReasoning), 2*buildmessage.EstimateMessagesTokens(without); got != want {
		t.Fatalf("含推理链的估算应为 %d，实际 %d（reasoning 未计入？）", want, got)
	}
}

// TestMaybeCompactContext_ReasoningTriggersCompression 端到端：仅靠 reasoning 撑大的上下文也须触发压缩
// （模拟长任务 thinking=maximum 场景）。
func TestMaybeCompactContext_ReasoningTriggersCompression(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 400)
	ov.Put("contextCompactEvery", 0)
	cfgSvc := config.NewMergedConfig(base, ov)

	msgs := make([]model.ChatMessage, 0, 20)
	for i := 0; i < 20; i++ {
		msgs = append(msgs, model.ChatMessage{
			Role:      model.RoleAssistant,
			Content:   "ok",
			Reasoning: strings.Repeat("推", 500), // 每条仅推理链就 ~1500 字节 ≈ 375 tokens
		})
	}
	s := newCompactSession(cfgSvc, buildmessage.Default(), msgs)
	if est := buildmessage.EstimateMessagesTokens(msgs); est <= 400 {
		t.Fatalf("测试数据构造失败：估算 %d 应超预算 400", est)
	}
	s.round = 1
	s.maybeCompactContext()
	if s.cs.compactCount != 1 {
		t.Fatalf("仅由推理链撑大的上下文也应触发压缩，actual cs.compactCount=%d", s.cs.compactCount)
	}
	if len(s.messages) >= len(msgs) {
		t.Fatalf("压缩后条数应下降：%d→%d", len(msgs), len(s.messages))
	}
}

// forcedShrinkBuilder 测试专用 mock：无论预算如何，BuildContext 直接返回历史的前一半消息，
// 制造「压缩有效且节省可观」的假象（saved ≈ est/2，必超过最小节省阈值）。
type forcedShrinkBuilder struct {
	inner buildmessage.MessageBuilder
	n     int
}

func (b *forcedShrinkBuilder) BuildContext(req buildmessage.Request) ([]model.ChatMessage, *buildmessage.Report, error) {
	b.n++
	half := len(req.History) / 2
	if half < 1 {
		half = len(req.History)
	}
	out := append([]model.ChatMessage{}, req.History[:half]...)
	return out, &buildmessage.Report{Truncated: true, Dropped: len(req.History) - half}, nil
}

func (b *forcedShrinkBuilder) BuildRequest(msgs []model.ChatMessage, req buildmessage.Request) (*model.ChatRequest, error) {
	return b.inner.BuildRequest(msgs, req)
}

// nearNoopBuilder 测试专用 mock：BuildContext 几乎不压缩（只删最后 1 条），制造「省不足阈值」的假象，
// 用于验证最小节省阈值护栏触发放弃。
type nearNoopBuilder struct {
	inner buildmessage.MessageBuilder
	n     int
}

func (b *nearNoopBuilder) BuildContext(req buildmessage.Request) ([]model.ChatMessage, *buildmessage.Report, error) {
	b.n++
	out := append([]model.ChatMessage{}, req.History...)
	if len(out) > 1 {
		out = out[:len(out)-1]
	}
	return out, &buildmessage.Report{Truncated: true, Dropped: 1}, nil
}

func (b *nearNoopBuilder) BuildRequest(msgs []model.ChatMessage, req buildmessage.Request) (*model.ChatRequest, error) {
	return b.inner.BuildRequest(msgs, req)
}

// TestMaybeCompactContext_TriggerPercent 百分比阈值（reserve headroom）生效：
// 当 est 落在 (预算×阈值, 预算] 区间（即尚未硬超预算）时，也应触发压缩；阈值由配置控制而非硬预算。
func TestMaybeCompactContext_TriggerPercent(t *testing.T) {
	msgs := bigDialogue(10, 200) // 估算约 4700 token
	base := config.NewAiManagementConfig(t.TempDir())

	// 高阈值（0.99）→ 等效硬预算：est 未超阈值，不触发。
	ovHigh := jsonx.NewObject()
	ovHigh.Put("contextTokenBudget", 10000)
	ovHigh.Put("contextCompactEvery", 0)
	ovHigh.Put("contextCompactTriggerPercent", 0.99)
	sHigh := newCompactSession(config.NewMergedConfig(base, ovHigh), &forcedShrinkBuilder{inner: buildmessage.Default()}, append([]model.ChatMessage{}, msgs...))
	sHigh.round = 1
	sHigh.maybeCompactContext()
	if sHigh.cs.compactCount != 0 {
		t.Fatalf("高阈值(0.99)下 est 未超阈值不应压缩，cs.compactCount=%d", sHigh.cs.compactCount)
	}

	// 低阈值（0.4）→ est 远超阈值，触发压缩（即便硬预算 10000 远未触及）。
	ovLow := jsonx.NewObject()
	ovLow.Put("contextTokenBudget", 10000)
	ovLow.Put("contextCompactEvery", 0)
	ovLow.Put("contextCompactTriggerPercent", 0.4)
	sLow := newCompactSession(config.NewMergedConfig(base, ovLow), &forcedShrinkBuilder{inner: buildmessage.Default()}, append([]model.ChatMessage{}, msgs...))
	sLow.round = 1
	sLow.maybeCompactContext()
	if sLow.cs.compactCount != 1 {
		t.Fatalf("低阈值(0.4)下 est 超阈值应触发压缩，cs.compactCount=%d", sLow.cs.compactCount)
	}
	if len(sLow.messages) >= len(msgs) {
		t.Fatalf("触发后条数应下降：%d→%d", len(msgs), len(sLow.messages))
	}
}

// TestMaybeCompactContext_MinSavedThreshold 最小节省阈值护栏：压缩后节省 token 不足阈值时放弃本次压缩，
// 不改动内存消息、不增加 cs.compactCount（对应 grok-build min_compactable_tokens 思想，防抖动）。
func TestMaybeCompactContext_MinSavedThreshold(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 10000)
	ov.Put("contextCompactEvery", 0)             // 关闭定期，仅验证超阈值分支
	ov.Put("contextCompactTriggerPercent", 0.4)  // 阈值 4000，est≈4700 触发
	ov.Put("contextCompactMinSavedTokens", 2000) // 最小节省 2000
	cfgSvc := config.NewMergedConfig(base, ov)

	msgs := bigDialogue(10, 200)
	s := newCompactSession(cfgSvc, &nearNoopBuilder{inner: buildmessage.Default()}, msgs)
	before := len(s.messages)
	s.round = 1
	s.maybeCompactContext()

	// 触发了 BuildContext（证明 over 判断生效），但省不足 → 放弃。
	if s.agent.builder.(*nearNoopBuilder).n != 1 {
		t.Fatalf("应调用一次 BuildContext 后判定省不足，实际 n=%d", s.agent.builder.(*nearNoopBuilder).n)
	}
	if s.cs.compactCount != 0 {
		t.Fatalf("省不足阈值应放弃压缩，cs.compactCount=%d", s.cs.compactCount)
	}
	if len(s.messages) != before {
		t.Fatalf("放弃压缩后消息不应被改动：%d→%d", before, len(s.messages))
	}
}

// stubSumm 测试用摘要器：返回固定文本，统计调用次数。
type stubSumm struct {
	summary string
	calls   int
}

func (s *stubSumm) Summarize([]model.ChatMessage) string {
	s.calls++
	return s.summary
}

// TestMaybeCompactContext_FullReplaceCompresses 端到端（FullReplace 默认）：摘要器可用时整段对话被折叠为单条
// system 摘要消息，替换全部历史；条数收缩为 1。
func TestMaybeCompactContext_FullReplaceCompresses(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 400) // 极小预算，强制超预算
	ov.Put("contextCompactEvery", 0)
	cfgSvc := config.NewMergedConfig(base, ov)

	stub := &stubSumm{summary: "简短摘要内容"}
	msgs := bigDialogue(12, 400)
	s := newCompactSession(cfgSvc, buildmessage.Default(), msgs)
	s.summarizer = stub // 注入非空摘要器 → 走 fullreplace 路径
	s.round = 1
	s.maybeCompactContext()

	if s.cs.compactCount != 1 {
		t.Fatalf("fullreplace 应压缩 1 次，actual compactCount=%d", s.cs.compactCount)
	}
	if stub.calls < 1 {
		t.Fatalf("fullreplace 应调用一次摘要器，actual calls=%d", stub.calls)
	}
	if len(s.messages) < 1 {
		t.Fatalf("fullreplace 后应至少剩 1 条摘要，actual %d 条", len(s.messages))
	}
	last := s.messages[0]
	if last.Role != model.RoleSystem || !strings.HasPrefix(last.Content, "[历史摘要]") {
		t.Fatalf("fullreplace 摘要应为 system 角色且以 [历史摘要] 开头，got role=%s content=%q", last.Role, last.Content)
	}
	// 回归：压缩不得把 user 角色全部抹掉（否则模型端 400 "No user query found in messages."）。
	if !hasUserMessage(s.messages) {
		t.Fatal("fullreplace 压缩后必须仍保留至少一条 user 消息")
	}
}

// TestMaybeCompactContext_FullReplaceRatioGuard 比例护栏（对齐 grok-build max_reduction_ratio=0.8）：
// 摘要器返回「近全文」的退化摘要（压缩后体量 > 80% 原体量）→ 视为「没压够」而放弃本次压缩，消息不变。
func TestMaybeCompactContext_FullReplaceRatioGuard(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 400)
	ov.Put("contextCompactEvery", 0)
	cfgSvc := config.NewMergedConfig(base, ov)

	// 退化摘要：返回近全文的超大摘要，压缩后体量 > 80% 原体量 → 比例护栏应拒绝。
	stub := &stubSumm{summary: strings.Repeat("x", 40000)}
	msgs := bigDialogue(12, 400)
	s := newCompactSession(cfgSvc, buildmessage.Default(), msgs)
	s.summarizer = stub
	before := len(s.messages)
	s.round = 1
	s.maybeCompactContext()

	if s.cs.compactCount != 0 {
		t.Fatalf("退化摘要应被比例护栏拒绝，compactCount=%d", s.cs.compactCount)
	}
	if len(s.messages) != before {
		t.Fatalf("比例护栏拒绝后消息不应改动：%d→%d", before, len(s.messages))
	}
}

// TestMaybeCompactContext_CooldownAfterFutile 冷却：一次无意义压缩（省不足）后进入冷却期，
// 冷却期内即便仍超阈值也不重复空转 BuildContext，直到定期节奏再次重试点。
func TestMaybeCompactContext_CooldownAfterFutile(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 10000)
	ov.Put("contextCompactEvery", 3)            // 每 3 轮定期
	ov.Put("contextCompactTriggerPercent", 0.4) // 阈值 4000，est≈4700 始终 over
	ov.Put("contextCompactMinSavedTokens", 2000)
	cfgSvc := config.NewMergedConfig(base, ov)

	cb := &nearNoopBuilder{inner: buildmessage.Default()}
	s := newCompactSession(cfgSvc, cb, bigDialogue(10, 200))

	// round=1 触发一次（省不足→放弃，记冷却）；2,3 冷却期早退；4 冷却解除，再次重试点（再放弃）。
	want := []struct {
		round int
		calls int
	}{
		{1, 1}, {2, 1}, {3, 1}, {4, 2},
	}
	for _, w := range want {
		s.round = w.round
		s.maybeCompactContext()
		if cb.n != w.calls {
			t.Fatalf("round=%d 时 BuildContext 调用次数应为 %d，实际 %d", w.round, w.calls, cb.n)
		}
	}
	if s.cs.compactCount != 0 {
		t.Fatalf("全程省不足，cs.compactCount 应为 0，实际 %d", s.cs.compactCount)
	}
}

// TestMaybeCompactContext_PeriodicRequiresNewTokens P1-2：周期性压缩必须与「是否真的需要」解耦。
//
// 旧行为是「每 compactEvery 轮无条件压一次」。上下文毫无增长时仍压，既白烧一次摘要调用，
// 又凭空制造一次失忆机会（每次压缩都是「压缩→失忆→重建交付物」死循环的潜在扳机）。
// 新增门槛：距上次压缩以来新增 token 不足 compactMinNewTokens 则跳过。
func TestMaybeCompactContext_PeriodicRequiresNewTokens(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 3000) // 小预算 → 必然超预算，压缩会真正生效
	ov.Put("contextCompactEvery", 2)
	ov.Put("contextCompactMinNewTokens", 4000)
	cfgSvc := config.NewMergedConfig(base, ov)

	cb := &countingBuilder{inner: buildmessage.Default()}
	s := newCompactSession(cfgSvc, cb, bigDialogue(20, 200))

	// 第 1 次：超预算 → 压缩成功，并记录「压缩后规模」作为下次判断净新增的基线。
	s.round = 2
	s.maybeCompactContext()
	if s.cs.compactCount != 1 {
		t.Fatalf("超预算应压缩 1 次，got %d", s.cs.compactCount)
	}
	if s.cs.lastCompactTokens <= 0 {
		t.Fatalf("压缩成功后应记录基线 lastCompactTokens，got %d", s.cs.lastCompactTokens)
	}

	// 第 2 次：轮数已到，但上下文没有任何新增 → 应跳过（不再周期性空压）。
	callsBefore := cb.n
	s.round = 4
	s.maybeCompactContext()
	if cb.n != callsBefore {
		t.Fatalf("上下文未增长时周期性压缩应跳过（P1-2），但仍调用了 BuildContext（%d→%d）", callsBefore, cb.n)
	}
	if s.cs.compactCount != 1 {
		t.Fatalf("跳过后压缩计数不应增加，got %d", s.cs.compactCount)
	}
}
