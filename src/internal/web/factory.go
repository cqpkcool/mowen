package web

import (
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	agentimpl "github.com/mowen/mowen-go/src/internal/agent/impl"
	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/applypilot"
	"github.com/mowen/mowen-go/src/internal/chat"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	debugspi "github.com/mowen/mowen-go/src/internal/debug/spi"
	"github.com/mowen/mowen-go/src/internal/functiongraph"
	"github.com/mowen/mowen-go/src/internal/groupchat"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
	mcp "github.com/mowen/mowen-go/src/internal/mcp"
	msvc "github.com/mowen/mowen-go/src/internal/memory/services"
	"github.com/mowen/mowen-go/src/internal/schedule"
	skillspi "github.com/mowen/mowen-go/src/internal/skill/spi"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/web/handler"
	"github.com/mowen/mowen-go/src/internal/web/impl"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/wechat"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// nowMs 当前毫秒时间戳（对应 Java System.currentTimeMillis()）。
func nowMs() int64 { return time.Now().UnixMilli() }

// log web 装配日志（Java 侧用 Log.out() 直接 println）。
var log = common.LogOf("WebFactory")

// wechatReaderAdapter 把 wechat.Manager 适配成 schedule.WechatReader（wechat_read 节点的数据源）。
// Manager 为 nil 时两个方法都安全返回「未就绪 / 无消息」，让 wechat_read 节点优雅跳过。
type wechatReaderAdapter struct{ m *wechat.Manager }

func (a wechatReaderAdapter) Status() (bool, string, error) {
	if a.m == nil {
		return false, "未装配微信管理器", nil
	}
	return a.m.Status()
}

func (a wechatReaderAdapter) ReadNew(sinceTS int64) ([]schedule.WechatMessage, error) {
	if a.m == nil {
		return nil, nil
	}
	msgs, err := a.m.ReadNew(sinceTS)
	if err != nil {
		return nil, err
	}
	out := make([]schedule.WechatMessage, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, schedule.WechatMessage{
			PeerID:   m.PeerID,
			PeerName: m.PeerName,
			Content:  m.Content,
			TS:       m.TS,
		})
	}
	return out, nil
}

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
	// worker agent loop 画布（worker 自身的一对一属性，复用 worker 的 agent loop 驱动）。
	// 任一 DAO 或引擎为 nil 时，agent loop 路由不挂载（降级不阻断启动）。
	LoopAgentLoops loopdao.AgentLoopDao
	LoopNodes      loopdao.LoopNodeDao
	LoopEdges      loopdao.LoopEdgeDao
	LoopRuns       loopdao.LoopRunDao
	LoopNodeRuns   loopdao.LoopNodeRunDao
	LoopEngine     *loopsvc.Engine
	// Bus 输出总线（chat.SessionOutputBus）：由 cmd/server 在装配点创建并注入 WorkerHandler，
	// 使内容流由同一总线承载，SSE 消费端能实时收到。为 nil 时退化为内部新建（兼容测试 / 老路径）。
	Bus *chat.SessionOutputBus
	// EventBus web 层事件总线：把任务/后台任务等数据变更通知转成事件，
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
	// DB 全局单连接底层库（与所有模块共用同一 *sql.DB）。定时任务模块直接在其上建表与读写
	// （建表走 IF NOT EXISTS，存量库安全）。为 nil 时定时任务模块降级不可用。
	DB *sql.DB
	// DesktopOn 是本进程**真的开着至少一张桌面脸**（托盘或窗口）的现值，由 app 侧从
	// desktopFaces 的结果算好递进来。装配层只搬运：重新解析一遍会得到第二套判据。
	DesktopOn bool
	// WechatMgr 微信监听管理器（「定时任务面板 → 微信自动回复 → 点启动」的落点）。为 nil 时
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
	// 总线：优先用装配点注入的同一实例，否则内部新建（兼容测试）。
	bus := d.Bus
	if bus == nil {
		bus = &chat.SessionOutputBus{}
	}
	events := d.EventBus
	if events == nil {
		events = common.NewWebEventBus()
	}
	workerHandler := handler.NewWorkerHandler(bus, d.Config, d.ModelConfigs, d.Workers, d.Sessions,
		d.Conversations, d.Memory, d.Agent, d.Tasks, events)
	// 注入 agentloop 运行 DAO：任务列表给 failed 任务附带失败详情（点「失败」徽章展开）。
	workerHandler.SetLoopRunDao(d.LoopRuns)
	// 节点运行 DAO 必须在这里（Register 之前）注入：经验提炼在 Register 里就把它收进字段，
	// 晚一步落进 SetLoopEngine 那条线，生成侧会一律报「读不到逐步请求与返回」。
	workerHandler.SetLoopNodeRunDao(d.LoopNodeRuns)
	// 注入微信监听管理器：wechat start/stop/status 三条路由的落点（nil 时路由降级返回未装配）。
	workerHandler.SetWechatManager(d.WechatMgr)

	// 通用定时任务（任务画布）：store + 执行器 + 进程级调度器。
	// 执行器的 Runner 复用 worker agent loop 引擎（与微信自动回复同一条触发入口）；
	// WechatReader 把微信管理器适配进 schedule 包（wechat_read 节点按需拉取新消息）。
	schedStore := schedule.NewStore(d.DB)
	if err := schedStore.EnsureSchema(); err != nil {
		log.Warnf("[schedule] 建表失败，定时任务模块不可用：%v", err)
	} else {
		exec := schedule.NewExecutor(schedule.ExecutorDeps{
			Runner: d.LoopEngine,
			Wechat: wechatReaderAdapter{d.WechatMgr},
		})
		sched := schedule.NewScheduler(schedStore, exec)
		sched.Start(15 * time.Second)
		workerHandler.SetScheduler(schedStore, sched)
	}

	// 工作流模块（模仿定时任务）：store + 执行器 + 进程级调度器（无任值守）。
	// 执行器的 Runner 由 applypilot 引擎驱动（自动投简历等工作流真正跑一轮投递）；
	// 用户自建工作流走通用图遍历记录执行。
	// ⚠ 刻意不预置任何工作流：老版本的两条内置（「默认工作流」/「自动投简历」）已整族删除
	// （2026-11-04 用户裁定「一点用也没有」，EnsureSchema 里按固定 id 清扫旧库残留行），
	// 启动后工作流列表是空树，由用户右键新建分类 / 工作流。
	wfStore := workflow.NewStore(d.DB)
	if err := wfStore.EnsureSchema(); err != nil {
		log.Warnf("[workflow] 建表失败，工作流模块不可用：%v", err)
		// 模块降级时把病因递到 HTTP 层：否则界面只会说「未装配」，用户对着一句
		// 无从排查的话，日志里那句真实原因（往往是老库迁移失败）根本看不见。
		workerHandler.SetWorkflowCause(err.Error())
	} else {
		// 工作流执行体：把 applypilot 引擎接到 Executor，使「自动投简历」等内置工作流真正跑一轮。
		// 安全默认：浏览器「未装配」（自动环节的投递一律如实转 needs_human，绝不假装成功），
		// 策略用 DefaultStrategy（AutoSubmit=false，一切值得投的职位先进人工审核闸门）；
		// 投递只由人工审核确认（or 显式开启 autoSubmit + 配好浏览器）触发。
		//
		// 持久化：默认用 SQLite（与 workflow 同库、全局单连接），使职位/投递/简历版本跨重启可累积；
		// EnsureSchema 失败则回落内存版，保证模块不致命降级。
		// 回落这件事不能只停在日志里：内存版的每一条读都「成功」，跨轮去重与每家公司上限于是对着一份
		// 重启即忘的表说话，同一批职位会被投第二遍。把病因交给 AutoPilot，每一轮的自动提交一律降级为需人工。
		wfRepo := applypilot.Repo(workflow.NewMemRepo())
		wfRepoVolatile := ""
		sr := applypilot.NewSQLiteRepo(d.DB)
		if serr := sr.EnsureSchema(); serr == nil {
			wfRepo = sr
		} else {
			wfRepoVolatile = "投递记录库没落成持久化（" + serr.Error() + "），上一轮投过的记录不在这份表里"
			log.Warnf("[workflow] applypilot SQLite 建表失败，回落内存仓储：%v", serr)
		}
		// 招聘看板：从 <rootDir>/applypilot/boards.json 加载公开 posting API 接入（零 token 抓取）。
		// 这一份只当装配期兜底快照（单测与没接现读的裁剪构建走它）；生产每一轮现读见 wfBoards.Source()——
		// 界面上「保存」只改盘，快照跟不上（与档案那一族同一个病根，第 15 轮）。
		wfBoards := newApplyBoardService(func() string {
			return filepath.Join(d.Config.RootDir(), common.ApplyPilotDirName, "boards.json")
		}, &http.Client{Timeout: 15 * time.Second}, common.LogOf("ApplyBoards"))
		// 站点工作流（第 18 轮）：ap_site_flows 与投递记录同一条连接，建表单独试一次。
		// 建不出来必须把病因带到 HTTP 层——否则界面上「这个招聘源还没生成工作流」会把库的故障说成用户没操作。
		var wfSiteFlows applypilot.SiteFlowStore
		wfSiteFlowCause := ""
		if ferr := sr.EnsureSiteFlowSchema(); ferr != nil {
			wfSiteFlowCause = ferr.Error()
			log.Warnf("[workflow] 站点工作流建表失败：%v", ferr)
		} else {
			wfSiteFlows = sr
			// 上一进程被杀留下的「生成中」行在这一轮开工之前收成失败并点名（见那一条的注释）。
			// 排在服务开始接请求之前是承重的：界面上那一枚角标读的就是这一行，
			// 晚一步就等于让第一次 GET 先把那句「跑完自动更新」的谎话画到屏幕上。
			if n, serr := sr.SettleStaleSiteFlowGenerating(); serr != nil {
				log.Warnf("[workflow] 站点工作流的残留「生成中」行没收成：%v", serr)
			} else if n > 0 {
				log.Infof("[workflow] 站点工作流启动清扫：把上一轮残留的「生成中」%d 份收成失败（这个进程在那一轮跑完之前重启过）", n)
			}
		}
		boardsPath := wfBoards.boardPath()
		boards, berr := applypilot.LoadBoards(boardsPath)
		if berr != nil {
			// 只进日志就够了：这一轮的病因由现读那条通道画到界面上（见 BoardsRead.Cause），
			// 装配期这里说什么都不会与那句分叉，因为判定不读这份快照。
			log.Warnf("[workflow] 读取 boards.json 失败：%v", berr)
		}
		wfRegistry := applypilot.BuildRegistry(boards, &http.Client{Timeout: 15 * time.Second})
		wfStrategy := applypilot.DefaultStrategy()
		// 浏览器：默认「未装配」——任何自动投递都会如实转 needs_human，绝不假装成功；
		// 需要真实投递的环境显式设 MOWEN_APPLYPILOT_BROWSER=playwright（要求 node + playwright）。
		var wfBrowser applypilot.BrowserEngine = applypilot.UnavailableBrowser{}
		if strings.EqualFold(os.Getenv("MOWEN_APPLYPILOT_BROWSER"), "playwright") {
			wfBrowser = applypilot.NewPlaywrightDriver()
		}
		// 装配期那一份档案与由它派生的抓取条件，只作兜底快照（每轮现读见 Candidates）。
		wfCandidate, wfCandidateCause := loadApplyCandidate(d.Config.RootDir())
		// 没有档案时不拼 Query：runner 会以 RunSkipped 点名配置文件，而不是拿示例身份跑一轮。
		wfQuery := applyCandidateQuery(wfCandidate)
		wfAP := applypilot.New(applypilot.Deps{
			Registry: wfRegistry,
			// 招聘源每轮现读：界面上加完看板点「立即运行」就要真抓到，不必重启（第 15 轮）。
			// 不接这一根线时，装配期那份注册表会一直赖在判定里，读起来像「保存没生效」。
			Boards:   wfBoards.Source(),
			Browser:  wfBrowser,
			Strategy: wfStrategy,
			Repo:     wfRepo,
			// 建表失败那句病因（空 = 记录会落盘）：非空时每一轮自动提交一律降级为需人工并点名（见 N-4）。
			RepoVolatileCause: wfRepoVolatile,
			// 简历定制：接全局默认模型 + docproc 的 Markdown→docx 写手。
			// 花不花这份 token 由画布决定（有 wf_tailor 节点才跑，见 workflow.wantsTailor），
			// 这里只负责「能不能跑」；没配全局默认模型时每一步都如实报错并回退档案原件。
			LLM:      newApplyModelTailor(d.ModelConfigs, d.Config, common.LogOf("ApplyPilot")),
			Renderer: newApplyDocxRenderer(d.Config),
			Log:      common.LogOf("ApplyPilot"),
		})
		wfRunner := workflow.NewApplyPilotRunner(workflow.ApplyPilotRunnerDeps{
			AutoPilot:      wfAP,
			Candidate:      wfCandidate,
			CandidateCause: wfCandidateCause,
			// 每轮现读档案：界面上「保存」只改盘，内存里那份装配期快照跟不上——
			// 不接这一根线，用户配完档案点「立即运行」照样回「无候选人配置」。
			Candidates: applyCandidateSource(d.Config.RootDir),
			Query:      wfQuery,
			// 通用画布（没有投递节点的那些）真执行：与定时任务同一个派发入口，
			// 把画布步骤交给工作流绑定的员工的 agentloop 画布去跑。
			Loop: d.LoopEngine,
			Log:  common.LogOf("WorkflowRunner"),
			// 站点回放（第 18 轮两节点画布）：读的是与生成链同一张 ap_site_flows、同一条连接。
			// 建表失败那句病因一并递给 Runner，让「这一轮没投」说的是库坏了，不是用户没生成（口径②）。
			SiteFlows:      wfSiteFlows,
			SiteFlowsCause: wfSiteFlowCause,
			// 执行器按每一轮那条工作流自己绑定的员工身份现造：文件参数（简历路径、截图）是相对
			// 该员工工作目录解析的，装配期钉死一个身份会让两个员工的画布读到同一个目录。
			StepRunners: func(workerID string) applypilot.StepRunner {
				return NewBrowserStepRunner(d.Ext.Tools, d.Config, d.Workers, workerID)
			},
			// 线性调用流水线（2026-11-07 整体替换）：工具步骤直调全局注册表上的那一枚工具，
			// 模型步骤用固化的实发 request 单次生成。两者的员工工作目录 / 模型身份都现取，
			// 与「按第几步执行」无关，故这里只接一个执行器而不是按 workerID 造一堆。
			Pipeline: newWorkflowPipelineExecutor(d.Ext.Tools, d.Config, d.Workers, d.ModelConfigs),
		})
		wfExec := workflow.NewExecutor(wfRunner).SetLogger(common.LogOf("WorkflowExecutor"))
		wfSched := workflow.NewScheduler(wfStore, wfExec)
		wfSched.Start(15 * time.Second)
		// 档案服务：读盘上的 candidate.json、把简历正文交给模型抽草稿、原子落盘。
		wfCand := newApplyCandidateService(d.Config.RootDir, d.ModelConfigs, d.Config, common.LogOf("ApplyCandidate"))
		workerHandler.SetWorkflow(wfStore, wfSched, wfAP, wfCand, wfBoards)
		// 生成链复用同一个 agentloop 派发入口（与通用画布同一执行路径），跑完自己把状态写回 ap_site_flows。
		workerHandler.SetSiteFlow(
			workflow.NewSiteFlowGenerator(workflow.SiteFlowGeneratorDeps{
				Loop: d.LoopEngine, Flows: wfSiteFlows, Log: common.LogOf("SiteFlowGen")}), wfSiteFlows, wfSiteFlowCause)
	}

	// Function Graph 服务端存档（2026-11-11）：与工作流同一套装配口径——建表成功才 Set，
	// 失败把病因递到 HTTP 层，界面才不会只说一句无从排查的「未装配」。
	fgStore := functiongraph.NewStore(d.DB)
	if err := fgStore.EnsureSchema(); err != nil {
		log.Warnf("[functiongraph] 建表失败，Function Graph 服务端存档不可用：%v", err)
		workerHandler.SetFunctionGraphCause(err.Error())
	} else {
		workerHandler.SetFunctionGraphStore(fgStore)
	}

	// 群聊模块（2026-11-18）：与 Function Graph 同一装配口径——先建自己的三张表，
	// 再把 Engine 注入 WorkerHandler。resolver 用 worker DAO（成员名/存活），hub 复用状态流事件总线，
	// runner 直接传 LoopEngine（RunForWorker 满足 groupchat.Runner）。任一建表失败则模块降级 503。
	gcStore := groupchat.NewStore(d.DB)
	if err := gcStore.EnsureSchema(); err != nil {
		log.Warnf("[groupchat] 建表失败，群聊模块不可用：%v", err)
	} else {
		resolver := &groupchat.DAOResolver{Workers: d.Workers}
		hub := &groupchat.BusHub{Events: events}
		workerHandler.SetGroupChatEngine(groupchat.NewEngine(gcStore, resolver, d.LoopEngine, hub))
	}

	// 注入 worker 配置刷新器：使运行中 agent loop 每轮重新拉取最新 worker 配置（读穿缓存 + 保存失效），
	// worker 保存后立即生效，无需新会话/重启。
	if da, ok := d.Agent.(*agentimpl.DefaultAgent); ok {
		da.SetWorkerReloader(workerHandler.WorkerByID)
	}
	workerHandler.Register(router)
	// 经验提炼的四枚辅助能力做成 function calling 工具，注册进全局 ToolRegistry：
	// 工具管理面板可见 / 可勾选，模型也能按 tool_calls 驱动「读轨迹 → 整理 → 试跑 → 修复」。
	// 必须排在 Register 之后（经验 handler 在 Register 里才构造出来）。
	workerHandler.RegisterExperienceTools(d.Ext.Tools)

	// ConfigHandler: AI 配置相关 API（Provider 列表、模型配置 CRUD、连通性探测）
	handler.NewConfigHandler(d.ModelConfigs, d.Workers).Register(router)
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
	// UploadHandler: 文件上传 + 回看（/api/ai/uploads、/uploads/:file）
	// PDF 转 Markdown 已改为 function calling（pdf_to_markdown 工具，见 tool/factory.go）：
	// 上传侧只做本地文本层提取，不再调大模型。
	handler.NewUploadHandler(d.Config).Register(router)
	// RolePresetHandler: 角色预设 CRUD API
	if d.RolePresets != nil {
		// Ext.Tools 是「AI 新建预设」的可选工具清单来源与幻觉工具名筛子；未装配时该路由自己报可见错误。
		handler.NewRolePresetHandler(d.RolePresets, workerHandler, d.Ext.Tools).Register(router)
	}

	// AgentLoopHandler: worker agent loop 画布 API（画布 1:1 挂在 worker 下，节点/连线 CRUD + 运行触发与详情）。
	// 画布样式与反思图一致，但多出判断/分支节点（judge/branch/validate）用于控制流程；
	// 由 worker 创建时自动 seeds 一份默认画布，编辑即改该 worker 的循环过程。
	if d.LoopEngine != nil && d.LoopAgentLoops != nil && d.LoopNodes != nil &&
		d.LoopEdges != nil && d.LoopRuns != nil && d.LoopNodeRuns != nil {
		// 注入聊天主链路：worker 有启用的 agent loop 画布时，对话按画布驱动（RunChat 内分发）。
		workerHandler.SetLoopEngine(d.LoopEngine)
		handler.NewAgentLoopHandler(d.LoopEngine, workerHandler,
			d.LoopAgentLoops, d.LoopNodes, d.LoopEdges, d.LoopRuns, d.LoopNodeRuns, d.Conversations,
			// 工具注册表：上传整理那一趟唯一真调用工具的入口（其余路由不碰）。
			d.Ext.Tools).Register(router)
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
	registerExtensions(router, d.Config, d.Workers, d.ModelConfigs, d.Ext)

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
func registerExtensions(router *services.Router, config cfg.ConfigService, workers daosvc.IWorkersDao,
	modelConfigs daosvc.IModelConfigDao, ext Extensions) {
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
		// 「工具调用」自检：真发一轮带工具的模型请求，判的是 function calling 协议现场
		// （出站 tools / parallel_tool_calls、finish_reason、tool_calls 执行、提醒判据），
		// 与上面那条只跑工具、模型不参与的分开。模型配置值表未装配时这页没有可选模型，不挂。
		if modelConfigs != nil {
			handler.NewToolCallProbeHandler(tools, modelConfigs, config, func(workerID string) string {
				return resolveToolExecuteWorkdir(config, workers, workerID)
			}).Register(router)
			log.Infof("已挂载 /api/tools/call-protocol")
		}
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
