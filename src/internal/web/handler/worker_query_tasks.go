package handler

import (
	"regexp"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// artifactRe 从 tool 结果中提取产物文件相对路径（高频复用，提升为包级常量）。
// 覆盖两种回执格式：write_file 的「已创建/已覆盖写入 <rel>」和 search_replace 的「已修改 <rel>」。
var artifactRe = regexp.MustCompile(`(?:已创建|已覆盖写入|已修改)\s+([^，。\n]+)`)

// artifactBracketRe 提取 create_files/create_dirs 回执「[新建/覆盖] 文件: <rel> —— …」中的路径。
// 「跳过/失败」与目录行不计入产物。
var artifactBracketRe = regexp.MustCompile(`\[(?:新建|覆盖)\] 文件:\s*([^\s—\n]+)`)

func (h *WorkerQueryHandler) sessionTasks(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.Str("sessionId", "session_id")
	if isBlank(sid) {
		c.Fail(400, common.CodeBadRequest, "缺少 sessionId")
		return nil
	}
	c.Ok(h.owner.sessionTaskRows(w.ID, sid))
	return nil
}

// sessionTaskRows 会话任务列表的每一行 —— GET /session-tasks 与 SSE 推送**共用这一份构造**。
//
// 为什么收成函数而不是两边各写一遍：两边各写时，新加的字段只会落在其中一面，表现是
// 「刷新页面按钮在、跑完一轮不刷新就没了」（SSE 那一份覆盖渲染），而两条路各自的单测都会绿。
// 任务列表的每一个键都从这里长出去，加字段的人不需要记得还有第二个出口。
func (h *WorkerHandler) sessionTaskRows(workerID, sid string) jsonx.Array {
	arr := jsonx.NewArray()
	// 【发送前清理的判据】只有「无任何产出」的空壳任务才允许被自动删除，
	// 已有 assistant 回复 / 气泡的任务必须保留其 messages（会话上下文）与 chat_events。
	withOutput := h.tasks.TaskIDsWithOutput(sid)
	tasks := h.tasks.ListBySession(workerID, sid)
	revertible := h.revertibleRoots(sid, tasks)
	for _, t := range tasks {
		obj := t.ToJSON()
		// nil map = 这次读不出来（DAO 用「返回 nil」与「返回空集」区分，见 TaskIDsWithOutput）。
		// 此时**不下发这个键**：下发 false 会被前端当成「空壳任务」并在下次发送时删除，
		// 连带级联删掉它的 messages 与 chat_events；缺键才是前端约定的保守口径（视为有产出、不删）。
		if withOutput != nil {
			obj.Put("hasOutput", withOutput[t.ID])
		}
		// 回退按钮只在「这条链真有基准快照可回」时出现。判据是数据侧的（快照在不在），
		// 与本机有没有 git 无关 —— 后者由 /workspace 的 git 字段整类决定按钮画不画。
		// 键取链根：评审修订子任务与根任务回退的是同一份基准，两行的取值必须一致。
		obj.Put("canRevert", revertible[revertRootOf(t)])
		// 若该任务正被工作室评审，把评审周期状态透传给前端，任务列表可显示「审核中/修订中」而非「已完成」。
		if h.cycles != nil {
			cycle, err := h.cycles.FindByTask(t.ID)
			if err == nil && cycle != nil {
				obj.Put("reviewCycleStatus", cycle.Status)
				obj.Put("reviewCycleRound", cycle.Round)
			}
		}
		// failed 任务附带失败详情（最新一次 agentloop run 的 error_msg），供前端「失败」徽章点击展开。
		attachFailReason(h.loopRuns, obj, t.ID, t.Status)
		arr.Add(obj)
	}
	return arr
}

// revertRootOf 该任务所在链的链根：优先冗余列，历史数据未回填时按自身算（回退就是回退自己这一轮）。
func revertRootOf(t *daosvc.TaskRow) string {
	if t.RootTaskID != "" {
		return t.RootTaskID
	}
	return t.ID
}

// revertibleRoots 一次读全会话轮次，标出「哪些链根有基准快照可回」。
//
// 为什么按整会话算一遍而不是每行问一次：任务列表一屏就有十几行，逐行查库就是 N+1，
// 而 basisOf 那份精确判据（整条链的路径并集）需要的正是同一批数据。
// 这里只问「这一轮有没有记下路径」——路径为空的那一条即使回退也是空转，
// 与其给一个点开是空表的按钮，不如不画。
func (h *WorkerHandler) revertibleRoots(sid string, tasks []*daosvc.TaskRow) map[string]bool {
	out := map[string]bool{}
	if h.conversations == nil {
		return out
	}
	id2root := make(map[string]string, len(tasks))
	for _, t := range tasks {
		id2root[t.ID] = revertRootOf(t)
	}
	for _, r := range h.conversations.ListRoundSnaps(sid) {
		root, known := id2root[r.TaskID]
		if known && !out[root] && len(roundFilePaths(r.FilesJSON)) > 0 {
			out[root] = true
		}
	}
	return out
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
	//
	// 这次读**判不掉就不删**（fail closed）：原先写成 `rerr == nil && len(runs) > 0`，读库失败会被
	// 当成「没有评审跑次」直接往下走删除 —— 于是「保护历史」这条规则在 DB 抖动的瞬间正好失效，
	// 而用户看到的是一次普通删除。
	if h.owner.reviewerRuns != nil {
		runs, rerr := h.owner.reviewerRuns.ListByTask(taskId)
		if rerr != nil {
			log.Error("删除任务前读取评审跑次失败 task=" + taskId + ": " + rerr.Error())
			c.Fail(500, common.CodeInternal, "无法确认该任务的评审历史，已放弃删除以避免误删历史")
			return nil
		}
		if len(runs) > 0 {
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
	// derr 要分叉：`derr == nil && n > 0` 那个写法把「删失败」与「本来就没得删」画等号，
	// 于是任务行已消失、run 却留在库里，而这些 run 的 task_id 从此指向一条不存在的任务。
	if h.owner.loopEngine != nil {
		if n, derr := h.owner.loopEngine.DeleteRunsByTaskID(taskId); derr != nil {
			log.Error("级联删除 agentloop 运行记录失败 task=" + taskId + ": " + derr.Error())
		} else if n > 0 {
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
	// 与节点执行明细的 root_task_id 链过滤口径一致。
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
