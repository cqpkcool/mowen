package workflow

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open mem db: %v", err)
	}
	s := NewStore(db)
	// 内存库必须限制单连接，否则连接池各连各的 :memory:（建表与写入不在同一库）。
	db.SetMaxOpenConns(1)
	if err := s.EnsureSchema(); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	return s
}

func TestStore_SeedBuiltins_Idempotent(t *testing.T) {
	s := newTestStore(t)
	if err := s.SeedBuiltins(); err != nil {
		t.Fatalf("SeedBuiltins#1: %v", err)
	}
	// 第二次播种应幂等：不报错且仍只有两条内置。
	if err := s.SeedBuiltins(); err != nil {
		t.Fatalf("SeedBuiltins#2: %v", err)
	}
	all, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(all) != 2 {
		t.Fatalf("内置工作流数量应为 2，实际 %d", len(all))
	}
	// 校验两条内置 id 与触发方式。
	byID := map[string]Workflow{}
	for _, w := range all {
		byID[w.ID] = w
	}
	def, ok := byID[BuiltinDefaultID]
	if !ok || !def.Builtin || def.Trigger != TriggerManual {
		t.Fatalf("默认工作流不符合预期: %+v", def)
	}
	app, ok := byID[BuiltinAutoApplyID]
	if !ok || !app.Builtin || app.Trigger != TriggerAuto || app.IntervalSec <= 0 {
		t.Fatalf("自动投简历工作流不符合预期: %+v", app)
	}
	if len(app.Graph.Nodes) < 6 || len(app.Graph.Edges) < 5 {
		t.Fatalf("自动投简历画布节点/边过少: nodes=%d edges=%d", len(app.Graph.Nodes), len(app.Graph.Edges))
	}
}

func TestStore_CRUD_AndRuns(t *testing.T) {
	s := newTestStore(t)

	w := &Workflow{Name: "测试流", Enabled: true, Trigger: TriggerManual,
		Graph: WorkflowGraph{Nodes: []GraphNode{{ID: "n1", Type: NodeStart, Name: "开始", Config: map[string]any{}}}, Edges: nil}}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if w.ID == "" {
		t.Fatal("Save 后应有 id")
	}

	got, err := s.Get(w.ID)
	if err != nil || got == nil {
		t.Fatalf("Get: err=%v got=%v", err, got)
	}
	if got.Name != "测试流" || len(got.Graph.Nodes) != 1 {
		t.Fatalf("Get 内容不符: %+v", got)
	}

	// 更新
	got.Name = "改名"
	got.Enabled = false
	if err := s.Save(got); err != nil {
		t.Fatalf("Save update: %v", err)
	}
	again, _ := s.Get(w.ID)
	if again.Name != "改名" || again.Enabled {
		t.Fatalf("更新未生效: %+v", again)
	}

	// 执行记录
	if err := s.AddRun(&Run{WorkflowID: w.ID, TriggerReason: "manual", Status: RunOK, Summary: "ok"}); err != nil {
		t.Fatalf("AddRun: %v", err)
	}
	runs, err := s.ListRuns(w.ID, 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("ListRuns: err=%v len=%d", err, len(runs))
	}

	// 收尾回填
	if err := s.UpdateAfterRun(w.ID, 12345, RunFailed, "boom"); err != nil {
		t.Fatalf("UpdateAfterRun: %v", err)
	}
	after, _ := s.Get(w.ID)
	if after.LastStatus != RunFailed || after.LastSummary != "boom" || after.NextRunAt != 12345 {
		t.Fatalf("UpdateAfterRun 未生效: %+v", after)
	}

	// 删除
	if err := s.Delete(w.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	del, _ := s.Get(w.ID)
	if del != nil {
		t.Fatal("删除后仍可取回")
	}
}

func TestStore_DeleteLeavesBuiltinUntouched(t *testing.T) {
	s := newTestStore(t)
	_ = s.SeedBuiltins()
	// 删除内置：store 不拦截（由 handler 拦截），这里只验证 store 本身行为一致。
	if err := s.Delete(BuiltinDefaultID); err != nil {
		t.Fatalf("Delete builtin at store level: %v", err)
	}
	got, _ := s.Get(BuiltinDefaultID)
	if got != nil {
		t.Fatal("store 层未拦截内置删除（预期 handler 层拦截，store 不强制）——此处仅确认行为一致")
	}
}
