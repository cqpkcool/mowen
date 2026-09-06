package handler

import (
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	reviewsvc "github.com/mowen/mowen-go/src/internal/review/services"
	revdao "github.com/mowen/mowen-go/src/internal/reviewer/dao"
	revmodel "github.com/mowen/mowen-go/src/internal/reviewer/model"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// WORKER_REVIEW_PREFIX 无工作室化后的评审路由前缀（需求第十一节）：
// 评审员直接归属员工，全部评审接口按 :workerId 寻址，不再有「工作室」这一层。
var WORKER_REVIEW_PREFIX = "/api/ai/workers"

// ReviewHandler 评审委员会 HTTP 层入口。
//
// 仅做参数解析与响应包络；全部编排逻辑委托 IStudioService（impl）。
// 评审员是「嵌 agent loop、串行阶段式推进」模型的一环，由引擎钩子在 worker 完成任务后自动投递。
//
// 【无工作室化】本 handler 不再暴露任何工作室 CRUD（创建/编辑/删除/状态）与遗留 personas 接口，
// 只保留「按员工寻址」的评审员 CRUD、自动生成、委员会面板与评审记录清理。
type ReviewHandler struct {
	svc               reviewsvc.IReviewService
	owner             *WorkerHandler
	reviewers         revdao.ReviewerDao
	reviewerRuns      revdao.ReviewerRunDao
	reviewerDecisions revdao.ReviewerDecisionDao
	reviewerMessages  revdao.ReviewerMessageDao
}

// NewReviewHandler 构造。reviewers / reviewerRuns / reviewerDecisions / reviewerMessages 为评审员独立数据层
// （深抽：src/internal/reviewer），委员会「委员」与「历史」面板依赖它们。
func NewReviewHandler(svc reviewsvc.IReviewService, owner *WorkerHandler,
	reviewers revdao.ReviewerDao, reviewerRuns revdao.ReviewerRunDao,
	reviewerDecisions revdao.ReviewerDecisionDao, reviewerMessages revdao.ReviewerMessageDao) *ReviewHandler {
	return &ReviewHandler{svc: svc, owner: owner, reviewers: reviewers, reviewerRuns: reviewerRuns,
		reviewerDecisions: reviewerDecisions, reviewerMessages: reviewerMessages}
}

// Register 编排注册路由。
//
// 嵌套参数路由（如 :id/personas/:pid、:id/committee）与 :id 本身段数不同，
// 路由按段数精确匹配，不会互相捕获。
func (h *ReviewHandler) Register(r *services.Router) {
	p := WORKER_REVIEW_PREFIX

	// 评审员 CRUD（按员工寻址：/api/ai/workers/:workerId/reviewers）。
	r.Get(p+"/:workerId/reviewers", h.listReviewers)
	r.Post(p+"/:workerId/reviewers", h.addReviewer)
	r.Put(p+"/:workerId/reviewers/:rid", h.updateReviewer)
	r.Delete(p+"/:workerId/reviewers/:rid", h.removeReviewer)
	// 启停单个评审员（前端「停用 / 启用」按钮）。段数与上面 :rid 路由相同（4 段），
	// 但方法 + 末段不同（POST toggle vs PUT/DELETE），路由按「方法 + 路径」精确匹配，不冲突。
	r.Post(p+"/:workerId/reviewers/:rid/toggle", h.toggleReviewer)
	// 评审员批量操作：清空（删除本员工名下全部评审员）+ 自动生成（LLM function calling 推荐）。
	// 路径段数与上面 :rid 子路由不同（前者 3 段、后者 4 段），按段数精确匹配不会冲突。
	r.Delete(p+"/:workerId/reviewers", h.clearReviewers)
	r.Post(p+"/:workerId/reviewers/auto-generate", h.autoGenerateReviewers)

	// 委员会面板 + 评审记录（历史 / 诊断记录）。
	r.Get(p+"/:workerId/committee", h.committeeByWorker)
	r.Post(p+"/:workerId/trigger", h.trigger)
	// 委员会「历史」面板数据：本员工的评审跑次 + 决策明细（独立存储）。
	r.Get(p+"/:workerId/reviewer-runs", h.reviewerRunsView)
	// 委员会「历史」单跑次明细：模型构建参数 + 消息时间线 + 决策卡（段数与上面列表路由不同，按段数精确匹配）。
	r.Get(p+"/:workerId/reviewer-runs/:runId", h.reviewerRunDetail)
	// 全屏「历史评审记录」时间线：按 root task 聚合每轮（用户消息 + worker 产出 + 各评审员评语）。
	r.Get(p+"/:workerId/review-history", h.reviewHistory)
	// 委员会「诊断记录」tab 一键清空：清空本员工全部评审周期（按段数与上面的 :cid 子路由区分）。
	r.Delete(p+"/:workerId/cycles", h.clearCycles)
	r.Delete(p+"/:workerId/cycles/:cid", h.removeCycle)
	// 委员会「历史」tab 一键清空：清空本员工全部评审跑次 + 决策明细。
	r.Delete(p+"/:workerId/reviewer-runs", h.clearReviewerRuns)
}

// ---------------------------------------------------------- 评审员 CRUD（深抽：独立实体）

// listReviewers 列出本员工的评审员（直接按 reviewers.worker_id 查，按 order_no 升序）。
func (h *ReviewHandler) listReviewers(c *services.Ctx) error {
	list, err := h.reviewers.ListByWorker(c.Param("workerId"))
	if err != nil {
		rethrow(err, "列出评审员失败")
	}
	arr := jsonx.NewArray()
	for _, r := range list {
		arr.Add(r.ToJSON())
	}
	c.Ok(arr)
	return nil
}

// addReviewer 在本员工名下创建评审员，排序缺省取当前人数 +1。
//
// maxRevisions 为「最大评审次数」（需求 11.2）：该评审员对一次提交最多可让员工续改几轮，
// 期间任意一轮 PASS 即结束该评审员的评审。留空 / 0 / 负数一律按默认 3（由 EffectiveMaxRevisions 兜底）。
func (h *ReviewHandler) addReviewer(c *services.Ctx) error {
	workerID := c.Param("workerId")
	b := c.Body()
	name := c.Require("name", "name")
	role := c.Str("role")
	systemPrompt := c.Str("systemPrompt", "system_prompt")
	modelConfig := jsonField(b, "modelConfig", "model_config")
	toolConfig := jsonField(b, "toolConfig", "tool_config")
	workingDir := c.Str("workingDir", "working_dir")
	enabled := true
	if v := b.Get("enabled"); v != nil {
		enabled = toBool(v)
	}
	// 排序：缺省取本员工现有评审员数 +1。
	orderNo := c.Num("orderNo", 0)
	if orderNo == 0 {
		if list, e := h.reviewers.ListByWorker(workerID); e == nil {
			orderNo = len(list) + 1
		} else {
			orderNo = 1
		}
	}
	r := &revmodel.Reviewer{
		WorkerID:     workerID,
		Name:         name,
		Role:         role,
		SystemPrompt: systemPrompt,
		ModelConfig:  modelConfig,
		ToolConfig:   toolConfig,
		WorkingDir:   workingDir,
		Enabled:      enabled,
		OrderNo:      orderNo,
		MaxRevisions: c.Num("maxRevisions", 0), // 0 → 落库前由 EffectiveMaxRevisions 归一为 3
	}
	created, err := h.reviewers.Create(r)
	if err != nil {
		rethrow(err, "创建评审员失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReviewers, WorkerID: workerID})
	c.Ok(created.ToJSON())
	return nil
}

// updateReviewer 局部更新评审员（含 orderNo / enabled / maxRevisions）。
func (h *ReviewHandler) updateReviewer(c *services.Ctx) error {
	rid := c.Param("rid")
	existing, err := h.reviewers.FindByID(rid)
	if err != nil {
		rethrow(err, "查询评审员失败")
	}
	if existing == nil {
		panic(common.ErrNotFound("评审员不存在: " + rid))
	}
	b := c.Body()
	if b.Has("name") {
		existing.Name = c.Str("name")
	}
	if has(b, "role") {
		existing.Role = c.Str("role")
	}
	if has(b, "systemPrompt", "system_prompt") {
		existing.SystemPrompt = c.Str("systemPrompt", "system_prompt")
	}
	if has(b, "modelConfig", "model_config") {
		existing.ModelConfig = jsonField(b, "modelConfig", "model_config")
	}
	if has(b, "toolConfig", "tool_config") {
		existing.ToolConfig = jsonField(b, "toolConfig", "tool_config")
	}
	if has(b, "workingDir", "working_dir") {
		existing.WorkingDir = c.Str("workingDir", "working_dir")
	}
	if v := b.Get("enabled"); v != nil {
		existing.Enabled = toBool(v)
	}
	if b.Has("orderNo") {
		existing.OrderNo = c.Num("orderNo", 0)
	}
	if b.Has("maxRevisions") || b.Has("max_revisions") {
		existing.MaxRevisions = c.Num("maxRevisions", 0) // 0 → 归一为默认 3
	}
	updated, err := h.reviewers.Update(existing)
	if err != nil {
		rethrow(err, "更新评审员失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReviewers, WorkerID: existing.WorkerID})
	c.Ok(updated.ToJSON())
	return nil
}

// toggleReviewer 启停单个评审员（委员会面板「停用 / 启用」按钮）。
//
// 【坑·已修】这条路由原先**根本没有注册** —— 前端 cmToggleReviewer 一直调
// POST /workers/:workerId/reviewers/:rid/toggle，服务端按未注册路径 404，
// 按钮点了毫无反应（静默失效，只在 e2e 断言 chip 变化时才暴露）。
// 评审员的 enabled 存在 reviewers 本体上（ListByWorker 直接读该列），故翻转该字段即可。
func (h *ReviewHandler) toggleReviewer(c *services.Ctx) error {
	rid := c.Param("rid")
	existing, err := h.reviewers.FindByID(rid)
	if err != nil {
		rethrow(err, "查询评审员失败")
	}
	if existing == nil {
		panic(common.ErrNotFound("评审员不存在: " + rid))
	}
	// 显式传 enabled 则以请求值为准；否则取反（兼容直接调 toggle 的老用法）。
	if v := c.Body().Get("enabled"); v != nil {
		existing.Enabled = toBool(v)
	} else {
		existing.Enabled = !existing.Enabled
	}
	updated, err := h.reviewers.Update(existing)
	if err != nil {
		rethrow(err, "启停评审员失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReviewers, WorkerID: existing.WorkerID})
	c.Ok(updated.ToJSON())
	return nil
}

// removeReviewer 删除评审员（级联删归属/跑次/决策）。
func (h *ReviewHandler) removeReviewer(c *services.Ctx) error {
	workerID := c.Param("workerId")
	if err := h.reviewers.Delete(c.Param("rid")); err != nil {
		rethrow(err, "删除评审员失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReviewers, WorkerID: workerID})
	c.OkEmpty()
	return nil
}

// rootTaskIDOf 解析某任务所在链的根任务 id（用于「按当前最新任务」聚合 / 过滤评审跑次）。
// owner 未注入、任务不存在或 root_task_id 为空时，安全回退到 taskID 自身（与 TaskStore.RootTaskID 行为一致）。
func (h *ReviewHandler) rootTaskIDOf(taskID string) string {
	if taskID == "" || h.owner == nil || h.owner.Tasks() == nil {
		return taskID
	}
	return h.owner.Tasks().RootTaskID(taskID)
}

// reviewerRunsView 委员会「历史」面板：本员工的评审跑次 + 决策明细。
//
// 额外回传 rootTaskId（每条跑次归属的根任务）与 currentTaskId（最近一次跑次归属的根任务），
// 供前端内联审批记录按「当前最新任务」过滤展示，历史全部仍由全屏时间线呈现。
func (h *ReviewHandler) reviewerRunsView(c *services.Ctx) error {
	workerID := c.Param("workerId")
	runs, err := h.reviewerRuns.ListByWorker(workerID)
	if err != nil {
		rethrow(err, "列出评审跑次失败")
	}
	decs, err := h.reviewerDecisions.ListByWorker(workerID)
	if err != nil {
		rethrow(err, "列出评审决策失败")
	}
	// 每条跑次补 rootTaskId；「当前最新任务」= 最近一次跑次（startedAt 最大）归属的根任务。
	// 用 -1 作为哨兵，保证即使全部跑次 startedAt=0，首个跑次也能正确落定为 currentTaskId。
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
	c.Ok(jsonx.NewObject().Put("runs", arrR).Put("decisions", arrD).Put("currentTaskId", currentTaskID))
	return nil
}

// reviewerRunDetail 委员会「历史」单跑次明细：模型构建参数 + 消息时间线 + 决策卡。
//
// 返回体便于前端复用 worker 的 rt-/tl- 样式弹窗：
//   - run.modelConfig 经 MaskModelConfigJSON 脱敏（apiKey 掩码），符合出口脱敏红线；
//   - run.toolSpecs 为本跑次实际下发给模型的工具规格 JSON 数组；
//   - run.tokenUsage 为本跑次累计 token 用量；
//   - messages 为本跑次独立对话流（reviewer_messages，不混入 worker message）；
//   - decision 为最终裁决（无则空对象）。
func (h *ReviewHandler) reviewerRunDetail(c *services.Ctx) error {
	workerID := c.Param("workerId")
	runID := c.Param("runId")
	run, err := h.reviewerRuns.FindByID(runID)
	if err != nil {
		rethrow(err, "查询评审跑次失败")
	}
	if run == nil {
		panic(common.ErrNotFound("评审跑次不存在: " + runID))
	}
	// 归属校验：优先按 worker_id（新数据），旧数据回退 studio→worker 由调用方保证；
	// run.WorkerID 为空说明是迁移前遗留行，此时不做越权拦截（历史数据本就属同一员工）。
	if run.WorkerID != "" && run.WorkerID != workerID {
		panic(common.ErrNotFound("评审跑次不属于该员工: " + runID))
	}
	msgs, err := h.reviewerMessages.ListByRun(runID)
	if err != nil {
		rethrow(err, "查询评审消息失败")
	}
	dec, err := h.reviewerDecisions.FindByRun(runID)
	if err != nil {
		rethrow(err, "查询评审决策失败")
	}
	reviewerName, reviewerRole := "", ""
	if r, e := h.reviewers.FindByID(run.ReviewerID); e == nil && r != nil {
		reviewerName, reviewerRole = r.Name, r.Role
	}

	// 拉取被评审的任务（原始提交 / 修订子任务），用于详情页展示「评审对象」。
	taskObj := jsonx.NewObject()
	if run.TaskID != "" && h.owner != nil && h.owner.Tasks() != nil {
		if t, e := h.owner.Tasks().FindByID(run.TaskID); e == nil && t != nil {
			taskObj = t.ToJSON()
		}
	}

	// 脱敏模型配置（apiKey 掩码 + apiKeySet 标志），符合安全红线。
	mcObj := jsonx.ParseObject(run.ModelConfigJSON)
	maskedMC := config.MaskModelConfigJSON(mcObj)

	tuObj := jsonx.ParseObject(run.TokenUsageJSON)
	if tuObj == nil {
		tuObj = jsonx.NewObject()
	}

	runObj := jsonx.NewObject().
		Put("id", run.ID).
		Put("workerId", run.WorkerID).
		Put("reviewerId", run.ReviewerID).
		Put("sessionId", run.SessionID).
		Put("taskId", run.TaskID).
		Put("cycleId", run.CycleID).
		Put("round", run.Round).
		Put("status", run.Status).
		Put("startedAt", run.StartedAt).
		Put("endedAt", run.EndedAt).
		Put("modelConfig", maskedMC).
		Put("toolSpecs", run.ToolSpecsJSON).
		Put("tokenUsage", tuObj).
		Put("requestUrl", run.RequestURL)

	msgArr := jsonx.NewArray()
	for _, m := range msgs {
		msgArr.Add(jsonx.NewObject().
			Put("id", m.ID).
			Put("runId", m.RunID).
			Put("reviewerId", m.ReviewerID).
			Put("role", m.Role).
			Put("content", m.Content).
			Put("reasoning", m.Reasoning).
			Put("toolCalls", jsonx.ParseArray(m.ToolCalls)).
			Put("seq", m.Seq).
			Put("createdAt", m.CreatedAt))
	}

	decObj := jsonx.NewObject()
	if dec != nil {
		decObj = dec.ToJSON()
	}

	c.Ok(jsonx.NewObject().
		Put("run", runObj).
		Put("reviewer", jsonx.NewObject().Put("id", run.ReviewerID).Put("name", reviewerName).Put("role", reviewerRole)).
		Put("task", taskObj).
		Put("messages", msgArr).
		Put("decision", decObj))
	return nil
}

// reviewHistory 全屏「历史评审记录」时间线：按 root task 聚合每一轮（用户消息 + worker 产出 + 各评审员评语）。
//
// 一个 root task 即用户的一次提交（一轮）；其整条任务链（含评审反馈衍生的修订子任务）作为该轮的全部上下文。
// 取链上所有 assistant 回复作为 worker 产出，取链上各评审跑次的决策（reviewer_decisions）作为评审员评语。
// 仅含「被评审过」的轮次（存在 reviewer_runs），即完整的评审历史，而非只看最新一条。
func (h *ReviewHandler) reviewHistory(c *services.Ctx) error {
	workerID := c.Param("workerId")
	runs, err := h.reviewerRuns.ListByWorker(workerID)
	if err != nil {
		rethrow(err, "查询评审跑次失败")
	}
	decs, err := h.reviewerDecisions.ListByWorker(workerID)
	if err != nil {
		rethrow(err, "查询评审决策失败")
	}
	// 评审员 id → 名称/角色（用于回填评语卡片的评审员身份）
	revMap := map[string]revmodel.Reviewer{}
	if list, e := h.reviewers.ListByWorker(workerID); e == nil {
		for _, r := range list {
			revMap[r.ID] = *r
		}
	}
	// runID → 决策（决策与跑次 1:1，按 run_id 关联）
	decByRun := map[string]*revmodel.ReviewerDecision{}
	for _, d := range decs {
		decByRun[d.RunID] = d
	}

	// 以跑次驱动聚合：有跑次 = 该轮存在评审记录 = 进入历史。
	type roundEntry struct {
		rootTaskID string
		sessionID  string
		seq        int
		createdAt  int64
		userMsg    string
		workerOut  string
		reviewers  []jsonx.Object
	}
	roots := map[string]*roundEntry{}
	rootOrder := []string{}
	for _, run := range runs {
		rootID := h.rootTaskIDOf(run.TaskID)
		entry, ok := roots[rootID]
		if !ok {
			entry = &roundEntry{rootTaskID: rootID}
			roots[rootID] = entry
			rootOrder = append(rootOrder, rootID)
		}
		// 补充 root task 元信息（用户消息 / session / 时间）只取一次
		if entry.userMsg == "" || entry.sessionID == "" {
			if t, e := h.owner.Tasks().FindByID(rootID); e == nil && t != nil {
				entry.sessionID = t.SessionID
				entry.seq = t.Seq
				entry.createdAt = t.CreatedAt
				if t.UserText != "" {
					entry.userMsg = t.UserText
				}
			}
		}
		revName, revRole := "", ""
		if r, ok := revMap[run.ReviewerID]; ok {
			revName, revRole = r.Name, r.Role
		}
		decision, comments := "", ""
		var evidence jsonx.Array
		if d, ok := decByRun[run.ID]; ok && d != nil {
			decision = d.Decision
			comments = d.Comments
			evidence = d.EvidenceArray()
		}
		entry.reviewers = append(entry.reviewers, jsonx.NewObject().
			Put("reviewerId", run.ReviewerID).
			Put("reviewerName", revName).
			Put("reviewerRole", revRole).
			Put("decision", decision).
			Put("comments", comments).
			Put("evidence", evidence).
			Put("round", run.Round).
			Put("runId", run.ID).
			Put("createdAt", run.StartedAt))
	}

	// 取每轮的 worker 产出（链上 assistant 回复）
	for _, rootID := range rootOrder {
		entry := roots[rootID]
		if entry.sessionID == "" || h.owner == nil || h.owner.Conversations() == nil {
			continue
		}
		chain := h.owner.Tasks().ListChain(rootID)
		if len(chain) == 0 {
			chain = []string{rootID}
		}
		msgs, e := h.owner.Conversations().ListChatLogByTasks(entry.sessionID, chain)
		if e != nil {
			continue
		}
		var parts []string
		for _, m := range msgs {
			if m.Role == "assistant" && strings.TrimSpace(m.Content) != "" {
				parts = append(parts, m.Content)
			}
		}
		entry.workerOut = strings.Join(parts, "\n\n")
	}

	// 组装返回：rootOrder 为 started_at 升序，反转使最新一轮在最上。
	arr := jsonx.NewArray()
	for i := len(rootOrder) - 1; i >= 0; i-- {
		entry := roots[rootOrder[i]]
		revArr := jsonx.NewArray()
		for _, r := range entry.reviewers {
			revArr.Add(r)
		}
		arr.Add(jsonx.NewObject().
			Put("rootTaskId", entry.rootTaskID).
			Put("seq", entry.seq).
			Put("createdAt", entry.createdAt).
			Put("userMessage", entry.userMsg).
			Put("workerOutput", entry.workerOut).
			Put("reviewers", revArr))
	}
	c.Ok(jsonx.NewObject().Put("rounds", arr))
	return nil
}

// ---------------------------------------------------------- 委员会 + 手动触发

// trigger 手动触发一次评审（按员工寻址）。
// workerId 既可从路径取，也允许 body/query 覆盖（前端通常只传路径）。
func (h *ReviewHandler) trigger(c *services.Ctx) error {
	workerID := c.Param("workerId")
	if v := c.Str("workerId", "worker_id"); v != "" {
		workerID = v
	}
	taskID := c.Str("taskId", "task_id")
	sessionID := c.Str("sessionId", "session_id")
	if err := h.svc.ManualTriggerByWorker(workerID, taskID, sessionID); err != nil {
		rethrow(err, "手动触发评审失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReviewerRuns, WorkerID: workerID})
	c.OkEmpty()
	return nil
}

// removeCycle 删除评审周期。
//   - 缺省（无 query ?round=N）：整周期级删除，级联删其全部裁决与产物。
//   - 带 query ?round=N：精准删除指定 round 的裁决；
//     若该周期删后无任何 round 残留，DAO 层会级联删周期本身；否则把 cycle.round 回退到 MAX(verdict.round)。
func (h *ReviewHandler) removeCycle(c *services.Ctx) error {
	wid := c.Param("workerId")
	cid := c.Param("cid")
	roundStr := c.Q("round")
	if roundStr != "" {
		round, perr := strconv.Atoi(roundStr)
		if perr != nil || round <= 0 {
			rethrow(common.ErrBadRequest("round 必须是 >= 1 的整数: "+roundStr), "删除评审轮次失败")
		}
		if err := h.svc.DeleteRoundByWorker(wid, cid, round); err != nil {
			rethrow(err, "删除评审轮次失败")
		}
	} else {
		if err := h.svc.DeleteCycleByWorker(wid, cid); err != nil {
			rethrow(err, "删除评审周期失败")
		}
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReviewerRuns, WorkerID: wid})
	c.OkEmpty()
	return nil
}

// clearCycles 一键清空某员工的全部评审周期（委员会「诊断记录」tab 的「清空」按钮）。
func (h *ReviewHandler) clearCycles(c *services.Ctx) error {
	workerID := c.Param("workerId")
	if err := h.svc.DeleteAllCyclesByWorker(workerID); err != nil {
		rethrow(err, "清空评审周期失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReviewerRuns, WorkerID: workerID})
	c.OkEmpty()
	return nil
}

// clearReviewerRuns 一键清空某员工的评审跑次与决策明细（委员会「历史」tab 的「清空」按钮）。
func (h *ReviewHandler) clearReviewerRuns(c *services.Ctx) error {
	workerID := c.Param("workerId")
	if err := h.svc.ClearReviewerRuns(workerID); err != nil {
		rethrow(err, "清空评审历史失败")
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventReviewerRuns, WorkerID: workerID})
	c.OkEmpty()
	return nil
}

// committeeByWorker 按员工取委员会面板（无评审记录时返回仅带 executorWorkerId 的空态）。
func (h *ReviewHandler) committeeByWorker(c *services.Ctx) error {
	view, err := h.svc.CommitteeByWorker(c.Param("workerId"))
	if err != nil {
		rethrow(err, "加载委员会面板失败")
	}
	if view == nil {
		c.Ok(jsonx.NewObject())
		return nil
	}
	c.Ok(view.ToJSON())
	return nil
}
