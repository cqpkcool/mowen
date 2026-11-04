  // ═══════════════════════════════════════════════════════════════
  // 15i-office-pptx-style.js — 办公窗 PPT'开始'那一页的真控件（字体 / 段落 两组）
  //
  // 这一片补的是 Impress 那一页功能区的**中间两组**（对照 roe-desktop 的
  // ImpressRibbonHome.slint：字体组是 字体名框／字号框／增大缩小／B／I／U／删除线／颜色，
  // 段落组是 项目符号／对齐四枚／行距）。组名与钮的次序都抄它。
  // 以前 pptx 的'开始'只给一条**只读回显行**（15d 的 officeShapeGroups）：那一排说的是
  // '文件里写着什么'，而'能改什么'要换到'插入'那一页那枚'改这段文字'——它只换文字，
  // 字号、粗体、对齐、行距、段前后、项目符号一个都改不了。引擎接通之后（slideproc 的
  // ApplyParagraphStyles + handler 的 deck 那一路）回显行那句就成了半句真话：读得到的那一族，
  // 页面上按不动。
  //
  // 只画两组而不是七组：参考项目那一页还有 剪贴板 / 新建 / 插入 / 幻灯片 / 视图 五组
  // （粘贴与格式刷、新建幻灯片与版式与重置、图片形状文本框、幻灯片大小与编号与隐藏、母版），
  // 而 deck 这一条通道只认得这十三枚字段（一份清单住在 handler 的 deckStyleFields，
  // 围栏 ⑲ 现问它）。画一枚发不出字段的钮就是假旋钮（用户裁定的那条纪律），
  // 所以那五组在这一页换成一行灰字点名本版做不到什么，由 officeCtlHint 画——
  // 它没有边框、没有 cursor，按下去不动。
  //
  // 五条口径：
  //   ① 每一枚控件的值**在建行当场烘焙**：这一排每次点段、每次落盘之后都整排重画
  //      （落盘 → 重排 → 15d 的 officeDeckRecover → officeEchoSet → 15b 的 officeTabApply
  //      → 这里重造），读的是那一段自己的 inline 声明，绝不读 getComputedStyle（口径在 15b ①）。
  //      所以没有第二趟回填，也就不要求 #ofTabCtl 已经在 DOM 里。
  //   ② 主语是**点着那一段**，不是'这枚形状的第一段'：一枚文本框里几段各自可以有号与色，
  //      读第一段而说'这是这一枚的字号'就是把一格的话安在整枚上（同一口径见 15d 那段注释）。
  //   ③ 字号／字族／粗斜／下划／删除线／字色这六枚落在段里**每一枚 run 的 a:rPr** 上，
  //      对齐／行距／段前／段后／符号／缩进这六枚落在这一段的 a:pPr 上。页面上不分开说这两层——
  //      分开的代价是每一枚钮都要多答一次'改哪几个 run'，而 PowerPoint 自己那一页也不问。
  //   ④ 取值词与引擎同一套币种，且**只在这一片出现一遍**：对齐发的是 CSS 那一支的五个词
  //      （left／center／right／justify／space-between，引擎的 deckAlign 与之严格互逆），
  //      下划线发 single／double／空，取消一律发空串而不是'没给'。
  //      唯一读不回的是下划线那一档的形状：读侧只写 text-decoration: underline，单双折成同一串
  //      （见 html.go 那一枚 r.under 是 bool），所以那一枚给的是**下拉**而不是开关——
  //      开关的按下态必须能读出档位，读不出就把'当前是双'画成'当前是单'，那是句假话。
  //   ⑤ 一次点一枚字段，不发整件衣服：后端按'键在场才改'并样式（那句'在场 ≠ 非空'），
  //      所以点加粗不会顺手抹掉字号、行距或项目符号。
  // ═══════════════════════════════════════════════════════════════

  /** 这一页此刻有没有主语：点着的那一段，且后端当场答过'这一份有样式写侧'。
   *  回 null 时 builder 交空数组，officeTabCtlPaint 就回假，15b 那一格退回只读回显行
   *  或那一句话——绝不留一条亮着的空行（空灰带与假旋钮是同一类东西）。
   *  canStyle 只问版式响应里那一枚（与 15h 同一条纪律）：前端再按扩展名判一遍就是第二把尺子，
   *  分叉的形状是'这一排按得动，发出去回一句样式写侧只认 .pptx'。
   *  节点每次现查而不是记住：纸面每次重画都 innerHTML 清空，15d 记住的是**锚点串**而不是节点。 */
  function officeDeckStyleTarget() {
    var st = OfficeView.state;
    if (!st || !st.canStyle) return null;
    var sel = officeDeckTarget();
    if (!sel || !sel.anchor) return null;
    var paper = $('#ofPaper');
    if (!paper) return null;
    var p = paper.querySelector('p[data-anchor=' + officeAttrSel(sel.anchor) + ']');
    if (!p) return null;
    var sh = p.closest ? p.closest('.ws-sh[data-shape]') : null;
    return { p: p, sh: sh, anchor: sel.anchor };
  }

  /** 发一次段落样式改动。**deck / anchor / style 三枚键名只在这一处出现**（与 officeStyleSend
   *  同一条纪律：抄第二处的那天就是它与后端分叉的那天，而分叉不报错——请求照发，
   *  后端回一句'deck s:1.p:2 的 style 里一个字段都没给'）。
   *  锚点用的是 15d 记住的那一串（s:张号.p:段号，两侧都 1 基），与'插入'那一页那枚'改这段文字'
   *  指的是同一段——两路共用同一套号，分叉的症状是改字改到 A 段而改样式改到 B 段。 */
  function officeDeckStyleSend(anchor, style, what) {
    if (!anchor) { toast('先在画布上点一段文字——这一页改的是点着的那一段', 'warn'); return; }
    fmFmtSend({ deck: [{ anchor: anchor, style: style }] }, what);
  }

  /** 这一段**实际按什么渲染**的某一项：先看第一段 run，再退到那一段自己。
   *  退到段是必要的而不是省事：读侧给 <p> 也发了字号（那一段里可能有没写 sz 的 run，
   *  项目符号那一枚更是永远不写，见 html.go 的 parasHTML 那三句），而字族与字色只在 run 上发。
   *  回空串＝文件里确实没说这一项，由调用方按各自的缺席形状决定说什么。 */
  function officeDeckStyleRead(p, prop) {
    var run = p.querySelector('span:not(.ws-bu)');
    var v = officeInline(run, prop);
    return v || officeInline(p, prop);
  }

  /** 那一串 CSS 长度里的磅数（'18pt' → 18）。回 0＝这一项现在没写、或写的不是磅那一支
   *  （em／% 都读不出来，由调用方按各自那一档决定怎么说）。 */
  function officeDeckPt(css) {
    var m = /^(-?[0-9.]+)pt$/.exec(String(css || '').trim());
    if (!m) return 0;
    var n = parseFloat(m[1]);
    return isFinite(n) ? n : 0;
  }

  /** 行距那一枚：只有**百分比**那一支读得回来（读侧把 a:lnSpc/a:spcPct 发成 150%），
   *  文件里写绝对行距（spcPts）时读侧发的是磅／em 那一串，与这一枚不是一种币种。
   *  回空串而不是回那个磅数：把 18 塞进'行距（百分比）'那一格，屏幕就在说一件文件没写的事。
   *  那一档在钮的提示里点名，并且说清按下去会发生什么（引擎会删掉 spcPts 那一条）。 */
  function officeDeckLinePct(p) {
    var v = String(officeInline(p, 'line-height') || '').trim();
    var m = /^([0-9.]+)%$/.exec(v);
    return m ? m[1] : '';
  }

  /** 段前／段后那一枚的读数：只认磅那一支。文件里那一档写成百分比时读侧发的是 em
   *  （按这一段自己的字号算，见 html.go 的 spacingCSS 那三句），折成磅要拿字号来乘，
   *  而乘出来的那个数不在文件里——所以这里回空，由提示说清'这一档现在是按字号的百分比写着'。 */
  function officeDeckSpace(p, prop) {
    var v = String(officeInline(p, prop) || '').trim();
    if (!v) return '';
    if (/em$/.test(v)) return '';
    var n = officeDeckPt(v);
    return n ? String(n) : '';
  }

  /** 左缩进那一枚的读数（磅）：读侧把 marL（EMU）转成磅后发成 padding-left（html.go:349）。
   *  回 0＝这一项没写或读不出——文件里没写 marL 时跟着层级定义走，页面无法读到继承值。 */
  function officeDeckIndent(p) {
    return officeDeckPt(officeInline(p, 'padding-left'));
  }

  /** 字体那一组：字体名 / 字号 / 增大缩小 / B／I／U／S / 字色。
   *  次序与 Impress 那一页一致（字号框右边是那两枚增大缩小，第二行是那排字母与颜色）。 */
  function officeDeckFontGroup(t) {
    var fam = officeDeckStyleRead(t.p, 'font-family');
    var sizeTxt = officeDeckStyleRead(t.p, 'font-size');
    var sizeN = officeDeckPt(sizeTxt);
    // 读回来的字号是**渲染**那一档：文本框开着自动缩小（normAutofit）时读侧把缩放系数
    // 乘进了 CSS 的字号（html.go 的 boxFontScale），所以这一格的话只能说'现在按多少磅画'。
    // 发回去的是文件里那一枚 sz——两者在有缩放的框里必然不等，而这一点必须写在提示里，
    // 不然用户会把'我点了 24 怎么变成 21.6'当成 bug。
    var bold = officeInline(t.p.querySelector('span:not(.ws-bu)'), 'font-weight') === '700';
    var italic = officeInline(t.p.querySelector('span:not(.ws-bu)'), 'font-style') === 'italic';
    var dec = officeInline(t.p.querySelector('span:not(.ws-bu)'), 'text-decoration') || '';
    var under = dec.indexOf('underline') >= 0;
    var strike = dec.indexOf('line-through') >= 0;
    var kids = [
      officeCtlInput({
        label: '字体', cls: 'of-st-family', value: fam,
        title: '这一段现在按什么字体渲染（文件里没写就是跟着主题与母版）。改完回车写入。' +
          '写的是 a:latin 与 a:ea 两枚字族名，中文与西文一起跟着变',
        parse: function (raw) { return raw || null; },
        send: function (out) { officeDeckStyleSend(t.anchor, { family: out }, '字体 ' + out); },
      }),
      officeCtlInput({
        label: '字号', value: sizeN ? String(sizeN) : '',
        title: '这一段现在的字号（单位磅' + (sizeN ? '，当前 ' + sizeN : '') + '）。' +
          '改完回车写入。注意：开着自动缩小的文本框里，画出来的磅数是文件里那一枚乘过缩放系数的，' +
          '这一格显示的是**画出来的那一个**，写回去的就是它',
        parse: function (raw) {
          var n = parseFloat(raw);
          if (!isFinite(n) || n <= 0 || n > 409) {
            toast('字号要的是 1 到 409 之间那个数（收到 ' + raw + '）', 'warn');
            return null;
          }
          return n;
        },
        send: function (out, raw) { officeDeckStyleSend(t.anchor, { size_pt: out }, '字号 ' + raw); },
      }),
    ];
    // 那两枚增减只在量得到当前字号时长：没有读数就无从增减，画出来按下去必然发一枚
    // 引擎会拒的空补丁（宁可少两枚钮，也不少一枚按不动的）。步长 2 磅抄的是 Impress 那一页
    // 那两枚（它的 text-style("size:+2")）。
    if (sizeN > 0) {
      kids.push(officeCtlToggle({
        key: 'of-ds-grow', svg: FMT_ICONS.up, on: false,
        title: '字号加 2 磅（当前 ' + sizeN + '）',
        onclick: function () { officeDeckStyleSend(t.anchor, { size_pt: sizeN + 2 }, '字号 ' + (sizeN + 2)); },
      }));
      kids.push(officeCtlToggle({
        key: 'of-ds-shrink', svg: FMT_ICONS.down, on: false,
        title: '字号减 2 磅（当前 ' + sizeN + '，最小 1）',
        onclick: function () {
          var to = sizeN > 3 ? sizeN - 2 : 1;
          officeDeckStyleSend(t.anchor, { size_pt: to }, '字号 ' + to);
        },
      }));
    }
    kids.push(officeCtlToggle({
      key: 'of-ds-bold', label: 'B', on: bold,
      title: bold ? '关掉这一段的加粗（发 bold=false：落 b="0"，明写不粗，而不是删掉属性把决定权交回母版——' +
        '标题占位符常被母版定成粗体）' : '给这一段写加粗',
      onclick: function () { officeDeckStyleSend(t.anchor, { bold: !bold }, bold ? '取消加粗' : '加粗'); },
    }));
    kids.push(officeCtlToggle({
      key: 'of-ds-italic', label: 'I', on: italic,
      title: italic ? '关掉这一段的倾斜（落 i="0"）' : '给这一段写倾斜',
      onclick: function () { officeDeckStyleSend(t.anchor, { italic: !italic }, italic ? '取消倾斜' : '倾斜'); },
    }));
    // 下划线是一枚下拉而不是开关，理由在文件头口径④：读侧把单双折成同一串 underline，
    // 开关的按下态读不出档位。占位那一行说的是当前读数，三项分别是 single／double／空。
    kids.push(fmFmtSelect({
      cls: 'of-ds-under',
      title: '下划线：单线／双线／取消（取消落 u="none"，是明写没有而不是删属性）。' +
        '当前这一段' + (under ? '有下划线，但读不出是单线还是双线——文件里那两个档在预览的 CSS 里折成同一串'
          : '没有下划线'),
      placeholder: under ? '下划线：有' : '下划线',
      items: [
        { value: 'single', label: '单下划线' },
        { value: 'double', label: '双下划线' },
        { value: '', label: '取消下划线' },
      ],
      pick: function (it) {
        officeDeckStyleSend(t.anchor, { underline: it.value },
          it.value ? (it.label) : '取消下划线');
      },
    }));
    kids.push(officeCtlToggle({
      key: 'of-ds-strike', label: 'S', on: strike,
      title: strike ? '关掉这一段的删除线（落 strike="noStrike"）' : '给这一段写删除线',
      onclick: function () { officeDeckStyleSend(t.anchor, { strike: !strike }, strike ? '取消删除线' : '删除线'); },
    }));
    var run = t.p.querySelector('span:not(.ws-bu)');
    kids.push(officeCtlColor({
      label: '字色', cancelKey: 'of-ds-color-off', cancelLabel: '主题',
      // 必须过一遍 officeStyleHex：CSSOM 把颜色序列化成 rgb(...)，原生色块只认 #rrggbb，
      // 直接递过去会被静默丢掉、色块停在黑色——那一格就在替文件调一种颜色。
      value: officeStyleHex(officeInline(run, 'color')), blank: '#000000',
      title: '这一段现在的字色。没写颜色时这枚色块显示的是黑，它说的是' +
        '「这一枚 run 没写死颜色，跟着主题走」这一件事——要退回去就按右边那枚「主题」',
      cancelTitle: '撤掉这一枚 run 写死的颜色（发空串＝删掉那一条 solidFill，交回主题与母版）',
      send: function (c) { officeDeckStyleSend(t.anchor, { color: c }, c ? '字色 ' + c : '字色交回主题'); },
    }));
    return fmFmtGroup(kids, '字体');
  }

  /** 段落那一组：项目符号 / 增减缩进 / 对齐五枚 / 行距 / 段前 / 段后。
   *  对齐是**开关**而不是单选：点着已经居中的那一枚再点一次取消它（发空串＝删掉 algn 属性，
   *  交回继承链）——这一族里只有那一条出口能把'跟着母版走'设回去。
   *  五枚而不是四枚：space-between 是 DrawingML 的 dist（分散对齐），PowerPoint 那一页真有三枚
   *  加一枚两端，而读侧确实会发它（officePAlign 那张表的五档全在）。 */
  function officeDeckParaGroup(t) {
    var p = t.p;
    var h = officeInline(p, 'text-align');
    var has = !!p.querySelector('.ws-bu');
    var line = officeDeckLinePct(p);
    var ind = officeDeckIndent(p);
    function alignBtn(word, label, title) {
      var on = h === word;
      return officeCtlToggle({
        key: 'of-ds-al-' + word, label: label, on: on,
        title: on ? title + '：这一段已经写着这一档，再点一次取消它（发空串＝删掉 algn，交回母版）' : title,
        onclick: function () {
          officeDeckStyleSend(t.anchor, { align: on ? '' : word }, (on ? '取消' : '') + label);
        },
      });
    }
    return fmFmtGroup([
      officeCtlToggle({
        key: 'of-ds-bullet', label: '•', on: has,
        title: has ? '去掉这一段的项目符号（落 a:buNone：明说不要符号，而不是删掉符号元素让层级属性接着画）'
          : '给这一段加圆点符号（落 a:buFont+a:buChar，两者配着写：只给 char 会吃到各版本不一的缺省符号字体）。' +
            '注意：这一段现在写着的是自动编号也算「有符号」，按下去会把它换成圆点',
        onclick: function () { officeDeckStyleSend(t.anchor, { bullet: !has }, has ? '取消符号' : '项目符号'); },
      }),
      officeCtlToggle({
        key: 'of-ds-indent-dec', svg: FMT_ICONS.out, on: false,
        title: ind > 0
          ? '减少左缩进 18 磅（当前 ' + ind + ' 磅，点后将变为 ' + Math.max(0, ind - 18) + '）。落 marL（EMU）'
          : '减少左缩进（当前 0 磅，已顶格，再点无效）。落 marL（EMU）',
        onclick: function () {
          if (ind <= 0) return;
          var to = Math.max(0, ind - 18);
          officeDeckStyleSend(t.anchor, { indent: to }, '缩进 ' + to + ' 磅');
        },
      }),
      officeCtlToggle({
        key: 'of-ds-indent-inc', svg: FMT_ICONS.in, on: false,
        title: '增加左缩进 18 磅（当前 ' + (ind || '未写') + '，点后将变为 ' + (ind + 18) + '）。落 marL（EMU）',
        onclick: function () {
          var to = ind + 18;
          officeDeckStyleSend(t.anchor, { indent: to }, '缩进 ' + to + ' 磅');
        },
      }),
      alignBtn('left', '左', '靠左（落 algn="l"）'),
      alignBtn('center', '中', '居中（落 algn="ctr"）'),
      alignBtn('right', '右', '靠右（落 algn="r"）'),
      alignBtn('justify', '两端', '两端对齐（落 algn="just"）'),
      alignBtn('space-between', '分散', '分散对齐（落 algn="dist"）：最后一行也撑满整行宽'),
      officeCtlInput({
        label: '行距%', value: line,
        title: '行距的百分数（120 就是 120%，落 a:lnSpc/a:spcPct，取值 10 到 1000）。' +
          (line ? '这一段现在写的就是百分比那一档'
            : '这一段现在的行距**不是**百分比（文件里写的是绝对行距，或者根本没写），所以这一格是空的；' +
              '按下去会新写一条百分比行距，并把文件里那条绝对行距删掉——两枚同写时 PowerPoint 只认头一枚'),
        parse: function (raw) {
          var n = parseFloat(raw);
          if (!isFinite(n) || n < 10 || n > 1000) {
            toast('行距要的是 10 到 1000 之间那个百分数（收到 ' + raw + '）', 'warn');
            return null;
          }
          return n;
        },
        send: function (out, raw) { officeDeckStyleSend(t.anchor, { line_pct: out }, '行距 ' + raw + '%'); },
      }),
      officeCtlInput({
        label: '段前', value: officeDeckSpace(p, 'margin-top'),
        title: '段前距（单位磅，0 到 1000，落 a:spcBef/a:spcPts）。' +
          '0 是**明写不留空隙**而不是「没给」，所以清空这一格发不出去；' +
          (officeDeckSpace(p, 'margin-top') ? '' : '这一段现在若写着百分比那档（读回来是 em），' +
            '按下去会把它换成磅那一条'),
        parse: function (raw) {
          var n = parseFloat(raw);
          if (!isFinite(n) || n < 0 || n > 1000) {
            toast('段前距要的是 0 到 1000 之间那个磅数（收到 ' + raw + '）', 'warn');
            return null;
          }
          return n;
        },
        send: function (out, raw) { officeDeckStyleSend(t.anchor, { space_before: out }, '段前 ' + raw + ' 磅'); },
      }),
      officeCtlInput({
        label: '段后', value: officeDeckSpace(p, 'margin-bottom'),
        title: '段后距（单位磅，0 到 1000，落 a:spcAft/a:spcPts）。契约与段前那一枚完全一样：' +
          '0 是明写没有，百分比那一档按下去会被换成磅那一条',
        parse: function (raw) {
          var n = parseFloat(raw);
          if (!isFinite(n) || n < 0 || n > 1000) {
            toast('段后距要的是 0 到 1000 之间那个磅数（收到 ' + raw + '）', 'warn');
            return null;
          }
          return n;
        },
        send: function (out, raw) { officeDeckStyleSend(t.anchor, { space_after: out }, '段后 ' + raw + ' 磅'); },
      }),
      // 只读的一格：这一段的落点。发出去的锚点就是它，把它摆在段落组里而不是让用户去猜
      // （同一枚锚点也是'插入'那一页那枚'改这段文字'的落点，两路指的是同一段）。
      officeEchoItem(['锚点', t.anchor]),
    ], '段落');
  }

  /** 形状本体那一组**只读**读数（序号／名字／宽高／底色／描边）。
   *  为什么在控件行里还要挂它：of-home-ctl 与 of-echo-on 互斥（15b 那句），一排真控件长起来
   *  就把整条回显行顶掉了；而那七项在这一版**没有写侧**，不补进来的话接通样式写侧反而让
   *  页面上读得到的数变少。画的是 15b 那一族读数节点（没有边框、没有 cursor，按下去不动），
   *  不是第二枚假旋钮。 */
  function officeDeckShapeEchoGroup(sh) {
    if (!sh) return null;
    var g = officeShapeGeomGroup(sh);
    var kids = (g.rows || []).map(function (r) { return officeEchoItem(r); });
    return fmFmtGroup(kids, g.name);
  }

  /** PPT'开始'那一页的控件行（登记在 15e 那张 OFFICE_TAB_CTL_BUILDERS 上，键 'pptx:开始'）。
   *  交空数组＝这一页此刻没有主语（还没点着一段，或这一份没有样式写侧）；
   *  officeTabCtlPaint 据此回假，15b 那一格就退回只读回显行（有读数时）或那一句话（没有时）。 */
  function officeCtlBuildPptxStart() {
    var t = officeDeckStyleTarget();
    if (!t) return [];
    var out = [officeDeckFontGroup(t), officeDeckParaGroup(t)];
    var geom = officeDeckShapeEchoGroup(t.sh);
    if (geom) out.push(geom);
    out.push(fmFmtGroup([
      officeCtlHint('这一页其余那五组本版做不到：粘贴／剪切／复制／格式刷（剪贴板那一组）、' +
        '新建幻灯片／版式／重置／节（新建那一组）、图片／形状／文本框（插入那一组）、' +
        '幻灯片大小／编号／隐藏（幻灯片那一组）、幻灯片母版（视图那一组）——' +
        'slideproc 的段落样式写侧只认得上面那两组那十三枚字段，' +
        '而形状本身、页与母版那一族要靠重写整张幻灯片，这一版没有那条通道。能改的都在上面两组里。'),
    ], '本版做不到'));
    return out;
  }
