# 多轮对话上下文治理优化方案（mowen-go-v）

> 文档版本：v1.0
> 编制日期：2026-09-18
> 输入依据：`D:\dev\gencode\workspace\agent\grok\agent\multi-turn-agent-context-analysis.md`（9 个开源 Agent 源码实读）
> 对照基线：`docs/agentloop-compaction-analysis.md`（2026-09-11，P0/P1/P2 **已全部落地**）+ 当前代码实读
>
> **本方案只列 2026-09-11 之后仍然存在的缺口。** 已落地项（预算与窗口挂钩、9 段摘要、副作用账本、TODO 快照、
> `[原始需求]` 跨压缩保留、冷却替代熔断、O(n) fit ladder、周期性压缩门槛、重复重建观测、压缩审计字段）不再重复。

---

## 0. TL;DR

### 0.1 一句话结论

**本项目在「压缩的艺术」这条路上已经跑赢多数开源实现**（确定性工作台账 + 原始需求硬保留 + TODO 进度快照 + 9 段结构摘要 +
冷却替代熔断 + 收缩护栏，这几项是 opencode / pi / grok-build 里都只有部分实现的）。
真正的欠账集中在另外两条路上：

| 调研归纳的三条路线 | 本项目现状 | 判定 |
|---|---|---|
| **甲：压缩的艺术**（怎么压才不失真） | 已相当完整，仅缺「约束 must-keep + 验收」 | ⚠️ 补 2 项 |
| **乙：状态的外部化**（可回滚 / 运行态重注入） | 仅压缩时注入，无常驻运行态；无回退 | ❌ 结构性欠账 |
| **丙：不进上下文**（工具输出根本不占窗口） | **完全空白**——无 prune、无落盘句柄、截断还是「保头丢尾」 | ❌ 最大缺口 |

### 0.2 优先级总表

| 编号 | 优化项 | 借鉴来源 | 成本 | 收益 | 批次 |
|---|---|---|---|---|---|
| **P0-1** | 工具输出**分类型截断**（终端/日志改「保头+保尾」中段截断） | codex `truncate_middle_chars` + pi 分类 | 极低 | 极高 | S1 |
| **P0-2** | **每轮旧工具输出 prune**（跳最近 2 轮，保护错误信号） | opencode `compaction.ts::prune` | 中 | **极高** | S1 |
| **P0-3** | 摘要**关键约束 must-keep + 验收闸门** | headroom `_KOMPRESS_MUST_KEEP_RE` + SoL-Pi 反向闸门 | 中 | 高 | S2 |
| **P0-4** | **两级循环检测**（同工具+同参数 doom-loop，与停滞分离） | opencode `DOOM_LOOP_THRESHOLD=3` | 低 | 高 | S1 |
| **P0-5** | `recentWorkTail` **保住首条 user**（单轮长任务不再丢起点） | pi `keepRecent` 语义修正 | 极低 | 中高 | S1 |
| **P0-6** | **压缩后「重述计划」提醒** + 回退路径补 `[原始需求]` 独立块 | SoL-Pi `POST_COMPACTION_PLAN_REMINDER` | 极低 | 高 | S2 |
| P1-1 | token 估算**用真实 usage 校准** + 缓存感知阈值 | codex `ensure_server_observed_prefill_from_usage` | 中 | 高 | S3 |
| P1-2 | 大输出**落盘 + 句柄 + 分页回读工具** | SoL-Pi ObservationPack | 中高 | 高 | S3 |
| P1-3 | **运行中插入指令**（interjection） | grok-build `format_interjection` | 中 | 中高 | S3 |
| P1-4 | **剩余预算告知模型**，让它自我收尾 | claude-sdk `task_budget` | 极低 | 中 | S3 |
| P1-5 | 取消时**补合成 cancelled 工具结果** | grok-build `repair_dangling_tool_calls` | 低 | 中 | S3 |
| P1-6 | **多轮回归 e2e 套件**（本次优化的总验收闸） | 自研（行业空白 #3） | 中 | 高 | S2 |
| P1-7 | 压缩**经济性判定**（这次压到底省不省钱） | SoL-Pi `economics.ts` | 中 | 中 | S4 |
| P2-1 | prompt cache 观测 + 前缀稳定化 | headroom / opencode | 中 | 中 | S4 |
| P2-2 | 运行态**常驻重注入**（live zone，限频） | grok-build `system_reminder` | 中 | 中 | S4 |
| P2-3 | 回退 / 文件级快照 | opencode `revert` | 高 | 中高 | S5 |
| P2-4 | 压缩审计前端面板 | 自研（P2-2 审计字段已有，差展示） | 低 | 中 | S5 |
| P2-5 | 跨会话检索记忆 + 跨轮累积危害账本 | hermes FTS5 / 行业空白 #2 | 高 | 可选 | S5 |
| P2-6 | 信念修正（belief revision） | 行业空白 #1，无参考实现 | 高 | 研究性 | — |

### 0.3 三条根因链（本次要打断的恶性循环）

```
R1 工具输出「一头沉」
   clip() 保头丢尾（错误/堆栈/断言失败常在尾部）
 + 旧工具结果永不清理（只在 92k token 触发压缩时才动）
 + 无落盘句柄（原文不可恢复）
   → 上下文单调膨胀 + 模型看不到失败原因 → 反复重试同一命令

R2 压缩粒度过大
   压缩阈值 = maxTokens×0.85×0.85 ≈ 92k token，中间几十轮全是原文
   → 一旦触发就是「整段摘要」这种高失忆动作，而不是渐进瘦身

R3 循环治理过松
   停滞签名要求「工具名+参数+输出」三者全同，且硬阈值 20
   → 「同参数、每次输出略有不同」的真打转（opencode 定义）完全检测不到
```

---

## 1. 现状盘点：21 维能力矩阵（mowen-go-v vs 业界最佳）

图例：✅ 已具备且质量足够 ｜ ⚠️ 有但有缺口 ｜ ❌ 无

| # | 维度 | 业界最佳 | mowen-go-v 现状（代码实读） | 判定 | 本方案 |
|---|---|---|---|---|---|
| 1 | 压缩触发阈值 | codex 缓存感知 / cc-haha 四档 | `tokenBudget=0→maxTokens×0.85`、`triggerPercent=0.85`、周期+新增门槛、`maxReductionRatio=0.8` 收缩护栏 | ✅ | P1-7 增强 |
| 2 | 缓存感知阈值 | codex `BodyAfterPrefix` | ❌ 无（本地估算，无真实 prefill 反馈） | ❌ | P1-1 |
| 3 | 摘要保留用户约束 | headroom must-keep | 9 段摘要 + `[原始需求]` 独立块（`user_queries.go`）；但**摘要文本内无 token 级保护** | ⚠️ | **P0-3** |
| 4 | 压缩结果可验证/作废 | SoL-Pi EPR 双闸门 | ❌ 无（只判「是否为空」「是否压够 20%」） | ❌ | **P0-3** |
| 5 | 尾部原样保护 | opencode 25% 尾部预算 | `recentWorkTail` 从最后一条 user 起、50% 封顶 | ⚠️ 单轮长任务会丢起点 | **P0-5** |
| 6 | **旧工具输出 prune** | opencode 跳最近 2 轮 + 40k 保护 | **❌ 完全没有**（只在压缩时折叠） | ❌ | **P0-2** |
| 7 | 大输出落盘 + 句柄 | SoL-Pi ObservationPack | ❌ 无（`clip` 后直接落库，原文不可恢复） | ❌ | P1-2 |
| 8 | 截断抗信息丢失 | codex 中段截断 | `default_agent.go:1106 clip()` **纯头部截断** | ❌ | **P0-1** |
| 9 | prompt cache 优化 | headroom frozen prefix | 仅 `system_cache.go` 单例复用；无断点、无命中观测 | ⚠️ | P2-1 |
| 10 | 指令/运行态重注入 | grok-build `system_reminder` | 仅**压缩时**注入账本/进度/需求 | ⚠️ | P2-2 |
| 11 | 运行中插入指令 | grok-build interjection | ❌ 队列串行（`ai.queue.maxPerSession`，等当前轮跑完） | ❌ | P1-3 |
| 12 | 回退 / checkpoint | opencode per-step snapshot | ❌ 无 | ❌ | P2-3 |
| 13 | 错误回喂不重发 | 各家共识 | ✅ 工具错误结构化回灌；模型瞬时错误固定间隔重试、4xx/取消不重试 | ✅ | — |
| 14 | 循环检测 / 熔断 | opencode DOOM_LOOP=3 | `StagnationDetector`（要求**输出也相同**，硬阈值 20）+ `TextLoopDetector` | ⚠️ 过松 | **P0-4** |
| 15 | 终止：步数/预算 | claude-sdk `task_budget` 告知模型 | `maxLoopRounds=2000`、`maxModelCalls=5000`、`timeLimitMs=48h`、`e2eMaxIterations` | ✅ 缺「告知模型」 | P1-4 |
| 16 | 中断后可续跑 | grok-build 补合成 cancelled | ✅ `normalize.go::repairOrphanToolPairs` 补 stub；缺 cancelled 语义 | ⚠️ | P1-5 |
| 17 | subagent 上下文隔离 | opencode 完全隔离 | ✅ 画布节点天然隔离，judge/validate 走独立 eval session | ✅ | — |
| 18 | zero-context 委派 | hermes RPC 塌缩 | ⚠️ e2e 节点用**确定性脚本**跑验证（只回流摘要），有雏形 | ⚠️ | P2-5 |
| 19 | 跨会话记忆 / 偏好外置 | hermes Honcho + FTS5 | ❌ 仅 worker 级静态 `userMemory` 文本 | ❌ | P2-5 |
| 20 | 跨轮累积危害 | 行业空白 | ❌ 单轮权限 | ❌ | P2-5 |
| 21 | 多轮评测基建 | 行业空白 | ⚠️ e2e 是前端/功能向，无「多轮上下文质量」回归 | ⚠️ | **P1-6** |

> **结论**：21 维中 ✅ 4 项、⚠️ 8 项、❌ 9 项。9 项 ❌ 里有 4 项（#2/#7/#11/#12）属于「有更好但非必需」，
> 真正必须先补的是 **#6（prune）、#8（截断）、#14（循环检测）** —— 三者共同构成 R1/R3 两条根因链。

---

## 2. P0 方案（6 项）

### P0-1：工具输出分类型截断（终端/日志改「保头 + 保尾」）

**目标**：消除「错误堆栈、断言失败、测试结果摘要被 `clip` 砍掉」——它们几乎总在输出尾部。

**现状代码**：
```go
// src/internal/agent/impl/default_agent.go:1106
func clip(s string, limit int) string {
    ...
    return string(r[:limit]) + "\n…（已截断 " + strconv.Itoa(len(r)-limit) + " 字符）"
}
// :526  forModel := clip(r.Output, toolOutputLimit)   // 落库 + 进上下文的都是这个版本
```

**问题**：`run_terminal_cmd` 跑测试 / 构建 / 日志时，模型真正需要的是「命令头（我在跑什么）+ 尾部失败原因」，
中间才是噪声。现实现只保留头部 → **模型永远看不到失败原因** → 反复重跑同一条命令（R1 的直接成因之一）。

**方案**：按工具语义分类截断（对齐 pi `tools/truncate.ts` 的分类思想 + codex 的中段切法）。

```go
// src/internal/agent/impl/output_truncate.go（新文件）

// TruncateMode 截断形态。
type TruncateMode int
const (
    TruncateHead   TruncateMode = iota // 保头部（代码/文档：开头是定义与结构）
    TruncateMiddle                     // 保头+保尾（日志/测试/终端：尾部是失败原因）
)

// truncateModeByTool 按工具名分类（默认 middle：命令行输出绝大多数是日志形态）。
var truncateModeByTool = map[string]TruncateMode{
    "read_file": TruncateHead, "list_dir": TruncateHead, "grep": TruncateHead,
    "doc_extract_text": TruncateHead, "pdf_extract_text": TruncateHead,
    "run_terminal_cmd": TruncateMiddle,
}

// truncateOutput 分类型截断，并回传「原始规模 + 被砍掉多少」的元信息，
// 让模型知道自己看的是残缺版本（codex 的 Warning: truncated output 思想）。
func truncateOutput(s string, limit int, mode TruncateMode) string {
    if limit <= 0 || len([]rune(s)) <= limit { return s }
    r := []rune(s)
    orig := len(r)
    if mode == TruncateHead {
        return string(r[:limit]) + fmt.Sprintf(
            "\n…[已截断 %d 字符；原始共 %d 字符 / %d 行。如需查看其余部分，请缩小范围重新读取]",
            orig-limit, orig, strings.Count(s, "\n")+1)
    }
    // 中段截断：头 60% / 尾 40%，切点对齐到整行（pi completeLineExcerpt 思想，不切半行）
    headN := limit * 60 / 100
    tailN := limit - headN
    head := string(r[:headN])
    tail := string(r[orig-tailN:])
    head = head[:lastNewline(head)]   // 回退到最后一个换行，避免半行
    tail = tail[firstNewline(tail):]  // 前进到第一个换行
    return head +
        fmt.Sprintf("\n…[中段已省略 %d 字符；原始共 %d 字符 / %d 行。\n"+
            "⚠️ 输出已截断：头部为命令/开始部分，尾部为最终结果或错误信息，中间为省略部分]",
            orig-limit, orig, strings.Count(s, "\n")+1) + tail
}
```

**改动点**：`default_agent.go:526` 的 `clip(r.Output, toolOutputLimit)` → `truncateOutput(r.Output, lim, modeOfTool(tc.Name))`。
`cli`p 保留给前端事件（`eventOutputLimit`）与诊断使用。

**配置**：`ai.agent.toolOutputMiddleRatio=60`（头占比，0–100；0 = 退回纯头部截断）。

**验证**（新增 `output_truncate_test.go`）：

| 用例 | 断言 |
|---|---|
| `TestTruncateMiddle_KeepsHeadAndTail` | 200 行构建日志 → 结果含首行与末行 |
| `TestTruncateMiddle_WholeLineBoundary` | 切点不产生半行 |
| `TestTruncateHead_ForReadFile` | `read_file` 走保头 |
| `TestTruncateMeta_Reported` | 输出含「原始共 N 字符 / M 行」 |

**风险**：极低。唯一影响是回喂文本形态变化；e2e 里若有断言「输出以某前缀开头」需同步。

---

### P0-2：每轮旧工具输出 prune（opencode 式）

**目标**：打断 R1/R2 —— 让「旧工具结果」在**不触发整段压缩**的前提下渐进退场。

**为什么是最高优先级**：当前压缩阈值 ≈ 92k token，而一个终端命令的回喂上限是 20000 字符（≈5–10k token）。
一条命令跑 10 次就占掉半个触发阈值，而这些结果在第 11 轮之后**几乎不再被需要**。
opencode 的做法（`compaction.ts:273`）是每轮结束时原地 prune，跳过最近 2 个 turn，
累计收益超阈值才真正动手。这是本项目**完全没有的一层**。

**方案**：新增 `src/internal/buildmessage/tool_prune.go`。

```go
// PruneOption 旧工具输出清理参数（对齐 opencode PRUNE_PROTECT / PRUNE_MINIMUM）。
type PruneOption struct {
    ProtectRecentTurns int // 跳过最近 N 个 turn（默认 2）
    MinChars           int // 单条小于该字符数不值得清理（默认 1500）
    MinGainTokens      int // 累计收益低于该值不动手（默认 20000，防抖动）
    ProtectErrors      bool // 保护含错误信号的结果（默认 true）
}

// PruneToolOutputs 把「最近 N 个 turn 之外」的大块旧工具结果替换为占位摘要。
//
// 不变量：
//  1. 只改 role=tool 的 Content，**不删消息、不拆工具组**（OpenAI 400 红线）；
//  2. 最近 ProtectRecentTurns 个 turn 完整保留（模型正在用）；
//  3. 含错误/失败信号的结果永不清理（headroom KeepErrorsConstraint 思想：
//     「已失败」这条信息本身是后续决策的依据，清掉会让模型重蹈覆辙）；
//  4. 累计收益不足 MinGainTokens 则整体不动（避免为了省 3k 而扰动上下文）；
//  5. 占位符必须给出「怎么拿回原文」的指引（重新调用 + 关键参数预览）。
func PruneToolOutputs(ms []model.ChatMessage, o PruneOption) ([]model.ChatMessage, PruneReport)
```

占位符形态（保留前 200 字符 preview + 元信息 + 复现参数）：

```
[tool=run_terminal_cmd] 结果已于第 7 轮清理（原始 18422 字符 / 412 行，本次共清理 6 条、约 31k token）。
如需完整内容，请用相同参数重新调用该工具（参数预览：command="npm test -- --run"）。
---- 原文开头预览 ----
> frontend@1.0.0 test
> vitest run
```

错误信号保护（复用 `guard/abnormal_markers.go` 的关键词表，避免两套判定）：
`error|failed|fatal|panic|exception|Traceback|失败|异常|错误|拒绝|denied|not found|不存在` 命中的结果**不清理**。

**调用点**（`loop_session.go:394` 之后）：

```go
// ModelStep：安全边界 = 上一轮工具结果已回喂、本轮模型调用尚未发出（与压缩同一点）
s.maybeCompactContext()
s.maybePruneToolOutputs()   // ← 新增：先渐进瘦身，再让压缩判定基于瘦身后的规模
```

> **顺序很重要**：prune 在压缩**之前**。多数情况下 prune 就能把上下文压回阈值内，
> 从而**避免一次整段摘要**（把「高失忆动作」的触发频次降下来）——这正是路线丙「不进上下文」的核心价值。

**作用范围**：只改内存 `s.messages`，**不落库**（DB 零副作用，红线）。
副作用：会话重建（刷新页面）后原文会从 DB 读回，prune 收益不持久 —— 这是**有意的 fail-safe**，
比「把清理结果写死在历史里、之后再也拿不回原文」更安全。持久化标记（messages 加列）列为 P2 可选。

**可观测**：`dbg.Event(sessionID, "tool_prune", ...)` + `PruneReport{Done, GainTokens, KeptErrors}`，
并计入 `compression.Record`（面板可见）。

**配置**（新增 3 项）：
```
ai.context.pruneProtectTurns=2      # 跳过最近 N 个 turn
ai.context.pruneMinChars=1500       # 单条小于该值不清理
ai.context.pruneMinGainTokens=20000 # 累计收益门槛
```

**验证**（新增 `tool_prune_test.go` + `loop_session_prune_test.go`）：

| 用例 | 断言 |
|---|---|
| `TestPrune_ProtectsRecentTwoTurns` | 最近 2 个 turn 的工具结果一字未改 |
| `TestPrune_ProtectsErrorResults` | 含 `FATAL` 的结果不被清理 |
| `TestPrune_BelowGainNoop` | 总收益 < 门槛时返回原切片（同一底层数组） |
| `TestPrune_ToolGroupAtomic` | assistant.tool_calls 与其 tool 结果仍成对 |
| `TestPrune_PlaceholderHasParams` | 占位符含参数预览与「重新调用」指引 |

**风险与对策**：

| 风险 | 对策 |
|---|---|
| 模型需要早先的工具结果（被清了） | 占位符给出原始规模 + 参数预览 → 可精确重放；且最近 2 turn 保底 |
| 误清「错误结果」导致重蹈覆辙 | 错误信号保护（默认开） |
| 每轮扫描开销 | O(n) 单遍 + 收益不足直接返回；千条消息级 <1ms |

---

### P0-3：摘要关键约束 must-keep + 验收闸门

**目标**：消除「压缩丢掉的正是关键约束而不是废话」（调研 §3 的用户痛点）。

**现状**：9 段摘要 + `[原始需求]` 独立块（`user_queries.go`，确定性硬保留）。
**剩余缺口**：`[原始需求]` 只保留**用户消息原文**（截断 500 字符/条、最多 10 条）；
而**模型自己在对话中确立的约束、用户中途追加的禁令、已验证过的失败方案**仍只存在于 LLM 摘要里——
摘要一旦省略，就永久消失。

**方案**（两道低成本防线，不引入小模型调用）：

**(a) 源头：摘要提示词增加第 10 段「约束与禁令」**

```go
// context_summarizer.go —— summarizationSystemPrompt 追加
`## 10. Constraints and Prohibitions
(List every explicit constraint, prohibition, and rejected approach VERBATIM.
 Include negative/modal wording exactly as stated: 不要/禁止/不得/必须/只能/除非/避免,
 not/never/don't/must/only/avoid/forbidden/unless.
 Also list approaches that were tried and FAILED, so they are not retried.)`
```

> 依据 headroom 实测：加这一段 + token 级保护后，否定词保留率 73.5%→91.9%、情态词 65.5%→96.8%，
> **压缩率仅损失 0.2 个百分点**。代价几乎为零。

**(b) 事后：确定性验收闸门（新增 `buildmessage/constraint_guard.go`）**

```go
// mustKeepTokens 从「待摘要原文」里确定性抽取「丢了会翻转语义」的 token（headroom 思想）。
// 保护两类：① 否定/情态/禁令词（丢了句子变反义）；② 硬实体（数字/路径/UUID/CLI flag，模型无法重建）。
var mustKeepRe = regexp.MustCompile(...)

// VerifySummary 验收摘要：返回缺失的 must-keep token 及其原句。
func VerifySummary(src []model.ChatMessage, summary string) SummaryVerdict

type SummaryVerdict struct {
    Missing []string // 缺失的 must-keep token（按原文出现频次降序，最多 20）
    Rate    float64  // 保留率 = 1 - len(Missing)/len(Total)
    Pass    bool     // Rate >= minKeepRate（默认 0.7）
}
```

处置策略（**不做「整单作废」**，与 SoL-Pi 不同，理由见下）：

```
摘要产出 → VerifySummary
   ├─ Pass           → 正常走 fullReplace
   ├─ 缺失率 > 30%   → 用「补充指令」重试 1 次（把 Missing token 列表塞进提示词，要求必须出现）
   └─ 重试仍不足     → 在 [历史摘要] 之后追加一条确定性的 [关键约束] 块，
                       把缺失 token 所在的**原文句子原样贴出**（限 10 条 × 200 字符）
```

> **为什么不做「验收不过就整单作废」**：SoL-Pi 作废后回退「原文透传」，而我们作废后回退
> `structuralCompact`——那是一条**丢旧消息**的路径，比摘要丢约束更糟。
> 且 SoL-Pi 的强前提是「账本/进度也由 LLM 生成」，而本项目这三块是**确定性注入**的，
> 摘要丢失只影响语义连贯性，用确定性补块即可兜住。

**报告字段**：`Report.MustKeepMissing` / `Report.MustKeepRate`，接入 `context_compact` 事件。

**配置**：`ai.context.summaryMinKeepRate=0.7`（0 = 关闭验收）。

**验证**（新增 `constraint_guard_test.go`）：

| 用例 | 断言 |
|---|---|
| `TestMustKeep_NegativeWords` | 原文含「不要修改配置文件」、摘要删掉「不要」→ 判缺失 |
| `TestMustKeep_RetryThenPatch` | 两次验收不通过 → `[关键约束]` 块出现在输出中且含原句 |
| `TestVerify_AcceptsGoodSummary` | 完整摘要 Pass=true，不产生额外块 |

---

### P0-4：两级循环检测（doom-loop 与 stagnation 分离）

**目标**：消除「在同一工具上反复打转」——这是调研中 opencode 唯一做对、本项目**检测不到**的一类。

**现状**：
```go
// guard/stagnation_detector.go:90
sig := tc.Fingerprint() + "\x01" + nz(result.Output)   // ← 要求「输出也完全相同」
...
stagnated := d.streak >= d.threshold                    // 默认 20（ai.agent.stagnationThreshold）
```

**两个问题**：
1. 签名含输出 → 「同参数、每次输出略有不同（时间戳/随机序/进度百分比）」的真打转**永不命中**；
2. 硬阈值 20 太高 → 20 次调用（可能 20 × 20k 字符回喂）才终止，上下文早已被撑爆。

**方案**：新增 `guard/doom_loop.go`，与现有 `StagnationDetector` 并存、职责分离。

```go
// DoomLoopDetector 「同工具 + 同参数」打转检测（对齐 opencode DOOM_LOOP_THRESHOLD）。
// 与 StagnationDetector 的分工：
//   - DoomLoop   ：签名 = 工具名 + 参数（不含输出）→ 抓「反复重试同一动作」，阈值小（3）、只告警不终止；
//   - Stagnation ：签名 = 工具名 + 参数 + 输出     → 抓「完全卡死」，阈值大（20→12）、可终止。
type DoomLoopDetector struct {
    threshold  int    // 默认 3
    action     string // warn | pause（默认 warn：把决定权留给模型，必要时才暂停工具）
    lastSig    string
    streak     int
}

// Observe 返回 (streak, hit)；只读工具豁免（与 StagnationDetector 一致）。
func (d *DoomLoopDetector) Observe(tc model.ToolCall, sem tsvc.ToolSemantics) (int, bool)

// FeedbackMessage 与 stagnation 的文案区分：强调「换个思路」而非「你重复了」。
func (d *DoomLoopDetector) FeedbackMessage(tc model.ToolCall, streak int) string
```

文案（关键：给出**换参数/换工具/给结论**三条明确出路，而不是泛化指责）：

```
[系统提示] 你已连续 3 次用完全相同的参数调用「grep」（参数：pattern="TODO", path="src"）。
这通常是卡住了：请 ① 换一组参数（如缩小 path、改 pattern）；② 换用其他工具获取信息；
③ 若信息已足够，直接给出结论并停止调用工具。
```

**降级策略**：`warn` → 注入告警；`pause` → 复用现有 `pausedTools` 机制暂停该工具（与
`ShouldHardTerminateOnStagnation` 同构，不新造终止路径）。

**配置**：
```
ai.agent.doomLoopThreshold=3      # 同工具同参数连续 N 次即告警
ai.agent.doomLoopAction=warn      # warn | pause
ai.agent.stagnationThreshold=12   # 20 → 12（需 e2e 回归确认不误伤长任务）
```

**⚠️ 阈值下调的风险**：真实长任务里「同一文件连续 search_replace 5 次」是正常迭代。
对策：① 只针对**非增量**工具签名（对 `search_replace` 这类天然多次调用的工具放宽到 stagnation 阈值）；
② 先以 `warn` 默认上线（只告警不终止），观察一个迭代周期再考虑 `pause`。

**验证**（新增 `guard/doom_loop_test.go`）：

| 用例 | 断言 |
|---|---|
| `TestDoomLoop_SameArgsDiffOutput` | 输出每次不同 → streak 仍累加（现有检测器检测不到） |
| `TestDoomLoop_ReadOnlyExempt` | `read_file` 重复调用不计数 |
| `TestDoomLoop_WarnOncePerStreak` | 同一 streak 只注入一次告警 |
| `TestDoomLoop_IncrementalToolRelaxed` | `search_replace` 用放宽阈值 |

---

### P0-5：`recentWorkTail` 保住首条 user

**目标**：消除「单轮长任务压缩后丢掉任务起点」（调研 §2.2.2 已记录，P1-3 只修了 fit ladder，未修此处）。

**现状代码**：
```go
// compactor.go:247 recentWorkTail
start = lastUser                       // 单轮长任务 → lastUser = 0 → tail = 全部
budget = sizeList(src) × 0.5           // 50% 封顶
if sizeList(tail) > budget { 从最新往回累计，超出即停 }   // ← 丢掉最旧的 50%，含任务起点
```

**方案**（与 `fitForSummarizer` 的 P1-3 保护同构，两处必须对称）：

```go
// recentWorkTail：预算封顶裁剪后，若首条 user 被切掉且它足够短，补回 tail 头部。
// 理由：对单轮长任务而言，首条 user 就是唯一的任务说明；丢掉它等于让模型在摘要里猜目标。
// 代价：首条 user 通常 < 1k token，相对收益可忽略。
if firstUser := indexOfFirstUser(src); firstUser >= 0 {
    if !containsSameUser(tail, src[firstUser]) &&
        c.sizeOfMessage(src[firstUser]) <= firstUserRescueTokens {  // 默认 2000
        tail = append([]model.ChatMessage{src[firstUser]}, tail...)
    }
}
```

**配置**：常量即可（`recentWorkTailFirstUserRescueTokens = 2000`），不新增配置项。

**验证**：`compactor_fullreplace_test.go` 增 `TestRecentWorkTail_RescuesFirstUser`——
构造「单条 user + 30 条工具结果」的历史，断言压缩后输出首条仍是原始 user。

**风险**：极低（仅多保留一条短消息）。

---

### P0-6：压缩后「重述计划」提醒 + 回退路径补 `[原始需求]` 独立块

**目标**：直接对治「压缩后模型重推计划、重做已完成步骤」——调研中点名的最佳实践
（SoL-Pi `POST_COMPACTION_PLAN_REMINDER`：「压缩成功后强制新开一个 turn 让模型重述剩余计划」）。

**方案 (a)**：压缩落地的那一刻，在上下文尾部追加一条**一次性**提醒（不进 system 前缀）：

```
[上下文已压缩] 上面的对话历史刚刚被压缩为摘要。续做前请先用 3–5 条要点重述：
① 已完成（见 [工作台账] / [任务进度]）② 剩余待办 ③ 下一步唯一动作。
⚠️ 已完成项请勿重复执行；修改已有文件前先 read_file 确认最新内容，只做最小增量修改。
```

注入位置：`fullReplace` / `structuralCompact` 组装完成后追加（**尾部**，不动 system 前缀，保缓存）。
生命周期：仅在下一次模型调用中生效，下一轮由 `normalize` 自然淘汰（或显式移除，二选一，建议显式移除以省 token）。

**方案 (b)**：`structuralCompact` 目前只调 `attachWorkLedger` + `attachTodoSnapshot`，
**没有** `attachUserQueries`——它的 `[原始需求]` 是内嵌在摘要块里的 `<user_queries>`（会被下次摘要改写）。
两条压缩路径会交替发生（摘要器冷却时回退），必须同构：

```go
// compactor.go structuralCompact 末尾（对齐 fullReplace 的注入顺序）
assembled = c.attachUserQueries(assembled, history, r)   // ← 新增
assembled = c.attachWorkLedger(assembled, history, r)
assembled = c.attachTodoSnapshot(assembled, history, r)
```

> 注意：`collectUserQueries` 已兼容内嵌 `<user_queries>` 块（`user_queries.go:69`），
> 从 structuralCompact 切到 fullReplace 不会丢需求；此处补齐是为了**回退路径也有独立块**。

**验证**：`TestStructuralCompact_AttachesUserQueriesBlock`；e2e 断言压缩后 markers.queries=true。

---

## 3. P1 方案（7 项）

### P1-1：token 估算用真实 usage 校准 + 缓存感知阈值

**问题**：`EstimateTokens`（`compactor.go:37`）是分字符启发式（ASCII 0.25 / CJK 1.0 / 其他 0.5），
与真实 tokenizer 有系统性偏差；偏差方向未知时，压缩要么过早（浪费）要么过晚（爆窗）。

**方案**：
1. 每次模型响应若带 `usage.prompt_tokens`（`accumulateUsage` 已在 `loop_session.go:420` 收集），
   记录 `est vs actual` 比值，维护会话级滑动校准系数 `calibration = median(actual/est)`（夹在 [0.7, 1.4]）；
2. 触发判定改用校准后的估算：`estAdj = int(float64(est) * calibration)`；
3. **缓存感知**（codex `BodyAfterPrefix` 简化版）：若响应返回 `prompt_tokens_details.cached_tokens`，
   则有效增长 = `est - cachedTokens`（被缓存的前缀几乎免费，不该成为压缩理由）；
   无该字段时退化为当前行为。

**落点**：`compactState` 增加 `calibration float64` / `cachedBaseline int`；`maybeCompactContext` 内使用。
**配置**：`ai.context.tokenCalibration=1`（0=关闭自动校准，用固定值）、`ai.context.cacheAwareTrigger=true`。

**风险**：provider 不返回 usage 时全链路降级为现状，零影响。

---

### P1-2：大输出落盘 + 句柄 + 分页回读

**问题**：`default_agent.go:526` 先 `clip` 再落库 → **原文永久丢失**，后续无论 prune 还是压缩都拿不回。

**方案**（SoL-Pi ObservationPack 简化版）：
1. `toolOutputPersistChars`（默认 50000）：超阈值时先写全文到 `<rootDir>/tool-outputs/<sha256>.txt`（7 天清理）；
2. 回喂改为：`[tool=X] 输出过大已落盘（原始 N 字符 / M 行）` + **首尾各 512 字节的完整行**
   （`completeLineExcerpt`，不切半行）+ `完整内容：<path>`；
3. 新增只读工具 `read_output(path, offset, limit)`：按**字节 offset** 分页（上限 16KB / 400 行，
   UTF-8 边界安全），返回 `next_offset` + `eof`；
4. **fail-open**：写盘失败 / 路径非法 / 任何异常 → 一律退回当前 `truncateOutput` 行为，绝不因落盘失败打断主流程。

**依赖顺序**：必须在 P0-1 之后（截断形态已定），且与 P0-2 互补（prune 的占位符可改为指向落盘路径，
从「重新调用」升级为「可精确回读」——**这才是完整形态**）。

---

### P1-3：运行中插入指令（interjection）

**问题**：用户在长任务跑动中发新消息 → 进队列，等当前轮（可能几十步）跑完才被处理。

**方案**（grok-build `format_interjection`）：
1. 在**工具边界**（ToolStep 结束、下一轮 ModelStep 之前）检查队列里的用户新消息；
2. 命中则包装后注入：
   ```
   The user sent a message while you were working:
   <user_query>…</user_query>
   请先响应用户的新要求；完成后务必继续完成此前未完成的任务。   ← 尾部提醒，防丢弃手上工作
   ```
3. 配套：可编辑队列（排队中的消息允许就地修改）—— 前端工作量，可二期；
4. 限流：单轮最多注入 1 次；超 25KB 截断。

**风险**：中。会让「停止/取消」的语义变复杂（用户到底是想打断还是插话？）。
建议：只在**非取消**路径生效，且 UI 明确区分「插话」与「停止」两个按钮。

---

### P1-4：剩余预算告知模型（让它自我收尾）

**问题**：`maxLoopRounds=2000` / `timeLimitMs=48h` 是硬性截断，模型不知道自己还剩多少。

**方案**：剩余额度低于阈值时注入一条提醒（claude-sdk `task_budget` 思想）：
```
[系统提示] 本任务剩余额度：轮次 12/2000、时长约 45 分钟。请优先收尾：
① 汇总已完成的工作；② 明确列出未完成的项；③ 不要开始新的大块工作。
```
**配置**：`ai.agent.budgetRemindRounds=20`（剩余轮次低于该值开始提醒）。成本几乎为零。

---

### P1-5：取消时补合成 cancelled 工具结果

**问题**：用户 Ctrl+C / 点停止时，assistant 的 tool_calls 可能没有对应结果。
当前靠**下次请求时** `repairOrphanToolPairs` 补 `[工具结果缺失，已由系统补齐]`——
能续跑，但模型不知道「是因为用户取消」，可能误以为工具坏了而重试。

**方案**（grok-build `repair_dangling_tool_calls`）：在取消路径（而非下次请求）显式补：
```
[工具调用已被用户取消，未产生结果]   ← 语义明确，模型不会把它当作工具故障
```
**落点**：`loop_session.go` 取消分支 + `default_agent.go` 主循环取消分支（两条路径都要）。

---

### P1-6：多轮回归 e2e 套件（本次优化的总验收闸）

**背景**：调研 §10.3 指出 9 个项目**全都没有多轮评测**——这是行业空白，也是最容易做出差异化的地方。

**方案**：新增 `e2e/run_multi_turn_context.sh` + `e2e/verify_multi_turn_context.js` + `e2e/fake_llm_context.js`。

场景：假模型驱动一个 **20 轮、每轮产生大块工具输出**的固定脚本任务（不依赖真实模型，可重复）。

**断言清单（12 条）**：

| # | 断言 |
|---|---|
| 1 | 任务能跑完 20 轮，未触发 context overflow |
| 2 | `tool_prune` 事件发生 ≥1 次，且 `gainTokens > 0` |
| 3 | 最近 2 个 turn 的工具结果**未被**清理 |
| 4 | 含 `FATAL` 的工具结果**未被**清理 |
| 5 | 上下文 token 曲线**不单调暴涨**（末轮 ≤ 峰值 × 1.2） |
| 6 | 压缩次数 ≤ 2（prune 生效后整段摘要频次下降） |
| 7 | 压缩后上下文含 `[历史摘要]` / `[原始需求]` / `[工作台账]` / `[任务进度]` |
| 8 | 压缩后仍存在 `role=user`（400 红线） |
| 9 | 压缩后存在「重述计划」提醒块 |
| 10 | 同一交付物 `write_file` ≤ 1 次（无重复重建） |
| 11 | doom-loop：连续 3 次同参数调用 → 注入告警且不终止 |
| 12 | 终端输出截断后**尾部错误信息仍在**（P0-1 验收） |

> **e2e 三坑（沿用项目记忆）**：① Git Bash `/d/...` 传给 Windows node 会 MODULE_NOT_FOUND → 用 `pwd -W`；
> ② worker 名带随机后缀防 `DUPLICATE_NAME`；③ 服务器进程设 `NO_PROXY=127.0.0.1,localhost`。
> 端口：新套件用 **8393 / 8392**（defer 8399/8398、diag 8397/8396、compaction 8395/8394 已占用）。
> 新二进制跑前先清 `e2e/.run/.mowen-*`。

---

### P1-7：压缩经济性判定（可选，视 provider 计费模型而定）

**依据**：SoL-Pi `economics.ts` —— `compact ⇔ compressible && (windowProtection || economic)`。

简化实现：
```
savingTokens     = estBefore - estAfter
summaryCost      = summaryInputTokens + summaryOutputTokens   // 本次摘要调用的额外开销
breakevenReqs    = summaryCost / savingTokens                 // 需要多少次后续请求才能回本
horizon          = 预计剩余请求数（用 maxLoopRounds - round 粗估）
economic         = breakevenReqs <= horizon
```
不划算时跳过压缩（靠 prune 兜底）。**前提**：需要 provider 返回 usage；否则退化。

---

## 4. P2 方案（5 项，摘要）

| 编号 | 项目 | 要点 | 依赖 |
|---|---|---|---|
| P2-1 | prompt cache 观测 + 前缀稳定化 | ① 记录 `cached_tokens` 到 `round_traces` 与面板；② 工具定义按 key **字典序稳定排序**（cc-haha 教训：排序变动会击穿下游全部缓存）；③ 保证 `[历史摘要]→[原始需求]→[工作台账]→[任务进度]` 顺序恒定；④ 研究 headroom `_restore_frozen_prefix`（压完把前 N 条原样盖回去）是否值得引入 | P1-1 |
| P2-2 | 运行态常驻重注入 | 把 `[工作台账]/[任务进度]` 做成**尾部 live zone 块**（不进 system 前缀），每 N 轮或内容变化时注入。与 P0-6 的一次性提醒互补 | P0-2 |
| P2-3 | 回退 / 文件级快照 | 只对 `write_file`/`search_replace` 影响的文件保存 before 内容到 `<rootDir>/snapshots/<session>/<round>/`，提供「回到第 N 轮」UI。成本高，先做只读预览版 | — |
| P2-4 | 压缩审计前端面板 | `context_compact` 事件已有全部字段（`ledgerFilesBefore`/`readFiles`/`todoItems`/`userQueriesKept`/`summaryChars`/`summaryInputTrimmed`/`repeatSuspects`），差一个展示入口 | — |
| P2-5 | 跨会话检索记忆 + 跨轮累积危害账本 | 前者：messages 表 FTS5（unicode61 + trigram + CJK，损坏降级 LIKE）；后者：会话级敏感操作计数 + 累计阈值（行业空白，可做差异化） | — |
| P2-6 | 信念修正（belief revision） | 行业空白、无参考实现。研究性：在 plan 结构里维护「decision + evidence」二元组，新信息到来时触发重估。**不建议本迭代投入** | — |

---

## 5. 配置项汇总（新增/调整）

> ⚠️ 项目红线：**新增可配置项必须同时改四处**
> ① getter（`config/aimgmt.go` + `config/merged.go` + `fs_handler_test.go` 的 `stubConfig` 桩）
> ② `fields` 表（`aimgmt.go` 的字段定义切片）
> ③ `config/resources/ai-default-specs.properties` 默认值
> ④ `userFileKeys`（**已提升为包级变量**，漏登记则 UI 不显示且修改不落盘）

| 键 | 建议值 | 用途 | 批次 |
|---|---|---|---|
| `ai.agent.toolOutputMiddleRatio` | `60` | 中段截断的头部占比（0 = 退回纯头部截断） | P0-1 |
| `ai.context.pruneProtectTurns` | `2` | prune 跳过最近 N 个 turn | P0-2 |
| `ai.context.pruneMinChars` | `1500` | 单条小于该值不清理 | P0-2 |
| `ai.context.pruneMinGainTokens` | `20000` | prune 累计收益门槛 | P0-2 |
| `ai.context.summaryMinKeepRate` | `0.7` | 摘要 must-keep 验收下限（0 = 关闭） | P0-3 |
| `ai.agent.doomLoopThreshold` | `3` | 同工具同参数连续 N 次告警 | P0-4 |
| `ai.agent.doomLoopAction` | `warn` | warn / pause | P0-4 |
| `ai.agent.stagnationThreshold` | `20` → **`12`** | 停滞硬阈值（需 e2e 回归） | P0-4 |
| `ai.context.tokenCalibration` | `1` | 估算校准系数（0 = 关闭自动校准） | P1-1 |
| `ai.context.cacheAwareTrigger` | `true` | 缓存感知阈值（无 usage 时自动降级） | P1-1 |
| `ai.context.toolOutputPersistChars` | `50000` | 超该值落盘换句柄（0 = 关闭） | P1-2 |
| `ai.agent.interjectionEnabled` | `false` | 运行中插话（默认关，验证后开） | P1-3 |
| `ai.agent.budgetRemindRounds` | `20` | 剩余轮次低于该值提醒模型收尾 | P1-4 |
| `ai.context.compactEconomicCheck` | `false` | 压缩经济性判定（默认关） | P1-7 |

---

## 6. 验证方案

### 6.1 单元测试（新增/扩充）

| 文件 | 新增用例 |
|---|---|
| `agent/impl/output_truncate_test.go`（新） | 4 条（见 P0-1） |
| `buildmessage/tool_prune_test.go`（新） | 5 条（见 P0-2） |
| `agent/impl/loop_session_prune_test.go`（新） | prune 调用点 + 与压缩的先后顺序 |
| `buildmessage/constraint_guard_test.go`（新） | 3 条（见 P0-3） |
| `agent/guard/doom_loop_test.go`（新） | 4 条（见 P0-4） |
| `buildmessage/compactor_fullreplace_test.go` | `TestRecentWorkTail_RescuesFirstUser`、`TestStructuralCompact_AttachesUserQueriesBlock` |
| `config/aimgmt_test.go` | 新增配置项的 getter 回退链 |

### 6.2 e2e

- 新增 `e2e/run_multi_turn_context.sh` + `verify_multi_turn_context.js` + `fake_llm_context.js`（P1-6，12 条断言）；
- 回归既有套件：`bash e2e/run_all.sh`（含 compaction_ledger / verify_trace / model_retry 等）。

### 6.3 构建

```bash
cd src && go build ./... && go vet ./... && go test ./...
cd src && go build -o ../server.exe ./cmd/server    # go:embed，静态改动必须重编
# 前端已按职责切成 src/internal/web/static/split/<目标>/NN-*，没有整体文件了：改之前先认准分片，
# 往 static/ 放回 app.js 之类是不会生效的（internal/web/repo_size_fence_test.go 会测红）。
# JS 语法检查要先拼接（go build 不校验 JS）：
cd src/internal/web/static/split && cat app.js/* > ../../../tmp/join_app.js && node --check <仓库绝对路径>/tmp/join_app.js
```

---

## 7. 落地路线

| 阶段 | 内容 | 预期收益 | 风险 |
|---|---|---|---|
| **S1** | P0-1 + P0-2 + P0-5 | 上下文膨胀速度显著下降；尾部错误可见；单轮长任务不丢起点 | 低（P0-2 需 e2e 覆盖） |
| **S2** | P0-3 + P0-4 + P0-6 + **P1-6（e2e 套件）** | 约束不再被压没；打转可被发现；压缩后先重述再动手 | 中（P0-4 阈值需观察） |
| **S3** | P1-1 + P1-2 + P1-4 + P1-5 | 估算校准；原文可回读；模型会自我收尾；取消语义明确 | 中（P1-2 落盘引入 I/O） |
| **S4** | P1-3 + P1-7 + P2-1 + P2-2 | 插话；省成本；缓存可观测；运行态常驻 | 中高 |
| **S5** | P2-3 + P2-4 + P2-5 | 可回退；可审计；跨会话记忆 | 高 |

> **建议 S1 单独一个 PR 先行**：P0-1 + P0-5 是纯函数改动（极低风险），P0-2 是新增模块 + 单点调用，
> 三者合起来正好打断 R1 根因链，且不触碰任何已有压缩逻辑。

---

## 8. 红线（勿违反）

1. **任何压缩/prune 路径产出后，`messages` 中至少有一条 `role=user`** —— 否则 OpenAI 兼容端
   `HTTP 400 No user query found in messages.` → 整轮判死。
2. **工具组原子**：绝不把 `assistant.tool_calls` 与对应 `role=tool` 结果拆散（prune 只改 Content，不删消息）。
3. **`ensureSystemPrefix` 不得丢弃内容不同的 `conv[0]`** —— 那是 `[历史摘要]`，不是过期 system。
4. **不得复活 `DeliverableGuard`** 这类「判定重复就终止任务」的机制；反重复只做观测与提示。
5. **工作台账 / 任务进度 / 原始需求必须是确定性字符串规则**，不得引入 LLM 判定路径。
6. **P1-2 落盘必须 fail-open**：任何异常都退回截断，绝不因落盘失败打断主流程。
7. **新增配置项四处联动**（getter / fields / properties / `userFileKeys`），漏一处则 UI 不显示且修改不落盘。
8. 静态/Go 改动必须 `cd src && go build -o ../server.exe ./cmd/server`（含 `go:embed`）。

### 明确不做（附理由）

| 不做 | 理由 |
|---|---|
| 摘要「验收不过整单作废」（SoL-Pi EPR） | 本项目作废后回退 `structuralCompact`（丢旧），比丢约束更糟；且账本/进度是确定性注入，用补块即可兜住 |
| 「判定重复就终止任务」 | 会把正常的迭代精修误判为重复劳动而腰斩（历史教训，红线 4） |
| 信念修正（P2-6） | 行业空白、无参考实现，本迭代不投入 |
| prune 结果落库持久化 | 落库即不可逆，违背 fail-safe；收益不持久可接受（P2 可选加列） |

---

## 9. 实施状态（2026-09-18：P0 六项已全部落地并验证）

> 本轮完成度：**P0 六项（S1+S2 批次）全部落地**；P1/P2 未动（见 §7 路线，仍按 S3–S5 排期）。
> 与 `docs/anti-amnesia-recall-design.md` 的关系：那份文档解决「丢得起」（副仓 + 召回 + 锚点），
> 本轮解决「装得下且丢得对」——两者合起来才治得住失忆。

### 9.1 改动清单

| 项 | 落点 | 关键实现 |
|---|---|---|
| **P0-1** 分类型截断 | `agent/impl/output_truncate.go`（新增） | `TruncateHead`/`TruncateMiddle` 两形态；`modeOfTool` 按工具分类（默认中段截断）；切点对齐整行、回传「原始 N 字符 / M 行」；`default_agent.go:574` 的 `clip` 换为 `truncateOutput`（`clip` 保留给前端事件） |
| **P0-2** 旧工具输出 prune | `buildmessage/tool_prune.go`（新增）+ `loop_session.go::maybePruneToolOutputs` | 每轮**先于** `maybeCompactContext` 执行；跳最近 N 个**模型轮次**（按 assistant 计数，不是 user）；保护失败信号；收益不足整单不动；占位符含参数预览与原始规模；只改内存、不落库 |
| **P0-3** 约束 must-keep + 验收 | `buildmessage/constraint_guard.go`（新增）+ `compactor.go::guardSummary` + 摘要提示词 §10 | 确定性抽「否定/情态词 + 硬实体」；`VerifySummary` 验收 → 不通过则带「必须保留清单」重试一次 → 仍不足则贴**原句**补块 `[关键约束]` |
| **P0-4** 两级循环检测 | `guard/doom_loop.go`（新增）+ `handleToolCalls` + `loopSessionState.doom` | 签名 = 工具名 + 参数（**不含输出**）；阈值 3、`warn`/`pause`；只读豁免、同 streak 只告警一次、增量编辑类工具（search_replace 等）放宽 3 倍；`stagnationThreshold` 20→12 |
| **P0-5** 首条 user 保护 | `compactor.go::recentWorkTail` | 预算封顶裁掉开头后，若首条 user 被切且 ≤2000 token 则补回 tail 头部（与 `fitForSummarizer` 的既有保护对称） |
| **P0-6** 压后重述提醒 + 回退补需求块 | `compactor.go::compactReminder` / `structuralCompact` | 两条压缩路径**同构**注入一次性提醒块；提醒/补块均**紧跟摘要**，不占用「末条 = 最近工作成果」的位置；`splitForResummary` 剔除提醒块防累积 |

### 9.2 新增配置项（均已四处联动：getter / fields / properties / userFileKeys）

`ai.agent.toolOutputMiddleRatio=60`、`ai.context.pruneProtectTurns=2`、`ai.context.pruneMinChars=1500`、
`ai.context.pruneMinGainTokens=20000`、`ai.context.summaryMinKeepRate=0.7`、`ai.agent.doomLoopThreshold=3`、
`ai.agent.doomLoopAction=warn`，以及 `ai.agent.stagnationThreshold` 20→**12**。

### 9.3 验证证据

- **单测 21 条新增**（全绿）：`output_truncate_test.go` 5、`tool_prune_test.go` 7、`constraint_guard_test.go` 4、
  `doom_loop_test.go` 6（含「输出不同也要累加」这一条旧检测器命不中的用例）、
  `compactor_fullreplace_test.go` 增 `TestRecentWorkTail_RescuesFirstUser` / `TestStructuralCompact_AttachesUserQueriesBlock` /
  `TestFullReplace_AttachesCompactReminder`、摘要提示词 §10 断言。
- **`go build ./...` + `go vet ./...` 全通过**；`go test ./...` 仅 `bg/impl::TestRunningTasksNotReaped` 偶发失败
  （单独复跑通过，属既有时序 flaky，与本次改动无关）。
- **e2e 全量 `bash e2e/run_all.sh`（11 套件，259s）**：8 PASS / 3 失败，失败项全部经 **HEAD 基线二进制
  （`git worktree add <HEAD>` 另编一份 server.exe，`MOWEN_E2E_BIN` 指过去复跑同套件）** 逐一对照确认。

  | 套件 | 本轮结果 | HEAD 基线结果 | 结论 |
  |---|---|---|---|
  | `harness_selfcheck` / `defer_render` / `frontend_diag` / `model_retry` / `task_debug_modal` / `verify_trace` / `quick_model` / `image_preview` | PASS（10/11/13/6/27/84/5/10 条断言全绿） | — | 无回归 |
  | `compaction_ledger` | PASS=10 FAIL=1（「至少发生 1 次压缩」done=0） | 同项同样 FAIL | 改动前既有失败 |
  | `e2e_canvas_topology` | PASS=7 FAIL=1（「测试收敛分支按工具调用路由」） | 同项同样 FAIL（7/1） | 改动前既有失败 |
  | `e2e_node_capability` | PASS=7 FAIL=2（E2E 默认工具白名单勾选不一致） | 同项同样 FAIL（7/2） | 改动前既有失败 |

  三处既有失败的共同点：断言对象（压缩计数上报 / e2e 模板边语义 / 节点能力白名单）**均不在本轮改动面内**，
  且基线复跑的失败条目与数量完全一致，可排除回归。

### 9.4 过程中修掉的两个真问题（测试驱动发现）

1. **注入块污染 `Dropped` 恒等式**：`structuralCompact` 原先把「注入块之后的长度」当作 base 计算 Dropped，
   新增 `[原始需求]`/提醒块后 base 被抬高 → `Dropped=0` → `Truncated=false`，压缩明明发生了却报没发生
   （连累 4 条既有单测）。改为**在注入块之前取快照**——注入块是压缩新造的，不是「保留下来的历史」。
2. **提醒块占位争议**：初版把提醒追加到上下文末尾，结果顶掉了「末条 = 最近工具结果」这一既有不变量。
   改为**紧跟摘要**（模型读完摘要立刻读到行动指令，末条仍留给最新工作成果）。

### 9.5 遗留（下一轮）

- **P1-6 多轮回归 e2e**（12 条断言）尚未建：本轮靠单测 + 既有 compaction 套件验收，缺「20 轮大输出」的总验收闸。
- P0-2 的占位符目前指向「重新调用该工具」；待 **P1-2 落盘 + `read_output`** 后可升级为「按路径精确回读」。

---

## 附录 A：调研机制 → 本项目落点映射

| 调研中的最佳实践 | 来源 | 本项目落点 |
|---|---|---|
| `truncate_middle_chars` 保头保尾 + 回传原始规模 | codex | **P0-1** `agent/impl/output_truncate.go` |
| `prune()` 跳最近 2 轮 + 保护 skill 产物 | opencode | **P0-2** `buildmessage/tool_prune.go` |
| `_KOMPRESS_MUST_KEEP_RE` 否定/情态词保护 | headroom | **P0-3** `buildmessage/constraint_guard.go` |
| `validateReceipt()` 反向闸门（有失败信号必须有失败证据） | SoL-Pi | **P0-3** 验收闸门（改为补块而非作废） |
| `DOOM_LOOP_THRESHOLD=3` 同工具同参数 | opencode | **P0-4** `guard/doom_loop.go` |
| `POST_COMPACTION_PLAN_REMINDER` 压缩后重述计划 | SoL-Pi | **P0-6** 压缩后提醒块 |
| `separate_prior_user_queries` 跨压缩永存 | grok-build | 已有 `user_queries.go`；**P0-6** 补齐回退路径 |
| ObservationPack 内容寻址落盘 + 字节 offset 分页 | SoL-Pi | **P1-2** `tool-outputs/` + `read_output` |
| `format_interjection()` + 可编辑队列 | grok-build | **P1-3** |
| `repair_dangling_tool_calls()` 补合成 cancelled | grok-build | **P1-5** |
| `task_budget` 把剩余预算告诉模型 | claude-sdk | **P1-4** |
| `ensure_server_observed_prefill_from_usage` 缓存感知 | codex | **P1-1** |
| `economics.ts` 压缩是否划算 | SoL-Pi | **P1-7** |
| `_restore_frozen_prefix` 压完把前 N 条盖回去 | headroom | **P2-1**（研究） |
| per-step snapshot + revert 反向补丁 | opencode | **P2-3** |
| `system_reminder` 每帧渲染 TODO / 后台任务 | grok-build | **P2-2** |
| FTS5 ×3 跨会话检索 | hermes | **P2-5** |
| 会话级危害账本 | 行业空白 | **P2-5** |
| 多轮回归评测 | 行业空白 | **P1-6** |

## 附录 B：代码落点索引（当前）

| 关注点 | 文件:行 |
|---|---|
| 工具结果截断（**要改**） | `src/internal/agent/impl/default_agent.go:1106`（`clip`）、`:526`（`forModel := clip(...)`） |
| 工具执行入口 | `src/internal/agent/impl/default_agent.go:516`（`execTool`） |
| loop 每轮模型调用 | `src/internal/agent/impl/loop_session.go:379`（`ModelStep`）、`:394`（`maybeCompactContext`） |
| 运行期压缩触发与护栏 | `src/internal/agent/impl/context_compact.go:147`（`maybeCompactContext`） |
| 压缩引擎 / fullReplace | `src/internal/buildmessage/compactor.go:126` / `:183` |
| `recentWorkTail`（**要改**） | `src/internal/buildmessage/compactor.go:247` |
| `structuralCompact`（**要补注入**） | `src/internal/buildmessage/compactor.go:449`、`:534-536` |
| 台账 / 已读 / 进度 / 需求注入 | `work_ledger.go:653`、`todo_ledger.go`、`user_queries.go:94` |
| 停滞检测（**要拆分**） | `src/internal/agent/guard/stagnation_detector.go:90`（签名）、`:103`（阈值） |
| 文本空转检测 | `src/internal/agent/guard/text_loop_detector.go:61` |
| 工具步骤共享循环（停滞落点） | `src/internal/agent/impl/loop_session.go:657` |
| 孤儿工具对修复 | `src/internal/buildmessage/normalize.go:45` |
| token 估算（**要校准**） | `src/internal/buildmessage/compactor.go:37`（`EstimateTokens`） |
| 摘要提示词 | `src/internal/agent/impl/context_summarizer.go:26` |
| 系统提示缓存（prompt cache） | `src/internal/buildmessage/system_cache.go:21` |
| 默认配置 | `src/internal/config/resources/ai-default-specs.properties:52-101`（context 段） |
| 配置 getter | `src/internal/config/aimgmt.go:402`（`ContextTokenBudget`）、`merged.go` 同名回退 |
| `fields` 表 / `userFileKeys` | `src/internal/config/aimgmt.go`（`fields` 切片与 `:750 var userFileKeys`；`aimgmt_drift_test.go` 守护二者一致） |
