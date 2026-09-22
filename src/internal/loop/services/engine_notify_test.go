package services_test

import (
	"sync"
	"testing"
	"time"

	impl "github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// TestLoopStatusNotifyReflectsPersistedStatus 守住「停止后画布仍显示运行中」的服务端一半：
// 引擎改完画布展示态必须广播一次，且广播时库里落的**已经是新值**。
//
// 聊天主链路的 run 不经过 web 层 handler，历史上没有任何人替它发 agent_loops 事件，
// 于是开着的画布弹窗收不到刷新，停完仍停在「运行中：只读」。前端拿到通知后会立刻 GET 回读，
// 所以「先落库、后广播」是硬顺序——反了就会回读到旧状态，锁照样慢一拍。
func TestLoopStatusNotifyReflectsPersistedStatus(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()
	db.SetMaxOpenConns(4)

	wid := "w-notify"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "notify-worker", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	loops, nodes, edges, runs, nodeRuns := loopdao.NewSqliteLoopDaos(db)

	type notify struct {
		workerID  string
		status    string
		persisted string // 回调当场从库里读到的 status，用于验「先写后推」
	}
	var mu sync.Mutex
	var got []notify

	eng := services.NewEngine(services.Deps{
		Agent:    &fakeAgentLoop{ls: &scriptedLS{}},
		Workers:  &fakeWorkers{w: &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}},
		Sessions: &fakeSessions{},
		Loops:    loops, Nodes: nodes, Edges: edges, Runs: runs, NodeRuns: nodeRuns,
		NotifyLoopStatus: func(workerID, status string) {
			persisted := ""
			if g, e := loops.GetByWorker(workerID); e == nil && g != nil {
				persisted = g.Status
			}
			mu.Lock()
			got = append(got, notify{workerID: workerID, status: status, persisted: persisted})
			mu.Unlock()
		},
	}, services.DefaultParams())

	if _, err := eng.RunForWorker(wid, "任务", "", services.RunOptions{}); err != nil {
		t.Fatalf("运行失败: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(got) != 2 {
		t.Fatalf("期望恰好 2 次展示态广播（running → idle），实际=%d 项=%+v", len(got), got)
	}
	want := []string{loopdao.LoopStatusRunning, loopdao.LoopStatusIdle}
	for i, n := range got {
		if n.status != want[i] {
			t.Fatalf("第 %d 次广播状态错：期望 %s，实际 %s（%+v）", i+1, want[i], n.status, n)
		}
		if n.persisted != n.status {
			t.Fatalf("第 %d 次广播（status=%s）时库里仍是 %s —— 必须先落库再广播，前端会立刻回读",
				i+1, n.status, n.persisted)
		}
		if n.workerID != wid {
			t.Fatalf("第 %d 次广播的 workerID=%s，应为 %s（事件要按 worker 投递给前端）", i+1, n.workerID, wid)
		}
	}
}
