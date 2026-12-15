// ═══════════════════════════════════════════════════════════════
  // 16u-view-insert.js — 插入族的真执行器（上）：落点、内联录入条、页面结构与三形共用的对象
  //
  // 用户 2026-11-06 点名：「插入分页符没有真正的分页。其实插入菜单下所有功能都不正常。
  // 只有标识符号。」——这一族以前只画一枚［XX占位］虚线芯片，那是假旋钮的另一种画法。
  // 现在每枚钮都改屏上那份 DOM：分页符真的翻页并重算页码，表格真画出一张能录字的表，
  // 页眉/页脚/页码进的是纸上那两条带子。
  // 三条边界：① 只读预览——一律不写文件，回执里明说；② 录入走内联条，不弹窗（用户裁定）；
  // ③ 效果要能被 e2e 量到，所以每族都留下按类名点名的 DOM 形状，不是只换状态栏一句话。
  // ═══════════════════════════════════════════════════════════════

  /** 可被「排布」那一族挑中的对象：插进去的图片/形状/文本框/图表/图示都带这三枚类名。 */
  var OV_OBJ_SEL = '.ov-obj';

  /** 最后一个可落点宿主：Word＝最后一张真纸的正文格，PPT＝当前那张幻灯片，Excel＝当前那张表。
   *  取「最后」而不是「第一」：没有焦点块时东西该落在文末，落在第一页中间不是 Word 的行为。 */
  function ovHost(panel, kind) {
    if (kind === 'dv') {
      var pages = ovQA(panel, '.dv-paper.dv-paged:not(.dv-msg) .dv-doc');
      return pages.length ? pages[pages.length - 1] : ovQ(panel, '.dv-measure .dv-doc');
    }
    if (kind === 'pv') return ovQ(panel, '.pv-stage .pv-slide.pv-current') || ovQ(panel, '.pv-stage .pv-slide');
    return ovQ(panel, '.xv-stage ' + XV_SECTION_SEL + ':not([hidden])') || ovQ(panel, '.xv-stage');
  }

  /** 把节点落到插入点：inline=true 并进焦点块末尾（文字级的东西：图片、链接、脚注标记），
   *  false 作为焦点块的下一块（块级：表格、图示、分页符）。都没有焦点就落到文末。
   *  返回落点宿主，供调用方继续补结构。 */
  function ovPlace(panel, kind, key, node, inline) {
    var host = ovHost(panel, kind);
    if (!host) return null;
    var f = ovFocusBlock(panel, ovState(key));
    if (f && panel.contains(f)) {
      if (inline) { f.appendChild(node); return host; }
      var anchor = f;
      // Word 的块级插入物（分页符、表格、图示……）必须落在「一枚枚正文块」之间：插入点若是在
      // 表格格子里、文本框内那一段里，或刚套完加粗/链接的行内 span 上，直接插在它旁边就等于
      // 把分页符塞进那块肚子里——dvReflow 只搬正文格的直接子节点，那一枚按下去屏上什么都不变
      // （2026-11-06 用户点名「插入分页符没有真正的分页」的第二个形状）。所以先爬到最近一枚
      // 直接挂在正文格下的块，再插到它后面；爬不出正文格就退回文末。
      if (kind === 'dv') {
        var guard = 0;
        while (guard++ < 32 && anchor.parentNode && anchor.parentNode !== panel &&
               !(anchor.parentNode.classList && anchor.parentNode.classList.contains('dv-doc'))) {
          anchor = anchor.parentNode;
        }
        if (!(anchor.parentNode && anchor.parentNode.classList &&
              anchor.parentNode.classList.contains('dv-doc'))) anchor = null;
      }
      var par = anchor && anchor.parentNode;
      if (par) { par.insertBefore(node, anchor.nextSibling); return host; }
    }
    host.appendChild(node);
    return host;
  }

  /** 内联录入条：一行挂在功能区与内容之间（与查找条同一条纪律：内联、不弹窗）。
   *  fields=[{label,ph,value,type}]；回车或点「确定」把各格当前值交给 onOk；× 收条。
   *  同一时刻只留一条：再开一枚钮就换掉上一条的内容，不留两条互相抢焦点的条。 */
  function ovBar(panel, kind, title, fields, onOk) {
    var old = ovQ(panel, '.ov-bar-ins');
    if (old) old.parentNode.removeChild(old);
    var bar = el('div', 'ov-bar-ins');
    var lab = el('span', 'ov-bar-ins-title', title);
    bar.appendChild(lab);
    var inputs = [];
    fields.forEach(function (fd) {
      if (fd.label) bar.appendChild(el('span', 'ov-bar-ins-lab', fd.label));
      // fd.options 给的下拉（插入函数那一族要挑函数名），否则是文本框：两条同挂 .ov-bar-ins-input，
      // 这样「内联栏里有没有输入位」那条判据不用为下拉另开一支。
      var i = el(fd.options ? 'select' : 'input', 'ov-bar-ins-input');
      if (fd.options) {
        fd.options.forEach(function (o) { i.appendChild(el('option', '', o)); });
        i.value = fd.value === undefined ? String(fd.options[0]) : String(fd.value);
      } else {
        i.type = fd.type || 'text';
        i.placeholder = fd.ph || '';
        i.value = fd.value === undefined ? '' : String(fd.value);
      }
      i.setAttribute('aria-label', fd.aria || fd.label || title);
      bar.appendChild(i); inputs.push(i);
    });
    var ok = el('button', 'ov-bar-ins-btn ov-bar-ins-ok', '确定');
    ok.type = 'button';
    var go = function () {
      var vals = inputs.map(function (n) { return n.value; });
      bar.parentNode.removeChild(bar);
      onOk(vals);
    };
    ok.addEventListener('click', go);
    bar.appendChild(ok);
    var x = el('button', 'ov-bar-ins-btn ov-bar-ins-close', '×');
    x.type = 'button'; x.title = '取消';
    x.addEventListener('click', function () {
      if (bar.parentNode) bar.parentNode.removeChild(bar);
      ovNote(panel, kind, '已取消「' + title + '」，没有插入任何东西');
    });
    bar.appendChild(x);
    inputs.forEach(function (n) {
      n.addEventListener('keydown', function (e) {
        if (e.key === 'Enter') { e.preventDefault(); go(); }
        if (e.key === 'Escape') { if (n.parentNode) n.parentNode.removeChild(n); }
      });
    });
    var ws = ovQ(panel, '.dv-workspace, .xv-workspace, .pv-workspace, .pv-body');
    if (ws && ws.parentNode) ws.parentNode.insertBefore(bar, ws);
    var f0 = inputs[0];
    if (f0) {
      f0.focus();
      if (f0.setSelectionRange) f0.setSelectionRange(f0.value.length, f0.value.length);
    }
    // 点下这一枚的这一刻要落一句属于它自己的回执：状态栏那格留着上一条的字，
    // 「打开内联栏」就会看起来像上一条命令又跑了一遍（假成功的一种形状）。
    ovNote(panel, kind, '已展开「' + title + '」的内联栏，填完按确定（不写入文件）');
    return bar;
  }

  /** 表格尺寸盘：Word/PowerPoint 那枚方格盘，划过报「r×c」，点一下就把这张表插进去。
   *  方格是真按钮（e2e 用 data-ov-rc 现点），不做 hover-only——hover 才出现的选择器验不到，
   *  而且「悬浮才出现的占位元素」那一族会抖。 */
  function ovSizeBar(panel, kind, rows, cols, onPick) {
    var old = ovQ(panel, '.ov-bar-ins');
    if (old) old.parentNode.removeChild(old);
    var bar = el('div', 'ov-bar-ins ov-bar-grid');
    bar.appendChild(el('span', 'ov-bar-ins-title', '表格'));
    var grid = el('div', 'ov-grid-pick');
    var read = el('span', 'ov-grid-read', '1×1');
    for (var r = 1; r <= rows; r++) {
      for (var c = 1; c <= cols; c++) {
        var cell = el('span', 'ov-pick-cell');
        cell.setAttribute('data-ov-rc', r + 'x' + c);
        cell.setAttribute('data-r', String(r));
        cell.setAttribute('data-c', String(c));
        cell.addEventListener('mouseenter', function (e) {
          var t = e.currentTarget;
          var R = Number(t.getAttribute('data-r')), C = Number(t.getAttribute('data-c'));
          read.textContent = R + '×' + C;
          ovQA(grid, '.ov-pick-cell').forEach(function (n) {
            n.classList.toggle('ov-pick-on', Number(n.getAttribute('data-r')) <= R && Number(n.getAttribute('data-c')) <= C);
          });
        });
        cell.addEventListener('click', function (e) {
          var t = e.currentTarget;
          var R = Number(t.getAttribute('data-r')), C = Number(t.getAttribute('data-c'));
          bar.parentNode.removeChild(bar);
          onPick(R, C);
        });
        grid.appendChild(cell);
      }
    }
    bar.appendChild(grid);
    bar.appendChild(read);
    var x = el('button', 'ov-bar-ins-btn ov-bar-ins-close', '×');
    x.type = 'button'; x.title = '取消';
    x.addEventListener('click', function () {
      if (bar.parentNode) bar.parentNode.removeChild(bar);
      ovNote(panel, kind, '已取消插入表格，没有插入任何东西');
    });
    bar.appendChild(x);
    var ws = ovQ(panel, '.dv-workspace, .xv-workspace, .pv-workspace, .pv-body');
    if (ws && ws.parentNode) ws.parentNode.insertBefore(bar, ws);
    return bar;
  }

  /** 插入完成后的一次收尾：Word 要重排并回算页码/页数，另两形只刷新读数。
   *  重排走 dvReflow（读的是屏上真实的块），所以用户改过的字与插过的东西都留得住。 */
  function ovDone(panel, kind, key, msg, tone) {
    if (kind === 'dv' && typeof dvStates !== 'undefined' && dvStates[key]) {
      var st = dvStates[key];
      dvReflow(st);
      dvSetZoom(st, st.zoom);
    }
    if (kind === 'pv' && typeof pvSyncThumb === 'function') pvSyncThumb(panel);
    ovNote(panel, kind, msg, tone);
    return true;
  }

  /** 造一张真表格：三形共用一套格子里的录字机制，类名各按本形的后端形状走。
   *  Word 的表是块级 .dv-tbl（重排会整块落页），PPT 是 .pv-tbl，Excel 直接往网格里加行。 */
  function ovMakeTable(kind, r, c) {
    var t = document.createElement('table');
    t.className = (kind === 'dv' ? 'dv-tbl ov-ins-tbl' : kind === 'pv' ? 'pv-tbl ov-ins-tbl' : 'xv-tbl ov-ins-tbl');
    t.setAttribute('contenteditable', 'false');
    var tb = document.createElement('tbody');
    for (var i = 0; i < r; i++) {
      var tr = document.createElement('tr');
      for (var j = 0; j < c; j++) {
        var td = document.createElement('td');
        if (kind !== 'dv' ) td.className = kind === 'pv' ? 'pv-td' : 'xv-cell';
        tb.appendChild(tr);
        tr.appendChild(td);
      }
    }
    t.appendChild(tb);
    return t;
  }

  /** 插入表格族：Word/PPT 先给尺寸盘，Excel 的「表格」是把选中区域套成表（那条在 16v）。 */
  function ovInsTable(panel, kind, key) {
    if (kind === 'xv') return xvAsTable(panel, kind, key);
    ovSizeBar(panel, kind, 6, 8, function (r, c) {
      ovPlace(panel, kind, key, ovMakeTable(kind, r, c), false);
      ovDone(panel, kind, key, '预览内插入 ' + r + '×' + c + ' 表格，可直接点格子录字（不写入文件）');
    });
    return true;
  }

  /** 插入图片族：先给内联条填地址，另给一枚「选文件」——浏览器读成 data URL 后真显示。
   *  两条都插的是真 img，不是一枚写着「图片占位」的芯片。 */
  function ovInsImage(panel, kind, key) {
    var bar = ovBar(panel, kind, '图片地址', [
      { label: '网址/路径', ph: 'https://… 或 data:image/…', aria: '图片地址' }
    ], function (v) { addImage(String(v[0] || '').trim()); });
    var pick = el('input', 'ov-bar-ins-file');
    pick.type = 'file';
    pick.setAttribute('accept', 'image/*');
    pick.setAttribute('aria-label', '选择图片文件');
    pick.addEventListener('change', function () {
      var f = pick.files && pick.files[0];
      if (!f || !window.FileReader) return;
      var fr = new FileReader();
      fr.onload = function () {
        if (pick.parentNode) pick.parentNode.removeChild(pick);
        addImage(String(fr.result));
      };
      fr.readAsDataURL(f);
    });
    var okBtn = ovQ(bar, '.ov-bar-ins-ok');
    if (okBtn && okBtn.parentNode) okBtn.parentNode.insertBefore(pick, okBtn);
    function addImage(src) {
      if (!src) { ovNote(panel, kind, '没有填地址，图片没有插入', true); return; }
      var img = document.createElement('img');
      img.className = 'ov-img ov-obj';
      img.setAttribute('data-ov-src', src);
      img.alt = '';
      img.addEventListener('click', function (e) { ovPickObj(panel, key, img, e); });
      if (kind === 'dv') {
        ovPlace(panel, kind, key, img, true);
      } else {
        var box = el('div', 'ov-float');
        box.appendChild(img);
        ovPlace(panel, kind, key, box, false);
      }
      img.addEventListener('load', function () {
        ovDone(panel, kind, key, '预览内已插入图片并显示（不写入文件）');
      });
      img.addEventListener('error', function () {
        img.className = 'ov-img ov-img-bad ov-obj';
        ovDone(panel, kind, key, '图片地址取不到，屏上给的是这一条提示（不写入文件）', true);
      });
      img.src = src;
    }
    return true;
  }

  /** 插入形状族：真画一枚 SVG 形状（矩形/椭圆/直线/箭头按参数），点上它能被排布那一族挑中。 */
  function ovInsShape(panel, kind, key, shape) {
    var w = 220, h = 120;
    var svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    svg.setAttribute('class', 'ov-shape ov-obj');
    svg.setAttribute('viewBox', '0 0 ' + w + ' ' + h);
    svg.setAttribute('width', String(w));
    svg.setAttribute('height', String(h));
    var at = {
      rect: function () { return mk('rect', { x: 2, y: 2, width: w - 4, height: h - 4, rx: 3 }); },
      oval: function () { return mk('ellipse', { cx: w / 2, cy: h / 2, rx: w / 2 - 3, ry: h / 2 - 3 }); },
      line: function () { return mk('line', { x1: 3, y1: h - 3, x2: w - 3, y2: 3 }); },
      arrow: function () { return mk('path', { d: 'M3 ' + (h / 2) + ' H' + (w - 26) + ' V' + (h / 2 - 12) +
        ' L' + (w - 3) + ' ' + (h / 2) + ' L' + (w - 26) + ' ' + (h / 2 + 12) + ' V' + (h / 2) }); },
      text: function () { return mk('path', { d: 'M6 6 H' + (w - 6) + ' V' + (h - 6) + ' H6 Z' }); }
    };
    function mk(tag, attrs) {
      var n = document.createElementNS('http://www.w3.org/2000/svg', tag);
      Object.keys(attrs).forEach(function (k) { n.setAttribute(k, String(attrs[k])); });
      return n;
    }
    var names = { rect: '矩形', oval: '椭圆', line: '直线', arrow: '箭头', text: '文本框' };
    var node = (at[shape] || at.rect)();
    node.setAttribute('class', 'ov-shape-node');
    svg.appendChild(node);
    svg.setAttribute('data-ov-shape', names[shape] || '矩形');
    svg.addEventListener('click', function (e) { ovPickObj(panel, key, svg, e); });
    var host = el('div', 'ov-float ov-shape-box');
    host.appendChild(svg);
    if (shape === 'text') {
      var tp = el('p', 'dv-p ov-shape-text', '');
      tp.setAttribute('data-ov-ph', '形状内的文字');
      host.appendChild(tp);
    }
    ovPlace(panel, kind, key, host, false);
    return ovDone(panel, kind, key, '预览内插入「' + (names[shape] || '矩形') + '」（不写入文件）');
  }

  /** 文本框：一个带边框、能直接录字的块——真文本框就是这个形状，不是［文本框占位］。 */
  function ovInsTextBox(panel, kind, key) {
    var box = el('div', 'ov-textbox ov-obj');
    var p = el('p', 'dv-p ov-textbox-doc', '');
    p.setAttribute('data-ov-ph', '请在此处键入文字');
    box.appendChild(p);
    box.addEventListener('click', function (e) { ovPickObj(panel, key, box, e); });
    ovPlace(panel, kind, key, box, false);
    ovActivateEditable(panel, key, p);
    return ovDone(panel, kind, key, '预览内插入文本框，可直接键入（不写入文件）');
  }

  /** 挑中一枚脱流对象：同一时刻只留一枚 .ov-sel，排布那一族（组合/置于顶层/位置/环绕）据此找主语。 */
  function ovPickObj(panel, key, node, e) {
    if (e) { e.stopPropagation(); e.preventDefault(); }
    var on = !node.classList.contains('ov-sel');
    ovQA(panel, OV_OBJ_SEL).forEach(function (n) { n.classList.remove('ov-sel'); });
    if (on) node.classList.add('ov-sel');
    ovState(key).obj = on ? node : null;
    return on;
  }

  /** 当前挑中的对象（排布族的主语）：DOM 上的 .ov-sel 才是真相，os.obj 只是它的一份缓存。 */
  function ovPickedObj(panel) {
    var n = ovQ(panel, OV_OBJ_SEL + '.ov-sel');
    return n || null;
  }

  /** 分页族（Word）：分页符真插一枚 break 块并重排；空白页给「断—空段—断」；封面页在文首
   *  插一页封面（标题＋副标题＋断页）。三件都不写文件，屏上那份 DOM 当场翻页。 */
  function ovPage(panel, key, what) {
    var os = ovState(key);
    var pg1 = ovQ(panel, '.dv-paper.dv-paged:not(.dv-msg) .dv-doc');
    var laneBody = ovQ(panel, '.dv-measure .dv-doc');
    var target = pg1 || laneBody;
    if (!target) return ovDone(panel, 'dv', key, '还没有正文，这一枚没有落点', true);
    if (what === 'cover') {
      var cover = el('div', 'dv-cover');
      cover.appendChild(el('h1', 'dv-cover-title', '请添加标题'));
      cover.appendChild(el('p', 'dv-cover-sub', '请添加副标题'));
      cover.appendChild(el('span', 'dv-page-break'));
      target.insertBefore(cover, target.firstChild);
      return ovDone(panel, 'dv', key, '预览内已在文首插入封面页（不写入文件）');
    }
    if (what === 'blank') {
      var wrap = document.createDocumentFragment();
      wrap.appendChild(el('span', 'dv-page-break'));
      wrap.appendChild(el('p', 'dv-p dv-blank', ''));
      wrap.appendChild(el('span', 'dv-page-break'));
      ovPlace(panel, 'dv', key, wrap, false);
      return ovDone(panel, 'dv', key, '预览内已插入一页空白页（不写入文件）');
    }
    ovPlace(panel, 'dv', key, el('span', 'dv-page-break'), false);
    os.focus = null;
    return ovDone(panel, 'dv', key, '预览内已插入分页符：后面的内容真的翻到下一页（不写入文件）');
  }

  /** 页眉 / 页脚 / 页码（Word）：开关落在 st 上，重排时每张纸都长出那两条带子；
   *  点「页眉」还会把插入点送进带子里那条可录字的段落——真 Word 的那一步就是这个。 */
  function ovHf(panel, key, what) {
    var st = (typeof dvStates !== 'undefined') ? dvStates[key] : null;
    if (!st) return ovDone(panel, 'dv', key, '页眉页脚只在 Word 预览里有落点', true);
    if (what === 'num') {
      st.pnOn = !st.pnOn;
      return ovDone(panel, 'dv', key, st.pnOn
        ? '预览内已插入页码：每张纸页脚报它真正的页序（不写入文件）' : '预览内已移除页码');
    }
    var on = what === 'head' ? (st.headOn = !st.headOn) : (st.footOn = !st.footOn);
    ovDone(panel, 'dv', key, on
      ? (what === 'head' ? '已进入页眉：纸面上方那条带子可直接录字（不写入文件）'
        : '已进入页脚：纸面下方那条带子可直接录字（不写入文件）')
      : (what === 'head' ? '已退出并收起页眉' : '已退出并收起页脚'));
    if (on) {
      var band = ovQ(panel, '.dv-paper.dv-paged:not(.dv-msg) ' + (what === 'head' ? '.dv-head' : '.dv-foot'));
      var p = band ? band.querySelector('.dv-hf') : null;
      if (p) ovActivateEditable(panel, key, p);
    }
    return true;
  }

  /** 记住页眉/页脚里录进去的字：重排会重建那两条带子，所以字要存在 st.hf，不能只存在节点上。
   *  同时把字当场铺到其余各张纸的同一条带子里——真 Word 的页眉是「一整篇共用的一条」
   *  （Same as Previous），只写 st.hf 的话要等下一次重排才铺开，用户在第一页打完字、
   *  第二页仍旧空白，看上去就成了「页眉只对一页生效」（2026-11-07 截图实测）。 */
  function ovHfRemember(panel, key, node) {
    var st = (typeof dvStates !== 'undefined') ? dvStates[key] : null;
    if (!st || !node || !st.hf) return;
    var cls = node.classList.contains('dv-head-para') ? 'dv-head-para'
      : (node.classList.contains('dv-foot-para') ? 'dv-foot-para' : '');
    if (!cls) return;
    st.hf[cls] = node.textContent || '';
    var txt = node.textContent || '';
    ovQA(panel, '.dv-paper.dv-paged:not(.dv-msg):not(.dv-measure) .' + cls).forEach(function (other) {
      if (other !== node) other.textContent = txt;
    });
  }

  /** 目录：按屏上真实标题现做一份带页码的目录，点一条就跳到那一处。
   *  页码是现算的（该标题落在哪张纸），不抄文件里那份旧域值——域值本来就可能陈旧。 */
  function ovToc(panel, key) {
    var pages = ovQA(panel, '.dv-paper.dv-paged:not(.dv-msg)');
    if (!pages.length) return ovDone(panel, 'dv', key, '还没有可编目的正文', true);
    var list = [];
    pages.forEach(function (pg, i) {
      ovQA(pg, '.dv-h').forEach(function (h) {
        list.push({ text: (h.textContent || '').trim().slice(0, 60), page: i + 1, node: h });
      });
    });
    if (!list.length) return ovDone(panel, 'dv', key, '这份文档没有标题样式，编不出目录', true);
    var toc = el('div', 'dv-toc');
    toc.appendChild(el('div', 'dv-toc-title', '目录'));
    list.slice(0, 60).forEach(function (it) {
      var row = el('div', 'dv-toc-row');
      row.appendChild(el('span', 'dv-toc-text', it.text));
      row.appendChild(el('span', 'dv-toc-dots'));
      row.appendChild(el('span', 'dv-toc-page', String(it.page)));
      row.addEventListener('click', function () {
        if (it.node && it.node.scrollIntoView) it.node.scrollIntoView({ block: 'start' });
      });
      toc.appendChild(row);
    });
    var first = ovQ(panel, '.dv-paper.dv-paged:not(.dv-msg) .dv-doc');
    if (first) first.insertBefore(toc, first.firstChild);
    else ovHost(panel, 'dv').appendChild(toc);
    return ovDone(panel, 'dv', key, '预览内已生成目录：' + Math.min(60, list.length) +
      ' 条，页码按现在的分页现算（点一条跳过去）');
  }

  /** 脚注 / 尾注 / 题注 / 添加文字：标记一律是在流的真节点（重排不会丢），
   *  注的文字存 st.notes 这张表，由 dvAnnotate 在每次重排后回画到页脚或文末。 */
  function ovRefNote(panel, key, what) {
    var st = (typeof dvStates !== 'undefined') ? dvStates[key] : null;
    if (!st) return ovDone(panel, 'dv', key, '这一族只在 Word 预览里有落点', true);
    if (!st.notes) st.notes = { fn: [], en: [] };
    if (what === 'caption') {
      var no = ovQA(panel, '.dv-caption').length + 1;
      var cap = el('p', 'dv-p dv-caption');
      cap.setAttribute('data-dv-cap', String(no));
      cap.appendChild(el('span', 'dv-cap-label', '图 ' + no + '　'));
      ovPlace(panel, 'dv', key, cap, false);
      ovActivateEditable(panel, key, cap);
      return ovDone(panel, 'dv', key, '预览内已加题注「图 ' + no + '」，可直接键入说明（不写入文件）');
    }
    if (what === 'addtext') {
      var p = el('p', 'dv-p dv-toc-extra', '');
      ovPlace(panel, 'dv', key, p, false);
      ovActivateEditable(panel, key, p);
      return ovDone(panel, 'dv', key, '预览内已加一行可录字的正文（不写入文件）');
    }
    var bucket = what === 'endnote' ? 'en' : 'fn';
    ovBar(panel, 'dv', what === 'endnote' ? '尾注内容' : '脚注内容',
      [{ label: '文字', ph: '注的内容', aria: '注的内容' }], function (v) {
        var txt = String(v[0] || '').trim();
        if (!txt) { ovNote(panel, 'dv', '没有填内容，这一条注没有插入', true); return; }
        var id = st.notes[bucket].length + 1;
        st.notes[bucket].push({ id: id, text: txt });
        var mark = el('sup', 'dv-fn-ref dv-fn-ref-' + bucket, String(id));
        mark.setAttribute('data-dv-fn', bucket + id);
        ovPlace(panel, 'dv', key, mark, true);
        ovDone(panel, 'dv', key, (what === 'endnote' ? '预览内已插入尾注 ' : '预览内已插入脚注 ') + id + '（不写入文件）');
      });
    return true;
  }

  /** 批注：选中那段文字真描底，右侧画一枚带文字的气泡。没有选区时不硬猜主语——
   *  回执里说清楚要先点哪儿，这比默默在文末加一枚空芯片诚实。 */
  function ovCommentBar(panel, kind, key) {
    var r = ovRange(panel, kind);
    if (!r || r.collapsed) {
      return ovDone(panel, kind, key, '请先在屏上选一段要批注的文字（批注要挂在具体的字上）', true);
    }
    ovBar(panel, kind, '新建批注', [{ label: '批注内容', ph: '写点什么', aria: '批注内容' }], function (v) {
      var txt = String(v[0] || '').trim();
      if (!txt) { ovNote(panel, kind, '没有填内容，批注没有插入', true); return; }
      var span = document.createElement('span');
      span.className = 'ov-cmt-anchor';
      span.setAttribute('data-ov-cmt', txt);
      try { span.appendChild(r.extractContents()); r.insertNode(span); }
      catch (e) { ovNote(panel, kind, '这一段跨了块，请在同一段里选字再批注', true); return; }
      // 走 ovDone 而不是 ovNote：气泡是 dvAnnotate 在每次重排后回画的，不重排的话
      // 「新建批注」这枚按下去只有一层描底、右侧那枚气泡要等下一次别的命令才出现。
      ovDone(panel, kind, key, '预览内已加一条批注：' + txt.slice(0, 20) + '（不写入文件）');
    });
    return true;
  }

  /** 每次重排后回画：脚注区、尾注区与批注气泡。位置全是现量的（锚点矩形减那张纸的矩形），
   *  抄一份常数就会在改边距或改页高那天错位。16l 的 dvReflow 末尾调这一句。 */
  function dvAnnotate(st) {
    if (!st || !st.panel) return;
    var panel = st.panel;
    ovQA(panel, '.dv-fn-area').forEach(function (n) { n.parentNode.removeChild(n); });
    ovQA(panel, '.ov-cmt-bubble').forEach(function (n) { n.parentNode.removeChild(n); });
    if (!st.notes) return;
    if (!st.notes.fn) st.notes.fn = [];
    if (!st.notes.en) st.notes.en = [];
    var pages = ovQA(panel, '.dv-paper.dv-paged:not(.dv-msg)');
    pages.forEach(function (pg) {
      var foot = el('div', 'dv-fn-area');
      ovQA(pg, '.dv-fn-ref-fn').forEach(function (m) {
        var rec = ovNoteRec(st.notes.fn, m.getAttribute('data-dv-fn'));
        if (rec) foot.appendChild(dvFnPara(rec));
      });
      if (foot.children.length) pg.appendChild(foot);
      var area = null;
      ovQA(pg, '.dv-fn-ref-en').forEach(function (m) {
        var rec = ovNoteRec(st.notes.en, m.getAttribute('data-dv-fn'));
        if (!rec) return;
        if (!area) { area = el('div', 'dv-en-area'); pg.appendChild(area); }
        area.appendChild(dvFnPara(rec));
      });
    });
    ovQA(panel, '.ov-cmt-anchor').forEach(function (a) {
      var pg = a.closest ? a.closest('.dv-paper') : null;
      if (!pg) return;
      var ar = a.getBoundingClientRect(), pr = pg.getBoundingClientRect();
      var b = el('div', 'ov-cmt-bubble');
      b.appendChild(el('div', 'ov-cmt-text', a.getAttribute('data-ov-cmt') || '批注'));
      b.style.top = Math.max(0, ar.top - pr.top) + 'px';
      b.style.right = '6px';
      pg.appendChild(b);
    });
  }

  /** 从 data-dv-fn（形如 fn3）里取回那条注的正文。 */
  function ovNoteRec(list, attr) {
    var id = Number(String(attr || '').replace(/[^0-9]/g, ''));
    return list.filter(function (x) { return x.id === id; })[0] || null;
  }

  /** 一条注的段落形状：序号上标 + 正文，页脚和文末两处共用同一种形状。 */
  function dvFnPara(rec) {
    var p = el('p', 'dv-p dv-fn');
    p.appendChild(el('sup', 'dv-fn-no', String(rec.id)));
    p.appendChild(document.createTextNode(' ' + rec.text));
    return p;
  }

  /** 从屏上那份真实网格读一组数出来做系列：第一列当类目、第二列当数值。
   *  读得出就用读出来的（Excel 建图的第一步就是选区），读不出再让用户填。 */
  function ovSheetSeries(panel) {
    var tbl = ovQ(panel, '.xv-stage .xv-sheet:not([hidden]) .xv-tbl, .xv-stage .ws-tbl');
    var rows = tbl ? ovQA(tbl, 'tbody tr') : [];
    var labels = [], values = [];
    rows.forEach(function (tr) {
      var td = ovQA(tr, 'td');
      if (td.length < 2) return;
      var v = ovNum(td[1].textContent);
      if (v === null) return;
      labels.push((td[0].textContent || '').trim().slice(0, 10));
      values.push(v);
    });
    return values.length >= 2 ? { labels: labels, values: values, from: 'sheet' } : null;
  }

  /** 图表族：柱形/折线/饼三种都画真 SVG（按填进来的数或选区里的数现算几何）。
   *  回执里报出用的是哪几个数，用户能一眼看出这张图不是画上去的样板。 */
  function ovChart(panel, kind, key, type) {
    var preset = (kind === 'xv') ? ovSheetSeries(panel) : null;
    if (preset) { draw(preset.labels.join('、'), preset.values.join(',')); return true; }
    ovBar(panel, kind, '图表数据', [
      { label: '类目', ph: '一月,二月,三月', value: '甲,乙,丙', aria: '图表类目' },
      { label: '数值', ph: '12,7,20', value: '12,7,20', aria: '图表数值' }
    ], function (v) { draw(String(v[0] || ''), String(v[1] || '')); });
    function draw(labRaw, valRaw) {
      var labels = String(labRaw || '').split(/[,，]/).map(function (s) { return s.trim(); }).filter(Boolean);
      var values = String(valRaw || '').split(/[,，]/).map(ovNum).filter(function (n) { return n !== null; });
      if (labels.length !== values.length || !values.length) {
        ovNote(panel, kind, '类目与数值要对齐（各 ' + labels.length + ' / ' + values.length + ' 个）', true);
        return;
      }
      var box = el('div', 'ov-chart ov-obj');
      box.setAttribute('data-ov-chart', type || 'bar');
      box.appendChild(ovChartSvg(type || 'bar', labels, values));
      var cap = el('div', 'ov-chart-cap',
        (kind === 'xv' && preset ? '选区里的 ' : '') + values.length + ' 个数据点：' + values.join('、'));
      box.appendChild(cap);
      box.addEventListener('click', function (e) { ovPickObj(panel, key, box, e); });
      ovPlace(panel, kind, key, box, false);
      ovDone(panel, kind, key, '预览内已画出' + ({ bar: '柱形图', line: '折线图', pie: '饼图' }[type || 'bar']) +
        '（' + values.join('、') + '，不写入文件）');
    }
    return true;
  }

  /** 画一张真 SVG 图：三种形状各自算几何，坐标轴按数据的实际最大值现定标。 */
  function ovChartSvg(type, labels, values) {
    var W = 320, H = 200, pad = 26, NS = 'http://www.w3.org/2000/svg';
    var svg = document.createElementNS(NS, 'svg');
    svg.setAttribute('class', 'ov-chart-svg');
    svg.setAttribute('viewBox', '0 0 ' + W + ' ' + H);
    svg.setAttribute('width', String(W)); svg.setAttribute('height', String(H));
    var max = Math.max.apply(null, values.map(Math.abs)) || 1;
    function mk(tag, attrs, text) {
      var n = document.createElementNS(NS, tag);
      Object.keys(attrs).forEach(function (k) { n.setAttribute(k, String(attrs[k])); });
      if (text !== undefined) n.textContent = text;
      return n;
    }
    var colors = ['#4472c4', '#ed7d31', '#a5a5a5', '#ffc000', '#5b9bd5', '#70ad47'];
    if (type === 'pie') {
      var total = values.reduce(function (a, b) { return a + Math.abs(b); }, 0) || 1, ang = -Math.PI / 2;
      var cx = W / 2, cy = H / 2, rad = Math.min(W, H) / 2 - 16;
      values.forEach(function (v, i) {
        a0 = ang;
        ang += Math.abs(v) / total * Math.PI * 2;
        var big = (ang - a0) > Math.PI ? 1 : 0;
        var d = 'M' + cx + ' ' + cy + ' L' + (cx + rad * Math.cos(a0)) + ' ' + (cy + rad * Math.sin(a0)) +
          ' A' + rad + ' ' + rad + ' 0 ' + big + ' 1 ' + (cx + rad * Math.cos(ang)) + ' ' + (cy + rad * Math.sin(ang)) + ' Z';
        svg.appendChild(mk('path', { d: d, fill: colors[i % colors.length], 'stroke-width': 0 }));
      });
      return svg;
    }
    svg.appendChild(mk('line', { x1: pad, y1: H - pad, x2: W - 6, y2: H - pad, class: 'ov-chart-axis' }));
    svg.appendChild(mk('line', { x1: pad, y1: 6, x2: pad, y2: H - pad, class: 'ov-chart-axis' }));
    var n = values.length, slot = (W - pad - 12) / n;
    var pts = values.map(function (v, i) {
      var x = pad + slot * i + slot / 2;
      var y = (H - pad) - Math.abs(v) / max * (H - pad - 20);
      return [x, y];
    });
    if (type === 'line') {
      svg.appendChild(mk('polyline', { points: pts.map(function (p) { return p.join(','); }).join(' '),
        fill: 'none', class: 'ov-chart-line' }));
      pts.forEach(function (p) { svg.appendChild(mk('circle', { cx: p[0], cy: p[1], r: 3 })); });
    } else {
      values.forEach(function (v, i) {
        svg.appendChild(mk('rect', { x: pts[i][0] - slot * 0.3, y: pts[i][1],
          width: slot * 0.6, height: (H - pad) - pts[i][1], fill: colors[i % colors.length] }));
        svg.appendChild(mk('text', { x: pts[i][0], y: H - pad + 12, class: 'ov-chart-lab' }, labels[i] || ''));
      });
    }
    return svg;
  }

  /** 链接：选区文字真套成一条 a（没有选区就用填的地址当文字），点击能真的跳过去。 */
  function ovInsLink(panel, kind, key) {
    var sel = ovSelectedText(panel, kind, key);
    ovBar(panel, kind, '插入链接', [
      { label: '文字', ph: '显示的文字', value: sel, aria: '链接文字' },
      { label: '地址', ph: 'https://…', aria: '链接地址' }
    ], function (v) {
      var text = String(v[0] || '').trim(), url = String(v[1] || '').trim();
      if (!url) { ovNote(panel, kind, '没有填地址，链接没有插入', true); return; }
      var a = el('a', 'ov-link ov-obj', text || url);
      a.href = /^(https?:|mailto:)/i.test(url) ? url : 'http://' + url;
      a.target = '_blank';
      a.rel = 'noopener noreferrer';
      var r = ovRange(panel, kind);
      if (r && !r.collapsed && (r.toString() || '') === text) {
        try { r.insertNode(a); } catch (e) { ovPlace(panel, kind, key, a, true); }
        window.getSelection().removeAllRanges();
      } else {
        ovPlace(panel, kind, key, a, true);
      }
      ovNote(panel, kind, '预览内已插入链接 ' + a.href.slice(0, 48) + '（不写入文件）');
    });
    return true;
  }

  /** 书签：在插入点落一个真锚（Word 的书签在成品视图里不显形，这跟分页符同一纪律），
   *  名字记进这一份面板的书签清单——「交叉引用」与导航窗格读的就是这张清单。 */
  function ovInsBookmark(panel, kind, key) {
    ovBar(panel, kind, '书签名', [{ label: '名称', ph: '例如 引言', aria: '书签名称' }], function (v) {
      var name = String(v[0] || '').trim();
      if (!name) { ovNote(panel, kind, '没有填名称，书签没有插入', true); return; }
      var os = ovState(key);
      if (!os.books) os.books = [];
      var anchor = el('span', 'dv-anchor');
      anchor.setAttribute('data-ov-book', name);
      ovPlace(panel, kind, key, anchor, true);
      os.books.push({ name: name, node: anchor });
      ovNote(panel, kind, '预览内已加书签「' + name + '」（交叉引用与导航窗格能用，不写入文件）');
    });
    return true;
  }

  /** 交叉引用：把屏上真的有的东西列出来（书签／脚注／题注），点一条就在那儿插一段引用文字。 */
  function ovCrossRef(panel, kind, key) {
    var os = ovState(key);
    var items = [];
    (os.books || []).forEach(function (b) { items.push({ text: '书签：' + b.name, node: b.node }); });
    ovQA(panel, '.dv-caption').forEach(function (c) {
      items.push({ text: '题注：' + (c.textContent || '').trim().slice(0, 24), node: c });
    });
    ovQA(panel, '.dv-fn-ref-fn').forEach(function (m) {
      items.push({ text: '脚注 ' + (m.textContent || ''), node: m });
    });
    if (!items.length) {
      return ovDone(panel, kind, key, '屏上还没有可引用的书签／题注／脚注——先插一条再来引用', true);
    }
    var bar = ovBar(panel, kind, '交叉引用', [{ label: '引用', ph: items.map(function (x) { return x.text; }).join('｜'),
      value: items[0].text, aria: '引用目标' }], function (v) {
      var picked = items.filter(function (x) { return x.text === String(v[0] || ''); })[0] || items[0];
      var ref = el('span', 'dv-xref ov-obj', picked.text);
      ref.addEventListener('click', function () {
        if (picked.node && picked.node.scrollIntoView) picked.node.scrollIntoView({ block: 'center' });
      });
      ovPlace(panel, kind, key, ref, true);
      ovNote(panel, kind, '预览内已插入对「' + picked.text + '」的引用（点它能跳过去，不写入文件）');
    });
    var dat = ovQ(bar, '.ov-bar-ins-input');
    if (dat) {
      dat.setAttribute('list', 'ov-xref-list-' + key);
      var dl = el('datalist', '');
      dl.id = 'ov-xref-list-' + key;
      items.forEach(function (x) { var o = el('option', '', x.text); dl.appendChild(o); });
      bar.appendChild(dl);
    }
    return true;
  }

  /** 图示（SmartArt）：真画一组流程框（按填进来的文字一格一个），不是［图示占位］。 */
  function ovDiagram(panel, kind, key) {
    ovBar(panel, kind, '图示文字', [
      { label: '各步骤', ph: '调研,设计,开发,上线', value: '输入,处理,输出', aria: '图示各步骤文字' }
    ], function (v) {
      var steps = String(v[0] || '').split(/[,，]/).map(function (s) { return s.trim(); }).filter(Boolean);
      if (!steps.length) { ovNote(panel, kind, '没有填步骤，图示没有插入', true); return; }
      var box = el('div', 'ov-diagram ov-obj');
      steps.forEach(function (s, i) {
        var cell = el('div', 'ov-diagram-cell', s);
        cell.setAttribute('data-ov-step', String(i));
        box.appendChild(cell);
        if (i < steps.length - 1) box.appendChild(el('span', 'ov-diagram-arrow', '→'));
      });
      box.addEventListener('click', function (e) { ovPickObj(panel, key, box, e); });
      ovPlace(panel, kind, key, box, false);
      ovDone(panel, kind, key, '预览内已画出 ' + steps.length + ' 步图示（不写入文件）');
    });
    return true;
  }

  /** 艺术字：真把字画成带渐变描边的艺术字（ WordArt 的形状），文字取自选区或用户填。 */
  function ovWordArt(panel, kind, key) {
    ovBar(panel, kind, '艺术字文字', [{ label: '文字', ph: '要艺术化的字',
      value: ovSelectedText(panel, kind, key), aria: '艺术字文字' }], function (v) {
      var txt = String(v[0] || '').trim();
      if (!txt) { ovNote(panel, kind, '没有填文字，艺术字没有插入', true); return; }
      var wa = el('div', 'ov-wordart ov-obj', txt);
      wa.setAttribute('data-ov-wordart', '1');
      wa.addEventListener('click', function (e) { ovPickObj(panel, key, wa, e); });
      ovPlace(panel, kind, key, wa, false);
      ovDone(panel, kind, key, '预览内已插入艺术字「' + txt.slice(0, 12) + '」（不写入文件）');
    });
    return true;
  }

  /** 屏幕截图／相册：浏览器有 getDisplayMedia 就真抓一帧贴上去（要用户授权），
   *  没有就退回填地址——两条路插的都是真 img，不再是芯片。 */
  function ovCapture(panel, kind, key, album) {
    if (album) return ovInsImage(panel, kind, key);
    if (!navigator.mediaDevices || !navigator.mediaDevices.getDisplayMedia) {
      ovNote(panel, kind, '这台浏览器的页面不给屏幕截图权限，改用图片地址插入（下面这条内联栏就是）');
      return ovInsImage(panel, kind, key);
    }
    // 授权条是浏览器弹的、要等人挑屏幕，点下去那一刻必须当场有回执——否则这一枚在屏上
    // 表现成「什么都没发生」（e2e 量的也正是这一毫秒的形状）。
    ovNote(panel, kind, '正在请求屏幕授权：在浏览器给出的选屏条里挑一块，那一帧会贴进正文（不写入文件）');
    navigator.mediaDevices.getDisplayMedia({ video: true }).then(function (stream) {
      var track = stream.getVideoTracks()[0];
      var video = document.createElement('video');
      video.srcObject = stream;
      video.play();
      video.addEventListener('loadedmetadata', function () {
        var cv = document.createElement('canvas');
        cv.width = video.videoWidth || 640; cv.height = video.videoHeight || 360;
        cv.getContext('2d').drawImage(video, 0, 0, cv.width, cv.height);
        var stop = stream.getVideoTracks()[0];
        if (stop && stop.stop) stop.stop();
        video.pause();
        add(cv.toDataURL('image/png'));
      });
    }, function () {
      ovNote(panel, kind, '屏幕截图被取消，改用图片地址插入（下面这条内联栏就是）');
      ovInsImage(panel, kind, key);
    });
    function add(src) {
      var img = document.createElement('img');
      img.className = 'ov-img ov-obj';
      img.setAttribute('data-ov-src', src);
      img.addEventListener('click', function (e) { ovPickObj(panel, key, img, e); });
      ovPlace(panel, kind, key, img, true);
      img.src = src;
      ovDone(panel, kind, key, '预览内已把屏幕画面贴进来了（不写入文件）');
    }
    return true;
  }

  /** 排布族：组合／取消组合／置于顶层／送到底层／居中／文字环绕。主语是屏上挑中的那枚对象。 */
  function ovArrange(panel, kind, key, op) {
    var picked = ovPickedObj(panel);
    if (!picked && (op === 'front' || op === 'back' || op === 'wrap' || op === 'center' || op === 'ungroup')) {
      return ovDone(panel, kind, key, '请先点一下要排布的图片／形状／文本框（挑中它才有一圈把手）', true);
    }
    if (op === 'group') {
      var all = ovQA(panel, OV_OBJ_SEL);
      if (all.length < 2) return ovDone(panel, kind, key, '至少要两枚对象才能组合（现在屏上 ' + all.length + ' 枚）', true);
      var g = el('div', 'ov-group ov-obj');
      g.setAttribute('data-ov-group', String(all.length) + ' 枚');
      var par = all[0].parentNode;
      par.insertBefore(g, all[0]);
      all.forEach(function (n) { n.classList.remove('ov-sel'); g.appendChild(n); });
      ovState(key).obj = g;
      g.addEventListener('click', function (e) { ovPickObj(panel, key, g, e); });
      return ovDone(panel, kind, key, '预览内已组合 ' + all.length + ' 枚对象（点整组能一起再拆开）');
    }
    if (op === 'ungroup') {
      var g2 = picked && picked.classList.contains('ov-group') ? picked : ovQ(panel, '.ov-group');
      if (!g2) return ovDone(panel, kind, key, '屏上没有组合', true);
      var kids = Array.prototype.slice.call(g2.children);
      var host = g2.parentNode;
      kids.forEach(function (n) { host.insertBefore(n, g2); });
      host.removeChild(g2);
      return ovDone(panel, kind, key, '预览内已取消组合：' + kids.length + ' 枚各自独立');
    }
    if (op === 'front' || op === 'back') {
      var z = (Number(picked.getAttribute('data-ov-z')) || 0) + (op === 'front' ? 1 : -1);
      picked.setAttribute('data-ov-z', String(z));
      picked.style.zIndex = String(Math.max(1, z));
      return ovDone(panel, kind, key, op === 'front' ? '预览内已置于顶层' : '预览内已 Send 到底层');
    }
    if (op === 'center') {
      picked.classList.add('ov-center');
      return ovDone(panel, kind, key, '预览内已水平居中这一枚');
    }
    var on = !picked.classList.contains('ov-wrap-on');
    ovQA(panel, OV_OBJ_SEL).forEach(function (n) { n.classList.remove('ov-wrap-on'); });
    if (on) picked.classList.add('ov-wrap-on');
    return ovDone(panel, kind, key, on ? '预览内已按「四周型环绕」排文字（对象浮到边上）'
      : '预览内已改回「嵌入型」：对象回到行内');
  }
