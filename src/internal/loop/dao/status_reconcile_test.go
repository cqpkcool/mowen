package dao_test

import (
	"testing"
	"time"

	impl "github.com/mowen/mowen-go/src/internal/dao/impl"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// TestAgentLoopDao_ResetRunningToIdle 锁住开机对账：进程若在 run 中途消失（panic / kill），
// agentloop_graphs.status 会永远停在 running，而前端据它把画布锁成
// 「运行中：只读，结构不可编辑」——那张图此后再也改不动。
// 开机时进程内必然没有在飞 run，所以 running 行全部应收回 idle，其余状态一律不动。
func TestAgentLoopDao_ResetRunningToIdle(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()
	db.SetMaxOpenConns(4)

	now := time.Now().UnixMilli()
	seed := func(wid, status string) {
		if _, err := db.Exec(
			`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
			 VALUES(?,?,?,?,?,?,?,?,?)`,
			wid, wid, "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(
			`INSERT INTO agentloop_graphs(worker_id, enabled, mode, max_iterations, status, layout_version, loop_type, updated_at)
			 VALUES(?,?,?,?,?,?,?,?)`,
			wid, 1, "strict", 0, status, 0, "standard", now); err != nil {
			t.Fatal(err)
		}
	}
	seed("w-orphan", loopdao.LoopStatusRunning)
	seed("w-orphan2", loopdao.LoopStatusRunning)
	seed("w-idle", loopdao.LoopStatusIdle)
	seed("w-done", loopdao.LoopStatusDone)

	loops, _, _, _, _ := loopdao.NewSqliteLoopDaos(db)
	n, err := loops.ResetRunningToIdle()
	if err != nil {
		t.Fatalf("对账失败: %v", err)
	}
	if n != 2 {
		t.Fatalf("应只收回 2 行残留 running，实际=%d", n)
	}
	for _, tc := range []struct{ wid, want string }{
		{"w-orphan", loopdao.LoopStatusIdle},
		{"w-orphan2", loopdao.LoopStatusIdle},
		{"w-idle", loopdao.LoopStatusIdle},
		{"w-done", loopdao.LoopStatusDone}, // done/error 是终态展示，不属于在飞，不得被改写
	} {
		g, err := loops.GetByWorker(tc.wid)
		if err != nil || g == nil {
			t.Fatalf("读取 %s 失败: %v", tc.wid, err)
		}
		if g.Status != tc.want {
			t.Fatalf("%s 对账后 status=%s，应为 %s", tc.wid, g.Status, tc.want)
		}
	}

	// 幂等：没有残留时再跑一次不得报也不得改行数。
	if n2, err := loops.ResetRunningToIdle(); err != nil || n2 != 0 {
		t.Fatalf("二次对账应为 (0, nil)，实际=(%d, %v)", n2, err)
	}
}
