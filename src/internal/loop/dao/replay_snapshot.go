package dao

// GraphSnapshot 一份「与员工当前画布解耦」的可运行图快照。
//
// 为什么需要它：agentloop_nodes / agentloop_edges 是每员工唯一的**当前**画布，用户一编辑、
// 一重置、一迁移，旧的那张图就没了。工作流「提炼成功执行经验」要能按当时那张图回放，
// 就必须把节点（含全部属性）与连线（含 seq）在生成时刻整份固化下来，之后员工画布再改
// 也不影响这条工作流。
//
// 与 WorkflowGraph 的关系：不共用结构。WorkflowGraph 是给前端画布编辑器看的（type 带 wf_
// 前缀、config 是自由袋），GraphSnapshot 是给引擎跑的（type 用引擎注册词表、字段是 LoopNode
// 的列）。两者之间只有 workflow.ExperienceReplayGraph 一处转换，别在别处再写一份。
type GraphSnapshot struct {
	Mode          string      `json:"mode"`
	LoopType      string      `json:"loopType"`
	MaxIterations int         `json:"maxIterations"`
	Nodes         []*LoopNode `json:"nodes"`
	Edges         []*LoopEdge `json:"edges"`
}

// SnapshotFromGraph 从三张表的读数拼一份快照。g 可为 nil（员工还没建画布行），
// 此时 Mode/LoopType/MaxIterations 留空，由执行侧按员工现状补齐。
func SnapshotFromGraph(g *AgentLoop, nodes []*LoopNode, edges []*LoopEdge) *GraphSnapshot {
	s := &GraphSnapshot{}
	if g != nil {
		s.Mode = g.Mode
		s.LoopType = g.LoopType
		s.MaxIterations = g.MaxIterations
	}
	for _, n := range nodes {
		if n == nil {
			continue
		}
		cp := *n
		s.Nodes = append(s.Nodes, &cp)
	}
	for _, e := range edges {
		if e == nil {
			continue
		}
		cp := *e
		s.Edges = append(s.Edges, &cp)
	}
	return s
}

// ForWorker 生成一份「挂到目标员工名下」的深拷贝。
//
// 提炼窗允许把工作流指派给另一位员工执行，但节点里的 WorkerID 仍写着原员工的 id；
// 引擎的节点上下文按 workerID 取工具/模型/工作目录，留着旧值会静默串到别人身上。
// 深拷贝是必须的：引擎运行中会改节点状态相关字段，直接改共享快照会污染下一次回放。
func (s *GraphSnapshot) ForWorker(workerID string) *GraphSnapshot {
	if s == nil {
		return nil
	}
	out := &GraphSnapshot{Mode: s.Mode, LoopType: s.LoopType, MaxIterations: s.MaxIterations}
	for _, n := range s.Nodes {
		if n == nil {
			continue
		}
		cp := *n
		cp.WorkerID = workerID
		out.Nodes = append(out.Nodes, &cp)
	}
	for _, e := range s.Edges {
		if e == nil {
			continue
		}
		cp := *e
		cp.WorkerID = workerID
		out.Edges = append(out.Edges, &cp)
	}
	return out
}
