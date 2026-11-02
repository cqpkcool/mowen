package workflow

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

// 工作流只编排「工作流」本身，agentloop 是员工名下的画布、从下拉里选一个引用进来。
// 引用分两层：工作流级（WorkerID + LoopType）作默认，节点 config["loopType"] 可覆盖。
// 这两格落库必须往返得住——SELECT 漏列的症状是静默杀伤：保存不报错、读回来恒空串。

// TestStore_WorkerAndLoopTypeRoundTrip 钉「加列五处联动」：存进去必须原样读出来，
// 且 List 与 Get 两条 SELECT 都要带上（两条独立，极容易只改一条）。
func TestStore_WorkerAndLoopTypeRoundTrip(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{
		Name:        "带 agentloop 的工作流",
		Enabled:     true,
		Trigger:     TriggerAuto,
		IntervalSec: 3600,
		WorkerID:    "wk_test_1",
		LoopType:    "resume-doc",
		Graph: WorkflowGraph{
			Nodes: []GraphNode{
				{ID: "n_start", Type: NodeStart, Name: "开始", Config: map[string]any{}},
				// 节点级覆盖：这一格故意与工作流级不同，验证覆盖值不被工作流默认吃掉。
				{ID: "n_model", Type: NodeModel, Name: "模型思考", Config: map[string]any{"loopType": "word-doc"}},
			},
			Edges: []GraphEdge{{ID: "e1", From: "n_start", To: "n_model"}},
		},
	}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, err := s.Get(w.ID)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got == nil {
		t.Fatal("Get 返回 nil，工作流没存进去")
	}
	if got.WorkerID != "wk_test_1" {
		t.Errorf("Get 后 WorkerID = %q，期望 %q（多半是 SELECT 漏列）", got.WorkerID, "wk_test_1")
	}
	if got.LoopType != "resume-doc" {
		t.Errorf("Get 后 LoopType = %q，期望 %q（多半是 SELECT 漏列）", got.LoopType, "resume-doc")
	}
	if len(got.Graph.Nodes) != 2 {
		t.Fatalf("节点数 = %d，期望 2", len(got.Graph.Nodes))
	}
	if v := got.Graph.Nodes[1].Config["loopType"]; v != "word-doc" {
		t.Errorf("节点级 loopType 覆盖 = %v，期望 %q", v, "word-doc")
	}

	// List 走的是另一条 SELECT，必须一并验证。
	all, err := s.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(all) != 1 {
		t.Fatalf("List 数量 = %d，期望 1", len(all))
	}
	if all[0].WorkerID != "wk_test_1" {
		t.Errorf("List 后 WorkerID = %q，期望 %q（List 的 SELECT 漏列）", all[0].WorkerID, "wk_test_1")
	}
	if all[0].LoopType != "resume-doc" {
		t.Errorf("List 后 LoopType = %q，期望 %q（List 的 SELECT 漏列）", all[0].LoopType, "resume-doc")
	}
}

// TestStore_UpdateWorkerAndLoopType 改绑员工/换 agentloop 后要能落库（UPSERT 的 DO UPDATE 那一段）。
func TestStore_UpdateWorkerAndLoopType(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "改绑", WorkerID: "wk_a", LoopType: "standard"}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save#1: %v", err)
	}
	w.WorkerID = "wk_b"
	w.LoopType = "word-doc"
	if err := s.Save(w); err != nil {
		t.Fatalf("Save#2: %v", err)
	}
	got, err := s.Get(w.ID)
	if err != nil || got == nil {
		t.Fatalf("Get: %v %v", got, err)
	}
	if got.WorkerID != "wk_b" || got.LoopType != "word-doc" {
		t.Errorf("改绑后 = (%q,%q)，期望 (%q,%q)（UPSERT 的 SET 漏了这两列）", got.WorkerID, got.LoopType, "wk_b", "word-doc")
	}
}

// TestStore_EnsureSchemaAddsMissingColumns 钉老库升级路径。
//
// CREATE TABLE IF NOT EXISTS 对已存在的表什么都不做，升级上来的老库必须靠 ALTER 补列；
// 漏了的表现是「保存成功、读回来空串」。这里手工造一张缺列的旧表来逼出那条路径。
func TestStore_EnsureSchemaAddsMissingColumns(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	// 旧版表：没有 worker_id / loop_type 两列。
	const oldTable = `CREATE TABLE workflow_defs (
		id TEXT PRIMARY KEY, name TEXT NOT NULL DEFAULT '', builtin INTEGER NOT NULL DEFAULT 0,
		enabled INTEGER NOT NULL DEFAULT 0, trigger TEXT NOT NULL DEFAULT 'manual',
		cron TEXT NOT NULL DEFAULT '', interval_sec INTEGER NOT NULL DEFAULT 0,
		graph_json TEXT NOT NULL DEFAULT '{}', created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL, last_run_at INTEGER NOT NULL DEFAULT 0,
		last_status TEXT NOT NULL DEFAULT '', last_summary TEXT NOT NULL DEFAULT '',
		next_run_at INTEGER NOT NULL DEFAULT 0)`
	if _, err := db.Exec(oldTable); err != nil {
		t.Fatalf("建旧表: %v", err)
	}

	s := NewStore(db)
	if err := s.EnsureSchema(); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}

	// 补列后必须能存能读；补列失败的话 Save 会直接报「no such column」。
	w := &Workflow{Name: "老库升级", WorkerID: "wk_old", LoopType: "standard"}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v（多半是 ALTER 补列没生效）", err)
	}
	got, err := s.Get(w.ID)
	if err != nil || got == nil {
		t.Fatalf("Get: %v %v", got, err)
	}
	if got.WorkerID != "wk_old" || got.LoopType != "standard" {
		t.Errorf("老库升级后 = (%q,%q)，期望 (%q,%q)", got.WorkerID, got.LoopType, "wk_old", "standard")
	}

	// 再跑一次 EnsureSchema 必须幂等（列已存在时不能重复 ADD 而报错）。
	if err := s.EnsureSchema(); err != nil {
		t.Fatalf("EnsureSchema 二次调用不幂等: %v", err)
	}
}
