package impl

// 页面类型与页眉页脚的判据：模板快照的另两半。
//
// 夹具是三节式中文模板的形状（封面一节、目录一节、正文一节，页眉页脚各一枚部件）：
// 这正是「样式表读得到、却把三类页面按同一套版式排」那个坑的现场——只读 styles.xml 的话，
// 封面/目录/正文的纸张、页眉页脚差异全看不见。
//
// 下面钉的数值都从夹具跑出来的产出抄的；改判据时若这里红了，先确认是判据变了还是夹具变了。

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// tplFullStyles 默认字号 21 半磅＝10.5pt，另有一条名为 header 的段落样式带下边线
// （中文模板的页眉横线几乎全住在这里，段自己一个字都不写）。
const tplFullStyles = `<w:docDefaults><w:rPrDefault><w:rPr>` +
	`<w:rFonts w:ascii="Times New Roman" w:eastAsia="宋体"/>` +
	`<w:sz w:val="21"/></w:rPr></w:rPrDefault></w:docDefaults>` +
	`<w:style w:type="paragraph" w:styleId="a"><w:name w:val="Normal"/>` +
	`<w:rPr><w:sz w:val="21"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="a3"><w:name w:val="header"/>` +
	`<w:pPr><w:jc w:val="center"/><w:pBdr><w:bottom w:val="single" w:sz="6"/></w:pBdr></w:pPr>` +
	`<w:rPr><w:sz w:val="18"/></w:rPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="a4"><w:name w:val="footer"/>` +
	`<w:pPr><w:jc w:val="right"/></w:pPr><w:rPr><w:sz w:val="18"/></w:rPr></w:style>`

// tplFullBody 三块内容 + 三个 sectPr（前两个挂在该节最后一段的 w:pPr 里，最后一个在 body 末尾）。
//
// 目录那一段按 Word 真会写的形状拆成五段：标题、域开始、两条条目、域结束——
// 判据是「段落起始偏移落在域区间内」，所以只有整段落在域里的那两条才会被算成目录条目。
const tplFullBody = `<w:p><w:pPr><w:jc w:val="center"/></w:pPr>` +
	`<w:r><w:rPr><w:sz w:val="52"/></w:rPr><w:t>项目验收报告</w:t></w:r></w:p>` +
	`<w:p><w:pPr><w:jc w:val="center"/></w:pPr>` +
	`<w:r><w:rPr><w:sz w:val="28"/></w:rPr><w:t>某某公司</w:t></w:r></w:p>` +
	`<w:p><w:pPr><w:sectPr><w:headerReference w:type="default" r:id="rIdH"/>` +
	`<w:footerReference w:type="default" r:id="rIdF"/>` +
	`<w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1440" w:bottom="1440" ` +
	`w:left="1800" w:right="1800" w:header="851" w:footer="992"/></w:sectPr></w:pPr></w:p>` +
	`<w:p><w:pPr><w:jc w:val="center"/></w:pPr>` +
	`<w:r><w:rPr><w:sz w:val="32"/></w:rPr><w:t>目 录</w:t></w:r></w:p>` +
	`<w:p><w:r><w:fldChar w:fldCharType="begin"/></w:r>` +
	`<w:r><w:instrText xml:space="preserve"> TOC \o "1-3" </w:instrText></w:r>` +
	`<w:r><w:fldChar w:fldCharType="separate"/></w:r></w:p>` +
	`<w:p><w:r><w:t>一、项目背景</w:t></w:r></w:p>` +
	`<w:p><w:r><w:t>二、验收结论</w:t></w:r></w:p>` +
	`<w:p><w:r><w:fldChar w:fldCharType="end"/></w:r></w:p>` +
	`<w:p><w:pPr><w:sectPr><w:headerReference w:type="default" r:id="rIdH"/>` +
	`<w:pgSz w:w="11906" w:h="16838"/></w:sectPr></w:pPr></w:p>` +
	`<w:p><w:r><w:t>正文第一段，说明项目背景与目标。</w:t></w:r></w:p>` +
	`<w:p><w:r><w:t>正文第二段。</w:t></w:r></w:p>` +
	`<w:sectPr><w:headerReference w:type="default" r:id="rIdH"/>` +
	`<w:footerReference w:type="default" r:id="rIdF"/>` +
	`<w:pgSz w:w="11906" w:h="16838"/><w:pgMar w:top="1440" w:bottom="1440" ` +
	`w:left="1800" w:right="1800" w:header="851" w:footer="992"/></w:sectPr>`

// tplHdr 页眉部件：一段，套 header 那条样式（居中与下边线都住在样式里）。
const tplHdr = `<w:p><w:pPr><w:pStyle w:val="a3"/></w:pPr>` +
	`<w:r><w:t>某某公司 · 内部资料</w:t></w:r></w:p>`

// tplFtr 页脚部件：一段右对齐，带一枚 PAGE 域。
const tplFtr = `<w:p><w:pPr><w:pStyle w:val="a4"/></w:pPr>` +
	`<w:r><w:fldChar w:fldCharType="begin"/></w:r>` +
	`<w:r><w:instrText xml:space="preserve"> PAGE </w:instrText></w:r>` +
	`<w:r><w:fldChar w:fldCharType="end"/></w:r>` +
	`<w:r><w:t>1</w:t></w:r></w:p>`

// docxTplFull 装配一份带样式表、页眉页脚部件与关系表的 docx。
func docxTplFull(t *testing.T, body, styles string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "tpl.docx")
	order := []string{"[Content_Types].xml", "_rels/.rels", "word/document.xml"}
	parts := map[string][]byte{
		"[Content_Types].xml": []byte(xmlHead +
			`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
			`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
			`<Default Extension="xml" ContentType="application/xml"/>` +
			`<Override PartName="/word/document.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>` +
			`<Override PartName="/word/styles.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.styles+xml"/>` +
			`<Override PartName="/word/header1.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.header+xml"/>` +
			`<Override PartName="/word/footer1.xml" ContentType=` +
			`"application/vnd.openxmlformats-officedocument.wordprocessingml.footer+xml"/></Types>`),
		"_rels/.rels": []byte(xmlHead +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rId1" ` +
			`Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" ` +
			`Target="word/document.xml"/></Relationships>`),
		"word/document.xml": []byte(xmlHead + "<w:document " + wNS + "><w:body>" + body +
			"</w:body></w:document>"),
		"word/_rels/document.xml.rels": []byte(xmlHead +
			`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
			`<Relationship Id="rIdS" Type="` + relsNS + `/styles" Target="styles.xml"/>` +
			`<Relationship Id="rIdH" Type="` + relsNS + `/header" Target="header1.xml"/>` +
			`<Relationship Id="rIdF" Type="` + relsNS + `/footer" Target="footer1.xml"/></Relationships>`),
		"word/header1.xml": []byte(xmlHead + "<w:hdr " + wNS + ">" + tplHdr + "</w:hdr>"),
		"word/footer1.xml": []byte(xmlHead + "<w:ftr " + wNS + ">" + tplFtr + "</w:ftr>"),
	}
	order = append(order, "word/_rels/document.xml.rels", "word/header1.xml", "word/footer1.xml")
	if styles != "" {
		parts["word/styles.xml"] = []byte(xmlHead + "<w:styles " + wNS + ">" + styles + "</w:styles>")
		order = append(order, "word/styles.xml")
	}
	if err := ooxml.Build(path, order, parts); err != nil {
		t.Fatalf("装配夹具失败：%v", err)
	}
	return path
}

// tplFullRead 跑一遍读侧。
func tplFullRead(t *testing.T) *spi.StyleTemplate {
	t.Helper()
	tpl, err := NewDocxEngine().ReadStyles(docxTplFull(t, tplFullBody, tplFullStyles))
	if err != nil {
		t.Fatalf("ReadStyles 报错：%v", err)
	}
	return tpl
}

// TestReadStylesPageKinds 三类页面各判对，且每条都带判据与确定度。
func TestReadStylesPageKinds(t *testing.T) {
	tpl := tplFullRead(t)
	var got []string
	for _, p := range tpl.Pages {
		got = append(got, p.Kind)
	}
	want := []string{spi.PageKindCover, spi.PageKindTOC, spi.PageKindBody}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("页型应为 %v，实得 %v（Pages=%+v）", want, got, tpl.Pages)
	}
	cover, toc, body := tpl.Pages[0], tpl.Pages[1], tpl.Pages[2]
	// 封面是版式特征推出来的：必须是「推测」，且判据逐条在。
	if cover.Certainty != spi.PageGuess {
		t.Fatalf("封面只能标推测（判据是版式特征而不是文件事实），实得 %q", cover.Certainty)
	}
	if len(cover.Evidence) < 3 {
		t.Fatalf("封面判据至少要逐条写出居中/字号倍数/段数，实得 %v", cover.Evidence)
	}
	// 目录是文件里写明的 TOC 域：确定档，且要点出落了几段。
	if toc.Certainty != spi.PageCertain {
		t.Fatalf("目录有 TOC 域，应标确定，实得 %q", toc.Certainty)
	}
	if !strings.Contains(strings.Join(toc.Evidence, "；"), "TOC") {
		t.Fatalf("目录判据必须指向 TOC 域，实得 %v", toc.Evidence)
	}
	// 封面与正文的纸张边距必须各自带出来（这正是「只读样式表」看不见的那一层）。
	if cover.Page.PageWPt == 0 || body.Page.PageWPt == 0 {
		t.Fatalf("每类页面都要带自己的页面设置，实得封面 %+v、正文 %+v", cover.Page, body.Page)
	}
	if cover.Page.MarginLeftPt != 90 {
		t.Fatalf("封面左边距应为 90pt（1800 twips），实得 %v", cover.Page.MarginLeftPt)
	}
	// 段落区间必须首尾相接且覆盖整篇（漏块会让「有几类页面」这个数变小）。
	if cover.From != 0 || cover.To != 2 {
		t.Fatalf("封面应占第 0–2 段，实得 %d–%d", cover.From, cover.To)
	}
	if body.From != toc.To+1 {
		t.Fatalf("目录与正文之间不许有空洞：目录到 %d，正文从 %d 起", toc.To, body.From)
	}
	// 封面共 3 段、其中 2 段有文字。
	if cover.Paras != 3 || cover.TextParas != 2 {
		t.Fatalf("封面段数应为 3（2 段有字），实得 %d（%d）", cover.Paras, cover.TextParas)
	}
	if cover.MaxSizePt != 26 {
		t.Fatalf("封面最大字号应读到 26pt（sz=52 半磅），实得 %v", cover.MaxSizePt)
	}
	if cover.BodySizePt != 10.5 {
		t.Fatalf("正文默认字号应为 10.5pt（docDefaults sz=21），实得 %v", cover.BodySizePt)
	}
	if !strings.Contains(cover.Sample, "项目验收报告") {
		t.Fatalf("封面样例文字应带上标题，实得 %q", cover.Sample)
	}
	// 每类页面要说清这一节引用了哪些页眉页脚。
	if len(cover.HfRefs) == 0 || !strings.Contains(strings.Join(cover.HfRefs, "、"), "页眉") {
		t.Fatalf("封面节引用了页眉，HfRefs 应点名，实得 %v", cover.HfRefs)
	}
}

// TestReadStylesHfStyles 页眉页脚逐枚读到：范围、位置、每段的样式/对齐/字号/下边线/页码域。
func TestReadStylesHfStyles(t *testing.T) {
	tpl := tplFullRead(t)
	var hdr, ftr *spi.HfStyle
	for i := range tpl.HfStyles {
		switch tpl.HfStyles[i].Kind {
		case "页眉":
			hdr = &tpl.HfStyles[i]
		case "页脚":
			ftr = &tpl.HfStyles[i]
		}
	}
	if hdr == nil || ftr == nil {
		t.Fatalf("页眉与页脚都该读到，实得 %+v", tpl.HfStyles)
	}
	if hdr.Scope != "默认" || hdr.Part != "word/header1.xml" {
		t.Fatalf("页眉应为默认范围、部件 word/header1.xml，实得 %q / %q", hdr.Scope, hdr.Part)
	}
	// 三节都引用了同一枚页眉：只存一条，节号全记上（否则面板会把同一段文字列三遍）。
	if len(hdr.Sections) != 3 {
		t.Fatalf("三节共用一枚页眉，Sections 应为 [0 1 2]，实得 %v", hdr.Sections)
	}
	// 距边界取首个引用它的那一节：w:header=851 twips＝42.55pt。
	if !hdr.HasOffset || hdr.OffsetPt != 42.55 {
		t.Fatalf("页眉距上边界应为 42.55pt，实得 %v（has=%v）", hdr.OffsetPt, hdr.HasOffset)
	}
	if len(hdr.Lines) != 1 {
		t.Fatalf("页眉部件里只有一段，实得 %d 段", len(hdr.Lines))
	}
	l := hdr.Lines[0]
	if l.Text != "某某公司 · 内部资料" {
		t.Fatalf("页眉文字应原样读到，实得 %q", l.Text)
	}
	// 样式链给的那一层必须叠进来：居中与下边线都写在 header 那条样式上，段自己一个字没写。
	if l.Align != "center" {
		t.Fatalf("页眉居中来自 header 样式（w:jc=center），实得对齐 %q", l.Align)
	}
	if l.BorderBottom.Val != "single" {
		t.Fatalf("页眉下边线来自 header 样式的 pBdr，实得 %q", l.BorderBottom.Val)
	}
	if l.SizePt != 9 {
		t.Fatalf("页眉字号应为 9pt（样式 sz=18 半磅），实得 %v", l.SizePt)
	}
	if l.StyleID != "a3" {
		t.Fatalf("页眉段落的样式 id 应读到 a3，实得 %q", l.StyleID)
	}
	// 页脚：右对齐 + PAGE 域。
	if !ftr.HasOffset || ftr.OffsetPt != 49.6 {
		t.Fatalf("页脚距下边界应为 49.6pt（w:footer=992 twips），实得 %v", ftr.OffsetPt)
	}
	if len(ftr.Lines) != 1 || ftr.Lines[0].Align != "right" {
		t.Fatalf("页脚右对齐来自 footer 样式，实得 %+v", ftr.Lines)
	}
	if !ftr.Lines[0].PageField {
		t.Fatalf("页脚里有 PAGE 域，PageField 必须为真")
	}
	if hdr.Lines[0].PageField {
		t.Fatalf("页眉里没有页码域，PageField 不该为真")
	}
}

// TestReadStylesPagesSingleSection 没有分节符、没有显式分页的文档：只有一块，按排除法归正文。
//
// 这一条钉的是「不猜」：Go 侧算不出物理页边界，所以单节文档绝不该凭空冒出「封面」。
func TestReadStylesPagesSingleSection(t *testing.T) {
	body := `<w:p><w:pPr><w:jc w:val="center"/></w:pPr>` +
		`<w:r><w:rPr><w:sz w:val="52"/></w:rPr><w:t>大标题</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t>正文第一段。</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t>正文第二段。</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t>正文第三段。</w:t></w:r></w:p>` +
		`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/></w:sectPr>`
	tpl, err := NewDocxEngine().ReadStyles(docxWith(t, body, tplFullStyles))
	if err != nil {
		t.Fatalf("ReadStyles 报错：%v", err)
	}
	if len(tpl.Pages) != 1 {
		t.Fatalf("单节且无显式分页，只应有一块，实得 %+v", tpl.Pages)
	}
	if p := tpl.Pages[0]; p.Kind != spi.PageKindBody {
		t.Fatalf("三行正文不该被判成封面（居中的只有标题那一段），实得 %q：%v", p.Kind, p.Evidence)
	}
}

// TestReadStylesHfMissingPart 引用指向包内不存在的部件：不报错，记一句说明并跳过这一枚。
func TestReadStylesHfMissingPart(t *testing.T) {
	body := `<w:p><w:r><w:t>正文</w:t></w:r></w:p>` +
		`<w:sectPr><w:headerReference w:type="default" r:id="rId404"/>` +
		`<w:pgSz w:w="11906" w:h="16838"/></w:sectPr>`
	tpl, err := NewDocxEngine().ReadStyles(docxTplFull(t, body, tplFullStyles))
	if err != nil {
		t.Fatalf("部件缺失不该让读样式表失败：%v", err)
	}
	if len(tpl.HfStyles) != 0 {
		t.Fatalf("查不到部件时不该凭空造一条页眉，实得 %+v", tpl.HfStyles)
	}
	if !strings.Contains(strings.Join(tpl.Warnings, "；"), "rId404") {
		t.Fatalf("缺部件必须点名，Warnings=%v", tpl.Warnings)
	}
}
