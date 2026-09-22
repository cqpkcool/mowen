# Reflection Graph / Agent Loop 画布节点编辑设计规则

> 文档版本：v1.9
> 更新日期：2026-09-15
> 适用范围：`mowen-go-v` Worker Agent Loop 画布（`src/internal/web/static/agentloop.js`）、节点编辑弹窗、默认模板 seeds（`src/internal/loop/dao/templates.go`）

---

## 0. TL;DR

| # | 规则 | 状态 |
|---|---|---|
| R-1 | 重置/加载默认画布时，通过弹窗表单选择默认 agent loop 类型，配置选择框不处理类型切换 | 已落地 |
| R-2 | 每个节点编辑表单必须包含该节点的详细功能描述 | 已落地（`NODE_DESCRIPTIONS` / `NODE_HELP`） |
| R-3 | 默认 canvas 加载时，所有节点配置从 worker config 对应配置项完整复制为节点级独立字段 | 已落地（`WorkerConfig.Apply`） |
| R-4 | **E2E 测试节点支持节点级工具/技能/MCP 筛选；默认启用 E2E 必备工具白名单** | **本版新增** |
| R-5 | E2E 默认白名单由 Go 单测 `TestSeedE2EDefaultToolWhitelist` 锁定；并有独立 e2e 浏览器套件 `e2e_node_capability` 验证「能力」Tab 与默认勾选 | 已落地 |
| R-6 | **前端静态脚本禁止同名函数声明**（后者静默覆盖前者）；由 `e2e/check_dup_functions.js` 守卫，且该守卫的牙齿由 `--selftest` 常驻自证 | **本版新增** |
| R-7 | 任务行 🐛「下游 LLM 请求详情」弹窗：所有可展开区块默认收缩；加载失败与渲染失败必须区分文案 | **本版新增** |
| R-8 | e2e 套件选择 loop 类型必须用 `e2e-test`（`e2e` 会静默回退 `standard`） | **本版新增** |
| R-19 | **E2E 浏览器测试默认模板拓扑改为 7 节点/8 边（e2e 自环收敛）**：E2E 测试节点改为「对本轮上游产出做 E2E 测试与修复」的可调工具智能体，收敛判据由测试 verdict 改为「本轮是否产出工具调用」——有工具调用则 `branch2(测试收敛)→e2e` 自环继续测，无工具调用（已给结论）则 `branch2→end` 结束。主链 start→model→branch(是否调用工具)→e2e→branch2(测试收敛)→end | 已被 **R-20** 再修订（`fail` 边现接回 `[模型思考]`） |
| R-20 | **零产物不再被零成本吞掉**：A 闸门首次命中判 `fail` 并经 Reflexion 回喂 `[模型思考]`，第二次起才 `skipped`（配额 `noArtifactRetryAllowance=1` + `E2EState.NoArtifactStrikes`）；出厂 `branch2(测试收敛)` 的 `fail` 边指向 `[模型思考]` 而非自环回 e2e | **本版新增** |

---

## 1. 节点编辑弹窗标签页规则

### R-1 节点类型与可见标签页

| 节点类型 | 可见标签页 | 说明 |
|---|---|---|
| `start` / `end` | 基础、帮助、测试 | 纯控制流节点，无角色/能力/判定配置 |
| `model` / `tools` | 基础、角色、帮助、测试 | 仅可覆写系统提示词与工作模式 |
| `e2e` | 基础、角色、**能力**、帮助、测试 | 除提示词/模式外，可单独配置本节点工具集 |
| `judge` / `validate` | 基础、判定、帮助、测试 | 可配置通过分数线与二次校验 |
| `branch` | 基础、分支、帮助、测试 | 可配置分支规则与默认走向 |

### R-2 角色标签页语义

- 系统提示词覆写（`workSystemPrompt`）为空时，运行时回落到 worker 系统提示词。
- 工作模式（`workMode`）为空时，运行时回落到 worker 工作模式。
- 模型 / 角色 / 记忆 / 运行参数中除「能力」外的其他参数，统一继承 worker 配置，节点级不再单独配置。

---

## 2. E2E 测试节点能力配置规则（新增）

### R-3 可配置范围

E2E 测试节点在「能力」标签页中，可对以下三类能力做节点级筛选：

1. **工具**（`tools`）：内置工具中除 `skill` / `mcp` 分组以外的全部工具。
2. **技能**（`skills`）：`group == "skill"` 的工具。
3. **MCP**（`mcp`）：`group == "mcp"` 的工具。

配置语义与 worker 能力面板一致，支持两种写法：

- `selected` 白名单：仅名单内工具对本节点可见。
- `disabled` 黑名单：名单内工具对本节点不可见（向后兼容）。

### R-4 默认启用白名单

E2E 测试节点在以下两种场景下，默认启用预定义的「E2E 必备工具白名单」：

1. **后端默认模板 seeds**（`SeedTemplateGraph` → `seedE2ETest`）：新 worker 重置/切换为 `e2e-test` 类型时，`e2e` 节点的 `workConfigJSON` 自动写入 `tools.selected`。
2. **前端编辑弹窗**：用户首次打开某个未配置能力的 `e2e` 节点时，「能力」标签页默认勾选白名单工具；保存后落库。

### R-5 E2E 必备工具白名单

白名单包含浏览器自动化、核心文件/命令/搜索工具：

```text
browser_navigate, browser_snapshot, browser_exec, browser_click,
browser_type, browser_press, browser_scroll, browser_extract,
browser_screenshot, browser_close, browser_evaluate, browser_back,
browser_forward, browser_wait_for, browser_cookies_get, browser_cookies_set,
browser_import_cookies, browser_upload, browser_drag_files,
browser_list_downloads, browser_new_tab, browser_list_tabs, browser_switch_tab,
read_file, write_file, list_dir, create_dirs, create_files,
run_terminal_cmd, grep, search_replace, todo_write
```

> 注：不在白名单中的内置工具默认对 E2E 节点不可见；`skills` / `mcp` 默认继承 worker 勾选，节点级可再调整。

### R-6 运行时生效路径

1. 节点执行前，`NodeModelOverride` 读取节点 `workConfigJSON`。
2. `ApplyNodeOverride` 将节点配置注入底层 `LoopSession`。
3. `mergeCapabilityConfig` 以 worker 配置为基准，叠加节点显式声明的能力配置。
4. `effectiveWorkerCapabilityConfig` 将 `selected` 展开为拒绝清单，最终通过 `PolicyFilter` 限制注册给模型的工具。

---

## 3. 默认画布加载规则

### R-7 配置复制原则

`WorkerConfig.Apply` 在 seeds 默认节点时，仅在节点对应字段为空的情况下，把 worker 配置复制为节点级字段：

| worker 字段 | 节点字段 |
|---|---|
| `Role` | `WorkRole` |
| `SystemPrompt` | `WorkSystemPrompt` |
| `Mode` | `WorkMode` |
| `ModelConfig` | `WorkModelJSON` |
| `MemoryConfig` | `WorkMemoryConfigJSON` |
| `Config` | `WorkConfigJSON` |
| `UserMemory` | `WorkUserMemory` |
| `ClientConfig` | `WorkClientConfig` |

### R-8 E2E 节点例外

`e2e` 节点在 `WorkConfigJSON` 为空时，不写回 worker 的完整 `Config`，而是写入 R-5 定义的 E2E 工具白名单。这是唯一一个默认画布 seeds 时不完全复制 worker `Config` 的节点类型。

---

## 4. 前端交互规则

### R-9 能力标签页渲染

- 工具/技能/MCP 以分组折叠列表展示。
- 每个分组支持「全选 / 全不选」。
- 支持按名称/描述/分组关键字搜索，搜索时自动展开所有分组。
- 勾选状态根据 `selected` / `disabled` 语义自动映射：
  - 白名单语义：勾选 = 在 `selected` 中。
  - 黑名单语义：勾选 = 不在 `disabled` 中。

### R-10 保存语义

- 保存时只发送本节点类型实际消费过的字段。
- `e2e` 节点保存时发送 `workSystemPrompt`、`workMode` 与 `workConfig`。
- `workConfig` 中仅写入用户改动过的键，继承项不落地。

---

## 5. 相关代码位置

| 职责 | 文件 |
|---|---|
| 后端模板与白名单 | `src/internal/loop/dao/templates.go` |
| 节点运行期能力合并 | `src/internal/agent/impl/default_agent.go`（`mergeCapabilityConfig` / `effectiveWorkerCapabilityConfig`） |
| 节点配置覆盖注入 | `src/internal/loop/nodes/override.go`（`NodeModelOverride` / `ApplyNodeOverride`） |
| 前端节点编辑弹窗 | `src/internal/web/static/agentloop.js`（`alOpenNodeModal` / `alWorkConfigFields` / `alBindWorkConfig` / `alReadWorkConfig`） |
| 节点描述与帮助 | `src/internal/web/static/agentloop.js`（`NODE_DESCRIPTIONS` / `NODE_HELP`） |
| 样式 | `src/internal/web/static/style.css`（`.al-cap-section` / `.al-cap-subtitle`） |
| E2E 能力配置 e2e 验证 | `e2e/verify_e2e_node_capability.js` + `e2e/run_e2e_node_capability.sh`（端口 8391/8390）；后端 seeds 行为单测 `src/internal/loop/services/templates_test.go` `TestSeedE2EDefaultToolWhitelist` |
| 任务调试弹窗（LLM 请求详情） | `src/internal/web/static/app.js`（`openTaskDebugModal` / `renderLLMRequestDebug` / `renderDebugMessage` / `renderDebugToolCall` / `dbgCollapsibleSection`）+ `style.css`（`.n8n-debug-*`） |
| 请求体落库与聚合 | `agentloop_node_runs.request_json` 列（`loop/nodes/model.go` 写入、`loop/dao/sqlite.go` 读写）+ `run-stats` 的 `latestModelRequest` |
| 任务调试弹窗 e2e 验证 | `e2e/verify_task_debug_modal.js` + `e2e/run_task_debug_modal.sh`（端口 8389/8388） |
| 前端静态重复声明检查 | `e2e/check_dup_functions.js`（纯 Node，无依赖；按 `split/` 拼接后的交付单元扫描，`--selftest` 自证牙齿） |

---

### R-18 按「用户意图 / 产物」决定是否跑 E2E：零成本闸门 + 意图分类（A+B 组合）（2026-09-14）

**问题**：用户发「hello」这类纯对话 / 纯分析任务，当前 e2e-test 画布的 `branch1` 规则是 `toolcalls:none→tools2`——只要模型收敛（不再产出工具调用），就进入 tools2 并继续走到 E2E 节点发起一次浏览器自动化 LLM 调用。即「是否测试」与「用户意图 / 是否真有可测产物」脱钩，hello 也被迫消耗一次 E2E 调用。

**根因**：e2e-test 画布唯一的闸门是「有无工具调用」（`branch1` 的 `toolcalls:any→tools1` / `toolcalls:none→tools2→e2e`），没有「按意图 / 按产物」的判定。`matchRule` 也没有 intent / artifact 这类规则类型。R-16 的 `skipped` 只降低「误判 fail 触发修复回环」的概率，但 E2E 调用本身仍照发。

**解决方案（A+B 组合）**：

- **A — 零成本产物闸门（确定性，零额外 LLM 调用）**：
  1. `NodeContext` 新增运行期共享标志 `ArtifactsProduced *bool`（`context.go`），并配套 `MarkArtifactProduced()` / `ArtifactsProducedVal()`（nil 指针安全）。
  2. `ToolsExecutor.Execute`（`tools.go`）扫描工具调用时，若命中「写文件 / 浏览器」类工具（`write_file` / `create_files` / `search_replace` / `browser_*`），调用 `MarkArtifactProduced()` 置位。新增 `isArtifactTool(name)` 判定。
  3. `engine.go::runGraph` 声明运行态 `artifactsProduced := false`，经 `executeNode` 注入每个节点的 `NodeContext.ArtifactsProduced`（同一指针，跨节点共享）；节点测试模式（`engine_testnode.go`）强制置 `true`，确保走真实 eval 路径而非被误跳过。
  4. `E2EExecutor.Execute`（`e2e.go`）顶部加 A 闸门：若 `ArtifactsProduced != nil && !*ArtifactsProduced`——即本轮从未产出可测产物——直接置 `Judgment{Skipped:true}`，`normalizeJudgment` 后 `Pass=true`，**不建 eval 会话、不发任何 LLM 调用**，命中默认 `e2e:pass→end` 直接结束。指针为 nil 时保守放行（极少见的非 runGraph 直接构造上下文）。
     > **已被 R-20 修订（2026-09-22）**：零产物不再「第一次就 skipped」——首次命中改判 `fail` 并经 Reflexion 回喂 `[模型思考]` 要求先把文件写出来，第二次起才 `skipped`。零成本（不发 LLM）这一条不变。

- **B — 意图分类闸门（复用既有 E2E 调用，先判适用性）**：
  - `e2ePrompt(lastOutput, task)` 第二参数纳入用户**原始任务**（`ctx.Task`），并在提示词显式要求模型「先判断是否适用浏览器 E2E」：非前端 / JS 项目、无可供浏览器验证的页面 / 交互 / 可视化产物（如纯后端 API、CLI、算法库、数据管道）直接返回 `skipped`，不要强行测试。
  - 与 A 组合：无产物 → A 直接跳过（零调用）；有产物但模型自判不适用 → B 在本次调用内返回 `skipped`（一次调用，不进修复回环）；确为前端 / JS 任务 → 正常跑测试。

**效果**：hello / 纯问答 / 纯分析任务 → 零 E2E 调用；写 Python 后端文件等「有产物但非前端」任务 → 仅一次轻量判定调用即 `skipped`；只有真正有浏览器可测产物（或模型判定适用）才进入实质 E2E。

**校验**：
- 新增 `e2e_test.go::TestE2EExecutor_ArtifactGateSkipsWithoutLLM`：用「误调用即报错」的 `e2eZeroCostSession` 证明无产物时 e2e 节点零 LLM 调用、判定 `Skipped=true` / `Pass=true`。
- 新增 `e2e_test.go::TestE2EExecutor_WithArtifactProceeds`：有产物时 A 闸门放行、真正发起 LLM 调用（不误伤）。
- 新增 `e2e_test.go::TestE2EPrompt_IncludesTask`：提示词纳入用户原始任务且保留 `skipped` 指引。
- 新增 `tools_test.go::TestToolsExecutor_MarkArtifactProduced`：写文件 / 浏览器类工具置位、只读 / 运行命令 / 无调用不置位。
- `go build` 重编 `server.exe`；`go test ./internal/loop/... ./internal/agent/...` 全过；`go vet ./internal/loop/...` 通过。

---

## 6. 变更记录

| 版本 | 日期 | 变更 |
|---|---|---|
| v1.0 | 2026-09-14 | 新增 R-4~R-10，明确 E2E 节点能力配置白名单与前后端实现路径 |
| v1.1 | 2026-09-14 | 新增 R-5：E2E 默认工具白名单的自动化验证——Go 单测 `TestSeedE2EDefaultToolWhitelist`（services 包）锁定 seeds 行为；新增 e2e 套件 `e2e_node_capability`（`verify_e2e_node_capability.js` + `run_e2e_node_capability.sh`，端口 8391/8390）在真实 Git Bash 下验证「能力」Tab 可见性与默认勾选。索引章节 §5 新增 e2e 套件说明 |
| v1.2 | 2026-09-14 | 新增 §7：任务调试弹窗规则（R-11 同名函数覆盖禁令、R-12 折叠默认收缩、R-13 loop 类型 `e2e-test`；初稿误编为 R-6/R-7/R-8，与代码注释里引用的 R-11/R-12 冲突，v1.3 已归位）；新增 e2e 套件 `task_debug_modal`（端口 8389/8388）与静态检查 `e2e/check_dup_functions.js`；修正 `e2e_node_capability` 套件的 reset 类型与节点编辑入口选择器 |
| v1.3 | 2026-09-14 | 新增 R-14：任务调试弹窗改为满屏窗体（复用画布弹窗 `rf-modal` / `rf-canvas-modal` 规范）；补充 §8 交互锚点；修复 `verify_task_debug_modal.js` 的参数解析错误（原按 `argv[2]=BASE`/`argv[3]=WID` 解析，而 runner 只传 WID，导致套件必定以「缺少 workerId」退出 2），并新增 6 条满屏窗体断言 |
| v1.4 | 2026-09-14 | 新增 R-15：调试弹窗工具栏（测试 / 复杂 / 复制）——`openTaskDebugModal` 抽出 `loadDebug()`，用 `currentReq` + `rawMode` 支撑三枚只读按钮；`style.css` 新增 `.n8n-debug-toolbar` / `.n8n-debug-btn(.active)` / `.n8n-debug-raw`；`verify_task_debug_modal.js` 新增 8 条断言（含剪贴板 hook 校验），套件 **27/27 PASS** |
| v1.5 | 2026-09-14 | 新增 R-16：判定三态（`Judgment.Skipped` / `SkipReason` + `normalizeJudgment`），解决「非前端/JS 项目 E2E 反复重跑」——`e2e.go` 接入 `normalizeJudgment` 并增强 `e2ePrompt` 让模型返回 skipped；`engine.go::matchRule` 增 `e2e:skip` 路由；前端 e2e verdict 占位符/帮助文案加 `skip`；新增单测 `TestNormalizeJudgment` / `TestParseJudgmentSkipped` / `TestMatchRuleE2ESkip`，`go test ./internal/loop/...` 全过 |
| v1.6 | 2026-09-14 | 新增 R-17：模型请求「提交前即时入库」——`loopSessionState.ModelStep` 在 `callModelWithRetry` 前触发 `onModelSubmit` 钩子；`model.go` 接线 `SetOnModelSubmit` + `ctx.PersistNow()`；`NodeContext` 增 `PersistNodeRun` / `PersistNow()`，`engine.go::executeNode` 注入 `Update` sink 且 `NodeRun` 先行 `Create`；`getTaskRunStats` 的 `latestModelRequest` 因此可在模型生成期间/中途停止时查到 `request_json`。新增单测 `TestModelExecutorPersistsRequestBeforeSubmit` / `TestModelExecutorNoPersistInTestMode`，`go test ./internal/loop/... ./internal/agent/...` 全过 |
| v1.7 | 2026-09-14 | 新增 R-18：按「用户意图 / 产物」决定是否跑 E2E（A+B 组合）——`context.go` 增运行期共享标志 `ArtifactsProduced` + `MarkArtifactProduced()`/`ArtifactsProducedVal()`；`tools.go` 的 `isArtifactTool` 在写文件/浏览器类工具调用时置位；`engine.go::runGraph` 跨节点注入该指针（节点测试强制 `true`）；`e2e.go` 顶部加零成本 A 闸门（无产物→`skipped` 且不发 LLM 调用）并让 `e2ePrompt` 纳入用户原始任务做 B 意图分类；新增单测 `TestE2EExecutor_ArtifactGateSkipsWithoutLLM`/`WithArtifactProceeds`/`TestE2EPrompt_IncludesTask`/`TestToolsExecutor_MarkArtifactProduced`，`go test ./internal/loop/... ./internal/agent/...` 全过 |
| v1.8 | 2026-09-15 | 新增 R-19（初版 8 节点/9 边）：`templates.go::seedE2ETest` 新增 `tools2(执行测试)`，`layout.go` 主链游走支持「穿过 tools 节点」；更新 `TestLoopTemplateGraphs`、`TestLoopDefaultPositionsE2ETemplate`，新增 `e2e/verify_e2e_canvas_topology.js`。**该拓扑被 v1.9 重做** |
| v1.9 | 2026-09-15 | **重做 R-19 → 7 节点/8 边 e2e 自环收敛**：收敛判据从「测试 verdict(pass/fail)」改为「e2e 节点本轮是否产出工具调用」。`seedE2ETest` 移除 `tools2`/`resultBranch`，新增 `branch2(测试收敛)`；`e2e.go` 改为工具调用式测试智能体（自环 `branch2→e2e`，结束 `branch2→end`）；`verify_e2e_canvas_topology.js` 改读 `branchCond.rules`（API 暴露 `branchCond`/`branch_cond` 对象，非 `branch_cond_json` 原始列）。`go test ./internal/loop/...` 全过，`bash e2e/run_e2e_canvas_topology.sh` **8/8 PASS** |
| v1.10 | 2026-09-22 | 新增 R-20：A 闸门首次命中由 `skipped` 改判 `fail` 并经 Reflexion 回喂 `[模型思考]`，第二次起才 `skipped`（配额常量 `noArtifactRetryAllowance=1` + `E2EState.NoArtifactStrikes`）；`branch2(测试收敛)` 的 `fail` 边从接回 e2e 改为接回 model；R-18 的第 4 条同步标注「已被 R-20 修订」。围栏：3 条 Go 单测 + `e2e_canvas_topology`（11/11）+ `e2e_detail_panel`（24/24），并做变异验证（allowance 置 0 ⇒ 回炉相关 8 条断言全红） |

---

## 7. 任务调试弹窗与前端静态检查规则（v1.2 新增 / v1.3 补充）

### R-11 前端静态脚本禁止同名函数声明

**问题**：JS 的函数声明会被提升，同作用域内的同名 `function` **后者静默覆盖前者**——不报错、不警告。调用处只会拿到一个语焉不详的运行时错误。

**事故**：新写的 `collapsibleSection(title, subtitle, bodyEl, opts)` 返回 `{el, body, set}`，但文件里早已存在旧版 `collapsibleSection(title, content, expanded)`（供 `renderRoundCard` 使用）且定义在更后面 → 新函数被覆盖 → 调用方取 `.el` 得到 `undefined` → `appendChild` 抛
`Failed to execute 'appendChild' on 'Node': parameter 1 is not of type 'Node'` → 弹窗显示「加载失败」，看起来像接口故障。

**规则**：

1. 同一**交付单元**内不得出现两个同名 `function` 声明（交付单元 = 浏览器实际拿到的整个脚本；前端切成 `static/split/…` 分片后，**跨分片同名同样互相覆盖**）；新增辅助函数前先按拼接后的整体检索该名字。
2. 旧函数被更通用实现取代时，**重命名新函数**（如 `dbgCollapsibleSection`），不要删除旧函数后复用名字——旧函数的其他调用点未必都在同一层作用域可见。
3. 守卫：`node e2e/check_dup_functions.js`（缺省把 `src/internal/web/static/` 下每个交付单元的分片**按交付顺序拼接**后扫描，口径与 `webstatic.Read` 一致），有重复即退出码 1。
4. 守卫自己也要证明有牙齿：`node e2e/check_dup_functions.js --selftest` 断言「合成夹具能被抓到 / 字符串内部的 `function` 不误报 / 真实语料里被抹成空白的声明数为 0」。两步都已接进 `e2e/run_harness_selfcheck.sh` 的步骤 0，红则整套件红。

### R-7 调试弹窗折叠状态与错误文案

| 项 | 规则 |
|---|---|
| 默认状态 | 「提交配置」「提交工具」「提交数据·消息」三个大区、每条消息卡片、每个工具调用子项**全部默认收缩** |
| 初始化 | 折叠区块必须**显式调用** `set(!!defaultOpen)` 完成初始态；仅在 `defaultOpen` 为真时调用 `set` 是错的——body 会保持默认可见 |
| 错误区分 | 接口失败显示「加载失败」；渲染异常显示「渲染失败」并写 `log('err','ui',…)` 诊断缓冲。**不得把前端渲染 bug 伪装成接口故障** |
| 日志 | 遵守前端调试日志规范：走 `log(level, tag, …)`，禁止裸 `console.*`，禁止 `console.error` |

### R-13 e2e 套件选择 loop 类型必须用 `e2e-test`

合法 loop 类型只有 `standard` / `simple` / `reflection` / `plan-execute` / `e2e-test`（`dao.IsValidLoopType`）。
传 `e2e` 之类未知值**不会报错**，`NormalizeLoopType` 会静默回退 `standard`，于是画布被替换成 `start→model→branch→tools→end`，
断言必然卡在「找不到 `.rf-cnode.rf-e2e`」。排查这类失败时，先确认画布 `loopType` 与节点列表，而不是怀疑选择器。

> 节点**类型** `e2e`（`.rf-cnode.rf-e2e`）与画布**loop 类型** `e2e-test` 是两回事，勿混淆。

### R-14 调试弹窗满屏窗体（复用 `rf-modal` / `rf-canvas-modal` 规范）

**问题**：旧实现把调试弹窗做成局限式窗体（`modal-box` 固定 `720px` + `max-height: 86vh`），而它的内容量级（配置 pill / 工具清单可达 79 项 / 完整消息体与工具调用 JSON）远超普通弹窗 —— 窄窗体把正文挤成细长条，用户要点开折叠区后反复在小窗口内滚动。

**规则**：

| 项 | 规则 |
|---|---|
| 窗体规范 | 复用画布弹窗的满屏规范：同时挂 `rf-modal` 与 `rf-canvas-modal`，铺满视口（`100vw × 100vh`）、去边框/圆角/阴影 |
| 布局 | 标题栏 `flex-shrink: 0` 固定，正文吃满余高并**独立纵向滚动**（`overflow-y: auto`） |
| ⚠️ 优先级陷阱 | 画布规范里的 `.rf-canvas-modal .modal-body { padding:0; gap:0; max-height:none; overflow:hidden }` 是 2 类选择器；调试弹窗自身的 `.n8n-debug-body { padding:16px 18px; gap:18px }` 只有 1 类，**会被反向清零**。因此满屏样式必须用 3 类选择器（`.n8n-debug-modal.rf-canvas-modal .n8n-debug-body`）显式恢复内边距与滚动 |
| 断言 | `e2e/verify_task_debug_modal.js` 断言窗体尺寸 ≥ 视口、圆角/边框为 0、正文 `padding-top ≥ 8`、`overflow-y` 可滚动、无横向溢出 —— 只断言类名挂上是不够的，必须锁住「样式没被反向清零」 |

**一条经验**：任何「复用另一处满屏/容器样式」的改动，都要先查那套样式是否用了**后代选择器批量改动子元素**；批量规则一旦命中复用方，修复只能靠更高优先级，靠「写在后面」是不行的。

### R-15 调试弹窗工具栏（测试 / 复杂 / 复制）

**背景**：调试弹窗只读展示 `latestModelRequest`，排查时需要在弹窗内就地重拉、看完整原始 JSON、并把 JSON 拷走。三枚按钮全部为**前端只读动作**，不引入写接口：

| 按钮 | 文案切换 | 行为 | 约束 |
|---|---|---|---|
| 测试 | 固定「测试」 | 清空正文 → 显示「加载中…」→ 重新 `GET …/run-stats` → 按当前视图（简洁/复杂）重绘 | **只读重拉，不删除任何任务数据**。后端 `run-stats` 本就是 GET 聚合，不存在「清空」写接口；如确需真清空需另立接口 |
| 复杂 | 复杂 ⇄ 简洁 | 切换 `rawMode`：开启时正文改为 `<pre class="n8n-debug-pre n8n-debug-raw">` 输出 `JSON.stringify(currentReq, null, 2)`（含 `_nodeRunId` / `_startedAt` 元字段）；按钮加 `.active` | 复用上次拉取的 `currentReq`，**不重新请求** |
| 复制 | 固定「复制」 | 把 `JSON.stringify(currentReq, null, 2)` 写入剪贴板 | 复用全局 `copyTextWithHint(text, btn)`（内含 `execCommand` 降级 + 气泡提示），**禁止另写一份同名复制函数**（否则撞 R-11） |

**规则**：

1. 拉取逻辑抽成单一 `loadDebug()`，测试按钮直接复用；`currentReq` 保存在闭包里供复杂/复制读取。
2. 复杂视图与简洁视图共用同一份数据，切换只重绘不重拉，避免反复打接口。
3. 剪贴板必须走 `copyTextWithHint`，不要直接裸调 `navigator.clipboard.writeText` 而丢掉降级路径。

**e2e 断言（`verify_task_debug_modal.js`）**：三按钮文案齐全；测试按钮点击后先现「加载中…」再重绘且无「加载失败」、仍渲染三大区；复杂按钮切到 `.n8n-debug-raw` 且文案变「简洁」并加 `.active`，可切回；复制按钮写入的是合法 JSON 且含 `model` 字段。
⚠️ headless 下真实剪贴板权限不可靠（`readText` 抛 `NotAllowedError`），故断言改为**点击前 hook `navigator.clipboard.writeText` 捕获实参**再 `JSON.parse` 校验，不依赖真实剪贴板读写。

### 8. 调试弹窗交互锚点（供 e2e 复用）

| 目标 | 选择器 |
|---|---|
| 打开画布 | `#btnOpenAgentLoopChatHead` |
| 画布节点 | `.rf-cnode.rf-<type>[data-nid]` |
| 打开节点编辑弹窗 | 先点选节点 → 侧栏 `.rf-cv-side [data-cv="edit-node"][data-nid="…"]`；兜底 `dblclick` 节点本体 |
| 任务行 🐛 | `#sessionTaskList .task-row[data-task-id="…"] .debug-btn`（面板可能收起，可派发 `click()` 绕过可见性） |
| 调试弹窗 | `#taskDebugModal`，折叠标题 `.n8n-debug-sec-head`，配置 pill `.n8n-debug-pill`，工具项 `.n8n-debug-tool-name`，消息角色 `.n8n-debug-role` |
| 调试弹窗满屏窗体 | `#taskDebugModal` 根节点挂 `rf-modal rf-canvas-modal n8n-debug-modal`，窗体 `.n8n-debug-box`，正文 `.n8n-debug-body` |
| 调试弹窗工具栏 | `.n8n-debug-toolbar .n8n-debug-btn`（依次 测试/复杂/复制；复杂激活时文案变「简洁」并加 `.active`）；复杂视图 `pre.n8n-debug-raw` |

### R-16 判定三态：非前端/JS 项目不再反复重跑 E2E（2026-09-14）

**问题**：用户项目不是前端/JS 项目（纯后端 API、CLI、算法库、数据管道等）时，e2e-test 画布的 E2E 节点会陷入反复重跑——`start→model→…→tools2→e2e→fail→model→…→tools2→e2e→fail→…` 直到撞上全局调用上限（默认 5000 次模型调用 / 48h）才停。

**根因**：旧 `Judgment` 只有 `pass / fail` 两态，「本次评估根本不适用」只能被迫用 `pass=false` 表达。而 e2e-test 模板的结果分流规则是 `e2e(fail) → 回 model 修复`，于是「不适用」被当成「存在待修复缺陷」→ 触发修复回环。

**解决方案（三态化）**：

1. **后端判定三态**（`src/internal/loop/nodes/judgment.go`）：`Judgment` 新增 `Skipped bool` / `SkipReason string`。`normalizeJudgment(j)` 在 `skipped` 时强制 `Pass=true`——语义上「不适用 = 走通过路径结束」，而非失败。
   ⚠️ **调用顺序红线**：`normalizeJudgment` 必须在 `applyPassScore` **之后**调用（`passScore>0` 时 skipped 的 `score=0` 会先被阈值压成 `false`，本函数再纠正）。
2. **提示词增强**（`e2e.go::e2ePrompt`）：明确指示模型「无可测 UI 页面（非前端/JS 项目）时返回 `{"skipped": true, "skipReason": "…", "score": 0}`，不要强行判 pass/fail」。
3. **引擎路由**（`engine.go::matchRule` `case "e2e"`）：新增 `case "skip": return j.Skipped`，供高级用户显式配 `verdict=skip` 单独分流。默认模板（仅 `pass`/`fail`）下，因 `normalizeJudgment` 把 skipped 强制 `Pass=true`，自动命中 `e2e:pass→end` 结束，**不需改分支即可止血**。
4. **前端提示**（`agentloop.js`）：e2e 规则的 verdict 占位符改为 `pass / fail / skip`，帮助文案注明 skip 不触发修复回环。

**校验**：
- 单测 `judgment_test.go::TestNormalizeJudgment`（skipped→Pass=true，且 `applyPassScore` 压为负后再纠正、负分归零、非 skipped 不受影响、nil 安全）。
- 单测 `judgment_test.go::TestParseJudgmentSkipped`（`skipped`/`skip`/`skip_reason`/`reason` 及包裹文字中提取 JSON 的容错）。
- 单测 `engine_matchrule_internal_test.go::TestMatchRuleE2ESkip`（pass/fail/skip 三态路由 + nil 判定不命中）。
- `go build` 重编 `server.exe`；`go test ./internal/loop/...` 全过；`node --check agentloop.js` 通过。

### R-17 模型请求「提交前即时入库」：调试面板在生成期间即可查到 request_json（2026-09-14）

**问题**：任务调试弹窗要展示「下游 LLM 请求」（用户给了 `request_json` 截图），但旧实现只在 `ModelStep` **返回后**才把请求写入 `agentloop_node_runs.request_json`（节点结束时的 `Update`）。于是模型还在生成、或任务被中途停止时，调试面板轮询接口查不到本次提交——「返回后才能查询到数据」。

**根因**：`model.go` 在 `ModelStep` 返回后才经 `lastRequestExposer.LastRequest()` 读请求并赋值 `ctx.NodeRun.RequestJSON`，落库发生在 `executeNode` 末尾的 `Update`。提交动作与落库动作被「模型返回」这道墙隔开。

**解决方案（提交前落库）**：

1. **会话侧钩子**（`src/internal/agent/impl/loop_session.go`）：`loopSessionState` 新增 `onModelSubmit func(*model.ChatRequest)` 字段与 `SetOnModelSubmit(fn)` 方法（故意不进 `agentsvc.LoopSession` 接口——测试桩无需实现）。`ModelStep` 在请求组装完成、`s.lastReq = cr` 之后、**`callModelWithRetry(cr)` 之前**触发 `s.onModelSubmit(cr)`。回调语义约定：只做落库，不阻塞、不改请求。
2. **节点侧接线**（`src/internal/loop/nodes/model.go`）：`ModelExecutor.Execute` 在调用 `ctx.LS.ModelStep` 前 `SetOnModelSubmit`，钩子内 `ctx.NodeRun.RequestJSON = req.ToJSON().JSON()` 后 `ctx.PersistNow()`；`defer SetOnModelSubmit(nil)` 用后即清（避免同一会话后续 model 节点误写）。`lastRequestExposer` 兜底赋值保留作无钩子会话的兼容。
3. **即时落库能力**（`src/internal/loop/nodes/context.go`）：`NodeContext` 新增 `PersistNodeRun func(*loopdao.LoopNodeRun)` 与 `PersistNow()`——`Persist=true` 且注入了 sink 时立即 `Update(nr)`；`Persist=false`（节点测试）或 sink 为空时为安全空操作。`engine.go::executeNode` 注入 `PersistNodeRun: func(nr){ e.deps.NodeRuns.Update(nr) }`，且 `NodeRun` 行已在 `Execute` 前 `Create`，故提交前 `Update` 命中已存在行。
4. **DAO 链路完整**（`src/internal/loop/dao/sqlite.go`）：`request_json` 已贯通 entity / INSERT / UPDATE / SELECT / scan 五处（R-16 前置红线），`Update` 的 SET 子句含 `request_json=?`。

**效果**：调试面板的「最近一次模型请求」（`loop_handler.go::getTaskRunStats` 的 `latestModelRequest`，取最新 model 节点且 `RequestJSON` 非空）在模型生成期间、乃至任务中途停止时即可查到；不再等返回/节点结束。

**校验**：
- 单测 `model_persist_test.go::TestModelExecutorPersistsRequestBeforeSubmit`：用 `hookLS` 复刻「组装→触发提交回调→返回」时序，断言 `postHook` 时刻 `PersistNodeRun` 已拿到非空 `request_json`、且 `preHook` 时刻尚未落库（证明是提交前写入）。
- 单测 `model_persist_test.go::TestModelExecutorNoPersistInTestMode`：`Persist=false` 时 `PersistNodeRun` 不被调用（节点测试不污染真实运行历史）。
- `go build` 重编 `server.exe`；`go test ./internal/loop/... ./internal/agent/...` 全过。

### R-19 E2E 浏览器测试默认模板拓扑（7 节点 / 8 边，e2e 自环收敛，2026-09-15）

**目标**：把「E2E 浏览器测试」默认画布的拓扑从「按测试结果 verdict 分流（pass/fail）」改为「按 E2E 节点本轮是否产出工具调用收敛」——E2E 节点本身就是一个「对上游节点产出做 E2E 测试与修复」的可调工具智能体：本轮执行=一次测试迭代（可调用浏览器自动化 / 修复工具），有工具调用则自环回 e2e 继续测，无工具调用（已收敛、给出结论）则结束工作。

**拓扑结构**：

```text
start → model → branch(是否调用工具)
                    ├─[toolcalls:none]→ e2e(E2E测试)
                    └─[toolcalls:any ]→ tools(执行工具) ──→ model(回环构建)

e2e → branch2(测试收敛)
          ├─[toolcalls:none]→ end          // 无工具调用=已给结论=收敛=结束
          └─[toolcalls:any ]→ e2e          // 有工具调用=继续测=自环
```

**节点/边数**：7 节点（start×1 / model×1 / branch×2 / tools×1 / e2e×1 / end×1），8 边。

**关键约定（避开两处历史坑）**：

- **布局主链靠「出边 Seq 取高」**（`layout.go::betterChainEdge` 优先选 Seq 更大者为下一主链节点，低 Seq 出边视为旁路/回边）：
  - `branch→e2e` 必须 `Seq=2`（主链），`branch→tools` 必须 `Seq=1`（旁路回环）；否则 tools 会被排到主链行、e2e 被挤出。
  - `branch2→end` 必须 `Seq=2`（主链），`branch2→e2e` 必须 `Seq=1`（自环回边）。
- **分支条件在 API 中暴露为 `branchCond` / `branch_cond`（已解析对象），不是 `branch_cond_json`（那是 DB 原始列，API 不返回）**。前端 / e2e 断言要直接读 `branchCond.rules`，不要再 `JSON.parse(branch_cond_json)`（会得到 `undefined` → 误判 FAIL）。原因：`dao/entities.go::ToJSON` 只 `o.Put("branchCond", n.BranchCond().Copy())`，`branchCondJson` 字段 tag 仅用于结构体内部，未进对外 JSON。

**实现位置**：

- `src/internal/loop/dao/templates.go::seedE2ETest`：移除 `tools2` 与 `resultBranch(测试结果分支)`，新增 `branch2(测试收敛)`；`branch` 规则 `toolcalls:none→e2e`(Seq2 主) / `toolcalls:any→tools`(Seq1 旁路)；`branch2` 规则 `toolcalls:none→end`(Seq2 主) / `toolcalls:any→e2e`(Seq1 自环)；`e2e.WorkSystemPrompt` 改为「测试与修复专家…发现问题直接修复（写文件/重跑命令），直到全部通过」。
- `src/internal/loop/nodes/e2e.go::E2EExecutor`：改为工具调用式测试智能体——A 闸门（无工件零成本跳过，并 `ctx.SetLastToolCalls(nil)`）→ `evalLS.ModelStep` → 捕获 `resp.ToolCalls` 并 `ctx.SetLastToolCalls(calls)` → `evalLS.ToolStep(calls)`（在隔离 eval 会话写盘修复）；裁定 `parseJudgment`+`applyPassScore`+`normalizeJudgment` 仅作可观测展示，**不参与路由**（路由只看工具调用）。
- `src/internal/loop/dao/layout.go::LoopDefaultPositions`：保持主链游走「Seq 取高」；`tools` 节点落到主链上方 aux 行（model↔branch 之间）。

**校验**：

- Go 单测 `services/templates_test.go::TestLoopTemplateGraphs`：E2E 模板节点 7 / 边 8 / 类型分布 `{branch:2, tools:1, ...}`。
- Go 单测 `odes/layout_test.go::TestLoopDefaultPositionsE2ETemplate`：主链 `start,model,branch,e2e,branch2,end` 在同一行，`tools` 在 model-branch 上方 aux 行。
- Go 单测 `nodes/e2e_test.go::TestE2EExecutor_ToolCallsDriveSelfLoop`：e2e 把自己的工具调用写入 `LastToolCalls` 并执行 `ToolStep`。
- Playwright e2e `e2e/verify_e2e_canvas_topology.js`：打开画布弹窗后 API 返回 7 节点/8 边，并断言「测试收敛」分支规则 `toolcalls:any→e2e` / `toolcalls:none→end`（读 `branchCond.rules`）。
- `go test ./internal/loop/...`、`go vet ./internal/loop/...`、`go build -o server.exe` 全通过；`bash e2e/run_e2e_canvas_topology.sh` **8/8 PASS**。

---

### R-20 零产物不再被零成本吞掉：A 闸门首轮判 fail 回炉，`fail` 边接回模型思考（2026-09-22）

**问题**：用户截图指认「画布上没有工具执行节点，也没写 e2e 测试代码进行测试」。根因在 A 闸门的判据：
`model` 一次没写文件 → A 闸门直接 `skipped` → 默认 `e2e:pass→end` ⇒ 「什么都没实现」被零成本吞掉，
画布照样报「完成」。R-18 买到的安静换来的是假完成。

**修法（改判据，不改零成本）**：
1. **A 闸门首次命中置 `fail`**（不是 skip），根因经 Reflexion 通道回喂下一次生成：
   `ctx.Reflect.Record(...)` + `ctx.Inject(Render())`，文案点名「先用 `write_file` / `create_files` /
   `search_replace` 把要交付的文件真实写入工作区，再回来跑 E2E」。仍**不建会话、不发 LLM 调用**。
2. **`fail` 边接回 `[模型思考]`**（`seedE2ETest` 的 `branch2` 规则改为
   `e2e:fail→model` / `e2e:pass→end` / `e2e:skip→end`，default end）：**不能接回 e2e** ——
   自环回 e2e 时没人被要求写文件，只会拿同一份空清单反复重测。
3. **纯问答配额**：常量 `noArtifactRetryAllowance = 1` + run 级 `E2EState.NoArtifactStrikes[nodeID]`
   （`BumpNoArtifact`）。第二次起回到 `skipped` 收尾 —— hello 类任务最多被买单一轮，R-18 的动机保住。
   闸门命中**不占用** `Iterations` 测试迭代预算。
4. 回炉轮的节点状态仍是 `passed`（"节点执行成功" ≠ "任务通过"），`NodeRun.Output` 只做展示装饰，
   引擎不会用它覆盖 `LastOutput`（R-17 纪律不变）。

**播种陈旧性**：`templates.go` 的改动对**已存在**画布不生效，存量 worker 需重新「加载默认画布」；
停在旧拓扑（`fail→e2e`）时也由 strike 计数兜住，两轮内收敛，不会烧满 12 轮。

**校验**：
- 单测 `nodes/e2e_test.go::TestE2EExecutor_ArtifactGateFailsOnceThenSkips`（首轮 fail、零 LLM 调用、
  陈旧 toolCalls 被清、`Iterations` 不涨；次轮 skipped+pass、`NoArtifactStrikes=2`）。
- 单测 `nodes/pipeline_inject_test.go::TestE2ENoArtifactFailReachesModel`（回喂文本真的进入下一次 model 提示词）。
- 单测 `services/templates_test.go::TestSeedE2ETestConvergenceRoutesToModel`（verdict 路由穷举 + 边级 `conv→model` 存在、`conv→e2e` 不存在）。
- Playwright：`e2e_canvas_topology`（8 节点/9 边 + `fail→model` 回炉边 + 不再有 e2e 自环边）、
  `e2e_detail_panel`（真 DOM 里两轮 e2e：`✗ 不通过` 徽章 + issues 逐字；次轮「未发起测试」= skipReason 逐字）。
- 变异验证：`noArtifactRetryAllowance` 改 0（= 修前行为）⇒ `e2e_detail_panel` A7/A8/A9/A10/A11 + D6/D7/D8 全红；
  改 `gateNoArtifactBackToModel` 的 `SetLastToolCalls`/Reflect 接线 ⇒ 对应 Go 单测红。


