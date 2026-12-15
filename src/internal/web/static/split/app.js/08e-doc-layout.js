  // ==================================================== 文档版式预览（按扩展名换读者的那枚'版式'页签）
  //
  // 为什么要有这一格：预览页原本只有一条 Markdown 路，而 Markdown 天生表达不了字号、字体、
  // 页边距、对齐与行距——word_format / word_typeset 那两枚工具改的正是这些属性。只有 Markdown
  // 的话，用户让模型'把标题改成二号字居中'之后点开文件，看到的还是老样子，
  // 于是唯一能自证的地方反而看不见改动。版式 HTML 由后端按同一份读数画出（docx→wordproc、
  // xlsx→sheetproc、pptx→slideproc），每一条排版样式都是 inline style——全局样式只管桌面与纸面本身，
  // 两处各写一份必分叉（见 style.css/20-doc-layout.css 顶部那条）。
  //
  // 四条口径：
  //   ① 页签只在**这一格有读者的那几形**上显形（docx / 新版 Excel 五形 / 旧版 .xls / pptx 由后端画，PDF 由浏览器画）。
  //     旧版 .doc/.ppt 是二进制格式、这一格没有读者，画一枚按下去必然报错的钮不值；
  //     .xls 是旧二进制里唯一有读者的那一形（sheetproc 自己写的那一路 BIFF8），所以它显形。
  //   ② 每次切到这格都重新打一版，不缓存：模型改完文件后，这格必须能照出新样子。
  //     缓存换来的那点省，代价是'明明改了、预览还是旧的'——那种症状只会让人怀疑工具没生效。
  //   ③ 后端 warnings 原样画在页面顶部（截断从哪一段起、哪个取值进不了 CSS）。
  //     收起来就等于让用户自己猜这一版版式准不准。
  //   ④ 走哪一条渲染路由**响应里的 kind** 说了算（后端 handler 的 layoutReaders 那张表已经按扩展名
  //     选过一次），这一层再按扩展名猜一次只用来决定'请求发出之前那一格写什么、工具栏挂不挂'。
  //     两份判据万一漂移，症状是'画了 xlsx 的网格却挂着 Word 工具栏'——所以 kind 认不出来时
  //     整格报错，绝不退回 docx 那一版。

  var LAYOUT_API = '/files/doc-layout';

  /** 四种读者各自的'怎么画'与'纸外面那些读数按什么口径说'。
   *  一张表两个族：nav 那几样交给 08g（栏目标题/类名尺子/量词/等待话术/空名单那句话，pptx 与 pdf 还多带
   *  一枚编号属性名），render 是这一族的出口。多出来的那枚属性名不是装饰：08g 数'第几张'时
   *  要靠它问纸面要文件的号，而属性名只有配对那一处该知道（抄第二遍就等于开了第二个出处）。
   *  前三条的键名＝后端 envelope 的 kind＝handler 里 layoutReaders 的 kind，三处同名才能互相核住
   *  （static_doc_preview_fence_test.go 拿这张表的键去比 handler 的那张表）；pdf 不在那张表里——
   *  它的输入是原样字节（bytes 那一条），files/doc-layout 对它只会回 400。 */
  var LAYOUT_RENDERERS = {
    docx: {
      title: '大纲', sel: '.wp-sec', unit: '页', loading: '正在分页…',
      empty: '这份文档没有大纲层级：标题段既没直接写 w:outlineLvl，也没套带层级的样式。',
      render: fillDocPaper,
    },
    xlsx: {
      title: '工作表', sel: '.ws-sheet', unit: '张表', loading: '正在读表…',
      empty: '这份工作簿里没有画得出版式的表：每一张都在读取时失败了，原因见上方的版式提示。',
      render: fillDocGrid,
    },
    pptx: {
      title: '幻灯片', sel: '.ws-slide', unit: '张', loading: '正在读幻灯片…',
      num: 'data-slide', // 张的编号住在文件里（抽掉一张后纸面次序与号数不等，见 fmNavNo）
      empty: '这份演示文稿里没有画得出的张：每一张都在读取时失败了，原因见上方的版式提示。',
      render: fillDocDeck,
    },
    // PDF 是这一族里唯一'后端不画、浏览器画'的读者：文件里的版面就是页面本身，
    // 没有任何东西需要复排，而字节也只有 PDF.js 读得懂（见 08a-doc-pdf.js）。
    // bytes 那一条把它与另三族分开：输入不是 files/doc-layout 的 JSON，而是 files/pdf 的原样字节。
    pdf: {
      title: '页面', sel: '.wp-pdf-page', unit: '页', loading: '正在读 PDF…',
      num: 'data-page', // 页号住在文件里（与 pptx 同一条理由：纸面次序未必等于号数）
      empty: '这份 PDF 一页都没能画上纸：每一页的读取失败原因见上方的版式提示。',
      render: fillDocPdf,
      bar: fmPdfBar, // 只挂查找那一组（PDF 没有写侧，Word 那排按钮在它身上是假旋钮）
      bytes: true,
    },
  };

  /** 扩展名 → 那张表里读者的名字：新版 Excel 的五形与旧版 .xls 共用 xlsx 那一行。
   *
   *  为什么不把 xlsm/xlt/xltm/xlam 四枚直接写进 LAYOUT_RENDERERS：那张表的键名同时是
   *  ①后端 envelope 里的 kind、②handler 那张 layoutReaders 表的 kind，三处同名由
   *  static_doc_preview_fence_test.go 拿这张表的键去比后端表核住。往里加四枚同义词，
   *  等于让前端认四枚后端从来不会发的 kind——症状是'kind 认不出来时整格报错'那条兜底
   *  真的被触发，而不是它想防的那种漂移。
   *  所以这张表只写'一对多'的那几枚；docx / pptx / pdf 同名直读，不在这里重复自己。
   *
   *  .xls 也落进 xlsx 那一行不是省事，是它本来就走同一条**页面**路：后端用哪台读者画它是
   *  sheetproc 内部的分岔（Render 里按扩展名换 renderBiff），而这一格要的只是'网格怎么画、
   *  左边那列工作表名单怎么读'——响应里的 kind、sheets/cells 那几个键两路完全同形。 */
  var LAYOUT_EXT_KIND = { xlsm: 'xlsx', xlt: 'xlsx', xltm: 'xlsx', xlam: 'xlsx', xls: 'xlsx' };

  /** 这一格有没有读者：三族走后端版式响应，PDF 走原样字节（判据仍只有这一处）。
   *  名字里不再带 docx——那三个字承诺的是'只有 Word 有版式'，而现在四种都有。 */
  function layoutReaderByName(name) {
    // .docx 自 2026-11-05 起改走首页标签式 Word 预览（16l + /files/docx-view）：这一格旧版式
    // 读者不再认它，否则文件弹窗那条「版式」页签会绕过 openFile 又画出旧纸面。
    // .pptx 同样改走首页标签式 PowerPoint 预览（16m + /files/pptx-view）：这一句同时掐断
    // 旧办公窗（officeKindByName 反查本函数）与文件弹窗版式页签那两条老预览路。
    if (/\.docx$/i.test(name || '')) return null;
    if (/\.pptx$/i.test(name || '')) return null;
    // Excel 六形（OOXML 五形 + 旧 .xls）自 2026-11-06 起改走首页标签式 Excel 预览
    // （16n + /files/xlsx-view）：这一句同时掐断旧办公窗（officeKindByName 反查本函数）
    // 与文件弹窗版式页签那两条老预览路。正则与 08 的入口分派、LAYOUT_EXT_KIND 同源。
    if (/\.(xlsx|xlsm|xlt|xltm|xlam|xls)$/i.test(name || '')) return null;
    var m = /\.(docx|xlsx|xlsm|xlt|xltm|xlam|xls|pptx|pdf)$/i.exec(name || '');
    if (!m) return null;
    var ext = m[1].toLowerCase();
    return LAYOUT_RENDERERS[LAYOUT_EXT_KIND[ext] || ext] || null;
  }

  // ──── 旧版 .doc 的能力边界 ────
  //
  // '支持 doc / docx 两种格式'这句话里，两种能做的事并不一样：.doc 由 docbin 读出正文
  // （复合文档里的 piece 表，只读），但读不出字号、页边距这些版式读数，于是版式页签与
  // 编辑工具栏在它身上都不会出现。这件事必须**画出来**：不写一句，用户看到别的文件有
  // '版式'页签而这份没有，只会当成又一处没做完的功能——那是最难自查的一类症状。
  // 判据只有一处（上面 layoutReaderByName 里那个正则），与后端 handler 的 layoutReaders 同源：
  // 两边都按'扩展名有没有读者'分，不再各抄一份清单。
  // 注意 `/\.doc$/i` 天然不匹配 .docx（$ 锚在末尾），不用再排除一次。
  function isLegacyDocFile(name) { return /\.doc$/i.test(name || ''); }

  /** 把后端 warnings 并成正文末尾的引用块：截断位置、样式无法识别、纯图片页没有文字层——
   *  这几条决定'这份预览能不能当准'，画出来而不是藏在响应字段里。 */
  function docMarkdownBody(d) {
    var body = d.markdown || '';
    var ws = d.warnings || [];
    if (!ws.length) return body;
    var lines = ['\n\n解析提示：\n\n'];
    for (var i = 0; i < ws.length; i++) { lines.push('> ' + ws[i] + '\n'); }
    return body + lines.join('');
  }

  /** 那句说明。放在预览正文**之前**、且不进 #fmTextarea——它是界面上的一句实话，
   *  不是文档内容；掺进 markdown 会跟着被'源码'页签显示成正文的一部分。 */
  function fmDocLegacyNote() {
    var box = document.createElement('div');
    box.className = 'fm-doc-legacy';
    box.textContent = '旧版 .doc（Word 97-2003）：能看正文，读不出字号/页边距这类版式读数，'
      + '所以没有「版式」页签，也不能在这里改格式。要改请另存为 .docx。';
    return box;
  }

  /** '版式'页签的显隐：四种读者都显形，其余一律藏起。switchTab 每次切都会走这里，
   *  所以三条打开入口（文档 / 图片 / 普通文件）都不必各自记一遍——多抄一处就少一处会漏。 */
  function fmSyncLayoutTab() {
    var tab = $('#fmTabLayout');
    if (!tab) return;
    var st = FileModal.state;
    tab.style.display = (st && st.path && layoutReaderByName(st.path)) ? '' : 'none';
  }

  /** 现打这一版：切到该页签时按当前文件的路径请求一次 doc-layout。 */
  function openDocLayout() {
    var st = dsState();
    if (!st || !st.path || !S.worker) return;
    // 请求发出之前只有扩展名可依（kind 在后端手里，响应才到）。它此刻管三件事：
    // 这一栏的标题、状态栏那句等待话术、以及工具栏挂不挂——三样都不等响应，否则先闪出一张 Word 工具栏。
    var pre = layoutReaderByName(st.path);
    if (!pre) return; // 没有读者的文件走不到这一格（页签是隐藏的）；走到这里说明有人改了显隐
    var pane = dsEl('paper'); // 纸面住在这里；工具栏与提示条是它的兄弟，不被这一次重排冲掉
    if (!pane) return;
    pane.classList.remove('empty');
    pane.innerHTML = '';
    var loading = document.createElement('div');
    loading.className = 'fm-pdf-loading';
    loading.textContent = '正在读版式…';
    pane.appendChild(loading);
    // 编辑工具栏只有 docx 有写侧（真正的实现住在 08f-doc-edit.js；它没加载时这两句是空操作，
    // 于是版式预览本身不依赖编辑那一族——两件事各自可单独存在）。
    // 没有写侧的族里，PDF 仍要一条自己的工具栏（只有查找那一组）——由表里的 bar 递进来，
    // 这里不再判一次'是不是 pdf'：判了就有了第二份'谁有工具栏'的清单。
    if (pre === LAYOUT_RENDERERS.docx) {
      if (typeof fmFmtMount === 'function') fmFmtMount(st.path);
    } else {
      if (typeof fmFmtUnmount === 'function') fmFmtUnmount();
      if (pre.bar) pre.bar();
    }
    // 换了一份文件，导航那一族（名单/读数/缩放）要整体重来：留着上一份的大纲，
    // 点一条会跳到这份文档的别处——而'跳错地方'比'没有大纲'难查得多。
    if (typeof fmNavReset === 'function') {
      fmNavReset();
      fmNavMountKind(pre);
    }
    // 字节那一路（PDF）共用上面这一整套前置（复位、读者口径、工具栏归属），只换输入的取法：
    // files/doc-layout 对一份 PDF 只会回'这一格没有对应的读者'那样的 400，而 PDF 的版面只有
    // 浏览器侧的 PDF.js 读得懂。外壳先备好，警告条由读者在读取完成后补（那时才知道哪几页塌了）。
    if (pre.bytes) {
      pre.render(pane, fmLayoutShell(pane, null), { path: st.path, state: st });
      return;
    }
    // 发请求前把当时的 state 抓住：响应回来时若已经换了文件（在弹窗里点了另一份），
    // 就把这一份丢掉——旧文件的版式画在新文件那格，是这一族最难查的症状。
    api('GET', API + '/' + S.worker.id + LAYOUT_API + '?path=' + encodeURIComponent(st.path)).then(function (d) {
      if (dsState() !== st) return;
      fillDocLayout(pane, d);
      // 纸面刚画完就补一次读数：工具栏的按下态（B/I/U 亮不亮）要的是文件里的直接格式，
      // 不补的话第一次点按钮时读数为空，开关一律按'当前是关'取反——已经加粗的段点了反而变细。
      // 只有 docx 有这件事（另两族没有写侧，工具栏也不挂），而且按响应里的 kind 判——
      // 08f 没加载时这一句是空操作，版式预览本身不依赖编辑那一族。
      if (d && d.kind === 'docx' && typeof fmFmtLoadReadout === 'function') fmFmtLoadReadout(st.path);
    }).catch(function (e) {
      if (dsState() !== st) return;
      pane.innerHTML = '';
      var err = document.createElement('div');
      err.className = 'fm-pdf-err';
      err.textContent = (e && e.message) || String(e);
      pane.appendChild(err);
      pane.classList.add('empty');
    });
  }

  /** 按响应里的 kind 换渲染器。返回 Promise（docx 那一路要等浏览器排完页，另两路当场就定）。
   *
   *  三条分支共用同一层壳：警告条（纸面外、缩放层外）＋ .fm-doc-pages（缩放挂在它身上）。
   *  共用而不是各写一遍：那两样与'画的是文档还是表格'无关，抄三份就有了三个会漏改的地方
   *  （20-doc-layout.css 的 .fm-warn-body[hidden] 那条坑就是这么被复制过一次的）。 */
  function fillDocLayout(pane, d) {
    var r = LAYOUT_RENDERERS[d && d.kind];
    if (!r) {
      // 后端发来一个这一层不认识的 kind：不退回 docx 那一版，那等于把 xlsx 摊成一条 Word 纸面。
      pane.innerHTML = '';
      var err = document.createElement('div');
      err.className = 'fm-pdf-err';
      err.textContent = '版式响应里的 kind 是「' + String((d && d.kind) || '（空）')
        + '」，这一格没有对应的渲染器（认得的是 docx / xlsx / pptx / pdf）。';
      pane.appendChild(err);
      pane.classList.add('empty');
      return Promise.resolve();
    }
    // 办公那一面按**这一条响应**再换一次横栏与类名（口径④：走哪条渲染路由由 kind 说了算）。
    // 不等扩展名那一判：这一句在弹窗那一路会自己返回，所以两条宿主共用一条链，不必在这里加分支。
    // 整个响应递过去而不是只递 kind：办公窗那一侧还要接 canPatch（见 15 片那一段）。
    if (typeof officeSyncKind === 'function') officeSyncKind(d);
    // 撤销/重做两枚钮的亮灭由后端两条快照的存亡决定（doc-layout 的响应里一并回了）。
    // 不接的话：上一次会话留下的快照还在盘上，而按钮全灰——用户只能重开一次文件碰运气。
    // 挂在**这一句**上而不是只挂在 docx 那一路的渲染器里：快照是整个文件的字节，与格式无关，
    // xlsx 改一格、pptx 改一段同样撤得回来；只在 docx 那一条上接的效果就是'改完了，钮照旧灰着'。
    if (typeof fmFmtSyncHistory === 'function') fmFmtSyncHistory(d);
    // kind 与扩展名对不上时（改了一份文件的名字又拿到旧响应，或后端那张表被改了）以 kind 为准：
    // 工具栏已经按扩展名挂上，这里摘掉它，否则会出现'表格里挂着一排 Word 按钮'。
    if (r !== LAYOUT_RENDERERS.docx && typeof fmFmtUnmount === 'function') fmFmtUnmount();
    // 每节的版面读数交给 08f 缓存：办公窗'布局'那一页的每一枚控件要指着这一节现在写的量。
    // 挂在这一句上而不是只挂在 08f 的 fmFmtReload 里——初次装载与改完重画两条链都走这一个出口，
    // 少一处缓存的症状是'刚打开文件时那一页全显示缺省，改过一笔之后才忽然对上'。
    if (typeof fmFmtSyncPages === 'function') fmFmtSyncPages(d);
    // 文档默认值那一格交给同一条缓存链：办公窗「设计」那一页每一枚控件要指着 styles.xml 真写的档。
    if (typeof fmFmtSyncDefaults === 'function') fmFmtSyncDefaults(d);
    var pages = fmLayoutShell(pane, d);
    // 画完之后补一次'找回点着的那一枚'：落盘重排走的正是这一条出口，而公式栏若还写着改之前
    // 那一串，它就成了一行假读数（用户照着再按一次回车，会把引擎算出的新值又盖回去）。
    // 两族的分派住在 15 片：这一句在 docx / pdf 那一路是自己返回的（各族先判 kind 与当前那一面）。
    return Promise.resolve(r.render(pane, pages, d)).then(function () {
      if (typeof officeSelRecover === 'function') officeSelRecover();
    });
  }

  /** 那一层共用外壳：把上一条警告摘掉、挂这一条，再把后端那棵 HTML 搬进缩放层。 */
  function fmLayoutShell(pane, d) {
    pane.innerHTML = '';
    // 纸面外再包一层 .fm-doc-pages：缩放（--doc-zoom）挂在它身上，而不是直接挂在纸面上——
    // 纸面是 flex 子项，给它加 zoom 会把**它自己的盒子**一起放大，于是纸一放大就把主区撑破、
    // 底下的状态栏被顶出屏幕。包一层之后被放大的只有一个不参与父布局尺寸计算的块。
    var pages = document.createElement('div');
    pages.className = 'fm-doc-pages';
    fmLayoutSetWarn(pane, d);
    // 后端发的是一整棵 <div class="wp-doc">／.ws-doc／.ws-deck；用 innerHTML 挂进一个自有节点，
    // 而不是把 HTML 串直接怼到 pages 上——那样警告条与正文会在同一次赋值里互相覆盖。
    var wrap = document.createElement('div');
    wrap.innerHTML = (d && d.html) || '';
    while (wrap.firstChild) { pages.appendChild(wrap.firstChild); }
    pane.appendChild(pages);
    return pages;
  }

  /** 挂这一版的版式提示条（没有就整条摘掉）。警告的来源有先后，所以这一格必须可重入：
   *  docx/xlsx/pptx 在响应到达时就有（后端随响应发下），而 PDF 要等浏览器把每一页读完
   *  才知道哪几页塌了——那时外壳早就画完了，只能再补一次。
   *  警告条落在纸面**外面**（.fm-doc-main 里、纸面之前那一格），不放进 pages：
   *  ① 它不是文档内容，跟着纸一起滚走的话，用户看到第 3 页时已经看不见'这一版版式
   *    哪里是猜的'了；② 它在缩放层里就会被一起放大——一句界面上的话没有理由随纸缩放。
   *  每次重挂都先把上一条摘掉：pane.innerHTML='' 清不到兄弟节点，留着就是两条并存。 */
  function fmLayoutSetWarn(pane, d) {
    var oldWarn = dsEl('warn');
    if (oldWarn && oldWarn.parentNode) oldWarn.parentNode.removeChild(oldWarn);
    var note = fmLayoutNotes(d);
    if (!note) return;
    var box = document.createElement('div');
    box.className = 'fm-layout-warn';
    box.id = dsId('warn');
    box.innerHTML = note; // 这一段由 fmLayoutNotes 现造，里头的每条警告已经过 esc()（文件内容只走转义，见那一段）
    // 折叠态是最常见的态（多数文档只有一条提示），所以展开的动作挂在标题那一行上，
    // 点正文不会把面板收掉——那样选中警告文字想复制时就点没了。
    var head = box.querySelector('.fm-warn-head');
    if (head) {
      head.addEventListener('click', function () { fmWarnToggle(box); });
      head.addEventListener('keydown', function (ev) {
        if (ev.key === 'Enter' || ev.key === ' ') { ev.preventDefault(); fmWarnToggle(box); }
      });
    }
    if (pane.parentNode) pane.parentNode.insertBefore(box, pane);
  }

  /** docx 那一版：把纸面复排成 Word 的页，然后交给导航与工具栏。
   *  这一路是唯一'画完还没定形'的：翻页要等字体与首版布局，所以名单与读数都排在 Promise 之后。 */
  function fillDocPaper(pane, pages, d) {
    // 段落样式清单在这一跳交到工具栏（那一枚下拉的选项）。它必须等这一份文件的响应到手再交：
    // 先前打开的那份的清单会列出不存在于这份文件里的样式名。
    if (typeof fmFmtSyncStyles === 'function') fmFmtSyncStyles(d);
    return layoutDocPages(pages).then(function () {
      // 大纲栏要的是**排完页之后**的标题位置：翻页会把标题搬到别的纸上，
      // 排之前量到的位置与排之后不是一回事（点一条会偏几行）。
      // 08g 没加载时这一句是空操作，版式预览本身不依赖导航那一族。
      if (typeof fmNavBuild === 'function') fmNavBuild();
      // 撤销/重做的两枚钮不在这儿接：那一句住在 fillDocLayout 里，三形共用一条出口
      //（快照是整个文件的字节，只在 docx 这一路接的话，另两形改完会照样灰着）。
    });
  }

  // ──── 把一节复排成 Word 那样的页 ────
  //
  // 后端发来的每一节是一张'至少这么高'的纸，内容超了就往下长——那不是 Word 的形状：
  // Word 的封面把标题顶到页中靠的是空行占了真实的行高（行网格把 15pt 空行吸到两格 15.6pt），
  // 目录在第二页靠的是版心装满就翻页。这两件事 Go 侧不做（没有字体度量，算出来的页数是猜的），
  // 浏览器里有真行高，就在这一层做。四条，全部量出来再动手：
  //   ① 行网格：w:docGrid 写了 lines 一族时（data-grid），把每一行的行高上取整到整格，
  //      而文件写了倍数行距（auto 那档）的还要**吸完整格再乘倍数**——数据来自后端发的 data 属性，行高是现量的。
  //   ② 强制翻页：手工分页符（data-page-break / data-page-break-before）是文件里写明的事实。
  //   ③ 自然翻页：块的下缘越过版心，就把它和后面的块搬进新页框（克隆同一枚 section，
  //      页边距与 data 属性随克隆一起走）。表不拆：整张搬去下一页。
  //   ④ 制表位与点线：段里的 <w:tab/> 在后端只是一个空占位（.wp-tab），落点与空隙都在这一层
  //      现量——'跳多远'是字体度量的函数，与行高同一类账（见下面 layoutDocTabs 那一段）。
  // 量不准的不动手：段落里挂着图、各行行高不齐（混字号、上下标），吸线那步就跳过——错的吸线比不吸更假。

  /** 把后端那棵版式 DOM 复排成 Word 那样的页。返回 Promise：在首版真正排出后 resolve，
   *  便于测试与探针 await；生产调用方 fillDocLayout 是 fire-and-forget，不接返回值也行。
   *  测量必须等浏览器把这棵刚插进来的 DOM 排过：字体 descent、inline 行盒的首版布局是异步的，
   *  量早了 offsetTop / Range 量出来全是 0，吸线与翻页都会算错——所以先等字体就绪与图解码，
   *  再双 rAF 等首版落定。 */
  function layoutDocPages(pane) {
    var imgs = pane.querySelectorAll('img');
    var wait = [];
    if (document.fonts && document.fonts.ready) wait.push(document.fonts.ready);
    for (var i = 0; i < imgs.length; i++) {
      if (imgs[i].decode) wait.push(imgs[i].decode().catch(function () {}));
    }
    return Promise.all(wait).then(function () {
      return new Promise(function (resolve) {
        requestAnimationFrame(function () {
          requestAnimationFrame(function () { layoutDocSections(pane); resolve(); });
        });
      });
    });
  }

  function layoutDocSections(pane) {
    // 量之前把显示缩放收回 1，量完还原。翻页判据比的是 offsetTop / offsetHeight 与 computed
    // min-height 三者的**相对大小**，而缩放开着时这几个数未必落在同一个刻度上；
    // 不收回的症状很隐蔽——放大到 150% 之后随手改一处格式，页数就从 21 变成 25，
    // 而'页数'在界面上是状态栏那个数，没人会把它和刚才那次缩放联系起来。
    var zoomPrev = docZoomSuspend();
    var secs = pane.querySelectorAll('.wp-sec');
    for (var i = 0; i < secs.length; i++) {
      var sec = secs[i];
      // offsetTop 要按纸面算，得让纸面自己当定位宿主。
      sec.style.position = 'relative';
      // 制表位排在吸线之前：把跳位推远了可能多出一行，而吸线与翻页吃的都是'这段现在几行'——
      // 先横后竖，否则竖着吸完再改横向，行数就停在旧账上。
      layoutDocTabs(sec);
      var pitch = parseFloat(sec.getAttribute('data-grid'));
      if (pitch > 0) snapDocLines(sec, pitch);
      paginateDocSection(sec);
    }
    // 角标的位置抄在**翻页之后、缩放还原之前**这两格之间：
    // ① 克隆出来的第二页、第三页也要有角标，而它们在这趟循环里还不存在（secs 是动手前拍的快照）；
    // ② 抄的是 computed padding，缩开放着时量到的数已经被放大过一次，
    //    而那条 CSS 又活在被缩放的子树里——两头都乘，角标就会跑出纸外。
    var marked = pane.querySelectorAll('.wp-sec');
    for (var k = 0; k < marked.length; k++) docMarginVars(marked[k]);
    // 批注气泡的纵向落位在**翻页之后**：翻页把整段连同它名下的气泡一起搬进新纸，
    // 翻之前量的 offsetTop 到落定那一刻全错位（与角标那两条同一次序的道理）。
    layoutDocComments(pane);
    docZoomResume(zoomPrev);
  }

  /** 把这一张纸自己的四边页边距抄成四个自定义属性，给 20 那一片的角标定位。
   *  只搬不算：页边距的唯一出处是后端按 sectPr 写下的 inline padding，
   *  这里再 pt→px 换算一遍就是第二把尺子（见 20-doc-layout.css 里那条角标注释）。 */
  function docMarginVars(sec) {
    var cs = getComputedStyle(sec);
    sec.style.setProperty('--pad-t', cs.paddingTop);
    sec.style.setProperty('--pad-r', cs.paddingRight);
    sec.style.setProperty('--pad-b', cs.paddingBottom);
    sec.style.setProperty('--pad-l', cs.paddingLeft);
  }

  /** 批注气泡的避让排布，外加纸面右侧那条空白的预留。
   *
   *  分工照参考侧：内核给「哪一行」，壳负责排气泡（crates/slint-shell/src/main.rs:2582-2693）。
   *  我们这层的「哪一行」只有浏览器量得出（与行网格、翻页、制表位同一族既有裁定），
   *  所以后端只发 data-anchor、气泡宽度与左边线色，纵向落位在这一趟现量。
   *
   *  两枚数都不写死，都从后端发的那一枚元素上抄回来：
   *  · 间距取气泡自己的 margin-left（后端按参考侧的 8pt 发出，见 docx_comments_html.go 的 cmtGapRightPt）；
   *  · 右侧留白取 box.offsetWidth（那是后端发的 260pt 在页面上量出来的像素）。
   *  在 JS 里再写一遍 8 或 260 就是第二把尺子——后端改了数而这里没跟着改时，
   *  页面上只是「气泡离纸面远了一点」，没有任何一条判据会红。
   *
   *  逐页各起一个游标：翻页之后每一张纸是独立的 .wp-sec，气泡跟着它那一段走。
   *  最后一行的气泡越过纸底是允许的（它落在纸与纸之间的桌面上，不压任何正文），
   *  而为了不越过纸底去回压上面的气泡，就会把三条挤成一叠——那更糟。 */
  function layoutDocComments(pane) {
    var doc = pane.querySelector('.wp-doc');
    if (!doc) return;
    if (!pane.querySelectorAll('.wp-cmt-box').length) {
      // 同一块纸面先看带批注的文件、再看没批注的：上一轮那条 padding-right 必须收回 0，
      // 不然一份没有批注的文档会白让出半栏空白。
      doc.style.paddingRight = '';
      return;
    }
    var secs = pane.querySelectorAll('.wp-sec');
    var gutter = 0;
    for (var s = 0; s < secs.length; s++) {
      var boxes = secs[s].querySelectorAll('.wp-cmt-box');
      var prevBottom = -1e9;
      for (var i = 0; i < boxes.length; i++) {
        var box = boxes[i];
        var gap = parseFloat(getComputedStyle(box).marginLeft) || 0;
        // 落点＝开这一串的那一段的上沿（后端把气泡发在它所属的 <p> 里，parentElement 就是那一段；
        // offsetTop 相对的是 .wp-sec——纸面是这棵树里唯一的定位宿主，段与格都不定位）。
        var host = box.parentElement;
        var top = host ? host.offsetTop : 0;
        if (top < prevBottom + gap) top = prevBottom + gap;
        box.style.top = top + 'px';
        prevBottom = top + box.offsetHeight;
        var need = box.offsetWidth + gap * 2;
        if (need > gutter) gutter = need;
      }
    }
    doc.style.paddingRight = Math.ceil(gutter) + 'px';
  }

  /** 量之前把显示缩放收回 1。缩放挂在 纸面那一格（ds('paper')） 的 --doc-zoom 上（见 23-doc-nav.css）。
   *  之所以用自定义属性而不是 style.zoom：同一个属性被'写'与'读'，还原时不会把别的
   *  inline 样式一起抹掉，也不会和 08g 的档位状态分家。 */
  function docZoomSuspend() {
    var paper = dsEl('paper');
    if (!paper) return null;
    var prev = paper.style.getPropertyValue('--doc-zoom');
    if (!prev || prev === '1') return null; // 没缩放过：不动它，省一次重排
    paper.style.setProperty('--doc-zoom', '1');
    return prev;
  }

  function docZoomResume(prev) {
    if (prev == null) return;
    var paper = dsEl('paper');
    if (paper) paper.style.setProperty('--doc-zoom', prev);
  }

  /** 1px = 0.75pt 是 CSS 的规定（96px = 72pt），与屏幕 DPI 无关。 */
  function docPx2pt(px) { return px * 0.75; }

  /** 单行的自然高：Range 量第一行文字自己的行盒（字体 ascent＋descent——与 Word 算自然行高同一口径）。
   *  各行不齐（混字号、上下标、换行样式不同）就回 0——CSS 只能给整段一个 line-height，
   *  吸错一行比少吸一行假得多。
   *  不能用 getComputedStyle().lineHeight：'normal' 在 Chrome 里算出来就是字符串 "normal"，parseFloat 直接 NaN。 */
  function docLineH(el) {
    var rng = document.createRange();
    rng.selectNodeContents(el);
    var rects = rng.getClientRects();
    var first = 0;
    for (var i = 0; i < rects.length; i++) {
      var h = rects[i].height;
      if (!(h > 0)) continue;
      if (!first) { first = h; continue; }
      if (Math.abs(h - first) > 0.5) return 0;
    }
    return first;
  }

  /** 一行占几格：整格数下限 1、上限一万，行高＝格数 × 间距 × 倍数。
   *  次序是**先吸整格再乘倍数**（wordcraft crates/layout/src/para.rs:1902 那条
   *  (Multiple(m), Some(g)) => snap_height(natural) * m）——先乘后吸是另一个数，而 Word 报的
   *  是 1.5 × 15.6 = 23.4pt。减 0.001 是那一族的贴线容差（正好落在格线上不多吸一格）。 */
  function gridLinePt(natPt, pitch, m) {
    if (!(natPt > 0) || !(pitch > 0) || !(m > 0)) return 0;
    var cells = Math.min(10000, Math.max(1, Math.ceil(natPt / pitch - 0.001)));
    return cells * pitch * m;
  }

  /** 文件写的行距是不是'倍数'那一档：只有无单位的那串才是（auto 那档出口发的是裸倍数）。
   *  不是倍数（含带单位的 atLeast/exact 磅值）回 -1——固定行距本就不跟网格走。 */
  function docLineMult(v) {
    if (!v || !/^([0-9]+\.?[0-9]*|\.[0-9]+)$/.test(v)) return -1;
    var m = parseFloat(v);
    return m > 0 ? m : -1;
  }

  function snapDocLines(root, pitch) {
    var ps = root.querySelectorAll('p');
    var cand = [];
    for (var i = 0; i < ps.length; i++) {
      var el = ps[i];
      // 页眉页脚里的段是另一套行高语境（字数少、定位在边距区），不跟正文一起吸行网格，
      // 否则会把抬头/页码的空行吸出奇怪的高。
      var par = el.parentNode;
      if (par && par.classList && par.classList.contains('wp-hf')) continue;
      // 显式声明不吸网格的（w:snapToGrid val=0，出口发 data-nosnap）听段自己的。
      if (el.getAttribute('data-nosnap')) continue;
      if (el.querySelector('img')) continue;
      // 文件写的行距：无单位那串是倍数（auto 那档），带单位的（atLeast/exact 落的磅值）本就不跟网格走。
      var base = el.style.lineHeight;
      var m = base ? docLineMult(base) : 1;
      if (m <= 0) continue;
      cand.push({ el: el, m: m, base: base, h0: docLineH(el) });
    }
    // 四趟而不是逐段一趟：收（只读）→ 待量的收回 normal（只写）→ 量自然行高（只读）→ 落值（只写）。
    // 逐段'写→读'每次都强制一次同步布局，七百段的文档就是七百趟；这里全程只重排两次。
    for (i = 0; i < cand.length; i++) {
      if (cand[i].base) cand[i].el.style.lineHeight = 'normal';
    }
    for (i = 0; i < cand.length; i++) {
      cand[i].nat = docLineH(cand[i].el);
    }
    for (i = 0; i < cand.length; i++) {
      var c = cand[i];
      var v = gridLinePt(docPx2pt(c.nat), pitch, c.m);
      // 只许变高：吸线是为了贴上 Word 的网格，把文件自己写的行距压回去就是替作者改版式。
      if (c.nat > 0 && v > docPx2pt(c.h0)) {
        c.el.style.lineHeight = v + 'pt';
      } else if (c.base) {
        c.el.style.lineHeight = c.base;
      } else {
        c.el.style.lineHeight = '';
      }
    }
  }

  // ──── 目录那一行的落点与点线 ────
  //
  // 后端只递两份事实：data-tabs 是'可以落到哪儿'（沿样式链累加完的落点表，位置按磅、
  // 已按位置升序），段里的 .wp-tab 是'真的跳了一次'（零宽空串，排在第几个 run 之前由
  // 偏移量定）。'第 k 次跳落到哪一枚位上、空隙里填几枚点'只能在这里量：这三件事全是
  // 字体度量的函数，Go 里没有字体——与行网格、翻页同一分工。
  //
  // 一趟三段，全部量出来再动手（与 paginateDocSection 的'先量后搬'同一条理由）：
  //   ① 占位全部收回零宽、点数清空（重画才幂等：改一次格式就重排一次，不复位的话点线一次比一次长）；
  //      然后读每一枚的 x 与它后面那段的宽度，都相对**版心左缘**——落点表也是这一根轴（见 spi.TabStop）。
  //   ② 按 next_tab 的判据给每一枚定落点，再按对齐档算那段该推到哪儿；
  //   ③ 写宽度、按空隙数着填前导。
  // 落点是**累计**推进的：第 k 枚的 x 要加上前 k-1 枚刚写下的宽度，而量到的是零宽状态的 x。
  // 量不准的不动手（沿用 snapDocLines 那条）：某一段跨行了就没法把它贴到右边缘上，
  // 这时只按左落点推——错的贴齐比不贴更像排错了版式。

  function layoutDocTabs(sec) {
    var ps = sec.querySelectorAll('p');
    for (var i = 0; i < ps.length; i++) {
      if (ps[i].querySelector('.wp-tab')) fillTabRow(sec, ps[i]);
    }
  }

  /** data-tabs → 落点表。串是后端手拼的封闭取值（位置,对齐,前导；枚之间分号），
   *  这里只做拆分与数值闸：读不出位置的这一枚整条丢掉，位置是落点的唯一依据。 */
  function parseTabStops(v) {
    var out = [];
    if (!v) return out;
    var parts = v.split(';');
    for (var i = 0; i < parts.length; i++) {
      var f = parts[i].split(',');
      if (f.length < 2) continue;
      var pos = parseFloat(f[0]);
      if (!(pos >= 0)) continue;
      out.push({ posPt: pos, align: f[1], leader: f.length > 2 ? f[2] : '' });
    }
    return out;
  }

  /** 下一次跳的落点，三条判据与 wordcraft 的 next_tab 同序（crates/layout/src/para.rs:1519-1533）：
   *  显式制表位里位置**大于当前 x** 的第一枚 → 没有了就落到缺省格线上。
   *  两处按现有的信息偏：hanging 缩进那枚隐式位还没接（只影响'挂着列表又没写制表位'那格）；
   *  缺省格线的 w:defaultTabStop 没读，按 Word 内置的 36pt（0.5 英寸）落——这一条由读数的警告点名。 */
  function nextTabStop(stops, xPx) {
    var xpt = docPx2pt(xPx);
    for (var i = 0; i < stops.length; i++) {
      if (stops[i].posPt > xpt + 0.01) return stops[i];
    }
    var d = 36;
    return { posPt: (Math.floor((xpt + 0.01) / d) + 1) * d, align: 'left', leader: '' };
  }

  /** 版心左缘在客户坐标里的位置：纸的左边缘＋左边距。落点表与量到的 x 都减到这一根轴上，
   *  于是段的缩进（margin-left）、首行缩进（text-indent）与居中全都自动跟着走——
   *  Word 的标尺本来就是这个刻度，页眉页脚也落在同一个左缘上（那两条内边距在 Go 侧按本节页边距套好）。 */
  function docColLeftPx(sec) {
    var cs = getComputedStyle(sec);
    return sec.getBoundingClientRect().left + (parseFloat(cs.paddingLeft) || 0);
  }

  function fillTabRow(sec, para) {
    var marks = [];
    for (var i = 0; i < para.children.length; i++) {
      var c = para.children[i];
      if (c.classList && c.classList.contains('wp-tab')) marks.push(c);
    }
    if (!marks.length) return;
    var stops = parseTabStops(para.getAttribute('data-tabs'));
    var colLeft = docColLeftPx(sec);
    for (i = 0; i < marks.length; i++) {
      marks[i].style.width = '0px';
      marks[i].textContent = '';
    }
    var xs = [], boxes = [], segs = [];
    for (i = 0; i < marks.length; i++) {
      var r = marks[i].getBoundingClientRect();
      xs.push(r.left - colLeft);
      boxes.push(r);
    }
    for (i = 0; i < marks.length; i++) {
      if (i + 1 < marks.length) {
        segs.push(sameDocRow(boxes[i], boxes[i + 1]) ? Math.max(0, xs[i + 1] - xs[i]) : -1);
      } else {
        segs.push(docTailWidth(para, marks[i], boxes[i]));
      }
    }
    var adv = {}; // 前导字符的单枚宽度，按字符在这一段里量一次
    var delta = 0;
    for (i = 0; i < marks.length; i++) {
      var x = xs[i] + delta;
      var st = nextTabStop(stops, x);
      var stopPx = st.posPt * (1 / 0.75); // pt→px：1px＝0.75pt，与 docPx2pt 互逆
      var seg = segs[i] > 0 ? segs[i] : 0;
      var gap = stopPx - x;
      if (st.align === 'right' || st.align === 'decimal') gap = stopPx - seg - x;
      else if (st.align === 'center') gap = stopPx - seg / 2 - x;
      // decimal 与 right 同一条：CSS 里没有'按小数点对齐'这个形状，把右缘贴到位上
      // 是最接近的现有形状（目录与索引里那一段本来就是数字）。bar 与认不出的档走 left 那条。
      if (!(gap > 0)) gap = 0;
      marks[i].style.width = gap + 'px';
      if (st.leader && gap > 0) {
        var ch = tabLeaderChar(st.leader);
        if (!(adv[ch] > 0)) adv[ch] = leaderAdvance(para, ch);
        var n = Math.ceil(gap / adv[ch]) + 1;
        var s = '';
        for (var k = 0; k < n; k++) s += ch;
        marks[i].textContent = s;
      }
      delta += gap;
    }
  }

  /** 竖直投影重叠＝同一行。同一行的两个盒 top 未必相等（字号不同时基线共而顶不共），
   *  所以判重叠而不是比 top。 */
  function sameDocRow(a, b) { return a.bottom > b.top && b.bottom > a.top; }

  /** 最后一枚跳位之后那一段的宽度：Range 量占位之后到段尾。跨行就回 -1（量不出'那一段'的右缘）。
   *  零宽的框不算内容：它们是刚被我们收回零宽的占位与被折叠的空白。 */
  function docTailWidth(para, mark, row) {
    var idx = -1;
    for (var i = 0; i < para.childNodes.length; i++) {
      if (para.childNodes[i] === mark) { idx = i; break; }
    }
    if (idx < 0) return -1;
    var rng = document.createRange();
    rng.setStart(para, idx + 1);
    rng.setEnd(para, para.childNodes.length);
    var rs = rng.getClientRects();
    var left = Infinity, right = -Infinity;
    for (var j = 0; j < rs.length; j++) {
      if (!(rs[j].width > 0)) continue;
      if (!sameDocRow(rs[j], row)) return -1;
      if (rs[j].left < left) left = rs[j].left;
      if (rs[j].right > right) right = rs[j].right;
    }
    return right > left ? right - left : -1;
  }

  // 四枚前导字符。取值表在 Go 侧已经收成这五个词（docx_tabs.go 的 tabLeaderOf），
  // heavy 归 underscore 那一条近似也在那一处做完，这里只负责画。
  function tabLeaderChar(leader) {
    if (leader === 'hyphen') return '-';
    if (leader === 'underscore') return '_';
    if (leader === 'middleDot') return '·';
    return '.';
  }

  /** 前导字符的单枚宽度：在段内插一枚十个字的探针量完就摘。
   *  必须挂在段上而不是别处——点线的疏密跟着这一段的字号与字体走，
   *  探针换宿主就换了一套度量，数出来的枚数会差出一截。 */
  function leaderAdvance(para, ch) {
    var probe = document.createElement('span');
    probe.setAttribute('style', 'display:inline-block;white-space:nowrap');
    var s = '';
    for (var i = 0; i < 10; i++) s += ch;
    probe.textContent = s;
    para.appendChild(probe);
    var w = probe.getBoundingClientRect().width / 10;
    probe.parentNode.removeChild(probe);
    return w > 0 ? w : 4;
  }

  // 翻页：把一节按'版心装满'切成若干张同样大小的纸。
  //
  // 这里是**迭代 + 克隆骨架**而不是就地递归：每一轮造一张新纸（cloneNode(false) 带上属性
  // 与页眉页脚），再把旧纸里'越出版心、且不是页首块'的那批块整批搬过去。这样每一轮
  // 都有实打实的进展，不存在旧实现那种'新纸还没填就递归进去'的中间态——
  // 那正是上一次把 21 页切成 302 页的根因（递归进的空纸立刻判出 0 块、直接返回、白切一张）。
  //
  // 先量后搬：切割点是在**旧纸**上量出来的（块还没挪窝，offsetTop 是准的）；
  // 定好 cut 之后才一次搬走 cut..末尾。搬一块量一次会让后面块的 offsetTop 跟着回缩，判据飘。
  //
  // 页首块不搬：搬到新纸上它还是第一块，会无限切。判据从第二块起，与旧实现同一条。
  function paginateDocSection(sec) {
    var pv = sec.parentNode;
    var cur = sec;
    var guard = 0;
    while (cur && guard++ < 2000) {
      var np = splitOnceFromFront(cur);
      if (!np) return; // 这一节已装得下，排完
      pv.insertBefore(np, cur.nextSibling);
      cur = np;
    }
  }

  // 跨 bundle 出口（2026-10-27 模板预览第一次用）：同一套翻页要在**另一份文档**里跑
  // （模板预览那枚 iframe 是一份独立 document，它的调用方住在 agentloop 那个 bundle 里），
  // 两个 IIFE 够不着彼此的内部函数。在这里只开一枚钥匙，不再复制一份算法——
  // 复制出去的就是两份算法，一边改了另一边必漂，而"文档该在第几行断开"的答案只能有一个。
  window.mowenPaginateDocSection = paginateDocSection;

  // splitOnceFromFront 在 sec 之后造一张新纸，把'越出版心、且不是页首块'的那批块搬过去。
  // 没有可搬的块就返回 null。返回的新纸已经挂好页眉页脚。
  function splitOnceFromFront(sec) {
    sec.style.position = 'relative'; // 让子块的 offsetTop 以纸面为原点，翻页才量得准
    var cs = getComputedStyle(sec);
    // 版心高度必须用'设计页高'：min-height 是地板不是天花板，内容一多元素自己就长高，
    // 拿 clientHeight 当上限等于'永远不翻页'——整本文档会被塞进一张无限长的纸。
    // 用 computed 的 min-height（已是 px，1pt=1.333px）当纸高；data-page-h 发的是 pt，兜底除以 0.75。
    var pageHPx = parseFloat(cs.minHeight) || (parseFloat(sec.getAttribute('data-page-h')) / 0.75);
    var contentHpx = pageHPx - parseFloat(cs.paddingTop) - parseFloat(cs.paddingBottom);
    // 翻页阈值要用'绝对坐标'：子块的 offsetTop 是从纸面边框（含 padding-top）算起的，
    // 所以版心下缘＝ padding-top ＋ 版心高。漏加这截 padding-top，阈值整体偏上，
    // 封面那几枚空行就被误判溢出、整页标题被挤到下一页。
    var threshold = parseFloat(cs.paddingTop) + contentHpx;

    // 正文块＝除页眉页脚之外的直接元素子节点（页眉页脚绝对定位在边距区，不进翻页流）。
    var blocks = [];
    for (var i = 0; i < sec.childNodes.length; i++) {
      var n = sec.childNodes[i];
      if (n.nodeType !== 1) continue;
      if (n.classList && n.classList.contains('wp-hf')) continue;
      blocks.push(n);
    }
    if (blocks.length <= 1) return null; // 只有一块（或没有）：再切也切不动

    // 找切割点 cut：从第 2 块起，第一个'下缘越出版心'或'自带段前分页'的块。
    // 强制分页（data-page-break-before）优先于高度：文件里写明的翻页不商量。
    var cut = -1;
    var breakAfter = false;
    for (var j = 0; j < blocks.length; j++) {
      var el = blocks[j];
      var forced = breakAfter || el.getAttribute('data-page-break-before') === '1';
      breakAfter = el.getAttribute('data-page-break') === '1';
      if (j === 0) continue; // 页首块不搬
      if (forced || el.offsetTop + el.offsetHeight > threshold + 0.5) { cut = j; break; }
    }
    if (cut < 0) return null; // 全部装得下

    // 造新纸：属性随 clone 走（纸尺寸/边距/data-grid 全在属性上），页眉页脚深拷一份，
    // 否则只有第一页有抬头/页码。两条路都是'复制'，不牵动旧纸。
    var np = sec.cloneNode(false);
    np.style.position = 'relative'; // 克隆体也得是定位宿主，否则 offsetTop 量错、新纸不再翻
    var hfs = sec.querySelectorAll(':scope > .wp-hf');
    for (var k = 0; k < hfs.length; k++) np.appendChild(hfs[k].cloneNode(true));
    // 把 cut 起的块整批搬进新纸（appendChild 即从旧纸摘除）。
    for (var m = cut; m < blocks.length; m++) np.appendChild(blocks[m]);
    return np;
  }

  /** 警告条的正文：折叠时只有一行（条数 + 第一条的抬头），展开才逐条列。
   *
   *  为什么默认折叠：提示条数是不定的，展开态实测能占掉六行——而它压的是纸面，
   *  一进版式页就先看见半屏警告、要往下才能看到文档，那顺序是反的。
   *  折叠行里仍留着'（N 条）'与第一条的抬头：只印一个'版式提示'而把内容全藏在
   *  点击之后的话，'有几条、严不严重'就无从判断，等于把话说了一半。
   *
   *  这一格不再自己补一句'表格是摊开的'——那一版视图确实只按段落画，而现在表格、图片、链接
   *  都按读数画出来了，那句话就成了假的限制。限制由后端按实际发生的说（哪张图没内联、
   *  哪张表退回段落），这一层不凭空承诺也不凭空认栽。 */
  function fmLayoutNotes(d) {
    var out = [];
    var ws = (d && d.warnings) || [];
    for (var i = 0; i < ws.length; i++) { out.push(esc(ws[i])); }
    if (!out.length) return '';
    return '<div class="fm-warn-head" role="button" tabindex="0" aria-expanded="false">'
      + '<span class="fm-warn-chev">▸</span>版式提示（' + out.length + ' 条）'
      + '<span class="fm-warn-first">· ' + fmWarnPlain(ws[0]) + '</span>'
      + '</div>'
      + '<div class="fm-warn-body" hidden>'
      + out.map(function (w) { return '<div>· ' + w + '</div>'; }).join('')
      + '</div>';
  }

  /** 警告文字里的标签要去掉才能放进那一行折叠标题（后端发的是带 <b>/<code> 的富文本）。
   *  先去标签再转义：反过来会把标签自己转义成可见的 &lt;b&gt;。 */
  function fmWarnPlain(s) {
    return esc(String(s == null ? '' : s).replace(/<[^>]*>/g, ''));
  }

  /** 展开 / 收起警告条。body 的 hidden 属性是唯一的状态——不另存一份布尔，
   *  两份状态总有对不上的那天（比如重画后 body 是新的、布尔还是旧的）。 */
  function fmWarnToggle(box) {
    var head = box.querySelector('.fm-warn-head');
    var body = box.querySelector('.fm-warn-body');
    if (!head || !body) return;
    var open = body.hasAttribute('hidden');
    if (open) { body.removeAttribute('hidden'); } else { body.setAttribute('hidden', ''); }
    head.setAttribute('aria-expanded', open ? 'true' : 'false');
    var chev = head.querySelector('.fm-warn-chev');
    if (chev) chev.textContent = open ? '▾' : '▸';
  }
