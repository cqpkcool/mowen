package buildmessage

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// 本文件实现「长期记忆锚点」——即「永不过期、每次模型调用都必须看见」的那一小部分信息。
//
// 背景：现有 [原始需求] / [工作台账] / [任务进度] 三个块**只在压缩发生时**注入
//（compactor.go fullReplace 与 structuralCompact 末尾），上下文没超预算时模型反而看不到它们；
// 且 collectUserQueries 每条截 500 字符、最多 10 条。也就是说「保护强度」与「什么时候需要它」成反比。
//
// 锚点层把这块从「压缩的产物」提升为「常驻层」：
//   - 每次模型调用都注入（与是否压缩无关）；
//   - 全部由**确定性规则**抽取（红线：不得引入 LLM 判定重要事实）；
//   - 内容级而非名字级：既要「改过哪些文件」，也要「用户禁止做什么」。

// ------------------------------------------------------------ 关键实体抽取

// 实体 = 模型无法自行再造、丢了就再也答不上来的硬标识：路径、文件名、符号、错误码、端口、版本号、Issue 号。
// 它们同时承担两个职责：
//  1. 喂给 recall.go 做「实体级硬召回」（用户在提问里念到它 ⇒ 必召回，不参与打分竞争）；
//  2. 出现在 [长期记忆] 块里，让模型随时知道本会话的「名词表」。
var (
	// 路径（含至少一个分隔符）：src/internal/agent/impl/default_agent.go
	reEntityPath = regexp.MustCompile(`[\w.\-]+(?:[/\\][\w.\-]+)+`)
	// 带扩展名的文件名：worker.db / ai-default-specs.properties
	reEntityFile = regexp.MustCompile(`\b[\w.\-]+\.(?:go|js|ts|tsx|jsx|py|rb|rs|java|c|h|cpp|cs|sh|sql|md|json|ya?ml|to?ml|ini|conf|properties|html|css|log|txt|csv|xlsx?|docx?|pptx?|pdf|zip|rar|tar|gz|exe|dll|env)\b`)
	// snake_case 标识符：maybe_compact_context
	reEntitySnake = regexp.MustCompile(`\b[a-zA-Z][a-zA-Z0-9]*_[a-zA-Z0-9_]+\b`)
	// camelCase 标识符：recentWorkTail
	reEntityCamel = regexp.MustCompile(`\b[a-z][a-zA-Z0-9]*[A-Z][A-Za-z0-9]*\b`)
	// 反引号内的任意标识（`ENV:KEY` 之类）
	reEntityBacktick = regexp.MustCompile("`([^`\n]{2,64})`")
	// IPv4:port 或 :port
	reEntityAddr = regexp.MustCompile(`\b(?:\d{1,3}\.){3}\d{1,3}:\d{2,5}\b`)
	reEntityPort = regexp.MustCompile(`:\d{2,5}\b`)
	// 大写错误码 / 常量，两种形态：
	//   - 带下划线：ERR_MODULE_NOT_FOUND / E_NOT_FOUND
	//   - 无下划线全大写：ECONNREFUSED / ECONNRESET / NULLPOINTER
	//     为什么会漏过这种：早期只写了「必须含下划线」的形态，而 Redis/Node 的原生错误码
	//     （ECONNREFUSED / ETIMEDOUT / EADDRINUSE）恰恰都是单串全大写——
	//     实体抽不到 ⇒ 用户在提问里念到它时无法触发硬召回，失忆照旧。
	reEntityErrorCode = regexp.MustCompile(`\b[A-Z][A-Z0-9]{3,}(?:_[A-Z0-9]+)+\b`)
	reEntityCaps      = regexp.MustCompile(`\b[A-Z][A-Z0-9]{4,}\b`)
	// Issue / PR 号：#1234
	reEntityIssue = regexp.MustCompile(`#\d{2,7}\b`)
	// 版本号：v1.2.3 / node 22.22.2
	reEntityVersion = regexp.MustCompile(`\bv?\d+\.\d+(?:\.\d+)?\b`)
)

// entityExtractors 抽取顺序（先结构化的，后泛化的）。
var entityExtractors = []*regexp.Regexp{
	reEntityAddr, reEntityErrorCode, reEntityCaps, reEntityIssue,
	reEntityPath, reEntityFile, reEntityBacktick,
	reEntitySnake, reEntityCamel, reEntityVersion, reEntityPort,
}

// ExtractEntities 抽取文本中的关键实体（去重、保序、低频过滤）。
//
// limit<=0 时用默认上限 40。返回结果可直接 Join 成 context_archives.entities。
//
// 注意：这里刻意**不做**实体类型识别（不区分路径还是错误码），因为下游两个消费方
// （硬召回的包含判断、锚点块的人读清单）都只需要「这个串是不是值得盯住」，分类只会带来漏召。
func ExtractEntities(text string, limit int) []string {
	if text == "" {
		return nil
	}
	if limit <= 0 {
		limit = 40
	}
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		s = strings.Trim(strings.TrimSpace(s), "`\"'（）()、，。;；:：")
		if len(s) < 3 || len(s) > 120 {
			return
		}
		// 纯数字/纯标点不具召回价值
		if !hasLetterOrCJK(s) {
			return
		}
		key := strings.ToLower(s)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, s)
	}
	for _, re := range entityExtractors {
		for _, m := range re.FindAllStringSubmatch(text, -1) {
			s := m[0]
			if len(m) > 1 && m[1] != "" {
				s = m[1]
			}
			add(s)
			if len(out) >= limit {
				return out
			}
		}
	}
	// 路径优先：路径往往比它的某一级文件名更有指向性，把含分隔符的排前面。
	sort.SliceStable(out, func(i, j int) bool {
		pi, pj := strings.ContainsAny(out[i], "/\\"), strings.ContainsAny(out[j], "/\\")
		if pi != pj {
			return pi
		}
		return len(out[i]) > len(out[j])
	})
	return out
}

func hasLetterOrCJK(s string) bool {
	for _, r := range s {
		if r < 0x80 && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return true
		}
		if r >= 0x3400 { // CJK 及以后（含中日韩、全角）
			return true
		}
	}
	return false
}

// MatchEntities 返回 query 中包含（不区分大小写子串）的实体集合。
// 这是「实体级硬召回」的判定入口：命中即必召回。
func MatchEntities(query string, entities []string) []string {
	if query == "" || len(entities) == 0 {
		return nil
	}
	q := strings.ToLower(query)
	var out []string
	for _, e := range entities {
		if len(e) < 3 {
			continue
		}
		if strings.Contains(q, strings.ToLower(e)) {
			out = append(out, e)
		}
	}
	return out
}

// ------------------------------------------------------------ 约束与禁令抽取

// 约束/禁令词（丢了会让句子反转义的那些词）。
// 中英双语：本项目的对话里中文为主，代码/命令为英文，两者都得覆盖。
var constraintMarkers = []string{
	// 中文否定 / 情态 / 禁令
	"不要", "不许", "不能", "不得", "禁止", "严禁", "避免", "千万别", "绝不", "别改", "别用", "勿",
	"必须", "只能", "务必", "一定", "仅限", "除非", "前提是", "记得", "务必不要",
	// 英文
	"don't", "do not", "never", "must", "must not", "only use", "unless", "avoid",
	"forbidden", "prohibited", "make sure", "remember",
}

// ExtractConstraints 从用户原话里抽出含「约束/禁令/强情态」的句子（**保留原句**，含否定词）。
//
// 为什么必须保留原句而不是提炼成要点：
// headroom 项目实测过 token 级保护的效果——「不要修改配置文件」被摘要成「可修改配置」这种
// 反向错误，来自**提炼时丢掉否定词**，而不来自压缩本身。把确定性的原句直接贴回去，
// 比让 LLM 复述一遍安全得多（且零 LLM 调用）。
//
// texts 传若干个文本（通常是会话里的所有 user 消息，旧→新）；返回按输入顺序去重后的句子。
func ExtractConstraints(texts []string, limit int) []string {
	if limit <= 0 {
		limit = 8
	}
	seen := map[string]bool{}
	var out []string
	for _, t := range texts {
		for _, sent := range SplitSentences(t) {
			s := strings.TrimSpace(sent)
			if len([]rune(s)) < 4 {
				continue
			}
			low := strings.ToLower(s)
			hit := false
			for _, m := range constraintMarkers {
				if strings.Contains(low, m) {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
			key := strings.ToLower(s)
			if seen[key] {
				continue
			}
			seen[key] = true
			runes := []rune(s)
			if len(runes) > 200 {
				s = string(runes[:200]) + "…"
			}
			out = append(out, s)
			if len(out) >= limit {
				return out
			}
		}
	}
	return out
}

var sentenceSplitRe = regexp.MustCompile(`(?s)([^。！？!?\n;；]{4,})([。！？!?\n;；]?)`)

// SplitSentences 按中英文句读切句（保留标点，便于原样回贴）。
func SplitSentences(s string) []string {
	var out []string
	for _, m := range sentenceSplitRe.FindAllStringSubmatch(s, -1) {
		sent := strings.TrimSpace(m[1])
		if sent == "" {
			continue
		}
		out = append(out, sent)
	}
	if len(out) == 0 && strings.TrimSpace(s) != "" {
		out = append(out, strings.TrimSpace(s))
	}
	return out
}

// ------------------------------------------------------------ 锚点块组装

// AnchorInput 锚点块的输入（全部来自确定性抽取，无 LLM 参与）。
type AnchorInput struct {
	// OriginalNeed 首条用户消息原文（原始需求）。由调用方负责截断。
	OriginalNeed string
	// Constraints 用户明确说过的约束/禁令原句。
	Constraints []string
	// Entities 本会话已涉及的关键实体（跨轮累积）。
	Entities []string
	// Decisions 已确认的结论/决策句（可选：从 assistant 消息里确定性抽取）。
	Decisions []string
}

// AnchorBlock 组装 [长期记忆] 块；返回块文本与估算 token 数。
//
// 组装原则：
//  1. 全部字段可选——任何一块为空就不渲染该小节，绝不产出「## 约束与禁令（无）」这种噪声；
//  2. 明确声明「不在历史摘要里不代表没发生过」，直接对治模型「摘要里没有就是没做过」的默认假设；
//  3. 上限由调用方按预算裁剪（本函数不静默丢弃，避免「以为注入了其实没注入」）。
func AnchorBlock(in AnchorInput) (string, int) {
	var b strings.Builder
	b.WriteString(anchorHeader)
	wrote := false

	if s := strings.TrimSpace(in.OriginalNeed); s != "" {
		b.WriteString("\n## 原始需求（本会话第 1 轮，原文）\n")
		b.WriteString(s)
		b.WriteString("\n")
		wrote = true
	}
	if len(in.Constraints) > 0 {
		b.WriteString("\n## 约束与禁令（用户原句，必须始终遵守）\n")
		for i, c := range in.Constraints {
			b.WriteString(itoaAnchor(i + 1))
			b.WriteString(". ")
			b.WriteString(c)
			b.WriteString("\n")
		}
		wrote = true
	}
	if len(in.Entities) > 0 {
		b.WriteString("\n## 关键实体（本会话已涉及，提问涉及它们时请优先参考）\n")
		b.WriteString(strings.Join(in.Entities, " · "))
		b.WriteString("\n")
		wrote = true
	}
	if len(in.Decisions) > 0 {
		b.WriteString("\n## 已确认的决策/结论\n")
		for i, d := range in.Decisions {
			b.WriteString(itoaAnchor(i + 1))
			b.WriteString(". ")
			b.WriteString(d)
			b.WriteString("\n")
		}
		wrote = true
	}
	if !wrote {
		return "", 0
	}
	b.WriteString("\n以上内容长期有效；它们不出现在「历史摘要」中时，不代表没有发生过。\n")
	return b.String(), EstimateTokens(b.String())
}

const anchorHeader = BlockAnchor + " · 本会话固定锚点]"

func itoaAnchor(n int) string {
	if n < 10 {
		return string(rune('0' + n))
	}
	return strconv.Itoa(n)
}

// TrimToTokens 把文本按 token 预算裁剪（超出部分只保留前缀）——用于给锚点块兜底。
// 与 all-or-nothing 的区别：宁可给半截也不要整块消失（半截至少保住原始需求）。
func TrimToTokens(s string, maxTokens int) string {
	if maxTokens <= 0 {
		return ""
	}
	tot := EstimateTokens(s)
	if tot <= maxTokens {
		return s
	}
	r := []rune(s)
	// 二分找最长前缀
	lo, hi := 0, len(r)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if EstimateTokens(string(r[:mid])) <= maxTokens {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return string(r[:lo]) + "\n…[其余内容因预算省略]"
}
