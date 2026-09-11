package handler

import (
	"runtime"
	"strconv"
	"strings"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/chat"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
	msvc "github.com/mowen/mowen-go/src/internal/memory/services"
	revdao "github.com/mowen/mowen-go/src/internal/reviewer/dao"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// PREFIXES worker 路由前缀（历史别名 /api/ai/employees 已废弃移除）。
var PREFIXES = []string{"/api/ai/workers"}

// MAX_TASKS_PER_WORKER 单 worker 在内存保留的最近任务数（内部安全上限，非配置项）。
const MAX_TASKS_PER_WORKER = 50

// WorkerHandler worker（单聊）HTTP 层入口与协调器，同时是 chat.ChatEngineOwner 的实现（桥接）。
// 对应 Java com.mowen.chatroom.web.handler.WorkerHandler。
type WorkerHandler struct {
	config            cfg.ConfigService
	modelConfigs      daosvc.IModelConfigDao
	workers           daosvc.IWorkersDao
	sessions          daosvc.IWorkerSessionDao
	conversations     daosvc.IConversationDao
	memory            msvc.MemoryStore
	agent             agentsvc.Agent
	cancels           *chat.CancelRegistry
	tasks             daosvc.ITaskDao
	cycles            daosvc.IReviewCycleDao
	reviewerRuns      revdao.ReviewerRunDao
	reviewerDecisions revdao.ReviewerDecisionDao
	reviewerDao       revdao.ReviewerDao

	bus        *chat.SessionOutputBus
	dispatcher *chat.ChatSessionManager
	events     *common.WebEventBus

	// loopEngine worker agent loop 编排引擎（worker agent loop 画布驱动用）。为 nil 时聊天走内置 loop。
	loopEngine *loopsvc.Engine

	// chatHandler 对话 handler（由 Register 构造并持有）。
	chatHandler *ChatHandler

	// teamMembers 团队成员（worker）关系 DAO，仅用于 worker 删除前的引用预检。
	// 可为 nil（未装配团队模块时跳过预检，退化为 SQLite 外键 RESTRICT 报错）。
	teamMembers daosvc.ITeamMemberDao

	// loopRuns agentloop 运行记录 DAO，仅用于任务列表给 failed 任务附带失败详情（error_msg）。
	// 可为 nil（未装配时失败徽章点击显示兜底文案）。
	loopRuns loopdao.LoopRunDao
}

// SetTeamMembers 注入团队成员关系 DAO，使 worker 删除前能预检「是否仍属于某团队」。
// 由 factory 在装配点调用；不调用即退化为不预检。
func (h *WorkerHandler) SetTeamMembers(d daosvc.ITeamMemberDao) { h.teamMembers = d }

// SetLoopRunDao 注入 agentloop 运行记录 DAO，供任务列表给 failed 任务附带失败详情。
// 由 factory 在装配点调用；不调用时失败徽章点击显示兜底文案。
func (h *WorkerHandler) SetLoopRunDao(d loopdao.LoopRunDao) { h.loopRuns = d }

// attachFailReason 给任务 JSON 附上失败详情：最新一次 agentloop run 的 error_msg。
// 仅 failed 任务查库（N+1 可接受：单会话 failed 任务通常个位数；ListBySession 已物化切片，不在 rows.Next 内查库，
// 不触碰「SQLite 单连接 rows.Next 内禁 Query」红线）。
func attachFailReason(runs loopdao.LoopRunDao, obj jsonx.Object, taskID, status string) {
	if runs == nil || status != "failed" || obj == nil || taskID == "" {
		return
	}
	rs, err := runs.ListByTaskID(taskID)
	if err != nil || len(rs) == 0 {
		// 无运行记录（如 loop 启动前就失败）或查询失败：交给前端显示兜底文案。
		return
	}
	r := rs[0] // ListByTaskID 按 started_at 降序，首条即最新
	msg := strings.TrimSpace(r.ErrorMsg)
	if msg == "" {
		return
	}
	// 截断超长错误（服务端堆栈/响应体可能极大），面板内可滚动，无需全文。
	if len(msg) > 4000 {
		msg = msg[:4000] + "\n…（已截断）"
	}
	obj.Put("errorMsg", msg)
	obj.Put("failRunId", r.ID)
	obj.Put("failRunStatus", r.Status)
	obj.Put("failEndedAt", r.EndedAt)
}

// checkWorkerNotInTeam 预检 worker 是否仍是某团队成员。
//
// team_members.worker_id 对 workers(id) 是 ON DELETE RESTRICT，直接删只会撞 SQLite 的
// "FOREIGN KEY constraint failed"（前端不可读）。这里提前拦下并返回可操作的业务错误：
// 既不级联删团队（设计文档 §7 验收标准 5），也不把裸数据库错误抛给用户。
// teamMembers 未装配（团队模块未启用）或 worker 未被任何团队引用时返回 nil。
func (h *WorkerHandler) checkWorkerNotInTeam(wid string) error {
	if h.teamMembers == nil || wid == "" {
		return nil
	}
	if n := len(h.teamMembers.ListByWorker(wid)); n > 0 {
		return common.ErrInUse("该 worker 仍属于 " + strconv.Itoa(n) + " 个团队，请先从团队中移除后再删除")
	}
	return nil
}

var _ chat.ChatEngineOwner = (*WorkerHandler)(nil)

// NewWorkerHandler 构造并装配生产-消费引擎（bus / cancels / dispatcher）。
// bus 由 cmd/server 装配点创建并注入（与 ReviewerRunService 共用同一实例），为 nil 时内部新建（兼容测试）。
func NewWorkerHandler(bus *chat.SessionOutputBus,
	config cfg.ConfigService,
	modelConfigs daosvc.IModelConfigDao,
	workers daosvc.IWorkersDao,
	sessions daosvc.IWorkerSessionDao,
	conversations daosvc.IConversationDao,
	memory msvc.MemoryStore,
	agent agentsvc.Agent,
	tasks daosvc.ITaskDao,
	cycles daosvc.IReviewCycleDao,
	reviewerRuns revdao.ReviewerRunDao,
	reviewerDecisions revdao.ReviewerDecisionDao,
	reviewerDao revdao.ReviewerDao,
	events *common.WebEventBus) *WorkerHandler {
	if bus == nil {
		bus = &chat.SessionOutputBus{}
	}
	h := &WorkerHandler{
		config:            config,
		modelConfigs:      modelConfigs,
		workers:           workers,
		sessions:          sessions,
		conversations:     conversations,
		memory:            memory,
		agent:             agent,
		tasks:             tasks,
		cycles:            cycles,
		reviewerRuns:      reviewerRuns,
		reviewerDecisions: reviewerDecisions,
		reviewerDao:       reviewerDao,
		events:            events,
	}
	h.bus = bus
	h.cancels = chat.NewCancelRegistry()
	h.dispatcher = chat.NewChatSessionManager(h, h.bus, maxInt(4, runtime.NumCPU()))
	h.dispatcher.SetEventBus(events)
	return h
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

// Bus 暴露出站总线（供 ChatHandler 订阅）。
func (h *WorkerHandler) Bus() *chat.SessionOutputBus { return h.bus }

// Dispatcher 暴露调度器（供 TaskHandler / 子 handler 调用）。
func (h *WorkerHandler) Dispatcher() *chat.ChatSessionManager { return h.dispatcher }

// EventBus 暴露 web 事件总线（供子 handler 发布事件）。
func (h *WorkerHandler) EventBus() *common.WebEventBus { return h.events }

// SetLoopEngine 注入 worker agent loop 编排引擎（worker agent loop 画布驱动用）。
// 为 nil 时聊天走内置 loop，行为等同未接入 agent loop 引擎。
func (h *WorkerHandler) SetLoopEngine(e *loopsvc.Engine) { h.loopEngine = e }

// RunChat 实现 chat.ChatEngineOwner：执行一次 worker 对话。
// 若 worker 配置了启用的 agent loop 画布，则按画布驱动（model/tools/judge/branch/validate 节点），
// 否则回退内置 loop（DefaultAgent.Run）。这是「聊天主链路切到 agent loop 引擎」的唯一接入点。
func (h *WorkerHandler) RunChat(workerID, sid string, req *agentsvc.AgentRequest, listener agentsvc.AgentListener) *agentsvc.ChatResult {
	if h.loopEngine == nil {
		return h.agent.Run(req, listener)
	}
	// 停止信号：worker 被取消时关闭 cancelCh，引擎据此中断当前节点。
	cancelCh := make(chan struct{})
	done := make(chan struct{})
	go func() {
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if h.cancels.Cancelled(workerID, sid) {
					close(cancelCh)
					return
				}
			}
		}
	}()
	publish := func(e agentsvc.AgentEvent) { listener.OnEvent(e) }
	run, err := h.loopEngine.RunForWorker(workerID, req.UserText, sid, loopsvc.RunOptions{
		CancelCh:      cancelCh,
		Publish:       publish,
		Images:        req.Images,
		Attachments:   req.Attachments,
		UserPersisted: req.UserPersisted,
		Stream:        req.Stream, // 透传聊天流式偏好：引擎据此走 ChatStream 逐 token 推送
		TaskID:        req.TaskID, // 透传任务 id：引擎写入 LoopRun.TaskID，供删除任务/清空会话级联清理
	})
	close(done)
	if err == loopsvc.ErrLoopDisabled {
		// 画布未启用 / 不存在 / 关闭：回退内置 loop，行为等同未接入引擎。
		return h.agent.Run(req, listener)
	}
	runID := ""
	if run != nil {
		runID = run.ID
	}
	if err != nil {
		listener.OnEvent(agentsvc.NewAgentEvent(agentsvc.ERROR, jsonx.NewObject().Put("message", err.Error())))
		return &agentsvc.ChatResult{Success: false, Error: err.Error(), SessionID: sid, AgentLoopRunID: runID}
	}
	if run.Status != loopdao.LoopStatusDone {
		if h.cancels.Cancelled(workerID, sid) {
			// 用户主动「停止」：引擎以 aborted 收尾属预期结果，不算异常。
			// 这里不下发 ERROR 气泡——否则前端在「已停止」之后还会多出一条「运行未正常完成」的
			// 错误提示。任务终态由调度器按取消标记置为 stopped（runOne 的 defer 优先判定取消）。
			return &agentsvc.ChatResult{
				Success:        false,
				Error:          "用户已停止",
				Content:        run.LastOutput,
				SessionID:      sid,
				ExitCondition:  agentsvc.EXIT_CANCELLED,
				AgentLoopRunID: runID,
			}
		}
		// loop 引擎异常结束（error / aborted / limit）但 err==nil → 透传 run.ErrorMsg，
		// 并派发 ERROR 事件让 SSE 推到前端，避免 UI 静默「无回复」（根因 #2）。
		msg := run.ErrorMsg
		if msg == "" {
			msg = "agent loop 运行未正常完成（status=" + run.Status + "）"
		}
		listener.OnEvent(agentsvc.NewAgentEvent(agentsvc.ERROR, jsonx.NewObject().Put("message", msg)))
		return &agentsvc.ChatResult{
			Success:        false,
			Error:          msg,
			Content:        run.LastOutput,
			SessionID:      sid,
			ExitCondition:  agentsvc.EXIT_STOP,
			AgentLoopRunID: runID,
		}
	}
	return &agentsvc.ChatResult{
		Success:        true,
		Content:        run.LastOutput,
		SessionID:      sid,
		ExitCondition:  agentsvc.EXIT_STOP,
		AgentLoopRunID: runID,
	}
}

// ChatHandler 取对话 handler（Register 之后可用），供装配层桥接调度钩子。
func (h *WorkerHandler) ChatHandler() *ChatHandler { return h.chatHandler }

// ReviewerDao 暴露评审员 DAO（供 StatusStreamHandler 组装 SSE 数据推送）。
func (h *WorkerHandler) ReviewerDao() revdao.ReviewerDao { return h.reviewerDao }

// WorkersDao workers 表 DAO 访问器（agent loop 画布新建节点时复制 worker 配置用）。
func (h *WorkerHandler) WorkersDao() daosvc.IWorkersDao { return h.workers }

// PublishEvent 发布一条 web 事件。事件总线未注入、或 owner 为 nil（单测隔离场景）时静默跳过。
func (h *WorkerHandler) PublishEvent(ev common.WebEvent) {
	if h == nil || h.events == nil {
		return
	}
	h.events.Publish(ev)
}

// ResumeAll 重启续跑未完成任务。
func (h *WorkerHandler) ResumeAll() { h.dispatcher.ResumeAll() }

// Shutdown 关闭任务线程池并清空内存态（由 WebServer.Stop 钩子调用）。
func (h *WorkerHandler) Shutdown() {
	h.dispatcher.Shutdown()
	h.bus.ClearAll()
	log.Info("WorkerHandler 已关闭任务线程池")
}

// Register 编排注册各子 handler。
// 注意：状态流路由（字面段 status-stream）必须注册在 GET /:id 通配之前，
// 否则 /api/ai/workers/status-stream 会被 :id 捕获为 workerId 而 404。
func (h *WorkerHandler) Register(r *services.Router) {
	NewStatusStreamHandler(h).register(r)
	NewWorkerCrudHandler(h).register(r)
	h.chatHandler = NewChatHandler(h)
	h.chatHandler.register(r)
	NewWorkerQueryHandler(h).register(r)
	NewTaskHandler(h).register(r)
	NewSessionHandler(h).register(r)
	NewFileHandler(h).register(r)
	NewBackgroundTaskHandler(h).register(r)
}

// ------------------------------------------------------------ ChatEngineOwner

func (h *WorkerHandler) AppendUserMessage(sessionID, text string, images []model.ImageRef, attachments []jsonx.Object) string {
	return h.memory.AppendUser(sessionID, text, images, attachments)
}

func (h *WorkerHandler) SetMessageSource(id, source, sourceName string) {
	h.conversations.SetMessageSource(id, source, sourceName)
}

func (h *WorkerHandler) Agent() agentsvc.Agent { return h.agent }

func (h *WorkerHandler) Cancels() *chat.CancelRegistry { return h.cancels }

// SetReviewAsync 注入评审调度是否异步剥离 drain（P1-4）。由 main 在 web.Create 后按 config.ReviewAsync() 调用，
// 转发到 dispatcher（ChatSessionManager），决定评审链在 drain 内同步跑还是交给独立评审池。
func (h *WorkerHandler) SetReviewAsync(on bool) {
	if h.dispatcher != nil {
		h.dispatcher.SetReviewAsync(on)
	}
}

func (h *WorkerHandler) Tasks() daosvc.ITaskDao { return h.tasks }

func (h *WorkerHandler) Conversations() daosvc.IConversationDao { return h.conversations }

func (h *WorkerHandler) Config() cfg.ConfigService { return h.config }

// EffectiveConfig 解析某 worker 生效配置：全局默认叠加该 worker 的局部覆盖（workers.config）。
// 覆盖层只读字段（路径 / 端口）始终取全局；可编辑运行期参数（队列上限 / 上下文预算 / 循环轮数 / 默认模式等）优先取 worker 覆盖。
// 某 worker 的覆盖只影响自身配置视图，不会改写全局，也不会泄漏到其它 worker。
func (h *WorkerHandler) EffectiveConfig(workerID string) cfg.ConfigService {
	if w, err := h.workers.FindByID(workerID); err == nil && w != nil {
		return h.workerConfig(w)
	}
	return h.config
}

// workerConfig 构造某 worker 的生效配置视图（全局默认 + 该 worker 局部覆盖）。
func (h *WorkerHandler) workerConfig(w *daosvc.Worker) cfg.ConfigService {
	return cfg.NewMergedConfig(h.config, w.ConfigJSON())
}

func (h *WorkerHandler) Memory() msvc.MemoryStore { return h.memory }

// RequestFromTask 由持久化任务记录重建一次对话请求。返回 nil 表示无法重建。
func (h *WorkerHandler) RequestFromTask(task *daosvc.TaskRow) *agentsvc.AgentRequest {
	w, err := h.workers.FindByID(task.WorkerID)
	if err != nil || w == nil {
		return nil
	}
	s, err := h.sessions.FindByID(task.SessionID)
	if err != nil || s == nil {
		return nil
	}
	modelCfg := h.workerModelConfig(w)
	req := &agentsvc.AgentRequest{
		Worker:   w,
		Session:  s,
		UserText: task.UserText,
		Images:   parseImagesJSON(task.ImagesJS),
		Model:    modelCfg,
		Mode:     firstNonBlank(task.Mode, firstNonBlank(s.Mode, w.Mode, h.workerConfig(w).DefaultMode())),
		Stream:   true,
		TaskID:   task.ID,
	}
	return req
}

func (h *WorkerHandler) defaultModel() cfg.ModelConfig {
	row, err := h.modelConfigs.GetGlobalDefault()
	if err != nil || row == nil {
		return cfg.ModelConfig{}
	}
	return row.ToModelConfig()
}

// workerModelConfig 返回某 worker 的生效模型配置。
//
// 新创建的 worker 持有「默认配置全量快照」的独立副本（model_config 无 inherit 字段），
// 以其自身存储为准。历史数据若仍含 inherit 字段或为空，则回退并合并默认配置，保持兼容
// （独立化迁移前的行为不变）。
func (h *WorkerHandler) workerModelConfig(w *daosvc.Worker) cfg.ModelConfig {
	o := w.ModelConfigJSON()
	// 如果落库值已被掩码占位符污染（如早期 bug 或外部导入），直接清空 key，
	// 避免把 **** 当真实密钥发给模型客户端。用户会收到「模型未配置/401」并重新填写。
	if cfg.IsMaskedKey(o.Str("apiKey")) {
		log.Warnf("worker %s model_config.apiKey 为掩码占位符，已清空，请重新配置真实密钥", w.ID)
		o.Put("apiKey", "")
	}
	if o.Has("inherit") || o.IsEmpty() {
		// 历史数据：保留「合并默认配置」语义（含真实 apiKey）。
		return h.defaultModel().Merge(o)
	}
	// 独立配置：以自身全量快照为唯一来源（空串回退内置缺省）。
	return cfg.DefaultModelConfig().Merge(o)
}

// MergeModelConfig 返回某 worker 的生效模型配置（供工作室评审构造评审委员请求复用员工模型合并逻辑）。
func (h *WorkerHandler) MergeModelConfig(w *daosvc.Worker) cfg.ModelConfig {
	return h.workerModelConfig(w)
}

// ------------------------------------------------------------ 公共助手

func (h *WorkerHandler) mustWorker(c *services.Ctx) *daosvc.Worker {
	id := c.Param("id")
	w, err := h.workers.FindByID(id)
	if err != nil {
		rethrow(err, "查询 worker 失败")
	}
	if w == nil {
		panic(common.ErrNotFound("worker 不存在: " + id))
	}
	return w
}

func (h *WorkerHandler) mustSession(sid string) *daosvc.WorkerSession {
	s, err := h.sessions.FindByID(sid)
	if err != nil {
		rethrow(err, "查询会话失败")
	}
	if s == nil {
		panic(common.ErrNotFound("会话不存在: " + sid))
	}
	return s
}

// mustOwnedSession 取出会话并校验其归属当前 worker。
//
// 【安全】早期多处只用 mustSession（甚至丢弃 mustWorker 的返回值），
// 从不校验 session.WorkerID 与路径里的 workerId 是否一致，
// 导致用 A 的 workerId 就能重命名/删除/清空 B 的会话。凡涉及会话的读写都必须走这里。
func (h *WorkerHandler) mustOwnedSession(c *services.Ctx, w *daosvc.Worker, sid string) *daosvc.WorkerSession {
	s := h.mustSession(sid)
	if w != nil && s.WorkerID != w.ID {
		panic(common.ErrForbidden("会话不属于该 worker: " + sid))
	}
	return s
}

// mustOwnedPendingTask 在**当前 worker 的**待处理队列里定位任务。
//
// 【安全】早期实现把路径参数 taskId 直接交给 tasks.MarkCancelled(taskId)，
// 完全不校验归属，可取消任意 worker 的排队任务。这里改为「先取本 worker 的队列再匹配」，
// 天然的归属校验（ITaskDao 未提供按 id 查询，ListPending 已带 workerID 过滤）。
func (h *WorkerHandler) mustOwnedPendingTask(w *daosvc.Worker, taskID string) *daosvc.TaskRow {
	if taskID == "" {
		panic(common.ErrBadRequest("缺少 taskId"))
	}
	for _, t := range h.tasks.ListPending(w.ID) {
		if t.ID == taskID {
			return t
		}
	}
	panic(common.ErrNotFound("待处理任务不存在: " + taskID))
}

func (h *WorkerHandler) defaultSessionId(w *daosvc.Worker) string {
	if isBlank(w.DefaultSessionID) {
		return common.DefaultSession(w.ID)
	}
	return w.DefaultSessionID
}

// resolveSession 会话解析：未指定用默认会话（惰性创建）；指定但不存在 / 已软删则 404。
func (h *WorkerHandler) resolveSession(w *daosvc.Worker, sessionID, mode string) *daosvc.WorkerSession {
	m := firstNonBlank(mode, firstNonBlank(w.Mode, h.workerConfig(w).DefaultMode()))
	if isBlank(sessionID) {
		def := h.defaultSessionId(w)
		s, _ := h.sessions.FindByID(def)
		if s == nil || s.Deleted() {
			def = common.DefaultSession(w.ID)
			s, _ = h.sessions.FindByID(def)
			if s == nil || s.Deleted() {
				// 空会话必须用确定性默认会话 id 创建，保证消费端与生产端解析到同一会话。
				s2, err := h.sessions.Ensure(def, w.ID, "新会话", m)
				if err != nil {
					rethrow(err, "创建默认会话失败")
				}
				s = s2
			}
		}
		if def != w.DefaultSessionID {
			if err := h.workers.UpdateDefaultSession(w.ID, def); err == nil {
				w.DefaultSessionID = def
			}
		}
		return s
	}
	s, _ := h.sessions.FindByID(sessionID)
	if s == nil {
		panic(common.ErrNotFound("会话不存在: " + sessionID))
	}
	if s.Deleted() {
		panic(common.ErrNotFound("会话已删除: " + sessionID))
	}
	return s
}

// sessionIdOf 仅解析并返回会话 id（不在续连场景下误建消息）。
func (h *WorkerHandler) sessionIdOf(c *services.Ctx, w *daosvc.Worker) string {
	sid := c.Str("sessionId", "session_id")
	if !isBlank(sid) {
		s, _ := h.sessions.FindByID(sid)
		if s == nil {
			panic(common.ErrNotFound("会话不存在: " + sid))
		}
		if s.Deleted() {
			panic(common.ErrNotFound("会话已删除: " + sid))
		}
		return sid
	}
	def := h.defaultSessionId(w)
	s, _ := h.sessions.FindByID(def)
	if s == nil || s.Deleted() {
		def = common.DefaultSession(w.ID)
		if _, err := h.sessions.Ensure(def, w.ID, "新会话",
			firstNonBlank(c.Str("mode"), w.Mode, h.workerConfig(w).DefaultMode())); err != nil {
			rethrow(err, "创建默认会话失败")
		}
	}
	return def
}

// buildRequest 从请求体构建一次对话请求（惰性解析会话、合并模型配置、校验视觉能力）。
func (h *WorkerHandler) buildRequest(c *services.Ctx, w *daosvc.Worker, stream bool) *agentsvc.AgentRequest {
	text := c.Str("message", "content", "text", "task")
	if isBlank(text) {
		panic(common.ErrEmptyMessage())
	}
	s := h.resolveSession(w, c.Str("sessionId", "session_id"), c.Str("mode"))
	modelCfg := h.workerModelConfig(w)
	if !strings.EqualFold(modelCfg.Provider, "mock") && !modelCfg.Usable() {
		panic(common.ErrModelNotConfigured("模型未配置：请先在设置中填写 baseUrl 与 model"))
	}

	images := parseImages(c.Arr("images"))
	if len(images) > 0 && !modelCfg.ImageURLEnabled {
		panic(common.ErrBadRequest("当前模型未开启「视觉 / 图片」能力，无法上传或发送图片。请在模型配置中开启「视觉」后重试。"))
	}

	attachments := parseAttachments(c.Arr("attachments"))
	if len(attachments) > 0 && !modelCfg.ImageURLEnabled {
		hasImage := false
		for _, a := range attachments {
			if a.Str("kind") == "image" {
				hasImage = true
				break
			}
		}
		if hasImage {
			panic(common.ErrBadRequest("当前模型未开启「视觉 / 图片」能力，无法发送图片附件。请在模型配置中开启「视觉」后重试。"))
		}
	}

	req := &agentsvc.AgentRequest{
		Worker:      w,
		Session:     s,
		UserText:    text,
		Images:      images,
		Attachments: attachments,
		Model:       modelCfg,
		Mode:        firstNonBlank(c.Str("mode"), firstNonBlank(s.Mode, w.Mode)),
		Stream:      stream,
		RequestURL:  c.Path,
		HTTPMethod:  c.Method,
		ReceivedRaw: clip(c.RawBody(), 8000),
	}
	return req
}

// historyJson 会话历史（前端 renderHistory / 热重连 history 帧共用）的 JSON 数组。
//
// 走「messages 表行」直接序列化（而非 memory.LoadChatLog → model.ChatMessage）：
// model.ChatMessage 是送给模型的消息结构，没有 source / sourceName 字段，
// 经它中转会把「我发的 / 评审员 XXX 发的」角色标识全部丢掉——刷新页面后评审员反馈气泡
// 退化成一条看不出来源的普通用户消息（需求 8.6：刷新后仍必须能区分角色）。
func (h *WorkerHandler) historyJson(sid string, limit, offset int) jsonx.Array {
	arr := jsonx.NewArray()
	if rows, err := h.conversations.ListHistory(sid, limit, offset); err == nil {
		for _, r := range rows {
			arr.Add(r.ToJSON())
		}
		return arr
	}
	// 兜底：会话表不可用时退回 memory 视图，保证历史不空（此时无角色标识，但内容不丢）。
	for _, m := range h.memory.LoadChatLog(sid) {
		arr.Add(m.ToJSON())
	}
	return arr
}

// historyJsonByWorker 当 sessionId 为空时，回退到按 worker 查全部会话消息（跨会话历史）。
// 解决「切换 worker 后 sessionId 为空导致聊天区空白」的问题。
func (h *WorkerHandler) historyJsonByWorker(workerID string) jsonx.Array {
	arr := jsonx.NewArray()
	if rows, err := h.conversations.ListByWorker(workerID, 500); err == nil {
		for _, r := range rows {
			arr.Add(r.ToJSON())
		}
	}
	return arr
}

// historyForReconnect 热重连历史帧：含历史轮次 + 本轮 user，截断本轮 user 之后的 assistant/tool。
func (h *WorkerHandler) historyForReconnect(sid string) jsonx.Array {
	all := h.historyJson(sid, 0, 0)
	if all.Size() == 0 {
		return all
	}
	lastUser := -1
	for i := 0; i < all.Size(); i++ {
		if all.Obj(i).Str("role") == "user" {
			lastUser = i
		}
	}
	if lastUser >= 0 {
		out := jsonx.NewArray()
		for i := 0; i <= lastUser; i++ {
			out.Add(all.Obj(i))
		}
		return out
	}
	return all
}
