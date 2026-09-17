package handler

import (
	"time"

	"github.com/mowen/mowen-go/src/internal/bg"
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// StatusStreamHandler 全局任务状态监控流（SSE）。
//
// 作为 worker 状态圆点 / chatStatus / 委员会面板 / 后台任务面板的唯一事件推送源：
//   - 连接即推初始快照（消除刷新后状态竞态 / 闪烁）
//   - 之后订阅 WebEventBus，只在相关数据变化时才推送，不再定时轮询数据库
//   - 对 reviewers / reviewer-runs / session-tasks / background-tasks 四类数据变更，
//     服务端直接在 SSE 事件体里附带最新数据，前端收到后无需再发 GET 请求
//   - keepalive 注释帧兜底连接活性
//
// 对应需求：把前端定时轮询（reviewers / reviewer-runs / session-tasks / background-tasks）
// 改成服务端事件驱动，仅切换 worker 时前端主动刷新一次。
type StatusStreamHandler struct {
	owner *WorkerHandler
}

func NewStatusStreamHandler(owner *WorkerHandler) *StatusStreamHandler {
	return &StatusStreamHandler{owner: owner}
}

func (h *StatusStreamHandler) register(r *services.Router) {
	for _, p := range PREFIXES {
		r.Get(p+"/status-stream", h.stream)
	}
}

// stream 阻塞持有 SSE 连接，按事件推送。
func (h *StatusStreamHandler) stream(c *services.Ctx) error {
	sse, err := services.OpenSse(c)
	if err != nil {
		c.Fail(500, common.CodeInternal, "无法开启状态 SSE 流: "+err.Error())
		return nil
	}
	ctx := c.R.Context()
	// 可选过滤：?workerId=xxx 时只处理该 worker 的事件（其余 worker 的事件不再触发重推）。
	wid := c.Q("workerId")

	// 订阅内部事件总线：由数据变更点发布事件，本连接即时转发给浏览器。
	var sub *common.WebEventSub
	if h.owner.events != nil {
		sub = h.owner.events.Subscribe()
		defer h.owner.events.Unsubscribe(sub)
	}

	// 初始快照立即推送：刷新页面后第一时间拿到真实状态，不依赖内容流 reset 帧的到达时机。
	if list0, err0 := h.owner.workers.List(); err0 == nil {
		h.pushSnapshotWith(sse, wid, list0)
	}

	keep := time.NewTicker(5 * time.Second)
	defer keep.Stop()

	for {
		select {
		case <-ctx.Done(): // 客户端断开（关页面 / 切 worker 由前端主动 abort）
			return nil
		case <-keep.C:
			sse.Comment("keepalive")
		case ev, ok := <-sub.Ch:
			if !ok {
				return nil
			}
			if !h.eventMatches(ev, wid) {
				continue
			}
			// 任何数据变更都意味着状态可能变化，先推最新的 status 快照；
			// 再对非 status 事件推一个同名数据事件，告诉前端该刷新哪块面板。
			if list, lerr := h.owner.workers.List(); lerr == nil {
				h.pushSnapshotWith(sse, wid, list)
			}
			if ev.Type != common.EventStatus {
				// 服务端把对应数据一并推过去，前端可直接刷新 UI，不必再发 GET。
				h.attachPayload(&ev)
				h.pushDataEvent(sse, ev)
			}
			if sse.Broken() {
				return nil
			}
		}
	}
}

// eventMatches 判断某事件是否与当前连接的关注范围匹配。
func (h *StatusStreamHandler) eventMatches(ev common.WebEvent, wid string) bool {
	if wid == "" {
		return true // 未过滤：全局连接接收所有事件
	}
	if ev.WorkerID == "" {
		// 事件未绑定具体 worker（如后台任务目前只带 sessionId）：保守放行，由前端自行过滤。
		return true
	}
	return ev.WorkerID == wid
}

// attachPayload 根据事件类型把最新数据组装进事件体。
// 若对应 DAO 未注入或查询失败，Payload 保持为空，前端回退到 GET 拉取。
func (h *StatusStreamHandler) attachPayload(ev *common.WebEvent) {
	switch ev.Type {
	case common.EventReviewers, common.EventReviewerRuns:
		// 评审员 / 跑次任意一方变化时，都把「委员列表 + 跑次视图」整体推给前端，
		// 避免前端为对齐状态再发两次 GET。
		if p := h.buildCommitteePayload(ev.WorkerID); p != nil && !p.IsEmpty() {
			ev.Payload = p
		}
	case common.EventSessionTasks:
		if ev.SessionID != "" {
			if p := h.buildSessionTasksPayload(ev.WorkerID, ev.SessionID); p != nil && !p.IsEmpty() {
				ev.Payload = p
			}
		}
	case common.EventBackgroundTasks:
		if p := h.buildBackgroundTasksPayload(); p != nil {
			ev.Payload = p
		}
	}
}

// pushDataEvent 把非 status 事件透传给前端；若事件已携带 Payload，则一并下发。
func (h *StatusStreamHandler) pushDataEvent(sse *services.Sse, ev common.WebEvent) {
	o := jsonx.NewObject()
	o.Put("type", string(ev.Type))
	o.Put("workerId", ev.WorkerID)
	if ev.SessionID != "" {
		o.Put("sessionId", ev.SessionID)
	}
	if ev.Payload != nil && len(ev.Payload) > 0 {
		o.Put("payload", ev.Payload)
	}
	o.Put("ts", time.Now().UnixMilli())
	sse.Send(string(ev.Type), o)
}

// buildCommitteePayload 构造委员会面板所需的「评审员列表 + 跑次视图」。
// 返回 nil 表示无法组装（如 DAO 未注入）。
func (h *StatusStreamHandler) buildCommitteePayload(workerID string) jsonx.Object {
	if workerID == "" || h.owner.ReviewerDao() == nil || h.owner.reviewerRuns == nil || h.owner.reviewerDecisions == nil {
		return nil
	}
	revs, err := h.owner.ReviewerDao().ListByWorker(workerID)
	if err != nil {
		return nil
	}
	runs, err := h.owner.reviewerRuns.ListByWorker(workerID)
	if err != nil {
		return nil
	}
	decs, err := h.owner.reviewerDecisions.ListByWorker(workerID)
	if err != nil {
		return nil
	}

	arrR := jsonx.NewArray()
	var currentTaskID string
	var currentStarted int64 = -1
	for _, r := range runs {
		rootID := h.rootTaskIDOf(r.TaskID)
		o := r.ToJSON()
		o.Put("rootTaskId", rootID)
		arrR.Add(o)
		if r.StartedAt > currentStarted {
			currentStarted = r.StartedAt
			currentTaskID = rootID
		}
	}
	arrD := jsonx.NewArray()
	for _, d := range decs {
		arrD.Add(d.ToJSON())
	}
	arrRevs := jsonx.NewArray()
	for _, r := range revs {
		arrRevs.Add(r.ToJSON())
	}

	runsView := jsonx.NewObject().
		Put("runs", arrR).
		Put("decisions", arrD).
		Put("currentTaskId", currentTaskID)

	return jsonx.NewObject().
		Put("reviewers", arrRevs).
		Put("runsView", runsView)
}

// buildSessionTasksPayload 构造某会话的任务列表（与 GET /session-tasks 返回结构一致）。
func (h *StatusStreamHandler) buildSessionTasksPayload(workerID, sessionID string) jsonx.Object {
	if workerID == "" || sessionID == "" || h.owner.tasks == nil {
		return nil
	}
	arr := jsonx.NewArray()
	// 与 GET /session-tasks 保持一致：带上 hasOutput，供前端发送前只清「空壳任务」。
	withOutput := h.owner.tasks.TaskIDsWithOutput(sessionID)
	for _, t := range h.owner.tasks.ListBySession(workerID, sessionID) {
		obj := t.ToJSON()
		obj.Put("hasOutput", withOutput[t.ID])
		if h.owner.cycles != nil {
			if cycle, err := h.owner.cycles.FindByTask(t.ID); err == nil && cycle != nil {
				obj.Put("reviewCycleStatus", cycle.Status)
				obj.Put("reviewCycleRound", cycle.Round)
			}
		}
		// failed 任务附带失败详情（与 GET /session-tasks 保持一致），SSE 推送的任务列表同样可点「失败」展开。
		attachFailReason(h.owner.loopRuns, obj, t.ID, t.Status)
		arr.Add(obj)
	}
	return jsonx.NewObject().Put("tasks", arr)
}

// buildBackgroundTasksPayload 构造后台任务列表（与 GET /background-tasks 返回结构一致）。
func (h *StatusStreamHandler) buildBackgroundTasksPayload() jsonx.Object {
	store := bg.Instance()
	if store == nil {
		return jsonx.NewObject().Put("tasks", jsonx.NewArray())
	}
	tasks := store.List("")
	arr := make(jsonx.Array, 0, len(tasks))
	for _, t := range tasks {
		arr = append(arr, taskToObj(t))
	}
	return jsonx.NewObject().Put("tasks", arr)
}

// rootTaskIDOf 解析某任务所在链的根任务 id。
func (h *StatusStreamHandler) rootTaskIDOf(taskID string) string {
	if taskID == "" || h.owner == nil || h.owner.tasks == nil {
		return taskID
	}
	if root := h.owner.tasks.RootTaskID(taskID); root != "" {
		return root
	}
	return taskID
}

// pushSnapshotWith 推一帧 status：每个 worker 的运行/排队任务数与运行中的会话列表（复用已查询的列表）。
func (h *StatusStreamHandler) pushSnapshotWith(sse *services.Sse, wid string, list []*daosvc.Worker) {
	arr := jsonx.NewArray()
	for _, w := range list {
		if wid != "" && w.ID != wid {
			continue
		}
		run := h.owner.dispatcher.RunningItems(w.ID)
		pend := h.owner.dispatcher.PendingItems(w.ID)
		sess := jsonx.NewArray()
		seen := map[string]bool{}
		for _, it := range run {
			if it.SessionID != "" && !seen[it.SessionID] {
				seen[it.SessionID] = true
				sess.Add(it.SessionID)
			}
		}
		o := jsonx.NewObject()
		o.Put("id", w.ID)
		// P0-3：busy 纳入 producing 态——评审阶段任务已 done 但仍在 producing 窗口内，
		// RunningItems 为空，须用 IsProducingAny 补判，否则误报「空闲」（审计 R-3）。
		o.Put("busy", len(run) > 0 || h.owner.bus.IsProducingAny(w.ID))
		// reviewing：该员工是否有进行中的评审跑次。仅当 busy 时才有意义（空闲员工不可能在审核），
		// 用于把「busy」细分为「生成中」vs「审核中」。
		reviewing := false
		if h.owner.reviewerRuns != nil {
			if active, err := h.owner.reviewerRuns.HasActiveRun(w.ID); err == nil {
				reviewing = active
			}
		}
		// 评审同步跑完时 reviewer_runs 仅有瞬时 running 行（创建与置 done 在同一次调用内原子完成），
		// 状态流在「运行中」窗口内收不到 reviewing=true；改看评审周期态（reviewing/revising）兜底，
		// 使「审核中…」在评审活跃期稳定出现（chatstatus_review_cycle S2）。
		if !reviewing && h.owner.cycles != nil {
			if active, err := h.owner.cycles.HasActiveCycle(w.ID); err == nil && active {
				reviewing = true
			}
		}
		o.Put("reviewing", reviewing)
		o.Put("running", len(run))
		o.Put("pending", len(pend))
		o.Put("runningSessions", sess)
		arr.Add(o)
	}
	root := jsonx.NewObject()
	root.Put("ts", time.Now().UnixMilli())
	root.Put("workers", arr)
	sse.Send("status", root)
}
