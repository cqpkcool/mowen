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
// newTraceHarness 起一套受控引擎：默认 agent loop 画布（start→model→branch→{tools,end}，
// tools→model 回环）+ scriptedLS（首轮带工具调用、次轮无）。返回的 publish 把事件收进切片，
// 交给 RunOptions 即可（引擎可能在别的 goroutine 下发，故加锁）。
func newTraceHarness(t *testing.T, wid string) (*services.Engine, *scriptedLS, func(agentsvc.AgentEvent), *[]agentsvc.AgentEvent) {
	t.Helper()
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ds.Close() })
	db := ds.DB()
	db.SetMaxOpenConns(4) // 同 engine_loop_test：受控 LoopSession 瞬时返回，放开连接池规避 WAL 单句柄竞争

	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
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
	var mu sync.Mutex
	var events []agentsvc.AgentEvent
	eng := services.NewEngine(services.Deps{
		Agent: agent, Workers: &fakeWorkers{w: w}, Sessions: &fakeSessions{},
		Loops: g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, services.DefaultParams())
	publish := func(ev agentsvc.AgentEvent) {
		mu.Lock()
		events = append(events, ev)
		mu.Unlock()
	}
	return eng, ls, publish, &events
}

// TestEngineEmitsTraceEvents 验证 agent loop 引擎在驱动默认画布时，实时下发执行轨迹事件：
//   - node_run：每个非 [开始] 节点进入/结束各下发一次（规则 R1：[开始] 不下发）；
//   - edge_taken：branch 节点命中「有工具 / 无工具」两条出边时分别下发（FR-4 / §3）。
//
// 复用 engine_loop_test.go 的 scriptedLS / fakeAgentLoop：首轮 model 产出工具调用→走 tools 回环→
// 次轮 model 无工具调用→走 end，从而覆盖两种分支走向。
func TestEngineEmitsTraceEvents(t *testing.T) {
	eng, _, publish, events := newTraceHarness(t, "w-trace")

	if _, err := eng.RunForWorker("w-trace", "任务", "", services.RunOptions{Publish: publish}); err != nil {
		t.Fatalf("RunForWorker error: %v", err)
	}

	hasStart := false
	nodeTypes := map[string]bool{}
	var edgeLabels []string
	for _, ev := range *events {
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

// TestEngineNodeRunFramesCarryRound 锁定 node_run 帧的 round 契约（前端切「第 N / M 轮」轨迹块、
// 录制器给轨迹行打 round 都依赖它）：
//
//  1. 模型节点的 **running 帧就已带本轮号** —— ROUND 帧要等 ModelStep 开头才发（比这里晚一个
//     模型往返），若 running 帧不带号，前端只能把本轮模型节点的「开始行」画进上一块，它的
//     done 行又在新块里另起一行（同一次执行渲染两遍，且本轮推理落在上一块）；
//  2. 同一次执行的 running 与 done 帧号必须相同 —— 否则落库后节点行与输出行分属两轮，
//     刷新时会被拆到两条消息下；
//  3. 模型节点之后的分支/工具节点沿用本轮号，不提前 +1。
func TestEngineNodeRunFramesCarryRound(t *testing.T) {
	eng, _, publish, events := newTraceHarness(t, "w-round")

	if _, err := eng.RunForWorker("w-round", "任务", "", services.RunOptions{Publish: publish}); err != nil {
		t.Fatalf("RunForWorker error: %v", err)
	}

	type exec struct {
		nodeID string
		step   int
	}
	roundByKey := map[exec]int{}
	var modelRunning []int
	var afterFirstModel int = -1 // 首个模型节点之后、第二个模型节点之前那些帧的轮号
	seenModelRun := 0            // 已出现的模型 running 帧数（= 已开始的模型执行次数）
	for _, ev := range *events {
		if ev.Name != agentsvc.NODE_RUN {
			continue
		}
		d := ev.Data
		key := exec{d.Str("nodeId"), d.Int("step")}
		round := d.Int("round")
		if prev, ok := roundByKey[key]; ok && prev != round {
			t.Fatalf("节点执行 %v 的 running/done 帧轮号不一致：%d vs %d", key, prev, round)
		}
		roundByKey[key] = round
		isModel := d.Str("nodeType") == loopdao.LoopNodeModel
		if isModel && d.Str("status") == "running" {
			modelRunning = append(modelRunning, round)
			seenModelRun++
			continue
		}
		if !isModel && seenModelRun == 1 {
			if afterFirstModel < 0 {
				afterFirstModel = round
			} else if afterFirstModel != round {
				t.Fatalf("第 1 轮内的分支/工具帧轮号应一致，实际 %d vs %d", afterFirstModel, round)
			}
		}
	}

	if len(modelRunning) != 2 {
		t.Fatalf("默认画布应驱动两次模型执行（首轮带工具→回环→次轮无工具），实际 running 帧 %d 个", len(modelRunning))
	}
	if modelRunning[0] != 1 || modelRunning[1] != 2 {
		t.Fatalf("两次模型执行的 running 帧轮号应为 1、2，实际 %v（0 表示帧里根本没有 round）", modelRunning)
	}
	if afterFirstModel != 1 {
		t.Fatalf("首个模型节点之后的分支/工具帧应仍属第 1 轮，实际 %d", afterFirstModel)
	}
}
