package functiongraph

import (
	"database/sql"
	"os"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// 单连接池回归：ListItems 曾以 s.db.QueryRow("SELECT 1").Err() 开头。
//
// database/sql 的 QueryRowContext 会立即取连接并把打开的 *Rows 挂在 *Row 上；
// Row.Err() 只 `return r.err`，不 Close（只有 Row.Scan 才 defer rows.Close()）。
// 在 SetMaxOpenConns(1) 下，这句把唯一连接永久占死，紧随其后的 Query 无限排队：
// 首次 /api/ai/fgraph/tree 挂死，其后所有碰库路由（health/load/save/folder）全部排队。
// 生产 DataStore 正是单连接（datasource.go），而早先的 smoke 测试 sql.Open 后没设连接池上限，
// 泄漏一个连接不痛不痒，所以这个 bug 一直没被抓到。
func TestListItemsDoesNotHoldSingleConnection(t *testing.T) {
	f, err := os.CreateTemp("", "fgconn-*.db")
	if err != nil {
		t.Fatal(err)
	}
	path := f.Name()
	f.Close()
	defer os.Remove(path)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1) // 与生产 DataStore 一致
	s := NewStore(db)
	if err := s.EnsureSchema(); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SaveFolder("", "回归目录", ""); err != nil {
		t.Fatal(err)
	}

	type result struct {
		folders int
		err     error
	}
	// 连续两次列举：第一次若占死连接，第二次（甚至第一次自己）就会永久排队。
	for i := 0; i < 2; i++ {
		ch := make(chan result, 1)
		go func() {
			fs, _, e := s.ListItems()
			ch <- result{len(fs), e}
		}()
		select {
		case r := <-ch:
			if r.err != nil {
				t.Fatalf("第 %d 次 ListItems: %v", i+1, r.err)
			}
			if r.folders != 1 {
				t.Fatalf("第 %d 次 ListItems 应有 1 个目录，实得 %d", i+1, r.folders)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("第 %d 次 ListItems 超过 3s 未返回：单连接池被占死（QueryRow(...).Err() 未关闭 rows）", i+1)
		}
	}
}
