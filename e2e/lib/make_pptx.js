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

const { packZip, xmlAttr } = require('./zip');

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

/** 文字层：一枚 run，字号/加粗/颜色都写在 rPr 上（夹具只需要一条判据链）。 */
function txBody(sh) {
  if (!sh.text) return '';
  const at = [];
  if (sh.sz) at.push(`sz="${Math.round(sh.sz * 100)}"`);
  if (sh.bold) at.push('b="1"');
  const clr = sh.color ? `<a:solidFill><a:srgbClr val="${xmlAttr(sh.color)}"/></a:solidFill>` : '';
  const rPr = at.length || clr ? `<a:rPr lang="zh-CN" dirty="0"${at.join(' ') ? ' ' + at.join(' ') : ''}>${clr}</a:rPr>` : '';
  return '<p:txBody><a:bodyPr rot0="0"/><a:lstStyle/>' +
    `<a:p><a:r>${rPr}<a:t>${xmlAttr(sh.text)}</a:t></a:r></a:p></p:txBody>`;
}

function slideXML(sl) {
  let id = 1;
  const shapes = (sl.shapes || []).map((sh) => {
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

/**
 * 造一份 pptx。
 * @param {{canvasPt:[number,number], slides:{skipInShow?:boolean, shapes:{name:string, x?:number, y?:number, w?:number, h?:number, rot?:number, geom?:string, fill?:string, line?:string, lineW?:number, text?:string, sz?:number, bold?:boolean, color?:string, ph?:string, noXfrm?:boolean}[]}[]}[]}} deck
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

  return packZip([
    ['[Content_Types].xml', XML_HEAD +
      '<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">' +
      '<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>' +
      '<Default Extension="xml" ContentType="application/xml"/>' +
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
  ].concat(slides.map((sl, i) => [`ppt/slides/slide${i + 1}.xml`, slideXML(sl)])));
}

// ── 这份夹具就是断言的起点 ──
//
// 四枚形状各管一条：
//   标题（带 ph="title"）  位置/尺寸/底色/描边/字号/加粗一次占全，而且是左边那一栏要显示的标题；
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

// 与 make_xlsx.js 同一个理由：这一份的名字由造它和断言它两段共用，不在两处各抄一遍。
const E2E_FILE_NAME = 'layout_deck.pptx';

module.exports = { makePptx, DECK_FIXTURE, EMU_PER_PT, E2E_FILE_NAME };

// 直接执行时把夹具落进命令行给的目录（套件脚本用它造 .pptx）。
if (require.main === module) {
  const fs = require('fs');
  const path = require('path');
  const out = process.argv[2];
  if (!out) { console.error('用法: node make_pptx.js <输出路径>'); process.exit(2); }
  fs.writeFileSync(out, makePptx(DECK_FIXTURE));
  console.log('[fixture] pptx 已写出: ' + path.resolve(out));
}
