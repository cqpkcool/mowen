# agentloop 节点算法分析与优化评估

> 基于 2026-09 代码现状（`src/internal/loop/nodes/`、`src/internal/loop/services/engine.go`）。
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
| `repl` | 代码执行 | `ReplExecutor`（`repl.go`）+ `KernelState`（`kernel.go`） | CodeAct 的动作空间：从上游产出的 ```js/```python 围栏挑出代码（语言标注决定内核，`wholeOutputAsCode` 可整段当代码），投进**按「节点+run」常驻的内核进程**（Node 走 `vm.createContext`、Python 走 JSON-line harness，均为内嵌脚本）。内核跨轮存活 → 中间变量/已加载数据不重传，只有渲染后的观察（stdout/返回值/异常栈，全部截断）进上下文。产出判定：跑通=`pass`、异常=`fail`+首行错误进 `issues`，并 `Reflect.Record` 计入失败归因。三道 skipped 闸门（上游无代码 / 解释器缺失或起不来 / 内核通信失败）走同一个 `skipWith()` 收尾器：一律记 `skipped` 而非 `fail`——没有可修复对象时回环只能空转（R-16 教训）；**只 `Inject` 说明 + 写 `judge_json`，绝不回写 `lastOutput`**，否则跳过说明会顶掉上游真正交付给用户的东西（详见「CodeAct 跳过路径修复」）；无代码时的说明会点名「收到的代码块语言是什么、内核只认什么」。单次执行 `timeoutMs` 到点强杀并重启内核（显式降级：命名空间丢失，`restarted` 标记上报）；run 结束 `CloseAll()` 回收进程 | 0 | ①**内核执行任意代码，不是安全边界**——只应在可信工作区启用，文档与节点帮助均已注明；②超时即丢命名空间，长任务宜支持「保留变量重启」或快照；③无包管理/无文件产物声明，repl 写文件不会进 `Artifacts` 清单，故 e2e 产物闸门看不到它；④stdout 截断阈值固定，巨量输出宜引导模型二次聚合而非硬切 |
| `judge` | 判定 | `JudgeExecutor.runEval`（`judge.go:20`） | 反思评估：新建独立 eval 会话（`eval-{runId}-{nodeId}`，不污染主会话）→ `NodeReflectOverride` → `ModelStep(judgePrompt(lastOutput))` → `parseJudgment` 解析为 `Judgment{pass,score,issues}`（解析失败默认 fail）→ `applyPassScore` 阈值压分 → 写 `lastJudge`+`JudgeJSON`，透传 `lastOutput` 不覆盖。同时 `Reflect.Record` 把本次结论记进 run 级反思记忆：失败 → 追加归因（保留最近 6 条）+ 该节点 `attempts++` + 连续通过清零，并把「前几轮差在哪」`Inject` 给下一轮生成；通过 → `passStreak++`；`skipped` 两边都不记 | 1 | ①**解析失败默认 fail**（`judgment.go:86`）：模型输出格式抖动即触发回环重生成，撞调用上限的历史事故即源于此类静默误判，宜区分「判定失败」与「判定不可读」（后者可重试或按 default 边路由）；②eval 会话无缓存，自环中每轮重复评估同一文本时结果可能仅受温度抖动影响，产生非确定性回环；③`judgePrompt` 固定模板，无法按任务类型定制评估维度（节点仅有提示词覆盖，无结构化 rubric 配置） |
| `validate` | 校验闸门 | `ValidateExecutor`（`validate.go:13`） | 与 judge 完全相同（内嵌复用 `runEval`，仅 phase 标签不同）；语义上强调二值通过/拦截门禁 | 1 | 与 judge 是「同算法双类型」：前端帮助文案、`loopNodeTypeLabel`、模板 seeds 各维护一份语义描述，漂移风险高。宜明确差异化方向（validate 走确定性规则/单元测试校验，judge 走 LLM 软评估），否则长期看应合并为一个类型 + 配置项 |
| `branch` | 条件分支 | `BranchExecutor`（`branch.go:11`） | 节点体仅透传 `lastOutput`；选边算法在引擎（`engine.go:filterBranchEdges/matchRule`）：按序匹配 `branch_cond_json.rules`（`always`/`judge:pass\|fail\|skip`/`score>=min`/`output 含子串`/`toolcalls:any\|none`/`e2e`/`intent`/`steps:pending\|done`/`count`），命中取第一条；全不中→default 边→首条边。决策落 `response_json` 并发 `EDGE_TAKEN` 事件。`count` 规则形如 `{of:exec\|attempts\|streak\|turns, node, op:lt\|le\|gt\|ge\|eq, max, verdict?}`，`verdict` 是可选前置门（「失败且还没到 3 轮才回炉」） | 0 | ①~~无回环计数/停滞感知规则~~ 已由 `steps`+`count` 解决：进度与轮次成为引擎可查询事实，「第 N 轮走降级边」是收敛语义而非 nodeCap 熔断；②`output 含子串` 规则脆弱（模型措辞变化即误路由），宜支持正则/JSON 字段断言；③规则全不中时静默取首条边，画布配错也照跑，应在 validate.go 静态校验期告警（含「规则 `to` 指向的节点根本没有出边」这类死规则） |
| `intent` | 意图分流 | `IntentExecutor`（`intent.go`） | Router 架构「分类→分派」：候选标签集取自本节点 `branch_cond_json` 中 `type=="intent"` 规则的 `is` 值（分类域即路由域，去重）→ **分类对象先经 `intentSource()` 归一**：上游是 start 节点时，其产出是 `[system] …\n[user] …` 的上下文预览，只取 `[user]` 段参与分类（该段为空或仍是「已注入」占位时回退 `ctx.Task`）——否则分类是在对 worker 的系统提示词归类，`intent-router` 画布会因预览里那句角色设定稳定误路由 → 独立 eval 会话（`intent-{runId}-{nodeId}`，非流式）单次 `ModelStep(intentPrompt)` → `parseIntent`（JSON 取值→忽略大小写精确匹配→子串兜底→都不中记空标签）→ `Judgment{intent,pass:true}` 写 `lastJudge`，`lastOutput` 原样透传不改写内容通道 → 引擎按 intent 规则选边（与 branch 共用 `filterBranchEdges/matchRule`），未命中走 default/首条边，决策发 `EDGE_TAKEN` 并合并进 `response_json`。未配置 intent 规则时 0 次调用直接透传（等价直连） | 1 | ①单选分类、无置信度：误路由只能落 default 兜底，宜支持「低置信→澄清/人工分支」与多标签并行分派；②候选标签仅一个 `is` 字符串，无标签释义/few-shot 样例，近义标签（咨询 vs 报障）易混，宜允许每标签配一句定义（当前只能塞进 `workSystemPrompt`）；③分类模型不可独立配置（`NodeModelOverride` 不覆盖 model），而 Router 通常该用轻量模型分类，宜开节点级模型覆盖；④路由日志未按 run 聚合（各意图占比、误路由率），拿不到调整标签集的依据——正是 Router 文档指出的「误路由需可见 + 最好的意图分布数据集」缺口 |
| `e2e` | E2E 测试 | `E2EExecutor`（`e2e.go:56`） | 五级闸门 + 脚本化验证循环：①无产物闸门→skipped ②浏览器环境探测失败→skipped ③run 级迭代达 `maxIterations`→skipped 强制收敛 ④独立 eval 会话按「产物清单+静态服务 baseURL」组 prompt，模型写确定性 spec 脚本并执行其工具调用（落盘/就地修复）⑤runner 真跑浏览器执行 spec（默认 120s，节点 `workConfig.timeoutMs` 可配；Go 侧 `CommandContext`+`WaitDelay` 到点强杀）→ `buildE2EJudgment` 三态（优先级：spec 结果>模型结论）→ 摘要回灌 `E2EState` 供下轮「针对问题修复」。不变量：不回写 `lastOutput`、清空 `lastToolCalls`（收敛由 verdict 驱动） | 1 | ①**基础设施错误→skipped 且 pass=true 静默放行**（`e2e.go:282` 起）：测试环境坏了画布照样「通过」收尾，skip 应可被 branch 显式路由、且在运行记录上醒目展示；②截图路径等仍硬编码（runner 超时已改为节点可配）；③spec 文件落盘复用同一路径（按 runID），多 e2e 节点自环互相覆盖风险未见隔离；④无多轮质量回归评测（multi-turn 计划 §已知缺口），「模型写 spec→自修复」闭环的收敛率无指标可看 |
| `end` | 结束 | `EndExecutor`（`end.go:10`） | 把 `lastOutput` 作为最终答案透传，`MarkDone`；引擎检测到 end 即正常收尾（status=done） | 0 | 低风险。可注意：护栏 `stopped`/`limit` 收尾时 run 可能未经过 end 节点，答复回退 `lastOutput`（`engine.go:675-677`），语义上「半成品当最终答复」，宜在答复侧附终止原因标注 |

## 8 种 agent 架构 × 默认画布支持现状

对照 `docs/8种ai agent架构.md`。「默认画布」= 在 worker 上切换 `loop_type` 时 `SeedAgentLoopOfType` 播种的图；节点数/边数由 `templates_test.go` 逐条锁定。

| 架构 | 默认画布（loop_type） | 拓扑 | 让它真正跑起来的机制 |
|---|---|---|---|
| ① ReAct | `react`（6 节点 / 6 边） | `start→model→branch{有工具→tools→summarize→model / 无工具→end}` | 文档点名的两个失效模式是「工具大返回撑爆窗口」和「无限调工具」。前者由新 `summarize` 观察摘要节点压缩后再回喂；后者由 `toolcalls` 规则 + 无调用时引擎自动跳过 tools 类出边保证 |
| ② Plan-and-Execute | `plan-execute`（7 节点 / 8 边） | `start→plan→branch{steps:pending→执行步→(tools 回环)→plan / steps:done→汇总→end}` | 新 `plan` 节点持有步骤队列 + 游标（`PlanState`）：每次回环先结账（把上游产出记为该步结果、游标 +1）再取下一步；`mode=auto` 下取步零模型调用。进度分流交给 `steps` 规则，模型不再负责数步子 |
| ③ Reflexion | `reflection`（6 节点 / 7 边） | `start→model→judge→branch{有工具→tools→model / 通过→end / 失败且<3轮→model / 否则→end}` | 新 `ReflectState` 反思记忆：judge 失败的 `issues` 作为「自然语言梯度」经 `Inject` 回灌下一轮生成（此前它只用于选边，用完即弃，等于每轮从零重试）；轮次上限交给 `count:attempts` 规则。出边顺序即语义：回炉边排在结束边之前，且 `toolcalls` 恒先命中（模型写出的调用不因 fail 而蒸发——曾经 30+ 轮空转的根因） |
| ④ Router（意图分流） | `intent-router`（10 节点 / 13 边） | `start→intent{问答→直答→end / 任务→model→branch{有工具→tools→model / 无工具→end} / 代码→写代码→repl→branch{异常且<3次→写代码 / 否则→end}}`，未识别意图落 default→直答 | 分流的不是「同一条链的下一步」，而是**整条 agent 架构**：一次轻量分类决定本次走单步生成、ReAct 工具循环还是 CodeAct，避免「用重型画布跑轻任务」。三条出口各有硬约束（`templates_test.go` 逐条锁）：default 必须指向「直接回答」而非 `end`（否则未识别时 `end` 拿 `lastOutput` 当答案 = 回显 start 的上下文预览）、直答与写代码都要 `{"tools":{"enabled":false}}`、写代码节点与 `codeact` 模板共用同一份 `codeActCoderPrompt`（漂移即红）。代价是每轮多一次分类调用；仍缺的是「独立分类模型 + 置信度/多标签」，见上表该行待优化项 |
| ⑤ Supervisor（编排者-工作者） | 部分：可用 `intent`/`branch` + 多个带独立 `workSystemPrompt` 的 model 节点近似 | 编排节点 → 若干专业节点 → 汇总节点 | 真正的 gap 是「一个节点 = 一个独立子 agent（自带会话与预算）」，当前引擎只有单会话漫游。本轮范围外 |
| ⑥ Peer Multi-Agent | `peer-debate`（6 节点 / 6 边） | `start→提案者→批评者→共识判定→branch{连过≥2→end / 讨论<8轮→提案者 / 否则 default→end}` | `DialogState` 记录「上一位是谁、第几轮」并注入发言提示，破解群体一致性偏差；「达成共识」= 判定节点 `passStreak≥2`（`count:streak`），硬轮次上限 = `count:turns<8`。讨论历史由 `summarize` 的 `mode=rolling` 做滚动摘要 |
| ⑦ Tree Search | **不支持** | — | `runGraph` 是顺序单路径漫游：一个节点只选一条出边、只有一个共享会话，没有「并行展开 k 个候选 → 评估 → 回选最优」的原语。要支持需在引擎层加候选集与回选策略，属结构性改造。本轮范围外 |
| ⑧ CodeAct | `codeact`（5 节点 / 5 边） | `start→写代码→repl(常驻内核)→branch{异常且<3次→写代码 / 否则→end}` | 动作空间从「逐个 JSON 工具调用」换成「一段可编程代码」；`KernelState` 让内核进程按「节点+run」跨轮存活，中间变量不进上下文。代码作者节点 `{"tools":{"enabled":false}}` 关掉工具，防止它退回老路 |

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

**画布层的配套**：`intent-router` 模板把「代码支路」和「直答支路」分开，HTML/文案这类需求从入口就不会被派到内核；`codeact` 模板本身保留，因为它服务的是「确实是可运行程序」的任务。

防回归：`nodes/pipeline_inject_test.go::TestReplSkipOnHTMLFenceNamesSupportedLangs`（说明点名语言 + `lastOutput` 未被覆盖 + 节点产出=说明）、`services/engine_router_canvas_test.go::TestRouterCodeBranchKeepsDeliverableOnSkip`（引擎级：`run.LastOutput == HTML` 且 `JudgeJSON` 含 `"skipped":true`）。变异验证：把 `skipWith` 改回 `SetLastOutput(notice)` 或用 `intent.go` 的原始输入，上述用例立刻红。

## 跨节点共性优化（引擎层）

按优先级排序，前两批对应此前优化方案的第二/三期：

1. ~~**并发状态隔离**~~：已完成。`Engine.workerRuns`（`workerID → 在飞 run 数`，`e.mu` 保护）在 `startRun` 建 run 时 +1、`execute` 收口时 -1，`finalizeRun` 只在计数归零时把 `worker_agentloop.status` 收回 `idle`。此前同 worker 并发两 run（对话 inbox 的 `(worker,session)` 单飞只管同一会话，手动「运行画布」与任务派发各开各的 run）时，先完成者会把仍在运行的画布展示态覆盖成 idle。
2. ~~**skip 三态贯通**~~：已完成。`judge`/`e2e`/`count` 规则均支持 `verdict:skip` 显式分流，前端判定下拉含「不适用（skip）」，`ReflectState.Record` 对 skipped 两边不记（既不计失败也不计共识）——回归防线见 `engine_matchrule_internal_test.go` 与 `engine_steps_count_internal_test.go`。
3. **节点声明式超时/重试**：`LoopNode` 增加 `TimeoutMs/RetryPolicy`，`executeNode` 外包 `context.WithTimeout` + 指数退避（仅对可重试错误：429/超时/5xx），消除 model 挂死与瞬时错误整轮判死。
4. **类型扩展收敛**：新增节点需改 Factory、`loopNodeTypeLabel` switch、`runGraph` type switch、前端 `AL_PALETTE`/`NODE_DESCRIPTIONS`/`NODE_HELP`/`alNodeLabel`/`nodePowerInfo`/`NODE_TYPE_LABEL` 共 8+ 处。本轮加 `plan/summarize/repl` 三种节点实地复现了这种漂移（前端漏一处就是调色板有节点但轨迹不显示），宜让 `NodeExecutor` 接口自带 `Label()/Description()/Routes()`，引擎按接口路由，前端枚举改接口下发。**已先行补上检测侧**：`src/internal/web/static_contract_test.go` 以 Go 源码（`LoopNode*` 常量、`matchRule` 的 case 集）为权威，逐一对齐内嵌 JS 的 6 处枚举，漏一处即测试红——把「点了才静默出错」提前到编译期。接口化重构本身仍未做。
5. ~~**护栏阈值配置化**~~：已完成，见下节「24 小时长任务默认参数」。
6. ~~**判定预算告知**~~：已完成。`budgetNotice()`（`engine.go`，紧跟 `mustAbort`）在模型调用用量达 **75% / 90%** 两档时，经 `runState.inject()` 走 `PendingInject` 通道把「已用 X/Y、剩 Z，请开始收尾 / 立即给出可交付答复」送进下一次 `ModelStep`；档位只进不退、每档整轮只发一次（`budgetTier` 由 `runGraph` 持有），`callLimit=0`（不限调用）时恒静默。注入点选在 `node.Type == model` 分支内，确保只在这一步真要调模型前挂话。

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

**运维注意**：`model_configs.timeout_ms` / `global_default_model.timeout_ms` 的列默认值已改 600000，但**已建库的存量行仍是 120000**（不做数据迁移，避免覆盖用户显式设置）——老库需在「模型配置」界面把超时抬到 600s。

**覆盖层级**：节点 `workConfig` > worker `config` > 全局默认。`ai.loop.maxNodeExecs` 已进 `fields` schema，故自动出现在 AI 管理页、worker「运行参数」面板和节点「参数」Tab 三处；e2e 的 `timeoutMs`、`maxIterations` 仍为节点级 API 字段（画布 UI 未暴露）。

防回归：`src/internal/config/loop_limit_test.go` 锁住「默认值必须是可解析字面量且落在 UI 量程内」+ 长任务量级断言；`engine_nodecap_internal_test.go`/`engine_nodecap_test.go` 锁住推导公式与「无模型死循环必须被熔断」；`e2erun_timeout_test.go` 锁住卡死 runner 会被强杀。

## 可靠度分层：哪些路径是「实测过」的

`src/internal/loop/**` 现有 112 个顶层测试（`dao` 6、`e2erun` 6、`nodes` 55、`services` 45；`t.Run` 子用例另计）。但「有测试」不等量「实测过」，按可靠度分层如下：

| 层 | 状态 | 说明 |
|---|---|---|
| 纯函数（规则匹配、预算分档、代码挑选、异常摘要） | 高 | 穷举边界，变异可复现失败 |
| 节点级通路（`Inject` → `ModelStep` 的 userText） | 高 | `pipeline_inject_test.go` + `peer_dialog_test.go`，覆盖 plan/judge/summarize/repl/角色轮转 5 个来源 |
| CodeAct 常驻内核（真起 node/python 进程） | 高（新增） | `kernel_exec_test.go`：跨请求变量存活、stdout/异常回喂、沙箱无 `require`、vm 级超时掐断后可继续用、进程死亡→重启→命名空间丢失、Go 侧到期强杀、`CloseAll` 清进程与临时目录 |
| 引擎 + 真内核整画布 | 高（新增） | `services/engine_codeact_kernel_test.go`：`runGraph` 驱动 codeact 画布，第 1 轮代码先定义 `seed` 再报错、第 2 轮只用 `seed`——只有内核真跨轮存活才会收敛（把 `Acquire` 的复用条件改坏，回环立刻变成 3 轮不收敛） |
| 引擎漫游（选边/熔断/收尾） | 中高 | 用受控 `LoopSession` 桩驱动真 `runGraph`，含标准画布与预算告知两条端到端 |
| 意图分流整画布（架构 ④） | 高（新增） | `services/engine_router_canvas_test.go`：播种真的 `intent-router` 模板（断言 10 个节点名齐全）后驱动引擎，逐字比对四类输入的路径——问答/任务/代码/未识别；另含「HTML 产物走代码支路时最终答案仍是 HTML」与「skip 说明确实到达模型」两条 |
| 真实 LLM 端到端跑某种模板 | **零覆盖** | 本机无任何 provider 密钥（`/api/ai/config` 只有 schema），所以「架构 1/2/3/6/8 在真模型下表现如何」从未被执行过，只能靠上面的通路断言推断 |
| 前端画布 | 手工 | 无 JS 单测；类型漂移由 `web/static_contract_test.go` 在 Go 侧兜底 |

本轮补测顺带挖出并修掉三个此前无人发现的缺陷（都属「代码写了但从没跑过」这一类）：

1. **Windows 上 Python 内核永远起不来**：`firstLookPath("python3","python")` 会命中「应用执行别名」占位程序（LookPath 成功、进程一启动就退 9009）。现 `firstWorkingInterpreter()` 逐个 `--version` 探活、只缓存可用者（`kernel.go`）。
2. **对已关闭内核提交会 nil panic**：`closeLocked()` 把 `stdin` 置 nil，而 `Exec()` 直接 `k.stdin.Write` → run 收尾与在途节点撞上时整进程崩。现先行判 `dead || stdin == nil` 回错误。
3. **stderr 线索被读空两次**：`内核已退出: %s` 里那次 `Drain()` 已被前一个返回值消费掉，错误消息永远不带故障线索。现取一次存变量。

以及一个回喂质量问题：`repl` 失败时 `Issues[0]` 取的是异常栈**首行**（Node 是 `repl.js:1` 位置头、Python 是 `Traceback (most recent call last):`），模型拿到等于没拿到。新增 `errorSummary()` 优先挑 `XxxError: 说明` 那一行。

## 已知问题溯源

- `docs/reflection-graph-canvas-design.md`（R-14/R-18 线）：hello 任务被迫消耗 E2E 调用 → 已由产物闸门解决（`e2e.go:59-76`）。
- `docs/agentloop-compaction-analysis.md` §G8-G12：压缩层 O(n²)、无条件压缩、无闭环检测——属 agent 上下文压缩，非 loop 节点本体，另行处理。
- `docs/multi-turn-context-optimization-plan.md` §91-97：终止预算不告知模型、e2e 仅前端向——与上表 ③⑥ 呼应。
- `src/internal/bg/impl` 的 `TestRunningTasksNotReaped` 在本机恒失败：已在 HEAD `b0b932c` 的干净工作树复现同一失败，属 Windows 环境相关的既有问题，与本批长任务参数改动无关（未排查根因）。
- `agentloop_runs` 列表接口 `GET /api/ai/workers/:wid/agentloop/runs` 恒 500（`列出运行失败`）：`sqlite.go:301` 的 `ListByWorker` SELECT 漏了 `task_id`，而 `scanLoopRun`（`sqlite.go:389`）扫 12 列 → `sql: expected 11 destination arguments in Scan, not 12`。是 `b1a39a3` 加 `task_id` 列时只补了 `FindByID`/`ListByTaskID` 两处的遗漏，任何有 run 记录的 worker 打开轨迹都会踩到。已补齐该列，并由 `dao/run_bytask_test.go:TestLoopRunDao_ListByWorker` 锁住「SELECT 列 ↔ scan 目标」成对（把列删掉即复现原错误）。
