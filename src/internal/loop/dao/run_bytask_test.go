package dao_test

import (
	"testing"

	impl "github.com/mowen/mowen-go/src/internal/dao/impl"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// TestLoopRunDao_ListByTaskID 锁定 ListByTaskID 契约：按 task_id 过滤、started_at 降序（最新在前）。
// 任务列表「失败详情」依赖它取最新一条 run 的 error_msg。
func TestLoopRunDao_ListByTaskID(t *testing.T) {
	dir := t.TempDir()
	// 与 engine_loop_test.go 一致：生产 DataStore（WAL + busy_timeout），测试放开连接池规避
	// Windows WAL -shm 单句柄锁在纯 CPU 回环写下的竞争死锁。
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()
	db.SetMaxOpenConns(4)

	// 外键链：agentloop_runs → agentloop_graphs → workers，需按序插入父行。
	wid := "w-runlist-test"
	now := int64(1789040000000)
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "test-worker", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(
		`INSERT INTO agentloop_graphs(worker_id, enabled, mode, max_iterations, status, layout_version, loop_type, updated_at)
		 VALUES(?,?,?,?,?,?,?,?)`,
		wid, 1, "strict", 0, "idle", 0, "standard", now); err != nil {
		t.Fatal(err)
	}

	_, _, _, runs, _ := loopdao.NewSqliteLoopDaos(db)
	mk := func(taskID string, startedAt int64, status, errMsg string) {
		_, err := runs.Create(&loopdao.LoopRun{
			WorkerID: wid, Task: "任务文本", Mode: "strict", Status: status,
			StartedAt: startedAt, EndedAt: startedAt + 50, TotalCalls: 1,
			ErrorMsg: errMsg, CreatedAt: startedAt, TaskID: taskID,
		})
		if err != nil {
			t.Fatalf("create run(task=%s,start=%d): %v", taskID, startedAt, err)
		}
	}
	mk("task-a", 100, "error", "旧错误")
	mk("task-a", 300, "error", "HTTP 400 Chat template error: No user query found in messages.")
	mk("task-b", 200, "done", "")

	// task-a：两条，按 started_at 降序 → 首条必须是最新的（error_msg 为 400 那条）
	listA, err := runs.ListByTaskID("task-a")
	if err != nil {
		t.Fatal(err)
	}
	if len(listA) != 2 {
		t.Fatalf("task-a 应有 2 条 run，got %d", len(listA))
	}
	if listA[0].StartedAt != 300 {
		t.Fatalf("ListByTaskID 应按 started_at 降序，首条 StartedAt 应为 300，got %d", listA[0].StartedAt)
	}
	if listA[0].ErrorMsg != "HTTP 400 Chat template error: No user query found in messages." {
		t.Fatalf("最新 run 的 error_msg 不符：%q", listA[0].ErrorMsg)
	}

	// task-b：1 条；不存在的 task：0 条
	listB, err := runs.ListByTaskID("task-b")
	if err != nil || len(listB) != 1 {
		t.Fatalf("task-b 应有 1 条 run，got %d err=%v", len(listB), err)
	}
	listNone, err := runs.ListByTaskID("task-none")
	if err != nil || len(listNone) != 0 {
		t.Fatalf("不存在任务应返回 0 条，got %d err=%v", len(listNone), err)
	}
}

// TestLoopRunDao_ListByWorker 锁定 ListByWorker 契约：按 worker 过滤、created_at 降序，
// 且**每一列都能被 scanLoopRun 扫出**（运行记录列表接口 500 过一次：SELECT 漏了 task_id，
// 列数比 Scan 的目标少一个，rows.Next 之后立刻 ErrColumnCountMismatch）。
func TestLoopRunDao_ListByWorker(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()
	db.SetMaxOpenConns(4)

	wid := "w-listbyworker-test"
	now := int64(1789041000000)
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "test-worker", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(
		`INSERT INTO agentloop_graphs(worker_id, enabled, mode, max_iterations, status, layout_version, loop_type, updated_at)
		 VALUES(?,?,?,?,?,?,?,?)`,
		wid, 1, "strict", 0, "idle", 0, "standard", now); err != nil {
		t.Fatal(err)
	}

	_, _, _, runs, _ := loopdao.NewSqliteLoopDaos(db)
	for i, taskID := range []string{"t1", "t2", "t3"} {
		if _, err := runs.Create(&loopdao.LoopRun{
			WorkerID: wid, Task: "任务", Mode: "strict", Status: "done",
			StartedAt: int64(100 + i), EndedAt: int64(200 + i), TotalCalls: i,
			CreatedAt: int64(100 + i), TaskID: taskID, LastOutput: "输出",
		}); err != nil {
			t.Fatalf("create run %d: %v", i, err)
		}
	}

	list, err := runs.ListByWorker(wid)
	if err != nil {
		t.Fatalf("ListByWorker: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("应有 3 条 run，got %d", len(list))
	}
	// Create 会用 loopNowMs() 覆写 CreatedAt，同毫秒插入时并列，故只要求降序而非严格次序。
	for i := 1; i < len(list); i++ {
		if list[i-1].CreatedAt < list[i].CreatedAt {
			t.Fatalf("ListByWorker 应按 created_at 降序，got %d < %d", list[i-1].CreatedAt, list[i].CreatedAt)
		}
	}
	seen := map[string]bool{}
	for _, r := range list {
		seen[r.TaskID] = true
		if r.LastOutput != "输出" || r.WorkerID != wid {
			t.Fatalf("扫描列错位/丢列：id=%s taskId=%q lastOutput=%q workerId=%q", r.ID, r.TaskID, r.LastOutput, r.WorkerID)
		}
	}
	if !seen["t1"] || !seen["t2"] || !seen["t3"] {
		t.Fatalf("task_id 列未完整扫出，got %v", seen)
	}
}

// TestLoopRunDao_DeleteByWorker 锁定 DeleteByWorker 契约：只删目标 worker 的运行记录，
// 另一个 worker 的记录原样保留（删除员工时按 worker_id 整批清，不能误伤他人）。
func TestLoopRunDao_DeleteByWorker(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()
	db.SetMaxOpenConns(4)

	const (
		widA = "w-del-a"
		widB = "w-del-b"
		now  = int64(1789041000000)
	)
	// workers.name 有唯一约束，两个 worker 必须用不同 name，否则第二条 INSERT 直接 UNIQUE 冲突。
	wname := map[string]string{widA: "del-worker-a", widB: "del-worker-b"}
	for _, wid := range []string{widA, widB} {
		if _, err := db.Exec(
			`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
			 VALUES(?,?,?,?,?,?,?,?,?)`,
			wid, wname[wid], "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(
			`INSERT INTO agentloop_graphs(worker_id, enabled, mode, max_iterations, status, layout_version, loop_type, updated_at)
			 VALUES(?,?,?,?,?,?,?,?)`,
			wid, 1, "strict", 0, "idle", 0, "standard", now); err != nil {
			t.Fatal(err)
		}
	}

	_, _, _, runs, _ := loopdao.NewSqliteLoopDaos(db)
	mk := func(wid, taskID string) {
		if _, err := runs.Create(&loopdao.LoopRun{
			WorkerID: wid, Task: "任务", Mode: "strict", Status: "done",
			StartedAt: now, EndedAt: now + 10, TotalCalls: 1,
			CreatedAt: now, TaskID: taskID,
		}); err != nil {
			t.Fatalf("create run wid=%s task=%s: %v", wid, taskID, err)
		}
	}
	mk(widA, "ta-1")
	mk(widA, "ta-2")
	mk(widB, "tb-1")

	if n, err := runs.DeleteByWorker(widA); err != nil {
		t.Fatalf("DeleteByWorker: %v", err)
	} else if n != 2 {
		t.Fatalf("DeleteByWorker 应删 2 条，got %d", n)
	}
	// widA 全空，widB 仍在
	if list, err := runs.ListByWorker(widA); err != nil || len(list) != 0 {
		t.Fatalf("widA 应剩 0 条 run，got %d err=%v", len(list), err)
	}
	if list, err := runs.ListByWorker(widB); err != nil || len(list) != 1 {
		t.Fatalf("widB 应剩 1 条 run，got %d err=%v", len(list), err)
	}
}
