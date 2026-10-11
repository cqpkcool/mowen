package services_test

import (
	"database/sql"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// TestEngineAutoSeedsGraphForWorkerWithoutCanvas 是「彻底删除 DefaultAgent.Run 回退」的兜底命脉。
//
// 删除 Run 后所有对话都必须走 agentloop 画布，而历史 worker 与新建 worker 都可能没有可用画布
// （根本没有 agentloop_graphs 记录、画布被关闭、或校验不通过）。此时引擎必须自动 seeds 一份
// 可运行的默认图，而不是返回 ErrLoopDisabled 让该 worker 彻底无法对话。
//
// 覆盖两种「没有可用画布」的初始状态，断言引擎都能自愈并完成一次运行。
func TestEngineAutoSeedsGraphForWorkerWithoutCanvas(t *testing.T) {
	t.Run("无画布记录", func(t *testing.T) {
		h := newAutoSeedHarness(t, nil)
		defer h.close()

		run, err := h.eng.RunForWorker(h.wid, "任务", "", services.RunOptions{})
		if err != nil {
			t.Fatalf("无画布 worker 应能自动 seeds 后运行，实际报错: %v", err)
		}
		if run.Status != loopdao.LoopStatusDone {
			t.Fatalf("期望 run 完成(done)，实际=%s err=%s", run.Status, run.ErrorMsg)
		}
		h.assertRunnable(t)
	})

	t.Run("画布被关闭且节点被清空", func(t *testing.T) {
		h := newAutoSeedHarness(t, func(h *autoSeedHarness) {
			if err := loopdao.SeedDefaultAgentLoop(h.db, h.wid, loopdao.WorkerConfig{}); err != nil {
				t.Fatal(err)
			}
			// 置为 closed 并清空节点/连线，制造「关闭且不可用」的画布。
			if _, err := h.db.Exec(`UPDATE agentloop_graphs SET enabled=0, mode='closed' WHERE worker_id=?`, h.wid); err != nil {
				t.Fatal(err)
			}
			if _, err := h.db.Exec(`DELETE FROM agentloop_nodes WHERE worker_id=?`, h.wid); err != nil {
				t.Fatal(err)
			}
			if _, err := h.db.Exec(`DELETE FROM agentloop_edges WHERE worker_id=?`, h.wid); err != nil {
				t.Fatal(err)
			}
		})
		defer h.close()

		run, err := h.eng.RunForWorker(h.wid, "任务", "", services.RunOptions{})
		if err != nil {
			t.Fatalf("关闭的画布应被自动拉起后运行，实际报错: %v", err)
		}
		if run.Status != loopdao.LoopStatusDone {
			t.Fatalf("期望 run 完成(done)，实际=%s err=%s", run.Status, run.ErrorMsg)
		}
		h.assertRunnable(t)
	})
}

// autoSeedHarness 自动建图测试的装配：临时库 + worker 父行 + 受控 LoopSession + 画布 DAO 句柄。
type autoSeedHarness struct {
	eng   *services.Engine
	wid   string
	db    *sql.DB
	loops loopdao.AgentLoopDao
	nodes loopdao.LoopNodeDao
	edges loopdao.LoopEdgeDao
	// sessions 在 setup 里可换：引擎装配发生在 setup 之后，所以换下的替身会被真用上。
	sessions daosvc.IWorkerSessionDao
	stop     func()
}

func (h *autoSeedHarness) close() { h.stop() }

// newAutoSeedHarness 建临时库与 worker 行，可选执行 setup 破坏画布，再装配引擎。
func newAutoSeedHarness(t *testing.T, setup func(h *autoSeedHarness)) *autoSeedHarness {
	t.Helper()
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	db := ds.DB()
	// 同 engine_loop_test.go：受控 LoopSession 瞬时返回，放开连接池规避 WAL 单句柄竞争。
	db.SetMaxOpenConns(4)

	wid := "w-autoseed"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "autoseed-worker", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		ds.Close()
		t.Fatal(err)
	}

	loops, nodes, edges, runs, nodeRuns := loopdao.NewSqliteLoopDaos(db)
	h := &autoSeedHarness{
		wid: wid, db: db, loops: loops, nodes: nodes, edges: edges,
		sessions: &fakeSessions{},
		stop:     func() { ds.Close() },
	}
	if setup != nil {
		setup(h)
	}

	agent := &fakeAgentLoop{ls: &scriptedLS{}}
	w := &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}
	h.eng = services.NewEngine(services.Deps{
		Agent: agent, Workers: &fakeWorkers{w: w}, Sessions: h.sessions,
		Loops: loops, Nodes: nodes, Edges: edges, Runs: runs, NodeRuns: nodeRuns,
	}, services.DefaultParams())
	return h
}

// assertRunnable 断言画布已被自愈成可运行状态：记录存在且启用、节点/连线非空、校验通过。
func (h *autoSeedHarness) assertRunnable(t *testing.T) {
	t.Helper()
	loop, err := h.loops.GetByWorker(h.wid)
	if err != nil {
		t.Fatalf("读取画布失败: %v", err)
	}
	if loop == nil {
		t.Fatal("引擎未自动 seeds 画布记录")
	}
	if !loop.Enabled {
		t.Fatalf("自动 seeds 后画布应处于启用状态，实际 enabled=%v mode=%s", loop.Enabled, loop.Mode)
	}
	if loop.Mode == loopdao.LoopModeClosed {
		t.Fatalf("自动 seeds 后画布模式不应仍为 closed，实际 mode=%s", loop.Mode)
	}
	ns, err := h.nodes.ListByWorker(h.wid)
	if err != nil {
		t.Fatalf("读取节点失败: %v", err)
	}
	es, err := h.edges.ListByWorker(h.wid)
	if err != nil {
		t.Fatalf("读取连线失败: %v", err)
	}
	if len(ns) == 0 || len(es) == 0 {
		t.Fatalf("自动 seeds 后应有节点与连线，实际节点=%d 连线=%d", len(ns), len(es))
	}
	if v := services.ValidateForRun(loop, ns, es); len(v) > 0 {
		t.Fatalf("自动 seeds 后的画布仍校验不通过: %+v", v)
	}
}
