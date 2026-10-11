package dao

import (
	"sort"
	"testing"
)

// 自动布局契约（2026-09-21 起为分层布局）。锁四件事：
//  1. 几何对齐：列距 = 节点宽 + HGap，行距 = 节点高 + VGap，端口中心落在节点边缘中点；
//  2. 分层正确：列号 = 最长路径深度，前进边的列间距恒为 (W+HGap) 的整数倍减节点宽；
//  3. 回边不参与分层（tools→model、branch2→e2e 这类回环不得把主流程拖回左列）；
//  4. 确定性：同一张图连算两次坐标逐位相同（重复点「自动布局」不得洗牌）。

// layoutColX 第 col 列的 x；layoutRowY 在给定 topY/层高下第 i 行的 y（测试辅助）。
func layoutColX(col int) int { return loopLayoutMarginX + col*(loopLayoutNodeW+loopLayoutHGap) }

func TestLoopDefaultPositionsLayered(t *testing.T) {
	nodes := []*LoopNode{
		{ID: "start", Type: LoopNodeStart, OrderNo: 1},
		{ID: "model", Type: LoopNodeModel, OrderNo: 2},
		{ID: "branch", Type: LoopNodeBranch, OrderNo: 3},
		{ID: "tools", Type: LoopNodeTools, OrderNo: 4},
		{ID: "end", Type: LoopNodeEnd, OrderNo: 5},
	}
	edges := []*LoopEdge{
		{FromNode: "start", ToNode: "model", Seq: 1},
		{FromNode: "model", ToNode: "branch", Seq: 1},
		{FromNode: "branch", ToNode: "tools", Seq: 1},
		{FromNode: "branch", ToNode: "end", Seq: 2},
		{FromNode: "tools", ToNode: "model", Seq: 1}, // 回边：不参与分层
	}
	pos := LoopDefaultPositions(nodes, edges)

	// 单节点层贴分量主轴（center=60+248/2=184 ⇒ y=184-40=144）；
	// 第 3 列两个节点（tools / end）分居上下两行（行距 = 80+88 = 168）。
	want := map[string][2]int{
		"start":  {layoutColX(0), 144},
		"model":  {layoutColX(1), 144},
		"branch": {layoutColX(2), 144},
		"tools":  {layoutColX(3), 60},
		"end":    {layoutColX(3), 228},
	}
	for id, w := range want {
		if got := pos[id]; got != w {
			t.Errorf("节点 %s 坐标不符：期望 (%d,%d)，实际 (%d,%d)", id, w[0], w[1], got[0], got[1])
		}
	}

	// 端口几何必须与前端渲染尺寸一致（RF_CV_W=96 / RF_CV_H=80 / 端口在方块垂直中点）。
	const rfW, rfH, rfPortY = 96, 80, 40
	if rfPortY != rfH/2 {
		t.Fatalf("前端端口中心 %d 必须等于节点高度一半 %d", rfPortY, rfH/2)
	}
	if rfW != loopLayoutNodeW || rfH != loopLayoutNodeH {
		t.Fatalf("布局节点尺寸 (%d,%d) 与前端 (%d,%d) 不一致", loopLayoutNodeW, loopLayoutNodeH, rfW, rfH)
	}
	byID := map[string]*LoopNode{}
	for _, n := range nodes {
		byID[n.ID] = n
	}
	for _, e := range edges {
		fp, tp := pos[e.FromNode], pos[e.ToNode]
		outX, outY := fp[0]+rfW, fp[1]+rfPortY
		inX, inY := tp[0], tp[1]+rfPortY
		if outY != fp[1]+rfH/2 || inY != tp[1]+rfH/2 {
			t.Errorf("边 %s→%s 端口 y 未落在节点垂直中点", e.FromNode, e.ToNode)
		}
		if inX <= outX {
			continue // 回边：允许向左走
		}
		if gap := inX - outX; (gap+loopLayoutNodeW)%(loopLayoutNodeW+loopLayoutHGap) != 0 {
			t.Errorf("前进边 %s→%s 列间距=%d，不是 (W+HGap)=%d 的整数倍 ⇒ 未对齐到列",
				e.FromNode, e.ToNode, gap, loopLayoutNodeW+loopLayoutHGap)
		}
	}
}

func TestLoopDefaultPositionsE2ETemplate(t *testing.T) {
	nodes := []*LoopNode{
		{ID: "start", Type: LoopNodeStart, OrderNo: 1},
		{ID: "model", Type: LoopNodeModel, OrderNo: 2},
		{ID: "branch", Type: LoopNodeBranch, OrderNo: 3},
		{ID: "tools", Type: LoopNodeTools, OrderNo: 4},
		{ID: "e2e", Type: LoopNodeE2E, OrderNo: 5},
		{ID: "branch2", Type: LoopNodeBranch, OrderNo: 6},
		{ID: "end", Type: LoopNodeEnd, OrderNo: 7},
	}
	edges := []*LoopEdge{
		{FromNode: "start", ToNode: "model", Seq: 1},
		{FromNode: "model", ToNode: "branch", Seq: 1},
		{FromNode: "branch", ToNode: "e2e", Seq: 2},   // 无工具 → 进 e2e
		{FromNode: "branch", ToNode: "tools", Seq: 1}, // 有工具 → 执行工具
		{FromNode: "tools", ToNode: "model", Seq: 1},  // 回边
		{FromNode: "e2e", ToNode: "branch2", Seq: 1},
		{FromNode: "branch2", ToNode: "end", Seq: 2}, // 收敛 → 结束
		{FromNode: "branch2", ToNode: "e2e", Seq: 1}, // 回边（自环式重试）
	}
	pos := LoopDefaultPositions(nodes, edges)

	// 列号 = 最长路径深度：tools 与 e2e 同为 branch 的后继 ⇒ 同列；
	// branch2 / end 依次右移。旧算法把 tools 塞进「上方一行 + 中点 x」，
	// 列号与拓扑深度无关，是满屏斜线的根因。
	wantCol := map[string]int{"start": 0, "model": 1, "branch": 2, "tools": 3, "e2e": 3, "branch2": 4, "end": 5}
	for id, col := range wantCol {
		if pos[id][0] != layoutColX(col) {
			t.Errorf("节点 %s 应排在第 %d 列 (x=%d)，实际 x=%d", id, col, layoutColX(col), pos[id][0])
		}
	}
	// 两条回边必须向左指（说明它们没被当成前进边参与分层）。
	for _, e := range edges {
		if e.FromNode == "tools" || (e.FromNode == "branch2" && e.ToNode == "e2e") {
			if pos[e.FromNode][0] <= pos[e.ToNode][0] {
				t.Errorf("回边 %s→%s 未呈右→左走向：源 x=%d，目标 x=%d", e.FromNode, e.ToNode, pos[e.FromNode][0], pos[e.ToNode][0])
			}
		}
	}
	assertNoOverlap(t, pos)
}

// TestLoopDefaultPositionsIntentRoutingShape 复刻「意图路由」默认画布的拓扑（截图里
// 布局崩掉的那张）：一个三分支意图节点 + 两条工具/重试回边。旧算法只有一条链能上
// 主链，另两个分支被甩到旁路行、孤立节点落到最左下，连线横跨全画布。
func TestLoopDefaultPositionsIntentRoutingShape(t *testing.T) {
	nodes := []*LoopNode{
		{ID: "start", Type: LoopNodeStart, OrderNo: 1},
		{ID: "intent", Type: LoopNodeIntent, OrderNo: 2},
		{ID: "qa", Type: LoopNodeModel, OrderNo: 3},
		{ID: "task", Type: LoopNodeModel, OrderNo: 4},
		{ID: "code", Type: LoopNodeModel, OrderNo: 5},
		{ID: "repl", Type: LoopNodeRepl, OrderNo: 6},
		{ID: "branch", Type: LoopNodeBranch, OrderNo: 7},
		{ID: "tools", Type: LoopNodeTools, OrderNo: 8},
		{ID: "end", Type: LoopNodeEnd, OrderNo: 9},
	}
	edges := []*LoopEdge{
		{FromNode: "start", ToNode: "intent", Seq: 1},
		{FromNode: "intent", ToNode: "qa", Seq: 1},
		{FromNode: "intent", ToNode: "task", Seq: 2},
		{FromNode: "intent", ToNode: "code", Seq: 3},
		{FromNode: "task", ToNode: "branch", Seq: 1},
		{FromNode: "code", ToNode: "repl", Seq: 1},
		{FromNode: "repl", ToNode: "branch", Seq: 1},
		{FromNode: "branch", ToNode: "tools", Seq: 1},
		{FromNode: "branch", ToNode: "end", Seq: 2},
		{FromNode: "tools", ToNode: "task", Seq: 1}, // 回边
		{FromNode: "end", ToNode: "branch", Seq: 1}, // 回边
	}
	pos := LoopDefaultPositions(nodes, edges)
	if len(pos) != len(nodes) {
		t.Fatalf("坐标数 %d ≠ 节点数 %d", len(pos), len(nodes))
	}
	// 三个意图分支必须同列（旧算法只有其中一个能上主链）。
	for _, id := range []string{"qa", "task", "code"} {
		if pos[id][0] != layoutColX(2) {
			t.Errorf("意图分支 %s 应与其它分支同列 (x=%d)，实际 x=%d", id, layoutColX(2), pos[id][0])
		}
	}
	// 全图列号锁定。这里同时是「破环遍历序」的回归网：若 DFS 改为按 seq 降序下探，
	// 它会从 branch→tools→task 进入 task，把 tools→task 当成树边，task 被推到第 6 列。
	wantCol := map[string]int{"start": 0, "intent": 1, "qa": 2, "task": 2, "code": 2,
		"repl": 3, "branch": 4, "tools": 5, "end": 5}
	for id, col := range wantCol {
		if pos[id][0] != layoutColX(col) {
			t.Errorf("节点 %s 应排在第 %d 列 (x=%d)，实际 x=%d", id, col, layoutColX(col), pos[id][0])
		}
	}
	// 除两条回边外，前进边一律向左→右；回边不得把目标拖到源右侧。
	for _, e := range edges {
		dx := pos[e.ToNode][0] - pos[e.FromNode][0]
		isBack := (e.FromNode == "tools") || (e.FromNode == "end")
		if isBack == (dx > 0) {
			t.Errorf("边 %s→%s 方向异常：dx=%d，是否回边=%v", e.FromNode, e.ToNode, dx, isBack)
		}
	}
	// 任何节点都不得落在别人的盒子里。
	assertNoOverlap(t, pos)

	// 幂等：同一张图连算两次必须逐位相同（map 迭代不得参与定序）。
	again := LoopDefaultPositions(nodes, edges)
	for id, p := range pos {
		if again[id] != p {
			t.Errorf("节点 %s 两次布局结果不同：(%d,%d) vs (%d,%d) ⇒ 布局不确定", id, p[0], p[1], again[id][0], again[id][1])
		}
	}
}

// assertNoOverlap 检查任意两个节点的 96×80 方块盒子不相交。
func assertNoOverlap(t *testing.T, pos map[string][2]int) {
	t.Helper()
	type box struct {
		id string
		p  [2]int
	}
	all := make([]box, 0, len(pos))
	for id, p := range pos {
		all = append(all, box{id, p})
	}
	sort.Slice(all, func(i, j int) bool { return all[i].id < all[j].id })
	for i := 1; i < len(all); i++ {
		for j := 0; j < i; j++ {
			a, b := all[i], all[j]
			dx, dy := a.p[0]-b.p[0], a.p[1]-b.p[1]
			if dx < 0 {
				dx = -dx
			}
			if dy < 0 {
				dy = -dy
			}
			if dx < loopLayoutNodeW && dy < loopLayoutNodeH {
				t.Errorf("节点 %s(%d,%d) 与 %s(%d,%d) 盒子相交（dx=%d dy=%d）",
					a.id, a.p[0], a.p[1], b.id, b.p[0], b.p[1], dx, dy)
			}
		}
	}
}

// TestApplyLoopDefaultPositionsOnlyFillsUnplaced 锁定 R-78：只补未定位节点，不动已有坐标。
func TestApplyLoopDefaultPositionsOnlyFillsUnplaced(t *testing.T) {
	nodes := []*LoopNode{
		{ID: "start", Type: LoopNodeStart, OrderNo: 1, PosX: 111, PosY: 222},
		{ID: "end", Type: LoopNodeEnd, OrderNo: 2},
	}
	edges := []*LoopEdge{{FromNode: "start", ToNode: "end", Seq: 1}}
	ApplyLoopDefaultPositions(nodes, edges)
	if nodes[0].PosX != 111 || nodes[0].PosY != 222 {
		t.Errorf("已定位节点被改写：(%d,%d)", nodes[0].PosX, nodes[0].PosY)
	}
	if nodes[1].PosX == 0 && nodes[1].PosY == 0 {
		t.Errorf("未定位节点没有拿到坐标")
	}
}
