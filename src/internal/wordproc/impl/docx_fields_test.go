package impl

// 目录域这一族的判据：Word 画目录条目时把 Hyperlink 那枚字符样式摘掉（不蓝、不下划线），
// 尽管文件里那些 run 确实带着它。
//
// 出处是 wordcraft crates/docx/src/read/mod.rs:394-406 的 unstyle_toc_links，
// 它那句注释写明了是在 Word for Windows 里量出来的。这条规则只对「摘样式」生效，
// 域的指令文本一律不执行、页码也不重算——那些是另一格账。
//
// 夹具的写法照真实文档（那份 WOS 协议）的形状：目录条目是 <w:hyperlink w:anchor="_Toc…">，
// 没有 r:id；样式 id 是 a6/a7 这样的模板内部名，"Hyperlink" 住在 w:name 里。

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// fieldStyles 一条 Normal、两条字符样式。a6 就是内置 Hyperlink（name 对上才摘），
// a7 也带链接蓝与斜体，用来钉「名字不对的那一枚照旧参与」。
const fieldStyles = `<w:style w:type="paragraph" w:styleId="a" w:default="1"><w:name w:val="Normal"/></w:style>` +
	`<w:style w:type="character" w:styleId="a6"><w:name w:val="Hyperlink"/>` +
	`<w:rPr><w:u w:val="single"/><w:color w:val="0563C1"/></w:rPr></w:style>` +
	`<w:style w:type="character" w:styleId="a7"><w:name w:val="强调 2"/>` +
	`<w:rPr><w:i/><w:color w:val="0563C1"/></w:rPr></w:style>`

// fieldBody 五段，每段走一条摘/不摘的路；段序就是下面 p:N 的下标。
//
// 0 那一段里三条 run 各钉一条判据：目录域里的超链接摘样式；同一段里没挂 w:hyperlink 的
// 那一条照旧蓝；挂着链接却吃另一枚字符样式（还带直接格式）的那一条不许被顺带摘掉。
const fieldBody = `<w:p>` + // 0 目录域（TOC）
	`<w:r><w:fldChar w:fldCharType="begin"/></w:r>` +
	`<w:r><w:instrText xml:space="preserve"> TOC \o "1-3" \h \z \u </w:instrText></w:r>` +
	`<w:r><w:fldChar w:fldCharType="separate"/></w:r>` +
	`<w:hyperlink w:anchor="_Toc1" w:history="1"><w:r><w:rPr><w:rStyle w:val="a6"/></w:rPr><w:t>条目一</w:t></w:r></w:hyperlink>` +
	`<w:r><w:rPr><w:rStyle w:val="a6"/></w:rPr><w:t>域内不带链接</w:t></w:r>` +
	`<w:hyperlink w:anchor="_Toc2"><w:r><w:rPr><w:rStyle w:val="a7"/><w:color w:val="FF0000"/></w:rPr><w:t>另一枚样式</w:t></w:r></w:hyperlink>` +
	`<w:r><w:fldChar w:fldCharType="end"/></w:r>` +
	`</w:p>` +
	`<w:p><w:hyperlink w:anchor="_Toc9"><w:r><w:rPr><w:rStyle w:val="a6"/></w:rPr><w:t>域外链接</w:t></w:r></w:hyperlink></w:p>` + // 1 目录外：样子照旧
	`<w:p>` + // 2 一枚 PAGEREF 域：指令第一个词不是 TOC
	`<w:r><w:fldChar w:fldCharType="begin"/></w:r>` +
	`<w:r><w:instrText xml:space="preserve"> PAGEREF _Toc1 \h </w:instrText></w:r>` +
	`<w:r><w:fldChar w:fldCharType="separate"/></w:r>` +
	`<w:hyperlink w:anchor="_Toc1"><w:r><w:rPr><w:rStyle w:val="a6"/></w:rPr><w:t>页码</w:t></w:r></w:hyperlink>` +
	`<w:r><w:fldChar w:fldCharType="end"/></w:r>` +
	`</w:p>` +
	`<w:p>` + // 3 目录域里嵌一枚 PAGEREF：内层结束不许把外层一起弹掉，否则这条 run 落在「域外」
	`<w:r><w:fldChar w:fldCharType="begin"/></w:r>` +
	`<w:r><w:instrText xml:space="preserve"> TOC \o "1-3" </w:instrText></w:r>` +
	`<w:r><w:fldChar w:fldCharType="separate"/></w:r>` +
	`<w:r><w:fldChar w:fldCharType="begin"/></w:r>` +
	`<w:r><w:instrText xml:space="preserve"> PAGEREF _Toc9 </w:instrText></w:r>` +
	`<w:r><w:fldChar w:fldCharType="end"/></w:r>` +
	`<w:hyperlink w:anchor="_Toc3"><w:r><w:rPr><w:rStyle w:val="a6"/></w:rPr><w:t>内层之后仍摘</w:t></w:r></w:hyperlink>` +
	`<w:r><w:fldChar w:fldCharType="end"/></w:r>` +
	`</w:p>` +
	// 4 简式域：指令住在 w:instr 属性上，没有 fldChar 可配。
	`<w:p><w:fldSimple w:instr=" TOC \o &quot;1-3&quot; ">` +
	`<w:hyperlink w:anchor="_Toc4"><w:r><w:rPr><w:rStyle w:val="a6"/></w:rPr><w:t>简式目录</w:t></w:r></w:hyperlink>` +
	`</w:fldSimple></w:p>`

func measureFields(t *testing.T) []spi.ParaLayout {
	t.Helper()
	lay, err := NewDocxEngine().Measure(docxWith(t, fieldBody, fieldStyles))
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if len(lay.Paras) != 5 {
		t.Fatalf("段落数应该是 5，实得 %d", len(lay.Paras))
	}
	return lay.Paras
}

// TestTocLinkLosesHyperlinkStyle 目录条目里的那一枚超链接：样式摘掉，但只摘样式。
func TestTocLinkLosesHyperlinkStyle(t *testing.T) {
	runs := measureFields(t)[0].Runs
	if len(runs) != 3 {
		t.Fatalf("第一段该有 3 个文本节点（指令文本不算 run），实得 %d：%+v", len(runs), runs)
	}
	if r := runs[0]; r.Underline != "" || r.Color != "" {
		t.Errorf("目录条目还吃着 Hyperlink：u=%q color=%q", r.Underline, r.Color)
	}
	// 同一段里没被 w:hyperlink 裹着的那条：Word 照它文件的写法画蓝，我们不许一并摘掉。
	if r := runs[1]; r.Underline != "single" || r.Color != "0563C1" {
		t.Errorf("域内不带链接的 run 被顺手摘了：u=%q color=%q", r.Underline, r.Color)
	}
	// 摘的判据是「name 为 Hyperlink」：另一枚字符样式在目录里也照旧，而它的直接格式更不许动。
	r := runs[2]
	if !r.Italic || r.Color != "FF0000" {
		t.Errorf("目录里另一枚字符样式被摘掉了：italic=%v color=%q", r.Italic, r.Color)
	}
}

// TestTocScopeNotEveryField 只有 TOC 域管这件事：别的域、以及域外的链接都保留样子。
func TestTocScopeNotEveryField(t *testing.T) {
	paras := measureFields(t)
	if r := paras[1].Runs[0]; r.Underline != "single" || r.Color != "0563C1" {
		t.Errorf("目录外的超链接被摘了：u=%q color=%q", r.Underline, r.Color)
	}
	if r := paras[2].Runs[0]; r.Underline != "single" || r.Color != "0563C1" {
		t.Errorf("PAGEREF 域里的超链接被摘了（指令第一个词不是 TOC）：u=%q color=%q", r.Underline, r.Color)
	}
}

// TestTocFieldNestingKeepsOuter 嵌套域的结束标记只弹自己那一层。
func TestTocFieldNestingKeepsOuter(t *testing.T) {
	r := measureFields(t)[3].Runs[0]
	if r.Underline != "" || r.Color != "" {
		t.Errorf("内层域结束时把外层 TOC 一起丢了：u=%q color=%q", r.Underline, r.Color)
	}
}

// TestTocFldSimpleCounts 简式域的指令在属性上，同样算目录域。
func TestTocFldSimpleCounts(t *testing.T) {
	r := measureFields(t)[4].Runs[0]
	if r.Underline != "" || r.Color != "" {
		t.Errorf("<w:fldSimple w:instr=\"TOC…\"> 里的条目还吃着 Hyperlink：u=%q color=%q", r.Underline, r.Color)
	}
}

// TestTocInstrIsNotParagraphText 一条硬底线：域的指令文本不许变成段落正文。
//
// 这一格不是顺手写的——它钉的是「文本节点只认 w:t」那枚扫描口径。
// 指令一旦被当成正文，预览里就会在目录第一条前面多出「 TOC \o "1-3" \h \z \u 」这行字。
func TestTocInstrIsNotParagraphText(t *testing.T) {
	p := measureFields(t)[0]
	if !strings.Contains(p.Text, "条目一") || strings.Contains(p.Text, "TOC") {
		t.Errorf("段落的文字被指令污染：%q", p.Text)
	}
}

// TestTocRendersPlainEntries 出口那侧：摘掉的样式不许又从天上落回 HTML。
//
// 这里按**次数**判而不是按「那一段里有没有」判：目录条目与它的对照那条住在同一段里，
// 而摘掉样式的那一枚可能连 <span> 都不发（它没有任何属性了），拿片段找子串会量错。
func TestTocRendersPlainEntries(t *testing.T) {
	html := mustRender(t, docxWith(t, fieldBody, fieldStyles), spi.RenderOptions{}).HTML
	i0 := strings.Index(html, `data-anchor="p:0"`)
	i1 := strings.Index(html, `data-anchor="p:1"`)
	i2 := strings.Index(html, `data-anchor="p:2"`)
	if i0 < 0 || i1 <= i0 || i2 <= i1 {
		t.Fatalf("三段锚点没按顺序画出来（p:0=%d p:1=%d p:2=%d）：\n%s", i0, i1, i2, html)
	}
	seg := html[i0:i1]
	if n := strings.Count(seg, "#0563C1"); n != 1 {
		t.Errorf("第一段里链接蓝出现 %d 次（摘样式的那枚目录条目也算进来了）：%s", n, seg)
	}
	if n := strings.Count(seg, "text-decoration-line:underline"); n != 1 {
		t.Errorf("第一段里下划线出现 %d 次：%s", n, seg)
	}
	// 反向判据：目录外那一条照旧是蓝的——上面的计数不能靠「整篇都没蓝」蒙过去。
	rest := html[i1:i2]
	if !strings.Contains(rest, "#0563C1") {
		t.Errorf("目录外的超链接丢了链接蓝：%s", rest)
	}
}
