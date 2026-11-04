  // ═══════════════════════════════════════════════════════════════
  // 15d-office-deck.js — 办公窗里 PPT 那一形的左栏（缩略图名单）+ 形状点选回显 + 名单装饰的唯一入口
  //
  // 这一片干三件事：
  //   ① `officeRailDecorate()`：名单画完之后要补的装饰按形分派（xlsx→底部表签、pptx→左栏缩略图）。
  //      08g 那一族只递'名单重画了'这一个时机、只认这一个名字——它不该知道有几形、每形装饰什么，
  //      否则 08g 就变成第二份'哪一形长什么样'的清单（那份在 08e 的读者表里）。
  //   ② 左栏每一行前面挂一枚 132×84 的幻灯片缩略图，左下角一枚编号角标（照 roe-desktop 的 Impress 那页）。
  //   ③ 点着一枚形状 → 把它的尺寸、底色、描边与**那一段**文字的读数递给 15b 那条只读回显行，
  //      同时记住'这一下点中的是哪一段'（s:N.p:M）。功能区那一排始终只是读数；
  //      能落盘的那一枚在'插入'那一页上（15e 的 officeCtlBuildPptx 走 docproc 的定点改写，
  //      只改段落的文字）。图片与表格那两支没有文字层，于是没有锚点，那一枚钮按下去会点名说这一点。
  //
  // 三条口径：
  //   ① 缩略图**不是第二份渲染**：拿的就是纸面上那一枚 `.ws-slide` 的 cloneNode，再按槽宽缩一档。
  //      自己照后端 JSON 再画一遍就有了第二个渲染器——两份分叉时，缩略图与纸面在同一份文件上
  //      画出两个不同的版面，而那正是这一窗唯一的承诺（画的是文件里那个数）。
  //   ② 只在办公那一面、只在 pptx 那一形动手：判据是 docSurfaceGet() 与 OfficeView.state.kind。
  //      文件弹窗那一格的原预览页一个字都不改（用户裁定），所以这一族在 modal 那一路整条返回。
  //   ③ 画不进槽的那些事实在文字里说，不靠缩略图猜：读不出的那一张没有节点，缩略图就整枚不挂，
  //      行上的字照旧写着'版式读不出'——留一枚空白缩略图会被读成'这张是白的'。

  /** 装饰按形分派。由 08g 在名单重画之后递时机（xlsx 那一排与 pptx 这一栏都读同一份 items）。 */
  function officeRailDecorate() {
    if (typeof officeSheetBarRender === 'function') officeSheetBarRender();
    officeDeckThumbs();
  }

  /** 给左栏每一行挂上缩略图。幂等：已经挂过（行上带着 .of-thumb-row）就整行跳过，
   *  所以纸面重排、名单重画之后重复调用不会把同一枚图叠两次。 */
  function officeDeckThumbs() {
    if (docSurfaceGet() !== 'office') return;
    if (!OfficeView.state || OfficeView.state.kind !== 'pptx') return;
    var box = $('#ofOutlineBody');
    if (!box) return;
    officeDeckBind();
    var items = FmNavState.items || [];
    for (var i = 0; i < items.length; i++) officeDeckThumbOne(box, items[i]);
  }

  /** 一行一枚。行的文字搬进 label 那一格：基类那两条 nowrap/ellipsis 打在'整行只有一个文本节点'上，
   *  而这一行现在是竖排两格（图在上、名在下），省略号必须算在名字那一格里。 */
  function officeDeckThumbOne(box, it) {
    var row = box.querySelector('.fm-outline-item[data-anchor="' + it.anchor + '"]');
    if (!row || row.classList.contains('of-thumb-row')) return;
    row.classList.add('of-thumb-row');
    var label = document.createElement('span');
    label.className = 'fm-outline-label';
    while (row.firstChild) label.appendChild(row.firstChild); // 文本节点整体搬家，监听还挂在行上
    var line = document.createElement('span');
    line.className = 'of-thumb-line';
    var no = document.createElement('span');
    no.className = 'of-thumb-no';
    no.textContent = officeDeckNo(it);
    var slot = document.createElement('span');
    slot.className = 'of-thumb';
    line.appendChild(no);
    line.appendChild(slot);
    row.appendChild(line);
    row.appendChild(label);
    // 读不出的那一张（后端清单里有、纸面上没有节点）：角标照挂（它是文件里的序号），图整枚不挂。
    if (!it.el || !it.el.isConnected) { no.textContent = officeDeckNo(it) || '—'; return; }
    fmNavLazy(slot, function () { officeDeckDraw(slot, it); });
  }

  /** 角标上那个数：取**文件里的放映序号**（属性名从导航口径拿，这里不抄字面 data-slide），
   *  而不是名单下标——清单里可能有整张没画的，两者会差一截，而用户看到的'第 N 张'必须是文件里那个 N。 */
  function officeDeckNo(it) {
    var attr = FmNavState.nav && FmNavState.nav.num;
    if (!attr || !it.el) return '';
    return it.el.getAttribute(attr) || '';
  }

  /** 真正的画：克隆纸面那一枚，量它**未缩放**的宽度，按槽宽缩一档。
   *  缩放系数用 clone 自己的 offsetWidth 而不是原节点：原节点在缩放层里（--doc-zoom 挂在祖先上），
   *  offsetWidth 量到的是放大后的数，用它会缩两次；clone 挂在左栏里，那个数就是文件写的画布尺寸。
   *  transform 而不是 zoom：zoom 会把槽内的布局重算一遍（形状的定位是 inline 的 pt 值，
   *  两档刻度混在一处就会错位），scale 只改最终成像。 */
  function officeDeckDraw(slot, it) {
    if (!it.el || !it.el.isConnected) return;
    var c = it.el.cloneNode(true);
    c.removeAttribute('id'); // 防御：后端这一族现在不发 id，将来发了就是在同一页上造重复门牌
    c.classList.remove('ws-slide-hidden'); // 那圈红虚线在 84px 高的一格里只会读成'图坏了'；行上的文字已经说了被跳过
    slot.appendChild(c);
    var w = c.offsetWidth;
    var h = c.offsetHeight;
    if (!(w > 0) || !(h > 0)) return;
    var k = slot.clientWidth / w;
    c.style.transformOrigin = '0 0';
    c.style.transform = 'scale(' + k + ')';
    // 槽高按画布比例定死（132 宽那一档下 84 是 4:3 的来处），高画布（16:9 那张）按比例自定，
    // 多出来的高度由槽的 overflow 裁掉——不裁的话下一行的图会压在这一行的名字上。
    slot.style.height = Math.round(Math.min(slot.clientHeight || 84, h * k)) + 'px';
  }

  // ──── 点着一枚形状：功能区那条只读回显行（画法与口径在 15b，这里只答'读什么'）────

  /** 绑一次。监听仍挂在纸面那枚常驻元素上（与 15c 那一片同一条理由：重画会清空子树，
   *  逐枚绑会把闭包留在已脱离文档的节点上）。 */
  function officeDeckBind() {
    var paper = $('#ofPaper');
    if (!paper || paper._ofShBound) return;
    paper._ofShBound = true;
    paper.addEventListener('click', officeDeckPick);
  }

  /** 点着那一段记住的东西：{anchor, text}，null＝这一窗里还没点过有文字层的形状。
   *  '插入'那一页的'改这段文字'读的就是这一枚（15e）；记锚点串而不是记节点，
   *  理由与 15c 那一片同一条：纸面每次重画都 innerHTML 清空，节点当场脱离文档。 */
  var officeDeckSel = null;

  /** 点一枚形状：选中框挂在这枚自己的 class 上，同时把它文件里的读数交给回显行，
   *  并记住这一下点中的是哪一段（回显行的字体／段落两组读的就是那一段，锚点也列出来）。
   *  只认 .ws-sh[data-shape]——data-shape 只有**本张**形状才领号（版式与母版带来的装饰不领号，
   *  出处是 slideproc/html.go 的 shapeAttr），所以点装饰不会冒充'这一枚是本张的形状'。
   *  没点到形状（空白处、文字层的缝）就整条不动：清空等于抹掉上一枚的读数，
   *  而用户这一刻什么新东西都没点——与 15c 那一支同一条判据。 */
  function officeDeckPick(ev) {
    var paper = $('#ofPaper');
    if (!paper) return;
    var sh = ev.target && ev.target.closest ? ev.target.closest('.ws-sh[data-shape]') : null;
    if (!sh || !paper.contains(sh)) return;
    var prev = paper.querySelector('.ws-sh.of-sh-on');
    if (prev && prev !== sh) prev.classList.remove('of-sh-on');
    sh.classList.add('of-sh-on');
    var p = officeDeckParaOf(sh, ev.target);
    officeDeckSel = officeDeckSelOf(p);
    officeEchoSet(officeShapeGroups(sh, p));
  }

  /** 这一下点中的是哪一段（回 DOM 节点）。点落点若在文字层上，closest 直接给出那一段
   *  （一段一锚点，不猜）；点在形状的空处或描边上，退到那枚形状的第一段——'改这段文字'
   *  需要一个落点，而退到第一段是唯一说得出'会改到哪'的那一档（锚点会原样列在回显行上）。
   *  回 null＝这一枚没有文字层（图片、表格那两支）。 */
  function officeDeckParaOf(sh, target) {
    var p = target && target.closest ? target.closest('p.ws-p[data-anchor]') : null;
    if (!p || !sh.contains(p)) p = sh.querySelector('p.ws-p[data-anchor]');
    return p || null;
  }

  /** 节点 → 记住的那两样。锚点整串照后端写的搬（s:张.p:段）：段号是**按整张**排的，
   *  不是按这枚形状排的，这里自己数一遍就有了第二把尺子。
   *  没有锚点的那一段（母版带来的、后端没领号的）也回 null——宁缺一个落点，不猜一个坐标。 */
  function officeDeckSelOf(p) {
    if (!p) return null;
    var anchor = p.getAttribute('data-anchor') || '';
    if (!anchor) return null;
    return { anchor: anchor, text: p.textContent || '' };
  }

  /** 丢掉'正指着哪一段'：换形、换文件，以及重画之后那一段已经不在了。 */
  function officeDeckForget() {
    officeDeckSel = null;
  }

  /** 当前指着的那一段（15e 的'改这段文字'问这一句）。回 null 就是'没有落点'。 */
  function officeDeckTarget() {
    return officeDeckSel;
  }

  /** 落盘之后纸面重画，把回显行指回**新 DOM 里**的那一段（08e 在渲染完成后递这一次时机）。
   *  不找回的症状与 15c 同一条：那一排写着改之前的字号与字色，而文件已经是新的——
   *  它是读数，读数说旧值就是句假话。锚点串的张号与段号都不因'只换文字'而挪位（段落数没变），
   *  所以照它还能找回同一枚形状；找不回就整行收回那句话，不猜隔壁那一段。 */
  function officeDeckRecover() {
    if (docSurfaceGet() !== 'office') return;
    if (!OfficeView.state || OfficeView.state.kind !== 'pptx') return;
    if (!officeDeckSel) return;
    var paper = $('#ofPaper');
    var old = paper ? paper.querySelector('p[data-anchor=' + officeAttrSel(officeDeckSel.anchor) + ']') : null;
    var sh = old && old.closest ? old.closest('.ws-sh[data-shape]') : null;
    if (!sh || !paper.contains(sh)) {
      officeDeckForget();
      officeEchoClear();
      return;
    }
    sh.classList.add('of-sh-on');
    var p = officeDeckParaOf(sh, null);
    officeDeckSel = officeDeckSelOf(p);
    officeEchoSet(officeShapeGroups(sh, p));
  }

  /** 三组读数：形状本体 / 字体 / 段落。
   *  组名里'字体''段落'是 Impress 那页功能区真有的两组；'形状'那一组读的是尺寸与描边，
   *  那些数在 PowerPoint 里住在'形状格式'那一页——这一版没画那一页，所以这一组按读的东西起名，
   *  而不是挂一个本页没有的页签名。
   *  字体与段落两组读的是**点中那一段**（picked），不是'这枚形状的第一段'：一枚文本框里几段
   *  各自可以有号与色，读第一段而说'这是这一枚的字体'就是把一格的话安在整枚上。
   *  picked 为空（点在描边／空处）才退到第一段，并且把锚点列出来——那一格说的就是'退到了哪一段'。
   *  每一组的每一项都只读**这一枚元素自己**的 inline 声明（口径①）；读出空串时回显行画'—'，
   *  它说的是'后端这一支没往 DOM 里写下这一条'，可能是文件里真没写，也可能是那一支不认这一型
   *  （图案填充、渐变以外的型、解不出的色号都走这一路）——回显行不替文件猜是哪一种。 */
  function officeShapeGroups(sh, picked) {
    var gs = [officeShapeGeomGroup(sh)];
    var p = picked || sh.querySelector('p.ws-p');
    var run = p ? p.querySelector('span:not(.ws-bu)') : null;
    if (!p) return gs; // 图片与表格那两支没有文字层：这两组整个不画，比一排'—'诚实
    gs.push({
      name: '字体',
      rows: [
        ['字号', officeInline(run, 'font-size') || officeInline(p, 'font-size')],
        ['加粗', officeInline(run, 'font-weight') === '700' ? '是' : '否'],
        ['倾斜', officeInline(run, 'font-style') === 'italic' ? '是' : '否'],
        ['下划线', officeDec(officeInline(run, 'text-decoration'), 'underline')],
        ['字色', officeInline(run, 'color')],
        ['字体', officeInline(run, 'font-family')],
      ],
    });
    gs.push({
      name: '段落',
      rows: [
        // 锚点那一格是'插入'那页那枚钮会写回去的位置——把它摆在这儿，用户按之前就看得见落点。
        ['锚点', p.getAttribute('data-anchor') || ''],
        ['对齐', officePAlign(officeInline(p, 'text-align'))],
        ['行高', officeInline(p, 'line-height')],
        ['段前', officeInline(p, 'margin-top')],
        ['项目符号', p.querySelector('.ws-bu') ? '有' : '无'],
      ],
    });
    return gs;
  }

  /** 底色那一格特殊在有两个答案：CSS 里那条 transparent 是文件**明写** a:noFill（用户点了'无填充'），
   *  而什么都没有这一条声明可能是'没写填充'，也可能是那一支不画（图案、图片底纹、解不出的色号）。
   *  前者说得出'无填充'，后者只能说'—'——把两种缺席并成一句就是替文件撒谎。 */
  function officeShapeFill(sh) {
    var v = officeInline(sh, 'background');
    return v === 'transparent' ? '无填充' : v;
  }

  /** 形状本体那一组读数（序号／名字／占位符／宽／高／底色／描边）。
   *  这一组**没有写侧**，所以它是回显行与'开始'那一排控件（15i）共用的一份：
   *  of-home-ctl 与 of-echo-on 互斥，控件行会把回显行整条顶掉——那时几何这几枚还得有地方说，
   *  否则接通样式写侧反而让页面上读得到的数变少（那是倒退，不是进步）。
   *  抽成一枚函数而不是在两处各抄一遍：抄的那一处迟早与这里不一样。 */
  function officeShapeGeomGroup(sh) {
    return {
      name: '形状',
      rows: [
        ['序号', sh.getAttribute('data-shape') || ''],
        ['名字', sh.getAttribute('data-name') || ''],
        ['占位符', sh.getAttribute('data-ph') || ''],
        ['宽', officeInline(sh, 'width')],
        ['高', officeInline(sh, 'height')],
        ['底色', officeShapeFill(sh)],
        ['描边', officeInline(sh, 'border')],
      ],
    };
  }

  /** 装饰那一串可以并多条（后端就是这么攒的），所以按包含判，不按相等判。 */
  function officeDec(dec, want) {
    if (!dec) return '否';
    return dec.indexOf(want) >= 0 ? '是' : '否';
  }

  /** 段落对齐的中文档：这五个词对着 slideproc 的 alignOf 那一张表的**全部**出口，
   *  其中 space-between 是 xlsx 那边没有的一档（DrawingML 的 dist 只有 PPT 有）。 */
  function officePAlign(v) {
    if (!v) return '';
    return ({ left: '左对齐', center: '居中', right: '右对齐', justify: '两端', 'space-between': '两端分散' })[v] || v;
  }
