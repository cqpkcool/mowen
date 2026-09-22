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
      func: 'StartExecutor.Execute(ctx)：循环入口占位节点，不调用任何模型。仅打印 MarkDone("") 即结束，把控制权交还给画布引擎去执行后续节点。',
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
      request: '组织请求：新建 eval LoopSession（eval-{runId}-{nodeId}）向该会话 ModelStep(judgePrompt(lastOutput)) 发起一次评估 LLM 调用。判定阶段统一使用 worker 的模型与提示词（节点不再单独配置审查模型）；worker 基线含反思提示词 / 模型时一并随 NodeReflectOverride 注入。'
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
      request: '组织请求：与 judge 完全一致——独立 eval 会话 + ModelStep(judgePrompt(lastOutput)) 发起一次评估 LLM 调用，判定阶段统一使用 worker 模型，节点不再单独配置审查模型。'
    },
    e2e: {
      func: 'E2EExecutor.Execute(ctx) → runEval(ctx)：在独立 eval 会话上跑单次浏览器自动化 E2E 评估，产出 pass/fail、score、issues。',
      code: 'src/internal/loop/nodes/e2e.go → E2EExecutor.Execute / e2ePrompt',
      inject: '回灌上游数据：读取上一节点写到 lastOutput 的产出文本（代码/页面/测试计划），作为被评估对象。',
      produce: '产出：解析模型返回的判定词得到 Judgment{pass,score,issues}，应用 PassScore 阈值，写入 lastJudge 与 NodeRun.JudgeJSON；并把 lastOutput 透传供下游 branch 按 e2e 规则路由。',
      request: '组织请求：新建 eval LoopSession（eval-{runId}-{nodeId}），注入本节点在「角色」Tab 覆写的系统提示词/工作模式，以及在「能力」Tab 勾选的工具 / 技能 / MCP 白名单，向该会话 ModelStep(e2ePrompt(lastOutput)) 发起一次评估 LLM 调用。能力配置默认仅暴露浏览器自动化、文件读写、终端命令等 E2E 必备工具。'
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
  function alRenderCanvasModal() {
    var loop = _alLoop;
    var m = alMakeModal('Worker Agent Loop 画布' + (loop.workerName ? '：' + loop.workerName : ''), '', '');
    m.overlay.classList.add('rf-canvas-modal');

    var footEl = m.overlay.querySelector('.modal-foot');
    if (footEl && footEl.parentNode) footEl.parentNode.removeChild(footEl);

    var cv = {
      g: loop, scale: 1, tx: 20, ty: 20, mode: 'pan',
      selNodes: {}, selEdges: {}, drag: null, pan: null, edge: null, marquee: null
    };
    // 本轮压线判定结果：节点 id → 被压住的连线名（侧栏「选中」区读它，渲染处也读它）。
    var _cvOnEdge = {};

    // 调色板图标（PowerDesigner 风格：形状即语义）。
    function palItem(type, svg) {
      return '<div class="rf-cv-pal-item rf-' + type + '" draggable="true" data-nodetype="' + type + '" title="' + alNodeLabel(type) + '（拖到画布建节点）">' + svg + '</div>';
    }
    var icoCapsule = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="7" width="18" height="10" rx="5" fill="none" stroke="currentColor" stroke-width="2"/><path d="M9 12h6" stroke="currentColor" stroke-width="2" stroke-linecap="round"/></svg>';
    var icoEllipse = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><ellipse cx="12" cy="12" rx="10" ry="7" fill="none" stroke="currentColor" stroke-width="2"/></svg>';
    var icoRRect = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="5" width="18" height="14" rx="4" fill="none" stroke="currentColor" stroke-width="2"/></svg>';
    var icoRect = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="5" width="18" height="14" fill="none" stroke="currentColor" stroke-width="2"/></svg>';
    var icoHex = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><polygon points="8,4 16,4 21,12 16,20 8,20 3,12" fill="none" stroke="currentColor" stroke-width="2" stroke-linejoin="round"/></svg>';
    var icoDiamond = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M12 3 L21 12 L12 21 L3 12 Z" fill="none" stroke="currentColor" stroke-width="2" stroke-linejoin="round"/></svg>';
    var icoParallelogram = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><polygon points="6,6 20,6 17,18 3,18" fill="none" stroke="currentColor" stroke-width="2" stroke-linejoin="round"/></svg>';
    var icoBrowser = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="4" width="18" height="14" rx="2" fill="none" stroke="currentColor" stroke-width="2"/><line x1="3" y1="9" x2="21" y2="9" stroke="currentColor" stroke-width="2"/><circle cx="7" cy="6.5" r="1" fill="currentColor"/><circle cx="10.5" cy="6.5" r="1" fill="currentColor"/></svg>';
    // 意图分流：一个入口扇出到多条分支（Router 架构的「分类 → 分派」）。
    var icoRouter = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><circle cx="5" cy="12" r="2.4" fill="none" stroke="currentColor" stroke-width="2"/><path d="M7.6 12 L15 5.5 M7.6 12 L15 12 M7.6 12 L15 18.5" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"/><path d="M18.5 5.5 h2.5 M18.5 12 h2.5 M18.5 18.5 h2.5" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"/></svg>';
    // 规划：一列带勾选项的步骤清单（Plan-and-Execute 的队列）。
    var icoChecklist = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M3 6l1.6 1.8L8 4.4M3 12l1.6 1.8L8 10.4M3 18l1.6 1.8L8 16.4" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/><path d="M11 6h10M11 12h10M11 18h7" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"/></svg>';
    // 观察摘要：整页长文压成几行要点。
    var icoCompress = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M4 6h5M4 6V11M20 6h-5M20 6V11M12 2v4M9.5 4.5 12 2l2.5 2.5" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/><path d="M6 16h12M8 20h8" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"/></svg>';
    // 代码执行：终端提示符 + 光标块（CodeAct 常驻内核）。
    var icoTerminal = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><rect x="3" y="4" width="18" height="16" rx="2" fill="none" stroke="currentColor" stroke-width="2"/><path d="M7 10l3 2.4L7 15M12.5 15.5h4.5" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"/></svg>';
    // 上下文压缩：整段对话经漏斗收窄（压的是历史，不是那份产出）。
    var icoFunnel = '<svg class="rf-pal-ico" viewBox="0 0 24 24" aria-hidden="true"><path d="M3 4h18l-7 8.4V21l-4-2.4v-6.2z" fill="none" stroke="currentColor" stroke-width="2" stroke-linejoin="round"/></svg>';

    // 画布节点形状（PowerDesigner 风格，viewBox 0 0 220 90，与节点包围盒一致）。
    // 端点（端口）统一在 y=45 的左右极值，连线计算 nodeIn/nodeOut 无需改动。
    function alShapeSVG(type) {
      switch (type) {
        case 'start':    return '<rect x="6" y="12" width="208" height="66" rx="33" ry="33"/>';
        case 'end':      return '<ellipse cx="110" cy="45" rx="96" ry="33"/>';
        case 'model':    return '<rect x="6" y="12" width="208" height="66" rx="12" ry="12"/>';
        case 'tools':    return '<rect x="6" y="12" width="208" height="66"/>';
        case 'judge':    return '<polygon points="40,12 180,12 214,45 180,78 40,78 6,45"/>';
        case 'branch':   return '<polygon points="110,8 214,45 110,82 6,45"/>';
        case 'validate': return '<polygon points="34,12 214,12 186,78 6,78"/>';
        case 'e2e':      return '<rect x="6" y="12" width="208" height="66" rx="12" ry="12"/><rect x="14" y="20" width="192" height="50" rx="8" ry="8" fill="none" stroke="currentColor" stroke-width="1" stroke-dasharray="4,3"/>';
        default:         return '<rect x="6" y="12" width="208" height="66" rx="12" ry="12"/>';
      }
    }

    // 规划节点 mode 的中文说明（与后端 nodes/plan.go planWorkConfig.Mode 取值一致）。
    function alPlanModeLabel(mode) {
      var m = (mode || '').trim();
      if (m === 'generate') return '仅生成清单';
      if (m === 'queue') return '只取下一步(0调用)';
      if (m === 'replan') return '每轮重规划';
      return '自动(先规划后取步)';
    }

    // 上下文压缩节点 mode 的中文说明（与后端 nodes/compact.go compactWorkConfig.Mode 取值一致）。
    function alCompactModeLabel(mode) {
      var m = (mode || '').trim();
      if (m === 'force') return '强制压一次';
      if (m === 'detect') return '只检测不动手';
      return '自动（到点才压）';
    }

    // 意图分流节点的候选标签（= branch_cond_json.rules 里 type=="intent" 的 is 值，去重）。
    // 与后端 nodes/intent.go → intentLabels 同口径：分类域即路由域。
    function alIntentLabels(n) {
      var bc = alSafeObj(n && n.branchCond);
      var rules = Array.isArray(bc.rules) ? bc.rules : [];
      var out = [], seen = {};
      rules.forEach(function (r) {
        if (r.type !== 'intent') return;
        var lbl = (r.is || '').trim();
        if (!lbl || seen[lbl]) return;
        seen[lbl] = 1; out.push(lbl);
      });
      return out;
    }

    // 计算分支/意图分流节点出边上的标签文案（把分支规则/默认走向直接显示在连线上）。
    function alBranchEdgeLabel(edge, fromNode, toNode) {
      if (fromNode.type !== 'branch' && fromNode.type !== 'intent') return '';
      var bc = alSafeObj(fromNode.branchCond);
      var rules = Array.isArray(bc.rules) ? bc.rules : [];
      var matched = [];
      rules.forEach(function (r) {
        if (r.to === edge.toNode) matched.push(alRuleShortLabel(r));
      });
      if (bc.default === edge.toNode) matched.push('默认');
      if (matched.length) return matched.join(' / ');
      // 没有任何规则匹配时，退而显示目标节点名称。
      var fallback = alNodeLabel(toNode.type) || '';
      if (toNode.taskDesc) fallback += '·' + toNode.taskDesc;
      return fallback;
    }

    var sideToggleIco = '<svg width="14" height="14" viewBox="0 0 16 16" aria-hidden="true">'
      + '<rect x="1.5" y="2.5" width="13" height="11" rx="1.5" fill="none" stroke="currentColor" stroke-width="1.4"/>'
      + '<line x1="10" y1="2.5" x2="10" y2="13.5" stroke="currentColor" stroke-width="1.4"/></svg>';
    m.body.innerHTML = ''
      + '<div class="rf-cv-toolbar">'
      + '<button class="btn tiny" data-cv="zoom-out">−</button>'
      + '<span class="rf-cv-zoom" data-cv="zoomlabel">100%</span>'
      + '<button class="btn tiny" data-cv="zoom-in">＋</button>'
      + '<button class="btn tiny ghost" data-cv="reset">重置视图</button>'
      + '<button class="btn tiny ghost" data-cv="auto-layout" title="自动布局（拓扑分层）">自动布局</button>'
      + '<button class="btn tiny ghost" data-cv="validate" title="校验画布结构是否可运行">校验</button>'
      // 操作按钮：按用户要求放到「重置视图」后面；运行在最后。
      // 运行中要隐藏的那几个用 data-lockhide 标记，由 applyRunLock 切换（不能在此处求值一次）。
      + '<button class="btn tiny danger ghost" data-lockhide data-cv="del">删除选中</button>'
      + '<button class="btn tiny ghost" data-lockhide data-cv="undo" title="撤销（Ctrl+Z）">撤销</button>'
      + '<button class="btn tiny ghost" data-lockhide data-cv="redo" title="重做（Ctrl+Y）">重做</button>'
      + '<button class="btn tiny ghost" data-lockhide data-cv="load-default" title="加载默认画布模板">加载默认画布</button>'
      + '<button class="btn tiny ' + (cv.g.mode === 'closed' ? 'ghost' : 'primary') + '" data-cv="run">运行</button>'
      // 运行态指示（异步运行期间显示 + 停止按钮）。
      + '<span class="rf-run-status" data-cv="run-status" style="display:none">'
      + '<span class="rf-spin"></span><span data-cv="run-status-text">运行中…</span>'
      + '<button class="btn tiny danger ghost" data-cv="stop" title="停止当前运行">停止</button></span>'
      + '<span class="rf-sep"></span>'
      + '<button class="btn tiny ' + (cv.mode === 'pan' ? 'primary' : 'ghost') + '" data-cv="mode-pan">平移</button>'
      + '<button class="btn tiny ' + (cv.mode === 'select' ? 'primary' : 'ghost') + '" data-cv="mode-select">框选</button>'
      + '<button class="btn tiny ghost rf-side-toggle" data-cv="side-toggle" title="显示/隐藏信息栏" aria-label="显示/隐藏信息栏">' + sideToggleIco + '</button>'
      + '</div>'
      + '<div class="rf-cv-readonly" data-cv="readonly">⚠ 运行中：只读，结构不可编辑（可平移 / 缩放 / 查看）</div>'
      + '<div class="rf-cv-body" data-cv="pane-canvas">'
      + '  <div class="rf-cv-palette">'
      + palItem('start', icoCapsule) + palItem('model', icoRRect) + palItem('tools', icoRect)
      + palItem('plan', icoChecklist) + palItem('summarize', icoCompress) + palItem('compact', icoFunnel) + palItem('repl', icoTerminal)
      + palItem('judge', icoHex) + palItem('branch', icoDiamond) + palItem('intent', icoRouter) + palItem('validate', icoParallelogram)
      + palItem('e2e', icoBrowser) + palItem('end', icoEllipse)
      + '  </div>'
      + '  <div class="rf-cv-viewport" data-cv="viewport">'
      + '    <div class="rf-cv-world" data-cv="world">'
      + '      <svg class="rf-cv-edges-hit" data-cv="edges-hit" width="8000" height="8000"></svg>'
      + '      <svg class="rf-cv-edges" data-cv="edges" width="8000" height="8000"></svg>'
      + '    </div>'
      + '    <div class="rf-cv-marquee" data-cv="marquee" style="display:none"></div>'
      + '    <div class="rf-cv-grid" data-cv="grid">缩放 100%</div>'
      + '  </div>'
      + '  <div class="rf-cv-side" data-cv="side"></div>'
      + '</div>';

    var viewport = m.body.querySelector('[data-cv="viewport"]');
    var world = m.body.querySelector('[data-cv="world"]');
    var svgHit = m.body.querySelector('[data-cv="edges-hit"]');
    var svg = m.body.querySelector('[data-cv="edges"]');
    var marqueeEl = m.body.querySelector('[data-cv="marquee"]');
    var side = m.body.querySelector('[data-cv="side"]');

    // 运行态必须实时读，不能在渲染时求值一次：run 由聊天在后台起停，弹窗可能开着不动，
    // 快照会让「只读锁」永远停在开窗那一刻（停完仍锁 / 跑着却能改结构）。
    function isRunning() { return !!(cv.g && cv.g.status === 'running'); }
    function applyRunLock() {
      var r = isRunning();
      m.body.querySelectorAll('[data-lockhide]').forEach(function (el) { el.style.display = r ? 'none' : ''; });
      var ro = m.body.querySelector('[data-cv="readonly"]');
      if (ro) ro.style.display = r ? '' : 'none';
    }
    applyRunLock();

    function findNodeIn(nid) { var ns = cv.g.nodes || []; for (var i = 0; i < ns.length; i++) if (ns[i].id === nid) return ns[i]; return null; }
    function nodeNameIn(nid) { var n = findNodeIn(nid); if (!n) return nid; return alNodeLabel(n.type) + (n.taskDesc ? '·' + n.taskDesc : ''); }
    function nodeOut(n) { return { x: n.posX + RF_CV_W, y: n.posY + RF_CV_PORT_Y }; }
    function nodeIn(n) { return { x: n.posX, y: n.posY + RF_CV_PORT_Y }; }
    function edgeCtrl(x1, y1, x2, y2, bow) {
      var dx = Math.max(40, Math.abs(x2 - x1) / 2);
      bow = bow || 0;
      var nx = 0, ny = 0;
      if (bow) {
        // 法向错开：同一对节点的双向边用同值 bow 即分居直线两侧成透镜形
        //（反向边的方向向量取反，非法向取反，故同值反而异侧；异值会落回同侧重叠）。
        var bl = Math.sqrt((x2 - x1) * (x2 - x1) + (y2 - y1) * (y2 - y1)) || 1;
        nx = -(y2 - y1) / bl * bow; ny = (x2 - x1) / bl * bow;
      }
      return { c1x: x1 + dx + nx, c1y: y1 + ny, c2x: x2 - dx + nx, c2y: y2 + ny };
    }
    function edgePath(x1, y1, x2, y2, bow) {
      var c = edgeCtrl(x1, y1, x2, y2, bow);
      return 'M' + x1 + ',' + y1 + ' C' + c.c1x + ',' + c.c1y + ' ' + c.c2x + ',' + c.c2y + ' ' + x2 + ',' + y2;
    }
    // 沿同一条三次贝塞尔等距采样。与绘制共用 edgeCtrl —— 否则「判压线」用的是另一套线形，
    // 曲率大的边上会出现告警与实际穿模不一致。
    function edgeSamples(x1, y1, x2, y2, bow, n) {
      var c = edgeCtrl(x1, y1, x2, y2, bow), pts = [];
      for (var i = 0; i <= n; i++) {
        var t = i / n, u = 1 - t;
        var w0 = u * u * u, w1 = 3 * u * u * t, w2 = 3 * u * t * t, w3 = t * t * t;
        pts.push(w0 * x1 + w1 * c.c1x + w2 * c.c2x + w3 * x2,
                 w0 * y1 + w1 * c.c1y + w2 * c.c2y + w3 * y2);
      }
      return pts;
    }
    // 卡片压在「与它无关」的连线上时，那条线正好从卡片的左/右端口之间穿过去
    //（连线画在节点上方：.rf-cv-edges z-index 5 > .rf-cnode z-index 3），于是看起来像这个节点
    // 被串进了那条流程 —— 不是遮挡问题，是**连线关系被读错**。描边点出来，侧栏再点名是哪条边。
    function markEdgeOverlaps(geo) {
      var hits = {};
      (cv.g.nodes || []).forEach(function (n) {
        var x0 = n.posX + RF_CV_ONEDGE_INSET, y0 = n.posY + RF_CV_ONEDGE_INSET;
        var x1 = n.posX + RF_CV_W - RF_CV_ONEDGE_INSET, y1 = n.posY + RF_CV_H - RF_CV_ONEDGE_INSET;
        var names = [];
        for (var i = 0; i < geo.length; i++) {
          var g = geo[i];
          if (g.from === n.id || g.to === n.id) continue; // 边自己的两端永远不算压线
          for (var k = 0; k < g.pts.length; k += 2) {
            if (g.pts[k] > x0 && g.pts[k] < x1 && g.pts[k + 1] > y0 && g.pts[k + 1] < y1) {
              names.push(g.label); break;
            }
          }
        }
        var el = world.querySelector('.rf-cnode[data-nid="' + n.id + '"]');
        if (el) {
          if (names.length) {
            el.classList.add('rf-onedge');
            el.setAttribute('data-onedge', names.join(' / '));
            el.setAttribute('title', '此节点压在连线「' + names.join(' / ') + '」上：线在节点之上，不代表相连');
          } else {
            el.classList.remove('rf-onedge');
            el.removeAttribute('data-onedge');
            el.removeAttribute('title');
          }
        }
        if (names.length) hits[n.id] = names;
      });
      _cvOnEdge = hits;
      return hits;
    }
    function snap(v) { return Math.round(v / RF_CV_GRID) * RF_CV_GRID; }

    function applyTransform() {
      world.style.transform = 'translate(' + cv.tx + 'px,' + cv.ty + 'px) scale(' + cv.scale + ')';
      var pct = Math.round(cv.scale * 100);
      var z = m.body.querySelector('[data-cv="zoomlabel"]'); if (z) z.textContent = pct + '%';
      var grid = m.body.querySelector('[data-cv="grid"]'); if (grid) grid.textContent = '缩放 ' + pct + '%';
    }
    function screenToWorldX(cx) { var r = viewport.getBoundingClientRect(); return (cx - r.left - cv.tx) / cv.scale; }
    function screenToWorldY(cy) { var r = viewport.getBoundingClientRect(); return (cy - r.top - cv.ty) / cv.scale; }

    function renderEdges() {
      // 双 SVG 分层：hit SVG（z-index:1）在节点下方，负责连线命中；
      // visible SVG（z-index:5）在节点上方，负责可见连线/箭头/标签。
      while (svgHit.firstChild) svgHit.removeChild(svgHit.firstChild);
      while (svg.firstChild) svg.removeChild(svg.firstChild);
      var geo = [];
      // 双向边预检：同一对节点同时存在 A→B 与 B→A（如执行工具↔汇总输出回环）时，
      // 两条线用同值 bow 错开成透镜形，避免完全重叠与箭头互撞。
      var pairDirs = {};
      (cv.g.edges || []).forEach(function (e) {
        var k = e.fromNode < e.toNode ? e.fromNode + '' + e.toNode : e.toNode + '' + e.fromNode;
        var d = pairDirs[k] || (pairDirs[k] = {});
        d[e.fromNode + '>' + e.toNode] = true;
      });
      (cv.g.edges || []).forEach(function (e) {
        var a = findNodeIn(e.fromNode), b = findNodeIn(e.toNode);
        if (!a || !b) return;
        var pk = e.fromNode < e.toNode ? e.fromNode + '' + e.toNode : e.toNode + '' + e.fromNode;
        var bow = Object.keys(pairDirs[pk] || {}).length > 1 ? 30 : 0;
        var p1 = nodeOut(a), p2 = nodeIn(b);
        var dx = p2.x - p1.x, dy = p2.y - p1.y;
        var len = Math.sqrt(dx * dx + dy * dy) || 1;
        var ux = dx / len, uy = dy / len;
        // 终点退让：线条停在节点边缘前 18px，留出一段开放空间画显式箭头。
        var ex = p2.x - ux * 18, ey = p2.y - uy * 18;
        var d = edgePath(p1.x, p1.y, ex, ey, bow);
        geo.push({ from: e.fromNode, to: e.toNode, label: nodeNameIn(e.fromNode) + '→' + nodeNameIn(e.toNode),
                   pts: edgeSamples(p1.x, p1.y, ex, ey, bow, RF_CV_EDGE_SAMPLES) });
        var grpCls = 'rf-cv-edge-group' + (cv.selEdges[e.id] ? ' rf-sel' : '');
        if (a.type === 'branch' || a.type === 'intent') grpCls += ' rf-branch';

        // 命中层（在节点下方）
        var groupHit = document.createElementNS('http://www.w3.org/2000/svg', 'g');
        groupHit.setAttribute('class', grpCls);
        groupHit.setAttribute('data-eid', e.id);
        svgHit.appendChild(groupHit);
        var hit = document.createElementNS('http://www.w3.org/2000/svg', 'path');
        hit.setAttribute('d', d);
        hit.setAttribute('class', 'rf-cv-edge-hit');
        hit.setAttribute('data-eid', e.id);
        groupHit.appendChild(hit);

        // 可见层（在节点上方）
        var group = document.createElementNS('http://www.w3.org/2000/svg', 'g');
        group.setAttribute('class', grpCls);
        group.setAttribute('data-eid', e.id);
        svg.appendChild(group);
        var p = document.createElementNS('http://www.w3.org/2000/svg', 'path');
        p.setAttribute('d', d);
        p.setAttribute('class', 'rf-cv-edge');
        p.setAttribute('data-eid', e.id);
        group.appendChild(p);
        // 显式三角箭头：尖端抵达目标节点边缘前 2px，基部在线条终点，
        // 长度 16px、宽度 14px；现在可见 SVG 在节点上方，不会被遮挡。
        if (len > 40) {
          var tipX = p2.x - ux * 2, tipY = p2.y - uy * 2;
          var bx = ex, by = ey;
          var px = -uy, py = ux, half = 7;
          var arrow = document.createElementNS('http://www.w3.org/2000/svg', 'polygon');
          arrow.setAttribute('points',
            tipX + ',' + tipY + ' '
            + (bx + px * half) + ',' + (by + py * half) + ' '
            + (bx - px * half) + ',' + (by - py * half));
          arrow.setAttribute('class', 'rf-cv-arrow');
          arrow.setAttribute('data-eid', e.id);
          group.appendChild(arrow);
        }
        // 分支/意图分流节点出边标签
        if (a.type === 'branch' || a.type === 'intent') {
          var lbl = alBranchEdgeLabel(e, a, b);
          if (lbl) {
            var midX = (p1.x + ex) / 2, midY = (p1.y + ey) / 2;
            var lg = document.createElementNS('http://www.w3.org/2000/svg', 'g');
            lg.setAttribute('class', 'rf-cv-edge-label');
            lg.setAttribute('transform', 'translate(' + midX + ',' + midY + ')');
            var bw = Math.max(28, lbl.length * 7 + 10);
            var rect = document.createElementNS('http://www.w3.org/2000/svg', 'rect');
            rect.setAttribute('class', 'rf-cv-edge-label-bg');
            rect.setAttribute('x', -bw / 2);
            rect.setAttribute('y', -9);
            rect.setAttribute('width', bw);
            rect.setAttribute('height', 18);
            rect.setAttribute('rx', 4);
            lg.appendChild(rect);
            var text = document.createElementNS('http://www.w3.org/2000/svg', 'text');
            text.setAttribute('class', 'rf-cv-edge-label-text');
            text.setAttribute('text-anchor', 'middle');
            text.setAttribute('dy', '0.35em');
            text.textContent = lbl;
            lg.appendChild(text);
            group.appendChild(lg);
          }
        }
      });
      // 每次重画连线都重算一遍压线（拖拽过程中也走这里 ⇒ 描边跟着卡片实时亮/灭）。
      markEdgeOverlaps(geo);
    }
    function renderNodes() {
      Array.prototype.slice.call(world.querySelectorAll('.rf-cnode')).forEach(function (el) { el.parentNode.removeChild(el); });
      (cv.g.nodes || []).forEach(function (n) {
        var el = document.createElement('div');
        el.className = 'rf-cnode rf-' + n.type + (cv.selNodes[n.id] ? ' rf-sel' : '');
        el.style.left = n.posX + 'px'; el.style.top = n.posY + 'px';
        el.setAttribute('data-nid', n.id);
        var extra = '';
        if (n.type === 'judge' || n.type === 'validate') {
          extra = '<div class="rf-cjudge">通过分≥' + (n.passScore || 0) + (n.enableReflect ? ' · 带反思' : '') + '</div>';
        } else if (n.type === 'branch') {
          var brs = (alSafeObj(n.branchCond).rules || []).slice(0, 3).map(alRuleShortLabel);
          extra = '<div class="rf-cbranch">' + (brs.length ? '按 ' + esc(brs.join(' / ')) + ' 分流' : '按条件分支（默认首条边）') + '</div>';
        } else if (n.type === 'intent') {
          var ils = alIntentLabels(n);
          extra = '<div class="rf-cbranch rf-cintent">按意图分流' + (ils.length ? '：' + esc(ils.join('/')) : '（未配意图规则，直接透传）') + '</div>';
        } else if (n.type === 'plan') {
          var pc = alSafeObj(n.workConfig);
          extra = '<div class="rf-cbranch rf-cplan">' + esc(alPlanModeLabel(pc.mode)) + ' · 最多 ' + (pc.maxSteps > 0 ? pc.maxSteps : 8) + ' 步</div>';
        } else if (n.type === 'summarize') {
          var sc = alSafeObj(n.workConfig);
          extra = '<div class="rf-cbranch rf-csummarize">' + (sc.mode === 'rolling' ? '滚动摘要' : '单次压缩') +
            ' · ≤' + (sc.maxChars > 0 ? sc.maxChars : 800) + ' 字</div>';
        } else if (n.type === 'compact') {
          var cc = alSafeObj(n.workConfig);
          var cOver = AL_COMPACT_FIELDS.filter(function (f) { return cc[f.key] !== undefined && cc[f.key] !== null && cc[f.key] !== ''; }).length;
          extra = '<div class="rf-cbranch rf-ccompact">' + esc(alCompactModeLabel(cc.mode)) +
            ' · ' + (cOver ? '覆写 ' + cOver + ' 项参数' : '参数全继承全局') + '</div>';
        } else if (n.type === 'repl') {
          var rc = alSafeObj(n.workConfig);
          extra = '<div class="rf-cbranch rf-crepl">' + esc(rc.kernel === 'python' ? 'Python 内核' : 'Node 内核') +
            ' · 超时 ' + (rc.timeoutMs > 0 ? Math.round(rc.timeoutMs / 1000) : 30) + 's</div>';
        }
        // n8n 风格卡片：左侧彩色图标徽标 + 右侧标签/说明，去掉原 PowerDesigner 形状 SVG。
        el.innerHTML = '<div class="rf-cbody">'
          + '<div class="rf-cicon rf-b-' + esc(n.type) + '" title="' + esc(alNodeLabel(n.type)) + '">' + alNodeIcon(n.type) + '</div>'
          + '<div class="rf-ctext">'
          + '<div class="rf-ctitle"><span class="rf-badge rf-b-' + esc(n.type) + '">' + alNodeLabel(n.type) + '</span></div>'
          + '<div class="rf-cdesc">' + esc(n.taskDesc || '') + '</div>'
          + extra
          + '</div></div>';
        var pin = document.createElement('div'); pin.className = 'rf-cport rf-in'; pin.setAttribute('data-nid', n.id);
        var pout = document.createElement('div'); pout.className = 'rf-cport rf-out'; pout.setAttribute('data-nid', n.id);
        el.appendChild(pin); el.appendChild(pout);
        world.appendChild(el);
      });
    }
    // 每次重绘都按当前 status 复位只读锁：所有改 cv.g 的路径（刷新/撤销/存盘回包）都走这里。
    function renderAll() { renderNodes(); renderEdges(); applyTransform(); updateSide(); applyRunLock(); }

    function updateSide() {
      var h = '<h4>画布</h4><div class="rf-meta">模式：' + alModeLabel(cv.g.mode) + ' · 循环上限：' + (cv.g.maxIterations || 0) + '（0=无限）</div>';
      h += '<div class="rf-meta">节点 ' + (cv.g.nodes ? cv.g.nodes.length : 0) + ' · 连线 ' + (cv.g.edges ? cv.g.edges.length : 0) + '</div>';
      var sn = Object.keys(cv.selNodes), se = Object.keys(cv.selEdges);
      h += '<h4 style="margin-top:10px">选中</h4>';
      if (!sn.length && !se.length) h += '<div class="rf-meta">未选中（点节点选中，Ctrl 多选）</div>';
      sn.forEach(function (id) {
        var n = findNodeIn(id); if (!n) return;
        h += '<div class="rf-node" data-nid="' + esc(id) + '">'
          + '<span class="rf-badge rf-b-' + esc(n.type) + '">' + alNodeLabel(n.type) + '</span> '
          + '<span class="rf-ndesc">' + esc(n.taskDesc || '(无任务说明)') + '</span>'
          + (isRunning() ? '' : ' <button class="btn tiny ghost" data-cv="edit-node" data-nid="' + esc(id) + '">编辑</button>') + '</div>';
        // 选中态才点名：卡片描边只说「有问题」，这一行说「压住了哪条线」。
        if (_cvOnEdge[id]) {
          h += '<div class="rf-meta rf-onedge-text">⚠ 压在连线 ' + esc(_cvOnEdge[id].join(' / '))
            + ' 上：线画在节点之上，不代表相连</div>';
        }
      });
      se.forEach(function (id) {
        var e = null; (cv.g.edges || []).forEach(function (x) { if (x.id === id) e = x; });
        if (!e) return;
        h += '<div class="rf-edge"><span class="rf-badge">' + esc(nodeNameIn(e.fromNode)) + ' → ' + esc(nodeNameIn(e.toNode)) + '</span>'
          + (isRunning() ? '' : ' <button class="btn tiny danger ghost" data-cv="del-edge" data-eid="' + esc(id) + '">删除</button>') + '</div>';
      });
      side.innerHTML = h;
      // 校验结果在 updateSide 重建 innerHTML 后重新挂回（持久显示直到下次校验）。
      if (_alLastValidation !== null) renderValidationResult();
    }
    // 节点图标（n8n 风格卡片左侧徽标，复用调色板图标形状）。
    function alNodeIcon(t) {
      switch (t) {
        case 'start': return icoCapsule;
        case 'end': return icoEllipse;
        case 'model': return icoRRect;
        case 'tools': return icoRect;
        case 'judge': return icoHex;
        case 'branch': return icoDiamond;
        case 'intent': return icoRouter;
        case 'validate': return icoParallelogram;
        case 'plan': return icoChecklist;
        case 'summarize': return icoCompress;
        case 'compact': return icoFunnel;
        case 'repl': return icoTerminal;
        case 'e2e': return icoBrowser;
        default: return icoRRect;
      }
    }
    function renderValidationResult() {
      var el = side.querySelector('[data-cv="validate-result"]');
      if (!el) { el = document.createElement('div'); el.setAttribute('data-cv', 'validate-result'); el.className = 'rf-validate-result'; side.appendChild(el); }
      var v = _alLastValidation || [];
      if (!v.length) { el.innerHTML = '<div class="rf-meta rf-ok-text">✓ 画布结构校验通过</div>'; return; }
      el.innerHTML = '<div class="rf-meta rf-err-text">✗ ' + v.length + ' 处问题：</div>'
        + v.map(function (x) { return '<div class="rf-meta">· ' + esc(x.msg) + '</div>'; }).join('');
    }

    function updateSelVisual() {
      world.querySelectorAll('.rf-cnode').forEach(function (el) {
        var id = el.getAttribute('data-nid');
        if (cv.selNodes[id]) el.classList.add('rf-sel'); else el.classList.remove('rf-sel');
      });
      [svgHit, svg].forEach(function (s) {
        s.querySelectorAll('.rf-cv-edge-group').forEach(function (el) {
          var id = el.getAttribute('data-eid');
          if (cv.selEdges[id]) el.classList.add('rf-sel'); else el.classList.remove('rf-sel');
        });
      });
      updateSide();
    }
    function selectNode(nid, additive) {
      if (!additive) { cv.selNodes = {}; cv.selEdges = {}; }
      cv.selNodes[nid] = true; updateSelVisual();
    }
    function selectEdge(eid, additive) {
      if (!additive) { cv.selNodes = {}; cv.selEdges = {}; }
      cv.selEdges[eid] = true; updateSelVisual();
    }

    function reloadCanvas() {
      api('GET', alBase()).then(function (g) { cv.g = g; _alLoop = g; renderAll(); }).catch(function (e) { toast((e && e.message) || '刷新画布失败', 'err'); });
    }
    function delEdgeLocal(eid) {
      api('DELETE', alBase() + '/edges/' + encodeURIComponent(eid)).then(function () { delete cv.selEdges[eid]; reloadCanvas(); }).catch(function (e) { toast((e && e.message) || '删除连线失败', 'err'); });
    }
    function delNodeLocal(nid) {
      api('DELETE', alBase() + '/nodes/' + encodeURIComponent(nid)).then(function () { delete cv.selNodes[nid]; reloadCanvas(); }).catch(function (e) { toast((e && e.message) || '删除节点失败', 'err'); });
    }
    // 连线合法性：只在拖拽时实时判定；后端保留重复边校验作为兜底。
    function validateEdge(fromId, toId) {
      if (!fromId || !toId) return { ok: false, reason: '未找到目标端口' };
      if (fromId === toId) return { ok: false, reason: '不能连自己' };
      var from = findNodeIn(fromId), to = findNodeIn(toId);
      if (!from || !to) return { ok: false, reason: '节点不存在' };
      // 流程语义：开始只能出，结束只能入。
      if (to.type === 'start') return { ok: false, reason: '「开始」节点不能作为目标' };
      if (from.type === 'end') return { ok: false, reason: '「结束」节点不能作为源' };
      // 重复边
      for (var i = 0; i < (cv.g.edges || []).length; i++) {
        var e = cv.g.edges[i];
        if (e.fromNode === fromId && e.toNode === toId) return { ok: false, reason: '两点间已有连线' };
      }
      return { ok: true };
    }
    function createEdgeLocal(from, to) {
      // 乐观更新：让后续拖拽立即能感知到这条边，避免 reload 延迟导致重复边误判为合法。
      cv.g.edges = cv.g.edges || [];
      cv.g.edges.push({ id: '_pending_' + Date.now(), fromNode: from, toNode: to });
      api('POST', alBase() + '/edges', { fromNode: from, toNode: to })
        .then(function () { reloadCanvas(); })
        .catch(function (e) {
          // 失败时回滚乐观边
          cv.g.edges = (cv.g.edges || []).filter(function (x) { return x.fromNode !== from || x.toNode !== to; });
          toast((e && e.message) || '创建连线失败（可能被结构规则拒绝）', 'err');
        });
    }
    // 批量保存坐标：一次拖拽多个节点只打一个请求（替代逐个 PUT）。
    function persistPositions(ids) {
      var positions = ids.map(function (nid) {
        var n = findNodeIn(nid); return n ? { id: nid, posX: n.posX, posY: n.posY } : null;
      }).filter(Boolean);
      if (!positions.length) return;
      api('PUT', alBase() + '/positions', { positions: positions })
        .catch(function (e) { toast((e && e.message) || '保存坐标失败', 'err'); });
    }

    // ---- 撤销 / 重做（服务端快照：撤销栈由后端维护，避免前端脱敏配置回传覆盖真实 apiKey） ----
    function undo() {
      api('POST', alBase() + '/undo').then(function (g) {
        cv.g = g; _alLoop = g; renderAll(); fitView();
        toast('已撤销', 'ok');
      }).catch(function (e) { toast((e && e.message) || '撤销失败', 'err'); });
    }
    function redo() {
      api('POST', alBase() + '/redo').then(function (g) {
        cv.g = g; _alLoop = g; renderAll(); fitView();
        toast('已重做', 'ok');
      }).catch(function (e) { toast((e && e.message) || '重做失败', 'err'); });
    }

    // ---- 复制 / 粘贴 ----
    function copySelection() {
      var sn = Object.keys(cv.selNodes);
      if (!sn.length) { toast('请先选中要复制的节点', 'warn'); return; }
      var idset = {}; sn.forEach(function (id) { idset[id] = true; });
      var nodes = (cv.g.nodes || []).filter(function (n) { return idset[n.id]; })
        .map(function (n) { return JSON.parse(JSON.stringify(n)); });
      var edges = (cv.g.edges || []).filter(function (e) { return idset[e.fromNode] && idset[e.toNode]; })
        .map(function (e) { return { fromNode: e.fromNode, toNode: e.toNode, seq: e.seq }; });
      _alClipboard = { nodes: nodes, edges: edges };
      toast('已复制 ' + nodes.length + ' 个节点', 'ok');
    }
    function pasteSelection() {
      if (!_alClipboard || !_alClipboard.nodes.length) { toast('剪贴板为空（先选中节点按 Ctrl+C）', 'warn'); return; }
      var idmap = {};
      var chain = Promise.resolve();
      _alClipboard.nodes.forEach(function (n) {
        chain = chain.then(function () {
          var payload = {
            type: n.type, taskDesc: n.taskDesc || '', posX: (n.posX || 0) + 40, posY: (n.posY || 0) + 40,
            workRole: n.workRole || '', workSystemPrompt: n.workSystemPrompt || '', workMode: n.workMode || '',
            passScore: n.passScore || 0, branchCond: n.branchCond || '', enableReflect: !!n.enableReflect
          };
          return api('POST', alBase() + '/nodes', payload).then(function (cn) { idmap[n.id] = cn.id; });
        });
      });
      chain.then(function () {
        var echain = Promise.resolve();
        _alClipboard.edges.forEach(function (e) {
          echain = echain.then(function () {
            if (!idmap[e.fromNode] || !idmap[e.toNode]) return;
            return api('POST', alBase() + '/edges', { fromNode: idmap[e.fromNode], toNode: idmap[e.toNode] }).catch(function () {});
          });
        });
        return echain;
      }).then(function () {
        reloadCanvas();
        cv.selNodes = {}; Object.keys(idmap).forEach(function (k) { cv.selNodes[idmap[k]] = true; });
        updateSelVisual();
        toast('已粘贴 ' + Object.keys(idmap).length + ' 个节点', 'ok');
      }).catch(function (e) { toast((e && e.message) || '粘贴失败', 'err'); });
    }

    // ---- 全选 ----
    function selectAll() {
      cv.selNodes = {}; (cv.g.nodes || []).forEach(function (n) { cv.selNodes[n.id] = true; });
      cv.selEdges = {}; updateSelVisual();
    }

    // ---- 运行前校验（前端镜像后端 ValidateForRun，主动提示并高亮问题节点） ----
    function validateLoop() {
      var nodes = cv.g.nodes || [], edges = cv.g.edges || [];
      var v = [];
      if (!nodes.length) v.push({ code: 'V-LOOP-EMPTY', msg: '画布没有任何节点' });
      var byID = {}, entry = '', hasEnd = false;
      nodes.forEach(function (n) { byID[n.id] = n; if (n.type === 'start') entry = n.id; if (n.type === 'end') hasEnd = true; });
      if (!entry) nodes.forEach(function (n) { if ((n.type === 'model' || n.type === 'tools') && !entry) entry = n.id; });
      if (!entry) v.push({ code: 'V-LOOP-START', msg: '缺少入口节点（需要 start，或至少一个 model 节点）' });
      if (!hasEnd) v.push({ code: 'V-LOOP-END', msg: '缺少 end 节点作为出口' });
      var inDeg = {}; nodes.forEach(function (n) { inDeg[n.id] = 0; });
      edges.forEach(function (e) { if (byID[e.toNode] !== undefined) inDeg[e.toNode]++; });
      nodes.forEach(function (n) { if (n.id !== entry && inDeg[n.id] === 0) v.push({ code: 'V-LOOP-DANGLING', msg: '节点不可达（无入边）：' + alNodeLabel(n.type) }); });
      var reachable = {};
      if (entry && hasEnd) {
        var adj = {}; edges.forEach(function (e) { if (byID[e.fromNode] !== undefined) (adj[e.fromNode] = adj[e.fromNode] || []).push(e.toNode); });
        var stack = [entry], reach = false;
        while (stack.length) {
          var cur = stack.pop(); if (reachable[cur]) continue; reachable[cur] = true;
          if (byID[cur] && byID[cur].type === 'end') { reach = true; break; }
          (adj[cur] || []).forEach(function (x) { if (!reachable[x]) stack.push(x); });
        }
        if (!reach) v.push({ code: 'V-LOOP-REACH', msg: '从入口无法到达任何 end 节点（环中须有出口分支）' });
      }
      // 高亮：dangling + 不可达节点标红
      world.querySelectorAll('.rf-cnode').forEach(function (el) { el.classList.remove('rf-invalid'); });
      if (v.length) {
        nodes.forEach(function (n) {
          if (n.id !== entry && (inDeg[n.id] === 0 || (hasEnd && !reachable[n.id]))) {
            var el = world.querySelector('.rf-cnode[data-nid="' + n.id + '"]'); if (el) el.classList.add('rf-invalid');
          }
        });
      }
      updateSideValidation(v);
      if (v.length) toast('画布存在 ' + v.length + ' 处问题，已高亮', 'warn');
      else toast('画布结构合法，可以运行', 'ok');
    }
    function updateSideValidation(v) {
      _alLastValidation = v || [];
      renderValidationResult();
    }

    // ---- 异步运行实时高亮 ----
    function highlightRunNodes(d) {
      // 每个节点取最新一次 nodeRun 的状态上色。
      var last = {};
      (d.nodeRuns || []).forEach(function (nr) { last[nr.nodeId] = nr.status; });
      (cv.g.nodes || []).forEach(function (n) {
        var el = world.querySelector('.rf-cnode[data-nid="' + n.id + '"]');
        if (!el) return;
        el.classList.remove('rf-run-running', 'rf-run-done', 'rf-run-error');
        if (last[n.id] === 'running') el.classList.add('rf-run-running');
        else if (last[n.id] === 'done') el.classList.add('rf-run-done');
        else if (last[n.id] === 'error') el.classList.add('rf-run-error');
      });
    }
    function clearRunHighlight() {
      world.querySelectorAll('.rf-cnode').forEach(function (el) { el.classList.remove('rf-run-running', 'rf-run-done', 'rf-run-error'); });
    }
    // 执行轨迹（聊天实时下发）：高亮命中的分支出边、置灰未命中出边。
    // taken: [{from, to}] 由前端 Trace 模块按 edge_taken 事件累积传入。
    function highlightRunEdges(taken) {
      var takenSet = {};
      (taken || []).forEach(function (p) { takenSet[p.from + '->' + p.to] = true; });
      (cv.g.edges || []).forEach(function (e) {
        var fromNode = findNodeIn(e.fromNode);
        if (!fromNode || (fromNode.type !== 'branch' && fromNode.type !== 'intent')) return; // 仅条件路由节点（分支/意图分流）的出边区分命中/未命中
        var hit = !!takenSet[e.fromNode + '->' + e.toNode];
        var groups = world.querySelectorAll('.rf-cv-edge-group[data-eid="' + e.id + '"]');
        for (var i = 0; i < groups.length; i++) {
          groups[i].classList.toggle('rf-run-taken', hit);
          groups[i].classList.toggle('rf-run-skip', !hit);
        }
      });
    }
    function clearRunEdgeHighlight() {
      world.querySelectorAll('.rf-cv-edge-group.rf-run-taken, .rf-cv-edge-group.rf-run-skip').forEach(function (g) {
        g.classList.remove('rf-run-taken', 'rf-run-skip');
      });
    }
    function updateRunStatus(text, show) {
      var box = m.body.querySelector('[data-cv="run-status"]');
      if (!box) return;
      box.style.display = show ? 'inline-flex' : 'none';
      if (text) { var t = box.querySelector('[data-cv="run-status-text"]'); if (t) t.textContent = text; }
    }
    function alStopRun() {
      if (!_alRunningRunId) return;
      api('POST', alBase() + '/runs/' + encodeURIComponent(_alRunningRunId) + '/cancel')
        .then(function () { toast('已发送停止信号', 'ok'); })
        .catch(function (e) { toast((e && e.message) || '停止失败', 'err'); });
    }
    function deleteSelected() {
      var se = Object.keys(cv.selEdges), sn = Object.keys(cv.selNodes);
      if (!se.length && !sn.length) { toast('未选中任何节点或连线', 'warn'); return; }
      var chain = Promise.resolve();
      se.forEach(function (eid) { chain = chain.then(function () { return api('DELETE', alBase() + '/edges/' + encodeURIComponent(eid)).catch(function () {}); }); });
      sn.forEach(function (nid) { chain = chain.then(function () { return api('DELETE', alBase() + '/nodes/' + encodeURIComponent(nid)).catch(function () {}); }); });
      chain.then(function () { cv.selNodes = {}; cv.selEdges = {}; reloadCanvas(); }).catch(function () { reloadCanvas(); });
    }
    // 加载默认画布：弹出模板选择窗，选定后清空当前图并 seeds 对应默认流程。
    function loadDefaultCanvas() {
      api('GET', alBase() + '/templates').then(function (types) {
        var items = (types || []).map(function (t) {
          return '<div class="rf-looptype-card" data-type="' + esc(t.type) + '">'
            + '<div class="rf-looptype-title">' + esc(t.label) + '</div>'
            + '<div class="rf-looptype-desc">' + esc(t.description) + '</div>'
            + '</div>';
        }).join('');
        if (!items) { toast('没有可用的默认模板', 'warn'); return; }
        var m = alMakeModal('加载默认画布', '<div class="rf-looptype-grid">' + items + '</div>', '');
        m.body.querySelectorAll('.rf-looptype-card').forEach(function (card) {
          card.addEventListener('click', function () {
            var type = this.getAttribute('data-type');
            m.close();
            doResetToType(type);
          });
        });
      }).catch(function (e) { toast((e && e.message) || '加载模板列表失败', 'err'); });
    }
    function doResetToType(type) {
      if (!confirm('确定加载「' + type + '」默认画布？当前节点与连线将清空。')) return;
      api('POST', alBase() + '/reset', { type: type }).then(function (g) {
        cv.g = g; _alLoop = g;
        // 重置后必须再做一次自动布局：reset 接口返回的节点可能仍带 (0,0)，
        // 自动布局按拓扑分层铺开，然后 fitView 居中显示。
        autoLayout();
        toast('已加载「' + type + '」默认画布', 'ok');
      }).catch(function (e) { toast((e && e.message) || '加载默认画布失败', 'err'); });
    }

    function updateModeBtns() {
      m.body.querySelector('[data-cv="mode-pan"]').className = 'btn tiny ' + (cv.mode === 'pan' ? 'primary' : 'ghost');
      m.body.querySelector('[data-cv="mode-select"]').className = 'btn tiny ' + (cv.mode === 'select' ? 'primary' : 'ghost');
    }
    function zoomBy(factor, cx, cy) {
      var r = viewport.getBoundingClientRect();
      if (cx == null) { cx = r.left + r.width / 2; cy = r.top + r.height / 2; }
      var wx = (cx - r.left - cv.tx) / cv.scale, wy = (cy - r.top - cv.ty) / cv.scale;
      var ns = cv.scale * factor;
      if (ns < RF_CV_MIN) ns = RF_CV_MIN; if (ns > RF_CV_MAX) ns = RF_CV_MAX;
      cv.scale = ns; cv.tx = cx - r.left - wx * ns; cv.ty = cy - r.top - wy * ns;
      applyTransform();
    }
    // 重置视图：自适应内容（把全部节点框进视口居中），而非拍回固定平移量——
    // 后者常常与当前视图一致，看起来「没有任何效果」。
    function fitView() {
      var r = viewport.getBoundingClientRect();
      var ns = cv.g.nodes || [];
      if (!ns.length) { cv.scale = 1; cv.tx = 20; cv.ty = 20; applyTransform(); return; }
      var minX = Infinity, minY = Infinity, maxX = -Infinity, maxY = -Infinity;
      ns.forEach(function (n) {
        minX = Math.min(minX, n.posX); minY = Math.min(minY, n.posY);
        maxX = Math.max(maxX, n.posX + RF_CV_W); maxY = Math.max(maxY, n.posY + RF_CV_H);
      });
      var pad = 40;
      var w = Math.max(1, maxX - minX), h = Math.max(1, maxY - minY);
      var s = Math.min((r.width - pad * 2) / w, (r.height - pad * 2) / h);
      if (!isFinite(s) || s <= 0) s = 1;
      s = Math.max(0.3, Math.min(RF_CV_MAX, s));
      cv.scale = s;
      cv.tx = (r.width - w * s) / 2 - minX * s;
      cv.ty = (r.height - h * s) / 2 - minY * s;
      applyTransform();
    }

    // 自动布局：委托后端 relayoutLoop，按拓扑分层重算全部节点坐标并持久化。
    // 与「重置默认画布」共用同一套 LoopDefaultPositions 算法，保证前后端布局完全一致
    // （避免前端 JS 布局与后端因回边切割方式不同而产生分歧）。
    function autoLayout() {
      api('POST', alBase() + '/relayout').then(function (g) {
        cv.g = g; _alLoop = g; renderAll(); fitView();
      }).catch(function (e) { toast((e && e.message) || '自动布局失败', 'err'); });
    }

    // ---- 交互 ----
    function onDown(e) {
      if (e.button !== 0) return;
      var t = e.target;
      var portOut = t.closest ? t.closest('.rf-cport.rf-out') : null;
      var node = t.closest ? t.closest('.rf-cnode') : null;
      if (!isRunning() && portOut) { startEdge(portOut.getAttribute('data-nid'), e); return; }
      if (node) {
        if (isRunning()) { selectNode(node.getAttribute('data-nid'), e.ctrlKey || e.metaKey); return; }
        startNodeDrag(node.getAttribute('data-nid'), e); return;
      }
      // 连线命中层：点选连线（Ctrl 多选）；非编辑态下再按 Delete / 「删除选中」删除。
      var edgeHit = t.closest ? t.closest('.rf-cv-edge-hit') : null;
      if (edgeHit) {
        selectEdge(edgeHit.getAttribute('data-eid'), e.ctrlKey || e.metaKey);
        return;
      }
      if (cv.mode === 'select') { startMarquee(e); }
      else { if (!e.ctrlKey && !e.metaKey) { cv.selNodes = {}; cv.selEdges = {}; updateSelVisual(); } startPan(e); }
    }
    function startNodeDrag(nid, e) {
      var additive = e.ctrlKey || e.metaKey;
      if (!cv.selNodes[nid]) { if (!additive) { cv.selNodes = {}; cv.selEdges = {}; } cv.selNodes[nid] = true; }
      updateSelVisual();
      var swx = screenToWorldX(e.clientX), swy = screenToWorldY(e.clientY);
      var base = {};
      Object.keys(cv.selNodes).forEach(function (id) { var n = findNodeIn(id); if (n) base[id] = { x: n.posX, y: n.posY }; });
      cv.drag = { swx: swx, swy: swy, base: base, moved: false };
      document.addEventListener('mousemove', onMove);
      document.addEventListener('mouseup', onUp);
      e.preventDefault();
    }
    function startPan(e) {
      cv.pan = { sx: e.clientX, sy: e.clientY, tx: cv.tx, ty: cv.ty };
      viewport.classList.add('rf-panning');
      document.addEventListener('mousemove', onMove);
      document.addEventListener('mouseup', onUp);
    }
    function startEdge(nid, e) {
      var n = findNodeIn(nid); if (!n) return;
      var p = nodeOut(n);
      cv.edge = { from: nid, x1: p.x, y1: p.y, x2: p.x, y2: p.y, target: null };
      viewport.classList.add('rf-edging');
      var tp = document.createElementNS('http://www.w3.org/2000/svg', 'path');
      tp.setAttribute('class', 'rf-cv-tmpedge'); tp.setAttribute('data-cv', 'tmpedge');
      svg.appendChild(tp); cv.edge.el = tp;
      document.addEventListener('mousemove', onMove);
      document.addEventListener('mouseup', onUp);
      e.preventDefault();
    }
    function startMarquee(e) {
      var r = viewport.getBoundingClientRect();
      cv.marquee = { x0: e.clientX - r.left, y0: e.clientY - r.top, x1: e.clientX - r.left, y1: e.clientY - r.top };
      marqueeEl.style.display = 'block';
      marqueeEl.style.left = cv.marquee.x0 + 'px'; marqueeEl.style.top = cv.marquee.y0 + 'px';
      marqueeEl.style.width = '0px'; marqueeEl.style.height = '0px';
      if (!e.ctrlKey && !e.metaKey) { cv.selNodes = {}; cv.selEdges = {}; updateSelVisual(); }
      document.addEventListener('mousemove', onMove);
      document.addEventListener('mouseup', onUp);
    }
    function onMove(e) {
      if (cv.drag) {
        var wx = screenToWorldX(e.clientX), wy = screenToWorldY(e.clientY);
        var dx = wx - cv.drag.swx, dy = wy - cv.drag.swy;
        if (Math.abs(dx) > 2 || Math.abs(dy) > 2) cv.drag.moved = true;
        Object.keys(cv.drag.base).forEach(function (nid) {
          var b = cv.drag.base[nid]; var n = findNodeIn(nid); if (!n) return;
          n.posX = snap(b.x + dx); n.posY = snap(b.y + dy);
          var el = world.querySelector('.rf-cnode[data-nid="' + nid + '"]');
          if (el) { el.style.left = n.posX + 'px'; el.style.top = n.posY + 'px'; }
        });
        renderEdges();
      } else if (cv.pan) {
        cv.tx = cv.pan.tx + (e.clientX - cv.pan.sx); cv.ty = cv.pan.ty + (e.clientY - cv.pan.sy); applyTransform();
      } else if (cv.edge) {
        cv.edge.x2 = screenToWorldX(e.clientX); cv.edge.y2 = screenToWorldY(e.clientY);
        cv.edge.el.setAttribute('d', edgePath(cv.edge.x1, cv.edge.y1, cv.edge.x2, cv.edge.y2));
        var el = document.elementFromPoint(e.clientX, e.clientY);
        var pin = el && el.closest ? el.closest('.rf-cport.rf-in') : null;
        var anyPort = el && el.closest ? el.closest('.rf-cport') : null;

        // 清除上一次状态
        world.querySelectorAll('.rf-cport').forEach(function (p) { p.classList.remove('rf-hot', 'rf-hot-ok', 'rf-hot-err'); });
        cv.edge.el.classList.remove('rf-ok', 'rf-err');
        viewport.classList.remove('rf-edge-ok', 'rf-edge-err');
        cv.edge.target = null; cv.edge.reason = null;
        if (pin) {
          var toId = pin.getAttribute('data-nid');
          var v = validateEdge(cv.edge.from, toId);
          if (v.ok) {
            cv.edge.target = toId;
            pin.classList.add('rf-hot-ok');
            cv.edge.el.classList.add('rf-ok');
            viewport.classList.add('rf-edge-ok');
          } else {
            pin.classList.add('rf-hot-err');
            cv.edge.el.classList.add('rf-err');
            viewport.classList.add('rf-edge-err');
            cv.edge.reason = v.reason;
          }
        } else if (anyPort) {
          // 悬停在非输入端口（如 out→out）——给出明确反馈
          anyPort.classList.add('rf-hot-err');
          cv.edge.el.classList.add('rf-err');
          viewport.classList.add('rf-edge-err');
          cv.edge.reason = '请连接到目标节点的输入端口（左侧圆点）';
        }
      } else if (cv.marquee) {
        var r = viewport.getBoundingClientRect();
        cv.marquee.x1 = e.clientX - r.left; cv.marquee.y1 = e.clientY - r.top;
        var x = Math.min(cv.marquee.x0, cv.marquee.x1), y = Math.min(cv.marquee.y0, cv.marquee.y1);
        marqueeEl.style.left = x + 'px'; marqueeEl.style.top = y + 'px';
        marqueeEl.style.width = Math.abs(cv.marquee.x1 - cv.marquee.x0) + 'px';
        marqueeEl.style.height = Math.abs(cv.marquee.y1 - cv.marquee.y0) + 'px';
      }
    }
    function onUp() {
      document.removeEventListener('mousemove', onMove);
      document.removeEventListener('mouseup', onUp);
      viewport.classList.remove('rf-panning', 'rf-edging');
      world.querySelectorAll('.rf-cport').forEach(function (p) { p.classList.remove('rf-hot'); });
      if (cv.drag) {
        if (cv.drag.moved) {
          persistPositions(Object.keys(cv.drag.base));
          // 侧栏「选中」区那行压线提示要跟着松手后的最终位置刷新
          //（拖拽过程中只重画连线 + 描边，不重建侧栏，避免每帧 innerHTML 抖动）。
          updateSide();
        }
        cv.drag = null;
      } else       if (cv.edge) {
        var tgt = cv.edge.target;
        if (cv.edge.el && cv.edge.el.parentNode) cv.edge.el.parentNode.removeChild(cv.edge.el);
        viewport.classList.remove('rf-edge-ok', 'rf-edge-err');
        world.querySelectorAll('.rf-cport').forEach(function (p) { p.classList.remove('rf-hot', 'rf-hot-ok', 'rf-hot-err'); });
        if (tgt) {
          createEdgeLocal(cv.edge.from, tgt);
        } else if (cv.edge.reason) {
          toast(cv.edge.reason, 'warn');
        }
        cv.edge = null;
      } else if (cv.marquee) {
        finalizeMarquee(); marqueeEl.style.display = 'none'; cv.marquee = null;
      } else if (cv.pan) { cv.pan = null; }
    }
    function finalizeMarquee() {
      var x0 = Math.min(cv.marquee.x0, cv.marquee.x1), y0 = Math.min(cv.marquee.y0, cv.marquee.y1);
      var x1 = Math.max(cv.marquee.x0, cv.marquee.x1), y1 = Math.max(cv.marquee.y0, cv.marquee.y1);
      (cv.g.nodes || []).forEach(function (n) {
        var cx = n.posX + RF_CV_W / 2, cy = n.posY + RF_CV_H / 2;
        if (cx >= x0 && cx <= x1 && cy >= y0 && cy <= y1) cv.selNodes[n.id] = true;
      });
      updateSelVisual();
    }

    // ---- DOM 事件绑定 ----
    viewport.addEventListener('mousedown', onDown);
    // 双击节点：直接弹出属性编辑（等价侧栏「编辑」按钮）。
    viewport.addEventListener('dblclick', function (e) {
      if (isRunning()) return;
      var node = e.target.closest ? e.target.closest('.rf-cnode') : null;
      if (!node) return;
      var n = findNodeIn(node.getAttribute('data-nid'));
      if (n) { e.preventDefault(); alOpenNodeModal(n); }
    });
    // Delete / Backspace：删除选中节点与连线（输入控件内不劫持；弹窗关闭后自动解绑）。
    function onKeydown(e) {
      if (!document.body.contains(m.overlay)) { document.removeEventListener('keydown', onKeydown); return; }
      if (isRunning()) return;
      var t = e.target;
      var inField = t && (t.tagName === 'INPUT' || t.tagName === 'TEXTAREA' || t.tagName === 'SELECT' || t.isContentEditable);
      // Delete / Backspace：删除选中（输入框内不劫持）。
      if (e.key === 'Delete' || e.key === 'Backspace') {
        if (inField) return;
        if (!Object.keys(cv.selNodes).length && !Object.keys(cv.selEdges).length) return;
        e.preventDefault();
        deleteSelected();
        return;
      }
      // 快捷键：Ctrl/⌘ + Z/Y(重做)/C/V/A；无修饰键 F=适应视图。
      if (e.ctrlKey || e.metaKey) {
        var k = (e.key || '').toLowerCase();
        if (k === 'z') { if (inField) return; e.preventDefault(); if (e.shiftKey) redo(); else undo(); return; }
        if (k === 'y') { if (inField) return; e.preventDefault(); redo(); return; }
        if (k === 'c' || k === 'x') { if (inField) return; if (Object.keys(cv.selNodes).length) { e.preventDefault(); copySelection(); } return; }
        if (k === 'v') { if (inField) return; e.preventDefault(); pasteSelection(); return; }
        if (k === 'a') { if (inField) return; e.preventDefault(); selectAll(); return; }
        return;
      }
      if (e.key === 'f' || e.key === 'F') { if (inField) return; e.preventDefault(); fitView(); }
    }
    document.addEventListener('keydown', onKeydown);
    viewport.addEventListener('wheel', function (e) { e.preventDefault(); zoomBy(e.deltaY < 0 ? 1.1 : 1 / 1.1, e.clientX, e.clientY); }, { passive: false });
    m.body.querySelector('.rf-cv-toolbar').addEventListener('click', function (e) {
      var t = e.target.closest('[data-cv]'); if (!t) return;
      var act = t.getAttribute('data-cv');
      if (act === 'zoom-in') zoomBy(1.2);
      else if (act === 'zoom-out') zoomBy(1 / 1.2);
      else       if (act === 'reset') { fitView(); }
      else if (act === 'auto-layout') { autoLayout(); toast('已自动布局', 'ok'); }
      else if (act === 'validate') { validateLoop(); }
      else if (act === 'stop') { alStopRun(); }
      else if (act === 'mode-pan') { cv.mode = 'pan'; updateModeBtns(); }
      else if (act === 'mode-select') { cv.mode = 'select'; updateModeBtns(); }
      else if (act === 'side-toggle') { m.overlay.classList.toggle('side-hidden'); }
      else if (act === 'del') deleteSelected();
      else if (act === 'undo') undo();
      else if (act === 'redo') redo();
      else if (act === 'load-default') loadDefaultCanvas();
      else if (act === 'run') alOpenRunModal();
    });
    m.body.querySelectorAll('.rf-cv-pal-item').forEach(function (item) {
      item.addEventListener('dragstart', function (e) {
        e.dataTransfer.setData('text/plain', item.getAttribute('data-nodetype'));
        e.dataTransfer.effectAllowed = 'copy';
      });
    });
    viewport.addEventListener('dragover', function (e) { if (isRunning()) return; e.preventDefault(); e.dataTransfer.dropEffect = 'copy'; viewport.classList.add('rf-dropping'); });
    viewport.addEventListener('dragleave', function () { viewport.classList.remove('rf-dropping'); });
    viewport.addEventListener('drop', function (e) {
      viewport.classList.remove('rf-dropping');
      if (isRunning()) return;
      e.preventDefault();
      var type = e.dataTransfer.getData('text/plain');
      if (!type || AL_PALETTE.indexOf(type) < 0) return;
      var wx = screenToWorldX(e.clientX), wy = screenToWorldY(e.clientY);
      var posX = snap(wx - RF_CV_W / 2), posY = snap(wy - RF_CV_H / 2);
      alOpenNodeModal({ type: type }, { posX: posX, posY: posY });
    });
    side.addEventListener('click', function (e) {
      var t = e.target.closest('[data-cv]'); if (!t) return;
      var act = t.getAttribute('data-cv');
      if (act === 'edit-node') alOpenNodeModal(findNodeIn(t.getAttribute('data-nid')));
      else if (act === 'del-edge') delEdgeLocal(t.getAttribute('data-eid'));
    });

    renderAll();
    fitView();
    _alCanvasReload = reloadCanvas;
    // 暴露闭包上下文给顶层 alRunLoop/alPollRun（异步运行实时高亮用）。
    _alCtx = {
      cv: cv, world: world, side: side, m: m,
      renderAll: renderAll, fitView: fitView, updateSelVisual: updateSelVisual,
      reloadCanvas: reloadCanvas, findNodeIn: findNodeIn,
      highlightRunNodes: highlightRunNodes, clearRunHighlight: clearRunHighlight,
      highlightRunEdges: highlightRunEdges, clearRunEdgeHighlight: clearRunEdgeHighlight,
      updateRunStatus: updateRunStatus, alStopRun: alStopRun, validateLoop: validateLoop
    };
  }

  // ---------- 节点表单（Tab + 结构化配置项）----------
  function alSafeObj(v) {
    if (!v) return {};
    if (typeof v === 'object' && !Array.isArray(v)) return v;
    try { var o = JSON.parse(v); return (o && typeof o === 'object' && !Array.isArray(o)) ? o : {}; } catch (e) { return {}; }
  }
  function alTabsHTML(tabs) {
    var bar = '<div class="al-tab-bar">';
    var panels = '<div class="al-tab-panels">';
    tabs.forEach(function (tab) {
      var active = tab.active ? ' active' : '';
      bar += '<div class="al-tab' + active + '" data-tab="' + tab.id + '">' + esc(tab.label) + '</div>';
      panels += '<div class="al-tab-content' + active + '" data-tab-panel="' + tab.id + '">' + tab.html + '</div>';
    });
    // 三个 </div> 分别关掉 al-tab-bar / al-tab-panels / al-tabs。
    // 少关最外层那一个会让浏览器把弹窗的 .modal-foot 解析成 .modal-body 的子节点：
    // foot 从此不参与 .modal-box 的三行 flex，而是排在整列内容尾部被 overflow:hidden 裁掉
    // ——内容高的 Tab（压缩节点的 10 个参数框、e2e 的工具清单）上「保存」按钮直接看不见。
    return '<div class="al-tabs">' + bar + '</div>' + panels + '</div>' + '</div>';
  }
  function alBindTabs(m) {
    m.body.querySelectorAll('.al-tab').forEach(function (t) {
      t.addEventListener('click', function () {
        var id = t.getAttribute('data-tab');
        m.body.querySelectorAll('.al-tab').forEach(function (x) { x.classList.toggle('active', x.getAttribute('data-tab') === id); });
        m.body.querySelectorAll('.al-tab-content').forEach(function (x) { x.classList.toggle('active', x.getAttribute('data-tab-panel') === id); });
      });
    });
  }

  // 友好表单辅助：长文本用 textarea、数字用 number（保留 spinner）、枚举用 select。
  function alTextareaField(id, label, val, rows) {
    return '<div class="form-group"><label>' + esc(label) + '</label><textarea id="' + id + '" class="input" rows="' + (rows || 3) + '">' + esc(val || '') + '</textarea></div>';
  }
  function alNumberField(id, label, val, min, step, placeholder) {
    var attrs = ' type="number" class="input al-input-number"';
    if (min !== undefined && min !== null) attrs += ' min="' + min + '"';
    if (step !== undefined && step !== null) attrs += ' step="' + step + '"';
    if (placeholder) attrs += ' placeholder="' + esc(placeholder) + '"';
    var inputHtml = '<input id="' + id + '"' + attrs + ' value="' + esc(val !== undefined && val !== null ? val : '') + '">';
    var btnsHtml = '<div class="al-number-btns">' +
      '<button type="button" class="al-number-btn al-number-up" data-target="' + id + '" data-dir="1" tabindex="-1"><svg class="trace-caret" width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" style="transform:rotate(-90deg)"><path d="M9 18l6-6-6-6"/></svg></button>' +
      '<button type="button" class="al-number-btn al-number-down" data-target="' + id + '" data-dir="-1" tabindex="-1"><svg class="trace-caret" width="10" height="10" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round" stroke-linejoin="round" style="transform:rotate(90deg)"><path d="M9 18l6-6-6-6"/></svg></button>' +
      '</div>';
    return '<div class="form-group"><label>' + esc(label) + '</label><div class="al-number-wrap">' + inputHtml + btnsHtml + '</div></div>';
  }
  function alSelectField(id, label, options, current, placeholder) {
    var html = '<div class="form-group"><label>' + esc(label) + '</label><select id="' + id + '" class="input">';
    if (placeholder !== undefined) html += '<option value="">' + esc(placeholder || '（不指定）') + '</option>';
    options.forEach(function (o) {
      var value = typeof o === 'string' ? o : (o.value || '');
      var text = typeof o === 'string' ? o : (o.label || value);
      html += '<option value="' + esc(value) + '"' + (value === (current || '') ? ' selected' : '') + '>' + esc(text) + '</option>';
    });
    return html + '</select></div>';
  }
  // 为 alNumberField 右侧自定义 ▲/▼ 按钮绑定步进事件。
  function alBindNumberSteppers(m) {
    if (!m.body) return;
    m.body.addEventListener('click', function (e) {
      var btn = e.target.closest('.al-number-btn'); if (!btn) return;
      e.preventDefault();
      var targetId = btn.getAttribute('data-target'); if (!targetId) return;
      var input = m.body.querySelector('#' + targetId); if (!input) return;
      var dir = parseInt(btn.getAttribute('data-dir') || '1', 10) || 1;
      var step = parseFloat(input.step || '1') || 1;
      var min = input.min !== '' ? parseFloat(input.min) : NaN;
      var max = input.max !== '' ? parseFloat(input.max) : NaN;
      var val = input.value === '' ? NaN : parseFloat(input.value);
      if (isNaN(val)) val = isNaN(min) ? 0 : min;
      var next = Math.round((val + dir * step) * 1e6) / 1e6;
      if (!isNaN(min) && next < min) next = min;
      if (!isNaN(max) && next > max) next = max;
      input.value = next;
      input.dispatchEvent(new Event('input', { bubbles: true }));
      input.dispatchEvent(new Event('change', { bubbles: true }));
    });
  }

  var AL_WORK_MODE_OPTIONS = ['assistant', 'ask', 'plan'];

  // 运行参数结构化表单：用工具清单复选框 UI 配置，勾选语义与 worker 能力面板一致（勾选=启用/继承 worker，取消勾选=节点禁用）。
  // prefix 区分不同 Tab（param/skill/mcp），scope 决定工具分组过滤：
  //   null    -> 除「技能」「MCP」外的全部分组（工具 Tab）
  //   'skill' -> 仅技能分组
  //   'mcp'   -> 仅 MCP 分组
  function alWorkConfigFields(prefix, scope) {
    var searchLabel = prefix === 'skill' ? '搜索技能' : prefix === 'mcp' ? '搜索 MCP 工具' : '搜索工具';
    var hint;
    if (prefix === 'skill') hint = '勾选=启用该技能（继承 worker）；取消勾选=在当前节点禁用该技能。';
    else if (prefix === 'mcp') hint = '勾选=启用该 MCP 工具（继承 worker）；取消勾选=在当前节点禁用该 MCP 工具。';
    else hint = '勾选=启用该工具（继承 worker）；取消勾选=在当前节点禁用该工具。';
    return '<div class="form-group"><label>' + searchLabel + '</label><input type="text" id="alWorkToolsSearch_' + prefix + '" class="input" placeholder="输入名称 / 说明过滤…"></div>' +
      '<div class="al-hint">' + hint + '</div>' +
      '<div id="alWorkToolsList_' + prefix + '" class="al-tools-list"><div class="al-tools-loading">加载工具清单…</div></div>';
  }
  function alBindWorkConfig(m, obj, prefix, scope) {
    var cfgKey = scope === 'skill' ? 'skills' : scope === 'mcp' ? 'mcp' : 'tools';
    var sectionObj = ((obj || {})[cfgKey]) || {};
    var useSelected = Array.isArray(sectionObj.selected);
    var checkSet = {};
    if (useSelected) {
      (Array.isArray(sectionObj.selected) ? sectionObj.selected : []).forEach(function (n) { if (n) checkSet[n] = true; });
    } else {
      (Array.isArray(sectionObj.disabled) ? sectionObj.disabled : []).forEach(function (n) { if (n) checkSet[n] = true; });
    }
    var listEl = m.body.querySelector('#alWorkToolsList_' + prefix);
    var searchEl = m.body.querySelector('#alWorkToolsSearch_' + prefix);
    function render(tools) {
      if (!tools || !tools.length) { listEl.innerHTML = '<div class="al-tools-empty">暂无可配置工具</div>'; return; }
      // 按 scope 过滤分组。
      var scoped = tools.filter(function (t) {
        var g = t.group || '';
        if (scope === 'skill') return g === 'skill';
        if (scope === 'mcp') return g === 'mcp';
        return g !== 'skill' && g !== 'mcp';
      });
      if (!scoped.length) {
        listEl.innerHTML = '<div class="al-tools-empty">' + (scope === 'skill' ? '暂无可配置技能' : scope === 'mcp' ? '暂无可配置 MCP 工具' : '暂无可配置工具') + '</div>';
        m._workConfigRendered = true;
        return;
      }
      // 按 group 分组。
      var groups = {};
      scoped.forEach(function (t) {
        var g = t.group || '';
        if (!groups[g]) groups[g] = [];
        groups[g].push(t);
      });
      var html = '';
      Object.keys(groups).sort(function (a, b) { return alToolGroupOrder(a) - alToolGroupOrder(b); }).forEach(function (g) {
        var items = groups[g];
        var isChecked = function (name) { return useSelected ? !!checkSet[name] : !checkSet[name]; };
        var groupChecked = items.every(function (t) { return isChecked(t.name); });
        html += '<div class="al-tool-group" data-group="' + esc(g) + '" data-group-label="' + esc(alToolGroupLabel(g)) + '" data-collapsed="0" data-user-collapsed="0">' +
          '<div class="al-tool-group-title" title="点击折叠/展开该分类">' +
            '<span class="al-tool-group-toggle-icon">▾</span>' +
            '<span class="al-tool-group-dot"></span>' +
            '<span class="al-tool-group-name">' + esc(alToolGroupLabel(g)) + '</span>' +
            '<label class="al-tool-group-all"><input type="checkbox" class="al-tool-group-toggle"' + (groupChecked ? ' checked' : '') + '> 全选</label>' +
          '</div>' +
          '<div class="al-tool-items">';
        items.forEach(function (t) {
          var checked = isChecked(t.name);
          html += '<label class="al-tool-item" title="' + esc(t.description || '') + '">' +
            '<input type="checkbox" class="al-tool-checkbox-input" value="' + esc(t.name) + '"' + (checked ? ' checked' : '') + ' data-tool-name="' + esc(t.name) + '">' +
            '<div class="al-tool-info">' +
              '<div class="al-tool-name">' + esc(t.name) + '</div>' +
              '<div class="al-tool-desc">' + esc(alTrimToolDesc(t.description || '')) + '</div>' +
            '</div>' +
            '</label>';
        });
        html += '</div></div>';
      });
      listEl.innerHTML = html;
      // 绑定全选/全不选。
      listEl.querySelectorAll('.al-tool-group-toggle').forEach(function (toggle) {
        toggle.addEventListener('change', function () {
          var wrap = toggle.closest('.al-tool-group');
          wrap.querySelectorAll('.al-tool-checkbox-input').forEach(function (cb) { cb.checked = toggle.checked; });
        });
      });
      // 绑定单个选择时更新 group 全选状态。
      listEl.querySelectorAll('.al-tool-checkbox-input').forEach(function (cb) {
        cb.addEventListener('change', function () {
          var wrap = cb.closest('.al-tool-group');
          var all = wrap.querySelectorAll('.al-tool-checkbox-input');
          var checked = wrap.querySelectorAll('.al-tool-checkbox-input:checked');
          var groupToggle = wrap.querySelector('.al-tool-group-toggle');
          groupToggle.checked = all.length > 0 && all.length === checked.length;
        });
      });
      // 绑定分类折叠/展开：点击标题（除「全选」区域）切换，并记录用户折叠偏好。
      listEl.querySelectorAll('.al-tool-group-title').forEach(function (title) {
        title.addEventListener('click', function (e) {
          if (e.target.closest('.al-tool-group-all')) return;
          var wrap = title.closest('.al-tool-group');
          var collapsed = wrap.classList.toggle('collapsed');
          wrap.setAttribute('data-collapsed', collapsed ? '1' : '0');
          wrap.setAttribute('data-user-collapsed', collapsed ? '1' : '0');
          var icon = title.querySelector('.al-tool-group-toggle-icon');
          if (icon) icon.textContent = collapsed ? '▸' : '▾';
        });
      });
      m._workConfigRendered = true;
    }
    alLoadTools().then(render).catch(function (e) {
      listEl.innerHTML = '<div class="al-tools-empty">加载工具清单失败' + (e && e.message ? '：' + e.message : '') + '</div>';
    });
    // 搜索过滤。搜索时自动展开所有分组，确保命中项可见；清空时恢复用户折叠状态。
    if (searchEl) {
      searchEl.addEventListener('input', function () {
        var kw = (searchEl.value || '').trim().toLowerCase();
        if (kw) {
          listEl.querySelectorAll('.al-tool-group').forEach(function (gEl) {
            gEl.classList.remove('collapsed');
            gEl.setAttribute('data-collapsed', '0');
            var icon = gEl.querySelector('.al-tool-group-toggle-icon');
            if (icon) icon.textContent = '▾';
          });
        } else {
          listEl.querySelectorAll('.al-tool-group').forEach(function (gEl) {
            var userCollapsed = gEl.getAttribute('data-user-collapsed') === '1';
            if (userCollapsed) { gEl.classList.add('collapsed'); gEl.setAttribute('data-collapsed', '1'); }
            else { gEl.classList.remove('collapsed'); gEl.setAttribute('data-collapsed', '0'); }
            var icon = gEl.querySelector('.al-tool-group-toggle-icon');
            if (icon) icon.textContent = userCollapsed ? '▸' : '▾';
            gEl.querySelectorAll('.al-tool-item').forEach(function (el) { el.style.display = ''; });
          });
        }
        listEl.querySelectorAll('.al-tool-item').forEach(function (el) {
          var name = (el.querySelector('.al-tool-name').textContent || '').toLowerCase();
          var desc = (el.querySelector('.al-tool-desc').textContent || '').toLowerCase();
          var groupEl = el.closest('.al-tool-group');
          var group = (groupEl.getAttribute('data-group') || '').toLowerCase();
          var groupLabel = (groupEl.getAttribute('data-group-label') || '').toLowerCase();
          var visible = !kw || name.indexOf(kw) !== -1 || desc.indexOf(kw) !== -1 || group.indexOf(kw) !== -1 || groupLabel.indexOf(kw) !== -1;
          el.style.display = visible ? '' : 'none';
          // 过滤后若分组下没有可见项则隐藏整个分组。
          groupEl.style.display = Array.from(groupEl.querySelectorAll('.al-tool-item')).some(function (x) { return x.style.display !== 'none'; }) ? '' : 'none';
        });
      });
    }
  }
  function alReadWorkConfig(m) {
    // 基座：节点继承的 workConfig（已含 worker 的工具禁用与运行参数），保存时只覆盖被改动的部分。
    var rawObj = {};
    try { rawObj = JSON.parse(JSON.stringify(m._workConfigOriginal || {})); } catch (e) { rawObj = {}; }
    if (!rawObj || typeof rawObj !== 'object' || Array.isArray(rawObj)) rawObj = {};

    // 1) 友好表单（「参数」Tab）里被改动的运行参数覆盖基座（仅写差异，继承项不落地）。
    var friendly = alReadWorkConfigParams(m);
    Object.keys(friendly).forEach(function (k) { rawObj[k] = friendly[k]; });

    // 2) 工具/技能/MCP 三个 Tab：根据原配置语义写回。
    //    原配置使用 selected 白名单（如 E2E 节点）→ 写回 selected；否则写回 disabled。
    //    若工具清单尚未渲染完成，跳过工具覆盖，避免把继承的配置误清空。
    if (m._workConfigRendered) {
      ['param', 'skill', 'mcp'].forEach(function (p) {
        var key = p === 'param' ? 'tools' : p === 'skill' ? 'skills' : 'mcp';
        var sectionOriginal = ((m._workConfigOriginal || {})[key]) || {};
        var useSelected = Array.isArray(sectionOriginal.selected);
        var list = [];
        m.body.querySelectorAll('#alWorkToolsList_' + p + ' .al-tool-checkbox-input').forEach(function (cb) {
          var name = cb.getAttribute('data-tool-name') || cb.value;
          if (!name) return;
          if (useSelected) {
            if (cb.checked) list.push(name);
          } else {
            if (!cb.checked) list.push(name);
          }
        });
        rawObj[key] = rawObj[key] || {};
        if (useSelected) {
          if (list.length) rawObj[key].selected = list;
          else rawObj[key].selected = [];
          if (rawObj[key].disabled !== undefined) delete rawObj[key].disabled;
        } else {
          if (list.length) rawObj[key].disabled = list;
          else if (rawObj[key].disabled !== undefined) delete rawObj[key].disabled;
        }
        if (rawObj[key].enabled !== undefined) delete rawObj[key].enabled;
        if (!Object.keys(rawObj[key]).length) delete rawObj[key];
      });
    }

    if (!Object.keys(rawObj).length) return {};
    return rawObj;
  }

  function alReadWorkConfigParams(m) {
    if (!m._paramsRendered || !m._paramsSchema) return {};
    var out = {};
    var values = m._paramsValues || {};
    var workerConfig = m._paramsWorkerConfig || {};
    m._paramsSchema.forEach(function (f) {
      if (['tools', 'skills', 'mcp'].indexOf(f.name) !== -1) return;
      var el = m.body.querySelector('#alCfg_' + f.name);
      if (!el) return;
      var baseVal = (workerConfig[f.name] !== undefined) ? workerConfig[f.name] : values[f.name];
      if (baseVal === undefined || baseVal === null) baseVal = f.def;
      var v;
      if (f.type === 'bool') {
        v = el.checked;
      } else if (f.type === 'float') {
        v = parseFloat(el.value);
      } else if (f.type === 'int' || f.type === 'long') {
        v = parseInt(el.value, 10);
      } else {
        v = el.value;
      }
      if (v === '' || v === null || v === undefined) return;
      if (f.type !== 'bool' && isNaN(v)) return;
      if (v !== baseVal) out[f.name] = v;
    });
    return out;
  }

  // 分支条件结构化表单：default + 规则列表。nodeType 为 'intent' 时按「意图分流」口径渲染。
  function alNodeOptions(nodes, selected) {
    var html = '<option value="">（未选择）</option>';
    (nodes || []).forEach(function (nd) {
      html += '<option value="' + esc(nd.id) + '"' + (nd.id === selected ? ' selected' : '') + '>' + esc(alNodeLabel(nd.type) + ' · ' + (nd.taskDesc || nd.id)) + '</option>';
    });
    return html;
  }
  // 规则类型 → 值字段名 / 输入框占位文案（与后端 services/engine.go branchRule 一一对应）。
  var AL_RULE_VAL_ATTR = { judge: 'verdict', score: 'min', output: 'contains', e2e: 'verdict', intent: 'is', toolcalls: 'when', steps: 'when', count: 'max' };
  var AL_RULE_PLACEHOLDER = { score: '最低分', output: '包含子串', intent: '意图标签，如 咨询 / 下单 / 修复', count: '阈值 N' };
  // 数值型规则值（读取时 parseInt/parseFloat）。
  var AL_RULE_NUM_ATTR = { score: 1, count: 1 };
  // 枚举型规则值 → 候选项：渲染成下拉框，避免手输错拼写导致规则永不命中。
  var AL_RULE_OPTIONS = {
    judge: ['pass', 'fail', 'skip'],
    e2e: ['pass', 'fail', 'skip'],
    toolcalls: ['any', 'none'],
    steps: ['pending', 'done']
  };
  var AL_RULE_OPTION_LABEL = {
    pass: '通过 pass', fail: '不通过 fail', skip: '不适用 skip',
    any: '有工具调用 any', none: '无工具调用 none',
    pending: '还有待办步骤 pending', done: '队列已跑完 done'
  };
  // count 规则的四个附加字段取值（of=数什么、op=比较符、verdict=只统计哪类判定）。
  var AL_RULE_COUNT_OF = { exec: '执行次数', attempts: '失败次数', streak: '连续通过', turns: '讨论轮次' };
  var AL_RULE_COUNT_OP = { lt: '<', le: '≤', gt: '>', ge: '≥', eq: '=' };
  var AL_RULE_TYPE_LABEL = {
    judge: '判定(judge)', score: '分数(score)', output: '输出包含(output)', toolcalls: '工具调用(toolcalls)',
    e2e: 'E2E测试(e2e)', intent: '意图(intent)', steps: '计划步骤(steps)', count: '次数阈值(count)', always: '无条件(always)'
  };
  var AL_RULE_TYPE_ORDER = ['judge', 'score', 'output', 'toolcalls', 'e2e', 'intent', 'steps', 'count', 'always'];

  // 规则行的「值」控件：枚举型用下拉，always 禁用，其余文本/数字输入。
  function alRuleValueHTML(type, rule) {
    if (type === 'always') {
      return '<input type="text" class="input al-rule-value" value="" placeholder="无需填写" disabled>';
    }
    var opts = AL_RULE_OPTIONS[type];
    if (opts) {
      var cur = rule[AL_RULE_VAL_ATTR[type]] || opts[0];
      var h = '<select class="input al-rule-value">';
      opts.forEach(function (o) {
        h += '<option value="' + o + '"' + (o === cur ? ' selected' : '') + '>' + esc(AL_RULE_OPTION_LABEL[o] || o) + '</option>';
      });
      return h + '</select>';
    }
    var attr = AL_RULE_VAL_ATTR[type] || '';
    return '<input type="' + (AL_RULE_NUM_ATTR[type] ? 'number' : 'text') + '" class="input al-rule-value"' +
      (type === 'count' ? ' min="0"' : '') + ' value="' + esc(rule[attr] == null ? '' : rule[attr]) + '"' +
      ' placeholder="' + (AL_RULE_PLACEHOLDER[type] || '无需填写') + '">';
  }

  // count 规则的附加字段行（数什么 / 比较符 / 统计哪个节点 / 只统计哪类判定）。
  function alRuleExtraHTML(type, rule, nodes) {
    if (type !== 'count') return '';
    function sel(cls, map, cur, head) {
      var h = '<select class="input ' + cls + '">';
      if (head) h += '<option value="">' + esc(head) + '</option>';
      Object.keys(map).forEach(function (k) {
        h += '<option value="' + k + '"' + (k === cur ? ' selected' : '') + '>' + esc(map[k]) + '</option>';
      });
      return h + '</select>';
    }
    return '<div class="al-rule-extra">' +
      '<span class="al-rule-extra-k">统计</span>' + sel('al-rule-count-of', AL_RULE_COUNT_OF, rule.of || 'exec') +
      '<span class="al-rule-extra-k">比较</span>' + sel('al-rule-count-op', AL_RULE_COUNT_OP, rule.op || 'lt') +
      '<span class="al-rule-extra-k">对象</span><select class="input al-rule-count-node">' + alNodeOptions(nodes, rule.node || '') + '</select>' +
      '<span class="al-rule-extra-k">仅判</span>' +
        '<select class="input al-rule-count-verdict">' +
          '<option value=""' + (!rule.verdict ? ' selected' : '') + '>不限</option>' +
          '<option value="pass"' + (rule.verdict === 'pass' ? ' selected' : '') + '>仅通过</option>' +
          '<option value="fail"' + (rule.verdict === 'fail' ? ' selected' : '') + '>仅不通过</option>' +
        '</select>' +
      '<span class="al-rule-extra-hint">对象留空：执行次数按本分支节点自身，失败次数汇总所有判定节点（连续通过须显式选择）。</span>' +
    '</div>';
  }

  // 单条规则行的内部结构（第一行：类型 / 值 / 走向 / 删除；第二行：count 附加字段）。
  function alRuleRowInner(rule, nodes) {
    rule = rule || {};
    var type = rule.type || 'judge';
    var opts = '';
    AL_RULE_TYPE_ORDER.forEach(function (t) {
      opts += '<option value="' + t + '"' + (t === type ? ' selected' : '') + '>' + esc(AL_RULE_TYPE_LABEL[t]) + '</option>';
    });
    return '<div class="al-rule-line">' +
      '<select class="input al-rule-type">' + opts + '</select>' +
      alRuleValueHTML(type, rule) +
      '<select class="input al-rule-to">' + alNodeOptions(nodes, rule.to || '') + '</select>' +
      '<button type="button" class="btn danger tiny al-rule-del">删除</button>' +
      '</div>' + alRuleExtraHTML(type, rule, nodes);
  }

  // 规则的中文短标签（连线徽标与节点卡片共用；语义与后端 engine.go matchRule 一致）。
  function alRuleShortLabel(r) {
    r = r || {};
    var type = r.type || 'judge';
    if (type === 'toolcalls') return r.when === 'none' ? '无工具' : '有工具';
    if (type === 'steps') return '步骤' + (r.when === 'done' ? '已跑完' : '有待办');
    if (type === 'count') {
      // 与后端 engine.go countRuleLabel 同款写法：执行轮<3 / 失败轮<3 / 连过轮≥2 / 讨论轮<8。
      var unit = { exec: '执行', attempts: '失败', streak: '连过', turns: '讨论' }[r.of] || '执行';
      var s = unit + '轮' + (AL_RULE_COUNT_OP[r.op] || '<') + (r.max == null ? 0 : r.max);
      if (r.verdict) s += '·仅' + r.verdict;
      return s;
    }
    var map = { judge: '判定', score: '分数', output: '输出', e2e: 'E2E测试', intent: '意图', always: '无条件' };
    var label = map[type] || type || '规则';
    var v = r.verdict || r.min || r.contains || r.is || '';
    return v ? label + ':' + v : label;
  }

  function alBranchRuleHTML(rule, idx, nodes, nodeType) {
    // intent 节点的规则默认即为 intent（其候选标签集来自这些规则）。
    var r = rule || {};
    if (!r.type && nodeType === 'intent') r = { type: 'intent', is: r.is || '', to: r.to || '' };
    return '<div class="al-rule-item" data-rule-idx="' + idx + '">' + alRuleRowInner(r, nodes) + '</div>';
  }
  var AL_RULE_HINT_BRANCH = '规则类型：judge=判定结果(pass/fail/skip)；score=分数≥阈值；output=输出包含子串；toolcalls=有无工具调用；e2e=E2E测试结果；intent=上游意图分类标签；steps=计划队列还有待办(pending)/已跑完(done)；count=执行/失败/连过/讨论轮次阈值；always=无条件命中。skip 表示「本次评估不适用」，不会触发修复回环。规则按顺序取首条命中，因此「回炉重做」的边要排在「结束」的边之前。未命中任何规则时走「默认走向」。';
  var AL_RULE_HINT_INTENT = '每条「意图(intent)」规则的标签既是本节点的候选分类集，也是路由条件（分类域即路由域，无需两处配置）。未命中任何意图时走「默认走向」；未配置意图规则则本节点不调用模型、直接透传上游产出。';
  function alBranchCondFields(obj, nodes, nodeType) {
    obj = obj || {};
    var isIntent = nodeType === 'intent';
    var defaultTo = obj.default || '';
    var rules = Array.isArray(obj.rules) ? obj.rules : [];
    var html = '<div class="form-group"><label>默认走向(default)</label><select id="alBranchDefault" class="input">' + alNodeOptions(nodes, defaultTo) + '</select></div>' +
      '<div class="al-section-title" id="alRulesTitle">' + (isIntent ? '意图规则（按顺序匹配首条）' : '分支规则（按顺序匹配首条）') + '</div>' +
      '<div class="al-rule-list" id="alBranchRules">';
    rules.forEach(function (r, i) { html += alBranchRuleHTML(r, i, nodes, nodeType); });
    html += '</div>' +
      '<button type="button" class="btn ghost tiny" id="alBranchAddRule">+ 添加规则</button>' +
      '<div class="al-hint" id="alRulesHint">' + (isIntent ? AL_RULE_HINT_INTENT : AL_RULE_HINT_BRANCH) + '</div>';
    return html;
  }
  function alBindBranchCond(m, nodes, nodeType) {
    function reindex() {
      m.body.querySelectorAll('#alBranchRules .al-rule-item').forEach(function (el, i) { el.setAttribute('data-rule-idx', i); });
    }
    function liveType() {
      var sel = m.body.querySelector('#alNodeType');
      return sel ? sel.value : nodeType;
    }
    function addRule() {
      var wrap = m.body.querySelector('#alBranchRules');
      var div = document.createElement('div');
      div.innerHTML = alBranchRuleHTML({}, wrap.children.length, nodes, liveType());
      wrap.appendChild(div.firstElementChild);
      bindOne(wrap.lastElementChild);
      reindex();
    }
    function bindOne(el) {
      var typeSel = el.querySelector('.al-rule-type');
      typeSel.addEventListener('change', function () {
        // 换类型时整行重绘：值控件（下拉/数字/文本）与 count 附加字段随类型不同。
        var to = el.querySelector('.al-rule-to').value;
        el.innerHTML = alRuleRowInner({ type: typeSel.value, to: to }, nodes);
        bindOne(el);
      });
      el.querySelector('.al-rule-del').addEventListener('click', function () { el.parentNode.removeChild(el); reindex(); });
    }
    m.body.querySelectorAll('#alBranchRules .al-rule-item').forEach(bindOne);
    var addBtn = m.body.querySelector('#alBranchAddRule');
    if (addBtn) addBtn.addEventListener('click', addRule);
  }
  // 读取单行规则为对象（供 alReadBranchCond 汇总，也在换类型时用来保留走向）。
  function alReadRuleItem(el) {
    var type = el.querySelector('.al-rule-type').value;
    var rule = { type: type };
    var toEl = el.querySelector('.al-rule-to');
    if (toEl) rule.to = toEl.value;
    var valEl = el.querySelector('.al-rule-value');
    var attr = AL_RULE_VAL_ATTR[type];
    if (type !== 'always' && valEl && attr) {
      var v = String(valEl.value == null ? '' : valEl.value).trim();
      if (v !== '') rule[attr] = AL_RULE_NUM_ATTR[type] ? (type === 'count' ? parseInt(v, 10) : parseFloat(v)) : v;
    }
    if (type === 'count') {
      var get = function (sel) { var e = el.querySelector(sel); return e ? e.value : ''; };
      rule.of = get('.al-rule-count-of') || 'exec';
      rule.op = get('.al-rule-count-op') || 'lt';
      var nd = get('.al-rule-count-node'); if (nd) rule.node = nd;
      var vd = get('.al-rule-count-verdict'); if (vd) rule.verdict = vd;
    }
    return rule;
  }
  function alReadBranchCond(m) {
    var defaultTo = m.body.querySelector('#alBranchDefault').value;
    var rules = [];
    m.body.querySelectorAll('#alBranchRules .al-rule-item').forEach(function (el) {
      var rule = alReadRuleItem(el);
      // 未选走向、或需要填值的规则留空 → 丢弃（避免存下一条永不命中的规则）。
      if (!rule.to) return;
      if (rule.type !== 'always' && AL_RULE_VAL_ATTR[rule.type] && !AL_RULE_OPTIONS[rule.type] && rule[AL_RULE_VAL_ATTR[rule.type]] === undefined) return;
      rules.push(rule);
    });
    var o = {};
    if (defaultTo) o.default = defaultTo;
    if (rules.length) o.rules = rules;
    return o;
  }

  // 节点「配置」Tab：按类型渲染各自 workConfig 的字段（与后端 nodes/{plan,summarize,compact,repl}.go
  // 的 workConfig 结构一一对应）。model 只有多角色讨论用的 speaker 与「禁用工具」开关。
  //
  // AL_CONFIG_TAB_TYPES 是这份名单的唯一出处：Tab 是否可见、点保存时是否读回 workConfig 都查它。
  // 两处各写一份 if 链时，漏掉的那个类型表现是「面板填得明明白白，保存下来什么也没有」——
  // 静默丢配置，且不会有任何报错（契约测试按此比对 alNodeConfigTab / alReadNodeConfig 的分支集）。
  var AL_CONFIG_TAB_TYPES = ['plan', 'summarize', 'compact', 'repl', 'model'];
  var AL_PLAN_MODE_OPTIONS = [
    { value: '', label: '自动（队列空时规划，之后只取下一步）' },
    { value: 'generate', label: 'generate（每次进入都重新规划整份清单）' },
    { value: 'queue', label: 'queue（不调模型，只取下一步）' },
    { value: 'replan', label: 'replan（每轮回环都修订剩余步骤）' }
  ];
  // 压缩节点可覆写的参数表。key 必须与后端 nodes/compact.go 的 compactOverrideKeys 一字不差
  // （契约测试双向核对：面板上出现后端不认的键 = 假旋钮；后端能认、面板没有 = 想调却调不了）。
  // label/量程与 worker 面板（config/aimgmt.go「上下文与工具」一节）同源，def 取
  // ai-default-specs.properties 的默认值——只用于把「留空时继承到什么」写在输入框占位上。
  var AL_COMPACT_FIELDS = [
    { key: 'contextTokenBudget', group: 'gate', kind: 'int', label: '上下文压缩触发预算', unit: 'token', def: 0, min: 0, step: 1000, ph: '0 = 按字符预算 ÷4 推导' },
    { key: 'contextCharBudget', group: 'gate', kind: 'int', label: '上下文字符预算', unit: '字符', def: 48000, min: 2000, step: 1000 },
    { key: 'contextCompactTriggerPercent', group: 'gate', kind: 'float', label: '压缩触发阈值（预算占比）', unit: '', def: 0.85, min: 0.1, step: 0.05 },
    { key: 'contextCompactEvery', group: 'gate', kind: 'int', label: '长任务上下文压缩间隔', unit: '轮', def: 8, min: 0, step: 1 },
    { key: 'contextCompactMinNewTokens', group: 'gate', kind: 'int', label: '周期压缩新增门槛', unit: 'token', def: 4000, min: 0, step: 500 },
    { key: 'contextCompactMinCompactableTokens', group: 'gate', kind: 'int', label: '最小可压 token 下限', unit: 'token', def: 5000, min: 0, step: 500 },
    { key: 'contextHeadProtect', group: 'craft', kind: 'int', label: '头部保护条数', unit: '条', def: 3, min: 0, step: 1 },
    { key: 'contextTailRatio', group: 'craft', kind: 'int', label: '尾部窗口占比', unit: '%', def: 16, min: 0, step: 1 },
    { key: 'contextToolResultMaxChars', group: 'craft', kind: 'int', label: '工具结果折叠阈值', unit: '字符', def: 4000, min: 0, step: 500 },
    { key: 'contextCompactMaxReductionRatio', group: 'craft', kind: 'float', label: '收缩护栏比例', unit: '', def: 0.8, min: 0.1, step: 0.05 }
  ];
  var AL_COMPACT_MODE_OPTIONS = [
    { value: 'auto', label: 'auto（到点才压：超阈值或到间隔）' },
    { value: 'force', label: 'force（无条件压一次）' },
    { value: 'detect', label: 'detect（只报水位，不动历史）' }
  ];
  function alCompactFieldId(key) { return 'alCp' + key.charAt(0).toUpperCase() + key.slice(1); }
  // 一组压缩参数：横向两列排布（十来个数字框竖着堆会把弹窗撑到看不见底）。
  function alCompactGroupHTML(cfg, group, title) {
    var h = '<div class="al-section-title">' + esc(title) + '</div><div class="al-compact-grid">';
    AL_COMPACT_FIELDS.forEach(function (f) {
      if (f.group !== group) return;
      var v = cfg[f.key];
      var blank = v === undefined || v === null || v === '';
      h += alNumberField(alCompactFieldId(f.key), f.label + '(' + f.key + ')',
        blank ? undefined : v, f.min, f.step,
        f.ph || ('留空 = 全局 ' + f.def + (f.unit ? ' ' + f.unit : '')));
    });
    return h + '</div>';
  }
  function alNodeConfigTab(t, cfg) {
    cfg = cfg || {};
    if (t === 'plan') {
      return '<div class="al-section-title">规划队列</div>' +
        alSelectField('alCfgPlanMode', '规划模式(mode)', AL_PLAN_MODE_OPTIONS, cfg.mode || '', '自动') +
        alNumberField('alCfgMaxSteps', '步骤数上限(maxSteps)', cfg.maxSteps > 0 ? cfg.maxSteps : 8, 1, 1) +
        '<div class="al-hint">清单可枚举、可核对是 Plan-and-Execute 的前提：步数上限过大会让模型一次写出一堆无法验证的「步骤」。</div>' +
        '<div class="al-hint">进度由本节点持有的「队列 + 游标」决定，下游分支请用「计划步骤(steps)」规则选边，不要再让模型自己数。</div>';
    }
    if (t === 'summarize') {
      return '<div class="al-section-title">观察压缩</div>' +
        alSelectField('alCfgSumMode', '摘要模式(mode)', [
          { value: 'once', label: 'once（只压缩上游这一份产出）' },
          { value: 'rolling', label: 'rolling（并入本轮既有摘要，越滚越精炼）' }
        ], cfg.mode || 'once', 'once') +
        alNumberField('alCfgMaxChars', '目标长度上限(maxChars)', cfg.maxChars > 0 ? cfg.maxChars : 800, 100, 100) +
        alTextareaField('alCfgFocus', '摘要口径(focus)', cfg.focus || '', 2) +
        '<div class="al-hint">上游产出不足 1200 字且非 rolling 时直接透传，不消耗一次模型调用。</div>';
    }
    if (t === 'compact') {
      return '<div class="al-section-title">压缩方式</div>' +
        alSelectField('alCfgCompactMode', '压缩方式(mode)', AL_COMPACT_MODE_OPTIONS, cfg.mode || 'auto') +
        '<div class="al-hint">auto：与模型节点每轮调用前的自动护栏是同一套判据（不挂本节点，自动压缩也照旧发生），只有「超阈值」或「到间隔且确有新增」才压。<br>' +
        'force：跳过冷却与判据、明确压一次，但仍受「最小可压 token 下限」保护——几十条消息的会话没有可压内容。<br>' +
        'detect：只报水位（当前估算 token / 触发阈值），判据成立也不动手，且不留任何轮次记账——自动压缩的节奏和没挂本节点时一模一样。</div>' +
        alCompactGroupHTML(cfg, 'gate', '触发条件（留空 = 继承全局）') +
        alCompactGroupHTML(cfg, 'craft', '压缩口径与护栏（留空 = 继承全局）') +
        '<div class="al-hint">本节点压的是「会话历史」而不是节点之间传的那份输出：上游产出仍原样流向下游，只是下游模型看到的消息变短了。想压某一份产出请用「观察摘要」节点。</div>' +
        '<div class="al-hint">压缩模式（fullreplace / headtail）与摘要器输入预算取全局配置；本节点填的每一项都会原样回显在运行报告的 effective 里，填了不生效即是缺陷。</div>';
    }
    if (t === 'repl') {
      return '<div class="al-section-title">常驻内核</div>' +
        alSelectField('alCfgKernel', '内核(kernel)', [
          { value: 'node', label: 'Node.js（vm 沙箱，跨轮共享变量）' },
          { value: 'python', label: 'Python（需本机 python3 可用）' }
        ], cfg.kernel || 'node', 'node') +
        alNumberField('alCfgTimeoutMs', '单次执行上限毫秒(timeoutMs)', cfg.timeoutMs > 0 ? cfg.timeoutMs : 30000, 1000, 1000) +
        '<div class="form-group"><label class="switch"><input type="checkbox" id="alCfgWhole" ' + (cfg.wholeOutputAsCode ? 'checked' : '') + '> 把上游整段输出当代码（不找 ``` 围栏）</label></div>' +
        alSelectField('alCfgLang', '整段代码的语言(language)', [
          { value: '', label: '按内核设置' },
          { value: 'js', label: 'js / node' },
          { value: 'python', label: 'python' }
        ], cfg.language || '', '按内核设置') +
        '<div class="al-hint">超时或通信异常会强杀并重启内核，命名空间随之丢失。内核不是安全边界，只用于可信代码。</div>';
    }
    if (t === 'model') {
      return '<div class="al-section-title">多角色讨论与工具开关</div>' +
        '<div class="form-group"><label>讨论角色(speaker)</label><input id="alCfgSpeaker" class="input" type="text" value="' + esc(cfg.speaker || '') + '" placeholder="留空 = 普通单角色节点"></div>' +
        '<div class="al-hint">填上角色名（如 提案者 / 批评者）后，本节点每次发言会登记进讨论轮次，并把「上一位是谁、现在轮到你」注入模型上下文——同一画布上多个 model 节点各填一个名字即构成多角色讨论（架构 6）。</div>' +
        '<div class="form-group"><label class="switch"><input type="checkbox" id="alCfgNoTools" ' + (cfg.tools && cfg.tools.enabled === false ? 'checked' : '') + '> 本节点禁用工具调用</label></div>' +
        '<div class="al-hint">CodeAct（架构 8）用：让模型只写代码、由 repl 节点执行，避免它退回逐个调用工具的老路。</div>';
    }
    return '';
  }
  // 读取「配置」Tab 并与原有 workConfig 合并（只改动本类型关心的键，其余原样保留）。
  function alReadNodeConfig(m, t, base) {
    var o = {};
    Object.keys(base || {}).forEach(function (k) { o[k] = base[k]; });
    function num(id, dft) { var v = parseInt(val(m, id), 10); return isNaN(v) || v <= 0 ? dft : v; }
    if (t === 'plan') {
      o.mode = val(m, 'alCfgPlanMode');
      o.maxSteps = num('alCfgMaxSteps', 8);
    } else if (t === 'summarize') {
      o.mode = val(m, 'alCfgSumMode') || 'once';
      o.maxChars = num('alCfgMaxChars', 800);
      var focus = val(m, 'alCfgFocus').trim();
      if (focus) o.focus = focus; else delete o.focus;
    } else if (t === 'compact') {
      o.mode = val(m, 'alCfgCompactMode') || 'auto';
      AL_COMPACT_FIELDS.forEach(function (f) {
        var raw = val(m, alCompactFieldId(f.key)).trim();
        // 留空必须整个键不发：发 0 会把「继承全局」变成「关掉这道护栏」（如 tokenBudget=0 = 压缩总开关关闭）。
        if (raw === '') { delete o[f.key]; return; }
        var n = f.kind === 'float' ? parseFloat(raw) : parseInt(raw, 10);
        if (isNaN(n)) { delete o[f.key]; return; }
        o[f.key] = n;
      });
    } else if (t === 'repl') {
      o.kernel = val(m, 'alCfgKernel') || 'node';
      o.timeoutMs = num('alCfgTimeoutMs', 30000);
      var wholeEl = m.body.querySelector('#alCfgWhole');
      o.wholeOutputAsCode = !!(wholeEl && wholeEl.checked);
      var lang = val(m, 'alCfgLang');
      if (o.wholeOutputAsCode && lang) o.language = lang; else delete o.language;
    } else if (t === 'model') {
      var sp = val(m, 'alCfgSpeaker').trim();
      if (sp) o.speaker = sp; else delete o.speaker;
      var noToolsEl = m.body.querySelector('#alCfgNoTools');
      var noTools = !!(noToolsEl && noToolsEl.checked);
      if (noTools || (o.tools && o.tools.enabled === false)) {
        var tools = {};
        Object.keys(o.tools || {}).forEach(function (k) { tools[k] = o.tools[k]; });
        tools.enabled = !noTools;
        o.tools = tools;
      }
    }
    return o;
  }

  function alOpenNodeModal(preset, pos) {
    var editing = !!(preset && preset.id);
    var n = preset || {};
    var w = (typeof S !== 'undefined' && S && S.worker) ? S.worker : null;
    var workerConfig = alSafeObj((w && (w.config || w.worker_config)) || {});
    if (!editing) {
      // 新建节点：模型/工具/技能/MCP/运行参数、以及判定的审查模型统一继承 worker 配置；
      // 仅保留系统提示词/工作模式作为可选覆写。
      if (w) {
        if (!n.workSystemPrompt) n.workSystemPrompt = w.systemPrompt || '';
        if (!n.workMode) n.workMode = w.mode || '';
      }
    }
    var type = n.type || 'model';
    var workCfgObj = alSafeObj(n.workConfig);
    // E2E 测试节点默认使用工具白名单：首次编辑/新建且未配置 tools 时，自动选中 E2E 默认工具集。
    if (type === 'e2e' && (!workCfgObj.tools || Object.keys(workCfgObj.tools).length === 0)) {
      workCfgObj.tools = { enabled: true, selected: AL_E2E_DEFAULT_TOOLS.slice() };
    }
    var branchCondObj = alSafeObj(n.branchCond);
    var allNodes = (_alLoop && _alLoop.nodes) || [];

    var typeSel = '<div class="form-group"><label>节点类型</label><select id="alNodeType" class="input">';
    AL_PALETTE.forEach(function (t) { typeSel += '<option value="' + t + '"' + (t === type ? ' selected' : '') + '>' + alNodeLabel(t) + '</option>'; });
    typeSel += '</select></div>';
    var commonTab = typeSel + alTextareaField('alNodeTask', '任务说明(taskDesc)', n.taskDesc || '', 2);

    var roleTab =
      '<div class="al-section-title">角色与提示词</div>' +
      '<div class="al-hint">模型 / 工具 / 技能 / MCP / 运行参数统一继承 worker 配置，不在节点单独配置。</div>' +
      alTextareaField('alWorkSystemPrompt', '系统提示词覆写(workSystemPrompt)', n.workSystemPrompt || '', 2) +
      alSelectField('alWorkMode', '工作模式(workMode)', AL_WORK_MODE_OPTIONS, n.workMode || '', '继承 worker 默认');

    var judgeTab =
      '<div class="al-section-title">判定阈值</div>' +
      alNumberField('alPassScore', '通过分数线(0-100)', n.passScore || 0, 0, 1) +
      '<div class="al-hint">0 表示完全听模型判定；>0 时模型虽判通过但分数不达标仍判不通过，驱动分支回环重生成。</div>' +
      '<div class="form-group"><label class="switch"><input type="checkbox" id="alEnableReflect" ' + (n.enableReflect ? 'checked' : '') + '> 启用二次校验（基于 worker 模型复核）</label></div>' +
      '<div class="al-hint">判定与模型 / 工具节点一样统一使用 worker 的模型与提示词，节点不再单独配置审查模型；原「反思角色 / 反思提示词 / 反思模型」独立配置已移除。</div>';

    var branchTab = alBranchCondFields(branchCondObj, allNodes, type);
    // 节点专属 workConfig（切类型时由 updateTabs 重绘，见 #alNodeCfg）。
    var configTab = '<div id="alNodeCfg">' + alNodeConfigTab(type, workCfgObj) + '</div>';

    // 能力标签页：E2E 测试节点支持节点级工具 / 技能 / MCP 筛选。
    var capabilityTab =
      '<div class="al-section-title">节点级能力配置</div>' +
      '<div class="al-hint">以下工具 / 技能 / MCP 仅对本 E2E 测试节点生效；未声明的能力继承 worker 配置。</div>' +
      '<div class="al-cap-section"><div class="al-cap-subtitle">工具</div>' + alWorkConfigFields('param', null) + '</div>' +
      '<div class="al-cap-section"><div class="al-cap-subtitle">技能</div>' + alWorkConfigFields('skill', 'skill') + '</div>' +
      '<div class="al-cap-section"><div class="al-cap-subtitle">MCP</div>' + alWorkConfigFields('mcp', 'mcp') + '</div>';

    // 测试面板：已保存的节点可直接运行单节点测试，查看「提交了什么 / 返回了什么 / 流入下个节点什么」。
    var testTab =
      '<div class="al-test-box">' +
      (editing
        ? '<div class="form-group"><label>测试任务（task）</label>' +
          '<textarea id="alTestTask" class="input" rows="2" placeholder="输入一段测试任务，点击运行后从画布入口沿真实路由跑到本节点（不落库）"></textarea></div>' +
          '<button class="btn primary" id="alTestRun" type="button">运行测试</button>'
        : '<div class="al-test-hint">请先保存节点后再测试（测试需要节点已落库）。</div>') +
      '<div id="alTestResult" class="al-test-result"></div>' +
      '</div>';

    var tabs = [
      { id: 'basic', label: '基础', html: commonTab, active: true },
      { id: 'role', label: '角色', html: roleTab },
      { id: 'config', label: '配置', html: configTab },
      { id: 'capability', label: '能力', html: capabilityTab },
      { id: 'judge', label: '判定', html: judgeTab },
      { id: 'branch', label: type === 'intent' ? '意图分流' : '分支', html: branchTab },
      { id: 'help', label: '帮助', html: '<div id="alNodeHelp"></div>' },
      { id: 'test', label: '测试', html: testTab }
    ];

    var body = alTabsHTML(tabs);
    var m = alMakeModal(editing ? '编辑节点' : '新建节点', body, '保存');
    m.overlay.classList.add('rf-node-modal');
    alBindTabs(m);
    alBindNumberSteppers(m);
    alBindBranchCond(m, allNodes, type);
    m._workConfigOriginal = workCfgObj;
    alBindWorkConfig(m, workCfgObj, 'param', null);
    alBindWorkConfig(m, workCfgObj, 'skill', 'skill');
    alBindWorkConfig(m, workCfgObj, 'mcp', 'mcp');

    function updateTabs() {
      var t = m.body.querySelector('#alNodeType').value;
      var show = { basic: true, help: true, test: true };
      // 模型/工具/E2E/意图分流节点保留「角色」Tab（系统提示词/工作模式可选覆写）；
      // E2E 测试节点额外保留「能力」Tab，可单独配置本节点可见的工具 / 技能 / MCP。
      if (t === 'model' || t === 'tools' || t === 'e2e' || t === 'intent') {
        show.role = true;
      }
      // 「配置」Tab：见 AL_CONFIG_TAB_TYPES（名单与保存路径共用同一份，漏一项 = 面板填了不落库）。
      if (AL_CONFIG_TAB_TYPES.indexOf(t) >= 0) {
        show.config = true;
        var cfgEl = m.body.querySelector('#alNodeCfg');
        if (cfgEl) cfgEl.innerHTML = alNodeConfigTab(t, t === type ? workCfgObj : {});
      }
      if (t === 'e2e') {
        show.capability = true;
      }
      if (t === 'judge' || t === 'validate') {
        show.judge = true;
      } else if (t === 'branch' || t === 'intent') {
        show.branch = true;
      }
      // 切换类型时同步规则区的标题与提示（intent 节点按「意图规则」口径说明）。
      var isIntent = (t === 'intent');
      var rTitle = m.body.querySelector('#alRulesTitle');
      if (rTitle) rTitle.textContent = isIntent ? '意图规则（按顺序匹配首条）' : '分支规则（按顺序匹配首条）';
      var rHint = m.body.querySelector('#alRulesHint');
      if (rHint) rHint.textContent = isIntent ? AL_RULE_HINT_INTENT : AL_RULE_HINT_BRANCH;
      m.body.querySelectorAll('.al-tab').forEach(function (tab) {
        var id = tab.getAttribute('data-tab');
        tab.classList.toggle('hidden', !show[id]);
      });
      // 帮助 Tab 随节点类型刷新内容。
      var helpEl = m.body.querySelector('#alNodeHelp');
      if (helpEl) { helpEl.innerHTML = renderNodeHelp(t); }
      var activeTab = m.body.querySelector('.al-tab.active');
      if (activeTab && activeTab.classList.contains('hidden')) {
        var firstVisible = m.body.querySelector('.al-tab:not(.hidden)');
        if (firstVisible) {
          var id2 = firstVisible.getAttribute('data-tab');
          m.body.querySelectorAll('.al-tab').forEach(function (x) { x.classList.toggle('active', x.getAttribute('data-tab') === id2); });
          m.body.querySelectorAll('.al-tab-content').forEach(function (x) { x.classList.toggle('active', x.getAttribute('data-tab-panel') === id2); });
        }
      }
    }
    m.body.querySelector('#alNodeType').addEventListener('change', updateTabs);
    updateTabs();

    // 测试 Tab：运行单节点测试，查看「提交/返回/流入」三组 I/O。仅编辑已落库节点时按钮存在。
    var testRunBtn = m.body.querySelector('#alTestRun');
    if (testRunBtn) {
      testRunBtn.addEventListener('click', function () {
        var taskEl = m.body.querySelector('#alTestTask');
        var task = taskEl ? taskEl.value.trim() : '';
        if (!task) { toast('请先填写测试任务', 'warn'); return; }
        var resultEl = m.body.querySelector('#alTestResult');
        resultEl.innerHTML = '<div class="al-test-loading">测试运行中（不落库，仅追踪 I/O）…</div>';
        testRunBtn.disabled = true;
        api('POST', alBase() + '/nodes/' + encodeURIComponent(n.id) + '/test', { task: task })
          .then(function (res) {
            resultEl.innerHTML = renderTestResult(res);
          })
          .catch(function (e) {
            resultEl.innerHTML = '<div class="al-test-err">' + esc((e && e.message) || '测试失败') + '</div>';
          })
          .finally(function () { testRunBtn.disabled = false; });
      });
    }

    m.saveBtn.addEventListener('click', function () {
      var t = m.body.querySelector('#alNodeType').value;
      var payload = { type: t, taskDesc: val(m, 'alNodeTask') };
      if (pos) { payload.posX = pos.posX; payload.posY = pos.posY; }
      // 仅发送本节点类型实际消费过的字段。
      // 模型/工具节点：系统提示词/工作模式可选覆写，能力统一继承 worker。
      // E2E 测试节点：额外支持节点级能力配置（tools/skills/mcp 白名单/黑名单）。
      if (t === 'model' || t === 'tools' || t === 'e2e' || t === 'intent') {
        payload.workSystemPrompt = val(m, 'alWorkSystemPrompt');
        payload.workMode = val(m, 'alWorkMode');
      }
      if (t === 'e2e') {
        payload.workConfig = alReadWorkConfig(m);
      } else if (AL_CONFIG_TAB_TYPES.indexOf(t) >= 0) {
        payload.workConfig = alReadNodeConfig(m, t, workCfgObj);
      }
      if (t === 'judge' || t === 'validate') {
        payload.passScore = parseInt(val(m, 'alPassScore'), 10) || 0;
        var enableReflectEl = m.body.querySelector('#alEnableReflect');
        payload.enableReflect = enableReflectEl ? enableReflectEl.checked : false;
      } else if (t === 'branch' || t === 'intent') {
        payload.branchCond = JSON.stringify(alReadBranchCond(m));
      }
      var req;
      if (editing) req = api('PUT', alBase() + '/nodes/' + encodeURIComponent(n.id), payload);
      else req = api('POST', alBase() + '/nodes', payload);
      req.then(function () { m.close(); reloadAfterEdit(); }).catch(function (e) { toast((e && e.message) || '保存节点失败', 'err'); });
    });
    setTimeout(function () { var el = m.body.querySelector('#alNodeTask'); if (el) el.focus(); }, 30);
  }

  function reloadAfterEdit() {
    // 画布若开着，立即重载重绘（否则新建/编辑节点后画布不刷新，要重开才能看到）。
    if (typeof _alCanvasReload === 'function') { _alCanvasReload(); }
    loadAgentLoopRuns().catch(function () {});
  }

  // ---------- 运行 ----------
  // 注意：alRunLoop/alPollRun 是顶层函数（window.openAgentLoopRun 也会调用），
  // 但运行时高亮/状态都依赖画布弹窗内的闭包函数。通过 _alCtx 桥接，避免直接引用闭包作用域。
  function alOpenRunModal() {
    var body = '<div class="form-group"><label>任务（task）</label><textarea id="alRunTask" class="input" rows="3" placeholder="描述本次要做的任务…"></textarea></div>';
    var m = alMakeModal('运行 Agent Loop', body, '运行');
    m.saveBtn.addEventListener('click', function () {
      var task = m.body.querySelector('#alRunTask').value.trim();
      if (!task) { toast('请先填写任务', 'warn'); return; }
      m.close();
      alRunLoop(task);
    });
  }
  function alRunLoop(task) {
    api('POST', alBase() + '/run', { task: task }).then(function (run) {
      toast('已触发运行（后台执行，可随时停止）', 'ok');
      alPollRun(run.id);
    }).catch(function (e) {
      // 后端校验未通过会返回错误：直接提示并打开校验面板。
      toast((e && e.message) || '触发运行失败', 'err');
      if (_alCtx && _alCtx.validateLoop) _alCtx.validateLoop();
    });
  }
  function alPollRun(rid) {
    if (!_alCtx) return;
    var C = _alCtx;
    _alRunningRunId = rid;
    C.updateRunStatus('运行中…', true);
    if (_alPollTimer) clearInterval(_alPollTimer);
    _alPollTimer = setInterval(function () {
      api('GET', alBase() + '/runs/' + encodeURIComponent(rid)).then(function (d) {
        // 实时高亮当前已执行的节点。
        C.highlightRunNodes(d);
        if (d.status === 'running') return;
        clearInterval(_alPollTimer); _alPollTimer = null;
        _alRunningRunId = null; C.updateRunStatus('', false); C.clearRunHighlight();
        alOpenRunDetail(d);
        loadAgentLoopRuns().catch(function () {});
      }).catch(function () {
        clearInterval(_alPollTimer); _alPollTimer = null;
        _alRunningRunId = null; C.updateRunStatus('', false); C.clearRunHighlight();
      });
    }, 800);
  }
  // 树形折叠项（一级：节点）
  function alTreeNode(title, badgeHtml, childrenHtml, defaultOpen) {
    var open = defaultOpen ? ' open' : '';
    var arrow = defaultOpen ? '▼' : '▶';
    return '<div class="al-tree-node' + open + '">' +
      '<div class="al-tree-head">' +
        '<span class="al-tree-arrow">' + arrow + '</span>' +
        '<span class="al-tree-title">' + title + '</span>' +
        badgeHtml +
      '</div>' +
      '<div class="al-tree-body">' + childrenHtml + '</div>' +
    '</div>';
  }

  // 树形折叠项（二级：分类）
  function alTreeSection(title, childrenHtml, defaultOpen) {
    var open = defaultOpen ? ' open' : '';
    var arrow = defaultOpen ? '▼' : '▶';
    return '<div class="al-tree-section' + open + '">' +
      '<div class="al-tree-section-head">' +
        '<span class="al-tree-arrow">' + arrow + '</span>' +
        '<span class="al-tree-title">' + title + '</span>' +
      '</div>' +
      '<div class="al-tree-section-body">' + childrenHtml + '</div>' +
    '</div>';
  }

  // 耗时计算
  function alDuration(nr) {
    if (!nr.startedAt || !nr.endedAt) return '';
    var ms = nr.endedAt - nr.startedAt;
    return ms + 'ms';
  }

  function alOpenRunDetail(d) {
    var html = '';
    html += '<div class="rf-run-head">';
    html += '<div>任务：' + esc(d.task || '') + '</div>';
    html += '<div>状态：' + alStatusBadge(d.status) + ' · 模式：' + esc(d.mode || '') + '</div>';
    if (d.errorMsg) html += '<div class="rf-err">错误：' + esc(d.errorMsg) + '</div>';
    html += '</div>';

    var maxIter = d.maxIterations || 0;
    var nrs = d.nodeRuns || [];
    html += '<div class="al-tree-root">';
    nrs.forEach(function (nr, idx) {
      var nodeLabel = alNodeLabel(nr.nodeType);
      var statusBadge = alStatusBadge(nr.status);
      var duration = alDuration(nr);
      var roundInfo = nr.round ? '轮数 ' + nr.round + '/' + maxIter : '';

      var badges = statusBadge;
      if (roundInfo) badges += ' <span class="rf-badge">' + roundInfo + '</span>';
      if (duration) badges += ' <span class="rf-badge">' + duration + '</span>';

      var rts = nr.roundTraces || [];
      var rt = rts[0] || {};
      var children = '';

      // 流入数据
      var inflowChildren = '';
      if (rt.submittedMessages) {
        var msgs = typeof rt.submittedMessages === 'string' ? JSON.parse(rt.submittedMessages) : rt.submittedMessages;
        inflowChildren += alTreeSection('提交消息（' + (msgs ? msgs.length : 0) + ' 条）',
          '<pre class="al-tree-pre">' + esc(JSON.stringify(msgs, null, 2)) + '</pre>', false);
      }
      if (nr.output) {
        inflowChildren += alTreeSection('上一节点输出',
          '<pre class="al-tree-pre">' + esc(nr.output) + '</pre>', false);
      }
      if (inflowChildren) {
        children += alTreeSection('流入数据（上游输入）', inflowChildren, false);
      }

      // 节点配置
      if (rt.submittedConfig) {
        var cfg = typeof rt.submittedConfig === 'string' ? JSON.parse(rt.submittedConfig) : rt.submittedConfig;
        children += alTreeSection('节点配置（模型/温度/工具）',
          '<pre class="al-tree-pre">' + esc(JSON.stringify(cfg, null, 2)) + '</pre>', false);
      }

      // 可用工具
      if (rt.submittedTools) {
        var tools = typeof rt.submittedTools === 'string' ? JSON.parse(rt.submittedTools) : rt.submittedTools;
        children += alTreeSection('可用工具（' + (tools ? tools.length : 0) + ' 个）',
          '<pre class="al-tree-pre">' + esc(JSON.stringify(tools, null, 2)) + '</pre>', false);
      }

      // 流出数据
      var outflowChildren = '';
      if (rt.returnedContent) {
        outflowChildren += alTreeSection('模型返回文本',
          '<pre class="al-tree-pre">' + esc(rt.returnedContent) + '</pre>', false);
      }
      if (rt.returnedToolCalls) {
        var calls = typeof rt.returnedToolCalls === 'string' ? JSON.parse(rt.returnedToolCalls) : rt.returnedToolCalls;
        outflowChildren += alTreeSection('工具调用请求（' + (calls ? calls.length : 0) + ' 次）',
          '<pre class="al-tree-pre">' + esc(JSON.stringify(calls, null, 2)) + '</pre>', false);
      }
      if (nr.judge) {
        outflowChildren += alTreeSection('判定结果',
          '<pre class="al-tree-pre">' + esc(JSON.stringify(nr.judge, null, 2)) + '</pre>', false);
      }
      if (outflowChildren) {
        children += alTreeSection('流出数据（本节点产出）', outflowChildren, false);
      }

      // 工具执行结果
      if (rt.toolsExecuted) {
        var execs = typeof rt.toolsExecuted === 'string' ? JSON.parse(rt.toolsExecuted) : rt.toolsExecuted;
        children += alTreeSection('工具执行结果（' + (execs ? execs.length : 0) + ' 个）',
          '<pre class="al-tree-pre">' + esc(JSON.stringify(execs, null, 2)) + '</pre>', false);
      }

      // 报错信息
      var errHtml = '';
      if (nr.errorMsg) {
        errHtml = '<div class="rf-err">' + esc(nr.errorMsg) + '</div>';
      } else if (rt.loopDetected) {
        errHtml = '<div class="rf-warn">⚠ 空转检测：streak=' + (rt.loopStreak || '') + '</div>';
      } else {
        errHtml = '<span class="rf-empty">无</span>';
      }
      children += alTreeSection('报错信息', errHtml, false);

      var defaultOpen = (idx === 0);
      html += alTreeNode(nodeLabel + '节点', badges, children, defaultOpen);
    });
    html += '</div>';

    if (d.lastOutput) {
      html += alTreeSection('最终产出',
        '<pre class="al-tree-pre">' + esc(d.lastOutput) + '</pre>', true);
    }

    alMakeModal('运行详情', html, '');

    // 绑定折叠/展开事件
    var modal = document.querySelector('.rf-modal:last-child .modal-body');
    if (modal) {
      modal.querySelectorAll('.al-tree-head, .al-tree-section-head').forEach(function (head) {
        head.addEventListener('click', function () {
          var node = this.parentElement;
          node.classList.toggle('open');
          var arrow = this.querySelector('.al-tree-arrow');
          if (arrow) arrow.textContent = node.classList.contains('open') ? '▼' : '▶';
        });
      });
    }
  }

  function loadAgentLoopRuns() {
    if (!alWid()) return Promise.resolve([]);
    return api('GET', alBase() + '/runs').then(function (rs) { _alRuns = rs || []; return _alRuns; }).catch(function () { return []; });
  }

  // ---------- 通用模态框 ----------
  function alMakeModal(title, bodyHtml, saveLabel) {
    var overlay = document.createElement('div');
    overlay.className = 'modal rf-modal';
    overlay.innerHTML =
      '<div class="modal-box wide">' +
      '<div class="modal-head"><span class="rf-mtitle">' + esc(title) + '</span>' +
      '<button class="x" type="button" data-al-close aria-label="关闭">×</button></div>' +
      '<div class="modal-body">' + bodyHtml + '</div>' +
      '<div class="modal-foot"><span class="spacer"></span>' +
      (saveLabel ? '<button class="btn primary" data-al-save type="button">' + esc(saveLabel) + '</button>' : '') +
      '<button class="btn ghost" data-al-close type="button">关闭</button></div>' +
      '</div>';
    document.body.appendChild(overlay);
    function isTopModal(el) {
      var nodes = document.body.children;
      for (var i = nodes.length - 1; i >= 0; i--) { if (nodes[i] && nodes[i].classList && nodes[i].classList.contains('modal')) return nodes[i] === el; }
      return false;
    }
    function close() { if (overlay && overlay.parentNode) overlay.parentNode.removeChild(overlay); document.removeEventListener('keydown', onKey); }
    function onKey(e) { if (e.key === 'Escape' && isTopModal(overlay)) close(); }
    document.addEventListener('keydown', onKey);
    overlay.addEventListener('click', function (e) { if (e.target === overlay && isTopModal(overlay)) close(); });
    overlay.querySelectorAll('[data-al-close]').forEach(function (b) { b.addEventListener('click', close); });
    return { overlay: overlay, body: overlay.querySelector('.modal-body'), close: close, saveBtn: overlay.querySelector('[data-al-save]') };
  }

  function val(m, id) { var el = m.body.querySelector('#' + id); return el ? el.value : ''; }

  // ---------- 初始化 / SSE ----------
  function alInit() {
    // 聊天头部「Agent Loop 画布」入口：始终使用当前选中的 worker id。
    var headBtn = document.getElementById('btnOpenAgentLoopChatHead');
    if (headBtn && !headBtn._alBound) {
      headBtn._alBound = true;
      headBtn.addEventListener('click', function () {
        var wid = headBtn.getAttribute('data-worker-id');
        if (!wid) { toast('请先选择 worker 再编辑 Agent Loop 画布', 'warn'); return; }
        openAgentLoopCanvas(wid);
      });
    }
  }
  // 供 app.js 的 SSE 分发调用：收到 agent_loops 事件时刷新（画布若开着则即时重绘，
  // 使跨标签页 / 撤销重做 / 外部变更都能在打开的编辑器里同步看到）。
  window.onAgentLoopsEvent = function (wid) {
    if (wid && wid !== alWid()) return;
    loadAgentLoopRuns().catch(function () {});
    if (typeof _alCanvasReload === 'function') _alCanvasReload();
  };

  alInit();
})();
