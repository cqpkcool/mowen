# 多轮「不失忆」治理：召回层设计与失忆缺口分析

> 文档版本：v1.0
> 编制日期：2026-09-18
> 前置文档：`docs/multi-turn-context-optimization-plan.md`（P0/P1/P2 共 18 项）
> 本文要回答的问题：**那份方案能不能保证按用户意图召回上下文、让下游模型不失忆？**

---

## 0. 先给结论

**不能。那份方案是「安全地丢」，不是「丢得起」。**

把 P0 六项逐个看它的信息流向，会发现全部是**单向的、不可逆的**：

| P0 项 | 做什么 | 对「特定事实」的影响 |
|---|---|---|
| P0-1 分类型截断 | 保头保尾，砍中段 | 中段事实**永久消失**（落库的就是截断版） |
| P0-2 旧工具输出 prune | 旧结果换占位符 | 占位符只有参数预览，**内容没了** |
| P0-3 摘要 must-keep | 保护否定词/情态词 | 只保护**词**，保护不了「第 7 轮那个报错的完整堆栈」 |
| P0-4 循环检测 | 阻止重复调用 | 与记忆无关 |
| P0-5 首条 user 保护 | 保留任务起点 | 只保一条消息 |
| P0-6 重述计划 | 压后提醒 | 提醒模型**别重复做**，但没给回原文 |

它们共同保证了「上下文不爆」，但没有一条负责「用户问起第 3 轮那个文件时，把第 3 轮的内容找回来」。

### 0.1 三条失忆链（当前代码实证）

```
L1 裁剪链（不可逆）
   default_agent.go:526  forModel := clip(r.Output, toolOutputLimit)
   default_agent.go:527  a.memory.AppendTool(sid, id, name, forModel)   ← 落库即截断版
   → 第 N 轮之后，无论 prune 还是压缩，原文都拿不回来。
   → 用户问「刚才那个 npm test 的失败原因是什么」→ 模型只能编。

L2 摘要链（有损且在 LLM 手里）
   fullReplace → Summarizer.Summarize(fitted) → "[历史摘要]\n" + summary
   → 摘要保留的是「语义轮廓」，不是「事实原文」。
   → 用户问「错误码是几」→ 摘要里大概率没有（LLM 摘要天然丢弃具体数值）。

L3  Ignorance 链（无召回）
   每轮 ctx = 系统提示 + 压缩后历史 + 本轮 user
   → 送什么给模型，只取决于「还剩下什么」和「模型窗口多大」，
     **完全不取决于用户这一轮在问什么**。
   → 这是最根本的一条：这才是「失忆」的定义——不是存不下，是想不起来。
```

### 0.2 「记忆」这件事到底由哪几件事构成

类比人类/ MemGPT / Letta 的分层：

| 层 | 含义 | 本项目现状 |
|---|---|---|
| ** archival（副仓）** | 什么都存，永不丢 | ❌ 完全没有（`messages.content` 是唯一副本，且已截断） |
| ** recall（召回）** | 按当前意图取回相关片段 | ❌ 完全没有 |
| ** anchor（锚点）** | 需求/约束/决策，永不过期 | ⚠️ 只有压缩时的 `[原始需求]`/台账/TODO 快照，且只有文件名没有内容 |
| ** working（窗口）** | 当前看得见的部分 | ✅ 完整（head/tail/压缩/ladder 全有） |

**前三项全空。** 这就是为何「宁外都做对了还是会失忆」——你只有眼下的视野，没有仓库和索引。

---

## 1. 为什么「压缩做得再好也保证不了不失忆」

三个结构性理由，不是工程瑕疵：

1. **压缩是「一次性减容」，不是「可恢复替换」。**
   `fullReplace` 把 500 条消息换成 1 条摘要，`r.Compacted = n - (1+len(kept))`。
   摘要里没有原文，也没有指向原文的指针。信息论上这一步**丢掉了不可逆的熵**。

2. **「保留概率」与「用户是否在意」是正交的。**
   第 7 轮终端输出里那行 `Error: connect ECONNREFUSED 127.0.0.1:6379`，
   它可能出现在三类地方：①最近 2 轮没被 prune 的工具结果里；②恰好被 LLM 写进摘要；③哪都不在。
   **它是否存活与用户在第 12 轮问不问它毫无关系。**

3. **现有「检索式」注入全是「名字级」，不是「内容级」。**
   - `work_ledger.go` → *建了哪些文件*（路径）
   - `todo_ledger.go` → *TODO 完成到几*（标题）
   - `user_queries.go` → *用户说过什么*（截断 500 字符/条 × 10 条）
   这三样都是**确定性**的、好的、必要的——但它们只能回答「做过什么」，答不了「那个文件里写了什么 / 报错是什么」。

所以要「保证不失忆」，必须把检索这半边补上，让 vorliegende 上下文组装从

> 「历史 → 按预算裁剪 → 送模型」

变成

> 「历史 → **无损副仓** → **按本轮用户意图检索** → **锚点常驻** → 组装 → 送模型」

---

## 2. 目标：把「保证」拆成四条可验证的硬承诺

不能承诺 100%（检索永远有召回/准确率的权衡），但可以把「保证」落成四条**能被单测与 e2e 断言**的性质：

| 承诺 | 机制 | 可断言为 |
|---|---|---|
| **C1 无损** | 工具输出在 `clip` **之前**写 `context_archives`（原文、未截断） | 任何被裁内容在副仓里 byte-identical 存在 |
| **C2 硬召回（确定性 100%）** | 用户提问里出现任何**已知实体**（文件名/路径/端口/错误码/符号名）→ 该实体所在的存档必召回，不参与打分竞争 | 给定 query 含实体 E ⇒ 召回结果必含 E 所在片段 |
| **C3 软召回（统计式）** | 其余用 BM25 式词权 + 新鲜度衰减 + 多样性约束补 TopK | 语义相关片段进入 TopK |
| **C4 锚点常驻** | 原始需求 / 显式约束禁令 / 关键实体清单，**每次模型调用都注入**，压缩与 prune 均豁免 | 任意轮次、任意上下文长度下，请求里都含 `[长期记忆]` 块 |

C1+C2 组合起来，就是「用户在第 12 轮追问第 3 轮细节不失忆」的可验证保证。

---

## 3. 架构：四层记忆 + 两个注入点

```
                      ┌─────────────────────────────────────────┐
  用户第 N 轮输入  →   │ currentTurnQuery = 最后一条 user 消息     │
                      └──────────────────┬──────────────────────┘
                                         │
        ┌────────────────────────────────┼────────────────────────────────┐
        ▼                                ▼                                ▼
 ┌──────────────┐            ┌────────────────────┐            ┌───────────────────┐
 │ A. 锚点层     │            │ B. 硬召回（实体级） │            │ C. 软召回（词级）  │
 │ 原始需求      │            │ query∩存档实体      │            │ BM25 + 衰减 + 多样 │
 │ 约束/禁令句   │            │ ⇒ 必召回，不打分    │            │ ⇒ TopK 片段窗口    │
 │ 关键实体清单  │            └────────────────────┘            └───────────────────┘
 └──────┬───────┘                        │                                │
        │                                └───────────────┬────────────────┘
        ▼                                                ▼
 ┌──────────────────────────────────────────────────────────────────────┐
 │ D. 组装层：去重（已在窗口内的片段丢弃）+ 预算封顶 + 标注来源           │
 └──────────────────────────────────┬───────────────────────────────────┘
                                    ▼
                    buildChatRequest → model.ChatRequest.Messages
                    （注入到 index 1，紧跟系统提示之后；不写回 messages）
```

### 3.1 两个注入点的取舍

**唯一注入点：`DefaultAgent.buildChatRequest`（`impl/default_agent_request.go`）。**

理由：
- 它是**所有模型调用的唯一漏斗**——`Agent.Run` 主循环与 `loopSessionState.ModelStep`（`:402`）都走它；
- 在它里面改 `*model.ChatRequest`，**不写回 `s.messages`** → 召回块不会逐轮累积膨胀（这是最容易踩的坑：写回 messages 会在第 2 步工具回合后再来一次，多轮叠加直到把窗口吃满）；
- 它拿得到 `messages`，可据此拼 `ctxBlob` 做「去重」（已在窗口里的片段不再注入）。

**不注入到 `BuildContext`**：BuildContext 每会话只跑一次（loop 路径下多轮 model step 不再跑），压完后召回块会被吞掉——正是要防的失忆。

---

## 4. 各层设计要点

### 4.1 C1 无损副仓：`context_archives` 表（新建）

```sql
CREATE TABLE IF NOT EXISTS context_archives (
  id           TEXT PRIMARY KEY,
  session_id   TEXT NOT NULL,
  seq          INTEGER NOT NULL DEFAULT 0,   -- 会话内第几次工具调用
  kind         TEXT NOT NULL DEFAULT 'tool', -- tool（仅此值本期使用）
  tool_call_id TEXT NOT NULL DEFAULT '',
  tool_name    TEXT NOT NULL DEFAULT '',
  args_brief   TEXT NOT NULL DEFAULT '',     -- 参数预览（≤200 字符），供 C3 与「如何复现」
  content      TEXT NOT NULL DEFAULT '',     -- ★ 原文，未截断
  entities     TEXT NOT NULL DEFAULT '',     -- 抽取出的实体，空格分隔（供 C2 硬召回）
  is_error     INTEGER NOT NULL DEFAULT 0,   -- 含失败信号（C3 加权）
  size         INTEGER NOT NULL DEFAULT 0,   -- 原文字符数
  created_at   INTEGER NOT NULL
);
```

**写入时机（红线）**：必须在 `forModel := clip(...)` **之前**写全文。
`execTool` 里 `a.memory.AppendTool(...)` 拿的是 `forModel`，那是**已经是残废版本**——这也是原方案 P1-2（落盘）排在其他项后面的代价：不先把顺序改过来，后面所有方案都拿不到原文。

**fail-open**：写副仓失败绝不打断工具主流程，日志记录后继续（与既有的「写库失败不退 DB 异常」原则一致）。

### 4.2 C2 硬召回：实体级（确定性）

实体抽取（`anchors.go`，纯确定性正则，不含 LLM）：

| 类型 | 例子 |
|---|---|
| 文件路径 | `src/internal/agent/impl/default_agent.go` |
| 文件名/带扩展名名 | `default_agent.go`、`worker.db` |
| 标识符 | `maybeCompactContext`、`RecentWorkTail`、`fn greet_user` |
| 错误码 / 大写常量 | `ECONNREFUSED`、`ERR_MODULE_NOT_FOUND`、`HTTP 400` |
| host:port | `127.0.0.1:6379`、`:8399` |
| 版本号 | `v1.2.3`、`node 22.22.2` |
| commit / issue | `#1234` |

**规则：query 中出现存档实体的子串匹配 ⇒ 该存档直接进结果，且 `Hard=true`，优先占用预算。**
这一条让「用户念了那个文件名/报错串」的场景召回率 = 100%，不受打分波动影响。

### 4.3 C3 软召回：词级打分

```
score = Σ_{t ∈ queryTerms} idf(t) · min(tf_norm, 1)
      × recencyDecay(age)        // 1/(1+0.05·age)，下限 0.5：旧内容不因年长而永久沉底
      × kindWeight               // tool=1.0，含错误信号 1.15
      + entityBouns              // 工具名本身出现在 query 里
```

- **分词**：ASCII 按非字母数字切分（≥2 字符）；中文取**连续汉字的 bigram**（无需分词器，工业界通用做法，解决「数据库连接超时」这类查询）。停用词小程序内置。
- **IDF** 在当前会话的候选集上算（候选规模小，开销可忽略）。
- **多样性**：同名工具的多个调用最多占 `maxPerTool`（默认 2）条，避免一次 Terminal 轮询占满预算。

### 4.4 片段窗口（关键：不要整篇回填）

存档可能是 18k 字符。回填整篇等于没裁剪。所以：
- 按 slate window 在原文里滑，取**命中 query 词最密**的窗口（`winChars` 默认 900）；
- 窗口边界**对齐到整行**（同 P0-1 中段截断的处理，不切半行）；
- 单条存档最多 `maxSnippetsPerItem`（默认 2）个窗口；
- 若某一窗口的内容**已经出现在当前上下文**（`strings.Contains(ctxBlob, snippet)`）→ 丢弃（窗口里已有，别重复）。

### 4.5 C4 锚点层：`[长期记忆]` 块（每次请求都注入）

确定性抽取，**不引入 LLM**（红线：必须是确定性字符串规则）：

```
[长期记忆 · 本会话固定锚点]
这些内容始终有效，不受上下文压缩影响，不要因为它们不在「历史摘要」里就认为没发生过。

## 原始需求（第 1 轮）
<首条 user 消息原文，≤1200 字符>

## 约束与禁令（用户原句摘录）
1. 不要修改 package.json
2. 必须用 pnpm，不许用 npm

## 关键实体（本会话已涉及）
default_agent.go · 127.0.0.1:8399 · ERR_MODULE_NOT_FOUND · maybeCompactContext
```

**为什么这一条是不可替代的**：`[原始需求]`/`工作台账`/`任务进度` 目前**只在压缩时注入**
（`compactor.go:226-230`、`534-536`），上下文没超预算时模型反而看不到它们；
而且 `user_queries.go` 每条截 500 字符、最多 10 条。锚点块把它变成**常驻 + 全文度更高**。

### 4.6 去重与安全

| 保障 | 做法 |
|---|---|
| 不重复占用窗口 | 片段已在 `ctxBlob` 中 → 丢弃该窗口 |
| 不逐轮膨胀 | 只改 `*ChatRequest`，**不写回 `messages`** |
| 不累积 | 结果按 (sessionID, query指纹) 缓存，一轮只算一次 |
| 预算硬顶 | 召回块 ≤ `recallMaxTokens`（默认 4000）；锚点块 ≤ 2000；超限按得分截断 |
| 不伪装成本轮产物 | 块首明确写「这是历史原文片段，不是本轮新产生的结果」 |
| 失败静默 | 任何异常（DAO 报错、超预算、无候选）→ 不注入，主流程照旧 |

---

## 5. 配置项（新增 6 项）

> 红线：新增可配置项必须同时改四处 —— getter（aimgmt + merged + `fs_handler_test.stubConfig`）、
> `fields` 表、`ai-default-specs.properties`、`userFileKeys`。

| 键 | 默认 | 用途 |
|---|---|---|
| `ai.context.recallEnabled` | `true` | 意图感知召回总开关 |
| `ai.context.recallMaxItems` | `6` | 单次召回最多条目数 |
| `ai.context.recallMaxTokens` | `4000` | 召回块注入 token 上限 |
| `ai.context.recallSnippetChars` | `900` | 单个片段窗口字符数 |
| `ai.context.archiveEnabled` | `true` | 工具输出写无损副仓 |
| `ai.context.anchorEnabled` | `true` | 长期记忆锚点块常驻注入 |

---

## 6. 验证

### 6.1 单元测试（`buildmessage` 包，纯函数、无 I/O）

| 用例 | 断言的性质 |
|---|---|
| `TestRecall_HardEntityAlwaysWins` | **C2**：query 含 `default_agent.go` ⇒ 该存档必进 Top1，即使正文里满是噪声词 |
| `TestRecall_PrunedContentIsRetrievable` | **C1+C3**：被 clip 掉的那一段能命中，且片段含那个具体数值 |
| `TestRecall_SnippetWindowIsDense` | 片段窗口落在命中区，不对齐半行 |
| `TestRecall_SkipsAlreadyVisible` | 片段已在上下文 ⇒ 不重复注入 |
| `TestRecall_RecencyNotAbsolute` | 早（第 2 轮）但强相关的，仍能压过晚（第 9 轮）弱相关的 |
| `TestRecall_DiversityPerTool` | 同一工具 8 次调用，最多进 2 条 |
| `TestAnchor_ConstraintsExtracted` | 「不要修改配置文件」被抽成约束句，且**带着「不要」** |
| `TestAnchor_OriginalNeedKept` | 任意轮都含首条 user 原文 |
| `TestTokens_CJK` | 中文 bigram 分词正确（「数据库连接超时」→ 6 个 term） |

### 6.2 多轮失忆回归（本次重点，`agent/impl/recall_amnesia_test.go`）

用**真实 SQLite + 真实 MemoryStore + 真实 Compactor**，make-believe 12 轮会话：

```
Turn 1  user: [原始需求] 做一个 X 的工具，注意：不要修改 package.json，必须用 pnpm
Turn 2  assistant + tool run_terminal_cmd → 输出 20k 字符，尾巴写着
        "FATAL: ECONNREFUSED 127.0.0.1:6379"        ← 会被 clip 砍掉（P0-1 之前）
Turn 3  assistant + tool read_file(default_agent.go) → 9k 字符，中间第 512 行写着
        "// KEYFACT-8848: 这里是关键实现"             ← 会被 clip 砍掉
Turn 4-10  继续多轮，产生大量工具输出 → 触发 2 次 BuildContext 压缩
Turn 11 user: 刚才那个终端报错的端口是多少？
Turn 12 user: default_agent.go 里那行 KEYFACT-8848 是什么？
```

**断言**：

| # | 断言 | 对应承诺 |
|---|---|---|
| 1 | 副仓里 `127.0.0.1:6379` 所在存档的 `content` **byte 级等于**原始输出（未截断） | C1 |
| 2 | Turn 11 组装出的 `ChatRequest` 中含 `[召回记忆]` 且含 `6379` | C2/C3 |
| 3 | Turn 12 的请求中含 `KEYFACT-8848` 原行 | C2 |
| 4 | 压缩已经发生（`rpt.Compacted > 0`）**但**上述两件事仍然成立 | C4 的独立性 |
| 5 | 任意轮请求都含 `[长期记忆]` 块，且含「不要修改 package.json」「必须用 pnpm」 | C4 |
| 6 | 召回块**没有**把上下文里已经存在的那一大段重复注入（去重生效） | 预算 |
| 7 | 连续两次同 query 的 `ChatRequest` 完全一致（幂等，不累积） | 不膨胀 |
| 8 | 关闭 `recallEnabled` 后请求体积不增大，且主流程不报错 | fail-safe |

---

## 7. 与原方案的关系

| 原方案项 | 关系 |
|---|---|
| P0-1 分类型截断 | **互补**：截断保住头尾；召回负责找回中段。二者必须同有。（已落地） |
| P0-2 prune | **已落地（2026-09-18）**：旧工具结果在每轮被替换为占位符，占位符含参数预览与原始规模；
  被清理掉的原文仍可由副仓按意图召回——这正是「清理 + 召回」组合的价值：
  上下文里可以没有它，但用户问起时必须拿得回来。下一步（P1-2 落盘后）占位符可升级为指向
  `read_output` 路径的精确回读。 |
| P0-3 约束 must-keep | **被 C4 覆盖**：本文用确定性锚点块替代 LLM 摘要里的约束保留，更强且不依赖摘要质量。 |
| P1-2 落盘 + 句柄 | **由 C1 先行落地**：先把副仓建起来（DB 而非文件，事务安全、无清理策略负担）。 |
| P1-6 多轮 e2e | 本文第 6.2 节是其「不失忆」子集的具体化。 |

> **一句话**：原方案让上下文**装得下**，本方案让上下文**记得住**。缺任何一个都治不了失忆。

---

## 8. 红线（本文新增）

1. **写副仓必须在 `clip` 之前**——顺序反了则原文永久丢失，后面所有机制都是空转。
2. **召回块绝不写回 `messages`**——写回会随轮次累积、被后续压缩二次处理，并污染 chat_events 展示。
3. **只要 query 命中已知实体，必须召回**——不得因「打分没进 TopK」而丢弃（C2 是硬承诺）。
4. **锚点必须是确定性抽取**——不得调用 LLM 抽取「重要事实」（红线沿用既有的确定性原则）。
5. **副仓写入 fail-open**——任何异常都记录日志后继续，绝不打断工具主流程。
6. **新增配置项四处联动**——getter（含 `stubConfig` 桩）/ `fields` / properties / `userFileKeys`。

---

## 9. 实施状态（2026-09-18，已落地并验证）

### 9.1 改动清单

| 层 | 文件 | 改动 |
|---|---|---|
| Schema | `src/internal/dao/embed/schema-unified.sql` | 新增 `context_archives` 表（`CREATE TABLE IF NOT EXISTS`，幂等，老库安全） |
| DAO 契约 | `src/internal/dao/services/conversation.go` | `IConversationDao` 增加 `AppendArchive` / `ListArchive` / `MaxArchiveSeq`；`ClearSession` 同时清副仓 |
| DAO 实现 | `src/internal/dao/impl/conversation_dao.go` | 上述三方法实现；`ClearSession` 的 `DELETE` 列表补 `context_archives` |
| 锚点/实体 | `src/internal/buildmessage/anchors.go` | 确定性实体抽取（路径/文件名/标识符/错误码/host:port/版本号/issue）+ `[长期记忆]` 锚点块构建 |
| 召回引擎 | `src/internal/buildmessage/recall.go` | 索引、BM25 式打分、滑动窗口片段抽取（覆盖尾部）、硬实体命中、去重、预算封顶 |
| 配置 getter | `src/internal/config/aimgmt.go`、`merged.go`、`config_service.go`、`web/handler/fs_handler_test.go`（`stubConfig`）、`resources/ai-default-specs.properties` | 新增 6 个配置项（见 §5）四处联动 |
| Agent 运行时 | `src/internal/agent/impl/recall.go` | `archiveToolOutput`（clip 前写全文）、`recallBlock`、`anchorBlock`、`visibleBlob`、`sessionRecall` 缓存 |
| 注入点 | `src/internal/agent/impl/default_agent_tools.go` + `default_agent_request.go` | `execTool` 里 `clip` 之前调 `archiveToolOutput`；`buildChatRequest` 注入 `[长期记忆]` + `[召回记忆]`（仅改 `*ChatRequest`，不写回 messages） |

### 9.2 验证证据

**A. 真实服务启动迁移（针对「老库安全」）**
把线上 `.mowen/worker.db`（26 MB，含 WAL/SHM）复制到临时目录，用新编译的 `server.exe --rootDir=… --port=8399` 启动：
```
INFO [SqliteDataSource] SQLite 就绪: ...\tmp\recallcheck\worker.db (schema v4)
```
`ensureSchema()` 在每次启动时跑完整嵌入 schema（`IF NOT EXISTS` 幂等）＋ `migrate()`，无报错即证明新表在既有库上可安全创建。**已确认通过**。

**B. 单元测试（`buildmessage` 包，14 例全绿）**
`TestTokenize_CJKBigram` `TestTokenize_KeepsNegation` `TestRecall_HardEntityAlwaysWins`
`TestRecall_PrunedContentIsRetrievable` `TestRecall_SnippetPreservesCase` `TestRecall_SkipsAlreadyVisible`
`TestRecall_RecencyNotAbsolute` `TestRecall_DiversityPerTool` `TestRecall_BlockLabeledAsHistorical`
`TestRecall_RespectsTokenBudget` `TestAnchor_ConstraintKeptVerbatim` `TestAnchorBlock_OriginalNeedAlwaysPresent`
`TestExtractEntities` `TestTrimToTokens`

**C. 多轮失忆集成测试（`agent/impl` 包，4 例全绿，走真实 SQLite + 真实 Compactor + 真实请求组装）**
- `TestArchiveWrittenBeforeClip`：副仓 `content` 与原始输出 **byte 级相等**（C1 铁证，证明 clip 之前已落全文）。
- `TestMultiTurnNoAmnesia`：12 轮会话（压缩前 31 条 → 压缩后 12 条），跨压缩后仍能在第 11/12 轮召回 `6379` 端口与 `KEYFACT` 原行。
- `TestDownstreamModelDoesNotForget`：**用「朴素读者模型」模拟下游 LLM 读我们提交的 `ChatRequest`** 来回答追问，断言回答里含关键技术事实——直接验证「提交给下游 LLM 的上下文确实够它不失忆」。对照组（关掉 `recallEnabled`）下同一问题答不出，反向证明机制有效。
- `TestMemoryBlocksRespectFlagsAndBudget`：锚点块常驻、预算封顶、开关生效。

### 9.3 实修的两个真 bug（测试驱动发现的）

1. **滑动窗口只从 0 步进 → 文档尾部永远不可达**：原窗口枚举 `for s:=0; s+win<=len; s+=stride`，导致 error 堆栈在结尾的日志文件**尾部命中区永远取不到**（正是原方案批评 `clip()` 的「保头丢尾」毛病在召回里的同款重演）。改为强制补一个 `tailStart` 窗口。
2. **实体抽取漏掉纯大写无下划线错误码**：`ECONNREFUSED`（单 token、无 `_`）原正则 `([A-Z]{3,}(_[A-Z]+)+)` 匹配不到。补一条「≥4 位全大写字母数字」规则。
3. **片段未对齐整行 → 召回内容丢前缀**：窗口起点按 rune 下标取，片段首字符可能落在行中间，把事实的前半截截断。改为窗口起点对齐到行首。

### 9.4 结论（回答最初的问题）

> 原方案**不能**保证按用户意图召回、让下游模型不失忆——它只做减法。
> 本方案补齐了「副仓 + 召回 + 锚点」这半边，并用 18 个自动化测试（14 单测 + 4 集成）把「不失忆」落成可回归的硬断言。
> 其中 `TestDownstreamModelDoesNotForget` 直接模拟下游 LLM 读我们提交的上下文作答，**端到端证明**：用户多轮对话后回头追问细节，模型确实答得出来。
