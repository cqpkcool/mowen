package workflow

// 「把某次成功执行的 workloop 画布整份交给引擎回放」的图准备层。
//
// ⚠ 2026-11-07 真机事故：这里曾把固化图线性化成「每个节点只跑一次」的无环链，
// 连 model → branch → tools → model 的回环一并删掉。结果「立即运行」只调了 1 次模型：
// 第一轮还在 list_dir / 查浏览器，工具结果回来就被 tools→end 收走；而原成功执行是
// 3 次模型调用、两轮工具才真正 start 打开搜索页并给出答复。用户看到的就是
// 「生成的流程立即执行没有原来的效果」。server.log 里两轮 run 的 [node:enter] /
// [route] / calls= 三行可以直接对账。
//
// 用户要的「按指定节点功能过程执行」＝用生成时固化的节点属性与连线、不读员工当前
// 画布、不 seeds、不把任务压成一句话重新摸索；**不是**把固化画布里的工具迭代砍掉。
// 收敛由 branch 的 toolcalls:none 规则 + 引擎的 callLimit / nodeCap 负责，原执行
// 3 轮自然到 end 就是这条规则的实测，不存在无限循环。
//
// 因此默认回放走 ReplayGraphForRun：保留全部原始连线（含回环），只给每个非 end 节点
// 补一条 seq 最大的「到 end」兜底出边，保证模型不产工具调用时仍有出口。
// LinearizeReplayGraph 保留为「显式单遍模式」的图变换工具，**默认回放不得调用**。
import (
	"fmt"
	"sort"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// ReplayGraphForRun 把生成时刻固化的 workloop 画布整理成本轮真正要跑的图。
//
// 深拷贝，保留**全部**原始节点与连线（尤其是 tools→model / branch→model 这些回边），
// 再给每个非 end 节点补一条 seq 最大的到 end 的兜底出边。seq 最大 ⇒ sortEdges 后
// 主链与回环永远优先，这一条只在「本轮没有任何其它合法出边」时生效：模型不产工具
// 调用、分支规则没命中、或某节点只被回边挂着时，流程仍能走到 end 产出结果，
// 而不是「无合法出边」提前收场。
//
// 为什么不改 branch 的规则：BranchCondJSON 里的 rules 按**原始 node id** 写 to，
// 线性化重写边时这些规则就对不上了（正是上一版悄悄走错分支的隐患）。这里一个节点
// id 都不动，规则原样生效，回放与上次成功执行走的是同一套选边逻辑。
func ReplayGraphForRun(snap *loopdao.GraphSnapshot) (*loopdao.GraphSnapshot, error) {
	if snap == nil || len(snap.Nodes) == 0 {
		return nil, fmt.Errorf("固化画布是空的，没有可执行的节点")
	}
	byID := map[string]*loopdao.LoopNode{}
	endID := ""
	for _, n := range snap.Nodes {
		if n == nil || n.ID == "" {
			continue
		}
		byID[n.ID] = n
		if endID == "" && n.Type == loopdao.LoopNodeEnd {
			endID = n.ID
		}
	}
	if endID == "" {
		return nil, fmt.Errorf("固化画布没有结束节点，回放会没有出口")
	}
	out := &loopdao.GraphSnapshot{
		Mode: snap.Mode, LoopType: snap.LoopType, MaxIterations: snap.MaxIterations,
		Nodes: make([]*loopdao.LoopNode, 0, len(snap.Nodes)),
		Edges: make([]*loopdao.LoopEdge, 0, len(snap.Edges)+len(snap.Nodes)),
	}
	for _, n := range snap.Nodes {
		if n == nil || n.ID == "" {
			continue
		}
		cp := *n
		out.Nodes = append(out.Nodes, &cp)
	}
	maxSeq := map[string]int{}
	for _, e := range snap.Edges {
		if e == nil || byID[e.FromNode] == nil || byID[e.ToNode] == nil {
			continue
		}
		cp := *e
		out.Edges = append(out.Edges, &cp)
		if cp.Seq > maxSeq[cp.FromNode] {
			maxSeq[cp.FromNode] = cp.Seq
		}
	}
	// 兜底边无条件补：即使原图已有到 end 的边，那条边也可能被 branch 规则筛掉；
	// 多一条 seq 最大的边不改变任何一次正常选边，却让「到不了 end」这一档彻底消失。
	for _, n := range out.Nodes {
		if n.ID == endID {
			continue
		}
		seq := maxSeq[n.ID] + 1
		if seq < 1 {
			seq = 1
		}
		out.Edges = append(out.Edges, &loopdao.LoopEdge{
			ID: "replay_end_" + n.ID, FromNode: n.ID, ToNode: endID, Seq: seq,
		})
	}
	return out, nil
}

// LinearizeReplayGraph 把一份（可能成环的）固化快照变成无环流程链。
//
// ⚠ 只用于「显式要求每个节点恰好跑一次」的单遍模式，默认回放不用它：展开会吃掉
// model↔tools 回环，多轮工具任务（打开浏览器、写文件、验证）第一轮就被收走，
// 真机验证过「立即执行没有原来的效果」。保留它只为将来那类「一次成型」的流程提供
// 一个可复用的图变换，调用方必须自己承担「没有迭代」的语义。
//
// 返回深拷贝：调用方还要 ForWorker，原快照不能被污染。
//
// 三条不变量（对应 loop/services.ValidateForRun）：
//   - 节点一个不少，顺序 = 从 start 按出边 seq 的首次到达顺序，end 恒在链尾；
//   - 每个非入口节点恰有一条主链入边 ⇒ 不会有 V-LOOP-DANGLING；
//   - 每个非 end 节点额外一条指向 end 的兜底边 ⇒ 从入口必达 end，且 model 本轮没有
//     tool_calls 时（routeNextNode 会丢掉指向 tools 的边）流程仍能走到 end 产出结果。
func LinearizeReplayGraph(snap *loopdao.GraphSnapshot) (*loopdao.GraphSnapshot, error) {
	if snap == nil || len(snap.Nodes) == 0 {
		return nil, fmt.Errorf("固化画布是空的，没有可执行的节点")
	}
	byID := map[string]*loopdao.LoopNode{}
	outs := map[string][]*loopdao.LoopEdge{}
	for _, n := range snap.Nodes {
		if n == nil || n.ID == "" {
			continue
		}
		byID[n.ID] = n
	}
	for _, e := range snap.Edges {
		if e == nil || byID[e.FromNode] == nil || byID[e.ToNode] == nil {
			continue
		}
		outs[e.FromNode] = append(outs[e.FromNode], e)
	}
	for k := range outs {
		sort.SliceStable(outs[k], func(i, j int) bool { return outs[k][i].Seq < outs[k][j].Seq })
	}

	entry, endID := "", ""
	for _, n := range snap.Nodes {
		if n == nil {
			continue
		}
		if entry == "" && n.Type == loopdao.LoopNodeStart {
			entry = n.ID
		}
		if endID == "" && n.Type == loopdao.LoopNodeEnd {
			endID = n.ID
		}
	}
	if entry == "" {
		for _, n := range snap.Nodes {
			if n != nil && (n.Type == loopdao.LoopNodeModel || n.Type == loopdao.LoopNodeTools) {
				entry = n.ID
				break
			}
		}
	}
	if entry == "" {
		return nil, fmt.Errorf("固化画布没有入口节点（start / model / tools 都没有）")
	}

	// 从入口按出边 seq 做一次广度首访：每个节点只记一次，环自然被吃掉。
	order := []string{}
	seen := map[string]bool{}
	queue := []string{entry}
	seen[entry] = true
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur != endID {
			order = append(order, cur)
		}
		for _, e := range outs[cur] {
			if !seen[e.ToNode] {
				seen[e.ToNode] = true
				queue = append(queue, e.ToNode)
			}
		}
	}
	// 完全孤立、或只由回边指向的节点也要留在链里：上一轮用户明确要求「包含所有 workloop 节点」，
	// 线性化不能悄悄丢节点。按原顺序补在链尾（end 之前）。
	for _, n := range snap.Nodes {
		if n == nil || n.ID == "" || seen[n.ID] || n.ID == endID {
			continue
		}
		seen[n.ID] = true
		order = append(order, n.ID)
	}
	if endID != "" {
		order = append(order, endID)
	}
	if len(order) == 0 {
		return nil, fmt.Errorf("固化画布展开后没有可执行节点")
	}

	out := &loopdao.GraphSnapshot{
		Mode: snap.Mode, LoopType: snap.LoopType, MaxIterations: snap.MaxIterations,
		Nodes: make([]*loopdao.LoopNode, 0, len(order)),
		Edges: make([]*loopdao.LoopEdge, 0, len(order)*2),
	}
	for _, id := range order {
		cp := *byID[id]
		out.Nodes = append(out.Nodes, &cp)
	}
	for i, id := range order {
		if id == endID {
			continue // end 是出口，不再往外走
		}
		if i+1 < len(order) {
			out.Edges = append(out.Edges, &loopdao.LoopEdge{
				ID: "lin_main_" + itoa(i), FromNode: id, ToNode: order[i+1], Seq: 0,
			})
			if order[i+1] == endID {
				continue // 主链已经指向 end，不必再挂兜底
			}
		}
		if endID != "" {
			out.Edges = append(out.Edges, &loopdao.LoopEdge{
				ID: "lin_end_" + itoa(i), FromNode: id, ToNode: endID, Seq: 1,
			})
		}
	}
	return out, nil
}
