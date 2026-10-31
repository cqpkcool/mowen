  // ==================================================== 工作流面板：无任值守的工作流画布
  //
  // 模仿定时任务面板（16e-scheduled-tasks.js），但后端走 /api/ai/workflows，节点类型换成
  // 工作流那一套（wf_start / wf_model / wf_classify / wf_discover / wf_match / wf_tailor /
  // wf_review / wf_apply / wf_followup / wf_end，对齐 agentloop 默认画布与 applypilot 子 Agent）。
  // 画布与 agentloop / 定时任务同构：复用 .rf-cnode / .rf-cpal 那套全局卡片（style.css/06），
  // 可拖拽移动、从输出端口拖到另一节点输入端口连线、单击连线删除、× 移除节点、双击看属性。
  // 内置两个工作流：默认工作流（开始→模型→分类→工具→结束）与自动投简历（发现/匹配/定制/审核/投递/跟进）。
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
    wfLoadWfs().catch(fail);
  }

  /** 拉工作流列表并渲染左栏。 */
  function wfLoadWfs() {
    return api('GET', '/api/ai/workflows').then(function (d) {
      wfWfs = (d && d.workflows) || [];
      wfRenderList();
    }).catch(fail);
  }

  /** 渲染左栏工作流列表为树（参照能力树的视觉：类别头 caret + 名称 + 数量徽标，可折叠；叶子为工作流）。
   *  按触发方式分两类：手动触发 / 自动触发。折叠态由 box._wfCollapsed 记忆，跨重绘保留。 */
  function wfRenderList() {
    var box = $('#wfWfList');
    if (!box) return;
    if (!box._wfCollapsed) box._wfCollapsed = {};
    var cats = [
      { trig: 'manual', label: '手动触发' },
      { trig: 'auto',   label: '自动触发' }
    ];
    var byTrig = { manual: [], auto: [] };
    wfWfs.forEach(function (t) {
      var k = (t.trigger === 'auto') ? 'auto' : 'manual';
      (byTrig[k] || (byTrig[k] = [])).push(t);
    });

    var html = '';
    cats.forEach(function (c) {
      var items = byTrig[c.trig] || [];
      var collapsed = !!box._wfCollapsed[c.trig];
      html += '<div class="wf-tree-cat" data-trig="' + c.trig + '">';
      html += '<div class="wf-tree-cat-head">';
      html += '<span class="wf-caret' + (collapsed ? '' : ' wf-caret-open') + '">' + CARET_SVG + '</span>';
      html += '<span class="wf-tree-cat-name">' + esc(c.label) + '</span>';
      html += '<span class="wf-tree-cat-count">' + items.length + '</span>';
      html += '</div>';
      html += '<div class="wf-tree-cat-body' + (collapsed ? ' wf-tree-cat-body-collapsed' : '') + '">';
      if (!items.length) {
        html += '<div class="wf-tree-leaf-empty">（空）</div>';
      } else {
        items.forEach(function (t) {
          var active = wfEdit && wfEdit.id === t.id ? ' active' : '';
          var dot = t.enabled ? '<span class="wf-dot on"></span>' : '<span class="wf-dot off"></span>';
          var trig = t.trigger === 'auto' ? '自动' : '手动';
          var last = t.lastStatus ? ('上次：' + esc(t.lastStatus)) : '';
          html += '<div class="wf-tree-leaf wf-task-item' + active + '" data-id="' + esc(t.id) + '"' +
            ' data-name="' + esc((t.name || '').toLowerCase()) + '" data-trig="' + esc(trig) + '">' + dot +
            '<div class="wf-task-name">' + esc(t.name || '未命名') + '</div>' +
            '<div class="wf-task-cron">' + trig + (t.intervalSec ? (' · 每 ' + t.intervalSec + 's') : '') + '</div>' +
            '<div class="wf-task-meta">' + esc(last) + '</div>' +
            '</div>';
        });
      }
      html += '</div></div>';
    });
    box.innerHTML = html;

    box.querySelectorAll('.wf-tree-cat-head').forEach(function (h) {
      h.addEventListener('click', function () {
        var cat = h.parentNode;
        var trig = cat.getAttribute('data-trig');
        var body = cat.querySelector('.wf-tree-cat-body');
        var caret = h.querySelector('.wf-caret');
        var collapsed = body.classList.toggle('wf-tree-cat-body-collapsed');
        if (caret) caret.classList.toggle('wf-caret-open', !collapsed);
        box._wfCollapsed[trig] = collapsed;
      });
    });
    box.querySelectorAll('.wf-tree-leaf').forEach(function (it) {
      it.addEventListener('click', function () { wfSelectWf(it.getAttribute('data-id')); });
    });
    var q = $('#wfWfSearch');
    wfFilterList(q ? q.value : '');
  }

  /** 按名称 / 触发过滤工作流树：命中叶子显示并强制展开其类别；清空则按折叠记忆还原。 */
  function wfFilterList(kw) {
    kw = (kw || '').toLowerCase().trim();
    var box = document.getElementById('wfWfList');
    if (!box) return;
    if (!kw) {
      box.querySelectorAll('.wf-tree-leaf').forEach(function (it) { it.style.display = ''; });
      box.querySelectorAll('.wf-tree-cat').forEach(function (cat) {
        var trig = cat.getAttribute('data-trig');
        var body = cat.querySelector('.wf-tree-cat-body');
        var collapsed = !!(box._wfCollapsed && box._wfCollapsed[trig]);
        body.classList.toggle('wf-tree-cat-body-collapsed', collapsed);
        var caret = cat.querySelector('.wf-caret');
        if (caret) caret.classList.toggle('wf-caret-open', !collapsed);
      });
      return;
    }
    box.querySelectorAll('.wf-tree-cat').forEach(function (cat) {
      var body = cat.querySelector('.wf-tree-cat-body');
      var anyVisible = false;
      body.querySelectorAll('.wf-tree-leaf').forEach(function (it) {
        var hit = (it.getAttribute('data-name') || '').indexOf(kw) >= 0
          || (it.getAttribute('data-trig') || '').indexOf(kw) >= 0;
        it.style.display = hit ? '' : 'none';
        if (hit) anyVisible = true;
      });
      cat.style.display = anyVisible ? '' : 'none';
      body.classList.remove('wf-tree-cat-body-collapsed');
      var caret = cat.querySelector('.wf-caret');
      if (caret) caret.classList.add('wf-caret-open');
    });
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
      wfSwitchTab('canvas');
      wfRenderList();
      wfLoadRuns(id);
    }).catch(fail);
  }

  /** 新建工作流时的默认画布（与 agentloop「加载默认画布」同一模式）：开始 → 模型思考 → 是否调用工具 → 执行工具 → 结束。
   *  用户在此基础上增删节点 / 改连线 / 改名即可。节点 id 用语义名（与后端 defaultWorkflowDef 同一套词表），
   *  调用方负责把 wfSeq 置为 5，使随后从面板加的节点从 n6 起号、不与语义 id 撞名。 */
  function wfDefaultGraph() {
    return {
      nodes: [
        wfNormNode({ id: 'n_start',    type: 'wf_start',    x: 60,  y: 140, config: {} }),
        wfNormNode({ id: 'n_model',    type: 'wf_model',    x: 260, y: 140, config: {} }),
        wfNormNode({ id: 'n_classify', type: 'wf_classify', x: 460, y: 140, config: {} }),
        wfNormNode({ id: 'n_tool',     type: 'wf_discover', x: 680, y: 140, config: {} }),
        wfNormNode({ id: 'n_end',      type: 'wf_end',      x: 900, y: 140, config: {} })
      ],
      edges: [
        { id: 'e1', from: 'n_start',    to: 'n_model' },
        { id: 'e2', from: 'n_model',    to: 'n_classify' },
        { id: 'e3', from: 'n_classify', to: 'n_tool' },
        { id: 'e4', from: 'n_tool',     to: 'n_end' }
      ]
    };
  }

  /** 新建工作流：弹出一份默认画布供用户修改/选择（与 agentloop 加载默认画布同一模式），而非空白画布。 */
  function wfNewWf() {
    var g = wfDefaultGraph();
    wfSeq = 5;
    wfEdit = {
      id: '', name: '', enabled: true, trigger: 'manual', cron: '', intervalSec: 0,
      nodes: g.nodes, edges: g.edges,
      nextRunAt: '', lastStatus: '', lastSummary: '', lastRunAt: ''
    };
    wfSelectedNode = null;
    wfRenderEditor();
    wfSwitchTab('canvas');
    wfRenderList();
    toast('已新建：默认画布已铺好，可在画布上增删节点、改连线、改名后保存', 'ok');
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
      builtin: !!t.builtin,
      nodes: nodes, edges: edges,
      nextRunAt: t.nextRunAt, lastStatus: t.lastStatus, lastSummary: t.lastSummary,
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
    wfRenderPalette();
    wfRenderCanvas();
  }

  /** 编辑区页签：画布 / 运行记录。 */
  function wfSwitchTab(name) {
    if (name !== 'canvas' && name !== 'runs') return;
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
    var svg = '<svg class="wf-cv-edges" width="' + worldW + '" height="' + worldH + '">';
    wfEdit.edges.forEach(function (e) {
      var g = wfEdgeGeom(e);
      if (!g) return;
      svg += '<path class="wf-cv-hit" data-eid="' + esc(e.id) + '" d="' + g.d + '"></path>' +
        '<path class="wf-cv-edge" d="' + g.d + '"></path>' +
        '<polygon class="wf-cv-arrow" points="' + g.arrow + '"></polygon>';
    });
    svg += '</svg>';
    var html = '<div class="wf-cv-world" style="width:' + worldW + 'px; height:' + worldH + 'px;">' + svg;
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

  /** 只重画连线（拖卡片时用，不重建 DOM）。 */
  function wfPaintEdges() {
    var box = $('#wfCanvas'); if (!box) return;
    wfEdit.edges.forEach(function (e) {
      var g = wfEdgeGeom(e); if (!g) return;
      var hit = box.querySelector('.wf-cv-hit[data-eid="' + e.id + '"]');
      var path = hit && hit.nextElementSibling;
      var arrow = path && path.nextElementSibling;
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
    box.innerHTML = html;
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
    if (!wfEdit.name) { wfFlagNameError(); return; }
    var starts = wfEdit.nodes.filter(function (n) { return n.type === 'wf_start'; }).length;
    if (starts !== 1) { wfShowHint('画布需要恰好 1 个「开始」节点'); return; }
    if (wfEdit.nodes.length < 2) { wfShowHint('画布至少需要「开始」与后续一个节点'); return; }
    var seen = wfReachable();
    var orphan = wfEdit.nodes.filter(function (n) { return n.type !== 'wf_start' && !seen[n.id]; });
    if (orphan.length) { wfShowHint('有 ' + orphan.length + ' 个节点没连到「开始」（拖输出端口连线）'); return; }
    wfClearHint();
    var body = {
      name: wfEdit.name, enabled: wfEdit.enabled,
      trigger: wfEdit.trigger, cron: wfEdit.cron, intervalSec: wfEdit.intervalSec,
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

  /** 删除当前工作流（内置件不可删，后端会拦；前端用原生确认避开 z-index 覆盖问题）。 */
  function wfDelete() {
    if (!wfEdit || !wfEdit.id) return;
    if (wfEdit.builtin) { toast('内置工作流不可删除', 'warn'); return; }
    if (!window.confirm('确定删除该工作流？')) return;
    api('DELETE', '/api/ai/workflows/' + wfEdit.id).then(function () {
      toast('已删除', 'ok');
      wfEdit = null;
      var ed = $('#wfEdit'); if (ed) ed.hidden = true;
      var em = $('#wfEmpty'); if (em) em.hidden = false;
      return wfLoadWfs();
    }).catch(fail);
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

  /** 拉取并渲染运行记录。 */
  function wfLoadRuns(id) {
    var box = $('#wfRuns'); if (!box) return;
    api('GET', '/api/ai/workflows/' + id + '/runs').then(function (d) {
      var runs = (d && d.runs) || [];
      if (!runs.length) { box.innerHTML = '<div class="wf-nc-note">暂无运行记录</div>'; return; }
      var html = '<table class="wf-runs-table"><thead><tr>' +
        '<th>触发时间</th><th>原因</th><th>状态</th><th>耗时</th><th>摘要</th></tr></thead><tbody>';
      runs.forEach(function (r) {
        var st = r.status === 'ok' ? '<span class="wf-run-ok">成功</span>'
          : (r.status === 'skipped' ? '<span class="wf-run-skip">跳过</span>' : '<span class="wf-run-fail">失败</span>');
        html += '<tr><td>' + esc(r.triggerAt || '') + '</td><td>' + esc(r.triggerReason || '') + '</td><td>' +
          st + '</td><td>' + ((r.durationMs || 0) + ' ms') + '</td><td>' + esc(r.summary || '') + '</td></tr>';
      });
      html += '</tbody></table>';
      box.innerHTML = html;
    }).catch(function () {
      box.innerHTML = '<div class="wf-nc-note">运行记录加载失败</div>';
    });
  }
