package nodes

import (
	"encoding/json"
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
// 用于断言「A 闸门 / 环境闸门 / 达上限 / spec 未落盘但已催过」下 e2e 节点绝不应发起任何 LLM 调用。
// ToolStep 同样留痕：拆掉节点内循环后，本节点任何路径都不该执行工具（工具调用交画布 [执行工具] 节点）。
type e2eZeroCostSession struct{ modelCalled, toolCalled *bool }

func (e *e2eZeroCostSession) ModelStep(userText string) (*model.ChatResponse, error) {
	if e.modelCalled != nil {
		*e.modelCalled = true
	}
	return nil, fmt.Errorf("unexpected ModelStep: 该路径不应发起 LLM 调用")
}
func (e *e2eZeroCostSession) ToolStep(calls []model.ToolCall) (bool, string, error) {
	if e.toolCalled != nil {
		*e.toolCalled = true
	}
	return false, "", nil
}
func (e *e2eZeroCostSession) SessionID() string { return "e2e-zero" }
func (e *e2eZeroCostSession) Close()            {}

// e2eProceedSession 测试桩：返回 skipped 判定（验证 A 闸门不误伤「有产物」的情形）。
type e2eProceedSession struct {
	called     *bool
	toolCalled *bool
}

func (e *e2eProceedSession) ModelStep(userText string) (*model.ChatResponse, error) {
	*e.called = true
	return &model.ChatResponse{Content: `{"skipped": true, "skipReason": "纯后端 API，无可测 UI", "score": 0}`}, nil
}
func (e *e2eProceedSession) ToolStep(calls []model.ToolCall) (bool, string, error) {
	if e.toolCalled != nil {
		*e.toolCalled = true
	}
	return false, "", nil
}
func (e *e2eProceedSession) SessionID() string { return "e2e-proceed" }
func (e *e2eProceedSession) Close()            {}

// e2eSpecSession 测试桩：返回一次 write_file 工具调用（ask 阶段应把它交给画布，而不是自己执行）。
type e2eSpecSession struct {
	called     *bool
	toolCalled *bool
	specPath   string
	content    string
	userText   string
}

func (e *e2eSpecSession) ModelStep(userText string) (*model.ChatResponse, error) {
	*e.called = true
	e.userText = userText
	return &model.ChatResponse{
		Content: e.content,
		ToolCalls: []model.ToolCall{{
			ID: "c1", Name: "write_file",
			Arguments: fmt.Sprintf(`{"path":%q,"content":"module.exports=async()=>{const x=1;assert('恒真',x===1);}"}`, e.specPath),
		}},
	}, nil
}
func (e *e2eSpecSession) ToolStep(calls []model.ToolCall) (bool, string, error) {
	if e.toolCalled != nil {
		*e.toolCalled = true
	}
	return false, "", nil
}
func (e *e2eSpecSession) SessionID() string { return "e2e-spec" }
func (e *e2eSpecSession) Close()            {}

// LastRequest 实现 lastRequestExposer：返回本次 ModelStep 组装出的请求（供 requestJson 落库断言）。
func (e *e2eSpecSession) LastRequest() *model.ChatRequest {
	return &model.ChatRequest{Model: "test", Messages: []model.ChatMessage{{Role: "user", Content: e.userText}}}
}

// newE2ETestContext 构造 e2e 节点测试上下文。
//
// 假会话接在 ctx.LS（主会话）而不是 NewEvalSession：拆掉节点内循环后，ask 阶段的唯一一次模型
// 调用走主会话，NewEvalSession 被故意留成 nil——若实现回退成「另起独立 eval 会话」，测试会当场
// panic 指出这一点（另有一道静态围栏 TestE2EExecutor_NoInNodeLoop 从源码侧钉住）。
func newE2ETestContext(artifacts *bool, ls agentsvc.LoopSession) *NodeContext {
	lastOut := ""
	lastJudge := (*Judgment)(nil)
	lastTC := []model.ToolCall{}
	return &NodeContext{
		Node:              &loopdao.LoopNode{ID: "n-e2e", Type: loopdao.LoopNodeE2E},
		NodeRun:           &loopdao.LoopNodeRun{RunID: "run", NodeID: "e2e"},
		Run:               &loopdao.LoopRun{ID: "run"},
		Host:              &daosvc.Worker{},
		Req:               &agentsvc.AgentRequest{},
		Task:              "hello",
		LS:                ls,
		LastOutput:        &lastOut,
		LastJudge:         &lastJudge,
		LastToolCalls:     &lastTC,
		ArtifactsProduced: artifacts,
		Artifacts:         &[]string{},
		NowMs:             func() int64 { return 0 },
		Persist:           false,
	}
}

// TestE2EExecutor_ArtifactGateSkipsImmediately 验证 A 闸门（2026-09-22 回退为三态）：
// 「本轮零可测产物」在**首次命中**即置 skipped（不适用），零成本结束，不回炉、不置 fail。
//
// 为什么必须首跳就 skip：fail 回炉那条路把「请先用工具把要交付的文件真实写入工作区」当成了任务指令，
// 一个 hello 因此跑了 14 次模型执行 / 175.5s，凭空造出一整个数据分析项目（见 e2e.go 的 A 闸门注释）。
// 一旦产物出现 ArtifactsProduced 就恒为 true，闸门与「二次放行」白名单再也不会生效——上界是**整条
// 回炉链**的成本，不是闸门自身的零成本，所以这里钉的是「模型一次都收不到回喂」。
// 两段都必须零成本：不发任何 LLM 调用、不执行任何工具（桩在误调 ModelStep 时直接报错、误执行工具时留痕）。
func TestE2EExecutor_ArtifactGateSkipsImmediately(t *testing.T) {
	art := false
	modelCalled := false
	toolCalled := false
	inject := ""
	ctx := newE2ETestContext(&art, &e2eZeroCostSession{modelCalled: &modelCalled, toolCalled: &toolCalled})
	ctx.E2EState = NewE2EState(0)
	ctx.PendingInject = &inject
	// 上游 model 残留的工具调用信号必须在闸门里清掉：不清则下游按 toolcalls 选边的画布
	// 会把「e2e 刚跑完」误读成「模型又要调工具」，绕回 tools 而不是看 verdict。
	ctx.SetLastToolCalls([]model.ToolCall{{ID: "stale", Name: "read_file"}})

	out, finish, err := (&E2EExecutor{}).Execute(ctx)
	if err != nil {
		t.Fatalf("A 闸门不应返回错误，got %v", err)
	}
	if finish != "passed" {
		t.Fatalf("A 闸门 finish 应为 passed（结论由 verdict 表达），got %q", finish)
	}
	if modelCalled {
		t.Fatal("A 闸门下不应发起 LLM 调用（零成本）")
	}
	if toolCalled {
		t.Fatal("A 闸门下不应执行任何工具（执行工具是画布上的独立节点）")
	}
	if ctx.NodeRun.Status != loopdao.LoopStatusDone {
		t.Fatalf("NodeRun.Status 应为 done，got %q", ctx.NodeRun.Status)
	}
	if tc := ctx.LastToolCallsVal(); len(tc) != 0 {
		t.Fatalf("A 闸门应清空残留工具调用信号，实际 %+v", tc)
	}
	j := ctx.LastJudgeVal()
	if j == nil {
		t.Fatal("应写入 Judgment")
	}
	if !j.Skipped {
		t.Fatalf("首轮零产物应置 skipped（不适用），实际 %+v", j)
	}
	// 三态里 skipped 归一为 Pass=true：不适用既不是通过也不是不通过，但绝不能把画布推向 model。
	if !j.Pass {
		t.Fatalf("skipped 归一后 Pass 应为 true（走 skip/pass 出边收口，不是 fail→model），实际 %+v", j)
	}
	if len(j.Issues) != 0 {
		t.Fatalf("不适用不该留下失败归因，实际 %+v", j.Issues)
	}
	if !strings.Contains(j.SkipReason, "可测产物") {
		t.Fatalf("SkipReason 应说明根因是无产物，实际 %q", j.SkipReason)
	}
	if inject != "" {
		t.Fatalf("零产物不得向模型回喂任何内容（这条边就是 14 次调用的起点），实际 inject=%q", inject)
	}
	if ctx.NodeRun.JudgeJSON == "" {
		t.Fatal("skipped 判定应落 judgeJson，供轨迹与详情面板复盘")
	}
	if !strings.Contains(ctx.NodeRun.JudgeJSON, `"skipped":true`) {
		t.Fatalf("judgeJson 应带 skipped 标记（前端成本徽章据此显示「跳过·未调LLM」），实际 %s", ctx.NodeRun.JudgeJSON)
	}
	if !strings.Contains(out, "不适用") {
		t.Fatalf("本节点轨迹应如实说明不适用，实际 %q", out)
	}
	// 什么都没测，不该烧掉测试迭代额度（额度只记真实测试轮数）。
	if n := ctx.E2EState.Iterations[ctx.Node.ID]; n != 0 {
		t.Fatalf("A 闸门不应计入测试迭代次数，实际 %d", n)
	}

	// 自环重进（同一轮里画布把 e2e 再跑一次）仍是 skipped：闸门幂等，不存在「二次才放行」的配额。
	ctx.SetLastToolCalls([]model.ToolCall{{ID: "stale2", Name: "read_file"}})
	_, finish2, err2 := (&E2EExecutor{}).Execute(ctx)
	if err2 != nil || finish2 != "passed" {
		t.Fatalf("第 2 次期望 passed/nil，实际 %q/%v", finish2, err2)
	}
	if modelCalled || toolCalled {
		t.Fatalf("第 2 次仍应零成本（不发 LLM、不执行工具），实际 modelCalled=%v toolCalled=%v", modelCalled, toolCalled)
	}
	if tc := ctx.LastToolCallsVal(); len(tc) != 0 {
		t.Fatalf("第 2 次（skip）也应清空工具调用信号，实际 %+v", tc)
	}
	if j2 := ctx.LastJudgeVal(); j2 == nil || !j2.Skipped || !j2.Pass {
		t.Fatalf("第 2 次零产物仍应 skipped（且归一为 Pass=true），实际 %+v", j2)
	}
	if inject != "" {
		t.Fatalf("第 2 次仍不得回喂模型，实际 inject=%q", inject)
	}
}

// TestE2EExecutor_WithArtifactProceeds 验证 R-18·A 不误伤「有产物」的任务：
// 有 write_file/browser_* 调用时，e2e 节点仍发起 LLM 调用（A 闸门放行，交由意图分类判断）。
func TestE2EExecutor_WithArtifactProceeds(t *testing.T) {
	art := true
	called := false
	toolCalled := false
	ctx := newE2ETestContext(&art, &e2eProceedSession{called: &called, toolCalled: &toolCalled})
	if _, _, err := (&E2EExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("有产物时不应返回错误，got %v", err)
	}
	if !called {
		t.Fatal("有产物时 A 闸门应放行并真正发起 LLM 调用")
	}
	if toolCalled {
		t.Fatal("模型自述 skipped 时本节点不应执行任何工具")
	}
	j := ctx.LastJudgeVal()
	if j == nil || !j.Skipped {
		t.Fatalf("有产物 + 模型判 skipped 应保留 Skipped=true，实际 %+v", j)
	}
}

// TestE2EExecutor_AskPhaseHandsToolCallsToCanvas 验证 ask 阶段的核心改法（拆掉节点内循环）：
// spec 还没落盘时，本节点只做一次主会话模型调用，把模型要用的工具调用**原样交还画布**
// （ctx.LastToolCalls + 「测试收敛」branch 的 toolcalls:any→[执行工具] 边），自己绝不执行。
//
// 旧实现在这里另起独立 eval 会话并 evalLS.ToolStep(calls)，监听器传 agentsvc.NOOP ——
// 写盘不落 node_run、不发实时轨迹帧、不计入调用次数，「E2E 节点什么都没干」正是这么来的。
func TestE2EExecutor_AskPhaseHandsToolCallsToCanvas(t *testing.T) {
	art := true
	called := false
	toolCalled := false
	specPath, err := e2erun.SpecPath("run")
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(specPath) // 本用例的前提是「spec 还没落盘」

	ctx := newE2ETestContext(&art, &e2eSpecSession{
		called: &called, toolCalled: &toolCalled, specPath: specPath, content: "我先写一份 spec",
	})
	exec := &E2EExecutor{Probe: e2eEnvOK}
	out, finish, err := exec.Execute(ctx)
	if err != nil {
		t.Fatalf("ask 阶段不应返回错误: %v", err)
	}
	if finish != "passed" {
		t.Fatalf("ask 阶段 finish 应为 passed（节点执行成功，下一步交给工具节点），got %q", finish)
	}
	if !called {
		t.Fatal("ask 阶段应发起一次模型调用")
	}
	if toolCalled {
		t.Fatal("ask 阶段不得在本节点内执行工具（ToolStep）——那是画布 [执行工具] 节点的职责")
	}
	tc := ctx.LastToolCallsVal()
	if len(tc) != 1 || tc[0].Name != "write_file" {
		t.Fatalf("模型要来的工具调用应原样交还画布，实际 %+v", tc)
	}
	j := ctx.LastJudgeVal()
	if j == nil {
		t.Fatal("应写入 Judgment")
	}
	if j.Pass {
		t.Fatalf("spec 还没落地、什么都没测，不能报通过，实际 %+v", j)
	}
	ask := strings.Join(j.Issues, "\n")
	if !strings.Contains(ask, "执行工具") {
		t.Fatalf("判定应说明「已交给画布 [执行工具] 节点」，便于轨迹复盘，实际 %q", ask)
	}
	if !strings.Contains(out, "执行工具") {
		t.Fatalf("本节点产出应说明交棒对象，实际 %q", out)
	}
	// 交棒轮也要可观测：请求（含待测清单）与响应（含 artifactCalls）都落库。
	req := decodeRunJSON(t, ctx.NodeRun.RequestJSON, "ask 阶段 RequestJSON")
	if msgs, _ := req["messages"].([]any); len(msgs) != 1 {
		t.Fatalf("RequestJSON.messages 应为 1 条，实际 %#v", req["messages"])
	}
	resp := decodeRunJSON(t, ctx.NodeRun.ResponseJSON, "ask 阶段 ResponseJSON")
	if resp["specWritten"] != false {
		t.Fatalf("spec 未落盘时 specWritten 应为 false（否则面板误报「真跑了浏览器」），实际 %#v", resp["specWritten"])
	}
	if calls, _ := resp["artifactCalls"].([]any); len(calls) != 1 {
		t.Fatalf("artifactCalls 应记录交还给画布的 1 个工具调用，实际 %#v", resp["artifactCalls"])
	}
}

// TestE2EExecutor_AskPhaseAsksOnlyOnce 验证催 spec 有配额：上一轮已要过 spec 却仍没落盘
// （工具被裁掉 / 模型不执行）时不再烧第二次模型调用，按「未覆盖」skipped 收尾。
// 内循环拆掉后每一次催都是真金白银的模型调用，无配额地催等于把旧空转搬到画布上。
func TestE2EExecutor_AskPhaseAsksOnlyOnce(t *testing.T) {
	art := true
	modelCalled := false
	toolCalled := false
	specPath, err := e2erun.SpecPath("run")
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(specPath)

	ctx := newE2ETestContext(&art, &e2eZeroCostSession{modelCalled: &modelCalled, toolCalled: &toolCalled})
	ctx.E2EState = NewE2EState(0)
	ctx.E2EState.Iterations[ctx.Node.ID] = specAskAllowance // 本轮 bump 后即超出催 spec 配额
	exec := &E2EExecutor{Probe: e2eEnvOK}
	out, finish, err := exec.Execute(ctx)
	if err != nil {
		t.Fatalf("催 spec 超限不应返回错误: %v", err)
	}
	if finish != "passed" {
		t.Fatalf("finish 应为 passed（skipped 走 pass/skip 边结束），got %q", finish)
	}
	if modelCalled {
		t.Fatal("已催过一次就不再烧第二次模型调用")
	}
	if toolCalled {
		t.Fatal("该路径不应执行工具")
	}
	j := ctx.LastJudgeVal()
	if j == nil || !j.Skipped {
		t.Fatalf("应按未覆盖 skipped 收尾，实际 %+v", j)
	}
	if !strings.Contains(j.SkipReason, "spec") {
		t.Fatalf("SkipReason 应说明是 spec 未落盘，实际 %q", j.SkipReason)
	}
	if !strings.Contains(out, "跳过") {
		t.Fatalf("产出应说明跳过，实际 %q", out)
	}
	if tc := ctx.LastToolCallsVal(); len(tc) != 0 {
		t.Fatalf("收尾应清空工具调用信号（否则 branch 又绕回工具节点），实际 %+v", tc)
	}
}

// TestE2EExecutor_EnvUnavailableSkipped 验证 P0 环境闸门：浏览器运行时不可用时显式 skipped，
// 不伪装通过、不发起 LLM 调用。
func TestE2EExecutor_EnvUnavailableSkipped(t *testing.T) {
	art := true
	modelCalled := false
	ctx := newE2ETestContext(&art, &e2eZeroCostSession{modelCalled: &modelCalled})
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
	if modelCalled {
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

// TestE2EExecutor_ScriptedLoopPass 验证 run 阶段：spec 已在盘上 → **零模型调用**，只跑 runner，
// 判据完全来自断言结果；lastToolCalls 清空（收敛由 verdict 驱动，不再靠「本轮有无工具调用」间接信号）。
func TestE2EExecutor_ScriptedLoopPass(t *testing.T) {
	art := true
	modelCalled := false
	toolCalled := false
	specPath, _ := e2erun.SpecPath("run")
	_ = os.MkdirAll(filepath.Dir(specPath), 0o755)
	if err := os.WriteFile(specPath, []byte("module.exports=async()=>{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(specPath)

	var gotSpec string
	ctx := newE2ETestContext(&art, &e2eZeroCostSession{modelCalled: &modelCalled, toolCalled: &toolCalled})
	// 真实前置：spec 刚由 [执行工具] 节点落盘，而它执行完不清空工具调用信号（等下一 model 覆盖）
	// ——本节点必须清，否则 branch2 首条 toolcalls:any 又绕回工具节点空转。
	ctx.SetLastToolCalls([]model.ToolCall{{ID: "stale", Name: "write_file"}})
	exec := &E2EExecutor{
		Probe: e2eEnvOK,
		RunSpec: func(req e2erun.RunSpecRequest) (*e2erun.RunResult, error) {
			gotSpec = req.SpecPath
			return &e2erun.RunResult{OK: true, Passed: 1, Failed: 0, Total: 1}, nil
		},
	}
	if _, _, err := exec.Execute(ctx); err != nil {
		t.Fatalf("脚本化通过不应返回错误: %v", err)
	}
	if modelCalled {
		t.Fatal("spec 已就位时不应再发起模型调用（run 阶段零 LLM）")
	}
	if toolCalled {
		t.Fatal("run 阶段不应执行工具")
	}
	if filepath.Clean(gotSpec) != filepath.Clean(specPath) {
		t.Fatalf("runner 应执行模型落盘的那份 spec，实际 %q / 期望 %q", gotSpec, specPath)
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
		t.Fatalf("收敛由 verdict 驱动，不应残留工具调用信号（导致 branch2 首条 toolcalls:any 误绕回工具节点），实际 %+v", tc)
	}
}

// TestE2EExecutor_ScriptedLoopFail 验证 run 阶段失败分支：runner 报失败 → 判 fail，issues 收集失败明细，
// lastToolCalls 清空（下游「测试收敛」branch 按 e2e:fail 回 model 修复重测）。
func TestE2EExecutor_ScriptedLoopFail(t *testing.T) {
	art := true
	modelCalled := false
	toolCalled := false
	specPath, _ := e2erun.SpecPath("run")
	_ = os.MkdirAll(filepath.Dir(specPath), 0o755)
	if err := os.WriteFile(specPath, []byte("module.exports=async()=>{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(specPath)

	ctx := newE2ETestContext(&art, &e2eZeroCostSession{modelCalled: &modelCalled, toolCalled: &toolCalled})
	ctx.SetLastToolCalls([]model.ToolCall{{ID: "stale", Name: "write_file"}})
	exec := &E2EExecutor{
		Probe: e2eEnvOK,
		RunSpec: func(req e2erun.RunSpecRequest) (*e2erun.RunResult, error) {
			return &e2erun.RunResult{
				OK: true, Passed: 0, Failed: 1, Total: 1,
				Failures:      []e2erun.Failure{{Name: "标题正确", Error: "t=Login 期望 Signin"}},
				ConsoleErrors: []string{"Uncaught TypeError: x is not defined"},
			}, nil
		},
	}
	if _, _, err := exec.Execute(ctx); err != nil {
		t.Fatalf("脚本化失败不应返回错误: %v", err)
	}
	if modelCalled || toolCalled {
		t.Fatalf("run 阶段既不调模型也不执行工具，实际 modelCalled=%v toolCalled=%v", modelCalled, toolCalled)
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
	ctx := newE2ETestContext(&art, &e2eProceedSession{called: &called})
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
	ctx := newE2ETestContext(&art, &e2eZeroCostSession{modelCalled: &called}) // 达限后再调 ModelStep 直接报错
	ctx.E2EState = NewE2EState(0)                                             // 未注入配置 → 回落内置兜底上限
	ctx.E2EState.Iterations[ctx.Node.ID] = ctx.E2EState.Max()                 // 已跑满上限（默认 12）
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

// ------------------------------------------------------------ 可观测性落库（缺陷③）

// e2eRecordingSession 测试桩：按指示把 spec 用 file_path 参数名写出（顺带验证别名收集），
// 并暴露 LastRequest，用于断言 e2e 节点把「提交给 LLM 的请求」也落了库。
type e2eRecordingSession struct {
	called     *bool
	toolCalled *bool
	specPath   string
	userText   string
}

func (e *e2eRecordingSession) ModelStep(userText string) (*model.ChatResponse, error) {
	*e.called = true
	e.userText = userText
	return &model.ChatResponse{
		Content: "全部断言通过",
		ToolCalls: []model.ToolCall{{
			ID: "c1", Name: "write_file",
			Arguments: fmt.Sprintf(`{"file_path":%q,"content":"module.exports=async()=>{}"}`, e.specPath),
		}},
	}, nil
}
func (e *e2eRecordingSession) ToolStep(calls []model.ToolCall) (bool, string, error) {
	*e.toolCalled = true
	return false, "", nil
}
func (e *e2eRecordingSession) SessionID() string { return "e2e-rec" }
func (e *e2eRecordingSession) Close()            {}

// LastRequest 实现 lastRequestExposer：返回本次 ModelStep 组装出的请求。
func (e *e2eRecordingSession) LastRequest() *model.ChatRequest {
	return &model.ChatRequest{Model: "test", Messages: []model.ChatMessage{{Role: "user", Content: e.userText}}}
}

func e2eEnvOK() e2erun.EnvReport {
	return e2erun.EnvReport{OK: true, NodePath: "node", ChromePath: "c", PlaywrightMod: "p"}
}

// decodeRunJSON 解开 NodeRun 的 JSON 落库字段（空串视为空对象，便于「未落库」直接红）。
func decodeRunJSON(t *testing.T, raw, what string) map[string]any {
	t.Helper()
	if strings.TrimSpace(raw) == "" {
		t.Fatalf("%s 未落库（空串）：详情面板对应小节会恒空，正是缺陷③的表征", what)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("%s 不是合法 JSON：%v\n%s", what, err, raw)
	}
	return m
}

// strList 取 JSON 数组字段为字符串切片。
func strList(t *testing.T, m map[string]any, key string) []string {
	t.Helper()
	v, ok := m[key]
	if !ok {
		t.Fatalf("缺少字段 %q：%v", key, m)
	}
	arr, ok := v.([]any)
	if !ok {
		t.Fatalf("字段 %q 不是数组：%#v", key, v)
	}
	out := make([]string, 0, len(arr))
	for _, e := range arr {
		s, ok := e.(string)
		if !ok {
			t.Fatalf("字段 %q 含非字符串项：%#v", key, e)
		}
		out = append(out, s)
	}
	return out
}

// TestE2EExecutor_RecordsRequestAndResponse 验证两个阶段各自把「模型收到了什么、回了什么、
// 调了哪些工具、测的是哪些文件」落库。此前这两个字段从不写入，详情面板的
// 「提交给 LLM 的请求 / LLM 返回结果 / 工具执行结果」三节恒空，看起来就像 E2E 节点没调用工具。
func TestE2EExecutor_RecordsRequestAndResponse(t *testing.T) {
	specPath, err := e2erun.SpecPath("run")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(specPath), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Run("ask 阶段：请求 + 交还给画布的工具调用", func(t *testing.T) {
		art := true
		called := false
		toolCalled := false
		os.Remove(specPath) // spec 尚未落盘 → ask 阶段

		rec := &e2eRecordingSession{called: &called, toolCalled: &toolCalled, specPath: specPath}
		ctx := newE2ETestContext(&art, rec)
		*ctx.Artifacts = []string{"site/index.html", "site/css/app.css"}
		exec := &E2EExecutor{Probe: e2eEnvOK}
		if _, _, err := exec.Execute(ctx); err != nil {
			t.Fatalf("不应返回错误: %v", err)
		}
		if !called {
			t.Fatal("ask 阶段应发起一次模型调用")
		}
		if toolCalled {
			t.Fatal("ask 阶段不得在本节点内执行工具")
		}

		// 请求侧：真实提交给 LLM 的 messages 必须落库，且里面就带着待测清单（可端到端核对）。
		req := decodeRunJSON(t, ctx.NodeRun.RequestJSON, "ask 阶段 RequestJSON")
		msgs, ok := req["messages"].([]any)
		if !ok || len(msgs) != 1 {
			t.Fatalf("RequestJSON.messages 应为 1 条，实际 %#v", req["messages"])
		}
		first, _ := msgs[0].(map[string]any)
		if body, _ := first["content"].(string); !strings.Contains(body, "site/index.html") {
			t.Fatalf("提交给 LLM 的请求应含待测产物清单，实际：%s", body)
		}

		resp := decodeRunJSON(t, ctx.NodeRun.ResponseJSON, "ask 阶段 ResponseJSON")
		if got, _ := resp["content"].(string); got != "全部断言通过" {
			t.Fatalf("ResponseJSON.content 应为模型返回文本，实际 %q", got)
		}
		if got := strList(t, resp, "artifacts"); strings.Join(got, "|") != "site/index.html|site/css/app.css" {
			t.Fatalf("ResponseJSON.artifacts 应为待测清单，实际 %v", got)
		}
		calls, ok := resp["artifactCalls"].([]any)
		if !ok || len(calls) != 1 {
			t.Fatalf("ResponseJSON.artifactCalls 应为 1 条工具调用，实际 %#v", resp["artifactCalls"])
		}
		c0, _ := calls[0].(map[string]any)
		if c0["name"] != "write_file" {
			t.Fatalf("工具调用名应为 write_file，实际 %#v", c0["name"])
		}
		if got := strList(t, c0, "paths"); len(got) != 1 || (got[0] != filepath.ToSlash(specPath) && got[0] != specPath) {
			t.Fatalf("工具调用应带目标文件路径（file_path 别名解析），实际 %v（specPath=%s）", got, specPath)
		}
		if resp["specWritten"] != false {
			t.Fatalf("spec 还没落盘，specWritten 应为 false，实际 %#v", resp["specWritten"])
		}
		if n, _ := resp["iteration"].(float64); int(n) != 1 {
			t.Fatalf("iteration 应为 1，实际 %#v", resp["iteration"])
		}
		if n, _ := resp["maxIterations"].(float64); int(n) != defaultMaxE2EIterations {
			t.Fatalf("maxIterations 应为兜底上限 %d，实际 %#v", defaultMaxE2EIterations, resp["maxIterations"])
		}
	})

	t.Run("run 阶段：零模型调用也要落待测清单与 specWritten", func(t *testing.T) {
		art := true
		modelCalled := false
		if err := os.WriteFile(specPath, []byte("module.exports=async()=>{}"), 0o644); err != nil {
			t.Fatal(err)
		}
		defer os.Remove(specPath)

		ctx := newE2ETestContext(&art, &e2eZeroCostSession{modelCalled: &modelCalled})
		*ctx.Artifacts = []string{"site/index.html", specPath}
		exec := &E2EExecutor{
			Probe: e2eEnvOK,
			RunSpec: func(e2erun.RunSpecRequest) (*e2erun.RunResult, error) {
				return &e2erun.RunResult{OK: true, Passed: 1, Total: 1}, nil
			},
		}
		if _, _, err := exec.Execute(ctx); err != nil {
			t.Fatalf("不应返回错误: %v", err)
		}
		if modelCalled {
			t.Fatal("run 阶段不应发起模型调用")
		}
		resp := decodeRunJSON(t, ctx.NodeRun.ResponseJSON, "run 阶段 ResponseJSON")
		// spec 脚本自己是测试工具不是测试对象：留在清单里会让面板显示成「测了个 spec」。
		if got := strList(t, resp, "artifacts"); len(got) != 1 || got[0] != "site/index.html" {
			t.Fatalf("待测清单应剔除 spec 自身，实际 %v（specPath=%s）", got, specPath)
		}
		if resp["specWritten"] != true {
			t.Fatalf("spec 已落盘，specWritten 应为 true，实际 %#v", resp["specWritten"])
		}
		if _, ok := resp["artifactCalls"]; !ok {
			t.Fatalf("run 阶段无工具调用，但 artifactCalls 键仍需存在（前端按它渲染小节）：%#v", resp)
		}
		if calls, _ := resp["artifactCalls"].([]any); len(calls) != 0 {
			t.Fatalf("run 阶段没有模型返回，artifactCalls 应为空，实际 %#v", resp["artifactCalls"])
		}
	})
}

// TestE2EExecutor_GateRecordsWhyNoTestRan 三条早退闸门也必须落库：否则面板里的产物清单会
// 把「有产物但没开测」（浏览器不可用 / 达迭代上限）误报成「本轮无待测产物」。
func TestE2EExecutor_GateRecordsWhyNoTestRan(t *testing.T) {
	t.Run("A 闸门：确实无产物", func(t *testing.T) {
		art := false
		called := false
		ctx := newE2ETestContext(&art, &e2eZeroCostSession{modelCalled: &called})
		if _, _, err := (&E2EExecutor{}).Execute(ctx); err != nil {
			t.Fatalf("不应返回错误: %v", err)
		}
		resp := decodeRunJSON(t, ctx.NodeRun.ResponseJSON, "A 闸门 ResponseJSON")
		if resp["skippedBeforeModel"] != true {
			t.Fatalf("应标记未发起模型调用，实际 %#v", resp)
		}
		if r, _ := resp["skipReason"].(string); !strings.Contains(r, "可测产物") {
			t.Fatalf("skipReason 应说明无产物，实际 %q", r)
		}
		if got := strList(t, resp, "artifacts"); len(got) != 0 {
			t.Fatalf("A 闸门下清单应为空，实际 %v", got)
		}
	})

	t.Run("环境闸门：有产物但不是没产物", func(t *testing.T) {
		art := true
		called := false
		ctx := newE2ETestContext(&art, &e2eZeroCostSession{modelCalled: &called})
		*ctx.Artifacts = []string{"site/index.html"}
		exec := &E2EExecutor{Probe: func() e2erun.EnvReport {
			return e2erun.EnvReport{OK: false, Reason: "未找到 Chrome"}
		}}
		if _, _, err := exec.Execute(ctx); err != nil {
			t.Fatalf("不应返回错误: %v", err)
		}
		resp := decodeRunJSON(t, ctx.NodeRun.ResponseJSON, "环境闸门 ResponseJSON")
		if resp["skippedBeforeModel"] != true {
			t.Fatalf("应标记未发起模型调用，实际 %#v", resp)
		}
		if got := strList(t, resp, "artifacts"); len(got) != 1 || got[0] != "site/index.html" {
			t.Fatalf("产物清单必须保留（有产物、只是浏览器不可用），实际 %v", got)
		}
		if r, _ := resp["skipReason"].(string); !strings.Contains(r, "浏览器运行时不可用") {
			t.Fatalf("skipReason 应说明环境原因，实际 %q", r)
		}
	})

	t.Run("迭代达上限：同样留下原因与清单", func(t *testing.T) {
		art := true
		called := false
		ctx := newE2ETestContext(&art, &e2eZeroCostSession{modelCalled: &called})
		*ctx.Artifacts = []string{"site/index.html"}
		ctx.E2EState = NewE2EState(2)
		ctx.E2EState.Iterations[ctx.Node.ID] = 2
		if _, _, err := (&E2EExecutor{}).Execute(ctx); err != nil {
			t.Fatalf("不应返回错误: %v", err)
		}
		resp := decodeRunJSON(t, ctx.NodeRun.ResponseJSON, "上限闸门 ResponseJSON")
		if r, _ := resp["skipReason"].(string); !strings.Contains(r, "上限") {
			t.Fatalf("skipReason 应说明达上限，实际 %q", r)
		}
		if got := strList(t, resp, "artifacts"); len(got) != 1 {
			t.Fatalf("达上限时清单仍应保留，实际 %v", got)
		}
	})
}

// ---------------------------------------------------- 静态围栏：节点内循环不得复活

// stripGoLineComments 去掉整行 // 注释（行内代码保留）。
// 必须先剥注释再计数：本文件的文档注释里正当引用着被禁标识符（「旧实现在这里 evalLS.ToolStep(calls)」），
// 直接对全文计数会既误报、又在实现真的回退时因「注释与代码都命中」而看不出差别。
func stripGoLineComments(src string) string {
	out := make([]string, 0, 64)
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		out = append(out, line)
	}
	return strings.Join(out, "\n")
}

// goFuncBody 截取 header 起、到下一个顶层 func 之前的源码片段。
// 定位不到即 Fatal —— 静默返回空串会让下面的「不含某标识符」断言全部假通过。
func goFuncBody(t *testing.T, src, header string) string {
	t.Helper()
	i := strings.Index(src, header)
	if i < 0 {
		t.Fatalf("源码里未定位到 %q（函数被改名/拆分需同步本围栏，否则围栏静默失效）", header)
	}
	rest := src[i+len(header):]
	if j := strings.Index(rest, "\nfunc "); j >= 0 {
		rest = rest[:j]
	}
	return rest
}

// TestE2EExecutor_NoInNodeLoop 从源码侧钉住「e2e 节点无内循环、不执行工具」这条结构约束。
//
// 为什么要有静态围栏（行为测试抓不到什么）：假会话桩断言的是「这次没调 ToolStep」，
// 而回退成旧实现最常见的第一步就是把 ToolStep 悄悄加回 ask 阶段——只要那条路径上模型没返回
// 工具调用，行为测试全绿，画布上的 [执行工具] 节点却已经没人走了。结构约束只能从源码看。
func TestE2EExecutor_NoInNodeLoop(t *testing.T) {
	b, err := os.ReadFile("e2e.go")
	if err != nil {
		t.Fatalf("读取 e2e.go 失败：%v（文件改名/移动需同步本契约测试）", err)
	}
	src := stripGoLineComments(strings.ReplaceAll(string(b), "\r\n", "\n"))

	for _, banned := range []struct{ text, why string }{
		{"NewEvalSession", "e2e 节点另起独立 eval 会话就是旧实现：监听器传 NOOP，写盘与修复不落 node_run、不发实时轨迹帧"},
		{"ToolStep(", "本节点不得执行工具——工具调用必须交回画布的 [执行工具] 节点"},
		{"evalLS", "节点内 eval 会话的残留变量名"},
	} {
		if strings.Contains(src, banned.text) {
			t.Fatalf("e2e 节点源码出现 %q：%s", banned.text, banned.why)
		}
	}
	// 全节点只允许 ask 阶段这一次模型调用：多一次就意味着有人把「催模型」写成了循环。
	if n := strings.Count(src, "ModelStep("); n != 1 {
		t.Fatalf("e2e 节点应只有 1 处 ModelStep 调用（ask 阶段），实际 %d 处", n)
	}
	ask := goFuncBody(t, src, "func (e *E2EExecutor) phaseAskSpec")
	if !strings.Contains(ask, "SetLastToolCalls(resp.ToolCalls)") {
		t.Fatal("ask 阶段必须把模型的工具调用原样交还画布（SetLastToolCalls），否则没人写 spec")
	}
	// 催 spec 要有配额：无配额地催等于把旧空转搬到画布上，每次还烧一次真调用。
	if !strings.Contains(ask, "specAskAllowance") {
		t.Fatal("ask 阶段必须受 specAskAllowance 配额约束")
	}
	run := goFuncBody(t, src, "func (e *E2EExecutor) phaseRunSpec")
	if strings.Contains(run, "ModelStep(") {
		t.Fatal("run 阶段必须零模型调用：判据只能来自 runner 的断言结果")
	}
	if !strings.Contains(run, "SetLastToolCalls(nil)") {
		t.Fatal("run 阶段必须清空工具调用信号，否则 branch2 首条 toolcalls:any 会绕回工具节点空转")
	}
}
