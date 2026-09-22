package impl

import (
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 本文件守护「压缩的导出入口 loopSessionState.CompactContext」——画布「上下文压缩」节点唯一的后端底座。
//
// 它要证明的从来不是「能压」，而是三件此前不成立的事：
//  1. 节点级覆盖参数**真的**进了判据（此前 ApplyNodeOverride 只刷新模型/系统提示，压缩参数填了等于没填）；
//  2. 覆盖只作用于本次调用，不回写 s.ctxCfg（一个节点的旋钮不该有跨节点副作用）；
//  3. detect 模式零副作用：跑过探针之后，自动压缩的节奏必须和没跑过时一模一样。

// compactOverrides 构造一组节点级压缩参数覆盖。
func compactOverrides(kv ...any) jsonx.Object {
	o := jsonx.NewObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.Put(kv[i].(string), kv[i+1])
	}
	return o
}

// TestCompactContext_NodeOverrideReachesGate 「填了真生效」围栏：全局预算大到永不触发，
// 节点只把 contextTokenBudget 改成 400，就必须压；同时全局配置不得被回写污染。
func TestCompactContext_NodeOverrideReachesGate(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	global := jsonx.NewObject()
	global.Put("contextTokenBudget", 5_000_000) // 全局：auto 路径永不触发
	global.Put("contextCompactEvery", 0)
	s := newCompactSession(config.NewMergedConfig(base, global), buildmessage.Default(), bigDialogue(12, 400))

	before := len(s.messages)
	rep := s.CompactContext(agentsvc.CompactModeAuto, compactOverrides("contextTokenBudget", 400))
	if rep == nil {
		t.Fatal("CompactContext 必须恒返回报告")
	}
	if !rep.Acted {
		t.Fatalf("节点把预算覆盖到 400 后应触发压缩，实际 acted=false blocked=%s", rep.Blocked)
	}
	if rep.Budget != 400 || rep.Effective.ContextTokenBudget != 400 {
		t.Fatalf("报告里的生效预算应为节点覆盖值 400，实际 budget=%d effective=%d", rep.Budget, rep.Effective.ContextTokenBudget)
	}
	if len(s.messages) >= before {
		t.Fatalf("压缩后条数应下降：%d→%d", before, len(s.messages))
	}
	if rep.MessagesAfter != len(s.messages) || rep.MessagesBefore != before {
		t.Fatalf("报告的条数应与真实消息数一致：报告 %d→%d，实际 %d→%d",
			rep.MessagesBefore, rep.MessagesAfter, before, len(s.messages))
	}
	assertNoOrphanToolResults(t, s.messages)
	// 关键反向断言：覆盖不得回写会话基线，否则下一个节点的 ModelStep 会被这个节点的旋钮偷偷改掉。
	if got := s.ctxCfg.ContextTokenBudget(); got != 5_000_000 {
		t.Fatalf("节点覆盖污染了会话级预算：期望 5000000，实际 %d", got)
	}
	if s.cs.compactCount != 1 {
		t.Fatalf("节点压缩应计入共享状态（防紧接着再压一次），compactCount=%d", s.cs.compactCount)
	}
}

// TestCompactContext_ForceActsWhereAutoWaits 同一份配置、同一份数据，只有模式不同：
// auto 判据不成立（未超阈值且未到期），force 必须压——证明模式这个旋钮接到了线上而不是摆设。
func TestCompactContext_ForceActsWhereAutoWaits(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	global := jsonx.NewObject()
	global.Put("contextTokenBudget", 5_000_000)
	global.Put("contextCompactEvery", 0)
	ov := compactOverrides("contextCompactEvery", 0, "contextCompactMinCompactableTokens", 10)

	auto := newCompactSession(config.NewMergedConfig(base, global), &forcedShrinkBuilder{inner: buildmessage.Default()}, bigDialogue(6, 200))
	repAuto := auto.CompactContext(agentsvc.CompactModeAuto, ov)
	if repAuto.Acted || repAuto.Blocked != agentsvc.CompactBlockedNotDue {
		t.Fatalf("auto 在未超阈值/未到期时应不动手，实际 acted=%v blocked=%s", repAuto.Acted, repAuto.Blocked)
	}

	force := newCompactSession(config.NewMergedConfig(base, global), &forcedShrinkBuilder{inner: buildmessage.Default()}, bigDialogue(6, 200))
	n0 := len(force.messages)
	repForce := force.CompactContext(agentsvc.CompactModeForce, ov)
	if !repForce.Acted {
		t.Fatalf("force 应无视判据压一次，实际 acted=false blocked=%s", repForce.Blocked)
	}
	if len(force.messages) >= n0 {
		t.Fatalf("force 后条数应下降：%d→%d", n0, len(force.messages))
	}
	if repForce.Reason != "manual" {
		t.Fatalf("判据本不成立的强制压缩应记 reason=manual，实际 %q", repForce.Reason)
	}
	assertNoOrphanToolResults(t, force.messages)
}

// TestCompactContext_ForceStillRespectsMinCompactable force 跳过的是「该不该压」，不是「有没有得压」：
// 规模不足 minCompactable 时仍须放弃，且不白烧一次 BuildContext。
func TestCompactContext_ForceStillRespectsMinCompactable(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	global := jsonx.NewObject()
	global.Put("contextTokenBudget", 5_000_000)
	cb := &countingBuilder{inner: buildmessage.Default()}
	msgs := bigDialogue(4, 200)
	s := newCompactSession(config.NewMergedConfig(base, global), cb, msgs)
	before := len(s.messages)

	rep := s.CompactContext(agentsvc.CompactModeForce, compactOverrides("contextCompactMinCompactableTokens", 1_000_000))
	if rep.Acted || rep.Blocked != agentsvc.CompactBlockedBelowMinCompactable {
		t.Fatalf("规模不足时 force 也应放弃，实际 acted=%v blocked=%s", rep.Acted, rep.Blocked)
	}
	if cb.n != 0 {
		t.Fatalf("放弃的压缩不应调用 BuildContext（白烧一次摘要），实际 %d 次", cb.n)
	}
	if len(s.messages) != before {
		t.Fatalf("放弃后消息不应被改动：%d→%d", before, len(s.messages))
	}
}

// TestCompactContext_DetectIsSideEffectFree 检测模式只报水位：不调 builder、不改消息、
// 也不写任何压缩记账（lastCompactRound / compactCount / reasons），后续 auto 路径须与「没跑过探针」完全一致。
//
// 这里刻意用「全局预算就会触发压缩」的配置：如果 detect 偷偷记了一次 lastCompactRound，
// 紧接着的自动压缩就会改口径，本用例立刻变红。
func TestCompactContext_DetectIsSideEffectFree(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 400) // 与 auto 路径同一份配置：判据必然成立
	ov.Put("contextCompactEvery", 0)
	cfgSvc := config.NewMergedConfig(base, ov)
	cb := &countingBuilder{inner: buildmessage.Default()}
	msgs := bigDialogue(12, 400)
	s := newCompactSession(cfgSvc, cb, msgs)
	s.round = 1
	before := len(s.messages)

	rep := s.CompactContext(agentsvc.CompactModeDetect, nil)
	if !rep.WouldAct {
		t.Fatalf("超预算时检测应报「判据成立」，实际 blocked=%s", rep.Blocked)
	}
	if rep.Acted {
		t.Fatal("detect 模式绝不应动手")
	}
	if rep.Blocked != "" {
		t.Fatalf("判据成立时不应有 blocked 原因，实际 %s", rep.Blocked)
	}
	if rep.Reason != "overBudget" {
		t.Fatalf("检测应报出触发原因 overBudget，实际 %q", rep.Reason)
	}
	if rep.EstBefore <= 0 || rep.Budget != 400 || rep.Threshold == 0 {
		t.Fatalf("检测报告应带完整水位，实际 est=%d budget=%d threshold=%d", rep.EstBefore, rep.Budget, rep.Threshold)
	}
	if cb.n != 0 {
		t.Fatalf("detect 不应调用 BuildContext，实际 %d 次", cb.n)
	}
	if len(s.messages) != before {
		t.Fatalf("detect 不应改动消息：%d→%d", before, len(s.messages))
	}
	if s.cs.compactCount != 0 || s.cs.lastCompactRound != 0 || s.cs.lastCompactTokens != 0 || len(s.cs.reasons) != 0 {
		t.Fatalf("detect 不得写任何压缩记账：count=%d lastRound=%d lastTokens=%d reasons=%v",
			s.cs.compactCount, s.cs.lastCompactRound, s.cs.lastCompactTokens, s.cs.reasons)
	}

	// 探针跑过后，同一会话的自动压缩必须照常在这一轮触发（证明记账未被污染）。
	s.maybeCompactContext()
	if cb.n != 1 || s.cs.compactCount != 1 {
		t.Fatalf("detect 之后自动压缩应照常触发一次，实际 builder=%d compactCount=%d", cb.n, s.cs.compactCount)
	}
}

// TestCompactContext_ReportsWaterLevelWhenIdle 预算充足且未到期时，报告仍要给出可读水位与卡住的原因，
// 供画布上那个「压缩检测」节点直接展示（而不是给一个空的 passed 让人以为没生效）。
func TestCompactContext_ReportsWaterLevelWhenIdle(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	global := jsonx.NewObject()
	global.Put("contextTokenBudget", 5_000_000)
	global.Put("contextCompactEvery", 0)
	s := newCompactSession(config.NewMergedConfig(base, global), buildmessage.Default(), bigDialogue(4, 200))
	s.round = 1

	rep := s.CompactContext(agentsvc.CompactModeDetect, nil)
	if rep.WouldAct || rep.Blocked != agentsvc.CompactBlockedNotDue {
		t.Fatalf("预算内应报 not_due，实际 wouldAct=%v blocked=%s", rep.WouldAct, rep.Blocked)
	}
	if rep.EstBefore <= 0 || rep.Budget != 5_000_000 || rep.Threshold != 4_250_000 {
		t.Fatalf("水位数字不对：est=%d budget=%d threshold=%d", rep.EstBefore, rep.Budget, rep.Threshold)
	}
	if rep.Effective.ContextCompactTriggerPercent != 0.85 {
		t.Fatalf("报告应回显生效阈值 0.85，实际 %v", rep.Effective.ContextCompactTriggerPercent)
	}
}

// TestCompactContext_SummaryCallCountMatchesReality 报告里的摘要调用次数必须等于真实发生次数：
// 前端「调LLM」标记与 run 的模型调用预算都靠它记账，少报等于偷偷花钱。
func TestCompactContext_SummaryCallCountMatchesReality(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	global := jsonx.NewObject()
	global.Put("contextTokenBudget", 5_000_000)
	global.Put("contextCompactEvery", 0)
	stub := &stubSumm{summary: "简短摘要内容"}
	s := newCompactSession(config.NewMergedConfig(base, global), buildmessage.Default(), bigDialogue(12, 400))
	s.summarizer = stub
	s.round = 1

	rep := s.CompactContext(agentsvc.CompactModeAuto, compactOverrides("contextTokenBudget", 400))
	if !rep.Acted {
		t.Fatalf("应压缩成功，blocked=%s", rep.Blocked)
	}
	if stub.calls < 1 {
		t.Fatal("测试数据失效：fullreplace 路径应至少调用一次摘要器")
	}
	if rep.SummaryCallCount != stub.calls {
		t.Fatalf("报告的摘要次数应等于真实次数：报告 %d，实际 %d", rep.SummaryCallCount, stub.calls)
	}
	if !strings.HasPrefix(s.messages[0].Content, "[历史摘要]") {
		t.Fatalf("压缩后首条应为摘要消息，实际 %q", s.messages[0].Content)
	}
}

// TestCompactContext_BudgetOffIsReportedNotPanic 预算关闭时给出明确原因，且绝不碰消息。
func TestCompactContext_BudgetOffIsReportedNotPanic(t *testing.T) {
	// ctxCfg 为 nil 的极端形态（历史上 loopSessionState 可能未解析到配置）也必须安全。
	s := newCompactSession(nil, buildmessage.Default(), bigDialogue(3, 200))
	before := len(s.messages)
	rep := s.CompactContext(agentsvc.CompactModeForce, nil)
	if rep == nil {
		t.Fatal("CompactContext 必须恒返回报告")
	}
	if rep.Acted || rep.Blocked != agentsvc.CompactBlockedBudgetOff {
		t.Fatalf("无预算应报 budget_off，实际 acted=%v blocked=%s", rep.Acted, rep.Blocked)
	}
	if len(s.messages) != before {
		t.Fatalf("无预算时不应改动消息：%d→%d", before, len(s.messages))
	}
}

// TestCompactContext_DoesNotCallModel 压缩只改写历史，不产生对话模型调用：
// lastReq 仍应是压缩前那一次（本用例里为 nil），否则会污染节点归属与计费。
func TestCompactContext_DoesNotCallModel(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	global := jsonx.NewObject()
	global.Put("contextTokenBudget", 400)
	global.Put("contextCompactEvery", 0)
	s := newCompactSession(config.NewMergedConfig(base, global), buildmessage.Default(), bigDialogue(12, 400))
	s.round = 1
	if rep := s.CompactContext(agentsvc.CompactModeAuto, nil); !rep.Acted {
		t.Fatalf("应压缩成功，blocked=%s", rep.Blocked)
	}
	if s.lastReq != nil {
		t.Fatal("压缩路径不应组装对话请求（lastReq 应保持为 nil）")
	}
	if s.content.Len() != 0 {
		t.Fatalf("压缩不应产生回复文本，实际 %d 字", s.content.Len())
	}
}
