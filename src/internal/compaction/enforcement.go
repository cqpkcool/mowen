package compaction

import (
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// 本文件是方案 §4.4 的 enforcement=clip 保底：阶梯四级走完仍压不回阈值时，
// 做一次**确定性硬裁**——不调模型、不看 would_grow（它裁的是"整份结果值不值"，
// 而这里要回答的是"再不动手就把超限请求发出去"）。
//
// 钉的正是 §8 G1 实测到的形状：est 92,710 vs 阈值 92,480，只差 230——
// 第 1~2 级无可折可清、第 3 级中段见底、第 4 级烧了 2 次摘要调用被 would_grow 整体退回，
// 于是一份占真实窗口 91.5% 的请求原样发出。差 230 token 的超限，丢一组最旧的非保护消息就够，
// 但阶梯里没有任何一级"只为达标而裁"，这条保底把这一步补上。

// enforcement 的两个档位（ai.context.enforcement）。刻意只有两档：文档 §4.4 原本还有 block
// （超线就拒绝提交），但那条没有真调用方会想要「在第 47 分钟把任务判死」——留着就是假旋钮。
const (
	// EnforceObserve 旧行为：阶梯压不回阈值就原样提交，只把读数落进审计。
	EnforceObserve = "observe"
	// EnforceClip 默认档：再走一次 rescueClip 的确定性硬裁。
	EnforceClip = "clip"
)

// normalizeEnforcement 非法/缺省值一律收敛到 clip：默认裁定是「不交超限请求」，
// 一个手打的错值（或老库里没这一键）该落在安全的那一档，而不是悄悄退回 observe。
func normalizeEnforcement(v string) string {
	if v == EnforceObserve {
		return v
	}
	return EnforceClip
}

// StageEnforceClip 保底硬裁的阶段名（messages_compactions.last_stage 与审计行的新取值）。
const StageEnforceClip = "enforce_clip"

// rescueClip 把最旧的非 must-Keep 消息**按完整工具组**整组丢弃，每丢一组重算判据读数，
// 直到落回阈值或候选耗尽。
//
// must-Keep 口径（与 §4.3 的保留清单同源，全部走既有唯一出处，不另立判据）：
//   - system / user / notice 消息一律不碰（系统块、历史摘要、[原始需求] 与全部用户查询都在其中）；
//   - 尾部保护窗复用 pruneProtectedStart（按 assistant 轮计数，与第 1~2 级同一把尺子）；
//   - 含失败信号的组整组不碰（裁定：抹掉"已失败"会让模型重蹈覆辙）；
//   - 工具组原子：**保护是组的属性而不是格子边界**——组内任何一个成员（opener 或它认领的全部
//     结果，无论是否与 opener 连续）落进保护窗，整组就是受保护的。按「连续前缀 + e>start」
//     判跨界会被非连续结果绕开：实测一个 opener 认领两连排结果时，窗内那条结果会跟着前缀
//     一起被切走，反过来单独裁窗内成员又交出悬空调用——两种都是上游 400 的形状。
//
// 丢弃用**原数组下标 + keep 掩码**记：边删边比会让格子漂移，跨界判据（吃的是原始下标）
// 会在第二轮起把「前缀窗外、成员窗内」的组误判成可丢。
//
// 返回 estAfter 是**判据读数**（含锚点增量，与阈值同一货币），met=false 时它如实停在阈值上方——
// 调用方把它写进报告，面板上「裁完还超」就是可见的读数，不假装达标。
//
// threshold 由调用方从 decide 那一份唯一出处传入（与第 1~4 级同一把尺子），本函数不另算阈值。
func rescueClip(ms []model.ChatMessage, p Params, threshold int, estOf func([]model.ChatMessage) int) (out []model.ChatMessage, dropped, estAfter int, met bool) {
	start := pruneProtectedStart(ms, p.pruneOption().ProtectRecentTurns)
	keep := make([]bool, len(ms))
	for i := range keep {
		keep[i] = true
	}
	kept := func() []model.ChatMessage {
		survivors := make([]model.ChatMessage, 0, len(ms)-dropped)
		for i, m := range ms {
			if keep[i] {
				survivors = append(survivors, m)
			}
		}
		return survivors
	}
	est := estOf(ms)
	for est > threshold {
		first, last := -1, -1
		for i := 0; i < start; i++ {
			if !keep[i] || !rescueDroppable(ms[i]) {
				continue
			}
			g := i
			if ms[i].Role == model.RoleTool {
				// 结果自己不构成可丢单元：组从 opener 算起。定位不到 opener（孤儿结果）宁可不丢。
				oi, ok := rescueGroupStart(ms, i)
				if !ok {
					continue
				}
				g = oi
			}
			f, l, ok := rescueGroupSpan(ms, g)
			// 成员下标一律按**原始那份**、窗用**一次算定的原窗**比较：就地删元素会让格子漂移，
			// 「窗前缀里混着窗内成员」的组就会被按缩小后的窗误判成窗外候选
			// （拆组＝孤儿结果／悬空调用，两种都是上游 400 的形状）。
			// 组有任何成员落在窗内 ⇒ 整组保留；组内失败信号同理。
			if !ok || l >= start || !rescueGroupClear(ms, f, l+1) {
				continue
			}
			first, last = f, l
			break
		}
		if first < 0 {
			return kept(), dropped, est, false
		}
		// 掩码只盖**组本身**：rescueGroupSpan 收成员是扫全数组的（非连续结果也数进来），
		// 所以 [first,last] 可能盖到与这一组无关的格子——重复 callId 让某个结果排在更晚时，
		// 中间那条 user 就会被无条件的 `keep[i]=false` 连带抹掉。本函数的裁定是「system 与 user
		// 永不动」，那它就是掩码的硬边界（丢掉的 user 没有重建路径，代价是上游 400，见 enforceBudget）。
		marked := 0
		for i := first; i <= last; i++ {
			if !rescueDroppable(ms[i]) {
				continue
			}
			keep[i] = false
			marked++
		}
		if marked == 0 {
			return kept(), dropped, est, false // 整段盖不下任何可丢格子：候选耗尽，如实报未达标
		}
		dropped += marked
		est = estOf(kept())
	}
	return kept(), dropped, est, true
}

// rescueDroppable 保底裁剪的格子的初筛：assistant / tool 才可能进候选，
// 且失败信号的结果自己不进（含信号的组由 rescueGroupClear 在组维度整组保留）。
// system 与 user 永不动——它们是身份边界与任务本体。
func rescueDroppable(m model.ChatMessage) bool {
	switch m.Role {
	case model.RoleAssistant:
		return true
	case model.RoleTool:
		return !hasPruneErrorSignal(m.Content)
	default:
		return false
	}
}

// rescueGroupStart 从一条 role=tool 结果向前定位它的 opener（带匹配 callID 的 assistant）。
// 找不到（历史里本就有孤儿结果）返回 false——宁可不丢，也不留下拆组的形状。
// 只看最近的带调用 assistant：pruneArgsPreview 同一口径，结果永远排在调用之后。
func rescueGroupStart(ms []model.ChatMessage, idx int) (int, bool) {
	want := ms[idx].ToolCallID
	if want == "" {
		return 0, false
	}
	for i := idx - 1; i >= 0; i-- {
		m := ms[i]
		if m.Role != model.RoleAssistant || len(m.ToolCalls) == 0 {
			continue
		}
		for _, tc := range m.ToolCalls {
			if tc.ID == want {
				return i, true
			}
		}
		return 0, false // 最近的带调用 opener 不认领这条结果 ⇒ 它是孤儿
	}
	return 0, false
}

// rescueGroupSpan 以 g 处的组 leader 为原点，收齐整组成员的下标区间 [first, last]。
// 带调用的 assistant = opener：成员是它自己 + 全数组内认领其任一 callID 的结果
// （按数组顺序扫，非连续成员也数进来——保护判据看的是**有没有成员在窗内**，不是连不连续）。
// 无 opener 认领的 tool（孤儿结果）单条成组。
// 返回 ok=false 表示这一组交出的是悬空调用（opener 有调用却没等到任何结果）：整组保留。
func rescueGroupSpan(ms []model.ChatMessage, g int) (first, last int, ok bool) {
	m := ms[g]
	if m.Role != model.RoleAssistant || len(m.ToolCalls) == 0 {
		return g, g, true
	}
	ids := make(map[string]bool, len(m.ToolCalls))
	for _, tc := range m.ToolCalls {
		ids[tc.ID] = true
	}
	first, last, matched := g, g, 0
	for i := g + 1; i < len(ms); i++ {
		if ms[i].Role == model.RoleTool && ids[ms[i].ToolCallID] {
			last = i
			matched++
		}
	}
	if matched == 0 {
		return 0, 0, false // 悬空调用：调用发出去了、结果一条都没有，丢 opener 会撕出孤儿
	}
	return first, last, true
}

// rescueGroupClear 组内是否没有失败信号：错误判据长在**结果**上，而候选常从 opener 进——
// opener 自己永远「干净」，只在单个格子上查会把整条裁定绕过去（模型会重蹈被抹掉的覆辙）。
// 整组 [first, last] 内任何一条 tool 结果含信号 ⇒ 整组保留。
func rescueGroupClear(ms []model.ChatMessage, first, end int) bool {
	for i := first; i < end; i++ {
		if ms[i].Role == model.RoleTool && hasPruneErrorSignal(ms[i].Content) {
			return false
		}
	}
	return true
}
