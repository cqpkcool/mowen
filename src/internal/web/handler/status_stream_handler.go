package handler

import (
	"time"

	"github.com/mowen/mowen-go/src/internal/bg"
	"github.com/mowen/mowen-go/src/internal/common"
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
	// force=true 就是为这一次：不能因为「版本没动」而复用上一条连接算出来的读数。
	h.pushSnapshotWith(sse, wid, h.owner.statusSnapshot(true))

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
			h.pushSnapshotWith(sse, wid, h.owner.statusSnapshot(false))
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
//
// 「结构一致」是靠**共用构造函数**实现的，不是靠两边各写一遍再对齐注释：这一份会覆盖前端已渲染的
// 列表，少一个键就等于把 REST 那一次问来的东西抹掉（回退按钮就是这么丢的）。
func (h *StatusStreamHandler) buildSessionTasksPayload(workerID, sessionID string) jsonx.Object {
	if workerID == "" || sessionID == "" || h.owner.tasks == nil {
		return nil
	}
	return jsonx.NewObject().Put("tasks", h.owner.sessionTaskRows(workerID, sessionID))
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

// pushSnapshotWith 推一帧 status：每个 worker 的运行/排队任务数与运行中的会话列表。
//
// 读数取自 WorkerHandler.statusSnapshot（按事件版本缓存），所以 N 个标签页收到同一个事件时
// 只有一遍查库 —— 这条流本来就是「现在的状态」，不是逐事件流水，同版本重算是纯浪费。
// wid 非空时只发该 worker 那几行（过滤在缓存之外做，缓存永远是全量）。
func (h *StatusStreamHandler) pushSnapshotWith(sse *services.Sse, wid string, rows jsonx.Array) {
	arr := jsonx.NewArray()
	for i := 0; i < rows.Size(); i++ {
		o := rows.Obj(i)
		if wid != "" && o.Str("id") != wid {
			continue
		}
		arr = append(arr, o)
	}
	root := jsonx.NewObject()
	root.Put("ts", time.Now().UnixMilli())
	root.Put("workers", arr)
	sse.Send("status", root)
}

// buildStatusRows 查一遍全部 worker 的状态读数。只经由 WorkerHandler.statusSnapshot 调用，
// 这样「一次事件一遍查库」才是结构上成立的，而不是靠每个调用点自觉。
func (h *WorkerHandler) buildStatusRows() jsonx.Array {
	arr := jsonx.NewArray()
	list, err := h.workers.List()
	if err != nil {
		return arr
	}
	for _, w := range list {
		run := h.dispatcher.RunningItems(w.ID)
		pend := h.dispatcher.PendingItems(w.ID)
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
		o.Put("busy", len(run) > 0 || h.bus.IsProducingAny(w.ID))
		// reviewing：该员工是否有进行中的评审跑次。仅当 busy 时才有意义（空闲员工不可能在审核），
		// 用于把「busy」细分为「生成中」vs「审核中」。
		reviewing := false
		if h.reviewerRuns != nil {
			if active, err := h.reviewerRuns.HasActiveRun(w.ID); err == nil {
				reviewing = active
			}
		}
		// 评审同步跑完时 reviewer_runs 仅有瞬时 running 行（创建与置 done 在同一次调用内原子完成），
		// 状态流在「运行中」窗口内收不到 reviewing=true；改看评审周期态（reviewing/revising）兜底，
		// 使「审核中…」在评审活跃期稳定出现（chatstatus_review_cycle S2）。
		if !reviewing && h.cycles != nil {
			if active, err := h.cycles.HasActiveCycle(w.ID); err == nil && active {
				reviewing = true
			}
		}
		o.Put("reviewing", reviewing)
		o.Put("running", len(run))
		o.Put("pending", len(pend))
		o.Put("runningSessions", sess)
		arr = append(arr, o)
	}
	return arr
}

// statusSnapshot 取当前事件版本下的全量 worker 状态读数，同版本只算一遍。
//
// force=true 供连接刚建立那一次用：那时可能一个事件都还没播过（版本仍是上一条连接的
// 那个数），复用缓存会把「刷新页面立刻看到真实状态」这条既有契约弄丢
// （见 stream 里初始快照那段注释）。
//
// 缓存以总线版本为键，所以它天然跟着变更走；总线为 nil（单测里的隔离 handler）时
// Version() 恒为 0，此时每次重算 —— 与加缓存前的行为逐字一致。
//
// 「这个版本算过了没有」用 statusRows != nil 判，不另设 bool：buildStatusRows 连空表都返回
// 非 nil 的空数组（jsonx.Array{}），所以 nil 唯一的意思就是「一次都还没算」。
// 那是一条会被改坏的不变量（哪天 error 分支改成 return nil，缓存就在第一次空读数之后
// 永久吐 nil），所以它有用例钉着，而不是靠这里的一句话。
func (h *WorkerHandler) statusSnapshot(force bool) jsonx.Array {
	if h.events == nil {
		// 没有总线就没有版本可依据：Version() 会恒为 0，于是「版本没变」永远成立，
		// 缓存就变成「第一次算完再也不更新」。这里显式每次重算，回到加缓存前的行为。
		return h.buildStatusRows()
	}
	v := h.events.Version()
	h.statusMu.Lock()
	defer h.statusMu.Unlock()
	if !force && h.statusRows != nil && h.statusVer == v {
		return h.statusRows
	}
	rows := h.buildStatusRows()
	h.statusRows = rows
	h.statusVer = v
	return rows
}
