package handler

import (
	"github.com/mowen/mowen-go/src/internal/chat"
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// TaskHandler worker 异步任务路由：提交后台任务（/task）、查状态（/status、/tasks）、停止（/cancel、/stop）。
// 任务记录为持久化任务表（由 ChatSessionManager 调度），对应 Java TaskHandler 的内存态映射。
// 对应 Java com.mowen.chatroom.web.handler.TaskHandler。
type TaskHandler struct {
	owner *WorkerHandler
}

func NewTaskHandler(owner *WorkerHandler) *TaskHandler { return &TaskHandler{owner: owner} }

func (h *TaskHandler) register(r *services.Router) {
	for _, p := range PREFIXES {
		r.Post(p+"/:id/task", h.submitTask)
		r.Get(p+"/:id/worker-status", h.status)
		r.Get(p+"/:id/tasks", h.listTasks)
		// 停止按钮走 stop-task；/cancel 曾是绑同一个 handler 的别名，已无人调用故删除。
		r.Post(p+"/:id/stop-task", h.cancel)
	}
}

// submitTask 入队一条后台任务（与 chat 生产端同一调度器），立即返回已落库的任务回显。
func (h *TaskHandler) submitTask(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	text := c.Str("task", "message", "content")
	if isBlank(text) {
		panic(common.ErrEmptyMessage())
	}
	s := h.owner.resolveSession(w, c.Str("sessionId", "session_id"), c.Str("mode"))
	req := h.owner.buildRequest(c, w, false)
	result, _ := h.owner.dispatcher.Submit(w, req)
	if result == chat.SubmitFull {
		c.Fail(409, "QUEUE_FULL", "会话排队过多，请稍后再发")
		return nil
	}
	rec := taskRecFor(h.owner.tasks.ListPending(w.ID), w.ID, s.ID, text)
	h.owner.PublishEvent(common.WebEvent{Type: common.EventSessionTasks, WorkerID: w.ID, SessionID: s.ID})
	c.Ok(rec)
	return nil
}

// status 该 worker 任务状态与最近一条任务。
func (h *TaskHandler) status(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	busy := h.owner.cancels.Busy(w.ID) || len(h.owner.dispatcher.RunningItems(w.ID)) > 0
	last := lastTask(h.owner.tasks.ListPending(w.ID), h.owner.tasks.ListRunning(w.ID))
	status := "idle"
	var taskID, lastJSON jsonx.Object
	if last != nil {
		status = last.Status
		taskID = jsonx.NewObject().Put("id", last.ID)
		lastJSON = taskRecJSON(last)
	}
	o := jsonx.NewObject()
	o.Put("workerId", w.ID)
	o.Put("busy", busy)
	o.Put("status", status)
	o.Put("taskId", taskID)
	o.Put("lastTask", lastJSON)
	c.Ok(o)
	return nil
}

// listTasks 该 worker 全部任务（pending + running）。
func (h *TaskHandler) listTasks(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	arr := jsonx.NewArray()
	for _, t := range h.owner.tasks.ListPending(w.ID) {
		arr.Add(taskRecJSON(t))
	}
	for _, t := range h.owner.tasks.ListRunning(w.ID) {
		arr.Add(taskRecJSON(t))
	}
	c.Ok(arr)
	return nil
}

// cancel 停止：带 sessionId 停该会话在飞任务；否则停整个 worker 的在飞任务。
func (h *TaskHandler) cancel(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.Str("sessionId", "session_id")
	if isBlank(sid) {
		h.owner.cancels.Cancel(w.ID)
		log.Info("收到停止请求 worker=" + w.ID)
		h.owner.PublishEvent(common.WebEvent{Type: common.EventStatus, WorkerID: w.ID})
	} else {
		// 校验会话存在，避免误停
		s, err := h.owner.sessions.FindByID(sid)
		if err != nil || s == nil {
			panic(common.ErrNotFound("会话不存在: " + sid))
		}
		h.owner.dispatcher.StopSession(w.ID, sid)
		log.Info("收到停止请求 worker=" + w.ID + " session=" + sid)
		h.owner.PublishEvent(common.WebEvent{Type: common.EventStatus, WorkerID: w.ID, SessionID: sid})
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventSessionTasks, WorkerID: w.ID, SessionID: sid})
	// 同步打断 agentloop 画布上在飞的那个 run，否则它会自己把整条图画完。
	// 爆炸半径必须和上面的取消标记同宽：带了 sessionId 就只停这一路会话。
	// 早期这里无条件 CancelByWorker(w.ID)，于是「停一个会话」会顺手打掉同 worker
	// 其他会话正在跑的 run（多会话并行时表现为另一路莫名其妙地 aborted）。
	// 画布手动 run 有自己的按 runID 停止入口（loop_handler stop），不靠这条广播。
	if h.owner.loopEngine != nil {
		if isBlank(sid) {
			h.owner.loopEngine.CancelByWorker(w.ID)
		} else {
			h.owner.loopEngine.CancelByKey(loopsvc.CancelKey(w.ID, sid))
		}
	}
	c.OkEmpty()
	return nil
}

// ------------------------------------------------------------ 助手

func taskRecJSON(t *daosvc.TaskRow) jsonx.Object {
	o := t.ToJSON()
	o.Put("task", t.UserText)
	o.Put("taskId", t.ID)
	return o
}

// taskRecFor 在 pending 列表中按 (worker,session,text) 匹配刚入队的任务，找不到则构造最小回显。
func taskRecFor(list []*daosvc.TaskRow, workerID, sessionID, text string) jsonx.Object {
	for _, t := range list {
		if t.WorkerID == workerID && t.SessionID == sessionID && t.UserText == text {
			return taskRecJSON(t)
		}
	}
	o := jsonx.NewObject()
	o.Put("workerId", workerID)
	o.Put("sessionId", sessionID)
	o.Put("task", text)
	o.Put("status", "queued")
	return o
}

// lastTask 取 pending/running 中 createdAt 最大的一条。
func lastTask(pending, running []*daosvc.TaskRow) *daosvc.TaskRow {
	var last *daosvc.TaskRow
	for _, t := range append(append([]*daosvc.TaskRow{}, pending...), running...) {
		if last == nil || t.CreatedAt > last.CreatedAt {
			last = t
		}
	}
	return last
}
