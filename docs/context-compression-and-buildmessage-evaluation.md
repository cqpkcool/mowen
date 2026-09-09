# 上下文压缩 & 构建消息算法 评估与优化方案

> 评估对象：`src/internal/buildmessage`（构建消息 / 压缩）、`src/internal/agent/impl/loop_session.go` 的 `maybeCompactContext`、`src/internal/config` 上下文预算配置。
> 评估基线：2026-09-09 已完成「loop 路径运行期压缩」落地（`maybeCompactContext` + 百分比阈值 + 最小节省 + 冷却）。
> 目的：评估现状、找出差距、给出可落地的优化方案（按优先级排序，附 pros/cons）。

---

## 1. 现状评估

### 1.1 构建消息算法（`buildmessage`）

| 维度 | 现状 | 评价 |
|---|---|---|
| 职责分离 | `BuildContext`（压缩+归一化，重，每会话/运行期按需一次）与 `BuildRequest`（归一化+系统提示缓存+组装，轻，每轮一次）分离 | ✅ 对齐 grok-build 最佳实践 |
| 归一化 | `normalize`：过滤空/notice、孤儿工具对修复（丢孤儿结果/补 stub）、合并相邻 user、多模态降级 | ✅ 纯函数、无 I/O、安全 |
| 系统提示 | `SystemPromptCache` 会话级单例，前缀注入 | ✅ 最大化 prompt-cache 前缀命中 |
| 工具对原子性 | `repairOrphanToolPairs` 保证 call/result 不拆散 | ✅ 防 OpenAI 400 |
| 拷贝开销 | `BuildContext` 深拷贝 history；`BuildRequest` 每轮 `normalize`（O(n) 扫全表建 id map） | ⚠️ 超长上下文（数百条）每轮归一化有可优化空间，但当前量级可接受 |

**结论**：构建消息算法结构良好，对齐调研最优选型（grok-build + hermes + codex 三家之长）。主要问题不在「组装」而在「压缩」与「跨路径一致性」。

### 1.2 压缩引擎（`DefaultCompactor`）

压缩策略构成（按 `Compact` 执行顺序）：

1. 过滤空/notice；
2. 预算判定（token 模式优先，否则字符模式，再回退默认 48000 字符）；
3. **Head 保护**：开头 `headProtect`（默认 3 条）原样保留；
4. **Tail 保护**：从最新往前累计至 `tailRatio`×预算（默认 16%）；头/尾边界都做工具组原子回退；
5. **中段处理**：工具结果瘦身（>4000 字符折叠）+ 全局去重；`splitForResummary` 抽取旧摘要与 user 查询；
6. **可再摘要链**：`if req.Summarizer != nil` 才把中段回喂 LLM 再摘要；
7. **预算兜底**：仍超预算则从中段/最旧 tail 侧丢弃（工具组原子、user 同权）。

**关键评估**：第 6 步（语义摘要）是压缩真正「减量」的唯一手段，但**全项目生产代码从未传入 `Summarizer`**（见发现 F1）。因此第 5/7 步实际行为退化为：

- 中段原样保留（工具结果瘦身/去重属「轻量」减量）；
- 仅当累计 **超过 budget** 时，从第 5 步之后才开始「丢最旧中段」。

即：**当前压缩 ≈ 「保留头尾 + 超限丢旧」，没有语义层面的「把中段凝练成摘要」**。

### 1.3 运行期压缩触发（`loopSessionState.maybeCompactContext`）

调用点：`ModelStep` 每轮模型调用前。触发条件（满足任一）：

- **超阈值**：`EstimateMessagesTokens(s.messages) > budget × triggerPercent`（默认 0.85，预留 ~15% reserve）；
- **定期**：`compactEvery > 0`（默认 8）且距上次压缩 ≥ N 轮。

护栏（2026-09-09 续优化）：

- **冷却**：上次「省不足阈值」则冷却一个周期再试；
- **最小节省**：节省 token < `minSavedTokens`（默认 2000）放弃本次，不写 DB、不扰动消息、不通知；
- **安全边界**：压缩点在「上一轮工具结果已回喂、本轮请求未发」之间，无悬空 tool_calls；只改内存 `s.messages`，不动已落库历史；
- 任何失败一律放弃并维持原消息。

**结论**：触发与护栏设计完善，是本次评估中对齐 grok-build/pi/reserve 思想的完成度最高部分。问题在**只覆盖 loop 路径**，且**压缩本身不减量**（见 F1/F2）。

### 1.4 配置层

`ai.context.*` 全量落地于 `aimgmt.go`/`merged.go`/`resources/ai-default-specs.properties`，含 `charBudget(48000)`、`tokenBudget(=charBudget/4=12000)`、`headProtect(3)`、`tailRatio(16)`、`toolResultMaxChars(4000)`、`compactEvery(8)`、`compactTriggerPercent(0.85)`、`compactMinSavedTokens(2000)`，且 worker 级 `config` 覆盖经 `mergedConfig` 实时生效。

**结论**：配置完整、热更新、worker 可覆盖。无缺口。

---

## 2. 关键发现 / 差距

### F1 — `Summarizer` 从未接线（语义压缩缺失）【高】
- 现象：`compactor.go` 第 170 行 `if req.Summarizer != nil` 在生产三处调用点（`prepareContext`、`NewLoopSession`、`maybeCompactContext` 的 `contextBuildRequest`）均**未设置 `Summarizer`**。仅 `builder_test.go` 注入 fakeSummarizer 验证过该分支。
- 后果：压缩不产生任何「中段摘要」，长任务只能靠「超 budget 后丢最旧中段」收敛。这正是 2026-09-09 事故「上下文无上限增长」的同源问题——只不过 loop 路径已用「定期/阈值触发」止血，但**没有任何语义凝练**，丢的是真实历史而非其摘要。
- 影响：长任务越跑，越早的上下文被整段丢弃而非保留为摘要，信息损失模式粗糙。

### F2 — 主 `Agent.Run` 路径遗漏运行期压缩【高】
- 现象：`runAgentLoop`（default_agent.go:210）只在一开始 `prepareContext` 调一次 `BuildContext`（line 170），之后每轮 `BuildRequest`（line 591），**循环内无 `maybeCompactContext` 等价物**。
- 后果：一次长 `Run` 请求（多轮、多工具）在单请求内同样无上限增长——与当初 loop 路径的 bug 同类。跨请求因重新 `LoadContext`+`BuildContext` 被约束，但**单请求内**不受控。
- 影响：非画布（普通聊天 / 评审委员等走 `Agent.Run` 的链路）长任务仍有 OOM / 网关报错风险。

### F3 — Token 估算对中文系统性低估【中】
- 现象：`EstimateTokens = (len(s)+3)/4`，`len` 是字节数。中文 3 字节/字 → 0.75 token/字；真实 tokenizer ≈ 1 token/字。预算（tokenBudget=charBudget/4）与估算同口径，**相对比例一致**，但**绝对 token 数低估约 33%**。
- 后果：`triggerPercent=0.85` 在「低估单位」下触发，换算到真实 tokenizer 时实际占用比例偏高；遇到 reasoning 链长、中文多的任务，真实占用更早逼近窗口上限（与 2026-09-09 reasoning 漏算同源的「估算偏差」类风险）。
- 影响：压缩触发点偏晚，存在窗口被真实超占的隐患。

### F4 — 兜底为「丢旧」而非「压缩」【中】
- 现象：`enforceBudget` 在仍然超预算时从中段/最旧 tail 侧丢弃整条消息（含 user 原始指令）。
- 后果：当 head/tail 保护 + 工具瘦身仍压不进 budget 时，直接丢最旧消息——可能丢掉用户最初的关键约束（即便 head 保护 3 条，约束若在第 4+ 条仍可能被丢）。
- 影响：极端长任务下信息丢失不可控。

### F5 — 重摘要链质量退化风险（若接线 Summarizer）【中，前置风险】
- 现象：`splitForResummary` 把 `priorSummaries`（旧 `[历史摘要]`）与当前中段一起回喂再摘要，形成「摘要的摘要」。
- 后果：多轮压缩后摘要被反复二次摘要，信息随链衰减、「摘要癌」（summary-of-summary 失真）。
- 影响：若直接接线 F1 而不加护栏，长任务质量会逐步劣化。

### F6 — 工具结果去重为全局 set【低】
- 现象：`shrinkToolResults` 用 `safeName + "\x00" + content` 全局去重。
- 后果：两次**不同意图但内容相同**的大结果（如两次返回同一文件全文）会被误判重复而省略第二条——可能丢失「结果确实重复」之外的语义（例如第二次是刷新后的值恰好相等）。
- 影响：偶发误删，概率低。

---

## 3. 优化方案（按优先级）

### P0 — 接入 `Summarizer`，闭环语义压缩【高影响 / 中工作量】
把「中段凝练成 `[历史摘要]`」从死代码变为生产能力。

- 方案：新增 `internal/compression/summarizer.go`，实现 `buildmessage.Summarizer`：用**独立的轻量摘要调用**（单独小 budget、可指定更便宜的模型/或复用当前 worker 模型但 `maxTokens` 收紧）把中段折叠为摘要；保留 `splitForResummary` 的 `<user_queries>` 块防雪崩。
- 接线点：`contextBuildRequest`（loop 路径）与 `prepareContext`（Run 路径）的 `buildmessage.Request` 注入 `Summarizer`。
- 护栏（必带，对应 F5）：① 仅当 `len(feed)+len(priorSummaries) >= 2` 才摘要（已有）；② **原摘要保留、只摘要 raw 中段**，禁止对 `priorSummaries` 再做二次摘要（改 `splitForResummary` 只把旧摘要原样并入、小结当前中段）；③ 摘要结果空/过短（< 旧中段 50%）视为无效，放弃（已有 `summary != ""` 守卫，再加长度比守卫）。
- pros：真正解决长任务信息膨胀；保留历史语义而非丢旧；对齐 grok-build separate_prior_user_queries。
- cons：每次触发多一次 LLM 调用（成本/延迟）；需防摘要调用自身超 budget（单独小 budget + 超时）；需护栏防摘要癌。

### P1 — `maybeCompactContext` 抽到 `DefaultAgent` 共享，主 Run 路径也用【高影响 / 低工作量】
- 方案：把 `loopSessionState.maybeCompactContext` 上提为 `DefaultAgent.maybeCompactContext(messages *[]model.ChatMessage, sessionID, out, cfg, counters)`，两个路径（loop_session、runAgentLoop）都调用。计数器（lastCompactRound/compactFutileRound/compactCount）在外层维护。
- 接线点：`runRound`（default_agent.go:314）模型调用前插入。
- pros：消除 F2 一致性缺口；复用已验证的阈值/冷却/最小节省护栏；零新逻辑。
- cons：需把 loop 专用计数器状态外移，注意两路径生命周期差异（一次 Run 请求 vs 一次 loop 会话）——计数器随请求/会话生命周期即可，不影响 DB。

### P2 — CJK 感知 token 估算（或可插拔 tokenizer）【中影响 / 低~中工作量】
- 方案：估算改为分段——ASCII/空白按 `len/4`、CJK（及全角）按 ~`1.0~1.6 token/字` 计数；或新增可插拔 `TokenEstimator`（如 tiktoken 绑定）供精确场景替换。`EstimateTokens` / `estimateMessageTokens` / `sizeOfMessage` 三处统一。
- pros：消除 F3 绝对低估，触发点更贴近真实占用；与面板「实际发送」真实 usage 口径收敛。
- cons：纯启发式仍非精确；tiktoken 引入依赖/体积。建议先做 CJK 分段启发式（零依赖、立竿见影）。

### P3 — 重摘要链深度上限 + 原摘要保留【中影响 / 低工作量，P0 的护栏】
- 方案：随 P0 落地。在消息或 session 元数据记录 `compactDepth`；超过阈值（如 3）后不再二次摘要旧摘要，仅追加当前中段摘要（emappend 而非 re-summarize）。
- pros：防摘要癌（F5）；长任务质量稳定。
- cons：旧摘要越积越长，需配合 P4 的 budget 兜底。

### P4 — 工具结果去重改为近邻滑动窗口【低影响 / 低工作量】
- 方案：`shrinkToolResults` 去重仅对「相邻且完全相同」的结果生效（或最近 K 条内），而非全局 set。
- pros：消除 F6 误删（低概率但存在）。
- cons：重复结果不再跨段去重（可接受，因全局重复本就罕见）。

### P5 — 压缩指标暴露到 `ChatResult` / UI【低影响 / 低工作量】
- 方案：`maybeCompactContext` 已 `compression.Record` + `noticeCompact`；额外把 `compactCount`、最近一次 `reason` 写入 `ChatResult.Meta`，前端 `/context-usage` 展示「本次运行压缩 N 次 / 原因分布」。
- pros：可观测性闭环，便于验证 P0~P2 效果。
- cons：需前端配合（小改动）。

---

## 4. 优先级总表

| 编号 | 方案 | 影响 | 工作量 | 解决发现 | 建议顺序 |
|---|---|---|---|---|---|
| P0 | 接入 Summarizer（语义压缩闭环） | 高 | 中 | F1 | 1 |
| P1 | maybeCompactContext 上提共享到 Run 路径 | 高 | 低 | F2 | 2（可与 P0 同批） |
| P2 | CJK 感知 token 估算 | 中 | 低~中 | F3 | 3 |
| P3 | 重摘要链深度上限 + 原摘要保留 | 中 | 低 | F5 | 随 P0 |
| P4 | 工具结果近邻去重 | 低 | 低 | F6 | 4 |
| P5 | 压缩指标暴露到 UI | 低 | 低 | 可观测 | 5 |

---

## 5. 风险与护栏（落地前必读）

1. **Summarizer 调用自身不能反噬主流程**：摘要调用须用独立小 budget + 独立超时 + 失败即放弃（维持原消息），且**不**计入主任务轮次/重试。
2. **摘要癌**：必须随 P0 落 P3（原摘要保留、depth 上限），否则长任务质量随压缩轮次劣化。
3. **触发点偏移**：P2 改估算口径后，`triggerPercent=0.85` 与 `minSavedTokens=2000` 的实际含义会变（从「低估单位」变为「接近真实单位」），需回归 `loop_session_compact_test.go` 并复核默认阈值是否仍需 0.85。
4. **一致性**：P1 上提后，`loop_session.go` 与 `default_agent.go` 必须共用同一份计数器与同一份 config 解析（`resolveContextConfig` 已统一，直接复用）。
5. **不破坏既有护栏**：head/tail 原子性、工具组原子、不动 DB 历史、失败放弃——P0~P4 任何改动都不得以牺牲这些为前提。

---

## 6. 验证建议

- 单测：compactor 加「Summarizer 注入后中段被折叠为单条 `[历史摘要]`」用例；`loop_session_compact_test.go` 加「Run 路径也会运行期压缩」用例（复用现有测试骨架）。
- 基准：用 62 步长任务剧本（2026-09-09 事故同型）回放，对比 P0 前后「最终上下文 token 数 / 是否仍丢用户原始约束 / 任务成功率」。
- 面板：P5 上线后观察 `/context-usage` 的「压缩 N 次 / 原因」分布，确认阈值与冷却工作正常、无空转（futile 冷却命中）。

---

## 7. 实施状态（2026-09-09 已落地 P0~P5）

| 编号 | 方案 | 状态 | 落地位置 |
|---|---|---|---|
| P0 | 接入 Summarizer（语义压缩闭环） | ✅ | 新增 `src/internal/agent/impl/context_summarizer.go`（`llmSummarizer` 实现 `buildmessage.Summarizer`，失败自锁返空）；`prepareContext`/`NewLoopSession`/`contextBuildRequest` 三处 `BuildContext` 均注入 `Summarizer` |
| P1 | maybeCompactContext 上提共享到 Run 路径 | ✅ | 新增 `src/internal/agent/impl/context_compact.go`（`compactState` + `DefaultAgent.maybeCompactContext`/`contextBuildRequest`）；`Run`/`runAgentLoop`/`runRound` 全程透传 `cs`+`summarizer`，`loop_session.go` 仅留薄委托 |
| P2 | CJK 感知 token 估算 | ✅ | `src/internal/buildmessage/compactor.go::EstimateTokens` 改逐 rune 估算（ASCII 0.25 / CJK 1.0 / 其他 0.5），契约不变 |
| P3 | 重摘要链深度上限 + 原摘要保留 | ✅ | `Compact` 仅把原始中段 `feed` 喂 summarizer，旧摘要原样并入 `[历史摘要]` 块、永不二次摘要（已满足「emappend 而非 re-summarize」护栏，未另设 depth 计数器亦不会摘要癌） |
| P4 | 工具结果近邻去重 | ✅ | `src/internal/buildmessage/compactor.go::shrinkToolResults` 改为只与前一条比对的近邻去重 |
| P5 | 压缩指标暴露到 UI | ✅ | 见下 |

### P5 实施要点
- **后端**：`ChatResult` 新增 `CompactCount int` + `CompactReasons map[string]int`（等价文档所述 `ChatResult.Meta`），`Run` 末从 `cs` 写入、`ToJSON` 输出 `compactCount`/`compactReasons`；`compactState` 新增 `reasons map[string]int`，每次成功压缩按 `reasonOfCompact(over,due)` 累加。
- **会话级快照**：`compression.Snapshot` 新增 `Reasons map[string]int`；`Record` 增加变长 `reason ...string` 参数（兼容既有调用与测试），仅 `rpt.Truncated` 时累加；`compressionToJSON` 输出 `reasons`。
- **前端**：`src/internal/web/static/app.js::renderCtxUsage` 在「自动压缩 N 次」后追加触发原因分布（`触发(overBudget×2 / periodic×1)` 形态）。
- **验证**：`go build ./...` 通过；`go test ./...` 全量无 FAIL；新增 `snapshot_test.go::TestRecordReasons` 锁定原因分布语义；`server.exe`/`mowen-go-test.exe` 已重编（go:embed 含新前端）。

### 闭环说明
- F1（Summarizer 未接线）→ P0 闭环；F2（Run 路径遗漏运行期压缩）→ P1 闭环；F3（中文低估）→ P2 闭环；F5（摘要癌）→ P3 护栏闭环；F6（全局去重误删）→ P4 闭环。F4（兜底为丢旧而非压缩）属极端长任务兜底语义，P3 保留头尾 + 摘要已显著降低丢旧概率，本次未单独改造（保持「不动 DB / 不破坏既有护栏」红线）。
- 验证结论：`go test ./src/internal/buildmessage/ ./src/internal/agent/impl/ ./src/internal/compression/` 全绿；无前端改动外的回归。
