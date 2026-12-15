package compaction

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// 本文件是「块即存储」这一族的唯一出处：压缩造出来的每种常驻块，它的成员清单、识别、
// 剔除、跨压缩携带的规则都在这里。
//
// 为什么从 compactor.go 里搬出来（体量围栏 1000 行只是引子，真正的原因是改动理由不同）：
// compactor.go 因「算法怎么裁」而改，本文件因「又新增了哪种块」而改。混在一起时，
// 每次加一种块都要重读一遍两条压缩路径；而 D-29 那条事故恰恰就是「新增的块没被某一条
// 路径认出来」——清单和判定只放一处，是这条缺陷的结构化防线。
// compactReminderPrefix 压缩后提醒块的前缀（供识别与去重，勿改写文案前缀）。
// 字面量住在 buildmessage：那是「这条消息是谁造的」判据与压缩侧共用的同一份头部。
const compactReminderPrefix = buildmessage.BlockCompacted

// experienceGuidancePrefix 「应用到当前会话」写进 messages 的 system 指引头部。
//
// 它与压缩自己造的那几块不同：内容不是压缩器生成的，是用户从工作流应用进来的，
// 但同样必须**原样跨压缩携带**——否则一次 fullReplace 把 marker 摘要成一句转述，
// 「移除指引」按前缀再也找不到那一行，变成静默空操作；反复应用/移除还在库里累加行。
// 登记进 deterministicBlockPrefixes 是为了让它不进摘要器 feed，重建由
// attachExperienceGuidance 从源消息里逐字取回（两条压缩路径都调）。
const experienceGuidancePrefix = buildmessage.BlockExperienceGuidance

// compactReminder 构造压缩后的一次性提醒。
//
// 注入位置是**尾部**（不动 system 前缀，保 prompt cache）；生命周期为一次性：
// splitBlocks 会在下一次压缩时把它剔出摘要 feed，不会随摘要链累积。
//
// 三条明确出路（而不是泛化的「你重复了」）：重述已完成 / 剩余待办 / 下一步唯一动作。
func compactReminder() model.ChatMessage {
	return model.SystemMessage(compactReminderPrefix + ` 上面的对话历史刚刚被压缩为摘要。续做前请先用 3–5 条要点重述：
① 已完成（见 [工作台账] / [任务进度]）
② 剩余待办
③ 下一步唯一动作
⚠️ 已完成项请勿重复执行；修改已有文件前先 read_file 确认最新内容，只做最小增量修改。`)
}

// deterministicBlockPrefixes 是「块即存储」的全部成员（摘要块除外，它另有规则）。
//
// 只留这一份清单：每条压缩路径、每次重建都要问同一个问题「这条消息是不是我上轮造的块」，
// 两处各列一遍就会有一处漏掉某一种块（漏了 [任务进度] 就已经把它摘要成一段散文了）。
var deterministicBlockPrefixes = []string{
	ledgerPrefix, readPrefix, queriesPrefix, todoPrefix, constraintPatchPrefix, compactReminderPrefix,
	experienceGuidancePrefix,
}

// isDeterministicBlock 判定一条消息是不是压缩自己造出来的确定性块。
//
// 判据是「role=system + 前缀」，和块的重建方共用同一批前缀常量——块文案改字不会漏判，
// 但**新增一种块必须在这里登记**，否则它会跟着下一轮进摘要器并被改写。
func isDeterministicBlock(m model.ChatMessage) bool {
	if m.Role != model.RoleSystem {
		return false
	}
	for _, p := range deterministicBlockPrefixes {
		if strings.HasPrefix(m.Content, p) {
			return true
		}
	}
	return false
}

// carriedExperienceGuidance 从**源消息**里逐字取回经验指引块（按内容去重，保序）。
//
// 这类块的内容不是压缩器生成的，不能像 [工作台账] 那样由状态重建，只能原样搬回来。
// 去重是必要的：用户在同一会话里反复「应用 / 移除」会留下多条内容相同的行，
// 原样全搬就会每压一次翻一倍，正好把上下文撑爆。
func carriedExperienceGuidance(src []model.ChatMessage) []model.ChatMessage {
	seen := map[string]bool{}
	out := make([]model.ChatMessage, 0, 2)
	for _, m := range src {
		if m.Role != model.RoleSystem || !strings.HasPrefix(strings.TrimSpace(m.Content), experienceGuidancePrefix) {
			continue
		}
		key := strings.TrimSpace(m.Content)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, m)
	}
	return out
}

// attachExperienceGuidance 把原样携带块插回 out 的 pos 处（紧随摘要 / head 之后）。
// 必须在 enforceBudget 之后调：预算兜底只管历史，注入块不该被它裁掉。
func attachExperienceGuidance(out, src []model.ChatMessage, pos int) []model.ChatMessage {
	for _, m := range carriedExperienceGuidance(src) {
		out = insertAt(out, pos, m)
		pos++
	}
	return out
}

// stripDeterministicBlocks 剔掉列表里的确定性块，其余消息保持原顺序。
func stripDeterministicBlocks(ms []model.ChatMessage) []model.ChatMessage {
	out := make([]model.ChatMessage, 0, len(ms))
	for _, m := range ms {
		if isDeterministicBlock(m) {
			continue
		}
		out = append(out, m)
	}
	return out
}

// summaryPriorKeepMax 摘要之后最多再原样保留几轮「旧摘要」（D-31）。
//
// 2 是「够续上工作」的最小值：上一轮 + 上上轮。再多留一档就是在用常驻 token 换一份
// 本来可以被再摘要吸收的内容——而它每一轮都在场。
const summaryPriorKeepMax = 2

// keepPriorSummaries 把既有摘要按轮切成「原样保留（最近若干条）」与「降级回喂（更早的）」。
func keepPriorSummaries(prior []string) (keep, foldOlder []string) {
	if len(prior) <= summaryPriorKeepMax {
		return prior, nil
	}
	cut := len(prior) - summaryPriorKeepMax
	return prior[cut:], prior[:cut]
}

// splitBlocks 一次扫描把消息列表拆成三份：(旧摘要各轮, 上一轮补块的原句, 可摘要的 feed)。
//
// 确定性块一律不进 feed（理由写在 isDeterministicBlock）；补块的句子被单独抽出来，是为了
// **原样带到本轮重建**（D-30），而不是让摘要器再改写一遍。
//
// keepSummariesOut=false 时摘要块仍留在 feed 原位（fullReplace 路径：整段历史折成一条新摘要，
// 旧摘要不回喂就等于内容凭空消失）。true 时抽出原样保留（structuralCompact：head/tail 还在，
// 中段只需摘要本轮新增，旧摘要不必再花一次 token 重写）。
//
// 与它取代的 splitForResummary 的差别：**user 消息不再被抽出来**。它此前只留在摘要文本内嵌的
// <user_queries> 里，那份副本没有上界、每轮再抄一遍（D-31 的主项）；现在它留在 feed 中由摘要器
// 正常吸收，逐字保留则交给有上界的 [原始需求] 独立块——两条压缩路径同一口径。
func splitBlocks(ms []model.ChatMessage, keepSummariesOut bool) (feed []model.ChatMessage, prior []string, patchLines []string) {
	feed = make([]model.ChatMessage, 0, len(ms))
	for _, m := range ms {
		switch {
		case m.Role == model.RoleSystem && strings.HasPrefix(m.Content, summaryPrefix):
			if !keepSummariesOut {
				feed = append(feed, m)
				continue
			}
			if body := strings.TrimSpace(strings.TrimPrefix(m.Content, summaryPrefix)); body != "" {
				prior = append(prior, body)
			}
		case isDeterministicBlock(m):
			if strings.HasPrefix(m.Content, constraintPatchPrefix) {
				patchLines = append(patchLines, parseConstraintPatch(m.Content)...)
			}
		default:
			feed = append(feed, m)
		}
	}
	return
}
