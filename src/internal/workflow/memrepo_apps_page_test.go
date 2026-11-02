package workflow

// MemRepo 那一圈投递记录读数的直测（2026-11-01 #10 批次）。
//
// 为什么单独钉：审核队列的状态过滤、排序、分页三件事都归仓储一处做（handler 只发参数、不再二次排序），
// 而 SQLite 建表失败时回落的就是这份内存实现。两处排序口径必须逐字一致——「最新在前、同毫秒按 id 倒序」
// 这条如果只在 SQL 里成立，回落那天用户看到的就成了插入顺序。

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/applypilot"
)

// pagedRepo 铺四条记录：两条同毫秒（用来验 id 那一条 tie-break）、两条终态。
func pagedRepo(t *testing.T) *MemRepo {
	t.Helper()
	m := NewMemRepo()
	seed := []applypilot.Application{
		{ID: "a1", Status: applypilot.AppPending, CreatedAt: 10},
		{ID: "a2", Status: applypilot.AppApplied, CreatedAt: 10},
		{ID: "a3", Status: applypilot.AppNeedsHuman, CreatedAt: 9},
		{ID: "a4", Status: applypilot.AppRejected, CreatedAt: 8},
	}
	for _, a := range seed {
		if err := m.SaveApplication(a); err != nil {
			t.Fatalf("SaveApplication(%s): %v", a.ID, err)
		}
	}
	return m
}

// ids 把一页记录翻成 id 列表，便于逐条比对次序。
func ids(list []applypilot.Application) []string {
	out := make([]string, 0, len(list))
	for _, a := range list {
		out = append(out, a.ID)
	}
	return out
}

// TestMemRepoApplicationPageOrderIsNewestFirst 全量读法：created_at 倒序，同毫秒再按 id 倒序。
func TestMemRepoApplicationPageOrderIsNewestFirst(t *testing.T) {
	list, total, _ := pagedRepo(t).ListApplicationPage(nil, 0, 0)
	if total != 4 {
		t.Fatalf("total 应为全量命中数 4，实得 %d", total)
	}
	got := ids(list)
	// a1/a2 同毫秒：id 倒序 ⇒ a2 在前；其余按时间 10 > 9 > 8。
	if len(got) != 4 || got[0] != "a2" || got[1] != "a1" || got[2] != "a3" || got[3] != "a4" {
		t.Fatalf("次序不是「最新在前 + 同毫秒按 id 倒序」：%v", got)
	}
}

// TestMemRepoApplicationPageTotalCountsHitsNotPage 翻页时 total 必须是过滤后的全量条数：
// 前端拿它算页码，一旦改成本页条数，翻页读数就永远停在第一页。
func TestMemRepoApplicationPageTotalCountsHitsNotPage(t *testing.T) {
	m := pagedRepo(t)
	list, total, _ := m.ListApplicationPage(nil, 2, 2)
	if len(list) != 2 || total != 4 {
		t.Fatalf("第二页应 2 条而 total 仍是 4，实得 %v / total=%d", ids(list), total)
	}
	// offset 越界：空页 + 全量 total（前端据此退回真正的末页，而不是以为「一条都没有」）。
	list2, total2, _ := m.ListApplicationPage(nil, 2, 99)
	if len(list2) != 0 || total2 != 4 {
		t.Fatalf("越界应回空页且 total 照旧，实得 %v / total=%d", ids(list2), total2)
	}
}

// TestMemRepoApplicationPageStatusFilter 状态名单过滤真生效，且 total 跟着过滤后的命中数走。
func TestMemRepoApplicationPageStatusFilter(t *testing.T) {
	m := pagedRepo(t)
	list, total, _ := m.ListApplicationPage([]string{applypilot.AppPending, applypilot.AppNeedsHuman}, 10, 0)
	if total != 2 || len(list) != 2 {
		t.Fatalf("两类可操作记录应命中 2 条，实得 %v / total=%d", ids(list), total)
	}
	if got := ids(list); got[0] != "a1" || got[1] != "a3" {
		t.Fatalf("过滤后仍要最新在前：%v", got)
	}
	// 名单里只剩空白项 = 不过滤（与 SQLiteRepo 同语义：空名单回全量，绝不能回空页）。
	list2, total2, _ := m.ListApplicationPage([]string{"  "}, 10, 0)
	if total2 != 4 || len(list2) != 4 {
		t.Fatalf("空白名单应等同不过滤，实得 %v / total=%d", ids(list2), total2)
	}
}
