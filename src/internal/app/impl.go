package app

import (
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/mowen/mowen-go/src/internal/agent"
	"github.com/mowen/mowen-go/src/internal/bg"
	"github.com/mowen/mowen-go/src/internal/chat"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/dao"
	"github.com/mowen/mowen-go/src/internal/debug"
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
func Build(config cfg.ConfigService, dbPath string, port int) (*Assembly, error) {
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
	smoke := false
	rest := make([]string, 0, len(args))
	for _, a := range args {
		if a == "--smoke" {
			smoke = true
			continue
		}
		rest = append(rest, a)
	}

	if smoke {
		if err := s.RunSmoke(rest); err != nil {
			common.LogOf("Smoke").Errorf("[smoke] 失败: %v", err)
			common.FlushLog()
			return 1
		}
		common.FlushLog()
		return 0
	}
	return s.RunServe(rest)
}

// RunServe 默认服务模式：启动监听后阻塞驻留，收到 SIGINT / SIGTERM 时优雅关闭。返回进程退出码。
func (s *serverApp) RunServe(args []string) int {
	config := cfg.CreateFromArgs(args)
	common.SetLogDir(config.RootDir()) // 运行日志镜像到 <rootDir>/log/server.log（与 stdout 并存）
	// E2E spec / 结果 / 截图落在数据根内（./.mowen/mowen-e2e/<runID>），与产出同生命周期。
	e2erun.SetDataRoot(config.RootDir())
	a, err := Build(config, config.DBPath(), portOf(args, config.Port()))
	if err != nil {
		common.LogOf("Server").Errorf("启动失败: %v", err)
		return 1
	}

	// Start 是非阻塞的：端口绑定失败立即返回，成功后 BaseURL() 已可用
	if err := a.Server.Start(); err != nil {
		a.Cleanup()
		common.LogOf("Server").Errorf("启动失败: %v", err)
		return 1
	}
	// 重启续跑：把上次进程遗留的 pending / running 任务重新排入队列
	a.Worker.ResumeAll()

	common.LogOf("Server").Infof("[server] 数据根目录 = %s", config.RootDir())
	common.LogOf("Server").Infof("[server] 服务地址   = %s", a.Server.BaseURL())

	// 阻塞驻留，等待停止信号
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	common.LogOf("Server").Info("[server] 收到停止信号，正在关闭...")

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
