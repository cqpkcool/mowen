// 16z-form-align.js — 配置录入项统一两列对齐（2026-11-09 用户裁定）
//
// 用户口径：「样式风格保持不变，布局这样布局，左边一列宽度按内容最宽的宽带显示」——
// 每一行 = 右对齐的标签 + 左边界统一的一条控件；左列宽度按**这一屏**里最宽那条标签的内容定。
//
// 为什么不写死 CSS 像素、也不给每个 form-group 单独 grid：单独 grid 时每行各按自己的标签
// 给宽，输入框左缘就成了锯齿；写死像素则短标签那一屏白留一大截。做法是把宽度现量成
// --fa-label-w 挂在「弹窗宿主」上（CSS 变量会继承），宿主内每一格录入行共用同一列宽。
// 皮（字色/字号/边框/圆角/控件高度）全在 35-form-align.css 之外的原基线里，这一片不碰。
//
// 覆盖的是「配置类录入行」：.form-group / .mf-cell 里有标签 + 不多于两个控件。能力树、简历表、
// 文档预览、数据浏览窗那些只是借了 .form-group 壳的容器一律跳过（保持原状）。
//
// 2026-11-12 追加「录入密度」：用户裁定「一行录入布局个数需要根据内容长度进行调整，
// 不要都一行布局一个录入框」。同一轮 align() 里顺带量出每张弹窗录入区的列数与每格跨度，
// 几何住在 38-form-density.css；本片只写 .fa-dense / --fa-cols / --fa-span / .fa-wide
// 四个标记，不碰控件皮、不改配色，幂等写法照旧（值没变就不动 DOM，观察器不自激）。
(function () {
  'use strict';

  // 每张弹窗（或全屏面板）一个宿主；嵌套的 .modal-box 会被 hosts() 过滤掉，只留最外层。
  var HOST_SEL = [
    '.modal.region', '.rf-canvas-modal', '.rf-node-modal', '.modal-box',
    '.fullscreen-modal', '.wf-dialog-scoped', '.wf-node-pop',
    '.st-np-body', '.ct-detail-body'
  ].join(',');

  // 借壳但不是录入项：不碰它们的布局。
  var SKIP_SEL = '.cap-list, .cap-group, .cap-tree, .maint-table, .wf-rs-grid, .wf-brd-row,' +
    '.wjx-box, .ov-grid, .dv-paper, .pv-slide, .xv-sheet, .kbmp-tiles, .kbmp-dgrid';
  var CHILD_SKIP_SEL = '.cap-list, .cap-group, .cap-tree, .maint-table, table, .wjx-box';
  var ROW_SEL = '.form-group, .mf-cell';
  var MAIN_TAGS = { INPUT: 1, SELECT: 1, TEXTAREA: 1, BUTTON: 1, DIV: 1, SPAN: 1 };
  var MAX_LABEL_PX = 360;      // 兜住异常长标签，别把控件挤没；正常配置字段远不到这一档

  function cls(el) { return String(el && el.className || ''); }
  function hasCls(el, name) { return (' ' + cls(el) + ' ').indexOf(' ' + name + ' ') >= 0; }

  function hosts() {
    var all = Array.prototype.slice.call(document.querySelectorAll(HOST_SEL));
    return all.filter(function (h, i) {
      return !all.some(function (o, j) { return i !== j && o !== h && o.contains(h); });
    });
  }

  function isVisible(el) {
    var r = el.getBoundingClientRect();
    return r.width > 0 && r.height > 0;
  }

  /** 取标签的**内容宽**，不是它所在的列宽：列宽是我们要算的结果，拿它当输入会自证。 */
  function labelWidth(lab) {
    var w = 0;
    try {
      var range = document.createRange();
      range.selectNodeContents(lab);
      var rects = range.getClientRects();
      for (var i = 0; i < rects.length; i++) w = Math.max(w, rects[i].width);
    } catch (e) { w = 0; }
    if (!w) w = lab.getBoundingClientRect().width;
    return Math.ceil(w) + 2;   // 2px 让右对齐的字不贴住列线
  }

  /** 判断一格是不是「标签 + 控件」的录入行；返回 { label, noLabel } 或 null。 */
  function rowShape(g) {
    if (g.closest(SKIP_SEL) || g.querySelector(CHILD_SKIP_SEL)) return null;
    var lab = null, mains = [];
    for (var i = 0; i < g.children.length; i++) {
      var c = g.children[i], cc = cls(c);
      if (c.tagName === 'LABEL' || hasCls(c, 'form-group-label')) {
        if (c.querySelector('input')) return null;       // 勾选项当标签用（.switch / .chk-label）
        if (hasCls(c, 'switch') || hasCls(c, 'worker-check') || hasCls(c, 'chk-label')) return null;
        if (!lab) lab = c;
      } else if (cc.indexOf('maint-form-err') >= 0) {
        // 校验错误位：跟着控件走，不占一列（cfg-key 小字行已于 2026-11-11 退役）
      } else {
        mains.push(c);
      }
    }
    if (!mains.length || mains.length > 2) return null;
    if (!MAIN_TAGS[mains[0].tagName]) return null;
    return { label: lab, noLabel: !lab };
  }

  // ─────────────────────── 录入密度：一行放几格（2026-11-12 用户裁定） ───────────────────────
  // 「不要都一行布局一个录入框」：每行几个由**内容长度**现量决定，不写死 2 列 / 3 列。
  // 需求宽 = 宿主标签列宽 + 列距 + 控件预期内容宽（当前值 → placeholder → 最长 option，
  // 用 canvas 按控件自己的字号量，中文按实际字形宽而不是按字符数乘 7）；
  // 列宽 = 容器可见宽 ÷ 列数，列数又受「标签列 + 控件最小可用宽」约束 ⇒ 窄窗自动降列。
  // 文本域 / 无输入控件的组合块 / 语义长键（URL、Key、路径、提示词…）一律独占整行。
  var DENSE_MAX_COLS = 3;
  var DENSE_GAP = 14;
  var DENSE_MIN_CTRL = 140;   // 每列至少留给控件这么宽，低于它就少分一列
  var DENSE_ROW_RATIO = 0.6; // 散装容器里录入行占比过半才认作「录入区」
  // 弹窗主体 / 分类面板 / 能力树这些是结构壳，改成网格会破坏滚动与 flex:1，只处理录入区。
  var DENSE_SKIP_PARENT = '.modal-body, .wm-pane, .cap-list, .cap-group, .cap-tree, ' +
    '.maint-table, .wf-rs-grid, .wf-brd-row, .wjx-box, table';
  var DENSE_EXPLICIT = '.cfg-fields, .worker-form-grid2, .grid2, .al-compact-grid, .wf-boot-grid, .mf-row';
  var DENSE_LONG_HINT = /(url|key|token|secret|prompt|header|json|path|dir|目录|路径|提示词|描述|模板|命令|地址|文件|备注|说明)/i;
  var denseKeepC = [], denseKeepR = [], measureCtx = null;

  function clamp(n, lo, hi) { return Math.max(lo, Math.min(hi, n)); }
  function setVar(el, name, val) {
    if (el.style.getPropertyValue(name) !== val) el.style.setProperty(name, val);
  }
  function addCls(el, name) { if (!hasCls(el, name)) el.classList.add(name); }
  function dropCls(el, name) { if (hasCls(el, name)) el.classList.remove(name); }
  function dropVar(el, name) { if (el.style.getPropertyValue(name)) el.style.removeProperty(name); }

  /** 按控件自身的字号量文本像素宽；canvas 不进 DOM，量一万次也不会触发观察器自激。 */
  function measure(s, el) {
    if (!s) return 0;
    try {
      if (!measureCtx) measureCtx = document.createElement('canvas').getContext('2d');
      var cs = getComputedStyle(el);
      measureCtx.font = (cs.fontSize || '12px') + ' ' + (cs.fontFamily || 'sans-serif');
      return Math.ceil(measureCtx.measureText(s).width);
    } catch (e) { return s.length * 7; }
  }

  /** 取一格里的「主控件们」；隐藏的嵌套弹窗 / 校验错误位不算录入内容。 */
  function mainChildren(g) {
    var out = [], c, cc;
    for (var i = 0; i < g.children.length; i++) {
      c = g.children[i]; cc = cls(c);
      if (c.hidden || hasCls(c, 'cfg-hidden') || cc.indexOf('maint-form-err') >= 0) continue;
      if (c.tagName === 'LABEL' || hasCls(c, 'form-group-label')) continue;
      out.push(c);
    }
    return out;
  }

  /** 控件预期内容宽；Infinity / wide=true 表示这一格必须独占整行。 */
  function ctrlWant(main) {
    if (!main) return { w: 220, wide: true };
    var tag = main.tagName, type = (main.type || '').toLowerCase(), s = '', w, i;
    if (tag === 'TEXTAREA') return { w: Infinity, wide: true };
    if (tag === 'SELECT') {
      for (i = 0; i < main.options.length; i++) {
        if (main.options[i].textContent.length > s.length) s = main.options[i].textContent;
      }
      return { w: clamp(measure(s, main) + 34, 110, 300), wide: false };
    }
    if (tag === 'INPUT') {
      if (type === 'number' || type === 'date' || type === 'time') return { w: 116, wide: false };
      if (type === 'checkbox' || type === 'radio') return { w: 46, wide: false };
      if (type === 'range' || type === 'file' || type === 'color') return { w: 260, wide: false };
      s = main.value || main.placeholder || '';
      // 语义长键（URL / Key / 路径 / 提示词…）一律独占整行：只给它加宽而不换行，
      // 会在 3 列容器里出现「跨 2 列」的中间档，每行都空出一列，比一行一格更乱。
      if (DENSE_LONG_HINT.test((main.id || '') + ' ' + (main.name || '') + ' ' + (main.placeholder || ''))) {
        return { w: Infinity, wide: true };
      }
      // placeholder 只是示例文案（如「例如：代码审查 / 质量保障」），按全宽会把短字段
      // 硬撑成一整行；输入框本来就能横向滚动，未填值时按 85% 计入需求宽。
      w = measure(s, main) * (main.value ? 1 : 0.85) + 22;
      return { w: clamp(w, 120, 380), wide: false };
    }
    if (tag === 'BUTTON') return { w: clamp(measure(main.textContent, main) + 34, 110, 240), wide: false };
    // 组合块：input + 按钮（工作目录 / 名称 + 预设钮）。没有录入控件的是复杂块，独占。
    var inner = main.querySelector('input,select,textarea');
    if (!inner) return { w: Infinity, wide: true };
    var sub = ctrlWant(inner);
    if (sub.wide) return { w: Infinity, wide: true };
    var extras = main.querySelectorAll('button,.btn').length;
    return { w: clamp(sub.w + extras * 34 + 12, 140, 420), wide: false };
  }

  function rowNeed(row, labW) {
    if (hasCls(row, 'cfg-wide')) return { need: Infinity, wide: true };
    var mains = mainChildren(row), want = ctrlWant(mains[0]), extra = 0;
    for (var i = 1; i < mains.length; i++) {
      var cc = cls(mains[i]);
      if (mains[i].tagName === 'TEXTAREA' || /hint|help|note|desc|tip/i.test(cc)) {
        return { need: Infinity, wide: true };
      }
      extra += 12;
    }
    if (want.wide) return { need: Infinity, wide: true };
    return { need: labW + 12 + want.w + extra, wide: false };
  }

  function visibleKids(p) {
    var n = 0;
    for (var i = 0; i < p.children.length; i++) if (isVisible(p.children[i])) n++;
    return n;
  }

  /** 给这张弹窗里够格的录入区挂列数 / 跨度；结果先攒进 keep，收尾统一清理失效标记。 */
  function density(host, labW) {
    var rows = host.querySelectorAll('.fa-row'), groups = [], r, p, g, i, j;
    for (i = 0; i < rows.length; i++) {
      r = rows[i]; p = r.parentElement;
      if (!p || !isVisible(r) || !isVisible(p)) continue;
      if (p.matches(DENSE_SKIP_PARENT)) continue;
      g = null;
      for (j = 0; j < groups.length; j++) if (groups[j].p === p) { g = groups[j]; break; }
      if (!g) { g = { p: p, rs: [] }; groups.push(g); }
      g.rs.push(r);
    }
    for (j = 0; j < groups.length; j++) {
      g = groups[j];
      var explicit = g.p.matches(DENSE_EXPLICIT);
      if (!explicit && (g.rs.length < 2 || g.rs.length / Math.max(1, visibleKids(g.p)) < DENSE_ROW_RATIO)) continue;
      var W = g.p.clientWidth;
      if (W < 220) continue;
      var needs = [], k, packable = 0;
      for (k = 0; k < g.rs.length; k++) {
        needs.push(rowNeed(g.rs[k], labW));
        if (!needs[k].wide) packable++;
      }
      var cols = clamp(Math.floor((W + DENSE_GAP) / (labW + DENSE_MIN_CTRL + DENSE_GAP)), 1, DENSE_MAX_COLS);
      // 列数不超过「可并排的格子数」：宽容器里只有 2 个短格时按 3 列会空出右三分之一。
      cols = Math.min(cols, Math.max(1, packable));
      // 跨度只有两档：并排一格 / 独占整行。中间档（3 列里跨 2 列）必然每行留空列。
      var spansFor = function (c) {
        var cw = (W - (c - 1) * DENSE_GAP) / c, out = [];
        for (var x = 0; x < needs.length; x++) {
          var nd = needs[x];
          out.push(nd.wide || !isFinite(nd.need) || nd.need > cw + DENSE_GAP ? c : 1);
        }
        return out;
      };
      var spans = spansFor(cols), ones = 0;
      for (k = 0; k < spans.length; k++) if (spans[k] === 1) ones++;
      // 被长行打断后只剩 1~2 个短格：把列数收敛到实际可并排的格数，不留空列。
      if (ones > 0 && ones < cols) { cols = ones; spans = spansFor(cols); }
      denseKeepC.push(g.p);
      addCls(g.p, 'fa-dense');
      setVar(g.p, '--fa-cols', String(cols));
      for (i = 0; i < g.rs.length; i++) {
        r = g.rs[i];
        denseKeepR.push(r);
        setVar(r, '--fa-span', String(spans[i]));
        if (spans[i] >= cols) addCls(r, 'fa-wide');
        else dropCls(r, 'fa-wide');
      }
    }
  }

  /** 所有宿主算完再清一次：只摘本轮不合格的，值没变的一律不写 DOM（避免观察器自激）。 */
  function finishDensity() {
    var list = document.querySelectorAll('.fa-dense'), i, el;
    for (i = 0; i < list.length; i++) {
      el = list[i];
      if (denseKeepC.indexOf(el) < 0) { dropCls(el, 'fa-dense'); dropVar(el, '--fa-cols'); }
    }
    list = document.querySelectorAll('.fa-wide, [style*="--fa-span"]');
    for (i = 0; i < list.length; i++) {
      el = list[i];
      if (denseKeepR.indexOf(el) < 0) { dropCls(el, 'fa-wide'); dropVar(el, '--fa-span'); }
    }
  }

  function align() {
    var hs = hosts();
    denseKeepC = []; denseKeepR = [];
    for (var n = 0; n < hs.length; n++) {
      var host = hs[n];
      var rows = [], maxW = 0, i, shape;
      var cand = Array.prototype.slice.call(host.querySelectorAll(ROW_SEL));
      // 先摘掉上一轮挂过、这一轮已不再合格的标记（弹窗重绘会换掉整批节点）。
      var stale = host.querySelectorAll('.fa-row');
      for (i = 0; i < stale.length; i++) {
        if (cand.indexOf(stale[i]) < 0) {
          stale[i].classList.remove('fa-row', 'fa-no-label');
        }
      }
      for (i = 0; i < cand.length; i++) {
        shape = rowShape(cand[i]);
        if (!shape) { cand[i].classList.remove('fa-row', 'fa-no-label'); continue; }
        cand[i].classList.add('fa-row');
        if (shape.noLabel) cand[i].classList.add('fa-no-label');
        else cand[i].classList.remove('fa-no-label');
        rows.push({ el: cand[i], label: shape.label });
        if (shape.label && isVisible(shape.label)) maxW = Math.max(maxW, labelWidth(shape.label));
      }
      var px = Math.min(maxW, MAX_LABEL_PX);
      if (!rows.length || !px) {
        // 弹窗收着 / 这一屏没有录入项：别把变量留在壳上，打开时观察器会再量一次。
        if (host.style.getPropertyValue('--fa-label-w')) host.style.removeProperty('--fa-label-w');
        host.classList.remove('fa-scope');
        continue;
      }
      density(host, px);            // px 此刻还是数值：标签列宽是需求宽的一部分
      px += 'px';
      if (!hasCls(host, 'fa-scope')) host.classList.add('fa-scope');
      if (host.style.getPropertyValue('--fa-label-w') !== px) host.style.setProperty('--fa-label-w', px);
    }
    finishDensity();
  }

  var timer = 0, running = false;
  function schedule() {
    if (timer || running) return;
    timer = setTimeout(function () {
      timer = 0;
      running = true;
      try { align(); } catch (e) { /* 对齐只是几何，出错不许打断页面其它脚本 */ }
      running = false;
    }, 60);
  }

  function boot() {
    if (!document.body) return;
    schedule();
    // 弹窗开合（hidden）、子面板切换（active）、运行时重绘（renderConfigFields /
    // wfDialog）都会改到这几枚属性；幂等 + 只在数值变化时写，观察器不会自激。
    try {
      new MutationObserver(schedule).observe(document.body, {
        childList: true, subtree: true, attributes: true,
        attributeFilter: ['class', 'hidden', 'style']
      });
    } catch (e) { /* 老浏览器没观察器时至少首次对齐生效 */ }
    window.addEventListener('resize', schedule);
    if (document.fonts && document.fonts.ready) document.fonts.ready.then(schedule).catch(function () {});
    window.faAlignNow = align;   // 真机核对（e2e 量几何前先等它跑完）
  }

  if (document.readyState === 'loading') document.addEventListener('DOMContentLoaded', boot);
  else boot();
})();
