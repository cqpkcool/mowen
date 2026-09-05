# Worker AgentLoop 图「可选默认类型」分析

> 分析对象：`D:\dev\gencode\workspace\agent\grok\mowen-go-v`（worker agentloop 画布系统）。
> 注意：用户给出的 `grok\agent` 目录是上游引擎仓库（pi / codex / opencode / hermes-agent / grok-build），
> 其中 `pi/packages/agent/src/agent-loop.ts` 是**单轮底层 loop 引擎**（stream/turn/tool），
> mowen-go-v 的 `loop/services/engine.go` 在它之上编排出「画布控制流」。
> 「worker agentloop 图 + 可选默认类型」是 mowen-go-v 的独占特性，本文以此为准。

---

## 1. 现状架构（单默认类型）

### 1.1 实体关系（1:1，无图列表）

```
Worker ──(worker_id 主键)──▶ worker_agentloop   (仅 1 行)
                                   │
                                   ├── agentloop_nodes    (start/model/branch/tools/end)
                                   ├── agentloop_edges    (5 条边真实 loop)
                                   ├── agentloop_runs
                                   └── agentloop_node_runs
```

- `worker_agentloop` 表字段：`enabled / mode(strict|closed) / maxIterations / status / layoutVersion`。
- **没有 `loopType` / `templateId` 字段** → 每个 worker 只有一种画布，且只有一种默认形态。

### 1.2 默认图是怎么来的（单一事实来源）

`loop/dao/store.go` 的 `SeedDefaultAgentLoop(db, wid)` → `SeedDefaultGraph(...)`：

```
start → model → branch ─┬─(有工具调用)→ tools → model ─┐
                         └─(否则)────────────────→ end  ┘
```

- `branch` 节点的 `branchCondJSON`：
  ```json
  {"rules":[{"type":"toolcalls","when":"any","to":"<tools.id>"},
            {"type":"always","to":"<end.id>"}]}
  ```
- 5 节点、5 边、`Mode=strict`、`Enabled=true`，worker 创建时幂等 seeds。

### 1.3 节点类型 → 行为映射（engine.go runGraph/executeNode）

| 节点类型 | 执行语义 | 后继路由 |
|---|---|---|
| `start` | 建会话、注入用户消息 | 唯一出边 |
| `model` | 单步调 LLM（复用 worker 的 agent loop） | 有工具调用才进 `tools`，否则跳过 `tools` 直接走其它出边 |
| `branch` | 自身不执行，按 `branchCondJSON` 选一条出边 | 过滤后的出边（首条合法） |
| `tools` | 执行工具（继续/重跑工具步骤） | 通常回环到 `model` |
| `judge` | 对上一步产出做质量判定（pass/score/issues） | 由 branch 依据判定结果路由 |
| `validate` | 等价于 judge + 通过/不通过 | 由 branch 路由 |
| `end` | 产出最终答案并停止 | —（终止整轮） |

**关键点**：控制流是「单路径漫游」——每个节点执行后取**一条**合法出边前进；`model↔tools` 形成回环，收敛条件是「模型不再请求工具」。

---

## 2. 「可选默认类型 → 不同 agentloop」的本质

所谓「不同默认类型对应不同 agentloop」，拆开就是：

> **默认类型 = 一份「规范画布模板」**。
> 选不同类型 = seeds 不同结构的节点/边图 = `runGraph` 遍历出**不同的节点序列** = 不同的执行语义。
> 因为行为完全由画布图决定，所以「类型」和「agentloop」是一一对应的。

即：类型不是 engine 的开关，而是**图的模板**。engine 无需为类型写分支逻辑——它只认图。

### 2.1 可枚举的默认类型（建议初版）

| 类型 key | 图结构 | 对应 agentloop 语义 |
|---|---|---|
| `standard` | 现状 5 节点（start→model→branch→tools↔model→end） | 模型思考→调工具→回喂→再思考→收敛结束 |
| `simple` | start→model→end | 单步生成，不调工具 |
| `reflection` | start→model→judge→branch(pass→end / fail→model 回环) | 生成后自审，不过则重生成 |
| `plan-execute` | start→model(规划,禁工具)→branch→tools→model(执行)→...→end | 先规划、再执行、执行中可再思考 |
| `custom` | 用户完全手绘（不绑定任何模板） | 任意 |

注意：`judge` / `validate` / `branch` 节点**已经存在且 engine 已支持**，所以 `reflection` / `plan-execute` 不需要新增节点类型，只需不同的默认图种子。

---

## 3. 推荐落地方案（数据模型 + 种子 + 前端）

### 3.1 数据模型

```go
// worker_agentloop 增加一列
loopType   TEXT NOT NULL DEFAULT 'standard'   // 当前激活的默认类型
// 另建模板注册表（代码常量即可，无需新表）
var LoopTemplates = map[string]LoopTemplate{
    "standard":     {...5节点...},
    "simple":       {...3节点...},
    "reflection":   {...start/model/judge/branch/end...},
    "plan-execute": {...},
}
```

- `custom` 不设模板：用户改了图后 `loopType` 标记为 `custom`（或不强制），代表「与模板脱钩」。
- 模板内容为**节点类型 + 相对布局 + 关键字段（branchCondJSON 占位）**，具体 id 在 seeds 时生成。

### 3.2 种子/重置统一走模板

```go
func SeedDefaultAgentLoop(db, wid, loopType string) error {
    if existing := GetByWorker(wid); existing != nil { return nil } // 幂等
    tmpl := LoopTemplates[loopType]; if tmpl == nil { tmpl = LoopTemplates["standard"] }
    loop := &AgentLoop{WorkerID: wid, Enabled:true, Mode:LoopModeStrict, LoopType: loopType, ...}
    Upsert(loop)
    seedGraphFromTemplate(nodes, edges, wid, tmpl) // 单一事实来源
}
```

- `resetLoop` 改为按 `worker_agentloop.loopType` 重新 seeds（而不是直接 bind 死 `SeedDefaultGraph`）。
- 新增 `worker_agentloop/type` 端点：切换类型 = 清空当前图 + 按新模板 seeds（需二次确认，因会丢弃手绘修改）。

### 3.3 前端

- worker 弹窗新增「默认 agentloop 类型」下拉（standard/simple/reflection/plan-execute/custom）。
- 切换类型 → 调 `/agentloop/type` → 画布自动 reload + autoLayout。
- 「重置默认画布」按钮文案可改为「按当前类型重置」。

---

## 4. 风险与边界

1. **单一事实来源纪律**：所有默认图必须来自 `LoopTemplates` 注册表，`SeedDefaultAgentLoop` / `resetLoop` / 测试种子三处不得再各自硬编码——现状已用 `SeedDefaultGraph` 收敛，扩展时继续保持。
2. **branchCondJSON 占位**：模板里的 `tools.id` / `end.id` 是相对引用，seeds 时按实际生成 id 回填（现状 `SeedDefaultGraph` 已这么做，复用即可）。
3. **custom 与模板的边界**：手绘后切回模板会清掉手绘；需明确提示。建议 `custom` 节点不出现在下拉，而是「未匹配任何模板时自动标记」。
4. **校验**：`ValidateForRun` 已按图结构校验（start 唯一入口、end 不可删除、连通性等），新模板必须满足它，否则 seeds 出非法图。建议在模板注册时加单测断言 `ValidateForRun(tmpl) == 0`。
5. **引擎无类型分支**：engine 只认图，所以新类型零引擎改动——这是该设计的最大优势，务必保持（不要把类型判断写进 `runGraph`）。

---

## 5. 结论

- 现状：**1 worker = 1 画布 = 1 固定默认图**，默认类型不可选。
- 「可选默认类型」= 把默认图抽象成**模板注册表**，worker 用 `loopType` 指向其中一个；切换类型即重新 seeds 不同图；因行为由图驱动，**每个类型天然就是一个不同的 agentloop**。
- 现有 7 种节点类型（含已支持的 judge/validate/branch）足以表达 standard/simple/reflection/plan-execute，**引擎零改动**，改动集中在 DAO 种子 + 一个 `loopType` 字段 + 前端下拉 + 一个切换端点。
- 安全红线：保持「模板单一事实来源」、模板必须通过 `ValidateForRun`、切换类型需二次确认。

> 下一步若需要，我可以把上述方案落成代码（新增 `LoopTemplates` 注册表、`loopType` 字段、`/agentloop/type` 端点、前端下拉与重置联动），并按既有纪律补单测 + 真机 e2e。
