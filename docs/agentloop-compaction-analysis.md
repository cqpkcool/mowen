# agentloop 上下文压缩逻辑深度分析与优化方案

> 文档版本：v1.0
> 分析日期：2026-09-11
> 分析对象：`mowen-go-v` 的 agent loop 上下文压缩链路（`src/internal/buildmessage` + `src/internal/agent/impl`）
> 参考项目：`D:\dev\gencode\workspace\agent\grok\agent\{grok-build, pi, opencode, hermes-agent, codex}`
>
> **核心议题**：压缩后导致「任务重复执行」的 bug（同一交付物被从零重建 N 次）的根因与根治方案。

---

## 0. TL;DR（结论先行）

| # | 结论 | 严重度 |
|---|---|---|
| C1 | **压缩触发阈值严重偏低**：实际生效预算 `= charBudget/4 = 12000 token`，触发点 10200 token，仅为模型窗口（128k）的 **8%**。长任务被过度压缩 → 失忆机会成倍放大。 | **P0** |
| C2 | **摘要提示词是无结构的一段话**，缺少 grok-build 的 9 段骨架（尤其缺 `Current Work` / `Pending Tasks` / `Next Step`），摘要天然丢进度。 | **P0** |
| C3 | **`fullReplace` 不跨压缩保留原始用户意图**（grok-build 的 `<user_queries>` 只在 `structuralCompact` 路径有）。多轮任务第 2 次压缩后，最初需求与约束即丢失。 | **P0** |
| C4 | **工作台账覆盖严重不足**：白名单 5 项中 `edit_file`/`apply_patch` 是**死条目**（仓库无此工具），实际只覆盖 3 个；39 个注册工具中 ≥25 个有副作用（含 `run_terminal_cmd`、`create_dirs`、`create_worker`、全部媒体产出工具）**全部裸奔**。 | **P0** |
| C5 | **`todo_write` 的进度状态从未重注入上下文**。任务清单存在 DB 里，压缩后模型看不到「已完成 7/10，下一步是 8」。 | **P0** |
| C6 | **摘要器「一次失败即永久熔断」**（`disabled=true` 不可逆），此后全程退化为 `structuralCompact`——而结构压缩是**丢旧消息**的路径，正是失忆放大器。 | **P1** |
| C7 | **`ledgerMaxFiles=40` 溢出时丢最旧**（`order[omitted:]`），而最旧的往往正是主交付物。 | **P1** |
| C8 | `fitForSummarizer` 段 1 是 O(n²)（循环内全量重算 `sizeList`），且「丢最旧」会优先丢掉原始请求。**当前因预算错配而休眠，但 P0-1 落地即被激活**。 | **P1** |
| C9 | 无「压缩→重复执行」的**闭环检测**。仅有 token 比例护栏，无法察觉模型正在重做已完成的工作。 | **P2** |

**根治思路**：把「防重复」从「靠 LLM 摘要碰运气保留」升级为 **确定性四件套**——
`(原始用户意图) + (副作用账本：文件 + 非文件) + (TODO 进度快照) + (当前轮工作窗口)`，
并把**压缩触发点从 8% 窗口修正到 ~85% 窗口**，让压缩从「每 8 轮必做」变成「长任务才做」。

---

## 0.1 实施状态（2026-09-11 已落地：代码已改 + 单测已补）

| 方案 | 状态 | 主要改动点 |
|---|---|---|
| **P0-1** 压缩预算与窗口挂钩 | ✅ | `config/aimgmt.go`+`merged.go` 回退链改为 `显式 > maxTokens×0.85 > charBudget/4`；properties 补历史坑注释 |
| **P0-2** 结构化摘要提示词 | ✅ | `context_summarizer.go` 9 段模板；`summaryMaxTokens` 2000→4000 |
| **P0-3** 副作用账本 | ✅ | `work_ledger.go` 删死条目 `edit_file`/`apply_patch`；新增 `create_dirs`/`create_worker`/`create_role_preset`/`browser_exec`/17 个媒体工具/`run_terminal_cmd` 命令解析；溢出改「保头 15 + 保尾 25」；新增 `[已读文件]` 清单 |
| **P0-4** TODO 进度快照 | ✅ | 新增 `todo_ledger.go`，注入 `[任务进度]`（状态排序 in_progress→pending→completed） |
| **P0-5** 跨压缩保留原始意图 | ✅ | 新增 `user_queries.go`，注入 `[原始需求]` 独立块；兼容 structuralCompact 的 `<user_queries>` 内嵌块 |
| **P1-1** 摘要器熔断改冷却 | ✅ | `llmSummarizer` 改为「连续失败 3 次 → 冷却 60s」，删除不可逆 `disabled` |
| **P1-2** 周期压缩与真实需求解耦 | ✅ | 新增 `ai.context.compactMinNewTokens=4000`；`compactState.lastCompactTokens` 作基线 |
| **P1-3** fit ladder 改 O(n) + 保护首条 user | ✅ | `fitForSummarizer` 倒序递减去 O(n²)；段 1 丢最旧后强制补回首条 user |
| **P2-1** 重复重建闭环检测 | ✅ | 新增 `repeat_guard.go`（**只观测 + 台账警示，绝不终止**） |
| **P2-2** 压缩审计字段 | ✅ | `Report` 新增 `ReadFiles`/`TodoItems`/`UserQueriesKept`/`SummaryInputTrimmed`/`SummaryChars`/`LedgerFilesBefore`/`RepeatSuspects`，并接入 `context_compact` 事件 |

**⚠️ 相对文档的 1 处主动偏离**：P0-1 未采用 properties 硬编码 `tokenBudget=108800`，而改为**按 `maxTokens×0.85` 推导**。
理由：硬编码会让 worker 级 `contextMaxTokens` 覆盖失效（32k 窗口模型会被 128k 的默认预算撑爆）；
按窗口推导可自动适配，已由 `TestContextTokenBudget_RespectsSmallWindow` 守护。

**验证**：`go build ./...` + `go vet ./...` + `go test ./...` 全绿；`go build -o ../server.exe ./cmd/server` 通过（go:embed）。

---

## 1. 现状架构

### 1.1 模块与调用链

```
                          ┌──────────────────────────────────────────┐
  会话启动                │ NewLoopSession  (loop_session.go:74)     │
                          │  LoadContext → BuildContext（压缩一次）   │
                          └──────────────────┬───────────────────────┘
                                             │
  每轮模型调用前           ┌──────────────────▼───────────────────────┐
                          │ ModelStep (loop_session.go:272)          │
                          │   maybeCompactContext()  ← 运行期压缩     │
                          │   hasUserMessage 兜底 (:289)             │
                          │   buildChatRequest → BuildRequest（不压） │
                          └──────────────────┬───────────────────────┘
                                             │
                          ┌──────────────────▼───────────────────────┐
                          │ OptimizedBuilder.BuildContext            │
                          │   (optimized_builder.go:29)              │
                          │   Compact() → normalize()                │
                          └──────────────────┬───────────────────────┘
                                             │
                          ┌──────────────────▼───────────────────────┐
                          │ DefaultCompactor.Compact                 │
                          │   (compactor.go:126)                     │
                          └────────┬────────────────────┬────────────┘
                                   │                    │
                    fullreplace    │                    │   headtail / 摘要器不可用
                          ┌────────▼─────────┐   ┌──────▼──────────────┐
                          │ fullReplace:183  │   │ structuralCompact   │
                          │  fit ladder      │   │      :404           │
                          │  LLM 摘要        │   │  head/tail/middle   │
                          │  recentWorkTail  │   │  splitForResummary  │
                          └────────┬─────────┘   └──────┬──────────────┘
                                   │                    │
                                   └─────────┬──────────┘
                                             │
                                  attachWorkLedger（两路共用）
                                   (work_ledger.go:321)
```

### 1.2 关键文件清单

| 文件 | 职责 |
|---|---|
| `src/internal/buildmessage/compactor.go` | 压缩引擎本体：`Compact` / `fullReplace` / `structuralCompact` / `fitForSummarizer` / `enforceBudget` / token 估算 |
| `src/internal/buildmessage/work_ledger.go` | 「工作台账」：确定性抽取本会话已产出文件，跨压缩注入（2026-09-10 为修重复执行而加） |
| `src/internal/buildmessage/normalize.go` | 归一化：孤儿工具对修复、合并连续 user、多模态降级、`ensureSystemPrefix` |
| `src/internal/buildmessage/optimized_builder.go` | `BuildContext`（重，含压缩）/ `BuildRequest`（轻，无压缩） |
| `src/internal/agent/impl/context_compact.go` | 运行期触发：`maybeCompactContext`、冷却、比例护栏、配置解析 |
| `src/internal/agent/impl/context_summarizer.go` | LLM 摘要器：提示词、清洗、退化重试、熔断 |
| `src/internal/agent/impl/loop_session.go` | loop 会话：启动时压缩、每轮 `maybeCompactContext`、user 角色兜底 |
| `src/internal/config/resources/ai-default-specs.properties` | 全部默认值（第 47–73 行） |

### 1.3 生效配置（`ai-default-specs.properties:47-73`）

| 键 | 默认值 | 实际生效推导 |
|---|---|---|
| `ai.context.charBudget` | `48000` | 字符预算 |
| `ai.context.maxTokens` | `128000` | 上下文窗口（**仅用于用量显示，不参与压缩预算**） |
| `ai.context.tokenBudget` | **未配置** | → `ContextTokenBudget() = charBudget/4 = 12000`（`aimgmt.go:333`） |
| `ai.context.compactEvery` | `8` | 每 8 轮强制压一次 |
| `ai.context.compactTriggerPercent` | `0.85` | → 触发点 `= 12000 × 0.85 = 10200` token |
| `ai.context.compactMaxReductionRatio` | `0.8` | 压缩后须 ≤ 压缩前 × 0.8，否则放弃 |
| `ai.context.compactMinCompactableTokens` | `5000` | 整段 < 5000 token 不压 |
| `ai.context.compactMinSavedTokens` | `2000` | 已降级为辅助诊断（主护栏是比例） |
| `ai.context.compactMode` | `fullreplace` | 默认整段摘要替换 |
| `ai.context.compactSummarizerBudget` | `0` | 自动（**按窗口推导**）：`ContextMaxTokens() - 2000 - 2048 = 123952 → 夹到 120000`（`aimgmt.go:388`）。<br>⚠️ 注意：只有当请求未带该值时才走压缩器内的 `defaultSummarizerBudget`（= `TokenBudget-4048` ≈ 8000）；loop 与会话启动两条路径**都显式传入了**，故实际恒为 **120000**。 |
| `ai.context.headProtect` / `tailRatio` / `toolResultMaxChars` | `3` / `16` / `4000` | 结构压缩专用 |

---

## 2. 压缩算法详解

### 2.1 触发判定（`context_compact.go:133`）

```
budget = ContextTokenBudget()                    // 12000
threshold = budget × 0.85                        // 10200
est = EstimateMessagesTokens(messages)

over = est > threshold
due  = compactEvery>0 && round - lastCompactRound >= 8

if (!over && !due) return                        // 不压
if (est < 5000) { lastCompactRound = round; return }   // 太小不压

msgs = BuildContext(...)                         // 真正压缩
after = EstimateTokens(msgs)
if (after > est × 0.8) {                         // 比例护栏
    compactFutileRound = round; return           // 放弃并冷却
}
messages = msgs
```

**规则 2.1.1（安全边界）**：压缩点固定在「上一轮工具结果已回喂、本轮模型调用尚未发出」之间，不存在悬空 `assistant tool_calls`。
**规则 2.1.2（零 DB 副作用）**：只改内存 `s.messages`，不动已落库历史。
**规则 2.1.3（失败即放弃）**：builder 报错 / 压完为空 / 没压够 → 一律维持原消息，绝不打断主流程。

### 2.2 `fullReplace`（默认路径，`compactor.go:183`）

```
1. budget = SummarizerInputBudget（实测恒为 120000 token，见下）
2. fitted = fitForSummarizer(src, budget)        // fit ladder 裁到摘要器输入预算
3. summary = Summarizer.Summarize(fitted)         // 空 → 退化 structuralCompact
4. kept = recentWorkTail(src, 0.5)                // 从最后一条 user 起，封顶总量 50%
5. out = [SystemMessage("[历史摘要]\n"+summary)] + kept
6. out = attachWorkLedger(out, src, rpt)          // 注入工作台账
```

#### 2.2.1 fit ladder（`compactor.go:319`）：四级梯子

| 段 | 动作 | 说明 |
|---|---|---|
| 0 | 原样 | `size <= budget` 直接返回 |
| 1 | 丢最旧 | 从 `start=0` 逐条右移直到 `size <= budget`；再跳过 `role=tool` 孤儿 |
| 2 | 截工具 | 超长 tool 结果截到 `budget/4`（下限 200 字符） |
| 3 | 紧急 | 硬缩最旧一条的 Content / Reasoning |

> ⚠️ **段 1 优先丢最旧 = 优先丢原始用户请求**（对单轮长任务，第一条 user 就是唯一的任务说明）。
>
> ℹ️ **当前实际处于「休眠」状态**：压缩在 `est > 10200` 时触发，而摘要器输入预算是 **120000**，
> 二者相差一个数量级 → 段 0「原样」直接返回，段 1/2/3 **默认配置下永远不会执行**。
> 因此**当前失忆的真正来源是第 3 步「LLM 摘要质量」与第 4 步「recentWorkTail 砍半」**，而非 fit ladder 裁剪。
> 但这属于「靠两个独立配置项意外错配才成立」的脆弱平衡：一旦把 `tokenBudget` 调到 128k 量级（如 P0-1 建议），
> 段 1 就会被激活并立刻暴露「丢最旧 = 丢原始请求」的问题 → **P0-1 必须与 P1-3 同时落地**。

#### 2.2.2 `recentWorkTail`（`compactor.go:231`）

```
lastUser = 从后往前第一条 role=user 的下标
start    = lastUser（找不到则 0）
tail     = src[start:]
budget   = sizeList(src) × 0.5
若 size(tail) > budget：从最新往回累计，超出即停（丢最旧、留最新）
兜底：tail 内无 user → 回插最后一条 user
```

> ⚠️ **单轮长任务陷阱**：全程只有 1 条 user（下标 0）→ `start=0` → `tail` 初始 = 全部历史 → 触发 50% 封顶 → **丢掉最旧的 50%，包括任务起点**。

### 2.3 `structuralCompact`（回退路径，`compactor.go:404`）

```
head   = src[0:headProtect]                       // 3 条，且不能停在孤儿 tool 上
tail   = 从末尾回溯至 tailBudget(=16%×budget)，且不能从孤儿 tool 起
middle = src[headEnd:tailStart]
  splitForResummary → (旧摘要, user 查询, feed)
  - 旧摘要：原样保留，**不参与二次摘要**（防「摘要的摘要」退化）
  - user 查询：抽成 <user_queries> 块单独保留
  - feed：仅中段其余 → 送 LLM 摘要
assembled = head + [历史摘要] + middle + tail
enforceBudget(...)                                 // 兜底丢旧（tool 组原子）
attachWorkLedger(...)
```

> ✅ `splitForResummary` 的 `<user_queries>` 保留是本项目的亮点，**但只在 headtail 路径生效**，`fullReplace`（默认路径）没有。

### 2.4 工作台账（`work_ledger.go`）

| 规则 | 实现 |
|---|---|
| 覆盖工具 | `write_file`(新建) / `create_files`(新建) / `search_replace`(改) / `edit_file`(改) / `apply_patch`(改) |

> ⚠️ **实测核对（2026-09-11）**：全仓库注册工具共 39 个（`services.NewBaseTool("…")` 全量扫描）。
> 台账白名单 5 项中，**`edit_file` 与 `apply_patch` 在本仓库并不存在**（仅出现在 `work_ledger.go:34-35` 自身，是**死条目**）；
> 而真实存在且有副作用的 `run_terminal_cmd` / `create_dirs` / `create_worker` / `create_role_preset` **全部未被覆盖**。详见 §5 P0-3。
| 路径提取 | 主源：assistant `ToolCalls.Arguments` 的 `file_path/path/target_file/filePath/filename/target_directory`；备源：tool 结果文本前缀 `已创建 / 已覆盖写入 / 已写入 / 已更新 / 已修改 / 文件 ` |
| 跨压缩 | `ingest()` 解析既有 `[工作台账]` 消息累积计数 |
| 注入位置 | 紧随 `[历史摘要]` 之后，否则置最前 |
| 上限 | `ledgerMaxFiles=40`，溢出时保留**最近 40 个** |
| 文案 | 「⚠️ 下列文件已存在于工作区，请勿重复创建或整份重写；如需调整，先 read_file 查看最新内容，再用 search_replace 做最小增量修改。」 |

**已验证效果**（2026-09-10，会话 `s-mtvp82fe195f1b5`）：修复后 `write_file=1`、`search_replace=9`，压缩后模型先 `read_file` 读回自己的文件再增量改，不再重建。

### 2.5 LLM 摘要器（`context_summarizer.go`）

| 项 | 值 |
|---|---|
| 提示词 | 单段英文，要求保留「key facts / decisions / user constraints / state-changing tool results / pending tasks & next steps」 |
| 模型规格 | `MaxTokens=2000`、`Thinking=false`、`ReasoningEffort=""`、`ImageURLEnabled=false` |
| 清洗 | 去 ``` 围栏、去 `<analysis>…</analysis>`、折叠 3+ 空行 |
| 退化判定 | 清洗后 < 200 字符视为退化，重试（最多 2 次，间隔 3s） |
| 失败处理 | 错误 / 重试耗尽 → `disabled=true` **永久熔断**，退化为结构压缩 |

### 2.6 工具配对与 user 角色保护（三道防线）

| 防线 | 位置 | 作用 |
|---|---|---|
| ① `repairOrphanToolPairs` | `normalize.go:45` | 丢无主 tool 结果；为缺结果的 `tool_call` 补 stub |
| ② `ensureSystemPrefix` | `normalize.go:143` | **不得丢弃**内容不同的 `conv[0]`（那是 `[历史摘要]`，不是过期 system） |
| ③ user 兜底 | `loop_session.go:289`、`context_compact.go`（`ModelStep`） | `!hasUserMessage && UserText!=""` → 补入 user |

> 违反后果：OpenAI 兼容端直接 `HTTP 400 Chat template error: No user query found in messages.` → 整轮 loop 判死。

---

## 3. 「压缩后任务重复执行」根因分析

### 3.1 事故复盘（2026-09-10，已记录于项目记忆）

- 现象：同一份 `solar-system.html` 被**从零重建 4 次**（856 / 933 / 885 / 858 行）。
- 直接成因：`fullReplace` 把「我刚写了哪些文件」一并摘要掉 → 模型失忆 → 把自己刚产出的文件当成「预存的旧文件 / 不存在」→ 从头重建。
- 恶性循环：**重建 → 巨大 tool 结果 → 再次触发压缩 → 再次失忆 → 再重建**。
- 已修：`work_ledger.go` 确定性台账（2026-09-10 落地）。
- 已废弃的错误方案：`guard.DeliverableGuard`（按「同路径写入次数」判交付物稳定并终止）——会把正常的迭代精修误判为重复劳动而腰斩，已整体移除。**判定重复劳动要看「是否重建整个交付物」，不是「同一文件被写了几次」。**

### 3.2 残余根因链（当前代码仍存在的缺口）

```
① 触发过早（预算 12000 vs 窗口 128000）
      ↓  长任务每 8 轮必压一次，压缩频次被放大 ~10 倍
② 摘要提示词无结构（无 Current Work / Pending Tasks / Next Step 骨架）
      ↓  LLM 输出一段「流水账」，读完不知道做到第几步
③ recentWorkTail 单轮长任务退化为「只留最后 50%」，任务起点与中间成果被切
      ↓  实测：est≈10200 触发时，tail 被砍到 ≈5100 token，older 一半直接消失
④ 台账工具覆盖不全（有效覆盖仅 3/39）→ 台账为空 → 零防护
      ↓
⑤ todo_write 进度在 DB 里，从不重注入 → 模型不知「7/10 已完成」
      ↓
⑥ 无原始意图跨压缩保留（fullReplace 路径无 <user_queries>）
      ↓
   模型重推计划 → 重做已完成步骤 / 重建整个交付物
      ↓
   巨大 tool 结果 → 回到 ①
```

> **注**：fit ladder 段 1「丢最旧」当前因预算错配（触发 10200 vs 摘要输入 120000）而休眠，
> 未列入主链；但它是**休眠的雷**——一旦按 P0-1 修正预算就会被激活，故 P0-1 与 P1-3 必须同批落地。

### 3.3 七条残余缺口（按严重度排序）

| 编号 | 缺口 | 位置 | 触发条件 | 后果 |
|---|---|---|---|---|
| **G1** | 压缩预算按 `charBudget/4` 推导，未与 `maxTokens` 挂钩 | `aimgmt.go:333` | 全局默认 | 长任务在 8% 窗口处即压缩，频次失控 |
| **G2** | 摘要提示词无结构骨架 | `context_summarizer.go:18` | 每次摘要 | 摘要缺「当前进度 / 待办 / 下一步」 |
| **G3** | `fullReplace` 不保留原始用户意图 | `compactor.go:183` | 多轮任务第 2+ 次压缩 | 最初需求与约束丢失 |
| **G4** | 台账漏 `run_terminal_cmd` / `create_dirs` / `create_worker` / 媒体产出工具等 ≥25 个副作用工具；且含 2 个死条目 | `work_ledger.go:30` | 用终端或媒体工具产出交付物 | 台账为空，防护完全失效 |
| **G5** | `todo_write` 进度从不重注入 | `context_compact.go` / `compactor.go` | 使用 TODO 工具的任务 | 模型不知已完成哪些步骤 |
| **G6** | 摘要器永久熔断 → 退化为丢旧消息的结构压缩 | `context_summarizer.go:134` | 一次网络抖动 | 整个会话降级为「高失忆模式」 |
| **G7** | 台账溢出丢最旧（主交付物常在最旧） | `work_ledger.go:162` | 产出 > 40 文件 | 主交付物失去保护 |

### 3.4 补充缺陷（非重复执行，但影响正确性/性能）

| 编号 | 缺陷 | 位置 | 影响 |
|---|---|---|---|
| **G8** | `fitForSummarizer` 段 1 循环内全量 `sizeList` → O(n²)；段 1「丢最旧」会丢原始请求 | `compactor.go:328` | 当前休眠（见 §2.2.1），但 **P0-1 落地后会被激活** |
| **G9** | `compactEvery` 周期性压缩不判断是否真的需要 | `context_compact.go:158` | 小上下文也被摘要，无谓扰动 |
| **G10** | 台账无内容指纹/大小，模型无法判断文件是完整还是半成品 | `work_ledger.go:42` | 「读回再改」的决策依据不足 |
| **G11** | 无「压缩→重复执行」闭环检测 | — | 问题只能靠事后日志发现 |
| **G12** | `Report` 无结构化压缩审计字段（摘要是否被裁、台账条数变化） | `buildmessage.go:81` | 可观测性不足 |

---

## 4. 业界方案横向对比

| 项目 | 触发条件 | 算法本体 | **防重复执行机制** | 工具配对保护 | 降级策略 |
|---|---|---|---|---|---|
| **grok-build**<br>(Rust) | FullReplace：`> 窗口 85%`；Partial：+ `min_steps=3` | 5 级 fit ladder + 整段重摘要 | `<grok_user_queries>` **跨次保留原始意图** + `<system-reminder>` 保 TODO/子代理运行态 + AGENTS.md 重注入 | `snap_to_safe_boundary` 避开 tool-pair 中间 | `context_overflow` 步进阶梯 + `is_degenerate_summary` 重试 + 全错误非致命 |
| **pi**<br>(TS) | `ctx > 窗口 - reserve(16384)` | 迭代 `UPDATE_SUMMARY` 摘要 + split-turn 前缀摘要 + 分支摘要 | **文件变更账本** `<read-files>`/`<modified-files>` + 结构化 `## Progress[Done/In Progress/Blocked]` | cut point 排除 `toolResult` | 迭代 UPDATE 而非重写 |
| **opencode**<br>(TS) | `count >= usable(cfg)`（overflow） | 保留最近 turns + 原地 prune | 无专门账本（靠 recent turns + replay user msg） | `prune()` **只清 tool output 不删 tool 本体** | 重注入 `previousSummary` |
| **hermes**<br>(Python) | 外部调用（auto/force/overflow） | 委托模型摘要 + token-budget tail | 摘要含 `Critical Context` / `Next Step` | sanitization 保留空 tool 消息 + 修复 call_id | **反震荡 + 冷却 + fallback-chain**（最健壮） |
| **codex**<br>(Rust) | `ContextLimit` @ PreTurn/MidTurn | 服务端 Memento 摘要 | Memento 保留上下文 | 摘要以 **user message** 编码，天然满足首条 user | token-budget 跳过摘要装新窗口 |
| **mowen-go-v**<br>(现状) | `est > 12000×0.85` 或每 8 轮 | fullReplace + 3 级 fit ladder | 工作台账（**仅 5 个写工具**） | `repairOrphanToolPairs` + 三道 user 防线 | 永久熔断 → 结构压缩（丢旧） |

### 4.1 最值得借鉴的 5 个设计点

| # | 设计点 | 来源 | 为什么值得抄 |
|---|---|---|---|
| **D1** | **结构化摘要提示词（9 段骨架）** | grok-build `code_compaction/prompt.rs` | 直接消除「摘要丢进度」。强制 `Current Work` / `Pending Tasks` / `Optional Next Step` 三段，模型读完必然知道做到哪 |
| **D2** | **`<user_queries>` 跨压缩永存** | grok-build `history/filter.rs::separate_prior_user_queries` | 原始意图是最不该被摘要的东西。多次压缩后仍保底 |
| **D3** | **文件变更账本（read + modified 双表）** | pi `compaction/utils.ts::extractFileOpsFromMessage` | 比 mowen 现有台账更完整：pi 同时记 read，避免重复读大文件 |
| **D4** | **反震荡 + 冷却，而非永久熔断** | hermes `conversation_compression.py` | 永久熔断会把整个会话推进「高失忆模式」，是 G6 的直接解药 |
| **D5** | **运行态重注入（TODO / 子代理 / 工作流）** | grok-build `reminder.rs::format_active_agent_reminder` | 与 D1 互补：TODO 是确定性的，不该依赖 LLM 摘要复述 |

---

## 5. 优化方案

> 分 P0/P1/P2 三级。P0 直接对准「重复执行」，P1 对准健壮性，P2 对准可观测与体验。
> 每项给出：目标 / 改动点 / 伪代码 / 验证方式 / 风险。

---

### P0-1：修正压缩触发预算，与模型窗口挂钩

**目标**：把压缩从「每 8 轮必做」降为「真正逼近窗口才做」，从源头减少失忆机会。

**问题代码**：
```go
// internal/config/aimgmt.go:333
func (c *aiManagementConfig) ContextTokenBudget() int {
    return c.num("ai.context.tokenBudget", c.ContextCharBudget()/4)  // 48000/4 = 12000
}
```

**方案**：新增按窗口推导的回退链——`tokenBudget > charBudget/4 > maxTokens × 0.85`。

```go
// 建议实现（aimgmt.go / merged.go 同改）
func (c *aiManagementConfig) ContextTokenBudget() int {
    if v := c.num("ai.context.tokenBudget", 0); v > 0 {
        return v
    }
    if v := c.num("ai.context.contextTokenBudget", 0); v > 0 { // worker 级
        return v
    }
    if b := c.ContextCharBudget(); b > 0 {
        return b / 4
    }
    if m := c.ContextMaxTokens(); m > 0 {
        return int(float64(m) * 0.85)   // 新增：按窗口推导
    }
    return 0
}
```

**配置建议**（同时新增一行显式配置，避免依赖推导）：
```properties
# 显式 token 预算：默认按窗口 85% 推导（128000 × 0.85 ≈ 108800）
ai.context.tokenBudget=108800
```

**验证**：`compactor_budget_test.go` 增用例；`loop_session_compact_test.go` 断言「8 轮短任务不再触发压缩」。

**风险与对策**：

| 风险 | 对策 |
|---|---|
| 预算放大后单次 prompt 变贵 | `compactTriggerPercent` 保持 0.85，仍有 15% reserve；配合 P0-3 的账本，失忆风险反而下降 |
| `compactEvery=8` 仍会周期性压 | 见 P1-2 |
| **⚠️ 激活 fit ladder 段 1**（预算 12000→108800 后，`est` 将首次超过摘要输入预算 120000 的可能区间，段 1「丢最旧」会被激活并优先丢掉原始请求） | **P0-1 必须与 P1-3 同批落地**（P1-3 把段 1 改为 O(n) 且强制保护首条 user）。同批还需回归 `compactor_fullreplace_test.go` 全量用例 |

---

### P0-2：结构化摘要提示词（对齐 grok-build 9 段）

**目标**：让摘要必然包含「做到哪 / 还剩什么 / 下一步」。

**问题代码**：`context_summarizer.go:18`（单段英文提示词）。

**方案**：替换为结构化模板，强制 9 段输出。

```go
const summarizationSystemPrompt = `You are a context-compression engine. Produce a structured handoff summary in the same language as the conversation (prefer Chinese).

Output EXACTLY these sections, in order, using the given markdown headers:

## 1. Primary Request and Intent
(The user's original request, verbatim if critical. Preserve ALL explicit constraints.)

## 2. Key Technical Concepts
(Technologies, frameworks, file formats, APIs discovered/used.)

## 3. Files and Code Sections
(Every file created or modified, with a one-line description of what it contains NOW.
 Include absolute or workspace-relative paths.)

## 4. Errors and Fixes
(Errors hit and how they were resolved. Prevents repeating failed approaches.)

## 5. Problem Solving
(Ongoing troubleshooting, decisions made and WHY.)

## 6. All User Messages
(Verbatim list of every user message, especially constraint-bearing ones.)

## 7. Pending Tasks
(What has NOT been done yet.)

## 8. Current Work
(Immediately before this summary: what was being done, which files were touched,
 the exact state of the work. Be precise.)

## 9. Optional Next Step
(The single next action to take, quoting the most recent work.)

Rules:
- Never write "the user asked..." without stating WHAT they asked.
- Never omit a file path that was created or modified.
- Output ONLY the summary, no preamble, no markdown fences.`
```

**配套**：`summaryMaxTokens` 从 2000 提到 **4000**（9 段结构需要更多空间；相对 108k 预算仍只占 3.7%）。

**验证**：新增 `TestSummarizer_StructuredSections`，断言输出含全部 9 个 header；e2e 用 `fake_llm.js` 检查提示词内容。

**Pros / Cons**：

| | 结构化提示词（建议） | 现状单段提示词 |
|---|---|---|
| 进度保留 | ✅ 强制 9 段，含 Current Work / Next Step | ❌ 依赖模型自觉 |
| 摘要成本 | ⚠️ maxTokens 2000→4000（+1 次轻量调用） | ✅ 更省 |
| 实现复杂度 | 低（仅改常量） | 低 |
| 可测性 | ✅ 可断言 header 存在 | ❌ 只能断言非空 |

---

### P0-3：工作台账升级为「副作用账本」

**目标**：消除 G4（工具覆盖不全）与 G7（丢最旧主交付物）。

#### (a) 先做一次「工具覆盖审计」（实测结果）

全仓库扫描 `services.NewBaseTool("<name>"` 得到 39 个注册工具，逐项比对台账白名单：

| 类别 | 工具 | 有副作用？ | 台账是否覆盖 |
|---|---|---|---|
| 文件写 | `write_file` | ✅ 整份写入 | ✅ 已覆盖 |
| 文件写 | `create_files` | ✅ 批量建档 | ✅ 已覆盖 |
| 文件改 | `search_replace` | ✅ 增量替换 | ✅ 已覆盖 |
| 目录 | `create_dirs` | ✅ 建目录 | ❌ **遗漏** |
| 终端 | `run_terminal_cmd` | ✅ 任意副作用 | ❌ **遗漏（最严重）** |
| 业务实体 | `create_worker` | ✅ 建 worker（非幂等） | ❌ **遗漏** |
| 业务实体 | `create_role_preset` | ✅ 建角色预设 | ❌ **遗漏** |
| 任务 | `todo_write` | ⚠️ 进度状态 | ❌ 遗漏（见 P0-4） |
| 媒体产出 | `image_convert` / `pdf_merge` / `video_cut` / `audio_convert` …（约 20 个） | ✅ 生成产出文件 | ❌ **全部遗漏** |
| 浏览器 | `browser_exec` | ✅ 页面态副作用 | ❌ 遗漏 |
| 只读 | `read_file` / `list_dir` / `grep` / `*_info` / `*_extract_*` | ❌ | 应记入「已读」而非「已产出」（见下） |
| 死条目 | `edit_file` / `apply_patch` | — | ⚠️ **仓库中不存在这两个工具** |

**结论**：台账名义 5 项覆盖，实际有效覆盖 **3 个工具**，而 39 个注册工具中至少 **25 个**具备副作用却完全无防护。

#### (b) 扩充工具覆盖表（按实测修订）

```go
// work_ledger.go —— 建议替换
var ledgerWriteTools = map[string]bool{
    // 有效条目（保留）
    "write_file":        true,   // 整份写入（新建/覆盖）
    "create_files":      true,   // 脚手架批量建档
    "search_replace":    false,  // 增量替换

    // 新增：本仓库真实存在、此前遗漏的写工具
    "create_dirs":         true,  // 建目录
    "create_worker":       true,  // 建 worker（非幂等，重复建会产生脏数据）
    "create_role_preset":  true,  // 建角色预设
    "browser_exec":        false, // 浏览器副作用
    "run_terminal_cmd":    false, // ← 需按命令内容判定，见 (c)

    // 删除死条目：edit_file / apply_patch 在本仓库不存在
}

// ledgerMediaWriteTools 媒体产出类工具：产出文件落在参数 output/path 上，
// 统一按「新建」记账（重复跑 = 重复烧算力 + 覆盖已有产出）。
var ledgerMediaWriteTools = map[string]bool{
    "image_convert": true, "image_resize": true, "image_compress": true,
    "image_stitch": true, "image_compress_batch": true, "image_resize_batch": true,
    "pdf_merge": true, "pdf_compress": true, "pdf_rotate": true,
    "pdf_extract_pages": true, "pdf_images_to_pdf": true,
    "video_cut": true, "video_compress": true, "video_to_gif": true,
    "video_extract_audio": true, "video_extract_frames": true,
    "audio_convert": true,
}

// ledgerReadTools 只读工具：记入「已读」清单（对齐 pi 的 <read-files>），
// 作用是避免压缩后重复把同一个大文件整个读进上下文。
var ledgerReadTools = map[string]bool{
    "read_file": true, "list_dir": true, "grep": true,
    "doc_extract_text": true, "pdf_extract_text": true,
}
```

#### (c) `run_terminal_cmd` 的副作用识别（**关键新增**）

终端命令是最常见的建文件方式，也是当前台账最大的盲区。用确定性规则从 `command` 参数里抽路径：

```go
// ledgerCmdVerbs 明确的副作用动词（只认这些，读命令 cat/ls/grep/head/tail 不记账）。
var ledgerCmdVerbs = []string{
    "cat >", "cat >>", "tee ", "echo >", "echo >>", "touch ",
    "mkdir ", "cp ", "mv ", "rm ", "sed -i", ">", ">>",
}

// ledgerPathFromCommand 从终端命令里确定性抽取目标路径。
// 返回 (path, destructive)；destructive=true 表示 rm/mv（目标会消失，需提示「已删除，勿重复删」）。
func ledgerPathFromCommand(cmd string) (path string, destructive bool) {
    c := strings.TrimSpace(cmd)
    // 1) 只处理管道最后一段（写动作通常在尾部）
    // 2) 命中写动词后，取其后第一个 token 作为路径
    // 3) 命中 rm/mv 标记 destructive
    ...
}
```

> ⚠️ **红线 1**：保持**确定性字符串匹配**，绝不引入 LLM 判定——台账的全部价值就在于「不靠模型碰运气」。
> ⚠️ **红线 2**：与既有 `normalizeMkdir`（`terminal_tools.go`，只接管「纯目录名列表」mkdir）保持职责分离——
> 那是**执行期拦截**，这是**记录期抽取**，两者不得混用同一套判定。

#### (d) 溢出策略改为「保头 + 保尾」

```go
// 现状（work_ledger.go:162）：只保留最近 40 个 → 主交付物（通常最旧）被丢
order = order[omitted:]

// 建议：头部 15（主交付物）+ 尾部 25（最近工作）
const ledgerHeadKeep = 15
const ledgerTailKeep = 25

if len(order) > ledgerHeadKeep+ledgerTailKeep {
    omitted = len(order) - ledgerHeadKeep - ledgerTailKeep
    order = append(append([]string{}, order[:ledgerHeadKeep]...),
                   order[len(order)-ledgerTailKeep:]...)
    // 渲染时在中缝插入 "（中间 N 个文件已省略）"
}
```

#### (e) 「已读文件」清单（对齐 pi `<read-files>`）

只读工具（`read_file` / `list_dir` / `grep` / `*_extract_text`）记入**独立的「已读」清单**，与「已产出」分表：

```
[工作台账] 本会话已产出的文件（跨上下文压缩保留）：
- report.md | 新建 1 次, 修改 3 次 | 最近: 共 858 行 / 38080 字符

[已读文件] 以下内容本会话已读取过（避免重复整份读入上下文）：
- src/internal/buildmessage/compactor.go
- docs/agentloop-compaction-analysis.md
```

收益：压缩后模型不再把同一个 2000 行的源文件重新 `read_file` 一遍——这既省 token，也避免「读 → 上下文涨 → 压缩 → 再读」的抖动。

#### (f) 台账增加内容指纹（P0-3 可选，配合 P2）

```go
type ledgerItem struct {
    created int
    edited  int
    note    string
    size    int    // 新增：最近一次写入的字节数（从 tool 结果解析 "共 X 行 / Y 字符"）
}
```
渲染为 `- path | 新建 1 次, 修改 3 次 | 最近: 共 858 行 / 38080 字符`，让模型能判断「文件是完整的还是半成品」。

**验证**（`work_ledger_test.go` 增用例）：

| 用例 | 断言 |
|---|---|
| `TestLedger_TerminalCmdDetected` | `run_terminal_cmd{"command":"cat > a.html <<EOF"}` → 台账含 `a.html` |
| `TestLedger_TerminalReadCmdIgnored` | `run_terminal_cmd{"command":"cat a.html"}` → 台账**不含** `a.html` |
| `TestLedger_CreateDirsDetected` | `create_dirs` → 台账含目录路径 |
| `TestLedger_MediaToolDetected` | `pdf_merge{"output":"out.pdf"}` → 台账含 `out.pdf` |
| `TestLedger_OverflowKeepsHead` | 产出 60 个文件 → 第 1 个与最后 25 个均在，中缝有省略标记 |
| `TestLedger_ReadListSeparate` | `read_file` 进「已读」清单，不进「已产出」清单 |
| `TestLedger_DeadEntriesRemoved` | `edit_file` / `apply_patch` 不在白名单中 |

---

### P0-4：`todo_write` 进度快照重注入

**目标**：消除 G5。TODO 是**确定性**进度，不该依赖 LLM 摘要复述。

**现状**：`todo_write` 工具存在（`cmd/tool_sweep/main.go:139`），进度落库于 `ReplaceTodos`（`conversation_dao.go:462`），但压缩链路从未读取。

**方案**：在 `attachWorkLedger` 同级新增 `attachTodoSnapshot`：

```go
// src/internal/buildmessage/todo_ledger.go（新文件）
const todoPrefix = "[任务进度]"

// buildTodoSnapshot 从消息里确定性抽取最近一次 todo_write 的完整清单。
// 双源：① assistant ToolCalls 中 name=="todo_write" 的 arguments.todos
//      ② 历史里已有的 [任务进度] 消息（跨压缩累积）
func buildTodoSnapshot(ms []model.ChatMessage) string

// attachTodoSnapshot 注入为独立系统消息，位置在 [工作台账] 之后。
func (c *DefaultCompactor) attachTodoSnapshot(out, src []model.ChatMessage, r *Report) []model.ChatMessage
```

渲染示例：
```
[任务进度] 本会话最近一次任务清单（自动记录，跨上下文压缩保留）：
- [completed] 分析压缩逻辑
- [completed] 撰写分析文档
- [in_progress] 提出优化方案
- [pending] 补充验证方案
⚠️ 已完成项请勿重复执行；从 in_progress / pending 项继续。
```

**增强（推荐）**：优先从 DB 读 `GetTodos(sessionID)`（比从消息里解析更准），失败再回退消息解析。需在 `Compactor` 注入一个可选的 `TodoProvider func(sessionID string) []Todo` 钩子，避免 buildmessage 包依赖 DAO。

**验证**：新增 `todo_ledger_test.go`；e2e 断言压缩后上下文含 `[任务进度]`。

---

### P0-5：`fullReplace` 保留原始用户意图（`<user_queries>`）

**目标**：消除 G3。

**方案**：把 `splitForResummary` 的 `<user_queries>` 逻辑提到 `fullReplace` 也用。

```go
// compactor.go:203 附近
kept := c.recentWorkTail(src, defaultFullReplaceTailBudgetPct)

// 新增：抽取 all user messages（去重、限长），作为独立保留块
queries := collectUserQueries(src, maxQueries=10, maxCharsPerQuery=500)

summaryMsg := model.SystemMessage("[历史摘要]\n" + summary)
out = append(out, summaryMsg)
if len(queries) > 0 {
    out = append(out, model.SystemMessage(
        "[原始需求] 以下是本会话用户提出的全部需求（跨压缩保留，勿重复执行已完成部分）：\n" +
        strings.Join(queries, "\n")))
}
out = append(out, kept...)
```

> **注意**：`<user_queries>` 块必须**独立成消息**而非塞进摘要，否则下一次压缩又会被摘要器改写。这与 grok-build `separate_prior_user_queries` 的思想一致。

---

### P1-1：摘要器熔断改为冷却（消除 G6）

**目标**：一次网络抖动不应让整个会话永久退化为「丢旧消息」模式。

**问题代码**：
```go
// context_summarizer.go:130-137
resp, err := s.client.Chat(cr)
if err != nil {
    s.disabled = true   // ← 永久熔断
    return ""
}
```

**方案**：改为连续失败计数 + 时间冷却。

```go
const (
    summaryFailThreshold = 3                  // 连续失败 N 次才熔断
    summaryCooldown      = 60 * time.Second   // 熔断后的冷却窗口
)

type llmSummarizer struct {
    ...
    consecutiveFails int
    cooldownUntil    time.Time
    failsTotal       int       // 可观测
}

func (s *llmSummarizer) Summarize(middle []model.ChatMessage) string {
    if time.Now().Before(s.cooldownUntil) {
        return ""                              // 冷却中，本次跳过（下轮还会再试）
    }
    ...
    if err != nil {
        s.consecutiveFails++
        if s.consecutiveFails >= summaryFailThreshold {
            s.cooldownUntil = time.Now().Add(summaryCooldown)
            s.consecutiveFails = 0
        }
        s.agent.dbg.Event("", "context_summarize_failed",
            "fails", itoa(s.consecutiveFails), "err", err.Error())
        return ""
    }
    s.consecutiveFails = 0                     // 成功即清零
    ...
}
```

**同时**：把「摘要器不可用」时的回退从 `structuralCompact`（丢旧）改为**优先「只截工具结果 + 保 head/tail」的无损瘦身**，把丢旧作为最后手段。

**Pros / Cons**：

| | 冷却 + 重试（建议） | 永久熔断（现状） |
|---|---|---|
| 瞬时错误恢复 | ✅ 60s 后自动恢复 | ❌ 永久降级 |
| 持续故障开销 | ⚠️ 每 60s 试一次（可接受） | ✅ 零开销 |
| 失忆风险 | ✅ 低 | ❌ 高（全程丢旧） |

---

### P1-2：`compactEvery` 与「是否真的需要」解耦

**问题**：每 8 轮无条件压缩，小上下文也被摘要。

**方案**：给周期性压缩加前置条件——只有「距上次压缩以来**新增 token ≥ 阈值**」才压。

```go
// context_compact.go:158
due := cs.compactEvery > 0 &&
       round-cs.lastCompactRound >= cs.compactEvery &&
       est-cs.lastCompactTokens >= cs.minNewTokensForPeriodic  // 新增，默认 4000
```

---

### P1-3：`fitForSummarizer` 改 O(n) + 保护首条 user（消除 G8）

**问题代码**：
```go
// compactor.go:328 —— 循环内全量重算，O(n²)
for start < len(hist) && c.sizeList(hist[start:]) > budget {
    start++
}
```

**方案**：倒序累计一次即可得到 `start`；并强制保留首条 user。

```go
func (c *DefaultCompactor) fitForSummarizer(hist []model.ChatMessage, budget int) []model.ChatMessage {
    // O(n) 后缀累计
    total := c.sizeList(hist)          // 一次全量
    start := 0
    acc := total
    for start < len(hist)-1 && acc > budget {
        acc -= c.sizeOfMessage(hist[start])
        start++
    }
    // 新增：若丢掉了首条 user（原始请求），把它补回 fitted 头部
    // （原始请求通常很短，代价极小，收益是摘要器必然看到任务目标）
    ...
}
```

---

### P2-1：反重复执行闭环检测（只观测，不终止）

> ⚠️ **红线重申**：**不要**复活 `DeliverableGuard` 那种「判定重复就终止任务」的机制——它会把正常的迭代精修误判为重复劳动而腰斩未完成的修改。判定「重复劳动」要看「是否重建整个交付物」，不是「同一文件被写了几次」。本方案**只做观测与提示**，不终止。

```go
// src/internal/buildmessage/repeat_guard.go（新文件，纯诊断）
// 检测信号：同一路径上「整份写入（write_file/create_files）」次数 ≥ 2
//         且每次写入内容规模相近（说明是从零重建而非渐进增长）
func DetectRepeatRebuild(ms []model.ChatMessage) []RepeatSignal
```

命中时：
1. 写入 `dbg.Event(sessionID, "repeat_rebuild_suspect", "path", p, "count", n)`；
2. 在台账中把该文件**加粗标注**：`- path | ⚠️ 已整份写入 3 次，极可能是在重复重建——必须先 read_file 确认现有内容，只做最小增量修改`。

---

### P2-2：压缩审计字段

`Report` 新增：
```go
SummaryInputTrimmed int   // fit ladder 实际裁掉了多少 token
SummaryChars        int   // 摘要长度
LedgerFilesBefore   int   // 压缩前台账条数
UserQueriesKept     int   // 保留的原始需求条数
TodoItemsKept       int   // 保留的 TODO 条数
```

并扩展到 `context_compact` 调试事件，使 `.mowen/log/server.log` 能直接回答「这次压缩丢了什么」。

---

## 6. 配置建议（新增/调整汇总）

| 键 | 现状 | 建议 | 理由 |
|---|---|---|---|
| `ai.context.tokenBudget` | 未配置（推导 12000） | **`108800`** | 与 128k 窗口的 85% 对齐，消除过度压缩（P0-1） |
| `ai.context.compactEvery` | `8` | **`12`** | 配合 P1-2 的新增前置条件，降低无谓压缩 |
| `ai.context.compactTriggerPercent` | `0.85` | `0.85`（不变） | 与 grok-build 一致 |
| `ai.context.compactMinNewTokens`（新增） | — | **`4000`** | 周期性压缩的「新增量」门槛（P1-2） |
| `summaryMaxTokens` | `2000` | **`4000`** | 9 段结构化摘要需要空间（P0-2） |
| `ai.context.compactSummarizerBudget` | `0`（自动） | `0`（不变） | 自动推导会随 tokenBudget 一起放大 |
| `ledgerHeadKeep` / `ledgerTailKeep`（新增常量） | 仅 40 全给尾部 | **`15 / 25`** | 保住主交付物（P0-3c） |

---

## 7. 验证方案

### 7.1 单元测试

| 测试文件 | 新增用例 |
|---|---|
| `compactor_fullreplace_test.go` | `TestFullReplace_KeepsUserQueriesBlock`、`TestFitForSummarizer_LinearComplexity`、`TestFitForSummarizer_PreservesFirstUser` |
| `work_ledger_test.go` | `TestLedger_TerminalCmdDetected`、`TestLedger_TerminalReadCmdIgnored`、`TestLedger_CreateDirsDetected`、`TestLedger_MediaToolDetected`、`TestLedger_OverflowKeepsHead`、`TestLedger_ReadListSeparate`、`TestLedger_SizeFingerprint` |
| `todo_ledger_test.go`（新） | `TestTodoSnapshot_Extracted`、`TestTodoSnapshot_PersistsAcrossCompact` |
| `context_summarizer_test.go`（新） | `TestSummarizer_StructuredSections`、`TestSummarizer_CooldownInsteadOfDisable` |
| `compactor_budget_test.go` | `TestContextTokenBudget_DerivesFromMaxTokens` |

### 7.2 集成/e2e

沿用现有范式（`e2e/run_defer_render.sh`、`e2e/fake_llm.js`），新增三个文件：

| 文件 | 职责 |
|---|---|
| `e2e/fake_llm_compaction.js` | 压缩场景专用假模型（非流式）。识别摘要请求并回达标结构化摘要；记录每个主请求收到的标记块 |
| `e2e/verify_compaction_ledger.js` | 建 worker → 覆盖压缩配置 → 跑同步 `/chat` → 读调试日志 + 假模型记录 → 断言 |
| `e2e/run_compaction_ledger.sh` | 编排：起假模型 + 测试服务（隔离数据目录、`MOWEN_DEBUG_LOG=1`）→ 建 worker → 跑验证 |

用法：`bash e2e/run_compaction_ledger.sh`（退出码 0 = 全通过）。

**11 条断言**：压缩确实发生 · 摘要器被调用（走 fullReplace 而非退化路径）· 压缩后上下文含
`[历史摘要]` / `[原始需求]` / `[工作台账]` · 台账含本轮产出文件 · **压缩后仍存在 `role=user`**
（防 `400 No user query`）· 整轮 `write_file ≤ 1` 次（未重复重建）。

**实测结果**（2026-09-11，连续两次 11/11 全通过）：

```
压缩事件：{"reason":"overBudget","before":3,"after":4,
          "estBefore":6169,"estAfter":602,      // 压到 9.8%
          "ledgerFiles":1,"userQueriesKept":1,"summaryChars":752}
最后一次主请求：nMsgs=4 roles=system,system,system,user
              markers={summary:true, queries:true, ledger:true, todo:false, reads:false}
```

> `todo`/`reads` 为 false 是预期：该场景未调用 `todo_write`、`read_file`，两块本就不该出现。

**构造场景时的两个坑**（都已写进脚本注释，勿踩回去）：
1. **不能预置 `sessionId`**：`/chat` 要求会话已存在，传新建 id 会 `404 会话不存在`。不传即可，
   调试日志按 `<sid>.log` 落盘，验证脚本整目录扫描。
2. **合成上下文必须足够大**：`[原始需求]` 块会原样复制用户消息、摘要本身也有数百 token；
   上下文总量太小时固定开销占比过高，会被 `maxReductionRatio` 护栏判为「没压够」而放弃压缩
   （实测曾卡在 `below_min_reduction`）。故脚本把产出文件内容放大到 6000 字，
   并把 `contextCompactMaxReductionRatio` 放宽到 0.99 —— 该护栏本身由单测覆盖，
   这里只验证「压完后留下了什么」。

> e2e 三坑（沿用项目记忆）：① Git Bash `/d/...` 传给 Windows node 会 MODULE_NOT_FOUND → 用 `pwd -W`；② worker 名带随机后缀防 `DUPLICATE_NAME`；③ 服务器进程设 `NO_PROXY=127.0.0.1,localhost`。

### 7.3 构建验证

```bash
cd src && go build -o ../server.exe ./cmd/server   # go:embed，静态改动必须重编
cd src && go test ./internal/buildmessage/... ./internal/agent/...
```

---

## 8. 落地路线

| 阶段 | 内容 | 预期收益 | 风险 |
|---|---|---|---|
| **S1（P0-1 + P1-3 + P0-2）** | 修正预算 + fit ladder 加固 + 结构化摘要提示词 | 压缩频次降 ~10 倍；摘要必含进度/待办/下一步 | 中（**P0-1 与 P1-3 必须同批**，否则激活段 1 丢原始请求） |
| **S2（P0-3 + P0-4）** | 副作用账本 + TODO 快照 | 台账覆盖终端建文件；模型看得到 7/10 进度 | 中（新增文件，需回归 e2e） |
| **S3（P0-5）** | `<user_queries>` 跨压缩保留 | 多轮任务不再丢原始需求 | 低 |
| **S4（P1-*）** | 冷却替代熔断 + O(n) fit + 周期门槛 | 消除「一次抖动 → 全程高失忆」 | 低 |
| **S5（P2-*）** | 反重复检测 + 审计字段 | 问题可观测、可定位 | 低 |

> 建议 S1 单独一个 PR 先行——它是投入产出比最高、风险最低的一步，能立即缓解长任务的重复执行现象。

---

## 附录 A：关键代码位置索引

| 关注点 | 文件:行 |
|---|---|
| 压缩入口与模式分流 | `src/internal/buildmessage/compactor.go:126` / `:161` |
| `fullReplace` | `src/internal/buildmessage/compactor.go:183` |
| `recentWorkTail`（工作窗口） | `src/internal/buildmessage/compactor.go:231` |
| `fitForSummarizer`（fit ladder） | `src/internal/buildmessage/compactor.go:319` |
| `structuralCompact` | `src/internal/buildmessage/compactor.go:404` |
| `splitForResummary`（`<user_queries>`） | `src/internal/buildmessage/compactor.go:529` |
| `enforceBudget`（兜底丢旧） | `src/internal/buildmessage/compactor.go:587` |
| 台账写工具白名单 | `src/internal/buildmessage/work_ledger.go:30` |
| 台账溢出策略 | `src/internal/buildmessage/work_ledger.go:155` / `:162` |
| `buildWorkLedger`（双源提取） | `src/internal/buildmessage/work_ledger.go:203` |
| `attachWorkLedger`（注入） | `src/internal/buildmessage/work_ledger.go:321` |
| 运行期触发与护栏 | `src/internal/agent/impl/context_compact.go:133` |
| 比例护栏 | `src/internal/agent/impl/context_compact.go:181` |
| 摘要提示词 | `src/internal/agent/impl/context_summarizer.go:18` |
| 摘要器永久熔断 | `src/internal/agent/impl/context_summarizer.go:130-137` |
| 孤儿工具对修复 | `src/internal/buildmessage/normalize.go:45` |
| `ensureSystemPrefix` | `src/internal/buildmessage/normalize.go:143` |
| loop 每轮压缩点 | `src/internal/agent/impl/loop_session.go:285` |
| user 角色兜底 | `src/internal/agent/impl/loop_session.go:289` |
| `ContextTokenBudget` 推导 | `src/internal/config/aimgmt.go:333` |
| 默认值 | `src/internal/config/resources/ai-default-specs.properties:47-73` |

## 附录 B：红线（勿违反）

1. **任何压缩路径产出后，`messages` 中至少要有一条 `role=user`**，否则 OpenAI 兼容端 `HTTP 400 No user query found in messages.` → 整轮判死。
2. **工具组原子**：绝不把 `assistant.tool_calls` 与对应 `role=tool` 结果拆散。
3. **`ensureSystemPrefix` 不得丢弃内容不同的 `conv[0]`**——那是 `[历史摘要]`，不是过期 system 提示词。
4. **不得复活 `DeliverableGuard`** 这类「判定重复就终止任务」的机制；反重复只做观测与提示。
5. **工作台账必须是确定性字符串规则**，不得引入 LLM 判定路径。
6. 静态/Go 改动必须 `cd src && go build -o ../server.exe ./cmd/server`（含 `go:embed`）。

## 附录 C：全仓库注册工具清单与副作用分级

> 来源：`grep -rhoP 'services\.NewBaseTool\(\s*"\K[a-z_0-9]+' src/internal/` （共 39 个，2026-09-11 实测）

| 副作用等级 | 工具 | 建议台账归属 |
|---|---|---|
| **写-整份**（非幂等，重复执行 = 重建） | `write_file`、`create_files`、`create_dirs`、`create_worker`、`create_role_preset`、`run_terminal_cmd`（按命令判定） | 已产出（created） |
| **写-增量** | `search_replace`、`browser_exec` | 已产出（edited） |
| **产出媒体文件** | `image_convert`、`image_resize`、`image_compress`、`image_stitch`、`image_compress_batch`、`image_resize_batch`、`pdf_merge`、`pdf_compress`、`pdf_rotate`、`pdf_extract_pages`、`pdf_images_to_pdf`、`video_cut`、`video_compress`、`video_to_gif`、`video_extract_audio`、`video_extract_frames`、`audio_convert` | 已产出（created） |
| **状态变更** | `todo_write`（进度）、`kill_task`（终止任务）、`create_worker` | TODO 快照 / 已执行动作 |
| **只读**（不产出，但应防重复读入） | `read_file`、`list_dir`、`grep`、`list_tasks`、`get_task_output`、`doc_extract_text`、`pdf_extract_text`、`pdf_page_count`、`image_info`、`video_info`、`mock_echo` | 已读清单 |
| **无副作用** | `mock_echo` | — |

**覆盖率现状**：39 个工具中，台账覆盖 **3 个**（7.7%）；建议改造后覆盖 **≥30 个**。

## 附录 D：参考实现索引（外部项目）

| 设计点 | 路径 |
|---|---|
| 触发阈值 85% | `grok/crates/common/xai-grok-compaction/src/intra_compaction/trigger.rs:122` |
| tool-pair 安全边界 | `grok/crates/common/xai-grok-compaction/src/*/select.rs:128` (`snap_to_safe_boundary`) |
| 5 级 fit ladder | `grok/crates/common/xai-grok-compaction/src/intra_compaction/fit.rs:198` |
| 结构化 9 段摘要提示 | `grok/crates/common/xai-grok-compaction/src/code_compaction/prompt.rs:15` |
| `<grok_user_queries>` 保留 | `grok/crates/common/xai-grok-compaction/src/history/filter.rs:273` |
| 运行态 reminder | `grok/crates/common/xai-grok-compaction/src/code_compaction/reminder.rs:389` |
| 退化摘要判定 | `grok/.../code_compaction/summary.rs:123` (`is_degenerate_summary`) |
| 文件变更账本 | `pi/packages/agent/src/harness/compaction/utils.ts:24` (`extractFileOpsFromMessage`) |
| 结构化 Progress 摘要 | `pi/packages/agent/src/harness/compaction/compaction.ts:497` |
| 原地 prune 保配对 | `opencode/packages/opencode/src/session/compaction.ts:273` |
| 父消息必须 user | `opencode/packages/opencode/src/session/compaction.ts:326` |
| 反震荡/冷却 | `hermes/agent/conversation_compression.py:166` |
| 摘要编码为 user msg | `codex/core/src/compact.rs:751` |
