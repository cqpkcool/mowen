# Worker Agent Loop 画布 —— 解决方案文档

> 目标：把 worker 的默认 agent loop 循环过程，变成 **worker 自身的画布属性**。画布节点/连线样式与「反思图」一致，但**多出判断/分支节点**用于控制流程。每个 worker **有且只有一份** agent loop 画布；创建 worker 时自动生成一份默认（内置）agent loop，用户可在画布上增删节点、连线、加判断节点，从而改变该 worker 的默认执行过程。

---

## 1. 关键定位（与反思图的本质区别）

| 维度 | 反思图（已有） | worker agent loop 画布（本方案） |
|---|---|---|
| 关系 | worker 下**可有多张**图，需选 `is_default` | worker **有且只有一份**画布（1:1） |
| 性质 | 挂在 worker 的"附加优化流程" | worker 的**自身属性**（描述它怎么干活） |
| 触发 | 跑完人的消息后自动接力 | **替代内置 `for` 循环**驱动单轮内部流程 |
| 节点 | start/middle/end（干活+反思） | start/model/tools/判断节点/end（可成环） |
| 编辑入口 | 反思图列表 → 编辑某图 | worker 编辑面板里的「agent loop 画布」分区 |

> **一句话**：反思图是"worker 干完活之后要不要再优化"，agent loop 画布是"worker 这一轮**怎么干**"——它是 worker 的固有属性，不是可选附件。

---

## 2. 现状

worker 的 agent loop 实现在 `src/internal/agent/impl/default_agent.go`：

- `runAgentLoop`（L204）：`for round := 1; round <= maxRounds` 单行 for 循环逐轮调 `runRound`。
- `runRound`（L308）→ `processResponse`（L360）→ `handleToolCalls`（L448）：隐式控制流「模型回复→(有工具则)执行工具→回灌→下一轮→(无工具则)停止」。
- 配置旋钮（只改"量"不改"形"）：`MaxLoopRounds` / `LoopThreshold` / `StagnationThreshold`（`src/internal/config/aimgmt.go`）。

worker 实体（`src/internal/dao/services/worker.go`）：`ID / Name / Role / SystemPrompt / ModelConfig / Mode / MemoryConfig / Config / WorkingDir / Enabled ...`。**当前没有描述 agent loop 流程的字段**——这正是本方案要补的"画布属性"。

---

## 3. 总体方案

agent loop 画布是 **worker 的一对一属性**，不引入"图列表"概念：

```
worker (workers 表)
  └── agentloop（1:1，worker_id 主键）
        ├── enabled / mode / max_iterations   // 画布级开关与边界
        ├── nodes[]   (start / model / tools / judge / branch / validate / end)
        └── edges[]   (带 seq，可成环；判断节点的出边带条件)
```

- **创建即默认**：`POST /workers` 建 worker 时，一并 seeds 一份内置默认 agent loop（即当前硬编码 loop 的图化表达），保证零配置行为与现状一致。
- **编辑即改属性**：在 worker 编辑面板的「agent loop 画布」里增删节点/连线，等价于修改该 worker 的循环过程。
- **运行即驱动**：worker 收消息后，若其 agentloop 启用且非空，调度器改走 `LoopEngine.AgentLoopForWorker(wid)`；否则回退 `DefaultAgent.Run`（内置 loop）。

---

## 4. 数据模型（复用反思图 Node/Edge 范式，但 1:1 于 worker）

新增 3 张表（节点/连线直接以 `worker_id` 关联，无需独立的"图"表清单）：

```sql
-- 画布实体（每 worker 一行，1:1）
CREATE TABLE worker_agentloop (
  worker_id       TEXT PRIMARY KEY,
  enabled         INTEGER NOT NULL DEFAULT 1,    -- 关闭则回退内置 loop
  mode            TEXT NOT NULL DEFAULT 'strict',-- strict=整图替代内置loop
  max_iterations  INTEGER NOT NULL DEFAULT 0,    -- 0=用 worker 的 MaxLoopRounds
  status          TEXT NOT NULL DEFAULT 'idle',
  layout_version  INTEGER NOT NULL DEFAULT 0,    -- 触发前端画布重新布局
  updated_at      INTEGER NOT NULL,
  CONSTRAINT fk_wal_worker FOREIGN KEY(worker_id) REFERENCES workers(id) ON DELETE CASCADE
);

-- 节点（phase / 控制点）；pos_x/pos_y=(0,0) 表示未定位，GET 时按拓扑自动布局（复用 R-78）
CREATE TABLE agentloop_nodes (
  id TEXT PRIMARY KEY,
  worker_id TEXT NOT NULL,
  type TEXT NOT NULL,             -- start/model/tools/judge/branch/validate/end
  order_no INTEGER NOT NULL DEFAULT 0,
  task_desc TEXT NOT NULL DEFAULT '',
  -- 与 worker 一致的能力覆盖（直接复用 reflect_nodes 字段语义）
  work_model_json TEXT NOT NULL DEFAULT '{}',
  work_role TEXT NOT NULL DEFAULT '',
  work_system_prompt TEXT NOT NULL DEFAULT '',
  work_mode TEXT NOT NULL DEFAULT '',
  work_memory_config_json TEXT NOT NULL DEFAULT '{}',
  work_config_json TEXT NOT NULL DEFAULT '{}',
  work_user_memory TEXT NOT NULL DEFAULT '',
  work_client_config TEXT NOT NULL DEFAULT '',
  -- 判断/校验参数（仅 judge/validate 节点用）
  enable_reflect INTEGER NOT NULL DEFAULT 0,
  reflect_role TEXT NOT NULL DEFAULT '',
  reflect_prompt TEXT NOT NULL DEFAULT '',
  reflect_model_json TEXT NOT NULL DEFAULT '{}',
  pass_score INTEGER NOT NULL DEFAULT 80,
  -- 判断节点的出边条件（JSON 表达式）；空=无条件走全部出边
  branch_cond_json TEXT NOT NULL DEFAULT '{}',
  pos_x INTEGER NOT NULL DEFAULT 0,
  pos_y INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL,
  updated_at INTEGER NOT NULL,
  CONSTRAINT fk_aln_worker FOREIGN KEY(worker_id) REFERENCES worker_agentloop(worker_id) ON DELETE CASCADE
);

-- 连线（可成环；seq 决定分叉时消费顺序，沿用 R-30 FIFO）
CREATE TABLE agentloop_edges (
  id TEXT PRIMARY KEY,
  worker_id TEXT NOT NULL,
  from_node TEXT NOT NULL,
  to_node TEXT NOT NULL,
  seq INTEGER NOT NULL DEFAULT 0,
  created_at INTEGER NOT NULL DEFAULT 0,
  CONSTRAINT fk_ale_worker FOREIGN KEY(worker_id) REFERENCES worker_agentloop(worker_id) ON DELETE CASCADE,
  CONSTRAINT fk_ale_from  FOREIGN KEY(from_node) REFERENCES agentloop_nodes(id) ON DELETE CASCADE,
  CONSTRAINT fk_ale_to    FOREIGN KEY(to_node)   REFERENCES agentloop_nodes(id) ON DELETE CASCADE
);

-- 运行记录（维度为"一次用户消息触发的整轮 loop"；可选项，先做骨架）
CREATE TABLE agentloop_runs ( ... 同 reflect_runs 字段语义，PK worker_id+run_id ... );
CREATE TABLE agentloop_node_runs ( ... 同 reflect_node_runs ... );
CREATE TABLE agentloop_validations ( ... 判定留痕，对标 reflect_reflections ... );
```

> 1:1 意味着**没有** `is_default`、没有"图列表"、没有"复制图"——只有当前 worker 这一份画布。

---

## 5. 节点类型（多出"判断/分支"节点）

| 类型 | 作用 | 与反思图差异 |
|---|---|---|
| `start` | 循环入口：注入 system prompt / 预处理用户消息 | 同反思 start |
| `model` | 调 LLM 生成回复（复用 `buildChatRequest` + 流式/同步） | 同反思"干活" |
| `tools` | 执行回复中的工具调用（复用 `handleToolCalls` + 既有护栏） | 同反思"干活" |
| `judge` | **判断节点**：依据上一步结果产出判定（pass/fail/分数/字段），驱动分支 | **反思图无，本方案新增** |
| `branch` | **分支节点**：按 `branch_cond_json`（标签匹配/分数阈值/工具结果字段/文本正则）选一条出边 | **反思图无，本方案新增** |
| `validate` | 校验闸门：不通过则回到上游（如 `model`）重做，通过则放行下游 | 同反思 validate 语义 |
| `end` | 循环出口：产出最终答案并停止 | 同反思 end |

**判断节点的边界价值**：内置默认图是直线 `start→model→tools→(回环)→end`；用户可在 `model` 后插入 `judge`+`branch`，例如"模型自评不合格→回到 model 重做 / 合格→end / 调用了危险工具→走人工确认分支"。这正是"多出判断节点能控制流程"的含义。

---

## 6. 执行引擎（替代 for 循环）

新建 `src/internal/loop/services/engine.go`，复用反思引擎的 FIFO 队列遍历（`runGraph` L281 的 `for head:=0; head<len(queue); head++` + `outEdges` 推进），但语义从"串行流水线"变为"可回环的状态机"。

### 6.1 遍历核心
```
al := 加载 worker 的 agentloop（nodes/edges）   // 1:1，无"找默认图"
state := { messages, lastResponse, calls, startTime, guard }
queue := [start 节点]
for head := 0; head < len(queue); head++ {
    if mustAbort(cancelCh, ...) { break }
    node := nodeByID[queue[head]]
    outcome := executeNode(node, state, ...)
    outs := outEdges(node)
    if node.type == judge/branch {
        outs = filterByCondition(outs, state)   // 只走命中条件的出边
    }
    for _, ed := range outs { queue = append(queue, ed.toNode) }  // 分叉克隆会话(同 R-41)
}
```

### 6.2 单节点执行
- `start`：注入 worker 的 SystemPrompt/ModelConfig 到 `state.messages`。
- `model`：复用模型调用 + 用量累计，写 `state.lastResponse`。
- `tools`：复用 `handleToolCalls` 全流程（打转/停滞/暂停工具/取消），结果回灌 `state.messages`。**所有既有安全护栏（目录穿越 RISK-1、SSRF、workingDir）原样保留，禁止在画布里开放绕过开关**。
- `judge`：产出 `{pass, score, issues}` 落 `agentloop_validations`，供 `branch` 路由。
- `branch`：读 `branch_cond_json`，匹配 `state` 后只把命中出边入队。
- `validate`：不通过则把上游 `model` 节点重新入队（受 `max_iterations` 限），通过则放行。
- `end`：把当前 `state.lastResponse` 作为最终答案，停。

### 6.3 防死循环（必备）
1. **迭代上限**：图级 `max_iterations`（0→回落 `MaxLoopRounds`）；每进一次 `model` `calls++`，达上限强制走最近 `end`。
2. **护栏保留**：停滞检测、文本空转检测、工具打转阈值全部沿用 `default_agent.go` 既有实现，作为兜底中止。
3. **终止可达校验**：保存画布时检查"从 start 出发有限步内可达某 end"，否则拒绝保存（允许环但要求终止可达；沿用反思 R-3/R-4 校验范式）。

### 6.4 默认与回退
- worker 创建时 seeds 内置图：`start→model→tools→(回环 model)→(无工具)end`，等价于现状硬编码 loop。
- 调度器：`LoopEngine.AgentLoopForWorker(wid)` 命中（启用且非空）→ 图驱动；否则 `DefaultAgent.Run` 现状不变。

---

## 7. REST API（singular，挂在 worker 下，无图列表）

新增 `src/internal/web/handler/loop_handler.go`，路径以 worker 为根、**单数 agentloop**：

```
GET    /api/ai/workers/:wid/agentloop                      # 取该 worker 画布(nodes+edges+meta)
PUT    /api/ai/workers/:wid/agentloop                      # 整体更新(meta/nodes/edges 增量或整体)
POST   /api/ai/workers/:wid/agentloop/nodes                # 增节点
PUT    /api/ai/workers/:wid/agentloop/nodes/:nid           # 改节点
DELETE /api/ai/workers/:wid/agentloop/nodes/:nid           # 删节点
POST   /api/ai/workers/:wid/agentloop/edges                # 增连线
PUT    /api/ai/workers/:wid/agentloop/edges/:eid           # 改连线(条件/seq)
DELETE /api/ai/workers/:wid/agentloop/edges/:eid           # 删连线
POST   /api/ai/workers/:wid/agentloop/reset                # 恢复内置默认画布
GET    /api/ai/workers/:wid/agentloop/runs                 # 运行历史(可选)
POST   /api/ai/workers/:wid/agentloop/run                  # 试跑(可选)
```

> 注意：**没有** `loop-graphs` 列表、`is_default`、`/copy`、`/default`——因为 1:1 唯一。

---

## 8. 前端画布（复用 reflection.js 范式，内嵌 worker 编辑面板）

新建 `src/internal/web/static/agentloop.js`，平移 `reflection.js`（1427 行）画布范式，但**挂载点不同**：

- **入口**：worker 编辑面板（员工编辑 UI）里新增「agent loop 画布」分区/tab，与 worker 的其它属性（模型/人设/工具）并列；不是独立列表页。
- **画布交互**：节点拖拽、`reloadCanvas()`（单独 GET 画布 → 后端 `ApplyDefaultPositions` 再 render，**绝不能用列表缓存坐标**，踩过反思图 R-78 坑）、连线绘制（from 端口→to 节点）、判断节点的出边可点选条件。
- **节点调色板**：在反思图节点类型基础上**多出 judge / branch / validate** 三类判断/分支节点，UI 上以不同色块/图标区分。
- **运行追踪**：试跑时节点高亮（working/passed/judging/branched/error），详情复用可折叠 JSON 视图（`bindJsonViewer`）。
- **复用约定**：`app.js` IIFE 局部变量须挂 `window`（`api/esc/toast/fail/cmField/API_WORKER/selectWorker`）供 `agentloop.js` 复用；改动 `web/` 同步 `target/classes/web/`，且 `go build` 重新打包（go:embed）。

---

## 9. 创建 worker 时的默认 agent loop（种子）

在 worker 创建路径（`worker` handler / `dao/services/worker.go` 的 create）追加：

1. 插入 `worker_agentloop` 行（`enabled=1, mode='strict'`）。
2. 插入内置节点集：`start` → `model` → `tools`（tools 出边回指 model，受 max_iterations 限）→ `end`（model 无工具时出边到 end）。
3. 坐标由后端 `ApplyDefaultPositions` 拓扑铺开（或种子时直接给默认坐标）。

> 用户删除全部节点/连线后，提供 `POST .../agentloop/reset` 一键恢复内置默认画布。

---

## 10. 分阶段实施建议

| 阶段 | 范围 | 风险 |
|---|---|---|
| **P0 骨架** | `worker_agentloop`+`agentloop_nodes`+`agentloop_edges` 三表 + DAO + CRUD 路由 + 画布增删改查（不含执行）；创建 worker 时 seeds 默认画布 | 低 |
| **P1 内置图 + 回退** | 调度器按 worker 的 agentloop 选择 `LoopEngine` 或 `DefaultAgent`；无图/关闭则回退；cassette 基线 diff 门禁保证行为一致 | 中 |
| **P2 引擎核心** | `executeNode` 实现 `start/model/tools/end` + FIFO 回环 + `max_iterations` 边界 + 护栏保留 | 中 |
| **P3 判断节点** | `judge` / `branch` / `validate` 分支条件 + 校验留痕 | 中高 |
| **P4 前端追踪** | worker 面板内画布、判断节点 UI、试跑高亮、reset | 低 |

---

## 11. 风险与开放问题

- **行为一致性**：内置图必须 100% 复刻 `runAgentLoop` 可观测行为（同消息同模型输出逐字节一致）。建议 P1 起用 cassette（`e2e/lib/cassette.js`）做基线 diff 门禁。
- **取消/性能**：`out.Cancelled()` 检查须覆盖每个节点入口（沿用 `mustAbort` 范式），回环里取消信号不能失效。
- **安全不降级**：`tools` 节点必须复用 `handleToolCalls` 全流程（RISK-1 目录穿越、SSRF、workingDir），**禁止**画布开放"绕过护栏"开关。
- **配置旋钮去留**：`MaxLoopRounds` 等在图模式下以图级 `max_iterations` 为准，无图时回落 worker 全局配置。
- **定位清晰**：同屏有「worker agentloop 画布」与「反思图」两处流程编辑，前端须在文案/图示上区分"单轮怎么干" vs "干完怎么优化"。

---

## 12. 复用清单（落到具体文件）

| 复用项 | 源（已有） | 目标（新增/改动） |
|---|---|---|
| Node/Edge 实体范式 | `src/internal/reflect/dao/entities.go` | `src/internal/loop/dao/entities.go` |
| 拓扑自动布局 | `src/internal/reflect/dao/layout.go` | 直接复用（同签名） |
| DAO 接口形态 | `src/internal/reflect/dao/{sqlite,store}.go` | `src/internal/loop/dao/`（以 worker_id 关联，非 graph_id） |
| FIFO 队列遍历 | `src/internal/reflect/services/engine.go:281` | `src/internal/loop/services/engine.go` |
| 模型调用/工具执行 | `src/internal/agent/impl/default_agent.go` | 直接调用（不重写） |
| 判定逻辑 | `src/internal/reflect/services/judge.go` | `judge` 节点复用 |
| 路由形态 | `src/internal/web/handler/reflection_handler.go` | `src/internal/web/handler/loop_handler.go`（singular，挂 worker 下） |
| 画布交互 | `src/internal/web/static/reflection.js` | `src/internal/web/static/agentloop.js`（内嵌 worker 面板，多判断节点） |
| 表声明 | `src/internal/dao/embed/schema-unified.sql`（L367+） | 追加 `worker_agentloop` / `agentloop_nodes` / `agentloop_edges` 等 |
| worker 创建种子 | `src/internal/dao/services/worker.go` | 创建时一并 seeds 默认 agentloop |
