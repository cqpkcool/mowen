# team 模块技术设计（mowen-go，移植自 mowen-chatroom）

> 单一事实来源：本文件为 mowen-go `team` 模块的设计与实施权威说明。
> 来源仓库：`D:/dev/gencode/workspace/agent/grok/mowen-chatroom`（Java，`ai-employees` / `ai-teams` 模块）。
> 前端骨架来源：`mowen-chatroom/docs/ui/employee-panel.md`、`employee-create-edit.md`、`employee-directory.md`（员工面板四段式 + 工具条「员工/团队」切换 + 员工配置弹窗 4 分类 + 工作目录浏览器）。

## 0. 背景与范围

mowen-chatroom 中「AI 员工」≈ mowen-go 的 **worker**（实体字段与 API 形态一一对应，`/api/ai/employees` ↔ `/api/ai/workers`）。「团队（team）」是在一组员工/worker 之上的编排层：团队有成员（members）、管理者（manager）、任务（task，经管理者 function-calling 分解 → 并行派发 → 收尾审查）。

mowen-go 现状审计：
- `workers` 模块已完整（CRUD + chat + task）。
- **不存在** `IOrchestrationDao` / 编排引擎 → team 的「管理者 function-calling 分解」能力为零，需从零构建。
- `schema-unified.sql` 无 `team*` 表。

结论：分两期。

| 期 | 内容 | 是否本期 |
|---|---|---|
| **Phase 1** | Team 实体 + `team_member`（worker_id）+ CRUD + 成员管理（增/删/列/设管理者）+ 前端「团队」面板（复用 worker 卡片 .layout） | ✅ 本期 |
| **Phase 2** | 团队编排对话（manager 经 function-calling 分解任务 → 派发给成员 worker → 收尾审查）、Job/子任务/结果/消息观测 | ⏸ 后续（依赖编排引擎，单独立项） |

本文件只规定 **Phase 1**；Phase 2 仅占位，不在本期实施。

---

## 1. 实体模型（Go）

### 1.1 Team（`internal/team/model.go` 或并入 `dao/services`）

| 字段 | 类型 | 说明 | 对应 Java `AiTeam` |
|---|---|---|---|
| ID | string | 主键，UUID | `id` |
| Name | string | 团队名，**UNIQUE**，必填 | `name` |
| Description | string | 简介 | `description` |
| SystemPrompt | string | 团队级 system prompt（管理者编排时注入） | `system_prompt` |
| ManagerWorkerID | string | 管理者 worker id；空时首个加入成员自动推举 | `manager_employee_id` |
| CreatedAt | int64 | 毫秒时间戳 | `created_at` |
| UpdatedAt | int64 | 毫秒时间戳 | `updated_at` |

### 1.2 TeamMember（`internal/team/model.go`）

| 字段 | 类型 | 说明 | 对应 Java `TeamMember` |
|---|---|---|---|
| TeamID | string | 外键 → teams.id（ON DELETE CASCADE） | `team_id` |
| WorkerID | string | 外键 → workers.id（ON DELETE RESTRICT） | `employee_id` |
| RoleInTeam | string | 团队内角色描述 | `role_in_team` |
| Priority | int | 派发优先级，大者优先 | `priority` |
| JoinedAt | int64 | 加入时间戳 | `joined_at` |

复合主键 `(team_id, worker_id)`。

> 命名对齐 mowen-go 既有约定：实体字段用 `WorkerID`（非 `EmployeeID`），表列用 `worker_id`（非 `employee_id`）。

---

## 2. 数据库 Schema（`dao/embed/schema-unified.sql` 追加）

```sql
CREATE TABLE IF NOT EXISTS teams (
    id                TEXT PRIMARY KEY NOT NULL CHECK(id <> ''),
    name              TEXT NOT NULL UNIQUE,
    description       TEXT,
    system_prompt     TEXT,
    manager_worker_id TEXT,
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS team_members (
    team_id     TEXT NOT NULL,
    worker_id   TEXT NOT NULL,
    role_in_team TEXT,
    priority    INTEGER NOT NULL DEFAULT 0,
    joined_at   INTEGER NOT NULL,
    PRIMARY KEY (team_id, worker_id),
    FOREIGN KEY (team_id)  REFERENCES teams(id)      ON DELETE CASCADE,
    FOREIGN KEY (worker_id) REFERENCES workers(id)   ON DELETE RESTRICT
);

CREATE INDEX IF NOT EXISTS idx_team_members_worker ON team_members(worker_id);
```

> 遵循 mowen-go schema 规范：**追加语句禁内联 `--` 注释**，索引独立建。

---

## 3. DAO 接口与实现

### 3.1 `internal/team/dao.go`（接口，参考 `dao/services` 既有风格）

```go
type TeamDao interface {
    Save(t *Team)
    Update(t *Team)
    Delete(id string)
    FindByID(id string) *Team
    FindAll() []*Team
    ExistsByName(name string) bool
    ExistsByID(id string) bool
}

type TeamMemberDao interface {
    Save(m *TeamMember)
    Delete(teamID, workerID string)
    Find(teamID, workerID string) *TeamMember
    ListByTeam(teamID string) []*TeamMember   // ORDER BY priority DESC, joined_at ASC
    ListByWorker(workerID string) []*TeamMember
    Exists(teamID, workerID string) bool
}
```

### 3.2 实现（`internal/team/impl/`）
- 复用 mowen-go 既有 SQLite 单连接约定（`rows.Next` 内禁 Exec/QueryRow）。
- `Save` 用 `INSERT ... ON CONFLICT(id) DO UPDATE`（teams）/`ON CONFLICT(team_id,worker_id) DO UPDATE`（members）。
- `Delete(team)` 级联删除 `team_members`（或依赖 FK CASCADE + 单连接顺序删）。
- 单测：`impl/team_dao_test.go` 覆盖「唯一名冲突」「成员复合 PK 幂等 upsert」「删团队级联删成员」「worker 被引用时 RESTRICT 拦截」。

---

## 4. Service 层（`internal/team/services/`）

`TeamService`：
- `Create(body)`：校验 name 非空；生成 UUID；`ManagerWorkerID` 留空时首个成员推举（成员管理在 addMember 时处理）。
- `List()` / `Get(id)` / `Update(id, body)` / `Delete(id)`。
- `AddMember(teamID, workerID, role, priority)`：校验 worker 存在（`workers` 表）；若 team.ManagerWorkerID 为空且为首个成员 → 自动设管理者。
- `RemoveMember(teamID, workerID)`：若移除的是管理者且仍有其他成员 → 推举剩余 priority 最高者；无成员则 manager 置空。
- `SetManager(teamID, workerID)`：workerID 必须已是成员。
- `ListMembers(teamID)`：返回成员 + `manager` 标记。

> 与 worker 模块交互通过既有的 worker DAO（只读校验 `workers.id` 存在），不耦合 worker 业务。

---

## 5. Handler 路由（`internal/team/handler/`）

注册到 `services.Router`，路径基座 `/api/ai/teams`（与 mowen-chatroom 对齐；mowen-go workers 用 `/api/ai/workers`，二者并列）。

| 方法 | 路径 | 行为 | 对应 Java |
|---|---|---|---|
| POST | `/` | 创建团队 | `create` |
| GET | `/` | 团队列表（summary） | `list` |
| GET | `/:id` | 团队详情 | `get` |
| POST | `/:id/update` | 更新 | `update` |
| POST | `/:id/delete` | 删除 | `delete` |
| POST | `/:id/members` | 加成员 `{workerId, roleInTeam, priority}` | `addMember` |
| POST | `/:id/members/remove` | 移除成员 `{workerId}` | `removeMember` |
| GET | `/:id/members` | 成员列表（含 manager 标记） | `listMembers` |
| POST | `/:id/manager` | 设管理者 `{workerId}` | `setManager` |
| POST | `/:id/chat` | **Phase 2** 占位：返回 501 或明确「编排未实现」 | `chat` |
| POST | `/:id/chat/stream` | **Phase 2** 占位 | `chatStream` |

> Phase 2 占位端点不接编排引擎，仅返回结构化「未实现」错误，避免前端调用悬空；待编排引擎就绪后补齐。

路由注册范式与 mowen-go 其他 handler 一致：`r.Get("/api/ai/teams", h.list)` 等；`delete` 用 `r.Delete`（技术栈锁定 `services.Router` + `r.Delete`）。

---

## 6. 前端（复用 worker/employee .layout）

总体布局沿用 `employee-panel.md` 的**四段式**：标题栏 / 工具条 / 面板区 / 状态栏。

### 6.1 工具条切换
- 工具条新增两个图标按钮「员工」「团队」（与 mowen-chatroom 一致）。
- 点击「团队」→ 显示 `#panel-teams`（左：团队列表侧栏；右：团队详情/对话区），隐藏 `#panel-employees`；反之亦然。
- 当前激活项高亮（强调色下划线）。

### 6.2 团队列表侧栏（复用 worker 卡片 .layout）
- 结构同 worker 列表：搜索框 + 「+」新建 + 卡片列表（`.wx-item`：彩色圆形头像首字 / 名称 / 简介 / 成员数 / 管理者标记 / hover 删除「×」/ `.active` 高亮）。
- 空态：「还没有团队」+「+ 新建团队」；搜索无匹配：「没有匹配的团队」。

### 6.3 团队配置弹窗（复用员工弹窗 4 分类骨架）
- 左栏分类：**基础信息**（名称*、简介、管理者选择）、**系统提示词**（团队级 system prompt textarea）。本期不含「模型配置/记忆/工作目录」（团队不持有独立模型配置，复用成员 worker 的）。
- 底部「取消」+「保存」。
- 保存：新建 `POST /api/ai/teams`；编辑 `POST /api/ai/teams/:id/update`。

### 6.4 团队成员管理 UI
- 团队详情区：成员列表（头像 + 名称 + 角色 + 优先级 + 「设为管理者」/「移除」按钮）+ 「+ 添加成员」弹窗（从现有 worker 列表选择，填 roleInTeam/priority）。
- 数据：`GET /api/ai/teams/:id/members`、`POST /:id/members`、`POST /:id/members/remove`、`POST /:id/manager`。

### 6.5 数据来源（API）
- 加载团队：`GET /api/ai/teams` → 团队数组（id,name,description,managerWorkerId,createdAt,updatedAt…）。
- 加载成员：`GET /api/ai/teams/:id/members`。
- 可用 worker 列表（添加成员时）：复用 `GET /api/ai/workers`。
- 统一请求封装沿用现有 `api(path, method, body)`。

---

## 7. 验收标准（Phase 1）

1. `go build ./...` + `go vet ./internal/team/...` 通过；`team` 相关包单测全绿。
2. 新建团队 → `GET /api/ai/teams` 出现该团队；重名被拒（409/错误）。
3. 加成员（worker 必须存在）：成员列表出现；首个成员自动成为管理者。
4. 移除管理者时自动推举剩余 priority 最高成员；移除唯一成员后 manager 置空。
5. 删除团队级联删除 `team_members`；引用中的 worker 删除受 RESTRICT 保护（不级联删团队）。
6. 前端「团队」面板可切换、可新建/编辑/删除团队、可管理成员；复用 worker 卡片 .layout，视觉与现有 worker 面板一致。
7. E2E 基线 `bash e2e/run_all_baseline.sh` 零回退（PASS=21 FAIL=0）。

---

## 8. 实施记录（滚动更新）

- 2026-09-08：设计文档初版（Phase 1 范围确定）。来源审计自 mowen-chatroom `AiTeamHandler`/`AiEmployeeHandler`/`SqliteAiTeamDao`/`SqliteTeamMemberDao` 与 `docs/ui/employee-*.md`。确认 mowen-go 无编排引擎，故 Phase 2（团队编排对话）本期不做。
- 2026-09-08：Phase 1 全部验收标准落地（提交 `0b456ae` + `b6e462a` + `7879a28` + `62e39e8` + `bc29f10` + `4fd8742` + `877f813`）。其中 §7 验收标准 3（首个成员自动成为 manager）、4（移除 manager 自动继任）、5（worker 删除的 RESTRICT 预检）为审计后补做。

---

## 9. Phase 2：团队编排对话

### 9.1 目标与非目标

**目标（Phase 2a）**：用户向「团队」提需求 → manager 接住 → 把需求派发给成员 worker 各自执行 → 成员产出回流 → manager 汇总成最终答复。

**非目标（本轮不做）**：
- LLM 自主任务分解（manager 输出 JSON 任务列表）——留 Phase 2b，见 §9.9。
- 成员之间的依赖编排（DAG / 串并行混合）——留 Phase 2b。
- SSE 实时进度推送——2a 先做同步返回 + 轮询式进度卡，2b 再接 `SessionOutputBus`。

### 9.2 现状设施盘点（调研结论，2026-09-08）

| 能力 | 现状 | 能否复用 |
|---|---|---|
| 一次完整对话 | `agentsvc.Agent.Run(req, listener) *ChatResult`（`agent/services/agent.go:14`），同步阻塞、返回 `Content` | ✅ **最小委派单元**。`AgentRequest` 已有 `Internal`（:`42`）与 `ToolPolicy`（:`32`）字段，专为内部 agent 预留 |
| 会话 | `IWorkerSessionDao`（`dao/services/worker_session.go:52`），**worker : session = 1 : N** | ✅ 每个成员派发建独立临时会话，不污染用户会话 |
| 消息落库 | `MessageRow` 含 `Source` / `SourceName`（`dao/services/conversation.go:8,13,15`） | ✅ 前端已能按来源区分角色气泡 |
| 取消 | `chat.CancelRegistry.Cancel(key)`（:`69`）按 worker 或 session 任一维度登记；`Cancelled(w,s)` 任一命中即 true | ✅ 复用为整队停止信号（评审已在用） |
| 任务父子 | `TaskRow.ParentTaskID` / `RootTaskID` / `Source`（`dao/services/task.go:40,44,46`） | ⚠️ 支持父子，但**没有跨 worker 派发语义**；2a 不复用 tasks 表，改由 team_runs 自持 |
| bg 包 | `src/internal/bg/` 只能跑 shell 命令（`os/exec`） | ❌ 不能跑 LLM，派发必须自建 goroutine 池 |
| loop 引擎 | 单路径顺序漫游（`loop/services/engine.go:240,293`），节点 `start/model/tools/judge/branch/validate/end` | ❌ **无 fan-out / fan-in**，且只驱动单个 host worker，不能复用 |
| reviewer 委员会 | `DefaultReviewerRunService._runOne`（:`149`）的「run + 逐条落库 + 共享取消探针」模式 | ✅ **照抄其模式**（见 §9.4） |
| `IOrchestrationDao` | **不存在**（`dao/factory.go` 仅 Teams/TeamMembers） | 需新增 |

### 9.3 数据模型（`schema-unified.sql` 追加 2 表）

```sql
CREATE TABLE IF NOT EXISTS team_runs (
  id                TEXT PRIMARY KEY,
  team_id           TEXT NOT NULL,
  session_id        TEXT,             -- 用户所在会话（取消探针 / 后续 SSE 回推）
  manager_worker_id TEXT,
  user_text         TEXT NOT NULL,
  status            TEXT NOT NULL,    -- running / done / failed / cancelled
  summary           TEXT,
  error             TEXT,
  created_at        INTEGER NOT NULL,
  updated_at        INTEGER NOT NULL,
  CONSTRAINT fk_tr_team FOREIGN KEY(team_id) REFERENCES teams(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS idx_tr_team ON team_runs(team_id, created_at DESC);

CREATE TABLE IF NOT EXISTS team_run_items (
  id          TEXT PRIMARY KEY,
  run_id      TEXT NOT NULL,
  worker_id   TEXT NOT NULL,
  seq         INTEGER NOT NULL DEFAULT 0,
  title       TEXT,
  instruction TEXT NOT NULL,
  output      TEXT,
  status      TEXT NOT NULL,          -- pending / running / done / failed / cancelled
  error       TEXT,
  started_at  INTEGER,
  finished_at INTEGER,
  CONSTRAINT fk_tri_run    FOREIGN KEY(run_id)    REFERENCES team_runs(id) ON DELETE CASCADE,
  CONSTRAINT fk_tri_worker FOREIGN KEY(worker_id) REFERENCES workers(id)   ON DELETE RESTRICT
);
CREATE INDEX IF NOT EXISTS idx_tri_run ON team_run_items(run_id, seq);
CREATE INDEX IF NOT EXISTS idx_tri_worker ON team_run_items(worker_id);
```

**设计取舍**：
- `team_runs` 自持派发记录而非复用 `tasks` 表——tasks 的 `WorkerID` 在 Insert 时固定、子任务沿用父 worker，没有跨 worker 语义，硬塞会污染评审链路的任务链（`resolveChain` 依赖 RootTaskID）。
- `team_run_items.worker_id` 用 **RESTRICT**（与 `team_members` 一致）：成员 worker 被删时拒绝，避免历史派发记录悬空。
- 删除团队 → CASCADE 清 runs → 再 CASCADE 清 items。

### 9.4 编排引擎（新包 `src/internal/orchestration`）

契约：

```go
// RunRequest 一次团队编排请求。
type RunRequest struct {
    TeamID    string            // 团队 id
    SessionID string            // 用户会话 id（取消探针对齐，可空）
    UserText  string            // 用户需求原文
    Members   []MemberTask      // 空则由引擎按团队成员自动展开（广播模式）
    OnItem    func(*TeamRunItem) // 进度回调（item 状态变化时触发，供 SSE / UI 用）
    Cancel    func() bool       // 取消探针；nil 表示不检查
}

// RunResult 编排结果。
type RunResult struct {
    RunID   string
    Summary string          // manager 汇总后的最终答复
    Items   []*TeamRunItem  // 各成员产出（含失败原因）
}

type Orchestrator interface {
    Run(ctx context.Context, req *RunRequest) (*RunResult, error)
}
```

**三阶段流程**（对齐 reviewer 的 `_runOne` 模式）：

1. **解析（resolve）**：`teams.FindByID` → 无 manager 返回 `ErrBadRequest("该团队尚未设置 Manager")`；`members.ListByTeam` → 空则返回 `ErrBadRequest("该团队暂无成员")`。落 `team_runs{status:running}` + 每个成员一条 `team_run_items{status:pending}`。
2. **派发（dispatch）**：对每个成员起 goroutine，并发上限默认 4（常量 `maxConcurrentMembers`，与 `ChatSessionManager` 的全局 sem 思路一致但自管）。每个成员：
   - 建**独立临时会话**（`sessions.Ensure`/`Insert`，命名 `团队派发 · <teamName> · <ts>`），避免污染用户会话与成员自身主会话；
   - 构造 `AgentRequest{Worker: member, Session: tmpSession, UserText: instruction, Model: <成员生效模型配置>, Mode: member.Mode, Internal: true}` 调 `agent.Run`；
   - 取 `result.Content` 落 `team_run_items.output`，失败落 `error`；**单成员失败不影响其余**（不 cancel  siblings）；
   - 每轮循环与每步前后检查 `req.Cancel()`，命中则标记 `cancelled` 并退出。
3. **汇总（summarize）**：manager 再一次 `agent.Run`（独立临时会话），输入为「原始需求 + 各成员产出（带成员名标注）」；产出写 `team_runs.summary`。
   - 全部成员失败 → `RunResult` 仍返回但 `run.status=failed`，`summary` 由引擎兜底拼接（不空）。
   - 部分失败 → `status=done`，摘要中如实反映失败成员。

**并发安全红线**：SQLite 单连接，goroutine 内**禁止**在 `rows.Next()` 中执行 DAO 调用；所有落库在 goroutine 返回后由主协程串行写入（产出先存内存结构，再统一 flush）。

### 9.5 API（`team_handler.go` 扩展）

| 方法 | 路径 | 说明 |
|---|---|---|
| `POST` | `/api/ai/teams/:id/chat` | 发起一次团队编排对话。body `{sessionId?, text}` → `{runId, status, summary, items:[{workerId, workerName, status, output, error, durationMs}]}` |
| `GET` | `/api/ai/teams/:id/runs` | 该团队历史派发（倒序，含 itemCount） |
| `GET` | `/api/ai/teams/runs/:runId` | 单次派发详情（含 items） |

技术栈锁定：`services.Router` + `r.Get/Post/Delete` + `jsonx.Object` + `common.ErrBadRequest/ErrNotFound`（与 Phase 1 一致）。

### 9.6 前端

- 团队详情「与团队对话」按钮：由「切到 manager 单聊」升级为**打开团队对话弹窗**（复用 `.fullscreen-modal` 骨架）：
  - 顶部：团队名 + manager 名 + 成员数；
  - 中部：需求输入区（textarea + 发送按钮，发送中禁用并转 spinner）；
  - 下部：成员进度卡列表（头像 + 名称 + 状态徽标 pending/running/done/failed + 产出预览/错误）+ 汇总结果区。
- 派发完成后把汇总结果写入当前会话（用户可见的最终答复），成员明细留在弹窗内可展开查看。

### 9.7 验收标准（Phase 2a）

1. `go build ./...` + `go vet ./internal/orchestration/...` 通过；orchestration 包单测全绿（fake agent 覆盖：全员成功 / 部分失败 / 全员失败 / 取消中断 / 无 manager / 无成员 / 并发上限）。
2. 未设 manager 或成员为空 → 明确业务错误，不发起任何 LLM 调用。
3. 成员并发执行且**互不污染**：各自独立临时会话；用户会话只落用户消息与最终汇总。
4. 单成员失败不影响其余；run 终态为 `done`（部分失败）或 `failed`（全部失败），绝不留 `running`。
5. 用户取消（原会话点停止）→ 派发中断，run=`cancelled`，已产出 item 保留。
6. `team_runs` / `team_run_items` 可回查历史；删除团队级联清理；成员 worker 删除受 RESTRICT 保护。
7. 前端可发起团队对话、看到成员进度与汇总结果；控制台零错误。
8. E2E 基线 `bash e2e/run_all_baseline.sh` 零回退（PASS=22 FAIL=0）。

### 9.8 风险与对策

| 风险 | 对策 |
|---|---|
| 广播式派发浪费（成员不相关也要跑） | 2a 接受；2b 引入 LLM 分解后收敛 |
| 成员 worker 模型未配置 | 复用 reviewer 的 `resolveReviewerModelConfig` 思路：成员自身 → 全局默认；不可用则 item 标 failed 并给可读原因，不拖垮整队 |
| 并发派发撞 SQLite 单连接 | 落库串行化（§9.4 红线）；LLM 调用在 goroutine 内、落库在主协程 |
| 取消不彻底 | 每步前后双检 `Cancel()`，并对已起 goroutine 用 `context.WithCancel` 广播 |

### 9.9 分期

- **Phase 2a（本轮）**：广播式派发 + manager 汇总 + 同步 API + 落库 + 前端弹窗。
- **Phase 2b（后续）**：LLM 任务分解（manager 输出 JSON 任务列表，解析失败回退广播）、SSE 实时进度（接 `SessionOutputBus`）、成员依赖 DAG、派发重试。
