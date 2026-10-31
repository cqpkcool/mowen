package applypilot

import "testing"

func sampleCandidate() *Candidate {
	return &Candidate{
		ID:         "c1",
		Name:       "张三",
		Title:      "后端工程师",
		Skills:     []string{"Go", "PostgreSQL", "Redis", "Kafka"},
		ResumeText: "熟悉 Go 与 PostgreSQL，使用 Redis 做缓存，Kafka 做消息队列；有分布式系统经验。",
		Preferences: Prefs{
			TargetRoles: []string{"后端", "Go"},
			Locations:   []string{"北京", "远程"},
			RemoteOK:    true,
			MinSalary:   300000,
			MinScore:    0.6,
		},
	}
}

func TestScoreJob_Basic(t *testing.T) {
	c := sampleCandidate()
	j := &JobPosting{
		ID:             "j1",
		Company:        "A 公司",
		Title:          "高级 Go 后端工程师",
		Location:       "北京",
		Description:    "我们招聘高级 Go 后端工程师，要求精通 Go 与 PostgreSQL，熟悉 Redis 与 Kafka 消息队列，有分布式系统经验；薪资 400k，北京远程均可。",
		RequiredSkills: []string{"Go", "PostgreSQL"},
		SalaryMin:      350000,
		ApplyURL:       "https://greenhouse.io/a/1",
	}
	s := ScoreJob(c, j)
	if s.SkillOverlap <= 0 {
		t.Fatalf("skill overlap 应为正，实得 %v", s.SkillOverlap)
	}
	if s.KeywordSim <= 0 {
		t.Fatalf("keyword sim 应为正，实得 %v", s.KeywordSim)
	}
	if s.RuleBonus <= 0 {
		t.Fatalf("rule bonus 应为正，实得 %v", s.RuleBonus)
	}
	if s.QualityMult != 1.0 {
		t.Fatalf("有投递入口且 JD 足够长，质量乘子应为 1，实得 %v", s.QualityMult)
	}
	if s.Final <= 0 || s.Final > 1 {
		t.Fatalf("final 应在 (0,1]，实得 %v", s.Final)
	}
	// 命中正向规则应写入 reasons
	if len(s.Reasons) == 0 {
		t.Fatalf("应至少有一条理由")
	}
}

func TestScoreJob_MissingSkills(t *testing.T) {
	c := sampleCandidate()
	j := &JobPosting{
		ID:             "j2",
		Title:          "Go 后端",
		Location:       "上海",
		Description:    "要求 Go、PostgreSQL、Kubernetes、gRPC。",
		RequiredSkills: []string{"Go", "Kubernetes", "gRPC"},
		ApplyURL:       "https://a.co/2",
	}
	s := ScoreJob(c, j)
	// Kubernetes / gRPC 是 JD 要但候选人没有的
	found := false
	for _, m := range s.MissingSkills {
		if m == "Kubernetes" || m == "gRPC" {
			found = true
		}
	}
	if !found {
		t.Fatalf("应识别缺失技能，实得 %v", s.MissingSkills)
	}
}

func TestScoreJob_QualityPenalty(t *testing.T) {
	c := sampleCandidate()
	j := &JobPosting{
		ID:          "j3",
		Title:       "Go 后端",
		Description: "短描述无投递入口",
	}
	s := ScoreJob(c, j)
	if s.QualityMult >= 1.0 {
		t.Fatalf("无投递入口应降权，实得 %v", s.QualityMult)
	}
	if s.QualityMult < 0.5 {
		t.Fatalf("质量乘子不应低于 0.5，实得 %v", s.QualityMult)
	}
}

func TestScoreJob_WeightsAddUp(t *testing.T) {
	// 合成口径核对（不变量）：final = (0.45*skill+0.35*kw+0.20*rule)*mult
	c := sampleCandidate()
	j := &JobPosting{
		ID: "j4", Title: "Go 后端", Location: "北京",
		Description: "Go PostgreSQL Redis Kafka 分布式", RequiredSkills: []string{"Go"},
		SalaryMin: 350000, ApplyURL: "https://a.co/4",
	}
	s := ScoreJob(c, j)
	expect := (wSkill*s.SkillOverlap + wKeyword*s.KeywordSim + wRule*s.RuleBonus) * s.QualityMult
	if abs(s.Final-expect) > 1e-9 {
		t.Fatalf("权重合成不闭合：final=%v expect=%v", s.Final, expect)
	}
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
