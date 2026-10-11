package impl

import (
	"database/sql"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// 这一族用例钉的是同一件事：会话「报成功」与「库里真有那一行」必须是同一件事。
// 建会话是整条落库链上唯一能发现父 workers 行缺失的时机，所以它一旦吞错，
// 下游每一条消息都会走「父行不存在 → 静默跳过」那条分支，全链路一声不响。

// openBareStore 开一个只跑过 schema、**没有播种任何行**的库（newConvTestStore 那一份带了
// w-test/s-test，用它就没法测「父行不存在」）。
func openBareStore(t *testing.T) *DataStore {
	t.Helper()
	ds, err := NewDataStore(t.TempDir() + "/bare.db")
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = ds.Close() })
	return ds
}

func seedWorkerRow(t *testing.T, ds *DataStore, id string) {
	t.Helper()
	if e := ds.Exec(func(db *sql.DB) error {
		_, err := db.Exec("INSERT INTO workers(id,name,created_at,updated_at) VALUES(?,?,?,?)", id, id, 1, 1)
		return err
	}); e != nil {
		t.Fatalf("播种 worker 失败: %v", e)
	}
}

func countSessionRows(t *testing.T, ds *DataStore, id string) int {
	t.Helper()
	var n int
	if e := ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT COUNT(*) FROM worker_sessions WHERE id=?", id).Scan(&n)
	}); e != nil {
		t.Fatalf("数 worker_sessions 行失败: %v", e)
	}
	return n
}

// TestEnsure_FailsWithoutWorkerRow 判据①：父 workers 行不存在时 Ensure 必须返回错误，
// 且错误要说清病因是「父行不存在」（NOT_FOUND），不是通用翻译那句「资源仍被引用，无法删除」
// —— 后者是 DELETE 的口径，套在建会话上会把病因说反，还会让前端把 404 读成 409。
func TestEnsure_FailsWithoutWorkerRow(t *testing.T) {
	ds := openBareStore(t)
	dao := NewWorkerSessionDao(ds)

	s, err := dao.Ensure("s-orphan", "w-none", "孤立会话", "assistant")
	if err == nil {
		t.Fatalf("父行缺失时 Ensure 返回了 nil（s=%+v）：错误被吞掉，调用方无从分辨「插好了」与「没插进去」", s)
	}
	if s != nil {
		t.Fatalf("Ensure 报错时仍返回了一个会话对象（%+v）：phantom 行会被下游当成真实会话继续写消息", s)
	}
	if code := common.ErrCode(err); code != common.CodeNotFound {
		t.Fatalf("错误码 = %s，期望 %s：%v", code, common.CodeNotFound, err)
	}
	if n := countSessionRows(t, ds, "s-orphan"); n != 0 {
		t.Fatalf("报错的同时却写进了 %d 行：这条链的口径只能是「要么有行要么有错」", n)
	}
}

// TestEnsure_InsertsWhenWorkerRowExists 判据②：父行齐了就必须真的数得到那一行。
// 只断言 err==nil 不够 —— 吞掉错误同样返回 nil。
func TestEnsure_InsertsWhenWorkerRowExists(t *testing.T) {
	ds := openBareStore(t)
	seedWorkerRow(t, ds, "w-real")
	dao := NewWorkerSessionDao(ds)

	s, err := dao.Ensure("s-real", "w-real", "默认会话", "assistant")
	if err != nil {
		t.Fatalf("父行齐了却报错: %v", err)
	}
	if s == nil || s.ID != "s-real" {
		t.Fatalf("Ensure 返回 %+v，期望带回刚建的那一行", s)
	}
	if n := countSessionRows(t, ds, "s-real"); n != 1 {
		t.Fatalf("Ensure 报成功，但 worker_sessions 里该会话有 %d 行（期望 1）", n)
	}

	// 幂等：再 Ensure 一次既不能报错，也不能插出第二行
	if _, err := dao.Ensure("s-real", "w-real", "默认会话", "assistant"); err != nil {
		t.Fatalf("重复 Ensure 报错: %v", err)
	}
	if n := countSessionRows(t, ds, "s-real"); n != 1 {
		t.Fatalf("重复 Ensure 插出了第二行（%d 行）：已存在那条分支必须走读，不能走写", n)
	}
}

// TestInsert_SurfacesConstraintFailure 直接钉 Insert 本身：它现在是这条链上唯一会报错的一步，
// 返回错误而不是被丢弃的会话对象。
func TestInsert_SurfacesConstraintFailure(t *testing.T) {
	ds := openBareStore(t)
	dao := NewWorkerSessionDao(ds)

	err := dao.Insert(&services.WorkerSession{
		ID: "s-x", WorkerID: "w-none", Title: "t", Mode: "assistant", Status: services.SessionStatusActive})
	if err == nil {
		t.Fatal("外键失败被吞成 nil")
	}
	if code := common.ErrCode(err); code != common.CodeNotFound {
		t.Fatalf("错误码 = %s，期望 %s：%v", code, common.CodeNotFound, err)
	}
	if n := countSessionRows(t, ds, "s-x"); n != 0 {
		t.Fatalf("失败的同时却写进了 %d 行", n)
	}
}
