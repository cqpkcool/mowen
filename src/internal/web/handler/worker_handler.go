package handler

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/chat"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc 	"github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/filesnap"
	"github.com/mowen/mowen-go/src/internal/functiongraph"
	"github.com/mowen/mowen-go/src/internal/groupchat"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
	msvc "github.com/mowen/mowen-go/src/internal/memory/services"
	"github.com/mowen/mowen-go/src/internal/schedule"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/wechat"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// PREFIXES worker 路由前缀（历史别名 /api/ai/employees 已废弃移除）。
var PREFIXES = []string{"/api/ai/workers"}

// WorkerHandler worker（单聊）HTTP 层入口与协调器，同时是 chat.ChatEngineOwner 的实现（桥接）。
// 对应 Java com.mowen.chatroom.web.handler.WorkerHandler。
type WorkerHandler struct {
	config        cfg.ConfigService
	modelConfigs  daosvc.IModelConfigDao
	workers       daosvc.IWorkersDao
	sessions      daosvc.IWorkerSessionDao
	conversations daosvc.IConversationDao
	memory        msvc.MemoryStore
	agent         agentsvc.Agent
	cancels       *chat.CancelRegistry
	tasks         daosvc.ITaskDao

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
	// loopNodeRuns 每节点那轮真实提交/返回（request_json / response_json）。经验提炼靠它整理流水线；
	// 单独注入是因为 Register 早于 SetLoopEngine（见 factory.go），那时引擎还是 nil。
	loopNodeRuns loopdao.LoopNodeRunDao

	// fileSnap 工作区影子快照器：量出「这一轮对话改了哪些文件、各多少行」。
	// 为 nil 或本机无 git 时整条改动芯片静默关闭（宁缺不假）。
	fileSnap *filesnap.Snapshooter

	// wechatMgr 微信监听管理器（worker 编辑窗「启动微信监听」的落点）。
	// 为 nil 时 wechat start/stop 路由统一返回「未装配」（降级不阻断）。
	wechatMgr *wechat.Manager

	// schedStore / scheduler 通用定时任务（任务画布）的存储与调度器。
	// 为 nil 时定时任务路由返回「未装配」降级（不影响其它模块）。
	schedStore *schedule.Store
	scheduler  *schedule.Scheduler

	// wfStore / wfScheduler 工作流模块的存储与调度器（无任值守）。
	// 为 nil 时工作流路由返回「未装配」降级（不影响其它模块）。
	wfStore     *workflow.Store
	wfScheduler *workflow.Scheduler
	// wfInitCause 建表/迁移失败的原句。factory 只在 EnsureSchema 成功时 SetWorkflow，
	// 失败时模块降级；把这句带给 HTTP 层，界面才不会只说一句无从排查的「未装配」。
	wfInitCause string
	// fgStore / fgInitCause 是 Function Graph 服务端存档（目录 + 画布）的存储与降级病因，
	// 与 wfStore / wfInitCause 同一套装配口径：factory 建表成功才 Set，失败把病因递下来。
	fgStore     *functiongraph.Store
	fgInitCause string
	// wfAP 投递引擎：人工审核队列与「审核通过真投递」的落点；为 nil 时这两组路由降级 503。
	wfAP *applypilot.AutoPilot
	// wfCand AI 求职员工档案（读 / AI 生成 / 保存）；为 nil 时那三条路由降级 503。
	wfCand CandidateService
	// wfBoards 招聘源清单（读 / 保存 / 试抓）；为 nil 时那三条路由降级 503。
	wfBoards BoardService
	// wfSiteGen / wfSiteFlows 站点工作流的生成链与存储（第 18 轮）；wfSiteFlowCause 建表失败的病因。
	wfSiteGen       SiteFlowGeneratorService
	wfSiteFlows     SiteFlowStoreService
	wfSiteFlowCause string
	// experience 是 Register 时构造出的经验提炼 handler；工具注册复用同一份装配（另造的没接 DAO / 试跑器）。
	experience *WorkflowExperienceHandler

	// groupEngine 群聊运行时（groupchat.Engine），由 factory 建表成功后注入；nil 时群聊路由 503。
	groupEngine *groupchat.Engine

	// snapLive 在飞轮次的开工快照：sessionID -> liveSnap{dir, fromTree}。
	// 只服务 workspace-diff（运行中的进度芯片）；轮次收尾即摘除，见 captureWorkspaceBefore。
	snapLive sync.Map

	// statusRows/statusVer 是「全量 worker 状态读数」按事件版本做的共享缓存。
	// 状态流的每一个连接每个事件都要算一遍，而算的是同一件事 —— 见 statusSnapshot。
	// 「算过没有」的判据取 statusRows != nil：buildStatusRows 连空表都返回**非 nil 的空数组**，
	// 所以 nil 只可能是「一次都还没算」。这条不变量由 status_stream_cache_test.go 钉住。
	statusMu   sync.Mutex
	statusRows jsonx.Array
	statusVer  uint64
}

// SetLoopRunDao 注入 agentloop 运行记录 DAO，供任务列表给 failed 任务附带失败详情。
// 由 factory 在装配点调用；不调用时失败徽章点击显示兜底文案。
func (h *WorkerHandler) SetLoopRunDao(d loopdao.LoopRunDao) { h.loopRuns = d }

// SetLoopNodeRunDao 注入节点运行 DAO（经验提炼读逐步请求与返回）；必须排在 Register 之前。
func (h *WorkerHandler) SetLoopNodeRunDao(d loopdao.LoopNodeRunDao) { h.loopNodeRuns = d }

// deleteUploadFiles 删除指定孤儿上传附件（位于数据根 uploads/ 下）。供「清空会话 / 删除会话 / 删除员工」
// 在级联清完关联表数据之后统一调用，把磁盘上的孤儿物理文件收掉。
//
// names 已是去重后的文件名（up_xxx.ext），不含目录。每个文件单独删，失败只记日志、不影响清场主流程——
// 与级联删 agentloop 运行记录同一口径：清场是为了把「已删会话/员工」留下的尾巴收干净，
// 不该因为某个文件删不掉就让整次删除回滚。names 来自受信任的解析（uploadNamesFromAttachmentJSON
// 已拒绝 / \ : ..），这里再上一道路径兜底，防止越权删到 uploads 目录之外。
func (h *WorkerHandler) deleteUploadFiles(names map[string]bool) {
	if len(names) == 0 || h.config == nil {
		return
	}
	dir := h.config.UploadsDir()
	clean := filepath.Clean(dir)
	for n := range names {
		if n == "" || strings.ContainsAny(n, `/\:`) || strings.Contains(n, "..") {
			log.Warn("删除会话/员工：跳过一个非法附件文件名，拒绝删除: " + n)
			continue
		}
		p := filepath.Join(dir, n)
		if !strings.HasPrefix(p, clean+string(os.PathSeparator)) {
			log.Warn("删除会话/员工：附件路径越界，拒绝删除: " + p)
			continue
		}
		if err := os.Remove(p); err != nil {
			if os.IsNotExist(err) {
				continue // 已不在盘上，正常（例如曾被手动清掉）
			}
			log.Error("删除会话/员工：删除附件文件失败 " + p + ": " + err.Error())
			continue
		}
		log.Info("删除会话/员工：删除附件文件 " + p)
	}
}

// purgeSessionData 删除某会话的全部关联数据（**不含**会话行本身——行由调用方决定软删/硬删），
// 并返回盘点到的上传附件文件名（供调用方在最后统一删物理文件）。
//
// 清场顺序（与「清空会话」同口径，但本方法额外清消息等子表，因为删除会话要「连聊天记录一起没」）：
//  1. 先盘点上传文件名（删 messages/tasks 之前必须盘，否则 attachments_json 已读不到）；
//  2. 记忆 Clear；
//  3. agentloop 运行记录（按任务 + 按会话，手动运行产生的 run 无 task_id）；
//  4. ClearSession 一次性清掉 messages/chat_events/round_traces/context_archives/context_compactions/messages_compactions；
//  5. tasks.DeleteBySession 删任务行；
//  6. 返回上传文件名。
//
// 每一步失败只记日志、不回滚整次删除——与「删除会话」「删除员工」的口径一致：清场是为了把
// 已删会话/员工的尾巴收干净，不该因某张表/某个文件删不动就让整次删除回滚或谎报成功。
// 之所以把「删物理文件」留在调用方而不是这里：删除员工要对全 worker 的所有会话做一次去重后统一删，
// 避免每个会话各删一遍、漏删或重复删。
func (h *WorkerHandler) purgeSessionData(wid, sid string) []string {
	// 1) 盘点上传文件名（先于删数据）
	uploadNames := map[string]bool{}
	for _, n := range h.conversations.SessionUploadFiles(sid) {
		uploadNames[n] = true
	}
	for _, n := range h.tasks.SessionUploadFiles(wid, sid) {
		uploadNames[n] = true
	}
	// 2) 记忆（memory 在测试夹具里可能为 nil，与 loopEngine 同口径做空值守卫，避免删除路径炸 500）
	if h.memory != nil {
		h.memory.Clear(sid)
	}
	// 3) agentloop 运行记录
	if h.loopEngine != nil {
		for _, t := range h.tasks.ListBySession(wid, sid) {
			if n, derr := h.loopEngine.DeleteRunsByTaskID(t.ID); derr != nil {
				log.Error("级联删除 agentloop 运行记录失败 task=" + t.ID + ": " + derr.Error())
			} else if n > 0 {
				log.Info("级联删除 agentloop 运行记录 task=" + t.ID + " runs=" + itoa(n))
			}
		}
		if n, derr := h.loopEngine.DeleteRunsBySessionID(sid); derr != nil {
			log.Error("级联删除 agentloop 运行记录(按会话)失败 sid=" + sid + ": " + derr.Error())
		} else if n > 0 {
			log.Info("级联删除 agentloop 运行记录(按会话) sid=" + sid + " runs=" + itoa(n))
		}
	}
	// 4) 子表全清（消息/展示行/逐轮追踪/副仓/压缩记录）
	h.conversations.ClearSession(sid)
	// 5) 任务行
	h.tasks.DeleteBySession(wid, sid)
	// 6) 回传上传文件名
	out := make([]string, 0, len(uploadNames))
	for n := range uploadNames {
		out = append(out, n)
	}
	return out
}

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
// bus 由 cmd/server 装配点创建并注入，为 nil 时内部新建（兼容测试）。
func NewWorkerHandler(bus *chat.SessionOutputBus,
	config cfg.ConfigService,
	modelConfigs daosvc.IModelConfigDao,
	workers daosvc.IWorkersDao,
	sessions daosvc.IWorkerSessionDao,
	conversations daosvc.IConversationDao,
	memory msvc.MemoryStore,
	agent agentsvc.Agent,
	tasks daosvc.ITaskDao,
	events *common.WebEventBus) *WorkerHandler {
	if bus == nil {
		bus = &chat.SessionOutputBus{}
	}
	h := &WorkerHandler{
		config:        config,
		modelConfigs:  modelConfigs,
		workers:       workers,
		sessions:      sessions,
		conversations: conversations,
		memory:        memory,
		agent:         agent,
		tasks:         tasks,
		events:        events,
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

// cancelPollInterval 取消标记的轮询间隔。引擎只在节点边界查 CancelCh，而「停止」点的可能是
// 一个正在长 LLM 调用里的节点 —— 靠这个轮询把 cancels 上的标记转达给引擎。
const cancelPollInterval = 200 * time.Millisecond

// startCancelPoller 起一个按 interval 轮询的协程，把「用户已点停止」转达给引擎，返回关停函数。
//
// 关停函数幂等且**等到协程真的退出**：RunChat 正常路径在 run 一返回就关它（不等函数返回，
// 免得对已结束的 run 继续 CancelByKey），panic 路径靠 defer 兜底 —— 于是同一条腿被走两次是常态。
func startCancelPoller(interval time.Duration, cancelled func() bool, report func()) func() {
	done := make(chan struct{})
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if cancelled() {
					report()
				}
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() { close(done) })
		<-exited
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
	stopPoll := startCancelPoller(cancelPollInterval,
		func() bool { return h.cancels.Cancelled(workerID, sid) },
		// 不 return：取消标记可能在本 run 注册进引擎之前就已置位（排队中的任务），
		// 此时 CancelByKey 是空操作。继续按 tick 重试，注册成功那一刻自然生效。
		func() { h.loopEngine.CancelByKey(cancelKey) })
	defer stopPoll() // 引擎 panic 时也要收尸：漏掉这句，那个协程就永久留着
	// 本轮工作区净改动：现在拍一张，返回前再拍一张并 diff（见 captureWorkspaceBefore）。
	defer h.captureWorkspaceBefore(workerID, sid)()
	// 执行轨迹录制器：把每次节点执行（节点名 / 执行 guid / 状态 / 输出 / 思维链）增量落到 chat_events，
	// 输出内容以 parent_id = 执行该节点的 guid 落库。刷新/切会话后，前端历史回看（buildFromRows）
	// 直接消费 chat_events 轨迹行，无需再写 messages.trace JSON —— chat_events 即刷新回看的唯一来源。
	recorder := newTraceRecorder(h.conversations, sid, req.TaskID)
	// 收尾登记在这里，**不是**在 run 返回之后：RunChat 的每条返回路径（引擎未启用、err、
	// aborted、以及引擎在节点之间 panic 逃出来）都必须在返回前排空写队列 ——
	// 少一条路径，那条写库协程就连同队列里的轨迹行一起永久留着，刷新看到的就是缺尾段、
	// 且节点一直在「呼吸」的轨迹（Finish 不能放在函数中部：那只有正常路径会执行到）。
	defer recorder.Finish()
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
	stopPoll() // 正常路径：run 一返回就停轮询，不等后面 recorder 收尾（收尾已 defer 在创建处）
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

func (h *WorkerHandler) ChatHandler() *ChatHandler { return h.chatHandler }

// WorkersDao workers 表 DAO 访问器（agent loop 画布新建节点时复制 worker 配置用）。
func (h *WorkerHandler) WorkersDao() daosvc.IWorkersDao { return h.workers }

// PublishEvent 发布一条 web 事件。事件总线未注入、或 owner 为 nil（单测隔离场景）时静默跳过。
func (h *WorkerHandler) PublishEvent(ev common.WebEvent) {
	if h == nil || h.events == nil {
		return
	}
	h.events.Publish(ev)
}

// notifySessionMessages 广播「某会话的消息有变化」。
//
// 给**非客户端触发**的运行用（微信自动回复、异步画布运行）：这些运行没有客户端 SSE 生产者，
// 跑完浏览器也不知道，前端就只能靠用户手动点 worker 刷新（重拉历史）看到结果。
// 前端收到本事件后重拉该会话历史，消息即自动出现。
func (h *WorkerHandler) notifySessionMessages(workerID, sessionID string) {
	if sessionID == "" {
		return
	}
	h.PublishEvent(common.WebEvent{
		Type:      common.EventSessionMessages,
		WorkerID:  workerID,
		SessionID: sessionID,
	})
}

// ResumeAll 重启续跑未完成任务。
func (h *WorkerHandler) ResumeAll() { h.dispatcher.ResumeAll() }

// Shutdown 关闭任务线程池并清空内存态（由 WebServer.Stop 钩子调用）。
func (h *WorkerHandler) Shutdown() {
	h.dispatcher.Shutdown()
	h.bus.ClearAll()
	if h.scheduler != nil {
		h.scheduler.Stop()
	}
	if h.wfScheduler != nil {
		h.wfScheduler.Stop()
	}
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
	NewScheduledTaskHandler(h.schedStore, h.scheduler).register(r)
	// 经验提炼的字面段 experience* 必须先于 workflow 的 /:id 通配注册；复用本 handler 已装配的 DAO，nil 装配下各出口自己降级。
	h.experience = NewWorkflowExperienceHandler(h)
	h.experience.register(r)
	NewWorkflowHandler(h.wfStore, h.wfScheduler, h.wfAP).withCandidate(h.wfCand, h.config).withBoards(h.wfBoards).
		withSiteFlow(h.wfSiteGen, h.wfSiteFlows, h.wfSiteFlowCause).withWorkers(h.workers).
		withWorkerFingerprint(h.workerModelFingerprint).withInitCause(h.wfInitCause).register(r)
	// Function Graph（「更多 → 自动化」下与工作流并列的模块）：只有一条生成出口，
	// 工具清单与逐步测试复用 /api/tools、/api/tools/execute，nil 装配下各出口自己降级。
	NewFunctionGraphHandler(h).register(r)
	// 群聊模块：web 层薄壳，真正的编排在 groupchat.Engine（factory 装配后注入）。
	NewGroupChatHandler(h).register(r)
}

// SetGroupChatEngine 注入群聊运行时（factory 建表成功后调；nil 时路由统一 503 降级）。
func (h *WorkerHandler) SetGroupChatEngine(e *groupchat.Engine) { h.groupEngine = e }

// SetWorkflowCause 记下工作流建表/迁移失败的病因，供两个工作流 handler 的 503 原样上屏。
func (h *WorkerHandler) SetWorkflowCause(cause string) { h.wfInitCause = cause }

// SetFunctionGraphStore 注入 Function Graph 服务端存档的存储实例（factory 建表成功后调）。
func (h *WorkerHandler) SetFunctionGraphStore(s *functiongraph.Store) { h.fgStore = s }

// SetFunctionGraphCause 记下 Function Graph 建表/迁移失败的病因，供存档组路由的 503 原样上屏。
func (h *WorkerHandler) SetFunctionGraphCause(cause string) { h.fgInitCause = cause }

// SetWechatManager 注入微信监听管理器。由 factory 在装配点调用；不调用时
// wechat start/stop/status 路由统一返回「未装配」（降级不阻断启动）。
func (h *WorkerHandler) SetWechatManager(m *wechat.Manager) { h.wechatMgr = m }

// SetScheduler 注入通用定时任务的存储与调度器。由 factory 在装配点调用；不调用时
// 定时任务路由统一返回「未装配」（降级不阻断启动）。
func (h *WorkerHandler) SetScheduler(store *schedule.Store, scheduler *schedule.Scheduler) {
	h.schedStore = store
	h.scheduler = scheduler
}

// SetWorkflow 注入工作流模块的存储、调度器、投递引擎、求职档案与招聘源清单。由 factory 在装配点调用；不调用时
// 工作流路由统一返回「未装配」（降级不阻断启动）。
func (h *WorkerHandler) SetWorkflow(store *workflow.Store, scheduler *workflow.Scheduler, ap *applypilot.AutoPilot, cand CandidateService, boards BoardService) {
	h.wfStore = store
	h.wfScheduler = scheduler
	h.wfAP = ap
	h.wfCand = cand
	h.wfBoards = boards
}

// SetSiteFlow 注入「生成工作流」这一族（第 18 轮）：生成执行体、站点序列读侧、以及装配期建表失败的病因。
// 单开一个 setter 而不是给 SetWorkflow 加参数：那个签名已被工厂与多处测试装配点用着，加参数等于波及全部投递语义的调用点。
func (h *WorkerHandler) SetSiteFlow(gen SiteFlowGeneratorService, flows SiteFlowStoreService, cause string) {
	h.wfSiteGen = gen
	h.wfSiteFlows = flows
	h.wfSiteFlowCause = cause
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
		// 附件必须从任务行重建：这条路的请求不是提交时那份对象，而是这一行重新拼出来的，
		// 少这一句就等于「排队/流式提交的附件在跑起来时不存在」（症状：传了 PDF 模型说读不到）。
		// 这一行存的是提交那一刻的附件，可能是「只有 url 没有正文」的老壳，所以同样要补。
		Attachments: h.hydratedAttachments(parseAttachmentsJSON(task.AttachmentsJS)),
		Model:       modelCfg,
		Mode:        firstNonBlank(task.Mode, firstNonBlank(s.Mode, w.Mode, h.workerConfig(w).DefaultMode())),
		Stream:      true,
		TaskID:      task.ID,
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

// historySessionVisible 读侧查询（刷新 / 翻页取历史）的会话归属闸：sid 这个会话的行能不能进本 worker 的响应。
//
// 【安全】messages 表没有 worker_id 列（只有 worker_sessions 带），归属只能经会话行推出来。
// history 端点过去把请求里的 sessionId 直接交给 DAO 取数，拿 A 的 workerId 配 B 的 sid 就能把 B 的对话
// 读出来画进 A 的聊天区；同文件的 clear 早就走 mustOwnedSession，读侧一直是漏的那半边。
// 三条分支各有各的理由，别把它们并成一条：
//
//	· 行属于本 worker ⇒ true；
//	· 行属于别的 worker ⇒ 403（与 clear 同一口径的 panic）：越权读必须可见地拒绝，
//	  不许伪装成「这个会话没有历史」——那样调用方会以为自己把数据读对了；
//	· 行不存在或已软删 ⇒ false（调用方回空页）：不给 404 是因为「刷新一个刚被清掉的会话」是正常操作，
//	  404 会让整块聊天区空白，而前端无从区分「没有历史」和「取历史失败」。
func (h *WorkerHandler) historySessionVisible(w *daosvc.Worker, sid string) bool {
	s, err := h.sessions.FindByID(sid)
	if err != nil {
		rethrow(err, "查询会话失败")
	}
	if s == nil || s.Deleted() {
		return false
	}
	if w != nil && s.WorkerID != w.ID {
		panic(common.ErrForbidden("会话不属于该 worker: " + sid))
	}
	return true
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
				// 同一次写库必须在同一批里让读穿缓存失效，否则：
				//   ① 上面那句 `def != w.DefaultSessionID` 每次都成立 ⇒ 每个不带 sessionId 的请求
				//      都白跑一条 UPDATE、白把 workers.updated_at 顶到当下；
				//   ② 缓存里那份「指针还是旧值」的快照会被下一次 worker 保存当整行写回的基座。
				h.InvalidateWorkerCache(w.ID)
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

	// 附件正文在上传那一跳就取好了（PDF 与 doc/docx/pptx/xlsx 同路，见 upload_doc.go）。
	// 这里再补一道是为那些**没带正文**的附件对象兜底：老版本上传的那一份、重新生成时
	// 从库里还原的那一份、或从文件面板直接挂上来的那一份，形状都是「只有 url、content 空着」。
	// 不补的话模型手上只有一行文件名，只能如实说「读不到」——而文件就在盘上。
	attachments := parseAttachments(c.Arr("attachments"))
	h.hydrateAttachmentContents(attachments)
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

// hydratedAttachments 把一批附件里缺正文的那些补上，原样回传（便于直接塞进请求字段）。
func (h *WorkerHandler) hydratedAttachments(items []jsonx.Object) []jsonx.Object {
	h.hydrateAttachmentContents(items)
	return items
}

// hydrateAttachmentContents 按数据根目录下的 uploads 给文档附件补正文。
//
// 配置缺席时 RootDir 为空 → 那一层自己会整批放过（不猜目录），所以这里不必再判一次。
func (h *WorkerHandler) hydrateAttachmentContents(items []jsonx.Object) {
	if h.config == nil || len(items) == 0 {
		return
	}
	hydrateAttachmentContents(items, h.config.UploadsDir(), h.config.AttachTextCap())
}

// historyJson 会话历史（前端 renderHistory / 热重连 history 帧共用）的 JSON 数组。
//
// 走「messages 表行」直接序列化（而非 memory.LoadChatLog → model.ChatMessage）：
// model.ChatMessage 是送给模型的消息结构，没有 source / sourceName 字段，
// 经它中转会把「我发的 / 角色 XXX 发的」角色标识全部丢掉——刷新页面后角色气泡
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

// historyJsonPage 刷新分页版历史：最新 limit 行（硬天花板，页边界可切在一轮中间）+ 页外是否还有更旧的。
//
// 装配口径与 historyJson 完全一致（同一套 ToJSON + attachTraceRows），只多一个游标 ——
// 两条路径若各装一遍，「刷新看到的」和「实时看到的」就会分叉（那是 render 一致性那一整族的老账）。
// DAO 出错时退回整段历史（与 historyJson 的兜底同一个形状）：宁可这一屏多画点，也不能画空。
func (h *WorkerHandler) historyJsonPage(sid string, before, limit int) (jsonx.Array, bool) {
	rows, hasOlder, err := h.conversations.ListHistoryTailPage(sid, before, limit)
	if err != nil {
		return h.historyJson(sid, 0, 0), false
	}
	arr := jsonx.NewArray()
	for _, r := range rows {
		arr.Add(r.ToJSON())
	}
	h.attachTraceRows(sid, rows, arr)
	return arr, hasOlder
}

// historyPageEnvelope 刷新历史的对外信封：{items, olderThan, hasOlder, sessionId}。
//
// 为什么不再是裸数组：前端要凭 hasOlder 决定「上翻还发不发下一次请求」，而这个判据只有服务端数得准
// —— 一页的行数虽有硬天花板，但前端不必、也不该去猜服务端那一页取的是哪个数：判据只认信封这一格。
// olderThan 是下一页的游标（本页最小 seq）；没有更旧的一页时为 0。
func historyPageEnvelope(items jsonx.Array, hasOlder bool, sid string) jsonx.Object {
	olderThan := 0
	for _, o := range items.Objects() {
		if s := o.Int("seq"); s > 0 && (olderThan == 0 || s < olderThan) {
			olderThan = s
		}
	}
	if !hasOlder {
		olderThan = 0
	}
	out := jsonx.NewObject()
	out.Put("items", items)
	out.Put("olderThan", olderThan)
	out.Put("hasOlder", hasOlder)
	// sessionId 只有这一个装配点：三处出口（刷新查询、内嵌帧、热重连帧）全走本函数。
	// 两处内嵌帧各自再 Put 一次就是第二个出处 —— 后写会覆盖前写，而「漏盖一处」不报错，
	// 只是那条路径静默失去前端的会话归属判据（见前端 historyPageIsMine）。
	out.Put("sessionId", sid)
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

// historyTailPage 内嵌在对话响应 / SSE 帧里那一页历史的行数，与前端 HIST_PAGE 同值。
//
// 为什么服务端也要钉一个数：这三处（同步 /chat 的回包、DONE 帧、泵尾合成帧）过去下发的是**整段**历史，
// 前端据此整块重画。刷新那一侧改成尾页之后，若这几处不动，一轮结束时的 DONE 重建就会把
// 「刷新不一次画完」整条策略原地退化成整段重画 —— 用户看到的还是每次收尾全闪一遍。
const historyTailPage = 13

// historyPageFrame 内嵌历史帧的统一装配：最新一页 + 游标 + 这页属于哪个会话。
//
// sessionId 必须带：前端原来靠「页里有没有 DOM 上那几句用户话」的正文子串比对来拦陈旧帧
// （historyCoversDom），而分页后「页里没有」不再等于「这帧是错的」——更旧的行本来就不该在尾页里，
// 那条判据会天天误拦。换成两个真判据：这页点名属于哪个会话（拦「按错误/过期 sessionId 取数」，
// 正是老注释点名的那类事故），以及这页够不够新（见前端 historyPageUsable 的第二条）。
func (h *WorkerHandler) historyPageFrame(sid string) jsonx.Object {
	items, hasOlder := h.historyJsonPage(sid, 0, historyTailPage)
	return historyPageEnvelope(items, hasOlder, sid)
}

// historyForReconnect 热重连历史帧：**以会话最后一条 user 提问收尾**的一页。
//
// 在飞那一轮的 assistant/tool 不进这一帧（留给随后的 delta 帧重建，否则同一轮画两串气泡）。
// 过去靠「取最新一页 → 页内找最后一条 user → 砍掉它之后的行」实现；页有硬天花板后那条路会静默失效：
// 一轮的行多到装不进最新那一页时，页里可能一条 user 都没有 ⇒ lastUser=-1 ⇒ 一格都不截，
// 在飞那轮的行被整帧下发。现在把窗口直接锚在那条提问上（beforeSeq=LastUserSeq+1：探针那条 SQL
// 写的是 seq<beforeSeq，+1 才把这条本身留在页内），在飞那轮天然落在页外，不需要截断。
// 会话里一条 user 都没有时（异常数据）退回最新一页，形状与 historyPageFrame 一致。
func (h *WorkerHandler) historyForReconnect(sid string) jsonx.Object {
	before := 0
	if lastUser := h.conversations.LastUserSeq(sid); lastUser > 0 {
		before = lastUser + 1
	}
	items, hasOlder := h.historyJsonPage(sid, before, historyTailPage)
	return historyPageEnvelope(items, hasOlder, sid)
}
