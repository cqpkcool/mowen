package services

import (
	"fmt"
	"strings"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// GraphSnapshotOf 读出某员工**当前**那张 agentloop 画布的完整快照（全部节点 + 全部属性 + 连线）。
//
// 只服务「生成可回放工作流」：工作流在生成的那一刻把这份快照固化进自己的 graph_json，
// 之后员工画布怎么改都不影响回放。这里刻意不落「历史 run 用了哪张图」的新列——
// 项目从没存过运行期图快照，为老数据补列也补不出过去；固化在生成时刻是唯一确定的口径。
func (e *Engine) GraphSnapshotOf(workerID string) (*loopdao.GraphSnapshot, error) {
	if strings.TrimSpace(workerID) == "" {
		return nil, fmt.Errorf("员工 id 为空，读不到画布")
	}
	if e.deps.Loops == nil || e.deps.Nodes == nil || e.deps.Edges == nil {
		return nil, fmt.Errorf("agentloop 画布 DAO 未装配")
	}
	g, err := e.deps.Loops.GetByWorker(workerID)
	if err != nil {
		return nil, err
	}
	nodes, err := e.deps.Nodes.ListByWorker(workerID)
	if err != nil {
		return nil, err
	}
	edges, err := e.deps.Edges.ListByWorker(workerID)
	if err != nil {
		return nil, err
	}
	if len(nodes) == 0 {
		return nil, fmt.Errorf("这位员工还没有 agentloop 画布节点")
	}
	return loopdao.SnapshotFromGraph(g, nodes, edges), nil
}

// graphForOverride 用固化快照替换掉「按 workerID 读当前画布」这一步。
//
// 三条红线：
//  ① 绝不 seeds。快照是用户要回放的那张图，悄悄换成出厂默认画布正是「重新执行没还原
//     上次过程」的老毛病；校验不过就报错，宁可不跑。
//  ② 绝不改员工画布的落库字段。host 是 DAO 读回对象的浅拷贝，mode / loopType / 迭代上限
//     都保持员工现状，只有「库里压根没有画布行」时才用快照里的值现造一个内存对象。
//     引擎收尾会 Loops.Update(host)，不复制就会把旧画布的模式覆写成快照里的旧值。
//  ③ 不写回快照本身。节点/边由调用方在派发前 ForWorker 深拷贝过。
func (e *Engine) graphForOverride(workerID string, snap *loopdao.GraphSnapshot) (*loopdao.AgentLoop, []*loopdao.LoopNode, []*loopdao.LoopEdge, error) {
	if snap == nil || len(snap.Nodes) == 0 {
		return nil, nil, nil, fmt.Errorf("回放快照是空的，没有节点可跑")
	}
	if e.deps.Loops == nil {
		return nil, nil, nil, fmt.Errorf("agentloop 画布 DAO 未装配")
	}
	cur, err := e.deps.Loops.GetByWorker(workerID)
	if err != nil {
		return nil, nil, nil, err
	}
	var host *loopdao.AgentLoop
	if cur != nil {
		cp := *cur
		host = &cp
	} else {
		mode := snap.Mode
		if mode == "" {
			mode = loopdao.LoopModeStrict
		}
		host = &loopdao.AgentLoop{WorkerID: workerID, Enabled: true, Mode: mode,
			LoopType: snap.LoopType, MaxIterations: snap.MaxIterations, Status: loopdao.LoopStatusIdle}
	}
	if v := ValidateForRun(host, snap.Nodes, snap.Edges); len(v) > 0 {
		why := make([]string, 0, len(v))
		for _, x := range v {
			why = append(why, x.Code+":"+x.Message)
		}
		return nil, nil, nil, fmt.Errorf("回放画布校验不通过（%s）", strings.Join(why, "；"))
	}
	return host, snap.Nodes, snap.Edges, nil
}
