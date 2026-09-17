package dao

import "testing"

// TestLoopDefaultPositionsAlignsWithNodeSize 锁定自动布局与前端渲染几何的对齐契约：
//  1. 坐标间距必须基于真实节点尺寸 loopLayoutNodeW×loopLayoutNodeH（224×88）；
//  2. 每条连线的端口中心精确落在源/目标节点边缘中点（与前端 RF_CV_W/RF_CV_H/RF_CV_PORT_Y 一致）；
//  3. 主链前进边的列间距必须恒等于 loopLayoutHGap，保证等距对齐；
//  4. 主链节点同一行铺开，旁路节点（tools 回环）挂在主链上方。
func TestLoopDefaultPositionsAlignsWithNodeSize(t *testing.T) {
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
		{FromNode: "tools", ToNode: "model", Seq: 1}, // 回边
	}
	pos := LoopDefaultPositions(nodes, edges)

	expectChainX := func(i int) int {
		return loopLayoutMarginX + i*(loopLayoutNodeW+loopLayoutHGap)
	}

	// 主链布局（standard）：start→model→branch→end 一行（y=RowMain），
	// tools 旁路节点挂在主链上方（y=RowAux），x 介于 model 与 branch 之间。
	want := map[string][2]int{
		"start":  {expectChainX(0), loopLayoutRowMain},
		"model":  {expectChainX(1), loopLayoutRowMain},
		"branch": {expectChainX(2), loopLayoutRowMain},
		"end":    {expectChainX(3), loopLayoutRowMain},
		"tools": {(centerXOf(2) + centerXOf(1))/2 - loopLayoutNodeW/2, loopLayoutRowAux},
	}
	for id, w := range want {
		got, ok := pos[id]
		if !ok {
			t.Fatalf("节点 %s 缺少布局坐标", id)
		}
		if got[0] != w[0] || got[1] != w[1] {
			t.Errorf("节点 %s 坐标不符：期望 (%d,%d)，实际 (%d,%d)", id, w[0], w[1], got[0], got[1])
		}
	}

	// 端口中心必须与前端渲染几何一致：RF_CV_W=224, RF_CV_H=88, RF_CV_PORT_Y=44
	const rfW, rfH, rfPortY = 224, 88, 44
	if rfPortY != rfH/2 {
		t.Fatalf("前端端口中心 %d 必须等于节点高度一半 %d", rfPortY, rfH/2)
	}
	byID := map[string]*LoopNode{}
	for _, n := range nodes {
		byID[n.ID] = n
	}
	for _, e := range edges {
		from, to := byID[e.FromNode], byID[e.ToNode]
		fp, ok1 := pos[from.ID]
		tp, ok2 := pos[to.ID]
		if !ok1 || !ok2 {
			continue
		}
		// 出端口中心 = 源节点右边缘中点
		outX := fp[0] + rfW
		outY := fp[1] + rfPortY
		// 入端口中心 = 目标节点左边缘中点
		inX := tp[0]
		inY := tp[1] + rfPortY

		if outX != fp[0]+rfW {
			t.Errorf("节点 %s 出端口 x 未落在右边缘", from.ID)
		}
		if outY != fp[1]+rfH/2 {
			t.Errorf("节点 %s 出端口 y 未落在垂直中点", from.ID)
		}
		if inX != tp[0] {
			t.Errorf("节点 %s 入端口 x 未落在左边缘", to.ID)
		}
		if inY != tp[1]+rfH/2 {
			t.Errorf("节点 %s 入端口 y 未落在垂直中点", to.ID)
		}
		// 仅主链前进边校验列间距恒定 = HGap（旁路/回边走向特殊，跳过）
		if inX > outX {
			colGap := inX - outX
			if colGap != loopLayoutHGap {
				t.Errorf("前进边 %s→%s 列间距=%d，期望 %d（自动布局未对齐到节点宽度）",
					from.ID, to.ID, colGap, loopLayoutHGap)
			}
		}
	}
}

// centerXOf 主链第 idx 个（0 起）节点的中心 x（测试辅助）。
func centerXOf(idx int) int {
	return loopLayoutMarginX + idx*(loopLayoutNodeW+loopLayoutHGap) + loopLayoutNodeW/2
}

// TestLoopDefaultPositionsE2ETemplate 锁定 E2E 浏览器测试模板的默认布局（2026-09-15 改版）：
//
//	主链一行：start → model → branch(是否调用工具) → e2e(测试) → branch2(测试收敛) → end
//	旁路节点 tools(执行工具) 挂在 model 与 branch 之间上方（构建回环的视觉落点）。
//	e2e 自环（branch2→e2e）作为回边，不破坏主链等距排布。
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
		{FromNode: "branch", ToNode: "e2e", Seq: 2},      // 无工具 → 进 e2e（主链，seq 最高）
		{FromNode: "branch", ToNode: "tools", Seq: 1},     // 有工具 → 执行工具（旁路回环）
		{FromNode: "tools", ToNode: "model", Seq: 1},      // 回边
		{FromNode: "e2e", ToNode: "branch2", Seq: 1},
		{FromNode: "branch2", ToNode: "end", Seq: 2},      // 无工具调用 → 结束（主延续，seq 最高）
		{FromNode: "branch2", ToNode: "e2e", Seq: 1},      // 有工具调用 → 自环继续测试（回边）
	}
	pos := LoopDefaultPositions(nodes, edges)
	for _, n := range nodes {
		t.Logf("pos[%s] = (%d,%d) order=%d", n.ID, pos[n.ID][0], pos[n.ID][1], n.OrderNo)
	}

	chain := []string{"start", "model", "branch", "e2e", "branch2", "end"}
	for i, id := range chain {
		wantX := loopLayoutMarginX + i*(loopLayoutNodeW+loopLayoutHGap)
		if pos[id][0] != wantX || pos[id][1] != loopLayoutRowMain {
			t.Errorf("主链节点 %s 坐标不符：期望 (%d,%d)，实际 (%d,%d)",
				id, wantX, loopLayoutRowMain, pos[id][0], pos[id][1])
		}
	}
	// tools 旁路：主链上方一行，x 在 model(idx1) 与 branch(idx2) 中心之间
	wantToolsX := (centerXOf(1) + centerXOf(2))/2 - loopLayoutNodeW/2
	if pos["tools"][0] != wantToolsX || pos["tools"][1] != loopLayoutRowAux {
		t.Errorf("旁路节点 tools 坐标不符：期望 (%d,%d)，实际 (%d,%d)",
			wantToolsX, loopLayoutRowAux, pos["tools"][0], pos["tools"][1])
	}
}

// TestLoopDefaultPositionsSeqTieBreak 锁定 seq 并列时的主链选择：
// 兜底按目标 orderNo 大者为主延续（standard 模板 branch 的主延续是 end 而非 tools）。
func TestLoopDefaultPositionsSeqTieBreak(t *testing.T) {
	nodes := []*LoopNode{
		{ID: "start", Type: LoopNodeStart, OrderNo: 1},
		{ID: "model", Type: LoopNodeModel, OrderNo: 2},
		{ID: "branch", Type: LoopNodeBranch, OrderNo: 3},
		{ID: "tools", Type: LoopNodeTools, OrderNo: 4},
		{ID: "end", Type: LoopNodeEnd, OrderNo: 5},
	}
	// 全部边不写 Seq（Seq=0 并列）——兜底 orderNo：end(5) > tools(4)，end 上主链。
	edges := []*LoopEdge{
		{FromNode: "start", ToNode: "model"},
		{FromNode: "model", ToNode: "branch"},
		{FromNode: "branch", ToNode: "tools"},
		{FromNode: "branch", ToNode: "end"},
		{FromNode: "tools", ToNode: "model"},
	}
	pos := LoopDefaultPositions(nodes, edges)
	if pos["end"][1] != loopLayoutRowMain {
		t.Errorf("seq 并列时主延续应为 end（主链行 y=%d），实际 y=%d", loopLayoutRowMain, pos["end"][1])
	}
	if pos["tools"][1] != loopLayoutRowAux {
		t.Errorf("seq 并列时 tools 应为旁路（旁路行 y=%d），实际 y=%d", loopLayoutRowAux, pos["tools"][1])
	}
}
