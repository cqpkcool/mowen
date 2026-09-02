# 评审委员会面板 UI 精简与手动刷新 + 跑次明细/忙态修复

## 完成内容
1. 移除截图中红框标出的元素：
   - 顶部「+ 新建评审员」按钮（index.html 中的 panel-head）
   - renderCommittee 生成的 panel-head 摘要行（员工名 + 评审员数 + 周期状态）
   - members-toolbar 中的「批量启停」按钮
   - members-toolbar 中的「N 名评审员」计数文本
2. 将委员会面板从 2.5s 自动轮询改为手动刷新：
   - 删除 `startCommitteePolling` / `stopCommitteePolling` 函数及相关调用
   - 在 `#committeeView` 上绑定点击事件，点击非交互空白处触发 `loadCommittee()`
3. 顺手修复委员会相关回归：
   - 面板 tab 文本从「评审员」对齐为「委员」（与设计记忆/e2e 预期一致）
   - `e2e/seed_merge_workers.js` 改用 worker-studio 合并后的 `/api/ai/workers/:workerId/reviewers` 端点
4. 继续优化面板结构：
   - 去掉「委员」tab 切换条，委员列表默认直接展开
   - 主显示 `.tdesc` 改为角色名（框起来的区域显示角色名），顶部小字改为评审员名
   - `members-toolbar` 增加「刷新」按钮，绑定 `loadCommittee()`
5. 评审跑次明细新增「评审对象」卡：
   - 后端按 `run.TaskID` 回查 `tasks` 行，通过 `reviewerRunDetail` 接口返回 `task`
   - 前端在明细弹窗渲染「来源」「模式」chip 与被评审任务原文 `.task-text`
   - `source=reviewer` 的修订子任务显示来源为「评审反馈」
6. 修复审核中 chatStatus / btnSend 提前恢复空闲：
   - `applyStatusSnapshot` 在 `S.pending > 0` 时不允许状态流把 busy 覆盖成 false
   - done 帧冷却覆盖只在 `S.pending === 0` 时生效
7. 评审反馈改为「像人发消息」（去掉系统模板抬头）：
   - `composeSingleFeedback` 去掉 `评审未通过，请修订：` 与 `具体问题：` 两行抬头
   - 去掉无证据时的占位行 `- 暂无具体定位，请按上述结论自查`
   - 新形态：`一句结论` + 空一行 + `≤3 条 - file:line issue`
8. 修复并更新失效 e2e（详见「验证结果」）：
   - `verify_serial_review.js` 从旧工作室架构（`/api/ai/studios` + gate）改写为现行员工直挂架构
   - `run_review_e2e.js` 反馈查询改为按 `tasks.source='reviewer'` 关联，并新增无抬头断言
9. 清理已废弃的工作室死 UI（工作室已合并进员工模块）：
   - `index.html`：删除 `<span id="chatStudioName">` 与整个 `#modalStudios` 弹窗（含 `#stFName` / `#stFGate` / `#stFMaxRev` / `#stFStatus` / `#stSave`）
   - `app.js`：删除 `renderChatHeader` 中对 `#chatStudioName` 的填充
   - `style.css`：删除 `.studio-only-head`、`.cm-studio-actions` 规则
   - 已 grep 全仓确认这些标识符无任何残留引用（仅保留说明性注释）
10. **修复真实 BUG：评审员「停用 / 启用」按钮静默失效**
   - 前端 `cmToggleReviewer` 一直调 `POST /api/ai/workers/:workerId/reviewers/:rid/toggle`，**该路由从未注册**（只有 `worker_crud_handler.go` 注册了员工自己的 `/toggle`），服务端按未注册路径 404，点击毫无反应
   - `studio_handler.go` 新增 `toggleReviewer` 处理器 + 路由注册：显式传 `enabled` 以请求值为准，否则取反；`enabled` 存在 `reviewers` 本体列上（`ListByWorker` 直接读）
11. 按现行架构重写 4 个失效的 merge 用例（`run_merge_suite.sh` 从 4 FAIL → 7/7 ALL_PASS）：
   - `merge_lifecycle.js`：改为「评审员生命周期」空态→新增→编辑→停用/启用→删除→回到空态（L1–L8）
   - `merge_smoke.js`：改为「员工切换 + 合并后入口收口 + 死 UI 未复活守卫」（S1–S6），含「切回 A 不泄漏 B 的评审员」的重寻址正确性校验
   - `merge_studio_crud.js`：改为「批量清空 + 遗留端点守卫」（C1–C6），校验 `/api/ai/studios` 必须 404、清空走自定义 `#cmConfirm` 而非 `window.confirm`
   - `merge_full_audit.js`：删掉建工作室流程，评审员改由员工端点创建；新增 `ensureCommitteeOpen()` 显式展开 dock（否则按钮 `offsetParent` 为 null，点击失败被 `.catch` 静默吞掉）
12. 救活并迁移「评审范围收敛」用例，纳入回归电池（新增第 9 套）：
   - `verify_review_scope.js` 原依赖 `/api/ai/studios` + 手动 trigger + `gate`，已按现行架构重写（评审员挂员工、无需手动开审、`studio_id` 走 `studios.executor_worker_id` 子查询）
   - 验证诉求：纯对话任务（hello）+ 工作目录塞满无关老文件 → 评审员不应遍历目录、不应被误判 FAIL。物理证据 `reviewer_runs.tool_specs_json === "[]"`（PolicyNone，零文件工具）
   - 新增 `e2e/run_review_scope.sh`（端口 18993 / 18173），实测 `tool_specs_json=[]`、0 条泄露、4/4 PASS
   - 这是**当前其它 8 套都没覆盖**的诉求，之前一直以孤立脚本形式静默失效
13. 给剩余 5 个过期孤立用例加 DEPRECATED 告示（不删除，保留可复活线索）：
   - `verify_8080_prod_smoke.js` / `verify_tasklist_labels.js` / `verify_reviewer_meta.js` / `verify_review_live.js` / `orch_meta_browser.js`
   - 均建于工作室合并前（08-29/30），依赖已 404 的 `POST /api/ai/studios`、手动 trigger，或点击已删除的 `#btnCreateReviewTeam` / `#modalStudios` / `#stSave`
   - 告示内含：失效原因 + 迁移到哪些端点 + 已被哪套现行用例覆盖（`e2e/_deprecate_orphans.js` 幂等，重复执行会跳过已标记文件）
14. 迁移「任务列表标发起人」用例，纳入回归电池（新增第 10 套）：
   - `verify_tasklist_labels.js`（需求 §8.6.3）原用已删除的工作室 UI 建场景（`#btnCreateReviewTeam` → `#modalStudios` → `#stSave`），改为 API 直挂评审员；后半段 DOM 断言原样保留
   - 规范化为 A0–A6 六条断言（原为 3 个布尔量 + 裸 JSON 输出）：A0「待处理」面板确实展开、A1 ≥2 行、A2 标「我」、A3 标「评审员 XXX」、A4 子任务缩进 `marginLeft>0`、A5 后端 `source=reviewer` 子任务 parent 指向根、A6 无 JS 错误
   - **A0 是这次迁移发现的真问题**：`#sessionTaskList` 在「待处理」dock 面板内，而脚本此前为了看评审员展开了 committee 面板 → accordion 同时只开一个 → pending 被折叠。折叠态下 `querySelectorAll` 仍能取到 `.task-row`，断言会「通过」但其实验的是**隐藏 DOM**，且刷新按钮因 `offsetParent` 为 null 点不到（旧版被 `.catch` 静默吞掉）。已改为断言前显式展开并加 A0 守卫
   - 新增 `e2e/run_tasklist_labels.sh`（端口 18992 / 18174，剧本 `REVIEW_SCRIPT_chain-reviewer=F1P`）
15. 加固 9 个 e2e runner，消除「一整片假红」的根因（详见「验证结果·脚手架修复」）：
   - **根因**：Git Bash 下 `taskkill //PID X //F //T` 是**无效写法**（taskkill 报「无效参数/选项 - '//PID'」），所有 runner 的 cleanup 从来没真正杀掉过子进程 → 固定端口上累积孤儿监听
   - 三处修复：① cleanup 改用 `MSYS_NO_PATHCONV=1 taskkill /PID X /F /T`（本环境唯一生效写法）；② 启动前 `free_port` 清掉目标端口既有监听；③ 就绪后用 `/api/health` 回的 `rootDir` 对暗号，连错实例立即失败
   - 另：rootDir 从「固定目录 + `rm -rf` 清库」改为每次运行唯一目录（时间戳 + PID），规避 safe-delete 拦截导致的库没清干净

16. **系统性前后端路由交叉审计**（起因：上一轮的 `toggle` 路由从未注册是靠写 e2e **偶然**撞出来的，怀疑还有同类死调用）：
   - 结论：**前端 80 个 API 调用（75 `api()` + 4 `fetch` + 1 `EventSource`）全部命中后端路由，0 处死调用**；e2e 侧 28 个在用用例同样 0 处
   - 做法：不再静态解析 Go 源码（`for _, p := range PREFIXES` 这类写法必然漏前缀，v1/v2 误报 36 条），改为**从运行期拿真实路由表** —— `services.Router` 新增只读 `Routes()`，由 `src/internal/web/route_dump_test.go`（`DUMP_ROUTES=1` 时才导出，避免污染常规 `go test`）dump 成 `build_tmp/routes_dump.json`
   - 两个审计脚本：`build_tmp/audit_routes.js`（前端 app.js ↔ 路由表，`AUDIT_V=1` 可逐条核对解析结果）、`build_tmp/audit_e2e_routes.js`（e2e/*.js ↔ 路由表，自动跳过已 DEPRECATED 的用例）
   - **负向自检**：把历史上真出过 bug 的 `POST /reviewers/:rid/toggle` 从路由表删掉重跑，审计准确报出 → 证明不是空转通过

17. 迁移「评审私审数据与员工数据面隔离」用例，纳入回归电池（新增第 11 套）：
   - 来源：`run_review_e2e.js` 的 D 组断言。该用例依赖已删除的 `/api/ai/studios`，且**从未被任何 runner 调用**（孤儿），失效后一直无人发现；A/C/M 组现有套件已覆盖，D 组无人覆盖
   - 新增 `e2e/verify_review_isolation.js` + `e2e/run_review_isolation.sh`（端口 18991 / 18175），断言 I1–I6 = 6/6 PASS
   - 与 `verify_feedback_text`（验出站反馈文案）互补：本例验**落库数据面**（`chat_log` / `tasks` / `/messages` 接口）
   - `run_review_e2e.js` 已加 DEPRECATED 告示（记录各组断言的现行归属）

## 关键改动文件
- `src/internal/web/static/index.html`
- `src/internal/web/static/app.js`
- `src/internal/web/static/style.css`
- `src/internal/dao/services/task.go`
- `src/internal/dao/impl/task_store.go`
- `src/internal/web/handler/studio_handler.go`
- `src/internal/studio/impl/studio_service.go`（`composeSingleFeedback` 去模板抬头）
- `src/internal/studio/impl/studio_service_test.go`（断言改为新形态 + 无抬头红线）
- `e2e/verify_feedback_text.js`（新增）
- `e2e/run_feedback_text.sh`（新增）
- `e2e/verify_serial_review.js`（按现行架构重写）
- `e2e/run_serial_review.sh`
- `e2e/run_review_e2e.js`
- `e2e/seed_merge_workers.js`
- `e2e/verify_committee_records.js`
- `e2e/verify_run_detail_task.js`（新增）
- `e2e/run_run_detail_task.sh`（新增）
- `e2e/verify_review_infra_error.js`
- `e2e/run_review_infra_error.sh`
- `e2e/verify_review_busy_status.js`（新增）
- `e2e/run_review_busy_status.sh`（新增）
- `e2e/merge_lifecycle.js`（重写为评审员生命周期）
- `e2e/merge_smoke.js`（重写为员工切换 + 死 UI 守卫）
- `e2e/merge_studio_crud.js`（重写为批量清空 + 遗留端点守卫）
- `e2e/merge_full_audit.js`（重写为现行架构全流程审计）
- `e2e/run_merge_suite.sh`（注释更新：假模型按 model 分别计数的启动方式）
- `e2e/verify_review_scope.js`（迁移到现行架构 + 修正 `api()` 解包）
- `e2e/run_review_scope.sh`（新增，端口 18993 / 18173）
- `e2e/verify_tasklist_labels.js`（迁移到现行架构 + 断言规范化为 A0–A6）
- `e2e/run_tasklist_labels.sh`（新增，端口 18992 / 18174）
- `e2e/run_*.sh` × 9（加固：进程清理写法修正 + `free_port` 预清理 + rootDir 身份校验 + 唯一 rootDir）
- `e2e/_deprecate_orphans.js`（新增，一次性标记工具，幂等；`verify_tasklist_labels.js` 迁出列表）
- `e2e/verify_8080_prod_smoke.js` / `verify_reviewer_meta.js` / `verify_review_live.js` / `orch_meta_browser.js` / `run_review_e2e.js`（加 DEPRECATED 告示）
- `src/internal/web/services/router.go`（新增只读 `Routes()` 自省方法，供路由审计使用）
- `src/internal/web/route_dump_test.go`（新增，`DUMP_ROUTES=1` 时才导出路由表）
- `build_tmp/audit_routes.js` / `build_tmp/audit_e2e_routes.js`（新增，前后端 / e2e 路由交叉审计）
- `e2e/verify_review_isolation.js` / `e2e/run_review_isolation.sh`（新增，第 11 套回归）

## 验证结果
- `go build -o mowen-go.exe ./src/cmd/server` 成功（并同步到 `mowen-go-test.exe`）
- `go test ./src/...` 全部通过
- Playwright 验证：`build_tmp/committee_verify.png`
  - `forbiddenFound: []`
  - `autoPollDetected: false`
  - `clickRefreshed: true`
- e2e 回归：
  - `bash e2e/run_done_hold.sh` → `DONE_HOLD_OK`
  - `bash e2e/run_committee_records.sh` → `COMMITTEE_RECORDS_OK`（7 PASS / 0 FAIL / 1 SKIP）
  - `bash e2e/run_run_detail_task.sh` → `RUN_DETAIL_TASK_OK`（7 PASS / 0 FAIL）
  - `bash e2e/run_review_infra_error.sh` → `REVIEW_INFRA_ERROR_OK`
  - `bash e2e/run_review_busy_status.sh` → `REVIEW_BUSY_STATUS_OK`（124 个样本，110 个 busy，跳变前 0 个 idle）
  - `bash e2e/run_serial_review.sh` → `SERIAL_REVIEW_OK`（20 PASS / 0 FAIL，含新增 S7b 无抬头断言）
  - `bash e2e/run_feedback_text.sh` → `FEEDBACK_TEXT_OK`（10 PASS / 0 FAIL）
  - `bash e2e/run_merge_suite.sh` → `SUMMARY: ALL_PASS (7/7)`（seed / lifecycle / smoke / visibility / switch / full_audit / crud）
  - `bash e2e/run_review_scope.sh` → `REVIEW_SCOPE_OK`（4/4，评审范围收敛）
  - `bash e2e/run_tasklist_labels.sh` → `TASKLIST_LABELS_OK`（7/7，任务列表标发起人）

### 验证结果·脚手架修复（本轮最有价值的部分）
同一批次内连跑 9 套（此前必挂的场景）：
```
run_serial_review            PASS  20/20      run_review_busy_status  PASS
run_feedback_text            PASS  10/10      run_done_hold           PASS
run_run_detail_task          PASS   7/7       run_committee_records   PASS  7/0/1 SKIP
run_review_scope             PASS   4/4       run_review_infra_error  PASS
run_tasklist_labels          PASS   7/7
```
加固前后对比：**加固前**同批次连跑 9 套 → 7 套假红（`HTTP 409: worker 名称已存在`、`未捕获到任何评审反馈`、`无 reviewer 跑次`）；**加固后** 9/9 全绿，且跑完端口零残留。

事故复盘：假红的表象全部指向「评审没跑 / 反馈为空」，极易误判为评审闭环的产品回归。真实链路是
`taskkill //PID 无效写法 → cleanup 没杀掉进程 → 孤儿占着固定端口 → 新服务 bind 失败静默退出 →
就绪探测 curl 仍从孤儿拿到 200 → 测试跑在上一轮旧库上 → 员工重名 409`。
三道防线（预清理端口 + 身份校验 + 唯一 rootDir）任一都能拦住，全部加上才稳。
  - 弹窗截图：`D:/tmp/run_detail/run_detail.png`
  - 反馈截图：`D:/tmp/feedback_text/feedback_text.png`

## 当前反馈文本形态（实测）
```
首轮私审发现问题，未达标。

- src/main.go:12 空指针未判空，输入为空时会崩溃
- src/main.go:47 错误被忽略，失败时静默返回
```
（首行即评审员结论，无「评审未通过，请修订：」「具体问题：」抬头；意见 ≤3 条，均为 `file:line issue`）

## 备注
- 保留的评审员操作入口：「+ 添加评审员」「自动生成」「清空」、单条编辑/停用/删除/审批记录查看。
- 刷新方式：点击「刷新」按钮 或 点击面板空白处。
- 静态资源已随 `go build` 嵌入二进制，刷新页面即可生效。
- 已删除的工作室入口（不得复活）：独立工作室 tab、`#modalStudios` 工作室弹窗、`#chatStudioName` 标题、`.cm-studio-actions` 编辑/删除工作室操作、`POST/GET /api/ai/studios`。
- `merge_full_audit.js` 依赖假模型按 model 分别计数：跑前需重启 18998 端点，否则 `audit-reviewer` 拿不到「首轮 FAIL」剧本。
- 回归电池共 11 套：10 套自启依赖（`run_serial_review` / `run_feedback_text` / `run_run_detail_task` / `run_review_scope` / `run_tasklist_labels` / `run_review_isolation` / `run_review_busy_status` / `run_done_hold` / `run_committee_records` / `run_review_infra_error`）+ 1 套 precheck（`run_merge_suite`，需外部先起服务 18120 + 假模型 18998）。
- **写新 runner 的三条硬约束**（本轮血泪）：① 杀进程只能用 `MSYS_NO_PATHCONV=1 taskkill /PID X /F /T`，`//PID` 写法在本环境无效且静默失败；② 启动前先 `free_port` 清目标端口；③ 就绪后校验 `/api/health` 的 `rootDir` 是否等于本次 `ROOTDIR`。缺任一，都可能让测试静默跑在上一轮旧库上，产出一整片指向错误方向的假红。
- 各 runner 的服务端口变量名不统一（`PORT` / `MERGE_PORT` / `SRV_PORT`），改公共逻辑时留意。
- 5 个孤立用例已标注 DEPRECATED（仍失效、未迁移）：`verify_8080_prod_smoke` / `verify_reviewer_meta` / `verify_review_live` / `orch_meta_browser` / `run_review_e2e`。`verify_tasklist_labels` 已迁出该列表（见第 16 项）。
- `rm -rf` 大目录会被 safe-delete 拦截（>50 文件需确认），临时库建议直接换新目录名（如 `merge_suite2`）。
- `bin/server_real.exe` 已用当前构建刷新（供 merge 套件手动拉起时使用）。
