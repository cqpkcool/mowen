package workflow

import (
	"database/sql"
	"testing"

	_ "modernc.org/sqlite"
)

// 工作流只编排「工作流」本身，agentloop 是员工名下的画布、由 WorkerID 指定跑哪一张。
// （曾经的第二格「AgentLoop 类型」运行期没人读，2026-11-05 整族删除，见 store.go 的 wfDefDropCols。）
// 这一列落库必须往返得住——SELECT 漏列的症状是静默杀伤：保存不报错、读回来恒空串。

// TestStore_WorkerIDRoundTrip 钉「加列联动」：存进去必须原样读出来，
// 且 List 与 Get 两条 SELECT 都要带上（两条独立，极容易只改一条）。
func TestStore_WorkerIDRoundTrip(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{
		Name:        "带员工的工作流",
		Enabled:     true,
		Trigger:     TriggerAuto,
		IntervalSec: 3600,
		WorkerID:    "wk_test_1",
		Graph: WorkflowGraph{
			Nodes: []GraphNode{
				{ID: "n_start", Type: NodeStart, Name: "开始", Config: map[string]any{}},
				{ID: "n_model", Type: NodeModel, Name: "模型思考", Config: map[string]any{"prompt": "把简历按 JD 重排"}},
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
	if len(got.Graph.Nodes) != 2 {
		t.Fatalf("节点数 = %d，期望 2", len(got.Graph.Nodes))
	}
	if v := got.Graph.Nodes[1].Config["prompt"]; v != "把简历按 JD 重排" {
		t.Errorf("节点 config 没原样往返 = %v", v)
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
}

// TestStore_UpdateWorkerID 改绑员工后要能落库（UPSERT 的 DO UPDATE 那一段）。
func TestStore_UpdateWorkerID(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "改绑", WorkerID: "wk_a"}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save#1: %v", err)
	}
	w.WorkerID = "wk_b"
	if err := s.Save(w); err != nil {
		t.Fatalf("Save#2: %v", err)
	}
	got, err := s.Get(w.ID)
	if err != nil || got == nil {
		t.Fatalf("Get: %v %v", got, err)
	}
	if got.WorkerID != "wk_b" {
		t.Errorf("改绑后 = %q，期望 %q（UPSERT 的 SET 漏了这一列）", got.WorkerID, "wk_b")
	}
}

// TestStore_EnsureSchemaAddsMissingColumns 钉老库升级路径：补列 + 删列。
//
// CREATE TABLE IF NOT EXISTS 对已存在的表什么都不做，升级上来的老库必须靠 ALTER 补列；
// 漏了的表现是「保存成功、读回来空串」。这里手工造一张既缺新列、又带着已作废的 loop_type 列的旧表，
// 把两条迁移一起逼出来。
func TestStore_EnsureSchemaAddsMissingColumns(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	// 旧版表：没有 worker_id / folder_id 两列，却带着当年那格下拉的 loop_type。
	const oldTable = `CREATE TABLE workflow_defs (
		id TEXT PRIMARY KEY, name TEXT NOT NULL DEFAULT '', builtin INTEGER NOT NULL DEFAULT 0,
		enabled INTEGER NOT NULL DEFAULT 0, trigger TEXT NOT NULL DEFAULT 'manual',
		cron TEXT NOT NULL DEFAULT '', interval_sec INTEGER NOT NULL DEFAULT 0,
		loop_type TEXT NOT NULL DEFAULT '',
		graph_json TEXT NOT NULL DEFAULT '{}', created_at INTEGER NOT NULL,
		updated_at INTEGER NOT NULL, last_run_at INTEGER NOT NULL DEFAULT 0,
		last_status TEXT NOT NULL DEFAULT '', last_summary TEXT NOT NULL DEFAULT '',
		next_run_at INTEGER NOT NULL DEFAULT 0)`
	if _, err := db.Exec(oldTable); err != nil {
		t.Fatalf("建旧表: %v", err)
	}
	// 旧库里已经存过一行：删列不许把行一起带走。
	if _, err := db.Exec(`INSERT INTO workflow_defs (id,name,loop_type,created_at,updated_at) VALUES ('wf_old','老行','word-doc',1,1)`); err != nil {
		t.Fatalf("塞旧行: %v", err)
	}

	s := NewStore(db)
	if err := s.EnsureSchema(); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}

	// 补列后必须能存能读；补列失败的话 Save 会直接报「no such column」。
	w := &Workflow{Name: "老库升级", WorkerID: "wk_old"}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v（多半是 ALTER 补列没生效）", err)
	}
	got, err := s.Get(w.ID)
	if err != nil || got == nil {
		t.Fatalf("Get: %v %v", got, err)
	}
	if got.WorkerID != "wk_old" {
		t.Errorf("老库升级后 WorkerID = %q，期望 wk_old", got.WorkerID)
	}

	// loop_type 必须真被删掉，且老行还在（删列不等于删行）。
	var n int
	if err := db.QueryRow(`SELECT COUNT(1) FROM pragma_table_info('workflow_defs') WHERE name='loop_type'`).Scan(&n); err != nil {
		t.Fatalf("查列数: %v", err)
	}
	if n != 0 {
		t.Errorf("迁移后 loop_type 列仍在（pragma 命中 %d 次，期望 0）", n)
	}
	old, err := s.Get("wf_old")
	if err != nil || old == nil {
		t.Fatalf("删列后老行读不回了: %v %v", old, err)
	}
	if old.Name != "老行" {
		t.Errorf("老行内容变了: %+v", old)
	}

	// 再跑一次 EnsureSchema 必须幂等（列已存在/已删时不能重复 ALTER 而报错）。
	if err := s.EnsureSchema(); err != nil {
		t.Fatalf("EnsureSchema 二次调用不幂等: %v", err)
	}
}
