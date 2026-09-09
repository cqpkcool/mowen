package impl

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/dao/services"
)

// newOrchTestWorker 创建真实 worker（team_run_items.worker_id 是 RESTRICT 外键，必须引用存在的 worker）。
func newOrchTestWorker(t *testing.T, ds *DataStore, name string) *services.Worker {
	t.Helper()
	w, err := NewWorkersDao(ds).Create(&services.Worker{Name: name})
	if err != nil {
		t.Fatalf("创建 worker 失败: %v", err)
	}
	return w
}

// TestOrchestrationDao_CRUD 覆盖 team_runs / team_run_items 的建表、增删改查与级联清理。
func TestOrchestrationDao_CRUD(t *testing.T) {
	ds := newTeamTestStore(t)
	dao := NewOrchestrationDao(ds)
	teams := NewTeamDao(ds)
	w1, w2 := newOrchTestWorker(t, ds, "orch-w1"), newOrchTestWorker(t, ds, "orch-w2")

	team, err := teams.Create(&services.Team{Name: "orch-team"})
	if err != nil {
		t.Fatalf("创建团队失败: %v", err)
	}

	// ---- runs ----
	run, err := dao.CreateRun(&services.TeamRun{
		TeamID: team.ID, SessionID: "sess-1", ManagerWorkerID: "mgr-1",
		UserText: "把登录页做完", Status: services.RunStatusRunning,
	})
	if err != nil {
		t.Fatalf("创建运行失败: %v", err)
	}
	if run.ID == "" || run.CreatedAt == 0 {
		t.Fatalf("创建后应分配 ID 与时间戳: %+v", run)
	}

	got := dao.FindRun(run.ID)
	if got == nil || got.Status != services.RunStatusRunning || got.UserText != "把登录页做完" {
		t.Fatalf("回查运行不符: %+v", got)
	}

	run.Status = services.RunStatusDone
	run.Summary = "已汇总"
	run.Error = ""
	if err := dao.UpdateRun(run); err != nil {
		t.Fatalf("更新运行失败: %v", err)
	}
	got = dao.FindRun(run.ID)
	if got.Status != services.RunStatusDone || got.Summary != "已汇总" {
		t.Fatalf("更新未生效: %+v", got)
	}

	// ---- items ----
	it1, err := dao.CreateItem(&services.TeamRunItem{
		RunID: run.ID, WorkerID: w1.ID, Seq: 0, Title: "前端",
		Instruction: "实现登录表单", Status: services.ItemStatusPending,
	})
	if err != nil {
		t.Fatalf("创建派发项失败: %v", err)
	}
	if _, err := dao.CreateItem(&services.TeamRunItem{
		RunID: run.ID, WorkerID: w2.ID, Seq: 1, Title: "后端",
		Instruction: "实现登录接口", Status: services.ItemStatusPending,
	}); err != nil {
		t.Fatalf("创建派发项2失败: %v", err)
	}

	if n := dao.CountItems(run.ID); n != 2 {
		t.Fatalf("派发项数应为 2，实际 %d", n)
	}
	items := dao.ListItems(run.ID)
	if len(items) != 2 || items[0].Seq != 0 || items[1].Seq != 1 {
		t.Fatalf("派发项应按 seq 升序返回，实际 %+v", items)
	}

	it1.Status = services.ItemStatusDone
	it1.Output = "表单已完成"
	it1.StartedAt = 100
	it1.FinishedAt = 200
	if err := dao.UpdateItem(it1); err != nil {
		t.Fatalf("更新派发项失败: %v", err)
	}
	items = dao.ListItems(run.ID)
	if items[0].Status != services.ItemStatusDone || items[0].Output != "表单已完成" || items[0].FinishedAt != 200 {
		t.Fatalf("派发项更新未生效: %+v", items[0])
	}

	// worker 维度查询（RESTRICT 预检依赖它）
	if n := len(dao.ListItemsByWorker(w2.ID)); n != 1 {
		t.Fatalf("w2 应参与 1 条派发，实际 %d", n)
	}
	if n := len(dao.ListItemsByWorker("w-none")); n != 0 {
		t.Fatalf("未知 worker 应无派发，实际 %d", n)
	}

	// ---- 列表与级联 ----
	if n := len(dao.ListRuns(team.ID, 0)); n != 1 {
		t.Fatalf("团队应有 1 条运行，实际 %d", n)
	}
	if n := len(dao.ListRuns(team.ID, 1)); n != 1 {
		t.Fatalf("limit=1 应返回 1 条，实际 %d", n)
	}

	// 删除运行 → items 经 FK CASCADE 清空
	if err := dao.DeleteRun(run.ID); err != nil {
		t.Fatalf("删除运行失败: %v", err)
	}
	if dao.FindRun(run.ID) != nil {
		t.Fatal("删除后运行应不存在")
	}
	if n := dao.CountItems(run.ID); n != 0 {
		t.Fatalf("删除运行后派发项应级联清空，实际 %d", n)
	}
}

// TestOrchestrationDao_CascadeOnTeamDelete 删除团队应级联清掉 runs 与 items。
func TestOrchestrationDao_CascadeOnTeamDelete(t *testing.T) {
	ds := newTeamTestStore(t)
	dao := NewOrchestrationDao(ds)
	teams := NewTeamDao(ds)
	w1 := newOrchTestWorker(t, ds, "cascade-w1")

	team, err := teams.Create(&services.Team{Name: "cascade-team"})
	if err != nil {
		t.Fatalf("创建团队失败: %v", err)
	}
	run, err := dao.CreateRun(&services.TeamRun{
		TeamID: team.ID, UserText: "x", Status: services.RunStatusRunning,
	})
	if err != nil {
		t.Fatalf("创建运行失败: %v", err)
	}
	if _, err := dao.CreateItem(&services.TeamRunItem{
		RunID: run.ID, WorkerID: w1.ID, Instruction: "y", Status: services.ItemStatusPending,
	}); err != nil {
		t.Fatalf("创建派发项失败: %v", err)
	}

	if err := teams.Delete(team.ID); err != nil {
		t.Fatalf("删除团队失败: %v", err)
	}
	if dao.FindRun(run.ID) != nil {
		t.Fatal("删除团队后运行应级联清空")
	}
	if n := dao.CountItems(run.ID); n != 0 {
		t.Fatalf("删除团队后派发项应级联清空，实际 %d", n)
	}
}
