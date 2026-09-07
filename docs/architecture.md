# mowen-go 架构文档

> 单一事实来源（Single Source of Truth）。本文描述当前代码结构的权威视图；任何与代码不符之处，以代码为准，并同步更新本文。
> 配套需求文档：`docs/requirements.md`、`docs/reflect-requirements.md`；近期优化记录：`docs/code-review-optimization.md`、`docs/code-review-deadlock-efficiency-style.md`。

---

## 1. 模块地图

| 包（相对 `src/internal/`） | 职责 | 关键产物 |
| --- | --- | --- |
| `cmd/server` | 进程入口，极简启动 | `main.go` 仅 9 行 |
| `app` | 组合根（Composition Root）：装配全部模块 | `ServerApp` 接口 / `serverApp` 实现 / `Build` / `NewServerApp` |
| `web` | HTTP 装配层 + **集中路由表** | `factory.Create` / `routes.go:RouteTable` |
| `web/handler` | 各业务 handler（13 个） | `WorkerHandler` + 子 handler + 11 个独立 handler |
| `web/services` | 自定义极简路由 / 上下文 / SSE | `Router` / `Ctx` / `Sse` |
| `web/impl` | `http.Server` 封装（onStop 钩子） | `WebServer` |
| `common` | 日志 / 业务异常 / ID / 路径助手 | `Log`（异步）/ `WebEventBus` / `BizError` |
| `chat` | 对话编排 + 输出总线 + 取消注册 | `ChatSessionManager` / `SessionOutputBus` / `CancelRegistry` |
| `agent` | Agent 执行（内置 loop） | `Agent` |
| `dao` | 持久化（SQLite 单连接） | `Factory` + 各 DAO |
| `memory` | 记忆层 / 上下文裁剪 | `MemoryStore` |
| `tool` / `mcp` / `skill` / `debug` | 工具注册表与扩展 | 全局 `ToolRegistry` |
| `loop` | worker 一对一 agent loop 画布引擎 | `Engine` + DAO |
| `reviewer` / `review` | 评审委员会（深抽独立包） | `ReviewerDao` / `ReviewService` |
| `bg` | 后台任务存储 | `BackgroundStore` |
| `smoke` | 进程自测（薄委托 `app.Build`） | `Run` / `HTTPCall` / `Clip` |

---

## 2. 进程启动链路

```
os.Args → app.NewServerApp().Run(args)
                │
                ▼
        app.Build(config, dbPath, port)   ← 组合根：依赖图集中于此
                │  装配 dao / memory / agent / tool / mcp / skill / debug /
                │       loop / reviewer / web 全部模块
                ▼
        web.Create(deps)  →  router + 全部 handler 注册 + 静态兜底
                │
                ▼
        WebServer.Start()  +  WorkerHandler.ResumeAll()（重启续跑）
```

- `main.go` 只做一件事：构造 `ServerApp` 并 `Run`。不直接持有任何装配细节。
- `app.Build` 是**唯一装配点**：所有依赖的创建与连线都在这里可见、可读、可审。

---

## 3. 组合根 `app.Build` —— 为何保持单文件

`app.Build` 是组合根，价值在于**依赖图集中可读**：一眼能看清"谁创建、谁注入、谁消费"。
据此**刻意不拆分成多文件**——拆分会把依赖连线分散到多个文件，反而丧失全局可读性，也违背组合根的设计初衷。

`app` 包遵循"`接口 + 实现类 + 工厂类 + 独立包`"：

| 文件 | 内容 |
| --- | --- |
| `interface.go` | `ServerApp` 接口（`Run(args []string) int`） |
| `impl.go` | `serverApp` 实现；`Build` 导出装配；`Assembly{Server, Worker, Cleanup}` |
| `factory.go` | `NewServerApp() ServerApp`（工厂） |

`Build` 导出供冒烟测试等复用同一套装配逻辑（见 `cmd/server/background_tasks_smoke_test.go` 经 `app.Build` + `smoke.HTTPCall` 驱动）。

---

## 4. HTTP 路由层与集中路由表

### 4.1 问题

路由原本分散在 **13 个 handler** 的 `Register(r)` / 子 handler 的 `register(r)` 中，且多用 `for _, p := range PREFIXES` 这类写法，静态扫描易漏前缀。本项目前端是 go:embed 进二进制的单文件 SPA，**前端调了而后端没注册的接口不会在编译期/启动期报错，只会在点击时静默 404**（历史案例：`/api/ai/workers/:workerId/reviewers/:rid/toggle` 曾长期未注册）。

### 4.2 方案：声明式集中路由表

新增 `web/routes.go`，定义单一事实来源：

```go
type RouteDef struct {
    Method  string // GET / POST / PUT / DELETE
    Pattern string // 路径模式，:name 为路径参数
    Group   string // 所属模块，用于归类与交叉审计
}

var RouteTable = []RouteDef{ /* 全部约 120 条路由 */ }
```

- **注册动作仍留在各 handler**（保持既有测试兼容、避免一次性大改 13 个 handler 的回归风险）。
- `RouteTable` 是**审计用声明清单**：人读一目了然，程序可比对。
- `web/route_table_test.go` 的 `TestRouteTableSync` 用与生产等价的 nil 装配构建真实路由表，断言与 `RouteTable` **完全一致**——任何漂移（代码加路由没同步表 / 表里多写不存在的路由）立即让测试失败，杜绝"表里一套、代码一套"。

> 设计取舍说明：也可把 `router.Get/Post` 调用也集中进 `routes.go`（即让表同时驱动注册）。当前选择"表只声明、注册仍在 handler"，是低风险与"单一可审事实来源"之间的平衡；一致性测试保证二者永不漂移，声明表即事实来源。后续若要把注册也收口，只需把 `RouteTable` 改为携带 `services.Route` 闭包并循环注册即可，handler 方法保持不动。

### 4.3 路由分组（当前 120 条）

| Group | 前缀 | 路由数 | 说明 |
| --- | --- | --- | --- |
| worker | `/api/ai/workers` | 39 | CRUD + 对话 + 任务 + 会话 + 文件 + 后台任务 + 状态流 + 查询 |
| agentloop | `/api/ai/workers/:workerId/agentloop` | 21 | worker 一对一 agent loop 画布（singular） |
| review | `/api/ai/workers/:workerId/...` | 15 | 无工作室化后的评审委员会 |
| config | `/api/ai/config/...` | 11 | AI 配置（provider / 模型 / 探测） |
| basic_info | `/api/ai/config` | 3 | 系统基础信息 |
| fs | `/api/fs/...` | 3 | 文件系统浏览 |
| misc | `/api/ai/test-request`、`/api/ai/uploads`、`/uploads/:file` | 3 | 调试代理 + 上传 |
| role_preset | `/api/ai/role-presets` | 6 | 角色预设 |
| mcp | `/api/mcp/...` | 6 | 扩展（条件注册） |
| skill | `/api/skills/...` | 6 | 扩展（条件注册） |
| debug | `/api/debug/...` | 5 | 扩展（条件注册） |
| system | `/api/health`、`/api/tools` | 2 | 健康检查 + 全局工具清单（factory 内联） |

### 4.4 前后端路由交叉审计工作流

1. `go test ./internal/web/ -run TestRouteTableSync` —— 保证声明表与代码一致（CI 门禁）。
2. `DUMP_ROUTES=1 go test ./internal/web/ -run TestDumpRoutes` —— 导出运行期真实路由表到 `build_tmp/routes_dump.json`。
3. `node build_tmp/audit_routes.js` —— 前端 `app.js` 调用 ↔ 路由表。
4. `node build_tmp/audit_e2e_routes.js` —— `e2e/*.js` 调用 ↔ 路由表。

> 注意：路由 dump 仅在 `DUMP_ROUTES=1` 时写文件（避免常规测试产生副作用）。`build_tmp/` 被 gitignore，按需 `mkdir -p build_tmp` 后再跑。

---

## 5. 异步日志（common.Log）

`common.Log` 统一格式、**异步**输出到 stdout / stderr，并可镜像到 `<rootDir>/log/server.log`。

- **并发模型**：所有日志先格式化后投递到带缓冲 channel（`logBufSize=4096`），由独立 writer 协程（`logWriter`）落终端/文件，调用方永不因 I/O 阻塞；channel 满时退化为同步直写（避免丢弃与无界增长）。
- **文件镜像**：`SetLogDir(rootDir)` 开启，默认 `<rootDir>/log/server.log`（`rootDir` 缺省即 `.\.mowen\`）。任何写入失败静默回退到仅 stdout/stderr，绝不阻断主链路。
- **健壮性（已修）**：writer 协程进程生命周期内**常驻**；`FlushLog` 仅请求"排空"而不退出，`CloseLog` 才发停止信号并等 `logExited` 后关文件；`logClosed` 原子标记使 writer 退出后 `emit` 改为同步直写兜底，**消除 FlushLog 之后日志被静默丢失**的缺陷。
- e2e 硬指标依赖 stdout 文本做断言（如不得出现 `"FOREIGN KEY constraint failed"` / `"对话失败"`），因此 stdout 输出始终保留、格式稳定。
- `common.DebugLog` 负责调试级 JSONL 落盘（`debug/<sessionId>.log`），与 `Log` 职责分离。

> 死代码清理：已删除无引用的 `common.Log.Out()`（原仅供 main / 冒烟脚本直接打印非日志文本）。

---

## 6. 并发与死锁审计结论

核心并发组件已审计，**无死锁风险**，关键不变量：

| 组件 | 并发模型 / 不变量 |
| --- | --- |
| `common.WebEventBus` | `RWMutex` + **drop-on-full**（发布非阻塞，订阅者慢不阻塞发布者） |
| `chat.SessionOutputBus` | **per-session 锁**，广播前先释放锁，避免向自身回环持锁 |
| `bg.in_memory_background_store` | 锁序 `s.mu → e.mu`，reaper 有界，无无限等待 |
| `chat.CancelRegistry` | 取消信号经有界通道，注册/取消无互为等待 |
| `web/impl/server.go` | `onStop` 钩子串行关闭 WorkerHandler 线程池，无竞态 |
| `dao`（SQLite 单连接） | 严禁在 `rows.Next` 内再发起查询（嵌套查询会死锁）；任务链三铁律：只增不覆写 / 四坐标 / 带角色名 |

SSE 帧写受 `sync.Mutex` 保护（`Sse.mu`），写失败仅置 `broken` 标记不抛异常，保证对话主循环跑完并落库。

---

## 7. 近期结构性改造清单

| 改造 | 落点 | 说明 |
| --- | --- | --- |
| 入口极简 | `cmd/server/main.go` | 9 行，委托 `app.ServerApp` |
| 组合根 | `internal/app` | 接口 + 实现 + 工厂 + 独立包；`Build` 单文件不拆 |
| 抽 smoke 包 | `internal/smoke` | 进程自测薄委托 `app.Build`，避免循环引用 |
| 集中路由表 | `web/routes.go` + `route_table_test.go` | 声明式 120 条路由 + 漂移校验 |
| 异步日志 | `common/log.go` | 常驻 writer + FlushLog 不丢日志 + 文件镜像 |
| n8n 深色风格 | `web/static/style.go`? → `style.css` | worker 弹窗作用域变量覆盖 n8n 令牌 |
| 表单无障碍 | `web/static/index.html` | 10 处 `<label>` 关联输入框 |
| 日志类统一 | 全仓 `fmt.Print` → `common.Log` | 诊断输出走日志类 |

---

## 8. 本次改动记录

- 新增 `src/internal/web/routes.go`：`RouteDef` + `RouteTable`（120 条，按 Group 归类）。
- 新增 `src/internal/web/route_table_test.go`：`TestRouteTableSync` 一致性校验（声明表 ↔ 真实路由）。
- 更新 `src/internal/web/route_dump_test.go`：dump 纳入 agent loop 与 test-request 路由，与声明表对齐（现 120 条）。
- 删除 `src/internal/common/log.go`：`common.Log.Out()`（无引用死代码）。
- `app.Build` 保持单文件（与既有结论一致，不拆分）。
- 本文件 `docs/architecture.md`：架构单一参考文档。

## 9. Agent Loop 终止语义与工具护栏

- **循环退出条件**（`Engine.runGraph`）：`end`（正常完成）/ `abort(用户取消)` / `limit`（调用次数或时长超限）/ `nodeCap`（画布成环未收敛）/ `nodeError`（节点失败）/ `nodeNotFound`（数据不一致）/ `stopped`（工具护栏触发停滞或取消）。
- **工具护栏与「中断」修复**（2026-09-07）：`handleToolCalls` 的指纹硬护栏（`EXIT_LOOP_DETECTED`，阈值 `ai.agent.loopThreshold`，默认 **3**）在「同一工具相同参数被调用 ≥ 阈值」时返回 `Looped`→`ToolStep` 返回 `stop`→`ToolsExecutor` 据此收尾。
  - 修复前：`stop` 被当成运行错误（`MarkError`），整轮 agent loop 以 `status=error` 中断。
  - 修复后：引擎层对 `stop` 以 `LoopStatusAborted`（带原因）**干净终止**，不再判 `error`；`NodeContext.MarkStopped` 新增收尾信号。
  - 语义层：`browser_exec` 等只读/幂等工具标 `readOnly`，指纹硬护栏对其**跳过硬终止**（停滞护栏本就豁免只读），浏览器类重试不再误判打转，循环自行收敛于调用/时长上限。
  - 单测 `TestEngineToolStopIsCleanAbort` 锁定「stop→aborted 而非 error」。

