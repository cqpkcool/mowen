package handler

import (
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/compression"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"unicode/utf8"
)

// WorkerQueryHandler worker 数据查询路由（非聊天）：消息、历史、清空、调用追踪、待办、上下文用量。
// 对应 Java com.mowen.chatroom.web.handler.WorkerQueryHandler。
type WorkerQueryHandler struct {
	owner *WorkerHandler
}

// artifactRe 从 tool 结果中提取产物文件相对路径（高频复用，提升为包级常量）。
// 覆盖两种回执格式：write_file 的「已创建/已覆盖写入 <rel>」和 search_replace 的「已修改 <rel>」。
var artifactRe = regexp.MustCompile(`(?:已创建|已覆盖写入|已修改)\s+([^，。\n]+)`)

// artifactBracketRe 提取 create_files/create_dirs 回执「[新建/覆盖] 文件: <rel> —— …」中的路径。
// 「跳过/失败」与目录行不计入产物。
var artifactBracketRe = regexp.MustCompile(`\[(?:新建|覆盖)\] 文件:\s*([^\s—\n]+)`)

func NewWorkerQueryHandler(owner *WorkerHandler) *WorkerQueryHandler {
	return &WorkerQueryHandler{owner: owner}
}

func (h *WorkerQueryHandler) register(r *services.Router) {
	for _, p := range PREFIXES {
		r.Get(p+"/:id/messages", h.messages)
		r.Get(p+"/:id/pending-tasks", h.pending)
		r.Delete(p+"/:id/pending-tasks/:taskId", h.deletePending)
		r.Get(p+"/:id/running-tasks", h.running)
		r.Get(p+"/:id/session-tasks", h.sessionTasks)
		r.Delete(p+"/:id/session-tasks/:taskId", h.deleteSessionTask)
		r.Get(p+"/:id/session-tasks/:taskId/artifacts", h.taskArtifacts)
		r.Get(p+"/:id/chat-history", h.history)
		r.Post(p+"/:id/clear-context", h.clear)
		r.Get(p+"/:id/round-traces", h.roundTraces)
		r.Get(p+"/:id/todo-list", h.todos)
		r.Get(p+"/:id/context-usage", h.contextUsage)
		r.Post(p+"/:id/compress-context", h.compressContext)
	}
}

func (h *WorkerQueryHandler) messages(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	list, err := h.owner.conversations.ListByWorker(w.ID, c.QInt("limit", 500))
	if err != nil {
		rethrow(err, "列出消息失败")
	}
	arr := jsonx.NewArray()
	for _, m := range list {
		arr.Add(m.ToJSON())
	}
	c.Ok(arr)
	return nil
}

func (h *WorkerQueryHandler) pending(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	arr := jsonx.NewArray()
	for _, p := range h.owner.dispatcher.PendingItems(w.ID) {
		arr.Add(p.ToJSON())
	}
	c.Ok(arr)
	return nil
}

func (h *WorkerQueryHandler) deletePending(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	taskId := c.Param("taskId")
	if isBlank(taskId) {
		c.Fail(400, common.CodeBadRequest, "缺少 taskId")
		return nil
	}
	// 【安全】先在本 worker 的待处理队列里定位，确认归属后再取消；
	// 早期实现直接 MarkCancelled(taskId)，可越权取消任意 worker 的排队任务。
	h.owner.mustOwnedPendingTask(w, taskId)
	h.owner.tasks.MarkCancelled(taskId)
	h.owner.PublishEvent(common.WebEvent{Type: common.EventSessionTasks, WorkerID: w.ID})
	log.Info("删除排队任务 id=" + taskId + " worker=" + w.ID)
	c.OkEmpty()
	return nil
}

func (h *WorkerQueryHandler) running(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	arr := jsonx.NewArray()
	for _, p := range h.owner.dispatcher.RunningItems(w.ID) {
		arr.Add(p.ToJSON())
	}
	c.Ok(arr)
	return nil
}

func (h *WorkerQueryHandler) sessionTasks(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.Str("sessionId", "session_id")
	if isBlank(sid) {
		c.Fail(400, common.CodeBadRequest, "缺少 sessionId")
		return nil
	}
	arr := jsonx.NewArray()
	// 【发送前清理的判据】只有「无任何产出」的空壳任务才允许被自动删除，
	// 已有 assistant 回复 / 气泡的任务必须保留其 messages（会话上下文）与 chat_events。
	withOutput := h.owner.tasks.TaskIDsWithOutput(sid)
	for _, t := range h.owner.tasks.ListBySession(w.ID, sid) {
		obj := t.ToJSON()
		obj.Put("hasOutput", withOutput[t.ID])
		// 若该任务正被工作室评审，把评审周期状态透传给前端，任务列表可显示「审核中/修订中」而非「已完成」。
		if h.owner.cycles != nil {
			cycle, err := h.owner.cycles.FindByTask(t.ID)
			if err == nil && cycle != nil {
				obj.Put("reviewCycleStatus", cycle.Status)
				obj.Put("reviewCycleRound", cycle.Round)
			}
		}
		// failed 任务附带失败详情（最新一次 agentloop run 的 error_msg），供前端「失败」徽章点击展开。
		attachFailReason(h.owner.loopRuns, obj, t.ID, t.Status)
		arr.Add(obj)
	}
	c.Ok(arr)
	return nil
}

// deleteSessionTask 删除单条会话任务及其关联的 messages/chat_events 数据。
// 如果任务正在运行，先停止再删除。
func (h *WorkerQueryHandler) deleteSessionTask(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	taskId := c.Param("taskId")
	if isBlank(taskId) {
		c.Fail(400, common.CodeBadRequest, "缺少 taskId")
		return nil
	}
	// 查询任务状态
	taskList := h.owner.tasks.ListBySession(w.ID, c.Str("sessionId", "session_id"))
	var target *daosvc.TaskRow
	for _, t := range taskList {
		if t.ID == taskId {
			target = t
			break
		}
	}
	// 运行中任务：先发停止信号
	if target != nil && target.Status == "running" {
		h.owner.cancels.Cancel(target.SessionID)
		h.owner.dispatcher.StopSession(w.ID, target.SessionID)
		h.owner.tasks.MarkStoppedByID(taskId)
		log.Info("已停止运行中任务 id=" + taskId + " worker=" + w.ID)
	}
	// 评审历史保护：已关联评审跑次（reviewer_runs）的任务属于审计/评审历史，
	// 其根任务的 user_text 是 review-history 时间线「我发的消息」的来源，不可被发送时的清空逻辑误删。
	// 故带评审跑次的任务拒绝删除，保留评审历史完整性（clear 会话走 DeleteBySession，不经此路径）。
	if h.owner.reviewerRuns != nil {
		if runs, rerr := h.owner.reviewerRuns.ListByTask(taskId); rerr == nil && len(runs) > 0 {
			sidv := c.Str("sessionId", "session_id")
			h.owner.PublishEvent(common.WebEvent{Type: common.EventSessionTasks, WorkerID: w.ID, SessionID: sidv})
			log.Info("跳过删除带评审跑次的任务（保留评审历史） id=" + taskId + " worker=" + w.ID + " runs=" + itoa(len(runs)))
			result := jsonx.NewObject()
			result.Put("deleted", false)
			result.Put("protected", true)
			result.Put("task", 0)
			result.Put("messages", 0)
			result.Put("chatLog", 0)
			result.Put("reason", "task has review runs")
			c.Ok(result)
			return nil
		}
	}
	tDel, mDel, cDel := h.owner.tasks.DeleteByID(taskId)
	sid := c.Str("sessionId", "session_id")
	// 级联清理：删除任务时一并删除其关联的 agentloop 运行记录（节点运行随外键级联）。
	if h.owner.loopEngine != nil {
		if n, derr := h.owner.loopEngine.DeleteRunsByTaskID(taskId); derr == nil && n > 0 {
			log.Info("级联删除 agentloop 运行记录 task=" + taskId + " runs=" + itoa(n))
		}
	}
	h.owner.PublishEvent(common.WebEvent{Type: common.EventSessionTasks, WorkerID: w.ID, SessionID: sid})
	log.Info("删除会话任务 id=" + taskId + " worker=" + w.ID +
		" task=" + itoa(tDel) + " msg=" + itoa(mDel) + " chatlog=" + itoa(cDel))
	result := jsonx.NewObject()
	result.Put("deleted", true)
	result.Put("task", tDel)
	result.Put("messages", mDel)
	result.Put("chatLog", cDel)
	c.Ok(result)
	return nil
}

// taskArtifacts 返回某任务产生的文件产物清单（从 chat_events tool 结果解析）。
// 与 reviewer.parseTaskArtifacts 使用同一正则逻辑：提取 write_file / search_replace 的文件路径。
func (h *WorkerQueryHandler) taskArtifacts(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	taskId := c.Param("taskId")
	if isBlank(taskId) {
		c.Fail(400, common.CodeBadRequest, "缺少 taskId")
		return nil
	}
	sid := c.Str("sessionId", "session_id")
	if isBlank(sid) {
		c.Fail(400, common.CodeBadRequest, "缺少 sessionId")
		return nil
	}
	// 归属校验：taskId 必须属于该 worker + session
	taskList := h.owner.tasks.ListBySession(w.ID, sid)
	var target *daosvc.TaskRow
	for _, t := range taskList {
		if t.ID == taskId {
			target = t
			break
		}
	}
	if target == nil {
		c.Fail(404, common.CodeNotFound, "任务不存在")
		return nil
	}
	// 产物按任务链聚合：子任务（评审修订）产出的文件同样归属本次任务视图，
	// 与逐轮明细的 root_task_id 链过滤口径一致。
	chain := []string{taskId}
	if root := h.owner.tasks.RootTaskID(taskId); root != "" {
		if c := h.owner.tasks.ListChain(root); len(c) > 0 {
			chain = c
		} else if c := h.owner.tasks.ChainFromRoot(taskId); len(c) > 0 {
			chain = c
		}
	}
	artifacts := parseTaskArtifactsFromLog(h.owner.conversations, sid, chain)
	arr := jsonx.NewArray()
	for _, f := range artifacts {
		arr.Add(f)
	}
	result := jsonx.NewObject()
	result.Put("taskId", taskId)
	result.Put("artifacts", arr)
	result.Put("count", len(artifacts))
	c.Ok(result)
	return nil
}

// parseTaskArtifactsFromLog 从 chat_events 的 tool 结果中提取产物文件相对路径（共享工具函数）。
// taskIDs 为任务链（根任务 + 子任务），覆盖整链的工具产出；单任务调用传单个 id 即可。
func parseTaskArtifactsFromLog(convDao daosvc.IConversationDao, sessionID string, taskIDs []string) []string {
	seen := make(map[string]bool)
	out := make([]string, 0)
	if convDao == nil || sessionID == "" || len(taskIDs) == 0 {
		return out
	}
	rows, err := convDao.ListChatLogByTasks(sessionID, taskIDs)
	if err != nil {
		return out
	}
	for _, m := range rows {
		if m == nil || m.Role != "tool" {
			continue
		}
		for _, fm := range artifactRe.FindAllStringSubmatch(m.Content, -1) {
			if addArtifactPath(seen, fm[1]) {
				out = append(out, strings.TrimSpace(fm[1]))
			}
		}
		for _, fm := range artifactBracketRe.FindAllStringSubmatch(m.Content, -1) {
			if addArtifactPath(seen, fm[1]) {
				out = append(out, strings.TrimSpace(fm[1]))
			}
		}
	}
	return out
}

// addArtifactPath 去重记账：有效且未见过返回 true（调用方负责 append 修剪后的值）。
func addArtifactPath(seen map[string]bool, raw string) bool {
	rel := strings.TrimSpace(raw)
	if rel == "" || seen[rel] {
		return false
	}
	seen[rel] = true
	return true
}

func (h *WorkerQueryHandler) history(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.QOr("sessionId", c.Q("session_id"))
	if isBlank(sid) {
		sid = h.owner.defaultSessionId(w)
	}
	// 展示分页：limit<=0 表示返回全部（与旧行为一致）；offset>=0 跳过前 N 条。
	limit := c.QInt("limit", 0)
	offset := c.QInt("offset", 0)
	var data interface{}
	if isBlank(sid) {
		// sessionId 仍为空时：回退到按 worker 查全部消息（跨会话历史）
		data = h.owner.historyJsonByWorker(w.ID)
	} else {
		data = h.owner.historyJson(sid, limit, offset)
	}
	c.Ok(data)
	return nil
}

func (h *WorkerQueryHandler) clear(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.Str("sessionId", "session_id")
	if isBlank(sid) {
		sid = h.owner.defaultSessionId(w)
	}
	// 【安全】sid 来自请求体，必须先校验归属：
	// 早期实现直接用它清记忆 + 删任务，传他人的 sessionId 即可清空对方对话。
	h.owner.mustOwnedSession(c, w, sid)
	h.owner.cancels.Cancel(sid)
	h.owner.tasks.CancelPending(w.ID, sid)
	h.owner.memory.Clear(sid)
	// 级联清理：清空会话时一并删除关联的 agentloop 运行记录。
	// 任务产生的 run 按 task_id 逐个删除；手动运行产生的 run（task_id 为空）按 node_runs.session_id 删除。
	taskList := h.owner.tasks.ListBySession(w.ID, sid)
	if h.owner.loopEngine != nil {
		for _, t := range taskList {
			if n, derr := h.owner.loopEngine.DeleteRunsByTaskID(t.ID); derr == nil && n > 0 {
				log.Info("级联删除 agentloop 运行记录 task=" + t.ID + " runs=" + itoa(n))
			}
		}
		if n, derr := h.owner.loopEngine.DeleteRunsBySessionID(sid); derr == nil && n > 0 {
			log.Info("级联删除 agentloop 运行记录(按会话) sid=" + sid + " runs=" + itoa(n))
		}
	}
	h.owner.tasks.DeleteBySession(w.ID, sid)
	// 联动清理该会话关联的审批历史（reviewer_runs / reviewer_decisions），
	// 避免会话已清空后时间线仍残留本轮评审记录。
	if h.owner.reviewerRuns != nil {
		runs, _ := h.owner.reviewerRuns.ListByWorker(w.ID)
		var runIDs []string
		for _, r := range runs {
			if r.SessionID == sid {
				runIDs = append(runIDs, r.ID)
			}
		}
		if len(runIDs) > 0 && h.owner.reviewerDecisions != nil {
			_ = h.owner.reviewerDecisions.DeleteByRunIDs(runIDs)
		}
		_ = h.owner.reviewerRuns.ClearBySession(w.ID, sid)
	}
	log.Info("清空会话 " + sid)
	c.OkEmpty()
	return nil
}

// roundTraces 回看某会话（可选 traceId / taskId）的逐轮调用追踪，正序便于前端按轮渲染。
// 同时返回 node_runs（步骤轨迹），前端可直接按节点分组渲染树形结构。
// taskId 视角按任务链过滤：任务行点的明细可能落在子任务（评审修订）上，
// 此处经 tasks.root_task_id 解析到根任务并展开整链（workerId + sessionId + rootTaskId 三维过滤），
// round_traces / node_runs / chat_events 轨迹行三处统一按链过滤，避免子任务视角丢数据。
func (h *WorkerQueryHandler) roundTraces(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.QOr("sessionId", c.Q("session_id"))
	if isBlank(sid) {
		sid = h.owner.defaultSessionId(w)
	}
	traceID := c.QOr("traceId", c.Q("trace_id"))
	taskID := c.QOr("taskId", c.Q("task_id"))
	// 任务链展开：根任务自身 root 即自身；历史数据 root 为空时 RootTaskID 回退自身。
	chain := []string{}
	if taskID != "" {
		root := h.owner.tasks.RootTaskID(taskID)
		chain = h.owner.tasks.ListChain(root)
		if len(chain) == 0 {
			chain = h.owner.tasks.ChainFromRoot(taskID)
		}
		if len(chain) == 0 {
			chain = []string{taskID}
		}
	}
	limit := c.QInt("limit", 200)
	var list []*daosvc.RoundTrace
	var err error
	if len(chain) > 0 {
		list, err = h.owner.conversations.ListRoundTracesByTasks(sid, traceID, chain, limit)
	} else {
		list, err = h.owner.conversations.ListRoundTraces(sid, traceID, "", limit)
	}
	if err != nil {
		rethrow(err, "列出逐轮追踪失败")
	}
	arr := jsonx.NewArray()
	for _, t := range list {
		arr.Add(t.ToJSON())
	}

	// 同时返回 node_runs（按会话 ID 查询），前端直接用于按节点分组渲染
	var nrs []*loopdao.LoopNodeRun
	if h.owner.loopEngine != nil {
		if len(chain) > 0 {
			// 任务链视角：经 runs.task_id 定位本链各任务的运行，再取其节点运行（按开始时间排序）。
			seenRun := map[string]bool{}
			for _, tid := range chain {
				runs, rerr := h.owner.loopEngine.Runs().ListByTaskID(tid)
				if rerr != nil {
					continue
				}
				for _, r := range runs {
					if r == nil || seenRun[r.ID] {
						continue
					}
					seenRun[r.ID] = true
					rs, rerr2 := h.owner.loopEngine.NodeRuns().ListByRun(r.ID)
					if rerr2 != nil {
						continue
					}
					nrs = append(nrs, rs...)
				}
			}
			sort.Slice(nrs, func(i, j int) bool {
				if nrs[i].StartedAt != nrs[j].StartedAt {
					return nrs[i].StartedAt < nrs[j].StartedAt
				}
				return nrs[i].ID < nrs[j].ID
			})
		} else {
			nrs, err = h.owner.loopEngine.NodeRuns().ListBySessionID(sid)
		}
	}
	if err != nil {
		// 查询失败不阻塞主流程，nodeRuns 为空数组即可
		nrs = nil
	}

	var nodeRunsArr jsonx.Array
	if len(nrs) > 0 {
		// agent loop 画布引擎已产出结构化 node_runs（含 judge / requestJson / responseJson / 计时等），优先使用
		// 节点名称回填：agentloop_node_runs 只存 nodeId，画布节点名（taskDesc）存在 agentloop_nodes；
		// 逐轮明细标题要求显示节点名而非「xx节点」类型标签，此处按当前画布 join 回填
		// （历史已改名/删除的节点查不到，回退前端类型标签）。
		nameByNode := map[string]string{}
		if h.owner.loopEngine != nil {
			if nodes, nerr := h.owner.loopEngine.Nodes().ListByWorker(w.ID); nerr == nil {
				for _, n := range nodes {
					if n != nil && strings.TrimSpace(n.TaskDesc) != "" {
						nameByNode[n.ID] = strings.TrimSpace(n.TaskDesc)
					}
				}
			}
		}
		nodeRunsArr = jsonx.NewArray()
		for _, nr := range nrs {
			o := nr.ToJSON()
			if nm, ok := nameByNode[nr.NodeID]; ok {
				o.Put("name", nm)
			}
			nodeRunsArr.Add(o)
		}
	} else if traceRows, e := h.traceRowsForChain(sid, chain); e == nil && len(traceRows) > 0 {
		// 内置 loop（画布未启用）不写 agentloop_node_runs，但两类 loop 都会写 chat_events 执行轨迹行
		// （trace_node / trace_output / trace_edge）。据此重建与 renderNodeTree 兼容的 nodeRuns，
		// 使「逐轮明细」对任意会话都统一渲染为节点实例树，而不是退化为旧平铺卡片。
		nodeRunsArr = buildNodeRunsFromTraceRows(traceRows)
		// 轨迹重建的节点树不依赖 round_traces 的「按 model 节点序」映射（两类 loop 的 round_traces 条数与
		// trace_node 条数并不一致），置空避免 model 节点错配提交消息/工具，造成展示错乱。
		arr = jsonx.NewArray()
	}

	result := jsonx.NewObject()
	result.Put("roundTraces", arr)
	result.Put("nodeRuns", nodeRunsArr)
	c.Ok(result)
	return nil
}

// traceRowsForChain 取执行轨迹行：任务链视角按链过滤（root_task_id 展开），整会话视角取全部。
func (h *WorkerQueryHandler) traceRowsForChain(sid string, chain []string) ([]*daosvc.MessageRow, error) {
	if len(chain) > 0 {
		return h.owner.conversations.ListTraceRowsByTasks(sid, chain)
	}
	return h.owner.conversations.ListTraceRows(sid)
}

// buildNodeRunsFromTraceRows 从 chat_events 执行轨迹行重建与前端 renderNodeTree 兼容的 nodeRuns 数组。
// 节点类型无法从 guid 解析（内置 loop 的 guid 中段 nodeId 为不透明 id），故按 Name 推断；
// 分支节点以「是否存在 trace_edge 子行」为权威判定。
func buildNodeRunsFromTraceRows(rows []*daosvc.MessageRow) jsonx.Array {
	arr := jsonx.NewArray()
	outputs := map[string][]string{} // 节点 guid -> trace_output 文本片段
	edges := map[string][]string{}   // 分支节点 guid -> trace_edge（已选分支）文本
	for _, r := range rows {
		if r == nil {
			continue
		}
		switch r.Role {
		case daosvc.RoleTraceOutput:
			if r.ParentID != "" {
				outputs[r.ParentID] = append(outputs[r.ParentID], r.Content)
			}
		case daosvc.RoleTraceEdge:
			if r.ParentID != "" {
				edges[r.ParentID] = append(edges[r.ParentID], r.Content)
			}
		}
	}

	curRound := 0 // 每轮一次模型调用 = 一轮；非模型节点沿用最近一轮的 round
	for _, r := range rows {
		if r == nil || r.Role != daosvc.RoleTraceNode {
			continue
		}
		hasEdge := len(edges[r.Guid]) > 0
		nt := inferTraceNodeType(r.Name, hasEdge)
		if nt == "model" {
			curRound++
		}
		outText := strings.Join(outputs[r.Guid], "\n\n")

		o := jsonx.NewObject()
		o.Put("nodeType", nt)
		// 节点名称：内置 loop 的轨迹行 Name（如「模型思考」「是否调用工具」「执行工具」）
		// 即为该执行节点的可读名称；画布引擎路径由 LoopNodeRun.Name 提供，此处为空则前端回退到类型标签。
		if r.Name != "" {
			o.Put("name", r.Name)
		}
		o.Put("status", traceStatusToNodeRunStatus(r.Status))
		o.Put("round", curRound)
		if outText != "" {
			o.Put("output", outText)
		}
		// 分支节点：路由决策来自 trace_edge（已选分支：<label> <reason>）
		if nt == "branch" && hasEdge {
			o.Put("responseJson", parseBranchDecision(edges[r.Guid][len(edges[r.Guid])-1]))
		}
		// 判定类节点：尝试从产出文本「判定：通过 · 分数 N · 问题…」解析三态
		if (nt == "judge" || nt == "validate" || nt == "e2e") && outText != "" {
			if j := parseJudgeTextToJSON(outText); j != nil {
				o.Put("judge", j)
			}
		}
		arr.Add(o)
	}
	return arr
}

// inferTraceNodeType 由执行轨迹行的 Name 推断节点类型。
// 分支节点以「存在 trace_edge 子行」为最高优先级（"是否调用工具" 等分支名也含「工具」二字，须先于 tools 命中）。
func inferTraceNodeType(name string, hasEdge bool) string {
	if hasEdge {
		return "branch"
	}
	switch {
	case strings.Contains(name, "模型") || strings.Contains(name, "思考"):
		return "model"
	case strings.Contains(name, "执行") && strings.Contains(name, "工具"):
		return "tools"
	case strings.Contains(name, "工具"):
		return "tools"
	case strings.Contains(name, "判断") || strings.Contains(name, "评估") || strings.Contains(name, "验证"):
		return "judge"
	case strings.Contains(name, "结束") || strings.Contains(name, "最终"):
		return "end"
	case strings.Contains(name, "开始"):
		return "start"
	case strings.Contains(name, "调用"):
		return "branch"
	}
	return "model"
}

func traceStatusToNodeRunStatus(s int) string {
	if s == daosvc.TraceRunning {
		return "running"
	}
	return "done"
}

// parseBranchDecision 解析「已选分支：<label> <reason>」为 {label, reason}。
func parseBranchDecision(text string) jsonx.Object {
	o := jsonx.NewObject()
	t := strings.TrimSpace(strings.TrimPrefix(text, "已选分支："))
	if i := strings.IndexAny(t, " \t（("); i >= 0 {
		o.Put("label", strings.TrimSpace(t[:i]))
		o.Put("reason", strings.TrimSpace(t[i:]))
	} else if t != "" {
		o.Put("label", t)
	}
	return o
}

// parseJudgeTextToJSON 解析「判定：通过 · 分数 N · 问题1；问题2」为 {pass, score, issues}。
// 解析失败返回 nil（交由前端按纯文本 output 展示）。
func parseJudgeTextToJSON(text string) jsonx.Object {
	if !strings.HasPrefix(text, "判定：") {
		return nil
	}
	body := strings.TrimPrefix(text, "判定：")
	o := jsonx.NewObject()
	var pass bool
	switch {
	case strings.HasPrefix(body, "通过"):
		pass = true
	case strings.HasPrefix(body, "未通过"):
		pass = false
	default:
		return nil
	}
	o.Put("pass", pass)
	// 分数：定位「分数」后第一个数字段
	if i := strings.Index(body, "分数"); i >= 0 {
		rest := strings.TrimSpace(body[i+len("分数"):])
		fields := strings.FieldsFunc(rest, func(r rune) bool { return r == ' ' || r == '·' || r == '；' || r == ';' })
		for _, f := range fields {
			if n, ok := parseLeadingFloat(f); ok {
				o.Put("score", n)
				break
			}
		}
	}
	// 问题：定位「·」后分号分隔的列表
	if i := strings.Index(body, "·"); i >= 0 {
		var issues []string
		for _, p := range strings.Split(body[i+len("·"):], "；") {
			p = strings.TrimSpace(p)
			if p != "" {
				issues = append(issues, p)
			}
		}
		if len(issues) > 0 {
			a := jsonx.NewArray()
			for _, it := range issues {
				a.Add(it)
			}
			o.Put("issues", a)
		}
	}
	return o
}

func parseLeadingFloat(s string) (float64, bool) {
	var i int
	for i < len(s) && (s[i] == '-' || s[i] == '+' || (s[i] >= '0' && s[i] <= '9') || s[i] == '.') {
		i++
	}
	if i == 0 {
		return 0, false
	}
	f, err := strconv.ParseFloat(s[:i], 64)
	if err != nil {
		return 0, false
	}
	return f, true
}

func (h *WorkerQueryHandler) todos(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.QOr("sessionId", c.Q("session_id"))
	if isBlank(sid) {
		sid = h.owner.defaultSessionId(w)
	}
	list, err := h.owner.conversations.ListTodos(sid)
	if err != nil {
		rethrow(err, "列出待办失败")
	}
	arr := jsonx.NewArray()
	for _, t := range list {
		arr.Add(t.ToJSON())
	}
	c.Ok(arr)
	return nil
}

// ------------------------------------------------------------ 上下文用量

func (h *WorkerQueryHandler) contextUsage(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.QOr("sessionId", c.Q("session_id"))
	if isBlank(sid) {
		sid = h.owner.defaultSessionId(w)
	}
	// 使用 RuneCountInString 计算字符数（非字节），中英文统一按「字符」计量
	sysChars := utf8.RuneCountInString(w.SystemPrompt)
	list, _ := h.owner.conversations.ListByWorker(w.ID, 500)
	msgChars := 0
	// 已存储（全量历史）估算：与压缩器/面板统一口径（buildmessage.EstimateTokens），仅作「已存储」副指标。
	storedTokens := buildmessage.EstimateTokens(w.SystemPrompt)
	var lastMsgContent string
	for _, m := range list {
		content := m.Content
		if content == "" {
			continue
		}
		msgChars += utf8.RuneCountInString(content)
		storedTokens += buildmessage.EstimateTokens(content)
		lastMsgContent = content // 保留最后一条用于 preview
		if len(m.ToolCalls) > 0 {
			tc := utf8.RuneCountInString(m.ToolCalls)
			msgChars += tc * 2
			storedTokens += buildmessage.EstimateTokens(m.ToolCalls) * 2
		}
	}
	skillChars := utf8.RuneCountInString(w.UserMemory)
	storedTokens += buildmessage.EstimateTokens(w.UserMemory)
	totalChars := maxInt(sysChars+msgChars+skillChars, 1)
	// 模型上下文窗口（ai.context.maxTokens）：取 worker 生效值（全局默认叠加 workers.config 覆盖），
	// 使面板分母与 prepareContext / NewLoopSession 实际使用的预算口径一致。
	effCfg := cfg.NewMergedConfig(h.owner.config, w.ConfigJSON())
	maxTokens := effCfg.ContextMaxTokens() // 模型上下文窗口（ai.context.maxTokens）

	// R1: 分子优先真实 usage（最近一次采样上报的 promptTokens），无采样记录时回退为全量存储历史估算。
	sentTokens, sentSource := h.resolveSentTokens(sid, w)

	// R3/R4: 压缩状态来自会话级持久化快照（compression_snapshots 表，跨重启耐久）。
	// autoCompressed=是否曾生效；compression 携带次数与明细。
	snap := compression.Get(sid)

	// 真实采样缺失时，若本会话曾压缩，则以「压缩后体量（LastEstimatedChars）」作为实际发送估算，
	// 避免把全量存储历史（未压缩）误当成实际发送、造成「发了 300K 却未压缩」的假象。
	// LastEstimatedChars 在 token 模式即为 token 数（与 maxTokens 同单位），可直接比对窗口。
	if sentSource == "estimate" && snap != nil && snap.Count > 0 && snap.LastEstimatedChars > 0 {
		sentTokens = snap.LastEstimatedChars
		sentSource = "compression"
	}

	toolChars := int(float64(msgChars) * 0.3)
	msgCharsNet := maxInt(msgChars-toolChars, 0)
	// 各分类占比统一与「容量上限」比：分母 = maxTokens × charToToken（字符口径，与 totalChars 同单位）。
	// 这样每项显示的是「占用 maxTokens 容量的百分比」，而非「在已用内容中的占比」。
	charToToken := 2.5
	maxChars := int(float64(maxTokens) * charToToken)
	if maxChars <= 0 {
		maxChars = totalChars // 兜底：容量上限异常时退回已用字符，避免除零
	}

	result := jsonx.NewObject()
	result.Put("totalTokens", maxTokens)
	result.Put("usedTokens", storedTokens) // 已存储（全量历史估算）
	result.Put("maxTokens", maxTokens)
	result.Put("sentTokens", sentTokens) // 实际发送（真实 usage > 压缩后估算 > 未压缩存储估算）
	result.Put("sentSource", sentSource) // "usage" | "compression" | "estimate"
	result.Put("totalChars", totalChars)
	result.Put("charBudget", effCfg.ContextCharBudget())

	result.Put("autoCompressed", snap.Count > 0)
	result.Put("compression", compressionToJSON(snap))

	// 构造各分类的文本预览（截断至 300 字符）
	sysPreview := truncatePreview(w.SystemPrompt, 300)
	msgPreview := truncatePreview(lastMsgContent, 300)
	skillPreview := truncatePreview(w.UserMemory, 300)

	cats := jsonx.NewArray()
	cats.Add(categoryWithPreview("system", "系统提示词", "#4FC3F7", sysChars, maxChars, sysChars, sysPreview,
		"DB 表 `workers.system_prompt` 列（worker 级配置，新建时继承自 role preset 或全局默认；可在「员工运行参数 → 系统提示词」修改）"))
	cats.Add(category("tools", "工具及子智能体", "#FFB74D", toolChars, maxChars, toolChars,
		"估算值：对话消息 × 30%（工具规格随每次 chatStream 动态组装，无独立持久化字段）"))
	cats.Add(categoryWithPreview("messages", "对话消息", "#BA68C8", msgCharsNet, maxChars, msgCharsNet, msgPreview,
		"DB 表 `messages.content` 列（每条对话消息落库 content；含 `tool_calls` 的行按 2× 计重）"))
	cats.Add(category("connectors", "连接器及MCP", "#4DD0E1", 0, maxChars, 0,
		"估算值：当前未统计（连接器配置在 workers.model_config 子树，每次 chat 按启用状态组装）"))
	cats.Add(categoryWithPreview("skills", "技能", "#7986CB", skillChars, maxChars, skillChars, skillPreview,
		"DB 表 `workers.user_memory` 列（worker 级长期记忆 / skills 内容，运行时编辑落库）"))
	result.Put("categories", cats)
	c.Ok(result)
	return nil
}

// resolveSentTokens 计算「实际发送量」：优先取该会话最近一次逐轮追踪上报的 promptTokens（真实 usage，
// 与 provider 计费一致），无逐轮记录时回退为「系统提示 + 会话历史」的统一口径估算（下一次请求大小）。
// 返回 (tokens, source)，source ∈ {"usage","estimate"}，供前端标注数据来源。
func (h *WorkerQueryHandler) resolveSentTokens(sid string, w *daosvc.Worker) (int, string) {
	if raw := h.owner.conversations.LatestRoundTokens(sid); raw != "" {
		if o := jsonx.ParseObject(raw); o != nil {
			if n := o.Int("prompt"); n > 0 {
				return n, "usage"
			}
		}
	}
	est := buildmessage.EstimateTokens(w.SystemPrompt)
	if msgs, err := h.owner.conversations.ListHistory(sid, 0, 0); err == nil {
		for _, m := range msgs {
			est += buildmessage.EstimateTokens(m.Content)
			if len(m.ToolCalls) > 0 {
				est += buildmessage.EstimateTokens(m.ToolCalls) * 2
			}
		}
	}
	return est, "estimate"
}

// compressionToJSON 将会话压缩快照转对外 JSON（次数 + 最近一次明细 + 触发原因分布）。
func compressionToJSON(s *compression.Snapshot) jsonx.Object {
	o := jsonx.NewObject()
	o.Put("compressed", s.Compressed)
	o.Put("count", s.Count)
	o.Put("lastDropped", s.LastDropped)
	o.Put("lastShrunk", s.LastShrunk)
	o.Put("lastCompacted", s.LastCompacted)
	o.Put("lastEstimatedChars", s.LastEstimatedChars)
	o.Put("lastBudgetChars", s.LastBudgetChars)
	o.Put("lastAt", s.LastAt)
	if len(s.Reasons) > 0 {
		ro := jsonx.NewObject()
		for k, v := range s.Reasons {
			ro.Put(k, v)
		}
		o.Put("reasons", ro)
	}
	return o
}

func category(name, label, color string, chars, total int, pctChars int, source string) jsonx.Object {
	o := jsonx.NewObject()
	o.Put("name", name)
	o.Put("label", label)
	o.Put("color", color)
	pct := 0.0
	if total > 0 {
		pct = float64(pctChars) * 100.0 / float64(total)
	}
	o.Put("pct", pct)
	o.Put("chars", chars)
	if source != "" {
		o.Put("source", source)
	}
	return o
}

// categoryWithPreview 带文本预览的分类构造器（textPreview 用于压缩对比弹窗展示原始内容）
func categoryWithPreview(name, label, color string, chars, total int, pctChars int, textPreview string, source string) jsonx.Object {
	o := category(name, label, color, chars, total, pctChars, source)
	if textPreview != "" {
		o.Put("textPreview", textPreview)
	}
	return o
}

// truncatePreview 安全截取字符串至 maxRunes 个字符，超出则加 "…" 后缀
func truncatePreview(s string, maxRunes int) string {
	if s == "" {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes]) + "…"
}

func (h *WorkerQueryHandler) compressContext(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	b := c.Body()
	categoryName := b.Str("category")
	if isBlank(categoryName) {
		c.Fail(400, common.CodeBadRequest, "缺少 category 参数")
		return nil
	}
	apply := b.Bool("apply")
	before := h.snapshotCategoryStats(w, categoryName)
	if !apply {
		after := h.simulateProjectedAfter(w, categoryName, before)
		result := jsonx.NewObject()
		result.Put("category", categoryName)
		result.Put("applied", false)
		result.Put("detail", "预览：以下为压缩后的预估结果，点击「保存」将正式应用，点击「取消」放弃。")
		result.Put("before", before)
		result.Put("after", after)
		c.Ok(result)
		return nil
	}

	sid := h.owner.defaultSessionId(w)
	deleted := 0
	detail := ""
	switch categoryName {
	case "messages":
		total := h.owner.conversations.CountBySession(sid)
		toDelete := maxInt(total/2, 1)
		deleted = h.owner.conversations.DeleteOldestMessages(sid, toDelete)
		detail = "删除了 " + itoa(deleted) + " 条旧消息（原 " + itoa(total) + " 条）"
	case "system":
		sysRunes := utf8.RuneCountInString(w.SystemPrompt)
		if w.SystemPrompt != "" && sysRunes > 100 {
			newLen := sysRunes / 2
			w.SystemPrompt = string([]rune(w.SystemPrompt)[:newLen]) + "\n\n…[已压缩]"
			if _, err := h.owner.workers.Update(w); err != nil {
				rethrow(err, "更新系统提示词失败")
			}
			detail = "系统提示词截断至 " + itoa(newLen) + " 字符"
		} else {
			detail = "系统提示词过短，无需压缩"
		}
	case "skills":
		if w.UserMemory != "" {
			w.UserMemory = ""
			if _, err := h.owner.workers.Update(w); err != nil {
				rethrow(err, "清空技能记忆失败")
			}
			detail = "已清空技能/记忆内容"
		} else {
			detail = "无技能内容可清空"
		}
	case "tools", "connectors":
		if categoryName == "tools" {
			detail = "工具及子智能体为估算值，无法直接压缩"
		} else {
			detail = "连接器及MCP 无存储内容"
		}
	default:
		c.Fail(400, common.CodeBadRequest, "未知分类: "+categoryName)
		return nil
	}

	wAfter, err := h.owner.workers.FindByID(w.ID)
	if err != nil || wAfter == nil {
		wAfter = w
	}
	after := h.snapshotCategoryStats(wAfter, categoryName)
	result := jsonx.NewObject()
	result.Put("category", categoryName)
	result.Put("deleted", deleted)
	result.Put("applied", true)
	result.Put("detail", detail)
	result.Put("before", before)
	result.Put("after", after)
	c.Ok(result)
	return nil
}

func (h *WorkerQueryHandler) snapshotCategoryStats(w *daosvc.Worker, categoryName string) jsonx.Object {
	// 统一使用 RuneCountInString（与 contextUsage 一致）
	sysChars := utf8.RuneCountInString(w.SystemPrompt)
	list, _ := h.owner.conversations.ListByWorker(w.ID, 500)
	msgChars := 0
	var lastMsgContent string
	for _, m := range list {
		if m.Content == "" {
			continue
		}
		msgChars += utf8.RuneCountInString(m.Content)
		lastMsgContent = m.Content
		if len(m.ToolCalls) > 0 {
			msgChars += utf8.RuneCountInString(m.ToolCalls) * 2
		}
	}
	skillChars := utf8.RuneCountInString(w.UserMemory)
	toolChars := int(float64(msgChars) * 0.3)
	msgCharsNet := maxInt(msgChars-toolChars, 0)
	totalChars := maxInt(sysChars+msgChars+skillChars, 1)
	charToToken := 2.5

	snap := jsonx.NewObject()
	snap.Put("totalChars", totalChars)
	snap.Put("usedTokens", int(float64(totalChars)/charToToken))

	catChars := 0
	var catPreview string
	switch categoryName {
	case "system":
		catChars = sysChars
		catPreview = truncatePreview(w.SystemPrompt, 300)
	case "messages":
		catChars = msgCharsNet
		catPreview = truncatePreview(lastMsgContent, 300)
	case "skills":
		catChars = skillChars
		catPreview = truncatePreview(w.UserMemory, 300)
	case "tools":
		catChars = toolChars
	}
	catPct := 0.0
	if totalChars > 0 {
		catPct = float64(catChars) * 100.0 / float64(totalChars)
	}
	snap.Put("catChars", catChars)
	snap.Put("catPct", catPct)
	if catPreview != "" {
		snap.Put("textPreview", catPreview)
	}
	if categoryName == "messages" {
		sid := h.owner.defaultSessionId(w)
		snap.Put("messageCount", h.owner.conversations.CountBySession(sid))
	}
	return snap
}

func (h *WorkerQueryHandler) simulateProjectedAfter(w *daosvc.Worker, categoryName string, before jsonx.Object) jsonx.Object {
	after := jsonx.NewObject()
	var catChars int
	var afterPreview string
	switch categoryName {
	case "system":
		sysRunes := utf8.RuneCountInString(w.SystemPrompt)
		if sysRunes > 100 {
			catChars = sysRunes / 2
			// 【缺陷修复】sysRunes 是**字符数**，却直接当**字节下标**切片：
			// 中文提示词会切在字符中间产生乱码，且与同文件 compressContext 的 []rune 实现不一致
			// （预览与实际压缩结果不符）。改为按 rune 切片。
			afterPreview = truncatePreview(string([]rune(w.SystemPrompt)[:sysRunes/2]), 300) + "…[已压缩]"
		} else {
			catChars = sysRunes
			afterPreview = truncatePreview(w.SystemPrompt, 300)
		}
	case "skills":
		catChars = 0
		afterPreview = "" // 技能压缩后清空
	case "messages":
		list, _ := h.owner.conversations.ListByWorker(w.ID, 500)
		total := len(list)
		drop := maxInt(total/2, 1)
		if total == 0 {
			catChars = 0
			after.Put("messageCount", 0)
		} else {
			kept := 0
			var keptContent string
			for i := drop; i < total; i++ {
				if list[i].Content != "" {
					kept++
					keptContent = list[i].Content // 保留最后一条用于 preview
				}
			}
			catChars = listNetChars(list[drop:])
			after.Put("messageCount", kept)
			afterPreview = truncatePreview(keptContent, 300)
		}
	case "tools", "connectors":
		catChars = before.Int("catChars")
	}
	beforeCat := before.Int("catChars")
	delta := beforeCat - catChars
	totalChars := maxInt(before.Int("totalChars")-delta, 1)
	catPct := 0.0
	if totalChars > 0 {
		catPct = float64(catChars) * 100.0 / float64(totalChars)
	}
	after.Put("catChars", catChars)
	after.Put("catPct", catPct)
	after.Put("totalChars", totalChars)
	after.Put("usedTokens", int(float64(totalChars)/2.5))
	if afterPreview != "" {
		after.Put("textPreview", afterPreview)
	}
	return after
}

func listNetChars(msgs []*daosvc.MessageRow) int {
	total := 0
	for _, m := range msgs {
		if m.Content == "" {
			continue
		}
		total += utf8.RuneCountInString(m.Content)
		if len(m.ToolCalls) > 0 {
			total += utf8.RuneCountInString(m.ToolCalls) * 2
		}
	}
	toolChars := int(float64(total) * 0.3)
	return maxInt(total-toolChars, 0)
}
