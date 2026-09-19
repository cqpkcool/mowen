package buildmessage

import (
	"strings"
	"unicode/utf8"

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
const queriesPrefix = "[原始需求]"

const (
	// queriesMaxItems 最多保留的需求条数。保留**最早**的——原始需求比后续追问更重要。
	queriesMaxItems = 10
	// queriesMaxItemChars 单条需求截断长度（防止一条超长追问把整块撑爆）。
	queriesMaxItemChars = 500
)

// collectUserQueries 确定性抽取本会话用户提出的全部需求（去重、限长），用于跨压缩硬保留。
//
// 双源（与工作台账同构）：
//  1. 历史里已有的 [原始需求] 消息——跨压缩累积，否则第二次压缩时更早的需求就丢了；
//  2. src 中 role=user 的消息本身。
func collectUserQueries(src []model.ChatMessage) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" {
			return
		}
		if utf8.RuneCountInString(s) > queriesMaxItemChars {
			s = string([]rune(s)[:queriesMaxItemChars]) + "…"
		}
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
	if len(out) > queriesMaxItems {
		out = out[:queriesMaxItems]
	}
	return out
}

// attachUserQueries 把 [原始需求] 独立块注入压缩后的历史（无需求时原样返回）。
// 位置：紧随 [历史摘要] 之后——模型读到当前轮之前，先看到「任务到底要什么」。
func (c *DefaultCompactor) attachUserQueries(out, src []model.ChatMessage, r *Report) []model.ChatMessage {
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
func (c *DefaultCompactor) attachUserQueriesAt(out, src []model.ChatMessage, r *Report, pos int) []model.ChatMessage {
	qs := collectUserQueries(src)
	if r != nil {
		r.UserQueriesKept = len(qs)
	}
	if len(qs) == 0 {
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
	for _, q := range qs {
		b.WriteString("- " + strings.ReplaceAll(q, "\n", " ") + "\n")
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
