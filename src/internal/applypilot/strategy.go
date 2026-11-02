package applypilot

import "strings"

// DecisionAction 投递决策动作（对齐三项目共识「绝不代投」）。
type DecisionAction string

const (
	ActAuto   DecisionAction = "auto"   // 直接进入投递（仅当策略显式开启 autoSubmit 且通过全部闸门）
	ActReview DecisionAction = "review" // 通过评分但需人工确认（默认；对齐 AutoApply 的 always_review=true）
	ActHuman  DecisionAction = "human"  // 需人工介入（反爬/登录/筛查题，对齐 ApplyPilot 的 needs_human）
	ActSkip   DecisionAction = "skip"   // 跳过（低于阈值 / 命中排除词 / JD 失效）
)

// Decision 一次匹配后的投递决策。
type Decision struct {
	Action DecisionAction `json:"action"`
	Reason string         `json:"reason"`
}

// Strategy 人工审核 / 自动投递策略（对齐 AutoApply review/pre_submit_gate + career-ops dealbreaker gate）。
//
// 闸门顺序（与 career-ops auto-pipeline.md 同逻辑）：
//   0) 失效 / 排除词 → 跳过
//   1) 评分 < 阈值 → 跳过
//   2) 评分 >= 阈值 且 全闸门通过：
//        · autoSubmit=true 且渠道安全 → 自动投递
//        · 否则 → 进人工审核（ActReview，等待显式确认）
type Strategy struct {
	AutoSubmit      bool     `json:"auto_submit"`       // 是否允许绕过人工直接投递（默认 false = 绝不代投）
	Threshold       float64  `json:"threshold"`         // 评分阈值（0~1）
	DealbreakerWords []string `json:"dealbreaker_words"` // 命中即跳过（签证/驻场/出差等）
}

// DefaultStrategy 保守默认：不代投、阈值 0.8、无排除词。
func DefaultStrategy() Strategy {
	return Strategy{AutoSubmit: false, Threshold: 0.8}
}

// Decide 计算决策（纯函数）。
func (s Strategy) Decide(score MatchScore, job JobPosting, c *Candidate) Decision {
	if job.Expired {
		return Decision{ActSkip, "JD 已失效"}
	}
	for _, w := range s.DealbreakerWords {
		if w != "" && (containsStr(job.Description, w) || containsStr(job.Title, w)) {
			return Decision{ActSkip, "命中排除词：" + w}
		}
	}
	for _, w := range c.Preferences.ExcludeWords {
		if w != "" && (containsStr(job.Description, w) || containsStr(job.Title, w)) {
			return Decision{ActSkip, "命中候选人排除词：" + w}
		}
	}
	if job.ApplyURL == "" {
		return Decision{ActSkip, "缺少投递入口，暂不投递"}
	}
	// 薪资下限：候选人显式设置且 JD 公布了上限时，低于下限直接跳过（薪资未知=0 不触发，避免过度过滤）。
	if c != nil && c.Preferences.MinSalary > 0 && job.SalaryMax > 0 && job.SalaryMax < c.Preferences.MinSalary {
		return Decision{ActSkip, "薪资低于期望（" + itoa(c.Preferences.MinSalary) + "）"}
	}
	if score.Final < s.Threshold {
		return Decision{ActSkip, "评分低于阈值（" + pct(score.Final) + " < " + pct(s.Threshold) + "）"}
	}
	// 薪资下限没法核对时绝不自动投：这条职位披露了薪资、我们没读出来，那条 0.25 的加分与
	// 上面那道「低于期望就跳过」都建立在没验证过的数上。投出去的记录是收不回来的，
	// 所以把它留在人工那一栏，理由写清楚是我们读不出来，不是它不达标。
	if c != nil && c.Preferences.MinSalary > 0 && job.SalaryUnreadable {
		return Decision{ActReview, "薪资写了但读不出来，期望下限（" + itoa(c.Preferences.MinSalary) + "）无法核对，待人工确认"}
	}
	if s.AutoSubmit {
		return Decision{ActAuto, "评分达标且已开启自动投递"}
	}
	return Decision{ActReview, "评分达标（" + pct(score.Final) + "），待人工确认"}
}

// containsStr 大小写无关子串。
func containsStr(haystack, needle string) bool {
	return strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
}

func pct(v float64) string {
	return itoa(int(v*100)) + "%"
}
