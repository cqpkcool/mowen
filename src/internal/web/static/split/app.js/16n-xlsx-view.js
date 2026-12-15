  // ═══════════════════════════════════════════════════════════════
  // 16n-xlsx-view.js — 首页标签式 Excel 预览（白底功能区 + 图 2 的顶栏标签）
  //
  // 与旧办公窗彻底分家：入口在 08 的 openFile，读者是 Go 侧独立的 internal/web/xlsxview，
  // 端点 /files/xlsx-view；sheetproc 的版式读数与写侧一概不碰。
  // 每份 Excel 追加一枚顶栏可关标签（12f 的动态 def），标签各挂一张整窗白底面板；
  // 同一份重复打开只切回已开的那枚，不叠第二张。
  // 功能区控件是纯外观（2026-11-05「全按图1」裁定）：只切页签 / 选表 / 选格回显 / 缩放，
  // 不接写侧。
  // ═══════════════════════════════════════════════════════════════

  /** 01 的 $ / $$ 只认 document；同时开多张 Excel 面板时必须锁在自己那一张上。 */
  function xvQ(panel, sel) { return panel.querySelector(sel); }
  function xvQA(panel, sel) { return Array.prototype.slice.call(panel.querySelectorAll(sel)); }

  var xlsxTabDefs = {};
  /** 路径 → 标签 key：同一份文件只开一枚标签。 */
  var xvPathKeys = {};
  /** key → {key, path, panel, data, zoom, cur, sheets}。 */
  var xvStates = {};
  /** 标签序号：只用来造不重复的 key 与面板 id。 */
  var xvSeq = 0;

  /** 后端 xlsxview 直接发到网格上的类名清单。xvPaint 用它判「这一本有没有画出东西」，
   *  也是 frontend_deadcode_test.go 里这些 class 的生产者（Go 那一侧不在它的语料里）。 */
  var XV_BACKEND_CLASSES = '.xv-book, .xv-sheet, .xv-tbl, .xv-gutter, .xv-col, .xv-head, '
    + '.xv-row, .xv-corner, .xv-col-head, .xv-row-head, .xv-cell, .xv-legacy, .ws-sheet';

  /** 两种来源的「一张表」：OOXML 五形是 xv-sheet，旧 .xls 转画出来的是 ws-sheet。
   *  选表、建表签都只问这一枚选择器，旧 .xls 才不会三张表一次性全铺在纸上。 */
  var XV_SECTION_SEL = '.xv-sheet, .ws-sheet';

  /** 其余七枚页签的示意控件（图 1 只给了「开始」那一页；这里只补同类形状，不接写侧）。 */
  var XV_OTHER_TABS = {
    insert: { name: '插入', groups: [
      { label: '表格', items: [['▦', '数据透视表'], ['▦', '表格']] },
      { label: '插图', items: [['▣', '图片'], ['◇', '形状'], ['◈', 'SmartArt']] },
      { label: '图表', items: [['▥', '柱形图'], ['▥', '折线图'], ['▥', '饼图']] },
      { label: '文本', items: [['A', '文本框'], ['▤', '页眉和页脚'], ['✎', '艺术字']] }
    ] },
    layout: { name: '页面布局', groups: [
      { label: '主题', items: [['◨', '主题'], ['◨', '颜色'], ['A', '字体']] },
      { label: '页面设置', items: [['▤', '页边距'], ['▤', '纸张方向'], ['▤', '纸张大小'], ['▤', '打印区域']] },
      { label: '排列', items: [['▣', '置于顶层'], ['▣', '对齐'], ['▣', '组合']] }
    ] },
    formulas: { name: '公式', groups: [
      { label: '函数库', items: [['fx', '插入函数'], ['Σ', '自动求和'], ['A', '最近使用的函数']] },
      { label: '定义的名称', items: [['▤', '名称管理器'], ['+', '定义名称']] },
      { label: '计算', items: [['↻', '计算选项'], ['▤', '立即计算']] }
    ] },
    data: { name: '数据', groups: [
      { label: '获取和转换数据', items: [['▣', '获取数据'], ['↻', '刷新全部']] },
      { label: '排序和筛选', items: [['↕', '排序'], ['▽', '筛选'], ['⌕', '高级']] },
      { label: '数据工具', items: [['▦', '分列'], ['⌫', '删除重复项'], ['✓', '数据验证']] },
      { label: '预测', items: [['▥', '预测工作表']] }
    ] },
    review: { name: '审阅', groups: [
      { label: '校对', items: [['✓', '拼写检查'], ['A', '同义词']] },
      { label: '批注', items: [['❝', '新建批注'], ['×', '删除']] },
      { label: '保护', items: [['▣', '保护工作表'], ['▤', '保护工作簿']] }
    ] },
    view: { name: '视图', groups: [
      { label: '工作簿视图', items: [['▤', '普通'], ['▤', '分页预览'], ['▤', '页面布局']] },
      { label: '显示', items: [['▤', '标尺'], ['▦', '网格线'], ['▤', '编辑栏']] },
      { label: '缩放', items: [['▤', '100%'], ['▤', '缩放到选定区域']] },
      { label: '窗口', items: [['▣', '新建窗口'], ['▤', '冻结窗格']] }
    ] },
    help: { name: '帮助', groups: [
      { label: '帮助', items: [['?', '帮助'], ['▣', '联系支持人员'], ['↻', '反馈']] }
    ] }
  };

  /** 造一张整窗面板：外壳从 index.html/01h 的模板 clone，挂进 .layout（与 .modal.region 同一块网格地皮）。 */
  function xvCreatePanel(key, path) {
    var tpl = document.getElementById('xvShell');
    var layout = document.querySelector('.layout');
    if (!tpl || !layout) return null;
    var panel = document.createElement('div');
    panel.className = 'modal region tabbed xv-panel';
    panel.id = 'xvPanel_' + key;
    panel.setAttribute('hidden', '');
    var frag = tpl.content.cloneNode(true);
    panel.appendChild(frag);
    layout.appendChild(panel);
    var st = { key: key, path: path, panel: panel, data: null, zoom: 100, cur: 1, sheets: 1 };
    xvStates[key] = st;
    xvQ(panel, '.xv-status-file').textContent = String(path || '').split('/').pop();
    xvBuildOtherGroups(panel);
    xvBind(panel, st);
    return st;
  }

  /** 七枚非「开始」页签的示意组，只建一次，之后靠 hidden 换。 */
  function xvBuildOtherGroups(panel) {
    var host = xvQ(panel, '.xv-other-groups');
    if (!host) return;
    Object.keys(XV_OTHER_TABS).forEach(function (tab) {
      var cfg = XV_OTHER_TABS[tab];
      var wrap = document.createElement('div');
      wrap.className = 'xv-ribbon-page xv-other-page';
      wrap.setAttribute('data-xv-page', tab);
      wrap.setAttribute('hidden', '');
      var groups = document.createElement('div');
      groups.className = 'xv-other-groups';
      cfg.groups.forEach(function (g) {
        var box = document.createElement('div');
        box.className = 'xv-other-group';
        var row = document.createElement('div');
        row.className = 'xv-other-btns';
        g.items.forEach(function (it) {
          var btn = document.createElement('button');
          btn.type = 'button'; btn.className = 'xv-other-btn';
          var ico = document.createElement('span');
          ico.className = 'xv-other-ico'; ico.textContent = it[0];
          var txt = document.createElement('span'); txt.textContent = it[1];
          btn.setAttribute('data-xv-a', 'tab:' + tab + ':' + it[1]);
          btn.appendChild(ico); btn.appendChild(txt); row.appendChild(btn);
        });
        var lbl = document.createElement('div');
        lbl.className = 'xv-group-label'; lbl.textContent = g.label;
        box.appendChild(row); box.appendChild(lbl); groups.appendChild(box);
      });
      wrap.appendChild(groups);
      host.closest('.xv-ribbon').appendChild(wrap);
    });
  }

  /** 打开一份 Excel：有标签就切过去，没有就追加一枚，然后拉读数。 */
  function xlsxViewOpen(path) {
    if (!S.worker) return;
    var key = xvPathKeys[path];
    if (!key) {
      xvSeq += 1;
      key = 'xvx' + xvSeq;
      var st = xvCreatePanel(key, path);
      if (!st) return;
      xvPathKeys[path] = key;
      xlsxTabDefs[key] = {
        key: key, label: String(path || '').split('/').pop(), sel: '#xvPanel_' + key,
        onClose: function () { xvDispose(key); }
      };
    }
    workTabOpen(key);
    xvLoad(key);
  }

  /** 关标签时把这一份的面板、状态、路径索引一并收掉（顶栏只剩标签，不留幽灵面板）。 */
  function xvDispose(key) {
    if (typeof ovForget === 'function') ovForget(key);
    var st = xvStates[key];
    if (st && st.panel && st.panel.parentNode) st.panel.parentNode.removeChild(st.panel);
    delete xvStates[key];
    delete xlsxTabDefs[key];
    Object.keys(xvPathKeys).forEach(function (p) {
      if (xvPathKeys[p] === key) delete xvPathKeys[p];
    });
  }

  /** 12f 的 workTabActivate 收尾时调这一句：其余 Excel 面板一律收起，只留当前 key 那一张。
   *  切到某一枚 Excel 标签时还要把办公窗收掉：它不在 WORK_TABS 里，标签栏管不到它。 */
  function xlsxTabApply(key) {
    Object.keys(xvStates).forEach(function (k) {
      var st = xvStates[k];
      if (st.panel) st.panel.hidden = (k !== key);
    });
    if (xvStates[key] && typeof OfficeView !== 'undefined' && typeof OfficeView.close === 'function') {
      OfficeView.close();
    }
  }

  /** 从独立读者取网格：/files/xlsx-view。 */
  function xvLoad(key) {
    var st = xvStates[key];
    if (!st || st.data) return;
    var stage = xvQ(st.panel, '.xv-stage');
    if (stage) stage.textContent = '正在读取…';
    api('GET', API + '/' + S.worker.id + '/files/xlsx-view?path=' + encodeURIComponent(st.path))
      .then(function (d) {
        st.data = d;
        xvPaint(st);
      })
      .catch(function (e) {
        if (stage) stage.textContent = '读取失败：' + (e && e.message ? e.message : e);
      });
  }

  /** 把后端递来的 HTML 铺进网格：底部表签一次列全，主台一次只显一张表。 */
  function xvPaint(st) {
    var d = st.data || {};
    var stage = xvQ(st.panel, '.xv-stage');
    if (!stage) return;
    stage.innerHTML = '';
    var book = document.createElement('div');
    book.className = 'xv-book-holder';
    book.innerHTML = d.html || '';
    if (!book.querySelector(XV_BACKEND_CLASSES)) {
      var empty = document.createElement('div');
      empty.className = 'xv-empty';
      empty.textContent = '这份工作簿没有可显示的工作表';
      book.appendChild(empty);
    }
    stage.appendChild(book);
    var sections = xvQA(st.panel, '.xv-stage ' + XV_SECTION_SEL);
    st.sheets = Math.max(1, sections.length || (d.sheets || []).length || 1);
    var tabs = xvQ(st.panel, '.xv-sheet-tabs');
    if (tabs) {
      tabs.innerHTML = '';
      sections.forEach(function (sec, i) {
        var name = sec.getAttribute('data-xv-sheet') || sec.dataset.sheet || ('Sheet' + (i + 1));
        var hidden = sec.getAttribute('data-xv-hidden') === '1' || sec.dataset.sheetHidden === '1';
        var btn = document.createElement('button');
        btn.type = 'button';
        btn.className = 'xv-sheet-tab' + (hidden ? ' xv-sheet-tab-hidden' : '');
        btn.setAttribute('data-xv-sheet-go', String(i + 1));
        btn.textContent = name;
        tabs.appendChild(btn);
      });
    }
    xvSetZoom(st, st.zoom);
    xvSelectSheet(st, 1);
    var counts = xvQ(st.panel, '.xv-status-counts');
    if (counts) counts.textContent = '格数: ' + (d.cells || 0) + '　字数: ' + (d.words || 0);
    var warn = xvQ(st.panel, '.xv-status-warn');
    var ws = d.warnings || [];
    if (ws.length) { warn.textContent = ws.join('；'); warn.hidden = false; }
    else { warn.textContent = ''; warn.hidden = true; }
  }

  /** 选表：主台只显这一枚，底部表签同步高亮，状态栏报「第 n 张, 共 m 张」。 */
  function xvSelectSheet(st, n) {
    st.cur = Math.max(1, Math.min(st.sheets, n));
    xvQA(st.panel, '.xv-stage ' + XV_SECTION_SEL).forEach(function (sec, i) {
      sec.hidden = (i + 1 !== st.cur);
    });
    xvQA(st.panel, '.xv-sheet-tab').forEach(function (t) {
      t.classList.toggle('active', Number(t.getAttribute('data-xv-sheet-go')) === st.cur);
    });
  }

  /** 选格：名称框/编辑栏回显那一格的值，状态栏报计数与求和（只读，不写文件）。
   *  两种来源的格子：OOXML 是 xv-cell（data-xv-ref），旧 .xls 是 ws-cell（data-ref）。 */
  function xvSelectCell(st, cell) {
    var ref = cell.getAttribute('data-xv-ref') || cell.getAttribute('data-ref') || '';
    var text = cell.textContent || '';
    var box = xvQ(st.panel, '.xv-namebox');
    if (box) box.textContent = ref || 'A1';
    var input = xvQ(st.panel, '.xv-formula-input');
    if (input) input.value = text;
    xvQA(st.panel, '.xv-cell, .ws-cell').forEach(function (c) { c.classList.remove('xv-sel'); });
    cell.classList.add('xv-sel');
    var counts = xvQ(st.panel, '.xv-status-counts');
    if (counts) {
      var num = parseFloat(String(text).replace(/[,，\s]/g, ''));
      counts.textContent = '计数: 1' + (isFinite(num) ? '　求和: ' + num : '');
    }
  }

  /** 缩放：整张网格用 CSS zoom，不重排格子的绝对宽度。 */
  function xvSetZoom(st, z) {
    st.zoom = Math.max(50, Math.min(200, z));
    var stage = xvQ(st.panel, '.xv-stage');
    if (stage) stage.style.zoom = (st.zoom / 100);
    xvQ(st.panel, '.xv-zoom-value').textContent = st.zoom + '%';
    xvQ(st.panel, '.xv-zoom').style.setProperty('--xv-zoom-fill',
      ((st.zoom - 50) / 150 * 100).toFixed(1) + '%');
  }

  /** 一枚面板只绑一次：页签切换、选表、选格、命令总线、编辑栏、下拉、缩放。 */
  function xvBind(panel, st) {
    panel.addEventListener('click', function (e) {
      if (typeof ovRememberFocus === 'function') ovRememberFocus(panel, st.key, e);
      var rt = e.target.closest ? e.target.closest('[data-xv-tab]') : null;
      if (rt) {
        var tab = rt.getAttribute('data-xv-tab');
        xvQA(panel, '.xv-rtab').forEach(function (b) {
          var on = b === rt;
          b.classList.toggle('active', on);
          b.setAttribute('aria-selected', on ? 'true' : 'false');
        });
        xvQA(panel, '.xv-ribbon-page').forEach(function (pg) {
          pg.hidden = (pg.getAttribute('data-xv-page') !== (tab === 'home' ? 'home' : tab));
        });
        return;
      }
      var go = e.target.closest ? e.target.closest('[data-xv-sheet-go]') : null;
      if (go) { xvSelectSheet(st, Number(go.getAttribute('data-xv-sheet-go'))); return; }
      var z = e.target.closest ? e.target.closest('[data-xv-zoom]') : null;
      if (z) { xvSetZoom(st, st.zoom + (z.getAttribute('data-xv-zoom') === 'in' ? 10 : -10)); return; }
      var cell = e.target.closest ? e.target.closest('.xv-cell, .ws-cell') : null;
      if (cell && panel.contains(cell)) { xvSelectCell(st, cell); return; }
      var add = e.target.closest ? e.target.closest('.xv-sheet-add') : null;
      if (add && typeof ovExec === 'function') {
        ovExec('xv', st, 'tab:sheetbar:新建工作表', add); return;
      }
      var a = e.target.closest ? e.target.closest('[data-xv-a]') : null;
      if (a && typeof ovExec === 'function') ovExec('xv', st, a.getAttribute('data-xv-a'), a);
    });
    panel.addEventListener('change', function (e) {
      if (typeof ovSelectChanged !== 'function') return;
      var c = e.target.className || '';
      if (c.indexOf('xv-font-size') >= 0) ovSelectChanged('xv', st, 'font-size', e.target.value);
      else if (c.indexOf('xv-font-family') >= 0) ovSelectChanged('xv', st, 'font-family', e.target.value);
      else if (c.indexOf('xv-numfmt') >= 0) ovSelectChanged('xv', st, 'numfmt', e.target.value);
    });
    var fx = xvQ(panel, '.xv-formula-input');
    if (fx) {
      fx.removeAttribute('readonly');
      fx.readOnly = false;
      fx.addEventListener('change', function () {
        if (typeof ovSelectChanged === 'function') ovSelectChanged('xv', st, 'formula', fx.value);
      });
    }
  }
