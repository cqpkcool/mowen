package kb

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/dao/embed"
	_ "modernc.org/sqlite"
)

// 台账 DAO 的真库测试。
//
// 建表直接从 schema-unified.sql 里取知识库那几条语句，不在测试里重抄 DDL：重抄的那份会和声明
// 一起错（列名拼错时两边都对得上，测试恒绿），而拿声明本身建就等价于「meta.go 用到的列名
// 必须真的存在」这一格——no such column 会在这里红，而不是等用户第一次建库。

// kbStatements 从统一声明里挑出知识域的语句（两表两索引）。
func kbStatements(t *testing.T) []string {
	t.Helper()
	var out []string
	var cur strings.Builder
	for _, line := range strings.Split(embed.SchemaSQL, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "--") {
			continue
		}
		cur.WriteString(line)
		cur.WriteByte('\n')
		if !strings.HasSuffix(trimmed, ";") {
			continue
		}
		stmt := strings.TrimSuffix(strings.TrimSpace(cur.String()), ";")
		cur.Reset()
		if strings.Contains(stmt, "knowledge_bases") || strings.Contains(stmt, "knowledge_docs") {
			out = append(out, stmt)
		}
	}
	// 形状自检：少一条就是声明侧动了（改名、并表、或语句结尾少了分号——那种情况下
	// datasource 的切分同样看不见它，库压根没有这张表）。
	if len(out) != 4 {
		t.Fatalf("从 schema-unified.sql 取到 %d 条知识域语句，期望 4（两表两索引）：\n%s", len(out), strings.Join(out, "\n"))
	}
	return out
}

// newTestDB 建一份只含知识域两表的库（外键不启用：级联行为由 dao/impl 那份 v17 契约测试判，
// 这里判的是台账存取面自己的语义）。
func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", t.TempDir()+"/kb-meta.db")
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	for _, stmt := range kbStatements(t) {
		if _, err := db.Exec(stmt); err != nil {
			t.Fatalf("建表失败: %v\n%s", err, stmt)
		}
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

// newTestMeta 造一份时间戳可安排的台账（nowMs 固定递进，判 created_at 不被覆盖时才量得准）。
func newTestMeta(t *testing.T) Meta {
	t.Helper()
	var clock int64 = 1000
	return NewSqliteMeta(newTestDB(t), func() int64 { clock += 7; return clock })
}

// seedBase 直接 SQL 铺一行库，供文档行测试挂外键目标（不走 UpsertBase，那条路自己有测试）。
func seedBase(t *testing.T, db *sql.DB) {
	t.Helper()
	if _, err := db.Exec("INSERT INTO knowledge_bases(id,worker_id,name,source_path,status,created_at,updated_at) " +
		"VALUES('kb1','w1','文档库','/docs','ready',5,6)"); err != nil {
		t.Fatalf("铺库行失败: %v", err)
	}
}

func TestMetaBaseRoundTrip(t *testing.T) {
	m := newTestMeta(t)
	ctx := context.Background()

	if b, err := m.GetBase(ctx, "不存在"); err != nil || b != nil {
		t.Errorf("读不存在的库 = (%v,%v)，期望 (nil,nil)：入库流水线靠这个区分「第一次灌」", b, err)
	}
	if b, err := m.GetBase(ctx, ""); err != nil || b != nil {
		t.Errorf("空 id 读取 = (%v,%v)，期望 (nil,nil)：调用方按「未选库」处理", b, err)
	}

	base := &Base{ID: "kb1", WorkerID: "w1", Name: "文档库", SourcePath: `D:\docs`, Status: BaseStatusReady,
		DocCount: 3, ChunkCount: 12, IngestedAt: 777}
	if err := m.UpsertBase(ctx, base); err != nil {
		t.Fatalf("写库行失败: %v", err)
	}
	got, err := m.GetBase(ctx, "kb1")
	if err != nil || got == nil {
		t.Fatalf("读回失败: (%v,%v)", got, err)
	}
	if got.CreatedAt == 0 || got.UpdatedAt == 0 {
		t.Errorf("created_at/updated_at 没被填：%d/%d", got.CreatedAt, got.UpdatedAt)
	}
	if got.SourcePath != `D:\docs` || got.Name != "文档库" || got.DocCount != 3 || got.ChunkCount != 12 ||
		got.IngestedAt != 777 || got.Status != BaseStatusReady {
		t.Errorf("读回与写入不一致：%+v", *got)
	}

	// 第二次写入按主键更新，且 created_at 保持第一次的值（重建库行不该把「什么时候建的」洗掉）。
	first := got.CreatedAt
	base.Name = "改过名"
	base.CreatedAt = 0
	base.UpdatedAt = 0
	if err := m.UpsertBase(ctx, base); err != nil {
		t.Fatalf("更新库行失败: %v", err)
	}
	again, err := m.GetBase(ctx, "kb1")
	if err != nil {
		t.Fatal(err)
	}
	if again.Name != "改过名" {
		t.Errorf("按主键更新没生效，name 仍是 %q", again.Name)
	}
	if again.CreatedAt != first {
		t.Errorf("重复写入把 created_at 从 %d 改成了 %d", first, again.CreatedAt)
	}

	// 空主键是调用方传错参数，必须拒——走 Unavailable() 会被节点翻译成「请启动 Qdrant」。
	if err := m.UpsertBase(ctx, &Base{}); err == nil {
		t.Error("空 id 写库行没被拒")
	}
	if err := m.UpsertBase(ctx, nil); err == nil {
		t.Error("nil 库行写台账没被拒")
	}
	if err := m.DeleteBase(ctx, ""); err == nil {
		t.Error("空 id 删库行没被拒")
	}
	if err := m.UpdateBaseProgress(ctx, "", BaseStatusReady, 1, 1, "", 1); err == nil {
		t.Error("空 id 更新进度没被拒")
	}
}

// TestUpdateBaseProgressKeepsIdentityColumns 是入库流水线那条口径的落点：
// 入库期间只有计数/状态/错误/时间戳在动，name 与 source_path 不能被「开始入库那一刻」的旧值写回
// ——用户可能正在这期间改库名，改了会被下一轮入库静默撤销。
func TestUpdateBaseProgressKeepsIdentityColumns(t *testing.T) {
	m := newTestMeta(t)
	ctx := context.Background()
	if err := m.UpsertBase(ctx, &Base{ID: "kb1", WorkerID: "w1", Name: "旧名", SourcePath: "/docs"}); err != nil {
		t.Fatal(err)
	}
	// 入库中途用户改名。
	if err := m.UpsertBase(ctx, &Base{ID: "kb1", WorkerID: "w1", Name: "新名", SourcePath: "/elsewhere"}); err != nil {
		t.Fatal(err)
	}
	if err := m.UpdateBaseProgress(ctx, "kb1", BaseStatusReady, 9, 40, "部分失败", 5000); err != nil {
		t.Fatal(err)
	}
	got, err := m.GetBase(ctx, "kb1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "新名" || got.SourcePath != "/elsewhere" {
		t.Errorf("进度刷新把身份列写回旧值了：name=%q source_path=%q", got.Name, got.SourcePath)
	}
	if got.Status != BaseStatusReady || got.DocCount != 9 || got.ChunkCount != 40 ||
		got.LastError != "部分失败" || got.IngestedAt != 5000 {
		t.Errorf("进度列没更新：%+v", *got)
	}

	// 空状态回落 empty（不是留空串），worker 侧才不会出现「谁都不像」的状态。
	if err := m.UpdateBaseProgress(ctx, "kb1", "", 0, 0, "", 0); err != nil {
		t.Fatal(err)
	}
	if got, _ := m.GetBase(ctx, "kb1"); got.Status != BaseStatusEmpty {
		t.Errorf("空状态刷新后 status = %q，期望 %q", got.Status, BaseStatusEmpty)
	}
	// 更新不存在的库不报错，但也不该凭空造一行。
	if err := m.UpdateBaseProgress(ctx, "kb-none", BaseStatusReady, 1, 1, "", 1); err != nil {
		t.Errorf("更新不存在的库 = %v", err)
	}
	if n := countRows(t, m, "kb-none"); n != 0 {
		t.Errorf("进度更新凭空造了 %d 行", n)
	}
}

func TestMetaListAndDelete(t *testing.T) {
	m := newTestMeta(t)
	ctx := context.Background()
	// 故意按 z→a→m 的名字写入：ListBases 必须按名字排，节点下拉框的顺序才是稳定的。
	// id 与名字刻意不同序（id 升序给出 zzz,aaa,mmm）：两者同序时去掉 ORDER BY name 也照样绿，
	// 那个夹具证不了排的是哪一列。
	for _, b := range []*Base{
		{ID: "kb-1", WorkerID: "w1", Name: "zzz", SourcePath: "/z"},
		{ID: "kb-2", WorkerID: "w1", Name: "aaa", SourcePath: "/a"},
		{ID: "kb-3", WorkerID: "w1", Name: "mmm", SourcePath: "/m"},
		{ID: "kb-4", WorkerID: "w2", Name: "别人的", SourcePath: "/o"},
	} {
		if err := m.UpsertBase(ctx, b); err != nil {
			t.Fatal(err)
		}
	}
	list, err := m.ListBases(ctx, "w1")
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("列到 %d 个库，期望只属于 w1 的 3 个（%+v）", len(list), namesOf(list))
	}
	if names := namesOf(list); strings.Join(names, ",") != "aaa,mmm,zzz" {
		t.Errorf("ListBases 顺序 = %v，期望按名字升序", names)
	}
	if other, _ := m.ListBases(ctx, "no-such-worker"); len(other) != 0 {
		t.Errorf("未知 worker 列到 %d 行", len(other))
	}

	if err := m.DeleteBase(ctx, "kb-2"); err != nil {
		t.Fatal(err)
	}
	if b, _ := m.GetBase(ctx, "kb-2"); b != nil {
		t.Error("DeleteBase 没删掉库行")
	}
	if b, _ := m.GetBase(ctx, "kb-3"); b == nil {
		t.Error("删一个库把邻居也删了")
	}
}

func TestMetaDocRoundTrip(t *testing.T) {
	m := newTestMeta(t)
	ctx := context.Background()
	seedBase(t, m.(*sqliteMeta).db)

	if err := m.PutDoc(ctx, &Doc{ID: "d1", KBID: "kb1", SourcePath: "/docs/a.md", SourceName: "a.md",
		ContentHash: "h1", ChunkCount: 4, Bytes: 1234, Status: DocStatusOK, IngestedAt: 9}); err != nil {
		t.Fatalf("写文档行失败: %v", err)
	}
	docs, err := m.ListDocs(ctx, "kb1")
	if err != nil {
		t.Fatal(err)
	}
	if len(docs) != 1 {
		t.Fatalf("列到 %d 篇", len(docs))
	}
	d := docs[0]
	if d.ContentHash != "h1" || d.ChunkCount != 4 || d.Bytes != 1234 || d.IngestedAt != 9 ||
		d.Status != DocStatusOK || d.SourceName != "a.md" {
		t.Errorf("文档行读回不对：%+v", *d)
	}
	if d.CreatedAt == 0 {
		t.Error("created_at 没被填")
	}
	// 出厂默认：状态留空按「已入库」落（写入这行本身就意味着切块与嵌入都成功了）。
	if err := m.PutDoc(ctx, &Doc{ID: "d0", KBID: "kb1", SourcePath: "/docs/z.md", ContentHash: "h0"}); err != nil {
		t.Fatal(err)
	}
	all, _ := m.ListDocs(ctx, "kb1")
	if len(all) != 2 {
		t.Fatalf("列到 %d 篇", len(all))
	}
	// 按路径排序：入库扫描给的是稳定序，台账读回也必须稳定，否则「失败的前 8 条」每次不一样。
	if all[0].ID != "d1" || all[1].ID != "d0" {
		t.Errorf("ListDocs 顺序 = %s,%s，期望按 source_path 升序（a.md 在 z.md 前）", all[0].ID, all[1].ID)
	}
	// 再补一篇路径最靠前、写入却最后面的：插入序 (d1,d0,d2) 与路径序 (d2,d1,d0) 不同，
	// 「按路径排序」这一条才有牙（只靠前两篇时，插入序恰好等于路径序，去掉 ORDER BY 也照样绿）。
	if err := m.PutDoc(ctx, &Doc{ID: "d2", KBID: "kb1", SourcePath: "/docs/0.md", ContentHash: "h2"}); err != nil {
		t.Fatal(err)
	}
	if after, _ := m.ListDocs(ctx, "kb1"); len(after) != 3 ||
		namesOfDocs(after) != "d2,d1,d0" {
		t.Errorf("ListDocs 顺序 = %s，期望 d2,d1,d0（按路径而不是按插入序）", namesOfDocs(after))
	}
	first := onlyDoc(t, m, "d0")
	if first.Status != DocStatusOK {
		t.Errorf("状态留空时落成 %q，期望 %q", first.Status, DocStatusOK)
	}

	// 失败态也要写得进、读得出（LastError 是节点输出里那句原因的出处）。
	if err := m.PutDoc(ctx, &Doc{ID: "d1", KBID: "kb1", SourcePath: "/docs/a.md", SourceName: "a.md",
		ContentHash: "h2", ChunkCount: 0, Bytes: 1234, Status: DocStatusError, LastError: "解析失败"}); err != nil {
		t.Fatal(err)
	}
	again := onlyDoc(t, m, "d1")
	if again.Status != DocStatusError || again.LastError != "解析失败" {
		t.Errorf("失败态没落住：%+v", *again)
	}
	// 错误清零：重灌成功后必须看得见「已经没有错误了」，而不是留着上一次的旧原因。
	if err := m.PutDoc(ctx, &Doc{ID: "d1", KBID: "kb1", SourcePath: "/docs/a.md", SourceName: "a.md",
		ContentHash: "h3", ChunkCount: 2, Status: DocStatusOK}); err != nil {
		t.Fatal(err)
	}
	cleared := onlyDoc(t, m, "d1")
	if cleared.LastError != "" {
		t.Errorf("重灌成功后 last_error 仍是 %q", cleared.LastError)
	}

	if err := m.PutDoc(ctx, &Doc{}); err == nil {
		t.Error("空 id 写文档行没被拒")
	}
	if err := m.PutDoc(ctx, nil); err == nil {
		t.Error("nil 文档行没被拒")
	}
	if err := m.DeleteDoc(ctx, ""); err == nil {
		t.Error("空 id 删文档行没被拒")
	}
	if err := m.DeleteDoc(ctx, "d0"); err != nil {
		t.Fatal(err)
	}
	if docs, err := m.ListDocs(ctx, "kb1"); err != nil {
		t.Fatal(err)
	} else {
		for _, d := range docs {
			if d.ID == "d0" {
				t.Error("DeleteDoc 没删掉")
			}
		}
	}
	// 别的库读不到这篇（ListDocs 的 kb_id 过滤是台账唯一的隔离边界）。
	if other, _ := m.ListDocs(ctx, "kb-other"); len(other) != 0 {
		t.Errorf("另一个库列到 %d 篇", len(other))
	}
}

// TestSqliteMetaListDocsPaged 分页与过滤：LIMIT/OFFSET 与 COUNT 同 WHERE，
// 过滤条件走 source_name LIKE，缺省 limit 回落 8。
func TestSqliteMetaListDocsPaged(t *testing.T) {
	m := newTestMeta(t)
	ctx := context.Background()
	seedBase(t, m.(*sqliteMeta).db)
	for i, name := range []string{"a.md", "b.md", "c.md", "img.png", "img2.png"} {
		id := fmt.Sprintf("d%d", i)
		if err := m.PutDoc(ctx, &Doc{ID: id, KBID: "kb1", SourcePath: "/docs/" + name, SourceName: name, ContentHash: id}); err != nil {
			t.Fatalf("写 %s 失败: %v", name, err)
		}
	}
	// page=1, size=2，总数 5，取前 2（按路径 a,b）。
	page, total, err := m.ListDocsPaged(ctx, "kb1", 0, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if total != 5 {
		t.Errorf("total=5 期望，实得 %d", total)
	}
	if len(page) != 2 || page[0].SourceName != "a.md" || page[1].SourceName != "b.md" {
		t.Errorf("page1 应是 a,b：%v", namesOfDocs(page))
	}
	// page=2 size=2 -> c,img.png。
	page, total, err = m.ListDocsPaged(ctx, "kb1", 2, 2, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 2 || page[0].SourceName != "c.md" || page[1].SourceName != "img.png" {
		t.Errorf("page2 应是 c.md,img.png：%v", namesOfDocs(page))
	}
	// 过滤 png，总数 2，offset=0 size=10 应全取回且按路径 img.png,img2.png。
	page, total, err = m.ListDocsPaged(ctx, "kb1", 0, 10, "png")
	if err != nil {
		t.Fatal(err)
	}
	if total != 2 || len(page) != 2 {
		t.Errorf("png 过滤 total=2 len=2 期望，实得 total=%d len=%d", total, len(page))
	}
	// limit<=0 回落 8，仍受 offset 限制。
	page, total, err = m.ListDocsPaged(ctx, "kb1", 0, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(page) != 5 {
		t.Errorf("limit=0 应回落 8 并取回 5 条，实得 %d", len(page))
	}
}

// TestSqliteMetaDefaultClock 判 nowMs 传 nil 时回落毫秒 epoch：
// 库里时间戳是「毫秒」这一货币，落成秒的话前端算出来的入库时间会停在 1970。
func TestSqliteMetaDefaultClock(t *testing.T) {
	m := NewSqliteMeta(newTestDB(t), nil)
	ctx := context.Background()
	before := time.Now().UnixMilli()
	if err := m.UpsertBase(ctx, &Base{ID: "kb1", WorkerID: "w1", Name: "n", SourcePath: "/docs"}); err != nil {
		t.Fatal(err)
	}
	b, err := m.GetBase(ctx, "kb1")
	if err != nil {
		t.Fatal(err)
	}
	after := time.Now().UnixMilli()
	if b.CreatedAt < before || b.CreatedAt > after {
		t.Errorf("created_at = %d，不在 [%d,%d] 这段毫秒区间内（落成秒级就会红在这里）", b.CreatedAt, before, after)
	}
	if b.Status != BaseStatusEmpty {
		t.Errorf("新建库状态 = %q，期望 %q", b.Status, BaseStatusEmpty)
	}
}

// TestScanBaseToleratesNullError 判 last_error 是可空列：读 NULL 不能整行扫失败，
// 否则任何一次没写过错误原因的入库都会让列表接口报错。
func TestScanBaseToleratesNullError(t *testing.T) {
	db := newTestDB(t)
	if _, err := db.Exec("INSERT INTO knowledge_bases(id,worker_id,name,source_path,status,doc_count,chunk_count," +
		"ingested_at,created_at,updated_at) VALUES('kb1','w1','n','/d','ready',0,0,1,1,1)"); err != nil {
		t.Fatalf("直插一行 last_error 为 NULL 的库失败: %v", err)
	}
	m := NewSqliteMeta(db, nil)
	b, err := m.GetBase(context.Background(), "kb1")
	if err != nil {
		t.Fatalf("读 last_error 为 NULL 的行失败: %v", err)
	}
	if b.LastError != "" {
		t.Errorf("NULL 读成了 %q，期望空串", b.LastError)
	}
	if _, err := db.Exec("INSERT INTO knowledge_docs(id,kb_id,source_path,content_hash,status,created_at,updated_at) " +
		"VALUES('d1','kb1','/d/a.md','h','ok',1,1)"); err != nil {
		t.Fatal(err)
	}
	docs, err := m.ListDocs(context.Background(), "kb1")
	if err != nil {
		t.Fatalf("读 last_error 为 NULL 的文档行失败: %v", err)
	}
	if len(docs) != 1 || docs[0].LastError != "" || docs[0].Bytes != 0 {
		t.Errorf("文档行读回不对：%+v", docs)
	}
}

// TestScanBaseMapsEmptyStatusToDeclaredDefault 判读侧那层兜底：状态列是 NOT NULL DEFAULT 'ready'，
// 空串照样写得进去（” 不是 NULL）。绕过 DAO 直插的旧行、或将来别处写的那一行，读出来必须是
// 声明过的那个状态码而不是空串——否则 worker 侧会出现一个「谁都不像」的状态，前端只能显示空白。
func TestScanBaseMapsEmptyStatusToDeclaredDefault(t *testing.T) {
	db := newTestDB(t)
	if _, err := db.Exec("INSERT INTO knowledge_bases(id,worker_id,name,source_path,status,created_at,updated_at) " +
		"VALUES('kb1','w1','n','/d','',1,1)"); err != nil {
		t.Fatal(err)
	}
	b, err := NewSqliteMeta(db, nil).GetBase(context.Background(), "kb1")
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != BaseStatusEmpty {
		t.Errorf("空状态读成了 %q，期望回落 %q", b.Status, BaseStatusEmpty)
	}
}

// namesOfDocs 把台账读回的篇序拼成一句，供顺序断言打印人话。
func namesOfDocs(docs []*Doc) string {
	ids := make([]string, 0, len(docs))
	for _, d := range docs {
		ids = append(ids, d.ID)
	}
	return strings.Join(ids, ",")
}

// onlyDoc 按 id 取回那一篇；读不到就直接红——读不到正是被测语义出了问题，不该让调用方带着 nil 往下跑。
func onlyDoc(t *testing.T, m Meta, id string) *Doc {
	t.Helper()
	docs, err := m.ListDocs(context.Background(), "kb1")
	if err != nil {
		t.Fatalf("列文档失败: %v", err)
	}
	for _, d := range docs {
		if d.ID == id {
			return d
		}
	}
	t.Fatalf("台账里读不到 %s（共 %d 篇）", id, len(docs))
	return nil
}

func countRows(t *testing.T, m Meta, kbID string) int {
	t.Helper()
	sm, ok := m.(*sqliteMeta)
	if !ok {
		t.Fatalf("替身台账 %T 没有库可数", m)
	}
	var n int
	if err := sm.db.QueryRow("SELECT COUNT(*) FROM knowledge_bases WHERE id=?", kbID).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func namesOf(bases []*Base) []string {
	out := make([]string, 0, len(bases))
	for _, b := range bases {
		out = append(out, b.Name)
	}
	return out
}
