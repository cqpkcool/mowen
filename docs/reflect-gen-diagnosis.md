# 诊断报告：「智能生成反思图」输入语义错误（已修复）

> 日期：2026-09-03
> 关联：`docs/reflect-architecture-v5.md`（概念模型：worker 干活，节点只是思考路径上的配置检查点）
> 修复提交：6ef9d41（智能生成反思图三层语义修正：输入 / prompt / 引擎全部对齐 v5 概念模型）

## 一、问题来源

用户截图指出：「智能生成反思图」弹窗的输入框占位例句——

> 例如：帮我写一段 Python 数据清洗脚本，并做质量自检

这是**描述一个任务**，而该功能的输入本应是**描述一条反思流程（思考路径）**。给一个任务让生成器"生成反思图"，语义上不成立。

## 二、完整诊断（6 项，按严重度排列）

### P1：执行层核心冲突 —— 干活阶段仍用节点 work 配置覆盖 worker（最严重）

`engine.go` 原 `phaseWorker(base, node, reflect=false)` 分支会用节点的
`WorkRole / WorkSystemPrompt / WorkMode / WorkUserMemory / WorkClientConfig /
WorkMemoryConfigJSON / WorkConfigJSON / WorkModel` 整体改写 worker 副本。

这直接违背 v5 概念模型与 R-12/R-13（节点只切换 worker 配置、且切换用于审视阶段）：
**节点不该在干活阶段改写 worker 配置，干活由聊天进入的 worker 自带配置决定**。
第八轮只删了前端表单，执行层仍残留生效逻辑。

### P2：占位例句与标签语义错位（用户直接指出的问题）

`reflection.js` 生成弹窗：
- 标签「一句话描述这条反思流水线」+ 例句是**布置任务**（"帮我写一段 Python…"）
- 正确语义应是**描述思考路径**（"代码写完后先做逻辑漏洞审查，再从性能角度审视，最后做安全检查"）

### P3：LLM 生成 prompt 模板仍含已删除的 work 字段

`generate.go` 原 `buildGeneratePrompt` 的 JSON 示例里仍要求模型输出：

```json
"workRole":"实现者人设(可选)",
"workSystemPrompt":"(可选)"
```

前端表单已删这些字段（提交 4f5a26d），生成器却还在产出——生成的草稿字段无人消费，
浪费 token 且概念回潮。

### P4：前端建图时仍透传 work 字段

`reflection.js` 草稿落库循环：

```javascript
if (dn.workRole) p.workRole = dn.workRole;
if (dn.workSystemPrompt) p.workSystemPrompt = dn.workSystemPrompt;
```

### P5：fallback 草稿模板仍用 WorkRole

`generate.go` 原 `fallbackDraft`：`WorkRole: "实现者"`（LLM 失败时的兜底模板同样带干活字段）。

### P6：生成引导语有歧义

原 prompt 开头：「设计一条『写一步、换双眼睛审视一步、自己动手改』的反思流水线」——
"写一步"暗示节点会干活，与 v5（节点只配思考、不配干活）表述冲突。

## 三、修复清单（本轮全部落地）

| # | 文件 | 修复 |
|---|------|------|
| 1 | `src/internal/reflect/services/engine.go` | `phaseWorker` 删除整个干活覆盖分支：reflect=false 时直接返回 worker 原样副本 + 基座模型，节点不改写 worker 任何配置 |
| 2 | `src/internal/web/static/reflection.js` | 弹窗标签改为「一句话描述这条思考路径」；例句改为反思流程描述（逻辑漏洞审查→性能审视→安全检查）；补 hint 说明"描述每一站换什么角度审视，不是布置任务" |
| 3 | `src/internal/reflect/services/generate.go` | prompt 模板删除 workRole/workSystemPrompt 示例；JSON schema 只保留审视字段；引导语对齐 v5（"思考路径配置图"）；约束明确"严禁输出干活字段"；`DraftNode` 结构体删除 WorkRole/WorkSystemPrompt 字段 |
| 4 | `src/internal/web/static/reflection.js` | 草稿落库循环删除 workRole/workSystemPrompt 透传 |
| 5 | `src/internal/reflect/services/generate.go` | `fallbackDraft` 删除 WorkRole，start 节点改为纯审视描述 |
| 6 | `src/internal/web/handler/reflection_handler.go` | 生成结果 DTO 删除 workRole/workSystemPrompt 输出 |

## 四、保留项（有意不动，非遗漏）

- **DAO 持久层 work 列**（`entities.go` / `sqlite.go`）：表结构与历史数据兼容保留。
  运行时执行层已不读取（P1 修复后唯一消费方消失），仅作为存量数据冗余。
  后续若做 schema 迁移可统一清理。
- **节点 create/update API 仍接受 workRole 参数**（`reflection_handler.go`）：
  向后兼容旧客户端写入，不影响新语义。

## 五、验证

```
go build ./...                      → exit 0
go vet  ./internal/reflect/...      → exit 0
go test ./internal/reflect/...      → ok (dao cached, services 1.905s)
```

回归：`canvas.spec.js` 25/25 PASS、`node_prefill.spec.js` 8/8 PASS（前一轮基线，本轮改动不触及画布/表单交互逻辑）。

## 六、结论

"智能生成反思图"功能定位是合理的（R-55：用一句话让 LLM 生成思考路径草稿），
问题出在**三层残留**——前端文案、生成 prompt、执行引擎——都没有跟上 v5 的概念修正。
本轮修复后，输入语义、生成产物、运行时行为三者对齐：

> 输入描述的是思考路径；生成器只产出审视配置；引擎在干活阶段完全不碰 worker 配置。
