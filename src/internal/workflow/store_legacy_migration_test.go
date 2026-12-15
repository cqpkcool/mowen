package workflow

import (
	"database/sql"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"
)

// 老库升级回归（2026-11-07 线上事故）：用户库里的 workflow_runs 是最早那版的 7 列，
// 没有 loop_run_id / phase / finished_at。CREATE TABLE IF NOT EXISTS 对已存在的表什么都不做，
// 三列全靠 wfRunCols 的 ALTER 补出来。
//
// 事故成因：phase 索引曾经排在补列**之前**，SQLite 直接报 "no such column: phase"，
// EnsureSchema 返回错误 ⇒ factory 跳过 SetWorkflow ⇒ h.wfStore=nil ⇒ 工作流列表与
// 经验提炼一起降级 503「未装配」。新库的 e2e 全绿也照不出这条，因为新表本来就带 phase。
// 所以这里必须用「老版表结构」起一个真 SQLite，走完整启动迁移。
func TestStore_EnsureSchemaMigratesLegacyRunsTable(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	// 按线上老库的 sqlite_master 原样复刻：7 列 + 旧索引 + 一条历史成功记录。
	old := []string{
		`CREATE TABLE workflow_runs (
			id TEXT PRIMARY KEY,
			workflow_id TEXT NOT NULL,
			trigger_at INTEGER NOT NULL,
			trigger_reason TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL DEFAULT '',
			summary TEXT NOT NULL DEFAULT '',
			duration_ms INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX idx_workflow_runs_wf ON workflow_runs(workflow_id, trigger_at)`,
		`INSERT INTO workflow_runs (id,workflow_id,trigger_at,trigger_reason,status,summary,duration_ms)
		 VALUES ('wr-old','wf-old',1000,'manual','ok','老库里的一条历史记录',42)`,
	}
	for _, st := range old {
		if _, err := db.Exec(st); err != nil {
			t.Fatalf("造老库失败：%v", err)
		}
	}

	s := NewStore(db)
	if err := s.EnsureSchema(); err != nil {
		t.Fatalf("老库升级必须成功，不能把整个工作流模块带走：%v", err)
	}

	// 三列确实补出来了（不是靠 SELECT 的默认值蒙混）。
	for _, col := range []string{"loop_run_id", "phase", "finished_at"} {
		var n int
		if err := db.QueryRow(`SELECT COUNT(1) FROM pragma_table_info('workflow_runs') WHERE name=?`, col).Scan(&n); err != nil || n != 1 {
			t.Fatalf("老库没补出 %s：n=%d err=%v", col, n, err)
		}
	}
	var idxSQL string
	if err := db.QueryRow(`SELECT COALESCE(sql,'') FROM sqlite_master WHERE type='index' AND name='idx_workflow_runs_phase'`).Scan(&idxSQL); err != nil || !strings.Contains(idxSQL, "phase") {
		t.Fatalf("阶段索引没建起来：sql=%q err=%v", idxSQL, err)
	}

	// 历史行读得回来，且被补列默认值归到 final（启动清扫不会把它误标成 interrupted）。
	rows, err := s.ListRuns("wf-old", 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("老库历史记录读不回来：rows=%d err=%v", len(rows), err)
	}
	got := rows[0]
	if got.Status != RunOK || got.Phase != PhaseFinal || got.LoopRunID != "" || got.FinishedAt != 0 || got.DurationMs != 42 {
		t.Fatalf("老行被升级改坏了：%+v", got)
	}

	// 升级完还要能写新台账：派发→收尾一条龙，验证新列不是只补了个壳。
	if err := s.AddRun(&Run{
		ID: "wr-new", WorkflowID: "wf-old", TriggerAt: time.Now().UnixMilli(),
		Status: RunDispatched, Phase: PhaseDispatched, LoopRunID: "lr-new", Summary: "已派发",
	}); err != nil {
		t.Fatalf("老库升级后写台账失败：%v", err)
	}
	if ok, err := s.FinishRun("wf-old", "wr-new", RunOK, "执行完成", 9, time.Now().UnixMilli()); err != nil || !ok {
		t.Fatalf("老库升级后收尾失败：ok=%v err=%v", ok, err)
	}
	rows, err = s.ListRuns("wf-old", 10)
	if err != nil || len(rows) != 2 {
		t.Fatalf("升级后读台账失败：rows=%d err=%v", len(rows), err)
	}
	for _, r := range rows {
		if r.ID == "wr-new" && (r.Status != RunOK || r.Phase != PhaseFinal || r.LoopRunID != "lr-new" || r.FinishedAt == 0) {
			t.Fatalf("新台账终态丢了：%+v", r)
		}
	}
}

// 静态针脚：钉住「phase 索引必须排在补列循环之后」，防止有人重构 EnsureSchema 时又挪回去。
// 上面那条运行时用例在空库/新库上不会失败，只有老库能照出来，这条则让代码顺序本身可证伪。
func TestStore_PhaseIndexComesAfterRunColumnMigration(t *testing.T) {
	src, err := readWorkflowSource("store.go")
	if err != nil {
		t.Fatal(err)
	}
	iMig := strings.Index(src, "for _, c := range wfRunCols {")
	iIdx := strings.Index(src, "CREATE INDEX IF NOT EXISTS idx_workflow_runs_phase")
	if iMig < 0 || iIdx < 0 {
		t.Fatalf("找不到补列循环或阶段索引：mig=%d idx=%d", iMig, iIdx)
	}
	if iIdx < iMig {
		t.Fatal("阶段索引又排到补列之前了：老库的 phase 列还不存在，EnsureSchema 会整体失败并让工作流模块降级")
	}
}
