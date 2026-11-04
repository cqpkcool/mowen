// e2e 夹具：在内存里造一份最小可用的 .xlsx（零依赖，打包走 e2e/lib/zip.js）。
//
// 为什么现造而不是拷一份工作簿：断言要的是「B 列文件里写了 42 个字符、第 1 行写了 30 磅」
// 这种**已知起点**，拿别人机器上的文件去猜它的列宽与行高，判据就悬在那份文件上了
// （它哪天被另存一次、样式表重排一次，套件就红在一件与预览无关的事上）。
// 理由与 make_docx.js 那条同形，两条夹具共用同一个打包件。
//
// 只写 sheetproc 真正会去问的几样（它全部通过 excelize 问，所以形状必须是真的 xlsx）：
//   workbook 的表清单（含 state="hidden"）、cols 的宽度、row 的高度与 hidden、
//   sheetView 的冻结 pane、mergeCells、cell 上的样式号，以及 styles.xml 里那几件衣服。
//
// 样式号是这份夹具与 verify 脚本之间的**契约**（改了这边必须同时改那边）：
//   0 缺省 / 1 加粗 14 磅 / 2 实心底色 FF1F4E79 / 3 斜线边框（diagonalUp，这一层不画）
//   / 4 图案填充 darkTrellis（CSS 里没有这一型）——后两枚是专门用来让页面上出警告的，
//   「画不出来的东西必须点名」这条口径只有真递一件画不出来的衣服才验得到。
//
// <c> 一律用 inlineStr：不走 sharedStrings 就少一个 part，也少一处「字符串表与单元格
// 序号对不上」这种与版式无关的坏法。

const { packZip, xmlAttr } = require('./zip');

// 工作簿缺省：与本机实测的 Excel 缺省同一对数（列 9 字符 / 行 15 磅）。
// 写进 sheetFormatPr 而不是留空：留空时 excelize 回的是它自己的内置缺省，
// 那等于让夹具依赖库的版本，而断言里要用这个数算期望值。
const DEFAULT_COL_CHARS = 9;
const DEFAULT_ROW_PT = 15;

const NS_MAIN = 'http://schemas.openxmlformats.org/spreadsheetml/2006/main';
const NS_REL = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships';
const NS_PKGREL = 'http://schemas.openxmlformats.org/package/2006/relationships';
const T = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships';
const XML_HEAD = '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>';

// ── styles.xml：上面那五件衣服，一次写死 ──
const STYLES_XML = XML_HEAD +
  `<styleSheet xmlns="${NS_MAIN}">` +
  '<fonts count="2">' +
  '<font><sz val="11"/><name val="Calibri"/></font>' +
  '<font><b/><sz val="14"/><name val="Calibri"/></font>' +
  '</fonts>' +
  '<fills count="5">' +
  '<fill><patternFill patternType="none"/></fill>' +
  '<fill><patternFill patternType="gray125"/></fill>' +
  '<fill><patternFill patternType="solid"><fgColor rgb="FF1F4E79"/><bgColor indexed="64"/></patternFill></fill>' +
  // 3、4 号位留给「画不出来的那两件」：0/1/2 那三件是 Excel 出厂就有的，不能挪。
  '<fill><patternFill patternType="none"/></fill>' +
  '<fill><patternFill patternType="darkTrellis"><fgColor rgb="FFFF0000"/><bgColor indexed="64"/></patternFill></fill>' +
  '</fills>' +
  '<borders count="2">' +
  '<border><left/><right/><top/><bottom/><diagonal/></border>' +
  // 斜线这一枚必须把线型写在 <diagonal> 元素上（不是只靠 border@diagonalUp）：
  // excelize 的 extractBorders 对每一边都要求 line.Style 非空才产出一条边框，
  // 而本机 Go 侧的夹具是直接造 Style 结构体（styles_test.go:192），从来不知道有这个要求——
  // 只写属性的话这份夹具根本触发不了那条警告，页面上「画不出来必须点名」这一族就没人跑过。
  '<border diagonalUp="1"><left/><right/><top/><bottom/><diagonal style="thin"/></border>' +
  '</borders>' +
  '<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>' +
  '<cellXfs count="5">' +
  '<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>' +
  '<xf numFmtId="0" fontId="1" fillId="0" borderId="0" xfId="0" applyFont="1"/>' +
  '<xf numFmtId="0" fontId="0" fillId="2" borderId="0" xfId="0" applyFill="1"/>' +
  '<xf numFmtId="0" fontId="0" fillId="0" borderId="1" xfId="0" applyBorder="1"/>' +
  '<xf numFmtId="0" fontId="0" fillId="4" borderId="0" xfId="0" applyFill="1"/>' +
  '</cellXfs>' +
  '<cellStyles count="1"><cellStyle name="常规" xfId="0" builtinId="0"/></cellStyles>' +
  '</styleSheet>';

/** 一张表的 worksheet.xml。
 *  元素次序按 CT_Worksheet 的 sequence（sheetViews 在 cols/sheetData 之前，mergeCells 在后）：
 *  excelize 读得宽松，但夹具写歪了的话，「预览读不出」就有了第二个可能的原因。 */
function sheetXML(sh) {
  const cols = (sh.cols || []).map((c) =>
    `<col min="${c.min}" max="${c.max}" width="${c.width}" customWidth="1"/>`).join('');
  const heights = {};
  const hidden = {};
  const levels = {};
  (sh.rows || []).forEach((r) => {
    if (r.height) heights[r.num] = r.height;
    if (r.hidden) hidden[r.num] = true;
    if (r.outline) levels[r.num] = r.outline;
  });
  // 按行号分组 cells：写侧必须一行一个 <row>，且行号升序（乱序会让 excelize 的迭代趟数与行号错位，
  // 而 model.go 正是拿「迭代趟数」当 Excel 行号用的——错位的症状是 A3 画在第 2 道上）。
  const byRow = new Map();
  (sh.cells || []).forEach((c) => {
    const m = /^([A-Z]+)(\d+)$/.exec(c.ref);
    if (!m) throw new Error('夹具的单元格坐标不合法: ' + c.ref);
    const rn = Number(m[2]);
    if (!byRow.has(rn)) byRow.set(rn, []);
    byRow.get(rn).push(c);
  });
  const rowNums = Array.from(byRow.keys()).sort((a, b) => a - b);
  const rows = rowNums.map((rn) => {
    const cs = byRow.get(rn).sort((a, b) => a.ref < b.ref ? -1 : 1).map((c) => {
      const s = c.s ? ` s="${Number(c.s)}"` : '';
      if (c.num !== undefined) return `<c r="${c.ref}"${s}><v>${Number(c.num)}</v></c>`;
      return `<c r="${c.ref}"${s} t="inlineStr"><is><t xml:space="preserve">${xmlAttr(c.text)}</t></is></c>`;
    }).join('');
    const at = [];
    if (heights[rn]) at.push(`ht="${heights[rn]}"`, 'customHeight="1"');
    if (hidden[rn]) at.push('hidden="1"');
    // 层级只写文件里真写了的那一枚：Excel 出厂的行没有 outlineLevel 属性，
    // 而「没属性」与「属性=0」在读侧是同一件事（excelize 的 SetRowOutlineLevel 干脆拒绝写 0）。
    if (levels[rn]) at.push(`outlineLevel="${levels[rn]}"`);
    return `<row r="${rn}"${at.length ? ' ' + at.join(' ') : ''}>${cs}</row>`;
  }).join('');

  const pane = sh.freeze
    ? `<pane xSplit="${sh.freeze.cols}" ySplit="${sh.freeze.rows}" topLeftCell="${sh.freeze.topLeft}" activePane="bottomRight" state="frozen"/>`
    : '';
  const merges = (sh.merges || []).map((r) => `<mergeCell ref="${r}"/>`).join('');
  return XML_HEAD +
    `<worksheet xmlns="${NS_MAIN}" xmlns:r="${NS_REL}">` +
    // 折叠方向住在 sheetPr/outlinePr@summaryBelow，且 <sheetPr> 必须排在 <sheetViews> 之前
    // （CT_Worksheet 的 sequence）。写成 <worksheet> 的直接子元素会被 excelize 静默丢掉——
    // 本机实测：那样 GetSheetProps 回 nil，页面照缺省的「汇总在下」画，钮就落在错的行上。
    (sh.summaryBelow === false ? '<sheetPr><outlinePr summaryBelow="0"/></sheetPr>' : '') +
    `<sheetViews><sheetView${sh.first ? ' tabSelected="1"' : ''} workbookViewId="0">${pane}</sheetView></sheetViews>` +
    `<sheetFormatPr defaultColWidth="${DEFAULT_COL_CHARS}" defaultRowHeight="${DEFAULT_ROW_PT}"/>` +
    (cols ? `<cols>${cols}</cols>` : '') +
    `<sheetData>${rows}</sheetData>` +
    (merges ? `<mergeCells count="${(sh.merges || []).length}">${merges}</mergeCells>` : '') +
    '</worksheet>';
}

/** 主题表（xl/theme/theme1.xml）：颜色一律要走它才解得出来。
 *  excelize 的 getThemeColor 在包里没有这一份时，对 rgb、主题号、遗留索引**三种写法都回空串**
 *  （不是只回主题色），于是整份工作簿一格底色都没有——而这一族自己的 Go 夹具是 NewFile()+SaveAs
 *  造出来的，出厂就带主题表，从来不知道有这道前提（与斜线边框那条同一个坑）。
 *  形状照 excelize 自己那份模板（templates.go:873）抄：根元素只声明 xmlns:a，没有 xmlns:r。
 *  fmtScheme 留空：色值只从 clrScheme 取，而这一层只判「解出来是不是那一个色」。 */
const THEME_XML = XML_HEAD +
  '<a:theme xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" name="Office Theme">' +
  '<a:themeElements><a:clrScheme name="Office">' +
  '<a:dk1><a:sysClr val="windowText" lastClr="000000"/></a:dk1>' +
  '<a:lt1><a:sysClr val="window" lastClr="FFFFFF"/></a:lt1>' +
  '<a:dk2><a:srgbClr val="44546A"/></a:dk2><a:lt2><a:srgbClr val="E7E6E6"/></a:lt2>' +
  '<a:accent1><a:srgbClr val="5B9BD5"/></a:accent1><a:accent2><a:srgbClr val="ED7D31"/></a:accent2>' +
  '<a:accent3><a:srgbClr val="A5A5A5"/></a:accent3><a:accent4><a:srgbClr val="FFC000"/></a:accent4>' +
  '<a:accent5><a:srgbClr val="4472C4"/></a:accent5><a:accent6><a:srgbClr val="70AD47"/></a:accent6>' +
  '<a:hlink><a:srgbClr val="0563C1"/></a:hlink><a:folHlink><a:srgbClr val="954F72"/></a:folHlink>' +
  '</a:clrScheme></a:themeElements></a:theme>';

/**
 * 造一份 xlsx。
 * @param {{name:string, state?:string, cols?:{min:number,max:number,width:number}[], rows?:{num:number, height?:number, hidden?:boolean, outline?:number}[], summaryBelow?:boolean, freeze?:{rows:number, cols:number, topLeft:string}, merges?:string[], cells:{ref:string, text?:string, num?:number, s?:number}[]}[]} sheets 逐张表
 * @returns {Buffer}
 */
function makeXlsx(sheets) {
  const list = sheets || [];
  const wbSheets = list.map((sh, i) =>
    `<sheet name="${xmlAttr(sh.name)}" sheetId="${i + 1}"` +
    (sh.state === 'hidden' ? ' state="hidden"' : '') +
    ` r:id="rId${i + 1}"/>`).join('');
  const wbRels = list.map((sh, i) =>
    `<Relationship Id="rId${i + 1}" Type="${T}/worksheet" Target="worksheets/sheet${i + 1}.xml"/>`).join('');
  const ct = list.map((sh, i) =>
    `<Override PartName="/xl/worksheets/sheet${i + 1}.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>`).join('');

  return packZip([
    ['[Content_Types].xml', XML_HEAD +
      '<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">' +
      '<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>' +
      '<Default Extension="xml" ContentType="application/xml"/>' +
      '<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>' +
      ct +
      '<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>' +
      '<Override PartName="/xl/theme/theme1.xml" ContentType="application/vnd.openxmlformats-officedocument.theme+xml"/>' +
      '</Types>'],
    ['_rels/.rels', XML_HEAD +
      `<Relationships xmlns="${NS_PKGREL}">` +
      `<Relationship Id="rId1" Type="${T}/officeDocument" Target="xl/workbook.xml"/>` +
      '</Relationships>'],
    ['xl/workbook.xml', XML_HEAD +
      `<workbook xmlns="${NS_MAIN}" xmlns:r="${NS_REL}"><sheets>${wbSheets}</sheets></workbook>`],
    ['xl/_rels/workbook.xml.rels', XML_HEAD +
      `<Relationships xmlns="${NS_PKGREL}">${wbRels}` +
      `<Relationship Id="rIdStyles" Type="${T}/styles" Target="styles.xml"/>` +
      `<Relationship Id="rIdTheme" Type="${T}/theme" Target="theme/theme1.xml"/>` +
      '</Relationships>'],
    ['xl/styles.xml', STYLES_XML],
    ['xl/theme/theme1.xml', THEME_XML],
  ].concat(list.map((sh, i) => [`xl/worksheets/sheet${i + 1}.xml`, sheetXML(Object.assign({ first: i === 0 }, sh))])));
}

// ── 这份夹具就是断言的起点：verify 脚本按同一个 spec 算期望值，不复述数字 ──
//
// 三张表各管一件事：
//   工资表  列宽/行高/底色/加粗/合并/冻结/隐藏行的正主，外带两件画不出来的衣服；
//   隐藏表  文件里 state="hidden"——按裁定它照样画上纸，但左边那一列要说出它为什么不该出现；
//   空表    一个格都没有：预览得给出「一张表」而不是「没有这张表」（名单少一行是假读数）。
const GRID_FIXTURE = [
  {
    name: '工资表',
    cols: [{ min: 1, max: 1, width: 8 }, { min: 2, max: 2, width: 42 }, { min: 3, max: 3, width: 12 }],
    rows: [{ num: 1, height: 30 }, { num: 3, hidden: true }, { num: 4, height: 20 }],
    freeze: { rows: 1, cols: 1, topLeft: 'B2' },
    merges: ['A4:B4'],
    cells: [
      { ref: 'A1', text: '姓名', s: 1 },
      { ref: 'B1', text: '这一列在文件里写了 42 个字符', s: 1 },
      { ref: 'C1', text: '金额' },
      { ref: 'A2', text: '甲' },
      { ref: 'B2', text: '这格在文件里设了底色', s: 2 },
      { ref: 'C2', num: 1234 },
      { ref: 'A3', text: '这一行在文件里被隐藏' },
      { ref: 'A4', text: '合并区从这里开始' },
      { ref: 'C5', text: '斜线边框', s: 3 },
      { ref: 'A6', text: '图案填充', s: 4 },
    ],
  },
  { name: '隐藏表', state: 'hidden', cells: [{ ref: 'A1', text: '这张表在文件里是隐藏的' }] },
  { name: '空表', cells: [] },
];

// 这份夹具在 suite 里用的文件名。造它的那一段和断言它的那一段共用这一处：
// 抄两份的后果是「双击的那一行不存在」，而红点落在时序上，看不出是名字分叉了。
const E2E_FILE_NAME = 'layout_grid.xlsx';

module.exports = { makeXlsx, GRID_FIXTURE, DEFAULT_COL_CHARS, DEFAULT_ROW_PT, E2E_FILE_NAME };

// 直接执行时把夹具落进命令行给的目录（套件脚本用它造 .xlsx）。
if (require.main === module) {
  const fs = require('fs');
  const path = require('path');
  const out = process.argv[2];
  if (!out) { console.error('用法: node make_xlsx.js <输出路径>'); process.exit(2); }
  fs.writeFileSync(out, makeXlsx(GRID_FIXTURE));
  console.log('[fixture] xlsx 已写出: ' + path.resolve(out));
}
