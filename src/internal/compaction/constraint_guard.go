package compaction

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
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
	"除非", "避免", "仅限", "不应", "免于",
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

// mustKeepTokens 从「待摘要原文」里确定性抽取「丢了会翻转语义」的 token。
//
// 两类：
//  1. 否定/情态/禁令词——丢一个字，句子反义；
//  2. 硬实体（路径 / 文件名 / 错误码 / 端口 / 版本号 / CLI flag）——模型无法重建。
//
// 返回按原文出现频次降序（频次高的先保护），最多 mustKeepMaxTokens 个。
func mustKeepTokens(src []model.ChatMessage) []string {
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

// summaryVerdict 摘要验收结论。
type summaryVerdict struct {
	// Missing 摘要里缺失的 must-keep token（按原文频次降序，最多 20 条）。
	Missing []string
	// Total 参与验收的 token 总数。
	Total int
	// Rate 保留率 = 1 - len(Missing)/Total。
	Rate float64
	// Pass 是否达到 minKeepRate 下限。
	Pass bool
}

// verifySummary 验收摘要：原文里的 must-keep token 是否被摘要留住。
//
// minKeepRate 为保留率下限（0–1）；<=0 表示不设下限（恒 Pass），调用方据此关闭验收。
// 比对大小写不敏感（中文不受影响；英文 CLI flag / 常量常大小写混用）。
func verifySummary(src []model.ChatMessage, summary string, minKeepRate float64) summaryVerdict {
	toks := mustKeepTokens(src)
	v := summaryVerdict{Total: len(toks), Rate: 1, Pass: true}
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
const constraintPatchPrefix = buildmessage.BlockConstraints

// constraintPatchMaxLines 补块最多贴几条原句。
const constraintPatchMaxLines = 10

// constraintPatchMaxSentenceChars 单条原句长度上限（补块自身必须有界，否则它在替模型省 token 之前先花钱）。
const constraintPatchMaxSentenceChars = 200

// constraintPatchTotalMaxLines 补块**跨压缩携带后**的总行数上界（评审 D-30）。
// 单轮新补仍受 constraintPatchMaxLines 限制；携带是为了让约束活过下一次压缩，
// 但块本身也进上下文，所以它必须像台账一样有界 —— 无界的 verbatim 累加正是 D-31 那条。
const constraintPatchTotalMaxLines = 20

// constraintPatchHeader 补块的说明行：渲染与下一次解析共用这一个出处。
const constraintPatchHeader = constraintPatchPrefix +
	" 以下内容来自原始对话，是**必须遵守**的约束（自动校验摘要时发现缺失，故按原文补齐，不得改写）：\n"

// constraintPatchLines 从原文里取回缺失 token 所在的**原句**，最多 constraintPatchMaxLines 条。
//
// 为什么用「原句原样贴」而不是让模型重写：重写的语义不可控（这正是要防的事故本身）。
// 贴原句则 100% 保真——代价是几十到几百字符，相对丢约束的代价可以忽略。
func constraintPatchLines(missing []string, src []model.ChatMessage) []string {
	if len(missing) == 0 || len(src) == 0 {
		return nil
	}
	// 一次扫描取回全部 token 的首句（评审 D-25）：旧实现对每个 missing token（最多 20 个）
	// 都把整份历史重新切一遍句，800 条历史 × 20 个 token = 16,000 次切句 + 上万次临时分配，
	// 全落在「已经决定花钱重摘要」这条慢路径上。
	sent := firstSentencesForTokens(missing, src)
	out := make([]string, 0, constraintPatchMaxLines)
	for _, tok := range missing {
		if len(out) >= constraintPatchMaxLines {
			break
		}
		if s := sent[strings.ToLower(tok)]; s != "" {
			out = append(out, s)
		}
	}
	return out
}

// renderConstraintPatch 把若干原句渲染成一条补块消息（无内容时返回 nil）。
func renderConstraintPatch(lines []string) []model.ChatMessage {
	if len(lines) == 0 {
		return nil
	}
	var sb strings.Builder
	sb.WriteString(constraintPatchHeader)
	for i, s := range lines {
		sb.WriteString(fmt.Sprintf("%d. %s\n", i+1, s))
	}
	return []model.ChatMessage{model.SystemMessage(strings.TrimRight(sb.String(), "\n"))}
}

// parseConstraintPatch 从一条既有补块消息里取回各条原句（剥掉说明行与「N. 」编号）。
func parseConstraintPatch(content string) []string {
	if !strings.HasPrefix(content, constraintPatchPrefix) {
		return nil
	}
	var out []string
	for _, ln := range strings.Split(content, "\n") {
		ln = strings.TrimSpace(ln)
		if ln == "" || strings.HasPrefix(ln, constraintPatchPrefix) {
			continue
		}
		if i := strings.Index(ln, ". "); i > 0 && i <= 3 {
			ln = strings.TrimSpace(ln[i+2:])
		}
		if ln != "" {
			out = append(out, ln)
		}
	}
	return out
}

// mergeConstraintPatchLines 按「本轮新补在前、既有携带在后」合并，去重并封顶。
//
// 去重按**整句**：同一句被两轮各补一次是常态（它每轮都可能没进摘要），
// 而重复的句子在常驻块里每轮都占额度（与 D-17 同一个理由）。
func mergeConstraintPatchLines(newer, older []string) []string {
	if len(newer) == 0 && len(older) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(newer)+len(older))
	out := make([]string, 0, len(newer)+len(older))
	for _, group := range [][]string{newer, older} {
		for _, s := range group {
			if seen[s] || len(out) >= constraintPatchTotalMaxLines {
				continue
			}
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// splitSentences 切句注入点（默认走全项目唯一那份实现）。
//
// 提成变量只为一件事：让「整份历史只扫一遍」这个性能不变量**可断言**——围栏把它换成带计数器的
// 版本，检查扫过的消息条数 ≤ 历史条数（评审 D-25）。生产代码从不改写它。
var splitSentences = buildmessage.SplitSentences

// firstSentencesForTokens 一次扫描 src，为每个 token 记下**第一条**含它的句子（按 rune 截断）。
//
// 与「逐 token 重扫全文」的参考实现逐条等价：同一 token 取它在消息顺序里首次出现的那一句，
// 找不到则不出现在结果里。全部找齐即提前收。key 为小写 token（与 mustKeepTokens 的口径一致）。
func firstSentencesForTokens(tokens []string, src []model.ChatMessage) map[string]string {
	out := make(map[string]string, len(tokens))
	if len(tokens) == 0 || len(src) == 0 {
		return out
	}
	want := make(map[string]bool, len(tokens))
	for _, t := range tokens {
		want[strings.ToLower(t)] = true
	}
	found := 0
	for _, m := range src {
		if m.Role == model.RoleSystem {
			continue // 系统块（台账/进度/需求）由确定性路径保留，不参与补块
		}
		for _, seg := range splitSentences(m.Content) {
			low := strings.ToLower(seg)
			for t := range want {
				if _, hit := out[t]; hit {
					continue
				}
				if strings.Contains(low, t) {
					// singleLine 是**行协议**的要求，不是排版偏好：块里一条原句若含换行，
					// 下一次 parseConstraintPatch 会把它的第二行当成一条独立约束读回来（还带着
					// 「N. 」编号缺失），约束集会随压缩自己长出来 —— 与 D-28 同一类污染。
					out[t] = truncateRunes(singleLine(seg), constraintPatchMaxSentenceChars)
					found++
				}
			}
		}
		if found >= len(want) {
			break // 全部 token 都已取到首句
		}
	}
	return out
}
