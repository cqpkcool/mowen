package workflow

// 智能流程运行时回归（2026-11-08 用户裁定「每个智能步骤各调一次」）。
//
// 红线：智能只落在「这一格该填什么参数」，不许重新决策流程、不许重排步骤、
// 不许把录制式那条直调路径改掉；执行器不支持时必须明确报错，不能静默跳过或假装跑通。

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type smartPipelineExec struct {
	fakePipelineExec
	planCalls int
	planTasks []string
	planTools []string
	planPrev  []string
	planKey   []string
	lastArgs  map[string]string
	rewritten map[string]string
	note      string
	planErr   error
}

func (f *smartPipelineExec) InvokeTool(ctx context.Context, workerID, name string,
	args map[string]string) (string, error) {
	f.lastArgs = map[string]string{}
	for k, v := range args {
		f.lastArgs[k] = v
	}
	return f.fakePipelineExec.InvokeTool(ctx, workerID, name, args)
}

func (f *smartPipelineExec) PlanStepParams(_ context.Context, workerID, taskText, tool string,
	args map[string]string, smart []PipelineSmartParam, prevOutput string) (map[string]string, string, error) {
	f.planCalls++
	f.planTasks = append(f.planTasks, taskText)
	f.planTools = append(f.planTools, tool)
	f.planPrev = append(f.planPrev, prevOutput)
	for _, p := range smart {
		f.planKey = append(f.planKey, p.Key)
	}
	if workerID != "w1" {
		return nil, "", errors.New("员工身份串了：" + workerID)
	}
	if f.planErr != nil {
		return nil, "", f.planErr
	}
	out := map[string]string{}
	for k, v := range args {
		out[k] = v
	}
	for k, v := range f.rewritten {
		if _, ok := out[k]; ok {
			out[k] = v
		}
	}
	return out, f.note, nil
}

func smartWorkflowForTest(t *testing.T, smart []PipelineSmartParam) *Workflow {
	t.Helper()
	step := PipelineStep{Seq: 1, Kind: StepKindTool, Label: "搜索", Tool: "browser_search",
		Args: map[string]string{"command": "search muse"}, Smart: smart}
	g, err := PipelineGraph(&PipelineBlueprint{
		Steps: []PipelineStep{
			{Seq: 0, Kind: StepKindInput, Label: "聊天录入", Text: "打开百度搜索 muse"},
			step,
			{Seq: 2, Kind: StepKindModel, Label: "生成答复", Request: pipeRequest},
			{Seq: 3, Kind: StepKindOutput, Label: "上次的产出", Text: "搜到了"},
		},
		Cleanup: PipelineCleanup{ModelCalls: 1, ToolCalls: 1},
	}, testPlaybook())
	if err != nil {
		t.Fatal(err)
	}
	return &Workflow{ID: "wf_smart", Name: "搜索流水线", WorkerID: "w1", Graph: g}
}

func smartRunnerForTest(exec PipelineExecutor) *ApplyPilotRunner {
	return NewApplyPilotRunner(ApplyPilotRunnerDeps{
		Loop: &captureLoop{}, Pipeline: exec, Log: testLogger{},
	})
}

// 画布序列化 / 反序列化不能把 Smart 声明弄丢，否则落库后智能流程会退化成录制式。
func TestPipelineGraph_RoundTripsSmartParams(t *testing.T) {
	wf := smartWorkflowForTest(t, []PipelineSmartParam{{Key: "command", Hint: "按新任务重写", Original: "search muse"}})
	bp, err := PipelineFromWorkflow(wf)
	if err != nil || bp == nil {
		t.Fatalf("还原失败：%v", err)
	}
	if len(bp.Steps) != 4 || len(bp.Steps[1].Smart) != 1 ||
		bp.Steps[1].Smart[0].Key != "command" || bp.Steps[1].Smart[0].Original != "search muse" {
		t.Fatalf("智能参数没过画布 round-trip：%+v", bp.Steps)
	}
	recorded := smartWorkflowForTest(t, nil)
	bp2, err := PipelineFromWorkflow(recorded)
	if err != nil || len(bp2.Steps[1].Smart) != 0 {
		t.Fatalf("录制式不该带智能参数：%+v %v", bp2, err)
	}
}

// 智能步骤：恰好调一次模型，用新提示词生成这一格参数，再直调工具；步骤序列不变。
func TestRunWorkflow_SmartStepPlansParamsOncePerStep(t *testing.T) {
	exec := &smartPipelineExec{rewritten: map[string]string{"command": "search gpt"}}
	ctx := withRunInput(context.Background(), "打开 google 搜索 gpt")
	st, summary := smartRunnerForTest(exec).RunWorkflow(ctx,
		smartWorkflowForTest(t, []PipelineSmartParam{{Key: "command", Original: "search muse"}}), "manual")
	if st != RunOK {
		t.Fatalf("智能流程该真跑完，实得 %s（%s）", st, summary)
	}
	if exec.planCalls != 1 {
		t.Fatalf("一个智能步骤只该调一次模型，实得 %d 次", exec.planCalls)
	}
	if exec.planTasks[0] != "打开 google 搜索 gpt" || exec.planTools[0] != "browser_search" {
		t.Fatalf("没把本轮新提示词与工具名交给规划器：%v / %v", exec.planTasks, exec.planTools)
	}
	if len(exec.planKey) != 1 || exec.planKey[0] != "command" {
		t.Fatalf("只该声明 command 一枚参数：%v", exec.planKey)
	}
	if exec.lastArgs["command"] != "search gpt" {
		t.Fatalf("工具没用新参数直调：%v", exec.lastArgs)
	}
	calls, entry, _ := exec.snapshot()
	if strings.Join(calls, ",") != "tool:browser_search,model" {
		t.Fatalf("智能流程不许重新决策流程、不许改调用序列：%v", calls)
	}
	if entry != "打开 google 搜索 gpt" {
		t.Fatalf("入口文本没换成本轮新需求：%q", entry)
	}
	if !strings.Contains(summary, "智能流程另有 1 格") || !strings.Contains(summary, "每格各调一次模型") {
		t.Fatalf("运行记录没如实报智能步骤：%s", summary)
	}
}

// 录制式流程即使执行器支持规划器，也不许被顺手「智能化」。
func TestRunWorkflow_RecordedNeverCallsPlanner(t *testing.T) {
	exec := &smartPipelineExec{rewritten: map[string]string{"command": "被改坏的命令"}}
	st, summary := smartRunnerForTest(exec).RunWorkflow(
		withRunInput(context.Background(), "换个新需求"), smartWorkflowForTest(t, nil), "manual")
	if st != RunOK {
		t.Fatalf("录制式该照旧跑完：%s（%s）", st, summary)
	}
	if exec.planCalls != 0 {
		t.Fatalf("录制式不该调参数规划器，实得 %d 次", exec.planCalls)
	}
	if exec.lastArgs["command"] != "search muse" {
		t.Fatalf("录制式参数被改了：%v", exec.lastArgs)
	}
}

// 执行器不实现规划器时明确失败，绝不静默把智能参数当录制参数跑完还说成功。
func TestRunWorkflow_SmartStepWithoutPlannerFailsLoudly(t *testing.T) {
	st, summary := smartRunnerForTest(&fakePipelineExec{}).RunWorkflow(
		context.Background(), smartWorkflowForTest(t, []PipelineSmartParam{{Key: "command"}}), "manual")
	if st != RunFailed || !strings.Contains(summary, "执行器不支持运行时参数生成") {
		t.Fatalf("该明确失败并说清病因：%s / %s", st, summary)
	}
}

// 软降级：模型连不上但按录制参数跑完时，运行摘要必须带「降级」，不许冒充智能生效。
func TestRunWorkflow_SmartStepSoftFallbackIsReported(t *testing.T) {
	exec := &smartPipelineExec{note: "模型连不上，按录制参数执行"}
	st, summary := smartRunnerForTest(exec).RunWorkflow(context.Background(),
		smartWorkflowForTest(t, []PipelineSmartParam{{Key: "command"}}), "manual")
	if st != RunOK || !strings.Contains(summary, "［智能参数降级：模型连不上") {
		t.Fatalf("降级没写进本轮产出：%s / %s", st, summary)
	}
	if exec.lastArgs["command"] != "search muse" {
		t.Fatalf("降级时该按录制原文执行：%v", exec.lastArgs)
	}
	calls, _, _ := exec.snapshot()
	if strings.Join(calls, ",") != "tool:browser_search,model" {
		t.Fatalf("降级不该中断后续步骤：%v", calls)
	}
}

// 硬错误（上下文取消 / 模型配置缺失）必须中断，且说明后面的步骤一步没跑。
func TestRunWorkflow_SmartStepHardErrorStopsPipeline(t *testing.T) {
	exec := &smartPipelineExec{planErr: errors.New("没有可用模型配置")}
	st, summary := smartRunnerForTest(exec).RunWorkflow(context.Background(),
		smartWorkflowForTest(t, []PipelineSmartParam{{Key: "command"}}), "manual")
	if st != RunFailed || !strings.Contains(summary, "智能参数生成失败") ||
		!strings.Contains(summary, "后面的步骤一步都没跑") {
		t.Fatalf("硬错误该中断并说清代价：%s / %s", st, summary)
	}
	calls, _, _ := exec.snapshot()
	if len(calls) != 0 {
		t.Fatalf("规划失败后不该再调工具/模型：%v", calls)
	}
}
