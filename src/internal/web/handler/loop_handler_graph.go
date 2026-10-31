package handler

import (
	"encoding/json"

	"github.com/mowen/mowen-go/src/internal/common"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// graphSnap 整图快照（节点 + 连线），用于服务端撤销/重做。
// 快照取自已落库的真实实体（含未脱敏的模型配置），因此撤销不会丢失真实 apiKey。
type graphSnap struct {
	nodes []*loopdao.LoopNode
	edges []*loopdao.LoopEdge
}

// pushUndo 在「变更前」调用：捕获当前整图真实状态进撤销栈，并清空重做栈。
func (h *AgentLoopHandler) pushUndo(wid string) {
	snap := h.captureGraph(wid)
	h.bufMu.Lock()
	if h.undoBuf == nil {
		h.undoBuf = map[string][]*graphSnap{}
		h.redoBuf = map[string][]*graphSnap{}
	}
	h.undoBuf[wid] = append(h.undoBuf[wid], snap)
	if len(h.undoBuf[wid]) > 60 {
		h.undoBuf[wid] = h.undoBuf[wid][1:]
	}
	h.redoBuf[wid] = nil
	h.bufMu.Unlock()
}

// captureGraph 深拷贝当前画布的真实实体（含未脱敏的模型配置）。
func (h *AgentLoopHandler) captureGraph(wid string) *graphSnap {
	ns, _ := h.nodes.ListByWorker(wid)
	es, _ := h.edges.ListByWorker(wid)
	cp := &graphSnap{nodes: make([]*loopdao.LoopNode, 0, len(ns)), edges: make([]*loopdao.LoopEdge, 0, len(es))}
	for _, n := range ns {
		c := *n
		cp.nodes = append(cp.nodes, &c)
	}
	for _, e := range es {
		c := *e
		cp.edges = append(cp.edges, &c)
	}
	return cp
}

// undo 弹出撤销栈顶快照并应用；应用「前」的当前态压入重做栈，供 redo 还原。
func (h *AgentLoopHandler) undo(wid string) (bool, error) {
	h.bufMu.Lock()
	if h.undoBuf == nil || len(h.undoBuf[wid]) == 0 {
		h.bufMu.Unlock()
		return false, nil
	}
	snap := h.undoBuf[wid][len(h.undoBuf[wid])-1]
	h.undoBuf[wid] = h.undoBuf[wid][:len(h.undoBuf[wid])-1]
	// 关键：先保存「撤销前」的当前态到重做栈——redo 才能还原回这一刻。
	cur := h.captureGraph(wid)
	if h.redoBuf == nil {
		h.redoBuf = map[string][]*graphSnap{}
	}
	h.redoBuf[wid] = append(h.redoBuf[wid], cur)
	if len(h.redoBuf[wid]) > 60 {
		h.redoBuf[wid] = h.redoBuf[wid][1:]
	}
	h.bufMu.Unlock()

	if err := h.applySnapshot(wid, snap); err != nil {
		return false, err
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	return true, nil
}

// redo 弹出重做栈顶快照并应用；应用「前」的当前态压回撤销栈，保证可继续 undo。
func (h *AgentLoopHandler) redo(wid string) (bool, error) {
	h.bufMu.Lock()
	if h.redoBuf == nil || len(h.redoBuf[wid]) == 0 {
		h.bufMu.Unlock()
		return false, nil
	}
	snap := h.redoBuf[wid][len(h.redoBuf[wid])-1]
	h.redoBuf[wid] = h.redoBuf[wid][:len(h.redoBuf[wid])-1]
	cur := h.captureGraph(wid)
	if h.undoBuf == nil {
		h.undoBuf = map[string][]*graphSnap{}
	}
	h.undoBuf[wid] = append(h.undoBuf[wid], cur)
	if len(h.undoBuf[wid]) > 60 {
		h.undoBuf[wid] = h.undoBuf[wid][1:]
	}
	h.bufMu.Unlock()

	if err := h.applySnapshot(wid, snap); err != nil {
		return false, err
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	return true, nil
}

// applySnapshot 用快照全量对账替换当前画布：仅删/增差异部分，已存在节点整行更新（保留真实配置）。
func (h *AgentLoopHandler) applySnapshot(wid string, snap *graphSnap) error {
	curN, _ := h.nodes.ListByWorker(wid)
	curE, _ := h.edges.ListByWorker(wid)
	curNByID := map[string]*loopdao.LoopNode{}
	for _, n := range curN {
		curNByID[n.ID] = n
	}
	snapNByID := map[string]*loopdao.LoopNode{}
	for _, n := range snap.nodes {
		snapNByID[n.ID] = n
	}
	// 删除 db 有、快照无的节点
	for id := range curNByID {
		if _, ok := snapNByID[id]; !ok {
			if e := h.nodes.Delete(id); e != nil {
				return e
			}
		}
	}
	// 删除 db 有、快照无的边
	curEKey := map[string]*loopdao.LoopEdge{}
	for _, e := range curE {
		curEKey[e.FromNode+"->"+e.ToNode] = e
	}
	snapEKey := map[string]*loopdao.LoopEdge{}
	for _, e := range snap.edges {
		snapEKey[e.FromNode+"->"+e.ToNode] = e
	}
	for k, e := range curEKey {
		if _, ok := snapEKey[k]; !ok {
			if e2 := h.edges.Delete(e.ID); e2 != nil {
				return e2
			}
		}
	}
	// 增/改节点
	for _, n := range snap.nodes {
		if _, ok := curNByID[n.ID]; ok {
			if _, e := h.nodes.Update(n); e != nil {
				return e
			}
		} else {
			if _, e := h.nodes.Create(n); e != nil {
				return e
			}
		}
	}
	// 增/改边
	for _, e := range snap.edges {
		if _, ok := curEKey[e.FromNode+"->"+e.ToNode]; ok {
			if _, e2 := h.edges.Update(e); e2 != nil {
				return e2
			}
		} else {
			if _, e2 := h.edges.Create(e); e2 != nil {
				return e2
			}
		}
	}
	return nil
}

// relayoutLoop 按拓扑分层重算全部节点坐标并持久化（前端「自动布局」按钮与重置默认画布共用，
// 保证前后端布局完全一致——避免前端 JS 布局与后端 ApplyLoopDefaultPositions 因回边切割方式不同而产生分歧）。
func (h *AgentLoopHandler) relayoutLoop(c *services.Ctx) error {
	wid := c.Param("workerId")
	if _, err := h.loops.GetByWorker(wid); err != nil {
		rethrow(err, "查询 agent loop 画布失败")
	}
	h.pushUndo(wid)
	ns, _ := h.nodes.ListByWorker(wid)
	es, _ := h.edges.ListByWorker(wid)
	if len(ns) == 0 {
		c.Ok(&loopdao.AgentLoop{WorkerID: wid})
		return nil
	}
	pos := loopdao.LoopDefaultPositions(ns, es)
	for _, n := range ns {
		if p, ok := pos[n.ID]; ok {
			n.PosX, n.PosY = p[0], p[1]
			if _, err := h.nodes.Update(n); err != nil {
				rethrow(err, "自动布局保存节点坐标失败")
			}
		}
	}
	g, _ := h.loops.GetByWorker(wid)
	h.attach(g)
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.Ok(g.ToJSON())
	return nil
}

// undoLoop / redoLoop 撤销 / 重做：服务端快照回放，保护真实模型配置不被脱敏回传覆盖。
func (h *AgentLoopHandler) undoLoop(c *services.Ctx) error {
	wid := c.Param("workerId")
	ok, err := h.undo(wid)
	if err != nil {
		rethrow(err, "撤销失败")
	}
	if !ok {
		c.Ok(emptyLoopJSON(wid))
		return nil
	}
	g, _ := h.loops.GetByWorker(wid)
	h.attach(g)
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.Ok(g.ToJSON())
	return nil
}

func (h *AgentLoopHandler) redoLoop(c *services.Ctx) error {
	wid := c.Param("workerId")
	ok, err := h.redo(wid)
	if err != nil {
		rethrow(err, "重做失败")
	}
	if !ok {
		c.Ok(emptyLoopJSON(wid))
		return nil
	}
	g, _ := h.loops.GetByWorker(wid)
	h.attach(g)
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.Ok(g.ToJSON())
	return nil
}

// updatePositions 批量保存节点坐标（一次拖拽多个节点只打一个请求）。
// 请求体：{ positions: [{id, posX, posY}, ...] }。
func (h *AgentLoopHandler) updatePositions(c *services.Ctx) error {
	wid := c.Param("workerId")
	if _, err := h.loops.GetByWorker(wid); err != nil {
		rethrow(err, "查询 agent loop 画布失败")
	}
	h.pushUndo(wid)
	b := c.Body()
	type pos struct {
		ID   string `json:"id"`
		PosX int    `json:"posX"`
		PosY int    `json:"posY"`
	}
	var positions []pos
	if raw := b.Get("positions"); raw != nil {
		if bs, e := json.Marshal(raw); e == nil {
			_ = json.Unmarshal(bs, &positions)
		}
	}
	// 一次批量写：归属校验由 SQL 的 WHERE worker_id=? 负责，这里不再逐条把节点查回来。
	// 旧形状是每个节点两次串行往返（FindByID + 全列 Update），拖多个节点时松手那一下会卡。
	items := make([]loopdao.NodePos, 0, len(positions))
	for _, p := range positions {
		items = append(items, loopdao.NodePos{ID: p.ID, PosX: p.PosX, PosY: p.PosY})
	}
	if _, err := h.nodes.UpdatePositions(wid, items); err != nil {
		rethrow(err, "保存坐标失败")
	}
	g, _ := h.loops.GetByWorker(wid)
	h.attach(g)
	c.Ok(g.ToJSON())
	return nil
}

// ---------------------------------------------------------- 节点
