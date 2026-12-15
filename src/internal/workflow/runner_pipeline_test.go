package workflow

// 线性调用流水线的执行侧回归（2026-11-07 用户裁定「整体替换」）。
//
// 这里钉住三件用接口测试看不出来的事：RunWorkflow 不再把任何 workloop 配置图派给
// agentloop；流水线按固化顺序逐格执行、失败即停；台账仍然走 dispatched → 真终态。

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakePipelineExec struct {
	mu          sync.Mutex
	calls       []string
	entry       string
	lastRequest string
	failTool    string
}

func (f *fakePipelineExec) InvokeTool(_ context.Context, workerID, name string,
	args map[string]string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "tool:"+name)
	if workerID != "w1" {
		return "", errors.New("员工身份串了：" + workerID)
	}
	if f.failTool == name {
		return "", errors.New("模拟这个工具本轮失败")
	}
	return "结果-" + name + "-" + args["path"], nil
}

func (f *fakePipelineExec) CallModel(_ context.Context, workerID, requestJSON,
	entryText string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "model")
	f.entry = entryText
	f.lastRequest = requestJSON
	if workerID != "w1" {
		return "", errors.New("员工身份串了：" + workerID)
	}
	return "这是本轮新生成的答复", nil
}

func (f *fakePipelineExec) snapshot() ([]string, string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...), f.entry, f.lastRequest
}

func pipelineWorkflowForTest(t *testing.T) *Workflow {
	t.Helper()
	g, err := PipelineGraph(&PipelineBlueprint{
		Steps: []PipelineStep{
			{Seq: 0, Kind: StepKindInput, Label: "聊天录入", Text: "请整理本周周报"},
			{Seq: 1, Kind: StepKindTool, Label: "list_dir", Tool: "list_dir",
				Args: map[string]string{"path": "."}},
			{Seq: 2, Kind: StepKindTool, Label: "read_file", Tool: "read_file",
				Args: map[string]string{"path": "a.md"}},
			{Seq: 3, Kind: StepKindModel, Label: "生成答复", Request: pipeRequest},
			{Seq: 4, Kind: StepKindOutput, Label: "上次的产出", Text: "周报已生成"},
		},
		Cleanup: PipelineCleanup{ModelCalls: 1, ToolCalls: 2, Dropped: 2},
	}, testPlaybook())
	if err != nil {
		t.Fatal(err)
	}
	return &Workflow{ID: "wf_pipe", Name: "周报流水线", WorkerID: "w1", Graph: g}
}

// 旧格式必须被拒跑，且一个节点都不许派给 agentloop——否则「整体替换」只是嘴上说说。
func TestRunWorkflow_RefusesLegacyReplayGraph(t *testing.T) {
	runner, w := replayRunnerForTest(t)
	loop := runner.loop.(*captureLoop)
	st, summary := runner.RunWorkflow(context.Background(), w, "manual")
	if st != RunFailed {
		t.Fatalf("旧格式应该拒跑，实得 %s（%s）", st, summary)
	}
	if !strings.Contains(summary, "旧格式") || !strings.Contains(summary, "一步都没跑") {
		t.Fatalf("拒跑病因没说清该删掉重提炼：%s", summary)
	}
	if loop.calls != 0 || loop.override != nil {
		t.Fatalf("旧格式绝不能再派给 agentloop：calls=%d override=%v", loop.calls, loop.override != nil)
	}
}

// 新格式：按固化顺序直调工具 → 单次调模型；第 1 步入口文本只交给模型那一次，
// 工具参数与实发 request 原文一字不改；全程不碰 agentloop 引擎。
func TestRunWorkflow_PipelineExecutesInStrictOrder(t *testing.T) {
	exec := &fakePipelineExec{}
	loop := &captureLoop{}
	runner := NewApplyPilotRunner(ApplyPilotRunnerDeps{Loop: loop, Pipeline: exec, Log: testLogger{}})
	ctx := withRunInput(context.Background(), "换个新需求")
	st, summary := runner.RunWorkflow(ctx, pipelineWorkflowForTest(t), "manual")
	if st != RunOK {
		t.Fatalf("流水线该真跑完，实得 %s（%s）", st, summary)
	}
	calls, entry, req := exec.snapshot()
	if strings.Join(calls, ",") != "tool:list_dir,tool:read_file,model" {
		t.Fatalf("调用顺序不对：%v", calls)
	}
	if entry != "换个新需求" {
		t.Fatalf("第 1 步入口文本没替换成用户录入：%q", entry)
	}
	if req != pipeRequest {
		t.Fatalf("实发 request 被改写了：%q", req)
	}
	if loop.calls != 0 {
		t.Fatalf("流水线不该再派 agentloop，实得 %d 次", loop.calls)
	}
	if !strings.Contains(summary, "5 步线性调用流水线") || !strings.Contains(summary, "用户录入") {
		t.Fatalf("运行记录没点名流水线与本轮输入：%s", summary)
	}
}

// 工具失败即停：已经点下去的动作撤不回来，接着跑只会把半截状态当成功。
func TestRunWorkflow_PipelineStopsOnFirstToolFailure(t *testing.T) {
	exec := &fakePipelineExec{failTool: "read_file"}
	runner := NewApplyPilotRunner(ApplyPilotRunnerDeps{Pipeline: exec, Log: testLogger{}})
	st, summary := runner.RunWorkflow(context.Background(), pipelineWorkflowForTest(t), "manual")
	if st != RunFailed {
		t.Fatalf("工具失败该报 failed，实得 %s（%s）", st, summary)
	}
	calls, _, _ := exec.snapshot()
	if strings.Join(calls, ",") != "tool:list_dir,tool:read_file" {
		t.Fatalf("失败后不许继续往下跑：%v", calls)
	}
	if !strings.Contains(summary, "第 3 步") {
		t.Fatalf("病因要点名停在第几步：%s", summary)
	}
}

// 执行器没装配时明确报病因，绝不回落到 runGeneric 把画布压成提示词重新思考。
func TestRunWorkflow_PipelineNeedsExecutor(t *testing.T) {
	loop := &captureLoop{}
	runner := NewApplyPilotRunner(ApplyPilotRunnerDeps{Loop: loop, Log: testLogger{}})
	st, summary := runner.RunWorkflow(context.Background(), pipelineWorkflowForTest(t), "manual")
	if st != RunFailed || !strings.Contains(summary, "执行器未装配") {
		t.Fatalf("缺执行器该点名，实得 %s（%s）", st, summary)
	}
	if loop.calls != 0 {
		t.Fatal("没执行器时不许偷偷派给 agentloop")
	}
}

// 台账闭环：生产路径带 RunProgress，派发先写 dispatched，真跑完才收敛到终态。
func TestRunWorkflow_PipelineLedgerDispatchedThenDone(t *testing.T) {
	exec := &fakePipelineExec{}
	runner := NewApplyPilotRunner(ApplyPilotRunnerDeps{Pipeline: exec, Log: testLogger{}})
	p := newRunProgress()
	st, _ := runner.RunWorkflow(withRunProgress(context.Background(), p), pipelineWorkflowForTest(t), "manual")
	if st != RunDispatched || !p.WasDispatched() {
		t.Fatalf("生产路径该先派发（status=%s dispatched=%v）", st, p.WasDispatched())
	}
	select {
	case <-p.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("流水线跑完了台账却没收敛")
	}
	status, summary, _, _ := p.Snapshot()
	if status != "ok" || !strings.Contains(summary, "本轮产出：这是本轮新生成的答复") {
		t.Fatalf("台账终态不对：%s / %s", status, summary)
	}
	if !strings.HasPrefix(p.LoopRunID(), "pipe-") {
		t.Fatalf("流水线运行 id 该带 pipe- 前缀（不在 agentloop_runs 里）：%s", p.LoopRunID())
	}
}

// ctxProbePipelineExec 在第一枚工具上停住，专门量「Execute 返回之后后台 ctx 还活着吗」。
type ctxProbePipelineExec struct {
	started  chan struct{}
	release  chan struct{}
	once     sync.Once
	mu       sync.Mutex
	canceled bool
}

func (f *ctxProbePipelineExec) InvokeTool(ctx context.Context, _, _ string,
	_ map[string]string) (string, error) {
	f.once.Do(func() { close(f.started) })
	select {
	case <-f.release:
		return "工具结果", nil
	case <-ctx.Done():
		f.mu.Lock()
		f.canceled = true
		f.mu.Unlock()
		return "", ctx.Err()
	}
}

func (f *ctxProbePipelineExec) CallModel(ctx context.Context, _, _, _ string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return "本轮新答复", nil
}

func (f *ctxProbePipelineExec) wasCanceled() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.canceled
}

// 回归（2026-11-07 真机 e2e）：Executor.Execute 派生带时限的 ctx 并在返回时 defer cancel，
// 而流水线在后台 goroutine 上跑。旧版第一步立刻读到
// 「第 1 步没开始：这一轮被停止或超时（context canceled）」，运行记录 1ms 收成 failed，
// 状态条连「运行中」都来不及显示（D20 sawBusy=false）。ctx 必须活到真终态才释放。
func TestExecutor_PipelineAsyncCtxSurvivesDispatchReturn(t *testing.T) {
	probe := &ctxProbePipelineExec{
		started: make(chan struct{}), release: make(chan struct{}),
	}
	runner := NewApplyPilotRunner(ApplyPilotRunnerDeps{Pipeline: probe, Log: testLogger{}})
	res := NewExecutor(runner).Execute(pipelineWorkflowForTest(t), "manual")
	if res.Status != RunDispatched || res.Progress == nil {
		close(probe.release)
		t.Fatalf("该先派发出去，实得 status=%s progress=%v", res.Status, res.Progress != nil)
	}
	select {
	case <-probe.started:
	case <-time.After(2 * time.Second):
		close(probe.release)
		t.Fatal("后台流水线根本没起第一步")
	}
	// Execute 已经返回（旧版 defer cancel 早就跑过），闸门还关着：ctx 必须仍然有效。
	if probe.wasCanceled() {
		close(probe.release)
		t.Fatal("Execute 一返回就把后台流水线的 ctx 掐了")
	}
	select {
	case <-res.Progress.Done():
		close(probe.release)
		t.Fatal("闸门没放开却已经收了终态，台账又在派发瞬间假绿")
	default:
	}
	close(probe.release)
	select {
	case <-res.Progress.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("工具放行后台账没收敛")
	}
	status, summary, _, _ := res.Progress.Snapshot()
	if status != RunOK || strings.Contains(summary, "context canceled") {
		t.Fatalf("流水线该真跑成功，实得 %s / %s", status, summary)
	}
}
