  // ═══════════════════════════════════════════════════════════════
  // 15-office-view.js — 办公窗（docx / xlsx / pptx 三形的整窗预览）
  //
  // 这一片只管'这一张窗的开与合，以及它比文件弹窗多出来的那两条横栏'。
  // 纸面/网格/画布怎么画、大纲怎么建、翻页与缩放、Word 那一排落盘的钮——全在 08e/08f/08g/08i/08j，
  // 这一片一行都不抄：抄一份就有了第二套翻页，而两套翻页分叉时页面不报错，只是某一格偏几行。
  //
  // 三条口径：
  //   ① 一次只有一张面活。哪一面在吃'版式'那一族的读写，由 08l-doc-surface.js 那枚开关说了算，
  //      开这一窗就切到 office、关就交还给 modal。切面的动作只在 open/close 两处，别处一律不许切——
  //      第三处一切，就会出现'弹窗开着，办公页的纸面却被它重画'这种两格同 id 家族互相打架的症状。
  //   ② 三形的差别只长在类名与两条横栏上（公式栏、表签条），不长在选择子里。
  //      所以这一片换的是 #officeView 上的 of-kind-* 与两枚 hidden 属性，从不直接改纸面。
  //   ③ 只画真做事的控件。标题条上原本那四枚（自动保存 / 打开 / 保存 / AI）与打印一律不画：
  //      版式改动是一改即落盘，没有'攒着待保存'这一态；打印在这台机器上验不出结果，
  //      验不出的钮就不该出现在页面上。撤销 / 重做留着，因为它们走的是 08f 那条真历史。
  // ═══════════════════════════════════════════════════════════════

  /** 三形各自的类名（一枚 kind 一类，挂在这一窗的根上）。
   *  这张表同时是'哪几形进这一窗'的名单：pdf 不在里面——它的版面由浏览器画（PDF.js），
   *  与 roe-desktop 那三页不是同一件事，留在文件弹窗那一格。 */
  var OFFICE_KIND_CLASS = { docx: 'of-kind-docx', xlsx: 'of-kind-xlsx', pptx: 'of-kind-pptx' };

  /** officeChrome 上一次见到的那一形（null＝这一窗关着）。只用来判'换形了吗'，不当状态用：
   *  回显行的内容归 15b 那片自己记，这里要的只是'要不要在换形那一刻把它收掉'这一个问题的答案。 */
  var officeChromeKind;

  /** 反向问那张读者表：这一行读者叫哪个 kind。
   *  为什么不在这儿再写一遍扩展名正则：那张表的键名是后端 envelope 的 kind，
   *  扩展名→kind 的映射只有 layoutReaderByName 一处（static_doc_preview_fence_test.go 拿它比后端表）。
   *  抄第二份的后果是两份清单各自漂移，而漂移的样子是'办公页挂着 Word 的工具栏画一张表'。 */
  function officeReaderKind(reader) {
    for (var k in LAYOUT_RENDERERS) {
      if (!Object.prototype.hasOwnProperty.call(LAYOUT_RENDERERS, k)) continue;
      if (LAYOUT_RENDERERS[k] === reader) return k;
    }
    return '';
  }

  /** 这一份文件进不进办公窗（入口分派的唯一判据，openFile 只问这一句）。 */
  function officeKindByName(name) {
    var r = layoutReaderByName(name);
    if (!r) return null;
    var k = officeReaderKind(r);
    return OFFICE_KIND_CLASS[k] ? k : null;
  }

  var OfficeView = {
    /** 当前这一份：{name, path, kind, canPatch, canStyle, binary, doc}。
     *  键名与 FileModal.state 那枚对齐是有意的——版式那一族取的就是这一枚（dsState() 按当前那张面递给它们），
     *  而它读的是 path；少一个键不会报错，只会让某一族在办公页里读到 undefined 然后画错。
     *  以前这里还挂着一枚 editable（kind === 'docx'）：从没有读者，而接通 CapPatch 之后
     *  它的字面意思也假了（另两形改得动了），所以整枚删掉——'这一份改不改得动'由后端当场答。 */
    state: null,

    /** 打开一份文件到这一窗。请求由 openDocLayout 那一句发出：它按宿主表拿纸面、按扩展名拿读者，
     *  两枚宿主走的是同一条路，所以这里不碰任何'画'的事。 */
    open: function (path) {
      if (!S.worker) return;
      var kind = officeKindByName(path);
      if (!kind) return;
      var win = $('#officeView');
      if (!win) return;
      // 办公窗不是从标签栏开的，但顶栏那条标签栏仍是「谁在台上」的唯一读者：
      // 从一份 docx 标签切到 xlsx/pptx 时，把标签收回首页、所有 docx 面板一并收起。
      // 由 12f 统一收口，不在这里自己改 hidden。
      if (typeof workTabActivate === 'function') workTabActivate('home');
      // 先换面，后画：从这一句起，08e/08f/08g 那三族读的全是 of* 那批 id。
      docSurfaceSet('office');
      this.state = {
        name: String(path || '').split('/').pop(),
        path: path,
        kind: kind,
        // 这一份文件有没有定点改写引擎。初值假：版式响应到手之前，那一栏一个字都打不进——
        // '输入框能打字，发出去回一句不支持'就是没这道闸的形状。
        // 这一枚只从版式响应里来（officeSyncKind），前端按扩展名判一遍就是第二把尺子。
        canPatch: false,
        // 这一份有没有**样式**写侧（sheetproc.CanStyle）。与上面那枚同一把尺：只从版式响应来，
        // 前端不再按扩展名判一遍。'开始'那一页给不给那一排钮问的就是它。
        canStyle: false,
        binary: true,
        doc: true,
      };
      var t = $('#ofTitle');
      if (t) t.textContent = this.state.name;
      // 开一份新文件就把回显行与'正指着哪一枚'都收掉：纸面马上要被重画，上一格里那些读数挂在
      // 新纸上就是句假话，而公式栏若还指着旧文件那一格，回车会把改动写到一份对不上的坐标上。
      // 这一句与 officeChrome 里那一句按的是两把尺（这里按'换文件'，那里按'换形'），
      // 同一形重开同一份文件时只有这里能清——那条路 kind 没变。
      if (typeof officeEchoClear === 'function') officeEchoClear();
      officeSelForget();
      // 上一份的放映也要在这一句里收掉：它画的是纸面节点的克隆，而纸面马上就要被 innerHTML 清空。
      // 这一条与下面那句 officeChrome 的按形收是两把尺（这里按'换文件'，那里按'换形'），
      // 同一形重开同一份文件时只有这里能清——那条路上 kind 没变。
      if (typeof officeShowStop === 'function') officeShowStop();
      officeChrome(kind);
      win.classList.add('active');
      openDocLayout();
      // 焦点落进滚动容器：键盘翻页（08g 的 fmNavKeys）听的是这一格的 keydown，
      // 焦点留在列表那行上的话，按 PageDown 动的是外面那列文件而不是纸。
      var paper = $('#ofPaper');
      if (paper) paper.focus();
    },

    /** 关闭这一窗，并把'哪一面在活'交还给文件弹窗。 */
    close: function () {
      var win = $('#officeView');
      if (!win || !win.classList.contains('active')) return;
      win.classList.remove('active');
      // 清家当必须赶在交还这一面之前：顺序反了，下面那两句会去清 #fm* 那批 id，
      // 而这一窗的纸面与名单还原样挂在屏外——下一份文件先闪出上一份的内容。
      var paper = $('#ofPaper');
      if (paper) paper.innerHTML = '';
      var note = $('#ofFormatNote');
      if (note) { note.hidden = true; note.innerHTML = ''; }
      if (typeof fmFmtReset === 'function') fmFmtReset();
      if (typeof fmNavReset === 'function') fmNavReset();
      officeChrome(null);
      docSurfaceSet('modal');
      this.state = null;
    },
  };

  /** 按当前那一形换这一窗的横栏与类名（kind 传 null＝这一窗关着，两条横栏都不该在屏上）。
   *
   *  公式栏与表签条都只在 xlsx 显形：图上 Word 没有这两条，pptx 也没有。
   *  左边那栏的显隐不在这儿做——它写在 29 片那两条 of-kind-* #ofLayout .fm-outline 规则里，
   *  因为'哪一形有左栏'是一条版式事实，归皮管；JS 只负责把类名换对。 */
  function officeChrome(kind) {
    var win = $('#officeView');
    if (!win) return;
    for (var k in OFFICE_KIND_CLASS) {
      if (Object.prototype.hasOwnProperty.call(OFFICE_KIND_CLASS, k)) win.classList.remove(OFFICE_KIND_CLASS[k]);
    }
    if (kind && OFFICE_KIND_CLASS[kind]) win.classList.add(OFFICE_KIND_CLASS[kind]);
    var fb = $('#ofFormula'), sb = $('#ofSheetBar');
    if (fb) fb.hidden = kind !== 'xlsx';
    if (sb) sb.hidden = kind !== 'xlsx';
    // 那一排的内容也跟着形收掉：Word / PPT 的名单不是'工作表'，藏在屏外的假名单
    // 会在下一次点开同一形时先闪出来（officeSheetBarRender 自己判当前那一面）。
    if (kind !== 'xlsx' && typeof officeSheetBarRender === 'function') officeSheetBarRender();
    if (kind !== 'xlsx') officeFormulaEcho('', ''); // 换形就把回显清空：留着上一份的 A1 是句假话
    // '正指着哪一格／哪一段'也按形丢：公式栏那一行的写入拿的是表名 + 坐标，而 pptx 那一枚钮拿的是
    // s:张.p:段——Word / PPT 的纸面上没有前者，xlsx 的纸面上没有后者。
    // 留着它就是把改动写向一份对不上的坐标系。
    // 换文件那一路由 OfficeView.open 清，同一形每次重画由 officeSelRecover 找回——三处各管一段时间。
    if (kind !== officeChromeKind) officeSelForget();
    // 回显行也按**形**收：上一形点着的读数挂在这一形的功能区里，读起来像是这一形自己的东西。
    // 同一形换文件那一路由 OfficeView.open 负责清，这里不重复判（两处清一处判就会分叉）。
    if (kind !== officeChromeKind && typeof officeEchoClear === 'function') officeEchoClear();
    // 放映按**形**收：'幻灯片放映'只有 PPT 那一页，停在 Word 或 Excel 上却还盖着一层黑底画面，
    // 读起来像是'这一形也在放'——而关窗那一路（kind 传 null）也走这一句，两处开关不必各写一遍。
    // 换文件那一路由上面 OfficeView.open 清，这里不重复判（与回显行同一条分工）。
    if (kind !== 'pptx' && typeof officeShowStop === 'function') officeShowStop();
    officeChromeKind = kind;
    // 那一栏能不能打字要重算一次：canPatch 是按**文件**答的（旧版 .xls 画得出网格、没有引擎），
    // 而这一句在版式响应到达之后跑，那时 state.canPatch 才是这一份文件的答案。
    if (typeof officeFormulaGate === 'function') officeFormulaGate();
    var bar = $('#ofRibbonBody');
    if (bar) {
      // 读屏软件念的是'这一排现在归谁'。docx 那一路 fmFmtMount 会把它换成 Word 那一句，
      // 这里只负责另两形与'还没挂上任何控件'的那段时间——那一排始终是**读数**，
      // 写入的入口在公式栏与'插入'那一页上，不在这一排里。
      bar.setAttribute('aria-label', kind === 'docx' ? 'Word 版式编辑工具栏' : '版式读数（这一排只读）');
    }
    // 页签行由 15b 现造（名单按形换），并顺手把功能区那一行的可见性重算一遍——
    // 版式重画之后 08f 会把工具栏的 hidden 写回 false，而这一窗露不露它由根类说了算。
    if (typeof officeRibbonTabs === 'function') officeRibbonTabs(kind);
  }

  /** 公式栏那一行的回显（15b/15c 点格子时调；这里只负责'写进去'，判据不住在这是非之地）。
   *  addr 与 text 都是**文件里**的东西：地址来自点着那一格所属的列头，原文来自后端发的单元格值。 */
  function officeFormulaEcho(addr, text) {
    var a = $('#ofFormulaName'), t = $('#ofFormulaText');
    if (a) a.textContent = addr || '—';
    if (t) t.value = text || '';
  }

  // ──── '正指着哪一枚'的两形分派 ─────
  //
  // xlsx 记的是一格（表名!坐标，15c），pptx 记的是一段（s:张.p:段，15d）。两族各自知道怎么找回，
  // 而**什么时候**丢与**什么时候**找回是这一窗的事（换形 / 换文件 / 落盘重画那一刻），
  // 所以分派住在这一片：08e 与上面那句 officeChrome 各点名两族就等于在两个地方各抄一份
  // '哪一形有落点'的清单——那份清单的真相住在 OFFICE_KIND_CLASS 旁边。
  // 两族自己按 kind 与当前那一面判，跨形调用是空操作，因此这里不必先问 kind。

  /** 丢掉两族各自的落点（换形、换文件）。 */
  function officeSelForget() {
    if (typeof officeCellForget === 'function') officeCellForget();
    if (typeof officeDeckForget === 'function') officeDeckForget();
  }

  /** 纸面重画之后把落点指回新 DOM（08e 在渲染完成后递这一次时机）。 */
  function officeSelRecover() {
    if (typeof officeCellRecover === 'function') officeCellRecover();
    if (typeof officeDeckRecover === 'function') officeDeckRecover();
  }

  /** 版式响应到达时按**这一条响应**重换一次横栏（口径④：走哪条渲染路由由响应说了算）。
   *  由 08e 调，且只在办公这一面做事——弹窗那一格没有这两条横栏，也不该被这一片碰。
   *  收整个响应而不是只收 kind：canPatch 是后端按**这一份文件**现答的（旧版 .xls 有网格、
   *  没有定点改写引擎），前端按扩展名自己判一遍就是第二把尺子，尺子分叉的形状是
   *  '输入框能打字，发出去回一句不支持'。 */
  function officeSyncKind(d) {
    var kind = d && d.kind;
    if (docSurfaceGet() !== 'office' || !OfficeView.state) return;
    if (!OFFICE_KIND_CLASS[kind]) return;
    OfficeView.state.kind = kind;
    OfficeView.state.canPatch = !!(d && d.canPatch);
    // 样式写侧那一把闸同理（sheetproc.CanStyle 现答）：旧版 .xls 画得出网格、没有写回 BIFF 的机器，
    // 于是'开始'那一页在这一份文件上只给只读回显行，不给那一排按得动的钮。
    OfficeView.state.canStyle = !!(d && d.canStyle);
    officeChrome(kind);
  }

  /** 标题条上那两枚的可用态。真相只有一份，住在 08f 的 FmtState 里，由 fmFmtSyncBar 递进来：
   *  在这儿自己数一遍历史栈就有了第二个出处，而两处不同步时表现为'钮是亮的，点下去什么也没发生'。
   *  三形都吃这一句，不再按 docx 判：快照是**整个文件的字节**，与哪种格式无关——xlsx 改一格、
   *  pptx 改一段同样撤得回来。以前那一道 kind 判据的后果是'改完了，而撤销钮灰着'，
   *  而退路其实就躺在盘上，界面上却与'真的没得撤'长得一模一样。 */
  function officeSyncHistory(canUndo, canRedo, busy) {
    var on = docSurfaceGet() === 'office' && !!OfficeView.state;
    var u = $('#ofBtnUndo'), r = $('#ofBtnRedo');
    if (u) u.disabled = !on || !!busy || !canUndo;
    if (r) r.disabled = !on || !!busy || !canRedo;
  }

  /** 绑定一次（由 17 片那串启动动作调：12-bind.js 正顶在 1,000 行体量围栏上，挤不进这一行）。 */
  function officeBind() {
    var win = $('#officeView');
    if (!win) return;
    var c = $('#ofClose');
    if (c) {
      c.addEventListener('click', function () { OfficeView.close(); });
      // 它是枚 div（与大纲栏头部同族）：键盘要能走，就得自己补 Enter/Space，
      // 否则'不用鼠标'的那条路上这枚关闭等于不存在。
      c.addEventListener('keydown', function (e) {
        if (e.key !== 'Enter' && e.key !== ' ' && e.key !== 'Spacebar') return;
        e.preventDefault();
        OfficeView.close();
      });
    }
    var u = $('#ofBtnUndo'), r = $('#ofBtnRedo');
    if (u) u.addEventListener('click', function () { if (typeof fmFmtHistory === 'function') fmFmtHistory(false); });
    if (r) r.addEventListener('click', function () { if (typeof fmFmtHistory === 'function') fmFmtHistory(true); });
    document.addEventListener('keydown', function (e) {
      if (!win.classList.contains('active') || e.key !== 'Escape') return;
      // 查找框里那一下 Esc 说的是'不找了'，它自己会 stopPropagation（见 08g），到不了这里。
      e.preventDefault();
      OfficeView.close();
    });
    officeXlsxBind(); // 底部表签与公式栏那一路（15c 那一族）：监听挂在常驻的纸面上，一次绑好
    officeSyncHistory(false, false, false);
  }
