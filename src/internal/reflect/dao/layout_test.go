package dao

import "testing"

func TestDefaultPositionsLinear(t *testing.T) {
	nodes := []*Node{
		{ID: "s", Type: NodeTypeStart, OrderNo: 1},
		{ID: "m", Type: NodeTypeMiddle, OrderNo: 2},
		{ID: "e", Type: NodeTypeEnd, OrderNo: 3},
	}
	edges := []*Edge{
		{ID: "e1", FromNode: "s", ToNode: "m"},
		{ID: "e2", FromNode: "m", ToNode: "e"},
	}
	pos := DefaultPositions(nodes, edges)
	if pos["s"][0] != layoutMarginX {
		t.Fatalf("start x 应为 %d，实际 %d", layoutMarginX, pos["s"][0])
	}
	if pos["m"][0] <= pos["s"][0] {
		t.Fatalf("middle 应在 start 右侧")
	}
	if pos["e"][0] <= pos["m"][0] {
		t.Fatalf("end 应在 middle 右侧")
	}
	if pos["s"][1] != pos["m"][1] || pos["m"][1] != pos["e"][1] {
		t.Fatalf("线性链应在同一层（y 相同）")
	}
}

func TestDefaultPositionsForest(t *testing.T) {
	nodes := []*Node{
		{ID: "s", Type: NodeTypeStart, OrderNo: 1},
		{ID: "a", Type: NodeTypeMiddle, OrderNo: 2},
		{ID: "b", Type: NodeTypeMiddle, OrderNo: 3},
		{ID: "ea", Type: NodeTypeEnd, OrderNo: 4},
		{ID: "eb", Type: NodeTypeEnd, OrderNo: 5},
	}
	edges := []*Edge{
		{ID: "e1", FromNode: "s", ToNode: "a"},
		{ID: "e2", FromNode: "s", ToNode: "b"},
		{ID: "e3", FromNode: "a", ToNode: "ea"},
		{ID: "e4", FromNode: "b", ToNode: "eb"},
	}
	pos := DefaultPositions(nodes, edges)
	// a、b 同属第 1 层（s 的子节点）→ x 相同、y 不同
	if pos["a"][0] != pos["b"][0] {
		t.Fatalf("a、b 同层 x 应相同")
	}
	if pos["a"][1] == pos["b"][1] {
		t.Fatalf("a、b 同层 y 应不同")
	}
	// ea、eb 第 2 层 → x 相同，且整体在 a 右侧
	if pos["ea"][0] != pos["eb"][0] {
		t.Fatalf("ea、eb 同层 x 应相同")
	}
	if pos["ea"][0] <= pos["a"][0] {
		t.Fatalf("第 2 层应在第 1 层右侧")
	}
}

func TestApplyDefaultPositionsOnlyFillsZero(t *testing.T) {
	nodes := []*Node{
		{ID: "s", Type: NodeTypeStart, OrderNo: 1, PosX: 0, PosY: 0},
		{ID: "m", Type: NodeTypeMiddle, OrderNo: 2, PosX: 500, PosY: 300}, // 已定位
	}
	edges := []*Edge{{ID: "e1", FromNode: "s", ToNode: "m"}}
	ApplyDefaultPositions(nodes, edges)
	if nodes[0].PosX == 0 && nodes[0].PosY == 0 {
		t.Fatalf("未定位节点应被填上布局坐标")
	}
	if nodes[1].PosX != 500 || nodes[1].PosY != 300 {
		t.Fatalf("已定位节点坐标不应被覆盖")
	}
}
