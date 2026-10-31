package impl

// 段落边框（w:pBdr）的判据。这一族只有两个来源会出错，两条各钉一处：
//
//   - **叠层**：中文模板的页眉底线不住在页眉那一段上，它住在那段 w:pStyle 指向的样式里
//     （实测颖网科技WOS多媒体系统对接协议.docx：header1.xml 的段只写 pStyle，
//     那条 bottom 全在 w:name="header" 的样式里）。叠层少走一层，预览的每张纸就少一条线，
//     而对拍的 Word 截图里它有。
//   - **出口**：读到了不等于画得出。CSS 的一条 border-*- 怎么落、什么情况下整条不落，
//     是另一层判据，与单元格边框共用同一个发射器。
//
// 另钉一条反向的：这一族**只读不写**——补丁里只点边框必须回「没东西可改」，
// 而样式表里已有的 w:pBdr 在改别的字段时必须原样还在。

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
	"github.com/mowen/mowen-go/src/internal/wordproc/wml"
)

// pbdrStyles 两条带边框的段落样式：
//   - "Boxed" 上边 1 磅红实线、下边 1.5 磅双线（sz 的单位是 1/8 磅：8→1pt、12→1.5pt）；
//   - "NoBottom" 下边点名 w:val="none"——那是「写过、且写的是没线」，
//     与「没写」在叠层里是两种意见，必须分得开。
const pbdrStyles = `<w:style w:type="paragraph" w:styleId="Boxed"><w:name w:val="boxed"/>` +
	`<w:pPr><w:pBdr><w:top w:val="single" w:sz="8" w:space="1" w:color="FF0000"/>` +
	`<w:bottom w:val="double" w:sz="12"/></w:pBdr></w:pPr></w:style>` +
	`<w:style w:type="paragraph" w:styleId="NoBottom"><w:name w:val="no bottom"/>` +
	`<w:pPr><w:pBdr><w:bottom w:val="none"/></w:pBdr></w:pPr></w:style>`

// pbdrBody 四段，各走一条叠层路径。下标写在行尾，判据按它取段。
const pbdrBody = `<w:p><w:pPr><w:pStyle w:val="Boxed"/></w:pPr><w:r><w:t>全靠样式</w:t></w:r></w:p>` + // 0 段自己一个字没写
	`<w:p><w:pPr><w:pStyle w:val="Boxed"/>` +
	`<w:pBdr><w:bottom w:val="none"/></w:pBdr></w:pPr><w:r><w:t>直接格式关掉</w:t></w:r></w:p>` + // 1 直接点名 none，盖掉样式那条双线
	`<w:p><w:pPr><w:pStyle w:val="NoBottom"/>` +
	`<w:pBdr><w:bottom w:val="single" w:sz="4"/></w:pBdr></w:pPr><w:r><w:t>直接格式画回来</w:t></w:r></w:p>` + // 2 样式写没线，段写 hairline（sz=4 → 0.5pt）
	`<w:p><w:pPr><w:pBdr><w:start w:val="single" w:sz="16" w:color="00FF00"/>` +
	`<w:end w:val="dotted" w:sz="8"/></w:pBdr></w:pPr><w:r><w:t>start 与 end 别名</w:t></w:r></w:p>` // 3  bidi 别名：start＝左边、end＝右边

func measurePbdr(t *testing.T) []spi.ParaLayout {
	t.Helper()
	lay, err := NewDocxEngine().Measure(docxWith(t, pbdrBody, pbdrStyles))
	if err != nil {
		t.Fatalf("Measure 失败：%v", err)
	}
	if len(lay.Paras) != 4 {
		t.Fatalf("段落数应该是 4，实得 %d", len(lay.Paras))
	}
	return lay.Paras
}

// TestParaBorderReadFromStyleChain 边框从样式链下来，数值按 1/8 磅原样进读数。
func TestParaBorderReadFromStyleChain(t *testing.T) {
	p := measurePbdr(t)[0]
	if p.BorderTop.Val != "single" || p.BorderTop.SzEighthPt != 8 || p.BorderTop.Color != "FF0000" {
		t.Errorf("样式里的上边框读错：%+v", p.BorderTop)
	}
	if p.BorderBottom.Val != "double" || p.BorderBottom.SzEighthPt != 12 {
		t.Errorf("样式里的下边框读错：%+v", p.BorderBottom)
	}
	// 左右两边样式与段都没写：留零值（Val==""），不是「写了没线」。
	if p.BorderLeft.Val != "" || p.BorderRight.Val != "" {
		t.Errorf("没写的两边凭空有了取值：%+v / %+v", p.BorderLeft, p.BorderRight)
	}
	// w:space 按裁定不读：spi.Border 里根本没有那一位，读进来也没人用。
	// 反向钉子：段自己没写 pStyle 之外的属性，字号那一路不该被边框牵连。
	if p.StyleID != "Boxed" {
		t.Errorf("样式 id 该是该段自己写的那一条，实得 %q", p.StyleID)
	}
}

// TestParaBorderDirectFormatWinsAndNoneIsPresent 叠层的两侧：直接点名 none 盖掉样式的双线，
// 而样式点名 none 时段自己写 single 又把它画回来。
//
// 这一格钉的是「在场」与「缺席」的区别：Val=="" 才是没写，"none" 是写了。
// 两者混成一个，段就再也关不掉样式给的线（也再也不能凭空画出一条链上没有的线）。
func TestParaBorderDirectFormatWinsAndNoneIsPresent(t *testing.T) {
	paras := measurePbdr(t)
	off := paras[1]
	if off.BorderBottom.Val != "none" {
		t.Errorf("直接格式那条 w:val=\"none\" 没盖住样式的双线：%+v", off.BorderBottom)
	}
	// 没点名的上边仍来自样式——关掉一条不该顺手抹掉另外三条。
	if off.BorderTop.Val != "single" || off.BorderTop.SzEighthPt != 8 {
		t.Errorf("盖一条边把别边一起顶掉了：%+v", off.BorderTop)
	}
	on := paras[2]
	if on.BorderBottom.Val != "single" || on.BorderBottom.SzEighthPt != 4 {
		t.Errorf("样式写没线、段写 single，叠完应该是 single/0.5pt：%+v", on.BorderBottom)
	}
}

// TestParaBorderCSS 出口那侧：三线宽不足 1 磅时按 hairline（1px）落，
// 颜色 auto 整条不写色，w:val="none" 的那条边整条不落。
func TestParaBorderCSS(t *testing.T) {
	got := mustRender(t, docxWith(t, pbdrBody, pbdrStyles), spi.RenderOptions{})
	// 段 0：1 磅（sz=8）刚好到 1 磅那一档，按磅落；1.5 磅双线同一条规则。
	// 段 2：sz=4 即 0.5 磅，不足 1 磅——按 1px，否则屏幕上那条线直接消失。
	for _, needle := range []string{
		`border-top:1pt solid #FF0000`,
		`border-bottom:1.5pt double`,
		`border-bottom:1px solid`,
	} {
		if !strings.Contains(got.HTML, needle) {
			t.Errorf("版式 HTML 里少了 %s，产出：\n%s", needle, got.HTML)
		}
	}
	if strings.Contains(got.HTML, `border-bottom:1.5pt double#`) ||
		strings.Contains(got.HTML, `border-bottom:1.5pt double;`) {
		t.Errorf("双线那条本没有颜色（w:color 缺席＝auto），不许凭空补一个：\n%s", got.HTML)
	}
	// 段 1 关掉下边之后，那条 p 上只剩上边。
	if line := paraTag(t, got.HTML, "直接格式关掉"); !strings.Contains(line, "border-top") ||
		strings.Contains(line, "border-bottom") {
		t.Errorf("w:val=\"none\" 那条边照样落了 CSS：%s", line)
	}
	// 反向判据：段 0 一处左右边都没写，那条 p 上不许出现它们。
	if line := paraTag(t, got.HTML, "全靠样式"); strings.Contains(line, "border-left") ||
		strings.Contains(line, "border-right") {
		t.Errorf("没写的边被凭空画出来了：%s", line)
	}
}

// TestParaBorderStartEndAliases w:start / w:end 是 left / right 的同义写法
// （CT_PBdr 与 w:tcBorders 共用这一族元素名），认漏一边就是那条线整个不见。
func TestParaBorderStartEndAliases(t *testing.T) {
	p := measurePbdr(t)[3]
	if p.BorderLeft.Val != "single" || p.BorderLeft.SzEighthPt != 16 || p.BorderLeft.Color != "00FF00" {
		t.Errorf("w:start 没落到左边：%+v", p.BorderLeft)
	}
	if p.BorderRight.Val != "dotted" || p.BorderRight.SzEighthPt != 8 {
		t.Errorf("w:end 没落到右边：%+v", p.BorderRight)
	}
	got := mustRender(t, docxWith(t, pbdrBody, pbdrStyles), spi.RenderOptions{})
	// sz=16 个 1/8 磅＝2 磅按磅落；sz=8＝1 磅，恰好踩到那一档的上沿。
	for _, needle := range []string{`border-left:2pt solid #00FF00`, `border-right:1pt dotted`} {
		if !strings.Contains(got.HTML, needle) {
			t.Errorf("版式 HTML 里少了 %s，产出：\n%s", needle, got.HTML)
		}
	}
}

// paraTag 取出「文字所在的那条 <p …> 开标签」，判据要落在**那一条** p 上，
// 而不是整份产出里——四段同表，整份搜索会让别的段的边框替它过关。
func paraTag(t *testing.T, html, text string) string {
	t.Helper()
	at := strings.Index(html, ">"+text+"<")
	if at < 0 {
		t.Fatalf("这一段没画出来：%s", text)
	}
	start := strings.LastIndex(html[:at], "<p ")
	if start < 0 {
		t.Fatalf("段落开标签没找到：%s", text)
	}
	return html[start:at]
}

// TestParaBorderFromHeaderStyle 承重的那一格：页眉下方那条横线只写在样式里。
//
// 页眉部件里的段落除了一枚 w:pStyle 什么都没写，所以「预览里有没有这条线」完全取决于
// 叠层是否把 header 样式的 pBdr 递到页眉那一段上。这条就是基准图与预览之间那眼可见的差。
func TestParaBorderFromHeaderStyle(t *testing.T) {
	const styles = `<w:style w:type="paragraph" w:styleId="a" w:default="1">` +
		`<w:name w:val="Normal"/><w:rPr><w:sz w:val="18"/></w:rPr></w:style>` +
		`<w:style w:type="paragraph" w:styleId="a3"><w:name w:val="header"/>` +
		`<w:pPr><w:pBdr><w:bottom w:val="single" w:sz="6" w:space="1" w:color="auto"/></w:pBdr>` +
		`<w:jc w:val="center"/></w:pPr></w:style>`
	body := `<w:p><w:r><w:t>正文</w:t></w:r></w:p>` +
		`<w:sectPr><w:headerReference w:type="default" r:id="rIdH"/>` +
		`<w:pgSz w:w="11906" w:h="16838"/>` +
		`<w:pgMar w:top="1440" w:right="1800" w:bottom="1440" w:left="1800" w:header="851" w:footer="992" w:gutter="0"/>` +
		`</w:sectPr>`
	header := `<w:p><w:pPr><w:pStyle w:val="a3"/></w:pPr><w:r><w:t>公司抬头</w:t></w:r></w:p>`
	got := mustRender(t, docxWithHeaderPart(t, body, styles, header), spi.RenderOptions{})

	hdr := got.HTML[strings.Index(got.HTML, `class="wp-hf wp-header"`):]
	if i := strings.Index(hdr, `</div>`); i >= 0 {
		hdr = hdr[:i]
	}
	// sz=6 个 1/8 磅＝0.75pt，不足 1 磅那一档 → hairline；color=auto → 不写色。
	if !strings.Contains(hdr, `border-bottom:1px solid`) {
		t.Errorf("页眉样式里那条底线没落到页眉段上：%s", hdr)
	}
	if !strings.Contains(hdr, `text-align:center`) {
		t.Errorf("同一条样式里的居中丢了（边框与居中是一起下来的）：%s", hdr)
	}
	// 反向判据：w:color="auto" 不许被当成颜色值抄进 CSS。
	// 那会产出一条 border-bottom:… solid #auto——浏览器判定整条声明非法，线当场消失，
	// 比不写色更糟（不写是 currentColor，正是 Word 那条「自动」的意思）。
	if strings.Contains(hdr, `#auto`) {
		t.Errorf("auto 被当成 RRGGBB 抄进 CSS：%s", hdr)
	}
	// 反向：正文那一段吃的是默认样式 "a"，链上没有边框，不许蹭到这条线。
	if bodyP := got.HTML[:strings.Index(got.HTML, `class="wp-hf wp-header"`)]; strings.Contains(bodyP, "border-bottom") {
		t.Errorf("正文段凭空画出了页眉那条线：%s", bodyP)
	}
}

// TestParaBorderPatchIsReadOnly 只点边框地改一条**已有**样式，必须判成「没东西可改」。
//
// 这一族没有发射器（paraSlots 不产 w:pBdr）。若把它算进 ParaPatch.Empty()，
// 补丁会穿过校验、在发射器里摊成零枚 slot——回执写着「已应用」而文件一个字节没动，
// 正是本模块那条「什么都没改的 pPr」禁令。判成空才是真话。
//
// 挑一条已存在的样式（Normal）而不是新建：新建那一路本来就要落 w:name，
// 「有字节变化」与「格式没变」在那一格上分不开，判据就杀不掉这条。
func TestParaBorderPatchIsReadOnly(t *testing.T) {
	path := docxWith(t, a4Body, stylesWithDefaults)
	before := partOf(t, path, ooxml.PartStyles)
	b := spi.Border{Val: "single", SzEighthPt: 8}
	rep, err := NewDocxEngine().Type(path, &spi.TypesetRequest{
		Styles: []spi.StyleDef{{ID: "Normal", IsPara: true,
			Para: spi.ParaPatch{BorderBottom: &b}}}})
	if err != nil {
		t.Fatalf("Type 失败：%v", err)
	}
	if len(rep.Applied) != 0 || len(rep.Skipped) != 1 {
		t.Fatalf("只点边框的补丁该整条拒掉，实际 %+v", rep)
	}
	if !strings.Contains(rep.Skipped[0].Reason, "一个字段都没给") {
		t.Errorf("拒绝的原因该说「没东西可改」，实得 %q", rep.Skipped[0].Reason)
	}
	if got := partOf(t, path, ooxml.PartStyles); got != before {
		t.Error("被拒的补丁仍然改了样式表")
	}
}

// TestParaBorderSurvivesStyleEdit 改一条样式的别的字段时，它已有的 w:pBdr 必须原样还在。
//
// 落盘走的是「同名顶掉、其余保留」的逐子元素合并，而不是整枚 pPr 重写——
// 这一格钉的就是那条合并真把没点名的子元素当没写处理了没有（那是「改了格式顺手抹了线」）。
func TestParaBorderSurvivesStyleEdit(t *testing.T) {
	path := docxWith(t, a4Body, pbdrStyles)
	if _, err := NewDocxEngine().Type(path, &spi.TypesetRequest{
		Styles: []spi.StyleDef{{ID: "Boxed", IsPara: true,
			Para: spi.ParaPatch{Align: wml.PStr(string(spi.AlignCenter))}}}}); err != nil {
		t.Fatalf("Type 失败：%v", err)
	}
	got := partOf(t, path, ooxml.PartStyles)
	if !strings.Contains(got, `<w:top w:val="single" w:sz="8" w:space="1" w:color="FF0000"/>`) ||
		!strings.Contains(got, `<w:bottom w:val="double" w:sz="12"/>`) {
		t.Errorf("改对齐把这条样式的 pBdr 抹掉了：\n%s", got)
	}
	if !strings.Contains(got, `<w:jc w:val="center"/>`) {
		t.Errorf("要改的那条没改上：\n%s", got)
	}
}
