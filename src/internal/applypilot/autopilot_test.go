package applypilot

import (
	"context"
	"testing"
)

// memRepo 内存仓储桩，供 AutoPilot 单测（不触数据库）。
type memRepo struct {
	jobs  map[string]JobPosting
	apps  map[string]Application
	cands map[string]*Candidate
}

func newMemRepo() *memRepo {
	return &memRepo{jobs: map[string]JobPosting{}, apps: map[string]Application{}, cands: map[string]*Candidate{}}
}

func (m *memRepo) SaveJob(j JobPosting) error {
	m.jobs[j.ID] = j
	return nil
}
func (m *memRepo) SaveApplication(a Application) error {
	m.apps[a.ID] = a
	return nil
}
func (m *memRepo) FindApplication(cid, jid string) (Application, bool) {
	for _, a := range defaultApps(m) {
		if a.CandidateID == cid && a.JobID == jid {
			return a, true
		}
	}
	return Application{}, false
}
func (m *memRepo) ListApplications() []Application { return defaultApps(m) }
func (m *memRepo) SaveCandidate(c *Candidate) error {
	m.cands[c.ID] = c
	return nil
}
func (m *memRepo) SaveResumeVersion(rv ResumeVersion) error { return nil }
func defaultApps(m *memRepo) []Application {
	out := make([]Application, 0, len(m.apps))
	for _, a := range m.apps {
		out = append(out, a)
	}
	return out
}

// stubFetch 桩抓取：返回若干职位（含一个高分、一个低分、一个无投递入口）。
func stubFetch(_ context.Context, q Query) ([]JobPosting, error) {
	return []JobPosting{
		{ID: "good", Source: "greenhouse", Company: "G", Title: "Go 高级后端工程师", Location: "北京",
			Description: "我们招聘 Go 后端工程师，要求精通 PostgreSQL 与 Redis，熟悉 Kafka 消息队列，具备分布式系统经验；薪资 400k，北京或远程均可。",
			RequiredSkills: []string{"Go", "PostgreSQL", "Redis", "Kafka"},
			SalaryMin: 350000, ApplyURL: "https://gh.co/good"},
		{ID: "bad", Source: "lever", Company: "L", Title: "前端工程师", Location: "上海",
			Description: "要求 React TypeScript，有大型前端项目经验。", RequiredSkills: []string{"React"},
			SalaryMin: 350000, ApplyURL: "https://lv.co/bad"},
		{ID: "nopath", Source: "board", Company: "B", Title: "Go 后端", Location: "北京",
			Description: "要求 Go 与 PostgreSQL，熟悉后端开发。", RequiredSkills: []string{"Go"}, SalaryMin: 350000},
	}, nil
}

func TestAutoPilot_RunReviewByDefault(t *testing.T) {
	r := NewRegistry()
	gh, _ := r.Get("greenhouse")
	lv, _ := r.Get("lever")
	bd, _ := r.Get("board")
	gh = gh.(*adapter).WithFetch(stubFetch)
	lv = lv.(*adapter).WithFetch(stubFetch)
	bd = bd.(*adapter).WithFetch(stubFetch)
	r.Register(gh)
	r.Register(lv)
	r.Register(bd)

	repo := newMemRepo()
	ap := New(Deps{Registry: r, Browser: StubBrowser{}, Strategy: Strategy{Threshold: 0.6}, Repo: repo, Log: discardLogger{}})

	apps, err := ap.Run(context.Background(), sampleCandidate(), Query{Limit: 10})
	if err != nil {
		t.Fatalf("Run 不应报错：%v", err)
	}
	// 三职位：good 进 review(pending)，bad 跳过(stale，低于阈值)，nopath 跳过(stale，无入口)
	st := ap.Status()
	if st.JobsFetched != 3 {
		t.Fatalf("应抓取 3 条，实得 %d", st.JobsFetched)
	}
	if st.HumanCount != 1 {
		t.Fatalf("默认策略应 1 条进人工(pending)，实得 %d", st.HumanCount)
	}
	if st.SkippedCount != 2 {
		t.Fatalf("应 2 条跳过，实得 %d", st.SkippedCount)
	}
	if st.AppliedCount != 0 {
		t.Fatalf("默认策略不自动投递，applied 应为 0，实得 %d", st.AppliedCount)
	}
	_ = apps
}

func TestAutoPilot_RunAutoSubmit(t *testing.T) {
	r := NewRegistry()
	gh, _ := r.Get("greenhouse")
	gh = gh.(*adapter).WithFetch(stubFetch)
	r.Register(gh)
	repo := newMemRepo()
	ap := New(Deps{Registry: r, Browser: StubBrowser{}, Strategy: Strategy{AutoSubmit: true, Threshold: 0.6}, Repo: repo, Log: discardLogger{}})
	_, err := ap.Run(context.Background(), sampleCandidate(), Query{Limit: 10})
	if err != nil {
		t.Fatalf("Run 不应报错：%v", err)
	}
	if ap.Status().AppliedCount != 1 {
		t.Fatalf("开启自动投递应投递 1 条，实得 %d", ap.Status().AppliedCount)
	}
}

func TestAutoPilot_DedupAcrossRuns(t *testing.T) {
	r := NewRegistry()
	gh, _ := r.Get("greenhouse")
	gh = gh.(*adapter).WithFetch(stubFetch)
	r.Register(gh)
	repo := newMemRepo()
	ap := New(Deps{Registry: r, Browser: StubBrowser{}, Strategy: Strategy{AutoSubmit: true, Threshold: 0.6}, Repo: repo, Log: discardLogger{}})
	ap.Run(context.Background(), sampleCandidate(), Query{Limit: 10})
	ap.Run(context.Background(), sampleCandidate(), Query{Limit: 10}) // 第二轮不应重复投
	if ap.Status().AppliedCount != 1 {
		t.Fatalf("两轮去重后 applied 应仍为 1，实得 %d", ap.Status().AppliedCount)
	}
}

func TestAutoPilot_NoBrowserNeededForReview(t *testing.T) {
	// 默认策略进 review，不应调用浏览器投递；即使 Browser 为nil 也不报错。
	r := NewRegistry()
	gh, _ := r.Get("greenhouse")
	gh = gh.(*adapter).WithFetch(stubFetch)
	r.Register(gh)
	repo := newMemRepo()
	ap := New(Deps{Registry: r, Browser: nil, Strategy: Strategy{Threshold: 0.6}, Repo: repo, Log: discardLogger{}})
	if _, err := ap.Run(context.Background(), sampleCandidate(), Query{}); err != nil {
		t.Fatalf("review 路径不应要求浏览器：%v", err)
	}
}
