package dao

// 画布默认布局（R-78 / P-21）：存量无坐标图首次打开画布时，按拓扑分层自动铺开。
// 开始节点（入度为 0）在顶层，沿连线向下铺开；同一层的节点水平均布。
// 布局只算坐标、不改任何节点配置或连线结构（R-78 不变量）。
//
// 坐标常量对齐附录 A 的 P-21 / P-24（建议起点值，可后续调参）：
//   - 节点默认尺寸 220×90（P-24）
//   - 间距在尺寸基础上留白：水平间距 80、垂直间距 60
//   - 画布边距 80

const (
	layoutNodeW   = 220
	layoutNodeH   = 90
	layoutHGap    = 80
	layoutVGap    = 60
	layoutMarginX = 80
	layoutMarginY = 60
)

// DefaultPositions 返回每个节点 id → (x, y) 的拓扑分层布局。
// 输入 nodes / edges 可为空；返回 map 长度与节点数一致。
func DefaultPositions(nodes []*Node, edges []*Edge) map[string][2]int {
	pos := make(map[string][2]int, len(nodes))
	if len(nodes) == 0 {
		return pos
	}

	// 入度 + 父节点（森林：每个非根节点至多一个父节点，取首条入边）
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

	// 分层：layer(n) = max(layer(parent)) + 1，根节点 layer=0。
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
			// 理论不会发生（图无环，R-3/R-4），防御性兜底避免无限递归。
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

	// 按层分组，层内按 orderNo 升序、再按 id 升序，保证确定性。
	byLayer := map[int][]*Node{}
	maxLayer := 0
	for _, n := range nodes {
		l := layer[n.ID]
		byLayer[l] = append(byLayer[l], n)
		if l > maxLayer {
			maxLayer = l
		}
	}
	for l := 0; l <= maxLayer; l++ {
		sortNodes(byLayer[l])
	}

	for l := 0; l <= maxLayer; l++ {
		row := byLayer[l]
		x := layoutMarginX + l*(layoutNodeW+layoutHGap)
		for i, n := range row {
			y := layoutMarginY + i*(layoutNodeH+layoutVGap)
			pos[n.ID] = [2]int{x, y}
		}
	}
	return pos
}

// ApplyDefaultPositions 就地填充坐标：仅对「未定位」(PosX==0 && PosY==0) 的节点
// 套用 DefaultPositions 的结果；已定位节点保持不变。不持久化，仅用于 GET 响应（R-78）。
func ApplyDefaultPositions(nodes []*Node, edges []*Edge) {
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
	layout := DefaultPositions(nodes, edges)
	for _, n := range nodes {
		if n.PosX == 0 && n.PosY == 0 {
			if p, ok := layout[n.ID]; ok {
				n.PosX, n.PosY = p[0], p[1]
			}
		}
	}
}

// sortNodes 层内排序：orderNo 升序，相等则 id 升序。
func sortNodes(ns []*Node) {
	// 简单插入排序，避免引入 sort 包依赖风格不一致；节点数通常很小。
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
