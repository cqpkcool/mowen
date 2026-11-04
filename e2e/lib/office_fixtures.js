// 办公窗套件的夹具清单：造它们的那一段（run_office_view.sh 里的 node）与断言它们的那一段
// （verify_office_view.js）都从这里取，名字与正文只写一次。
//
// 为什么要单独一枚文件而不是各抄一份：docx 那份的名字与段落文本一旦在两处各写一遍，
// 红点会落在"双击的那一行不存在"或"字数对不上"上，看不出是分叉还是产品坏了。
// xlsx 与 pptx 不需要这一层——它们的夹具连名字都由 make_xlsx.js / make_pptx.js 自己export
// （E2E_FILE_NAME），这一片只补 docx 缺的那一枚。
//
// 段落的取舍：
//   · 两枚标题（level 0 / 1）——左边那栏要按大纲层级长出两行，没有标题就验不出这一栏；
//   · 一段纯中文正文 + 一段中英混排——字数那格必须两种币种都走到，否则"只数 CJK"这种坏法没人抓；
//   · 段落文本都是写死的字符串，期望字数由本文件的 officeExpectedWords 现算，不在别处复述。
const path = require('path');
const fs = require('fs');
const { makeDocx } = require('./make_docx');
const { makeXlsx, GRID_FIXTURE, E2E_FILE_NAME: XLSX_NAME } = require('./make_xlsx');
const { makePptx, DECK_FIXTURE, DECK_ROT, E2E_FILE_NAME: PPTX_NAME, E2E_ROT_NAME: ROT_NAME } = require('./make_pptx');

const DOCX_NAME = 'office_writer.docx';

// 同一份 xlsx 字节换个后缀再落一份：这一枚测的是**分派**，不是读侧。
// 判据只有一处（officeKindByName 反查 08e 那张读者表），所以名单里 xlsx 那一行是否真的
// 覆盖了 Excel 那五形，只能靠"点一份 xlsm 看它进的是哪一窗"来量。
// 为什么不用 .doc 走这一格：正文那一路对旧版二进制要真 OLE 复合文件才读得通，
// 而造不出它就不该在 e2e 里硬造：那会把"后端回 400"的 console error 混进这一本的零报错判据里。
const XLSM_NAME = 'office_variant.xlsm';

// 一枚"不是办公三形"的文件：它必须仍然落进文件弹窗，用来钉住"办公窗没有把别的形状全吞掉"。
// 选 .md 而不是 .doc：纯文本读那一条 GET 一定成功，不会给控制台判据添无关的 400。
const PLAIN_NAME = 'office_notes.md';
const PLAIN_BODY = '# 这一份不是办公三形\n\n它该落在文件弹窗里，不该进办公窗。\n';

// docx 那一份的段落，逐段照字面写；断言与打包都读这一个数组。
const DOCX_PARAS = [
  { text: '第一章 办公窗', level: 0 },
  { text: '1.1 三形的入口', level: 1 },
  { text: '这一段的正文是纯中文，数的是每一个汉字。' },
  { text: 'Mixed words 1234 count separately.' },
];

// 主题字体那一份夹具：单独一枚文件，不动 office_writer.docx。
//
// 为什么要另起一枚而不是往共用夹具里加一条 w:asciiTheme：共用的那一份被 A/B/C/D/H/G/N 六组读着，
// 加了 docDefaults 就等于给那六组各添一次「字体从哪来」的变量——红了分不清是主题坏了还是那组坏了。
// 而这一枚要验的恰恰是「两层各写一枚记号，两层都解得开」，取值域与那六组无关。
//
// 两枚面名刻意带 E2E 前缀：判据要在 HTML 里点名找它，一个独一无二的名字比"Calibri"这种
// 真机上可能已经写在别处的名字更难被巧合满足（巧合满足＝判据空转）。
const THEME_NAME = 'office_theme.docx';
const THEME_FACES = { major: 'E2E Major Face', minor: 'E2E Minor Face' };

// 两段的分工就是两条链：第一段挂 style:'1'（那枚命名样式写 majorHAnsi），
// 第二段什么都不挂（落到 w:docDefaults 那枚 minorHAnsi）。
// 只造一段的话，「一层接了主题、另一层漏了」这一族永远只有一条能红。
const THEME_PARAS = [
  { text: '主题章标题', level: 0, style: '1' },
  { text: '这一段吃默认值' },
];

// 底纹那一份夹具：段落／run／表格格三处各写一枚互不相同的实色，另加两条「不该画」的靶子。
//
// 为什么另起一枚而不往共用那一份里加：共用那份被 A/B/C/D/H/G/N/T 七组读着，往它的段上挂
// 一条 w:shd 就等于给那七组各添一次「底色从哪儿来」的变量——红了分不清是底纹坏了还是那组坏了。
// 与主题那一份（THEME_NAME）同一分工：一个新读族一份夹具。
//
// 三枚色号互不相同是有意的：判据要能点名自己那一枚，别让别处的同色蒙过去。
// SHADE_PATTERN／SHADE_AUTO 这两条是反向对照：图案档（CSS 只能表达实心）与 auto（Word 自己的
// 算法）都不该上纸——少这一条，「把 w:val 一并忽略」的改动会把 pct25 画成一整块实心而全绿。
// 表里第二格刻意不写底纹：它钉的是「没写底纹的那一格不许凭空长出底色」。
const SHADE_NAME = 'office_shade.docx';
const SHADE_PARA = { text: '段底这一行', shade: 'FFF2CC' };
const SHADE_RUN = { text: '字底这一段', runs: [{ text: '字底这一段', shade: 'E2EFDA' }] };
const SHADE_TABLE = { rows: [[{ text: '格底这一格', shade: 'D9E1F2' }, { text: '白纸这一格' }]] };
const SHADE_PATTERN = { text: '图案档这一行', shade: 'FFCCCC', shadeVal: 'pct25' };
const SHADE_AUTO = { text: '自动色这一行', shade: 'auto' };
const SHADE_PARAS = [SHADE_PARA, SHADE_RUN, SHADE_TABLE, SHADE_PATTERN, SHADE_AUTO];

// 编号那一份夹具：仍然另起一枚文件，与主题／底纹同一分工（一个新读族一份夹具）。
// 共用那一份被七组读着，往里加 w:numPr 等于给那七组各添一次「段前多了一枚标记」的变量——
// 尤其会把 H 组那格字数读数搅浑（标记到底吃不吃进「字数」正是这一族要单独钉的事）。
const NUM_NAME = 'office_numbering.docx';

// 一份 numbering.xml 的定义，逐枚照本仓三份真机文件里实际出现的写法（详见
// docs/docx-numbering-read-side.md 的实测表）：每枚 w:lvl 自带一份 w:ind、
// 项目符号级的 lvlText 是字面字符、同一份 abstractNum 可以被多条 w:num 复用。
//
// abstract 1 是「一套定义、三条实例」那一形状（调研报告里 numId 10/11/12 就是这么用的）：
// 计数器住在 w:num 那一层而不是 abstractNum，所以 numId 2 的第一行必须重新从 1 数——
// 把它并到 numId 1 上就少一条链，而那种坏法在屏幕上就是「第二个列表接着上一个的号往下数」。
// numId 3 带一枚 lvlOverride/startOverride=5：调研报告里 numId 13 那四枚 1./2./3./4. 的依据
// 正是这一枚，所以夹具里也留一条，且它在纸面上是可点名的两枚标记。
// abstract 2 与 3 各钉 w:suff 的两个非缺省档（space／nothing），加上 abstract 1 的缺省 tab，
// 三档在纸面上是三种形状：定宽盒子／标记后一枚真空格／贴着正文。
const NUM_DEFS = {
  abstracts: [
    {
      id: 1,
      levels: [
        { numFmt: 'decimal', lvlText: '%1.', indLeft: 720, indHanging: 360 },
        { numFmt: 'lowerLetter', lvlText: '%2)', indLeft: 1440, indHanging: 360 },
        { numFmt: 'bullet', lvlText: '\u2022', indLeft: 2160, indHanging: 360 },
      ],
    },
    { id: 2, levels: [{ numFmt: 'bullet', lvlText: '\u25c6', suff: 'space', indLeft: 720, indHanging: 360 }] },
    { id: 3, levels: [{ numFmt: 'decimal', lvlText: '%1.', suff: 'nothing' }] },
    // 第四档：缺省 tab 而那一枚 w:lvl 不写 w:ind。真机里这一档不少见（Word 的「无缩进列表」），
    // 而它正是「读侧不许编宽度」的靶子——标记后该走到哪由制表位表决定，本行没有位可落，
    // 硬造一枚定宽盒子就是替文件编了一个它没写的数（口径见 docs/docx-numbering-read-side.md）。
    { id: 4, levels: [{ numFmt: 'decimal', lvlText: '%1.' }] },
  ],
  nums: [
    { id: 1, abstractId: 1 },
    { id: 2, abstractId: 1 },
    { id: 3, abstractId: 1, overrides: [{ ilvl: 0, start: 5 }] },
    { id: 4, abstractId: 2 },
    { id: 5, abstractId: 3 },
    { id: 6, abstractId: 4 },
  ],
};

// 十三条正文，前十一条各挂一对 w:numPr（numId 1..6），第十二条挂 numId=0，第十三条什么都不挂。
// 后两条是这一族的反向对照：numId=0 按 ECMA-376 §17.3.1.14 就是「取消编号」，而不是「指向一枚
// 叫 0 的列表」——画出来就是替文件编了一个它没写的号；没挂 numPr 的正文段更不许被别的段带出标记。
const NUM_PARAS = [
  // 两枚段带 w:outlineLvl（第一行是 1 级标题、第三行是 2 级）：大纲那一栏要按层级长行，
  // 而它挂的文字该不该带上编号标记，正是 U7 那一条问的事。
  { text: '第一行 顶层十进制', num: { ilvl: 0, numId: 1 }, level: 0 },
  { text: '第二行 顶层再数一个', num: { ilvl: 0, numId: 1 } },
  { text: '第三行 降到二级字母', num: { ilvl: 1, numId: 1 }, level: 1 },
  { text: '第四行 回到顶层续数', num: { ilvl: 0, numId: 1 } },
  { text: '第五行 三级是圆点', num: { ilvl: 2, numId: 1 } },
  { text: '第六行 第二条列表从头数', num: { ilvl: 0, numId: 2 } },
  { text: '第七行 起点被覆盖成五', num: { ilvl: 0, numId: 3 } },
  { text: '第八行 跟着往下数', num: { ilvl: 0, numId: 3 } },
  { text: '第九行 空格档的项目符号', num: { ilvl: 0, numId: 4 } },
  { text: '第十行 无后缀也无悬挂', num: { ilvl: 0, numId: 5 } },
  { text: '第十一行 有制表位却无缩进', num: { ilvl: 0, numId: 6 } },
  { text: '第十二行 numId 等于零', num: { ilvl: 0, numId: 0 } },
  { text: '第十三行 什么都没挂' },
];

// 纸面上该出现的那串标记，按文档顺序、只数有号的那十一段。
//
// 这十一枚不是我照 Go 的输出抄的：它们由一份**独立**实现（scratch/docxnumprobe/oracle.py，
// 按 ECMA-376 / MS-ONESTATE 自己数一遍计数器）现量产出。复算命令两步：
//   node scratch/docxnum_e2e/dump.js                      # 把这份夹具落进 tmp/e2efixture_probe/
//   python scratch/docxnumprobe/oracle.py "D:\dev\gencode\workspace\agent\grok\mowen-go-v\tmp\e2efixture_probe\office_numbering.docx"
// 它打印的 seq= 就是下面这十一枚（同一份脚本对真机两份文件产出 13 枚与 21 枚，
// 那两条是 impl/docx_numbering_test.go 末尾两条差分账的 golden）。
//
// 逐枚依据（都可回问 numbering.xml 的原始字节）：
//   1. 2. → numId 1 第 0 级连数两行；a) → 降到第 1 级（lowerLetter + lvlText "%2)"）；
//   3. → 回到第 0 级继续那套数（不是重新从一开始）；• → 第 2 级 bullet，
//        圆点是 lvlText 的字面字符而不是我们替它选的符号；
//   1. → numId 2 是**另一条实例**（同一份 abstractNum），计数器住 w:num 那层所以从头数；
//   5. 6. → numId 3 带着 lvlOverride/startOverride=5；
//   ◆ → numId 4 走 abstract 2 的 bullet（◆，且 w:suff="space"）；
//   1. → numId 5 走 abstract 3（decimal + w:suff="nothing"，且那一枚 w:lvl 没有 w:ind）；
//   1. → numId 6 走 abstract 4（缺省 tab 档，同样没有 w:ind）——标记照出，但不许有一枚定宽盒子。
// 后两段（numId=0 与没挂 numPr）在串里不存在：这一串的**长度**本身就是判据的一部分。
const NUM_MARKERS = ['1.', '2.', 'a)', '3.', '•', '1.', '5.', '6.', '◆', '1.', '1.'];

// 批注那一份夹具：仍然另起一枚文件，与主题／底纹／编号同一分工（一个新读族一份夹具）。
// 共用那一份被七组读着，往段上挂三枚锚点等于给那七组各添一次「段尾多了一枚气泡」的变量。
const CMT_NAME = 'office_comments.docx';

// 五条批注串（第四、第五条同一段叠着，钉的是「按 root 去重」那一条）。
//
// 逐条各自钉一种坏法：
//   · A 一条普通串：气泡正文、作者、头像缩写；
//   · B 两条正文段 + done=1：一段一行（作者敲的回车不许在画面上消失）与「已解决」那一枚；
//   · C/D 父子两串：D 走 paraIdParent 关联，画面上只许有 C 一枚气泡，而 D 的正文在 C 的名下；
//   · 第九段（E2 那条悬空引用）刻意**不在**这一份清单里：正文引了它，部件里却没有那一条。
const CMT_THREADS = [
  { id: 1, author: '张三丰', initials: '张', date: '2016-05-09T16:13:00Z', text: '批注甲这里要改措辞', done: false },
  { id: 2, author: 'Alice Brown', initials: 'AB', date: '2017-01-02T08:09:10Z', text: ['批注乙第一段', '批注乙第二段'], done: true },
  { id: 3, author: 'Root Person', initials: 'RP', date: '2018-03-04T05:06:07Z', text: '父串正文丙', done: false },
  { id: 4, author: 'Reply Person', initials: 'PP', date: '2018-03-05T05:06:07Z', text: '回复正文丁', done: false, replyOf: 3 },
];

// 五段正文。锚点落法：第 2 段挂 1、第 3 段挂 2、第 4 段同时挂 3 与 4（同一段里首尾都闭合，
// 于是两枚区间完全重叠——covering 若只去相邻重复就会报出「3 4」两枚，而按 root 去重只剩 3）；
// 第 5 段挂一条部件里不存在的 9（画不出气泡，只能靠那句文档级警告解释）。
const CMT_PARAS = [
  { text: '第一段 没有批注' },
  { text: '第二段 一条批注盖住这行', cmt: [1] },
  { text: '第三段 那条已经解决', cmt: [2] },
  { text: '第四段 两条叠在同一处', cmt: [3, 4] },
  { text: '第五段 引了一条不存在的', cmt: [9] },
];

// 纸面上该有几枚气泡（顶层串数：1、2、3 三枚；4 是回复不另起，9 没有线程）。
const CMT_BUBBLES = 3;
// 每段名下**该画出来的气泡**清单（root id）。第 5 段那一格是空：它引的那条部件里根本没有，
// 取不到串就一枚不画（只描底色），缺口由那句文档级警告交代——画一枚空气泡比不画更骗人。
// 次序与去重都由 root id 决定，不由文件里的落笔次序决定（第 4 段那两枚区间完全重叠）。
const CMT_ROOTS_PER_PARAS = [[], ['1'], ['2'], ['3'], []];

// 中日韩**汉字**逐字计数，其余按空白切出的连续串各计一字——这是 Word 的「字数」口径，
// 也是 08g-doc-nav.js 里 FM_COUNT_RE 声明的那一条（那一条把中文标点算作一枚"非空白串"，
// 所以这里也不把 ，。 折进汉字那一档）。
// 这里是夹具侧那把尺子：它坏了的症状是"改了正文而读数不动"抓不到，而不是产品数错。
const CJK_RANGE = '[\\u3400-\\u4dbf\\u4e00-\\u9fff\\uf900-\\ufaff\\u3040-\\u30ff\\uac00-\\ud7af]';

/** 一份正文数组的期望字数：汉字每枚算一字，其余每一串非空白算一字。 */
function officeExpectedWords(paras) {
  const joined = (paras || []).map((p) => (typeof p === 'string' ? p : (p && p.text) || '')).join('\n');
  let n = 0;
  const cjkAll = new RegExp(CJK_RANGE, 'g');
  n += (joined.match(cjkAll) || []).length;
  const rest = joined.replace(cjkAll, ' ');
  n += (rest.split(/\s+/).filter((w) => w.length > 0)).length;
  return n;
}

// 行分组（分级显示）那一份：两张表各管一个折叠方向。
//   分组在下  文件里没有 outlinePr＝Excel 缺省（汇总行在明细**下方**，钮也画在汇总行上）；
//   分组在上  sheetPr/outlinePr@summaryBelow="0"（汇总行在明细上方）。
// OL_LEVELS_* 是这份夹具作者声明的**输入**（逐行 outlineLevel，下标 0＝文件里的第 1 行），
// OL_GROUPS_* 是同一位作者声明的**期望**（哪一行统领哪一段明细）。
// 这里允许手抄期望，是因为分组区间那条算法不在这本账上当尺子——它由 Go 侧那本差分账钉着
// （src/internal/sheetproc/testdata/outline_golden.txt，841 格，裁判是把参考项目那份
//  calc_outline.rs 现编译成的 exe）。这一组判据量的是「那条算法的读数有没有一路走到页面上」：
// 钮的枚数、画在哪一行、点下去动了哪几行、展开时会不会多放行。
const OL_NAME = 'outline_group.xlsx';
const OL_SHEET_BELOW = '分组在下';
const OL_SHEET_ABOVE = '分组在上';
const OL_LEVELS_BELOW = [0, 1, 1, 0, 2, 2, 1, 0, 1, 1, 0];
const OL_LEVELS_ABOVE = [0, 1, 2, 2, 1, 0];
// 文件里就整组藏着的那一段明细（1-based 行号）：预览按既有口径不画隐藏行，于是这一组展不出内容，
// 所以它一枚钮都不许有——画一枚点开变不出东西的钮就是假旋钮。
const OL_HIDDEN_ROWS = [9, 10];
const OL_GROUPS_BELOW = [
  { sum: 4, start: 2, end: 3 },
  { sum: 7, start: 5, end: 6 },
  { sum: 8, start: 5, end: 7 },
];
const OL_COLLAPSED_BELOW = [{ sum: 11, start: 9, end: 10 }];
const OL_GROUPS_ABOVE = [
  { sum: 1, start: 2, end: 5 },
  { sum: 2, start: 3, end: 4 },
];

/** 由逐行层级造一张表：A 列每行写一行点名文字，行号就是判据里的 r。
 *  层级 0 不写属性（Excel 出厂的行本来就没有 outlineLevel）。 */
function olSheet(name, levels, opts) {
  const o = opts || {};
  const hiddenBy = {};
  (o.hiddenRows || []).forEach((r) => { hiddenBy[r] = true; });
  return {
    name: name,
    summaryBelow: o.summaryBelow,
    rows: levels.map((lv, i) => ({ num: i + 1, outline: lv, hidden: !!hiddenBy[i + 1] })),
    cells: levels.map((lv, i) => ({ ref: 'A' + (i + 1), text: '第 ' + (i + 1) + ' 行，级 ' + lv })),
  };
}
const OL_FIXTURE = [
  olSheet(OL_SHEET_BELOW, OL_LEVELS_BELOW, { hiddenRows: OL_HIDDEN_ROWS }),
  olSheet(OL_SHEET_ABOVE, OL_LEVELS_ABOVE, { summaryBelow: false }),
];

/** 把三形夹具落进 worker 的工作目录。目录由后端 /workspace 现问，不拼字符串。 */
function writeAll(dir) {
  const made = [];
  fs.writeFileSync(path.join(dir, DOCX_NAME), makeDocx(DOCX_PARAS, { styles: true }));
  made.push(DOCX_NAME);
  // 主题那一份也要 styles:true：记号住在样式表的两层上，没有 styles.xml 就没有那一层。
  fs.writeFileSync(path.join(dir, THEME_NAME),
    makeDocx(THEME_PARAS, { styles: true, theme: THEME_FACES }));
  made.push(THEME_NAME);
  // 底纹那一份不需要 styles.xml：三处底纹都写在段／run／格自己身上（样式链那一层不参与，
  // 那条边界写在 wml.ShadeFill 与 impl 那七条单测的头注释里）。
  fs.writeFileSync(path.join(dir, SHADE_NAME), makeDocx(SHADE_PARAS));
  made.push(SHADE_NAME);
  // 编号那一份也不带 styles.xml：层级与缩进全在 numbering.xml 的 w:lvl 上，样式链那一层不参与。
  fs.writeFileSync(path.join(dir, NUM_NAME), makeDocx(NUM_PARAS, { numbering: NUM_DEFS }));
  made.push(NUM_NAME);
  // 批注那一份带两份部件（comments.xml + commentsExtended.xml），其余两层不参与：
  // 没有 styles.xml，段上也不挂 w:numPr——那两族各有自己的夹具与那一组断言。
  fs.writeFileSync(path.join(dir, CMT_NAME), makeDocx(CMT_PARAS, { comments: CMT_THREADS }));
  made.push(CMT_NAME);
  fs.writeFileSync(path.join(dir, XLSX_NAME), makeXlsx(GRID_FIXTURE));
  made.push(XLSX_NAME);
  // 行分组那一份单开一张稿子：往 GRID_FIXTURE 里塞一张表，E1 那两枚「表数＝夹具表数」的判据会跟着红，
  // 而红点读起来像分派坏了，不像「有人加了一张表」。
  fs.writeFileSync(path.join(dir, OL_NAME), makeXlsx(OL_FIXTURE));
  made.push(OL_NAME);
  fs.writeFileSync(path.join(dir, PPTX_NAME), makePptx(DECK_FIXTURE));
  made.push(PPTX_NAME);
  // rot 那一份单独开一张稿子：四种画法（图／表／占位框／线）各带自己的 a:xfrm@rot，外加两枚没写 rot 的对照。
  // 不往 DECK_FIXTURE 里塞的理由写在 make_pptx.js 那一份的注释里（那份的枚数是 F/K/M 三组的现算基准）。
  fs.writeFileSync(path.join(dir, ROT_NAME), makePptx(DECK_ROT));
  made.push(ROT_NAME);
  // 分派那两枚：一份 Excel 族的另一后缀（与 xlsx 同一份字节），一份不属于三形的纯文本。
  fs.writeFileSync(path.join(dir, XLSM_NAME), makeXlsx(GRID_FIXTURE));
  made.push(XLSM_NAME);
  fs.writeFileSync(path.join(dir, PLAIN_NAME), PLAIN_BODY, 'utf8');
  made.push(PLAIN_NAME);
  return made;
}

module.exports = {
  ROT_NAME, DECK_ROT,
  DOCX_NAME, DOCX_PARAS, THEME_NAME, THEME_FACES, THEME_PARAS, XLSX_NAME, PPTX_NAME, XLSM_NAME, PLAIN_NAME,
  SHADE_NAME, SHADE_PARA, SHADE_RUN, SHADE_TABLE, SHADE_PATTERN, SHADE_AUTO,
  NUM_NAME, NUM_DEFS, NUM_PARAS, NUM_MARKERS,
  CMT_NAME, CMT_THREADS, CMT_PARAS, CMT_BUBBLES, CMT_ROOTS_PER_PARAS,
  GRID_FIXTURE, DECK_FIXTURE,
  OL_NAME, OL_SHEET_BELOW, OL_SHEET_ABOVE, OL_LEVELS_BELOW, OL_LEVELS_ABOVE, OL_HIDDEN_ROWS,
  OL_GROUPS_BELOW, OL_COLLAPSED_BELOW, OL_GROUPS_ABOVE, OL_FIXTURE,
  officeExpectedWords, writeAll,
};
