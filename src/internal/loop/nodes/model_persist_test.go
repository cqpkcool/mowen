package nodes

import (
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// hookLS 复刻底层 loopSessionState 的「提交前回调」能力与时序：
// ModelStep 内先组装请求 → 触发 SetOnModelSubmit（提交前落库点）→ 等模型返回。
type hookLS struct {
	onModelSubmit func(*model.ChatRequest)
	submitted     *model.ChatRequest
	// preHook 在触发提交回调之前调用（此刻应尚未落库）。
	preHook func()
	// postHook 在触发提交回调之后、ModelStep 返回之前调用（此刻应已落库）。
	postHook func()
}

func (s *hookLS) SetOnModelSubmit(fn func(*model.ChatRequest)) { s.onModelSubmit = fn }
func (s *hookLS) LastRequest() *model.ChatRequest              { return s.submitted }
func (s *hookLS) ModelStep(userText string) (*model.ChatResponse, error) {
	req := &model.ChatRequest{
		Model:    "fake-model",
		Messages: []model.ChatMessage{model.UserMessage(userText)},
	}
	s.submitted = req
	if s.preHook != nil {
		s.preHook()
	}
	// 真实实现（loopSessionState.ModelStep）在此处触发回调，之后才 callModelWithRetry。
	if s.onModelSubmit != nil {
		s.onModelSubmit(req)
	}
	if s.postHook != nil {
		s.postHook()
	}
	return &model.ChatResponse{Content: "ok"}, nil
}
func (s *hookLS) ToolStep([]model.ToolCall) (bool, string, error) { return false, "", nil }
func (s *hookLS) SessionID() string                               { return "sess" }
func (s *hookLS) Close()                                          {}

// TestModelExecutorPersistsRequestBeforeSubmit 锁定「提交前即时落库」：
// 模型尚未返回时，request_json 就已经通过 PersistNodeRun 写库——
// 这是调试面板能在模型生成期间（乃至任务被中途停止时）查到数据的直接依据。
func TestModelExecutorPersistsRequestBeforeSubmit(t *testing.T) {
	var persistedJSON string
	persistedAtEntry := "<unset>"
	persistedAfterSubmit := "<unset>"

	ls := &hookLS{}
	ls.preHook = func() { persistedAtEntry = persistedJSON }
	ls.postHook = func() { persistedAfterSubmit = persistedJSON }

	taskInjected := false
	lastOutput := ""
	lastToolCalls := []model.ToolCall{}
	calls := 0
	ctx := &NodeContext{
		Node:          &loopdao.LoopNode{ID: "n1", Type: loopdao.LoopNodeModel},
		NodeRun:       &loopdao.LoopNodeRun{ID: "nr1", RunID: "r1"},
		Run:           &loopdao.LoopRun{ID: "r1", WorkerID: "w1"},
		LS:            ls,
		Req:           &agentsvc.AgentRequest{Model: cfg.DefaultModelConfig()},
		Task:          "hello",
		TaskInjected:  &taskInjected,
		LastOutput:    &lastOutput,
		LastToolCalls: &lastToolCalls,
		Calls:         &calls,
		NowMs:         func() int64 { return 123 },
		Persist:       true,
		PersistNodeRun: func(nr *loopdao.LoopNodeRun) {
			persistedJSON = nr.RequestJSON
		},
	}

	out, finish, err := (&ModelExecutor{}).Execute(ctx)
	if err != nil {
		t.Fatalf("Execute 不应返回 error，实际 %v", err)
	}
	if finish != "passed" || out != "ok" {
		t.Fatalf("期望 (ok,passed)，实际 (%q,%q)", out, finish)
	}
	if persistedAtEntry != "" {
		t.Fatalf("提交前不应已有落库，实际 %q", persistedAtEntry)
	}
	if persistedAfterSubmit == "" || persistedAfterSubmit == "{}" {
		t.Fatalf("模型返回前应已落库 request_json，实际 %q（落库仍发生在节点结束时）", persistedAfterSubmit)
	}
	if ctx.NodeRun.RequestJSON == "" {
		t.Fatalf("NodeRun.RequestJSON 应被填入")
	}
}

// TestModelExecutorNoPersistInTestMode 验证节点测试模式（Persist=false）下不落库。
func TestModelExecutorNoPersistInTestMode(t *testing.T) {
	persisted := 0
	ls := &hookLS{}
	taskInjected := false
	lastOutput := ""
	lastToolCalls := []model.ToolCall{}
	calls := 0
	ctx := &NodeContext{
		Node:          &loopdao.LoopNode{ID: "n1", Type: loopdao.LoopNodeModel},
		NodeRun:       &loopdao.LoopNodeRun{ID: "nr1", RunID: "r1"},
		Run:           &loopdao.LoopRun{ID: "r1", WorkerID: "w1"},
		LS:            ls,
		Req:           &agentsvc.AgentRequest{Model: cfg.DefaultModelConfig()},
		Task:          "hello",
		TaskInjected:  &taskInjected,
		LastOutput:    &lastOutput,
		LastToolCalls: &lastToolCalls,
		Calls:         &calls,
		NowMs:         func() int64 { return 123 },
		Persist:       false,
		PersistNodeRun: func(nr *loopdao.LoopNodeRun) {
			persisted++
		},
	}
	if _, _, err := (&ModelExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("Execute 不应返回 error，实际 %v", err)
	}
	if persisted != 0 {
		t.Fatalf("Persist=false（节点测试）时不应落库，实际落库 %d 次", persisted)
	}
}
