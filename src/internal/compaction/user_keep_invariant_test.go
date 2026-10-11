package compaction

import (
	"math/rand"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// 本文件钉的是**不变量 4**：压完那一份里必须还留着至少一条 user。
//
// 它不是「内容别丢」而是「角色别丢」：本地网关的 chat template（Qwen 一类）对一份
// 没有 user 角色的请求直接 400 "No user query found in messages."，那一轮 loop 当场判死。
// 线上第一条证据（2026-10-07 00:35:33，session default-w-mumr89f91h3736c4）：
// before_json 43 条里唯一的 user 坐在下标 5，after_json 36 条 system=7 assistant=12 tool=17 —— 零 user。
// 丢它的是第 3 级 dropMid 的预算兜底（enforceBudget 旧注释「用户消息同权」），
// 而同一段被丢的确定性块由 attach* 原样重建，user 没有重建路径。
//
// 判据按「凡是丢消息的地方」整类各配一条，外加两条兜住夹具测不到的面：
//   - enforceBudget：第一段那道 user 闸门（预算必须低到「光靠从旧到新」留不住最新那条，闸门才有牙）；
//     第二段不重复这道闸门，所以另配一格**只**钉「宁可超预算」那条裁定靠的两道 floor，
//     单拆任一道都照旧绿——两道互为备份这件事登记在 keepusermut 台账的对照格里；
//   - rescueClip：组区间掩码不许连带删掉落在区间里的 user（重复 callId 会造出这种区间）；
//   - 引擎两条出口（第 3 级结构压缩 / 第 4 级整段摘要）在唯一 user 坐在中段时都还在交回它；
//   - CompactPass：同一份形状一路走到 §4.4 硬裁，最终那份消息仍有 user；
//   - 随机形状整类（TestEnforceBudget_KeepsAUserOverRandomShapes）：上面几条各钉一角，
//     而这条不变量靠的是「闸门 + midEnd + left」三样的组合，所以整角要靠随机形状铺满。

// onlineShape 照抄线上那份 before_json 的头尾形状：3 条注入前缀（系统提示 / 长期记忆 / 召回记忆）
// 之后是台账、进度、**唯一一条 user**、[原始需求]、[上下文已压缩]，再跟 n 组 assistant+tool。
// 体积刻意造得「大头在工具参数」，所以预算兜底确实有得丢——它丢完别的之后才轮到 user。
func onlineShape(single bool, groups int) []model.ChatMessage {
	msgs := []model.ChatMessage{
		model.SystemMessage("你是一位开发员。"),
		model.SystemMessage("[长期记忆 · 本会话固定锚点]\n" + strings.Repeat("锚", 400)),
		model.SystemMessage("[召回记忆 · 较早轮次的原文片段]\n" + strings.Repeat("召", 600)),
		model.SystemMessage(ledgerPrefix + strings.Repeat("台", 300)),
		model.SystemMessage(todoPrefix + strings.Repeat("进", 200)),
	}
	if single {
		msgs = append(msgs, model.UserMessage(strings.Repeat("赛", 46)))
	} else {
		// 多轮聊天形状：三条 user，最新那条是「当前提问」。
		msgs = append(msgs, model.UserMessage(strings.Repeat("旧", 300)))
		msgs = append(msgs, model.AssistantMessage(strings.Repeat("答", 100), nil))
		msgs = append(msgs, model.UserMessage(strings.Repeat("中", 300)))
		msgs = append(msgs, model.AssistantMessage(strings.Repeat("答", 100), nil))
		msgs = append(msgs, model.UserMessage(strings.Repeat("新", 300)))
	}
	msgs = append(msgs,
		model.SystemMessage(queriesPrefix+strings.Repeat("需", 80)),
		model.SystemMessage(compactReminderPrefix+strings.Repeat("提", 60)),
	)
	for i := 0; i < groups; i++ {
		id := itoaStr(i)
		msgs = append(msgs, model.ChatMessage{
			Role:      model.RoleAssistant,
			Content:   strings.Repeat("思", 200),
			ToolCalls: []model.ToolCall{{ID: id, Type: "function", Name: "write_file", Arguments: strings.Repeat("字", 900)}},
		})
		msgs = append(msgs, model.ToolMessage(id, "write_file", strings.Repeat("结", 300)))
	}
	return msgs
}

func countUsers(ms []model.ChatMessage) int {
	n := 0
	for _, m := range ms {
		if m.Role == model.RoleUser {
			n++
		}
	}
	return n
}

// TestEnforceBudget_KeepsTheNewestUser 中段全是 user 的聊天形状：预算兜底按从旧到新丢，
// 最后一条（= 最新那句「当前提问」）必须留着，而更早的那些**可以**被丢。
//
// 「可以丢更早的」这半句是这条用例的一半：只断言「还留着 user」的话，
// 「user 一律不碰」那个改动也能过——而它会把整段历史变成不可裁，第 3 级从此失效。
//
// budget 取 100 而不是「刚好够留一条」那一档（第一版写的 900）：1308 里丢两条 400 就达标，
// 于是**从旧到新这个顺序本身**就保住了最新那条，闸门拆掉也测不出红（keepusermut K01 就是这么露馅的）。
// 取 100 之后第一段把中段啃穿仍未达标，必须回头啃尾部，闸门才是唯一挡住最新那条的东西。
func TestEnforceBudget_KeepsTheNewestUser(t *testing.T) {
	size := func(ms []model.ChatMessage) int {
		n := 0
		for _, m := range ms {
			n += len([]rune(m.Content))
		}
		return n
	}
	mid := []model.ChatMessage{
		model.UserMessage(strings.Repeat("旧", 400)),
		model.UserMessage(strings.Repeat("中", 400)),
		model.UserMessage(strings.Repeat("新", 400)),
	}
	assembled := append([]model.ChatMessage{model.SystemMessage("head")}, mid...)
	assembled = append(assembled,
		model.AssistantMessage("call", []model.ToolCall{{ID: "t", Name: "run", Arguments: "{}"}}),
		model.ToolMessage("t", "run", strings.Repeat("尾", 100)))

	out := enforceBudget(assembled, 1, 100, size)
	if got := countUsers(out); got != 1 {
		t.Fatalf("三条 user 应只留最新一条（更早的必须仍可裁），got %d：%q", got, firstN(dump(out), 60))
	}
	for _, m := range out {
		if m.Role == model.RoleUser && !strings.HasPrefix(m.Content, "新") {
			t.Fatalf("留下的必须是**最新**那条 user，got %q", firstN(m.Content, 20))
		}
	}
	// 正对照：闸门挡住最新那条之后第一段并没有达标，是第二段把尾部啃掉的——
	// 没有这一句，「只剩一条 user」也可能是预算本来就够用，用例钉的是顺序而不是判据。
	if strings.Contains(dump(out), "尾") {
		t.Fatalf("正对照失败：尾部工具组没被丢，说明没走到「闸门挡住最新 user 仍超预算」那一步：%q", firstN(dump(out), 60))
	}
	assertPairing(t, out)
}

// TestEnforceBudget_OverBudgetRatherThanNoUser 只剩一条 user 可丢时：宁可交出超预算的一份。
//
// 这是「达标」与「发得出去」冲突时的裁定，与 TestCompact_SingleOversizedMessageKeepsAUser 同一条；
// 断言的是 size(out) > budget 这个**必然发生**的越界——不钉住它，改成「先丢 user 再报达标」照样绿。
//
// 形状刻意让唯一 user 坐在 [keepFrom, midEnd) **之内**（它后面还跟着一条不带调用的 assistant，
// 所以 countTail=0、midEnd=n-1）：第一版用 [head, user] 那种两格形状，user 落在 midEnd 之外、
// 两段循环谁都碰不到它，于是这一格钉的是 midEnd 那道 floor 而不是闸门（keepusermut K03 露馅）。
// 现在闸门与 floor 各拆一刀都还有另一道顶着（两格对照），真正的破坏要双刀才打得开——那条也登记在台账里。
func TestEnforceBudget_OverBudgetRatherThanNoUser(t *testing.T) {
	size := func(ms []model.ChatMessage) int {
		n := 0
		for _, m := range ms {
			n += len([]rune(m.Content))
		}
		return n
	}
	assembled := []model.ChatMessage{
		model.SystemMessage("head"),
		model.UserMessage(strings.Repeat("任", 400)), // 全场唯一一条 user
		model.AssistantMessage(strings.Repeat("外", 400), nil),
	}
	budget := 4
	out := enforceBudget(assembled, 1, budget, size)
	if countUsers(out) != 1 {
		t.Fatalf("唯一一条 user 不许为了达标被丢：%q", dump(out))
	}
	if got := size(out); got <= budget {
		t.Fatalf("这条用例没造出越界（got %d <= %d），换形状重造", got, budget)
	}
}

// TestEnforce_RescueClipMaskSparesInSpanUser 组区间掩码不许连带删掉夹在区间里的 user。
//
// rescueGroupSpan 收成员扫的是全数组（非连续结果也数进来），所以重复 callId 会让 [first,last]
// 跨过一条与这一组无关的 user。旧写法 keep[first..last]=false 是无条件的，把它一起抹掉——
// 而本函数的裁定写着「system 与 user 永不动」。
func TestEnforce_RescueClipMaskSparesInSpanUser(t *testing.T) {
	p := ParamsFromConfig(ladderCfg(t, 10_000, 0.85, 100_000)) // ProtectRecentTurns=2
	msgs := []model.ChatMessage{
		// @0 组 opener：两个调用共用一个 id ⇒ 结果段跨到 @3
		model.ChatMessage{Role: model.RoleAssistant, Content: strings.Repeat("思", 100), ToolCalls: []model.ToolCall{
			{ID: "x", Type: "function", Name: "read_file", Arguments: `{}`},
			{ID: "x", Type: "function", Name: "read_file", Arguments: `{}`},
		}},
		model.ToolMessage("x", "read_file", strings.Repeat("甲", 100)),
		model.UserMessage(strings.Repeat("独", 100)), // 与这一组无关，只是坐在区间里
		model.ToolMessage("x", "read_file", strings.Repeat("乙", 100)),
		model.AssistantMessage(strings.Repeat("戊", 10), nil), // @4 倒数第二个 assistant ⇒ 窗从此起
		model.AssistantMessage(strings.Repeat("己", 10), nil), // @5 最后一个
	}
	if start := pruneProtectedStart(msgs, 2); start != 4 {
		t.Fatalf("夹具没造出来：保护窗应压在 @4，got start=%d", start)
	}
	out, dropped, _, met := rescueClip(msgs, p, 30, estChars)
	if met {
		t.Fatal("阈值 30 远低于剩余形状，必须如实报未达标")
	}
	if dropped != 3 {
		t.Fatalf("只该丢组本身的 3 格（opener + 两条结果），夹在区间里的 user 不算：dropped=%d", dropped)
	}
	if countUsers(out) != 1 || !strings.Contains(dump(out), "独") {
		t.Fatalf("区间里的唯一 user 被掩码连带删了：%q", firstN(dump(out), 80))
	}
	for _, w := range []string{"甲", "乙"} {
		if strings.Contains(dump(out), w) {
			t.Fatalf("%s 该随整组丢掉：%q", w, firstN(dump(out), 80))
		}
	}
	assertPairing(t, out)
}

// TestEnforceBudget_Loop2EatsTailNotTheGuardedUser 唯一 user 坐在第一段视野内（下标 < midEnd）、
// 尾部还有一串工具组：第一段的闸门挡住它，第二段照旧把尾部啃掉，且**不会回头**吃被挡的那格。
//
// 这一格钉的是「i 只前进」那半：第二段的起点是第一段的出口（i >= midEnd），
// 所以被第一段挡下的格子永远不在第二段的视野里——这也是第二段不再重复 droppable 的依据
// （推导见 enforceBudget 里那段注释，keepusermut 台账把它登记成对照格）。
// 形状刻意让第一段清空中段后仍超预算，于是尾部确实被啃（正对照那句）。
func TestEnforceBudget_Loop2EatsTailNotTheGuardedUser(t *testing.T) {
	size := func(ms []model.ChatMessage) int {
		n := 0
		for _, m := range ms {
			n += len([]rune(m.Content))
		}
		return n
	}
	// @0 head ｜ @1-2 中段工具组（可丢）｜ @3 唯一 user ｜ @4-5 尾部工具组（countTail 保住的那一串）
	assembled := []model.ChatMessage{
		model.SystemMessage("head"),
		model.AssistantMessage("call", []model.ToolCall{{ID: "a", Name: "run", Arguments: "{}"}}),
		model.ToolMessage("a", "run", strings.Repeat("中", 400)),
		model.UserMessage(strings.Repeat("任", 400)),
		model.AssistantMessage("call", []model.ToolCall{{ID: "b", Name: "run", Arguments: "{}"}}),
		model.ToolMessage("b", "run", strings.Repeat("尾", 400)),
	}
	budget := size([]model.ChatMessage{assembled[0]}) // 只够 head ⇒ 两段循环都必须动手
	out := enforceBudget(assembled, 1, budget, size)
	if countUsers(out) != 1 {
		t.Fatalf("被第一段挡下的 user 被啃掉了：%q", firstN(dump(out), 60))
	}
	// 正对照：第二段真的跑到了（尾部那组被它啃掉），否则这条用例是恒绿的空靶子。
	if strings.Contains(dump(out), "尾") {
		t.Fatalf("正对照失败：尾部工具组没被第二段丢弃，说明第一段就达标了，这一格钉不住第二段：%q", firstN(dump(out), 60))
	}
	assertPairing(t, out)
}

// TestCompact_DropMidKeepsAUser 第 3 级（无摘要器的结构压缩）：唯一 user 坐在中段时压完仍在。
// 线上那次 400 走的就是这一级，形状照抄那份 before_json。
func TestCompact_DropMidKeepsAUser(t *testing.T) {
	hist := onlineShape(true, 16)
	budget := NewDefaultCompactor().sizeList(hist) * 3 / 4
	out, rpt := NewDefaultCompactor().Compact(hist, buildmessage.Request{
		CompactMode: buildmessage.CompactModeHeadTail,
		TokenBudget: budget,
		HeadProtect: 3,
		TailRatio:   30,
	})
	if !rpt.Truncated {
		t.Fatal("夹具没触发压缩（Truncated=false），这条用例什么也没钉")
	}
	if countUsers(out) != 1 {
		t.Fatalf("第 3 级把唯一的 user 丢了（上游会 400）：%d 条 roles=%v", len(out), rolesOf(out))
	}
	assertPairing(t, out)
}

// TestCompact_FullReplaceKeepsAUser 第 4 级（整段摘要）：出口同样必须含 user。
//
// 这一条是**复验而不是假设**：recentWorkTail 有三层 user 救援（首条补回 + 空窗口兜底 + 无 user 兜底），
// 但它守的是「工作窗口」，而整段摘要从结构上就把原始消息全换了；两条承诺不同源，得分开设靶子。
//
// 走 Service.BuildContext 而不是裸引擎：第 4 级在线上的调用点就是它（ladder.applyLevel 的
// r.build.BuildContext），压缩完还要过一遍 Normalize 的孤儿修复。裸 Compact 的出口允许出现
// 「工作窗口被预算封顶切在半组上」的形状，那不是这一级要钉的东西。
func TestCompact_FullReplaceKeepsAUser(t *testing.T) {
	hist := onlineShape(true, 16)
	sum := &countingSummHolder{}
	out, rpt, err := New().BuildContext(buildmessage.Request{
		History:       hist,
		Model:         buildmessage.ModelSpec{Model: "qwen", SupportsImages: false},
		CompactMode:   buildmessage.CompactModeFullReplace,
		TokenBudget:   NewDefaultCompactor().sizeList(hist) * 3 / 4,
		Summarizer:    sum,
		HeadProtect:   3,
		TailRatio:     30,
		ToolResultMax: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sum.called {
		t.Fatal("第 4 级没调摘要器，测的就不是整段摘要那条路")
	}
	if !rpt.Truncated {
		t.Fatal("夹具没触发压缩")
	}
	if countUsers(out) != 1 {
		t.Fatalf("第 4 级把唯一的 user 丢了（上游会 400）：%d 条 roles=%v", len(out), rolesOf(out))
	}
	assertPairing(t, out)
}

// countingSummHolder 记下自己是否真被调过（第 4 级的定义就是「整段交给模型摘要」）。
type countingSummHolder struct{ called bool }

func (s *countingSummHolder) Summarize([]model.ChatMessage) string {
	s.called = true
	return "简短摘要：已建 index.html 与 src/car.js，正在调碰撞参数。"
}

// TestCompactPass_OnlineShapeKeepsAUser 把整条链串起来：阶梯 + §4.4 硬裁走完，最终写回
// *in.Messages 的那一份必须还有 user——那才是真的会被提交出去的东西。
func TestCompactPass_OnlineShapeKeepsAUser(t *testing.T) {
	msgs := onlineShape(true, 16)
	// 阈值压到形状的一半：四级一路走到底 + 保底硬裁才会全部进场。
	c := ladderCfg(t, 12_000, 0.85, 100_000)
	rep, got, _ := ladderPass(t, c, nil, msgs, ModeForce)
	if !rep.Acted {
		t.Fatalf("必须动手压过：blocked=%q", rep.Blocked)
	}
	if countUsers(got) == 0 {
		t.Fatalf("压完那份没有 user（stage=%q）：roles=%v", rep.Stage, rolesOf(got))
	}
	assertPairing(t, got)
}

// randAssembled 造一份**合法**的 assembled：head 长 keepFrom 条（其中可能坐一条首条 user——
// structuralCompact 的 head 确实会含它），中段是随机的 user / 纯 assistant / 连续工具组，
// 尾部多半是一串工具链（countTail 会把它算成保护区）。工具组一律连续，因为 enforceBudget
// 的组边界（toolGroupEnd）只吃连续结果。
func randAssembled(rnd *rand.Rand) ([]model.ChatMessage, int) {
	head := 1 + rnd.Intn(3)
	ms := make([]model.ChatMessage, 0, 24)
	for k := 0; k < head; k++ {
		if k == 1 && rnd.Intn(2) == 0 {
			ms = append(ms, model.UserMessage(strings.Repeat("首", 40)))
		} else {
			ms = append(ms, model.SystemMessage(strings.Repeat("头", 40)))
		}
	}
	id := 0
	group := func() {
		id++
		cid := "c" + itoaStr(id)
		ms = append(ms, model.ChatMessage{
			Role:      model.RoleAssistant,
			Content:   strings.Repeat("思", 20),
			ToolCalls: []model.ToolCall{{ID: cid, Type: "function", Name: "read_file", Arguments: strings.Repeat("字", 20+rnd.Intn(300))}},
		})
		for r := 1 + rnd.Intn(2); r > 0; r-- {
			ms = append(ms, model.ToolMessage(cid, "read_file", strings.Repeat("果", 20+rnd.Intn(300))))
		}
	}
	for k := 0; k < 2+rnd.Intn(10); k++ {
		switch rnd.Intn(4) {
		case 0:
			ms = append(ms, model.UserMessage(strings.Repeat("问", 20+rnd.Intn(300))))
		case 1:
			ms = append(ms, model.AssistantMessage(strings.Repeat("答", 20+rnd.Intn(300)), nil))
		default:
			group()
		}
	}
	if rnd.Intn(4) == 0 {
		ms = append(ms, model.UserMessage(strings.Repeat("尾", 60)))
	} else {
		group()
	}
	return ms, head
}

// TestEnforceBudget_KeepsAUserOverRandomShapes 把「压完必须还有 user」从三个夹具升到**整类形状**：
// 随机造合法 assembled + 随机预算（多半压到 0），每一条都要求出口含 user 且工具组不拆散。
//
// 为什么要有这一格而不是只留三条夹具：那三道钉的都是我**想到**的形状，而线上那次 400 走的恰好是
// 其中一道没覆盖的组合（唯一 user 坐在 midEnd 之前 + 尾部一串工具组）。这条不变量的成立靠的是
// 「闸门 + midEnd + left」三样的**组合**，夹具只能各钉一角；随机形状是唯一能把整角铺满的办法。
// 种子写死（不复用 rand 全局源），失败时把 iter 打出来照抄那份形状。
func TestEnforceBudget_KeepsAUserOverRandomShapes(t *testing.T) {
	size := func(ms []model.ChatMessage) int {
		n := 0
		for _, m := range ms {
			n += len([]rune(m.Content))
			for _, tc := range m.ToolCalls {
				n += len([]rune(tc.Arguments))
			}
		}
		return n
	}
	rnd := rand.New(rand.NewSource(20261007))
	compacted := 0
	for iter := 0; iter < 800; iter++ {
		ms, keepFrom := randAssembled(rnd)
		if countUsers(ms) == 0 {
			continue
		}
		budget := size(ms) * rnd.Intn(60) / 100 // 0..59% —— 多半压不到达标，逼着循环啃到底
		out := enforceBudget(ms, keepFrom, budget, size)
		assertPairing(t, out)
		if len(out) < len(ms) {
			compacted++
		}
		if countUsers(out) == 0 {
			t.Fatalf("iter=%d 压完零 user（roles=%v → %v，keepFrom=%d budget=%d）：%q",
				iter, rolesOf(ms), rolesOf(out), keepFrom, budget, firstN(dump(out), 60))
		}
	}
	// 覆盖率闸：800 轮里必须绝大多数都真的动了数据，否则这一格只是在反复验证「没压缩」。
	if compacted < 600 {
		t.Fatalf("随机形状几乎没触发丢弃（compacted=%d/800），判据没被走到", compacted)
	}
}
