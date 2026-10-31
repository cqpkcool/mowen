package handler

import (
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

func (h *AgentLoopHandler) createEdge(c *services.Ctx) error {
	wid := c.Param("workerId")
	if _, err := h.ensureLoop(wid); err != nil {
		rethrow(err, "查询 agent loop 画布失败")
	}
	h.pushUndo(wid)
	from := c.Require("fromNode", "fromNode", "from")
	to := c.Require("toNode", "toNode", "to")
	fn, _ := h.nodes.FindByID(from)
	tn, _ := h.nodes.FindByID(to)
	if fn == nil || fn.WorkerID != wid || tn == nil || tn.WorkerID != wid {
		panic(common.ErrBadRequest("连线端点不属于该 worker 画布: " + from + " -> " + to))
	}
	// 连线兼容判据只有一个出处：前端拖线查的是这里下发的预计算矩阵，后端拦的是同一条 EdgeVerdictOf。
	// 「结束」不能有出边、「开始」不能有入边也在同一段代码里判，不再在此处硬写两条类型比较。
	if ok, reason := loopdao.EdgeVerdictOf(fn.Type, tn.Type); !ok {
		panic(common.ErrBadRequest(reason))
	}
	if cnt, e := h.edges.CountBetween(wid, from, to); e == nil && cnt > 0 {
		panic(common.ErrBadRequest("已存在相同连线: " + from + " -> " + to))
	}
	e := &loopdao.LoopEdge{WorkerID: wid, FromNode: from, ToNode: to, Seq: 1}
	created, err := h.edges.Create(e)
	if err != nil {
		rethrow(err, "创建连线失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.Ok(created.ToJSON())
	return nil
}

func (h *AgentLoopHandler) updateEdge(c *services.Ctx) error {
	wid := c.Param("workerId")
	eid := c.Param("eid")
	e, err := h.edges.FindByID(eid)
	if err != nil {
		rethrow(err, "查询连线失败")
	}
	if e == nil || e.WorkerID != wid {
		panic(common.ErrNotFound("连线不存在: " + eid))
	}
	h.pushUndo(wid)
	b := c.Body()
	if v := b.Get("seq"); v != nil {
		e.Seq = c.Num("seq", e.Seq)
	}
	updated, err := h.edges.Update(e)
	if err != nil {
		rethrow(err, "更新连线失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.Ok(updated.ToJSON())
	return nil
}

func (h *AgentLoopHandler) deleteEdge(c *services.Ctx) error {
	wid := c.Param("workerId")
	eid := c.Param("eid")
	e, err := h.edges.FindByID(eid)
	if err != nil {
		rethrow(err, "查询连线失败")
	}
	if e == nil || e.WorkerID != wid {
		panic(common.ErrNotFound("连线不存在: " + eid))
	}
	h.pushUndo(wid)
	if err := h.edges.Delete(eid); err != nil {
		rethrow(err, "删除连线失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.OkEmpty()
	return nil
}

// ---------------------------------------------------------- 运行

func (h *AgentLoopHandler) runLoop(c *services.Ctx) error {
	wid := c.Param("workerId")
	task := c.Str("task")
	if task == "" {
		panic(common.ErrBadRequest("缺少运行任务 task"))
	}
	// 异步运行：立即返回 status=running 的 run 句柄，真正的整轮 loop 在后台 goroutine 执行，
	// 避免 HTTP 请求被多次 LLM 调用长时间阻塞；完成时通过 OnComplete 发布 SSE 事件让前端刷新。
	run, err := h.engine.RunForWorkerAsync(wid, task, "", loopsvc.RunOptions{
		CancelCh: make(chan struct{}),
		OnComplete: func(r *loopdao.LoopRun) {
			h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
		},
	})
	if err != nil {
		if run != nil {
			c.Ok(run.ToJSON())
			return nil
		}
		rethrow(err, "触发 agent loop 运行失败")
	}
	c.Ok(run.ToJSON())
	return nil
}

// cancelRun 中止一个正在运行的 agent loop（按 runID）。调用 Engine.Cancel 关闭对应 cancel 通道。
func (h *AgentLoopHandler) cancelRun(c *services.Ctx) error {
	rid := c.Param("rid")
	if rid == "" {
		panic(common.ErrBadRequest("缺少 run id"))
	}
	h.engine.Cancel(rid)
	c.OkEmpty()
	return nil
}

func (h *AgentLoopHandler) listRuns(c *services.Ctx) error {
	wid := c.Param("workerId")
	rs, err := h.runs.ListByWorker(wid)
	if err != nil {
		rethrow(err, "列出运行失败")
	}
	arr := jsonx.NewArray()
	for _, r := range rs {
		arr.Add(r.ToJSON())
	}
	c.Ok(arr)
	return nil
}

func (h *AgentLoopHandler) runDetail(c *services.Ctx) error {
	wid := c.Param("workerId")
	rid := c.Param("rid")
	r, err := h.runs.FindByID(rid)
	if err != nil {
		rethrow(err, "查询运行失败")
	}
	if r == nil || r.WorkerID != wid {
		panic(common.ErrNotFound("运行不存在: " + rid))
	}
	nrs, err := h.nodeRuns.ListByRun(rid)
	if err != nil {
		rethrow(err, "查询节点运行失败")
	}
	nrsArr := jsonx.NewArray()
	for _, nr := range nrs {
		nrsArr.Add(nodeRunObject(nr))
	}
	c.Ok(r.ToJSON().Put("nodeRuns", nrsArr))
	return nil
}

func (h *AgentLoopHandler) deleteRun(c *services.Ctx) error {
	wid := c.Param("workerId")
	rid := c.Param("rid")
	r, err := h.runs.FindByID(rid)
	if err != nil {
		rethrow(err, "查询运行失败")
	}
	if r == nil || r.WorkerID != wid {
		panic(common.ErrNotFound("运行不存在: " + rid))
	}
	if err := h.runs.Delete(rid); err != nil {
		rethrow(err, "删除运行失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventAgentLoops, WorkerID: wid})
	c.OkEmpty()
	return nil
}
