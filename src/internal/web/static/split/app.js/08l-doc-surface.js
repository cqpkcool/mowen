  // ==================================================== 文档那一族的「面」（同一套版式 machinery 此刻挂在哪个宿主上）
  //
  // 为什么要这一层：办公窗（15-office-view.js 那一族）要的是**同一套**版式机制——纸面复排、大纲名单、
  // 缩放、页内查找、docx 的直接格式读写。这些实现住在 08e/08f/08g/08i/08j，一共 46 处按字面 id 问 DOM
  // 要元素（`$('#fmFormatPaper')` 那一族）。没有这一层的话只有两条坏路：
  //   ① 办公窗与弹窗共用同一批 id —— 同一份文档里两枚 id 相同，`getElementById` 只认第一枚，
  //      症状是「在办公窗里改字号，画到弹窗那张看不见的纸上」（两边都不报错）；
  //   ② 把 08f/08g 那 1,600 行抄第二遍 —— 两份锚点/读数实现必然分叉，而分叉的代价落在用户身上：
  //      同一份 docx 在两个地方点同一个按钮改出不同的字段。
  // 所以只把「问 DOM 要元素」这一步收进一张表，其余逻辑一字不改地共用。
  //
  // 三条口径：
  //   ① 一次只有一张面是活的：办公窗开起来时弹窗必关（openFile 二选一），关掉办公窗才回到弹窗。
  //      FmNavState（名单/缩放/查找）与工具栏按下态因此是**共用一份**，不需要按面各存一份——
  //      各存一份的话「换面」就要记得同步七八个字段，漏一个的症状是状态栏还写着上一面的页码。
  //   ② 表里只写 id 字符串，不写元素：每次现查（`$('#' + id)`）。缓存元素会把已脱离文档的旧节点
  //      留在表里，换一份文件时那些节点上的 class 改动静默落在空气上。
  //   ③ 弹窗那一列的 id 与 `index.html/03-modal-files-trace-review` 逐字相同：这一层是**搬家不是改门牌**，
  //      原预览页的外观与行为都不许因为这次抽取而变化（验收就是 doc_edit / doc_layout_three / pdf_scroll
  //      那三本 e2e 逐格同绿）。

  /** 两张面各自的门牌。键名是 machinery 侧的语义名（paper=纸面、bar=工具栏、words=字数读数…），
   *  值才是 DOM id； machinery 只认键，所以换宿主不必动它一行逻辑。
   *  modal 那一列＝文件弹窗「版式」那一格（深色皮，宿主 `#fileModal`）；
   *  office 那一列＝整窗办公页（浅色皮，宿主 `#officeView`，三形各自再分一态）。 */
  var DOC_SURFACES = {
    modal: {
      layout: 'fmBodyLayout',     // 唯一的滚动容器（键盘翻页聚焦在它身上）
      paper: 'fmFormatPaper',     // 纸面：后端那棵 .wp-doc / .ws-doc / .ws-deck 挂进它里面的缩放层
      bar: 'fmFormatBar',         // 工具栏（docx 的写侧控件、PDF 的查找那一组都挂这里）
      note: 'fmFormatNote',       // 那一句「旧版 .doc 没有版式读数」之类的说明条
      hint: 'fmFmtHint',          // 工具栏尾部那句作用范围读数（08f 现造）
      outline: 'fmOutline',       // 左栏整块（可折叠）
      outlineHead: 'fmOutlineHead',
      outlineChev: 'fmOutlineChev',
      outlineBody: 'fmOutlineBody',
      page: 'fmDocPage',          // 状态栏「第几个／共几个」
      words: 'fmDocWords',        // 状态栏字数
      findBox: 'fmFindBox',       // 页内查找那一组
      findCount: 'fmFindCount',
      zoomIn: 'fmZoomIn',
      zoomOut: 'fmZoomOut',
      zoomVal: 'fmZoomVal',
      warn: 'fmLayoutWarn',       // 版式提示条：由 fmLayoutSetWarn 现造，id 也走这张表（两枚宿主各一枚，不许撞）
    },
    office: {
      layout: 'ofLayout',
      paper: 'ofPaper',
      bar: 'ofRibbonBody',
      note: 'ofFormatNote',
      hint: 'ofFmtHint',
      outline: 'ofOutline',
      outlineHead: 'ofOutlineHead',
      outlineChev: 'ofOutlineChev',
      outlineBody: 'ofOutlineBody',
      page: 'ofStatusPage',
      words: 'ofStatusWords',
      findBox: 'ofFindBox',
      findCount: 'ofFindCount',
      zoomIn: 'ofZoomIn',
      zoomOut: 'ofZoomOut',
      zoomVal: 'ofZoomVal',
      warn: 'ofLayoutWarn',
    },
  };

  /** 此刻活着的那一面。缺省 modal：办公窗是**点开三形才切过去**的，页面刚加载时 machinery
   *  的任何一次调用（例如有人给 PDF 挂了工具栏）都必须落在弹窗那一列上。 */
  var docSurfaceName = 'modal';

  /** 换面。只由 15-office-view.js 的开与关两处调用——写点若散开，症状是「办公窗开着，
   *  而某条回调把画到了弹窗那张纸上」。name 不在表里时整条忽略，不静默回落到 modal：
   *  回落会把「拼错一个键」变成一张永远画不出来的办公窗，那比当场不换面更难查。 */
  function docSurfaceSet(name) {
    if (!DOC_SURFACES[name]) return;
    docSurfaceName = name;
  }

  /** 当前面名（'modal' / 'office'）。给「这条只在某一面里做的事」用，例如办公窗的表签条。 */
  function docSurfaceGet() { return docSurfaceName; }

  /** 键 → 当前面里那个元素的 id（没有这一项就回空串，调用方按 null 元素处理）。 */
  function dsId(key) {
    var m = DOC_SURFACES[docSurfaceName];
    return (m && m[key]) || '';
  }

  /** 键 → 元素。所有原先写 `$('#fmXxx')` 的地方都换成这一句，语义完全相同（一次现查）。 */
  function dsEl(key) {
    var id = dsId(key);
    return id ? $('#' + id) : null;
  }

  /** 当前面的「这一份是什么文件」状态。两边各自的形状本来就一样（name/path/editable/doc），
   *  所以 machinery 里那几句 `st.path`、`FileModal.state !== st`（丢旧响应）不必分叉。 */
  function dsState() {
    return docSurfaceName === 'office' ? OfficeView.state : FileModal.state;
  }
