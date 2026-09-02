# 代码审查报告：死锁 / 效率 / 代码规范 / 僵尸死代码

> 范围：`src/`（Go，module `github.com/mowen/mowen-go`，203 个 `.go` 文件，约 34.8k 行）
> 视角：死锁与并发安全、运行效率、代码规范（独立包 + 接口 + 实现类 + 工厂类）、僵尸 / 未使用功能。
> 说明：按用户要求 **不考虑安全**（脱敏、越权、SSRF、CORS 等不在本报告）。已通过 `go build ./src/...` 编译校验（EXIT=0）。

---

## 0. 结论速览

| 维度 | 总体评价 | 高危项 |
|------|----------|--------|
| 死锁 / 并发 | **整体设计良好**，核心调度与总线均遵循「持锁短、IO 在锁外、单连接先缓冲后写」红线，未发现硬性死锁 | 0 |
| 效率 | 局部有可优化点：循环内正则编译、委员会面板 N+1 查询、整段历史全量加载、MCP 启动串行连接 | 中 |
| 代码规范 | 分层（services/impl/factory）基本到位，但存在**接口命名不统一、重复配置接口、legacy 子系统与新建体系并存** | 中 |
| 僵尸 / 死代码 | **发现 1 个功能性错误级僵尸**：`create_studio` 工具把评审员写进已废弃的 `studio_personas` 表，评审引擎只读 `reviewers` 表，导致 AI 创建的评审员永不参与评审 | 高 |

---

## 1. 死锁与并发安全

结论：核心并发模块（`chat.ChatSessionManager`、`chat.SessionOutputBus`、`mcp.McpRegistry`、`web.services.Sse`）**均未发现死锁风险**。关键红线已被遵守：

- **单连接 SQLite 规则已遵守**：所有 `rows.Next()` 循环体只做 `rows.Scan`，没有在游标打开时嵌套 `db.Query/QueryRow/Exec`；启动迁移 `migrateReviewersFromPersoners`（`dao/impl/datasource.go:491-533`）显式「先全部读入内存 → `rows.Close()` → 再执行内层 COUNT/INSERT」，代码注释里也写明了这是为规避 `all goroutines asleep - deadlock`。
- **McpRegistry 锁使用正确**（`mcp/impl/mcp_registry.go:67-119`）：锁内只做状态判定与占位，耗时网络 IO（`Connect`/`ListTools`）移到锁外，逐台完成后再以短临界区写回 `states`。不存在持锁做 IO。
- **SSE / 输出总线无嵌套锁**：`web/services/sse.go` 单一 `sync.Mutex` 包裹 `ResponseWriter` 写，`Send/Comment/Broken` 均不持锁做通道或外部调用；`SessionOutputBus` 各 `sessionBus` 独立锁，`evictIdle` 先收集 key 再于锁外 `Delete`，安全。
- **评审闭环无抢锁**：`chat_session_manager.go` 的 `postDrain` 在**未持 `inbox.mu`** 时同步调用 `taskDoneCb`（`ReviewAfterTask`），回调内部即便再调 `ContinueTask`（会锁 `inbox.mu`）也不会与 `postDrain` 形成同一把锁的死锁；续跑靠 `PendingCount==0` 判定，不再依赖已删除的 `WaitIdle` 阻塞闸门。

残留项（无害，列入僵尸章节）：

- `ChatSessionManager.WaitIdle` / `isDispatching`（`chat_session_manager.go:508-527`）在 v1.4 评审闭环重设计后已无任何调用方，属死代码残留，不影响安全。

---

## 2. 效率问题

| 编号 | 位置 | 问题 | 严重度 | 建议 |
|------|------|------|--------|------|
| E1 | `skill/impl/parser.go:301,324` | `deriveDescription` 在 `for _, para` 循环体内每次调用 `regexp.MustCompile(\`\s+\`)`（:324），且每次调用再编译 `\n{2,}`（:301）。正则逐段/逐次编译。 | 中 | 提升为包级 `var wsRe = regexp.MustCompile(...)`，函数内复用。 |
| E2 | `reviewer/impl/default_reviewer_agent.go:319` | `re := regexp.MustCompile(...)` 在评审解析函数内每次评审重新编译；而同文件 :403/:404/:480/:481 已是包级 `var`，风格不一致。 | 中 | 统一提到包级 `var`。 |
| E3 | `web/handler/worker_query_handler.go:196` | `var artifactRe = regexp.MustCompile(...)` 写在函数体内，每次 HTTP 请求编译一次；对照 `background_task_handler.go:155-159` 已用包级写法。 | 低 | 抽到包级 `var`。 |
| E4 | `tool/impl/file_tools.go:303,639` | `regexp.Compile(...)` 出现在 `grep` / `read_file` 等可能被反复调用的工具执行路径内。 | 低 | 缓存为包级/函数级变量。 |
| E5 | `studio/impl/studio_service.go:657,679` | `committeeOf` 先 `cycles.ListByStudio` 拿到全部周期，再在外层循环里对每个周期调用 `verdicts.ListByCycle(c.ID)`（:679）→ 周期多时 **N+1 查询**；另 :665 `personas.ListByStudio` 仅为填充恒为 0 的 `PersonaCount` 多查一次（见 Z-B）。 | 中 | 改为按 `cycleIDs` 批量取裁决，或加 `review_cycles.studio_id` 索引并分页。 |
| E6 | `dao/impl/conversation_dao.go:148-157` | `ListContext`/`ListHistory` 每次把**整段会话全部消息**读入内存并反序列化，无分页/上限；长会话或大上下文下内存与 JSON 序列化开销显著。 | 中 | 增加 `LIMIT/OFFSET` 或按 `seq` 取最近 N 条；展示与上下文注入分离。 |
| E7 | `mcp/impl/mcp_registry.go:97-118` | `Start` 对各 MCP server **串行** `Connect + ListTools`，单台耗时可累加至数倍 `connectTimeout`，拖慢启动（IO 已移出锁，故无死锁，仅是启动效率）。 | 低 | 首连可并行化（带各自超时与 `errgroup`），缩短启动窗口。 |
| E8 | `chat/chat_session_manager.go:186,204` | `postDrain` 每次循环都 `PendingCount`（COUNT 查询），且评审失败会多重入 review 链。 | 低 | 设计权衡（同步串行评审），记录即可；若需优化可在循环内复用首查快照。 |

---

## 3. 代码规范（独立包 + 接口 + 实现类 + 工厂类）

分层现状：项目普遍采用 `Xxx/services`（接口）+ `Xxx/impl`（实现）+ `Xxx/factory.go`（工厂）三分法，方向正确。问题集中在**一致性**与**重复**：

| 编号 | 位置 | 问题 | 严重度 | 建议 |
|------|------|------|--------|------|
| S1 | `dao/services/*` vs `agent/services`、`tool/services`、`mcp/spi` 等 | **接口命名不统一**：DAO 层用 `IXxxDao`（`IConversationDao`、`IStudioDao`、`IReviewCycleDao`…），而 service 层接口用纯名（`Agent`、`ModelClient`、`ToolRegistry`、`WebServer`）。 | 中 | 同一代码库统一约定：要么全部 `IXxx`，要么全部 `Xxx`（推荐后者，Go 习惯用 `Xxx` + 实现 `xxxImpl`）。 |
| S2 | `config/service.go` vs `config/config_service.go` | **重复配置接口**：`Service` 与 `ConfigService` 方法集高度重叠；`Service` 仅被 `mcp` 包使用（`mcp/factory.go:64-124`、`mcp/impl/mcp_servers.go:16-55`），其余 20+ 处全部用 `ConfigService`。 | 中 | 合并为单一 `ConfigService`，删除 `config.Service`。 |
| S3 | `reviewer/impl/default_reviewer_factory.go` + `reviewer/services/reviewer.go:88` | `ReviewerFactory` 接口与 `default_reviewer_factory` 实现并存，职责清晰；与 reviewer 其它入口一致，无重复。 | 低 | 维持现状（仅记录已符合规范）。 |
| S4 | `dao/services/studio.go`、`dao/impl/studio_dao.go`、`studio/impl/studio_service.go:162`、`dao/factory.go:21`、`tool/factory.go:34` | **legacy 子系统与新建体系并存**：`StudioPersona` 实体、`IStudioPersonaDao`、`StudioPersonaDao`、`Deps.Personas`、`dao` 工厂 `Personas` 字段、`tool` 工厂 `personas` 参数，整条供应链与无工作室化后的 `reviewers` 表体系同时存活，违反「单一真相来源」与分层清晰原则。 | 中 | 见 Z-A/Z-B：废弃 `studio_personas` 体系，统一走 `reviewers`。 |
| S5 | 多处注释（如 `studio_service.go:567-571,198-203`） | 注释出现「保留为兼容」「仅由单测覆盖」「legacy 副本」「硬编码 false」等，说明分层已局部腐化。 | 低 | 借本次清理一并删除或迁移遗留代码，使注释与代码一致。 |

---

## 4. 僵尸 / 死代码 / 未使用功能（重点）

### Z-A 【高 · 功能错误】`create_studio` 工具把评审员写进已废弃的 `studio_personas` 表
- 写入点：`tool/impl/studio_tools.go:34`（构造）、`:82`（`Execute`）、`:162` 与 `:189`（`t.personas.Create(sp/dp)`）。
- 读取点（评审引擎）：`studio/impl/studio_service.go:88-109` 的 `listStageReviewers` **只** `s.reviewerDao.ListByWorker(workerID)`（即 `reviewers` 表），**没有任何 `studio_personas` 回退**。
- 后果：AI 调用 `create_studio` 时，工具返回「已创建 N 名评审委员，已按顺序串行评审」，但这些评审员落在 `studio_personas` 表，**评审引擎永远读不到** → 它们永不参与评审，工具给出的是**假成功**。
- 建议：将 `create_studio` 改为写入 `reviewers` 表（与 `/api/ai/workers/:wid/reviewers` 编辑入口一致），或干脆下线该工具、统一走编辑入口；并删除 Z-B 整条 legacy 供应链。

### Z-B 【中】`StudioPersonaDao` 整套 CRUD 实为 legacy
- `dao/impl/studio_dao.go:167-310` 实现了 `Create/FindByID/ListByStudio/Update/Delete/DeleteByStudio`。
- 实际可达性：除 `ListByStudio` 仅在 `studio_service.go:665` 用于填充一个**恒为 0** 的 `PersonaCount`（因为新编辑器只写 `reviewers` 表）外，其余写方法只被 Z-A 的死路径触达。
- 建议：标记 `@deprecated` 并最终删除；`PersonaCount` 改读 `reviewerDao.ListByWorker` 长度（已有 `fillReviewerCount` 做同样的事，见 `:647-654`，两者并存反而会让面板同时显示 0 与 N，造成困惑）。

### Z-C 【中】`reviewViaReviewers` 与 `OnTaskCompleted` 为零调用僵尸
- `studio/impl/studio_service.go:513-520` `reviewViaReviewers` **无任何调用方**。
- 其唯一被调者 `reviewer/impl/default_reviewer_run_service.go:120` `OnTaskCompleted` 也仅由该死方法调用（`studio_service.go:526`）；注释自承「兼容入口」。
- 真实评审入口是 `OnReviewerCompleted`（`studio_service.go:379` 调用，`reviewer.go:103` 声明）。
- 建议：删除 `reviewViaReviewers`、`OnTaskCompleted` 及其在 `reviewer/services/reviewer.go:99` 的接口声明，避免「两条路径」误导维护者。

### Z-D 【低】`WaitIdle` / `isDispatching` 死代码
- `chat_session_manager.go:508-527`，v1.4 评审闭环移除 `WaitIdle` 闸门后无调用方。可删。

### Z-E 【低】`toPersonaSnapshot` / `sortPersonas` 死 helper
- `studio/impl/studio_service.go:860`、`878`，全文无调用方（legacy 快照/排序）。可删。

### Z-F 【低】`resolveReviewerModel` / `resolveReviewerToolPolicy` 遗留副本
- `studio/impl/studio_service.go:573-618`，注释自述「仅由单测覆盖，评审员实际走 reviewer 包内的等价实现」。属重复实现，建议删除或下沉为 `reviewer` 包共享函数。

### Z-G 【低】`reviewActive` 硬编码探针
- `studio/impl/studio_service.go:198-204` 恒返回 `false`，无调用方（注释称「保留签名以兼容」）。可删。

### Z-H 【低】`containsStr` 无调用方
- `studio/impl/studio_service.go:206-214`，无任何引用。可删。

### Z-I 【中 · 规范】`config.Service` 重复接口
- 见 S2：`config/service.go` 的 `Service` 与 `config_service.go` 的 `ConfigService` 重叠，仅 MCP 包引用。合并删除。

### Z-J 【提示 · 测试侧】e2e 目录僵尸脚本（已复核）
- 复核结论（2026-08-31）：原"5 个全僵尸"判定**已过时**，逐项核查后：
  - `orch_meta_browser.js` —— **真孤儿**，依赖已删除的 `#tsStudiosBtn` 工作室 UI（无工作室化后该 UI 不复存在），且自身带 `DEPRECATED` 标记。**已归档至 `e2e/_deprecated/`**。
  - `verify_tasklist_labels.js` —— **活跃**，被现行套件 `run_tasklist_labels.sh`（9 套 e2e 之一）直接调用，非僵尸，**保留**。
  - `verify_reviewer_meta.js` —— **活跃**，被 `e2e/orch_meta.js`（:52）spawn，且是 `run_review_e2e.js` 场景 5 的断言基础，**保留**。
  - `verify_8080_prod_smoke.js` / `verify_review_live.js` —— **仍常用**的手动生产 / 真实端点验证器（多次用于 8080 实例 PROD_SMOKE_OK），**保留**。
- 处置：**只归档真正的孤儿 `orch_meta_browser.js`**；其余 4 个经核查仍活跃或有用，留在原位，避免破坏现行回归套件或丢失手动验证手段。

---

## 5. 优先级修复清单

| 序 | 编号 | 动作 | 优先级 |
|----|------|------|--------|
| 1 | Z-A / Z-B | 修复 `create_studio` 写表错误（改写 `reviewers` 或下线工具）+ 废弃 `studio_personas` 供应链 | **P0** |
| 2 | Z-C | 删除 `reviewViaReviewers` / `OnTaskCompleted` 及其接口声明 | P1 |
| 3 | S1 / S2 / Z-I | 统一接口命名；合并 `config.Service` 与 `ConfigService` | P1 |
| 4 | E1 / E2 / E3 / E4 | 正则编译提包级，消除循环/请求级重复编译 | P2 |
| 5 | E5 / E6 | 委员会面板批量取裁决；历史消息分页加载 | P2 |
| 6 | Z-D~Z-H | 删除明确无调用的死代码（`WaitIdle`、`toPersonaSnapshot`、`sortPersonas`、`resolveReviewer*`、`reviewActive`、`containsStr`） | P2 |
| 7 | E7 | MCP 首连并行化以缩短启动 | P3 |
| 8 | Z-J | 归档真孤儿 `orch_meta_browser.js`（其余 4 个经核查仍活跃/有用，保留并修正本文分类） | P3 · 已办 |

---

## 附：本次审查已核实的「安全做法」（非问题，仅记录）
- 单连接 SQLite 的「先缓冲→Close→再嵌套写」红线在迁移与 DAO 层均被遵守，无 `all goroutines asleep` 死锁隐患。
- 评审闭环 `postDrain` 在锁外同步调用钩子、续跑靠 `PendingCount` 判定，设计自洽。
- 输出总线 / SSE / MCP 注册表锁粒度合理，无持锁 IO 或嵌套加锁。
