package services

import (
	"regexp"
	"strconv"
	"strings"
)

// Judgment 一次反思判定的解析结果。
type Judgment struct {
	// StatedPass 模型明确给出的结论：true=通过 / false=不通过 / nil=无法解析结论。
	StatedPass *bool
	// Score 参考分数（0-100），解析失败为 0。
	Score int
	// Issues 具体问题条目（最多 issueLimit 条）。
	Issues []string
	// OK 是否可解析（含明确结论）。无法解析结论（R-27）→ false。
	OK bool
}

// 判定用语（R-25）：v6 结论为「够好 / 不够好」，同时兼容旧的「通过 / 不通过」。
//
// 注意：RE2 不支持前瞻断言，且「不够好」包含「够好」、「不通过」包含「通过」，
// 因此不能用正则直接匹配「够好」——必须先匹配否定式，否则「不够好」会被误读成「够好」。
// 这里改用「否定词优先」的子串判定，顺序即优先级，不得调整。
var (
	failWords = []string{"不够好", "不通过", "未通过", "未达标", "不合格", "need fix", "needs fix", "fail"}
	passWords = []string{"够好", "通过", "达标", "合格", "pass"}

	reBullet = regexp.MustCompile(`^\s*([-\*•‣]|\d+[.、)）])\s*(.*)$`)
	reScore  = regexp.MustCompile(`(\d{1,3})\s*分|分数[:：]?\s*(\d{1,3})|(\d{1,3})\s*/\s*100`)
)

// conclusionFromLine 从一行文本里抽取结论。返回 nil 表示该行没有明确结论。
// 先扫否定词再扫肯定词（见 failWords 注释）：有否定即判不够好。
func conclusionFromLine(line string) *bool {
	low := strings.ToLower(line)
	for _, w := range failWords {
		if strings.Contains(low, w) {
			f := false
			return &f
		}
	}
	for _, w := range passWords {
		if strings.Contains(low, w) {
			p := true
			return &p
		}
	}
	return nil
}

// firstNonEmptyLine 取第一段非空行（judgePrompt 规定结论写在第一行）。
func firstNonEmptyLine(text string) string {
	for _, ln := range strings.Split(text, "\n") {
		if s := strings.TrimSpace(ln); s != "" {
			return s
		}
	}
	return ""
}

// isConclusionOrScoreLine 判断一行是否为结论行或分数行（不是待改进条目）。
//
// 判定输出里「够好 / 不够好」等结论字样只应出现在结论行；出现在别处时按结构行剔除，
// 否则「3. 分数：95」这类编号行会被当成待改进点。
func isConclusionOrScoreLine(line string) bool {
	low := strings.ToLower(line)
	for _, w := range failWords {
		if strings.Contains(low, w) {
			return true
		}
	}
	for _, w := range passWords {
		if strings.Contains(low, w) {
			return true
		}
	}
	return reScore.MatchString(line)
}

// issueHeaders 待改进区里「只有标题没有内容」的结构行，不作为改进条目计入。
var issueHeaders = []string{"待改进点", "改进点", "改进意见", "待改进", "问题", "具体问题", "问题清单",
	"结论", "判定", "分数", "参考分数", "总分", "得分"}

// noIssueWords 「没有待改进点」的空值表述，同样不是条目。
var noIssueWords = []string{"无", "无。", "没有", "暂无", "无需改进", "无改进点", "无待改进点", "none", "n/a", "-"}

// isIssueLine 判断一行内容是否为一条真实的待改进条目。
func isIssueLine(content string) bool {
	if content == "" {
		return false
	}
	trimmed := strings.TrimSpace(content)
	// 去掉行尾的冒号与空白后为空 → 纯标题行（如「待改进点：」）。
	if strings.TrimRight(trimmed, "：: ") == "" {
		return false
	}
	// 剥掉「待改进点：」这类标题前缀，以剩下的「值」为准：
	// 「待改进点：无」→「无」→ 空值表述，不是条目；「待改进点：逻辑漏洞」→「逻辑漏洞」→ 是条目。
	v := strings.ToLower(strings.TrimSpace(stripIssueHeader(trimmed)))
	if v == "" {
		return false
	}
	for _, w := range noIssueWords {
		if v == w {
			return false
		}
	}
	// 剥掉前缀后仍只剩标题本身（没有值）→ 不是条目。
	for _, h := range issueHeaders {
		if v == h {
			return false
		}
	}
	return true
}

// stripIssueHeader 去掉开头的「待改进点：」「问题：」等标题前缀，返回剩余的值部分。
func stripIssueHeader(s string) string {
	for _, h := range issueHeaders {
		for _, sep := range []string{"：", ":"} {
			if strings.HasPrefix(s, h+sep) {
				return s[len(h)+len(sep):]
			}
		}
	}
	return s
}

// ParseJudgment 从模型自由文本里抽取「结论 + 问题 + 分数」三段式（R-25/R-27）。
//
// 结论用语按 v6 为「够好 / 不够好」，同时兼容旧的「通过 / 不通过」（见 conclusionFromLine）。
// 解析是否成功以「能否识别明确结论」为准：既无肯定字样也无否定字样视为答非所问，
// OK=false → 触发 R-27 重试；重试仍失败按 E2 处置（不当通过也不当不通过）。
func ParseJudgment(text string, issueLimit int) Judgment {
	j := Judgment{}
	t := strings.TrimSpace(text)
	if t == "" {
		return j
	}
	// 结论：优先取第一行（judgePrompt 规定结论写在第一行），避免正文待改进点里出现的
	// 「不够好」等字样污染结论；第一行没有明确结论时，退回全文扫描（否定词优先）。
	if c := conclusionFromLine(firstNonEmptyLine(t)); c != nil {
		j.StatedPass = c
	} else {
		j.StatedPass = conclusionFromLine(t)
	}
	// 问题条目：只收真实的待改进条目。
	//
	// 两处必须剔除，否则 R-25 的裁决会整体失真（它以「有没有具体待改进点」为准）：
	//   1. 结论行（第一行）——judgePrompt 要求编号三段式输出，「1. 结论：够好」会被子弹头
	//      正则命中；误收会让「够好」也被裁成不够好，每个节点都必然走到用尽（X-2 被架空）。
	//   2. 只有标题没有内容的行（「2. 待改进点：」「3. 分数：95」）——它们是结构而非条目。
	conclusionLine := firstNonEmptyLine(t)
	for _, ln := range strings.Split(t, "\n") {
		if trimmed := strings.TrimSpace(ln); trimmed == "" || trimmed == conclusionLine {
			continue
		}
		if isConclusionOrScoreLine(ln) {
			continue
		}
		m := reBullet.FindStringSubmatch(ln)
		if m == nil {
			continue
		}
		content := strings.TrimSpace(m[2])
		if !isIssueLine(content) {
			continue
		}
		j.Issues = append(j.Issues, content)
		if issueLimit > 0 && len(j.Issues) >= issueLimit {
			break
		}
	}
	// 分数
	if sm := reScore.FindStringSubmatch(t); sm != nil {
		for _, g := range sm[1:] {
			if g == "" {
				continue
			}
			if n, err := strconv.Atoi(g); err == nil {
				if n < 0 {
					n = 0
				}
				if n > 100 {
					n = 100
				}
				j.Score = n
				break
			}
		}
	}
	j.OK = j.StatedPass != nil
	return j
}

// Resolve 按 R-25 冲突裁决表给出最终判定。
//
// 裁决核心：以「有没有具体问题」为准（有具体问题即不通过），分数不作门控。
// 要求先经 ParseJudgment 且 OK=true；若 OK=false 不应调用（调用方按 R-27 处置）。
func (j Judgment) Resolve() bool {
	if !j.OK {
		return false
	}
	// pass + 无问题 → 通过；pass + 有问题 → 不通过；fail + 有问题 → 不通过；fail + 无问题 → 通过。
	return len(j.Issues) == 0
}
