// Agent Loop 画布前端：worker 的 agent loop 是「一对一画布属性」，复用反思图样式与交互，
// 但节点类型多出 judge / branch / validate 三类用于控制流程的判定/分支/闸门节点。
// 路由前缀：/api/ai/workers/:wid/agentloop（singular，无图列表、无 is_default）。
// 复用 app.js 暴露的全局：api / esc / toast / fail / cmField / API_WORKER / selectWorker；
// 画布样式复用 style.css 的 .rf-*（rf-cv-* / rf-cnode / rf-cport / rf-b-*）类。

(function () {
  'use strict';

  // ---------- 状态 ----------
  var _alWorkerId = '';
  var _alLoop = null;       // 当前画布（含 nodes / edges）
  var _alRuns = [];
  var _alPollTimer = null;
  // 复制/粘贴：剪贴板保存选中节点与“内部连线”快照。
  var _alClipboard = null;
  // 异步运行：当前正在运行的 run id（用于实时高亮 + 停止）。
  var _alRunningRunId = null;
  // 当前打开画布的上下文引用（cv/world/side/m 及运行相关闭包函数）。
  // 顶层 alRunLoop/alPollRun 需要调用这些闭包函数来高亮节点/更新状态。
  var _alCtx = null;
  // 最近一次校验结果（在 updateSide 重建侧栏后重新渲染，避免被 innerHTML 覆盖）。
  var _alLastValidation = null;
  // 工具清单缓存（供节点「工具」Tab 的禁用工具 UI 使用）。
  var _alToolsCache = null;
  var _alToolsPromise = null;

  // 画布尺寸常量（与反思图一致）。
  var RF_CV_W = 224, RF_CV_H = 88, RF_CV_PORT_Y = 44, RF_CV_MIN = 0.2, RF_CV_MAX = 2.0, RF_CV_GRID = 20;
  // 压线判定：沿每条连线采样多少个点、卡片四边各内缩多少像素（内缩是为了不让「擦到边角」也告警）。
  var RF_CV_EDGE_SAMPLES = 24, RF_CV_ONEDGE_INSET = 8;

  // ---------- 小工具 ----------
  function alWid() { return (typeof S !== 'undefined' && S && S.worker) ? S.worker.id : _alWorkerId; }
  function alBase() { return API_WORKER + '/' + encodeURIComponent(alWid()) + '/agentloop'; }
  // 画布弹窗内的 reloadCanvas（编辑/新建节点保存后刷新画布；弹窗关闭后引用仍在但无害）。
  var _alCanvasReload = null;

  var AL_STATUS_LABELS = { idle: '空闲', running: '运行中', done: '完成', aborted: '已取消', error: '出错', limit: '超限停止', skipped: '跳过', passed: '已通过' };
  var AL_STATUS_CLASS = { running: 'st-run', done: 'st-ok', error: 'st-err', aborted: 'st-warn', limit: 'st-warn', skipped: 'st-warn', idle: '' };
  function alStatusBadge(s) { var lbl = AL_STATUS_LABELS[s] || s; return '<span class="rf-badge ' + (AL_STATUS_CLASS[s] || '') + '">' + esc(lbl) + '</span>'; }
  function alModeLabel(m) { return m === 'closed' ? '关闭' : '严格'; }
  function alNodeLabel(t) {
    return t === 'start' ? '开始' : t === 'model' ? '模型' : t === 'tools' ? '工具' :
      t === 'judge' ? '判定' : t === 'branch' ? '分支' : t === 'validate' ? '闸门' :
      t === 'intent' ? '意图' :
      t === 'plan' ? '规划' : t === 'summarize' ? '观察摘要' : t === 'compact' ? '上下文压缩' : t === 'repl' ? '代码执行' :
      t === 'e2e' ? 'E2E测试' : t === 'end' ? '结束' : t;
  }
  // 各节点类型的详细功能描述（渲染进节点编辑弹窗，帮助用户理解每个节点在 loop 中的职责）。
  var NODE_DESCRIPTIONS = {
    start: '循环入口。负责建立会话、注入用户消息，不调用任何模型。每个画布必须有且仅有一个 start 节点，作为 agent loop 的执行起点。',
    model: '模型节点。调用 LLM 生成回复，复用 worker 的 agent loop 配置（模型 / 角色 / 系统提示词 / 工具）。只负责生成，不执行工具（工具交给 tools 节点）。除首轮任务外，上游节点「投递」过来的话（规划步骤、失败归因、观察摘要、角色轮次）会在本节点进入模型上下文——若配了「讨论角色」，还会附上「上一位是谁、现在轮到你」。',
    tools: '工具节点。执行模型上一步请求的工具调用，复用 worker 的 agent loop 配置，把执行结果回传给模型节点继续推理，从而形成 model→tools→model 的回环，直到模型不再请求工具。',
    plan: '规划节点（Plan-and-Execute 架构的队列驱动器）。每次被走到时做三件事：① 结账——把上游产出记为「上一步」的结果并推进游标；② 取步——按 mode 决定是否调一次 LLM 产出/修订步骤清单；③ 投递——把「现在该做第几步 + 完整清单」交给下游模型。进度是引擎里的事实（步骤队列 + 游标），不靠模型自己数；下游分支用「步骤(steps)」规则按「还有没有待办」选边。',
    summarize: '观察摘要节点。把上游那份又长又杂的产出（工具大段返回、讨论历史）压成短结论再交给下游模型，防止单次返回撑爆上下文窗口。mode=once 只压本份产出；mode=rolling 把本份产出并入整轮累计摘要（跨轮回环越滚越精炼）。产出本来就不长时零成本透传，不浪费一次调用。',
    compact: '上下文压缩节点。压的是「会话历史」本身而不是节点之间传的那份输出：把已有对话折叠成摘要，让下游模型节点带着更短的上下文继续跑，长任务不会再逐轮膨胀到网关报错。mode=auto 与模型节点每轮前的自动护栏同一判据（超阈值或到间隔才压）；mode=force 无条件压一次；mode=detect 只报当前水位、判据成立也不动手，等于在画布上装个仪表盘。参数留空即继承 worker 全局配置。与观察摘要的分工：summarize 压「一份产出」，compact 压「整段对话」。',
    repl: '代码执行节点（CodeAct 架构）。把上游模型写出的代码投进「同一个常驻内核进程」执行（Node.js / Python，只认 ```js 与 ```python 围栏，HTML/SQL/JSON 等一律按跳过处理），stdout、返回值、异常栈作为观察回喂下游模型；跨轮存活，中间变量与已加载数据留在进程里，只有摘要进上下文。本节点自身不调模型（0 次调用），并把执行成败登记为判定结果，供分支按「judge / 失败次数(count)」回环修复。注意：内核不是安全边界，只用于可信代码。',
    judge: '判定节点。对上一步产出做质量评判，产出 pass/fail、分数 score 与问题清单 issues；本身不调用主模型、只做评估。其结论供 branch 节点按 judge 结果路由（如通过→end，不通过→model 回环）。',
    branch: '分支节点。自身不执行计算，仅按 branch_cond_json 的规则选择一条出边：支持 judge(pass/fail/skip)、score(分数线)、output(包含某串)、intent(意图标签)、toolcalls(有无工具调用)、steps(计划队列还有没有待办)、count(执行/失败/连过/讨论轮次阈值)、always；按出边顺序取首个命中，否则走 default 或首条边。',
    intent: '意图分流节点（Router 架构）。先用一次轻量 LLM 调用把上游产出归类到有限个意图标签之一，再按 branch_cond_json 的 intent 规则把不同意图路由到不同下游流程。标签集就来自本节点「意图分流」Tab 里配置的 intent 规则（分类域即路由域，不出现两处配置漂移）。挂在开始节点后面时只分类用户任务原文（自动剥掉 start 的 [system]/[user] 调试预览，免得长系统提示词把分类带偏）。未识别到标签时走 default 或首条边兜底。',
    validate: '校验闸门。等价于 judge + 通过/不通过语义，供 branch 路由；用于「通过则继续、不通过则拦截回环重做」的场景，比 judge 更强调二值判定。',
    e2e: 'E2E 浏览器自动化测试节点。对上一步产出（代码/页面）进行端到端测试评估，产出 pass/fail 判定与问题清单。其结论供 branch 节点按 e2e 结果路由（如通过→end，失败→model 回环修复）。支持在「能力」Tab 单独配置本节点可见的工具 / 技能 / MCP；默认已勾选浏览器自动化、文件读写、终端命令等 E2E 必备工具。',
    end: '循环出口。把上一节点（通常是模型或工具）的输出作为最终答案并停止 loop 执行。每个画布至少需要一个 end 节点作为终止点。'
  };
  function nodeDesc(t) { return NODE_DESCRIPTIONS[t] || ''; }

  // 节点帮助文档（渲染进节点编辑弹窗「帮助」Tab）。逐项说明：节点功能、接口函数、代码位置、
  // 怎么回灌上游数据、怎么产出数据、怎么组织请求调用下游 LLM。字段与 src/internal/loop/nodes 实现一一对应。
  var NODE_HELP = {
    start: {
      func: 'StartExecutor.Execute(ctx)：循环入口占位节点，不调用任何模型。把「会话创建/复用、任务注入状态、配置加载（模型/模式/工具清单）、上下文初始化」四类准备信息写进本节点 request_json/output，供节点执行明细面板可视化；真正的任务注入与请求拼装由首个 model 节点完成。',
      code: 'src/internal/loop/nodes/start.go → StartExecutor.Execute',
      inject: '不读取任何上游数据（它是第一个被执行的节点，前面没有其它节点）。',
      produce: '不产出任何数据。仅把节点运行记录标记为 done，不写 lastOutput / lastToolCalls / lastJudge。',
      request: '不组织、也不发起任何下游 LLM 请求。'
    },
    model: {
      func: 'ModelExecutor.Execute(ctx)：调一次 LLM 生成回复。先按本节点配置覆盖会话（ApplyNodeOverride），再调用 LS.ModelStep(userText)。',
      code: 'src/internal/loop/nodes/model.go → ModelExecutor.Execute；底层 src/internal/agent/impl/loop_session.go → ModelStep',
      inject: '回灌三处上游数据：① 首节点时把用户任务 task 作为 userText 注入（taskInjected 标记避免重复注入）；② 取走共享状态里的「待投递文本」pendingInject（plan 的当前步骤、judge 的失败归因、repl 的执行观察、summarize 的压缩要点）并拼进 userText——上游只写 lastOutput 的话本节点一个字都看不到；③ 配了讨论角色则再附上 DialogState 的轮次说明。',
      produce: '产出：把模型返回文本写入 lastOutput，把模型请求的工具调用写入 lastToolCalls（供下一节点 tools 使用），并把文本写入 NodeRun.Output。',
      request: '组织请求：模型 / 工具 / 技能 / MCP / 运行参数统一继承 worker 配置（worker.modelConfig / worker.config）；仅当本节点在「角色」Tab 覆写了系统提示词/工作模式时才会注入覆盖。ModelStep 内部调用 buildChatRequest 组装 messages（系统提示 + 会话历史 + userText）、tools、temperature 等，发给下游 LLM。'
    },
    plan: {
      func: 'PlanExecutor.Execute(ctx)：结账 → 取步 → 投递。队列与游标存在 run 级 PlanState 里（跨节点、跨回环存活）。',
      code: 'src/internal/loop/nodes/plan.go → PlanExecutor.Execute / buildSteps / parsePlanSteps；队列 src/internal/loop/nodes/state.go → PlanState',
      inject: '回灌上游数据：读取 lastOutput，若非空且队列里有「进行中」步骤，则把它记为该步结果并推进游标（即上游执行节点刚做完的那一步）；replan 模式额外把已完成步骤及其产出摘要写进重规划 prompt。',
      produce: '产出：renderPlan 文本（现在执行第 N/M 步 + 完整清单）既写入 lastOutput，也通过 Inject 写入 pendingInject——只有后者才真进模型上下文。NodeRun.ResponseJSON 记录 steps/cursor/replans。',
      request: '组织请求：mode=generate/replan 时新建 eval LoopSession（plan-{runId}-{nodeId}，非流式）并 ModelStep(planPrompt) 发一次调用，要求严格输出一行 JSON {"steps":[{title,detail}]}，步骤数受 maxSteps 限制；解析容错（JSON 对象/数组 → 有序列表逐行）。mode=queue 或 auto（已有队列）时 0 次调用，纯取下一步。'
    },
    summarize: {
      func: 'SummarizeExecutor.Execute(ctx)：把上游产出压成短结论；上游产出不长（≤1200 字且非 rolling）时零成本透传。',
      code: 'src/internal/loop/nodes/summarize.go → SummarizeExecutor.Execute / summarizePrompt',
      inject: '回灌上游数据：读取 lastOutput 作为待压缩文本；rolling 模式额外读 DialogState.Digest（本轮已有摘要）做合并重写。',
      produce: '产出：摘要文本替换内容通道（SetLastOutput）并 Inject 给下游模型——原文不再往下传；rolling 模式把新摘要写回 DialogState.Digest 供下一轮回环。摘要失败时回退为「硬截断的原文」，不把整轮判死。',
      request: '组织请求：新建 eval LoopSession（sum-{runId}-{nodeId}，非流式），注入本节点角色/模型覆写，ModelStep(summarizePrompt) 发一次调用；prompt 带长度上限与摘要口径 focus，要求保留事实、数字、路径与失败原因。'
    },
    compact: {
      func: 'CompactExecutor.Execute(ctx)：把本节点 workConfig 里的 mode 与压缩参数交给 LS.CompactContext(mode, overrides)，跑一次「检测 +（可能）压缩」，报告落进 NodeRun.ResponseJSON。',
      code: 'src/internal/loop/nodes/compact.go → CompactExecutor.Execute / compactOverrides；判据与执行 src/internal/agent/impl/context_compact.go → detectCompact / compactPass；会话入口 src/internal/agent/impl/loop_session.go → CompactContext',
      inject: '回灌上游数据：不读 lastOutput（内容通道与它无关）。它读的是会话内存里的消息历史——即下游模型节点下一次调用真正会带上的那批消息，水位按估算 token 计（含推理链）。',
      produce: '产出：压缩成功时整段替换会话历史（只改内存，不动已落库行），并写 NodeRun.Output（一行水位）与 ResponseJSON.report；不改 lastOutput，上游那份输出继续原样往下传，结束节点不会把交付物换成压缩说明。detect 模式零副作用：连「上次压缩轮次」这类记账都不写，自动压缩的节奏与没挂这个节点时一模一样。',
      request: '组织请求：压缩本身要走一次摘要（fullreplace 口径下把中段历史交给 Summarize 生成 [历史摘要]），真实次数由报告 summaryCallCount 带回并计入本节点调用数——没压 0 次，压了 1~2 次（P0-3 摘要验收失败重试一次）。轨迹里的「调LLM」标记据此判定。'
    },
    repl: {
      func: 'ReplExecutor.Execute(ctx)：从上游产出里取代码块 → 常驻内核执行 → 观察回喂。本节点不调模型（0 次调用）。',
      code: 'src/internal/loop/nodes/repl.go → ReplExecutor.Execute / extractCode；内核 src/internal/loop/nodes/kernel.go + kernel_harness.mjs / kernel_harness.py',
      inject: '回灌上游数据：读取 lastOutput，按 ```lang 围栏挑语言（只认 js/python，python 块 → Python 内核）；配 wholeOutputAsCode 时把整段输出当代码。挑不出内核则跳过：上游交付物原样留在 lastOutput（否则结束节点会把交付物换成跳过说明），跳过说明只走 Inject 与判定 SkipReason。',
      produce: '产出：Render 后的观察文本（stdout / 返回值 / 异常栈）写入 lastOutput 并 Inject；同时登记 Judgment{pass=执行是否成功, issues=首行报错}，供分支按 judge / count(attempts) 路由，并写入 ReflectState 供下一轮失败归因。',
      request: '不发起 LLM 调用。内核是「每节点每轮」一个常驻子进程（JSON-line 协议），跨轮回环共享命名空间；单次执行超时即强杀并重启（命名空间丢失）。注意：内核不是安全边界，只用于可信代码。'
    },
    tools: {
      func: 'ToolsExecutor.Execute(ctx)：执行上一 model 节点产出的工具调用。先 ApplyNodeOverride 使工具阶段沿用 worker 配置，再调用 LS.ToolStep(calls)。',
      code: 'src/internal/loop/nodes/tools.go → ToolsExecutor.Execute；底层 src/internal/agent/impl/loop_session.go → ToolStep',
      inject: '回灌上游数据：直接读取上一 model 节点写入的 lastToolCalls（即模型请求的工具调用列表）；若为空则透传上一节点输出、不调用工具。',
      produce: '产出：工具执行结果被落库进会话历史（作为 tool 消息），随后由下一个 model 节点读取并继续推理；本节点把最新 lastOutput 透传下去。',
      request: '组织请求：把 lastToolCalls 作为入参交给 LS.ToolStep，由底层 ToolContext 逐个执行工具并回写结果到 messages。不单独再调一次 LLM——LLM 调用发生在下一个 model 节点。工具 / 技能 / MCP / 运行参数统一继承 worker 配置，节点不再单独配置。'
    },
    judge: {
      func: 'JudgeExecutor.Execute(ctx) → runEval(ctx)：在「独立临时会话」上跑单次模型评估，产出 pass/score/issues。自己不污染主会话上下文。',
      code: 'src/internal/loop/nodes/judge.go → JudgeExecutor.Execute / runEval；判定词构造 judgePrompt(last)',
      inject: '回灌上游数据：读取上一节点写到 lastOutput 的产出文本，作为被评审对象。',
      produce: '产出：解析模型返回的判定词得到 Judgment{pass,score,issues}，应用节点通过阈值 passScore（>0 时分数不达标强行判不通过），写入 lastJudge 与 NodeRun.JudgeJSON；并把 lastOutput 透传。',
      request: '组织请求：新建 eval LoopSession（eval-{runId}-{nodeId}）向该会话 ModelStep(judgePrompt(lastOutput)) 发起一次评估 LLM 调用。模型一律用 worker 现行配置（eval 会话本就带着它构建，节点不再按快照覆盖模型）；系统提示词经 NodeReflectOverride 注入本节点审查提示词（enableReflect 开启时取反思配置，否则取干活提示词）。'
    },
    branch: {
      func: 'BranchExecutor.Execute(ctx)：控制流路由节点，自身不执行计算。把上一节点输出原样透传，真正的选边逻辑由引擎 runGraph 依据 branchCondJSON 完成。',
      code: 'src/internal/loop/nodes/branch.go → BranchExecutor.Execute；路由 src/internal/loop/services/engine.go → filterBranchEdges / matchRule',
      inject: '回灌上游数据：读取 lastOutput、lastJudge、lastToolCalls，以及 run 级状态 PlanState（steps 规则）、ReflectState（count 的失败次数 / 连续通过）、DialogState（讨论轮次）、CountState（节点执行次数）。',
      produce: '产出：不产出新数据，仅把 lastOutput 透传；由引擎据规则从多条出边中选一条作为 nextNode。',
      request: '不组织、也不发起任何下游 LLM 请求（纯控制流）。'
    },
    intent: {
      func: 'IntentExecutor.Execute(ctx)：先在「独立临时会话」上跑一次分类 LLM 调用（不污染主会话上下文），再把命中的意图标签写入 lastJudge.Intent；选边逻辑复用引擎的 filterBranchEdges/matchRule，与 branch 同一套规则引擎。',
      code: 'src/internal/loop/nodes/intent.go → IntentExecutor.Execute / intentPrompt / parseIntent；路由 src/internal/loop/services/engine.go → filterBranchEdges / matchRule(case "intent")',
      inject: '回灌上游数据：读取上一节点写到 lastOutput 的文本作为待分类输入。候选标签集来自本节点 branch_cond_json 里 type=="intent" 规则的 is 值（去重）。',
      produce: '产出：Judgment{intent,pass:true,score:100} 写入 lastJudge 与 NodeRun.JudgeJSON（同时保留模型原始返回 raw）；lastOutput 原样透传给下游各流程——分类结果只用于路由，绝不改写内容通道。',
      request: '组织请求：新建 eval LoopSession（intent-{runId}-{nodeId}，非流式），注入本节点「角色」Tab 的系统提示词作为自定义分类口径，向该会话 ModelStep(intentPrompt) 发起一次调用；prompt 明确列出候选标签并要求严格只输出一行 JSON {"intent":"标签"}。解析容错：精确匹配 → 大小写/空白归一 → 子串兜底；都不中记为未识别（走 default）。未配置任何 intent 规则时不调用 LLM、直接透传（零成本等价直连）。'
    },
    validate: {
      func: 'ValidateExecutor.Execute(ctx) → runEval(ctx)：等价于 judge，但语义强调「通过/不通过」门禁，用于「通过则继续、不通过则拦截回环重做」。',
      code: 'src/internal/loop/nodes/validate.go → ValidateExecutor.Execute；判定复用 judge.go → runEval',
      inject: '回灌上游数据：同 judge，读取上一节点的 lastOutput 作为被校验对象。',
      produce: '产出：同 judge，写入 lastJudge / NodeRun.JudgeJSON，并把 lastOutput 透传；其 pass 结果供 branch 的 judge/fail 规则路由。',
      request: '组织请求：与 judge 完全一致——独立 eval 会话 + ModelStep(judgePrompt(lastOutput)) 发起一次评估 LLM 调用。模型一律用 worker 现行配置，节点不再单独配置审查模型；审查提示词取本节点反思/干活配置（见 judge）。'
    },
    e2e: {
      func: 'E2EExecutor.Execute(ctx)：两阶段、无节点内循环。spec 未落盘 → ask 阶段在主会话上发本节点唯一一次模型调用，把写 spec 的工具调用原样交给画布 [执行工具] 节点；spec 已在盘上 → run 阶段零模型调用，驱动 runner 真跑浏览器并按执行结果判定。另有三道零成本闸门：本轮无产物 / 浏览器运行时不可用 / 迭代达上限，均记 skipped 收尾。',
      code: 'src/internal/loop/nodes/e2e.go → E2EExecutor.Execute / phaseAskSpec / phaseRunSpec / buildE2EJudgment；runner src/internal/loop/e2erun → RunSpec / ProbeEnv',
      inject: '回灌上游数据：读取上一节点写到 lastOutput 的产出文本作为被测对象，本节点全程不回写 lastOutput（测试对象必须恒指上游原文）；上一轮失败归因经 ReflectState / PendingInject 拼进下一轮 ask 提示词（PrevSummary）。',
      produce: '产出：Judgment{pass,skipped,issues} 过 applyPassScore 阈值后写 lastJudge 与 NodeRun.JudgeJSON，并把结论摘要 Inject 给修复回环里的 model；ask 阶段还把写 spec 的工具调用写 lastToolCalls 交给 [执行工具] 节点。',
      request: '组织请求：ask 阶段走主会话 ctx.LS.ModelStep(e2ePrompt)（流式帧归位本节点），注入「角色」Tab 的系统提示词/工作模式与「能力」Tab 勾选的工具 / 技能 / MCP 白名单——模型一律用 worker 现行配置，节点不按快照覆盖；run 阶段不调模型。迭代上限 maxIterations、单条 spec 执行上限 timeoutMs 在「配置」Tab 填。'
    },
    end: {
      func: 'EndExecutor.Execute(ctx)：循环出口节点。把上一节点（通常是 model 或 tools）的输出作为最终答案并停止 loop。',
      code: 'src/internal/loop/nodes/end.go → EndExecutor.Execute',
      inject: '回灌上游数据：读取上一节点写到 lastOutput 的最终文本。',
      produce: '产出：把 lastOutput 作为最终答案写入 NodeRun.Output；引擎在抵达 end 节点后结束整轮 loop。',
      request: '不组织、也不发起任何下游 LLM 请求。'
    }
  };

  // 渲染节点帮助文档（帮助 Tab 内容）。
  function renderNodeHelp(t) {
    var h = NODE_HELP[t] || {};
    function sec(title, body) {
      if (!body) return '';
      return '<div class="al-help-sec"><div class="al-help-sec-title">' + esc(title) + '</div>' +
        '<div class="al-help-sec-body">' + esc(body) + '</div></div>';
    }
    var html = '<div class="al-help-doc">';
    html += '<div class="al-help-desc">' + esc(nodeDesc(t)) + '</div>';
    html += sec('接口函数', h.func);
    html += sec('代码位置', h.code);
    html += sec('怎么回灌数据（读取上游）', h.inject);
    html += sec('怎么产出数据（写入下游）', h.produce);
    html += sec('怎么组织数据请求调用下游 LLM', h.request);
    html += '</div>';
    return html;
  }

  // 把任意 JSON 值美化为可展示文本（jsonx.Object 经服务端序列化后在前端已是普通对象/数组）。
  function alPrettyJSON(v) {
    try {
      if (v === null || v === undefined) return '(空)';
      if (typeof v === 'string') return v;
      if (typeof v === 'object' && Object.keys(v).length === 0) return '(空对象)';
      return JSON.stringify(v, null, 2);
    } catch (e) { return String(v); }
  }

  // 渲染单节点测试结果（测试 Tab）：路径 + 「提交/返回/流入」三组 I/O 追踪。
  function renderTestResult(res) {
    if (!res) return '<div class="al-test-err">无返回数据</div>';
    var html = '';
    if (res.error) {
      html += '<div class="al-test-err">测试错误：' + esc(res.error) + '</div>';
    }
    if (res.path && res.path.length) {
      html += '<div class="al-test-path-title">路径（入口 → 本节点，共 ' + res.path.length + ' 个节点）：</div>';
      html += '<ol class="al-test-path">';
      res.path.forEach(function (p) {
        var cls = p.status === 'error' ? ' al-test-status-err' : '';
        html += '<li><span class="al-test-nodetype">' + esc(p.nodeType || '') + '</span>' +
          ' <span class="al-test-nodeid">' + esc(p.nodeId || '') + '</span>' +
          ' <span class="al-test-status' + cls + '">[' + esc(p.status || '') + ']</span>' +
          (p.errorMsg ? ' <span class="al-test-errtxt">' + esc(p.errorMsg) + '</span>' : '') + '</li>';
      });
      html += '</ol>';
    }
    html += '<div class="al-test-section"><div class="al-test-sec-title">① 提交了什么数据（→ 下游 LLM）</div>' +
      '<pre class="al-test-pre">' + esc(alPrettyJSON(res.submitted)) + '</pre></div>';
    html += '<div class="al-test-section"><div class="al-test-sec-title">② 返回了什么数据（← 下游 LLM）</div>' +
      '<pre class="al-test-pre">' + esc(alPrettyJSON(res.returned)) + '</pre></div>';
    html += '<div class="al-test-section"><div class="al-test-sec-title">③ 流入下个节点的数据</div>' +
      '<pre class="al-test-pre">' + esc(alPrettyJSON(res.flowing)) + '</pre></div>';
    return html;
  }
  // 调色板节点顺序（多出 judge/branch/validate/intent/plan/summarize/compact/repl）。
  var AL_PALETTE = ['start', 'model', 'tools', 'plan', 'summarize', 'compact', 'repl', 'judge', 'branch', 'intent', 'validate', 'e2e', 'end'];

  // E2E 测试节点默认启用的工具白名单（与后端 loop/dao/templates.go E2EDefaultToolNames 保持一致）。
  // 不在名单中的内置工具默认对 E2E 节点不可见；技能 / MCP 默认继承 worker 勾选，节点级可再调整。
  // 脚本化验证循环下，浏览器由外部 runner 统一驱动，模型只写 spec + 修复产出文件，故不含任何 browser_*。
  var AL_E2E_DEFAULT_TOOLS = [
    'read_file', 'write_file', 'list_dir', 'create_files', 'search_replace',
    'run_terminal_cmd'
  ];

  // 工具分组中文映射（与 app.js 的 GROUP_LABELS 保持一致）。
  var TOOL_GROUP_LABELS = {
    core: '核心', file: '文件', search: '搜索', shell: '命令行', plan: '计划',
    worker: '管理', browser: '浏览器', studio: '工作室',
    skill: '技能', mcp: 'MCP'
  };
  function alToolGroupLabel(g) { return TOOL_GROUP_LABELS[g] || g || '未分组'; }
  // 工具分组展示顺序（常用在前，动态扩展如 skill/mcp 紧随其后）。
  var TOOL_GROUP_ORDER = ['core', 'file', 'search', 'shell', 'plan', 'browser', 'worker', 'skill', 'mcp', 'studio', ''];
  function alToolGroupOrder(g) { var idx = TOOL_GROUP_ORDER.indexOf(g || ''); return idx === -1 ? 100 : idx; }
  function alTrimToolDesc(s) {
    if (!s) return '';
    s = s.replace(/\s+/g, ' ').trim();
    if (s.length <= 140) return s;
    return s.slice(0, 137) + '...';
  }

  // 加载全局工具清单（缓存）。
  function alLoadTools() {
    if (_alToolsCache) return Promise.resolve(_alToolsCache);
    if (_alToolsPromise) return _alToolsPromise;
    _alToolsPromise = api('GET', '/api/tools').then(function (d) {
      var list = ((d && d.tools) || []).slice();
      _alToolsCache = list;
      return list;
    }).catch(function (e) {
      _alToolsCache = [];
      return _alToolsCache;
    });
    return _alToolsPromise;
  }

  // ---------- 加载 + 渲染 ----------
  // 入口：从 worker 编辑面板调用，打开该 worker 的 agent loop 画布。
  function openAgentLoopCanvas(wid) {
    _alWorkerId = wid || alWid();
    if (!_alWorkerId) { toast('请先选择或保存 worker', 'warn'); return; }
    return api('GET', alBase()).then(function (loop) {
      _alLoop = loop;
      alRenderCanvasModal();
      return loop;
    }).catch(function (e) { toast((e && e.message) || '加载 agent loop 画布失败', 'err'); });
  }
  // 供 worker 面板按钮调用。
  window.openAgentLoopCanvas = openAgentLoopCanvas;

  // 供聊天响应联动：直接打开某 worker 的 agent loop 画布并定位到指定运行详情。
  // runId 为空则仅打开画布。调用方（chat 响应）拿到 data.agentLoopRunId 后调用本函数即可跳转。
  window.openAgentLoopRun = function (wid, runId) {
    _alWorkerId = wid || alWid();
    if (!_alWorkerId) { toast('请先选择或保存 worker', 'warn'); return Promise.resolve(); }
    return openAgentLoopCanvas(_alWorkerId).then(function () {
      if (runId) { alPollRun(runId); }
      return undefined;
    }).catch(function (e) { toast((e && e.message) || '打开 Agent Loop 画布失败', 'err'); });
  };

  // 切换 worker agentloop 的「默认类型」：清空手绘并重 seeds 对应模板图（不同模板 = 不同 agentloop）。
  // 旧入口：现由画布工具栏「加载默认画布」弹窗统一处理；保留本函数供程序化调用。
  function setAgentLoopType(wid, type) {
    if (!wid) { toast('请先保存 worker', 'warn'); return Promise.resolve(); }
    if (!confirm('切换默认类型会清空当前画布并重载为「' + type + '」对应的默认流程，确定？')) return Promise.resolve();
    return api('POST', alBaseOf(wid) + '/reset', { type: type }).then(function (g) {
      _alLoop = g;
      if (typeof _alCanvasReload === 'function') { _alCanvasReload(); }
      else if (typeof reloadCanvas === 'function') { reloadCanvas(); }
      toast('已切换为「' + type + '」默认流程', 'ok');
      return g;
    }).catch(function (e) { toast((e && e.message) || '切换类型失败', 'err'); });
  }
  window.setAgentLoopType = setAgentLoopType;
  function alBaseOf(wid) { return API_WORKER + '/' + encodeURIComponent(wid) + '/agentloop'; }

  // ---------- 画布弹窗 ----------
