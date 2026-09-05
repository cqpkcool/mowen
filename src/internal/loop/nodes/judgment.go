package nodes

import (
	"encoding/json"
	"strings"
)

// Judgment judge / validate 节点产出：是否通过、分数、问题列表。
type Judgment struct {
	Pass   bool     `json:"pass"`
	Score  int      `json:"score"`
	Issues []string `json:"issues"`
}

// judgePrompt 构造让模型做质量判定的 prompt；要求严格只输出一行 JSON。
func judgePrompt(lastOutput string) string {
	var sb strings.Builder
	sb.WriteString("请对下面的「回答」做质量判定。严格只输出一行 JSON，不要解释：\n")
	sb.WriteString(`{"pass":true/false, "score":0-100, "issues":["还差在哪"]}` + "\n\n")
	sb.WriteString("回答：\n" + lastOutput)
	return sb.String()
}

// parseJudgment 解析模型输出的判定 JSON；解析失败返回 {pass:false, score:0}。
func parseJudgment(text string) *Judgment {
	j := &Judgment{Pass: false, Score: 0, Issues: nil}
	s := strings.TrimSpace(text)
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start >= 0 && end > start {
		s = s[start : end+1]
	}
	var raw struct {
		Pass   bool     `json:"pass"`
		Score  int      `json:"score"`
		Issues []string `json:"issues"`
	}
	if err := json.Unmarshal([]byte(s), &raw); err != nil {
		return j
	}
	j.Pass = raw.Pass
	j.Score = raw.Score
	j.Issues = raw.Issues
	return j
}
