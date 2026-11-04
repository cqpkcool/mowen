  // ═══════════════════════════════════════════════════════════════
  // 15h-office-xlsx-style.js — 办公窗 Excel'开始'那一页的真控件（字体 / 对齐方式 / 数字格式 / 边框 四组）
  //
  // 这一片补的是 Calc 那一页功能区的**上面四组**（对照 roe-desktop 的 CalcRibbonHome.slint：
  // 组名与钮的次序都抄它——字体名框、字号框、增大/缩小、B／I／U、两枚颜色；第二组是
  // 竖三枚 + 横三枚对齐加换行；第三组是数字格式四枚（常规/千分位/货币/百分比）再加参考项目
  // 那两枚「增加／减少小数位」；第四组是边框那六枚——四边各一枚开关加所有框/无边框两枚命令）。
  // 以前 xlsx 的'开始'只给一条**只读回显行**（15b 那一族），
  // 页面说的是'文件里写着什么'，而要说'能改什么'就得换到别处——写侧接通之后那句
  // '要改这一格：在公式栏里改'就成了半句真话：公式栏只改**值**，改不了那一格的样式。
  //
  // 只画四组而不是七组：参考项目那页还有 剪贴板 / 样式 / 单元格 / 编辑 四组
  // （粘贴、条件格式、插入删除行列、自动求和与排序），而 sheetproc 的样式写侧
  // 只认得这十五枚字段（一份清单住在 handler 的 cellStyleFields，围栏 ⑱ 现问它）。
  // 画一枚按下去发不出字段的钮就是假旋钮（用户裁定的那条纪律），所以那四组在这一页换成
  // 一行灰字点名本版做不到什么，由 officeCtlHint 画——它没有边框、没有 cursor，按下去不动。
  //
  // 四条口径：
  //   ① 每一枚控件的值**在建行当场烘焙**：这一排每次点格、每次落盘之后都整排重画，
  //      读的是那枚新 <td> 自己的 inline 声明（不是 getComputedStyle，见 15b 口径①），
  //      所以没有第二趟回填，也就不需要 #ofTabCtl 那个容器已经在 DOM 里。
  //      docx 那两排要回填是因为清单比工具栏晚到（段落样式）与按节读数（officeCtlEchoValues），
  //      这里两样都没有：主语是点着的那一格，它在。
  //   ⑤ 三枚控件工厂（开关钮 / 带标签输入框 / 颜色那一对）住在 15b：pptx 那一排（15i）用的是
  //      同一份形状，留在这一片就会让 15i 去调名字写着 xlsx 的工厂。
  //      这一片只剩 xlsx 特有的两样读法：格子里没写就退到网格那一层（口径②）、
  //      以及 CSS 的 middle → 引擎的 center 那一次换算（口径③）。
  //   ② 格子里没写的那一项退到**网格那一层**再答（sheetproc 把工作簿默认的字体／字号／字色
  //      只写在 <table class="ws-tbl"> 上一次，见 html.go 那三句发射条件）。
  //      回空串＝文件里确实没有这一项，由调用方按各自的缺席形状决定说什么：
  //      对齐说'常规'、底色说'无填充'、开关说'否'——绝不统一答一个词，也绝不替文件编一种颜色。
  //   ③ 键名与取值词**只在这一片出现一遍**，且与引擎同一套币种：水平/垂直发 CSS 那一支
  //      （left／center／right／top／bottom），下划线发 single／double／空，取消发空串。
  //      唯一的名字对不上是 CSS 里没有 vertical 的 middle：读回来是 middle，发出去是 center，
  //      那一条换算只写在 officeXlsxVAlignWord 一处。
  //   ④ 一次点一枚字段，不发整件衣服：引擎按'键在场才改'并样式（handler 那句'在场 ≠ 非空'），
  //      所以点加粗不会顺手把字号、边框、数字格式抹掉——那正是这一路用读—改—存而不是
  //      整套盖一个新的原因。
  //   ⑥ 增减小数位那两枚**只有一个读数来源**：格子上那两条 attribute（`data-nf-plus`／`data-nf-minus`），
  //      串是 sheetproc 现算的成品码。这一片里不许出现任何格式码算术（数 0 的个数、拼小数位那一类）——
  //      第二把尺子的分叉形状是「页面上多出来的位数与落盘后读回来的那一串不符」，而它只在文件里发生。
  //      两边的名字由围栏 ㉒ 两头各现读一次比对（Go 发射的那两个名 ↔ 这一片读的那两个名，
  //      且每一枚读到的串必须原样发进 num_fmt）——那一条住在 static_office_xlsx_numfmt_fence_test.go，
  //      加进 ⑱ 那一份会把那个文件顶过全仓 1,000 行的体量闸。
  // ═══════════════════════════════════════════════════════════════

  /** 这一页此刻有没有主语：点着的那一格，且后端当场答过'这一份有样式写侧'。
   *  回 null 时 builder 交空数组，officeTabCtlPaint 就回假，15b 那一格退回只读回显行或那句话
   *  ——绝不留一条亮着的空行（空灰带与假旋钮是同一类东西）。
   *  canStyle 只问版式响应里那一枚（与 canPatch 同一条纪律）：前端按扩展名再判一遍就是第二把尺子，
   *  分叉的形状是'这一排按得动，发出去回一句这一层没有写回 BIFF 的机器'。 */
  function officeXlsxStyleCell() {
    var st = OfficeView.state;
    if (!st || !st.canStyle) return null;
    if (!officeCellSel) return null;
    return officeCellFind(officeCellSel.sheet, officeCellSel.ref);
  }

  /** 发一次样式改动。**cell / anchor / style 三枚键名只在这一处出现**（与 officePatchSend 同一条
   *  纪律：抄第二处的那天就是它与后端分叉的那天，而分叉不报错——请求照发，后端回'一条样式改动都没有'）。
   *  anchor 用点着那一格的那一串（`表名!A1`，带表名是因为引擎在多于一张表时明确要求给表名，
   *  见 15c 的 officeCellShow）。 */
  function officeStyleSend(anchor, style, what) {
    if (!anchor) { toast('先点一格——这一页改的是点着的那一格', 'warn'); return; }
    fmFmtSend({ cell: [{ anchor: anchor, style: style }] }, what);
  }

  /** 那一格**实际按什么渲染**的某一项：先看格子自己，再退到网格那一层（工作簿默认）。
   *  口径②的那一条换算实现在这里，别处不许再各写一遍'先读 td 再读 table'。 */
  function officeXlsxCellStyle(td, prop) {
    var v = officeInline(td, prop);
    if (v) return v;
    var tbl = td.closest ? td.closest('table.ws-tbl') : null;
    return tbl ? officeInline(tbl, prop) : '';
  }

  /** CSS 的 vertical-align 读回那一支换成引擎认的那个词（口径③里唯一的一处名字换算）。
   *  middle→center 是读侧的折法：sheetproc 把 xlsx 的 centered/distributed 都发成 CSS 的
   *   middle/top/bottom 里那一档（见 html.go 那几句），CSS 没有'分布式垂直居中'这一型。 */
  function officeXlsxVAlignWord(read) {
    if (!read) return '';
    if (read === 'middle') return 'center';
    return read;
  }

  /** 字体那一组：字体名 / 字号 / 增大缩小 / B／I／U / 字色 / 底色，末尾补一行只读的删除线。
   *  次序与 Calc 那一页一致（字号框右边是那两枚增大缩小，再右边三个字母）。 */
  function officeXlsxFontGroup(td, anchor) {
    var fam = officeXlsxCellStyle(td, 'font-family');
    var sizeTxt = officeXlsxCellStyle(td, 'font-size').replace('pt', '');
    var sizeN = parseFloat(sizeTxt);
    if (!isFinite(sizeN) || sizeN <= 0) sizeN = 0;
    var bold = officeInline(td, 'font-weight') === 'bold';
    var italic = officeInline(td, 'font-style') === 'italic';
    var dec = officeInline(td, 'text-decoration');
    var ul = dec.indexOf('underline') >= 0;
    var kids = [
      officeCtlInput({
        label: '字体', cls: 'of-st-family', value: fam,
        title: '这一格现在按什么字体渲染（格子里没写就是跟着工作簿默认）。改完回车写入',
        parse: function (raw) { return raw || null; },
        send: function (out) { officeStyleSend(anchor, { family: out }, '字体 ' + out); },
      }),
      officeCtlInput({
        label: '字号', value: sizeN ? String(sizeN) : '',
        title: '这一格现在的字号（单位磅）。改完回车写入，1 到 409 之间',
        parse: function (raw) {
          var n = parseFloat(raw);
          if (!isFinite(n) || n <= 0 || n > 409) {
            toast('字号要的是 1 到 409 之间那个数（收到 ' + raw + '）', 'warn');
            return null;
          }
          return n;
        },
        send: function (out) { officeStyleSend(anchor, { size_pt: out }, '字号 ' + out); },
      }),
    ];
    // 那两枚增减只在量得到当前字号时长：没有读数就无从增减，画出来按下去必然发一枚
    // 引擎会拒的空补丁（宁可少两枚钮，也不少一枚按不动的）。
    if (sizeN > 0) {
      kids.push(officeCtlToggle({
        key: 'of-xs-grow', svg: FMT_ICONS.up, on: false,
        title: '字号加 1 磅（当前 ' + sizeN + '）',
        onclick: function () { officeStyleSend(anchor, { size_pt: sizeN + 1 }, '字号 ' + (sizeN + 1)); },
      }));
      kids.push(officeCtlToggle({
        key: 'of-xs-shrink', svg: FMT_ICONS.down, on: false,
        title: '字号减 1 磅（当前 ' + sizeN + '，最小 1）',
        onclick: function () { officeStyleSend(anchor, { size_pt: sizeN > 2 ? sizeN - 1 : 1 }, '字号 ' + (sizeN > 2 ? sizeN - 1 : 1)); },
      }));
    }
    kids.push(officeCtlToggle({
      key: 'of-xs-bold', label: 'B', on: bold,
      title: bold ? '关掉加粗（发 bold=false：文件里那一行删掉，与没写过同一形状）' : '给这一格写加粗',
      onclick: function () { officeStyleSend(anchor, { bold: !bold }, bold ? '取消加粗' : '加粗'); },
    }));
    kids.push(officeCtlToggle({
      key: 'of-xs-italic', label: 'I', on: italic,
      title: italic ? '关掉倾斜' : '给这一格写倾斜',
      onclick: function () { officeStyleSend(anchor, { italic: !italic }, italic ? '取消倾斜' : '倾斜'); },
    }));
    kids.push(officeCtlToggle({
      key: 'of-xs-underline', label: 'U', on: ul,
      title: ul ? '去掉下划线（这一格里有单线或双线，都按取消处理：只发一次 underline=空）'
        : '加单下划线（这一族发的是 single；双下划线由「下划线」那一档的取值 double 写，页面上这一枚只给单线）',
      onclick: function () { officeStyleSend(anchor, { underline: ul ? '' : 'single' }, ul ? '取消下划线' : '单下划线'); },
    }));
    kids.push(officeCtlColor({
      label: '字色', cancelKey: 'of-xs-color-off', cancelLabel: '自动',
      value: officeStyleHex(officeXlsxCellStyle(td, 'color')), blank: '#000000',
      title: '这一格现在的字色（格子里没写就是跟着工作簿默认）。' +
        '「自动」发的是空串＝取消这一项、回缺省那一支',
      cancelTitle: '取消这一格的字色（回工作簿默认那一支）',
      send: function (c) { officeStyleSend(anchor, { color: c }, c ? '字色 ' + c : '字色回缺省'); },
    }));
    kids.push(officeCtlColor({
      label: '底色', cancelKey: 'of-xs-fill-off', cancelLabel: '无填充',
      value: officeStyleHex(officeInline(td, 'background')), blank: '#ffffff',
      title: '这一格现在的底色。没底色时这枚色块显示的是白，它说的是' +
        '「没有填充」这一件事——要抹掉就用右边那枚「无填充」',
      cancelTitle: '取消底色（发空串＝把填充归零，不是刷一层白）',
      send: function (c) { officeStyleSend(anchor, { fill: c }, c ? '底色 ' + c : '无填充'); },
    }));
    // 只读的一格：删除线读得到、写不了（引擎的 CellStyle 里没有这一枚），
    // 所以这里挂的是 15b 那一族的读数节点（没有边框、没有 cursor），不是第二枚假旋钮。
    kids.push(officeEchoItem(['删除线', dec.indexOf('line-through') >= 0 ? '是' : '否']));
    return fmFmtGroup(kids, '字体');
  }

  /** 对齐那一组：竖三枚 + 横三枚 + 换行一枚（Calc 那一页就是这个形状：上中下、左中右、自动换行）。
   *  按下去的语义是开关而不是单选：点着已经居中的那一枚再点＝取消那一档（发空串回常规），
   *  这与 Excel 自己对齐钮的行为一致，也是这一族唯一能把'常规'设回去的出口。 */
  function officeXlsxAlignGroup(td, anchor) {
    var h = officeInline(td, 'text-align');
    var v = officeXlsxVAlignWord(officeInline(td, 'vertical-align'));
    var wrap = officeInline(td, 'white-space') === 'pre-wrap';
    function hBtn(word, label, title) {
      var on = h === word;
      return officeCtlToggle({
        key: 'of-xs-h-' + word, label: label, on: on,
        title: on ? title + '：这一档已经写着，再点一次取消它（回常规）' : title,
        onclick: function () {
          officeStyleSend(anchor, { h_align: on ? '' : word }, (on ? '取消' : '') + label);
        },
      });
    }
    function vBtn(word, label, title) {
      var on = v === word;
      return officeCtlToggle({
        key: 'of-xs-v-' + word, label: label, on: on,
        title: on ? title + '：这一档已经写着，再点一次取消它（回默认）' : title,
        onclick: function () {
          officeStyleSend(anchor, { v_align: on ? '' : word }, (on ? '取消' : '') + label);
        },
      });
    }
    return fmFmtGroup([
      vBtn('top', '上', '靠单元格上沿'),
      vBtn('center', '竖直居中', '竖直居中（CSS 那一支写作 middle，发出去是 center，见口径③）'),
      vBtn('bottom', '下', '靠单元格下沿'),
      hBtn('left', '左', '靠左（数字本来靠右，这一档只对文字与写死的串说话）'),
      hBtn('center', '居中', '水平居中'),
      hBtn('right', '右', '靠右'),
      officeCtlToggle({
        key: 'of-xs-wrap', label: '换行', on: wrap,
        title: wrap ? '关掉自动换行（这一格回到单行，超出的部分被隔壁那一格接着显示）'
          : '让这一格自动换行（长文字在格子里折行，行高跟着涨）',
        onclick: function () { officeStyleSend(anchor, { wrap: !wrap }, wrap ? '取消换行' : '自动换行'); },
      }),
    ], '对齐方式');
  }

  /** 数字格式那一组：常规 / 千分位 / 货币 / 百分比 四枚绝对按钮，再加上参考项目那两枚「增加／减少小数位」。
   *  每一枚按下去无条件设那一档（不是 toggle），与 Excel 数字格式按钮的行为一致。
   *
   *  那两枚增减读的是**格子上挂着的成品码**（`data-nf-plus` / `data-nf-minus`，由 sheetproc 的
   *  numfmtstep.go 照 roe-desktop 的 adjust_decimals 现算，见那里的文件头）：按下去发出去的那一串
   *  与格子上写的那一串**逐字相同**，页面一侧不数那几个 0。这不是省事——格式码有四族根本不该动
   *  （分号多段、引号字面、@ 文本、日期与科学计数那带字母的），在 JS 里再写一遍判断就是第二把尺子，
   *  分叉的形状是「页面上多出来的位数与落盘后读回来的那一串不符」。
   *  没挂那一枚就没有那一枚：常规格减一位等于没改、`0%` 减一位还是 `0%`、日期与多段码整条该拒，
   *  那时画一枚按下去一个字节都不动的钮，与画一枚发不出字段的钮是同一类假话。 */
  function officeXlsxNumfmtGroup(td, anchor) {
    var fmts = [
      { label: '常规', code: '', title: '取消数字格式，回常规（NumFmt=General）' },
      { label: '千分位', code: '#,##0', title: '设为千分位格式（#,##0）——整数，三位一逗号' },
      { label: '货币', code: '$#,##0.00', title: '设为货币格式（$#,##0.00）——美元符号，两位小数，千分位' },
      { label: '百分比', code: '0.00%', title: '设为百分比格式（0.00%）——原数×100 加百分号，两位小数' },
    ];
    var kids = [];
    for (var i = 0; i < fmts.length; i++) {
      (function (f) {
        kids.push(officeCtlToggle({
          key: 'of-xs-nf-' + i, label: f.label, on: false,
          title: f.title,
          onclick: function () {
            officeStyleSend(anchor, { num_fmt: f.code }, f.label);
          },
        }));
      })(fmts[i]);
    }
    // 两枚增减排在四枚绝对钮后面（参考项目那一组里它们就在数字钮之后，且共用 num_fmt 那一条通道）。
    var inc = td.getAttribute('data-nf-plus');
    if (inc) {
      kids.push(officeCtlToggle({
        key: 'of-xs-nf-inc', svg: FMT_ICONS.up, on: false,
        title: '增加一位小数：按下去把这一格的格式码换成 ' + inc,
        onclick: function () { officeStyleSend(anchor, { num_fmt: inc }, '增加小数位'); },
      }));
    }
    var dec = td.getAttribute('data-nf-minus');
    if (dec) {
      kids.push(officeCtlToggle({
        key: 'of-xs-nf-dec', svg: FMT_ICONS.down, on: false,
        title: '减少一位小数：按下去把这一格的格式码换成 ' + dec,
        onclick: function () { officeStyleSend(anchor, { num_fmt: dec }, '减少小数位'); },
      }));
    }
    return fmFmtGroup(kids, '数字格式');
  }

  /** 边框那一组：四条边各一枚开关 + 所有框／无边框两枚命令。
   *
   *  对照 roe-desktop 的那枚「边框」钮（CalcRibbonHome.slint:196，菜单项清单在 app.slint:748：
   *  底部／顶部／左边／右边／无边／所有／外框／内框／内水平／内部垂直，共十项）。
   *  这一窗的主语**永远是点着的那一格**（anchor 是一个 A1 而不是一个区），而 outside／inside／
   *  inside_h／inside_v 那四枚按「区」才算得出差别——在一格上它们与「所有框」说的是同一句话，
   *  画四枚说出同一句话的钮是假旋钮的另一形态。所以这一组只留菜单里那一格真分得开的六项。
   *
   *  线型固定 thin、线色固定黑：引擎认十三档线型（sheetproc 的 borderStyles），
   *  而这一版页面上没有线型与线色的出口，所以那一句由组末的说明说出口（不是暗参数——
   *  暗参数是「引擎改得得而页面说不出」，这里说的是「页面只发 thin」）。
   *  开关的按下去态读的是这一格自己的那一句 inline 声明（口径①，与对齐那一排同一条尺）：
   *  文件里这一边有记录 ⇒ 那一格渲染时必带 border-top 之类的一句，没记录就没有那一句。 */
  function officeXlsxBorderGroup(td, anchor) {
    // 四行各带一枚 send：键名必须**逐字写在那一行的字面量里**（围栏 ⑱ 切的是 officeStyleSend
    // 第二个实参里的一层字面量；用 'border_' + 边名 拼出来的键它看不见，那条通道就成了盲区）。
    var rows = [
      {
        word: 'top', label: '上框', cur: officeInline(td, 'border-top'),
        send: function (v) { officeStyleSend(anchor, { border_top: v }, '上边框'); },
      },
      {
        word: 'bottom', label: '下框', cur: officeInline(td, 'border-bottom'),
        send: function (v) { officeStyleSend(anchor, { border_bottom: v }, '下边框'); },
      },
      {
        word: 'left', label: '左框', cur: officeInline(td, 'border-left'),
        send: function (v) { officeStyleSend(anchor, { border_left: v }, '左边框'); },
      },
      {
        word: 'right', label: '右框', cur: officeInline(td, 'border-right'),
        send: function (v) { officeStyleSend(anchor, { border_right: v }, '右边框'); },
      },
    ];
    var kids = [];
    for (var i = 0; i < rows.length; i++) {
      (function (r) {
        var on = r.cur !== '';
        kids.push(officeCtlToggle({
          key: 'of-xs-bd-' + r.word, label: r.label, on: on,
          title: on ? '取消这一边的边框（现在这一边写着 ' + r.cur + '，再点一次把这一条记录删掉）'
            : '给这一格画' + r.label + '（细实线 thin，线色黑）',
          onclick: function () { r.send(on ? '' : 'thin'); },
        }));
      })(rows[i]);
    }
    kids.push(officeCtlToggle({
      key: 'of-xs-bd-all', label: '所有框', on: false,
      title: '四条边都画细实线（thin）——这是命令不是开关，四条边已经全画着时再点一次还是这一档',
      onclick: function () {
        officeStyleSend(anchor, {
          border_top: 'thin', border_bottom: 'thin', border_left: 'thin', border_right: 'thin'
        }, '所有边框');
      },
    }));
    kids.push(officeCtlToggle({
      key: 'of-xs-bd-none', label: '无边框', on: false,
      title: '四条边的记录全删（发的是四个空串＝取消那一边，与「这一项没点名」是两件事）',
      onclick: function () {
        officeStyleSend(anchor, {
          border_top: '', border_bottom: '', border_left: '', border_right: ''
        }, '无边框');
      },
    }));
    return fmFmtGroup(kids, '边框');
  }

  /** 合并这一组：合并 / 取消合并 两枚钮，主语是**选中区**（点一格再 Shift 点第二格那一片）。
   *  对照 roe-desktop 的 CalcRibbonHome.slint 那枚「合并居中」——那一片操作的就是选区，这一窗也一样。
   *  没选区（只点了一格、或两格不在同一张表）时只给一句灰字说怎么选区，不挂按不动的钮（假旋钮那一类）。
   *  合并走的是 doc-format 的 merge 通道（handler 的 docFormatMerges），与 cell 那条同批互斥、
   *  且区里除左上角有内容会被整批拒（错文点名那些格）——那一条在引擎里，这里只负责发对锚点。 */
  function officeXlsxMergeGroup() {
    var anchor = officeCellRangeAnchor();
    if (!anchor) {
      return fmFmtGroup([
        officeCtlHint('合并要选一片区：先点一格，再按住 Shift 点第二格，框出要合并的那一片。'),
      ], '合并');
    }
    return fmFmtGroup([
      officeCtlToggle({
        key: 'of-xs-merge', label: '合并', on: false,
        title: '把选中区 ' + anchor + ' 合并成一格（左上角那枚的值留下，其余被合并掉的格子里若有内容会被丢掉）',
        onclick: function () {
          officeCellRangeForget();
          fmFmtSend({ merge: [{ anchor: anchor, unmerge: false }] }, '合并 ' + anchor);
        },
      }),
      officeCtlToggle({
        key: 'of-xs-unmerge', label: '取消合并', on: false,
        title: '把选中区 ' + anchor + ' 里已经合并的那一片拆回去（点区里任意一格即可）',
        onclick: function () {
          officeCellRangeForget();
          fmFmtSend({ merge: [{ anchor: anchor, unmerge: true }] }, '取消合并 ' + anchor);
        },
      }),
    ], '合并');
  }

  /** Excel'开始'那一页的控件行（登记在 15e 那张 OFFICE_TAB_CTL_BUILDERS 上，键 'xlsx:开始'）。
   *  交空数组＝这一页此刻没有主语（还没点着一格，或这一份文件没有样式写侧）；
   *  officeTabCtlPaint 据此回假，15b 那一格就退回只读回显行（有读数时）或那一句话（没有时）。 */
  function officeCtlBuildXlsxStart() {
    var td = officeXlsxStyleCell();
    if (!td) return [];
    var anchor = officeCellSel.anchor;
    return [
      officeXlsxFontGroup(td, anchor),
      officeXlsxAlignGroup(td, anchor),
      officeXlsxNumfmtGroup(td, anchor),
      officeXlsxBorderGroup(td, anchor),
      officeXlsxMergeGroup(),
      fmFmtGroup([
        officeCtlHint('这一页其余那三组本版做不到：粘贴／剪切／复制／格式刷（剪贴板那一组）、' +
          '条件格式与套用格式、' +
          '插入删除行列与自动求和排序——sheetproc 的写侧只认得上面那十五枚样式字段与合并/拆合两枚，' +
          '画一枚发不出字段的钮就是假旋钮。能改的都在上面几组里。'),
      ], '本版做不到'),
    ];
  }
