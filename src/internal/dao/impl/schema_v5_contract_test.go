package impl

import (
	"database/sql"
	"fmt"
	"os"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/embed"
)

// 本文件锁住 DB 规范 v5 的两条不变量：
//
//	① 声明 == 实态：schema-unified.sql 声明的表 / 索引，与新建库 sqlite_master 里实际存在的，一字不差。
//	② 迁移 == 声明：把「v5 之前的真实库结构」（testdata/pre_v5_live.sql，从线上 worker.db 导出）
//	   就地迁移后，其结构与新建库完全一致，且原有数据一行不少。
//
// ①防的是「改了 .sql 忘了改代码 / 反之」；②防的是「改名清单漏了一项」——漏任何一个
// 表名 / 列名，迁移库里就会缺列或多出旧列，与新建库对不上，测试立刻红。

// preV5DDLFixture 真实线上库（schema v4 时代）的完整结构快照：30 张表 + 50 条显式索引。
// 它是外部事实，不由改名清单反推，因此改名清单不全时测试必然失败。
const preV5DDLFixture = "testdata/pre_v5_live.sql"

// schemaSnap 一份库结构快照，只取可比对的部分。
//
// 有意排除：列的默认值与顺序。默认值（如 model_configs.timeout_ms 的历史 120000）不影响任何读写
// ——每张表的 INSERT 都显式列出全部列；列顺序在 ALTER ADD COLUMN 追加时天然与声明不同（如 role_presets）。
// 二者都比进来只会制造假阳性，掩盖真问题。
type schemaSnap struct {
	tables  []string
	cols    map[string][]string // 表 → 该表列签名集合（排序后）
	indexes []string
}

func snapshotDB(t *testing.T, db *sql.DB) schemaSnap {
	t.Helper()
	snap := schemaSnap{cols: map[string][]string{}}
	names, err := db.Query("SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%' ORDER BY name")
	if err != nil {
		t.Fatalf("列表失败: %v", err)
	}
	for names.Next() {
		var n string
		if err := names.Scan(&n); err != nil {
			t.Fatalf("扫描表名失败: %v", err)
		}
		snap.tables = append(snap.tables, n)
	}
	names.Close()

	for _, tbl := range snap.tables {
		rows, err := db.Query("SELECT name, type, \"notnull\", pk FROM pragma_table_info('" + tbl + "')")
		if err != nil {
			t.Fatalf("读 %s 列信息失败: %v", tbl, err)
		}
		var cols []string
		for rows.Next() {
			var name, typ string
			var notnull, pk int
			if err := rows.Scan(&name, &typ, &notnull, &pk); err != nil {
				t.Fatalf("扫描 %s 列失败: %v", tbl, err)
			}
			cols = append(cols, fmt.Sprintf("%s|%s|nn=%d|pk=%d", name, strings.ToUpper(typ), notnull, pk))
		}
		rows.Close()
		sort.Strings(cols)
		snap.cols[tbl] = cols
	}

	idxRows, err := db.Query("SELECT name FROM sqlite_master WHERE type='index' AND sql IS NOT NULL AND name NOT LIKE 'sqlite_%' ORDER BY name")
	if err != nil {
		t.Fatalf("读索引失败: %v", err)
	}
	for idxRows.Next() {
		var n string
		if err := idxRows.Scan(&n); err != nil {
			t.Fatalf("扫描索引名失败: %v", err)
		}
		snap.indexes = append(snap.indexes, n)
	}
	idxRows.Close()
	return snap
}

// declaredNames 从 .sql 声明里抽出表名与索引名（与 ensureSchema 走同一个 splitStatements，口径一致）。
//
// 索引那条正则必须同时吃 CREATE INDEX 和 CREATE UNIQUE INDEX：漏掉 UNIQUE 会让镜像核对
// 以为「.sql 没声明这个索引」，而 migrateV5 是按 v5IndexSet 白名单外即删的——
// 那个唯一索引会在每次启动时被自己人删掉，永不生效。
func declaredNames(t *testing.T) (tables, indexes []string) {
	t.Helper()
	reTable := regexp.MustCompile(`^CREATE TABLE IF NOT EXISTS (\w+)`)
	reIndex := regexp.MustCompile(`^CREATE (?:UNIQUE )?INDEX IF NOT EXISTS (\w+)`)
	for _, stmt := range splitStatements(embed.SchemaSQL) {
		if m := reTable.FindStringSubmatch(stmt); m != nil {
			tables = append(tables, m[1])
			continue
		}
		if m := reIndex.FindStringSubmatch(stmt); m != nil {
			indexes = append(indexes, m[1])
		}
	}
	sort.Strings(tables)
	sort.Strings(indexes)
	return
}

func diffStrings(want, got []string) (missing, extra []string) {
	in := map[string]bool{}
	for _, s := range got {
		in[s] = true
	}
	for _, s := range want {
		if !in[s] {
			missing = append(missing, s)
		}
	}
	seen := map[string]bool{}
	for _, s := range want {
		seen[s] = true
	}
	for _, s := range got {
		if !seen[s] {
			extra = append(extra, s)
		}
	}
	return
}

// TestSchemaV5_DeclarationMatchesFreshDB ①：新建库的表 / 索引必须与 .sql 声明严格一致，
// 且 v5IndexSet（migrate_v5 删索引的白名单镜像）必须与声明的索引同名同集合。
func TestSchemaV5_DeclarationMatchesFreshDB(t *testing.T) {
	ds, err := NewDataStore(t.TempDir() + "/fresh.db")
	if err != nil {
		t.Fatalf("新建库失败: %v", err)
	}
	defer ds.Close()

	declTables, declIndexes := declaredNames(t)
	snap := snapshotDB(t, ds.DB())

	if missing, extra := diffStrings(declTables, snap.tables); len(missing)+len(extra) > 0 {
		t.Fatalf("表与声明不一致 缺=%v 多=%v", missing, extra)
	}
	if missing, extra := diffStrings(declIndexes, snap.indexes); len(missing)+len(extra) > 0 {
		t.Fatalf("索引与声明不一致 缺=%v 多=%v", missing, extra)
	}

	// v5IndexSet 镜像核对：漏一项 → 该索引每次启动都被 migrateV5 删掉，永不生效。
	mirror := make([]string, 0, len(v5IndexSet))
	for n := range v5IndexSet {
		mirror = append(mirror, n)
	}
	sort.Strings(mirror)
	if !reflect.DeepEqual(mirror, declIndexes) {
		if missing, extra := diffStrings(declIndexes, mirror); len(missing)+len(extra) > 0 {
			t.Fatalf("v5IndexSet 与 .sql 索引声明不一致 镜像缺=%v 镜像多=%v", missing, extra)
		}
	}

	// 声明 == 实态还要求：历史上只靠迁移补的列，如今必须由 .sql 直接建出来。
	for _, tc := range []struct{ table, col string }{
		{"workers", "config_json"}, {"workers", "user_memory"}, {"workers", "client_config"},
		{"messages", "reasoning"}, {"messages", "images_json"}, {"messages", "attachments_json"},
		{"chat_events", "round"}, {"tasks", "root_task_id"}, {"tasks", "source_name"},
		// v26：随任务走的附件。请求在 claim 之后由任务行重建，这一列漏在声明外就只剩补列迁移能拿到，
		// 新库里 INSERT 的 17 个占位符直接报「no such column」。
		{"tasks", "attachments_json"},
		{"agentloop_node_runs", "response_json"},
		{"agentloop_runs", "task_id"}, {"round_traces", "submitted_tools"},
		// v11：逐轮的压缩读数。它同时靠 migrate 补列（老库升级），所以「声明能建出来」这一条
		// 必须钉住——否则老库有新列而新库没有，逐轮追踪会在两种库上给出两种形状。
		{"round_traces", "compaction_json"},
		// v13 同理：角色预设的默认工具白名单。声明漏了就只会靠补列迁移拿到，
		// 新库里那一列不存在，Create 的 9 个占位符直接报「no such column」。
		{"role_presets", "default_tools"},
	} {
		if !ds.hasColumn(tc.table, tc.col) {
			t.Errorf("声明缺列 %s.%s（新库建不出来，只能靠迁移补 = 声明与实态不一致）", tc.table, tc.col)
		}
	}

	// 冗余表必须彻底不存在（零消费方，见 DB 规范 v5 / 团队模块 v6 删除）。
	for _, gone := range []string{"sampling", "team_runs", "team_run_items", "studio_review_artifacts",
		"teams", "team_members",
		// v12 删的两张无人读写表：todos 从来没有读者，compression_snapshots 在 v9 接管后退役。
		"todos", "compression_snapshots",
		"chat_log", "round_trace", "context_compression", "global_default_model",
		"studio_review_cycles", "studio_review_verdicts", "worker_agentloop",
		// v20 删的评审委员会六张表：功能整体退役，声明与实态都不该再出现。
		"reviewers", "reviewer_runs", "reviewer_messages", "reviewer_decisions",
		"task_review_cycles", "task_review_verdicts"} {
		if ds.hasTable(gone) {
			t.Errorf("新库仍存在已废弃的表/旧名表 %s", gone)
		}
	}

	var ver string
	if err := ds.DB().QueryRow("SELECT value FROM schema_meta WHERE key='version'").Scan(&ver); err != nil {
		t.Fatalf("读 schema 版本失败: %v", err)
	}
	if ver != schemaVersion {
		t.Errorf("schema_meta.version = %s，期望 %s", ver, schemaVersion)
	}
}

// preV5Seed 在「旧结构」库里播种数据：每张表一行，按父→子顺序以满足外键。
// 表名一律用旧名——这既是数据夹具，也再次确认夹具里的库确实是 v5 之前的形状。
var preV5Seed = []string{
	"INSERT INTO workers(id,name,created_at,updated_at) VALUES('w1','w1',1,1)",
	"INSERT INTO worker_sessions(id,worker_id,created_at,updated_at) VALUES('s1','w1',1,1)",
	"INSERT INTO messages(id,session_id,role,created_at) VALUES('m1','s1','user',1)",
	"INSERT INTO chat_log(id,session_id,role,created_at,seq) VALUES('c1','s1','user',1,1)",
	"INSERT INTO round_trace(id,session_id,created_at) VALUES('rt1','s1',1)",
	"INSERT INTO context_archive(id,session_id,created_at) VALUES('ca1','s1',1)",
	"INSERT INTO context_compression(session_id,compressed,count) VALUES('s1',1,1)",
	"INSERT INTO global_default_model(id) VALUES('global')",
	"INSERT INTO todos(id,session_id,title,created_at,updated_at) VALUES('td1','s1','t',1,1)",
	"INSERT INTO tasks(id,worker_id,session_id,created_at) VALUES('tk1','w1','s1',1)",
	"INSERT INTO studio_review_cycles(id,created_at) VALUES('cy1',1)",
	"INSERT INTO studio_review_verdicts(id,cycle_id,created_at) VALUES('vd1','cy1',1)",
	"INSERT INTO studio_review_artifacts(id,cycle_id,created_at) VALUES('ar1','cy1',1)",
	"INSERT INTO reviewers(id,name,created_at,updated_at) VALUES('rv1','r',1,1)",
	"INSERT INTO reviewer_runs(id,reviewer_id) VALUES('rr1','rv1')",
	"INSERT INTO reviewer_messages(id,run_id,reviewer_id,role) VALUES('rm1','rr1','rv1','user')",
	"INSERT INTO reviewer_decisions(id,run_id,reviewer_id) VALUES('rd1','rr1','rv1')",
	"INSERT INTO role_presets(id,name,created_at) VALUES('rp1','n',1)",
	"INSERT INTO model_configs(id,name,created_at) VALUES('mc1','n',1)",
	"INSERT INTO worker_agentloop(worker_id,updated_at) VALUES('w1',1)",
	"INSERT INTO agentloop_nodes(id,worker_id,created_at,updated_at) VALUES('an1','w1',1,1)",
	"INSERT INTO agentloop_edges(id,worker_id,from_node,to_node) VALUES('ae1','w1','an1','an1')",
	"INSERT INTO agentloop_runs(id,worker_id,created_at) VALUES('ar1','w1',1)",
	"INSERT INTO agentloop_node_runs(id,run_id,node_id) VALUES('anr1','ar1','an1')",
	"INSERT INTO teams(id,name,created_at,updated_at) VALUES('tm1','n',1,1)",
	"INSERT INTO team_members(team_id,worker_id,joined_at) VALUES('tm1','w1',1)",
	"INSERT INTO team_runs(id,team_id,user_text,status,created_at,updated_at) VALUES('tr1','tm1','x','done',1,1)",
	"INSERT INTO team_run_items(id,run_id,worker_id,instruction,status) VALUES('tri1','tr1','w1','x','done')",
	"INSERT INTO sampling(id,session_id,created_at) VALUES('sp1','s1',1)",
}

// preV5Renamed 旧表 → 新表：迁移后每张留存表必须仍有 1 行。
var preV5Renamed = map[string]string{
	"chat_log": "chat_events", "round_trace": "round_traces",
	"context_archive":        "context_archives",
	"global_default_model":   "model_defaults",
	"worker_agentloop":       "agentloop_graphs",
}

// buildPreV5DB 造出一个「v5 之前的真实库」：先按线上导出的 DDL 建表建索引，再播种数据。
func buildPreV5DB(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(preV5DDLFixture)
	if err != nil {
		t.Fatalf("读旧库 DDL 夹具失败（先导出线上库 sqlite_master.sql 到该路径）: %v", err)
	}
	path := t.TempDir() + "/pre_v5.db"
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatalf("打开旧库失败: %v", err)
	}
	defer db.Close()
	// 外键默认关闭：夹具按线上原样建表，播种顺序已满足引用，建索引也不受约束。
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if _, err := db.Exec(line); err != nil {
			t.Fatalf("执行旧库 DDL 失败: %v\n%.200s", err, line)
		}
	}
	for _, ins := range preV5Seed {
		if _, err := db.Exec(ins); err != nil {
			t.Fatalf("播种旧库数据失败: %v\n%s", err, ins)
		}
	}
	return path
}

// TestSchemaV5_MigratedDBMatchesFreshDB ②：就地迁移后的库，结构上必须与新建库完全一致。
func TestSchemaV5_MigratedDBMatchesFreshDB(t *testing.T) {
	path := buildPreV5DB(t)

	ds, err := NewDataStore(path)
	if err != nil {
		t.Fatalf("迁移旧库失败: %v", err)
	}
	defer ds.Close()

	fresh, err := NewDataStore(t.TempDir() + "/fresh.db")
	if err != nil {
		t.Fatalf("新建对照库失败: %v", err)
	}
	defer fresh.Close()

	got := snapshotDB(t, ds.DB())
	want := snapshotDB(t, fresh.DB())

	if missing, extra := diffStrings(want.tables, got.tables); len(missing)+len(extra) > 0 {
		t.Fatalf("迁移后表集合与新建库不一致 缺=%v 多=%v", missing, extra)
	}
	if missing, extra := diffStrings(want.indexes, got.indexes); len(missing)+len(extra) > 0 {
		t.Fatalf("迁移后索引集合与新建库不一致 缺=%v 多=%v", missing, extra)
	}
	for tbl, wantCols := range want.cols {
		if missing, extra := diffStrings(wantCols, got.cols[tbl]); len(missing)+len(extra) > 0 {
			t.Errorf("迁移后 %s 列集合与新建库不一致 缺=%v 多=%v", tbl, missing, extra)
		}
	}

	// 数据零丢失：每张留存表仍各有 1 行；被删表连行一起消失。
	for old, newT := range preV5Renamed {
		if n := ds.countRows("SELECT COUNT(*) FROM " + newT); n != 1 {
			t.Errorf("迁移 %s→%s 后行数 = %d，期望 1（数据丢失或表未改名）", old, newT, n)
		}
	}
	for _, kept := range []string{"workers", "worker_sessions", "messages", "tasks",
		"role_presets", "model_configs", "agentloop_nodes", "agentloop_edges", "agentloop_runs",
		"agentloop_node_runs"} {
		if n := ds.countRows("SELECT COUNT(*) FROM " + kept); n != 1 {
			t.Errorf("未改名表 %s 迁移后行数 = %d，期望 1", kept, n)
		}
	}
	for _, gone := range []string{"sampling", "team_runs", "team_run_items", "studio_review_artifacts",
		"teams", "team_members",
		// v12 删的两张无人读写表：todos 从来没有读者，compression_snapshots 在 v9 接管后退役。
		"todos", "compression_snapshots",
		"chat_log", "round_trace", "context_compression", "global_default_model",
		"studio_review_cycles", "studio_review_verdicts", "worker_agentloop",
		// v20 删的评审委员会六张表（含由 v5 改过名的两张）。
		"reviewers", "reviewer_runs", "reviewer_messages", "reviewer_decisions",
		"task_review_cycles", "task_review_verdicts"} {
		if ds.hasTable(gone) {
			t.Errorf("旧表 %s 迁移后仍存在", gone)
		}
	}

	// 改名不能破坏外键：RENAME TO 会改写子表 REFERENCES，违约行数为 0 才算真的成立。
	if bad := ds.countRows("SELECT COUNT(*) FROM pragma_foreign_key_check"); bad != 0 {
		t.Errorf("迁移后存在 %d 条外键违约行", bad)
	}
}

// TestSchemaV5_MigrationIsIdempotent 第二次打开必须零改动（迁移与补列都要可重复执行）。
func TestSchemaV5_MigrationIsIdempotent(t *testing.T) {
	path := buildPreV5DB(t)

	first, err := NewDataStore(path)
	if err != nil {
		t.Fatalf("首次迁移旧库失败: %v", err)
	}
	before := snapshotDB(t, first.DB())
	first.Close()

	second, err := NewDataStore(path)
	if err != nil {
		t.Fatalf("二次打开失败: %v", err)
	}
	defer second.Close()
	after := snapshotDB(t, second.DB())

	if !reflect.DeepEqual(before.tables, after.tables) {
		t.Errorf("二次打开改变了表集合\n首次=%v\n二次=%v", before.tables, after.tables)
	}
	if !reflect.DeepEqual(before.indexes, after.indexes) {
		t.Errorf("二次打开改变了索引集合\n首次=%v\n二次=%v", before.indexes, after.indexes)
	}
	if !reflect.DeepEqual(before.cols, after.cols) {
		t.Errorf("二次打开改变了列集合")
	}
	for old, newT := range preV5Renamed {
		_ = old
		if n := second.countRows("SELECT COUNT(*) FROM " + newT); n != 1 {
			t.Errorf("二次打开后 %s 行数 = %d，期望 1", newT, n)
		}
	}
}
