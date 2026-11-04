// e2e 夹具：在内存里造一份最小可用的 .pptx（零依赖，打包走 e2e/lib/zip.js）。
//
// 与另两份夹具同一条理由：断言要的是「这一枚形状在文件里写着离画布左上角 60 磅、宽 600 磅」
// 这个已知起点，所以形状的位置与尺寸全部由这份 spec 说出，verify 脚本从同一个 spec 算期望值。
//
// 只写 slideproc 真正会去问的几样：presentation.xml 的 sldIdLst/sldSz 与它的关系表、
// 每张幻灯片的 spTree（sp 的 nvSpPr/spPr/txBody）。
//
// 刻意**不写**版式（slideLayout）、母版（slideMaster）与主题（theme）：那三层各自的继承链
// 已经由 Go 侧的夹具逐层判过（slideproc/fixture_test.go 会造出「本张没写、版式写了、母版写了」
// 三种形状）。这份夹具只留「本张自己写下的事实」，于是它同时验到另一件事——
// 读不到版式时预览不许静默补一个底色，而是把「背景色在链上读不到」点名出来。
//
// 单位：spec 用磅（与画布、版面框同一个刻度），落文件时按 12700 EMU = 1 磅换算；
// 字号用 DrawingML 的百分之一磅（sz="2800" = 28 磅），与 docx 的半磅写法差一倍。

const { packZip, xmlAttr, crc32 } = require('./zip');

const zlib = require('zlib');

/** 包里那张图的名字：Content_Types 的 png 缺省、slide rels 的 Target 与媒体条目三处共用一个名字，
 *  免得三处各抄一遍抄出不一致——不一致的症状是读侧取不到字节，页面上变成「图片（读不到）」。 */
const PIC_PART = 'image1.png';

/** 一段 PNG 块：长度 + 类型 + 数据 + CRC32（CRC 覆盖类型与数据，不含长度）。 */
function pngChunk(type, data) {
  const len = Buffer.alloc(4);
  len.writeUInt32BE(data.length, 0);
  const body = Buffer.concat([Buffer.from(type, 'latin1'), data]);
  const crc = Buffer.alloc(4);
  crc.writeUInt32BE(crc32(body) >>> 0, 0);
  return Buffer.concat([len, body, crc]);
}

/** 一枚真的 1×1 PNG（红像素、8 位 RGBA）。字节由 zlib 现压、CRC 现算，不是手抄的 base64——
 *  抄错一个字节的话浏览器只会显示「图裂了」，而读侧的判据照旧全绿。 */
const PNG1 = (() => {
  const sig = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(1, 0);
  ihdr.writeUInt32BE(1, 4);
  ihdr[8] = 8;
  ihdr[9] = 6;
  const idat = zlib.deflateSync(Buffer.from([0, 255, 0, 0, 255]));
  return Buffer.concat([sig, pngChunk('IHDR', ihdr), pngChunk('IDAT', idat), pngChunk('IEND', Buffer.alloc(0))]);
})();

const EMU_PER_PT = 12700;
const ROT_PER_DEG = 60000;
const NS_A = 'http://schemas.openxmlformats.org/drawingml/2006/main';
const NS_P = 'http://schemas.openxmlformats.org/presentationml/2006/main';
const NS_R = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships';
const NS_PKGREL = 'http://schemas.openxmlformats.org/package/2006/relationships';
const T = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships';
const XML_HEAD = '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>';

const emu = (pt) => Math.round(Number(pt) * EMU_PER_PT);

/** 一枚形状的 spPr：版面框 + 轮廓 + 底色 + 描边。
 *  元素次序按 CT_ShapeProperties 的 sequence（xfrm → 几何 → 填充 → 描边）。 */
function spPr(sh) {
  if (sh.noXfrm) {
    // 整枚没有版面框：继承链上也读不到时，slideproc 该把它点名而不是画在原点——
    // 画在原点会多出一枚叠在左上角的形状，那比少一枚难查得多。
    return '<p:spPr><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></p:spPr>';
  }
  const rot = sh.rot ? ` rot="${Math.round(sh.rot * ROT_PER_DEG)}"` : '';
  const off = `<a:off x="${emu(sh.x)}" y="${emu(sh.y)}"/>`;
  const ext = `<a:ext cx="${emu(sh.w)}" cy="${emu(sh.h)}"/>`;
  const parts = [`<a:xfrm${rot}>${off}${ext}</a:xfrm>`,
    `<a:prstGeom prst="${sh.geom || 'rect'}"><a:avLst/></a:prstGeom>`];
  if (sh.fill) parts.push(`<a:solidFill><a:srgbClr val="${xmlAttr(sh.fill)}"/></a:solidFill>`);
  if (sh.line) {
    parts.push(`<a:ln w="${emu(sh.lineW || 1)}"><a:solidFill><a:srgbClr val="${xmlAttr(sh.line)}"/></a:solidFill></a:ln>`);
  }
  return '<p:spPr>' + parts.join('') + '</p:spPr>';
}

/** 一段的 a:pPr：algn 是属性，lnSpc 是子元素，次序按 CT_TextParagraphProperties 的 sequence。
 *  只写 spec 里真给了的那几档——缺省一段就是"这一层什么都没写"，跟着继承链走，
 *  那正是办公窗'开始'那一页要对账的缺席形状（回显与控件都得说得出"文件里没写"）。 */
function pPr(p) {
  const at = [];
  if (p.align) at.push(`algn="${p.align}"`);
  const kids = [];
  if (p.linePct) kids.push(`<a:lnSpc><a:spcPct val="${Math.round(p.linePct * 1000)}"/></a:lnSpc>`);
  if (p.spcBef) kids.push(`<a:spcBef><a:spcPts val="${Math.round(p.spcBef * 100)}"/></a:spcBef>`);
  if (!at.length && !kids.length) return '';
  return `<a:pPr${at.length ? ' ' + at.join(' ') : ''}>${kids.join('')}</a:pPr>`;
}

/** 一段文字：pPr + 一枚 run（字号/加粗/颜色在 rPr 上）。
 *  与旧的单段写法同一形状，只是把"这段是什么样子"从形状那一层搬到段自己那一层——
 *  办公窗'开始'那一页读写的主语就是**一段**，一枚形状里必须能有几段各自不同，
 *  否则页面上"点第一段读到 28、点第二段还读到 28"那种常量写法永远抓不到。 */
function paraXML(p) {
  const at = [];
  if (p.sz) at.push(`sz="${Math.round(p.sz * 100)}"`);
  if (p.bold) at.push('b="1"');
  if (p.ital) at.push('i="1"');
  const clr = p.color ? `<a:solidFill><a:srgbClr val="${xmlAttr(p.color)}"/></a:solidFill>` : '';
  const rPr = at.length || clr
    ? `<a:rPr lang="zh-CN" dirty="0"${at.length ? ' ' + at.join(' ') : ''}>${clr}</a:rPr>` : '';
  return `<a:p>${pPr(p)}<a:r>${rPr}<a:t>${xmlAttr(p.text)}</a:t></a:r></a:p>`;
}

/** 文字层。一段（sh.text）与多段（sh.paras）两种写法都收：旧那三枚形状各占一条判据，
 *  不必跟着搬；新那枚占的是"一段一段各自不同"这一条。 */
function txBody(sh) {
  const list = sh.paras && sh.paras.length ? sh.paras
    : (sh.text ? [{ text: sh.text, sz: sh.sz, bold: sh.bold, color: sh.color }] : null);
  if (!list) return '';
  return '<p:txBody><a:bodyPr rot0="0"/><a:lstStyle/>' +
    list.map(paraXML).join('') + '</p:txBody>';
}

/** 这张幻灯片里那张图的引用关系号：夹具每页最多一枚图，所以定死 rId1（与 slideRelsXML 写的那条同源）。 */
const PIC_REL = 'rId1';

/** 一枚 p:pic：引用住在 <a:blip r:embed>，版面框照 p:sp 的写法住在 <p:spPr> 里。
 *  这条是 rot 缺陷的现行形状——真稿子里 12 枚 rot≠0 有 3 枚就是 p:pic。 */
function picXML(id, sh) {
  return '<p:pic>' +
    `<p:nvPicPr><p:cNvPr id="${id}" name="${xmlAttr(sh.name || '')}"/>` +
    '<p:cNvPicPr><a:picLocks noChangeAspect="1"/></p:cNvPicPr><p:nvPr/></p:nvPicPr>' +
    `<p:blipFill><a:blip r:embed="${PIC_REL}"/><a:stretch><a:fillRect/></a:stretch></p:blipFill>` +
    spPr(sh) + '</p:pic>';
}

/** 图框那一族（表格与画不出的占位框）的版面框：它与 p:graphicFrame **同级**（真文件写 <p:xfrm>），
 *  不在 <p:spPr> 里。写成 p:sp 那种住处的话读侧取不到版面框，症状是整张表格凭空消失。 */
function frameXML(id, sh, inner) {
  const rot = sh.rot ? ` rot="${Math.round(sh.rot * ROT_PER_DEG)}"` : '';
  const xfrm = `<p:xfrm${rot}><a:off x="${emu(sh.x)}" y="${emu(sh.y)}"/>` +
    `<a:ext cx="${emu(sh.w)}" cy="${emu(sh.h)}"/></p:xfrm>`;
  return '<p:graphicFrame>' +
    `<p:nvGraphicFramePr><p:cNvPr id="${id}" name="${xmlAttr(sh.name || '')}"/>` +
    '<p:cNvGraphicFramePr><a:graphicFrameLocks noGrp="1"/></p:cNvGraphicFramePr><p:nvPr/></p:nvGraphicFramePr>' +
    xfrm + `<a:graphic><a:graphicData uri="${xmlAttr(sh.uri)}">${inner}</a:graphicData></a:graphic></p:graphicFrame>`;
}

/** 一张 a:tbl：元素次序照 CT_Table（tblPr → tblGrid → 行），写反了真 Office 会判这份包损坏。 */
function tblXML(sh) {
  const cols = sh.cols.map((w) => `<a:gridCol w="${emu(w)}"/>`).join('');
  const rows = sh.rows.map((row) => '<a:tr h="' + emu(sh.rowPt || 20) + '">' +
    row.map((c) => '<a:tc><a:txBody><a:bodyPr/><a:lstStyle/><a:p><a:r>' +
      '<a:rPr lang="zh-CN" dirty="0"/><a:t>' + xmlAttr(c.text) + '</a:t></a:r></a:p></a:txBody>' +
      '<a:tcPr/></a:tc>').join('') + '</a:tr>').join('');
  return '<a:tbl><a:tblPr firstRow="1" bandRow="1"/><a:tblGrid>' + cols + '</a:tblGrid>' + rows + '</a:tbl>';
}

/** 一枚 p:cxnSp（连接线）：nv 元素是 p:nvCxnSpPr，版面框与描边仍住在 <p:spPr>，而且**没有 txBody**
 *  ——有了它 contentKind 会改判成 text，画法就不再是那一根线了。 */
function cxnXML(id, sh) {
  return '<p:cxnSp>' +
    `<p:nvCxnSpPr><p:cNvPr id="${id}" name="${xmlAttr(sh.name || '')}"/><p:cNvCxnSpPr/><p:nvPr/></p:nvCxnSpPr>` +
    spPr(sh) + '</p:cxnSp>';
}

/** 一张幻灯片的 XML：按 kind 分派四种外壳（sp 是缺省）。
 *  rot 走的是各 kind 自己的版面框：sp/pic/cxnSp 在 <p:spPr><a:xfrm rot>，graphicFrame 在 <p:xfrm rot>。 */
function slideXML(sl) {
  let id = 1;
  const shapes = (sl.shapes || []).map((sh) => {
    const kind = sh.kind || 'sp';
    if (kind === 'pic') return picXML(++id, sh);
    if (kind === 'tbl') return frameXML(++id, sh, tblXML(sh));
    if (kind === 'hole') return frameXML(++id, sh, sh.inner || '');
    if (kind === 'line') return cxnXML(++id, sh);
    const ph = sh.ph ? `<p:ph type="${sh.ph}"/>` : '';
    return '<p:sp>' +
      `<p:nvSpPr><p:cNvPr id="${++id}" name="${xmlAttr(sh.name || '')}"/>` +
      `<p:cNvSpPr/>${ph ? `<p:nvPr>${ph}</p:nvPr>` : '<p:nvPr/>'}</p:nvSpPr>` +
      spPr(sh) + txBody(sh) + '</p:sp>';
  }).join('');
  return XML_HEAD +
    `<p:sld xmlns:a="${NS_A}" xmlns:p="${NS_P}" xmlns:r="${NS_R}">` +
    '<p:cSld><p:spTree>' +
    '<p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr>' +
    '<p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/><a:chOff x="0" y="0"/><a:chExt cx="0" cy="0"/></a:xfrm></p:grpSpPr>' +
    shapes +
    '</p:spTree></p:cSld></p:sld>';
}

/** 一张幻灯片的关系表：只在真有图时写，内容是那一条 image 关系（Target 相对 ppt/slides/）。 */
function slideRelsXML(sl) {
  if (!(sl.shapes || []).some((s) => (s.kind || 'sp') === 'pic')) return null;
  return XML_HEAD + `<Relationships xmlns="${NS_PKGREL}">` +
    `<Relationship Id="${PIC_REL}" Type="${T}/image" Target="../media/${PIC_PART}"/>` +
    '</Relationships>';
}

/**
 * 造一份 pptx。
 * @param {{canvasPt:[number,number], slides:{skipInShow?:boolean, shapes:{name:string, x?:number, y?:number, w?:number, h?:number, rot?:number, geom?:string, fill?:string, line?:string, lineW?:number, text?:string, sz?:number, bold?:boolean, color?:string, ph?:string, noXfrm?:boolean, paras?:{text:string, sz?:number, bold?:boolean, ital?:boolean, color?:string, align?:string, linePct?:number, spcBef?:number}[]}[]}[]}[]}} deck
 * @returns {Buffer}
 */
function makePptx(deck) {
  const slides = deck.slides || [];
  const [cw, ch] = deck.canvasPt;
  const ids = slides.map((sl, i) =>
    `<p:sldId id="${255 + i + 1}" r:id="rId${i + 1}"` +
    (sl.skipInShow ? ' show="0"' : '') + '/>').join('');
  const rels = slides.map((sl, i) =>
    `<Relationship Id="rId${i + 1}" Type="${T}/slide" Target="slides/slide${i + 1}.xml"/>`).join('');
  const ct = slides.map((sl, i) =>
    `<Override PartName="/ppt/slides/slide${i + 1}.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/>`).join('');

  const parts = slides.length;
  const hasPic = slides.some((sl) => (sl.shapes || []).some((s) => (s.kind || 'sp') === 'pic'));
  const files = [
    ['[Content_Types].xml', XML_HEAD +
      '<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">' +
      '<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>' +
      '<Default Extension="xml" ContentType="application/xml"/>' +
      // png 那一条只在真有图时写：没媒体却声明了扩展名缺省类型，读侧不受影响，
      // 但这份夹具就再也说不清「包里的这张图是照着文件的引用取出来的」还是「凭空塞的」。
      (hasPic ? '<Default Extension="png" ContentType="image/png"/>' : '') +
      '<Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/>' +
      ct + '</Types>'],
    ['_rels/.rels', XML_HEAD + `<Relationships xmlns="${NS_PKGREL}">` +
      `<Relationship Id="rId1" Type="${T}/officeDocument" Target="ppt/presentation.xml"/>` +
      '</Relationships>'],
    ['ppt/presentation.xml', XML_HEAD +
      `<p:presentation xmlns:a="${NS_A}" xmlns:p="${NS_P}" xmlns:r="${NS_R}">` +
      `<p:sldIdLst>${ids}</p:sldIdLst>` +
      `<p:sldSz cx="${emu(cw)}" cy="${emu(ch)}"/>` +
      '<p:notesMasterIdLst/></p:presentation>'],
    ['ppt/_rels/presentation.xml.rels', XML_HEAD +
      `<Relationships xmlns="${NS_PKGREL}">${rels}</Relationships>`],
  ];
  for (let i = 0; i < parts; i++) {
    files.push([`ppt/slides/slide${i + 1}.xml`, slideXML(slides[i])]);
    const r = slideRelsXML(slides[i]);
    if (r) files.push([`ppt/slides/_rels/slide${i + 1}.xml.rels`, r]);
  }
  // 图字节：一张 1×1 的 PNG（zlib 现压，不是手抄的 base64）。读侧只按引用取包内字节，
  // 于是这一条同时钉住「引用在 rels 里、字节在包里」两样都对得上。
  if (hasPic) files.push([`ppt/media/${PIC_PART}`, PNG1]);
  return packZip(files);
}

// ── 这份夹具就是断言的起点 ──
//
// 五枚形状各管一条：
//   标题（带 ph="title"）  位置/尺寸/底色/描边/字号/加粗一次占全，而且是左边那一栏要显示的标题；
//   两段正文               一枚形状里**两段各自不同**（14 磅不粗深蓝带行距 / 20 磅加粗居中）——
//                          办公窗'开始'那一页的读数主语是一段，只有一段时"每次都读第一段"
//                          与"读点着那一段"看起来一样，第二段的用处就是把常量写法抓出来；
//   圆（ellipse）          预设几何的圆角：CSS 侧唯一画得出的轮廓型；
//   转过 90° 的那枚        旋转——判落点不许用 getBoundingClientRect（外框会随旋转胀开）；
//   没有版面框的那枚       画不出来，但必须在页面上点名（它一个像素都不该出现）。
// 第二张写在放映序里 skipInShow（p:sldId@show="0"）：张名单要有它，还要说清它为什么在放映里不见。
const DECK_FIXTURE = {
  canvasPt: [960, 540],
  slides: [
    {
      shapes: [
        { name: '标题', ph: 'title', x: 60, y: 40, w: 600, h: 80, geom: 'rect',
          fill: 'FFCC00', line: '1F4E79', lineW: 2, text: '这一枚的位置与尺寸由文件说了算',
          sz: 28, bold: true, color: 'FFFFFF' },
        { name: '两段正文', x: 60, y: 260, w: 520, h: 160, geom: 'rect',
          paras: [
            { text: '第一段：14 磅、不粗、深蓝、行距 120%', sz: 14, color: '1F4E79',
              align: 'l', linePct: 120 },
            { text: '第二段：20 磅、加粗、居中', sz: 20, bold: true, align: 'ctr' },
          ] },
        { name: '圆', x: 420, y: 160, w: 120, h: 120, geom: 'ellipse', fill: '1F4E79' },
        { name: '转过 90 度的那条', x: 600, y: 300, w: 160, h: 60, rot: 90, geom: 'rect', fill: 'C00000' },
        { name: '没有版面框的那枚', noXfrm: true, text: '继承链上没写版面框，预览里不该有我' },
      ],
    },
    {
      skipInShow: true,
      shapes: [
        { name: '第二张的正文', x: 100, y: 100, w: 400, h: 100, geom: 'rect',
          fill: '222222', text: '放映时跳过的那一张', sz: 18 },
      ],
    },
  ],
};

// ── rot 那一族：一份四种画法都带旋转的稿子 ──
//
// 为什么单开一份而不往 DECK_FIXTURE 里塞：那一份的形状数与张数是 F／K／M 三组判据的现算基准，
// 混进来会让「夹具动了、判据没动」这种红变成假红。新开一份的话旧那三组一个字不用改。
//
// 六枚形状各钉一条：
//   转过 45° 的图        p:pic 的版面框在 <p:spPr><a:xfrm rot>——病就病在这一支提前 return；
//   转过 30° 的表        p:graphicFrame 的版面框在同级的 <p:xfrm rot>，画法走 tableHTML；
//   转过 60° 的图表      认不出的那一族（uri 尾巴是 chart）→ 占位框也要跟着框斜过来；
//   转过 20° 的线        p:cxnSp：rot 吃在**端点**里（不在 CSS 的 rotate 上），转一遍不转两遍；
//   没转的那张图        反向对照：rot 没写时不许凭空长出一条 transform；
//   没转的那张表        同上，钉的是图框那一族。
// 两张图共用包里同一枚媒体（同一页的 rels 只写一条 rId1，两条引用都指它）——
// 这正是真稿子的常见形状：一张图被摆了两回，字节只有一份。
const DECK_ROT = {
  canvasPt: [960, 540],
  slides: [
    {
      shapes: [
        { kind: 'pic', name: '转过 45 度的图', x: 60, y: 60, w: 200, h: 120, rot: 45 },
        { kind: 'tbl', name: '转过 30 度的表', x: 320, y: 40, w: 260, h: 90, rot: 30,
          uri: 'http://schemas.openxmlformats.org/drawingml/2006/table',
          cols: [130, 130], rowPt: 30,
          rows: [[{ text: '甲' }, { text: '乙' }], [{ text: '丙' }, { text: '丁' }]] },
        { kind: 'hole', name: '转过 60 度的图表', x: 60, y: 260, w: 240, h: 140, rot: 60,
          uri: 'http://schemas.openxmlformats.org/drawingml/2006/chart' },
        { kind: 'line', name: '转过 20 度的线', x: 360, y: 300, w: 300, h: 80, rot: 20,
          geom: 'line', line: 'C00000', lineW: 2 },
        { kind: 'pic', name: '没转的那张图', x: 680, y: 300, w: 120, h: 80 },
        { kind: 'tbl', name: '没转的那张表', x: 620, y: 400, w: 200, h: 60,
          uri: 'http://schemas.openxmlformats.org/drawingml/2006/table',
          cols: [100, 100], rowPt: 30, rows: [[{ text: '戊' }, { text: '己' }]] },
      ],
    },
  ],
};

// rot 那一份的文件名：与 DECK_FIXTURE 同一理由，造它与断言它两段共用一个名字，不在两处各抄一遍。
const E2E_ROT_NAME = 'rot_shapes.pptx';

// 与 make_xlsx.js 同一个理由：这一份的名字由造它和断言它两段共用，不在两处各抄一遍。
const E2E_FILE_NAME = 'layout_deck.pptx';

module.exports = { makePptx, DECK_FIXTURE, DECK_ROT, EMU_PER_PT, E2E_FILE_NAME, E2E_ROT_NAME };

// 直接执行时把夹具落进命令行给的目录（套件脚本用它造 .pptx）。
if (require.main === module) {
  const fs = require('fs');
  const path = require('path');
  const out = process.argv[2];
  if (!out) { console.error('用法: node make_pptx.js <输出路径>'); process.exit(2); }
  fs.writeFileSync(out, makePptx(DECK_FIXTURE));
  console.log('[fixture] pptx 已写出: ' + path.resolve(out));
}
