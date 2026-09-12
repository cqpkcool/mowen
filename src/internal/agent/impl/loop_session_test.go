package impl

import (
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// stubRegistry 实现 tsvc.ToolRegistry 的最小桩，仅满足 ApplyNodeOverride→recomputeToolSpecs 对
// SpecsWithPolicy 的调用；其余方法返回零值即可。
type stubRegistry struct{}

func (stubRegistry) Register(tsvc.Tool)                          {}
func (stubRegistry) Get(string) tsvc.Tool                        { return nil }
func (stubRegistry) List() []tsvc.Tool                           { return nil }
func (stubRegistry) ReplaceGroup(string, []tsvc.Tool) int        { return 0 }
func (stubRegistry) Specs(bool) jsonx.Array                      { return jsonx.NewArray() }
func (stubRegistry) SpecsWithPolicy(tsvc.ToolPolicy) jsonx.Array { return jsonx.NewArray() }
func (stubRegistry) Invoke(string, jsonx.Object, *tsvc.ToolContext) tsvc.ToolResult {
	return tsvc.NewToolResult("", false, "", 0)
}

// TestApplyNodeOverride 验证逐节点覆盖正确写入会话状态，且空字段回落到 worker 基线（而非上一节点覆盖）。
func TestApplyNodeOverride(t *testing.T) {
	base := config.DefaultModelConfig()
	base.Provider, base.Model, base.BaseURL = "p0", "base-m", "http://base"

	s := &loopSessionState{
		agent:           &DefaultAgent{tools: stubRegistry{}},
		req:             &agentsvc.AgentRequest{Worker: &daosvc.Worker{SystemPrompt: "worker-default"}, Session: &daosvc.WorkerSession{ID: "s1"}, Model: base, Mode: "assistant"},
		baseModel:       base,
		baseMode:        "assistant",
		effSystemPrompt: "worker-default",
	}

	// 1) 覆盖 system prompt + mode。
	s.ApplyNodeOverride(&agentsvc.NodeModelOverride{SystemPrompt: "NODE-SYS", Mode: "plan"})
	if s.effSystemPrompt != "NODE-SYS" {
		t.Fatalf("effSystemPrompt 应为 NODE-SYS，实际 %q", s.effSystemPrompt)
	}
	if s.req.Mode != "plan" {
		t.Fatalf("Mode 应为 plan，实际 %q", s.req.Mode)
	}

	// 2) 回落基线：覆盖项为空时应回落 worker 默认，而非继承上一步的 NODE-SYS/plan。
	s.ApplyNodeOverride(&agentsvc.NodeModelOverride{})
	if s.effSystemPrompt != "worker-default" {
		t.Fatalf("回落 effSystemPrompt 应为 worker-default，实际 %q", s.effSystemPrompt)
	}
	if s.req.Mode != "assistant" {
		t.Fatalf("回落 Mode 应为 assistant，实际 %q", s.req.Mode)
	}
}

// TestBuildChatRequestUsesSystemPrompt 验证传给模型的最终请求包含「生效系统提示词」——
// 即 ApplyNodeOverride 设置 effSystemPrompt 后，ModelStep 透传给 buildChatRequest 的提示词真正到达模型端。
func TestBuildChatRequestUsesSystemPrompt(t *testing.T) {
	a := &DefaultAgent{builder: buildmessage.Default()}
	req := &agentsvc.AgentRequest{
		Worker:  &daosvc.Worker{SystemPrompt: "worker-default"},
		Session: &daosvc.WorkerSession{ID: "s"},
		Model:   config.DefaultModelConfig(),
		Mode:    "assistant",
	}
	msgs := []model.ChatMessage{model.UserMessage("hi")}

	cr, err := a.buildChatRequest(req, "OVERRIDE-PROMPT", msgs, jsonx.NewArray())
	if err != nil {
		t.Fatalf("buildChatRequest error: %v", err)
	}
	var all strings.Builder
	for _, m := range cr.Messages {
		all.WriteString(m.Content)
	}
	if !strings.Contains(all.String(), "OVERRIDE-PROMPT") {
		t.Fatalf("覆盖提示词未进入模型请求，Messages=%+v", cr.Messages)
	}
	if strings.Contains(all.String(), "worker-default") {
		t.Fatalf("worker 默认提示词不应出现（已被覆盖），Messages=%+v", cr.Messages)
	}
}

// TestResolveRetryMax 验证「模型调用失败重试次数」worker 配置覆盖全局默认，
// 且非法值能安全回落全局默认（回归：UI 配 5 实际只重试 3 次的问题）。
func TestResolveRetryMax(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	if got := resolveRetryMax(base, nil); got != 3 {
		t.Fatalf("全局默认应为 3，实际 %d", got)
	}

	mustWorker := func(cfgJSON string) *daosvc.Worker {
		return &daosvc.Worker{Config: cfgJSON}
	}

	// worker 配置覆盖全局默认值。
	w5 := mustWorker(`{"modelRetryCount":5}`)
	if got := resolveRetryMax(base, w5); got != 5 {
		t.Fatalf("worker 配置 5 应生效，实际 %d", got)
	}

	// 0 次合法（不重试）。
	w0 := mustWorker(`{"modelRetryCount":0}`)
	if got := resolveRetryMax(base, w0); got != 0 {
		t.Fatalf("worker 配置 0 应生效，实际 %d", got)
	}

	// 非法值回落全局默认 3。
	wBad := mustWorker(`{"modelRetryCount":"five"}`)
	if got := resolveRetryMax(base, wBad); got != 3 {
		t.Fatalf("非法值应回落全局默认 3，实际 %d", got)
	}

	// 缺失 worker 配置时回落全局默认。
	wEmpty := mustWorker(`{}`)
	if got := resolveRetryMax(base, wEmpty); got != 3 {
		t.Fatalf("缺失配置应回落全局默认 3，实际 %d", got)
	}
}
