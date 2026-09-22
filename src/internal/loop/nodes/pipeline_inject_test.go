package nodes

import (
	"strings"
	"testing"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// scriptSession 按脚本依次返回内容，并记录每次 ModelStep 收到的 userText。
// 生产里 plan/judge/summarize 走 NewEvalSession、model 走 ctx.LS；这里让两者共用同一个桩，
// 于是 prompts 的顺序就是「谁在什么时候对模型说了什么」，PendingInject 是否真的落到模型
// 只需看对应下标的字符串即可。
type scriptSession struct {
	given   []string
	prompts []string
}

func (s *scriptSession) ModelStep(userText string) (*model.ChatResponse, error) {
	i := len(s.prompts)
	s.prompts = append(s.prompts, userText)
	out := ""
	if i < len(s.given) {
		out = s.given[i]
	}
	return &model.ChatResponse{Content: out, FinishReason: "stop"}, nil
}
func (s *scriptSession) ToolStep([]model.ToolCall) (bool, string, error) { return false, "", nil }
func (s *scriptSession) SessionID() string                               { return "script-stub" }
func (s *scriptSession) Close()                                          {}

// injectCtx 构造带 PendingInject 与全部 run 级共享状态的上下文。
// taskInjected=true 表示「任务已在首轮注入过」，此时 model 节点的 userText 只可能来自 Inject。
func injectCtx(nodeType, nodeID, workCfg string, script []string, taskInjected bool) (*NodeContext, *scriptSession) {
	stub := &scriptSession{given: script}
	lastOutput := ""
	var lastJudge *Judgment
	lastTC := []model.ToolCall{}
	artifacts := []string{}
	produced := false
	calls := 0
	inject := ""
	ctx := &NodeContext{
		Node:              &loopdao.LoopNode{ID: nodeID, Type: nodeType, WorkConfigJSON: workCfg},
		NodeRun:           &loopdao.LoopNodeRun{RunID: "run", NodeID: nodeID},
		Run:               &loopdao.LoopRun{ID: "run"},
		Host:              &daosvc.Worker{},
		LS:                stub,
		Req:               &agentsvc.AgentRequest{Model: cfg.DefaultModelConfig()},
		Task:              "整体目标",
		TaskInjected:      &taskInjected,
		LastOutput:        &lastOutput,
		LastJudge:         &lastJudge,
		LastToolCalls:     &lastTC,
		Artifacts:         &artifacts,
		ArtifactsProduced: &produced,
		Calls:             &calls,
		PendingInject:     &inject,
		Plan:              NewPlanState(),
		Reflect:           NewReflectState(),
		Dialog:            &DialogState{},
		Counts:            NewCountState(),
		NewEvalSession: func(*agentsvc.AgentRequest, agentsvc.AgentListener, string) (agentsvc.LoopSession, error) {
			return stub, nil
		},
	}
	return ctx, stub
}

// asModel 把上下文切到下游 model 节点（同一 run 级状态）。
func asModel(ctx *NodeContext, id string) {
	ctx.Node = &loopdao.LoopNode{ID: id, Type: loopdao.LoopNodeModel}
	ctx.NodeRun = &loopdao.LoopNodeRun{RunID: "run", NodeID: id}
}

const twoStepPlan = `{"steps":[{"title":"摸清现状","detail":"列出相关文件"},` +
	`{"title":"改造","detail":"改完跑测试"}]}`

// TestPlanInjectReachesModel 锁定架构 2 的关键通路：plan 节点产出的「当前该做第几步」
// 必须真正落到下游 model 的 userText。旧实现里 model 非首轮一律传空串，plan 写进
// lastOutput 的进度模型一个字都看不到——这正是「规划完就失忆、每轮从头重做」的根因。
func TestPlanInjectReachesModel(t *testing.T) {
	ctx, stub := injectCtx(loopdao.LoopNodePlan, "n-plan", `{"mode":"generate","maxSteps":5}`,
		[]string{twoStepPlan}, true)

	if _, finish, err := (&PlanExecutor{}).Execute(ctx); err != nil || finish != "passed" {
		t.Fatalf("plan 期望 passed/nil，实际 %q/%v", finish, err)
	}
	if ctx.Plan.Cursor != 0 || len(ctx.Plan.Steps) != 2 {
		t.Fatalf("生成后期望 2 步、游标 0，实际 %d 步/%d", len(ctx.Plan.Steps), ctx.Plan.Cursor)
	}

	asModel(ctx, "n-work")
	if _, _, err := (&ModelExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("model Execute 出错：%v", err)
	}
	// prompts[0] 是 plan 的生成请求，prompts[1] 才是下游模型收到的话。
	if len(stub.prompts) < 2 {
		t.Fatalf("期望至少 2 次模型调用，实际 %d", len(stub.prompts))
	}
	got := stub.prompts[1]
	for _, want := range []string{"现在执行第 1/2 步：摸清现状", "该步的完成标准：列出相关文件", "改造"} {
		if !strings.Contains(got, want) {
			t.Fatalf("模型应收到步骤进度 %q，实际 userText=%q", want, got)
		}
	}

	// 消费即清空：同一份进度不该在后续每次生成里重复出现（重复注入会把上下文灌满）。
	if _, _, err := (&ModelExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("第二次 model Execute 出错：%v", err)
	}
	if strings.Contains(stub.prompts[2], "现在执行第") {
		t.Fatalf("注入应一次性消费，实际第三次调用又收到进度：%q", stub.prompts[2])
	}
}

// TestPlanAdvanceOnRevisitNoExtraCall 锁定回环结账语义：再次走到 plan 节点时把上游产出
// 记为上一步结果并推进游标，且 auto 模式此时零模型调用（进度是引擎里的事实，不必再问模型）。
func TestPlanAdvanceOnRevisitNoExtraCall(t *testing.T) {
	ctx, _ := injectCtx(loopdao.LoopNodePlan, "n-plan", "", []string{twoStepPlan}, true)
	if _, _, err := (&PlanExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("首次 Execute 出错：%v", err)
	}
	if *ctx.Calls != 1 {
		t.Fatalf("首次应只 1 次生成计划调用，实际 %d", *ctx.Calls)
	}

	ctx.SetLastOutput("已列出 3 个相关文件")
	out, _, err := (&PlanExecutor{}).Execute(ctx)
	if err != nil {
		t.Fatalf("回环 Execute 出错：%v", err)
	}
	if *ctx.Calls != 1 {
		t.Fatalf("回环取下一步不该再调模型，实际调用 %d 次", *ctx.Calls)
	}
	if ctx.Plan.Cursor != 1 {
		t.Fatalf("游标应推进到 1，实际 %d", ctx.Plan.Cursor)
	}
	if s := ctx.Plan.Steps[0]; !s.Done || !strings.Contains(s.Result, "3 个相关文件") {
		t.Fatalf("第 1 步应结账为已完成并带产出，实际 %+v", s)
	}
	if !strings.Contains(out, "现在执行第 2/2 步：改造") {
		t.Fatalf("期望切到第 2 步，实际 %q", out)
	}

	// 队列跑完：进度文本改为「请汇总产出」，steps 规则据此选 done 边。
	ctx.SetLastOutput("改完并通过测试")
	out, _, _ = (&PlanExecutor{}).Execute(ctx)
	if ctx.Plan.Remaining() != 0 {
		t.Fatalf("两步应全部完成，剩余 %d", ctx.Plan.Remaining())
	}
	if !strings.Contains(out, "全部 2 个步骤已执行完毕") {
		t.Fatalf("队列空应给出收尾语，实际 %q", out)
	}
}

// TestJudgeFailureReachesModel Reflexion（架构 3）：判定失败的语言化归因必须回灌到下一轮生成，
// 否则每轮都是从零重试，「反思」等于没发生。
func TestJudgeFailureReachesModel(t *testing.T) {
	ctx, stub := injectCtx(loopdao.LoopNodeJudge, "n-judge", "",
		[]string{`{"pass":false,"score":40,"issues":["缺少错误处理","没有覆盖边界值"]}`}, true)
	if _, _, err := (&JudgeExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("judge Execute 出错：%v", err)
	}
	if ctx.Reflect.AttemptsOf("n-judge") != 1 {
		t.Fatalf("失败应记 1 次归因，实际 %d", ctx.Reflect.AttemptsOf("n-judge"))
	}

	asModel(ctx, "n-model")
	if _, _, err := (&ModelExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("model Execute 出错：%v", err)
	}
	got := stub.prompts[1]
	for _, want := range []string{"失败归因", "缺少错误处理", "没有覆盖边界值"} {
		if !strings.Contains(got, want) {
			t.Fatalf("下一轮生成应收到失败归因 %q，实际 %q", want, got)
		}
	}
}

// TestJudgePassInjectsNothing 通过时不投递归因（回环本就不该被推动，也不该往上下文里塞噪音）。
func TestJudgePassInjectsNothing(t *testing.T) {
	ctx, stub := injectCtx(loopdao.LoopNodeJudge, "n-judge", "",
		[]string{`{"pass":true,"score":95}`}, true)
	if _, _, err := (&JudgeExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("judge Execute 出错：%v", err)
	}
	if ctx.Reflect.StreakOf("n-judge") != 1 {
		t.Fatalf("通过应累计连续通过数，实际 %d", ctx.Reflect.StreakOf("n-judge"))
	}
	asModel(ctx, "n-model")
	if _, _, err := (&ModelExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("model Execute 出错：%v", err)
	}
	if strings.Contains(stub.prompts[1], "归因") {
		t.Fatalf("通过路径不应注入归因，实际 %q", stub.prompts[1])
	}
}

// TestE2ENoArtifactFailReachesModel 锁定 e2e-test 画布的补实现回环：A 闸门首次命中「零产物」时
// 置 fail，并把「先去写文件再来测」经 Reflexion 通道投递给下游 model。
// 只测执行器语义不够——fail 若没有真的落到模型嘴里，画布上那条 fail→model 边就是装饰。
func TestE2ENoArtifactFailReachesModel(t *testing.T) {
	ctx, stub := injectCtx(loopdao.LoopNodeE2E, "n-e2e", "", nil, true)
	ctx.E2EState = NewE2EState(0)
	if _, finish, err := (&E2EExecutor{}).Execute(ctx); err != nil || finish != "passed" {
		t.Fatalf("A 闸门期望 passed/nil，实际 %q/%v", finish, err)
	}
	if len(stub.prompts) != 0 {
		t.Fatalf("A 闸门应零模型调用（回炉不烧 LLM），实际 %d 次：%q", len(stub.prompts), stub.prompts[0])
	}

	asModel(ctx, "n-work")
	if _, _, err := (&ModelExecutor{}).Execute(ctx); err != nil {
		t.Fatalf("model Execute 出错：%v", err)
	}
	got := stub.prompts[0]
	for _, want := range []string{"失败归因", "可测产物", "write_file"} {
		if !strings.Contains(got, want) {
			t.Fatalf("fail→model 回炉边应让模型收到 %q，实际 userText=%q", want, got)
		}
	}
	if n := ctx.Reflect.AttemptsOf("n-e2e"); n != 1 {
		t.Fatalf("零产物 fail 应记 1 次归因（走 Reflexion 通道），实际 %d", n)
	}
}

// TestMultiSourceInjectKeepsOrder 多个上游先后投递时按顺序拼接（plan 进度在前、归因在后，
// 模型先看到「做什么」再看到「上次差在哪」）。
func TestMultiSourceInjectKeepsOrder(t *testing.T) {
	ctx, _ := injectCtx(loopdao.LoopNodePlan, "n-plan", `{"mode":"queue"}`, nil, true)
	ctx.Inject("第一段：当前步骤")
	ctx.Inject("第二段：失败归因")
	if got := *ctx.PendingInject; !strings.Contains(got, "第一段：当前步骤\n\n第二段：失败归因") {
		t.Fatalf("期望按序拼接，实际 %q", got)
	}
	if ctx.TakeInject() == "" {
		t.Fatalf("TakeInject 应返回已投递内容")
	}
	if *ctx.PendingInject != "" {
		t.Fatalf("取用后应清空，实际 %q", *ctx.PendingInject)
	}
	// 空串与全空白不投递（judge 在无归因时 Render 返回空，不该留下分隔空行）。
	ctx.Inject("   ")
	if *ctx.PendingInject != "" {
		t.Fatalf("空白内容不应投递，实际 %q", *ctx.PendingInject)
	}
}

// TestSummarizePassthroughAndRolling 观察摘要节点：短产出零成本透传（不烧调用），
// 长产出压缩后替换内容通道并把结果投递给下游；rolling 模式把摘要留在 run 级状态里滚动。
func TestSummarizePassthroughAndRolling(t *testing.T) {
	// 够短 → 透传，0 调用
	ctx, stub := injectCtx(loopdao.LoopNodeSummarize, "n-sum", "", []string{"不该被用到"}, true)
	ctx.SetLastOutput("一段简短产出")
	out, _, err := (&SummarizeExecutor{}).Execute(ctx)
	if err != nil {
		t.Fatalf("Execute 出错：%v", err)
	}
	if out != "一段简短产出" || *ctx.Calls != 0 || len(stub.prompts) != 0 {
		t.Fatalf("短产出应原样透传且零调用，实际 out=%q calls=%d", out, *ctx.Calls)
	}

	// 长产出 → 压缩并替换 lastOutput + 投递
	long := strings.Repeat("很长的工具输出", 200)
	ctx2, _ := injectCtx(loopdao.LoopNodeSummarize, "n-sum", `{"mode":"rolling","maxChars":300}`,
		[]string{"要点：接口返回 500，根因是缺少索引"}, true)
	ctx2.SetLastOutput(long)
	out2, _, err := (&SummarizeExecutor{}).Execute(ctx2)
	if err != nil {
		t.Fatalf("Execute 出错：%v", err)
	}
	if out2 != "要点：接口返回 500，根因是缺少索引" {
		t.Fatalf("摘要应替换产出，实际 %q", out2)
	}
	if ctx2.LastOutputVal() != out2 {
		t.Fatalf("lastOutput 应被替换为摘要，实际 %q", ctx2.LastOutputVal())
	}
	if *ctx2.PendingInject != out2 {
		t.Fatalf("摘要应投递给下游模型，实际 %q", *ctx2.PendingInject)
	}
	if ctx2.Dialog.digest() != out2 {
		t.Fatalf("rolling 模式应把摘要滚进 run 级摘要，实际 %q", ctx2.Dialog.digest())
	}
	if !strings.Contains(ctx2.NodeRun.ResponseJSON, "fromChars") {
		t.Fatalf("应记录压缩前后字符数供 UI 展示，实际 %s", ctx2.NodeRun.ResponseJSON)
	}
}

// TestReplSkipWhenNoCode repl 节点在「上游没给出代码」时记 skipped 而非 fail：
// 没有代码对象时「修复代码」的回环只能空转（R-16 同款教训，skip 不是 fail）。
func TestReplSkipWhenNoCode(t *testing.T) {
	ctx, _ := injectCtx(loopdao.LoopNodeRepl, "n-repl", "", nil, true)
	ctx.SetLastOutput("这段产出里没有代码块")
	out, finish, err := (&ReplExecutor{}).Execute(ctx)
	if err != nil || finish != "passed" {
		t.Fatalf("期望 passed/nil，实际 %q/%v", finish, err)
	}
	if *ctx.Calls != 0 {
		t.Fatalf("repl 自身不调模型，实际 %d", *ctx.Calls)
	}
	j := ctx.LastJudgeVal()
	if j == nil || !j.Skipped || !j.Pass {
		t.Fatalf("无代码应记 skipped（且 skipped 归一为 Pass=true），实际 %+v", j)
	}
	if !strings.Contains(out, "未检测到可执行代码") || *ctx.PendingInject == "" {
		t.Fatalf("应把跳过说明回喂下游，实际 out=%q inject=%q", out, *ctx.PendingInject)
	}
}

// TestReplSkipOnHTMLFenceNamesSupportedLangs 「用 html 画个 K 线图」这类任务里模型给的是 ```html 围栏：
// 挑不出内核只能 skip，但 skip 文案必须回喂「收到的是什么语言 + 内核只认什么」。
// 曾因只写「未检测到可执行代码」，整张 codeact 画布静默退化成一次纯生成——用户看不到代码为什么没跑，
// 模型下一轮也无从纠正。
func TestReplSkipOnHTMLFenceNamesSupportedLangs(t *testing.T) {
	text := "好的，页面如下：\n```html\n<!DOCTYPE html>\n<html><body><canvas></canvas></body></html>\n```\n"
	if got := fenceLangs(text); len(got) != 1 || got[0] != "html" {
		t.Fatalf("fenceLangs 应抽出 [html]，实际 %v", got)
	}
	if got := fenceLangs("```js\n1\n```\n```html\n<a>\n```\n```js\n2\n```"); len(got) != 2 || got[0] != "js" || got[1] != "html" {
		t.Fatalf("fenceLangs 应按出现顺序去重，实际 %v", got)
	}
	ctx, _ := injectCtx(loopdao.LoopNodeRepl, "n-repl", "", nil, true)
	ctx.SetLastOutput(text)
	out, finish, err := (&ReplExecutor{}).Execute(ctx)
	if err != nil || finish != "passed" {
		t.Fatalf("期望 passed/nil，实际 %q/%v", finish, err)
	}
	j := ctx.LastJudgeVal()
	if j == nil || !j.Skipped || !j.Pass {
		t.Fatalf("html 围栏应记 skipped，实际 %+v", j)
	}
	for _, want := range []string{"html", executableLangHint} {
		if !strings.Contains(out, want) {
			t.Fatalf("回喂文案应含 %q（让模型知道收到的是什么、内核只认什么），实际 %q", want, out)
		}
	}
	if !strings.Contains(j.SkipReason, "html") {
		t.Fatalf("SkipReason 应记录收到的语言，实际 %q", j.SkipReason)
	}
	// 交付物必须原样留在内容通道：end 节点拿 lastOutput 当最终答案，
	// 曾被跳过说明顶掉，用户要的 HTML 整段消失。
	if ctx.LastOutputVal() != text {
		t.Fatalf("skip 不得覆盖上游交付物，实际 %q", ctx.LastOutputVal())
	}
	if ctx.NodeRun.Output != out {
		t.Fatalf("本节点轨迹仍应展示跳过原因（给人看），实际 %q", ctx.NodeRun.Output)
	}
	// 无任何围栏时不能谎报「语言为 空」，要说清是没围栏。
	ctx2, _ := injectCtx(loopdao.LoopNodeRepl, "n-repl", "", nil, true)
	ctx2.SetLastOutput("这就是答案，没有代码块")
	if out2, _, _ := (&ReplExecutor{}).Execute(ctx2); !strings.Contains(out2, "没有任何代码围栏") {
		t.Fatalf("无围栏时应说明没有任何代码围栏，实际 %q", out2)
	}
}

// TestExtractCodePicksFenceByLanguage 代码挑选：优先与配置内核匹配的代码块，
// python 块挑 Python 内核；整段模式按 language 定内核。
func TestExtractCodePicksFenceByLanguage(t *testing.T) {
	text := "分析如下\n```js\nconst a=1\n```\n然后\n```python\nprint(1)\n```\n"
	code, kind, ok := extractCode(text, replWorkConfig{Kernel: "python"})
	if !ok || kind != KernelPython || code != "print(1)" {
		t.Fatalf("应挑出 python 块，实际 %q/%q/%v", code, kind, ok)
	}
	if code, kind, ok := extractCode(text, replWorkConfig{}); !ok || kind != KernelNode || code != "const a=1" {
		t.Fatalf("默认 node 应挑出 js 块，实际 %q/%q/%v", code, kind, ok)
	}
	// 未知语言块不执行（防止把 JSON/散文当代码跑）。
	if _, _, ok := extractCode("```sql\nselect 1\n```", replWorkConfig{}); ok {
		t.Fatalf("sql 块不应被当作可执行代码")
	}
	if _, _, ok := extractCode("没有代码", replWorkConfig{}); ok {
		t.Fatalf("无围栏应返回 not ok")
	}
	code, kind, ok = extractCode("x = 1", replWorkConfig{WholeOutputAsCode: true, Language: "py"})
	if !ok || kind != KernelPython || code != "x = 1" {
		t.Fatalf("整段模式应直接执行并挑 python，实际 %q/%q/%v", code, kind, ok)
	}
}
