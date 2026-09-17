package nodes

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/e2erun"
)

// e2eZeroCostSession 测试桩：一旦被调用 ModelStep 立即报错——
// 用于断言「A 闸门 / 环境闸门 / 达上限」下 e2e 节点绝不应发起任何 LLM 调用。
type e2eZeroCostSession struct{}

func (e *e2eZeroCostSession) ModelStep(userText string) (*model.ChatResponse, error) {
	return nil, fmt.Errorf("unexpected ModelStep: 该路径不应发起 LLM 调用")
}
func (e *e2eZeroCostSession) ToolStep(calls []model.ToolCall) (bool, string, error) { return false, "", nil }
func (e *e2eZeroCostSession) SessionID() string                                     { return "e2e-zero" }
func (e *e2eZeroCostSession) Close()                                               {}

// e2eProceedSession 测试桩：返回 skipped 判定（验证 A 闸门不误伤「有产物」的情形）。
type e2eProceedSession struct{ called *bool }

func (e *e2eProceedSession) ModelStep(userText string) (*model.ChatResponse, error) {
	*e.called = true
	return &model.ChatResponse{Content: `{"skipped": true, "skipReason": "纯后端 API，无可测 UI", "score": 0}`}, nil
}
func (e *e2eProceedSession) ToolStep(calls []model.ToolCall) (bool, string, error) { return false, "", nil }
func (e *e2eProceedSession) SessionID() string                                     { return "e2e-proceed" }
func (e *e2eProceedSession) Close()                                               {}

// e2eSpecSession 测试桩：返回一次把 spec 写入磁盘的 write_file 工具调用（脚本化验证循环）。
type e2eSpecSession struct {
	called    *bool
	toolCalled *bool
	specPath  string
	content   string
}

func (e *e2eSpecSession) ModelStep(userText string) (*model.ChatResponse, error) {
	*e.called = true
	return &model.ChatResponse{
		Content: e.content,
		ToolCalls: []model.ToolCall{{
			ID: "c1", Name: "write_file",
			Arguments: fmt.Sprintf(`{"path":%q,"content":"module.exports=async()=>{const x=1;assert('恒真',x===1);}"}`, e.specPath),
		}},
	}, nil
}
func (e *e2eSpecSession) ToolStep(calls []model.ToolCall) (bool, string, error) {
	*e.toolCalled = true
	return false, "", nil
}
func (e *e2eSpecSession) SessionID() string { return "e2e-spec" }
func (e *e2eSpecSession) Close()             {}

// newE2ETestContext 构造 e2e 节点测试上下文；artifacts 控制 A 闸门输入，called 接收 eval 调用标记。
func newE2ETestContext(artifacts, called *bool, newEval func(*agentsvc.AgentRequest, agentsvc.AgentListener, string) (agentsvc.LoopSession, error)) *NodeContext {
	lastOut := ""
	lastJudge := (*Judgment)(nil)
	lastTC := []model.ToolCall{}
	return &NodeContext{
		Node:           &loopdao.LoopNode{},
		NodeRun:        &loopdao.LoopNodeRun{RunID: "run", NodeID: "e2e"},
		Run:            &loopdao.LoopRun{ID: "run"},
		Host:           &daosvc.Worker{},
		Req:            &agentsvc.AgentRequest{},
		Task:           "hello",
		LastOutput:     &lastOut,
		LastJudge:      &lastJudge,
		LastToolCalls:  &lastTC,
		ArtifactsProduced: artifacts,
		Artifacts:         &[]string{},
		NowMs:          func() int64 { return 0 },
		Persist:        false,
		NewEvalSession: newEval,
	}
}

// TestE2EExecutor_ArtifactGateSkipsWithoutLLM 验证 R-18·A：无产物时 e2e 节点零成本跳过，
// 不建 eval 会话、不发任何 LLM 调用（由 e2eZeroCostSession 在误调用时直接报错）。
func TestE2EExecutor_ArtifactGateSkipsWithoutLLM(t *testing.T) {
	art := false
	called := false
	ctx := newE2ETestContext(&art, &called, func(_ *agentsvc.AgentRequest, _ agentsvc.AgentListener, _ string) (agentsvc.LoopSession, error) {
		return &e2eZeroCostSession{}, nil
	})
	out, finish, err := (&E2EExecutor{}).Execute(ctx)
	if err != nil {
		t.Fatalf("A 闸门不应返回错误，got %v", err)
	}
	if finish != "passed" {
		t.Fatalf("A 闸门 finish 应为 passed，got %q", finish)
	}
	if called {
		t.Fatal("A 闸门下不应发起 LLM 调用（零成本）")
	}
	if ctx.NodeRun.Status != loopdao.LoopStatusDone {
		t.Fatalf("NodeRun.Status 应为 done，got %q", ctx.NodeRun.Status)
	}
	j := ctx.LastJudgeVal()
	if j == nil {
		t.Fatal("应写入 Judgment")
	}
	if !j.Skipped {
		t.Fatalf("无产物应 skipped，实际 Skipped=%v", j.Skipped)
	}
	if !j.Pass {
		t.Fatalf("skipped 归一化后 Pass 应为 true，实际 %v", j.Pass)
	}
	if !strings.Contains(j.SkipReason, "可测产物") {
		t.Fatalf("SkipReason 应说明无产物，实际 %q", j.SkipReason)
	}
	if out != "" {
		t.Fatalf("out 应为空（无待测内容），实际 %q", out)
	}
}

// TestE2EExecutor_WithArtifactProceeds 验证 R-18·A 不误伤「有产物」的任务：
// 有 write_file/browser_* 调用时，e2e 节点仍发起 LLM 调用（A 闸门放行，交由意图分类判断）。
func TestE2EExecutor_WithArtifactProceeds(t *testing.T) {
	art := true
	called := false
	ctx := newE2ETestContext(&art, &called, func(_ *agentsvc.AgentRequest, _ agentsvc.AgentListener, _ string) (agentsvc.LoopSession, error) {
		return &e2eProceedSession{called: &called}, nil
	})
	if _, _, err := (&E2EExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("有产物时不应返回错误，got %v", err)
	}
	if !called {
		t.Fatal("有产物时 A 闸门应放行并真正发起 LLM 调用")
	}
	j := ctx.LastJudgeVal()
	if j == nil || !j.Skipped {
		t.Fatalf("有产物 + 模型判 skipped 应保留 Skipped=true，实际 %+v", j)
	}
}

// TestE2EExecutor_EnvUnavailableSkipped 验证 P0 环境闸门：浏览器运行时不可用时显式 skipped，
// 不伪装通过、不发起 LLM 调用。
func TestE2EExecutor_EnvUnavailableSkipped(t *testing.T) {
	art := true
	called := false
	ctx := newE2ETestContext(&art, &called, func(_ *agentsvc.AgentRequest, _ agentsvc.AgentListener, _ string) (agentsvc.LoopSession, error) {
		return &e2eZeroCostSession{}, nil // 若误调 ModelStep 直接报错
	})
	exec := &E2EExecutor{
		Probe: func() e2erun.EnvReport { return e2erun.EnvReport{OK: false, Reason: "未找到 Chrome"} },
	}
	out, finish, err := exec.Execute(ctx)
	if err != nil {
		t.Fatalf("环境闸门不应返回错误，got %v", err)
	}
	if finish != "passed" {
		t.Fatalf("环境闸门 finish 应为 passed，got %q", finish)
	}
	if called {
		t.Fatal("环境不可用时不应发起 LLM 调用")
	}
	j := ctx.LastJudgeVal()
	if j == nil || !j.Skipped {
		t.Fatalf("环境不可用应 skipped，实际 %+v", j)
	}
	if !strings.Contains(j.SkipReason, "浏览器运行时不可用") {
		t.Fatalf("SkipReason 应说明环境不可用，实际 %q", j.SkipReason)
	}
	if !strings.Contains(out, "跳过") {
		t.Fatalf("产出应说明跳过，实际 %q", out)
	}
}

// TestE2EExecutor_ScriptedLoopPass 验证 P0+P1 脚本化验证循环：模型写出 spec → runner 执行 →
// 通过 → 判 pass；收敛由 verdict 驱动（lastToolCalls 清空），确有不变量。
func TestE2EExecutor_ScriptedLoopPass(t *testing.T) {
	art := true
	called := false
	toolCalled := false
	specPath, _ := e2erun.SpecPath("run")
	_ = os.MkdirAll(filepath.Dir(specPath), 0o755)
	if err := os.WriteFile(specPath, []byte("module.exports=async()=>{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(specPath)

	ctx := newE2ETestContext(&art, &called, func(_ *agentsvc.AgentRequest, _ agentsvc.AgentListener, _ string) (agentsvc.LoopSession, error) {
		return &e2eSpecSession{called: &called, toolCalled: &toolCalled, specPath: specPath, content: "测试通过"}, nil
	})
	exec := &E2EExecutor{
		Probe: func() e2erun.EnvReport { return e2erun.EnvReport{OK: true, NodePath: "node", ChromePath: "c", PlaywrightMod: "p"} },
		RunSpec: func(req e2erun.RunSpecRequest) (*e2erun.RunResult, error) {
			return &e2erun.RunResult{OK: true, Passed: 1, Failed: 0, Total: 1}, nil
		},
	}
	if _, _, err := exec.Execute(ctx); err != nil {
		t.Fatalf("脚本化通过不应返回错误: %v", err)
	}
	if !called {
		t.Fatal("应发起 LLM 调用写 spec")
	}
	if !toolCalled {
		t.Fatal("模型写出 spec 后应执行 ToolStep 落盘")
	}
	j := ctx.LastJudgeVal()
	if j == nil {
		t.Fatal("应写入 Judgment")
	}
	if !j.Pass {
		t.Fatalf("runner 全过应判 pass，实际 %+v", j)
	}
	if j.Score != 100 {
		t.Fatalf("全过 score 应为 100，实际 %d", j.Score)
	}
	if tc := ctx.LastToolCallsVal(); len(tc) != 0 {
		t.Fatalf("收敛由 verdict 驱动，不应残留工具调用信号（导致旧工具调用分支误判），实际 %+v", tc)
	}
}

// TestE2EExecutor_ScriptedLoopFail 验证 P1 失败分支：runner 报失败 → 判 fail，issues 收集失败明细，
// lastToolCalls 清空（下游「测试收敛」branch 按 e2e:fail 回 e2e 修复重测）。
func TestE2EExecutor_ScriptedLoopFail(t *testing.T) {
	art := true
	called := false
	toolCalled := false
	specPath, _ := e2erun.SpecPath("run")
	_ = os.MkdirAll(filepath.Dir(specPath), 0o755)
	if err := os.WriteFile(specPath, []byte("module.exports=async()=>{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(specPath)

	ctx := newE2ETestContext(&art, &called, func(_ *agentsvc.AgentRequest, _ agentsvc.AgentListener, _ string) (agentsvc.LoopSession, error) {
		return &e2eSpecSession{called: &called, toolCalled: &toolCalled, specPath: specPath, content: "发现一处 UI 错位"}, nil
	})
	exec := &E2EExecutor{
		Probe: func() e2erun.EnvReport { return e2erun.EnvReport{OK: true, NodePath: "node", ChromePath: "c", PlaywrightMod: "p"} },
		RunSpec: func(req e2erun.RunSpecRequest) (*e2erun.RunResult, error) {
			return &e2erun.RunResult{
				OK: true, Passed: 0, Failed: 1, Total: 1,
				Failures:  []e2erun.Failure{{Name: "标题正确", Error: "t=Login 期望 Signin"}},
				ConsoleErrors: []string{"Uncaught TypeError: x is not defined"},
			}, nil
		},
	}
	if _, _, err := exec.Execute(ctx); err != nil {
		t.Fatalf("脚本化失败不应返回错误: %v", err)
	}
	j := ctx.LastJudgeVal()
	if j == nil {
		t.Fatal("应写入 Judgment")
	}
	if j.Pass {
		t.Fatal("runner 报失败应判 fail")
	}
	if !strings.Contains(strings.Join(j.Issues, "\n"), "标题正确") {
		t.Fatalf("issues 应收集失败断言，实际 %+v", j.Issues)
	}
	if !strings.Contains(strings.Join(j.Issues, "\n"), "Uncaught TypeError") {
		t.Fatalf("issues 应收集控制台错误，实际 %+v", j.Issues)
	}
	if tc := ctx.LastToolCallsVal(); len(tc) != 0 {
		t.Fatalf("收敛由 verdict 驱动，不应残留工具调用信号，实际 %+v", tc)
	}
}

// TestE2EExecutor_DoesNotPolluteLastOutput 验证 2026-09-17 防空转加固①：
// e2e 节点绝不把自身结论写回 LastOutput——自环迭代间「待测内容」必须恒定为上游节点真实产出。
func TestE2EExecutor_DoesNotPolluteLastOutput(t *testing.T) {
	art := true
	called := false
	ctx := newE2ETestContext(&art, &called, func(_ *agentsvc.AgentRequest, _ agentsvc.AgentListener, _ string) (agentsvc.LoopSession, error) {
		return &e2eProceedSession{called: &called}, nil
	})
	*ctx.LastOutput = "上游真实产出（登录页面代码）"
	if _, _, err := (&E2EExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("e2e 执行不应返回错误: %v", err)
	}
	if got := ctx.LastOutputVal(); got != "上游真实产出（登录页面代码）" {
		t.Fatalf("LastOutput 被污染：got %q, want 上游真实产出（登录页面代码）", got)
	}
}

// TestE2EIterationCapResolution 验证迭代上限的三级优先级：
// 节点 WorkConfigJSON.maxIterations > 运行期配置（NewE2EState 注入，默认 12）> 内置兜底。
func TestE2EIterationCapResolution(t *testing.T) {
	cfg5 := NewE2EState(5)
	if got := e2eMaxIterations(&loopdao.LoopNode{}, cfg5.Max()); got != 5 {
		t.Fatalf("应取运行期配置 5，实际 %d", got)
	}
	n := &loopdao.LoopNode{WorkConfigJSON: `{"tools":{"enabled":true},"maxIterations":3}`}
	if got := e2eMaxIterations(n, cfg5.Max()); got != 3 {
		t.Fatalf("节点级配置应优先（3），实际 %d", got)
	}
	if got := NewE2EState(0).Max(); got != defaultMaxE2EIterations {
		t.Fatalf("非法配置应回落兜底 %d，实际 %d", defaultMaxE2EIterations, got)
	}
	bad := &loopdao.LoopNode{WorkConfigJSON: `{"maxIterations":0}`}
	if got := e2eMaxIterations(bad, cfg5.Max()); got != 5 {
		t.Fatalf("节点配置非法应回落运行期配置 5，实际 %d", got)
	}
}

// TestE2EExecutor_IterationCapForcesConvergence 验证 2026-09-17 防空转加固②：
// 测试迭代达到节点上限后，e2e 不再发起任何 LLM 调用，置 skipped 判定并清空工具调用信号
// （下游「测试收敛」branch 走「结束」），强制收敛防自环空转。
func TestE2EExecutor_IterationCapForcesConvergence(t *testing.T) {
	art := true
	called := false
	ctx := newE2ETestContext(&art, &called, func(_ *agentsvc.AgentRequest, _ agentsvc.AgentListener, _ string) (agentsvc.LoopSession, error) {
		return &e2eZeroCostSession{}, nil // 达限后再调 ModelStep 直接报错
	})
	ctx.E2EState = NewE2EState(0) // 未注入配置 → 回落内置兜底上限
	ctx.E2EState.Iterations[ctx.Node.ID] = ctx.E2EState.Max() // 已跑满上限（默认 12）
	out, finish, err := (&E2EExecutor{}).Execute(ctx)
	if err != nil {
		t.Fatalf("达限收敛不应返回错误: %v", err)
	}
	if finish != "passed" {
		t.Fatalf("达限收敛 finish 应为 passed，got %q", finish)
	}
	if called {
		t.Fatal("达限后不应再发起 LLM 调用")
	}
	if !strings.Contains(out, "上限") {
		t.Fatalf("达限产出应说明强制收敛原因，实际 %q", out)
	}
	j := ctx.LastJudgeVal()
	if j == nil || !j.Skipped {
		t.Fatalf("达限应置 skipped 判定，实际 %+v", j)
	}
	if tc := ctx.LastToolCallsVal(); len(tc) != 0 {
		t.Fatalf("达限应清空工具调用信号（驱动 branch 走结束），实际 %+v", tc)
	}
	if !j.Pass {
		t.Fatal("skipped 归一化后 Pass 应为 true")
	}
}

// TestE2EPrompt_IncludesTask 验证提示词纳入用户原始任务、待测清单、spec 路径，且保留 skipped 跳过态指引。
func TestE2EPrompt_IncludesTask(t *testing.T) {
	p := e2ePrompt(e2ePromptArgs{
		LastOutput: "待测内容xyz", Task: "帮我写一个 react 登录页面", Iter: 1, MaxIter: 12,
		Manifest: "清单", SpecPath: "/tmp/e2e.spec.js", BaseURL: "", PrevSummary: "",
	})
	if !strings.Contains(p, "帮我写一个 react 登录页面") {
		t.Fatal("e2ePrompt 应纳入用户原始任务")
	}
	if !strings.Contains(p, "待测内容xyz") {
		t.Fatal("e2ePrompt 应纳入待测内容")
	}
	if !strings.Contains(p, "skipped") {
		t.Fatal("e2ePrompt 应保留 skipped 跳过态指引（意图分类不适用时跳过）")
	}
	if !strings.Contains(p, "用户原始任务") {
		t.Fatal("e2ePrompt 应出现「用户原始任务」段，便于模型判断适用性")
	}
	if !strings.Contains(p, "/tmp/e2e.spec.js") {
		t.Fatal("e2ePrompt 应给出 spec 写入路径")
	}
	if !strings.Contains(p, "module.exports") {
		t.Fatal("e2ePrompt 应说明 spec 脚本契约（CommonJS module.exports）")
	}
	if strings.Contains(p, "迭代上下文") {
		t.Fatal("第 1 轮迭代不应出现「迭代上下文」段")
	}
	// 第 2 轮起注入迭代上下文 + 上一轮结果，引导模型「针对失败修复、不要从头重测」。
	p2 := e2ePrompt(e2ePromptArgs{
		LastOutput: "待测内容xyz", Task: "task", Iter: 2, MaxIter: 12,
		Manifest: "清单", SpecPath: "/tmp/e2e.spec.js", BaseURL: "", PrevSummary: "上轮失败: 标题不对",
	})
	if !strings.Contains(p2, "轮迭代") || !strings.Contains(p2, "不要从头重测") {
		t.Fatal("第 2 轮起 e2ePrompt 应注入迭代上下文与收敛指引")
	}
	if !strings.Contains(p2, "上轮失败: 标题不对") {
		t.Fatal("第 2 轮应注入上一轮测试结果摘要")
	}
}
