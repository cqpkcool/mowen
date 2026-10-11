package app

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"

	"github.com/mowen/mowen-go/src/internal/agent"
	"github.com/mowen/mowen-go/src/internal/bg"
	"github.com/mowen/mowen-go/src/internal/chat"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao"
	"github.com/mowen/mowen-go/src/internal/debug"
	"github.com/mowen/mowen-go/src/internal/instancelock"
	"github.com/mowen/mowen-go/src/internal/kb"
	// kb/gemma 与 kb/qdrant 在各自 init 里把实现类注册进 kb 工厂；不引入则知识域只剩降级替身
	// （与上面 mcp/impl 那一行同一套形状）。gemma 在 CGO_ENABLED=0 下注册的构造器会答「本二进制为纯 Go 构建」，
	// 节点把它作为不可用原因报出来，而不是静默零召回。
	_ "github.com/mowen/mowen-go/src/internal/kb/gemma"
	_ "github.com/mowen/mowen-go/src/internal/kb/qdrant"
	"github.com/mowen/mowen-go/src/internal/mcp"
	// mcp/impl 在 init 中把具体实现注册进 mcp 工厂；不引入则 mcp.Create 降级为空注册表。
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/e2erun"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
	_ "github.com/mowen/mowen-go/src/internal/mcp/impl"
	mem "github.com/mowen/mowen-go/src/internal/memory"
	revdao "github.com/mowen/mowen-go/src/internal/reviewer/dao"
	revimpl "github.com/mowen/mowen-go/src/internal/reviewer/impl"
	"github.com/mowen/mowen-go/src/internal/skill"
	"github.com/mowen/mowen-go/src/internal/smoke"
	"github.com/mowen/mowen-go/src/internal/tool"
	"github.com/mowen/mowen-go/src/internal/wechat"
	"github.com/mowen/mowen-go/src/internal/web"
	"github.com/mowen/mowen-go/src/internal/web/handler"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// serverApp 是 ServerApp 接口的默认实现：封装全部模块装配与两种运行模式。
type serverApp struct{}

// exitAlreadyRunning 是「已有实例在跑」的专用退出码。
//
// 与 1（真故障）分开，是为了让开机自启的包装脚本 / 计划任务不把重复启动当成崩溃：
// 桌面版迟早会被塞进「登录时拉起」，那种写法最忌讳的就是看到非零就疯狂重启。
const exitAlreadyRunning = 3

// Assembly 装配产物：server + WorkerHandler（续跑入口）+ 关闭钩子。
//
// Cleanup 只负责关闭 web 层之外的模块（扩展注册表与数据库）；
// WorkerHandler 的任务线程池由 WebServer.Stop 的 onStop 钩子关闭（见 web.Create）。
type Assembly struct {
	Server  services.WebServer
	Worker  *handler.WorkerHandler
	Cleanup func()
}

// Build 装配全部模块并构造 WebServer（未启动）。
//
// dbPath 为空时调用方负责提供临时库；port 取 0 表示由系统分配随机端口。
// 导出供冒烟测试等复用同一套装配逻辑（对应原 main.build）。
//
// 倒数第二个形参 `desktopOn` 与末尾那个可变的 `desktopFlags` 是**两件不同的事**，别并成一个：
//   - desktopFlags = 「登录项要带的偏离项」，由 desktopFlagsOf 与开机缺省一比得到。#68 之后
//     缺省是不写就起托盘，所以 `--no-tray` 也会出现在这份列表里 —— 它的长度说的是「偏离了几条」，
//     不是「开着几张脸」。把后者当前者用，得到的恰好是最该判掉的那一种：一个把托盘明确关掉的
//     无头服务（e2e 里那些 server 就是这一种），它的 reveal 会去起一个真浏览器。
//   - desktopOn = 「此刻真的开着至少一张桌面脸」，只能从 desktopFaces 的结果来。
//
// 走可变参数而不是把 desktopFlags 也做成固定形参：冒烟那条路压根没有桌面脸，硬要它写一个 `nil`
// 上去，后来人读到会以为「冒烟也在挂桌面开关」，而那正是这条参数要防止的那类误解。
// desktopOn 就没有这个误会可生 —— 冒烟确实要写 `false`。
func Build(config cfg.ConfigService, dbPath string, port int, desktopOn bool, desktopFlags ...string) (*Assembly, error) {
	// 1) 持久化与记忆层（内置角色预设 / 模型配置在 NewFactory 中幂等播种）
	factory, err := dao.NewFactory(dbPath)
	if err != nil {
		return nil, fmt.Errorf("打开数据库失败 %s: %w", dbPath, err)
	}
	memory := mem.NewMemoryStore(factory.Conversations, factory.Sessions)

	// 评审员独立数据层（深抽：src/internal/reviewer，独立包 + 独立表）。
	revDao, revRunDao, revMsgDao, revDecDao := revdao.NewSqliteReviewerDaos(factory.DB())

	// 2) 工具注册表与 Agent
	tools := tool.Create(config, factory.Workers, factory.ModelConfigs, factory.RolePresets)
	ag := agent.Create(config, factory.Conversations, memory, tools)

	// 事件总线：评审员/跑次/任务/后台任务/agent loop 画布等数据变更事件统一发布到此处，
	// 由 StatusStreamHandler 订阅后经 SSE 实时推给浏览器，替代前端定时轮询。
	// 建在 loopEngine 之前：引擎的 Deps 要拿它发 agent_loops（见 loopsvc.Deps.NotifyLoopStatus）。
	events := common.NewWebEventBus()

	// worker agent loop 画布独立数据层（深抽：src/internal/loop，独立包 + 独立表，1:1 挂在 worker 下）。
	// 编排引擎复用 worker 的 agent loop（同反思引擎 X-1），按画布节点/连线驱动单轮内部流程，可成环。
	loopAgentLoopDao, loopNodeDao, loopEdgeDao, loopRunDao, loopNodeRunDao := loopdao.NewSqliteLoopDaos(factory.DB())
	// 开机对账（对齐 tasks 的 ResetRunningToPending）：画布 status 是「有在飞 run」的派生态，
	// 上次进程若在 run 中途消失（panic / kill），这行就永远停在 running，
	// 前端据它把画布锁成只读，结构编辑再也点不动。此刻必然没有在飞 run，running 全是孤儿。
	if n, err := loopAgentLoopDao.ResetRunningToIdle(); err != nil {
		common.LogOf("App").Warnf("agent loop 画布状态开机对账失败: %v", err)
	} else if n > 0 {
		common.LogOf("App").Infof("agent loop 画布状态开机对账：%d 张残留运行中画布已收回空闲", n)
	}
	loopEngine := loopsvc.NewEngine(loopsvc.Deps{
		Agent:    ag,
		Workers:  factory.Workers,
		Sessions: factory.Sessions,
		Config:   config,
		Loops:    loopAgentLoopDao,
		Nodes:    loopNodeDao,
		Edges:    loopEdgeDao,
		Runs:     loopRunDao,
		NodeRuns: loopNodeRunDao,
		// 画布展示态一变就广播 agent_loops：聊天主链路的 run 不经 web handler，
		// 以前没人替它发这个事件，开着的画布弹窗会停在开窗那一刻的只读锁上。
		NotifyLoopStatus: func(workerID, _ string) {
			events.Publish(common.WebEvent{Type: common.EventAgentLoops, WorkerID: workerID})
		},
	}, loopsvc.Params{
		// agent loop 引擎上限：对齐「24 小时以上长任务」默认配置
		// （ai.loop.timeLimitMs / ai.loop.maxModelCalls / ai.loop.maxNodeExecs），
		// 由 ConfigService 读取 resources 默认值（48h / 20000 / 0=按画布宽度自动推导），支持后台 UI 热改。
		CallLimit:    config.LoopMaxModelCalls(),
		TimeLimitMs:  config.LoopTimeLimitMs(),
		ExecLimit:    config.LoopMaxNodeExecs(),
		RunRetention: 20,
	})

	// 2.6) 知识库域（接口 + 实现类 + 工厂 + 独立包，与 engine/mcp 同一套形状）。
	//
	// 这里只登记进程级服务，不做任何探测、不加载模型：Service 里两个实现类都是懒构造
	// （EmbeddingGemma 2 的权重 174MB，而绝大多数 worker 从没点过知识库节点），
	// 构造点放在这里等于让每次启动都付一次磁盘读 + 一次 Qdrant 探活。
	//
	// 配置走 KBConfig 那一层而不是整个 ConfigService：后者是全仓最广的契约，
	// 知识域只用到 14 枚 ai.kb.* 键。断言失败（自定义配置实现没带上这批键）时不装配，
	// 于是画布上的知识节点报「知识库服务未装配」——那是看得见的错误，
	// 比拿一份出厂配置去跑、让用户以为「改了 properties 不生效」便宜得多。
	var kbSvc *kb.Service
	kbCfg, ok := config.(cfg.KBConfig)
	if !ok {
		common.LogOf("App").Warnf("[kb] 配置实现未覆盖知识域键（cfg.KBConfig），知识库域本次不装配；" +
			"画布上的知识库检索节点会报「服务未装配」而不是静默零召回")
	} else {
		kbConf := kb.ConfigFrom(kbCfg)
		// 数据根下的工作区是「节点/面板那两格留空时该灌哪个目录」这条缺省的推导基准，
		// 它不在 ai.kb.* 里（是数据根派生量，不是用户旋钮），只能在这里递进去。
		// 漏递的后果不是报错而是缺省失效：DefaultCorpusDir 给空串，节点报「工作目录也推不出来」，
		// 用户看到的是一句与生产环境对不上的话（测试夹具里才是真没接线）。
		kbConf.WorkspaceRoot = config.Workspace()
		// 数据根本身要单独递一份：它是「本机 qdrant.exe 该去哪儿找」的唯一出处
		// （<DataRoot>/qdrant），而它同样不在 ai.kb.* 里——是这份安装的派生量，不是用户旋钮。
		// 漏递的后果与 WorkspaceRoot 那条同族：管理器退化成「未装配」的解释器，
		// 菜单里那一项点开了只会说推不出路径，而路径其实一直都在。
		kbConf.DataRoot = config.RootDir()
		kbSvc = kb.NewService(kbConf, kb.NewSqliteMeta(factory.DB(), nil))
		kb.SetShared(kbSvc)
	}

	// 3) 扩展：mcp / skill / debug（无配置时各自降级为空注册表，不阻断启动）
	//
	// MCP 握手**不**在本函数上等：Build() 一直跑到 runServe 才 net.Listen，而一台不响应的
	// 服务器最坏能拖满「握手 30s × initialize/tools/list 两次请求」—— 那段时间端口还不存在，
	// 界面上什么都不知道。Create 只装配不建连，握手交给下面的后台协程。
	//
	// 工具组必须先占位、连完再补灌一次：AllTools() 出来的是一份快照数组而不是活的视图，
	// 少了第二次 ReplaceGroup，MCP 工具就永远进不了全局注册表（面板却照样显示"已连接 N 个工具"）。
	// 这条"后台灌组"的路不是新发明：/api/mcp/reload 一直是同样两行，且一直跑在 HTTP 协程里
	// 与在飞轮次并发（见 mcp_handler.go 的 reload）。

	// 3.2) 微信 1:1 自动回复接入（进程内 companion + 工具 + 显式启动的监听）：
	//   - companion 在 mowen 进程内（接口+实现+工厂+独立包），零第三方程序；
	//   - 三个工具（wechat_read_messages / wechat_send_message / wechat_get_history）注册进 "wechat" 分组，
	//     供画布内模型自主调用（合并进能力白名单）；
	//   - 监听不随全局配置自动启动：worker 编辑窗勾选「启用微信自动回复」并保存后，在该 worker 上
	//     点「启动微信监听」才拉起（POST /api/ai/workers/:id/wechat/start），运行配置取该 worker 的
	//     merged（worker 覆盖优先，回落全局），targetWorkerId 留空即以该 worker 为回复目标。
	// Manager 自身实现 Client：工具只注册一次，companion 按 mode 重建后工具自动跟随。
	wechatMgr := wechat.NewManager(wechat.ConfigFromService(config))
	wechat.Register(tools, wechatMgr)
	common.LogOf("App").Infof("[wechat] 接入层就绪（默认 mode=%s）；监听由 worker 编辑窗显式启动，当前未启动",
		config.WeChatMode())

	mcpReg := mcp.Create(config)
	skills := skill.Start(config)
	// MCP / 技能桥接出来的工具整体替换进全局注册表的对应分组
	tools.ReplaceGroup("mcp", mcpReg.AllTools())
	tools.ReplaceGroup("skill", skills.AllTools())
	dbg := debug.Start(config, tools, factory.Workers, factory.Sessions, mcpReg, skills)
	go func() {
		mcpReg.Start()
		n := tools.ReplaceGroup("mcp", mcpReg.AllTools())
		common.LogOf("App").Infof("[mcp] 后台握手完成：连接 %d/%d 台，工具 %d 个已灌进注册表",
			mcpReg.ConnectedCount(), mcpReg.ServerCount(), n)
	}()

	// 3.5) 评审调度服务（深抽：src/internal/reviewer，独立包 + 独立表）。
	// 总线 bus 与 HTTP 层共用同一实例：评审生命周期事件（review_start / review_done / review_error）
	// 经它下发，SSE 消费端（/chat/stream）即能实时收到；评审过程本身不再下发给前端。
	bus := &chat.SessionOutputBus{}
	// 后台任务存储为进程级单例：注入同一事件总线，使任务创建/完成/kill 也能经 SSE 即时推送。
	bg.SetEventBus(events)
	reviewerFactory := revimpl.NewDefaultReviewerFactory(config, tools, factory.Conversations, bg.Instance())
	// 注入 factory.Tasks 用于解析「评审内容 = 整条任务链」（需求第八节：root_task_id + 各环来源与角色名）。
	reviewerRunSvc := revimpl.NewDefaultReviewerRunService(revDao, revRunDao, revMsgDao, revDecDao, reviewerFactory, factory.Workers, factory.Tasks, factory.ModelConfigs, bus, config)

	// 4) HTTP 路由装配（唯一入口：internal/web.Create）
	server, workerHandler := web.Create(web.Deps{
		Config:        config,
		Bus:           bus,    // 与 ReviewerRunService 共用同一 *chat.SessionOutputBus（评审生命周期事件直播）
		EventBus:      events, // 与 HTTP 各 Handler 共用同一 *common.WebEventBus（数据变更事件驱动前端刷新）
		ModelConfigs:  factory.ModelConfigs,
		Workers:       factory.Workers,
		Sessions:      factory.Sessions,
		Conversations: factory.Conversations,
		Memory:        memory,
		Agent:         ag,
		RolePresets:   factory.RolePresets,
		Tasks:         factory.Tasks,
		Cycles:        factory.Cycles,
		Verdicts:      factory.Verdicts,
		// 评审员独立存储 DAO 与调度服务（委员会面板 + worker 完成钩子串行评审）。
		Reviewers:          revDao,
		ReviewerRuns:       revRunDao,
		ReviewerMessages:   revMsgDao,
		ReviewerDecisions:  revDecDao,
		ReviewerRunService: reviewerRunSvc,
		// worker agent loop 画布（worker 自身的一对一属性，复用 worker 的 agent loop 驱动）。
		LoopAgentLoops: loopAgentLoopDao,
		LoopNodes:      loopNodeDao,
		LoopEdges:      loopEdgeDao,
		LoopRuns:       loopRunDao,
		LoopNodeRuns:   loopNodeRunDao,
		LoopEngine:     loopEngine,
		Ext:            web.OfExtensions(tools, mcpReg, skills, dbg),
		Port:           port,
		// 最后一跳：Build 收了却不递给 HTTP 面，编译与运行都不说话，表现是「在网页上点的那次开启
		// 登记出来的行没有桌面开关」—— 与只修一半是同一件事，故判据钉在这里（见 desktop_flags_test）。
		DesktopFlags: desktopFlags,
		// 同一个道理的另一半：reveal 那道闸门读的是这一格，装配层不重新判一遍「开着几张脸」。
		DesktopOn: desktopOn,
		// 微信监听管理器：worker 编辑窗「启动微信监听」按钮的落点（start/stop/status）。
		WechatMgr: wechatMgr,
	})

	// 取消登记处共享（P1-3 修 R-5）：WorkerHandler 自带 cancels，评审 loop 须查询同一实例才能感知
	// 用户在 web 端点的「停止」。workerHandler 在 web.Create 内创建，故在此（构造之后）注入。
	reviewerRunSvc.SetCancels(workerHandler.Cancels())
	// 评审调度是否异步剥离 drain（P1-4，★架构级，默认关）：true 时评审链交给独立评审池、drain 立即释放 worker 调度槽。
	// 需跑通全部现有 e2e 后再默认打开（config review.async）。
	workerHandler.SetReviewAsync(config.ReviewAsync())

	cleanup := func() {
		// 浏览器族排在最前：它是这一段里唯一会等外部进程的（上限见 nuphus.browserReapWait）。
		// 放在关库之后 = 让一个卡死的 Chrome 挡在 SQLite 句柄归还前面，而那正是用户唯一能看见的
		// 「退出很慢」；反过来它自己收不掉也只该挡住自己那一格。
		wechatMgr.Stop()
		tool.ShutdownBrowser()
		dbg.Stop()
		mcpReg.Stop()
		skills.Stop()
		// 知识域没装配时 kbSvc 是 nil，而 Service.Close 对 nil 安全（见其函数体第一行）；
		// 排在关库之前：那条 HTTP 连接池与台账同属一个进程，退出的顺序应当与启动相反。
		_ = kbSvc.Close()
		_ = factory.Close()
	}
	return &Assembly{Server: server, Worker: workerHandler, Cleanup: cleanup}, nil
}

// Run 解析参数并分派到对应模式，返回进程退出码。
func (s *serverApp) Run(args []string) int {
	// 日志的唯一出口，所以它必须排在**任何一句日志**之前 —— 包括下面那几条「启动失败」。
	//
	// 为什么在这里而不在 runServe 里（2026-10-07 之前就在 runServe）：那时每一条日志还往
	// stdout/stderr 各拷一份，早退路径上少一个文件出口只是少一份拷贝；现在文件是唯一去处，
	// 而参数判非法、冒烟、--autostart 三条路都到不了 runServe，那句「启动失败: …」会就此消失。
	// 交付的 exe 是 GUI 子系统（双击起来名下没有控制台），于是「消失」的表现是
	// 双击图标什么都没发生、也没有任何一行可查 —— 正是 #52 那一族要消灭的症状。
	//
	// 取根用 ResolveRootDir 而不是 CreateFromArgs：这里只要那个目录，不需要整份配置，
	// 而 runServe 稍后自己会建（同一个 args，同一个结果）。
	common.SetLogDir(cfg.ResolveRootDir(args))

	// 开机自启的登记命令先走：它不开库、不起监听，也绝不能去抢单实例锁 ——
	// 用户最自然的用法就是「一边开着服务一边把它加进登录项」。
	if mode, rest, ok := autostartRequest(args); ok {
		return s.RunAutostart(mode, rest)
	}

	smoke := false
	rest := make([]string, 0, len(args))
	for _, a := range args {
		if a == "--smoke" {
			smoke = true
			continue
		}
		rest = append(rest, a)
	}
	// --tray 在这里摘掉而不是留给服务模式入口：冒烟模式也要拿到一份干净的参数。
	// 摘的同时记下「写没写过」—— 2026-09-28 起托盘是不写就开着的默认，
	// 于是「没写」与「写了 false」从此是两件事，一趟遍历同时给出两格（见 flagValue）。
	trayReq, rest, err := trayRequest(rest)
	if err != nil {
		common.LogOf("Server").Errorf("启动失败: %v", err)
		return 1
	}
	// --window 紧跟在同一处摘掉：两个开关共用一套开关语法（readFlag），
	// 拆到两处摘就会有人只改一处 —— 而「摘了开关却没回写 rest」是不会报错的那一种。
	windowReq, rest, err := windowRequest(rest)
	if err != nil {
		common.LogOf("Server").Errorf("启动失败: %v", err)
		return 1
	}
	// 两张脸的默认由这一处定，且只有这一处（desktopFaces）。判「写没写过」用的是
	// **摘掉之前**的那一份（readFlag 的入参），判「裸不裸」用的是**摘掉之后**的这一份：
	// 桌面开关自己不该把自己挤成「带了参数」，给错了那一半的表现是
	// 显式写了 --window=false 的人仍被开出窗口。
	facts := currentHostFacts(len(rest) == 0)
	// 冒烟模式不参与默认：它跑完就退，没有可驻留的那一段时间，套上桌面默认只会换来两句
	// 「在冒烟模式下不生效」（下面那一支），而用户一个字也没提过这两个开关。
	facts.resides = !smoke
	plan := planFaces(faceRequest{tray: trayReq, window: windowReq, facts: facts})
	trayOn, windowOn := plan.tray, plan.window.startsVisible()

	if smoke {
		if trayOn {
			// 冒烟跑完就退出，没有可驻留的图标 —— 说了不做比不说更坏。
			common.LogOf("Smoke").Info("[tray] --tray 在冒烟模式下不生效")
		}
		if windowOn {
			common.LogOf("Smoke").Info("[desktop] --window 在冒烟模式下不生效")
		}
		if err := s.RunSmoke(rest); err != nil {
			common.LogOf("Smoke").Errorf("[smoke] 失败: %v", err)
			common.FlushLog()
			return 1
		}
		common.FlushLog()
		return 0
	}
	return s.runServe(rest, plan)
}

// runServe 服务模式：启动监听后阻塞驻留，收到 SIGINT / SIGTERM 时优雅关闭。返回进程退出码。
//
// trayOn 为真时额外做一件事：在退出前收掉托盘与它的面板窗口。窗口那一张脸由 plan.window
// 给出两种取值：
//   - windowShown —— 建且露面（显式 --window，或没起托盘的裸启动）；
//   - windowNone —— 压根不建（没带壳的构建、--window=false、挂着托盘的默认、无头那几种）。
//
// 这里曾有第三种「建而不露面」，2026-10-06 随它一起删了：挂着托盘时一张都不建，界面交给系统
// 默认浏览器（形状照 wxbot）。
//
// 两种之间驻留等的是同一个东西：<-sig 全场只有那一处，两条分支接的是同一条收尾序列 ——
// 壳是一层壳，不该改变服务自身的生命周期。
func (s *serverApp) runServe(args []string, plan facePlan) int {
	config := cfg.CreateFromArgs(args) // 日志出口已由 Run 第一句打开，这里不再开第二次
	// E2E spec / 结果 / 截图落在数据根内（./.mowen/mowen-e2e/<runID>），与产出同生命周期。
	e2erun.SetDataRoot(config.RootDir())

	// bare = 「命令行上什么都没带」，也就是资源管理器双击那一种。Run 已经把 --window / --tray
	// 摘掉了，所以这里这份 args 与 desktopFaces 判「裸不裸」用的是同一份。
	// 它只喂 faceWanted 一处（见下面 wakeRunningInstance 那段判定）。
	bare := len(args) == 0
	// 两张脸从这里取，取的是 Run 里那一份**判定结果**（planFaces），不在这里再判一遍：
	// 「命令行写了什么」与「屏幕上出现什么」之间只隔这一层，多算一次就多一处会分叉的地方
	// —— #82 那条事故形状就是同一个问题被两条路径各算一遍。
	trayOn, windowOn := plan.tray, plan.window.startsVisible()
	windowBuilds := plan.window.buildsWindow()
	// wantsFace = 「这一趟是来要界面的」，判据只住在 faceWanted 里（为什么必须只有一处、以及
	// #68 改判那天它是怎么被两条下游分岔的，都写在 desktop_flags.go 那一条上）。
	// 下游现在只剩抢锁被拒时那一条：该不该去叫醒对面。曾经还有第二条（三条启动失败路径上
	// 该不该把黑窗留住给人读），它随「藏控制台」整族在 2026-10-07 退场 —— 交付的 exe 是
	// GUI 子系统，名下压根没有那张窗。
	wantsFace := faceWanted(windowOn, trayOn, bare)

	// 单实例锁：必须在 Build 之前 —— Build 的第一件事就是打开 worker.db。
	// 判据是数据根而不是端口：两个进程即便监听不同端口，写的也是同一个 71MB 的库，
	// 两边都会跑 ResumeAll 把同一批 pending 任务续跑一遍。
	instLock, err := instancelock.Acquire(filepath.Dir(config.DBPath()))
	if err != nil {
		if instancelock.IsBusy(err) {
			common.LogOf("Server").Errorf("[server] %v", err)
			// 带着 --window 来的人不该只拿到一行日志：他要的是一个界面，而那个界面
			// 已经在跑了（只是没在屏幕上）。请它自己回到前台 —— 有没有窗口、要不要改开浏览器
			// 是对面那个进程的决定，这里只发一次请求并把回话印出来（见 wake_cli.go）。
			// 要不要去叫醒对面那一个，判的就是上面那份 wantsFace：要么显式要窗口，要么裸启动
			// 被默认那张托盘接下来 —— 双击图标的人屏幕上什么都没多出来，而他要的那个东西在对面手里
			// （哪怕对面只有托盘、没有窗口：reveal 那三条判定会开浏览器）。
			// 带参数的脚本拉起不在这一列：命令行用户要看的是日志，不该被人替他往屏幕上放东西。
			if wantsFace {
				common.LogOf("Server").Info("[server] " + wakeRunningInstance(defaultWakeEnv(), busyHolder(err), busyHolderPID(err)))
			} else {
				// 不带 --window 的那一种（服务被脚本或登录项拉起）保持原样：命令行用户要看的是日志，
				// 不该被人替他往屏幕上放东西。
				common.LogOf("Server").Error("[server] 不再启动第二个实例，避免两个进程同写一个库；请直接使用上面那个地址里已经开着的那个实例")
			}
			common.FlushLog()
			return exitAlreadyRunning
		}
		return s.failStartup(err)
	}
	defer instLock.Release()

	// listenPort 是**请求**的端口（0 = 让系统分配），与 web/factory.go 里注册
	// /api/desktop/autostart 时传给 handler 的是同一个值。
	listenPort := portOf(args, config.Port())
	// 登录项要带的那份现值：Run 已经把两个开关摘出来了，这里只翻成登记项的形状（不重新解析）。
	desktopFlags := desktopFlagsOf(map[string]bool{trayFlag: trayOn, windowFlag: windowOn}, bootDefaults(currentHostFacts(false)))
	// 「开着至少一张脸」与上面那份**偏离清单**不是一回事（`--no-tray` 也在清单里，而它说的是
	// 一张都没有），所以这里从两张脸的现值单独判一次，而不是 len(desktopFlags) > 0。
	// 它是 HTTP 面 reveal 那条退路的闸门：无头服务收到一条乱发的 POST 时该回 none，一次进程都不起。
	desktopOn := trayOn || windowOn
	a, err := Build(config, config.DBPath(), listenPort, desktopOn, desktopFlags...)
	if err != nil {
		return s.failStartup(err)
	}

	// Start 是非阻塞的：端口绑定失败立即返回，成功后 BaseURL() 已可用
	if err := a.Server.Start(); err != nil {
		a.Cleanup()
		return s.failStartup(err)
	}
	// 端口从这一刻起归本进程所有，所以「把它收回来」也从这一刻起挂在每一条离开 runServe
	// 的路上 —— 下面收尾序列里那次显式 Stop 是正常退出那一条，这一句 defer 兜的是
	// 将来有人在这两者之间插一句早退（或这里出了 panic）：少一次 Stop 的表现是
	// 进程没了而端口还占着，下一次启动撞 BIND_FAILED，而那一族只能靠人去猜。
	// Stop 幂等，故末尾那次显式调用与这一条重复执行是安全的。
	defer a.Server.Stop()
	// 地址此刻才存在，故锁身份只能后补：第二次启动据此告诉用户去开哪个窗口。
	instLock.SetBaseURL(a.Server.BaseURL())
	// 重启续跑：把上次进程遗留的 pending / running 任务重新排入队列
	a.Worker.ResumeAll()

	common.LogOf("Server").Infof("[server] 数据根目录 = %s", config.RootDir())
	common.LogOf("Server").Infof("[server] 服务地址   = %s", a.Server.BaseURL())

	// 阻塞驻留，等待停止信号
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)

	// 托盘与窗口都建在监听之后：两张脸上每一行用的都是「此刻真在跑的那个地址」，
	// 而 BaseURL 在 Start 成功之前根本不存在。
	//
	// 登录项那条路由的 handler 在这里再构造一个（HTTP 面那份在 web/factory.go 里）是**刻意**的：
	// 它无状态（配置 + 端口 + 一个直连 autostart 包的视图），判据全在 autostart.Judge 那一份里，
	// 所以两处不可能给出两种说法；端口必须用与 Build 同一个 listenPort 而不是 a.Server.Port() ——
	// 随机端口模式下后者是系统临时分配的口，拿它去判「能不能登记」就把「随机端口不该登记」那道
	// 闸门绕过去了（web/factory.go 注册路由时用的也是同一个值）。
	//
	// 这一个实例同时喂两张脸（托盘菜单、窗口菜单）：同一个进程里「开机自启现在能不能改」只该有
	// 一个读数，两张脸各建一份的话，以后谁给它加了缓存就是一边新一边旧。
	var serving atomic.Bool
	serving.Store(true)
	auto := handler.NewDesktopAutostartHandler(config, listenPort, desktopFlags...)
	status := func() (bool, string) { return serving.Load(), a.Server.BaseURL() }

	var trayH *trayHandle
	if trayOn {
		trayH = startTray(defaultTrayEnv(), trayOptions{
			Config: config,
			Auto:   auto,
			Status: status,
			// Quit 走的是「给自己发一个停止信号」而不是直接 os.Exit：见 nonBlockingQuit。
			Quit: nonBlockingQuit(sig),
			// 托盘的「打开主界面」先问窗口：--window --tray 一起开时点 X 只是把窗口藏起来，
			// 而那时用户手里只剩这一行 —— 直接去叫浏览器会让藏起来的那张脸永远回不来。
			// 没有窗口时它恒假、于是这一行去起应用自己那张 app 模式窗
			// （2026-10-07 与「在浏览器中打开」分家；本机没有可记账的浏览器才退到系统默认打开方式）。
			Reveal: defaultWindowEnv().reveal,
			// 左键那一下的「看得见吗 / 收起来」。同一个 env 上取的第三个入口 ——
			// 窗口归谁管只有这一份答案，托盘不该再去别处要一次。
			OnScreen:   defaultWindowEnv().onScreen,
			HideWindow: defaultWindowEnv().hideWindow,
		})
	}

	// 驻留等的是谁，二选一：
	//   - 不建窗 → 等停止信号（无头那几种、明写了 --window=false 的那一次，以及脚本拉起
	//     的托盘态）；
	//   - 建窗（露面或隐藏） → 主线程从这一刻起归 Wails 的消息循环所有
	//     （窗口和消息泵必须在同一条线程上），信号由 forwardStopSignal 那条协程读走、
	//     翻译成「请窗口收掉自己」，窗口一返回就落到下面这条唯一的收尾序列上。
	//
	// 闸门锁的是 buildsWindow()：窗口那一族有三种取值 —— 不建、露面、隐藏 —— 后两种都要
	// 泵消息循环，只有「不建」才走纯信号驻留。
	//
	// openWindow 回真表示这一次开不出窗口（构建没带壳 / 本机没有 WebView2 Runtime / 壳半路
	// 坏了）：退回上面那条形状，服务照常驻留 —— 缺一个浏览器组件不该让后端进程退出。
	if !windowBuilds || openWindow(defaultWindowEnv(), windowOptions{
		URL: a.Server.BaseURL(),
		// 只有同时挂了托盘才关窗即隐藏：没有托盘那张脸，窗口一关用户手里就没有任何把手了。
		HideOnClose: trayOn,
		// 同一份 trayOn 也作为**事实**递给窗口那一族：开不出窗口时要不要交给默认浏览器，
		// 问的就是「屏幕上还有没有托盘那个把手」。
		HasTray: trayOn,
		// 托盘态下那张窗默认藏起来：双击图标启动时屏幕上不出现窗口，等用户点托盘再带回来。
		StartHidden: plan.window == windowHidden,
		// 窗口形状的账本跟着数据根走：换 rootDir 就是换一份手感，删掉数据根就该忘掉。
		RootDir: config.RootDir(),
		Auto:    auto,
		Status:  status,
	}, sig) {
		<-sig
		common.LogOf("Server").Info("[server] 收到停止信号，正在关闭...")
	}
	// 顺序：先把菜单上的地址判成「未就绪」，再收托盘和面板窗口，最后才停服务。
	// 反过来会留下一枚还点得动的图标，指向一个已经没人听的端口。
	serving.Store(false)
	trayH.Shutdown(trayShutdownWait)

	a.Server.Stop() // onStop 钩子内会关闭 WorkerHandler 任务线程池
	a.Cleanup()
	common.LogOf("Server").Info("[server] 已停止")
	common.CloseLog() // 释放 <rootDir>/log/server.log 文件句柄并 flush 缓冲
	return 0
}

// failStartup 是三条启动失败路径共用的收尾：把原因说清、交出退出码 1。
//
// 收成一句而不是在三处各写两行的理由：三条各写一遍的话，以后加第四条「启动失败」的人会只抄
// 打日志那一句，而漏掉的那半在真机上表现成「双击没反应，再双击还是没反应」。
//
// 这一句曾经还管「把双击出来的那张黑窗留住、等一次回车再关」：交付的 exe 现在是 GUI 子系统
// （两份构建都带 -ldflags "-H=windowsgui"），名下压根不会有控制台，那一整套连同
// tray.HideConsole / tray.ConsoleIsOwn 一起在 2026-10-07 退场。失败原因现在只有一个去处
// （<rootDir>/log/server.log），而把它带出进程的是 cmd/server/main.go 里那一句 FlushLog ——
// 这里不重复冲一次。
func (s *serverApp) failStartup(err error) int {
	common.LogOf("Server").Errorf("启动失败: %v", err)
	return 1
}

// RunSmoke 冒烟模式：临时库 + 随机端口，验证核心 HTTP 接口后退出。
//
// 本方法只负责「装配 + 起停生命周期」，具体探针列表与 HTTP 调用委托给 internal/smoke 包，
// 使组合根保持薄、自测细节不污染 app。对应 Java WebFactory.main 的临时库自检。
func (s *serverApp) RunSmoke(args []string) error {
	config := cfg.CreateFromArgs(args)
	tmp, err := os.MkdirTemp("", "mowen-web-smoke")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	// 冒烟跑完就退，一张桌面脸都不开（Run 里那句「--tray/--window 在冒烟模式下不生效」说的
	// 就是这件事），所以这里显式写 false —— 它不是占位，是这一条路自己的答案。
	a, err := Build(config, filepath.Join(tmp, "worker.db"), 0, false)
	if err != nil {
		return err
	}
	if err := a.Server.Start(); err != nil {
		a.Cleanup()
		return fmt.Errorf("服务启动失败: %w", err)
	}
	if err := smoke.Run(a.Server.BaseURL()); err != nil {
		a.Server.Stop()
		a.Cleanup()
		return err
	}
	a.Server.Stop()
	a.Cleanup()
	common.LogOf("Smoke").Info("[smoke] OK")
	return nil
}

// portOf 解析 --port=<n> / --port <n>，缺省回落到配置端口。
func portOf(args []string, fallback int) int {
	for i, a := range args {
		var raw string
		if strings.HasPrefix(a, "--port=") {
			raw = strings.TrimPrefix(a, "--port=")
		} else if a == "--port" && i+1 < len(args) {
			raw = args[i+1]
		} else {
			continue
		}
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n >= 0 && n <= 65535 {
			return n
		}
	}
	return fallback
}
