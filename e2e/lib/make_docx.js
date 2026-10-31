// e2e 夹具：在内存中造一份最小可用的 .docx（不依赖任何第三方 zip 库）。
//
// 为什么自己写打包而不是拷一份现成文件：
//   ① 现成的 docx 都是别人机器上的产物（页眉页脚、样式表、缩略图一应俱全），
//      版式预览要跑分页，用它做断言等于把「21 页排得对不对」也一起钉进来 ——
//      套件一红分不清是编辑工具栏坏了还是那份文档的排版变了。
//   ② 夹具必须由套件自己造：断言要的是「第 2 段是普通正文、且没有加粗」这个**已知起点**，
//      从现成文件里挑一段去猜它现在粗不粗，判据就悬在别人的文件上了。
//
// 打包那一段共用 e2e/lib/zip.js：三种 Office 夹具的 Zip 头只要各写一份就会分叉，
// 而它坏了的症状在三种格式上都一样（读侧只会说「这不是个包」）。
// 内容只放 OOXML 读侧真正要的三条流：[Content_Types].xml、_rels/.rels、word/document.xml。

const { packZip, xmlText, xmlAttr } = require('./zip');

/**
 * 造一份 docx。
 *
 * 段可以写成两种形状：
 *   '一段文字'                          → 普通段落，没有大纲层级
 *   { text, level, style }              → level＝w:outlineLvl（0＝1 级标题…9＝正文文本），
 *                                         style＝w:pStyle 指向的样式 id
 * 两者可以同时给（层级直接写在段属性上时，它就盖过样式表那一条）。
 *
 * 行距那一格（{ line, lineRule, nosnap }）与节上的网格（opts.grid）是给「行距×行网格」那条判据用的：
 * Word 在开了网格的文档里是先吸整格再乘倍数，而这件事只在浏览器里量得出（Go 没有字体度量），
 * 所以夹具必须能造出「文件写了 w:line=360 auto」与「这一节有 w:docGrid」两个起点。
 * nosnap=true 落一枚 w:snapToGrid val=0（该段明说不吸网格）。
 * runs=[{text,sz}] 造多枚 run（sz＝w:sz 的半点值）：混字号那一段各行行盒不齐，
 * 而吸线那一步的量尺（docLineH）遇到不齐就该放弃——没有多 run 的夹具，那条放弃永远没人跑到。
 * runs=[{text,size}] 造多个 run（size＝w:sz 的半点值）：吸线那族要一格「各行行高不齐」的段
 * ——段里某行挂着大字号、另几行是小字号，行盒就一颗高，那种段不许吸。
 *
 * 为什么要把 level 暴露出来，而不是像早先那样「第 0 段自动给个 Heading1」：
 * 那个隐式规则让夹具**造不出**「层级住在样式表里」这种最真实的形状（中文 Word 的正文里
 * 一处 w:outlineLvl 都没有，层级全写在 styles.xml 的 w:style 上），于是大纲栏这条链
 * 只能用「直接写层级」那半边来验，另一半永远没人跑。
 *
 * @param {(string|{text:string, level?:number, style?:string, line?:number, lineRule?:string})[]} paras 逐段
 * @param {{styles?: boolean, grid?: number}} [opts] styles=true 时附一份 styles.xml：
 *        w:styleId="1"（w:name="heading 1"、w:pPr/w:outlineLvl=0）与 "2"（＝2 级）——
 *        就是中文 Word 存出来的那种「本地化样式 id」，用来验「层级取自样式表」这一路。
 *        grid 是 w:docGrid 的 linePitch（twips），给了就在 sectPr 里挂一行网格。
 * @returns {Buffer}
 */
function makeDocx(paras, opts) {
  const o = opts || {};
  const body = (paras || []).map((raw) => {
    const p = typeof raw === 'string' ? { text: raw } : (raw || { text: '' });
    const pr = [];
    if (p.style) pr.push(`<w:pStyle w:val="${xmlAttr(p.style)}"/>`);
    if (p.line) {
      pr.push(`<w:spacing w:line="${Number(p.line)}" w:lineRule="${xmlAttr(p.lineRule || 'auto')}"/>`);
    }
    if (p.nosnap) pr.push('<w:snapToGrid w:val="0"/>');
    if (p.level !== undefined && p.level !== null) {
      pr.push(`<w:outlineLvl w:val="${Number(p.level)}"/>`);
    }
    const pPr = pr.length ? `<w:pPr>${pr.join('')}</w:pPr>` : '';
    const runs = (Array.isArray(p.runs) && p.runs.length ? p.runs : [{ text: p.text }])
      .map((r) => {
        const rPr = r.sz ? `<w:rPr><w:sz w:val="${Number(r.sz)}"/></w:rPr>` : '';
        return `<w:r>${rPr}<w:t xml:space="preserve">${xmlText(r.text)}</w:t></w:r>`;
      }).join('');
    return `<w:p>${pPr}${runs}</w:p>`;
  }).join('');

  const files = [
    ['[Content_Types].xml',
      '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>' +
      '<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">' +
      '<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>' +
      '<Default Extension="xml" ContentType="application/xml"/>' +
      '<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>' +
      (o.styles
        ? '<Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>'
        : '') +
      '</Types>'],
    ['_rels/.rels',
      '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>' +
      '<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">' +
      '<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>' +
      '</Relationships>'],
    ['word/document.xml',
      '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>' +
      '<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">' +
      '<w:body>' + body +
      '<w:sectPr><w:pgSz w:w="11906" w:h="16838"/>' +
      '<w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440" w:header="851" w:footer="992" w:gutter="0"/>' +
      (o.grid ? `<w:docGrid w:type="lines" w:linePitch="${Number(o.grid)}"/>` : '') +
      '</w:sectPr></w:body></w:document>'],
  ];
  if (o.styles) {
    files.push(['word/styles.xml',
      '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>' +
      '<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">' +
      '<w:style w:type="paragraph" w:styleId="1"><w:name w:val="heading 1"/>' +
      '<w:pPr><w:outlineLvl w:val="0"/></w:pPr></w:style>' +
      '<w:style w:type="paragraph" w:styleId="2"><w:name w:val="heading 2"/>' +
      '<w:pPr><w:outlineLvl w:val="1"/></w:pPr></w:style>' +
      '<w:style w:type="paragraph" w:styleId="3"><w:name w:val="heading 3"/>' +
      '<w:pPr><w:outlineLvl w:val="2"/></w:pPr></w:style>' +
      '</w:styles>']);
  }

  return packZip(files);
}

module.exports = { makeDocx };

// 直接执行时写一份到命令行给的路径（套件脚本用它落夹具）。
// 段落语法：`<level>:<文字>`，level 为 0…9（省略＝普通段落）；例如 `0:第一章,1:1.1 小节,正文`。
if (require.main === module) {
  const fs = require('fs');
  const out = process.argv[2];
  const specs = (process.argv[3] || '标题一,第一段正文,第二段正文').split(',').map((seg) => {
    const m = /^(\d)?:(.*)$/.exec(seg);
    return m ? { text: m[2], level: Number(m[1]) } : { text: seg };
  });
  if (!out) { console.error('用法: node make_docx.js <输出路径> [逗号分隔的段落，可写 level:文字]'); process.exit(2); }
  fs.writeFileSync(out, makeDocx(specs, { styles: process.argv[4] === 'styles' }));
  console.log('[fixture] docx 已写出: ' + out);
}
