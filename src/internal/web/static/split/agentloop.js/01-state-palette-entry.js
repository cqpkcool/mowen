// Agent Loop 画布前端：worker 的 agent loop 是「一对一画布属性」，复用反思图样式与交互，
// 但节点类型多出 judge / branch / validate 三类用于控制流程的判定/分支/闸门节点。
// 路由前缀：/api/ai/workers/:wid/agentloop（singular，无图列表、无 is_default）。
// 复用 app.js 暴露的全局：api / esc / toast / fail / cmField / API_WORKER / selectWorker /
// DirPicker（目录选择器，word-template 的「选择目录」用）；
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

  // 画布尺寸常量：卡片 = 96×80 的图标方块（wxbot 形状），节点名与摘要画在方块**下方**、
  // 不占卡片高度（overflow:visible）。端口仍落在方块垂直中点（RF_CV_H/2 = 40），
  // 所以连线几何不用特判；压线告警只判方块那 96×80，下方文字区不算卡片。
  // 后端 dao/layout.go 的 loopLayoutNodeW/H 必须与这里同值（改一处就要改另一处）。
  var RF_CV_W = 96, RF_CV_H = 80, RF_CV_PORT_Y = 40, RF_CV_MIN = 0.2, RF_CV_MAX = 2.0, RF_CV_GRID = 8;
  // 压线判定：沿每条连线采样多少个点、卡片四边各内缩多少像素（内缩是为了不让「擦到边角」也告警）。
  var RF_CV_EDGE_SAMPLES = 24, RF_CV_ONEDGE_INSET = 8;
  // 点阵背景的格距（px，未缩放态）。applyTransform 把它按 scale 放大，网格才跟着视图一起缩放。
  var RF_CV_DOT = 24;
  // 列间距（卡片右缘→下一列卡片左缘）。与后端 dao/layout.go 的 loopLayoutHGap 同值：
  // 端口 ＋ 号补出来的下一步要落在自动布局的同一列网格上，否则「自动布局」会把刚补的节点拽回去。
  var RF_CV_HGAP = 80;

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
      t === 'plan' ? '规划' : t === 'summarize' ? '观察摘要' : t === 'compress' ? '分层压缩' : t === 'repl' ? '代码执行' :
      t === 'knowledge' ? '知识库检索' :
      t === 'word-template' ? 'Word 样式加载' :
      t === 'model-constraint' ? '模型调用约束' :
      t === 'template-render' ? '渲染并导出' :
      t === 'e2e' ? 'E2E测试' : t === 'end' ? '结束' : t;
  }
  // 各节点类型的详细功能描述（渲染进节点编辑弹窗，帮助用户理解每个节点在 loop 中的职责）。
  var NODE_DESCRIPTIONS = {
    start: '循环入口。它只做「准备 + 可视化」：把会话建立/复用、任务是否已落库、生效的模型与工具清单、初始上下文预览四类读数写进本节点产出，供节点执行明细面板查看；本身不调用任何模型，也不把任务写进会话——真正的任务注入发生在首个「模型」节点。每个画布必须有且仅有一个 start 节点，作为 agent loop 的执行起点。',
    model: '模型节点。调用 LLM 生成回复，复用 worker 的 agent loop 配置（模型 / 角色 / 系统提示词 / 工具）。只负责生成，不执行工具（工具交给 tools 节点）。除首轮任务外，上游节点「投递」过来的话（规划步骤、失败归因、观察摘要、角色轮次）会在本节点进入模型上下文——若配了「讨论角色」，还会附上「上一位是谁、现在轮到你」。单击卡片左侧的节点图标即进入本节点的「配置」Tab，那里是上下文压缩入口（e2e / 意图 / 判定 / 闸门 / 规划 / 观察摘要 六类共用同一个入口与同一份判据）：本节点交进会话的口径同时管着两条腿——下一次调用真正带上的会话历史，以及本轮那份上游投递（压完模型读的就是压缩后的文本），参数留空即继承 worker 全局配置。',
    tools: '工具节点。执行模型上一步请求的工具调用，复用 worker 的 agent loop 配置，把执行结果回传给模型节点继续推理，从而形成 model→tools→model 的回环，直到模型不再请求工具。',
    plan: '规划节点（Plan-and-Execute 架构的队列驱动器）。每次被走到时做三件事：① 结账——把上游产出记为「上一步」的结果并推进游标；② 取步——按 mode 决定是否调一次 LLM 产出/修订步骤清单；③ 投递——把「现在该做第几步 + 完整清单」交给下游模型。进度是引擎里的事实（步骤队列 + 游标），不靠模型自己数；下游分支用「步骤(steps)」规则按「还有没有待办」选边。',
    summarize: '观察摘要节点。把上游那份又长又杂的产出（工具大段返回、讨论历史）压成短结论再交给下游模型，防止单次返回撑爆上下文窗口。mode=once 只压本份产出；mode=rolling 把本份产出并入整轮累计摘要（跨轮回环越滚越精炼）。产出本来就不长时零成本透传，不浪费一次调用。',
    compress: '分层压缩节点。专治「长到一次调用压不动」的那份上游产出：先按条目边界（空行分段，段内再逐行装箱，只有单行本身超预算才按字符硬切）把它切成若干段，逐段抽出要点，最后只归并一次。归并时的取舍口径是照搬第三方记忆库 hindsight 的分层蒸馏管线——同一件事的多个说法合并成一条、互相冲突以段序靠后的那条为准（后面的段落更新）、已被后文推翻的前文结论直接删掉，一字不差的重复要点在归并前就收掉。代价必须算清楚：本节点发「段数 + 1」次模型调用，所以整份产出一段就装得下时直接透传、一次都不调。产出会替换内容通道并投递给下游模型，原文不再往下传；归并失败或压完反而变大就退回原文，原因写在节点执行明细里。与「观察摘要」的分工看输入规模：摘要是一次调用压一份产出，本节点是为那份产出长过单次窗口时准备的。它压的是**画布上流动的这份数据**，与「模型」节点卡片上的「上下文压缩」不是一件事——那一格压的是下一次调用真正带上的会话历史。',
    knowledge: '知识库检索节点。把「任务原话或上游产出」（由本节点「配置」Tab 那一格选）编码成向量，去本机向量库里按库召回若干资料块，拼成带 [#编号] 的上下文块投递给下游模型——本节点自己一个字都不生成，也**不调用任何模型**。前置只有两件是环境：本机 Qdrant 在跑、EmbeddingGemma 2 的模型文件在盘；数据目录与库名两格都有缺省——留空即这个员工的工作目录，库名即那份目录本身，所以刚拖出来的画布不必先填它们。环境缺任何一件本节点都**报错**收尾而不是静默召回零条。首次被走到时会对整个目录建索引（扫描 → 切块 → 逐条嵌入 → 写向量库），之后每次执行先按文件内容哈希增量补灌，磁盘上已消失的文档会被剪掉；建索引的篇数 / 块数 / 用时写在节点产出里，慢要看得见。召回为空不算错误：那一句「本轮未召回到任何知识库片段」同样会投递给下游模型，让下一个 model 节点知道自己手上没有资料可依据，而不是看到一份空白上游。',
    repl: '代码执行节点（CodeAct 架构）。把上游模型写出的代码投进「同一个常驻内核进程」执行——只跑 JavaScript 与 Python：围栏标注认 js / javascript / node / nodejs / mjs / 无标注（→ Node 内核）与 python / py / python3（→ Python 内核），其余标注（ts / html / sql / json…）一律按「不是可执行代码」跳过，因为内核是裸 vm.Script / exec、没有转译步骤，硬投进去只会以语法错误收场并被记成「代码跑挂了」而拖出一轮无意义的修复。stdout、返回值、异常栈作为观察回喂下游模型；跨轮存活，中间变量与已加载数据留在进程里，只有摘要进上下文。本节点自身不调模型（0 次调用），并把执行成败登记为判定结果，供分支按「judge / 失败次数(count)」回环修复。注意：内核不是安全边界，只用于可信代码。',
    'word-template': 'Word 样式加载节点。把这份 .docx 自己写下的命名样式读成一张表——段落族与字符族，逐条带着「基于谁、回车落到谁、自己写了哪些属性」，再连文档默认值一起投递给下游模型；交付件因此按这份模板排版，而不是按模型的品味排版。本节点自己一个字都不生成，也**不调用任何模型**。它是节点而不是工具：工具要模型先想到去调，而「这次要照模板做」是画布级的事实，播种进画布就恒成立。模板从哪儿来只有一条路：在「配置」Tab 里上传一份 .docx 并点「保存」，样式当场读成快照存进本节点，原文档不保留在盘上，之后每一轮只读这份快照、**一次文件查找都不做**。条数上限可留空（缺省 40 条，只砍尾巴、不重排，保住「被继承的在前」）。样式名白名单那一格已于 2026-10-20 退场：上传那一刻整张样式表已读成快照，不再按名字收窄；存量节点若还挂着旧值，只在产出里点名「已退场、本轮按整张表收」，不再改变交出的条数。节点里还没有快照时报死，并把「怎么补」写进原因；配成「缺模板时＝跳过」时整轮不判死，但仍往下游投一句「本轮没有模板」——静默跳过等于把那句「照模板排版」留给模型自己圆。一条都没收进来时投递的也是那句如实告知，绝不让下游模型凭空发明一套样式。',
    'model-constraint': '模型调用约束节点。在独立评估会话上发一次生成，只准模型交出一份合模板的简历 JSON：回来先按 internal/template/render 那份契约校验（面板上看的格式骨架、提示词里抄的骨架、校验用的键白名单是同一次反射的结果，不存在两处各说一半），不合格就逐条点名「哪一格为什么不合格」重问，最多按「不合格时重问次数」那么多次。合格才写内容通道，并把那份 JSON 与选中的那份 HTML 模板**同批**落盘进产物清单。交付物的目录与文件名主干也在这这一刻定：提示词要求模型在数据顶层多写一枚保留键 <code>__fileStem__</code>（取名按 姓名 → 文档名称 → 上传文档的原文件名 → 据内容起一个），工程侧落盘前整键摘掉、并另存一份 <code>&lt;主干&gt;.name.txt</code> 边车给下游沿用；取不到名字**不判失败**，走同一条回落链直到时间戳兜底——下游「模板渲染」因此拿不到配不上的一对。判不通过时本节点**不写内容通道**：把判死的 JSON 塞下去，下游只会渲染出一份缺栏目的空白页而账面全绿；结论写进判定通道，回炉还是收口由画布上的分支决定。「必须写出内容的栏目」那一格是节点级的额外要求（形状合规但整栏空着也算不合格），不在模板栏目清单里的名字会被点名「这一条本轮不会被执行」而不是静默丢掉。要用哪一份模板住在弹窗的**「模板」那一栏**（取值域＝内置九套 ∪ 本员工工作目录里已上传的那些，点中哪一行 theme 就是哪一个）：这一族只有一处解析模板的地方（执行那一刻的 resolveResumeTemplate），面板上选得到、节点就读得到，不存在「这里选了、跑起来还是 classic」。单击图标进「配置」Tab；本节点调模型，所以那一段上下文压缩入口与其余七类同源。',
    'template-render': '渲染并导出节点（2026-10-21 由「模板渲染」与「文档转换」合并而来）。把上游那份简历 JSON 与一份 HTML 模板交给 Go 标准库 html/template，落盘真正能打开、能打印的网页简历，**并就地**把它转成 pdf / docx / pptx。它与工具链里的 render_resume 是**同一台引擎**（missingkey=zero、同一份结构体承载），三种格式也与 html_to_pdf / ppt_write 同源（internal/template/export），所以画布跑出来的那几份与模型自己调工具跑出来的逐字节相同——两条出口各写一遍渲染参数，迟早有一边漏掉 missingkey 而渲出空白页。模板来源两档各读各的：upstream（出厂默认）取产物清单里最后那枚 .html，也就是约束节点同批落下的那份模板（本节点不扫工作目录、只认清单，自环重跑时会排掉自己那份输出，防止拿渲染结果当模板再渲一遍），**拿不到就报死**并把两条出路写进原因——不会悄悄改用经典主题，那会让「用我改过的那份模板」这句话静默变成「用默认主题」；builtin 取「模板」那一栏选中的那一份（内置九套 ∪ 本员工上传的），它**不判死**：选中的那份被删了就回落 classic 并在账面点名原来填的值，因为一个悬空 id 不该把整轮渲死。三种转换各由不同实现产出：pdf 打印刚落盘那份 .html（无头 Chrome，版式最忠实），docx 与 pptx **不解析 HTML**——拿已校验的 JSON 现搭 Markdown，再交给本地写手。一条硬规矩：逐格式独立成单，本机没装 Chrome 时也必须拿到 docx 与 pptx 两条成功回执 + 一条点名 Chrome 的失败回执，而不是「整批失败」。格式那一格留空＝三种全出；填了但一个都不认（比如手打 xls）当场报死并点名可选值，绝不静默把三种全出。纸张填了不认的值只让 pdf 那一条失败，docx/pptx 照出。**三种格式与网页简历同目录、同主干**：输出目录就是那份 .html 所在的目录、主干就是它的文件名去扩展名，所以「按主干分目录」只需要在网页交付件文件名那一格写一次 `{__fileStem__}/{__fileStem__}.html`。递给下游的是一份逐条收据（成功点名绝对路径与字节数、失败点名原因），它会**覆盖内容通道**——上游的 JSON 到这里已经变成文件，让出口节点把一整份 JSON 当最终答案发给用户没有意义。判定通道写「是不是条条都真产出了」，issues 第一条恒为这份页面用哪一套模板渲的；部分成功照常落盘、整轮不判死，要不要回炉由分支决定。本节点一次模型都不调。',
    judge: '判定节点。对上一步产出做质量评判，产出 pass/fail、分数 score 与问题清单 issues；本身不调用主模型、只做评估。其结论供 branch 节点按 judge 结果路由（如通过→end，不通过→model 回环）。',
    branch: '分支节点。自身不执行计算，仅按 branch_cond_json 的规则选择一条出边：支持 judge(pass/fail/skip)、score(分数线)、output(包含某串)、intent(意图标签)、toolcalls(有无工具调用)、e2e(E2E 测试节点的 pass/fail/skip，与 judge 同一份判定通道)、steps(计划队列还有没有待办)、count(执行/失败/连过/讨论轮次阈值)、always；按出边顺序取首个命中，否则走 default 或首条边。',
    intent: '意图分流节点（Router 架构）。先用一次轻量 LLM 调用把上游产出归类到有限个意图标签之一，再按 branch_cond_json 的 intent 规则把不同意图路由到不同下游流程。标签集就来自本节点「意图分流」Tab 里配置的 intent 规则（分类域即路由域，不出现两处配置漂移）。挂在开始节点后面时分类读的是任务原文而非 start 的产出：start 只把调试预览写进自己的节点记录、不写内容通道，所以内容通道此时是空的，本节点按「空则回落任务原文」取输入（长系统提示词因此不会把分类带偏）。未识别到标签时走 default 或首条边兜底。',
    validate: '校验闸门。等价于 judge + 通过/不通过语义，供 branch 路由；用于「通过则继续、不通过则拦截回环重做」的场景，比 judge 更强调二值判定。',
    e2e: 'E2E 浏览器自动化测试节点。对上一步产出（代码/页面）进行端到端测试评估，产出 pass/fail 判定与问题清单。其结论供 branch 节点按 e2e 结果路由（如通过→end，失败→model 回环修复）。支持在「能力」Tab 单独配置本节点可见的工具 / 技能 / MCP；默认白名单只有 read_file / write_file / list_dir / create_files / search_replace / run_terminal_cmd 这六项——**不含任何 browser_* 工具**：浏览器由节点外部的 runner 统一驱动，模型在这里只写确定性 spec 脚本和就地修复产出文件。',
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
      func: 'ModelExecutor.Execute(ctx)：先跑本节点的压缩入口（newNodeCompactionTrace：compressCfgOf 读 compressMode + 白名单参数 → attach 把口径交给本节点真正用来调模型的那条会话 → injectAtOnce 压一次本轮投递），再调一次 LLM 生成回复 LS.ModelStep(userText)。',
      code: 'src/internal/loop/nodes/model.go → ModelExecutor.Execute；压缩入口 src/internal/loop/nodes/compress_config.go → compressCfgOf / nodeCompactionTrace（flow 压进 prompt 的那份流程数据、injectAtOnce 压本轮投递、record 把读数并进 NodeRun.ResponseJSON 的 compaction 键）；底层 src/internal/agent/impl/loop_session.go → ModelStep；判据 src/internal/compaction/judge.go → decide（未导出的那条纯阈值判据）；历史编排 src/internal/compaction/pass.go；输入通道 src/internal/compaction/text.go → CompactText',
      inject: '回灌三处上游数据：① 首节点时把用户任务 task 作为 userText 注入（taskInjected 标记避免重复注入）；② 取走共享状态里的「待投递文本」pendingInject（plan 的当前步骤、judge 的失败归因、repl 的执行观察、summarize 的压缩要点）并拼进 userText——上游只写 lastOutput 的话本节点一个字都看不到；③ 配了讨论角色则再附上 DialogState 的轮次说明。压缩入口动的正是这两份：会话历史（下一次调用真正带上的那批消息）与 ② 那份「本轮要交给模型的投递」，同一个阈值判断，压过时模型读到的就是压缩后的文本。投递本来为空（首节点直提任务）或本节点是 off 时，入口一问都不问。',
      produce: '产出：把模型返回文本写入 lastOutput，把模型请求的工具调用写入 lastToolCalls（供下一节点 tools 使用），并把文本写入 NodeRun.Output。压缩那一份的读数（水位、判据结论、有没有动手）落进 context_compactions 与用量面板，不占 lastOutput。',
      request: '组织请求：模型 / 工具 / 技能 / MCP / 运行参数统一继承 worker 配置（worker.modelConfig / worker.config）；仅当本节点在「角色」Tab 覆写了系统提示词/工作模式时才会注入覆盖。ModelStep 内部调用 buildChatRequest 组装 messages（系统提示 + 会话历史 + userText）、tools、temperature 等，发给下游 LLM。压缩参数（compressMode 与那七个白名单键）是本节点唯一独立于 worker 的一份口径，填了的每一项都会原样回显在报告的 effective 里；compressMode=off 时连水位都不问。摘要本身是一次模型调用，挂在节点的评估会话上，真实次数由报告 summaryCallCount 带回并计入本节点调用数。'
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
    compress: {
      func: 'CompressExecutor.Execute(ctx)：切段 → 逐段抽要点（map）→ 一次归并（reduce）。整份产出一段就装得下时直接透传，一次模型调用都不发。',
      code: 'src/internal/loop/nodes/compress.go → CompressExecutor.Execute / splitDistillChunks / splitWithinCap / claimsPrompt / reducePrompt / dedupeClaims；配置读取 src/internal/loop/nodes/compress.go → compressCfg；调用与计数 src/internal/loop/nodes/text_compress.go → promptOnce',
      inject: '回灌上游数据：读取 lastOutput 作为待压缩的那份流程数据（本节点不读会话历史，也不读 pendingInject）。切段三级退让：先按空行分条目、贪心装箱到段预算内，条目本身超预算再逐行装箱，单行还超才按字符硬切——越预算的那一条继续切而不是丢掉。段数超过上限时放大预算重切，同样不丢尾巴。',
      produce: '产出：归并后的蒸馏记录替换内容通道（SetLastOutput）并 Inject 给下游模型，原文不再往下传。两种退回原形的情况都如实登记在 NodeRun.ResponseJSON 里而不判死整轮：归并那次调用失败或没吐正文（blocked=reduce_failed）、压完字数不比原文少（blocked=not_shorter）。某一段抽取失败时把该段开头带进归并，段数记在 degraded 里。',
      request: '组织请求：新建 eval LoopSession（cmp-{runId}-{nodeId}，非流式），逐段 ModelStep(claimsPrompt) 各发一次、最后一次 ModelStep(reducePrompt) 归并，共「段数 + 1」次调用，每一次都如实计入本节点调用数。只有归并那一次占 node_run.request_json（它才是产出交付物的那一次），逐段抽取不占——否则面板上看到的是某一段的提示词、落库的是另一份。提示词里「冲突以段序靠后的那条为准」读的段序由本节点自己标在每一小节前，不靠模型抄。'
    },
    knowledge: {
      func: 'KnowledgeExecutor.Execute(ctx)：定库（两格留空即按缺省取名）→ 懒建索引 → 取查询 → 编码 → 召回 → 装箱注入。本节点自身不调模型（0 次调用），也不执行工具。',
      code: 'src/internal/loop/nodes/knowledge.go → KnowledgeExecutor.Execute / knowledgeGate / knowledgeEnsureIndexed / knowledgeQuery / knowledgeBlock / knowledgeHeadline；配置读取 src/internal/loop/nodes/knowledge_config.go → knowledgeCfgOf；检索与状态 src/internal/kb/service.go → Service.Search / Service.Ready / Service.DefaultCorpusDir；缺省库名 src/internal/kb/ids.go → DefaultBaseName；入库流水线 src/internal/kb/ingest.go → Service.Ingest；嵌入引擎 src/internal/kb/gemma；向量库 src/internal/kb/qdrant',
      inject: '回灌上游数据：查询取哪一份由本节点「配置」Tab 的 queryFrom 决定——task 读本轮任务原文（出厂默认），last 读上一节点写到 lastOutput 的产出；它**从不读 pendingInject**，所以上游往投递通道里写的话不会变成检索词。数据目录留空即取这个员工的工作目录（与文件工具同一处），库名留空即取那份目录本身，所以这两格不再是致命项。真正在执行前判死的只剩三条：进程没装配知识库服务、拿不到当前 worker、嵌入引擎或向量库不可用——三条都把原因原样写进节点错误文案（那三种下「召回 0 条」是假象，不是没查到）。',
      produce: '产出：带 [#编号] 的资料块既是 lastOutput，也通过 Inject 写入 pendingInject——只有后者才真进下游模型的上下文；条目按「注入字数上限」逐条装箱，装不下的那条按剩余额度截断并打省略标记，没进去的条数如实写在产出的「未注入 N 条」里。召回为空时注入的是那句「本轮未召回到任何片段」，本轮照常继续。该库从没成功入库过时，本节点先整目录建索引再检索，库的状态与最近一次入库读数一并落进 NodeRun.ResponseJSON。',
      request: '不组织、也不发起任何 LLM 调用。它做的是一次本地推理加一次向量库查询：任务文本经嵌入引擎（查询侧指令前缀，与入库那侧的段落前缀分属两个通道）编成 768 维向量，再按 kb_id 过滤去向量库召回 topK 条、丢弃低于 minScore 的。topK / minScore / 注入字数上限三格留空都是「继承全局配置」，全局值在 ai.kb.* 那一份配置里。'
    },
    'word-template': {
      func: 'WordTemplateExecutor.Execute(ctx)：解本节点内嵌的样式快照（workConfig.templateStyles；没有就按「缺模板」那一格跳过或报死，不做任何文件查找）→ 按条数上限截尾 → 注入。样式表在上传那一刻已整张读成快照，白名单那一格 2026-10-20 已退场；存量节点若还挂着旧 styleFilter，只在产出里点名「已退场、本轮按整张表收」，不再收窄。本节点自身不调模型（0 次调用），也不执行工具。',
      code: 'src/internal/loop/nodes/word_template.go → WordTemplateExecutor.Execute / wtNoTemplateReason / wtMissingTemplateNotice / wtRetiredFilterNote / wtCap / wtInjectBlock；配置读取 src/internal/loop/nodes/word_template_config.go → wordTemplateCfgOf；样式读侧（上传那一刻，一次）src/internal/wordproc/spi/style_template.go → StyleTemplate / StylesJSONOf；按扩展名分派 src/internal/wordproc/registry.go → Registry.ReadStyles',
      inject: '回灌上游数据：一处都不读。既不取内容通道 lastOutput，也不取投递通道——用哪份模板只由本节点内嵌的那份快照决定，所以上游写什么都不会改变它交出哪套样式。（与 knowledge 的差别正在这里：那一格有 queryFrom 可以让检索词取上游产出，本节点没有这一格，也就没有「上游把检索词带偏」这一说。）',
      produce: '产出两份，同源同批：给人看的账面（哪份模板、模板里几条／本轮交回几条、上限的生效形状、搬不走的属性逐条点名）写 lastOutput；可直接发给 word_typeset 的那两份 JSON（defaults 一块、styles 数组按「被继承的在前」排好）连同四条硬口径走 Inject 进下游模型上下文。白名单已退场，只剩一道收窄：按条数上限只砍尾巴（不重排，父在前的形状因此保住）。一条都没收进来时投的也是那句如实告知，而不是什么都不投。两条致命路径（没有内嵌快照且这一格配成报错、快照解不开）的原因同时留在节点错误文案、response_json.wordTemplate.fatal 与 finish="error" 三处。',
      request: '不组织、也不发起任何 LLM 调用。它做的是一次本地读数：按扩展名分派给 wordproc 的读侧，把那份 .docx 的 styles.xml 解成 []spi.StyleDef——交的是样式自己那一份**稀疏**补丁（没写就是没写，不做 basedOn 链折叠），因为把「模板没写」发成「明写关掉」会在交付件里凭空写进一批没人要求的格式。'
    },
    repl: {
      func: 'ReplExecutor.Execute(ctx)：从上游产出里取代码块 → 常驻内核执行 → 观察回喂。本节点不调模型（0 次调用）。',
      code: 'src/internal/loop/nodes/repl.go → ReplExecutor.Execute / extractCode；内核 src/internal/loop/nodes/kernel.go + kernel_harness.mjs / kernel_harness.py',
      inject: '回灌上游数据：读取 lastOutput，按 ```lang 围栏挑内核——语言标注经 kernelForLang 归一：js / javascript / node / nodejs / mjs / 无标注 → Node 内核，python / py / python3 → Python 内核，其余标注（ts / html / sql / json…）一律视为不可执行；有多个可执行块时优先与「内核」设置匹配的那一个，否则取第一个。配 wholeOutputAsCode 时把整段输出当代码，语言取「整段代码的语言」，没填则按「内核」设置。挑不出可执行代码则跳过：上游交付物原样留在 lastOutput（否则结束节点会把交付物换成跳过说明），跳过说明只走 Inject 与判定 SkipReason，并把实际收到的围栏语言清单列在里面（模型下一轮才知道该改什么，而不是原样再犯）。',
      produce: '产出：Render 后的观察文本（stdout / 返回值 / 异常栈）写入 lastOutput 并 Inject；同时登记 Judgment{pass=执行是否成功, issues=首行报错}，供分支按 judge / count(attempts) 路由，并写入 ReflectState 供下一轮失败归因。',
      request: '不发起 LLM 调用。内核是「每节点每轮」一个常驻子进程（JSON-line 协议），跨轮回环共享命名空间；单次执行超时即强杀并重启（命名空间丢失）。注意：内核不是安全边界，只用于可信代码。'
    },
    tools: {
      func: 'ToolsExecutor.Execute(ctx)：执行上一 model 节点产出的工具调用。先 ApplyNodeOverride 使工具阶段沿用 worker 配置，再调用 LS.ToolStep(calls)。',
      code: 'src/internal/loop/nodes/tools.go → ToolsExecutor.Execute；底层 src/internal/agent/impl/loop_session.go → ToolStep',
      inject: '回灌上游数据：直接读取上一 model 节点写入的 lastToolCalls（即模型请求的工具调用列表）；若为空则透传上一节点输出、不调用工具。',
      produce: '产出：工具执行结果作为 role=tool 消息落进会话历史，下一个 model 节点靠那份历史继续推理；同时本节点会用「工具观察原文」（stdout / 返回值，截 8000 字）覆盖 lastOutput——所以下游分支的 output 规则、结束节点的最终答案读到的都是这份观察，不再是上游模型自述。注意它**不走** pendingInject：进模型上下文的那一份只存在于会话历史里。',
      request: '组织请求：把 lastToolCalls 作为入参交给 LS.ToolStep，由底层 ToolContext 逐个执行工具并回写结果到 messages。不单独再调一次 LLM——LLM 调用发生在下一个 model 节点。工具 / 技能 / MCP / 运行参数统一继承 worker 配置，节点不再单独配置；也正因本节点不调模型，「角色」Tab 对它是隐藏的——给一个执行工具、一个字都不送给模型的节点配系统提示词，没有任何读取者。'
    },
    judge: {
      func: 'JudgeExecutor.Execute(ctx) → runEval(ctx)：在「独立临时会话」上跑单次模型评估，产出 pass/score/issues。自己不污染主会话上下文。',
      code: 'src/internal/loop/nodes/judge.go → JudgeExecutor.Execute / runEval；判定词构造 judgePrompt(last)',
      inject: '回灌上游数据：读取上一节点写到 lastOutput 的产出文本，作为被评审对象。',
      produce: '产出：解析模型返回的判定词得到 Judgment{pass,score,issues}，应用节点通过阈值 passScore（>0 时分数不达标强行判不通过），写入 lastJudge 与 NodeRun.JudgeJSON；并把 lastOutput 透传。注意本节点的评估提示词只索取 pass/score/issues 三个字段，**没有向模型索取 skipped**，所以分支规则里的 `judge=skip` 对本节点几乎命中不到（除非模型自己多交一个 skipped）。真要用「不适用」这一态：E2E 与代码执行两类节点会自己产出它（四道零成本闸门 / 挑不出可执行代码），本节点只会给 pass 或 fail。',
      request: '组织请求：新建 eval LoopSession（eval-{runId}-{nodeId}）向该会话 ModelStep(judgePrompt(lastOutput)) 发起一次评估 LLM 调用。模型一律用 worker 现行配置（eval 会话本就带着它构建，节点不再按快照覆盖模型）；系统提示词经 NodeReflectOverride 注入本节点审查提示词（enableReflect 开启时取反思配置，否则取干活提示词）。'
    },
    branch: {
      func: 'BranchExecutor.Execute(ctx)：控制流路由节点，自身不执行计算。把上一节点输出原样透传，真正的选边逻辑由引擎 runGraph 依据 branchCondJSON 完成。',
      code: 'src/internal/loop/nodes/branch.go → BranchExecutor.Execute；路由 src/internal/loop/services/engine_branch.go → filterBranchEdges / matchRule',
      inject: '回灌上游数据：读取 lastOutput、lastJudge、lastToolCalls，以及 run 级状态 PlanState（steps 规则）、ReflectState（count 的失败次数 / 连续通过）、DialogState（讨论轮次）、CountState（节点执行次数）。',
      produce: '产出：不产出新数据，仅把 lastOutput 透传；由引擎据规则从多条出边中选一条作为 nextNode。',
      request: '不组织、也不发起任何下游 LLM 请求（纯控制流）。'
    },
    intent: {
      func: 'IntentExecutor.Execute(ctx)：先在「独立临时会话」上跑一次分类 LLM 调用（不污染主会话上下文），再把命中的意图标签写入 lastJudge.Intent；选边逻辑复用引擎的 filterBranchEdges/matchRule，与 branch 同一套规则引擎。',
      code: 'src/internal/loop/nodes/intent.go → IntentExecutor.Execute / intentPrompt / parseIntent；路由 src/internal/loop/services/engine_branch.go → filterBranchEdges / matchRule(case "intent")',
      inject: '回灌上游数据：读取上一节点写到 lastOutput 的文本作为待分类输入；内容通道为空时（例如本节点直接挂在 start 后面——start 不写内容通道，只写自己的节点记录）回落到本次任务原文。候选标签集来自本节点 branch_cond_json 里 type=="intent" 规则的 is 值（去重）。',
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
      func: 'E2EExecutor.Execute(ctx)：两阶段、无节点内循环。spec 未落盘 → ask 阶段在主会话上发本节点唯一一次模型调用，把写 spec 的工具调用原样交给画布 [执行工具] 节点；spec 已在盘上 → run 阶段零模型调用，驱动 runner 真跑浏览器并按执行结果判定。另有四道零成本闸门：本轮无产物 / 浏览器运行时不可用 / 迭代达上限（前三道不消耗迭代计数，第四道在 ask 阶段内），均记 skipped 收尾。',
      code: 'src/internal/loop/nodes/e2e.go → E2EExecutor.Execute / phaseAskSpec / phaseRunSpec / buildE2EJudgment；runner src/internal/loop/e2erun → RunSpec / ProbeEnv',
      inject: '回灌上游数据：读取上一节点写到 lastOutput 的产出文本作为被测对象，本节点从不写内容通道（全文件没有一处 SetLastOutput；各闸门与两阶段只改 NodeRun.Output），所以测试对象恒指上游原文。下一轮 ask 的「上一轮结果」取的是本节点自己记在 run 级 E2E 状态里的 LastSummary[nodeId]（真跑完那一次由 recordE2EResponse 写），不是反射记忆；另一条腿是 run 阶段判定不通过时把 ReflectState.Render() 的失败归因 Inject 出去——那份是给**修复回环里的模型**看的，不会回到本节点自己的提示词。',
      produce: '产出：Judgment{pass,skipped,issues} 过 applyPassScore 阈值后写 lastJudge 与 NodeRun.JudgeJSON，并把结论摘要 Inject 给修复回环里的 model；ask 阶段还把写 spec 的工具调用写 lastToolCalls 交给 [执行工具] 节点。',
      request: '组织请求：ask 阶段走主会话 ctx.LS.ModelStep(e2ePrompt)（流式帧归位本节点），注入「角色」Tab 的系统提示词/工作模式与「能力」Tab 勾选的工具 / 技能 / MCP 白名单——模型一律用 worker 现行配置，节点不按快照覆盖；run 阶段不调模型。迭代上限 maxIterations、单条 spec 执行上限 timeoutMs 在「配置」Tab 填。'
    },
    'model-constraint': {
      func: 'ModelConstraintExecutor.Execute(ctx)：建本节点专属的独立评估会话 → 发一次「只输出一行 JSON」的受约束生成 → extractJSONObject 剥 ``` 围栏并按括号取对象 → render.ValidateDocData 按当前模板推出来的形状校验（含节点级「必须写出内容的栏目」）→ 不合格就带着逐条不合格点重问，最多「重问次数」次 → 合格才把 JSON 与「模板」那一栏选中的那份模板同批落盘，并写内容通道 / 投递 / 判定。',
      code: 'src/internal/loop/nodes/model_constraint.go → ModelConstraintExecutor.Execute / constraintPrompt / constraintRepairPrompt / constraintInjectBlock / extractJSONObject / missingRequired / recordModelConstraint；配置读取 src/internal/loop/nodes/model_constraint_config.go → modelConstraintCfgOf / clampRepair；模板解析（内置九套 ∪ 该员工工作目录上传的那些）src/internal/loop/nodes/resume_template_resolve.go → resolveResumeTemplate / readResumeTemplate；结构级判据 src/internal/template/render/docdata.go → ValidateDocData、形状与骨架 src/internal/template/render/contract.go → SchemaHelp / BuiltinSections、出厂模板字节 src/internal/template/render/render.go → BuiltinBytes；落盘 src/internal/loop/nodes/workspace.go → workerWorkspaceDir / writeWorkspaceFileRel / recordArtifact',
      inject: '回灌上游数据：待整理的原料走 intentSource 那把尺（与意图节点同一份判据）——内容通道有东西就读它，为空则回落本轮任务原文，所以本节点直接挂在开始节点后面也能起步。它不读投递通道（那是给模型的话，不是原料）；「角色」Tab 的系统提示词覆写会拼在格式骨架之前。',
      produce: '产出四格，且**校验通过才写内容通道**：扶正后的 JSON 字节写 lastOutput；那份 .json 与选中模板的 .html 两条绝对路径同批进产物清单；「数据在哪 + 模板在哪 + 本轮收下了哪些栏目 + 哪几格被自动扶正过」走 Inject（只写内容通道等于下游模型一个字都收不到）；判定通道恒有结论——通过 score=100/issues=扶正说明，不通过 score=0/issues=逐条不合格点。判不通过时 lastOutput 一字不写、NodeRun.Output 回落上游原文：把判死的 JSON 塞进内容通道，下游只会渲出一张缺栏目的空白页而账面全绿，回炉还是收口是分支的事。',
      request: '组织请求：新建 eval LoopSession（constraint-{runId}-{nodeId}，非流式），ApplyNodeOverride 吃本节点的模型与提示词覆写，随后 promptOnce 发 1～(1+重问次数) 次调用；每一次都挂在那条会话的压缩入口上（newNodeCompactionTrace：本节点属「画布上真调模型」的那八类，图标点开的「配置」Tab 里有同一段压缩参数）。真实次数落在 response_json.modelConstraint.attempts。模型一个字没吐（典型形状是它去调工具了而不是回答）时**先按重问处理**：计入一次尝试，并在重问提示词里说破「这一格不需要任何工具、素材已在输入里」；直到最后一次仍不给文本才判死，报错点明「最后一次它调用的是工具而不是回答」——不伪装成「JSON 不合规」，也不因为一次沉默就把整轮打成失败。'
    },
    'template-render': {
      func: 'TemplateRenderExecutor.Execute(ctx)：trSelection 收格式勾选（留空＝三种全出；填了却一个都没认出来当场报死，且必须在动盘之前）→ 读内容通道那份简历 JSON → render.ValidateDocData 校验一次（渲染与三条转换出口都吃这份结果；落盘名里的 {点分路径} 取不到值时**不判死**，走五级回落链：边车里模型起的主干 → 该路径的值 → 上传文档名 → 数据里第一个非空文本 → 时间戳）→ artifactNameSegs + expandArtifactPaths 把网页交付件文件名里的每一枚 {点分路径} 换成段名（回落链上第一个取得出的那一级） → loadTemplate 按「模板来源」取模板字节（upstream 取产物清单最后一条 .html 并排掉本节点自己的输出，拿不到就报死；builtin 经 resolveResumeTemplate 取「模板」那一栏选中的那一份——内置九套 ∪ 该员工工作目录里已上传的那些，那一份读不到才回落 classic 并在账面点名原值）→ render.RenderBytes 渲染 → writeWorkspaceFileRel 落盘（**按主干分目录**：{__fileStem__}/{__fileStem__}.html 会先建出那层目录）→ recordArtifact → export.Convert 以页面所在目录为输出目录、以页面主干为文件主干转三种格式 → 逐条收据写内容通道 + Inject + 判定。',
      code: 'src/internal/loop/nodes/template_render.go → TemplateRenderExecutor.Execute / loadTemplate / trSelection / convertHeadline / errNoUpstreamTemplate / errUpstreamTemplateEmpty；配置读取 src/internal/loop/nodes/template_render_config.go → templateRenderCfgOf / trNotUsedNote / splitFormatList；模板解析（内置 ∪ 上传，两枚节点共用同一处）src/internal/loop/nodes/resume_template_resolve.go → resolveResumeTemplate / readResumeTemplate；渲染引擎 src/internal/template/render/render.go → RenderBytes（与工具 render_resume 同一台，missingkey=zero）；结构级判据 src/internal/template/render/docdata.go → ValidateDocData；三条出口 src/internal/template/export/export.go → Convert（pdf src/internal/template/export/pdf.go → toPdf 走 src/internal/htmlprint → Print；docx → toDocx 走 docproc；pptx → toPptx 走 pptxgen），Markdown 中转 src/internal/template/export/markdown.go；工作目录与落盘 src/internal/loop/nodes/workspace.go → workerWorkspaceDir / lastHTMLArtifact / writeWorkspaceFileRel / artifactNamePaths / artifactNameSegs / expandArtifactPaths',
      inject: '回灌上游数据：两处。① 内容通道 lastOutput——那份简历 JSON 正文，为空当场报死并把「上游模型调用约束判它不合格时不会写这一格」写进原因，而不是渲出一张空白页；先过一次 render.ValidateDocData，形状不合就报死并逐条点名（Word/PPT 的 Markdown 是照它现搭的，拿不合形状的数据去搭，出来就是一份缺栏目的文件而账面全绿）；② 产物清单 artifacts——「模板来源=upstream」时从清单挑最后一条 .html（本节点不扫工作目录，只认清单；挑的时候排掉自己那份输出，否则渲染→分支→渲染那种自环会拿渲染结果当模板再渲一遍）。它从不读投递通道。',
      produce: '产出四格 + 四份文件：网页简历与每条成功回执（.pdf / .docx / .pptx）的绝对路径追加进产物清单，**四种交付同目录、同主干**；一份逐条收据文本**覆盖**内容通道并原样 Inject（出口节点交的最终答案读这一格——上游那份 JSON 到这里已经变成文件，留一整份 JSON 当答案没有意义）；判定通道 pass=「勾选里有没有哪条没产出」，issues 第一条恒为「模板：<出处>」，随后是没产出的那几条各差什么（缺 Chrome / 纸张名不认）。部分成功照常落盘、整轮不判死；只有「压根没东西可渲染/可转」才是 error。',
      request: '不组织、也不发起任何 LLM 调用。它做的是一次本地渲染 + 最多三次本地转换：stdlib html/template 以 missingkey=zero 执行那份模板，产出的字节直接落盘，并按盘上事实回执（写完读不回来或 0 字节都算失败）；三条出口各自成单，顶多各起一次本地写手：pdf 在无头 Chrome 上打印那份网页，docx 交给 docproc 的原生写手，pptx 由 OOXML 构造器打包。用了哪个引擎逐条写进回执——用户说「Word 里字体不对」时那是唯一起手线索。致命路径（拿不到模板 / 模板是空文件 / 数据不合契约 / 格式名一个都不认）——**取不到名字不在其中**：2026-10-26 裁定它走回落链，只在判定明细里点名回落到哪一级的原因同时写进节点错误文案与 response_json.templateRender.fatal，finish="error"。'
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
  // ── 知识库面板的「主动入库」那一块（按钮 + 结果行 + 点击接线）──────────────────
  //
  // 三件都住在 01 而不是 04 的 knowledge 分支里，两个原因都是硬的：
  //  1. 那颗按钮没有任何对应的 workConfig 键，而 static_knowledge_config_contract_test.js 那一族的
  //     配对判据是按「一行一格：一个元素 id ⇔ 标签括号里的一个后端键名」取的。把无键控件混进
  //     那个分支，围栏要么把它的 id 当一钮一键的声明，要么把它当漏标注的那一格判红——两头都是假案。
  //     所以这里用 data-kb 选择器，一行都不带 id= 与括号里的拉丁文。
  //  2. 04 那份分片已经 993 行，仓库有 1000 行体量闸（repo_size_fence_test.go）。
  function alKbIngestControlsHTML() {
    return '<div class="form-group"><label>主动入库（不必等画布跑到这一颗节点）</label>' +
      '<button type="button" class="btn tiny ghost" data-kb="reindex">扫描这个目录并入库</button>' +
      '<div class="al-hint" data-kb="out"></div></div>';
  }

  // alKbIngestSummary 把后端那十个计数念成人话。口径与节点输出一致：计数用 ingest 侧，
  // 总块数用台账侧的 chunkCount（一次增量之后 res.chunks 只是本轮新写的那部分）。
  function alKbIngestSummary(d) {
    var i = (d && d.ingest) || {}, b = (d && d.base) || {};
    var parts = ['新增 ' + (i.added || 0), '重灌 ' + (i.updated || 0), '未变 ' + (i.unchanged || 0)];
    if (i.pruned) parts.push('剪掉 ' + i.pruned);
    if (i.skipped) parts.push('跳过（超出单篇上限） ' + i.skipped);
    if (i.failed) parts.push('失败 ' + i.failed);
    var line = parts.join(' / ') + '，本轮写入 ' + (i.chunks || 0) + ' 块，全库现 ' + (b.chunkCount || 0) +
      ' 块，用时 ' + ((i.durationMs || 0) / 1000).toFixed(1) + ' 秒';
    // 第一行念的是后端**真正用到**的那份账（库名 ← 目录）：两格留空时它才是推出来的缺省，
    // 用户必须看得见灌进了哪儿，否则按钮与画布上那颗节点各认一份账也没人发现。
    var html = '<div class="al-hint">这份账：' + esc(b.name || '—') + ' ← ' + esc(b.sourcePath || '—') + '</div>';
    html += '<div class="al-hint">' + esc(line) + '</div>';
    if (i.errors && i.errors.length) {
      html += '<div class="al-test-err">' + esc(i.errors.join('；')) + '</div>';
    }
    return html;
  }

  /** 画布侧的路径选择：根目录 = 当前 worker 的工作目录（绝对路径只能问后端拿，前端拼不出来）。
   *  问不到就把 root 留空，DirPicker 会退回全局工作区——选择器还能用，只是起点不是这名员工。 */
  function alPickWorkerPath(initial, mode, onPick) {
    var wid = alWid();
    var root = wid
      ? api('GET', API_WORKER + '/' + encodeURIComponent(wid) + '/workspace')
        .then(function (d) { return (d && d.dir) || ''; })
        .catch(function () { return ''; })
      : Promise.resolve('');
    root.then(function (dir) {
      window.DirPicker.open(initial, onPick, { mode: mode, root: dir });
    });
  }

  function alBindKbIngest(m) {
    var pick = m.body.querySelector('[data-kb="pick-root"]');
    if (pick && pick.dataset.kbPickBound !== '1') {
      pick.dataset.kbPickBound = '1';
      pick.addEventListener('click', function () {
        var input = m.body.querySelector('#alCfgKbRoot');
        alPickWorkerPath(input ? input.value.trim() : '', 'dir', function (picked) {
          if (!input) return;
          input.value = picked;
          input.dispatchEvent(new Event('input', { bubbles: true }));
        });
      });
    }
    var btn = m.body.querySelector('[data-kb="reindex"]');
    if (!btn) return;
    // 与下面模板那颗同一条口径：配置 Tab 每重绘一次就会被重调一次，
    // 重复挂监听 = 点一次灌两遍库（两轮切块嵌入，账面还会各说各的）。
    if (btn.dataset.kbBound === '1') return;
    btn.dataset.kbBound = '1';
    var out = m.body.querySelector('[data-kb="out"]');
    btn.addEventListener('click', function () {
      // 取的是两格的**现值**而不是已落库的 cfg：用户改了目录没点保存，也应该灌他刚填的那一份，
      // 否则按钮与旁边那颗「保存」各认一份货币，症状是「按了按钮、进库的是上一个目录」。
      // 两格都允许留空，缺省由后端那一条链推（目录＝这个员工的工作目录，库名＝那份目录本身）：
      // 前端不再自己拦一遍，否则「面板说能留空、按钮却拦着不让按」就是两套口径，
      // 而推不出缺省时后端返回的那句 400 会点名到底缺哪一格、该去哪儿填。
      var name = val(m, 'alCfgKbName').trim();
      var root = val(m, 'alCfgKbRoot').trim();
      out.innerHTML = '<div class="al-test-loading">扫描中：逐篇切块再逐条嵌入，目录大要几分钟。</div>';
      btn.disabled = true;
      api('POST', API_WORKER + '/' + encodeURIComponent(alWid()) + '/knowledge/bases',
        { name: name, sourcePath: root })
        .then(function (d) { out.innerHTML = alKbIngestSummary(d); })
        .catch(function (e) {
          out.innerHTML = '<div class="al-test-err">' + esc((e && e.message) || '入库失败') + '</div>';
        })
        .finally(function () { btn.disabled = false; });
    });
  }

  // ── Word 模板节点的「上传模板」那一块（选文件即读样式 + 结果行 + 接线）───────────────
  //
  // 与上面知识库那块同住 01、同用 data-* 选择器，两条理由与 alKbIngestControlsHTML 头上那两条一模一样：
  // 这几件控件没有对应的 workConfig 键，混进 04 的「一行一格」配对围栏只会造出假案；04 那份分片顶着 1,000 行闸。
  //
  // 2026-10-20 用户裁定：上传**不再落盘**。后端收下字节当场读出样式表，回执把整张快照递回来；
  // 前端把它暂存在弹窗实例 m 的 m._wtPendingStyles，点「保存」时由 04 的读回分支写进本节点的
  // workConfig.templateStyles——节点执行时读这份快照，不再去工作目录翻文件。
  // m._wtClearEmbed 是「清除内嵌模板」的暂存意向：同样只在点「保存」时生效。
  //
  // 2026-10-20 第二轮（用户报「上传点击保存，再打开模板名就没了」之后裁定）：**选中即上传**。
  // 旧形状是「选文件 → 再点一颗『上传选中的模板』」，而那颗粒 .btn.tiny.ghost 在深色面板上
  // 渲染出来跟一行说明文字一模一样（真机截图里它就在虚线框下面、灰字、没有边框），用户选完文件
  // 看见框里换成了文件名、以为已经传完，直接点保存 ⇒ 暂存是空的 ⇒ 落库没有 templateStyles ⇒
  // 重开就是「还没有内嵌模板」。换成自动之后这条路只剩两步：选文件（或拖进来）→ 保存。
  // 之所以整颗按钮删掉而不是给它加边框：这一族已经因为「多一步」栽过一次，少一步就不会再漏。
  //
  // 暂存活在弹窗实例 m 上（而不是模块级变量）：每一颗被打开/新建的节点都拿到一份全新的 m，
  // 跨弹窗不会串台（上一个节点上传过没保存、带进下一个节点的库无从发生），切类型重绘配置 Tab
  // 也不会触动它——旧形状把暂存放在模块级、又跟着 alBindWtTemplateUpload 被清零，表现同样是
  // 「上传了也保存了却还是没有模板」。绑在 m 上后这整类漏写都消失了。
  // m._wtBusy 是「这一次自动上传还在飞」：保存时据此拦一下（否则保存与回执赛跑，落库的可能是空）。

  // alWtTemplateUploadControlsHTML 上传那一块（2026-10-20 第三次改判：**样式清单住进这个框里**）。
  //
  // 上一版把清单单开成一张 .al-wt-styles 卡片排在框下面，真机截图里就成了「框 → 一句回执 →
  // 一句状态 → 一整块清单」四段在说同一件事；那块 220px 的滚动区还把下面的「条数上限」顶得
  // 几乎贴在一起。现在框里只有三层：文件那一行（名字 · 条数 · 大小 · 状态徽标 · 更换/清除）、
  // 样式清单（框内滚动）、空态那两行大字（选过之后收起）。哪一份、几条、存没存进节点，
  // 一眼全在同一处，框外只剩「点保存才生效」一句。
  //
  // raw 是节点里已存的那份快照原文（workConfig.templateStyles）：首屏就照它画，
  // 免得「明明存过却先闪一个空框」。上传回执与它同形状（同一份 StyleTemplate），故共用一套渲染。
  function alWtTemplateUploadControlsHTML(raw) {
    var v = alWtStylesOf(raw);
    var rows = alWtStylesListHTML(raw);
    var on = !!v.src;
    return '<div class="form-group"><label>上传 Word 样式（只收 .docx；选中即读取样式，原文档不保留）</label>' +
      // 2026-10-19 用户裁定：原生 file input 那枚系统白底「选择文件」按钮压在深色面板上
      // 是两套风格各说各话，换成本仓既定的 dropzone 款（形状出处是 17 分片的 .kbup-dropzone，
      // 2026-10-11 用户指定）。原生 input 仍在（fetch 要从它拿 FileList），只是隐掉不出场。
      '<div class="al-wt-drop' + (on ? ' has-files' : '') + '" data-wt="drop" role="button" tabindex="0" ' +
        'aria-label="点击选择 .docx 模板，选中即读取样式，可多选，也支持拖入">' +
        '<svg class="al-wt-icon" viewBox="0 0 24 24" width="22" height="22" aria-hidden="true">' +
          '<path d="M12 15V4M12 4L7.5 8.5M12 4l4.5 4.5M5 20h14" fill="none" stroke="currentColor" ' +
            'stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"/></svg>' +
        '<div class="al-wt-title">点击选择 .docx 模板</div>' +
        '<div class="al-wt-sub">选中即读出样式（多选只保存第一份），也可以直接把文件拖进来</div>' +
        // 文件那一行：名字、条数、大小、状态徽标、更换/清除。徽标分「已保存 / 待保存」——
        // 上一版用三行中文反复交代的那件事，现在压成一枚 pill。
        '<div class="al-wt-file" data-wt="file"' + (on ? '' : ' hidden') + '>' +
          '<span class="al-wt-fname" data-wt="picked">' + esc(v.src || '') + '</span>' +
          '<span class="al-wt-meta" data-wt="meta">' + esc(on ? (v.styles.length + ' 条样式') : '') + '</span>' +
          '<span class="al-wt-state is-saved" data-wt="state"' + (on ? '' : ' hidden') + '>已保存</span>' +
          '<span class="al-wt-acts">' +
            '<button type="button" class="al-wt-act" data-wt="replace">更换</button>' +
            '<button type="button" class="al-wt-act" data-wt="clear">清除</button>' +
          '</span>' +
        '</div>' +
        // 样式清单就住在这个框里（框内滚动），不再单开一块、不再自带标题行——
        // 「哪一份、几条」已经由上面那一行说了，清单自己只需要回答「每条长什么样」。
        '<div class="al-wt-styles" data-wt="wtstyles"' + (rows ? '' : ' hidden') + '>' + rows + '</div>' +
      '</div>' +
      '<input data-wt="pick" type="file" accept=".docx" multiple>' +
      '<div class="al-hint" data-wt="out"></div></div>';
  }

  // alWtFileSize 把字节数念成人话（B/KB/MB 三档）。
  //
  // 为什么不复用 app.js 的 fmtSize：那份住在 app.js 自己的 IIFE 里、没有挂到 window
  // （本文件头上那行「复用 app.js 暴露的全局」清单里没有它），在浏览器里点一次上传真实报的就是
  // 「fmtSize is not defined」。02b 的 alKbUploadFileSize 同一形状、也住在它的闭包里，
  // 两处各一份是这套分片结构的既有代价，不是这里新造的。
  function alWtFileSize(n) {
    var v = Number(n || 0);
    if (v < 1024) return v + ' B';
    var kb = v / 1024;
    if (kb < 1024) return (Math.round(kb * 10) / 10) + ' KB';
    return (Math.round(kb / 1024 * 10) / 10) + ' MB';
  }

  // ── 快照读侧：把一份 StyleTemplate 原文翻成面板画得出来的那几样 ─────────────────────
  //
  // ⚠ 键名有两套，必须都认（2026-10-20 真机踩到）：节点里存的 templateStyles 是 Go 结构体
  // 直接 json.Marshal 出来的（spi.StyleTemplate / StyleDef / ParaPatch / CharPatch 都没有 json 标签），
  // 所以盘上那份是 Source / Styles / Name / BasedOn / IsPara / Para / Char…；
  // 而 word_typeset 收的 styles 参数是小写下划线（styleWire 那一族）。
  // 上一版只认小写，于是每一条都取不到名字与属性——表现正是截图里十条「（无名字）段落族」、
  // 一条属性都不显示。两套都认，才既画得出已存快照、也画得出上传回执（两者本来就是同一份东西）。

  // alWtAny 取第一个「有值」的参数（''/null/undefined 算没写；false 与 0 算有值，
  // 因为「明写不加粗」「大纲级别 0」都是真事实）。
  function alWtAny() {
    for (var i = 0; i < arguments.length; i++) {
      var v = arguments[i];
      if (v !== undefined && v !== null && v !== '') return v;
    }
    return '';
  }

  // alWtStyleOf 一条样式归一化：两套键名合成一份，上层只认这一份。
  // 行距在快照里是 {"Line":{"Rule":"auto","Value":1.5}} 这一格结构（不是两个平铺字段）。
  function alWtStyleOf(st) {
    var o = st || {};
    var p = o.para || o.Para || {};
    var c = o.char || o.Char || {};
    var line = p.Line || null;
    return {
      id: alWtAny(o.id, o.ID),
      name: alWtAny(o.name, o.Name),
      isChar: alWtAny(o.type, o.Type) === 'character' || o.IsPara === false,
      basedOn: alWtAny(o.based_on, o.BasedOn),
      font: alWtAny(c.font, c.Font),
      fontEA: alWtAny(c.font_east_asia, c.FontEastAsia),
      sizePt: alWtAny(c.size_pt, c.SizePt),
      bold: alWtAny(c.bold, c.Bold),
      italic: alWtAny(c.italic, c.Italic),
      underline: alWtAny(c.underline, c.Underline),
      color: alWtAny(c.color, c.Color),
      highlight: alWtAny(c.highlight, c.Highlight),
      align: alWtAny(p.align, p.Align),
      lineRule: alWtAny(p.line_rule, line && line.Rule),
      lineValue: alWtAny(p.line_value, line && line.Value),
      spaceBefore: alWtAny(p.space_before_pt, p.SpaceBeforePt),
      spaceAfter: alWtAny(p.space_after_pt, p.SpaceAfterPt),
      indentFirstPt: alWtAny(p.indent_first_pt, p.IndentFirstPt),
      indentFirstChars: alWtAny(p.indent_first_chars, p.IndentFirstChars),
      outline: alWtAny(p.outline_level, p.OutlineLevel),
      keepNext: alWtAny(p.keep_next, p.KeepNext)
    };
  }

  // alWtStylesOf 一份快照原文 → { src, styles }。解不开只当没有：坏快照由节点执行时报死并指路
  // （重新上传一次即可修复），面板在这里报错只会让用户不知道点哪儿。
  function alWtStylesOf(raw) {
    var out = { src: '', styles: [] };
    var o = null;
    try { o = JSON.parse(raw || ''); } catch (e) { return out; }
    if (!o) return out;
    out.src = alWtAny(o.Source, o.source);
    var list = o.Styles || o.styles || [];
    for (var i = 0; i < list.length; i++) out.styles.push(alWtStyleOf(list[i]));
    return out;
  }

  // alWtStylesListHTML 快照里的样式逐条排成清单（名字 + 段落/字符族 + 简写属性）。
  // 这份 HTML 直接住在上传框里（见 alWtTemplateUploadControlsHTML），带自己的滚动，不另开卡片。
  function alWtStylesListHTML(raw) {
    var v = alWtStylesOf(raw);
    var html = '';
    for (var i = 0; i < v.styles.length; i++) {
      var s = v.styles[i];
      html += '<div class="al-wt-style">' +
        '<span class="al-wt-style-name">' + esc(s.name || s.id || ('第 ' + (i + 1) + ' 条')) + '</span>' +
        '<span class="al-wt-style-kind">' + (s.isChar ? '字符' : '段落') + '</span>' +
        '<span class="al-wt-style-attrs">' + esc(alWtStyleAttrs(s)) + '</span>' +
        '</div>';
    }
    return html;
  }

  // alWtAlignName 对齐枚举念成人话（both 是 OOXML 的两端对齐，直译「both」没人看得懂）。
  function alWtAlignName(a) {
    var names = { both: '两端对齐', left: '左对齐', right: '右对齐', center: '居中', distribute: '分散对齐' };
    return names[a] || ('对齐 ' + a);
  }

  // alWtStyleAttrs 一条样式给面板看的简写属性（最常看的那几枚，不求全——完整清单在节点执行后的明细里）。
  // 一条都没写时给一句「只继承文档默认值」而不是留空：空着会被当成「面板没渲染出来」。
  function alWtStyleAttrs(s) {
    var seg = [];
    if (s.font) seg.push('西文 ' + s.font);
    if (s.fontEA) seg.push('中文 ' + s.fontEA);
    if (s.sizePt) seg.push(s.sizePt + 'pt');
    if (s.bold) seg.push('加粗');
    if (s.italic) seg.push('斜体');
    if (s.underline) seg.push('下划线');
    if (s.color) seg.push('色 ' + s.color);
    if (s.highlight) seg.push('高亮 ' + s.highlight);
    if (s.align) seg.push(alWtAlignName(s.align));
    if (s.lineRule && s.lineValue) seg.push('行距 ' + s.lineValue + (s.lineRule === 'auto' ? ' 倍' : 'pt'));
    if (s.spaceBefore) seg.push('段前 ' + s.spaceBefore + 'pt');
    if (s.spaceAfter) seg.push('段后 ' + s.spaceAfter + 'pt');
    if (s.indentFirstChars) seg.push('首行 ' + s.indentFirstChars + ' 字');
    else if (s.indentFirstPt) seg.push('首行 ' + s.indentFirstPt + 'pt');
    if (s.outline !== '') seg.push('大纲 ' + s.outline);
    if (s.basedOn) seg.push('基于 ' + s.basedOn);
    if (!seg.length) seg.push('只继承文档默认值');
    return seg.join('，');
  }

  // alWtPaintWtCard 把「框里那一份」照一个状态画出来：
  //   saved   ＝已落库的快照（首屏、或切类型重绘后的回显）
  //   pending ＝刚读出、还没点保存（m._wtPendingStyles，配 m._wtPendingBytes 报原文件大小）
  //   cleared ＝已标记清除（点保存之后这一格就没有样式了）
  // 四个入口——首屏、上传回执、重绑定回显、点清除——全走这一处：四处各拼一份 HTML 的话，
  // 迟早有一处漂成「框里说三条、清单里四条」。
  function alWtPaintWtCard(m, kind, raw, bytes) {
    if (!m || !m.body) return;
    var file = m.body.querySelector('[data-wt="file"]');
    var drop = m.body.querySelector('[data-wt="drop"]');
    var listEl = m.body.querySelector('[data-wt="wtstyles"]');
    var v = alWtStylesOf(raw);
    var on = (kind === 'saved' || kind === 'pending') && !!v.src;
    if (file) file.hidden = !on;
    if (drop) drop.classList.toggle('has-files', on);
    if (listEl) {
      var rows = on ? alWtStylesListHTML(raw) : '';
      listEl.innerHTML = rows;
      listEl.hidden = !rows;
    }
    if (!on) return;
    var nm = m.body.querySelector('[data-wt="picked"]');
    if (nm) nm.textContent = v.src;
    var meta = m.body.querySelector('[data-wt="meta"]');
    if (meta) meta.textContent = v.styles.length + ' 条样式' + (bytes ? ' · ' + alWtFileSize(bytes) : '');
    var st = m.body.querySelector('[data-wt="state"]');
    if (st) {
      st.hidden = false;
      st.textContent = (kind === 'saved') ? '已保存' : '待保存';
      st.className = 'al-wt-state ' + ((kind === 'saved') ? 'is-saved' : 'is-pending');
    }
  }

  // alWtUploadNote 上传回执里**不重复**框里已经显示的那几样（名字 / 条数 / 大小，都在文件行上），
  // 只留「多选只存第一份」这一句：旧版三行回执与状态行说的是同一件事，纯噪音
  // （2026-10-20 用户指着截图说「这四段看得很累」）。
  function alWtUploadNote(d) {
    var list = (d && d.templates) || [];
    if (list.length > 1) {
      return '<div class="al-hint">收到 ' + list.length + ' 份，只保存第 1 份（' +
        esc(list[0].name || '') + '）的样式。</div>';
    }
    return '';
  }

  function alBindWtTemplateUpload(m) {
    var pick = m.body.querySelector('[data-wt="pick"]');
    // 同一个 input 只接一次线：切类型时配置 Tab 会整块重绘并重调本函数（见 04b 的 updateTabs），
    // 重复 addEventListener 的后果是选一次文件发两遍上传（两遍 fetch、两遍回执互相打架）。
    // 重绘出来的是新 DOM，天然没有这枚标记 ⇒ 新的 dropzone 一定被接上。
    // 判据锚点从旧形状那颗按钮换成这枚 input：按钮已经整颗退场（选中即上传，见函数头注释里那段裁定）。
    if (!pick) return;
    if (pick.dataset.wtBound === '1') return;
    pick.dataset.wtBound = '1';
    var out = m.body.querySelector('[data-wt="out"]');
    var drop = m.body.querySelector('[data-wt="drop"]');
    var clearBtn = m.body.querySelector('[data-wt="clear"]');
    var replaceBtn = m.body.querySelector('[data-wt="replace"]');
    // 暂存（m._wtPendingStyles / m._wtClearEmbed）住在弹窗实例 m 上，本函数只读写它、绝不在这里清零：
    // 切类型重绘配置 Tab 时本函数会被再次调用，但旧 DOM 的监听随旧 DOM 一起没了、新绑的是新 DOM，
    // 暂存跟着 m 走、与面板重绘解耦——不会因「切类型到别类（本类控件已从 DOM 消失）再切回来」而被抹掉。
    if (m._wtPendingStyles) {
      // 切类型回来（或重绑时）把已暂存的那一份整块重画：文件行 + 清单 + 「待保存」徽标，
      // 免得用户以为白做了一遍，也免得框里显示的还是落库那份旧的。
      alWtPaintWtCard(m, 'pending', m._wtPendingStyles, m._wtPendingBytes);
      if (out) out.innerHTML = '';
    }
    if (clearBtn) {
      clearBtn.addEventListener('click', function (e) {
        // 按钮住在框里：不拦一下，点「清除」会顺带触发框身的「再选一份」。
        e.stopPropagation();
        m._wtPendingStyles = '';
        m._wtPendingBytes = 0;
        m._wtClearEmbed = true;
        alWtPaintWtCard(m, 'cleared', '');
        if (out) {
          out.innerHTML = '<div class="al-hint">已标记清除：点「保存」后本节点不再带样式快照，' +
            '执行时就没有模板了（这一格配成「缺模板时＝跳过」则只投一句「本轮没有模板」，否则整轮判死）。</div>';
        }
      });
    }
    if (replaceBtn) {
      // 「更换」与点框身是同一个动作，只是它比「点空白处试试」更明确——框里现在有清单，
      // 空白处不再那么好找。
      replaceBtn.addEventListener('click', function (e) {
        e.stopPropagation();
        pick.click();
      });
    }
    // alWtUploadFiles 这一族唯一的一条上传出口：选中/拖入即读样式（2026-10-20 第二轮裁定）。
    // 旧形状要多点一颗「上传选中的模板」，而那颗粒 ghost 按钮在深色面板上跟一行说明文字没有区别，
    // 用户选完文件看见框里换成了名字就以为传完了。现在没有第二颗按钮可漏点。
    // 扩展名、大小、文件名合不合法一律交给后端逐条点名（前端再判一遍就是两套口径，
    // 而且报不出「是哪一份不合用」）。
    function alWtUploadFiles(files) {
      if (!files || !files.length) return;
      var fd = new FormData();
      for (var i = 0; i < files.length; i++) fd.append('files', files[i]);
      // 连选两次时只认最后一次的回执：否则慢的那一次后落地，会把刚选的那份覆盖成旧的。
      var seq = (m._wtSeq = (m._wtSeq || 0) + 1);
      m._wtBusy = true;
      if (out) out.innerHTML = '<div class="al-test-loading">读取样式表中…（当场解析，原文档不落盘）</div>';
      fetch(API_WORKER + '/' + encodeURIComponent(alWid()) + '/agentloop/word-template/uploads',
        { method: 'POST', body: fd })
        .then(function (res) {
          return res.text().then(function (txt) { return { status: res.status, txt: txt }; });
        })
        .then(function (r) {
          var j = null;
          try { j = JSON.parse(r.txt); } catch (err) { throw new Error('回包不是 JSON（HTTP ' + r.status + '）'); }
          if (!j || j.ok !== true) throw new Error((j && j.message) || '模板上传失败');
          return j.data || {};
        })
        .then(function (d) {
          if (seq !== m._wtSeq) return; // 已有更新的一次选择在飞：这一份回执作废
          var first = (d.templates && d.templates[0]) || null;
          if (first && first.styles) {
            // 新快照压掉旧的，也撤销「清除」的意向：用户最后说的是「用这一份」。
            m._wtPendingStyles = first.styles;
            m._wtPendingBytes = first.bytes || 0;
            m._wtClearEmbed = false;
            // 框里整块重画（文件行 + 清单 + 「待保存」徽标）：名字/条数/大小只在文件行那一处说，
            // 回执位不再重复念一遍。
            alWtPaintWtCard(m, 'pending', m._wtPendingStyles, m._wtPendingBytes);
          }
          // input 必须清空：同一个文件再选一次不会触发 change（选择器认为「没变」），
          // 而界面看着像「又读了一遍」。
          pick.value = '';
          if (out) out.innerHTML = alWtUploadNote(d);
        })
        .catch(function (e) {
          if (seq !== m._wtSeq) return;
          if (out) out.innerHTML = '<div class="al-test-err">' + esc((e && e.message) || '模板上传失败') + '</div>';
        })
        .then(function () { if (seq === m._wtSeq) m._wtBusy = false; });
    }
    if (drop) {
      drop.addEventListener('click', function (e) {
        // 框里现在装着清单：点清单（滚动、选字）或点按钮时不该弹文件选择器——
        // 否则「想看清楚一条样式」就变成了「误触重传」。
        if (e.target && e.target.closest &&
          (e.target.closest('[data-wt="wtstyles"]') || e.target.closest('button'))) return;
        pick.click();
      });
      drop.addEventListener('keydown', function (e) {
        if (e.key === 'Enter' || e.key === ' ') { e.preventDefault(); pick.click(); }
      });
      // 拖入与点击走同一本账：drop 落下的 FileList 直接赋给 input.files，
      // 后续上传/清空全走原路，一行都不多养。
      ['dragenter', 'dragover'].forEach(function (n) {
        drop.addEventListener(n, function (e) { e.preventDefault(); drop.classList.add('dragover'); });
      });
      ['dragleave', 'drop'].forEach(function (n) {
        drop.addEventListener(n, function (e) { e.preventDefault(); drop.classList.remove('dragover'); });
      });
      drop.addEventListener('drop', function (e) {
        if (e.dataTransfer && e.dataTransfer.files && e.dataTransfer.files.length) {
          pick.files = e.dataTransfer.files;
          alWtUploadFiles(pick.files);
        }
      });
    }
    pick.addEventListener('change', function () {
      alWtUploadFiles(pick.files);
    });
  }

  // 调色板节点顺序（多出 judge/branch/validate/intent/plan/summarize/compress/knowledge/repl，
  // 以及简历成稿那两枚 model-constraint / template-render）。
  // 顺序必须与后端 dao/node_iface.go 的 ifaceTypeKeys 逐位相同：那份表是「接口页签 + 侧栏名单」
  // 的宿主，dao 侧的判据用例按位比键与中文名，两处各排各的就会让页签标题挂到别的类型上。
  // 刻意没有 compact：那是 v10 迁移摘掉的独立「上下文压缩」节点，那种压缩现在是长在会调模型的那
  // 八类节点图标上的入口（单击图标进「配置」Tab，见 AL_COMPACT_FIELDS），画布上不再单独拖得出它。
  // compress 与它不是一回事：那一格压会话历史与本轮投递，本节点压的是画布上流动的那份产出。
  var AL_PALETTE = ['start', 'model', 'tools', 'plan', 'summarize', 'compress', 'knowledge', 'word-template', 'model-constraint', 'repl', 'judge', 'branch', 'intent', 'validate', 'e2e', 'template-render', 'end'];

  // 节点分类（wxbot 六分色）：侧栏分组标题 + 卡片配色 + 小地图色块三处共用同一份表，
  // 一处改值三处同步，不允许「侧栏里叫控制、卡片上是另一个色」。
  var AL_NODE_CATS = { trigger: '触发器', env: '环境', chat: '会话', action: '动作', control: '控制', ext: '扩展' };
  var AL_NODE_CAT = {
    start: 'trigger', end: 'trigger',
    tools: 'env', repl: 'env',
    model: 'chat', summarize: 'chat', compress: 'chat', knowledge: 'chat', 'word-template': 'chat',
    'model-constraint': 'chat',
    e2e: 'action', validate: 'action', 'template-render': 'action',
    judge: 'control', branch: 'control', intent: 'control',
    plan: 'ext'
  };
  // 侧栏名单那一行的短说明（NODE_DESCRIPTIONS 是弹窗里的整段说明书，塞不进列表）。
  var AL_NODE_BRIEF = {
    start: '循环入口：建会话、落读数',
    end: '循环出口：交最终答案并停止',
    model: '调 LLM 生成回复',
    tools: '执行模型请求的工具调用',
    repl: '把模型写的代码投进常驻内核',
    plan: '驱动步骤队列（规划与取步）',
    summarize: '一次调用把长产出压短',
    compress: '长产出切段蒸馏再归并',
    knowledge: '向量召回资料块并注入',
    'word-template': '从模板提取样式并注入',
    'model-constraint': '只交合模板的简历 JSON',
    'template-render': '渲网页简历并转 pdf/word/ppt',
    judge: '评判上一步产出 pass/fail',
    branch: '按规则选一条出边',
    intent: '先分类再分流',
    validate: '校验闸门：通过则继续',
    e2e: '端到端测试评估产出'
  };
  function alNodeCat(t) { return AL_NODE_CAT[t] || 'ext'; }
  function alNodeBrief(t) { return AL_NODE_BRIEF[t] || ''; }

  // E2E 测试节点默认启用的工具白名单（与后端 loop/dao/templates.go E2EDefaultToolNames 保持一致）。
  // 不在名单中的内置工具默认对 E2E 节点不可见；技能 / MCP 默认继承 worker 勾选，节点级可再调整。
  // 脚本化验证循环下，浏览器由外部 runner 统一驱动，模型只写 spec + 修复产出文件，故不含任何 browser_*。
  var AL_E2E_DEFAULT_TOOLS = [
    'read_file', 'write_file', 'list_dir', 'create_files', 'search_replace',
    'run_terminal_cmd'
  ];

  // 工具分组中文映射（与 app.js 的 GROUP_LABELS 保持一致）。
  // ps = PS 设计那一族（绘制/选区/调色 + PSD 读写导出），它与「通用图片」是两种能力，
  // 分组一拆，面板里点得到的东西才与画布上那张「PS 设计师」的承诺对得上。
  var TOOL_GROUP_LABELS = {
    core: '核心', file: '文件', search: '搜索', shell: '命令行', plan: '计划',
    worker: '管理', browser: '浏览器', studio: '工作室',
    skill: '技能', mcp: 'MCP', ps: 'PS 设计',
    // doc_proc = 只读/定点改写的多格式那一格；word_proc = 写侧只吃 .docx 的 Word 排版族。
    doc_proc: '文档读写', word_proc: 'Word 排版',
    // yolo = 目标检测/标注/数据集/训练四枚（面板与能力页同值，见 static_word_group_fence_test.go）。
    yolo: '目标检测与训练',
    // agent_desktop = 桌面自动化那一族（与 app.js 的 TOOL_TREE_GROUP_LABELS 同值）。
    // 缺这一项时 alToolGroupLabel 的兜底会把原始 key "agent_desktop" 直接显示在画布节点工具白名单里。
    agent_desktop: '桌面自动化'
  };
  function alToolGroupLabel(g) { return TOOL_GROUP_LABELS[g] || g || '未分组'; }
  // 工具分组展示顺序（常用在前，动态扩展如 skill/mcp 紧随其后）。
  var TOOL_GROUP_ORDER = ['core', 'file', 'doc_proc', 'word_proc', 'search', 'yolo', 'shell', 'plan', 'browser', 'worker', 'skill', 'mcp', 'studio', 'ps', ''];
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
    // 确认走页面内 confirmDialog（与「加载默认画布」那一条链同一出口），不再弹浏览器原生窗。
    return confirmDialog('切换默认类型会清空当前画布并重载为「' + type + '」对应的默认流程，确定？').then(function (ok) {
      if (!ok) return undefined;
      return api('POST', alBaseOf(wid) + '/reset', { type: type }).then(function (g) {
        _alLoop = g;
        if (typeof _alCanvasReload === 'function') { _alCanvasReload(); }
        else if (typeof reloadCanvas === 'function') { reloadCanvas(); }
        toast('已切换为「' + type + '」默认流程', 'ok');
        return g;
      }).catch(function (e) { toast((e && e.message) || '切换类型失败', 'err'); });
    });
  }
  window.setAgentLoopType = setAgentLoopType;
  function alBaseOf(wid) { return API_WORKER + '/' + encodeURIComponent(wid) + '/agentloop'; }

  // ---------- 画布弹窗 ----------
