package impl

// 读数与版式 HTML 的判据。
//
// 每个数都从夹具里的 OOXML 原始属性值手推到磅（twips/20、半点/2），
// 推错一处就会断在数值上而不是断在代码上——所以每条期望值旁边都写着它自己的算式。

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
	"github.com/mowen/mowen-go/src/internal/wordproc/wml"
)

// layoutBody 三段：带全套直接格式的一段、列表段、空段；末尾一节 A4 两栏。
//
// 属性值都是刻意选的：每一个除以 20（或 2）都留得下精确商，夹紧与丢位这类错在这里没有藏身处。
const layoutBody = `<w:p>` +
	`<w:pPr><w:pStyle w:val="Heading1"/><w:outlineLvl w:val="0"/><w:jc w:val="center"/>` +
	`<w:spacing w:before="120" w:after="60" w:line="360" w:lineRule="auto"/>` +
	`<w:ind w:left="480" w:firstLineChars="200"/></w:pPr>` +
	`<w:r><w:rPr><w:b/><w:i/><w:sz w:val="32"/><w:color w:val="FF0000"/></w:rPr><w:t>标题</w:t></w:r>` +
	`<w:r><w:t>第二 &lt;段&gt;</w:t></w:r></w:p>` +
	`<w:p><w:pPr><w:numPr><w:ilvl w:val="0"/></w:numPr></w:pPr>` +
	`<w:r><w:rPr><w:u w:val="double"/><w:highlight w:val="yellow"/></w:rPr><w:t>列表项</w:t></w:r></w:p>` +
	`<w:p/>` +
	`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/>` +
	`<w:pgMar w:top="1440" w:right="1800" w:bottom="1440" w:left="1800" w:header="720" w:footer="720" w:gutter="0"/>` +
	`<w:cols w:space="708" w:num="2"/></w:sectPr>`

// stylesWithDefaultChar 一份只写了 rPrDefault 的样式表：14pt＝28 半点。
const stylesWithDefaultChar = `<w:docDefaults><w:rPrDefault><w:rPr>` +
	`<w:rFonts w:ascii="Times New Roman" w:eastAsia="SimSun"/><w:sz w:val="28"/>` +
	`</w:rPr></w:rPrDefault></w:docDefaults>`

// ──── 读数 ────

// TestMeasureParagraphDirectFormatting 段落那层的每个数都必须来自该段自己写的属性。
func TestMeasureParagraphDirectFormatting(t *testing.T) {
	path := docxWith(t, layoutBody, "")
	lay, err := NewDocxEngine().Measure(path)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if len(lay.Paras) != 3 {
		t.Fatalf("段落数应该是 3（含那枚空段），实得 %d", len(lay.Paras))
	}
	p := lay.Paras[0]
	if p.Anchor != "p:0" || p.Kind != "heading" || p.IsTable {
		t.Errorf("首段定位/kind 错了：%+v", p)
	}
	if p.StyleID != "Heading1" || p.Align != "center" {
		t.Errorf("样式 id 或对齐读错：%q / %q", p.StyleID, p.Align)
	}
	// w:spacing before=120 → 6pt；after=60 → 3pt；line=360 auto → 360/240 = 1.5 倍。
	if p.SpaceBeforePt != 6 || p.SpaceAfterPt != 3 || !p.HasSpacing {
		t.Errorf("段前段后距应该是 6pt/3pt，实得 %v/%v", p.SpaceBeforePt, p.SpaceAfterPt)
	}
	if p.Line == nil || p.Line.Rule != spi.LineRuleAuto || p.Line.Value != 1.5 {
		t.Errorf("行距应该是 auto 1.5 倍，实得 %+v", p.Line)
	}
	// w:ind left=480 twips → 24pt；firstLineChars=200 → 2 字符。两套单位各回各的，不许互换。
	if p.IndentLeftPt != 24 || p.IndentFirstChars != 2 || p.IndentFirstPt != 0 {
		t.Errorf("缩进两套单位读错：%+v", p)
	}
	if p.OutlineLevel != 0 || !p.HasOutline {
		t.Errorf("outlineLvl=0 必须算「写了级别」，实得 has=%v lvl=%v", p.HasOutline, p.OutlineLevel)
	}
	if p.Text != "标题第二 <段>" {
		t.Errorf("整段文字拼接错：%q", p.Text)
	}
	if len(p.Runs) != 2 {
		t.Fatalf("run 数应该是 2，实得 %d", len(p.Runs))
	}
	r0, r1 := p.Runs[0], p.Runs[1]
	// sz=32 半点 → 16pt；Extent 是字符数不是字节数（「标题」两字＝6 字节）。
	if r0.Anchor != "p:0.r:0" || r0.SizePt != 16 || !r0.Bold || !r0.Italic || r0.Color != "FF0000" {
		t.Errorf("首个 run 的字符格式错：%+v", r0)
	}
	// 「第二 <段>」＝第、二、空格、<、段、> 六枚字符（转义还原后按字计，不是按字节）。
	if r0.Extent != 2 || r1.Extent != 6 {
		t.Errorf("Extent 应该按字符数计（2 与 6），实得 %d 与 %d", r0.Extent, r1.Extent)
	}
	// 第二个 run 没写字号，样式表也没有 ⇒ 只能是那条内置缺省，且必须由警告点名。
	if r1.SizePt != wordCharSizePt {
		t.Errorf("没写字号的 run 应该回落内置 11pt，实得 %v", r1.SizePt)
	}
	if !hasNeedle(lay.Warnings, "resolve.rs:74") {
		t.Errorf("用了内置缺省字号却没警告：%+v", lay.Warnings)
	}
	if lay.Paras[1].Kind != "list" || lay.Paras[2].Kind != "paragraph" {
		t.Errorf("列表段与空段的 kind 错：%q / %q", lay.Paras[1].Kind, lay.Paras[2].Kind)
	}
	// 取层那句必须每次都在，而且必须点名剩下那四层：预览与 Word 的差眼下全住在那四层里，
	// 不报出来就有人来报「读数错了」。（这一条以前钉的是「命名样式未参与」，样式链接进来以后
	// 那句成了谎，判据换成钉新的边界——见 docx_style_chain_test.go 那批正向判据。）
	if !hasNeedle(lay.Warnings, "仍不参与") {
		t.Errorf("缺了取层与剩下四层那条警告：%+v", lay.Warnings)
	}
}

// TestMeasureAppliesDocDefaults docDefaults 是读数里唯一参与合并的样式层。
func TestMeasureAppliesDocDefaults(t *testing.T) {
	path := docxWith(t, `<w:p><w:r><w:t>无直接格式</w:t></w:r></w:p>`+
		`<w:p><w:pPr><w:spacing w:after="240"/></w:pPr>`+
		`<w:r><w:rPr><w:sz w:val="20"/></w:rPr><w:t>覆盖了字号</w:t></w:r></w:p>`,
		stylesWithDefaultChar)
	lay, err := NewDocxEngine().Measure(path)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	// 样式表写着 28 半点＝14pt，第一段没写 ⇒ 读回来必须是 14。
	if got := lay.Paras[0].Runs[0].SizePt; got != 14 {
		t.Errorf("默认字号没顶上去，应该是 14pt，实得 %v", got)
	}
	if got := lay.Paras[0].Runs[0].Font; got != "Times New Roman" {
		t.Errorf("默认西文字体没读回来：%q", got)
	}
	// 第二段自己写了 20 半点＝10pt，必须盖掉默认的 14pt。
	if got := lay.Paras[1].Runs[0].SizePt; got != 10 {
		t.Errorf("直接格式没盖住默认字号，实得 %v", got)
	}
	// 而 Defaults 那一格只报样式表真写的，不替 Word 补内置缺省。
	if lay.Defaults.Char.SizePt != 14 || lay.Defaults.Char.FontEastAsia != "SimSun" {
		t.Errorf("docDefaults 读数错：%+v", lay.Defaults.Char)
	}
	// w:spacing 只写了 after=240 → 12pt；before 两层都没写，必须是 0 而不是被编出来。
	if lay.Paras[1].SpaceAfterPt != 12 || lay.Paras[1].SpaceBeforePt != 0 {
		t.Errorf("段后距合并错：before=%v after=%v", lay.Paras[1].SpaceBeforePt, lay.Paras[1].SpaceAfterPt)
	}
	// 样式表写着字号，就不该出现那条内置缺省的警告。
	if hasNeedle(lay.Warnings, "resolve.rs:74") {
		t.Errorf("docDefaults 给了字号，不该报内置缺省：%+v", lay.Warnings)
	}
}

// TestMeasureSectionPageAndRange 节的版面量与「这一节包住到哪一段」。
func TestMeasureSectionPageAndRange(t *testing.T) {
	body := `<w:p><w:r><w:t>第一节</w:t></w:r></w:p>` +
		`<w:p><w:pPr><w:sectPr><w:pgSz w:w="12240" w:h="15840"/>` +
		`<w:pgMar w:top="1000" w:right="1000" w:bottom="1000" w:left="1000"/></w:sectPr></w:pPr>` +
		`<w:r><w:t>本节收尾</w:t></w:r></w:p>` +
		`<w:p><w:r><w:t>第二节</w:t></w:r></w:p>` +
		`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/>` +
		`<w:pgMar w:top="1440" w:right="1800" w:bottom="1440" w:left="1800"/></w:sectPr>`
	path := docxWith(t, body, "")
	lay, err := NewDocxEngine().Measure(path)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if len(lay.Sections) != 2 {
		t.Fatalf("应该读出两节（中间节住在段落名下），实得 %d", len(lay.Sections))
	}
	s0, s1 := lay.Sections[0], lay.Sections[1]
	// 中间节的 sectPr 挂在第 1 段（0 起）的 pPr 里，所以本节的 To 就是 1。
	if s0.Index != 0 || s0.To != 1 {
		t.Errorf("首节的收尾锚点应该是 p:1，实得 index=%v to=%v", s0.Index, s0.To)
	}
	// 12240/20=612、1000/20=50。
	if s0.Page.PageWPt != 612 || s0.Page.MarginTopPt != 50 {
		t.Errorf("首节版面量错：%+v", s0.Page)
	}
	// 末节包住剩下的一切：To 是最后一段。11906/20=595.3、1800/20=90。
	if s1.To != 2 || s1.Page.PageWPt != 595.3 || s1.Page.MarginLeftPt != 90 {
		t.Errorf("末节的范围或版面量错：to=%v page=%+v", s1.To, s1.Page)
	}
	if lay.Paras[1].Kind != "sectionBreak" {
		t.Errorf("带 sectPr 的那一段 kind 应该是 sectionBreak，实得 %q", lay.Paras[1].Kind)
	}
	// 两节的 pgMar 都没写页眉页脚距离 ⇒ 必须补成 36pt 并逐节点名（补数不点名就是假证词）。
	if s1.Page.HeaderPt != 36 || s1.Page.ColumnCount != 1 {
		t.Errorf("末节缺省版面量错：%+v", s1.Page)
	}
	for _, want := range []string{"第 0 节", "第 1 节"} {
		if !hasNeedle(lay.Warnings, want) {
			t.Errorf("补缺省的警告没点到 %s：%+v", want, lay.Warnings)
		}
	}
}

// TestMeasureNoSectionStillHasPage 没有 sectPr 的文档也要能预览，但补的数必须点名。
func TestMeasureNoSectionStillHasPage(t *testing.T) {
	path := docxWith(t, `<w:p><w:r><w:t>只有一段</w:t></w:r></w:p>`, "")
	lay, err := NewDocxEngine().Measure(path)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if len(lay.Sections) != 1 || lay.Sections[0].To != 0 {
		t.Fatalf("无 sectPr 时应该给一张缺省页面，实得 %+v", lay.Sections)
	}
	// 612×792pt、四边距 72pt：出处 wordcraft crates/doc/src/section.rs:700-716。
	pg := lay.Sections[0].Page
	if pg.PageWPt != 612 || pg.PageHPt != 792 || pg.MarginTopPt != 72 || pg.HeaderPt != 36 {
		t.Errorf("缺省版面量错：%+v", pg)
	}
	if pg.ColumnCount != 1 || pg.SectionStart != "nextPage" || pg.VerticalAlign != "top" {
		t.Errorf("缺省分栏/节起始/垂直对齐错：%+v", pg)
	}
	if pg.HasDocGrid {
		t.Error("文件没写 w:docGrid，读数不该声称有网格")
	}
	if !hasNeedle(lay.Warnings, "一个 w:sectPr 都没有") {
		t.Errorf("补了缺省版面量却没警告：%+v", lay.Warnings)
	}
}

// TestTypeThenMeasureRoundTrip 写进去的数必须原样读回来——这是 PageSetup 那份契约的唯一自动化牙。
func TestTypeThenMeasureRoundTrip(t *testing.T) {
	path := docxWith(t, a4Body, "")
	if _, err := NewDocxEngine().Type(path, &spi.TypesetRequest{
		Section: -1,
		Page: &spi.PagePatch{
			Landscape: wml.PBool(true), MarginLeftPt: wml.PFloat(96), MarginTopPt: wml.PFloat(48),
			ColumnCount: wml.PInt(1), VerticalAlign: wml.PStr("center"),
		}}); err != nil {
		t.Fatalf("Type 失败：%v", err)
	}
	lay, err := NewDocxEngine().Measure(path)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	pg := lay.Sections[0].Page
	// 横向由写侧对调长宽：A4 的 11906×16838 反过来是 841.9×595.3pt。
	if !pg.Landscape || pg.PageWPt != 841.9 || pg.PageHPt != 595.3 {
		t.Errorf("横竖页往返不符：land=%v %vx%v", pg.Landscape, pg.PageWPt, pg.PageHPt)
	}
	// 96 磅＝1920 twips、48 磅＝960 twips，读回来必须回到同一个磅值。
	if pg.MarginLeftPt != 96 || pg.MarginTopPt != 48 {
		t.Errorf("边距往返掉了：left=%v top=%v", pg.MarginLeftPt, pg.MarginTopPt)
	}
	if pg.VerticalAlign != "center" || pg.ColumnCount != 1 {
		t.Errorf("垂直对齐与分栏往返掉了：%+v", pg)
	}
	// 夹具原本 1800 twips＝90pt 的右边距没被点名，必须原样还在。
	if pg.MarginRightPt != 90 {
		t.Errorf("没点名的右边距被改写：%v", pg.MarginRightPt)
	}
	// 反向判据：这份夹具写着完整的 pgSz 与七属性 pgMar，读数就不许报「替你补了缺省」。
	if hasNeedle(lay.Warnings, "没写全纸张尺寸") {
		t.Errorf("版面量写全了还报补缺省：%+v", lay.Warnings)
	}
}

// ──── 版式 HTML ────

// TestRenderHTMLPageCSS 页面那一层的尺寸、边距、装订线与分栏都得是磅值原样落地。
func TestRenderHTMLPageCSS(t *testing.T) {
	path := docxWith(t, layoutBody, "")
	got := mustRender(t, path, spi.RenderOptions{})
	for _, needle := range []string{
		`width:595.3pt`, `min-height:841.9pt`, `box-sizing:border-box`,
		`padding-top:72pt`, `padding-right:90pt`, `padding-bottom:72pt`, `padding-left:90pt`,
		`column-count:2`, `column-gap:35.4pt`,
	} {
		if !strings.Contains(got.HTML, needle) {
			t.Errorf("版式 HTML 里少了 %s，产出：\n%s", needle, got.HTML)
		}
	}
	if got.Sections != 1 || got.Blocks != 3 {
		t.Errorf("计数错：sections=%v blocks=%v", got.Sections, got.Blocks)
	}
}

// TestRenderHTMLParagraphCSS 段落与 run 的样式必须来自读数，而不是浏览器的默认排版。
func TestRenderHTMLParagraphCSS(t *testing.T) {
	path := docxWith(t, layoutBody, "")
	got := mustRender(t, path, spi.RenderOptions{})
	for _, needle := range []string{
		`data-anchor="p:0" data-kind="heading" data-style="Heading1"`,
		`text-align:center`, `margin-top:6pt`, `margin-bottom:3pt`,
		`line-height:1.5`, `margin-left:24pt`, `text-indent:2em`,
		// 首个 run：16pt 加粗斜体红字。
		`<span style="font-size:16pt;font-weight:bold;font-style:italic;color:#FF0000">标题</span>`,
		// 列表段那枚 run：双下划线＋黄底（底色来自 spi.HighlightRGB 那张表，不是任意色）。
		`text-decoration-line:underline;text-decoration-style:double`,
		`background-color:#FFFF00`,
		// 空段必须占一行：没有那枚不换行空格，连续空段在预览里会塌成一条缝。
		// 行高由段末标记的字号撑起——夹具谁都没写字号，按内置缺省 11pt 落在 <p> 上。
		`<p data-anchor="p:2" data-kind="paragraph" style="margin-top:0pt;margin-bottom:0pt;font-size:11pt">&#160;</p>`,
	} {
		if !strings.Contains(got.HTML, needle) {
			t.Errorf("版式 HTML 里少了 %s，产出：\n%s", needle, got.HTML)
		}
	}
	// 反向判据：两处都没写字号以外的字体，就不许出现 font-family（编出来的字体名会被当成文件内容）。
	if strings.Contains(got.HTML, "font-family") {
		t.Errorf("没写字体时不许出现 font-family：\n%s", got.HTML)
	}
}

// TestRenderHTMLDocDefaultsFontStack 中西文字体在前、中日韩在后，浏览器才会按字形分派。
func TestRenderHTMLDocDefaultsFontStack(t *testing.T) {
	path := docxWith(t, `<w:p><w:r><w:t>混排 Abc 中文</w:t></w:r></w:p>`, stylesWithDefaultChar)
	got := mustRender(t, path, spi.RenderOptions{})
	needle := `<span style="font-family:'Times New Roman','SimSun';font-size:14pt">混排 Abc 中文</span>`
	if !strings.Contains(got.HTML, needle) {
		t.Errorf("字体栈应该是西文在前、中文兜后，期望：\n%s\n产出：\n%s", needle, got.HTML)
	}
}

// TestRenderHTMLEscapesDocumentText 文档文字里的尖括号必须只是文字。
//
// 这条判据的后果是实打实的：预览页把这段 HTML 插进 DOM，
// 未转义的文字就能变成元素——而那份文档的内容是外人写的。
func TestRenderHTMLEscapesDocumentText(t *testing.T) {
	path := docxWith(t, `<w:p><w:r><w:t>&lt;img src=x onerror=alert(1)&gt;</w:t></w:r></w:p>`, "")
	got := mustRender(t, path, spi.RenderOptions{})
	if strings.Contains(got.HTML, "<img") {
		t.Errorf("文档文字变成了标签：\n%s", got.HTML)
	}
	if !strings.Contains(got.HTML, "&lt;img src=x onerror=alert(1)&gt;") {
		t.Errorf("文字没按实体转义：\n%s", got.HTML)
	}
}

// TestRenderHTMLColorOnlyFromTable 颜色只认 RRGGBB，坏值整条不落声明。
//
// 不判这一条的话，一个 w:color val="red;xss" 就成了一段可执行样式；
// 而 Word 自己也是查表，非表内值根本不产生颜色。
func TestRenderHTMLColorOnlyFromTable(t *testing.T) {
	path := docxWith(t, `<w:p>`+
		`<w:r><w:rPr><w:color w:val="00FF00"/></w:rPr><w:t>正色</w:t></w:r>`+
		`<w:r><w:rPr><w:color w:val="auto"/></w:rPr><w:t>自动</w:t></w:r>`+
		`<w:r><w:rPr><w:color w:val="zzzzzz"/></w:rPr><w:t>坏值</w:t></w:r>`+
		`</w:p>`, "")
	got := mustRender(t, path, spi.RenderOptions{})
	if !strings.Contains(got.HTML, `color:#00FF00`) {
		t.Errorf("合法颜色没画：\n%s", got.HTML)
	}
	if strings.Contains(got.HTML, "auto") || strings.Contains(got.HTML, "zzzzzz") {
		t.Errorf("非法/auto 色值不该进样式：\n%s", got.HTML)
	}
}

// TestRenderHTMLCapIsNotSilent 上限截断必须点名从哪一段起没画。
func TestRenderHTMLCapIsNotSilent(t *testing.T) {
	path := docxWith(t, layoutBody, "")
	got := mustRender(t, path, spi.RenderOptions{MaxParagraphs: 2})
	if got.Blocks != 2 {
		t.Errorf("应该只画 2 段，实得 %d", got.Blocks)
	}
	if n := strings.Count(got.HTML, "<p "); n != 2 {
		t.Errorf("段落枚数应该是 2，实得 %d：\n%s", n, got.HTML)
	}
	if !hasNeedle(got.Warnings, "p:2") {
		t.Errorf("截断没点名起始锚点：%+v", got.Warnings)
	}
	// 上限默认值必须真存在，否则「不传」就等于无上限。
	if spi.DefaultRenderMax <= 0 {
		t.Error("默认上限必须是个正数")
	}
	// 读数的警告要一路带到产出里：预览页只看得到这一份。
	if !hasNeedle(got.Warnings, "仍不参与") {
		t.Errorf("产出没继承读数警告：%+v", got.Warnings)
	}
}

// ──── 小工具 ────

// mustRender 渲染并收下错误：判据只看 HTML，报错在这里等同于测试失败。
func mustRender(t *testing.T, path string, o spi.RenderOptions) *spi.Rendered {
	t.Helper()
	got, err := NewDocxEngine().RenderHTML(path, o)
	if err != nil {
		t.Fatalf("RenderHTML 失败：%v", err)
	}
	return got
}

// hasNeedle 警告里有没有这一句（措辞会变，判据只认关键词与出处）。
func hasNeedle(list []string, needle string) bool {
	for _, w := range list {
		if strings.Contains(w, needle) {
			return true
		}
	}
	return false
}

// ──── 封面那族判据：段末标记字号、分页符、行网格 ────
//
// 真实文档的封面靠十几枚空段把标题顶到页中，靠分页符把目录推到下一页；
// 空行多高、哪里翻页，读数与出口两侧都必须各自答对。

// pageGridBody 五段：段前分页、15pt 标记的空段、段首分页符、段中分页符、
// 显式不吸网格的段；末尾一节 A4＋行网格 312 twips＝15.6pt。
const pageGridBody = `<w:p><w:pPr><w:pageBreakBefore/><w:jc w:val="center"/></w:pPr>` +
	`<w:r><w:t>扉页</w:t></w:r></w:p>` +
	`<w:p><w:pPr><w:jc w:val="center"/><w:rPr><w:sz w:val="30"/></w:rPr></w:pPr></w:p>` +
	`<w:p><w:r><w:br w:type="page"/></w:r><w:r><w:t>新页起</w:t></w:r></w:p>` +
	`<w:p><w:r><w:t>段中</w:t></w:r><w:r><w:br w:type="page"/></w:r><w:r><w:t>断</w:t></w:r></w:p>` +
	`<w:p><w:pPr><w:snapToGrid w:val="0"/></w:pPr><w:r><w:t>不吸格</w:t></w:r></w:p>` +
	`<w:sectPr><w:pgSz w:w="11906" w:h="16838"/>` +
	`<w:pgMar w:top="1440" w:right="1800" w:bottom="1440" w:left="1800" w:header="851" w:footer="992" w:gutter="0"/>` +
	`<w:docGrid w:type="lines" w:linePitch="312"/></w:sectPr>`

func TestMeasureCoverFacts(t *testing.T) {
	path := docxWith(t, pageGridBody, "")
	lay, err := NewDocxEngine().Measure(path)
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if len(lay.Paras) != 5 {
		t.Fatalf("段落数应该是 5，实得 %d", len(lay.Paras))
	}
	// p0：段属性写了 pageBreakBefore；段里没有 br。
	if !lay.Paras[0].PageBreakBefore || lay.Paras[0].HasPageBreak {
		t.Errorf("p0 应该是段前分页（pageBreakBefore），实得 %+v",
			[]bool{lay.Paras[0].PageBreakBefore, lay.Paras[0].HasPageBreak})
	}
	// p1：空段，段末标记 sz=30 半点＝15pt——空行多高由它说了算。
	if m := lay.Paras[1].MarkSizePt; m != 15 {
		t.Errorf("空段的段末标记字号应该是 15pt，实得 %v", m)
	}
	if len(lay.Paras[1].Runs) != 0 {
		t.Errorf("空段不该有 run，实得 %d", len(lay.Paras[1].Runs))
	}
	// p2：br 在段首（前面没有文字）＝断点在段前，与 pageBreakBefore 同一侧。
	if !lay.Paras[2].PageBreakBefore || lay.Paras[2].HasPageBreak {
		t.Errorf("段首的 br 应该归到「段前分页」，实得 before=%v br=%v",
			lay.Paras[2].PageBreakBefore, lay.Paras[2].HasPageBreak)
	}
	// p3：br 前面有文字＝断点在段中，读数按「段里有分页符」报。
	if !lay.Paras[3].HasPageBreak || lay.Paras[3].PageBreakBefore {
		t.Errorf("段中的 br 应该按 HasPageBreak 报，实得 br=%v before=%v",
			lay.Paras[3].HasPageBreak, lay.Paras[3].PageBreakBefore)
	}
	// p4：显式 w:snapToGrid w:val="0"＝不吸网格。
	if !lay.Paras[4].SnapToGridOff {
		t.Errorf("snapToGrid val=0 没读出来：%+v", lay.Paras[4])
	}
	// 节上的行网格：type=lines、312 twips＝15.6pt。
	pg := lay.Sections[0].Page
	if !pg.HasDocGrid || pg.DocGridType != "lines" || pg.DocGridLinePitchPt != 15.6 {
		t.Errorf("行网格读数错：%+v", pg)
	}
}

func TestRenderHTMLCoverFacts(t *testing.T) {
	path := docxWith(t, pageGridBody, "")
	got := mustRender(t, path, spi.RenderOptions{})
	for _, needle := range []string{
		// 纸高与网格间距随 data 属性走：翻页与吸线都在预览页现场量，这里只递文件里写的数。
		`data-page-h="841.9pt"`, `data-grid="15.6pt"`,
		// 段前分页（p0 与段首 br 的 p2）、段中分页符（p3）、网格豁免（p4）。
		`data-page-break-before="1"`, `data-page-break="1"`, `data-nosnap="1"`,
		// 空段的行高支柱：段末标记的 15pt 落在 <p> 上。
		`style="text-align:center;margin-top:0pt;margin-bottom:0pt;font-size:15pt"`,
	} {
		if !strings.Contains(got.HTML, needle) {
			t.Errorf("版式 HTML 里少了 %s，产出：\n%s", needle, got.HTML)
		}
	}
	// 夹具没有页眉页脚，那条警告不许凭空出现。
	if hasNeedle(got.Warnings, "页眉页脚") {
		t.Errorf("没有页眉页脚引用却报了那条警告：%+v", got.Warnings)
	}
}

// TestRenderHTMLWarnsHeaderFooter 引用了页眉页脚但关系表里查不到目标时，必须说出来（不静默丢弃）。
func TestRenderHTMLWarnsHeaderFooter(t *testing.T) {
	path := docxWith(t, `<w:p><w:r><w:t>正文</w:t></w:r></w:p>`+
		`<w:sectPr><w:headerReference w:type="default" r:id="rIdH"/>`+
		`<w:footerReference w:type="default" r:id="rIdF"/>`+
		`<w:pgSz w:w="11906" w:h="16838"/>`+
		`<w:pgMar w:top="1440" w:right="1800" w:bottom="1440" w:left="1800" w:header="851" w:footer="992" w:gutter="0"/></w:sectPr>`, "")
	got := mustRender(t, path, spi.RenderOptions{})
	if !hasNeedle(got.Warnings, "页眉") {
		t.Errorf("有页眉页脚引用却没说查不到目标/不画：%+v", got.Warnings)
	}
	if !hasNeedle(got.Warnings, "页脚") {
		t.Errorf("有页脚引用却没说查不到目标/不画：%+v", got.Warnings)
	}
}
