  // ==================================================== ribbon 的控件工厂（按钮 / 下拉 / 分组）
  //
  // 这一片只管「一枚控件长什么样、怎么造出来」，不管「这一条工具栏要哪些控件、
  // 点下去发什么字段」——后者住在 08f-doc-edit.js。分成两片的理由不是观感：
  // 08f 已经装着五段按钮表 + 选区/落盘那两条链，再加工厂就顶到单文件千行围栏（见
  // repo_size_fence_test.go），而从中间切一条链会把「选区怎么收」那一段注释拦腰截断。
  // 控件工厂是这一族里唯一可以按名字整块搬走的部分——它读不到任何文档状态，
  // 只认调用方递进来的那张表。
  //
  // 一条约定实现在这里，所以下游不必各写一遍：**文档内容只走 textContent**。
  // 样式名、字体名、正文全是文件里的字符串，从后端一路递到下拉的 option 上；
  // 而 svg 是代码常量（FMT_ICONS 那张表），两者在同一个函数里赋值时必须分开走，
  // 否则「一份标题里带 <img onerror> 的文档」就能在预览页里执行脚本。

  /** 功能区那几枚图标：一律线性 SVG，走 .ui-ico 那一档尺寸。
   *
   *  为什么对齐/缩进/撤销用图而 B I U 用字母：Word 自己就是这个分工——加粗斜体下划线的
   *  图标就是那个字母（认字比认图形快），而对齐四枚画成字母就没有可读的形状了。
   *  禁 emoji（任务行图标那一批已整族换成 SVG，同一口径）。 */
  var FMT_ICONS = {
    undo: '<svg class="ui-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M9 14 4 9l5-5"/><path d="M4 9h10.5a5.5 5.5 0 0 1 0 11H11"/></svg>',
    redo: '<svg class="ui-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m15 14 5-5-5-5"/><path d="M20 9H9.5a5.5 5.5 0 0 0 0 11H13"/></svg>',
    'al-left': '<svg class="ui-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M3 6h18M3 12h10M3 18h14"/></svg>',
    'al-center': '<svg class="ui-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M3 6h18M7 12h10M5 18h14"/></svg>',
    'al-right': '<svg class="ui-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M3 6h18M11 12h10M7 18h14"/></svg>',
    'al-both': '<svg class="ui-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round"><path d="M3 6h18M3 12h18M3 18h18"/></svg>',
    in: '<svg class="ui-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="m3 8 4 4-4 4"/><path d="M11 8h10M11 12h10M11 16h10"/></svg>',
    out: '<svg class="ui-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M7 8 3 12l4 4"/><path d="M11 8h10M11 12h10M11 16h10"/></svg>',
    // 字号增减：一枚 A 加一道上下箭头（原型上那两枚就是这个形状）。
    up: '<svg class="ui-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3 17 7.5 6 12 17M4.6 13.2h5.8"/><path d="M19 16V7M16.4 9.6 19 7l2.6 2.6"/></svg>',
    down: '<svg class="ui-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M3 15 7.5 4 12 15M4.6 11h5.8"/><path d="M19 6v9M16.4 12.4 19 15l2.6-2.6"/></svg>',
    find: '<svg class="ui-ico" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><circle cx="11" cy="11" r="7"/><path d="m20 20-4.3-4.3"/></svg>'
  };

  /** 一枚按钮。toggleOf 非空＝它是有按下态的开关（读 FmtState.caretPara 决定亮不亮）。 */
  function fmFmtButton(o) {
    var b = document.createElement('button');
    b.type = 'button';
    b.className = 'fm-fmt-btn' + (o.css ? ' fm-fmt-' + o.css : '');
    // svg 与 label 二选一：图标是代码里的常量（FMT_ICONS 那一张表），不是文档内容，
    // 所以这里走 innerHTML 没有注入面；文档内容（样式名、正文）一律只走 textContent。
    if (o.svg) b.innerHTML = o.svg; else b.textContent = o.label;
    b.title = o.title || '';
    b.setAttribute('data-fmt-key', o.key);
    b.addEventListener('mousedown', function (e) { e.preventDefault(); }); // 别把预览里的选区抢走
    b.addEventListener('click', function () { o.onclick(); });
    return b;
  }

  /** 一组控件。name 是那一组的名字带（Word 功能区每段下面那一条灰字），只在**办公窗**里显形：
   *  文件弹窗那一条工具栏按用户裁定一字不改外观，所以这个名字带在弹窗里由 21 片整条藏掉
   *  （`.fm-fmt-gname{display:none}`），29 片再在 `#ofRibbon` 里放出来。
   *  控件不再直接挂在组上，而是裹进一枚 `.fm-fmt-gbody`：组本身在 `#ofTabCtl` 那一格要竖排
   *  （控件带在上、名字带落到组底，与 Word 的 RibbonGroup 同形），若控件仍是组的直接子节点，
   *  竖排会把每一枚各占一行（功能区从 88px 被顶到 300px 上下）；有了这一层，
   *  「组怎么排」与「组里那一排怎么排」分家，弹窗与开始工具栏那两路吃到的是同一份横排基态。
   *  灰字说明（.of-ctl-hint）不进控件带：它挨在按钮右边会把一组撑成两列宽（xlsx／pptx 那一屏
   *  「还是乱」的来源就是这一条），而组本身在 #ofTabCtl 里是竖排，所以把它提到组的直接下一层，
   *  天然落在本组控件的**下面一行**、与本组同宽。弹窗那一路没有这种节点，提到哪一层都不影响它。 */
  function fmFmtGroup(children, name) {
    var g = document.createElement('div');
    g.className = 'fm-fmt-group';
    var body = document.createElement('div');
    body.className = 'fm-fmt-gbody';
    var notes = [];
    children.forEach(function (c) {
      if (c && c.classList && c.classList.contains('of-ctl-hint')) notes.push(c);
      else body.appendChild(c);
    });
    g.appendChild(body);
    notes.forEach(function (n) { g.appendChild(n); });
    if (name) {
      var cap = document.createElement('span');
      cap.className = 'fm-fmt-gname';
      cap.textContent = name; // 名字是代码里的常量表，不是文件内容；即便将来递进文件里的字，也只走 textContent
      g.appendChild(cap);
    }
    return g;
  }

  /** 一枚下拉：占位项 + 若干固定项，选中即发一个固定补丁。
   *
   *  五枚下拉同一形状，所以做成一张说明表。分开写五遍的代价不是行数，是那条约定：
   *  **占位项的值必须为空串**（`sel.value = ''` 立刻弹回去，下拉是「动作」而不是
   *  「当前值」的显示）。漏写一处，那个下拉就会把占位项的标题当成一次真改动发出去——
   *  症状是点开又关掉、文件却变了。 */
  function fmFmtSelect(o) {
    var sel = document.createElement('select');
    sel.className = 'fm-fmt-select' + (o.cls ? ' ' + o.cls : '');
    sel.title = o.title || '';
    // 配置挂在节点上而不是只留在闭包里：清单能后到（fmFmtSyncStyles）、当前值每次换段都要回填
    // （fmFmtEchoSelect），两处都得从这枚 sel 摸回它自己的 items 与占位词。
    sel._fmFmt = { items: o.items, ph: o.placeholder || '', pick: o.pick, match: o.match, phEl: null };
    fmFmtFillSelect(sel);
    sel.addEventListener('change', function () {
      var v = sel.value;
      sel.value = '';
      if (!v) return;
      var cfg = sel._fmFmt;
      var it = cfg.items.filter(function (x) { return String(x.value) === v; })[0];
      if (it) cfg.pick(it);
    });
    return sel;
  }

  /** 重造一枚下拉的选项（段落样式清单比工具栏晚到，见 08f 的 fmFmtSyncStyles）。
   *  占位项的 value 恒为空串这一条就实现在这一处——它原来是散在五段重复代码里的约定。 */
  function fmFmtFillSelect(sel) {
    var cfg = sel._fmFmt;
    if (!cfg) return;
    sel.innerHTML = '';
    var ph = document.createElement('option');
    ph.value = '';
    ph.textContent = cfg.ph;
    cfg.phEl = ph;
    sel.appendChild(ph);
    cfg.items.forEach(function (it) {
      var opt = document.createElement('option');
      opt.value = it.value;
      // 样式名、字体名都是从文件里来的字符串，只走 textContent。
      opt.textContent = it.label;
      sel.appendChild(opt);
    });
    sel.value = '';
  }

  /** 把一枚下拉显示的那一行换成「当前段的这个值」（Word 的字体框就是这个行为）。
   *
   *  匹配不到就退回占位词：宁可显示空着的「字号」，也不替用户编一个他没设过的档。
   *  只改占位项的 textContent，不改它的 value——value 必须留在空串上，否则下一次 change
   *  会把「当前值」当成一次新改动再发一遍（症状：点开下拉什么也没选，文件却变了）。
   *  字体那一枚靠 match：文件里写的是字体栈（"宋体","SimSun"），与选项的中文名不是等值。 */
  function fmFmtEchoSelect(bar, cls, cur) {
    var sel = bar.querySelector('.' + cls);
    if (!sel || !sel._fmFmt || !sel._fmFmt.phEl) return;
    var cfg = sel._fmFmt;
    var it = null;
    if (cur) {
      for (var i = 0; i < cfg.items.length; i++) {
        var x = cfg.items[i];
        if (String(x.value) === cur || (cfg.match && cfg.match(x.value, cur))) { it = x; break; }
      }
    }
    cfg.phEl.textContent = it ? it.label : cfg.ph;
  }
