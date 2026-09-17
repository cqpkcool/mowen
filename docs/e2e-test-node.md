# E2E 测试节点（e2e-test 画布）设计与使用说明

> 面向「完成工作后，自动对用户真实产出做浏览器 E2E 测试与修复」的画布流程。
> 相关代码：`src/internal/loop/nodes/e2e.go`、`src/internal/loop/e2erun/`（脚本执行层 + 内嵌
> `resources/mowen_e2e_runner.js`）、`src/internal/loop/dao/templates.go(seedE2ETest)`、
> `src/internal/loop/services/engine.go`、`src/internal/config/{aimgmt,merged}.go`。

## 1. 它解决什么问题

标准循环（思考↔工具）在模型不再请求工具时即结束，产出物**没有经过任何真实验证**。
E2E 测试节点把它补上：主工作循环收敛后，由一个独立的「测试与修复」智能体**写出确定的测试脚本**，
由 `e2erun` 包驱动真实浏览器执行并解析结构化结果；判据是「执行结果」而非模型自述。
测试不通过则把失败明细写回，由下游 branch 路由回本节点修复重测，直到通过 / 跳过 / 达上限收敛。

**关键纪律（与 judge/validate 同类节点一致）：E2E 节点绝不回写 `LastOutput`**——自环迭代间
「待测内容」恒定为上游节点的真实产出，不会漂移成测试节点自己上一轮的 JSON 结论。

## 2. 模板拓扑（e2e-test）

```
     [开始]
       │
     [模型思考] ←──────────────┐        (模型思考)
       │                    │
   [是否调用工具]           │        (条件分支：按工具调用数)
   ├─ 有工具 → [执行工具] ──┘        (工具执行后回模型继续构建)
   └─ 无工具 → [E2E测试]              (工作完成 → 进入测试)
                  │
            [测试收敛]                (条件分支：按 e2e verdict)
            ├─ fail → 回到 [E2E测试]   (修复重测)
            └─ pass / skip → [结束]     (已通过 / 不适用)
```

- 节点类型：`model`(思考) / `branch`(分支) / `tools`(工具) / `e2e`(E2E 测试) / `end`(结束)。
- 进入 E2E 的时机由「是否调用工具」分支决定：**主工作收敛（本轮无工具调用）后才进测试**，
  符合「完成工作后再测」的预期。
- E2E 节点默认带工具白名单（文件 / 命令 / 搜索类，见 `E2EDefaultToolNames`），角色为「E2E测试专家」。
  **浏览器由 `e2erun` 包经 playwright-core 统一驱动**，模型不直接操作浏览器，只写 spec 脚本 + 修产出文件。

## 3. 单次迭代做什么（E2E 节点的一次执行，脚本化验证循环）

在**独立 eval 会话**（`e2e-<runID>-<nodeID>`，与主会话隔离）中执行一轮「测试迭代」：

1. **零成本闸门（A 闸门）**：本轮从未产出可测产物（无 `write_file` / `create_files` /
   `search_replace` / `browser_*` 调用）→ 直接 `skipped` 结束，不建会话、不发 LLM 调用。
2. **环境闸门（P0）**：探测本机浏览器运行时（`e2erun.ProbeEnv`：node + Chrome + playwright-core）。
   任一缺失 → 显式 `skipped`（附原因），**不伪装通过、不发起 LLM**。
3. **迭代计数 +1**，超过上限 → **强制收敛**（不调 LLM，置 skipped 判定、清空工具调用信号）。
4. **收集待测清单**：tools 节点已把写文件类工具实际写入的文件绝对路径追加进 run 级 `Artifacts`
   清单（P0+P1：测试对象从「上游输出文本」升级为「真实文件清单」）。若有 HTML 入口，
   `e2erun.ServeDir` 起一个 127.0.0.1 临时静态服务，拿到 `baseURL`（相对资源可加载）；否则用 `file://` 兜底。
5. **调 LLM**：注入「待测产物清单 + baseURL + 上一轮失败摘要」，要求模型把 spec 脚本写到
   指定绝对路径（CommonJS 模块，契约见 §6）。计入 `Calls` 上限。
6. **执行工具调用**（在独立 eval 会话内）：把 spec 落盘 + 就地修复产出文件，修复直接落盘、不污染主会话。
7. **运行 spec**：若 spec 文件已落盘，`e2erun.RunSpec` 驱动真实浏览器执行，返回结构化结果
   （passed / failed / total / failures / consoleErrors / pageErrors / screenshot）。
8. **解析 verdict → 写 `lastJudge`**：全过=pass；有失败=fail（收集 failures + 控制台错误为 issues）；
   运行器自身出错 / 无 spec = skipped（终止，避免误判 fail 触发无限回环）。结果摘要回灌
   `E2EState.LastSummary`，供下一轮迭代提示词注入（驱动针对性修复）。

**每轮执行 = 一次模型调用 + 一批工具执行（写 spec + 修复）**；轨迹里出现多次「E2E测试 / 测试收敛」
是**正常的迭代过程**（脚本化验证天然需要多步），但必须**收敛**——见下节。

## 4. 收敛机制（三层护栏 + verdict 驱动）

| 层 | 作用 | 判据 |
|---|---|---|
| A 闸门 | 无可测对象时零成本跳过 | 本轮是否产出过 artifact 类工具调用 |
| 环境闸门（P0） | 无浏览器运行时显式跳过 | `e2erun.ProbeEnv().OK` |
| 收敛判据（P1） | 测没测、过没过一目了然 | **e2e verdict**：pass/skip→end，fail→回 e2e 修复重测 |
| 迭代上限 | 兜底防空转 | 按节点累计迭代轮数，达限强制收敛 |

**关键纪律：E2E 节点绝不回写 `LastOutput`**（与 judge/validate 同类节点一致）。
上游产出在整个自环期间保持恒定，测试对象不会漂移成「测试节点自己上一轮的结论」。

迭代上限达限时的行为：
- 不再发起任何 LLM 调用；
- 判定置为 `skipped`（归一化后 pass=true），附带说明「E2E 测试迭代已达上限 N 轮，强制收敛结束」；
- 清空 `lastToolCalls` → 下游「测试收敛」分支走「结束」；
- 运行日志打 `[e2e:cap]` 告警行，便于事后定位。

## 5. 配置项

### 5.1 全局（默认 12 轮）

| 配置键 | schema 名 | 类型 | 范围 | 默认 | UI 分组 |
|---|---|---|---|---|---|
| `ai.agent.e2eMaxIterations` | `e2eMaxIterations` | int | 1–100 | **12** | 对话模式 · E2E 测试节点迭代上限 |

- 默认值权威：`src/internal/config/resources/ai-default-specs.properties`
  （`ai.agent.e2eMaxIterations=12`，编译期 go:embed）。
- 运行期修改：配置服务 `UpdateConfig`（「基础信息维护」界面），已注册进 schema，
  写入本机 `config.properties` 并即时生效。
- 接口：`config.ConfigService.E2EMaxIterations()`。

### 5.2 worker 级覆盖

在 worker 的 `config.json` 中写 `{"e2eMaxIterations": 6}` 即可单独调整该 worker 的上限，
优先级高于全局（走 `mergedConfig` 的覆盖语义）。

### 5.3 节点级覆盖（优先级最高）

E2E 节点 `WorkConfigJSON` 中写 `maxIterations`：

```json
{"tools": {"enabled": true, "selected": ["write_file", "search_replace", "run_terminal_cmd"]}, "maxIterations": 6}
```

### 5.4 优先级与兜底

```
节点 WorkConfigJSON.maxIterations(>0)
      > worker config.e2eMaxIterations
      > 全局 ai.agent.e2eMaxIterations（默认 12）
      > 内置兜底常量 defaultMaxE2EIterations = 12（配置缺失/非法时）
```

## 6. 提示词与 spec 契约（e2ePrompt）

- 【迭代上下文】（第 2 轮起）：当前第 N 轮、上限 M 轮、上一轮失败摘要；明确「针对失败项修复、
  不要从头重测、不要重复已通过的断言」。
- 【用户原始任务】：让模型先判断本任务是否真有可浏览器验证的对象；不适用（纯后端 / CLI /
  算法库 / 纯文本）时返回 `skipped`，**skip ≠ fail，不会触发修复回环**。
- 【待测产物清单 + baseURL】：由 `Artifacts` 清单与 `ServeDir` 生成，是测试对象的真实依据。
- 【spec 写入路径】：模型必须把 spec 写到指定绝对路径（CommonJS 模块）。脚本契约：
  ```js
  module.exports = async function ({ page, browser, baseURL, assert, goto }) {
    // goto(url)：打开页面（baseURL + 相对路径 / 'file://' + 绝对路径 / 远程地址）
    // assert(name, cond, detail)：cond 为假即记为一条失败
    await goto(baseURL + 'index.html');
    const t = await page.title();
    assert('标题正确', t === '登录', 't=' + t);
  };
  ```
- 输出契约：仅输出 JSON `{"pass": bool, "score": 0-100, "issues": [...]}`，
  不适用时输出 `{"skipped": true, "skipReason": "…", "score": 0}`。

## 7. 常见问题排查

| 现象 | 排查口径 |
|---|---|
| 轨迹里 E2E测试/测试收敛 无限重复 | 确认运行的是否为修复后二进制；查日志 `[e2e:cap]` 是否被触发；检查是否自定义画布把「fail」边接回了非 e2e 节点 |
| 从未跑测试 | 查 A 闸门：本轮无 artifact 类工具调用 → 零成本 skipped（预期行为，hello 类任务不该起浏览器） |
| 日志 `[e2e:env]` 跳过 | 本机缺浏览器运行时：装 Chrome 或用 `MOWEN_CHROME` 指定 chrome.exe；确保 `playwright-core` 在 NODE_PATH 或 `~/.workbuddy/.../node_modules`；用 `MOWEN_NODE` 指定 node |
| 测试判 skipped 但任务其实是前端 | 查「待测产物清单」是否为空（tools 节点未把写文件落到可识别路径）；或模型误判不适用——在提示词里补项目上下文 |
| 想放宽/收紧收敛 | 按第 5 节三级配置调整；改全局配置即时生效，无需重启（host/port 才需重启） |

## 8. 变更记录

- **2026-09-15**：E2E 节点由「只读判定」升级为「测试 + 修复一体」的可调工具智能体；
  收敛判据由 verdict 改为「本轮是否产出工具调用」。
- **2026-09-17（防空转）**：① 测试对象恒定（不再回写 `LastOutput`）；② 迭代上限（配置化，默认 12 轮，三级覆盖）；
  ③ 迭代感知提示词。单测：`DoesNotPolluteLastOutput`、`IterationCapForcesConvergence`、`E2EIterationCapResolution`。
- **2026-09-17（P0+P1 脚本化验证循环）**：把「假通过」改造成真测试——
  - 新增 `e2erun` 包（环境探测 `ProbeEnv` / 静态服务 `ServeDir` / spec 执行 `RunSpec`），
    内嵌 `resources/mowen_e2e_runner.js`（驱动真实 Chrome + playwright-core，采集控制台错误/页面异常/截图，输出结构化 JSON）；
  - E2E 节点改为「模型写 spec → runner 执行 → verdict 驱动收敛」，判据=执行结果而非模型自述；
  - 测试对象升级为真实文件清单（`Artifacts`，tools 节点追加写文件路径）+ baseURL；
  - 环境闸门：无浏览器运行时显式 skipped（不伪装通过）；
  - 「测试收敛」branch 改为按 e2e verdict 路由（pass/skip→end，fail→回 e2e）；
  - 迭代结果摘要回灌下一轮提示词，驱动针对性修复。
  - 单测：新增 `e2erun` 包（探测 + runner 端到端 + spec 隔离）；`E2EExecutor` 新增
    `ScriptedLoopPass` / `ScriptedLoopFail` / `EnvUnavailableSkipped`。
