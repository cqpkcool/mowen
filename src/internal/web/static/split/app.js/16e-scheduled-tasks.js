  // ==================================================== 定时任务面板：通用任务画布（cron 驱动）
  //
  // 2026-10-14 泛化裁定：从「微信自动回复」面板升级为通用定时任务。每个任务 = 一张工作流画布：
  //   · cron_trigger  定时触发器（限 1 个；cron/时区/会话策略是任务级字段，住该节点的双击弹窗）
  //   · wechat_read    微信消息读取（可加多个；读取新消息作为 {{messages}} 注入下游通知）
  //   · notify         通知节点（可加多个；每个节点各自配置承接 worker 与提示词模板）
  // 画布与 agentloop 画布同构：右侧常驻「节点面板」（点击加入画布 / 拖到画布落点），
  // 卡片直接复用 .rf-cnode / .rf-cbody / .rf-cicon / .rf-ctext / .rf-cport 那套（CSS 在
  // style.css/06，全局可用），可拖拽移动、从输出端口拖到另一节点输入端口连线、单击连线删除。
  // 后端 executor 从触发器 BFS（src/internal/schedule/executor.go），天然支持多微信/多通知。
  //
  // 为什么放 IIFE 内、编号 16e：app.js 的分片由 01 打开的 IIFE 包住、17 收尾，掉到 IIFE 外
  // 就拿不到 api()/toast()/el()/$ 这些闭包内符号；12-bind 在求值期引用的本分片函数全是
  // 函数声明（整个 IIFE 作用域提升），绑定先于定义没有问题。
  //
  // 2026-10-31 用户裁定（按工作台截图换形）：左栏头部换成工作台员工栏那一套（titlebar 头 +
  // 搜索框 + 两枚 26px 图标钮），两栏之间加一根 6px 拖动条（--st-rail-w），右栏空态居中、
  // 整块底色换 --panel。搜索按名称 / cron 过滤（stFilterList）。

  // 节点图标（.rf-pal-ico：与 agentloop 侧栏/卡片同一套描边画法，颜色由 --nc 给）。
  var ST_ICON_TRIGGER = '<svg class="rf-pal-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round"><circle cx="12" cy="12" r="8.5"/><path d="M12 7.5V12l3.2 2.2"/></svg>';
  var ST_ICON_WECHAT = '<svg class="rf-pal-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round"><path d="M8.5 4C4.9 4 2 6.5 2 9.6c0 1.7.9 3.2 2.4 4.2L3.5 16l2.6-1.3c.8.2 1.6.3 2.4.3"/><path d="M22 14.4c0-2.6-2.5-4.7-5.6-4.7S10.8 11.8 10.8 14.4 13.3 19 16.4 19c.7 0 1.4-.1 2-.3l2.3 1.2-.6-2.2c1.3-.9 2.9-2.2 2.9-3.3z"/></svg>';
  var ST_ICON_NOTIFY = '<svg class="rf-pal-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-linecap="round" stroke-linejoin="round"><path d="M18 8a6 6 0 1 0-12 0c0 7-3 9-3 9h18s-3-2-3-9"/><path d="M13.7 21a2 2 0 0 1-3.4 0"/></svg>';

  // 节点类型 → agentloop 卡片分类（决定 .rf-<cls> / 徽标 / --nc 六分类色）。
  // 与 style.css/06 的 .rf-cnode.rf-* 表一一对应，不能自己发明类名（--nc 会失效、图标变透明）。
  var ST_NODE_META = {
    cron_trigger: { rf: 'start', cat: 'trigger', label: '定时触发器', brief: '按 cron 触发整张工作流', icon: ST_ICON_TRIGGER },
    wechat_read: { rf: 'knowledge', cat: 'chat', label: '微信消息读取', brief: '读取 1:1 新消息注入下游', icon: ST_ICON_WECHAT },
    notify: { rf: 'e2e', cat: 'action', label: '通知', brief: '派发任务给 worker 执行', icon: ST_ICON_NOTIFY }
  };
  // 卡片尺寸与端口中点（与 style.css/06 的 .rf-cnode 96×80、.rf-ctext top:88 同值）。
  var ST_CV_W = 96, ST_CV_H = 80, ST_CV_STEP = 176, ST_CV_ROW = 168;

  // 编辑器本地状态：stEdit.nodes（含 x/y）+ stEdit.edges；stSeq 供新节点编号。
  var stEdit = null;
  var stTasks = [];
  var stSelectedNode = null;
  var stSeq = 0;
  var stDrag = null; // 拖卡片：{id, sx, sy, px, py, moved}
  var stLink = null; // 拖连线：{from, tmp}

  /** 打开定时任务面板：拉任务列表，重置编辑器。
   *  搜索框每次打开都清空：与 renderWorkers 同一条理由（浏览器 autofill 会在页面加载时
   *  往隐藏的输入框里塞旧值，留着它一开面板就只剩被过滤的几行）。 */
  function openScheduledTasksModal() {
    closeTsMenu();
    workTabOpen('tasks');
    stEdit = null;
    var ed = $('#stEdit'); if (ed) ed.hidden = true;
    var em = $('#stEmpty'); if (em) em.hidden = false;
    var q = $('#stTaskSearch'); if (q) q.value = '';
    stSwitchTab('canvas');
    stLoadTasks().catch(fail);
  }

  /** 拉任务列表并渲染左栏。 */
  function stLoadTasks() {
    return api('GET', '/api/ai/scheduled-tasks').then(function (d) {
      stTasks = (d && d.tasks) || [];
      stRenderList();
    }).catch(fail);
  }

  /** 渲染左栏任务列表（每项带 data-name / data-cron 供搜索过滤）。 */
  function stRenderList() {
    var box = $('#stTaskList');
    if (!box) return;
    if (!stTasks.length) { box.innerHTML = '<div class="st-nc-note">还没有任务</div>'; return; }
    var html = '';
    stTasks.forEach(function (t) {
      var active = stEdit && stEdit.id === t.id ? ' active' : '';
      var dot = t.enabled ? '<span class="st-dot on"></span>' : '<span class="st-dot off"></span>';
      var last = t.lastStatus ? ('上次：' + esc(t.lastStatus)) : '';
      html += '<div class="st-task-item' + active + '" data-id="' + esc(t.id) + '"' +
        ' data-name="' + esc((t.name || '').toLowerCase()) + '" data-cron="' + esc((t.cron || '').toLowerCase()) + '">' + dot +
        '<div class="st-task-name">' + esc(t.name || '未命名') + '</div>' +
        '<div class="st-task-cron">' + esc(t.cron || '') + '</div>' +
        '<div class="st-task-meta">' + esc(last) + '</div>' +
        '</div>';
    });
    box.innerHTML = html;
    box.querySelectorAll('.st-task-item').forEach(function (it) {
      it.addEventListener('click', function () { stSelectTask(it.getAttribute('data-id')); });
    });
    // 重绘后按当前关键词再过滤一次（保存 / 删除 / 切任务都会重画，过滤态不该被冲掉）。
    var q = $('#stTaskSearch');
    stFilterList(q ? q.value : '');
  }

  /** 按名称 / cron 过滤任务列表（左栏头部搜索框）：kw 为空时全部显示。 */
  function stFilterList(kw) {
    kw = (kw || '').toLowerCase().trim();
    document.querySelectorAll('#stTaskList .st-task-item').forEach(function (it) {
      var hit = !kw
        || (it.getAttribute('data-name') || '').indexOf(kw) >= 0
        || (it.getAttribute('data-cron') || '').indexOf(kw) >= 0;
      it.style.display = hit ? '' : 'none';
    });
  }

  /** 左栏与编辑器之间那根 6px 拖动条（形状同工作台 .col-resizer）：
   *  拖拽只写 .st-body 上的 --st-rail-w 一个变量，栏宽（.st-list-pane 的 flex-basis）读它，
   *  前端不养第二份宽度账。松手即解绑，全局监听不留在 window 上。 */
  function bindStRailResizer() {
    var body = document.querySelector('#modalScheduledTasks .st-body');
    var bar = $('#stRailResizer');
    var pane = body && body.querySelector('.st-list-pane');
    if (!body || !bar || !pane) return;
    var MIN = 180, MAX = 420;
    bar.addEventListener('mousedown', function (e) {
      e.preventDefault();
      var left = pane.getBoundingClientRect().left;
      function move(ev) {
        var w = Math.round(ev.clientX - left);
        if (w < MIN) w = MIN;
        else if (w > MAX) w = MAX;
        body.style.setProperty('--st-rail-w', w + 'px');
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

  /** 选中某个任务：拉详情（含画布节点与边）后渲染编辑器与运行记录。
   *  页签回到「画布」：换任务时先把画布亮出来（运行记录那格只留当前任务的表，不该占住首屏）。 */
  function stSelectTask(id) {
    api('GET', '/api/ai/scheduled-tasks/' + id).then(function (t) {
      stEdit = stParseFromTask(t);
      stSelectedNode = null;
      stRenderEditor();
      stSwitchTab('canvas');
      stRenderList();
      stLoadRuns(id);
    }).catch(fail);
  }

  /** 新建任务：空画布，节点由用户从右侧节点面板添加。 */
  function stNewTask() {
    stSeq = 0;
    stEdit = {
      id: '', name: '', enabled: true, cron: '0 9 * * *', timezone: '',
      sessionStrategy: 'new', nodes: [], edges: [],
      nextRunAt: '', lastStatus: '', lastSummary: '', lastRunAt: ''
    };
    stSelectedNode = null;
    stRenderEditor();
    stSwitchTab('canvas');
    stRenderList();
    toast('已新建：录入任务名称，从右侧「节点」面板添加节点后保存', 'ok');
  }

  /** 后端 Task → 编辑器本地副本（节点带 x/y，边原样带回）。 */
  function stParseFromTask(t) {
    var seqMax = 0;
    var nodes = (t.nodes || []).map(function (n, i) {
      var id = n.id || ('nx' + Math.random().toString(36).slice(2, 8));
      var m = /^n(\d+)$/.exec(id);
      if (m) seqMax = Math.max(seqMax, parseInt(m[1], 10));
      var x = (typeof n.x === 'number' && n.x) ? n.x : (40 + i * ST_CV_STEP);
      var y = (typeof n.y === 'number' && n.y) ? n.y : 40;
      return stNormNode({ id: id, type: n.type, x: x, y: y, config: n.config });
    });
    stSeq = seqMax;
    var edges = (t.edges || []).map(function (e, i) {
      return { id: e.id || ('e' + (i + 1)), from: e.from, to: e.to };
    });
    return {
      id: t.id, name: t.name, enabled: t.enabled !== false, cron: t.cron || '0 9 * * *',
      timezone: t.timezone || '', sessionStrategy: t.sessionStrategy || 'new',
      nodes: nodes, edges: edges,
      nextRunAt: t.nextRunAt, lastStatus: t.lastStatus, lastSummary: t.lastSummary,
      lastRunAt: t.lastRunAt
    };
  }

  /** 节点规整：通知节点保证 workerIds/promptTemplate 存在（其余类型原样透传）。 */
  function stNormNode(n) {
    var c = n.config || {};
    if (n.type === 'notify') {
      if (!Array.isArray(c.workerIds)) c.workerIds = [];
      if (typeof c.promptTemplate !== 'string') c.promptTemplate = '请执行任务：{{task}}';
    }
    return { id: n.id, type: n.type, x: n.x, y: n.y, config: c };
  }

  function stNextId() {
    for (;;) {
      var id = 'n' + (++stSeq);
      if (!stEdit.nodes.some(function (n) { return n.id === id; })) return id;
    }
  }

  function stNodeById(id) {
    return stEdit ? stEdit.nodes.filter(function (n) { return n.id === id; })[0] : null;
  }

  /** 下一个落点：最后一列往右挪一格（拖放时由落点坐标覆盖）。 */
  function stNextSpot() {
    var maxX = 0, maxY = 0;
    stEdit.nodes.forEach(function (n) { maxX = Math.max(maxX, n.x); maxY = Math.max(maxY, n.y); });
    return stEdit.nodes.length ? { x: maxX + ST_CV_STEP, y: maxY } : { x: 40, y: 40 };
  }

  /** 加节点：type + 可选落点。触发器限 1 个；默认自动接在选中节点（或末节点）之后。 */
  function stAddNode(type, at) {
    if (!stEdit) return;
    if (type === 'cron_trigger' && stEdit.nodes.some(function (n) { return n.type === 'cron_trigger'; })) return;
    var spot = at || stNextSpot();
    var node = stNormNode({ id: stNextId(), type: type, x: Math.max(8, spot.x), y: Math.max(8, spot.y) });
    stEdit.nodes.push(node);
    var prev = stSelectedNode ? stNodeById(stSelectedNode) : stEdit.nodes[stEdit.nodes.length - 2];
    if (prev && prev.id !== node.id) stAddEdge(prev.id, node.id);
    stSelectedNode = node.id;
    stRenderCanvas();
  }

  /** 加边（去重、禁自环、禁重复同向）。 */
  function stAddEdge(from, to) {
    if (!stEdit || from === to) return;
    if (stEdit.edges.some(function (e) { return e.from === from && e.to === to; })) return;
    stEdit.edges.push({ id: 'e' + (stEdit.edges.length + 1) + '_' + Date.now().toString(36), from: from, to: to });
  }

  /** 移除节点：连带删掉挂在它身上的边。 */
  function stRemoveNode(id) {
    if (!stEdit) return;
    stEdit.nodes = stEdit.nodes.filter(function (n) { return n.id !== id; });
    stEdit.edges = stEdit.edges.filter(function (e) { return e.from !== id && e.to !== id; });
    if (stSelectedNode === id) stSelectedNode = null;
    stRenderCanvas();
  }

  function stRemoveEdge(id) {
    if (!stEdit) return;
    stEdit.edges = stEdit.edges.filter(function (e) { return e.id !== id; });
    stRenderCanvas();
  }

  /** 渲染整个编辑器（工具条 + 画布 + 节点面板 + 运行记录容器）。 */
  function stRenderEditor() {
    if (!stEdit) return;
    var ed = $('#stEdit'); if (ed) ed.hidden = false;
    var em = $('#stEmpty'); if (em) em.hidden = true;
    $('#stName').value = stEdit.name || '';
    $('#stEnabled').checked = stEdit.enabled !== false;
    // 操作按钮按「是否已落库」二态：新建未保存只有 取消/保存；删除/立即运行整颗隐藏。
    var noId = !stEdit.id;
    var del = $('#stDelete'); if (del) del.hidden = noId;
    var run = $('#stRunNow'); if (run) run.hidden = noId;
    stClearHint();
    stCloseNodePop();
    stRenderPalette();
    stRenderCanvas();
  }

  /** 编辑区页签：画布 / 运行记录（形状照知识库管理面板的 .kbmp-tab，CSS 在 style.css/22）。
   *  name 只认 'canvas' 与 'runs'，其余一律不动——拼错时宁可停在原页签，也不让两格同时显形。 */
  function stSwitchTab(name) {
    if (name !== 'canvas' && name !== 'runs') return;
    document.querySelectorAll('#modalScheduledTasks .st-tab').forEach(function (b) {
      b.classList.toggle('active', b.getAttribute('data-sttab') === name);
    });
    document.querySelectorAll('#modalScheduledTasks .st-pane').forEach(function (p) {
      p.classList.toggle('active', p.getAttribute('data-stpane') === name);
    });
  }

  function stShowHint(msg) {
    stClearHint();
    var h = $('#stSaveHint'); if (!h) return;
    h.textContent = msg; h.hidden = false;
  }
  function stClearHint() {
    var h = $('#stSaveHint'); if (h) { h.textContent = ''; h.hidden = true; }
    stClearNameError();
  }

  /** 名称缺失的错误态（2026-10-31 用户裁定：这一类不再出文字，改成名称框描红 + 聚焦）。
   *  红框只由 #stName 上的 .err 画（CSS 在 style.css/22，规则排在 :focus 之后才不会被蓝框盖掉）；
   *  撤掉的时机有三处：输入一次（12-bind 的 input 绑定）、重新渲染、换成另一条画布级提示。 */
  function stFlagNameError() {
    stClearHint();
    var n = $('#stName'); if (!n) return;
    n.classList.add('err');
    n.focus();
  }
  /** 撤掉名称框红框（stClearHint 每次都会调，所以上述三个时机各自覆盖到）。 */
  function stClearNameError() {
    var n = $('#stName'); if (n) n.classList.remove('err');
  }

  /** cron 输入框下方的格式提示（住触发器节点的属性弹窗里）。 */
  function stPaintCronHint() {
    var elh = $('#stCronHint'); if (!elh) return;
    var next = stEdit && stEdit.nextRunAt ? ('下次触发：' + esc(stEdit.nextRunAt)) : '保存后计算下次触发时间';
    elh.innerHTML = '格式：分 时 日 月 周（空格分隔，支持 * , - / 与 周日 0/7 等价）。' + esc(next);
  }

  /** 右侧节点面板（复用 agentloop 的 .rf-cpal-item：点击加入 / 拖到画布落点）。 */
  function stRenderPalette() {
    var box = $('#stPalette'); if (!box) return;
    var hasTrigger = stEdit.nodes.some(function (n) { return n.type === 'cron_trigger'; });
    var ids = { cron_trigger: 'stAddTrigger', wechat_read: 'stAddWechat', notify: 'stAddNotify' };
    var html = '';
    ['cron_trigger', 'wechat_read', 'notify'].forEach(function (type) {
      var m = ST_NODE_META[type];
      // 触发器限 1 个：已有则整条隐藏（与之前「按钮隐藏」同一判据，e2e 盯它）
      var hid = (type === 'cron_trigger' && hasTrigger) ? ' hidden' : '';
      html += '<div class="rf-cpal-item rf-' + m.rf + '" id="' + ids[type] + '" draggable="true"' + hid +
        ' data-stype="' + type + '" style="--nc:var(--c-' + m.cat + ')" title="' + esc(m.label + '：' + m.brief) + '（点击加入画布，或拖到画布）">' +
        '<span class="rf-cpal-ic">' + m.icon + '</span>' +
        '<span class="rf-cpal-txt"><b>' + esc(m.label) + '</b><small>' + esc(m.brief) + '</small></span></div>';
    });
    box.innerHTML = html;
    box.querySelectorAll('.rf-cpal-item').forEach(function (it) {
      var type = it.getAttribute('data-stype');
      it.addEventListener('click', function () { stAddNode(type); });
      it.addEventListener('dragstart', function (e) {
        e.dataTransfer.setData('text/plain', type);
        e.dataTransfer.effectAllowed = 'copy';
      });
    });
  }

  /** 渲染画布：世界层（SVG 连线 + rf-cnode 卡片）；空画布给引导。 */
  function stRenderCanvas() {
    var box = $('#stCanvas'); if (!box) return;
    if (!stEdit.nodes.length) {
      box.innerHTML = '<div class="st-cv-empty">画布为空：从右侧「节点」面板加入「定时触发器」，再接「微信读取」（可选）与「通知」。</div>';
      stRenderPalette(); // 空画布 → 触发器条目必须重新露出来
      return;
    }
    var maxX = 0, maxY = 0;
    stEdit.nodes.forEach(function (n) { maxX = Math.max(maxX, n.x + ST_CV_W); maxY = Math.max(maxY, n.y + ST_CV_H); });
    var worldW = maxX + 220, worldH = maxY + 200;
    var svg = '<svg class="st-cv-edges" width="' + worldW + '" height="' + worldH + '">';
    stEdit.edges.forEach(function (e) {
      var g = stEdgeGeom(e);
      if (!g) return;
      svg += '<path class="st-cv-hit" data-eid="' + esc(e.id) + '" d="' + g.d + '"></path>' +
        '<path class="st-cv-edge" d="' + g.d + '"></path>' +
        '<polygon class="st-cv-arrow" points="' + g.arrow + '"></polygon>';
    });
    svg += '</svg>';
    var html = '<div class="st-cv-world" style="width:' + worldW + 'px; height:' + worldH + 'px;">' + svg;
    stEdit.nodes.forEach(function (n) {
      var m = ST_NODE_META[n.type] || { rf: 'model', cat: 'chat', label: n.type, brief: '', icon: '' };
      var desc = n.type === 'cron_trigger' ? (stEdit.cron || '—')
        : (n.type === 'notify' ? ((n.config.workerIds && n.config.workerIds.length) ? (n.config.workerIds.length + ' 个 worker') : '未指定 worker')
          : m.brief);
      html += '<div class="rf-cnode rf-' + m.rf + (stSelectedNode === n.id ? ' rf-sel' : '') + '"' +
        ' data-nid="' + esc(n.id) + '" data-node-type="' + n.type + '" style="left:' + n.x + 'px; top:' + n.y + 'px;">' +
        '<div class="rf-cbody"><div class="rf-cicon rf-b-' + m.rf + '">' + m.icon + '</div></div>' +
        '<div class="rf-ctext"><div class="rf-ctitle"><span class="rf-badge rf-b-' + m.rf + '">' + esc(m.label) + '</span></div>' +
        '<div class="rf-cdesc">' + esc(desc) + '</div></div>' +
        '<div class="rf-cport rf-in" data-nid="' + esc(n.id) + '"></div>' +
        '<div class="rf-cport rf-out" data-nid="' + esc(n.id) + '"></div>' +
        '<button class="st-cnode-x" type="button" title="移除该节点">×</button>' +
        '</div>';
    });
    html += '</div>';
    box.innerHTML = html;

    // 卡片：× 移除 / 双击配置属性
    box.querySelectorAll('.st-cnode-x').forEach(function (x) {
      x.addEventListener('click', function (e) {
        e.stopPropagation();
        stRemoveNode(x.closest('.rf-cnode').getAttribute('data-nid'));
      });
    });
    box.querySelectorAll('.rf-cnode').forEach(function (el) {
      el.addEventListener('dblclick', function () { stOpenNodePop(el.getAttribute('data-nid')); });
    });
    // 连线：单击删除
    box.querySelectorAll('.st-cv-hit').forEach(function (p) {
      p.addEventListener('click', function () { stRemoveEdge(p.getAttribute('data-eid')); });
    });
    // 拖卡片移动 / 从输出端口拉线
    box.onpointerdown = function (e) {
      var port = e.target.closest ? e.target.closest('.rf-cport') : null;
      var card = e.target.closest ? e.target.closest('.rf-cnode') : null;
      if (e.target.closest && e.target.closest('.st-cnode-x')) return;
      if (port && port.classList.contains('rf-out') && card) { stStartLink(card.getAttribute('data-nid'), e); return; }
      if (card) { stStartDrag(card, e); }
    };
    // 节点面板拖放到画布落点
    box.ondragover = function (e) { e.preventDefault(); e.dataTransfer.dropEffect = 'copy'; };
    box.ondrop = function (e) {
      e.preventDefault();
      var type = e.dataTransfer.getData('text/plain');
      if (!type || !ST_NODE_META[type]) return;
      var r = box.getBoundingClientRect();
      var wx = e.clientX - r.left + box.scrollLeft - ST_CV_W / 2;
      var wy = e.clientY - r.top + box.scrollTop - ST_CV_H / 2;
      stAddNode(type, { x: wx, y: wy });
    };
    // 节点面板随画布节点变化（触发器限 1：加了就整条隐藏、删了再露出来），
    // 所以每次重画画布都要重刷面板——只放在「空画布」分支里会导致加了触发器后按钮还亮着。
    stRenderPalette();
  }

  /** 一条边的几何：出端口 → 入端口 的贝塞尔 + 箭头三角。 */
  function stEdgeGeom(e) {
    var a = stNodeById(e.from), b = stNodeById(e.to);
    if (!a || !b) return null;
    var x1 = a.x + ST_CV_W, y1 = a.y + ST_CV_H / 2, x2 = b.x, y2 = b.y + ST_CV_H / 2;
    var dx = Math.max(40, Math.abs(x2 - x1) / 2);
    var d = 'M' + x1 + ',' + y1 + ' C' + (x1 + dx) + ',' + y1 + ' ' + (x2 - dx) + ',' + y2 + ' ' + x2 + ',' + y2;
    var bx = x2 - 12;
    var arrow = x2 + ',' + y2 + ' ' + bx + ',' + (y2 + 6) + ' ' + bx + ',' + (y2 - 6);
    return { d: d, arrow: arrow };
  }

  /** 只重画连线（拖卡片时用，不重建 DOM）。 */
  function stPaintEdges() {
    var box = $('#stCanvas'); if (!box) return;
    stEdit.edges.forEach(function (e) {
      var g = stEdgeGeom(e); if (!g) return;
      var hit = box.querySelector('.st-cv-hit[data-eid="' + e.id + '"]');
      var path = hit && hit.nextElementSibling;
      var arrow = path && path.nextElementSibling;
      if (hit) hit.setAttribute('d', g.d);
      if (path) path.setAttribute('d', g.d);
      if (arrow) arrow.setAttribute('points', g.arrow);
    });
  }

  /** 拖卡片移动：更新 x/y 并重画连线。 */
  function stStartDrag(card, e) {
    var id = card.getAttribute('data-nid');
    var n = stNodeById(id); if (!n) return;
    stSelectedNode = id;
    stDrag = { id: id, sx: n.x, sy: n.y, px: e.clientX, py: e.clientY, moved: false };
    var world = card.parentNode;
    if (world) world.querySelectorAll('.rf-cnode.rf-sel').forEach(function (o) { o.classList.remove('rf-sel'); });
    card.classList.add('rf-sel');
    // 刻意不 preventDefault：pointerdown 的默认行为里挂着 mousedown/click/dblclick 的兼容事件链，
    // 掐掉它「双击节点弹属性」就废了（卡片已有 user-select:none，不需要靠它防选字）。
  }

  /** 从输出端口拉线到另一节点（松手落在卡片/入端口即成边）。 */
  function stStartLink(fromId, e) {
    var box = $('#stCanvas');
    var svg = box && box.querySelector('.st-cv-edges');
    if (!svg) return;
    var tmp = document.createElementNS('http://www.w3.org/2000/svg', 'path');
    tmp.setAttribute('class', 'st-cv-tmp');
    svg.appendChild(tmp);
    stLink = { from: fromId, tmp: tmp, svg: svg };
    e.preventDefault();
  }

  // 全局指针收尾（拖卡片 / 拉连线共用）
  document.addEventListener('pointermove', function (e) {
    if (stDrag) {
      var n = stNodeById(stDrag.id); if (!n) return;
      var nx = stDrag.sx + (e.clientX - stDrag.px), ny = stDrag.sy + (e.clientY - stDrag.py);
      if (Math.abs(e.clientX - stDrag.px) + Math.abs(e.clientY - stDrag.py) > 3) stDrag.moved = true;
      n.x = Math.max(8, nx); n.y = Math.max(8, ny);
      var el = document.querySelector('#stCanvas .rf-cnode[data-nid="' + stDrag.id + '"]');
      if (el) { el.style.left = n.x + 'px'; el.style.top = n.y + 'px'; }
      stPaintEdges();
      return;
    }
    if (stLink && stLink.tmp && stLink.svg) {
      var a = stNodeById(stLink.from); if (!a) return;
      var r = stLink.svg.getBoundingClientRect();
      var mx = e.clientX - r.left, my = e.clientY - r.top;
      var x1 = a.x + ST_CV_W, y1 = a.y + ST_CV_H / 2;
      stLink.tmp.setAttribute('d', 'M' + x1 + ',' + y1 + ' L' + mx + ',' + my);
    }
  });
  document.addEventListener('pointerup', function (e) {
    if (stDrag) {
      // 只有真移动过才重画（世界尺寸可能变大）。没移动就原样留着——重建 DOM 会把
      // 双击的第二下点击目标换掉，dblclick 永远不触发（属性弹窗就打不开了）。
      var moved = stDrag.moved;
      stDrag = null;
      if (moved) stRenderCanvas();
      return;
    }
    if (stLink) {
      var target = document.elementFromPoint(e.clientX, e.clientY);
      var card = target && target.closest ? target.closest('.rf-cnode') : null;
      var linked = false;
      if (card) {
        var to = card.getAttribute('data-nid');
        if (to !== stLink.from) { stAddEdge(stLink.from, to); linked = true; }
      }
      if (stLink.tmp && stLink.tmp.parentNode) stLink.tmp.parentNode.removeChild(stLink.tmp);
      stLink = null;
      if (linked) stRenderCanvas();
    }
  });

  /** 双击节点：打开该节点的属性弹窗。 */
  function stOpenNodePop(id) {
    if (!stEdit) return;
    var node = stNodeById(id);
    if (!node) return;
    stSelectedNode = id;
    stRenderCanvas();
    var pop = $('#stNodePop'); if (!pop) return;
    $('#stNodePopTitle').textContent = (ST_NODE_META[node.type] || {}).label || '节点属性';
    stRenderNodePopBody(node);
    pop.hidden = false;
  }

  function stCloseNodePop() {
    var pop = $('#stNodePop'); if (pop) pop.hidden = true;
  }

  /** 属性弹窗正文（字段改动实时写回任务/节点；画布卡片副标题随之刷新）。 */
  function stRenderNodePopBody(node) {
    var box = $('#stNodePopBody'); if (!box) return;
    if (node.type === 'cron_trigger') {
      box.innerHTML = '<div class="form-group"><label for="stCron">cron 表达式</label>' +
        '<input id="stCron" type="text" placeholder="0 9 * * *" spellcheck="false" value="' + esc(stEdit.cron || '') + '" />' +
        '<div class="st-cron-hint" id="stCronHint"></div></div>' +
        '<div class="form-group"><label for="stTz">时区</label>' +
        '<input id="stTz" type="text" placeholder="留空=本地时区" spellcheck="false" value="' + esc(stEdit.timezone || '') + '" /></div>' +
        '<div class="form-group"><label for="stStrategy">会话策略</label>' +
        '<select id="stStrategy"><option value="new">每次新建会话</option><option value="reuse">复用同一会话</option></select></div>';
      $('#stStrategy').value = stEdit.sessionStrategy || 'new';
      stPaintCronHint();
      $('#stCron').addEventListener('input', function () {
        stEdit.cron = this.value; stPaintCronHint(); stRenderCanvas();
      });
      $('#stTz').addEventListener('input', function () { stEdit.timezone = this.value; });
      $('#stStrategy').addEventListener('change', function () { stEdit.sessionStrategy = this.value; });
      return;
    }
    if (node.type === 'wechat_read') {
      box.innerHTML = '<div class="st-nc-body">触发时读取微信 1:1 会话的新消息，作为 <code>{{messages}}</code> 注入下游通知节点的提示词。' +
        '可添加多个读取节点（整张画布共享同一次读取的游标与消息）。' +
        '需要在本机已启动微信监听（由全局微信监听承接）。</div>';
      return;
    }
    // notify 节点：该节点自己的承接 worker 多选 + 提示词模板
    var wsel = '';
    var ws = S.workers || [];
    if (!ws.length) {
      wsel = '<div class="st-nc-note">（暂无 worker，请先在左侧创建）</div>';
    } else {
      wsel = '<div class="st-worker-grid">';
      ws.forEach(function (w) {
        var chk = node.config.workerIds.indexOf(w.id) >= 0 ? ' checked' : '';
        wsel += '<label class="st-worker-chk"><input type="checkbox" data-wid="' + esc(w.id) + '"' + chk + ' /> ' +
          esc(w.name || w.id) + '</label>';
      });
      wsel += '</div>';
    }
    box.innerHTML = '<div class="form-group"><label>通知以下 worker 执行</label>' + wsel + '</div>' +
      '<div class="form-group"><label>提示词模板</label>' +
      '<textarea id="stPrompt" rows="4" spellcheck="false" placeholder="可用变量：{{task}} 任务名，{{time}} 触发时间，{{messages}} 微信新消息（仅上游有微信读取节点时有效）">' +
      esc(node.config.promptTemplate) + '</textarea></div>';
    box.querySelectorAll('input[data-wid]').forEach(function (cb) {
      cb.addEventListener('change', function () {
        var wid = cb.getAttribute('data-wid');
        if (cb.checked) {
          if (node.config.workerIds.indexOf(wid) < 0) node.config.workerIds.push(wid);
        } else {
          node.config.workerIds = node.config.workerIds.filter(function (x) { return x !== wid; });
        }
        stRenderCanvas();
      });
    });
    var ta = $('#stPrompt');
    if (ta) ta.addEventListener('input', function () { node.config.promptTemplate = ta.value; });
  }

  /** 编辑器本地副本 → 后端画布（节点带 x/y 与 config，边原样落库）。 */
  function stBuildGraph() {
    return {
      nodes: stEdit.nodes.map(function (n) {
        return { id: n.id, type: n.type, name: (ST_NODE_META[n.type] || {}).label || n.type, x: Math.round(n.x), y: Math.round(n.y), config: n.config };
      }),
      edges: stEdit.edges.map(function (e) { return { id: e.id, from: e.from, to: e.to }; })
    };
  }

  /** 从触发器 BFS，判断某节点是否可达（保存前校验用）。 */
  function stReachable() {
    var adj = {};
    stEdit.edges.forEach(function (e) { (adj[e.from] = adj[e.from] || []).push(e.to); });
    var seen = {}, queue = [];
    stEdit.nodes.forEach(function (n) { if (n.type === 'cron_trigger') queue.push(n.id); });
    while (queue.length) {
      var id = queue.shift();
      if (seen[id]) continue;
      seen[id] = true;
      (adj[id] || []).forEach(function (t) { if (!seen[t]) queue.push(t); });
    }
    return seen;
  }

  /** 保存（新建 → POST；已有 → PUT）。校验失败分两类：缺名称 → 名称框描红 + 聚焦（不写字）；
   *  画布级问题（触发器/通知/接线）没法指到某一个录入框，仍走**内联红字**（toast 容易错过）。 */
  function stSave() {
    if (!stEdit) return;
    stEdit.name = $('#stName').value.trim();
    stEdit.enabled = $('#stEnabled').checked;
    if (!stEdit.name) { stFlagNameError(); return; }
    var trig = stEdit.nodes.filter(function (n) { return n.type === 'cron_trigger'; }).length;
    var notifies = stEdit.nodes.filter(function (n) { return n.type === 'notify'; });
    if (trig !== 1) { stShowHint('画布需要恰好 1 个「定时触发器」节点'); return; }
    if (!notifies.length) { stShowHint('画布至少需要 1 个「通知」节点'); return; }
    var seen = stReachable();
    var orphan = notifies.filter(function (n) { return !seen[n.id]; });
    if (orphan.length) { stShowHint('有 ' + orphan.length + ' 个「通知」节点没连到触发器（拖输出端口连线）'); return; }
    stClearHint();
    var body = {
      name: stEdit.name, cron: stEdit.cron, timezone: stEdit.timezone,
      sessionStrategy: stEdit.sessionStrategy, enabled: stEdit.enabled,
      graph: stBuildGraph()
    };
    var p = stEdit.id
      ? api('PUT', '/api/ai/scheduled-tasks/' + stEdit.id, body)
      : api('POST', '/api/ai/scheduled-tasks', body);
    p.then(function (t) {
      toast('定时任务已保存', 'ok');
      return stLoadTasks().then(function () { stSelectTask(t.id); });
    }).catch(fail);
  }

  /** 关闭编辑器（标题带右端的 ×）：丢掉未保存的改动、回到灰底空态。这是关掉编辑器的
   *  唯一出口——原表单行里的「取消」已整颗删除。与「删除」不同：不动服务端已保存的那份。 */
  function stCloseEditor() {
    if (!stEdit) return;
    stEdit = null;
    stSelectedNode = null;
    stCloseNodePop();
    stClearHint();
    var ed = $('#stEdit'); if (ed) ed.hidden = true;
    var em = $('#stEmpty'); if (em) em.hidden = false;
    stRenderList();
  }

  /** 删除当前任务（这一处仍是原生确认：本窗是 .modal.region，z-index 121 压过页面内对话框
   *  那层 .modal 的 50，直接换过去只会画出一扇盖在窗底、看不见也点不着的确认框。
   *  例外连同层级理由登记在 internal/web/static_confirm_native_fence_test.go）。 */
  function stDelete() {
    if (!stEdit || !stEdit.id) return;
    if (!window.confirm('确定删除该定时任务？')) return;
    api('DELETE', '/api/ai/scheduled-tasks/' + stEdit.id).then(function () {
      toast('已删除', 'ok');
      stEdit = null;
      var ed = $('#stEdit'); if (ed) ed.hidden = true;
      var em = $('#stEmpty'); if (em) em.hidden = false;
      return stLoadTasks();
    }).catch(fail);
  }

  /** 立即运行当前任务：切到「运行记录」页签再拉记录（结果就在眼前，刷新钮也一并显形）。 */
  function stRunNow() {
    if (!stEdit || !stEdit.id) return;
    stSwitchTab('runs');
    api('POST', '/api/ai/scheduled-tasks/' + stEdit.id + '/run', {}).then(function () {
      toast('已触发立即运行', 'ok');
      stLoadRuns(stEdit.id);
    }).catch(fail);
  }

  /** 拉取并渲染运行记录。 */
  function stLoadRuns(id) {
    var box = $('#stRuns'); if (!box) return;
    api('GET', '/api/ai/scheduled-tasks/' + id + '/runs').then(function (d) {
      var runs = (d && d.runs) || [];
      if (!runs.length) { box.innerHTML = '<div class="st-nc-note">暂无运行记录</div>'; return; }
      var html = '<table class="st-runs-table"><thead><tr>' +
        '<th>触发时间</th><th>原因</th><th>状态</th><th>耗时</th><th>摘要</th></tr></thead><tbody>';
      runs.forEach(function (r) {
        var st = r.status === 'ok' ? '<span class="st-run-ok">成功</span>'
          : (r.status === 'skipped' ? '<span class="st-run-skip">跳过</span>' : '<span class="st-run-fail">失败</span>');
        html += '<tr><td>' + esc(r.triggerAt || '') + '</td><td>' + esc(r.triggerReason || '') + '</td><td>' +
          st + '</td><td>' + ((r.durationMs || 0) + ' ms') + '</td><td>' + esc(r.summary || '') + '</td></tr>';
      });
      html += '</tbody></table>';
      box.innerHTML = html;
    }).catch(function () {
      box.innerHTML = '<div class="st-nc-note">运行记录加载失败</div>';
    });
  }
