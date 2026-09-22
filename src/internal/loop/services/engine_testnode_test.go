package services_test

import (
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/dao/impl"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// traceScriptedLS 复刻 scriptedLS 但额外实现 chatRequestExposer：让测试能断言「提交了什么请求」。
type traceScriptedLS struct {
	scriptedLS
	lastReq *model.ChatRequest
}

func (s *traceScriptedLS) ModelStep(userText string) (*model.ChatResponse, error) {
	s.n++
	s.calls = append(s.calls, "model#"+itoa(s.n))
	// 记录一次“提交给下游”的请求（真实链路里由 loopSessionState.lastReq 暴露，这里等价的受控实现）。
	s.lastReq = &model.ChatRequest{
		Model:    "fake-model",
		Messages: []model.ChatMessage{model.UserMessage(userText)},
	}
	if s.n == 1 {
		return &model.ChatResponse{Content: "让我查一下", ToolCalls: []model.ToolCall{{ID: "c1", Name: "search", Arguments: "{}"}}}, nil
	}
	return &model.ChatResponse{Content: "最终答案"}, nil
}

// LastRequest 满足 engine_testnode 的 chatRequestExposer 探针接口。
func (s *traceScriptedLS) LastRequest() *model.ChatRequest { return s.lastReq }

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	buf := [20]byte{}
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// TestEngineTestNodeModel 验证单节点测试：从入口跑到第一个 model 节点即停止，
// 返回该节点的「提交/返回/流入」数据，且不落库（Persist=false）。
func TestEngineTestNodeModel(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()
	db.SetMaxOpenConns(4)

	wid := "w-test"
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

	ls := &traceScriptedLS{}
	agent := &fakeAgentLoop{ls: ls}
	w := &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}
	workers := &fakeWorkers{w: w}
	sessions := &fakeSessions{}

	eng := services.NewEngine(services.Deps{
		Agent: agent, Workers: workers, Sessions: sessions,
		Loops: g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, services.DefaultParams())

	// 找到默认画布里的 model 节点（start→model→branch→tools→end）。
	nodes, _ := n.ListByWorker(wid)
	var modelNodeID string
	for _, nd := range nodes {
		if nd.Type == loopdao.LoopNodeModel {
			modelNodeID = nd.ID
			break
		}
	}
	if modelNodeID == "" {
		t.Fatal("未找到 model 节点")
	}

	res, err := eng.TestNode(wid, modelNodeID, "帮我查天气")
	if err != nil {
		t.Fatalf("TestNode error: %v", err)
	}
	if !res.Reached {
		t.Fatalf("应走到 model 节点，reached=%v err=%s", res.Reached, res.Error)
	}
	if res.NodeType != loopdao.LoopNodeModel {
		t.Fatalf("聚焦节点类型应为 model，实际=%s", res.NodeType)
	}
	// 路径应含 start 与 model 两个节点。
	if len(res.Path) != 2 {
		t.Fatalf("路径应含 2 个节点（start+model），实际=%d", len(res.Path))
	}
	// 提交了请求（model 节点的 submitted 含 model 字段）。
	if res.Submitted.Get("model") == nil {
		t.Fatalf("model 节点 submitted 应含 model 字段，实际=%v", res.Submitted.JSON())
	}
	// 返回了内容。
	if res.Returned.Get("content") == nil {
		t.Fatalf("model 节点 returned 应含 content，实际=%v", res.Returned.JSON())
	}
	// 流入下个节点的数据应包含 output + toolCalls。
	if res.Flowing.Get("output") == nil || res.Flowing.Get("toolCalls") == nil {
		t.Fatalf("model 节点 flowing 应含 output/toolCalls，实际=%v", res.Flowing.JSON())
	}
	// 非持久化：不应产生任何运行记录。
	allRuns, _ := r.ListByWorker(wid)
	if len(allRuns) != 0 {
		t.Fatalf("TestNode 不应落库运行记录，实际有 %d 条", len(allRuns))
	}
}

// TestEngineTestNodeReachesEnd 验证：从入口一路跑到 end 节点的全路径追踪。
func TestEngineTestNodeReachesEnd(t *testing.T) {
	dir := t.TempDir()
	ds, err := impl.NewDataStore(dir + "/app.db")
	if err != nil {
		t.Fatal(err)
	}
	defer ds.Close()
	db := ds.DB()
	db.SetMaxOpenConns(4)

	wid := "w-end"
	now := time.Now().UnixMilli()
	if _, err := db.Exec(
		`INSERT INTO workers(id,name,role,system_prompt,enabled,model_config_json,mode,created_at,updated_at)
		 VALUES(?,?,?,?,?,?,?,?,?)`,
		wid, "t", "assistant", "sys", 1, "{}", "agent", now, now); err != nil {
		t.Fatal(err)
	}
	g, n, e, r, rn := loopdao.NewSqliteLoopDaos(db)
	if err := loopdao.SeedDefaultAgentLoop(db, wid, loopdao.WorkerConfig{}); err != nil {
		t.Fatal(err)
	}
	ls := &traceScriptedLS{}
	agent := &fakeAgentLoop{ls: ls}
	workers := &fakeWorkers{w: &daosvc.Worker{ID: wid, Name: "t", Mode: "assistant", ModelConfig: "{}"}}
	sessions := &fakeSessions{}
	eng := services.NewEngine(services.Deps{
		Agent: agent, Workers: workers, Sessions: sessions,
		Loops: g, Nodes: n, Edges: e, Runs: r, NodeRuns: rn,
	}, services.DefaultParams())

	nodes, _ := n.ListByWorker(wid)
	var endNodeID string
	for _, nd := range nodes {
		if nd.Type == loopdao.LoopNodeEnd {
			endNodeID = nd.ID
		}
	}
	res, err := eng.TestNode(wid, endNodeID, "任务")
	if err != nil {
		t.Fatalf("TestNode error: %v", err)
	}
	if !res.Reached {
		t.Fatalf("应走到 end 节点，reached=%v err=%s", res.Reached, res.Error)
	}
	// 默认画布路径：start→model→branch→tools→压缩→model→branch→end，共 8 节点。
	// 逐元素断言而不是只数长度：压缩节点曾被试跑探针（tracingSession）挡住——探针没转发 CompactContext
	// 时它会报错，而 TestNode 遇错即中断，于是它下游的所有节点都再也试跑不到，路径只会在末尾少一截。
	wantTypes := []string{
		loopdao.LoopNodeStart, loopdao.LoopNodeModel, loopdao.LoopNodeBranch, loopdao.LoopNodeTools,
		loopdao.LoopNodeCompact, loopdao.LoopNodeModel, loopdao.LoopNodeBranch, loopdao.LoopNodeEnd,
	}
	if len(res.Path) != len(wantTypes) {
		t.Fatalf("期望 %d 个节点路径，实际=%d", len(wantTypes), len(res.Path))
	}
	for i, want := range wantTypes {
		if res.Path[i].NodeType != want {
			t.Fatalf("路径第 %d 个节点类型=%s want %s（整条=%v）", i, res.Path[i].NodeType, want, pathTypes(res.Path))
		}
	}
}

func pathTypes(p []*services.NodeIOTrace) []string {
	out := make([]string, 0, len(p))
	for _, t := range p {
		out = append(out, t.NodeType)
	}
	return out
}
