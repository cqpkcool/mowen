# 验收审计报告：模拟人评审委员会（工作室）

> 审计基线：`docs/requirements.md`（纯需求版，2026-08-28 修订）
> 审计日期：2026-08-28  ·  审计方式：逐条对照需求 + 静态代码核查 + 运行实例（`GET /api/tools`）+ 单测（`go test ./src/internal/studio/... ./src/internal/reviewer/...`）
> 结论（2026-08-29 更新）：**全部整改闭环，0 BROKEN / 0 PARTIAL** —— 原两项违反需求硬约束的问题均已修复并实测：
> - **BROKEN-1**：经用户裁决选 **方案 B**，恢复「反馈回写 → 员工修订 → 自动再审查」闭环（含改到上限由人收尾），真机全流程 8/8 断言通过；
> - **BROKEN-2**：委员会面板已清除全部 `.cm-*`，重构为纯标准 dock 词汇。
> 剩余项为小问题（`reviewOnce` 死代码，见四）。
> - **清空功能（2026-08-29）**：依用户「诊断与历史都需要＋清空功能」指令，委员会面板「诊断记录」「历史」两个 tab 各加一键清空（`DELETE /:id/cycles`、`DELETE /:id/reviewer-runs`），级联清理且互不误伤；e2e 已纳入，全量 **23/23** 通过（见九）。

---

## 一、完成度对照表

| # | 需求条款 | 状态 | 关键证据 |
|---|---|---|---|
| 二 | 核心玩法：员工完成→模拟人各自私下审查→全员通过则结束 | 🟢 OK | 闭环已恢复：首轮 FAIL → `CycleRevising` + `ContinueTask` 回写反馈 → 员工修订完成 → 引擎钩子自动续跑下一轮 → PASS 则 `CycleApproved`。真机实测 2 轮收敛（证据见七） |
| 二 | 运作方式：生产者-消费者、串行推进、同一时刻只有一环活跃 | 🟢 OK | `reviewViaReviewers`→`OnTaskCompleted` 按 `order_no` 串行调度各评审员 |
| 三.1 | 员工看不到私审过程（工具/思考）；只收「结论+≤3 意见(file:line)」 | 🟢 OK | 隔离达成；`composeFeedback`（简明结论+≤3 file:line）已以**普通用户消息**投递回员工会话（真机实测会话第 3 条即反馈原文，含 `src/main.go:12`） |
| 三.2 | 工作室界面复用员工工作台 + 委员会监控面板（标准 dock 词汇，`.cm-*` 全部清除） | 🟢 OK | 工作台复用 OK；委员会面板已重构为纯 dock 标准词汇（`.panel-head`/`.dock-tab`/`.dock-pane`/`.msg-item`/`.section-head`/`.exec-info` 等），`.cm-*` 全清除（2026-08-28 续整改） |
| 三.3 | 一个工作室只绑一个员工 | 🟢 OK | `studios.executor_worker_id` 单字段，无多员工入口 |
| 三.4 | 委员不互相辩论、串行逐一审、简单规则汇总结论 | 🟢 OK | 各 reviewer 独立 agent loop（不共享上下文）；`gateApproved` all_pass / majority_pass |
| 四 | 本期不做（多员工并行 / 自由辩论 / 逐条批注） | 🟢 OK | 未实现上述三项，无回归 |
| 五.1 | 员工反馈是简明结论+少量意见（非长篇思考） | 🟢 OK | 同源三.1：`composeFeedback` 格式不变（≤3 条 file:line），链路已打通并投递 |
| 五.2 | 工作室界面=员工复刻+监控面板，无两套平行 UI | 🟢 OK | 同源三.2：`.cm-*` 平行命名空间已清除，复用标准 dock 组件词汇 |
| 五.3 | 循环能正常结束（通过 / 改到上限后由人收尾） | 🟢 OK | 两种收尾俱在：`round < maxRevisions` → 续跑修订；达上限仍不通过 → `CycleExhausted` 交由人在委员会面板收尾。单测 `TestStudioReviewCycle_ExhaustedAtCap` 覆盖 |
| 五.4 | 私审过程不泄露到员工对话/数据 | 🟢 OK | `reviewOnce` 独立 reviewerWorker+独立 session+`mode ask`+只读工具策略，落 `reviewer_*` 表 |
| 六.1 | 三层结构（接口/实体在 services，实现在 impl，单一装配入口） | 🟢 OK | `studio/{services,impl}`、`reviewer/{model,services,impl,dao}`；`tool.Create` 单一装配 |
| 6.2 | 保持项目风格（panic+recover / 统一错误 / 现有 JSON 包裹） | 🟢 OK | 沿用 `common.ErrInternal`、panic+recover 模式、`jsonx` 包裹 |
| 6.3 | 复用员工能力，不复制 | 🟢 OK | 委员会"套"在 `selectWorker` 之上；评审员复用员工已启用 ∩ 只读工具集 |
| 6.4 | DB 向后兼容（只新增表/可空字段，不改员工表） | 🟢 OK | 仅新增 `studios`/`studio_personas`/`studio_review_*`/`reviewers`/`reviewer_*` 表；**无 ALTER**；`workers` 表结构未动 |
| — | function calling 工具 `create_studio`（上期需求，文档未要求） | 🟢 OK | `GET /api/tools` 含 `create_studio`（group=studio，工具总数 14）；单测 PASS。**2026-08-29 增强**：未提供任何「有效」评审委员时自动补 1 名与本工作室相关的默认委员，不再留下空委员会；`reviewers` 仍保持必填（仅兜底）；工具描述要求 LLM 结合工作室目标写 systemPrompt，不写通用套话 |

图例：🟢 OK  ·  🟡 PARTIAL  ·  🔴 BROKEN

---

## 二、BROKEN 详述（两项均已修复，详见「七、整改记录」）

### BROKEN-1：核心玩法闭环被 v1.1 移除（需求二/三.1/五.3）—— 已按**方案 B** 修复
**需求原文**：「有人不满意 → 像真人一样，把意见作为一条普通用户消息发回给员工，员工继续改，再审查，循环。」「循环能正常结束（通过，或改到上限后由人收尾）。」

**实现现状**（`src/internal/studio/impl/studio_service.go:218-234`）：
```go
// 有人不通过：v1.1 方向下彻底拆 worker ↔ 评审回写。
//   - 不再 composeFeedback + ContinueTask 把意见回写到员工对话（员工看不到私有评审）。
//   - 一律进入 CycleExhausted，记录末轮决策供工作室面板查阅。
...
_ = s.cycles.UpdateStatus(cycle.ID, studiosvc.CycleExhausted, time.Now().UnixMilli())
```
且单测 `studio_service_test.go:421-451` **显式断言**「v1.1 不允许回写员工对话：ContinueTask 不应被调用」。

**冲突定性**：实现与需求**正面冲突**。需求要求"反馈回到员工→员工修订→再审查"的闭环；v1.1 改为"评审不通过即终态，不回写、不续跑"。`composeFeedback`（简明结论+≤3 file:line）的格式逻辑仍在、单测仍在，但**不再投递给员工**。

**裁决点（需用户定）**：
- 方案 A：更新 `docs/requirements.md` 为 v1.1 语义（评审只做"诊断记录"，由人在工作室面板查看后人工收回尾）——需求文档与实现对齐；
- 方案 B：恢复闭环（`composeFeedback` → 以普通用户消息 `ContinueTask` 续跑员工 task，达到 `maxRevisions` 仍不通过再 `CycleExhausted`）——实现回到需求语义。

**裁决结果（2026-08-28 用户选择）**：**方案 B —— 恢复闭环。** 已落地并实测通过，实现细节与证据见「七、整改记录 → BROKEN-1」。

### BROKEN-2：委员会面板未清除 `.cm-*` 自定义命名空间（需求三.2/五.2）
**需求原文**：「禁止为这个面板发明一套并列的样式命名空间（旧的 `.cm-studio/.cm-round/.cm-badge/.cm-verdict/.cm-findings/.cm-opinion*` 自定义类全部清除）。」并指定复用 `.panel-head`/`.msg-list`/`.mrole.*`/`.smeta`/`.mtime`/`.btn tiny`/`.dock-tab`。

**实现现状**：委员会面板位于 dock（✓），且**部分复用**了标准词（panel-head×1、msg-list×2、mrole×5、smeta×2、mtime×2、btn tiny×4、dock-tab×1）。但主视觉**仍以 `.cm-*` 自定义类为容器/分节词汇**，grep 统计：
- `app.js` 17 个唯一 `cm-*` 类：`cm-exec-info` / `cm-studio-row` / `cm-studio-name` / `cm-tabs` / `cm-tab` / `cm-pane` / `cm-opinion` / `cm-vrow` / `cm-vpersona` / `cm-vfindings` / `cm-voriginal` / `cm-members` / `cm-editor-head` / `cm-editor-title` / `cm-history` / `cm-section-head` / `cm-toggle`(+`cm-del`)
- `style.css` 24 个、`index.html` 8 个（如 `stExecInfoBlock class="cm-exec-info"`、`cm-studio-row`、`cm-opinion` 等）

需求点名要清除的 `cm-studio`/`cm-opinion`/`cm-findings`（≈`cm-vfindings`）**仍然存在**（被改名/扩展，未删除）。

**修复方向**：将面板容器/分节类从 `.cm-*` 重构为标准 dock 词汇——例如 `cm-studio-row`→`.panel-head`、意见行→`.msg-list`+`.mrole`、tab→`.dock-tab`、原文折叠沿用标准 `<details>`；删除 `style.css` 中全部 `.cm-*` 规则块。

---

## 三、PARTIAL 说明（随 BROKEN-1 一并解除）
- **三.1 / 五.1 反馈格式**：`composeFeedback` 已实现"简明结论 + 最多 3 条 file:line 意见"，`TestComposeFeedback` 断言截断到第 3 条、含 file:line。原「格式对但不投递」已随 BROKEN-1 方案 B 解除——反馈现以普通用户消息发回员工会话并触发修订重跑。

---

## 四、小问题（非需求违规）
- ~~`reviewOnce` 死代码~~ → **已清理（2026-08-29）**。删除 `reviewOnce` 及其独占私有 helper：`buildReviewPrompt` / `parseVerdict`(+`verdictRe`,`findingRe`) / `findingsToJSON` / `splitFinding`（studio 副本）/ `executorLastOutput` / `firstNonBlank`，并移除随之不再使用的 `regexp` 导入（评审执行已深抽到 `src/internal/reviewer`，其包内有等价实现）。
- **遗留提示（非阻塞）**：`resolveReviewerModel` / `resolveReviewerToolPolicy` 在 studio 侧已无生产调用方（评审员实际走 reviewer 包的等价逻辑），当前**仅由单测覆盖**。已在代码内注释标明为 legacy 副本保留作回归对照；若后续确认无需对照，可连同其单测一并移除。

---

## 五、本轮补齐清单（1、2 已完成）
1. ✅ **[BROKEN-1] 闭环裁决** → 用户选 **B（恢复续跑）**；已实现 + 补 3 个单测 + 真机闭环实测 8/8 通过。
2. ✅ **[BROKEN-2] 清除 `.cm-*`** → 委员会面板重构为纯标准 dock 词汇，`style.css`/`app.js`/`index.html` 中 `.cm-*` 全部清零。
3. ✅ **[小问题] 删除 `reviewOnce` 死代码** → 已删除其整簇独占 helper；`go build ./src/...` + `go test ./src/...` 全绿，并复跑真机闭环回归（8/8 PASS）。

## 六、验证证据
- `go test ./src/...` → 全部 `ok`；`go vet ./src/internal/studio/impl/` 无告警
- `go test ./src/internal/studio/impl/ -run TestStudioReviewCycle` → 6/6 PASS；新增钩子守卫用例后 8/8 PASS
- `go build ./src/...` → 通过（含 `create_studio` 工具与 `tool.Create` 签名变更）
- 运行实例 `GET /api/tools` → 14 个工具，含 `create_studio`（group=studio）、`create_worker`（group=worker）
- 静态核查：静态资源 `cm-` 计数为 0、无 ALTER、workers 表未动、`OnTaskCompleted` 串行遍历 reviewer
- 真机闭环实测（见七）：自建可控假模型端点 + 临时库实例，8/8 断言 PASS

## 七、整改记录（2026-08-28 续）

### BROKEN-2 已修复：委员会面板清除 `.cm-*` 命名空间
- **改动文件**：`src/internal/web/static/{index.html, app.js, style.css}`（go:embed，需重新 `go build`）。
- **映射规则**（全部 `cm-*` → dock 标准词汇 / 非 cm 通用 helper）：
  - `cm-studio-row` → `.panel-head`（工作室名 `.studio-name`）
  - `cm-tabs`/`.cm-tab` → `.dock-tabs`/`.dock-tab`（committee 作用域复刻标准 tab 视觉）
  - `cm-pane` → `.dock-pane`
  - `cm-section-head` → `.section-head`
  - `cm-opinion`（每轮意见明细）→ `.opinion-detail`；内部委员行由 `cm-vrow/cm-vpersona/cm-vfindings/cm-voriginal` 重构为 **标准 `.msg-item`/`.mtop`/`.mrole`/`.mcontent`/`details.voriginal`**（`.vpersona` 仅作加粗名）
  - `cm-exec-info*` → `.exec-info*`（执行员工信息块，状态 pill 仍用 `.mrole` 配色）
  - `cm-members-toolbar`/`.cm-members` → `.members-toolbar`/`.members`；`cm-editor-head`/`.cm-editor-title` → `.editor-head`/`.editor-title`；`cm-history` → `.history`
  - 功能钩子 `cm-toggle`/`cm-del` → `.op-toggle`/`.op-del`（JS 选择器同步更新）
- **行为保留**：tab 切换、意见展开/折叠（含 polling 重渲染展开态恢复）、单轮精准删除、委员列表渲染——逻辑与重构前一致，仅类名更替。
- **验证**：`go build` 通过；重启 8080 后 `curl` 确认 served `app.js` 中 `cm-` 计数为 **0**；Playwright 实机（系统 Chrome + mock provider 播种 worker/studio/reviewer）验证：
  - 委员会面板渲染含 `.panel-head`、3×`.dock-tab`、3×`.dock-pane`，`noCmClass=true`；
  - 执行员工信息块可见且字段已填充；委员 tab 切换正常（reviewers 显示 / records 隐藏）；
  - **0 console error / 0 pageerror**。
  - 说明：逐委员 `opinion-detail` 展开/折叠依赖真实评审裁决数据；mock provider 的回声无法被裁决解析器识别，故 smoke 环境未产生 verdict round，该子路径为代码层级验证（渲染与绑定选择器一致、已重命名），未做运行时点击验证。

---

### BROKEN-1 已修复：恢复「反馈回写 → 员工修订 → 自动再审查」闭环（方案 B）

**裁决**：用户在 A（改文档对齐 v1.1）/ B（恢复闭环）中选 **B**。

**改动文件**
| 文件 | 改动 |
|---|---|
| `src/internal/studio/impl/studio_service.go` | ① `runReviewCycle` 决策分支恢复闭环：`round < maxRevisions` → 置 `CycleRevising` + `WaitIdle` + `dispatcher.ContinueTask(worker, session, task, feedback)`；`ContinueTask` 失败则降级 `CycleExhausted` 防悬挂；达上限 → `CycleExhausted`（人收尾）。② `OnWorkerTaskDone` 引擎钩子改为**只续审、不凭空开审**。 |
| `src/internal/studio/services/studio_service.go` | `IStudioService.OnWorkerTaskDone` 契约注释同步为 v1.2 语义。 |
| `src/internal/web/factory.go` | 把 `SetTaskDoneCallback(nil)`（v1.1 解耦）改为桥接 `studioService.OnWorkerTaskDone`。 |
| `src/internal/studio/impl/studio_service_test.go` | v1.1 断言用例改写为 `TestStudioReviewCycle_FailThenContinueThenPass`；新增 `TestStudioReviewCycle_ExhaustedAtCap`、`TestOnWorkerTaskDone_ContinuationOnly`（+ `waitStudioIdle` 助手）。 |

**关键设计：闭环与解耦如何兼得**
v1.1 把钩子置空是为了「员工模块不要评审」，但那样闭环第 2 轮就没了触发源。本方案把钩子保留、**收窄语义**：
- 该 task **无评审周期** → 直接 return（员工普通任务绝不自动开审，评审入口仍只在工作室 `ManualTrigger`/触发 API）；
- 该 task 有周期且为 `reviewing`/`revising` → 续跑 `round+1`（修订完成后自动再审查，无需人再点触发）；
- 该 task 周期已 `approved`/`exhausted` → 不续审（与 `runReviewCycle` 内终态保护构成双保险）。

**为什么加 `WaitIdle`**：`taskDoneCb` 是在 drain 的 `defer` 里同步调用的，若不等 drain 收尾就 `Reopen`，reopen 出的 pending 任务会被在飞 drain 顺带 claim，导致「修订完成」事件与本轮评审抢同一把 `inFlight` 串行锁（TryLock 落空 → 闭环断链）。`WaitIdle(30s)` 为 best-effort，超时也照常续跑，不会把周期挂在 `revising` 上。

**单测覆盖（8/8 PASS）**
```
--- PASS: TestStudioReviewCycle_AllPass_Approved
--- PASS: TestStudioReviewCycle_AllFail_Exhausted
--- PASS: TestStudioReviewCycle_TerminalGuard_NoRerun
--- PASS: TestCommittee_GroupsByRound
--- PASS: TestStudioReviewCycle_FailThenContinueThenPass   ← 恢复闭环
--- PASS: TestStudioReviewCycle_ExhaustedAtCap             ← 达上限收尾
--- PASS: TestStudioReviewCycle_MajorityPassVsAllPass
--- PASS: TestOnWorkerTaskDone_ContinuationOnly            ← 钩子守卫
```

**真机实测（自建可控假模型端点，非 mock 回声）**
mock provider 只回声，产出不了可被解析的 `VERDICT`，故搭建一个 OpenAI 兼容的本地假端点（第 1 次返回 FAIL、第 2 次起 PASS），把评审员的 `baseUrl` 指过去，在临时库实例（18099）上跑完整闭环：
```
[5.1] 解耦守卫：员工任务完成后自动生成的评审周期数 = 0（期望 0）
[7]   周期终态/达轮 status=approved rounds=2
[8]   最终周期 status=approved round=2 rounds=2
      round 1 status=revising verdicts=[闭环审查员=fail]
      round 2 status=approved verdicts=[闭环审查员=pass]
[9]   反馈回写：命中（员工会话消息数 2 → 4）
      回写原文：user:评审未通过，请修订：首轮不通过：缺少错误处理 | - src/main.go:12 空指针风险 | - src/main.go:30 命名不规范
===== 断言 =====  PASS ×8  → RESULT=ALL_PASS
```
库级证据（`sqlite3` 直读临时库）：
- `studio_review_cycles`：同 1 个周期 `approved / round=2`（未新建周期，同一行续跑）；
- `studio_review_verdicts`：`round=1 fail`（findings 含 `src/main.go:12 空指针风险`）、`round=2 pass`；
- `reviewer_decisions`：`fail → pass` 两条，间隔 5ms（第 2 轮由钩子自动触发）；
- `tasks`：同一 task 行被 `Reopen` 复用，`user_text` 已被覆写为评审反馈（未新建任务）；
- `chat_log`：`user 原始提问 → assistant 回声 → user 评审反馈 → assistant 修订回声`（完整闭环四步）。

服务端日志：
```
INFO [StudioService] 工作室评审未过，发回员工修订 studio=st-… cycle=rc-… round=1 gate=all_pass pass=0/1 feedback=评审未通过，请修订：…
INFO [StudioService] 工作室评审通过 studio=st-… cycle=rc-… round=2 gate=all_pass pass=1/1
```

---

## 九、清空功能（诊断记录 / 历史 tab 一键清空）

> 触发需求（用户截图指令，2026-08-29）：**「诊断与历史都需要＋清空功能」** —— 委员会面板两个 tab 各自都要有「清空」按钮。
> 结论：**已实现并实机验证，e2e 全量 23/23 通过（含本功能 6 条断言 CL0–CL5）。**

### 9.1 需求拆解

| tab | 清空对象 | 范围 | 级联要求 |
|---|---|---|---|
| 诊断记录（`/committee` 的 cycle 列表） | `studio_review_cycles` | 仅本工作室 | 级联删 `studio_review_verdicts` + `studio_review_artifacts` |
| 历史（`reviewer_runs` 列表） | `reviewer_runs` | 仅本工作室 | 级联删 `reviewer_decisions`（外键指向 runs），**不得**误伤 `studio_review_*` |

### 9.2 实现落点

**后端（深抽分层，无平铺 SQL）**
- `src/internal/dao/services/studio.go`：`IReviewCycleDao` 新增 `DeleteByStudio(studioID)`（接口 L217 / L233-234）。
- `src/internal/dao/impl/studio_dao.go`：`ReviewCycleDao.DeleteByStudio` 在单个 `ds.Exec` 事务内按 `studio_id` 级联删 verdicts → artifacts → cycles（避开 SQLite 单连接池「行游标未关即发写」死锁）。
- `src/internal/reviewer/dao/reviewer_dao.go`：`ReviewerRunDao.ClearByStudio`（L190-191 / L267-268）、`ReviewerDecisionDao.ClearByStudio`（L338-339 / L406-407）。
- `src/internal/studio/services/studio_service.go`：接口新增 `DeleteAllCycles` / `ClearReviewerRuns`。
- `src/internal/studio/impl/studio_service.go`：`DeleteAllCycles`（L763-768，空 id 守卫 + `cycles.DeleteByStudio`）、`ClearReviewerRuns`（L772-783，先删 decisions 再删 runs，避免孤立数据）。
- `src/internal/web/handler/studio_handler.go`：路由 `DELETE /:id/cycles`→`clearCycles`（L74）、`DELETE /:id/reviewer-runs`→`clearReviewerRuns`（L76）；handler 实现 L491-508，仅做参数解析 + 调 service + `c.OkEmpty()`。
- `src/internal/web/factory.go`：装配 `NewStudioService` 时注入 `ReviewerRuns` / `ReviewerDecisions`。

**前端（`app.js`，复用既有清空交互范式）**
- `renderCommittee`：「诊断记录」tab 工具栏加 `<button id="btnClearCycles">`（L7053），「历史」tab 工具栏加 `<button id="btnClearHistory">`（L7115），均为 `btn tiny danger ghost`。
- 绑定（L7152-7156）：`cmClearCyclesConfirm` / `cmClearHistoryConfirm` 弹 `cmConfirm({danger:true, okText:'清空'})`，确认后分别 `DELETE /cycles` 与 `/reviewer-runs`，成功后 `renderCommittee()` 重渲染。完全复用 `cmClearReviewersConfirm/Exec`（L8285）的确认-执行范式，无新增 UI 概念。

### 9.3 e2e 覆盖（`e2e/run_review_e2e.js` 场景 4，CL0–CL5）

场景 1 跑到 `approved` 的工作室自带 `cycles=1 / verdicts=4 / runs=4 / decisions=4`（2 名委员 × 2 轮），清空功能在其上实机验证：

| 断言 | 内容 | 结果 |
|---|---|---|
| CL0 | 清空前工作室确有评审数据（对照基线） | cycles=1 verdicts=4 runs=4 decisions=4 |
| CL1 | 诊断记录清空：`studio_review_cycles` 归零 | 1 → 0 |
| CL2 | 诊断记录清空：`studio_review_verdicts` 级联归零 | 4 → 0 |
| CL3 | 诊断记录清空：**不误伤**历史面板（`reviewer_runs` 不变） | 4 → 4 |
| CL4 | 历史清空：`reviewer_runs` 归零 | 4 → 0 |
| CL5 | 历史清空：`reviewer_decisions` 级联归零 | 4 → 0 |

运行方式（自包含，不依赖遗留进程）：
```
node e2e/fake_llm_server.js         # FP 模式（前 2 次 FAIL→PASS），端口 18091
node e2e/fake_llm_server.js         # FF 模式（始终 FAIL），端口 18092
./bin/mowen-go.exe --rootDir=<tmp> --port=18100
BASE=... FAKE=... FAKE2=... DB=... node e2e/run_review_e2e.js --json
```
**全量结果：23/23 PASS**（场景 1 验收点 A/C + 隔离 D 共 17 条，场景 4 清空 6 条，场景 2 exhausted 3 条，附加解耦 D7 1 条）。

### 9.4 回归确认
- `go build ./src/...` 通过；`go vet ./src/...` 通过；`go test ./src/...` 全绿（`studio/impl`、`reviewer/dao`、`web/handler` 等包均 OK），新增 DAO/service/handler 无编译/测试回归。
- 清空接口与既有「评审委员批量解绑」(`DELETE /:id/reviewers`) 路由段数不同（3 段 vs 4 段），按段数精确匹配不冲突。

**前端影响**：无。`revising` 态此前已由 `CommitteeByWorker` 映射并渲染为标准 `.mrole queue`（橙），本轮无需改动前端。

---

## 十、第五轮（2026-08-30）：e2e 覆盖补齐 + 死代码清理

### 10.1 补齐的欠账：三个长期未执行的 e2e

上一轮把 `merge_lifecycle` / `merge_smoke` / `merge_studio_crud` 列为「阻塞于种子数据，未跑」。根因是**服务端没有任何 seeding 逻辑**，而这三个脚本依赖固定员工名（`员工X` / `员工A-无团队` / `员工B-有团队`），此前只能靠外部 setup 脚本手工造数据，换数据集就跑不起来。

修复方式是补一个幂等种子脚本 `e2e/seed_merge_workers.js`（走公开 API：`POST /api/ai/workers` + `POST /api/ai/studios`，已存在则跳过），再固化一键入口 `e2e/run_merge_suite.sh`：

```
MERGE_PORT=18120 FAKE_PORT=18998 bash e2e/run_merge_suite.sh
```

> 顺序坑：`merge_studio_crud` 结尾会把「工作室B」**删掉**，直接重跑必然失败。套件在第 6 步重新 seed 把工作室建回来，第 7 步才跑 crud。

**全量结果：7/7 ALL_PASS**（seed / lifecycle / smoke / visibility / switch / full_audit / crud）。

| # | 用例 | 关键断言 | 结果 |
|---|---|---|---|
| 1 | seed | 三员工 + 工作室B 就绪，可重复执行不重复建 | SEED_OK |
| 2 | merge_lifecycle | 空态→创建「团队A」→三 tab→编辑预填→删除回空态 | LIFECYCLE_OK |
| 3 | merge_smoke | A 无团队（创建按钮可见）/ B 有团队（`execChipGone`、`studioNameText=工作室B`） | MERGE_SMOKE_OK |
| 4 | merge_visibility | 有工作室时创建按钮 `hidden=true`（1:1 约束在 UI 生效）；关闭视图后回到「请先在左侧选择一个员工」 | jsErrors=[] |
| 5 | merge_switch | 多员工来回切换状态不串、关闭后清干净 | jsErrors=[] |
| 6 | merge_full_audit | 评审闭环 4 气泡 `user→assistant→REVIEWER→assistant` | backToEmpty=true |
| 7 | merge_studio_crud | 编辑预填「工作室B」→删除→回空态 | STUDIO_CRUD_OK |

**自愈性已实证（2026-08-30）**：套件不再绑定任何特定数据集。验证当日 18120 上的验证实例被另一个全新空库实例（`build_tmp/merge_suite_root`，workers=0）替换，未经任何手工准备直接跑 `run_merge_suite.sh` 仍 **7/7 ALL_PASS** —— seed 步骤在空库上自动建出所需员工。这正是引入种子脚本要解决的核心问题：此前换数据集就跑不起来。

### 10.2 死代码清理：19 个孤儿函数 → 0

`e2e/merge_orphan_audit.js` 报 19 个「定义但零调用点」的函数。逐个核实后删除 16 个；`$` / `$$` 是**审计脚本的正则误报**（`\b\$\b` 在 `$(` 前因两侧均非单词字符而不成立，实际有 662 处调用），必须保留。

删除清单：`setWorkerStreamPref`、`copyText`、`loadWorkerMeta`、`saveWorkerMeta`、`clearWorkerMeta`、`toggleRolePresetDropdown`、`abortStream`、`scrollBottom`、`attRefText`、`parseAttRefsFromInput`、`openSlashMenuDom`、`openAtDom`、`pretty`、`openDockPanel`、`_rvCapMasterId`、`stViewCommittee`。

**关键约束：函数删了，它独占的常量不一定能删。** 逐个查清私有依赖后才动手：

| 常量 | 删除函数后是否仍被使用 | 处置 |
|---|---|---|
| `ATT_REF_RE` | 仍被 L3106 / L3185（发送前剥离输入里的附件引用）使用 | **保留** |
| `LS_DOCK` | 仍被 dock 展开事件委托（L5204/5208/5214）使用 | **保留** |
| `LS_WORKER_STREAM` | 仍被读取侧与配置说明表使用 | **保留** |

`openDockPanel` 值得一提：它是「程序化展开 dock 面板」的入口，看着像通用能力，实则能力已被 L5200 附近的事件委托**完整覆盖且更强**（含 `collapseOthers`、按 key 延迟加载 directory/todos/pending/context），是纯冗余副本，故删。

### 10.3 回归确认

- `go build ./src/...` 通过；`go test -count=1 ./src/...` **全绿，TEST_EXIT=0**（`studio/impl`、`reviewer/dao`、`reviewer/impl`、`web/handler`、`tool/impl`、`memory` 等有测试的包全部 ok）。
- 静态资源走 go:embed，**必须重新 `go build` 才生效**：重启后用 `curl http://host/app.js | grep -c openDockPanel` 校验服务端确实是新 bundle（结果 0，同时 `ATT_REF_RE` 仍为 3，印证常量保留正确）。
- 8080 生产实例（真实数据 `.mowen`，2 名员工）`verify_8080_prod_smoke.js` → **PROD_SMOKE_OK**，0 JS 错误。
- 顺带回归上一轮的「委员 N」同源修复：list / detail / reviewers 三接口 `reviewerCount` 均为 4，与评审员数组长度一致 → **COUNT_SYNC_OK**。

---

## 十一、第六轮（2026-08-30）：审计工具误报修正 + 旧 persona 死链清理

### 11.1 先修工具，再信结论

第五轮基于 `merge_orphan_audit.js` 的结论删了 16 个函数。复核时发现该脚本有**三类系统性误报**，若不修会导致误删活代码：

| 误报类型 | 根因 | 修正 |
|---|---|---|
| 纯符号函数名（`$` / `$$`）被判为孤儿 | `\b\$\b` 在 `$(` 处两侧均非单词字符 → 边界恒不成立，把 662 处调用的核心工具函数统计成 0 | 改用「名字 + 可选空白 + `(`」的调用形态匹配 |
| 拼接生成的 id 被判为不存在 | `id="' + prefix + '_tools_enabled'"` 静态扫不到；且后缀以下划线开头时 `[a-zA-Z]` 字符集漏匹配 | 收集拼接后缀（字符集含 `_`）× 已知前缀展开成候选 id |
| 运行时赋值的 id 被判为不存在 | `modal.id = 'ctxBuildInfoModal'` 这类赋值不在任何 `id="..."` 字面量里 | 增补 `\.id\s*=\s*['"]...['"]` 模式 |

修正后复核：第 1 类（孤儿函数）**0 个**，第 3 类（取不到的 id）**0 个**——原先的 19 个和 6 个全是误报。

### 11.2 旧 persona 死链清理（-300 行）

审计工具只能发现**链头**孤儿。真正藏得深的是「互相调用、但整条链从外部无法进入」的死闭环：

```
#stPersonaBox（评审委员管理，默认 hidden）
  └─ 唯一能显示它的 stOpenPersonas()
       └─ 只被 stPersonaSave() / stPersonaDelete() 调用
            └─ 只被 #stPersonaSave 按钮 / #stPersonaRows 行内按钮触发
                 └─ 这两个按钮都在 #stPersonaBox 内部
```

**闭环结论**：显示 Box 的唯一入口只在 Box 内部操作之后才被调用 → 用户永远触发不到。这是旧 1:N persona 架构的残留，新「评审员」系统（独立 reviewer 实体）已完全接管。

清理内容（`app.js` −217 行，`index.html` −83 行）：

- **DOM**：`index.html` 的 `#stPersonaBox` 整个区块（评审委员表格 + 委员编辑表单 + `stpF*` 字段 + `pc_*` 能力面板）。
- **函数**：`stOpenPersonas` / `stRenderPersonas` / `stPersonaShowForm` / `stPersonaSave` / `stPersonaDelete`。
- **能力编辑配套**：`S_personaCapEdit` + `initPersonaCapEdit` / `switchPersonaCapSub` / `renderPersonaCapLists` / `setPersonaCapMaster` / `personaCapToCfg`，及其在 `bind()`、`_resolveStateForToolsList`、`window.*` 导出中的分支。
- **状态字段**：`_studio` 的 `personaStudio` / `personas`。

**刻意保留的 3 处**（看着像 persona 实为活代码，勿删）：

| 保留项 | 为什么是活的 |
|---|---|
| `st.personaCount` | 委员数显示的兼容回退（`reviewerCount != null ? reviewerCount : personaCount`） |
| `v.personaName` ×2 | 历史 tab 渲染 verdict 数据时读的**后端返回字段**，与前端 persona 编辑无关 |
| CSS 的 `.maint-form` / `.cap-list` / `.cap-sub` | 通用类，仍被员工表单等其它面板复用（CSS 无针对已删 id 的规则） |

### 11.3 e2e 断言同步

`merge_studio_crud.js` 原断言 `hasPersonaBoxHidden === true`（Box 存在且隐藏）。DOM 删除后 `getElementById` 返回 null，语义应变为「已不存在」：

```js
// 旧：hasPersonaBoxHidden: pb ? pb.hidden : null
personaBoxGone: !document.getElementById('stPersonaBox'),
```

### 11.4 回归确认

- `go build ./src/...` 通过；`go test -count=1 ./src/...` **15 个包全 ok，TEST_EXIT=0**。
- `bash e2e/run_merge_suite.sh` → **7/7 ALL_PASS**（含更新后的 `personaBoxGone` 断言）。
- 8080 生产实例 → **PROD_SMOKE_OK**，0 JS 错误；go:embed 校验 `curl /app.js | grep -c stPersonaBox` = 0 且 `curl / | grep -c stPersonaBox` = 0。
- 孤儿审计复核：第 1 类 0 个、第 3 类 0 个。

**方法论沉淀**：静态「零调用点」审计只能发现**链的头部**；链内函数互相调用形成的**死闭环**发现不了——要判断一段代码是否活着，得追到「用户能否从 UI 真正触发它」。本次即靠「显示 Box 的入口只存在于 Box 内部」识破。

---

## 十二、第七轮（2026-08-30）：审计工具二次修正 + 悬空 id 定性收口

### 12.1 第四类误报：id「被引用」的写法不止 `'#id'`

第六轮只修了「id 是否存在」侧的误报，没修「id 是否被引用」侧。悬空 id 从 40 降到 32 后，抽查发现仍是误报——`usedInJs` 只认 `['"]#id['"]` 这一种写法：

| 被漏判的真实引用写法 | 实例 |
|---|---|
| 无 `#` 的 `getElementById('xxx')` | `document.getElementById('fMode')`（3 处） |
| id 作为函数实参传入 | `renderCapList('gToolsList', ...)` |
| 拼接选择器 | `$('#cap_' + key + '_enabled')`，key ∈ tools/skills/mcp |
| id 相等比较 | `c.id === 'xxx'`（能力列表容器反查） |

修正后悬空 id **32 → 20**。原则：**宁可漏报（留着无害的 id）也不可误报（那样会删掉还在用的活 DOM）**。

### 12.2 新增自动分类：悬空 ≠ 可删

给审计脚本加了第 2b 节，对每个悬空 id 解析其 DOM 片段自动归类：

```
=== 2b. 悬空 id 分类（判别可否清理）===
  [保留] 有可见文案 (13): qmRowModel, qmRowReasoning, dockAccordion, statusbar, sbLeft,
         workerConfigSidebar, workerConfigMain, modelFields, rpTable, mtTable, biSidebar,
         globalModelPresetRow, rvmHint
  [保留] class 驱动 (7): connStatus, sbCenter, sbRight, fmEditor, rpFootHint, mtFootHint, stFootHint
  [可评估] 纯空容器无 class/data 驱动: (无)
```

**结论：20 个悬空 id 全部保留，0 个真死 DOM。** 抽样佐证：

| id | 为什么留 |
|---|---|
| `rvmHint` | 含用户可见文案「评审员默认启用；按「顺序」串行评审…」，删了丢内容 |
| `qmRowModel` | 靠 `data-qm-row` 被 JS 驱动（`querySelectorAll('.qm-row[data-qm-row]')`），id 只是装饰 |
| `fmEditor` | 靠 `.code-editor` 由 CSS 驱动，元素在用 |
| `stFootHint` | 空 span，但靠 `.maint-foot-hint` 承担弹窗底部 flex 布局占位 |

### 12.3 第 4 类残留复核：全是注释

`1:N / 旧架构残留` 仍有 20 处命中，逐行核对确认**全部是描述已删内容的注释**，外加 2 处刻意保留的防御性置否 `wb.classList.toggle('module-studios', false)`（保障模块类不因历史状态残留）。无真残留代码。

> 排查插曲：用 `cut -c1-120` 截断含中文的行会在终端显示成乱码（如「鍚堝苟鍚庢棤鐙…」），一度误判为文件编码损坏。经 UTF-8 字节比对 + mojibake 全量扫描（命中 0）确认文件编码完好——**是终端截断多字节字符的显示问题，不是文件问题**。

### 12.4 回归确认

本轮只改审计工具（e2e 侧），未动产品代码，仍跑全量：
- `bash e2e/run_merge_suite.sh` → **7/7 ALL_PASS**
- 8080 生产实例 → **PROD_SMOKE_OK**
- 孤儿审计：第 1 类 0 个、第 3 类 0 个、第 2 类 20 个（全部定性保留）。

**收口结论**：静态审计的四类系统性误报已全部修正，可安全作为后续重构的决策依据；前端死代码清理告一段落——真正的死链（旧 persona 架构）已清，剩余悬空 id 经定性全部应保留。

---

## 十三、第八轮 + 第九轮（2026-08-30）：运行时 bug 修复（用户截图驱动）

### 13.1 `_rvOriginalMc is not defined`

**现象**：控制台报错 `Uncaught ReferenceError: _rvOriginalMc is not defined at cmOpenReviewerModal (app.js:7272:19)`，点「添加评审员」时触发。

**根因**：`cmOpenReviewerModal` / `cmCloseReviewerModal` / `cmSaveReviewerModal` 中使用了 `_rvOriginalMc`（保存编辑模式原始 modelConfig），但变量声明区只声明了 `_rvCache` / `_rvEditing` / `_rvOpenIn`，漏了该变量。

**修复**：`src/internal/web/static/app.js` 变量区补声明 `var _rvOriginalMc = null;`。

**验证**：
- `go build -o mowen-go.exe ./src/cmd/server` 通过。
- Playwright 实机：选员工 → 展开委员会 → 切「委员」tab → 点「+ 添加评审员」→ 弹窗正常显示、控制台 0 错误。

### 13.2 委员会面板「委员」/「历史」tab 自动滚动/跳回顶部

**现象**：用户在委员会面板内向下滚动后，列表会自动跳回顶部（视觉上像"自动向下滚动"或"位置自己动"）。

**根因**：`renderCommittee` 每 ~2.5s 轮询整体重写 `#committeeView` DOM；重写前只保存了「已展开的意见详情 id」和「委员原文 `<details>` 展开态」，**没保存各 tab 内独立滚动容器的 `scrollTop`**。其中 `#rvList`（委员 tab）和 `#rvHistory`（历史 tab）都是 `max-height + overflow-y: auto` 的独立滚动容器，重写后 `scrollTop` 丢失，用户滚动位置被拉回顶部。

**修复**：`src/internal/web/static/app.js`：
1. 变量区新增 `_rvScrollTops = {}`。
2. `renderCommittee` 重写 DOM 前读取 `#rvList` / `#rvHistory` 的 `scrollTop` 存入 `_rvScrollTops`。
3. `cmRenderReviewers` 与 `cmRenderHistory` 填充内容后分别恢复对应 `scrollTop`。

**验证**：
- `go build` 通过；重启 8080 新二进制。
- Playwright 实机：切「委员」tab，手动滚到底（真实高度下可滚 15px），等待 3s 覆盖一次 polling → `scrollTop` 保持 15，不再跳回 0。
- Playwright 实机：切「历史」tab，确认容器渲染正常、polling 后无 JS 错误（当前无历史数据，逻辑已保护）。
- `e2e/verify_8080_prod_smoke.js` → **PROD_SMOKE_OK**，0 JS 错误。

**沉淀**：polling 整体重写 DOM 时，除展开态/焦点/active tab 外，**独立滚动容器的 `scrollTop` 也必须保存并恢复**，否则用户滚动位置会周期性重置。

### 13.3 后台任务面板：输出展开态丢失

**现象**：排查 13.2 同类问题时发现，后台任务面板 `renderBackgroundTasks` 也用 `list.innerHTML = html` 整体重写 `#bgTaskList`。用户点击「🔍 输出」展开的 `<pre class="bgt-out">` 在 2.5s 轮询后会被强制收回，需重新点击。

**根因**：`#bgTaskList` 重写时未保存已展开输出的 taskId，渲染后所有 `.bgt-out` 回到默认 hidden 状态。

**修复**：`renderBackgroundTasks` 重写前收集非 hidden 的 `.bgt-out` 对应 taskId，渲染后调用 `bgShowOutput(taskId)` 重新拉取最新输出并恢复展开。

**验证**：
- `e2e/verify_8080_prod_smoke.js` → **PROD_SMOKE_OK**。
- `BG_PORT=8080 node e2e/background_tasks_panel_smoke.js` → **SMOKE_OK**，0 JS 错误。
- 全量回归 `run_merge_suite.sh` → **ALL_PASS (7/7)**。

### 13.4 系统性排查结论：polling 重写 DOM 丢失 UI 态的缺陷链已收口

**方法**：grep 所有 `innerHTML = html` 批量重写点（共 11 处），逐个判断触发源。

**只有两处是 `setInterval` 轮询触发且会丢失 UI 态**：
1. 委员会面板（`renderCommittee` → `#committeeView`）— 已修复。
2. 后台任务面板（`renderBackgroundTasks` → `#bgTaskList`）— 已修复。

**其余 9 处均非轮询触发**（用户交互/一次性弹窗/面板懒加载），不存在周期性丢失 UI 态问题。`records` tab 无独立滚动容器，滚动在父级 `.dock-panel` 上，`renderCommittee` 不重写 `.dock-panel`，scrollTop 天然保持；其意见详情展开态也已保存恢复。

**结论**：此类缺陷已全部处理完毕，无进一步同类修复点。
