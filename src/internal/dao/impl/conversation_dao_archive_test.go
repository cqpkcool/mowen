package impl

import (
	"database/sql"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// 副仓（context_archives）的资源治理三件套：唯一约束、撞号重试取号、按 seq 淘汰连续头部。
//
// 这一族测试钉的不是「能不能删」，而是**判据先于清理**这条顺序：
// 上层（agent/impl.loadArchive）只敢靠 (minSeq, maxSeq, 行数) 三个读数判断增量，
// 前提是同号不会有两行、且被清掉的只能是头部前缀。下面每一条都在钉其中一个前提。

// newArchiveTestStore 带一条 worker + session 父行的临时库，返回库句柄与路径（路径供二次打开用）。
func newArchiveTestStore(t *testing.T) (*DataStore, string) {
	t.Helper()
	path := t.TempDir() + "/arch.db"
	ds, err := NewDataStore(path)
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = ds.Close() })
	if e := ds.Exec(func(db *sql.DB) error {
		if _, err := db.Exec("INSERT INTO workers(id,name,created_at,updated_at) VALUES(?,?,?,?)", "w-a", "a", 1, 1); err != nil {
			return err
		}
		_, err := db.Exec(
			"INSERT INTO worker_sessions(id,worker_id,title,mode,status,message_count,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)",
			"s-a", "w-a", "t", "agent", "active", 0, 1, 1)
		return err
	}); e != nil {
		t.Fatalf("播种父行失败: %v", e)
	}
	return ds, path
}

func archiveRowFor(sid, content string) *services.ContextArchiveRow {
	return &services.ContextArchiveRow{
		SessionID: sid, Kind: services.ArchiveKindTool, ToolName: "run_terminal_cmd",
		Content: content, Size: len([]rune(content)),
	}
}

// TestArchiveUniqueIndexExists 声明 == 实态：新建库里 (session_id, seq) 必须是**唯一**索引，
// 且重复号真的插不进去。
//
// 为什么单独钉「UNIQUE」这个词：历史形状是一个同族的非唯一索引，它能加速、也长得一样，
// 面板与查询全都不会报——只有 sqlite_master 里那句 CREATE UNIQUE 能区分。
// 更阴的一种失效是「只把 CREATE INDEX 改成 CREATE UNIQUE INDEX、索引名不变」：
// 存量库上 IF NOT EXISTS 命中旧名字直接跳过，约束看起来已声明、实则从未生效。
func TestArchiveUniqueIndexExists(t *testing.T) {
	ds, _ := newArchiveTestStore(t)

	var sqlText string
	if err := ds.DB().QueryRow(
		"SELECT sql FROM sqlite_master WHERE type='index' AND tbl_name='context_archives' AND name NOT LIKE 'sqlite_%'").
		Scan(&sqlText); err != nil {
		t.Fatalf("读副仓索引失败: %v", err)
	}
	if !strings.Contains(strings.ToUpper(sqlText), "UNIQUE") {
		t.Fatalf("副仓 (session_id, seq) 索引不是唯一索引: %s", sqlText)
	}
	// 这个会话表上只该有那一条唯一索引：历史那个同族的非唯一索引若还并存，
	// 说明改名没落到存量库上（migrateV5 的白名单外即删漏了它）。
	var idxCount int
	if err := ds.DB().QueryRow(
		"SELECT COUNT(*) FROM sqlite_master WHERE type='index' AND tbl_name='context_archives' AND name NOT LIKE 'sqlite_%'").
		Scan(&idxCount); err != nil {
		t.Fatal(err)
	}
	if idxCount != 1 {
		t.Fatalf("副仓上有 %d 条显式索引，期望只有那条唯一索引", idxCount)
	}

	conv := NewConversationDao(ds)
	for i := 0; i < 3; i++ {
		conv.AppendArchive(archiveRowFor("s-a", "第"+strings.Repeat("x", i)+"条"))
	}
	// 绕过 DAO 直接撞号：必须被拒（这条断言的是**约束在位**，不是 DAO 的行为）
	if _, err := ds.DB().Exec(
		"INSERT INTO context_archives(id,session_id,seq,kind,content,size,created_at) VALUES(?,?,?,?,?,?,?)",
		"dup-id", "s-a", 2, "tool", "撞号行", 3, 1); err == nil {
		t.Fatal("重复 (session_id, seq) 插进去了：唯一约束不存在或被删掉了")
	} else if !strings.Contains(strings.ToLower(err.Error()), "unique constraint failed") {
		t.Fatalf("撞号报错形态不对（期望唯一约束，实际）：%v", err)
	}
}

// TestAppendArchiveRetriesOnSeqClash 撞号必须重新取号，不许静默丢行。
//
// 夹具刻意用**显式 seq** 制造冲突（真·跨进程并发在单测里不可复现，而这条错误路径完全可以）：
// DAO 尊重调用方给的 seq，所以给一个已被占用的号就是让它在唯一索引上撞一次。
// 判据是三条同时成立：库里行数 +1（没丢）、新行落在 MAX+1（重取了号）、同号只有一行（唯一性没被绕开）。
func TestAppendArchiveRetriesOnSeqClash(t *testing.T) {
	ds, _ := newArchiveTestStore(t)
	conv := NewConversationDao(ds)

	first := archiveRowFor("s-a", "第一条原文")
	second := archiveRowFor("s-a", "第二条原文")
	conv.AppendArchive(first)
	conv.AppendArchive(second)
	if first.Seq != 1 || second.Seq != 2 {
		t.Fatalf("正常取号应为 1、2，实际 %d、%d", first.Seq, second.Seq)
	}

	clash := archiveRowFor("s-a", "撞号那条：内容必须还在库里")
	clash.Seq = 2 // 已被占用 → 唯一索引上撞一次 → 重新取号
	conv.AppendArchive(clash)

	if clash.Seq != 3 {
		t.Fatalf("撞号后没重新取号，实际 seq=%d", clash.Seq)
	}
	rows, err := conv.ListArchive("s-a", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 {
		t.Fatalf("撞号那条被静默吞掉了：库内应有 3 行，实际 %d", len(rows))
	}
	seen := map[int]string{}
	for _, r := range rows {
		if _, dup := seen[r.Seq]; dup {
			t.Fatalf("seq=%d 出现了两行，唯一性没起作用", r.Seq)
		}
		seen[r.Seq] = r.Content
	}
	if seen[3] != "撞号那条：内容必须还在库里" {
		t.Fatalf("重编号后内容错位，实际 seq3=%q", seen[3])
	}
	// ArchiveStat 的三个读数必须跟着变（上层的增量判据读的就是它们）
	mn, mx, cnt := mustStat(t, conv, "s-a")
	if mn != 1 || mx != 3 || cnt != 3 {
		t.Fatalf("ArchiveStat=(%d,%d,%d)，期望 (1,3,3)", mn, mx, cnt)
	}
}

// mustStat 把读数错误当场判死：本文件的用例都在真库上跑，这里的 err 非空就是缺陷，
// 不该被当成「副仓为空」那组 (0,0,0) 混进断言里。
func mustStat(t *testing.T, conv *ConversationDao, sid string) (int, int, int) {
	t.Helper()
	mn, mx, cnt, err := conv.ArchiveStat(sid)
	if err != nil {
		t.Fatalf("ArchiveStat(%s) 取数失败：%v", sid, err)
	}
	return mn, mx, cnt
}

// TestPruneArchiveBeforeEvictsContiguousHead 淘汰只能是「从旧到新的一段连续前缀」。
//
// cut<=1 一律不动手：seq 从 1 起，那个值意味着全清；把原文一次性蒸发只应该来自会话被删除，
// 不该来自配额。这一条同时是「上层判据成立」的前提——跳过中间某行，缓存里就会留下一个
// 已经消失的 seq，而它唯一的补救是每轮整档重读。
func TestPruneArchiveBeforeEvictsContiguousHead(t *testing.T) {
	ds, _ := newArchiveTestStore(t)
	conv := NewConversationDao(ds)
	for i := 1; i <= 5; i++ {
		conv.AppendArchive(archiveRowFor("s-a", "第"+string(rune('A'+i))+"条"))
	}

	// cut<=1 一律不动手，而且**动手了会删掉什么**要说清楚：seq 列允许 0（DEFAULT 0，
	// DAO 之外的写入者留下的），那种行在 `seq<1` 这一刀下会一起蒸发。
	// 所以这里绕开 DAO 直接种一行 seq=0，把「cut<=1 是道闸、不是摆设」钉成可观测的断言。
	if _, err := ds.DB().Exec(
		"INSERT INTO context_archives(id,session_id,seq,kind,content,size,created_at) VALUES(?,?,?,?,?,?,?)",
		"zero-seq", "s-a", 0, "tool", "历史遗留的 0 号行", 8, 1); err != nil {
		t.Fatal(err)
	}
	for _, cut := range []int{0, 1, -5} {
		n, err := conv.PruneArchiveBefore("s-a", cut)
		if err != nil || n != 0 {
			t.Fatalf("cut=%d 应为零操作，实际删 %d 行 err=%v", cut, n, err)
		}
	}
	if mn, mx, cnt := mustStat(t, conv, "s-a"); mn != 0 || mx != 5 || cnt != 6 {
		t.Fatalf("cut<=1 那几刀动了库：ArchiveStat=(%d,%d,%d)，期望 (0,5,6)", mn, mx, cnt)
	}

	n, err := conv.PruneArchiveBefore("s-a", 4) // 删 seq 0、1、2、3 四条
	if err != nil || n != 4 {
		t.Fatalf("cut=4 应删 4 行（含那行 0 号），实际删 %d 行 err=%v", n, err)
	}
	rows, err := conv.ListArchive("s-a", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Seq != 4 || rows[1].Seq != 5 {
		t.Fatalf("剩下的必须是尾部那两条，实际 %d 行", len(rows))
	}
	if mn, mx, cnt := mustStat(t, conv, "s-a"); mn != 4 || mx != 5 || cnt != 2 {
		t.Fatalf("淘汰后读数应为 (4,5,2)，实际 (%d,%d,%d)", mn, mx, cnt)
	}
	// 二次执行同一刀：零操作（配额淘汰是按次数触发的，幂等才敢挂在写入路径上）
	if n2, err2 := conv.PruneArchiveBefore("s-a", 4); err2 != nil || n2 != 0 {
		t.Fatalf("重复淘汰应为零操作，实际删 %d 行 err=%v", n2, err2)
	}
	// 空会话 / 不存在的会话：不报错、不动别的会话
	if n3, err3 := conv.PruneArchiveBefore("s-nope", 9); err3 != nil || n3 != 0 {
		t.Fatalf("未知会话应零操作，实际删 %d 行 err=%v", n3, err3)
	}
}

// TestMigrateV15RenumbersDuplicateSeq 存量库的重复 seq：重编号 → 唯一索引建得出来 → 一行不少。
//
// 造夹具用的是「先把唯一索引摘掉、再插重复号」，这正是 v15 之前库的真实形状。
// 判据分三层，缺一层都会有假绿：
//   ① 二次打开不报错（否则 ensureSchema 的 CREATE UNIQUE 会让整个库打不开）；
//   ② 行数与内容一字不减（这张表的存在理由就是无损）；
//   ③ 重编号后 seq 稠密且单调（上层拿 seq 跨度当条数用，靠的就是这个）。
func TestMigrateV15RenumbersDuplicateSeq(t *testing.T) {
	ds, path := newArchiveTestStore(t)
	legacy := []struct {
		id, content string
		seq, at     int
	}{
		{"L1", "第一条（撞号）", 0, 10},
		{"L2", "第二条（撞号）", 0, 20},
		{"L3", "第三条", 2, 30},
		{"L4", "第四条（撞号）", 0, 40},
	}
	if err := ds.Exec(func(db *sql.DB) error {
		if _, e := db.Exec("DROP INDEX IF EXISTS uq_context_archives_session_id_seq"); e != nil {
			return e
		}
		for _, l := range legacy {
			if _, e := db.Exec(
				"INSERT INTO context_archives(id,session_id,seq,kind,content,size,created_at) VALUES(?,?,?,?,?,?,?)",
				l.id, "s-a", l.seq, "tool", l.content, len([]rune(l.content)), l.at); e != nil {
				return e
			}
		}
		return nil
	}); err != nil {
		t.Fatalf("造存量重复失败: %v", err)
	}
	if _, err := ds.DB().Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	ds.Close()

	reopened, err := NewDataStore(path)
	if err != nil {
		t.Fatalf("带重复 seq 的存量库打不开了（唯一索引建不出来）: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })

	conv := NewConversationDao(reopened)
	rows, err := conv.ListArchive("s-a", 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != len(legacy) {
		t.Fatalf("重编号把行删掉了：应有 %d 行，实际 %d", len(legacy), len(rows))
	}
	contents := map[string]bool{}
	for i, r := range rows {
		if r.Seq != i+1 {
			t.Fatalf("重编号后 seq 不稠密：第 %d 行 seq=%d", i+1, r.Seq)
		}
		contents[r.Content] = true
	}
	for _, l := range legacy {
		if !contents[l.content] {
			t.Fatalf("原文丢失：%s", l.content)
		}
	}
	// created_at 序必须保住：L4 在最晚，重编号后它仍在尾部
	if rows[len(rows)-1].Content != "第四条（撞号）" {
		t.Fatalf("重编号打乱了时间序，尾条变成 %q", rows[len(rows)-1].Content)
	}
	// 唯一索引此刻必须已经建出来
	var sqlText string
	if err := reopened.DB().QueryRow(
		"SELECT sql FROM sqlite_master WHERE type='index' AND name='uq_context_archives_session_id_seq'").
		Scan(&sqlText); err != nil {
		t.Fatalf("迁移后唯一索引没建出来: %v", err)
	}
	if !strings.Contains(strings.ToUpper(sqlText), "UNIQUE") {
		t.Fatalf("索引不是唯一的: %s", sqlText)
	}

	// 幂等：三次打开不再改动任何一行
	before := contentsOf(t, reopened, "s-a")
	again, err := NewDataStore(path)
	if err != nil {
		t.Fatalf("二次打开失败: %v", err)
	}
	defer again.Close()
	if got := contentsOf(t, again, "s-a"); got != before {
		t.Fatalf("二次打开改变了副仓内容：\n首次=%s\n二次=%s", before, got)
	}
}

// contentsOf 把某会话的副仓读成一段可比对的文本（seq|content 逐行）。
func contentsOf(t *testing.T, ds *DataStore, sessionID string) string {
	t.Helper()
	rows, err := NewConversationDao(ds).ListArchive(sessionID, 0)
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for _, r := range rows {
		b.WriteString(strconv.Itoa(r.Seq) + "|" + r.Content + "\n")
	}
	return b.String()
}

// TestDropArchiveSessionDropsOnlyThatSession 按会话整清副仓：只动那一个会话、报得出删了几行、
// 且对空会话是幂等的（0 行 + 无错误）。
//
// 为什么单独要这一支而不是复用 ClearSession：ClearSession 连 messages / 用量行一起清，
// 那是「原地清空会话」的口径；「删除会话」这一侧目前只清副仓（messages 的归属还没裁定，
// 见 docs/memory-system-analysis.md 第十四节 D-9），把两者混在一支里就等于替别人做了那个决定。
//
// 「只动那一个会话」这条判据看着像废话，但它是本条唯一有后果的形状：
// 少写一个 `WHERE session_id=?` 就是全库副仓蒸发，而那在单会话测试里永远看不出来。
func TestDropArchiveSessionDropsOnlyThatSession(t *testing.T) {
	ds, _ := newArchiveTestStore(t)
	d := NewConversationDao(ds)

	// 第二个会话的父行（外键要求），用来证明「按会话删」真的按会话。
	if e := ds.Exec(func(db *sql.DB) error {
		_, err := db.Exec(
			"INSERT INTO worker_sessions(id,worker_id,title,mode,status,message_count,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?)",
			"s-b", "w-a", "t", "agent", "active", 0, 1, 1)
		return err
	}); e != nil {
		t.Fatalf("播种第二个会话父行失败: %v", e)
	}

	d.AppendArchive(archiveRowFor("s-a", "甲会话第一条"))
	d.AppendArchive(archiveRowFor("s-a", "甲会话第二条"))
	d.AppendArchive(archiveRowFor("s-b", "乙会话第一条"))

	n, err := d.DropArchiveSession("s-a")
	if err != nil {
		t.Fatalf("按会话清副仓失败: %v", err)
	}
	if n != 2 {
		t.Fatalf("应报删掉 2 行，got %d", n)
	}
	if rows := contentsOf(t, ds, "s-a"); rows != "" {
		t.Fatalf("甲会话副仓没清干净：%s", rows)
	}
	if rows := contentsOf(t, ds, "s-b"); strings.Count(rows, "\n") != 1 {
		t.Fatalf("乙会话副仓被误删：%s", rows)
	}

	// 幂等：再清一次不报错、也不动别人。
	if n2, e2 := d.DropArchiveSession("s-a"); e2 != nil || n2 != 0 {
		t.Fatalf("二次清应为 (0,nil)，got (%d,%v)", n2, e2)
	}
	if rows := contentsOf(t, ds, "s-b"); strings.Count(rows, "\n") != 1 {
		t.Fatalf("二次清理动到了别人：%s", rows)
	}
	// 空 sessionID 一律不动手：那等价于「全表 DELETE」，不能由一个缺失的参数触发。
	if n3, e3 := d.DropArchiveSession(""); e3 != nil || n3 != 0 {
		t.Fatalf("空会话 id 必须不动手，got (%d,%v)", n3, e3)
	}
	if got := archiveSeqs(t, d, "s-b"); len(got) != 1 {
		t.Fatalf("空会话 id 那次动到了别人：%v", got)
	}
}

// TestDropArchiveSessionSqlShape 把这一支的两条「行为上抓不到」的形状钉成静态判据。
//
// 为什么只能静态判：删掉 `if sessionID == "" { return 0, nil }` 之后，那次调用变成
// `DELETE FROM context_archives WHERE session_id=''`——一行都删不着，与有守卫时**行为全等**，
// 台账格 D2 实测照绿。空转的守卫不该留（阶段 2 就删过一条 A10），但这条不一样：
// 它挡的是「参数缺失时把整支 SQL 变成无条件删除」的那次**未来改写**（把 WHERE 挪进 if 里、
// 或改用可选条件），那一步一旦落下就是全库副仓蒸发，而当时没有任何用例能提前响。
// 所以按形状钉，并在这条注释里写清「它为什么不可能被运行期判据抓到」——否则下一个人会当它是冗余删掉。
func TestDropArchiveSessionSqlShape(t *testing.T) {
	raw, err := os.ReadFile("conversation_dao_archive.go")
	if err != nil {
		t.Fatalf("读源码失败：%v", err)
	}
	src := strings.ReplaceAll(string(raw), "\r\n", "\n")
	i := strings.Index(src, "func (d *ConversationDao) DropArchiveSession(")
	if i < 0 {
		t.Fatal("源码里找不到 DropArchiveSession：本判据的定位需要更新")
	}
	rest := src[i:]
	// 切段必须真的切到函数结尾。少了这道判定，切片会一路吃到文件末尾，而紧邻其后的
	// PruneArchiveBefore 里有 `DELETE FROM context_archives WHERE session_id=?` 同前缀的 SQL，
	// 下面那条形状判据就会被**别的那一支**替它过关（阶段 3 的 N15 是同一类失效）。
	j := strings.Index(rest, "\n}\n")
	if j < 0 {
		t.Fatal("定位不到 DropArchiveSession 的函数体结尾：本判据的切片会连后面的函数一起吃进来")
	}
	body := rest[:j]
	if !strings.Contains(body, `if sessionID == "" {`) {
		t.Fatalf("空会话 id 的守卫不见了：\n%s", body)
	}
	// 钉到「右引号 + 参数表」为止：`WHERE session_id=?` 这个前缀在下一支 PruneArchiveBefore
	// 里也出现（它多一个 `AND seq<?`），只钉前缀等于把两支 SQL 混为一谈。
	if !strings.Contains(body, `db.Exec("DELETE FROM context_archives WHERE session_id=?", sessionID)`) {
		t.Fatalf("删除语句不再是「按会话 + 参数化到 sessionID 为止」这一形状：\n%s", body)
	}
}

// archiveSeqs 按会话读出副仓的 seq 列表（长度即行数，内容另有测试盯）。
func archiveSeqs(t *testing.T, d *ConversationDao, sid string) []int {
	t.Helper()
	rows, err := d.ListArchive(sid, 0)
	if err != nil {
		t.Fatalf("读 %s 副仓失败: %v", sid, err)
	}
	out := make([]int, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Seq)
	}
	return out
}
