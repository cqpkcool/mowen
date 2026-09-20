package nodes

import (
	"encoding/json"
	"strings"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// Judgment judge / validate / e2e 节点产出：是否通过、分数、问题列表，以及「不适用（跳过）」态。
//
// 【为什么需要 Skipped（2026-09-14，R-16 前半）】
// 旧实现只有 pass / fail 两态，于是「本次评估根本不适用」只能被迫用 pass=false 表达。
// 而 e2e-test 画布的结果分流规则是「fail → 回到 model 修复」，于是一个「不适用」的判定
// （最典型：用户的项目不是前端 / JS 项目，没有可被浏览器自动化验证的页面）
// 被当成「存在待修复缺陷」→ 画布 model → e2e → fail → model → … 反复重跑，
// 直到撞上全局调用上限（默认 5000 次模型调用）才停。
// 三态化后：不适用 = skipped，语义上等同「本项无测试对象」，直接走通过路径结束。
type Judgment struct {
	Pass   bool     `json:"pass"`
	Score  int      `json:"score"`
	Issues []string `json:"issues"`
	// Skipped 本次评估不适用（例如非前端项目做浏览器 E2E）。skip 不是 fail，见 normalizeJudgment。
	Skipped bool `json:"skipped,omitempty"`
	// SkipReason 不适用的原因（一句话，用于日志与运行详情展示）。
	SkipReason string `json:"skipReason,omitempty"`
	// Intent 意图分流节点的分类结果标签（judge/e2e 等节点留空）。
	// 供引擎按 branch_cond_json 的 intent 规则选边；复用判定通道避免为路由再开一条共享状态。
	Intent string `json:"intent,omitempty"`
}

// judgeSource 归因来源标签：优先用节点任务描述，回落阶段名。
// 写进反思记忆时带上「是谁挑的错」，模型才知道该针对哪一路反馈改。
func judgeSource(n *loopdao.LoopNode, phase string) string {
	if n != nil && strings.TrimSpace(n.TaskDesc) != "" {
		return phase + "「" + strings.TrimSpace(n.TaskDesc) + "」"
	}
	return phase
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

// normalizeJudgment 归一化判定三态：skipped（不适用）不是失败。
//
// 把 Pass 强制置为 true 有两个作用：
//  1. 画布只配了 pass / fail 两条规则时，skipped 走「通过 → 结束」，不会掉进 fail 修复回环；
//  2. 用户想区分处理时，可以在分支规则里显式配 verdict=skip 单独路由。
//
// ⚠️ 调用顺序红线：必须在 applyPassScore **之后**调用。
// passScore>0 时，skipped 的 score 常为 0 → 会先被阈值压成 Pass=false；本函数负责再纠正回来。
func normalizeJudgment(j *Judgment) {
	if j == nil || !j.Skipped {
		return
	}
	j.Pass = true
	if j.Score < 0 {
		j.Score = 0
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
//
// 容错两处模型常见写法：`skip`（简写）等价 `skipped`；`reason` / `skip_reason` 等价 `skipReason`。
func parseJudgment(text string) *Judgment {
	j := &Judgment{Pass: false, Score: 0, Issues: nil}
	s := strings.TrimSpace(text)
	start := strings.Index(s, "{")
	end := strings.LastIndex(s, "}")
	if start >= 0 && end > start {
		s = s[start : end+1]
	}
	var raw struct {
		Pass       bool     `json:"pass"`
		Score      int      `json:"score"`
		Issues     []string `json:"issues"`
		Skipped    bool     `json:"skipped"`
		Skip       bool     `json:"skip"`
		SkipReason string   `json:"skipReason"`
		SkipSnake  string   `json:"skip_reason"`
		Reason     string   `json:"reason"`
	}
	if err := json.Unmarshal([]byte(s), &raw); err != nil {
		return j
	}
	j.Pass = raw.Pass
	j.Score = raw.Score
	j.Issues = raw.Issues
	j.Skipped = raw.Skipped || raw.Skip
	for _, r := range []string{raw.SkipReason, raw.SkipSnake, raw.Reason} {
		if strings.TrimSpace(r) != "" {
			j.SkipReason = strings.TrimSpace(r)
			break
		}
	}
	return j
}
