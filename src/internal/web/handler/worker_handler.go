package handler

import (
	"runtime"
	"strings"
	"sync"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/chat"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/filesnap"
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

	// workerCache worker 配置读穿缓存：workerID -> *daosvc.Worker。
	// 命中直接返回（浅拷贝，避免调用方污染共享指针）；worker 保存/删除时失效，
	// 使运行中的任务在下一轮/下一次请求重新加载最新配置（如工具禁用列表、运行参数）。
	workerCache sync.Map

	// loopRuns agentloop 运行记录 DAO，仅用于任务列表给 failed 任务附带失败详情（error_msg）。
	// 可为 nil（未装配时失败徽章点击显示兜底文案）。
	loopRuns loopdao.LoopRunDao

	// fileSnap 工作区影子快照器：量出「这一轮对话改了哪些文件、各多少行」。
	// 为 nil 或本机无 git 时整条改动芯片静默关闭（宁缺不假）。
	fileSnap *filesnap.Snapshooter
}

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
	// 影子快照仓库放在数据根下（<rootDir>/shadow/<工作区哈希>），与 worker 工作区分离；
	// 本机没有 git 时 Available() 为 false，RunChat 里的钩子整体跳过。
	if config != nil {
		h.fileSnap = filesnap.New(config.RootDir())
	}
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

// noLoopFallback 内置 loop 已移除后的统一失败结果。
//
// 所有对话统一由 agentloop 画布驱动；引擎会在画布缺失/未启用/关闭/校验不通过时自动 seeds
// 默认图（ensureRunnableGraph），因此正常路径不会走到这里。仍走到说明引擎不可用，
// 必须显式报错而不是静默换一条实现执行——否则又回到「两套路径各自生效」的老问题。
func noLoopFallback(listener agentsvc.AgentListener, sid, reason string) *agentsvc.ChatResult {
	msg := "agentloop 画布不可用：" + reason + "（内置 loop 已移除，不再回退）"
	listener.OnEvent(agentsvc.NewAgentEvent(agentsvc.ERROR, jsonx.NewObject().Put("message", msg)))
	return &agentsvc.ChatResult{
		Success:       false,
		Error:         msg,
		SessionID:     sid,
		ExitCondition: agentsvc.EXIT_ERROR,
	}
}

// RunChat 实现 chat.ChatEngineOwner：执行一次 worker 对话。
//
// 统一由 worker 的 agent loop 画布驱动（model/tools/judge/branch/validate 节点）。
// 内置 DefaultAgent.Run 主循环已彻底删除，因此这里不再有任何回退分支——
// 工具注册/能力配置/运行参数等只存在画布这一条执行路径。
func (h *WorkerHandler) RunChat(workerID, sid string, req *agentsvc.AgentRequest, listener agentsvc.AgentListener) *agentsvc.ChatResult {
	if h.loopEngine == nil {
		return noLoopFallback(listener, sid, "引擎未注入")
	}
	// 停止信号：worker 被取消时由**引擎**关闭 cancelCh，引擎据此中断当前节点。
	// 这里只做「发现取消标记 → 转达给引擎」，绝不自己 close：通道一旦有两个关闭者
	// （本函数的轮询 + task_handler.cancel 里的 CancelBy*/引擎自身），就是
	// `panic: close of closed channel` 把整个进程带走（2026-09-21 现场）。
	cancelCh := make(chan struct{})
	cancelKey := loopsvc.CancelKey(workerID, sid)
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
					// 不 return：取消标记可能在本 run 注册进引擎之前就已置位（排队中的任务），
					// 此时 CancelByKey 是空操作。继续按 tick 重试，注册成功那一刻自然生效。
					h.loopEngine.CancelByKey(cancelKey)
				}
			}
		}
	}()
	// 本轮工作区净改动：现在拍一张，返回前再拍一张并 diff（见 captureWorkspaceBefore）。
	defer h.captureWorkspaceBefore(workerID, sid)()
	// 执行轨迹录制器：把每次节点执行（节点名 / 执行 guid / 状态 / 输出 / 思维链）增量落到 chat_events，
	// 输出内容以 parent_id = 执行该节点的 guid 落库。刷新/切会话后，前端历史回看（buildFromRows）
	// 直接消费 chat_events 轨迹行，无需再写 messages.trace JSON —— chat_events 即刷新回看的唯一来源。
	recorder := newTraceRecorder(h.conversations, sid, req.TaskID)
	publish := func(e agentsvc.AgentEvent) {
		recorder.OnEvent(e)
		listener.OnEvent(e)
	}
	run, err := h.loopEngine.RunForWorker(workerID, req.UserText, sid, loopsvc.RunOptions{
		CancelCh:      cancelCh,
		CancelKey:     cancelKey, // 关闭动作的唯一所有者是引擎（见上面的取消轮询注释）
		Publish:       publish,
		Images:        req.Images,
		Attachments:   req.Attachments,
		UserPersisted: req.UserPersisted,
		Stream:        req.Stream, // 透传聊天流式偏好：引擎据此走 ChatStream 逐 token 推送
		TaskID:        req.TaskID, // 透传任务 id：引擎写入 LoopRun.TaskID，供删除任务/清空会话级联清理
	})
	close(done)
	// 收尾：补齐所有节点输出尾段与思维链，并把仍标记「正在执行」的节点行置为完成。
	recorder.Finish()
	if err == loopsvc.ErrLoopDisabled {
		return noLoopFallback(listener, sid, "画布 seeds 失败")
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

// captureWorkspaceBefore 给本轮对话的工作区改动测量起头：先拍一张影子快照，返回「本轮结束时」
// 的收尾函数（调用方 defer）。收尾把两次快照的 diff 写到该会话最后一条 assistant 消息的
// files_json —— SSE done 的权威 history 因此自带清单，刷新后芯片也还在。
//
// 三种情况一律「什么都不做」而不是报错：本机没有 git、worker 行取不到（工作目录无从确定）、
// 快照失败。芯片少出现一次可以接受，编一个数字不行。
//
// 已知边界：同一 worker 的两个并发轮次共用一个工作区，各自的 diff 会把对方的写入也算进来
// （快照本身按工作区串行，不会互相踩索引，所以只是交错、不是错乱）。本地单用户场景下如此，
// 不做假的精确化。
func (h *WorkerHandler) captureWorkspaceBefore(workerID, sid string) func() {
	noop := func() {}
	if h.fileSnap == nil || !h.fileSnap.Available() {
		return noop
	}
	w := h.WorkerByID(workerID)
	if w == nil {
		return noop
	}
	dir := common.ResolveWorkerWorkingDir(w.WorkingDir, w.Name, h.config.Workspace())
	from, err := h.fileSnap.Capture(dir)
	if err != nil || from == "" {
		common.LogOf("FileSnap").Warnf("轮次开始快照失败，本轮不统计工作区改动：%v", err)
		return noop
	}
	return func() {
		to, err := h.fileSnap.Capture(dir)
		if err != nil || to == "" {
			common.LogOf("FileSnap").Warnf("轮次结束快照失败，本轮不统计工作区改动：%v", err)
			return
		}
		cs, err := h.fileSnap.Diff(dir, from, to)
		if err != nil {
			common.LogOf("FileSnap").Warnf("工作区改动比对失败：%v", err)
			return
		}
		payload := filesnap.Encode(cs)
		if payload == "" {
			return // 一个文件也没动：不写库，前端也就不显示芯片
		}
		if !h.conversations.UpdateLastAssistantFiles(sid, payload) {
			// 本轮没落 assistant 消息（引擎在建行前就失败）——清单无处可挂，静默丢弃。
			common.LogOf("FileSnap").Warn("工作区改动清单挂不上消息（会话无 assistant 消息）sessionId=" + sid)
		}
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
	if w := h.WorkerByID(workerID); w != nil {
		return h.workerConfig(w)
	}
	return h.config
}

// WorkerByID 读取 worker 并缓存（读穿）。保存/删除 worker 后调用 InvalidateWorkerCache 使缓存失效，
// 保证运行任务在下一轮/下一次请求重新加载最新配置（如工具禁用列表、运行参数）。
// 缓存对象与每次返回的指针均相互独立（均为浅拷贝，Worker 全为 string 字段），调用方对返回值的修改
// 既不会污染共享缓存，也不会泄漏到其它调用方（Worker 全为 string 字段，浅拷贝即安全）。
func (h *WorkerHandler) WorkerByID(wid string) *daosvc.Worker {
	if wid == "" {
		return nil
	}
	if v, ok := h.workerCache.Load(wid); ok {
		if w, ok := v.(*daosvc.Worker); ok && w != nil {
			out := *w // 返回与缓存对象不同的副本，避免调用方改返回值污染共享缓存
			return &out
		}
	}
	w, err := h.workers.FindByID(wid)
	if err != nil || w == nil {
		return nil
	}
	cp := *w
	h.workerCache.Store(wid, &cp) // 缓存独立副本
	out := cp                     // 再拷贝一份作为本次返回值（与缓存对象不同指针）
	return &out
}

// InvalidateWorkerCache 使某 worker 的配置缓存失效（保存/删除后调用），下次读取将重新查询 DB。
func (h *WorkerHandler) InvalidateWorkerCache(wid string) {
	if wid != "" {
		h.workerCache.Delete(wid)
	}
}

// workerConfig 构造某 worker 的生效配置视图（全局默认 + 该 worker 局部覆盖）。
func (h *WorkerHandler) workerConfig(w *daosvc.Worker) cfg.ConfigService {
	return cfg.NewMergedConfig(h.config, w.ConfigJSON())
}

func (h *WorkerHandler) Memory() msvc.MemoryStore { return h.memory }

// RequestFromTask 由持久化任务记录重建一次对话请求。返回 nil 表示无法重建。
func (h *WorkerHandler) RequestFromTask(task *daosvc.TaskRow) *agentsvc.AgentRequest {
	w := h.WorkerByID(task.WorkerID)
	if w == nil {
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
	w := h.WorkerByID(id)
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
		h.attachTraceRows(sid, rows, arr)
		return arr
	}
	// 兜底：会话表不可用时退回 memory 视图，保证历史不空（此时无角色标识，但内容不丢）。
	for _, m := range h.memory.LoadChatLog(sid) {
		arr.Add(m.ToJSON())
	}
	return arr
}

// attachTraceRows 把执行轨迹行（chat_events 的 trace_node / trace_output / trace_edge）按轮注入到
// 「产生它的那一轮」的 assistant 消息上，字段名 traceRows；并标 round / roundTotal，
// 供前端按轮渲染（与运行期实时轨迹的「第 N / M 轮」分隔对齐）。
//
// 轮次按 traceRounds 推导：优先用轨迹行的 round 列（按「一次节点执行」归组取组内最大值，
// 修掉同一次执行「节点行 N-1 / 输出行 N」的错位），整段 round 全为 0 的历史数据才退回
// 「按执行顺序推导」（assignTraceRounds）。
//
// 之所以不能只靠顺序推导：它假设「入口节点每轮重新执行，其名字重出现即新一轮」，而意图路由
// 画布的入口节点（意图识别）只在第 1 轮跑一次，第 2 轮起从下游节点进入 —— 名字永不重现，
// 整段轨迹被并成一轮，刷新后所有轮次的节点挤进第一条 assistant 之下（用户看到的「刷新后渲染
// 明显不对」）。
//
// 一次 loop 每轮模型调用 = 一条 assistant 消息（loop_session.ModelStep 每轮 AppendAssistant），
// 故切出的第 k 轮轨迹挂到该 task 第 k 条 assistant；assistant 少于轮次说明最后一轮仍在执行中
// （其 assistant 要等该轮模型调用完成才落库），该轮轨迹行直接舍弃不挂——溢出并入最后一条会让
// 进行中轮次的 running 节点错挂到上一轮消息末尾（刷新后多出灰色「模型思考」）。
//
// 刷新渲染口径（与运行期实时轨迹一致）：同一任务内非正文内容（tool 结果 / notice 等）都收进执行轨迹节点
// 之下，不再作为独立气泡重复渲染。故给这些同任务消息打 bundled 标记（用户消息与每条 assistant 不打——
// 用户提问与每轮 assistant 必须保留可见），前端 renderHistory 据此跳过。
func (h *WorkerHandler) attachTraceRows(sid string, rows []*daosvc.MessageRow, arr jsonx.Array) {
	if sid == "" || len(rows) == 0 {
		return
	}
	traceRows, err := h.conversations.ListTraceRows(sid)
	if err != nil || len(traceRows) == 0 {
		return
	}
	// 每条消息的 taskId，以及每个任务内 assistant 消息的下标序列（按序，第 k 个 = 该 task 第 k 轮）。
	// rows 与 arr 同源同序（arr 由 rows 逐项 ToJSON 构建），下标一一对应。
	msgTask := make([]string, len(rows))
	assistantIdxs := map[string][]int{} // task -> 该任务内 assistant 消息下标（升序）
	for i, r := range rows {
		if i >= arr.Size() {
			continue
		}
		msgTask[i] = r.TaskID
		if r.Role == "assistant" {
			assistantIdxs[r.TaskID] = append(assistantIdxs[r.TaskID], i)
		}
	}
	// 按 task 归组轨迹行（ListTraceRows 已 ORDER BY seq，组内即执行先后）。
	byTask := map[string][]*daosvc.MessageRow{}
	var taskOrder []string
	for _, t := range traceRows {
		if t.TaskID == "" {
			continue
		}
		if _, ok := byTask[t.TaskID]; !ok {
			taskOrder = append(taskOrder, t.TaskID)
		}
		byTask[t.TaskID] = append(byTask[t.TaskID], t)
	}
	hasTrace := map[string]bool{} // task -> 是否带轨迹行（仅这些任务需要 bundled 折叠）
	if len(taskOrder) == 0 {
		// 退化路径：轨迹行缺失 task_id → 全部挂到「最后一条 assistant 所属任务」（单块，无轮次）。
		all := jsonx.NewArray()
		for _, t := range traceRows {
			all.Add(t.ToJSON())
		}
		for i := len(rows) - 1; i >= 0; i-- {
			if rows[i].Role == "assistant" && rows[i].TaskID != "" {
				idxs := assistantIdxs[rows[i].TaskID]
				if k := idxs[len(idxs)-1]; k < arr.Size() {
					arr.Obj(k).Put("traceRows", all)
				}
				break
			}
		}
		return
	}
	// 逐 task 切轮 → 挂到对应轮的 assistant 消息，并标 round / roundTotal。
	for _, tid := range taskOrder {
		trs := byTask[tid]
		idxs := assistantIdxs[tid]
		if len(idxs) == 0 {
			continue
		}
		rounds := traceRounds(trs) // 与 trs 同序的轮次（1 起）
		// 轮次 → 目标 assistant；targetRound 记该消息承载的首轮号。
		// 进行中的轮次（k 超出 assistant 数）直接舍弃、**不再溢出并入最后一条**：任务的
		// assistant 在 ModelStep 完成模型调用后才落库（AppendAssistant），正在执行的第 N 轮
		// 此刻只有 N-1 条 assistant —— 若并入最后一条，刷新后「正在执行的下一轮 running 节点」
		// 会错挂到上一轮消息末尾（表现为执行工具后多出一个灰色的「模型思考」节点，正是
		// 「刷新数据多出一个模型思考」问题的根因）。舍弃后该轮轨迹随其 assistant 落库自然归位。
		targets := map[int]jsonx.Array{}
		targetRound := map[int]int{}
		var targetOrder []int
		total := 0
		for i, t := range trs {
			if rounds[i] > total {
				total = rounds[i]
			}
			k := rounds[i] - 1
			if k >= len(idxs) {
				continue // 进行中/未落库轮次：舍弃，防错挂上一轮
			}
			ti := idxs[k]
			a := targets[ti] // 注意：jsonx.Array.Add 是指针接收者，取出后须写回 map
			if a == nil {
				a = jsonx.NewArray()
				targetOrder = append(targetOrder, ti)
				targetRound[ti] = rounds[i]
			}
			a.Add(t.ToJSON())
			targets[ti] = a
		}
		hasTrace[tid] = true
		for _, ti := range targetOrder {
			if ti >= arr.Size() {
				continue
			}
			obj := arr.Obj(ti)
			obj.Put("traceRows", targets[ti])
			obj.Put("round", targetRound[ti])
			obj.Put("roundTotal", total)
		}
	}
	// 同任务内非用户、非 assistant 消息（tool 结果 / notice 等）折叠进轨迹节点，不再作为独立气泡重复渲染；
	// 用户消息与每条 assistant（含各轮）保留可见。
	for j := 0; j < len(msgTask) && j < arr.Size(); j++ {
		tid := msgTask[j]
		if tid == "" || !hasTrace[tid] {
			continue
		}
		if rows[j].Role == "user" || rows[j].Role == "assistant" {
			continue
		}
		arr.Obj(j).Put("bundled", true)
	}
}

// traceRounds 给一段轨迹行切轮（返回与入参同序、1 起的轮次）。
//
// 首选 round 列，但**按「一次节点执行」归组取组内最大值**：一次执行 = trace_node 行自身的 guid，
// 其输出/分支子行用 parent_id 指回它。之所以要取最大值而不是逐行照抄，是因为引擎的 running
// node_run 帧先于 ROUND 帧下发（ROUND 在 loop_session.ModelStep 开头才发），录制器按事件顺序打
// round，于是同一次执行的「节点行」拿到上一轮的号、「输出行」才拿到本轮号（实测：任务处理
// 节点行 round=0、其输出行 round=1）。组内取最大即该执行真正所属的轮次；首个模型调用之前的
// 节点（意图识别等）整组都是 0，归入第 1 轮。
//
// round 列全为 0（历史数据，或录制器没收到 ROUND 帧）时退回执行顺序推导 assignTraceRounds。
// 但反过来**不能**无条件只用顺序推导：意图路由画布下它会把整段并成一轮，
// 见 TestAttachTraceRows_IntentRouterRounds。
func traceRounds(rows []*daosvc.MessageRow) []int {
	execKey := func(r *daosvc.MessageRow) string {
		if r.ParentID != "" {
			return r.ParentID
		}
		return r.Guid
	}
	maxRound := map[string]int{}
	for _, r := range rows {
		if k := execKey(r); r.Round > maxRound[k] {
			maxRound[k] = r.Round
		}
	}
	// 首次出现序 → 稠密轮次：round 列理论上可能跳号（中途取消、节点被跳过），而目标 assistant
	// 是按「第 k 轮 = 该任务第 k 条 assistant」定位的，跳号会让轨迹错挂到更晚的消息下。
	dense := map[int]int{}
	out := make([]int, len(rows))
	seen := false
	for i, r := range rows {
		v := maxRound[execKey(r)]
		if v <= 0 {
			v = 1 // 本轮之前的节点（意图识别）：0 归入第 1 轮
		} else {
			seen = true
		}
		if _, ok := dense[v]; !ok {
			dense[v] = len(dense) + 1
		}
		out[i] = dense[v]
	}
	if !seen {
		return assignTraceRounds(rows)
	}
	return out
}

// assignTraceRounds 按执行顺序把一段连续轨迹行切成若干轮，返回与入参同序的轮次（1 起）。
//
// 依据：agent loop 每轮都从「入口节点」重新执行，故轨迹行里「首个 trace_node 的名字」每次
// 重新出现即进入新的一轮；同一节点在同一次执行内的重试复用同一 guid、不产生新 trace_node 行，
// 因此不会把一次执行误切成两轮。（start/end 不入轨迹，故首行必为真实入口节点。）
//
// ⚠️ 只在 round 列全为 0 时兜底用：它假设「入口节点每轮都重跑」，对**意图路由画布不成立** ——
// 意图识别只在第 1 轮执行，第 2 轮起从下游节点进入，于是入口名永不重现，整段轨迹会被并成
// 一轮（表现为刷新后所有轮次的节点挤进第一条 assistant 的一个轨迹块）。
func assignTraceRounds(rows []*daosvc.MessageRow) []int {
	firstName := ""
	for _, t := range rows {
		if t.Role == daosvc.RoleTraceNode && t.Name != "" {
			firstName = t.Name
			break
		}
	}
	out := make([]int, len(rows))
	round := 1
	seenFirst := false
	for i, t := range rows {
		if firstName != "" && t.Role == daosvc.RoleTraceNode && t.Name == firstName {
			if seenFirst {
				round++
			} else {
				seenFirst = true
			}
		}
		out[i] = round
	}
	return out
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
