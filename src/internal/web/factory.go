package web

import (
	"strings"
	"time"

	agentimpl "github.com/mowen/mowen-go/src/internal/agent/impl"
	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/chat"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	debugspi "github.com/mowen/mowen-go/src/internal/debug/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
	mcp "github.com/mowen/mowen-go/src/internal/mcp"
	msvc "github.com/mowen/mowen-go/src/internal/memory/services"
	reviewimpl "github.com/mowen/mowen-go/src/internal/review/impl"
	revdao "github.com/mowen/mowen-go/src/internal/reviewer/dao"
	revsvc "github.com/mowen/mowen-go/src/internal/reviewer/services"
	skillspi "github.com/mowen/mowen-go/src/internal/skill/spi"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/web/handler"
	"github.com/mowen/mowen-go/src/internal/web/impl"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/wechat"
)

// nowMs 当前毫秒时间戳（对应 Java System.currentTimeMillis()）。
func nowMs() int64 { return time.Now().UnixMilli() }

// log web 装配日志（Java 侧用 Log.out() 直接 println）。
var log = common.LogOf("WebFactory")

// Extensions web 层可选扩展的参数聚合体，对应 Java com.mowen.chatroom.web.WebExtensions。
//
// 把 tool / mcp / skill / debug 四个注册表打成一包传给 Create，避免参数列表继续膨胀。
// 本类型只做参数传递，不负责创建与启动 —— 那是 cmd/server（唯一装配点）的职责。
// 任一成员允许为 nil：为空时对应的路由不注册，请求落到静态资源兜底并返回 404。
type Extensions struct {
	// Tools 全局工具注册表：mcp / skill 重载时需要往里替换分组。
	Tools tsvc.ToolRegistry
	// Mcp MCP 服务器注册表。
	Mcp mcp.Registry
	// Skills 技能注册表。
	Skills skillspi.SkillRegistry
	// Debug 调试探针扩展。
	Debug debugspi.DebugExtension
}


// OfExtensions 构造扩展聚合体，对应 Java WebExtensions.of(...)。
func OfExtensions(tools tsvc.ToolRegistry, m mcp.Registry, skills skillspi.SkillRegistry,
	dbg debugspi.DebugExtension) Extensions {
	return Extensions{Tools: tools, Mcp: m, Skills: skills, Debug: dbg}
}

// Deps web 层装配所需的全部依赖，对应 Java WebFactory.create 的长参数列表。
//
// Go 侧收敛成结构体传参：Java 的 create 已有 11 个形参，继续平铺会难以维护，
// 且结构体字段名在调用点自带文档效果（哪个 DAO 传给了哪个位置一目了然）。
type Deps struct {
	// Config 配置服务，提供主机、端口、根目录等配置信息。
	Config cfg.ConfigService
	// ModelConfigs 模型配置 DAO（/api/ai/config/models 系列路由）。
	ModelConfigs daosvc.IModelConfigDao
	// Workers worker DAO。
	Workers daosvc.IWorkersDao
	// Sessions worker 会话 DAO。
	Sessions daosvc.IWorkerSessionDao
	// Conversations 对话记录 DAO。
	Conversations daosvc.IConversationDao
	// Memory 记忆层（历史读写与上下文裁剪）。
	Memory msvc.MemoryStore
	// Agent Agent 服务：暴露画布驱动的 LoopSession（内置 Run 主循环已移除）。
	Agent agentsvc.Agent
	// RolePresets 角色预设 DAO，可为 nil（为空时 /api/ai/role-presets 不挂载）。
	RolePresets daosvc.IRolePresetDao
	// Tasks 任务 DAO，队列与续跑依赖它。
	Tasks daosvc.ITaskDao
	// Cycles 评审周期 DAO。
	Cycles daosvc.IReviewCycleDao
	// Verdicts 评审裁决 DAO。
	Verdicts daosvc.IReviewVerdictDao
	// Reviewers 评审员本体 DAO（深抽：独立包 src/internal/reviewer，委员会面板用）。
	Reviewers revdao.ReviewerDao
	// ReviewerRuns 评审跑次 DAO（委员会「历史」面板用）。
	ReviewerRuns revdao.ReviewerRunDao
	// ReviewerMessages 评审独立对话流 DAO（委员会「历史」明细用）。
	ReviewerMessages revdao.ReviewerMessageDao
	// ReviewerDecisions 评审决策 DAO（委员会「历史」明细用）。
	ReviewerDecisions revdao.ReviewerDecisionDao
	// ReviewerRunService 评审调度服务（worker 完成 task 后串行调度各评审员）。
	ReviewerRunService revsvc.ReviewerRunService
	// worker agent loop 画布（worker 自身的一对一属性，复用 worker 的 agent loop 驱动）。
	// 任一 DAO 或引擎为 nil 时，agent loop 路由不挂载（降级不阻断启动）。
	LoopAgentLoops loopdao.AgentLoopDao
	LoopNodes      loopdao.LoopNodeDao
	LoopEdges      loopdao.LoopEdgeDao
	LoopRuns       loopdao.LoopRunDao
	LoopNodeRuns   loopdao.LoopNodeRunDao
	LoopEngine     *loopsvc.Engine
	// Bus 输出总线（chat.SessionOutputBus）：由 cmd/server 在装配点创建并同时注入 ReviewerRunService 与
	// WorkerHandler，确保评审过程 review_round 事件与 worker 内容流共用同一总线，SSE 消费端能实时收到。
	// 为 nil 时退化为内部新建（兼容测试 / 老路径）。
	Bus *chat.SessionOutputBus
	// EventBus web 层事件总线：把评审员/跑次/任务/后台任务等数据变更通知转成事件，
	// 由 StatusStreamHandler 消费后通过 SSE 即时推送给浏览器，替代前端定时轮询。
	// 为 nil 时退化为内部新建（兼容测试 / 老路径）。
	EventBus *common.WebEventBus
	// Ext 可选扩展（tool / mcp / skill / debug 注册表）。
	Ext Extensions
	// Port HTTP 服务端口；0 表示随机端口（冒烟测试用）。
	Port int
	// DesktopFlags 登录项要带的桌面开关，即「这一进程与开机那条命令行的**不同之处**」
	// （app/desktop_flags.go 的 desktopFlagsOf 的产物）。注意它**不是**「开着哪几张脸」：
	// 缺省形状已是不写就起托盘，于是 `--no-tray` 也是一条偏离、也会出现在这份列表里 ——
	// 拿它的长度当「开没开桌面脸」用，恰好会把最该判掉的那一种（无头服务）判成开着。
	// reveal 那道闸门读的是下面那个 DesktopOn，不是这一份。
	DesktopFlags []string
	// DesktopOn 是本进程**真的开着至少一张桌面脸**（托盘或窗口）的现值，由 app 侧从
	// desktopFaces 的结果算好递进来。装配层只搬运：重新解析一遍会得到第二套判据。
	DesktopOn bool
	// WechatMgr 微信监听管理器（「worker 编辑窗 → 点启动」的落点）。为 nil 时
	// wechat/start|stop|status 三条路由仍注册，但统一返回「未装配」错误（降级不阻断）。
	WechatMgr *wechat.Manager
}

// Create 装配 HTTP 路由并返回 WebServer（尚未启动），对应 Java WebFactory.create。
//
// 装配步骤与 Java 完全一致：
//  1. 创建路由器（Router）与 WorkerHandler（内部自建 cancels / bus / dispatcher）
//  2. 注册各功能 Handler：Worker 管理、AI 配置、系统信息、文件系统、上传、角色预设
//  3. 注册可选扩展路由：/api/mcp/*、/api/skills/*、/api/tools、/api/debug/*
//  4. 注册健康检查接口 GET /api/health
//  5. 配置静态资源 fallback（支持前端 SPA 路由）
//  6. 创建 net/http 服务实例，onStop 钩子接 WorkerHandler.Shutdown
//
// 第二个返回值是 WorkerHandler：调用方需要它来触发重启续跑（ResumeAll）。
func Create(d Deps) (services.WebServer, *handler.WorkerHandler) {
	// 创建路由器，负责请求路由分发
	router := services.NewRouter()

	// WorkerHandler: worker 相关 API 的入口与协调器（同时是 chat.ChatEngineOwner 实现）
	// cancels / bus / dispatcher 由它内部自建并持有，故不像 Java 那样从外部传入 CancelRegistry
	// 总线：优先用装配点注入的同一实例（保证评审事件与内容流共用），否则内部新建（兼容测试）。
	bus := d.Bus
	if bus == nil {
		bus = &chat.SessionOutputBus{}
	}
	events := d.EventBus
	if events == nil {
		events = common.NewWebEventBus()
	}
	workerHandler := handler.NewWorkerHandler(bus, d.Config, d.ModelConfigs, d.Workers, d.Sessions,
		d.Conversations, d.Memory, d.Agent, d.Tasks, d.Cycles, d.ReviewerRuns, d.ReviewerDecisions, d.Reviewers, events)
	// 注入 agentloop 运行 DAO：任务列表给 failed 任务附带失败详情（点「失败」徽章展开）。
	workerHandler.SetLoopRunDao(d.LoopRuns)
	// 注入微信监听管理器：wechat start/stop/status 三条路由的落点（nil 时路由降级返回未装配）。
	workerHandler.SetWechatManager(d.WechatMgr)
	// 注入 worker 配置刷新器：使运行中 agent loop 每轮重新拉取最新 worker 配置（读穿缓存 + 保存失效），
	// worker 保存后立即生效，无需新会话/重启。
	if da, ok := d.Agent.(*agentimpl.DefaultAgent); ok {
		da.SetWorkerReloader(workerHandler.WorkerByID)
	}
	workerHandler.Register(router)

	// ConfigHandler: AI 配置相关 API（Provider 列表、模型配置 CRUD、连通性探测）
	handler.NewConfigHandler(d.ModelConfigs, d.Workers).Register(router)
	// TestRequestHandler: 调试代理（评审跑次「▶ 测试本次请求」弹窗用，服务端代发 HTTP 请求）
	handler.NewTestRequestHandler().Register(router)
	// BasicInfoHandler: 系统基础信息（运行参数维护）API
	handler.NewBasicInfoHandler(d.Config).Register(router)
	// FsHandler: 文件系统浏览 API（盘符、目录、工作区）
	handler.NewFsHandler(d.Config).Register(router)
	// DesktopAutostartHandler: 桌面形态的「开机自启」开关（GET 读状态 / POST 显式启停）。
	// 端口传 d.Port —— 即这个进程真正在监听的口（portOf 的结果），不是 config.Port()：
	// 登记成后者时 PWA 图标指向的地址开机后没人听。第三个参数同理带的是**现值**：
	// 这一进程与开机默认不同的那几面，登录项就该按那一份写（见 Deps.DesktopFlags）。
	handler.NewDesktopAutostartHandler(d.Config, d.Port, d.DesktopFlags...).Register(router)
	// DesktopOpenHandler: 桌面形态的两条代做 —— 把地址交给系统默认浏览器（原生窗口里没有新窗口
	// 这件事，#43），以及把已在跑的那个主界面带回前台（第二个实例被单实例锁拒掉时该做的事，#46）。
	// reveal 的退路要传两份宿主事实：本进程自己的地址（host 配成 0.0.0.0 时要换成能打开的那个），
	// 以及这个进程开没开桌面脸 —— 没开的那一个（纯后端、e2e 里那些 server）只能回 none，
	// 一条乱发的 POST 绝不该在服务器上弹出浏览器。这一格吃 d.DesktopOn 而不是
	// `len(d.DesktopFlags) > 0`：后者从 #68 起是「偏离清单」，`--no-tray` 也在里面。
	handler.NewDesktopOpenHandler(
		handler.DesktopHomeURL(d.Config.Host(), d.Port),
		d.DesktopOn,
	).Register(router)
	// UploadHandler: 图片上传 + 回看（/api/ai/uploads、/uploads/:file）
	handler.NewUploadHandler(d.Config).Register(router)
	// RolePresetHandler: 角色预设 CRUD API
	if d.RolePresets != nil {
		// Ext.Tools 是「AI 新建预设」的可选工具清单来源与幻觉工具名筛子；未装配时该路由自己报可见错误。
		handler.NewRolePresetHandler(d.RolePresets, workerHandler, d.Ext.Tools).Register(router)
	}

	// ReviewHandler: 评审委员会 API（CRUD + 委员会监控 + 手动触发）。
	// 评审编排层复用 WorkerHandler 的 dispatcher（生产-消费调度器）作为评审流水线的承载。
	reviewService := reviewimpl.NewReviewService(reviewimpl.Deps{
		Dispatcher: workerHandler.Dispatcher(),
		Memory:     d.Memory,
		Config:     d.Config,
		Cycles:     d.Cycles,
		Verdicts:   d.Verdicts,
		Tasks:      d.Tasks,
		Workers:    d.Workers,
		// 评审调度服务（深抽：独立包 src/internal/reviewer）：worker 完成 task 后由其串行调度评审员。
		ReviewerRun: d.ReviewerRunService,
		ReviewerDao: d.Reviewers,
		// 评审跑次与决策明细 DAO（委员会「历史」tab 一键清空用）。
		ReviewerRuns:      d.ReviewerRuns,
		ReviewerDecisions: d.ReviewerDecisions,
		// 评审阶段级事件（review_start / review_done(revising)）经总线下发到员工会话，
		// 使「正在审查」气泡在评审真正开始时即出现（与 worker handler 共用同一总线实例）。
		Bus: bus,
		// EventBus：评审员/跑次数据变更事件总线，StatusStreamHandler 消费后经 SSE 推给浏览器，
		// 替代前端对 /reviewers、/reviewer-runs 的定时轮询。
		EventBus: events,
	})
	// 嵌 agent loop 的串行评审：桥接引擎「任务完成」钩子到 reviewService.ReviewAfterTask。
	// ReviewAfterTask 在 worker drain 收尾时由 ChatSessionManager.postDrain 同步调用，
	// 作为一段同步串行步骤嵌在 worker agent loop 内（取代旧版独立异步 goroutine / 补审队列）。
	// 评审员按 order_no 串行上场，每人独占一整个闭环阶段（A 整轮 → B 整轮 → C 整轮），
	// FAIL 时通过 ContinueTask 把反馈作为修订子任务发回员工、由 postDrain 自动续跑当前 loop。
	workerHandler.Dispatcher().SetTaskDoneCallback(reviewService.ReviewAfterTask)
	handler.NewReviewHandler(reviewService, workerHandler, d.Reviewers, d.ReviewerRuns, d.ReviewerDecisions, d.ReviewerMessages).Register(router)

	// AgentLoopHandler: worker agent loop 画布 API（画布 1:1 挂在 worker 下，节点/连线 CRUD + 运行触发与详情）。
	// 画布样式与反思图一致，但多出判断/分支节点（judge/branch/validate）用于控制流程；
	// 由 worker 创建时自动 seeds 一份默认画布，编辑即改该 worker 的循环过程。
	if d.LoopEngine != nil && d.LoopAgentLoops != nil && d.LoopNodes != nil &&
		d.LoopEdges != nil && d.LoopRuns != nil && d.LoopNodeRuns != nil {
		// 注入聊天主链路：worker 有启用的 agent loop 画布时，对话按画布驱动（RunChat 内分发）。
		workerHandler.SetLoopEngine(d.LoopEngine)
		handler.NewAgentLoopHandler(d.LoopEngine, workerHandler,
			d.LoopAgentLoops, d.LoopNodes, d.LoopEdges, d.LoopRuns, d.LoopNodeRuns, d.Conversations).Register(router)
	}

	// KnowledgeHandler: 知识库 HTTP 出口（库清单与可用性读数 + 把一个本机目录灌进库）。
	// 服务本身是进程级单例（app/impl.go 里 kb.SetShared），这里只延迟取用——工厂可能跑在装配之前，
	// 而取用点在每次请求里，未装配时核心层的 nil 守卫会把它报成「不可用 + 原因」而不是 panic。
	handler.NewKnowledgeHandler(workerHandler).Register(router)

	// QdrantHandler: 本机向量库进程的管理出口（状态 / 拉起 / 收掉）。
	// 与知识库那两条同一个延迟取用形状：服务在 app/impl.go 里 kb.SetShared，工厂可能跑在其之前，
	// 而取用点在每次请求里——未装配时核心层的 nil 守卫回的是「未装配 + 原因」，不是 panic。
	handler.NewQdrantHandler().Register(router)

	// 可选扩展路由：mcp / skill / tools / debug（注册表由 cmd/server 装配后传入，未装配则跳过）
	registerExtensions(router, d.Config, d.Workers, d.Ext)

	// 健康检查接口：GET /api/health，返回服务状态、worker 数量、根目录与当前时间戳
	router.Get("/api/health", func(c *services.Ctx) error {
		count := 0
		if list, err := d.Workers.List(); err == nil {
			count = len(list)
		}
		c.Ok(jsonx.NewObject().
			Put("status", "ok").
			Put("workers", count).
			Put("rootDir", d.Config.RootDir()).
			Put("time", nowMs()))
		return nil
	})

	// 静态资源兜底：未命中任何 API 时回退到嵌入的前端 SPA（支持前端路由）。
	router.Fallback(handler.NewStaticHandler(staticFS).Handle)

	// 创建 HTTP 服务实例；onStop 钩子关闭 WorkerHandler 的任务线程池
	srv := impl.New(d.Config.Host(), d.Port, router, workerHandler.Shutdown)
	return srv, workerHandler
}

// Start 装配 + 重启续跑 + 启动监听（非阻塞），对应 Java 的 create(...) 后接 server.start()。
//
// 返回后 WebServer.BaseURL() 已可用；调用方负责阻塞驻留与 Stop。
func Start(d Deps) (services.WebServer, *handler.WorkerHandler, error) {
	srv, wh := Create(d)
	// 重启续跑：把上次进程遗留的 pending / running 任务重新排入队列
	wh.ResumeAll()
	if err := srv.Start(); err != nil {
		wh.Shutdown()
		return nil, nil, err
	}
	return srv, wh, nil
}

// registerExtensions 注册可选扩展路由：/api/mcp/*、/api/skills/*、/api/tools、/api/debug/*。
//
// 四者互相独立：任一注册表未装配（nil）时只跳过它自己，不影响其余路由。
// mcp / skill 的重载接口需要往全局 ToolRegistry 里替换工具分组，
// 因此 tools 为空时这两组路由也不挂载（否则 reload 必然空指针）。
func registerExtensions(router *services.Router, config cfg.ConfigService, workers daosvc.IWorkersDao, ext Extensions) {
	tools := ext.Tools

	if tools != nil && ext.Mcp != nil {
		handler.NewMcpHandler(config, tools, ext.Mcp).Register(router)
		// 挂载期不报「连了几台 / 有几个工具」：握手已挪到启动后台协程（见 app/impl.go 块 3），
		// 此刻两个读数恒为 0 —— 一条每次开机都误导人的日志。真读数由那条收尾日志给。
		log.Infof("已挂载 /api/mcp/*    （配置 %d 台，握手与工具灌入在后台进行）", ext.Mcp.ServerCount())
	}
	if tools != nil && ext.Skills != nil {
		handler.NewSkillHandler(config, tools, ext.Skills).Register(router)
		log.Infof("已挂载 /api/skills/* （技能 %d 个）", ext.Skills.Count())
	}
	if tools != nil {
		// 全局工具清单（function / skill / mcp 三类工具全部汇入同一注册表，按 group 区分）：
		// 供全屏能力自检面板的左侧侧边栏展示，并携带 parameters schema 以便前端预填 demo 表单。
		router.Get("/api/tools", func(c *services.Ctx) error {
			arr := jsonx.NewArray()
			for _, t := range tools.List() {
				arr.Add(jsonx.NewObject().
					Put("name", t.Name()).
					Put("group", t.Group()).
					Put("description", t.Description()).
					Put("readOnly", t.ReadOnly()).
					Put("parameters", t.Parameters()))
			}
			c.Ok(jsonx.NewObject().Put("count", arr.Size()).Put("tools", arr))
			return nil
		})

		// 能力自检（worker 弹窗「工具」页签的「工具测试」入口）：按 name 实际执行某个工具
		// （function / skill / mcp 桥接均可），返回执行结果文本或错误。
		// 可选 workerId：携带时以「该 worker 的工作目录」执行（与 agent 运行时同源解析），
		// 未携带 / worker 不存在时退回全局工作区。
		// 走注册表 Invoke：自动处理「未知工具」「panic」「执行失败」，并以文本回给调用方。
		router.Post("/api/tools/execute", func(c *services.Ctx) error {
			name := c.Str("name")
			if strings.TrimSpace(name) == "" {
				c.Fail(400, common.CodeBadRequest, "缺少参数: name")
				return nil
			}
			args := c.Json("args")
			if args == nil {
				args = jsonx.NewObject()
			}
			ctx := tsvc.OfConfig(resolveToolExecuteWorkdir(config, workers, c.Str("workerId")), config)
			res := tools.Invoke(name, args, ctx)
			c.Ok(jsonx.NewObject().
				Put("ok", res.Ok).
				Put("executed", true).
				Put("name", res.Name).
				Put("result", res.Output).
				Put("durationMs", res.DurationMs))
			return nil
		})
		log.Infof("已挂载 /api/tools + /api/tools/execute（工具 %d 个）", len(tools.List()))
	}
	if ext.Debug != nil {
		handler.NewDebugHandler(ext.Debug).Register(router)
		log.Infof("已挂载 /api/debug/*  （探针 %d 个）", ext.Debug.Count())
	}
}

// resolveToolExecuteWorkdir 解析 /api/tools/execute 的工作目录：
//   - workerId 为空或 workers DAO 未装配 → 全局工作区（旧行为兜底）；
//   - workerId 对应 worker 存在 → 与 agent 运行时同源解析（workingDir 缺省派生 <工作区>/<拼音大写>，
//     用户填的相对/绝对路径经安全校验，越界回退工作区）；
//   - workerId 查不到 → 全局工作区。
func resolveToolExecuteWorkdir(config cfg.ConfigService, workers daosvc.IWorkersDao, workerID string) string {
	ws := config.Workspace()
	if workers == nil || strings.TrimSpace(workerID) == "" {
		return ws
	}
	w, err := workers.FindByID(workerID)
	if err != nil || w == nil {
		return ws
	}
	return common.ResolveWorkerWorkingDir(w.WorkingDir, w.Name, ws)
}
