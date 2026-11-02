package applypilot

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// recBrowser 记录调用序列的浏览器桩：投递脚本的正确性只能看「发了哪些选择器」。
type recBrowser struct {
	url         string
	fills       [][2]string // {selector, value}
	uploads     []string    // 上传用的选择器
	uploadPaths []string    // 上传的文件路径（验「真上传了定制件而非原件」）
	submitSel   string
	success     string
}

func (b *recBrowser) Open(_ context.Context, u string) error { b.url = u; return nil }
func (b *recBrowser) FillSelector(_ context.Context, sel, v string) error {
	b.fills = append(b.fills, [2]string{sel, v})
	return nil
}
func (b *recBrowser) UploadFile(_ context.Context, sel, path string) error {
	b.uploads = append(b.uploads, sel)
	b.uploadPaths = append(b.uploadPaths, path)
	return nil
}
func (b *recBrowser) SubmitPlan(_ context.Context, sel, marks string) error {
	b.submitSel = sel
	b.success = marks
	return nil
}
func (b *recBrowser) Close() error { return nil }

func TestSplitName(t *testing.T) {
	cases := []struct {
		in        string
		firstName string
		lastName  string
	}{
		{"张三", "三", "张"},     // 中文单词：姓在前
		{"欧阳娜娜", "阳娜娜", "欧"}, // 复合姓是已知取舍：只按首字作姓；要精确就在档案里写成「欧阳 娜娜」（带空格走西式分支）
		{"John Smith", "John", "Smith"},
		{"Madonna", "Madonna", ""},
		{"", "", ""},
	}
	for _, c := range cases {
		f, l := splitName(c.in)
		if f != c.firstName || l != c.lastName {
			t.Errorf("splitName(%q) = (%q, %q)，期望 (%q, %q)", c.in, f, l, c.firstName, c.lastName)
		}
	}
}

func TestPlanFor_PerSource(t *testing.T) {
	gh := PlanFor(JobPosting{Source: "greenhouse"})
	if !strings.Contains(gh.Fields[0].Selector, "#first_name") {
		t.Errorf("greenhouse 应填 #first_name：%+v", gh.Fields)
	}
	if !strings.Contains(gh.Submit, "#submit_app") {
		t.Errorf("greenhouse 提交按钮应含 #submit_app：%q", gh.Submit)
	}
	if !strings.Contains(gh.Success, "thank you for applying") {
		t.Errorf("greenhouse 成功文案缺失：%q", gh.Success)
	}
	lv := PlanFor(JobPosting{Source: "lever"})
	if !strings.Contains(lv.Fields[0].Selector, `input[name="name"]`) {
		t.Errorf("lever 用整名一格：%+v", lv.Fields)
	}
	as := PlanFor(JobPosting{Source: "ashby"})
	if !strings.Contains(as.Fields[0].Selector, "_systemfield_name") {
		t.Errorf("ashby 带 _systemfield_ 前缀：%+v", as.Fields)
	}
	wd := PlanFor(JobPosting{Source: "workday"})
	if !wd.Manual {
		t.Error("workday 必须标 Manual（多步向导 + 登录墙，脚本投递无法收口）")
	}
	bd := PlanFor(JobPosting{Source: ""})
	if bd.Source != "board" || bd.Manual {
		t.Errorf("未知渠道应落通用计划：%+v", bd)
	}
}

// TestPlanFor_FallsBackToURL 渠道字段缺失时按投递入口反推（抓取实现没写 Source 的老数据）。
func TestPlanFor_FallsBackToURL(t *testing.T) {
	if got := PlanFor(JobPosting{ApplyURL: "https://boards.greenhouse.io/acme/jobs/123"}); got.Source != "greenhouse" {
		t.Errorf("greenhouse URL 应判为 greenhouse，实得 %q", got.Source)
	}
	if got := PlanFor(JobPosting{ApplyURL: "https://acme.wd3.myworkdayjobs.com/en-US/ext"}); got.Source != "workday" {
		t.Errorf("myworkdayjobs 应判为 workday，实得 %q", got.Source)
	}
	if got := DetectSource("https://jobs.lever.co/acme/abc"); got != "lever" {
		t.Errorf("lever 反推失败：%q", got)
	}
	if got := DetectSource("https://careers.example.com/j/1"); got != "board" {
		t.Errorf("未知域名应落 board，实得 %q", got)
	}
}

// TestAutoPilot_Deliver_UsesSitePlan 锁死真实投递形状：按站点选择器逐格填、跳过档案空白格、
// 用计划里的提交按钮与成功文案提交。
func TestAutoPilot_Deliver_UsesSitePlan(t *testing.T) {
	rb := &recBrowser{}
	ap := New(Deps{Registry: NewRegistry(), Browser: rb, Repo: newMemRepo(), Log: discardLogger{}})
	c := sampleCandidate()
	c.Email = "z@ex.com"
	c.ResumePath = "D:/r.pdf"
	app := Application{ID: "app_c1_j1", CandidateID: c.ID, JobID: "j1"}
	job := JobPosting{ID: "j1", Source: "greenhouse", ApplyURL: "https://boards.greenhouse.io/acme/jobs/1"}

	if err := ap.deliver(context.Background(), job, c, &app, c.ResumePath); err != nil {
		t.Fatalf("deliver 不应报错：%v", err)
	}
	if rb.url != job.ApplyURL {
		t.Fatalf("应打开投递入口，实得 %q", rb.url)
	}
	// 期望填的格：first_name / last_name / email（phone 档案里没有 → 整格跳过，而不是拿空串撞必填）
	if len(rb.fills) != 3 {
		t.Fatalf("应填 3 格（跳过空缺手机号），实得 %d：%+v", len(rb.fills), rb.fills)
	}
	if !strings.Contains(rb.fills[0][0], "#first_name") || rb.fills[0][1] != "三" {
		t.Errorf("first_name 应填「三」：%+v", rb.fills[0])
	}
	if !strings.Contains(rb.fills[1][0], "#last_name") || rb.fills[1][1] != "张" {
		t.Errorf("last_name 应填「张」：%+v", rb.fills[1])
	}
	if !strings.Contains(rb.fills[2][1], "z@ex.com") {
		t.Errorf("email 应填档案邮箱：%+v", rb.fills[2])
	}
	for _, f := range rb.fills {
		if strings.Contains(f[0], "phone") {
			t.Errorf("档案没手机号，不该发这一格：%q", f[0])
		}
	}
	if len(rb.uploads) != 1 || rb.uploads[0] != uploadSelector {
		t.Errorf("应按计划选择器上传简历：%+v", rb.uploads)
	}
	if !strings.Contains(rb.submitSel, "#submit_app") {
		t.Errorf("应按计划提交，实得 %q", rb.submitSel)
	}
	if rb.success == "" {
		t.Error("必须带成功确认文案提交（否则「按钮点到了」会被当成投递成功）")
	}
}

// TestAutoPilot_Deliver_NoResumeMeansNoUpload 档案没简历文件时不发上传动作：
// 上传控件找不到会抛错，那种错会把「没配简历」说成「站点表单坏了」。
func TestAutoPilot_Deliver_NoResumeMeansNoUpload(t *testing.T) {
	rb := &recBrowser{}
	ap := New(Deps{Registry: NewRegistry(), Browser: rb, Repo: newMemRepo(), Log: discardLogger{}})
	c := sampleCandidate() // ResumePath 为空
	if err := ap.deliver(context.Background(), JobPosting{Source: "lever", ApplyURL: "https://jobs.lever.co/x/1"}, c, &Application{}, c.ResumePath); err != nil {
		t.Fatalf("deliver 不应报错：%v", err)
	}
	if len(rb.uploads) != 0 {
		t.Errorf("无简历文件不该发上传：%+v", rb.uploads)
	}
}

// TestAutoPilot_Deliver_ManualSiteTurnsHuman Workday 直接 ErrManualApplyRequired，
// 一棒都不碰浏览器（上层据此转 needs_human）。
func TestAutoPilot_Deliver_ManualSiteTurnsHuman(t *testing.T) {
	rb := &recBrowser{}
	ap := New(Deps{Registry: NewRegistry(), Browser: rb, Repo: newMemRepo(), Log: discardLogger{}})
	err := ap.deliver(context.Background(),
		JobPosting{Source: "workday", ApplyURL: "https://acme.wd3.myworkdayjobs.com/ext/job/1"},
		sampleCandidate(), &Application{}, "D:/r.pdf")
	if !errors.Is(err, ErrManualApplyRequired) {
		t.Fatalf("workday 应返回 ErrManualApplyRequired，实得 %v", err)
	}
	if rb.url != "" || len(rb.fills) != 0 {
		t.Errorf("人工站点不该碰浏览器：%+v", rb)
	}
}

// TestAutoPilot_Deliver_AdapterSubmitWins 站点自带真实投递实现时优先用它，且不碰浏览器
// （内置空适配器的 Apply 返回 nil，那不算「有实现」，不能被当成投递成功）。
func TestAutoPilot_Deliver_AdapterSubmitWins(t *testing.T) {
	var gotJob string
	var gotResume string
	r := NewRegistry()
	ad, _ := r.Get("greenhouse")
	r.Register(ad.(*adapter).WithSubmit(func(_ context.Context, j JobPosting, _ Application, resumePath string) error {
		gotJob = j.ApplyURL
		gotResume = resumePath
		return nil
	}))
	rb := &recBrowser{}
	ap := New(Deps{Registry: r, Browser: rb, Repo: newMemRepo(), Log: discardLogger{}})
	c := sampleCandidate()
	c.ResumePath = "D:/r.pdf"
	job := JobPosting{Source: "greenhouse", ApplyURL: "https://boards.greenhouse.io/acme/jobs/1"}
	if err := ap.deliver(context.Background(), job, c, &Application{}, c.ResumePath); err != nil {
		t.Fatalf("deliver 不应报错：%v", err)
	}
	if gotJob != job.ApplyURL || gotResume != "D:/r.pdf" {
		t.Fatalf("应走适配器投递：job=%q resume=%q", gotJob, gotResume)
	}
	if rb.url != "" || rb.submitSel != "" {
		t.Errorf("适配器接管后不该碰浏览器：%+v", rb)
	}

	// 空适配器（没注入 submit）必须不算接管：否则任何站点都会被「返回 nil」记成已投递。
	empty := New(Deps{Registry: NewRegistry(), Browser: &recBrowser{}, Repo: newMemRepo(), Log: discardLogger{}})
	if _, ok := empty.registry.Get("greenhouse"); !ok {
		t.Fatal("注册表应含 greenhouse")
	}
	if ad2, _ := empty.registry.Get("greenhouse"); hasSubmit(ad2) {
		t.Error("内置空适配器不应被 hasSubmit 判为有投递实现")
	}
}

// TestAutoPilot_Run_WorkdayTurnsNeedsHuman 端到端语义：自动投递档位的 workday 职位
// 落成 needs_human 而不是 applied（「投不动」绝不能记成「投出去了」）。
func TestAutoPilot_Run_WorkdayTurnsNeedsHuman(t *testing.T) {
	r := NewRegistry()
	ad, _ := r.Get("workday")
	fetch := func(_ context.Context, _ Query) ([]JobPosting, error) {
		return []JobPosting{{ID: "wd1", Source: "workday", Company: "W", Title: "Go 后端工程师", Location: "北京",
			Description:    "我们招聘 Go 后端工程师，要求精通 PostgreSQL 与 Redis，熟悉 Kafka 消息队列，具备分布式系统经验；薪资 400k。",
			RequiredSkills: []string{"Go", "PostgreSQL", "Redis", "Kafka"},
			SalaryMin:      350000, ApplyURL: "https://w.wd3.myworkdayjobs.com/x"}}, nil
	}
	r.Register(ad.(*adapter).WithFetch(fetch))
	repo := newMemRepo()
	ap := New(Deps{Registry: r, Browser: StubBrowser{}, Strategy: Strategy{AutoSubmit: true, Threshold: 0.6},
		Repo: repo, Log: discardLogger{}})
	if _, err := ap.Run(context.Background(), sampleCandidate(), Query{}); err != nil {
		t.Fatalf("Run 不应报错：%v", err)
	}
	ex, ok, _ := repo.FindApplication("c1", "wd1")
	if !ok {
		t.Fatal("应记录一条投递")
	}
	if ex.Status != AppNeedsHuman {
		t.Fatalf("workday 自动投递应转 needs_human，实得 %q（notes=%q）", ex.Status, ex.Notes)
	}
	if !strings.Contains(ex.Notes, "人工") {
		t.Errorf("备注应点名转人工原因：%q", ex.Notes)
	}
}
