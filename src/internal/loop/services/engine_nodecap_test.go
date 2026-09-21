package services_test

import (
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// newBranchCycleEngine 搭一张「一圈都不调模型」的死循环画布，专门用来测节点执行次数熔断：
//
//	start → b1 ⇄ b2   （两个 branch 节点各配一条 always 边互指）
//	      ↘ end        （b1 另有一条走不到的出边）
//
// 这种循环 calls 永远不增长，callLimit / timeLimit 之外的闸门全都触发不了，只有 nodeCap 能拦。
//
// 那条 b1→end 边运行时永远走不到（always 规则先命中），但画布必须「入口可达 end」才通过
// ValidateForRun——否则 ensureRunnableGraph 会判定画布损坏、直接删掉换成内置默认画布，
// 测的就不是这张图了。
func newBranchCycleEngine(t *testing.T, params services.Params) (*services.Engine, func(runID string) []*loopdao.LoopNodeRun) {
	t.Helper()
	// 保留运行记录：RunRetention=0 会让 finalizeRun 末尾的 Prune 把该 worker 的 run（连同级联的
	// node_run）全部删掉，下面的 ListByRun 断言就读不到东西了。
	if params.RunRetention <= 0 {
		params.RunRetention = 20
	}
	ds, err := impl.NewDataStore(t.TempDir() + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ds.Close() })
	db := ds.DB()
	db.SetMaxOpenConns(4) // 与其余画布测试同因：纯 CPU 回环写避开 Windows WAL 单句柄竞争

	wid := "w-cycle"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "cycle-worker", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	loops, nodes, edges, runDao, nodeRuns := loopdao.NewSqliteLoopDaos(db)
	if _, err := loops.Upsert(&loopdao.AgentLoop{WorkerID: wid, Enabled: true, Mode: "agent", MaxIterations: 0}); err != nil {
		t.Fatal(err)
	}

	start, err := nodes.Create(&loopdao.LoopNode{WorkerID: wid, Type: loopdao.LoopNodeStart, TaskDesc: "开始"})
	if err != nil {
		t.Fatal(err)
	}
	// 两个 branch 节点各配一条 always 边互指：branch 规则按节点 id 连边，故先建 b2 再回填它的规则。
	b2, err := nodes.Create(&loopdao.LoopNode{WorkerID: wid, Type: loopdao.LoopNodeBranch, TaskDesc: "分支2"})
	if err != nil {
		t.Fatal(err)
	}
	b1, err := nodes.Create(&loopdao.LoopNode{
		WorkerID: wid, Type: loopdao.LoopNodeBranch, TaskDesc: "分支1",
		BranchCondJSON: `{"rules":[{"type":"always","to":"` + b2.ID + `"}]}`,
	})
	if err != nil {
		t.Fatal(err)
	}
	b2.BranchCondJSON = `{"rules":[{"type":"always","to":"` + b1.ID + `"}]}`
	if _, err := nodes.Update(b2); err != nil {
		t.Fatalf("回写 b2 的 always 规则失败: %v", err)
	}
	end, err := nodes.Create(&loopdao.LoopNode{WorkerID: wid, Type: loopdao.LoopNodeEnd, TaskDesc: "结束"})
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{start.ID, b1.ID}, {b1.ID, b2.ID}, {b2.ID, b1.ID}, {b1.ID, end.ID}} {
		if _, err := edges.Create(&loopdao.LoopEdge{WorkerID: wid, FromNode: pair[0], ToNode: pair[1]}); err != nil {
			t.Fatal(err)
		}
	}

	eng := services.NewEngine(services.Deps{
		Agent:    &fakeAgentLoop{ls: &scriptedLS{}},
		Workers:  &fakeWorkers{w: &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}},
		Sessions: &fakeSessions{},
		Loops:    loops, Nodes: nodes, Edges: edges, Runs: runDao,
		NodeRuns: nodeRuns,
	}, params)
	return eng, func(runID string) []*loopdao.LoopNodeRun {
		list, err := nodeRuns.ListByRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
}

// TestBranchCycleFiresExecFuse 熔断必须真的拦得住无模型死循环，且放行量随画布宽度放大（3 节点 → 8 倍调用预算）。
func TestBranchCycleFiresExecFuse(t *testing.T) {
	// callLimit=3、画布 4 个节点（factor 取最小值 8）→ 熔断在 24 次节点执行处收口。
	eng, runs := newBranchCycleEngine(t, services.Params{CallLimit: 3, TimeLimitMs: 60000})
	run, err := eng.RunForWorker("w-cycle", "任务", "", services.RunOptions{})
	if err != nil {
		t.Fatalf("RunForWorker: %v", err)
	}
	if run.Status != loopdao.LoopStatusLimit {
		t.Fatalf("无模型死循环应被节点执行熔断判 limit，实际 %s err=%s", run.Status, run.ErrorMsg)
	}
	if !strings.Contains(run.ErrorMsg, "节点执行次数") {
		t.Fatalf("退出原因应标注节点执行次数超限，实际 %q", run.ErrorMsg)
	}
	// 关键回归点：旧实现 nodeCap==callLimit，这里会在第 3 次执行就被杀掉。
	if got := len(runs(run.ID)); got != 24 {
		t.Fatalf("熔断应在 24 次节点执行处收口（callLimit×factor=3×8），实际执行 %d 次", got)
	}
}

// TestExecLimitConfigOverridesDerivation ai.loop.maxNodeExecs / worker.loopMaxNodeExecs 配了就以它为准。
func TestExecLimitConfigOverridesDerivation(t *testing.T) {
	eng, runs := newBranchCycleEngine(t, services.Params{CallLimit: 3, TimeLimitMs: 60000, ExecLimit: 6})
	run, err := eng.RunForWorker("w-cycle", "任务", "", services.RunOptions{})
	if err != nil {
		t.Fatalf("RunForWorker: %v", err)
	}
	if run.Status != loopdao.LoopStatusLimit {
		t.Fatalf("期望 limit，实际 %s", run.Status)
	}
	if got := len(runs(run.ID)); got != 6 {
		t.Fatalf("显式 ExecLimit=6 应精确生效，实际执行 %d 次", got)
	}
}

// TestUnlimitedCallLimitDoesNotAbortImmediately callLimit=0 表示「不限调用次数」，此时推导出的
// nodeCap 也是 0 = 不封顶。旧代码里 0 会被当成「上限为 0」，第一次执行就 execCount>nodeCap，
// 于是整张画布一步都跑不动——这里锁住这个边界：只能由时长上限收口。
func TestUnlimitedCallLimitDoesNotAbortImmediately(t *testing.T) {
	eng, runs := newBranchCycleEngine(t, services.Params{CallLimit: 0, TimeLimitMs: 300})
	run, err := eng.RunForWorker("w-cycle", "任务", "", services.RunOptions{})
	if err != nil {
		t.Fatalf("RunForWorker: %v", err)
	}
	if strings.Contains(run.ErrorMsg, "节点执行次数") {
		t.Fatalf("callLimit=0（不限）时不该有节点执行熔断，实际 err=%q", run.ErrorMsg)
	}
	if run.Status != loopdao.LoopStatusLimit {
		t.Fatalf("应由时长上限收口为 limit，实际 %s err=%s", run.Status, run.ErrorMsg)
	}
	if got := len(runs(run.ID)); got <= 24 {
		t.Fatalf("不封顶时应远跑过推导值 24 次，实际 %d 次", got)
	}
}
