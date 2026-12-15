  // ==================================================== 工作流面板：无任值守的工作流画布
  //
  // 模仿定时任务面板（16e-scheduled-tasks.js），但后端走 /api/ai/workflows，节点类型换成
  // 工作流那一套（wf_start / wf_model / wf_classify / wf_discover / wf_match / wf_tailor /
  // wf_review / wf_apply / wf_followup / wf_end，对齐 agentloop 默认画布与 applypilot 子 Agent）。
  // 画布与 agentloop / 定时任务同构：复用 .rf-cnode / .rf-cpal 那套全局卡片（style.css/06），
  // 可拖拽移动、从输出端口拖到另一节点输入端口连线、单击连线删除、× 移除节点、双击看属性。
  // 新建工作流已改为内联：右键菜单「新建工作流」直接在右栏铺「简历 + 招聘源」两节点画布（见 16k），不弹窗。
  //
  // 住 IIFE 内、编号 16f：同 16e 的理由——掉到 IIFE 外就拿不到 api()/toast()/el()/$ 这些闭包符号。

  // 节点类型图标（复用 .rf-pal-ico 描边画法，颜色由 --nc 给）。
  var WF_ICON = '<svg class="rf-pal-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="8.5"/><path d="M12 7.5V12l3.2 2.2"/></svg>';

  // 工作流节点类型 → agentloop 卡片分类（决定 .rf-<cls> / --nc 六分类色）。与 style.css/06 的
  // .rf-cnode.rf-* 表一一对应，不能自己发明类名（--nc 会失效、图标变透明）。
  var WF_NODE_META = {
    wf_start:    { rf: 'start',         cat: 'trigger', label: '开始',         brief: '工作流入口' },
    wf_model:    { rf: 'model',         cat: 'chat',    label: '模型思考',     brief: 'LLM 推理与决策' },
    wf_classify: { rf: 'judge',         cat: 'control', label: '是否调用工具', brief: '判断是否需要执行工具链' },
    wf_discover: { rf: 'tools',         cat: 'env',     label: '发现职位',     brief: '从招聘站点适配器拉取岗位' },
    wf_match:    { rf: 'knowledge',     cat: 'chat',    label: '匹配评分',     brief: '按评分算法匹配岗位与简历' },
    wf_tailor:   { rf: 'word-template', cat: 'chat',    label: '定制简历',     brief: '按岗位定制简历内容' },
    wf_review:   { rf: 'validate',      cat: 'action',  label: '人工审核',     brief: '达阈值进人工审核/自动投递' },
    wf_apply:    { rf: 'e2e',           cat: 'action',  label: '投递',         brief: 'Playwright 自动投递' },
    wf_followup: { rf: 'repl',          cat: 'env',     label: '跟进',         brief: '投递后状态跟进' },
    wf_end:      { rf: 'end',           cat: 'trigger', label: '结束',         brief: '工作流出口' },
    // 聊天录入：经验工作流的可复用入口。默认内容＝原会话输入的任务原文，运行时可改成新需求。
    wf_input:    { rf: 'model',         cat: 'chat',    label: '聊天录入',     brief: '默认原任务，可录入新需求' }
  };
  // 卡片尺寸与端口中点（与 style.css/06 的 .rf-cnode 96×80、.rf-ctext top:88 同值）。
  var WF_CV_W = 96, WF_CV_H = 80, WF_CV_STEP = 176, WF_CV_ROW = 168;
  // 开始节点限 1 个（与定时任务的触发器同一判据）。
  var WF_SINGLETON = { wf_start: true };

  // 编辑器本地状态：wfEdit.nodes（含 x/y）+ wfEdit.edges；wfSeq 供新节点编号。
  var wfEdit = null;
  var wfWfs = [];
  var wfFolders = []; // 左栏目录树：{id,name,parentId}，前端按 parentId 拼任意层级
  var wfWfsReadCause = ''; // 非空＝这一趟列表压根没读到；左栏必须说病因，不许留着上一轮那棵树
  var wfSelectedNode = null;
  // 批次 14 之后这一枚「保存」一次点要写两份（窗里那一族的文件 + 画布），在途期间不许再按第二次：
  // 两条链子并行就是档案被 PUT 两遍、画布被后到那一次盖掉。
  var wfSaveBusy = false;
  var wfSeq = 0;
  var wfDrag = null;
  var wfLink = null;

  /** 打开工作流面板：拉列表，重置编辑器。搜索框每次打开都清空（浏览器 autofill 会塞旧值）。 */
  function openWorkflowModal() {
    closeTsMenu();
    workTabOpen('workflow');
    wfEdit = null;
    // 重置选中态时把「应用到当前会话」一并收起：否则关掉编辑器再开面板，
    // 按钮还挂着上一条经验工作流，点了却去操作一个 null 的 wfEdit。
    wfRenderExperienceToolbar();
    var ed = $('#wfEdit'); if (ed) ed.hidden = true;
    var em = $('#wfEmpty'); if (em) em.hidden = false;
    var q = $('#wfWfSearch'); if (q) q.value = '';
    // 员工候选必须在开窗之前备好：「新建工作流」那一扇窗里的下拉是现拼候选（wfWorkerOptsHtml），
    // 而冷启动（盘上一条工作流都没有）时谁都走不到 wfSelectWf——不预取就是窗里只有一枚「（未绑定）」，
    // 与盘上真有员工这件事长一模一样。绑定行整族删除（批次 11）之后，这一趟是唯一的前置备料。
    wfLoadWorkers();
    wfLoadWfs().catch(fail);
  }

  /** 拉工作流列表并渲染左栏。 */
  function wfLoadWfs() {
    return api('GET', '/api/ai/workflows').then(function (d) {
      wfWfsReadCause = '';
      wfWfs = (d && d.workflows) || [];
      wfFolders = (d && d.folders) || [];
      wfRenderList();
    }).catch(function (e) {
      // toast 散了以后左栏还是上一轮那棵树（连「上次：xxx」和两枚类别徽标上的数字都是旧的），
      // 用户会照着一条可能已经被别处删掉的工作流去点。读失败与「一条工作流也没有」必须长得不一样。
      wfWfsReadCause = (e && e.message) || '服务未响应';
      wfWfs = [];
      wfRenderList();
      fail(e);
    });
  }

  /** 渲染左栏工作流列表为「任意目录树 + 树下的工作流」：目录是 workflow_folders（parentId 任意层级），
   *  工作流按 folderId 挂在对应目录之下、folderId 为空则挂在根层。折叠态记在 box._wfCollapsed（按 id），
   *  跨重绘保留。真正的树形 HTML 与右键菜单住在 16k-workflow-tree.js（16f 已顶到千行围栏，这片只转交）。
   *  读失败与「一条工作流也没有」必须长得不一样：前者说病因，后者说树是空的。 */
  function wfRenderList() {
    var box = $('#wfWfList');
    if (!box) return;
    if (wfWfsReadCause) {
      box.innerHTML = '<div class="wf-tempty">工作流列表读不出来：' + esc(wfWfsReadCause) +
        '（这一栏现在没有数，这不是「还没有工作流」）</div>';
      return;
    }
    wfRenderTreeInto(box);
  }

  /** 按名称过滤目录树：命中叶子（工作流）显示并强制展开其所在目录；目录名命中则整目录显示。
   *  清空则按折叠记忆还原。树形具体结构由 16k 的 wfFilterTree 处理。 */
  function wfFilterList(kw) {
    var box = document.getElementById('wfWfList');
    if (!box) return;
    wfFilterTree(kw || '');
  }

  /** 左栏与编辑器之间那根 6px 拖动条。 */
  function bindWfRailResizer() {
    var body = document.querySelector('#modalWorkflow .wf-body');
    var bar = $('#wfRailResizer');
    var pane = body && body.querySelector('.wf-list-pane');
    if (!body || !bar || !pane) return;
    var MIN = 180, MAX = 420;
    bar.addEventListener('mousedown', function (e) {
      e.preventDefault();
      var left = pane.getBoundingClientRect().left;
      function move(ev) {
        var w = Math.round(ev.clientX - left);
        if (w < MIN) w = MIN;
        else if (w > MAX) w = MAX;
        body.style.setProperty('--wf-rail-w', w + 'px');
      }
      function up() {
        bar.classList.remove('dragging');
        window.removeEventListener('mousemove', move);
        window.removeEventListener('mouseup', up);
      }
      bar.classList.add('dragging');
      window.addEventListener('mousemove', move);
      window.addEventListener('mouseup', up);
    });
  }

  /** 选中某个工作流：拉详情后渲染编辑器与运行记录。 */
  /** 选中某个工作流：拉详情后渲染编辑器与运行记录。
   *  这一趟的 Promise 必须交回调用方：wfSave 收尾要等渲染（连同那一次 wfClearHint）走完，
   *  才能把保存回执放回那一格。不 return 的话调用方只能赶在重画之前说话，说完就被抹掉。 */
  function wfSelectWf(id) {
    return api('GET', '/api/ai/workflows/' + id).then(function (t) {
      wfEdit = wfParseFromWf(t);
      wfSelectedNode = null;
      wfRenderEditor();
      // 库里那份 graph_json 解析不出来时 nodes/edges 是空数组：画布看上去和「用户还没画」一模一样。
      // 这一句要点名是读不出来，并说清保存会拿这份空画布盖掉盘上原文。
      if (t && t.graphUnreadable) {
        wfShowHint('这份画布在库里读不出来：' + (t.graphErr || '原文不是合法 JSON') +
          '（下面是空画布。直接保存会用当前内容覆盖盘上那份原文，先修库里的原文或重画后再存）');
      }
      wfRenderList();
      wfLoadRuns(id);
      if (typeof wfLoadSiteFlows === 'function') wfLoadSiteFlows(id);
    }).catch(fail);
  }

  /** 新建工作流的入口：弹一扇窗录「工作流名称 + 执行员工」，确定即落库并打开那条已保存的画布。
   *  folderId 取调用方给的目录（右键「在此新建工作流」带过来；头部的「＋」为根层，传空串）。
   *  头部那一枚必须包一层再绑：第一形参是目录 id，addEventListener 直接把 wfNewWf 挂上去等于把
   *  MouseEvent 当目录传进来，那枚事件对象会被 JSON.stringify 成 {"isTrusted":true} 落进
   *  workflow_defs.folder_id，新建的工作流从此挂在一个不存在的目录上（12-bind 的绑定点同此）。
   *  用户 2026-11-06 裁定「选择新建工作流程时，弹出一个窗体来录入基础数据」，于是旧的
   *  「内联铺画布、到顶行去填名字」整族换掉——顶行也随之删掉了，这一扇窗就是名字的出生地。
   *  两节点的具体结构与站点序列的出口都复用 16j 的那一套（wf_resume / wf_source）。 */
  function wfNewWf(folderId) {
    wfNewWfDialog(folderId || '');
  }

  /** 后端 Workflow → 编辑器本地副本。 */
  function wfParseFromWf(t) {
    var seqMax = 0;
    var nodes = (t.nodes || []).map(function (n, i) {
      var id = n.id || ('nx' + Math.random().toString(36).slice(2, 8));
      var m = /^n(\d+)$/.exec(id);
      if (m) seqMax = Math.max(seqMax, parseInt(m[1], 10));
      var x = (typeof n.x === 'number' && n.x) ? n.x : (40 + i * WF_CV_STEP);
      var y = (typeof n.y === 'number' && n.y) ? n.y : 40;
      // name 是 workloop 回放节点的原任务说明；普通节点以前忽略它（wfBuildGraph 用 META 重算）。
      return wfNormNode({ id: id, type: n.type, name: n.name, x: x, y: y, config: n.config });
    });
    wfSeq = seqMax;
    var edges = (t.edges || []).map(function (e, i) {
      // seq = 同一源节点多出边的求值顺序（workloop branch / intent 选边靠它）。
      return { id: e.id || ('e' + (i + 1)), from: e.from, to: e.to, seq: e.seq || 0 };
    });
    return {
      id: t.id, name: t.name, enabled: t.enabled !== false, trigger: t.trigger || 'manual',
      cron: t.cron || '', intervalSec: t.intervalSec || 0,
      // 工作流只编排工作流本身；agentloop 是员工名下那张已设计好的画布，这里存的是「引用」。
      workerId: t.workerId || '', folderId: t.folderId || '',
      nodes: nodes, edges: edges,
      nextRunAt: t.nextRunAt, nextRunCause: t.nextRunCause || '',
      lastStatus: t.lastStatus, lastSummary: t.lastSummary,
      lastRunAt: t.lastRunAt,
      // 执行包：边界说明与「换模型了」的漂移提示都由后端读时派生，
      // 编辑器打开时由 16w 的 wfRenderExperienceToolbar 现画到 #wfExecNote。
      executionDrift: t.executionDrift || '', executionBoundary: t.executionBoundary || '',
      // 两代固化格式：pipeline＝线性调用流水线（可执行），legacy＝旧 workloop 配置图（拒跑）。
      format: t.format || 'generic', legacyReplay: t.legacyReplay === true,
      // 聊天录入节点：运行弹窗据此预填；老一代纯回放工作流没有这枚节点，仍直接按原任务重放。
      hasInputNode: t.hasInputNode === true, inputDefault: t.inputDefault || ''
    };
  }

  /** 节点规整：config 缺省为空对象。 */
  function wfNormNode(n) {
    var c = n.config || {};
    return { id: n.id, type: n.type, name: n.name || '', x: n.x, y: n.y, config: c };
  }

  function wfNextId() {
    for (;;) {
      var id = 'n' + (++wfSeq);
      if (!wfEdit.nodes.some(function (n) { return n.id === id; })) return id;
    }
  }

  function wfNodeById(id) {
    return wfEdit ? wfEdit.nodes.filter(function (n) { return n.id === id; })[0] : null;
  }

  /** 下一个落点：最后一列往右挪一格。 */
  function wfNextSpot() {
    var maxX = 0, maxY = 0;
    wfEdit.nodes.forEach(function (n) { maxX = Math.max(maxX, n.x); maxY = Math.max(maxY, n.y); });
    return wfEdit.nodes.length ? { x: maxX + WF_CV_STEP, y: maxY } : { x: 40, y: 40 };
  }

  /** 加节点：type + 可选落点。wf_start 限 1 个；默认自动接在选中节点（或末节点）之后。 */
  function wfAddNode(type, at) {
    if (!wfEdit) return;
    if (WF_SINGLETON[type] && wfEdit.nodes.some(function (n) { return n.type === type; })) return;
    var spot = at || wfNextSpot();
    var node = wfNormNode({ id: wfNextId(), type: type, x: Math.max(8, spot.x), y: Math.max(8, spot.y) });
    wfEdit.nodes.push(node);
    var prev = wfSelectedNode ? wfNodeById(wfSelectedNode) : wfEdit.nodes[wfEdit.nodes.length - 2];
    if (prev && prev.id !== node.id) wfAddEdge(prev.id, node.id);
    wfSelectedNode = node.id;
    wfRenderCanvas();
  }

  /** 加边（去重、禁自环、禁重复同向）。 */
  function wfAddEdge(from, to) {
    if (!wfEdit || from === to) return;
    if (wfEdit.edges.some(function (e) { return e.from === from && e.to === to; })) return;
    var seq = 0;
    wfEdit.edges.forEach(function (e) { if (e.from === from) seq = Math.max(seq, e.seq || 0); });
    wfEdit.edges.push({ id: 'e' + (wfEdit.edges.length + 1) + '_' + Date.now().toString(36),
      from: from, to: to, seq: seq + 1 });
  }

  /** 移除节点：连带删掉挂在它身上的边。 */
  function wfRemoveNode(id) {
    if (!wfEdit) return;
    wfEdit.nodes = wfEdit.nodes.filter(function (n) { return n.id !== id; });
    wfEdit.edges = wfEdit.edges.filter(function (e) { return e.from !== id && e.to !== id; });
    if (wfSelectedNode === id) wfSelectedNode = null;
    wfRenderCanvas();
  }

  function wfRemoveEdge(id) {
    if (!wfEdit) return;
    wfEdit.edges = wfEdit.edges.filter(function (e) { return e.id !== id; });
    wfRenderCanvas();
  }

  /** 编辑区三页签（画布 / 人工审核 / 运行记录）之间切换：整块互斥，屏上此刻只放一格。
   *
   *  2026-11-06 批次 12 用户裁定「画布、人工审核、运行记录还是做成以前 tab 样式」——那条常驻在画布下面的
   *  运行带（.wf-runstrip）整族退役，它的两块读数各自成格。页签不是录入入口：录入仍是双击节点在那一格
   *  内联展开（2026-11-05 那条裁定），而录入区展开时这一排页签跟着别的格子一起退场，
   *  所以「录入区开着时再去切页签」这个形状在屏上不存在，这里不为它补保护。
   *  切进哪一格就现读哪一格：两格吃的都是服务端回包，留着上一份就会与「后台刚跑过一轮」在屏上并存。
   *  审核那一格的读数顺带把页签上的待处理角标一起画了（16g，同一枚 total、同一档条件）。 */
  function wfSwitchTab(name) {
    if (name !== 'canvas' && name !== 'review' && name !== 'runs') return;
    if (name === 'review') wfLoadReviews();
    if (name === 'runs' && wfEdit && wfEdit.id) wfLoadRuns(wfEdit.id);
    document.querySelectorAll('#modalWorkflow .wf-tab').forEach(function (b) {
      b.classList.toggle('active', b.getAttribute('data-wftab') === name);
    });
    document.querySelectorAll('#modalWorkflow .wf-pane').forEach(function (p) {
      p.classList.toggle('active', p.getAttribute('data-wfpane') === name);
    });
  }

  /** 渲染整个编辑器。
   *  名称与员工不再往 DOM 里回填：那两行已经整族删掉（批次 11），基础数据住在「新建工作流」与
   *  「基本信息」同一扇窗里，窗每次开都从 wfEdit 现取现画（16k 的 wfInfoDialog）。这一格只画画布。 */
  function wfRenderEditor() {
    if (!wfEdit) return;
    var ed = $('#wfEdit'); if (ed) ed.hidden = false;
    var em = $('#wfEmpty'); if (em) em.hidden = true;
    wfClearHint();
    wfCloseNodePop();
    // 换一条工作流就回画布那一格：审核与运行那两格画的是上一条那一趟的读数，留在首屏就会让人
    // 照着旧的队列去点（定时任务面板同族，见 16e:132 那句「换任务时先把画布亮出来」）。
    wfSwitchTab('canvas');
    wfRenderPalette();
    wfRenderCanvas();
    // 换选中就把经验按钮按新的一条重算一次（只有 playbook 行才显示）。
    wfRenderExperienceToolbar();
  }

  // ---------- 员工候选：只服务那一扇窗，编辑器里没有下拉 ----------
  //
  // 工作流画布只编排「工作流」本身；agentloop 是员工（worker）名下那张画布、在 worker 那边
  // 已经设计好了，这里不做二次设计。绑定行那一枚下拉已于 2026-11-06 批次 11 整族删除——
  // 「这一轮派发给谁」改到窗里选；编辑器里再留一枚下拉就是同一份数据两个写者，
  // 而保存用的是表单那一份，窗里选的 silently 不算数（这一族串台历史上被点过两次）。
  // 曾经的第二枚「AgentLoop 类型」下拉与节点级覆盖格也早已删除：引擎按 worker 取他自己那张画布，
  // RunOptions 里没有这一维，选了不改变任何事。

  var wfWorkers = [];      // 员工候选的当前缓存（窗里那枚下拉现拼它）
  var wfWorkersCause = ''; // 非空＝这一趟候选压根没读到；窗里必须念病因，不许只留一枚空下拉

  /** 现拉员工候选进缓存。openWorkflowModal 一开面板就叫它：窗是按需才开的，等人点到「新建」再去拉，
   *  拉失败只表现为「确定」按不下去，用户看不出那是服务的锅（冷启动那一条判据的新落点）。 */
  function wfLoadWorkers() {
    return api('GET', '/api/ai/workers').then(function (d) {
      wfWorkers = (d && d.workers) || (Array.isArray(d) ? d : []);
      wfWorkersCause = '';
      return wfWorkers;
    }).catch(function (e) {
      // 读失败与「一个员工也没有」不许长一模一样：留着上一轮的候选就是拿一轮坏读冒充这一轮的名单，
      // 所以缓存先作废、病因记下，由窗里那一枚下拉把这句话念出来。
      wfWorkers = [];
      wfWorkersCause = (e && e.message) || '服务未响应';
      return wfWorkers;
    });
  }

  /** 窗里那枚下拉的候选 HTML：优先用全局已加载的 S.workers，其次用这一趟的缓存。
   *  keep 传当前该选中的员工 id（新建时为空串，于是落在「（请选择员工）」那一项上）。 */
  function wfWorkerOptsHtml(keep) {
    if (wfWorkersCause) {
      return '<option value="">（员工列表读不出来：' + esc(wfWorkersCause) + '）</option>';
    }
    var list = (Array.isArray(S.workers) && S.workers.length) ? S.workers : (wfWorkers || []);
    return '<option value="">（请选择员工）</option>' + list.map(function (w) {
      return '<option value="' + esc(w.id) + '"' + (w.id === keep ? ' selected' : '') + '>' +
        esc(w.name || w.id) + '</option>';
    }).join('');
  }

  /** 整块编辑面板唯一的读数落点：工具栏正下方那一格（#wfSaveHint）。
   *
   *  2026-11-06 批次 13 裁定「框起来的这些内容都不要。在保存的时候提示，执行时提示」之后，
   *  它是这三刻一句话的唯一家：画布校验被拦（本片的 wfSave）、简历保存／导入／预览／导出（16h 的
   *  wfCandSay 与 setRsNotice）、看板保存与坏读（16i 的 wfBrdSay）全写在这一格，谁都不再在录入表顶上
   *  留一条常驻横幅。kind 只换色不换位置——三档同住一格才不会出现「两条横幅各说各话」。
   *  窗里那两格（名称 / 员工）的缺项仍不写到这里：窗盖在面板之上，写这儿等于写在窗背后，
   *  用户在窗里看着「确定」没反应（那一句由 16k 的 wfInfoDialog 落在窗自己的读数格上）。 */
  function wfShowHint(msg, kind) {
    wfClearHint();
    var h = $('#wfSaveHint'); if (!h) return;
    h.textContent = msg;
    h.className = 'wf-save-hint' + (kind ? ' ' + kind : '');
    h.hidden = false;
  }
  function wfClearHint() {
    var h = $('#wfSaveHint');
    if (h) { h.textContent = ''; h.className = 'wf-save-hint'; h.hidden = true; }
  }

  /** 把此刻那一格正在说的话暂存一份（唯一的调用者是 wfSave 的成功收尾）。
   *  档位就藏在 className 里除 wf-save-hint 之外的那一段（ok / warn / err），照原样带走才不换色。
   *  那一格本来就收起着（hidden）时回 null：没话就是没话，restore 一侧不许凭空造出一句。 */
  function wfHoldHint() {
    var h = $('#wfSaveHint');
    if (!h || h.hidden) return null;
    var tier = String(h.className || '').split(/\s+/).filter(function (c) {
      return c && c !== 'wf-save-hint';
    })[0] || '';
    return { msg: h.textContent, kind: tier };
  }

  /** 重画走完以后把那句话放回唯一落点。keep 为空（没话说）时什么都不做。 */
  function wfRestoreHint(keep) {
    if (keep && keep.msg) wfShowHint(keep.msg, keep.kind);
  }

  /** 右侧节点面板（复用 .rf-cpal-item：点击加入 / 拖到画布落点）。 */
  function wfRenderPalette() {
    var box = $('#wfPalette'); if (!box) return;
    var hasStart = wfEdit.nodes.some(function (n) { return n.type === 'wf_start'; });
    var html = '';
    Object.keys(WF_NODE_META).forEach(function (type) {
      // loop_* / pipe_* 都是「从成功执行固化下来的」节点，由提炼入口生成，不是手建类型：
      // 放进调色板会让人拖出一个没有固化数据的空壳，执行时整份校验失败。
      if (typeof wfSolidType === 'function' && wfSolidType(type)) return;
      var m = WF_NODE_META[type];
      var hid = (WF_SINGLETON[type] && hasStart) ? ' hidden' : '';
      html += '<div class="rf-cpal-item rf-' + m.rf + '" data-wtype="' + type + '" draggable="true"' + hid +
        ' style="--nc:var(--c-' + m.cat + ')" title="' + esc(m.label + '：' + m.brief) + '（点击加入画布，或拖到画布）">' +
        '<span class="rf-cpal-ic">' + WF_ICON + '</span>' +
        '<span class="rf-cpal-txt"><b>' + esc(m.label) + '</b><small>' + esc(m.brief) + '</small></span></div>';
    });
    box.innerHTML = html;
    box.querySelectorAll('.rf-cpal-item').forEach(function (it) {
      var type = it.getAttribute('data-wtype');
      it.addEventListener('click', function () { wfAddNode(type); });
      it.addEventListener('dragstart', function (e) {
        e.dataTransfer.setData('text/plain', type);
        e.dataTransfer.effectAllowed = 'copy';
      });
    });
  }

  /** 渲染画布：世界层（SVG 连线 + rf-cnode 卡片）；空画布给引导。 */
  function wfRenderCanvas() {
    var box = $('#wfCanvas'); if (!box) return;
    if (!wfEdit.nodes.length) {
      box.innerHTML = '<div class="wf-cv-empty">画布为空：从右侧「节点」面板加入「开始」，再接「模型思考」「是否调用工具」等节点。</div>';
      wfRenderPalette();
      return;
    }
    var maxX = 0, maxY = 0;
    wfEdit.nodes.forEach(function (n) { maxX = Math.max(maxX, n.x + WF_CV_W); maxY = Math.max(maxY, n.y + WF_CV_H); });
    var worldW = maxX + 220, worldH = maxY + 200;
    // 连线拆两棵 svg，形状照 agentloop 画布（.rf-cv-edges-hit z1 / .rf-cv-edges z5）：吃点击的命中层
    // 落在卡片（.rf-cnode z3）之下，可见线与箭头留在卡片之上。合成一棵会出两条真坏——出边的起点就是
    // 端口圆心，那条 14px 宽的透明命中带把 12px 的端口整个盖住：①「右击输出接口」落在 path 上、
    // 认不出卡片，菜单呼不出来；②在端口上按下再松开算一次 click，wfRemoveEdge 把这条连线当场点没。
    var hitSvg = '<svg class="wf-cv-edges-hit" width="' + worldW + '" height="' + worldH + '">';
    var svg = '<svg class="wf-cv-edges" width="' + worldW + '" height="' + worldH + '">';
    wfEdit.edges.forEach(function (e) {
      var g = wfEdgeGeom(e);
      if (!g) return;
      hitSvg += '<path class="wf-cv-hit" data-eid="' + esc(e.id) + '" d="' + g.d + '"></path>';
      svg += '<path class="wf-cv-edge" data-eid="' + esc(e.id) + '" d="' + g.d + '"></path>' +
        '<polygon class="wf-cv-arrow" data-eid="' + esc(e.id) + '" points="' + g.arrow + '"></polygon>';
    });
    hitSvg += '</svg>';
    svg += '</svg>';
    var html = '<div class="wf-cv-world" style="width:' + worldW + 'px; height:' + worldH + 'px;">' + hitSvg + svg;
    wfEdit.nodes.forEach(function (n) {
      var m = WF_NODE_META[n.type] || { rf: 'model', cat: 'chat', label: n.type, brief: '' };
      // 固化卡片上写那一步自己的名字（工具名 / 步骤名），而不是调色板那句通用 brief ——
      // 同一张画布里可能有多个 model 节点，写一样的说明就分不出谁是谁。
      var desc = (typeof wfSolidType === 'function' && wfSolidType(n.type) && n.name) ? n.name : m.brief;
      html += '<div class="rf-cnode rf-' + m.rf + (wfSelectedNode === n.id ? ' rf-sel' : '') + '"' +
        ' data-nid="' + esc(n.id) + '" data-node-type="' + n.type + '" style="left:' + n.x + 'px; top:' + n.y + 'px;">' +
        '<div class="rf-cbody"><div class="rf-cicon rf-b-' + m.rf + '">' + WF_ICON + '</div></div>' +
        '<div class="rf-ctext"><div class="rf-ctitle"><span class="rf-badge rf-b-' + m.rf + '">' + esc(m.label) + '</span></div>' +
        '<div class="rf-cdesc">' + esc(desc) + '</div></div>' +
        '<div class="rf-cport rf-in" data-nid="' + esc(n.id) + '"></div>' +
        '<div class="rf-cport rf-out" data-nid="' + esc(n.id) + '"></div>' +
        '<button class="wf-cnode-x" type="button" title="移除该节点">×</button>' +
        '</div>';
    });
    html += '</div>';
    box.innerHTML = html;

    box.querySelectorAll('.wf-cnode-x').forEach(function (x) {
      x.addEventListener('click', function (e) {
        e.stopPropagation();
        wfRemoveNode(x.closest('.rf-cnode').getAttribute('data-nid'));
      });
    });
    box.querySelectorAll('.rf-cnode').forEach(function (el) {
      el.addEventListener('dblclick', function () { wfOpenNodePop(el.getAttribute('data-nid')); });
    });
    box.querySelectorAll('.wf-cv-hit').forEach(function (p) {
      p.addEventListener('click', function () { wfRemoveEdge(p.getAttribute('data-eid')); });
    });
    // 右击卡片出「生成工作流」，以及招聘源卡片上的适配状态角标；两件事都住在 16j 那一片。
    if (typeof wfBindNodeMenu === 'function') wfBindNodeMenu(box);
    if (typeof wfPaintFlowBadges === 'function') wfPaintFlowBadges();
    box.onpointerdown = function (e) {
      var port = e.target.closest ? e.target.closest('.rf-cport') : null;
      var card = e.target.closest ? e.target.closest('.rf-cnode') : null;
      if (e.target.closest && e.target.closest('.wf-cnode-x')) return;
      if (port && port.classList.contains('rf-out') && card) { wfStartLink(card.getAttribute('data-nid'), e); return; }
      if (card) { wfStartDrag(card, e); }
    };
    box.ondragover = function (e) { e.preventDefault(); e.dataTransfer.dropEffect = 'copy'; };
    box.ondrop = function (e) {
      e.preventDefault();
      var type = e.dataTransfer.getData('text/plain');
      if (!type || !WF_NODE_META[type]) return;
      var r = box.getBoundingClientRect();
      var wx = e.clientX - r.left + box.scrollLeft - WF_CV_W / 2;
      var wy = e.clientY - r.top + box.scrollTop - WF_CV_H / 2;
      wfAddNode(type, { x: wx, y: wy });
    };
    wfRenderPalette();
  }

  /** 一条边的几何：出端口 → 入端口 的贝塞尔 + 箭头三角。 */
  function wfEdgeGeom(e) {
    var a = wfNodeById(e.from), b = wfNodeById(e.to);
    if (!a || !b) return null;
    var x1 = a.x + WF_CV_W, y1 = a.y + WF_CV_H / 2, x2 = b.x, y2 = b.y + WF_CV_H / 2;
    var dx = Math.max(40, Math.abs(x2 - x1) / 2);
    var d = 'M' + x1 + ',' + y1 + ' C' + (x1 + dx) + ',' + y1 + ' ' + (x2 - dx) + ',' + y2 + ' ' + x2 + ',' + y2;
    var bx = x2 - 12;
    var arrow = x2 + ',' + y2 + ' ' + bx + ',' + (y2 + 6) + ' ' + bx + ',' + (y2 - 6);
    return { d: d, arrow: arrow };
  }

  /** 只重画连线（拖卡片时用，不重建 DOM）。
   *  命中线在 .wf-cv-edges-hit 那棵、可见线与箭头在 .wf-cv-edges 那棵，三件各按 data-eid 现找：
   *  两棵 svg 里它们不再是邻居，原来那串 nextElementSibling 会把可见线认成 undefined。 */
  function wfPaintEdges() {
    var box = $('#wfCanvas'); if (!box) return;
    wfEdit.edges.forEach(function (e) {
      var g = wfEdgeGeom(e); if (!g) return;
      var eid = '[data-eid="' + e.id + '"]';
      var hit = box.querySelector('.wf-cv-edges-hit .wf-cv-hit' + eid);
      var path = box.querySelector('.wf-cv-edges .wf-cv-edge' + eid);
      var arrow = box.querySelector('.wf-cv-edges .wf-cv-arrow' + eid);
      if (hit) hit.setAttribute('d', g.d);
      if (path) path.setAttribute('d', g.d);
      if (arrow) arrow.setAttribute('points', g.arrow);
    });
  }

  /** 拖卡片移动。 */
  function wfStartDrag(card, e) {
    var id = card.getAttribute('data-nid');
    var n = wfNodeById(id); if (!n) return;
    wfSelectedNode = id;
    wfDrag = { id: id, sx: n.x, sy: n.y, px: e.clientX, py: e.clientY, moved: false };
    var world = card.parentNode;
    if (world) world.querySelectorAll('.rf-cnode.rf-sel').forEach(function (o) { o.classList.remove('rf-sel'); });
    card.classList.add('rf-sel');
  }

  /** 从输出端口拉线到另一节点。 */
  function wfStartLink(fromId, e) {
    var box = $('#wfCanvas');
    var svg = box && box.querySelector('.wf-cv-edges');
    if (!svg) return;
    var tmp = document.createElementNS('http://www.w3.org/2000/svg', 'path');
    tmp.setAttribute('class', 'wf-cv-tmp');
    svg.appendChild(tmp);
    wfLink = { from: fromId, tmp: tmp, svg: svg };
    e.preventDefault();
  }

  document.addEventListener('pointermove', function (e) {
    if (wfDrag) {
      var n = wfNodeById(wfDrag.id); if (!n) return;
      var nx = wfDrag.sx + (e.clientX - wfDrag.px), ny = wfDrag.sy + (e.clientY - wfDrag.py);
      if (Math.abs(e.clientX - wfDrag.px) + Math.abs(e.clientY - wfDrag.py) > 3) wfDrag.moved = true;
      n.x = Math.max(8, nx); n.y = Math.max(8, ny);
      var el = document.querySelector('#wfCanvas .rf-cnode[data-nid="' + wfDrag.id + '"]');
      if (el) { el.style.left = n.x + 'px'; el.style.top = n.y + 'px'; }
      wfPaintEdges();
      return;
    }
    if (wfLink && wfLink.tmp && wfLink.svg) {
      var a = wfNodeById(wfLink.from); if (!a) return;
      var r = wfLink.svg.getBoundingClientRect();
      var mx = e.clientX - r.left, my = e.clientY - r.top;
      var x1 = a.x + WF_CV_W, y1 = a.y + WF_CV_H / 2;
      wfLink.tmp.setAttribute('d', 'M' + x1 + ',' + y1 + ' L' + mx + ',' + my);
    }
  });
  document.addEventListener('pointerup', function (e) {
    if (wfDrag) {
      var moved = wfDrag.moved;
      wfDrag = null;
      if (moved) wfRenderCanvas();
      return;
    }
    if (wfLink) {
      var target = document.elementFromPoint(e.clientX, e.clientY);
      var card = target && target.closest ? target.closest('.rf-cnode') : null;
      var linked = false;
      if (card) {
        var to = card.getAttribute('data-nid');
        if (to !== wfLink.from) { wfAddEdge(wfLink.from, to); linked = true; }
      }
      if (wfLink.tmp && wfLink.tmp.parentNode) wfLink.tmp.parentNode.removeChild(wfLink.tmp);
      wfLink = null;
      if (linked) wfRenderCanvas();
    }
  });

  /** 双击节点：在画布正下方展开该节点的录入区（2026-11-05 裁定「不要弹出窗体」，这里没有浮层）。 */
  function wfOpenNodePop(id) {
    if (!wfEdit) return;
    var node = wfNodeById(id);
    if (!node) return;
    wfSelectedNode = id;
    wfRenderCanvas();
    var pop = $('#wfNodePop'); if (!pop) return;
    // 所有节点共用这一格：简历那格是「分节登记表 + 常驻预览」、招聘源那格是「站点四格＋本轮上限读数 +
    // 看板那张表」，其余节点是同一格里那几行只读语义。2026-11-06 裁定「一切节点展开都铺满」：
    // 挂上这个类名之后 #wfEdit 里除这一格与那句保存校验提示之外每一格退场，录入区吃满整块面板
    // ——判据见 23-workflow.css 的 .wf-edit.wf-form-open 那两条。
    var host = $('#wfEdit'); if (host) host.classList.add('wf-form-open');
    var solid = typeof wfSolidType === 'function' && wfSolidType(node.type);
    $('#wfNodePopTitle').textContent = solid && node.name
      ? node.name + (node.type.indexOf('pipe_') === 0 || (node.config && node.config.pipelineStep)
        ? '（流水线步骤）' : '（workloop 节点）')
      : ((WF_NODE_META[node.type] || {}).label || '节点属性');
    // 排在正文之前：wfRenderNodePopBody 末尾那句接监听是按 id 找元素的，简历那一排钮现在住在正文里，
    // 晚一步绑定的就是还不存在的元素（点了没反应那一族）。
    wfRenderToolbarActions(node);
    wfRenderNodePopBody(node);
    pop.hidden = false;
  }

  function wfCloseNodePop() {
    var pop = $('#wfNodePop'); if (pop) pop.hidden = true;
    // 窗级钮跟着窗一起走：留着那一族的钮在画布上悬着，下一次双击的是别的类型，
    // 那一枚就写着一份屏上根本不再有的表（同一族「旧盖新」的坏法）。
    var tb = $('#wfToolbarNode'); if (tb) tb.innerHTML = '';
    // 顶上那几格是靠这个类名退场的（见 23-workflow.css 那条 :not()）：忘摘就等于
    // 下一次双击仍开在一份「画布已经没了」的形状里，而窗头那枚 × 只关录入区。
    var host = $('#wfEdit'); if (host) host.classList.remove('wf-form-open');
  }

  /** 顶栏那一组只归「招聘源」了（2026-11-07 裁定「框起来的部分不要放工具栏调整到下面来」）。
   *
   *  批次 13 曾是「按钮都放到工具栏」，简历与招聘源两类各有一份构造器往 #wfToolbarNode 里现填。
   *  现在简历那一排回到录入区顶部那条 .wf-rs-tools（16h 的 wfResumeFormHtml 里调 wfResumeToolbarHtml），
   *  双击简历时这一组刻意留空——把那一排又填回顶栏，就是用户框掉的那张图原样复活。
   *  招聘源那两枚（加一行 / 重新读取）没被框，照旧由 16i 的 wfBoardsToolbarHtml 现填；
   *  其余类型交空串——它们的窗里只有只读语义与触发三格，出口本就是顶栏那枚「保存」。
   *  画布那一族从此只有顶栏 #wfSave 一枚出口：工具栏现在常驻（判据见 23-workflow.css 那条
   *  :not(.wf-toolbar)），改完站点四格与触发三格不必先关窗再去够按钮，也不会出现两枚都叫「保存」的并见。 */
  function wfRenderToolbarActions(node) {
    var box = $('#wfToolbarNode'); if (!box) return;
    box.innerHTML = '';
    if (!node) return;
    if (node.type === 'wf_source') box.innerHTML = wfBoardsToolbarHtml();
  }

  /** 这张画布上有没有「简历」节点——执行前那一眼只对它做（判据见 wfRunNow）。
   *  通用画布压根不读 candidate.json，替它报一句「简历还缺这几项」是一句与本轮无关的话。 */
  function wfCanvasHasResume() {
    return !!wfEdit && wfEdit.nodes.some(function (n) { return n.type === 'wf_resume'; });
  }

  /** 这枚节点的属性窗要不要带「触发方式 / cron / 间隔」那三格。
   *
   *  通用画布的触发策略挂在开始节点上，而「自动投递简历」那张根本没有开始节点
   *  （只有简历 + 招聘源两枚，由 16k 的 wfSeedCanvasGraph 铺出）。少了这一格，新建那一扇窗
   *  建它的时候交的是 trigger=auto / intervalSec=3600，于是后台每小时真的自己去站点
   *  投一份，而界面上没有一格写着这件事、也没有一格能把它改掉。看不见、改不了的
   *  自动投递比没有自动投递更糟，所以招聘源节点也带这三格。
   *  渲染处与接监听处用同一个判据：只换一处会得到一个没监听的空框。 */
  function wfCarriesTriggerPolicy(node) {
    return !!node && (node.type === 'wf_start' || node.type === 'wf_source');
  }

  /** 自动触发那一格的读数回带：「下一次是什么时候」+「排不出点的话，病因是什么」。
   *
   *  两个读数都来自后端工作流本身（wfJSON 的 nextRunAt / nextRunCause），前端不重算 cron：
   *  两处各算一份迟早分叉，而分叉的表现正是界面上写着「每天 9 点」、后台其实从没跑过。
   *  病因那一行是本轮的主案发现场——「写法合法却日历上找不到那天」（如 2 月 30 日）保存校验拦不住
   *  （语法确实没错），旧形状是这一条静默永不触发、与「还没到点」在界面上长得一模一样。 */
  function wfTriggerReadbackHtml() {
    var at = Number(wfEdit && wfEdit.nextRunAt) || 0;
    var html = '<div class="wf-nc-note" id="wfTrigReadback">下次自动触发：' +
      (at > 0 ? esc(fmtTime(at)) : esc('暂未排上（保存后约 15 秒内由后台调度器排定）')) + '</div>';
    var cause = (wfEdit && wfEdit.nextRunCause) || '';
    if (cause) html += '<div class="wf-nc-note wf-trig-cause" id="wfTrigCause">' + esc(cause) + '</div>';
    return html;
  }

  /** 录入区正文：展示该节点的语义信息（role / prompt / tools 是自动投简历子 Agent 的承载字段）。 */
  function wfRenderNodePopBody(node) {
    var box = $('#wfNodePopBody'); if (!box) return;
    var meta = WF_NODE_META[node.type] || {};
    // 自带录入本体的那两格（简历 / 招聘源）不再画这一行标题与那句说明：上面那条标题带写的就是同一个
    // 名字，那句 brief 画布卡片上也有一份——用户 2026-11-06 点的「简历下面又一个简历」就是这两行画的。
    // 判据与 16j 的分派共用同一处（wfNodePopOwnsForm），免得长成「标题省了、工具栏那排钮没跟着换」的半截形状。
    var ownsForm = typeof wfNodePopOwnsForm === 'function' && wfNodePopOwnsForm(node);
    var html = ownsForm ? '' :
      '<div class="wf-nc-head">' + esc(meta.label || node.type) + '</div>' +
      '<div class="wf-nc-body">' + esc(meta.brief || '') + '</div>';
    if (node.config && (node.config.role || node.config.prompt || (node.config.tools && node.config.tools.length))) {
      html += '<div class="form-group"><label>角色定位</label><div class="wf-nc-body">' + esc(node.config.role || '—') + '</div></div>';
      html += '<div class="form-group"><label>提示词</label><textarea rows="4" readonly spellcheck="false">' + esc(node.config.prompt || '') + '</textarea></div>';
      var tools = Array.isArray(node.config.tools) ? node.config.tools : [];
      html += '<div class="form-group"><label>工具</label><div class="wf-nc-note">' + (tools.length ? esc(tools.join('、')) : '无') + '</div></div>';
    }
    // 触发策略是工作流级的（手动 / 自动 + 间隔），开始节点与招聘源节点都带这一格，判据见 wfCarriesTriggerPolicy
    // ——少了它，「自动投递简历」那张画布的每小时自动投递就没有一格看得见、也没有一格改得掉。改完由「保存」统一落库。
    if (wfCarriesTriggerPolicy(node)) {
      var auto = wfEdit.trigger === 'auto';
      html += '<div class="form-group"><label>触发方式</label><select id="wfTrigSel">' +
        '<option value="manual"' + (auto ? '' : ' selected') + '>手动触发（点「立即运行」）</option>' +
        '<option value="auto"' + (auto ? ' selected' : '') + '>自动触发（后端按 cron / 间隔轮询）</option>' +
        '</select></div>' +
        '<div id="wfAutoWrap" style="' + (auto ? '' : 'display:none') + '">' +
        '<div class="form-group"><label>cron 表达式（5 段：分 时 日 月 周，可选）</label>' +
        '<input id="wfCron" type="text" placeholder="0 9 * * *" spellcheck="false" value="' + esc(wfEdit.cron || '') + '" />' +
        '<div class="wf-nc-note">填了 cron 就按日历执行（例：<b>0 9 * * *</b> 每天 9 点；<b>*/30 * * * *</b> 每 30 分钟）；留空则按下方间隔。</div></div>' +
        '<div class="form-group"><label>间隔（秒，最小 30；cron 留空时生效）</label>' +
        '<input id="wfIntervalSec" type="number" min="30" step="30" value="' + (wfEdit.intervalSec || 300) + '" /></div>' +
        wfTriggerReadbackHtml() +
        '</div>' +
        '<div class="wf-nc-note">自动触发由后端调度器执行；cron 与间隔都留空时不允许启用；改完点「保存」生效。</div>';
    }
    // 简历 / 招聘源两枚节点的录入本体（各自的整张表 + 站点序列的读数），其余类型这里为空串。
    if (typeof wfNodePopExtraHtml === 'function') html += wfNodePopExtraHtml(node);
    // 聊天录入节点：默认内容可改（改完点「保存」）；运行弹窗里的临时输入只作用于那一轮。
    if (node.type === 'wf_input') {
      html += '<div class="form-group"><label>默认录入内容（不改＝重放原任务）</label>' +
        '<textarea id="wfInputDefault" rows="5" spellcheck="false">' +
        esc((node.config && node.config.inputText) || '') + '</textarea></div>' +
        '<div class="wf-nc-note">点「立即运行」可临时写成新需求，按同一套固化流程执行；' +
        '这里改的是默认值，改完要点「保存」才落库。</div>';
    }
    // 两代固化节点的属性窗：旧 workloop 全列 + 新流水线「提交了什么 / 返回了什么 / 调了什么」（16w 实现）。
    if (typeof wfReplayNodePropsHtml === 'function') html += wfReplayNodePropsHtml(node);
    if (typeof wfPipelineNodePropsHtml === 'function') html += wfPipelineNodePropsHtml(node);
    box.innerHTML = html;
    var ip = $('#wfInputDefault');
    if (ip) ip.addEventListener('input', function () {
      if (!node.config) node.config = {};
      node.config.inputText = ip.value;
    });
    // 窗级钮分住两处了（2026-11-07）：简历那一排住在正文里那条 .wf-rs-tools，招聘源那两枚仍由
    // wfRenderToolbarActions 现填进顶栏。接监听仍归宿主那一片（16h / 16i 按 id 找元素，与元素住在哪一格无关）。
    if (typeof wfNodePopExtraBind === 'function') wfNodePopExtraBind(node);
    if (typeof wfReplayNodePropsBind === 'function') wfReplayNodePropsBind(node);
    if (typeof wfPipelineNodePropsBind === 'function') wfPipelineNodePropsBind(node);
    if (wfCarriesTriggerPolicy(node)) {
      var sel = $('#wfTrigSel');
      if (sel) sel.addEventListener('change', function () {
        wfEdit.trigger = sel.value;
        var wrap = $('#wfAutoWrap');
        if (wrap) wrap.style.display = (wfEdit.trigger === 'auto') ? '' : 'none';
        // 切到自动时把间隔框里的当前值认下来：否则用户只看了一眼没敲键，保存时 intervalSec=0，
        // 后端会以「没有任何触发策略」拒绝。
        if (wfEdit.trigger === 'auto' && !wfEdit.intervalSec) {
          var iv0 = $('#wfIntervalSec');
          var n0 = iv0 ? parseInt(iv0.value, 10) : NaN;
          wfEdit.intervalSec = isNaN(n0) || n0 < 30 ? 300 : n0;
        }
      });
      var cr = $('#wfCron');
      if (cr) cr.addEventListener('input', function () {
        wfEdit.cron = (cr.value || '').trim();
      });
      var iv = $('#wfIntervalSec');
      if (iv) iv.addEventListener('input', function () {
        var n = parseInt(iv.value, 10);
        wfEdit.intervalSec = isNaN(n) || n < 30 ? 0 : n;
      });
    }
  }

  /** 编辑器本地副本 → 后端画布。 */
  function wfBuildGraph() {
    return {
      nodes: wfEdit.nodes.map(function (n) {
        // 固化节点的名字就是它自己那一步的说明，不许被调色板 label 覆盖。
        var label = (typeof wfSolidType === 'function' && wfSolidType(n.type))
          ? (n.name || (WF_NODE_META[n.type] || {}).label || n.type)
          : ((WF_NODE_META[n.type] || {}).label || n.type);
        return { id: n.id, type: n.type, name: label, x: Math.round(n.x), y: Math.round(n.y), config: n.config };
      }),
      edges: wfEdit.edges.map(function (e) {
        var o = { id: e.id, from: e.from, to: e.to };
        if (e.seq) o.seq = e.seq;
        return o;
      })
    };
  }

  /** 从开始节点 BFS，判断某节点是否可达（保存前校验用）。 */
  function wfReachable() {
    var adj = {};
    wfEdit.edges.forEach(function (e) { (adj[e.from] = adj[e.from] || []).push(e.to); });
    var seen = {}, queue = [];
    // loop_start 是旧固化画布的入口；线性流水线的入口是 wf_input（见 16w 的 wfIsStartNode）。
    wfEdit.nodes.forEach(function (n) { if (wfIsStartNode(n)) queue.push(n.id); });
    while (queue.length) {
      var id = queue.shift();
      if (seen[id]) continue;
      seen[id] = true;
      (adj[id] || []).forEach(function (t) { if (!seen[t]) queue.push(t); });
    }
    return seen;
  }

  /** 保存——2026-11-06 批次 14 起它是这一族唯一的写出口，一次点击写完盘上那两份。
   *
   *  顺序是「先窗里那一族的那份文件，再画布」：简历那扇窗开着就先 PUT candidate.json，
   *  招聘源那扇窗开着就先 PUT boards.json，那一步成了才 PUT graph_json（节点、连线、触发三格、站点四格，
   *  以及 16h 填表时顺手写进内存的那枚 candidateId 引用）。
   *  盘上确实有两份，而屏上只留一枚钮——那两份是后端的契约（档案一机一份、画布每份工作流一份，
   *  生成闸要拿画布里那枚引用去核对盘上那一份，见 workflow_siteflow_handler.go 的 candidateId 比对），
   *  但「先存简历、再存画布」从来不是用户该做的两步（用户 2026-11-06 原话：
   *  「这个不是一个简历，编辑保存吗？搞两个保存不管是业务逻辑还是用户来用都要懵逼」）。
   *  两条顺序承重：① 画布那几道校验排在任何写盘之前，校验不过就一份都不写，表里那些字原地等用户改；
   *  ② 前一半没成就不发后一半，否则画布会指向一份没落盘的档案，下一轮那道生成闸就报「引用对不上」。
   *  2026-11-06 批次 11 之后「新建」不再走这里：名称与执行员工在「新建工作流」那一扇窗里录完，
   *  窗的「确定」直接 POST 出一条已落库的行（16k 的 wfNewWfDialog），wfEdit 到手就有 id。
   *  名字/启用/员工都从 wfEdit 取，不再读 DOM：那三枚控件已经不在编辑器里，读一次就是 undefined。 */
  function wfSave() {
    if (!wfEdit || wfSaveBusy) return;
    var starts = wfEdit.nodes.filter(function (n) { return wfIsStartNode(n); }).length;
    // 「自动投递简历」那张画布只有简历 + 招聘源两枚实体节点，没有开始/结束：它的入口是右击输出接口去适配
    // 那个站点，不是等调度器把步骤派给员工。没有开始节点时「可达性」这条判据无从谈起，与它一起跳过。
    var sourceOnly = starts === 0 && wfEdit.nodes.some(function (n) { return n.type === 'wf_source'; });
    if (starts !== 1 && !sourceOnly) { wfShowHint('画布需要恰好 1 个「开始」节点'); return; }
    if (wfEdit.nodes.length < 2) { wfShowHint('画布至少需要两枚节点'); return; }
    if (!sourceOnly) {
      var seen = wfReachable();
      var orphan = wfEdit.nodes.filter(function (n) {
        return !wfIsStartNode(n) && !seen[n.id];
      });
      if (orphan.length) { wfShowHint('有 ' + orphan.length + ' 个节点没连到「开始」（拖输出端口连线）'); return; }
    }
    if (wfEdit.trigger === 'auto' && !wfEdit.cron && !wfEdit.intervalSec) {
      wfShowHint('自动触发需要填 cron 表达式，或设置一个大于 0 的间隔（秒）');
      return;
    }
    var pane = wfPaneSave();
    var body = {
      name: wfEdit.name, enabled: wfEdit.enabled,
      trigger: wfEdit.trigger, cron: wfEdit.cron, intervalSec: wfEdit.intervalSec,
      workerId: wfEdit.workerId || '',
      folderId: wfEdit.folderId || '',
      graph: wfBuildGraph()
    };
    // 一次点击写完两份：先把窗里那张表落到它自己那份盘上文件，成了再 PUT 画布。
    // 前一半的病因由它自己那一族的出口上屏（缺哪几项 / 第 N 条哪一格不对 / 读不出来），
    // 所以它回 false 时这里只收摊、不补第二句——同一件事说两遍就是两条读数带。
    wfClearHint();
    wfSaveBusy = true;
    var btn = $('#wfSave'); if (btn) btn.disabled = true;
    var settle = function () { wfSaveBusy = false; if (btn) btn.disabled = false; };
    Promise.resolve(pane ? pane() : true).then(function (ok) {
      if (!ok) { settle(); return; }
      return api('PUT', '/api/ai/workflows/' + wfEdit.id, body).then(function (t) {
        // 那句保存回执（含 warn 档「还缺这几项」）得活得过收尾那一次重画：wfRenderEditor 按
        // 「换一张画布就把读数作废」清 #wfSaveHint，而这里重读清单 + 接管同一行也走它同一扇门。
        // 不搬回来的话，用户按完保存只剩一句 toast，下一句「还缺哪几项」当场没了——正是他下一步要做的。
        var keep = wfHoldHint();
        toast(pane ? '已保存：盘上那一份与这张画布都写好了' : '工作流已保存', 'ok');
        return wfLoadWfs().then(function () { return wfSelectWf(t.id); })
          // 闸门盖到这里才收：重画没落地之前那枚「保存」一直 disabled——它提前放开，用户
          // 在途中双击别枚节点开出的那张表，会被这一趟重画整片关掉（填进去的没了）。
          .then(function () { wfRestoreHint(keep); settle(); });
      }).catch(function (e) {
        // 后一半坏了而前一半已经落盘：这一句必须点名「哪一份已经存好」，
        // 否则用户会把两份都当成没存、重敲一遍那张表——那才是真把盘上那份盖掉。
        if (pane) wfShowHint('盘上那一份已经存好，但画布没存进去：' + ((e && e.message) || '服务未响应') +
          '（表里的不用重敲，再按一次「保存」只补画布这一份）', 'err');
        settle();
        fail(e);
      });
    });
  }

  /** 开着的那扇窗对应哪一把写盘的钥匙（上面那一枚「保存」用它先补盘上那一份）。
   *  认的是「此刻开着窗的那枚节点」，不是「画布上有没有这一类节点」：窗没开就没有待写的表，
   *  替一扇没开的窗 PUT 一份档案，等于拿内存里那份旧的盖掉别处刚存的那一份。 */
  function wfPaneSave() {
    // 门开着才算「屏上有一张待写的表」：录入区收着的时候，内存里那一份随时可能是别处刚写过的，
    // 替一扇没开的窗 PUT 一次就是把旧的盖上去——上面那句注释要靠这一行兑现，不能只说说。
    var pop = $('#wfNodePop');
    if (!pop || pop.hidden) return null;
    var n = wfSelectedNode ? wfNodeById(wfSelectedNode) : null;
    if (!n) return null;
    if (n.type === 'wf_resume' && typeof wfCandSave === 'function') return wfCandSave;
    if (n.type === 'wf_source' && typeof wfBrdSave === 'function') return wfBrdSave;
    return null;
  }

  /** 关闭编辑器（标题带右端的 ×）：丢掉未保存的改动、回到灰底空态。 */
  function wfCloseEditor() {
    if (!wfEdit) return;
    wfEdit = null;
    wfSelectedNode = null;
    wfCloseNodePop();
    wfClearHint();
    var ed = $('#wfEdit'); if (ed) ed.hidden = true;
    var em = $('#wfEmpty'); if (em) em.hidden = false;
    wfRenderList();
  }

  /** 删除当前工作流。确认走全局 confirmDialog（dialog-overlay 自带高层级，能压过本弹窗；原生 confirm 被围栏禁）。 */
  function wfDelete() {
    if (!wfEdit || !wfEdit.id) return;
    confirmDialog('确定删除该工作流？').then(function (ok) {
      if (!ok) return;
      api('DELETE', '/api/ai/workflows/' + wfEdit.id).then(function () {
        toast('已删除', 'ok');
        wfEdit = null;
        var ed = $('#wfEdit'); if (ed) ed.hidden = true;
        var em = $('#wfEmpty'); if (em) em.hidden = false;
        return wfLoadWfs();
      }).catch(fail);
    });
  }

  /** 立即运行当前工作流：跑完重拉「运行记录」那一格（这一格此刻多半在页签背后，
   *  所以那句「已触发立即运行」的 toast 是唯一当场的回执）。
   *
   *  2026-11-06 批次 13 加了执行前那一眼（用户裁定「执行时提示」）：先现读一次档案，把「这几项空着
   *  会被站点表单拦下」写在运行之前，与按「保存」那一刻同一句话、同一个出处（16h 的 wfCandGapSentence）。
   *  它只提示、不拦，两条理由：
   *   - 出厂画布回放的是那份在该站上真跑通过、每步参数按原文重放的序列，当前档案缺几格与这一步能不能
   *     跑通无关（见 runner_siteflow.go 那句「不再摸索」）；
   *   - 真要拦就得在后端执行体里长一道闸，那是没被点名的契约面，还会把「保证流程跑通」改成跑不通。
   *  所以这一趟照样 POST，坏与不坏由运行记录那一格说（那里坏的行画成报错档）。
   *  读档案失败也不拦：wfPreflightCandidate 自己把 catch 咽掉，这条链不会因为一句提示而断。
   *  id 在发起前就抄进局部变量：一次运行点完用户可能立刻关掉编辑器，回调里的 wfEdit 那时已是 null。 */
  function wfRunNow() {
    if (!wfEdit || !wfEdit.id) return;
    // 旧 workloop 配置图已整体替换：执行侧会拒跑，与其让用户点完去看一句失败，不如先说清该重提炼。
    if (wfEdit.legacyReplay) {
      toast('这是旧格式工作流（固化的是 workloop 画布配置），已不可执行；请删掉并重新提炼', 'warn');
      return;
    }
    var id = wfEdit.id;
    // 有聊天录入节点就先问这一轮要跑什么：留默认＝重放，改了＝新需求走同一套固化流程。
    // 老一代纯回放工作流（没有这枚节点）直接按原任务跑，行为不变。
    var ask = wfEdit.hasInputNode
      ? wfInputRunDialog(wfEdit.inputDefault || '')
      : Promise.resolve('');
    ask.then(function (text) {
      if (text === null) return; // 用户关掉了录入窗
      var pre = (typeof wfPreflightCandidate === 'function' && wfCanvasHasResume())
        ? wfPreflightCandidate() : Promise.resolve();
      return pre.then(function () {
        return api('POST', '/api/ai/workflows/' + id + '/run', { inputText: text || '' });
      }).then(function () {
        toast('已触发立即运行', 'ok');
        wfLoadRuns(id);
        // 派发写入台账在后台 goroutine 上：这一趟可能比 POST 回包还早，读到 0 条时
        // 状态条连轮询都不会起。补一次延迟重拉，让「运行中 → 终态」在画布页签也自己收敛。
        setTimeout(function () { wfLoadRuns(id); }, 600);
      });
    }).catch(fail);
  }

  /** 拉取并渲染运行记录（顺带刷新人工审核队列与页签上那枚待处理角标：
   *  批次 12 之后审核与运行各成一格，但这一趟仍是两族一起现读——角标要有数，只能在这里带上）。 */
  function wfLoadRuns(id) {
    var box = $('#wfRuns'); if (!box) return;
    wfLoadReviews();
    api('GET', '/api/ai/workflows/' + id + '/runs').then(function (d) {
      var runs = (d && d.runs) || [];
      if (!runs.length) {
        box.innerHTML = '<div class="wf-nc-note">暂无运行记录</div>';
        wfRenderRunState([]);
        return;
      }
      var html = '<table class="wf-runs-table"><thead><tr>' +
        '<th>触发时间</th><th>原因</th><th>状态</th><th>耗时</th><th>摘要</th><th>操作</th></tr></thead><tbody>';
      runs.forEach(function (r) {
        // 执行台账的六档终态：dispatched 是「已派发、还没跑完」，不是成功也不是失败。
        // 过去只有 ok/skipped/其它三档，模型失败、被终止、超限全被画成绿色「成功」。
        var WF_RUN_STATUS = {
          ok: ['成功', 'wf-run-ok'], skipped: ['跳过', 'wf-run-skip'],
          dispatched: ['派发中', 'wf-run-skip'], aborted: ['已终止', 'wf-run-fail'],
          limit: ['运行超限', 'wf-run-fail'], interrupted: ['已中断', 'wf-run-fail'],
          failed: ['失败', 'wf-run-fail']
        };
        var meta = WF_RUN_STATUS[r.status] || ['未识别：' + (r.status || ''), 'wf-run-fail'];
        var st = '<span class="' + meta[1] + '">' + esc(meta[0]) + '</span>';
        // 批次 13 裁定「运行记录里面如果有问题，以报错形式提示」：坏的那一轮整行标出来，
        // 摘要那一列（后端那句逐枚点名的病因）跟着换成报错色。dispatched 不算坏——它还没结果。
        var bad = (r.status === 'ok' || r.status === 'dispatched') ? '' : ' class="wf-run-bad"';
        var dur = r.phase === 'dispatched' ? '进行中' : ((r.durationMs || 0) + ' ms');
        var linkTip = r.loopRunId ? ' title="agentloop run: ' + esc(r.loopRunId) + '"' : '';
        html += '<tr' + bad + '><td>' +
          esc(fmtTime(r.triggerAt)) + '</td><td>' + esc(r.triggerReason || '') + '</td><td>' +
          st + '</td><td>' + dur + '</td>' +
          '<td class="wf-run-summary"' + linkTip + '>' + esc(r.summary || '') + '</td>' +
          '<td class="wf-run-acts"><button class="btn tiny ghost" type="button" data-wfrun-del="' +
          esc(r.id || '') + '">删除</button></td></tr>';
      });
      html += '</tbody></table>';
      box.innerHTML = html;
      // 状态条与表格共用这一份台账回包：在飞行带 loopRunId，终止按钮据此精确寻址。
      wfRenderRunState(runs);
      // 表格每趟都是重画的，删按钮必须跟着重绑（照 16g 审核队列那套 data-* 委派）。
      box.querySelectorAll('[data-wfrun-del]').forEach(function (btn) {
        btn.addEventListener('click', function () {
          wfDeleteRun(id, btn.getAttribute('data-wfrun-del'), btn);
        });
      });
    }).catch(function (e) {
      // 后端这条 500 已经把病因写进文案（`WORKFLOW_RUNS_FAILED` + `err.Error()`），这里只说一句
      // 「运行记录加载失败」就等于把它停在回包里没人说：用户分不清「这条工作流没跑过」与「这一页
      // 没读出来」——与 16g 审核队列那一条同一个口径（降级必须点名）。
      box.innerHTML = '<div class="wf-nc-note">运行记录加载失败：' +
        esc((e && e.message) || '服务未响应') + '</div>';
    });
  }
