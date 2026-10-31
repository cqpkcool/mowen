// theme.go：把上游那份 HTML 里的版式读出来，分给 docx 与 pptx 两条出口。
//
// 为什么在这里读、而不是让两个写手各自认 CSS：版式是**模板那一族**的知识（住在 render），
// 写手只管「这些值怎么落成 OOXML」。让 docproc 去认 `.sec h2` 这种选择器，
// 它就得跟着模板改名，而模板是用户能自己上传的。
//
// 一条硬规矩：**读不到就交零值主题，绝不报错**。这一族最坏的坏法是「Word 没生成」，
// 而 HTML 缺失或外链样式表太常见了——docx 里少一条橙色下划线，永远好过整条转换红掉。
// docx 与 pptx 各自独立成单（见 export.go 的 Convert），所以两处各读一次文件，
// 不共享一次读取结果：共享就会让「HTML 读不动」这件事同时打翻两条回执。
package export

import (
	"os"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/pptxgen"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// themeSpec 读那份页面并抽出版式 token；HTMLPath 空、读不动、或整份没有 CSS 时回零值。
//
// 不回 error 是刻意的：这个函数的唯一调用方拿到零值就是「两条出口维持出厂形状」，
// 而这条路径每天都在走（上游只有 JSON、没有页面的那些轮次）。
func themeSpec(req Request) render.ThemeSpec {
	if strings.TrimSpace(req.HTMLPath) == "" {
		return render.ThemeSpec{}
	}
	b, err := os.ReadFile(req.HTMLPath)
	if err != nil {
		return render.ThemeSpec{}
	}
	return render.ExtractTheme(b)
}

// docThemeOf 版式读数 → Word 那一族的落点。
//
// 每格都过「零值＝不改」那道判据（spi.DocTheme 的字段注释）：这里不做任何兜底，
// 因为兜底一放两处，读数与写手就会各拿一个缺省值，最后那份文件是谁的缺省就查不清了。
func docThemeOf(spec render.ThemeSpec) *dpi.DocTheme {
	if spec == (render.ThemeSpec{}) {
		return nil // 一个字都没读到：连指针都不传，写手走的就是它原本那条出厂路径
	}
	t := &dpi.DocTheme{
		FontLatin:          spec.FontLatin,
		FontEastAsia:       spec.FontEastAsia,
		BodyColor:          spec.BodyColor,
		BodyHalfPts:        spec.BodyHalfPoints(),
		LineHeight:         spec.LineHeight,
		AccentColor:        spec.Accent,
		NameHalfPts:        spec.NameHalfPoints(),
		CenterName:         spec.CenterName,
		SectionHalfPts:     spec.SectionHalfPoints(),
		SectionRuleEighths: spec.RuleEighths,
	}
	// 页面内距四枚一起给、一起不给：Word 的 sectPr 本来就是四值一组建件，
	// 只落到三边会得到第四边跟着出厂 1 英寸、另外三边按模板的那份混排页边距。
	if spec.MarginTop > 0 && spec.MarginRight > 0 && spec.MarginBottom > 0 && spec.MarginLeft > 0 {
		t.Margins = &dpi.PageMargins{
			Top: spec.MarginTop, Right: spec.MarginRight,
			Bottom: spec.MarginBottom, Left: spec.MarginLeft,
		}
	}
	return t
}

// pptThemeOf 版式读数 → 幻灯片那一族的落点。
//
// **字号三档没过河**（姓名 26~30px、栏目 15px 都是按 A4 纸量的，搬进 16:9 的片子就是小字），
// 过去的只有颜色与字族——这两件事在纸与屏上是同一件事。
// 次要色（日期那一灰）也没过去：幻灯片里没有对应的位置，硬造一档就把「简历」变成了「表格」。
func pptThemeOf(spec render.ThemeSpec) pptxgen.Theme {
	return pptxgen.Theme{
		Accent:       spec.Accent,
		BodyColor:    spec.BodyColor,
		FontLatin:    spec.FontLatin,
		FontEastAsia: spec.FontEastAsia,
	}
}
