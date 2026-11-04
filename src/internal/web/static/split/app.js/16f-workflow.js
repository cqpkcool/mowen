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
    wf_end:      { rf: 'end',           cat: 'trigger', label: '结束',         brief: '工作流出口' }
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
  var wfSeq = 0;
  var wfDrag = null;
  var wfLink = null;

  /** 打开工作流面板：拉列表，重置编辑器。搜索框每次打开都清空（浏览器 autofill 会塞旧值）。 */
  function openWorkflowModal() {
    closeTsMenu();
    workTabOpen('workflow');
    wfEdit = null;
    var ed = $('#wfEdit'); if (ed) ed.hidden = true;
    var em = $('#wfEmpty'); if (em) em.hidden = false;
    var q = $('#wfWfSearch'); if (q) q.value = '';
    wfSwitchTab('canvas');
    wfBindRow(); // 员工下拉的监听（幂等，见函数处说明）
    // 只接监听不填候选是不够的：填候选原先只在 wfRenderEditor 里被叫到，也就是「打开了某条工作流」之后。
    // 盘上一条工作流都没有时（新装用户的第一次）绑定行那一列始终是空的，而新建现在是「＋」下去直接铺画布——
    // 用户第一件事就是在那一格选员工，看到的却是「（未绑定）」，与盘上真有员工这件事长一模一样。
    wfSyncBindRow();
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
  function wfSelectWf(id) {
    api('GET', '/api/ai/workflows/' + id).then(function (t) {
      wfEdit = wfParseFromWf(t);
      wfSelectedNode = null;
      wfRenderEditor();
      // 库里那份 graph_json 解析不出来时 nodes/edges 是空数组：画布看上去和「用户还没画」一模一样。
      // 这一句要点名是读不出来，并说清保存会拿这份空画布盖掉盘上原文。
      if (t && t.graphUnreadable) {
        wfShowHint('这份画布在库里读不出来：' + (t.graphErr || '原文不是合法 JSON') +
          '（下面是空画布。直接保存会用当前内容覆盖盘上那份原文，先修库里的原文或重画后再存）');
      }
      wfSwitchTab('canvas');
      wfRenderList();
      wfLoadRuns(id);
      if (typeof wfLoadSiteFlows === 'function') wfLoadSiteFlows(id);
    }).catch(fail);
  }

  /** 新建工作流：直接在工作流面板右栏铺一张「简历 + 招聘源」两节点画布（内联，不弹窗）。
   *  folderId 取调用方给的目录（右键「在此新建工作流」带过来；头部的「＋」为根层，传空串）。
   *  头部那一枚必须包一层再绑：第一形参是目录 id，addEventListener 直接把 wfNewWf 挂上去等于把
   *  MouseEvent 当目录传进来，那枚事件对象会被 JSON.stringify 成 {"isTrusted":true} 落进
   *  workflow_defs.folder_id，新建的工作流从此挂在一个不存在的目录上（12-bind 的绑定点同此）。
   *  两节点的具体结构与站点序列的出口都复用 16j 的那一套（wf_resume / wf_source）。 */
  function wfNewWf(folderId) {
    wfNewWfInline(folderId || '');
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
      return wfNormNode({ id: id, type: n.type, x: x, y: y, config: n.config });
    });
    wfSeq = seqMax;
    var edges = (t.edges || []).map(function (e, i) {
      return { id: e.id || ('e' + (i + 1)), from: e.from, to: e.to };
    });
    return {
      id: t.id, name: t.name, enabled: t.enabled !== false, trigger: t.trigger || 'manual',
      cron: t.cron || '', intervalSec: t.intervalSec || 0,
      // 工作流只编排工作流本身；agentloop 是员工名下那张已设计好的画布，这里存的是「引用」。
      workerId: t.workerId || '', folderId: t.folderId || '',
      nodes: nodes, edges: edges,
      nextRunAt: t.nextRunAt, nextRunCause: t.nextRunCause || '',
      lastStatus: t.lastStatus, lastSummary: t.lastSummary,
      lastRunAt: t.lastRunAt
    };
  }

  /** 节点规整：config 缺省为空对象。 */
  function wfNormNode(n) {
    var c = n.config || {};
    return { id: n.id, type: n.type, x: n.x, y: n.y, config: c };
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
    wfEdit.edges.push({ id: 'e' + (wfEdit.edges.length + 1) + '_' + Date.now().toString(36), from: from, to: to });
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

  /** 渲染整个编辑器。 */
  function wfRenderEditor() {
    if (!wfEdit) return;
    var ed = $('#wfEdit'); if (ed) ed.hidden = false;
    var em = $('#wfEmpty'); if (em) em.hidden = true;
    $('#wfName').value = wfEdit.name || '';
    $('#wfEnabled').checked = wfEdit.enabled !== false;
    var noId = !wfEdit.id;
    var del = $('#wfDelete'); if (del) del.hidden = noId;
    var run = $('#wfRunNow'); if (run) run.hidden = noId;
    wfClearHint();
    wfCloseNodePop();
    wfSyncBindRow();
    wfRenderPalette();
    wfRenderCanvas();
  }

  // ---------- 绑定行：员工 ----------
  //
  // 工作流画布只编排「工作流」本身；agentloop 是员工（worker）名下那张画布、在 worker 那边
  // 已经设计好了，这里不做二次设计。绑定行只留一枚员工下拉：它决定这一轮派发给谁、
  // 文件参数按谁的工作目录解析。曾经的第二枚「AgentLoop 类型」下拉与节点级覆盖格已于
  // 2026-11-05 删除——引擎按 worker 取他自己那张画布，RunOptions 里没有这一维，选了不改变任何事。

  var wfWorkers = [];   // 员工下拉的当前候选

  /** 填员工下拉：优先复用已加载的全局 S.workers，还没有就现拉一次。 */
  function wfLoadWorkers() {
    // sel 声明在函数顶层：catch 那一份引用的是 fill 的局部量，运行时 ReferenceError 把整段错误处理
    // 炸掉，而 wfSyncBindRow 那句 p.catch(function () {}) 又把它静静吞了——「员工列表加载失败」从来没画上页。
    var sel = $('#wfWorker');
    function fill(list) {
      wfWorkers = list || [];
      if (!sel) return null;
      // 读成功就必须把那枚控件收回来：失败态置过 disabled，不收就等于
      // 一次坏读永久接管这个旋钮（后面无论读到多少员工都改不了绑定）。
      sel.disabled = false;
      var keep = wfEdit ? (wfEdit.workerId || '') : '';
      sel.innerHTML = '<option value="">（未绑定）</option>' + wfWorkers.map(function (w) {
        return '<option value="' + esc(w.id) + '">' + esc(w.name || w.id) + '</option>';
      }).join('');
      sel.value = keep;
      // 换了一批候选后 keep 可能已不存在（value 赋值会被静默忽略），以落定后的值为准。
      if (wfEdit) wfEdit.workerId = sel.value || '';
      return null;
    }
    if (Array.isArray(S.workers) && S.workers.length) return fill(S.workers);
    return api('GET', '/api/ai/workers').then(fill).catch(function (e) {
      // 读失败与「一个员工也没有」以前长一模一样：下拉只剩「（未绑定）」，用户去新建员工，而该核的是服务。
      if (!sel) return null;
      sel.disabled = true;
      sel.innerHTML = '<option value="">（员工列表加载失败：' + esc((e && e.message) || '服务未响应') + '）</option>';
      return null;
    });
  }

  /** 换员工：选中值写进本地副本，保存时随 body 一起发。 */
  function wfOnWorkerChange() {
    if (!wfEdit) return;
    var sel = $('#wfWorker');
    wfEdit.workerId = sel ? (sel.value || '') : '';
  }

  /** 打开/切换工作流后把绑定行同步到当前 wfEdit（回填员工下拉）。 */
  function wfSyncBindRow() {
    var p = wfLoadWorkers();
    return p && p.catch ? p.catch(function () {}) : null;
  }

  /** 绑定行那枚下拉的接线。
   *  不挂在 12-bind.js：那一片是全局接线中心、已经顶到千行围栏（repo_size_fence_test.go），
   *  再往里加行就撞闸。改在每次打开工作流面板时接，靠幂等标记保证只挂一次。 */
  function wfBindRow() {
    var ws = $('#wfWorker');
    if (!ws) return;
    // ⚠ 幂等标记必带：这枚下拉是常驻 DOM，而 openWorkflowModal 每开一次面板就走到这里，
    // 不加标记会一层层叠监听——换一次员工触发 N 次重载。
    if (ws._wfBound) return;
    ws._wfBound = true;
    ws.addEventListener('change', wfOnWorkerChange);
  }

  /** 编辑区页签：画布 / 求职档案 / 招聘源 / 运行记录。 */
  function wfSwitchTab(name) {
    if (name !== 'canvas' && name !== 'profile' && name !== 'boards' && name !== 'runs') return;
    // 档案那一格显示的是盘上的那一份，不是内存里任何东西：每次切进来都重读一次。
    // 否则「别处刚存过」与「这一格还画着上一次那一份」会在屏上并存，而用户按新的那份去点运行。
    if (name === 'profile') wfLoadCandidate();
    // 招聘源同理：这一格是 boards.json 的编辑入口，每轮现读的就是盘上那一份。
    if (name === 'boards') wfLoadBoards();
    document.querySelectorAll('#modalWorkflow .wf-tab').forEach(function (b) {
      b.classList.toggle('active', b.getAttribute('data-wftab') === name);
    });
    document.querySelectorAll('#modalWorkflow .wf-pane').forEach(function (p) {
      p.classList.toggle('active', p.getAttribute('data-wfpane') === name);
    });
  }

  function wfShowHint(msg) {
    wfClearHint();
    var h = $('#wfSaveHint'); if (!h) return;
    h.textContent = msg; h.hidden = false;
  }
  function wfClearHint() {
    var h = $('#wfSaveHint'); if (h) { h.textContent = ''; h.hidden = true; }
    wfClearNameError();
  }
  function wfFlagNameError() {
    wfClearHint();
    var n = $('#wfName'); if (!n) return;
    n.classList.add('err');
    n.focus();
  }
  function wfClearNameError() {
    var n = $('#wfName'); if (n) n.classList.remove('err');
  }

  /** 右侧节点面板（复用 .rf-cpal-item：点击加入 / 拖到画布落点）。 */
  function wfRenderPalette() {
    var box = $('#wfPalette'); if (!box) return;
    var hasStart = wfEdit.nodes.some(function (n) { return n.type === 'wf_start'; });
    var html = '';
    Object.keys(WF_NODE_META).forEach(function (type) {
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
      var desc = m.brief;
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

  /** 双击节点：打开该节点的属性弹窗。 */
  function wfOpenNodePop(id) {
    if (!wfEdit) return;
    var node = wfNodeById(id);
    if (!node) return;
    wfSelectedNode = id;
    wfRenderCanvas();
    var pop = $('#wfNodePop'); if (!pop) return;
    $('#wfNodePopTitle').textContent = (WF_NODE_META[node.type] || {}).label || '节点属性';
    wfRenderNodePopBody(node);
    pop.hidden = false;
  }

  function wfCloseNodePop() {
    var pop = $('#wfNodePop'); if (pop) pop.hidden = true;
  }

  /** 这枚节点的属性窗要不要带「触发方式 / cron / 间隔」那三格。
   *
   *  通用画布的触发策略挂在开始节点上，而「自动投递简历」那张根本没有开始节点
   *  （只有简历 + 招聘源两枚，由 16k 的 wfNewWfInline 铺出）。少了这一格，基本信息窗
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

  /** 属性弹窗正文：展示该节点的语义信息（role / prompt / tools 是自动投简历子 Agent 的承载字段）。 */
  function wfRenderNodePopBody(node) {
    var box = $('#wfNodePopBody'); if (!box) return;
    var meta = WF_NODE_META[node.type] || {};
    var html = '<div class="wf-nc-head">' + esc(meta.label || node.type) + '</div>' +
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
    // 简历 / 招聘源两枚节点的专属格（上传简历、录站点信息、显示那份站点序列的状态）。
    if (typeof wfNodePopExtraHtml === 'function') html += wfNodePopExtraHtml(node);
    box.innerHTML = html;
    if (typeof wfNodePopExtraBind === 'function') wfNodePopExtraBind(node);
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
        return { id: n.id, type: n.type, name: (WF_NODE_META[n.type] || {}).label || n.type, x: Math.round(n.x), y: Math.round(n.y), config: n.config };
      }),
      edges: wfEdit.edges.map(function (e) { return { id: e.id, from: e.from, to: e.to }; })
    };
  }

  /** 从开始节点 BFS，判断某节点是否可达（保存前校验用）。 */
  function wfReachable() {
    var adj = {};
    wfEdit.edges.forEach(function (e) { (adj[e.from] = adj[e.from] || []).push(e.to); });
    var seen = {}, queue = [];
    wfEdit.nodes.forEach(function (n) { if (n.type === 'wf_start') queue.push(n.id); });
    while (queue.length) {
      var id = queue.shift();
      if (seen[id]) continue;
      seen[id] = true;
      (adj[id] || []).forEach(function (t) { if (!seen[t]) queue.push(t); });
    }
    return seen;
  }

  /** 保存（新建 → POST；已有 → PUT）。 */
  function wfSave() {
    if (!wfEdit) return;
    wfEdit.name = $('#wfName').value.trim();
    wfEdit.enabled = $('#wfEnabled').checked;
    // 绑定行那格也并进本次保存（下拉的 change 已经写进 wfEdit，这里再兜一次防漏）。
    var wsel = $('#wfWorker');
    wfEdit.workerId = wsel ? (wsel.value || '') : (wfEdit.workerId || '');
    if (!wfEdit.name) { wfFlagNameError(); return; }
    var starts = wfEdit.nodes.filter(function (n) { return n.type === 'wf_start'; }).length;
    // 「自动投递简历」那张画布只有简历 + 招聘源两枚实体节点，没有开始/结束：它的入口是右击输出接口去适配
    // 那个站点，不是等调度器把步骤派给员工。没有开始节点时「可达性」这条判据无从谈起，与它一起跳过。
    var sourceOnly = starts === 0 && wfEdit.nodes.some(function (n) { return n.type === 'wf_source'; });
    if (starts !== 1 && !sourceOnly) { wfShowHint('画布需要恰好 1 个「开始」节点'); return; }
    if (wfEdit.nodes.length < 2) { wfShowHint('画布至少需要两枚节点'); return; }
    if (!sourceOnly) {
      var seen = wfReachable();
      var orphan = wfEdit.nodes.filter(function (n) { return n.type !== 'wf_start' && !seen[n.id]; });
      if (orphan.length) { wfShowHint('有 ' + orphan.length + ' 个节点没连到「开始」（拖输出端口连线）'); return; }
    }
    if (wfEdit.trigger === 'auto' && !wfEdit.cron && !wfEdit.intervalSec) {
      wfShowHint('自动触发需要填 cron 表达式，或设置一个大于 0 的间隔（秒）');
      return;
    }
    wfClearHint();
    var body = {
      name: wfEdit.name, enabled: wfEdit.enabled,
      trigger: wfEdit.trigger, cron: wfEdit.cron, intervalSec: wfEdit.intervalSec,
      workerId: wfEdit.workerId || '',
      folderId: wfEdit.folderId || '',
      graph: wfBuildGraph()
    };
    var p = wfEdit.id
      ? api('PUT', '/api/ai/workflows/' + wfEdit.id, body)
      : api('POST', '/api/ai/workflows', body);
    p.then(function (t) {
      toast('工作流已保存', 'ok');
      return wfLoadWfs().then(function () { wfSelectWf(t.id); });
    }).catch(fail);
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

  /** 立即运行当前工作流：切到「运行记录」页签再拉记录。 */
  function wfRunNow() {
    if (!wfEdit || !wfEdit.id) return;
    wfSwitchTab('runs');
    api('POST', '/api/ai/workflows/' + wfEdit.id + '/run', {}).then(function () {
      toast('已触发立即运行', 'ok');
      wfLoadRuns(wfEdit.id);
    }).catch(fail);
  }

  /** 拉取并渲染运行记录（同时刷新人工审核队列：两者都在「运行记录」这一格里）。 */
  function wfLoadRuns(id) {
    var box = $('#wfRuns'); if (!box) return;
    wfLoadReviews();
    api('GET', '/api/ai/workflows/' + id + '/runs').then(function (d) {
      var runs = (d && d.runs) || [];
      if (!runs.length) { box.innerHTML = '<div class="wf-nc-note">暂无运行记录</div>'; return; }
      var html = '<table class="wf-runs-table"><thead><tr>' +
        '<th>触发时间</th><th>原因</th><th>状态</th><th>耗时</th><th>摘要</th></tr></thead><tbody>';
      runs.forEach(function (r) {
        var st = r.status === 'ok' ? '<span class="wf-run-ok">成功</span>'
          : (r.status === 'skipped' ? '<span class="wf-run-skip">跳过</span>' : '<span class="wf-run-fail">失败</span>');
        html += '<tr><td>' + esc(fmtTime(r.triggerAt)) + '</td><td>' + esc(r.triggerReason || '') + '</td><td>' +
          st + '</td><td>' + ((r.durationMs || 0) + ' ms') + '</td><td>' + esc(r.summary || '') + '</td></tr>';
      });
      html += '</tbody></table>';
      box.innerHTML = html;
    }).catch(function (e) {
      // 后端这条 500 已经把病因写进文案（`WORKFLOW_RUNS_FAILED` + `err.Error()`），这里只说一句
      // 「运行记录加载失败」就等于把它停在回包里没人说：用户分不清「这条工作流没跑过」与「这一页
      // 没读出来」——与 16g 审核队列那一条同一个口径（降级必须点名）。
      box.innerHTML = '<div class="wf-nc-note">运行记录加载失败：' +
        esc((e && e.message) || '服务未响应') + '</div>';
    });
  }
