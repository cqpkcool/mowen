package dao_test

import (
	"testing"

	impl "github.com/mowen/mowen-go/src/internal/dao/impl"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// TestLoopNodeRunDao_RequestJSONRoundTrip 锁定 agentloop_node_runs.request_json 的读写闭环。
//
// 背景（2026-09-14 回归）：debug 弹窗依赖 run-stats 聚合的 latestModelRequest，其数据源是
// ListByRun 读出的 LoopNodeRun.RequestJSON。此前 Create/Update 已写入该列，但 FindByID /
// ListByRun 的 SELECT 列清单漏了 request_json，导致 Scan 列数不匹配 → ListByRun 直接报错返回
// nil → 前端永远显示「该任务暂无下游 LLM 请求记录」。本测试同时覆盖 Create→ListByRun→FindByID
// 三条读路径，任何一条漏列都会失败。
func TestLoopNodeRunDao_RequestJSONRoundTrip(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()
	db.SetMaxOpenConns(4)

	// 外键链：agentloop_node_runs → agentloop_runs → agentloop_graphs → workers。
	wid := "w-noderun-test"
	now := int64(1789360000000)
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

	_, _, _, runs, nodeRuns := loopdao.NewSqliteLoopDaos(db)
	run, err := runs.Create(&loopdao.LoopRun{
		WorkerID: wid, Task: "任务文本", Mode: "strict", Status: "done",
		StartedAt: now, EndedAt: now + 100, TotalCalls: 1, CreatedAt: now, TaskID: "task-x",
	})
	if err != nil {
		t.Fatalf("create run: %v", err)
	}

	// 请求体 JSON 含中文与嵌套结构，确保不是「恰好被截断」的假通过。
	wantReq := `{"model":"gpt-test","messages":[{"role":"system","content":"你是数据分析师"}],"temperature":0.7,"max_tokens":100000,"stream":false}`
	created, err := nodeRuns.Create(&loopdao.LoopNodeRun{
		RunID: run.ID, NodeID: "n-model", NodeType: loopdao.LoopNodeModel,
		SessionID: "s-1", Status: loopdao.LoopStatusDone, Round: 1,
		StartedAt: now + 1, EndedAt: now + 2, Output: "回复", JudgeJSON: "{}",
		ErrorMsg: "", RequestJSON: wantReq,
	})
	if err != nil {
		t.Fatalf("create node run: %v", err)
	}

	// 读路径 1：FindByID
	got, err := nodeRuns.FindByID(created.ID)
	if err != nil {
		t.Fatalf("FindByID: %v", err)
	}
	if got == nil {
		t.Fatal("FindByID 返回 nil")
	}
	if got.RequestJSON != wantReq {
		t.Fatalf("FindByID.RequestJSON 不符\n got=%q\nwant=%q", got.RequestJSON, wantReq)
	}

	// 读路径 2：ListByRun（run-stats 的 latestModelRequest 走这条）
	list, err := nodeRuns.ListByRun(run.ID)
	if err != nil {
		t.Fatalf("ListByRun: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("ListByRun 应返回 1 条，got %d", len(list))
	}
	if list[0].RequestJSON != wantReq {
		t.Fatalf("ListByRun.RequestJSON 不符\n got=%q\nwant=%q", list[0].RequestJSON, wantReq)
	}

	// 读路径 3：Update 改写 request_json 后仍能读回（model 节点执行完才写该列）。
	updated := `{"model":"gpt-test-2","messages":[],"temperature":0,"stream":true}`
	list[0].RequestJSON = updated
	if _, err := nodeRuns.Update(list[0]); err != nil {
		t.Fatalf("Update: %v", err)
	}
	again, err := nodeRuns.FindByID(created.ID)
	if err != nil {
		t.Fatalf("FindByID after update: %v", err)
	}
	if again.RequestJSON != updated {
		t.Fatalf("Update 后 RequestJSON 不符\n got=%q\nwant=%q", again.RequestJSON, updated)
	}
}
