# Worker → 评审员 → 审核 交互过程：代码实现与需求文档差异审计

> 审计范围：以 `docs/requirements.md` 为基准，对照 `src/internal/chat`、`src/internal/studio`、`src/internal/reviewer`、`src/internal/web/static/app.js` 的实际代码，梳理 worker 完成任务后触发评审、评审员串行审核、FAIL 反馈回写、调用失败终止、以及面板展示的全流程，并列出与需求说明不一致或值得注意的差异点。
> 审计时间：2026-08-30

---

## 一、代码实际交互时序图

```
用户发送消息
   │
   ▼
ChatSessionManager.Submit(task#1, source=user, source_name=我)
   │
   ▼
drain() ──► runOne(task#1) ──► agent.Run() 完成员工回答
   │                              │
   │                              ▼
   │                    runOne defer：MarkDone(task#1), Publish DONE
   │                              │
   ▼                              ▼
postDrain()                     taskDoneCb=StudioService.ReviewAfterTask
   │                              │
   │                              ▼
   │                    ReviewAfterTask(workerID, sessionID, task#1)
   │                              │
   │                              ▼
   │                    runReviewCycle(studio, task#1)
   │                              │
   │            ┌─────────────────┼─────────────────┐
   │            │                 │                 │
   │            ▼                 ▼                 ▼
   │    Reviewer A 整轮    Reviewer B 整轮    Reviewer C 整轮
   │    (rRound 1..N)      (rRound 1..N)      (rRound 1..N)
   │            │                 │                 │
   │            ▼                 ▼                 ▼
   │    Decision pass/fail/error                 ...
   │            │
   │    ┌───────┴───────┐
   │    │               │
   │    ▼               ▼
   │   PASS          FAIL
   │    │               │
   │    ▼               ▼
   │  下一评审员    rRound < maxRevisions ?
   │                    │
   │            ┌───────┴───────┐
   │            │               │
   │            ▼               ▼
   │           是             否
   │            │               │
   │            ▼               ▼
   │    composeSingleFeedback   该评审员记不通过
   │    source=reviewer         break，进入下一评审员
   │    source_name=A名
   │            │
   │            ▼
   │    ChatSessionManager.ContinueTask(feedback, source_name)
   │            │
   │            ▼
   │    InsertChild(task#2, parent=task#1, root=task#1,
   │                 source=reviewer, source_name=A名)
   │            │
   ▼            ▼
postDrain 检测到 PendingCount>0
   │
   ▼
dispatch() 触发新 drain
   │
   ▼
runOne(task#2) ──► agent.Run() 员工修订
   │
   ▼
postDrain 再次触发 ReviewAfterTask(task#2)
   │
   ▼
runReviewCycle 从 reviewProgress 恢复：
   继续 Reviewer A 的 rRound+1（而非从头开始）
   ...循环直到 A 通过或达上限，再放 B 上场
```

关键入口文件：

| 步骤 | 文件 | 函数 |
|------|------|------|
| 任务提交/调度 | `src/internal/chat/chat_session_manager.go` | `Submit`, `drain`, `runOne`, `postDrain`, `ContinueTask` |
| 评审触发 | `src/internal/studio/impl/studio_service.go` | `ReviewAfterTask`, `runReviewCycle` |
| 评审员单轮执行 | `src/internal/reviewer/impl/default_reviewer_run_service.go` | `OnReviewerCompleted`, `_runOne` |
| 评审员 agent 上下文 | `src/internal/reviewer/impl/default_reviewer_agent.go` | `Review`, `buildMessages`, `buildReviewPrompt` |
| 面板渲染 | `src/internal/web/static/app.js` | `renderCommittee`, `cmRenderReviewers`, `renderHistory` |
| 清空会话 | `src/internal/web/handler/worker_query_handler.go` | `clear` |

---

## 二、与需求文档逐项对照

### 2.1 评审触发位置：嵌在 agent loop 收尾前（需求 §二 / §十）

**需求说明：**

- 评审不是独立后台流程，而是 worker agent loop 在「本轮任务干完、准备 EXIT_STOP 收尾」前同步插入的串行步骤。
- 触发点必须在总线窗口关闭后，FAIL 时 `ContinueTask` 新建的子任务能被当前 loop 续改。

**代码实现：**

- `ChatSessionManager.runOne` 完成后，在 `defer` 里 `MarkDone`、发布 `DONE`、调用 `Cancels.MarkDone`。
- `drain` 的 `defer m.postDrain(...)` 在 for 循环结束后调用。
- `postDrain` 里先 `EndProducing`/`MarkDone`，再同步调用 `taskDoneCb`（即 `ReviewAfterTask`），最后才检测 `PendingCount>0` 决定是否再次 `dispatch`。
- `factory.go:164` 注册：`workerHandler.Dispatcher().SetTaskDoneCallback(studioService.ReviewAfterTask)`。

**结论：一致。** 触发点确实在 drain 收尾阶段、producing 窗口已关；FAIL 后的 `ContinueTask` 紧接着被 `PendingCount>0` 分支捕获。

---

### 2.2 串行阶段式：A 整轮 → B 整轮 → C 整轮（需求 §二）

**需求说明：**

- 评审员按配置顺序串行，一人独占一整个闭环阶段；A 未收尾前 B 不得上场。
- 某评审员 FAIL 且未达上限 → 当前 loop 内塞回员工改，改完再审该评审员，直到 PASS 或达上限。

**代码实现：**

- `runReviewCycle` 使用双层循环：外层 `for stg.reviewerIdx < len(enabled)` 按 `order_no` 遍历评审员；内层 `for rRound <= maxRounds` 跑该评审员的多轮续改。
- `reviewProgress sync.Map`（cycleID → `{reviewerIdx, reviewerRound}`）保存跨 drain 的进度，使员工修订后重入时能从断点续跑。
- `DefaultReviewerRunService.OnReviewerCompleted` 一次只跑**一个**评审员，由 studio 层决定下一个谁上场。

**结论：一致。** e2e `verify_serial_review.js` 验证跑次序列为 `["委员甲","委员甲","委员乙"]`，证明 A 的整轮闭环完成后 B 才上场。

---

### 2.3 达上限后是否继续让下一个评审员上场（需求 §二 vs §十 内部冲突）

**需求 §二 原文：**

> "X 的修订次数达上限仍未通过 → X 的整轮闭环强制收尾……**后续评审员是否还上场，按第十节'达上限终态'规则处理（见第十节，通常停止整个评审、交由人决断，不再自动放行给下一评审员）**。"

**需求 §十 实现要点原文：**

> "达上限仍 FAIL → 该评审员记不通过、**放下一个评审员**，最后统一按 `gateApproved(passCount, total)` 收口为 `approved` / `exhausted`。"

**代码实现：**

- `studio_service.go:395-398`：当 `rRound == maxRounds` 且仍 FAIL 时，`break` 退出内层循环，然后 `stg.reviewerIdx++` 进入下一个评审员。
- 最终 `countReviewersPassed` 统计 PASS 数，`gateApproved` 决定 approved/exhausted。

**结论：** 代码遵循 §十 实现要点，但与 §二 早期表述的「通常停止整个评审、交由人决断」存在语义冲突。建议统一需求文档措辞，避免读者误解。

---

### 2.4 调用失败终止策略（需求 §十）

**需求说明：**

- 任一评审员模型调用失败（4xx/5xx、未配置模型等）→ 整周期 `errored` 终态。
- 绝不把错误内容塞回 loop / 发给员工；worker 在失败轮收不到任何内容。
- 真实错误原文落库，在委员会面板「审批记录」里以红字「调用失败」展示。

**代码实现：**

- `_runOne` 中 agent 调用失败时返回 `Decision:"error"` 的 `ReviewerDecision`，`Comments` 包含原始错误。
- `runReviewCycle:364-371` 判定 `verdict == VerdictError` 后，`UpdateStatus(CycleError)`、`reviewProgress.Delete`、直接 `return`，不调用 `ContinueTask`。
- 前端 `cmVerdictLabel('error')` 渲染为「调用失败」，并用 `tool`（红）class。

**结论：一致。** e2e `verify_review_infra_error.js` 验证 `reviewerTaskCount === 0` 且 cycle 为 `errored`。

---

### 2.5 反馈格式：一句结论 + 最多 3 条 file:line（需求 §二 / §八 8.6）

**需求说明：**

- 员工收到的反馈必须是「一句结论 + 最多 3 条具体意见（文件:行号）」。
- 绝不含 VERDICT/FINDINGS 私审原文。

**代码实现：**

- `composeSingleFeedback(reviewerName, comments, evidence)` 生成：
  ```
  评审未通过，请修订：<结论>
  具体问题：
  - file:line issue
  - file:line issue
  ```
- 证据取自 `ReviewerDecision.EvidenceArray()`，最多 3 条（与 reviewer agent `parseReviewerVerdict` 的截断一致）。
- 通过 `findingsToText` 渲染，保证员工看到的格式与委员会面板一致。

**结论：一致。** 早期代码只传 `comments` 导致反馈只有一句结论（13 字），已修复。

---

### 2.6 任务链与「不覆盖」原则（需求 §八）

**需求说明：**

- 评审反馈进来时「只新增、不覆写」：新建 `task#2`，`parent=task#1`、`root=task#1`、`source=reviewer`、角色名=评审员名。
- 任务链四坐标齐全：`session_id`、`worker_id`、`task_id`、`parent_task_id`、`root_task_id`、`source`、角色名。
- 评审内容 = 从根任务到当前任务的整条链。

**代码实现：**

- `ChatSessionManager.ContinueTask` 调用 `Tasks.InsertChild(workerID, sessionID, feedback, ..., taskID, "reviewer", sourceName)`。
- `TaskStore.insertTask` 在同一次 `ds.Exec` 内计算 `seq` 和 `root_task_id`：有父任务时取父任务的 `root_task_id`，缺失则回退为父任务 id。
- `DefaultReviewerRunService.resolveChain` 用 `root_task_id` 一次取出整链 id 列表，再批量补齐每环的 `source`/`source_name`。
- `DefaultReviewerAgent.buildMessages` 只读取链上 task 的 `user`/`assistant` 消息（排除 `tool`/`notice`/`error`），并给 `user` 消息加上 `[我]` / `[评审员 XXX]` 前缀。
- `DefaultReviewerAgent.parseChainArtifacts` 从链上各 task 的 `chat_log` 提取产物文件，按环分组；`unionArtifacts` 生成 read_file 白名单。

**结论：一致。**

---

### 2.7 消息流里区分「我发的」与「评审员发的」（需求 §八 8.6）

**需求说明：**

- 消息流里评审员反馈是独立气泡，标着「评审员 XXX」。
- 刷新后仍在。

**代码实现：**

- `runOne` 在落库用户消息时，若 `task.Source == "reviewer"` 则调用 `SetMessageSource(persisted, "reviewer", task.SourceName)`。
- `publishUserMessage` 下发 `user_msg` 帧时透传 `source`/`sourceName`。
- `app.js:2448-2460` 渲染时识别 `role === 'user' && m.source === 'reviewer'`，气泡标题显示「评审员 xxx」，头像 class 使用 `reviewer-avatar`。
- `app.js:3756-3790` 的 `onUserMsgFrame` 只渲染 `source=reviewer` 的消息，避免重复渲染用户手动发送的消息。

**结论：一致。**

---

### 2.8 评审范围约束（需求 §七）

**需求说明：**

- 评审员只对「当前 task 回答问题的消息」及「该 task 的文件产物」进行评审。
- 纯对话 task 无文件产物 → 只读文本，不翻看目录其他文件。

**代码实现：**

- `DefaultReviewerAgent.Review`：无产物文件时 `base = PolicyNone`（不给任何文件工具）；有产物时 `base = PolicyReviewOnly`。
- `read_file` 调用时校验 `artifactAllowed(ctx.ArtifactFiles, target_file, toolCtx)`，越界读取被拒绝。
- `buildMessages` 只从链上 task 读取 `user`/`assistant` 消息，工具日志/系统消息被排除。

**结论：一致。**

---

### 2.9 委员会面板结构（需求 §九）

**需求说明：**

- 没有独立工作室页面；选中员工 = 进入员工工作台，委员会面板是 dock 中的标准折叠面板。
- 员工没团队 → 显示「未绑定评审团队」+ 创建按钮；有团队 → 显示团队名、策略、委员数、编辑/删除。
- 委员的增删改都在「委员」标签页里。
- 审批记录挂在每个委员下；不再有独立的「诊断记录 / 历史」标签页。

**代码实现：**

- `app.js:7040-7092` `renderCommittee` 在 `#committeeView` 内渲染，使用 `.panel-head`、`.dock-tabs`、`.dock-pane`、`.members`、`.msg-list`、`.mrole.*` 等既有 dock 组件词汇。
- 仅保留「委员」一个 tab，审批记录以 `.rv-records` / `.rv-run-item` 挂在每个委员卡片下。
- 切换员工时 `loadCommittee()` 会重新拉取并渲染；无团队时显示 `<div class="empty small">当前员工未绑定评审团队</div>`。
- 删除工作室后 `S.currentStudio = null` 并重新 `loadCommittee()`。

**结论：基本一致。**

**注意差异：** 需求 §九 9.4 第 2 点要求「切换员工时面板必须跟着变」。代码在切换 worker 时调用 `loadCommittee()`，会正确切换。但面板内部状态（如某委员卡片的审批记录是否展开、滚动位置）没有持久化到本地存储，切换走再切回来会丢失展开态——这是体验问题，不属于需求硬违反。

---

### 2.10 「清空会话」行为与性能（用户截图反馈）

**用户观察：** 点击「清空会话」有时很卡。

**代码实际：**

`worker_query_handler.go:239-255` `clear` 处理流程：

1. `cancels.Cancel(sid)` — 登记取消信号。
2. `tasks.CancelPending(w.ID, sid)` — 把 pending 任务置为 cancelled。
3. `memory.Clear(sid)` — 清空上下文记忆（运行时内存）。
4. `tasks.DeleteBySession(w.ID, sid)` — 物理删除该会话全部 task 行。
5. 日志记录，返回成功。

**差异点：**

1. **没有删除 messages / chat_log**：`ConversationDao.ClearSession(sessionID)` 已实现（删除 `messages`、`chat_log`、`todos`、`sampling`、`round_trace`），但 `clear` handler **没有调用它**。这意味着点击「清空会话」后，持久化的消息记录仍在，刷新页面或重新进入会话会重新加载历史消息。
   - 前端 `clearChat()` 仅清空 DOM（`clearChatBody`），不删除后端消息。
   - 按钮文案写「清空当前会话的全部消息」，实际只清空了 task 和运行时记忆，与文案不符。

2. **没有清理评审相关数据**：`reviewer_runs`、`reviewer_decisions`、`review_cycles`、`review_verdicts` 等工作室评审记录未被清理；删除 task 后，这些表里的 `task_id` 变成悬空外键。

3. **性能方面：** `tasks.DeleteBySession` 使用索引 `idx_tasks_session(worker_id, session_id, status, seq)`，按 worker+session 删除效率尚可。但 `messages`/`chat_log` 等表若未按会话清理，数据量大会导致后续 `loadHistory`、`contextUsage` 等查询变慢——这可能是用户感觉「卡」的间接原因。

**建议：**

- `clear` handler 应调用 `conversations.ClearSession(sid)` 一并删除消息、chat_log、采样、逐轮追踪。
- 如需保留消息但只清空 task，应把按钮文案改为「清空任务/运行状态」等更准确的描述。
- 考虑在评审周期表中增加 worker/session 维度的清理，或在删除 task 时级联清理对应的 `review_cycles`/`review_verdicts`。

---

## 三、其它细节差异

### 3.1 `studioDispatcher` 接口注释与实际行为不一致

- `studio_service.go:118-126` 的接口注释仍写："sourceName 为本轮反馈的发起者角色名（评审员名，**多个用「、」连接**）"。
- 实际串行阶段式改造后，每次只会有一个评审员的反馈（A 的整轮闭环内不可能同时收到 B 的反馈），`composeSingleFeedback` 返回的 `sourceName` 永远是单个评审员名字。
- 多委员合并反馈的旧路径（`composeFeedback` 及其私有助手）已删除。
- **建议：** 删除接口注释中「多个用「、」连接」的过时描述。

### 3.2 `ChatSessionManager.WaitIdle` 成为死代码

- `WaitIdle` 及 `isDispatching` 仍保留完整实现和长篇注释，但 `studioDispatcher` 接口已删除 `WaitIdle`、 studio 侧也不再调用。
- **建议：** 删除 `WaitIdle`/`isDispatching` 或标记为 deprecated，避免误导后续维护者。

### 3.3 `schema-unified.sql` 与代码字段不一致

- `tasks` 表在代码中写入 `parent_task_id`、`root_task_id`、`source`、`source_name` 四列，但 `src/internal/dao/embed/schema-unified.sql` 的 `CREATE TABLE tasks` 只声明到 `source`，缺少 `root_task_id` 和 `source_name`。
- 依赖 `SqliteDataSource.migrate()` 在运行时 ALTER TABLE 补列和建索引（`build_tmp/server8080.log` 可见迁移日志）。
- **风险：** 新环境/空库首次启动时依赖迁移；若迁移遗漏或顺序出错，会导致 `INSERT` 失败。建议把 `root_task_id`、`source_name` 补入基础建表语句，使 schema 文件成为单一真相来源。

### 3.4 评审员模型继承顺序

- 需求文档未明确继承顺序，但实现为「评审员自身配置 > 执行员工 > 全局默认」。
- 代码 `_runOne:172` 和 `resolveReviewerModelConfig` 均按此顺序 `Merge`。
- 该行为合理，但需求文档未显式描述，建议补充到 §十 或 §九。

---

## 四、总体结论

| 维度 | 结论 |
|------|------|
| 评审触发位置 | ✅ 符合需求：嵌在 drain 收尾、producing 关闭后同步调用 |
| 串行阶段式 A→B→C | ✅ 符合需求：双层循环 + reviewProgress 断点续跑 |
| 调用失败终止 | ✅ 符合需求：`errored` 终态、不回写员工、面板展示调用失败 |
| 反馈格式 | ✅ 符合需求：一句结论 + ≤3 条 file:line |
| 任务链不覆盖 | ✅ 符合需求：`parent_task_id`/`root_task_id`/`source=reviewer`/角色名 |
| 消息流区分 | ✅ 符合需求：前端渲染「评审员 XXX」独立气泡 |
| 评审范围约束 | ✅ 符合需求：链上消息 + 产物白名单 |
| 面板结构 | ⚠️ 基本一致；切换员工后面板内部展开/滚动状态会丢失（体验问题） |
| 达上限后是否放行下一评审员 | ⚠️ 代码按 §十 实现要点放行，但与 §二 早期「通常停止整个评审」表述冲突 |
| 清空会话 | ❌ 未调用 `ClearSession` 删除 messages/chat_log；文案与实际行为不符；可能间接导致卡顿 |
| 接口/schema 整洁度 | ⚠️ `WaitIdle` 死代码、`studioDispatcher` 注释过时、schema 文件缺列 |

---

## 五、建议优先修复项

1. **清空会话应真正清空消息**：`worker_query_handler.go:clear` 补调 `conversations.ClearSession(sid)`，并考虑同步清理评审周期/跑次数据，或把按钮文案改准确。
2. **统一需求文档 §二 与 §十 的达上限语义**：明确是「停止整个评审」还是「继续下一个评审员、最后 gate 收口」。
3. **补齐 schema-unified.sql**：把 `tasks.root_task_id`、`tasks.source_name`、`messages.source_name` 写入基础建表语句，减少运行时迁移依赖。
4. **清理死代码/过时注释**：删除 `ChatSessionManager.WaitIdle`/`isDispatching`，修正 `studioDispatcher` 接口注释。
