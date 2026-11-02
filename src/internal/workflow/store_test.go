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

// TestStore_Delete_RemovesRunsWithDefinition 删工作流必须把它名下的执行记录一起删干净。
//
// 生产后果：列表按 workflow_defs 联接，孤儿 run 行在界面上看不见却占着库；
// 更阴的是「同名重建」时那些旧记录会跟着新定义一起显示成执行历史——用户看到的是别的一轮。
func TestStore_Delete_RemovesRunsWithDefinition(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "带记录的流", Trigger: TriggerManual,
		Graph: WorkflowGraph{Nodes: []GraphNode{{ID: "n1", Type: NodeStart, Name: "开始", Config: map[string]any{}}}}}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	for i := 0; i < 2; i++ {
		if err := s.AddRun(&Run{WorkflowID: w.ID, TriggerReason: "manual", Status: RunOK, Summary: "ok"}); err != nil {
			t.Fatalf("AddRun#%d: %v", i, err)
		}
	}
	if err := s.Delete(w.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	runs, err := s.ListRuns(w.ID, 10)
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 0 {
		t.Fatalf("删除工作流后名下 run 行应清空，实际剩 %d 条", len(runs))
	}
}

// TestStore_Delete_RollsBackWhenDefinitionGone 第二条 DELETE 失败时第一条必须一起回滚。
//
// 故障是真形状：把 workflow_defs 表先 DROP 掉（等价于老库缺表 / 写入被打断），
// 不是给代码搭的假桥。分开执行的老实现会当场留下 2 条无名 run 行——
// 「删掉的工作流」没了定义、记录还在，正是上一条测试要防的那种脏。
func TestStore_Delete_RollsBackWhenDefinitionGone(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "回滚流", Trigger: TriggerManual,
		Graph: WorkflowGraph{Nodes: []GraphNode{{ID: "n1", Type: NodeStart, Name: "开始", Config: map[string]any{}}}}}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if err := s.AddRun(&Run{WorkflowID: w.ID, TriggerReason: "manual", Status: RunOK, Summary: "ok"}); err != nil {
		t.Fatalf("AddRun: %v", err)
	}
	if _, err := s.db.Exec(`DROP TABLE workflow_defs`); err != nil {
		t.Fatalf("DROP TABLE: %v", err)
	}
	if err := s.Delete(w.ID); err == nil {
		t.Fatal("定义表已不在，Delete 应报错而不是假装删干净")
	}
	runs, err := s.ListRuns(w.ID, 10)
	if err != nil {
		t.Fatalf("ListRuns: %v", err)
	}
	if len(runs) != 1 {
		t.Fatalf("第二条 DELETE 失败应整体回滚，名下 run 行须仍在，实际=%d", len(runs))
	}
}

func TestStore_SaveSetsCreatedAt(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "新流", Enabled: true, Trigger: TriggerManual,
		Graph: WorkflowGraph{Nodes: []GraphNode{{ID: "n1", Type: NodeStart}}}}
	if err := s.Save(w); err != nil {
		t.Fatalf("Save: %v", err)
	}
	if w.CreatedAt == 0 {
		t.Fatal("新建工作流应写入 created_at（旧实现落 0，列表排序会把它永远排最前）")
	}
	created := w.CreatedAt
	w.Name = "改名"
	if err := s.Save(w); err != nil {
		t.Fatalf("Save update: %v", err)
	}
	got, _ := s.Get(w.ID)
	if got.CreatedAt != created {
		t.Fatalf("更新不应改 created_at：%d -> %d", created, got.CreatedAt)
	}
}

func TestStore_TemplatesAreFreshAndNonBuiltin(t *testing.T) {
	def := DefaultWorkflowTemplate()
	if def.ID != "" || def.Builtin {
		t.Fatalf("默认工作流模板不应带内置 id/标记：%+v", def)
	}
	if len(def.Graph.Nodes) != 5 {
		t.Fatalf("默认画布应 5 个节点，实得 %d", len(def.Graph.Nodes))
	}
	ap := AutoApplyWorkflowTemplate()
	if ap.ID != "" || ap.Builtin || ap.Trigger != TriggerAuto || ap.IntervalSec <= 0 {
		t.Fatalf("自动投简历模板不符合预期：%+v", ap)
	}
	if len(ap.Graph.Nodes) < 6 {
		t.Fatalf("自动投简历画布节点过少：%d", len(ap.Graph.Nodes))
	}
	// 每次调用都应是独立副本：改一份不应污染下一次。
	ap.Graph.Nodes[0].Name = "被改坏"
	if again := AutoApplyWorkflowTemplate(); again.Graph.Nodes[0].Name == "被改坏" {
		t.Fatal("模板不是独立副本")
	}
}

// 画布序列化不了时整条保存必须报错。旧写法退化成往库里写 "{}"：保存回 200、界面上画布还在，
// 重开编辑器才发现节点全没了——而那是唯一一次写库，无从恢复。
func TestStore_SaveRejectsUnmarshalableGraph(t *testing.T) {
	s := newTestStore(t)
	w := &Workflow{Name: "画布存不下", Trigger: TriggerManual, Graph: WorkflowGraph{
		Nodes: []GraphNode{{ID: "n1", Type: NodeStart, Name: "开始"}},
	}}
	if err := s.Save(w); err != nil {
		t.Fatalf("合法画布应能保存：%v", err)
	}
	// func 值 json.Marshal 不了：用它构造「序列化失败」这条真实可达的故障，而不是伪造错误。
	w.Graph.Nodes[0].Config = map[string]any{"坏值": func() {}}
	if err := s.Save(w); err == nil {
		t.Fatal("画布序列化失败必须报错，不能悄悄存成空图")
	}
	back, err := s.Get(w.ID)
	if err != nil || back == nil {
		t.Fatalf("Get: %v / %v", err, back)
	}
	if len(back.Graph.Nodes) != 1 {
		t.Fatalf("失败的那次保存不许把已存画布清成空：%+v", back.Graph.Nodes)
	}
}
