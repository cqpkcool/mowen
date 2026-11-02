package applypilot

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

// openTestDB 开一个单连接内存库（对齐项目 SQLite 单连接红线；MaxOpenConns(1) 防止 :memory: 多连接分库）。
func openTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("SELECT 1"); err != nil {
		t.Fatalf("ping: %v", err)
	}
	return db
}

func TestSQLiteRepo_RoundTrip(t *testing.T) {
	db := openTestDB(t)
	repo := NewSQLiteRepo(db)
	if err := repo.EnsureSchema(); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	var r Repo = repo

	// 候选人（带切片/偏好，验证 JSON 列往返）。
	cand := &Candidate{
		ID:         "c1",
		Name:       "张三",
		Title:      "后端工程师",
		Skills:     []string{"Go", "PostgreSQL"},
		ResumeText: "Go/PostgreSQL 经验",
		Preferences: Prefs{
			TargetRoles: []string{"后端", "Go"},
			Locations:   []string{"远程", "北京"},
			RemoteOK:    true,
			MinSalary:   300000,
			MinScore:    0.6,
		},
	}
	if err := r.SaveCandidate(cand); err != nil {
		t.Fatalf("SaveCandidate: %v", err)
	}
	// 直接查表，确认 skills/preferences 两列都写进去了（防 SELECT 漏列静默杀伤）。
	var skills, prefs string
	if err := db.QueryRow(`SELECT skills, preferences FROM ap_candidates WHERE id=?`, "c1").Scan(&skills, &prefs); err != nil {
		t.Fatalf("scan candidate: %v", err)
	}
	if skills == "" || prefs == "" {
		t.Fatalf("候选人 JSON 列未落库：skills=%q prefs=%q", skills, prefs)
	}

	// 职位（带 required_skills / 薪资 / remote）。
	job := JobPosting{
		ID:             "gh:123",
		Source:         "greenhouse",
		Company:        "Acme",
		Title:          "Senior Go Engineer",
		Location:       "Remote",
		URL:            "https://acme.example/jobs/123",
		Description:    "We use Go and PostgreSQL.",
		SalaryMin:      200000,
		SalaryMax:      300000,
		RequiredSkills: []string{"Go", "PostgreSQL"},
		ApplyURL:       "https://acme.example/jobs/123/apply",
		Remote:         true,
	}
	if err := r.SaveJob(job); err != nil {
		t.Fatalf("SaveJob: %v", err)
	}
	var reqSkills string
	var remote int64
	if err := db.QueryRow(`SELECT required_skills, remote FROM ap_jobs WHERE id=?`, "gh:123").Scan(&reqSkills, &remote); err != nil {
		t.Fatalf("scan job: %v", err)
	}
	if reqSkills == "" {
		t.Fatalf("职位 required_skills 列未落库")
	}
	if remote != 1 {
		t.Fatalf("职位 remote 列应为 1，实际 %d", remote)
	}

	// 简历版本 + 投递记录（含 JobSnapshotID / ResumeVersion / MatchScore 快照）。
	rv := ResumeVersion{ID: "rv_1", CandidateID: "c1", Format: "markdown", Content: "定制简历文本", SnapshotOfJob: "gh:123"}
	if err := r.SaveResumeVersion(rv); err != nil {
		t.Fatalf("SaveResumeVersion: %v", err)
	}
	app := Application{
		ID:            "app_c1_gh123",
		CandidateID:   "c1",
		JobID:         "gh:123",
		JobSnapshotID: "snap_1",
		Status:        AppPending,
		Score:         MatchScore{Final: 0.82, SkillOverlap: 1, KeywordSim: 0.5, RuleBonus: 1, QualityMult: 1, MissingSkills: nil, MatchedKeywords: 3, Reasons: []string{"地点匹配"}},
		Channel:       "greenhouse",
		Notes:         "评分达标，待人工确认",
		ResumeVersion: "rv_1",
		AppliedAt:     0,
		CreatedAt:     1700000000000,
	}
	if err := r.SaveApplication(app); err != nil {
		t.Fatalf("SaveApplication: %v", err)
	}

	// 通过 Repo 读接口往返（关键：列映射必须与写一致）。
	got, ok, _ := r.FindApplication("c1", "gh:123")
	if !ok {
		t.Fatalf("FindApplication 未找到")
	}
	if got.JobSnapshotID != "snap_1" {
		t.Errorf("JobSnapshotID 往返失败：%q", got.JobSnapshotID)
	}
	if got.ResumeVersion != "rv_1" {
		t.Errorf("ResumeVersion 往返失败：%q", got.ResumeVersion)
	}
	if got.Score.Final != 0.82 {
		t.Errorf("MatchScore 快照往返失败：%v", got.Score)
	}
	if got.Score.MatchedKeywords != 3 {
		t.Errorf("MatchScore 明细往返失败：%v", got.Score)
	}

	// ListApplications 也应包含该条。
	list, _ := r.ListApplications()
	found := false
	for _, a := range list {
		if a.ID == "app_c1_gh123" && a.Channel == "greenhouse" {
			found = true
		}
	}
	if !found {
		t.Errorf("ListApplications 未包含已写入的投递记录：%v", list)
	}

	// 人工审核闭环要用的三条读接口：列映射必须与写一致，否则审核通过后投不出去。
	byID, ok, _ := r.FindApplicationByID("app_c1_gh123")
	if !ok || byID.JobID != "gh:123" {
		t.Errorf("FindApplicationByID 往返失败：%#v ok=%v", byID, ok)
	}
	gotJob, ok, _ := r.GetJob("gh:123")
	if !ok {
		t.Fatalf("GetJob 未找到")
	}
	if gotJob.Company != "Acme" || gotJob.ApplyURL != "https://acme.example/jobs/123/apply" ||
		!gotJob.Remote || len(gotJob.RequiredSkills) != 2 {
		t.Errorf("GetJob 往返失败：%#v", gotJob)
	}
	gotCand, ok, _ := r.GetCandidate("c1")
	if !ok {
		t.Fatalf("GetCandidate 未找到")
	}
	if gotCand.Name != "张三" || len(gotCand.Skills) != 2 || gotCand.Preferences.MinScore != 0.6 ||
		!gotCand.Preferences.RemoteOK {
		t.Errorf("GetCandidate 往返失败：%#v", gotCand)
	}

	// 幂等 upsert：同 id 再写一次状态变更应成功更新。
	app.Status = AppApplied
	app.AppliedAt = 1700000001000
	if err := r.SaveApplication(app); err != nil {
		t.Fatalf("SaveApplication(upsert): %v", err)
	}
	got2, _, _ := r.FindApplication("c1", "gh:123")
	if got2.Status != AppApplied {
		t.Errorf("upsert 未更新状态：%q", got2.Status)
	}
	if got2.AppliedAt != 1700000001000 {
		t.Errorf("upsert 未更新 applied_at：%d", got2.AppliedAt)
	}
}
