# agentloop 节点算法分析与优化评估

> 基于 2026-09 代码现状（`src/internal/loop/nodes/`、`src/internal/loop/services/engine*.go`）。
> 表中「LLM 调用」指该节点单次执行是否发起下游模型请求并自增 `ctx.Calls`。
> 第一期补丁已落地：Cancel nil-channel 修复、executor err 兜底、node_run 落库失败 Warn + `persistError` 事件标记、`run.TotalCalls` 回写、死代码清理。
> 第二批（架构对齐）已落地：新增 `plan`/`summarize`/`repl` 三类节点、`steps`/`count` 两类分支规则、`PendingInject` 跨节点投递通道，以及 `react`/`plan-execute`/`reflection`/`peer-debate`/`codeact` 五套可切换默认画布——对齐 8 种架构中的 ①②③⑥⑧，详见下节。
> 第三批（本次）已落地：补齐架构 ④ Router 的默认画布 `intent-router`（一次意图分类整条切换三种架构），并修掉 CodeAct「交付物不是可运行程序」时的两处静默退化（最终答案被跳过说明顶掉、skip 判定未落 `judge_json`），详见「CodeAct 跳过路径修复」。

## 节点清单

| 节点类型 | 中文名 | 执行器（代码位置） | 算法描述 | LLM 调用 | 评估：需优化的点 |
|---|---|---|---|---|---|
| `start` | 开始 | `StartExecutor`（`start.go:25`） | 纯观测入口，不调模型：汇编「会话建立/复用 + 任务注入状态 + 生效配置（model/provider/mode/工具清单）+ 初始上下文预览」写入 `request_json`，`PersistNow` 即时落库后透传。真正注入任务由首个 model 完成，避免重复落库 | 0 | 低风险。配置快照仅展示用，`systemPrompt` 全文落 `request_json` 可能较大，建议截断或只存长度/hash；无功能性缺陷 |
| `model` | 模型思考 | `ModelExecutor`（`model.go:32`） | ①首轮注入 task 作 userText（`taskInjected`/`UserPersisted` 去重），此后**消费 `PendingInject`**：plan 的当前步骤、judge 的失败归因、repl 的执行观察、summarize 的压缩要点由 `ctx.Inject()` 投递、`TakeInject()` 一次性取走清空 ②配了 `workConfig.speaker` 时登记 Peer 轮次并注入「上一位是谁、轮到你」 ③`*Calls++` ④`ApplyNodeOverride` 注入节点级提示词/模式覆盖 ⑤注册流式节点标签与「提交前即时落库 request_json」钩子 ⑥`LS.ModelStep()` 单步调 LLM ⑦content→`lastOutput`、tool_calls→`lastToolCalls`、响应全文→`response_json`；失败/空响应→`MarkError` | 1 | **最重的一档**：①无节点级超时——模型流挂死只能靠整轮取消；②无失败重试（429/5xx/瞬时网络错一视同仁直接 error 终止整轮）；③超限达顶（CallLimit/时长）时「终止前不告知模型」，答复戛然而止（见 multi-turn 计划 §终止预算）；④`request_json`+`response_json` 全文双落库，长会话下 node_runs 表膨胀，宜压缩或分级留存 |
| `tools` | 执行工具 | `ToolsExecutor`（`tools.go:39`） | ①`lastToolCalls` 空则透传 ②扫描含 `write_file/create_files/search_replace/browser_*` 置 `ArtifactsProduced` 并把目标路径追加产物清单 ③`ApplyNodeOverride` ④`LS.ToolStep(calls)` 逐个执行、结果回写会话历史 ⑤`stop=true`（护栏/取消）→`MarkStopped` 干净终止 | 0 | ①`isArtifactTool` 工具名硬编码白名单（`tools.go:20`），新工具改名/新增产物类工具需改代码，宜由工具元数据声明 `producesArtifact`；②多工具为底层串行执行，无并行与单工具超时；③工具执行失败无节点级重试策略配置 |
| `plan` | 规划 | `PlanExecutor`（`plan.go:59`） | Plan-and-Execute 的队列驱动器，每次被走到做三件事：①**结账**——已有队列且游标指向未完成步时，把 `lastOutput` 记为该步产出并推进游标（`PlanState.Advance`），进度从此是引擎里的事实而非模型自己数出来的；②**取步**——`workConfig.mode`=`generate`/`replan` 时新建 eval 会话单次 `ModelStep` 产出/修订步骤（`parsePlanSteps` 先试 JSON 对象数组/字符串数组，失败按 `1. / - / 步骤1：` 行解析兜底，`maxSteps` 截断；replan 保留已完成前缀及其产出）；`queue` 或 auto 模式下已有队列时**零调用**直接取下一步；③**投递**——「现在执行第 i/n 步 + 完成标准 + 全清单（带产出）」同时写 `lastOutput` 与 `Inject` | 0 或 1 | ①步骤无依赖声明/无 per-step 失败重跑，某步失败只能整步重做；②`replan` 每轮回环都调模型，长计划下成本线性增长，宜按「上一步是否偏离预期」触发；③步骤产出截断到 400 字，跨步依赖大数据时应改用产物/文件引用 |
| `summarize` | 观察摘要 | `SummarizeExecutor`（`summarize.go:56`） | 上下文压缩节点：上游产出为空→透传；非 rolling 且 ≤1200 字→**零成本透传**（不烧调用）；否则新建 eval 会话 `ModelStep(summarizePrompt)`，摘要同时替换 `lastOutput`（压缩的本意就是不再往下传原文）并 `Inject` 给下游模型。`mode=rolling` 把结果存进 `DialogState.Digest`，下一轮回环以「既有摘要 + 新增内容 → 重写为一份」为 prompt，跨轮越滚越精炼而非每轮重读全文；`focus` 配摘要口径、`maxChars` 配长度上限；摘要调用失败**不判死整轮**，回落硬截断原文 | 0 或 1 | ①1200 字阈值硬编码，宜节点可配；②rolling 摘要无过期/分主题机制，长任务里早期结论会永久占位；③压缩比只在 `response_json` 记录 `fromChars/toChars`，无 run 级汇总（整轮省了多少 token 看不到） |
| `compact` | 上下文压缩 | `CompactExecutor`（`compact.go:108`） | 压**会话消息本身**（`s.messages`），与 `summarize` 压内容通道（`lastOutput`）互不替代。三种模式共用一套判据：`auto`=与 `ModelStep` 的自动压缩完全相同（超阈值或到期才压）、`force`=跳过阈值与冷却立刻压一次（仍保留 `minCompactable` 与收缩护栏，800 token 的会话没有可压内容，强压只是白烧一次调用）、`detect`=**只报水位、零副作用**（不调 `BuildContext`、不改消息），用于「先看清该不该压，再决定动不动手」。参数覆盖走白名单十键（`compactOverrideKeys`），键名与 worker 面板/配置 getter **三方同名**；不在表里的键不下传且在轨迹里回显成 `ignoredKeys`——否则用户拼错一个参数名，节点照常跑完、水位照旧，没人知道那个旋钮没接线。留空=整个键不发（发 `contextTokenBudget:0` 不是「没填」而是「把压缩总开关关掉」）。底座靠能力探测（`agentsvc.ContextCompactor`），拿不到入口时报「当前会话不支持上下文压缩」而不是静默跳过。摘要真实烧掉的调用计入 run 级 `calls`。报告（水位/阈值/判据结论/压缩前后条数）落 `response_json`，人话一行落 `output` | 0 或 1 | ①`auto` 模式下它与 `ModelStep` 的自动压缩判据完全同源，出厂画布上那个节点买到的是**可见的水位 + 可挪可调的挂点**，不是新增护栏——想让它真的多压一道要显式改 `force`；②压缩摘要用主会话同款模型，长上下文下这道摘要本身是最贵的调用，宜可配独立轻量模型；③`detect` 只给当轮水位，没有跨轮趋势（整轮压了几次、每次省多少）可看；④被包装的试跑探针必须转发 `CompactContext`，否则「测试此节点」会在压缩节点处中断，它下游的节点全都试跑不了 |
| `repl` | 代码执行 | `ReplExecutor`（`repl.go`）+ `KernelState`（`kernel.go`） | CodeAct 的动作空间：从上游产出的 ```js/```python 围栏挑出代码（语言标注决定内核，`wholeOutputAsCode` 可整段当代码），投进**按「节点+run」常驻的内核进程**（Node 走 `vm.createContext`、Python 走 JSON-line harness，均为内嵌脚本）。内核跨轮存活 → 中间变量/已加载数据不重传，只有渲染后的观察（stdout/返回值/异常栈，全部截断）进上下文。产出判定：跑通=`pass`、异常=`fail`+首行错误进 `issues`，并 `Reflect.Record` 计入失败归因。三道 skipped 闸门（上游无代码 / 解释器缺失或起不来 / 内核通信失败）走同一个 `skipWith()` 收尾器：一律记 `skipped` 而非 `fail`——没有可修复对象时回环只能空转（R-16 教训）；**只 `Inject` 说明 + 写 `judge_json`，绝不回写 `lastOutput`**，否则跳过说明会顶掉上游真正交付给用户的东西（详见「CodeAct 跳过路径修复」）；无代码时的说明会点名「收到的代码块语言是什么、内核只认什么」。单次执行 `timeoutMs` 到点强杀并重启内核（显式降级：命名空间丢失，`restarted` 标记上报）；run 结束 `CloseAll()` 回收进程 | 0 | ①**内核执行任意代码，不是安全边界**——只应在可信工作区启用，文档与节点帮助均已注明；②超时即丢命名空间，长任务宜支持「保留变量重启」或快照；③无包管理/无文件产物声明，repl 写文件不会进 `Artifacts` 清单，故 e2e 产物闸门看不到它；④stdout 截断阈值固定，巨量输出宜引导模型二次聚合而非硬切 |
| `judge` | 判定 | `JudgeExecutor.runEval`（`judge.go:20`） | 反思评估：新建独立 eval 会话（`eval-{runId}-{nodeId}`，不污染主会话）→ `NodeReflectOverride` → `ModelStep(judgePrompt(lastOutput))` → `parseJudgment` 解析为 `Judgment{pass,score,issues}`（解析失败默认 fail）→ `applyPassScore` 阈值压分 → 写 `lastJudge`+`JudgeJSON`，透传 `lastOutput` 不覆盖。同时 `Reflect.Record` 把本次结论记进 run 级反思记忆：失败 → 追加归因（保留最近 6 条）+ 该节点 `attempts++` + 连续通过清零，并把「前几轮差在哪」`Inject` 给下一轮生成；通过 → `passStreak++`；`skipped` 两边都不记 | 1 | ①**解析失败默认 fail**（`judgment.go:86`）：模型输出格式抖动即触发回环重生成，撞调用上限的历史事故即源于此类静默误判，宜区分「判定失败」与「判定不可读」（后者可重试或按 default 边路由）；②eval 会话无缓存，自环中每轮重复评估同一文本时结果可能仅受温度抖动影响，产生非确定性回环；③`judgePrompt` 固定模板，无法按任务类型定制评估维度（节点仅有提示词覆盖，无结构化 rubric 配置） |
| `validate` | 校验闸门 | `ValidateExecutor`（`validate.go:13`） | 与 judge 完全相同（内嵌复用 `runEval`，仅 phase 标签不同）；语义上强调二值通过/拦截门禁 | 1 | 与 judge 是「同算法双类型」：前端帮助文案、`loopNodeTypeLabel`、模板 seeds 各维护一份语义描述，漂移风险高。宜明确差异化方向（validate 走确定性规则/单元测试校验，judge 走 LLM 软评估），否则长期看应合并为一个类型 + 配置项 |
| `branch` | 条件分支 | `BranchExecutor`（`branch.go:11`） | 节点体仅透传 `lastOutput`；选边算法在引擎（`engine_branch.go:filterBranchEdges/matchRule`）：按序匹配 `branch_cond_json.rules`（`always`/`judge:pass\|fail\|skip`/`score>=min`/`output 含子串`/`toolcalls:any\|none`/`e2e`/`intent`/`steps:pending\|done`/`count`），命中取第一条；全不中→default 边→首条边。决策落 `response_json` 并发 `EDGE_TAKEN` 事件。`count` 规则形如 `{of:exec\|attempts\|streak\|turns, node, op:lt\|le\|gt\|ge\|eq, max, verdict?}`，`verdict` 是可选前置门（「失败且还没到 3 轮才回炉」） | 0 | ①~~无回环计数/停滞感知规则~~ 已由 `steps`+`count` 解决：进度与轮次成为引擎可查询事实，「第 N 轮走降级边」是收敛语义而非 nodeCap 熔断；②`output 含子串` 规则脆弱（模型措辞变化即误路由），宜支持正则/JSON 字段断言；③规则全不中时静默取首条边，画布配错也照跑，应在 validate.go 静态校验期告警（含「规则 `to` 指向的节点根本没有出边」这类死规则） |
| `intent` | 意图分流 | `IntentExecutor`（`intent.go`） | Router 架构「分类→分派」：候选标签集取自本节点 `branch_cond_json` 中 `type=="intent"` 规则的 `is` 值（分类域即路由域，去重）→ **分类对象先经 `intentSource()` 归一**：上游是 start 节点时，其产出是 `[system] …\n[user] …` 的上下文预览，只取 `[user]` 段参与分类（该段为空或仍是「已注入」占位时回退 `ctx.Task`）——否则分类是在对 worker 的系统提示词归类，`intent-router` 画布会因预览里那句角色设定稳定误路由 → 独立 eval 会话（`intent-{runId}-{nodeId}`，非流式）单次 `ModelStep(intentPrompt)` → `parseIntent`（JSON 取值→忽略大小写精确匹配→子串兜底→都不中记空标签）→ `Judgment{intent,pass:true}` 写 `lastJudge`，`lastOutput` 原样透传不改写内容通道 → 引擎按 intent 规则选边（与 branch 共用 `filterBranchEdges/matchRule`），未命中走 default/首条边，决策发 `EDGE_TAKEN` 并合并进 `response_json`。未配置 intent 规则时 0 次调用直接透传（等价直连） | 1 | ①单选分类、无置信度：误路由只能落 default 兜底，宜支持「低置信→澄清/人工分支」与多标签并行分派；②候选标签仅一个 `is` 字符串，无标签释义/few-shot 样例，近义标签（咨询 vs 报障）易混，宜允许每标签配一句定义（当前只能塞进 `workSystemPrompt`）；③分类模型不可独立配置（`NodeModelOverride` 不覆盖 model），而 Router 通常该用轻量模型分类，宜开节点级模型覆盖；④路由日志未按 run 聚合（各意图占比、误路由率），拿不到调整标签集的依据——正是 Router 文档指出的「误路由需可见 + 最好的意图分布数据集」缺口 |
| `e2e` | E2E 测试 | `E2EExecutor`（`e2e.go:84`） | 五级闸门 + 脚本化验证循环：①无产物闸门：首次命中判 **`fail`** 并经 Reflexion 把「本轮没有可测产物，请先实现并写文件」`Inject` 回喂上游模型（配额常量 `noArtifactRetryAllowance = 1` + `E2EState.NoArtifactStrikes[nodeID]`），第二次起才 `skipped` 收尾——既不再把「hello」以外该写文件的任务零成本吞掉，也不会把纯问答拖进循环；命中闸门一律**在迭代计数之前**返回，不占用测试预算 ②浏览器环境探测失败→skipped ③run 级迭代达 `maxIterations`→skipped 强制收敛 ④**ask 阶段**（spec 不在盘上）：按「产物清单+静态服务 baseURL」组 prompt，走**主会话**一次 `ModelStep`（旧实现另起独立 eval 会话并在节点内 `ToolStep`，写盘不落 node_run、不发轨迹帧），把模型要来的 `write_file` 等工具调用**原样交还画布**，由 `[执行工具]` 节点真实执行落盘（配额 `specAskAllowance = 1`，要过一次仍没落盘即按「未覆盖」skipped，本轮 verdict 为 `fail`）⑤**run 阶段**（spec 已在盘上，零模型调用）：runner 真跑浏览器执行 spec（默认 120s，节点 `workConfig.timeoutMs` 可配；Go 侧 `CommandContext`+`WaitDelay` 到点强杀）→ `buildE2EJudgment` 三态（优先级：spec 结果>模型结论）→ 摘要回灌 `E2EState` 供下轮「针对问题修复」。不变量：不回写 `lastOutput`、清空 `lastToolCalls`（收敛由 verdict 驱动）；出厂 `e2e-test` 画布的 `fail` 边指向 `[模型思考]` 而非自环回 e2e（自环等于「谁也没被要求去写文件」） | 1 | ①**基础设施错误→skipped 且 pass=true 静默放行**（`e2e.go:594` 起）：测试环境坏了画布照样「通过」收尾，skip 应可被 branch 显式路由、且在运行记录上醒目展示。A 闸门（缺产物）已按同一思路改成「首次判 fail 回炉」，环境/迭代上限两道仍是此形态——它们确实没有可回炉的对象；②截图路径等仍硬编码（runner 超时已改为节点可配）；③spec 文件落盘复用同一路径（按 runID），多 e2e 节点自环互相覆盖风险未见隔离；④无多轮质量回归评测（multi-turn 计划 §已知缺口），「模型写 spec→自修复」闭环的收敛率无指标可看 |
| `end` | 结束 | `EndExecutor`（`end.go:10`） | 把 `lastOutput` 作为最终答案透传，`MarkDone`；引擎检测到 end 即正常收尾（status=done） | 0 | 低风险。可注意：护栏 `stopped`/`limit` 收尾时 run 可能未经过 end 节点，答复回退 `lastOutput`（`engine.go:675-677`），语义上「半成品当最终答复」，宜在答复侧附终止原因标注 |

## 8 种 agent 架构 × 默认画布支持现状

对照 `docs/8种ai agent架构.md`。「默认画布」= 在 worker 上切换 `loop_type` 时 `SeedAgentLoopOfType` 播种的图；节点数/边数由 `templates_test.go` 逐条锁定。

| 架构 | 默认画布（loop_type） | 拓扑 | 让它真正跑起来的机制 |
|---|---|---|---|
| ① ReAct | `react`（7 节点 / 7 边） | `start→model→branch{有工具→tools→summarize→compact→model / 无工具→end}` | 文档点名的两个失效模式是「工具大返回撑爆窗口」和「无限调工具」。前者由 `summarize` 观察摘要节点压缩后再回喂；后者由 `toolcalls` 规则 + 无调用时引擎自动跳过 tools 类出边保证。两条通道各压一处：`summarize` 压**内容**（`lastOutput`，节点间传的那份文本），`compact` 压**会话历史**（`s.messages`，模型下一轮真正看到的上下文）——只做前者，多轮累积该爆还是爆 |
| ② Plan-and-Execute | `plan-execute`（8 节点 / 9 边） | `start→plan→branch{steps:pending→执行步→(tools 回环)→compact→plan / steps:done→汇总→end}` | 新 `plan` 节点持有步骤队列 + 游标（`PlanState`）：每次回环先结账（把上游产出记为该步结果、游标 +1）再取下一步；`mode=auto` 下取步零模型调用。进度分流交给 `steps` 规则，模型不再负责数步子 |
| ③ Reflexion | `reflection`（7 节点 / 8 边） | `start→model→judge→branch{有工具→tools→compact→model / 通过→end / 失败且<3轮→model / 否则→end}` | 新 `ReflectState` 反思记忆：judge 失败的 `issues` 作为「自然语言梯度」经 `Inject` 回灌下一轮生成（此前它只用于选边，用完即弃，等于每轮从零重试）；轮次上限交给 `count:attempts` 规则。出边顺序即语义：回炉边排在结束边之前，且 `toolcalls` 恒先命中（模型写出的调用不因 fail 而蒸发——曾经 30+ 轮空转的根因） |
| ④ Router（意图分流） | `intent-router`（11 节点 / 14 边） | `start→intent{问答→直答→end / 任务→model→branch{有工具→tools→compact→model / 无工具→end} / 代码→写代码→repl→branch{异常且<3次→写代码 / 否则→end}}`，未识别意图落 default→直答 | 分流的不是「同一条链的下一步」，而是**整条 agent 架构**：一次轻量分类决定本次走单步生成、ReAct 工具循环还是 CodeAct，避免「用重型画布跑轻任务」。三条出口各有硬约束（`templates_test.go` 逐条锁）：default 必须指向「直接回答」而非 `end`（否则未识别时 `end` 拿 `lastOutput` 当答案 = 回显 start 的上下文预览）、直答与写代码都要 `{"tools":{"enabled":false}}`、写代码节点与 `codeact` 模板共用同一份 `codeActCoderPrompt`（漂移即红）；分类口径以「要不要动工作区」为主轴，交付文件/页面不得落进「问答」（见下节）。代价是每轮多一次分类调用；仍缺的是「独立分类模型 + 置信度/多标签」，见上表该行待优化项 |
| ⑤ Supervisor（编排者-工作者） | 部分：可用 `intent`/`branch` + 多个带独立 `workSystemPrompt` 的 model 节点近似 | 编排节点 → 若干专业节点 → 汇总节点 | 真正的 gap 是「一个节点 = 一个独立子 agent（自带会话与预算）」，当前引擎只有单会话漫游。本轮范围外 |
| ⑥ Peer Multi-Agent | `peer-debate`（7 节点 / 7 边） | `start→提案者→批评者→共识判定→compact→branch{连过≥2→end / 讨论<8轮→提案者 / 否则 default→end}` | `DialogState` 记录「上一位是谁、第几轮」并注入发言提示，破解群体一致性偏差；「达成共识」= 判定节点 `passStreak≥2`（`count:streak`），硬轮次上限 = `count:turns<8`。讨论历史由 `summarize` 的 `mode=rolling` 做滚动摘要；回环整圈走完后由 `compact` 收一次会话水位（发言原文是整段进历史的，摘要器只管往下传的那一份） |
| ⑦ Tree Search | **不支持** | — | `runGraph` 是顺序单路径漫游：一个节点只选一条出边、只有一个共享会话，没有「并行展开 k 个候选 → 评估 → 回选最优」的原语。要支持需在引擎层加候选集与回选策略，属结构性改造。本轮范围外 |
| ⑧ CodeAct | `codeact`（6 节点 / 6 边） | `start→写代码→repl(常驻内核)→compact→branch{异常且<3次→写代码 / 否则→end}` | 动作空间从「逐个 JSON 工具调用」换成「一段可编程代码」；`KernelState` 让内核进程按「节点+run」跨轮存活，中间变量不进上下文。代码作者节点 `{"tools":{"enabled":false}}` 关掉工具，防止它退回老路。压缩节点吃的是「每轮整段代码 + 内核 stdout」，这两样是这张图上增长最快的历史 |

**回喂口上的压缩节点（出厂口径）**：凡回环会把工具/内核/对话产出累积进会话历史的画布，都在**回喂口的那段线性边**上挂一个 `compact` 节点（`tools|repl|consensus|exec → compact → 回环头`），三条规矩：

1. **不改 branch 规则的目标节点**——分流规则锚在真正干活的节点上才读得懂，把「回炉」指向压缩节点等于把语义从「重试」改写成「先压再重试」，看图的人看不出来；
2. **`simple` 不挂**——它没有回环，也就没有累积的历史可压；这条由「图有没有环」机器核对，不是把模板名硬编码进用例，新增模板会自动被围栏覆盖；
3. **出厂只带 `{"mode":"auto"}`，十个压缩参数一律留空**——留空 = 继承全局；填 `contextTokenBudget: 0` 会被后端理解成「把压缩总开关关掉」，所以模板里绝不能图省事写 0。

要说清这个节点**不是**新增一道护栏：`ModelStep` 每次调模型前本来就跑同判据的自动压缩（`loop_session.go`）。它买到的三样是——画布上看得见的水位（轨迹里那行「水位 62%，未压缩（not_due）」）、一个可就地挪动/改 `force`/`detect` 的显式压缩点、一份可覆写单个参数的入口。防回归：`templates_test.go` 的 `TestCompactNodeSeededOnLoopCanvases`（每图恰好一个、必在环上、一进一出、出边不指 `end`、没有分流规则指向它、workConfig 只有 `mode`）+ `engine_compact_canvas_test.go`（节点参数真的走到 `CompactContext` 入口、拼错的键回显成 `ignoredKeys`、留空不下传任何覆盖）。

**播种不变量**（模板改动的红线）：每个非入口节点都必须有入边、且能从入口走到 `end`。`ensureRunnableGraph` 在 `ValidateForRun` 报错时会**删掉整张画布重新播种**，漏一条边等于用户画布被清空。该不变量连同「节点数/边数/类型分布穷尽」由 `templates_test.go` 锁住。

**跨架构共享的运行期状态**（`nodes/state.go`，引擎每次 Run 分配一份、跨回环保持，节点试跑路径为 nil 且方法 nil 安全）：`PlanState`（步骤队列/游标/重规划数）、`ReflectState`（归因队列 + 各判定节点 attempts/passStreak）、`DialogState`（角色轮次 + rolling 摘要）、`CountState`（节点执行次数）、`KernelState`（CodeAct 常驻内核）。它们共同的判据是「文档里说要让 agent 记住的东西，此前没有任何地方真的记住」。

防回归：`services/engine_steps_count_internal_test.go` 锁住 `steps`/`count` 规则语义与四套回环模板的选边结果（含「超限必须收敛」「共识被推翻后继续讨论」「skipped 不算失败」）；`nodes/pipeline_inject_test.go` 锁住投递通路本身——plan 的步骤、judge 的归因确实出现在下游 model 那次调用的 userText 里，且**只出现一次**（`lastOutput` 从不进上下文，光看它是否被写是测不出这个缺陷的）；`services/engine_router_canvas_test.go` 用受控桩驱动**真播种的 `intent-router` 画布**，锁住四类输入的实际访问路径逐字相等（含「未识别意图 → 直答」），并断言代码支路遇到 HTML 产物时最终答案仍是 HTML 本身。

## CodeAct 跳过路径修复（「未检测到可执行代码」）

触发场景是用户在 `codeact` 画布上跑「用 html 模拟 k 线图」，轨迹里内核节点报「未检测到可执行代码」，运行显示成功但既没执行也没交付。顺着这条线查到的是**四个独立缺陷叠在一起**：

1. **语言不匹配是设计内行为，但说明没点名**。`extractCode` 只认 ```js/```python（`kernelForLang` 对 `html` 返回空内核），于是记 `skipped`。问题在于旧文案只写「未检测到可执行代码」，用户与模型都不知道「收到的是 html、内核只认 js/python」——现由 `fenceLangs()` 把实际语言列进说明，并注明「交付物本身不是可运行程序时直接给出并结束」。
2. **跳过说明顶掉了最终答案（真正的用户可见故障）**。三道 skip 闸门都曾 `SetLastOutput(notice)`，而 `end` 节点把 `lastOutput` 当最终答案 → `run.LastOutput` 变成那句「未检测到可执行代码」，用户要的 HTML 整段消失。现在 skip 只走 `Inject`（给下一轮模型）+ 节点自身产出（给人看轨迹），**不碰内容通道**。
3. **skip 判定没落 `judge_json`**。三处只写了内存里的 `lastJudge`，没写 `NodeRun.JudgeJSON`（`e2e` 是写了的），于是运行记录上看不出这是「不适用」还是「通过」，UI 的判定徽标空白。收拢成单一 `skipWith()` 收尾器后三处行为一致。
4. **提示词没有交代内核的语言边界**。`codeActCoderPrompt` 原本只说「用 ```js 或 ```python 围栏」，模型面对 HTML 需求时自然给整页 HTML。现明确「内核只能运行 JavaScript 与 Python；交付物不是可运行程序就直接给，不要塞进围栏假装可跑」。

**为什么 skip 不改成 fail**：`fail` 会命中「异常且<3 次 → 回写代码」的回炉边，而回炉修的是「没有代码对象」这个事实，模型唯一能做的就是再产出一版同样不是 js/python 的交付物——空转到撞调用上限（R-16 同款教训）。`skipped` 经 `normalizeJudgment` 强制 `pass=true`，branch 的 `verdict:fail`/`count:attempts` 两条规则都不吃，落 default→`end` 正常收尾，同时 `end` 拿到的仍是上游交付物。

判据不是「有没有对象」而是「回炉能不能造出对象」：repl 缺的是**语言匹配**（交付物是 HTML，再回炉一版还是 HTML，改不动），所以永远 skip；e2e 缺的是**产物本身**（模型被要求「先实现并写文件」就能造出可测对象，这正是用户当初的意图），所以首次判 fail 回炉一次、第二次起才 skip。同一条三态规则下两种选择并不矛盾，各自的防呆见 `nodes/e2e_test.go::TestE2EExecutor_ArtifactGateFailsOnceThenSkips` 与 `TestReplSkipOnHTMLFenceNamesSupportedLangs`。

**画布层的配套**：`intent-router` 模板把「代码支路」和「直答支路」分开，HTML/文案这类需求从入口就不会被派到内核；`codeact` 模板本身保留，因为它服务的是「确实是可运行程序」的任务。

防回归：`nodes/pipeline_inject_test.go::TestReplSkipOnHTMLFenceNamesSupportedLangs`（说明点名语言 + `lastOutput` 未被覆盖 + 节点产出=说明）、`services/engine_router_canvas_test.go::TestRouterCodeBranchKeepsDeliverableOnSkip`（引擎级：`run.LastOutput == HTML` 且 `JudgeJSON` 含 `"skipped":true`）。变异验证：把 `skipWith` 改回 `SetLastOutput(notice)` 或用 `intent.go` 的原始输入，上述用例立刻红。

## 意图路由：三处缺陷（两处显示/口径，一处空输入根因）

用户拿「用 html 模拟 k 线图」跑 `intent-router`，轨迹显示 `已选分支：意图:问答` 与「判定: 未通过」，且 HTML 只被打印进聊天、没有落盘。查下来是三个独立缺陷（③ 才是根因，①② 先被误当成根因）：

**① 分类口径把交付物类任务吸进「问答」。** 旧口径把「问答」定义成「凭现有知识就能答完（解释/**写作**/翻译/总结）」——生成一个自包含 HTML 页面在模型眼里正是"不需要外部信息的写作"；而「任务」要求"必须读文件/查外部信息/改动环境"、「代码」被限定为"js/python 算出结果的计算"，两条都不命中。单选分类于是稳定落「问答」，而该支路的「直接回答」节点配了 `{"tools":{"enabled":false}}`，**永远不会写文件**。现把主轴换成「要不要动工作区」：不产出文件才是「问答」，要落盘成页面/前端产物的归「任务」，「代码」仍只指可执行计算；并显式写一句「判据是要不要动工作区，不是模型会不会写」。

**② 「判定: 未通过」是显示造假。** 意图节点的 `judge_json` 里放的是分类标签（`{"intent":"…","raw":…}`），**根本没有 `pass` 字段**（`intent.go:180`）。前端 `fmtJudge` 先认 intent（`trace.js:417`），后端预置轨迹行文本的 `judgeText` 没有这一支（`trace_recorder.go:452`），于是 `j.Bool("pass")` 把缺失字段读成 false → 每个意图节点都被印成「判定：未通过」，而它实际 `Pass:true` 且路由正常命中。现 `judgeText` 补 intent 分支，与前端同口径。

顺带确认：**内置 loop 的轨迹重建路径不受影响**——`buildNodeRunsFromTraceRows`/`inferTraceNodeType` 只在画布未启用（无 `agentloop_node_runs`）时使用，画布 run 直接读 node_runs 的 `judge_json`。

**③ 上面两条都不是根因：分类器收到的是空串。** 换了口径、重播种、重启后同一条任务照旧走「问答」。于是去看生产库里那次 run 的 `agentloop_node_runs.request_json`（run `lr-mua09syt5d2d2d1`）：新文案确实作为 system 消息进去了，但 user 消息以「输入：」结尾、后面什么都没有；对照各节点 `output` 长度是 start=141、intent=0、model=0。**`start` 节点只写自己的 `node_run.output`（那段 `[system] …\n[user] …` 调试预览），从不写 `lastOutput`**（全图只有 `ctx.SetLastOutput` 会写），而 `intent` 紧跟 start，于是它归类的是空内容通道。空输入下模型只能凭 prompt 里那段分类口径自己挑一个，表现就是「问什么都稳定落到第一个标签」——这也解释了为什么换文案完全没用。`intentSource()` 现在把两种「上游没给东西」的形态都回落到本次任务原文（`ctx.Task`）：内容通道为空、或 start 预览的 user 段是「(已注入，不重复追加)」占位。注意它只改送进分类 prompt 的内容，不动 `lastOutput`（下游仍需完整原文）。

这也暴露了此前的两处测试盲区：`newIntentTestContext` 永远给非空 `lastOut`，`routerLS` 无论收到什么 prompt 都返回脚本站好的标签——所以「prompt 里到底有没有任务原文」在节点级和引擎级都没人管。现在两侧都锁住了。

**改完代码为什么画布还是旧行为（模板文案的陈旧性）**：节点提示词是**播种那一刻抄进 `agentloop_nodes.work_system_prompt`** 的，改 `templates.go` 的常量对存量画布永不生效；`SeedAgentLoopOfType` 又是幂等跳过的（`store.go:46`，已有画布直接 return）。所以模板文案类修正要「重新 build → 重启 → 画布上重新加载默认画布」三步齐全才见效，缺一步都是旧行为。为降低这个缺口，分类的**通用判据**已从节点提示词上移到 `intentPrompt()`（代码侧每次运行现拼）：「判据是输入本身要求交付什么，不是模型能不能凭知识顺手做完；多个标签都说得通时选对交付物要求更具体的那个」——任何存量画布、任何一版 DB 文案都吃得到，只有标签专属定义仍留在 `workSystemPrompt`。

防回归：`handler/trace_recorder_test.go::TestJudgeTextIntentNotPrintedAsFail`（表驱动，含「intent JSON 不得出现『判定』『未通过』」）、`nodes/intent_test.go::TestIntentPromptCarriesCodeSideTieBreaker`（判据必须在代码侧现拼、且排在候选标签之前）、`web/static_contract_test.go::TestStaticJudgeTextMatchesGoFormatter` 抽出两侧函数体的**展示文案字面量集合**做双向比对（只比含非 ASCII 的，滤掉 JSON 字段名与 `typeof` 类型名），任一侧改词或删分支即红；`services/templates_test.go` 锁住分类口径与标签同源、必须点名「写文件/HTML」、且「问答」定义里不得出现「写作」。

空输入这条（③）在**两侧**都锁：节点级 `nodes/intent_test.go` 的 `TestIntentSourceStripsStartPreview`（表驱动，新增「内容通道为空 → 用任务原文」一行）与 `TestIntentClassifiesTaskWhenContentChannelEmpty`（断言 prompt 含任务原文、且不以孤零零的「输入：」结尾，同时 `Judgment.Intent` 已写入）；引擎级给 `routerLS` 加了 `intentPrompts` 捕获（只记分类那一次请求），三个画布用例都断言**任务原文真的出现在分类 prompt 里**——不再因为脚本化标签而放过空串。变异验证：删掉 `intentSource` 的空通道回落，上述 5 个用例立刻红（节点 2 + 引擎 3）。多处经变异验证（改文案/加回「写作」/删 intent 分支立刻红）。

## 跨节点共性优化（引擎层）

按优先级排序，前两批对应此前优化方案的第二/三期：

1. ~~**并发状态隔离**~~：已完成。`Engine.workerRuns`（`workerID → 在飞 run 数`，`e.mu` 保护）在 `startRun` 建 run 时 +1、`execute` 收口时 -1，`finalizeRun` 只在计数归零时把 `agentloop_graphs.status` 收回 `idle`。此前同 worker 并发两 run（对话 inbox 的 `(worker,session)` 单飞只管同一会话，手动「运行画布」与任务派发各开各的 run）时，先完成者会把仍在运行的画布展示态覆盖成 idle。
2. ~~**skip 三态贯通**~~：已完成。`judge`/`e2e`/`count` 规则均支持 `verdict:skip` 显式分流，前端判定下拉含「不适用（skip）」，`ReflectState.Record` 对 skipped 两边不记（既不计失败也不计共识）——回归防线见 `engine_matchrule_internal_test.go` 与 `engine_steps_count_internal_test.go`。
3. **节点声明式超时/重试**：`LoopNode` 增加 `TimeoutMs/RetryPolicy`，`executeNode` 外包 `context.WithTimeout` + 指数退避（仅对可重试错误：429/超时/5xx），消除 model 挂死与瞬时错误整轮判死。
4. **类型扩展收敛**：新增节点需改 Factory、`loopNodeTypeLabel` switch、`runGraph` type switch、前端 `AL_PALETTE`/`NODE_DESCRIPTIONS`/`NODE_HELP`/`alNodeLabel`/`nodePowerInfo`/`NODE_TYPE_LABEL` 共 8+ 处。本轮加 `plan/summarize/repl` 三种节点实地复现了这种漂移（前端漏一处就是调色板有节点但轨迹不显示），宜让 `NodeExecutor` 接口自带 `Label()/Description()/Routes()`，引擎按接口路由，前端枚举改接口下发。**已先行补上检测侧**：`src/internal/web/static_contract_test.go` 以 Go 源码（`LoopNode*` 常量、`matchRule` 的 case 集）为权威，逐一对齐内嵌 JS 的 6 处枚举，漏一处即测试红——把「点了才静默出错」提前到编译期。接口化重构本身仍未做。
5. ~~**护栏阈值配置化**~~：已完成，见下节「24 小时长任务默认参数」。
6. ~~**判定预算告知**~~：已完成。`budgetNotice()`（`engine_cancel.go`，紧跟 `mustAbort`）在模型调用用量达 **75% / 90%** 两档时，经 `runState.inject()` 走 `PendingInject` 通道把「已用 X/Y、剩 Z，请开始收尾 / 立即给出可交付答复」送进下一次 `ModelStep`；档位只进不退、每档整轮只发一次（`budgetTier` 由 `runGraph` 持有），`callLimit=0`（不限调用）时恒静默。注入点选在 `node.Type == model` 分支内，确保只在这一步真要调模型前挂话。

防回归（本批两项）：`engine_budget_internal_test.go` 锁住分档/单调/剩余下界/`callLimit=0` 静默与在飞计数归零才置 idle；`engine_budget_e2e_test.go::TestBudgetNoticeReachesModel` 用受控 `LoopSession` 断言提示**真的出现在模型实收的 userText** 里（只测纯函数不够——本项目栽过的正是「上游写好了话，model 节点不取 `PendingInject`」）。

## 24 小时长任务默认参数

「默认能跑 24h」不是把时长上限调大就够了：`ai.loop.timeLimitMs` 一直是 48h，真正先卡住的是下面这些**静默失效或量级不对**的闸门。本批改动只放宽「任务长度预算」，不动「死连接看门狗」。

| 参数 | 旧值 | 新值 | 为什么必须改 |
|---|---|---|---|
| `ai.loop.maxModelCalls` | 5000 | 20000 | 24h ≈ 700~1400 轮，judge/validate/intent/e2e 每轮还额外吃调用，5000 在时长预算用完前就先撞 limit |
| `ai.loop.maxNodeExecs` | （无此参数） | 0（=按画布宽度推导） | 新增显式参数。此前 `nodeCap` 直接等于 `callLimit`：一次模型调用摊 3~4 次节点执行（model→tools→judge→branch），默认画布跑不到 1/3 调用预算就以「疑似画布成环」终止。现由 `nodeExecCap()` 按 `调用上限 × max(8, 节点总数)`（或 `MaxIterations ×` 同系数）推导，只拦真正不调模型的死循环 |
| `ai.queue.evictIdleMs` / `ai.sse.idleMs` | 字面量 `60*60` | 3600 | properties 解析器**不求值表达式**，`60*60` → `ParseInt` 失败 → 静默回落 0，空闲保活完全失效，长任务在工具执行/压缩的空档被摘连接 |
| `model.timeoutMs` | 120000 | 600000 | 只约束非流式调用（judge/validate/intent 评估会话、上下文压缩摘要、手动画布运行）。长上下文下这类调用轻松破 2 分钟，120s 会让压缩静默失败、判定节点直接报错终止整轮 |
| `ai.agent.resumeMaxWaitMs`（UI 量程） | max 7200 | max 604800 | 前端续连等待的可配量程封顶 2h，无法覆盖超长任务；值本身仍默认 1800s（断线后自动重连，非硬限制） |
| e2e runner 超时 | 120s 硬编码且不强制 | 120s 默认 + 节点 `workConfig.timeoutMs` 可配 + Go 侧 `exec.CommandContext`+`WaitDelay(15s)` 强杀 | 旧实现只把 `--timeout` 传给了 Node 进程，runner 若卡在 pipe 上 Go 侧永不返回，整轮 hang 住；现在到点必杀并回结构化错误 |

**刻意保持不变**（它们是「死连接/卡死」护栏，不是任务长度上限，放宽等于失去保护）：流式线路静默 `ai.sse.wireIdleMs`→900s、MCP 60s、terminal 600s、browserexec 1800s、grep 30s、停滞/doom 计数、`ReadHeader/ReadTimeout`、SQLite `busy_timeout` 8s。流式没有「总耗时上限」这个概念，只有内容空闲 `ai.sse.idleMs`（本批从静默 0 修回 3600s）与线路静默两把空闲钟。

**运维注意**：`model_configs.timeout_ms` / `model_defaults.timeout_ms` 的列默认值已改 600000，但**已建库的存量行仍是 120000**（不做数据迁移，避免覆盖用户显式设置）——老库需在「模型配置」界面把超时抬到 600s。

**覆盖层级**：节点 `workConfig` > worker `config` > 全局默认。`ai.loop.maxNodeExecs` 已进 `fields` schema，故自动出现在 AI 管理页与 worker「运行参数」面板两处；e2e 的 `timeoutMs`、`maxIterations` 仍为节点级 API 字段（画布 UI 未暴露）。

> 更正（本批）：原文此处还写了「节点『参数』Tab」。节点编辑器从来没有这个 Tab —— `alWorkConfigParamFieldsHTML` / `alBindWorkConfigParams` 在 HEAD 里就是**零调用点**的孤儿函数（它们渲染的 `#alParamsPanel` 在 `tabs` 数组里没有落点），本批随死码一并删除。`workConfig.params` 只能经 API 设置。

防回归：`src/internal/config/loop_limit_test.go` 锁住「默认值必须是可解析字面量且落在 UI 量程内」+ 长任务量级断言；`engine_nodecap_internal_test.go`/`engine_nodecap_test.go` 锁住推导公式与「无模型死循环必须被熔断」；`e2erun_timeout_test.go` 锁住卡死 runner 会被强杀。

## 数据库命名规范 v5：表/列/索引收敛

此前库面的问题是**声明与实态脱节**：`schema-unified.sql` 声明的只是一副骨架，三十多个列靠 `ensureColumn` 在启动时补上，表名里还留着早已下线的品牌（`studio_review_*`、`worker_agentloop`），同时存在四张没有任何 UI 入口的写侧死表。本批把三件事一次做完。

**规范（4 条，写进了 `.sql` 文件头）**：表名一律复数；`_json` 只用于 JSON 文档列（纯文本块如 `work_system_prompt` 不加）；索引名 `idx_<表>_<列…>`，且不得与主键/唯一键的隐式索引重复、不得保留无查询路径的索引；外键约束名 `fk_*` **冻结**（改名要重建全表，收益为零）。

| 动作 | 对象 | 说明 |
|---|---|---|
| 删表 | `sampling`、`team_runs`、`team_run_items`、`studio_review_artifacts` | 无 UI 入口；连同写链与不可达端点一并删除。团队编排运行态改为只在内存 |
| 改表名 | `chat_log→chat_events`、`round_trace→round_traces`、`context_archive→context_archives`、`context_compression→compression_snapshots`、`global_default_model→model_defaults`、`studio_review_cycles/verdicts→task_review_*`、`worker_agentloop→agentloop_graphs` | 共 8 张。最终 26 张表 |
| 改列名 | `workers.model_config/memory_config/config→*_json`、`messages.images/attachments/trace→*_json`、`todos.metadata→metadata_json`、`tasks/studio_review_cycles.finished_at→ended_at`、`compression_snapshots.last_at→last_compressed_at` | 共 10 列 |
| 索引重建 | 迁移时 `DROP` 所有不在白名单里的历史索引，由 `.sql` 统一建 | 现 31 个。生产库实测清掉 43 个陈旧命名索引 |
| 补声明 | 25+ 个原本只靠 `ensureColumn` 存在的列写进 `.sql` | `ensureSchema` 与真实结构从此一致；`migrate()` 只做列回填与数据回填，不再建任何索引 |

**执行顺序不可调换**：`NewDataStore → migrateV5() → ensureSchema() → migrate() → stamp v5`。`migrateV5` 必须在 `ensureSchema` 之前，否则 `.sql` 会先 `CREATE TABLE IF NOT EXISTS` 建出新名空表，`ALTER TABLE … RENAME TO` 就没有落点。迁移全程 `PRAGMA foreign_keys=OFF`（结束后 defer 复原），并逐项 `hasTable/hasColumn` 守卫 ⇒ 新库执行是零操作，跑两遍也零操作。

**两处已知的取舍**：① 删掉 v21 的 `studio_id` 兼容垫片后，pre-v21 且 `studio_id` 未删的极老库在迁移后写评审周期会因该列缺值报错，按报错列名 `ALTER` 掉那一列即可（本机库早已过了 v21，实测无残留列）；② Go 侧标识符与 API 的 camelCase JSON 键**刻意不改**（`ChatLog*`、`Studio*` 等），只改 SQL 字面量与 `rowmap` 读取键，避免把 DB 规范变成一次前端契约变更。

防回归：`schema_v5_contract_test.go` 三条用例 —— 新库结构 == `.sql` 声明、`v5IndexSet` == 声明索引集、迁移库结构 == 新库结构（逐列比对 `name|TYPE|nn=|pk=`）、迁移幂等。迁移库这一侧用的是 `testdata/pre_v5_live.sql`——从**真实备份库** `sqlite_master` 导出的 30 张表 + 50 个索引原文，不依赖本次改名清单，因此改坏名单一定会红。已对三处做变异验证（漏改表名 / 漏改列名 / 索引白名单少一项）均被捕获。

## 数据库 v6：团队模块整体下线（含两张表）

v5 只把团队的**运行态**表（`team_runs`/`team_run_items`）删了，留下 `teams`/`team_members` 与整套 CRUD。本批把整个模块连根删掉，理由是它解决不了它声称解决的问题：编排实为「同一句需求群发给每个成员，manager 再汇总一遍」，与画布的多节点编排语义重复，却拿不到画布的任何可见性——运行态不落库、无进度流、无执行轨迹、没有 `team` 工具组可供模型自主调用。既与画布抢职责，又比画布弱，保留只会多一条无人维护的第二执行路径。

| 动作 | 对象 | 说明 |
|---|---|---|
| 删表 | `team_members` → `teams` | 先子表后父表（子表对 `teams`/`workers` 各有一个外键）；`idx_team_members_worker_id` 随表消失，`v5IndexSet` 同步去掉该项。最终 24 张表 |
| 删后端 | `internal/orchestration/`、`handler/team_handler.go`、`dao/{services/team.go,impl/team_dao.go}` | `Deps` 去掉 `Teams/TeamMembers`；worker 删除前的 `checkWorkerNotInTeam` 前置校验随之外删 |
| 删路由 | `RouteTable` 的 10 条 `team` 项 | `route_table_test.go` 的 orchestrator 桩随之删除，条件路由只剩 loop handler 一处（需 engine 非空） |
| 删前端 | 「更多」菜单项 + 4 个弹窗 + `app.js` 整段团队逻辑 + `style.css` 团队块 + 两处工具组标签 | 工具组标签删后 `.cap-badge-team` 失去生产者，一并删除 |

**执行顺序**：`migrateV5() → migrateV6() → ensureSchema() → migrate()`。v6 只删表不改名，因此放在 `ensureSchema` 之前是安全的——`.sql` 已不再声明这两张表，若放在之后反而会被重新建出来。全程 `PRAGMA foreign_keys=OFF`（defer 复原）+ 逐表 `hasTable` 守卫 ⇒ 新库执行零操作，跑两遍也零操作。

防回归：`schema_v5_contract_test.go` 的「冗余表必须彻底不存在」断言同时覆盖新库与迁移库两侧，`teams`/`team_members` 已加入 gone 名单；`TestRouteTableSync` 锁住路由集，`TestNoDeadCSSClasses`/`TestNoUnstyledClassTokens` 锁住前端残留。已对 `ds.migrateV6()` 调用点做变异验证（注释掉即 FAIL）。删 CSS 时该围栏顺带暴露了一个既有幽灵类：确认弹窗 `class="modal-box sm"` 的 `sm` 此前只被 `#teamModal .modal-btn.sm` 这条作用域根本不相交的规则"认领"，token 级比对把它掩盖了 ⇒ 已删除该无效 token，视觉零变化。

## 前端体积与静态资源缓存

前端是 `//go:embed all:static` 进二进制的三文件 SPA（app.js / agentloop.js / trace.js + style.css + index.html），没有打包器，也没有任何编译期信号告诉后端「这个 class / 这个函数已经没人用了」。本批做两件事：**先让每次导航不必重传 1MB**，**再把已经没人用的删掉**。

**① 缓存与压缩**（`src/internal/web/handler/static_handler.go`）

| 项 | 旧 | 新 | 理由 |
|---|---|---|---|
| `Cache-Control` | `no-store` | `no-cache` | 允许浏览器存副本，但每次仍必须带 ETag 回来校验 —— `no-store` 等于每次切页面全量重传整个 bundle |
| 校验 | 无 | 强 ETag + `If-None-Match` → `304` 空响应体 | ETag 由 `(文件名, 体积, 启动时间, 编码变体)` 做 fnv32：`go build` 后启动时间变 → 旧缓存自动失效，不需要内容哈希也不需要改 `?v=` |
| 压缩 | 每个请求现压（或不压） | 首次请求一次性预压缩并常驻 | embed 内容进程生命周期内不变，`BestCompression` 只算一次，之后每请求零压缩 CPU。<1KB 的文件不压（`gzipMinBytes`）；压完不更小的也不压 |
| 变体 | — | raw 与 gzip 各有独立 ETag + `Vary: Accept-Encoding` | 同一 URL 两种编码共用 ETag 时，代理缓存会把 gzip 副本发给不支持编码的客户端 |

实测（Chromium + 真库副本，`performance.getEntriesByType`）：**首屏五资源传输 317,426 B（gzip 后，原文 1,132,128 B = 27.5%）→ 二次导航四个 JS/CSS 全部 `304`，整页传输 1,200 B**。

**要说清收益来源**：删死码本身几乎不省传输 —— gzip 早把那些重复模式压没了（改动前 1,169,838 → 319,948 B，改动后 1,132,128 → 311,821 B，只少 8 KB）。真正省的是**缓存语义**（`no-store` → `no-cache`+ETag：每次切页面从 300KB 降到 1.2KB）和**预压缩常驻**（每请求零压缩 CPU）。删 37 KB 源码的收益落在可维护性与「画布上静默失能的控件」上，不在带宽上。

**② 死码删除**（判据保守，四条规则同时成立才算死）

| 对象 | 数量 | 表现 |
|---|---|---|
| `style.css` 死 class | 125 个 class / 726 行 | 选择器里的必需 class 在 3 个 JS + index.html + e2e + `web/*.go` 全语料里零出现 → 该规则永不匹配 |
| `app.js` 顶层声明 | 12 个（221 行） | 含整条模型徽章链 `renderModelBadge`/`showModelDropdown`/`switchToModel` 等 —— 「当前模型」徽章的 DOM 早已删掉，只剩点击绑定在 `#modelBadge`（不存在）上 |
| `agentloop.js` 顶层声明 | 14 个（147 行） | 含 `alRender`、`alLoadConfigSchema`、`#alParamsPanel` 一族（见上一节的「参数 Tab」更正） |

判据细节：class 令牌还须不属于**拼接前缀族**（`'rf-b-' + x` 保护全部 `rf-b-*`）、不是 map 值前缀；JS 声明的标识符在整个语料里的出现次数 ≤ 它自身声明次数，且**必须迭代到不动点** —— 删掉一个函数会让它的私有 helper 变成新的死码（`alLoadConfigSchema` 一删，`_alConfigSchema/_alConfigValues/_alConfigPromise` 同时失去唯一消费者）。带死 class 的复合选择器一并删除（`.pending-row .pdel-btn` 可删，独立 `.pdel-btn` 保留）。

**顺带修掉的两处既有缺陷**（不修就是把坏状态锁进契约测试）：
1. `style.css` 里 `ts-*` 统计面板的十条后代选择器挂在**已不存在的祖先** `.task-stats-panel` 上 —— 面板迁进 `#taskStatsModal` 时去掉了包装层 class，这批规则从此永不匹配，「任务运行统计」弹窗是无样式的。已改挂真实容器 `#taskStatsBody`。
2. `ApplyCors` 用 `Set("Vary","Origin")` **抹掉**处理程序已声明的 `Vary: Accept-Encoding`（`Vary` 是逗号列表，且 `ApplyCors` 在写出前最后一步才跑）。改为 `addVary` 并入既有值。丢了这一维，共享缓存就会把 gzip 副本发给不支持编码的客户端。
3. `index.html` 有一段 `<!--` 未闭合的注释（把后面的 DOM 整段吞进注释里，工作室标题元素因此长期「删不掉」），以及 `.ts-modal-hint` 块后一个多余的 `}`（使后续规则整体错位一级）。

防回归：`handler/static_handler_test.go` 13 例（编码变体选择、304 五种 If-None-Match 形态、per-variant ETag 互异、门槛与「不更小就不压」、资产缓存常驻且变体共享、SPA 回退与 404、`/api/` 透传、路径穿越、`acceptsGzip` 表驱动含 `q=0`）；`frontend_deadcode_test.go` 两例把「死码不得复活」做成常驻栅栏 —— 新增一条无人使用的 CSS 规则或零引用顶层函数即红。变异验证 7/7 全被捕获（死 CSS 规则、死 JS 函数、304 分支失效、两变体共用 ETag、`Vary` 被抹、无脑压缩、绕过体积门槛）。

浏览器冒烟（真库副本 + 新起服务，Chromium）：员工弹窗 7 个 Tab（每屏 33~60 个可见控件，运行参数含 `maxNodeExecs`）、全局模型配置值表（4 行）、Agent Loop 画布（5 节点 / 12 调色板项 / `.rf-cnode` 背景+圆角样式命中，`rf-b-*` 拼接族未被误删）、轨迹弹窗（128 个节点块）、任务运行统计弹窗（`#taskStatsBody` 实测 `font-size:12px`、`.ts-grid` `display:grid`、`.ts-traj th` `font-weight:600` ⇒ 改挂容器后样式确实重新命中）。全程 `console.error` 与 `pageerror` 均为 0。

**③ HTML 侧与「类名写错」的反向漂移（追加）**

前两条栅栏都朝一个方向（CSS/JS 里有人用才算活）。「删除没有使用的**元素**」需要反向口径，所以补了 `TestNoUnstyledClassTokens`：**JS/HTML 写出的每个 class 必须在 `style.css` 里有规则**，除非落在带理由的豁免表里；同时反向校验豁免表不得留下已无人使用的条目（否则失守的条目会伪装成已审）。抓取只认四种 class 赋值写法（`el(tag,'cls')` 第二参、`class="…"`、`className='…'`、`classList.add/remove/toggle` 的**首个**实参 —— 后面的 `getAttribute('data-cat')` 不是 class），以 `-` 结尾的拼接前缀整体放过，口径与前缀族豁免一致。

| 对象 | 处置 | 依据 |
|---|---|---|
| `<footer class="statusbar">` + 6 条规则 | 删（HTML 6 行 / CSS 36 行 −893 B） | 三个插槽 `#sbLeft/#sbCenter/#sbRight` 全仓零 JS 引用，左槽写死 `mexchange · workspace` 且永不更新 —— 唯一真正的死元素 |
| `index.html` 其余 | 不动 | 1,017 个标签 / 346 个带 id 元素：永久隐藏外壳 **0**、零引用交互控件 **0**；另有 9 个死 id（`connStatus/rpTable/mtTable/…`）元素本身在渲染，只删属性收益为零 |
| `rt-cfg-row/key/val` → `makeKV()` | 修 | 三个类名 CSS 里根本不存在，而同一个 `.rt-cfg` 容器其余 11 处都用 `rt-cfg-kv/-k/-v` ⇒ 「节点配置」一节此前是裸文本竖排，没有琥珀 chip 外观 |
| `rt-tools-list`/`rt-tool-item` → `rt-tools`/`rt-tool`；`rt-exec-item/idx/name` → `rt-tool-exec-item/rt-tool-idx/rt-tool-name`；`rt-tokens`+3×`rt-token`（两处）→ `rt-cfg`+`makeKV`；`ct-field-checkbox` 属性删 | 修（4 组共 8 个 token） | CSS 里对应族**早就存在**（`style.css:3361/3362/4910/5133/3423/4191`），且同一段代码的兄弟元素用的就是这些名字 —— 只有这一处用了 invented 名，是改名漏改 |
| 其余 30 个无规则 class | 登记豁免（① 同元素有基类承担样式 / ② 纯行为钩子 / ③ 已可见欠账） | 例：`modal-btn-ghost` 靠 `.modal-btn`；`bgt-kill/tdel-btn` 是点击代理；`rt-error-box/rt-err/rf-warn/field/tl-round-body` 属 **③ 视觉欠账**（无配色或靠 UA 默认堆叠），本轮只登记不扩大改动面 |

漂移检查从 46 个候选起，8 个判为真漂移并修掉，`TestNoDeadCSSClasses` 与 `TestNoDeadJSDeclarations` 改后仍绿（说明重命名没把任何 CSS 族变成孤儿、删 statusbar 没留孤儿规则，括号 1743/1743 平衡）。变异验证 2/2：把 `ctx-menu` 写成 `ctx-menuX` → 红；往豁免表塞一条无人使用的 `zz-not-used` → 红。

**这轮没跑的测试**：只动了 `static/` 三件套与一个 `_test.go`，Go 运行时代码零改动，且 `statusbar` 在 `e2e/` 下 grep 零命中 ⇒ 未重跑 e2e 套件（`go vet ./internal/web/...` + `go build ./cmd/server` + `go test ./internal/...` 已过，仍只有 `bg/impl TestRunningTasksNotReaped` 那条既有红）。首屏体积只报了原文增量（1,132,128 → 1,130,510 B，−1.6 KB），未重跑浏览器 gzip 计量 —— 这个量级不值得为它重开一次冒烟，别再拿它当第二个「311,821 B」引用。

## Mermaid 布局：换成 vendor dagre，深色配色只作用于全屏预览

md 里的 ` ```mermaid ` 原先由 `app.js` 手写的零依赖 SVG 渲染（自研分层：先按出度排 rank，再逐层摆放）。它能画但缺 dagre 的两件关键东西 —— **跨层边的虚拟节点链**和**迭代式减交叉排序**，于是长边直接横穿节点、回流边把整张图拉歪。参考页（`8 种 AI Agent 架构.html`）用的是 mermaid 11.16.1 的 flowchart-v2 = dagre-wrapper，所以这轮按选定路线把**真包 vendor 进来**，手写渲染器降级为兜底。

**① 双轨与加载时机**

| 环节 | 做法 | 为什么 |
|---|---|---|
| 产物 | `static/vendor/mermaid.min.js` 3,566,058 B（gzip −9 后 971,244 B） | IIFE + `globalThis["mermaid"]` 赋值，不是 ESM ⇒ 直接 `<script src>` 即可，无需打包器 |
| 加载 | 只在页面真的出现 mermaid 代码块时由 JS 注入一次；加载失败/离线置 `MM_DEAD` | 不进 `index.html`，首屏传输不变（上一节实测的 317,426 B 不含它）；二进制 33,583,104 → 37,171,200 B（+3.59 MB，`//go:embed`） |
| 渲染 | `md()` 同步出**手写 SVG 占位**，`MutationObserver` 抓到 `.md-mermaid[data-mm]` 后异步整块替换 | `mermaid.render` 是异步的，`md()` 不是。占位保证「图一定在、立刻可见」，替换成功则 `data-mm-done=1` |
| 流式 | 升级排程带 400 ms 静默期，且跳过已被下一帧顶替掉的节点 | 逐 token 排版会把一段流中的图排上百次半成品版；静默期后只排最终那一版 |
| 内存 | 源码登记表封顶 400 条、只留最新一半；id 用单调序号不用数组下标 | 每来一帧就登记一条「更长一截」的新源码，不封顶则长会话攒几十 MB 死字符串；下标平移会把 A 图画到 B 块上 |
| 安全 | `securityLevel` 保持默认 `strict`，并有测试禁止 `loose` | 气泡里的 mermaid 源码是模型输出，`loose` 会让 htmlLabels 走 `innerHTML` |

**② 深色配色只落在 `.fullscreen-modal .md-preview`**（气泡仍是白底纸面风，作用域越界本身就是断言项）

mermaid 把自带样式表以 `#渲染id .node rect{…}` 内联进 SVG —— ID 选择器压过这里的 class 链，所以覆盖必须 `!important`。类名清单**不是照文档抄的，是在真页面里渲染一张 9 节点 / 8 边图（含菱形、圆柱、圆角、带标签边）后从 SVG 的 class 全集里挑出会被 paint 的那些**，两条踩坑：

- flowchart-v2 的边是 `g.edgePaths > path.flowchart-link`，**没有** v1 的 `.edgePath` 包装层 —— 选了它就是写死一条永不匹配的 CSS（实测 `querySelectorAll('.edgePath').length === 0`），故单列 `mermaidDeadSelectors` 禁止它回来；
- htmlLabels 默认开启，边标签实测结构是 `g.edgeLabel > g.label > foreignObject > div.labelBkg > span.edgeLabel > p`（mermaid 11.16）。浅紫底 `#f4ddff` 是它按 `#渲染id .edgeLabel p{background-color:…}` 画在**最内层那个没有 class 的 `<p>`** 上的 —— 类名为空的元素绕开一切类选择器，所以只整外层 `.edgeLabel` / `.labelBkg` 两层盖不住它，表现是「深色卡上边标签浅紫底 + 我们继承下去的亮字 = 文字看不见」。`p` 与 `rect`（半透明底衬，mermaid 给 `opacity:.5`）都必须各自列进选择器。无标签的边也生成 `.labelBkg`，但实测宽高为 0，整深色不会在图上留无字黑块；
- 箭头 `<marker>` 内有 path/circle/polygon 三种形状，只整 path 时 cross 类箭头仍是近黑 `#0b0b0b`，落在深底上等于看不见。

判别「这是 vendor 产物还是手画兜底」用 `svg[aria-roledescription="flowchart-v2"]`（根 svg 的 class 只是 `flowchart`，`flowchart-v2` 出现在 `marker` 的 class 里 —— 拿 `svg.flowchart-v2` 选会恒空，本轮就先踩过一次）。

**③ 防回归**

`src/internal/web/static/style.css` 里那条浅紫 → 深底亮字的边标签规则是后补的：用户报「深色预览里 `结果摘要` 这类边标签文字与底色一致、风格不统一」，根因见上。所以深色断言不只点测已知类名，还有一条**逐元素扫整张图卡**、不许出现 `rgb(244,221,255)` 的兜底——漏网的永远是没预料到的那一层。

`src/internal/web/mermaid_theme_test.go` 4 例：JS 打出的 `mm-*` 类与 CSS 覆盖集合**相等**（多一条也算红）、深色图卡底色不得是白、vendor 包必须在且是懒加载（并禁止 `securityLevel:'loose'`、要求 `startOnLoad:false`）、15 条渲染类选择器逐条在位 + 死选择器不得复活。选择器匹配带类名字符边界（RE2 没有负向断言，自行检查后继字符），否则 `.labelBkg` 改名成 `.labelBkgX` 会因前缀相同被放过。正向死码围栏的语料把 `static/vendor/*.js` 算作 class 生产者，反向围栏**不**读 vendor（否则 mermaid 内部上千个类名会把那条测试作废）。

真产品验证是新加的 e2e 套件 `bash e2e/run_mermaid_preview.sh`（19 条断言，26 s，端口 8403/8402）：vendor 资源 200 + `application/javascript` + gzip；升级前手画兜底在位（`.mm-box` 8 个、dagre 产物 0）；随后整块替换（7 节点 / 8 条 `path.flowchart-link` / `g.edgePaths` 1 / 手画 `.mm-box` 归零、无残留 pending）；深色八项逐一按 `getComputedStyle` 的 rgb 值断言（卡底 `22,22,22`、节点 `35,43,54`+描边 `93,113,137`、文字 `223,230,238`、连线与箭头 `127,139,153`、边标签底衬 `27,31,36`、边标签文字本体 `.edgeLabel p` 深底亮字、外加逐元素扫描图卡内零浅紫）；**气泡侧**用假模型流式吐同一段围栏，断言它同样走 dagre 且**没**被深色污染（节点实测 `255,244,221`、边标签 `<p>` 仍 `244,221,255`、卡底 `255,255,255`）；`console.error`/`pageerror` 均 0。变异验证 4/4：`.labelBkg` 改名 → 选择器围栏红；深色值改错 → e2e 只有「边标签底衬」那条红；删掉 `.edgeLabel p`/`.edgeLabel rect` 两个内层选择器 → Go 围栏红 + e2e 同时报出 3 个 `p{backgroundColor:rgb(244,221,255)}`（正好对应用户截图里 3 个带标签的边）；把 `.edgeLabel p` 的深色规则去掉 `.fullscreen-modal .md-preview` 作用域 → 只有「气泡未被污染」那条红（说明作用域断言不是死码）。

**没做的事**：气泡里的 mermaid 配色未做定制（仍是 mermaid `base` 主题浅色，白底气泡上对比足够）；`agentloop.js` 画布的逆流边绘制期绕行（B 块）未动。

## 轮次进度与工作区改动可视化：两枚脚部芯片的取数与择优

聊天里每轮助手气泡此前只有正文和工具卡片 —— 看不出「这轮干了 6 步中的第几步」，也看不出「这轮到底动了哪些文件」。参照 7 个项目的做法各取一种，落成两枚脚部芯片（渲染与时序见 `chat-render-flow.md` §11.8）。

### 步骤芯片：取模型自报的 todo 清单，不取引擎步数

| 项目 | 步数来源 | 语义 | 标签口径 |
|---|---|---|---|
| opencode | 模型工具 `todowrite` | 整表替换（`tool/todo.ts:31`） | 侧栏列表，无 i/n |
| codex | 模型工具 `update_plan` | 整表提交 | `Updated Plan · {completed}/{total} complete`（`tui/src/history_cell/plans.rs:226`） |
| grok-build | 模型工具 `todo_write` | 整表提交（reminder 驱动） | `{done}/{total}`（`xai-grok-compaction/src/reminder.rs:204`） |
| hermes-agent | 模型工具 `todo` | 默认整表替换，可选 `merge`（`tools/todo_tool.py:38`） | `{done}/{total} task(s)`（`agent/display.py:986`） |
| SoL-Pi | 模型工具 `update_plan` | 整表提交（工具描述里明写「Send the complete plan on every call」） | `Plan: N steps, M completed` |
| cc-haha | 两套并存：旧 `TodoWrite`（整表）+ 新 `TaskCreate/TaskUpdate`（**逐条 patch**） | 分裂 | `TaskListV2.tsx:195` 「N tasks (X done…)」 |
| pi | 无 todo/plan 工具 | — | — |

**取法**：整表提交是压倒性共识（6/7，pi 没有），mowen 的 `todo_write` 本来就是整表语义、且压缩时已进 `todo_ledger`，所以芯片**不做任何增量合并**，直接取本轮最后一次 `todo_write` 的清单覆盖前一次。状态词表只有 `pending / in_progress / completed` 三种（hermes 与 grok-build 多的那一个 `cancelled` 没取 —— mowen 的清单里没有「作废」这条路径，多加一态就多一处前端要处理却永远为空的分支）。**不采 cc-haha 的逐条 patch**：那需要一个服务端任务注册表和 ID 稳定性，而这里的清单每一帧都是全量，加 ID 纯属自找麻烦。

**唯一一处刻意的口径妥协**：`in_progress` 在轮次进行中**不计入完成数**，收尾时统一画成已完成（`stepStats(todos, isFinal)`）。理由是被「停止」打断的运行不该永远挂着转圈；代价是标签里的 done 数在收尾那一帧会跳一格。这一步没有更干净的解法 —— 引擎无法区分「模型忘了回报」和「用户中途叫停」。

### 文件芯片：影子 git，而不是在工具入口累加

| 项目 | 机制 | 关键位置 | 能不能看见 shell 写盘 |
|---|---|---|---|
| opencode | 影子 gitdir（与 worktree 分离，`add --all --sparse` + `write-tree` + `diff --numstat`） | `packages/opencode/src/snapshot/index.ts:71,75,149,341,700` | 能 |
| hermes-agent | 影子 git（`GIT_DIR`/`GIT_WORK_TREE` 指到自己的 store + 独立 index，比对基准是一个 **commit**） | `tools/checkpoint_manager.py:207,636,692` | 能 |
| grok-build | hunk-tracker（工具流式产生 hunk）+ fs 监听做 agent/外部写入归因，另在真仓库上跑 `status --porcelain=v2` | `xai-hunk-tracker/src/session/…/queries.rs:118,127`；`xai-grok-workspace/src/session/git.rs:1327` | 能（靠 fsnotify） |
| codex | 纯内存 `turn_diff_tracker`：只累计 `apply_patch` 的**净** delta | `codex-rs/core/src/turn_diff_tracker.rs:47,92` | **不能**（非精确 delta 时显式 `invalidate()`） |
| cc-haha | `useTurnDiffs` 收集 FileEdit/FileWrite 的 `structuredPatch` | `src/hooks/useTurnDiffs.ts:36,79` | **不能**（服务端评审另走真仓库 `diff --numstat`） |
| SoL-Pi | 模型自报 `files_changed` 数组 | `extensions/online-context-compact/tools.ts:13` | 不能，且无行数 |
| pi | 无（编辑 diff 只用于展示） | — | — |

**取法**：照 opencode / hermes 的影子快照路线。三条理由，逐条都是前面那栏「不能」里踩过的：

1. **净变化 vs 累加**：同一文件被改三次，用户要的是「相对这轮开始时净变了多少行」，工具入口累加必然报成三份（codex 之所以要在 delta 不精确时 `invalidate()`，就是被这件事逼的）。
2. **`run_terminal_cmd` 与后台进程写的文件不经过工具入口**，累加路线永远漏 —— 而 mowen 的 worker 默认 80 个工具里终端类是主力。
3. grok-build 的 hunk-tracker + fsnotify 是这里最强的方案（还能归因「外部改动」），但它需要一个常驻文件监听器和一套归因状态机；在零依赖 Go + 零构建前端的前提下，为「一个芯片」引入 fsnotify 级别的东西不划算。

**与两个参照的差异**：hermes 以 commit 为比对基准（影子仓库会长 ref、会长历史），mowen 只 `add -A` + `write-tree`，比对两端都是 tree 哈希，**不产生 commit、不动任何 ref**，影子库里增长的只有对象；opencode 用 `add --all --sparse`（配合 sparse-checkout 少读盘），mowen 不需要 sparse，因为没有并发写同一 worktree 的场景，代价是首轮 `add -A` 要读整棵树（给了 60s 超时，之后索引复用）。另外补一条参照里都没有的护栏：**显式屏蔽用户的全局/系统 gitconfig**，否则机器上的 `core.excludesFile` 会让模型刚写的文件从芯片里凭空消失（少报比不报更糟，UI 会理直气壮地说「没改」）。

### 已知边界（写清楚，不做假的精确化）

- **文件芯片只在轮次结束时出现，步骤芯片是实时的**：前者要等两次快照差完才知道，后者一收到 `todo_write` 帧就能画。
- **同一 worker 的两个并发轮次共用一个工作区**，各自的 diff 会把对方的写入也算进来。快照本身按工作区串行，所以只是交错、不是错乱 —— 本地单用户场景下接受这个结果。
- **没有 git 就整条静默缺席**，不显示 0：`MOWEN_GIT_BIN=off` 是显式关法（也供测试钉降级路径）。
- 二进制文件只标 `B` 不进 `+A -B` 汇总：git 给它的是 `-`，进汇总就是假数。
- 单轮 500 个文件上限，超出按改动行数保留最多的并 Warn（防一次失控批量重写把 `messages.files_json` 撑成 MB 级行）。

### 数据落点与验证

`messages.files_json`（schema v7，`ensureColumn` 补列，无独立迁移函数）= 唯一写入点；SSE `done` 的权威 history 因此自带清单，刷新后芯片还在（时序证明在 `chat-render-flow.md` §12.1）。验证三层：`filesnap` 与 `captureWorkspaceBefore` 的 Go 单测（含 gitconfig 屏蔽、降级、上限截断）、`static_chip_contract_test.go` 4 条跨语言围栏（status 词表 == `todo_write` enum、前端读的字段 ⊆ `Change` 的 json tag、`kind` 取值 ⊆ 后端常量、下发键 == `m.files`）、`e2e/run_turn_chips.sh` 29 条真 DOM 断言。三层的每一条都做过变异验证（把口径改坏一次确认会红）。



## 体量围栏：超千行文件拆开 + 全仓库只清死码

这批的目标是「拆掉超千行的单文件 + 清冗余」，删档口径明确限定为**只清死码 + 合并重复**（不动测试、e2e 套件、文档、产品功能）。所以读下面的数字前先记住一件事：**在选定的档位里，「整体减 30%」数学上不可能达成** —— 仓库里可减的量几乎全在被保护的四类里。

**① 前端：分片 + 服务端拼接**

`static/app.js` / `style.css` / `agentloop.js` / `index.html` 四个整体文件**已不存在**，物理形态只有 `static/split/<目标文件>/<NN-职责>`：

| 目标 | 片数 | 行数 | HEAD 整体文件 |
|---|---|---|---|
| `app.js` | 16 | 13,436 | 13,436（0 开销） |
| `style.css` | 7 | 5,327 | 5,352（−25，死 CSS） |
| `agentloop.js` | 5 | 2,380 | 2,399（−19，死顶层声明） |
| `index.html` | 4 | 1,290 | 1,290（0 开销） |

拼接由 `src/internal/web/webstatic/webstatic.go`（53 行，`Read` / `SplitDirOf`）完成：**按文件名字典序**串起来，整体文件优先（无 `split/` 目录时回落）。全仓库只有 `static_handler.go#asset()` 经 `webstatic.Read` 读 embed FS，所以 mime、ETag、预压缩、`//go:embed all:static` 一行都不用改 —— 分片对下游完全透明。

拆分证明用**逐字节比对**：拆分前先取整体文件做 golden，按 plan 切完再拼回去 `cmp`。四个文件全 BYTE_IDENTICAL，因此所有按缩进/文本定位的前端断言（`static_contract_test.go`、两枚死码围栏的语料）不需要任何改写。

**② Go：同包内按职责分文件**

五个超千行文件拆成 18 个，全部 <1,000 行：

| 原文件（HEAD 行数） | 拆后 | 开销 |
|---|---|---|
| `loop/services/engine.go`（1,539） | 182 + `engine_run` 713 + `engine_branch` 452 + `engine_cancel` 220 | +28 |
| `agent/impl/default_agent.go`（1,208） | 159 + `_tools` 293 + `_capability` 280 + `_request` 261 + `_trace` 204 + `_stream` 116 | +105 |
| `web/handler/loop_handler.go`（1,188） | 258 + `_run` 365 + `_node` 326 + `_graph` 270 | +31 |
| `dao/impl/conversation_dao.go`（1,128） | 91 + `_message` 331 + `_chatlog` 315 + `_archive` 120 + `_trace` 165 + `_ctx` 154 | +48 |
| `web/handler/worker_query_handler.go`（1,061） | 564 + `_trace` 311 + `_tasks` 203 | +17 |

开销就是每片重复的 `package`/`import` 块 —— 拆分的**净成本**，写下来是为了别把它当成删掉的代码。

拆分证明用**逐声明哈希**：`tmp/go_decls.py` 对包内每个顶层声明输出 `name → 行数 + sha1(body)`，拆前后两份清单 diff 到 `_DECLS_IDENTICAL`（engine 60 个声明）。这比「编译过」更强：它排除了「搬的时候顺手改了函数体」。

**踩到的坑**（都在批次的工具链里，不在产品代码里）：
1. **块结尾必须落在「下一块的（含前导注释）起点」**。按裸声明行切会把下一块的前导注释吞进上一块，相邻两块写进同一文件时那几行注释**复制两遍** —— engine 首轮就多了约 75 行重复注释。
2. **`package` 行不一定在第 1 行**：包文档注释可以整段压在它上面，`split_go.py` 原先假定 `lines[0]`，直接崩在 `default_agent.go` 上。
3. **不能用 `gofmt -w` 兜底格式**：仓库本身不 gofmt-clean（197 个文件被 `gofmt -l` 标记，原因是未排序的 import 块 / 结构体对齐 / 文档注释规则 —— **不是** CRLF，把文件转成 LF 副本照样被标记）。对拆出来的文件跑 `gofmt -w` 会顺手改写**搬来的既有排版**，逐声明哈希证明当场作废。改为在 `emit()` 里折叠连续空行。
4. 顺带一处契约测试的结构性修复：`TestStaticRuleEditorCoversEngineRuleTypes` 按**文件名**读 `engine.go` 定位 `matchRule`，符号一搬家就红。改为 `readGoPkg()` **按包**拼接目录内全部非测试源码 —— 从此符号可以在包内自由移动而不再打破任何正则 pin。

**③ 冗余删除**

| 项 | 行数 | 判据 |
|---|---|---|
| `e2e/verify_trace_debug.js` | −955 | 与 `verify_trace.js` 的近拷贝，同一断言两套实现（重复函数盘点命中） |
| Go 零引用符号 6 处 | −92 | `chat_message` −34、`common/str.go` −34、`pathutil` −9、`ocr_factory` −7、`embed_factory` −5、`dao/services/conversation` −3 |
| 死 CSS / 死 JS 声明 | −44 | 见上一节两枚围栏；语料扩到 `split/` 后重跑 |

**④ 围栏**：`src/internal/web/repo_size_fence_test.go`（147 行，2 例）。`TestNoOversizedSourceFiles` 给 `src/` 下 `.go`（含测试）与 `static/` 全部文件钉 1,000 行上限（跳过 `vendor/`、`testdata/`、`workspace/`），超出必须在 `sizeAllowlist` 里带**理由**登记 —— 三个在册：两个测试文件（本档不拆测试）、`split/app.js/10-timeline-node-tree.js`（`renderNodeTree` 是 1,057 行不可分割整体，拆它要改行为）。白名单条目失效同样红，防止「理由消失后条目继续伪装已审」。`TestSplitFragmentsHaveNoOrphanTarget` 钉住 `split/<x>/` 与整体 `static/<x>` 不得并存 —— 并存时 `webstatic.Read` 用整体文件，改分片**永不生效**，是最难查的一种静默。

**⑤ 度量（同一口径：`src` + `e2e` 下 `.go/.js/.css/.html/.sql/.sh`，排除 `vendor/`、`testdata/`、`node_modules/`）**：**118,757 → 117,355 = −1,402 行（−1.18%）**。其中删除 1,091、拆分净成本 +229、新基础设施 +258（`webstatic` 53+58、围栏 147、契约测试的 `readGoPkg` 与用例）。**别把这批读成一次减肥** —— 它买到的是「不再有两套会各自漂移的 e2e 实现」「五个文件各职责可分别定位」「一条防止回到现状的常驻栅栏」，净行数只掉了 1.18%。

**⑥ 验证**：`go build ./...` / `go vet ./...` / `go test ./...` 全过（只余既有环境红 `bg/impl TestRunningTasksNotReaped`），新文件 `gofmt -l` 干净。重编 `../server.exe` 后跑 `bash e2e/run_all.sh`（21 套件，回归期间未二次 build）：**18 绿 / 3 红**，三个红项与 HEAD 基线**逐字一致** —— `compaction_ledger` 10/1（「至少发生 1 次压缩 done=0」）、`e2e_node_capability` 7/2（工具白名单随机抽样，未勾项名两次运行不同）、`round_detail`（A1 `msgRows=0` / A2 A3 A4 `false` / A8 `task=false`）；`defer_render`、`e2e_canvas_topology` 如预期在绿侧 ⇒ 分片与删除**零回归**。

**⑦ 明确没动**（要继续需单独批）：4 处同一身份的 `func nz(s string) string { return s }`（`agent/guard`、`agent/impl`、`client/impl`、`tool/impl`，13 个调用点、零测试引用；`web/handler/util.go:52` 的 `nz(s *string)` 是**真**逻辑，保留）；两个仍在册的超长前端片（`split/app.js/10-timeline-node-tree.js` 1,107 / `split/agentloop.js/02-canvas-modal.js` 986）—— 拆它们等于改行为，超出「只清死码 + 合并重复」档位。**（后一条已于同日的 J⑤ 修复后被围栏逼开：该片因新增 21 行到 1,007 行而红，按声明边界切成 `02-canvas-modal.js` 743 行 + `03-canvas-modal-interaction.js` 264 行，`cmp` 证明两片拼接逐字节等于原片 ⇒ 零行为改动；原 03/04/05 相应改号为 04/05/06。教训：分片名会承载锚点位置，`tmp/mutate_j235.py` 的 M4 锚点随之下移到新片。）**拆分与验证用的脚本（`split_go.py` / `go_decls.py` / `apply_split.py` / `prune_imports.py`）留在 gitignore 的 `tmp/`，是这批的可复用资产。

**⑧ 拆分审计的次生收获：一条守卫悄悄失明**

拆完顺手清查「按目录 glob 前端文件」的工具，命中一处：R-6 守卫 `e2e/check_dup_functions.js` 缺省扫 `static/*.js`（非递归），分片之后它只看得到 `trace.js` —— 13,436 行 app.js 的同名覆盖检查**整条空跑**，而且跨分片同名（拼接后才成立的新失效面）本来就没有任何工具在管。改为按 `webstatic.Read` 同口径拼接每个交付单元再扫，报行号时回指到具体分片。

修的过程中又挖出一个**比分片更早**的缺陷（2026-09-14 起就在）：它的 `strip()` 用五条正则**顺序**抹掉注释与字符串，规则之间互相造洞 —— 于是对 app.js 里 **95/480 个顶层 `function` 声明完全不可见**，样本正是最贵的那批：`openWorkerModal`、`saveWorker`、`renderSessions`、`newSession`、`renderChatHeader`、`setBusy`。一条静默失明的守卫比没有守卫更糟：所有人都以为 R-6 被守着。现改为**单遍状态机**（字符串 / 行注释 / 块注释 / 正则字面量各有归属，正则起点用「前一非空白记号 + `return` 类关键字」判定，除号不误判；行内未闭合就退回按除号处理），真实语料 **0/648 被吞**。

牙齿改成常驻断言，而不是靠人肉复查：`--selftest` 9 项，其中两项是关键 ——
- **合成夹具证不了这个缺陷**：把 `strip` 换回 HEAD 那版顺序正则跑同一套单行夹具，8 项**全绿**（`'https://…'` 里的 `//` 早被 `[^:\\]` 挡掉了，我最初假设的机制是错的）。所以加了**语料级不变量**：「真实交付单元里被抹成空白的 `function` 声明数 == 0」，旧实现立刻红（可见 553 · 被吞 95），新实现绿（648 · 0）。
- 「交付单元数 > 0」—— 防止扫描器自己退化成空跑。

两步（`--selftest` + 真扫）都接进 `e2e/run_harness_selfcheck.sh` 步骤 0，红则整套件红；接线本身也验过：临时用 HEAD 版守卫替换 → 套件表里出现 `harness_selfcheck FAIL`，还原后 `sha1sum` 与备份一致、套件回绿（PASS=10/0）。本轮只动 `e2e/` 脚本，`static/` 与 Go 零改动 ⇒ 不需重编二进制，其余 20 套件不经此路径。

## 可靠度分层：哪些路径是「实测过」的

`src/internal/loop/**` 现有 115 个顶层测试（`dao` 6、`e2erun` 6、`nodes` 57、`services` 46；`t.Run` 子用例另计）。但「有测试」不等量「实测过」，按可靠度分层如下：

| 层 | 状态 | 说明 |
|---|---|---|
| 纯函数（规则匹配、预算分档、代码挑选、异常摘要） | 高 | 穷举边界，变异可复现失败 |
| 节点级通路（`Inject` → `ModelStep` 的 userText） | 高 | `pipeline_inject_test.go` + `peer_dialog_test.go`，覆盖 plan/judge/summarize/repl/角色轮转 5 个来源 |
| CodeAct 常驻内核（真起 node/python 进程） | 高（新增） | `kernel_exec_test.go`：跨请求变量存活、stdout/异常回喂、沙箱无 `require`、vm 级超时掐断后可继续用、进程死亡→重启→命名空间丢失、Go 侧到期强杀、`CloseAll` 清进程与临时目录 |
| 引擎 + 真内核整画布 | 高（新增） | `services/engine_codeact_kernel_test.go`：`runGraph` 驱动 codeact 画布，第 1 轮代码先定义 `seed` 再报错、第 2 轮只用 `seed`——只有内核真跨轮存活才会收敛（把 `Acquire` 的复用条件改坏，回环立刻变成 3 轮不收敛） |
| 引擎漫游（选边/熔断/收尾） | 中高 | 用受控 `LoopSession` 桩驱动真 `runGraph`，含标准画布与预算告知两条端到端 |
| 意图分流整画布（架构 ④） | 高（新增） | `services/engine_router_canvas_test.go`：播种真的 `intent-router` 模板（断言 10 个节点名齐全）后驱动引擎，逐字比对四类输入的路径——问答/任务/代码/未识别；另含「HTML 产物走代码支路时最终答案仍是 HTML」与「skip 说明确实到达模型」两条。三个用例都从 `routerLS.intentPrompts` 断言**分类 prompt 里真的含本次任务原文**（此前桩无论收到什么都返回本站标签，空输入这条整条漏网） |
| 真实 LLM 端到端跑某种模板 | **零覆盖** | 本机无任何 provider 密钥（`/api/ai/config` 只有 schema），所以「架构 1/2/3/6/8 在真模型下表现如何」从未被执行过，只能靠上面的通路断言推断 |
| Schema v5（新库声明一致 + 老库就地迁移一致 + 幂等） | 高（新增） | `dao/impl/schema_v5_contract_test.go`，起点是从真实备份库 `sqlite_master` 导出的 DDL 夹具，与改名清单互相独立；另在真实库**副本**上跑过新二进制并从 5 个读接口还原过历史数据 |
| 前端画布 | 手工 | 无 JS 单测；类型漂移由 `web/static_contract_test.go` 在 Go 侧兜底 |

本轮补测顺带挖出并修掉三个此前无人发现的缺陷（都属「代码写了但从没跑过」这一类）：

1. **Windows 上 Python 内核永远起不来**：`firstLookPath("python3","python")` 会命中「应用执行别名」占位程序（LookPath 成功、进程一启动就退 9009）。现 `firstWorkingInterpreter()` 逐个 `--version` 探活、只缓存可用者（`kernel.go`）。
2. **对已关闭内核提交会 nil panic**：`closeLocked()` 把 `stdin` 置 nil，而 `Exec()` 直接 `k.stdin.Write` → run 收尾与在途节点撞上时整进程崩。现先行判 `dead || stdin == nil` 回错误。
3. **stderr 线索被读空两次**：`内核已退出: %s` 里那次 `Drain()` 已被前一个返回值消费掉，错误消息永远不带故障线索。现取一次存变量。

以及一个回喂质量问题：`repl` 失败时 `Issues[0]` 取的是异常栈**首行**（Node 是 `repl.js:1` 位置头、Python 是 `Traceback (most recent call last):`），模型拿到等于没拿到。新增 `errorSummary()` 优先挑 `XxxError: 说明` 那一行。

## 已知问题溯源

- `docs/reflection-graph-canvas-design.md`（R-14/R-18 线）：hello 任务被迫消耗 E2E 调用 → 已由产物闸门解决（`e2e.go:93-110`）。
- `docs/agentloop-compaction-analysis.md` §G8-G12：压缩层 O(n²)、无条件压缩、无闭环检测——属 agent 上下文压缩，非 loop 节点本体，另行处理。
- `docs/multi-turn-context-optimization-plan.md` §91-97：终止预算不告知模型、e2e 仅前端向——与上表 ③⑥ 呼应。
- `src/internal/bg/impl` 的 `TestRunningTasksNotReaped` 在本机恒失败：已在 HEAD `b0b932c` 的干净工作树复现同一失败，属 Windows 环境相关的既有问题，与本批长任务参数改动无关（未排查根因）。
- `agentloop_runs` 列表接口 `GET /api/ai/workers/:wid/agentloop/runs` 恒 500（`列出运行失败`）：`sqlite.go:301` 的 `ListByWorker` SELECT 漏了 `task_id`，而 `scanLoopRun`（`sqlite.go:389`）扫 12 列 → `sql: expected 11 destination arguments in Scan, not 12`。是 `b1a39a3` 加 `task_id` 列时只补了 `FindByID`/`ListByTaskID` 两处的遗漏，任何有 run 记录的 worker 打开轨迹都会踩到。已补齐该列，并由 `dao/run_bytask_test.go:TestLoopRunDao_ListByWorker` 锁住「SELECT 列 ↔ scan 目标」成对（把列删掉即复现原错误）。
- **意图路由画布的轨迹轮次错乱**（实时重复渲染 + 刷新后所有轮摊成一块）：根因在引擎侧而非渲染侧 —— `node_run(running)` 帧发在 `round++` 之前、且比 `ModelStep` 的 `ROUND` 帧早一个模型往返，于是同一次执行的节点行与输出行落库成 `round=N-1` / `round=N`。前端与 `assignTraceRounds` 又都以「入口节点名重出现」为轮次边界，而该画布的 `意图识别` 只执行第 1 轮，边界永远探测不到。现由帧自带 `round` 统一口径（详见 `docs/chat-render-flow.md` §12.5 与不变量 15/16）。**存量数据不必回填**：`traceRounds` 按「一次执行（`parent_id || guid`）取组内最大 round」推导，实测在生产库 `default-w-mu72ma431f2e8da` 上逐轮还原出与实时一致的块结构。
