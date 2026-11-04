  // ═══════════════════════════════════════════════════════════════
  // 15g-office-docx-design-review.js — 办公窗 docx 的'设计'与'审阅'两页真控件
  //
  // 这一片承接 15e（那张'哪一形的哪一页有真控件'的表仍然只有一张， builder 分住在两片里）。
  // 它存在的理由是三件本来就做得动、而这一窗以前说不出来的事：
  //
  //   · '设计'那一页：文档默认值（styles.xml 的 w:docDefaults）早就有写侧
  //     （src/internal/wordproc/styleedit/editor.go 的 planDefaults，与 word_typeset 的
  //     default_char / default_para 同一条链），而界面上只有 08f 那一句'整篇默认字号'的提示框。
  //     默认西文字体、默认中文字体、默认段前段后、默认行距全都改得动而画不出来——那是暗参数。
  //     读数由 doc-layout 的 defaults 那一格递给前端（handler/doc_preview.go 的 appendDefaults，
  //     只报文件里真写了的那些），与 pages 同一个出口、同一条理由。
  //   · '插入'那一页的符号与日期：wordproc.Edit 的 texts 族改得动整段文字，
  //     所以'在光标那段末尾加一枚符号/今天日期'是真落盘的一件事。
  //   · '审阅'那一页的字数统计：08g 已经有一把按行数、中文按字、西文按词的尺子
  //     （fmFindLines + fmNavCountIn + FM_CJK），这一页只把它换成功能区里看得见的几行读数，
  //     绝不另起第二把尺——两把尺迟早各说一个数，而'字数'这件事没人会去核。
  //
  // 四条口径：
  //   ① 每一枚控件发的字段名都要在那两张后端字段表里（char 族进 default_char，para 族进
  //      default_para，两族不许串）；这一页的发法与'布局'那一页不同（那里是 page＋section，
  //      这里是文档级默认值，没有'哪一节'这件事，所以一律不带 section）。
  //   ② 做不到的那些不画灰钮，用一句灰字点名（主题/颜色/字体方案/效果/设为默认值、
  //      水印/页面颜色/页面边框、拼写检查/批注/修订/比较）。
  //   ③ 回显只认 FmtState.defaults 里真写了的数：空框＝这份文件没说，
  //      0 与空在这一页必须分家（Word 的缺省行为不是这份文件写的内容）。
  //   ④ 追加文字走整段重写，所以带一道闸：那一段里只要有图片或链接就不发——
  //      整段重写会把它们擦掉，而那是一件改了文件却没人要求的改动。
  // ═══════════════════════════════════════════════════════════════

  // ──── 设计那一页 ────

  /** '设计'那一页的分组顺序（名字带挂在每组下面，观感与'布局'同源）。 */
  var OFFICE_DESIGN_GROUPS = ['文档默认字体', '段落间距', '本版做不到'];

  /** 字符族那几枚（发进 default_char）：key 逐字抄 word_fields.go 的 wordCharFields。
   *  只画'整篇一眼看得出来的'那些：字体两枚（西文/中日韩各一枚，混排文档里它们是两件事）、
   *  字号一枚、以及段落族的间距与行距。
   *  这一页与'开始'那一排有**同名而不同宿主**的控件（08f 那条工具栏的字体/字号下拉写的是选中那段
   *  的直接格式，这里写的是 w:docDefaults）——Word 自己也是这两处，所以两处都留。
   *  分家的唯一代价是回显：这里只读 FmtState.defaults（文档级那一份），'开始'那一路读的是选中段
   *  的读数，两边绝不互读，围栏 ⑯ 就钉这一条。其余 30 多枚字段这一页不画：它们在'开始'那一路
   *  已经有入口，而 Word 的'设计'那一页本来也只给到字体与间距这一档。 */
  var OFFICE_DEFAULT_CHARS = [
    { key: 'font', group: 'char', label: '默认西文字体', text: true,
      title: '文档默认西文字体（w:docDefaults 的 w:rFonts 的 @w:ascii 与 @w:hAnsi；写的若是 @w:asciiTheme/@w:hAnsiTheme 主题记号，这里显示按 theme1.xml 解出来的面名）：' +
        '只改默认值——段落或 run 自己写了字体的那些仍然照自己那一条排' },
    { key: 'font_east_asia', group: 'char', label: '默认中文字体', text: true,
      title: '文档默认中日韩字体（同一枚 w:rFonts 的 @w:eastAsia）：混排文档里西文与中文是两枚字体，' +
        '只填上面那框时中文不会变' },
    { key: 'size_pt', group: 'char', label: '默认字号', cls: 'of-def-size', enum: true,
      title: '文档默认字号（w:docDefaults 的 w:sz，文件里存半磅）：那一排是 Word 的中文字号对应的磅值。' +
        '改了它，整篇没有自己写字号的段落都跟着动' },
  ];

  /** 段落族那几枚（发进 default_para）：行距一次给两枚，判据住在后端的 LineSpacing 那一处。 */
  var OFFICE_DEFAULT_PARAS = [
    { key: 'space_before_pt', group: 'para', label: '默认段前', min: 0,
      title: '文档默认段前距（w:docDefaults/w:pPrDefault/w:pPr/w:spacing 的 @w:before，单位磅）' },
    { key: 'space_after_pt', group: 'para', label: '默认段后', min: 0,
      title: '文档默认段后距（同一枚 w:spacing 的 @w:after，单位磅）。公文里段后 0 是常见要求' },
    { key: 'line_rule', group: 'para', label: '默认行距', cls: 'of-def-line', pair: true,
      title: '文档默认行距（w:spacing 的 @w:line 与 @w:lineRule）：一次给两枚——倍数档走 auto，' +
        '磅值档走 exact，单独给任何一枚都不成立' },
  ];

  /** 按字段名回查那两张表里的一行（label 与 title 只在那两张表里写一遍）。
   *  不按下标取：添一行或换顺序就会让另一枚控件挂上隔壁的说明。 */
  function officeDefCfg(key) {
    var all = OFFICE_DEFAULT_CHARS.concat(OFFICE_DEFAULT_PARAS);
    for (var i = 0; i < all.length; i++) {
      if (all[i].key === key) return all[i];
    }
    return null;
  }

  /** 默认字号的那些档：磅值是 Word 中文字号表里的数（三号 16、小四 12、五号 10.5 那一套）。
   *  value 用数，label 把两种叫法都写出来，因为文件里只有磅值而用户认的是字号名。 */
  var OFFICE_DEFAULT_SIZE_ITEMS = [
    { value: 26, label: '一号 26' }, { value: 22, label: '二号 22' },
    { value: 18, label: '小二 18' }, { value: 16, label: '三号 16' },
    { value: 15, label: '小三 15' }, { value: 14, label: '四号 14' },
    { value: 12, label: '小四 12' }, { value: 10.5, label: '五号 10.5' },
    { value: 9, label: '小五 9' }, { value: 7.5, label: '六号 7.5' },
  ];

  /** 默认行距的那些档：rule 与 pt 必须成对（见 word_fields.go 那句'与 line_value 必须一起给'）。
   *  value 用 rule|pt 那一串拼法：回显比对与选项值同一形状，不需要 match 钩子（见下面那枚 echo）。 */
  var OFFICE_DEFAULT_LINE_ITEMS = [
    { value: 'auto|1', label: '单倍', rule: 'auto', pt: 1 },
    { value: 'auto|1.15', label: '1.15 倍', rule: 'auto', pt: 1.15 },
    { value: 'auto|1.5', label: '1.5 倍', rule: 'auto', pt: 1.5 },
    { value: 'auto|2', label: '2 倍', rule: 'auto', pt: 2 },
    { value: 'exact|12', label: '固定 12 磅', rule: 'exact', pt: 12 },
    { value: 'exact|16', label: '固定 16 磅', rule: 'exact', pt: 16 },
    { value: 'exact|20', label: '固定 20 磅', rule: 'exact', pt: 20 },
    { value: 'exact|28', label: '固定 28 磅', rule: 'exact', pt: 28 },
  ];

  /** 当前默认值里那一枚字段的读数（字符串；空串＝这份文件没说这一项）。
   *  与'布局'那一页的 officeCtlEcho 分开：那里的源是 FmtState.pages 里某一节，
   *  这里的源是 FmtState.defaults 一份，两个来源混进一台工厂就会有一处读错源。 */
  function officeDefEcho(key) {
    var d = FmtState.defaults || {};
    var v = d[key];
    if (v === true) return 'true';
    if (v === false) return 'false';
    if (v == null) return '';
    return String(v);
  }

  /** 发一次文档默认值改动。两族各自成体，所以按 group 决定挂在哪个键下面：
   *  default_char / default_para 这两个键名只在这一处出现（与后端 wordTypesetRequest 同一拼法），
   *  抄第二处的那天就是它与后端分叉的那天——分叉不报错，请求照发，后端回一句'没有这些字段'。
   *  不带 section：默认值是文档级的一件事，没有'改哪一节'这一问。 */
  function officeDefSend(group, patch, what) {
    if (!patch) return;
    var body = {};
    if (group === 'char') body.default_char = patch; else body.default_para = patch;
    fmFmtSend(body, what);
  }

  /** 一枚默认值输入框：形状复用'布局'那一页的那一组类（of-ctl-num / of-ctl-k / of-ctl-v），
   *  所以这里不新增一条 CSS。text 真＝吃字体名（原样发字符串），否则吃一个数（磅）。
   *  值在构造当场填：那时还不需要的容器，也与 officeCtlNum 同一条理由。 */
  function officeDefField(o) {
    var wrap = document.createElement('label');
    wrap.className = 'of-ctl-num';
    wrap.title = o.title || '';
    var k = document.createElement('span');
    k.className = 'of-ctl-k';
    k.textContent = o.label;
    var v = document.createElement('input');
    v.type = 'text';
    v.className = 'of-ctl-v';
    // 门牌用 data-of-def 而不是 data-of-key：后者是 15e 那趟按页面读数回填的标记，
    // 挂上去这一框就会被某一节的页面值盖掉（而它说的是整篇默认值）。
    // 它同时是 e2e 定位那一枚框的唯一把手，所以只许由这一处写（围栏 ⑯ 钉着）。
    v.setAttribute('data-of-def', o.key);
    v.spellcheck = false;
    v.value = o.text ? officeDefEcho(o.key) : officeCtlNumText(officeDefEcho(o.key), o.int);
    v.addEventListener('change', function () {
      var raw = String(v.value || '').trim();
      if (raw === '') return; // 空串＝这一档没意见，不发（发一次零补丁只留一份撤销快照）
      if (o.text) {
        var patch = {};
        patch[o.key] = raw;
        officeDefSend(o.group, patch, o.label + ' ' + raw);
        return;
      }
      var n = o.int ? parseInt(raw, 10) : parseFloat(raw);
      if (!isFinite(n)) {
        toast(o.label + ' 要的是一个数（单位是磅，1 厘米 ≈ 28.35 磅）', 'warn');
        v.value = officeCtlNumText(officeDefEcho(o.key), o.int);
        return;
      }
      if (o.min != null && n < o.min) {
        toast(o.label + ' 不能小于 ' + o.min, 'warn');
        v.value = officeCtlNumText(officeDefEcho(o.key), o.int);
        return;
      }
      var p2 = {};
      p2[o.key] = n;
      officeDefSend(o.group, p2, o.label + ' ' + n);
    });
    wrap.appendChild(k);
    wrap.appendChild(v);
    return wrap;
  }

  /** 一枚默认值下拉：与 officeCtlEnum 分开写，因为回填的源不同（那里读某一节的页面读数，
   *  这里读 FmtState.defaults）。门牌与 15e 同一式两枚：data-of-def 记**字段名**（e2e 与围栏按它定位；
   *  15e 那趟回填只吃 data-of-key，所以这里绝不挂那一枚——挂上就会被某一节的数盖掉），
   *  data-of-cls 记**它自己的类名**（fmFmtEchoSelect 按类找控件）。
   *  回填函数挂在节点上（_ofDefEcho），与 15e 的 _ofStartEcho 同一式：不再抄第二份'哪一枚读哪一格'的表。 */
  function officeDefEnum(o) {
    var sel = fmFmtSelect({
      cls: o.cls,
      title: o.title,
      placeholder: o.label,
      items: o.items,
      pick: function (it) { o.pick(it); },
    });
    sel.setAttribute('data-of-def', o.key);
    sel.setAttribute('data-of-cls', o.cls);
    sel._ofDefEcho = o.echo;
    return sel;
  }

  /** 15e 画完那一页之后调的补回填（只有下拉需要它：占位项的文字要在节点进容器之后才改得了）。
   *  与 officeCtlEchoValues 各走各的源，共用同一件 fmFmtEchoSelect——
   *  '匹配不到就退回占位词'那条约定只实现一遍。 */
  function officeCtlEchoValuesExtra(box) {
    if (!box || !box.querySelectorAll) return;
    box.querySelectorAll('select[data-of-def]').forEach(function (one) {
      if (typeof one._ofDefEcho !== 'function') return;
      fmFmtEchoSelect(box, one.getAttribute('data-of-cls'), one._ofDefEcho(FmtState.defaults || {}));
    });
  }

  /** 字号那一枚：回显读 size_pt，选中发 Number（后端那一族吃的是数）。 */
  function officeDefSizeSelect() {
    var cfg = officeDefCfg('size_pt') || {};
    return officeDefEnum({
      key: 'size_pt', group: 'char', cls: 'of-def-size', label: cfg.label || '默认字号',
      title: cfg.title || '',
      items: OFFICE_DEFAULT_SIZE_ITEMS,
      echo: function (d) { return d.size_pt == null ? '' : String(d.size_pt); },
      pick: function (it) { officeDefSend('char', { size_pt: Number(it.value) }, '默认字号 ' + it.label); },
    });
  }

  /** 行距那一枚：value 是 rule|pt 那一串，所以回显把当前读数拼成同一形状来比。 */
  function officeDefLineSelect() {
    var cfg = officeDefCfg('line_rule') || {};
    return officeDefEnum({
      key: 'line_rule', group: 'para', cls: 'of-def-line', label: cfg.label || '默认行距',
      title: cfg.title || '',
      items: OFFICE_DEFAULT_LINE_ITEMS,
      echo: function (d) { return (d.line_rule && d.line_value) ? (d.line_rule + '|' + d.line_value) : ''; },
      pick: function (it) {
        officeDefSend('para', { line_rule: it.rule, line_value: it.pt }, '默认行距 ' + it.label);
      },
    });
  }

  /** '设计'那一页的整排控件。
   *  参照项目那一页有两组：文档格式（主题/颜色/字体/段落间距/效果/设为默认值）与页面背景
   *  （水印/页面颜色/页面边框）。这一窗把其中真有发射器的两枚做成了真控件——默认字体（西文与
   *  中文两枚、字号一枚）就是它的'字体'那一档，段前/段后/行距就是它的'段落间距'那一档；
   *  其余每一件事一句灰字点名，不画按下去不动的钮。 */
  function officeCtlBuildDesign() {
    var fonts = [];
    var spacings = [];
    for (var i = 0; i < OFFICE_DEFAULT_CHARS.length; i++) {
      if (!OFFICE_DEFAULT_CHARS[i].enum) fonts.push(officeDefField(OFFICE_DEFAULT_CHARS[i]));
    }
    fonts.push(officeDefSizeSelect());
    for (var j = 0; j < OFFICE_DEFAULT_PARAS.length; j++) {
      if (!OFFICE_DEFAULT_PARAS[j].pair) spacings.push(officeDefField(OFFICE_DEFAULT_PARAS[j]));
    }
    spacings.push(officeDefLineSelect());
    return [
      fmFmtGroup(fonts, OFFICE_DESIGN_GROUPS[0]),
      fmFmtGroup(spacings, OFFICE_DESIGN_GROUPS[1]),
      fmFmtGroup([officeCtlHint(
        '主题、主题颜色、主题字体方案、形状效果都要写 theme1.xml 与关系表，这一版只读它、没有发射器；' +
        '“设为默认值”改的是本机 Word 的模板文件，不是这一份文档。水印与页面边框要往文档里插图形对象，' +
        '页面颜色要写 w:background——三样同样没有写侧。')], OFFICE_DESIGN_GROUPS[2]),
    ];
  }

  // ──── 插入那一页补的两枚（常用符号 / 日期时间）────

  /** 常用符号那一排：value 就是要落进文件的那一枚字符，label 带名字。
   *  这些都是 w:t 里的普通字符，不需要域、不需要关系表——所以它们真落得了盘。 */
  var OFFICE_SYMBOL_ITEMS = [
    { value: '、', label: '、 顿号' }, { value: '。', label: '。 句号' },
    { value: '《', label: '《 书名号（左）' }, { value: '》', label: '》 书名号（右）' },
    { value: '“', label: '“ 双引号（左）' }, { value: '”', label: '” 双引号（右）' },
    { value: '‘', label: '‘ 单引号（左）' }, { value: '’', label: '’ 单引号（右）' },
    { value: '—', label: '— 破折号' }, { value: '…', label: '… 省略号' },
    { value: '·', label: '· 间隔号' }, { value: '℃', label: '℃ 摄氏度' },
    { value: '±', label: '± 正负号' }, { value: '×', label: '× 乘号' },
    { value: '÷', label: '÷ 除号' }, { value: '≤', label: '≤ 小于等于' },
    { value: '≥', label: '≥ 大于等于' }, { value: '≠', label: '≠ 不等于' },
    { value: '‰', label: '‰ 千分号' }, { value: '§', label: '§ 节号' },
  ];

  /** 把一串文字追加到光标那一段的末尾（走 edit.texts 的整段重写）。
   *  三道闸，缺一都可能改出一份没人要的文件：
   *    没点段落 —— 锚点是数出来的位置，猜一段就会改到别的段上；
   *    纸面上找不到那一段 —— 同上，宁可不发；
   *    那一段里有图片或链接 —— 整段重写会把段内各 run 并到第一枚上，图与超链接就此擦掉。
   *  重写时只取 textContent：那是纸面上此刻写着的那串字（后端会按它自己的读法比 old_text，
   *  这里不发 old_text，理由与 15e 的 officeCtlRewritePara 同一条）。 */
  function officeCtlAppendParaText(s, what) {
    if (!FmtState.caret) { toast('先在纸面上点一段——符号与日期追加到哪一段由它决定', 'warn'); return; }
    var p = officeStartParaEl();
    if (!p) { toast('纸面上找不到那一段（这一版只画前面若干段，或那一段没有编号）', 'warn'); return; }
    if (p.querySelector('img, a')) {
      toast('那一段里有图片或链接：整段重写会把它们擦掉，这一路不发。要在那一段中间加符号请换一段或直接在 Word 里改', 'warn');
      return;
    }
    var anchor = FmtState.caret;
    officeCtlEditSend({ texts: [{ anchor: anchor, new_text: (p.textContent || '') + s }] }, what, true);
  }

  /** 今天那一串的写法：公文与中文正文里用的是 2026年11月2日 这一式，不带时刻。
   *  只在这里拼一次；label 与提示语都从这一句取，免得屏上说的与写进文件的不一致。 */
  function officeCtlTodayText() {
    var d = new Date();
    return d.getFullYear() + '年' + (d.getMonth() + 1) + '月' + d.getDate() + '日';
  }

  /** 插入那一页的'符号'一组（由 15e 的 officeCtlBuildInsert 调，与另两组同屏）。
   *  参照项目那一组还有公式与编号：公式要写 oMath 那一族，编号要写 w:numPr 与 numbering.xml，
   *  两样这一版都没有发射器，所以不画成灰钮。 */
  function officeCtlInsertSymbolGroup() {
    var sym = fmFmtSelect({
      cls: 'of-ins-symbol',
      title: '把选中的符号追加到光标那一段的末尾（w:t 里的普通字符）。整段重写，所以那一段里有图片或链接时不发',
      placeholder: '常用符号',
      items: OFFICE_SYMBOL_ITEMS,
      pick: function (it) { officeCtlAppendParaText(it.value, '插入符号 ' + it.label); },
    });
    return fmFmtGroup([
      sym,
      fmFmtButton({ key: 'of-ins-date', label: '插入今天日期',
        title: '把今天的日期按文字追加到光标那一段的末尾（' + officeCtlTodayText() + '）。' +
          '这不是 Word 的日期域，落进文件的是那一串字，之后不会自己更新',
        onclick: function () { officeCtlAppendParaText(officeCtlTodayText(), '插入日期'); } }),
      officeCtlHint('公式（oMath）与编号（w:numPr）这一版没有写侧；符号与日期走整段重写，' +
        '段内各 run 的直接格式会并到第一枚上，那一段有图片或链接时会拒发。'),
    ], '符号');
  }

  // ──── 审阅那一页 ────

  /** 纸面上那几段的字数读数：段落数、中文字数、西文词数、合计字数。
   *  尺子只有 08g 那一把：行数取 fmFindLines（与状态栏那枚'共几字'同一个来源），
   *  逐行计数取 fmNavCountIn，CJK 的字表取 FM_CJK——同一枚字在两侧既算字又算词会让计数直接翻倍，
   *  所以这三处一个都不抄。合计那一格与状态栏必然同数，那条等式由 e2e 量一遍。
   *  回 null＝纸面还没出来（这一形没有纸面，或还没装载）。 */
  function officeReviewCounts() {
    var paper = fmNavPaper();
    if (!paper) return null;
    var lines = fmFindLines(paper);
    var cjkRe = new RegExp('[' + FM_CJK + ']', 'g');
    var paras = paper.querySelectorAll('p[data-anchor]').length;
    var total = 0, cjk = 0;
    for (var i = 0; i < lines.length; i++) {
      var raw = lines[i].raw || '';
      total += fmNavCountIn(raw);
      var hits = raw.match(cjkRe);
      if (hits) cjk += hits.length;
    }
    return { paras: paras, total: total, cjk: cjk, latin: total - cjk };
  }

  /** '审阅'那一页：参照项目那四组里这一版只有'字数统计'做得动（它本来就不改文件，读的是纸面）。
   *  读数复用 15b 那两枚工厂（officeEchoItem/officeEchoGroup），所以这里不新增一条 CSS，
   *  观感与 xlsx/pptx 的回显行同一族：没有边框、没有 cursor、按下去不动。 */
  function officeCtlBuildReview() {
    var c = officeReviewCounts();
    var rows = c ? [
      ['段落数', c.paras], ['中文字数', c.cjk], ['西文词数', c.latin], ['合计字数', c.total],
    ] : [['段落数', '—'], ['中文字数', '—'], ['西文词数', '—'], ['合计字数', '—']];
    return [
      officeEchoGroup({ name: '字数统计', rows: rows }),
      fmFmtGroup([officeCtlHint(
        '数的是纸面上画出来的那些段——一次同步渲染有段落上限（800 段），超限时后端会在正文末尾点名' +
        '从哪一段起没画，那一趟的字数只是前面那些段的。口径与右下角状态栏同一把尺（中文按字、西文按词）。' +
        '拼写与语法检查没有校对引擎；批注、修订轨迹、比较文档这三族后端读不到部件，也就写不回去。'),
      ], '本版做不到'),
    ];
  }
