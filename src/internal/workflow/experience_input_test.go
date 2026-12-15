package workflow

import (
	"context"
	"testing"
)

// 聊天录入节点：默认内容是「原会话输入的任务」，不是模型归纳出来的步骤清单。
func TestExperienceInputNode_DefaultIsOriginalTaskText(t *testing.T) {
	p := testPlaybook()
	w, err := NewExperienceWorkflow("", "w1", "", p)
	if err != nil {
		t.Fatal(err)
	}
	if !HasInputNode(w) {
		t.Fatal("提炼生成的工作流没有聊天录入节点")
	}
	if got := InputDefaultFromWorkflow(w); got != p.Source.TaskText {
		t.Fatalf("默认录入内容应是原任务原文 %q，实得 %q", p.Source.TaskText, got)
	}
	if got := ReplayTaskWithInput(w, ""); got != p.Source.TaskText {
		t.Fatalf("留空＝按默认重放：%q", got)
	}
	if got := ReplayTaskWithInput(w, "打开 google 搜索 gpt"); got != "打开 google 搜索 gpt" {
		t.Fatalf("录入新需求应替换入口文本：%q", got)
	}
	if !SetWorkflowInputDefault(w, "默认改成周报") || InputDefaultFromWorkflow(w) != "默认改成周报" {
		t.Fatal("节点属性窗改默认内容没生效")
	}
	// 重复提炼 / 重复保存不叠加第二枚录入节点。
	prependInputNode(&w.Graph, "再插一次")
	if n := countInputNodes(w); n != 1 {
		t.Fatalf("聊天录入节点应恰好 1 枚，实际 %d", n)
	}
}

func countInputNodes(w *Workflow) int {
	n := 0
	for _, x := range w.Graph.Nodes {
		if x.Type == NodeInput {
			n++
		}
	}
	return n
}

// 老一代经验工作流没有录入节点：运行弹窗预填仍要落回原任务原文，不能给个空框。
func TestExperienceInputNode_LegacyWorkflowFallsBackToReplayTask(t *testing.T) {
	p := testPlaybook()
	w, err := NewExperienceWorkflow("", "w1", "", p)
	if err != nil {
		t.Fatal(err)
	}
	w.Graph.Nodes = w.Graph.Nodes[1:] // 摘掉录入节点，模拟旧库里的那一行
	w.Graph.Edges = w.Graph.Edges[1:]
	if HasInputNode(w) {
		t.Fatal("这一条应模拟旧工作流（没有录入节点）")
	}
	if got := InputDefaultFromWorkflow(w); got != p.Source.TaskText {
		t.Fatalf("旧工作流要回落到原任务原文，实得 %q", got)
	}
}

// 任务原文缺失时退到经验摘要，至少不留空框。
func TestExperienceInputNode_FallsBackToSummary(t *testing.T) {
	p := testPlaybook()
	p.Source.TaskText = ""
	w, err := NewExperienceWorkflow("", "w1", "", p)
	if err != nil {
		t.Fatal(err)
	}
	if got := InputDefaultFromWorkflow(w); got != p.Summary {
		t.Fatalf("应回落到经验摘要 %q，实得 %q", p.Summary, got)
	}
}

type inputProbeRunner struct{ got string }

func (p *inputProbeRunner) RunWorkflow(ctx context.Context, _ *Workflow, _ string) (string, string) {
	p.got = RunInputFrom(ctx)
	return RunOK, "跑完"
}

func TestRunInput_TravelsThroughContextOnly(t *testing.T) {
	ctx := withRunInput(context.Background(), "打开 google 搜索 gpt")
	if got := RunInputFrom(ctx); got != "打开 google 搜索 gpt" {
		t.Fatalf("ctx 上的录入文本丢了：%q", got)
	}
	if got := RunInputFrom(context.Background()); got != "" {
		t.Fatalf("自动触发没录入时应是空串（按默认重放），实得 %q", got)
	}
	// 走真 Executor：录入文本要送到执行体的 ctx 上，且不写回 Workflow。
	p := testPlaybook()
	w, _ := NewExperienceWorkflow("", "w1", "", p)
	before := InputDefaultFromWorkflow(w)
	probe := &inputProbeRunner{}
	if res := NewExecutor(probe).Execute(w, "manual", "一次性新需求"); res.Status != RunOK {
		t.Fatalf("执行结果不对：%+v", res)
	}
	if probe.got != "一次性新需求" {
		t.Fatalf("执行体没拿到录入文本：%q", probe.got)
	}
	if after := InputDefaultFromWorkflow(w); after != before {
		t.Fatalf("录入文本污染了工作流定义：%q → %q", before, after)
	}
}
