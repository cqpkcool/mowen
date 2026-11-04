  // ═══════════════════════════════════════════════════════════════
  // 15c-office-xlsx.js — 办公窗里只有 Excel 那一形才有的那两条横栏
  //
  // 这一片负责'底部那一排表签'与'顶部那一行公式栏'——回显与写入两半。它画的不是两份新数据：
  // 名单还是 08i 交给导航那一族的同一份，格子上的地址与原文还是后端已经写进 DOM 的那一份，
  // 而写回去那一趟递的也只有'锚点 + 新值'两样（出口在 15b 的 officePatchSend）。
  //
  // 为什么单独一片：这两样只在办公窗、只在 xlsx 显形（文件弹窗那一格没有这两枚元素，
  // Word / PPT 两形也没有），而 15 片已经贴着'开与合'的名单、15b 是功能区那一族——
  // 挤进任何一片都会让那一片的名单与它管的横栏不一致。
  //
  // 三条口径：
  //   ① 表签条是**同一份名单的第二枚投影**，不是第二个名单：条目取 FmNavState.items（08i 交上来的那份，
  //      含读不出、没画上纸的那些），点下去走 fmNavGoto。自己算一遍 offsetTop 就有了第二套定位，
  //      两套分叉时的症状是'点 Sheet3 跳到 Sheet2'，而且两边都不报错。
  //   ② 公式栏回显与写入都只认**文件里那一格**：地址读后端写的 data-ref，原文读那一格的 textContent，
  //      写回去走 15b 那一个 `patch` 出口（docproc 的定点改写：只换那一枚 <c> 的字节）。
  //      能不能打字由后端当场答（layoutEnvelope 递的 canPatch），这一片不抄扩展名清单；
  //      两条缺席各说各的话：那份文件没有引擎（旧版 .xls）⇒ 整栏只读；那一格里有换行 ⇒ 只读这一格
  //      （<input> 装不下换行，浏览器会把 \n 吃掉——写回去的就不是回显出来的那个值）。
  //      fx 那一枚仍只当装饰：sheetproc 发的是显示值、没有数式通道，公式格由引擎点名拒改。
  //   ③ 这一片只在**办公那一面**动手：开关读 docSurfaceGet()，不看元素在不在屏上——
  //      #ofSheetBar 与 #ofPaper 是常驻 DOM（窗关着只是不显形），只看元素会把弹窗那一格的名单
  //      也投进那一排里，症状是'重开办公窗先闪出一排上一份文件的表签'。
  //      皮那边（29 片按 of-kind-xlsx 判显隐）与这里各管一件事：皮管看不看得见，这里管做不做，
  //      两处都写显隐就会分叉。

  /** 底部那一排表签：把当前那份名单重画一遍。
   *  由 08g 的 fmNavRender 在名单画完之后递一次时机（两族共用一条链，不在这里监听响应）。
   *  items 为空时也照清：留着上一份工作簿的那一排，就是'换了一份文件还看见旧表名'。 */
  function officeSheetBarRender() {
    if (docSurfaceGet() !== 'office') return;
    var bar = $('#ofSheetBar');
    if (!bar) return;
    bar.innerHTML = '';
    var items = (typeof FmNavState !== 'undefined' && FmNavState.items) || [];
    for (var i = 0; i < items.length; i++) bar.appendChild(officeSheetTab(items[i]));
    officeSheetBarSync();
  }

  /** 一枚表签。button 而不是 div：原生吃 Tab 聚焦与 Enter/Space，不必像大纲栏头部那样自己补键盘。
   *  名字里带'（版式读不出）'的那一行照旧可点（fmNavGoto 自己判 el 是否连着文档，点下去不动），
   *  与左边那一栏同一条形状——'少一行'比'多一行点不动'难查得多。 */
  function officeSheetTab(it) {
    var b = document.createElement('button');
    b.type = 'button';
    b.className = 'of-sheet';
    b.setAttribute('data-anchor', it.anchor);
    b.title = it.text; // 文件内容只走 title/textContent，不进 innerHTML
    b.textContent = it.text;
    b.addEventListener('click', function () { fmNavGoto(it); });
    return b;
  }

  /** 高亮'纸口现在压着哪一张表'：判据与左栏那一列共用 FmNavState.active（08g 现算的那个数）。
   *  两处各读一遍滚动位置就会出现'亮的是 Sheet2、状态栏说第 3 张'。 */
  function officeSheetBarSync() {
    if (docSurfaceGet() !== 'office') return;
    var bar = $('#ofSheetBar');
    if (!bar) return;
    var tabs = bar.querySelectorAll('.of-sheet');
    var active = (typeof FmNavState !== 'undefined' && FmNavState.active) || '';
    for (var i = 0; i < tabs.length; i++) {
      tabs[i].classList.toggle('on', tabs[i].getAttribute('data-anchor') === active);
    }
  }

  /** 点着那一格记住的东西：{sheet, ref, anchor, raw, shown, locked}，null＝这一窗里还没点过。
   *  住在这一片而不是 OfficeView.state：只有公式栏那一路读它（回显、写入、重画之后找回），
   *  放进 state 就要 08l 那张宿主表再添一个键，而 machinery 那一侧永远不会读它。 */
  var officeCellSel = null;

  /** 选中区（合并用的跨格范围）：{sheet, a1, b2}（两枚都是 A1 形坐标串），null＝还没有区。
   *  与 officeCellSel 分开记：officeCellSel 是「点着的那一格」（公式栏与样式控件的主语），
   *  而合并要的是一片区——点一格再按住 Shift 点第二格就得到这片区。两件事主语不同，别并成一枚。 */
  var officeCellRange = null;

  /** 把一枚 A1 那种坐标解成 {col, row}（col 从 1 起，AB12 → {col:28,row:12}）。
   *  解不出回 null（坐标头不是字母、或尾巴不是数字）——那时这片区就不算数，退回只选了一格。 */
  function officeCellRefCR(ref) {
    var m = /^([A-Za-z]+)(\d+)$/.exec((ref || '').trim());
    if (!m) return null;
    var col = 0;
    var s = m[1].toUpperCase();
    for (var i = 0; i < s.length; i++) col = col * 26 + (s.charCodeAt(i) - 64);
    return { col: col, row: parseInt(m[2], 10) };
  }

  /** 列号翻回字母名（1→A，28→AB）：officeCellRefCR 的反函数，两枚一起才把 A1:B2 现算出来，
   *  不在别处抄一份列名表（那张表一改、页面与后端分叉，症状是「合并后回执的跨度与读侧对不上」）。 */
  function officeColName(col) {
    var s = '';
    while (col > 0) {
      var r = (col - 1) % 26;
      s = String.fromCharCode(65 + r) + s;
      col = Math.floor((col - 1) / 26);
    }
    return s;
  }

  /** 这一片区的锚点串（表名!A1:B2，归一到两枚坐标各自的最小/最大）。
   *  没区或区只盖一格时回空串——合并至少要两格，发一枚单格的 merge 后端会拒、页面上就成了「点了没反应」。 */
  function officeCellRangeAnchor() {
    if (!officeCellRange) return '';
    var a = officeCellRefCR(officeCellRange.a1);
    var b = officeCellRefCR(officeCellRange.b2);
    if (!a || !b) return '';
    if (a.col === b.col && a.row === b.row) return '';
    var sc = Math.min(a.col, b.col), ec = Math.max(a.col, b.col);
    var sr = Math.min(a.row, b.row), er = Math.max(a.row, b.row);
    return (officeCellRange.sheet ? officeCellRange.sheet + '!' : '') +
      officeColName(sc) + sr + ':' + officeColName(ec) + er;
  }

  /** 把选中区的格子挂上高亮（of-cell-sel），并清掉上一次的旧高亮。
   *  只在这张表内找 td：一个工作簿里几张表的 A1 各自算各自的那一枚。找不到那张表就不动——
   *  由调用方保证 sheet 是文件里真有的名字（officeCellSheet 给出的就是那个）。 */
  function officeCellRangePaint() {
    var paper = $('#ofPaper');
    if (!paper) return;
    var old = paper.querySelectorAll('td.ws-cell.of-cell-sel');
    for (var i = 0; i < old.length; i++) old[i].classList.remove('of-cell-sel');
    if (!officeCellRange) return;
    var sec = paper.querySelector('section.ws-sheet[data-sheet=' + officeAttrSel(officeCellRange.sheet) + ']');
    if (!sec) return;
    var a = officeCellRefCR(officeCellRange.a1), b = officeCellRefCR(officeCellRange.b2);
    if (!a || !b) return;
    var sc = Math.min(a.col, b.col), ec = Math.max(a.col, b.col);
    var sr = Math.min(a.row, b.row), er = Math.max(a.row, b.row);
    var tds = sec.querySelectorAll('td.ws-cell[data-ref]');
    for (var j = 0; j < tds.length; j++) {
      var cr = officeCellRefCR(tds[j].getAttribute('data-ref'));
      if (!cr) continue;
      if (cr.col >= sc && cr.col <= ec && cr.row >= sr && cr.row <= er) {
        tds[j].classList.add('of-cell-sel');
      }
    }
  }

  /** 丢掉选中区（换形/换文件/换单格时）：状态与高亮一起清，留着上一片的蓝框就是句假话。 */
  function officeCellRangeForget() {
    officeCellRange = null;
    var paper = $('#ofPaper');
    if (!paper) return;
    var old = paper.querySelectorAll('td.ws-cell.of-cell-sel');
    for (var i = 0; i < old.length; i++) old[i].classList.remove('of-cell-sel');
  }

  /** 点格子时把那一格的地址与原文写进顶部那一行，并记住它好把改动写回去。
   *  只听 td.ws-cell：坐标槽（行号 / 列头 / 左上角那枚）不是'某一份内容'，
   *  把它们回显成 A1 那种地址就是句假话。
   *  选中框挂在格子自己的 class 上（皮里那条是 outline，不改盒子尺寸——border 会把行高顶高，
   *  而 24 片那条围栏正盯着'文件里的数不许有第二个出处'）。 */
  function officeCellPick(ev) {
    var paper = $('#ofPaper');
    if (!paper) return;
    // 折叠钮画在行头 <th> 里，不是格子。先按它认一遍：走到下面那句 td.ws-cell 的查找上，
    // 这一击会因为「 closest 不到格子」直接 return，钮就成了看着能点、点了没反应的装饰。
    var olBtn = ev.target && ev.target.closest ? ev.target.closest('span.ws-ol-btn') : null;
    if (olBtn && paper.contains(olBtn)) {
      officeOutlineToggle(olBtn);
      return;
    }
    var td = ev.target && ev.target.closest ? ev.target.closest('td.ws-cell') : null;
    if (!td || !paper.contains(td)) return;
    // 按住 Shift 点第二格＝把选中区从已点着的那一格拉到这一格（合并要的是一片区，不是一格）。
    // 没有已点着的那一格、或这一击与已点着的不是同一张表时，不当成拉区、退回普通点选。
    if (ev.shiftKey && officeCellSel) {
      var sheet = officeCellSheet(td);
      if (sheet && sheet === officeCellSel.sheet) {
        var ref = td.getAttribute('data-ref') || '';
        if (ref && ref !== officeCellSel.ref) {
          officeCellRange = { sheet: sheet, a1: officeCellSel.ref, b2: ref };
          officeCellRangePaint();
          officeEchoSet(officeCellEchoGroups(td));
          return;
        }
      }
    }
    officeCellRangeForget();
    officeCellMark(td);
    officeCellShow(td);
    officeEchoSet(officeCellEchoGroups(td));
  }

  /** 把选中框搬到这一格上（只认纸面里那一枚，脱文档的旧节点不救）。 */
  function officeCellMark(td) {
    var paper = $('#ofPaper');
    if (!paper) return;
    var prev = paper.querySelector('td.ws-cell.of-cell-on');
    if (prev && prev !== td) prev.classList.remove('of-cell-on');
    td.classList.add('of-cell-on');
  }

  /** 记住点着的那一格，并把它回显进公式栏 + 重算那一栏能不能打字。
   *  记的是**锚点串**而不是 DOM 节点：纸面每次重画都 innerHTML 清空，节点当场脱离文档，
   *  留着它等于'公式栏说的是一格已经不存在的读数'。锚点是文件里的事实（表名 + 坐标），
   *  落盘重画之后照它还能找回来（见 officeCellRecover）。
   *  锚点一律带表名（`表名!A1`）：引擎在多于一张表时**明确要求**给表名，光写 A1 会被点名拒掉，
   *  而这一窗底下那一排永远列着几张表——不带名字就是'改了没反应'。
   *  原文**不 trim**：sheetproc 把显示值原样写进 <td>，前后没有多加空白，所以 textContent 里
   *  那对空格是文件里的；trim 过的串回写就把' 待办'变成'待办'。 */
  function officeCellShow(td) {
    var sheet = officeCellSheet(td);
    var ref = td.getAttribute('data-ref') || '';
    var raw = td.textContent || '';
    var multi = /[\r\n]/.test(raw);
    var shown = multi ? raw.replace(/\r?\n/g, '⏎') : raw;
    officeCellSel = {
      sheet: sheet,
      ref: ref,
      anchor: (sheet ? sheet + '!' : '') + ref,
      raw: raw,
      shown: shown,
      locked: multi,
    };
    officeFormulaEcho(ref, shown);
    officeFormulaGate();
  }

  /** 这一格属于哪张表：问 08i 那一句唯一的读者（'data-sheet' 的字面名整份语料只许出现一处，
   *  见 fmGridSheetName 那条注释）。回空串＝找不到所属那张表（不该发生；真发生时锚点就不带表名，
   *  由引擎回一句实话而不是猜一张）。 */
  function officeCellSheet(td) {
    var sec = td && td.closest ? td.closest('section.ws-sheet') : null;
    return fmGridSheetName(sec);
  }

  /** 公式栏此刻能不能打字，以及那一格的 title 说什么。三把闸同判，缺一把就是一条
   *  '能打字却打不进文件'的栏子（这一条正是本片口径②那条纪律的反面）：
   *    ① 后端说这一份文件有定点改写引擎——读版式响应里的 canPatch，不在这儿抄扩展名清单：
   *       旧版二进制的 .xls 画得出网格，而 docproc 那一格没有它的引擎；
   *    ② 点着过一格（没点过时那一栏是空的，光标落在空栏上只会让人以为它已经指着什么）；
   *    ③ 那一格是单行（换行在 <input> 里存不住，见上面 officeCellShow 那一段）。
   *  三把各说一句为什么，写在 title 上——'按不动'与'不知道为什么按不动'是两种体验。 */
  function officeFormulaGate() {
    var t = $('#ofFormulaText');
    if (!t) return;
    var st = OfficeView.state;
    var why = '';
    if (!st || !st.canPatch) why = '这一份文件没有定点改写的引擎（旧版 .xls 读得出网格、改不动内容）';
    else if (!officeCellSel) why = '先点一格，公式栏改的是点着的那一格';
    else if (officeCellSel.locked) why = '这一格里有换行，这一版公式栏只改单行';
    t.readOnly = !!why;
    t.title = why || ('改写 ' + (officeCellSel.anchor || '这一格') + '：回车写入，Esc 取消');
  }

  /** 丢掉'正指着哪一格'：换形、换文件、以及重画之后那一格已经不在了（读失败的那张表、
   *  或上限之后没画的那些行）。跟着把那一栏收回空值——留着上一格的读数就是句假话。 */
  function officeCellForget() {
    officeCellSel = null;
    officeCellRangeForget();
    officeFormulaEcho('', '');
    officeFormulaGate();
  }

  /** 落盘之后纸面重画，把公式栏指回**新 DOM 里**的那一格（08e 在渲染完成后递这一次时机）。
   *  不找回的症状不是'看不见'而是'说错话'：那一栏写着改之前那一串，而文件已经是新值——
   *  用户照着它再按一次回车，就把引擎算出来的那个新值又覆盖回去。
   *  找不回来就整栏清空（officeCellForget），不猜隔壁那一格。 */
  function officeCellRecover() {
    if (docSurfaceGet() !== 'office') return;
    if (!OfficeView.state || OfficeView.state.kind !== 'xlsx') return;
    if (!officeCellSel) { officeFormulaGate(); return; }
    var td = officeCellFind(officeCellSel.sheet, officeCellSel.ref);
    if (!td) { officeCellForget(); return; }
    officeCellMark(td);
    officeCellShow(td);
    officeEchoSet(officeCellEchoGroups(td));
  }

  /** 按'表名 + 坐标'在新纸面上找回那一格。两个值都来自文件，所以进选择器之前一律过
   *  officeAttrSel 转义（helper 住在 15b，与 officeInline 同族——两形共用的那把尺子）。 */
  function officeCellFind(sheet, ref) {
    var paper = $('#ofPaper');
    if (!paper || !ref) return null;
    var sec = paper.querySelector('section.ws-sheet[data-sheet=' + officeAttrSel(sheet) + ']');
    if (!sec) return null;
    return sec.querySelector('td.ws-cell[data-ref=' + officeAttrSel(ref) + ']');
  }

  /** 回车：把公式栏里那一串写回点着的那一格。
   *  三条不发：只读那一档（为什么只读已经写在 title 上，这里不复述第二份判据）、
   *  没点着格子、以及**一个字都没改**。最后一条不发不是省事：每次改动都会覆盖那份唯一的撤销快照，
   *  一次空改动等于把'真正的上一步'挤掉。
   *  不递 old_text（见 15b 那一段口径）：后端比的是引擎算出的显示值，日期与千分位都在格式后面，
   *  从 UI 这一侧递过去会因为归一化而报'目标已过期'——那是给用户一句假警告。
   *  引擎自己的拒（公式格、从未写入过的空格）由 08f 那条链原样点在提示条里，这里不重述一遍判据。 */
  function officeCellCommit() {
    var t = $('#ofFormulaText');
    if (!t || t.readOnly) return;
    if (!officeCellSel || !officeCellSel.anchor) {
      toast('先点一格——公式栏改的是点着的那一格', 'warn');
      return;
    }
    var next = String(t.value == null ? '' : t.value);
    if (next === officeCellSel.raw) return;
    officePatchSend(officeCellSel.anchor, next, '改 ' + officeCellSel.anchor);
  }

  /** Esc：取消这一次编辑，把那一栏放回文件里那一串。
   *  stopPropagation 是必须的：这一窗自己听 document 上的 Escape（15 片的 officeBind——那一下是'关窗'），
   *  正在改一格时它说的显然是'不改了'。同一条做法见 08g 的查找框。 */
  function officeFormulaCancel() {
    var t = $('#ofFormulaText');
    if (!t) return;
    t.value = officeCellSel ? officeCellSel.shown : '';
    officeFormulaGate();
  }

  /** 点着一格后功能区那一排的读数：三组，组名抄 Calc 那页的 RibbonGroup（字体 / 对齐方式 / 边框）。
   *  为什么只有这两组：这两组问的每一项都能在 td 自己的 style 属性里量到。
   *  '数字'那一组（千分位、小数位、货币）在后端是**格式号**，sheetproc 把它压成了显示值，
   *  DOM 里没有留任何一条可量的声明——那一组宁可不画，也不能凭显示值猜回格式。
   *  缺席那一路的口径来自发射侧（cellHTML 那一段的每个 if）：
   *    · 字号／字体缺席 ＝ 与工作簿默认相同（那两句是发射条件），所以答'默认'而不是猜一个数；
   *    · 加粗／倾斜／下划线／删除线缺席 ＝ 文件里没写这一项，所以答'否'；
   *    · 字色缺席＝跟着默认字色，填充缺席＝没有底色，各答各的那一句；
   *    · 对齐缺席＝general（文本靠左），垂直与换行缺席＝文件没写，答'默认'。
   *  返回的表由 15b 那一片现画，这里只负责'读什么、怎么翻译'。 */
  function officeCellEchoGroups(td) {
    var dec = officeInline(td, 'text-decoration');
    var color = officeInline(td, 'color');
    var fill = officeInline(td, 'background');
    return [
      {
        name: '字体',
        rows: [
          ['字体', officeInline(td, 'font-family') || '默认'],
          ['字号', officeInline(td, 'font-size') || '默认'],
          ['加粗', officeInline(td, 'font-weight') === 'bold' ? '是' : '否'],
          ['倾斜', officeInline(td, 'font-style') === 'italic' ? '是' : '否'],
          ['下划线', dec.indexOf('underline') >= 0 ? '是' : '否'],
          ['删除线', dec.indexOf('line-through') >= 0 ? '是' : '否'],
          ['字色', color || '默认', color],
          ['填充', fill || '无', fill],
        ],
      },
      {
        name: '对齐方式',
        rows: [
          ['水平', officeWord(OF_HALIGN, officeInline(td, 'text-align')) || '常规（靠左）'],
          ['垂直', officeWord(OF_VALIGN, officeInline(td, 'vertical-align')) || '默认'],
          ['换行', officeWord(OF_WRAP, officeInline(td, 'white-space')) || '默认'],
        ],
      },
      // 边框那一组：四条边各自的那一句 CSS 声明，量得到就照原文回显、量不到就说'无'。
      // 这一组在 .xlsx 上是多余的（15h 那一排六枚钮的按下态读的就是同样那四句声明），
      // 真正只有这一条出口的场合是 .xls——那份文件没有样式写侧，页面只能'说什么'而不能'改什么'。
      {
        name: '边框',
        rows: [
          ['上', officeInline(td, 'border-top') || '无'],
          ['下', officeInline(td, 'border-bottom') || '无'],
          ['左', officeInline(td, 'border-left') || '无'],
          ['右', officeInline(td, 'border-right') || '无'],
        ],
      },
    ];
  }

  /** 三张查表：把 CSS 那一串英文值翻成 Calc 界面上那几个词。
   *  为什么 distributed / justify 合成一条：后端把 xlsx 的 distributed 就发成 justify（CSS 没有那一型），
   *  所以页面上这两种读数是同一条声明，回显只能说'两端'——替文件区分出那一型就是编。 */
  var OF_HALIGN = { center: '居中', right: '右对齐', left: '左对齐', justify: '两端' };
  var OF_VALIGN = { top: '上', bottom: '下', middle: '居中' };
  var OF_WRAP = { 'pre-wrap': '是', nowrap: '否' };

  /** 查表：值不在表里就照原样回显，不替它编一个中文词（后端哪天多发一种型，这里读到的是那句真话）。 */
  function officeWord(map, v) {
    if (!v) return '';
    return map[v] || v;
  }

  /** 绑一次（officeBind 调）。监听挂在纸面这一枚常驻元素上，不是挂在格子上：
   *  纸面每次重画都会 innerHTML 清空，逐格绑就每重画一次要重绑几百枚，而且旧闭包会留在
   *  已脱离文档的那批节点上（换一份文件时那些点击还在动空气）。
   *  公式栏那一枚 input 也是常驻的（它在 markup 里，不随纸面重建），所以它同样一次绑好。 */
  function officeXlsxBind() {
    var paper = $('#ofPaper');
    if (paper && !paper._ofCellBound) {
      paper._ofCellBound = true;
      paper.addEventListener('click', officeCellPick);
      // 同一枚钮的键盘入口：Space 与 Enter 都照浏览器的钮那样按下去。
      // 挂在纸面上而不是钮上——纸面每次重画都换掉整批节点，逐枚绑就成了'旧闭包动空气'。
      paper.addEventListener('keydown', function (e) {
        if (e.key !== ' ' && e.key !== 'Enter') return;
        var btn = e.target && e.target.closest ? e.target.closest('span.ws-ol-btn') : null;
        if (!btn || !paper.contains(btn)) return;
        e.preventDefault();
        officeOutlineToggle(btn);
      });
    }
    var fx = $('#ofFormulaText');
    if (!fx || fx._ofFxBind) return;
    fx._ofFxBind = true;
    fx.addEventListener('keydown', function (e) {
      if (e.key === 'Escape') {
        e.stopPropagation();
        officeFormulaCancel();
        return;
      }
      if (e.key !== 'Enter') return;
      e.preventDefault();
      officeCellCommit();
    });
  }

  /** 折/展开一组行分组明细。只动**这一枚钮自己折住的那些行**。
   *
   * 为什么要把「谁折的」写在行上（data-ol-by）而不是数一遍区间：参考项目那边为此专门留了两本账
   * （calc_outline.rs 的 CollapseTracker：hidden_rows 与 collapsed_groups 各一本），
   * 理由同一条——展开一组不许把「因为别的原因藏着」的行一起放出来。这一族里那个「别的原因」
   * 是文件里的 hidden="1"，而那些行我们压根没画进纸面（隐藏行不画是既有口径），
   * 所以这里剩下的唯一来源就是上一枚钮：拿 data-ol-by 记它，正对应那两本账的第二本。
   * 嵌套的两组（外层区间把内层连它的汇总行一起收进去）也靠它分开：外层的区间罩得住内层那一组，
   * 不带归属地整段放开，就会把内层刚折起来的明细又放出来。
   * 行号→<tr> 只在**这一张表**里找（section.ws-sheet）：一个工作簿里几张表的行号是各自数的。 */
  function officeOutlineToggle(btn) {
    var sec = btn.closest ? btn.closest('section.ws-sheet') : null;
    if (!sec) return;
    var sum = btn.getAttribute('data-ol-sum');
    var a = parseInt(btn.getAttribute('data-ol-start'), 10);
    var b = parseInt(btn.getAttribute('data-ol-end'), 10);
    if (!(a >= 1) || !(b >= a)) return; // 区间读不出就不动：宁可钮没反应，也别把整张表藏掉
    var folded = btn.getAttribute('data-ol-collapsed') === '1';
    var n = 0;
    for (var r = a; r <= b; r++) {
      var tr = sec.querySelector('tr[data-row="' + r + '"]');
      if (!tr) continue; // 文件里藏着的那一行本来就没画上纸（见包注释那条口径）
      if (folded) {
        if (tr.getAttribute('data-ol-by') === sum) {
          tr.removeAttribute('hidden');
          tr.removeAttribute('data-ol-by');
          n++;
        }
      } else {
        // 只折「此刻看得见」的行：已经被上一枚钮折住的那几行既不重写归属、也不计进这一趟。
        // 照的是参考那边 collapse_group 的口径（源: slint-shell/src/main.rs 那一支——折叠时把
        // currently_hidden_fn 递进闭包，只隐当下可见的行）。少这一句的后果是实打实的假账：
        // 外层一折就把内层那两行的归属改成外层，再展开外层就把内层刚折的明细全放了出来。
        if (tr.hasAttribute('hidden')) continue;
        tr.setAttribute('hidden', '');
        tr.setAttribute('data-ol-by', sum);
        n++;
      }
    }
    btn.setAttribute('data-ol-collapsed', folded ? '0' : '1');
    btn.textContent = folded ? '−' : '+';
    btn.setAttribute('aria-label', (folded ? '折叠第 ' : '展开第 ') + a + ' 到 ' + b + ' 行');
    btn.setAttribute('data-ol-rows', String(n)); // 这枚钮真的动了几行：e2e 与页面都按它核对，不靠猜
  }
