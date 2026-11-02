package workflow

// 通用画布「接真执行」这一族的判据（用户裁定：不许拼一句「模拟执行 N 个节点」回 RunOK）。
//
// 五条形状各钉一条，钉的都是「跑不动时必须点名原因」那一侧：
//   真派发 / 引擎没装配 / 没绑员工 / 只有开始与结束 / 派发当场失败。
// 外加画布读不出来（#24）：既不许按投递跑，也不许按通用跑，更不能被读成「缺少开始节点」。

import (
	"context"
	"errors"
	"strings"
	"testing"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
)

// stubLoop 记下派发参数；wantErr 非空时当场失败（模拟引擎拒收）。
type stubLoop struct {
	calls   int
	worker  string
	task    string
	session string
	wantErr error
}

func (s *stubLoop) RunForWorkerAsync(workerID, task, chatSessionID string, _ loopsvc.RunOptions) (*loopdao.LoopRun, error) {
	s.calls++
	s.worker, s.task, s.session = workerID, task, chatSessionID
	if s.wantErr != nil {
		return nil, s.wantErr
	}
	return &loopdao.LoopRun{ID: "lr1"}, nil
}

// genericWF 一枚只有 开始→模型→结束 的通用画布（不含投递节点，故不走 applypilot 那一支）。
func genericWF() *Workflow {
	return &Workflow{
		ID:       "wf_g1",
		Name:     "默认工作流",
		WorkerID: "w1",
		Graph: WorkflowGraph{Nodes: []GraphNode{
			{ID: "n_start", Type: NodeStart, Name: "开始"},
			{ID: "n_model", Type: NodeModel, Name: "模型思考", Config: map[string]any{"prompt": "把简历按 JD 重排"}},
			{ID: "n_end", Type: NodeEnd, Name: "结束"},
		}},
	}
}

// 真派发：状态、派给谁、会话键、任务文本里的步骤与节点提示词，四处都要落地。
func TestApplyPilotRunner_GenericCanvasDispatchesForReal(t *testing.T) {
	loop := &stubLoop{}
	runner := NewApplyPilotRunner(ApplyPilotRunnerDeps{Loop: loop, Log: testLogger{}})
	status, summary := runner.RunWorkflow(context.Background(), genericWF(), "manual")
	if status != RunOK {
		t.Fatalf("已绑员工且引擎就位就该真派发，实得 %s（%s）", status, summary)
	}
	if loop.calls != 1 {
		t.Fatalf("应恰好派发一次，实得 %d 次", loop.calls)
	}
	if loop.worker != "w1" {
		t.Fatalf("派给了 %q，应为工作流绑定的 w1", loop.worker)
	}
	if loop.session != "wf-wf_g1" {
		t.Fatalf("会话键要按工作流归拢（跨轮累积上下文），实得 %q", loop.session)
	}
	if !strings.Contains(loop.task, "把简历按 JD 重排") {
		t.Fatalf("任务文本没带上节点里的提示词，员工收到的只是节点名：%q", loop.task)
	}
	if strings.Contains(summary, "模拟") {
		t.Fatalf("摘要不许出现「模拟」字样（那是假成功那张皮）：%s", summary)
	}
	if !strings.Contains(summary, "1 个步骤") {
		t.Fatalf("摘要应报派发出去几个步骤（开始/结束不算），实得：%s", summary)
	}
}

// 引擎没装配：skipped 且点名，绝不能回 ok。
func TestApplyPilotRunner_GenericCanvasWithoutEngineIsNamed(t *testing.T) {
	runner := NewApplyPilotRunner(ApplyPilotRunnerDeps{Log: testLogger{}})
	status, summary := runner.RunWorkflow(context.Background(), genericWF(), "manual")
	if status == RunOK {
		t.Fatalf("没有执行引擎却回 ok，就是假装跑完：%s", summary)
	}
	if status != RunSkipped || !strings.Contains(summary, "执行引擎未装配") {
		t.Fatalf("应点名「执行引擎未装配」，实得 %s / %s", status, summary)
	}
}

// 没绑员工：画布没人能跑，skipped 且点名。
func TestApplyPilotRunner_GenericCanvasWithoutWorkerIsNamed(t *testing.T) {
	wf := genericWF()
	wf.WorkerID = "   "
	loop := &stubLoop{}
	runner := NewApplyPilotRunner(ApplyPilotRunnerDeps{Loop: loop, Log: testLogger{}})
	status, summary := runner.RunWorkflow(context.Background(), wf, "manual")
	if loop.calls != 0 {
		t.Fatalf("没绑员工却派发了 %d 次", loop.calls)
	}
	if status != RunSkipped || !strings.Contains(summary, "没绑定员工") {
		t.Fatalf("应点名「没绑定员工」，实得 %s / %s", status, summary)
	}
}

// 只有开始/结束：没有一个要干的步骤，别把「空转」说成「跑完」。
func TestApplyPilotRunner_GenericCanvasWithNoExecutableStepIsNamed(t *testing.T) {
	wf := genericWF()
	wf.Graph.Nodes = []GraphNode{
		{ID: "n_start", Type: NodeStart, Name: "开始"},
		{ID: "n_end", Type: NodeEnd, Name: "结束"},
	}
	loop := &stubLoop{}
	runner := NewApplyPilotRunner(ApplyPilotRunnerDeps{Loop: loop, Log: testLogger{}})
	status, summary := runner.RunWorkflow(context.Background(), wf, "manual")
	if loop.calls != 0 {
		t.Fatalf("没有步骤却派发了 %d 次", loop.calls)
	}
	if status != RunSkipped || !strings.Contains(summary, "没有可执行的步骤") {
		t.Fatalf("应点名「没有可执行的步骤」，实得 %s / %s", status, summary)
	}
}

// 派发当场失败：failed 且带上病因，不许吞掉。
func TestApplyPilotRunner_GenericDispatchFailureIsNamed(t *testing.T) {
	loop := &stubLoop{wantErr: errors.New("worker 画布读不出来")}
	runner := NewApplyPilotRunner(ApplyPilotRunnerDeps{Loop: loop, Log: testLogger{}})
	status, summary := runner.RunWorkflow(context.Background(), genericWF(), "manual")
	if status != RunFailed {
		t.Fatalf("派发失败应记 failed，实得 %s（%s）", status, summary)
	}
	if !strings.Contains(summary, "worker 画布读不出来") {
		t.Fatalf("摘要没带上派发失败的病因：%s", summary)
	}
}

// #24：库里那份画布读不出来时，运行路径必须点名「画布读不出来」——
// 既不能被读成「缺少开始节点」，也不能退回通用那一支报「模拟执行 0 个节点」。
func TestApplyPilotRunner_UnreadableCanvasIsNamedAtRunTime(t *testing.T) {
	wf := genericWF()
	wf.Graph = WorkflowGraph{}
	wf.GraphUnreadable = true
	wf.GraphErr = "invalid character 'o' in literal null"
	loop := &stubLoop{}
	apRunner := NewApplyPilotRunner(ApplyPilotRunnerDeps{Loop: loop, Log: testLogger{}})
	status, summary := apRunner.RunWorkflow(context.Background(), wf, "auto")
	if status != RunFailed {
		t.Fatalf("画布读不出来必须失败，实得 %s（%s）", status, summary)
	}
	if !strings.Contains(summary, "画布读不出来") {
		t.Fatalf("要点名「画布读不出来」，实得：%s", summary)
	}
	if strings.Contains(summary, "缺少开始节点") || strings.Contains(summary, "模拟") {
		t.Fatalf("把病因报成了别的东西（用户会去改画布而该修的是库）：%s", summary)
	}
	if loop.calls != 0 {
		t.Fatalf("读不出来的画布不许派发，实得 %d 次", loop.calls)
	}
}
