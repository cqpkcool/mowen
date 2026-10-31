// Package pptxgen 从零拼一份最小但合法的 PowerPoint（.pptx）。
//
// 为什么不住在 docproc 的写侧：docproc 的 pptx 引擎只读（见 internal/docproc/impl，
// 它的 Write 明确返回 UnsupportedCap——新建一份能开的演示文稿要母版/版式/主题底包，
// 不是一个 patch 能凑出来的）。这一包负责的就是那份底包：presentation / master / layout /
// theme / slides 五类零件与它们之间的关系链，不依赖任何第三方 pptx 库。
//
// 从前这手活住在 tool/impl/ppt_write.go 里，现在搬到这一层是因为有两个读者：
// LLM 侧的 ppt_write 工具（Markdown → 幻灯片）与画布侧的「文档转换」节点
// （简历数据 → 幻灯片）。两处各拼一遍 OOXML，就会有一处改了字体族、另一处中文掉回默认字形。
//
// 两条承重口径：
//  1. 引用链必须闭环（presentation→master→layout→theme，每张 slide→layout），
//     少一环就是「能写不能读」——本仓的核对手段恰好是把交付件读回来（docproc 读侧）。
//  2. 主题三件套（clrScheme / fontScheme / fmtScheme）一件都不能少，
//     缺任何一件 PowerPoint 打开时弹「修复」。
package pptxgen

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
)

// Kind 一张幻灯片里一个正文块的版式。取值域只有下面三枚。
type Kind string

const (
	// KindHeading 片内小节标题：加粗、字号比正文大。
	KindHeading Kind = "heading"
	// KindBullet 项目符号：挂一枚实心圆点。
	KindBullet Kind = "bullet"
	// KindText 普通正文段落。
	KindText Kind = "text"
)

// Block 一张片里的一段正文。
type Block struct {
	Kind Kind   `json:"kind"` // 版式，取值见上面三枚常量
	Text string `json:"text"` // 文字（纯文本，转义由本包负责）
}

// Slide 一张幻灯片：一个标题 + 若干正文块。
//
// 标题允许为空（一张只有项目符号的片），此时正文框顶格画，不会留一个空标题框。
type Slide struct {
	Title  string  `json:"title"`  // 片头标题，可空
	Blocks []Block `json:"blocks"` // 正文块，按给出的次序落进正文框
}

// 命名空间三枚：presentation / drawingml / relationships。
const (
	pptNSp = "http://schemas.openxmlformats.org/presentationml/2006/main"
	pptNSa = "http://schemas.openxmlformats.org/drawingml/2006/main"
	pptNSr = "http://schemas.openxmlformats.org/officeDocument/2006/relationships"
)

// Theme 一份「从模板 CSS 读出来的版式」在幻灯片侧的落点。
//
// 与 docx 那一族（docproc/spi 的 DocTheme）刻意不是同一个类型：幻灯片不是排版的纸，
// 它有自己的字号阶梯（片头 40pt、小节 24pt、正文 18pt 都是按 16:9 屏幕量的）。
// 所以**只有颜色与字族过河，字号没过河**——把网页上那 26px（≈19.5pt）搬进片头标题，
// 拿到投影仪上就是一行比正文还小的字，那是把「保真」做成了「保错」。
//
// 一条硬规矩与 DocTheme 同源：**每个字段都按「零值＝不改」判**，
// 于是 ppt_write 那枚不带主题的 LLM 工具产出逐字节不变。
type Theme struct {
	// Accent 强调色，RRGGBB 不带井号（取自模板里栏目标题那条 border-bottom）。
	// 落三处：主题 clrScheme 的 accent1、片头标题的字色、标题下方那条线。空＝维持出厂的 4472C4 与不上线。
	Accent string
	// BodyColor 正文色。空＝正文继续吃 schemeClr tx1（跟随主题深色，PowerPoint 换主题时跟着变）；
	// 给了就逐段写死成 srgbClr，代价是换主题时正文不跟着动——所以只在模板真写了正文色时才给。
	BodyColor string
	// FontLatin 西文字族名：进 fontScheme 的 latin 与各 run 的 a:latin。空＝维持 Calibri/黑体那套出厂值。
	FontLatin string
	// FontEastAsia 中文字族名：进 fontScheme 的 ea 与各 run 的 a:ea。空＝维持出厂（run 上写黑体、主题里留空）。
	FontEastAsia string
}

// latinFace 西文那一格用哪个字族名。出厂三格全写黑体是刻意的（中文简历里西文只是零头），
// 主题给了西文族名才换成它。
func (t Theme) latinFace() string {
	if t.FontLatin != "" {
		return t.FontLatin
	}
	return "Microsoft YaHei"
}

// eastFace 中文那一格。
func (t Theme) eastFace() string {
	if t.FontEastAsia != "" {
		return t.FontEastAsia
	}
	return "Microsoft YaHei"
}

// fillXML 一段文字该用的颜色：主题给了色就写死，没给就跟随主题的 tx1。
func (t Theme) fillXML(color string) string {
	if color == "" {
		return `<a:solidFill><a:schemeClr val="tx1"/></a:solidFill>`
	}
	return `<a:solidFill><a:srgbClr val="` + xmlEscape(color) + `"/></a:solidFill>`
}

// shaper 按一份主题画一张幻灯片的三枚形状。
//
// 走方法而不是把 theme 一路当参数传给四个函数：主题在标题、正文、段落三层里都要读，
// 传参传三层就会有一层漏读——漏的那层静默用出厂色，而「标题是红的、正文是黑的」
// 会被读成主题只生效了一半。
type shaper struct{ th Theme }

// Build 从零拼一份合法的最小 pptx 写到 path。
//
// 零件全在手：presentation 引用 master 与各 slide，master 引用 layout 与 theme，
// layout 引用回 master，每张 slide 引用 layout。这套引用链是 doc_read 复述放映序的依据，
// 少一环「能写不能读」——而简历画布要的就是「写出去还能被读回来核对」。
// docTitle 为空时回落第一张的标题，再空落到「演示文稿」（文档属性不能是空串）。
// th 是版式主题，零值主题必须与不传主题的旧字节逐位相同（判据见 pptx_theme_test.go）。
func Build(path string, slides []Slide, docTitle string, th Theme) error {
	sh := shaper{th: th}
	n := len(slides)
	parts := make(map[string][]byte, 0)
	order := make([]string, 0, 6+2*n)

	// ── [Content_Types].xml ──
	var ct strings.Builder
	ct.WriteString(xmlHeader)
	ct.WriteString(`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` + "\n")
	ct.WriteString(`  <Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` + "\n")
	ct.WriteString(`  <Default Extension="xml" ContentType="application/xml"/>` + "\n")
	ct.WriteString(`  <Override PartName="/ppt/presentation.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.presentation.main+xml"/>` + "\n")
	ct.WriteString(`  <Override PartName="/ppt/slideMasters/slideMaster1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slideMaster+xml"/>` + "\n")
	ct.WriteString(`  <Override PartName="/ppt/slideLayouts/slideLayout1.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slideLayout+xml"/>` + "\n")
	ct.WriteString(`  <Override PartName="/ppt/theme/theme1.xml" ContentType="application/vnd.openxmlformats-officedocument.theme+xml"/>` + "\n")
	for i := 1; i <= n; i++ {
		ct.WriteString(fmt.Sprintf(`  <Override PartName="/ppt/slides/slide%d.xml" ContentType="application/vnd.openxmlformats-officedocument.presentationml.slide+xml"/>`+"\n", i))
	}
	ct.WriteString(`  <Override PartName="/docProps/core.xml" ContentType="application/vnd.openxmlformats-package.core-properties+xml"/>` + "\n")
	ct.WriteString(`  <Override PartName="/docProps/app.xml" ContentType="application/vnd.openxmlformats-officedocument.extended-properties+xml"/>` + "\n")
	ct.WriteString(`</Types>`)
	parts["[Content_Types].xml"] = []byte(ct.String())
	order = append(order, "[Content_Types].xml")

	// ── _rels/.rels ──
	parts["_rels/.rels"] = []byte(xmlHeader +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="ppt/presentation.xml"/>` +
		`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/package/2006/relationships/metadata/core-properties" Target="docProps/core.xml"/>` +
		`<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/extended-properties" Target="docProps/app.xml"/>` +
		`</Relationships>`)
	order = append(order, "_rels/.rels")

	// ── ppt/presentation.xml + rels ──
	var sldIdLst, presRels strings.Builder
	for i := 1; i <= n; i++ {
		sldIdLst.WriteString(fmt.Sprintf(`    <p:sldId id="%d" r:id="rId%d"/>`+"\n", 255+i, 1+i))
		presRels.WriteString(fmt.Sprintf(`  <Relationship Id="rId%d" Type="%s/slide" Target="slides/slide%d.xml"/>`+"\n",
			1+i, pptNSr, i))
	}
	parts["ppt/presentation.xml"] = []byte(xmlHeader +
		fmt.Sprintf(`<p:presentation xmlns:a="%s" xmlns:r="%s" xmlns:p="%s">`+"\n", pptNSa, pptNSr, pptNSp) +
		`  <p:sldMasterIdLst><p:sldMasterId id="2147483648" r:id="rId1"/></p:sldMasterIdLst>` + "\n" +
		`  <p:sldIdLst>` + "\n" + sldIdLst.String() + `  </p:sldIdLst>` + "\n" +
		`  <p:sldSz cx="12192000" cy="6858000" type="screen16x9"/>` + "\n" +
		`  <p:notesSz cx="6858000" cy="9144000"/>` + "\n" +
		`</p:presentation>`)
	order = append(order, "ppt/presentation.xml")

	parts["ppt/_rels/presentation.xml.rels"] = []byte(xmlHeader +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		fmt.Sprintf(`  <Relationship Id="rId1" Type="%s/slideMaster" Target="slideMasters/slideMaster1.xml"/>`+"\n", pptNSr) +
		presRels.String() +
		`</Relationships>`)
	order = append(order, "ppt/_rels/presentation.xml.rels")

	// ── slide master / layout / theme（静态底包） ──
	parts["ppt/slideMasters/slideMaster1.xml"] = []byte(slideMasterXML)
	order = append(order, "ppt/slideMasters/slideMaster1.xml")
	parts["ppt/slideMasters/_rels/slideMaster1.xml.rels"] = []byte(xmlHeader +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		fmt.Sprintf(`  <Relationship Id="rId1" Type="%s/slideLayout" Target="../slideLayouts/slideLayout1.xml"/>`+"\n", pptNSr) +
		fmt.Sprintf(`  <Relationship Id="rId2" Type="%s/theme" Target="../theme/theme1.xml"/>`+"\n", pptNSr) +
		`</Relationships>`)
	order = append(order, "ppt/slideMasters/_rels/slideMaster1.xml.rels")

	parts["ppt/slideLayouts/slideLayout1.xml"] = []byte(slideLayoutXML)
	order = append(order, "ppt/slideLayouts/slideLayout1.xml")
	parts["ppt/slideLayouts/_rels/slideLayout1.xml.rels"] = []byte(xmlHeader +
		`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
		fmt.Sprintf(`  <Relationship Id="rId1" Type="%s/slideMaster" Target="../slideMasters/slideMaster1.xml"/>`+"\n", pptNSr) +
		`</Relationships>`)
	order = append(order, "ppt/slideLayouts/_rels/slideLayout1.xml.rels")

	parts["ppt/theme/theme1.xml"] = []byte(themeXMLFor(th))
	order = append(order, "ppt/theme/theme1.xml")

	// ── slides ──
	for i, s := range slides {
		idx := i + 1
		parts[fmt.Sprintf("ppt/slides/slide%d.xml", idx)] = []byte(sh.slideXML(s))
		order = append(order, fmt.Sprintf("ppt/slides/slide%d.xml", idx))
		parts[fmt.Sprintf("ppt/slides/_rels/slide%d.xml.rels", idx)] = []byte(xmlHeader +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			fmt.Sprintf(`  <Relationship Id="rId1" Type="%s/slideLayout" Target="../slideLayouts/slideLayout1.xml"/>`+"\n", pptNSr) +
			`</Relationships>`)
		order = append(order, fmt.Sprintf("ppt/slides/_rels/slide%d.xml.rels", idx))
	}

	// ── docProps ──
	title := docTitle
	if title == "" {
		if len(slides) > 0 {
			title = slides[0].Title
		}
		if title == "" {
			title = "演示文稿"
		}
	}
	parts["docProps/core.xml"] = []byte(xmlHeader +
		`<cp:coreProperties xmlns:cp="http://schemas.openxmlformats.org/package/2006/metadata/core-properties" ` +
		`xmlns:dc="http://purl.org/dc/elements/1.1/" xmlns:dcterms="http://purl.org/dc/terms/" ` +
		`xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">` +
		`<dc:title>` + xmlEscape(title) + `</dc:title>` +
		`<dc:creator>WorkBuddy</dc:creator>` +
		`<cp:lastModifiedBy>WorkBuddy</cp:lastModifiedBy>` +
		`<dcterms:created xsi:type="dcterms:W3CDTF">2026-01-01T00:00:00Z</dcterms:created>` +
		`<dcterms:modified xsi:type="dcterms:W3CDTF">2026-01-01T00:00:00Z</dcterms:modified>` +
		`</cp:coreProperties>`)
	order = append(order, "docProps/core.xml")

	parts["docProps/app.xml"] = []byte(xmlHeader +
		`<Properties xmlns="http://schemas.openxmlformats.org/officeDocument/2006/extended-properties" ` +
		`xmlns:vt="http://schemas.openxmlformats.org/officeDocument/2006/docPropsVTypes">` +
		`<Application>WorkBuddy</Application>` +
		`<PresentationFormat>Widescreen</PresentationFormat>` +
		fmt.Sprintf(`<Slides>%d</Slides>`, n) +
		`</Properties>`)
	order = append(order, "docProps/app.xml")

	return ooxml.Build(path, order, parts)
}

// slideXML 一张幻灯片的零件：组图形 + 标题框 +（有强调色时）标题底线 + 正文框。
// 标题框与正文框都是**显式形状**（不是母版占位符），这样不依赖 layout 的占位符索引，
// 空白 layout 也能画——整份 pptx 因此只需一张 layout。
func (p shaper) slideXML(s Slide) string {
	var shapes strings.Builder
	shapes.WriteString(groupShape())
	shapeID := 2
	if s.Title != "" {
		shapes.WriteString(p.titleShape(shapeID, s.Title))
		shapeID++
		if p.th.Accent != "" {
			shapes.WriteString(p.ruleShape(shapeID))
			shapeID++
		}
	}
	shapes.WriteString(p.bodyShape(shapeID, s.Blocks))
	shapeID++

	return xmlHeader +
		fmt.Sprintf(`<p:sld xmlns:a="%s" xmlns:r="%s" xmlns:p="%s">`, pptNSa, pptNSr, pptNSp) + "\n" +
		`  <p:cSld>` + "\n" +
		`    <p:spTree>` + "\n" +
		shapes.String() +
		`    </p:spTree>` + "\n" +
		`  </p:cSld>` + "\n" +
		`  <p:clrMapOvr><a:masterClrMapping/></p:clrMapOvr>` + "\n" +
		`</p:sld>`
}

// groupShape spTree 的组节点：每个 slide 的树都以它开头，PowerPoint 要求它在。
func groupShape() string {
	return `      <p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr>` + "\n" +
		`      <p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/><a:chOff x="0" y="0"/><a:chExt cx="0" cy="0"/></a:xfrm></p:grpSpPr>` + "\n"
}

// titleShape 标题框（40pt 加粗）。
//
// 标题下面那条线**不在这里**：见 ruleShape 那段说明——它是一枚独立的形状。
func (p shaper) titleShape(id int, title string) string {
	return fmt.Sprintf(`      <p:sp>`+"\n"+
		`        <p:nvSpPr><p:cNvPr id="%d" name="Title"/><p:cNvSpPr><a:spLocks noGrp="1"/></p:cNvSpPr><p:nvPr/></p:nvSpPr>`+"\n", id) +
		`        <p:spPr><a:xfrm><a:off x="600000" y="450000"/><a:ext cx="10992000" cy="1100000"/></a:xfrm>` +
		`<a:prstGeom prst="rect"><a:avLst/></a:prstGeom><a:noFill/></p:spPr>` + "\n" +
		`        <p:txBody><a:bodyPr wrap="square" lIns="91440" tIns="45720" rIns="91440" bIns="45720"><a:normAutofit/></a:bodyPr><a:lstStyle/>` + "\n" +
		p.paragraph(plainPPr, 4000, true, p.th.Accent, title) +
		`        </p:txBody>` + "\n" +
		`      </p:sp>` + "\n"
}

// ruleShape 标题下方那条同色横线：一枚压扁的实心矩形。
//
// 为什么不用段落底线 a:lnB：真机量过——写进 a:pPr 的第一枚子元素（次序合规）之后，
// PowerPoint 照常打开、不报修复、也不画。既然「规范里允许」换不来「屏上有」，
// 就换成画法唯一的一种：自己占一个形状、自己带填充。这条线是九套模板最一致的视觉记号，
// 只把字染上色而无线，幻灯片看着还是「一份白底黑字」。
//
// 尺寸：粗 19050 EMU＝1.5 磅，横向与标题框对齐（同一个 x 与 cx），
// 纵向落在标题框下沿（450000+1100000）与正文框上沿（1750000）之间。
func (p shaper) ruleShape(id int) string {
	return fmt.Sprintf(`      <p:sp>`+"\n"+
		`        <p:nvSpPr><p:cNvPr id="%d" name="TitleRule"/><p:cNvSpPr/><p:nvPr/></p:nvSpPr>`+"\n"+
		`        <p:spPr><a:xfrm><a:off x="600000" y="%d"/><a:ext cx="10992000" cy="%d"/></a:xfrm>`+
		`<a:prstGeom prst="rect"><a:avLst/></a:prstGeom>`+
		`<a:solidFill><a:srgbClr val="%s"/></a:solidFill><a:ln><a:noFill/></a:ln></p:spPr>`+
		`        <p:txBody><a:bodyPr/><a:lstStyle/><a:p><a:endParaRPr lang="zh-CN"/></a:p></p:txBody>`+
		`      </p:sp>`+"\n",
		id, titleRuleY, ruleThickEMU, xmlEscape(p.th.Accent))
}

const (
	// titleRuleY 与 ruleThickEMU 都用 EMU（914400 EMU = 1 英寸）。
	titleRuleY   = 1580000
	ruleThickEMU = 19050
)

// bodyShape 正文框：块按传入次序逐段落进，字号由版式决定（小节 24pt、其余 18pt）。
//
// 小节那一档跟着强调色走（模板里 `.irow .co` 与公司名同色），正文两档跟着正文色走；
// 正文色没读到就回 schemeClr tx1，换主题时正文跟着动——那是出厂行为，不动它。
func (p shaper) bodyShape(id int, blocks []Block) string {
	var paras strings.Builder
	if len(blocks) == 0 {
		paras.WriteString(`<a:p><a:endParaRPr lang="zh-CN"/></a:p>`)
	} else {
		for _, b := range blocks {
			switch b.Kind {
			case KindHeading:
				paras.WriteString(p.paragraph(plainPPr, 2400, true, p.colorOfHeading(), b.Text))
			case KindBullet:
				paras.WriteString(p.paragraph(bulletPPr, 1800, false, p.th.BodyColor, b.Text))
			default:
				paras.WriteString(p.paragraph(plainPPr, 1800, false, p.th.BodyColor, b.Text))
			}
		}
	}
	return fmt.Sprintf(`      <p:sp>`+"\n"+
		`        <p:nvSpPr><p:cNvPr id="%d" name="Content"/><p:cNvSpPr/><p:nvPr/></p:nvSpPr>`+"\n", id) +
		`        <p:spPr><a:xfrm><a:off x="600000" y="1750000"/><a:ext cx="10992000" cy="4700000"/></a:xfrm>` +
		`<a:prstGeom prst="rect"><a:avLst/></a:prstGeom><a:noFill/></p:spPr>` + "\n" +
		`        <p:txBody><a:bodyPr wrap="square" lIns="91440" tIns="45720" rIns="91440" bIns="45720"><a:normAutofit/></a:bodyPr><a:lstStyle/>` + "\n" +
		paras.String() +
		`        </p:txBody>` + "\n" +
		`      </p:sp>` + "\n"
}

// 两族段落属性：项目符号那一枚带 marL/indent 与 buChar，普通段落是个空壳。
// 提成常量是因为它们与主题无关，而 paragraph 现在要吃 pPr 而不是一个 bool。
const (
	plainPPr  = `<a:pPr/>`
	bulletPPr = `<a:pPr marL="285750" indent="-285750"><a:buFont typeface="Arial"/><a:buChar char="•"/></a:pPr>`
)

// colorOfHeading 片内小节标题的字色：优先强调色，其次正文色，都没有就跟随主题。
func (p shaper) colorOfHeading() string {
	if p.th.Accent != "" {
		return p.th.Accent
	}
	return p.th.BodyColor
}

// paragraph 一段文字。字号单位是 1/100 磅（PowerPoint 的那把尺），字族按主题两枚各指一处，
// 中文标 zh-CN locale 否则 PowerPoint 会按日文字形排（「门」字的两点变成一横）。
//
// **子元素次序是承重的**：CT_TextCharacterProperties 是有序序列，填充组在 latin/ea/cs 之前。
// 把 solidFill 排到字族后面，PowerPoint 不报「文件需修复」、也不弹任何话，只是不认这枚填充——
// 字照旧是黑的。真机量过一次：那样写出来的七页幻灯片整页找不出一枚非灰像素。
func (p shaper) paragraph(pPr string, sz int, bold bool, color, text string) string {
	rPr := fmt.Sprintf(`<a:rPr lang="zh-CN" altLang="en-US" sz="%d" b="%t">%s`+
		`<a:latin typeface="%s"/><a:ea typeface="%s"/><a:cs typeface="%s"/></a:rPr>`,
		sz, bold, p.th.fillXML(color),
		xmlEscape(p.th.latinFace()), xmlEscape(p.th.eastFace()), xmlEscape(p.th.latinFace()))
	return `          <a:p>` + pPr +
		`<a:r>` + rPr + `<a:t>` + xmlEscape(text) + `</a:t></a:r>` +
		`</a:p>` + "\n"
}

// xmlEscape XML 文本转义：& < > " ' 五枚，顺序不能反（& 必须第一个换）。
func xmlEscape(s string) string {
	r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;")
	return r.Replace(s)
}

// xmlHeader 每个 part 的 XML 声明（standalone="yes"，与 Office 自己写的一致）。
const xmlHeader = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"

// ── 静态底包：slideMaster / slideLayout / theme ──

// slideMasterXML 一张空白母版：背景走主题色，正文样式给出 44/18/16pt 三档缺省。
const slideMasterXML = xmlHeader +
	`<p:sldMaster xmlns:a="` + pptNSa + `" xmlns:r="` + pptNSr + `" xmlns:p="` + pptNSp + `">` + "\n" +
	`  <p:cSld>` + "\n" +
	`    <p:bg><p:bgRef idx="1001"><a:schemeClr val="bg1"/></p:bgRef></p:bg>` + "\n" +
	`    <p:spTree>` + "\n" +
	`      <p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr>` + "\n" +
	`      <p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/><a:chOff x="0" y="0"/><a:chExt cx="0" cy="0"/></a:xfrm></p:grpSpPr>` + "\n" +
	`    </p:spTree>` + "\n" +
	`  </p:cSld>` + "\n" +
	`  <p:clrMap bg1="lt1" tx1="dk1" bg2="lt2" tx2="dk2" accent1="accent1" accent2="accent2" accent3="accent3" accent4="accent4" accent5="accent5" accent6="accent6" hlink="hlink" folHlink="folHlink"/>` + "\n" +
	`  <p:sldLayoutIdLst><p:sldLayoutId id="2147483649" r:id="rId1"/></p:sldLayoutIdLst>` + "\n" +
	`  <p:txStyles>` + "\n" +
	`    <p:titleStyle><a:lvl1pPr><a:defRPr sz="4400" b="1"/></a:lvl1pPr></p:titleStyle>` + "\n" +
	`    <p:bodyStyle><a:lvl1pPr><a:defRPr sz="1800"/></a:lvl1pPr><a:lvl2pPr><a:defRPr sz="1600"/></a:lvl2pPr></p:bodyStyle>` + "\n" +
	`    <p:otherStyle><a:lvl1pPr><a:defRPr sz="1800"/></a:lvl1pPr></p:otherStyle>` + "\n" +
	`  </p:txStyles>` + "\n" +
	`</p:sldMaster>`

// slideLayoutXML 一张 blank 版式（保住 preserve="1"，PowerPoint 才不会把它当临时件丢掉）。
const slideLayoutXML = xmlHeader +
	`<p:sldLayout xmlns:a="` + pptNSa + `" xmlns:r="` + pptNSr + `" xmlns:p="` + pptNSp + `" type="blank" preserve="1">` + "\n" +
	`  <p:cSld name="Blank">` + "\n" +
	`    <p:spTree>` + "\n" +
	`      <p:nvGrpSpPr><p:cNvPr id="1" name=""/><p:cNvGrpSpPr/><p:nvPr/></p:nvGrpSpPr>` + "\n" +
	`      <p:grpSpPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/><a:chOff x="0" y="0"/><a:chExt cx="0" cy="0"/></a:xfrm></p:grpSpPr>` + "\n" +
	`    </p:spTree>` + "\n" +
	`  </p:cSld>` + "\n" +
	`</p:sldLayout>`

// themeXMLFor 一份最小但合法的 Office 主题（clrScheme / fontScheme / fmtScheme 三件套齐全，
// 缺任何一件 PowerPoint 打开时会弹「修复」）。
//
// 主题只改 accent1 与 fontScheme 两处，dk1/lt1 那两枚系统色一律不碰：
// 母版的背景走 bg1（映射到 lt1）、正文默认走 tx1（映射到 dk1），动了它们就是把
// 「换个强调色」做成「整份反色」。fmtScheme 一枚字节都不动——那是 PowerPoint 校验的对象。
func themeXMLFor(th Theme) string {
	accent, major, minor, ea := "4472C4", "Calibri Light", "Calibri", ""
	if th.Accent != "" {
		accent = th.Accent
	}
	if th.FontLatin != "" {
		major, minor = th.FontLatin, th.FontLatin
	}
	if th.FontEastAsia != "" {
		ea = th.FontEastAsia
	}
	return xmlHeader +
		`<a:theme xmlns:a="` + pptNSa + `" name="Office Theme">` + "\n" +
		`  <a:themeElements>` + "\n" +
		`    <a:clrScheme name="Office">` + "\n" +
		`      <a:dk1><a:sysClr val="windowText" lastClr="000000"/></a:dk1>` + "\n" +
		`      <a:lt1><a:sysClr val="window" lastClr="FFFFFF"/></a:lt1>` + "\n" +
		`      <a:dk2><a:srgbClr val="44546A"/></a:dk2>` + "\n" +
		`      <a:lt2><a:srgbClr val="E7E6E6"/></a:lt2>` + "\n" +
		`      <a:accent1><a:srgbClr val="` + accent + `"/></a:accent1>` + "\n" +
		`      <a:accent2><a:srgbClr val="ED7D31"/></a:accent2>` + "\n" +
		`      <a:accent3><a:srgbClr val="A5A5A5"/></a:accent3>` + "\n" +
		`      <a:accent4><a:srgbClr val="FFC000"/></a:accent4>` + "\n" +
		`      <a:accent5><a:srgbClr val="5B9BD5"/></a:accent5>` + "\n" +
		`      <a:accent6><a:srgbClr val="70AD47"/></a:accent6>` + "\n" +
		`      <a:hlink><a:srgbClr val="0563C1"/></a:hlink>` + "\n" +
		`      <a:folHlink><a:srgbClr val="954F72"/></a:folHlink>` + "\n" +
		`    </a:clrScheme>` + "\n" +
		`    <a:fontScheme name="Office">` + "\n" +
		`      <a:majorFont><a:latin typeface="` + major + `"/><a:ea typeface="` + ea + `"/><a:cs typeface=""/></a:majorFont>` + "\n" +
		`      <a:minorFont><a:latin typeface="` + minor + `"/><a:ea typeface="` + ea + `"/><a:cs typeface=""/></a:minorFont>` + "\n" +
		`    </a:fontScheme>` + "\n" +
		`    <a:fmtScheme name="Office">` + "\n" +
		`      <a:fillStyleLst>` + "\n" +
		`        <a:solidFill><a:schemeClr val="phClr"><a:lumMod val="95000"/><a:lumOff val="5000"/></a:schemeClr></a:solidFill>` + "\n" +
		`        <a:gradFill rotWithShape="1"><a:gsLst><a:gs pos="0"><a:schemeClr val="phClr"><a:lumMod val="110000"/><a:satMod val="105000"/><a:tint val="67000"/></a:schemeClr></a:gs><a:gs pos="50000"><a:schemeClr val="phClr"><a:lumMod val="105000"/><a:satMod val="103000"/><a:tint val="73000"/></a:schemeClr></a:gs><a:gs pos="100000"><a:schemeClr val="phClr"><a:lumMod val="105000"/><a:satMod val="109000"/><a:tint val="81000"/></a:schemeClr></a:gs></a:gsLst><a:lin ang="5400000" scaled="0"/></a:gradFill>` + "\n" +
		`        <a:gradFill rotWithShape="1"><a:gsLst><a:gs pos="0"><a:schemeClr val="phClr"><a:satMod val="103000"/><a:lumMod val="102000"/><a:tint val="94000"/></a:schemeClr></a:gs><a:gs pos="50000"><a:schemeClr val="phClr"><a:satMod val="110000"/><a:lumMod val="100000"/><a:shade val="100000"/></a:schemeClr></a:gs><a:gs pos="100000"><a:schemeClr val="phClr"><a:lumMod val="99000"/><a:satMod val="120000"/><a:shade val="78000"/></a:schemeClr></a:gs></a:gsLst><a:lin ang="5400000" scaled="0"/></a:gradFill>` + "\n" +
		`      </a:fillStyleLst>` + "\n" +
		`      <a:lnStyleLst>` + "\n" +
		`        <a:ln w="6350" cap="flat" cmpd="sng" algn="ctr"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:prstDash val="solid"/><a:miter lim="800000"/></a:ln>` + "\n" +
		`        <a:ln w="12700" cap="flat" cmpd="sng" algn="ctr"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:prstDash val="solid"/><a:miter lim="800000"/></a:ln>` + "\n" +
		`        <a:ln w="19050" cap="flat" cmpd="sng" algn="ctr"><a:solidFill><a:schemeClr val="phClr"/></a:solidFill><a:prstDash val="solid"/><a:miter lim="800000"/></a:ln>` + "\n" +
		`      </a:lnStyleLst>` + "\n" +
		`      <a:effectStyleLst><a:effectStyle><a:effectLst/></a:effectStyle><a:effectStyle><a:effectLst/></a:effectStyle><a:effectStyle><a:effectLst/></a:effectStyle></a:effectStyleLst>` + "\n" +
		`      <a:bgFillStyleLst>` + "\n" +
		`        <a:solidFill><a:schemeClr val="phClr"/></a:solidFill>` + "\n" +
		`        <a:solidFill><a:schemeClr val="phClr"><a:tint val="95000"/><a:satMod val="170000"/></a:schemeClr></a:solidFill>` + "\n" +
		`        <a:gradFill rotWithShape="1"><a:gsLst><a:gs pos="0"><a:schemeClr val="phClr"><a:tint val="93000"/><a:satMod val="150000"/><a:shade val="98000"/><a:lumMod val="102000"/></a:schemeClr></a:gs><a:gs pos="50000"><a:schemeClr val="phClr"><a:tint val="98000"/><a:satMod val="130000"/><a:shade val="90000"/><a:lumMod val="103000"/></a:schemeClr></a:gs><a:gs pos="100000"><a:schemeClr val="phClr"><a:shade val="63000"/><a:satMod val="120000"/></a:schemeClr></a:gs></a:gsLst><a:lin ang="5400000" scaled="0"/></a:gradFill>` + "\n" +
		`      </a:bgFillStyleLst>` + "\n" +
		`    </a:fmtScheme>` + "\n" +
		`  </a:themeElements>` + "\n" +
		`</a:theme>`
}
