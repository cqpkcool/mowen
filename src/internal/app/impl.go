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
	"github.com/mowen/mowen-go/src/internal/desktop"
	"github.com/mowen/mowen-go/src/internal/instancelock"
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
// 末尾那个可变的 `desktopFlags` 是「本进程正以哪几张脸在跑」（`--tray` / `--window`），
// 只被登录项那一族消费 —— 它在下面流进 web.Deps（HTTP 面那条路由登记的正是这个进程），
// 而 runServe 里托盘与窗口用的那份是同一批现值再建的一个实例。
// 走可变参数而不是第四个固定形参：冒烟那条路压根没有桌面脸，硬要它写一个 `nil` 上去，
// 后来人读到会以为「冒烟也在挂桌面开关」，而那正是这条参数要防止的那类误解。
func Build(config cfg.ConfigService, dbPath string, port int, desktopFlags ...string) (*Assembly, error) {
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

	// 3) 扩展：mcp / skill / debug（无配置时各自降级为空注册表，不阻断启动）
	mcpReg := mcp.Start(config)
	skills := skill.Start(config)
	// MCP / 技能桥接出来的工具整体替换进全局注册表的对应分组
	tools.ReplaceGroup("mcp", mcpReg.AllTools())
	tools.ReplaceGroup("skill", skills.AllTools())
	dbg := debug.Start(config, tools, factory.Workers, factory.Sessions, mcpReg, skills)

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
	})

	// 取消登记处共享（P1-3 修 R-5）：WorkerHandler 自带 cancels，评审 loop 须查询同一实例才能感知
	// 用户在 web 端点的「停止」。workerHandler 在 web.Create 内创建，故在此（构造之后）注入。
	reviewerRunSvc.SetCancels(workerHandler.Cancels())
	// 评审调度是否异步剥离 drain（P1-4，★架构级，默认关）：true 时评审链交给独立评审池、drain 立即释放 worker 调度槽。
	// 需跑通全部现有 e2e 后再默认打开（config review.async）。
	workerHandler.SetReviewAsync(config.ReviewAsync())

	cleanup := func() {
		dbg.Stop()
		mcpReg.Stop()
		skills.Stop()
		_ = factory.Close()
	}
	return &Assembly{Server: server, Worker: workerHandler, Cleanup: cleanup}, nil
}

// Run 解析参数并分派到对应模式，返回进程退出码。
func (s *serverApp) Run(args []string) int {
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
	trayOn, rest, err := trayRequest(rest)
	if err != nil {
		common.LogOf("Server").Errorf("启动失败: %v", err)
		return 1
	}
	// --window 紧跟在同一处摘掉：两个开关共用一套开关语法（boolFlagRequest），
	// 拆到两处摘就会有人只改一处 —— 而「摘了开关却没回写 rest」是不会报错的那一种。
	windowOn, rest, err := windowRequest(rest)
	if err != nil {
		common.LogOf("Server").Errorf("启动失败: %v", err)
		return 1
	}
	// 命令行上没写 --window 的那一次，默认由两份宿主事实定（带壳构建 + 裸启动）。
	// 判「写没写过」要拿**摘掉之前**的那一份 args（rest 里已经没有它了），判「裸不裸」要拿
	// **摘掉之后**的那一份（桌面开关自己不该把自己挤成「带了参数」）。这两份不能给同一个变量，
	// 给错了那一半的表现是：显式写了 --window=false 的人仍被开出窗口。
	// 冒烟模式不参与：它跑完就退，没有窗口可等（下面那一支会明说这件事）。
	if !smoke {
		windowOn = resolveWindowFlag(boolFlagNamed(args, windowFlag), windowOn,
			launchFacts{shellBuilt: desktop.ShellBuilt(), bare: len(rest) == 0})
	}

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
	return s.runServe(rest, trayOn, windowOn)
}

// runServe 服务模式：启动监听后阻塞驻留，收到 SIGINT / SIGTERM 时优雅关闭。返回进程退出码。
//
// trayOn 为真时额外做两件事：把控制台窗口在**图标挂上之后**藏起来，以及在退出前收掉
// 托盘与它的面板窗口。windowOn 为真时再叠一件：把同一个服务地址开进一个原生窗口。
// 除此之外与不带这两个开关的服务模式一字不差 —— 壳是一层壳，不该改变服务自身的生命周期，
// 所以两段驻留（等信号 / 等窗口）之后接的是同一条收尾序列。
func (s *serverApp) runServe(args []string, trayOn, windowOn bool) int {
	config := cfg.CreateFromArgs(args)
	common.SetLogDir(config.RootDir()) // 运行日志镜像到 <rootDir>/log/server.log（与 stdout 并存）
	// E2E spec / 结果 / 截图落在数据根内（./.mowen/mowen-e2e/<runID>），与产出同生命周期。
	e2erun.SetDataRoot(config.RootDir())

	// bare = 「命令行上什么都没带」，也就是资源管理器双击那一种。Run 已经把 --window / --tray
	// 摘掉了，所以这里这份 args 与 resolveWindowFlag 判「裸不裸」用的是同一份。
	// 它只服务于启动失败那一条路径：能被留下来的那行字，只有双击的人才需要。
	bare := len(args) == 0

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
			if windowOn {
				common.LogOf("Server").Info("[server] " + wakeRunningInstance(defaultWakeEnv(), busyHolder(err)))
			} else {
				// 不带 --window 的那一种（服务被脚本或登录项拉起）保持原样：命令行用户要看的是日志，
				// 不该被人替他往屏幕上放东西。
				common.LogOf("Server").Error("[server] 不再启动第二个实例，避免两个进程同写一个库；请直接使用上面那个地址里已经开着的窗口")
			}
			common.FlushLog()
			return exitAlreadyRunning
		}
		return s.failStartup(err, windowOn, bare)
	}
	defer instLock.Release()

	// listenPort 是**请求**的端口（0 = 让系统分配），与 web/factory.go 里注册
	// /api/desktop/autostart 时传给 handler 的是同一个值。
	listenPort := portOf(args, config.Port())
	// 登录项要带的那份现值：Run 已经把两个开关摘出来了，这里只翻成登记项的形状（不重新解析）。
	desktopFlags := desktopFlagsOf(map[string]bool{trayFlag: trayOn, windowFlag: windowOn})
	a, err := Build(config, config.DBPath(), listenPort, desktopFlags...)
	if err != nil {
		return s.failStartup(err, windowOn, bare)
	}

	// Start 是非阻塞的：端口绑定失败立即返回，成功后 BaseURL() 已可用
	if err := a.Server.Start(); err != nil {
		a.Cleanup()
		return s.failStartup(err, windowOn, bare)
	}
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
			// 没有窗口（没带 --window、或没带壳的构建）时它恒假，行为与加这一行之前一字不差。
			Reveal: defaultWindowEnv().reveal,
		})
	}

	// 驻留等的是谁，二选一：
	//   - 没有窗口可等 → 等停止信号（不带 --window 的常态）；
	//   - 带 --window 且窗口真的开出来 → 主线程从这一刻起归 Wails 的消息循环所有
	//     （窗口和消息泵必须在同一条线程上），信号由 forwardStopSignal 那条协程读走、
	//     翻译成「请窗口收掉自己」，窗口一返回就落到下面这条唯一的收尾序列上。
	//
	// openWindow 回真表示这一次开不出窗口（构建没带壳 / 本机没有 WebView2 Runtime / 壳半路
	// 坏了）：退回上面那条形状，服务照常驻留 —— 缺一个浏览器组件不该让后端进程退出。
	if !windowOn || openWindow(defaultWindowEnv(), windowOptions{
		URL: a.Server.BaseURL(),
		// 只有同时挂了托盘才关窗即隐藏：没有托盘那张脸，窗口一关用户手里就没有任何把手了。
		HideOnClose: trayOn,
		// 同一份 trayOn 也作为**事实**递给窗口那一族：开不出窗口时要不要交给默认浏览器，
		// 问的就是「屏幕上还有没有托盘那个把手」。
		HasTray: trayOn,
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

	a, err := Build(config, filepath.Join(tmp, "worker.db"), 0)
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
