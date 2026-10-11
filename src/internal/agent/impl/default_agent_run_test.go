package impl

// 本文件验证「worker 运行参数真正生效」——这是配置审计修复的核心交付点。
// 用 MockModelClient（provider=mock）驱动真实的 LoopSession（画布路径的唯一执行底座），
// 断言 worker.config 的 maxLoopRounds 覆盖确实限制了轮数上限，且被禁用的工具绝不会执行。
//
// 注：内置 DefaultAgent.Run 主循环已删除，所有对话统一由 agentloop 画布驱动，
// 因此本测试改为直接驱动 LoopSession——它就是画布引擎每个 model/tools 节点实际调用的对象。

import (
	"errors"
	"fmt"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	"github.com/mowen/mowen-go/src/internal/compaction"
	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// loopRegistry 记录 mock_echo 调用次数，且每次返回唯一输出，避免触发停滞/打转护栏，
// 从而让循环稳定推进（用于验证 worker 配置的轮数覆盖真实生效）。
type loopRegistry struct {
	invoked int
}

func (r *loopRegistry) Register(tsvc.Tool) {}
func (r *loopRegistry) Get(name string) tsvc.Tool {
	return simpleTool{tsvc.NewBaseTool(name, "", false, "core", nil)}
}
func (r *loopRegistry) List() []tsvc.Tool                    { return nil }
func (r *loopRegistry) ReplaceGroup(string, []tsvc.Tool) int { return 0 }
func (r *loopRegistry) Specs(bool) jsonx.Array               { return jsonx.NewArray() }
func (r *loopRegistry) SpecsWithPolicy(tsvc.ToolPolicy) jsonx.Array {
	return jsonx.NewArray()
}
func (r *loopRegistry) Invoke(name string, args jsonx.Object, ctx *tsvc.ToolContext) tsvc.ToolResult {
	r.invoked++
	// 唯一输出：保证停滞护栏（同输出判定）永不触发。
	return tsvc.NewToolResult(name, true, fmt.Sprintf("unique-output-%d", r.invoked), 0)
}

// newTestLoopSession 构造一个可用于驱动的真实 LoopSession（与画布引擎节点用的是同一个）。
func newTestLoopSession(t *testing.T, cfg config.ConfigService, workerCfg string) (*loopSessionState, *loopRegistry) {
	t.Helper()
	reg := &loopRegistry{}
	a := &DefaultAgent{
		config:     cfg,
		memory:     noopMemory{},
		tools:      reg,
		builder:    buildmessage.Default(),
		compactSvc: compaction.New(),
	}
	req := &agentsvc.AgentRequest{
		UserText: "go",
		Worker:   &daosvc.Worker{ID: "w1", Config: workerCfg, Mode: "assistant"},
		Session:  &daosvc.WorkerSession{ID: "s1"},
		Model:    config.ModelConfig{Provider: "mock", Model: "mock"},
		Mode:     "assistant",
	}
	ls, err := a.NewLoopSession(req, agentsvc.NOOP, "s1")
	if err != nil {
		t.Fatalf("创建 LoopSession 失败: %v", err)
	}
	st, ok := ls.(*loopSessionState)
	if !ok {
		t.Fatalf("LoopSession 类型不符：%T", ls)
	}
	return st, reg
}

// TestLoopSessionHonorsWorkerMaxLoopRounds 验证：worker 配置中的 maxLoopRounds 覆盖真正生效。
//
// 这是「worker 运行参数不生效」一类问题的直接回归测试：NewLoopSession 通过
// resolveContextConfig(a.config, req.Worker) 取最大轮数，worker 覆盖应优先于全局默认。
func TestLoopSessionHonorsWorkerMaxLoopRounds(t *testing.T) {
	cfg := config.Create(t.TempDir())
	// 全局默认压到 7，便于对比；worker 覆盖应优先于该值。
	// 注意：UpdateConfig 按 schema 名（maxLoopRounds）匹配，不是 property 键（ai.agent.maxLoopRounds）。
	cfg.UpdateConfig(jsonx.ParseObject(`{"maxLoopRounds":7}`))

	// 1) 无 worker 覆盖 → 使用全局默认 7 轮。
	st, _ := newTestLoopSession(t, cfg, `{}`)
	defer st.Close()
	if st.maxRounds != 7 {
		t.Fatalf("无 worker 覆盖时应为全局默认 7 轮，实际 %d", st.maxRounds)
	}

	// 2) worker 覆盖 maxLoopRounds=3 → 应为 3 轮，证明 worker 配置生效。
	st2, _ := newTestLoopSession(t, cfg, `{"maxLoopRounds":3}`)
	defer st2.Close()
	if st2.maxRounds != 3 {
		t.Fatalf("worker 覆盖 maxLoopRounds=3 应为 3 轮，实际 %d", st2.maxRounds)
	}
}

// TestLoopSessionHonorsWorkerModelRetryCount 验证：worker 配置中的 modelRetryCount
// 覆盖真正进入 LoopSession.retryMax，不再被引擎硬封顶为 3。
// 这是「UI 配 5 实际只重试 3 次」的直接回归测试。
func TestLoopSessionHonorsWorkerModelRetryCount(t *testing.T) {
	cfg := config.Create(t.TempDir())
	// 全局默认改为 4，便于与 worker 覆盖区分。
	cfg.UpdateConfig(jsonx.ParseObject(`{"modelRetryCount":4}`))

	// 1) 无 worker 覆盖 → 使用全局默认 4 次。
	st, _ := newTestLoopSession(t, cfg, `{}`)
	defer st.Close()
	if st.retryMax != 4 {
		t.Fatalf("无 worker 覆盖时应为全局默认 4 次，实际 %d", st.retryMax)
	}

	// 2) worker 覆盖 modelRetryCount=5 → 引擎读取的 retryMax 应为 5，而非封顶为 3。
	st2, _ := newTestLoopSession(t, cfg, `{"modelRetryCount":5}`)
	defer st2.Close()
	if st2.retryMax != 5 {
		t.Fatalf("worker 覆盖 modelRetryCount=5 应为 5 次，实际 %d", st2.retryMax)
	}

	// 3) worker 配置 0 次合法（不重试）。
	st0, _ := newTestLoopSession(t, cfg, `{"modelRetryCount":0}`)
	defer st0.Close()
	if st0.retryMax != 0 {
		t.Fatalf("worker 覆盖 modelRetryCount=0 应为 0 次，实际 %d", st0.retryMax)
	}
}

// failingMockClient 模拟可重试失败的模型客户端：前 failUntil 次返回 unexpected EOF，
// 之后返回成功响应用于验证 callModelWithRetry 的重试行为。
type failingMockClient struct {
	calls     int
	failUntil int
}

func (c *failingMockClient) Kind() string                      { return "mock" }
func (c *failingMockClient) Model() string                     { return "mock" }
func (c *failingMockClient) ListModels() (jsonx.Object, error) { return jsonx.NewObject(), nil }
func (c *failingMockClient) Chat(req *clientmodel.ChatRequest) (*clientmodel.ChatResponse, error) {
	return nil, errors.New("non-stream not used")
}
func (c *failingMockClient) ChatStream(req *clientmodel.ChatRequest, listener spi.StreamListener) (*clientmodel.ChatResponse, error) {
	c.calls++
	if c.calls <= c.failUntil {
		return nil, errors.New("unexpected EOF")
	}
	return &clientmodel.ChatResponse{
		Content:      "ok",
		FinishReason: "stop",
	}, nil
}

// TestCallModelWithRetryHonorsRetryMax 验证 callModelWithRetry 按 worker 配置的 retryMax
// 做有限重试：retryMax=5 时前 3 次可重试失败应被消化，第 4 次成功。
// 回归「UI 配 5 实际只重试 3 次」：若引擎仍硬封顶 3，则第 4 次本可成功的机会会失败。
func TestCallModelWithRetryHonorsRetryMax(t *testing.T) {
	cfg := config.Create(t.TempDir())
	st, _ := newTestLoopSession(t, cfg, `{"modelRetryCount":5}`)
	defer st.Close()

	// 强制走流式路径，与用户截图中的 "正在重试（x/5）" 场景一致。
	st.req.Stream = true

	client := &failingMockClient{failUntil: 3}
	st.client = client

	cr := &clientmodel.ChatRequest{
		Messages: []clientmodel.ChatMessage{clientmodel.UserMessage("hi")},
	}
	resp, err := st.callModelWithRetry(cr)
	if err != nil {
		t.Fatalf("重试应成功，实际错误: %v", err)
	}
	if resp == nil || resp.Content != "ok" {
		t.Fatalf("期望成功响应，实际 %+v", resp)
	}
	if client.calls != 4 {
		t.Fatalf("前 3 次失败第 4 次成功，应调用 4 次，实际 %d", client.calls)
	}
}

// TestLoopSessionHonorsWorkerDisabledTool 端到端验证：worker 禁用某工具后，即便 mock 模型
// 持续产出该工具调用，ToolStep 也绝不执行它（禁用清单兜底），并回告模型已禁用。
func TestLoopSessionHonorsWorkerDisabledTool(t *testing.T) {
	// mock 每轮返回 mock_echo 工具调用（异指纹、finish_reason=tool_calls）。
	t.Setenv("MOWEN_MOCK_LOOP", "stagnate")

	cfg := config.Create(t.TempDir())
	st, reg := newTestLoopSession(t, cfg,
		// 禁用 mock_echo：worker 能力面板「停用项」的端到端生效证明。
		`{"tools":{"enabled":true,"disabled":["mock_echo"]}}`)
	defer st.Close()

	resp, err := st.ModelStep("go")
	if err != nil {
		t.Fatalf("ModelStep 失败: %v", err)
	}
	if resp == nil {
		t.Fatal("ModelStep 返回空响应")
	}
	if !resp.HasToolCalls() {
		t.Fatal("mock 模型未产出工具调用，无法验证禁用拦截")
	}
	if _, _, err := st.ToolStep(resp.ToolCalls); err != nil {
		t.Fatalf("ToolStep 失败: %v", err)
	}
	if reg.invoked != 0 {
		t.Fatalf("被禁用的 mock_echo 不应被执行，实际执行 %d 次", reg.invoked)
	}
}
