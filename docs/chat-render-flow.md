# mowen-go-v · Chat 渲染流程深度分析

> **文档定位**：从「用户在输入框敲下回车」到「聊天区出现最后一个字」，完整拆解 mowen-go-v 的 chat 渲染链路。覆盖 HTTP 路由、任务调度、Agent 执行、事件总线、SSE 编码、前端分帧、DOM 渲染、断线重连、持久化对账十个阶段。
>
> **代码基线**：`D:\dev\gencode\workspace\agent\grok\mowen-go-v`（Go 1.23 + go:embed + SQLite + 零依赖原生前端）  
> **生成时间**：2026-09-11  
> **核心源文件**：
>
> | 文件                                          | 规模               | 角色                         |
> | ------------------------------------------- | ---------------- | -------------------------- |
> | `src/internal/web/static/split/app.js/*`    | 13436 行 / 16 片 | 前端全部逻辑（状态、SSE、渲染）          |
> | `src/internal/web/static/split/index.html/*`| 1290 行 / 4 片   | DOM 骨架 + 模态框               |
> | `src/internal/web/static/split/style.css/*` | 5327 行 / 7 片   | 样式                         |
> | `src/internal/web/static/split/agentloop.js/*` | 2380 行 / 5 片 | agent loop 画布（**不参与**聊天渲染） |
> | `src/internal/web/webstatic/webstatic.go`   | —                | 分片拼接层：按文件名序拼成浏览器看到的那一份  |
> | `src/internal/chat/session_output_bus.go`   | —                | 事件总线（重放/多订阅）               |
> | `src/internal/chat/chat_session_manager.go` | —                | 任务调度器（生产/消费）               |
> | `src/internal/web/handler/chat_handler.go`  | —                | SSE 端点（produce/consume）    |
> | `src/internal/agent/impl/default_agent*.go` | —                | 内置 Agent 主循环（按职责分 6 个文件）   |
>
> **前端物理布局**：四个前端文件已不再有「整体文件」，只以分片形式存在于
> `static/split/<目标名>/<NN-职责>`，由 `webstatic.Read` 按文件名序拼接后下发——浏览器、
> 契约测试拿到的都是同一份拼接结果，URL 仍是 `/app.js?v=…`。因此**改样式/改逻辑要去分片目录里找**，
> 往 `static/` 放回同名整体文件不会生效（`repo_size_fence_test.go` 会把这种「双份」直接测红）。
> 改了 `static/` 任何一处都要 `go build -o ../server.exe ./cmd/server` 重嵌再重启进程。

---

## 目录

1. [一句话总览](#1-一句话总览)
2. [全局链路图](#2-全局链路图)
3. [组件职责清单](#3-组件职责清单)
4. [阶段一 · 发送：从输入框到入队](#4-阶段一--发送从输入框到入队)
5. [阶段二 · 调度：任务队列与生产窗口](#5-阶段二--调度任务队列与生产窗口)
6. [阶段三 · 执行：Agent 主循环与工具](#6-阶段三--执行agent-主循环与工具)
7. [阶段四 · 事件全集（核心速查表）](#7-阶段四--事件全集核心速查表)
8. [阶段五 · 总线：缓冲、广播与重放](#8-阶段五--总线缓冲广播与重放)
9. [阶段六 · SSE 编码：事件 → 帧](#9-阶段六--sse-编码事件--帧)
10. [阶段七 · 前端接收：手动分帧与分派](#10-阶段七--前端接收手动分帧与分派)
11. [阶段八 · DOM 渲染：气泡的一生](#11-阶段八--dom-渲染气泡的一生)
12. [阶段九 · 收口：DONE 帧与历史对账](#12-阶段九--收口done-帧与历史对账)
13. [断线重连机制](#13-断线重连机制)
14. [停止与取消](#14-停止与取消)
15. [持久化模型](#15-持久化模型)
16. [三条输出通道的边界](#16-三条输出通道的边界)
17. [状态机全景](#17-状态机全景)
18. [不变量与红线清单](#18-不变量与红线清单)
19. [性能与已知隐患](#19-性能与已知隐患)
20. [改进建议（按优先级）](#20-改进建议按优先级)
21. [附录 A：事件速查卡](#附录-a事件速查卡)
22. [附录 B：配置项](#附录-b配置项)

---

## 1. 一句话总览

```
POST /chat/stream（生产） → 写 tasks 表入队 → 调度器 drain/runOne 开 producing 窗口
→ WorkerHandler.RunChat → Agent 主循环 → 流式 AgentEvent（delta/tool_start/...）
→ busListenerAdapter 打 TaskID → SessionOutputBus.Publish（缓冲 + 广播）
→ SSE.Send 编码成帧 → 前端 fetch+ReadableStream 手动分帧 → dispatch → DOM 渲染
→ DONE 帧携带 messages 表重建的 history → renderHistory 权威对账
```

**三个关键设计决策**（理解全篇的前提）：

| 决策                            | 内容                                                                                    | 动机                                            |
| ----------------------------- | ------------------------------------------------------------------------------------- | --------------------------------------------- |
| **生产/消费分离**                   | 同一个 `POST /chat/stream` 端点，请求体**带 `message`** 走生产者（入队即返回 200），**不带** 走消费者（开 SSE 订阅续看） | 解耦「提交」与「观看」，支持刷新页面/多标签页同时观看同一次生成              |
| **内容流用 fetch 而非 EventSource** | `fetch + ReadableStream` 手动按 `\n\n` 分帧                                                | EventSource 无法 POST、无法带 body；代价是失去内建重连，需自建看门狗 |
| **事件不直接写 SSE，先过总线**           | Agent → `SessionOutputBus` → SSE                                                      | 支持多订阅者、断线重放、按 `(worker, session)` 硬隔离防错流      |

---


## 2. 全局链路图

```mermaid
sequenceDiagram
    autonumber
    participant U as 用户
    participant FE as 前端 app.js
    participant CH as ChatHandler
    participant SM as ChatSessionManager
    participant RC as RunChat / DefaultAgent
    participant BUS as SessionOutputBus
    participant DB as SQLite

    U->>FE: 点击 #btnSend
    FE->>FE: renderUserMessageLocal() 本地乐观渲染
    FE->>CH: POST /chat/stream {message}（生产者）
    CH->>SM: Submit(worker, req)
    SM->>DB: INSERT tasks (status=pending)
    CH-->>FE: 200 {queued:true, sessionId, busy}
    FE->>CH: POST /chat/stream {sessionId}（消费者，Accept: text/event-stream）
    CH->>BUS: SubscribeAndReplayFrom(worker, sid)
    CH-->>FE: 200 + Content-Type: text/event-stream

    SM->>SM: drain(): ClaimOldest → status=running
    SM->>BUS: StartProducing（开启生产窗口）
    SM->>RC: runOne → RunChat(req, busListenerAdapter)
    RC->>DB: AppendUserMessage（用户消息落库，幂等）
    RC->>RC: 多轮 for round: 调模型 / 执行工具
    RC->>BUS: OnEvent(delta / tool_start / tool_end / round / ...)
    BUS-->>CH: 广播给所有订阅者
    CH-->>FE: event: delta \n data: {"text":"..."} \n\n
    FE->>FE: pump → handleFrame → dispatch → onDelta → bubble 更新

    RC->>DB: AppendAssistant / AppendTool（边跑边落库）
    RC->>BUS: OnEvent(DONE) → hold（标记 finalized，不下发）
    SM->>SM: runReviewChain（评审链，可选）
    SM->>BUS: Publish(DONE) 唯一一次（末次 flush :368 → flushHeldDone :385）
    SM->>BUS: EndProducing（:370，必须在 flush 之后）
    CH-->>FE: event: done {..., history:[...]}
    FE->>FE: onDone → finishLive → renderHistory(history) 权威对账
```

**关键时序约束**：消费者连接必须在生产者**提交成功之后**建立（`submitStreaming()` `app.js:3507`，注释在 `app.js:3512`）。早期实现先建消费连接再提交，导致消费端查询时任务尚未启动、服务端返回非 SSE，消费端关闭，长任务无实时渲染。这是一个**已经踩过并修复的坑**。

---

## 3. 组件职责清单


### 后端

| 文件                                     | 关键符号                                                                                                                                | 职责                                         |
| -------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------- | ------------------------------------------ |
| `web/handler/chat_handler.go`          | `chatStream` (`:82`)、`consumeStream` (`:94`)、`awaitTailEnd` (`:136`)、`produceStream` (`:163`)、`emit` (`:244`)                       | SSE 端点；生产/消费分支；事件→帧编码；保活与退出条件              |
| `web/services/sse.go`                  | `OpenSse` (`:55`)、`StartPump` (`:90`)、`StopPump` (`:107`)、`pumpLoop` (`:144`)、`route` (`:185`)、`Send` (`:223`)、`Comment` (`:245`) | SSE 头部、帧写出泵（有界队列 + 丢最旧）、broken 标记              |
| `chat/chat_session_manager.go`         | `Submit` (`:193`)、`dispatch` (`:225`)、`drain` (`:249`)、`runOne` (`:455`)、`busListenerAdapter` (`:590`)、`postDrain` (`:278`)         | 任务调度、并发控制、评审链、DONE 收口                      |
| `chat/session_output_bus.go`           | `Publish` (`:186`)、`SubscribeAndReplayFrom` (`:256`)、`StartProducing`/`EndProducing`、`MarkTaskFinalized` (`:284`)                   | 按 `(worker,session)` 隔离的发布订阅 + 环形缓冲 + 重放去重 |
| `chat/cancel_registry.go`              | `MarkRunning`/`Cancel`/`Cancelled`                                                                                                  | 停止信号登记（worker / session 两维度）               |
| `web/handler/worker_handler.go`        | `RunChat` (`:182`)                                                                                                                  | **聊天主链路唯一分发点**：loop 引擎 or 内置 agent         |
| `agent/impl/default_agent.go`          | `Run` (`:68`)、`runAgentLoop` (`:227`)、`runRound` (`:332`)、`processResponse` (`:390`)、`handleToolCalls` (`:476`)、`execTool` (`:812`) | 内置多轮主循环、护栏检测、事件产出                          |
| `agent/services/agent_event.go`        | 事件名常量 (`:47-82`)、`AgentEvent{Name, TaskID, Data}`                                                                                   | 事件契约定义                                     |
| `web/handler/status_stream_handler.go` | `stream`、`pushDataEvent` (`:130`)                                                                                                   | **独立**的全局状态 SSE（非聊天流）                      |


### 前端（`app.js`）

| 函数                       | 行号          | 职责                                                             |
| ------------------------ | ----------- | -------------------------------------------------------------- |
| `send()`                 | 3320        | 入口：校验、清空输入、本地渲染用户气泡、构造 payload                                 |
| `submitSync()`           | 3474        | 非流式提交（`POST /chat`，一次性返回 history）                              |
| `submitStreaming()`      | 3507        | 流式提交：先 POST 触发任务，再 `ensureTail()` 订阅                           |
| `openTail()`             | 2454        | 建立消费流：`fetch + Accept: text/event-stream`，取 `body.getReader()` |
| `pump(reader)`           | 3836        | 流式读取 + `TextDecoder(stream:true)` + 按 `\n\n` 分帧                |
| `handleFrame(frame)`     | 3861        | 解析 `event:` / `data:` 行，JSON.parse，容错后 dispatch                |
| `dispatch(name, data)`   | 3934        | 一级路由（8 个 case）                                                 |
| `onEventFrame(data)`     | 4060        | 二级路由（`data.event`，15 个分支）                                      |
| `newLive()`              | 3881        | 创建流式气泡容器（含推理折叠行 + bubble）                                      |
| `onDelta()`              | 3976        | 正文增量：累加 + 快路径/慢路径渲染                                            |
| `onReasoning()`          | 3991        | 推理增量 + 折叠行摘要更新                                                 |
| `renderMessage(m)`       | 2658        | 历史/落库消息统一构造器                                                   |
| `renderHistory(list)`    | 2612        | DocumentFragment 离屏构建 → 一次性替换 `#chatBody`                      |
| `finishLive(d)`          | 4455        | DONE 收口：history 重渲染 + 错误重建 + 清理 live                           |
| `md(text)` / `inline(s)` | 3019 / 3128 | 自研 Markdown 解析器                                                |
| `esc(s)`                 | 45          | XSS 转义（仅 `& < >`）                                              |
| `ChatScroll`             | 3186        | 用户锁定式自动滚动                                                      |
| `startTailWatchdog()`    | 2272        | 5s 轮询，20s 无分块判定假死 → 自动重连                                       |
| `tryAutoReconnect()`     | 2288        | 断流重试（上限 5 次）                                                   |
| `ensureStatusStream()`   | 2315        | **状态流** EventSource（与内容流独立）                                    |

---

## 4. 阶段一 · 发送：从输入框到入队


### 4.1 前端 `send()` — `app.js:4526`

**忙时不再往后端发（2026-09-22 本地待发队列取代服务端排队）**：判断只看本页 `S.busy`，忙就入本地队列、一个请求都不发。

```js
// app.js:4540-4543
if (S.busy) { enqueueChatQueue(text, atts); return; }   // 只落 localStorage，不发 HTTP
deliver(text, atts);                                     // 空闲：乐观渲染 + 按流式偏好投递
```

| 场景 | 本地渲染？ | 用户气泡何时出现 |
|---|---|---|
| 空闲 + 流式 | ✅ 立即（`renderUserMessageLocal`） | 点击发送的瞬间（乐观渲染） |
| 空闲 + 同步 | ✅ 立即 | 同上（同步请求阻塞到完成才返回，不先画就没有即时反馈） |
| **忙（任意偏好）** | ❌ 先不画 | 上一条结束 → `flushChatQueue` 推该条时由 `deliver` 画；队列行在**投递前**就已摘掉 |

**为什么要分流**：忙时本地渲染会把用户气泡插进「正在流式输出的助手回复」中间，打断本轮归属。旧做法是把这条判断交给后端（`deferToServer` + 服务端 `user_msg` 帧补渲染，`isChatIdle()` 判定），代价是用户点完发送就再也撤不回这条消息；现在换成输入框上方的待发队列，期间可编辑、删除、点「插话」塞进正在跑的这一轮。

其余要点：

1. **乐观渲染（空闲路径）**：用户气泡在请求发出前就进 DOM（`renderUserMessageLocal`），不等服务端回包。后续服务端下发的 `user_msg` 帧按 taskId 幂等去重（提交体构造见 `app.js:4472` 的 `buildPayload`，帧分发见 `:5350`），不会重复。
2. **附件双通道**：图片 → `payload.images`（走视觉模型多模态）；其它文件 → `payload.attachments`（文本类带 `content`，由后端注入用户正文）。
3. **流式偏好分流**：`getWorkerStreamPref(workerId)` 按 worker 决定同步/流式。同步路径 `submitSync` 一次 HTTP 拿全量 `history`；流式路径走 SSE。
4. **队列的持久化与降级**：写 `localStorage['mowen.chatQueue']`（按 `worker|sessionId` 分键，切员工/会话不串台）；写失败退回本次会话内存表并 toast 提示，**绝不吞掉用户的话**。

### 4.2 按钮二合一 send ↔ stop

`#btnSend`（`index.html:174`）由 `refreshComposerButtons()`（`app.js:2239`）统一控制：

```js
// app.js:2247
btn.classList.toggle('stop-mode', stopMode);   // stopMode = S.busy && !hasText
```

点击处理（`app.js:6084`）：`S.busy && 无文本` → `stopChat()`（红=停止）；否则 → `send()`（绿=发送）。

### 4.3 后端 `produceStream` — `chat_handler.go:153`

```go
func (h *ChatHandler) produceStream(c *services.Ctx, w *daosvc.Worker) {
    req := h.owner.buildRequest(c, w, true)
    runSid := req.SessionID()
    busyAtSubmit := h.owner.bus.IsProducing(w.ID, runSid)
    result, taskID := h.owner.dispatcher.Submit(w, req)   // :157 返回 (队列状态, 新任务id)
    if result == chat.SubmitFull {
        c.Fail(409, "QUEUE_FULL", "会话排队过多，请稍后再发"); return
    }
    if busyAtSubmit {   // 排队语义：下发提示，不取消在飞流
        notice := jsonx.NewObject()
        notice.Put("text", "已收到你的信息，当前有任务正在执行，结束后会立即处理你的提交。")  // :167
        notice.Put("noticeId", "queued:"+taskID)  // :169 客户端按 data-notice-id 去重
        notice.Put("taskId", taskID)               // :173
        notice.Put("keepLive", true)               // :175 非终态帧：客户端不得清空 S.live
        ev := agentsvc.NewAgentEvent(agentsvc.NOTICE, notice)
        ev.TaskID = taskID                          // :177 finalize 后不再重放
        h.owner.bus.Publish(w.ID, runSid, ev)       // :178
    }
    data := jsonx.NewObject()
    data.Put("queued", true)
    data.Put("sessionId", runSid)
    data.Put("taskId", taskID)
    data.Put("pending", h.owner.dispatcher.PendingCount(w.ID, runSid))
    data.Put("busy", busyAtSubmit)
    c.Ok(data)                                      // :186
}
```

**`busyAtSubmit` 现在的触发面（2026-09-22 之后）**：本页忙时的提交已经被 §4.1 的本地队列短路掉，根本到不了这里。
所以这条分支只服务**同会话的其它客户端**——另一个标签页、刷新后 `S.busy` 还没跟上的页面、或直接打 HTTP 的调用方。
它既没被删也不该被删（跨客户端排队时用户同样需要「稍后会处理你这条」的确认），但钉它的断言必须换触发方式：
`e2e/verify_defer_render.js` 因此在第一条任务仍在产出时，以同一 `sessionId` 从脚本侧直接 POST `/chat/stream`，
再断言页面出现这条 notice（变异：把 `busyAtSubmit` 写死 false → 仅该断言红）；同套件另一条断言则反向钉住
「本地队列那条**不会**产生 notice」。

**排队 `notice` 帧为什么必须带 `taskId` + `noticeId`**：`SubscribeAndReplayFrom`（`session_output_bus.go:258`）只跳过 `e.TaskID != "" && finalized[e.TaskID]` 的事件。若排队 notice 不带 `TaskID`，每次刷新/重连都会被**无条件重放**；而旧版 `appendNotice` 收到 notice 会清空 `S.live`，于是正在流式输出的答案失去落点，被后续 `delta` 另起一个新气泡——**一条回复被切成两半**。现在后端显式打 `TaskID`（`:177`），finalize 后不再重放；前端再按 `noticeId` 去重（`app.js:5823`）并用 `keepLive`（`:5843`）保住 `S.live`。

**生产/消费分支判定**在 `chatStream`（`chat_handler.go:78`）：

```go
text := c.Str("message", "content", "text", "task")
if isBlank(text) { h.consumeStream(c, w) } else { h.produceStream(c, w) }
```

即：**有没有 `message` 字段**决定这个连接是「提交」还是「观看」。

---

## 5. 阶段二 · 调度：任务队列与生产窗口

`ChatSessionManager` 是生产者-消费者调度器。同包按职责分成三份（超过 1,000 行的围栏会拦下单文件膨胀）：
`chat_session_manager.go`（结构与对外入口）、`chat_session_dispatch.go`（归属令牌 / 调度槽 / 生产窗口）、
`chat_session_review.go`（drain 消费 / 评审链 / 收口）。

| 环节                   | 行为                                                                                                                       |
| -------------------- | ------------------------------------------------------------------------------------------------------------------------ |
| `Submit` (`manager:237`)    | 查 `QueueMaxPerSession` 超限 → 返回 `SubmitFull`（前端收 409 `QUEUE_FULL`）；否则 `Tasks().Insert` 落库（`status=pending`）并触发 `dispatch` |
| `dispatch` (`dispatch:71`)  | **非阻塞**取 `sem chan struct{}`（容量 `max(4, NumCPU)`）限**跨 worker**并发（不约束同一 worker 的多会话）；取不到就进滞留队列，绝不挂住调用方 |
| `workerGate` (`manager:265`) | worker 级串行闸门（容量固定 1）：`runOne` 起点 `acquireWorkerGate`（`:279`）+ `defer releaseWorkerGate`（`:282`），保证**同一 worker 全局仅一个 LLM 请求在飞** |
| `drain` (`review:22`)     | `openProducingWindow`（`dispatch:165`）开窗口 → 循环 `ClaimOldest`（`status: pending→running`）→ `runOne`                                            |
| `runOne` (`manager:294`)    | 注入 `busListenerAdapter`、落库用户消息、调 `RunChat`、收尾改状态、跑评审链                                                                    |
| `postDrain` (`review:61`) | 串行跑评审链（`runReviewChain` `:152`），末次 flush 唯一一次 DONE（`flushHeldDone` `:219`）  |

**单飞归属用带主令牌，不用布尔（P0-3）**：`sem` 与单飞标记都不足以约束「一个 worker 同时只有一个 LLM 请求」。`inbox` 以 `(workerID, sessionID)` 为键（`keyOf`），同一 worker 开多个会话就有多个 inbox、多条并发 `drain`，进而并发进入 `runOne`，出现同 worker 两个及以上请求同时打模型（历史复现：3 会话 → 3 并发）。

为此 `runOne` 起点新增 worker 级闸门：`acquireWorkerGate`（`manager:279`）取令牌、`defer releaseWorkerGate`（`:282`）归还；闸门容量固定 1（`workerGate` `:265`，`sync.Map` + `LoadOrStore` 按 workerID 惰性创建并预置一枚令牌）。效果是**同 worker 任务严格串行打模型**，不同 worker 各持独立闸门、跨 worker 并行度不变。闸门在 `runOne` 内最先获取、最后释放（defer LIFO 排在状态收尾之后），避免状态未落库而闸门已放导致的瞬时并发。

会话级的「谁在跑」则从 `dispatching bool` 升级为 `inbox.lease uint64`（`manager:98`，发号器 `m.leaseSeq`）：

- `takeLeaseIfFree`（`dispatch:18`）只在无主（`lease == 0`）时发号，`releaseLease`（`:39`）只有号相符的一方能够交还（CAS 语义）。
- 为什么必须是带主的号而不是布尔：布尔只说得出「有人在跑」，说不清「谁在跑」。任何一条失败路径想复位它，都可能把别人刚接手的在飞轮次抹成「空闲」→ 两条 `drain` 同跑一个会话；不复位又会留下**无人认领的忙**——原注释「此处不得复位（可能另有 drain 在跑）」就是这个两难，代价是会话从此刻起到重启前再也不会消费，后续提交全被挡成「已排队」。
- 因此每一条提前退出的分支都必须显式交还：开窗预算到点（`dispatch:185`）、`m.quit` 触发（`:191`）、`drain` 的 recover 兜底（`dispatch:105`）、评审链收口 `finishReview`（`review:101`）。收口顺序由静态围栏钉住：**先 `EndProducing` 关窗、再 `releaseLease` 交还、最后补看 `PendingCount` 续跑**（`chat_producing_window_test.go:TestFence_FinishReviewClosesWindowBeforeReleasingLease`）——反序会让新提交撞上一个必然失败的 `StartProducing`；漏掉补看则等于吞掉收口途中刚落库的那条消息。

**调度槽满不许挂住提交（`tryAcquire` `dispatch:80` / 滞留队列 `:133`）**：`dispatch` 过去是 `m.sem <- struct{}{}`，槽位被占满时**发起提交的那个 HTTP 请求 goroutine 会一直等**，直到有空位才返回——用户点了发送但界面转圈，任务其实早已落库，重启也不会丢。现在改成非阻塞 `tryAcquire`：拿不到槽位就把 `(key, worker, session, lease)` 记进 FIFO 滞留队列（`starveQueue` + `starveSeen` 按 key 去重）并立刻返回，槽位在 `releaseSlot`（`:115`）里**直接交给**滞留会话（连同它手上那枚归属令牌一起移交），不需要用户再发一条消息去踢。两条口径要记住：

- 滞留期间该会话已被本次调用持有归属令牌，所以它在队列里只占一条，重复提交被去重；同会话的多条任务由那一次 `drain` 顺序消费（`ClaimOldest` 循环）。
- 池满**不是**错误，`Submit` 仍返回 `SubmitOK`。不能改判成 409：消息已经落库了，报「发送失败」会让用户重发，同一句话就被跑了两遍。

**为什么"提交即写库"**：注释在 `chat_session_manager.go` 顶部 —— tasks 表是单一真相源，重启不丢任务、顺序天然正确，`ResumeAll`（`:621`）可把残留 `running` 重置为 `pending` 续跑。滞留队列是内存态，重启后由 `ResumeAll` 从任务表重建。

**生产窗口（producing）语义**：

- `StartProducing` 后 `Publish` 才会写入缓冲并广播；窗口外 `Publish` 直接丢弃。
- `drain` 不能直接抢窗口：`openProducingWindow`（`dispatch:165`）在窗口被别的持有者占着时**带预算地等**（`windowWaitBudget` `:155`），等待必须可被 `m.quit` 打断，且必须先判 `idle == nil`（否则会在已放开的 nil 通道上睡满整个预算）；放弃时必须当场 `releaseLease`。
- DONE 的 flush 在 `runReviewChain` 末次**先于** `EndProducing`（`review:105`）——必须在生产窗口关闭前下发，否则 `Publish` 会被总线丢弃。
- `IsProducingAny()` 被状态流用于补判 busy；读 `sb.producing` 必须持锁（`session_output_bus.go`，静态围栏 `TestFence_ProducingReadsAreLocked`）。

**优雅关闭必须有期限（P1-5）**：`Shutdown`（`manager:638`）原来是无期限的 `m.wg.Wait()` + `reviewPool.Wait()`。在本项目这不是理论问题：默认参数允许几十小时以上的长任务，只要有一条 wedge 路径（窗口永不关闭、评审钩子吊在模型上……），Ctrl-C 就杀不掉进程。现在两段等待**共用同一份预算**（`shutdownWaitBudget` `dispatch:204`，默认 2 分钟）：

- `waitWithin`（`manager:200`）把 `WaitGroup.Wait` 放进独立 goroutine，`select` 超时分支才拿得到控制权；`reviewPool.WaitWithin`（`:192`）同一实现。
- 口径是两条，缺一条就是换了个方向的 bug：**有期限**（卡住的在飞工作不能挂住关闭）+ **期限不是截断**（预算内跑得完的正常收尾必须照跑完）——所以 `chat_shutdown_budget_test.go` 里两条用例方向相反，判定用减法计数 `inFlight`，不能用「进过执行体」的 seq（进入 ≠ 跑完）。
- 超时日志必须点得出卡在哪个会话：`strandedSessions()`（`dispatch:208`）列出仍持有归属令牌的 `worker/session`，否则「关闭超时」是一条无法行动的告警。被放弃的任务留在任务表，由下次启动的 `ResumeAll` 续跑。

---

## 6. 阶段三 · 执行：Agent 主循环与工具

> **执行路径唯一（2026-09-12 重构）**：`DefaultAgent.Run` 及其内置自循环 `runAgentLoop/runRound/processResponse`
> 已**彻底删除**，`agentsvc.Agent` 接口不再有 `Run`。所有对话（含冒烟工具）统一走
> **agentloop 画布引擎**驱动 `LoopSession`。没有可用画布的 worker 由引擎自动 seeds 默认图
> （`ensureRunnableGraph`），不存在"回退内置循环"的第二条路径。

### 6.1 唯一分发点 `RunChat` — `worker_handler.go:206`

```go
func (h *WorkerHandler) RunChat(workerID, sid string, req *agentsvc.AgentRequest,
                                listener agentsvc.AgentListener) *agentsvc.ChatResult {
    if h.loopEngine == nil { return noLoopFallback(listener, sid, "引擎未注入") }  // 明确报错，不再回退
    cancelCh := make(chan struct{})
    go func(){ ticker 200ms; if h.cancels.Cancelled(workerID, sid) { close(cancelCh) } }()
    run, err := h.loopEngine.RunForWorker(workerID, req.UserText, sid, loopsvc.RunOptions{
        CancelCh: cancelCh, Publish: func(e){ listener.OnEvent(e) },
        Images: req.Images, Attachments: req.Attachments,
        UserPersisted: req.UserPersisted,
        Stream: req.Stream,   // 透传流式偏好
        TaskID: req.TaskID,
    })
    // 引擎内部 ensureRunnableGraph 保证画布可用：缺失/关闭/校验不通过 → 自动 seeds 默认图
    ...
}
```

> **红线（来自项目记忆）**：`RunOptions` 加字段必须同时检查 `RunChat` 与 `loop_handler.go` 两处透传——`Stream` 曾漏传导致 SSE 失效。

> **红线（自动建图）**：`ensureRunnableGraph` 必须**先 upsert `agentloop_graphs` 父行、再 seeds 节点/连线**。
> `agentloop_nodes/edges.worker_id` 外键引用 `agentloop_graphs(worker_id)`，顺序颠倒会让
> 「从未建过画布的 worker」直接 `FOREIGN KEY constraint failed` 而无法对话。已由
> `TestEngineAutoSeedsGraphForWorkerWithoutCanvas` 锁住。


### 6.2 画布驱动的执行链（取代原内置主循环）

```
Engine.RunForWorker (loop/services/engine.go)
 └─ ensureRunnableGraph    画布缺失/关闭/校验失败 → 自动 seeds 默认图
 └─ runGraph               按节点逐步驱动
     ├─ model 节点   → LoopSession.ModelStep  发 ROUND → 调模型（流式/非流式）
     ├─ branch 节点  → 有工具调用? tools / 无则 end
     ├─ tools 节点   → LoopSession.ToolStep
     │                  └─ handleToolCalls → execTool
     │                      └─ 发 TOOL_START → Invoke → 落库 → 发 TOOL_END
     └─ end 节点
```

`ModelStep` / `ToolStep` 复用 `default_agent.go` 的 `handleToolCalls`（含禁用工具兜底拦截），
因此事件序列与删除前的内置循环完全一致，前端无需区分。

工具执行与事件产出（`execTool` `:812-830`）：

```go
out.OnEvent(Of(TOOL_START, "id", tc.ID, "name", tc.Name, "args", args))   // :815
r := a.tools.Invoke(tc.Name, args, ctx)                                    // :818
a.memory.AppendTool(sessionID, tc.ID, tc.Name, forModel)                   // :822 落库
out.OnEvent(Of(TOOL_END, "id", tc.ID, "name", tc.Name, "ok", r.Ok,
    "durationMs", r.DurationMs, "output", clip(r.Output, EventOutputLimit))) // :825
```

流式内容经 `agentStreamListener`（`:857-876`）把 `OnContent → Delta`、`OnReasoning → Reasoning`、`OnToolCallDelta → tool_delta` 回发。

**两条执行路径事件一致**：loop 引擎的 `ModelStep`（`loop_session.go:272`）与 `ToolStep`（`:471`）直接复用 `handleToolCalls`，因此无论走画布还是内置循环，产出的事件序列完全相同——前端无需区分。

---


## 7. 阶段四 · 事件全集（核心速查表）

事件名常量定义在 `agent/services/agent_event.go:47-82`，`AgentEvent{Name, TaskID, Data}`（`:13-21`）。`Name` 即 SSE 的 `event:` 字段，**发布后不可改名**。

| 事件名                  | Payload 字段                                                             | 触发时机                                  | 发出位置                                                                       |
| -------------------- | ---------------------------------------------------------------------- | ------------------------------------- | -------------------------------------------------------------------------- |
| `delta`              | `text`                                                                 | 流式正文增量                                | `agent_event.go:41`；`agentStreamListener.OnContent` `default_agent.go:863` |
| `reasoning`          | `text`                                                                 | 思维链增量                                 | `agent_event.go:44`；`OnReasoning` `:869`                                   |
| `tool_start`         | `id, name, args`                                                       | 工具开始执行                                | `execTool` `:815`                                                          |
| `tool_end`           | `id, name, ok, durationMs, output`                                     | 工具执行结束                                | `execTool` `:825`                                                          |
| `tool_delta`         | `index, id, name, arguments`                                           | 工具参数流式增量                              | `OnToolCallDelta` `:874`                                                   |
| `round`              | `round, max`                                                           | 每轮模型调用开始                              | `runRound` `:347`；`loop_session.ModelStep` `:280`                          |
| `notice`             | `text, [detail]`                                                       | 系统提示（重试/达上限/排队）                       | `notice()` `:967`；`chat_handler.go:165-178`                                    |
| `done`               | `ChatResult` 全字段 + `history`                                           | 一轮对话结束                                | `finalizeResult` `:806`；`chat_session_manager.go:385/499`                  |
| `error`              | `message`                                                              | 失败（落库 error 气泡）                       | `fail()` `:982`；`runOne` recover `:473`                                    |
| `user_msg`           | `message{role,content,source,sourceName,images,attachments,createdAt,kind,taskId}` | **任务开始执行时**下发：用户提交 / 评审员反馈 / **跨客户端排队消息的补渲染** | `:555`；`NotifyTask` `:734` |
| `stagnation_warning` | `message, tool, streak, round`                                         | 工具连续重复（预警）                            | `handleToolCalls` `:544`                                                   |
| `stagnation_abort`   | `message, tool, streak`                                                | 工具停滞硬终止                               | `handleToolCalls` `:556`                                                   |
| `stagnation_paused`  | `message, tool, streak`                                                | 温和暂停该工具，给模型换路机会                       | `handleToolCalls` `:570`                                                   |
| `text_loop_warning`  | `message, streak, round, model, worker`                                | 纯文本空转预警                               | `processResponse` `:431`                                                   |
| `text_loop_abort`    | `message, streak`                                                      | 纯文本空转终止                               | `processResponse` `:437`                                                   |
| `round_ready`        | `traceId, sessionId, round`                                            | 逐轮追踪落库后（刷新追踪面板）                       | `recordRoundTrace` `:1099`                                                 |
| `review_start`       | `taskId`                                                               | 评审真正开始前（阶段级可见）                        | `review_service.emitReviewStart` `:671`                                    |
| `review_done`        | `taskId, decision, reviewerName`                                       | 评审结论（approved / exhausted / revising） | `runReviewChain` `:317/:321`；`emitReviewResolved` `:683`                        |
| `review_error`       | `taskId, decision, reviewerName`                                       | 评审调用失败                                | `runReviewChain` `:319/:321`                                                    |

### `done` 帧的 `exitCondition` 终态（`chat_result.go:43-56`）

`stop` / `max_rounds` / `cancelled` / `loop_detected` / `stagnation` / `error`

### 易错点

- **`review_*` 与 `user_msg` 不经 agent adapter**，由评审服务/调度器直接 `bus.Publish`，因此 **`TaskID` 可能为空** —— 重连时会无条件重放（也是设计意图：评审状态必须可见）。**例外**：`produceStream` 的排队 `notice` 已显式打 `TaskID`（`chat_handler.go:174`），其任务 finalize 后不再重放。
- 用户常以为有 `content` / `tool_call` / `plan` / `task` / `usage` 事件，**实际并不存在**：正文是 `delta`；工具是 `tool_start`/`tool_end`；`plan` 走 `todo_write` 工具的卡片；`task` 不在聊天区渲染（在 dock 的 session-tasks 面板）；`usage` 走独立的上下文用量条刷新。

---

## 8. 阶段五 · 总线：缓冲、广播与重放

`SessionOutputBus`（`chat/session_output_bus.go`）按 `(workerID, sessionID)` **二元组**隔离 —— 这是「不能错流」的硬保证。

```go
func busKey(workerID, sessionID string) string { return workerID + "\x00" + sessionID }  // :45

type sessionBus struct {                       // :21
    mu         sync.Mutex
    producing  bool
    buffer     []agentsvc.AgentEvent          // 环形缓冲，供重放
    subs       map[int]func(agentsvc.AgentEvent)
    nextSubID  int
    lastActive time.Time
    finalized  map[string]bool                // 已落库任务，重放时跳过
}
```

| 常量 / 机制           | 值           | 说明                                                      |
| ----------------- | ----------- | ------------------------------------------------------- |
| `maxBuffer`       | **2000**    | 单流缓冲上限，超出丢最旧（`:12`）                                     |
| `busIdleTTL`      | **10 min**  | 结束且空闲超时后回收总线（`:15`）                                     |
| `busReapInterval` | **60 s**    | 后台回收扫描周期（`:18`）                                         |
| 背压                | **无**       | 单 goroutine 同步分发；订阅者 panic 被 `recover` 隔离               |
| 重放去重              | `finalized` | `SubscribeAndReplayFrom` 跳过已 finalize 任务的事件（P1-1 修 R-1） |

### `busListenerAdapter` — `chat_session_manager.go:590`

事件进入总线的最后一站，也是**唯一给事件打 TaskID 的地方**：

```go
func (a *busListenerAdapter) OnEvent(e agentsvc.AgentEvent) {
    if e.Name == agentsvc.DONE {
        if a.taskID != "" { a.bus.MarkTaskFinalized(a.workerID, a.sid, a.taskID) }
        *a.done = true
        if !a.isReviewer {
            // 用户主任务：整帧载荷暂存 inbox，等末次 flush；评审子任务直接丢弃
            a.ib.holdDone(normalizeDoneFrame(e.Data, a.sid, a.taskID))   // :611
        }
        return                                                             // ← DONE 不在此下发
    }
    if a.taskID != "" { e.TaskID = a.taskID }
    a.bus.Publish(a.workerID, a.sid, e)
}
```

**三条关键语义**：

1. **`DONE` 被 hold**：不在事件到达时下发。用户主任务的**整帧载荷**经 `normalizeDoneFrame` 归一化后暂存 inbox（`holdDone` `:611`），由 `runReviewChain` 末次 flush（`:368` → `flushHeldDone` `:385`）统一下发 —— 确保评审期间前端不 idle。
2. **评审子任务 DONE 直接丢弃**：`isReviewer=true` 时只置 `*a.done` 并 `MarkTaskFinalized`，**不进 `heldDone`**，因此永不下发，不会提前 decrement 前端 pending。
3. **`Cancelled()` 只认显式停止**：SSE 断开**不算**取消（刷新页面不会杀死后台任务）。

---

## 9. 阶段六 · SSE 编码：事件 → 帧

### 9.1 帧格式 — `web/services/sse.go:54`

```go
frame := "event: " + event + "\n" + "data: " + data.JSON() + "\n\n"
```

响应头（`OpenSse` `:28`）：

```
Content-Type: text/event-stream; charset=utf-8
Cache-Control: no-cache, no-store
Connection: keep-alive
X-Accel-Buffering: no          ← 禁用 Nginx 缓冲
```

写失败只置 `s.broken = true`，**主循环照常跑完落库**（不因断连丢数据）。

### 9.2 事件 → 帧映射 — `emit` (`chat_handler.go:187`)

```go
switch e.Name {
case DELTA, REASONING, ERROR:          sse.Send(e.Name, e.Data)      // 直发，event: delta
case DONE:
    data.Put("history", safeHistory(...))                             // 注入权威历史
    sse.Send(DONE, data)                                              // event: done
default:
    data.Put("event", e.Name)                                         // 统一封装帧
    if e.Name == TOOL_END { data.Put("ms", ...); data.Put("result", ...) }  // 兼容别名
    sse.Send("event", data)                                           // event: event
}
```

**这是前端必须理解的编码规则**：

| 后端事件名                                                | 实际 SSE `event:` | 前端如何识别                                                   |
| ---------------------------------------------------- | --------------- | -------------------------------------------------------- |
| `delta` / `reasoning` / `error` / `done`             | 同名直发            | `dispatch(name)` 一级 switch                               |
| 其它全部（tool_start/round/notice/review\_*/user_msg/护栏…） | `event: event`  | `dispatch('event')` → `onEventFrame` 读 `data.event` 二级路由 |

### 9.3 消费端生命周期 — `consumeStream` / `awaitTailEnd`

```go
if h.owner.bus.IsProducing(w.ID, sid) {          // 重连且正在生产 → 先补历史
    sse.Send("reset", jsonx.NewObject())
    sse.Send("history", jsonx.NewObject().Put("history", h.owner.historyForReconnect(sid)))
}
sub := h.owner.bus.SubscribeAndReplayFrom(w.ID, sid, func(e){ h.emit(sse, e) })
defer func(){
    sub()
    if !sse.Broken() && !IsProducing && !doneReceived.Load() { /* 补发兜底 DONE */ }
}()
h.awaitTailEnd(sse, w.ID, sid, c.R.Context())
```

`awaitTailEnd`（`:136`）退出条件（任一命中）：

1. `sse.Broken()` — 连接写失败
2. `cancels.Cancelled(workerID, sid)` — 显式停止
3. `time.Now().After(deadline)` — `ResumeMaxWaitMs` 总时长上限
4. `!IsProducing && After(idleDeadline)` — 空闲超 `SseIdleMs`

每 5 秒发一次 `: keepalive` 注释帧保活。

### 9.4 写出泵：一个读不动 socket 的客户端不许卡住发布者

`consumeStream` 在 `OpenSse` 之后立刻 `sse.StartPump()`（`web/services/sse.go:90`），并在**注册订阅之前**
就登记好 `defer sse.StopPump(sseFlushOnClose)`（`chat_handler.go:106`，`sseFlushOnClose = 3s`）。此后这条
连接上的每一帧都只是塞进有界队列（`sseQueueDepth = 512`），由一个专属协程 `pumpLoop`（`:144`）串行落盘。

为什么必须有：`SessionOutputBus.Publish` 是在**发布者自己的 goroutine** 里内联回调订阅者的，也就是正在
跑 agent loop 的那个 goroutine；服务器又刻意不设 `WriteTimeout`（`web/impl/server.go`）。于是「静默消失」
的客户端（笔记本睡眠、中间设备断链而没发 RST）会让 `Fprint` 堵在满 TCP 窗口上，那个 goroutine 就停在半个
节点里 —— 引擎只在节点之间检查中止，结果 run 永远 `running`、producing 窗口不关、调度槽不返。这不是理论
风险，是 P0-2 修的 wedge。

| 机制                       | 语义                                                                                                                                     |
| ------------------------ | -------------------------------------------------------------------------------------------------------------------------------------- |
| 队列满（`route` `:185`）       | **丢最旧、保最新**（最新那帧才带全量 history，前端据此对账），计数进 `PumpDropped()`；任何情况下都不回压发布者                                                            |
| 写失败（`writeFromPump` `:169`） | 置 `broken` 并**立即退出协程**，队列里剩下的帧一并放弃：继续往死连接上怼只会把断链探测和连接回收推到对端超时之后。`broken` 正是上面第 1 条退出条件读的东西，所以它不能在 `mu` 里被 I/O 挡住                     |
| 收尾（`StopPump` `:107`）     | 先把 quit 传出去、把队列尾部（通常是 DONE）尽力写完，再等协程真正退出才返回；`within` 超时只记 Warn 并继续等 —— handler 返回后还有协程写 `ResponseWriter` 是 `net/http` 明确禁止的用法             |
| 收尾窗口内的并发 `Send`         | 写出权只在协程退出后才交还（判据是 `q==nil` 而非 `pumping`），所以在途发布者仍然只入队，不会出现「泵 + 同步写」两个写者把一帧劈开                                                      |
| 未起泵的连接                  | 语义与改造前逐字一致：`Send`/`Comment` 在调用方 goroutine 里持锁内联写。**状态流（`status_stream_handler.go`）就走这条路** —— 它的 keepalive 必须立刻写出，起泵会让心跳排在卡死的写后面，断链探测随之失效 |

守护这两条的契约用例在 `web/services/sse_pump_test.go`（可控写出端：`block()` 模拟客户端不再读、
`failFrom(n)` 模拟连接已断）与 `web/handler/chat_handler_sse_pump_test.go`（静态围栏：接线被摘掉即红）。

---

## 10. 阶段七 · 前端接收：手动分帧与分派

### 10.1 `openTail()` — `app.js:2575`

```js
var gen = ++S._tailGen;                                    // 世代号：旧流回调据此自我作废
return fetch(url, {
  method: 'POST',
  headers: { 'Content-Type':'application/json', 'Accept':'text/event-stream' },
  body: JSON.stringify({ sessionId: S.sessionId || '' }),
  signal: S.tailAbort.signal
}).then(function (res) {
  if (!res.ok || !res.body) { ...loadHistory(); return null; }        // A5：500 不再静默当空闲
  var ct = res.headers.get('content-type') || '';
  if (ct.indexOf('text/event-stream') < 0) { ...loadHistory(); return null; }  // 空闲：非 SSE
  S.live = null;
  S.tail = res.body.getReader();
  _tailLastChunk = Date.now();
  pump(S.tail);                                              // 异步跑，Promise 立即 resolve
});
```

**关键分支**：服务端返回 `Content-Type` 不是 `text/event-stream` 时（无任务在跑），前端**不**主动 `setBusy(false)` —— 注释明确：状态流是 busy 的唯一真相源，此处误 reset 会与任务列表"执行中"产生视觉矛盾（这是已修复的历史 bug）。

### 10.2 `pump(reader)` — `app.js:4430`

```js
function pump(reader) {
  var dec = new TextDecoder('utf-8');
  var buf = '';
  var MAX_BUF = 8 * 1024 * 1024;                 // 8MB 单帧上限，防巨型 done 帧拖垮标签页
  function step() {
    return reader.read().then(function (r) {
      if (r.done) return null;
      _tailLastChunk = Date.now();               // 看门狗心跳（含 keepalive 注释分块）
      buf += dec.decode(r.value, { stream: true });   // stream:true 处理多字节字符跨分块
      var idx;
      while ((idx = buf.indexOf('\n\n')) >= 0) {     // 空行分帧
        var frame = buf.slice(0, idx); buf = buf.slice(idx + 2);
        handleFrame(frame);
      }
      if (buf.length > MAX_BUF) { console.error('[pump] frame too large'); buf = ''; }
      return step();
    });
  }
  return step();
}
```

半包处理依赖 `buf` 累积 + `TextDecoder({stream:true})`：只有出现 `\n\n` 才切帧，天然容忍 TCP 分包与 UTF-8 跨块。

### 10.3 `handleFrame(frame)` — `app.js:4456`

```js
frame.split('\n').forEach(function (line) {
  if (line.indexOf('event:') === 0) name = line.slice(6).trim();
  else if (line.indexOf('data:') === 0) dataLines.push(line.slice(5).trim());
  // ": xxx" 保活注释 → 忽略
});
try { dispatch(name, data); }                    // A3：单帧异常不杀死整个 pump 循环
catch (e) { console.error('[frame] dispatch failed for event=' + name, e.message); }
```

### 10.4 一级路由 `dispatch()` — `app.js:4532`

```js
switch (name) {
  case 'history':   return onHistory(data);
  case 'delta':     return onDelta(data);
  case 'reasoning': return onReasoning(data);
  case 'reset':     return onReset();
  case 'error':     return onError(data);
  case 'done':      return onDone(data);
  case 'event':     return onEventFrame(data);   // ← 其余全部走二级路由
}
```


### 10.5 二级路由 `onEventFrame()` — `app.js:4729`

| `data.event`                   | 处理函数                    | 行号   | 渲染产物                     |
| ------------------------------ | ----------------------- | ---- | ------------------------ |
| `tool_start`                   | `toolStart`             | 4298 | `.toolcard`（执行中…）        |
| `tool_end`                     | `toolEnd`               | 4314 | 卡片置 ok/fail + 结果 `<pre>` |
| `round`                        | `roundSep`              | 4374 | `.round-sep`「第 N/M 轮」分隔  |
| `error`                        | `appendError`           | 4425 | `.tmsg.error`            |
| `notice`                       | `appendNotice`          | 4385 | `.tmsg.notice`（可展开）      |
| `text_loop_warning`            | `appendGuard('warn')`   | 4416 | `.tmsg.guard.warn`       |
| `text_loop_abort`              | `appendGuard('abort')`  | 4416 | `.tmsg.guard.abort`      |
| `stagnation_warning`           | `appendGuard('warn')`   | 4416 | `.tmsg.guard.warn`       |
| `stagnation_abort`             | `appendGuard('abort')`  | 4416 | `.tmsg.guard.abort`      |
| `stagnation_paused`            | `appendGuard('paused')` | 4416 | `.tmsg.guard.paused`     |
| `user_msg`                     | `onUserMsgFrame`        | 4248 | 用户气泡（**跨客户端**排队的补渲染；本页忙时走本地待发队列，不依赖此帧）/ 评审员反馈气泡（多重去重） |
| `round_ready`                  | `loadRoundTraces`       | —    | 刷新逐轮追踪 modal             |
| `review_start`                 | `onReviewStartFrame`    | 4095 | 「🔍 正在审查…」气泡             |
| `review_done` / `review_error` | `onReviewDoneFrame`     | 4114 | 原地更新/移除审查气泡              |
| `tool_delta`                   | **不渲染**                 | —    | 注释标注「暂不渲染」               |

---

## 11. 阶段八 · DOM 渲染：气泡的一生

### 11.1 容器结构（`index.html`）

```
.chat-head (103)                     标题 / #chatWorkerName
.chat-main (127)
  .chat-col (128) > .chat-content (129) > .chat-body-wrap (130)
    #chatBody.chat-body (131)        ← 消息容器
    #scrollToTop (133)   #scrollToBottom (136)
  .chat-input (141)
    #chatInput textarea (145)   #chatStatus.status (151)
    #btnSend.send-btn (174)     #btnAttach #btnClearInput #fileAttach
```

### 11.2 单条消息结构

根节点 `el('div', 'tmsg ' + role)`，role ∈ `user | assistant | tool | notice | error | review | guard`。

```
.tmsg[.reviewer-msg]
 ├── .who          头像(.who-avatar) + 名称 / 评审反馈标签(.msg-src-tag)
 ├── [推理折叠行]  .tool-inline > .tool-inline-row(.tool-icon/.tool-label/.tool-expand)
 │                              └ .tool-panel > .toolcard.reasoning-card > .rtext
 └── .bubble       正文（md() 渲染 或 textContent）
     [助手气泡另有 .msg-foot 脚部芯片行，见 §11.8；无芯片则不出这个节点]
```

### 11.3 流式气泡：创建与增量

**创建** `newLive()` — `app.js:3881`：建 `.tmsg.assistant`，含隐藏的推理折叠行 + `.bubble`，返回上下文对象存入 `S.live`：

```js
return { wrap, bubble, reasoning: reasoningWrap, rtext, rlabel, text: '', tools: {} };
```

**增量** `onDelta()` — `app.js:3976`：**双路径渲染**

```js
lv.text += (data.text || '');
lv.text = normalizeContent(lv.text);          // 仅裁整条首位空白，绝不裁单帧内部
if (!lv.text) { ChatScroll.scroll(); return; }  // 纯空白帧不落空气泡
if (hasMd(lv.text)) {
  lv.bubble.innerHTML = md(lv.text);           // 慢路径：含 markdown → 每帧整段重解析
} else {
  lv.bubble.textContent = lv.text;             // 快路径：纯文本 → 近似追加
}
ChatScroll.scroll();
requestCtxUsageRefresh();                      // 上下文用量条实时刷新（节流）
```

> ⚠️ 这是全链路**最主要的性能隐患**：含 markdown 时长回复是 O(n²) —— 每收到一个 token 就重解析整段。代码注释（`:3981`）已自认。

**推理** `onReasoning()` — `app.js:3991`：累积到 `.rtext`，并更新折叠行摘要（>80 字截断为 `推理 xxx...`）。

### 11.4 Markdown 渲染

- **零依赖自研**：`md(text)` `app.js:3019` + `inline(s)` `app.js:3128`。支持标题、分隔线、引用、有序/无序列表、表格、围栏代码块、粗斜体、删除线、链接、图片。
- **代码高亮：无**。代码块仅 `<pre class="md-pre"><code>` + `esc(body)`（`:3034`），无 highlight.js。
- **XSS 防线：先转义后解析**。`esc()`（`app.js:45`）转义 `& < >`；`md` 内部先 `esc` 再 `inline` 解析；链接/图片 URL 限定 `https?:|/|#|mailto:|data:image/` 白名单并剔除 `"'<>\s`（`:3135/3142`）。整体设计天然防注入。
- **残留低危点**：`esc` 不转义引号，`data-lang="' + esc(b.lang) + '"` 在语言名含 `"` 时理论上可属性逃逸（语言名来自 code fence，风险低）。

### 11.5 工具卡片

| 场景 | 构造链路                                                                                                                                          |
| -- | --------------------------------------------------------------------------------------------------------------------------------------------- |
| 流式 | `toolStart` `:4298` 建 `.toolcard`（`.th`/`.tname`/`.tstate`/`.targs`）存入 `pendingToolCards[id]` → `toolEnd` `:4314` 命中卡片、置 ok/fail、追加结果 `<pre>` |
| 历史 | `toolCardFromMessage` `:2849` → `buildToolCard` `:2875`（JSON 自动美化）→ `buildCollapsibleInline` `:2902` 包成折叠行（默认摘要，点击展开，含复制按钮）                   |

`todo_write` 的参数不自动展开（避免刷屏，`:4306`）。

### 11.6 特殊消息

| 类型             | 函数                                             | 表现                                                                                                                                         |
| -------------- | ---------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------ |
| error          | `appendError` `:4425`                          | `.tmsg.error`；>80 字折叠可展开，短错误点击复制                                                                                                           |
| review         | `onReviewStartFrame`/`onReviewDoneFrame`       | 聊天区**只有**「🔍 正在审查…」一条；审查过程与结论判定**不下发、不渲染**；终态 error 保留告警，其余静默移除                                                                            |
| guard / notice | `appendGuard` `:4416` / `appendNotice` `:4385` | 系统告警气泡，可展开                                                                                                                                 |
| user_msg（评审反馈 / **跨客户端**排队的补渲染） | `onUserMsgFrame` `:4248`                | 带 `.reviewer-msg` + 琥珀色头像 + 「评审反馈」标签；三重去重（`_renderedReviewerTasks` / `_renderedReviewerContent` / DOM 兜底 `domHasReviewerFeedback` `:4174`）；`source=user` 走「内容精确比对」去重（`samePendingSubmit` `:4210`） |

### 11.7 滚动

`ChatScroll` 对象（`app.js:3186`）：

- `userLocked` 标志：用户上翻超过 `LOCK_THRESHOLD = 120px` 即锁定，流式输出不再强制跟手。
- `BOTTOM_TOLERANCE = 60px`：判定"在底部"，控制回底按钮显隐。
- 各渲染函数末尾调 `ChatScroll.scroll()`；`send()` 开头 `userLocked = false` 解除锁定。
- 无打字机/光标动画 —— "打字机感"来自每帧重渲染。

### 11.8 脚部芯片（`app.js` 「轮次脚部芯片」段）

助手气泡正文下方一行 `.msg-foot`，最多两枚 `.turn-chip`（点击 `.open` 展开 `.chip-pop` 明细）。两个芯片的口径都刻意与后端同源，绝不各算一套：

| 芯片 | 标签 | 数据源 | 出现时机 |
| --- | --- | --- | --- |
| 步骤 | `步骤 done / total` | 本轮**最后一次** `todo_write` 的整表清单（`todo_write` 是整表提交语义，与 `buildmessage/todo_ledger.go` 同一条判据） | 轮次进行中即出现（实时），收尾定稿 |
| 文件 | `N 个文件已修改` + `+A -B` | `messages.files_json`（影子 git 两轮快照的净 diff，见 `filesnap`） | 只在 DONE 之后出现 |

**两套渲染路径，谁负责哪一段必须分清**：

- **实时（本轮在飞）**：`newLive()` 建气泡即调 `mountLiveSteps(wrap)`（`app.js:5105`；本轮还没报过清单时它什么都不挂，不留空占位）；`toolStart` 命中 `todo_write` 时 `refreshLiveSteps(todosFromToolArgs(args))`（`:5573`）重画标签与明细。`sealLiveSteps()`（`:3242`，由 `finishLive` 在 `:5906` 调）只在芯片仍留在 DOM 里（DONE 没走整帧重渲染那条路）时按「已结束」重画一次（`isFinal=true`），让残留的 `in_progress` 立刻停止转圈 —— 被「停止」打断的运行不该永远转圈。**全程只有一枚实时芯片**：模块级 `liveStepsEl` 单例，`mountLiveSteps` 用 `appendChild` 天然移动而非复制，搬空后留下的空 `.msg-foot` 一并收掉。
- **历史（重渲染 / 刷新）**：`stampTurnSteps(list)`（`:3115`，在 `renderHistory` 路径 `:2802` 调用）按「以 user 消息切轮」给每轮**最后一条可见助手消息**盖 `m._steps`；`buildTurnFoot(m)`（`:3198`，渲染处 `:3047`）据此出静态芯片，同时读 `m.files` 出文件芯片。实时芯片随 DOM 一起作废（`:2799` 注释即此意）。
- 因此 `refreshLiveSteps` 与 `stampTurnSteps` 是**同一份数据的两条写入路径**，二者口径必须一致：都取「最后一次 todo_write 覆盖之前的」，`stepStats` 的 `isFinal` 参数就是两者唯一的差别（实时不算 in_progress 完成，收尾算）。

**没有数据 = 没有节点**：`Encode` 空清单返回空串、后端根本不写列；`buildTurnFoot` 两枚都没有时返回 `null`。UI 上不会出现「0 个文件」这种芯片，本机没装 git 时文件芯片整条静默缺席。

**契约与真 DOM 双向锁**：
- Go 侧 `static_chip_contract_test.go` 4 条 —— 前端认的 status 词表 == `todo_write` schema 的 enum、`f.xxx` 读到的键 ⊆ `filesnap.Change` 的 json tag、`f.kind` 判的取值 ⊆ 后端 `Kind*` 常量、后端下发键 == 前端 `m.files`。改后端字段名而不同步前端，`go test ./internal/web/` 就会红（前端是 embed 进来的字符串，没有编译期信号，所以靠抽源码比对）。
- `e2e/run_turn_chips.sh`（8417/8416，29 断言）—— 用 `MutationObserver` 记整轮芯片轨迹，验证「进行中就有芯片且 in_progress 不计入完成数」「全程最多一枚步骤芯片」「收尾不再有转圈」「reload 后还在」「纯文本轮不出芯片」「二进制行只标 B」，外加把 `filePopRow` 挂到 `window.__chipFnsForTest` 直接喂构造数据（二进制那一行真实套件造不出来）。文案措辞不在 Go 围栏里（没有后端对应物），由 e2e C1/C6a/C9b 钉住。
- 文案的 `+A -B` 汇总刻意**排除二进制文件**（`buildFilesChip` 先跑非二进制再补二进制行）：二进制行数是 git 给的 `-`，进汇总就是假数。

---

## 12. 阶段九 · 收口：DONE 帧与历史对账

### 12.1 后端：唯一一次 DONE

`busListenerAdapter` hold 住所有 DONE → `postDrain` 末次 flush（`chat_session_manager.go:368 (flushHeldDone :385)`）→ `emit` 注入 `history = historyJson(sid)`（从 messages 表重建）。

**这条 hold 顺序就是文件芯片能在同一帧 DONE 里出现的证明**：`RunChat` 的 `defer h.captureWorkspaceBefore(workerID, sid)()`（`worker_handler.go:219`）在函数返回前写 `messages.files_json`（`UpdateLastAssistantFiles`，`conversation_dao.go:989`），而 DONE 帧被 adapter 按住、直到 `postDrain` 才 flush，`emit` 那一次 `historyJson(sid)` 于是必然读得到清单 —— 前端不需要为芯片补一次刷新。非流式路径同理：`chat_handler.go:63` 在 `RunChat` 返回后才重建 history。这条时序由 `worker_handler_filesnap_test.go` 用源码断言（`defer h.captureWorkspaceBefore(`）钉住，把它改成直接调用（不 defer）即红。

### 12.2 前端：`onDone` → `finishLive`

```js
// onDone (app.js:4048)
S.pending--;  if (!S.pending) setBusy(false);
finishLive(data);
loadSessionTasks();

// finishLive (app.js:4455)
if (d.sessionId) { S.sessionId = d.sessionId; localStorage.setItem(LS_SESSION, d.sessionId); }
if (d.history && d.history.length) renderHistory(d.history);        // 权威对账
if (d.success === false && d.error) { 移除旧错误气泡; appendError(d.error); }  // 错误必现
S.live = null; pendingToolCards = {};
loadCtxUsage();
```

**为什么必须重渲染**：流式期间前端拼接的文本可能与后端落库内容有细微差异（截断续写、并发写入）。以服务端 `history` 为准重渲染，保证刷新前后完全一致。

**错误必现保障**：`renderHistory` 会把流式期间 `onError` 已加的错误气泡冲掉，因此 `finishLive` 在重渲染**之后**重建一次（先移除同类旧气泡去重）。

### 12.3 `renderHistory` — `app.js:2792`

```js
var body = $('#chatBody');
_renderedReviewerTasks = {};    // 评审反馈去重表随历史重建一并清空
_renderedReviewerContent = {};  // 同源 + 同内容去重表同样清空
_msgDomIdx = 0;                 // data-mid 从 1 重新递增
var fragment = document.createDocumentFragment();
(list || []).forEach(function (m) { fragment.appendChild(renderMessage(m)); });
body.innerHTML = '';            // 一次性清空
body.appendChild(fragment);     // 离屏构建 → 单次插入，避免闪烁
ChatScroll.scroll(true);        // 历史加载强制到底
maybeRestorePendingSubmit();    // 补回尚未落库的用户消息
if (S.busy && window.Trace && Trace.invalidateLive) {
  Trace.invalidateLive();       // 只解绑，不清缓冲
  S.live = null;
  S._liveMountLost = true;
  if (Trace.hasPending && Trace.hasPending()) openRoundMessage();  // 缓冲非空 → 当场重挂
}
```

### 12.4 历史重建与实时轨迹的冲突（两个已修缺陷）

`renderHistory` 的 `body.innerHTML = ''`（`app.js:2810`）不只清空气泡，也**把挂在上一条 live 助手消息里的实时轨迹容器一起摘出文档**。这在「画布 run 期间任何一次历史刷新」都会发生（DONE 对账、切会话回来、`loadHistory` 轮询）。两个连锁故障曾在真实浏览器里表现为：用户发出任务后聊天区出现**两条内容为这句话的助手气泡，且没有执行轨迹**，点刷新才正确。

**缺陷 ① — 用户消息被渲染成助手气泡。** `maybeRestorePendingSubmit` 的兜底分支原本把暂存对象直接喂给 `renderUserMessageLocal`。暂存对象 `S._pendingSubmit` 不带 `role`，而 `renderMessage` 的默认口径是 `var role = m.role || 'assistant'`（`:2872`） —— 于是「我刚发的那句话」被画成助手气泡。更糟的是回写暂存时同样不带 `role`，每重建一次该判断就再成立一次，气泡按重建次数线性增殖（截图里的两条 = `renderHistory` 内部 `:2817` 一次 + `loadHistory` 自身那次）。修复：改走 `renderUserBubble(ps, true)`（`:4902`），它把 `role` 写死为 `'user'`；`isLocal=true` 保留暂存锚点，服务端落库前任意次重建都能补回，落库后 `.tmsg.user` 扫描命中即自动作废，因此**一轮重建只会长出一个气泡**。

**缺陷 ② — 实时轨迹整段消失，只有刷新才恢复。** `innerHTML=''` 之后 `state.liveWrap.isConnected` 为假，`Trace` 的 `liveReady()` 不再成立，后续 `node_run`/`edge_taken` 全部转入 `state.pending` 缓冲；同时 `S.live` 仍指向已脱离文档的孤儿节点，delta 写进看不见的地方。真正致命的是下一轮 `roundSep` 会调 `Trace.finish()` —— 它按「本轮正常结束」的语义**清空 pending 缓冲**，这批事件就再没人渲染。刷新之所以正确，是因为历史路径走 `traceRows → buildFromRows` 只读重建，与 live 挂载完全无关。

修复引入与 `finish()` 语义正交的新 API：

| API | 解绑 liveWrap | 清 pending | 用途 |
|---|---|---|---|
| `Trace.finish()` | ✅ | ✅ | 本轮正常结束（round 边界、DONE） |
| `Trace.clear()` | ✅ | ✅ + 重置 `sawTraceEvent` | 新任务开始 |
| **`Trace.invalidateLive()`** `trace.js:541` | ✅ | ❌ **保留** | 挂载点被外部整块重建抹掉，事件仍是本轮有效数据 |

配套两处：`newLive()` 复位 `S._liveMountLost = false`（`:4522`）；`onEventFrame` 的 `node_run` 分支在 `S._liveMountLost && !S.live` 时补一次 `openRoundMessage()`（`:4740`）—— 本轮若只剩纯工具节点，既没有 round 帧也没有 delta 帧，`node_run` 是这条链上唯一还在来的帧，没人补挂载缓冲就永远不 flush。

回归：`e2e/run_chat_rebuild.sh`（23 断言，真实浏览器 + `__mowen_test.onEventFrame` / `__renderHistoryForTest` 两个 seam），覆盖「连调两次 renderHistory 只一个 user 气泡」「wipe 后仅靠 node_run 帧重建轨迹」「缓冲能跨过 `finish()` 存活并在 roundSep 处完整出现」「按 round 切块后同一次执行只有一个节点行」。

### 12.5 轮次边界：谁先给出 round，谁负责切块

同一段轨迹有三处独立消费者各自需要「这次执行属于第几轮」，它们此前依赖三条不同来源，于是要么切错块、要么把一次执行画两遍：

| 消费者 | 用途 | 曾经的数据来源 |
|---|---|---|
| `engine.go` 主循环 | 下发 `node_run` / `ROUND` 帧 | 局部 `round` 计数器（model 节点 `round++`） |
| `trace_recorder.go` | 落 `chat_events.round` | 按**事件时序**维护的 `currentRound`（等 `ROUND` 帧） |
| `trace.js` `onNodeRun` | 实时按轮切轨迹块 | 「入口节点名重出现」启发式 |
| `worker_handler.traceRounds` | 刷新时把轨迹行分挂到各轮 assistant | 同上启发式的 Go 版 `assignTraceRounds` |

**根因是一次发布顺序**：`node_run(running)` 帧在 `round++` **之前**、`ModelStep` 的 `ROUND` 帧**早一个模型往返**下发。于是同一次模型执行落库成 `trace_node round=N-1` + `trace_output round=N`，实时侧本轮的 running 行还被画进上一块、它的 done 行随后在新块里另起一行 —— 用户看到的正是「实时（图1）每轮一块带重复节点行，刷新（图2）后所有轮的轨迹摊成一大块」。

「入口节点名重出现」这条启发式之所以在旧画布上侥幸成立，是因为 ReAct/反射类画布的入口节点每轮都被重新执行；**意图路由画布把它打破了**：`意图识别` 只在第 1 轮跑一次，第 2 轮起块首是 `任务处理`，名字永不重出现 → 顺序推导把 N 轮并成 1 轮（图2 的摊平形态）。

修复后的契约，一句话：**轮次号由引擎在「节点进入」帧里给出，下游一律不得再猜。**

- `engine.go:542` 起：`round++` 与预算告知提到 `node_run(running)` 发布**之前**，`publishNodeRun` 的 running/done 两帧都带 `"round"`，且必然同号。首个模型调用之前的节点（意图识别）带 `round=0`。
- `trace_recorder.go` `onNodeRun`：`d.Int("round") > currentRound` 时直接采纳，`onRound` 退化为老引擎的兜底。
- `trace.js` `onNodeRun`：`state.seenRound` 单调，`d.round > seenRound` 即 `closeRoundBlock()`（`finish()` + `onRoundBoundary` 作废当前 live 气泡），本轮 running 帧进 `pending`，等 `roundSep` → `openRoundMessage` → `bindLive` 时落进新块。帧不带 round 时才走名字启发式兜底。
- `worker_handler.traceRounds`：以 `parent_id || guid` 为「一次执行」归组，取**组内最大** `round`，`0 → 1`，再压缩成稠密轮次；仅当整段 `round` 全为 0（历史库、或录制器没收到任何轮次信号）才退回 `assignTraceRounds`。

顺序推导之所以不能反过来当主判据：它按行序猜边界，会把一次执行的节点行与其输出行拆到不同轮（父节点丢失 → 输出行整体消失）。取组内最大值天然免疫这种拆分，也正因如此，`round` 列一旦可信就比行序更可靠。

回归与变异（每处各钉一条，逐条注入缺陷验证过）：

| 变异 | 命中的测试 | 失败信息 |
|---|---|---|
| 强制走 `assignTraceRounds` | `TestAttachTraceRows_IntentRouterRounds` | 轮1 应挂 10 条，实际 19（= 图2 的摊平） |
| 逐行照抄 `round` 而非组内取最大 | 同上 | 实际 11 |
| 录制器忽略帧内 `round` | `TestTraceRecorder_RoundFromNodeRunFrame` | 模型节点行应打 round=1，实际 0 |
| running 帧改发自增前的轮号 | `TestEngineNodeRunFramesCarryRound` | 同一执行 running/done 轮号 0 vs 1 |
| `trace.js` 不读 `d.round` | `e2e/run_chat_rebuild.sh` | 块行数 5/3/1、`n-model#5` 节点行 count=2 |

---

## 13. 断线重连机制

内容流用 `fetch`，**没有 EventSource 的内建重连**，因此自建三层防护：

### 13.1 世代号防竞态

| 变量                           | 作用                                                         |
| ---------------------------- | ---------------------------------------------------------- |
| `S._tailGen`                 | 消费流世代号：`openTail` 时 `++`，旧流回调发现 `gen !== S._tailGen` 即自我作废 |
| `S._histGen`                 | 历史拉取世代号：仅最新响应允许 render（`app.js:2582`）                      |
| `S.sessionId === reqSession` | 会话校验（`:2593`）                                              |

### 13.2 看门狗 — `startTailWatchdog` `app.js:2386`

```js
setInterval(5s) → if (Date.now() - _tailLastChunk > 20000) tryAutoReconnect('watchdog超时')
```

`pump` 中**任何**分块到达（包括保活注释）都会刷新 `_tailLastChunk`。

### 13.3 自动重连 — `tryAutoReconnect` `app.js:2402`

条件：仍 busy && `_streamDropCount < MAX_STREAM_RETRIES(5)` && 用户未请求停止 → `abortTail()` + `resumeStream()`。

### 13.4 重连后的帧序列

```
reset   → onReset():  S.live=null, pendingToolCards={}, setBusy(true)   （丢弃半截流式态）
history → onHistory(): 防截断覆盖守卫后 renderHistory()
delta…  → 服务端从 SubscribeAndReplayFrom 重放未 finalized 任务的事件
done    → 正常收口
```

**`onHistory` 的防截断守卫**（`app.js:3953`，极其关键）：

```js
var domCount = document.querySelectorAll(
  '#chatBody > .tmsg, #chatBody > .toolcard, #chatBody > .tool-inline').length;
if (domCount > 0 && data.history.length <= domCount) {
  console.log('[mowen] onHistory: 跳过（DOM已有', domCount, '条 ≥ SSE history', data.history.length, '条，防止截断覆盖）');
  return;
}
renderHistory(data.history);
```

> 早期实现用 `body.children.length` 计数，把 `.round-sep`（轮次分隔线，`history` 里没有对应条目）也算进去 → `domCount` 虚高 → **权威且更长的 history 被误判为「不比 DOM 更完整」而整帧跳过** → 本轮新消息永久丢失。现在只数消息级**直接**子节点（`.tmsg` / `.toolcard` / `.tool-inline`），用子选择器排除嵌套的 `.tool-inline`。

原因：服务端的 `historyForReconnect` 会截断最后一条 user 之后的 assistant（假设后续由 delta 帧重建）。当 assistant 已通过后端原地更新落库、无 delta 帧可重建时，SSE history 是已渲染数据的**子集**，直接 `renderHistory` 会用 `innerHTML=''` 清掉完整数据 → 丢消息。

### 13.5 停止标记

`_stopRequested`：用户点停止时置位，`submitSync`/`submitStreaming`/`resumeStream` 时清零。作用：禁止自动重连"复活"已被用户停止的任务。**注意 `openTail` 不清零此标记**（只有主动发消息才清）。

---

## 14. 停止与取消

| 层       | 机制                                                                                                                |
| ------- | ----------------------------------------------------------------------------------------------------------------- |
| 前端      | `stopChat()` `app.js:4486` → 查 `running-tasks` → 多任务弹窗 `openStopTasksModal` `:4518` / 单任务 `doStopSession` `:4505` |
| 后端登记    | `CancelRegistry`（`chat/cancel_registry.go`）：`flags`/`running` 两个 map，按 worker 与 session **两维度**登记；任一维度命中即取消       |
| 内置循环    | 每轮 `listener.Cancelled()` 检查                                                                                      |
| loop 引擎 | `RunChat` 起 200ms ticker 轮询 `Cancelled()` → `close(cancelCh)`（`worker_handler.go:186-203`）                        |

**语义红线**：**SSE 断开 ≠ 取消**。刷新页面 / 关闭标签页不会杀死后台任务，重连即可续看。只有显式的「停止」请求才写 `CancelRegistry`。

---

## 15. 持久化模型

### 15.1 表结构（`dao/embed/schema-unified.sql`）

**`messages`**（`:44-61`）

```sql
id, session_id, task_id, role,
source        -- user=用户原始提交；reviewer=评审委员会反馈
content, tool_calls, tool_call_id, name,
tokens, in_context, seq, created_at
```

**`tasks`**（`:226-246`）

```sql
id, worker_id, session_id, user_text, images_json, mode,
status        -- pending → running → done / stopped / failed
seq, created_at, started_at, finished_at,
user_msg_id,      -- 已落库的用户消息 id：重启续跑据此免重插（"正好一次"）
parent_task_id,   -- 评审「反馈回写 → 员工修订」闭环的任务链
source            -- user / reviewer
```

**`worker_sessions`**（`:30-40`）：`id, worker_id, title, mode, status, message_count, created_at, updated_at`

### 15.2 流式增量 vs 最终落库

- **增量（边跑边写）**：`memory.AppendUser/AppendAssistant/AppendTool/AppendNotice/AppendError` 在 `runOne` 执行过程中实时写 `messages` 表，自动带 `SetTaskID` 关联当前任务。
- **最终（历史对账）**：DONE 帧注入的 `history` 由 `historyJson(sid)` 从 `messages` 表重建，走 messages 行序列化以保留 `source/sourceName`，刷新不丢角色信息。
- **幂等**：用户消息在 `runOne` 起点 `AppendUserMessage` 落库并写 `tasks.user_msg_id`（`:513-530`），重启续跑时若已存在则复用不重插。
- **恢复**：`ResumeAll`（`:788`）把残留 `running` 重置为 `pending` 并触发 drain 续跑。

---

## 16. 两条输出通道的边界

| 通道                               | 传输                     | 订阅源                                         | 用途                                    |
| -------------------------------- | ---------------------- | ------------------------------------------- | ------------------------------------- |
| **chat 内容流** `POST /chat/stream` | fetch + ReadableStream | `SessionOutputBus`（按 `(worker,session)` 隔离） | 消息气泡渲染                                |
| **状态流** `GET /status-stream`     | `EventSource`（内建重连）    | `common.WebEventBus`（跨 worker）              | busy 圆点、委员会面板、后台任务、agent loop 列表      |

**要点**：

- 状态流是 **busy 的唯一真相源**。`openTail` 检测到非 SSE 响应时**不**自行 `setBusy(false)`，等状态流快照（≤700ms）修正。
- **review 同时驱动两条流**：`review_service` 既 `bus.Publish(REVIEW_START/REVIEW_DONE)`（进聊天区），又发 `WebEventBus` 事件（进状态面板）。
- **`agentloop.js` 不参与聊天渲染**：仅提供 `window.openAgentLoopRun` / `openAgentLoopCanvas` 跳转入口；chat → agentloop 的唯一交互是 `submitSync` 拿到 `data.agentLoopRunId` 时插入 `.al-run-chip`（`app.js:3484-3494`）。

---

## 17. 状态机全景

### 17.1 任务状态（后端 `tasks.status`）

```
pending ──ClaimOldest──> running ──┬─MarkDone────> done
                                   ├─MarkStoppedByID──> stopped   （用户停止）
                                   └─MarkFailed────> failed       （异常，跳过评审钩子）
```

终态集合 `done/failed/cancelled/stopped`。`MarkStopped*` 的 SQL 条件 `NOT IN ('done','cancelled','failed')` 三值缺一不可，不得覆写终态。

### 17.2 前端 UI 状态

```
S.busy      ← 状态流快照（真相源） + setBusy()
S.pending   ← 精确计数：submitStreaming 时 ++，onDone/onError 时 --；归零才 setBusy(false)
S.live      ← 流式渲染上下文（newLive() 产出，onReset/finishLive 清空）
S.tail      ← 消费流 reader
S._tailGen / S._histGen ← 世代号防竞态
```

`S.pending` 的存在意义：队列期间有多条任务在飞，不能因第一条 DONE 就解除 busy。

---

## 18. 不变量与红线清单

改动 chat 链路时，以下任何一条被破坏都会导致难以排查的 bug：

1. **`RunOptions` 新增字段必须同时透传** `worker_handler.RunChat` 与 `loop_handler.go` —— `Stream` 曾漏传导致 SSE 静默失效。
2. **事件名一旦发布不可改** —— `AgentEvent.Name` 直接是 SSE 的 `event:` 字段，前后端无版本号协商。
3. **消费者必须在生产者提交成功后建立** —— 顺序反了会导致消费端收到非 SSE 响应而关闭。
4. **`onHistory` 必须先比数量再渲染** —— 否则 SSE 的截断历史会清掉已渲染的完整数据。
5. **`DONE` 必须由 `runReviewChain` 末次 flush 统一发布**（`:368` → `flushHeldDone` `:385`）—— 提前下发会让评审期间前端 idle，用户以为卡死；晚于 `EndProducing`（`:370`）则帧被总线丢弃。
6. **评审子任务的 DONE 不计数** —— 计数会让 busy 提前解除。
7. **SSE 断开不算取消** —— 只有 `CancelRegistry` 的显式标记才停任务。
8. **`finalized` 去重** —— 跳过已落库任务的事件重放，否则「历史 + 重放」产生重复气泡。
9. **busy 真相源唯一** —— 前端不在 `openTail` 非 SSE 分支自行复位。
10. **错误气泡必须在 `renderHistory` 之后重建** —— 否则被冲掉，用户看不到失败原因。
11. **忙时那条根本不发后端（2026-09-22 本地待发队列）** —— `send()` 只看本页 `S.busy`：忙就 `enqueueChatQueue` 后 return，一个请求都不发、也不本地画气泡，等本轮结束由 `flushChatQueue` 推送时才走 `deliver` 画。若退回「忙时也直连服务端」，用户气泡会被插进正在流式输出的助手回复中间（本轮归属错乱），刷新后 `history` 重建的位置也和实时画面不一致。旧机制（`deferToServer` + 清空 `S._pendingSubmit` 让 `user_msg` 帧补渲染）已随之删除判定部分，`_pendingSubmit` 只服务跨客户端那条路径。
12. **`user_msg` 帧必须携带完整 content / images / attachments / taskId** —— 它是**跨客户端**排队消息（另一个标签页或刷新中的页面提交）的**唯一**渲染来源，缺字段会导致补渲染的气泡丢附件（后端 `publishUserMessage`）。
13. **`renderHistory` 整块重建后必须作废 live 挂载** —— `Trace.invalidateLive()` + `S.live = null`，且**不能**用 `Trace.finish()` 替代（后者会清掉本轮 pending 缓冲，轨迹永久丢失，只有刷新才恢复）。见 §12.4。
14. **恢复暂存用户消息必须走 `renderUserBubble`** —— `S._pendingSubmit` 不带 `role`，喂给 `renderMessage` 会命中 `m.role || 'assistant'` 默认值，表现为「用户自己那句话画成助手气泡」且每重建一次多一条。见 §12.4。
15. **轮次号只能由引擎在 `node_run` 帧里给出** —— `round++` 必须在「节点进入」帧**之前**完成，running/done 两帧同号；录制器、前端 `trace.js`、刷新侧 `traceRounds` 一律优先采纳该字段，不得靠「入口节点名重出现」猜边界（意图路由画布入口只跑第 1 轮，猜不出 → 实时重复渲染、刷新摊平成一块）。见 §12.5。
16. **一次节点执行 = 一个 `round`** —— 历史行的轮次按 `parent_id || guid` 归组后取**组内最大值**（节点行与其输出行可能因事件时序拿到不同号）；只有整段 `round` 全为 0 才退回行序推导。见 §12.5。

---

## 19. 性能与已知隐患

| 级别      | 位置                           | 问题                                             | 影响                      |
| ------- | ---------------------------- | ---------------------------------------------- | ----------------------- |
| **高**   | `onDelta` `app.js:4588-4615` | 含 markdown 时每帧 `innerHTML = md(lv.text)` 整段重解析 | 长回复 O(n²)，token 密集时明显掉帧 |
| **中**   | `renderMessage` / `newLive`  | 消息节点永久驻留 DOM，无虚拟化/回收                           | 长会话（数百轮）DOM 膨胀，滚动与重排变慢  |
| **中**   | 内容流无内建重连                     | 依赖看门狗（20s 阈值）                                  | 断网后最长 20s 才感知，期间 UI 假死  |
| **低**   | `renderHistory` `:2810`      | `body.innerHTML=''` 全量清空                       | 频繁切会话有抖动；监听器随节点 GC，无泄漏；**会连带摘掉实时轨迹挂载点**（§12.4，已修）  |
| **低**   | `esc()` `:45` 不转义引号          | `data-lang` 属性理论可逃逸                            | 语言名来自 code fence，实际风险极低 |
| **低**   | `startTailWatchdog` `:2275`  | `setInterval` 全页生命周期不清理                        | 设计意图（单例幂等），可接受          |
| **已防护** | `pump` `:4433`               | 8MB 单帧上限                                       | 防止巨型 done 帧撑爆标签页        |
| **已防护** | `handleFrame` `:4472`        | try/catch 包单帧                                  | 坏帧跳过不杀 pump 循环          |

### 19.1 卡顿优化的验证通道：`e2e/run_ui_budget.sh`（工作量上界）

上表这类问题的固有难点是**性能优化天生无法证功能断言**：把「每 token 全量重写」改成「增量追加」，
`chat_rebuild` / `round_detail` 一句都不会红 —— 于是「优化过」可以是纯注释，甚至可以是反向劣化。
所以 J②③⑤ 之前先建了这条独立通道（`e2e/lib/ui_budget.js` 采集 + `e2e/verify_ui_budget.js` 断言）。

**踩实了才能定上界**（三条都是实测结论，不是推断）：

1. 无头 Chrome 的 rAF **不限帧**（实测 1.6s 跑 479 帧 ≈ 300fps），所以「改成每帧合并一次」在这里不构成节省，
   任何以**帧数**为分母的上界会把「每 token 一次」和「每帧一次」判成同形。分母只能用 **token 数**。
2. token 数要在**与被测代码无关的层**数：包住 `TextDecoder.prototype.decode`，按整行匹配 `^event:` 计数，
   再与假模型 `GET /__stats` 的发送数逐帧对齐（R1）。
3. `PerformanceObserver('longtask')` 在无头里恒不产出条目；唯一可用的时间通道是常驻 rAF 的**帧间隔**。

因此采集器计的是「真实开销的次数」：强制同步布局的几何读取（**按调用点栈归因**，只把每 token 热路径入口
直接造成的读取计入预算；归因键要洗掉 V8 的 `Object.`/`window.` 前缀，否则匹配不上会**空洞地通过**）、
整段 `textContent`/`innerHTML` 的读写次数与字符量、`appendChild` 的追加量、`querySelector` 按前缀分桶。
每条通道都配一组「人为制造已知开销 → 读数如实跟上」的对照组（C0–C7），因为守卫静默失明时所有上界会集体绿得干净。

**M7 变异逼出来的第六条通道**（最值得记的一条教训）：变异验证里有一项是「删掉每 token 上屏那一行，
断言应该红」。它**没红** —— 因为 `finishLive` 收尾会拿服务端 history 整帧重渲染，推理正文到那时才第一次
进 DOM，轮末再看一眼 DOM 自然什么都有。也就是说「轮末 DOM 有多少字」完全证明不了「流式过程画没画」，
而这正是 J② 要防的退化形态（流式形同虚设）。修法是加一条**会自己封口**的采样：传输层钩子收到 `done` 帧时
记 `performance.now()`，之前的采样峰值才算数（读 `TreeWalker` 的 `node.data`，不碰任何被包的 getter，
采集器不能自己成为被测开销）。峰值口径是「本轮增量」，打开采样时先记基线，免得上一轮残留的正文充数。

**修前基线（160 帧 reasoning  bursts，两次重跑读数一致）** 与 **修后**：

| 通道 | 修前 | 修后 | 上界口径 |
|---|---|---|---|
| `.rtext` 整段重写 | 321 次（2.01/帧） | 1 次 | ≤0.3×token+25 |
| `.rtext` 重写字符量 | 259,800 字 = 全文 157.6 倍（O(n²) 签名） | 1,650 字 = 全文 1 倍 | ≤1.5×最终长度+slack |
| `.tool-label` 重写 | 162 次 | 11 次 | 同上 |
| 热路径强制回流读取 | 648 次（4.05/帧） | 12 次 | ≤0.5×token+25 |
| 拖拽期画布节点查找 | 210 次（6 节点×30 次 mousemove） | 1 次 | 每次拖拽常数 |
| 松手后补做 | 0 次（漏检） | 6 次 = 节点数 | 必须等于节点数 |

三处修复与承重语句：**J②** `onReasoning` 改为 `appendChild(文本节点)` 增量上屏 + 乱码判定改用可累加的
`countMeaningful` 计数（避免每帧 `replace(/[^…]/g,'')` 复制全文）+ 折叠行标题变更才写；
**J③** `ChatScroll.scroll()` 不再直接读几何，改为 60ms 合并窗口内的单次 `applyScroll`，本轮收尾由
`finishLive` 调 `flushScroll()` 立即结算；**J⑤** 拖拽中 `renderEdges` 只重画连线，`markEdgeOverlaps`
跳过，松手时补做一遍并把结果刷新到侧栏。

每一条都做过变异验证（`python tmp/mutate_j235.py`，M1–M8）：注掉合并 → J③ 红；把检测搬回每帧 → J⑤ 红
**且** `TestStaticEdgeOverlapDetectionWired` 连带红；删掉上屏 → R2 红；重复追加 → 配套红。
修后全量回归 `bash e2e/run_all.sh`（22 套件）= 19 绿 / 3 红，三个红项与既有环境基线逐字一致
（`compaction_ledger` 10/1、`e2e_node_capability` 2、`round_detail` A1–A4/A8，见 `docs/agentloop-节点算法与优化评估.md`）。

---

## 20. 改进建议（按优先级）

| 优先级 | 建议                   | 说明                                                                                   |
| --- | -------------------- | ------------------------------------------------------------------------------------ |
| P0  | **流式 Markdown 增量渲染** | 只在「最后一个未完成块」上重解析，已稳定的块缓存为 DOM 节点；或按块（block）粒度 append 而非整段 innerHTML。可将 O(n²) 降为 O(n) |
| P1  | **长会话 DOM 虚拟化**      | 视口外消息折叠为占位节点，滚动到附近再展开；或提供「归档旧轮次」折叠                                                   |
| P1  | **看门狗阈值自适应**         | 20s 固定阈值在网络抖动时过长；可基于最近 N 个分块间隔动态估算                                                   |
| P2  | **`esc()` 补转义引号**    | 改为转义 `& < > " '`，彻底消除属性逃逸面                                                           |
| P2  | **代码块高亮**            | 引入轻量高亮或至少支持语言标签 + 复制按钮（成本可控）                                                         |
| P2  | **事件名版本协商**          | 前端启动时上报支持的事件版本，后端对未知事件降级为 notice，避免静默丢弃                                              |

---


## 附录 A：事件速查卡

```
【一级事件 · 直发，event: <name>】
  delta      {text}                        → onDelta          正文增量
  reasoning  {text}                        → onReasoning      推理增量
  error      {message}                     → onError          错误
  done       {ChatResult..., history[]}    → onDone → finishLive
  reset      {}                            → onReset          清空流式态（重连时）
  history    {history[]}                   → onHistory        权威历史（数量守卫后渲染）

【二级事件 · 封装帧，event: event，按 data.event 分发】
  tool_start         {id,name,args}
  tool_end           {id,name,ok,durationMs,ms,output,result}
  tool_delta         {index,id,name,arguments}      （前端不渲染）
  round              {round,max}
  notice             {text,detail,noticeId,taskId,keepLive}
  user_msg           {message:{role,content,source,sourceName,images,createdAt,kind,taskId}}
  round_ready        {traceId,sessionId,round}
  review_start       {taskId}
  review_done        {taskId,decision,reviewerName}
  review_error       {taskId,decision,reviewerName}
  text_loop_warning  {message,streak,round,model,worker}
  text_loop_abort    {message,streak}
  stagnation_warning {message,tool,streak,round}
  stagnation_abort   {message,tool,streak}
  stagnation_paused  {message,tool,streak}

【不存在的事件（常见误解）】
  content   → 实际是 delta
  tool_call / tool_result → 实际是 tool_start / tool_end
  plan      → 走 todo_write 工具卡片
  task      → 不在聊天区渲染，走 dock 的 session-tasks 面板
  usage     → 走独立上下文用量条（requestCtxUsageRefresh / loadCtxUsage）
```

---

## 附录 B：配置项

| 配置                   | 位置                          | 作用                             |
| -------------------- | --------------------------- | ------------------------------ |
| `SseIdleMs`          | `config.SseIdleMs()`        | 消费端空闲超时（秒），超时且非 producing 则关闭流 |
| `ResumeMaxWaitMs`    | `config.ResumeMaxWaitMs()`  | 消费端总时长上限（秒）                    |
| `ResumePollMs`       | `config.ResumePollMs()`     | 保活轮询间隔（秒），`max(1, ×1000)` 转毫秒  |
| `QueueMaxPerSession` | `ChatSessionManager.Submit` | 单会话排队上限，超限返回 409 `QUEUE_FULL`  |
| `EventOutputLimit`   | `default_agent.execTool`    | `tool_end` 输出裁剪长度              |
| `maxRounds`          | `runAgentLoop`              | 内置循环最大轮数                       |
| 并发上限                 | `sem` 容量                    | `max(4, NumCPU)`，仅限跨 worker 并行度；单 worker 恒为 1（`workerGates` `:426`）               |

---

*本文档基于源码逐行核查生成，行号对应 2026-09-11 工作区状态。修改相关代码后请同步更新行号引用。*
