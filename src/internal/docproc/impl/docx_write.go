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
	parts := map[string][]byte{
		"[Content_Types].xml":          []byte(b.contentTypes()),
		"_rels/.rels":                  []byte(packageRels),
		"word/document.xml":            []byte(b.document()),
		"word/styles.xml":              []byte(docxStyles),
		"word/numbering.xml":           []byte(b.numbering()),
		"word/_rels/document.xml.rels": []byte(b.docRels()),
	}
	order := []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml",
		"word/styles.xml", "word/numbering.xml", "word/_rels/document.xml.rels"}
	return ooxml.Build(dstAbs, order, parts)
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
	}
}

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
		`<w:tblW w:w="0" w:type="auto"/></w:tblPr><w:tblGrid>`)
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

func (b *docxBuilder) document() string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"` +
		` xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"` +
		` xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006"` +
		` xmlns:w14="http://schemas.microsoft.com/office/word/2010/wordml" mc:Ignorable="w14">` +
		`<w:body>` + b.body.String() +
		`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/>` +
		`<w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440"/></w:sectPr>` +
		`</w:body></w:document>`
}

func (b *docxBuilder) contentTypes() string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
		`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
		`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
		`<Default Extension="xml" ContentType="application/xml"/>` +
		`<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
		`<Override PartName="/word/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>` +
		`<Override PartName="/word/numbering.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.numbering+xml"/>` +
		`</Types>`
}

const packageRels = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
	`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
	`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/>` +
	`</Relationships>`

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

// docxStyles 一份最小但合法的样式表：六个标题级别都带 outlineLvl（读取侧的第一判据），
// 外加 Quote / SourceCode / Hyperlink / TableGrid。
// docxStyles 是 var 而不是 const：里面拼了 headingStyle() 的调用结果。
var docxStyles = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` +
	`<w:styles xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">` +
	`<w:docDefaults><w:rPrDefault><w:rPr><w:rFonts w:ascii="Calibri" w:eastAsia="宋体" w:hAnsi="Calibri"/>` +
	`<w:sz w:val="22"/></w:rPr></w:rPrDefault></w:docDefaults>` +
	`<w:style w:type="paragraph" w:default="1" w:styleId="Normal"><w:name w:val="Normal"/></w:style>` +
	headingStyle(1) + headingStyle(2) + headingStyle(3) +
	headingStyle(4) + headingStyle(5) + headingStyle(6) +
	`<w:style w:type="paragraph" w:styleId="Quote"><w:name w:val="Quote"/>` +
	`<w:pPr><w:pStyle w:val="Quote"/></w:pPr><w:rPr><w:i/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="SourceCode"><w:name w:val="Source Code"/>` +
	`<w:rPr><w:rFonts w:ascii="Consolas" w:hAnsi="Consolas"/></w:rPr></w:style>` +
	`<w:style w:type="character" w:styleId="Hyperlink"><w:name w:val="Hyperlink"/>` +
	`<w:rPr><w:u w:val="single"/></w:rPr></w:style>` +
	`<w:style w:type="table" w:styleId="TableGrid"><w:name w:val="Table Grid"/></w:style>` +
	`</w:styles>`

func headingStyle(lvl int) string {
	return fmt.Sprintf(`<w:style w:type="paragraph" w:styleId="Heading%d"><w:name w:val="heading %d"/>`+
		`<w:basedOn w:val="Normal"/><w:next w:val="Normal"/>`+
		`<w:pPr><w:keepNext/><w:outlineLvl w:val="%d"/></w:pPr>`+
		`<w:rPr><w:b/><w:sz w:val="%d"/></w:rPr></w:style>`,
		lvl, lvl, lvl-1, 36-4*(lvl-1))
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
