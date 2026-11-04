  // ==================================================== 版式预览的编辑工具栏（Word 风格）
  //
  // 为什么要有这一族：后端 word_format / word_typeset 早就改得了字体、字号、对齐、边距，
  // 但预览页只看得见、改不着——用户在 Word 里点一下加粗是肌肉记忆，在这儿却要回聊天窗
  // 让模型代劳。这条链把「看」与「改」合到一个地方：选中文字或光标停在某段上，点按钮即改。
  //
  // 三条口径：
  //   ① 落盘走 files/doc-format（不是 word_format 那枚工具）。工具层那条链是给模型的，
  //      走 agentloop；用户在预览里点一下按钮不该变成一次 LLM 往返。这条是同一份能力的 HTTP 直连。
  //   ② 记法与后端**同源**：锚点 p:N / p:N.r:M 与 doc_read 报给模型的完全一样；
  //      字符/段落补丁的字段名、枚举值也和后端 wordCharFields / wordParaFields 同表
  //      （后端 filesDocFormat 用的是 ParseFormatRequest，就是那张表）。
  //      所以这里发出去的 JSON，模型也能发；模型能发的，这里也认。
  //   ③ 改完立刻重排（重发 doc-layout）。不乐观更新 DOM：文件才是真相，预览必须照文件长，
  //      否则「界面变了、文件没变」这种事会在用户保存后咬人一口。
  //
  // 编辑粒度两种都支持（用户 2026-10-13 裁定）：
  //   · 选区改：在预览里用鼠标选中若干文字，或点一下某个段落把光标放上去 → 字符格式按选区、
  //     段落格式按光标所在段。
  //   · 整篇/整节改：工具栏右端「页面设置」与「默认值」两个入口，走 word_typeset 那一族。
  //
  // 撤销：后端每一次改动前把文件字节留一份快照（栈），「撤销」回退一步。只留一步——
  // 再多就是版本管理，那属于任务回退（08c）那一族，不该在预览里另起一套。

  var DOC_FORMAT_API = '/files/doc-format';

  // ──── 工具栏的按钮表 ────
  //
  // 一张表同时产出「按钮长什么样」与「点下去发什么字段」。为什么不让两处各写一遍：
  // 按钮上的图标、提示与它发的字段名分头维护，一旦某个字段改名，症状是「按钮还在、
  // 点了没反应」——没有编译期信号，也没人会把按钮和 JSON 键联想到一起。
  //
  // 每一枚 action 的 char / para 就是发给后端的补丁片段（键名与后端字段表同源）。
  // toggle=true 的按钮读当前状态取反（加粗↔取消加粗），其余点一次发一个固定值。
  //
  // 造这些控件的工厂（fmFmtButton / fmFmtGroup / fmFmtSelect 与 FMT_ICONS 那张图标表）
  // 住在 08h-doc-ribbon-controls.js：那一份只认调用方递进来的表，读不到任何文档状态。

  /** 字符族按钮：作用于选区（没有选区时作用于光标所在段的全部 run）。 */
  var FMT_CHAR_BUTTONS = [
    { key: 'bold', label: 'B', title: '加粗', css: 'b', toggle: 'bold', char: { bold: true } },
    { key: 'italic', label: 'I', title: '斜体', css: 'i', toggle: 'italic', char: { italic: true } },
    { key: 'underline', label: 'U', title: '下划线', css: 'u', toggle: 'underline', char: { underline: 'single' } },
    { key: 'strike', label: 'S', title: '删除线', css: 's', toggle: 'strike', char: { strike: true } },
    { key: 'super', label: 'x²', title: '上标', css: 'sup', toggle: 'vert_align', char: { vert_align: 'superscript' } },
    { key: 'sub', label: 'x₂', title: '下标', css: 'sub', toggle: 'vert_align', char: { vert_align: 'subscript' } },
  ];

  /** 字号档：Word 的常用字号码表。每一档发 size_pt（半磅精度后端自己收）。 */
  var FMT_SIZES = [
    { label: '初号', pt: 42 }, { label: '小初', pt: 36 }, { label: '一号', pt: 26 }, { label: '小一', pt: 24 },
    { label: '二号', pt: 22 }, { label: '小二', pt: 18 }, { label: '三号', pt: 16 }, { label: '小三', pt: 15 },
    { label: '四号', pt: 14 }, { label: '小四', pt: 12 }, { label: '五号', pt: 10.5 }, { label: '小五', pt: 9 },
    { label: '六号', pt: 7.5 }, { label: '小六', pt: 6.5 }, { label: '七号', pt: 5.5 }, { label: '八号', pt: 5 },
  ];

  /** 对齐：值就是 OOXML 的记法（两端对齐在文件里叫 both，不是 justify）。 */
  var FMT_ALIGNS = [
    { key: 'left', icon: 'al-left', title: '左对齐', para: { align: 'left' } },
    { key: 'center', icon: 'al-center', title: '居中', para: { align: 'center' } },
    { key: 'right', icon: 'al-right', title: '右对齐', para: { align: 'right' } },
    { key: 'both', icon: 'al-both', title: '两端对齐', para: { align: 'both' } },
  ];

  /** 行距：auto 那档的 value 是倍数，atLeast/exact 是磅。 */
  var FMT_LINES = [
    { label: '1.0', title: '单倍行距', para: { line_rule: 'auto', line_value: 1 } },
    { label: '1.5', title: '1.5 倍行距', para: { line_rule: 'auto', line_value: 1.5 } },
    { label: '2.0', title: '2 倍行距', para: { line_rule: 'auto', line_value: 2 } },
  ];

  /** 首行缩进那两枚：中文公文的一条固定需求，写成 chars（换字号仍然对齐）。
   *  左缩进不在这里——它走下面那对「增减」，因为增减要的是「在当前值上挪一档」，
   *  写死一个绝对值会把用户已经缩进去的量一把抹平。 */
  var FMT_INDENTS = [
    { key: 'in2', label: '首行 2 字', title: '首行缩进 2 字符', para: { indent_first_chars: 2 } },
    { key: 'out2', label: '首行 0', title: '取消首行缩进', para: { indent_first_chars: 0 } },
  ];

  /** 「增加/减少缩进量」一档挪多少**字符**。
   *
   *  Word 那两枚钮挪的是一个制表位：英文口径 0.5 英寸，中文模板里是 2 字符。
   *  这里选 chars 而不是磅，与后端那两枚 *Chars 字段同一个币种——
   *  写成磅的话字号一变，缩进就不再是「两字」（见 spi.ParaPatch 顶部那条两套单位的理由）。 */
  var FM_INDENT_STEP_CHARS = 2;

  /** 行高亮底色：OOXML 的固定色表（任意十六进制会让 Word 判整份文档损坏）。 */
  var FMT_HIGHLIGHTS = [
    { key: 'yellow', title: '黄色突出', char: { highlight: 'yellow' } },
    { key: 'green', title: '绿色突出', char: { highlight: 'green' } },
    { key: 'cyan', title: '青色突出', char: { highlight: 'cyan' } },
    { key: 'none', title: '取消突出底色', char: { highlight: 'none' } },
  ];

  /** 字体色：常用几档 + 自动（auto＝跟随主题）。 */
  var FMT_COLORS = [
    { key: 'auto', title: '自动颜色', char: { color: 'auto' } },
    { key: '000000', title: '黑色', char: { color: '000000' } },
    { key: 'FF0000', title: '红色', char: { color: 'FF0000' } },
    { key: '0070C0', title: '蓝色', char: { color: '0070C0' } },
    { key: '00B050', title: '绿色', char: { color: '00B050' } },
    { key: 'FF9900', title: '橙色', char: { color: 'FF9900' } },
  ];

  /** 大纲级别：Word 里「正文 / 1 级 … 9 级」那一枚下拉。
   *
   *  为什么这里叫「大纲级别」而不是 Word 界面上那个「样式」：这一条改的是段落属性里的
   *  w:outlineLvl（后端 wordParaFields 的 outline_level，0＝1 级、9＝正文文本），
   *  它**只决定这一段在导航/目录里的位置**，不改字号字体。叫「样式」会让人以为
   *  点一下就变成 Word 的「标题 1」那个样子，而不是——那是把「层级」说成了「外观」。
   *  真要把外观也改了，那得套一条命名样式（style_id），而那是另一件事、另有出处。
   *
   *  九级都列：只列前三级的话，一份写了「4 级标题」的文档回填不出当前值，
   *  下拉会显示空着的「大纲级别」——那是把「文件里有这个值」说成了「没有」。 */
  var FMT_OUTLINES = [{ label: '正文', lvl: 9 }];
  for (var fmtI = 0; fmtI < 9; fmtI++) FMT_OUTLINES.push({ label: (fmtI + 1) + ' 级标题', lvl: fmtI });

  // ──── 运行期状态 ────
  //
  // 选中的是哪些段落/哪些 run：以 data-anchor 为准（后端画每段时带上了 p:N）。
  // 不用浏览器原生 Selection 的字符偏移去反推锚点——那要把一段的文字按 DOM 结构再数一遍，
  // 而「第几个字符属于哪个 run」这件事只有后端数得准（runs 是按 OOXML 切出来的）。
  // 于是选区的语义是：**跨过的整段**，以及段内「有交集的那个 run」。
  var FmtState = {
    path: null,
    // spans: [{anchor, paraAnchor, runIndex|null}]，runIndex 为 null＝整段所有 run
    spans: [],
    // 当前光标段落锚点（没有选区时字符按钮作用于它）
    caret: null,
    // 当前段落的读数（画按钮的按下态用）
    caretPara: null,
    // 两条历史快照还在不在盘上（后端在 doc-layout 与 doc-format 的响应里一并回）。
    // 存成两个布尔而不是「一份快照字节」：快照在后端手上，这一层只该知道「有没有退路」。
    canUndo: false,
    canRedo: false,
    busy: false,
    // 本文档的段落样式清单（doc-layout 的 paraStyles，原样抄自后端读数）。
    // 空数组＝这份文档没有 styles.xml，那一枚下拉就只剩占位项（不是造一条假的「Normal」）。
    styles: [],
    // 每一节的版面读数（doc-layout 的 pages）。键名与写侧 PagePatch 逐字相同，
    // 所以「布局」那一页的控件读它显示当前档、发回去是同一个名字——两处各起一套名字的话，
    // 每次后端改字段表都要手动维护一张映射，分叉的症状是「下拉显示 A4、点下去写的是别的值」。
    // 空数组＝还没装载过（或这一形根本没有版面读数），那一页据此不显形而不是画一排 0。
    pages: [],
    // 文档默认值那一格（doc-layout 的 defaults，来自 styles.xml 的 w:docDefaults）。
    // 空对象＝这一份文件什么默认都没写（新建的 docx 常有），「设计」那一页的每一框因此留空——
    // 留空与 0 在这里必须分家：0 是文件里真写了 0，空是文件没说，而 Word 自己的行为缺省不是文件的内容。
    // 键名与写侧 char／para 那两张字段表逐字相同（后端 appendDefaults 那条理由），发回去是同一个名字。
    defaults: {},
  };

  /** 工具栏挂载：每次进版式页签都会调；路径变了才重建（同一路径不重建，免得把选区冲掉）。 */
  function fmFmtMount(path) {
    var bar = dsEl('bar');
    if (!bar) return;
    bar.hidden = false; // 上一份若是 xlsx/pptx，这条是被 fmFmtUnmount 摘下的，挂回来才看得见
    // （PDF 那一路也走 fmFmtUnmount，但它自己会再挂一条只有查找的工具栏，见 08a 的 fmPdfBar。）
    // 那条 aria-label 会被 PDF 那一路换成「PDF 阅读工具栏」（见 08a 的 fmPdfBar）：
    // 读屏软件念的是「这一排现在归谁」，Word 重建工具栏时必须把它换回来，
    // 否则切过一份 PDF 之后，这条 ribbon 在辅助技术上永远说自己是一台阅读器。
    bar.setAttribute('aria-label', 'Word 版式编辑工具栏');
    fmFmtBindPaper(); // 纸面的事件委托挂一次（bind 自己按属性幂等）
    if (FmtState.mountedPath !== path) {
      FmtState.mountedPath = path;
      FmtState.path = path;
      FmtState.spans = [];
      FmtState.caret = null;
      FmtState.caretPara = null;
      FmtState.canUndo = false;
      FmtState.canRedo = false;
      // 样式清单跟着清：留着一份文档的名字去列另一份的下拉，点下去发的是那份文件里
      // 根本没有的 style_id（后端只会跳过，而跳过写在提示条里，用户看到的是「点了没用」）。
      FmtState.styles = [];
      // 版面读数跟着清：留着一份文件的页宽边距去列另一份的「布局」那一页，
      // 每一档显示的都是隔壁文件里写着的数（与上面那条样式清单同一个理由）。
      FmtState.pages = [];
      // 默认值读数同样清：留着一份文件的默认字号去显示另一份的「设计」那一页，
      // 那一框显示的就是上一份文件里写着的数（与上面 pages 同一个理由）。
      FmtState.defaults = {};
      // 「正在改第几节」也一起清，并把已经亮着的那一排重画成空的：
      // 新文件的读数还要等一次 doc-layout，那一段时间里宁可十框空白，也不要写着上一份的数。
      if (typeof officeTabCtlForget === 'function') officeTabCtlForget();
      if (typeof officeTabCtlRefresh === 'function') officeTabCtlRefresh();
      fmFmtBuildBar(bar);
    }
    fmFmtSyncBar();
  }

  /** 换到没有写侧的读者（xlsx / pptx）时把整条工具栏摘下。
   *
   *  为什么必须显式做这件事：留着它会出现一条什么都没有的灰带（内距与下边框还在），
   *  而「一条空的工具栏」与「按得动、什么都不做的钮」是同一类假话。
   *  只挂 hidden 属性、不清 DOM：DOM 里那些控件带着这一份 docx 的下拉清单，
   *  切回 docx 时 fmFmtMount 会按路径重建，这里清了反而多一次重建。
   *  选区与光标必须清：它们指着**上一份文件的节点**，而那些节点马上要被表格替换掉。 */
  function fmFmtUnmount() {
    FmtState.mountedPath = null;
    FmtState.spans = [];
    FmtState.caret = null;
    FmtState.caretPara = null;
    var bar = dsEl('bar');
    if (bar) bar.hidden = true;
    // 提示条（「跳过 N 处」那一族）也一起收：它是编辑那一族的出口，留在表格上面就是说别的事。
    var note = dsEl('note');
    if (note) { note.hidden = true; note.innerHTML = ''; }
  }

  /** 关闭弹窗时复位（不清工具栏 DOM，只清状态与按下态）。 */
  function fmFmtReset() {
    FmtState.path = null;
    FmtState.mountedPath = null;
    FmtState.spans = [];
    FmtState.caret = null;
    FmtState.caretPara = null;
    FmtState.canUndo = false;
    FmtState.canRedo = false;
    FmtState.busy = false;
    var bar = dsEl('bar');
    if (bar) fmFmtSyncBar();
  }

  /** 接住版式响应里带的两条历史快照状态（后端在 doc-layout 里一并回）。
   *  不接的话：上一次会话留下的快照仍在盘上，而两枚钮全灰——用户只能重开一次文件碰运气，
   *  而「明明能撤却点不动」与「真的没得撤」在界面上长得一模一样。 */
  function fmFmtSyncHistory(d) {
    FmtState.canUndo = !!(d && d.canUndo);
    FmtState.canRedo = !!(d && d.canRedo);
    fmFmtSyncBar();
  }

  /** 造工具栏 DOM。一次造好，之后只切按下态与下拉上的「当前值」。
   *
   *  五段按 Word 网页版功能区的顺序摆：撤销 | 样式与字体 | 字符 | 段落 | 大纲级别。
   *  分段不只是观感——它决定「同一族的能力挨在一起」：找「首行缩进」的人会先扫「对齐」
   *  那一段，不会从头去认字体名。段与段之间由 .fm-fmt-group 的右边线分开（见 21 片）。
   *  每一段内部一律走 fmFmtGroup 包一层：裸下拉直接挂在 bar 上时，它与旁边的段之间
   *  没有分隔线，整条工具栏就读成了一串没有层次的控件。
   *
   *  图上那几枚我们**没有**后端能力的按钮（项目符号 / 编号 / 待办勾选 / 格式刷 / 插入 / Menu）
   *  一律不画：写侧没有 w:numPr 的发射器——版式读数现在会解 numbering.xml、把列表标记画出来，
   *  但那条通道发不出对应的字节，按下去照样是一枚「按得动、什么都不做」的旋钮。
   *  宁可少画几枚，也不少一枚说真话的机会。 */
  function fmFmtBuildBar(bar) {
    bar.innerHTML = '';

    // 撤销 / 重做：各只留一步（再多属于任务回退那一族）。没有快照时禁用。
    // 两枚同一组：它们回答的是同一个问题（「还能不能往那边走一步」），分开摆会让人以为
    // 是两个不相干的功能。
    bar.appendChild(fmFmtGroup([
      fmFmtButton({ key: 'undo', svg: FMT_ICONS.undo, title: '撤销上一步改动', onclick: function () { fmFmtHistory(false); } }),
      fmFmtButton({ key: 'redo', svg: FMT_ICONS.redo, title: '重做（把刚撤销的那一步放回去）', onclick: function () { fmFmtHistory(true); } }),
    ], '撤销'));

    // ── 样式那一段：段落样式 / 字体 / 字号 + 增减 ──
    // 段落样式排在字体之前，与 Word 一致：它一次改的是「这一段的整套外观」，
    // 字体字号只是往它上面叠的补丁——先选大的再挑小的。
    var styleSel = fmFmtSelect({
      cls: 'fm-fmt-style',
      title: '段落样式：只列这份文档 styles.xml 里已有的那几条（套上去＝改 w:pStyle，不改样式本身）',
      placeholder: '样式',
      items: FmtState.styles,
      pick: function (it) { fmFmtApplyPara({ style_id: it.value }, '样式 ' + it.label); },
    });
    var fontSel = fmFmtSelect({
      cls: 'fm-fmt-font',
      title: '字体（同时设西文与中文两枚字形）',
      placeholder: '字体',
      items: [['宋体', '宋体'], ['仿宋', '仿宋'], ['黑体', '黑体'], ['楷体', '楷体'],
        ['微软雅黑', '微软雅黑'], ['Times New Roman', 'Times New Roman'], ['Arial', 'Arial']]
        .map(function (p) { return { value: p[0], label: p[1] }; }),
      // 中西文两枚一起设：只设 font 时中文不会变（后端注释里点名的那个坑）。
      pick: function (it) { fmFmtApplyChar({ font: it.value, font_east_asia: it.value }, '字体 ' + it.value); },
      // 回填按「这一枚名字在不在字体栈里」判，不是等值比较：后端发的是 fontStack
      // （"宋体","SimSun",serif 这一串），选项值只是其中的中文名。
      match: function (name, stack) { return stack.indexOf(name) >= 0; },
    });
    var sizeSel = fmFmtSelect({
      cls: 'fm-fmt-size',
      title: '字号',
      placeholder: '字号',
      items: FMT_SIZES.map(function (s) { return { value: String(s.pt), label: s.label + ' ' + s.pt + 'pt' }; }),
      pick: function (it) { fmFmtApplyChar({ size_pt: Number(it.value) }, '字号 ' + it.value + 'pt'); },
    });
    bar.appendChild(fmFmtGroup([styleSel, fontSel, sizeSel,
      fmFmtButton({ key: 'size-up', svg: FMT_ICONS.up, title: '字号升一档（按 Word 那张字号码表走）', onclick: function () { fmFmtSizeStep(1); } }),
      fmFmtButton({ key: 'size-down', svg: FMT_ICONS.down, title: '字号降一档', onclick: function () { fmFmtSizeStep(-1); } }),
    ], '样式与字体'));

    // ── 字符那一段：B I U S x² x₂ / 字色 / 高亮 ──
    var charBtns = FMT_CHAR_BUTTONS.map(function (b) {
      return fmFmtButton({
        key: b.key, label: b.label, title: b.title, css: b.css, toggleOf: b.toggle,
        onclick: function () { fmFmtToggleChar(b); },
      });
    });
    // 颜色 / 高亮：值就是后端字段表里的枚举（颜色是固定十六进制、高亮只认 OOXML 那几枚色名）。
    var colorSel = fmFmtSelect({
      cls: 'fm-fmt-color',
      title: '字体颜色',
      placeholder: '颜色',
      items: FMT_COLORS.map(function (c) { return { value: c.key, label: c.title, patch: c.char }; }),
      pick: function (it) { fmFmtApplyChar(it.patch, it.label); },
    });
    var hlSel = fmFmtSelect({
      title: '突出底色',
      placeholder: '高亮',
      items: FMT_HIGHLIGHTS.map(function (h) { return { value: h.key, label: h.title, patch: h.char }; }),
      pick: function (it) { fmFmtApplyChar(it.patch, it.label); },
    });
    bar.appendChild(fmFmtGroup(charBtns.concat([colorSel, hlSel]), '字符'));

    // ── 段落那一段：对齐 / 行距 / 首行缩进 / 左缩进增减 ──
    var alignBtns = FMT_ALIGNS.map(function (a) {
      return fmFmtButton({
        key: 'al-' + a.key, svg: FMT_ICONS[a.icon], title: a.title,
        toggleOf: 'align', toggleVal: a.para.align,
        onclick: function () { fmFmtApplyPara(a.para, a.title); },
      });
    });
    var lineBtns = FMT_LINES.concat(FMT_INDENTS).map(function (a) {
      return fmFmtButton({
        key: a.key || a.label, label: a.label, title: a.title,
        onclick: function () { fmFmtApplyPara(a.para, a.title); },
      });
    });
    var indentBtns = [
      fmFmtButton({ key: 'indent-in', svg: FMT_ICONS.in, title: '增加缩进量（左缩进 +' + FM_INDENT_STEP_CHARS + ' 字符）', onclick: function () { fmFmtIndentStep(1); } }),
      fmFmtButton({ key: 'indent-out', svg: FMT_ICONS.out, title: '减少缩进量（左缩进 −' + FM_INDENT_STEP_CHARS + ' 字符）', onclick: function () { fmFmtIndentStep(-1); } }),
    ];
    bar.appendChild(fmFmtGroup(alignBtns.concat(lineBtns, indentBtns), '段落'));

    // ── 大纲级别（Word 那条「正文 / 1 级 / 2 级」下拉，只动 w:outlineLvl，不改字号字体）──
    var outlineSel = fmFmtSelect({
      cls: 'fm-fmt-outline',
      title: '大纲级别：决定这一段在导航/目录里的位置（不改字号字体）',
      placeholder: '大纲级别',
      items: FMT_OUTLINES.map(function (o) { return { value: String(o.lvl), label: o.label }; }),
      pick: function (it) { fmFmtApplyPara({ outline_level: Number(it.value) }, '大纲级别 ' + it.value); },
    });
    bar.appendChild(fmFmtGroup([outlineSel], '大纲'));

    // 右端：查找 + 范围提示 + 整篇/整节那两个入口，由 margin-left:auto 一起推到右边。
    // 提示与入口同组是有原因的：提示说的是「你这一下会改到哪」，与「改整篇」并排，
    // 两者比的正是「局部 vs 整体」。它原来独霸一行（flex-basis:100%），把工具栏撑成两行——
    // 而 Word 的功能区是一行，多出来的那一行只画一句灰字，看着像没画完。
    var tail = document.createElement('div');
    tail.className = 'fm-fmt-tail';
    // 查找那一组控件由 08g 自己造（算法与控件同片，见那边的 fmFindControl）。
    // 08g 没加载时整组缺席，而不是摆一枚按下去不动的框子——「只画有真能力的」这一条
    // 对自家分片同样成立。
    if (typeof fmFindControl === 'function') tail.appendChild(fmFindControl());
    var hint = document.createElement('span');
    hint.className = 'fm-fmt-hint';
    hint.id = dsId('hint');
    tail.appendChild(hint);
    tail.appendChild(fmFmtButton({
      key: 'defaults', label: '默认值', title: '改整篇的文档默认值（没写段落格式的段全跟着动）',
      onclick: fmFmtOpenDefaults,
    }));
    tail.appendChild(fmFmtButton({
      key: 'page', label: '页面设置', title: '改这一节的纸张、页边距、分栏',
      onclick: fmFmtOpenPage,
    }));
    bar.appendChild(tail);
  }

  /** 段落样式清单随版式响应到达（比工具栏晚），所以那一枚下拉要能重填。
   *  整体换掉 items 数组而不是就地改长度：下拉的 change 处理器按引用查表，
   *  就地清空再填会在「查表」与「填表」之间露出一个空清单的窗口（点了没反应）。 */
  function fmFmtSyncStyles(d) {
    var list = (d && d.paraStyles) || [];
    var next = [];
    for (var i = 0; i < list.length; i++) {
      var s = list[i];
      if (!s || !s.id) continue;
      // 名字缺的那条退到 id：宁可给用户一个代号，也不给他一行空白。
      next.push({ value: s.id, label: s.name || s.id });
    }
    FmtState.styles = next;
    var sel = dsEl('bar') ? dsEl('bar').querySelector('.fm-fmt-style') : null;
    if (!sel || !sel._fmFmt) return;
    sel._fmFmt.items = next;
    fmFmtFillSelect(sel);
  }

  /** 接住版式响应里每一节的版面读数（pages），并叫办公窗那一页的控件重画一次。
   *
   *  为什么这一句要由 08e 递而不是让 15e 自己去发一次 doc-layout：同一份文件装载两遍，
   *  而两遍之间用户可能已经改过一笔——量出来的就是旧纸面的数。
   *  非 docx 那一律清成空数组：另两形没有版面读数，那一页的控件于是整排不显形
   *  （画一排「0 磅」比不画更像句假话）。 */
  function fmFmtSyncPages(d) {
    FmtState.pages = (d && d.kind === 'docx' && d.pages) ? d.pages : [];
    if (typeof officeTabCtlRefresh === 'function') officeTabCtlRefresh();
  }

  /** 接住版式响应里的文档默认值（defaults），并叫办公窗那一页的控件重画一次。
   *
   *  与 fmFmtSyncPages 同一族、同一条理由：读数由 08e 那一个出口递过来，初次装载与改完重画两条链
   *  都走那里；「设计」那一页自己再发一次 doc-layout 就是把同一份文件装载两遍，
   *  而两遍之间用户可能已经改过一笔。
   *  非 docx 清成空对象：另两形没有 styles.xml 这一族，那一页（本就没有）的控件于是无处显形。 */
  function fmFmtSyncDefaults(d) {
    FmtState.defaults = (d && d.kind === 'docx' && d.defaults) ? d.defaults : {};
    if (typeof officeTabCtlRefresh === 'function') officeTabCtlRefresh();
  }

  /** 一次会挪动段落编号的改动（插段 / 删段）落地之后清掉光标与选区。
   *
   *  为什么非清不可：锚点是 p:N 那种**数出来**的位置，插一段之后原来的 p:5 指的是隔壁那段，
   *  而界面上一点都看不出来。留着光标的症状是「下一按改到了另一段」——文件真被改了，
   *  撤销快照也跟着一起换，比「点了没反应」更难查（与 fmFmtRebindCaret 那条同一个量级）。
   *  改文字那一路不走这里：它不换段落数，锚点仍然指着同一段。 */
  function fmFmtAfterStructEdit() {
    FmtState.spans = [];
    FmtState.caret = null;
    FmtState.caretPara = null;
    fmFmtSyncBar();
  }

  /** 字号升/降一档：在当前字号上按那张字号码表挪一格。
   *
   *  为什么按表跳而不是 ±1pt：Word 的 A^/Aˇ 走的就是那张表（12→14→16…），±1pt 会让
   *  用户点十下才看得见变化。当前值不在表上时（文档里写了 13pt）取**方向那一侧**的
   *  第一档——从 13pt 点一次升要给 14pt，不是 16pt。 */
  function fmFmtSizeStep(dir) {
    var cur = fmFmtCurrentSizePt();
    if (!(cur > 0)) { toast('先在纸面上点一段', 'warn'); return; }
    var pts = FMT_SIZES.map(function (s) { return s.pt; });
    // 那张表是**降序**的（初号在最前），所以两头的扫描方向都反着来：
    // 升档要从最小那端往上找第一枚比当前大的（从下标 0 找会给到 42pt），
    // 降档要从最大那端往下找第一枚比当前小的（从末尾找会给到 5pt——那是表上最小一档）。
    var next = null;
    if (dir > 0) {
      for (var i = pts.length - 1; i >= 0; i--) if (pts[i] > cur + 0.01) { next = pts[i]; break; }
    } else {
      for (var j = 0; j < pts.length; j++) if (pts[j] < cur - 0.01) { next = pts[j]; break; }
    }
    if (next == null) { toast(dir > 0 ? '已经是表上最大一档' : '已经是表上最小一档', 'warn'); return; }
    fmFmtApplyChar({ size_pt: next }, '字号 ' + next + 'pt');
  }

  /** 左缩进挪一档：在当前值上加减 FM_INDENT_STEP_CHARS **字符**。
   *
   *  当前值来自读数（inline 的 em 直接就是字符数；写成 pt 的那一支按本段字号折回字符）。
   *  两头都用字符这一枚币种是有理由的：磅说的是「这一段现在多宽」，字符说的是「几个字」，
   *  而用户点的是「再缩两字」——字号一改，磅就不再成立（spi.ParaPatch 那两套单位的原话）。 */
  function fmFmtIndentStep(dir) {
    var cur = fmFmtCurrentIndentChars();
    if (cur == null) { toast('先在纸面上点一段', 'warn'); return; }
    var next = Math.round((cur + dir * FM_INDENT_STEP_CHARS) * 100) / 100;
    if (next < 0) next = 0;
    if (next === cur) { toast('已经贴到左边界', 'warn'); return; }
    fmFmtApplyPara({ indent_left_chars: next }, '左缩进 ' + next + ' 字符');
  }

  /** 当前段的字号（磅）。量不到就回 0——A⁺/Aˇ 由此拒绝在「不知道现在是几号」时猜一档，
   *  那种猜出来的下一步会把一段 12pt 直接送到 22pt 上去。 */
  function fmFmtCurrentSizePt() {
    var st = fmFmtCurrentRun();
    return st && st.sizePt > 0 ? st.sizePt : 0;
  }

  /** 当前段的左缩进（字符数）。
   *  回 null 与回 0 必须分家：null＝还没有光标段（该提示「先点一段」），
   *  0＝真的贴着左边界（该说「已经贴到左边界」）。合成一个值的话后一句会说谎。 */
  function fmFmtCurrentIndentChars() {
    var p = FmtState.caretPara;
    if (!p) return null;
    return p.indentLeftChars == null ? 0 : p.indentLeftChars;
  }

  /** 当前段第一个 run 的读数（字符类按钮的按下态与字号/字体回填都读它）。 */
  function fmFmtCurrentRun() {
    var p = FmtState.caretPara;
    return (p && p.runs && p.runs.length) ? p.runs[0] : null;
  }

  /** 切按下态与可用态。读的是当前段的读数（后端画每段时带了 data-style 与 inline 样式，
   *  但「粗体」这类事实得从读数来——所以每次点完/换段落都按最新读数刷一次）。 */
  function fmFmtSyncBar() {
    var bar = dsEl('bar');
    if (!bar) return;
    var p = FmtState.caretPara;
    var st = fmFmtCurrentRun();
    var align = p ? p.align : '';
    bar.querySelectorAll('.fm-fmt-btn').forEach(function (b) {
      var k = b.getAttribute('data-fmt-key');
      var on = false;
      if (k === 'bold') on = !!(st && st.bold);
      else if (k === 'italic') on = !!(st && st.italic);
      else if (k === 'underline') on = !!(st && st.underline && st.underline !== 'none');
      else if (k === 'strike') on = !!(st && st.strike);
      else if (k === 'super') on = !!(st && st.vertAlign === 'superscript');
      else if (k === 'sub') on = !!(st && st.vertAlign === 'subscript');
      else if (k.indexOf('al-') === 0) on = (align === k.slice(3));
      else if (k === 'undo' || k === 'redo') on = false;
      b.classList.toggle('on', on);
    });
    var undoBtn = bar.querySelector('[data-fmt-key="undo"]');
    if (undoBtn) undoBtn.disabled = !FmtState.canUndo || FmtState.busy;
    var redoBtn = bar.querySelector('[data-fmt-key="redo"]');
    if (redoBtn) redoBtn.disabled = !FmtState.canRedo || FmtState.busy;
    // 四枚下拉显示「当前段的值」：样式 / 字体 / 字号 / 大纲级别。
    // 为什么值得回填：这四项是「这一段现在是什么」的事实，而它们不像 B/I/U 有按下态可看——
    // 不回填的话，用户点一段后完全不知道它套了哪条样式、几号字，只能靠猜着点。
    fmFmtEchoSelect(bar, 'fm-fmt-style', p ? (p.styleId || '') : '');
    fmFmtEchoSelect(bar, 'fm-fmt-font', st ? (st.font || '') : '');
    fmFmtEchoSelect(bar, 'fm-fmt-size', st && st.sizePt > 0 ? String(st.sizePt) : '');
    fmFmtEchoSelect(bar, 'fm-fmt-outline', p && p.outline != null ? String(p.outline) : '');
    // 提示条：当前编辑范围（哪一段 / 选了哪些）。
    var hint = dsEl('hint');
    if (hint) hint.textContent = fmFmtScopeText();
    // 标题条上那两枚撤销/重做读的是**同一份** FmtState（08l 口径①：一次只有一张面活，状态共用一份）。
    // 由这里递而不是由 15 片自己数历史：两处各数一遍的话，「钮亮着点下去没反应」就是分叉的症状。
    if (typeof officeSyncHistory === 'function') officeSyncHistory(FmtState.canUndo, FmtState.canRedo, FmtState.busy);
    // 办公窗'开始'那一排补充控件读的就是这一句里的同一件事（当前光标段自己写的样式），
    // 所以跟着这一句同步回填，而不是等 15 片自己去监听纸面的点击——那是第二个出口。
    if (typeof officeStartSyncBar === 'function') officeStartSyncBar();
  }

  /** 当前编辑范围的一句话：给用户看「我这一下会改到哪」。 */
  function fmFmtScopeText() {
    if (FmtState.busy) return '正在落盘…';
    if (!FmtState.path) return '';
    var n = FmtState.spans.length;
    if (n > 0) {
      var tail = n === 1 ? '1 处' : n + ' 处';
      return '已选 ' + tail + '：' + FmtState.spans.map(function (s) { return s.anchor; }).join('、');
    }
    if (FmtState.caret) return '光标在 ' + FmtState.caret + '（字符格式作用于该段全部文字）';
    return '先在纸面上点一段或选一段，再点上面的按钮';
  }

  // ──── 选区的建立：在纸面上点/拖，按 data-anchor 收段落与 run ────

  /** 命中某段所在的锚点。从纸面上任一点往上找最近的 [data-anchor]。 */
  function fmFmtAnchorAt(node) {
    while (node && node !== document) {
      if (node.nodeType === 1 && node.getAttribute && node.getAttribute('data-anchor')) {
        return node;
      }
      node = node.parentNode;
    }
    return null;
  }

  /** 把一次鼠标选择收成 spans：跨过的每个段落一个 span；段内命中的 run 尽量精确定位。
   *
   *  为什么 run 定位要「尽量」而不强求：runs 是后端按 OOXML 切出来的，与浏览器里的
   *  <span> 边界大致对应但不必一一对应（相邻同样式会被并、图片占一个 run 位）。
   *  拿不到精确 run 时留 null＝整段所有 run，这是**安全的一侧**：改整段，
   *  而不是猜错一个偏移改到隔壁字上。
   */
  function fmFmtCollectSpans() {
    var sel = window.getSelection();
    if (!sel || sel.isCollapsed || sel.rangeCount === 0) return [];
    var range = sel.getRangeAt(0);
    var root = dsEl('paper');
    if (!root || !root.contains(range.commonAncestorContainer)) return [];
    var paras = root.querySelectorAll('p[data-anchor]');
    var spans = [];
    paras.forEach(function (p) {
      // 该段与选区有交集（部分或全部）
      if (!range.intersectsNode || !range.intersectsNode(p)) return;
      var anchor = p.getAttribute('data-anchor');
      // 段内 run 精确定位：看是否有 span 被选区整个或部分覆盖。
      var runIdx = fmFmtRunIndexFor(p, range);
      spans.push({ anchor: anchor, paraAnchor: anchor, runIndex: runIdx });
    });
    // 特例：选区只跨了半个段落（这是最常见的「选中几个字加粗」）。
    if (spans.length === 0) {
      var single = fmFmtAnchorAt(range.startContainer);
      if (single) {
        var a = single.getAttribute('data-anchor');
        spans.push({ anchor: a, paraAnchor: a, runIndex: fmFmtRunIndexFor(single, range) });
      }
    }
    return spans;
  }

  /** 段内被选区覆盖的 run 序号；拿不准回 null（＝整段）。 */
  function fmFmtRunIndexFor(p, range) {
    // 后端没把 run 序号写进 DOM（段落是一串 inline span，没有 data-run）。
    // 与其凭 nth-child 猜一个会错位的号，不如整段——见 fmFmtCollectSpans 顶部那条。
    return null;
  }

  /** 点一下纸面：把光标段记下来（没有选区的字符按钮就作用在它上面）。 */
  function fmFmtOnPaperClick(e) {
    var p = fmFmtAnchorAt(e.target);
    if (!p) return;
    var anchor = p.getAttribute('data-anchor');
    FmtState.caret = anchor;
    FmtState.caretPara = fmFmtParaReadout(anchor);
    // 单击＝光标落在这段，清掉此前拖出来的多选。注意这里只在**确实没有选区**时清：
    // 浏览器拖选结束时 mouseup 也会走到这一支，那时 sel 不 collapsed，清了就把选区冲掉。
    var sel = window.getSelection();
    if (!sel || sel.isCollapsed) FmtState.spans = [];
    fmFmtSyncBar();
  }

  /** 从当前版式读数里取某段的 readout（不用，改为从 DOM 反推——见下）。
   *
   *  为什么不用 DOM 反推加粗/字号：DOM 上的 inline style 是**渲染结果**，
   *  而按钮按下态要的是**文件里的直接格式**（w:b 写了没有）。两者在「样式链给了加粗」
   *  这类情况下会分叉。所以读数一律问后端：见 fmFmtParaReadout 的缓存。 */
  var FmtReadoutCache = { key: null, lay: null };

  /** 某段的读数（从缓存的 Measure 结果里查）。没有缓存就回 null，按钮一律不亮——
   *  宁可先不亮，也不凭 DOM 猜一个可能错的按下态。 */
  function fmFmtParaReadout(anchor) {
    var lay = FmtReadoutCache.lay;
    if (!lay || !lay.paras) return null;
    for (var i = 0; i < lay.paras.length; i++) {
      if (lay.paras[i].anchor === anchor) return lay.paras[i];
    }
    return null;
  }

  // ──── 发送一次改动 ────

  /** 一条选中/光标记录里到底该发哪个锚点。
   *
   *  两条来源形状不同：拖选走 fmFmtCollectSpans（同时有 anchor 与 paraAnchor），
   *  单击落光标只写了 anchor。取 paraAnchor 不加兜底的话，光标那条会拿到 undefined，
   *  JSON.stringify 直接把整个键丢掉 —— 症状是后端回「第 1 条 chars 没有 anchor」，
   *  而界面上按钮、选区提示全都对，看不出卡在拼包这一跳。
   *  所以兜底写在这里（一个出口），而不是在两处各写一遍。 */
  function fmFmtAnchorOf(s) { return s.paraAnchor || s.anchor; }

  /** 字符格式：作用在选中段的全部 run（或某 run）。 */
  function fmFmtApplyChar(char, what) {
    var anchors = FmtState.spans.length ? FmtState.spans
      : (FmtState.caret ? [{ anchor: FmtState.caret, runIndex: null }] : []);
    if (!anchors.length) { toast('先在纸面上点一段或选一段', 'warn'); return; }
    var chars = anchors.map(function (s) {
      var a = fmFmtAnchorOf(s);
      return { anchor: s.runIndex == null ? a : a + '.r:' + s.runIndex, char: char };
    });
    fmFmtSend({ chars: chars }, what);
  }

  /** 段落格式：作用在光标段（或选中段）。 */
  function fmFmtApplyPara(para, what) {
    var anchors = FmtState.spans.length ? FmtState.spans
      : (FmtState.caret ? [{ anchor: FmtState.caret }] : []);
    if (!anchors.length) { toast('先在纸面上点一段或选一段', 'warn'); return; }
    var paras = anchors.map(function (s) { return { anchor: fmFmtAnchorOf(s), para: para }; });
    fmFmtSend({ paras: paras }, what);
  }

  /** 开关类字符按钮：按当前段读数取反。 */
  function fmFmtToggleChar(def) {
    var p = FmtState.caretPara;
    var st = (p && p.runs && p.runs.length) ? p.runs[0] : null;
    var next;
    if (def.toggle === 'underline') {
      next = { underline: (st && st.underline && st.underline !== 'none') ? 'none' : 'single' };
    } else if (def.toggle === 'vert_align') {
      // 上/下标三态：当前是这档→回 baseline；否则→设为这档。
      var want = def.char.vert_align;
      var cur = st ? (st.vertAlign || '') : '';
      next = { vert_align: cur === want ? 'baseline' : want };
    } else {
      var curOn = !!(st && st[def.toggle]);
      var o = {};
      o[def.toggle] = !curOn;
      next = o;
    }
    fmFmtApplyChar(next, def.title);
  }

  /** 发一次改动 → 成功后重排 → 刷读数。
   *
   *  撤销快照在**请求到达后端时**由它自己取（那一趟里文件还没被改）。这里只接住
   *  「还有没有退路」两个布尔——快照的字节住在后端与盘上，这一层不该拿到它。 */
  function fmFmtSend(body, what) {
    var st = dsState();
    if (!st || !st.path || !S.worker) return;
    if (FmtState.busy) { toast('上一步还在落盘，稍等', 'warn'); return; }
    body.path = st.path;
    FmtState.busy = true;
    fmFmtSyncBar();
    var snapshot = st.path;
    api('POST', API + '/' + S.worker.id + DOC_FORMAT_API, body).then(function (d) {
      if (!dsState() || dsState().path !== snapshot) return;
      FmtState.busy = false;
      // 状态一变就得刷按钮：「撤销/重做」的可用态是按这两个布尔现算的（fmFmtSyncBar），
      // 只在开工（busy=true）那次刷过的话，落盘成功之后这两枚钮会一直灰着——
      // 而它们正是这一步改动唯一的退路，灰着等于对刚改完的用户说「你没有退路」。
      // 这里先按响应刷一次（快），随后的重排还会用 doc-layout 里那份再确认一次（准）。
      fmFmtSyncHistory(d);
      var sk = (d && d.skipped) || [];
      if (sk.length) {
        // 跳过的逐条说原因，不静默——「点了没反应」是最难查的一种。
        fmFmtShowNote('这些没改成功：', sk.map(function (s) { return '· ' + s.anchor + '：' + s.reason; }));
      } else {
        toast((what || '已改动') + ' 已写入', 'ok');
      }
      return fmFmtReload(snapshot);
    }).catch(function (e) {
      FmtState.busy = false;
      if (dsState() && dsState().path === snapshot) fmFmtSyncBar();
      fail(e);
    });
  }

  /** 改完重排：重发 doc-layout，按新文件重画纸面（文件才是真相，不做乐观更新）。 */
  function fmFmtReload(path) {
    if (!path || !S.worker) return Promise.resolve();
    return api('GET', API + '/' + S.worker.id + LAYOUT_API + '?path=' + encodeURIComponent(path))
      .then(function (d) {
        if (!dsState() || dsState().path !== path) return;
        var paper = dsEl('paper');
        if (!paper) return;
        return fillDocLayout(paper, d).then(function () { return fmFmtLoadReadout(path); });
      });
  }

  /** 拉一次读数缓存（按钮按下态要的是文件里的直接格式，只有后端说得准）。 */
  function fmFmtLoadReadout(path) {
    // doc-layout 的响应里没有逐 run 的读数，所以按下态退一步：按 DOM 上的 inline 样式近似。
    // 为什么可以近似在这里、不可以近似在「改」上：按下态只是视觉提示，猜错一次用户再点一下就纠正；
    // 落盘补丁的**字段名与取值**同样不依赖这个缓存（那是后端 wordParaFields 那张表）。
    // 唯一的例外是「在当前值上挪一档」那两枚（A⁺/Aˇ 与缩进增减）：它们读的就是这份缓存里的
    // 字号与缩进，而这两个量取的是 inline 原串（磅 / em），是文件里写明的数，不是猜出来的形状。
    FmtReadoutCache.key = path;
    FmtReadoutCache.lay = fmFmtReadoutFromDom();
    fmFmtRebindCaret();
  }

  /** 重排之后把光标段的读数换成新量出来的那一份。
   *
   *  不重指的症状不是「看不见」而是「改不动」：A⁺ 要的那一档是从**当前读数**算的，
   *  而 caretPara 还指着上一次量出来的那个对象——字号已经写成 12pt 了，它仍报 11pt，
   *  于是每点一次都发一遍 12pt。用户看到的是「按了没反应」，
   *  而文件其实每按一次都被重写一遍（连撤销快照也跟着换），比没反应更难查。 */
  function fmFmtRebindCaret() {
    FmtState.caretPara = FmtState.caret ? fmFmtParaReadout(FmtState.caret) : null;
    fmFmtSyncBar();
  }

  /** 从纸面 DOM 反推每段的直接格式（近似，只用于按钮亮不亮——见 fmFmtLoadReadout 的注释）。
   *
   *  字号/字体/缩进三枚读的是 **inline style 原串**而不是计算值：版式 HTML 的每一条排版量
   *  都由后端按读数写成 inline（见 08e 顶部），而 getComputedStyle 在开着显示缩放时
   *  返回的是放大后的数。不这么办的症状是「放大到 150%，字号框显示 18pt」——
   *  这一段其实一直是 12pt，改档也会从错的当前值出发挪。 */
  function fmFmtReadoutFromDom() {
    var paper = dsEl('paper');
    if (!paper) return null;
    var zoom = fmFmtZoom();
    var paras = [];
    paper.querySelectorAll('p[data-anchor]').forEach(function (p) {
      var markPt = fmFmtInlinePt(p, 'font-size');
      var runs = [];
      var spans = p.querySelectorAll('span');
      var src = spans.length ? spans : [p];
      src.forEach(function (s) {
        var cs = getComputedStyle(s);
        var own = fmFmtInlinePt(s, 'font-size');
        runs.push({
          bold: (parseInt(cs.fontWeight, 10) || 400) >= 600 || cs.fontWeight === 'bold',
          italic: cs.fontStyle === 'italic',
          underline: /underline/.test(cs.textDecorationLine || cs.textDecoration || '') ? 'single' : 'none',
          strike: /line-through/.test(cs.textDecorationLine || cs.textDecoration || ''),
          // 三级来源：这个 run 自己写的字号 → 段末标记的字号（Word 里没写就等于它）
          // → 计算值除回缩放。最后一级是兜底（styles.xml 给的字号没写进 inline 时才会走到）。
          sizePt: own > 0 ? own : (markPt > 0 ? markPt : (parseFloat(cs.fontSize) / zoom) * 0.75),
          font: fmFmtInlineOf(s, 'font-family') || fmFmtInlineOf(p, 'font-family'),
          color: fmFmtHex(cs.color),
          vertAlign: cs.verticalAlign === 'super' ? 'superscript' : (cs.verticalAlign === 'sub' ? 'subscript' : 'baseline'),
        });
      });
      var pcs = getComputedStyle(p);
      paras.push({
        anchor: p.getAttribute('data-anchor'),
        align: fmFmtAlignOf(pcs.textAlign),
        // 套了哪条命名样式：后端在段上写 data-style（没套就没有这一枚）。
        styleId: p.getAttribute('data-style') || '',
        // 大纲级别：data-outline 缺席就是正文文本（9）——后端只在 HasNavLevel 时才发这一枚，
        // 所以「没有属性」本身是一个确定的取值，不是「不知道」。
        outline: fmFmtOutlineOf(p),
        indentLeftChars: fmFmtIndentCharsOf(p, markPt),
        runs: runs,
      });
    });
    return { paras: paras };
  }

  /** data-outline → 下拉的取值（与 items 的 value 同一个字符串刻度）。 */
  function fmFmtOutlineOf(p) {
    var v = p.getAttribute('data-outline');
    if (v === null || v === '') return 9;
    var n = parseInt(v, 10);
    return n >= 0 && n <= 8 ? n : 9;
  }

  /** 当前显示缩放。--doc-zoom 只写在 纸面那一格（ds('paper')） 上（见 23-doc-nav.css 与本仓 08g 第 ③ 条），
   *  所以这里读那一个属性就是唯一的真相，不再自己存一份。 */
  function fmFmtZoom() {
    var paper = dsEl('paper');
    var z = paper && parseFloat(paper.style.getPropertyValue('--doc-zoom'));
    return z > 0 ? z : 1;
  }

  /** 元素自己写的样式值（inline），拿不到就回空串。 */
  function fmFmtInlineOf(el, prop) {
    if (!el || !el.style) return '';
    return String(el.style.getPropertyValue(prop) || '').trim();
  }

  /** 元素自己写的磅值。只认以 pt 结尾的那串——版式 HTML 的排版量全部按磅落地
   *  （docx_html.go 的 ptText），换成别的单位就说明这一条不是文件里的那个量。 */
  function fmFmtInlinePt(el, prop) {
    var v = fmFmtInlineOf(el, prop);
    if (!/^-?[0-9.]+pt$/.test(v)) return 0;
    var n = parseFloat(v);
    return n > 0 ? n : 0;
  }

  /** 左缩进折回「几个字宽」：后端按 chars 发的是 em（1em＝本段字号＝一个字宽，
   *  见 docx_html.go 的 indentCSS），按磅发的才是 pt。pt 那一支要除以本段字号才换得回字符，
   *  字号量不到就回 0——增减钮宁可从 0 起步，也不要拿一个猜出来的字符数去加减。 */
  function fmFmtIndentCharsOf(el, sizePt) {
    var v = fmFmtInlineOf(el, 'margin-left');
    if (/^[0-9.]+em$/.test(v)) {
      var e = parseFloat(v);
      return e > 0 ? Math.round(e * 100) / 100 : 0;
    }
    if (/^[0-9.]+pt$/.test(v) && sizePt > 0) {
      return Math.round((parseFloat(v) / sizePt) * 100) / 100;
    }
    return 0;
  }

  function fmFmtAlignOf(v) {
    switch (v) {
      case 'left': case 'start': return 'left';
      case 'right': case 'end': return 'right';
      case 'center': return 'center';
      case 'justify': return 'both';
    }
    return '';
  }

  function fmFmtHex(rgb) {
    var m = /rgba?\((\d+),\s*(\d+),\s*(\d+)/.exec(rgb || '');
    if (!m) return '';
    return [1, 2, 3].map(function (i) {
      var h = parseInt(m[i], 10).toString(16).toUpperCase();
      return h.length < 2 ? '0' + h : h;
    }).join('');
  }

  // ──── 整篇 / 整节那两个入口 ────

  /** 文档默认值：改整篇最便宜的一条路（没写段落格式的段全跟着动）。 */
  function fmFmtOpenDefaults() {
    var st = dsState();
    if (!st || !st.path) return;
    promptDialog('整篇默认字号（磅，如 12 或 10.5）', '12').then(function (v) {
      if (v === null) return;
      var pt = parseFloat(v);
      if (!(pt > 0)) { toast('字号要给一个正数', 'warn'); return; }
      fmFmtSend({ default_char: { size_pt: pt } }, '整篇默认字号 ' + pt + 'pt');
    });
  }

  /** 页面设置：纸张 + 四边距（一条常用链路，够覆盖「公文排版」那类需求）。 */
  function fmFmtOpenPage() {
    var st = dsState();
    if (!st || !st.path) return;
    promptDialog('页边距（磅，按「上 右 下 左」给四个数，如 72 90 72 90；1cm≈28.35pt）', '72 90 72 90').then(function (v) {
      if (v === null) return;
      var n = String(v).trim().split(/[\s,，]+/).map(parseFloat);
      if (n.length !== 4 || n.some(function (x) { return !(x >= 0); })) {
        toast('要四个非负数（上 右 下 左）', 'warn');
        return;
      }
      fmFmtSend({
        page: { margin_top_pt: n[0], margin_right_pt: n[1], margin_bottom_pt: n[2], margin_left_pt: n[3] },
      }, '页边距');
    });
  }

  // ──── 撤销 / 重做 ────

  /** 在两条历史快照之间倒一步。redo=false 撤销、true 重做——与后端同一个参数名。
   *
   *  两件事必须一起做对，所以只有这一个出口：① 请求发对方向；② 回来之后立刻刷按钮态。
   *  只做①不做②的症状是「撤完那枚钮还亮着、重做那枚还是灰的」——用户再点一下撤销，
   *  得到一句「没有可撤销的上一步改动」，而界面上刚才明明亮着。 */
  function fmFmtHistory(redo) {
    var st = dsState();
    if (!st || !st.path || !S.worker) return;
    if (FmtState.busy) return;
    if (redo ? !FmtState.canRedo : !FmtState.canUndo) return;
    if (!confirm(redo ? '把刚撤销的那一步重新应用？' : '回退到上一步改动之前？')) return;
    FmtState.busy = true;
    fmFmtSyncBar();
    var body = { path: st.path };
    body[redo ? 'redo' : 'undo'] = true;
    api('POST', API + '/' + S.worker.id + DOC_FORMAT_API, body).then(function (d) {
      FmtState.busy = false;
      fmFmtSyncHistory(d);
      toast(redo ? '已重做' : '已撤销上一步', 'ok');
      return fmFmtReload(st.path);
    }).catch(function (e) {
      FmtState.busy = false;
      fmFmtSyncBar();
      fail(e);
    });
  }

  /** 提示条（跳过逐条原因等）。 */
  function fmFmtShowNote(head, lines) {
    var box = dsEl('note');
    if (!box) return;
    box.hidden = false;
    box.innerHTML = '';
    var h = document.createElement('div');
    h.className = 'fm-fmt-note-head';
    h.textContent = head;
    box.appendChild(h);
    lines.forEach(function (t) {
      var d = document.createElement('div');
      d.textContent = t;
      box.appendChild(d);
    });
  }

  /** 纸面点击与选区变化的绑定：一次绑定，挂在纸面容器上（事件委托）。 */
  function fmFmtBindPaper() {
    var pane = dsEl('layout');
    if (!pane || pane.getAttribute('data-fmt-bound') === '1') return;
    pane.setAttribute('data-fmt-bound', '1');
    pane.addEventListener('mouseup', function (e) {
      // 工具栏自己的点击不算（它在上方，但保险起见按 target 判一下）。
      if (e.target.closest && e.target.closest('#' + dsId('bar'))) return;
      FmtState.spans = fmFmtCollectSpans();
      if (!FmtState.spans.length) fmFmtOnPaperClick(e);
      else {
        // 有跨段选区时，caret 取第一段的读数（按钮按下态按它算）。
        var first = FmtState.spans[0];
        FmtState.caret = first.paraAnchor;
        FmtState.caretPara = fmFmtParaReadout(first.paraAnchor);
      }
      fmFmtSyncBar();
    });
  }
