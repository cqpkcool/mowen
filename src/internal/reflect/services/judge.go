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

var (
	reFail   = regexp.MustCompile(`不通过|未通过|未达标|不合格|need.?fix|fail`)
	rePass   = regexp.MustCompile(`通过|达标|合格|pass`)
	reBullet = regexp.MustCompile(`^\s*([-\*•‣]|\d+[.、)）])\s*(.*)$`)
	reScore  = regexp.MustCompile(`(\d{1,3})\s*分|分数[:：]?\s*(\d{1,3})|(\d{1,3})\s*/\s*100`)
)

// ParseJudgment 从模型自由文本里抽取「结论 + 问题 + 分数」三段式（R-25/R-27）。
//
// 解析是否成功以「能否识别明确结论」为准：既无「通过」也无「不通过」字样视为答非所问，
// OK=false → 触发 R-27 重试；重试仍失败按 E2 处置（不当通过也不当不通过）。
func ParseJudgment(text string, issueLimit int) Judgment {
	j := Judgment{}
	t := strings.TrimSpace(text)
	if t == "" {
		return j
	}
	hasFail := reFail.MatchString(t)
	hasPass := rePass.MatchString(t)
	if hasFail && !hasPass {
		f := false
		j.StatedPass = &f
	} else if hasPass && !hasFail {
		p := true
		j.StatedPass = &p
	} else if hasPass && hasFail {
		// 同时出现两种字样：以「不通过」出现位置更靠后（最终结论）或优先 fail。
		f := false
		j.StatedPass = &f
	}
	// 问题条目：抽取子弹头行。
	lines := strings.Split(t, "\n")
	for _, ln := range lines {
		m := reBullet.FindStringSubmatch(ln)
		if m == nil {
			continue
		}
		content := strings.TrimSpace(m[2])
		// 跳过纯标题行（如「问题：」「具体问题」），但保留带序号/描述的真实问题项（如「问题A：…」）。
		if content == "" || content == "问题" || content == "具体问题" ||
			strings.HasPrefix(content, "问题：") || strings.HasPrefix(content, "具体：") {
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
