# mowen-go-v 项目详细功能文档

> 版本：v1.0　|　生成日期：2026-09-18
> 依据：代码库全量分析（
>
> `src/`
>
>  全部源码 + 
>
> `docs/FEATURES.md`
>
>  \+ 
>
> `e2e/`
>
>  测试体系）
> 路由口径：
>
> `src/internal/web/routes.go:RouteTable`
>
> （约 130 条）；工具口径：
>
> `tool/factory.go`
>
>  \+ 
>
> `tool_sweep`
>
>  实测 80 个；数据表口径：
>
> `dao/embed/schema-unified.sql`
>
> （30 张）。



***

## 目录



1. [项目概述](#1-项目概述)

2. [系统架构](#2-系统架构)

3. [模块功能详解](#3-模块功能详解)

4. [HTTP API 接口清单](#4-http-api-接口清单)

5. [数据库设计](#5-数据库设计)

6. [配置体系](#6-配置体系)

7. [内置工具清单](#7-内置工具清单)

8. [前端功能](#8-前端功能)

9. [安全模型](#9-安全模型)

10. [测试与质量保障](#10-测试与质量保障)

11. [构建与部署](#11-构建与部署)

12. [CLI 工具](#12-cli-工具)



***

## 1. 项目概述

### 1.1 一句话定位

**本地桌面式、单机部署的 "AI 工作台" 服务**：以 `Go + SQLite（纯 Go 驱动）+ go:embed 原生 SPA` 实现的多 Worker（数字员工）Agent 服务。用户通过浏览器与多个 "数字员工" 对话，员工可自主调用文件、终端、浏览器、桌面、媒体处理等 80 个内置工具完成任务，并可通过可视化画布编排 Agent 流程、组建评审委员会。

### 1.2 技术栈



| 项      | 选型                                                           | 说明                                 |
| ------ | ------------------------------------------------------------ | ---------------------------------- |
| 语言     | Go 1.26                                                      | 单二进制部署                             |
| 数据库    | [modernc.org/sqlite](https://modernc.org/sqlite)（纯 Go，无 cgo） | 单文件 `worker.db`                    |
| LLM 接入 | 自研 ModelClient（OpenAI 兼容协议）                                  | 支持 Chat / ChatStream，兼容 deepseek 等 |
| 前端     | 零依赖原生 SPA（fetch + ReadableStream + 自研 Markdown）              | `go:embed` 编译进二进制                  |
| 浏览器自动化 | chromedp + 常驻 Chrome                                         | 23 个浏览器工具                          |
| 桌面控制   | Win32 API（lxn/win + kbinani/screenshot）                      | 仅 Windows                          |
| 本地 AI  | ONNX Runtime（PP-OCRv4 文字识别 + bge-small-zh 向量）                | 支持 BYOK 视觉兜底                       |
| 文档处理   | pdfcpu /ledongthuc/pdf/ 标准库 OOXML 解析                         | PDF、docx、pptx、xlsx                 |

### 1.3 运行方式



```
\# 生产运行（默认监听 127.0.0.1:8080，数据目录 .mowen/）

./server.exe \[--rootDir=<目录>] \[--port=<端口>]

\# 冒烟自检（临时库 + 随机端口，验证核心接口后退出）

./server.exe --smoke
```

启动后浏览器访问 `http://127.0.0.1:8080` 即进入 "AI 工作台" 界面。

### 1.4 数据目录结构



```
.mowen/

├── worker.db            # SQLite 主库（24 张表）

├── config.properties    # 本机运行参数（由内置默认生成，可热改）

├── mcp/                 # MCP 服务器配置

├── skills/              # 技能（SKILL.md）目录

├── workspace/           # worker 工作目录

├── shadow/\<工作区路径sha1>/  # 影子 gitdir（filesnap 量每轮净改动用；绝不写进用户工作区）

├── log/server.log       # 运行日志镜像

└── debug/\<session>.log  # 调试落盘（ai.debug.log 开启时）
```



***

## 2. 系统架构

### 2.1 分层架构



```
┌─────────────────────────────────────────────────────────────────────┐

│                       前端 SPA（go:embed）                          │

│   app.js + index.html + style.css + agentloop.js + trace.js        │

└───────────────────────────────┬─────────────────────────────────────┘

&#x20;                               │ HTTP + SSE

┌───────────────────────────────▼─────────────────────────────────────┐

│                      Web 层（internal/web）                         │

│   routes.go 集中路由表(130+) · handler/\* 20+ · services(router/      │

│   ctx/sse/cors/respond) · impl/server.go                            │

└───────┬──────────────────────────────┬──────────────────────────────┘

&#x20;       │                              │

┌───────▼───────────────┐   ┌──────────▼──────────────────────────────┐

│ 对话调度（internal/chat）│   │ 扩展：MCP / Skill / Debug 注册表       │

│ ChatSessionManager     │   │ mcp.Start / skill.Start / debug.Start  │

│ SessionOutputBus(SSE)  │   │ 工具组整体替换进全局注册表               │

└───────┬───────────────┘   └──────────┬──────────────────────────────┘

&#x20;       │                              │

┌───────▼──────────────────────────────▼──────────────────────────────┐

│                  Agent 执行核心                                      │

│  agent（worker loop + 护栏 + 上下文压缩）                             │

│  loop（AgentLoop 画布引擎：节点/边/运行编排）                          │

│  buildmessage（上下文预算组装/压缩/防失忆 ledger）                     │

│  reviewer（独立评审员 agent loop）                                    │

└───────┬─────────────────────────────────────────────────────────────┘

&#x20;       │

┌───────▼─────────────────────────────────────────────────────────────┐

│ 工具系统（internal/tool）· LLM 客户端（internal/client）              │

│  80 工具：文件/终端/媒体/浏览器/桌面/OCR/向量检索                      │

│  ModelClient: Chat/ChatStream（OpenAI 兼容 + 重试 + 流式累积）         │

└───────┬─────────────────────────────────────────────────────────────┘

&#x20;       │

┌───────▼─────────────────────────────────────────────────────────────┐

│ 持久化与记忆（internal/dao / memory / engine）                       │

│  SQLite 30 表 · context\_archive 副仓 · ONNX 本地模型                  │

└─────────────────────────────────────────────────────────────────────┘
```

### 2.2 模块清单与职责



| 包                           | 职责                                               |
| --------------------------- | ------------------------------------------------ |
| `src/cmd/server`            | 唯一生产入口，转发到 app.ServerApp                         |
| `src/internal/app`          | 组合根：装配全部模块、serve/smoke 两种运行模式                    |
| `src/internal/config`       | 三层配置合并（内置默认 → 本机 properties → 环境 / 启动参数）、热改、自愈回写 |
| `src/internal/dao`          | SQLite 数据访问层（24 张表）、服务接口定义                     |
| `src/internal/chat`         | 对话会话调度、任务队列、SSE 事件总线                             |
| `src/internal/agent`        | Worker Agent 主循环、护栏（打转 / 停滞）、上下文压缩触发、召回          |
| `src/internal/buildmessage` | 上下文组装：预算控制、压缩（fullreplace/headtail）、防失忆四件套       |
| `src/internal/client`       | LLM 客户端：OpenAI 兼容协议、流式累积、重试、mock                 |
| `src/internal/loop`         | AgentLoop 画布引擎：节点 / 边 / 运行 / 节点测试 / 模板 /e2e 节点   |
| `src/internal/tool`         | 工具注册表 + 80 个内置工具实现                               |
| `src/internal/mcp`          | MCP 客户端：stdio/http 双传输、服务器注册                     |
| `src/internal/skill`        | Skill 技能：SKILL.md 解析、渲染、注册为工具                    |
| `src/internal/debug`        | 调试探针系统：会话 / 事件 / 工具 / 采样 / 快照                    |
| `src/internal/review`       | 评审服务（委员会、触发、轮次、历史）                               |
| `src/internal/reviewer`     | 独立评审员 Agent（独立数据表 + 独立 loop）                     |
| `src/internal/memory`       | 长期记忆存储（SQLite）                                   |
| `src/internal/engine`       | 本地 AI：OCR（PP-OCRv4）与向量检索（bge-small-zh）ONNX 实现    |
| `src/internal/bg`           | 后台任务（进程内存储 + 事件总线推送）                             |
| `src/internal/web`          | HTTP 路由、handler、SSE、CORS、静态资源嵌入                  |
| `src/internal/common`       | 日志、错误、事件总线、路径安全工具、ID                             |
| `src/internal/jsonx`        | 轻量 JSON 库                                        |
| `src/internal/compression`  | 会话快照压缩                                           |
| `src/internal/filesnap`     | 工作区影子 git 快照：每轮净改动清单（聊天的文件修改芯片数据源）                  |
| `src/internal/smoke`        | 冒烟测试探针集合                                         |

### 2.3 进程模型与装配流程

`server.exe` 启动时按以下顺序装配（`app/impl.go:Build`）：



1. **持久化层**：`dao.NewFactory(dbPath)` 打开 SQLite，播种内置角色预设与全局默认模型配置；

2. **评审员独立数据层**：`reviewer/dao` 创建 4 张独立表 DAO；

3. **工具注册表**：`tool.Create` 注册 80 个内置工具；

4. **Agent**：`agent.Create` 构造 Worker Agent（含上下文压缩、召回能力）；

5. **AgentLoop 画布数据层 + 引擎**：`loop/dao` 5 张表 DAO + `loop/services.NewEngine`（对齐 48h 长任务默认：5000 次调用 / 172800000ms 时长）；

6. **扩展**：`mcp.Start / skill.Start / debug.Start`，并将 MCP/Skill 桥接工具整体替换进全局注册表对应分组（支持 reload 无残留）；

7. **评审调度服务**：`reviewer/impl` 工厂 + 运行服务，与 Web 层共享 `SessionOutputBus`（评审生命周期事件经 SSE 直播）；

8. **Web 装配**：`web.Create` 注册全部路由与 handler，注入 `common.WebEventBus`（数据变更事件驱动前端刷新，替代轮询）；

9. **启动**：`Server.Start()` 绑定端口 → `Worker.ResumeAll()` 重启续跑（上次进程遗留的 pending/running 任务重新入队）→ 阻塞驻留，SIGINT/SIGTERM 优雅关闭。

### 2.4 核心数据流：一次对话的完整链路



```
用户输入 → POST /api/ai/workers/:id/chat/stream

&#x20; → ChatSessionManager 提交任务表（tasks 表持久化，重启不丢）

&#x20; → workerGate(容量1) 同 worker 串行调度，drain 拉取

&#x20; → Agent 主循环（default\_agent）：

&#x20;      buildmessage 组装上下文（预算控制）

&#x20;      ModelClient 流式调用 LLM（OpenAI 兼容协议）

&#x20;      收到 tool\_call → 工具注册表 Invoke → 结果回灌

&#x20;      护栏检查（loopThreshold / stagnation / doom-loop）

&#x20;      上下文用量超预算 → 压缩（fullreplace 摘要 + 防失忆 ledger）

&#x20;      任务完成 → 落库 messages / round\_trace / todos

&#x20; → SessionOutputBus 发布 SSE 帧：history/delta/reasoning/reset/error/done/event

&#x20; → 前端 pump 分帧渲染：delta 文本快路径 / markdown rAF 合帧 / done 服务端权威重渲
```



***

## 3. 模块功能详解

### 3.1 入口与装配层（`cmd/`、`internal/app`）



* **入口极简**：`cmd/server/main.go` 仅把命令行参数交给 `app.NewServerApp().Run()`，按返回码退出。

* **两种运行模式**：


  * `--smoke`：临时库 + 随机端口，跑 `internal/smoke` 探针后退出（验证核心 HTTP 接口）。

  * 默认 serve：常驻服务，`--rootDir` 指定数据根，`--port` 覆盖监听端口（0 = 系统随机分配，供测试）。

* **优雅关闭**：收到 SIGINT/SIGTERM → `Server.Stop()`（onStop 钩子关闭 WorkerHandler 任务线程池）→ `Cleanup()`（关闭扩展注册表与数据库）→ 关闭日志句柄。

### 3.2 配置管理（`internal/config`）

**三层合并机制**（低 → 高优先级）：



1. `resources/ai-default-specs.properties`（go:embed 内置默认，约 50 个键，权威默认值）；

2. `<rootDir>/config.properties`（本机配置，首启生成；`PUT /api/ai/config` 落盘）；

3. 环境变量 / `--rootDir` 启动参数。

**关键能力**：



* 新键缺失时 `backfillMissingDefaults` 启动自愈回写（`aimgmt_drift_test.go` 护栏防漂移）；

* UI 可编辑约 40 项（`aimgmt.go:fields` 表定义），越界自动夹取到合法范围；

* 模型调用参数（temperature 等）不在 properties 中，其权威默认在 `model_configs / model_defaults` 表列 DEFAULT（`config.DefaultModelConfig()`）。

### 3.3 持久化层（`internal/dao`）



* 纯 Go SQLite（`modernc.org/sqlite`），schema 集中在 `embed/schema-unified.sql`（24 张表，见 §5）；

* `factory.go` 提供各业务 DAO 工厂；`services/` 定义接口，`impl/` 实现；

* `impl/datasource.go`：连接管理、事务、迁移；

* 内置角色预设与全局默认模型配置在 `NewFactory` 中幂等播种。

### 3.4 对话调度与 SSE（`internal/chat`）

**ChatSessionManager**（`chat_session_manager.go`）：



* **任务持久化队列**：用户消息提交即写 `tasks` 表（pending/running/done），进程重启后 `ResumeAll` 续跑；

* **workerGate 容量 1**：同一 worker 的任务串行执行，跨 worker 并行（线程池 `threads` 可配）；

* **drain / ClaimOldest / postDrain**：调度循环拉取最老 pending 任务；

* **队列上限**：`ai.queue.maxPerSession=100`，超出返回 `QUEUE_FULL(409)`；

* **取消注册处**：`cancel_registry.go` 全局取消句柄，Web 端 "停止 / 取消" 全链路生效。

**SessionOutputBus**（`session_output_bus.go`）：



* 按 `(worker, session)` 隔离的事件总线；

* `buffer 800` 环形缓冲 + `SubscribeAndReplayFrom` 断线续连重放；

* **SSE 帧类型**：`history / delta / reasoning / reset / error / done / event`；

* `pump` 手动分帧：单帧缓冲 8MB，溢出保留后一半重同步；

* 续连协议：`awaitTailEnd`（`SseIdleMs` 保活 + `ResumeMaxWaitMs` 上限 + `ctx.Done` 即时退出），总线重放时已 finalized 任务跳过防重复气泡；

* 评审生命周期事件（review\_start/done/error）经同一总线直播。

### 3.5 Agent 执行引擎（`internal/agent`）

**DefaultAgent**（`impl/default_agent*.go`，主循环按职责分 6 个文件：`default_agent.go` 生命周期与收口、`_tools` 工具规格与执行、`_request` 组装下发请求（含图片/附件/防失忆注入）、`_capability` 能力配置合成、`_stream` 流式监听与首字计时、`_trace` 逐轮轨迹）：



* **主循环**：组装上下文 → LLM 调用 → 解析 tool\_call → 执行工具 → 结果回灌，循环直至完成；

* **双上限**：`maxLoopRounds`（默认 2000）+ 时长 / 调用上限（由 loop 引擎配置）；

* **护栏系统**（`guard/`）：


  * `loopThreshold`：同一指纹重复达到阈值（默认 20）即终止（防死循环）；

  * `stagnationDetector`：连续相同 (参数 + 结果) 调用达到硬阈值（默认 12）即终止；`stagnationFeedback`（默认开）在达到 `feedbackAt`（默认 3）时先注入告警给 LLM 尝试自愈；

  * `doomLoopDetector`：同工具 + 同参数连续调用达到 `doomLoopThreshold`（默认 3）即告警（对齐 opencode DOOM\_LOOP\_THRESHOLD），动作 `warn`（注入告警）/`pause`（暂停工具）；

  * `textLoopDetector`：文本输出重复检测；

* **输出治理**：


  * `toolOutputLimit=20000` 字符回喂上限，超限中段截断（`toolOutputMiddleRatio=60` 保头保尾）；

  * `eventOutputLimit=4000` 仅影响前端展示；

  * `model_garbage.go` 乱码检测，中断残骸；

* **召回（Recall）**（`impl/recall.go` + `docs/anti-amnesia-recall-design.md`）：工具原文写无损副仓（`context_archives` 表）→ 每轮按用户提问检索 → 相关片段 + 常驻锚点注入；

* **上下文压缩触发**（`impl/context_compact.go`）：预算 × `compactTriggerPercent(0.85)` 触发 + `compactEvery=8` 周期 + `compactMinNewTokens=4000` 门槛 + `compactMinCompactableTokens=5000` 下限（详见 §3.6）。

### 3.6 上下文构建与压缩防失忆（`internal/buildmessage`）

**预算组装**：



* `charBudget=48000`（1 token ≈ 2 中文字符）、`maxTokens=128000`；

* `headProtect=3` 头部保护条 + `tailRatio=16%` 尾部窗口 + `toolResultMaxChars=4000` 旧区折叠；

* `user_queries.go` 用户提问注入、`system_cache.go` 系统提示缓存。

**压缩执行**：



* 模式 `fullreplace`（默认）：整段对话一次性 LLM 摘要为单条并替换全部历史；`headtail`：保留 head/tail 仅摘要中段（摘要器不可用时的 fallback）；

* 护栏：`compactMaxReductionRatio=0.8`（压缩后必须至少缩 20%，否则放弃）+ `compactMinSavedTokens=2000`（防抖）；

* 摘要器（`context_summarizer.go`）：预算 `compactSummarizerBudget`（0 = 自动推导），`SummaryPolicy` 重试 / 退化 / 冷却（`summaryMaxAttempts=2`、`summaryMinChars=200`、`summaryFailThreshold=3`、`summaryCooldownMs=60000`）；

* **摘要 must-keep 验收**（`summaryMinKeepRate=0.7`）：原文里 "丢了会翻转语义" 的 token（否定 / 情态词 + 硬实体）保留率低于阈值 → 明列缺失 token 重试一次 → 仍不足用确定性 \[关键约束] 原句块补齐。

**防失忆确定性四件套**：



| 组件             | 作用                                  |
| -------------- | ----------------------------------- |
| `work_ledger`  | 工作台账：已完成 / 进行中 / 待办工作项，压缩时注入防失忆     |
| `todo_ledger`  | 待办快照（`todo_write` 工具写），压缩时记入 ledger |
| `user_queries` | 用户原始需求与约束原句留存                       |
| `repeat_guard` | 重复检测，防止压缩后重复执行死循环                   |

**旧工具输出渐进瘦身（prune）**：`pruneProtectTurns=2` 跳过最近轮次 + `pruneMinChars=1500` 单条下限 + `pruneMinGainTokens=20000` 累计增益下限，prune 先于压缩执行，多数情况下可避免整段摘要（最高失忆风险动作）。

**防失忆召回（C1–C4）**：`archiveEnabled=true`（截断前写副仓）/ `recallEnabled=true`（按提问检索回填，`recallMaxItems=6`、`recallMaxTokens=4000`、`recallSnippetChars=900`）/ `anchorEnabled=true`（常驻 \[长期记忆] 锚点块：原始需求 + 用户约束原句 + 关键实体）。

### 3.7 LLM 客户端（`internal/client`）



* **ModelClient 接口**（`spi/model_client.go`）：`Chat`（非流式）/ `ChatStream`（流式）；

* **实现**：


  * `openai_compat.go`：OpenAI 兼容协议（约 26KB）；

  * `deepseek.go`：DeepSeek 适配；

  * `openai_effort.go`：effort 参数透传；

  * `stream_accumulator.go`：流式累积器（SSE 分帧 → 完整增量）；

  * `mock.go`：测试用 Mock 客户端；

* **健壮性**：失败重试 `modelRetryCount=3` + `modelRetryBackoffMs=2000ms`；流式线路静默看门狗 `wireIdleMs=900000`（15min，只要仍有字节就续命）；`model_garbage.go` 乱码检测。

* **模型配置随 worker 独立副本**：temperature/maxTokens/timeout/sseIdle 等每个 worker 一份（创建 worker 时复制全局默认）。

### 3.8 AgentLoop 画布引擎（`internal/loop`）

**画布模型**：每个 worker 一对一挂一张有向图（节点 + 边），存 `agentloop_graphs / agentloop_nodes / agentloop_edges / agentloop_runs / agentloop_node_runs` 5 张表。

**节点类型**（`loop/nodes/`，12 种）：



| 节点                   | 职责                                               |
| -------------------- | ------------------------------------------------ |
| `start`              | 入口节点                                             |
| `end`                | 出口节点                                             |
| `model`              | LLM 调用节点（流式归位到轨迹「模型思考」，最终答复才进气泡）                 |
| `tools`              | 工具调用节点                                           |
| `judge` / `judgment` | 判断 / 判定节点（自动继承 worker 模型配置含 key，防鉴权失败）           |
| `validate`           | 校验节点                                             |
| `context`            | 上下文节点                                            |
| `branch`             | 分支节点                                             |
| `override`           | 覆盖节点                                             |
| `e2e`                | E2E 测试节点（「测试↔修复」自环，`e2eMaxIterations=12` 上限强制收敛） |
| `trace`              | 轨迹节点                                             |

**引擎能力**（`loop/services/engine*.go`：`engine.go` 构造与对外入口、`engine_run.go` run 生命周期与图遍历、`engine_branch.go` 选边规则匹配、`engine_cancel.go` 取消/插话信箱与护栏预算）：



* `RunForWorker`（同步）/ `RunForWorkerAsync`（异步，立即返回 running 句柄）；

* 无画布时自动 seed 默认图（`templates.go` 内置模板 + `engine_autoseed`）；

* 上限：`CallLimit`（默认 5000 次模型调用）+ `TimeLimitMs`（默认 48h），支持后台 UI 热改；

* 单节点测试：`POST /nodes/:nid/test`；

* 运行管理：`runs` 列表 / 详情 / 删除、`runs/:rid/cancel` 取消；节点运行随外键 ON DELETE CASCADE 级联清理；

* 布局：`relayout`、`positions`、`undo/redo`、`reset`、`type` 切换、`templates` 列表。

### 3.9 工具系统（`internal/tool`）



* **注册表**（`impl/registry.go`）：进程内 map 注册表，工具名正则 `^[a-zA-Z0-9_-]+$` 校验；`ReplaceGroup` 支持分组整体替换（MCP/Skill reload 无残留）；错误统一翻译为模型可纠偏的中文文案（`describeErr` + `looksLikeFriendlyToolMsg`）；panic 兜底转错误。

* **80 个工具按组**详见 §7。

* **工具策略**：`services/tool_policy.go` 只读 / 全量策略（`SpecsWithPolicy`），供只读场景过滤。

### 3.10 MCP / Skill / Debug 扩展

**MCP**（`internal/mcp`）：



* `stdio_transport` / `http_transport` 双传输；服务器定义在 `<rootDir>/mcp/` 配置；

* `GET /api/mcp/{servers,tools,config}`、`PUT/POST /api/mcp/config`、`POST /api/mcp/reload`；

* 安全：`IsBlockedURL` 拦内网 / 回环 / 云元数据（`common/netsafe.go`）；写配置需 `IsTrustedRequest` 可信本地来源；

* 无配置时降级为空注册表，不阻断启动。

**Skill**（`internal/skill`）：



* SKILL.md 解析（`parser.go`：name/description 等 frontmatter）、渲染（`renderer.go`）、注册为工具（`skill_tool.go`）；

* 解析护栏：`maxNameLen=64`、`maxDescLen=1024`；

* 目录：`<rootDir>/skills/`；`POST /api/skills/reload` 热重载。

**Debug 探针**（`internal/debug`）：



* 探针：会话（sessions）、事件（events）、工具（tools）、服务器快照（server）、arm 探针、echo 探针、扩展（extension）；

* `ai.debug.log` 落盘 `<rootDir>/debug/<session>.log`。

### 3.11 评审系统（`internal/review` + `internal/reviewer`）

**评审委员会**：



* `reviewers` 表 CRUD + `:rid/toggle` 启用停用 + `auto-generate` 自动生成委员会；

* `committee` 查询当前委员会；

* 评审轮次 `cycles`、跑次 `reviewer-runs`、历史 `review-history`。

**评审执行**（`reviewer/impl/default_reviewer_agent.go`）：



* 独立 Agent loop（与 worker 解耦）：`reviewer.timeoutMs=120s`、`maxLoopRounds=8`；

* 评审内容 = 整条任务链（root\_task\_id + 各环来源与角色名）；

* 产出：评审决定（approve/change/…）写入 `reviewer_decisions` 表；

* **调度开关** `review.async`：默认 `false`（同步，drain 内跑完评审链）；`true` 则剥离到独立评审池，释放 worker 调度槽（计划跑通全部 e2e 后默认打开）。

### 3.12 记忆与本地 AI（`internal/memory` + `internal/engine`）



* **记忆存储**（`memory/impl/sqlite_memory_store.go`）：会话级长期记忆，注入上下文；

* **本地 AI 引擎**（`engine/`）：


  * OCR：PP-OCRv4 ONNX（`ocr_paddle_onnx.go`，模型自动下载缓存）；

  * 向量检索：bge-small-zh BERT ONNX（`embed_onnx_bert.go` + tokenizer）；

  * 可扩展注册表（`registry.go` / `embed_factory.go` / `ocr_factory.go`），支持 BYOK（`NUPHUS_MCP_VISION_API_KEY`）视觉兜底；

  * 无模型文件时降级为 stub（`ocr_stub.go` / `embed_stub.go`），不阻断启动。

### 3.13 Web / API 层（`internal/web`）



* **集中路由表**（`routes.go:RouteTable`）：123 条声明式路由，按 Group 归类（worker/agentloop/review/config/basic\_info/fs/misc/role\_preset/mcp/skill/debug/system），`route_table_test.go` 做「生产真实路由表 ↔ 声明表」一致性校验，路由漂移测试立即失败；

* **Router**（`services/router.go`）：只做 CORS（收敛回环 Origin）/ 错误码映射 /panic 兜底；

* **handler 层**（20+ 文件）：chat /worker CRUD /worker query /worker 会话 / 文件 / 上传 / 后台任务 / 画布 loop / 评审 / 角色预设 / 配置 / MCP / Skill / Debug / 状态流 / 健康检查；

* **SSE**（`services/sse.go`）：手动分帧 + 断线续连；

* **静态资源**：`go:embed` 进二进制（`static_fs.go`），改动必须重编。

### 3.14 角色预设

* **角色预设**（`handler/role_preset_handler.go`）：`role_presets` 表 CRUD，`create_role_preset` 工具允许模型自主建角色预设。

### 3.15 后台任务（`internal/bg`）



* **进程内内存存储**（`bg/impl/in_memory_background_store.go`）：终端命令后台运行任务的注册表；

* 查询：`background-tasks` 列表、`:taskId/output` 输出、`:taskId/kill` 终止；

* `bg.SetEventBus` 注入事件总线，任务创建 / 完成 /kill 经 SSE 即时推送前端；

* 跨平台：`sysproc_windows.go` / `sysproc_unix.go` 进程管理。

### 3.16 工作区影子快照（`internal/filesnap`）


* **用途**：量出「一轮对话改了哪些文件、各多少行」，供聊天气泡脚部的文件修改芯片（§8.2）显示；唯一写入点是 `messages.files_json`。

* **算法（对标 opencode 的 snapshot）**：影子 gitdir 建在 `<rootDir>/shadow/<sha1(小写绝对工作区路径)>`（`git init --bare`），
  每轮开始/结束各跑一次 `add -A` + `write-tree` 拿 tree 哈希，两端点之间 `diff --numstat` 取行数、`diff --name-status --no-renames` 取 A/M/D。
  不产生 commit、不动 ref、不往用户工作区写任何东西，也不碰工作区自带的 `.git`。

* **为什么不在工具入口累加**：累加会把同一文件改三次算成三份（用户要的是净变化），且 `run_terminal_cmd` / 后台进程写的文件根本不经过工具入口，永远漏计。

* **口径护栏**：`GIT_CONFIG_GLOBAL/SYSTEM` 指向不存在的路径（屏蔽用户全局 gitconfig，否则 `core.excludesFile` 会把刚写的文件凭空吞掉）；工作区自身 `.gitignore` 仍生效；`core.quotePath=false` 保中文路径；按工作区加锁防并发踩索引；单轮 500 个文件上限（超出按改动行数保留最多的）；二进制文件标 `Binary` 不计行数。

* **降级**：本机无 git、取不到 worker 行、快照失败 → 返回 `ErrUnavailable`，调用方跳过本轮芯片（宁可不显示也不编数）。
  开关：环境变量 `MOWEN_GIT_BIN=<git 路径>` 指定二进制，`off` / `none` 显式关闭整条功能。



***

## 4. HTTP API 接口清单

全部接口以 `RouteTable` 为准，按模块分组（完整 130+ 条）：

### 4.1 worker（员工管理）组



| 方法             | 路径                                                    | 说明                   |
| -------------- | ----------------------------------------------------- | -------------------- |
| POST/GET       | `/api/ai/workers`                                     | 创建 / 列表              |
| GET/PUT/DELETE | `/api/ai/workers/:id`                                 | 详情 / 更新 / 删除         |
| POST           | `/api/ai/workers/:id/chat`                            | 非流式对话                |
| POST           | `/api/ai/workers/:id/chat/stream`                     | 流式对话（SSE）            |
| POST           | `/api/ai/workers/:id/task`                            | 提交任务                 |
| GET            | `/api/ai/workers/:id/worker-status`                   | worker 状态            |
| GET            | `/api/ai/workers/:id/tasks`                           | 任务列表                 |
| POST           | `/api/ai/workers/:id/cancel`                          | 取消当前任务               |
| POST           | `/api/ai/workers/:id/stop-task`                       | 停止任务                 |
| GET/POST       | `/api/ai/workers/:id/sessions`                        | 会话列表 / 新建            |
| PUT/DELETE     | `/api/ai/workers/:id/sessions/:sid`                   | 会话更新 / 删除            |
| GET/POST       | `/api/ai/workers/:id/files`                           | 文件列表 / 上传            |
| GET            | `/api/ai/workers/:id/files/read`                      | 读文件                  |
| GET            | `/api/ai/workers/:id/files/raw`                       | 原始文件                 |
| POST           | `/api/ai/workers/:id/files/write`                     | 写文件                  |
| POST           | `/api/ai/workers/:id/files/delete`                    | 删文件                  |
| POST           | `/api/ai/workers/:id/files/open`                      | 打开文件                 |
| GET            | `/api/ai/workers/:id/background-tasks`                | 后台任务列表               |
| POST           | `/api/ai/workers/:id/background-tasks/:taskId/kill`   | 终止后台任务               |
| GET            | `/api/ai/workers/:id/background-tasks/:taskId/output` | 后台任务输出               |
| GET            | `/api/ai/workers/status-stream`                       | 状态流（必须注册在 `/:id` 之前） |
| GET            | `/api/ai/workers/:id/messages`                        | 消息历史                 |
| GET            | `/api/ai/workers/:id/pending-tasks`                   | 待办任务                 |
| DELETE         | `/api/ai/workers/:id/pending-tasks/:taskId`           | 删除待办任务               |
| GET            | `/api/ai/workers/:id/running-tasks`                   | 运行中任务                |
| GET            | `/api/ai/workers/:id/session-tasks`                   | 会话任务                 |
| DELETE         | `/api/ai/workers/:id/session-tasks/:taskId`           | 删除会话任务               |
| GET            | `/api/ai/workers/:id/session-tasks/:taskId/artifacts` | 任务产物                 |
| GET            | `/api/ai/workers/:workerId/tasks/:taskId/run-stats`   | 运行统计                 |
| GET            | `/api/ai/workers/:id/chat-history`                    | 聊天历史                 |
| POST           | `/api/ai/workers/:id/clear-context`                   | 清空上下文                |
| GET            | `/api/ai/workers/:id/round-traces`                    | 逐轮追踪                 |
| GET            | `/api/ai/workers/:id/todo-list`                       | 待办列表                 |
| GET            | `/api/ai/workers/:id/context-usage`                   | 上下文用量（1.5s 节流）       |
| POST           | `/api/ai/workers/:id/compress-context`                | 手动压缩上下文              |

### 4.2 agentloop（画布）组



| 方法         | 路径                                                     | 说明        |
| ---------- | ------------------------------------------------------ | --------- |
| GET/PUT    | `/api/ai/workers/:workerId/agentloop`                  | 画布读取 / 保存 |
| POST       | `/api/ai/workers/:workerId/agentloop/nodes`            | 新增节点      |
| PUT/DELETE | `/api/ai/workers/:workerId/agentloop/nodes/:nid`       | 更新 / 删除节点 |
| POST       | `/api/ai/workers/:workerId/agentloop/nodes/:nid/test`  | 单节点测试     |
| POST       | `/api/ai/workers/:workerId/agentloop/edges`            | 新增连线      |
| PUT/DELETE | `/api/ai/workers/:workerId/agentloop/edges/:eid`       | 更新 / 删除连线 |
| POST       | `/api/ai/workers/:workerId/agentloop/reset`            | 重置画布      |
| POST       | `/api/ai/workers/:workerId/agentloop/type`             | 切换画布类型    |
| GET        | `/api/ai/workers/:workerId/agentloop/templates`        | 模板列表      |
| POST       | `/api/ai/workers/:workerId/agentloop/relayout`         | 重新布局      |
| POST       | `/api/ai/workers/:workerId/agentloop/run`              | 运行画布      |
| POST       | `/api/ai/workers/:workerId/agentloop/runs/:rid/cancel` | 取消运行      |
| GET        | `/api/ai/workers/:workerId/agentloop/runs`             | 运行列表      |
| GET/DELETE | `/api/ai/workers/:workerId/agentloop/runs/:rid`        | 运行详情 / 删除 |
| POST       | `/api/ai/workers/:workerId/agentloop/undo`             | 撤销        |
| POST       | `/api/ai/workers/:workerId/agentloop/redo`             | 重做        |
| PUT        | `/api/ai/workers/:workerId/agentloop/positions`        | 保存节点位置    |

### 4.3 review（评审）组



| 方法         | 路径                                                  | 说明         |
| ---------- | --------------------------------------------------- | ---------- |
| GET/POST   | `/api/ai/workers/:workerId/reviewers`               | 委员会列表 / 新增 |
| PUT/DELETE | `/api/ai/workers/:workerId/reviewers/:rid`          | 更新 / 删除评审员 |
| POST       | `/api/ai/workers/:workerId/reviewers/:rid/toggle`   | 启用 / 停用    |
| DELETE     | `/api/ai/workers/:workerId/reviewers`               | 清空委员会      |
| POST       | `/api/ai/workers/:workerId/reviewers/auto-generate` | 自动生成委员会    |
| GET        | `/api/ai/workers/:workerId/committee`               | 查询委员会      |
| POST       | `/api/ai/workers/:workerId/trigger`                 | 手动触发重审     |
| GET        | `/api/ai/workers/:workerId/reviewer-runs`           | 跑次列表       |
| GET        | `/api/ai/workers/:workerId/reviewer-runs/:runId`    | 跑次明细       |
| GET        | `/api/ai/workers/:workerId/review-history`          | 评审历史       |
| DELETE     | `/api/ai/workers/:workerId/cycles`                  | 清空评审轮次     |
| DELETE     | `/api/ai/workers/:workerId/cycles/:cid`             | 删除指定轮次     |
| DELETE     | `/api/ai/workers/:workerId/reviewer-runs`           | 清空跑次       |

### 4.4 config（模型配置）组



| 方法           | 路径                          | 说明          |
| ------------ | --------------------------- | ----------- |
| GET/PUT/POST | `/api/ai/config/model`      | 全局默认模型读写    |
| GET          | `/api/ai/config/providers`  | 提供商枚举       |
| GET          | `/api/ai/config/kinds`      | 模型类型枚举      |
| GET/POST     | `/api/ai/config/probe`      | 连通性探测       |
| GET/POST     | `/api/ai/config/models`     | 模型配置列表 / 新增 |
| PUT/DELETE   | `/api/ai/config/models/:id` | 模型配置更新 / 删除 |

### 4.5 basic\_info（运行参数）组



| 方法           | 路径               | 说明                              |
| ------------ | ---------------- | ------------------------------- |
| GET/PUT/POST | `/api/ai/config` | 运行参数读取 / 修改 / 落盘（约 40 项 UI 可编辑） |

### 4.6 fs（文件系统浏览）组



| 方法  | 路径                  | 说明              |
| --- | ------------------- | --------------- |
| GET | `/api/fs/drives`    | 盘符列表            |
| GET | `/api/fs/browse`    | 目录浏览（只读，选工作目录用） |
| GET | `/api/fs/workspace` | 当前工作区           |

### 4.7 misc（调试代理 + 上传）组



| 方法   | 路径                     | 说明                    |
| ---- | ---------------------- | --------------------- |
| POST | `/api/ai/test-request` | 调试代理（服务端转发到本地模型，见 §9） |
| POST | `/api/ai/uploads`      | 图片上传                  |
| GET  | `/uploads/:file`       | 图片回看                  |

### 4.8 role\_preset（角色预设）组



| 方法          | 路径                                | 说明      |
| ----------- | --------------------------------- | ------- |
| GET/POST    | `/api/ai/role-presets`            | 列表 / 新建 |
| PUT         | `/api/ai/role-presets/:id`        | 更新      |
| POST        | `/api/ai/role-presets/:id/update` | 兼容更新    |
| POST/DELETE | `/api/ai/role-presets/:id/delete` | 删除      |

### 4.9 mcp /skill/debug /system 组



| 方法       | 路径                         | 说明           |
| -------- | -------------------------- | ------------ |
| GET      | `/api/mcp/servers`         | MCP 服务器列表    |
| GET      | `/api/mcp/tools`           | MCP 工具列表     |
| GET      | `/api/mcp/config`          | MCP 配置读取     |
| PUT/POST | `/api/mcp/config`          | MCP 配置写入     |
| POST     | `/api/mcp/reload`          | MCP 热重载      |
| GET      | `/api/skills`              | 技能列表         |
| GET      | `/api/skills/status`       | 技能状态         |
| GET      | `/api/skills/dirs`         | 技能目录         |
| POST     | `/api/skills/reload`       | 技能热重载        |
| POST     | `/api/skills/:name/render` | 技能渲染         |
| GET      | `/api/skills/:name`        | 技能详情         |
| GET      | `/api/debug/probes`        | 探针列表         |
| GET      | `/api/debug/status`        | 调试状态         |
| POST     | `/api/debug/reload`        | 探针热重载        |
| GET/POST | `/api/debug/:name`         | 探针读取 / 执行    |
| GET      | `/api/health`              | 健康检查         |
| GET      | `/api/tools`               | 全局工具清单（80 个） |



***

## 5. 数据库设计

### 5.1 表总览（24 张，`schema-unified.sql`）



| 分组  | 表名                        | 说明                           |
| --- | ------------------------- | ---------------------------- |
| 员工  | `workers`                 | worker 主表（含记忆 / 能力开关 / 工作目录） |
| 会话  | `worker_sessions`         | 会话表                          |
| 消息  | `messages`                | 消息正文（v7 起带 `files_json`：本轮工作区净改动清单，见 §3.16） |
| 日志  | `chat_events`             | 聊天 + 执行轨迹事件流（按 role 区分）    |
| 待办  | `todos`                   | 待办事项                         |
| 追踪  | `round_traces`             | 逐轮追踪                         |
| 压缩  | `compression_snapshots`     | 压缩记录                         |
| 归档  | `context_archives`         | 工具输出无损副仓（防失忆）                |
| 角色  | `role_presets`            | 角色预设                         |
| 模型  | `model_configs`           | 模型配置（api\_key 明文落库）          |
| 模型  | `model_defaults`    | 全局默认模型                       |
| 任务  | `tasks`                   | 任务队列（pending/running/done）   |
| 评审  | `task_review_cycles`    | 评审轮次                         |
| 评审  | `task_review_verdicts`  | 评审裁定                         |
| 评审  | `reviewers`               | 评审委员会成员                      |
| 评审  | `reviewer_runs`           | 评审跑次                         |
| 评审  | `reviewer_messages`       | 评审消息                         |
| 评审  | `reviewer_decisions`      | 评审决定                         |
| 画布  | `agentloop_graphs`        | worker 画布主表                  |
| 画布  | `agentloop_nodes`         | 画布节点                         |
| 画布  | `agentloop_edges`         | 画布连线                         |
| 画布  | `agentloop_runs`          | 画布运行                         |
| 画布  | `agentloop_node_runs`     | 节点运行（外键级联删除）                 |
| 元数据 | `schema_meta`             | schema 版本元数据                 |

### 5.2 设计要点



* 评审员使用**独立数据层**（`reviewer/` 包 + 4 张独立表），与 worker 评审业务（studio\_review\_\*）解耦；

* AgentLoop 画布使用**独立数据层**（`loop/dao` 包 + 5 张表），1:1 挂在 worker 下；

* 外键级联：`agentloop_node_runs` 随节点运行删除 ON DELETE CASCADE；

* `worker.db` 复制即泄露全部 api\_key（明文存储，出口统一脱敏）。



***

## 6. 配置体系

### 6.1 配置键分类（权威默认：`resources/ai-default-specs.properties`）



| 分类        | 键（节选）                                                                   | 默认值              | 说明                           |
| --------- | ----------------------------------------------------------------------- | ---------------- | ---------------------------- |
| 服务        | `ai.server.host` / `ai.server.port`                                     | 127.0.0.1 / 8080 | 监听地址 / 端口                    |
| 循环护栏      | `ai.agent.maxLoopRounds`                                                | 2000             | 最大工具循环轮数                     |
|           | `ai.agent.e2eMaxIterations`                                             | 12               | E2E 节点测试迭代上限                 |
|           | `ai.agent.loopThreshold`                                                | 20               | 重复指纹打转阈值                     |
|           | `ai.agent.stagnationThreshold`                                          | 12               | 停滞硬阈值                        |
|           | `ai.agent.doomLoopThreshold`                                            | 3                | 同工具同参数打转告警阈值                 |
|           | `ai.agent.doomLoopAction`                                               | warn             | warn = 注入告警 /pause = 暂停工具    |
|           | `ai.agent.modelRetryCount` / `modelRetryBackoffMs`                      | 3 / 2000         | 失败重试                         |
| 输出治理      | `ai.agent.toolOutputLimit`                                              | 20000            | 工具结果回喂上限                     |
|           | `ai.agent.toolOutputMiddleRatio`                                        | 60               | 中段截断保头占比                     |
|           | `ai.agent.eventOutputLimit`                                             | 4000             | SSE 事件输出上限                   |
|           | `ai.agent.attachTextCap`                                                | 50000            | 附件文本注入上限                     |
| loop      | `ai.loop.timeLimitMs`                                                   | 172800000        | 48h 时长上限                     |
|           | `ai.loop.maxModelCalls`                                                 | 20000            | 模型调用次数上限（≈28 次/分钟撑满 12h）  |
|           | `ai.loop.maxNodeExecs`                                                  | 0                | 节点执行熔断上限（0=按画布宽度自动推导）      |
| 队列 / SSE  | `ai.queue.maxPerSession`                                                | 100              | 会话队列上限（409 QUEUE\_FULL）      |
|           | `ai.queue.evictIdleMs`                                                  | 3600             | 空闲回收                         |
|           | `ai.sse.idleMs`                                                         | 3600             | 保活时长                         |
|           | `ai.sse.wireIdleMs`                                                     | 900000           | 上游线路静默看门狗                    |
| 上下文       | `ai.context.charBudget`                                                 | 48000            | 字符预算                         |
|           | `ai.context.maxTokens`                                                  | 128000           | Token 容量                     |
|           | `ai.context.tokenBudget`                                                | 0                | 压缩触发预算（0 = 按 maxTokens×0.85） |
|           | `ai.context.headProtect` / `tailRatio`                                  | 3 / 16           | 头部保护 / 尾部窗口                  |
|           | `ai.context.compactEvery`                                               | 8                | 周期压缩轮数                       |
|           | `ai.context.compactTriggerPercent`                                      | 0.85             | 压缩触发比例                       |
|           | `ai.context.compactMode`                                                | fullreplace      | 压缩模式                         |
|           | `ai.context.compactMaxReductionRatio`                                   | 0.8              | 收缩护栏                         |
|           | `ai.context.compactMinSavedTokens`                                      | 2000             | 最小节省                         |
|           | `ai.context.compactMinNewTokens`                                        | 4000             | 周期压缩新增门槛                     |
|           | `ai.context.compactMinCompactableTokens`                                | 5000             | 可压缩下限                        |
| 防失忆       | `ai.context.archiveEnabled`                                             | true             | 截断前写副仓                       |
|           | `ai.context.recallEnabled`                                              | true             | 提问检索召回                       |
|           | `ai.context.recallMaxItems` / `recallMaxTokens`                         | 6 / 4000         | 召回上限                         |
|           | `ai.context.anchorEnabled`                                              | true             | 常驻锚点块                        |
| prune     | `ai.context.pruneProtectTurns` / `pruneMinChars` / `pruneMinGainTokens` | 2 / 1500 / 20000 | 渐进瘦身参数                       |
| 摘要器       | `ai.context.summaryMinKeepRate`                                         | 0.7              | must-keep 验收                 |
|           | `ai.context.summaryMaxTokens`                                           | 4000             | 摘要上限                         |
|           | `ai.context.summaryMaxAttempts` / `summaryRetryDelaySecs`               | 2 / 3            | 重试                           |
|           | `ai.context.summaryFailThreshold` / `summaryCooldownMs`                 | 3 / 60000        | 冷却                           |
| 工具        | `ai.tool.readFile.maxLines` / `maxLineLen`                              | 2000 / 2000      | read\_file 上限                |
| Skill     | `ai.skill.maxNameLen` / `maxDescLen`                                    | 64 / 1024        | 解析护栏                         |
| 评审        | `reviewer.timeoutMs` / `reviewer.maxLoopRounds`                         | 120000 / 8       | 评审员 loop 配置                  |
|           | `review.async`                                                          | false            | 评审异步剥离开关                     |
| 调试        | `ai.debug.log`                                                              | false          | 调试落盘                         |
| Worker 默认 | `ai.worker.defaults`                                                    | JSON             | 记忆 + 工具 / 技能 / MCP 开关        |

### 6.2 配置分层与自愈



* 本机 `config.properties` 由内置默认生成；`PUT /api/ai/config` 热改落盘；

* 新键缺失启动自愈回写（`backfillMissingDefaults`）；

* UI 可编辑约 40 项，越界自动夹取；

* 模型调用参数（temperature 等）权威在 `model_configs` 表列 DEFAULT，不在 properties。



***

## 7. 内置工具清单

工具全集 80 个（`tool_sweep` 实测），按组：

### 7.1 文件读写（7）



| 工具               | 说明                    |
| ---------------- | --------------------- |
| `read_file`      | 读文件（行数 / 行长上限）        |
| `write_file`     | 写文件                   |
| `list_dir`       | 列目录                   |
| `grep`           | ripgrep 子进程 + 纯 Go 兜底 |
| `search_replace` | 搜索替换                  |
| `create_dirs`    | 批量建目录                 |
| `create_files`   | 批量建文件                 |

### 7.2 终端 / 任务（4）



| 工具                 | 说明                        |
| ------------------ | ------------------------- |
| `run_terminal_cmd` | 运行终端命令（Windows/Linux 双实现） |
| `get_task_output`  | 获取后台任务输出                  |
| `kill_task`        | 终止任务                      |
| `list_tasks`       | 任务列表                      |

### 7.3 待办 / 员工 / 角色（3）



| 工具                   | 说明                     |
| -------------------- | ---------------------- |
| `todo_write`         | 待办快照（压缩时记入 ledger 防失忆） |
| `create_worker`      | 模型自主创建员工（需 DAO）        |
| `create_role_preset` | 模型自主创建角色预设（需 DAO）      |

### 7.4 图片处理（8）

`image_compress / image_convert / image_resize / image_info / image_stitch` + `image_compress_batch / image_resize_batch / image_convert_batch`（基于 `golang.org/x/image`）。

### 7.5 视频 / 音频（7）

`video_compress / video_extract_audio / video_extract_frames / video_info / video_to_gif / video_cut / audio_convert`（ffmpeg 外部命令封装，`media_common.go`）。

### 7.6 PDF / 文档（8）

`pdf_merge / pdf_compress / pdf_page_count / pdf_extract_text / pdf_images_to_pdf / pdf_extract_pages / pdf_rotate / doc_extract_text`（pdfcpu + ledongthuc/pdf + 标准库 OOXML 解析 docx/pptx/xlsx）。

### 7.7 浏览器自动化（24）



* `browser_exec`（browserexec 工具）；

* nuphus 23 个 chromedp 工具（`nuphus/` 包）：常驻 Chrome 多标签（`manager.go`），`NUPHUS_HEADLESS / NUPHUS_CHROME_PATH` 环境变量覆盖；无 Chrome 明确报错；含视觉 /perceive（本地 AI 引擎）。

### 7.8 Windows 桌面（13）

截图 / 窗口 / 鼠标 / 输入 / 剪贴板等 13 个桌面工具（`desktop_windows.go`，Win32）；非 Windows 平台用 `desktop_other.go` 降级为明确报错。

### 7.9 本地 AI（2）



| 工具                | 说明                  |
| ----------------- | ------------------- |
| `image_ocr`       | PP-OCRv4 本地文字识别     |
| `semantic_search` | bge-small-zh 本地向量检索 |

### 7.10 调试（1）

`mock_echo`：测试回显（仅 `MOWEN_MOCK_LOOP` 环境变量下注册）。



***

## 8. 前端功能

### 8.1 技术形态



* 零依赖原生 SPA：`app.js`（约 57 万字节）+ `index.html` + `style.css` + `agentloop.js`（画布）+ `trace.js`（轨迹）；

* `fetch + ReadableStream` pump 流式读取；

* 自研 `md()` Markdown 渲染（esc 后解析 + URL 白名单）；

* ` ```mermaid ` 代码块优先交 `static/vendor/mermaid.min.js`（mermaid 11 flowchart-v2 = dagre 布局）渲染，仅在页面出现该类代码块时懒加载；加载失败回落 `app.js` 手写的零依赖 SVG。这是前端唯一一处非自研代码；

* 全部经 `go:embed` 编译进二进制。

### 8.2 核心交互功能



| 功能           | 说明                                                                                                     |
| ------------ | ------------------------------------------------------------------------------------------------------ |
| 员工列表         | 左侧 worker 列表 + 搜索（按名称 / 角色过滤）                                                                          |
| 对话界面         | chat body + 输入框（Enter 发送 / Shift+Enter 换行；输入 `/` 唤起指令与技能）                                              |
| 流式渲染         | `delta` 纯文本走 `textContent` 快路径；含 markdown 按 `requestAnimationFrame` 合帧 `md()`；`done` 以服务端 history 权威重渲 |
| 状态指示         | 空闲 / 忙碌状态；忙时提交先入本地待发队列（零请求），跨客户端提交才有 `BUSY` 排队提示                                                     |
| 幂等去重         | `taskId` 去重，断线重连防重复气泡                                                                                  |
| 中断 / 停止 / 取消 | 全链路（取消登记处共享）                                                                                           |
| 推理折叠行        | 整行点击展开「模型思考」                                                                                           |
| 工具卡片         | 工具调用过程展示                                                                                               |
| 轮次步骤芯片       | 助手气泡脚部「步骤 i / n」，取本轮最后一次 `todo_write` 的整表清单；轮次进行中随 `tool_start` 实时出现，收尾把残留 `in_progress` 画成已完成，点开看逐项 ✓/转圈/空心 |
| 文件修改芯片       | 同一脚部的「N 个文件已修改 +A -B」，取 `messages.files_json`（影子 git 两轮快照净 diff，见 §3.16）；点开逐文件 `A/M/D` + `+A -B`，二进制只标 `B` 不计行数。无数据不出芯片 |
| 评审气泡         | 评审委员会结果展示                                                                                              |
| 任务调试 modal   | 评审跑次明细「测试本次请求」                                                                                         |
| 轮次追踪面板       | round-traces 逐轮追踪                                                                                      |
| 上下文用量条       | context-usage（1.5s 节流刷新）                                                                               |
| 画布编辑         | `agentloop.js`：拓扑编辑 / 运行 / 节点测试 / 布局                                                                   |
| 轨迹回放         | `trace.js`：Reflection Graph 执行轨迹                                                                       |
| 智能滚动         | `ChatScroll` 上翻锁定                                                                                      |



***

## 9. 安全模型

> **使用前必读**
>
> 。本项目是本地桌面式工具，安全模型建立在对 "本机可信" 的假设上。



| 风险面     | 现状                                      | 说明                                                                                              |
| ------- | --------------------------------------- | ----------------------------------------------------------------------------------------------- |
| 登录鉴权    | **无**                                   | 默认监听 127.0.0.1，CORS 收敛到回环 Origin；无 Origin（curl / 本机进程）视为可信。端口一旦被转发到局域网 / 公网即暴露全部能力（含 MCP 命令执行面） |
| 调试代理    | `POST /api/ai/test-request`             | 为调本地模型（ollama/lmstudio）**故意放行回环与私网**，仅拦非 http (s) 与 169.254.0.0/16，禁跟随重定向；**不要当通用 SSRF 防线用**    |
| 密钥      | `model_configs.api_key` 明文落库            | 出口统一脱敏（apiKeySet + 掩码）；`worker.db` 复制即泄露全部 key                                                  |
| MCP URL | `IsBlockedHost / IsBlockedURL`          | 拦内网 / 回环 / 云元数据（169.254.169.254 等）                                                              |
| MCP 写配置 | `IsTrustedRequest`                      | 需可信本地来源                                                                                         |
| 工作目录    | `IsForbiddenWorkingDir`                 | 禁系统 / 凭据 / 卷根 / 家目录根等敏感目录                                                                       |
| fs 浏览   | 相对路径禁 `../` 逃逸 workspace；绝对路径禁系统 / 凭据目录 | 只读浏览                                                                                            |
| 纵深      | 工具错误统一中文翻译                              | 避免把机器味异常直接甩给模型                                                                                  |



***

## 10. 测试与质量保障

### 10.1 单元 / 集成测试



* `go test`：92+ 个测试文件，覆盖核心模块（agent 护栏、上下文压缩、ledger、路由表一致性、MCP、评审、画布引擎、DAO 等）；

* 关键护栏测试：`route_table_test.go`（路由防漂移）、`aimgmt_drift_test.go`（配置自愈）、`loop_session_compact_test.go`（压缩）、`recall_amnesia_test.go`（防失忆）等。

### 10.2 E2E 测试（14 套，`e2e/`）



| 脚本                           | 验证内容                    |
| ---------------------------- | ----------------------- |
| `run_all.sh`                 | 总控一键全跑                  |
| `run_compaction_ledger.sh`   | 压缩防失忆（11 断言）            |
| `run_defer_render.sh`        | 延迟渲染                    |
| `run_e2e_canvas_topology.sh` | 画布拓扑                    |
| `run_e2e_node_capability.sh` | 节点能力                    |
| `run_e2e_real_product.sh`    | 真实产品流程                  |
| `run_frontend_diag.sh`       | 前端诊断（console.error 硬指标） |
| `run_model_retry.sh`         | 模型重试                    |
| `run_quick_model.sh`         | 快速模型                    |
| `run_image_preview.sh`       | 图片预览                    |
| `run_mermaid_preview.sh`     | mermaid 图：vendor dagre 布局 + 深色预览配色（md 预览与气泡双轨） |
| `run_task_debug_modal.sh`    | 任务调试弹窗                  |
| `run_chat_rebuild.sh`        | 刷新后按 DB 历史重建气泡（含用户消息不被画成助手气泡） |
| `run_round_detail.sh`        | 逐轮明细树形展开                |
| `run_loop_lock.sh`           | 画布运行期只读锁（三层）            |
| `run_compact_panel.sh`       | 压缩节点参数面板                |
| `run_node_modal_foot.sh`     | 节点弹窗底部按钮区               |
| `run_canvas_edge_overlap.sh` | 节点压在无关连线上时告警            |
| `run_e2e_detail_panel.sh`    | E2E 节点明细面板（工具活动可见）      |
| `run_local_queue.sh`         | 本地待发队列 + 运行中插话          |
| `run_turn_chips.sh`          | 轮次脚部两芯片：步骤实时刷新 + 文件净改动（29 断言，需本机 git） |
| `run_ui_budget.sh`           | 工作量上界：推理流式/自动滚动/画布拖拽的每 token 开销（26 断言，含 8 条采集器自证对照组 C0–C7） |
| `run_verify_trace.sh`        | 轨迹验证                    |
| `run_shot_caret.sh`          | 光标截图                    |
| `run_harness_selfcheck.sh`   | 测试框架自检                  |



* 基础设施：`lib/harness.sh` + `harness.js` + `fake_llm*.js`（假 LLM 服务）；数据目录隔离到 `e2e/.run/`；默认二进制 `../server.exe`。

### 10.3 冒烟自检



* `--smoke`：临时库 + 随机端口，`internal/smoke` 探针验证核心 HTTP 接口。

### 10.4 诊断工具



* `tool_sweep`：39 工具巡检（实测 80 个）；

* `mcpdiag`：MCP 诊断；

* `mcp_mock_server`：MCP mock 服务器（测试用）；

* `agent-smoke`：Agent 冒烟。



***

## 11. 构建与部署

### 11.1 构建



```
\# 常规构建（e2e 约定根目录二进制）

go build -o ../server.exe ./cmd/server

\# 交叉编译 Linux（非 Windows 桌面桩，验证通过）

GOOS=linux go build ./...

\# 静态检查

go vet ./...
```

### 11.2 部署形态



* **单机单进程**：一个 `server.exe` + 一个 `worker.db`，浏览器访问；

* **纯 Go SQLite（无 cgo）**：无需 CGO 编译链；

* **外部依赖**：chromedp 需本机 Chrome（`NUPHUS_CHROME_PATH` 可指定）；桌面控制仅 Windows；视频 / 音频工具需 ffmpeg 在 PATH；

* **ONNX 模型**：OCR（PP-OCRv4）/ 向量（bge-small-zh）首次使用自动下载缓存；

* **升级**：静态资源 go:embed 进二进制，前端改动必须重新编译。

### 11.3 .gitignore 约定

`*.exe / *.rar / worker.db* / config.properties / .mowen / tmp / e2e/.run/` 等运行时产物不入库。



***

## 12. CLI 工具



| 命令                | 入口                            | 用途                                         |
| ----------------- | ----------------------------- | ------------------------------------------ |
| `server`          | `cmd/server/main.go`          | 唯一生产入口（`--rootDir` / `--smoke` / `--port`） |
| `agent-smoke`     | `cmd/agent-smoke/main.go`     | Agent 冒烟                                   |
| `tool_sweep`      | `cmd/tool_sweep/main.go`      | 工具巡检（39 个核心工具遍历）                           |
| `mcpdiag`         | `cmd/mcpdiag/main.go`         | MCP 诊断                                     |
| `mcp_mock_server` | `cmd/mcp_mock_server/main.go` | MCP mock 服务器（e2e 用）                        |



***

## 附：文档索引



| 文档                                             | 主题              |
| ---------------------------------------------- | --------------- |
| `docs/FEATURES.md`                             | 功能总览（代码库全量扫描生成） |
| `docs/chat-render-flow.md`                     | 对话全链路           |
| `docs/agentloop-compaction-analysis.md`        | AgentLoop 压缩分析  |
| `docs/anti-amnesia-recall-design.md`           | 防失忆召回设计         |
| `docs/multi-turn-context-optimization-plan.md` | 多轮上下文优化方案       |
| `docs/reflection-graph-canvas-design.md`       | 轨迹画布设计          |
| `docs/reflection-graph-trace-requirements.md`  | 轨迹需求            |
| `docs/config-audit-and-optimization.md`        | 配置审计与优化         |
| `docs/frontend-debug-code-analysis.md`         | 前端调试代码分析        |
| `docs/frontend-e2e-analysis.md`                | 前端 E2E 分析       |
| `docs/e2e-test-node.md`                        | E2E 测试节点        |
| `docs/grep-implementations-comparison.md`      | grep 实现对比       |