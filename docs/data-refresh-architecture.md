# 数据刷新机制（事件驱动 SSE 推送）

> 适用范围：mowen-go 前端（go:embed SPA，`src/internal/web/static/`）与服务端状态推送层。
> 关联需求：消除前端对 `reviewers` / `reviewer-runs` / `session-tasks` / `background-tasks` 的定时轮询，改为「仅切换 worker 时主动刷新一次 + 其余时间由服务端事件推送」。

---

## 1. 背景与问题

早期前端用 `setInterval` 周期性轮询以下接口，制造大量无谓请求：

| 面板 | 轮询接口 | 频率 |
|------|----------|------|
| 评审委员会（委员会 dock 段） | `GET /api/ai/workers/:wid/reviewers`、`GET .../reviewer-runs` | 定时 |
| 会话任务 | `GET /session-tasks?sessionId=...` | 定时 |
| 后台任务 | `GET /background-tasks` | 定时 |

弊端：数据未变化也在刷；多面板叠加放大请求量；页面切换/断网时轮询逻辑脆弱。

---

## 2. 目标

1. **无轮询**：除「切换 worker」这一主动动作外，前端不再有任何定时拉取数据的定时器。
2. **服务端驱动**：仅当服务端相关数据真正发生变化时，才通过一条 SSE 长连接把变更推给客户端。
3. **数据内联**：推送的事件直接携带最新数据（`payload`），前端收到后无需再发 GET 请求。
4. **生产-消费模型**：服务端内部用事件总线（`WebEventBus`）解耦「数据变更点」与「SSE 推送」。

---

## 3. 架构总览

```
数据变更点（handler / service / bg store）
        │  Publish(WebEvent{Type, WorkerID, SessionID, Payload})
        ▼
   WebEventBus  (common.WebEventBus，生产-消费)
        │  Subscribe()  ──►  channel (buf=64)
        ▼
 StatusStreamHandler.stream()   (每条 /status-stream 连接一个 goroutine)
        │  收到事件 → 先推 status 快照 → 再推同名数据事件（含 payload）
        ▼
   浏览器 EventSource('/api/ai/workers/status-stream')
        │  addEventListener('reviewers'|'reviewer_runs'|'session_tasks'|'background_tasks', onStatusDataEvent)
        ▼
   onStatusDataEvent → 面板展开 / 会话匹配时，用 payload 直接渲染
```

- **唯一长连接**：`/api/ai/workers/status-stream`。全页生命周期，由 `EventSource` 内置指数退避重连。
- **初始快照**：连接建立即推一帧 `status`（所有 worker 的 busy/running/pending/runningSessions），消除刷新后状态竞态与闪烁。
- **keepalive**：每 5s 发一帧 SSE 注释帧，兜底连接活性；前端另有 content-stream 假死看门狗（`_tailWatchdog`，仅监控内容流，非数据轮询）。

### 3.1 时序图（sequence）

```mermaid
sequenceDiagram
    autonumber
    actor U as 用户/前端
    participant FE as app.js (EventSource)
    participant SS as StatusStreamHandler
    participant BUS as WebEventBus
    participant H as 数据变更点<br/>(handler/service/bg)
    participant DAO as DAO / 业务存储

    Note over U,FE: 切换 worker（唯一主动拉取）
    U->>FE: selectWorker(wid)
    FE->>H: GET reviewers / session-tasks / background-tasks（一次性全量基线）
    H-->>FE: 数据（render）
    FE->>SS: new EventSource('/api/ai/workers/status-stream?workerId=wid')
    SS-->>FE: event:status（初始快照：各 worker 忙闲/排队/运行会话）

    Note over H,FE: 此后服务端驱动，无前端轮询
    H->>DAO: 数据变更（增删改/toggle/触发评审/任务完成…）
    H->>BUS: Publish(WebEvent{Type, WorkerID, SessionID, Payload?})
    BUS->>SS: 转发事件（非阻塞，慢则丢弃）
    SS->>SS: attachPayload() 组装最新数据
    SS-->>FE: event:status（先推状态快照）
    SS-->>FE: event:<type>（含 payload：reviewers/runsView 或 tasks）
    FE->>FE: onStatusDataEvent → 面板展开/会话匹配？
    alt payload 非空
        FE->>FE: 直接用 payload 渲染（不再发 GET）
    else payload 缺失（降级）
        FE->>H: GET 对应接口拉取
        H-->>FE: 数据（render）
    end
```

> 关键不变量：**除 `selectWorker` 的一次性基线外，前端没有任何定时器拉取上述四类数据**；所有后续刷新都来自服务端经 SSE 推送的事件。

---

## 4. 事件类型与 Payload 结构

事件体统一为 `{type, workerId?, sessionId?, payload?, ts}`。

| 事件名（SSE `event:`） | 触发时机 | Payload（非空时） |
|------------------------|----------|-------------------|
| `status` | 任意数据变更后总是先推一帧状态快照 | 无（前端用 `applyStatusSnapshot`） |
| `reviewers` | 评审员增/删/改/toggle/清空/自动生成 | `{ reviewers:[...], runsView:{ runs, decisions, currentTaskId } }` |
| `reviewer_runs` | 触发/清除评审跑次、移除周期 | 同上（`buildCommitteePayload` 复用） |
| `session_tasks` | 会话任务提交/取消/删除 | `{ tasks:[...] }`（`reviewCycleStatus`/`reviewCycleRound` 已附） |
| `background_tasks` | 后台任务 拒绝启动/启动/完成/终止 | `{ tasks:[...] }` |

> `Payload` 由服务端在 `StatusStreamHandler.attachPayload` 中组装，复用各 handler 既有的 DAO 查询逻辑。若 DAO 未注入或查询失败，`Payload` 为空，前端回退到 GET 拉取（兼容降级）。

---

## 5. 服务端发布点清单

所有发布都走 `WorkerHandler.PublishEvent`（nil-safe：handler 或 bus 为空时静默返回）。

| 文件 | 发布点 | 事件 |
|------|--------|------|
| `web/handler/review_handler.go` | addReviewer / updateReviewer / toggle / remove / clear | `EventReviewers` |
| `web/handler/review_handler.go` | trigger / clearCycles / clearReviewerRuns / removeCycle | `EventReviewerRuns` |
| `web/handler/review_auto_reviewers.go` | 自动生成 / 清空评审员 | `EventReviewers` |
| `web/handler/task_handler.go` | submitTask / cancel | `EventSessionTasks` / `EventStatus` |
| `web/handler/task_handler.go` | 提交/取消（带 session） | `EventSessionTasks` + `EventStatus` |
| `web/handler/worker_query_handler.go` | deletePending / deleteSessionTask | `EventSessionTasks` |
| `review/impl/review_service.go` | `emitReviewerRuns`（状态变更） | `EventReviewerRuns` |
| `chat/chat_session_manager.go` | 会话状态变化 | `EventStatus` / `EventSessionTasks` |
| `bg/impl/in_memory_background_store.go` | 拒绝启动 / Start 插入 / 完成 goroutine / Kill | `EventBackgroundTasks` |

注入链路：`main.go` 创建 `common.NewWebEventBus()` → 经 `bg.SetEventBus(events)` 注入后台任务 store，并经 `web.Deps.EventBus` 注入 `WorkerHandler`（`factory.go` 中 `NewWorkerHandler(..., events)`）。

---

## 6. 前端消费逻辑

- **连接建立**：`ensureStatusStream()`（`app.js:2271`）创建 `EventSource(API+'/status-stream')`，注册 `status` 与四个数据事件监听。
- **事件分发**：`onStatusDataEvent`（`app.js:2296`）：
  - 先按 `workerId` / `sessionId` 过滤（全局连接只关心当前 worker / 当前会话）。
  - 面板未展开（委员会 / 后台任务 dock 段 collapsed）则跳过，避免无谓渲染。
  - `payload` 非空 → 直接调用渲染函数；为空 → 回退 `cmLoadReviewers()` / `loadSessionTasks()` / `loadBackgroundTasks()`。
- **共享渲染**：`cmApplyCommitteeData(list, runsView)`（`app.js:7379`）同时被 GET 路径（`cmLoadReviewers`）与 SSE payload 路径复用，保证两条路径渲染一致。

### 仅有的主动拉取（非轮询）
- **切换 worker**：`selectWorker` 内调用一次 `loadCommittee()` / `loadSessionTasks()` / `loadBackgroundTasks()` 拉全量，作为该 worker 的基线。
- **payload 缺失降级**：见上。
- **用户手动刷新按钮**：`#btnReloadPending`、委员会 refresh 按钮、后台任务 refresh 按钮（用户显式触发，非定时器）。

> 校验结论：前端已无任何对以上四类数据的 `setInterval` 轮询；唯一残留的 `setInterval`（`_tailWatchdog`，`app.js:2249`）仅监控内容流假死并重连，与数据拉取无关。

---

## 7. 运行时验证

脚本 `e2e/verify_sse_payload.js` 自动化验证内联 payload 生效：

```bash
# 1) 启动服务（临时数据目录、空闲端口）
ROOT="D:/tmp/verify_sse_run"; mkdir -p "$ROOT"
env -u HTTP_PROXY -u HTTPS_PROXY \
  ./mowen-go-test.exe --rootDir="$ROOT" --port=18139 & SRVPID=$!

# 2) 等待就绪
curl -s --noproxy '*' -o /dev/null -w '%{http_code}' http://127.0.0.1:18139/api/ai/workers

# 3) 跑验证（建 worker → 开 SSE → 加评审员 → 断言 payload）
node e2e/verify_sse_payload.js 18139
# 期望输出：PASS: SSE 内联 payload 生效，前端无需再发 GET

# 4) 收尾
kill $SRVPID
```

验证脚本断言要点：收到 `event: reviewers` 且 `payload.reviewers` 数组长度≥1、`payload.runsView` 含 `currentTaskId/decisions/runs`。

---

## 8. 如何扩展一种新数据变更

1. 在 `common/event_bus.go` 增加 `EventXxx WebEventType` 常量（如需内联数据，定义好 `Payload` 结构）。
2. 在 `StatusStreamHandler.attachPayload` 增加 `case common.EventXxx:` 分支，组装对应 payload（复用既有 DAO）。
3. 在 `pushDataEvent` 中无需改动——它已统一处理 `payload` 透传。
4. 在 `app.js` 的 `ensureStatusStream` 监听列表与 `onStatusDataEvent` 分发中增加对应处理；若有专属面板，新增一个渲染函数并可复用「面板展开才刷新」守卫。
5. 在数据变更点调用 `h.owner.PublishEvent(common.WebEvent{Type: common.EventXxx, WorkerID: ..., Payload: ...})`。

---

## 9. 设计约束与边界

- **非阻塞发布**：`WebEventBus.Publish` 中订阅者若来不及消费（channel 满），事件被丢弃而非阻塞生产者；SSE 初始快照与后续事件兜底，丢失单帧可接受。
- **无持久化**：事件总线只服务在线连接，不重放历史；页面刷新由初始 `status` 快照补齐。
- **线程安全**：`Subscribe` / `Unsubscribe` / `Publish` 均可并发；每条 SSE 连接 `defer Unsubscribe` 防 goroutine 泄漏。
- **连接过滤**：`?workerId=xxx` 时连接只处理该 worker 事件；未绑 worker 的事件（如后台任务默认只带 sessionId）保守放行，由前端二次过滤。
- **静态资源变更**：任何前端/CSS/JS 改动需 `go build -o mowen-go-test.exe ./src/cmd/server` 重新打包（go:embed）才生效。
