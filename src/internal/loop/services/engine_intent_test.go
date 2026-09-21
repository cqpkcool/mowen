package services_test

import (
	"strings"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// intentRouteLS 受控会话：按 prompt 内容区分「意图分类调用」与「业务流程模型调用」，
// 使一个 fake 会话即可驱动 start→intent→{修复流|咨询流}→end 的整张画布。
type intentRouteLS struct {
	label string // 分类返回的意图标签
	seq   []string
}

func (s *intentRouteLS) ModelStep(userText string) (*model.ChatResponse, error) {
	if strings.Contains(userText, "归类到以下意图标签") {
		s.seq = append(s.seq, "intent")
		return &model.ChatResponse{Content: `{"intent":"` + s.label + `"}`}, nil
	}
	s.seq = append(s.seq, "model")
	return &model.ChatResponse{Content: "答案"}, nil
}
func (s *intentRouteLS) ToolStep(calls []model.ToolCall) (bool, string, error) { return false, "", nil }
func (s *intentRouteLS) SessionID() string                                     { return "sess-intent" }
func (s *intentRouteLS) Close()                                                {}

// newIntentCanvasEngine 搭一张最小意图分流画布并返回引擎与节点运行 dao：
//
//	start → intent ─(intent=修复)→ fix → end
//	              └(intent=咨询 / 未识别走 default)→ chat → end
func newIntentCanvasEngine(t *testing.T, label string) (*services.Engine, func(runID string) []*loopdao.LoopNodeRun, *intentRouteLS, *[]agentsvc.AgentEvent, map[string]string) {
	t.Helper()
	ds, err := impl.NewDataStore(t.TempDir() + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ds.Close() })
	db := ds.DB()
	db.SetMaxOpenConns(4) // 与其余画布测试同因：纯 CPU 回环写避开 Windows WAL 单句柄竞争

	wid := "w-intent"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "intent-worker", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	loops, nodes, edges, runDao, nodeRuns := loopdao.NewSqliteLoopDaos(db)
	if _, err := loops.Upsert(&loopdao.AgentLoop{WorkerID: wid, Enabled: true, Mode: "agent", MaxIterations: 0}); err != nil {
		t.Fatal(err)
	}

	// 先建两个下游流程节点拿到 id，再建引用它们的 intent 节点（分支条件按节点 id 连边）。
	fix, err := nodes.Create(&loopdao.LoopNode{WorkerID: wid, Type: loopdao.LoopNodeModel, TaskDesc: "修复流程"})
	if err != nil {
		t.Fatal(err)
	}
	chat, err := nodes.Create(&loopdao.LoopNode{WorkerID: wid, Type: loopdao.LoopNodeModel, TaskDesc: "咨询流程"})
	if err != nil {
		t.Fatal(err)
	}
	start, err := nodes.Create(&loopdao.LoopNode{WorkerID: wid, Type: loopdao.LoopNodeStart, TaskDesc: "开始"})
	if err != nil {
		t.Fatal(err)
	}
	end, err := nodes.Create(&loopdao.LoopNode{WorkerID: wid, Type: loopdao.LoopNodeEnd, TaskDesc: "结束"})
	if err != nil {
		t.Fatal(err)
	}
	cond := `{"default":"` + chat.ID + `","rules":[` +
		`{"type":"intent","is":"修复","to":"` + fix.ID + `"},` +
		`{"type":"intent","is":"咨询","to":"` + chat.ID + `"}]}`
	in, err := nodes.Create(&loopdao.LoopNode{
		WorkerID: wid, Type: loopdao.LoopNodeIntent, TaskDesc: "按意图分流", BranchCondJSON: cond,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{start.ID, in.ID}, {in.ID, fix.ID}, {in.ID, chat.ID},
		{fix.ID, end.ID}, {chat.ID, end.ID},
	} {
		if _, err := edges.Create(&loopdao.LoopEdge{WorkerID: wid, FromNode: pair[0], ToNode: pair[1]}); err != nil {
			t.Fatal(err)
		}
	}

	ls := &intentRouteLS{label: label}
	events := &[]agentsvc.AgentEvent{}
	eng := services.NewEngine(services.Deps{
		Agent:    &fakeAgentLoop{ls: ls},
		Workers:  &fakeWorkers{w: &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}},
		Sessions: &fakeSessions{},
		Loops:    loops, Nodes: nodes, Edges: edges, Runs: runDao,
		NodeRuns: nodeRuns,
	}, services.DefaultParams())
	return eng, func(runID string) []*loopdao.LoopNodeRun {
		list, err := nodeRuns.ListByRun(runID)
		if err != nil {
			t.Fatal(err)
		}
		return list
	}, ls, events, map[string]string{"fix": fix.ID, "chat": chat.ID, "intent": in.ID}
}

// TestIntentNodeRoutesByLabel 意图标签命中规则时走对应流程，且路由决策以 EDGE_TAKEN 下发（误路由需可见）。
func TestIntentNodeRoutesByLabel(t *testing.T) {
	eng, runs, ls, events, ids := newIntentCanvasEngine(t, "修复")
	run, err := eng.RunForWorker("w-intent", "登录接口 500 了，帮我修", "", services.RunOptions{
		Publish: func(ev agentsvc.AgentEvent) { *events = append(*events, ev) },
	})
	if err != nil {
		t.Fatalf("RunForWorker: %v", err)
	}
	if run.Status != loopdao.LoopStatusDone {
		t.Fatalf("期望 done，实际 %s err=%s", run.Status, run.ErrorMsg)
	}
	visited := map[string]string{}
	for _, nr := range runs(run.ID) {
		visited[nr.NodeID] = nr.Status
	}
	if len(visited) != 4 {
		t.Fatalf("应执行 start/intent/修复流程/结束 共 4 个节点，实际 %v", visited)
	}
	if _, ok := visited[ids["fix"]]; !ok {
		t.Fatalf("标签「修复」应进修复流程，实际访问 %v", visited)
	}
	if _, ok := visited[ids["chat"]]; ok {
		t.Fatalf("标签「修复」不应触达咨询流程，实际访问 %v", visited)
	}
	if want := []string{"intent", "model"}; strings.Join(ls.seq, ",") != strings.Join(want, ",") {
		t.Fatalf("期望调用序列 %v，实际 %v", want, ls.seq)
	}
	label, reason, ok := findEdgeTaken(events, run.ID)
	if !ok {
		t.Fatalf("intent 节点应下发 EDGE_TAKEN，实际事件 %d 条", len(*events))
	}
	if label != "意图:修复" {
		t.Fatalf("连线标签期望「意图:修复」，实际 %q", label)
	}
	if !strings.Contains(reason, "修复") {
		t.Fatalf("理由应含命中详情，实际 %q", reason)
	}
}

// TestIntentNodeUnknownLabelFallsBack 未识别意图（标签不在候选集）走 default 边，而不是卡死或报错。
func TestIntentNodeUnknownLabelFallsBack(t *testing.T) {
	eng, runs, _, events, ids := newIntentCanvasEngine(t, "写首诗") // 标签集外
	run, err := eng.RunForWorker("w-intent", "随便", "", services.RunOptions{
		Publish: func(ev agentsvc.AgentEvent) { *events = append(*events, ev) },
	})
	if err != nil {
		t.Fatalf("RunForWorker: %v", err)
	}
	if run.Status != loopdao.LoopStatusDone {
		t.Fatalf("期望 done，实际 %s err=%s", run.Status, run.ErrorMsg)
	}
	label, _, ok := findEdgeTaken(events, run.ID)
	if !ok {
		t.Fatalf("未识别时仍应下发 EDGE_TAKEN（default 兜底也要可见）")
	}
	if label != "默认" {
		t.Fatalf("未识别意图应标记为默认边，实际 %q", label)
	}
	// 未识别 → default 边 → 咨询流程被执行、修复流程不被触达。
	visited := map[string]bool{}
	for _, nr := range runs(run.ID) {
		visited[nr.NodeID] = true
	}
	if !visited[ids["chat"]] || visited[ids["fix"]] {
		t.Fatalf("未识别意图应只走 default 目标（咨询流程），实际 %v", visited)
	}
}

func findEdgeTaken(events *[]agentsvc.AgentEvent, runID string) (label, reason string, ok bool) {
	for _, ev := range *events {
		if ev.Name != agentsvc.EDGE_TAKEN || ev.Data.Str("runId") != runID {
			continue
		}
		return ev.Data.Str("label"), ev.Data.Str("reason"), true
	}
	return "", "", false
}
