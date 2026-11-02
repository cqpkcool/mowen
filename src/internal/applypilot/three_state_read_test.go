package applypilot

// 三态读法（(值, 是否存在, 病因)）在审批路径上的分岔判据（用户裁定②：任何降级必须点名病因，
// 不许把「读不出来」说成「不存在」）。
//
// 这一族钉的是「两个岔都得活着」：
//   - 仓储层：库里真没这一行 → err 必须为 nil；有这一行但读不出来 → err 必须非空。
//     少了前者，Approve 会对着一个不存在的 id 报 500；少了后者，它会报 404「记录不存在」。
//   - 审批层：职位 / 档案 / 定制简历三处「读不出来」的措辞必须与「库里没有」不同，
//     且不许把库故障伪装成「简历文件被删了」（那会让人去翻目录，而真凶在库里）。
//   - 本轮去重：锁内那句回问读不出来时不许自动投递，要转人工并留在队列里。

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// newTestRepo 建一个带 ap_* 表的内存库仓储。
func newTestRepo(t *testing.T) *SQLiteRepo {
	t.Helper()
	db := openTestDB(t)
	r := NewSQLiteRepo(db)
	if err := r.EnsureSchema(); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	return r
}

// ① 库里没这一行：三态的第一档，err 必须是 nil（回 err 就是拿「查不到」冒充「读坏了」）。
func TestSQLiteRepo_ReadByID_MissingRowIsNotReadFailure(t *testing.T) {
	r := newTestRepo(t)
	cases := []struct {
		name string
		get  func() (bool, error)
	}{
		{"GetJob", func() (bool, error) { _, ok, err := r.GetJob("j_none"); return ok, err }},
		{"GetCandidate", func() (bool, error) { _, ok, err := r.GetCandidate("c_none"); return ok, err }},
		{"FindApplication", func() (bool, error) { _, ok, err := r.FindApplication("c_none", "j_none"); return ok, err }},
		{"FindApplicationByID", func() (bool, error) { _, ok, err := r.FindApplicationByID("a_none"); return ok, err }},
		{"GetResumeVersion", func() (bool, error) { _, ok, err := r.GetResumeVersion("rv_none"); return ok, err }},
		{"GetResumeVersion空id", func() (bool, error) { _, ok, err := r.GetResumeVersion(""); return ok, err }},
	}
	for _, tc := range cases {
		ok, err := tc.get()
		if ok {
			t.Errorf("%s：库里没这一行却回 ok=true", tc.name)
		}
		if err != nil {
			t.Errorf("%s：库里没这一行必须回 nil err（读不出来才点名），实得 %v", tc.name, err)
		}
	}
}

// ② 有这一行但读不出来：三态的第三档，必须非 nil 且点名是哪张表读不出来。
//
// 造坏值的手法与 sqlite_repo_page_partial_test.go 同一条：SQLite 是动态类型，把 int64 列写成
// 文本，整行 Scan 就会失败——这与「列里的 JSON 坏了」（ColumnErrs 那一档）是两种坏法。
func TestSQLiteRepo_ReadByID_BadRowNamesCauseAndIsNotAbsent(t *testing.T) {
	r := newTestRepo(t)
	db := r.db
	if err := r.SaveJob(JobPosting{ID: "j1", Source: "greenhouse", Company: "A 公司", Title: "Go"}); err != nil {
		t.Fatalf("SaveJob: %v", err)
	}
	if err := r.SaveCandidate(&Candidate{ID: "c1", Name: "张三"}); err != nil {
		t.Fatalf("SaveCandidate: %v", err)
	}
	if err := r.SaveApplication(Application{ID: "a1", CandidateID: "c1", JobID: "j1", Status: AppPending}); err != nil {
		t.Fatalf("SaveApplication: %v", err)
	}
	if err := r.SaveResumeVersion(ResumeVersion{ID: "rv1", CandidateID: "c1", Content: "# 张三"}); err != nil {
		t.Fatalf("SaveResumeVersion: %v", err)
	}
	cases := []struct {
		name string
		sql  string
		read func() (bool, error)
		want string
	}{
		{"ap_jobs", `UPDATE ap_jobs SET remote='不是数' WHERE id='j1'`,
			func() (bool, error) { _, ok, err := r.GetJob("j1"); return ok, err }, "职位"},
		{"ap_candidates", `UPDATE ap_candidates SET years_exp='不是数' WHERE id='c1'`,
			func() (bool, error) { _, ok, err := r.GetCandidate("c1"); return ok, err }, "档案"},
		{"ap_applications按cid", `UPDATE ap_applications SET applied_at='不是数' WHERE id='a1'`,
			func() (bool, error) { _, ok, err := r.FindApplication("c1", "j1"); return ok, err }, "投递记录"},
		{"ap_applications按id", `UPDATE ap_applications SET created_at='不是数' WHERE id='a1'`,
			func() (bool, error) { _, ok, err := r.FindApplicationByID("a1"); return ok, err }, "投递记录"},
		{"ap_resume_versions", `UPDATE ap_resume_versions SET created_at='不是数' WHERE id='rv1'`,
			func() (bool, error) { _, ok, err := r.GetResumeVersion("rv1"); return ok, err }, "定制简历"},
	}
	for _, tc := range cases {
		if _, err := db.Exec(tc.sql); err != nil {
			t.Fatalf("%s 造坏值失败：%v", tc.name, err)
		}
		ok, err := tc.read()
		if ok {
			t.Errorf("%s：坏行却回 ok=true", tc.name)
		}
		if err == nil {
			t.Errorf("%s：这一行读不出来必须回 err，不许与「库里没这一行」并成一档", tc.name)
			continue
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s：病因要点名读的是什么（含 %q），实得 %q", tc.name, tc.want, err.Error())
		}
	}
}

// ③ Approve / Skip：投递记录读不出来时不许回 ErrAppNotFound——handler 的 failApp 把它映射成
// 404「记录不存在」，而真相是「这一条现在点不动，因为库里读不出它」（要 500）。
func TestAutoPilot_ApproveAndSkip_UnreadableRecordIsNotNotFound(t *testing.T) {
	cause := errors.New("ap_applications 这一行 Scan 失败")
	for _, name := range []string{"Approve", "Skip"} {
		repo := newMemRepo()
		repo.byIDErr = cause
		ap := New(Deps{Repo: repo, Log: discardLogger{}})
		var err error
		if name == "Approve" {
			_, err = ap.Approve(context.Background(), "app1")
		} else {
			_, err = ap.Skip("app1")
		}
		if err == nil {
			t.Fatalf("%s：读不出来必须报错", name)
		}
		if errors.Is(err, ErrAppNotFound) {
			t.Fatalf("%s：读不出来不许回 ErrAppNotFound（那是 404「记录不存在」），实得 %v", name, err)
		}
		if !strings.Contains(err.Error(), "投递记录读不出来") {
			t.Fatalf("%s：要点名「投递记录读不出来」，实得 %q", name, err.Error())
		}
		if !strings.Contains(err.Error(), cause.Error()) {
			t.Fatalf("%s：底层病因要跟着上交，不许只说「读不出来」，实得 %q", name, err.Error())
		}
	}
}

// ④ Approve：职位 / 档案读不出来时的措辞必须与「不在库里」「不存在」分两说。
// 并成一句，人就会把「刷新一下可能好」的那条当旧记录删掉，或把库故障算到站点头上。
func TestAutoPilot_Approve_UnreadableJobAndCandidateSayReadFailure(t *testing.T) {
	for _, tc := range []struct {
		name     string
		mutate   func(*memRepo)
		want     string
		notWant  string
		callRepo func(*memRepo)
	}{
		{"职位读不出来", func(m *memRepo) { m.getJobErr = errors.New("ap_jobs 整行坏了") },
			"职位快照读不出来", "职位快照不在库里", nil},
		{"档案读不出来", func(m *memRepo) { m.getCandErr = errors.New("ap_candidates 整行坏了") },
			"候选人档案读不出来", "候选人档案不存在", nil},
	} {
		repo := newMemRepo()
		// 职位要照存：Approve 先读职位再读档案，缺职位会让档案那一支半路停在职位的措辞上。
		_ = repo.SaveJob(JobPosting{ID: "j1", Source: "greenhouse", Company: "G", Title: "Go",
			ApplyURL: "https://boards.greenhouse.io/acme/jobs/j1"})
		_ = repo.SaveApplication(Application{ID: "app1", CandidateID: "c1", JobID: "j1", Status: AppPending})
		tc.mutate(repo)
		ap := New(Deps{Repo: repo, Log: discardLogger{}})
		_, err := ap.Approve(context.Background(), "app1")
		if err == nil {
			t.Fatalf("%s：必须报错，不许静默放行", tc.name)
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s：要说 %q，实得 %q", tc.name, tc.want, err.Error())
		}
		if strings.Contains(err.Error(), tc.notWant) {
			t.Errorf("%s：不许说成 %q（那是另一档），实得 %q", tc.name, tc.notWant, err.Error())
		}
	}
}

// ⑤ Approve 上传哪一份：四种回退分头说，且「库里没这一版」与「这一版读不出来」不许互串。
// （裁定③：批准轮用记录钉住的那份定制简历，文件没了才回退原件并说明。）
func TestAutoPilot_Approve_ResumeVersionFallbacksAreSaidApart(t *testing.T) {
	dir := t.TempDir()
	present := filepath.Join(dir, "rv_present.docx")
	if err := os.WriteFile(present, []byte("x"), 0o600); err != nil {
		t.Fatalf("写夹具失败：%v", err)
	}
	gone := filepath.Join(dir, "rv_gone.docx")

	cases := []struct {
		name    string
		rvs     map[string]ResumeVersion
		rvwErr  error
		hasRV   bool
		want    string
		uploads string
	}{
		{"库里没这一版", nil, nil, false, "库里没有这一版定制简历", "D:/orig.pdf"},
		{"这一版读不出来", map[string]ResumeVersion{"rv_x": {ID: "rv_x"}}, errors.New("ap_resume_versions 坏了"),
			true, "定制简历记录读不出来", "D:/orig.pdf"},
		{"这一版没落盘", map[string]ResumeVersion{"rv_x": {ID: "rv_x", Content: "# 张三"}}, nil,
			true, "定制简历没有落盘文件", "D:/orig.pdf"},
		{"文件已被清走", map[string]ResumeVersion{"rv_x": {ID: "rv_x", StoragePath: gone}}, nil,
			true, "定制简历文件已不存在", "D:/orig.pdf"},
		{"定制件照用", map[string]ResumeVersion{"rv_x": {ID: "rv_x", StoragePath: present}}, nil,
			true, "上传定制简历 rv_x", present},
	}
	for _, tc := range cases {
		var gotResume string
		reg := NewRegistry()
		gh, _ := reg.Get("greenhouse")
		reg.Register(gh.(*adapter).WithSubmit(func(_ context.Context, _ JobPosting, _ Application, rp string) error {
			gotResume = rp
			return nil
		}))
		repo := newMemRepo()
		c := sampleCandidate()
		c.ResumePath = "D:/orig.pdf"
		_ = repo.SaveCandidate(c)
		_ = repo.SaveJob(JobPosting{ID: "j1", Source: "greenhouse", Company: "G", Title: "Go 后端工程师",
			ApplyURL: "https://boards.greenhouse.io/acme/jobs/j1"})
		if tc.rvs != nil {
			repo.rvs = tc.rvs
		}
		repo.getRvErr = tc.rvwErr
		_ = repo.SaveApplication(Application{ID: "app1", CandidateID: c.ID, JobID: "j1",
			Status: AppPending, ResumeVersion: "rv_x"})
		ap := New(Deps{Registry: reg, Repo: repo, Log: discardLogger{}})
		got, err := ap.Approve(context.Background(), "app1")
		if err != nil {
			t.Fatalf("%s：Approve 不应报错：%v", tc.name, err)
		}
		if gotResume != tc.uploads {
			t.Errorf("%s：应上传 %q，实得 %q", tc.name, tc.uploads, gotResume)
		}
		if !strings.Contains(got.Notes, tc.want) {
			t.Errorf("%s：备注要写明 %q，实得 %q", tc.name, tc.want, got.Notes)
		}
		// 库故障不许说成材料问题：这四句之外的那几句必须不出现。
		if tc.name == "这一版读不出来" && strings.Contains(got.Notes, "文件已不存在") {
			t.Errorf("%s：库坏了不许说成「文件已不存在」：%q", tc.name, got.Notes)
		}
		if tc.name == "库里没这一版" && strings.Contains(got.Notes, "读不出来") {
			t.Errorf("%s：缺行不许说成「读不出来」：%q", tc.name, got.Notes)
		}
	}
}

// ⑥ 本轮去重那句回问读不出来 ⇒ 这一条不自动投，转人工并留在队列里。
// 并成一档就是「读不出来 = 没投过」，同一家同一职位会被发第二份申请（口径 A）。
func TestAutoPilot_RunRound_UnreadableDedupeGoesHumanNotApplied(t *testing.T) {
	reg, repo := tailorRepo(t)
	rb := &recBrowser{}
	repo.findAppErr = errors.New("ap_applications 这一行 Scan 失败")
	ap := New(Deps{Registry: reg, Browser: rb, Strategy: Strategy{AutoSubmit: true, Threshold: 0.6},
		Repo: repo, Log: discardLogger{}})
	produced, err := ap.RunRound(context.Background(), sampleCandidate(), Query{}, RoundOptions{})
	if err != nil {
		t.Fatalf("RunRound 不应报错：%v", err)
	}
	if len(produced) == 0 {
		t.Fatal("应留下一条本轮记录")
	}
	for _, a := range produced {
		if a.Status == AppApplied || a.Status == AppApproved {
			t.Fatalf("去重读数不可信时不许自动投递/批准，实得 %s", a.Status)
		}
	}
	if len(rb.uploadPaths) != 0 {
		t.Fatalf("一家都不许真投出去，实得上传 %v", rb.uploadPaths)
	}
	got := produced[0]
	if got.Status != AppNeedsHuman {
		t.Fatalf("应转人工留在队列，实得 %s", got.Status)
	}
	if !strings.Contains(got.Notes, "跨轮去重记录读不出来") {
		t.Fatalf("备注要点名降级原因，实得 %q", got.Notes)
	}
	if !strings.Contains(got.Notes, "Scan 失败") {
		t.Fatalf("底层病因要一起写进备注，实得 %q", got.Notes)
	}
	// 这条必须落库：留在内存里等于下一轮重新评估时又看不见它。
	saved, ok, _ := repo.FindApplicationByID(got.ID)
	if !ok || saved.Status != AppNeedsHuman {
		t.Fatalf("转人工那条要写回库，实得 %+v ok=%v", saved, ok)
	}
}

// ⑦ 每家公司上限的兜底整行读法（仓储没实现窄接口 JobCompany 时走 GetJob）：
// 这一行读不出来必须并进本轮 historyErr ⇒ 自动投降级成需人工。少这一步，同一家的上限会少计，
// 于是这一轮真的能把同一家投过头（旧写法把「读不出来」当「职位不在库里」直接跳过不数）。
func TestAutoPilot_RunRound_UnreadableJobBreaksPerCompanyCap(t *testing.T) {
	reg, repo := tailorRepo(t)
	rb := &recBrowser{}
	// 库里先躺一条已投递的旧记录：它的那一份职位正是本轮要用来累加上限的。
	_ = repo.SaveApplication(Application{ID: "app_old", CandidateID: "c1", JobID: "j_old",
		Status: AppApplied})
	repo.getJobErr = errors.New("ap_jobs 整行坏了")
	// 上限那段读的是档案里的 MaxPerCompany（缺省 0 = 整段不数），夹具要自己把这个数铺开，
	// 否则这一支从没被走到过，产品改坏了也照样绿。
	c := sampleCandidate()
	c.Preferences.MaxPerCompany = 2
	if c.Preferences.MaxPerCompany <= 0 {
		t.Fatal("夹具退化：上限闸门没打开，这一支根本走不到")
	}
	ap := New(Deps{Registry: reg, Browser: rb, Strategy: Strategy{AutoSubmit: true, Threshold: 0.6},
		Repo: repo, Log: discardLogger{}})
	produced, err := ap.RunRound(context.Background(), c, Query{}, RoundOptions{})
	if err != nil {
		t.Fatalf("RunRound 不应报错：%v", err)
	}
	st := ap.Status()
	if !strings.Contains(st.HistoryErr, "投递上限本轮数不准") {
		t.Fatalf("上限读数坏了要进本轮状态并点名，实得 %q", st.HistoryErr)
	}
	if !strings.Contains(st.HistoryErr, "ap_jobs 整行坏了") {
		t.Fatalf("底层病因要跟着上交，实得 %q", st.HistoryErr)
	}
	for _, a := range produced {
		if a.Status == AppApplied || a.Status == AppApproved {
			t.Fatalf("上限不可信时本轮不许自动提交，实得 %s", a.Status)
		}
	}
	if len(rb.uploadPaths) != 0 {
		t.Fatalf("一家都不许真投出去，实得上传 %v", rb.uploadPaths)
	}
}
