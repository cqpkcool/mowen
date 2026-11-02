package workflow

// #22 的收尾一刀：派发给员工的步骤顺序必须跟着**连线**，不是跟着节点被登记的数组顺序。
// 旧实现按数组顺序列步骤，而数组顺序只是「谁先被拖上画布」——任务文本第一句却承诺
// 「按画布顺序完成下列步骤」，那就是替用户重排了他画的工作流（口径②：不许说盘上去不到的话）。

import (
	"context"
	"strings"
	"testing"
)

// wfWiredOutOfArrayOrder 一条「数组顺序与连线顺序相反」的画布：
// 用户先把 n_c 拖上画布、后拖 n_b，再连成 start→n_b→n_c→end。
func wfWiredOutOfArrayOrder() *Workflow {
	return &Workflow{
		ID: "wf_ord1", Name: "顺序画布", WorkerID: "w1",
		Graph: WorkflowGraph{
			Nodes: []GraphNode{
				{ID: "n_start", Type: NodeStart, Name: "开始"},
				{ID: "n_c", Type: NodeModel, Name: "第三步", Config: map[string]any{"prompt": "丙"}},
				{ID: "n_b", Type: NodeModel, Name: "第二步", Config: map[string]any{"prompt": "乙"}},
				{ID: "n_end", Type: NodeEnd, Name: "结束"},
			},
			Edges: []GraphEdge{
				{ID: "e1", From: "n_start", To: "n_b"},
				{ID: "e2", From: "n_b", To: "n_c"},
				{ID: "e3", From: "n_c", To: "n_end"},
			},
		},
	}
}

// wfRunGeneric 用与既有通用画布判据同一套夹具跑一趟，回任务文本与摘要。
func wfRunGeneric(t *testing.T, wf *Workflow) (string, string) {
	t.Helper()
	loop := &stubLoop{}
	runner := NewApplyPilotRunner(ApplyPilotRunnerDeps{Loop: loop, Log: testLogger{}})
	status, summary := runner.RunWorkflow(context.Background(), wf, "manual")
	if status != RunOK {
		t.Fatalf("已绑员工且引擎就位就该真派发，实得 %s（%s）", status, summary)
	}
	if loop.calls != 1 {
		t.Fatalf("应恰好派发一次，实得 %d 次", loop.calls)
	}
	return loop.task, summary
}

func TestApplyPilotRunner_CanvasStepsFollowEdges(t *testing.T) {
	task, summary := wfRunGeneric(t, wfWiredOutOfArrayOrder())
	if i, j := strings.Index(task, "：乙"), strings.Index(task, "：丙"); i < 0 || j < 0 || i > j {
		t.Fatalf("步骤要按连线走（乙在丙之前），实得 task=%q", task)
	}
	if !strings.Contains(task, "1. 第二步") || !strings.Contains(task, "2. 第三步") {
		t.Fatalf("步骤编号要跟着连线顺序重排，实得 task=%q", task)
	}
	// 走到结束节点是「汇合」，不是要干的活；把它列进步骤就等于替用户多干一步。
	if strings.Contains(task, "开始") || strings.Contains(task, "结束") {
		t.Fatalf("开始/结束只是端点，不许出现在步骤清单里：task=%q", task)
	}
	if !strings.Contains(summary, "2 个步骤") {
		t.Fatalf("摘要报的步骤数要等于连线上真有的步骤，实得 %s", summary)
	}
}

func TestApplyPilotRunner_CanvasUnwiredStepStillDispatched(t *testing.T) {
	wf := wfWiredOutOfArrayOrder()
	// 一个谁都没连的节点：不能因为「走不到」就被静默丢掉。
	wf.Graph.Nodes = append(wf.Graph.Nodes, GraphNode{
		ID: "n_orphan", Type: NodeModel, Name: "孤立的步骤", Config: map[string]any{"prompt": "孤"},
	})
	task, _ := wfRunGeneric(t, wf)
	if !strings.Contains(task, "：孤") {
		t.Fatalf("连不上线的步骤不许静默少一个，实得 task=%q", task)
	}
}

func TestApplyPilotRunner_CanvasWithoutStartKeepsArrayOrder(t *testing.T) {
	wf := &Workflow{
		ID: "wf_ord2", Name: "没开始的画布", WorkerID: "w1",
		Graph: WorkflowGraph{Nodes: []GraphNode{
			{ID: "n_a", Type: NodeModel, Name: "甲", Config: map[string]any{"prompt": "甲"}},
			{ID: "n_b", Type: NodeModel, Name: "乙", Config: map[string]any{"prompt": "乙"}},
		}},
	}
	task, _ := wfRunGeneric(t, wf)
	if i, j := strings.Index(task, "：甲"), strings.Index(task, "：乙"); i < 0 || j < 0 || i > j {
		t.Fatalf("无线路可走时退回登记顺序，不许丢也不许重排，实得 task=%q", task)
	}
}

func TestApplyPilotRunner_CanvasCycleTerminates(t *testing.T) {
	wf := &Workflow{
		ID: "wf_ord3", Name: "有环的画布", WorkerID: "w1",
		Graph: WorkflowGraph{
			Nodes: []GraphNode{
				{ID: "n_start", Type: NodeStart, Name: "开始"},
				{ID: "n_a", Type: NodeModel, Name: "甲", Config: map[string]any{"prompt": "甲"}},
				{ID: "n_b", Type: NodeModel, Name: "乙", Config: map[string]any{"prompt": "乙"}},
			},
			Edges: []GraphEdge{
				{ID: "e1", From: "n_start", To: "n_a"},
				{ID: "e2", From: "n_a", To: "n_b"},
				{ID: "e3", From: "n_b", To: "n_a"}, // 环
			},
		},
	}
	task, _ := wfRunGeneric(t, wf)
	if strings.Count(task, "：甲") != 1 || strings.Count(task, "：乙") != 1 {
		t.Fatalf("环上的节点每个只列一次，实得 task=%q", task)
	}
}

// wfBranch 一条分支画布：开始同时连向 甲 与 乙，节点数组顺序固定，
// 只有两条出边的**登记先后**按 first/second 变——于是判据量的就是「顺序跟着连线」这一件事。
func wfBranch(first, second string) *Workflow {
	return &Workflow{
		ID: "wf_ord4", Name: "分支画布", WorkerID: "w1",
		Graph: WorkflowGraph{
			Nodes: []GraphNode{
				{ID: "n_start", Type: NodeStart, Name: "开始"},
				{ID: "n_a", Type: NodeModel, Name: "甲", Config: map[string]any{"prompt": "甲"}},
				{ID: "n_b", Type: NodeModel, Name: "乙", Config: map[string]any{"prompt": "乙"}},
				{ID: "n_end", Type: NodeEnd, Name: "结束"},
			},
			Edges: []GraphEdge{
				{ID: "e1", From: "n_start", To: first},
				{ID: "e2", From: "n_start", To: second},
				{ID: "e3", From: first, To: "n_end"},
				{ID: "e4", From: second, To: "n_end"},
			},
		},
	}
}

// 分支被摊平成先后两步（派发只能给一条线性清单），摊平的次序取连线登记顺序。
func TestApplyPilotRunner_CanvasBranchFollowsEdgeRegistrationOrder(t *testing.T) {
	first, _ := wfRunGeneric(t, wfBranch("n_a", "n_b"))
	if i, j := strings.Index(first, "：甲"), strings.Index(first, "：乙"); i < 0 || j < 0 || i > j {
		t.Fatalf("先连甲那条线时甲要排在前面，实得 task=%q", first)
	}
	second, _ := wfRunGeneric(t, wfBranch("n_b", "n_a"))
	if i, j := strings.Index(second, "：甲"), strings.Index(second, "：乙"); i < 0 || j < 0 || j > i {
		t.Fatalf("换一种连线登记顺序，步骤先后必须跟着变（否则顺序不是连线给的），实得 task=%q", second)
	}
	if strings.Count(second, "：") != strings.Count(first, "：") {
		t.Fatalf("换连线不该改变步骤条数，first=%q second=%q", first, second)
	}
}
