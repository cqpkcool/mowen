# 反思模块 e2e 回归说明（rf-smoke）

> 单一事实来源提示：本文件是**回归测试的运行说明与断言契约**，不是需求文档。
> - 需求与规则以 `docs/reflect-requirements.md` 为准；
> - 概念重命名（v5）以 `docs/reflect-architecture-v5.md` 为准；
> - 行为红线与诊断以 `docs/reflect-gen-diagnosis.md` 为辅。
>
> 本说明供后续维护者快速理解「改了什么 UI 必须同步改哪些 spec」以及「怎么在本地跑起来」。

## 1. 范围与现状

- 反思模块 UI e2e 全部位于 `tmp/rf-smoke/`（运行态资产，按项目纪律 `tmp/` **不入库**）。
- 2026-09-03 全量回归：**9 套 / 169 项断言全部 PASS**。
- 其中 **4 套在本轮刷新**（适配 v5：删干活配置 + 节点类型/label 重命名），**5 套为既有**（智能生成修复 `7ec2cc0` 之前即绿，未改动）。

## 2. 规格清单

| 规格文件 | 断言数 | 状态 | 说明 |
|---|---:|---|---|
| `node_form_categorized.spec.js` | 39 | 本轮刷新 | v5 三分类表单 + 字段落库核对 |
| `node_form_convenience.spec.js` | 13 | 本轮刷新 | 录入方便性（默认展开/聚焦/回车保存） |
| `canvas_drag_create.spec.js` | 19 | 本轮刷新 | 画布工具栏拖拽建节点 + 模型默认拷贝 |
| `gen_button_ui.spec.js` | 14 | 本轮刷新 | ✦智能生成 弹窗 UI + 创建为图链路 |
| `smartgen_default.spec.js` | 14 | 既有 | 智能生成节点配置从员工默认复制（`7ec2cc0` 验证，含 apiKey 不泄漏断言） |
| `node_prefill.spec.js` | 8 | 既有 | 新建节点三思考字段预填 |
| `canvas.spec.js` | 25 | 既有 | 画布渲染/网格/全屏窗体 |
| `copy_graph.spec.js` | 28 | 既有 | 图另存副本 |
| `reflection_panel.spec.js` | 9 | 既有 | dock 通用面板回归 |

> 全量：`39+13+19+14 + 14+8+25+28+9 = 169`。

## 3. v5 断言契约（改 UI 时必须同步的不变式）

以下是从 spec 提炼的「若改了下面任一项，spec 必改」的契约点。

### 3.1 概念重命名（v5，见 `docs/reflect-architecture-v5.md`）

- 图 = **思考路径配置图**（不是工作流）
- 节点 = **思考点 / 配置检查点**（节点不干活，干活的是聊天进入的 worker）
- 节点类型：`入口` / `审视` / `收尾`（旧：开始 / 中间 / 结束）
- 表单分类：`基本信息` / `思考阶段配置`（旧：反思阶段配置）/ `判定与借用`
- 字段 label：`审视说明`（旧：任务说明）；状态文本：`审视中`（旧：反思中）

### 3.2 节点表单字段（只留思考/审视，work\* 全删）

**保留字段（10 个）**：`type`、`taskDesc`、`enableReflect`、`reflectRole`、`reflectPrompt`、`reflectModel`、`maxReviews`、`passScore`、`exhaustAction`、`borrowWorkerId`。

**已删除字段（spec 会断言其 DOM/字段不存在）**：
`workRole`、`workSystemPrompt`、`workMode`、`workModel`、`workUserMemory`、`workClientConfig`、`workMemoryConfig`、`workConfig`
及其对应的 `#rfWorkRole` / `#rfm_work_provider` / `#rfm_work_model` / `#rfReflectModel`（裸 JSON 模型框）等。

### 3.3 关键选择器（前端改结构时同步）

| 用途 | 选择器 |
|---|---|
| 智能生成入口 | `[data-rf-act="gen-draft"]` |
| 生成弹窗容器 | `.rf-modal` |
| 描述输入 | `#rfGenDesc` |
| 生成草稿按钮 | `[data-rf-gen="draft"]` |
| 创建为图按钮 | `[data-rf-gen="create"]`（草稿后才 `offsetParent !== null`，即 visible） |
| 预览区 | `#rfGenPreview` |
| 创建为图点击（作用域到弹窗内，避免命中其它弹窗） | `.rf-modal [data-rf-gen="create"]` |
| 反思模型结构化表单 | `#rfm_reflect_provider` / `#rfm_reflect_model` / `#rfm_reflect_baseUrl` / `#rfm_reflect_apiKey` |
| 画布工具栏 chip | `[data-nodetype="start"\|"middle"\|"end"]`（注意 **data 值仍是 start/middle/end**，与 UI 文案「入口/审视/收尾」解耦） |
| dock 图详情展开 | `[data-rf-act="toggle-sub"][data-gid="..."]` |
| 节点编辑弹窗最上层定位 | `.rf-modal:has(#rfNodeType) [data-rf-save]` 并取 `.last()` |

### 3.4 智能生成「创建为图」链路契约

1. 草稿：`POST /api/ai/workers/:wid/reflections/graphs/generate` → `fallbackDraft`（mock LLM 不产合法 JSON 时走模板）。
2. 创建：`POST /graphs` → 逐节点 `POST /graphs/:gid/nodes` → `POST /graphs/:gid/edges` → **末尾才 `m.close()`**。
3. **弹窗在整条链路末尾才关闭**（非首节点落库即关）→ spec 用 **30s** 等到 `!document.querySelector('.rf-modal')`，且必须在「含节点」校验之后。
4. 节点配置复制：LLM 未返回则回退 `rfNodeBase()`（宿主员工默认）拷贝 `reflectRole`/`reflectPrompt`/`reflectModel`；`rfSanitizeBaseModel` 剥离 `apiKey`/`api_key`（密钥纪律）；`rfUsableModel` 拒绝占位/垃圾串。

## 4. 后端 API（spec 直接调用的路径）

前缀：`/api/ai/workers/:workerId/reflections`（注册于 `src/internal/web/handler/reflection_handler.go`）。

| 方法 | 路径 | 用途 |
|---|---|---|
| POST | `/api/ai/workers` | 建宿主员工（`modelConfig` 带 `apiKey` 用于不泄漏断言） |
| POST | `/api/ai/workers/:wid/reflections/graphs/generate` | 智能生成草稿 |
| GET | `/api/ai/workers/:wid/reflections/graphs` | 列图 |
| POST | `/api/ai/workers/:wid/reflections/graphs` | 建图 |
| GET | `/api/ai/workers/:wid/reflections/graphs/:gid` | 拉图详情（含 `nodes`） |
| POST | `/api/ai/workers/:wid/reflections/graphs/:gid/nodes` | 建节点 |
| POST | `/api/ai/workers/:wid/reflections/graphs/:gid/edges` | 建连线 |

## 5. 本地运行

### 5.1 构建服务（改前端必须重建 —— `go:embed` 内嵌静态资源）

```bash
cd src && go build -o ../server.exe ./cmd/server
```

### 5.2 启动服务（仅 CLI 参数，env 不读取）

```bash
server.exe --port=18123 --rootDir=D:/tmp/rf_e2e_server
# 健康自检：
curl --noproxy '*' http://127.0.0.1:18123/api/health
# → {"ok":true,"data":{"rootDir":"D:\\tmp\\rf_e2e_server","status":"ok",...}}
```

### 5.3 跑单套 / 全量

```bash
cd tmp/rf-smoke
export NODE_PATH="C:/Users/alen/AppData/Local/hermes/hermes-agent/node_modules"
export NO_PROXY=localhost,127.0.0.1
export PORT=18123
NODE="C:/Users/alen/.workbuddy/binaries/node/versions/22.22.2-2/node.exe"

"$NODE" gen_button_ui.spec.js                 # 单套
for f in *.spec.js; do "$NODE" "$f"; done      # 全量（顺序执行，避免 SQLite 单连接争用）
```

- 每套打印 `SUMMARY: X/Y passed`，失败以非零码退出。
- 浏览器：Playwright + 系统 Chrome `C:/Program Files/Google/Chrome/Application/chrome.exe`（headless）。
- `PORT` 是 **spec 侧**环境变量；服务端端口用 `--port` 对齐即可。

## 6. 已踩坑（写/改 spec 必读）

- **go:embed 重建**：改 `reflection.js`/`style.css` 必须 `go build` 并**重启服务**，否则跑的是旧 JS（旧 `server.exe` PID 未杀会静默服务旧资源）。
- **弹窗关闭 30s**：创建为图链路较长，断言弹窗消失用 30s 而非 10s，且必须在「含节点」校验之后（链路末尾才 `m.close()`）。
- **Playwright 响应对象**：本机构建 `Response.status` 是**属性**非方法；若加 `requestfinished` 诊断，用 `r.response().status` 不要 `.status()`，否则首个响应即 `TypeError: rp.status is not a function` 杀脚本。
- **代理绕过**：localhost 请求须 `NO_PROXY=localhost,127.0.0.1`（curl 用 `--noproxy '*'`），否则被 `127.0.0.1:10809` 代理拦截返回 502。
- **apiKey 脱敏**：GET 响应经 `MaskModelConfigJSON` 必带 `apiKey:""`+`apiKeySet`；断言查「真实密钥是否泄漏」，勿因 `apiKey` 键名出现而误判。
- **多弹窗并存**：`.rf-modal [data-rf-save]` 会命中多个，须用 `.rf-modal:has(#rfNodeType) [data-rf-save]` 且取 `.last()` 定位最上层节点弹窗。
- **fill 不可命中隐藏 pane**：多 pane 布局（wm-two-col）下，先点分类再填字段，否则 Playwright `fill` 超时。
- **DnD 模拟**：画布拖拽用 `new DataTransfer()` + 手动 dispatch `dragstart/dragover/drop`（Playwright `dragTo` 只走鼠标事件，不触发 HTML5 DnD）。

## 7. 关联提交

- `7ec2cc0` `fix(reflect): 智能生成节点配置从宿主员工默认配置复制`（本轮回归验证对象）
- `4f5a26d` `refactor: 节点编辑弹窗删除所有干活配置，只保留思考/审视配置`（v5 落地，4 套 spec 据此刷新）
- `3435c33` `feat: 新建节点时思考配置从员工全面默认配置拷贝，不留空`
- `6ef9d41` 智能生成语义修正（`phaseWorker` `reflect=false` 返回 worker 原样副本）
- `387ffcb` `style: 反思弹窗视觉优化-亮边框+footer分隔线+舒适内边距`
