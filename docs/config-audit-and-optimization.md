# 配置系统审计与优化方案

> 范围：`mowen-go-v` 的「全局配置 / worker 配置」两层体系及其在 agent loop、画布 loop、工具调用链路中的实际生效情况。
> 触发：用户反馈「很多 worker 配置在程序中根本没生效」+「worker 没勾选的工具仍被调用」。
> 结论：**已定位并修复一批「worker 覆盖被忽略」的根因**；并针对存储冗余、易用性做了优化。

---

## 1. 配置架构总览

系统存在 **三层配置源**，按优先级从低到高叠加：

| 层级 | 来源 | 是否运行时可改 | 说明 |
|------|------|----------------|------|
| L0 全局默认（资源） | `src/internal/config/resources/*.properties`（嵌入） | 否（编译期） | 出厂默认值，代码内兜底值必须与之对齐 |
| L1 全局配置（库） | `aiManagementConfig`（内存）→ 由 `PUT /api/ai/config` 改写；对应 DB 表 `global_default` / `global_default_model` | 是 | 运行期唯一权威全局值，**热更新不换指针**（原地改 props） |
| L2 worker 局部覆盖 | `workers.config`（JSON 列）+ `workers.model_config` | 是 | 新建 worker 时由 L1 派生种子；运行中保存即时失效缓存 |

### 关键数据流

```
resources/*.properties  ──(启动加载)──▶  aiManagementConfig (L1 基底)
                                          │
                                          │  NewMergedConfig(base, worker.ConfigJSON())
                                          ▼
                                   mergedConfig{effCfg}  ──▶  agent loop / 画布 loop / 工具调用
                                          ▲
                              workers.config (L2 覆盖，平铺 getter 名键)
```

- **合并点**：`config.NewMergedConfig(base, override)`（`src/internal/config/merged.go`）。override 为 `nil` 时等价于 base；override 出现的「平铺 getter 名键」（`maxLoopRounds`、`stagnationThreshold`、`loopThreshold`、`toolOutputLimit`…）优先，否则回落 L1。
- **只读字段**（路径/端口/版本）始终取自 base，无法被 worker 覆盖——符合预期。
- **能力开关**（tools/skills/mcp 的 `enabled` / `disabled`）不走 `mergedConfig` 平铺键，而是 `tools/skills/mcp` 嵌套结构，需专用合并逻辑（见 §4）。

---

## 2. 配置键审计表

下列为 worker 弹窗「运行参数」面板暴露的键（`CONFIG_SCHEMA`），以及它们在 agent loop 中的**实际生效情况**。

| 配置键（worker.config） | 含义 | 合并函数 | 修复前是否按 worker 生效 | 修复后 |
|--------------------------|------|----------|--------------------------|--------|
| `maxLoopRounds` | agent loop 最大轮次 | `resolveContextConfig` | ❌ 读全局 `a.config.MaxLoopRounds()` | ✅ |
| `stagnationThreshold` | 停滞护栏阈值 | `resolveContextConfig` | ❌ 读全局 | ✅ |
| `stagnationFeedbackAt` | 停滞反馈起点 | `resolveContextConfig` | ❌ 读全局 | ✅ |
| `stagnationFeedback` | 停滞反馈开关 | `resolveContextConfig` | ❌ 读全局 | ✅ |
| `loopThreshold` | 重复调用打转阈值（`loop_detected`） | `resolveContextConfig` | ❌ 读全局 `a.config.LoopThreshold()` | ✅ |
| `attachTextCap` | 附件文本注入上限 | `resolveContextConfig` | ❌ 读全局 | ✅ |
| `toolOutputLimit` | 工具输出回灌模型上限 | `resolveContextConfig` | ❌ 读全局 | ✅ |
| `eventOutputLimit` | 工具输出事件上限 | `resolveContextConfig` | ❌ 读全局 | ✅ |
| `modelRetryCount` | 模型失败重试次数 | `resolveRetryMax` | ✅（已合并，但 `loop_session` 兜底分支曾读全局） | ✅ |
| `loopMaxModelCalls` | 画布 loop 模型调用上限 | **engine.go 合并** | ❌ 恒用 `e.params.CallLimit`（启动期烘焙全局值） | ✅ |
| `loopTimeLimitMs` | 画布 loop 总时长上限 | **engine.go 合并** | ❌ 恒用 `e.params.TimeLimitMs` | ✅ |
| `contextMaxTokens` / `contextCharBudget` / `contextTokenBudget` / `contextHeadProtect` / `contextTailRatio` / `contextToolResultMaxChars` | 上下文预算 | `resolveContextConfig` | ✅ 已生效 | ✅ |
| `queueMaxPerSession` / `sseIdleMs` / `wireIdleMs` | SSE/入站队列 | `resolveContextConfig` | ✅ 已生效 | ✅ |
| `tools/skills/mcp.enabled` | 能力主开关 | `effectiveWorkerCapabilityConfig` | ❌ **后端从未生效** | ✅ |
| `tools/skills/mcp.disabled[]` | 能力禁用名单 | `effectiveWorkerCapabilityConfig` + `toolDisabledNames` | ❌ 仅读 worker.config，未合并 L1 `ai.worker.defaults` | ✅ |
| `model_config`（baseUrl/model/…） | 模型连接参数 | `ModelConfig.Merge` | ✅ 新建会话生效；**运行中切换不重建客户端** | ⚠️ 见 §6 边界 |

> 审计结论：约 **10 个运行期参数 + 能力开关** 此前在 worker 维度被静默忽略，全部指向同一类错误——「合并配置（`resolveContextConfig`/`resolveRetryMax`）只在部分调用点使用，其余调用点直接读全局 `a.config`」。

---

## 3. 根因分析

### 3.1 为什么 worker 覆盖被忽略
`resolveContextConfig` / `resolveRetryMax` 是正确的合并范式，但**只在少数调用点被采用**。其余调用点（如下）直接读 `a.config`（全局），导致 worker 覆盖形同虚设：

修复前（`default_agent.go`）：
```go
maxRounds := maxIntLocal(1, a.config.MaxLoopRounds())          // 全局，忽略 worker
stagnation := guard.NewStagnationDetector(a.config.StagnationThreshold(), ...)  // 全局
if seen >= a.config.LoopThreshold() { ... }                    // 全局
forModel := clip(r.Output, a.config.ToolOutputLimit())         // 全局
```

### 3.2 为什么「没勾选的工具仍被调用」
两层叠加问题：
1. `toolDisabledNames(req)` 只读取 `req.Worker.ConfigJSON()`，**未与 L1 `ai.worker.defaults` 合并** → 全局默认禁用项在 worker 维度丢失；
2. 模型层过滤（从 toolSpecs 剔除）只是「软约束」：模型在长任务缓存上下文、或保存发生在生成中途时仍可能产出被禁调用，`execTool` 会照常执行；
3. `tools/skills/mcp` 的 `enabled=false` 主开关后端完全没消费。

### 3.3 为什么画布 loop 上限不生效
`engine.startRun` 在启动期把全局配置烘焙进 `e.params.CallLimit/TimeLimitMs`，整轮 loop 都用这俩常量；worker 弹窗里配的 `loopMaxModelCalls`/`loopTimeLimitMs` 从未进入合并。

---

## 4. 已落地的修复

### 4.1 工具/能力禁用合并（含主开关）
`src/internal/agent/impl/default_agent.go`：
- 新增 `effectiveWorkerCapabilityConfig(globalDefaults, override, tools)`：按类别（`tools/skills/mcp`）合并 L1 默认与 worker/节点局部覆盖；局部覆盖存在时**整体替换**全局默认，否则继承全局默认。
- 当某能力 `enabled=false` 时，把该类别下所有已知工具名加入 `disabled`（类别判定与前端一致：`tools`=group≠skill/mcp，`skills`=group==skill，`mcp`=group==mcp）。
- `toolDisabledNames(req, globalDefaults, tools)` 改为读取合并后的生效配置；`handleToolCalls` 传入 `a.config.WorkerDefaults()` 与 `a.tools`。
- `loop_session.go` 的 `disabledToolNames()` 同样合并全局默认与节点覆盖 `effConfig`，并防御 nil。

### 4.2 执行期兜底拦截（第二道保险）
`handleToolCalls` 新增 `denied` 黑名单参数：命中禁用名单的工具**跳过执行**，回告模型「工具已在 worker 配置中被禁用，本次跳过执行」，并记 `loop:skip-disabled` 诊断日志。内置 loop 与画布 loop 两条链路都传入最新禁用集。

### 4.3 运行期参数按 worker 生效
- `default_agent.go`：`Run` / `runAgentLoop` / `processResponse` / `runRound` / `handleToolCalls` / `execTool` 全部改为用 `resolveContextConfig(a.config, req.Worker)` 合并后的 `effCfg` 读取 `maxLoopRounds` / 停滞阈值 / `loopThreshold` / `attachTextCap` / `toolOutputLimit` / `eventOutputLimit`。
- `loop_session.go`：`NewLoopSession` 的停滞/打转检测器与 `maxRounds` 改用 `effCfg`；`ModelRetryCount` 兜底分支改 `resolveRetryMax`。
- `engine.go`：`runGraph` 在 `e.deps.Config != nil` 时合并 `host.ConfigJSON()` 取 `LoopMaxModelCalls` / `LoopTimeLimitMs`；`deps.Config` 为 nil（单测/回退）时沿用 `e.params`，保持兼容。

### 4.4 运行中即时生效（上一轮已落地，回顾）
- `worker_handler.go`：`sync.Map` 读穿缓存 + 保存/删除失效；`factory.go` 注入 `SetWorkerReloader`。
- `default_agent.go` / `loop_session.go`：每轮 `reloadWorker` / `refreshWorker` 重拉最新 worker 配置并同步 `req.Mode`、`ctx.SetWorkingDir`，覆盖模式/工作目录/工具禁用全量刷新。

### 4.5 易用性：worker 配置只存差异项
`src/internal/web/static/app.js`：
- `collectConfigFields(container, {mode:'worker'})` 改为**仅返回与全局默认 `CONFIG_VALUES` 不同的覆盖项**（未改则空对象），与 `tools/skills/mcp` 既有逻辑一致；使 `worker.config` 最小、可读，「已覆盖」标注有意义，契合「新增 worker 用全局初始化」语义。
- worker 弹窗新增「**一键继承全局**」按钮（footer 左侧），清空本地覆盖并重渲染能力目录 + 运行参数面板。

---

## 5. 验证

- `go build -o ../server.exe ./cmd/server` ✅
- `go vet ./internal/agent/... ./internal/loop/... ./internal/config/...` ✅
- `go test -count=1 ./internal/agent/impl/ ./internal/loop/... ./internal/config/... ./internal/web/handler/ ./internal/tool/services/` ✅
- 新增/更新单测：
  - `default_agent_disabled_test.go`：`TestHandleToolCallsSkipsDisabled`（禁用兜底）、`TestToolDisabledNames_MergesGlobalDefaults`（全局默认合并）、`TestToolDisabledNames_EnabledFalseBlocksCategory`（`enabled=false` 主开关）。

> 顺带修复：`internal/config` 既有单测 `TestDefaultModelConfigFromResource` 断言 `MaxRetries=1` 与资源 `model.maxRetries=5` 漂移（资源为权威源），已把测试期望值对齐为 5，无生产行为变更。

---

## 6. 已知边界 / 遗留项

| 项 | 状态 | 说明 |
|----|------|------|
| 运行中切换模型连接参数不重建客户端 | ⚠️ 未修 | `baseUrl`/`model` 改动需新会话/重启才对正在跑的任务生效；worker 保存后下一轮会读到新值，但已建立的模型客户端不重建。如需真正做到「运行中切换模型即时生效」，需在 `reloadWorker` 里重建 client（影响面较大，建议单列需求）。 |
| `mergedConfig` 基为 nil 时 panic | ✅ 已修 | `engine.go` 改为 nil 安全回退 `e.params`。 |
| 全局默认与 worker 覆盖的「语义继承」 | ✅ 明确 | 局部覆盖存在即整体替换该类别默认（符合前端 UI 预期）。 |
| `ai.worker.defaults` 自身是否持久化 | 待确认 | 它是 L1 全局配置的一部分，由 `PUT /api/ai/config` 维护；worker 创建时 `copyWorkerConfig` 派生种子。 |

---

## 7. 进一步优化建议（可选，未实施）

1. **统一合并入口**：把 `resolveContextConfig` / `resolveRetryMax` / `effectiveWorkerCapabilityConfig` 收敛为一个 `EffectiveWorkerConfig(base, worker, nodeOverride, tools)`，避免三处散落的合并逻辑再次漂移。
2. **启动期自检**：服务启动时扫描 `CONFIG_SCHEMA` 每个键，断言其在合并链路上至少被一处 `resolveXxx` 消费；新增「配了但不生效」的键时由单测报警（契约测试）。
3. **能力目录即配置源**：`tools/skills/mcp` 的 `enabled/disabled` 合并依赖 `tools.List()` 实时枚举。建议把「禁用名单」与「主开关」的正向来源固定到 `WorkerDefaults()` 派生，减少对注册表实例的依赖。
4. **模型客户端热重建**：在 `reloadWorker` 内对比 `model_config` 指纹，变化时重建 client 并复用连接池，彻底解决 §6 边界。
5. **worker.config 可读性**：保存时顺便把「已覆盖 vs 继承全局」的差异写入 `Worker` 备注字段，方便运维在 DB 侧直接核对。
