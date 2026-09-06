package dao

// 画布默认布局（对齐反思图 R-78 / P-21）：存量无坐标画布首次打开时，按拓扑分层自动铺开。
// 开始节点（入度为 0）在顶层，沿连线向下铺开；同一层的节点水平均布。
// 布局只算坐标、不改任何节点配置或连线结构（R-78 不变量）。
//
// 坐标常量对齐附录 A 的 P-21 / P-24。
//
// 注意：loopLayoutNodeW / loopLayoutNodeH 必须与前端画布渲染尺寸保持一致
// （agentloop.js 的 RF_CV_W / RF_CV_H，当前为 224×88）。端口中心位于节点
// 垂直中点（RF_CV_PORT_Y = 88/2 = 44），连线据此从节点边缘起算。若前端改了
// 节点尺寸，这里必须同步，否则自动布局的层间距会与真实节点尺寸错开、出现漂移。
const (
	loopLayoutNodeW   = 224
	loopLayoutNodeH   = 88
	loopLayoutHGap    = 80
	loopLayoutVGap    = 60
	loopLayoutMarginX = 80
	loopLayoutMarginY = 60
)

// LoopDefaultPositions 返回每个节点 id → (x, y) 的拓扑分层布局。
// 输入 nodes / edges 可为空；返回 map 长度与节点数一致。
func LoopDefaultPositions(nodes []*LoopNode, edges []*LoopEdge) map[string][2]int {
	pos := make(map[string][2]int, len(nodes))
	if len(nodes) == 0 {
		return pos
	}

	indegree := make(map[string]int, len(nodes))
	parent := make(map[string]string, len(nodes))
	for _, n := range nodes {
		indegree[n.ID] = 0
	}
	for _, e := range edges {
		if _, ok := indegree[e.ToNode]; !ok {
			continue // 悬空连线（指向不存在的节点）忽略
		}
		if _, ok := parent[e.ToNode]; !ok {
			parent[e.ToNode] = e.FromNode
		}
		indegree[e.ToNode]++
	}

	layer := make(map[string]int, len(nodes))
	var layerOf func(id string, seen map[string]bool) int
	layerOf = func(id string, seen map[string]bool) int {
		if l, ok := layer[id]; ok {
			return l
		}
		p, ok := parent[id]
		if !ok {
			layer[id] = 0
			return 0
		}
		if seen[id] {
			layer[id] = 0
			return 0
		}
		seen[id] = true
		l := layerOf(p, seen) + 1
		layer[id] = l
		return l
	}
	for _, n := range nodes {
		layerOf(n.ID, map[string]bool{})
	}

	byLayer := map[int][]*LoopNode{}
	maxLayer := 0
	for _, n := range nodes {
		l := layer[n.ID]
		byLayer[l] = append(byLayer[l], n)
		if l > maxLayer {
			maxLayer = l
		}
	}
	for l := 0; l <= maxLayer; l++ {
		loopSortNodes(byLayer[l])
	}

	for l := 0; l <= maxLayer; l++ {
		row := byLayer[l]
		x := loopLayoutMarginX + l*(loopLayoutNodeW+loopLayoutHGap)
		for i, n := range row {
			y := loopLayoutMarginY + i*(loopLayoutNodeH+loopLayoutVGap)
			pos[n.ID] = [2]int{x, y}
		}
	}
	return pos
}

// ApplyLoopDefaultPositions 就地填充坐标：仅对「未定位」(PosX==0 && PosY==0) 的节点
// 套用 LoopDefaultPositions 的结果；已定位节点保持不变。不持久化，仅用于 GET 响应（R-78）。
func ApplyLoopDefaultPositions(nodes []*LoopNode, edges []*LoopEdge) {
	if len(nodes) == 0 {
		return
	}
	needsLayout := false
	for _, n := range nodes {
		if n.PosX == 0 && n.PosY == 0 {
			needsLayout = true
			break
		}
	}
	if !needsLayout {
		return
	}
	layout := LoopDefaultPositions(nodes, edges)
	for _, n := range nodes {
		if n.PosX == 0 && n.PosY == 0 {
			if p, ok := layout[n.ID]; ok {
				n.PosX, n.PosY = p[0], p[1]
			}
		}
	}
}

// loopSortNodes 层内排序：orderNo 升序，相等则 id 升序（确定性）。
func loopSortNodes(ns []*LoopNode) {
	for i := 1; i < len(ns); i++ {
		for j := i; j > 0; j-- {
			a, b := ns[j-1], ns[j]
			if a.OrderNo < b.OrderNo || (a.OrderNo == b.OrderNo && a.ID < b.ID) {
				break
			}
			ns[j-1], ns[j] = ns[j], ns[j-1]
		}
	}
}
