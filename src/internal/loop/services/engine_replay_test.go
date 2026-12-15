package services_test

import (
	"testing"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/services"
)

// 「按固化快照回放」的引擎侧不变量：本轮既不读员工当前画布，也不 seeds。
// 一旦偷偷 seeds，回放就会变成「按出厂默认图跑」，且顺手把用户那张被清空的画布改了——
// 正是用户报的「重新执行没有还原上次的工作过程」。
func replaySnap() *loopdao.GraphSnapshot {
	return &loopdao.GraphSnapshot{
		Mode: loopdao.LoopModeStrict, LoopType: loopdao.LoopTypeStandard, MaxIterations: 12,
		Nodes: []*loopdao.LoopNode{
			{ID: "r1", WorkerID: "w-autoseed", Type: loopdao.LoopNodeStart, OrderNo: 1, TaskDesc: "开始"},
			{ID: "r2", WorkerID: "w-autoseed", Type: loopdao.LoopNodeModel, OrderNo: 2, TaskDesc: "回放专用模型节点",
				WorkSystemPrompt: "按固化的提示词执行"},
			{ID: "r3", WorkerID: "w-autoseed", Type: loopdao.LoopNodeEnd, OrderNo: 3, TaskDesc: "结束"},
		},
		Edges: []*loopdao.LoopEdge{
			{ID: "re1", WorkerID: "w-autoseed", FromNode: "r1", ToNode: "r2", Seq: 1},
			{ID: "re2", WorkerID: "w-autoseed", FromNode: "r2", ToNode: "r3", Seq: 1},
		},
	}
}

// 把当前画布做成「closed + 节点全空」：正常路径必然 seeds，override 路径一步都不许动它。
func emptyClosedCanvas(t *testing.T) func(h *autoSeedHarness) {
	t.Helper()
	return func(h *autoSeedHarness) {
		if err := loopdao.SeedDefaultAgentLoop(h.db, h.wid, loopdao.WorkerConfig{}); err != nil {
			t.Fatal(err)
		}
		if _, err := h.db.Exec(`DELETE FROM agentloop_nodes WHERE worker_id=?`, h.wid); err != nil {
			t.Fatal(err)
		}
		if _, err := h.db.Exec(`DELETE FROM agentloop_edges WHERE worker_id=?`, h.wid); err != nil {
			t.Fatal(err)
		}
		if _, err := h.db.Exec(`UPDATE agentloop_graphs SET enabled=0, mode='closed' WHERE worker_id=?`, h.wid); err != nil {
			t.Fatal(err)
		}
	}
}

func TestEngineGraphOverrideRunsSnapshotWithoutReseeding(t *testing.T) {
	h := newAutoSeedHarness(t, emptyClosedCanvas(t))
	defer h.close()

	snap := replaySnap().ForWorker(h.wid)
	run, err := h.eng.RunForWorker(h.wid, "回放一次周报任务", "", services.RunOptions{GraphOverride: snap})
	if err != nil {
		t.Fatalf("带快照的运行不该报错：%v", err)
	}
	if run.Status != loopdao.LoopStatusDone {
		t.Fatalf("回放应正常收口，实际 status=%s err=%s", run.Status, run.ErrorMsg)
	}
	ns, err := h.nodes.ListByWorker(h.wid)
	if err != nil {
		t.Fatal(err)
	}
	if len(ns) != 0 {
		t.Fatalf("override 时绝不能 seeds 当前画布，实际写进了 %d 个节点", len(ns))
	}
	g, err := h.loops.GetByWorker(h.wid)
	if err != nil {
		t.Fatal(err)
	}
	if g == nil || g.Enabled || g.Mode != loopdao.LoopModeClosed {
		t.Fatalf("override 不该改动员工画布的启用状态/模式：%+v", g)
	}
}

func TestEngineGraphOverrideRejectsInvalidSnapshotWithoutTouchingCanvas(t *testing.T) {
	h := newAutoSeedHarness(t, emptyClosedCanvas(t))
	defer h.close()

	bad := replaySnap().ForWorker(h.wid)
	bad.Nodes = bad.Nodes[:2] // 拿掉 end：校验必然报 V-LOOP-END
	if _, err := h.eng.RunForWorker(h.wid, "坏快照", "", services.RunOptions{GraphOverride: bad}); err == nil {
		t.Fatal("坏快照必须报错，不能静默换成默认画布跑")
	}
	ns, err := h.nodes.ListByWorker(h.wid)
	if err != nil {
		t.Fatal(err)
	}
	if len(ns) != 0 {
		t.Fatalf("坏快照也不许触发 seeds，实际写进了 %d 个节点", len(ns))
	}
}

func TestEngineGraphSnapshotOfReadsWholeCanvas(t *testing.T) {
	h := newAutoSeedHarness(t, func(h *autoSeedHarness) {
		if err := loopdao.SeedDefaultAgentLoop(h.db, h.wid, loopdao.WorkerConfig{}); err != nil {
			t.Fatal(err)
		}
	})
	defer h.close()

	snap, err := h.eng.GraphSnapshotOf(h.wid)
	if err != nil || snap == nil {
		t.Fatalf("读整图快照失败：err=%v snap=%v", err, snap)
	}
	ns, _ := h.nodes.ListByWorker(h.wid)
	es, _ := h.edges.ListByWorker(h.wid)
	if len(snap.Nodes) != len(ns) || len(snap.Edges) != len(es) {
		t.Fatalf("快照少了节点/连线：%d/%d vs %d/%d", len(snap.Nodes), len(ns), len(snap.Edges), len(es))
	}
	hasEnd := false
	for _, n := range snap.Nodes {
		if n.Type == loopdao.LoopNodeEnd {
			hasEnd = true
		}
		if n.ID == "" || n.WorkerID != h.wid {
			t.Fatalf("快照节点属性不完整：%+v", n)
		}
	}
	if !hasEnd {
		t.Fatal("快照里没有结束节点")
	}
	// SnapshotFromGraph 是深拷贝：改快照不能反向改到 DAO 那批读数。
	live := loopdao.SnapshotFromGraph(nil, ns, es)
	before := ns[0].TaskDesc
	live.Nodes[0].TaskDesc = "改了快照"
	if ns[0].TaskDesc != before {
		t.Fatal("快照与 DAO 返回的行共用了指针")
	}
}
