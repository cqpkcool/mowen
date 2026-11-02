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

  /** 点格子时把那一格的地址与原文写进顶部那一行，并记住它好把改动写回去。
   *  只听 td.ws-cell：坐标槽（行号 / 列头 / 左上角那枚）不是'某一份内容'，
   *  把它们回显成 A1 那种地址就是句假话。
   *  选中框挂在格子自己的 class 上（皮里那条是 outline，不改盒子尺寸——border 会把行高顶高，
   *  而 24 片那条围栏正盯着'文件里的数不许有第二个出处'）。 */
  function officeCellPick(ev) {
    var paper = $('#ofPaper');
    if (!paper) return;
    var td = ev.target && ev.target.closest ? ev.target.closest('td.ws-cell') : null;
    if (!td || !paper.contains(td)) return;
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

  /** 点着一格后功能区那一排的读数：两组，组名抄 Calc 那页的 RibbonGroup（字体 / 对齐方式）。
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
