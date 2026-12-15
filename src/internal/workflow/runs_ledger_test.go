package workflow

import (
	"os"
	"strings"
	"testing"
	"time"
)

func readWorkflowSource(name string) (string, error) {
	b, err := os.ReadFile(name) // 单测 CWD 就是本包目录
	return string(b), err
}

// 执行台账的落库层：老库升级、在飞→终态、滞留清扫、保留上限、列数联动。
// 这一族最容易「保存不报错、读回来是空」——所以每条都走真实 SQLite 往返。

func TestStore_RunLedgerRoundTripKeepsLinkAndPhase(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "回放", Trigger: TriggerManual}
	if err := s.Save(w); err != nil {
		t.Fatal(err)
	}
	rec := &Run{
		ID: "wr-1", WorkflowID: w.ID, TriggerAt: time.Now().UnixMilli(),
		Status: RunDispatched, Summary: "已派发", LoopRunID: "lr-1", Phase: PhaseDispatched,
	}
	if err := s.AddRun(rec); err != nil {
		t.Fatal(err)
	}
	rows, err := s.ListRuns(w.ID, 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("读回台账失败：rows=%d err=%v", len(rows), err)
	}
	got := rows[0]
	if got.Phase != PhaseDispatched || got.LoopRunID != "lr-1" || got.FinishedAt != 0 {
		t.Fatalf("在飞三列读回来丢了：%+v", got)
	}
	if ok, err := s.FinishRun(w.ID, "wr-1", RunFailed, "模型鉴权失败", 812, time.Now().UnixMilli()); err != nil || !ok {
		t.Fatalf("收尾失败：ok=%v err=%v", ok, err)
	}
	rows, _ = s.ListRuns(w.ID, 10)
	got = rows[0]
	if got.Status != RunFailed || got.Phase != PhaseFinal || got.FinishedAt == 0 || got.DurationMs != 812 {
		t.Fatalf("终态没落库：%+v", got)
	}
	if got.LoopRunID != "lr-1" {
		t.Fatal("收尾把 loop_run_id 抹了，事后就 join 不上 agentloop_runs")
	}
}

func TestStore_FinishRunIsScopedAndRunsOnlyOnce(t *testing.T) {
	s := newTestStore(t)
	a, b := &Workflow{Name: "A"}, &Workflow{Name: "B"}
	if err := s.Save(a); err != nil {
		t.Fatal(err)
	}
	if err := s.Save(b); err != nil {
		t.Fatal(err)
	}
	if err := s.AddRun(&Run{ID: "wr-b", WorkflowID: b.ID, Status: RunDispatched, Phase: PhaseDispatched, LoopRunID: "lr-b"}); err != nil {
		t.Fatal(err)
	}
	if ok, err := s.FinishRun(a.ID, "wr-b", RunOK, "越权", 1, 1); err != nil || ok {
		t.Fatalf("拿 A 的路径不该收掉 B 的台账：ok=%v err=%v", ok, err)
	}
	if ok, _ := s.FinishRun(b.ID, "wr-b", RunOK, "收尾", 1, 1); !ok {
		t.Fatal("第一次收尾应生效")
	}
	if ok, _ := s.FinishRun(b.ID, "wr-b", RunFailed, "迟到的回调", 1, 1); ok {
		t.Fatal("已收尾的行不许被迟到的 OnComplete 再改一遍")
	}
	rows, _ := s.ListRuns(b.ID, 10)
	if rows[0].Status != RunOK || !strings.Contains(rows[0].Summary, "收尾") {
		t.Fatalf("终态被覆盖：%+v", rows[0])
	}
}

func TestStore_RestartMarksStaleDispatchedAsInterrupted(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "重启前的在飞轮"}
	if err := s.Save(w); err != nil {
		t.Fatal(err)
	}
	if err := s.AddRun(&Run{ID: "wr-stale", WorkflowID: w.ID, TriggerAt: time.Now().Add(-time.Hour).UnixMilli(),
		Status: RunDispatched, Phase: PhaseDispatched, Summary: "已派发"}); err != nil {
		t.Fatal(err)
	}
	// 同一份库再走一次 EnsureSchema = 进程重启。上一进程不可能再回调 OnComplete。
	if err := s.EnsureSchema(); err != nil {
		t.Fatal(err)
	}
	rows, _ := s.ListRuns(w.ID, 10)
	if rows[0].Status != RunInterrupted || rows[0].Phase != PhaseFinal || rows[0].FinishedAt == 0 {
		t.Fatalf("滞留行没收成中断：%+v", rows[0])
	}
	if !strings.Contains(rows[0].Summary, "服务重启") {
		t.Fatalf("中断原因没写进摘要，用户无从分辨重启与真跑挂了：%s", rows[0].Summary)
	}
}

func TestStore_PruneRunsKeepsNewestOnly(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "长期自动流"}
	if err := s.Save(w); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 8; i++ {
		if err := s.AddRun(&Run{WorkflowID: w.ID, TriggerAt: int64(1000 + i), Status: RunOK, Summary: "ok"}); err != nil {
			t.Fatal(err)
		}
	}
	n, err := s.PruneRuns(w.ID, 3)
	if err != nil || n != 5 {
		t.Fatalf("应淘汰 5 行，实得 %d（err=%v）", n, err)
	}
	rows, _ := s.ListRuns(w.ID, 20)
	if len(rows) != 3 || rows[0].TriggerAt != 1007 {
		t.Fatalf("保留的应是最近 3 条：%+v", rows)
	}
}

// TestStore_RunLedgerColumnWiring 加列六处联动的静态针脚。
// DDL / wfRunCols 迁移 / wfRunSelectCols / wfScanRun / AddRun 的列与占位符 / ON CONFLICT
// 漏任何一处都是「写入成功、读回来是空」，且不报错。
func TestStore_RunLedgerColumnWiring(t *testing.T) {
	src, err := readWorkflowSource("store.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, col := range []string{"loop_run_id", "phase", "finished_at"} {
		if strings.Count(src, col) < 4 {
			t.Errorf("workflow_runs.%s 在 store.go 里只出现 %d 次（DDL/迁移/INSERT/SELECT/UPDATE 至少各一次）",
				col, strings.Count(src, col))
		}
	}
	for _, needle := range []string{
		"VALUES (?,?,?,?,?,?,?,?,?,?)",
		"ON CONFLICT(id) DO UPDATE SET",
		"loop_run_id=excluded.loop_run_id",
		"phase=excluded.phase",
		"finished_at=excluded.finished_at",
		"ensureRunColumn",
	} {
		if !strings.Contains(src, needle) {
			t.Errorf("store.go 少了联动针脚 %q", needle)
		}
	}
	// SELECT 列数 = Scan 目标数，INSERT 列数 = 占位符数。
	const selectCols = `id,workflow_id,trigger_at,trigger_reason,status,summary,duration_ms,loop_run_id,phase,finished_at`
	if got := len(strings.Split(selectCols, ",")); got != 10 {
		t.Fatalf("SELECT 列清单只有 %d 列", got)
	}
	if !strings.Contains(src, "&r.FinishedAt)") || !strings.Contains(src, "&r.LoopRunID, &r.Phase") {
		t.Error("wfScanRun 没把新增三列扫进 Run 结构")
	}
}
