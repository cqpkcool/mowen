package impl

// doc_write 的出厂形状判据：Markdown 表格落到 .docx 之后，「表格线」必须是文件自己写的线。
//
// 这一条以前是静默失效的：写入侧只留下一句 <w:tblStyle w:val="TableGrid"/>，而它自己发的
// styles.xml 里那个 TableGrid 是个只有 <w:name> 的空壳——一个 <w:tblPr> 都没有。后果分两半：
//   - Word 里根本不存在边框，屏幕上那几道是**不打印**的浅灰网格辅助线（用户读成「白线」），
//     导 PDF / 打印就没了；而且这个 styleId 被我们定义成空壳，Word 也不会退回它内置的 Table Grid。
//   - 本仓预览读的是表格上直接的 w:tblBorders（wordproc/impl/docx_objects.go:480 不解样式链），
//     读不到就补一条 dashed 假线 —— 于是「预览里看得见、Word 里没有」，两边各执一词。
//
// 所以判据必须同时问落盘字节、读数、和预览渲染三处，只钉 XML 字符串会放过「改了写法、
// 读侧照样看不见」这一类；只钉预览又会放过「预览自己补的假线」。

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc"
	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/wordproc"
	wspi "github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// docTableMD 一张两列两行的表 + 一个标题，够把「表头行 / 数据行 / 内外线」都走到。
const docTableMD = "# 标题\n\n| 名称 | 数值 |\n|---|---|\n| 甲 | 1 |\n| 乙 | 2 |\n"

// docTableEdges 六条边的元素名：四条外框 + 两条内线。
var docTableEdges = []string{"top", "left", "bottom", "right", "insideH", "insideV"}

// docxEdgeTag 取某一条边在 XML 里的那一个元素（找不到返回 false）。
//
// 按边逐枚取，而不是在整个 part 里 grep 一次 `w:sz="4"`：后者六次量的是同一件事，
// 少写一条边照样绿，等于把六条判据收成一条。
func docxEdgeTag(xml, edge string) (string, bool) {
	at := strings.Index(xml, `<w:`+edge+` `)
	if at < 0 {
		return "", false
	}
	end := strings.Index(xml[at:], "/>")
	if end < 0 {
		return "", false
	}
	return xml[at : at+end], true
}

// docxEdgeColor 该元素上写的颜色；没写就返回 false（Word 会跟随主题色，主题一改线就没了）。
var docxEdgeColor = regexp.MustCompile(`w:color="([^"]*)"`)

// checkDocxTableEdges 六条边逐枚判：单线、0.5pt、有颜色、不是白色、六条同色。
//
// 判的是「这条线看得见、印得出」，所以 w:space（线与文字的间距）刻意不判：
// 它怎么改都还是一张有真线的表，把它钉进来只会让阴性对照变红——那时这本台账
// 既证不出白线会红，也证不出改线距不会红。
// 颜色只禁白（白纸上看不见）而不钉死 auto：写 000000 同样印得出来，
// 判死 auto 会和下面这条注释自己打架。但六条必须同色——混色在线宽一致时看着仍是断的。
func checkDocxTableEdges(t *testing.T, xml, where string) {
	t.Helper()
	colors := map[string]int{}
	for _, edge := range docTableEdges {
		tag, ok := docxEdgeTag(xml, edge)
		if !ok {
			t.Errorf("%s没有 <%s> 这条边：Word 里就没有这条线", where, edge)
			continue
		}
		for _, want := range []string{`w:val="single"`, `w:sz="4"`} {
			if !strings.Contains(tag, want) {
				t.Errorf("%s的 <%s> 不是「单线 0.5pt」（缺 %s）：%s", where, edge, want, tag)
			}
		}
		m := docxEdgeColor.FindStringSubmatch(tag)
		if m == nil {
			t.Errorf("%s的 <%s> 没写 w:color：会跟随主题色，换个主题这条线就可能看不见", where, edge)
			continue
		}
		if strings.EqualFold(m[1], "FFFFFF") {
			t.Errorf("%s的 <%s> 颜色是白色：白纸上等于没线", where, edge)
		}
		colors[m[1]]++
	}
	if len(colors) > 1 {
		t.Errorf("%s的六条边颜色不一致（%v）：同一张表的线只该有一种颜色", where, colors)
	}
}

// docTableDocx 走生产路径（doc_write 工具）落一份带表的 .docx，回工作目录与绝对路径。
func docTableDocx(t *testing.T, md string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	runTool(t, NewDocWriteTool(), jsonx.NewObject().
		Put("path", "out.docx").
		Put("markdown", md), services.Of(dir))
	abs := filepath.Join(dir, "out.docx")
	if _, err := docproc.Default().Read(abs, dpi.ReadOptions{}); err != nil {
		t.Fatalf("doc_write 产出的文件连读侧都不认：%v", err)
	}
	return dir, abs
}

// docPart 取落盘包里的某个 part 字节。
func docPart(t *testing.T, abs, part string) string {
	t.Helper()
	a, err := ooxml.Open(abs)
	if err != nil {
		t.Fatalf("包重不开：%v", err)
	}
	raw, ok := a.Data(part)
	if !ok {
		t.Fatalf("包里没有 %s（部件清单变了就要同步本判据）", part)
	}
	return string(raw)
}

func TestDocWriteTableCarriesRealBorders(t *testing.T) {
	_, abs := docTableDocx(t, docTableMD)
	doc := docPart(t, abs, ooxml.PartDocument)

	// 正对照：判据量的是「表上的那一段」，先确认表真的落了盘。
	at := strings.Index(doc, "<w:tbl>")
	if at < 0 {
		t.Fatal("夹具里那张表没进 document.xml，后面每条断言都会假绿")
	}
	end := at + strings.Index(doc[at:], "</w:tbl>")
	if end <= at {
		t.Fatal("表格没有收尾标签")
	}
	tbl := doc[at:end]

	checkDocxTableEdges(t, tbl, "表上")
}

func TestDocWriteTableStyleIsNotAnEmptyShell(t *testing.T) {
	_, abs := docTableDocx(t, docTableMD)
	styles := docPart(t, abs, ooxml.PartStyles)

	at := strings.Index(styles, `w:styleId="TableGrid"`)
	if at < 0 {
		t.Fatal("styles.xml 里没有 TableGrid，而 document.xml 引用了它——Word 会按无名样式画，线照样没有")
	}
	end := at + strings.Index(styles[at:], "</w:style>")
	style := styles[at:end]
	if !strings.Contains(style, "<w:tblBorders>") {
		t.Error("TableGrid 样式只有名字、没有 tblBorders：Word 的表格样式面板里它是个空壳")
	}
	// 样式里那六条走同一把尺子：只改一处就会出现「文件说有线、样式说没有」，
	// 而两半各自都是合法 OOXML、谁都不报错。
	checkDocxTableEdges(t, style, "TableGrid 样式里")
}

func TestDocWriteTableBordersAreReadableAndDrawn(t *testing.T) {
	_, abs := docTableDocx(t, docTableMD)

	lay, err := wordproc.Default().Measure(abs)
	if err != nil {
		t.Fatalf("读数失败：%v", err)
	}
	if len(lay.Tables) != 1 {
		t.Fatalf("正对照失败：夹具应有 1 张表，实际 %d", len(lay.Tables))
	}
	cells := 0
	for _, row := range lay.Tables[0].Rows {
		for _, c := range row.Cells {
			cells++
			for name, b := range map[string]wspi.Border{
				"上": c.BorderTop, "下": c.BorderBottom, "左": c.BorderLeft, "右": c.BorderRight,
			} {
				// Val 空＝这一边没人写过；none/hidden/space 是明说不要线。
				if b.Val == "" || b.Val == "none" || b.Val == "hidden" || b.Val == "space" {
					t.Errorf("单元格读回来的%s边无线（Val=%q）——预览就只能补它自己那条假虚线", name, b.Val)
				}
				if strings.EqualFold(b.Color, "FFFFFF") {
					t.Errorf("单元格%s边读回白色", name)
				}
			}
		}
	}
	if cells != 6 {
		// 表头 2 + 两行数据 ×2 = 6。数字本身不是承诺，它证的是「循环真的走到位」。
		t.Fatalf("正对照失败：应有 6 个单元格，实际 %d", cells)
	}

	rendered, err := wordproc.Default().RenderHTML(abs, wspi.RenderOptions{})
	if err != nil {
		t.Fatalf("预览渲染失败：%v", err)
	}
	if strings.Contains(rendered.HTML, "1px dashed ") {
		t.Errorf("预览仍在补 dashed 假线：说明文件里的线没被读到（%s）", tableTagOf(rendered.HTML))
	}
	if !strings.Contains(rendered.HTML, "solid") {
		t.Errorf("预览里没有一条 solid 线：文件有线而画不出来，是预览的错")
	}
}

// tableTagOf 预览里那张表的开标签（出错时把它原样打出来，别让人去猜是哪一段）。
func tableTagOf(html string) string {
	at := strings.Index(html, `<table class="wp-tbl"`)
	if at < 0 {
		return "(预览里没有表)"
	}
	end := strings.Index(html[at:], ">")
	if end < 0 {
		return html[at : at+160]
	}
	return html[at : at+end+1]
}
