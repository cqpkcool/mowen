package impl

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/compaction"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 本文件守护「画布 model 节点交来的那套压缩口径」——节点只写口径，动手的是紧随其后的 ModelStep。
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

// compactAtNode 把 model 节点那两步（进模型前交口径、ModelStep 里压历史）合成一次调用，返回报告。
//
// 生产代码刻意把它们拆成两个方法：中间还夹着本轮用户消息入列，压的水位必须是「含这一轮」的那份。
// 本组用例只关心口径有没有走到判据，所以合并；夹在中间那步没有可断言的东西。
func compactAtNode(s *loopSessionState, mode string, ov jsonx.Object, scope compaction.Scope) compaction.Report {
	s.SetNodeCompaction(compaction.NodeConfig{Mode: mode, Overrides: ov, Scope: scope})
	return s.maybeCompactContext()
}

// TestCompactContext_NodeOverrideReachesGate 「填了真生效」围栏：全局预算大到永不触发，
// 节点只把 contextTokenBudget 改成 400，就必须压；同时全局配置不得被回写污染。
func TestCompactContext_NodeOverrideReachesGate(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	global := jsonx.NewObject()
	global.Put("contextTokenBudget", 5_000_000) // 全局：auto 路径永不触发
	s := newCompactSession(config.NewMergedConfig(base, global), compaction.New(), bigDialogue(12, 400))

	before := len(s.messages)
	rep := compactAtNode(s, compaction.ModeAuto, compactOverrides("contextTokenBudget", 400), compaction.Scope{})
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
	if s.cs.CompactCount != 1 {
		t.Fatalf("节点压掉的那一次是真压缩，必须计入共享状态（面板据此显示本轮已压 N 次），compactCount=%d", s.cs.CompactCount)
	}
}

// TestCompactContext_ForceActsWhereAutoWaits 同一份配置、同一份数据，只有模式不同：
// auto 判据不成立（水位未越线），force 必须压——证明模式这个旋钮接到了线上而不是摆设。
func TestCompactContext_ForceActsWhereAutoWaits(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	global := jsonx.NewObject()
	global.Put("contextTokenBudget", 5_000_000)

	auto := newCompactSession(config.NewMergedConfig(base, global), &forcedShrinkBuilder{}, bigDialogue(6, 200))
	repAuto := compactAtNode(auto, compaction.ModeAuto, nil, compaction.Scope{})
	if repAuto.Acted || repAuto.Blocked != compaction.BlockedNotDue {
		t.Fatalf("auto 在水位未越线时应不动手，实际 acted=%v blocked=%s", repAuto.Acted, repAuto.Blocked)
	}

	force := newCompactSession(config.NewMergedConfig(base, global), &forcedShrinkBuilder{}, bigDialogue(6, 200))
	n0 := len(force.messages)
	repForce := compactAtNode(force, compaction.ModeForce, nil, compaction.Scope{})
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

// TestCompactContext_ForceHasNoSizeFloor 「最小可压下限」已随其余闸门退出：
// 几十条消息、估算量远小于预算的小会话，force 也必须真的压一次，而不是回一句「规模不足」。
//
// 反向看更清楚：这条若变红，说明有人把规模闸塞了回来——那正是「画布上按了压缩却没动静」的旧病。
func TestCompactContext_ForceHasNoSizeFloor(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	global := jsonx.NewObject()
	global.Put("contextTokenBudget", 5_000_000) // 阈值 4_250_000：这份数据远够不到
	cb := &forcedShrinkBuilder{}
	s := newCompactSession(config.NewMergedConfig(base, global), cb, bigDialogue(4, 200))
	before := len(s.messages)

	rep := compactAtNode(s, compaction.ModeForce, nil, compaction.Scope{})
	if !rep.Acted {
		t.Fatalf("force 不该再有规模下限，实际 acted=false blocked=%s", rep.Blocked)
	}
	if cb.n != 1 || len(s.messages) >= before {
		t.Fatalf("force 应真的压一次：%d 条 → %d 条，BuildContext %d 次", before, len(s.messages), cb.n)
	}
}

// TestCompactContext_DetectIsSideEffectFree 检测模式只报水位：不调 builder、不改消息、
// 也不写任何压缩记账（compactCount / reasons），后续 auto 路径须与「没跑过探针」完全一致。
//
// 判据收敛为纯阈值后 cs 里再没有「上次压在第几轮」这类跨轮记忆，detect 想污染也没得污染——
// 但这条仍然要钉：将来任何人给 cs 加回跨轮状态，本用例都会立刻变红（探针节点必须是纯读的）。
func TestCompactContext_DetectIsSideEffectFree(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 400) // 与 auto 路径同一份配置：判据必然成立
	cfgSvc := config.NewMergedConfig(base, ov)
	cb := &countingBuilder{inner: compaction.New()}
	msgs := bigDialogue(12, 400)
	s := newCompactSession(cfgSvc, cb, msgs)
	s.round = 1
	before := len(s.messages)

	rep := compactAtNode(s, compaction.ModeDetect, nil, compaction.Scope{})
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
	if s.cs.CompactCount != 0 || len(s.cs.Reasons) != 0 {
		t.Fatalf("detect 不得写任何压缩记账：count=%d reasons=%v", s.cs.CompactCount, s.cs.Reasons)
	}

	// 探针跑过后，同一会话的自动压缩必须照常在这一轮触发（证明记账未被污染）。
	// 清空口径 = 下一个节点什么旋钮都没交（生产里每个 model 节点进模型前都会重新交一次），
	// 此时必须回落到 auto + worker 口径，而不是沿用上一个节点的 detect。
	s.SetNodeCompaction(compaction.NodeConfig{})
	s.maybeCompactContext()
	if cb.n != 1 || s.cs.CompactCount != 1 {
		t.Fatalf("detect 之后自动压缩应照常触发一次，实际 builder=%d compactCount=%d", cb.n, s.cs.CompactCount)
	}
}

// TestCompactContext_ReportsWaterLevelWhenIdle 水位未越线时，报告仍要给出可读水位与卡住的原因，
// 供 model 节点左侧那个压缩入口直接展示（而不是给一个空的 passed 让人以为没生效）。
func TestCompactContext_ReportsWaterLevelWhenIdle(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	global := jsonx.NewObject()
	global.Put("contextTokenBudget", 5_000_000)
	s := newCompactSession(config.NewMergedConfig(base, global), compaction.New(), bigDialogue(4, 200))
	s.round = 1

	rep := compactAtNode(s, compaction.ModeDetect, nil, compaction.Scope{})
	if rep.WouldAct || rep.Blocked != compaction.BlockedNotDue {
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
	stub := &stubSumm{summary: "简短摘要内容"}
	s := newCompactSession(config.NewMergedConfig(base, global), compaction.New(), bigDialogue(12, 400))
	s.summarizer = stub
	s.round = 1

	rep := compactAtNode(s, compaction.ModeAuto, compactOverrides("contextTokenBudget", 400), compaction.Scope{})
	if !rep.Acted {
		t.Fatalf("应压缩成功，blocked=%s", rep.Blocked)
	}
	if stub.calls < 1 {
		t.Fatal("测试数据失效：fullreplace 路径应至少调用一次摘要器")
	}
	if rep.SummaryCallCount != stub.calls {
		t.Fatalf("报告的摘要次数应等于真实次数：报告 %d，实际 %d", rep.SummaryCallCount, stub.calls)
	}
	// 阶梯（P2）之后这一格才真正有内容：这份夹具里第 3 级（丢中段，不调模型）省得比第 4 级更多，
	// 于是被提交的是第 3 级的产物、第 4 级那一次摘要调用**花了但被扔掉**。
	// 报告仍须把这一次计入 SummaryCallCount——「节点自称没调模型而其实每轮都在花钱」是这份夹具
	// 要防的事，跟最终留下哪一级的产物无关。
	if rep.Stage != compaction.StageDropMid {
		t.Fatalf("第 3 级更省时 last_stage 应为 %q，实际 %q", compaction.StageDropMid, rep.Stage)
	}
	if strings.HasPrefix(s.messages[0].Content, "[历史摘要]") {
		t.Fatal("第 4 级的结果没被采纳，摘要消息不应出现在最终历史里")
	}
	// 这一次花钱必须由 model 节点取走计入 run 级调用数：取不到 = 节点自称没调模型，
	// 取两次 = 同一笔钱报两遍（画布可以在这里把模型调用上限绕过去）。
	taken := s.TakeLastCompaction()
	if taken == nil || taken.SummaryCallCount != stub.calls {
		t.Fatalf("TakeLastCompaction 应交回本轮那一份报告（摘要次数 %d），实际 %+v", stub.calls, taken)
	}
	if again := s.TakeLastCompaction(); again != nil {
		t.Fatalf("报告必须取走即清空，第二次仍返回：%+v", again)
	}
}

// TestCompactContext_BudgetOffIsReportedNotPanic 预算关闭时给出明确原因，且绝不碰消息。
func TestCompactContext_BudgetOffIsReportedNotPanic(t *testing.T) {
	// ctxCfg 为 nil 的极端形态（历史上 loopSessionState 可能未解析到配置）也必须安全。
	s := newCompactSession(nil, compaction.New(), bigDialogue(3, 200))
	before := len(s.messages)
	rep := compactAtNode(s, compaction.ModeForce, nil, compaction.Scope{})
	if rep.Acted || rep.Blocked != compaction.BlockedBudgetOff {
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
	s := newCompactSession(config.NewMergedConfig(base, global), compaction.New(), bigDialogue(12, 400))
	s.round = 1
	if rep := compactAtNode(s, compaction.ModeAuto, nil, compaction.Scope{}); !rep.Acted {
		t.Fatalf("应压缩成功，blocked=%s", rep.Blocked)
	}
	if s.lastReq != nil {
		t.Fatal("压缩路径不应组装对话请求（lastReq 应保持为 nil）")
	}
	if s.content.Len() != 0 {
		t.Fatalf("压缩不应产生回复文本，实际 %d 字", s.content.Len())
	}
}

// TestCompactContext_NodeWindowIsTheSingleCurrency §8 G3 的回归围栏：节点交来的
// contextMaxTokens 必须是判据（预算 = 窗口×0.85 → 阈值）、回显（Effective）、用量行分母
// （windowTokensOf）三条腿共用的同一个数——而不是画布配了 80000、判据仍按 128000 推导，
// 面板与压缩各读一份货币（实测形状：round_traces 里 threshold=92480 与 window=80000 并存）。
func TestCompactContext_NodeWindowIsTheSingleCurrency(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	s := newCompactSession(base, compaction.New(), bigDialogue(6, 200))
	if got := s.CompactionEffective().ContextTokenBudget; got != 108800 {
		t.Fatalf("无节点覆盖时预算应由全局窗口 128000×0.85 推导，实际 %d", got)
	}
	s.SetNodeCompaction(compaction.NodeConfig{Mode: compaction.ModeAuto,
		Overrides: compactOverrides("contextMaxTokens", 80000)})
	eff := s.CompactionEffective()
	if eff.ContextTokenBudget != 68000 {
		t.Fatalf("节点把窗口改到 80000，判据侧预算必须跟着变成 68000，实际 %d", eff.ContextTokenBudget)
	}
	rep := s.maybeCompactContext()
	if rep.Threshold != 57800 {
		t.Fatalf("阈值应与同一份预算同源（68000×0.85=57800），实际 %d", rep.Threshold)
	}
	if w := windowTokensOf(s.nodeCfg()); w != 80000 {
		t.Fatalf("用量行的窗口分母应取节点那份 80000，实际 %d（两个货币并存正是 §8 G3 的病形）", w)
	}
	// 覆盖只活过一次调用：清空后必须整体回落全局口径，不许污染 ctxCfg。
	s.SetNodeCompaction(compaction.NodeConfig{})
	if got := s.CompactionEffective().ContextTokenBudget; got != 108800 {
		t.Fatalf("节点覆盖退场后预算应回到 108800，实际 %d", got)
	}
}
