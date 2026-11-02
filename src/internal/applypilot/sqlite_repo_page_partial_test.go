package applypilot

// 审核队列分页读数的两态（第 11 轮 · ⑦）：坏行不能把整页判死，也不能悄悄消失。
//
// 这一页里有一行读不出来时，旧形状回的是「这一页不完整」+ 已读到的行；
// 新形状还必须保住两件事：
//   - 行照旧交出去（人要操作的待办不能因为我们读不清总数就凭空消失）；
//   - 病因照原样上交（handler 据此点名，不许当「没有待办」）。
//
// 刻意没有「只有 COUNT 坏、行全齐」那一支的用例：那句查询与翻页查询打同一张表同一份
// where，夹具造不出单独坏掉的那一眼。那一支因此无判据、无台账格，如实登记在
// docs/workflow 那份设计文档的待裁清单里，别把它读成已覆盖。

import (
	"strings"
	"testing"
)

// pageTwoPending 落两条待审记录：app_new 最新（created_at 大），app_old 上一条被改成坏 JSON。
func pageTwoPending(t *testing.T, r *SQLiteRepo) {
	t.Helper()
	if err := r.SaveApplication(Application{
		ID: "app_new", CandidateID: "c1", JobID: "j1", Status: AppPending,
		Score: MatchScore{Final: 0.8}, CreatedAt: 20,
	}); err != nil {
		t.Fatalf("SaveApplication app_new: %v", err)
	}
	if err := r.SaveApplication(Application{
		ID: "app_old", CandidateID: "c1", JobID: "j2", Status: AppPending,
		Score: MatchScore{Final: 0.6}, CreatedAt: 10,
	}); err != nil {
		t.Fatalf("SaveApplication app_old: %v", err)
	}
}

// TestSQLiteRepo_ApplicationPageBadRowKeepsRowsAndNamesCause 一条坏行：其余行必须照旧交出，
// 且 error 里要点名「条目读不出来」——handler 靠这两件事分别决定「渲染」与「说哪句」。
func TestSQLiteRepo_ApplicationPageBadRowKeepsRowsAndNamesCause(t *testing.T) {
	db := openTestDB(t)
	r := NewSQLiteRepo(db)
	if err := r.EnsureSchema(); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	pageTwoPending(t, r)
	// 把较旧那条的时间列写成非数字：SQLite 的动态类型允许它落库，读回来时 Scan 会报错，
	// 这正是产品里「行在库里但读不出来」的形状（match_score 那一列坏了只进 ColumnErrs，不走这条）。
	if _, err := db.Exec(`UPDATE ap_applications SET applied_at='not-a-number' WHERE id='app_old'`); err != nil {
		t.Fatalf("corrupt applied_at: %v", err)
	}

	list, total, err := r.ListApplicationPage(nil, 10, 0)
	if err == nil {
		t.Fatal("有坏行时必须上交病因，实得 nil（会被读成「这一页完全可信」）")
	}
	if !strings.Contains(err.Error(), "条目读不出来") {
		t.Fatalf("病因要点名是「条目读不出来」，实得 %q", err.Error())
	}
	if len(list) != 1 || list[0].ID != "app_new" {
		t.Fatalf("读得出的行不能被一条坏行带走，实得 %d 条：%v", len(list), list)
	}
	// COUNT 走的是全量：坏行也计入 total，这一页到底几条由那句病因说明，不由这里假装精确。
	if total != 2 {
		t.Fatalf("total 应仍是全量命中数 2，实得 %d", total)
	}
}

// TestSQLiteRepo_ApplicationPageCleanLeavesNoCause 全页可读时不许挂病因：
// 否则每一页都写着「不完整」，点名就失去意义（也挡住「无条件回错」这类变异体）。
func TestSQLiteRepo_ApplicationPageCleanLeavesNoCause(t *testing.T) {
	db := openTestDB(t)
	r := NewSQLiteRepo(db)
	if err := r.EnsureSchema(); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	pageTwoPending(t, r)

	list, total, err := r.ListApplicationPage(nil, 10, 0)
	if err != nil {
		t.Fatalf("全页可读时不该带病因：%v", err)
	}
	if len(list) != 2 || total != 2 {
		t.Fatalf("应交出 2 条且 total=2，实得 %d / total=%d", len(list), total)
	}
	if list[0].ID != "app_new" {
		t.Fatalf("翻页次序仍是最新在前，实得 %v", list[0].ID)
	}
}
