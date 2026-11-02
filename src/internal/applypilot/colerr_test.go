package applypilot

// 这一本钉的是「库里那一列的 JSON 坏了，读回来的必须是一句点名的病因，不是一份看着正常的残缺值」。
//
// 生产后果（口径②）：旧实现四处都写 `_ = json.Unmarshal(...)`，解码错误直接丢。
// skills 坏 → 技能重合度按「没填技能」算，匹配分悄悄变低；
// preferences 坏 → 阈值与本轮条数闸门全按缺省，而摘要会说闸门来自档案 max_per_round；
// required_skills 坏 → 这条职位被当成「没有硬性技能」；
// match_score 坏 → 队列里显示 0 分，读起来是「匹配得最差」，实际是我们没读出来。
// 更糟的是半途写入：encoding/json 会先把坏点之前的字段填进去，交出去的是**半份**值。

import (
	"context"
	"strings"
	"testing"
)

// TestSQLiteRepo_GetCandidate_BadColumnsNameCauseAndNeverHalfFilled 档案两列都是坏的：
// 两列的病因都要点名，且列值必须停在零值（不是「坏点之前那半截」）。
func TestSQLiteRepo_GetCandidate_BadColumnsNameCauseAndNeverHalfFilled(t *testing.T) {
	db := openTestDB(t)
	r := NewSQLiteRepo(db)
	if err := r.EnsureSchema(); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	if err := r.SaveCandidate(&Candidate{
		ID:          "c1",
		Name:        "张三",
		Skills:      []string{"Go", "PostgreSQL"},
		Preferences: Prefs{MaxPerRound: 3, MinScore: 0.6},
	}); err != nil {
		t.Fatalf("SaveCandidate: %v", err)
	}
	// skills 截断在数组中间、preferences 的类型对不上：两种都会让 encoding/json 先把前面的值写进去再报错。
	if _, err := db.Exec(`UPDATE ap_candidates SET skills=?, preferences=? WHERE id=?`, `["Go",`, `{"max_per_round":3,"min_score":"很高"}`, "c1"); err != nil {
		t.Fatalf("UPDATE: %v", err)
	}
	c, ok, _ := r.GetCandidate("c1")
	if !ok {
		t.Fatal("GetCandidate 应读得到这条档案")
	}
	if len(c.Skills) != 0 {
		t.Fatalf("坏列不许交出半截技能清单，实际 %#v", c.Skills)
	}
	if c.Preferences.MaxPerRound != 0 || c.Preferences.MinScore != 0 {
		t.Fatalf("坏掉的 preferences 整列按未配置交出，实际 %+v", c.Preferences)
	}
	joined := strings.Join(c.ColumnErrs, "；")
	if !strings.Contains(joined, "skills") || !strings.Contains(joined, "preferences") {
		t.Fatalf("两列的病因都要点名，实际 %#v", c.ColumnErrs)
	}
	// 闸门那句是这条判据的落点：preferences 坏了本轮就是缺省 20，不是用户配的 3。
	if !strings.Contains(joined, "缺省 20 条") {
		t.Fatalf("preferences 的病因要写清闸门按缺省 20 条，实际 %q", joined)
	}
}

// TestSQLiteRepo_GoodColumns_LeaveNoCause 正常档案读回来不该带病因：
// 否则每条记录都挂着一句「读不出来」，点名的意义就没了。
func TestSQLiteRepo_GoodColumns_LeaveNoCause(t *testing.T) {
	db := openTestDB(t)
	r := NewSQLiteRepo(db)
	if err := r.EnsureSchema(); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	if err := r.SaveCandidate(&Candidate{ID: "c1", Skills: []string{"Go"}, Preferences: Prefs{MaxPerRound: 7}}); err != nil {
		t.Fatalf("SaveCandidate: %v", err)
	}
	c, ok, _ := r.GetCandidate("c1")
	if !ok {
		t.Fatal("GetCandidate 应读得到这条档案")
	}
	if len(c.ColumnErrs) != 0 {
		t.Fatalf("读得出来的档案不该带病因，实际 %#v", c.ColumnErrs)
	}
	if len(c.Skills) != 1 || c.Preferences.MaxPerRound != 7 {
		t.Fatalf("正常列要照旧读出值，实际 skills=%#v prefs=%+v", c.Skills, c.Preferences)
	}
}

// TestSQLiteRepo_ReadSideCauseIsNeverPersisted ColumnErrs 是 `json:"-"` 的读侧字段：
// 写库时必须被丢掉。落库的话，下一轮读回来还带着上一轮的病因，队列里会越攒越长。
func TestSQLiteRepo_ReadSideCauseIsNeverPersisted(t *testing.T) {
	db := openTestDB(t)
	r := NewSQLiteRepo(db)
	if err := r.EnsureSchema(); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	if err := r.SaveCandidate(&Candidate{ID: "c9", Name: "李四", ColumnErrs: []string{"上一轮的病因"}}); err != nil {
		t.Fatalf("SaveCandidate: %v", err)
	}
	back, ok, _ := r.GetCandidate("c9")
	if !ok {
		t.Fatal("GetCandidate 应读得到这条档案")
	}
	if len(back.ColumnErrs) != 0 {
		t.Fatalf("读侧病因不该进库，实际 %#v", back.ColumnErrs)
	}
	var raw string
	if err := db.QueryRow(`SELECT preferences FROM ap_candidates WHERE id=?`, "c9").Scan(&raw); err != nil {
		t.Fatalf("QueryRow: %v", err)
	}
	if strings.Contains(raw, "病因") {
		t.Fatalf("病因不该写进任何列，实际 preferences=%q", raw)
	}
}

// TestSQLiteRepo_GetJob_BadRequiredSkillsNamesCause 职位的 required_skills 坏了要点名，
// 且不交出截断出来的那半张清单（否则这条职位被当成「只要求 Go」去评分）。
func TestSQLiteRepo_GetJob_BadRequiredSkillsNamesCause(t *testing.T) {
	db := openTestDB(t)
	r := NewSQLiteRepo(db)
	if err := r.EnsureSchema(); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	if err := r.SaveJob(JobPosting{ID: "j1", Company: "G", RequiredSkills: []string{"Go", "PostgreSQL"}}); err != nil {
		t.Fatalf("SaveJob: %v", err)
	}
	if _, err := db.Exec(`UPDATE ap_jobs SET required_skills=? WHERE id=?`, `["Go",`, "j1"); err != nil {
		t.Fatalf("UPDATE: %v", err)
	}
	j, ok, _ := r.GetJob("j1")
	if !ok {
		t.Fatal("GetJob 应读得到这条职位")
	}
	if len(j.RequiredSkills) != 0 {
		t.Fatalf("坏列不许交出半截硬性技能，实际 %#v", j.RequiredSkills)
	}
	joined := strings.Join(j.ColumnErrs, "；")
	if !strings.Contains(joined, "required_skills") {
		t.Fatalf("病因要点名是哪一列，实际 %#v", j.ColumnErrs)
	}
}

// TestSQLiteRepo_FindApplication_BadScoreNamesCauseNotInNotes 评分快照坏了：分数整体交出零值
// （不是半份快照），病因挂在读侧字段上而**不写进库里的备注**——Notes 那份是当时的决策理由，
// 病因由 handler 出回包时才并进去（见 workflow_handler 里的 queueNotes）。
func TestSQLiteRepo_FindApplication_BadScoreNamesCauseNotInNotes(t *testing.T) {
	db := openTestDB(t)
	r := NewSQLiteRepo(db)
	if err := r.EnsureSchema(); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	app := Application{
		ID:          "a1",
		CandidateID: "c1",
		JobID:       "j1",
		Status:      AppPending,
		Notes:       "分数够高，进入待审",
		Score:       MatchScore{Final: 0.8, SkillOverlap: 0.9},
	}
	if err := r.SaveApplication(app); err != nil {
		t.Fatalf("SaveApplication: %v", err)
	}
	// final 先被写进去、reasons 类型对不上才报错——正是「半途写入」的形状。
	if _, err := db.Exec(`UPDATE ap_applications SET match_score=? WHERE id=?`, `{"final":0.8,"reasons":"不是数组"}`, "a1"); err != nil {
		t.Fatalf("UPDATE: %v", err)
	}
	got, ok, _ := r.FindApplication("c1", "j1")
	if !ok {
		t.Fatal("FindApplication 应读得到这条记录")
	}
	if got.Score.Final != 0 || got.Score.SkillOverlap != 0 {
		t.Fatalf("坏掉的快照要整体交出零值，实际 %+v", got.Score)
	}
	joined := strings.Join(got.ColumnErrs, "；")
	if !strings.Contains(joined, "评分快照") || !strings.Contains(joined, "不代表它真是 0 分") {
		t.Fatalf("病因要点名「0 分不代表真是 0 分」，实际 %#v", got.ColumnErrs)
	}
	if got.Notes != "分数够高，进入待审" {
		t.Fatalf("病因不该写进库里的备注，实际 notes=%q", got.Notes)
	}
}

// TestAutoPilot_RunRound_ProfileErrsRideStatusAndClear 档案病因要搭上本轮状态，
// 摘要只能从 Status() 读到它；下一轮档案读得出来时必须清掉，不许跨轮残留。
func TestAutoPilot_RunRound_ProfileErrsRideStatusAndClear(t *testing.T) {
	repo := newMemRepo()
	ap := capHarness(t, 2, repo)

	bad := sampleCandidate()
	bad.ColumnErrs = []string{"档案 preferences 列读不出来：boom（阈值与每轮条数闸门本轮按缺省，条数闸门按缺省 20 条，不是档案里配的 max_per_round）"}
	if _, err := ap.RunRound(context.Background(), bad, Query{}, RoundOptions{}); err != nil {
		t.Fatalf("RunRound: %v", err)
	}
	st := ap.Status()
	if len(st.ProfileErrs) != 1 || !strings.Contains(st.ProfileErrs[0], "preferences") {
		t.Fatalf("本轮状态要带上档案病因，实际 %#v", st.ProfileErrs)
	}

	if _, err := ap.RunRound(context.Background(), sampleCandidate(), Query{}, RoundOptions{}); err != nil {
		t.Fatalf("第二轮 RunRound: %v", err)
	}
	if got := ap.Status().ProfileErrs; len(got) != 0 {
		t.Fatalf("档案读得出来时上一轮的病因必须清掉，实际 %#v", got)
	}
}
