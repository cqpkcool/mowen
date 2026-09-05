package nodes

import (
	"encoding/json"
	"strings"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// Judgment judge / validate 节点产出：是否通过、分数、问题列表。
type Judgment struct {
	Pass   bool     `json:"pass"`
	Score  int      `json:"score"`
	Issues []string `json:"issues"`
}

// applyPassScore 应用节点通过阈值：passScore>0 且判定分数低于阈值时，强制判为不通过。
//
// passScore 长期是「UI 能配、能存、但引擎零引用」的死字段；这里补上消费点，
// 使「模型虽判 pass 但分数不达标 → 按不通过处理」真正驱动 branch 的 fail 回环重生成。
// passScore<=0 表示不启用阈值、完全沿用模型判定——默认模板 seeds 出的判定节点即为 0，
// 因此本改动对既有一切行为零影响，只有用户显式配置阈值后才生效。
func applyPassScore(n *loopdao.LoopNode, j *Judgment) {
	if n == nil || j == nil || n.PassScore <= 0 {
		return
	}
	if j.Score < n.PassScore {
		j.Pass = false
	}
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
