# 评审闭环实时性 / Worker 切换 / 卡顿死锁 专项审计与优化方案

> 审计日期：2026-08-31
> 审计范围：`reviewer` / `chat` / `studio` / `web(handler+static)` 四个包中与「评审反馈实时渲染、worker 切换状态衔接、闭环卡顿死锁」相关的全部链路
> 方法：源码静态追踪（全部结论均给出 `文件:行号` 坐标），未做代码改动
> 相关文档：`docs/agent-loop-worker-reviewer.md`（两套 loop 的流程说明）、`docs/code-review-deadlock-efficiency-style.md`（并发隐患排查）

---

## 一、结论速览（四问直答）

| # | 问题 | 结论 | 关键证据 |
|---|---|---|---|
| Q2 | **评审员提出问题后，agent loop 处理反馈（修订）时能实时渲染吗？** | ✅ **能，且这是整条链路上唯一实时的环节**。反馈以 `user_msg` 帧下发、渲染成带评审员名的气泡；修订输出走主 agent 管线，delta/tool 全量流式 | `chat_session_manager.go:316/336`、`app.js:3774` |
| Q3 | **tasks 未结束时切到其它 worker 卡不卡？** | ⚠️ **前端不卡，后端有一个确定的卡点**：评审链会**全程占用 1 个调度槽**（容量 `max(4,NumCPU)`），槽满时给其它员工发消息会**同步阻塞 HTTP 请求** | `worker_handler.go:74`、`chat_session_manager.go:119-121`、`chat_handler.go:151` |
| Q4 | **切回来显示状态能否正确衔接、正确渲染？** | ⚠️ **状态能衔接（busy 正确回正），但渲染有确定性缺陷**：`historyForReconnect` 截断到「最后一条 user」+ 重放**整个生产窗口**缓冲 = 主任务回复与评审反馈**重复渲染** | `worker_handler.go:405-425`、`session_output_bus.go:202`、`app.js:3645/3686/3768` |
| Q5 | **该闭环是否死锁/卡顿？** | ✅ **结构上不死锁**（4 条收敛保证，见 §五）；⚠️ 但存在 4 类「类卡死」长时占用：槽位占用、评审不可取消、评审无超时、进度纯内存重启即丢 | `chat_session_manager.go:173/474`、`default_reviewer_agent.go:73`、`studio_service.go:60-62` |

一句话总结：**闭环不会死锁；评审员的结论只在「未过且还能改」时才进聊天区（且是被裁剪过的精简版），「通过 / 最后一次未过 / 调用失败」三种终局在聊天区完全静默；切走再切回会遇到重复渲染；并发评审会拖慢/挂住其它员工的提交请求。**

> **口径说明**：评审员自身采用非流式调用（`client.Chat`）不在本次优化范围内 —— 评审员不面向用户输出，过程不流式是合理的。本次只关心**结论文本的落地可见性**。

---

## 二、现状链路

### 2.1 一次完整闭环的时序

```
用户提交
  │
  ├─ HTTP /chat/stream → produceStream → dispatcher.Submit() ── 同步抢 sem 槽 ──┐
  │                                                                            │
  └─ drain goroutine（占住 sem 槽，直到整条链结束才释放）                        │
        │                                                                       │
        ├─ bus.StartProducing()                    ← 生产窗口打开，缓冲清空       │
        ├─ runOne(主任务)                                                        │
        │     ├─ publishUserMessage → user_msg 帧（source=user，前端本地已渲染→跳过）
        │     └─ agent.Run(req, busListener) ── delta/tool/... ──► SSE ──► 前端   │
        │     └─ defer: Tasks().MarkDone(task.ID)   ← ★任务此刻已是 done          │
        │                                                                        │
        └─ postDrain()                                                           │
              ├─ taskDoneCb → StudioService.ReviewAfterTask                      │
              │     └─ runReviewCycle（串行阶段式）                               │
              │           ├─ 评审员 A：runDao.Create(status=running)              │
              │           │     └─ agent.Review()                                │
              │           │           └─ client.Chat() ×N 轮  ◄── 【完全静默】    │
              │           │                  · 不接总线 → 无 SSE                  │
              │           │                  · 过程只在 result.Messages 内存里     │
              │           │                  · 全部轮次跑完才批量落 reviewer_messages
              │           │     └─ decisionDao.Create + runDao.Update(done)       │
              │           │                                                       │
              │           ├─ FAIL 且未达上限 → ContinueTask                       │
              │           │     ├─ InsertChild(source=reviewer) → pending 子任务   │
              │           │     └─ dispatching==true → 不重新 dispatch（★关键）    │
              │           └─ return（本轮 drain 让位）                            │
              │                                                                   │
              ├─ PendingCount > 0 → 继续消费修订子任务                             │
              │     └─ runOne(子任务)                                             │
              │           ├─ publishUserMessage → user_msg 帧（source=reviewer）   │
              │           │       └─ 前端 onUserMsgFrame 渲染「评审员 XXX」气泡 ✅  │
              │           └─ agent.Run → delta 流式 ✅                             │
              │                                                                   │
              └─ PendingCount == 0 → flushHeldDone(final=true) → DONE 下发        │
                                   → bus.EndProducing()（缓冲清空）               │
                                                                         释放槽 ──┘
```

### 2.2 三条数据通道的职责边界

| 通道 | 承载内容 | 刷新方式 | 覆盖到评审吗 |
|---|---|---|---|
| **内容流** `/chat/stream`（SSE） | delta / tool / user_msg / done | 事件驱动，实时 | 仅覆盖「修订子任务」，评审阶段零事件 |
| **状态流** `/status-stream`（SSE，700ms 轮询） | `busy = len(running tasks) > 0` | 服务端轮询任务表，变化才推 | ❌ 评审期间任务已 done → **推 false（假空闲）** |
| **REST 拉取** | 委员会面板 `/reviewers`+`/reviewer-runs`、任务列表 `/session-tasks` | **无定时轮询**，仅 dock 打开 / 手动点击 / 忙→闲跳变时拉一次 | 数据完整，但**时机靠人** |

---

## 三、逐问详解

### Q2 修订阶段 —— 为什么能看见

FAIL → `composeSingleFeedback` 生成反馈文本 → `ContinueTask`（`chat_session_manager.go:459`）：

- `InsertChild(..., parentTaskID, "reviewer", sourceName)` 建子任务（`:466`）
- 子任务被 `postDrain` 的 for 循环 claim → 走**同一个 `runOne`**（`:213`）
- `runOne` 里 `publishUserMessage(..., task.Source="reviewer", task.SourceName)`（`:316`）→ 发 `user_msg` 帧，带 `source` / `sourceName` / `taskId`
- 前端 `onUserMsgFrame`（`app.js:3774`）：`source==='reviewer'` 才渲染，并以 `_renderedReviewerTasks[taskId]` 幂等去重（`:3768`）
- 随后 `agent.Run` 的 delta/tool 帧走主链路，完整实时

→ **从"反馈已生成"这一刻起是全实时的**；问题只在于"反馈是怎么生成的"不可见。

### Q3 切到其它 worker —— 卡在哪

分三层看：

| 层 | 是否卡 | 机制 |
|---|---|---|
| 前端 UI | ✅ 不卡 | `selectWorker`（`app.js:1393`）先同步 `resetChatState()` → `abortTail()` 断流 + 按钮复位，再异步重建（`loadSessions(heavy:false)` → `loadHistory()` → `resumeStream()`），并有 [500,1500,3000]ms 空白重试安全网 |
| 后端任务执行 | ✅ 不卡 | 切走只是断开订阅，`drain` 在服务端照跑，与其它 worker 的 drain 互不干扰（`inboxes` 按 `(worker,session)` 隔离） |
| **新提交** | ⚠️ **会卡** | 见下 |

**卡点根因**：`dispatch`（`chat_session_manager.go:119-121`）第一步是 `m.sem <- struct{}{}`，**同步阻塞**；槽容量 = `maxInt(4, runtime.NumCPU())`（`worker_handler.go:74`）。而 `Submit` 是在 HTTP handler 里同步调用的（`chat_handler.go:151`）。

一个评审链从 `StartProducing` 到 `EndProducing` 全程占住 1 个槽 —— 时间 = 主任务 + Σ(评审员调用) + Σ(修订任务)。按默认 3 个评审员 × 每人最多 3 轮估算，**最坏情况是 9 轮「评审 + 修订」串行**。

→ 当并发链数 ≥ 4（或 NumCPU）时，第 N+1 个员工的**提交请求会一直挂在 HTTP 层**，表现为"点了发送转圈不返回"，且与该员工自身毫无关系。这是本次审计中**唯一会造成用户可感知"卡顿"的确定性问题**。

### Q4 切回来 —— 状态衔接 vs 渲染

**能衔接的部分（已验证）**：
- 切回时 `resumeStream()` → POST `/chat/stream`（无 message）→ `consumeStream`（`chat_handler.go:86`）
- `IsProducing == true` → 服务端先发 `reset` 帧（`:95`）→ 前端 `onReset()`（`app.js:3686`）→ **`setBusy(true)`** → 按钮正确回到"处理中" ✅
- 接着发 `history` 帧 → `onHistory` → `renderHistory` 原子替换 DOM ✅

**不能正确渲染的部分（缺陷 R-1，本次新发现）**：

```
historyForReconnect(sid)            worker_handler.go:405
  └─ 截断到「最后一条 role=user」   ← 评审链里 = 最新那条评审反馈
SubscribeAndReplay(...)             session_output_bus.go:202
  └─ 重放【整个生产窗口】的缓冲     ← 含主任务全部 delta + 已落库的评审反馈 user_msg
```

- 生产窗口在评审链期间**始终是同一个**（`StartProducing` 在 drain 开头、`EndProducing` 在 postDrain 末尾，中途不清空），缓冲因此**横跨主任务 + 第 1 轮修订 + 第 2 轮修订 + …**（`session_output_bus.go:167`）
- 历史截断到「最后一个 user」= 最新那条评审反馈，所以**主任务回复和之前的评审反馈都在 history 里**
- 重放时：主任务 delta → `ensureLive()` 新建气泡再渲染一遍；评审反馈 `user_msg` → `renderHistory` 已把 `_renderedReviewerTasks` 清空（`app.js:2401`），去重失效 → **再渲染一遍**

→ **症状**：评审链中途切走再切回，聊天区出现"主任务回复重复一遍 + 评审反馈气泡重复一遍"，且排在截断后的历史之后。**修订轮次越多，重复越严重。**

**次要缺陷**：

- **R-2 缓冲溢出丢头**：`maxBuffer = 2000`（`session_output_bus.go:11,169-171`），超限丢最旧。长评审链可能溢出，重放时前面的 `user_msg`（评审反馈）帧被丢弃 → 反馈气泡缺失。
- **R-3 任务列表徽章不更新**：评审运行期间任务表**没有 running 行**（`runOne` 的 defer 在 `:272` 就把任务置 done，评审在之后的 `postDrain` 里跑）。`status-stream` 的 `busy = len(run) > 0`（`status_stream_handler.go:121`）判为 false；任务列表的「审核中」徽章依赖 `/session-tasks` 的 `reviewCycleStatus`，而 `loadSessionTasks` **没有轮询**（触发点见 `app.js:1425/2025/2038/3733/3933/4053/5168/6002`）。
  → 评审期间任务列表仍显示「已完成」，只有等链末 `onDone` 触发的 `loadSessionTasks`（`:3733`）才刷新一次。
- **R-4 前端 busy 的三源猜测**：`S.pending`（本地计数，`resetChatState` 会清零）+ `status-stream` 的 `busy` + `loadSessionTasks` 的 running 检测，三者互相打补丁（`:2236/2238`）。评审期靠 `S.pending>0` 这一条撑着，切走即失效。

### Q5 死锁 / 卡顿 —— 收敛性证明与类卡死风险

**为什么不死锁（4 条收敛保证）**：

1. `postDrain` 是**迭代 for**（`chat_session_manager.go:174`），不是递归；退出判据是 `PendingCount(w,sid) == 0`（`:186`）。
2. `ContinueTask` 在 drain 内部走 `ib.dispatching == true` 分支（`:474-479`），**不会重新申请 `m.sem`**。如果它在持有槽的 goroutine 里再抢一次槽，就是必然自锁 —— 现状靠这个判断避开，属于**脆弱但有效的不变式**（改动时务必保留）。
3. 评审轮次有**硬上界**：外层 `for stg.reviewerIdx < len(enabled)`，内层 `for rRound <= maxRounds`（默认 3，`studio_service.go:347/356`）。整链上界 = Σ maxRevisions，有限。
4. SQLite 单连接（`datasource.go:49` `SetMaxOpenConns(1)`）但：评审 DAO 全部 `defer rows.Close()` + 纯 scan（`reviewer_dao.go:254/317/324`）；编排层 DB 调用**离散**（Create → LLM → Create → Update），LLM 期间不持连接；`busy_timeout(8000)`（`datasource.go:44`）兜底。

**4 类「类卡死」风险**：

| 风险 | 机制 | 用户感受 |
|---|---|---|
| 槽位长时占用 | 评审链全程占 1 槽，槽数仅 `max(4,NumCPU)` | 其它员工提交挂住 HTTP（见 Q3） |
| **评审不可取消** | `toolCtx := tsvc.New(..., func() bool { return false })`（`default_reviewer_agent.go:73`）—— 取消探针**恒 false** | 点「停止」只停 worker agent，评审员 loop 继续跑到自然结束 |
| **评审无独立超时** | `client.Chat` 依赖全局 connectTimeout；评审员端点挂起（内网网关已知偶发 blink）会无限拖长 | 整条链挂住，槽位不释放 |
| **进度纯内存** | `reviewProgress sync.Map`（`studio_service.go:60-62`），进程重启即丢 | 重启后周期从 reviewerIdx=0 重审，或滞留 `reviewing` 无人收尾 |

---

## 四、风险清单

| ID | 风险 | 等级 | 触发条件 | 影响 | 证据坐标 |
|---|---|---|---|---|---|
| **R-0** | 评审链长期占用调度槽，槽满时新提交**同步阻塞 HTTP** | **高** | 并发评审链数 ≥ `max(4,NumCPU)` | 无关员工的提交请求挂住，整页等待 | `chat_session_manager.go:119`、`worker_handler.go:74`、`chat_handler.go:151` |
| **R-1** | 评审链中途切走再切回 → **主任务回复与评审反馈重复渲染** | **高** | 已产生 ≥1 条评审反馈、生产窗口未关闭时切换 worker/会话 | 聊天区内容重复、顺序错乱 | `worker_handler.go:405-425`、`session_output_bus.go:202`、`app.js:2401/3645` |
| **R-2** | 缓冲上限 2000，长链重放丢头 | 中 | 单生产窗口事件数 > 2000 | 重连后前面的评审反馈气泡缺失 | `session_output_bus.go:11,169-171` |
| **R-3** | 评审期间 `status-stream` 判 `busy=false`、任务列表无轮询 → 假空闲 / 徽章停在「已完成」 | 中 | 任何有评审员的员工 | 用户以为任务早结束了 | `status_stream_handler.go:121`、`app.js:1425` |
| **R-4** | 前端 busy 依赖 `S.pending + status-stream + loadSessionTasks` 三源猜测 | 中 | 切 worker / 刷新页面 | 状态闪烁、不一致 | `app.js:2236/2238/2339` |
| **R-5** | 评审员不可取消（取消探针恒 false） | 中 | 评审中点「停止」 | 停止不生效，槽位不释放 | `default_reviewer_agent.go:73` |
| **R-6** | 评审调用无独立超时 | 中 | 评审员模型端点挂起 | 整链挂住，同 R-0 放大 | `default_reviewer_agent.go:97` |
| **R-7** | `reviewProgress` 纯内存，重启丢失 | 中 | 服务重启 | 周期重审或滞留 `reviewing` | `studio_service.go:60-62` |
| **R-8** | 评审过程对前端完全不可见（**非流式可接受，仅列为背景**） | 低（已知取舍） | 任何评审 | 评审中间态无感知 | `default_reviewer_agent.go:97`、`agent_event.go:44-69` |
| **R-9** | 委员会面板无轮询，评审中打开看到旧快照 | 中（体验） | 评审期间打开面板 | 误以为评审没跑 | `app.js:7116/7970` |
| **R-10** | `status-stream` 每 700ms 做 `2N+1` 次全表查询（N=员工数），跑在单连接 SQLite 上 | 低-中 | 员工数较多 + 评审密集写 | DB 排队，放大所有操作延迟 | `status_stream_handler.go:54,90-91,121` |
| **R-11** | **改到上限仍 FAIL 的最后一轮意见不回灌**（既不发给员工、也不进聊天区） | **高** | `maxRevisions` 用尽仍 FAIL | 员工拿不到最后一次"还差在哪"，`exhausted` 后无从下手 | `studio_service.go:396`（条件是 `rRound < maxRounds`）、`:414-418` |
| **R-12** | PASS 时聊天区零反馈痕迹 | 中 | 评审通过 | 用户分不清"自然结束"与"通过审核" | `studio_service.go:390-393` |
| **R-13** | 评审员原文不进聊天区；FINDINGS 被双重截断为 ≤3 条 | 中 | 评审员列出 >3 条问题 | 员工只收到前 3 条，其余须翻面板 | `default_reviewer_agent.go:459-461`、`studio_service.go:482` |

---

## 五、优化方案

分三阶段。**P0 不动架构、风险最低，建议一次性做完**；P1 触及评审调度模型，需配合 e2e 回归；P2 属于架构演进。

### P0 —— 让评审"看得见"（预计 1 天，零架构改动）

#### P0-1 评审生命周期事件化

| 项 | 内容 |
|---|---|
| 目标 | 让评审阶段至少"阶段级可见"（谁在审、审完了、结论是什么） |
| 改动 | ① `agent/services/agent_event.go` 新增 3 个事件名：`REVIEW_START` / `REVIEW_DONE` / `REVIEW_ERROR` |
| | ② `chat_session_manager.go:177-182` 在 `m.taskDoneCb(...)` 前后 publish：`review_start{taskId}` → 回调 → `review_done{taskId, decision, reviewerName}` |
| | ③ 打通回调返回值：`taskDoneCb` 目前是 `func(workerID, sessionID, taskID string)`，改为返回 `*ReviewOutcome`（评审员名 / 决策 / 评语摘要），由 `StudioService.ReviewAfterTask` 填充 |
| | ④ 前端 `app.js` `onEventFrame` 加 3 个分支，渲染成"🔍 评审员 XXX 正在审核…" / "✅ 通过" / "❌ 未通过" 系统气泡 |
| 涉及文件 | `agent/services/agent_event.go`、`chat/session_output_bus.go`（无需改）、`chat/chat_session_manager.go`、`studio/impl/studio_service.go`、`web/static/app.js` |
| 验收 | e2e：发消息 → 断言出现「正在审核」气泡 → 断言出现评审员结论气泡 → 断言最终 DONE |

#### P0-2 委员会面板 + 任务列表轻量轮询

| 项 | 内容 |
|---|---|
| 目标 | 修 R-9 / R-3：评审中打开面板能看到实时状态 |
| 改动 | `app.js` 新增 `_dockPolling`（3s），参考 `_bgTasksPolling`（`:7970`）的守卫写法；**仅当**委员会 dock 段可见 且 `document.visibilityState==='visible'` 且当前有 `_committeeWorkerId` 时才调 `cmLoadReviewers()`；同一 tick 顺带 `loadSessionTasks()` |
| 注意 | 轮询刷新前必须收集并恢复面板的展开态（`.rv-records` 展开 / scrollTop），否则会打断用户正在看的审批记录——复用现有 polling 重渲染的保存/恢复逻辑 |
| 验收 | e2e：评审进行中打开面板 → 轮询 3s 内出现 `status=running` 的跑次记录 |

#### P0-3 `busy` 语义修正（修 R-3 根因）

| 项 | 内容 |
|---|---|
| 目标 | 评审期间服务端不再把会话报成"空闲" |
| 改动 | `status_stream_handler.go:121` 改为：`busy = len(run) > 0 \|\| h.owner.bus.IsProducing(w.ID, sid)`，并把 `sid` 纳入 `snapshotSigOf` 的指纹维度（否则 producing 变化不会触发重推） |
| 收益 | 前端 `applyStatusSnapshot` 里 `if (!effectiveBusy && S.pending>0) effectiveBusy = true` 这条**打补丁的守卫**（`app.js:2236`）可以从"必需"降级为"兜底"，切 worker 后也能立刻回正 |
| 验收 | e2e（`run_review_busy_status.sh` 扩展）：评审期间切走再切回 → 按钮须为"处理中" |

#### P0-4 补齐「结论可见性」的三个缺口（R-11 / R-12 / R-13）

| 项 | 内容 |
|---|---|
| 目标 | 让评审员的结论在**全部 4 种终局**下都有落地可见的痕迹（不再只有"未过且还能改"这一种） |

**P0-4a 修 R-11（高）：最后一轮 FAIL 也要发终审意见。**
- 改动点：`studio_service.go:396` 的条件 `if rRound < maxRounds` 是"要不要建修订子任务"的判据，但**发不发消息**应该是独立决策。
- 做法：在 `anyFailed = true; break`（`:414-418`）之前，插入一次**只发消息、不建任务**的通知。有两种实现：
  - **方案 1（改动最小，推荐）**：新增 `NotifyTask(workerID, sessionID, taskID, text, sourceName)` —— 复用 `publishUserMessage` 的落库 + 下发链路，但**不 `InsertChild`**（因此不触发续改、不影响 `PendingCount` 收敛）。
  - **方案 2**：仍走 `ContinueTask` 建子任务，但把该子任务标记为"终审通知"不再续跑 —— 会污染任务链与 `PendingCount`，**不推荐**。
- 文案：复用 `composeSingleFeedback`，前置一句「已改到第 N 轮仍未通过，本次不再自动续改」。
- ⚠️ 红线核对：这与「调用失败(error) 绝不回灌」不冲突 —— 本分支是**评审员正常产出结论**，属于真实 FAIL，不是基础设施错误。

**P0-4b 修 R-12（中）：PASS 时下发一条"通过"痕迹。**
- 改动点：`studio_service.go:390-393` 的 `reviewerPassed = true; break` 分支。
- 做法：经 P0-1 的 `REVIEW_DONE` 事件通道下发一条评审员级「✅ XXX 已通过」气泡；**不落 messages 表**（避免污染 worker 对话上下文）。
- 若要求持久化，可改走 P0-4a 的 `NotifyTask` + `source='reviewer'`，但会进入 worker 上下文，需权衡。

**P0-4c 修 R-13（中）：放开 FINDINGS 截断 + 原文可达。**
- ① `default_reviewer_agent.go:459-461` 的 `findings[:3]` 放宽为可配（建议默认 5，上限 10）；`studio_service.go:482` 的 `i < 3` 同步。
- ② `result.Content`（模型全文）补落：`ReviewerDecision` 增列 `content`（或复用 `reviewer_messages` 已有的 assistant 消息），使 `/reviewer-runs/:runId` 明细能展示完整 VERDICT 块，并支持聊天区「查看完整评审意见」展开。

| 涉及文件 | `studio/impl/studio_service.go`（:390-418, :472-489）、`chat/chat_session_manager.go`（新增 `NotifyTask`）、`reviewer/impl/default_reviewer_agent.go`（:459-461）、`reviewer/model/reviewer.go`、`reviewer/dao/reviewer_dao.go` |
|---|---|
| 验收 | e2e（`run_review_verdict_visibility.sh`，新增）：① `maxRevisions=2` + 恒 FAIL 脚本 → 断言聊天区出现**第 2 轮**（最后一轮）的意见气泡，且**未**再触发续改；② 恒 PASS 脚本 → 断言出现「已通过」痕迹；③ FINDINGS 5 条 → 断言回灌 ≥5 条 |

### P1 —— 修渲染缺陷 + 评审过程 SSE 化（预计 3-5 天）

#### P1-1 修复重连重复渲染（R-1 / R-2）★最高优先级

**方案 A（推荐，改动小，语义清晰）**：给事件打 `taskId`，重放按 task 对齐。

1. `agentsvc.AgentEvent` 增加 `TaskID string` 字段；`busListenerAdapter`（`chat_session_manager.go:363+`）在 publish 时填入当前 `task.ID`；`publishUserMessage` 已带 `taskId`（在 data 里），统一提到事件层。
2. `consumeStream` 的 `history` 帧（`chat_handler.go:96-98`）额外回传 `lastTaskId`（历史里最后一条消息所属 task）。
3. `SessionOutputBus` 新增 `SubscribeAndReplayFrom(workerID, sid, afterTaskID, sub)`：只重放**严格晚于 `afterTaskID`** 的事件。
4. `historyForReconnect` 的截断基准保持不变（截到最后一条 user），但由于重放被 task 对齐，主任务 delta 与已落库的 `user_msg` 帧不会再被重放。

**方案 B（更彻底）**：缓冲按 task 分段存 `map[taskID][]AgentEvent`，`EndProducing` / 新 task 开始时按段清理；`maxBuffer` 从"全局 2000"改为"保留当前 task + 上一个 task"。

> 选型建议：先做 A（能精确修掉重复），B 作为后续清理。两者可叠加。

**验收 e2e（新增 `e2e/run_review_switch_render.sh`）**：
```
场景：2 个评审员、假模型脚本 F1P（首轮 FAIL → 次轮 PASS）
步骤：提交 → 等主任务 done → 等评审反馈气泡出现（第 1 轮 FAIL）
     → 切到 worker B → 切回 worker A
断言：① 聊天区「主任务回复」气泡出现次数 == 1
     ② 「评审员反馈」气泡出现次数 == 1
     ③ 修订输出仍在流式推进（busy=true）
```

#### P1-2 评审过程 SSE 化 + 逐轮落库（修 R-8 根因）

| 项 | 内容 |
|---|---|
| 目标 | 评审员"提出的问题"真正实时可见；评审中途崩溃/重启不丢过程 |
| 改动 | ① `DefaultReviewerAgent.Review` 的每轮 `client.Chat` 之后**立即**把 assistant / tool 消息落库（把 `default_reviewer_run_service.go:171-177` 的批量落库改为 agent 内部逐条 Append，或在 `ReviewerContext` 里注入一个 `onMessage func(*ReviewerMessage)` 回调） |
| | ② 若模型客户端支持流式（`ChatStream`），改为流式并在每轮结束 publish `review_delta`；不支持则退化为「每轮结束 publish 一条 `review_round{round, content}`」（每轮粒度已足够解决黑盒问题） |
| | ③ 前端新增"评审过程"折叠气泡，默认折叠，点开看评审员的逐轮思考与工具调用 |
| 涉及文件 | `reviewer/impl/default_reviewer_agent.go`、`reviewer/impl/default_reviewer_run_service.go`、`reviewer/services/reviewer.go`（`ReviewerContext` 加回调）、`agent/services/agent_event.go`、`web/static/app.js` |

#### P1-3 评审可取消 + 独立超时（R-5 / R-6）

| 项 | 内容 |
|---|---|
| 目标 | 停止能停住评审；端点挂起不会无限拖长 |
| 改动 | ① `default_reviewer_agent.go:73` 的取消探针由 `func() bool { return false }` 改为接真实的 `cancels.Cancelled(workerID, sid)`（需把 `owner.Cancels()` 透传进 `ReviewerRunService` → `ReviewerContext`） |
| | ② `client.Chat` 加评审级独立超时（建议默认 120s，可经 config 覆盖），超时按"评审调用失败"处理（走现有 `Decision:"error"` 红线分支，**不回灌 worker**） |
| | ③ `maxRounds`（`:76`，当前 8）与 `maxRevisions`（默认 3）保持一致语义，避免评审员内部空转拖长 |
| **✅ 已落地（2026-08-31）** | 取消探针接真实 `CancelRegistry`（经 `web.Create` 后 `SetCancels` 注入，与 `WorkerHandler` 共用同一实例）；独立超时 `reviewer.timeoutMs=120000` 覆盖 `model.TimeoutMs`，与 worker 解耦；`maxRounds` 改用独立 `reviewer.maxLoopRounds=8`（不再复用 worker 的 300，根治空转）；`client.Chat` 返回前/后双重取消检查（单轮评审也能中止）；`case "cancel"` 放弃周期（复用 errored 终态，不回灌 worker）。 |
| **细化修复（同轮）** | 取消/调用失败路径原只 `Update(Status)`、**不落 `modelConfigJSON`**，导致被取消的 run 配置恒空（前端/调试看不到）。新增 `persistRunMeta` 在 cancel/error 分支落带评审级超时覆盖的 effective 配置（`ReviewerRunService` 注入 `config` 读取 `ReviewerTimeoutMs()`）。 |
| **验证** | `bash e2e/run_review_cancel_live.sh` → `REVIEW_CANCEL_OK 5 PASS/0 FAIL`（S1 中点停止 / S2 run=cancelled / S3 decision=cancel / S4 modelConfig.timeoutMs=120000 / S5 无 console 错误）；回归 `run_review_process_live.sh` → `REVIEW_PROCESS_OK 5/5`（P1-3 无回归）；`go build ./...` + reviewer/config/studio/chat/web 单测全 ok。 |

#### P1-4 评审调度从 drain goroutine 剥离（修 R-0 根因）★架构级

| 项 | 内容 |
|---|---|
| 目标 | 评审不再占用任务调度槽，彻底消除"评审拖住其它员工提交" |
| 改动 | 把 `postDrain` 里的**同步** `taskDoneCb` 改为「抽取 `runReviewChain` → 交给独立评审工作池 `reviewPool`（自身容量，与 worker 调度 sem 隔离）→ drain goroutine 立即返回、其 `defer` 释放 worker 调度槽 sem」 |
| **【关键修正·实测】** | 文档初稿「drain 立即 `EndProducing` 并释放槽」**不可行**：`SessionOutputBus.Publish` 仅在 producing 窗口内广播（窗口外直接丢弃，`session_output_bus.go:190`），且 `StartProducing` 单飞互斥。若提前 EndProducing，评审池发的 `review_start`/`review_done` 与 `ContinueTask` 派发的 reviewer 子任务会因「窗口外 Publish 丢弃 / 新 drain `StartProducing` 返回 false 直接 bail」而**全部丢失渲染**。故实际实现是：**drain 释放 sem 槽，但 producing 窗口由评审池 goroutine 持有**（drain 的 `StartProducing` 已开窗口，评审池只 `EndProducing`），评审链（含 reviewer 子任务续改）在池内窗口内跑完——渲染与原同步路径**完全等价**，唯一区别是评审 LLM 阻塞期间不再占 worker 调度槽（R-0 部分修复）。 |
| 联动改动 | ① DONE hold 语义：因 rendering 等价保留，前端仍靠"DONE 末次统一下发"保持 busy，无需改（P0-1/P0-3 已就位）。② 评审续改 `ContinueTask`：仍在 `runReviewChain` 内同步消费 reviewer 子任务（窗口已开，无 StartProducing 冲突），`dispatching==true` 不变式**未变**（评审仍在"同一段 agent loop"内、只是换了执行 goroutine）。③ 独立池 `reviewPool.Wait()` 接入 `Shutdown` 优雅关闭，避免截断评审链。 |
| 风险 | 已收敛为低：默认关、ON 路径渲染等价实测通过。彻底 R-0（reviewer 子任务也脱离 worker 窗口）需另做「评审生命周期独立通道」重构，留待下一阶段。 |
| 依赖 | P0-1 / P0-3 / P1-1 已完成（前置满足）。 |
| **✅ 已落地（安全骨架，2026-08-31）** | config 加 `ReviewAsync()`（默认 false，接口+aimgmt+merged+`ai-default-specs.properties`）；`ChatSessionManager` 加 `reviewAsync` 字段 + 独立 `reviewPool`（有界 goroutine 池）+ `SetReviewAsync`；`postDrain` 拆门控 + `runReviewChain`；`worker_handler.go` 加 `SetReviewAsync` 转发；`main.go` 按 `config.ReviewAsync()` 注入。 |
| **验证** | 默认 OFF（同步）：`run_review_process_live.sh` + `run_review_cancel_live.sh` 均 5/5（回归不变）。ON（`review.async=true`，新增 `run_review_process_async.sh`/`run_review_cancel_async.sh` 在 rootDir 预置 config.properties）：process 5/5 + cancel 5/5（异步剥离后评审闭环/实时气泡/取消信号跨池边界均等价生效）。`go build ./...` + chat/config 单测全 ok。开关默认关，生产行为零变化。 |

#### P1-5 `reviewProgress` 持久化 + 滞留周期收尾（R-7）

| 项 | 内容 |
|---|---|
| 改动 | ① `studio_review_cycles` 增列 `reviewer_idx` / `reviewer_round` / `updated_at`（v20 幂等迁移，沿用 `ensureColumn` 范式；注意修正了 v19 误用 `review_cycles` 表名的历史 bug——真表为 `studio_review_cycles`，旧写法在每次启动都报 `no such table` 的 ERROR 且 v19 周期归属回填实际从未执行）。`studio_service.go` 的 `sync.Map` 降级为热缓存，`persistStage()` 在每次进度变更同步落 DB（`reviewer_idx`/`reviewer_round`），`runReviewCycle` 内存未命中时从 DB（`cycle.ReviewerIdx/ReviewerRound`）恢复续跑。 |
| | ② 启动时 `reapStaleCycles()` 扫描"超过 30 分钟仍为 `reviewing`/`revising` 且 `updated_at` 过期"的周期 → 置 `errored` 终态并补一条 `__system__` 裁决说明原因，避免面板永远转圈。滞留周期无法透明跨进程续跑（在飞 LLM 调用随进程消失），交由人在面板手动重审。 |
| **验证** | ✅ 已落地。确定性 Go 集成测试（真机临时库 + 真实迁移）：`TestStudioReviewCycle_StaleReap_Errored`（滞留周期被置 errored + 补系统裁决）、`TestStudioReviewCycle_StagePersistAndRecover`（首轮 FAIL 后 `reviewer_round` 落 DB；清空内存模拟重启后续跑从 DB 恢复的 round2 继续、该评审员第 2 轮 PASS → 整周期 approved，且未重置到 round1 重复 FAIL）均 PASS。`go build ./...` + studio/dao 单测全 ok。回归 `run_review_process_live.sh` + `run_review_cancel_live.sh` 均 5/5（评审流新增 `persistStage`/`updated_at` 写入零回归）。全量二进制重建（`mowen-go-test.exe`/`bin/server_real.exe`）+ `grep -a` 确认 `reviewer_idx`/`updated_at` 已嵌入。文档原「新增重启续跑用例」由上述 Go 集成测试承担（比 Playwright 重启 e2e 更确定，且不改前端）。 |

### P2 —— 架构演进

1. **SQLite 读写分离**：WAL + 读连接池（N）+ 单写连接，替换当前 `SetMaxOpenConns(1)`。这是所有 DB 排队类问题（含 R-10）的根治手段。
2. **状态流事件化**：`/status-stream` 的 700ms 全量轮询（`status_stream_handler.go:54`）改为总线广播驱动，去掉 `2N+1` 次查询/700ms 的心跳负载（R-10）。
3. **统一会话运行态机**：后端维护 `idle / running / reviewing / revising / error` 单一真相源并下发，前端**删除** `S.pending + status-stream + loadSessionTasks` 三源猜测逻辑（R-4）。可与 P1-4 合并设计。
4. **评审并行化**（待产品确认）：同层评审员并发跑 + gate 汇总，替代现行串行阶段式。与需求 11.3「串行阶段式」语义直接冲突，需先确认需求。

---

## 六、建议的实施顺序

```
第一批（P0，1.5 天，可独立上线）
  P0-3 busy 语义修正  ──┐
  P0-1 评审生命周期事件 ─┤
  P0-2 面板/任务列表轮询 ─┼─→ 跑 9 套现有 e2e 全绿
  P0-4a 最后一轮 FAIL 终审意见（R-11，最高价值）──┤
  P0-4b PASS 痕迹 + P0-4c 放开截断 ──────────────┘

第二批（P1 修复，2 天）
  P1-1 重连重复渲染（方案 A） ──→ 新增 run_review_switch_render.sh
  P1-5 进度持久化 + 滞留收尾 ──→ 新增重启续跑用例

第三批（P1 增强，2-3 天）
  P1-2 评审过程 SSE 化 + 逐轮落库
  P1-3 评审可取消 + 独立超时 ──→ 新增"评审中点停止"用例

第四批（P1 架构，需开关保护）
  P1-4 评审调度剥离 ──→ 开关默认关，全套 e2e 双跑（开/关）后默认打开
```

---

## 七、关键代码坐标索引

| 关注点 | 位置 |
|---|---|
| 评审员主循环（非流式、无总线） | `src/internal/reviewer/impl/default_reviewer_agent.go:41, 73, 76, 97` |
| 评审消息**跑完后**批量落库 | `src/internal/reviewer/impl/default_reviewer_run_service.go:131, 148, 171-177, 187` |
| drain / postDrain（DONE hold、迭代收敛） | `src/internal/chat/chat_session_manager.go:141, 148, 173, 186, 224, 236` |
| runOne（任务先 done 再评审） | `src/internal/chat/chat_session_manager.go:252, 272, 316, 322` |
| `user_msg` 帧构造（source=reviewer） | `src/internal/chat/chat_session_manager.go:336-359` |
| ContinueTask（子任务 + 不重取槽） | `src/internal/chat/chat_session_manager.go:459, 466, 474-479` |
| **调度槽同步抢占**（卡点） | `src/internal/chat/chat_session_manager.go:119-121`；容量 `src/internal/web/handler/worker_handler.go:74` |
| 生产窗口 / 缓冲 / 重放 | `src/internal/chat/session_output_bus.go:11, 131, 145, 167-171, 202` |
| 消费端 SSE（reset + history + 重放） | `src/internal/web/handler/chat_handler.go:86-116` |
| **重连历史截断**（重复渲染源） | `src/internal/web/handler/worker_handler.go:405-425` |
| 状态流（700ms 轮询 / busy 判定） | `src/internal/web/handler/status_stream_handler.go:54, 90-91, 121` |
| 事件名全表（无评审事件） | `src/internal/agent/services/agent_event.go:44-69` |
| 串行阶段式评审 / 内存进度 | `src/internal/studio/impl/studio_service.go:60-62, 273, 347, 356, 396-412` |
| SQLite 单连接 / busy_timeout | `src/internal/dao/impl/datasource.go:44, 49` |
| 前端：切换 worker | `src/internal/web/static/app.js:1393-1458` |
| 前端：三源 busy 猜测 | `src/internal/web/static/app.js:2197-2245` |
| 前端：reset/history/delta 分发 | `src/internal/web/static/app.js:3630-3697` |
| 前端：评审反馈气泡渲染 + 去重 | `src/internal/web/static/app.js:3768, 3774+` |
| 前端：委员会面板加载 / 唯一轮询 | `src/internal/web/static/app.js:7116, 7970` |
| 前端：任务列表（无轮询） | `src/internal/web/static/app.js:4333, 4375` |

---

## 八、遗留确认项

- R-1（切回重复渲染）为**静态链路推导**结论，尚未在真机 e2e 复现。建议按 P1-1 的验收用例先写一个**复现用例**（先红后绿），避免改完无法证明有效。
- P1-4（评审调度剥离）与现行「DONE hold 到链末」机制强耦合，若采纳需同步修订 `docs/requirements.md` §八 相关条目。
- P2-4（评审并行化）与需求 11.3「串行阶段式」冲突，需产品确认后再排期。

---

## 九、修复记录（2026-08-31）：评审反馈「刷新后才出现」

**现象**：评审员 FAIL 后回灌给员工的「精简版反馈」（`user_msg` 帧，渲染成「评审员 XXX」气泡），有时不会立即出现在前端，必须**刷新页面**后才出现。

**根因（连接假死）**：内容流 `/chat/stream` 用 fetch SSE（`app.js` `openTail`/`pump`），**无断线自动重连、无心跳探活**；而评审阶段是静默的——评审员 `Review()` 直接 `client.Chat`（非流式、不接总线），整段评审期间服务端只发每 5s 一条 `:keepalive` 注释（`chat_handler.go` `awaitTailEnd`，`keep=5s`）。若连接在静默窗口内「假死」（标签页后台节流 / 网络抖动导致 `reader.read()` 挂起且无错误），评审结束后下发的 `user_msg` 帧被漏收；只有刷新重开连接走 `consumeStream` 的 `reset+history`（或 `DONE+history`）从 DB 重建才出现气泡。这正是「刷新后才出来」。

**结论可见性口径（保持不变）**：精简版反馈逻辑本身不动——仅 FAIL 且未达 `maxRevisions` 上限的终局回灌并渲染，PASS / 最后一轮 FAIL / error 三终局静默。本次只修"渲染时机"，不改文案形态。

**修复（前端两处）**：
1. **连接假死看门狗**（`app.js`）：`pump` 每收到任意分块（含 keepalive 注释）即刷新 `S._tailLastChunk`；新增 `setInterval` 看门狗，仅当 `S.tail` 活跃且 `S.busy`（producing）且 >`TAIL_WATCHDOG_MS`(20s, >4×5s) 无分块时，自动 `abortTail()` + `resumeStream()` 重连。重连后 `reset+history`（DB 权威源，runOne 落库后才发帧）即把漏掉的评审气泡补出。`openTail` 每次新连接亦续期时间戳，避免首帧前误判。
2. **评审气泡兜底去重**（`app.js` `onUserMsgFrame`）：看门狗重连后 `reset+history` 已从 DB 重建含本评审气泡，缓冲重放会再发一次 `user_msg`；新增「同源(sourceName)+同内容」去重表 `_renderedReviewerContent`（与既有 `taskId` 去重互补；DB 历史无 `task_id` 列，故用内容兜底），`renderHistory` 重建时一并清空，避免重复气泡。

**后端**：经评估 `reset+history` 已从 DB 重建为权威源，`AgentEvent.TaskID` 对齐重放机制属多余，未采纳（未留半成品代码）。

**验证（确定性 e2e：`e2e/verify_review_feedback_live.js` + `run_review_feedback_live.sh`）**：用本地「假死代理」在测试前 15s 把消费者 `/chat/stream` 握成「只发一条注释后静默」，并令评审员首轮调用延时 30s（静默窗口 > 看门狗 20s），逼看门狗在评审进行中重连。断言全过：
- L1 不刷新页面即出现「评审员」气泡；
- L2 提交后 ~30s 出现（实时帧，非只能刷新才出）；
- L2b 看门狗已重连到真实服务；
- L3 气泡仅渲染一次（去重守卫生效，**无重复**）；
- L4 气泡文本与 API 取到的真实反馈一致。
回归：`run_feedback_text.sh` 10/10 通过（文案形态/气泡渲染未被去重改动破坏）。
