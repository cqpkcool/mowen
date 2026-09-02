# Worker 与审核员（Reviewer）Agent Loop 流程文档

> 阅读范围：`src/internal/agent/impl/default_agent.go`、`src/internal/agent/services/agent.go`、
> `src/internal/reviewer/impl/default_reviewer_agent.go`、`src/internal/reviewer/services/reviewer.go`、
> 以及编排胶水：`src/internal/studio/impl/studio_service.go`、`src/internal/reviewer/impl/default_reviewer_run_service.go`、
> `src/internal/web/handler/chat_handler.go`、`src/internal/chat/chat_session_manager.go`。
>
> 生成日期：2026-08-29

---

## 一、概览

Mowen 体系里有**两套相互独立的 agent loop**：

| | Worker Agent Loop | Reviewer Agent Loop |
|---|---|---|
| 实现位置 | `src/internal/agent/impl/default_agent.go` | `src/internal/reviewer/impl/default_reviewer_agent.go` |
| 入口方法 | `Agent.Run(req, listener) *ChatResult` | `ReviewerAgent.Review(ctx) (*ReviewerResult, error)` |
| 契约接口 | `agent/services.Agent` | `reviewer/services.ReviewerAgent` |
| 是否被复用 | 员工对话、工作室评审历史上都复用它 | **不复用** worker 的 `Agent.Run`，自持独立 loop |
| 设计哲学 | 「绝不抛异常」，任何失败收敛成 `success=false` 的 `*ChatResult` | 可返回 `error`（模型不可用、调用失败等硬错误直接上抛） |

**架构演进的关键约定（务必先读这一段，否则容易误解代码结构）**：

- v1.1 起，评审执行已经从 studio 内联驱动**深抽**为独立包 `src/internal/reviewer`。评审员自带独立 agent loop
  （`DefaultReviewerAgent.Review`）与独立存储（`reviewer_runs` / `reviewer_messages` / `reviewer_decisions`）。
- studio 侧**不再**自行驱动 agent 评审，原 `reviewOnce`/`buildReviewPrompt`/`parseVerdict` 等已成为死代码并删除。
  `studio_service.go` 仅负责「调度评审员 + gate 汇总 + 续修触发」，评审的具体执行全部委托给 `reviewer` 包。
- 因此：worker 的 loop 是「通用对话引擎」，reviewer 的 loop 是「基于同一套客户端/工具原语、但自写一遍的专用只读评审引擎」。
  两者**共享** `client`（模型调用）、`tool`（工具注册表）原语，但**循环控制、上下文装配、护栏**完全分开实现。

---

## 二、Worker Agent Loop（`DefaultAgent`）

### 2.1 触发入口

```
HTTP /api/ai/workers/:id/chat   ──►  ChatHandler.chat / chatStream
                                    └─► h.owner.agent.Run(req, listener)      // default_agent.go:63
HTTP SSE 续看 / 内部任务          ──►  ChatSessionManager.busListener
                                    └─► m.owner.Agent().Run(req, listener)    // chat_session_manager.go:234
```

- `req` 由 `buildRequest` 装配：`Worker`、`Session`、用户输入、`Model` 配置、`Stream` 开关、`ToolPolicy`（可选）。
- `listener` 是 `AgentListener`：把 `ROUND / DELTA / REASONING / TOOL_START / TOOL_END / NOTICE / ERROR / DONE`
  等事件实时发布到前端 SSE 总线（`bus.Publish`）。取消信号通过 `listener.Cancelled()` 读取。
- `chat_handler.runSyncChat` 在 `StartProducing / EndProducing` 窗口内调用，结束后回填完整 `history` 并 `c.Ok(...)`。

### 2.2 主流程

```mermaid
flowchart TD
    A[Run 入口] --> B[prepareContext]
    B --> B1[校验 worker/session 非空]
    B1 --> B2[注入通用文件附件到 userText]
    B2 --> B3[用户输入先落库 AppendUser 失败不丢]
    B3 --> B4[LoadContext 取历史]
    B4 --> B5[BuildDetailed 上下文压缩 head/tail/工具折叠/去重/摘要]
    B5 --> C[runAgentLoop]

    C --> D{round <= maxRounds?}
    D -- 否 --> Z[EXIT_MAX_ROUNDS 收尾]
    D -- 是 --> E[runRound]
    E --> E1[检查取消]
    E1 --> E2[发 ROUND 事件]
    E2 --> E3[buildChatRequest 组装 messages+toolSpecs]
    E3 --> E4[client.ChatStream 或 callSync]
    E4 --> F[processResponse]

    F --> F1[累计 usage + 续写 reasoning]
    F1 --> F2[assistant 落库 先于工具执行]
    F2 --> F3{有工具调用?}
    F3 -- 否 --> G[纯文本分支]
    F3 -- 是 --> H[handleToolCalls]

    G --> G1[文本空转检测 textLoop]
    G1 --> G2{截断续写?}
    G2 -- 是 --> E
    G2 -- 否 --> Z2[EXIT_STOP 正常结束]

    H --> H1[遍历 toolCalls]
    H1 --> H2[重复指纹检测 LoopThreshold]
    H2 --> H3[execTool 执行]
    H3 --> H4[StagnationDetector 参数指纹+输出]
    H4 --> H5{停滞?}
    H5 -- 否 --> E
    H5 -- 是 --> H6[温和终止: 暂停工具 给换路机会]
    H6 --> E

    E4 -- 调用失败 --> I[EXIT_ERROR 重试 modelRetryCount 次]
    I --> I1{取消?}
    I1 -- 是 --> Z3[EXIT_CANCELLED]
    I1 -- 否且重试耗尽 --> Z4[fail 渲染 ERROR]

    Z --> FZ[finalizeResult 填耗时 + 派发 DONE]
    Z2 --> FZ
    Z3 --> FZ
    Z4 --> FZ
```

### 2.3 关键步骤说明

**`prepareContext`（default_agent.go:140）**
1. 校验 `req.Worker` / `req.Session` 非空，否则 `ErrBadRequest`。
2. 通用文件附件：把文本附件内容折叠进 `userText`（`<file_contents>` 行号包裹），图片走视觉通道。
3. **用户输入先落库**（`AppendUser`）：模型无论怎么失败，这条用户输入都不丢（硬约束 ②）。
4. `LoadContext` 取会话历史；兜底补一条 `user` 消息。
5. `BuildDetailed` 做上下文压缩：`ContextCharBudget` 预算 + `ContextHeadProtect` 头保护 +
   尾部保护 + 工具结果折叠/去重 + 摘要。压缩动作会打 `log.Info` 诊断。

**`runAgentLoop`（default_agent.go:177）**
- 创建 `client = impl.Create(req.Model)`（非流式 `client.Chat` / 流式 `client.ChatStream`）。
- 构造 `ToolContext`：`workingDir = workingDirOf(worker)`（回退链 `ResolveWorkingDir`）、`sessionID`、`bg.Instance()`、`listener.Cancelled`。
- **工具策略 `ToolPolicy` 判定**（default_agent.go:186）：
  - 显式 `req.ToolPolicy` 优先（如评审委员自定义）；
  - 否则按 `Mode` 推导（ask/plan → `PolicyReadOnly`，其余 `PolicyFull`）；
  - 再叠加 `worker.config` 的 `tools/skills/mcp.disabled` 黑名单（`toolDisabledNames`），使能力面板的「停用项」真正生效。
- 实例化两套护栏：
  - `StagnationDetector`：签名含**参数指纹 + 输出**，区分 mutating / 只读（幂等）语义，避免误判（default_agent.go:208）。
  - `TextLoopDetector`：针对「无工具调用却反复输出相同文本」的跨轮纯文本空转（default_agent.go:211）。

**`processResponse`（default_agent.go:329）**
- 先累计 token usage，续写 reasoning。
- `resp.DropCorruptToolCalls()`：丢弃被长度截断的残缺工具调用（避免模型拿到坏参数）。
- **assistant 落库在工具执行之前**（default_agent.go:343）——工具跑一半崩了，上下文仍自洽。
- 无工具调用分支：
  - 文本空转检测：`streak=2` 发前端 `TEXT_LOOP_WARNING` 告警；`Looped` 则 `EXIT_STAGNATION` + 注入终止提示。
  - 回复被截断（`finish_reason=length`）：注入「从截断处续写」提示，进入下一轮（硬约束 ③ 截断≠结束）。
- 有工具调用 → 交给 `handleToolCalls`。

**`handleToolCalls`（default_agent.go:415）**
- 取消检查：每轮工具前看 `listener.Cancelled()`。
- **温和终止（本项目的核心安全设计）**：被暂停的工具不再执行，直接回「已暂停」结果，避免重入停滞死循环（default_agent.go:432）。
- 重复指纹检测：`fingerprints[key] >= LoopThreshold` → `EXIT_LOOP_DETECTED` 终止（default_agent.go:441）。
- `execTool` 执行 → `StagnationDetector.Observe(tc, r, sem)`（default_agent.go:458）：
  - `DiagInfo != ""`：发 `STAGNATION_WARNING` 前端预警（含工具/参数/输出预览）。
  - `Stagnated` 且已达 `pauseLimit`（3 个工具被暂停仍无法推进）→ `EXIT_STAGNATION` 硬终止（安全兜底）。
  - 否则「暂停该工具 + 注入换路提示」，给模型下一轮恢复机会（**不终止任务**）。
  - 尚未达硬阈值但已连续重复 → `NeedsFeedback` 注入可操作告警，让 LLM 下一轮自愈（default_agent.go:490）。

**`EXIT_ERROR` 重试（default_agent.go:228）**
- 模型调用失败按 `ModelRetryCount`（默认 2）重试；重试前每 500ms 检查取消（可取消等待，不阻塞 2s）。
- 重试耗尽 → `fail()` 统一渲染（落库 error 消息 + 实时 `ERROR` 事件）。

**`finalizeResult`（default_agent.go:707）**
- 填耗时，派发 `DONE` 事件（SSE 必须有 DONE 收尾，否则前端一直转圈，硬约束 ①）。

### 2.4 三条硬约束（源码注释原文）

1. **绝不抛异常**——任何失败都收敛成 `success=false` 的 `*ChatResult`，并派发 `ERROR` 事件；SSE 通道必须始终收到 `DONE` 收尾。
2. **先落库再调模型**——用户消息在调用模型之前入库，模型挂掉也不会丢用户输入。
3. **截断不等于结束**——`finish_reason=length` 时自动续写，参数被截断的工具调用直接丢弃并提示模型重来。

### 2.5 终态汇总

| 结束原因常量 | 触发条件 |
|---|---|
| `EXIT_STOP` | 模型不再请求工具（正常完成） |
| `EXIT_CANCELLED` | 用户点击停止（取消信号置位） |
| `EXIT_MAX_ROUNDS` | 达到 `MaxLoopRounds` 仍在工作 |
| `EXIT_LOOP_DETECTED` | 同一工具重复调用达到 `LoopThreshold` |
| `EXIT_STAGNATION` | 工具连续产出相同结果且无法换路（温和终止兜底） |
| `EXIT_ERROR` | 模型调用连续失败且重试耗尽 |

---

## 三、Reviewer Agent Loop（`DefaultReviewerAgent`）

### 3.1 触发入口

```
Worker 完成任务（runOne 返回）
  └─ chat_session_manager.postDrain：EndProducing/MarkDone 之后、检测 pending 之前
       └─ taskDoneCb 同步调用
            └─ StudioServiceImpl.ReviewAfterTask
                 └─ runReviewCycle                            // studio_service.go
                      └─ 外层：按 order_no 逐个评审员（每人独占一整个阶段）
                           └─ 内层：ReviewerRunService.OnReviewerCompleted(单评审员)
                                └─ agent := factory.New(r)
                                   result, err := agent.Review(ctx)   // default_reviewer_agent.go:41
```

**v1.4「嵌 agent loop」后的两处关键变化**（取代 v1.2 的 `OnWorkerTaskDone` + 异步补审队列）：

1. **触发点从 `runOne` 的 defer 挪到 `postDrain`**：`runOne` 的 defer 里本轮 drain 的单飞窗口还开着，此时评审会与在飞 drain 抢同一把串行锁；`postDrain` 里总线窗口已关、本轮任务已消费完，评审就是一段同步串行步骤。
   FAIL 时 `ContinueTask` 新建的修订子任务，紧接着被 `postDrain` 的 `PendingCount>0` 分支捕获并触发新 drain → 等同「在当前 loop 内续改」，无需任何异步 goroutine，也不需要 `WaitIdle`。
2. **从「所有评审员各跑一轮后统一 gate」改为「串行阶段式」**：一次只上一个评审员，该评审员 PASS 或达 `maxRevisions` 上限后才放下一个。跨 drain 的进度用 `reviewProgress sync.Map`（`cycleID → {reviewerIdx, reviewerRound}`）记录，FAIL→续改→重入时从断点续跑。

- 入口返回 `(*ReviewerResult, error)`：**与 worker 不同，评审员 loop 可以返回错误**（模型不可用、模型调用失败）。
- 调用方（studio 调度）把调用失败记成 `Decision:"error"` 的决策（`_runOne` 内消化，**不上抛、不伪装成 FAIL**），由 `runReviewCycle` 置 `errored` 终态（default_reviewer_run_service.go / studio_service.go）。
- `reviewViaReviewers`（全量一次性跑所有评审员）保留为兼容入口，**已无生产调用方**，仅由单测覆盖。

### 3.2 主流程

```mermaid
flowchart TD
    A[Review 入口] --> B[解析模型 mc = DefaultModelConfig.Merge reviewer.ModelConfigJSON]
    B --> B1{mc.Usable?}
    B1 -- 否 --> BE[返回 ErrInternal 评审员未配置可用模型]
    B1 -- 是 --> C[parseTaskArtifacts 从 worker chat_log 提取产物清单]
    C --> D{有产物文件?}
    D -- 无 --> E1[base = PolicyNone 不给任何文件工具]
    D -- 有 --> E2[base = PolicyReviewOnly 禁 list_dir/grep + disabled 黑名单]
    E1 --> F
    E2 --> F[tools.SpecsWithPolicy policy]
    F --> G[buildMessages: system + session/task 的 user/assistant + 评审 prompt]
    G --> H{round <= maxRounds? 默认 8}
    H -- 否 --> Z[未收敛: Decision=fail 收尾]
    H -- 是 --> I[client.Chat 非流式 固定 ask/只读]
    I --> J[累计 token + 落 reviewer_messages]
    J --> K{有工具调用?}
    K -- 是 --> L[read_file 白名单校验 artifactAllowed]
    L --> L1{越界?}
    L1 -- 是 --> L2[拒绝读取 不执行]
    L1 -- 否 --> L3[tools.Invoke 执行]
    L2 --> I
    L3 --> I
    K -- 否 --> M[parseReviewerVerdict 解析 VERDICT]
    M --> M1{PASS / FAIL / REVISE}
    M1 --> Z2[填 Decision/Comments/Evidence/Score 返回]
```

### 3.3 关键步骤说明

**模型解析（default_reviewer_agent.go:42）**
- `mc := config.DefaultModelConfig().Merge(a.reviewer.ModelConfigJSON())`：`DefaultModelConfig` 是基线，
  评审员自定义配置按 `Merge` 语义（空串=未指定，继承基线）叠加。
- `!mc.Usable()` → 直接返回 `ErrInternal`，不进入 loop。

**产物清单 `parseTaskArtifacts`（default_reviewer_agent.go:223）**
- 从 worker 本 task 的 `chat_log` 里正则提取 `write_file` / `search_replace` 产生的文件相对路径
  （正则 `(?:已创建|已覆盖写入|已修改)\s+([^，。\n]+)`），去重。
- **这是评审范围收敛的关键**：清单驱动两层收敛——
  - 为空（纯对话 task，如问候）→ 走 `PolicyNone`，评审员无任何文件工具，杜绝「遍历目录误判」；
  - 非空 → 走 `PolicyReviewOnly`（禁用 `list_dir`/`grep`）+ `read_file` 白名单，评审员只能读清单内文件。

**工具策略（default_reviewer_agent.go:55）**
- 无产物：`PolicyNone`；有产物：`PolicyReviewOnly`（只读 + 禁 list_dir/grep）+ 本评审员 `tool_config.disabled` 黑名单。
- 与 worker 不同：**评审员 loop 内部不再二次叠加 Mode 推导**（Mode 固定 ask），而是从源头用 `PolicyReviewOnly`/`PolicyNone` 硬约束 mask mutating 工具。

**`buildMessages`（default_reviewer_agent.go:158）**
- system：评审员人设（`reviewer.SystemPrompt`）。
- 严格按 `sessionID + taskID` 读 `ListChatLogByTask`，**只保留 `user` + `assistant`** 两类消息，
  剔除 `notice` / `error` / `tool`（中间工具日志非「回答」，且会膨胀上下文、诱发越界翻看）。
- 追加 `buildReviewPrompt`：评审范围硬约束（只评本 task 回复 + 产物清单，严禁扫描其它文件）+ 输出格式要求
  （`VERDICT: PASS|FAIL` / `REASON:` / `FINDINGS:`）。

**循环体（default_reviewer_agent.go:86）**
- 固定**非流式** `client.Chat`（`Stream: false`），worker 侧才区分流式/同步。
- 有工具调用：
  - `read_file` 必须过 `artifactAllowed(ctx.ArtifactFiles, target, toolCtx)` 白名单（default_reviewer_agent.go:112）；
    越界读取一律拒绝，从工具层彻底堵死「翻看无关老文件」。
  - 其它工具（如 `search_replace` 等只读工具，理论上 PolicyReviewOnly 已收窄）直接 `tools.Invoke`。
- 无工具调用 → `parseReviewerVerdict(resp.Content)` 解析裁决并 `return`。

**裁决解析（default_reviewer_agent.go:316）**
- `VERDICT:` 行 → `pass` / `fail` / `revise_request`（无 `VERDICT` 行统一归 `fail`，保守）。
- `FINDINGS:` 段提取 `file:line 问题`，最多 3 条 → `Evidence`（`[{file,line,issue}]`）。
- `REASON:` 行 → 给 executor 的简明修订反馈（`Comments`）。
- `Score`：pass=100 / revise_request=60 / 其它=0。

**工作目录回退链（default_reviewer_agent.go:277）**
- `reviewer.WorkingDir` → `ctx.ExecutorWorkingDir`（绑定员工 `executor_worker.workingDir`）→ `ResolveWorkingDir("", workspace)`。
- **必须与 `DefaultAgent.workingDirOf` 走同一条 `ResolveWorkingDir` 链路**，否则员工写到 `<root>/workspace/` 而
  评审员去 `<root>/` 找 → 文件找不到（这是曾经踩过的坑）。

---

## 四、两套 Loop 的差异对比

| 维度 | Worker `DefaultAgent.Run` | Reviewer `DefaultReviewerAgent.Review` |
|---|---|---|
| 返回形态 | `*ChatResult`（绝不 `nil`，绝不 `panic`） | `(*ReviewerResult, error)`（可上抛错误） |
| 触发方 | 前端对话 / 内部任务 / studio 钩子续修 | 仅 studio 钩子（worker 完成 task 后）调度 |
| 流式 | 按 `req.Stream` 走 `ChatStream` 或 `Chat` | 固定非流式 `Chat` |
| Mode | 按 worker Mode 推导（assistant/plan/ask） | 固定 ask（只读，禁改员工产物） |
| 工具策略 | 显式 policy / Mode 推导 / disabled 黑名单 | `PolicyNone`（无产物）或 `PolicyReviewOnly`+ disabled |
| 上下文来源 | session 全部历史（压缩后） | 严格 `session+task` 的 `user/assistant` 子集 |
| 存储 | 落 `conversations` / `chat_log`（员工会话） | 落 `reviewer_messages` / `reviewer_runs` / `reviewer_decisions`（独立，不混员工） |
| 最大轮数 | `config.MaxLoopRounds()` | `min(8, config.MaxLoopRounds())` |
| 停滞/打转护栏 | `StagnationDetector` + `TextLoopDetector` + 重复指纹 + 重试 | **无**（只读评审，靠 VERDICT 解析收尾，达上限归 fail） |
| 取消 | 支持（`listener.Cancelled()`） | 不支持（固定 `func() bool { return false }`） |
| 产物白名单 | 不适用 | `read_file` 仅允许读本 task 产物清单 |
| 范围约束 | 由 system_prompt + 工具可见性决定 | prompt 显式声明 + 工具策略 + 白名单「三层收敛」 |

---

## 五、端到端串联（Studio 评审闭环）

```mermaid
sequenceDiagram
    participant W as Worker Agent Loop
    participant H as taskDoneCb 钩子
    participant S as StudioService
    participant R as ReviewerRunService
    participant RV as Reviewer Agent Loop
    participant DB as studio 表

    W->>W: 完成任务 task (runOne 返回)
    W->>W: postDrain: EndProducing / MarkDone
    W-->>H: taskDoneCb(worker, session, lastTask)   %% 同步，非 goroutine
    H->>S: ReviewAfterTask
    S->>S: 查绑定 studio（无则直接返回）
    S->>S: runReviewCycle (建/续 ReviewCycle，恢复 reviewProgress 进度)
    loop 外层：逐个评审员 (按 order_no 串行，每人独占一阶段)
        loop 内层：该评审员 rRound 1..maxRevisions
            S->>R: OnReviewerCompleted(studio, reviewer, ..., rRound)
            R->>RV: factory.New(r).Review(ctx)
            RV->>RV: 独立 agent loop (读任务链, 产 VERDICT)
            RV-->>R: ReviewerResult / error
            R->>DB: 落 reviewer_runs/messages/decisions
            R-->>S: ReviewerDecision (pass / fail / error)
            S->>DB: persistVerdict 回填 review_verdicts
            alt pass
                S->>S: break → 下一个评审员
            else error（调用失败）
                S->>DB: CycleError 终态
                Note over S,W: 【红线】不给 worker 发任何内容，立即 return
            else fail 且 rRound < maxRevisions
                S->>DB: CycleRevising
                S->>S: reviewProgress 记 {该评审员, rRound+1}
                S->>W: ContinueTask(worker, session, task, feedback)  %% source=reviewer
            else fail 且已达上限
                S->>S: break → 下一个评审员（本评审员记不通过）
            end
        end
    end
    W->>W: postDrain 检出 pending>0 → 触发新 drain（修订在同一 loop 内续跑）
    W->>W: 员工改完 → 再次 postDrain → ReviewAfterTask 重入，从断点续跑该评审员
    S->>S: gate 决策 (gateApproved(passCount, total))
    alt 达到 gate
        S->>DB: CycleApproved
    else 未达 gate（有人改到上限仍不通过）
        S->>DB: CycleExhausted (人收尾)
    end
```

**关键设计点（来自 `studio_service.go`）**

1. **钩子仍是「只续审、不凭空开审」**：worker 未绑定工作室 → `ReviewAfterTask` 直接返回（保住「员工模块不背评审、入口只在工作室」）；
   该根任务无周期 → 自动建首轮周期开审；已有 `reviewing`/`revising` 周期 → 从 `reviewProgress` 断点续跑；
   `approved`/`exhausted`/`errored` 周期不续审（双保险终态保护，手动重审 `allowRerun=true` 可绕过）。
2. **触发点是 `postDrain` 而不是 `runOne` 的 defer**：`postDrain` 里总线窗口已关、本轮任务已消费完，
   `ContinueTask` 建的修订子任务会被紧随其后的 `PendingCount>0` 分支捕获并触发新 drain
   → 天然形成「同一 loop 内续改」，**不再需要 `WaitIdle`**（已随补审队列一并删除）。
3. **串行阶段式进度 `reviewProgress sync.Map`**（`cycleID → {reviewerIdx, reviewerRound}`）：
   评审不跨进程、不跨 drain 存活，内存记录足够；跨 drain 的「A 未过 → 续改 → 再审 A」靠它从断点恢复，
   避免每次重入都从第一个评审员重跑一遍。
4. **无 `inFlight` 串行锁**：评审是 drain 收尾的同步步骤，同一时刻不可能有两轮评审，锁与补审队列一并删除
   （`reviewActive()` 保留为恒 `false` 的只读探针，仅作观测/兼容）。
5. **续修降级**：`ContinueTask` 失败 → 降级 `CycleExhausted`，避免悬挂在 `revising` 永不收尾。
6. **`revising` 非终态**：终态保护只拦 `approved`/`exhausted`/`errored`；前端把 `revising` 映射为 `.mrole queue`（橙），无需改前端。
7. **评审员名单取新 `reviewers` 实体**（`reviewerDao.ListByStudio`，经 `reviewer_assignments` 归属排序），
   **不是**遗留 `studio_personas` 表 —— 后者自评审员编辑器 v1.1 起已不再写入、恒为空，
   若读它会「配了委员却无人上场 → 周期直接 approved」，表现为「评审从来没跑」。遗留表仅作老库兜底。

---

## 六、落库与可观测

| 数据 | 写入位置 | 用途 |
|---|---|---|
| 员工对话/工具日志 | `conversations` / `chat_log`（经 `memory.Append*`） | 前端对话流、评审消息源 |
| 逐轮追踪 | `round_trace`（recordRoundTrace，default_agent.go:930） | 「逐轮追踪」面板（ROUND_READY 事件驱动自动刷新） |
| 采样日志 | `sampling_log`（recordSampling，受 `SamplingLogEnabled` 开关） | LLM 采样诊断 |
| 评审跑次 | `reviewer_runs`（含 `ModelConfigJSON`/`ToolSpecsJSON`/`TokenUsageJSON`） | 评审员逐轮明细面板 |
| 评审消息 | `reviewer_messages` | 评审内部对话流（独立，不混员工） |
| 评审决策 | `reviewer_decisions` → 回填 `review_verdicts` | 委员会面板裁决 |
| 评审周期 | `review_cycle`（status: reviewing/revising/approved/exhausted） | 闭环状态机 |

---

## 七、相关源文件索引

| 文件 | 职责 |
|---|---|
| `src/internal/agent/impl/default_agent.go` | Worker agent loop 主实现（Run / runAgentLoop / runRound / processResponse / handleToolCalls / execTool） |
| `src/internal/agent/services/agent.go` | `Agent` 接口契约 |
| `src/internal/agent/guard/stagnation_detector.go` | 工具停滞检测（参数指纹+输出） |
| `src/internal/agent/guard/text_loop_detector.go` | 纯文本空转检测 |
| `src/internal/reviewer/impl/default_reviewer_agent.go` | Reviewer 独立 agent loop（Review / buildMessages / buildReviewPrompt / parseReviewerVerdict） |
| `src/internal/reviewer/services/reviewer.go` | `ReviewerAgent` / `ReviewerRunService` / `ReviewerContext` / `ReviewerResult` 契约 |
| `src/internal/reviewer/impl/default_reviewer_run_service.go` | 评审调度（`OnReviewerCompleted` 跑单个评审员 + 落库；`OnTaskCompleted` 为全量兼容入口） |
| `src/internal/reviewer/impl/default_reviewer_factory.go` | 评审员工厂（New） |
| `src/internal/studio/impl/studio_service.go` | 工作室编排（ReviewAfterTask / runReviewCycle 串行阶段式 / gate / ContinueTask / listStageReviewers） |
| `src/internal/chat/chat_session_manager.go` | `postDrain` 同步调用 taskDoneCb + ContinueTask 钩子桥接（记录 `inbox.lastTaskID`） |
| `src/internal/web/handler/chat_handler.go` | HTTP 入口（chat / runSyncChat → agent.Run） |
