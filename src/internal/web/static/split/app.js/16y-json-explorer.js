  // ── jsonflow「数据浏览」（用户 2026-11-09）──────────────────────────────────
  // 读法照 json_explorer.html 那一套：搜索 key / value、逐节点开合、全部展开 / 收起、
  // 复制 JSON / 复制路径、树形 ↔ 原始视图、对象 / 数组 / 字段 / 大小统计、路径面包屑。
  // 皮按本系统：wfDialog 的居中卡片壳 + Darcula 变量（样式在 style.css/34-json-explorer.css）。
  //
  // 数据只有两个现成来源，不再加接口、不写库、不调模型。两份都是「最小生成集」：
  // 只有 taskText + steps（seq/kind/tool/args/params.key/params.origin），
  // 没有推理、最终答复、统计、工具返回原文与任何解释性文字。
  //   ① 提炼预览回包里的 jsonFlowPreview（flowPairPreview 里 BuildJSONFlow 造出的原文）；
  //   ② 生成后落在入口节点 config.jsonFlow 上的同一份（attachFlowMeta）。
  // 两枚入口按钮都走 document 级事件委托（data-wjx-open）：节点属性窗每次重绘不必重新接线，
  // 提炼弹窗的预览数据也不必塞进 DOM。

  var wjxPreviewFlow = null;
  var WJX_MAX_NODES = 3000;

  /** 提炼预览成功后暂存那一份 jsonflow；预览回包只在 .then 里活着，按钮点击时再取。 */
  function wjxSetPreviewFlow(flow) { wjxPreviewFlow = flow || null; }

  /** config 里的 jsonflow 可能被手工编辑成 JSON 字符串，与 playbook 同口径兼容。 */
  function wjxNormalize(data) {
    if (typeof data === 'string') {
      try { return JSON.parse(data); } catch (e) { return null; }
    }
    return (data && typeof data === 'object') ? data : null;
  }

  /** 第二条入口：当前选中的工作流里，入口节点上固化的那份结构化记录。 */
  function wjxFlowOfEdit() {
    var nodes = (typeof wfEdit !== 'undefined' && wfEdit && Array.isArray(wfEdit.nodes))
      ? wfEdit.nodes : [];
    for (var i = 0; i < nodes.length; i++) {
      var c = nodes[i] && nodes[i].config;
      if (c && c.jsonFlow) return c.jsonFlow;
    }
    return null;
  }

  function wjxType(v) {
    if (v === null) return 'null';
    return Array.isArray(v) ? 'array' : typeof v;
  }

  function wjxPathText(path) {
    if (!path || !path.length) return '$';
    var s = '';
    for (var i = 0; i < path.length; i++) {
      var p = path[i];
      if (typeof p === 'number') s += '[' + p + ']';
      else if (/^[a-zA-Z_$][\w$]*$/.test(p)) s += '.' + p;
      else s += '[' + JSON.stringify(p) + ']';
    }
    return s.replace(/^\./, '');
  }

  function wjxStats(root) {
    var st = { objects: 0, arrays: 0, fields: 0 };
    (function walk(v, depth) {
      if (!v || typeof v !== 'object' || depth > 80) return;
      if (Array.isArray(v)) st.arrays++; else st.objects++;
      var keys = Object.keys(v);
      st.fields += keys.length;
      for (var i = 0; i < keys.length; i++) walk(v[keys[i]], depth + 1);
    })(root, 0);
    return st;
  }

  function wjxSizeText(n) {
    return n < 1024 ? n + ' B' : (n / 1024).toFixed(2) + ' KB';
  }

  /** 系统剪贴板：优先 navigator.clipboard，http 页面上被拒时回落 execCommand。 */
  function wjxCopy(text, label, onDone) {
    var done = function () {
      if (onDone) onDone(label);
      toast(label, 'ok');
    };
    if (navigator.clipboard && navigator.clipboard.writeText) {
      navigator.clipboard.writeText(text).then(done, function () { wjxCopyFallback(text, done); });
    } else {
      wjxCopyFallback(text, done);
    }
  }

  function wjxCopyFallback(text, done) {
    var ta = document.createElement('textarea');
    ta.className = 'wjx-clip';
    ta.value = text;
    document.body.appendChild(ta);
    ta.select();
    try { document.execCommand('copy'); done(); } catch (e) { toast('浏览器拒绝复制，请用「原始视图」手动选中', 'warn'); }
    document.body.removeChild(ta);
  }

  /**
   * 打开一扇只读的 JSON 数据浏览窗。data 可以是对象或 JSON 字符串；
   * opts = { title, sub }。返回 wfDialog 那三件套，便于调用方自行收窗。
   */
  function wfJsonExplorer(data, opts) {
    opts = opts || {};
    var root = wjxNormalize(data);
    var pretty = root ? JSON.stringify(root, null, 2) : '';
    var st = root ? wjxStats(root) : { objects: 0, arrays: 0, fields: 0 };
    var size = 0;
    try { size = new Blob([pretty]).size; } catch (e) { size = pretty.length; }

    var bodyHtml =
      '<div class="wjx-intro"><div class="wjx-intro-main"><b>数据浏览</b><span>' +
        esc(opts.sub || '交互式树形结构 · 点击节点展开或收起') +
      '</span></div><span class="wjx-tag">PREVIEW</span></div>' +
      '<div class="wjx-tools">' +
        '<div class="wjx-search"><span class="wjx-search-ico">⌕</span>' +
          '<input type="text" class="wjx-q" spellcheck="false" placeholder="搜索 key 或 value…"></div>' +
        '<button type="button" class="btn tiny" data-wjx-act="expand">全部展开</button>' +
        '<button type="button" class="btn tiny" data-wjx-act="collapse">全部收起</button>' +
        '<button type="button" class="btn tiny" data-wjx-act="copy">复制 JSON</button>' +
        '<button type="button" class="btn tiny" data-wjx-act="view">原始视图</button>' +
      '</div>' +
      '<div class="wjx-stats"><span>对象 <b>' + st.objects + '</b></span><span>数组 <b>' +
        st.arrays + '</b></span><span>字段 <b>' + st.fields + '</b></span><span>大小 <b>' +
        esc(wjxSizeText(size)) + '</b></span><span class="wjx-status">解析成功</span></div>' +
      '<div class="wjx-crumb">根节点 /</div>' +
      '<div class="wjx-view"></div>';

    var dlg = wfDialog(opts.title || 'jsonflow · 数据浏览', 980, bodyHtml);
    var overlay = dlg.body.closest('.modal.dialog-overlay');
    if (overlay) overlay.classList.add('wjx-overlay');
    var box = dlg.body.parentElement;
    if (box) {
      // wfDialog 只认像素宽；这里换成随视口收缩的尺寸，窄窗口不会从两侧撑出去。
      box.style.width = 'min(980px, calc(100vw - 48px))';
      box.style.height = 'min(76vh, 780px)';
    }
    dlg.body.classList.add('wjx-body');

    var q = function (sel) { return dlg.body.querySelector(sel); };
    var view = q('.wjx-view');
    var search = q('.wjx-q');
    var status = q('.wjx-status');
    var crumb = q('.wjx-crumb');
    var meta = {};        // 节点 id → { path, search, full, container }
    var expanded = {};    // 节点 id → true
    var seq = 0;
    var truncated = false;
    var rawMode = false;

    function say(text) { if (status) status.textContent = text; }

    function toggleText(node, open) {
      if (node && node.getAttribute('data-wjx-toggle')) node.textContent = open ? '▾' : '▸';
    }

    /** 搜索命中的那一枚要用整份原文比：长字符串在树上只露前 180 字，命中后半段也得亮。 */
    function nodeHtml(key, val, path, depth) {
      if (seq >= WJX_MAX_NODES) { truncated = true; return ''; }
      var id = 'n' + (seq++);
      var t = wjxType(val);
      var isBox = t === 'object' || t === 'array';
      var keys = isBox ? Object.keys(val) : [];
      var p = wjxPathText(path);
      var keyText = key === null ? 'root' : (typeof key === 'number' ? '[' + key + ']' : String(key));
      var full = isBox ? '' : String(val);
      meta[id] = {
        path: p,
        full: full,
        container: isBox,
        // 只按 key / 值 / 类型匹配；不把路径并进来，否则搜 steps 会把整支子树都点亮。
        search: (keyText + ' ' + t + ' ' + (isBox ? (t + '(' + keys.length + ')') : full)).toLowerCase()
      };
      // 切视图回来仍按用户刚才的开合状态画；从未碰过的节点默认摊开根与一级容器。
      var open = (id in expanded) ? expanded[id] : depth < 1;

      var keyHtml = key === null
        ? '<span class="wjx-root">root</span>'
        : '<span class="wjx-key">' + esc(keyText) + '</span><span class="wjx-colon">:</span>';
      var valHtml;
      if (isBox) {
        valHtml = '<span class="wjx-summary">' + (t === 'array' ? 'Array' : 'Object') +
          '(' + keys.length + ')</span>';
      } else if (t === 'string') {
        var s = full;
        var short = s.length > 180 ? s.slice(0, 180) : s;
        valHtml = '<span class="wjx-val wjx-v-string" data-wjx-val="' + id + '">"' + esc(short) +
          (s.length > 180 ? '<button type="button" class="wjx-more" data-wjx-more="' + id + '">… 全文</button>' : '') +
          '"</span>';
      } else {
        valHtml = '<span class="wjx-val wjx-v-' + t + '">' + esc(full) + '</span>';
      }
      var html = '<div class="wjx-node" data-wjx-node="' + id + '">' +
        '<div class="wjx-row">' +
          '<span class="wjx-toggle" data-wjx-toggle="' + (isBox ? id : '') + '">' +
            (isBox ? (open ? '▾' : '▸') : '') + '</span>' +
          keyHtml + '<span class="wjx-type wjx-t-' + t + '">' + t + '</span>' + valHtml +
          '<span class="wjx-acts"><button type="button" class="wjx-mini" data-wjx-copy="' + id +
            '" title="复制这一格的路径">路径</button></span>' +
        '</div>';
      if (isBox) {
        html += '<div class="wjx-children' + (open ? '' : ' wjx-hide') + '" data-wjx-children="' + id + '">';
        if (!keys.length) html += '<div class="wjx-summary">（空）</div>';
        for (var i = 0; i < keys.length; i++) {
          var k = keys[i];
          if (seq >= WJX_MAX_NODES) { truncated = true; break; }
          html += nodeHtml(t === 'array' ? Number(k) : k, val[k], path.concat(t === 'array' ? Number(k) : k), depth + 1);
        }
        html += '</div>';
      }
      return html + '</div>';
    }

    function renderTree() {
      seq = 0; truncated = false; meta = {};
      if (!root) {
        view.innerHTML = '<div class="wjx-empty"><div class="wjx-empty-ico">{ }</div>' +
          '这份 jsonflow 没有读到内容；请重新提炼一次，或用「原始视图」核对回包。</div>';
        return;
      }
      var html = nodeHtml(null, root, [], 0);
      if (truncated) html += '<div class="wjx-empty">结构超过 ' + WJX_MAX_NODES +
        ' 格，只渲染了前面这些；要看全文请切到「原始视图」。</div>';
      view.innerHTML = '<div class="wjx-tree">' + html + '</div>';
      applySearch();
    }

    function applySearch() {
      if (rawMode) { say('切回树形视图后按关键词定位'); return; }
      var word = String((search && search.value) || '').trim().toLowerCase();
      var nodes = view.querySelectorAll('.wjx-node');
      var hits = 0;
      for (var i = 0; i < nodes.length; i++) {
        var n = nodes[i];
        var row = n.firstElementChild;
        if (!row) continue;
        row.classList.remove('wjx-hit');
        var m = meta[n.getAttribute('data-wjx-node')];
        if (!word || !m || m.search.indexOf(word) < 0) continue;
        hits++;
        row.classList.add('wjx-hit');
        // 命中的那一格可能埋在收起的父节点里：把每一层祖先就地摊开。
        var p = n.parentElement;
        while (p && p !== view) {
          if (p.classList && p.classList.contains('wjx-children')) {
            var pid = p.getAttribute('data-wjx-children');
            p.classList.remove('wjx-hide');
            expanded[pid] = true;
            toggleText(view.querySelector('[data-wjx-toggle="' + pid + '"]'), true);
          }
          p = p.parentElement;
        }
      }
      if (!word) say('解析成功');
      else say(hits ? ('命中 ' + hits + ' 格') : '没有匹配的 key 或 value');
    }

    function setAll(open) {
      if (rawMode) return;
      var boxes = view.querySelectorAll('.wjx-children');
      for (var i = 0; i < boxes.length; i++) {
        var id = boxes[i].getAttribute('data-wjx-children');
        if (open) { boxes[i].classList.remove('wjx-hide'); expanded[id] = true; }
        else { boxes[i].classList.add('wjx-hide'); expanded[id] = false; }
      }
      var toggles = view.querySelectorAll('[data-wjx-toggle]');
      for (var j = 0; j < toggles.length; j++) toggleText(toggles[j], open);
      applySearch();
    }

    function switchView() {
      rawMode = !rawMode;
      var btn = q('[data-wjx-act="view"]');
      if (btn) btn.textContent = rawMode ? '树形视图' : '原始视图';
      if (rawMode) {
        view.innerHTML = '<pre class="wjx-raw">' + esc(pretty) + '</pre>';
        say('原始视图 · 只读');
      } else {
        renderTree();
      }
    }

    function toggleNode(id, row) {
      var children = view.querySelector('[data-wjx-children="' + id + '"]');
      if (!children) return;
      var open = children.classList.contains('wjx-hide');
      if (open) children.classList.remove('wjx-hide');
      else children.classList.add('wjx-hide');
      expanded[id] = open;
      toggleText(row.querySelector('[data-wjx-toggle]'), open);
    }

    dlg.body.addEventListener('click', function (e) {
      var target = e.target && e.target.closest ? e.target : null;
      if (!target) return;
      var act = target.closest('[data-wjx-act]');
      if (act) {
        var a = act.getAttribute('data-wjx-act');
        if (a === 'expand') setAll(true);
        else if (a === 'collapse') setAll(false);
        else if (a === 'copy') wjxCopy(pretty, '已复制 JSON', say);
        else if (a === 'view') switchView();
        return;
      }
      var more = target.closest('[data-wjx-more]');
      if (more) {
        var mid = more.getAttribute('data-wjx-more');
        var valEl = view.querySelector('[data-wjx-val="' + mid + '"]');
        if (valEl && meta[mid]) valEl.textContent = '"' + meta[mid].full + '"';
        e.stopPropagation();
        return;
      }
      var copy = target.closest('[data-wjx-copy]');
      if (copy) {
        var cid = copy.getAttribute('data-wjx-copy');
        var m = meta[cid];
        if (m) {
          wjxCopy(m.path, '已复制路径', say);
          crumb.textContent = '当前路径：' + m.path;
        }
        e.stopPropagation();
        return;
      }
      var row = target.closest('.wjx-row');
      if (!row) return;
      var node = row.parentElement;
      var id = node && node.getAttribute('data-wjx-node');
      if (!id) return;
      if (meta[id]) crumb.textContent = '当前路径：' + meta[id].path;
      var toggle = target.closest('[data-wjx-toggle]');
      // 点三角或整行都能开合；叶子只更新面包屑。
      if (meta[id].container) toggleNode(id, row);
    });

    if (search) search.addEventListener('input', applySearch);
    renderTree();

    var close = document.createElement('button');
    close.className = 'btn ghost'; close.type = 'button'; close.textContent = '关闭';
    close.addEventListener('click', dlg.close);
    dlg.foot.appendChild(close);
    return dlg;
  }

  // 两枚入口：提炼弹窗（预览回包）/ 流水线节点属性窗（生成后固化在 config.jsonFlow）。
  // 事件挂在 document 上，属性窗每次重绘都不会把按钮的接线冲掉。
  document.addEventListener('click', function (e) {
    var btn = e.target && e.target.closest ? e.target.closest('[data-wjx-open]') : null;
    if (!btn) return;
    e.preventDefault();
    var kind = btn.getAttribute('data-wjx-open');
    if (kind === 'preview') {
      if (!wjxPreviewFlow) { toast('这一轮预览没有返回 jsonflow 原文', 'warn'); return; }
      wfJsonExplorer(wjxPreviewFlow, {
        title: 'jsonflow · 数据浏览',
        sub: '提炼预览：调用序列与参数来源（只读，不写库、不调模型；不含推理与答复）'
      });
    } else if (kind === 'flow') {
      var flow = wjxFlowOfEdit();
      if (!flow) { toast('这条工作流没有留下 jsonflow 原文', 'warn'); return; }
      wfJsonExplorer(flow, {
        title: 'jsonflow · 数据浏览',
        sub: '生成时固化在入口节点的最小记录：调用序列与参数来源（只读）'
      });
    }
  });
