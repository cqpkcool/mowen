// Package services 反思模块编排层：图校验、判定解析、编排引擎。
//
// 核心红线 X-1：编排引擎**复用 worker 的 agent loop**（agentsvc.Agent.Run），
// 仅通过替换 AgentRequest 里的 Worker 配置（模型/角色/系统提示词）与同一 Session 累积上下文
// 来实现「节点 = 一次配置切换 + 一段执行」，不另起第二个执行体、不引入评审员式独立循环。
package services

import (
	"sort"

	"github.com/mowen/mowen-go/src/internal/reflect/dao"
)

// Violation 图校验违反项（对齐 GV-1~GV-9）。
type Violation struct {
	Code    string // GV-1 .. GV-9
	Message string
}

// graphModel 图 + 节点 + 连线的内存视图，供校验与引擎共用。
type graphModel struct {
	graph    *dao.Graph
	nodes    []*dao.Node
	edges    []*dao.Edge
	nodeByID map[string]*dao.Node
	inDeg    map[string]int
	outEdges map[string][]*dao.Edge // 按 seq 升序
}

func buildModel(graph *dao.Graph, nodes []*dao.Node, edges []*dao.Edge) *graphModel {
	m := &graphModel{
		graph:    graph,
		nodes:    nodes,
		edges:    edges,
		nodeByID: map[string]*dao.Node{},
		inDeg:    map[string]int{},
		outEdges: map[string][]*dao.Edge{},
	}
	for _, n := range nodes {
		m.nodeByID[n.ID] = n
		m.inDeg[n.ID] = 0
	}
	// 连线先按 seq 排序，保证分支执行顺序确定（R-30 / 聊天的分支取用规则 R-32）。
	sorted := make([]*dao.Edge, len(edges))
	copy(sorted, edges)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].FromNode != sorted[j].FromNode {
			return false
		}
		return sorted[i].Seq < sorted[j].Seq
	})
	for _, e := range sorted {
		m.outEdges[e.FromNode] = append(m.outEdges[e.FromNode], e)
		if _, ok := m.nodeByID[e.ToNode]; ok {
			m.inDeg[e.ToNode]++
		}
	}
	return m
}

func startNodes(m *graphModel) []*dao.Node {
	var out []*dao.Node
	for _, n := range m.nodes {
		if n.Type == dao.NodeTypeStart {
			out = append(out, n)
		}
	}
	return out
}

func endNodes(m *graphModel) []*dao.Node {
	var out []*dao.Node
	for _, n := range m.nodes {
		if n.Type == dao.NodeTypeEnd {
			out = append(out, n)
		}
	}
	return out
}

// hasCycle 检测有向环（含自环 A→A）。
func hasCycle(m *graphModel) bool {
	const (
		white = 0
		gray  = 1
		black = 2
	)
	color := map[string]int{}
	var dfs func(id string) bool
	dfs = func(id string) bool {
		color[id] = gray
		for _, e := range m.outEdges[id] {
			to := e.ToNode
			if color[to] == gray {
				return true // 回边 → 环
			}
			if color[to] == white {
				if dfs(to) {
					return true
				}
			}
		}
		color[id] = black
		return false
	}
	for _, n := range m.nodes {
		if color[n.ID] == white {
			if dfs(n.ID) {
				return true
			}
		}
	}
	return false
}

// ValidateGraph 保存时校验（GV-1~GV-7）。允许「存一半」：孤立节点（GV-8）、缺任务说明（GV-9）不拦。
func ValidateGraph(graph *dao.Graph, nodes []*dao.Node, edges []*dao.Edge) []Violation {
	return validate(graph, nodes, edges, false)
}

// ValidateForRun 运行前校验（GV-1~GV-9 全过）。孤立节点 / 缺任务说明直接拒绝运行。
func ValidateForRun(graph *dao.Graph, nodes []*dao.Node, edges []*dao.Edge) []Violation {
	return validate(graph, nodes, edges, true)
}

func validate(graph *dao.Graph, nodes []*dao.Node, edges []*dao.Edge, forRun bool) []Violation {
	m := buildModel(graph, nodes, edges)
	var v []Violation
	add := func(code, msg string) { v = append(v, Violation{Code: code, Message: msg}) }

	if len(startNodes(m)) == 0 {
		add("GV-1", "至少需要一个开始节点")
	}
	if len(endNodes(m)) == 0 {
		add("GV-2", "至少需要一个结束节点")
	}
	if hasCycle(m) {
		add("GV-3", "图中存在环（含自环），必须无环")
	}
	// 重复连线（GV-7）
	seenPair := map[string]bool{}
	for _, e := range edges {
		key := e.FromNode + "->" + e.ToNode
		if seenPair[key] {
			add("GV-7", "存在重复连线：" + key)
		}
		seenPair[key] = true
	}
	for _, n := range m.nodes {
		ind := m.inDeg[n.ID]
		out := m.outEdges[n.ID]
		switch n.Type {
		case dao.NodeTypeStart:
			if ind != 0 {
				add("GV-4", "开始节点「" + n.TaskDesc + "」(" + n.ID + ") 不应有入线")
			}
			if len(out) == 0 {
				add("GV-4", "开始节点「" + n.ID + "」没有出线")
			}
		case dao.NodeTypeEnd:
			if len(out) != 0 {
				add("GV-5", "结束节点「" + n.ID + "」不应有出线")
			}
			if ind != 1 {
				add("GV-5", "结束节点「" + n.ID + "」入线必须为 1（严格单入）")
			}
		case dao.NodeTypeMiddle:
			if ind != 1 {
				add("GV-6", "中间节点「" + n.ID + "」入线必须为 1（严格单入）")
			}
		}
		if forRun {
			if ind == 0 && len(out) == 0 {
				add("GV-8", "存在孤立节点「" + n.ID + "」：既无入线也无出线，无法运行")
			}
			if n.TaskDesc == "" {
				add("GV-9", "节点「" + n.ID + "」缺少任务说明（taskDesc），运行前必须填写")
			}
		}
	}
	return v
}
