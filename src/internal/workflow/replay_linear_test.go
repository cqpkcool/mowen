package workflow

import (
	"context"
	"strings"
	"testing"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
)

// 带环的出厂式 workloop 画布：start → model → tools → branch → model（回环）/ end。
func cyclicReplaySnapshot() *loopdao.GraphSnapshot {
	n := func(id, typ string) *loopdao.LoopNode {
		return &loopdao.LoopNode{ID: id, WorkerID: "w1", Type: typ, TaskDesc: id}
	}
	e := func(id, from, to string, seq int) *loopdao.LoopEdge {
		return &loopdao.LoopEdge{ID: id, WorkerID: "w1", FromNode: from, ToNode: to, Seq: seq}
	}
	return &loopdao.GraphSnapshot{
		Mode: loopdao.LoopModeStrict, LoopType: loopdao.LoopTypeStandard, MaxIterations: 12,
		Nodes: []*loopdao.LoopNode{
			n("n_start", loopdao.LoopNodeStart), n("n_model", loopdao.LoopNodeModel),
			n("n_tools", loopdao.LoopNodeTools), n("n_branch", loopdao.LoopNodeBranch),
			n("n_end", loopdao.LoopNodeEnd),
		},
		Edges: []*loopdao.LoopEdge{
			e("e1", "n_start", "n_model", 0),
			e("e2", "n_model", "n_tools", 0), e("e3", "n_model", "n_end", 1),
			e("e4", "n_tools", "n_branch", 0),
			e("e5", "n_branch", "n_model", 0), e("e6", "n_branch", "n_end", 1),
		},
	}
}

func TestLinearizeReplayGraph_IsAcyclicAndKeepsEveryNode(t *testing.T) {
	snap := cyclicReplaySnapshot()
	out, err := LinearizeReplayGraph(snap)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Nodes) != len(snap.Nodes) {
		t.Fatalf("线性化把节点弄丢了：%d → %d", len(snap.Nodes), len(out.Nodes))
	}
	// 真过一遍引擎的运行前校验：少入边 / 到不了 end 都会在这里被点名。
	if v := loopsvc.ValidateForRun(&loopdao.AgentLoop{WorkerID: "w1", Enabled: true}, out.Nodes, out.Edges); len(v) > 0 {
		t.Fatalf("线性化后的图过不了 ValidateForRun：%+v", v)
	}
	// 无环：任何一条边都不能指回链上更早的节点。
	pos := map[string]int{}
	for i, nd := range out.Nodes {
		pos[nd.ID] = i
	}
	for _, ed := range out.Edges {
		if pos[ed.ToNode] <= pos[ed.FromNode] && ed.ToNode != "n_end" {
			t.Fatalf("还有回边 %s → %s（%d → %d）", ed.FromNode, ed.ToNode, pos[ed.FromNode], pos[ed.ToNode])
		}
	}
	// end 恒在链尾；每个非 end 节点都有一条 seq 更大的兜底出边或主链直连 end。
	last := out.Nodes[len(out.Nodes)-1]
	if last.Type != loopdao.LoopNodeEnd {
		t.Fatalf("end 没排在链尾：%s/%s", last.ID, last.Type)
	}
	toEnd := map[string]bool{}
	for _, ed := range out.Edges {
		if ed.ToNode == last.ID {
			toEnd[ed.FromNode] = true
		}
	}
	for _, nd := range out.Nodes[:len(out.Nodes)-1] {
		if !toEnd[nd.ID] {
			t.Fatalf("节点 %s 没有通往 end 的出边，model 无工具调用时会提前收场", nd.ID)
		}
	}
}

// 只由回边挂着、或干脆孤立的节点也不许丢（上一轮明确要求「包含所有 workloop 节点」）。
func TestLinearizeReplayGraph_KeepsOrphanNodes(t *testing.T) {
	snap := cyclicReplaySnapshot()
	snap.Nodes = append(snap.Nodes, &loopdao.LoopNode{ID: "n_island", WorkerID: "w1", Type: loopdao.LoopNodeModel, TaskDesc: "孤立节点"})
	out, err := LinearizeReplayGraph(snap)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Nodes) != len(snap.Nodes) {
		t.Fatalf("孤立节点被丢了：%d → %d", len(snap.Nodes), len(out.Nodes))
	}
	if v := loopsvc.ValidateForRun(&loopdao.AgentLoop{WorkerID: "w1", Enabled: true}, out.Nodes, out.Edges); len(v) > 0 {
		t.Fatalf("补进孤立节点后过不了校验：%+v", v)
	}
}

type captureLoop struct {
	task     string
	override *loopdao.GraphSnapshot
	calls    int
}

func (l *captureLoop) RunForWorkerAsync(_ string, task, _ string, opts loopsvc.RunOptions) (*loopdao.LoopRun, error) {
	l.task, l.override, l.calls = task, opts.GraphOverride, l.calls+1
	return &loopdao.LoopRun{ID: "lr-capture"}, nil
}

func replayRunnerForTest(t *testing.T) (*ApplyPilotRunner, *Workflow) {
	t.Helper()
	p := testPlaybook()
	p.Source.TaskText = "打开百度搜索 muse"
	w, err := NewExperienceWorkflowWithGraph("搜索流程", "w1", "", p, cyclicReplaySnapshot())
	if err != nil {
		t.Fatal(err)
	}
	return NewApplyPilotRunner(ApplyPilotRunnerDeps{Loop: &captureLoop{}}), w
}

// ReplayGraphForRun 必须原样留住回环：砍掉它，「打开百度搜索」这类多轮工具任务
// 第一轮还在探环境，工具结果回来就 tools→end 了（2026-11-07 真机事故）。
func TestReplayGraphForRun_KeepsLoopBackEdgesAndAlwaysReachesEnd(t *testing.T) {
	snap := cyclicReplaySnapshot()
	out, err := ReplayGraphForRun(snap)
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Nodes) != len(snap.Nodes) {
		t.Fatalf("节点被弄丢了：%d → %d", len(snap.Nodes), len(out.Nodes))
	}
	if len(out.Edges) < len(snap.Edges) {
		t.Fatalf("原始连线被删了：%d → %d", len(snap.Edges), len(out.Edges))
	}
	back := false
	for _, e := range out.Edges {
		if e.ID == "e5" && e.FromNode == "n_branch" && e.ToNode == "n_model" {
			back = true
		}
	}
	if !back {
		t.Fatal("branch→model 的回环被删掉了，回放只剩一轮模型")
	}
	// 兜底边不能抢主链：每个非 end 节点都有一条 replay_end_* 边，且 seq 严格大于
	// 该节点原有出边的最大 seq（sortEdges 后主链与回环永远先被选中）。
	maxOrig := map[string]int{}
	fallback := map[string]int{}
	for _, e := range out.Edges {
		if strings.HasPrefix(e.ID, "replay_end_") {
			fallback[e.FromNode] = e.Seq
			continue
		}
		if e.Seq > maxOrig[e.FromNode] {
			maxOrig[e.FromNode] = e.Seq
		}
	}
	for _, n := range out.Nodes {
		if n.Type == loopdao.LoopNodeEnd {
			continue
		}
		seq, ok := fallback[n.ID]
		if !ok {
			t.Fatalf("节点 %s 没有通往 end 的兜底出边", n.ID)
		}
		if seq <= maxOrig[n.ID] {
			t.Fatalf("节点 %s 的兜底边 seq=%d 会抢在原有出边(max=%d)前面", n.ID, seq, maxOrig[n.ID])
		}
	}
	if v := loopsvc.ValidateForRun(&loopdao.AgentLoop{WorkerID: "w1", Enabled: true}, out.Nodes, out.Edges); len(v) > 0 {
		t.Fatalf("回放图过不了 ValidateForRun：%+v", v)
	}
}

// 真机形状：tools 执行完的第一条出边必须回到 model，而不是直接 end。
// 日志里 18:27 那轮就是从 tools 直接 -> end，于是只调了 1 次模型。
func TestReplayGraphForRun_ToolsReturnToModelNotEnd(t *testing.T) {
	n := func(id, typ string) *loopdao.LoopNode {
		return &loopdao.LoopNode{ID: id, WorkerID: "w1", Type: typ, TaskDesc: id}
	}
	e := func(id, from, to string, seq int) *loopdao.LoopEdge {
		return &loopdao.LoopEdge{ID: id, WorkerID: "w1", FromNode: from, ToNode: to, Seq: seq}
	}
	snap := &loopdao.GraphSnapshot{
		Mode: loopdao.LoopModeStrict, LoopType: loopdao.LoopTypeStandard, MaxIterations: 12,
		Nodes: []*loopdao.LoopNode{
			n("start", loopdao.LoopNodeStart), n("model", loopdao.LoopNodeModel),
			n("branch", loopdao.LoopNodeBranch), n("tools", loopdao.LoopNodeTools),
			n("end", loopdao.LoopNodeEnd),
		},
		Edges: []*loopdao.LoopEdge{
			e("e1", "start", "model", 1),
			e("e2", "model", "branch", 1),
			e("e3", "branch", "tools", 1), e("e4", "branch", "end", 2),
			e("e5", "tools", "model", 1),
		},
	}
	out, err := ReplayGraphForRun(snap)
	if err != nil {
		t.Fatal(err)
	}
	best, bestSeq := "", 1<<30
	for _, ed := range out.Edges {
		if ed.FromNode != "tools" || ed.Seq >= bestSeq {
			continue
		}
		best, bestSeq = ed.ToNode, ed.Seq
	}
	if best != "model" {
		t.Fatalf("tools 的第一条出边指向 %q（seq=%d），期望回到 model 继续迭代", best, bestSeq)
	}
}

// 真机事故复刻：.mowen/worker.db 里「打开百度搜索muse」那条固化图。
// start→model→branch→tools→model 是回环，branch→end 是收敛出口，
// branch 规则的 to 按原始 node id 写。补兜底边之后：回环还在、规则仍对得上、
// tools 的第一条出边仍是回 model（上一版线性化就是在这里改成 tools→end 的）。
func TestReplayGraphForRun_RealSnapshotKeepsRouteRulesAligned(t *testing.T) {
	const (
		idStart  = "ln-mv9qsy5s190ff4a"
		idModel  = "ln-mv9qsy5s2f21b03"
		idBranch = "ln-mv9qsy5s3455105"
		idTools  = "ln-mv9qsy5s40108ef"
		idEnd    = "ln-mv9qsy5s55753ed"
		cond     = `{"rules":[{"to":"ln-mv9qsy5s40108ef","type":"toolcalls","when":"any"},` +
			`{"to":"ln-mv9qsy5s55753ed","type":"toolcalls","when":"none"}]}`
	)
	n := func(id, typ, branchCond string) *loopdao.LoopNode {
		return &loopdao.LoopNode{ID: id, WorkerID: "w1", Type: typ, TaskDesc: id, BranchCondJSON: branchCond}
	}
	e := func(id, from, to string, seq int) *loopdao.LoopEdge {
		return &loopdao.LoopEdge{ID: id, WorkerID: "w1", FromNode: from, ToNode: to, Seq: seq}
	}
	snap := &loopdao.GraphSnapshot{
		Mode: loopdao.LoopModeStrict, LoopType: loopdao.LoopTypeStandard, MaxIterations: 12,
		Nodes: []*loopdao.LoopNode{
			n(idStart, loopdao.LoopNodeStart, ""), n(idModel, loopdao.LoopNodeModel, ""),
			n(idBranch, loopdao.LoopNodeBranch, cond), n(idTools, loopdao.LoopNodeTools, ""),
			n(idEnd, loopdao.LoopNodeEnd, ""),
		},
		Edges: []*loopdao.LoopEdge{
			e("e1", idStart, idModel, 1),
			e("e2", idModel, idBranch, 1),
			e("e3", idBranch, idTools, 1), e("e4", idBranch, idEnd, 2),
			e("e5", idTools, idModel, 1),
		},
	}
	out, err := ReplayGraphForRun(snap)
	if err != nil {
		t.Fatal(err)
	}
	firstTools, toolsSeq := "", 1<<30
	branchTo := map[string]bool{}
	for _, ed := range out.Edges {
		if ed.FromNode == idTools && ed.Seq < toolsSeq {
			firstTools, toolsSeq = ed.ToNode, ed.Seq
		}
		if ed.FromNode == idBranch {
			branchTo[ed.ToNode] = true
		}
	}
	if firstTools != idModel {
		t.Fatalf("tools 第一条出边是 %q（seq=%d），期望回 model：这正是「立即执行没有原来的效果」的那一刀", firstTools, toolsSeq)
	}
	// 规则里两个 to 都必须在输出图里还有对应出边，否则 filterBranchEdges 会整条筛空、走首边兜底。
	if !branchTo[idTools] || !branchTo[idEnd] {
		t.Fatalf("branch 规则指向的节点丢了出边：tools=%v end=%v", branchTo[idTools], branchTo[idEnd])
	}
	for _, nd := range out.Nodes {
		if nd.ID == idBranch && nd.BranchCondJSON != cond {
			t.Fatal("补兜底边时把 branch 的原始判定规则改掉了")
		}
	}
	if v := loopsvc.ValidateForRun(&loopdao.AgentLoop{WorkerID: "w1", Enabled: true}, out.Nodes, out.Edges); len(v) > 0 {
		t.Fatalf("真机形状过不了 ValidateForRun：%+v", v)
	}
}

// 用户不改录入内容＝原任务重放；改了＝新需求走同一套固化流程。
//
// 2026-11-07 起 RunWorkflow 不再把 legacy 配置图派给 agentloop（见
// TestRunWorkflow_RefusesLegacyReplayGraph）。这里直接调 runReplay，只为继续钉住
// 「ReplayTaskWithInput + ReplayGraphForRun」两枚旧工具自身的形状；生产路径已不走它。
func TestRunReplay_ChatInputReplacesTaskAndKeepsLoopBackEdges(t *testing.T) {
	for _, tc := range []struct {
		name, input, wantTask, wantLabel string
	}{
		{"默认重放", "", "打开百度搜索 muse", "原任务重放"},
		{"录入新需求", "打开 google 搜索 gpt", "打开 google 搜索 gpt", "用户录入"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runner, w := replayRunnerForTest(t)
			loop := runner.loop.(*captureLoop)
			ctx := withRunInput(context.Background(), tc.input)
			snap, err := ReplaySnapshotFromWorkflow(w)
			if err != nil || snap == nil {
				t.Fatalf("legacy 夹具读不出快照：%v", err)
			}
			st, summary := runner.runReplay(ctx, w, snap)
			if st != RunOK {
				t.Fatalf("派发失败：%s / %s", st, summary)
			}
			if loop.calls != 1 || loop.task != tc.wantTask {
				t.Fatalf("引擎收到的任务文本不对：calls=%d task=%q", loop.calls, loop.task)
			}
			if !strings.Contains(summary, tc.wantLabel) {
				t.Fatalf("运行记录没点名本轮输入来源：%s", summary)
			}
			if loop.override == nil {
				t.Fatal("没把固化流程交给引擎")
			}
			if v := loopsvc.ValidateForRun(&loopdao.AgentLoop{WorkerID: "w1", Enabled: true},
				loop.override.Nodes, loop.override.Edges); len(v) > 0 {
				t.Fatalf("送给引擎的图过不了运行前校验：%+v", v)
			}
			// 固化画布的回环必须原样交给引擎：线性化会把它砍掉，多轮工具任务只剩一轮。
			kept := false
			for _, ed := range loop.override.Edges {
				if ed.FromNode == "n_branch" && ed.ToNode == "n_model" {
					kept = true
				}
			}
			if !kept {
				t.Fatal("送给引擎的图丢了 branch→model 回环（会退化成只跑一次模型）")
			}
			// 执行身份仍是绑定员工（工作目录 / 模型 / 工具权限从他身上取）。
			for _, nd := range loop.override.Nodes {
				if nd.WorkerID != "w1" {
					t.Fatalf("节点 %s 的 worker 串了：%s", nd.ID, nd.WorkerID)
				}
			}
		})
	}
}
