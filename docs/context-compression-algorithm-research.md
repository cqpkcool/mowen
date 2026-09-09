# 上下文压缩算法调研与选型

> 调研对象：`D:\dev\gencode\workspace\agent\grok\agent` 下 5 个项目
> —— `codex`、`grok-build`、`hermes-agent`、`opencode`、`pi`
> 目的：为 `mowen-go-v` 的 loop 长任务路径（agent loop 运行期）选定最优秀的上下文压缩算法。
> 结论先行：**综合 5 家之长，推荐「百分比预算触发 + head/tail 保护 + 工具组原子 + 可选 LLM 再摘要链 + 工具结果瘦身 + 防抖动护栏」的混合方案；mowen-go-v 现有 compactor 已具备该骨架，落地重点是「运行期按需重跑压缩」+ 补齐 reserve/防抖动参数。**

---

## 1. 调研维度（统一口径）

| 维度 | 含义 |
|---|---|
| 架构 | 压缩是独立模块 / 内联主循环 / 远端 turn |
| 触发时机 | 主动按阈值 / 被动 overflow 错误后重试 / 混合 |
| 流水线 | 从消息到压缩后消息的完整步骤 |
| token 估算 | 真实 tokenizer / 启发式系数 |
| 工具调用原子性 | 如何保证 `tool_call` 与 `tool_result` 不被拆散 |
| 摘要策略 | 本地裁剪 / 调用 LLM 生成结构化摘要 / 可再摘要链 |
| 头尾保护 | 永不丢弃的内容（系统提示、首条、最近 N 条） |
| 幂等/可再压缩 | 反复压缩是否安全（摘要链雪崩风险） |
| 特色机制 | 其他项目没有的设计 |

---

## 2. 各项目详解

### 2.1 codex（Rust，OpenAI Codex）

- **架构**：核心在 `codex/codex-rs/core/src/compact*.rs` + `context_manager/`。压缩本身被建模成一个**远端 LLM `compaction turn`**——发一轮特殊请求让模型产出摘要，再用摘要替换历史。
- **触发时机**：`auto_compact` 在模型返回后按 token 窗口自检；另有 `compact_token_budget.rs` 的手动紧凑。属于**主动阈值触发**。
- **流水线**（`compact.rs:248 run_compact_task_inner_impl`）：
  1. 克隆历史 → 跑一次 compaction turn 让模型产出 `summary_suffix`；
  2. `collect_annotated_user_messages`（保留用户查询）；
  3. `build_compacted_history`（`:670`）把历史 + 用户消息 + 摘要拼装；
  4. `advance_auto_compact_window` 做**窗口化**（每次压缩推进一个窗口）；
  5. 前缀缓存：从头部裁剪以保留 system prompt 缓存前缀（`compact.rs:319` 注释明确）。
- **token 估算**：`approx_token_count`（codex_utils_output_truncation，近似启发式）。
- **工具调用原子性**：`compact_remote.rs::should_keep_compacted_history_item` 决定是否保留某项；`compact_remote_v2.rs:563 is_retained_for_remote_compaction_v2` 按 token 上限保留 agent 消息。
- **摘要策略**：**远端 LLM 生成**，非本地裁剪。`RETAINED_MESSAGE_TOKEN_BUDGET = 64_000`（v2）。`COMPACT_USER_MESSAGE_MAX_TOKENS = 20_000`（保留用户消息上限，`compact.rs:63`）。
- **头尾保护**：系统提示前缀缓存保留；最近消息完整保留（从头部裁）。
- **幂等**：窗口化 + 摘要替换，天然可再压缩；但因每次都调 LLM，成本随压缩次数线性增加。
- **优点**：语义最完整（模型理解后摘要）；前缀缓存友好；窗口化清晰。
- **缺点**：**每次压缩都是一次完整模型调用**，长任务里频繁压缩成本/延迟高；依赖远端 LLM 可用；窗口机制对纯本地场景偏重。

### 2.2 grok-build（Rust，xAI Grok Code）

- **架构**：最复杂、工程化最彻底。独立 crate `xai-grok-compaction`（`intra_compaction` 单 agent 内步间 / `inter_compaction` 跨 turn / `code_compaction` 共享摘要核）。
- **触发时机**：**百分比阈值**，`trigger_threshold_percent` 默认 **85%**（`trigger.rs:164`），`target_threshold_percent=50`，`min_steps_before_compact=3`，`min_compactable_tokens=5000`（节省不足不值得压，`config.rs`）。FullReplace 模式只看 token 阈值。
- **流水线**（`intra_compaction/compact.rs::apply_intra_compaction`）：
  - 多模式：`FullReplace`（摘要整段、不保留 tail）/ `StepsOnly` / `HistoryOnly` / `HistoryThenSteps`；
  - `fit_turns_for_summarizer`（`fit.rs:198`）**Fit 阶梯**逐级把输入塞进预算：verbatim → 丢最旧 step → 收缩超大工具结果 → 保留最新后缀 → 紧急硬缩；
  - `sample_shared_summary_with_retries` 调 LLM 摘要（含 degenerate-reject + 清洗）。
- **token 估算**：`ItemTokenCounter` 抽象（可替换真实 tokenizer）。
- **工具调用原子性**：`fit.rs::shrink_oversized_tool_results` 只缩工具结果、不动非工具 turn；`keep_recent_under_budget` 保证 tail 连贯。
- **摘要策略**：**共享 LLM 摘要核**（`build_summary_prompt` + 清洗），支持多模式；partial 模式保留 tail。
- **头尾保护**：系统提示前缀缓存；partial 模式保留最近 tail；`<system-reminder>` 块在被丢弃的 tail 中追加进摘要（`compaction.rs:295`）。
- **幂等**：多模式 + fit 阶梯 + 摘要核可重复调用；`min_compactable_tokens` 防止无意义压缩。
- **优点**：**工程化最完整**——百分比阈值可移植、多模式、Fit 阶梯兜底、工具结果智能收缩、防无意义压缩护栏。
- **缺点**：实现体量大（仅 intra 就 1600+ 行），对 mowen 直接移植过重；远端 LLM 依赖。

### 2.3 hermes-agent（Python）

- **架构**：**可插拔 ContextEngine 抽象**（`context_engine.py`）。`ContextCompressor` 是默认实现，`context.engine` 可换插件；编译/压缩的**编排与护栏基础设施**极其厚重（`conversation_compression.py` 4000+ 行：准入控制、防抖冷却、checkpoint 围栏、summary-LLM cooldown、anti-thrash）。
- **触发时机**：`should_compress` 基于 `threshold_percent=0.75`、`protect_first_n=3`、`protect_last_n=6`（`context_engine.py:67-69`）；另含 `should_compress_preflight`（调用前粗估）、`prune_tool_results_only`（低阈值的纯本地工具结果裁剪，无 LLM）。
- **流水线**：引擎 `compress(messages)` 产出适配预算的 OpenAI 格式列表；`select_context` 可在每请求前**替换**整个上下文（检索/路由/分支切换）。
- **token 估算**：providers 真实用量优先，回退 rough 估算。
- **工具调用原子性**：由具体引擎实现保证；`prune_tool_results_only` 只动工具结果。
- **摘要策略**：LLM 摘要 + 本地截断双轨；支持 `focus_topic`（`/compress <focus>` 优先某主题）。
- **头尾保护**：`protect_first_n=3` / `protect_last_n=6`；`MEMORY_CONTEXT_HEAD=4000 / TAIL=1500` 截断。
- **幂等**：依赖冷却/围栏避免雪崩。
- **优点**：**安全护栏最严密**（防抖、冷却、准入、checkpoint 围栏），长任务稳定性最佳；可插拔架构灵活。
- **缺点**：压缩**算法本身创新有限**，价值主要在编排/安全层；Python 实现体量与 mowen（Go）不可直接复用。

### 2.4 opencode（TypeScript/Bun）

- **架构**：`packages/opencode/src/session/{overflow,compaction,summary}.ts`。**主动溢出检测** + LLM 摘要。
- **触发时机**：`overflow.ts::isOverflow` 用**提供商真实 token 用量**（`tokens.total`）与 `usable() = input_limit - reserved` 比较；`reserved` 默认 `20_000`（或 ≤ maxOutput 的 min，`overflow.ts:8,15`）。`compaction.auto===false` 可关。
- **流水线**（`compaction.ts`）：
  - 常量：`PRUNE_MINIMUM=20_000`、`PRUNE_PROTECT=40_000`、`TOOL_OUTPUT_MAX_CHARS=2_000`、`PRUNE_PROTECTED_TOOLS=["skill"]`、`MIN/MAX_PRESERVE_RECENT_TOKENS=2_000/15_000`；
  - `preserveRecentBudget` = `usable * 0.25`（钳到 2k–15k，`compaction.ts:115`）；
  - `serialize` 把消息（含 **tool call + tool result 配对**）序列化为文本喂给摘要 LLM；
  - 工具输出超 `TOOL_OUTPUT_MAX_CHARS` 截断为 2k。
- **token 估算**：`Token` 工具（真实优先，回退启发式）。
- **工具调用原子性**：**序列化阶段就把 call+result 捆成一个 block**，天然不会拆散。
- **摘要策略**：LLM 摘要（经 `@opencode-ai/core/session/compaction` 的 `buildPrompt`）。
- **头尾保护**：保留最近 ~25% 上下文；系统提示始终保留。
- **幂等**：摘要替换式，可重复；保留最近区块使再压缩安全。
- **优点**：**触发最稳健**——基于真实用量而非估算，不会被错估骗过；比例保留近期（25%）直觉清晰；工具输出本地截断 + 配对序列化，便宜又稳。
- **缺点**：摘要仍依赖 LLM；25% 固定比例不如 grok-build 的百分比阈值灵活。

### 2.5 pi（TypeScript）

- **架构**：`packages/agent/src/harness/compaction/compaction.ts` + `branch-summarization.ts`。结构化**检查点摘要**，强调**可再压缩（增量摘要链）**。
- **触发时机**：`shouldCompact(ctxTokens, ctxWindow, settings)` —— `ctxTokens > ctxWindow - reserveTokens`（`compaction.ts:246`）；默认 `reserveTokens=16_384`、`keepRecentTokens=20_000`、`enabled=true`（`compaction.ts:157`）。
- **流水线**：
  1. `estimateTokens` = **chars/4 启发式**（含 reasoning/thinking/toolCall 全口径，`compaction.ts:270`）；
  2. `findCutPoint` 保留约 `keepRecentTokens` 的**近期 token**；
  3. `findValidCutPoints`：**toolResult 不是合法切点**（必须随其 tool call 保留，`compaction.ts:327`）；
  4. 大 turn 被切时 `generateTurnPrefixSummary` 单独摘要前缀（`compaction.ts:817`）。
- **摘要策略**：**结构化检查点摘要**（Goal / Constraints / Progress / Key Decisions / Next Steps / Critical Context，`SUMMARIZATION_PROMPT`）；**增量更新** `UPDATE_SUMMARIZATION_PROMPT` 把新消息并入旧摘要（`compaction.ts:457`）——可再摘要链，避免雪崩。
- **token 估算**：chars/4。
- **工具调用原子性**：toolResult 禁止作为切点（见上）。
- **头尾保护**：保留最近 20k token；首段/系统提示隐含保留；分支有 `branch_summary`。
- **幂等**：**增量摘要链**（旧摘要 + 新消息 → 更新后摘要）是 5 家里最干净的防雪崩设计。
- **优点**：**可再压缩设计最优雅**（增量更新而非整段重建）；摘要格式结构化、对续写最友好；切点规则简单正确。
- **缺点**：同样依赖 LLM；切点只按 token 预算、无百分比阈值。

---

## 3. 横向对比表

| 维度 | codex | grok-build | hermes-agent | opencode | pi |
|---|---|---|---|---|---|
| 触发 | 主动阈值 + 窗口 | **百分比阈值(85%)** | 阈值(75%)+防抖护栏 | **真实用量溢出** | 阈值(reserve) |
| token 估算 | 近似启发式 | 可插拔 Counter | 真实用量优先 | 真实优先 | **chars/4** |
| 工具对原子 | keep 判定 | **智能收缩工具结果** | 引擎保证 | **序列化配对** | **toolResult 禁切点** |
| 摘要 | 远端 LLM turn | **共享 LLM 摘要核** | LLM+本地双轨 | LLM | **结构化+增量链** |
| 头尾保护 | 前缀缓存+最近 | 前缀缓存+tail(partial) | first3/last6 | 最近 25% | 最近 20k |
| 幂等/防雪崩 | 窗口化 | **min_compactable 护栏** | 冷却/围栏 | 保留近期 | **增量摘要链** |
| 工具结果瘦身 | 保留 | **收缩** | 本地裁剪 | **截断 2k** | (随切点) |
| 防抖/冷却 | 无 | 无(有 min 护栏) | **最强** | 无 | 无 |
| 实现体量 | 中 | **最大** | 大(偏护栏) | 中 | 中 |
| 可移植性 | 中 | **高(百分比)** | 低(Python) | 中 | 中 |

---

## 4. 综合评估与推荐

**没有单一项目完美**，但可取其精华合成最优方案：

1. **触发**：采用 grok-build 的**百分比阈值** + pi/opencode 的 **reserve/headroom** 思想——当 `估算token > 上下文窗口 − 预留量` 时触发；并叠加「每 N 轮强制一次」保证长任务必定瘦身（防止纯估算偏差漏触发）。
2. **token 估算**：统一 `chars/4` 全口径（含 reasoning/toolCall 参数），与 pi 同；**必须计入 reasoning**（mowen 此前漏算此项是事故根因）。
3. **工具调用原子性**：采用 opencode 的「序列化配对」+ pi 的「toolResult 禁切点」+ grok-build 的「智能收缩工具结果」三合一——保证 call/result 永不被拆散，且超大工具结果本地先缩。
4. **摘要策略**：可选 LLM 摘要，且**优先增量再摘要链**（pi 设计）：把旧摘要 + 新中段回喂，更新而非重建，杜绝雪崩。本地无 summarizer 时退化为 head/tail 截断（mowen 现状）。
5. **头尾保护**：系统提示始终保留；`HeadProtect` 条数 + `TailRatio` 比例双参数（mowen 已有）；工具结果瘦身阈值（如 2k–4k）。
6. **防抖动护栏**：引入 grok-build 的 `min_compactable_tokens`（节省不足不值得压）+ hermes 的「冷却」思想——压缩后标记轮次，避免同一轮反复压。

**→ 该混合方案 = mowen-go-v 现有 compactor 的演进目标**。现状 compactor 已具备：head/tail 保护、工具组原子、可再摘要链（`splitForResummary` + `Summarizer` 钩子）、工具结果 `shrinkToolResults`、token/字符双预算、`enforceBudget` 兜底。

> **落地状态（2026-09-09 两轮迭代已闭环）**：
> - 运行期接入：✅ 首轮已在 `loop_session.go::maybeCompactContext` 接入（每轮模型调用前按需重跑 `BuildContext`）。
> - 全口径 token 估算（含 reasoning）：✅ 首轮已在 `compactor.go::estimateMessageTokens` 补齐。
> - **reserve/百分比触发语义**：✅ 次轮新增 `ContextCompactTriggerPercent`（默认 0.85），触发阈值 = `预算 × 阈值`，显式留出 ~15% reserve 余量，避免临门一脚才压。
> - **防抖动/最小节省护栏**：✅ 次轮新增 `ContextCompactMinSavedTokens`（默认 2000）+ 冷却（`compactFutileRound`）：压缩后节省不足阈值即放弃本次压缩并进入冷却期，避免每轮空转 `BuildContext` 与无谓扰动；对齐 grok-build `min_compactable_tokens` 思想。

---

## 5. 对 mowen-go-v 的落地映射（本轮实现）

| 推荐要素 | mowen 现状 | 本轮落地动作 |
|---|---|---|
| 运行期按需重跑压缩 | 仅启动一次 | `loop_session.go::maybeCompactContext`：每轮模型调用前，超预算或每 N 轮触发 `BuildContext` |
| 全口径 token 估算（含 reasoning） | 此前漏算 | `compactor.go::estimateMessageTokens` 已计入 Content+Reasoning+ToolCalls |
| 百分比/预算触发 | `ContextTokenBudget`/`CharBudget` | 复用 worker 生效预算；`compactEvery` 周期触发 |
| 工具组原子 | `TestDefaultCompactor_TailKeptToolGroupAtomic` | 复用 compactor（head/tail 边界回退到 opener） |
| 工具结果瘦身 | `ToolResultMax` | `contextBuildRequest` 注入 `ToolResultMax` |
| head/tail | `HeadProtect`/`TailRatio` | 注入 worker 生效值 |
| 防抖动 | 缺 | `lastCompactRound` 记账 + `compactEvery` 周期 + 失败放弃不改消息 |
| 可再摘要链 | compactor 已支持（`Summarizer` 钩子） | 保持钩子，未接 LLM 时退化为截断（与 opencode 局部截断一致） |

**结论**：推荐算法即上述混合方案；mowen-go-v 的落地以「运行期接入现有 compactor + 补齐配置/护栏」为主，无需引入远端 LLM 摘要（保持本地、零外部依赖），保留 `Summarizer` 钩子以便后续可选升级为 LLM 摘要。

---

## 6. 续优化落地（2026-09-09 第二轮）

在首轮「运行期接入 + 全口径估算」基础上，补齐文档第 4 节明确点名的两项差距：**reserve/百分比触发语义**与**防抖动/最小节省护栏**。

### 6.1 新增配置（config 层）
| key | 默认 | 含义 |
|---|---|---|
| `ai.context.compactTriggerPercent` | 0.85 | 运行期压缩的百分比触发阈值（0-1）。估算 token 超过「预算×该值」即触发，显式留出 ~15% reserve 余量，避免逼近窗口上限才压（对齐 grok-build 85% + pi/opencode reserve 思想）。 |
| `ai.context.compactMinSavedTokens` | 2000 | 最小节省阈值（token）。压缩后节省 token 不足该值视为「压了等于没压」，放弃本次压缩并进入冷却期（对齐 grok-build `min_compactable_tokens` 思想，防抖动与无谓扰动）。 |

> 读取路径：`aiManagementConfig` → `mergedConfig`（worker 覆盖）→ `loopSessionState.compactTriggerPercent/compactMinSavedTokens`。

### 6.2 触发与护栏（`loop_session.go::maybeCompactContext`）
1. **冷却早退**：若上一次压缩「省不足」发生在 `compactEvery` 轮内，直接跳过，避免预算过小/必保项过多时每轮空转 `BuildContext`（hermes 冷却思想简化版）。
2. **百分比阈值触发**：`threshold = int(budget × triggerPercent)`；`over = est > threshold`。取代旧有的硬 `est > budget`，留出 reserve headroom。
3. **定期触发**：`compactEvery>0 && round-lastCompactRound >= compactEvery` 维持原语义（保证长任务必定瘦身）。
4. **最小节省阈值**：压缩后 `saved = est - EstimateMessagesTokens(msgs)`；`saved < minSaved` → 放弃本次压缩（不写 DB、不改消息、不通知），并置 `compactFutileRound=round` 进入冷却。
5. **可观测性**：日志 `estTokensAfter` 改用压缩后真实 token 估算（此前用字符数 `rpt.EstimatedChars`，口径不一致）；新增 `context_compact_skipped` 事件记录省不足放弃。

### 6.3 验证
- `go build ./...` 通过；`server.exe` 已重编。
- 新增单测（全 PASS）：`TestMaybeCompactContext_TriggerPercent`、`TestMaybeCompactContext_MinSavedThreshold`、`TestMaybeCompactContext_CooldownAfterFutile`。
- 全量 `go test ./...`：26 包中 25 包 ok；唯一 FAIL 为 `bg/impl.TestRunningTasksNotReaped`（依赖真实 `ping` 外部进程建立 running 状态，与本次改动无关，属既有环境相关问题，需另行跟进）。

