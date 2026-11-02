  // ═══════════════════════════════════════════════════════════════
  // 15f-office-show.js — 办公窗里 PPT 那一形的'幻灯片放映'那一页，以及放映本身
  //
  // 这一页在参考项目（roe-desktop 的 ImpressRibbonSlideShow.slint）里是两组：
  //   开始放映 = 从头开始 / 从当前开始（两枚大钮）；
  //   设置     = 放映设置 / 排练计时 / 隐藏幻灯片（三枚小钮，源码明写'纯UI骨架，所有按钮为空壳'）。
  // 这一片把前一组做成**真做事的**：按下去确实放得出那几张、确实跟着键盘走、确实按文件跳过
  // 写了 show="0" 的那几张。后一组一件都不画成钮——按下去不动的旋钮与一条亮着的空灰带
  // 是同一类假话（用户裁定），而这一族的写侧根本不在这一窗里（pptx 那条落盘通道只改段落的文字，
  // 见 15b 那片文件头与 docproc 的 CapPatch 那一格）。所以'设置'那一组换成一句灰字提示，
  // 说的是**这一版到底缺哪一侧**，不是'还没接上'。
  //
  // 三条口径：
  //   ① 放映**不是第二份渲染**：画面就是纸面上那一枚 .ws-slide 的 cloneNode，再按覆盖层的槽缩一档
  //      ——与 15d 那列缩略图同一条纪律。自己照后端 JSON 再画一遍就有了第二个渲染器，
  //      两份分叉时放映与预览会在同一份文件上画出两个版面，而'放映就是预览那一张'正是这一页的全部承诺。
  //   ② 缩放只用 transform: scale，不用 zoom——15d 那条理由在这里更硬：覆盖层整块是脱流的，
  //      zoom 会把槽内的布局重算一遍，而形状的定位是 inline 的 pt 值，两档刻度混在一处就错位。
  //   ③ '哪几张进放映''第几张'两把尺都不自己造：名单与编号一律现问导航口径
  //      （FmNavState.nav 的 sel / num 与 items / active，出处是 08e 那张读者表和 08j 的 fmDeckItems）。
  //      在这里抄一遍 '.ws-slide' 与 'data-slide' 字面量，就成了第三张'放映里有谁'的清单，
  //      而它落后时的症状是'放映跳过了没跳过的那张'——只有逐张对比才看得出来。
  //      被跳过的那几张读的是后端写下的 ws-slide-hidden 类（slideproc/html.go 的 m.hidden），
  //      前端不替文件决定谁上不上台。
  //
  // 覆盖层的门牌住在 markup 那一格（#ofShow），只由这一片写它的 hidden 与那一格里画什么；
  // 生命周期归 15 那片：换形、换文件、关窗都会调 officeShowStop()——留着上一份的放映，
  // 画的是已经脱离文档的那批节点（纸面每次重画都 innerHTML 清空）。
  // ═══════════════════════════════════════════════════════════════

  /** 放映中的那一份状态：{slides: [纸面节点], i: 当前下标}，null＝没在放。
   *  存的是**节点数组**而不是序号：节点与纸面同一批，判'这一张还在不在'只看 isConnected，
   *  而重新按后端 JSON 数一遍放映序就有了第二个出处。 */
  var officeShowState = null;

  /** 覆盖层那三枚钮与那一方槽是否已经接过监听（markup 是常驻的，一次绑好；
   *  键盘监听不在这儿——那一条跟着放映的开与合走，见 officeShowKeys）。 */
  function officeShowBindOnce() {
    var box = $('#ofShow');
    if (!box || box._ofShowBound) return;
    box._ofShowBound = true;
    var p = $('#ofShowPrev'), n = $('#ofShowNext'), x = $('#ofShowExit'), stage = $('#ofShowStage');
    if (p) p.addEventListener('click', function () { officeShowStep(-1); });
    if (n) n.addEventListener('click', function () { officeShowStep(1); });
    if (x) x.addEventListener('click', function () { officeShowStop(); });
    // 点到画面就走下一张：PowerPoint 的放映本来就是这么走的（鼠标与键盘同一件事）。
    // HUD 是槽的兄弟而不是子节点，所以那一排钮的点击不会顺路走到这里。
    if (stage) stage.addEventListener('click', function () { officeShowStep(1); });
  }

  /** '放映会放到的那几张'（纸面顺序＝放映序，跳过文件里写了不上台的那几张）。
   *  回空数组＝这一份里没有可放的张（整份都写了跳过，或纸面还没画上），由调用方点名原因。 */
  function officeShowList() {
    var paper = $('#ofPaper');
    var sel = officeShowUnitSel();
    if (!paper || !sel) return [];
    var nodes = paper.querySelectorAll(sel);
    var out = [];
    for (var i = 0; i < nodes.length; i++) {
      if (nodes[i].classList.contains('ws-slide-hidden')) continue;
      out.push(nodes[i]);
    }
    return out;
  }

  /** 放映名单的选择子：单位类名与'第几张'那枚属性都从导航口径现问（口径③）。
   *  读不到就回空串，让上面那一句早退——宁可不放，也不按一份猜出来的名单放。 */
  function officeShowUnitSel() {
    var nav = FmNavState.nav;
    if (!nav || !nav.sel || !nav.num) return '';
    return nav.sel + '[' + nav.num + ']';
  }

  /** 那一张在文件里的放映序号（HUD 上'第 N 张'的 N）。取的是后端写下的属性原值，
   *  不是名单下标——08j 那条'下标是清单里的第几行，用户看到的第 N 张必须是放映序里的第 N 张'
   *  在这里同一个口径：中间被跳过的张会让两把尺差一截。 */
  function officeShowNo(el) {
    var attr = FmNavState.nav && FmNavState.nav.num;
    if (!el || !attr) return '';
    return el.getAttribute(attr) || '';
  }

  /** '从当前开始'落在放映名单的哪一格。回 -1＝当前那一张之后再也没有上台的张。
   *  当前是哪一张读 FmNavState.active（状态栏'第几个'用的就是这一枚，两把尺同一处），
   *  不另起一份'我以为用户正看着哪张'：纸面滚动位置与名单选中态本来就由 08g 收在同一个值上。
   *  当前那张自己上了台 ⇒ 就是它；被跳过 ⇒ 往后第一张（放映里没有'停在一张不存在的画面上'那一档）。 */
  function officeShowStartIdx(slides) {
    var items = FmNavState.items || [];
    var it = null;
    for (var i = 0; i < items.length; i++) {
      if (items[i].anchor === FmNavState.active) { it = items[i]; break; }
    }
    if (!it || !it.el || !it.el.isConnected) return 0;
    var k = slides.indexOf(it.el);
    if (k >= 0) return k;
    for (var j = 0; j < slides.length; j++) {
      if (it.el.compareDocumentPosition(slides[j]) & Node.DOCUMENT_POSITION_FOLLOWING) return j;
    }
    return -1;
  }

  /** 开放映。fromCurrent＝从当前那一张起，否则从第一张上台的起。
   *  两枚钮的落空那一路都要点名说为什么（'放了没反应'最容易被读成'这一页是假的'）：
   *  一份都没有 ⇒ 纸面没画上或整份都写了跳过；从当前起没有 ⇒ 后面全被跳过。 */
  function officeShowStart(fromCurrent) {
    var slides = officeShowList();
    if (!slides.length) {
      toast('这一份里没有放映会放到的张：纸面上还没画上，或那几张都写着放映时跳过', 'warn');
      return;
    }
    var at = 0;
    if (fromCurrent) {
      at = officeShowStartIdx(slides);
      if (at < 0) {
        toast('当前那一张往后都没有上台的张（都写着放映时跳过）', 'warn');
        return;
      }
    }
    officeShowState = { slides: slides, i: at };
    officeShowBindOnce();
    officeShowKeys(true);
    var box = $('#ofShow');
    if (box) box.hidden = false;
    officeShowPaint();
  }

  /** 走一张：dir = -1 上一张 / +1 下一张。到头与到底都不动，而是把那一枚钮改成灭的——
   *  '按下去什么都不发生'与'这一枚此刻按不动'是两件事，后者才是页面上能说出口的那句真话
   *  （与标题条上撤销/重做同一画法：可用态由事实决定，见 15 片那句 officeSyncHistory）。 */
  function officeShowStep(dir) {
    var st = officeShowState;
    if (!st) return;
    var n = st.i + dir;
    if (n < 0 || n >= st.slides.length) return;
    st.i = n;
    officeShowPaint();
  }

  /** 收放映。幂等：没在放的时候调也安全（换形、换文件、关窗那三路都会点它）。
   *  槽里的克隆整块清掉——留着就是让下一次放映先闪出上一份的画面。
   *  没在放就早早退回：那三路里'换文件'是每次开档案都走的，若继续往下做，就会在纸面还没画上
   *  的那一刻把焦点抢给 #ofPaper（开档那一路紧接着自己会 focus，无需这里代劳）。 */
  function officeShowStop() {
    if (!officeShowOn()) {
      officeShowState = null;
      return;
    }
    officeShowState = null;
    officeShowKeys(false);
    var box = $('#ofShow');
    if (box) box.hidden = true;
    var stage = $('#ofShowStage');
    if (stage) stage.innerHTML = '';
    // 焦点交还纸面：键盘翻页（08g 的 fmNavKeys）听的就是这一格，
    // 不还给它的话，退出放映后按方向键动的是页面外面那一段。
    // 只在'这一窗还在屏上'的时候还——关窗那一路也走到这里，那时抢焦点会把用户刚点的那一枚
    // （文件列表、或弹窗里的某格）的焦点吃掉，症状是关掉窗之后 Tab 从纸面上重新开始数。
    var win = $('#officeView');
    var paper = $('#ofPaper');
    if (win && win.classList.contains('active') && paper) paper.focus();
  }

  /** 现在放着没有（e2e 与别族判据问这一句；状态不外露，只答这一问）。 */
  function officeShowOn() {
    return !!officeShowState;
  }

  /** 画当前那一张：克隆 → 按槽缩 → 读数（第几张 / 共几张 / 两枚钮的可用态）。
   *  每次走一张都整个重画：一屏一枚节点，省一次 appendChild 换来的是'上一张还挂在槽里'
   *  这种两张叠影的症状，不划算。
   *  节点已经脱离文档（落盘之后纸面重画，或这一窗被清过）⇒ 直接收摊回到编辑那一面，
   *  而不是画一块黑屏让用户猜放映还在不在。 */
  function officeShowPaint() {
    var st = officeShowState;
    var stage = $('#ofShowStage');
    if (!st || !stage) return;
    var cur = st.slides[st.i];
    if (!cur || !cur.isConnected) { officeShowStop(); return; }
    stage.innerHTML = '';
    var frame = document.createElement('div');
    frame.className = 'of-show-frame';
    var c = cur.cloneNode(true);
    c.removeAttribute('id'); // 防御：这一族现在不发 id，将来发了就是在同一页上造第二枚门牌
    frame.appendChild(c);
    stage.appendChild(frame);
    var w = c.offsetWidth;
    var h = c.offsetHeight;
    if (!(w > 0) || !(h > 0)) { officeShowStop(); return; }
    // 放大到填满槽（PowerPoint 的放映就是占满那块屏），比例不变形；
    // 高画布与宽画布都同一式：两个方向各量一次，取小的那一档，谁都不会被裁掉。
    var k = Math.min(stage.clientWidth / w, stage.clientHeight / h);
    if (!(k > 0)) k = 1;
    frame.style.width = Math.round(w * k) + 'px';
    frame.style.height = Math.round(h * k) + 'px';
    c.style.transformOrigin = '0 0';
    c.style.transform = 'scale(' + k + ')';
    var no = $('#ofShowNo');
    if (no) no.textContent = officeShowNoText(st);
    var p = $('#ofShowPrev'), n = $('#ofShowNext');
    if (p) p.disabled = st.i === 0;
    if (n) n.disabled = st.i >= st.slides.length - 1;
  }

  /** HUD 上那一句读数。'放映共 N 张'数的是**上台的那几张**，不是文稿里的张数——
   *  两个数在有跳过张的文件上就是不一样的，而这一格说的是这一刻按还有没有下一张。 */
  function officeShowNoText(st) {
    var cur = st.slides[st.i];
    return '第 ' + officeShowNo(cur) + ' 张 · 放映共 ' + st.slides.length + ' 张';
  }

  /** 键盘：只在放着的那一刻挂在 document 的**捕获**阶段，退出就摘（add/remove 同一枚函数引用）。
   *  为什么捕获：15 那片那条'Esc 关整张窗'挂在 document 的冒泡阶段，放映里那一下 Esc 说的是
   *  '退出放映'——捕获先跑，stopPropagation 之后冒泡那一路整条都不会再走（否则退出一次把窗也带走）。
   *  为什么不逐个元素绑：覆盖层不是表单元素，焦点在不在它身上取决于用户上一次按了什么。 */
  function officeShowKeys(on) {
    if (on) document.addEventListener('keydown', officeShowKey, true);
    else document.removeEventListener('keydown', officeShowKey, true);
  }

  /** 一次按键：走张、退出，其余一律放过（不抢走 Tab 之类本来就不该管的键）。
   *  方向键与翻页键同一件事：两族键盘习惯都要接得住（PowerPoint 放映就是左右上下/空格/回车/PageUp-Down 全吃）。 */
  function officeShowKey(e) {
    var st = officeShowState;
    if (!st) return;
    var k = e.key;
    if (k === 'Escape') {
      e.preventDefault();
      e.stopPropagation();
      officeShowStop();
      return;
    }
    if (k === 'ArrowRight' || k === 'ArrowDown' || k === 'PageDown' || k === ' ' || k === 'Spacebar' || k === 'Enter') {
      e.preventDefault();
      e.stopPropagation();
      officeShowStep(1);
      return;
    }
    if (k === 'ArrowLeft' || k === 'ArrowUp' || k === 'PageUp' || k === 'Backspace') {
      e.preventDefault();
      e.stopPropagation();
      officeShowStep(-1);
    }
  }

  // ──── '幻灯片放映'那一页的功能区（两枚真钮 + 一句这一版缺哪一侧）────

  /** 这一页的分组。抄 ImpressRibbonSlideShow 的两组形状，只把**做得到的**那组画成钮：
   *  '设置'那一组（放映设置 / 排练计时 / 隐藏幻灯片）在源码里自己就写着'纯UI骨架，所有按钮为空壳'，
   *  而这一窗的 pptx 写侧只有 CapPatch 那一格（改已有段落的文字）——三件都落不了盘，
   *  就换成一句点名缺哪一侧的灰字，不摆三枚按下去不动的假钮。
   *  '隐藏幻灯片'那一件尤其要说清：文件里写了跳过的张这一窗**读得到**（左边名单写着'放映时跳过'，
   *  放映也真的跳过它），写不进去——读与写是两件事，一句话含糊过去就是把一件已有的能力说成没有。 */
  function officeCtlBuildShow() {
    return [
      fmFmtGroup([
        fmFmtButton({ key: 'of-show-start', label: '从头开始',
          title: '放映全部上台的张（文件里写了放映时跳过的那几张不放），从第一张起；' +
            '左右键与空格翻页，Esc 退出放映',
          onclick: function () { officeShowStart(false); } }),
        fmFmtButton({ key: 'of-show-current', label: '从当前开始',
          title: '从状态栏「第几张」那一档开始放映（当前那一张被写了跳过时，从它之后第一张上台的起）',
          onclick: function () { officeShowStart(true); } }),
      ], '开始放映'),
      fmFmtGroup([
        officeCtlHint('放映设置（循环放映、旁白计时）与隐藏幻灯片这一件都写不进文件：pptx 那条落盘通道只改段落的文字。' +
          '被写了跳过的张读得到，上面那两枚放映也照它跳过。'),
      ], '本版做不到'),
    ];
  }
