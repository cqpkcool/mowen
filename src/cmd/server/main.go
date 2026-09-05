// Command server 是 mowen-go 的 Web 服务入口，对应 Java com.mowen.chatroom.web.WebFactory#main。
//
// 本文件是整个进程唯一的「模块装配点」：把 config / dao / memory / tool / mcp / skill /
// debug / agent 八个模块装配好，再交给 internal/web 的 Create 装配 HTTP 路由。
// 路由与 Handler 的注册顺序锁在 internal/web/factory.go，此处不重复。
//
// 默认以 serve 模式启动：用配置里的 host/port 监听并驻留。
// 传入 --smoke 时进入冒烟模式：临时库 + 随机端口启动，跑一遍核心 HTTP 接口验证后退出，
// 不依赖真实 AI 模型，仅验证 HTTP 层功能（与 Java WebFactory.main 语义一致）。
//
// 支持的命令行参数：--rootDir=<dir>（数据根目录）、--port=<n>（覆盖配置端口）、
// --debugLog、--logSampling、--smoke。
package main

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mowen/mowen-go/src/internal/agent"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/chat"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao"
	"github.com/mowen/mowen-go/src/internal/bg"
	"github.com/mowen/mowen-go/src/internal/debug"
	"github.com/mowen/mowen-go/src/internal/mcp"
	// mcp/impl 在 init 中把具体实现注册进 mcp 工厂；不引入则 mcp.Create 降级为空注册表。
	_ "github.com/mowen/mowen-go/src/internal/mcp/impl"
	mem "github.com/mowen/mowen-go/src/internal/memory"
	"github.com/mowen/mowen-go/src/internal/skill"
	"github.com/mowen/mowen-go/src/internal/tool"
	revdao "github.com/mowen/mowen-go/src/internal/reviewer/dao"
	revimpl "github.com/mowen/mowen-go/src/internal/reviewer/impl"
	reflectdao "github.com/mowen/mowen-go/src/internal/reflect/dao"
	reflectsvc "github.com/mowen/mowen-go/src/internal/reflect/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
	"github.com/mowen/mowen-go/src/internal/web"
	"github.com/mowen/mowen-go/src/internal/web/handler"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// assembled 装配产物：server + WorkerHandler（续跑入口）+ 关闭钩子。
//
// cleanup 只负责关闭 web 层之外的模块（扩展注册表与数据库）；
// WorkerHandler 的任务线程池由 WebServer.Stop 的 onStop 钩子关闭（见 web.Create）。
type assembled struct {
	server  services.WebServer
	worker  *handler.WorkerHandler
	cleanup func()
}

// build 装配全部模块并构造 WebServer（未启动）。
//
// dbPath 为空时调用方负责提供临时库；port 取 0 表示由系统分配随机端口。
func build(config cfg.ConfigService, dbPath string, port int) (*assembled, error) {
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

	// 反思模块独立数据层（深抽：src/internal/reflect，独立包 + 独立表，挂在员工下 X-5）。
	// 编排引擎复用 worker 的 agent loop（X-1），不另起执行体；全部 DAO 与既有模块共享同一 *sql.DB。
	rfGraphDao, rfNodeDao, rfEdgeDao, rfRunDao, rfNodeRunDao, rfReflectionDao := reflectdao.NewSqliteReflectDaos(factory.DB())
	rfEngine := reflectsvc.NewEngine(reflectsvc.Deps{
		Agent:       ag,
		Memory:      memory,
		Sessions:    factory.Sessions,
		Workers:     factory.Workers,
		Config:      config,
		Graphs:      rfGraphDao,
		Nodes:       rfNodeDao,
		Edges:       rfEdgeDao,
		Runs:        rfRunDao,
		NodeRuns:    rfNodeRunDao,
		Reflections: rfReflectionDao,
	}, reflectsvc.DefaultParams())

	// worker agent loop 画布独立数据层（深抽：src/internal/loop，独立包 + 独立表，1:1 挂在 worker 下）。
	// 编排引擎复用 worker 的 agent loop（同反思引擎 X-1），按画布节点/连线驱动单轮内部流程，可成环。
	loopAgentLoopDao, loopNodeDao, loopEdgeDao, loopRunDao, loopNodeRunDao := loopdao.NewSqliteLoopDaos(factory.DB())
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
	}, loopsvc.DefaultParams())

	// 3) 扩展：mcp / skill / debug（无配置时各自降级为空注册表，不阻断启动）
	mcpReg := mcp.Start(config)
	skills := skill.Start(config)
	// MCP / 技能桥接出来的工具整体替换进全局注册表的对应分组
	tools.ReplaceGroup("mcp", mcpReg.AllTools())
	tools.ReplaceGroup("skill", skills.AllTools())
	dbg := debug.Start(config, tools, factory.Workers, factory.Sessions, factory.Conversations, mcpReg, skills)

	// 3.5) 评审调度服务（深抽：src/internal/reviewer，独立包 + 独立表）。
	// 总线 bus 与 HTTP 层共用同一实例：评审生命周期事件（review_start / review_done / review_error）
	// 经它下发，SSE 消费端（/chat/stream）即能实时收到；评审过程本身不再下发给前端。
	bus := &chat.SessionOutputBus{}
	// 事件总线：评审员/跑次/任务/后台任务等数据变更事件统一发布到此处，
	// 由 StatusStreamHandler 订阅后经 SSE 实时推给浏览器，替代前端定时轮询。
	events := common.NewWebEventBus()
	// 后台任务存储为进程级单例：注入同一事件总线，使任务创建/完成/kill 也能经 SSE 即时推送。
	bg.SetEventBus(events)
	reviewerFactory := revimpl.NewDefaultReviewerFactory(config, tools, factory.Conversations, bg.Instance())
	// 注入 factory.Tasks 用于解析「评审内容 = 整条任务链」（需求第八节：root_task_id + 各环来源与角色名）。
	reviewerRunSvc := revimpl.NewDefaultReviewerRunService(revDao, revRunDao, revMsgDao, revDecDao, reviewerFactory, factory.Workers, factory.Tasks, factory.ModelConfigs, bus, config)

	// 4) HTTP 路由装配（唯一入口：internal/web.Create）
	server, workerHandler := web.Create(web.Deps{
		Config:        config,
		Bus:           bus, // 与 ReviewerRunService 共用同一 *chat.SessionOutputBus（评审生命周期事件直播）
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
		Artifacts:     factory.Artifacts,
		// 评审员独立存储 DAO 与调度服务（委员会面板 + worker 完成钩子串行评审）。
		Reviewers:         revDao,
		ReviewerRuns:      revRunDao,
		ReviewerMessages:  revMsgDao,
		ReviewerDecisions: revDecDao,
		ReviewerRunService: reviewerRunSvc,
		// 反思模块（员工维度，图挂员工下 X-5）：独立数据层 + 复用 worker loop 的编排引擎。
		ReflectGraphs:      rfGraphDao,
		ReflectNodes:       rfNodeDao,
		ReflectEdges:       rfEdgeDao,
		ReflectRuns:        rfRunDao,
		ReflectNodeRuns:    rfNodeRunDao,
		ReflectReflections: rfReflectionDao,
		ReflectEngine:      rfEngine,
		// worker agent loop 画布（worker 自身的一对一属性，复用 worker 的 agent loop 驱动）。
		LoopAgentLoops: loopAgentLoopDao,
		LoopNodes:      loopNodeDao,
		LoopEdges:      loopEdgeDao,
		LoopRuns:       loopRunDao,
		LoopNodeRuns:   loopNodeRunDao,
		LoopEngine:     loopEngine,
		Ext:            web.OfExtensions(tools, mcpReg, skills, dbg),
		Port:              port,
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
	return &assembled{server: server, worker: workerHandler, cleanup: cleanup}, nil
}

func main() {
	args := os.Args[1:]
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
		if err := runSmoke(rest); err != nil {
			fmt.Fprintln(os.Stderr, "[smoke] 失败:", err)
			os.Exit(1)
		}
		return
	}
	runServe(rest)
}

// runServe 默认服务模式：启动监听后阻塞驻留，收到 SIGINT / SIGTERM 时优雅关闭。
func runServe(args []string) {
	config := cfg.CreateFromArgs(args)
	a, err := build(config, config.DBPath(), portOf(args, config.Port()))
	if err != nil {
		fmt.Fprintln(os.Stderr, "启动失败:", err)
		os.Exit(1)
	}

	// Start 是非阻塞的：端口绑定失败立即返回，成功后 BaseURL() 已可用
	if err := a.server.Start(); err != nil {
		a.cleanup()
		fmt.Fprintln(os.Stderr, "启动失败:", err)
		os.Exit(1)
	}
	// 重启续跑：把上次进程遗留的 pending / running 任务重新排入队列
	a.worker.ResumeAll()

	fmt.Println("[server] 数据根目录 =", config.RootDir())
	fmt.Println("[server] 服务地址   =", a.server.BaseURL())

	// 阻塞驻留，等待停止信号
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	<-sig
	fmt.Println("[server] 收到停止信号，正在关闭...")

	a.server.Stop() // onStop 钩子内会关闭 WorkerHandler 任务线程池
	a.cleanup()
	fmt.Println("[server] 已停止")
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

// runSmoke 冒烟模式：临时库 + 随机端口，验证核心 HTTP 接口后退出。
// 对应 Java WebFactory.main：不触碰正式数据，随机端口避免冲突。
func runSmoke(args []string) error {
	config := cfg.CreateFromArgs(args)
	tmp, err := os.MkdirTemp("", "mowen-web-smoke")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	a, err := build(config, filepath.Join(tmp, "worker.db"), 0)
	if err != nil {
		return err
	}
	if err := a.server.Start(); err != nil {
		a.cleanup()
		return fmt.Errorf("服务启动失败: %w", err)
	}
	base := a.server.BaseURL()
	fmt.Println("[smoke] 服务地址 =", base)

	client := &http.Client{Timeout: 20 * time.Second}
	checks := []struct {
		method, path, payload string
	}{
		{"GET", "/", ""},
		{"GET", "/api/health", ""},
		{"GET", "/api/ai/config", ""},
		{"GET", "/api/ai/config/providers", ""},
		{"POST", "/api/ai/workers", fmt.Sprintf(`{"name":"web冒烟-%d","system_prompt":"你好"}`, time.Now().UnixMilli())},
		{"GET", "/api/ai/workers", ""},
		{"GET", "/api/ai/workers/xxx", ""},
		{"GET", "/api/ai/role-presets", ""},
		{"GET", "/api/tools", ""},
		{"GET", "/api/mcp/servers", ""},
		{"GET", "/api/mcp/tools", ""},
		{"GET", "/api/skills", ""},
		{"GET", "/api/skills/dirs", ""},
		{"POST", "/api/skills/reload", "{}"},
		{"GET", "/api/debug/probes", ""},
		{"GET", "/api/debug/server", ""},
		{"GET", "/api/debug/nope", ""},
		{"GET", "/api/fs/workspace", ""},
	}
	for _, ck := range checks {
		code, body := httpCall(client, ck.method, base+ck.path, ck.payload)
		fmt.Printf("[smoke] %-4s %-26s -> %d %s\n", ck.method, ck.path, code, clip(body))
	}

	a.server.Stop()
	a.cleanup()
	fmt.Println("[smoke] OK")
	return nil
}

// httpCall 发一次 HTTP 请求，返回状态码与响应体。
func httpCall(client *http.Client, method, url, payload string) (int, string) {
	var body io.Reader
	if payload != "" {
		body = strings.NewReader(payload)
	}
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		return 0, err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return 0, err.Error()
	}
	defer resp.Body.Close()
	buf, rerr := io.ReadAll(resp.Body)
	if rerr != nil {
		return resp.StatusCode, rerr.Error()
	}
	return resp.StatusCode, string(buf)
}

// clip 截断过长字符串用于日志（对应 Java WebFactory.clip）。
func clip(s string) string {
	r := []rune(strings.ReplaceAll(s, "\n", " "))
	if len(r) <= 160 {
		return string(r)
	}
	return string(r[:160]) + "…"
}
