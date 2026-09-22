package handler

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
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
	if fn.Type == loopdao.LoopNodeEnd {
		panic(common.ErrBadRequest("「结束」节点不能作为连线源"))
	}
	if tn.Type == loopdao.LoopNodeStart {
		panic(common.ErrBadRequest("「开始」节点不能作为连线目标"))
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
		nrsArr.Add(nr.ToJSON())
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

// getTaskRunStats 通过 agentloop_runs / agentloop_node_runs / chat_events 三表，聚合某任务的一次运行摘要与步骤轨迹。
//
// 关联策略（兼容「未落 task_id 的历史 run」与「经引擎的新 run」）：
//   - 优先按 worker_id + run.started_at 时间窗（任务创建时刻 ±2min）匹配：run 的 started_at 即 runOne 开始处理该任务的时刻，
//     与 tasks.created_at 毫秒级一致（已用真实数据验证）。
//   - 兜底按 run.task 文本与任务 user_text 完全相等匹配（worker 内唯一长文本，碰撞概率极低）。
//
// 指标口径：
//   - 模型调用次数 = model 类型节点运行数（每个 model 节点执行 = 一次 LLM 调用）。
//   - 完成步数 = 非 pending 的节点运行总数（每个节点执行 = 一步）。
//   - 使用模型 = worker 当前生效模型配置（引擎修复后 model 节点恒跟随 worker，故即实际所用模型）。
//   - 无 run（如内置 loop 路径未走引擎）→ 全部指标改由 chat_events 推导，保证「用 chat_events 统计」的诉求成立。
func (h *AgentLoopHandler) getTaskRunStats(c *services.Ctx) error {
	wid := c.Param("workerId")
	tid := c.Param("taskId")

	task, err := h.owner.Tasks().FindByID(tid)
	if err != nil {
		rethrow(err, "查询任务失败")
	}

	result := jsonx.NewObject()
	result.Put("taskId", tid)
	result.Put("workerId", wid)

	summary := jsonx.NewObject()
	stepArr := jsonx.NewArray()
	msgArr := jsonx.NewArray()
	hasRun := false

	// 1) 关联 run：task_id 精确匹配优先，其次 worker_id + 时间窗，最后 run.task 文本兜底。
	var run *loopdao.LoopRun
	if task != nil && task.WorkerID == wid {
		if runs, rerr := h.runs.ListByTaskID(task.ID); rerr == nil && len(runs) > 0 {
			run = runs[0] // ListByTaskID 按 started_at 降序，首条即最新
		}
		if run == nil {
			runs, rerr := h.runs.ListByWorker(wid)
			if rerr == nil {
				for _, r := range runs {
					if r.StartedAt >= task.CreatedAt-120000 && r.StartedAt <= task.CreatedAt+120000 {
						run = r
						break
					}
				}
			}
			if run == nil {
				for _, r := range runs {
					if strings.TrimSpace(r.Task) == strings.TrimSpace(task.UserText) {
						run = r
						break
					}
				}
			}
		}
	}

	// 2) worker 当前生效模型（用于「使用模型」）。
	model := ""
	if w, werr := h.owner.WorkersDao().FindByID(wid); werr == nil && w != nil {
		mc := cfg.DefaultModelConfig().Merge(w.ModelConfigJSON())
		model = mc.Model
	}

	// 3) 步骤轨迹 + 计数（来自 agentloop_node_runs）。
	var startTime, endTime int64
	modelCalls, steps := 0, 0
	var nrs []*loopdao.LoopNodeRun
	var nerr error
	if run != nil {
		hasRun = true
		startTime = run.StartedAt
		endTime = run.EndedAt
		nrs, nerr = h.nodeRuns.ListByRun(run.ID)
		if nerr == nil {
			for _, nr := range nrs {
				if nr.Status == "pending" {
					continue
				}
				steps++
				if nr.NodeType == "model" {
					modelCalls++
				}
				stepArr.Add(nr.ToJSON())
			}
		}
	}

	// 4) chat_events 时间线（兜底推导 + 交叉验证「用 chat_events 统计」）。
	var chatFirst, chatLast int64
	msgRoles := make([]string, 0, 8)
	if task != nil && task.SessionID != "" {
		if msgs, merr := h.owner.Conversations().ListChatLogByTask(task.SessionID, tid); merr == nil {
			for _, m := range msgs {
				preview := m.Content
				if len(preview) > 160 {
					preview = preview[:160] + "…"
				}
				o := jsonx.NewObject()
				o.Put("role", m.Role)
				o.Put("createdAt", m.CreatedAt)
				o.Put("preview", preview)
				msgArr.Add(o)
				msgRoles = append(msgRoles, m.Role)
				if chatFirst == 0 || m.CreatedAt < chatFirst {
					chatFirst = m.CreatedAt
				}
				if m.CreatedAt > chatLast {
					chatLast = m.CreatedAt
				}
			}
		}
	}

	// 5) 无 run 路径（内置 loop 未走引擎）：用 chat_events 推导指标。
	if !hasRun {
		startTime = chatFirst
		endTime = chatLast
		for _, role := range msgRoles {
			switch role {
			case "assistant":
				modelCalls++
				steps++
			case "tool":
				steps++
			}
		}
	}

	durationMs := int64(0)
	if startTime > 0 && endTime > startTime {
		durationMs = endTime - startTime
	}

	runID, status, exitReason := "", "", ""
	if run != nil {
		runID = run.ID
		status = run.Status
		exitReason = run.ErrorMsg
	}

	summary.Put("runId", runID)
	summary.Put("startTime", startTime)
	summary.Put("endTime", endTime)
	summary.Put("durationMs", durationMs)
	summary.Put("status", status)
	summary.Put("exitReason", exitReason)
	summary.Put("modelCalls", modelCalls)
	summary.Put("steps", steps)
	summary.Put("model", model)

	// 6) 该任务最近一次真正提交给下游 LLM 的完整请求（model 节点运行时捕获）。
	latestModelRequest := jsonx.NewObject()
	if run != nil {
		var latest *loopdao.LoopNodeRun
		for _, nr := range nrs {
			if nr.NodeType != loopdao.LoopNodeModel {
				continue
			}
			if nr.RequestJSON == "" || nr.RequestJSON == "{}" {
				continue
			}
			if latest == nil || nr.StartedAt > latest.StartedAt {
				latest = nr
			}
		}
		if latest != nil {
			latestModelRequest = jsonx.ParseObject(latest.RequestJSON)
			if latestModelRequest == nil {
				latestModelRequest = jsonx.NewObject()
			}
			latestModelRequest.Put("_nodeRunId", latest.ID)
			latestModelRequest.Put("_startedAt", latest.StartedAt)
		}
	}

	result.Put("hasRun", hasRun)
	result.Put("summary", summary)
	result.Put("stepTrajectory", stepArr)
	result.Put("messages", msgArr)
	result.Put("latestModelRequest", latestModelRequest)

	c.Ok(result)
	return nil
}
