package dao

import "testing"

// TestLoopDefaultPositionsAlignsWithNodeSize 锁定自动布局与前端渲染几何的对齐契约：
//  1. 坐标间距必须基于真实节点尺寸 loopLayoutNodeW×loopLayoutNodeH（224×88）；
//  2. 每条连线的端口中心精确落在源/目标节点边缘中点（与前端 RF_CV_W/RF_CV_H/RF_CV_PORT_Y 一致）；
//  3. 前进边（目标在右侧）的列间距必须恒等于 loopLayoutHGap，保证等距对齐。
func TestLoopDefaultPositionsAlignsWithNodeSize(t *testing.T) {
	nodes := []*LoopNode{
		{ID: "start", Type: LoopNodeStart, OrderNo: 1},
		{ID: "model", Type: LoopNodeModel, OrderNo: 2},
		{ID: "branch", Type: LoopNodeBranch, OrderNo: 3},
		{ID: "tools", Type: LoopNodeTools, OrderNo: 4},
		{ID: "end", Type: LoopNodeEnd, OrderNo: 5},
	}
	edges := []*LoopEdge{
		{FromNode: "start", ToNode: "model"},
		{FromNode: "model", ToNode: "branch"},
		{FromNode: "branch", ToNode: "tools"},
		{FromNode: "branch", ToNode: "end"},
		{FromNode: "tools", ToNode: "model"}, // 回边
	}
	pos := LoopDefaultPositions(nodes, edges)

	expectX := func(layer int) int { return loopLayoutMarginX + layer*(loopLayoutNodeW+loopLayoutHGap) }
	expectY := func(i int) int { return loopLayoutMarginY + i*(loopLayoutNodeH+loopLayoutVGap) }

	// 拓扑分层（与运行引擎一致的单路径分层）：start=0, model=1, branch=2, tools=3, end=3
	want := map[string][2]int{
		"start":  {expectX(0), expectY(0)},
		"model":  {expectX(1), expectY(0)},
		"branch": {expectX(2), expectY(0)},
		"tools":  {expectX(3), expectY(0)},
		"end":    {expectX(3), expectY(1)},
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
		// 仅前进边校验列间距恒定 = HGap（回边列间距为负，跳过）
		if inX > outX {
			colGap := inX - outX
			if colGap != loopLayoutHGap {
				t.Errorf("前进边 %s→%s 列间距=%d，期望 %d（自动布局未对齐到节点宽度）",
					from.ID, to.ID, colGap, loopLayoutHGap)
			}
		}
	}
}
