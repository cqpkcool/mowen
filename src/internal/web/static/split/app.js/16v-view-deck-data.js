  // ═══════════════════════════════════════════════════════════════
  // 16v-view-deck-data.js — 插入族的真执行器（下）：PPT 动画/切换、Excel 表格与透视表、
  //                        另两形的页眉页脚，以及 16u 需要的两枚跨形助手
  //
  // 用户 2026-11-06 点名「插入菜单下所有功能都不正常。只有标识符号」，页眉页脚同样「不对」。
  // 16u 管 Word 那一侧与三形共用的对象；这一片管 PPT/Excel 独有的那些枚——判据一样：
  // 每枚钮都改屏上那份 DOM，效果要能被 e2e 按 DOM 增量量到，而不只是状态栏换一句话。
  // 三条边界同 16u：① 只读预览，一律不写文件；② 录入走内联条，不弹窗；③ 主语现量（选区/焦点格/
  // 挑中的对象），量不到就在回执里说清要先点哪儿，绝不默默画一枚芯片。
  // ═══════════════════════════════════════════════════════════════

  /** 缩略图回抄：主台上改了东西（插图、动画、文字）之后，左栏那张小图要跟着变。
   *  抄的是 pvPaint 里同一份做法（cloneNode 进 .pv-thumb-paper），不是另造一套形状。 */
  function pvSyncThumb(panel) {
    var slides = ovQA(panel, '.pv-stage .pv-slide');
    var thumbs = ovQA(panel, '.pv-thumb');
    var cur = ovQ(panel, '.pv-stage .pv-slide.pv-current');
    if (!cur) return;
    var at = slides.indexOf(cur);
    var item = thumbs[at];
    if (!item) return;
    var paper = ovQ(item, '.pv-thumb-paper');
    if (!paper) return;
    paper.innerHTML = '';
    var c = cur.cloneNode(true);
    c.classList.remove('pv-current');
    paper.appendChild(c);
  }

  /** 整叠重抄表纸栏：「铺给每一张」那类改动（页脚）要用它。逐张借 pvSyncThumb 得先伪造
   *  pv-current，那是把状态当参数传来传去；不如按序号把每张的影子纸直接重抄一遍。 */
  function pvSyncAllThumbs(panel) {
    var slides = ovQA(panel, '.pv-stage .pv-slide');
    var thumbs = ovQA(panel, '.pv-thumb');
    slides.forEach(function (s, i) {
      var paper = thumbs[i] ? ovQ(thumbs[i], '.pv-thumb-paper') : null;
      if (!paper) return;
      paper.innerHTML = '';
      var c = s.cloneNode(true);
      c.classList.remove('pv-current');
      paper.appendChild(c);
    });
  }

  /** 动画的主语只认「当前那一张真幻灯片」：左侧表纸栏（.pv-thumb）里是这张的克隆
   *  （pvSyncThumb 逐节点抄一份），拿 [data-ov-anim] 全局去取会先取到那枚影子，
   *  效果选项/动画刷就改在了缩略图上——2026-11-07 e2e 实测「点了名字不换」就是这个。 */
  var PV_CUR = '.pv-stage .pv-slide.pv-current';

  /** 当前那张幻灯片上可当动画主语的块：后端画出的形状/占位符 + 预览里插进去的对象。 */
  function ovAnimTargets(panel) {
    var cur = ovQ(panel, PV_CUR);
    if (!cur) return [];
    return ovQA(cur, '.pv-shape, .pv-ph, .pv-text, .pv-para, ' + OV_OBJ_SEL);
  }

  /** 动画族（PPT）：样式/窗格/效果选项/计时/声音/持续时间/动画刷。
   *  每一枚都落在真 DOM 上——data-ov-anim 是动画名，CSS 那条 animation 才让字真的动起来；
   *  窗格里逐条列出「谁·什么动画·多久·有没有声音」，改哪一枚就重排那一行。 */
  function ovAnim(panel, kind, key, op) {
    if (kind !== 'pv') return ovDone(panel, kind, key, '动画只在演示文稿里有落点', true);
    var targets = ovAnimTargets(panel);
    if (!targets.length) return ovDone(panel, kind, key, '当前这张幻灯片上没有可加动画的块', true);
    var os = ovState(key);
    if (op === 'pane') {
      var open = !ovQ(panel, '.ov-anim-pane');
      if (!open) { var p0 = ovQ(panel, '.ov-anim-pane'); p0.parentNode.removeChild(p0); return ovDone(panel, kind, key, '已收起动画窗格'); }
      ovAnimPane(panel);
      return ovDone(panel, kind, key, '动画窗格已打开：列的是这张上真的带动画的块');
    }
    if (op === 'preview') {
      var run = ovQA(panel, '.pv-stage .pv-slide.pv-current [data-ov-anim]');
      if (!run.length) return ovDone(panel, kind, key, '这一张还没有动画可预览：先点「动画样式」', true);
      run.forEach(function (n) {
        n.classList.remove('ov-anim-run');
        void n.offsetWidth;                 // 重排一次，animation 才会从这一次点击重新起跑
        n.classList.add('ov-anim-run');
      });
      return ovDone(panel, kind, key, '预览动画：已重放这张上 ' + run.length + ' 条动画（不写入文件）');
    }
    if (op === 'brush') {
      var src = ovQ(panel, PV_CUR + ' [data-ov-anim]');
      if (!src) return ovDone(panel, kind, key, '请先给一处加动画，动画刷才有源可取', true);
      os.animBrush = src.getAttribute('data-ov-anim');
      targets.forEach(function (t) { if (!t.hasAttribute('data-ov-anim')) setAnim(t, os.animBrush); });
      pvSyncThumb(panel);
      return ovDone(panel, kind, key, '动画刷已把「' + os.animBrush + '」刷到这张其余的块');
    }
    if (op === 'sound') {
      var on = !panel.classList.contains('ov-anim-sound');
      panel.classList.toggle('ov-anim-sound', on);
      targets.forEach(function (t) { if (t.hasAttribute('data-ov-anim')) t.setAttribute('data-ov-anim-sound', on ? '1' : '0'); });
      ovAnimPaneRefresh(panel);
      return ovDone(panel, kind, key, on ? '动画已带声音（窗格里那一列报了它）' : '动画已静音');
    }
    if (op === 'timing' || op === 'duration') {
      var bar = ovBar(panel, kind, op === 'timing' ? '动画计时' : '动画持续时间',
        [{ label: '秒数', ph: '例如 1.5', value: String(os.animDur || 1), aria: '动画秒数' }], function (v) {
          var s = ovNum(v[0]);
          if (s === null || s <= 0) { ovNote(panel, kind, '那不是一个可用的秒数', true); return; }
          os.animDur = s;
          panel.style.setProperty('--ov-anim-dur', s + 's');
          ovAnimPaneRefresh(panel);
          ovNote(panel, kind, '预览内动画时长改为 ' + s + ' 秒（窗格与真播放都按它走，不写入文件）');
        });
      if (bar) { var f0 = ovQ(bar, '.ov-bar-ins-input'); if (f0) f0.focus(); }
      return true;
    }
    if (op === 'effect') {
      var cur2 = ovQ(panel, PV_CUR + ' [data-ov-anim]');
      if (!cur2) return ovDone(panel, kind, key, '这一张还没有动画，先点「动画样式」加一个', true);
      var seq = ['浮入', '淡入', '放大/缩小', '飞入', '旋转'];
      var at = seq.indexOf(cur2.getAttribute('data-ov-anim'));
      var nx = seq[(at + 1 + seq.length) % seq.length];
      setAnim(cur2, nx);
      ovAnimPaneRefresh(panel);
      pvSyncThumb(panel);
      return ovDone(panel, kind, key, '效果选项：已把这条动画换成「' + nx + '」');
    }
    // 默认就是「动画样式」那一枚：给这张上第一块（或挑中的那一块）加/换一种入场动画。
    var picked = ovPickedObj(panel);
    var t2 = picked && picked.closest ? (picked.closest('.pv-slide') ? picked : targets[0]) : targets[0];
    if (t2.hasAttribute('data-ov-anim') && t2.getAttribute('data-ov-anim') === '浮入') {
      t2.removeAttribute('data-ov-anim');
      t2.classList.remove('ov-anim-on');
      ovAnimPaneRefresh(panel);
      return ovDone(panel, kind, key, '已取消这一块的动画（再点一次重新加）');
    }
    setAnim(t2, '浮入');
    ovAnimPaneRefresh(panel);
    pvSyncThumb(panel);
    return ovDone(panel, kind, key, '预览内已给这一块加「浮入」入场动画：字真的会动（不写入文件）');
  }

  /** 落一枚动画：类名给 CSS 那条 animation，属性名给窗格与 e2e 现读。 */
  function setAnim(node, name) {
    node.setAttribute('data-ov-anim', name);
    node.classList.add('ov-anim-on');
    node.setAttribute('data-ov-anim-name', name);
  }

  /** 动画窗格：列的是屏上真的带 data-ov-anim 的那些块，一条一行，点一行滚到那一块。 */
  function ovAnimPane(panel) {
    var old = ovQ(panel, '.ov-anim-pane');
    if (old) old.parentNode.removeChild(old);
    var box = el('div', 'ov-anim-pane');
    box.appendChild(el('div', 'ov-anim-pane-title', '动画窗格'));
    box.appendChild(listRows(panel));
    var stage = ovQ(panel, '.pv-body, .pv-workspace');
    (stage || ovQ(panel, '.pv-stage')).parentNode.insertBefore(box, stage || ovQ(panel, '.pv-stage'));
  }

  /** 窗格里的行：重画时保留窗格外壳，只换这一部分，避免打开状态被自己关掉。 */
  function listRows(panel) {
    var wrap = el('div', 'ov-anim-rows');
    var rows = ovQA(panel, '.pv-stage .pv-slide.pv-current [data-ov-anim]');
    if (!rows.length) { wrap.appendChild(el('div', 'ov-anim-row', '（这张还没有动画：点「动画样式」加一条）')); return wrap; }
    var sound = panel.classList.contains('ov-anim-sound');
    rows.forEach(function (n, i) {
      var r = el('div', 'ov-anim-row');
      r.setAttribute('data-ov-anim-row', String(i + 1));
      r.appendChild(el('span', 'ov-anim-row-no', String(i + 1)));
      r.appendChild(el('span', 'ov-anim-row-name', n.getAttribute('data-ov-anim') || ''));
      r.appendChild(el('span', 'ov-anim-row-what', (n.className || '').split(' ')[0] || n.tagName.toLowerCase()));
      r.appendChild(el('span', 'ov-anim-row-sound', sound ? '🔊 有声音' : '静音'));
      r.addEventListener('click', function () { if (n.scrollIntoView) n.scrollIntoView({ block: 'center' }); });
      wrap.appendChild(r);
    });
    return wrap;
  }

  /** 窗格刷新：开着就重画行，没开就不动（加动画不该擅自弹出一格窗）。 */
  function ovAnimPaneRefresh(panel) {
    var pane = ovQ(panel, '.ov-anim-pane');
    if (!pane) return;
    var old = ovQ(pane, '.ov-anim-rows');
    var rows = listRows(panel);
    if (old) old.parentNode.replaceChild(rows, old); else pane.appendChild(rows);
  }

  /** 切换族（PPT）：淡出/擦除/无 真的给 deck 上一层 CSS 过渡，翻到这一张时当场生效；
   *  全部应用＝把这层的类当成整份演示文稿的默认（预览内，屏上每张都吃到）。 */
  function ovTrans(panel, kind, key, name) {
    if (kind !== 'pv') return ovDone(panel, kind, key, '切换效果只在演示文稿里有落点', true);
    var holder = ovQ(panel, '.pv-deck-holder');
    if (!holder) return ovDone(panel, kind, key, '当前没有可切换的幻灯片', true);
    var list = ['ov-trans-fade', 'ov-trans-wipe', 'ov-trans-none'];
    if (name === 'all') {
      var had = holder.getAttribute('data-ov-trans') || 'ov-trans-none';
      list.forEach(function (c) { panel.classList.remove(c); });
      panel.classList.add(had);
      return ovDone(panel, kind, key, '全部应用：这一张的切换已按给整叠（← → 翻页看得见）');
    }
    var cls = name === '无' ? 'ov-trans-none' : (name === '擦除' ? 'ov-trans-wipe' : 'ov-trans-fade');
    var cur = !panel.classList.contains(cls);
    list.forEach(function (c) { panel.classList.remove(c); });
    if (cur) {
      panel.classList.add(cls);
      holder.setAttribute('data-ov-trans', cls);
      var slide = ovQ(panel, '.pv-stage .pv-slide.pv-current');
      if (slide) {
        slide.classList.remove('ov-trans-run');
        void slide.offsetWidth;            // 强制重排：同一次点击里让 animation 重新起跑
        slide.classList.add('ov-trans-run');
      }
    } else {
      holder.removeAttribute('data-ov-trans');
    }
    return ovDone(panel, kind, key, cur
      ? '预览内已把切换设为「' + name + '」：这一张现在真的在演（不写入文件）'
      : '预览内已关掉切换效果');
  }

  /** Excel 的「表格」：把焦点格所在的那一片连续数据套成真表格样式（表头带色 + 边框 + 汇总行）。
   *  量的就是屏上那张网格的真实行列范围，不是凭空造一张 3×3。 */
  function xvAsTable(panel, kind, key) {
    var c = ovCell(panel, key);
    var tbl = c && c.closest ? c.closest('table') : ovQ(panel, '.xv-stage .xv-tbl, .ws-tbl');
    if (!tbl) return ovDone(panel, kind, key, '当前没有可用的工作表网格', true);
    if (tbl.classList.contains('ov-xv-table')) {
      tbl.classList.remove('ov-xv-table');
      var b = ovQ(panel, '.ov-xv-table-band');
      if (b) b.parentNode.removeChild(b);
      return ovDone(panel, kind, key, '预览内已取消表格格式（不写入文件）');
    }
    var rows = ovQA(tbl, 'tr');
    if (rows.length < 2) return ovDone(panel, kind, key, '这片数据不足两行，套不出表格', true);
    tbl.classList.add('ov-xv-table');
    var band = el('div', 'ov-xv-table-band', '表格：' + rows.length + ' 行 × ' +
      ovQA(rows[rows.length - 1], 'td').length + ' 列（预览内套格式，不写入文件）');
    tbl.parentNode.insertBefore(band, tbl);
    return ovDone(panel, kind, key, '预览内已把这块区域套成真表格：首行为表头，带边框与表头底色');
  }

  /** 数据透视表：把当前表里「第一列=类目、第二列=数值」现聚合成一张真透视表。
   *  数字是从屏上那份网格读的（Excel 建透视表的第一步就是选数据），不是样板值。 */
  function ovPivot(panel, kind, key) {
    var tbl = ovQ(panel, '.xv-stage .xv-sheet:not([hidden]) .xv-tbl, .xv-stage .ws-tbl, .xv-tbl, .ws-tbl');
    var rows = tbl ? ovQA(tbl, 'tbody tr') : [];
    var map = {}, order = [];
    rows.forEach(function (tr) {
      var td = ovQA(tr, 'td');
      if (td.length < 2) return;
      var lab = (td[0].textContent || '').trim();
      var v = ovNum(td[1].textContent);
      if (!lab || v === null) return;
      if (!map[lab]) { map[lab] = { sum: 0, n: 0 }; order.push(lab); }
      map[lab].sum += v; map[lab].n += 1;
    });
    if (order.length < 2) {
      return ovDone(panel, kind, key, '这份表里聚不出透视表：第一列要有类目、第二列要有数值（现在只认出 ' + order.length + ' 组）', true);
    }
    var box = el('div', 'ov-pivot ov-obj');
    box.setAttribute('data-ov-pivot', String(order.length));
    box.appendChild(el('div', 'ov-pivot-title', '数据透视表（按' + (ovQA(tbl, 'thead th')[0] ? (ovQA(tbl, 'thead th')[0].textContent || '').trim() : '第一列') + '汇总）'));
    var t = document.createElement('table');
    t.className = 'ov-pivot-tbl';
    var head = document.createElement('tr');
    ['行标签', '求和项', '计数'].forEach(function (h) {
      var th = document.createElement('th'); th.textContent = h; head.appendChild(th);
    });
    t.appendChild(head);
    var total = 0, cnt = 0;
    order.forEach(function (lab) {
      var tr = document.createElement('tr');
      var a = document.createElement('td'); a.textContent = lab;
      var b = document.createElement('td'); b.textContent = String(Math.round(map[lab].sum * 100) / 100);
      var d = document.createElement('td'); d.textContent = String(map[lab].n);
      tr.appendChild(a); tr.appendChild(b); tr.appendChild(d);
      t.appendChild(tr);
      total += map[lab].sum; cnt += map[lab].n;
    });
    var tr2 = document.createElement('tr');
    tr2.className = 'ov-pivot-total';
    [['总计', 1], [String(Math.round(total * 100) / 100), 0], [String(cnt), 0]].forEach(function (x) {
      var td2 = document.createElement('td'); td2.textContent = x[0]; tr2.appendChild(td2);
    });
    t.appendChild(tr2);
    box.appendChild(t);
    box.addEventListener('click', function (e) { ovPickObj(panel, key, box, e); });
    ovPlace(panel, kind, key, box, false);
    return ovDone(panel, kind, key, '预览内已按第一列聚合出 ' + order.length + ' 组透视（合计 ' +
      (Math.round(total * 100) / 100) + '，不写入文件）');
  }

  /** 另两形的「页眉和页脚」：Word 走 16u 的纸面带子；Excel 在当前表上方/下方加可录字的打印带，
   *  PPT 在当前那张幻灯片底部加一条页脚（含日期与张号，张号是这张真序号）。 */
  function ovSheetHf(panel, kind, key, what) {
    if (kind === 'pv') {
      var slides = ovQA(panel, '.pv-stage .pv-slide');
      if (!slides.length) return ovDone(panel, kind, key, '当前没有可加页脚的幻灯片', true);
      // 开关落在面板状态上，不落在「当前这张有没有带子」上：真 PowerPoint 的那一枚是
      // 应用到整叠的（每一张都长出一条页脚），逐张判存在会在翻过一张后再点时又加一遍
      // （2026-11-07 e2e 实测：再点一次不是收回，而是又多出一条）。
      var os = ovState(key);
      var on = !os.slideHfOn;
      os.slideHfOn = on;
      ovQA(panel, '.ov-slide-hf').forEach(function (n) { n.parentNode.removeChild(n); });
      if (on) {
        slides.forEach(function (s) {
          var band = el('div', 'ov-slide-hf');
          band.appendChild(el('span', 'ov-slide-hf-left', ''));
          band.appendChild(el('span', 'ov-slide-hf-date', dateStamp()));
          band.appendChild(el('span', 'ov-slide-hf-no', String(slides.indexOf(s) + 1)));
          s.appendChild(band);
        });
      }
      // 表纸栏那些影子纸是逐张克隆出来的，整叠都变了就整叠重抄一遍，不然缩略图停在旧形状。
      pvSyncAllThumbs(panel);
      return ovDone(panel, kind, key, on ? '预览内已给整叠每张加页脚：日期与那张的真张号（不写入文件）'
        : '预览内已移除整叠的页脚');
    }
    var sec = ovQ(panel, '.xv-stage ' + XV_SECTION_SEL + ':not([hidden])');
    if (!sec) return ovDone(panel, kind, key, '当前没有可加页眉页脚的工作表', true);
    var sel = what === 'head' ? '.ov-sheet-hf-head' : '.ov-sheet-hf-foot';
    var old = ovQ(sec, sel);
    if (old) { old.parentNode.removeChild(old); return ovDone(panel, kind, key, '预览内已移除这一条打印带'); }
    var bar = el('div', 'ov-sheet-hf ' + sel.slice(1));
    var p = el('p', 'xv-cell ov-sheet-hf-doc');
    p.setAttribute('data-ov-ph', what === 'head' ? '页眉内容' : '页脚内容');
    p.textContent = what === 'head' ? '' : ('第 ' + ((xvCurIndex && xvCurIndex(panel)) || 1) + ' 张');
    bar.appendChild(el('span', 'ov-sheet-hf-tag', what === 'head' ? '页眉' : '页脚'));
    bar.appendChild(p);
    if (what === 'head') sec.insertBefore(bar, sec.firstChild); else sec.appendChild(bar);
    ovActivateEditable(panel, key, p);
    return ovDone(panel, kind, key, '预览内已在工作表上加了' + (what === 'head' ? '页眉' : '页脚') +
      '带，可直接键入（不写入文件）');
  }

  /** 当天日期：页脚里那一条用的是浏览器现量，不抄常数。 */
  function dateStamp() {
    var d = new Date();
    var z = function (n) { return (n < 10 ? '0' : '') + n; };
    return d.getFullYear() + '-' + z(d.getMonth() + 1) + '-' + z(d.getDate());
  }

  /** 当前是第几张表（页脚那条要报它）：从底部表签的选中态现读。 */
  function xvCurIndex(panel) {
    var tabs = ovQA(panel, '.xv-sheet-tab');
    for (var i = 0; i < tabs.length; i++) {
      if (tabs[i].classList.contains('active')) return Number(tabs[i].getAttribute('data-xv-sheet-go')) || i + 1;
    }
    return 1;
  }

  /** 形状选择条：Word/Excel/PPT 的「形状」不是一个形状，是一盘。给内联的一盘真按钮，
   *  点哪枚就画那枚（不是把五种压成默认矩形）。 */
  function ovShapeBar(panel, kind, key) {
    var old = ovQ(panel, '.ov-bar-ins');
    if (old) old.parentNode.removeChild(old);
    var bar = el('div', 'ov-bar-ins ov-bar-shapes');
    bar.appendChild(el('span', 'ov-bar-ins-title', '形状'));
    [['rect', '矩形'], ['oval', '椭圆'], ['line', '直线'], ['arrow', '箭头'], ['text', '文本框']].forEach(function (x) {
      var b = el('button', 'ov-bar-shape-btn', x[1]);
      b.type = 'button';
      b.setAttribute('data-ov-shape-pick', x[0]);
      b.addEventListener('click', function () {
        if (bar.parentNode) bar.parentNode.removeChild(bar);
        ovInsShape(panel, kind, key, x[0]);
      });
      bar.appendChild(b);
    });
    var close = el('button', 'ov-bar-ins-btn ov-bar-ins-close', '×');
    close.type = 'button'; close.title = '取消';
    close.addEventListener('click', function () {
      if (bar.parentNode) bar.parentNode.removeChild(bar);
      ovNote(panel, kind, '已取消插入形状，没有插入任何东西');
    });
    bar.appendChild(close);
    var ws = ovQ(panel, '.dv-workspace, .xv-workspace, .pv-workspace, .pv-body');
    if (ws && ws.parentNode) ws.parentNode.insertBefore(bar, ws);
    return bar;
  }

  /** 删除批注：把屏上真挂着的批注描底解开（文字留在原位），气泡随重排消失。
   *  「只报一句已删除」而不改 DOM 就是假旋钮，所以回执里报的是真的收掉了几条。 */
  function ovCmtDel(panel, kind, key) {
    var anchors = ovQA(panel, '.ov-cmt-anchor');
    if (!anchors.length) return ovDone(panel, kind, key, '屏上没有批注可删', true);
    anchors.forEach(function (a) {
      var par = a.parentNode;
      if (!par) return;
      while (a.firstChild) par.insertBefore(a.firstChild, a);
      par.removeChild(a);
      par.normalize();
    });
    return ovDone(panel, kind, key, '预览内已删除 ' + anchors.length + ' 条批注（文字留在原位，不写入文件）');
  }
