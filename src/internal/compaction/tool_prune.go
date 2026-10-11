package compaction

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// 本文件实现 P0-2「每轮旧工具输出 prune」（对齐 opencode compaction.ts::prune）。
//
// 为什么是最高优先级的实现项：压缩阈值 ≈ 窗口 × 0.85 × 0.85（128k 窗口 ≈ 92k token），
// 而一条终端命令的回喂上限是 20000 字符（≈5–10k token）——同一条命令跑十来次就占掉半个触发阈值，
// 而这些结果在若干轮之后几乎不再被需要。旧实现只有「整段压缩」这一把锤子：
// 要么不动，要么一次把整段历史摘要成一条（高失忆动作）。prune 补上中间那一层——渐进瘦身。
//
// 与压缩的关系（顺序不可颠倒）：prune 在 maybeCompactContext **之前**跑，
// 多数情况下 prune 就能把上下文压回阈值内，从而**避免一次整段摘要**，
// 直接降低「高失忆动作」的触发频次。这正是路线丙「不进上下文」的核心价值。

// PruneOption 旧工具输出清理参数（对齐 opencode PRUNE_PROTECT / PRUNE_MINIMUM）。
type PruneOption struct {
	// ProtectRecentTurns 跳过最近 N 个模型轮次（默认 2）。轮次以 assistant 消息为界——
	// 长任务往往只有开头一条 user，按 user 划分会让「最近 2 轮」覆盖全部历史，prune 完全失效。
	ProtectRecentTurns int
	// MinChars 单条小于该字符数不值得清理（默认 1500）：清理 200 字符换 200 字符的占位符是净亏损。
	MinChars int
	// MinGainTokens 累计收益低于该值不动手（默认 20000）：避免为省 3k 而扰动上下文（防抖动）。
	MinGainTokens int
	// ProtectErrors 保护含失败信号的结果（默认 true）。
	ProtectErrors bool
}

// PruneReport 一次 prune 的产出（可观测用）。
type PruneReport struct {
	// Done 是否真的动手（false = 收益不足或无可清理项，消息切片未被改动）。
	Done bool
	// Pruned 被替换为占位符的条数。
	Pruned int
	// GainTokens 实际释放的 token 数（原文 token − 占位符 token）。
	GainTokens int
	// KeptErrors 因含失败信号而被保护、未清理的条数。
	KeptErrors int
}

// pruneDefaults 缺省值（配置缺失/越界时的兜底，与 ai.context.prune* 默认值一致）。
const (
	pruneDefaultProtectTurns  = 2
	pruneDefaultMinChars      = 1500
	pruneDefaultMinGainTokens = 20000
	// pruneSignalWindowBytes 超长输出判定失败信号时头尾各看的字节数。
	pruneSignalWindowBytes = 4096
	// prunePreviewChars 占位符里保留的原文开头预览长度。
	prunePreviewChars = 200
	// pruneArgsPreviewChars 参数预览长度（让模型知道「用哪组参数重放」）。
	pruneArgsPreviewChars = 200
)

// normalized 填补缺省值（0 或负 → 默认），使调用方可以只填关心的字段。
func (o PruneOption) normalized() PruneOption {
	if o.ProtectRecentTurns <= 0 {
		o.ProtectRecentTurns = pruneDefaultProtectTurns
	}
	if o.MinChars <= 0 {
		o.MinChars = pruneDefaultMinChars
	}
	if o.MinGainTokens <= 0 {
		o.MinGainTokens = pruneDefaultMinGainTokens
	}
	return o
}

// PruneToolOutputs 把「最近 N 轮之外」的大块旧工具结果替换为占位摘要。
//
// 不变量（违反任一都会造成真实事故）：
//  1. 只改 role=tool 的 Content，**不删消息、不拆工具组**——
//     assistant.tool_calls 与对应 tool 结果一旦拆散，OpenAI 兼容端直接 400；
//  2. 最近 ProtectRecentTurns 个模型轮次完整保留（模型正在用）；
//  3. 含失败信号的结果永不清理：「已失败」这条信息本身是后续决策的依据，
//     清掉会让模型重蹈覆辙（headroom KeepErrorsConstraint 思想）；
//  4. 累计收益不足 MinGainTokens 则整体不动，返回**原切片**（同一底层数组，零副作用）；
//  5. 占位符必须给出「怎么拿回原文」的指引（重新调用 + 参数预览）。
func PruneToolOutputs(ms []model.ChatMessage, o PruneOption) ([]model.ChatMessage, PruneReport) {
	rep := PruneReport{}
	if len(ms) == 0 {
		return ms, rep
	}
	o = o.normalized()

	// 保护窗口的起点：最近 N 个模型轮次（以 assistant 消息为界）+ 最后一条 user 之后的内容。
	start := pruneProtectedStart(ms, o.ProtectRecentTurns)
	if start <= 0 {
		return ms, rep // 历史太短/整体受保护 → 不动手
	}

	// 第 1 遍：只挑候选、只算**净**收益，绝不改数据（收益不足时整单放弃）。
	// 占位符在这里就构造完成并估其成本：闸门、报告与占位符文案因此是同一个数（评审 D-26）。
	// 原实现此处用 `prunePlaceholderOverheadTokens = 200` 猜占位符成本，而实测一条带预览与
	// 取回指引的占位符远贵于此，于是闸门系统性低估成本、在净收益低于防抖动线时照样动手。
	type cand struct {
		idx  int
		ph   string
		gain int
	}
	var cands []cand
	net := 0
	for i := 0; i < start; i++ {
		m := ms[i]
		if m.Role != model.RoleTool {
			continue
		}
		if utf8.RuneCountInString(m.Content) < o.MinChars {
			continue // MinChars 的单位是「字符」，判长也必须按字符（评审 D-12 同族）
		}
		if strings.HasPrefix(m.Content, prunePlaceholderPrefix) {
			continue // 已是占位符，不重复清理
		}
		if o.ProtectErrors && hasPruneErrorSignal(m.Content) {
			rep.KeptErrors++
			continue
		}
		ph := prunePlaceholder(m, ms, i)
		gain := buildmessage.EstimateMessageTokens(m) -
			buildmessage.EstimateMessageTokens(model.ToolMessage(m.ToolCallID, m.Name, ph))
		if gain <= 0 {
			continue // 占位符比原文还长（短中文结果 + 长指引）：清了反而更占地方
		}
		cands = append(cands, cand{idx: i, ph: ph, gain: gain})
		net += gain
	}
	if len(cands) == 0 {
		return ms, rep
	}
	if net < o.MinGainTokens {
		return ms, rep // 收益不足：为了省一点点而扰动上下文不划算
	}

	// 第 2 遍：写时复制（不改动调用方传入的底层数组）。占位符已在第 1 遍构好，此处只落位。
	out := append([]model.ChatMessage(nil), ms...)
	for _, cd := range cands {
		out[cd.idx] = model.ToolMessage(out[cd.idx].ToolCallID, out[cd.idx].Name, cd.ph)
	}
	rep.Done = true
	rep.Pruned = len(cands)
	rep.GainTokens = net
	return out, rep
}

// pruneProtectedStart 返回受保护区的起始下标（该下标之后的消息一律不动）。
//
// 轮次按 assistant 消息计数（而非 user）：长任务通常只有开头一条 user，
// 若按 user 划分，「最近 2 轮」会覆盖整段历史，prune 直接失效——而那正是最需要它的场景。
// 另外把「最后一条 user 之后」也纳入保护：用户刚提出的新要求所在轮次不该被瘦身。
func pruneProtectedStart(ms []model.ChatMessage, turns int) int {
	if turns <= 0 {
		return len(ms)
	}
	start := 0
	seen := 0
	found := false
	for i := len(ms) - 1; i >= 0; i-- {
		if ms[i].Role == model.RoleAssistant {
			seen++
			if seen >= turns {
				start = i
				found = true
				break
			}
		}
	}
	if !found {
		return 0 // 轮次不足（任务还很年轻）→ 整体保护
	}
	// 最后一条 user 若更靠后（比 start 更新），保护窗口从它开始
	for i := len(ms) - 1; i > start; i-- {
		if ms[i].Role == model.RoleUser {
			start = i
			break
		}
	}
	return start
}

// prunePlaceholderPrefix 占位符前缀（供识别「已被清理」与去重）。
const prunePlaceholderPrefix = "[已清理]"

// prunePlaceholder 构造占位符：保留原文开头预览 + 原始规模 + 取回原文的指引。
//
// 关键：必须给出「怎么拿回原文」。否则模型看到一条被抹掉的结果，既不知道里面有什么，
// 也不知道该用什么参数重放——那比不清理更糟（它会瞎猜参数再调一次，正好是 R1 的打转）。
// 首选指引是 recall_context（按 callId 读副仓原文，纯读取）；重放只作为工具不可用时的退路。
//
// 占位符只描述**它自己那一条**（原始规模 + 取回指引）：整批的条数与释放量属 PruneReport，
// 写进每一条里会按条数重复占用额度，而且历史上那一版填的是没扣成本的毛值（评审 D-26）。
func prunePlaceholder(m model.ChatMessage, all []model.ChatMessage, idx int) string {
	name := safeName(m.Name)
	var sb strings.Builder
	sb.WriteString(prunePlaceholderPrefix + " [tool=" + name + "] 较早前的工具结果已清理以释放上下文" +
		"（原始 " + itoaLocal(utf8.RuneCountInString(m.Content)) + " 字符 / " +
		itoaLocal(strings.Count(m.Content, "\n")+1) + " 行）。\n")
	args := pruneArgsPreview(all, idx, m.ToolCallID)
	if m.ToolCallID != "" {
		// 首选 recall_context 而不是重放：原文在截断前已完整进副仓，重跑不幂等的调用
		// （测试 / 构建 / git / 写文件）要么改动状态，要么复现不出同样的输出。
		sb.WriteString("如需完整内容，用 recall_context 工具取回那次调用的存档原文（纯读取，不会重新执行命令）：call_id=\"" +
			m.ToolCallID + "\"；原文很长时用 offset_line / max_lines 分段读。\n")
	}
	if args != "" {
		sb.WriteString("（若没有 recall_context 工具可用，才退回到用相同参数重新调用该工具；参数预览：" + args + "）\n")
	} else if m.ToolCallID == "" {
		sb.WriteString("如需完整内容，请用相同参数重新调用该工具。\n")
	}
	sb.WriteString("---- 原文开头预览 ----\n")
	sb.WriteString(truncateRunes(m.Content, prunePreviewChars))
	return sb.String()
}

// pruneArgsPreview 回溯找到本次 tool 结果对应的调用参数（按 ToolCallID 在 assistant.tool_calls 里匹配）。
func pruneArgsPreview(all []model.ChatMessage, idx int, toolCallID string) string {
	if toolCallID == "" {
		return ""
	}
	for i := idx - 1; i >= 0; i-- {
		m := all[i]
		if m.Role != model.RoleAssistant || len(m.ToolCalls) == 0 {
			continue
		}
		for _, tc := range m.ToolCalls {
			if tc.ID == toolCallID {
				return truncateRunes(tc.Arguments, pruneArgsPreviewChars)
			}
		}
		return "" // 最近的 opener 不含该 id → 不再往前找
	}
	return ""
}

// pruneErrorMarkers 失败信号关键词（与 guard.abnormalMarkers 同源语义）。
//
// 因分层限制在此镜像一份：buildmessage 位于 agent/guard 之下，不可反向依赖上层包。
// 语义完全一致——「输出含失败信号 ⇒ 不清理 / 不误判为可自愈」。
var pruneErrorMarkers = []string{
	"error", "failed", "fatal", "panic", "exception", "traceback",
	"denied", "not found", "no such file",
	"错误", "失败", "异常", "报错", "拒绝", "不存在", "找不到", "无法",
}

// hasPruneErrorSignal 输出是否含失败信号（大小写不敏感；超长文本只看头尾，失败原因常在尾部）。
func hasPruneErrorSignal(s string) bool {
	if s == "" {
		return false
	}
	low := strings.ToLower(s)
	if len(low) > pruneSignalWindowBytes*2 {
		// 只取头尾各一段判定（与 impl.looksLikeError 同思路）：失败信号几乎总在尾部，
		// 而对 100k 字符全文跑十余条匹配属无谓开销。
		//
		// 两侧各向内多读 pruneMarkerSlackBytes（评审 D-23）：标记只要**正好跨在窗口边界上**，
		// 头窗拿到前半、尾窗拿到后半，两边都匹配不上——实测「长度 8300、标记位于 4201..4206」
		// 时旧实现返回 false，于是第 2 级把一条**失败**的工具结果换成了占位符，
		// 不变量 3 恰好在最该生效的长日志上有个 6~12 字节宽的洞（ASCII 标记同样会中）。
		// 让两侧各重叠一个「最长标记」的宽度之后，口径变成一句干净的话：
		// **凡起点落在头窗内、或终点落在尾窗内的标记，一定完整可见**。
		//
		// 中段仍然不看——那是本函数既有的取舍，不是本轮要扩大的范围。
		edge := pruneSignalWindowBytes + pruneMarkerSlackBytes
		return containsAny(low[:minInt(edge, len(low))], pruneErrorMarkers) ||
			containsAny(low[maxInt(0, len(low)-edge):], pruneErrorMarkers)
	}
	return containsAny(low, pruneErrorMarkers)
}

// pruneMarkerSlackBytes 头尾窗口各自向内让出的重叠量 = 最长标记字节数 − 1。
//
// 在 init 里从 pruneErrorMarkers 现算：往词表里加一条更长的标记，窗口自动跟上，
// 不用记得回来改这个数（写死常数正是 D-23 那个洞能长期存在的原因）。
var pruneMarkerSlackBytes int

func init() {
	longest := 0
	for _, k := range pruneErrorMarkers {
		if len(k) > longest {
			longest = len(k)
		}
	}
	pruneMarkerSlackBytes = longest - 1
}

func containsAny(s string, subs []string) bool {
	for _, k := range subs {
		if strings.Contains(s, k) {
			return true
		}
	}
	return false
}

// itoaLocal 局部小工具。
func itoaLocal(n int) string { return fmt.Sprintf("%d", n) }
