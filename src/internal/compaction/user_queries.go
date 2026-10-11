package compaction

import (
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// 原始需求保留（P0-5，2026-09-11 新增）——根治「多轮任务第 2 次压缩后，最初需求与约束丢失」。
//
// 背景：`structuralCompact` 路径有 <user_queries> 保留逻辑，但**默认路径 fullReplace 没有**。
// fullReplace 把整段历史交给 LLM 摘要，原始请求只是其中一条普通消息——摘要器为了省 token
// 常常把它压缩成一句「用户要求做 X」而丢掉具体约束。多轮任务第 2 次压缩后，最初的需求与约束
// 就彻底消失，模型只能靠最近的对话片段猜任务目标，于是重推计划、重做已完成步骤。
//
// 解法：把用户的全部需求**独立成一条系统消息**硬保留，跨压缩确定性复制。
//
// ⚠️ 关键点：必须**独立成消息**而非塞进摘要文本——摘要在下一次压缩时又会被 LLM 改写一次，
// 而独立块是确定性复制的（对齐 grok-build separate_prior_user_queries）。
const queriesPrefix = buildmessage.BlockQueries

const (
	// queriesHeadKeep 头部保留的早期需求条数（原始需求比后续追问更重要）。
	queriesHeadKeep = 5
	// queriesTailKeep 尾部保留的近期需求条数。
	//
	// 旧实现是 queriesMaxItems=10 的 `out = out[:10]`——只保最早 10 条。这正是台账 P0-3
	// 修掉的缺陷的**镜像**：长任务里「改成只要中文界面」这类**修正性约束**通常出现在第 11 轮
	// 之后，而这个块只记得开头，此后没有任何确定性载体能带它穿过下一次压缩
	// （台账保文件、进度保步骤、摘要靠 LLM 碰运气）。评审 D-24。
	queriesTailKeep = 5
	// queriesMaxItemChars 单条需求截断长度（防止一条超长追问把整块撑爆）。
	queriesMaxItemChars = 500
)

// queriesOmittedText 溢出说明（措辞沿用 D-17 的口径：这段文本本身就是存储，
// 没写进来的不是「暂时收起」而是「已经从需求块消失，下一次也回不来」）。
//
// ⚠️ 绝不能以 "- " 开头：collectUserQueries 会把块里每一条 `- ` 行当成一条需求回读，
// 写成列表项就变成「凭空多出一条用户没提过的需求」。
func queriesOmittedText(omitted int) string {
	return "（中间 " + strconv.Itoa(omitted) + " 条需求未列出（需求块容量已满，后续压缩也不会恢复））"
}

// splitQueriesForKeep 保头 + 保尾，返回（早期项, 近期项, 被省略条数）。
//
// 三段而非一个扁平列表：渲染时省略说明必须正好插在**真正被省略的位置**，
// 让模型知道开头与结尾之间确实缺了东西。
func splitQueriesForKeep(in []string) (head, tail []string, omitted int) {
	if len(in) <= queriesHeadKeep+queriesTailKeep {
		return in, nil, 0
	}
	omitted = len(in) - queriesHeadKeep - queriesTailKeep
	return in[:queriesHeadKeep], in[len(in)-queriesTailKeep:], omitted
}

// collectUserQueries 确定性抽取本会话用户提出的全部需求（去重、单条限长），用于跨压缩硬保留。
//
// 这里**不做条数封顶**——容量裁剪在渲染时按「保头 + 保尾 + 中缝说明」进行（splitQueriesForKeep），
// 截在这里渲染方就数不出被省略了几条、也无从知道省略的位置。
//
// 双源（与工作台账同构）：
//  1. 历史里已有的 [原始需求] 消息——跨压缩累积，否则第二次压缩时更早的需求就丢了；
//  2. src 中 role=user 的消息本身。
func collectUserQueries(src []model.ChatMessage) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		// 需求块同样是「渲染出去、下一次压缩再按行读回来」的存储：一条多行需求
		// 会在块里造出好几个看似独立的条目（评审 D-28），所以先折成单行再去重。
		s = strings.TrimSpace(singleLine(s))
		if s == "" {
			return
		}
		s = truncateRunes(s, queriesMaxItemChars)
		if seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	// 1) 先吸收历史块（保持最早需求在前）
	for _, m := range src {
		if m.Role != model.RoleSystem {
			continue
		}
		// 1a) 独立块 [原始需求]（fullReplace 路径产出）
		if strings.HasPrefix(m.Content, queriesPrefix) {
			for _, ln := range strings.Split(m.Content, "\n") {
				if strings.HasPrefix(ln, "- ") {
					add(strings.TrimPrefix(ln, "- "))
				}
			}
			continue
		}
		// 1b) 内嵌块 <user_queries>…</user_queries>（structuralCompact 路径产出）。
		// 两条压缩路径会交替发生（摘要器失败时回退），若不互相识别，
		// 从 structuralCompact 切到 fullReplace 时需求就丢了。
		if i := strings.Index(m.Content, "<user_queries>"); i >= 0 {
			rest := m.Content[i+len("<user_queries>"):]
			if j := strings.Index(rest, "</user_queries>"); j >= 0 {
				rest = rest[:j]
			}
			for _, ln := range strings.Split(rest, "\n") {
				add(strings.TrimSpace(ln))
			}
		}
	}
	// 2) 再补 src 中真实的 user 消息
	for _, m := range src {
		if m.Role != model.RoleUser {
			continue
		}
		add(m.Content)
	}
	return out
}

// attachUserQueries 把 [原始需求] 独立块注入压缩后的历史（无需求时原样返回）。
// 位置：紧随 [历史摘要] 之后——模型读到当前轮之前，先看到「任务到底要什么」。
func (c *DefaultCompactor) attachUserQueries(out, src []model.ChatMessage, r *buildmessage.Report) []model.ChatMessage {
	pos := 0
	if len(out) > 0 && out[0].Role == model.RoleSystem && strings.HasPrefix(out[0].Content, summaryPrefix) {
		pos = 1
	}
	return c.attachUserQueriesAt(out, src, r, pos)
}

// attachUserQueriesAt 在指定下标处注入 [原始需求] 块。
//
// 需要显式下标的原因：structuralCompact 要保持「head 区在最前」这一既有不变量，
// 因此把需求块插在 head + 摘要之后，而不是最前面（插最前会把 head 消息挤到第 2 条，
// 破坏「开头若干条永远原样保留」的语义与相关断言）。
func (c *DefaultCompactor) attachUserQueriesAt(out, src []model.ChatMessage, r *buildmessage.Report, pos int) []model.ChatMessage {
	qs := collectUserQueries(src)
	head, tail, omitted := splitQueriesForKeep(qs)
	kept := len(head) + len(tail)
	if r != nil {
		r.UserQueriesKept = kept
	}
	if kept == 0 {
		return out
	}
	// 移除 out 中已有的需求块（避免每次压缩重复叠加一条）
	filtered := make([]model.ChatMessage, 0, len(out)+1)
	for _, m := range out {
		if m.Role == model.RoleSystem && strings.HasPrefix(m.Content, queriesPrefix) {
			continue
		}
		filtered = append(filtered, m)
	}
	var b strings.Builder
	b.WriteString(queriesPrefix + " 以下是本会话用户提出的全部需求（自动记录，跨上下文压缩保留）：\n")
	writeLine := func(q string) {
		b.WriteString("- " + strings.ReplaceAll(q, "\n", " ") + "\n")
	}
	// 保头 + 保尾，省略说明插在真正缺的那一段中间（评审 D-24）。
	for _, q := range head {
		writeLine(q)
	}
	if omitted > 0 {
		b.WriteString(queriesOmittedText(omitted) + "\n")
	}
	for _, q := range tail {
		writeLine(q)
	}
	b.WriteString("⚠️ 这些是已提出的需求；其中已完成的部分（见工作台账与任务进度）请勿重复执行。")
	if pos < 0 {
		pos = 0
	}
	if pos > len(filtered) {
		pos = len(filtered)
	}
	res := make([]model.ChatMessage, 0, len(filtered)+1)
	res = append(res, filtered[:pos]...)
	res = append(res, model.SystemMessage(b.String()))
	res = append(res, filtered[pos:]...)
	return res
}
