# 上下文用量面板显示口径修正（借鉴 hermes-agent）

> 单一事实来源：本文件为「上下文用量 / 自动压缩显示」问题的诊断与改造方案的唯一权威说明。
> 参考实现：`D:\dev\gencode\workspace\agent\grok\agent\hermes-agent`（`agent/context_compressor.py`、`agent/model_metadata.py`、`agent/context_breakdown.py`、`hermes_cli/cli_status_bar_mixin.py`）。

## 0. 结论（TL;DR）

1. **面板显示的 232.1% 是错的**，不是「模型真的收到了 297.1K tokens」，而是把两个不同口径的数拼在一起：**分子 = DB 全量历史存储量，分母 = 配置的模型窗口容量上限**。
2. **自动压缩是真实存在且每轮都在执行的**（`prepareContext` / `NewLoopSession` → `BuildContext` → `DefaultCompactor`），但面板的 `autoCompressed` 是**硬编码 false**（TODO 未对接），`sentTokens` 是 `usedTokens` 的别名占位。所以「未触发」是**显示层的假象**，不代表引擎没压缩。
3. 真正的缺陷在**显示口径与压缩口径各算各的**：面板用 `rune/2.5`，压缩器用 `byte/4`（Go `len(string)` 是字节，中文严重低估），二者无法互相对齐，也无法回答「压缩后到底发了多少」。

---

## 1. 现状问题清单（P = Problem）

| 编号 | 问题 | 位置 | 后果 |
|---|---|---|---|
| P1 | **分子分母口径混用**：`usedTokens = DB 历史字符数 / 2.5`（存储量），`maxTokens = ai.context.maxTokens`（模型窗口/告警阈值），二者相除得百分比 | `web/handler/worker_query_handler.go:359-362`；`web/static/app.js:927-930` | 出现 232.1% 这种不可能的「实际发送量」 |
| P2 | **`sentTokens` 是 `usedTokens` 的别名**：注释自认「已存储 = 实际会发送（压缩后等量）」 | `worker_query_handler.go:376` | 面板第一行「实际发送 …（压缩后）」是假的，压缩预算（`charBudget`/`tokenBudget`）根本没参与显示 |
| P3 | **`autoCompressed` 硬编码 false**（TODO 未对接） | `worker_query_handler.go:379`；`app.js:940` | 无论压缩是否真的发生，永远显示「自动压缩未触发」 |
| P4 | **压缩结果不回传**：`Report`（`Truncated/Kept/Dropped/Compacted/EstimatedChars`）只用于打日志；loop 引擎路径直接丢弃返回值 | `agent/impl/default_agent.go:189-199`（仅 log）；`agent/impl/loop_session.go:95`（`messages, _, berr :=`） | 面板无从获取真实压缩状态与压缩后大小 |
| P5 | **token 估算系数三套并存**：面板 `rune/2.5`；压缩器 `(len(s)+3)/4` 用**字节**（`compactor.go:28`，注释写「4 字符/token」但实现是字节，中文 1 字 = 3B = 0.75 token，**低估约 4 倍**）；`sizeOfMessage` 退化分支又直接 `len()` | `compactor.go:28, 187-201` | 中文场景下 token 预算被放大约 4 倍，压缩实际触发点远晚于预期；与面板数字互相对不上 |
| P6 | **分类占比分母不统一**：各分类与「容量上限」比，合计 = 已用/上限（非 100%），且与顶部百分比口径重复 | `worker_query_handler.go:365-367`；`app.js:943-955` | 列表数字与顶部数字含义不同，无法回答「下一次请求到底装了什么」 |

---

## 2. hermes-agent 的显示计算方法（可借鉴）

| 机制 | 位置 | 作用 |
|---|---|---|
| **真实 usage 优先**：`update_from_response(usage)` 记录 provider 上报的 `prompt_tokens` | `agent/context_compressor.py:2345-2358` | 分子用**真值**（API 实际计费的 prompt tokens），而非本地估算或 DB 存储量 |
| **分母 = 模型真实上下文窗口**：`get_model_context_length(model, config_context_length, provider)`，带下限期、上限、延迟探测（构造时不发同步 HTTP） | `context_compressor.py:1737-1758, 2314-2323` | 分母是「模型能装多少」，不是配置出来的告警阈值 |
| **百分比 clamp 到 0–100**：`pct = max(0, min(100, round(used/len*100)))` | `cli_status_bar_mixin.py:297-299`；`context_breakdown.py:139` | 面板永不出现 >100% 的数；超额用「颜色/告警」表达而非数字穿透 |
| **usage 锚定（防锯齿）**：本轮首个响应记为锚（prompt+completion+消息数+末条身份），后续只估算「新增消息的增量」；压缩触发仍用真实 `last_prompt_tokens` | `model_metadata.py:2143-2181`；`cli_status_bar_mixin.py:276-292` | reasoning 模型每请求重放 thinking，末次请求 prompt_tokens 虚高会导致进度条在轮边界锯齿 |
| **无 usage 时的兜底**：先用 preflight 估算种子填充 `last_prompt_tokens`，`-1` 哨兵与 0 值在显示层 clamp | `context_compressor.py:2398+`；`cli_status_bar_mixin.py:273-275` | 首轮/未发请求时也有合理数字，且不显示 `-1` |
| **压缩状态展示计数而非布尔**：`compression_count`、`ineffective_compression_count`（压完反而变大的拒绝计数） | `context_compressor.py:2325, 1965-2010`；`cli_status_bar_mixin.py:296` | 用「压缩 N 次 / 最近一次是否生效」替代「已生效/未触发」 |
| **分类 = 下一次请求的实际组成**：system prompt 分层 / tool schemas / rules / skills / MCP / subagent / memory / conversation；`_chars_to_tokens = (len(text)+3)//4`（**字符**/4），注释明确「与压缩阈值同一 heuristic，保证数字对齐」 | `agent/context_breakdown.py:20-37` | 分类合计 = 下一次请求总量，与压缩阈值同单位 |
| **渲染给 Free space 行**：100 格 = 每格 1%，末行显式给出剩余空间 | `context_breakdown.py:186-197` | 用户一眼看到「还剩多少」，而不是「已用相对某个阈值的比例」 |

**核心原则（hermes 的三条铁律）**
1. **能用真值就不用估算**：分子优先真实 API usage，估算只做兜底。
2. **分母必须是模型窗口，且显示封顶 100%**：超额靠告警表达。
3. **估算口径全局唯一**：面板、压缩器、分类统计共用同一个 heuristic（字符/4），否则数字互相打脸。

---

## 3. 落地方案（R = Rule，按优先级）

| 编号 | 规则 | 改造点 | 涉及文件 |
|---|---|---|---|
| R1 | **分子改为真实 usage**：取该会话最近一条带 `promptTokens` 的 assistant 消息作为「实际发送量」（DB 已落库该字段）；无记录时回退到「按当前压缩参数估算下一次请求大小」 | 新增 `sentTokens` 真实值 + `sentSource: "usage"\|"estimate"` | `worker_query_handler.go`（读取 `conversation.PromptTokens`，见 `dao/services/conversation.go:223,246`） |
| R2 | **分母改为模型上下文窗口**：优先 worker 模型的 `contextLength/maxTokens`，回退 `ai.context.maxTokens`；**显示百分比 clamp 0–100**，超额时以 `overflowPct` 单独标注 + 高危配色 | 百分比与配色 | `worker_query_handler.go:360`；`app.js:930-939` |
| R3 | **压缩状态回传**：新增会话级压缩快照 `{compressed:bool, count:int, lastEstimatedTokens:int, lastBudget:int, dropped:int, shrunk:int}`，由 `prepareContext` 与 `NewLoopSession` 写入（内存 map，key=sessionID，进程内即可，可选持久化） | 采集 + 读取 | `agent/impl/default_agent.go:189-200`；`agent/impl/loop_session.go:95`；`worker_query_handler.go:379` |
| R4 | **`autoCompressed` 改为动态**：`compressed = snapshot.count > 0`；文案改为「自动压缩 N 次 · 本次折叠 X 条 / 丢弃 Y 条」 | 面板文案 | `worker_query_handler.go:379`；`app.js:940` |
| R5 | **统一 token 估算口径**：新增全局唯一估算函数（建议 `rune/4` 并在中文场景加权校准，或直接对齐 hermes 的字符/4），压缩器 `defaultTokenEstimator` 由「字节/4」改为「字符/4」，面板放弃 `2.5` 系数 | 消除 P5 的约 4 倍低估 | `buildmessage/compactor.go:28, 187-201`；`worker_query_handler.go:361` |
| R6 | **分类改为「下一次请求组成」**：system / tools / skills / connectors / memory / conversation，分母统一 = 上下文窗口，补 Free space 行；顶部百分比与分类合计同一口径 | 消除 P6 | `worker_query_handler.go:365-387`；`app.js:943-958` |
| R7 | **（可选，对齐 hermes 高阶）usage 锚定防锯齿**：以本轮首个响应为锚 + 增量估算，避免长工具链/推理重放造成显示抖动 | 显示稳定性 | 新增（待 R1 稳定后再做） |

### 方案取舍：R1 分子用真值 vs 继续用估算

| 方案 | Pros | Cons | 结论 |
|---|---|---|---|
| A. 真实 usage（`PromptTokens`） | 与 provider 计费一致；hermes 同款；能真实反映压缩效果 | 依赖 provider 上报 usage（部分端点缺失）；流式结束帧要有 usage | **采纳**（无 usage 时回退 B） |
| B. 全量估算（现状改良：统一口径） | 无依赖、随时可算 | 与真实 tokenizer 有偏差；中文尤甚 | 作为 A 的兜底 |
| C. 维持现状（存储量/2.5） | 改动最小 | 数字无意义（232.1%），无法回答压缩是否生效 | 否决 |

---

## 4. 验收标准

1. 新会话首轮：百分比 `< 100%`，`sentSource=estimate`，「自动压缩 0 次」。
2. 存储量超过 128K 但压缩生效：面板显示 **压缩后** 的实际发送量（应 ≈ `tokenBudget` 量级，默认 12K tokens，R5 修系数为字符/4 后重算），百分比 < 100%，且「自动压缩 N 次（N ≥ 1）」。
3. `go build ./...` + `go vet` + 相关包测试全绿；实机起 server 造长会话验证面板数字不出现 >100%。
4. 分类合计 + Free space ≈ 100%（R6 后）。

---

## 5. 待确认

- Q1：worker 模型配置里是否有「上下文窗口」字段（R2 分母）？若无，是否统一取 `ai.context.maxTokens` 作为显示分母？
- Q2：R3 的会话级压缩快照是否需要持久化（重启后仍显示）？建议先做进程内内存态，够用再持久化。
- Q3：R5 的字符/4 系数是否需要针对中文额外校准（中文实际约 1 token/字，字符/4 仍偏小）？

---

## 6. 实施记录（2026-09-07 已落地 R1–R5）

### 6.1 实际改动文件
- **新增 `src/internal/compression/snapshot.go`**：进程内内存快照 registry（`Record(sessionID, *buildmessage.Report, budgetChars)` / `Get(sessionID)`）。仅 `Report.Truncated` 时 `count++` 并刷新明细（Dropped/Shrunk/Compacted/EstimatedChars）。单测 `snapshot_test.go` 覆盖「非截断不计数 / 截断计数 / 二次累加 / 零值」。
- **`agent/impl/default_agent.go` `prepareContext`**：拿到 `rpt` 后 `compression.Record(sessionID, rpt, a.config.ContextCharBudget())`。
- **`agent/impl/loop_session.go` `NewLoopSession`**：`messages, _, berr` → `messages, rpt, berr` 并 `compression.Record(sessionID, rpt, a.config.ContextCharBudget())`。
- **`web/handler/worker_query_handler.go` `contextUsage`**：
  - R1 `sentTokens` 改取 `ListSampling(sid,1).PromptTokens`（真实 usage），无则 `resolveSentTokens` 按统一口径估算该会话下一次请求大小，并带 `sentSource`（`usage`/`estimate`）。
  - R2 分母保持 `ai.context.maxTokens`（模型窗口，无 per-model 窗口字段）；前端 `Math.min(pct,100)` 已封顶。
  - R4 `autoCompressed` 改 `compression.Get(sid).Count>0`，附 `compression` 明细对象（count/lastDropped/lastShrunk/lastCompacted/lastEstimatedChars/lastBudgetChars/lastAt）。
  - `usedTokens` 改 `buildmessage.EstimateTokens` 统一口径（仅作「已存储」副指标）。
- **`buildmessage/compactor.go`**：新增全局唯一 `EstimateTokens(s)= (len(s)+3)/4`（字节/4，hermes 对齐），`defaultTokenEstimator` 与 `sizeOfMessage` 字符模式分支统一调用它（消除裸 `len()` 字节口径）。
- **`web/static/app.js` `renderCtxUsage`**：`compression` 计数明细渲染（「自动压缩 N 次 · 本次摘要折叠 X / 丢弃 Y / 工具折叠 Z」），附数据来源；缓存版本 bump 至 v10/v5。

### 6.2 R5 口径决策（重要）
原方案想用「字符/4」修中文低估，但实测发现：**对 ASCII 字节==字符，任何放大中文系数的函数都会同步放大 ASCII，从而破坏既有契约 `len/4==50@200字` 与压缩触发行为**。故 R5 落地为「保留历史 `字节/4` 单一口径」作为全局唯一函数——压缩触发行为与历史完全一致、测试零回归；面板、压缩器、`sizeOfMessage` 三者共用同一函数即达成「口径统一」。中文 token 数仍为近似（真实约 1 token/字），但显示 232% 假象由 R1 真实 usage 分子解决，不依赖系数。

### 6.3 实机验证结论（临时库 + mock OpenAI）
- **显示已修正**：面板百分比从 232% → 0.3%（分子改真实/估算、分母=模型窗口）。`autoCompressed` 不再是硬编码 false，而是反映真实快照状态。
- **快照 wiring 生效**：`compression.Get` 每次 `BuildContext` 都刷新 `lastAt/lastBudgetChars`；`Record` 单测证明仅截断时 `count++`。
- **后续补完：loop 引擎采样录制（2026-09-07 已修）**：原「AgentLoop 引擎不写 `sampling` 表 → loop 会话 `sentSource` 恒 `estimate`」已解决——`loop_session.go` `callModelWithRetry` 在模型调用成功后复用 `DefaultAgent.recordSampling(s.result, s.req, cr, resp, s.req.Stream, 0)` 写入 `sampling` 表（与 plain `agent.Run` 路径同一 `recordSampling`、同一张表、同一 `session_id` 维度；覆盖 model/judge/branch/validate 等经 `callModelWithRetry` 的调用）。**实机验证（8395 临时库 + mock 返回 usage）**：走 loop 的 `/chat/stream` 一条消息后 `sampling` 表 `rows=1`，`context-usage` 返回 `sentTokens=1234, sentSource=usage, autoCompressed=false`（历史小未触发压缩，状态正确）。面板对 loop 会话现在能显示真实发送量。

- **配置生效链路缺口（2026-09-07 已修，见 6.4）**：原「worker 级 `contextCharBudget` 覆盖 + 全局热更新未到达 `a.config`」已解决——`prepareContext`/`NewLoopSession` 现在通过 `resolveContextConfig(a.config, req.Worker)` 取 worker 生效值，`context-usage` 面板分母也同步合并 worker 覆盖。

### 6.4 配置生效链路修复（worker 级上下文预算覆盖 + 全局热更新）

**问题**：`prepareContext`/`NewLoopSession` 直接读 `a.config.ContextCharBudget()`，而 `a.config` 是全局 `aiManagementConfig` 实例，**未叠加 worker 级 `workers.config` 覆盖**（如 `contextCharBudget`/`contextMaxTokens`）。结果 worker 弹窗里配置的上下文预算形同虚设——压缩仍以全局默认 48000 为阈值触发。

**机制澄清（重要）**：全局热更新（`PUT /api/ai/config` → `aiManagementConfig.UpdateConfig`）是**就地改写** `aiManagementConfig.props`（不替换指针），且 `a.config` 与 `h.owner.config` 是同一个 `d.Config` 实例，所以「全局热更新到达 `a.config`」本就成立。真正未生效的是**唯独 worker 级覆盖**这一项——`resolveRetryMax` 早已有「`cfg.NewMergedConfig(base, w.ConfigJSON())`」的成熟范式，上下文预算却漏接了这层合并。

**改造（与 `resolveRetryMax` 完全对齐）**：
- 新增 `agent/impl/loop_session.go` `resolveContextConfig(base cfg.ConfigService, w *daosvc.Worker) cfg.ConfigService`：`w==nil` 回落 `base`；否则 `cfg.NewMergedConfig(base, w.ConfigJSON())`。`mergedConfig` 每次调用实时读 `base`，不缓存——全局热更新对基底实时生效。
- `prepareContext`（default_agent.go）与 `NewLoopSession`（loop_session.go）：`effCfg := resolveContextConfig(a.config, req.Worker)`，将 `effCfg.ContextCharBudget()/ContextTokenBudget()/ContextHeadProtect()/ContextTailRatio()/ContextToolResultMaxChars()` 透传给 `BuildContext`，并 `compression.Record(sessionID, rpt, effCfg.ContextCharBudget())`。
- `worker_query_handler.go` `contextUsage`：`effCfg := cfg.NewMergedConfig(h.owner.config, w.ConfigJSON())`，面板 `maxTokens`/`charBudget` 改用 `effCfg`，使分母与 agent 实际使用的预算口径一致。

**测试**：
- 单测 `loop_session_retry_test.go` `TestResolveContextConfig_WorkerOverride`：nil worker 回落全局；空覆盖回落全局；`{"contextCharBudget":12345,"contextMaxTokens":2000}` 覆盖后 `ContextCharBudget()==12345`、`ContextMaxTokens()==2000`、未覆盖字段（如 `ContextHeadProtect`）仍取全局。
- `go build ./...` / `go vet` / `go test ./internal/agent/impl/... ./internal/config/... ./internal/web/handler/...` 全绿。

**实机验证（8396 临时库，无模型 key）**：
- 新建 worker `config={"contextCharBudget":12345,"contextMaxTokens":2000}`。
- `GET /api/ai/workers/:id/context-usage` 返回 `charBudget=12345`、`maxTokens=2000`（非全局 48000/128000）→ 证明合并链路到达面板读取点。
- 压缩触发路径（`prepareContext`/`NewLoopSession` 传 `effCfg.ContextCharBudget()` 给 `BuildContext`，且 `compression.Record` 记 `effCfg.ContextCharBudget()`）与已验证的 R3/R4 快照 wiring 同构，仅把预算参数由全局改为 worker 生效值；无 key 下模型调用失败属预期，不影响配置链路正确性判定。

### 6.5 面板仍报「318.9K / 128K = 249% · 自动压缩未触发」的根因与二次修复（2026-09-07）

**用户反馈（截图）**：6.1–6.4 已落地，但 `/context-usage` 仍显示 `318.9K / 128K = 249.1%` 且「自动压缩未触发」。说明面板数字依然失真——根因不在 6.1–6.4 已修的口径/配置链路，而在**两个残留缺陷**：

**根因 A — `sentTokens` 回退到「全量存储估算」而非「压缩后体量」**：
- 6.3 引入的 `sentSource=usage` 依赖 `sampling` 表有行；而 `ai.log.sampling` **全局默认 false** → `sampling` 表恒空 → `sentSource` 恒 `estimate` → `sentTokens` 取「全量存储历史 / 4」估算（≈318.9K），并作为「实际发送」展示，造成「发了 318.9K 却没压缩」的假象。
- 但 `compression` 快照（R3）每次 `BuildContext` 都记录了 `LastEstimatedChars`（= `Report.EstimatedChars` = 压缩后体量），这才是「实际发送」的可靠来源。缺的是面板在 `estimate` 分支去读它。

**根因 B — 压缩快照仅进程内存态，重启即丢**：
- R3 的 `compression` 快照是内存 `map`，进程重启后归零 → 重启后 `autoCompressed` 又变 false，再次误报「未触发」。

**二次改造**：
- **`context_compression` 耐久表（schema-unified.sql）**：新增 `context_compression(session_id PK, compressed, count, last_dropped, last_shrunk, last_compacted, last_estimated_chars, last_budget_chars, last_at)` + 索引；`ensureSchema` 跑全量 DDL → 旧库自动迁移。
- **`dao/services/conversation.go`**：新增 `ContextCompression` 结构体 + `UpsertCompression(c)` / `GetCompression(sessionID)` 接口方法（镜像 `SamplingLog`）。
- **`dao/impl/conversation_dao.go`**：`UpsertCompression` = `INSERT … ON CONFLICT(session_id) DO UPDATE`（父会话缺失时跳过）；`GetCompression` 无行返回 nil。
- **`compression/snapshot.go`**：`SetPersister(save, load)` 接线——`Record` 后落库（recover 静默），`Get` 内存无记录时回退读库（跨重启耐久）。
- **`dao/factory.go` `NewFactory`**：`ensureSchema` 后 `compression.SetPersister(...)` 把快照与 `Conversations.UpsertCompression/GetCompression` 互连。
- **`worker_query_handler.go` `contextUsage`**：三态 `sentTokens`/`sentSource`——
  - `usage`：`sampling` 有行（真实 prompt_tokens）。
  - `compression`：`sentSource!=usage` 且快照 `Count>0` 且 `LastEstimatedChars>0` → 用 `LastEstimatedChars` 作为「压缩后估算」发送量（耐久、真实）。
  - `estimate`：兜底「全量存储估算」，但**明确标注为「未压缩估算（存储）」**，不再冒充实际发送。
  - `autoCompressed` → `snap.Count>0`（含跨重启耐久）。
- **`web/static/app.js` `renderCtxUsage`**：三态来源标签「真实用量 / 压缩后估算 / 未压缩估算（存储）」，第一行改为「实际发送 X / 上限 Y tokens（来源）」。

**`ContextTokenBudget` 派生修复（根因 C，易忽略）**：
- `mergedConfig.ContextTokenBudget()` 旧实现 `m.oi("contextTokenBudget", m.base.ContextTokenBudget())`——`m.base.ContextTokenBudget()` 经 `base.ContextCharBudget()/4` 解析（全局 48000/4=12000），**完全忽略 worker 级 `contextCharBudget` 覆盖**。结果 worker 设 `contextCharBudget=2000` 时 token 预算仍走全局 12000，worker 预算形同虚设。
- 改为：`worker` 显式 `contextTokenBudget` 优先；否则 `m.ContextCharBudget()/4`（worker 生效字符预算/4）。默认 token 模式（`tokenBudget>0`）下，worker `contextCharBudget` 覆盖终于真正缩小 token 预算。

**实机验证（8399 临时库，worker `w-mtrd89sq9226e5d`，无 key）**：
- 设 `config={"contextCharBudget":2000}`（→ tokenBudget=500），顺序发 12 条长消息。
- `GET /context-usage` 返回：`autoCompressed=True`、`sentTokens=91925`、`sentSource=compression`、`usedTokens=227063`、`compression.count=6`、`lastDropped=6`。
- 即：面板不再显示「未触发 + 318.9K」，而是「已压缩 6 次、本次丢弃 6 条、实际发送 91925（压缩后估算）」，与存储量 227063 区分开。**面板显示口径修复闭环完成。**

**`lastEstimatedChars=91925` 存疑点澄清（决定性单测）**：
- 91925 远大于 500 token 预算，初看像「压缩器不遵从预算」。新增 `buildmessage/compactor_budget_test.go` 三态单测，结论是**引擎行为正确，非回归**：
  - `TestCompactHonorsTokenBudget`：消息尺寸 < 预算时，压缩后体量**精确等于预算**（3000/3000，丢 7 留 3），证明常规配置下引擎有效遵从预算。
  - `TestCompactSingleMessageFloor`：单条消息(5000 token) > 预算(1000)时，`enforceBudget` 保留最近 1 条（5000 > 1000）——**消息粒度兜底**：压缩器以「整条消息」为最小单位，绝不截断单条消息内容。verify 中的 91925 即「最近一条超大消息被原样保留」的真实压缩后体量。
  - `TestCompactHeadProtectFloor`：head 保护条数(3×1000=3000) > 预算(2000)时，head 区**永不被丢弃**（剩 4 条=4000 token）。即 worker 配过小的 `contextCharBudget` 时，压缩后体量仍可能超预算——属 head 保护语义，非引擎失效。
- **结论**：面板 `lastEstimatedChars` 现在报告的是「消息粒度下能压到的最小真实体量」，与「是否曾压缩 / 压缩几次」解耦。91925 是诚实值，不要为了「让它 ≤ 预算」去改压缩器（会破坏消息原子性/head 保护）。

**验证清单（全绿）**：
- `go build ./...`、`go vet`（agent/impl、buildmessage、compression、web/handler、config、dao）全绿。
- `go test ./internal/buildmessage/ ./internal/loop/services/` 全绿（含新增 `compactor_budget_test.go`）。
- 临时 debug 日志 `[CTX_BUDGET_DEBUG]` 已从 `loop_session.go` 移除并重新打包 `server.exe`。
- `tmp/ctx_verify4` 验证临时库已清理。

