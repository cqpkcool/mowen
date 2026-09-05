package services

import (
	"github.com/mowen/mowen-go/src/internal/loop/dao"
)

// Violation 一条校验违规（运行前静态检查）。
type Violation struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ValidateForRun 运行前静态校验：保证画布可被引擎安全驱动（允许成环，但要求「终止可达」）。
//
// 规则（对齐反思图 R-3/R-4，但语义适配 agent loop）：
//   - V-LOOP-START：至少有一个入口（start 节点，或退而求其次一个 model 节点）。
//   - V-LOOP-END：至少有一个 end 节点作为出口。
//   - V-LOOP-REACH：从入口出发有限步内能到达某 end 节点（允许环，但不可全体出不来）。
//   - V-LOOP-DANGLING：除入口外，每个节点至少有一条入边（否则永远跑不到）。
func ValidateForRun(loop *dao.AgentLoop, nodes []*dao.LoopNode, edges []*dao.LoopEdge) []Violation {
	var v []Violation
	if loop == nil {
		return append(v, Violation{"V-LOOP-NIL", "画布不存在"})
	}
	if len(nodes) == 0 {
		return append(v, Violation{"V-LOOP-EMPTY", "画布没有任何节点"})
	}

	byID := map[string]*dao.LoopNode{}
	entry := ""
	hasEnd := false
	for _, n := range nodes {
		byID[n.ID] = n
		if n.Type == dao.LoopNodeStart {
			entry = n.ID
		}
		if n.Type == dao.LoopNodeEnd {
			hasEnd = true
		}
	}
	// 无 start 节点时，退而求其次以第一个 model 节点为入口。
	if entry == "" {
		for _, n := range nodes {
			if n.Type == dao.LoopNodeModel || n.Type == dao.LoopNodeTools {
				entry = n.ID
				break
			}
		}
	}
	if entry == "" {
		v = append(v, Violation{"V-LOOP-START", "缺少入口节点（需要 start，或至少一个 model 节点）"})
	}
	if !hasEnd {
		v = append(v, Violation{"V-LOOP-END", "缺少 end 节点作为出口"})
	}

	// 入度（除入口外每个节点至少一条入边）。
	inDeg := map[string]int{}
	for _, n := range nodes {
		inDeg[n.ID] = 0
	}
	for _, e := range edges {
		if _, ok := byID[e.ToNode]; ok {
			inDeg[e.ToNode]++
		}
	}
	for _, n := range nodes {
		if n.ID != entry && inDeg[n.ID] == 0 {
			v = append(v, Violation{"V-LOOP-DANGLING", "节点不可达（无入边）：" + n.ID + " (" + n.Type + ")"})
		}
	}

	// 终止可达：BFS 从入口出发，能到达 end 即视为通过（允许环，BFS 记录已访问避免死循环）。
	if entry != "" && hasEnd {
		if !reachableToEnd(entry, byID, edges) {
			v = append(v, Violation{"V-LOOP-REACH", "从入口无法到达任何 end 节点（环中须有出口分支）"})
		}
	}
	return v
}

// reachableToEnd 从 start 出发是否存在一条（可经环）到达 end 的路径。
func reachableToEnd(start string, byID map[string]*dao.LoopNode, edges []*dao.LoopEdge) bool {
	adj := map[string][]string{}
	for _, e := range edges {
		if _, ok := byID[e.FromNode]; ok {
			adj[e.FromNode] = append(adj[e.FromNode], e.ToNode)
		}
	}
	visited := map[string]bool{}
	stack := []string{start}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if visited[cur] {
			continue
		}
		visited[cur] = true
		if n, ok := byID[cur]; ok && n.Type == dao.LoopNodeEnd {
			return true
		}
		for _, nx := range adj[cur] {
			if !visited[nx] {
				stack = append(stack, nx)
			}
		}
	}
	return false
}
