package impl

import (
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/compaction"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 本文件守护「agent loop 长任务上下文压缩」（2026-09-09）：
// loop 路径历史上只在会话启动时压缩一次，长任务上下文无上限增长（实测单请求 97k tokens 后上游报错）。
// 以下用例覆盖：越线必压、压完仍越线就继续压、预算内不动、压完变大回滚、工具组原子性、推理链计入估算。

// countingBuilder 包装真实压缩门面，统计 BuildContext 调用次数（用于验证定期压缩节奏）。
type countingBuilder struct {
	inner compaction.ContextBuilder
	n     int
}

func (c *countingBuilder) BuildContext(req buildmessage.Request) ([]model.ChatMessage, *buildmessage.Report, error) {
	c.n++
	return c.inner.BuildContext(req)
}

// newCompactSession 构造一个只用于压缩测试的最小 loopSessionState。
func newCompactSession(cfgSvc config.ConfigService, c compaction.ContextBuilder, msgs []model.ChatMessage) *loopSessionState {
	return &loopSessionState{
		agent:     &DefaultAgent{builder: buildmessage.Default(), compactSvc: compaction.New(), compactBuilder: c, tools: stubRegistry{}},
		req:       &agentsvc.AgentRequest{Worker: &daosvc.Worker{SystemPrompt: "sys"}, Session: &daosvc.WorkerSession{ID: "s1"}, Model: config.DefaultModelConfig(), Mode: "assistant"},
		out:       agentsvc.NOOP,
		sessionID: "s1",
		messages:  msgs,
		content:   &strings.Builder{},
		reasoning: &strings.Builder{},
		ctxCfg:    cfgSvc,
		cs:        compaction.NewState(cfgSvc),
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
	cfgSvc := config.NewMergedConfig(base, ov)

	msgs := bigDialogue(12, 400)
	s := newCompactSession(cfgSvc, compaction.New(), msgs)
	before := len(s.messages)
	beforeEst := buildmessage.EstimateMessagesTokens(s.messages)
	if beforeEst <= 400 {
		t.Fatalf("测试数据构造失败：估算 %d 应远超预算 400", beforeEst)
	}

	s.round = 1
	s.maybeCompactContext()

	if s.cs.CompactCount != 1 {
		t.Fatalf("超预算应触发 1 次压缩，实际 cs.compactCount=%d", s.cs.CompactCount)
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

// TestMaybeCompactContext_NotDueWithinBudget 水位未越过「预算 × 触发比例」这条线时，不得改动任何消息。
func TestMaybeCompactContext_NotDueWithinBudget(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 5_000_000) // 极大预算：阈值 4_250_000，永不越线
	cfgSvc := config.NewMergedConfig(base, ov)

	msgs := bigDialogue(6, 200)
	s := newCompactSession(cfgSvc, compaction.New(), msgs)
	before := len(s.messages)
	s.round = 1
	s.maybeCompactContext()
	if s.cs.CompactCount != 0 || len(s.messages) != before {
		t.Fatalf("未超阈值不应压缩：cs.compactCount=%d, %d→%d", s.cs.CompactCount, before, len(s.messages))
	}
}

// TestMaybeCompactContext_KeepsActingWhileOverThreshold 越线就压，压完仍越线就下一轮再压。
//
// 这条是 2026-09-23 裁定的**正面**断言：截图那格「水位 131%（89178/68000）却未压缩（cooldown）」的病因，
// 就是旧判据在阈值之前还排着冷却/定期/规模下限三道闸，越是需要动手的那一档越被挡下。
// 阈值刻意设得极低（500），使 forcedShrink 每轮砍半后**仍然**超线 ⇒ 每一轮都必须真的再压一次。
func TestMaybeCompactContext_KeepsActingWhileOverThreshold(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 10000)
	ov.Put("contextCompactTriggerPercent", 0.05) // 阈值 500
	cfgSvc := config.NewMergedConfig(base, ov)

	cb := &forcedShrinkBuilder{}
	s := newCompactSession(cfgSvc, cb, bigDialogue(10, 200))

	for round := 1; round <= 3; round++ {
		s.round = round
		s.maybeCompactContext()
		if cb.n != round {
			t.Fatalf("round=%d 应压第 %d 次，实际 BuildContext 调了 %d 次（冷却/定期闸不得复活）", round, round, cb.n)
		}
	}
	if s.cs.CompactCount != 3 {
		t.Fatalf("三轮各压一次，compactCount 应为 3，实际 %d", s.cs.CompactCount)
	}
}

// TestMaybeCompactContext_RespectsZeroBudget 预算取不到（显式 0，且窗口/字符预算都被清零）时，
// 压缩能力整体关闭：不烧调用、不误伤消息。
//
// 三条都得清，否则 merged 会按「窗口×0.85」把预算推导回来（P0-1），那条分支就不是本用例钉的对象。
func TestMaybeCompactContext_RespectsZeroBudget(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 0)
	ov.Put("contextCharBudget", 0)
	ov.Put("contextMaxTokens", 0)
	cfgSvc := config.NewMergedConfig(base, ov)

	cb := &countingBuilder{inner: compaction.New()}
	s := newCompactSession(cfgSvc, cb, bigDialogue(6, 400))
	before := len(s.messages)
	s.round = 99
	s.maybeCompactContext()
	if cb.n != 0 {
		t.Fatalf("无预算时不应调用 BuildContext，实际 %d 次", cb.n)
	}
	if s.cs.CompactCount != 0 || len(s.messages) != before {
		t.Fatalf("预算为 0 时不应压缩：cs.compactCount=%d, %d→%d", s.cs.CompactCount, before, len(s.messages))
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
	cfgSvc := config.NewMergedConfig(base, ov)

	msgs := make([]model.ChatMessage, 0, 20)
	for i := 0; i < 20; i++ {
		msgs = append(msgs, model.ChatMessage{
			Role:      model.RoleAssistant,
			Content:   "ok",
			Reasoning: strings.Repeat("推", 500), // 每条仅推理链就 ~1500 字节 ≈ 375 tokens
		})
	}
	s := newCompactSession(cfgSvc, compaction.New(), msgs)
	if est := buildmessage.EstimateMessagesTokens(msgs); est <= 400 {
		t.Fatalf("测试数据构造失败：估算 %d 应超预算 400", est)
	}
	s.round = 1
	s.maybeCompactContext()
	if s.cs.CompactCount != 1 {
		t.Fatalf("仅由推理链撑大的上下文也应触发压缩，actual cs.compactCount=%d", s.cs.CompactCount)
	}
	if len(s.messages) >= len(msgs) {
		t.Fatalf("压缩后条数应下降：%d→%d", len(msgs), len(s.messages))
	}
}

// forcedShrinkBuilder 测试专用 mock：无论预算如何，BuildContext 直接返回历史的前一半消息，
// 每轮把条数与估算量都砍半（用于钉「压完仍超线时下一轮继续压」的节奏）。
type forcedShrinkBuilder struct {
	n int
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

// nearNoopBuilder 测试专用 mock：BuildContext 几乎不压缩（只删最后 1 条），制造「省得很少」的结果，
// 用于验证收缩护栏退出后「省得少也提交、且不留冷却」。
type nearNoopBuilder struct {
	n int
}

func (b *nearNoopBuilder) BuildContext(req buildmessage.Request) ([]model.ChatMessage, *buildmessage.Report, error) {
	b.n++
	out := append([]model.ChatMessage{}, req.History...)
	if len(out) > 1 {
		out = out[:len(out)-1]
	}
	return out, &buildmessage.Report{Truncated: true, Dropped: 1}, nil
}

// TestMaybeCompactContext_TriggerPercent 百分比阈值（reserve headroom）生效：
// 当 est 落在 (预算×阈值, 预算] 区间（即尚未硬超预算）时，也应触发压缩；阈值由配置控制而非硬预算。
func TestMaybeCompactContext_TriggerPercent(t *testing.T) {
	msgs := bigDialogue(10, 200) // 估算约 4700 token
	base := config.NewAiManagementConfig(t.TempDir())

	// 高阈值（0.99）→ 等效硬预算：est 未超阈值，不触发。
	ovHigh := jsonx.NewObject()
	ovHigh.Put("contextTokenBudget", 10000)
	ovHigh.Put("contextCompactTriggerPercent", 0.99)
	sHigh := newCompactSession(config.NewMergedConfig(base, ovHigh), &forcedShrinkBuilder{}, append([]model.ChatMessage{}, msgs...))
	sHigh.round = 1
	sHigh.maybeCompactContext()
	if sHigh.cs.CompactCount != 0 {
		t.Fatalf("高阈值(0.99)下 est 未超阈值不应压缩，cs.compactCount=%d", sHigh.cs.CompactCount)
	}

	// 低阈值（0.4）→ est 远超阈值，触发压缩（即便硬预算 10000 远未触及）。
	ovLow := jsonx.NewObject()
	ovLow.Put("contextTokenBudget", 10000)
	ovLow.Put("contextCompactTriggerPercent", 0.4)
	sLow := newCompactSession(config.NewMergedConfig(base, ovLow), &forcedShrinkBuilder{}, append([]model.ChatMessage{}, msgs...))
	sLow.round = 1
	sLow.maybeCompactContext()
	if sLow.cs.CompactCount != 1 {
		t.Fatalf("低阈值(0.4)下 est 超阈值应触发压缩，cs.compactCount=%d", sLow.cs.CompactCount)
	}
	if len(sLow.messages) >= len(msgs) {
		t.Fatalf("触发后条数应下降：%d→%d", len(msgs), len(sLow.messages))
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
//
// 阶梯（P2）上线后这一级不再是「超预算后唯一会动手的那一级」：第 3 级（丢中段，不调模型）在它前面。
// 所以这里用 countingBuilder 包一层真引擎——该包装不实现 dropMid，第 3 级按能力探测跳过，
// 本用例钉的就剩第 4 级自己的产出形状（[历史摘要] 在第 0 条、仍留有 user 消息）。
// 「第 3 级已经更省时不该被第 4 级顶掉」由 compaction 包的阶梯用例钉，两条各管一层。
//
// 档位刻意钉成 observe：本用例的对象是**第 4 级自己的产出形状**，而默认档 clip 会在这之后
// 把残料再裁一轮并把 last_stage 改成 enforce_clip（最后动这份数据的是谁）。clip 那一刀由
// TestMaybeCompactContext_ClipTrimsResidueAfterRollback 钉，两条各管一层。
func TestMaybeCompactContext_FullReplaceCompresses(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 400) // 极小预算，强制超预算
	ov.Put("contextEnforcement", compaction.EnforceObserve)
	cfgSvc := config.NewMergedConfig(base, ov)

	stub := &stubSumm{summary: "简短摘要内容"}
	msgs := bigDialogue(12, 400)
	cb := &countingBuilder{inner: compaction.New()}
	s := newCompactSession(cfgSvc, cb, msgs)
	s.summarizer = stub // 注入非空摘要器 → 走 fullreplace 路径
	s.round = 1
	rep := s.maybeCompactContext()

	if s.cs.CompactCount != 1 {
		t.Fatalf("fullreplace 应压缩 1 次，actual compactCount=%d", s.cs.CompactCount)
	}
	if stub.calls != 1 || cb.n != 1 {
		t.Fatalf("只应走到第 4 级一次：摘要器 %d 次、BuildContext %d 次", stub.calls, cb.n)
	}
	if rep.Stage != compaction.StageSummarizeAll {
		t.Fatalf("last_stage 应为 %q，实际 %q", compaction.StageSummarizeAll, rep.Stage)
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

// growBuilder 制造「条数收缩、体量反而变大」的退化压缩：摘要器吐回一份比原文更肥的内容。
// 用于钉住唯一保留的底线——压缩不得让上下文变大。
type growBuilder struct {
	n int
}

func (b *growBuilder) BuildContext(req buildmessage.Request) ([]model.ChatMessage, *buildmessage.Report, error) {
	b.n++
	// 只留 1 条：先过掉「条数没减少」那道判断，再用超大内容把 est 顶到压缩前之上。
	return []model.ChatMessage{model.UserMessage(strings.Repeat("肥", 40000))},
		&buildmessage.Report{Truncated: true, Dropped: len(req.History) - 1}, nil
}

// TestMaybeCompactContext_RollbackWhenCompactionGrows 「压完不得变大」是压缩的定义性底线，与阈值无关：
// 退化摘要虽然收缩了条数，但估算量反而上涨 ⇒ 回滚、不提交、不计入压缩次数。
//
// 护栏（0.8 收缩比例）退出判据后，这一条是防「每轮白烧一次摘要、水位反而上涨」的唯一屏障：
// 一旦提交变大的结果，下一轮必然再次满足阈值，就成了真正的死循环。
//
// 档位钉成 observe：本用例钉的是「阶梯会不会把变大那份提交出去」。默认档 clip 会在回滚之后
// 另起一刀（裁的是**回滚后剩下的原样那份**，与变大那份无关），那一路由
// TestMaybeCompactContext_ClipTrimsResidueAfterRollback 钉。
func TestMaybeCompactContext_RollbackWhenCompactionGrows(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 400) // 极小预算：判据必然成立，直连执行层
	ov.Put("contextEnforcement", compaction.EnforceObserve)
	cfgSvc := config.NewMergedConfig(base, ov)

	gb := &growBuilder{}
	msgs := bigDialogue(6, 200)
	s := newCompactSession(cfgSvc, gb, msgs)
	before := len(s.messages)
	beforeEst := buildmessage.EstimateMessagesTokens(s.messages)
	s.round = 1

	rep := s.maybeCompactContext()
	if rep.Acted || rep.Blocked != compaction.BlockedWouldGrow {
		t.Fatalf("变大的压缩应回滚并报 would_grow，实际 acted=%v blocked=%s", rep.Acted, rep.Blocked)
	}
	if gb.n != 1 {
		t.Fatalf("判据成立就该尝试一次压缩（回滚发生在提交之前），实际 BuildContext %d 次", gb.n)
	}
	if rep.EstAfter != beforeEst {
		t.Fatalf("回滚那份就是原样发出的那份，est_after 必须等于 est_before：%d vs %d", rep.EstAfter, beforeEst)
	}
	if rep.WouldBeAfter <= beforeEst {
		t.Fatalf("报告应如实给出变大后那份的大小：before=%d wouldBe=%d", beforeEst, rep.WouldBeAfter)
	}
	if s.cs.CompactCount != 0 {
		t.Fatalf("回滚不应计入压缩次数，compactCount=%d", s.cs.CompactCount)
	}
	if len(s.messages) != before {
		t.Fatalf("回滚后消息不应改动：%d→%d", before, len(s.messages))
	}
}

// TestMaybeCompactContext_ClipTrimsResidueAfterRollback 默认档（clip）在会话这条腿上的形状：
// 阶梯那一级「压完变大」的结果照旧不提交（上面的回滚底线一动不动），但回滚之后剩下的那份原样
// 历史仍在阈值之上 ⇒ 保底按完整组硬裁。这一条钉的是**档位真的接到了这条腿**——阶梯与保底的
// 各自语义都在 compaction 包里钉，而「配置默认值有没有走到 maybeCompactContext」只能在这里钉
// （历史上「面板上填了等于没填」的那类缺陷就长这样）。
func TestMaybeCompactContext_ClipTrimsResidueAfterRollback(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 400) // 极小预算：判据必然成立
	cfgSvc := config.NewMergedConfig(base, ov)

	gb := &growBuilder{}
	msgs := bigDialogue(12, 400)
	s := newCompactSession(cfgSvc, gb, msgs)
	before := len(s.messages)
	beforeEst := buildmessage.EstimateMessagesTokens(s.messages)
	s.round = 1

	rep := s.maybeCompactContext()
	if !rep.Acted || rep.Stage != compaction.StageEnforceClip || rep.Blocked != "" {
		t.Fatalf("阶梯回滚后应由保底接管并清空 blocked：acted=%v stage=%q blocked=%q", rep.Acted, rep.Stage, rep.Blocked)
	}
	if gb.n != 1 {
		t.Fatalf("第 4 级仍只该试一次（保底不调模型）：BuildContext %d 次", gb.n)
	}
	// 「变大那份没提交」这条底线不因保底而松动：growBuilder 吐的是单条 4 万字 user，一条都不该出现。
	for _, m := range s.messages {
		if len([]rune(m.Content)) > 400 {
			t.Fatalf("把摘要回滚掉的那份肥结果被提交了出去：role=%s 字数=%d", m.Role, len([]rune(m.Content)))
		}
	}
	if rep.WouldBeAfter <= beforeEst {
		t.Fatalf("变大那份的大小仍要如实留痕（回滚与保底是两件事）：before=%d wouldBe=%d", beforeEst, rep.WouldBeAfter)
	}
	if rep.EstAfter >= rep.EstBefore || len(s.messages) >= before {
		t.Fatalf("保底应真裁掉整组：%d→%d 条、读数 %d→%d", before, len(s.messages), rep.EstBefore, rep.EstAfter)
	}
	if s.cs.CompactCount != 1 {
		t.Fatalf("裁动了就算一次压缩（下一轮的冷却/计数按它走）：compactCount=%d", s.cs.CompactCount)
	}
	if s.messages[0].Role != model.RoleUser {
		t.Fatal("打头 user 被裁了：模型端会报 No user query found in messages")
	}
	if last := s.messages[len(s.messages)-1]; last.Role != model.RoleTool {
		t.Fatalf("尾部保护窗内最新那条工具结果必须还在，got role=%s", last.Role)
	}
	assertNoOrphanToolResults(t, s.messages)
}

// TestMaybeCompactContext_FutileSavesStillCommitAndDoNotCoolDown 收缩护栏与冷却一起退出后：
// 「只省一点点」的压缩也必须提交，且下一轮仍超线时必须再压一次。
//
// 这条直接钉住截图那格的病因（131% 水位 / 未压缩 / cooldown）：旧实现把省不足记成一次「无意义」，
// 冷却 compactEvery 轮，于是最该继续瘦身的时候恰恰一动不动。
//
// 档位钉成 observe：本用例的对象是**阶梯的逐轮节奏**（省得少也提交、且没有冷却）。默认档 clip
// 会在第 1 轮就把水位一次带回阈值之下，于是第 2 轮判据不再成立、BuildContext 只调一次——
// 那是保底按设计生效，不是冷却复活。
func TestMaybeCompactContext_FutileSavesStillCommitAndDoNotCoolDown(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 10000)
	ov.Put("contextCompactTriggerPercent", 0.4) // 阈值 4000，est≈4700，每轮只删 1 条 ⇒ 始终超线
	ov.Put("contextEnforcement", compaction.EnforceObserve)
	cfgSvc := config.NewMergedConfig(base, ov)

	cb := &nearNoopBuilder{}
	msgs := bigDialogue(10, 200)
	s := newCompactSession(cfgSvc, cb, msgs)
	before := len(s.messages)

	for round := 1; round <= 3; round++ {
		s.round = round
		s.maybeCompactContext()
		if cb.n != round {
			t.Fatalf("round=%d 仍超阈值就该再压一次，实际 BuildContext %d 次（冷却不得复活）", round, cb.n)
		}
	}
	if s.cs.CompactCount != 3 {
		t.Fatalf("省得少也要提交，compactCount 应为 3，实际 %d", s.cs.CompactCount)
	}
	if len(s.messages) != before-3 {
		t.Fatalf("每轮各删 1 条：%d→%d", before, len(s.messages))
	}
}
