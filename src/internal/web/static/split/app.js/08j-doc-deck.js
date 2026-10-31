  // ==================================================== 版式那格的 pptx 渲染器（slideproc 发的那棵 .ws-deck）
  //
  // 为什么单独一片：与 08i 同一个理由——这一路也没有排页的活。每一张幻灯片的画布尺寸、
  // 每一枚形状的 left/top/width/height、底色描边字号行距，全是后端按文件里的 EMU 换算成磅之后
  // 写下的 inline style（绝对定位就是 DrawingML 自己的版面语义，折成流式布局等于替 PowerPoint 猜版面）。
  // 前端只补两件事：
  //   ① 左边那一列的张名单（复用 08g 那一族的壳与滚动跟随，不另开一族 CSS），
  //   ② 底部状态栏那两个读数（第几张 / 共几张、共几枚形状）。
  //
  // 三条口径：
  //   ① 名单以**后端随响应发下的 slides 清单**为准，按放映序排。那份清单里既有读失败的那几张，
  //      也有撞了「一次画全的闸」而整张没画的——把它们摘掉，「共 M 张」就少成假读数。
  //   ② 配对按 data-slide（放映序里的那个编号）而不是按次序数：两种「没画上纸」都会在序列里
  //      留下洞，按次序配就会把洞后面每一张都配到前一张身上，症状是「点第 7 张跳到第 5 张」。
  //   ③ 编号取文件的数（s.no），不取清单下标：下标是「这份清单里的第几行」，而用户看到的
  //      「第 N 张」必须是放映序里的第 N 张——状态栏那一句同样按 data-slide 报（见 08g 的 fmNavNo），
  //      两处用同一把尺子才会在同一屏上不打脸。

  /** 画一份演示文稿：外壳（警告条＋缩放层）已由 08e 备好，这里只把名单与读数接上。
   *  返回 Promise 与另两路同形（张的位置是文件里写的数，当场就定，不等浏览器排版）。 */
  function fillDocDeck(pane, pages, d) {
    var list = (d && d.slides) || [];
    // 空清单也走这一条：那时 08g 画 nav.empty 那一句（「一份都画不出」），而不是留一块没人认领的空面板。
    if (typeof fmNavSetList === 'function') fmNavSetList(fmDeckItems(list, pages), list.length);
    fmDeckCount(d);
    return Promise.resolve();
  }

  /** 一行＝一张。anchor 用清单下标（一次响应里不会重排），level 恒 0：张没有层级。
   *  取单位根节点用的是导航那把尺子（fmNavUnitSel，即 08e 表里的 sel），这里不抄类名。 */
  function fmDeckItems(list, pages) {
    var secs = pages.querySelectorAll(fmNavUnitSel());
    var taken = [];
    var out = [];
    for (var i = 0; i < list.length; i++) {
      var s = list[i];
      var el = fmDeckMatch(secs, taken, s.no);
      out.push({ anchor: 'sp' + i, level: 0, text: fmDeckLabel(s, el), el: el });
    }
    return out;
  }

  /** 按放映序号找那张的 DOM 节点，找到就记进 taken（再问同一个序号时跳过它）。
   *  序号比的是后端写下的 data-slide 原值。配不上回 null：那一行照样列着，只是点不动，
   *  而文字里已经写明它为什么没画上纸。 */
  function fmDeckMatch(secs, taken, no) {
    var want = String(no == null ? '' : no);
    for (var i = 0; i < secs.length; i++) {
      if (taken[i]) continue;
      if (secs[i].getAttribute('data-slide') === want) {
        taken[i] = true;
        return secs[i];
      }
    }
    return null;
  }

  /** 那一行的文字：放映序号＋标题（只在文件真写了标题时才带）＋三条事实。
   *  「没画全」与「整张没画」分开说：前者是这一张的形状过了闸（画了一半），
   *  后者是这一张排在「一次画全的闸」之外（一张都没有）。两者在后端都叫 truncated，
   *  而纸面上有没有那节 DOM 正好把它们分开——合并成一句就把两种不同的损失说成同一种。
   *  从第几枚形状起没画、闸是多少，由上方的版式提示点名，这里不再数一遍。 */
  function fmDeckLabel(s, el) {
    var head = '第 ' + s.no + ' 张';
    if (s.named && s.title) head = s.no + '. ' + s.title;
    var t = head + (s.hidden ? '（放映时跳过）' : '');
    if (s.truncated) t += el ? '（形状没画全）' : '（超出画全的闸）';
    if (!el && !s.truncated) t += '（版式读不出）';
    return t;
  }

  /** 状态栏右那一格：这份文稿里画上纸的形状数（后端数的，见 Viewed.Shapes——装饰不计，
   *  它们每页重复一份，按纸面节点数会把每页的母版都算一遍）。 */
  function fmDeckCount(d) {
    var box = $('#fmDocWords');
    if (!box) return;
    box.textContent = ((d && d.shapes) || 0) + ' 个形状';
  }
