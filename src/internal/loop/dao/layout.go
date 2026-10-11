package dao

import "sort"

// 画布自动布局（2026-09-21 起为 Sugiyama 式分层，替代旧的「一条主链 + 两行」）。
//
// 旧算法的问题（截图实测）：主链游走每步只挑一条出边（`seq`/`orderNo` 大者），
// 分支节点的其余分支全被甩到「上方一行」或「下方兜底一行」，其 x 由「主链父/子中心
// 中点 + 撞了就右推」决定 —— 于是列不对齐、满屏斜线，且与主链无连线的节点按 orderNo
// 落在最左下，它的连线要横跨整个画布。节点数 ≥8 即崩。
//
// 新算法（借鉴 n8n 的 dagre 用法：LR 分层 + 固定层间距 + 分量堆叠，
// 见其 useCanvasLayout.ts 的 rankdir:'LR' / nodesep 96 / ranksep 128 /
// disableOptimalOrderHeuristic）分四步：
//
//  1. 破环：多根 DFS，指向「栈上节点」的边判为回边并从分层图中剔除（DFS 定理保证
//     余下图无环）。前向/横边保留。回边只是不参与分层，节点与连线结构一律不改。
//  2. 分层：在无环子图上做最长路径 rank（Kahn 拓扑序上松弛），列号 = rank，
//     x = marginX + rank ×（节点宽 + HGap）。因此每条前进边的列间距恒为
//     HGap 的整数倍，等距对齐契约（layout_test.go）继续成立。
//  3. 层内排序：按相邻层邻居的重心（barycenter）交替下扫/上扫三轮，减少交叉；
//     **所有 tie-break 一律落到 (orderNo, id)** —— 借 n8n 关掉 optimal-order
//     heuristic 的理由：重复点「自动布局」不能把节点纵向洗牌，否则执行顺序不可读。
//  4. 分量堆叠：弱连通分量各自分层铺开，再按包围盒纵向堆叠（旧算法完全没有分量
//     概念，孤立节点只能靠 orderNo 硬塞一行）。
//
// 布局只算坐标、不改任何节点配置或连线结构（R-78 不变量）；纯函数，同一张图两次
// 调用结果逐位相同（无 map 迭代参与定序）。
//
// 注意：loopLayoutNodeW / loopLayoutNodeH 必须与前端画布渲染尺寸保持一致
// （agentloop.js 的 RF_CV_W / RF_CV_H，当前为 96×80＝图标方块本身）。端口中心位于方块
// 垂直中点（RF_CV_PORT_Y = 80/2 = 40），连线据此从方块左右边缘起算。节点名与摘要画在方块
// **下方**（不在卡片高度内），所以纵向行距 VGap 要比方块高度宽出一截文字的空间，否则
// 上一行的摘要会盖到下一行的方块上。若前端改了节点尺寸，这里必须同步，否则自动布局的
// 层间距会与真实节点尺寸错开、出现漂移。
const (
	loopLayoutNodeW   = 96
	loopLayoutNodeH   = 80
	loopLayoutHGap    = 80
	// 行距 = 方块高 80 + 方块下方那两三行文字（名称 + 摘要两行 + 配置读数）的空间。
	loopLayoutVGap    = 88
	loopLayoutMarginX = 80
	loopLayoutMarginY = 60
	// 同分量内相邻两行的行距（节点高 + 行间距）。
	loopLayoutRowPitch = loopLayoutNodeH + loopLayoutVGap
	// 不同分量之间额外留的空行高度。
	loopLayoutCompGap = loopLayoutVGap * 2
	// 层内重心扫描轮数（下、上、下）。
	loopLayoutSweeps = 3
)

// LoopDefaultPositions 返回每个节点 id → (x, y) 的分层布局。
// 输入 nodes / edges 可为空；返回 map 长度与节点数一致。
func LoopDefaultPositions(nodes []*LoopNode, edges []*LoopEdge) map[string][2]int {
	pos := make(map[string][2]int, len(nodes))
	if len(nodes) == 0 {
		return pos
	}

	// ---- 确定性基序：节点按 (orderNo, id)，边按目标 (orderNo, id) 升序（详见 loopLessEdge） ----
	order := make([]*LoopNode, len(nodes))
	copy(order, nodes)
	sort.Slice(order, func(i, j int) bool {
		if order[i].OrderNo != order[j].OrderNo {
			return order[i].OrderNo < order[j].OrderNo
		}
		return order[i].ID < order[j].ID
	})
	byID := make(map[string]*LoopNode, len(order))
	ids := make([]string, 0, len(order))
	for _, n := range order {
		byID[n.ID] = n
		ids = append(ids, n.ID)
	}

	edgeList := make([]*LoopEdge, 0, len(edges))
	for _, e := range edges {
		if _, ok := byID[e.FromNode]; !ok {
			continue // 悬空连线（源/目标不存在）忽略
		}
		if _, ok := byID[e.ToNode]; !ok {
			continue
		}
		if e.FromNode == e.ToNode {
			continue // 自环不参与分层（渲染期由前端处理）
		}
		edgeList = append(edgeList, e)
	}
	sort.Slice(edgeList, func(i, j int) bool {
		return loopLessEdge(edgeList[i], edgeList[j], byID)
	})

	out := make(map[string][]*LoopEdge, len(ids))
	for _, e := range edgeList {
		out[e.FromNode] = append(out[e.FromNode], e)
	}

	// ---- 分量堆叠：逐个弱连通分量布局后纵向排开 ----
	comps := loopComponents(ids, edgeList, byID)
	cursorY := loopLayoutMarginY
	for _, comp := range comps {
		rank, dagOut, dagIn := loopRank(comp, out, byID)
		layers := loopOrderLayers(comp, rank, dagOut, dagIn, byID)
		height := loopPlace(layers, rank, cursorY, pos)
		cursorY += height + loopLayoutCompGap
	}
	return pos
}

// loopComponents 按无向邻接求弱连通分量；分量内节点按基序（order 已排好）排列，
// 分量之间按「最小 orderNo」排序 —— 保证输出与 map 迭代顺序无关。
func loopComponents(ids []string, edges []*LoopEdge, byID map[string]*LoopNode) [][]string {
	adj := make(map[string]map[string]bool, len(ids))
	for _, e := range edges {
		if adj[e.FromNode] == nil {
			adj[e.FromNode] = map[string]bool{}
		}
		if adj[e.ToNode] == nil {
			adj[e.ToNode] = map[string]bool{}
		}
		adj[e.FromNode][e.ToNode] = true
		adj[e.ToNode][e.FromNode] = true
	}
	seen := make(map[string]bool, len(ids))
	var comps [][]string
	for _, id := range ids { // ids 已是 (orderNo, id) 序 ⇒ 分量起点与分量之间均确定
		if seen[id] {
			continue
		}
		stack := []string{id}
		seen[id] = true
		var comp []string
		for len(stack) > 0 {
			cur := stack[0]
			stack = stack[1:]
			comp = append(comp, cur)
			var nbrs []string
			for _, e := range edges {
				var n string
				switch {
				case e.FromNode == cur:
					n = e.ToNode
				case e.ToNode == cur:
					n = e.FromNode
				default:
					continue
				}
				if !seen[n] {
					seen[n] = true
					nbrs = append(nbrs, n)
				}
			}
			// 逆序 push（配合队首弹出等价于栈）使 orderNo 小者先被展开
			for i := len(nbrs) - 1; i >= 0; i-- {
				stack = append(stack, nbrs[i])
			}
		}
		sort.Slice(comp, func(i, j int) bool { return loopLessNode(comp[i], comp[j], byID) })
		comps = append(comps, comp)
	}
	return comps
}

// loopRank 破环 + 最长路径分层。返回 rank（列号）与破环后的 DAG 邻接。
func loopRank(comp []string, out map[string][]*LoopEdge, byID map[string]*LoopNode) (map[string]int, map[string][]string, map[string][]string) {
	const (
		white = 0 // 未访问
		gray  = 1 // 在 DFS 栈上
		black = 2 // 已完成
	)
	state := make(map[string]int, len(comp))
	dagOut := make(map[string][]string, len(comp))
	dagIn := make(map[string][]string, len(comp))
	indeg := make(map[string]int, len(comp))
	for _, id := range comp {
		indeg[id] = 0
	}

	var visit func(string)
	visit = func(u string) {
		state[u] = gray
		for _, e := range out[u] { // out 已按 (seq 降, orderNo 降, id 降) 排序 ⇒ 主流程优先成树边
			v := e.ToNode
			if state[v] == gray {
				continue // 回边：成环，剔除出分层图
			}
			dagOut[u] = append(dagOut[u], v)
			dagIn[v] = append(dagIn[v], u)
			indeg[v]++
			if state[v] == white {
				visit(v)
			}
		}
		state[u] = black
	}
	for _, id := range comp {
		if state[id] == white {
			visit(id)
		}
	}

	// ---- Kahn 拓扑序（每轮取入度 0 中 (orderNo, id) 最小者）+ 最长路径松弛 ----
	rank := make(map[string]int, len(comp))
	done := make(map[string]bool, len(comp))
	for len(done) < len(comp) {
		pick := ""
		for _, id := range comp {
			if indeg[id] != 0 || done[id] {
				continue
			}
			if pick == "" || loopLessNode(id, pick, byID) {
				pick = id
			}
		}
		if pick == "" {
			// 理论上不可达（已破环）；兜底取任一未处理节点，保证不死循环。
			for _, id := range comp {
				if !done[id] {
					pick = id
					break
				}
			}
		}
		done[pick] = true
		for _, v := range dagOut[pick] {
			if rank[v] < rank[pick]+1 {
				rank[v] = rank[pick] + 1
			}
			if !done[v] && indeg[v] > 0 {
				indeg[v]--
			}
		}
	}
	return rank, dagOut, dagIn
}

// loopOrderLayers 建层 + 重心法层内排序。初始层内序按 (orderNo, id)，
// 之后交替下扫/上扫；任何并列都回落到当前序（稳定），从而幂等。
func loopOrderLayers(comp []string, rank map[string]int, dagOut, dagIn map[string][]string, byID map[string]*LoopNode) [][]string {
	maxRank := 0
	for _, id := range comp {
		if rank[id] > maxRank {
			maxRank = rank[id]
		}
	}
	layers := make([][]string, maxRank+1)
	for _, id := range comp { // comp 已按 (orderNo, id) 序
		layers[rank[id]] = append(layers[rank[id]], id)
	}
	pos := func(ls [][]string) map[string]int {
		m := make(map[string]int)
		for _, l := range ls {
			for i, id := range l {
				m[id] = i
			}
		}
		return m
	}
	for sweep := 0; sweep < loopLayoutSweeps; sweep++ {
		down := sweep%2 == 0
		idx := pos(layers)
		// 重心按邻居序号均值；无邻居则保持原位（用当前序号当重心）
		bary := func(id string, nbrs []string) float64 {
			if len(nbrs) == 0 {
				return float64(idx[id])
			}
			sum := 0.0
			for _, n := range nbrs {
				sum += float64(idx[n])
			}
			return sum / float64(len(nbrs))
		}
		rng := func(r int) bool { return down && r > 0 || !down && r < len(layers)-1 }
		seq := make([]int, len(layers))
		for i := range seq {
			seq[i] = i
		}
		if !down {
			for i, j := 0, len(seq)-1; i < j; i, j = i+1, j-1 {
				seq[i], seq[j] = seq[j], seq[i]
			}
		}
		for _, r := range seq {
			if !rng(r) {
				continue
			}
			var nbrs map[string][]string
			if down {
				nbrs = dagIn
			} else {
				nbrs = dagOut
			}
			l := layers[r]
			key := make(map[string]float64, len(l))
			for _, id := range l {
				key[id] = bary(id, nbrs[id])
			}
			sort.SliceStable(l, func(i, j int) bool {
				if key[l[i]] != key[l[j]] {
					return key[l[i]] < key[l[j]]
				}
				// 并列时保持当前序（而非按 orderNo 重排）：上扫得到的「主延续贴轴」
				// 结果不会被随后的下扫抹掉，同时保证幂等。
				return idx[l[i]] < idx[l[j]]
			})
			for i, id := range l {
				idx[id] = i
			}
		}
	}
	return layers
}

// loopPlace 按层写坐标：x 由列号决定，y 在层内等距并把每层居中到分量主轴。
// 返回该分量的包围盒高度（不含外层 margin）。
func loopPlace(layers [][]string, rank map[string]int, topY int, pos map[string][2]int) int {
	maxH := 0
	for _, l := range layers {
		if h := loopLayerHeight(len(l)); h > maxH {
			maxH = h
		}
	}
	center := topY + maxH/2
	for r, l := range layers {
		y0 := center - loopLayerHeight(len(l))/2
		for i, id := range l {
			pos[id] = [2]int{
				loopLayoutMarginX + r*(loopLayoutNodeW+loopLayoutHGap),
				y0 + i*loopLayoutRowPitch,
			}
		}
	}
	return maxH
}

// loopLayerHeight n 个节点排成一层的总高（层内两行之间隔 VGap）。
func loopLayerHeight(n int) int {
	if n <= 0 {
		return 0
	}
	return n*loopLayoutNodeH + (n-1)*loopLayoutVGap
}

// loopLessNode 节点定序基准：orderNo 小者在前，再按 id（全算法共用，保证确定性）。
func loopLessNode(a, b string, byID map[string]*LoopNode) bool {
	na, nb := byID[a], byID[b]
	if na == nil || nb == nil {
		return a < b
	}
	if na.OrderNo != nb.OrderNo {
		return na.OrderNo < nb.OrderNo
	}
	return a < b
}

// loopLessEdge 出边定序：按「目标节点的 (orderNo, id)」升序，目标并列时 seq 大者优先
// （分支规则序即执行优先序），再按源节点。这个序同时是破环 DFS 的邻接遍历序 ——
// 沿 flow（orderNo 递增）优先下探，反向边（tools→model、end→branch 这类回环）才会
// 撞上「栈上节点」而被正确剔除；若按 seq 降序遍历，DFS 可能从回环的中途进入某个
// 分支节点，把回边错认成树边，导致该节点的列号被拉长（实测 task 被推到第 6 列）。
func loopLessEdge(a, b *LoopEdge, byID map[string]*LoopNode) bool {
	if loopLessNode(a.ToNode, b.ToNode, byID) {
		return true
	}
	if loopLessNode(b.ToNode, a.ToNode, byID) {
		return false
	}
	if a.Seq != b.Seq {
		return a.Seq > b.Seq
	}
	return loopLessNode(a.FromNode, b.FromNode, byID)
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
