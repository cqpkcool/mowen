package buildmessage

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/mowen/mowen-go/src/internal/client/model"
)

// 本文件实现 P0-3「摘要关键约束 must-keep + 验收闸门」。
//
// 要解决的问题：9 段摘要解决了「结构」，但没解决「语义保真」。
// 压缩后最致命的不是忘了某段对话，而是**把「不要修改 package.json」压成「可以调整 package.json」**——
// 一个否定词的丢失会让整句翻转成反义，而模型会照着反义去执行，且毫无察觉。
//
// 两道防线（都不引入小模型调用，成本近似为零）：
//   (a) 源头：摘要提示词增加第 10 段「约束与禁令」，要求逐字列出否定/情态词与已失败的方案
//       （依据 headroom 实测：加这一段后否定词保留率 73.5%→91.9%，压缩率仅损失 0.2 个百分点）；
//   (b) 事后：确定性验收闸门——从待摘要原文里抽出「丢了会翻转语义」的 token，
//       检查摘要是否还留着；留不住就先重试一次，仍不足则用**确定性补块**把原句贴回去。

// mustKeepModalWords 否定 / 情态 / 禁令词：这类词丢了，句子会翻转成反义。
var mustKeepModalWords = []string{
	// 中文
	"不要", "不得", "禁止", "不许", "不能", "不可", "切勿", "务必", "必须", "只能",
	"除非", "避免", "仅限", "仅限", "不应", "免于",
	// 英文
	"never", "don't", "do not", "must", "must not", "shall not", "only",
	"avoid", "forbidden", "unless", "should not", "cannot", "prohibited",
}

// mustKeepEntityRe 硬实体：路径 / 文件名 / 版本号 / UUID / CLI flag / 大写常量 / IP:端口。
// 这类字符串模型**无法凭语义重建**，丢了就是永久丢失（摘要里也不会有）。
var mustKeepEntityRe = regexp.MustCompile(
	`(?:[A-Za-z]:[\\/][^\s"']+` + // Windows 绝对路径
		`|/[A-Za-z0-9_.\-/]{3,}` + // 类 Unix 路径
		`|[A-Za-z0-9_.\-]+\.(?:go|ts|tsx|js|jsx|py|java|json|md|html|css|sql|yml|yaml|toml|sh|db|exe|dll)\b` + // 带扩展名文件
		`|--?[A-Za-z][A-Za-z0-9-]{2,}` + // CLI flag：-v / --run
		`|\b[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\b` + // UUID
		`|\b\d{1,3}(?:\.\d{1,3}){3}:\d{1,5}\b|:\d{2,5}\b` + // host:port / 端口
		`|\b[A-Z][A-Z0-9]{3,}(?:_[A-Z0-9]+)*\b` + // 大写常量 / 错误码：ECONNREFUSED / ERR_MODULE_NOT_FOUND
		`|\bv?\d+\.\d+(?:\.\d+)?\b)`, // 版本号 v1.2.3 / 22.22.2
)

// mustKeepMaxTokens 一次验收最多跟踪多少个 token（按原文出现频次降序取前 N 个）。
// 上限是必要的：长任务原文可抽出数百个实体，全量比对既慢又会让「保留率」被噪声稀释。
const mustKeepMaxTokens = 40

// MustKeepTokens 从「待摘要原文」里确定性抽取「丢了会翻转语义」的 token。
//
// 两类：
//  1. 否定/情态/禁令词——丢一个字，句子反义；
//  2. 硬实体（路径 / 文件名 / 错误码 / 端口 / 版本号 / CLI flag）——模型无法重建。
//
// 返回按原文出现频次降序（频次高的先保护），最多 mustKeepMaxTokens 个。
func MustKeepTokens(src []model.ChatMessage) []string {
	counts := map[string]int{}
	for _, m := range src {
		if m.Role == model.RoleSystem {
			continue // 系统块（台账/进度/需求）由确定性路径保留，不参与摘要验收
		}
		low := strings.ToLower(m.Content)
		for _, w := range mustKeepModalWords {
			if c := strings.Count(low, w); c > 0 {
				counts[w] += c
			}
		}
		for _, e := range mustKeepEntityRe.FindAllString(m.Content, -1) {
			e = strings.TrimSpace(e)
			if e != "" {
				counts[strings.ToLower(e)]++
			}
		}
	}
	if len(counts) == 0 {
		return nil
	}
	keys := make([]string, 0, len(counts))
	for k := range counts {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if counts[keys[i]] != counts[keys[j]] {
			return counts[keys[i]] > counts[keys[j]]
		}
		return keys[i] < keys[j]
	})
	if len(keys) > mustKeepMaxTokens {
		keys = keys[:mustKeepMaxTokens]
	}
	return keys
}

// SummaryVerdict 摘要验收结论。
type SummaryVerdict struct {
	// Missing 摘要里缺失的 must-keep token（按原文频次降序，最多 20 条）。
	Missing []string
	// Total 参与验收的 token 总数。
	Total int
	// Rate 保留率 = 1 - len(Missing)/Total。
	Rate float64
	// Pass 是否达到 minKeepRate 下限。
	Pass bool
}

// VerifySummary 验收摘要：原文里的 must-keep token 是否被摘要留住。
//
// minKeepRate 为保留率下限（0–1）；<=0 表示不设下限（恒 Pass），调用方据此关闭验收。
// 比对大小写不敏感（中文不受影响；英文 CLI flag / 常量常大小写混用）。
func VerifySummary(src []model.ChatMessage, summary string, minKeepRate float64) SummaryVerdict {
	toks := MustKeepTokens(src)
	v := SummaryVerdict{Total: len(toks), Rate: 1, Pass: true}
	if len(toks) == 0 || minKeepRate <= 0 {
		return v
	}
	low := strings.ToLower(summary)
	var missing []string
	for _, t := range toks {
		if !strings.Contains(low, strings.ToLower(t)) {
			missing = append(missing, t)
		}
	}
	v.Missing = missing
	v.Rate = 1 - float64(len(missing))/float64(len(toks))
	v.Pass = v.Rate >= minKeepRate
	if len(missing) > 20 {
		v.Missing = missing[:20]
	}
	return v
}

// mustKeepSupplement 生成「重试时的补充指令」：把缺失 token 明列给摘要器，要求必须出现。
//
// 只重试一次是有意的：摘要是纯成本支出（一次额外 LLM 调用），
// 而兜底手段（确定性补块）更可靠也更便宜——重试是「给 LLM 一次机会」，不是「反复求它」。
func mustKeepSupplement(missing []string) string {
	var sb strings.Builder
	sb.WriteString("[必须保留] 你上一次的摘要遗漏了以下关键内容，重新生成时请**逐字保留**（不得改写、不得省略）：\n")
	for i, m := range missing {
		if i >= 20 {
			break
		}
		sb.WriteString("- " + m + "\n")
	}
	sb.WriteString("尤其是否定/情态词（不要/必须/只能/never/must 等）：漏掉它们会让整句意思反转。")
	return sb.String()
}

// constraintPatchPrefix 确定性补块前缀。
const constraintPatchPrefix = "[关键约束]"

// ConstraintPatchBlock 从原文里把缺失 token 所在的**原句**原样贴出，组成确定性补块。
//
// 为什么用「原句原样贴」而不是让模型重写：重写的语义不可控（这正是要防的事故本身）。
// 贴原句则 100% 保真——代价是几十到几百字符，相对丢约束的代价可以忽略。
func ConstraintPatchBlock(missing []string, src []model.ChatMessage) string {
	if len(missing) == 0 || len(src) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(constraintPatchPrefix + " 以下内容来自原始对话，是**必须遵守**的约束（自动校验摘要时发现缺失，故按原文补齐，不得改写）：\n")
	n := 0
	for _, tok := range missing {
		if n >= 10 {
			break
		}
		sent := findSentenceContaining(src, tok)
		if sent == "" {
			continue
		}
		n++
		sb.WriteString(fmt.Sprintf("%d. %s\n", n, sent))
	}
	if n == 0 {
		return ""
	}
	return sb.String()
}

// findSentenceContaining 在原文里找到包含 token 的那句话（按句末标点/换行切分），最长 200 字符。
func findSentenceContaining(src []model.ChatMessage, tok string) string {
	low := strings.ToLower(tok)
	for _, m := range src {
		if m.Role == model.RoleSystem {
			continue
		}
		for _, seg := range splitSentences(m.Content) {
			if strings.Contains(strings.ToLower(seg), low) {
				return trimRunes(strings.TrimSpace(seg), 200)
			}
		}
	}
	return ""
}

// trimRunes 按 rune 截断（复用 anchors.splitSentences 做切句，不在此重复实现）。
func trimRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}
