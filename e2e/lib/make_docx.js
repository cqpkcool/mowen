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
// 缺省只放 OOXML 读侧真正要的三条流：[Content_Types].xml、_rels/.rels、word/document.xml；
// opts 里给 theme / numbering / comments 时才各多一枚部件与一条关系（缺哪条链就造哪一份）。

const { packZip, xmlText, xmlAttr } = require('./zip');

/** 一枚 w:shd：底纹色号 + 可选的图案名。
 *  val 缺省写 clear——Word 的「底纹」对话框写实色时就是 val="clear"+fill=色号，
 *  读侧只认这一档（图案档 CSS 表达不了，见 wml.ShadeFill）。传 shadeVal 才落图案名，
 *  那一档存在的意义就是「读侧不许把它冒充实色」。fill="auto" 也照样落，钉的是同一件事：
 *  按文字色自动配底是 Word 的算法，我们算不出同一枚色，就不该画。
 *  @param {string} fill 六位色号，或 auto
 *  @param {string} [val] 图案名（pct25 / diagStripe…），省略＝clear
 */
function shdXml(fill, val) {
  return `<w:shd w:val="${xmlAttr(val || 'clear')}" w:color="auto" w:fill="${xmlAttr(fill)}"/>`;
}

/** 一枚最小可用的 w:tbl：逐行逐格，格里的正文是一段普通段落。
 *  为什么夹具要带表：中文模板里最常见的一枚底纹就是**表头那一格**（灰底压黑字），
 *  而纸面上那一格是 <td>——段与 run 那两层的夹具走不到这一层。
 *  格宽写死 dxa（读侧要它才排得出列宽），每格一段。
 *  @param {{text:string, shade?:string, shadeVal?:string}[][]} rows
 */
function tableXml(rows) {
  const tr = rows.map((cells) => `<w:tr>${(cells || []).map((c) => {
    const cc = c || {};
    const tcPr = `<w:tcPr><w:tcW w:w="2000" w:type="dxa"/>${cc.shade ? shdXml(cc.shade, cc.shadeVal) : ''}</w:tcPr>`;
    return `<w:tc>${tcPr}<w:p><w:r><w:t xml:space="preserve">${xmlText(cc.text)}</w:t></w:r></w:p></w:tc>`;
  }).join('')}</w:tr>`).join('');
  return `<w:tbl><w:tblPr><w:tblW w:w="0" w:type="auto"/></w:tblPr>${tr}</w:tbl>`;
}

/** 一份最小可用的 word/numbering.xml：逐枚 abstractNum（每枚若干 w:lvl）+ 逐枚 w:num。
 *
 * 为什么夹具要自己造这一份而不是拷真机文件：判据要的是「这一枚 numId 的第三级从 3 起、
 * 带着 left 1440/hanging 360」这种**已知起点**，从别人的文件里挑一段去猜它的定义，判据就悬空了。
 * 取值形状照本仓三份真机文件里实际出现过的写法（见 docs/docx-numbering-read-side.md 的实测表）：
 * 每枚 w:lvl 自带一份 w:ind（增量按模板各不一样，所以读侧只能逐枚现读）、
 * 项目符号级的 lvlText 是字面 U+2022、w:num 可以带一条 lvlOverride/startOverride。
 * 元素前后照 Word：start → numFmt → lvlRestart → lvlText → suff → pPr → rPr。
 *
 * @param {{abstracts?: {id:number|string, levels: {start?:number, numFmt?:string, lvlText?:string,
 *          restart?:number, suff?:string, indLeft?:number, indHanging?:number, font?:string}[]}[],
 *          nums?: {id:number|string, abstractId:number|string,
 *                  overrides?: {ilvl?:number, start:number}[]}[]}} defs
 */
function numberingXml(defs) {
  const d = defs || {};
  const abstract = (d.abstracts || []).map((a) => {
    const lvls = (a.levels || []).map((lvl, i) => {
      const bits = [];
      bits.push(`<w:start w:val="${Number(lvl.start === undefined ? 1 : lvl.start)}"/>`);
      bits.push(`<w:numFmt w:val="${xmlAttr(lvl.numFmt || 'decimal')}"/>`);
      if (lvl.restart !== undefined && lvl.restart !== null) {
        bits.push(`<w:lvlRestart w:val="${Number(lvl.restart)}"/>`);
      }
      bits.push(`<w:lvlText w:val="${xmlAttr(lvl.lvlText === undefined ? '%' + (i + 1) + '.' : lvl.lvlText)}"/>`);
      if (lvl.suff) bits.push(`<w:suff w:val="${xmlAttr(lvl.suff)}"/>`);
      const ind = [];
      if (lvl.indLeft !== undefined && lvl.indLeft !== null) ind.push(`w:left="${Number(lvl.indLeft)}"`);
      if (lvl.indHanging) ind.push(`w:hanging="${Number(lvl.indHanging)}"`);
      if (ind.length) bits.push(`<w:pPr><w:ind ${ind.join(' ')}/></w:pPr>`);
      if (lvl.font) {
        bits.push(`<w:rPr><w:rFonts w:ascii="${xmlAttr(lvl.font)}" w:hAnsi="${xmlAttr(lvl.font)}"/></w:rPr>`);
      }
      return `<w:lvl w:ilvl="${i}">${bits.join('')}</w:lvl>`;
    }).join('');
    return `<w:abstractNum w:abstractNumId="${xmlAttr(a.id)}">${lvls}</w:abstractNum>`;
  }).join('');
  const nums = (d.nums || []).map((n) => {
    const ov = (n.overrides || []).map((o) =>
      `<w:lvlOverride w:ilvl="${Number(o.ilvl || 0)}"><w:startOverride w:val="${Number(o.start)}"/></w:lvlOverride>`
    ).join('');
    return `<w:num w:numId="${xmlAttr(n.id)}"><w:abstractNumId w:val="${xmlAttr(n.abstractId)}"/>${ov}</w:num>`;
  }).join('');
  return '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>' +
    '<w:numbering xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">' +
    abstract + nums + '</w:numbering>';
}

/** 批注那两枚部件的命名空间前缀（paraId 住 w14、done/paraIdParent 住 w15）。
 *  URI 逐字取自本仓那份真机文件（agent/doc/pandoc/test/docx/word/comments.xml 与
 *  commentsExtended.xml 的根元素），也与 Go 侧 docx_comments_test.go 那两枚常量同一串——
 *  前后缀写错的症状是「部件在包里、线程一条也解不出」，而那一格由警告兜住、不由崩溃兜住。 */
const W14_NS = 'xmlns:w14="http://schemas.microsoft.com/office/word/2010/wordml"';
const W15_NS = 'xmlns:w15="http://schemas.microsoft.com/office/word/2012/wordml"';

/** 一串批注的 w14:paraId：由 id 现推的八位十六进制（'00000001'…）。
 *  为什么夹具要自己算而不是让调用方各写一枚：commentsExtended.xml 靠这枚数认「哪条是回复」，
 *  两处各写一遍就会漂，漂了的症状是回复被当成独立顶层串、同一条批注画两枚气泡。 */
function cmtParaId(id) {
  const n = Number(id);
  return ('00000000' + n.toString(16).toUpperCase()).slice(-8);
}

/** 一份最小可用的 word/comments.xml：逐枚 w:comment，正文逐段（每段自带 w14:paraId）。
 *  取值形状照 Word 存出来的写法：w:id/w:author/w:initials/w:date 四枚属性 + 若干 w:p。
 *  @param {{id:number|string, author:string, initials?:string, date?:string,
 *           text: string|string[]}[]} threads
 */
function commentsXml(threads) {
  const one = (t) => {
    const paras = (typeof t.text === 'string' ? [t.text] : (t.text || []));
    const ps = paras.map((s, i) => {
      // 只有**首段**的 paraId 参与关联（Word 与 w15 那一枚键同一口径）；后续段各推一枚偏移。
      const pid = i === 0 ? cmtParaId(t.id) : cmtParaId(Number(t.id) * 100 + i);
      return `<w:p w14:paraId="${pid}"><w:r><w:t xml:space="preserve">${xmlText(s)}</w:t></w:r></w:p>`;
    }).join('');
    return `<w:comment w:id="${xmlAttr(t.id)}" w:author="${xmlAttr(t.author)}"` +
      ` w:initials="${xmlAttr(t.initials || '')}" w:date="${xmlAttr(t.date || '')}">${ps}</w:comment>`;
  };
  return '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>' +
    '<w:comments xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" ' + W14_NS + '>' +
    threads.map(one).join('') + '</w:comments>';
}

/** 一份最小可用的 word/commentsExtended.xml：逐枚 w15:commentEx。
 *  done 落 "0"/"1"（真机 pandoc 那份五条全写 0，Word 解决后改 1）；
 *  回复另带 w15:paraIdParent 指向父串**首段**的 paraId——关联键不是 w:id，
 *  这一条是 Go 侧 linkThreads 的全部依据，所以夹具必须按 paraId 写、不许图省事按 id 写。
 *  @param {{id:number|string, done?:boolean, replyOf?:number|string}[]} threads
 */
function commentsExXml(threads) {
  const one = (t) => {
    const parent = (t.replyOf === undefined || t.replyOf === null)
      ? '' : ` w15:paraIdParent="${cmtParaId(t.replyOf)}"`;
    return `<w15:commentEx w15:paraId="${cmtParaId(t.id)}" w15:done="${t.done ? '1' : '0'}"${parent}/>`;
  };
  return '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>' +
    '<w15:commentsEx xmlns:w15="http://schemas.microsoft.com/office/word/2012/wordml">' +
    threads.map(one).join('') + '</w15:commentsEx>';
}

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
 * 底纹那一位（{shade:'FFF2CC'}，段、run、格三处都认）落的是 Word 自己那一条写法
 * ——w:val="clear" + w:fill=色号。shadeVal 传图案名（pct25…）或 shade 传 'auto' 时，
 * 读侧**不该**画出实色，那一档就是「不许冒充实色」的靶子。
 * 段上再挂 {rows:[[{text,shade}]]} 时这一条目落的不是 <w:p> 而是一枚 <w:tbl>：
 * 表头那一格的底纹住在 w:tcPr 上，段与 run 那两层永远走不到这一层。
 *
 * 为什么要把 level 暴露出来，而不是像早先那样「第 0 段自动给个 Heading1」：
 * 那个隐式规则让夹具**造不出**「层级住在样式表里」这种最真实的形状（中文 Word 的正文里
 * 一处 w:outlineLvl 都没有，层级全写在 styles.xml 的 w:style 上），于是大纲栏这条链
 * 只能用「直接写层级」那半边来验，另一半永远没人跑。
 *
 * @param {(string|{text:string, level?:number, style?:string, line?:number, lineRule?:string, num?: {ilvl?:number, numId:number}})[]} paras 逐段
 *        num 落一对 w:numPr（ilvl 缺省 0，numId 必给）——它指向 opts.numbering 里那枚 w:num 的 id。
 * @param {{styles?: boolean, grid?: number, theme?: {major:string, minor:string}, numbering?: object}} [opts] styles=true 时附一份 styles.xml：
 *        w:styleId="1"（w:name="heading 1"、w:pPr/w:outlineLvl=0）与 "2"（＝2 级）——
 *        就是中文 Word 存出来的那种「本地化样式 id」，用来验「层级取自样式表」这一路。
 *        grid 是 w:docGrid 的 linePitch（twips），给了就在 sectPr 里挂一行网格。
 *        theme 给两枚面名时：包内多一枚 word/theme/theme1.xml（含一条关系），
 *        且 styles.xml 那一份必须同时带 styles=true——主题记号要落在两处才验得出「两层各解一次」：
 *        w:docDefaults 写 minorHAnsi、w:styleId="1" 写 majorHAnsi。
 *        两枚 ea 刻意是空串（真机 Word 就是这么写的，中文面孔在 <a:font script> 那一条链上），
 *        所以这份夹具的中日韩仍然只认字面名。
 *        numbering 给一份定义（numberingXml 的那个形状）时：包内多一枚 word/numbering.xml，
 *        内容类型补一条 Override，关系表与 theme 那条款合并成一份文件。
 * @returns {Buffer}
 */
function makeDocx(paras, opts) {
  const o = opts || {};
  const body = (paras || []).map((raw) => {
    const p = typeof raw === 'string' ? { text: raw } : (raw || { text: '' });
    if (Array.isArray(p.rows)) return tableXml(p.rows);
    const pr = [];
    if (p.style) pr.push(`<w:pStyle w:val="${xmlAttr(p.style)}"/>`);
    if (p.num) pr.push(`<w:numPr><w:ilvl w:val="${Number(p.num.ilvl || 0)}"/><w:numId w:val="${Number(p.num.numId)}"/></w:numPr>`);
    if (p.line) {
      pr.push(`<w:spacing w:line="${Number(p.line)}" w:lineRule="${xmlAttr(p.lineRule || 'auto')}"/>`);
    }
    if (p.nosnap) pr.push('<w:snapToGrid w:val="0"/>');
    if (p.level !== undefined && p.level !== null) {
      pr.push(`<w:outlineLvl w:val="${Number(p.level)}"/>`);
    }
    if (p.shade) pr.push(shdXml(p.shade, p.shadeVal));
    const pPr = pr.length ? `<w:pPr>${pr.join('')}</w:pPr>` : '';
    const runs = (Array.isArray(p.runs) && p.runs.length ? p.runs : [{ text: p.text }])
      .map((r) => {
        const bits = [];
        if (r.sz) bits.push(`<w:sz w:val="${Number(r.sz)}"/>`);
        if (r.shade) bits.push(shdXml(r.shade, r.shadeVal));
        const rPr = bits.length ? `<w:rPr>${bits.join('')}</w:rPr>` : '';
        return `<w:r>${rPr}<w:t xml:space="preserve">${xmlText(r.text)}</w:t></w:r>`;
      }).join('');
    // 批注的三枚锚点（ECMA-376 §17.13.5）：start/end 直接住在 w:p 名下、reference 住在它自己的 run 里。
    // 夹具把 open 落在正文之前、end+reference 落在正文之后，与 Word 存出来的次序一致；
    // 读侧按**字节偏移**比区间，所以这两种落点都真被走到（落在 run 里那条不在这份夹具的取值域内）。
    const opens = (p.cmtOpen || p.cmt || []).map((id) => `<w:commentRangeStart w:id="${xmlAttr(id)}"/>`).join('');
    const ends = (p.cmtEnd || p.cmt || []).map((id) => `<w:commentRangeEnd w:id="${xmlAttr(id)}"/>` +
      `<w:r><w:commentReference w:id="${xmlAttr(id)}"/></w:r>`).join('');
    return `<w:p>${pPr}${opens}${runs}${ends}</w:p>`;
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
      (o.theme
        ? '<Override PartName="/word/theme/theme1.xml" ContentType="application/vnd.openxmlformats-officedocument.theme+xml"/>'
        : '') +
      (o.numbering
        ? '<Override PartName="/word/numbering.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml"/>'
        : '') +
      (o.comments
        ? '<Override PartName="/word/comments.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.comments+xml"/>' +
          '<Override PartName="/word/commentsExtended.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.commentsExtended+xml"/>'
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
    // 主题开着时，样式表里那一层必须写**记号**而不是面名：这正是这一枚夹具要验的那件事。
    // 两枚记号各占一层（docDefaults 走 minor、heading 1 走 major），少一层就少一条链被走到。
    const dd = o.theme
      ? '<w:docDefaults><w:rPrDefault><w:rPr>' +
        '<w:rFonts w:asciiTheme="minorHAnsi" w:hAnsiTheme="minorHAnsi"/></w:rPr></w:rPrDefault></w:docDefaults>'
      : '';
    const majorRPr = o.theme ? '<w:rPr><w:rFonts w:asciiTheme="majorHAnsi"/></w:rPr>' : '';
    files.push(['word/styles.xml',
      '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>' +
      '<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">' +
      dd +
      '<w:style w:type="paragraph" w:styleId="1"><w:name w:val="heading 1"/>' +
      '<w:pPr><w:outlineLvl w:val="0"/></w:pPr>' + majorRPr + '</w:style>' +
      '<w:style w:type="paragraph" w:styleId="2"><w:name w:val="heading 2"/>' +
      '<w:pPr><w:outlineLvl w:val="1"/></w:pPr></w:style>' +
      '<w:style w:type="paragraph" w:styleId="3"><w:name w:val="heading 3"/>' +
      '<w:pPr><w:outlineLvl w:val="2"/></w:pPr></w:style>' +
      '</w:styles>']);
  }
  if (o.numbering) {
    files.push(['word/numbering.xml', numberingXml(o.numbering)]);
  }
  // 正文那份关系表里最多两条款：一条 theme、一条编号部件。一个包只许有一枚
  // word/_rels/document.xml.rels，各 push 一份会让后写的那条盖掉前一条，
  // 于是「带主题又带编号」的那份夹具永远解不出其中一层——所以这里先攒串、再一次落。
  const docRels = [];
  if (o.theme) {
    docRels.push('<Relationship Id="rIdT" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/theme" Target="theme/theme1.xml"/>');
  }
  if (o.numbering) {
    // 编号部件走关系（Word 的写法），读侧按类型尾段 /relationships/numbering 找它；
    // numberingPartName 那条「按 word/numbering.xml 字面路径」的回退不靠这份夹具证明，
    // 它由 Go 侧的 TestNumberingPartFoundByRelationship 钉。
    docRels.push('<Relationship Id="rIdN" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/numbering" Target="numbering.xml"/>');
  }
  if (o.comments) {
    // 两条各走自己的关系类型：标准那枚在 openxmlformats 的 2006 下，扩展那枚在 microsoft 的 2011 下。
    // 读侧按「类型尾段」认件（impl 的 relTailComments / relTailCommentsExt），
    // 所以这一格钉的是**非标准 Target 路径**那一族：部件名与 Word 缺省不同也照样找得到。
    docRels.push('<Relationship Id="rIdC" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/comments" Target="comments.xml"/>');
    docRels.push('<Relationship Id="rIdCX" Type="http://schemas.microsoft.com/office/2011/relationships/commentsExtended" Target="commentsExtended.xml"/>');
  }
  if (docRels.length) {
    files.push(['word/_rels/document.xml.rels',
      '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>' +
      '<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">' +
      docRels.join('') +
      '</Relationships>']);
  }
  if (o.comments) {
    files.push(['word/comments.xml', commentsXml(o.comments)]);
    files.push(['word/commentsExtended.xml', commentsExXml(o.comments)]);
  }
  if (o.theme) {
    files.push(['word/theme/theme1.xml',
      '<?xml version="1.0" encoding="UTF-8" standalone="yes"?>' +
      '<a:theme xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" name="E2E">' +
      '<a:themeElements><a:fontScheme name="E2E">' +
      '<a:majorFont><a:latin typeface="' + xmlAttr(o.theme.major) + '"/><a:ea typeface=""/></a:majorFont>' +
      '<a:minorFont><a:latin typeface="' + xmlAttr(o.theme.minor) + '"/><a:ea typeface=""/></a:minorFont>' +
      '</a:fontScheme></a:themeElements></a:theme>']);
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
