  // ═══════════════════════════════════════════════════════════════
  // 15b-office-ribbon.js — 办公窗功能区的那行页签（三形各自的名单 + 那一行的内容怎么给）
  //
  // 为什么页签要画全：roe-desktop 那三页的功能区顶上就是一行页签，只画'开始'一枚的话
  // 这一窗读起来是'一条工具栏'而不是'那一页'。功能区那一行按当前页签给这几样：
  //   · 08f 那条**能落盘**的工具栏（docx 的'开始'）
  //   · 15e 那一排**按页签现造**的控件（docx 的'插入''布局'，以及'开始'那条工具栏下面的
  //     补充一排——每一枚发的字段名都能在后端那三张字段表里找到，找不到就不该画；
  //     docx 的'设计'与'审阅'两页由同族的 15g 画，登记的表仍然只有 15e 那一张）
  //   · 15b 自己那条**只读回显行**（xlsx 点着一格 / pptx 点着一枚形状）
  // 只有 docx 的'开始'允许同时给两样（工具栏 + 补充那一排），其余各页仍是一页一样；
  // 三样都没有的才换成一句话。为什么是一句话而不是一排灰钮：灰钮按下去不动，与'一条空灰带'
  // 是同一类假话（用户裁定：不许画假旋钮），而一句话能说的是**这一版的能力到哪为止**——
  // 那句话在本项目里是真有出处的：同一个 files/doc-format 上有两条写侧。docx 走 wordproc 那四族
  // （直接格式 / 段落格式 / 结构编辑 / 页面与默认值），xlsx 与 pptx 走 docproc 的 CapPatch 那一格
  // （定点改写字：一格或一段，字节级 splice、原件其余部分一字不动）。
  // 所以'这一形到底能不能改'有两把尺，而两把都由后端当场答（wordproc 那道格式闸 +
  // layoutEnvelope 递出的 canPatch）——这一片以前写着'xlsx / pptx 后端零写入'，那句话现在假的，
  // 留在页面上只会把一次改得动的编辑劝回去。
  //
  // 两条口径：
  //   ① 可见性由**根上的类**说了算（of-tab-alt ＝那条能落盘的工具栏，of-echo-on ＝只读回显行，
  //      of-tab-ctl ＝这一页自己的控件行（它会顺手把工具栏藏掉），
  //      of-start-ctl ＝docx'开始'那一页在工具栏下面多补的那一排，
  //      of-home-ctl ＝xlsx'开始'那一页在**没有**工具栏时给的那一排样式控件（15h，与 of-echo-on 互斥）），
  //      不由 #ofRibbonBody 的 hidden 属性说了算。
  //      理由是这一格的工具栏归 08f 建：fmFmtMount 每次挂载都会写 bar.hidden = false，
  //      而它在'版式重画之后'也会被调一次——用 hidden 的话两条链会打架，
  //      症状是'停在'插入'那一页，工具栏却又自己冒出来'。类由这一片独写，08f 碰不到。
  //   ② 页签名单按形换，且只在这儿写一遍（OFFICE_RIBBON_TABS）。名单抄的是那三页的源码，
  //      不是照着截图猜的字：Word 的'设计'与 PPT 的'设计'是两件事，但两条都在各自名单里，
  //      写错一枚就是'Excel 的功能区上挂着'绘图'，而这一版连版面都没画'。
  // ═══════════════════════════════════════════════════════════════

  /** 三形的页签名单（第一个元素恒为'开始'＝选中那一枚）。
   *  抄自 roe-desktop：Writer / Calc / Impress 三枚 RibbonTabBar 的 label 清单。 */
  var OFFICE_RIBBON_TABS = {
    docx: ['开始', '插入', '设计', '布局', '引用', '邮件', '审阅', '视图'],
    xlsx: ['开始', '插入', '绘图', '页面布局', '公式', '数据', '审阅', '视图'],
    pptx: ['开始', '插入', '动画', '切换', '幻灯片放映', '审阅', '视图', '设计'],
  };

  /** 非'开始'那几页的一句话。按页签名查，查不到就用通用那一句——
   *  少一条不许报错，也不许退回到'开始'那一排控件（那等于说这一页有东西）。
   *  这一张表里**没有** Word 的'插入'与'布局'、没有 PPT 的'幻灯片放映'，也没有任何一形的'视图'：
   *  这五页已经长了真控件（布局与插入与三形的视图在 15e 那一片，放映那一页在 15f），
   *  一句'还不能落盘'与页面上那排按得动的钮同时出现，就是这一窗里最难查的那种自相矛盾。
   *  （'视图'那一句以前写的是'缩放已经长在右下角，不再重复一排钮'——三形的视图页都长了那三枚之后，
   *  它就成了一句谁也读不到的死话，围栏 ⑨ 现在会点名把它删掉。）
   *  '设计'与'审阅'两行反过来：它们**留着**，因为 Word 那两页此刻长了真控件（15g 的
   *  officeCtlBuildDesign / officeCtlBuildReview），而 pptx 的'设计'与 xlsx、pptx 的'审阅'仍然只有
   *  这一句话可说。同一枚页签在不同形上给不给看控件，判据住在 15e 那张 builder 表里（它按形分格），
   *  所以这一张按页签通用的表不会替长好了控件的那一形说话——围栏 ⑨ 逐 (形,页) 走查表次序钉的就是这件事。 */
  var OFFICE_TAB_NOTE = {
    设计: '这一页管整份文件的主题与配色，本版没有对应的写侧。',
    引用: '这一页是题注与交叉引用，本版没有造域的能力。',
    邮件: '这一页是邮件合并，本项目没有这一族工具。',
    审阅: '这一页是修订与批注：本版读得到正文，读不到修订轨迹。',
    绘图: '这一页是绘图工具，本版没有向表格画形状的能力。',
    页面布局: '这一页管列宽与打印区域，本版写不了这两样：xlsx 那条落盘通道只改格子里已有的值。',
    公式: '这一页要插入函数，而这一版写不了公式：xlsx 那条定点通道只改格子里已有的值，' +
      '公式格由引擎点名拒改（改了值公式就失效）。',
    数据: '这一页是筛选与排序，它要重排整张表：xlsx 那条落盘通道只改格子里已有的值。',
    动画: '这一页是动画，本版写不了动画：pptx 那两条落盘通道只改点着那一段的文字与样式。',
    切换: '这一页是切换效果，本版写不了切换：pptx 那两条落盘通道只改点着那一段的文字与样式。',
  };
  var OFFICE_TAB_NOTE_FALLBACK = '这一页的改动本版还不能落盘（能落盘的都长在已经有控件的那几页上）。';

  /** 同一枚页签在另一形上说的是另一句话：理由本来就不同——Word 的'插入'发得出
   *  texts / inserts / deletes，而另两形此刻只有'改格子里已有的值／改段落的文字'那一条定点通道。
   *  查表顺序是**先按形、再按页签、最后通用**，只在前一张表里加一条'插入：不能落盘'的话，
   *  Word 那一页就会被一句旧话盖住。
   *  这一张表里**没有** pptx 的'插入'：那一页已经长了'改这段文字'那枚钮（15e 的
   *  officeCtlBuildPptx），一句'放不了'与一枚按得动的钮同屏就是自相矛盾。 */
  var OFFICE_TAB_NOTE_KIND = {
    'xlsx:插入': '这一页要往表格里放的东西（图表、图片、透视表）本版落不了盘：xlsx 那条通道只改格子里已有的值。',
  };

  /** 这一形这一页该说的那句话（唯一的查表出口，officeTabApply 只问这一句）。 */
  function officeTabNoteText(kind, tab) {
    return OFFICE_TAB_NOTE_KIND[kind + ':' + tab] || OFFICE_TAB_NOTE[tab] || OFFICE_TAB_NOTE_FALLBACK;
  }

  /** '开始'那一页在这一形上到底挂不挂 **08f 那条共用工具栏**（决定'开始'那一枚按下去露出的是哪一路）。
   *  docx 挂——那条工具栏就是它的分组，一发一次真落盘。
   *  xlsx / pptx 不挂：那条工具栏由 fmFmtMount 建，而它只服务 docx，另两形那一路走的是
   *  fmFmtUnmount（整条摘下）。
   *  xlsx 的'开始'在 15h 里给一排**样式控件**（走 sheetproc 那一路 cell 数组），
   *  pptx 的'开始'在 15i 里也给一排（走 slideproc 那一路 deck 数组，字号／字族那七枚是段落里
   *  每一枚 run 的字符属性，对齐／行距／段前后／符号那五枚是段落属性）；
   *  两排都只在**点着了主语**（一格 / 一段）且后端答「这一份有样式写侧」时才长出来，
   *  否则退回这一片下面那条只读回显行（15d 的 officeShapeGroups）。
   *  还没点过的时候两形都不显形，那一段时间由 #ofTabNote 那句只读说明占着——
   *  一排'默认'与一条空灰带是同一类东西，宁可不画。
   *
   *  这一枚**不是**'这一形能不能改'的尺子，只管'开始那一页挂不挂 08f 那排钮'。
   *  另两形的写侧入口长在别处：xlsx 是顶部那条公式栏（改点着那一格的值）+ 15h 那一排（改样式），
   *  pptx 是'插入'那一页的'改这段文字'（改字）+ 15i 那一排（改样式）。
   *  能改的判据由后端当场答（layoutEnvelope 的 canPatch/canStyle），前端不抄扩展名清单。 */
  function officeHomeHasControls(kind) { return kind === 'docx'; }

  // ──── 只读回显行（xlsx 的一格 / pptx 的一枚形状）────
  //
  // 这一族为什么住在 15b（功能区那一片）而不是 15c/15d：三形的'一排读数'是同一件功能区的事，
  // 画法只有一份；**读什么**才是各形自己的事，所以那边只递一张表过来。
  // 三条口径：
  //   ① 值一律只读 inline style，也就是后端按文件写下的那串声明，绝不读 getComputedStyle——
  //      后者会把全局样式（24 片那三条'文件里根本没有这一列数'的界面例外）也算成文件说的，
  //      症状是回显行指着一条 Excel 里根本没设的属性说'这是文件里的'。
  //   ② 缺席那一路的答案按**后端那一支的发射条件**逐条给（粗体缺席＝文件里没写粗体，
  //      那就说'否'；字号缺席＝跟着工作簿默认走，那就说'默认'），不统一答一个词。
  //   ③ 每一格都是 textContent，没有 border、没有 cursor:pointer、按下去不动——
  //      它是读数，不是控件；给它一枚下拉框就是'按得动、什么都不做'那枚假旋钮。
  /** 当前那一排读数（null＝还没点过任何东西，或换形/换文件时刚清过）。
   *  存在这一片而不是 OfficeView.state：读者只有这一行的渲染与可见性；
   *  放进 state 就要 08l 那张宿主表再添一个键，而 machinery 那一侧永远不会读它。 */
  var officeEcho = null;

  /** 递上来一排读数（[{name, rows:[[标签, 值, 色块颜色可省]]}]），空数组＝收回去说那句话。
   *  由 15c（一格）与 15d（一枚形状）在点着那一刻调；这里不判该读哪些属性——那是各形的事实。 */
  function officeEchoSet(groups) {
    officeEcho = groups && groups.length ? groups : null;
    officeEchoRefresh();
  }

  /** 清掉回显（换形、换文件、关这一窗时由 15 片那句 officeChrome 调）。
   *  留着上一份的读数就是句假话——与公式栏那条'换形清空 A1'同一个理由。 */
  function officeEchoClear() {
    if (!officeEcho) return;
    officeEcho = null;
    officeEchoRefresh();
  }

  /** 重画这一行 + 重算功能区那一行的可见性（一次点选只走到这里一次，别在渲染里再算一遍可见性）。 */
  function officeEchoRefresh() {
    var box = $('#ofEcho');
    if (box) {
      box.innerHTML = '';
      if (officeEcho) {
        for (var i = 0; i < officeEcho.length; i++) box.appendChild(officeEchoGroup(officeEcho[i]));
      }
    }
    var kind = OfficeView.state && OfficeView.state.kind;
    if (kind) officeTabApply(kind);
  }

  /** 一组：复用功能区那两枚类（.fm-fmt-group / .fm-fmt-gname），所以名字带与组间那根描边
   *  在 docx 与另两形之间是同一份样式——起了两个类名就有了第二处观感出处。 */
  function officeEchoGroup(g) {
    var d = document.createElement('div');
    d.className = 'fm-fmt-group';
    var rows = g.rows || [];
    for (var i = 0; i < rows.length; i++) d.appendChild(officeEchoItem(rows[i]));
    var cap = document.createElement('span');
    cap.className = 'fm-fmt-gname';
    cap.textContent = g.name || '';
    d.appendChild(cap);
    return d;
  }

  /** 一格读数：标签 + 值（+ 可选的一枚色块）。值永远走 textContent——那是文件里的字符串。 */
  function officeEchoItem(row) {
    var wrap = document.createElement('span');
    wrap.className = 'of-echo-item';
    var k = document.createElement('span');
    k.className = 'of-echo-k';
    k.textContent = row[0];
    var v = document.createElement('span');
    v.className = 'of-echo-v';
    v.textContent = row[1] == null || row[1] === '' ? '—' : row[1];
    wrap.appendChild(k);
    wrap.appendChild(v);
    // 色块只在这张色号真来自文件时才挂：没有它就只留那串字，不替文件调一种颜色。
    // 它挂在值那一格里（不是标签那一级）：一格里上下两行，色块与色号是同一件事的两半。
    if (row[2]) {
      var sw = document.createElement('span');
      sw.className = 'of-echo-sw';
      sw.style.background = row[2];
      v.appendChild(sw);
    }
    wrap.title = row[0] + '：' + v.textContent;
    return wrap;
  }

  /** 读一枚元素**自己的** inline 声明（不是算出来的样式），并去掉后端给字体名加的那对引号。
   *  回空串＝文件里没说这一项，由调用方按各自那一支的发射条件决定说什么。 */
  function officeInline(el, prop) {
    var v = el && el.style ? el.style.getPropertyValue(prop) : '';
    return (v || '').replace(/["']/g, '').trim();
  }

  /** 把一枚值安全地放进 `[attr="…"]` 选择器里（反斜杠与双引号各打一遍 escapes）。
   *  15c 找回那一格、15d 找回那一段都要按**文件里的名字**回查 DOM：表名与锚点是文件给的，
   *  不经这一句就拼选择器字符串，等于给下一个改发射侧的人留一条注入路径。
   *  住在这一片而不是各自那一片：它与 officeInline 同族——两形共用的'读 DOM 的尺子'。 */
  function officeAttrSel(v) {
    return '"' + String(v == null ? '' : v).replace(/\\/g, '\\\\').replace(/"/g, '\\"') + '"';
  }

  /** 把 CSSOM 读回来的那一串颜色折成 input[type=color] 认的那一支。
   *  为什么必须折：后端在 style 属性里写的是 #RRGGBB，而 `el.style.getPropertyValue('color')`
   *  回的是**序列化后的** rgb(255, 136, 0)（CSSOM 对颜色只做这一种写法）。原生色块只接受
   *  小写 #RRGGBB 那种「简单颜色」，递给它 rgb(...) 会被静默丢掉、值停在 #000000——
   *  症状是「红色的格子在页面上显示成黑色」，而回显的那句说的是这一格的字色。
   *  回空串＝这一项现在没颜色（或不是那三种写法），由调用方决定用哪一枚缺省色顶上。 */
  function officeStyleHex(cssColor) {
    var v = String(cssColor || '').trim();
    if (!v) return '';
    if (/^#[0-9a-fA-F]{6}$/.test(v)) return v.toLowerCase();
    var m = /^rgba?\(\s*(\d+)[,\s]+(\d+)[,\s]+(\d+)/.exec(v);
    if (!m) return '';
    function two(i) {
      var n = Math.max(0, Math.min(255, parseInt(m[i], 10)));
      var h = n.toString(16);
      return h.length < 2 ? '0' + h : h;
    }
    return '#' + two(1) + two(2) + two(3);
  }

  // ──── '开始'那一页的三枚共用控件工厂（xlsx 在 15h、pptx 在 15i 都用这三枚）────
  //
  // 为什么从 15h 搬进这一片：那一页原本是 xlsx 独有的，第二条同款页签（pptx 的 15i）长出来时
  // 若继续留在原处，15i 就要调用名字写着 xlsx 的工厂——名字说「这是 Excel 的」而 PPT 那一排
  // 用的正是它，下一个人就会再画一族。这一片本来就住着两形共用的尺子（officeInline / officeAttrSel），
  // 形状工厂与尺子同属「两形共用」那一族。
  // 三枚都不读任何文档状态：主语、当前值、发什么都由调用方递进来，所以这一片不需要认识 slideproc。

  /** 一枚开关钮（按下态由调用方当场烘焙）。label 用字母的那几枚沿用 Word 那张表的分工：
   *  B／I／U 的图标就是那个字母，认字比认图形快（同一口径见 08h 的 FMT_ICONS 那段注释）。 */
  function officeCtlToggle(o) {
    var b = fmFmtButton({ key: o.key, label: o.label, svg: o.svg, title: o.title, onclick: o.onclick });
    if (o.on) b.classList.add('on');
    return b;
  }

  /** 一枚带小标签的输入框（字体名 / 字号 / 行距 / 段前段后）。
   *  形状复用'布局'那一排的三枚类（.of-ctl-num/-k/-v），所以在办公功能区里它与那些输入框
   *  是同一份外观——起了新类名就有了第二处观感出处。
   *  落盘时机是 change（失焦或回车）而不是 keyup：逐键发就把一份文件重存十几遍，
   *  而每一次都覆盖那唯一的撤销快照，用户看到的「上一步」会是他刚敲的半个数。 */
  function officeCtlInput(o) {
    var wrap = document.createElement('label');
    wrap.className = 'of-ctl-num';
    wrap.title = o.title || '';
    var k = document.createElement('span');
    k.className = 'of-ctl-k';
    k.textContent = o.label;
    var v = document.createElement('input');
    v.type = 'text';
    v.className = 'of-ctl-v' + (o.cls ? ' ' + o.cls : '');
    v.spellcheck = false;
    v.value = o.value || '';
    v.addEventListener('change', function () {
      var raw = String(v.value || '').trim();
      var out = o.parse(raw);
      if (out === null || out === undefined) {
        // parse 回空＝这一串不成形：把框收回原来那一串，不发（发了也只是一次零改动，白留一份快照）。
        v.value = o.value || '';
        return;
      }
      o.send(out, raw);
    });
    wrap.appendChild(k);
    wrap.appendChild(v);
    return wrap;
  }

  /** 一枚颜色：色块 + 取消那一项的小钮。
   *  色块用 input[type=color] 而不是自画一枚 swatch：原生那枚自带取色器，
   *  而它的值就是这一路要的 #RRGGBB（引擎的色号尺认 6 位与 8 位，发 6 位就没有那次折叠）。
   *  o.value 必须是**过一遍 officeStyleHex 的**读数，理由写在那一枚的注释里。
   *  取消那一枚发的是**空串**而不是「没给」：空串＝明确取消（回缺省色／无填充），
   *  没给＝这一项不动，这两件事在后端那句「在场 ≠ 非空」里是分开的。 */
  function officeCtlColor(o) {
    var wrap = document.createElement('label');
    wrap.className = 'of-ctl-num';
    wrap.title = o.title || '';
    var k = document.createElement('span');
    k.className = 'of-ctl-k';
    k.textContent = o.label;
    var row = document.createElement('span');
    row.className = 'of-st-row';
    var sw = document.createElement('input');
    sw.type = 'color';
    sw.className = 'of-st-color';
    sw.value = o.value || o.blank;
    sw.addEventListener('change', function () { o.send(sw.value); });
    var off = fmFmtButton({ key: o.cancelKey, label: o.cancelLabel, title: o.cancelTitle,
      onclick: function () { o.send(''); } });
    row.appendChild(sw);
    row.appendChild(off);
    wrap.appendChild(k);
    wrap.appendChild(row);
    return wrap;
  }

  /** 当前选中的那一枚页签名（每一形各自记住自己那行；换形时由 officeRibbonTabs 复位到'开始'）。
   *  存在这一片而不是 15 片的状态里：页签行的开与关只有这一处读者。 */
  var officeTabName = '开始';

  /** 这行页签上一次是为哪一形建的（空串＝还没建，或这一窗关着）。
   *  要的只是'这次换的是形，还是同一形重画了版式'这一问题的答案：后者必须保住用户
   *  正停着的那一页——每落一次盘 08e 都会重发版式，版式一到就 officeSyncKind → officeChrome →
   *  重建页签行，一路复位到'开始'的话症状是'改完一个页边距，那一排控件自己消失了'。 */
  var officeTabsKind = '';

  /** 一句话写进提示位（of-tab-alt 的那一条），并把当前页签名挂到 data 属性上供 e2e 认。
   *  用 textContent 而不是 innerHTML：那几句话里有'−／100%／＋'这种带符号的字，
   *  而这段话的出处是代码里的常量，没有任何一处需要 HTML。 */
  function officeTabSay(tab, text) {
    var note = $('#ofTabNote');
    if (!note) return;
    note.textContent = text || '';
    note.setAttribute('data-tab', tab || '');
  }

  /** 建一行页签并接好可见性（由 15 片的 officeChrome 调用；kind 为 null＝这一窗关着，整行清空）。
   *
   *  为什么每次换形都重建而不是复用：三形的名单长短与文字都不同（Word 8 枚、Excel 8 枚、PPT 8 枚，
   *  但字不一样），改类名不换 DOM 会让'Excel 的名单'带着'Word 的选中态'留在屏上。
   *  重建只发生在开一窗与换形两处，一次八个节点，不值 caching。
   *  选中态只在**换形**时回'开始'，同一形重画版式时留着（判据是 officeTabsKind，见上面那条理由）。 */
  function officeRibbonTabs(kind) {
    var strip = $('#ofRibbonTabs');
    var win = $('#officeView');
    if (!strip || !win) return;
    strip.innerHTML = '';
    if (!kind || !OFFICE_RIBBON_TABS[kind]) {
      win.classList.remove('of-tab-alt');
      win.classList.remove('of-echo-on');
      win.classList.remove('of-tab-ctl');
      officeTabsKind = '';
      if (typeof officeTabCtlForget === 'function') officeTabCtlForget();
      officeTabSay('', '');
      return;
    }
    var names = OFFICE_RIBBON_TABS[kind];
    var keep = officeTabsKind === kind && names.indexOf(officeTabName) >= 0;
    if (!keep) officeTabName = '开始';
    officeTabsKind = kind;
    for (var i = 0; i < names.length; i++) {
      strip.appendChild(officeTabButton(kind, names[i], names[i] === officeTabName));
    }
    officeTabApply(kind);
  }

  /** 一枚页签：button 元素（原生就能 Tab 聚焦 + Enter/Space 触发，不必自己补键盘）。
   *  role/aria-selected 是给读屏软件的：这一行是 tablist，选中态必须说得出口。 */
  function officeTabButton(kind, name, selected) {
    var b = document.createElement('button');
    b.type = 'button';
    b.className = 'of-tab' + (selected ? ' on' : '');
    b.setAttribute('role', 'tab');
    b.setAttribute('aria-selected', selected ? 'true' : 'false');
    b.textContent = name;
    b.setAttribute('data-tab', name);
    b.addEventListener('click', function () { officeTabPick(kind, name, b); });
    return b;
  }

  /** 点一枚页签：换选中态 + 换那一行的可见性与说法（不碰纸面、不碰工具栏的 DOM）。 */
  function officeTabPick(kind, name, btn) {
    var strip = $('#ofRibbonTabs');
    if (!strip) return;
    officeTabName = name;
    strip.querySelectorAll('.of-tab').forEach(function (t) {
      var on = t === btn;
      t.classList.toggle('on', on);
      t.setAttribute('aria-selected', on ? 'true' : 'false');
    });
    officeTabApply(kind);
  }

  /** 把'当前这一形 + 当前这一枚页签'翻译成三件事：功能区那一行给不给看、这一页的控件要不要现造、
   *  那句话写什么。判据只有一处（officeHomeHasControls + officeTabCtlBuilder + 那一句话的查表），
   *  所以版式重画之后 15 片回头调这一句就能把可见性重算一遍，不需要记'上一次是亮着还是灭着'。 */
  function officeTabApply(kind) {
    var win = $('#officeView');
    if (!win || !kind) return;
    var isHome = officeTabName === '开始';
    var hasControls = officeHomeHasControls(kind);
    // '开始'且这一形真有能落盘的排 → 露出 08f 建的那条工具栏；
    // '开始'且点着过一格／一枚形状 → 露出只读回显行；
    // 其余页签里，只有那张表点到的（Word 的'插入''布局''视图'在 15e、Word 的'设计''审阅'在 15g、
    // PPT 的'插入'在 15e、PPT 的'幻灯片放映'在 15f、Excel 的'开始'在 15h）→ 露出这一页自己的控件行；
    // 三样都没有的才换成一句话。回显行只在 hasControls 为假且这一页的样式控件画不出时增长，
    // 而 of-tab-ctl 只在非'开始'时长——那三排彼此互斥。唯一的例外是下面那两条 of-start-ctl 与 of-home-ctl。
    var showBar = isHome && hasControls;
    // xlsx 的'开始'那一页在点着一格且这一份有样式写侧时给一排真控件（15h 现造，字段清单由围栏 ⑱ 现问 handler）。
    // 它借同一格 #ofTabCtl 与同一族现造时机（paint-before-decide：builder 交空数组时 paint 回假，
    // 这一格就退回只读回显行 / 那一句话——绝不留一条亮着的空行，空灰带与假旋钮同一类）。
    // 与 of-echo-on 互斥：那一排控件已经把当前值烘焙在里面了（Word 那个字体框同一口径），
    // 再挂一排'—'回显就是把同一件事说两遍，且两处各说各的迟早分叉。
    var showHomeCtl = false;
    if (isHome && !hasControls && !!officeTabCtlBuilder(kind, officeTabName)) {
      showHomeCtl = officeTabCtlPaint(kind, officeTabName);
    }
    var showEcho = isHome && !hasControls && !showHomeCtl && !!officeEcho;
    var showCtl = !isHome && !!officeTabCtlBuilder(kind, officeTabName);
    // Word 的'开始'那一页多一排：15e 补的是后端早就支持、而共用工具栏没画的那 19 枚字段
    // （char/para 两张表剩下的那些）。它**与工具栏同时亮**，所以走一条独立根类，
    // 不借 of-tab-ctl——那一条的作用之一就是把 #ofRibbonBody 整条藏掉。
    // 为什么不把这几枚并进 08f 那条工具栏：那条是文件弹窗与办公窗共用的 DOM，加钮就改了
    // 原预览页的外观（用户裁定：一字不改）。
    var showStart = showBar && !!officeTabCtlBuilder(kind, officeTabName);
    win.classList.toggle('of-tab-alt', !(showBar || showEcho || showCtl || showStart || showHomeCtl));
    win.classList.toggle('of-echo-on', showEcho);
    win.classList.toggle('of-tab-ctl', showCtl);
    win.classList.toggle('of-start-ctl', showStart);
    win.classList.toggle('of-home-ctl', showHomeCtl);
    if (showHomeCtl) { officeTabSay('', ''); return; }
    if (showStart) {
      // 现造一次；造不出（这一格里没有 #ofTabCtl 那枚节点）就退回只有工具栏，
      // 而不是留一条亮着的空行——空灰带与假旋钮是同一类东西。
      if (officeTabCtlPaint(kind, officeTabName)) { officeTabSay('', ''); return; }
      win.classList.remove('of-start-ctl');
    }
    if (showBar) { officeTabSay('', ''); return; }
    if (showEcho) { officeTabSay('开始', ''); return; }
    if (showCtl) {
      // 现造一次：造不出（这一格里没有 #ofTabCtl 那枚节点）就退回那一句话，
      // 而不是留一条亮着的空行——空灰带与假旋钮是同一类东西。
      if (officeTabCtlPaint(kind, officeTabName)) { officeTabSay('', ''); return; }
      win.classList.remove('of-tab-ctl');
    }
    if (isHome) {
      // 这一句只说'这一排是读数'，不说'这一形改不动'——另两形的写侧入口各在别处
      // （xlsx 的公式栏改值、15h 那一排改样式 / pptx 的'插入'那一页改文字），
      // 在这儿写一句'没有写侧'就是把页面上按得动的那几处说成不存在。
      //
      // xlsx 这一句要分两档：canStyle 为假的那一份（旧版 .xls，BIFF8 记录里没有样式写回的机器）
      // 与 canStyle 为真的那一族走的是同一个入口（公式栏），但只有后者在下一格里还能长出样式控件，
      // 所以说辞必须对读者当下能按得动的东西负责——把'公式栏改值'单独一句留给 .xls，
      // 而 xlsx 的话里要多提'点一格看下一排'那一路。
      if (kind === 'xlsx') {
        var canStyle = !!(OfficeView.state && OfficeView.state.canStyle);
        officeTabSay('开始', canStyle
          ? '点着一格，这一排就换成那一格的字体与对齐控件（在上面的公式栏里改的是值，在这一排改的是样式）。'
          : '这一排是点着那一格的读数，只读。要改这一格：在上面那条公式栏里改完按回车。');
        return;
      }
      officeTabSay('开始', '这一排是点着那一枚形状的读数，只读。要改这一段文字：换到「插入」那一页。');
      return;
    }
    officeTabSay(officeTabName, officeTabNoteText(kind, officeTabName));
  }

  // ──── 定点改写那一族共用的那一个发件口 ────
  //
  // xlsx 的公式栏（15c）与 pptx 的'改这段文字'（15e）发的是**同一族**请求：body 里只有
  // `patch` 一个数组，后端据此分家走 docproc 的 CapPatch（见 doc_preview.go 那句
  // '按有没有给 patch 数组分家'）。收在这一个出口是为了两个键名只在这一片出现一遍——
  // 抄第二处 `patch:` / `new_text:` 的那天就是它与后端分叉的那天，而分叉不报错：
  // 请求照发，后端回'patch 里一条改写都没有'，用户看到的是'改了没反应'。
  //
  // 为什么这里**不带 old_text**：后端那一道校验比的是引擎算出的**显示值**（日期、千分位都在格式后面），
  // 而 UI 递给用户的是网格里那一串可见文字——两者不完全同一枚币种，从这一侧递出去只会因为格式
  // 归一化而报'目标已过期'，那是给用户一句假警告。同一条口径见 15e 的 officeCtlRewritePara。
  // 定位靠锚点本身：xlsx 是 `表名!A1`、pptx 是 `s:1.p:2`，都从纸面 DOM 现量，不靠用户抄。

  /** 发一次定点改写（改字）。anchor 由调用方按各自那一形现量，newText 可以是空串（清空那一格／那一段）。
   *  busy / 回执 / 重排全部交给 08f 的 fmFmtSend：那一条链已经管着'上一步还在落盘''这些没改成功'
   *  与改完重发版式，抄第二份就要在两边各修一次。 */
  function officePatchSend(anchor, newText, what) {
    fmFmtSend({ patch: [{ anchor: anchor, new_text: newText }] }, what);
  }
