  // ==================================================== 版式预览的导航外框（名单栏 / 状态栏 / 缩放 / 查找）
  //
  // 为什么要有这一族：版式格原先只有「一张能滚的长纸」。一份几十页的文档在里面只能靠滚，
  // 想跳到「三、配置管理」得自己估摸滚到哪儿；滚到第几页、这份文档多少字、看得清看不清，
  // 一个数都没有。这一格补齐 Word 那圈「纸外面的东西」：
  //   · 左栏名单：docx 是大纲，xlsx 是工作表，pptx 是幻灯片——三族同一个壳、同一条滚动跟随。
  //   · 底部状态栏：第 N 个 / 共 M 个 ＋ 正文全文字数。
  //   · 右下缩放：50%…200%。
  //   · 工具栏右端的查找：在纸面上标出每一处命中并逐条跳（不落盘，见下面「查找」那一节）。
  //
  // 三条口径（都是「不做会错、错了还看不出来」的那几条）：
  //
  //   ① 名单**不另开一条读文件的通路**：docx 只从已经画好的纸面上捡（data-outline + data-anchor），
  //      xlsx/pptx 用的是后端随版式响应一起发下的那份清单（d.sheets / d.slides）。
  //      再发一次请求问「有哪些标题」就是第二把尺子，而两把尺子分叉时，大纲里会列出
  //      纸面上根本没有的标题，点下去什么也不发生。
  //
  //   ② 滚动位置一律用 getBoundingClientRect（视觉坐标）算，不碰 offsetTop。
  //      缩放（zoom）之后 offsetTop 与眼睛看到的位置不同刻度，用错刻度的症状是
  //      「滚到第 5 页、状态栏说第 3 页」——状态栏一旦不可信，用户就会去数纸。
  //
  //   ③ 缩放**只改一个自定义属性**（--doc-zoom 挂在 纸面那一格（ds('paper')） 上，由 .fm-doc-pages 消费），
  //      不动 DOM 结构、不重排：页是先排好再交给它缩放的。于是「放大到 150% 会把第 3 页切成两页」
  //      这种事在结构上不可能发生——翻页判据读的仍是 100% 时量出来的那批数。
  //
  // 三族共用这一族，只差「第几个」的口径：那几样（选择子、量词、栏目标题）由 08e 那张渲染器表
  // 递进来（fmNavMountKind），这一层不再抄一遍扩展名清单，也不存一份 docx 缺省——
  // 抄了或存了，表里改一个字这里就成了一句假话。
  //
  // 与 08f（编辑工具栏）的分工：那片管「改内容」（只有 docx 有写侧），这片管「看位置」。
  // docx 两边都要跟着纸面重画，所以挂在 fillDocPaper 那一跳上（08e 末尾调 fmNavBuild / fmFmtLoadReadout）；
  // xlsx/pptx 的名单在响应到达时就已定（不靠浏览器排版），走 fmNavSetList。

  // 缩放档位。10% 步长太密（滚一次跨几档反而不好停），取 Word 那几档常用的。
  var FM_ZOOM_STEPS = [0.5, 0.75, 1, 1.25, 1.5, 2];

  var FmNavState = {
    // items: [{anchor, level, text, el}]，按文档顺序。el 指向纸面上那一段/那一张；
    // 文件里存在、这一版没画上纸的那些行是 null（点下去不动，见 fmNavGoto 那条判据）。
    items: [],
    // 当前高亮的那条（anchor）
    active: null,
    // 事件只挂一次（纸面、缩放按钮、大纲头都不随渲染重建）
    bound: false,
    // 大纲栏是否收起（只留一条竖边）
    collapsed: false,
    zoom: 1,
    // 当前读者的「第几个」口径：{title,sel,unit,loading,empty[,num]}，由 08e 那张渲染器表递进来（fmNavMountKind）。
    // 这一族**不存一份缺省**：存了就有了第二个出处，而表里 docx 那一行改一个字，这里就是一条假话。
    // null＝还没进过版式格（或已经复位），下面两处判据各自早退。
    nav: null,
    // 「共 M 个」的总数：0＝按纸面上数出来的枚数（docx 要排完页才知道）；
    // xlsx/pptx 由后端随响应发下的清单长度直接给出——那清单里头**包含没画上纸的那些**，
    // 按纸面数就成了「这份工作簿只有 3 张表」那样的假读数。
    total: 0,
    // 查找：q 是小写后的当前词（空串＝没在找），hits 是纸面上那些 <mark>，idx 是当前那条。
    // 只有这一份状态，没有第二份——输入框的 value 是用户看到的，q 是判据用的，
    // 两者在 fmFindRerun 里比对一次，对不上就以框子为准。
    find: { q: '', hits: [], idx: -1 },
    // 缩放钩子：只有「像素是自己出的」那一位需要（PDF 的画布要按 fit×zoom×dpr 重出缓冲）。
    // 一次只许一个，且**复位时清掉**：留着上一位的闭包，下一次缩放会去动已经不在纸上的节点。
    // 存在状态里而不是存在 08e 那张表里，是因为那张表是四族共用的静态定义——
    // 把某一次读取的闭包写进表里，换一份文件之后表上还挂着旧那份的页。
    zoomHook: null,
  };

  // 名单里那枚缩略图的观察器（只有递了 thumb 的读者会用到它，现在是 PDF）。
  // 它住在导航这一族而不是读者那一片，是因为「哪一行进了视野」是名单这件事的一部分，
  // 而「这一枚画成什么样子」是文件里的事——两边各管一半，抄了就会有两台观察器。
  var FmNavLazy = null;

  /** 读者交上来的缩放钩子（见 FmNavState.zoomHook 那一条注释）。 */
  function fmNavOnZoom(fn) { FmNavState.zoomHook = typeof fn === 'function' ? fn : null; }

  /** 名单里的一枚缩略图：进了视野画一次，画过就不再画（121 枚一次铺满要 2344ms，见 08a 口径 ④）。
   *  观察的根是名单那一栏本身——它自己滚，用窗口做根的话整栏一开就把所有行判成「在视野里」。 */
  function fmNavLazy(node, draw) {
    var box = dsEl('outlineBody');
    if (!box || !node || typeof draw !== 'function') return;
    if (!FmNavLazy) {
      FmNavLazy = new IntersectionObserver(function (es) {
        for (var i = 0; i < es.length; i++) {
          var job = es[i].target._fmLazy;
          if (!es[i].isIntersecting || !job || job.done) continue;
          job.done = true;
          job.draw();
        }
      }, { root: box, rootMargin: '200% 0px' });
    }
    node._fmLazy = { draw: draw, done: false };
    FmNavLazy.observe(node);
  }

  function fmNavLazyOff() {
    if (FmNavLazy) { FmNavLazy.disconnect(); FmNavLazy = null; }
  }

  function fmNavPaper() { return dsEl('paper'); }

  /** 换读者时把「第几个」的口径与那栏的标题一起换上，并把状态栏推进到该族的缺省话术。
   *  由 08e 在**发请求之前**调：响应还没到时那一格显示什么也是这一族的承诺，
   *  不该留给 HTML 里写死的那句「正在分页…」——一份 xlsx 从不分页。 */
  function fmNavMountKind(nav) {
    FmNavState.nav = nav;
    var t = dsEl('outlineHead') ? dsEl('outlineHead').querySelector('.fm-outline-title') : null;
    if (t) t.textContent = nav.title;
    var page = dsEl('page');
    if (page) page.textContent = nav.loading;
  }

  /** 当前读者数「第几个」用的那把尺子（08i / 08j 从纸面上取单位根节点时用同一个）。
   *  渲染器**不许自己抄一遍类名**：抄了就有了第二把尺子，而两把尺子分叉时页面不报错——
   *  名单每一行都配不到节点，点下去什么也不动。
   *  挂载（fmNavMountKind）在发请求之前，渲染在响应到达时，这一取一递之间没有别的路径能把
   *  nav 清空（清它的两处都同时换了 FileModal.state，旧响应在那一条 then 里就被丢了）。 */
  function fmNavUnitSel() { return FmNavState.nav.sel; }

  /** 纸面重画之后重建大纲、字数与页码。08e 在**排完页之后**调它：
   *  翻页会把标题搬到别的纸上，排之前量到的位置与排之后不是一回事（点大纲会偏几行）。 */
  function fmNavBuild() {
    fmNavBind();
    fmNavCollect();
    fmNavRender();
    fmNavCountWords();
    fmNavSyncPosition();
    // 查找的描痕排在纸面重画之后：一次格式改动会把整片纸重排，marks 随旧节点一起没了。
    fmFindRerun();
  }

  /** 一份现成的名单交给左边那一栏（xlsx 的表名、pptx 的张名）。
   *  与 docx 那条只差「名单从哪来」：那一条从纸面上捡标题段，这两条后端已随版式响应发下。
   *  total 是**这份文件里**共有几枚（含读不出、没画上纸的那些）；0 或省略就按纸面上数。 */
  function fmNavSetList(items, total) {
    fmNavBind();
    FmNavState.items = items || [];
    FmNavState.total = total > 0 ? total : 0;
    fmNavRender();
    fmNavSyncPosition();
  }

  /** 复位：换一份文件、或关掉弹窗时清干净（名单清空、缩放回 100%、读者口径交回给下一位）。 */
  function fmNavReset() {
    FmNavState.items = [];
    FmNavState.active = null;
    FmNavState.collapsed = false;
    FmNavState.zoom = 1;
    FmNavState.total = 0;
    // 读者口径清空：下一次挂载由 08e 按新的那一份文件重新递进来。
    // 留着上一位的（比如从 pptx 换到 xlsx）会让状态栏那句话按错的量词与选择子算。
    FmNavState.nav = null;
    // 缩放钩子与缩略图观察器一起交还：钩子留着会指向上一份文件的页，观察器留着会把
    // 已经脱离文档的那些 canvas 一直记着（换一份 PDF 就是一次几百 MB 的泄漏）。
    FmNavState.zoomHook = null;
    fmNavLazyOff();
    // 换一份文件（或关窗）就把查找整族归零：marks 随纸面 innerHTML 一起没了，
    // 但状态里那串词必须同时清掉，否则 fmFindRerun 会拿旧词去新文档里找。
    FmNavState.find = { q: '', hits: [], idx: -1 };
    var paper = fmNavPaper();
    if (paper) paper.style.removeProperty('--doc-zoom');
    var pane = dsEl('outline');
    if (pane) pane.classList.remove('collapsed');
    var chev = dsEl('outlineChev');
    if (chev) chev.textContent = '▾';
    var head = dsEl('outlineHead');
    if (head) head.setAttribute('aria-expanded', 'true');
    var body = dsEl('outlineBody');
    if (body) body.innerHTML = '';
    var words = dsEl('words');
    if (words) words.textContent = '—';
    // 查找框与计数：状态已经清了，界面上留着上一份文档的词就是两份真相。
    var fbox = dsEl('findBox');
    if (fbox) fbox.value = '';
    var fcnt = dsEl('findCount');
    if (fcnt) fcnt.textContent = '';
    fmNavSyncZoomLabel();
  }
  // ──── 从纸面上捡大纲 ────

  /** 标题段就是带了 data-outline 的那批段（后端按读数发的，见 docx_html.go 那一段）。
   *  文本取段落的可见文字——不再问后端要一遍「标题文字」，那会与纸面上印的字分家。 */
  function fmNavCollect() {
    FmNavState.items = [];
    var paper = fmNavPaper();
    if (!paper) return;
    var ps = paper.querySelectorAll('p[data-outline]');
    for (var i = 0; i < ps.length; i++) {
      var p = ps[i];
      var lvl = parseInt(p.getAttribute('data-outline'), 10);
      if (!(lvl >= 0)) continue;
      var text = fmNavTextOf(p);
      FmNavState.items.push({
        anchor: p.getAttribute('data-anchor') || '',
        level: lvl,
        // 空标题照样列出来（Word 也列）：不列的话，作者在文档里看不见的那条空标题
        // 会在大纲里凭空消失，而「少了一条」比「多一条空的」难查得多。
        text: text || '(空标题)',
        el: p,
      });
    }
  }

  /** 一段的可见文字：折行与连续空格压成一格（大纲是一行一条，原样画会把条目撑开）。
   *
   *  编号标记不算「这段写的字」——它与字数、查找走同一条豁免（见 fmFindTextNodes）。
   *  把它带进大纲的后果是两条尺子各说一套：大纲那一栏写「1. 概述」，
   *  而按「概述」去搜命中的是同一段，两处的同一段文字对不上。 */
  function fmNavTextOf(p) {
    var s = '';
    for (var i = 0; i < p.childNodes.length; i++) {
      var c = p.childNodes[i];
      // wp-num 与 wp-cmt-box 都不是「这段写的字」：一枚是编号标记，一枚是挂在段尾的气泡
      //（批注正文住在 comments.xml 里，不是正文）。带进大纲那一栏就会出现
      //「搜得到、而大纲里多出一串没人写的字」。
      if (c.nodeType === 1 && c.classList &&
          (c.classList.contains('wp-num') || c.classList.contains('wp-cmt-box'))) continue;
      s += c.textContent || '';
    }
    return s.replace(/\s+/g, ' ').trim();
  }

  function fmNavRender() {
    var box = dsEl('outlineBody');
    if (!box) return;
    box.innerHTML = '';
    if (!FmNavState.items.length) {
      // 「空面板」与「这份文档没有标题」在界面上长得一样，所以必须把话说出来。
      // 那一句由当前读者给（08e 那张表的 empty 列）：一份 xlsx 里没有 w:outlineLvl，
      // 拿 docx 那句话去说它就是一条假的限制。
      var empty = document.createElement('div');
      empty.className = 'fm-outline-empty';
      empty.textContent = FmNavState.nav.empty;
      box.appendChild(empty);
      // 名单空了，按这份名单装饰的那一排（xlsx 的底部表签 / pptx 的缩略图）也要跟着收——
      // 留着上一份工作簿的那一排，就是换了一份文件还看见旧表名。
      if (typeof officeRailDecorate === 'function') officeRailDecorate();
      return;
    }
    for (var i = 0; i < FmNavState.items.length; i++) box.appendChild(fmNavItem(FmNavState.items[i]));
    fmNavSyncActive();
    // 办公那一面在这里补按形分的装饰（xlsx 的底部表签、pptx 的缩略图；弹窗那一路函数自己返回）。
    // 时机由这里递而不是由 08i/08j 直接调：渲染器不该知道「这一份挂在哪个宿主上、那一形装饰什么」。
    if (typeof officeRailDecorate === 'function') officeRailDecorate();
  }

  /** 一条名单。docx 的缩进按层级（每级 12px），xlsx/pptx 是平铺的（level 恒 0）。
   *
   *  带缩略图的那一族（现在是 PDF）走另一副形状：图在左、文字在右，一行还是一行。
   *  文字必须包进那一枚 span：这一行的 CSS 是 `white-space:nowrap + text-overflow:ellipsis`，
   *  直接把图与文字并排塞进去，省略号会算在整行（图也算字）上，图被挤出栏外。 */
  function fmNavItem(it) {
    var d = document.createElement('div');
    d.className = 'fm-outline-item';
    d.setAttribute('data-anchor', it.anchor);
    d.setAttribute('data-level', String(it.level));
    d.style.paddingLeft = (6 + it.level * 12) + 'px';
    d.title = it.text;
    if (it.thumb && it.thumb.node) {
      d.className += ' fm-outline-with-thumb';
      var slot = document.createElement('span');
      slot.className = 'fm-outline-thumb';
      slot.appendChild(it.thumb.node);
      var label = document.createElement('span');
      label.className = 'fm-outline-label';
      label.textContent = it.text; // 文档内容只走 textContent
      d.appendChild(slot);
      d.appendChild(label);
      fmNavLazy(it.thumb.node, it.thumb.draw);
    } else {
      d.textContent = it.text;
    }
    d.addEventListener('click', function () { fmNavGoto(it); });
    return d;
  }

  /** 跳到某一条。用 scrollIntoView 而不是算 offsetTop：缩放之后两者不同刻度。
   *  el 为 null＝这一条在文件里存在、这一版没画上纸（读不出、或撞了画全的闸）：
   *  不动作，但那一行照旧列着——文字里已经点明了「没画」，少一行才是更难查的错。 */
  function fmNavGoto(it) {
    if (!it || !it.el || !it.el.isConnected) return;
    it.el.scrollIntoView({ block: 'start', inline: 'nearest' });
    FmNavState.active = it.anchor;
    fmNavSyncPosition();
  }

  // ──── 状态栏：第几个 / 多少字 ────

  /** 纸面的滚动口在视觉坐标里的上沿（所有「当前在哪」的判据共用这一个基准）。 */
  function fmNavTopEdge(paper) { return paper.getBoundingClientRect().top + 1; }

  /** 纸口当前压在**哪一枚**上（els 按文档顺序，都是同一族节点）：从上往下第一枚下沿还在纸口之下者。
   *  为什么不按「最后一个上沿越过纸口的」数——那是段首的读法，套在容器上会滞后一整枚：
   *  越过纸口的那一枚可能已经整枚滚出视野，而它和下一枚之间的那段缝（页间距、表间距）不属于任何一枚，
   *  纸口落在缝里时读数会留在上一枚。本机实测：点名单第 2 张表、纸面已夹到纸尾（scrollTop 到了上限），
   *  工资表的下沿在 -13.7 像素＝整枚不在视野里，屏幕上后两张表都在，状态栏却说「第 1 张表」、亮的也是它。
   *  返回下标；一枚都没沾到纸口（纸面空、或全在纸口之上）时 -1，由调用方决定留旧读数还是报第一枚。 */
  function fmNavFoldIdx(els, fold) {
    for (var i = 0; i < els.length; i++) {
      if (els[i].getBoundingClientRect().bottom > fold) return i;
    }
    return -1;
  }

  /** 名单交上来的那枚节点是不是单位根节点本身（按导航那把尺子认，这里不抄类名）。
   *  xlsx/pptx 交的就是 .ws-sheet / .ws-slide（见 08i 的 fmGridItems、08j 的 fmDeckItems）——一张表、
   *  一张幻灯片是**容器**，读「纸口压在谁身上」；docx 的标题段是**一节之始**，它下面那几行属于它，
   *  读「最后一个已经读过的标题」才对。两族共用一条判据必然读错一族，所以按节点自己是不是单位来分，
   *  而不是按扩展名分——按扩展名分就有了第二份「谁是谁」的清单，而那张表住在 08e。 */
  function fmNavItemsAreUnits() {
    var sel = FmNavState.nav && FmNavState.nav.sel;
    if (!sel) return false;
    for (var i = 0; i < FmNavState.items.length; i++) {
      var el = FmNavState.items[i].el;
      if (el && el.isConnected) return el.matches(sel);
    }
    return false;
  }

  /** 滚动之后把这一族的两个读数一起刷一遍：状态栏那句「第几个」与左边那一列的高亮。
   *  两处分开刷会出现「亮的是第 4 张、状态栏说第 3 张」——同一屏上的两个数互相打脸。 */
  function fmNavSyncPosition() {
    fmNavSyncStatus();
    fmNavSyncActive();
  }

  /** 当前第几个 + 共几个。滚动、换页、缩放之后都该刷一遍。 */
  function fmNavSyncStatus() {
    // 这一条由纸面上**常驻**的 scroll 监听调（fmNavBind 一次挂好，不复位），
    // 所以复位之后（nav 已空、纸面还没换）也会被叫到一次——那时没有口径可算，直接不写。
    var nav = FmNavState.nav;
    if (!nav) return;
    var paper = fmNavPaper();
    if (!paper) return;
    var secs = paper.querySelectorAll(nav.sel);
    var total = FmNavState.total || secs.length || 1;
    var fold = fmNavTopEdge(paper);
    // 这些单位在视觉顺序上单调排列，所以纸口压着的那一枚就是「当前读到哪一枚」（判据见 fmNavFoldIdx）。
    // 落在两枚之间的那段缝里时，报的是缝下面那一枚——它才是视野上沿看得见的那一张。
    var idx = fmNavFoldIdx(secs, fold);
    var cur = fmNavNo(idx >= 0 ? secs[idx] : secs[0], idx >= 0 ? idx + 1 : 1);
    var box = dsEl('page');
    if (box) box.textContent = '第 ' + cur + ' ' + nav.unit + ' / 共 ' + total + ' ' + nav.unit;
  }

  /** 这一枚的编号：文件的数与画出来的次序可以不等（pptx 撞闸或读不出时中间会有洞），
   *  带编号属性的那一家就报文件的数，否则按次序数——「第 5 张」在两种情况下说的必须是同一张纸。
   *  属性名从表里取（nav.num），这里不抄字面：抄了就有了第二个出处，而 08j 配对那一处改名时
   *  两边各自都不报错，症状只是状态栏一直报次序。 */
  function fmNavNo(el, fallback) {
    var attr = FmNavState.nav && FmNavState.nav.num;
    if (!attr) return fallback;
    var n = parseInt(el && el.getAttribute(attr), 10);
    return n > 0 ? n : fallback;
  }

  /** 高亮「当前读到哪一条」：容器一族＝纸口压着的那一枚，段首一族＝最后一个已越过纸口的标题。
   *  两条读法都走同一个基准（fmNavTopEdge）与同一个分派（fmNavItemsAreUnits），所以状态栏那句
   *  「第几个」与这里亮的必定是同一枚——分开各写一条判据，就会出现两处互相打脸。 */
  function fmNavSyncActive() {
    var paper = fmNavPaper();
    if (!paper || !FmNavState.items.length) return;
    var fold = fmNavTopEdge(paper);
    var asUnit = fmNavItemsAreUnits();
    var best = null;
    var els = [], its = [];
    for (var i = 0; i < FmNavState.items.length; i++) {
      var it = FmNavState.items[i];
      if (!it.el || !it.el.isConnected) continue;
      if (asUnit) { els.push(it.el); its.push(it); continue; }
      if (it.el.getBoundingClientRect().top <= fold) best = it;
      else break;
    }
    if (asUnit) {
      var k = fmNavFoldIdx(els, fold);
      // k<0（一枚都不在纸口之下，只有名单里那些节点全被隐藏/未画时才可能）时保持上一次的高亮。
      if (k >= 0) best = its[k];
    }
    // 段首那一族在封面时没有任何标题越过纸口：保持上一次的高亮，不清空——
    // 清空会让「刚点过的那条」在滚动回顶部时突然不亮，看着像点丢了。
    if (best) FmNavState.active = best.anchor;
    var box = dsEl('outlineBody');
    if (!box) return;
    var items = box.querySelectorAll('.fm-outline-item');
    for (var j = 0; j < items.length; j++) {
      items[j].classList.toggle('on', items[j].getAttribute('data-anchor') === FmNavState.active);
    }
    // 底部那一排表签跟着同一枚 active 亮（它读的就是上面刚算出的那个数，不另起一把尺子）。
    if (typeof officeSheetBarSync === 'function') officeSheetBarSync();
  }

  /** 全文字数：中文按**字**、西文按**词**（Word 的「字数」就是这个口径）。 */
  /** 状态栏那个「共几字」：按**行**数，不按文字节点数——与查找用的是同一把尺子（fmFindLines）。
   *  早先是逐节点数的，于是一个词被切成两条 run（Word 里加粗半截、PDF 里逐字定位）就会被算成两个词：
   *  同一份文件在预览里报的字数比 Word 自己报的多出一截，而多出来的那一截没有任何东西能解释。
   *  页眉页脚每页都带一份、点线前导不是文件里的字、列表标记由 numbering.xml 生成而不是这段写的——
   *  三样都不算（口径 ①，fmFindTextNodes 那一处一次拦住）。 */
  function fmNavCountWords() {
    var paper = fmNavPaper();
    var box = dsEl('words');
    if (!box) return;
    if (!paper) { box.textContent = '—'; return; }
    var lines = fmFindLines(paper);
    var n = 0;
    for (var i = 0; i < lines.length; i++) n += fmNavCountIn(lines[i].raw);
    box.textContent = n + ' 字';
  }

  // CJK 一字计一，其余「非空白串」计一。
  // 这个正则同时用于「逐字计」与「划出非 CJK 的串」，所以两侧的字表必须一模一样——
  // 只改一处会让同一个字既算字又算词（计数直接翻倍，而字数没人会去核）。
  var FM_CJK = '\\u3400-\\u4dbf\\u4e00-\\u9fff\\uf900-\\ufaff\\u3040-\\u30ff\\uac00-\\ud7af';
  var FM_COUNT_RE = new RegExp('[' + FM_CJK + ']|[^\\s' + FM_CJK + ']+', 'g');

  function fmNavCountIn(s) {
    FM_COUNT_RE.lastIndex = 0;
    var n = 0;
    while (FM_COUNT_RE.exec(s) !== null) n++;
    return n;
  }

  // ──── 缩放 ────

  /** 缩放一档：dir = +1 放大 / -1 缩小 / 0 回 100%。
   *  只写 --doc-zoom 一个属性，页不动（见本文件顶部第 ③ 条）。 */
  function fmNavZoom(dir) {
    var paper = fmNavPaper();
    if (!paper) return;
    if (dir === 0) {
      FmNavState.zoom = 1;
    } else {
      var i = FM_ZOOM_STEPS.indexOf(FmNavState.zoom);
      if (i < 0) { // 不在档位上（理论上不会）：就近取一档再走一步
        i = 0;
        for (var k = 0; k < FM_ZOOM_STEPS.length; k++) if (FM_ZOOM_STEPS[k] <= FmNavState.zoom) i = k;
      }
      i = Math.min(FM_ZOOM_STEPS.length - 1, Math.max(0, i + dir));
      FmNavState.zoom = FM_ZOOM_STEPS[i];
    }
    paper.style.setProperty('--doc-zoom', String(FmNavState.zoom));
    fmNavSyncZoomLabel();
    // 像素是自己出的那一位在这儿重出缓冲（见 FmNavState.zoomHook）。没有钩子＝这一族的
    // 页都是真 DOM，zoom 把它们一起放大就够了，不需要任何人重画。
    if (FmNavState.zoomHook) FmNavState.zoomHook(FmNavState.zoom);
    // 缩放之后同一个 scrollTop 对应的纸变了，页码与高亮都要按视觉位置重算一遍。
    fmNavSyncPosition();
  }

  function fmNavSyncZoomLabel() {
    var v = dsEl('zoomVal');
    if (v) v.textContent = Math.round((FmNavState.zoom || 1) * 100) + '%';
  }

  // ──── 查找（只在纸面上找，一个字节都不落盘）────
  //
  // 为什么住在这片而不是编辑那一片：查找改的只有 DOM 上的一层描痕，与大纲跳转、页码、缩放
  // 是同一本账（都答「在哪儿」）。工具栏上那枚框子只是控件，由 08f 摆出来，事件在这里接。
  //
  // 四条口径：
  //   ① 只在这一版纸面的文本节点里找，跳过页眉页脚与点线前导。
  //      前者每张纸都重复一份——一份 21 页的文档会把公司抬头命中 21 次，而那个计数要说的是
  //      「这个词在正文里出现几回」；后者根本不是文件里的字，是排版时按空隙数出来的点。
  //   ② 命中用 <mark> 就地包住，不改任何结构：下一次纸面重画（改一次格式就重排一次）会把
  //      marks 连同旧节点一起丢掉，所以 fmNavBuild 末尾按同一串词重跑，高亮跟着回来。
  //   ③ 大小写不敏感、不当正则用：这枚框是给「找那个词」用的。把 ( 当成语法的话，
  //      用户看到的症状是「明明页面上有，却说找不到」。
  //   ④ 匹配的单位是**一行**，不是一个文字节点：PDF 的文字层里一个字就是一个 span
  //      （本机实测一份 21 页中文 PDF：11,109 个 span，其中 10,362 个长度正好是 1）。
  //      只按节点匹配的话，「需求」这种两字词永远被那条 span 边界切开，
  //      框子回「无匹配」而纸上明明白白印着这两个字——中文文档里等于查找整条不可用。
  //      跨节点的一处在界面上仍是**一条**命中（几个碎片黄块一起亮、一起跳），计数不翻倍。

  /** 查找那一组控件：放大镜 + 输入框 + 上一处/下一处 + 命中数。由 08f 摆进工具栏右端那一组。
   *
   *  控件与算法在同一篇：这组框子唯一的用途就是驱动下面的 fmFindRun/fmFindStep，
   *  分开放会让「框子里改了口径（比如回车不再跳下一条）」跨两个文件才能看全。 */
  /** 这一枚是不是页内查找的输入框（委托事件的判据）。
   *  为什么按类名而不是按 id：id 现在跟着宿主换名（文件弹窗那枚是 fmFindBox，办公页那枚是
   *  ofFindBox），而两条委托挂在**各自那格纸面**上、事件却会冒泡到 document——按 id 比就得
   *  把两枚名字各抄一遍，抄漏的那一枚表现为「办公页里查找框打字什么都不找」。
   *  类名 fm-fmt-find-box 由 fmFindControl 现造时写死，是这一族唯一的那一枚。 */
  function fmIsFindBox(el) {
    return !!(el && el.classList && el.classList.contains('fm-fmt-find-box'));
  }

  function fmFindControl() {
    var box = document.createElement('span');
    box.className = 'fm-fmt-find';
    var ico = document.createElement('span');
    ico.className = 'fm-fmt-find-ico';
    ico.innerHTML = FMT_ICONS.find; // 代码常量，不含文档内容（见 08h 顶部那条注入面）
    var input = document.createElement('input');
    input.type = 'search';
    input.id = dsId('findBox');
    input.className = 'fm-fmt-find-box';
    input.placeholder = '在本文查找';
    input.title = '只在纸面上找，不改文件；回车跳下一处，Shift+回车上一处，Esc 清空';
    box.appendChild(ico);
    box.appendChild(input);
    box.appendChild(fmFmtButton({ key: 'find-prev', label: '‹', title: '上一处', onclick: function () { fmFindStep(-1); } }));
    box.appendChild(fmFmtButton({ key: 'find-next', label: '›', title: '下一处（与回车同义）', onclick: function () { fmFindStep(1); } }));
    var cnt = document.createElement('span');
    cnt.className = 'fm-fmt-count';
    cnt.id = dsId('findCount');
    box.appendChild(cnt);
    return box;
  }

  /** 清掉上一轮的所有描痕：把 mark 里的文字节点放回原位，再 normalize 合回一条。
   *  不合这一步，下一轮会在同一句话上反复切出碎节点——切到足够碎之后行盒会变。 */
  function fmFindClearMarks() {
    var paper = fmNavPaper();
    if (!paper) return;
    var marks = paper.querySelectorAll('mark.fm-find-hit');
    for (var i = 0; i < marks.length; i++) {
      var m = marks[i];
      var par = m.parentNode;
      if (!par) continue; // 已被前一次的 normalize 摘走
      while (m.firstChild) par.insertBefore(m.firstChild, m);
      par.removeChild(m);
      par.normalize();
    }
  }

  /** 纸面上可搜的文本节点，按文档顺序收齐。
   *  必须**先收齐再动 DOM**：一边 TreeWalker 一边插 <mark>，走带会立刻走到自己刚造出来的
   *  那批文字节点上，命中数按指数翻，页面直接卡死。 */
  function fmFindTextNodes(root) {
    var out = [];
    var walk = document.createTreeWalker(root, NodeFilter.SHOW_TEXT, {
      acceptNode: function (n) {
        for (var p = n.parentNode; p && p !== root; p = p.parentNode) {
          var cls = p.classList;
          if (!cls) continue;
          // wp-cmt-box 是气泡本体（批注的文字），wp-cmt 是被批注的正文——后者照旧要收：
          // 那些字是文档正文，只是描了一层底色，把它剔掉就真成了「数据没显示」。
          if (cls.contains('wp-hf') || cls.contains('wp-tab') ||
              cls.contains('wp-num') || cls.contains('wp-cmt-box')) return NodeFilter.FILTER_REJECT;
        }
        return (n.data || '').length ? NodeFilter.FILTER_ACCEPT : NodeFilter.FILTER_REJECT;
      },
    });
    var n;
    while ((n = walk.nextNode())) out.push(n);
    return out;
  }

  // 同一行的 top 允许多大的差别（单位：页面高度的百分数，PDF.js 就是按这个刻度写 inline top 的）。
  // 两个数都来自本机一份 21 页中文 PDF 的第 1 页（590 枚 span）：
  //   · 同一条基线上的相邻两枚最大只差 0.05——那一行里夹了一串拉丁字「Go」，它用的是另一枚字体、
  //     另一个 ascent，于是 top 从 7.02% 变成 6.97%。**按字符串相等分组的话，这一行会被切成三行**，
  //     「Go）需求」这类跨过去的词就永远命中不到。
  //   · 换一行至少差一整行的行高（这一页 12pt 的行距在 842pt 的纸上是 1.4%），实测 0.05 与 1.4 之间
  //     留得开这根门槛：0.6 既收得住同线的抖动，又绝不会把上下两行并成一行（并了就会命中到
  //     「上一句尾巴＋下一句开头」那种纸面上连不到一起的串——e2e 有一条反向判据钉着它）。
  var FM_FIND_LINE_TOL = 0.6;

  /** 相邻两条文字节点算不算「同一行」——匹配不许跨行。
   *  跨了行的话「上一句的尾巴＋下一句的开头」会被当成一个词命中，而那两处纸面上连不到一起。
   *  后端那三族：一行（一段）就是一个容器，父元素相同即同一行。
   *  PDF 的文字层：每个字就是一枚 span（父元素永不相等），只能问 PDF.js 写在各 span 上的那条
   *  基线——同一个文字层里、top 相差在 FM_FIND_LINE_TOL 之内即同一行。 */
  function fmFindSameLine(prev, cur) {
    var pe = prev.parentElement, ce = cur.parentElement;
    if (!pe || !ce) return false;
    if (pe === ce) return true;
    if (pe.parentNode !== ce.parentNode) return false; // 跨页、跨文字层：不是同一行
    var pt = parseFloat(pe.style ? pe.style.top : '');
    var ct = parseFloat(ce.style ? ce.style.top : '');
    if (!(pt >= 0) || !(ct >= 0)) return false; // 没有 inline top 的那些（后端三族的 span）不认这条
    return Math.abs(pt - ct) <= FM_FIND_LINE_TOL;
  }

  /** 把可搜的节点按行分组，每组备两条平行串：raw（节点里的原文，切它才作数）与小写串（只用来比）。
   *  parts 记下每条节点在串里的起点与长度，于是行内偏移能一一换算回「哪条节点的第几个字」。
   *  小写化偶尔会改长度（'İ'.toLowerCase() 出两个码位）——那样的一条就退回按原文比：
   *  宁可那个词在那一行少命中一次，也不能把偏移算错之后把黄块包到别的字上。 */
  function fmFindLines(root) {
    var nodes = fmFindTextNodes(root);
    var lines = [], cur = null;
    for (var i = 0; i < nodes.length; i++) {
      if (cur && fmFindSameLine(nodes[i - 1], nodes[i])) {
        // 同一行：接着上一条拼
      } else {
        cur = { raw: '', low: '', parts: [] };
        lines.push(cur);
      }
      var s = nodes[i].data || '';
      var l = s.toLowerCase();
      if (l.length !== s.length) l = s;
      cur.parts.push({ node: nodes[i], start: cur.raw.length, len: s.length });
      cur.raw += s;
      cur.low += l;
    }
    return lines;
  }

  /** 一行的匹配坐标：一行内每处命中一个 {from,to}（行内偏移，升序，不重叠）。 */
  function fmFindLineRanges(line, word) {
    var out = [], at = line.low.indexOf(word);
    while (at >= 0) {
      out.push({ from: at, to: at + word.length });
      at = line.low.indexOf(word, at + word.length);
    }
    return out;
  }

  /** 按一行包出所有命中：一条命中横跨几条节点就造几枚 <mark>，但它们合成**一个** hit
   *  （计数算一条、点亮一起亮、跳转跟着第一枚）。没有被切到的节点整条不动 DOM。 */
  function fmFindMarkLine(line, ranges) {
    var hits = [];
    for (var r = 0; r < ranges.length; r++) hits.push({ marks: [] });
    for (var p = 0; p < line.parts.length; p++) {
      var pt = line.parts[p], node = pt.node, s = node.data || '';
      var frag = null, cursor = 0; // cursor 是这条节点内的偏移
      for (var k = 0; k < ranges.length; k++) {
        var a = Math.max(ranges[k].from, pt.start), b = Math.min(ranges[k].to, pt.start + pt.len);
        if (b <= a) continue;
        if (!frag) frag = document.createDocumentFragment();
        if (a - pt.start > cursor) frag.appendChild(document.createTextNode(s.slice(cursor, a - pt.start)));
        var m = document.createElement('mark');
        m.className = 'fm-find-hit';
        m.textContent = s.slice(a - pt.start, b - pt.start); // 文档内容只走 textContent
        frag.appendChild(m);
        hits[k].marks.push(m);
        cursor = b - pt.start;
      }
      if (!frag) continue;
      if (cursor < s.length) frag.appendChild(document.createTextNode(s.slice(cursor)));
      node.parentNode.replaceChild(frag, node);
    }
    return hits;
  }

  /** 现找一遍：清空旧的描痕、按整串词重包、跳到第一条。空串就是「不找了」。 */
  function fmFindRun(q) {
    var word = String(q == null ? '' : q).trim().toLowerCase();
    FmNavState.find.q = word;
    FmNavState.find.hits = [];
    FmNavState.find.idx = -1;
    fmFindClearMarks();
    var paper = fmNavPaper();
    if (word && paper) {
      var lines = fmFindLines(paper);
      for (var i = 0; i < lines.length; i++) {
        var ranges = fmFindLineRanges(lines[i], word);
        if (!ranges.length) continue;
        var made = fmFindMarkLine(lines[i], ranges);
        for (var k = 0; k < made.length; k++) FmNavState.find.hits.push(made[k]);
      }
      if (FmNavState.find.hits.length) fmFindGoTo(0);
    }
    fmFindSyncCount();
  }

  /** 上一处 / 下一处：环绕着走（到末尾再点一次回第一条），与 Word 的查找导航同一条。
   *  没有命中时不动——此时框子里那串词本来就找不到，跳不出「第几条」。 */
  function fmFindStep(dir) {
    var f = FmNavState.find;
    if (!f.q || !f.hits.length) return;
    var n = f.hits.length;
    f.idx = ((f.idx + dir) % n + n) % n;
    fmFindGoTo(f.idx);
  }

  /** 滚到第 i 条，并把「当前这一条」单独标出来（只有一串黄块时看不出「找到的是哪一个」）。
   *  一条命中可能由几枚碎片拼成（口径 ④）：整组一起亮，跳向第一枚——跨两个 span 的词
   *  只亮一半的话，用户看到的是「命中了，但黄块不是我找的那个词」。 */
  function fmFindGoTo(i) {
    var f = FmNavState.find;
    var h = f.hits[i];
    f.idx = i;
    for (var k = 0; k < f.hits.length; k++) {
      var ms = f.hits[k].marks;
      for (var m = 0; m < ms.length; m++) {
        if (ms[m].isConnected) ms[m].classList.toggle('on', k === i);
      }
    }
    var first = h && h.marks[0];
    if (first && first.isConnected) first.scrollIntoView({ block: 'center', inline: 'nearest' });
    fmFindSyncCount();
    // 滚动之后「第几页」与当前大纲条目都变了，状态栏那两读数跟着重算一次。
    fmNavSyncPosition();
  }

  function fmFindSyncCount() {
    var box = dsEl('findCount');
    if (!box) return;
    var f = FmNavState.find;
    if (!f.q) { box.textContent = ''; return; }
    if (!f.hits.length) { box.textContent = '无匹配'; return; }
    box.textContent = (f.idx + 1) + '/' + f.hits.length;
  }

  /** 纸面重画之后续上同一串词（口径 ②）。
   *  框子已经不在了（换文件重建工具栏、关窗）就把状态清掉：留着旧词，下一次重画会往
   *  一份新文档里找上一份的词，而用户看到的是框子里空着、页面上却有黄块。 */
  function fmFindRerun() {
    if (!FmNavState.find.q) return;
    var box = dsEl('findBox');
    if (!box || !box.isConnected || box.value.trim().toLowerCase() !== FmNavState.find.q) {
      FmNavState.find.q = '';
      FmNavState.find.hits = [];
      FmNavState.find.idx = -1;
      fmFindSyncCount();
      return;
    }
    fmFindRun(box.value);
  }

  // ──── 大纲栏的收起 / 展开 ────

  function fmNavToggleCollapse() {
    var pane = dsEl('outline');
    if (!pane) return;
    FmNavState.collapsed = !FmNavState.collapsed;
    pane.classList.toggle('collapsed', FmNavState.collapsed);
    var head = dsEl('outlineHead');
    if (head) head.setAttribute('aria-expanded', FmNavState.collapsed ? 'false' : 'true');
    var chev = dsEl('outlineChev');
    if (chev) chev.textContent = FmNavState.collapsed ? '▸' : '▾';
  }

  // ──── 事件绑定（一次挂好，纸面/按钮都不随渲染重建） ────

  // ──── 纸面的键盘 ────

  /** 焦点在纸面上时的四族通用翻页：PageDown/PageUp 走一屏，Home/End 到纸头纸尾，上下键按行。
   *
   *  为什么判据是 e.target === 纸面本身：keydown 的 target 就是当前聚焦的元素，
   *  而纸面带 tabindex="0"（点纸上任何一处——空白、段落、文字层的字——焦点都落在这枚容器上）。
   *  查找框里的方向键与回车归输入框，不在这儿拦（它挂在 工具栏那一格（ds('bar')），是纸面的兄弟不是子节点，
   *  事件也走不到这一层）。
   *  一屏的量取纸口自己的 clientHeight，不取窗口高度：工具栏与状态栏都在这格外面，
   *  按窗口高的话一次翻页会多滚掉那两条的高度，滚三下就跳过一整屏。 */
  function fmNavKeys(e) {
    var paper = e.currentTarget;
    if (e.target !== paper) return;
    var screen = Math.max(40, paper.clientHeight - 24);
    var dy = 0;
    if (e.key === 'PageDown') dy = screen;
    else if (e.key === 'PageUp') dy = -screen;
    else if (e.key === 'Home') dy = -paper.scrollTop;
    else if (e.key === 'End') dy = paper.scrollHeight - paper.clientHeight - paper.scrollTop;
    else if (e.key === 'ArrowDown') dy = 40;
    else if (e.key === 'ArrowUp') dy = -40;
    else return;
    // 必须 preventDefault：浏览器默认会把 PageDown 派给**外层**滚动容器（弹窗主体、甚至整页），
    // 症状是「按了一下，纸没动，右边的聊天区滚走了」。
    e.preventDefault();
    paper.scrollBy({ top: dy, left: 0 });
  }

  // ──── 事件绑定（一次挂好，纸面/按钮都不随渲染重建） ────

  function fmNavBind() {
    var pane = dsEl('layout');
    if (!pane || pane.getAttribute('data-nav-bound') === '1') return;
    pane.setAttribute('data-nav-bound', '1');
    // 滚动的那个元素是纸面（纸面那一格（ds('paper')）），不是这一格：工具栏与状态栏都不滚。
    var paper = fmNavPaper();
    if (paper) {
      paper.addEventListener('scroll', fmNavSyncPosition);
      paper.addEventListener('keydown', fmNavKeys);
    }
    var head = dsEl('outlineHead');
    if (head) {
      head.addEventListener('click', fmNavToggleCollapse);
      // 它是一枚 div（不是 button）：键盘要能走，就得自己补 Enter/Space——
      // 只有鼠标能用的话，这条栏在「不用鼠标」的那条路上等于不存在。
      head.addEventListener('keydown', function (e) {
        if (e.key === 'Enter' || e.key === ' ' || e.key === 'Spacebar') {
          e.preventDefault();
          fmNavToggleCollapse();
        }
      });
    }
    var zin = dsEl('zoomIn');
    if (zin) zin.addEventListener('click', function () { fmNavZoom(1); });
    var zout = dsEl('zoomOut');
    if (zout) zout.addEventListener('click', function () { fmNavZoom(-1); });
    var zval = dsEl('zoomVal');
    if (zval) zval.addEventListener('click', function () { fmNavZoom(0); });
    // 查找框走**委托**挂在格子上，不直接挂在 input 上：工具栏换文件时会整条重建
    // （fmFmtBuildBar 先 innerHTML=''），一次性监听会跟着旧框子一起消失，
    // 症状是「第二份文档的查找框按下去毫无反应」。
    pane.addEventListener('input', function (e) {
      if (e.target && fmIsFindBox(e.target)) fmFindRun(e.target.value);
    });
    pane.addEventListener('keydown', function (e) {
      if (!e.target || !fmIsFindBox(e.target)) return;
      if (e.key === 'Enter') { e.preventDefault(); fmFindStep(e.shiftKey ? -1 : 1); }
      else if (e.key === 'Escape') {
        // 必须**止住冒泡**：文件弹窗自己在 document 上挂了一条「Esc 就关窗」。
        // 不挡的话，查找框里按一下 Esc 会把整张弹窗连同刚翻到的那一页一起带走——
        // 用户想说的是「不找了」，得到的却是「文件都别看了」。
        e.preventDefault();
        e.stopPropagation();
        e.target.value = '';
        fmFindRun('');
      }
    });
  }
