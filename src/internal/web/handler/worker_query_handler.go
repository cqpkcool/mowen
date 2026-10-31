package handler

import (
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// WorkerQueryHandler worker 数据查询路由（非聊天）：消息、历史、清空、调用追踪、待办、上下文用量。
// 对应 Java com.mowen.chatroom.web.handler.WorkerQueryHandler。
type WorkerQueryHandler struct {
	owner *WorkerHandler
}

func NewWorkerQueryHandler(owner *WorkerHandler) *WorkerQueryHandler {
	return &WorkerQueryHandler{owner: owner}
}

func (h *WorkerQueryHandler) register(r *services.Router) {
	for _, p := range PREFIXES {
		r.Get(p+"/:id/messages", h.messages)
		r.Delete(p+"/:id/pending-tasks/:taskId", h.deletePending)
		r.Get(p+"/:id/running-tasks", h.running)
		r.Get(p+"/:id/session-tasks", h.sessionTasks)
		r.Delete(p+"/:id/session-tasks/:taskId", h.deleteSessionTask)
		r.Get(p+"/:id/session-tasks/:taskId/artifacts", h.taskArtifacts)
		r.Get(p+"/:id/chat-history", h.history)
		r.Post(p+"/:id/clear-context", h.clear)
		r.Get(p+"/:id/round-traces", h.roundTraces)
		r.Get(p+"/:id/context-usage", h.contextUsage)
		r.Post(p+"/:id/compact-now", h.compactNow)
		r.Get(p+"/:id/context-compactions", h.contextCompactions)
		r.Get(p+"/:id/context-folded", h.contextFolded)
		r.Post(p+"/:id/context-restore", h.contextRestore)
		r.Get(p+"/:id/context-messages", h.contextMessages)
		r.Post(p+"/:id/context-message-update", h.contextMessageUpdate)
		r.Post(p+"/:id/context-message-add", h.contextMessageAdd)
		r.Post(p+"/:id/context-message-remove", h.contextMessageRemove)
		r.Post(p+"/:id/context-message-delete", h.contextMessageDelete)
		r.Post(p+"/:id/context-message-trim", h.contextMessageTrim)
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

// history 刷新/切会话时聊天区的唯一历史读口。对外信封见 historyPageEnvelope。
//
// 分页口径：limit>0 只取最新一页（硬天花板 limit 行，页边界可切在一轮中间），before 是上一次返回的 olderThan 游标
// （上翻取更旧的一页）。limit<=0 保持旧口径 = 整段历史，供不带 limit 的调用方与兜底路径使用。
// 会话为空时回退到按 worker 查跨会话消息 —— 那条路没有 seq 游标语义（它是按 created_at 排的），
// 因此一律报 hasOlder=false，前端因此不会在它上面循环上翻。
//
// 【安全】请求点名了 sessionId 就必须过 historySessionVisible 这道归属闸：本端点是「刷新 + 翻页」
// 唯一的读口，而消息行不带 worker_id，闸门只能落在会话行上（三分支的理由见那道闸的注释）。
func (h *WorkerQueryHandler) history(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.QOr("sessionId", c.Q("session_id"))
	// explicit 要单独记下来：没点名会话时走的是「按 worker 查跨会话消息」那条兜底路，它天生
	// 没有归属可判（默认会话是惰性创建的，首次对话前那一行根本不存在）。给这条也上闸 =
	// 新建的 worker 一进页面就拿到空历史。
	explicit := !isBlank(sid)
	if !explicit {
		sid = h.owner.defaultSessionId(w)
	}
	limit := c.QInt("limit", 0)
	before := c.QInt("before", 0)
	var items jsonx.Array
	hasOlder := false
	switch {
	case isBlank(sid):
		items = h.owner.historyJsonByWorker(w.ID)
	case explicit && !h.owner.historySessionVisible(w, sid):
		// 点名了会话却取不到可见的行（已被清掉 / 软删）⇒ 空页。越权那一半在闸里直接 403，
		// 走不到这里；两条都不许把别人的或已消失的会话内容画进当前 worker 的聊天区。
		items = jsonx.NewArray()
	case limit > 0:
		items, hasOlder = h.owner.historyJsonPage(sid, before, limit)
	default:
		items = h.owner.historyJson(sid, 0, 0)
	}
	c.Ok(historyPageEnvelope(items, hasOlder, sid))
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
	// 收集本会话关联的上传附件文件名，清空消息/任务之前先盘点（删完就查不到引用了）。
	// 跨 messages 与 tasks 一并去重，清场时把磁盘上的孤儿文件一并删掉。
	uploadNames := map[string]bool{}
	for _, n := range h.owner.conversations.SessionUploadFiles(sid) {
		uploadNames[n] = true
	}
	for _, n := range h.owner.tasks.SessionUploadFiles(w.ID, sid) {
		uploadNames[n] = true
	}
	h.owner.deleteUploadFiles(uploadNames)
	h.owner.memory.Clear(sid)
	// 级联清理：清空会话时一并删除关联的 agentloop 运行记录。
	// 任务产生的 run 按 task_id 逐个删除；手动运行产生的 run（task_id 为空）按 node_runs.session_id 删除。
	// derr 必须分叉处理而不是 `derr == nil && n > 0`：那种写法把「删失败」和「本来就没得删」画等号，
	// 于是会话已清空而 run 残留时，库里留下一批指向不存在任务的运行记录，且无人知道是哪一次清的场。
	taskList := h.owner.tasks.ListBySession(w.ID, sid)
	if h.owner.loopEngine != nil {
		for _, t := range taskList {
			n, derr := h.owner.loopEngine.DeleteRunsByTaskID(t.ID)
			if derr != nil {
				log.Error("级联删除 agentloop 运行记录失败 task=" + t.ID + ": " + derr.Error())
				continue
			}
			if n > 0 {
				log.Info("级联删除 agentloop 运行记录 task=" + t.ID + " runs=" + itoa(n))
			}
		}
		if n, derr := h.owner.loopEngine.DeleteRunsBySessionID(sid); derr != nil {
			log.Error("级联删除 agentloop 运行记录(按会话)失败 sid=" + sid + ": " + derr.Error())
		} else if n > 0 {
			log.Info("级联删除 agentloop 运行记录(按会话) sid=" + sid + " runs=" + itoa(n))
		}
	}
	h.owner.tasks.DeleteBySession(w.ID, sid)
	log.Info("清空会话 " + sid)
	c.OkEmpty()
	return nil
}

// dock「AI自主规划列表」面板与它的 GET /:id/todo-list 端点已删除（2026-09-24）：
// 同一份清单在步骤芯片与进度条步骤段上已有显示面，且两者都从消息里的 tool_calls 现推，
// 不需要第二次读库。todo_write 工具保留（清单回喂给模型），但它此前落的那张 todos 表
// 从来没有读者，已于 v12 删除。

// ------------------------------------------------------------ 上下文用量

// contextUsage 「上下文用量」面板的唯一数据源：messages_compactions 里这个会话的那一行（方案 §4）。
//
// 这里**不再现算任何一个数**。过去这个端点自己扫 messages 表数字符、把工具段写成
// 「对话消息 × 30%」、把连接器段硬编码成 0、再用 charToToken=2.5 把字符换算成第三套 token——
// 于是截图上「内容占用 50.4%」和顶部「59.9%」两个数都算得对，两个都没法拿来决策（§1 V-4）。
// 现在整份请求在提交前那一刻被量过一次（compaction.CompressForSubmit 落这一行），一次主键查询读全。
//
// 没有这一行就是**没有读数**，如实返回 available=false：端点失败或无数据时前端过去会退回
// 本地兜底估算，面板上看不出那是兜底数，读的人和判据都以为量到了东西。
func (h *WorkerQueryHandler) contextUsage(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.QOr("sessionId", c.Q("session_id"))
	if isBlank(sid) {
		sid = h.owner.defaultSessionId(w)
	}
	row := h.owner.conversations.GetContextUsage(sid)
	result := jsonx.NewObject()
	// 压缩前后对比那个入口要不要露出来，由这两个数决定（都为零就没有可看的东西）：
	//   · outOfContext —— 当前有几条已移出上下文（逐条原文与恢复长在 context-folded）；
	//   · compactionCount —— 这个会话压过几次。只看上一个会漏掉「压过、但全被放回了」那种会话。
	// 两个都是 COUNT，挂在本接口这一支按秒轮询的读上；逐条原文那一支只在弹窗打开时才读。
	outOfContext := h.owner.conversations.CountOutOfContext(sid)
	compactionCount := h.owner.conversations.CountCompactions(sid)
	if row == nil {
		result.Put("available", false)
		result.Put("outOfContext", outOfContext)
		result.Put("compactionCount", compactionCount)
		result.Put("detail", "这个会话还没有用量读数：面板上每一格都来自某一次真实提交前量出的整份请求，一次都没提交过就没有数。")
		result.Put("categories", jsonx.NewArray())
		c.Ok(result)
		return nil
	}
	// 分段读数与 est_before 出自同一次组装、同一个估算器 ⇒ Σ 分段必须严格相等（方案 §4 自证断言 1）。
	// 不等就是接线错（某一段被换成了另一份数据），交给面板挂异常标记，而不是在这里悄悄抹平。
	// 整串只解析一次：下面 `segments` 那一格与这里的累加必须是**同一份**分段，解析两遍等于
	// 让自证断言拿一份数据和它自己的副本比 —— 谁都发现不了错。
	segs := jsonx.ParseArray(row.SegmentsJSON)
	segTok, segChars := map[string]int{}, map[string]int{}
	sumTok, sumChars := 0, 0
	for _, o := range segs.Objects() {
		k := o.Str("key")
		segTok[k], segChars[k] = o.Int("tokens"), o.Int("chars")
		sumTok += segTok[k]
		sumChars += segChars[k]
	}
	result.Put("available", true)
	result.Put("sessionId", row.SessionID)
	result.Put("outOfContext", outOfContext)
	result.Put("compactionCount", compactionCount)
	// 顶部百分比：分子是真 tokenizer 吐回的 sent_tokens，分母是**当时**落库的窗口。
	// 分母不落库的话，事后换模型或改配置再解释这张历史读数会得出另一个百分比。
	result.Put("totalTokens", row.WindowTokens)
	result.Put("maxTokens", row.WindowTokens)
	result.Put("sentTokens", row.SentTokens)
	// sentSource 只有两个值：真有过 provider 回传是 "usage"，否则 "none"（不再有第三套估算口径）。
	result.Put("sentSource", boolString(row.SentTokens > 0, "usage", "none"))
	result.Put("usedTokens", row.EstBefore) // 整份请求口径的估算（含 tools 与系统块）
	result.Put("estAfter", row.EstAfter)
	result.Put("threshold", row.Threshold)
	result.Put("compressCount", row.CompressCount)
	result.Put("lastStage", row.LastStage)
	result.Put("truncated", row.Truncated)
	result.Put("beforeJson", row.BeforeJSON)
	result.Put("afterJson", row.AfterJSON)
	result.Put("updatedAt", row.UpdatedAt)
	result.Put("segmentsOk", row.WindowTokens > 0 && sumTok == row.EstBefore)
	result.Put("segments", segs)
	result.Put("totalChars", sumChars)
	comp := jsonx.NewObject()
	comp.Put("count", row.CompressCount)
	comp.Put("lastStage", row.LastStage)
	comp.Put("estBefore", row.EstBefore)
	comp.Put("estAfter", row.EstAfter)
	comp.Put("threshold", row.Threshold)
	comp.Put("truncated", row.Truncated)
	comp.Put("updatedAt", row.UpdatedAt)
	result.Put("compression", comp)
	result.Put("categories", h.usageCategories(w, row.WindowTokens, segTok, segChars))
	c.Ok(result)
	return nil
}

// usageCategories 面板那六格。五格有真读数（提交前那一刻逐段量出来的），一格刻意留 null：
//   - 「连接器及 MCP」——MCP 工具声明本来就在请求的 tools 数组里，已并入工具段，再单列一次就是重复计数。
//
// null 而不是 0：0 是「量出来就是 0」，null 才是「这一格没有读数」。过去这两格一个硬编码 0、
// 一个按 msgChars×30% 编出来，五格里两格是假的，而面板上看不出哪两格是。
//
// 「技能」那一格原本是 2026-09 之前留下的错位：它显示的文本是 `workers.user_memory`（界面上叫
// 「用户记忆」，与技能无关），却同时写着「这一列不随请求发出、清空它不会改变水位」。
// 用户记忆现在每次调用都作为独立 system 块前置注入，那句话成了假的——所以这一格改名并接上真读数。
// 读数取自分段行（本次提交**实际发出的那一份**），不是 `w.UserMemory` 字段本身：
// 该字段留空时注入的是全局默认记忆（ai.worker.defaults.userMemory），按字段量会显示 0，
// 而模型实际收到的那份是全局默认——「面板说没花钱、请求里全是钱」正是这格存在的反例。
func (h *WorkerQueryHandler) usageCategories(w *daosvc.Worker, window int,
	segTok, segChars map[string]int) jsonx.Array {
	// textPreview 只服务「分类详情」弹窗（它要给人看一眼原文长什么样），
	// 不参与任何读数。整份请求的原文在同一次的 before_json / after_json 里。
	// 这条端点是被前端按 1.5 秒节流轮询的，所以预览只读 content 那一列：
	// 旧写法 ListByWorker(w.ID, 500) 把 500 条整行（含五坨 JSON）读出来，只为留最后一条非空正文。
	sysPreview := truncatePreview(w.SystemPrompt, 300)
	skillPreview := truncatePreview(w.UserMemory, 300)
	msgPreview := truncatePreview(h.owner.conversations.LastContentByWorker(w.ID), 300)
	cat := func(key, label, color, source string, hasReading bool, tokens, chars int, preview string) jsonx.Object {
		o := jsonx.NewObject()
		o.Put("name", key)
		o.Put("label", label)
		o.Put("color", color)
		if hasReading && window > 0 {
			o.Put("tokens", tokens)
			o.Put("chars", chars)
			o.Put("pct", float64(tokens)*100.0/float64(window)) // 与顶部同一分母
		} else {
			o.Put("tokens", nil)
			o.Put("chars", nil)
			o.Put("pct", nil)
		}
		o.Put("source", source)
		if preview != "" {
			o.Put("textPreview", preview)
		}
		return o
	}
	arr := jsonx.NewArray()
	arr.Add(cat(buildmessage.SegmentSystem, "系统提示词", "#4FC3F7",
		"本次提交里那条系统块：起点是 `workers.system_prompt`（可在「员工运行参数 → 系统提示词」改，画布节点可逐节点覆盖），压缩过的那一轮还会带上 `[历史摘要]`。",
		true, segTok[buildmessage.SegmentSystem], segChars[buildmessage.SegmentSystem], sysPreview))
	arr.Add(cat(buildmessage.SegmentTools, "工具及子智能体", "#FFB74D",
		"本次请求 `tools` 数组的全量声明（内置工具 + 子智能体 + MCP 工具，按当次启用状态组装）。它每次都完整发出去，判据过去看不见它——真实用量与水位对不上的主要来源。",
		true, segTok[buildmessage.SegmentTools], segChars[buildmessage.SegmentTools], ""))
	arr.Add(cat(buildmessage.SegmentMessage, "对话消息", "#BA68C8",
		"`messages` 表的历史正文与 `tool_calls`。**不含**下面两行的注入块：那两类只活在本次请求里，不落库、不写回 messages，所以单独计量。",
		true, segTok[buildmessage.SegmentMessage], segChars[buildmessage.SegmentMessage], msgPreview))
	arr.Add(cat(buildmessage.SegmentUserMemory, "用户记忆", "#AED581",
		"`[用户记忆 · 用户设定]` 块：起点是 `workers.user_memory`（界面「用户记忆」那一栏），**留空时继承全局默认** `ai.worker.defaults.userMemory`。每次模型调用都前置注入，超出预算会截断并留下可见标记。开关：`ai.context.userMemoryEnabled`（员工可在运行参数局部覆盖）。",
		true, segTok[buildmessage.SegmentUserMemory], segChars[buildmessage.SegmentUserMemory], skillPreview))
	arr.Add(cat(buildmessage.SegmentMemory, "记忆注入", "#90A4AE",
		"`[长期记忆]` 锚点块（原始需求 + 用户约束原句 + 会话实体）与 `[召回记忆]` 片段块。同样每次调用都注入、不写回 messages。开关：`ai.context.anchorEnabled` / `ai.context.recallEnabled`。",
		true, segTok[buildmessage.SegmentMemory], segChars[buildmessage.SegmentMemory], ""))
	arr.Add(cat("connectors", "连接器及MCP", "#4DD0E1",
		"无独立读数：MCP 工具就是 `tools` 数组的一部分，已并入「工具及子智能体」段。工具**调用结果**的原文在 `messages` 的 tool 角色消息里，也已并入对话消息段。",
		false, 0, 0, ""))
	return arr
}

// boolString 二选一（避免为两处读数在响应里塞一个语义模糊的布尔）。
func boolString(cond bool, on, off string) string {
	if cond {
		return on
	}
	return off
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
