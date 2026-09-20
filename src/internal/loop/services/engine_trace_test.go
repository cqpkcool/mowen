package services_test

import (
	"sync"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// TestEngineEmitsTraceEvents 验证 agent loop 引擎在驱动默认画布时，实时下发执行轨迹事件：
//   - node_run：每个非 [开始] 节点进入/结束各下发一次（规则 R1：[开始] 不下发）；
//   - edge_taken：branch 节点命中「有工具 / 无工具」两条出边时分别下发（FR-4 / §3）。
//
// 复用 engine_loop_test.go 的 scriptedLS / fakeAgentLoop：首轮 model 产出工具调用→走 tools 回环→
// 次轮 model 无工具调用→走 end，从而覆盖两种分支走向。
func TestEngineEmitsTraceEvents(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()
	db.SetMaxOpenConns(4) // 同 engine_loop_test：受控 LoopSession 瞬时返回，放开连接池规避 WAL 单句柄竞争

	wid := "w-trace"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "test-worker", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	g, n, e, r, rn := loopdao.NewSqliteLoopDaos(db)
	if err := loopdao.SeedDefaultAgentLoop(db, wid, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}

	ls := &scriptedLS{}
	agent := &fakeAgentLoop{ls: ls}
	w := &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}
	workers := &fakeWorkers{w: w}
	sessions := &fakeSessions{}

	var mu sync.Mutex
	var events []agentsvc.AgentEvent
	publish := func(ev agentsvc.AgentEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}

	eng := services.NewEngine(services.Deps{
		Agent: agent, Workers: workers, Sessions: sessions,
		Loops: g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, services.DefaultParams())

	if _, err = eng.RunForWorker(wid, "任务", "", services.RunOptions{Publish: publish}); err != nil {
		t.Fatalf("RunForWorker error: %v", err)
	}

	hasStart := false
	nodeTypes := map[string]bool{}
	var edgeLabels []string
	for _, ev := range events {
		switch ev.Name {
		case agentsvc.NODE_RUN:
			nt := ev.Data.Str("nodeType")
			if nt == loopdao.LoopNodeStart {
				hasStart = true
			}
			nodeTypes[nt] = true
		case agentsvc.EDGE_TAKEN:
			edgeLabels = append(edgeLabels, ev.Data.Str("label"))
		}
	}

	if hasStart {
		t.Errorf("规则 R1 违反：[开始] 节点不应下发 node_run 事件")
	}
	for _, want := range []string{loopdao.LoopNodeModel, loopdao.LoopNodeTools, loopdao.LoopNodeBranch, loopdao.LoopNodeEnd} {
		if !nodeTypes[want] {
			t.Errorf("缺少 node_run 事件（nodeType=%s），已见=%v", want, nodeTypes)
		}
	}
	hasTool, hasNoTool := false, false
	for _, l := range edgeLabels {
		if l == "有工具" {
			hasTool = true
		}
		if l == "无工具" {
			hasNoTool = true
		}
	}
	if !hasTool {
		t.Errorf("条件分支未下发「有工具」edge_taken，labels=%v", edgeLabels)
	}
	if !hasNoTool {
		t.Errorf("条件分支未下发「无工具」edge_taken，labels=%v", edgeLabels)
	}
}
