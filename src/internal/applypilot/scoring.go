package applypilot

import (
	"sort"
	"strings"
)

// MatchScore 简历匹配评分结果（对齐 AutoApply 的 ScoreBreakdown，强调可解释性）。
//
// 合成口径对齐 AutoApply src/matching/scorer.py：
//   final = (0.45·skill_overlap + 0.35·keyword_similarity + 0.20·rule_bonus) · quality_multiplier
// 取值区间 [0,1]，乘以 100 即百分制展示分。
type MatchScore struct {
	Final           float64 `json:"final"`             // 最终分 [0,1]
	SkillOverlap    float64 `json:"skill_overlap"`     // 技能重合度 [0,1]
	KeywordSim      float64 `json:"keyword_similarity"` // 关键词相似度 [0,1]（Jaccard）
	RuleBonus       float64 `json:"rule_bonus"`        // 规则奖励 [0,1]
	QualityMult     float64 `json:"quality_multiplier"` // 质量乘子 [0.5,1]
	MissingSkills   []string `json:"missing_skills"`   // JD 要、候选人没有的硬性技能
	MatchedKeywords int     `json:"matched_keywords"`  // 命中的关键词数
	Reasons         []string `json:"reasons"`          // 可解释理由
}

// 合成权重（与 AutoApply 同口径）。
const (
	wSkill   = 0.45
	wKeyword = 0.35
	wRule    = 0.20
)

// ScoreJob 计算候选人对某条职位的匹配分（纯函数，便于单测与复用）。
func ScoreJob(c *Candidate, j *JobPosting) MatchScore {
	var s MatchScore

	// 1) 技能重合度：候选人技能在 JD 硬性技能中的命中比例（缺失项回填 missing_skills）。
	reqSet := lowerSet(j.RequiredSkills)
	var matched int
	for _, sk := range c.Skills {
		if reqSet[strings.ToLower(strings.TrimSpace(sk))] {
			matched++
		}
	}
	for _, r := range j.RequiredSkills {
		rl := strings.ToLower(strings.TrimSpace(r))
		if !containsLower(c.Skills, rl) {
			s.MissingSkills = append(s.MissingSkills, r)
		}
	}
	skill := 0.0
	if len(c.Skills) > 0 {
		skill = float64(matched) / float64(len(c.Skills))
	}
	s.SkillOverlap = skill

	// 2) 关键词相似度：简历全文 vs JD 全文的 Jaccard。
	sim, hits := jaccard(c.ResumeText, j.Description)
	s.KeywordSim = sim
	s.MatchedKeywords = hits

	// 3) 规则奖励：地点 / 远程 / 标题相关 / 薪资区间，各 0.25 累加。
	var rule float64
	if locMatch(c, j) {
		rule += 0.25
		s.Reasons = append(s.Reasons, "地点/远程匹配")
	}
	if titleMatch(c, j) {
		rule += 0.25
		s.Reasons = append(s.Reasons, "目标职位与 JD 标题相关")
	}
	if salaryOK(c, j) {
		rule += 0.25
		s.Reasons = append(s.Reasons, "薪资满足最低期望")
	} else if j.SalaryUnreadable {
		// 分数掉了要说出为什么掉：这一条不是「薪资太低」，是我们没把薪资读出来。
		s.Reasons = append(s.Reasons, "薪资写了但读不出来，期望下限无法核对（不计加分）")
	}
	if len(j.RequiredSkills) > 0 && len(s.MissingSkills) == 0 {
		rule += 0.25
		s.Reasons = append(s.Reasons, "硬性技能全覆盖")
	}
	s.RuleBonus = rule

	// 4) 质量乘子：投递入口缺失 / JD 过短 → 降权；其余 1.0。对齐 AutoApply 的 _compute_quality_multiplier。
	mult := 1.0
	if j.ApplyURL == "" {
		mult -= 0.3
		s.Reasons = append(s.Reasons, "缺少投递入口，质量降权")
	}
	if len([]rune(j.Description)) < 50 {
		mult -= 0.2
		s.Reasons = append(s.Reasons, "JD 过短，质量降权")
	}
	if mult < 0.5 {
		mult = 0.5
	}
	s.QualityMult = mult

	s.Final = (wSkill*skill + wKeyword*sim + wRule*rule) * mult
	if s.Final < 0 {
		s.Final = 0
	}
	if s.Final > 1 {
		s.Final = 1
	}
	// 分数低也补一句理由，便于审核页解释。
	if len(s.Reasons) == 0 {
		s.Reasons = append(s.Reasons, "未命中任何正向规则")
	}
	return s
}

// Percent 百分制展示分。
func (s MatchScore) Percent() int { return int(s.Final * 100) }

// locMatch 地点匹配：任一可接受地点命中 JD 地点，或远程互相满足。
func locMatch(c *Candidate, j *JobPosting) bool {
	if j.Remote && (c.Preferences.RemoteOK || containsAny(c.Preferences.Locations, "远程", "remote")) {
		return true
	}
	for _, loc := range c.Preferences.Locations {
		if loc == "" {
			continue
		}
		if strings.Contains(strings.ToLower(j.Location), strings.ToLower(loc)) {
			return true
		}
	}
	return false
}

// titleMatch 标题相关：目标职位词出现在 JD 标题里（或 JD 标题词出现在候选人头衔里）。
func titleMatch(c *Candidate, j *JobPosting) bool {
	jt := strings.ToLower(j.Title)
	ct := strings.ToLower(c.Title)
	for _, tr := range c.Preferences.TargetRoles {
		if tr == "" {
			continue
		}
		if strings.Contains(jt, strings.ToLower(tr)) {
			return true
		}
	}
	if ct != "" && (strings.Contains(jt, ct) || strings.Contains(ct, jt)) {
		return true
	}
	return false
}

// salaryOK 薪资：JD 有明确下限时不低于候选人期望；否则视为满足。
func salaryOK(c *Candidate, j *JobPosting) bool {
	if c.Preferences.MinSalary <= 0 {
		return true
	}
	// 「写了但读不出来」不等于「没披露」：没披露不扣分是真实 JD 的常态，而这一条我们连能不能
	// 达到期望都不知道，把 0.25 的「薪资满足最低期望」发出去就是替用户签了他没签的字。
	if j.SalaryUnreadable {
		return false
	}
	if j.SalaryMax <= 0 && j.SalaryMin <= 0 {
		return true // 未披露薪资不扣分（真实 JD 多如此）
	}
	lo := j.SalaryMin
	if lo <= 0 {
		lo = j.SalaryMax
	}
	return lo >= c.Preferences.MinSalary
}

// ───────────────────────── 文本相似度工具 ─────────────────────────

// jaccard 计算两文本的 Jaccard 相似度与命中 token 数（小写、去停用短词）。
func jaccard(a, b string) (float64, int) {
	sa := tokenize(a)
	sb := tokenize(b)
	if len(sa) == 0 || len(sb) == 0 {
		return 0, 0
	}
	setA := map[string]bool{}
	for t := range sa {
		setA[t] = true
	}
	var inter int
	uni := len(sa)
	for t := range sb {
		if setA[t] {
			inter++
		} else {
			uni++
		}
	}
	if uni == 0 {
		return 0, 0
	}
	return float64(inter) / float64(uni), inter
}

// tokenize 小写分词：拉丁词按空白切分（长度 >= 3 才计），中文等 CJK 文本按二元语法
// （bigram）切分，使中文 JD 与中文简历的相似度可计算（纯空白切分会把整段中文当一个 token）。
func tokenize(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(strings.ToLower(s)) {
		w = strings.Trim(w, ".,;:!?()[]{}<>/\"'")
		r := []rune(w)
		if len(r) == 0 {
			continue
		}
		if isCJK(r[0]) {
			// CJK：逐二元组；单字也保留（长度 1）。
			if len(r) == 1 {
				out[string(r[0])] = true
				continue
			}
			for i := 0; i+1 < len(r); i++ {
				out[string(r[i])+string(r[i+1])] = true
			}
		} else if len(r) >= 3 {
			out[w] = true
		}
	}
	return out
}

// isCJK 判断首字符是否为中日韩统一表意文字（粗略区间覆盖常用汉字）。
func isCJK(r rune) bool {
	return r >= 0x4E00 && r <= 0x9FFF
}

// lowerSet 把字符串切片转成小写 set。
func lowerSet(in []string) map[string]bool {
	m := map[string]bool{}
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v != "" {
			m[strings.ToLower(v)] = true
		}
	}
	return m
}

// containsLower 大小写无关地判断切片是否包含 s。
func containsLower(in []string, s string) bool {
	for _, v := range in {
		if strings.ToLower(strings.TrimSpace(v)) == s {
			return true
		}
	}
	return false
}

// containsAny 是否包含任一给定子串（大小写无关）。
func containsAny(haystack []string, needles ...string) bool {
	for _, h := range haystack {
		for _, n := range needles {
			if strings.Contains(strings.ToLower(h), strings.ToLower(n)) {
				return true
			}
		}
	}
	return false
}

// SortScores 按 final 降序排序（用于 Top-N 投递）。
func SortScores(apps []Application) {
	sort.SliceStable(apps, func(i, k int) bool {
		return apps[i].Score.Final > apps[k].Score.Final
	})
}
