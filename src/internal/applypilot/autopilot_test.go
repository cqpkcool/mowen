package applypilot

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"
)

// memRepo 内存仓储桩，供 AutoPilot 单测（不触数据库）。
// rvSaveErr 只用于注入「定制稿写库失败」这一条故障，其余写路径照旧恒成功。
type memRepo struct {
	jobs      map[string]JobPosting
	apps      map[string]Application
	cands     map[string]*Candidate
	rvs       map[string]ResumeVersion
	rvSaveErr error
	// saveAppErr 造「投递记录写不进库」这一档：投递已经发出去了，库里却没有那一行——
	// 本轮的落账与摘要都不许把它算成已投（第 13 轮口径②）。
	saveAppErr error
	// 下面五个旋钮各造一支「这一行读不出来」：夹具要能点名注入三态的第三档，
	// 否则审批路径那两个分岔（不存在 / 读不出来）在产品里改了、判据里还是并着的。
	findAppErr error
	byIDErr    error
	getJobErr  error
	getCandErr error
	getRvErr   error
}

func newMemRepo() *memRepo {
	return &memRepo{
		jobs:  map[string]JobPosting{},
		apps:  map[string]Application{},
		cands: map[string]*Candidate{},
		rvs:   map[string]ResumeVersion{},
	}
}

func (m *memRepo) SaveJob(j JobPosting) error {
	m.jobs[j.ID] = j
	return nil
}
func (m *memRepo) SaveApplication(a Application) error {
	if m.saveAppErr != nil {
		return m.saveAppErr
	}
	m.apps[a.ID] = a
	return nil
}
func (m *memRepo) FindApplication(cid, jid string) (Application, bool, error) {
	if m.findAppErr != nil {
		return Application{}, false, m.findAppErr
	}
	for _, a := range defaultApps(m) {
		if a.CandidateID == cid && a.JobID == jid {
			return a, true, nil
		}
	}
	return Application{}, false, nil
}
func (m *memRepo) FindApplicationByID(id string) (Application, bool, error) {
	if m.byIDErr != nil {
		return Application{}, false, m.byIDErr
	}
	a, ok := m.apps[id]
	return a, ok, nil
}
func (m *memRepo) GetJob(id string) (JobPosting, bool, error) {
	if m.getJobErr != nil {
		return JobPosting{}, false, m.getJobErr
	}
	j, ok := m.jobs[id]
	return j, ok, nil
}
func (m *memRepo) GetCandidate(id string) (*Candidate, bool, error) {
	if m.getCandErr != nil {
		return nil, false, m.getCandErr
	}
	c, ok := m.cands[id]
	if !ok {
		return nil, false, nil
	}
	return c, true, nil
}
func (m *memRepo) ListApplications() ([]Application, error) { return defaultApps(m), nil }
func (m *memRepo) SaveCandidate(c *Candidate) error {
	m.cands[c.ID] = c
	return nil
}
func (m *memRepo) SaveResumeVersion(rv ResumeVersion) error {
	if m.rvSaveErr != nil {
		return m.rvSaveErr
	}
	m.rvs[rv.ID] = rv
	return nil
}

// GetResumeVersion 与 SQLite / 内存两版仓储同一语义：库里缺这一行回 (零值,false,nil)，
// getRvErr 置了则回 (零值,false,err)——「读不出来」那一档。
func (m *memRepo) GetResumeVersion(id string) (ResumeVersion, bool, error) {
	if m.getRvErr != nil {
		return ResumeVersion{}, false, m.getRvErr
	}
	rv, ok := m.rvs[id]
	return rv, ok, nil
}

// ListApplicationPage 复刻产品仓储的口径：过滤 + 最新在前（同毫秒按 id）+ 分页 + 命中总数。
func (m *memRepo) ListApplicationPage(statuses []string, limit, offset int) ([]Application, int, error) {
	want := map[string]bool{}
	for _, s := range statuses {
		if s = strings.TrimSpace(s); s != "" {
			want[s] = true
		}
	}
	out := make([]Application, 0, len(m.apps))
	for _, a := range defaultApps(m) {
		if len(want) > 0 && !want[a.Status] {
			continue
		}
		out = append(out, a)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID > out[j].ID
	})
	total := len(out)
	if offset > 0 {
		if offset >= total {
			return nil, total, nil
		}
		out = out[offset:]
	}
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, total, nil
}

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
			Description:    "我们招聘 Go 后端工程师，要求精通 PostgreSQL 与 Redis，熟悉 Kafka 消息队列，具备分布式系统经验；薪资 400k，北京或远程均可。",
			RequiredSkills: []string{"Go", "PostgreSQL", "Redis", "Kafka"},
			SalaryMin:      350000, ApplyURL: "https://gh.co/good"},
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

	apps, err := ap.Run(context.Background(), sampleCandidate(), Query{})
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
	_, err := ap.Run(context.Background(), sampleCandidate(), Query{})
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
	ap.Run(context.Background(), sampleCandidate(), Query{})
	ap.Run(context.Background(), sampleCandidate(), Query{}) // 第二轮不应重复投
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

// TestAutoPilot_Run_SnapshotAndReeval 锁死真实数据路径（e2e 因不联网测不到）：
// 抓取 → 评分 → 决策 → 去重 → JD 快照钉定；并验证自我迭代语义——终态不重复、stale 重新评估。
func TestAutoPilot_Run_SnapshotAndReeval(t *testing.T) {
	r := NewRegistry()
	for _, tname := range []string{"greenhouse", "lever", "board"} {
		a, _ := r.Get(tname)
		r.Register(a.(*adapter).WithFetch(stubFetch))
	}
	repo := newMemRepo()
	c := sampleCandidate()
	ap := New(Deps{Registry: r, Browser: StubBrowser{}, Strategy: Strategy{Threshold: 0.6}, Repo: repo, Log: discardLogger{}})

	run1, err := ap.Run(context.Background(), c, Query{})
	if err != nil {
		t.Fatalf("run1 不应报错：%v", err)
	}
	if ap.Status().JobsFetched != 3 {
		t.Fatalf("应抓取 3 条，实得 %d", ap.Status().JobsFetched)
	}
	if ap.Status().HumanCount != 1 {
		t.Fatalf("默认策略应 1 条进人工(pending)，实得 %d", ap.Status().HumanCount)
	}
	if ap.Status().SkippedCount != 2 {
		t.Fatalf("应 2 条跳过，实得 %d", ap.Status().SkippedCount)
	}
	// 审计链：每条投递决策都钉了 JD 版本（设计 §2.3），否则无法复现「为何被筛」。
	for _, a := range run1 {
		if a.JobSnapshotID == "" {
			t.Fatalf("JobSnapshotID 空，审计链断裂：%s", a.JobID)
		}
	}

	// 第二轮：终态(good=pending)跳过不重复；stale(bad/nopath)重新评估但仍跳过，不重复落库。
	if _, err := ap.Run(context.Background(), c, Query{}); err != nil {
		t.Fatalf("run2 不应报错：%v", err)
	}
	if ap.Status().AppliedCount != 0 {
		t.Fatalf("applied 应仍为 0，实得 %d", ap.Status().AppliedCount)
	}
	if len(repo.apps) != 3 {
		t.Fatalf("去重/重评估后应为 3 条，实得 %d", len(repo.apps))
	}
	if ex, ok, _ := repo.FindApplication(c.ID, "good"); !ok || ex.Status != AppPending {
		t.Fatalf("good 应保持 pending（终态未被重新打开），实得 %v ok=%v", ex.Status, ok)
	}
}

// ───────────── 生产能力围栏：并发 / 诚实失败 / 配置阈值 / 人工审核闭环 ─────────────

func TestAutoPilot_RejectsOverlappingRun(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	blocking := func(_ context.Context, _ Query) ([]JobPosting, error) {
		close(started)
		<-release
		return nil, nil
	}
	r := NewRegistry()
	gh, _ := r.Get("greenhouse")
	r.Register(gh.(*adapter).WithFetch(blocking))
	ap := New(Deps{Registry: r, Repo: newMemRepo(), Strategy: Strategy{Threshold: 0.6}})

	done := make(chan error, 1)
	go func() {
		_, err := ap.Run(context.Background(), sampleCandidate(), Query{})
		done <- err
	}()
	<-started
	if _, err := ap.Run(context.Background(), sampleCandidate(), Query{}); !errors.Is(err, ErrAlreadyRunning) {
		t.Fatalf("并发重入应返回 ErrAlreadyRunning，实得 %v", err)
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("首轮不应失败：%v", err)
	}
}

func TestAutoPilot_NoSourcesIsHonestError(t *testing.T) {
	// 只有内置空适配器（boards.json 缺失）时必须报错，而不是静默返回「0 条职位」。
	ap := New(Deps{Registry: NewRegistry(), Repo: newMemRepo(), Strategy: Strategy{Threshold: 0.6}})
	if _, err := ap.Run(context.Background(), sampleCandidate(), Query{}); !errors.Is(err, ErrNoSources) {
		t.Fatalf("无招聘源应返回 ErrNoSources，实得 %v", err)
	}
}

func TestAutoPilot_BrowserUnavailableTurnsHuman(t *testing.T) {
	r := NewRegistry()
	gh, _ := r.Get("greenhouse")
	r.Register(gh.(*adapter).WithFetch(stubFetch))
	repo := newMemRepo()
	ap := New(Deps{Registry: r, Browser: UnavailableBrowser{}, Strategy: Strategy{AutoSubmit: true, Threshold: 0.6}, Repo: repo})
	if _, err := ap.Run(context.Background(), sampleCandidate(), Query{}); err != nil {
		t.Fatalf("Run 不应报错：%v", err)
	}
	if st := ap.Status(); st.AppliedCount != 0 || st.HumanCount == 0 {
		t.Fatalf("浏览器未装配必须转人工而不是假装投递成功：%#v", st)
	}
	if ex, ok, _ := repo.FindApplication("c1", "good"); !ok || ex.Status != AppNeedsHuman {
		t.Fatalf("good 应为 needs_human，实得 %v ok=%v", ex.Status, ok)
	}
}

func TestAutoPilot_MinScoreOverridesStrategy(t *testing.T) {
	r := NewRegistry()
	gh, _ := r.Get("greenhouse")
	r.Register(gh.(*adapter).WithFetch(stubFetch))
	repo := newMemRepo()
	c := sampleCandidate()
	c.Preferences.MinScore = 1.1 // 档案阈值应压过装配默认值：任何评分都不达标
	ap := New(Deps{Registry: r, Repo: repo, Strategy: Strategy{Threshold: 0.1}})
	if _, err := ap.Run(context.Background(), c, Query{}); err != nil {
		t.Fatalf("Run 不应报错：%v", err)
	}
	if st := ap.Status(); st.HumanCount != 0 || st.SkippedCount != 3 {
		t.Fatalf("候选人 MinScore 未生效：%#v", st)
	}
}

func TestAutoPilot_MaxPerCompany(t *testing.T) {
	same := []JobPosting{
		{ID: "g1", Source: "greenhouse", Company: "G", Title: "Go 高级后端工程师", Location: "北京",
			Description:    "招聘 Go 后端，要求精通 PostgreSQL 与 Redis，熟悉 Kafka；薪资 400k，北京远程均可。",
			RequiredSkills: []string{"Go", "PostgreSQL", "Redis", "Kafka"}, SalaryMin: 350000, ApplyURL: "https://g.co/1"},
		{ID: "g2", Source: "greenhouse", Company: "G", Title: "Go 后端工程师", Location: "北京",
			Description:    "招聘 Go 后端，要求精通 PostgreSQL 与 Redis，熟悉 Kafka；薪资 400k。",
			RequiredSkills: []string{"Go", "PostgreSQL", "Redis", "Kafka"}, SalaryMin: 350000, ApplyURL: "https://g.co/2"},
		{ID: "g3", Source: "greenhouse", Company: "G", Title: "高级 Go 后端工程师", Location: "北京",
			Description:    "招聘 Go 后端，要求精通 PostgreSQL 与 Redis，熟悉 Kafka；薪资 400k。",
			RequiredSkills: []string{"Go", "PostgreSQL", "Redis", "Kafka"}, SalaryMin: 350000, ApplyURL: "https://g.co/3"},
	}
	r := NewRegistry()
	gh, _ := r.Get("greenhouse")
	r.Register(gh.(*adapter).WithFetch(func(context.Context, Query) ([]JobPosting, error) { return same, nil }))
	repo := newMemRepo()
	c := sampleCandidate()
	c.Preferences.MaxPerCompany = 1
	ap := New(Deps{Registry: r, Repo: repo, Strategy: Strategy{Threshold: 0.6}})
	apps, err := ap.Run(context.Background(), c, Query{})
	if err != nil {
		t.Fatalf("Run 不应报错：%v", err)
	}
	if len(apps) != 1 {
		t.Fatalf("每家公司上限 1 份，应只产出 1 条，实得 %d", len(apps))
	}
}

func TestAutoPilot_ApproveAndSkip(t *testing.T) {
	r := NewRegistry()
	gh, _ := r.Get("greenhouse")
	r.Register(gh.(*adapter).WithFetch(stubFetch))
	repo := newMemRepo()
	ap := New(Deps{Registry: r, Browser: StubBrowser{}, Strategy: Strategy{Threshold: 0.6}, Repo: repo})
	if _, err := ap.Run(context.Background(), sampleCandidate(), Query{}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	app, ok, _ := repo.FindApplication("c1", "good")
	if !ok || app.Status != AppPending {
		t.Fatalf("good 应为 pending：%v ok=%v", app.Status, ok)
	}
	got, err := ap.Approve(context.Background(), app.ID)
	if err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if got.Status != AppApplied || got.AppliedAt == 0 {
		t.Fatalf("审核通过应真正投递：%#v", got)
	}
	if ap.Status().AppliedCount != 1 {
		t.Fatalf("审核投递应计入 AppliedCount：%#v", ap.Status())
	}
	if _, err := ap.Approve(context.Background(), app.ID); !errors.Is(err, ErrAppState) {
		t.Fatalf("对已投递记录再次审核应返回 ErrAppState，实得 %v", err)
	}
	if _, err := ap.Skip(app.ID); !errors.Is(err, ErrAppState) {
		t.Fatalf("对已投递记录跳过应返回 ErrAppState，实得 %v", err)
	}
}

func TestAutoPilot_SkipPending(t *testing.T) {
	r := NewRegistry()
	gh, _ := r.Get("greenhouse")
	r.Register(gh.(*adapter).WithFetch(stubFetch))
	repo := newMemRepo()
	ap := New(Deps{Registry: r, Repo: repo, Strategy: Strategy{Threshold: 0.6}})
	if _, err := ap.Run(context.Background(), sampleCandidate(), Query{}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	app, _, _ := repo.FindApplication("c1", "good")
	got, err := ap.Skip(app.ID)
	if err != nil {
		t.Fatalf("Skip: %v", err)
	}
	if got.Status != AppRejected {
		t.Fatalf("跳过应转 rejected，实得 %q", got.Status)
	}
	if _, err := ap.Approve(context.Background(), app.ID); !errors.Is(err, ErrAppState) {
		t.Fatalf("已跳过记录不应再投递，实得 %v", err)
	}
}

func TestAutoPilot_ApproveReportsBrowserUnavailable(t *testing.T) {
	r := NewRegistry()
	gh, _ := r.Get("greenhouse")
	r.Register(gh.(*adapter).WithFetch(stubFetch))
	repo := newMemRepo()
	ap := New(Deps{Registry: r, Repo: repo, Strategy: Strategy{Threshold: 0.6}})
	if _, err := ap.Run(context.Background(), sampleCandidate(), Query{}); err != nil {
		t.Fatalf("Run: %v", err)
	}
	app, _, _ := repo.FindApplication("c1", "good")
	if _, err := ap.Approve(context.Background(), app.ID); !errors.Is(err, ErrBrowserUnavailable) {
		t.Fatalf("浏览器未装配时审核投递应诚实报错，实得 %v", err)
	}
	if ex, _, _ := repo.FindApplication("c1", "good"); ex.Status != AppNeedsHuman {
		t.Fatalf("投递失败应留在 needs_human，实得 %q", ex.Status)
	}
}
