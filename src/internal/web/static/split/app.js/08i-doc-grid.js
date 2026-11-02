  // ==================================================== 版式那格的 xlsx 渲染器（sheetproc 发的那棵 .ws-doc）
  //
  // 为什么单独一片：docx 那一路（08e）的活是「把纸复排成页」——要等字体、量行高、克隆纸框；
  // 这一路一件都没有。表格的行列宽、格高、底色、边框、合并、冻结全部是后端按 xlsx 读数写下的
  // inline style，浏览器一次布局就到位，前端只补两件事：
  //   ① 左边那一列的工作表名单（复用 08g 那一族的壳与滚动跟随，不另开一族 CSS），
  //   ② 底部状态栏那两个读数（第几张表 / 共几张表、共几格）。
  // 分开住还有一个硬理由：08e 已经贴着千行围栏，把这三样挤进去就得从翻页那一段里切。
  //
  // 三条口径：
  //   ① **一次把全部表画上纸**，不做标签切换、也不做虚拟滚动。这是拍过的形状：
  //      切表要藏节点，而「藏」在预览里就等于「这一张不存在」；闸（3000 行 × 80 列）撞了由
  //      后端在 warnings 里点名，从第几行/列起没画是文件里读出来的事实，不是这一层猜的。
  //   ② 名单以**后端随响应发下的 sheets 清单**为准，纸面只用来找每一张对应的 DOM 节点。
  //      那份清单里包含读失败、因而没画上纸的那几张——少一行就成了「这份工作簿只有 3 张表」
  //      那样的假读数，而「少一条」比「多一条没画的」难查得多。
  //   ③ 配对按 data-sheet（表名）而不是按次序数：读失败的那张不产出节点，按次序配就会把它后面
  //      每一张都配到前一身上去，症状是「点 Sheet3 跳到 Sheet2」。
  //      同名（只有坏文件才有）按先后各配一张，配不上的那行就不动（见 fmNavGoto 那条判据）。

  /** 画一份工作簿：外壳（警告条＋缩放层）已经由 08e 备好，这里只把名单与读数接上。
   *  返回 Promise 与 docx 那一路同形（这一路当场就定，不等浏览器排版）。 */
  function fillDocGrid(pane, pages, d) {
    var list = (d && d.sheets) || [];
    // 空名单也要走这一条：那时 08g 会画 nav.empty 那一句（「每一份都读失败了」），
    // 而不是留一块谁都不认领的空面板。
    if (typeof fmNavSetList === 'function') fmNavSetList(fmGridItems(list, pages), list.length);
    fmGridCount(d);
    return Promise.resolve();
  }

  /** 一行＝一张表。anchor 用清单下标（这份清单在一次响应里不会重排），level 恒 0：表没有层级。
   *  取单位根节点用的是导航那把尺子（fmNavUnitSel，即 08e 表里的 sel），这里不抄类名。 */
  function fmGridItems(list, pages) {
    var secs = pages.querySelectorAll(fmNavUnitSel());
    var taken = [];
    var out = [];
    for (var i = 0; i < list.length; i++) {
      var s = list[i];
      var el = fmGridMatch(secs, taken, s.name);
      out.push({ anchor: 'sh' + i, level: 0, text: fmGridLabel(s, el), el: el });
    }
    return out;
  }

  /** 按表名找那张的 DOM 节点，找到就把它记进 taken（第二次问同一个名字时跳过它）。
   *  名字比的是后端写下的 data-sheet 原值——那份字节由 escapeHTMLAttr 过，浏览器读回来正是原文。
   *  配不上回 null：那一行照样列着，只是点不动（文字里已经写明'没画上纸'）。 */
  function fmGridMatch(secs, taken, name) {
    for (var i = 0; i < secs.length; i++) {
      if (taken[i]) continue;
      if (fmGridSheetName(secs[i]) === String(name == null ? '' : name)) {
        taken[i] = true;
        return secs[i];
      }
    }
    return null;
  }

  /** 那张表在文件里的名字——整份语料里读 'data-sheet' 的**唯一**一处。
   *  为什么收成一句：这张属性是配对那一处与产出侧之间的那把钥匙，别处（15c 的公式栏要按
   *  '表名!坐标'拼锚点）再抄一遍字面名就有了第二个出处——改名时两处都不报错，
   *  症状只是配对全落空、公式栏永远找不到那一格。static_doc_preview_fence_test.go 数这一句。
   *  传进来的是那张 section 本身；回空串＝节点不在（调用方自己决定怎么兜）。 */
  function fmGridSheetName(sec) {
    return sec && sec.getAttribute ? (sec.getAttribute('data-sheet') || '') : '';
  }

  /** 那一行的文字：文件给的名字＋三条事实（被隐藏／没画全／没画上纸）。
   *  '没画全'只说这四个字，具体从第几行、哪一列起没画由上方的版式提示点名——
   *  那一处有列字母（Excel 的 A/B/…/AA），这一层再算一遍就有了第二把尺子。 */
  function fmGridLabel(s, el) {
    var t = (s.name || '（没有名字）') + (s.hidden ? '（文件里被隐藏）' : '');
    if (s.truncated) t += '（没画全）';
    if (!el) t += '（版式读不出）';
    return t;
  }

  /** 状态栏右那一格：这份工作簿里画上纸的格子数（后端数的，见 sheetproc 的 Cells）。
   *  这里**不数行数**：Excel 的行是稀疏的，而隐藏行按预览的形状被跳过了，
   *  按纸面上的 <tr> 数出来的那个数与文件里的「用了多少行」不是一回事。 */
  function fmGridCount(d) {
    var box = dsEl('words');
    if (!box) return;
    box.textContent = ((d && d.cells) || 0) + ' 格';
  }
