# mowen-go 功能总览（FEATURES）

> 由代码库全量扫描生成（2026-09-18）。路由以 `src/internal/web/routes.go:RouteTable`（约 130 条）为准；
> 工具名以 `services.NewBaseTool("…")` 注册名为准；数据表以 `src/internal/dao/embed/schema-unified.sql` 为准。

## 1. 一句话定位

本地桌面式 `Go + SQLite + go:embed SPA` 的多 worker Agent 服务。
入口 `src/cmd/server/main.go` → 装配根 `src/internal/app/impl.go:Build()` →
`SQLite DAO + AgentLoop 画布引擎 + LLM Client + Tool/MCP/Skill + SSE 事件总线 + 原生前端`。
默认监听 `127.0.0.1:8080`，数据目录 `.mowen/`（`worker.db` + `config.properties` + `mcp/skills/workspace`）。

## 2. 架构速览

| 层 | 实现 | 说明 |
|---|---|---|
| 入口/装配 | `src/cmd/server/main.go`, `src/internal/app/impl.go` | `--smoke` 走冒烟模式，否则 `Build(DBPath,port)→Server.Start→ResumeAll` 常驻 |
| HTTP | `src/internal/web/{routes.go,factory.go,impl/server.go,services/router.go}` | 声明式 `RouteTable` + `route_table_test.go` 防漂移；`Router` 只做 CORS/错误码映射/panic 兜底 |
| 对话调度 | `src/internal/chat/chat_session_manager.go` | 任务表持久化队列 + `workerGate(容量1)` 同 worker 串行 + `drain/ClaimOldest/postDrain` |
| 事件总线 | `src/internal/chat/session_output_bus.go` | 按 `(worker,session)` 隔离，`buffer 800` + `SubscribeAndReplayFrom` 断线续连 |
| Agent 执行 | `src/internal/loop/services/engine.go:RunForWorker` | 画布引擎；无画布时自动 seed 默认图；`CallLimit/TimeLimitMs` 双上限 |
| LLM 接入 | `src/internal/client/impl/{openai_compat.go,deepseek.go,openai_effort.go,stream_accumulator.go,mock.go}` | 自研 `ModelClient: Chat/ChatStream`，OpenAI 兼容协议 |
| 上下文 | `src/internal/buildmessage/*` | 预算组装 + 压缩（`compactor.go/fullReplace`、`work_ledger/todo_ledger/user_queries/repeat_guard`） |
| 持久化 | `modernc.org/sqlite` 纯 Go SQLite | `src/internal/dao/{factory.go,impl/*,embed/schema-unified.sql}`，约 30 张表 |
| 前端 | 零依赖原生 `src/internal/web/static/{app.js,index.html,style.css,agentloop.js,trace.js}` | `go:embed` 进二进制，改动必须重编；唯一 vendored 第三方包是 `static/vendor/mermaid.min.js`（md/气泡里的 mermaid 图，懒加载） |
| 测试 | `go test`（92+ 文件）+ `e2e/run_*.sh`（16 套）+ `src/cmd/{agent-smoke,tool_sweep,mcpdiag}` | `e2e/run_all.sh` 一键全跑 |

## 3. Worker（数字员工）

- **CRUD**：`POST/GET/PUT/DELETE /api/ai/workers[/:id]`（`handler/worker_crud_handler.go`）。
  创建时自动复制全局默认模型配置为独立副本；`apiKey` 缺失时保留基座值，掩码占位符（`****`）入库会被清洗。
- **会话管理**：`[/:id/sessions]` 增删改查；`chat-history/messages` 历史查询；`clear-context` 清空上下文。
- **工作目录**：每个 worker 可选任意非敏感目录（`handler/worker_workdir.go` + `IsForbiddenWorkingDir` 把关）。
- **状态流**：`GET /api/ai/workers/status-stream`（必须先于 `/:id` 注册）聚合 busy 态；评审 producing 窗口计入 busy，防误报空闲。
- **记忆与能力开关**：`userMemory/clientConfig/nonEmployeeInfo` + `tools/skills/mcp{enabled,disabled}`，未覆盖继承 `ai.worker.defaults`。

## 4. 对话与流式（Chat / SSE）

- **非流式**：`POST /:id/chat`；**流式**：`POST /:id/chat/stream`（`handler/chat_handler.go:produceStream/consumeStream`）。
- 提交即写任务表（重启不丢），`QUEUE_FULL(409)` 上限 `ai.queue.maxPerSession=100`；同 worker 串行、跨 worker 并行。
- SSE 帧：`history/delta/reasoning/reset/error/done/event`，`pump` 手动分帧（单帧缓冲 8MB，溢出保留后一半重同步）。
- 前端渲染：`delta` 纯文本走 `textContent` 快路径，含 markdown 按 `requestAnimationFrame` 合帧 `md()`；`done` 以服务端 history 权威重渲；`BUSY` 排队提示、幂等 `taskId` 去重、中断/停止/取消全链路。
- 续连：`awaitTailEnd`（`SseIdleMs` 保活 + `ResumeMaxWaitMs` 上限 + `ctx.Done` 即时退出）+ 总线重放（已 finalized 任务跳过，防重复气泡）。
- 可观测：`round-traces`（逐轮追踪）、`todo-list`、`context-usage`（1.5s 节流刷新）、`run-stats`、`compress-context` 手动压缩。

## 5. AgentLoop 画布

- **图 CRUD**：`/:workerId/agentloop`（GET/PUT）、`nodes[/:nid]`（增改删 + `:nid/test` 单节点测试）、`edges[/:eid]`、`reset/type/templates/relayout/positions`、`undo/redo`（`handler/loop_handler.go`）。
- **运行**：`POST …/run`、`runs`（列表/详情/删除）、`runs/:rid/cancel`。
- **节点类型**（`loop/nodes/`）：`start/end/model/tools/judge/judgment/validate/context/branch/override/e2e` + `trace`。
  `model` 节点流式归位到轨迹「模型思考」节点，最终答复才进气泡（`app.js:onDelta` 按 `nodeId#step` 复合键）。
- **模板**：`loop/services/templates_test.go` + `loop/dao/templates.go` 内置图模板；judge 节点自动继承 worker 模型配置（含 key）防鉴权失败。
- **前端画布**：`static/agentloop.js`（拓扑编辑/运行）+ `static/trace.js`（Reflection Graph 执行轨迹回放）。

## 6. 评审系统（Review）

- **委员会**：`/:workerId/reviewers`（增删改查 + `:rid/toggle` 启用停用 + `auto-generate` 自动生成）+ `committee` 查询（`handler/review_handler.go, review_auto_reviewers.go`）。
- **触发与记录**：`POST …/trigger` 手动重审；`reviewer-runs[/:runId]` 跑次明细；`review-history`；`cycles[/:cid]` 评审轮次清理。
- **执行**：`review/impl/review_service.go` + `reviewer/impl/default_reviewer_agent.go`（独立 agent loop：`reviewer.timeoutMs=120s`、`maxLoopRounds=8`，与 worker 解耦）。
- **调度开关**：`review.async=false`（默认同步，drain 内跑完评审链；`true` 则剥离到独立评审池，释放 worker 槽）。
- **调试**：评审跑次明细「测试本次请求」弹窗 → `POST /api/ai/test-request` 服务端代理（见 §13 安全说明）。

## 7. 模型配置

- **全局模型**：`/api/ai/config/models`（增删改查）+ `model_defaults` 表；`providers/kinds` 枚举；`probe(GET/POST)` 连通性探测。
- **三层合并**：`resources/ai-default-specs` 内置默认 → `<rootDir>/config.properties` 本机 → 环境变量/`--rootDir`（`config/aimgmt.go`）。
  新键缺失启动自愈回写（`backfillMissingDefaults` + `aimgmt_drift_test.go` 护栏）。
- **运行参数面板**：`GET/PUT/POST /api/ai/config`（`handler/basic_info_handler.go`）：队列/SSE/护栏/循环/上下文/压缩/摘要器等约 40 项，越界自动夹取（`fields` 表）。
- **调用侧**：`temperature/maxTokens/timeout/sseIdle/wireIdle` 等随 worker 独立副本；失败重试 `modelRetryCount=3` + `modelRetryBackoffMs=2000ms`；乱码检测（`model_garbage.go`）中断残骸。

## 8. 内置工具（`GET /api/tools`，`tool_sweep` 实测 78 个，按组）

| 组 | 工具名 | 说明 |
|---|---|---|
| 文件读写 | `read_file/write_file/list_dir/grep/search_replace/create_dirs/create_files` | `read_file` 行数/行长上限；`grep` ripgrep 子进程 + 纯 Go 兜底 |
| 终端/任务 | `run_terminal_cmd/get_task_output/kill_task/list_tasks` | 跨平台（`sysproc_windows/unix`）；后台任务见 §10 |
| 待办 | `todo_write` | 任务进度快照，压缩时记入 ledger 防失忆 |
| 员工/角色 | `create_worker/create_role_preset` | 模型可自主建员工/角色预设 |
| 图片 | `image_compress/convert/resize/info/stitch` + `*_batch` | `x/image`，批量版 |
| 视频/音频 | `video_compress/extract_audio/extract_frames/info/to_gif/cut/audio_convert` | 外部命令封装（`media_common.go`） |
| PDF/文档 | `pdf_merge/compress/page_count/extract_text/images_to_pdf/extract_pages/rotate/doc_extract_text` | `pdfcpu` 等 |
| 浏览器自动化 | `browser_exec` + nuphus 23 个 chromedp 工具 | 常驻 Chrome 多标签（`nuphus/manager.go`）；`NUPHUS_HEADLESS/NUPHUS_CHROME_PATH` 覆盖；无 Chrome 明确报错 |
| Windows 桌面 | 13 个桌面工具（截图/窗口/鼠标/输入/剪贴板） | `desktop_windows.go`（Win32）；非 Windows 用 `desktop_other.go` 降级为明确报错 |
| 本地 AI | `image_ocr/semantic_search` | PP-OCRv4 + bge-small-zh ONNX（`engine/`），`NUPHUS_MCP_VISION_API_KEY` BYOK |
| 调试 | `mock_echo` | 测试回显 |

## 9. MCP / Skill / Debug 扩展

- **MCP**：`GET /api/mcp/{servers,tools,config}`，`PUT/POST /api/mcp/config`，`POST /api/mcp/reload`。
  `stdio_transport/http_transport` 双传输；`IsBlockedURL` 拦内网/回环/云元数据（`common/netsafe.go`）；写配置需可信本地来源。
- **Skill**：`GET /api/skills[/status/dirs/:name]`，`POST /api/skills/{reload,:name/render}`；`maxNameLen/maxDescLen` 解析护栏。
- **Debug 探针**：`GET /api/debug/{probes,status,:name}`，`POST /api/debug/{reload,:name}`；`ai.debug.log` 落盘 `<rootDir>/debug/<session>.log`。

## 10. 任务、后台任务与团队

- **任务表**：`tasks`（pending/running/done），`pending-tasks/running-tasks/session-tasks[/:taskId]` 查询与删除，`session-tasks/:taskId/artifacts` 产物，`stop-task/cancel` 停止。
- **后台任务**：`background-tasks`（列表）+ `:taskId/kill` + `:taskId/output`（`handler/background_task_handler.go`，`bg/` 内存存储）。
- **团队**：`/api/ai/teams[/:id]` CRUD + `members` 增删 + `manager` 设置（`handler/team_handler.go`，`teams/team_members/team_runs` 表）。
- **角色预设**：`/api/ai/role-presets[/:id]`（+ `/update` `/delete` 兼容）。

## 11. 文件系统与上传

- **浏览**（只读，选工作目录用）：`GET /api/fs/{drives,browse,workspace}`。
  相对路径禁 `../` 逃逸 workspace；绝对路径禁系统/凭据/卷根/家目录根。
- **Worker 文件**：`/:id/files`（列表/上传）+ `files/{read,raw,write,delete,open}`（`handler/file_handler.go`）。
- **图片上传回看**：`POST /api/ai/uploads` + `GET /uploads/:file`（`handler/upload_handler.go`）。

## 12. 上下文压缩防失忆

- 触发：`tokenBudget（0=按maxTokens×0.85 推导）× compactTriggerPercent(0.85)` + `compactEvery=8` 周期 + `compactMinNewTokens=4000` 新增门槛 + `compactMinCompactableTokens=5000` 下限。
- 执行：`fullreplace`（整段 LLM 摘要替换，默认）/ `headtail`（fallback）；`compactMaxReductionRatio=0.8` 收缩护栏 + `compactMinSavedTokens=2000` 防抖；摘要器预算 `compactSummarizerBudget` + `SummaryPolicy`（重试/退化/冷却）。
- 确定性四件套：`work_ledger/todo_ledger/user_queries/repeat_guard`（`buildmessage/`），`context_summarizer.go` 摘要器；`docs/agentloop-compaction-analysis.md`，e2e 11 断言。

## 13. 安全模型（使用前必读）

- **无登录鉴权**：本地桌面式，`127.0.0.1` + CORS 收敛到回环 Origin；**无 Origin（curl/本机进程）视为可信**——端口一旦被转发到局域网/公网即暴露全部能力（含 MCP 命令执行面）。
- **调试代理**：`POST /api/ai/test-request` 为调本地模型（ollama/lmstudio）**故意放行回环与私网**，仅拦非 http(s) 与 `169.254.0.0/16`，禁跟随重定向；不要把它当通用 SSRF 防线用。
- **密钥**：`model_configs.api_key` 明文落库，出口统一脱敏（`apiKeySet` + 掩码）；`worker.db` 复制即泄露全部 key。
- 纵深：`IsBlockedHost/IsBlockedURL`（MCP/probe）、`IsForbiddenWorkingDir`（fs）、`IsTrustedRequest`（mcp 写配置）。

## 14. 前端 SPA

- `static/index.html/style.css/app.js`（约 11k 行）+ `agentloop.js`（画布）+ `trace.js`（轨迹）。
- 原生 `fetch + ReadableStream` pump、`md()` 自研 Markdown（`esc` 后解析 + URL 白名单）、`ChatScroll` 智能滚动（上翻锁定）、`hasMd` 快慢路径 + rAF 合帧。
- 推理折叠行（整行点击展开）、工具卡片、评审气泡、任务调试 modal、轮次追踪面板、上下文用量条、console.error 门控（`e2e` 有硬指标）。
- 全经 `go:embed` 编译进二进制（`web/static_fs.go`）。

## 15. 数据与配置

- **表**（26，单一声明 `dao/embed/schema-unified.sql`）：`schema_meta`、`workers`、`worker_sessions`、`messages`、`chat_events`、`todos`、`context_archives`、`compression_snapshots`、`round_traces`、`role_presets`、`model_configs`、`model_defaults`、`tasks`、`task_review_cycles`、`task_review_verdicts`、`reviewers`、`reviewer_runs`、`reviewer_messages`、`reviewer_decisions`、`agentloop_graphs`、`agentloop_nodes`、`agentloop_edges`、`agentloop_runs`、`agentloop_node_runs`、`teams`、`team_members`。命名规范（复数表名 / `_json` 后缀 / `idx_<表>_<列>`）见该文件头部。
- **版本与迁移**：`schema_meta.version` 当前 `5`。启动顺序固定为 `migrateV5()`（改名/删冗余表/清历史索引）→ `ensureSchema()`（幂等重跑 `.sql`，建缺表缺索引）→ `migrate()`（极老库补列 + 历史回填）。契约由 `dao/impl/schema_v5_contract_test.go` 锁死：① 声明 == 新建库实态，② 线上旧库（`testdata/pre_v5_live.sql` 快照）就地迁移后结构 == 新建库且数据零丢失，③ 二次打开零改动。
- **配置键**（`resources/ai-default-specs.properties`，约 50）：服务端口、循环轮数/时长/调用上限、打转/停滞护栏、队列/SSE 超时、上下文预算与 10+ 压缩参数、摘要器 6 参数、读写/skill 上限、评审 3 开关、worker 默认值。UI 可编辑约 40 项（`aimgmt.go:fields`），`PUT /api/ai/config` 落盘。

## 16. CLI、诊断与 E2E

- **命令**：`server`（唯一生产入口，`--rootDir/--smoke`）、`agent-smoke`、`tool_sweep`（39 工具巡检）、`mcpdiag`、`mcp_mock_server`。
- **E2E**（`e2e/run_*.sh` + `verify_*.js` + `fake_llm*.js` + `lib/harness.sh`）：`run_all` 总控、`compaction_ledger`（压缩 11 断言）、`defer_render`、`canvas_topology`、`node_capability`、`real_product`、`frontend_diag`、`model_retry`、`quick_model`、`image_preview`、`mermaid_preview`（mermaid 走 vendor dagre + 深色预览配色，md 预览与气泡双轨 17 断言）、`task_debug_modal`、`verify_trace`、`shot_caret`、`harness_selfcheck`。默认二进制 `../server.exe`，数据目录隔离到 `e2e/.run/`。
- **冒烟**：`src/internal/smoke/` + `--smoke`（临时库 + 随机端口）。

## 17. 构建与部署

- `go 1.26 + go:embed`，`go build -o ../server.exe ./cmd/server`（e2e 约定根目录二进制）。
- 纯 Go SQLite（无 cgo）；`chromedp` 需本机 Chrome（`NUPHUS_CHROME_PATH` 可指）；桌面控制仅 Windows。
- `GOOS=linux go build ./...` 通过（非 Windows 桌面桩）；`go vet` 通过。
- `.gitignore`：`*.exe/*.rar/worker.db*/config.properties/.mowen/tmp/e2e/.run/` 等运行时产物不入库。

## 18. 文档索引

`docs/`：`chat-render-flow`（对话全链路）、`agentloop-compaction-analysis`（压缩）、
`config-audit-and-optimization`（配置审计）、`reflection-graph-{canvas-design,trace-requirements}`（轨迹）、
`frontend-{debug-code-analysis,e2e-analysis}`、`e2e-test-node`、`grep-implementations-comparison`。
