# Agentloop 画布编辑便捷性与执行过程优化方案

> 状态：**已审查 + 已实施**（2026-09-05）
> 验证：`tmp/verify_agentloop_editing.js` 13/13 通过；既有 e2e / UI / edge 回归全部 PASS。

---

## 1. 审查结论

### 1.1 执行过程（严重问题）

| 问题 | 影响 | 根因 |
|---|---|---|
| **手动运行同步阻塞** | HTTP 请求一直挂到整轮 loop 跑完，长循环超时/假死 | `runLoop` 直接同步调用 `RunForWorker` |
| **运行无法取消** | 一旦开始只能硬关浏览器 | `CancelCh` 局部创建、永不关闭；前端无停止按钮 |
| **无实时进度** | 画布在运行期间静止，只能等结束看结果 | `RunOptions{}` 未带 `Publish` |
| **分支路由逻辑 bug** | 多条规则指向同一目标时，后续规则被静默忽略 | `filterBranchEdges` 里 `break` 在内层循环位置错误 |

### 1.2 编辑便捷性（严重缺失）

| 问题 | 影响 | 根因 |
|---|---|---|
| **无撤销/重做** | 拖错/删错无法回退 | 没有变更历史 |
| **无复制/粘贴** | 重复建同类节点只能逐个拖 | 无剪贴板 |
| **无全选** | 只能一个一个点 | 无 Ctrl+A 绑定 |
| **无校验反馈** | 画布不合法只有点运行才报错 | 没有前置校验面板 |
| **坐标一次一 PUT** | 拖拽多个节点产生大量请求 | 没有批量保存 |
| **branch 条件裸 JSON** | 易写错 | 无解析/校验提示 |

---

## 2. 已实施方案

### 2.1 后端：异步运行 + 取消 + 撤销栈 + 批量坐标

| 改动点 | 文件 | 说明 |
|---|---|---|
| `RunForWorker` / `RunForWorkerAsync` | `src/internal/loop/services/engine.go` | 抽出同步执行体；新增异步入口，支持 `OnComplete` 回调 |
| `RunOptions` 增加 `OnComplete` | `src/internal/loop/services/engine.go` | 异步完成后触发事件通知 |
| 分支路由 bug 修复 | `src/internal/loop/services/engine.go` | 把 `break` 移出内层 `if`，每条规则都参与匹配 |
| `POST /cancel` 接口 | `src/internal/web/handler/loop_handler.go` | 关闭对应 run 的 `CancelCh`，让后台 goroutine 优雅退出 |
| `POST /undo`、`/redo` | `src/internal/web/handler/loop_handler.go` | 服务端维护撤销/重做栈（内存缓冲），避免前端脱敏配置回传覆盖真实 apiKey |
| `PUT /positions` 批量坐标 | `src/internal/web/handler/loop_handler.go` | 一次拖拽多个节点只打一个 PUT |
| 节点 `Create` 保留 ID | `src/internal/loop/dao/sqlite.go` | 撤销/重做时复用原 ID，保证边引用稳定 |
| 所有变更操作前 `pushUndo` | `loop_handler.go` | 新建/修改/删除节点、边、坐标、重置、自动布局均入栈 |

### 2.2 前端：异步运行实时高亮 + 编辑增强

| 改动点 | 文件 | 说明 |
|---|---|---|
| 运行状态指示 + 停止按钮 | `src/internal/web/static/agentloop.js` | 异步运行期间显示「运行中…」+ 停止按钮，运行结束/停止后隐藏 |
| 运行节点高亮 | `src/internal/web/static/agentloop.js` | 按 `nodeRun.status` 给 canvas 节点加 `rf-run-running/done/error` 类 |
| 撤销/重做按钮 | `src/internal/web/static/agentloop.js` | 工具栏新增「撤销」「重做」按钮 |
| 快捷键 | `src/internal/web/static/agentloop.js` | Ctrl/⌘+Z 撤销、Ctrl/⌘+Y 重做、Ctrl+C/X 复制/剪切、Ctrl+V 粘贴、Ctrl+A 全选、F fit 视图、Delete 删除 |
| 复制/粘贴 | `src/internal/web/static/agentloop.js` | 复制选中节点 + 它们之间的边；粘贴时自动偏移防重叠 |
| 运行前校验 | `src/internal/web/static/agentloop.js` | 工具栏「校验」按钮；前端镜像后端 `ValidateForRun`；非法节点标红、侧栏显示问题清单 |
| SSE 画布刷新 | `src/internal/web/static/agentloop.js` | `window.onAgentLoopsEvent` 在收到 `agent_loops` 时调用 `_alCanvasReload`，外部变更即时同步到打开的画布 |
| 批量坐标保存 | `src/internal/web/static/agentloop.js` | 拖拽结束批量 PUT `/positions`，不再逐节点 PUT |

### 2.3 样式补充

| 改动点 | 文件 |
|---|---|
| 运行高亮 / 校验高亮 / 停止按钮 / 校验面板 | `src/internal/web/static/style.css` |
| 拖拽临时线合法/非法颜色、端口高亮、光标状态 | `src/internal/web/static/style.css` |

---

## 3. 优化效果

| 能力 | 实现前 | 实现后 |
|---|---|---|
| 运行阻塞 | HTTP 同步阻塞 | 后台 goroutine，即时返回 run id |
| 取消运行 | 无 | 工具栏「停止」一键取消 |
| 运行进度 | 无 | 节点实时高亮 running/done/error |
| 撤销/重做 | 无 | 服务端快照，支持 60 步 |
| 复制/粘贴 | 无 | Ctrl+C/V，节点 + 内部边 |
| 全选 | 无 | Ctrl+A |
| 运行前校验 | 运行时才报错 | 主动「校验」按钮，非法节点标红 |
| 多节点拖拽保存 | 多次 PUT | 一次 PUT `/positions` |

---

## 4. 验证结果

- **新能力验证**：`tmp/verify_agentloop_editing.js`（13 断言全部通过）
  - 撤销/重做（服务端快照）
  - 复制/粘贴
  - 全选 + 删除（start/end 受保护保留）
  - 运行前校验（删除 branch 后高亮不合法节点）
  - 异步运行 + 停止
- **既有回归全部 PASS**：
  - `tmp/verify_edge_validate.js`
  - `tmp/verify_agentloop_ui_fix.js`
  - `e2e/agentloop_chat_loop_test.js`
- **后端构建/静态检查/测试**：`go build ./...`、`go vet ./internal/loop/... ./internal/web/handler/`、`go test ./internal/loop/...` 全绿。

---

## 5. 仍留待后续（有意不做入本轮）

| 方向 | 原因 |
|---|---|
| branch 条件可视化编辑器（不再是裸 JSON） | 改动面较大，且当前用户可直接编辑 JSON；建议单独排期 |
| 画布多选框选范围反选 / 对齐辅助线 | 当前框选已满足基础需求；可后续按反馈增强 |
| 撤销栈持久化到 DB | 内存缓冲满足单次会话；服务重启丢失可接受 |

---

## 6. 关键代码位置速查

- 引擎异步：`src/internal/loop/services/engine.go`
- 撤销/重做后端：`src/internal/web/handler/loop_handler.go`（`pushUndo`, `undo`, `redo`, `applySnapshot`, `captureGraph`）
- 取消运行：`src/internal/web/handler/loop_handler.go`（`cancelRun`） + `src/internal/loop/services/engine.go`（`CancelCh`）
- 前端画布：`src/internal/web/static/agentloop.js`
- 样式：`src/internal/web/static/style.css`
