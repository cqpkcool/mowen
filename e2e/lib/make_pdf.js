// e2e 夹具：在内存里造一份**真字节**的 .pdf（零依赖，交叉表自己写）。
//
// 为什么自己写而不是抄一份现成 PDF 进仓库：断言要的期望值（几页、每页多大、哪一个词命中几回、
// 整篇几个字）必须与文件内容同源。抄进来的那份只能靠人读一遍再复述进 verify 脚本，
// 复述就是第二把尺子——换一份文件时人忘了改期望值，红点会落在时序上而不是算错上。
// 与 make_docx.js / make_xlsx.js / make_pptx.js 同一条理由。
//
// 形状刻意留了三处「不平」，每一处都对应一条只有真几何才抓得住的判据：
//   · 页尺寸混合（六张竖 A4 + 中间一张横的）——纸宽比例、以及 fit 取的是**最宽那一页**，
//     全同尺寸的文件量不出这一条（比例恒为 1）；
//   · 页号与纸面次序一致但由文件里的 data-page 说出——抽掉一页时状态栏报的仍是文件的号；
//   · 每个短语只在指定的那几行出现——查找的命中数因此有唯一一个由 spec 算得出的答案；
//   · 第 3 页有一行被切成两条 run、某个词正好骑在那道 span 边界上——中文 PDF 一个字一枚 span，
//     查找必须能跨节点，这一处形状就是给那条口径准备的唯一可走路径（见那行 splitAt 的注释）。
//
// 写法：Type1 的 Helvetica（Base14，PDF.js 自带度量，不需要嵌字体）＋未压缩的 content stream。
// 正文全用 ASCII：Base14 那十四枚字体没有中文字表，写进去只会得到空白页，
// 而「空白页」与「渲染器坏了」在这台机器上长得一模一样，抓不出差别。
//
// 单位：页面尺寸用 PDF 的用户空间单位（1/72 英寸，也就是点）。spec 里的 y 是**离纸顶的基线距离**
// （读起来像版式），落文件时换成 PDF 的离纸底坐标。

const E2E_FILE_NAME = 'e2e-preview.pdf';

// 一竖一横混着排：第 2 页是横的（842×595），其余六张是 A4 竖版（595×842）。
const A4 = { w: 595, h: 842 };
const LAND = { w: 842, h: 595 };

const PDF_FIXTURE = {
  pages: [
    { w: A4.w, h: A4.h, lines: [
      { text: 'PAGE ONE OVERVIEW', x: 60, y: 90, size: 20 },
      { text: 'TOTAL REVENUE UP 12 percent', x: 60, y: 130, size: 12 },
      { text: 'NOTES AT FOOT ONE', x: 60, y: 160, size: 12 },
    ] },
    { w: LAND.w, h: LAND.h, lines: [
      { text: 'PAGE TWO LANDSCAPE WIDE', x: 60, y: 80, size: 20 },
      { text: 'REVENUE LINE BY LINE', x: 60, y: 120, size: 12 },
      { text: 'CHART MARKS HERE', x: 60, y: 150, size: 12 },
    ] },
    { w: A4.w, h: A4.h, lines: [
      { text: 'PAGE THREE METHODS', x: 60, y: 90, size: 20 },
      { text: 'METHOD ONE AND METHOD TWO', x: 60, y: 130, size: 12 },
      { text: 'APPENDIX NOT YET', x: 60, y: 160, size: 12 },
      // 这一行被切成**两条 run**发（在第 8 个字处断，下半条的基线往下挪 3.2pt）：
      // 同一枚 BT/ET 里紧挨着的字符会被 PDF.js 合成一条文字项（实测：逐字发但基线不动时，
      // 一整行只出一枚 span，跨节点那条口径根本走不到），基线差过 0.25×字号才把它分成两条。
      // 真中文 PDF 就是这种形状（本机一份 21 页样本：590 枚 span/页，绝大多数一枚一个字）。
      // 断点刻意落在 GLYPH 这个词中间——查找要跨节点，就得有一个词正好骑在边界上。
      { text: 'SPLIT GLYPH MARKER', x: 60, y: 190, size: 12, splitAt: 8 },
    ] },
    { w: A4.w, h: A4.h, lines: [
      { text: 'PAGE FOUR RESULTS', x: 60, y: 90, size: 20 },
      { text: 'REVENUE PEAKED IN JUNE', x: 60, y: 130, size: 12 },
      { text: 'RESULTS READ OUT', x: 60, y: 160, size: 12 },
    ] },
    { w: A4.w, h: A4.h, lines: [
      { text: 'PAGE FIVE DISCUSSION', x: 60, y: 90, size: 20 },
      { text: 'DISCUSSION ITEM ALPHA', x: 60, y: 130, size: 12 },
      { text: 'DISCUSSION ITEM BETA', x: 60, y: 160, size: 12 },
    ] },
    { w: A4.w, h: A4.h, lines: [
      { text: 'PAGE SIX MARKER ZEBRA', x: 60, y: 90, size: 20 },
      { text: 'ZEBRA CROSSING POINTS', x: 60, y: 130, size: 12 },
      { text: 'SIXTH PAGE CLOSE LINE', x: 60, y: 160, size: 12 },
    ] },
    { w: A4.w, h: A4.h, lines: [
      { text: 'PAGE SEVEN TAIL', x: 60, y: 90, size: 20 },
      { text: 'SEVEN IS THE LAST PAGE', x: 60, y: 130, size: 12 },
      { text: 'THANKS FOR READING', x: 60, y: 160, size: 12 },
    ] },
  ],
};

// ─────────────────────── 期望值：全部从上面那份 spec 现算，verify 脚本只 require 这两个函数 ───────────────────────

/** 整篇的字数，按 08g 那条计数口径（CJK 逐字、其余按非空白串算一词）。
 *  夹具全 ASCII，所以对这一份而言它就等于「空白分开的词数」——正因为如此，
 *  纸上文字层只要少建一页，这个数就会对不上（口径 ③ 的牙）。 */
function expectedWordCount(spec) {
  let n = 0;
  for (const pg of spec.pages) {
    for (const ln of pg.lines) n += String(ln.text).trim().split(/\s+/).filter(Boolean).length;
  }
  return n;
}

/** 某一串词在整篇里命中几回（大小写不敏感，与 fmFindRun 同一条口径）。
 *  按「行」数而不是按整篇字符串数：查找的描痕是一条条文字节点包的，命中数的单位就是行里的出现次数。 */
function expectedHits(spec, needle) {
  const q = String(needle).toLowerCase();
  let n = 0;
  for (const pg of spec.pages) {
    for (const ln of pg.lines) {
      const s = String(ln.text).toLowerCase();
      let at = s.indexOf(q);
      while (at >= 0) { n++; at = s.indexOf(q, at + q.length); }
    }
  }
  return n;
}

/** 某一串词的每一处命中落在**第几页**（1 起，按文档顺序，与页面上描痕的顺序同源）。
 *  查找跳转那两格判的是「跳到的那一枚盒子」，而盒子的号只能由文件自己说——
 *  拿状态栏读数当期望值会把「读数按视觉位置算」这条正确行为判成缺陷。 */
function hitPagesOf(spec, needle) {
  const q = String(needle).toLowerCase();
  const out = [];
  spec.pages.forEach((pg, i) => {
    for (const ln of pg.lines) {
      const s = String(ln.text).toLowerCase();
      let at = s.indexOf(q);
      while (at >= 0) { out.push(i + 1); at = s.indexOf(q, at + q.length); }
    }
  });
  return out;
}

/** 第 i 页（0 起）的第一行文字——选中复制那一格用它当靶子。 */
function firstLineOf(spec, i) {
  return String(spec.pages[i].lines[0].text);
}

// ─────────────────────── 写文件 ───────────────────────

// 对象编号：1 目录、2 页树、3 字体；第 i 页的页对象 4+2i、它的内容流 5+2i。
const pageObjId = (i) => 4 + i * 2;
const streamObjId = (i) => 5 + i * 2;

/** PDF 字符串字面量的转义：只认括号与反斜杠那三枚（正文全 ASCII，不会再有别的）。 */
function esc(s) {
  return String(s).replace(/([\\()])/g, '\\$1');
}

/** 一行发成 content stream 操作。默认一条 BT/ET；splitAt 那一条在同一行里切成两条 run。
 *  切法用的是 `0 -3.2 Td`（在同一个 BT 里把基线往下挪 3.2pt，水平位置就接在前半条的尾巴上）：
 *  横向零间隙 ⇒ PDF.js 不会往中间塞一枚假空格，纵向差过 0.25×字号 ⇒ 它把这两半 flush 成两条文字项、
 *  文字层里两枚 span，top 各差 0.38%（同一行的抖动那一条门槛收得住）。
 *  换成两条 BT/ET 试过：位置一重置，PDF.js 就在中间补一个空格，'GLYPH' 被劈成 'GL ' + 'YPH'，
 *  夹具于是测的是「跨空格匹配」而不是「跨节点匹配」——错的那一条。 */
function lineOps(pg, ln) {
  const y = pg.h - ln.y;
  if (ln.splitAt == null) {
    return `BT /F1 ${ln.size} Tf 1 0 0 1 ${ln.x} ${y} Tm (${esc(ln.text)}) Tj ET`;
  }
  const a = String(ln.text).slice(0, ln.splitAt), b = String(ln.text).slice(ln.splitAt);
  return `BT /F1 ${ln.size} Tf 1 0 0 1 ${ln.x} ${y} Tm (${esc(a)}) Tj 0 -3.2 Td (${esc(b)}) Tj ET`;
}

/** 一页的 content stream：每行一组 BT/Tf/Tm/Tj/ET。
 *  Tm 给的是「离纸底」的基线坐标，spec 写的是「离纸顶」，这里换算一次（唯一的换算处）。 */
function pageContent(pg) {
  return pg.lines.map((ln) => lineOps(pg, ln)).join('\n') + '\n';
}

/** 造出 spec 那本文件的字节。返回 Buffer（latin1：每一个字符就是一个字节，偏移量才算得准）。 */
function makePdf(spec) {
  const n = spec.pages.length;
  const bodies = {}; // 对象号 → 该对象的字典串
  const streams = {}; // 对象号 → 内容流正文
  bodies[1] = '<< /Type /Catalog /Pages 2 0 R >>';
  bodies[2] = `<< /Type /Pages /Count ${n} /Kids [${spec.pages.map((_, i) => `${pageObjId(i)} 0 R`).join(' ')}] >>`;
  bodies[3] = '<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>';
  spec.pages.forEach((pg, i) => {
    bodies[pageObjId(i)] = '<< /Type /Page /Parent 2 0 R'
      + ` /MediaBox [0 0 ${pg.w} ${pg.h}]`
      + ' /Resources << /Font << /F1 3 0 R >> >>'
      + ` /Contents ${streamObjId(i)} 0 R >>`;
    streams[streamObjId(i)] = pageContent(pg);
  });

  const lastId = streamObjId(n - 1);
  let out = '%PDF-1.7\n%\xE2\xE3\xCF\xD3\n'; // 头 + 一行二进制注释（让工具别把它当纯文本）
  const offset = {}; // 对象号 → 它「n 0 obj」开头的字节偏移
  for (let id = 1; id <= lastId; id++) {
    offset[id] = Buffer.byteLength(out, 'latin1');
    if (streams[id] != null) {
      const len = Buffer.byteLength(streams[id], 'latin1');
      out += `${id} 0 obj\n<< /Length ${len} >>\nstream\n${streams[id]}endstream\nendobj\n`;
    } else {
      out += `${id} 0 obj\n${bodies[id]}\nendobj\n`;
    }
  }

  // 交叉表：条目必须**恰好 20 字节**（10 位偏移 + 空格 + 5 位版本 + 空格 + 类型 + 两个字节行尾），
  // 少一个字节，PDF.js 就按错的偏移去回读对象，症状是「这份 PDF 打不开」而不是「差一位」。
  const xrefAt = Buffer.byteLength(out, 'latin1');
  const row = (off, type) => `${String(off).padStart(10, '0')} 00000 ${type} \n`;
  out += `xref\n0 ${lastId + 1}\n` + row(0, 'f');
  for (let id = 1; id <= lastId; id++) out += row(offset[id], 'n');
  out += `trailer\n<< /Size ${lastId + 1} /Root 1 0 R >>\nstartxref\n${xrefAt}\n%%EOF\n`;
  return Buffer.from(out, 'latin1');
}

module.exports = {
  E2E_FILE_NAME,
  PDF_FIXTURE,
  makePdf,
  expectedWordCount,
  expectedHits,
  hitPagesOf,
  firstLineOf,
};
