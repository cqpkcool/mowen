package impl

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// Write 由 Markdown 新建一份 docx。
//
// 样式表按读取侧的判据反向构造（标题走 outlineLvl、列表走 numbering.xml 的 numId），
// 于是「写出去再读回来」是同一套规则在两头跑，而不是两份各自凑出来的形状。
// 契约测试 TestDocxWriteReadRoundTrip 钉的就是这条。
func (e *docxEngine) Write(md string, dstAbs string, o spi.WriteOptions) error {
	blocks := parseMarkdown(md)
	b := &docxBuilder{}
	for _, blk := range blocks {
		b.block(blk, o)
	}
	if strings.TrimSpace(b.body.String()) == "" {
		b.para("<w:p/>") // 空文档也要有一个段落，否则 Word 打开时报「文件已损坏」
	}
	theme := themeOf(o.Theme)
	// 文档属性只在真给了标题时才落，而且是三处同批：部件本体、[Content_Types] 里的
	// Override、_rels/.rels 里那条关系。少登记一处都是死文件——只写部件不登记，
	// Word 打开报「文件已损坏」；只登记不写部件，报的是引用了不存在的部件。
	// 反过来没传 title 就三处都不写：不拿正文第一行替用户猜一个标题出来，
	// 那是替他编内容，比属性空转更难发现。
	title := strings.TrimSpace(o.Title)
	hasProps := title != ""
	parts := map[string][]byte{
		"[Content_Types].xml":          []byte(b.contentTypes(hasProps)),
		"_rels/.rels":                  []byte(packageRels(hasProps)),
		"word/document.xml":            []byte(b.document(theme)),
		"word/styles.xml":              []byte(docxStylesFor(theme)),
		"word/numbering.xml":           []byte(b.numbering()),
		"word/_rels/document.xml.rels": []byte(b.docRels()),
	}
	order := []string{"[Content_Types].xml", "_rels/.rels"}
	if hasProps {
		parts["docProps/core.xml"] = []byte(docxCoreProps(title))
		// 成员顺序照 Word 自己产的那份排（docProps 在正文部件之前）。顺序不影响合法性，
		// 跟着产件走只为将来拿真 Word 文件做对照时两边形状一致。
		order = append(order, "docProps/core.xml")
	}
	order = append(order, "word/document.xml", "word/styles.xml", "word/numbering.xml",
		"word/_rels/document.xml.rels")
	return ooxml.Build(dstAbs, order, parts)
}

// themeOf 取主题的副本；nil 换成一份全零值。
//
// 整条写手只判这一次空指针，之后各处都按「零值＝不改」判——
// 每个字段各判一次 nil 指针的话，漏一处就是一次 panic，而 panic 在这里等于转换节点整条红。
func themeOf(t *spi.DocTheme) spi.DocTheme {
	if t == nil {
		return spi.DocTheme{}
	}
	return *t
}

// docxBuilder 攒正文 XML 与本次用到的编号实例、外链关系。
type docxBuilder struct {
	body    strings.Builder
	numIds  []int    // 本次分配到的列表实例号
	ordered []bool   // 与 numIds 同序：该实例是有序还是项目符号
	links   []string // 本次分配到的超链接目标，下标 i → rId(relIDFirst+i)
}

const (
	numIDBulletBase   = 0 // abstractNum 0：项目符号
	numIDOrderedBase  = 1 // abstractNum 1：十进制编号
	firstListInstance = 10
)

func (b *docxBuilder) block(blk mdBlock, o spi.WriteOptions) {
	switch blk.Kind {
	case "heading":
		lvl := blk.Level
		if lvl < 1 {
			lvl = 1
		}
		if lvl > 6 {
			lvl = 6
		}
		b.write(fmt.Sprintf(`<w:p><w:pPr><w:pStyle w:val="Heading%d"/></w:pPr>%s</w:p>`,
			lvl, b.runs(blk.Inlines, o)))
	case "para":
		b.write(fmt.Sprintf(`<w:p>%s</w:p>`, b.runs(blk.Inlines, o)))
	case "quote":
		b.write(fmt.Sprintf(`<w:p><w:pPr><w:pStyle w:val="Quote"/></w:pPr>%s</w:p>`,
			b.runs(blk.Inlines, o)))
	case "code":
		b.write(b.codePara(blk.Code))
	case "list":
		b.list(blk, o)
	case "table":
		b.table(blk, o)
	case TocBlockKind:
		b.write(b.tocPara())
	}
}

// tocPara 一枚真目录域：begin(dirty) / instrText / separate / 缓存结果 / end。
//
// 交出去的是 Word 自己的域结构，不是一段我们画出来的假目录：
// 页码必须由 Word 排版时填——本仓不猜页数（那是排版引擎的账），猜出来的页码是错字。
//
// 三段各有存在的理由，少一段都是坏文件：
//   - w:dirty="true" 挂在 begin 上：Word 打开时才肯重算这一域。
//     没有它，域永远停在下面那句缓存结果上，用户看到的「目录」就是一句提示。
//   - separate 之后那段是域的**缓存结果**：Word 刷新前它得是可读的一句话，
//     而预览读的也正是这句——留空串的话预览里那一行干脆消失，用户以为目录没写进去。
//   - 指令两头各一个空格是 Word 自己的写法（\s+TOC），贴着标签写会被字段解析器粘连。
//
// 指令取 Word「自动目录」那一套开关：\o "1-3" 收到三级标题、\h 条目做成内部链接、
// \z 网页视图不显示页码、\u 按大纲级别取（我们的标题样式带 outlineLvl，正好对上）。
func (b *docxBuilder) tocPara() string {
	return `<w:p>` +
		`<w:r><w:fldChar w:fldCharType="begin" w:dirty="true"/></w:r>` +
		`<w:r><w:instrText xml:space="preserve">` + docxTocInstr + `</w:instrText></w:r>` +
		`<w:r><w:fldChar w:fldCharType="separate"/></w:r>` +
		`<w:r><w:t xml:space="preserve">` + escapeXMLText(tocHint) + `</w:t></w:r>` +
		`<w:r><w:fldChar w:fldCharType="end"/></w:r>` +
		`</w:p>`
}

// docxTocInstr 目录指令本体（含首尾各一个空格）。
const docxTocInstr = ` TOC \o "1-3" \h \z \u `

// tocHint 域在 Word 刷新之前的可见内容。
const tocHint = "（目录由 Word 生成：引用 ▸ 更新目录）"

// list 一个列表 → 一个独立编号实例。
//
// 每个列表都要新开 numId：全部列表共用一枚 numId 时，Word 会把第二个列表的
// 序号接着第一个往下数（1,2,3 之后紧跟着 4,5），而 Markdown 里它们明明都从 1 开始。
func (b *docxBuilder) list(blk mdBlock, o spi.WriteOptions) {
	if len(blk.Items) == 0 {
		return
	}
	ordered := false
	for _, it := range blk.Items {
		if it.Ordered {
			ordered = true
		}
	}
	numID := b.newNumInstance(ordered)
	var sb strings.Builder
	for _, it := range blk.Items {
		depth := it.Depth
		if depth > 2 {
			depth = 2 // numbering 只发了 0..2 三层，更深按三层封顶而不是丢弃内容
		}
		sb.WriteString(fmt.Sprintf(
			`<w:p><w:pPr><w:numPr><w:ilvl w:val="%d"/><w:numId w:val="%d"/></w:numPr>`+
				`<w:ind w:left="%d" w:hanging="360"/></w:pPr>%s</w:p>`,
			depth, numID, 720*(depth+1), b.runs(it.Inlines, o)))
	}
	b.para(sb.String())
}

func (b *docxBuilder) newNumInstance(ordered bool) int {
	id := firstListInstance + len(b.numIds)
	b.numIds = append(b.numIds, id)
	b.ordered = append(b.ordered, ordered)
	return id
}

// codePara 代码块 → SourceCode 样式 + 逐行成段（保留换行，缩进交给等宽字体）。
func (b *docxBuilder) codePara(code string) string {
	var sb strings.Builder
	for _, line := range strings.Split(code, "\n") {
		sb.WriteString(fmt.Sprintf(`<w:p><w:pPr><w:pStyle w:val="SourceCode"/></w:pPr>`+
			`<w:r><w:t xml:space="preserve">%s</w:t></w:r></w:p>`, escapeXMLText(line)))
	}
	return sb.String()
}

// docxTableBorders 表格六条线的出厂形状：单线、sz=4（0.5pt）、颜色 auto。
//
// 为什么必须写在表上、而不是只把线放进 styles.xml 的 TableGrid：本仓读侧的 tableBordersOf
// （wordproc/impl/docx_objects.go:480）只认 <w:tblPr> 下直接的 w:tblBorders，**不解样式链**。
// 只补样式的话 Word 里有线而预览画不出来（它照旧补自己那条 dashed 假线），两边对不上比两边
// 都没有更坏；只写表上的话 Word 的表格样式面板里 Table Grid 又是个空壳。所以同一份 const
// 同时进表与进样式——一处改两处，才不会出现「文件说有线、预览说没有」这种分裂。
//
// w:color 写 auto（Word 的「自动」，跟随文字色＝黑），不写 FFFFFF：白色线在白纸上等于没线，
// 而 sz=4 是 Word 内置 Table Grid 的缺省粗细。
const docxTableBorders = `<w:tblBorders>` +
	`<w:top w:val="single" w:sz="4" w:space="0" w:color="auto"/>` +
	`<w:left w:val="single" w:sz="4" w:space="0" w:color="auto"/>` +
	`<w:bottom w:val="single" w:sz="4" w:space="0" w:color="auto"/>` +
	`<w:right w:val="single" w:sz="4" w:space="0" w:color="auto"/>` +
	`<w:insideH w:val="single" w:sz="4" w:space="0" w:color="auto"/>` +
	`<w:insideV w:val="single" w:sz="4" w:space="0" w:color="auto"/>` +
	`</w:tblBorders>`

func (b *docxBuilder) table(blk mdBlock, o spi.WriteOptions) {
	if len(blk.Rows) == 0 {
		return
	}
	cols := 0
	for _, r := range blk.Rows {
		if len(r) > cols {
			cols = len(r)
		}
	}
	if cols == 0 {
		return
	}
	var sb strings.Builder
	sb.WriteString(`<w:tbl><w:tblPr><w:tblStyle w:val="TableGrid"/>` +
		`<w:tblW w:w="0" w:type="auto"/>` + docxTableBorders + `</w:tblPr><w:tblGrid>`)
	for i := 0; i < cols; i++ {
		sb.WriteString(fmt.Sprintf(`<w:gridCol w:w="%d"/>`, 9360/cols))
	}
	sb.WriteString(`</w:tblGrid>`)
	for i, row := range blk.Rows {
		sb.WriteString(`<w:tr>`)
		if i == 0 {
			sb.WriteString(`<w:trPr><w:tblHeader/></w:trPr>`)
		}
		for j := 0; j < cols; j++ {
			cell := ""
			if j < len(row) {
				cell = row[j]
			}
			// 表头只标结构（<w:tblHeader/>），不额外塞 <w:b/>：
			// Markdown 已经用「首行＋分隔线」说清了谁是表头，再强行加粗会让读回来的
			// 每一格都带 **，把结构信息重复编码成格式信息。
			sb.WriteString(fmt.Sprintf(`<w:tc><w:tcPr><w:tcW w:w="0" w:type="auto"/></w:tcPr>`+
				`<w:p><w:r><w:t xml:space="preserve">%s</w:t></w:r></w:p></w:tc>`,
				escapeXMLText(cell)))
		}
		sb.WriteString(`</w:tr>`)
	}
	sb.WriteString(`</w:tbl>`)
	b.write(sb.String())
}

// runs 内联片段 → Word run 序列。
//
// 连续同目标的片段并进**一枚** <w:hyperlink>：逐片段各开一枚会让链接在 Word 里
// 被切成几段可点区域，读回来虽然还是同一个 URL，视觉上却是断开的下划线。
func (b *docxBuilder) runs(segs []mdInline, o spi.WriteOptions) string {
	var sb strings.Builder
	for i := 0; i < len(segs); {
		s := segs[i]
		if s.Link == "" || s.Image != "" {
			sb.WriteString(b.textRun(s))
			i++
			continue
		}
		j := i + 1
		for j < len(segs) && segs[j].Link == s.Link && segs[j].Image == "" {
			j++
		}
		var inner strings.Builder
		for _, k := range segs[i:j] {
			inner.WriteString(b.textRunStyled(k, `<w:rStyle w:val="Hyperlink"/>`))
		}
		fmt.Fprintf(&sb, `<w:hyperlink r:id="%s">%s</w:hyperlink>`, b.addLink(s.Link), inner.String())
		i = j
	}
	return sb.String()
}

// textRun 一个非链接片段。
func (b *docxBuilder) textRun(s mdInline) string { return b.textRunStyled(s, "") }

// textRunStyled 产出一个或多个 <w:r>；extraProps 是调用方补进 rPr 的属性（链接字符样式）。
// 图片不嵌入：WordprocessingML 的 inline drawing 要 r:embed + docPr + extent 一整套，
// 拼错任一枚都会让整份文档打不开。这里宁可留可见占位并让调用方知道，
// 也不产出一份「看着成功、实则损坏」的文件。
func (b *docxBuilder) textRunStyled(s mdInline, extraProps string) string {
	if s.Image != "" {
		return fmt.Sprintf(`<w:r><w:t xml:space="preserve">[图片：%s]</w:t></w:r>`,
			escapeXMLText(pickNonEmpty(s.Text, s.Image)))
	}
	if s.Text == "" {
		return ""
	}
	rPr := styleXMLFor(s, extraProps)
	var sb strings.Builder
	for _, line := range strings.Split(s.Text, "\n") {
		sb.WriteString(fmt.Sprintf(`<w:r>%s<w:t xml:space="preserve">%s</w:t></w:r>`, rPr, escapeXMLText(line)))
	}
	return sb.String()
}

// addLink 登记一个外链目标，返回它在正文关系表里的 rId。
// 关系表只能由写手自己攒：读取侧的 appendLink 是靠 r:id 反查 URL 的，
// 少登记一条，读回来就只剩链接文字、地址静默丢失。
func (b *docxBuilder) addLink(target string) string {
	for i, t := range b.links {
		if t == target {
			return relID(i)
		}
	}
	b.links = append(b.links, target)
	return relID(len(b.links) - 1)
}

// relIDFirst 静态关系（styles、numbering）占掉 rId1..2，链接从 rId3 起，两族永不相撞。
const relIDFirst = 3

func relID(i int) string { return "rId" + itoaLocal(relIDFirst+i) }

func styleXMLFor(s mdInline, extraProps string) string {
	var b strings.Builder
	b.WriteString(extraProps)
	if s.Code {
		b.WriteString(`<w:rFonts w:ascii="Consolas" w:hAnsi="Consolas"/>`)
	}
	if s.Bold {
		b.WriteString(`<w:b/>`)
	}
	if s.Italic {
		b.WriteString(`<w:i/>`)
	}
	if s.Strike {
		b.WriteString(`<w:strike/>`)
	}
	if b.Len() == 0 {
		return ""
	}
	return "<w:rPr>" + b.String() + "</w:rPr>"
}

func (b *docxBuilder) para(xml string) { b.write(xml) }

func (b *docxBuilder) write(xml string) { b.body.WriteString(xml) }

// document 正文部件。页面内距吃主题，读不到时维持四边各 1440 缇（1 英寸）。
//
// 纸张尺寸固定 A4（11906×16838 缇＝210×297mm）：九套模板都写死 width:210mm，
// 换成别的字号只会让「Word 里的第一页」与「网页上那一张」对不上。
func (b *docxBuilder) document(t spi.DocTheme) string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"` +
		` xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"` +
		` xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006"` +
		` xmlns:w14="http://schemas.microsoft.com/office/word/2010/wordml" mc:Ignorable="w14">` +
		`<w:body>` + b.body.String() +
		`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/>` + pageMarginsXML(t) + `</w:sectPr>` +
		`</w:body></w:document>`
}

// pageMarginsXML 一节页面设置里的内距。主题没给四值时逐字节维持出厂那一枚。
func pageMarginsXML(t spi.DocTheme) string {
	m := t.Margins
	if m == nil || m.Top <= 0 || m.Right <= 0 || m.Bottom <= 0 || m.Left <= 0 {
		return `<w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440"/>`
	}
	return fmt.Sprintf(`<w:pgMar w:top="%d" w:right="%d" w:bottom="%d" w:left="%d"/>`,
		m.Top, m.Right, m.Bottom, m.Left)
}

// contentTypes 部件清单。hasProps 与 Write 里那三处共用同一个布尔：
// 清单说有 core.xml 而包里没有、或包里有而清单没说，Word 都会拒绝这个文件。
func (b *docxBuilder) contentTypes(hasProps bool) string {
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
		`<Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>` +
		`<Override PartName="/word/numbering.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml"/>`)
	if hasProps {
		sb.WriteString(`<Override PartName="/docProps/core.xml"` +
			` ContentType="application/vnd.openxmlformats-package.core-properties+xml"/>`)
	}
	sb.WriteString(`</Types>`)
	return sb.String()
}

// packageRels 包级关系（不是正文级的 document.xml.rels）。
//
// rId1 恒指主部件，core 固定用 rId2：这里的 Id 只要互不撞号就行，
// 写死一枚比按序号排更稳——后排的那几枚一旦被移动，属性关系就会指到正文部件上去。
func packageRels(hasProps bool) string {
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>`)
	if hasProps {
		sb.WriteString(`<Relationship Id="rId2"` +
			` Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties"` +
			` Target="docProps/core.xml"/>`)
	}
	sb.WriteString(`</Relationships>`)
	return sb.String()
}

// docxCoreProps 文档属性部件，目前只有一件事可写：标题。
//
// 值走 escapeXMLText——标题里带 & < > 是常事（「A & B」），不转义发出去的是
// 一份 XML 不合法的包，而 Word 报的是「文件已损坏」，用户看不出是哪三个字坏的事。
// 只声明真用到的两个命名空间（cp/dc）：dcterms/xsi 是给时间戳用的，
// 这里刻意不写创建/修改时间：没人承诺过它，而它会让同一份输入每次产出不同字节。
func docxCoreProps(title string) string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties"` +
		` xmlns:dc="http://purl.org/dc/elements/1.1/">` +
		`<dc:title>` + escapeXMLText(title) + `</dc:title>` +
		`</cp:coreProperties>`
}

func (b *docxBuilder) docRels() string {
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
		`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/numbering" Target="numbering.xml"/>`)
	for i, target := range b.links {
		sb.WriteString(fmt.Sprintf(`<Relationship Id="%s"`+
			` Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/hyperlink"`+
			` Target="%s" TargetMode="External"/>`, relID(i), escapeXMLText(target)))
	}
	sb.WriteString(`</Relationships>`)
	return sb.String()
}

// numbering 两份层级模板（0=项目符号、1=十进制），再为本次每个列表实例补一枚 w:num。
//
// startOverride 是必须的那一行：没有它，同一 abstractNum 的多个实例会共享计数器，
// 第二个列表就从 4 开始数——Markdown 里两个都写着 1. 的列表在 Word 里就对不上。
func (b *docxBuilder) numbering() string {
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:numbering xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">`)
	sb.WriteString(numberingAbstract(numIDBulletBase, "bullet", "•"))
	sb.WriteString(numberingAbstract(numIDOrderedBase, "decimal", "%1."))
	for i, id := range b.numIds {
		abs := numIDBulletBase
		if b.ordered[i] {
			abs = numIDOrderedBase
		}
		sb.WriteString(fmt.Sprintf(`<w:num w:numId="%d"><w:abstractNumId w:val="%d"/>`+
			`<w:lvlOverride w:ilvl="0"><w:startOverride w:val="1"/></w:lvlOverride></w:num>`, id, abs))
	}
	sb.WriteString(`</w:numbering>`)
	return sb.String()
}

func numberingAbstract(id int, fmtName, lvlText string) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf(`<w:abstractNum w:abstractNumId="%d">`, id))
	for lvl := 0; lvl <= 2; lvl++ {
		text := lvlText
		if fmtName == "decimal" {
			text = fmtPercent(lvl+1) + "."
		}
		sb.WriteString(fmt.Sprintf(
			`<w:lvl w:ilvl="%d"><w:start w:val="1"/><w:numFmt w:val="%s"/><w:lvlText w:val="%s"/>`+
				`<w:pPr><w:ind w:left="%d" w:hanging="360"/></w:pPr></w:lvl>`,
			lvl, fmtName, text, 720*(lvl+1)))
	}
	sb.WriteString(`</w:abstractNum>`)
	return sb.String()
}

func fmtPercent(n int) string { return "%" + itoaLocal(n) }

// docxStylesFor 按主题组装一份样式表。
//
// 只有一条组装路径：主题没点名的字段一律摊成出厂那枚字面量（各函数里判零值），
// 于是「不上主题」与「上了一半主题」走的是同一段代码。分成两份的话，
// 出厂那份就会跟着重构漂移，而它是 doc_write 那枚 LLM 工具每次都在用的那一份。
//
// 元素次序按 ECMA-376：样式里 name→pPr→rPr；pPr 里 keepNext→pBdr→spacing→jc→outlineLvl；
// rPr 里 rFonts→b→color→sz。次序错了 Word 不报错但会静默忽略后写的那一枚。
func docxStylesFor(t spi.DocTheme) string {
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">`)
	sb.WriteString(docDefaultsXML(t))
	sb.WriteString(`<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/>`)
	if line := lineSpacingXML(t.LineHeight); line != "" {
		sb.WriteString(`<w:pPr>` + line + `</w:pPr>`)
	}
	sb.WriteString(`</w:style>`)
	for lvl := 1; lvl <= 6; lvl++ {
		sb.WriteString(headingStyle(lvl, t))
	}
	sb.WriteString(`<w:style w:type="paragraph" w:styleId="Quote"><w:name w:val="Quote"/>` +
		`<w:pPr><w:pStyle w:val="Quote"/></w:pPr><w:rPr><w:i/></w:rPr></w:style>` +
		`<w:style w:type="paragraph" w:styleId="SourceCode"><w:name w:val="Source Code"/>` +
		`<w:rPr><w:rFonts w:ascii="Consolas" w:hAnsi="Consolas"/></w:rPr></w:style>` +
		`<w:style w:type="character" w:styleId="Hyperlink"><w:name w:val="Hyperlink"/>` +
		`<w:rPr><w:u w:val="single"/></w:rPr></w:style>` +
		`<w:style w:type="table" w:styleId="TableGrid"><w:name w:val="Table Grid"/>` +
		`<w:tblPr>` + docxTableBorders + `</w:tblPr></w:style>` +
		`</w:styles>`)
	return sb.String()
}

// docDefaultsXML 文档默认值那一族：字族、正文色、正文字号。出厂是 Calibri/宋体/22 半磅（11pt）。
func docDefaultsXML(t spi.DocTheme) string {
	latin, east := t.FontLatin, t.FontEastAsia
	if latin == "" {
		latin = "Calibri"
	}
	if east == "" {
		east = "宋体"
	}
	hAnsi := latin // 高位 ANSI 与西文同族：中文模板里两族本来就是一套字
	sz := t.BodyHalfPts
	if sz == 0 {
		sz = 22
	}
	var b strings.Builder
	b.WriteString(`<w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:ascii="` + xmlAttr(latin) +
		`" w:eastAsia="` + xmlAttr(east) + `" w:hAnsi="` + xmlAttr(hAnsi) + `"/>`)
	if t.BodyColor != "" {
		b.WriteString(`<w:color w:val="` + xmlAttr(t.BodyColor) + `"/>`)
	}
	b.WriteString(`<w:sz w:val="` + itoaLocal(sz) + `"/></w:rPr></w:rPrDefault></w:docDefaults>`)
	return b.String()
}

// lineSpacingXML 行距倍数 → w:spacing 那一枚（240＝单倍）。倍数没读到就回空串，整条不写。
func lineSpacingXML(mult float64) string {
	if mult <= 0 {
		return ""
	}
	return fmt.Sprintf(`<w:spacing w:line="%d" w:lineRule="auto"/>`, int(mult*240+0.5))
}

// headingStyle 一条标题样式。
//
// 三档各有出处（都对着 templates/*.html 那几行 CSS）：
//   - Heading1＝姓名（`.hd h1`）：字号与居中吃主题，颜色是强调色。
//   - Heading2＝栏目标题（`.sec h2`）：强调色 + 一条同色下划线，那是九套模板最一致的视觉记号。
//   - Heading3＝条目标题（`.irow .co`）：只跟着上色，网页里它没有线。
//   - 4~6 级：简历用不到，主题也不动它们。
func headingStyle(lvl int, t spi.DocTheme) string {
	sz := 36 - 4*(lvl-1)
	var color, jc, pBdr string
	switch lvl {
	case 1:
		if t.NameHalfPts > 0 {
			sz = t.NameHalfPts
		}
		color = t.AccentColor
		if t.CenterName {
			jc = `<w:jc w:val="center"/>`
		}
	case 2:
		if t.SectionHalfPts > 0 {
			sz = t.SectionHalfPts
		}
		color = t.AccentColor
		// 夹到 1..128：w:sz 这个字段是 8 位无符号整数，越界写出去 Word 不开错误对话框，
		// 只是不画那条线——与「主题没读到」同一个用户可见结果，却没人会归因到这里。
		// 上限 128 就是 16 磅的线，简历里栏目标题的线本来就没有比这更粗的。
		if t.AccentColor != "" && t.SectionRuleEighths > 0 {
			rule := t.SectionRuleEighths
			if rule > 128 {
				rule = 128
			}
			pBdr = fmt.Sprintf(`<w:pBdr><w:bottom w:val="single" w:sz="%d" w:space="2" w:color="%s"/></w:pBdr>`,
				rule, xmlAttr(t.AccentColor))
		}
	case 3:
		color = t.AccentColor
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<w:style w:type="paragraph" w:styleId="Heading%d"><w:name w:val="heading %d"/>`+
		`<w:basedOn w:val="Normal"/><w:next w:val="Normal"/>`+
		`<w:pPr><w:keepNext/>%s%s%s<w:outlineLvl w:val="%d"/></w:pPr>`,
		lvl, lvl, pBdr, lineSpacingXML(t.LineHeight), jc, lvl-1)
	b.WriteString(`<w:rPr><w:b/>`)
	if color != "" {
		b.WriteString(`<w:color w:val="` + xmlAttr(color) + `"/>`)
	}
	fmt.Fprintf(&b, `<w:sz w:val="%d"/></w:rPr></w:style>`, sz)
	return b.String()
}

// xmlAttr 属性值转义。字族名里出现 & 是真事（"Helvetica Neue" 不会，但 "Segoe UI Semibold&" 系
// 那类会），而属性没转义得到是一份 XML 不合法的包，Word 报的是「文件已损坏」。
func xmlAttr(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return strings.ReplaceAll(s, `"`, "&quot;")
}

func escapeXMLText(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, `"`, "&quot;")
	return s
}

func itoaLocal(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf []byte
	for n > 0 {
		buf = append([]byte{byte('0' + n%10)}, buf...)
		n /= 10
	}
	if neg {
		return "-" + string(buf)
	}
	return string(buf)
}

func pickNonEmpty(a, b2 string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b2
}
