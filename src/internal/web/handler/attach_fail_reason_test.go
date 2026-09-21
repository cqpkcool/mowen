package handler

import (
	"encoding/json"
	"testing"
	"time"

	impldao "github.com/mowen/mowen-go/src/internal/dao/impl"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// TestAttachFailReason 隔离验证：DAO 有 run（含 error_msg）时，attachFailReason 把 errorMsg 写进任务 JSON。
// 若本测试过而 E2E 不过，则问题在 HTTP 装配（loopRuns 未注入）而非数据层。
func TestAttachFailReason(t *testing.T) {
	dir := t.TempDir()
	ds, err := impldao.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()
	db.SetMaxOpenConns(4)

	wid := "w-afr"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`, wid, "t", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(
		`INSERT INTO agentloop_graphs(worker_id, enabled, mode, status, layout_version, loop_type, updated_at)
		 VALUES(?,?,?,?,?,?,?)`, wid, 1, "strict", "idle", 0, "standard", now); err != nil {
		t.Fatal(err)
	}
	_, _, _, runs, _ := loopdao.NewSqliteLoopDaos(db)
	if _, err := runs.Create(&loopdao.LoopRun{
		WorkerID: wid, Task: "验证", Mode: "strict", Status: "error",
		StartedAt: now, EndedAt: now + 1, TotalCalls: 1,
		ErrorMsg:  `HTTP 400 {"error":{"message":"No user query found"}}`,
		CreatedAt: now, TaskID: "task-afr",
	}); err != nil {
		t.Fatal(err)
	}

	obj := jsonx.NewObject()
	attachFailReason(runs, obj, "task-afr", "failed")
	b, _ := json.Marshal(obj)
	t.Logf("obj=%s", string(b))
	s := string(b)
	if !contains(s, `"errorMsg"`) || !contains(s, "No user query found") {
		t.Fatalf("attachFailReason 未写入 errorMsg: %s", s)
	}
	// 非 failed 任务不应写 errorMsg
	obj2 := jsonx.NewObject()
	attachFailReason(runs, obj2, "task-afr", "done")
	b2, _ := json.Marshal(obj2)
	if contains(string(b2), `"errorMsg"`) {
		t.Fatalf("非 failed 任务不应携带 errorMsg: %s", string(b2))
	}
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
