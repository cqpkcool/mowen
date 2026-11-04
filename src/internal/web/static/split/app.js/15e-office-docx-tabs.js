  // ═══════════════════════════════════════════════════════════════
  // 15e-office-docx-tabs.js — 办公窗'布局'与'插入'两页的真控件
  //
  // '布局'这一页以前挂一句话：'只能读、不能改'，而后端 `wordproc.Type` 的页面补丁
  // 早就有 21 枚字段（src/internal/tool/impl/word_fields.go 的 wordPageFields）——那句话不是瑕疵，
  // 是句假话。'插入'以前那句'还不能落盘'也一样：`wordproc.Edit` 的 texts / inserts / deletes 三族
  // 早就接进了 files/doc-format 的 edit 分支。这一片把那些页改成真控件：每一枚发的字段名
  // 都得在那两张表里找得到，找不到就不该画（用户裁定：不许画假旋钮）。
  //
  // 这一片里也住着 pptx 的'插入'：那一页只有一枚，走的是另一条通道（docproc 的定点改写字，
  // 见下面那一段）。所以文件名里的 docx 指的是这两页**最早**由哪一形的写侧长出来，
  // 不是'只有 docx 能进这一片'的判据——分派按 OFFICE_TAB_CTL_BUILDERS 那张表。
  //
  // 四条口径：
  //   ① 控件只长在这一片，且只进 #ofTabCtl 那一格。08f 那条工具栏是**文件弹窗与办公窗共用**的
  //      （dsEl('bar') 按当前那面换 id），往它上面加钮就是改了原预览页的外观，那一条早就裁定过不许。
  //      所以'开始'那一页照旧由 08f 画，这两页由这里画，可见性由 15b 在根上换 of-tab-ctl 类。
  //   ② 字段名与后端同源且**只在这一片出现一遍**：下拉的 value 一律是 OOXML 那一支的原词
  //      （两端对齐叫 both、无网格叫 default），中文只进 label。抄第二份名字的地方迟早分叉，
  //      分叉的症状是'下拉显示 A4、点下去写进去的是别的值'——而文件真的变了。
  //   ③ 数字框显示的是**磅**，与字段名里的 _pt 同一枚币种。不折成厘米：折一遍就多一把尺，
  //      而 1 厘米＝28.346 磅这一句在提示里说清就够了。
  //   ④ 读数（FmtState.pages）是后端量出来的，其中'文件里没写'的那几档由读者按 Word 的缺省补齐
  //      （impl/docx_measure.go 的 pageDense，它自己也会发一条 warning）。所以输入框里的数
  //      说的是'这一节现在按什么排版'，不保证'文件里写了这个数'——那一格 节 组末尾明写着这句话。
  // ═══════════════════════════════════════════════════════════════

  /** 当前编辑的那一节（下标进 FmtState.pages）。-1＝最后一节，与后端 wordTypesetRequest 的缺省同口径：
   *  普通文档就一节，-1 就是那一节；真分了节的文档则由'节'那一枚下拉换成具体下标。 */
  var officeCtlSection = -1;

  /** '哪一形的哪一页有真控件'那张表（15b 的可见性判据与围栏问的都是它）。
   *  收成一张表而不是在 builder 里一层层 if：两处各判一半的话，根上会亮着 of-tab-ctl
   *  而那一格里没有节点——一条亮着的空行（'空灰带与假旋钮同类'那条纪律）。
   *  键名带形，因为同一枚页签在另两形上是另一件事：Word 的'插入'发得出 texts / inserts / deletes，
   *  PPT 的'插入'只有一条改字通道，而 Excel 的那一页此刻确实放不了东西。 */
  var OFFICE_TAB_CTL_BUILDERS = {
    'docx:开始': officeCtlBuildStart,
    'docx:布局': officeCtlBuildLayout,
    'docx:插入': officeCtlBuildInsert,
    // docx 的'设计'与'审阅'两页（builder 住在 15g）：那一页发的是文档默认值（default_char /
    // default_para，后端 planDefaults 那条链早就接得通），这一页一枚补丁都不发、只把 08g 那把
    // 字数尺换成功能区里看得见的几行读数。表仍然只有这一张——15b 的可见性判据与围栏问的都是它。
    'docx:设计': officeCtlBuildDesign,
    'docx:审阅': officeCtlBuildReview,
    'pptx:插入': officeCtlBuildPptx,
    // 放映那一页的 builder 住在 15f（那一页一枚补丁都不发，画的是覆盖层，与这一片'每枚钮都要在
    // 后端字段表里查到'的那条口径不是同一件事）；表还是这一张——15b 的可见性判据与围栏问的都是它，
    // 长第二张'哪一形哪一页有东西'的清单就是那一格抓的错。
    'pptx:幻灯片放映': officeCtlBuildShow,
    // docx 的'视图'那一页（下面 officeCtlBuildView）：一枚都不发补丁，改的是这一窗怎么看这份文件。
    'docx:视图': officeCtlBuildView,
    // pptx 的同一页（下面 officeCtlBuildDeckView）：同一条链，只是左栏那一枚换的是缩略图栏，
    // 且**没有**'视图模式'那一组——理由写在那一句的注释里。
    'pptx:视图': officeCtlBuildDeckView,
    // xlsx 的同一页（下面 officeCtlBuildSheetView）：缩放那三枚走的还是 08g 那一句（三形共用同一层
    // 缩放），另多一枚'网格线'——那是本族唯一一枚**改这一窗怎么看网格**而不是改文件的开关。
    // 这一形**不挂收栏钮**：左栏在皮上就是 display:none（29 片那一条），挂一枚收不存在的栏就是假旋钮，
    // 而那一条现在由围栏 ⑭ 现读 CSS 盯着，不是靠这行注释。
    'xlsx:视图': officeCtlBuildSheetView,
    // xlsx 的'开始'那一页（builder 住在 15h）：Calc 那页的前四组——字体、对齐方式、数字格式与边框，
    // 发的是 sheetproc 样式写侧那一份字段清单（住在 handler 的 cellStyleFields，围栏 ⑱ 现问它）。
    // 这一格与上面那六格的差别在于它**认主语**：还没点着一格、或这一份没有样式写侧时
    // builder 交空数组，于是 paint 回假，15b 那一格退回只读回显行或那一句话。
    'xlsx:开始': officeCtlBuildXlsxStart,
    // pptx 的'开始'那一页（builder 住在 15i）：Impress 那页的中间两组——字体与段落，
    // 发的是 slideproc 段落样式写侧那十三枚字段（一份清单住在 handler 的 deckStyleFields）。
    // 与上面那一格同一形状：**认主语**，还没点着一段、或这一份没有样式写侧时交空数组，
    // 于是 paint 回假，15b 那一格退回 15d 那条只读回显行或那一句话。
    'pptx:开始': officeCtlBuildPptxStart,
  };

  /** 这一形这一页有没有真控件（15b 的那句可见性判据问的就是这一句）。
   *  名单只在这儿写一遍：15b 不许再抄一份'哪几页有东西'，两处各一份就是第二个出处。 */
  function officeTabCtlBuilder(kind, tab) {
    if (!kind || !tab) return null;
    return OFFICE_TAB_CTL_BUILDERS[kind + ':' + tab] || null;
  }

  /** 画这一页的控件（由 15b 在 of-tab-ctl 要亮起来那一刻调）。每次调都整个重画：
   *  这一格最多三十来枚节点，而'记住上一次画过哪一格并跳过重画'省的是一次赋值，
   *  付出的是'下一份文件的旧控件留在屏上'这类症状——不划算。 */
  function officeTabCtlPaint(kind, tab) {
    var box = $('#ofTabCtl');
    var build = officeTabCtlBuilder(kind, tab);
    if (!box || !build) return false;
    officeCtlClampSection();
    box.innerHTML = '';
    var kids = build();
    // builder 交空数组＝这一页此刻没有主语（xlsx 的'开始'还没点着一格、或这一份没有样式写侧）。
    // 画不出节点就回假，让调用方撤下可见性、退回只读回显行或那一句话——
    // 留一条亮着的空行就是空灰带（与假旋钮同一类；以前那一句无条件 return true 会把它放过）。
    if (!kids.length) return false;
    for (var i = 0; i < kids.length; i++) box.appendChild(kids[i]);
    officeCtlEchoValues(); // 挂上之后才回填：那一排下拉先指着文件里真正写着的那一档
    return true;
  }

  /** 读数到了、或工具栏重建之后就重画一次（由 08f 调）。判据只看**这一行现在亮不亮**：
   *  亮着就跟上新的读数，没亮着就不动 DOM（停在开始页却闪一下布局那 21 枚控件是白做工）。
   *  '开始'那一页不在这里管：它亮的是补充控件行（of-start-ctl），读的是光标段自己写的样式，
   *  由 officeStartSyncBar 单独回填——那里整排重画的代价不是省一次 appendChild，
   *  而是把用户刚敲进框里、还没发出去的那一串擦掉。 */
  function officeTabCtlRefresh() {
    var kind = OfficeView.state && OfficeView.state.kind;
    if (!kind || officeTabName === '开始') return;
    var win = $('#officeView');
    if (!win || !win.classList.contains('of-tab-ctl')) return;
    officeTabCtlPaint(kind, officeTabName);
  }

  /** 换文件、换形、关这一窗时丢掉'正在改第几节'。不清的话：上一份文件停在第 3 节，
   *  这一份只有 1 节，而那一页的控件显示的是这一节、发回去的 section 却是第 3 节——
   *  后端照实跳过并说明'没有第 3 节'，用户看到的却是'点了没用'。 */
  function officeTabCtlForget() {
    officeCtlSection = -1;
  }

  /** 把记住的那一节夹回读数给得出的范围（读数还没到时不动，让 -1 自己说'最后一节'）。 */
  function officeCtlClampSection() {
    var ps = FmtState.pages || [];
    if (officeCtlSection >= 0 && officeCtlSection >= ps.length) {
      officeCtlSection = ps.length ? ps.length - 1 : -1;
    }
  }

  // ──── 版面读数 → 控件当前值 ────

  /** 当前那一节的读数对象（null＝还没装载过，或这一形根本没有版面读数）。
   *  下标越界一律退到最后一节而不是回 null：越界只在'上一次改完多了一节、这一趟还没重画'
   *  那一瞬间出现，而那正是要给用户看新数的时候。 */
  function officeCtlPage() {
    var ps = FmtState.pages || [];
    if (!ps.length) return null;
    var i = officeCtlSection < 0 ? ps.length - 1 : officeCtlSection;
    if (i >= ps.length) i = ps.length - 1;
    return ps[i] || null;
  }

  /** 一页读数里那一枚字段的当前值，换成下拉/输入框吃得下的那一串。
   *  布尔回 'true'/'false'（下拉的 value 就是这两个词），缺席回空串（下拉退回占位词、输入框留空）：
   *  '空'与'0'在这里必须分家——0 是文件里真写了个 0，空是这一档还没量到。 */
  function officeCtlEcho(page, key) {
    if (!page) return '';
    var v = page[key];
    if (v === true) return 'true';
    if (v === false) return 'false';
    if (v == null) return '';
    return String(v);
  }

  /** 数字进输入框的写法：整数不带小数点，小数最多留两位（A4 的页宽是 595.28 磅）。
   *  不做四舍五入以外的加工：这一串要能与文件里那个量逐字对上，将来发回去也是同一个数。 */
  function officeCtlNumText(v, isInt) {
    if (v === '' || v == null) return '';
    var n = Number(v);
    if (!isFinite(n)) return '';
    if (isInt) return String(Math.round(n));
    return String(Math.round(n * 100) / 100);
  }

  // ──── 发一次改动 ────

  /** 页面补丁落盘：始终带上 section，因为'改哪一节'这件事不许靠后端的缺省猜——
   *  用户在'第 2 节'那一档挑的下拉里点下一页，补丁就该落到第 2 节。 */
  function officeCtlPageSend(patch, what) {
    if (!patch) return;
    fmFmtSend({ section: officeCtlSection, page: patch }, what);
  }

  /** 结构编辑落盘。位置就是纸面上那个光标锚点（p:N，由 08f 的点击绑定记下）。
   *  keepsCaret＝假（插段 / 删段）时先清光标：锚点是**数出来**的位置，段落一变 p:5 就指隔壁那段，
   *  留着它下一按就改到别的段上（理由见 08f 的 fmFmtAfterStructEdit）。改文字那一路段落数不变，给真。 */
  function officeCtlEditSend(edit, what, keepsCaret) {
    if (!FmtState.caret) { toast('先在纸面上点一段——这一页的每一件都以它为准', 'warn'); return; }
    if (!keepsCaret && typeof fmFmtAfterStructEdit === 'function') fmFmtAfterStructEdit();
    fmFmtSend({ edit: edit }, what);
  }

  // ──── 控件工厂（这一片自己的三枚）────

  /** 一枚数字框：上面一行小标签、下面一框值，改完（失焦或回车）落盘一次。
   *  用 change 而不是 keyup：逐键发就是把一份文件装载十几遍，而每遍都留下一份撤销快照，
   *  用户看到的'上一步'会变成'刚才敲的那半个数'。 */
  function officeCtlNum(o) {
    var wrap = document.createElement('label');
    wrap.className = 'of-ctl-num';
    wrap.title = o.title || '';
    var k = document.createElement('span');
    k.className = 'of-ctl-k';
    k.textContent = o.label;
    var v = document.createElement('input');
    v.type = 'text';
    v.className = 'of-ctl-v';
    v.spellcheck = false;
    v.setAttribute('data-of-key', o.key);
    v.value = officeCtlNumText(officeCtlEcho(officeCtlPage(), o.key), o.int);
    v.addEventListener('change', function () {
      var raw = String(v.value || '').trim();
      if (raw === '') return; // 空串＝没给这一档，不发（发了也只是一个零补丁，白留一份快照）
      var n = o.int ? parseInt(raw, 10) : parseFloat(raw);
      if (!isFinite(n)) {
        toast(o.label + ' 要的是一个数（单位是磅，1 厘米 ≈ 28.35 磅）', 'warn');
        v.value = officeCtlNumText(officeCtlEcho(officeCtlPage(), o.key), o.int);
        return;
      }
      if (o.min != null && n < o.min) {
        toast(o.label + ' 不能小于 ' + o.min, 'warn');
        v.value = officeCtlNumText(officeCtlEcho(officeCtlPage(), o.key), o.int);
        return;
      }
      var patch = {};
      patch[o.key] = n;
      officeCtlPageSend(patch, o.label + ' ' + n);
    });
    wrap.appendChild(k);
    wrap.appendChild(v);
    return wrap;
  }

  /** 一枚枚举下拉：选中即发那一枚字段。
   *  复用 08h 那台工厂（占位项 value 恒为空串那一条约定实现在那里），所以这一排下拉与
   *  '开始'那一排在观感和安全面上是同一族：选项文字走 textContent，文件里的字符串不进 innerHTML。
   *  当前值不在这里回填——控件此刻还不在 DOM 里，而回填要按'一枚容器 + 一个类'找它（见
   *  officeCtlEchoValues）。data-of-key 与 data-of-cls 就是那趟回填与那道围栏要找的两枚标记。 */
  function officeCtlEnum(o) {
    var sel = fmFmtSelect({
      cls: o.cls,
      title: o.title,
      placeholder: o.label,
      items: o.items,
      pick: function (it) {
        var patch = {};
        patch[o.key] = o.bool ? (it.value === 'true') : (o.num ? Number(it.value) : it.value);
        officeCtlPageSend(patch, o.label + ' ' + it.label);
      },
    });
    sel.setAttribute('data-of-key', o.key);
    sel.setAttribute('data-of-cls', o.cls);
    return sel;
  }

  /** 回填：把当前那一节的读数写进每枚下拉的占位项文字（Word 的字体框就是这个行为）。
   *  只在节点已经挂上 #ofTabCtl 之后走——08h 那台工厂按容器找控件，还没进容器就找不到。
   *  匹配不到就退回占位词：宁可写着'分栏'，也不替用户编一档他没设过的。 */
  function officeCtlEchoValues() {
    var box = $('#ofTabCtl');
    if (!box) return;
    var page = officeCtlPage();
    box.querySelectorAll('[data-of-key]').forEach(function (one) {
      if (one.tagName !== 'SELECT') return; // 数字框在构造当场就填好了值（那时不需要容器）
      fmFmtEchoSelect(box, one.getAttribute('data-of-cls'), officeCtlEcho(page, one.getAttribute('data-of-key')));
    });
    var sec = box.querySelector('[data-of-ctl="section"]');
    if (sec) {
      var ps = FmtState.pages || [];
      var i = officeCtlSection >= 0 && officeCtlSection < ps.length ? officeCtlSection : (ps.length - 1);
      fmFmtEchoSelect(box, 'of-ctl-section', i >= 0 ? String(i) : '');
    }
    // 15g 那两页的下拉读的是 defaults 而不是某一节的页面读数，源不同所以各走各的回填；
    // 借用这一句而不是让它自己监听重画：那些节点也是由同一次 paint 造出来的。
    if (typeof officeCtlEchoValuesExtra === 'function') officeCtlEchoValuesExtra(box);
  }

  /** 一句灰字（不是控件）：这一页做不到的那几件事在这儿说清，而不是留一排灰钮。 */
  function officeCtlHint(text) {
    var s = document.createElement('span');
    s.className = 'of-ctl-hint';
    s.textContent = text;
    return s;
  }

  /** '节'那一枚下拉：列出后端量到的每一节，选中就换 officeCtlSection 并重画整页。
   *  没有读数时只给'最后一节'一项并发 -1：那是后端自己的缺省口径，不是编出来的一档。 */
  function officeCtlSectionSelect() {
    var ps = FmtState.pages || [];
    var items = [];
    for (var i = 0; i < ps.length; i++) items.push({ value: String(i), label: '第 ' + (i + 1) + ' 节' });
    if (!items.length) items.push({ value: '-1', label: '最后一节' });
    var sel = fmFmtSelect({
      cls: 'of-ctl-section',
      title: '改哪一节：页面设置一节一份（w:sectPr），选了第几节，这一页的控件就指着并改着那一节',
      placeholder: '节',
      items: items,
      pick: function (it) {
        officeCtlSection = Number(it.value);
        // 换节要整页重画：这一页每一档显示的都是'那一节文件里写着什么'，
        // 只把别的节的数搬进下拉的话，屏幕说的是上一节，点下去写的却是刚选的这一节。
        officeTabCtlPaint(OfficeView.state && OfficeView.state.kind, officeTabName);
      },
    });
    sel.setAttribute('data-of-ctl', 'section'); // 回填走 officeCtlEchoValues：它要的是下标，不是某一枚字段
    return sel;
  }

  // ──── 布局那一页 ────

  /** 布局那一页的分组顺序（名字带挂在每组下面，观感与'开始'那一排同源）。
   *  顺序照 Word 那一页：纸张的事在前、页边距紧随，网格与页码在后。 */
  var OFFICE_PAGE_GROUPS = ['节', '纸张', '页边距', '页眉页脚', '分栏', '页码', '版面', '文档网格'];

  /** 八枚枚举下拉：key 逐字抄 src/internal/tool/impl/word_fields.go 的 wordPageFields，
   *  items 的 value 逐字抄那张表里的 opts（合法域只有那一处写法，这里只是把它画出来）。 */
  var OFFICE_PAGE_ENUMS = [
    { key: 'landscape', group: '纸张', cls: 'of-ctl-landscape', label: '方向', bool: true,
      title: '横向（w:pgSz/@w:orient）：给「横向」时后端交换页宽页高并补 orient，与 Word 自己存盘的那一份一致',
      items: [{ value: 'false', label: '纵向' }, { value: 'true', label: '横向' }] },
    { key: 'title_page', group: '页眉页脚', cls: 'of-ctl-titlepage', label: '首页不同', bool: true,
      title: '首页不同（w:titlePg）：只改这一档。本版没有页眉页脚**内容**的写侧，所以勾了它不会多出首页页眉',
      items: [{ value: 'false', label: '否' }, { value: 'true', label: '是' }] },
    { key: 'column_count', group: '分栏', cls: 'of-ctl-cols', label: '分栏', num: true,
      title: '分栏数（w:cols/@w:num，后端认 1…45）：这一档只列常用三栏，栏间距用旁边那枚自己给',
      items: [{ value: '1', label: '一栏' }, { value: '2', label: '两栏' }, { value: '3', label: '三栏' }] },
    { key: 'column_sep', group: '分栏', cls: 'of-ctl-colsep', label: '栏间线', bool: true,
      title: '栏与栏之间画不画竖线（w:cols/@w:sep）',
      items: [{ value: 'false', label: '不画' }, { value: 'true', label: '画' }] },
    { key: 'page_num_fmt', group: '页码', cls: 'of-ctl-numfmt', label: '页码格式',
      title: '页码数字的格式（w:pgNumType/@w:fmt）。注意：这一档只改**格式**，页码本身是个域，本版没有插域的能力',
      items: [{ value: 'decimal', label: '1,2,3' }, { value: 'upperRoman', label: 'I,II,III' },
        { value: 'lowerRoman', label: 'i,ii,iii' }, { value: 'upperLetter', label: 'A,B,C' },
        { value: 'lowerLetter', label: 'a,b,c' }, { value: 'chineseCounting', label: '一二三' },
        { value: 'none', label: '不编号' }] },
    { key: 'section_start', group: '版面', cls: 'of-ctl-secstart', label: '节的起始',
      title: '本节的起始位置（w:sectPr/w:type）：它说的是**这一节**从哪儿开始，改完翻页位置就跟着变',
      items: [{ value: 'nextPage', label: '新页' }, { value: 'continuous', label: '连续' },
        { value: 'evenPage', label: '偶数页' }, { value: 'oddPage', label: '奇数页' },
        { value: 'nextColumn', label: '新栏' }] },
    { key: 'vertical_align', group: '版面', cls: 'of-ctl-valign', label: '垂直对齐',
      title: '整页内容的垂直位置（w:sectPr/@w:vAlign）：这一族没有「算行」，所以它只按 Word 那三档摆',
      items: [{ value: 'top', label: '上' }, { value: 'center', label: '居中' }, { value: 'bottom', label: '下' }] },
    { key: 'doc_grid_type', group: '文档网格', cls: 'of-ctl-grid', label: '文档网格',
      title: '文档网格类型（w:docGrid/@w:type）：「无网格」在文件里写的原词是 default，这一档照它翻',
      items: [{ value: 'default', label: '无网格' }, { value: 'lines', label: '只指定行网格' },
        { value: 'linesAndChars', label: '指定行和字符网格' }, { value: 'snapToChars', label: '字符对齐网格' }] },
  ];

  /** 十三枚数字框：min 只拦'写了会毁掉版面'的那几档（页宽页高给 1 磅），
   *  余下的合法域交给后端 PagePatchProblems 与发射器夹——判据只在一处，抄两份必然漂移。 */
  var OFFICE_PAGE_NUMS = [
    { key: 'page_w_pt', group: '纸张', label: '页宽（磅）', min: 1,
      title: '页宽（w:pgSz/@w:w）。单位是磅：A4＝595.28，Letter＝612，1 厘米 ≈ 28.35 磅' },
    { key: 'page_h_pt', group: '纸张', label: '页高（磅）', min: 1,
      title: '页高（w:pgSz/@w:h）。要与页宽一起给：只改一枚的话，另一枚缺的是**这一节没写过 w:pgSz**，' +
        '后端会把它夹到 36 磅下限——那是一张巴掌大的页（提示条会明说这件事）' },
    { key: 'margin_top_pt', group: '页边距', label: '上（磅）', min: 0, title: '上边距（w:pgMar/@w:top）' },
    { key: 'margin_bottom_pt', group: '页边距', label: '下（磅）', min: 0, title: '下边距（w:pgMar/@w:bottom）' },
    { key: 'margin_left_pt', group: '页边距', label: '左（磅）', min: 0, title: '左边距（w:pgMar/@w:left）' },
    { key: 'margin_right_pt', group: '页边距', label: '右（磅）', min: 0, title: '右边距（w:pgMar/@w:right）' },
    { key: 'gutter_pt', group: '页边距', label: '装订线', min: 0, title: '装订线（w:pgMar/@w:gutter）：在页边距之外再加的一道' },
    { key: 'header_pt', group: '页眉页脚', label: '页眉', min: 0, title: '页眉距页边的距离（w:pgMar/@w:header）' },
    { key: 'footer_pt', group: '页眉页脚', label: '页脚', min: 0, title: '页脚距页边的距离（w:pgMar/@w:footer）' },
    { key: 'column_space_pt', group: '分栏', label: '栏间距', min: 0, title: '栏与栏之间的空（w:cols/@w:space）' },
    { key: 'page_num_start', group: '页码', label: '起始页码', int: true,
      title: '这一节从第几页开始计（w:pgNumType/@w:start）。给 0 是合法的：文件里明写 start="0"' },
    { key: 'doc_grid_line_pitch_pt', group: '文档网格', label: '网格行距', min: 0,
      title: '网格一行的高度（w:docGrid/@w:linePitch，后端按磅收发）' },
    { key: 'doc_grid_char_space', group: '文档网格', label: '字符间隔', int: true, min: 0,
      title: '网格字符间距（w:docGrid/@w:charSpace）。这一枚是**文件记法**：单位是 1/4096 磅的整数，' +
        '不是磅——后端只在它非零时才写这一列，给 0 等于取消它' },
  ];

  /** 纸张那一枚下拉：一档给一对尺寸（键名同一条页宽页高）。
   *  尺寸取自 word_fields.go 里那条注释（同一张表的口径），不是照着某个模板量出来的数。 */
  function officeCtlPaperSelect() {
    var sizes = [
      { label: 'A4', w: 595.28, h: 841.89 },
      { label: 'Letter', w: 612, h: 792 },
      { label: 'Legal', w: 612, h: 1008 },
      { label: 'B5', w: 498.9, h: 708.7 },
      { label: '16K', w: 744.09, h: 1051.18 },
    ];
    return fmFmtSelect({
      cls: 'of-ctl-paper',
      title: '纸张大小：一次发页宽与页高两枚（单位磅）。已经选了横向的文档，这一档给的是**纵向的原尺寸**，' +
        '后端会照 orient 交换——与 Word 自己在文件里存的那一对一致',
      placeholder: '纸张',
      items: sizes.map(function (s) {
        return { value: s.label, label: s.label + ' ' + s.w + '×' + s.h, w: s.w, h: s.h };
      }),
      pick: function (it) {
        officeCtlPageSend({ page_w_pt: it.w, page_h_pt: it.h }, '纸张 ' + it.value);
      },
    });
  }

  /** 页边距那一枚预设下拉：四枚一起给。
   *  四档都有出处：常规/窄/宽 是 Word 自己那三档（1 英寸＝72 磅那一套），
   *  公文那一档是 GB/T 9704 的 上 3.7 / 下 3.5 / 左 2.8 / 右 2.6 厘米，按 1cm≈28.35 磅折算。 */
  function officeCtlMarginSelect() {
    var presets = [
      { label: '常规', top: 72, bottom: 72, left: 90, right: 90 },
      { label: '窄', top: 36, bottom: 36, left: 18, right: 18 },
      { label: '宽', top: 72, bottom: 72, left: 216, right: 216 },
      { label: '公文', top: 104.9, bottom: 99.2, left: 79.4, right: 73.7 },
    ];
    return fmFmtSelect({
      cls: 'of-ctl-margin',
      title: '页边距预设：一次发上/下/左/右四枚（磅）。想只改一边请用旁边那四框',
      placeholder: '预设',
      items: presets.map(function (p) {
        return { value: p.label, label: p.label + ' ' + p.top + '/' + p.left, p: p };
      }),
      pick: function (it) {
        var q = it.p;
        officeCtlPageSend({
          margin_top_pt: q.top, margin_bottom_pt: q.bottom,
          margin_left_pt: q.left, margin_right_pt: q.right,
        }, '页边距 ' + it.value);
      },
    });
  }

  /** '布局'那一页的整排控件：八个分组，每组里是该组那几枚。
   *  顺序由 OFFICE_PAGE_GROUPS 定，组内先下拉后数字框（下拉是'挑一档'，数字框是'给个数'，
   *  Word 的功能区也是这个次序）。 */
  function officeCtlBuildLayout() {
    var out = [];
    for (var g = 0; g < OFFICE_PAGE_GROUPS.length; g++) {
      var name = OFFICE_PAGE_GROUPS[g];
      var kids = [];
      if (name === '节') kids.push(officeCtlSectionSelect());
      if (name === '纸张') kids.push(officeCtlPaperSelect());
      if (name === '页边距') kids.push(officeCtlMarginSelect());
      for (var i = 0; i < OFFICE_PAGE_ENUMS.length; i++) {
        if (OFFICE_PAGE_ENUMS[i].group === name) kids.push(officeCtlEnum(OFFICE_PAGE_ENUMS[i]));
      }
      for (var j = 0; j < OFFICE_PAGE_NUMS.length; j++) {
        if (OFFICE_PAGE_NUMS[j].group === name) kids.push(officeCtlNum(OFFICE_PAGE_NUMS[j]));
      }
      out.push(fmFmtGroup(kids, name));
    }
    return out;
  }

  // ──── 插入那一页 ────

  /** 插一段带文字的新段。
   *  before 决定落在光标段之前还是之后——两枚钮分开画而不做成一枚'插入段落'：
   *  Word 里那一枚默认往光标后插，而公文里'标题前面加一段'同样常见，猜一边就会插错一边。
   *  文字一定要给：后端明确拒'插一枚什么都不是的空段'（word_tools.go 那句'多半是手滑'），
   *  而 promptDialog 把空串当成取消，所以这一路根本发不出空段——想空段就删掉刚插的那一段。 */
  function officeCtlInsertPara(before) {
    if (!FmtState.caret) { toast('先在纸面上点一段——插在哪一段的前后由它决定', 'warn'); return; }
    var anchor = FmtState.caret;
    promptDialog(before ? '在这段之前插入一段，写什么？（一次换行会拆成两段）'
      : '在这段之后插入一段，写什么？（一次换行会拆成两段）', '').then(function (v) {
      if (v === null) return;
      var ins = { anchor: anchor, before: !!before, text: v };
      officeCtlEditSend({ inserts: [ins] }, before ? '在这段之前插入一段' : '在这段之后插入一段', false);
    });
  }

  /** 插一段只带分隔符：分页 / 分栏 / 软回车。三档的记法都走 w:br（后端只认这三个词，
   *  见 docx_edit.go 的 validBreak），文字一律不给——那一枚段落里就只剩这一枚分隔符。
   *  与'本段前分页'那一路（w:pageBreakBefore，跟着段落属性走）是两件事，所以四枚钮分开。 */
  function officeCtlInsertBreak(brk, what) {
    if (!FmtState.caret) { toast('先在纸面上点一段——分隔符落在它之后', 'warn'); return; }
    officeCtlEditSend({ inserts: [{ anchor: FmtState.caret, break: brk }] }, what, false);
  }

  /** 改光标段的文字。**不发 old_text**：锚点是每次重排后重新量的，
   *  而 old_text 那一道校验要的是'取到补丁那一刻的整段原文'，从 UI 这一侧递出去
   *  只会因为中间并过一次 run 而报'目标已过期'——那是给用户一句假警告。 */
  function officeCtlRewritePara() {
    if (!FmtState.caret) { toast('先在纸面上点一段', 'warn'); return; }
    var anchor = FmtState.caret;
    promptDialog('把这一段换成什么（整段替换；段内各 run 的直接格式会并到第一枚上）', '').then(function (v) {
      if (v === null) return;
      officeCtlEditSend({ texts: [{ anchor: anchor, new_text: v }] }, '改写这一段', true);
    });
  }

  /** 删掉光标段（先确认）。后端会拒绝带 w:sectPr 的那一段（删了就把整节的页面设置一起删掉），
   *  那一拒会原样出现在提示条里，这里不预先拦——拦就得抄第二份'哪一段带节尾'的判据。 */
  function officeCtlDeletePara() {
    if (!FmtState.caret) { toast('先在纸面上点一段', 'warn'); return; }
    var anchor = FmtState.caret;
    confirmDialog('删掉 ' + anchor + ' 那一段？\n删完可以撤销一步（撤销只留这一步，再往回就得重新打开文件）。')
      .then(function (ok) {
        if (!ok) return;
        officeCtlEditSend({ deletes: [{ anchor: anchor }] }, '删除这一段', false);
      });
  }

  /** 本段前分页：两枚钮（开 / 关）而不是一枚开关。
   *  开关要读当前值，而版式读数里的段读数是 DOM 反推的近似（见 08f 的 fmFmtReadoutFromDom，
   *  它没有这一项）——一枚不知道当前是开是关的钮，按下去只能猜，猜错就是'按了没反应'。 */
  function officeCtlBreakOnPara(on) {
    fmFmtApplyPara({ page_break_before: !!on }, on ? '本段前分页' : '取消本段前分页');
  }

  /** '插入'那一页的分组：段落四件 + 分隔符四件 + 符号那一组（工厂在 15g），
   *  末尾一句灰字说做不到的那几件。 */
  function officeCtlBuildInsert() {
    var paras = fmFmtGroup([
      fmFmtButton({ key: 'of-ins-before', label: '段前插一段', title: '在光标那段之前插入一段（会挪动后面各段的编号，所以插完光标清空）',
        onclick: function () { officeCtlInsertPara(true); } }),
      fmFmtButton({ key: 'of-ins-after', label: '段后插一段', title: '在光标那段之后插入一段',
        onclick: function () { officeCtlInsertPara(false); } }),
      fmFmtButton({ key: 'of-ins-rewrite', label: '改这段文字', title: '整段替换（w:p 里的文字全并到第一枚 run）；段落编号不变，所以光标留着',
        onclick: officeCtlRewritePara }),
      fmFmtButton({ key: 'of-ins-delete', label: '删这段', title: '删掉光标那一段；带页面设置（w:sectPr）的那一段后端会拒并说明理由',
        onclick: officeCtlDeletePara }),
    ], '段落');
    var breaks = fmFmtGroup([
      fmFmtButton({ key: 'of-br-page', label: '分页符', title: '插一段，段首是一枚分页（w:br type="page"）',
        onclick: function () { officeCtlInsertBreak('page', '插入分页符') } }),
      fmFmtButton({ key: 'of-br-column', label: '分栏符', title: '插一段，段首是一枚分栏符（w:br type="column"）',
        onclick: function () { officeCtlInsertBreak('column', '插入分栏符') } }),
      fmFmtButton({ key: 'of-br-line', label: '软回车段', title: '插一段，段首是一枚软回车（w:br 的缺省档，不换段）',
        onclick: function () { officeCtlInsertBreak('line', '插入软回车段') } }),
      fmFmtButton({ key: 'of-pbb-on', label: '本段前分页', title: '给光标那段写 w:pageBreakBefore——分页跟着段落走，插进来的一页会留在原处',
        onclick: function () { officeCtlBreakOnPara(true); } }),
      fmFmtButton({ key: 'of-pbb-off', label: '取消', title: '明写关掉 w:pageBreakBefore（false 是「写了关掉」，与没写不同一档）',
        onclick: function () { officeCtlBreakOnPara(false); } }),
    ], '分隔符');
    return [paras, breaks, officeCtlInsertSymbolGroup(), fmFmtGroup([
      officeCtlHint('表格 / 图片 / 超链接 / 书签：这一页在这一版放不了——wordproc 只改已有的字、段与节，' +
        '不造新的部件（关系表与 media 那一族还没有写侧）。'),
    ], '本版做不到')];
  }

  // ──── 视图那一页（docx 那一路）────

  /** '视图'这一页只改**这一窗怎么看这份文件**，一枚补丁都不发：文件里的字与版式一个字节都不动。
   *  画出来的每一枚都必须真的动得了屏上已有的那一层（用户裁定：不许画假旋钮）：
   *    导航窗格 —— 走 08g 那一句 fmNavToggleCollapse（左栏那一格的收起态只有那一个出口）；
   *    缩小/100%/放大 —— 走 08g 那一句 fmNavZoom（--doc-zoom 只有那一个写侧，右下角那条读数自己跟着变）。
   *  参考图上另外两组一枚都不画：页面/阅读/大纲/草稿这一窗只有一种排法（没有第二份渲染器），
   *  标尺与网格线纸面上根本没那层刻度（勾了也没东西可关），新建窗口/拆分这一窗只有一张覆盖层。
   *  那些句话由下面那一组灰字点名说清，而不是留一排按下去不动的钮。 */
  function officeCtlBuildView() {
    var nav = fmFmtButton({
      key: 'of-view-nav', label: '导航窗格',
      title: '收起或展开左边那一栏大纲名单——与名单头上那一行（▾/▸）是同一件事，两处都走 08g 那一句',
      onclick: function () {
        fmNavToggleCollapse();
        // 调完重画这一页：这一枚的按下态跟的是 FmNavState.collapsed，
        // 不重画就停在上一档——左栏已经收了而钮还亮着，那是屏上一句假话。
        officeTabCtlPaint('docx', '视图');
      },
    });
    // 按下态读的是**界面自己**的状态，不是文件里写着什么：这一枚不必像'开始'那一排的布尔
    // 拆成写开/写关两枚——那两枚拆是因为纸面读不出文件的态，而这一枚本来就归这一窗管。
    nav.classList.toggle('on', !FmNavState.collapsed);

    return [
      fmFmtGroup([nav], '显示'),
      fmFmtGroup([
        fmFmtButton({ key: 'of-view-zoom-out', label: '缩小', title: '纸面缩一档（步长与右下角那一档同一条链，读数是同一枚）',
          onclick: function () { fmNavZoom(-1); } }),
        fmFmtButton({ key: 'of-view-zoom-reset', label: '100%', title: '回到 100%',
          onclick: function () { fmNavZoom(0); } }),
        fmFmtButton({ key: 'of-view-zoom-in', label: '放大', title: '纸面放大一档',
          onclick: function () { fmNavZoom(1); } }),
      ], '缩放'),
      fmFmtGroup([
        officeCtlHint('视图模式（页面／阅读／大纲／草稿）这一窗只有版面那一种排法；标尺与网格线纸面上没画那层刻度；'
          + '页宽那一档要按窗口宽现量再定倍数，这一窗的倍数只由上面那三枚走；新建窗口／拆分／切换窗口——这一窗是一张覆盖层。'
          + '做不到的这些不画成按下去不动的钮。'),
      ], '本版做不到'),
    ];
  }

  // ──── 插入那一页（pptx 那一路）────

  /** '插入'那一页在 pptx 上只有一枚真控件：把点着那一段的文字换掉。
   *  为什么只有一枚：docproc 给 pptx 的那一格只有 CapPatch，它只换那一枚 <a:t> 的文本；
   *  图片 / 形状 / 文本框 / 主题 / 切换 / 动画在后面那几页上，全都没有发射器。
   *  落点不在这里量：15d 在点着形状那一刻就把锚点记下了（officeDeckTarget），
   *  而'开始'那一排的回显行上明写着'锚点'那一格——按钮按下去会改到哪，用户点之前就看得见。 */
  function officeCtlBuildPptx() {
    return [
      fmFmtGroup([
        fmFmtButton({ key: 'of-ppt-rewrite', label: '改这段文字',
          title: '把点着那一段整段换成新的文字（锚点 s:张号.p:段号；段内各 run 的字式会并到第一枚上）',
          onclick: officeCtlPptxRewrite }),
        officeCtlHint('先在画布上点一段文字。「插入」这一页只改文字：形状、图片与主题这一版都没有写侧。'),
      ], '文字'),
      fmFmtGroup([
        officeCtlHint('图片 / 形状 / 文本框 / 主题 / 切换 / 动画：这一页在这一版放不了——docproc 给 pptx 的那一格' +
          '只换已有的字，不造新的部件（关系表与 media 那一族还没有写侧）。'),
      ], '本版做不到'),
    ];
  }

  /** 改 pptx 点着那一段的文字。**不带 old_text**，与 docx 那一路 officeCtlRewritePara 同一条理由：
   *  锚点是每次重排之后重新量的，而 old_text 那道校验要的是'取到补丁那一刻的整段原文'，
   *  从 UI 递出去只会因为中间并过一次 run 而报'目标已过期'——那是给用户一句假警告。
   *  清空那一档走不到：promptDialog 把空串当取消，所以这一路发不出空段（与 docx 的插段同一条形状）。 */
  function officeCtlPptxRewrite() {
    var t = officeDeckTarget();
    if (!t || !t.anchor) { toast('先在画布上点一段文字——改哪一段由它决定', 'warn'); return; }
    promptDialog('把 ' + t.anchor + ' 那一段换成什么（整段替换；段内各 run 的字式会并到第一枚上）', '')
      .then(function (v) {
        if (v === null) return;
        officePatchSend(t.anchor, v, '改 ' + t.anchor + ' 那一段');
      });
  }

  // ──── 视图那一页（pptx 那一路）────

  /** pptx 的'视图'与上面 docx 那一路同族：一枚补丁都不发，改的是**这一窗怎么看这份文件**。
   *  参考项目（ImpressRibbonView.slint）这一页有四组十三枚，文件头自己写着'纯UI骨架，所有按钮为空壳'，
   *  整页唯一接了线的是'幻灯片母版'那一枚——它进的是另一页的母版编辑器。所以"对齐参考项目"
   *  在这儿不等于照抄那十三枚：抄过来就是十三枚按下去不动的假钮（用户裁定：不许画假旋钮）。
   *  这一窗只画按得动的那四枚，剩下的由最后一组灰字点名说清：
   *    缩略图窗格 —— 走 08g 那一句 fmNavToggleCollapse（左栏收起态只有那一个出口；pptx 这一档下
   *      它收的是那一栏缩略图，29 片那两条 flex-basis 160px／26px 就是它量得出的形状）；
   *    缩小/100%/放大 —— 走 08g 那一句 fmNavZoom（三形共用同一层缩放：08e 那三条分支都把
   *      --doc-zoom 挂在 .fm-doc-pages 上，pptx 那一支的 .ws-slide 也在同一层里）。
   *  视图模式（普通／大纲／幻灯片浏览／备注页面／阅读）不画：这一窗只有一种排法，没有第二份渲染器，
   *  而左边那一栏缩略图本来就是'浏览'在这一窗里的形状（换到'幻灯片放映'那一页才给整屏的画面）。
   *  标尺／网格线／参考线不画：纸面上根本没画那层刻度，勾了也没东西可关。
   *  幻灯片／讲义／备注母版不画：母版与版式带进来的装饰由后端烘进每一张里画（15d 那句'不领号'说的
   *  就是这一族），这一窗没有母版编辑器。
   *  适应窗口不画：它要按窗口宽现量再定倍数，而这一窗的倍数只由上面那三枚走（与 docx 那一路同一条裁定）。 */
  function officeCtlBuildDeckView() {
    var rail = fmFmtButton({
      key: 'of-view-rail', label: '缩略图窗格',
      title: '收起或展开左边那一栏幻灯片缩略图——与名单头上那一行（▾/▸）走的是同一句，两处都收得动',
      onclick: function () {
        fmNavToggleCollapse();
        // 与 docx 那一路同一条理由：这一枚的按下态跟的是 FmNavState.collapsed，
        // 不重画就停在上一档——栏已经收了而钮还亮着，那是屏上一句假话。
        officeTabCtlPaint('pptx', '视图');
      },
    });
    rail.classList.toggle('on', !FmNavState.collapsed);

    return [
      fmFmtGroup([rail], '显示'),
      fmFmtGroup([
        fmFmtButton({ key: 'of-view-zoom-out', label: '缩小', title: '画布缩一档（步长与右下角那一档同一条链，读数是同一枚）',
          onclick: function () { fmNavZoom(-1); } }),
        fmFmtButton({ key: 'of-view-zoom-reset', label: '100%', title: '画布回到 100%',
          onclick: function () { fmNavZoom(0); } }),
        fmFmtButton({ key: 'of-view-zoom-in', label: '放大', title: '画布放大一档',
          onclick: function () { fmNavZoom(1); } }),
      ], '缩放'),
      fmFmtGroup([
        officeCtlHint('视图模式（普通／大纲／幻灯片浏览／备注页面／阅读）这一窗只有画布那一种排法，'
          + '整屏的画面长在「幻灯片放映」那一页；标尺、网格线与参考线纸面上没画那层刻度；'
          + '幻灯片／讲义／备注母版这一窗没有母版编辑器；适应窗口要按窗口宽现量倍数，这一窗的倍数只由上面那三枚走。'
          + '做不到的这些不画成按下去不动的钮。'),
      ], '本版做不到'),
    ];
  }

  // ──── 视图那一页（xlsx 那一路）────

  /** 这一窗看网格的看法（一枚：缺省格线）。它不是文件的属性——文件里写了边框的那些格由后端
   *  烘进格子的 inline（src/internal/sheetproc/html.go 那一族），inline 压得过 24 片那两条缺省线，
   *  所以 29 片那一条 of-no-grid 正好只关掉'文件没写'的那两道，与 Excel 那一枚'网格线'同一口径。
   *  状态只有 officeSheetViewToggleGrid 这一个写侧，屏上那枚的按下态读的就是这一枚。 */
  var OfficeSheetViewState = { grid: true };

  /** 收/显缺省格线：只换 #officeView 上那一枚根类（可见性只由根类管那条纪律），不落一个字。 */
  function officeSheetViewToggleGrid() {
    OfficeSheetViewState.grid = !OfficeSheetViewState.grid;
    var root = $('#officeView');
    if (root) root.classList.toggle('of-no-grid', !OfficeSheetViewState.grid);
  }

  /** xlsx 的'视图'与上面两路同族：一枚补丁都不发，改的是这一窗怎么看这张表。
   *  参考项目（CalcRibbonView.slint）这一页那一串同样自己写着'纯UI骨架，所有按钮为空壳'，
   *  抄过来就是一排按下去不动的假钮（用户裁定：不许画假旋钮）。这一窗画五枚：
   *    网格线 —— 上面那一句 officeSheetViewToggleGrid（唯一改这一窗看法而不改文件的开关）；
   *    缩小/100%/放大 —— 08g 那一句 fmNavZoom：三形共用同一层缩放（08e 那三条分支都把 --doc-zoom
   *      挂在 .fm-doc-pages 上，xlsx 那一支的 .ws-cell 也在同一层里，所以这一档对表格是真生效的，
   *      e2e 那一本按 td 的实量宽度判它）。
   *  其余的不画，且逐条点名说清（最后一组灰字）：
   *    编辑栏显隐 —— 那一栏的显隐已经由 15 片按形挂死（xlsx 有、另两形没有），再挂一枚用户开关
   *      就是两处管同一枚元素的显隐；
   *    行列标题 —— 坐标槽那两道的 sticky top/left 由后端按列头高/行号宽写进 inline，
   *      收掉槽就把那些位移错开，画出来是一张错位网格；
   *    冻结窗格／拆分 —— 冻结哪一行哪一列是文件里写着的 pane，这一窗照它 sticky，前端没有第二种冻法；
   *    视图模式（普通／分页预览／幕布）—— 这一窗只有'普通'那一种排法，没有第二份渲染器；
   *    显示公式 —— 格子里显示的是引擎算出的值，换成公式串要重排整张表的内容，那不是看法；
   *    标尺与参考线 —— 网格上没画那层刻度；适应窗口 —— 倍数只由上面那三枚走。 */
  function officeCtlBuildSheetView() {
    var grid = fmFmtButton({
      key: 'of-view-grid', label: '网格线',
      title: '收起或显出文件里没写的那两道缺省格线（右边与下边）——表格外缘那一道与左边那栏行号不动；'
        + '文件里自己写了边框的那些格照旧显形，这一枚不改它们',
      onclick: function () {
        officeSheetViewToggleGrid();
        // 与另两路同一条理由：这一枚的按下态跟的是 OfficeSheetViewState.grid，
        // 不重画就停在上一档——线已经收了而钮还亮着，那是屏上一句假话。
        officeTabCtlPaint('xlsx', '视图');
      },
    });
    grid.classList.toggle('on', OfficeSheetViewState.grid);

    return [
      fmFmtGroup([grid], '显示'),
      fmFmtGroup([
        fmFmtButton({ key: 'of-view-zoom-out', label: '缩小', title: '表格缩一档（步长与右下角那一档同一条链，读数是同一枚）',
          onclick: function () { fmNavZoom(-1); } }),
        fmFmtButton({ key: 'of-view-zoom-reset', label: '100%', title: '表格回到 100%',
          onclick: function () { fmNavZoom(0); } }),
        fmFmtButton({ key: 'of-view-zoom-in', label: '放大', title: '表格放大一档',
          onclick: function () { fmNavZoom(1); } }),
      ], '缩放'),
      fmFmtGroup([
        officeCtlHint('编辑栏那一行的显隐已由这一形有没有那一栏决定，再挂一枚开关就是两处管同一枚元素；'
          + '行列标题那两道槽的吸顶位移写在文件的量里，收掉槽会把冻结列错开；冻结窗格与拆分读的是文件里'
          + '写着的 pane；视图模式（普通／分页预览／幕布）这一窗只有普通那一种排法；显示公式要重排整张表'
          + '的内容、不是换一种看法；标尺与参考线网格上没画那层刻度。做不到的这些不画成按下去不动的钮。'),
      ], '本版做不到'),
    ];
  }

  // ═══════════════════════════════════════════════════════════════
  // '开始'那一页的补充控件行（办公窗独有，与 08f 那条工具栏同时显形）
  //
  // 为什么要有这一排：wordproc 那两张字段表（impl/word_fields.go 的 wordCharFields 16 枚、
  // wordParaFields 21 枚）里，有 19 枚是后端改得动、而这一窗没有任何入口的——08f 那条工具栏
  // 只画了它自己那 10 枚字符 + 8 枚段落。'工具与模型能写、界面上说不出'就是暗参数。
  // 围栏 11 现在把两边按集合逐条对齐：谁落后谁红，不靠人记得。
  //
  // 为什么不并进 08f 那条工具栏：那一条是文件弹窗与办公窗**共用**的 DOM
  // （dsEl('bar') 按当前那面换 id），往它上面加钮就改了原预览页的外观（用户裁定：一字不改）。
  // 所以这一排住在办公窗独有的 #ofTabCtl 里，由一条新根类 of-start-ctl 让它与工具栏同时显形
  // ——'开始'从此是唯一允许两排同时亮的（其余各页仍由 of-tab-ctl 单排互斥）。
  //
  // 三条读数口径：
  //   ① 回显只读光标段那一枚 <p> 自己写的 inline 样式——那是版式出口按文件里那条声明落的
  //      （wordproc/impl/docx_html.go 的 paraStyle）。不用 getComputedStyle：它会把 24 片
  //      那三条界面例外算成'文件说的'，与围栏 ⑤ 同一条口径。
  //   ② 单位是证据的一部分：缩进那几枚各有磅与字符两种记法，出口按写进来的那一枚落
  //      （见 docx_html.go 的 indentCSS），所以 '2em' 就是'文件写的是字符'、'24pt' 就是'写的是磅'。
  //      把 2em 折成 2 磅发回去，会把两字符缩进抹成 2 磅——因此那一框只认 pt，读到 em 就留空。
  //   ③ 留空与 0 分家：读不出是空框，0 是文件里真写了 0。这一排的 title 与末尾那句灰字
  //      把'为什么空'说清楚，而不是给一个看着像读数的占位数。
  //
  // 布尔那 10 枚为什么画成两枚钮而不是一枚开关：keep_next / widow_control / kinsoku 那几族
  // 不影响 HTML 的计算值，版式出口里没有它们，所以'此刻是开是关'这一窗读不出来。一枚不知道
  // 当前值的开关按下去只能猜，而猜错的这一下会写进文件——两枚明写的钮各发 true / false，
  // 与'本段前分页'那两枚（of-pbb-on / of-pbb-off）同一个形状。
  // ═══════════════════════════════════════════════════════════════

  /** 段落族这一排要补的数字：key＝后端字段名，css＝版式出口落的那条 inline 样式名。
   *  css 缺席＝这一档在 HTML 里没有投影（indent_right_chars 就是：出口只把磅落进 margin-right），
   *  那一框因此永远空着，title 里说清为什么空。 */
  var OFFICE_START_PARA_NUMS = [
    { key: 'space_before_pt', group: '间距', label: '段前（磅）', css: 'margin-top', who: 'para' },
    { key: 'space_after_pt', group: '间距', label: '段后（磅）', css: 'margin-bottom', who: 'para' },
    { key: 'indent_left_pt', group: '缩进', label: '左缩（磅）', css: 'margin-left', who: 'para',
      title: '左缩进按磅写。文件里那一档若是字符（margin-left 写着 em），这一框留空——两种记法不互相折算' },
    { key: 'indent_right_pt', group: '缩进', label: '右缩（磅）', css: 'margin-right', who: 'para' },
    { key: 'indent_first_pt', group: '缩进', label: '首行（磅）', css: 'text-indent', who: 'para', neg: true,
      title: '首行缩进按磅写，负数＝悬挂缩进' },
    { key: 'indent_right_chars', group: '缩进', label: '右缩（字符）', who: 'para',
      title: '右缩进按字符写（换字号仍然等宽）。版式出口里没有这一档的投影，所以这一框读不出当前值' },
  ];

  /** 字符族这一排要补的数字：版式出口里没有 letter-spacing 之类的投影，三枚都读不出当前值，
   *  所以都不给 css——它们是真的发得出去的补丁（写侧认这些键），只是这一窗说不出'文件里此刻是什么'。
   *  取值域抄写侧那张表的 desc（spacing ±1584、scale 1…600、kern 0…1638），不另起一套。 */
  var OFFICE_START_CHAR_NUMS = [
    { key: 'spacing_pt', group: '字符度量', label: '字间距（磅）', who: 'char', neg: true, min: -1584, max: 1584,
      title: '字符间距（负数＝收紧）。这一档在版式出口里没有投影，框里空着说的是「读不出当前值」' },
    { key: 'scale_pct', group: '字符度量', label: '横向缩放（%）', who: 'char', int: true, min: 1, max: 600,
      title: '字符横向缩放百分比。同上，这一窗读不出文件里此刻是多少' },
    { key: 'kern_pt', group: '字符度量', label: '自动缩放起算（磅）', who: 'char', int: true, min: 0, max: 1638,
      title: '字号自动缩放的起算磅值（0＝关）。同上' },
  ];

  /** 这一排那 10 枚开关：who 决定发 char 补丁还是 para 补丁；两枚钮各发 true / false。
   *  读不出的理由统一写在 title 里（见 officeStartBoolPair），这里只给各档自己的语义。 */
  var OFFICE_START_BOOLS = [
    { key: 'keep_next', group: '段落保持', label: '与下段同页', who: 'para' },
    { key: 'keep_lines', group: '段落保持', label: '段中不分页', who: 'para' },
    { key: 'widow_control', group: '段落保持', label: '孤行控制', who: 'para' },
    { key: 'snap_to_grid', group: '段落保持', label: '对齐文档网格', who: 'para' },
    { key: 'contextual_spacing', group: '段落保持', label: '同样式不叠加段后距', who: 'para' },
    { key: 'kinsoku', group: '中文排版', label: '中文禁则', who: 'para' },
    { key: 'word_wrap', group: '中文排版', label: '中文间断行', who: 'para' },
    { key: 'caps', group: '字符写法', label: '全部大写', who: 'char' },
    { key: 'small_caps', group: '字符写法', label: '小型大写', who: 'char' },
    { key: 'hidden', group: '字符写法', label: '隐藏文字', who: 'char' },
  ];

  /** 这一排按组走的名单（与上面三张表里的 group 一一对应；少了哪一组，那一组的控件就画不出来）。 */
  var OFFICE_START_GROUPS = ['间距', '缩进', '字符度量', '段落保持', '中文排版', '字符写法'];

  /** 光标段那一枚 <p> 在纸面上的节点。没有光标回 null——这一排的每一件都以它为准，
   *  与'插入'那一页同一条纪律（宁可什么都不发，也不猜要改哪一段）。 */
  function officeStartParaEl() {
    var a = FmtState.caret;
    var paper = a ? dsEl('paper') : null;
    if (!paper || !paper.querySelector) return null;
    return paper.querySelector('p[data-anchor="' + a + '"]');
  }

  /** '12pt' / '12.5pt' → 数；带 em、带 %、或压根没写 → 空串（也就是留空框）。
   *  只认 pt 这一种单位：缩进那两枚的字符记法在 HTML 里是 em，把它当磅发回去就是换了币种改文件。
   *  为什么不复用 08f 的 fmFmtInlinePt：那一枚把'没写到'与'负数'都折成 0，正好抹掉这一排要说的
   *  两件事——空框（读不出）与 0（文件里真写了 0）必须分家，而首行缩进的负数是悬挂缩进、不是 0。
   *  取原串那一步仍交给 fmFmtInlineOf：同一句'只读 style 属性'不写第二份。 */
  function officeStartInlinePt(el, prop) {
    var s = fmFmtInlineOf(el, prop);
    if (!/^-?[0-9.]+pt$/.test(s)) return '';
    var n = parseFloat(s);
    return isFinite(n) ? n : '';
  }

  /** 这一排共用的发件口：按 who 选段落补丁还是字符补丁。两族都要求先点着一段，
   *  那一句提示由 08f 的 fmFmtApplyPara / fmFmtApplyChar 自己给（唯一出处，这里不复述第二份）。 */
  function officeStartApply(who, patch, what) {
    if (who === 'char') fmFmtApplyChar(patch, what);
    else fmFmtApplyPara(patch, what);
  }

  /** 把这一排每一框的值换成'光标段此刻写着什么'（点另一段、换一份文件、一次改动落盘之后都走这里）。
   *  只碰带回填口的那几枚 input：布尔那 20 枚钮没有读数可跟，布局/插入那两页的下拉由
   *  officeCtlEchoValues 管，两边互不打扰。 */
  function officeStartEchoValues() {
    var box = $('#ofTabCtl');
    if (!box || !box.querySelectorAll) return;
    box.querySelectorAll('input[data-of-key]').forEach(function (one) {
      if (typeof one._ofStartEcho === 'function') one._ofStartEcho();
    });
  }

  /** 一枚数字框：标签在上、值在下（与'布局'那一页同一族形状）。
   *  与 officeCtlNum 分开而不是加参数共用：那一张读的是 FmtState.pages 里那一节的页面读数，
   *  这一张读的是光标段自己写的 inline 样式——两个来源，混进一台工厂就会有一处读错源。 */
  function officeStartNum(o) {
    var wrap = document.createElement('label');
    wrap.className = 'of-ctl-num';
    wrap.title = o.title || '';
    var k = document.createElement('span');
    k.className = 'of-ctl-k';
    k.textContent = o.label;
    var v = document.createElement('input');
    v.type = 'text';
    v.className = 'of-ctl-v';
    v.spellcheck = false;
    v.setAttribute('data-of-key', o.key);
    var echo = function () {
      return o.css ? officeStartInlinePt(officeStartParaEl(), o.css) : '';
    };
    // 回填口挂在框自己身上：换一段／换一份文件时 officeStartEchoValues 逐个问它，
    // 不必再拿 data-of-key 回头查那张表（查表就是第二份'哪一枚读哪条样式'的出处）。
    v._ofStartEcho = function () { v.value = officeCtlNumText(echo(), o.int); };
    v._ofStartEcho();
    // 数写得不合法时把框擦回读数：留下用户刚敲的那串，等于界面上说'这个数生效了'。
    var restore = function () { v._ofStartEcho(); };
    v.addEventListener('change', function () {
      var raw = String(v.value || '').trim();
      if (raw === '') return; // 空串＝这一档没意见，不发（发一次零补丁就白留一份撤销快照）
      var n = o.int ? parseInt(raw, 10) : parseFloat(raw);
      if (!isFinite(n)) { toast(o.label + ' 要的是一个数', 'warn'); restore(); return; }
      if (o.min != null && n < o.min) { toast(o.label + ' 不能小于 ' + o.min, 'warn'); restore(); return; }
      if (o.max != null && n > o.max) { toast(o.label + ' 不能大于 ' + o.max, 'warn'); restore(); return; }
      if (!o.neg && n < 0) { toast(o.label + ' 不能是负数', 'warn'); restore(); return; }
      var patch = {};
      patch[o.key] = o.int ? Math.round(n) : n;
      officeStartApply(o.who, patch, o.label + ' ' + n);
    });
    wrap.appendChild(k);
    wrap.appendChild(v);
    return wrap;
  }

  /** 工具栏每同步一次就跟上一次（08f 的 fmFmtSyncBar 调）：点另一段、换一份文件、
   *  一笔改动落盘之后，'开始'那一排那几框读的都是**光标段**自己写的样式，不跟就写着上一段的数。
   *  两道闸：这一排亮着（of-start-ctl 只由 15b 在'开始'+有工具栏时点起来）、且办公面正是当前那张面
   *  （08l 口径①）——在文件弹窗里点一段时，那张没打开的窗里的框不该跟着动。 */
  function officeStartSyncBar() {
    var win = $('#officeView');
    if (!win || !win.classList.contains('of-start-ctl')) return;
    if (docSurfaceGet() !== 'office') return;
    officeStartEchoValues();
  }

  /** 一枚开关的一行（档名 + 开 / 关两枚短钮），回**一枚**节点而不是两枚：
   *  两枚长字钮横排会把整组撑歪（图2 没对齐的最大来源），竖排又得让皮去猜哪两枚是一对。
   *  派发名仍带 of- 前缀、仍是 -on / -off 两枚，与后端字段名区分开（围栏 ⑧ 那条判据）；
   *  钮上只写「开 / 关」，档名挪到左边那一格——说的还是同一件事，占宽少了三分之二。 */
  function officeStartBoolPair(o) {
    var send = function (on) {
      var patch = {};
      patch[o.key] = on;
      officeStartApply(o.who, patch, o.label + (on ? '：开' : '：关'));
    };
    var why = '版式出口里没有这一档的投影，这一窗读不出文件里此刻是开是关——两枚钮各写一个确定的值，' +
      '不用一枚会猜当前值的开关';
    var row = document.createElement('span');
    row.className = 'of-bool-row';
    var k = document.createElement('span');
    k.className = 'of-bool-k';
    k.textContent = o.label;
    row.appendChild(k);
    row.appendChild(fmFmtButton({ key: 'of-st-' + o.key + '-on', label: '开',
      title: o.label + '，写 ' + o.key + '=true。' + why,
      onclick: function () { send(true); } }));
    row.appendChild(fmFmtButton({ key: 'of-st-' + o.key + '-off', label: '关',
      title: o.label + '，写 ' + o.key + '=false（明写关掉，与没写不同一档）。' + why,
      onclick: function () { send(false); } }));
    return row;
  }

  /** '开始'那一页的补充控件行：六组各收 group 对上自己的那些枚；这一排只有那六组，没有说明带（对齐参照项目的 Word 画面）。
   *  按 group 走两张数字表 + 一张开关表，而不是各写一段 appendChild：添一枚键的人只需要在表里
   *  添一行，不必记得还有第四处（组名单）要改。
   *  开关那一族收进一枚 .of-bools 网格再作为**一个**孩子交给组：五枚一行横排会把组撑到
   *  比邻居高三行（名字带各压各的），网格两列折行让同一组共享一个底边（图1 的 RibbonGroup 形状）。 */
  function officeCtlBuildStart() {
    var nums = OFFICE_START_PARA_NUMS.concat(OFFICE_START_CHAR_NUMS);
    var out = [];
    for (var g = 0; g < OFFICE_START_GROUPS.length; g++) {
      var name = OFFICE_START_GROUPS[g];
      var kids = [];
      for (var i = 0; i < nums.length; i++) {
        if (nums[i].group === name) kids.push(officeStartNum(nums[i]));
      }
      var bools = [];
      for (var j = 0; j < OFFICE_START_BOOLS.length; j++) {
        if (OFFICE_START_BOOLS[j].group === name) bools.push(officeStartBoolPair(OFFICE_START_BOOLS[j]));
      }
      if (bools.length) {
        var col = document.createElement('div');
        col.className = 'of-bools';
        for (var b = 0; b < bools.length; b++) col.appendChild(bools[b]);
        kids.push(col);
      }
      out.push(fmFmtGroup(kids, name));
    }
    return out;
  }
