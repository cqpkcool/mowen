  // ==================================================== 版式那格的 PDF 读者（files/pdf 的字节 + 浏览器侧 PDF.js）
  //
  // 2026-10-15 这一族整批改形。原先 PDF 住在「预览」那一格，自己挂一条只有四枚按钮的小工具条，
  // 而 renderPage 里是 `pages.innerHTML=''; pages.appendChild(canvas)` —— 纸上永远只有**一页**，
  // 于是「划不动翻页」：能滚的距离就是当前那一页的下半截（本机量到 253px），滚轮、拖拽、PageDown
  // 全都无处可去；文字层一枚都没建，所以选中得 0 个字；「版式」页签对 .pdf 是藏着的。
  //
  // 现在它走 08e 那张渲染器表的 pdf 那一条：同一个「版式」页签、同一层外壳（缩放层＋警告条）、
  // 同一族导航（左名单、状态栏「第 N 页 / 共 M 页」、缩放旋钮、工具栏上的查找）。
  // 它是这一族里唯一「后端不画、浏览器画」的读者：files/pdf 只原样递字节（30MB 闸），
  // Go 侧没有任何东西能替它排一页——版面只有 PDF.js 读得懂。
  //
  // 四条口径，全部拿 121 页 / 9.8MB 的真文件在真 Chromium（1400×900）上量出来，不是估的：
  //   ① 占位一次全铺：逐页 getViewport(scale:1) 合计 11ms。纸的总高度当场定下来，
  //      于是滚动条、「第几页」与「共几页」都有一份真实的可滚距离，塌着的页没有藏身处。
  //   ② 画布懒画并回收：单页 render ≈18ms，121 页全画 ≈2.2 秒 + 数百 MB 像素缓冲。
  //      所以只有进到纸口附近那几页才出像素，离开视野（≥3 屏）就把 canvas 归零交还内存。
  //   ③ 文字层一次全建：逐页 getTextContent 合计 158ms（8283 条 span / 52120 字 / 0 空页），
  //      整篇建完 422ms。有了它，字数与查找都能复用 08g 那一条**读纸面文本节点**的实现，
  //      不必为 PDF 另开一条「问后端要一遍正文」的尺子（files/doc 那份 Markdown 与纸上画出的字
  //      会在分页、连字上分家，症状是「明明页面上有，却说找不到」）；选中复制也是真的。
  //   ④ 缩略图懒画：121 枚一次铺满要 2344ms，比整篇文字层贵五倍——所以「哪一行进了视野」
  //      交给 08g 那台名单观察器，「怎么画这一枚」留在这儿，画过不再画。
  //
  // 缩放只动一个属性（--doc-zoom，见 08g 顶部第 ③ 条）。页面盒子与文字层随 .fm-doc-pages 的 zoom
  // 一起放大（百分比定位 + 整层乘算，天生对齐），而 canvas 是位图：zoom 之后必须按
  // fit×zoom×dpr **重出像素缓冲**才不糊，样式尺寸不动（布局于是完全不重排）。
  // 这件事由 fmNavOnZoom 那条钩子触发——只有「像素是自己出的」这一位需要它。

  var FM_PDF_THUMB_W = 54;   // 名单里那枚缩略图的宽（栏宽 208px，减内距后还剩一条能点、能读「第 N 页」的空档）
  var FM_PDF_WARN_MAX = 12;  // 提示条最多点名几页，剩下的并成一句（见 fmPdfWarn）

  /** 这一次读取的全部家当。换文件／关窗时整块丢掉（fmPdfRelease），不留在下一份上。
   *  run 是「哪一次读取还算数」的身份证：每一步 await 之后都问一次 fmPdfLive（见那一条）。 */
  var FmPdf = {
    run: null,     // 当前生效的那一次读取（{state,pane,pages,dead}）
    lib: null,     // window.pdfjsLib
    task: null,    // getDocument 的 loadingTask（destroy 用它收 worker）
    doc: null,     // PDFDocumentProxy
    pages: [],     // [{no,w,h,box,canvas,layer,visible,drawn,queued,task,fail}]
    view: null,    // 纸面的观察器（口径 ② 的执行者）
    queue: [],     // 等着出像素的活（页面与缩略图共用一台泵，见 fmPdfPump）
    busy: false,
    fit: 1,        // 把最宽的一页放进纸口所需的比例（100% 档；≤1，从不替文件放大）
    zoom: 1,       // 上一次出像素时用的缩放档（与 08g 的 FmNavState.zoom 同值）
    warned: -1,    // 已经挂进提示条的失败页数（-1＝还没挂过）
  };

  /** 打开一份 PDF：入口只把弹窗开到「版式」那一格，画纸的活全在 fillDocPdf。
   *  先立 FileModal.state 再切页签——switchTab 的判据读的就是 state.path（版式页签只给有读者的文件放行）。 */
  function openDocument(path) {
    if (!S.worker) return;
    var name = String(path || '').split('/').pop();
    $('#fmName').textContent = name;
    FileModal.state = { name: name, path: path, editable: false, binary: true, doc: true };
    var ta = $('#fmTextarea');
    // 「源码」那一格给一句实话：PDF 的正文是排好版的字形序列，这里没有可编辑的文本。
    ta.value = '（PDF：文字排在页面上，没有可编辑的文本正文。要读要找请留在「版式」这一格，选中即可复制。）';
    ta.readOnly = true;
    FileModal.updateLineNumbers();
    $('#fmSave').style.display = 'none';
    $('#fileModal').classList.add('active');
    FileModal.switchTab('layout');
  }

  /** PDF 这一格的工具栏：只有查找那一组。
   *
   *  为什么不借 08f 那条 ribbon：Word 那排钮每一件都对应一个**能落盘的字段**（w:b / w:jc / w:ind…），
   *  而 PDF 在这格里没有任何写侧——照搬过来就是一排「按得动、什么都不做」的假旋钮
   *  （Word 预览 ribbon 化那条裁定的同一条口径：只画发得出字段的钮）。
   *  查找是纯读侧的（只在纸面上描痕、一个字节都不落盘），所以它是这条工具栏上唯一说得真话的控件。 */
  function fmPdfBar() {
    var bar = dsEl('bar'); // 这一条挂在「当前那张面」的工具栏位上，不写死弹窗那枚 id
    if (!bar) return;
    bar.hidden = false; // 上一份若是 docx，这条被 fmFmtMount 挂着；若是 xlsx/pptx，它被 fmFmtUnmount 摘下了
    // 静态 HTML 里那句 aria-label 写的是「Word 版式编辑工具栏」——挂在一份 PDF 上就是句假话。
    // 换回 Word 那一句的事交给 fmFmtMount（Word 那一路每次都重建整条工具栏，那才是它自己的出处）。
    bar.setAttribute('aria-label', 'PDF 阅读工具栏');
    bar.innerHTML = '';
    // 08g 没加载时整组缺席，而不是摆一枚按下去不动的框子（与 08f 同一条纪律）。
    if (typeof fmFindControl !== 'function') return;
    var tail = document.createElement('div');
    tail.className = 'fm-fmt-tail';
    tail.appendChild(fmFindControl());
    bar.appendChild(tail);
  }

  /** 取原样字节。每次都重新取、不缓存——与 08e 口径 ② 同一条理由：模型重新生成一份 PDF 之后
   *  这一格必须能照出新样子，而缓存换来的那点省，症状是「明明重新生成了，预览还是旧的」。
   *  后端只在「是 PDF 且 ≤30MB」时回 200 + application/pdf，其余回 400 带 JSON（话由它说，这里原样递）。 */
  function pdfBytesOf(path) {
    return fetch(API + '/' + S.worker.id + '/files/pdf?path=' + encodeURIComponent(path))
      .then(function (resp) {
        var ct = resp.headers.get('Content-Type') || '';
        if (resp.status === 200 && ct.indexOf('application/pdf') >= 0) return resp.arrayBuffer();
        return resp.json().catch(function () { return {}; }).then(function (j) {
          throw new Error((j && j.message) || ('文档加载失败（HTTP ' + resp.status + '）'));
        });
      });
  }

  /** 懒加载 vendor/pdfjs（UMD → window.pdfjsLib），并设置 worker 路径。 */
  function ensurePdfJs() {
    return new Promise(function (resolve, reject) {
      if (window.pdfjsLib) { resolve(window.pdfjsLib); return; }
      var s = document.createElement('script');
      s.src = 'vendor/pdfjs/pdf.min.js?v=20261009v4';
      s.onload = function () {
        if (!window.pdfjsLib) { reject(new Error('pdf.min.js 已加载但不含 pdfjsLib')); return; }
        window.pdfjsLib.GlobalWorkerOptions.workerSrc = 'vendor/pdfjs/pdf.worker.min.js?v=20261009v4';
        resolve(window.pdfjsLib);
      };
      s.onerror = function () { reject(new Error('pdf.min.js 加载失败')); };
      document.head.appendChild(s);
    });
  }

  /** 版式那格的 PDF 读者。pane＝纸面（唯一滚动容器），pagesEl＝08e 备好的缩放层，ctx＝{path,state}。
   *  返回 Promise，但调用方不接：画布与缩略图还在懒画，把它们等进返回值里，这一格会在滚到
   *  第 121 页之前一直「没读完」。resolve 的时刻＝整篇文字层建完（口径 ③），那时字数与查找才作数。 */
  function fillDocPdf(pane, pagesEl, ctx) {
    fmPdfReset(); // 上一份 PDF 的观察器、像素缓冲与 worker 整块交还（换成别的读者时同样由 close 走到这）
    var run = { state: ctx.state, pane: pane, pages: pagesEl, dead: false };
    FmPdf.run = run;
    pagesEl.innerHTML = '';
    var tip = document.createElement('div');
    tip.className = 'fm-pdf-loading';
    // 这一句是必需的：openDocLayout 那条「正在读版式…」在 fmLayoutShell 清空纸面时就被擦掉了
    // （字节这一路的外壳是当场备好的，不等响应），不补的话等待期是一块纯黑的空白。
    tip.textContent = '正在读 PDF…';
    pagesEl.appendChild(tip);
    return Promise.all([pdfBytesOf(ctx.path), ensurePdfJs()])
      .then(function (r) {
        if (!fmPdfLive(run)) return null;
        FmPdf.lib = r[1];
        FmPdf.task = r[1].getDocument({ data: r[0] });
        return FmPdf.task.promise;
      })
      .then(function (doc) {
        if (!doc) return null;
        if (!fmPdfLive(run)) { fmPdfRelease(run); return null; }
        FmPdf.doc = doc;
        return fmPdfMeasure(doc);
      })
      .then(function (pages) {
        if (!pages) return null;
        if (!fmPdfLive(run)) { fmPdfRelease(run); return null; }
        FmPdf.pages = pages;
        fmPdfBoxes(run, pages);
        // 名单与状态栏那两个读数在这儿就交出去（口径 ①）：它们只依赖页面盒子，不等文字层。
        fmNavSetList(fmPdfItems(pages, run), pages.length);
        fmNavOnZoom(function (z) { fmPdfZoom(z, run); });
        fmPdfPump(run);
        return fmPdfAllText(pages, run);
      })
      .then(function () {
        if (!fmPdfLive(run)) return null;
        fmNavCountWords(); // 文字层建完才有真字数（口径 ③）
        fmPdfWarn(run);
        return null;
      })
      .catch(function (e) {
        if (!fmPdfLive(run)) return; // 已经换了文件/关了窗：这句错话说给谁听都不算数
        fmPdfRelease(run);
        pane.innerHTML = '';
        var err = document.createElement('div');
        err.className = 'fm-pdf-err';
        err.textContent = (e && e.message) || String(e);
        pane.appendChild(err);
        pane.classList.add('empty');
      });
  }

  /** 这一次读取还算不算数：换了文件（state 已换）、关了窗（纸面已脱离文档）、或已经被交还。
   *  每一步 await 之后都要问——旧文件的页画在新文件那一格里，是这一族最难归因的症状（08e 同一条）。 */
  function fmPdfLive(run) {
    return !!run && !run.dead && FmPdf.run === run
      && FileModal.state === run.state && run.pages.isConnected;
  }

  /** 逐页量尺寸（口径 ①）。scale:1 就是文件里的真实尺寸（72dpi 的 CSS 像素）。
   *  一页一页串着问而不是 Promise.all：getViewport 便宜，但 121 张 Proxy 同时挂在 worker 上
   *  换不来任何东西，而串行这一条让「量到第几页」在探针里可读。 */
  function fmPdfMeasure(doc) {
    var pages = [];
    function step(n) {
      if (n > doc.numPages) return Promise.resolve(pages);
      return doc.getPage(n).then(function (page) {
        var v = page.getViewport({ scale: 1 });
        pages.push(fmPdfPage(n, v.width, v.height));
        return step(n + 1);
      }, function (e) {
        // 单页量不出尺寸（那一页的对象坏了）：留一枚占位并把原因记在这一页上，
        // 而不是让整格报错——「21 页里第 7 页读不出」与「这份 PDF 打不开」是两句不同的话。
        // 尺寸照上一页抄（同一份文件通常同一套纸），这一页于是画不出但会占着它的位置。
        var last = pages[pages.length - 1];
        var p = fmPdfPage(n, last ? last.w : 595, last ? last.h : 842);
        p.fail = '第 ' + n + ' 页读不出来：' + ((e && e.message) || String(e));
        pages.push(p);
        return step(n + 1);
      });
    }
    return step(1);
  }

  function fmPdfPage(no, w, h) {
    return { no: no, w: w, h: h, visible: false, drawn: false, queued: false, task: null, fail: '' };
  }

  /** 一次全铺占位（口径 ①）＋把观察器架起来（口径 ②）。
   *  一页＝一枚 .wp-pdf-page：盒子（inline 宽高等文件的尺寸×fit）＋一张画布的位＋一层文字。 */
  function fmPdfBoxes(run, pages) {
    run.pages.innerHTML = '';
    var root = document.createElement('div');
    root.className = 'wp-pdf-doc';
    run.pages.appendChild(root);
    FmPdf.fit = fmPdfFit(root, pages);
    FmPdf.zoom = 1; // 读到这一步时缩放必然是 100%（openDocLayout 在这之前刚 fmNavReset 过）
    var paper = fmNavPaper();
    FmPdf.view = new IntersectionObserver(function (es) { fmPdfOnView(es, run); },
      { root: paper, rootMargin: '300% 0px' }); // 前后各多备三屏：滚得再快也总是先看见纸，而不是白块
    for (var i = 0; i < pages.length; i++) {
      var p = pages[i];
      var box = document.createElement('div');
      box.className = 'wp-pdf-page';
      box.setAttribute('data-page', String(p.no));
      // 页号住在盒子上（与 pptx 的 data-slide 同一条理由）：状态栏那句「第 N 页」报的是文件的号，
      // 而 08g 只从表里取属性名（nav.num），两边靠的是同一个名字，不是各抄一遍。
      box.style.width = Math.round(p.w * FmPdf.fit) + 'px';
      box.style.height = Math.round(p.h * FmPdf.fit) + 'px';
      // --scale-factor 必须与递给 renderTextLayer 的 viewport.scale 同值：PDF.js 按它生成每条文字的
      // left/top/font-size（calc(var(--scale-factor)*Npx)）。不一致时它当场 console.error，
      // 而屏幕上的症状是「选中的位置与看到的字差一截」。缩放不动它——zoom 是整层一起乘的。
      box.style.setProperty('--scale-factor', String(FmPdf.fit));
      var cv = document.createElement('canvas');
      cv.className = 'wp-pdf-canvas';
      var layer = document.createElement('div');
      layer.className = 'textLayer';
      box.appendChild(cv);
      box.appendChild(layer);
      root.appendChild(box);
      p.box = box; p.canvas = cv; p.layer = layer;
      box._fmPdfIdx = i;
      FmPdf.view.observe(box);
    }
  }

  /** 一页能占多宽：纸口的可用宽度 ÷ 最宽的那一页，且从不放大（fit ≤ 1）。
   *  减掉的部分全部**量**出来而不是抄进来：纸面的内距、那一列的内距、竖滚动条的宽——
   *  抄了就有第二个出处，而 CSS 改一个数之后症状是 100% 档上凭空多出一条横向滚动条。 */
  function fmPdfFit(root, pages) {
    var paper = fmNavPaper();
    if (!paper) return 1;
    var pad = fmPdfPadOf(paper) + fmPdfPadOf(root) + fmPdfScrollbar();
    var avail = paper.clientWidth - pad;
    var maxW = 0;
    for (var i = 0; i < pages.length; i++) if (pages[i].w > maxW) maxW = pages[i].w;
    if (maxW <= 0 || avail <= 0) return 1;
    return Math.min(1, avail / maxW);
  }

  function fmPdfPadOf(el) {
    var cs = window.getComputedStyle(el);
    return (parseFloat(cs.paddingLeft) || 0) + (parseFloat(cs.paddingRight) || 0);
  }

  /** 这条滚动条占几像素（桌面 Chrome 是经典的 15px，覆盖式滚动是 0）。
   *  纸一铺满就必然竖着溢出，而那一根条是从 clientWidth 里**抠走**的：不减的话最宽的一页
   *  正好比看得见的宽度宽一根条，横向滚动条跟着就来了。 */
  function fmPdfScrollbar() {
    var probe = document.createElement('div');
    probe.style.cssText = 'position:absolute;left:-9999px;width:100px;height:100px;overflow:scroll;visibility:hidden';
    document.body.appendChild(probe);
    var w = probe.offsetWidth - probe.clientWidth;
    document.body.removeChild(probe);
    return w > 0 ? w : 0;
  }

  /** 观察器的回调：进到纸口附近就排队出像素，退到三屏之外就把缓冲交还（口径 ②）。
   *  「画哪几页」永远由纸面上的位置决定，不由文件里的页号决定——一份 121 页的 PDF 里
   *  同时有像素的只有眼前那七八页。 */
  function fmPdfOnView(entries, run) {
    for (var i = 0; i < entries.length; i++) {
      var e = entries[i];
      var p = FmPdf.pages[e.target._fmPdfIdx];
      if (!p || p.box !== e.target) continue; // 观察器与这批盒子不同一轮了（reset 会 disconnect，这里只是兜底）
      p.visible = e.isIntersecting;
      if (e.isIntersecting) {
        if (!p.drawn && !p.queued && !p.fail) {
          p.queued = true;
          fmPdfEnqueue(fmPdfDrawJob(p, run));
        }
      } else if (p.drawn || p.queued) {
        fmPdfReleasePage(p);
      }
    }
  }

  /** 把「画这一页」包成一个任务。
   *  必须有这一层：var 在 for 里不是逐轮一份（这一族整篇按 ES5 写），直接把闭包写在循环里，
   *  队列里那一串任务读到的都是**同一枚** p——也就是这一批回调里的最后一页，
   *  于是纸口那几页永远不出像素，而名单末尾那一页被反复画七遍。
   *  （与下面 fmPdfTextStep 同一个形状，两处都走这台泵，所以两处都得这样递。） */
  function fmPdfDrawJob(p, run) {
    return function () { return fmPdfDraw(p, run); };
  }

  function fmPdfEnqueue(job) { FmPdf.queue.push(job); fmPdfPump(); }

  /** 一台泵串行出像素。页面与缩略图共用它：同时开十几张 render 只会让它们互相抢 worker，
   *  而串行这一条把「快滚过一屏」的代价限成几枚 18ms，且任何时刻内存里只有一张正在画的缓冲。 */
  function fmPdfPump() {
    if (FmPdf.busy || !FmPdf.queue.length) return;
    FmPdf.busy = true;
    var job = FmPdf.queue.shift();
    Promise.resolve().then(job).then(fmPdfDrain, fmPdfDrain);
  }

  function fmPdfDrain() {
    FmPdf.busy = false;
    fmPdfPump();
    // 队列刚排空＝这一轮能失败的页都已经失败过了：提示条跟着重挂一次（见 fmPdfWarn 那条）。
    if (!FmPdf.queue.length && FmPdf.run && fmPdfLive(FmPdf.run)) fmPdfWarn(FmPdf.run);
  }

  /** 出一页的像素。样式尺寸归 CSS（100% 的盒子），这里只定像素缓冲：fit×zoom×dpr。
   *  于是放大到 150% 之后纸上的字仍然是锐的，而布局一点没重排——翻页判据读的还是原来那批数。 */
  function fmPdfDraw(p, run) {
    p.queued = false;
    if (!fmPdfLive(run) || FmPdf.pages[p.no - 1] !== p || !p.visible || p.fail) return Promise.resolve();
    var scale = FmPdf.fit * FmPdf.zoom * (window.devicePixelRatio || 1);
    return FmPdf.doc.getPage(p.no).then(function (page) {
      if (!fmPdfLive(run) || FmPdf.pages[p.no - 1] !== p || !p.visible) return null;
      var vp = page.getViewport({ scale: scale });
      p.canvas.width = Math.floor(vp.width);
      p.canvas.height = Math.floor(vp.height);
      p.drawn = true;
      p.task = page.render({ canvasContext: p.canvas.getContext('2d'), viewport: vp });
      return p.task.promise.then(function () { p.task = null; }, function (e) {
        // 被取消（滚出视野时 cancel，或整块 destroy）不算这一页的毛病：它只是没画完。
        p.task = null;
        if (e && e.name === 'AbortException') { p.drawn = false; return; }
        p.drawn = false;
        fmPdfFail(p, '没能画上纸', e);
      });
    }, function (e) { fmPdfFail(p, '读不出来', e); });
  }

  function fmPdfReleasePage(p) {
    if (p.task) { p.task.cancel(); p.task = null; }
    // 一张 A4 在 150%×dpr2 下是 1500×2100 ≈ 12MB；十几页不退就已经是几百 MB——
    // 那正是「121 页一次全画」被实测否掉的那条账。归零之后盒子照旧占位（尺寸来自页面盒子自己）。
    if (p.canvas) { p.canvas.width = 0; p.canvas.height = 0; }
    p.drawn = false;
    p.queued = false;
  }

  /** 缩放档变了：把现在看得见的那几页重出像素。
   *  看不见的页不用管——它们等下一次进视野时按当时的 FmPdf.zoom 自然重画。
   *  只清 visible 的那几枚，是因为 IntersectionObserver **不会为「已经在视野里」的元素再报一次**：
   *  不自己排队的话，放大之后当前这一页会一直糊着，而状态栏写着 150%。 */
  function fmPdfZoom(z, run) {
    FmPdf.zoom = z > 0 ? z : 1;
    FmPdf.queue.length = 0;
    FmPdf.busy = false;
    for (var i = 0; i < FmPdf.pages.length; i++) {
      var p = FmPdf.pages[i];
      if (!p.visible) continue;
      p.drawn = false;
      p.queued = true;
      fmPdfEnqueue(fmPdfDrawJob(p, run)); // 同一条闭包坑：任务必须逐页包一份（见 fmPdfDrawJob）
    }
    fmPdfPump();
  }

  /** 整篇文字层一次建完（口径 ③：422ms 实测，比一页一页等要划算，且查找与字数都要它）。
   *  串行：每条 span 的定位要靠一次 measureText，几十页并起来会把主线程占成一团，
   *  而串行这一条让用户在建立过程中就能滚、能点名单。 */
  function fmPdfAllText(pages, run) {
    var chain = Promise.resolve();
    for (var i = 0; i < pages.length; i++) {
      chain = chain.then(fmPdfTextStep(pages[i], run));
    }
    return chain;
  }

  function fmPdfTextStep(p, run) {
    return function () { return fmPdfText(p, run); };
  }

  /** 一页的文字层。建成后这一页的文字就是纸面上的真文本节点——08g 的查找与字数直接吃得下。 */
  function fmPdfText(p, run) {
    if (!fmPdfLive(run) || FmPdf.pages[p.no - 1] !== p || !p.layer.isConnected || p.fail) return Promise.resolve();
    return FmPdf.doc.getPage(p.no).then(function (page) {
      if (!fmPdfLive(run) || FmPdf.pages[p.no - 1] !== p) return null;
      var task = FmPdf.lib.renderTextLayer({
        textContentSource: page.streamTextContent(),
        container: p.layer,
        viewport: page.getViewport({ scale: FmPdf.fit }),
      });
      return task.promise.catch(function (e) { fmPdfFail(p, '的文字层没建起来', e); });
    }, function (e) { fmPdfFail(p, '读不出来', e); });
  }

  /** 名单：一行＝一页。el 就是那一页的盒子（单位根节点本身），所以 08g 走「容器」那一族的读法
   *  ——纸口压着哪一页就报第几页，而不是「最后一个越过去的段首」。 */
  function fmPdfItems(pages, run) {
    var out = [];
    for (var i = 0; i < pages.length; i++) {
      var p = pages[i];
      out.push({
        anchor: 'pdf' + p.no,
        level: 0,
        text: '第 ' + p.no + ' 页' + (p.fail ? '（这一页没能画上纸）' : ''),
        el: p.box,
        thumb: fmPdfThumb(p, run),
      });
    }
    return out;
  }

  /** 名单里那一枚缩略图：节点现在就造好（尺寸来自文件），**画**则由 08g 那台观察器在
   *  这一行进视野时叫一次（口径 ④），并且排进同一台像素泵里。 */
  function fmPdfThumb(p, run) {
    var dpr = window.devicePixelRatio || 1;
    var cv = document.createElement('canvas');
    cv.className = 'fm-pdf-thumb';
    var h = Math.max(1, Math.round(FM_PDF_THUMB_W * p.h / p.w));
    cv.width = Math.round(FM_PDF_THUMB_W * dpr);
    cv.height = Math.round(h * dpr);
    cv.style.width = FM_PDF_THUMB_W + 'px';
    cv.style.height = h + 'px';
    return {
      node: cv,
      draw: function () {
        fmPdfEnqueue(function () {
          if (!fmPdfLive(run) || FmPdf.pages[p.no - 1] !== p || !cv.isConnected || p.fail) return null;
          return FmPdf.doc.getPage(p.no).then(function (page) {
            if (!fmPdfLive(run) || !cv.isConnected) return null;
            var vp = page.getViewport({ scale: (FM_PDF_THUMB_W * dpr) / p.w });
            return page.render({ canvasContext: cv.getContext('2d'), viewport: vp }).promise;
          }, function () { return null; }).catch(function () { return null; });
        });
        return null;
      },
    };
  }

  /** 失败的页并进版式提示条（08e 那条可重入的 fmLayoutSetWarn）。
   *  一页一页点名，点到 FM_PDF_WARN_MAX 条为止，剩下的并成一句——「有 500 页塌了」报第一条
   *  与报五百条，用户能做的都一样，而后者会把提示条撑成一屏。
   *  每次画布泵排空都重挂一次：懒画意味着「第 40 页画失败」这件事要到滚近它那天才知道。 */
  function fmPdfWarn(run) {
    var bad = [];
    for (var i = 0; i < FmPdf.pages.length; i++) if (FmPdf.pages[i].fail) bad.push(FmPdf.pages[i].fail);
    if (bad.length === FmPdf.warned) return;
    FmPdf.warned = bad.length;
    var list = bad;
    if (bad.length > FM_PDF_WARN_MAX) {
      list = bad.slice(0, FM_PDF_WARN_MAX);
      list.push('另有 ' + (bad.length - FM_PDF_WARN_MAX) + ' 页也没能画上纸（往下滚到它们时同样会报在这里）。');
    }
    fmLayoutSetWarn(run.pane, { warnings: list });
  }

  function fmPdfFail(p, why, e) {
    if (p.fail) return; // 只留第一条原因：同一页会先失败在画上、再失败在文字层上，第二句是重复
    p.fail = '第 ' + p.no + ' 页' + why + '：' + ((e && e.message) || String(e));
  }

  /** 丢掉一次读取的全部家当：观察器、每一页的像素缓冲、文档与 worker。
   *  换文件、关窗、以及这一格被别的读者接管时都要走到这里——留着一个 121 页的 doc，
   *  代价是几百 MB 与一个不干活也占着内存的 worker 线程。 */
  function fmPdfRelease(run) {
    if (!run || run.dead) return;
    run.dead = true;
    if (FmPdf.view) { FmPdf.view.disconnect(); FmPdf.view = null; }
    FmPdf.queue.length = 0;
    FmPdf.busy = false;
    for (var i = 0; i < FmPdf.pages.length; i++) fmPdfReleasePage(FmPdf.pages[i]);
    FmPdf.pages = [];
    if (FmPdf.task) { FmPdf.task.destroy(); FmPdf.task = null; }
    FmPdf.doc = null;
    FmPdf.lib = null;
    FmPdf.warned = -1;
    if (FmPdf.run === run) FmPdf.run = null;
  }

  /** 交还给下一位读者（文件弹窗关闭时由 FileModal.close 调，与 fmFmtReset / fmNavReset 同批）。 */
  function fmPdfReset() {
    if (FmPdf.run) fmPdfRelease(FmPdf.run);
    FmPdf.fit = 1;
    FmPdf.zoom = 1;
  }
