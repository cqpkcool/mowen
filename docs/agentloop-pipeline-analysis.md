# 用户消息 → agentloop 全链路分析与优化方案

版本：v1 · 2026-09-10 · 状态：方案待评审

## 1. 目的与范围

对「用户发送一条消息 → 服务端调度 → agentloop 画布引擎漫游 → 结果回推前端渲染」的完整链路做一次结构化梳理，量化各环节开销，并给出可评审的优化方案。

**范围内**：`POST /api/ai/workers/:id/chat/stream` 提交与消费、`ChatSessionManager` 调度、`WorkerHandler.RunChat` 分派、`loop/services.Engine` 画布漫游、`LoopSession` 单步执行、`SessionOutputBus` 事件回推、前端 SSE 渲染。

**范围外**：工作室评审链细节（另有文档）、team 模块编排、背景任务。

## 2. 术语

| 术语 | 定义 |
|---|---|
| producer / consumer | 提交端（`POST /chat/stream` 带 message）与消费端（同路径不带 message、`Accept: text/event-stream`），是两个独立 HTTP 请求 |
| drain | 单个会话的消费协程主循环，负责 claim 并跑完该会话所有 pending 任务 |
| runOne | drain 内跑单个任务的流程：重建请求 → 落库用户消息 → 调引擎 |
| producing 窗口 | 总线上 (worker, session) 的事件可广播区间，由 drain 开启、评审链结束后关闭 |
| 节点漫游 | 引擎按画布出边顺序单路径推进：start → model → tools → branch → … → end |
| node_run | 单次节点执行的落库记录（`agentloop_node_runs` 表） |

## 3. 链路总览

| 步 | 参与者 | 动作 | 落库 |
|---|---|---|---|
| 1 | 前端 `submitStreaming` (app.js:3467) | 提交后 `ensureTail()` 再开 SSE | — |
| 2 | `ChatHandler.produceStream` (chat_handler.go:150) | `dispatcher.Submit` 写任务表 | tasks INSERT |
| 3 | `ChatSessionManager.drain` (:211) | 开 producing 窗口，`ClaimOldest` 循环 | tasks UPDATE |
| 4 | `runOne` (:358) | 重建请求、落库用户消息、下发 user_msg | messages + chat_log + Touch |
| 5 | `WorkerHandler.RunChat` (worker_handler.go:147) | 有画布走引擎，否则回退内置循环 | — |
| 6 | `Engine.startRun` (engine.go:124) | 取画布、校验、建会话、BuildContext | agentloop_runs INSERT |
| 7 | `Engine.runGraph` (engine.go:240) | 顺序漫游，每节点 `executeNode` | node_runs INSERT+UPDATE |
| 8 | `LoopSession.ModelStep` (loop_session.go:265) | 压缩 → 请求 LLM → 落库助手 | messages + round_trace + sampling |
| 9 | `SessionOutputBus` → SSE → 前端 `dispatch` (app.js:3894) | 事件广播，DONE 暂存至评审链结束 | — |

## 4. 实测现状（`.mowen/worker.db`，只读统计）

| 指标 | 实测值 | 说明 |
|---|---|---|
| `agentloop_runs` | 6 | 累计画布运行次数 |
| `agentloop_node_runs` | 111 | 单次运行最多 62 个节点执行 |
| 节点类型分布 | model 39 / tools 33 / branch 33 / start 6 | **branch 占 29.7%** |
| 运行终态分布 | running 4 / error 1 / aborted 1 | 4 条停在 running，未收敛 |
| `messages` : `chat_log` | 89 : 89 | 严格 1:1 双写 |
| `round_trace` | 38 条，单条最大 4.9 KB，合计 0.07 MB | 随上下文长度线性放大 |
| 数据库体积 | 22.68 MB | — |

## 5. 问题清单

| 编号 | 等级 | 问题 | 证据 |
|---|---|---|---|
| P-1 | 高 | branch 节点无产出（不调模型、不跑工具）却完整落库 node_runs，两次写 | 111 条里 33 条是 branch |
| P-2 | 高 | 每个节点执行 = `Create` + `Update` 两次同步写，串行叠加在单连接 SQLite 上 | engine.go:464, 485 |
| P-3 | 中 | 每落一条消息写三处：messages、chat_log、会话 Touch | sqlite_memory_store.go:169-175 |
| P-4 | 高 | `taskID` 是进程级单例字段，并发 drain 会把 A 会话的消息挂到 B 的任务上 | sqlite_memory_store.go:128 |
| P-5 | 中 | 取消信号靠 200ms 轮询，且只在节点边界检查；模型调用内部无法中断 | worker_handler.go:154-168 |
| P-6 | 中 | 调度槽全局 `max(4, NumCPU)` 个，跨会话共享；评审默认同步占槽 | worker_handler.go:119 |
| P-7 | 中 | 每次运行重建模型客户端；judge 节点每次新建独立 eval 会话与客户端 | loop_session.go:102；judge.go:32 |
| P-8 | 高 | 前端每个增量帧对整条消息重跑 Markdown 解析，长回复平方级 | app.js:3938-3942 |
| P-9 | 低 | 一次提交占用两条 HTTP 连接，握手窗口靠 `loadHistory()` 兜底 | app.js:3476-3483 |
| P-10 | 中 | 进程退出后运行记录停在 running，重启无收敛 | runs 表 4/6 running |
| P-11 | 中 | 每轮写一份全量上下文快照到 round_trace | default_agent.go:1074 |
| P-12 | 待验证 | judge/validate 的 eval 会话（id 前缀 `eval-`）未建会话行，落库可能撞外键 | 当前库无 eval 数据，未能证实 |

## 6. 优化方案

### O-1 branch 节点不落库 node_runs（对应 P-1）

改动：`executeNode` 对 `LoopNodeBranch`（以及 `start`）跳过 `NodeRuns.Create/Update`，仅在内存中完成路由；运行结束时按「访问过的节点序列」批量写一次。

| | 说明 |
|---|---|
| 优点 | 直接消除约 30% 的节点写；branch 本就无产出数据，写它只用于展示"走到了这里" |
| 缺点 | 前端运行详情对 branch 节点拿不到 node_run 记录，需按"访问序列"渲染或容错为未访问 |
| 风险 | 低。画布运行详情是可观测功能，不影响对话正确性 |
| 验收 | 单次 62 节点运行的写次数从 124 降到约 78；`run_team_chat` 等 E2E 全绿 |

替代方案对比：

| 方案 | 行为 | 代价 |
|---|---|---|
| A 完全不写 branch | 写最少 | 前端需改造 |
| B 结束时批量写 | 保留可观测性，写次数降为 1 批 | 需新增批量接口，异常中断时丢记录 |
| C 保持现状 | 无风险 | 30% 写放大持续 |

**推荐 A**（branch 是纯控制流节点，其轨迹可由 end 节点的访问序列推导）。

### O-2 节点记录改为单次写（对应 P-2）

改动：`executeNode` 先执行 Executor，再一次性 `Create` 带终态的记录，取消执行前的 Create 与执行后的 Update。

| | 说明 |
|---|---|
| 优点 | 节点写次数减半；实现局部，不改语义 |
| 缺点 | 执行中崩溃则该节点无任何记录（现状会留下 running 记录，可观测性略降） |
| 风险 | 低。`NodeRun.ID` 在构造时生成，Executor 只改内存字段 |
| 验收 | 单元测覆盖 `executeNode` 终态落库；前端运行详情展示不变 |

### O-3 消息落库合并与异步化（对应 P-3）

改动：先确认 `chat_log` 的全部消费方，若与 `messages` 完全等价则停写；`Touch` 改为每轮末一次而非每条一次。

| | 说明 |
|---|---|
| 优点 | 每消息写从 3 次降到 1 次；长任务工具密集时收益显著 |
| 缺点 | `chat_log` 可能有历史消费路径，删除前必须全量 grep 确认 |
| 风险 | 中。涉及数据完整性，需先做消费方盘点 |
| 验收 | 落库后 `messages` 与历史一致；`loadHistory`、`historyJsonByWorker` 行为不变 |

### O-4 任务归属改为会话级（对应 P-4）

改动：`MemoryStore` 的 `taskID` 从单字段改为 `map[sessionID]taskID`，`persist` 按消息所属会话取用。

| | 说明 |
|---|---|
| 优点 | 根治并发串号；改动集中在 `SqliteMemoryStore` 内部 |
| 缺点 | map 需随会话清理而回收，否则缓慢增长 |
| 风险 | 中。属于数据正确性修复，建议先加并发测试复现再改 |
| 验收 | 新增并发测试：两个 drain 各跑一个会话，断言消息 task_id 不交叉 |

### O-5 取消信号下传到模型调用（对应 P-5）

改动：`CancelRegistry` 暴露 channel，经 `RunOptions` → `NodeContext` → `AgentRequest` 传到模型客户端的 `context.Context`，使 `ChatStream` 可被取消。

| | 说明 |
|---|---|
| 优点 | 点停止后立刻断开上游，节省 token 与等待；去掉 200ms 轮询 goroutine |
| 缺点 | 客户端接口签名变更，涉及 `spi.ModelClient` 与其实现、测试桩 |
| 风险 | 中高。接口面广，需整体回归 |
| 验收 | 停止后 1 秒内上游连接断开；现有流式测试全绿 |

### O-6 调度分片（对应 P-6）

改动：调度槽由全局改为「每会话一槽 + 全局总量上限」，评审默认走 `reviewAsync`。

| | 说明 |
|---|---|
| 优点 | 会话间互不阻塞；评审不再抢占用户主任务的槽 |
| 缺点 | 全局总量仍需限制，否则进程内 goroutine 膨胀 |
| 风险 | 中。调度语义变化，需压测 |
| 验收 | 5 个会话并发提交，第 5 个不被前 4 个阻塞 |

### O-7 模型客户端复用（对应 P-7）

改动：按 `provider+baseUrl+model` 维度缓存客户端；judge/validate 的 eval 会话复用同一客户端，避免每次判定重建连接。

| | 说明 |
|---|---|
| 优点 | 消除回环判定中的反复握手；连接可复用 |
| 缺点 | 需处理配置变更时的失效与并发安全 |
| 风险 | 中。客户端生命周期管理变复杂 |
| 验收 | 多次判定的耗时不再含建连开销；长回环任务无连接泄漏 |

### O-8 前端增量渲染改造（对应 P-8）

改动：`onDelta` 改为「只在帧到达时把新文本追加到尾部，Markdown 解析按 rAF 节流（例如 60~100ms 一次）」，流式期间对已稳定段落不做重复解析。

| | 说明 |
|---|---|
| 优点 | 把长回复的渲染从平方级降到近似线性；长回复卡顿明显改善 |
| 缺点 | 需维护"已解析前缀"的边界，代码块跨帧时截断处理要小心 |
| 风险 | 中。只影响渲染，不影响数据；但边界 bug 会表现为排版错乱 |
| 验收 | 长回复（>5000 字）滚动流畅；E2E 视觉基线不回归 |

### O-9 提交与消费合并（对应 P-9）

改动：提交响应直接携带运行标识，消费端复用同一连接或由服务端保证事件不丢失。

| | 说明 |
|---|---|
| 优点 | 少一次握手，消除"已入队但无人监听"窗口 |
| 缺点 | 需调整 producer/consumer 的契约，前端改动面较大 |
| 风险 | 中高 |
| 验收 | 提交后立即收到首帧；弱网下不丢消息 |

### O-10 启动收敛孤儿运行（对应 P-10）

改动：服务启动时把超过阈值的 running 记录标记为 aborted（对齐 `ResumeAll` 对任务的既有处理）。

| | 说明 |
|---|---|
| 优点 | 实现小，消除脏数据；与 `ResetRunningToPending` 同构 |
| 缺点 | 无 |
| 风险 | 低 |
| 验收 | 重启后无长期 running 残留 |

### O-11 追踪快照降采样（对应 P-11）

改动：`round_trace.submitted_messages` 默认只存消息摘要（角色+长度+前 N 字符），全量快照改为开关控制。

| | 说明 |
|---|---|
| 优点 | 写放大与上下文长度解耦 |
| 缺点 | 排障时拿不到完整提交内容 |
| 风险 | 低。逐轮追踪面板主要用统计字段 |
| 验收 | 长任务下 trace 体积不随轮数线性增长 |

## 7. 实施顺序

| 期 | 方案 | 判据 |
|---|---|---|
| 一期（低风险、收益直接） | O-1、O-2、O-10、O-11 | 不触碰调度与接口，行为基本不变 |
| 二期（正确性） | O-4、O-3 | 需先补并发测试与消费方盘点 |
| 三期（结构性） | O-5、O-6、O-7 | 接口与调度变更，需完整 E2E 基线 |
| 四期（体验） | O-8、O-9 | 前端改造，独立发版 |

## 8. 回归基线

- 后端：`go test ./...`（含 `src/internal/loop`、`src/internal/chat`）。
- E2E：`bash e2e/run_all_baseline.sh`，当前基线 PASS=23 FAIL=0；注意不要并发跑两套基线。
- 手工：一次 30 步以上的长任务，观察停止响应、刷新续连、运行详情三处。
