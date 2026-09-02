# mowen-go-v 全量代码审查与优化报告

**审查日期**：2026-08-29
**审查范围**：`src/` 下全部 Go 代码，共 **187 个 .go 文件 / 30,656 行**（含 5 个 `cmd/` 入口、23 个 web handler）
**审查方式**：5 路并行静态审查（按模块切分）+ 逐条人工复核 + 实机验证
**修复结果**：**41 个文件修改 / 新增，共修复 38 项缺陷**（P0 阻塞 6 项、P1 严重 14 项、P2 一般 15 项、P3 建议 3 项）

---

## 一、基线状态（修复前）

| 检查项 | 结果 |
|---|---|
| `go build ./...` | ✅ 通过 |
| `go vet ./...` | ✅ 无告警 |
| `go test ./...` | ✅ 13 个包全绿 |
| 实机启动 | ✅ 正常 |

**结论：编译/静态检查全绿，但存在 6 个 P0 级运行时缺陷**——这正是"编译通过 ≠ 功能可用"的典型场景，缺陷全部集中在并发、跨平台、安全边界三类，静态检查工具覆盖不到。

---

## 二、P0 阻塞级（6 项，已全部修复）

### P0-1 后台命令启动失败时自死锁，连带整条任务链永久阻塞

- **位置**：`bg/impl/in_memory_background_store.go:112`
- **问题**：`cmd.Start()` 失败分支在**已持有 `e.mu`** 的情况下调用 `e.appendOut()`，而 `appendOut` 内部再次 `e.mu.Lock()`。`sync.Mutex` 不可重入 → 永久自死锁 → `e.done` 永不 `close` → 该任务的 `WaitFor` / `Get` / `Output` / `Kill` 全部无限阻塞。
- **修复**：新增 `appendOutLocked()`（约定调用方持锁），失败分支改调它。
- **验证**：新增回归测试 `TestStartFailureDoesNotSelfDeadlock`。**已验证测试有效性**：临时把代码回退成 `appendOut` → 测试 3.09s 超时失败；恢复修复 → 0.09s 通过。

### P0-2 终端命令的 `cd` 前缀无条件使用 Windows 语法，POSIX 上功能全废

- **位置**：`bg/impl/in_memory_background_store.go:91`
- **问题**：无条件拼接 `cd /d "cwd" & command`（cmd.exe 语法），而 POSIX 分支走 `/bin/sh -c`。Linux/macOS 上 `cd` 报错且 `&` 把命令丢进后台，**命令跑在进程自身 cwd 而非工作区**。
- **修复**：新增 `cdPrefix(cwd)`，Windows 用 `cd /d "x" & `，POSIX 用 `cd 'x' && `（含单引号转义，`&&` 保证 cd 失败时不执行后续命令）。

### P0-3 SQLite 单连接池下 rows 未关即内层 Exec，整个 DB 层永久挂死

- **位置**：`dao/impl/task_store.go:262-282`
- **问题**：`db.Query` 打开 rows 后只用 `defer rows.Close()`，紧接着在 rows 仍打开时循环 `db.Exec("DELETE ...")`。连接池 `SetMaxOpenConns(1)`，内层永远取不到连接 → **整个 DB 层挂死**，且此时已持有 `ds.mu`（历史踩过的坑复发）。
- **修复**：抽出 `collectLegacyReplies()`，严格按既有范式「缓冲 → `rows.Close()` → `rows.Err()` → 再写入」；删除改为分批 `DELETE ... WHERE id IN (...)`（新增 `deleteIDsIn`，表名走白名单）。
- **验证**：构造 25 条 `task_id` 为空的旧数据回复行后调删除接口 —— **0.39s 返回，26 条数据全部清干净**（修复前此处永久挂死）。

### P0-4 模型 API Key 明文出网

- **位置**：`dao/services/worker.go:84`、`dao/services/studio.go:87`、`studio/services/studio_service.go:260`、`reviewer/model/reviewer.go:47`
- **问题**：三处 `ToJSON()` 把落库的原始 `modelConfig` 串（**含明文 apiKey**）原样返回；`GET /api/ai/workers` 一次可拉走全部密钥。`studio_auto_reviewers.go:152` 还会把 worker 的明文 key 复制到新建评审员，造成扩散。
- **修复**：新增 `config.MaskModelConfigJSON()`（掩码 apiKey + 补 `apiKeySet` 标志，兼容 `apiKey`/`api_key`/`apikey` 三种键名），四个出口全部接入。
- **验证**：创建带 `sk-SUPER-SECRET-KEY-1234567890` 的 worker → 接口返回 `sk-S****7890`，`apiKeySet=true`，明文零泄露。

### P0-5 CORS 全开 + 全站零鉴权

- **位置**：`web/services/respond.go:21`、`router.go:73`、`sse.go:39`
- **问题**：所有 JSON / SSE / OPTIONS 响应无条件 `Access-Control-Allow-Origin: *`，且 `Router.ServeHTTP` 直接分发、无任何鉴权中间件。任意第三方网页可跨域读写本地服务，把 P0-4 的密钥泄露放大成远程可利用。
- **修复**：新增 `web/services/cors.go` —— 仅可信本地来源（localhost / 127.0.0.1 / ::1 / IPv6 回环）回显具体 origin；无 Origin（curl、同源、本地脚本）不设头，浏览器据此拦截跨域读而本机使用完全不受影响。
- **验证**：`Origin: http://127.0.0.1:18099` → 回显该 origin；`Origin: http://evil.example.com` → 无 ACAO 头；无 Origin → 无 ACAO 头、功能正常。

### P0-6 `/api/mcp/config` + `/api/mcp/reload` 两步实现本机任意命令执行

- **位置**：`web/handler/mcp_handler.go:75-96`、`:99-108`
- **问题**：`putConfig` 只校验"是合法 JSON 对象"就把任意内容写入 `mcp.json`；`reload` 后 `stdio_transport.go:51` 用配置里的 `command`/`args` 调 `exec.Command` 拉起进程。叠加 P0-5 的 `CORS: *`，任意网页两步即可在本机执行任意命令。
- **修复**：新增 `mcp/validate.go` —— `command` 走白名单（npx/npm/pnpm/yarn/bun/bunx/node/deno/python/python3/uv/uvx/pipx/go/java/docker）；`url` 走 `common.IsBlockedURL`（scheme 白名单 + 内网/回环/链路本地拦截）。`reload` 增加可信来源校验（非本机来源 403）。
- **验证**：

| 测试用例 | 结果 |
|---|---|
| `command: "calc.exe"` | ❌ 拒绝：`command 不在允许列表内：calc` |
| `command: "npx"` | ✅ 放行 |
| `url: "http://169.254.169.254/latest/meta-data"`（云元数据） | ❌ 拒绝：`禁止访问内网/回环/链路本地地址` |
| `url: "http://2130706433/"`（十进制 IP 写法绕过） | ❌ 拒绝 |

---

## 三、P1 严重级（14 项，已全部修复）

### 数据层

| # | 位置 | 问题 | 修复 |
|---|---|---|---|
| 1 | `dao/impl/rowmap.go:151` | `mapMessage` **漏映射 `task_id`**（SELECT 里有该列），读回的 `TaskRow.TaskID` 恒为空串，前端消息与任务的关联关系整体断裂 | 补 `msg.TaskID = str(m, "task_id")` |
| 2 | `dao/impl/conversation_dao.go:230` | `ClearSession` 表清单含已废弃的 `call_trace`（v56 移除），DELETE 报 `no such table` 后直接 `return`，其后的 `sampling`/`round_trace` **永远清不掉**，且错误被外层 `_ =` 吞掉 | 移除该表；改为逐表删除、记录错误、继续下一张 |
| 3 | `dao/impl/conversation_dao.go:43-68` | 「父行校验 → MAX(seq) → INSERT」分处三次独立 `ds.Exec`，`ds.mu` 不覆盖读-算-写整体，并发追加算出相同 `seq` → 静默乱序 | 合并到同一次 `ds.Exec` 内完成 |
| 4 | `dao/impl/task_store.go:34` | 任务 `seq` 同样是「先查后插」两次 Exec，并发提交顺序错乱 | 同上，合并进一次 Exec |
| 5 | `dao/impl/task_store.go:256` | **旧数据清理路径是死代码**：查 user 消息 seq 的语句排在「按 task_id 删除」之后，那时 user 消息已被删 → `Scan` 恒为 `ErrNoRows` → `msgSeq=0` → 清理分支永不执行 | 把 seq 查询提到任何删除之前 |
| 6 | `dao/impl/task_store.go:211-253` | 6 处 `if res, e := ...; e == nil` 只在成功时记账，**删除失败与"无匹配行"不可区分** | 抽 `delExec` 统一记账，失败记 Error 日志 |
| 7 | `dao/impl/conversation_dao.go:264` | `DeleteOldestMessages` 关闭 rows 后未检查 `rows.Err()` | 补 `rows.Err()` 检查 |

### 并发与逻辑

| # | 位置 | 问题 | 修复 |
|---|---|---|---|
| 8 | `memory/impl/sqlite_memory_store.go:18` | 进程级单例的 `taskID` 字段裸读写，多会话并发执行时**互相串号**（A 的消息归到 B 的 task）+ data race | 加 `sync.RWMutex` 保护 |
| 9 | `agent/impl/default_agent.go:203` | `errCount` 从不归零，语义与注释（"本轮连续"）不符：早期抖动 2 次后，**之后任意单点失败都会立刻终止整个任务**并报"连续失败 3 次" | 非错误轮次 `errCount=0; lastErr=nil` |
| 10 | `client/impl/clients.go:20` | 全局 `registry` map 无锁，`Register`(写) 与 `Kinds`/`CreateWithKind`(读) 并发 → **map 并发读写 panic，Go runtime 直接终止进程** | 加 `sync.RWMutex` |
| 11 | `client/impl/stream_accumulator.go:59` | 流式分片含 `{"error":...}` 时直接 `panic()`，而 `readSSE→postJson→ChatStream→withRetry` 全程无 recover，恐慌一路冒到 session manager，**本可重试的服务端错误把整轮对话打成 ERROR** | 改为记录到 `a.err`，由 `readSSE` 以普通 error 返回 |
| 12 | `client/impl/openai_compat.go:168` | `withRetry` 不接收 ctx、重试次数无上限（`MaxRetries+1` 未夹取）、退避无封顶。配 100 次重试可阻塞约 25 分钟，**期间用户点「停止」无法中断** | 增加 `stop func() bool` 取消探测；次数夹到 ≤5；退避封顶 3s |
| 13 | `bg/impl/...:114,127` | `e.doneAt` 写在 `e.mu.Unlock()` 之后，而 `reap()` 在持锁时读它 → data race | 移进临界区 |

### 越权与沙箱

| # | 位置 | 问题 | 修复 |
|---|---|---|---|
| 14a | `session_handler.go:57/70` | `renameSession`/`deleteSession` 只调 `mustSession`，**从不校验 `session.WorkerID`**，用 A 的 workerId 可改/删 B 的会话（后者还级联删任务） | 新增 `mustOwnedSession(c, w, sid)` |
| 14b | `worker_query_handler.go:154` | `clear-context` 的 `sid` 取自请求体且未校验归属，可**清空他人对话记忆** | 接入 `mustOwnedSession` |
| 14c | `worker_query_handler.go:69` | `deletePending` 把路径参数 `taskId` 直接 `MarkCancelled`，可取消**任意 worker** 的排队任务 | 新增 `mustOwnedPendingTask`，先在本 worker 队列里匹配 |
| 14d | `common/pathutil.go:15` | `ResolveWorkingDir` 对绝对路径原样采纳并 `MkdirAll`；`workingDir` 可来自模型输出（`create_worker`），**模型传 `/` 或 `C:\` 即让文件工具读写整个文件系统** | 新增 `IsForbiddenWorkingDir()`：拦截文件系统根、盘符根、系统敏感目录、家目录凭据目录（~/.ssh/.aws/.gnupg），越界回退工作区并记 WARN |
| 14e | `tool/services/tool_context.go:74` | `Resolve` 只做字符串前缀比较，**全程不解析符号链接**，工作区内一条指向 `/etc` 的软链即可绕过整个文件沙箱 | `Clean` 后补 `EvalSymlinks`（目标不存在时回退解析父目录），再做包含性校验 |

**越权验证结果（实机）**：

| 用例 | 结果 |
|---|---|
| 用 B 的路由改 A 的会话标题 | ❌ `403 会话不属于该 worker` |
| 用 B 的路由清空 A 的会话 | ❌ `403 会话不属于该 worker` |
| 用 B 的路由删 A 的会话 | ❌ `403 会话不属于该 worker` |
| 用 A 自己的路由改名 | ✅ 200 正常 |

---

## 四、P2 一般级（15 项，已全部修复）

| # | 位置 | 问题 | 修复 |
|---|---|---|---|
| 1 | `tool/impl/file_tools.go:574` | **glob 星号永不匹配**：先 `QuoteMeta`（`*`→`\*`）再替换 `\*\*`，导致 `*.js` 退化成要求字面 `*.js` → `grep glob="*.go"` 恒返回空 | 改为「通配符→哨兵→QuoteMeta→哨兵还原」；`**/` → `(?:.*/)?`（可命中根目录文件）。已加回归测试 `TestCompileGlobStar` |
| 2 | `tool/impl/file_tools.go:59` | `limit` 只在 `<=0` 时回退，模型传 `limit=10^9` 配大文件即 OOM | 夹取到 `maxLines`（未配时兜底 2000） |
| 3 | `reviewer/impl/default_reviewer_agent.go:270` | `clip` 按**字节**截断，中文/emoji 被切成非法 UTF-8 | 改按 rune 截断 |
| 4 | `web/handler/util.go:115` | `clip` 同样按字节截断；且 `n<=0` 时把所有内容截成空串 | 按 rune 截断 + `n<=0` 原样返回 |
| 5 | `web/handler/worker_query_handler.go:456` | `w.SystemPrompt[:sysRunes/2]` 用 **rune 数当 byte 下标**，中文提示词切乱码，且与同文件 `compressContext` 的 `[]rune` 实现不一致（预览与实际结果不符） | 改为 `string([]rune(...)[:n])` |
| 6 | `reviewer/impl/default_reviewer_agent.go:244` | `splitFinding` 每次调用都 `MustCompile` 两个正则，而它按 finding 逐条调用（每条评审 × 每个评审员） | 提到包级变量 |
| 7 | `studio/impl/studio_service.go:569` | `UpdatePersona` **无条件** `p.OrderNo=orderNo; p.Enabled=enabled`，handler 在字段缺失时传 `0`/`true` → 只改个名字就把排序重置为 0 并强制启用 | 签名改为指针语义（`orderNo *int`, `enabled *bool`），nil 表示不修改；同步更新接口与 handler |
| 8 | `web/services/ctx.go:194` | `readBody` 裸 `io.ReadAll` 无大小限制（仅 upload 单独设了），任意 POST 可被打爆内存 | `NewCtx` 统一 `MaxBytesReader`（32MB），失败记 WARN |
| 9 | `web/impl/server.go:38` | `http.Server` 未设任何超时，Slowloris 慢头攻击可长期占用连接 | 补 `ReadHeaderTimeout`/`ReadTimeout`/`IdleTimeout`/`MaxHeaderBytes`；**刻意不设 WriteTimeout**（会切断 SSE） |
| 10 | `mcp/impl/mcp_registry.go:67` | `Start()` 全程持 `r.mu` 做 Connect + ListTools 网络 IO（每台可达数十秒），期间 `AllTools`/`Status`/`Stop` 全部阻塞 | 锁内只做状态判定与占位，IO 全部移到锁外，逐台完成后短临界区写回 |
| 11 | `mcp/impl/http_transport.go:125` | `Notify` 用零值 `http.Client`（**无 Timeout**），而 `Connect` 握手时必调它、`Start()` 又同步调用 → 不响应的 MCP 服务器永久挂住服务启动 | 设 10s 超时 |
| 12 | `common/debuglog.go:52` | 每条 `Event` 都 `MkdirAll` + `OpenFile` + `Close`（3+ 次 syscall），而 agent 单轮循环里这是高频调用 | `sync.Once` 建目录 + 按 sessionID 缓存文件句柄；新增 `Close()` |
| 13 | `jsonx/jsonx.go:404` | `float64 → int64` 无范围校验，JSON 中 `1e30`/NaN/±Inf 转成未定义垃圾值，污染 token 统计与 offset/limit/timeout | 新增 `floatToInt64()`：非有限值或超范围返回转换失败 |
| 14 | `bg/impl/...:246` | `WaitFor` 每次迭代新建 `time.After(150ms)`，等 30s 留下约 200 个 Timer 直到各自超时才回收 | 改用单个复用 `Ticker` |
| 15 | `bg/impl/...:309` | `lineWriter.Write` 无上限缓冲，子进程输出不带换行的超长行时 `outputCap` 保护完全失效 | 加 1MB 行缓冲上限，超限截断并落库 |

---

## 五、P3 建议级（3 项，已修复）

| # | 位置 | 问题 | 修复 |
|---|---|---|---|
| 1 | `bg/impl/...:190` | `reap()` 只回收已结束任务，**running 任务永不回收**；且无每会话并发上限，模型循环调用 `run_in_background` 可无限拉起常驻进程 | 新增每会话并发上限 16（超限时返回 failed 任务记录而非 nil，保证调用方不 panic） |
| 2 | `memory/impl/sqlite_memory_store.go:137` | `persist` 每条消息都执行一次 `CountBySession` 全表 COUNT（N+1），且 `Touch` 错误被 `_ =` 静默吞掉 | 改内存增量计数（Clear 时失效）；Touch 失败记 WARN |
| 3 | `web/handler/file_handler.go:101` | `filesRead` 无条件 `os.ReadFile` 整文件，大文件吃满内存并整包塞进 JSON | 加 8MB 上限，超限只回前 8MB 并标注 `truncated` / `totalSize` |

---

## 六、新增基础设施文件

| 文件 | 用途 |
|---|---|
| `web/services/cors.go` | CORS 来源判定（`CorsOrigin` / `IsTrustedRequest` / `ApplyCors`），仅可信本地来源回显 ACAO |
| `common/netsafe.go` | SSRF 防护：`IsBlockedHost` / `IsBlockedURL`，覆盖回环、私有网段、链路本地、IPv6 ULA、云元数据、**十进制/八进制/十六进制 IP 写法**（如 `http://2130706433/`） |
| `mcp/validate.go` | mcp.json 写入入口白名单校验（command 白名单 + url SSRF 校验） |
| `bg/impl/in_memory_background_store_fix_test.go` | P0-1/P0-2 回归测试（已验证能捕获原缺陷） |
| `tool/impl/file_tools_glob_test.go` | glob 星号匹配回归测试 |

---

## 七、修复后验证

### 静态检查

```
go build ./...    ✅ 通过
go vet ./...      ✅ 无告警
go test ./...     ✅ 13 个包全绿（-count=1 无缓存重跑）
```

> 注：`-race` 需启用 cgo，本机无可用 C toolchain，未能执行；并发修复已通过代码审查 + 单测定向覆盖。

### 实机验证（端口 18100，真实 HTTP 请求）

| 验证项 | 方法 | 结果 |
|---|---|---|
| **死锁修复** | 构造 1 条 user 消息 + 25 条 `task_id` 为空的旧回复 → 调删除任务接口 | ✅ **0.39s 返回**（修复前永久挂死），DB 校验剩余 0 条消息 / 0 个 task，返回 `messages=26` |
| **task_id 映射** | 读会话消息接口 | ✅ 6/6 条 `taskId` 非空（修复前恒为空） |
| **密钥脱敏** | 建带真实 key 的 worker → GET 详情 | ✅ 返回 `sk-S****7890`，`apiKeySet=true`，明文零泄露 |
| **CORS 收敛** | 三种 Origin 场景 | ✅ 本地回显 / 外部不回显 / 无 Origin 正常 |
| **MCP 白名单** | 4 组恶意配置 | ✅ 全部按预期拦截，合法 npx 放行 |
| **越权防护** | 4 组跨 worker 访问 | ✅ 3 组越权 403，1 组正常路径 200 |
| **服务启动** | 编译后启动 | ✅ 正常，14 个工具、7 个探针挂载完成 |

---

## 八、遗留问题与后续建议（未修复，需决策）

以下问题在本次审查中被识别，但**因涉及产品行为变更或风险较高而未自动修改**，建议单独排期：

| 优先级 | 位置 | 问题 | 建议 |
|---|---|---|---|
| 高 | `tool/impl/terminal_tools.go:17` | 终端命令 `denyList` 只有 5 条字面量 + `strings.Contains` 匹配；`rm  -rf /`（双空格）、`rd /s /q C:\`、`curl\|sh` 全部绕过，黑名单形同虚设 | 改为白名单 + shell 词法解析后按 argv 首 token 判定；或引入 `mvdan.cc/sh` 做 AST 级判定 |
| 高 | `tool/browserexec/url_safety.go:12` | `blockedURLs` 仅 5 个字面量且是**对代码文本静态扫描**，`http://[::1]:8080` 等写法即绕过；浏览器本身可访问全部内网 | 改为运行时解析 IP 后按网段判定，复用 `common.IsBlockedURL` |
| 高 | `mcp/impl/stdio_transport.go:148` | 写 stdin 时持有 `t.mu`，子进程不消费时管道写满（64KB）即阻塞，而 `pump`/`Close` 都要抢同一把锁 → 大 payload `tools/call` 可致 MCP 连接死锁 | 引入独立写锁 `wmu`，或把写操作放专用 writer goroutine |
| 中 | `internal/studio/impl/studio_service.go:414` | 级联删除（verdicts→artifacts→cycle、messages→chat_log→tasks）全部裸 `db.Exec` 串行，中途失败留下孤儿数据 | 用 `db.BeginTx` 包住整个级联 |
| 中 | `dao/impl/datasource.go:397` | `DB()` 把裸 `*sql.DB` 暴露给 `reviewer/dao`，完全绕过 `DataStore.mu` 串行化契约，该包内无任何 rows 嵌套保护 | 改为暴露受控执行器 `Exec(func(*sql.DB) error) error` |
| 中 | `web/services/sse.go:53` | `Send` 持 `mu` 期间做 `Fprint`+`Flush`，TCP 背压下会阻塞 agent 发布 goroutine，慢客户端可拖停整轮对话 | 改单写 goroutine + 有界队列，发布者只做非阻塞入队 |
| 中 | `config/aimgmt.go:548` | `UpdateConfig` 落盘白名单漏了 `ai.agent.modelRetryCount`，用户改完热更新生效、**重启即丢失** | 补入白名单；更稳妥是让白名单由 `fields` 自动生成 |
| 低 | `internal/web/handler/studio_handler.go:228` | `UpdatePersona`/`DeletePersona`/`updateReviewer` 忽略路径里的 studioId，可用 B 工作室的路由改/删 A 工作室的委员 | 在 `FindByID` 之后补 StudioID 归属校验（同文件 `DeleteCycle:707` 已是正确范式） |
| 低 | `internal/agent/guard/stagnation_detector.go:148` | 以字节数 `>300` 判断却按 rune 取首尾 150，中文输出时两切片**重叠**产生重复乱码 | 照 `text_loop_detector.go:100` 的写法，转 rune 后先判长度再截断 |
| 低 | `internal/skill/impl/renderer.go:87` | `wrap` 把 `Name`/`Description`/`Path` 直接拼进 XML 属性且**未转义**，含 `"` 即可闭合属性注入内容到模型上下文 | 做 XML 属性转义或改用 JSON 信封 |

---

## 九、统计汇总

| 分类 | 数量 | 已修复 | 遗留 |
|---|---|---|---|
| P0 阻塞 | 6 | 6 | 0 |
| P1 严重 | 14 | 14 | 0 |
| P2 一般 | 15 | 15 | 0 |
| P3 建议 | 3 | 3 | 0 |
| 后续建议 | 10 | 0 | 10（需决策） |
| **合计** | **48** | **38** | **10** |

**涉及文件**：修改 36 个、新增 5 个，共 41 个。
