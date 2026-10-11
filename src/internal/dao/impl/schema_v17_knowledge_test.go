package impl

import (
	"testing"
)

// v17 新增的知识库台账两表由 schema-unified.sql 声明。本文件只判两条「声明里写了、
// 但 v5 那份契约测试看不见」的不变量：
//
//	① 级联方向：knowledge_docs 挂在 knowledge_bases 上，删库行必须把文档行一起带走。
//	   internal/kb/meta.go 的 DeleteBase 就靠这一条——它只发一句 DELETE FROM knowledge_bases，
//	   没有第二条删文档的语句。若 ON DELETE CASCADE 拼错成 RESTRICT/NO ACTION，
//	   那句 DELETE 会带着外键错误失败（外键在 DSN 里是开的），症状是「删不掉但没人说为什么」。
//	② 级联边界：knowledge_bases 挂在 workers 上，但反过来不成立——删一篇文档不该动库行。
//
// 两条都是「不加这条测试就没人判」的形状：表集合与索引集合由 ①那份 v5 契约测试盯着，
// 而它判的是结构可比对的部分，行级联行为不在它的口径里。

func seedWorkerAndBase(t *testing.T, ds *DataStore) {
	t.Helper()
	mustExec(t, ds, "INSERT INTO workers(id,name,created_at,updated_at) VALUES('w1','w1',1,1)")
	mustExec(t, ds, "INSERT INTO knowledge_bases(id,worker_id,name,source_path,status,created_at,updated_at) "+
		"VALUES('kb1','w1','文档库','/tmp/docs','ready',1,1)")
	mustExec(t, ds, "INSERT INTO knowledge_docs(id,kb_id,source_path,source_name,content_hash,created_at,updated_at) "+
		"VALUES('d1','kb1','/tmp/docs/a.md','a.md','h1',1,1)")
	mustExec(t, ds, "INSERT INTO knowledge_docs(id,kb_id,source_path,source_name,content_hash,created_at,updated_at) "+
		"VALUES('d2','kb1','/tmp/docs/b.md','b.md','h2',1,1)")
}

func mustExec(t *testing.T, ds *DataStore, q string) {
	t.Helper()
	if _, err := ds.DB().Exec(q); err != nil {
		t.Fatalf("执行失败: %v\n%s", err, q)
	}
}

func TestSchemaV17_KnowledgeCascade(t *testing.T) {
	ds, err := NewDataStore(t.TempDir() + "/kb.db")
	if err != nil {
		t.Fatalf("新建库失败: %v", err)
	}
	defer ds.Close()

	seedWorkerAndBase(t, ds)
	if n := ds.countRows("SELECT COUNT(*) FROM knowledge_docs WHERE kb_id='kb1'"); n != 2 {
		t.Fatalf("夹具没铺好：文档行数 = %d，期望 2", n)
	}

	// ② 删一篇文档只影响那一行。
	mustExec(t, ds, "DELETE FROM knowledge_docs WHERE id='d1'")
	if n := ds.countRows("SELECT COUNT(*) FROM knowledge_docs"); n != 1 {
		t.Errorf("删一篇后文档行数 = %d，期望 1", n)
	}
	if n := ds.countRows("SELECT COUNT(*) FROM knowledge_bases"); n != 1 {
		t.Errorf("删一篇文档把库行也弄没了（行数 = %d）", n)
	}

	// ① 删库行连带清掉它名下所有文档行。
	mustExec(t, ds, "DELETE FROM knowledge_bases WHERE id='kb1'")
	if n := ds.countRows("SELECT COUNT(*) FROM knowledge_docs"); n != 0 {
		t.Errorf("DeleteBase 走的是外键级联：删库后残留 %d 篇文档行，说明 ON DELETE CASCADE 没生效", n)
	}

	// 边界外键：worker 没了，它的库（连带文档）也必须没。
	mustExec(t, ds, "DELETE FROM workers WHERE id='w1'")
	if n := ds.countRows("SELECT COUNT(*) FROM knowledge_bases"); n != 0 {
		t.Errorf("删 worker 后残留 %d 行 knowledge_bases，worker_id 外键没级联", n)
	}
	if bad := ds.countRows("SELECT COUNT(*) FROM pragma_foreign_key_check"); bad != 0 {
		t.Errorf("存在 %d 条外键违约行", bad)
	}
}

// TestSchemaV17_KnowledgeColumnsAreReadWritable 逐列写一遍再读回来。
//
// 这一格判的是「声明的列名 ↔ 台账 DAO 真正用到的列名」是否同名：internal/kb/meta.go 的
// baseCols/docCols 是字符串常量，写错一列不会编译报错，症状是启动后第一次建库才报
// no such column。这里按那两份常量的口径把两表各写一行、各读一行，列名一处对不上就红。
func TestSchemaV17_KnowledgeColumnsAreReadWritable(t *testing.T) {
	ds, err := NewDataStore(t.TempDir() + "/kbcols.db")
	if err != nil {
		t.Fatalf("新建库失败: %v", err)
	}
	defer ds.Close()
	seedWorkerAndBase(t, ds)

	for _, tc := range []struct {
		table string
		cols  []string
	}{
		{"knowledge_bases", []string{"id", "worker_id", "name", "source_path", "status",
			"doc_count", "chunk_count", "last_error", "ingested_at", "server_url", "created_at", "updated_at"}},
		{"knowledge_docs", []string{"id", "kb_id", "source_path", "source_name", "content_hash",
			"chunk_count", "bytes", "status", "last_error", "ingested_at", "created_at", "updated_at"}},
	} {
		for _, col := range tc.cols {
			if !ds.hasColumn(tc.table, col) {
				t.Errorf("表 %s 缺列 %s（台账 DAO 按这个名字读写，缺了就是运行期 no such column）", tc.table, col)
			}
		}
	}

	// 没写过的可省略列给得出默认值：新建库刚建好、还没入库时那几列不该是 NULL。
	var status string
	var docCount, ingested int64
	if err := ds.DB().QueryRow("SELECT status,doc_count,ingested_at FROM knowledge_bases WHERE id='kb1'").
		Scan(&status, &docCount, &ingested); err != nil {
		t.Fatalf("读 knowledge_bases 默认值失败: %v", err)
	}
	if status != "ready" || docCount != 0 || ingested != 0 {
		t.Errorf("status=%s doc_count=%d ingested_at=%d，期望 ready/0/0", status, docCount, ingested)
	}
	var dStatus string
	var dBytes int64
	if err := ds.DB().QueryRow("SELECT status,bytes FROM knowledge_docs WHERE id='d2'").
		Scan(&dStatus, &dBytes); err != nil {
		t.Fatalf("读 knowledge_docs 默认值失败: %v", err)
	}
	if dStatus != "ok" || dBytes != 0 {
		t.Errorf("status=%s bytes=%d，期望 ok/0", dStatus, dBytes)
	}
}
