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
