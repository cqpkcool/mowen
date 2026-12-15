  // ══════════════════════════════════════════════════════════════════════════
  // 可用工具面板：大类 → 细分组 → 工具（多级树，父类复选框统管整棵子树）
  //
  // 为什么从「分组平铺」换成三级树：一个 worker 面前摆着上百枚工具、二十来个细分组，
  // 平铺时用户只能逐条认名字才知道「这类是干什么的」；而勾选同样只能逐条点，
  // 想「这一整类先全不要」得点几十次。树把两件事一次解决：大类给语义，父类给批量勾选。
  // 细分组粒度比 Go 侧 group 更细：doc_proc 拆成 Word/PPT/Office，media_doc 拆成
  // PDF/提取，ps 拆成 PS 设计/绘图，nuphus 默认支拆成感知与视觉——见 toolFineGroup()。
  //
  // 四条约束（改这里之前先读）：
  //  ① 叶子复选框仍是**唯一**改 state 的人（见 buildCapItem 的 change 监听）。父类勾选靠
  //     「把子树里的叶子逐个设成同值再派发 change」驱动，绝不自己写 state.selected ——
  //     白名单 / 旧黑名单两种语义只有那一处分支，复制一份必然走岔（漏同步 disabled 映射）。
  //  ② 组头 .cap-group-on 的文本格式仍是 '✓N'：e2e T2b 逐字比对（e2e/verify_maint_tables.js）。
  //     大类那一级用另一个类名 .cap-parent-on，形状同款，免得 T2 的度量把它当成组头。
  //  ③ 折叠记忆分两层（_expandedParents / _expandedGroups）。搜索时一律强制展开，但**不写记忆**：
  //     否则「打一个字、清空」之后原本收起的分组全被撑开。
  //  ④ 首帧两级全收起（2026-10-30 用户裁定）：打开面板先看见八条大类名，再自己决定展开哪一支。
  //     两个 Set 首帧为空，只有用户点三角才写入；别在首帧播种展开态。
  // ══════════════════════════════════════════════════════════════════════════

  /** 把一个工具映射到「细分组」键：单族 Go group 直接沿用 group 本身；
   *  多族混装的 group（doc_proc 同时吃 word/excel/ppt、media_doc 混了 pdf 与提取、
   *  nuphus 默认支混了感知与桌面、ps 混了 psd 与程序化绘制）按工具名拆成更小的细分组，
   *  让面板粒度更细、更贴合「Word 文档 / PPT 文档 / 文件」这种直觉分类。
   *  返回的键必然出现在 TOOL_TREE 的 groups 里（否则落到「其它」）。 */
  function toolFineGroup(it) {
    var g = it.group || 'misc';
    var n = (it.name || '').toLowerCase();
    if (g === 'doc_proc') {
      if (n.indexOf('ppt') === 0) return 'doc_ppt';   // ppt_write：纯 PPT 生成
      return 'doc_office';                              // doc_read/doc_patch/doc_write：Office 文档读写
    }
    if (g === 'media_doc') {
      if (n.indexOf('pdf') === 0) return 'doc_pdf';     // pdf_*：PDF 工具
      if (n.indexOf('doc_extract') === 0) return 'doc_extract'; // doc_extract_text：文档提取
      return 'doc_mediadoc';
    }
    if (g === 'ps') {
      if (n.indexOf('image_draw') === 0 || n.indexOf('image_mask') === 0) return 'design_draw'; // 程序化绘制 / 选区
      return 'design_ps';                               // psd_*：PS 设计
    }
    if (g === 'nuphus') {
      return 'perceive_nuphus';                          // 默认支：感知与视觉（image_ocr / desktop_perceive…）
    }
    return g;
  }

  /** 大类表。groups 里列的是「细分组」键（见 toolFineGroup）—— 比 Go 侧 group 更细。
   *  表里没出现过的细分组一律落进表尾那条「其它」—— 运行时分组可能来自插件扩展
   *  （wechat 一族、test/uia 这类），漏一个就整族工具在面板里消失。 */
  var TOOL_TREE = [
    { key: 'doc', label: '文档与办公', groups: ['file', 'doc_office', 'doc_ppt', 'word_proc', 'doc_pdf', 'doc_extract'] },
    { key: 'design', label: '图片与设计', groups: ['media_image', 'design_draw', 'design_ps'] },
    { key: 'av', label: '音视频', groups: ['media_video'] },
    { key: 'browser', label: '浏览器', groups: ['nuphus_browser'] },
    { key: 'desktop', label: '桌面与 UI 自动化', groups: ['nuphus_desktop', 'uia', 'agent_desktop'] },
    { key: 'perceive', label: '检索与感知', groups: ['search', 'context', 'perceive_nuphus', 'yolo'] },
    { key: 'ops', label: '运行与计划', groups: ['shell', 'plan', 'worker', 'core', 'studio', 'skill', 'mcp', 'experience'] },
    // 小红书自动化（2026-11-21）：18 枚 xhs_* 原生工具从「其它」兜底类浮出到独立大类，
    // 否则用户在 Function Graph / 能力自检里翻不到它们。group 直接叫 xhs，无需 toolFineGroup 拆族。
    { key: 'xhs', label: '小红书自动化', groups: ['xhs'] },
    { key: 'wechat', label: '微信', groups: ['wechat'] },
    // 表尾固定是兜底类：toolTreeParentOf() 找不到就返回它，渲染顺序也靠它收尾。
    { key: 'other', label: '其它', groups: [] }
  ];

  /** 树里第二级（细分组）的显示名，优先于 GROUP_LABELS。
   *  只覆盖「按工具族说人话」比「按实现分组命名」更清楚的那几个：
   *  doc_office 那几枚同吃 docx/pptx/xlsx，叫「Office 文档读写」比「文档读写」更准；
   *  word_proc 是纯 Word 那族，叫「Word 文档」跟用户心智一致；
   *  ps 拆成「PS 设计」与「绘图与选区」两枚，避免八竿子打不着的绘制工具挤进 PS。 */
  var TOOL_TREE_GROUP_LABELS = {
    file: '文件与目录',
    doc_office: 'Office 文档读写',
    doc_ppt: 'PPT 文档',
    word_proc: 'Word 文档',
    doc_pdf: 'PDF 工具',
    doc_extract: '文档提取',
    media_image: '图片处理',
    design_draw: '绘图与选区',
    design_ps: 'PS 设计',
    media_video: '视频处理',
    nuphus_browser: '浏览器',
    nuphus_desktop: '桌面控制',
    perceive_nuphus: '感知与视觉',
    yolo: '目标检测与训练',
    uia: 'UI 自动化',
    agent_desktop: '桌面自动化',
    search: '搜索',
    context: '上下文',
    experience: '经验提炼',
    xhs: '小红书自动化'
  };

  /** 细分组 → 所属大类（找不到就落兜底类）。 */
  function toolTreeParentOf(group) {
    for (var i = 0; i < TOOL_TREE.length; i++) {
      if (TOOL_TREE[i].groups.indexOf(group) !== -1) return TOOL_TREE[i];
    }
    return TOOL_TREE[TOOL_TREE.length - 1];
  }

  /** 树行的左基准内距（px）：某一层的缩进＝这一档 + 层数 × MOWEN_TREE_INDENT。
   *  步长与 dock 文件树共用 01c 那一枚（两处各写一份＝同一个形状在两张脸上又长出两种缩进）。 */
  var MOWEN_TREE_ROW_PAD = 6;

  /** 一枚行图标的盒子：图标本身由 01c 出（分类图标 / 叶子通用图标），这里只给它一个固定宽的 flex 位。 */
  function toolTreeCatIconBox(catKey, small) {
    var box = el('span', 'cap-row-ico');
    box.innerHTML = mowenToolCatIcon(catKey, small);
    return box;
  }

  /** 树里的复选框：通用件。点它不许冒泡到组头 —— 否则「勾一类」会顺手把这类折叠起来。 */
  function toolTreeCheckbox(cls, disabled) {
    var cb = document.createElement('input');
    cb.type = 'checkbox';
    cb.className = 'cap-tree-cb ' + cls;
    cb.disabled = !!disabled;
    cb.addEventListener('click', function (e) { e.stopPropagation(); });
    return cb;
  }

  /** 渲染"工具"面板：大类 → 分组 → 工具，顶部搜索 + 全部展开。
   *  折叠态由 c._expandedParents / c._expandedGroups 记忆，跨搜索重渲染保留。 */
  function renderToolsTree(containerId, items, state) {
    var c = $('#' + containerId);
    if (!c) return;
    // 两个 Set 只由用户的点击写入，首帧是空的 ⇒ 大类与分组两级一开始全收起
    // （2026-10-30 用户裁定「所有目录结构刚打开页面时默认是收缩状态」）。
    // 别再加「首帧播种展开」那一支：播种会让用户第一次打开时看见的就是撑开的树，
    // 而折叠记忆又是按 DOM 元素存的，播种过一次就再也回不到收起态。
    if (!c._expandedGroups) c._expandedGroups = new Set();
    if (!c._expandedParents) c._expandedParents = new Set();
    c.classList.toggle('cap-off', !state.enabled);
    c.innerHTML = '';

    // 搜索值从兄弟 bar 元素读（同一 modal 内）；bar 不参与重绘，焦点不会丢。
    var bar = c.previousElementSibling;
    var searchInput = bar && bar.classList.contains('cap-tools-bar') ? bar.querySelector('.cap-tools-search') : null;
    var q = searchInput ? (searchInput.value || '').trim().toLowerCase() : '';

    var filtered = items.filter(function (it) {
      if (!q) return true;
      var gLabel = GROUP_LABELS[it.group] || (it.group || '');
      var blob = ((it.label || it.name) + ' ' + (it.name || '') + ' ' + (it.desc || '') + ' ' + gLabel).toLowerCase();
      return blob.indexOf(q) !== -1;
    });
    if (!filtered.length) {
      c.innerHTML = '<div class="cap-empty">没有匹配的工具</div>';
      syncExpandAllBtn(c);
      bindToolsBar(c, bar);
      return;
    }

    // 按「细分组」聚合（保持 first-seen 顺序），再把细分组建进各自大类。
    // 细分组键来自 toolFineGroup(it)——多族混装的 Go group 在此被拆细，
    // 单族 group 则原样透传（见文件头 TOOL_TREE 注释）。
    var byGroup = {};
    var groupOrder = [];
    filtered.forEach(function (it) {
      var g = toolFineGroup(it);
      if (!byGroup[g]) { byGroup[g] = []; groupOrder.push(g); }
      byGroup[g].push(it);
    });
    var buckets = TOOL_TREE.map(function (p) { return { parent: p, groups: [] }; });
    groupOrder.forEach(function (g) {
      var key = toolTreeParentOf(g).key;
      for (var i = 0; i < buckets.length; i++) {
        if (buckets[i].parent.key === key) { buckets[i].groups.push(g); return; }
      }
      buckets[buckets.length - 1].groups.push(g);
    });

    buckets.forEach(function (b) {
      if (!b.groups.length) return;   // 空大类不占位，面板里只剩真的有工具的那几条
      // 组内顺序按 TOOL_TREE 里声明的先后（文件 → Word/PPT/Excel → Word 排版 → PDF），
      // 而不是 /api/tools 的下发顺序 —— 后者由注册表遍历决定，同一份数据两次打开可能不一个样。
      // sort 稳定：表里没列到的分组（只会出现在兜底类）保持 first-seen 顺序。
      b.groups.sort(function (x, y) {
        var ix = b.parent.groups.indexOf(x), iy = b.parent.groups.indexOf(y);
        return (ix < 0 ? 1e6 : ix) - (iy < 0 ? 1e6 : iy);
      });
      c.appendChild(buildToolParentNode(c, b.parent, b.groups, byGroup, state, !!q));
    });

    syncToolTreeChecks(c);
    syncExpandAllBtn(c);
    bindToolsBar(c, bar);
  }

  /** 一个大类节点：头（三角 + 复选框 + 分类图标 + 名称 + 总数 + ✓N）+ 体（若干分组节点）。
   *  2026-10-30 起行是**扁行**（对齐 dock 文件树）：盒子整族撤掉，层级靠行内 padding-left 让。 */
  function buildToolParentNode(c, parent, groups, byGroup, state, searching) {
    var expanded = searching || c._expandedParents.has(parent.key);
    var node = el('div', 'cap-parent');
    node.setAttribute('data-p', parent.key);

    var head = el('div', 'cap-parent-head');
    head.style.paddingLeft = MOWEN_TREE_ROW_PAD + 'px';
    if (!state.enabled) head.classList.add('cap-group-off');
    var arrow = el('span', 'cap-group-arrow');
    arrow.innerHTML = CARET_SVG;
    arrow.style.transform = expanded ? 'rotate(90deg)' : '';
    head.appendChild(arrow);
    head.appendChild(toolTreeCheckbox('cap-parent-cb', !state.enabled));
    head.appendChild(toolTreeCatIconBox(parent.key, false));
    head.appendChild(el('span', 'cap-parent-name', parent.label));
    var total = 0;
    groups.forEach(function (g) { total += byGroup[g].length; });
    head.appendChild(el('span', 'cap-group-count', String(total)));
    var on = el('span', 'cap-parent-on', '✓0');
    head.appendChild(on);
    node.appendChild(head);

    var body = el('div', 'cap-parent-body' + (expanded ? '' : ' cap-parent-body-collapsed'));
    groups.forEach(function (g) { body.appendChild(buildToolGroupNode(c, g, byGroup[g], state, searching)); });
    node.appendChild(body);

    head.addEventListener('click', function () {
      var collapsed = body.classList.contains('cap-parent-body-collapsed');
      if (collapsed) {
        body.classList.remove('cap-parent-body-collapsed');
        c._expandedParents.add(parent.key);
        arrow.style.transform = 'rotate(90deg)';
      } else {
        body.classList.add('cap-parent-body-collapsed');
        c._expandedParents.delete(parent.key);
        arrow.style.transform = '';
      }
      syncExpandAllBtn(c);
    });

    var cb = head.querySelector('.cap-parent-cb');
    cb.addEventListener('change', function () {
      setToolSubtreeChecked(body, this.checked);
      syncToolTreeChecks(c);
    });
    return node;
  }

  /** 一个分组节点：头（三角 + 复选框 + 分类图标小号 + 名称 + 个数 + ✓N）+ 体（工具行）。 */
  function buildToolGroupNode(c, g, gItems, state, searching) {
    var expanded = searching || c._expandedGroups.has(g);
    var groupRow = el('div', 'cap-group');
    groupRow.setAttribute('data-g', g);

    var header = el('div', 'cap-group-head');
    header.style.paddingLeft = (MOWEN_TREE_ROW_PAD + MOWEN_TREE_INDENT) + 'px';
    if (!state.enabled) header.classList.add('cap-group-off');
    var arrow = el('span', 'cap-group-arrow');
    arrow.innerHTML = CARET_SVG;
    arrow.style.transform = expanded ? 'rotate(90deg)' : '';
    header.appendChild(arrow);
    header.appendChild(toolTreeCheckbox('cap-group-cb', !state.enabled));
    // 分组图标＝它所属大类那一枚，只小一号：同一个分类在两级上长得一样，用户不必重新认一遍。
    header.appendChild(toolTreeCatIconBox(toolTreeParentOf(g).key, true));
    header.appendChild(el('span', 'cap-group-name', TOOL_TREE_GROUP_LABELS[g] || GROUP_LABELS[g] || g));
    header.appendChild(el('span', 'cap-group-count', String(gItems.length)));
    header.appendChild(el('span', 'cap-group-on', '✓0'));
    groupRow.appendChild(header);

    var body = el('div', 'cap-group-body' + (expanded ? '' : ' cap-group-body-collapsed'));
    // 组名已经在组头上，工具行不再重复挂同一枚 group 徽章（同一个词一行里出现两次只添噪）。
    gItems.forEach(function (it) { body.appendChild(buildCapItem(it, state, 'tools', { noGroupBadge: true, treeLeaf: true })); });
    groupRow.appendChild(body);

    header.addEventListener('click', function () {
      var collapsed = body.classList.contains('cap-group-body-collapsed');
      if (collapsed) {
        body.classList.remove('cap-group-body-collapsed');
        c._expandedGroups.add(g);
        arrow.style.transform = 'rotate(90deg)';
      } else {
        body.classList.add('cap-group-body-collapsed');
        c._expandedGroups.delete(g);
        arrow.style.transform = '';
      }
      syncExpandAllBtn(c);
    });

    var cb = header.querySelector('.cap-group-cb');
    cb.addEventListener('change', function () {
      setToolSubtreeChecked(body, this.checked);
      syncToolTreeChecks(c);
    });
    return groupRow;
  }

  /** 把 scope 内所有复选框（含嵌套的父级）设成 on 并派发 change，驱动叶子自己改 state。
   *  indeterminate 的父级必须一起处理：它的 checked 可能已经是 false/true 而与"部分选中"
   *  的真实状态不符，只按 checked 跳过就会漏掉一整支。 */
  function setToolSubtreeChecked(scope, on) {
    if (!scope) return;
    scope.querySelectorAll('input[type=checkbox]').forEach(function (cb) {
      if (cb.disabled) return;
      if (cb.checked === on && !cb.indeterminate) return;
      cb.checked = on;
      cb.indeterminate = false;
      cb.dispatchEvent(new Event('change', { bubbles: true }));
    });
  }

  /** 自底向上重算复选框与读数：叶子 → 分组 → 大类。
   *  只从 DOM 现数，不重算 state —— 白名单 / 旧黑名单两种模式下"勾选态"都等于 cb.checked。 */
  function syncToolTreeChecks(c) {
    if (!c) return;
    c.querySelectorAll('.cap-group').forEach(function (grp) {
      var boxes = grp.querySelectorAll('.cap-group-body input[type=checkbox]');
      var total = boxes.length, n = 0;
      boxes.forEach(function (b) { if (b.checked) n++; });
      var cb = grp.querySelector('.cap-group-cb');
      if (cb) { cb.checked = total > 0 && n === total; cb.indeterminate = n > 0 && n < total; }
      var on = grp.querySelector('.cap-group-on');
      if (on) on.textContent = '✓' + n;
    });
    c.querySelectorAll('.cap-parent').forEach(function (p) {
      var boxes = p.querySelectorAll('.cap-group-body input[type=checkbox]');
      var total = boxes.length, n = 0;
      boxes.forEach(function (b) { if (b.checked) n++; });
      var cb = p.querySelector('.cap-parent-cb');
      if (cb) { cb.checked = total > 0 && n === total; cb.indeterminate = n > 0 && n < total; }
      var on = p.querySelector('.cap-parent-on');
      if (on) on.textContent = '✓' + n;
    });
  }

  /** 同步"全部展开/收缩"按钮文案：当且仅当所有层级都已展开时显示"全部收缩"，否则"全部展开"。 */
  function syncExpandAllBtn(c) {
    if (!c) return;
    var bar = c.previousElementSibling;
    var btn = bar && bar.querySelector ? bar.querySelector('.cap-tools-expand-all') : null;
    if (!btn) return;
    var bodies = c.querySelectorAll('.cap-parent-body, .cap-group-body');
    var collapsedCount = c.querySelectorAll('.cap-parent-body-collapsed, .cap-group-body-collapsed').length;
    var allExpanded = bodies.length > 0 && collapsedCount === 0;
    btn.textContent = allExpanded ? '全部收缩' : '全部展开';
  }

  /** 绑定"可用工具"bar（搜索框 + 全部展开）。bar 是 list 容器的紧邻前一兄弟元素。 */
  function bindToolsBar(c, bar) {
    if (!bar || !bar.classList.contains('cap-tools-bar') || bar.__bind) return;
    bar.__bind = true;
    // 叶子勾选只改内存 state（见 buildCapItem），父级读数与半选态得在这里补：
    // 委托到容器上，任何一枚复选框变化都会自底向上重算一遍（父节点派发的 change 同样走到这）。
    c.addEventListener('change', function () { syncToolTreeChecks(c); });
    var searchInput = bar.querySelector('.cap-tools-search');
    var expandAllBtn = bar.querySelector('.cap-tools-expand-all');
    // 搜索框：input 即时过滤（重渲染不动 bar，所以焦点与光标能留住）
    if (searchInput) {
      searchInput.addEventListener('input', function () {
        // 取当前 state 并重渲染列表（bar 自身不变，保焦点）
        var st = _resolveStateForToolsList(c);
        if (!st) return;
        renderToolsTree(c.id, S.catTools || [], st);
        // restore focus + caret
        var ni = bar.querySelector('.cap-tools-search');
        if (ni) { ni.focus(); var v = ni.value; ni.setSelectionRange(v.length, v.length); }
      });
    }
    if (expandAllBtn) {
      expandAllBtn.addEventListener('click', function () {
        var bodies = c.querySelectorAll('.cap-parent-body, .cap-group-body');
        var anyCollapsed = bodies.length > 0 && c.querySelectorAll('.cap-parent-body-collapsed, .cap-group-body-collapsed').length > 0;
        // 语义：还有折叠的 → 展开全部；已全部展开 → 收缩全部。按钮文字随动作切换，绝不反转。
        var expand = anyCollapsed;
        expandAllBtn.textContent = expand ? '全部收缩' : '全部展开';
        c.querySelectorAll('.cap-parent-body').forEach(function (b) {
          if (expand) b.classList.remove('cap-parent-body-collapsed');
          else b.classList.add('cap-parent-body-collapsed');
        });
        c.querySelectorAll('.cap-group-body').forEach(function (b) {
          if (expand) b.classList.remove('cap-group-body-collapsed');
          else b.classList.add('cap-group-body-collapsed');
        });
        c.querySelectorAll('.cap-group-arrow').forEach(function (a) {
          a.style.transform = expand ? 'rotate(90deg)' : '';
        });
        // 同步容器记忆集合：展开＝记住全部；收缩＝清空（下次逐条展开仍按记忆走）。
        if (c._expandedParents) {
          c._expandedParents = new Set();
          if (expand) c.querySelectorAll('.cap-parent').forEach(function (p) { c._expandedParents.add(p.getAttribute('data-p')); });
        }
        if (c._expandedGroups) {
          c._expandedGroups = new Set();
          if (expand) c.querySelectorAll('.cap-group').forEach(function (grp) { c._expandedGroups.add(grp.getAttribute('data-g')); });
        }
      });
    }
  }

  /** 从容器反推当前编辑态（5 处面板共用渲染函数）。 */
  function _resolveStateForToolsList(c) {
    if (!c) return null;
    var id = c.id || '';
    if (id === 'toolsList' && S_capEdit) return S_capEdit.tools;
    if (id === 'gToolsList' && S_globalCapEdit) return S_globalCapEdit.tools;
    if (id === 'rvmToolsList' && _rvCapEdit) return _rvCapEdit.tools;
    if (id === 'rvToolsList' && _rvCapEdit) return _rvCapEdit.tools;
    if (id === 'rpToolsList' && S_rpCapEdit) return S_rpCapEdit.tools;
    return null;
  }
