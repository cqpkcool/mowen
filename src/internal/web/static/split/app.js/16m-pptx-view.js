  // ═══════════════════════════════════════════════════════════════
  // 16m-pptx-view.js — 首页标签式 PowerPoint 预览（图 1 的白色功能区 + 图 2 的顶栏标签）
  //
  // 与旧办公窗彻底分家：入口在 08 的 openFile，读者是 Go 侧独立的 internal/web/pptxview，
  // 端点 /files/pptx-view；slideproc 那份版式读数与写侧一概不碰。
  // 每份 .pptx 追加一枚顶栏可关标签（12f 的动态 def），标签各挂一张整窗白底面板；
  // 同一份重复打开只切回已开的那枚，不叠第二张。
  // 功能区控件是纯外观（2026-11-05「全按图1」裁定）：只切页签 / 选张 / 改缩放 / 报页数，不接写侧。
  // ═══════════════════════════════════════════════════════════════

  /** 01 的 $ / $$ 只认 document；同时开多张 pptx 面板时必须锁在自己那一张上。 */
  function pvQ(panel, sel) { return panel.querySelector(sel); }
  function pvQA(panel, sel) { return Array.prototype.slice.call(panel.querySelectorAll(sel)); }

  var pptxTabDefs = {};
  /** 路径 → 标签 key：同一份文件只开一枚标签。 */
  var pvPathKeys = {};
  /** key → {key, path, panel, data, zoom, cur, slides}。 */
  var pvStates = {};
  /** 标签序号：只用来造不重复的 key 与面板 id。 */
  var pvSeq = 0;

  /** 后端 pptxview 直接发到纸面上的类名清单。pvPaint 用它判「这一叠有没有画出东西」，
   *  也是 frontend_deadcode_test.go 里这些 class 的生产者（Go 那一侧不在它的语料里）。 */
  var PV_BACKEND_CLASSES = '.pv-deck, .pv-slide, .pv-bg, .pv-slide-note, .pv-shape, .pv-ph, '
    + '.pv-line, .pv-hole, .pv-img, .pv-tbl, .pv-td, .pv-text, .pv-vcenter, .pv-hint, .pv-para';

  /** 其余七枚页签的示意控件（图 1 只给了「开始」那一页；这里只补同类形状，不接写侧）。 */
  var PV_OTHER_TABS = {
    insert: { name: '插入', groups: [
      { label: '幻灯片', items: [['▤', '新建幻灯片'], ['▤', '重用幻灯片']] },
      { label: '表格', items: [['▦', '表格']] },
      { label: '图像', items: [['▣', '图片'], ['▣', '屏幕截图'], ['▣', '相册']] },
      { label: '插图', items: [['◇', '形状'], ['▥', '图表'], ['◈', 'SmartArt']] },
      { label: '文本', items: [['A', '文本框'], ['▤', '页眉和页脚'], ['✎', '艺术字']] }
    ] },
    animation: { name: '动画', groups: [
      { label: '动画', items: [['★', '动画样式'], ['✎', '效果选项']] },
      { label: '高级动画', items: [['▤', '动画窗格'], ['⌁', '动画刷'], ['⏱', '计时']] },
      { label: '预览', items: [['▶', '预览']] }
    ] },
    transition: { name: '切换', groups: [
      { label: '切换到此幻灯片', items: [['◨', '无'], ['◨', '淡出'], ['◨', '擦除']] },
      { label: '效果选项', items: [['✎', '效果选项']] },
      { label: '计时', items: [['▤', '声音'], ['▤', '持续时间'], ['▤', '全部应用']] }
    ] },
    slideshow: { name: '幻灯片放映', groups: [
      { label: '开始幻灯片放映', items: [['▶', '从头开始'], ['▶', '从当前开始']] },
      { label: '设置', items: [['▤', '设置放映方式'], ['▤', '排练计时'], ['▤', '录制']] },
      { label: '监视器', items: [['▣', '监视器'], ['▤', '演讲者视图']] }
    ] },
    review: { name: '审阅', groups: [
      { label: '校对', items: [['✓', '拼写检查'], ['A', '同义词']] },
      { label: '批注', items: [['❝', '新建批注'], ['×', '删除']] },
      { label: '比较', items: [['▤', '比较']] }
    ] },
    view: { name: '视图', groups: [
      { label: '演示文稿视图', items: [['▤', '普通'], ['▤', '幻灯片浏览'], ['▤', '阅读视图']] },
      { label: '母版视图', items: [['▤', '幻灯片母版'], ['▤', '讲义母版']] },
      { label: '显示', items: [['▤', '标尺'], ['▦', '网格线'], ['▤', '参考线']] },
      { label: '缩放', items: [['▤', '100%'], ['▤', '适应窗口']] }
    ] },
    design: { name: '设计', groups: [
      { label: '主题', items: [['◨', '主题'], ['◨', '颜色'], ['A', '字体']] },
      { label: '自定义', items: [['▤', '幻灯片大小'], ['▨', '设置背景格式']] }
    ] }
  };

  /** 造一张整窗面板：外壳从 index.html/01g 的模板 clone，挂进 .layout（与 .modal.region 同一块网格地皮）。 */
  function pvCreatePanel(key, path) {
    var tpl = document.getElementById('pvShell');
    var layout = document.querySelector('.layout');
    if (!tpl || !layout) return null;
    var panel = document.createElement('div');
    panel.className = 'modal region tabbed pv-panel';
    panel.id = 'pvPanel_' + key;
    panel.setAttribute('hidden', '');
    var frag = tpl.content.cloneNode(true);
    panel.appendChild(frag);
    layout.appendChild(panel);
    var st = { key: key, path: path, panel: panel, data: null, zoom: 103, cur: 1, slides: 1 };
    pvStates[key] = st;
    pvQ(panel, '.pv-status-file').textContent = String(path || '').split('/').pop();
    pvBuildOtherGroups(panel);
    pvBind(panel, st);
    return st;
  }

  /** 七枚非「开始」页签的示意组，只建一次，之后靠 hidden 换。 */
  function pvBuildOtherGroups(panel) {
    var host = pvQ(panel, '.pv-other-groups');
    if (!host) return;
    Object.keys(PV_OTHER_TABS).forEach(function (tab) {
      var cfg = PV_OTHER_TABS[tab];
      var wrap = document.createElement('div');
      wrap.className = 'pv-ribbon-page pv-other-page';
      wrap.setAttribute('data-pv-page', tab);
      wrap.setAttribute('hidden', '');
      var groups = document.createElement('div');
      groups.className = 'pv-other-groups';
      cfg.groups.forEach(function (g) {
        var box = document.createElement('div');
        box.className = 'pv-other-group';
        var row = document.createElement('div');
        row.className = 'pv-other-btns';
        g.items.forEach(function (it) {
          var b = document.createElement('button');
          b.type = 'button'; b.className = 'pv-other-btn';
          var ico = document.createElement('span');
          ico.className = 'pv-other-ico'; ico.textContent = it[0];
          var txt = document.createElement('span'); txt.textContent = it[1];
          b.setAttribute('data-pv-a', 'tab:' + tab + ':' + it[1]);
          b.appendChild(ico); b.appendChild(txt); row.appendChild(b);
        });
        var lbl = document.createElement('div');
        lbl.className = 'pv-group-label'; lbl.textContent = g.label;
        box.appendChild(row); box.appendChild(lbl); groups.appendChild(box);
      });
      wrap.appendChild(groups);
      host.closest('.pv-ribbon').appendChild(wrap);
    });
  }

  /** 打开一份 .pptx：有标签就切过去，没有就追加一枚，然后拉读数。 */
  function pptxViewOpen(path) {
    if (!S.worker) return;
    var key = pvPathKeys[path];
    if (!key) {
      pvSeq += 1;
      key = 'pvx' + pvSeq;
      var st = pvCreatePanel(key, path);
      if (!st) return;
      pvPathKeys[path] = key;
      pptxTabDefs[key] = {
        key: key, label: String(path || '').split('/').pop(), sel: '#pvPanel_' + key,
        onClose: function () { pvDispose(key); }
      };
    }
    workTabOpen(key);
    pvLoad(key);
  }

  /** 关标签时把这一份的面板、状态、路径索引一并收掉（顶栏只剩标签，不留幽灵面板）。 */
  function pvDispose(key) {
    if (typeof ovForget === 'function') ovForget(key);
    var st = pvStates[key];
    if (st && st.panel && st.panel.parentNode) st.panel.parentNode.removeChild(st.panel);
    delete pvStates[key];
    delete pptxTabDefs[key];
    Object.keys(pvPathKeys).forEach(function (p) {
      if (pvPathKeys[p] === key) delete pvPathKeys[p];
    });
  }

  /** 12f 的 workTabActivate 收尾时调这一句：其余 pptx 面板一律收起，只留当前 key 那一张。
   *  切到某一枚 pptx 标签时还要把办公窗收掉：它不在 WORK_TABS 里，标签栏管不到它。 */
  function pptxTabApply(key) {
    Object.keys(pvStates).forEach(function (k) {
      var st = pvStates[k];
      if (st.panel) st.panel.hidden = (k !== key);
    });
    if (pvStates[key] && typeof OfficeView !== 'undefined' && typeof OfficeView.close === 'function') {
      OfficeView.close();
    }
  }

  /** 从独立读者取纸面：/files/pptx-view。 */
  function pvLoad(key) {
    var st = pvStates[key];
    if (!st || st.data) return;
    var stage = pvQ(st.panel, '.pv-stage');
    if (stage) stage.textContent = '正在读取…';
    api('GET', API + '/' + S.worker.id + '/files/pptx-view?path=' + encodeURIComponent(st.path))
      .then(function (d) {
        st.data = d;
        pvPaint(st);
      })
      .catch(function (e) {
        if (stage) stage.textContent = '读取失败：' + (e && e.message ? e.message : e);
      });
  }

  /** 把后端递来的 HTML 铺成一张张幻灯片：主台一次只显一张，左栏给每一张一枚缩略图。 */
  function pvPaint(st) {
    var d = st.data || {};
    var c = d.canvas || {};
    var cw = c.w || 1280, ch = c.h || 720;
    st.panel.style.setProperty('--pv-w', cw + 'px');
    st.panel.style.setProperty('--pv-h', ch + 'px');
    var host = pvQ(st.panel, '.pv-stage');
    if (!host) return;
    host.innerHTML = '';
    var deck = document.createElement('div');
    deck.className = 'pv-deck-holder';
    deck.innerHTML = d.html || '';
    if (!deck.querySelector(PV_BACKEND_CLASSES)) {
      var empty = document.createElement('div');
      empty.className = 'pv-empty';
      empty.textContent = '这份演示文稿没有可显示的幻灯片';
      deck.appendChild(empty);
    }
    host.appendChild(deck);
    var sections = pvQA(host, '.pv-slide');
    st.slides = Math.max(1, sections.length || d.slides || 1);
    var thumbs = pvQ(st.panel, '.pv-thumbs');
    if (thumbs) {
      thumbs.innerHTML = '';
      sections.forEach(function (sec, i) {
        var n = sec.getAttribute('data-pv-n') || String(i + 1);
        var item = document.createElement('div');
        item.className = 'pv-thumb' + (sec.getAttribute('data-pv-hidden') === '1' ? ' pv-thumb-hidden' : '');
        item.setAttribute('data-pv-go', String(i + 1));
        var no = document.createElement('span');
        no.className = 'pv-thumb-no'; no.textContent = n;
        var paper = document.createElement('div');
        paper.className = 'pv-thumb-paper';
        paper.appendChild(sec.cloneNode(true));
        item.appendChild(no); item.appendChild(paper);
        thumbs.appendChild(item);
      });
    }
    pvSetZoom(st, st.zoom);
    pvSelect(st, 1);
    pvQ(st.panel, '.pv-status-words').textContent = '字数: ' + (d.words || 0);
    var warn = pvQ(st.panel, '.pv-status-warn');
    var ws = d.warnings || [];
    if (ws.length) { warn.textContent = ws.join('；'); warn.hidden = false; }
    else { warn.textContent = ''; warn.hidden = true; }
  }

  /** 选张：主台只显这一枚，左栏同步高亮，状态栏报「第 n 页, 共 m 页」。 */
  function pvSelect(st, n) {
    st.cur = Math.max(1, Math.min(st.slides, n));
    pvQA(st.panel, '.pv-stage .pv-slide').forEach(function (sec, i) {
      sec.classList.toggle('pv-current', i + 1 === st.cur);
    });
    pvQA(st.panel, '.pv-thumb').forEach(function (t) {
      t.classList.toggle('active', Number(t.getAttribute('data-pv-go')) === st.cur);
    });
    pvQ(st.panel, '.pv-status-pages').textContent = '第 ' + st.cur + ' 页, 共 ' + st.slides + ' 页';
  }

  /** 缩放：整叠纸与缩略图各按自己的刻度缩，不重排纸面里的绝对定位形状。 */
  function pvSetZoom(st, z) {
    st.zoom = Math.max(50, Math.min(200, z));
    var holder = pvQ(st.panel, '.pv-deck-holder');
    if (holder) holder.style.zoom = (st.zoom / 100);
    pvQ(st.panel, '.pv-zoom-value').textContent = st.zoom + '%';
    pvQ(st.panel, '.pv-zoom').style.setProperty('--pv-zoom-fill',
      ((st.zoom - 50) / 150 * 100).toFixed(1) + '%');
  }

  /** 一枚面板只绑一次：页签切换、选张、命令总线、下拉、缩放。 */
  function pvBind(panel, st) {
    panel.addEventListener('click', function (e) {
      if (typeof ovRememberFocus === 'function') ovRememberFocus(panel, st.key, e);
      var rt = e.target.closest ? e.target.closest('[data-pv-tab]') : null;
      if (rt) {
        var tab = rt.getAttribute('data-pv-tab');
        pvQA(panel, '.pv-rtab').forEach(function (b) {
          var on = b === rt;
          b.classList.toggle('active', on);
          b.setAttribute('aria-selected', on ? 'true' : 'false');
        });
        pvQA(panel, '.pv-ribbon-page').forEach(function (pg) {
          pg.hidden = (pg.getAttribute('data-pv-page') !== (tab === 'home' ? 'home' : tab));
        });
        return;
      }
      var go = e.target.closest ? e.target.closest('[data-pv-go]') : null;
      if (go) { pvSelect(st, Number(go.getAttribute('data-pv-go'))); return; }
      var z = e.target.closest ? e.target.closest('[data-pv-zoom]') : null;
      if (z) { pvSetZoom(st, st.zoom + (z.getAttribute('data-pv-zoom') === 'in' ? 10 : -10)); return; }
      var a = e.target.closest ? e.target.closest('[data-pv-a]') : null;
      if (a && typeof ovExec === 'function') ovExec('pv', st, a.getAttribute('data-pv-a'), a);
    });
    panel.addEventListener('change', function (e) {
      if (typeof ovSelectChanged !== 'function') return;
      var c = e.target.className || '';
      if (c.indexOf('pv-font-size') >= 0) ovSelectChanged('pv', st, 'font-size', e.target.value);
      else if (c.indexOf('pv-font-family') >= 0) ovSelectChanged('pv', st, 'font-family', e.target.value);
    });
  }
