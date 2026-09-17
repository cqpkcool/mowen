package dao

import "sort"

// 画布默认布局（对齐反思图 R-78 / P-21）：存量无坐标画布首次打开时自动铺开。
//
// 布局策略（2026-09-15 起主链布局，替代旧的纯拓扑分层）：
//  1. 主链一行铺开：从 start 节点出发，每步沿「目标未访问、seq 最大」的出边游走。
//     分支节点的兜底规则（always 等）seq 最大，天然成为主延续；回边（tools→model、
//     fail→model 等目标已访问）被自动跳过。主链节点等距排在一行（y = rowYMain）。
//  2. 旁路节点挂上方：不在主链的节点（如工具回环节点 tools）排在主链上方一行
//     （y = rowYAux），x 取「主链父节点中心」与「主链子节点中心」的中点——
//     回环连线在视觉上呈对称的「上去、回来」，不与主链连线交叉。
//  3. 与主链无直接连线的节点回退：排在主链下方一行，按 orderNo 等距铺开。
//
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
	// 主链行 / 旁路行的纵坐标：旁路行在上（marginY），主链行在下（隔一个节点高 + 行距）。
	loopLayoutRowAux  = loopLayoutMarginY
	loopLayoutRowMain = loopLayoutMarginY + loopLayoutNodeH + loopLayoutVGap
)

// LoopDefaultPositions 返回每个节点 id → (x, y) 的主链布局。
// 输入 nodes / edges 可为空；返回 map 长度与节点数一致。
func LoopDefaultPositions(nodes []*LoopNode, edges []*LoopEdge) map[string][2]int {
	pos := make(map[string][2]int, len(nodes))
	if len(nodes) == 0 {
		return pos
	}

	// ---- 确定性排序：节点按 orderNo（再按 id），边按 seq（再按 from/to）----
	order := make([]*LoopNode, len(nodes))
	copy(order, nodes)
	sort.Slice(order, func(i, j int) bool {
		if order[i].OrderNo != order[j].OrderNo {
			return order[i].OrderNo < order[j].OrderNo
		}
		return order[i].ID < order[j].ID
	})
	byID := make(map[string]*LoopNode, len(order))
	for _, n := range order {
		byID[n.ID] = n
	}

	edgeList := make([]*LoopEdge, 0, len(edges))
	for _, e := range edges {
		if _, ok := byID[e.FromNode]; !ok {
			continue // 悬空连线（源/目标不存在）忽略
		}
		if _, ok := byID[e.ToNode]; !ok {
			continue
		}
		edgeList = append(edgeList, e)
	}
	sort.Slice(edgeList, func(i, j int) bool {
		if edgeList[i].Seq != edgeList[j].Seq {
			return edgeList[i].Seq < edgeList[j].Seq
		}
		if edgeList[i].FromNode != edgeList[j].FromNode {
			return edgeList[i].FromNode < edgeList[j].FromNode
		}
		return edgeList[i].ToNode < edgeList[j].ToNode
	})

	out := make(map[string][]*LoopEdge, len(order))
	indeg := make(map[string]int, len(order))
	for _, n := range order {
		indeg[n.ID] = 0
	}
	for _, e := range edgeList {
		out[e.FromNode] = append(out[e.FromNode], e)
		indeg[e.ToNode]++
	}

	// ---- 起点：type==start 优先，其次入度 0（orderNo 最小），兜底 orderNo 最小 ----
	startID := ""
	for _, n := range order {
		if n.Type == LoopNodeStart {
			startID = n.ID
			break
		}
	}
	if startID == "" {
		for _, n := range order {
			if indeg[n.ID] == 0 {
				startID = n.ID
				break
			}
		}
	}
	if startID == "" && len(order) > 0 {
		startID = order[0].ID
	}

	// ---- 主链游走：每步取「目标未访问」中优先级最高的出边 ----
	// 优先级：edge.Seq 大者优先（分支规则序即执行优先序，兜底规则排最后、
	// 天然是主延续）；seq 并列（手绘边 / 无 seq）时退而按目标 orderNo 大者——
	// 模板节点编号沿主流程递增，旁路节点（tools）编号总是小于主延续节点（end/e2e）。
	// 回边（目标已访问）自动跳过。
	//
	// 工具节点特殊处理：当选中的下一节点是 tools 时，视为「执行旁路」，继续
	// 沿其出边找到第一个未访问的非 tools 节点作为主链延续；该 tools 节点本身
	// 落入旁路行。这使得 E2E 模板中 branch→tools2→e2e 仍能把 e2e 排在主链，
	// 而 tools2 像 tools1 一样挂在主链上方。
	visited := make(map[string]bool, len(order))
	var chain []string
	for cur := startID; cur != "" && !visited[cur]; {
		visited[cur] = true
		chain = append(chain, cur)
		var next *LoopEdge
		for _, e := range out[cur] {
			if visited[e.ToNode] {
				continue
			}
			if next == nil || betterChainEdge(e, next, byID) {
				next = e
			}
		}
		if next == nil {
			break
		}
		cur = next.ToNode
		// 穿过连续的工具节点：它们属于旁路，把后续非工具节点接上主链。
		for cur != "" && !visited[cur] && byID[cur].Type == LoopNodeTools {
			visited[cur] = true
			var nt *LoopEdge
			for _, e := range out[cur] {
				if visited[e.ToNode] {
					continue
				}
				if byID[e.ToNode].Type == LoopNodeTools {
					continue
				}
				if nt == nil || betterChainEdge(e, nt, byID) {
					nt = e
				}
			}
			if nt == nil {
				cur = ""
				break
			}
			cur = nt.ToNode
		}
	}

	chainIdx := make(map[string]int, len(chain))
	for i, id := range chain {
		chainIdx[id] = i
		pos[id] = [2]int{
			loopLayoutMarginX + i*(loopLayoutNodeW+loopLayoutHGap),
			loopLayoutRowMain,
		}
	}

	// ---- 旁路节点：挂主链上方一行，x 取主链父/子中心的中点 ----
	centerX := func(idx int) int {
		return loopLayoutMarginX + idx*(loopLayoutNodeW+loopLayoutHGap) + loopLayoutNodeW/2
	}
	var auxUsedX []int // 已占用的旁路节点中心 x（防重叠）
	placeAux := func(n *LoopNode, x int) {
		for {
			clash := false
			for _, px := range auxUsedX {
				if absInt(px-x) < loopLayoutNodeW+40 {
					clash = true
					break
				}
			}
			if !clash {
				break
			}
			x += loopLayoutNodeW + 40
		}
		auxUsedX = append(auxUsedX, x)
		pos[n.ID] = [2]int{x, loopLayoutRowAux}
	}
	var below []*LoopNode // 与主链无直接连线的节点（回退主链下方）
	for _, n := range order {
		if _, on := chainIdx[n.ID]; on {
			continue
		}
		pIdx, cIdx := -1, -1
		for _, e := range edgeList {
			if e.ToNode == n.ID {
				if i, ok := chainIdx[e.FromNode]; ok && (pIdx < 0 || i < pIdx) {
					pIdx = i
				}
			}
			if e.FromNode == n.ID {
				if i, ok := chainIdx[e.ToNode]; ok && (cIdx < 0 || i < cIdx) {
					cIdx = i
				}
			}
		}
		switch {
		case pIdx >= 0 && cIdx >= 0:
			placeAux(n, (centerX(pIdx)+centerX(cIdx))/2-loopLayoutNodeW/2)
		case pIdx >= 0:
			placeAux(n, centerX(pIdx)-loopLayoutNodeW/2)
		case cIdx >= 0:
			placeAux(n, centerX(cIdx)-loopLayoutNodeW/2)
		default:
			below = append(below, n)
		}
	}
	// 回退行：主链下方一行，按 orderNo 等距铺开（确定性）
	for i, n := range below {
		pos[n.ID] = [2]int{
			loopLayoutMarginX + i*(loopLayoutNodeW+loopLayoutHGap),
			loopLayoutRowMain + loopLayoutNodeH + loopLayoutVGap,
		}
	}
	return pos
}

// betterChainEdge 主链游走的出边优先级比较：seq 大者优先；seq 并列时目标
// orderNo 大者优先；再并列按目标 id（确定性）。
func betterChainEdge(a, b *LoopEdge, byID map[string]*LoopNode) bool {
	if a.Seq != b.Seq {
		return a.Seq > b.Seq
	}
	na, nb := byID[a.ToNode], byID[b.ToNode]
	if na.OrderNo != nb.OrderNo {
		return na.OrderNo > nb.OrderNo
	}
	return na.ID > nb.ID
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

func absInt(v int) int {
	if v < 0 {
		return -v
	}
	return v
}
