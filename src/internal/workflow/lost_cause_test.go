package workflow

// 第 16 轮 · N-3：按 id 单行读要三态。
//
// Store.Get 用 Query + 一次 Next 模拟「按 id 取一行」，却从不回问 rows.Err()：
// 迭代中途读坏了也被说成「库里没这一条」。后果不是难看而是假动作——handler 的 delete
// 拿着 w==nil 会直接跑 DELETE 并回 200，界面 toast「已删除」，而那条工作流还挂在列表里。
// 同文件的 List / ListRuns 都在循环后回问了 rows.Err()，只有这一处没有。

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
)

// midwayErr 是假驱动「迭代中途坏掉」那一档的错误（io.EOF 那档 = 正常见底 = 真没这一行）。
var midwayErr = errors.New("midway row read broke")

// midwayDriver 只回答一条查询，用来造出 SQLite 自己给不出的那一档：
// 单行按 id 的读要么正常见底，要么半路上坏掉。没有这台假驱动，
// 新加的那条 rows.Err() 支路永远没人走，改坏了也照样绿。
type midwayDriver struct{}

func (midwayDriver) Open(dsn string) (driver.Conn, error) { return midwayConn{eof: dsn == "eof"}, nil }

type midwayConn struct{ eof bool }

func (c midwayConn) Prepare(string) (driver.Stmt, error) { return midwayStmt{eof: c.eof}, nil }
func (c midwayConn) Close() error                        { return nil }
func (c midwayConn) Begin() (driver.Tx, error)           { return nil, errors.New("假驱动不支持事务") }

type midwayStmt struct{ eof bool }

func (s midwayStmt) Close() error  { return nil }
func (s midwayStmt) NumInput() int { return -1 }
func (s midwayStmt) Exec([]driver.Value) (driver.Result, error) {
	return nil, errors.New("假驱动只回答查询")
}
func (s midwayStmt) Query([]driver.Value) (driver.Rows, error) {
	return midwayRows{eof: s.eof}, nil
}

// midwayRows 的列数与 wfDefSelectCols 对齐（16 列）：Get 走的是那份列清单。
type midwayRows struct{ eof bool }

func (midwayRows) Columns() []string {
	return strings.Split(wfDefSelectCols, ",")
}
func (midwayRows) Close() error { return nil }
func (r midwayRows) Next(dest []driver.Value) error {
	if r.eof {
		return io.EOF
	}
	for i := range dest {
		dest[i] = nil
	}
	return midwayErr
}

const midwayDriverName = "mowen-wf-midway-rows"

func init() { sql.Register(midwayDriverName, midwayDriver{}) }

// TestStore_GetInterruptedReadIsNotMissing 迭代中断必须回错误，不许回 (nil, nil)。
// 对照那一段（正常见底 = 真没有）同样承重：把两支并成一味的「凡 Next 假就报错」
// 会让「这条确实不存在」变成 500，用户查不到自己的 404。
func TestStore_GetInterruptedReadIsNotMissing(t *testing.T) {
	broken := NewStore(sqlOpenMidway(t, "broken"))
	w, err := broken.Get("wf_1")
	if err == nil {
		t.Fatal("迭代中途坏掉必须回错误，不许报「没这一条」")
	}
	if !errors.Is(err, midwayErr) {
		t.Fatalf("底层病因要原样包着上交，实得 %v", err)
	}
	if !strings.Contains(err.Error(), "读取工作流中断") {
		t.Fatalf("那句错要说明是读中断（不是 Scan 坏值），实得 %q", err.Error())
	}
	if w != nil {
		t.Fatalf("读坏了不许交出半个对象，实得 %+v", w)
	}

	absent := NewStore(sqlOpenMidway(t, "eof"))
	w, err = absent.Get("wf_1")
	if err != nil || w != nil {
		t.Fatalf("读到末尾＝真没有，该回 (nil, nil)：%+v err=%v", w, err)
	}
}

// sqlOpenMidway 开一台只回「一行都取不到」的假库：mode=eof 正常见底，mode=broken 半路坏。
func sqlOpenMidway(t *testing.T, mode string) *sql.DB {
	t.Helper()
	db, err := sql.Open(midwayDriverName, mode)
	if err != nil {
		t.Fatalf("开假驱动失败：%v", err)
	}
	return db
}
