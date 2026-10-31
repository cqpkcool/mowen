// theme_test.go：导出层那一条「页面 → 版式读数 → 两份写手」的接线判据。
//
// 抽取层自己有一整本判据（render/theme_test.go），本包不重测它；这里只测**接上了没有**：
// HTMLPath 给了，读数就必须走到 docx 的样式表与 pptx 的主题零件里；
// HTMLPath 没给或读不动，两条出口必须照旧产出、且字节维持出厂形状。
// 后一半是这一族唯一不能松的判据——转换节点最常见的形状就是上游没有页面。
package export

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/mowen/mowen-go/src/internal/template/render"
)

// pageCSS 一段与 modern 模板同形的内联样式（真 CSS，不是为测试造的语法）。
// 读数按它算：强调色 2563EB（来自 .sec h2 那条 border-bottom）、栏目 15px、姓名 26px、
// 正文 #1f2937、行距 1.6、页边距 18mm 16mm、黑体一族。
const pageCSS = `<style>@page{size:A4;margin:0}
@media (max-width:760px){.page{padding:5mm 4mm}}
*{box-sizing:border-box;margin:0;padding:0}
body{font-family:'Noto Sans SC',sans-serif;color:#1f2937;background:#fff;font-size:13px;line-height:1.6}
.page{width:210mm;min-height:297mm;padding:18mm 16mm}
.hd h1{font-size:26px;font-weight:700;color:#2563eb}
.sec h2{font-size:15px;color:#2563eb;border-bottom:2px solid #2563eb;padding-bottom:4px}
.irow .dt{color:#666;font-size:12px}</style>`

// writePage 把那份页面落到临时目录，返回绝对路径（导出层吃的就是盘上那份）。
func writePage(t *testing.T, css string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "resume.html")
	body := `<!doctype html><html lang="zh-CN"><head><meta charset="utf-8">` + css +
		`</head><body><div class="page"><header class="hd"><h1>张三</h1></header>` +
		`<section class="sec"><h2>工作经历</h2></section></div></body></html>`
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// runConvert 跑一次转换（只勾 docx + pptx：pdf 那一条要 Chrome，与本判据无关），
// 返回按格式索引的回执。任何一条失败都当场 Fatal——这里的失败原因必须是「主题没接上」。
func runConvert(t *testing.T, htmlPath string) map[Format]Result {
	t.Helper()
	out := t.TempDir()
	res := Convert(Request{
		Data:     fixtureDoc(t),
		HTMLPath: htmlPath,
		OutDir:   out,
		Base:     "resume",
		Formats:  []string{"docx", "pptx"},
	})
	byFormat := map[Format]Result{}
	for _, r := range res {
		byFormat[r.Format] = r
		if !r.OK() {
			t.Fatalf("%s 这条没产出：%s", r.Format, r.Err)
		}
	}
	return byFormat
}

// partOf 读出交付件（一份 zip）里那枚零件的字节。
func partOf(t *testing.T, path, name string) string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("%s 不是合法 zip：%v", path, err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != name {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		defer rc.Close()
		b, err := io.ReadAll(rc)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	t.Fatalf("%s 里没有 %s", path, name)
	return ""
}

// TestConvertCarriesThemeIntoBothWriters 给了页面时，同一枚强调色必须同时落进 docx 与 pptx。
//
// 两条各问一次而不是只问一条：接线是分两处的（docx 走 WriteOptions.Theme、
// pptx 走 Build 的第四参），漏接一处时另一条照样绿，而用户看到的就是「Word 对了 PPT 没对」。
func TestConvertCarriesThemeIntoBothWriters(t *testing.T) {
	res := runConvert(t, writePage(t, pageCSS))

	docx := partOf(t, res[FormatDocx].Path, "word/styles.xml")
	for _, want := range []string{
		`<w:color w:val="2563EB"/>`,
		`<w:pBdr><w:bottom w:val="single" w:sz="12" w:space="2" w:color="2563EB"/></w:pBdr>`,
		`w:ascii="Noto Sans SC"`,
		`w:line="384"`,
	} {
		if !strings.Contains(docx, want) {
			t.Errorf("docx 的样式表没吃到页面版式，缺 %s", want)
		}
	}
	if m := partOf(t, res[FormatDocx].Path, "word/document.xml"); !strings.Contains(m,
		`<w:pgMar w:top="1020" w:right="907" w:bottom="1020" w:left="907"/>`) {
		t.Error("docx 的页边距没吃到页面 padding")
	}

	pptx := partOf(t, res[FormatPptx].Path, "ppt/theme/theme1.xml")
	if !strings.Contains(pptx, `<a:accent1><a:srgbClr val="2563EB"/></a:accent1>`) {
		t.Error("pptx 的主题没吃到强调色")
	}
	if s := partOf(t, res[FormatPptx].Path, "ppt/slides/slide1.xml"); !strings.Contains(s, `name="TitleRule"`) {
		t.Error("pptx 的片头标题没画那条同色底线")
	}
}

// TestConvertWithoutPageKeepsFactoryShape 没有页面时两条出口照常产出，且一律是出厂形状。
//
// 这是「读数读不到 ≠ 转换失败」那条硬规矩的唯一牙：上游只交 JSON 的那些轮次每天都在走这条路。
func TestConvertWithoutPageKeepsFactoryShape(t *testing.T) {
	res := runConvert(t, "")
	docx := partOf(t, res[FormatDocx].Path, "word/styles.xml")
	if strings.Contains(docx, "2563EB") || strings.Contains(docx, "<w:pBdr>") ||
		strings.Contains(docx, `w:ascii="Noto Sans SC"`) {
		t.Error("HTMLPath 为空却上了主题")
	}
	if !strings.Contains(docx, `<w:rFonts w:ascii="Calibri" w:eastAsia="宋体" w:hAnsi="Calibri"/>`) {
		t.Error("出厂字族被改动")
	}
	if m := partOf(t, res[FormatDocx].Path, "word/document.xml"); !strings.Contains(m,
		`<w:pgMar w:top="1440" w:right="1440" w:bottom="1440" w:left="1440"/>`) {
		t.Error("出厂页边距被改动")
	}
	if p := partOf(t, res[FormatPptx].Path, "ppt/theme/theme1.xml"); !strings.Contains(p,
		`<a:accent1><a:srgbClr val="4472C4"/></a:accent1>`) {
		t.Error("出厂 accent1 被改动")
	}
}

// TestConvertUnreadablePageStillProduces 页面路径给了但文件不在：不许打翻任何一条回执。
//
// 「文件读不到」在这里与「文件里没有 CSS」必须是同一个结果。写手若在这一手去 error，
// 画布上就会出现一条只有 Word 失败、PDF 与 PPT 成功的怪单，而原因是一早被删掉的临时页面。
func TestConvertUnreadablePageStillProduces(t *testing.T) {
	res := runConvert(t, filepath.Join(t.TempDir(), "does-not-exist.html"))
	if !strings.Contains(partOf(t, res[FormatDocx].Path, "word/styles.xml"), `w:ascii="Calibri"`) {
		t.Error("读不到页面时 docx 应当维持出厂字族")
	}
}

// TestThemeSpecIgnoresExternalStylesheet 样式在外部文件里（内联一个都没有）时交零值主题。
func TestThemeSpecIgnoresExternalStylesheet(t *testing.T) {
	p := writePage(t, `<link rel="stylesheet" href="resume.css">`)
	spec := themeSpec(Request{HTMLPath: p})
	if spec != (render.ThemeSpec{}) {
		t.Errorf("外链样式表被当成读到了东西：%+v", spec)
	}
	if got := docThemeOf(spec); got != nil {
		t.Errorf("零值读数应交 nil（写手走它自己的出厂路径），实际 %+v", got)
	}
}

// TestDocThemeOfMarginsAllOrNone 页边距四枚一起给、一起不给。
//
// Word 的 sectPr 是一组四值建件：只落三边会得到「三边按模板、第四边按 1 英寸」的混排页边距，
// 而那正是模板 CSS 写成单边简写时最容易漏的一手。
func TestDocThemeOfMarginsAllOrNone(t *testing.T) {
	part := docThemeOf(render.ThemeSpec{MarginTop: 1020, MarginRight: 907, MarginBottom: 1020})
	if part.Margins != nil {
		t.Error("四值不齐时不该上页边距（缺了左边距那一枚）")
	}
	// 顺带钉住 nil 的语义：调用方拿到的是指针，写手判的是 nil，两处必须同判。
	if docThemeOf(render.ThemeSpec{}) != nil {
		t.Error("全零读数必须交 nil，不是交一份空主题")
	}
}

// TestDocxEngineSignatureUnchanged 不传主题的那条老出口仍然可用（doc_write 那枚工具吃的就是它）。
//
// 这一条与本包的接线无关，只钉「WriteOptions 多了一个字段之后，零值仍等于改动前」——
// 上一半判据在 docproc 自己的包里，那一半管不到「导出层没传主题时是什么形状」。
func TestDocxEngineSignatureUnchanged(t *testing.T) {
	p := filepath.Join(t.TempDir(), "plain.docx")
	if err := docproc.Default().Write("# 甲\n\n正文\n", p, dpi.WriteOptions{}); err != nil {
		t.Fatal(err)
	}
	if s := partOf(t, p, "word/styles.xml"); strings.Contains(s, "<w:pBdr>") {
		t.Error("零值 WriteOptions 却带出了栏目下划线")
	}
}
