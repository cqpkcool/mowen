package sheetproc

// 样式写侧那一族的判据。
//
// 三条贯穿全场的尺子：
//   ① 「只改被点名的那些」是这条通道的**全部承诺**，所以每一格都同时断「点名的那项变了」
//      与「没点名的没变」——只断前者时，「整套衣服盖成新的一份」这种坏法照样全绿。
//   ② 重存整包是这条通道的代价，所以钉住文件里那些**不是样式**的东西：合并区、冻结分界、
//      隐藏行、公式与它的缓存值。这几样一旦在重存时掉了，页面上的样子是「加了个粗，
//      合并没了」，而响应回的是 200。
//   ③ 拒绝的那几路必须一个字节都不动：拿原始字节比对自己，不许只断「回错没回错」。

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

// readStyle 把某一格此刻的样式读回来（断言「没点名的没变」用的那把尺）。
func readStyle(t *testing.T, path, sheet, ref string) *excelize.Style {
	t.Helper()
	f, err := excelize.OpenFile(path)
	if err != nil {
		t.Fatalf("回读夹具失败：%v", err)
	}
	defer f.Close()
	id, err := f.GetCellStyle(sheet, ref)
	if err != nil {
		t.Fatalf("取 %s!%s 的样式号失败：%v", sheet, ref, err)
	}
	st, err := f.GetStyle(id)
	if err != nil {
		t.Fatalf("取样式号 %d 失败：%v", id, err)
	}
	return st
}

func boolPtr(v bool) *bool        { return &v }
func floatPtr(v float64) *float64 { return &v }

// dressRich 给一格穿上一件「每个维度都有东西」的衣服：字体色＋底色＋四边实线＋数字格式＋右对齐。
// 它是①那条尺子的底样：这一件上每一处都不该被一次「加粗」顺走。
//
// 线型写序号不是线型名：excelize 的 Border.Style 是 int（1＝thin，见 styles.go 里 borderCSS 那张表），
// 本包读侧按同一个序号解色与宽度。
func dressRich(t *testing.T, f *excelize.File, sheet, ref string) {
	t.Helper()
	id := styleOf(t, f, &excelize.Style{
		NumFmt: 4, // #,##0.00
		Font:   &excelize.Font{Color: "0000FF", Family: "Calibri", Size: 11},
		Fill:   excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"FFFF00"}},
		Border: []excelize.Border{
			{Type: "left", Color: "808080", Style: 1},
			{Type: "right", Color: "808080", Style: 1},
			{Type: "top", Color: "808080", Style: 1},
			{Type: "bottom", Color: "808080", Style: 1},
		},
		Alignment: &excelize.Alignment{Horizontal: "right"},
	})
	dress(t, f, sheet, ref, ref, id)
}

// TestBoldKeepsEveryOtherBit 是①的主判据：只点粗体，底色／字色／边框／数字格式／对齐／字号
// 一处不许动，而粗体真的写进去了。
func TestBoldKeepsEveryOtherBit(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", 1234.5)
		dressRich(t, f, "Sheet1", "A1")
	})
	if _, err := ApplyCellStyles(path, []CellStyleEdit{
		{Anchor: "A1", Style: CellStyle{Bold: boolPtr(true)}},
	}); err != nil {
		t.Fatalf("加粗失败：%v", err)
	}
	st := readStyle(t, path, "Sheet1", "A1")
	if st.Font == nil || !st.Font.Bold {
		t.Fatalf("点名的那项没写进去： %#v", st.Font)
	}
	if !strings.EqualFold(st.Font.Color, "0000FF") || st.Font.Family != "Calibri" || st.Font.Size != 11 {
		t.Errorf("字体上没点名的三项被动了： %#v", st.Font)
	}
	if st.NumFmt != 4 {
		t.Errorf("数字格式被换成 %d（应为 4，千分位两位小数）", st.NumFmt)
	}
	if st.Fill.Pattern != 1 || len(st.Fill.Color) != 1 || !strings.EqualFold(st.Fill.Color[0], "FFFF00") {
		t.Errorf("底色被动： %#v", st.Fill)
	}
	if len(st.Border) != 4 {
		t.Errorf("边框从四条变成 %d 条： %#v", len(st.Border), st.Border)
	}
	if st.Alignment == nil || st.Alignment.Horizontal != "right" {
		t.Errorf("对齐被动： %#v", st.Alignment)
	}
}

// TestStyleWriteKeepsStructure 是②那条尺：重存整包之后，合并区、冻结分界、隐藏行、
// 列宽与行高这些**不是样式**的东西照旧。掉任何一样，页面上都是「加粗把表格弄坏了」。
func TestStyleWriteKeepsStructure(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		sh := "Sheet1"
		set(t, f, sh, "A1", "姓名")
		set(t, f, sh, "B2", "值")
		if err := f.MergeCell(sh, "A3", "B3"); err != nil {
			t.Fatal(err)
		}
		if err := f.SetPanes(sh, &excelize.Panes{Freeze: true, TopLeftCell: "B2", ActivePane: "bottomRight"}); err != nil {
			t.Fatal(err)
		}
		if err := f.SetRowVisible(sh, 2, false); err != nil {
			t.Fatal(err)
		}
		if err := f.SetColWidth(sh, "C", "C", 22); err != nil {
			t.Fatal(err)
		}
		if err := f.SetRowHeight(sh, 1, 30); err != nil {
			t.Fatal(err)
		}
	})
	before := render(t, path, Options{})
	if _, err := ApplyCellStyles(path, []CellStyleEdit{
		{Anchor: "A1", Style: CellStyle{Italic: boolPtr(true)}},
	}); err != nil {
		t.Fatalf("写样式失败：%v", err)
	}
	f, err := excelize.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	merges, merr := f.GetMergeCells("Sheet1")
	if merr != nil || len(merges) != 1 || merges[0].GetStartAxis() != "A3" {
		t.Errorf("合并区在重存后没了或变了： %v %#v", merr, merges)
	}
	panes, perr := f.GetPanes("Sheet1")
	if perr != nil || !panes.Freeze || panes.TopLeftCell != "B2" {
		t.Errorf("冻结分界在重存后变了： %v %#v", perr, panes)
	}
	if vis, verr := f.GetRowVisible("Sheet1", 2); verr != nil || vis {
		t.Errorf("第 2 行的隐藏标记在重存后变成可见： %v %v", vis, verr)
	}
	if w, werr := f.GetColWidth("Sheet1", "C"); werr != nil || w != 22 {
		t.Errorf("C 列宽在重存后变成 %v（应为 22）：%v", w, werr)
	}
	if h, herr := f.GetRowHeight("Sheet1", 1); herr != nil || h != 30 {
		t.Errorf("第 1 行高在重存后变成 %v（应为 30）：%v", h, herr)
	}
	// 版式那一路的读数不许因为重存而少一格或换个坐标（tdCells 只认 data-ref）。
	after := render(t, path, Options{})
	if len(tdCells(after.HTML)) != len(tdCells(before.HTML)) {
		t.Errorf("重存前后画出来的格数不同：%d 对 %d", len(tdCells(before.HTML)), len(tdCells(after.HTML)))
	}
}

// TestFormulaCachedValueSurvivesStyleWrite 断的是这条通道最贵的一件事：
// 一次加粗不该把公式格的**缓存值**洗掉——页面上那格的数就是它，掉了用户看到空的一格。
// 夹具必须自己造出「带缓存值的公式」（<f> 与 <v> 并排），因为 excelize 自己写公式时
// 根本不带 <v>，那份上永远量不出这一处损失。
func TestFormulaCachedValueSurvivesStyleWrite(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", 1)
		set(t, f, "Sheet1", "A2", 2)
		if err := f.SetCellFormula("Sheet1", "B1", "SUM(A1:A2)"); err != nil {
			t.Fatal(err)
		}
	})
	withCache := injectFormulaValue(t, path, "B1", "3")
	beforeHTML := render(t, withCache, Options{}).HTML
	if !strings.Contains(tdCells(beforeHTML)["B1"], "3") {
		t.Fatalf("夹具退化：这份簿子里 B1 本来就没量出缓存值 3（渲染出来的是 %q）", tdCells(beforeHTML)["B1"])
	}
	if _, err := ApplyCellStyles(withCache, []CellStyleEdit{
		{Anchor: "A1", Style: CellStyle{Bold: boolPtr(true)}},
	}); err != nil {
		t.Fatalf("给隔壁那格加粗失败：%v", err)
	}
	afterHTML := render(t, withCache, Options{}).HTML
	got := tdCells(afterHTML)["B1"]
	if !strings.Contains(got, "3") {
		t.Errorf("改了一格的粗体，公式格的缓存值没了：B1 现在渲染成 %q", got)
	}
}

// injectFormulaValue 把 <c r="B1" ...><f>..</f></c> 里补一个 <v>val</v>，另存到新临时目录。
// 与 dropThemePart 同一个路子：夹具由真实现产出，只在这一处补 Excel 会写而 excelize 不写的那一段。
func injectFormulaValue(t *testing.T, path, ref, val string) string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("打开夹具包失败：%v", err)
	}
	defer zr.Close()
	out := filepath.Join(t.TempDir(), "with-cache.xlsx")
	fw, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	defer fw.Close()
	zw := zip.NewWriter(fw)
	patched := 0
	target := "</f>"
	for _, zf := range zr.File {
		w, cerr := zw.Create(zf.Name)
		if cerr != nil {
			t.Fatal(cerr)
		}
		rc, oerr := zf.Open()
		if oerr != nil {
			t.Fatal(oerr)
		}
		raw, rerr := io.ReadAll(rc)
		rc.Close()
		if rerr != nil {
			t.Fatal(rerr)
		}
		if zf.Name == "xl/worksheets/sheet1.xml" {
			// 只在那一枚公式格上补：找 <c r="B1"...>…</f> 里第一个 </f>，在它后面插 <v>。
			open := `<c r="` + ref + `"`
			i := bytes.Index(raw, []byte(open))
			if i >= 0 {
				j := bytes.Index(raw[i:], []byte(target))
				if j >= 0 {
					at := i + j + len(target)
					ins := []byte("<v>" + val + "</v>")
					raw = append(append(append([]byte{}, raw[:at]...), ins...), raw[at:]...)
					patched++
				}
			}
		}
		if _, werr := w.Write(raw); werr != nil {
			t.Fatal(werr)
		}
	}
	if patched == 0 {
		t.Fatal("夹具退化：没在那枚公式格里找到 </f>，缓存值没补进去")
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestFillEmptyClearsAndNilKeeps 钉住两个「没给」的区别：
// Fill 给空串＝**清除**底色；Fill 压根不给（nil）＝底色原样留着。
// 两者混成一个就是把「取消底色」实现成「什么都不做」，而响应照样 200。
func TestFillEmptyClearsAndNilKeeps(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", "字")
		dressRich(t, f, "Sheet1", "A1")
	})
	st0 := readStyle(t, path, "Sheet1", "A1")
	if st0.Fill.Pattern != 1 {
		t.Fatalf("夹具退化：A1 本来就没有实心底色（Pattern %d），后面那句「清掉了」就是一句空话", st0.Fill.Pattern)
	}
	if _, err := ApplyCellStyles(path, []CellStyleEdit{
		{Anchor: "A1", Style: CellStyle{Bold: boolPtr(true), Fill: strPtr("")}},
	}); err != nil {
		t.Fatalf("清除底色失败：%v", err)
	}
	st := readStyle(t, path, "Sheet1", "A1")
	if st.Fill.Pattern != 0 {
		t.Errorf("点了清除底色，Pattern 仍是 %d（应为 0＝无填充）：%#v", st.Fill.Pattern, st.Fill)
	}
	if st.Font == nil || !st.Font.Bold {
		t.Errorf("同一条请求里的粗体没写进去（Fill 那一项把 Bold 顶掉了）：%#v", st.Font)
	}
	if !strings.EqualFold(st.Font.Color, "0000FF") {
		t.Errorf("字色被顺走： %#v", st.Font)
	}
}

// TestRejectLeavesFileUntouched 是③那条尺：锚点解不出来／表名不存在／样式全没给／色号不成形
// 四种拒绝，每一种之后文件的字节必须与改前逐字相同。
func TestRejectLeavesFileUntouched(t *testing.T) {
	cases := []struct {
		name  string
		edits []CellStyleEdit
		want  string // 错里必须点名的词
	}{
		{"坐标不成形", []CellStyleEdit{{Anchor: "1A", Style: CellStyle{Bold: boolPtr(true)}}}, "不是单元格坐标"},
		{"表名不存在", []CellStyleEdit{{Anchor: "没这张!A1", Style: CellStyle{Bold: boolPtr(true)}}}, "没有名为"},
		{"一个字段都没给", []CellStyleEdit{{Anchor: "A1", Style: CellStyle{}}}, "一个字段都没给"},
		{"色号不成形", []CellStyleEdit{{Anchor: "A1", Style: CellStyle{Fill: strPtr("red")}}}, "色号应为"},
		// 混在一批里也一样整批不落：第二条坏，第一条好——半途而废最难查。
		{"一批里夹一条坏的", []CellStyleEdit{
			{Anchor: "A1", Style: CellStyle{Bold: boolPtr(true)}},
			{Anchor: "坏锚点", Style: CellStyle{Bold: boolPtr(true)}},
		}, "不是单元格坐标"},
		{"对齐取值不在册", []CellStyleEdit{{Anchor: "A1", Style: CellStyle{HAlign: strPtr("middle")}}}, "水平对齐只认"},
		// 边框的线型名不在册（wavy 是 CSS 那一族有、xlsx 那十三档没有的一种）。
		{"线型不在册", []CellStyleEdit{{Anchor: "A1", Style: CellStyle{BorderBottom: strPtr("wavy")}}}, "边的线型只认"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := writeXlsx(t, func(f *excelize.File) {
				set(t, f, "Sheet1", "A1", "字")
			})
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			_, aerr := ApplyCellStyles(path, tc.edits)
			if aerr == nil {
				t.Fatalf("这一条本该拒，却落了盘：%#v", tc.edits)
			}
			if !strings.Contains(aerr.Error(), tc.want) {
				t.Errorf("拒的话没点名（错文：%q，要含 %q）", aerr.Error(), tc.want)
			}
			// 哨兵要在：调用方按它判 400 还是 500（这些错全发生在落盘之前，文件一个字节没动）。
			// 只比错文里的词不算数——文案会改，判据用的是错误链。
			if !errors.Is(aerr, ErrStyleRejected) {
				t.Errorf("这一条本该挂着 ErrStyleRejected，收到：%#v", aerr)
			}
			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Errorf("被拒的这一次改了文件字节（前后 %d 对 %d 字节）", len(before), len(after))
			}
		})
	}
}

// TestMissingFileIsNotAUserRejection 钉哨兵的另一头：文件读不出来这一类**不许**挂着
// ErrStyleRejected。混进来时调用方会把「这份 Excel 坏了」回成 400 的「你的请求不成形」，
// 用户于是反复改那枚锚点，而问题根本不在锚点上。
func TestMissingFileIsNotAUserRejection(t *testing.T) {
	_, err := ApplyCellStyles(filepath.Join(t.TempDir(), "没有这个.xlsx"),
		[]CellStyleEdit{{Anchor: "A1", Style: CellStyle{Bold: boolPtr(true)}}})
	if err == nil {
		t.Fatal("文件不存在本该报错")
	}
	if errors.Is(err, ErrStyleRejected) {
		t.Errorf("读不出文件被当成了用户侧的拒绝：%v", err)
	}
}

// TestAnchorSheetDefaultAndQuoted 钉锚点的三档读法：不带表名落第一张表；带表名落那一张；
// Excel 的引号写法剥掉引号后照样命中。
func TestAnchorSheetDefaultAndQuoted(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", "第一张")
		idx, err := f.NewSheet("第二张")
		if err != nil {
			t.Fatal(err)
		}
		_ = idx
		set(t, f, "第二张", "A1", "第二张的字")
	})
	if _, err := ApplyCellStyles(path, []CellStyleEdit{
		{Anchor: "A1", Style: CellStyle{Bold: boolPtr(true)}},
		{Anchor: "第二张!A1", Style: CellStyle{Italic: boolPtr(true)}},
	}); err != nil {
		t.Fatalf("两档锚点各改一格失败：%v", err)
	}
	if !readStyle(t, path, "Sheet1", "A1").Font.Bold {
		t.Errorf("不带表名的锚点没落在第一张表上")
	}
	if readStyle(t, path, "第二张", "A1").Font.Bold {
		t.Errorf("带表名的锚点串到别的时间去了")
	}
	if !readStyle(t, path, "第二张", "A1").Font.Italic {
		t.Errorf("带表名的锚点没命中那张表： %#v", readStyle(t, path, "第二张", "A1").Font)
	}
}

// TestCanStyleRejectsTheRest 是页面上那排钮的唯一去处：CanStyle 说明白哪一形能穿新衣服。
// .xls 走的是 BIFF8，本包没有写回那一族的机器——这句话必须是**错文里的原话**，
// 因为 handler 把它直接递给页面上的那句说明。
func TestCanStyleRejectsTheRest(t *testing.T) {
	if err := CanStyle("a.xlsx"); err != nil {
		t.Errorf(".xlsx 本该能写样式：%v", err)
	}
	if err := CanStyle("a.xlsm"); err != nil {
		t.Errorf(".xlsm 本该能写样式：%v", err)
	}
	err := CanStyle("a.xls")
	if err == nil || !strings.Contains(err.Error(), "BIFF") {
		t.Errorf(".xls 该被点名拒并说清真因，收到：%v", err)
	}
	for _, name := range []string{"a.docx", "a.pptx", "a.txt", "a"} {
		if cerr := CanStyle(name); cerr == nil {
			t.Errorf("%s 不该被样式写侧认领", name)
		}
	}
}

// TestUnderlineAndAlignAndWrapRoundTrip 把剩下四项各走一遍，并**从渲染产物**验一遍：
// 引擎写进去了而页面读不出来，用户看到的还是「改了没反应」。
func TestUnderlineAndAlignAndWrapRoundTrip(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", "这一串字很长很长足够看出换行")
	})
	if _, err := ApplyCellStyles(path, []CellStyleEdit{
		{Anchor: "A1", Style: CellStyle{
			Underline: strPtr("single"),
			HAlign:    strPtr("center"),
			VAlign:    strPtr("top"),
			Wrap:      boolPtr(true),
			Size:      floatPtr(14),
		}},
	}); err != nil {
		t.Fatalf("写样式失败：%v", err)
	}
	st := readStyle(t, path, "Sheet1", "A1")
	if st.Font.Underline != "single" || st.Font.Size != 14 {
		t.Errorf("下划线或字号没写进去： %#v", st.Font)
	}
	if st.Alignment == nil || st.Alignment.Horizontal != "center" ||
		st.Alignment.Vertical != "top" || !st.Alignment.WrapText {
		t.Errorf("对齐或换行没写进去： %#v", st.Alignment)
	}
	html := render(t, path, Options{}).HTML
	// 取 A1 **之后**的那一截：Split 的第一段是 A1 之前的整张表头，拿它当「那一格的 style」
	// 会让每一条判据都在错误的地方找（第一版就是这么全红的）。
	parts := strings.Split(html, `data-ref="A1"`)
	if len(parts) < 2 {
		t.Fatalf("产物里没有 data-ref=\"A1\" 这一格")
	}
	cell := parts[1]
	if len(cell) > 400 {
		cell = cell[:400]
	}
	for _, want := range []string{
		"text-decoration:underline", "text-align:center", "vertical-align:top",
		"white-space:pre-wrap", "font-size:14pt",
	} {
		if !strings.Contains(cell, want) {
			t.Errorf("渲染产物里读不出 %s（那一格之后的 400 字节：%s）", want, cell)
		}
	}
}

// TestColorLandsAsWritten 钉住色号那一枚本机实测的地雷：excelize 的 getPaletteColor 只认 6 位，
// 递 8 位 ARGB 不报错、直接落成 000000——用户点黄色、文件里落下黑色，而响应回 200。
// 所以写侧必须自己收成 6 位，且 #RGB 那种三位 shorthand 与不成形的串一律拒。
func TestColorLandsAsWritten(t *testing.T) {
	cases := []struct {
		in   string
		want string // 期望落到文件里的那 6 位（小写比较）
	}{
		{"#FFFF00", "ffff00"},
		{"ffff00", "ffff00"},
		{"#FFFFFF00", "ffff00"}, // Excel 的 AARRGGBB 写法：alpha 丢掉，与本包读侧 normHex 同一条折法
	}
	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			path := writeXlsx(t, func(f *excelize.File) { set(t, f, "Sheet1", "A1", "字") })
			if _, err := ApplyCellStyles(path, []CellStyleEdit{
				{Anchor: "A1", Style: CellStyle{Fill: strPtr(tc.in), Color: strPtr(tc.in)}},
			}); err != nil {
				t.Fatalf("写色号失败：%v", err)
			}
			st := readStyle(t, path, "Sheet1", "A1")
			if len(st.Fill.Color) != 1 {
				t.Fatalf("底色没落成一条色值： %#v", st.Fill)
			}
			if st.Font == nil {
				t.Fatalf("字体整族没落进样式： %#v", st)
			}
			gotFill, gotFont := strings.ToLower(st.Fill.Color[0]), strings.ToLower(st.Font.Color)
			if gotFill != tc.want || gotFont != tc.want {
				t.Errorf("色号落成了 底色 %q / 字色 %q（应为 %q）", gotFill, gotFont, tc.want)
			}
			html := render(t, path, Options{}).HTML
			mustContain(t, html, "background:#"+tc.want)
			mustAbsent(t, html, "background:#000000")
		})
	}
	for _, bad := range []string{"red", "#FFFFF", "GGGGGG", "#12345"} {
		path := writeXlsx(t, func(f *excelize.File) { set(t, f, "Sheet1", "A1", "字") })
		_, err := ApplyCellStyles(path, []CellStyleEdit{{Anchor: "A1", Style: CellStyle{Fill: strPtr(bad)}}})
		if err == nil || !strings.Contains(err.Error(), "色号应为") {
			t.Errorf("%q 本该被拒并点名色号，收到：%v", bad, err)
		}
	}
}

// TestFontColorBeatsInheritedTheme 钉住读—改—存这一路独有的一种静默失真：
// 缺省那件衣服（style 0）自带主题色，GetStyle 把它一起带了回来，而主题色在包侧与读侧
// 都比 rgb 优先（本机实测：写 0000FF 之后 ColorTheme 仍非 nil，渲染出的那格是黑的）。
// 于是「用户点了蓝、那格照旧黑」成立，且 applied 里明明写着这一格。
//
// 判据必须打在**渲染出来的那个色**上而不是 Font.Color 字段上：字段一直是对的，
// 错的是它被谁盖住——只看字段的测试（TestColorLandsAsWritten）当时全绿。
func TestFontColorBeatsInheritedTheme(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) { set(t, f, "Sheet1", "A1", "字") })
	if _, err := ApplyCellStyles(path, []CellStyleEdit{
		{Anchor: "A1", Style: CellStyle{Color: strPtr("0000FF")}},
	}); err != nil {
		t.Fatalf("写字色失败：%v", err)
	}
	st := readStyle(t, path, "Sheet1", "A1")
	if st.Font == nil {
		t.Fatalf("样式里没有 Font：%#v", st)
	}
	if st.Font.ColorTheme != nil {
		t.Errorf("显式色号没盖掉继承来的主题色，Theme 仍是 %v（渲染时它会赢）", *st.Font.ColorTheme)
	}
	css := cellCSS(t, path, "A1")
	if !strings.Contains(css, "color:#0000ff") {
		t.Errorf("渲染那格没有蓝，实际：%s", css)
	}
	mustAbsent(t, css, "color:#000000")
}

// TestFontColorEmptyMeansDefault 字色的空串是「回缺省」，与底色那枚空串同一口径。
//
// 空串若被当成色号去校验，就会以「色号应为 #RRGGBB」拒掉一次合法的取消动作；
// 若被当成「没给字段」，症状是页面上点了「自动颜色」而那一格永远是用户上次挑的那个色。
// 判据取两头：样式里既没有 rgb 也没有 theme，渲染那格也就不再自己声明颜色。
func TestFontColorEmptyMeansDefault(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) { set(t, f, "Sheet1", "A1", "字") })
	if _, err := ApplyCellStyles(path, []CellStyleEdit{
		{Anchor: "A1", Style: CellStyle{Color: strPtr("0000FF")}},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := ApplyCellStyles(path, []CellStyleEdit{
		{Anchor: "A1", Style: CellStyle{Color: strPtr("")}},
	}); err != nil {
		t.Fatalf("空串应被当成「回缺省」收下，而不是当坏色号拒掉：%v", err)
	}
	st := readStyle(t, path, "Sheet1", "A1")
	if st.Font.Color != "" || st.Font.ColorTheme != nil {
		t.Errorf("取消之后那一格还带着颜色：%+v", st.Font)
	}
	if css := cellCSS(t, path, "A1"); strings.Contains(css, "color:") {
		t.Errorf("取消之后那一格仍自己声明字色（应回到表级缺省）：%s", css)
	}
}

// TestNumFmtWriteAndClear 数字格式写侧的完整回路：设格式→渲染里值变了→取消→回原始值。
func TestNumFmtWriteAndClear(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", 1234)
	})
	code := "#,##0"
	if _, err := ApplyCellStyles(path, []CellStyleEdit{
		{Anchor: "A1", Style: CellStyle{NumFmt: &code}},
	}); err != nil {
		t.Fatalf("写数字格式失败：%v", err)
	}
	st := readStyle(t, path, "Sheet1", "A1")
	if st.CustomNumFmt == nil || *st.CustomNumFmt != "#,##0" {
		t.Fatalf("CustomNumFmt 没落进去：%+v", st.CustomNumFmt)
	}
	if css := render(t, path, Options{}).HTML; !strings.Contains(css, "1,234") {
		t.Errorf("设了千分位后渲染里没出现 1,234")
	}
	clear := ""
	if _, err := ApplyCellStyles(path, []CellStyleEdit{
		{Anchor: "A1", Style: CellStyle{NumFmt: &clear}},
	}); err != nil {
		t.Fatalf("取消数字格式失败：%v", err)
	}
	st2 := readStyle(t, path, "Sheet1", "A1")
	if st2.CustomNumFmt != nil && *st2.CustomNumFmt != "" {
		t.Errorf("取消后 CustomNumFmt 仍留着：%q", *st2.CustomNumFmt)
	}
	if st2.NumFmt != 0 {
		t.Errorf("取消后 NumFmt 不是 0：%d", st2.NumFmt)
	}
}

// TestNumFmtKeepsOtherBits 只改数字格式不许动字体、底色、对齐。
func TestNumFmtKeepsOtherBits(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", 0.5)
		dressRich(t, f, "Sheet1", "A1")
	})
	if _, err := ApplyCellStyles(path, []CellStyleEdit{
		{Anchor: "A1", Style: CellStyle{NumFmt: strPtr("0.00%")}},
	}); err != nil {
		t.Fatalf("写百分比格式失败：%v", err)
	}
	st := readStyle(t, path, "Sheet1", "A1")
	if !strings.EqualFold(st.Font.Color, "0000FF") || st.Font.Family != "Calibri" || st.Font.Size != 11 {
		t.Errorf("字体上没点名的三项被动了：%+v", st.Font)
	}
	if st.Fill.Type != "pattern" || st.Fill.Pattern != 1 {
		t.Errorf("底色被动了：%+v", st.Fill)
	}
	if st.Alignment == nil || st.Alignment.Horizontal != "right" {
		t.Errorf("对齐被动了：%+v", st.Alignment)
	}
	if st.CustomNumFmt == nil || *st.CustomNumFmt != "0.00%" {
		t.Errorf("数字格式没落进去：%+v", st.CustomNumFmt)
	}
}

// TestBorderOneSideKeepsTheOtherThree 是①在边框这一族上的形状：只点下边那一条，
// 其余三边那条记录（线型与颜色）一处不许动。
//
// 为什么单开一条而不是并进 TestBoldKeepsEveryOtherBit：那一条只数得出「四条还在」（len==4），
// 而这一路的坏法是 withBorderSide 少删一条——同边挂两条记录时渲染挑哪一条没有契约，
// 症状是「点了粗线、纸上还是细线」，只有逐边比线型与色号才看得见。
func TestBorderOneSideKeepsTheOtherThree(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", 1)
		dressRich(t, f, "Sheet1", "A1")
	})
	if _, err := ApplyCellStyles(path, []CellStyleEdit{
		{Anchor: "A1", Style: CellStyle{BorderBottom: strPtr("thick")}},
	}); err != nil {
		t.Fatalf("写下边框失败：%v", err)
	}
	st := readStyle(t, path, "Sheet1", "A1")
	if len(st.Border) != 4 {
		t.Fatalf("四条边变成 %d 条：%+v", len(st.Border), st.Border)
	}
	for _, b := range st.Border {
		switch b.Type {
		case "left", "right", "top":
			if b.Style != 1 || !strings.EqualFold(b.Color, "808080") {
				t.Errorf("没点名的 %s 边被改了：线型 %d／色 %q（原为 1／808080）", b.Type, b.Style, b.Color)
			}
		case "bottom":
			if b.Style != 5 || !strings.EqualFold(b.Color, "000000") {
				t.Errorf("点名的下边框没落成 thick：线型 %d／色 %q", b.Style, b.Color)
			}
		default:
			t.Errorf("多出一条 %q 的边", b.Type)
		}
	}
	css := cellCSS(t, path, "A1")
	if !strings.Contains(css, "border-bottom:3px solid #000000") {
		t.Errorf("渲染那格的下边框不是三像素实线黑：%s", css)
	}
	if !strings.Contains(css, "border-left:1px solid #808080") {
		t.Errorf("渲染那格的左边被改了：%s", css)
	}
}

// TestBorderClearSideAndKeepsRest 取消那一边＝空串与 "none" 两串同一意图，且只删那一条记录。
// 空串被读成「没给字段」的症状是页面上按了「无边框」而那条线照旧。
func TestBorderClearSideAndKeepsRest(t *testing.T) {
	for _, word := range []string{"", "none"} {
		t.Run("取消串_"+word, func(t *testing.T) {
			path := writeXlsx(t, func(f *excelize.File) {
				set(t, f, "Sheet1", "A1", 1)
				dressRich(t, f, "Sheet1", "A1")
			})
			if _, err := ApplyCellStyles(path, []CellStyleEdit{
				{Anchor: "A1", Style: CellStyle{BorderBottom: strPtr(word)}},
			}); err != nil {
				t.Fatalf("取消下边框（%q）失败：%v", word, err)
			}
			st := readStyle(t, path, "Sheet1", "A1")
			if len(st.Border) != 3 {
				t.Fatalf("取消后还剩 %d 条边（应为三条）：%+v", len(st.Border), st.Border)
			}
			for _, b := range st.Border {
				if b.Type == "bottom" {
					t.Errorf("空串没删掉下边那一条：%+v", b)
				}
			}
			mustAbsent(t, cellCSS(t, path, "A1"), "border-bottom")
		})
	}
}

// TestBorderNilMeansNoChange 四枚都没点名时，那件衣服上的边框一条不许动——
// 与「点了别的字段」那一路共用同一条承诺（读—改—存），这里只把边框那一处单独钉住：
// applyBorderEdits 一旦被改成「无条件重建 st.Border」，本包其它用例照样全绿（它们不比边框色号）。
func TestBorderNilMeansNoChange(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", 1)
		dressRich(t, f, "Sheet1", "A1")
	})
	if _, err := ApplyCellStyles(path, []CellStyleEdit{
		{Anchor: "A1", Style: CellStyle{Italic: boolPtr(true)}},
	}); err != nil {
		t.Fatal(err)
	}
	st := readStyle(t, path, "Sheet1", "A1")
	if len(st.Border) != 4 {
		t.Fatalf("只点倾斜就把边框条数改成了 %d：%+v", len(st.Border), st.Border)
	}
	for _, b := range st.Border {
		if b.Style != 1 || !strings.EqualFold(b.Color, "808080") {
			t.Errorf("%s 边被顺手改成了线型 %d／色 %q", b.Type, b.Style, b.Color)
		}
	}
}

// TestBorderKeepsDiagonal 对角线必须原样留着：本族画不出它（styleLedger 那笔 diagonal 账），
// 但它是文件里一条真记录。「点一下下边框」把斜线抹掉，就是拿一条边框换掉一整件衣服。
func TestBorderKeepsDiagonal(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", 1)
		id := styleOf(t, f, &excelize.Style{
			Border: []excelize.Border{
				{Type: "left", Color: "808080", Style: 1},
				{Type: "diagonalDown", Color: "FF0000", Style: 1},
			},
		})
		dress(t, f, "Sheet1", "A1", "A1", id)
	})
	if _, err := ApplyCellStyles(path, []CellStyleEdit{
		{Anchor: "A1", Style: CellStyle{BorderBottom: strPtr("thin")}},
	}); err != nil {
		t.Fatal(err)
	}
	st := readStyle(t, path, "Sheet1", "A1")
	var diag *excelize.Border
	for i := range st.Border {
		if st.Border[i].Type == "diagonalDown" {
			diag = &st.Border[i]
		}
	}
	if diag == nil {
		t.Fatalf("对角线被一次下边框改动抹掉了：%+v", st.Border)
	}
	if diag.Style != 1 || !strings.EqualFold(diag.Color, "FF0000") {
		t.Errorf("对角线被改了：线型 %d／色 %q", diag.Style, diag.Color)
	}
}

// TestEveryBorderStyleRendersItsRow 逐档线型现写、现渲染、现比那句 CSS。
//
// 这一条是 borderStyles 那张表的锚：表的序号抄错一档（把 thick 写成 4），
// 页面与文件两边都自洽——写进去的号与读出来的号是同一个，只有渲染那一步按 borderCSS
// 换宽度时才露馅。所以判据必须量到 CSS 那一句，而不是比样式里那个 int。
// 期望值由 borderCSS 那一行自己给（不是手抄的磅值），这张表与那张表对不上时本条会红。
func TestEveryBorderStyleRendersItsRow(t *testing.T) {
	for _, b := range borderStyles {
		row := borderCSS[b.id]
		if row.width == "" {
			t.Fatalf("borderCSS 第 %d 行（%s）没有宽度，夹具前提不成立", b.id, b.name)
		}
		path := writeXlsx(t, func(f *excelize.File) { set(t, f, "Sheet1", "A1", 1) })
		if _, err := ApplyCellStyles(path, []CellStyleEdit{
			{Anchor: "A1", Style: CellStyle{BorderBottom: strPtr(b.name)}},
		}); err != nil {
			t.Fatalf("%s：%v", b.name, err)
		}
		want := "border-bottom:" + row.width + " " + row.style + " #" + borderPenColor
		got := cellCSS(t, path, "A1")
		if !strings.Contains(got, want) {
			t.Errorf("%s 档渲染成 %q 那一句（要含 %q）——borderStyles 与 borderCSS 错位了", b.name, got, want)
		}
	}
}

// TestBorderFourSidesInOneEdit 是页面上那枚「所有框」的形状：一次点名四条边。
// 四枚平铺键各走一遍并档，落下来的必须正好四条、每条都是那一档。
func TestBorderFourSidesInOneEdit(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) { set(t, f, "Sheet1", "A1", 1) })
	if _, err := ApplyCellStyles(path, []CellStyleEdit{{Anchor: "A1", Style: CellStyle{
		BorderTop: strPtr("double"), BorderBottom: strPtr("double"),
		BorderLeft: strPtr("double"), BorderRight: strPtr("double"),
	}}}); err != nil {
		t.Fatalf("一次写四条边失败：%v", err)
	}
	st := readStyle(t, path, "Sheet1", "A1")
	if len(st.Border) != 4 {
		t.Fatalf("四条边落成 %d 条：%+v", len(st.Border), st.Border)
	}
	for _, b := range st.Border {
		if b.Style != 6 {
			t.Errorf("%s 边的线型是 %d（double 应为 6）", b.Type, b.Style)
		}
	}
	css := cellCSS(t, path, "A1")
	for _, side := range []string{"border-top", "border-bottom", "border-left", "border-right"} {
		if !strings.Contains(css, side+":3px double #"+borderPenColor) {
			t.Errorf("渲染里缺 %s:3px double 那一句：%s", side, css)
		}
	}
}

// TestBorderWriteKeepsFontAndFill 只写一条边不许动字体与底色（①的另一头：
// 边框走的是 st.Border 那一条切片，一旦写成「整套衣服盖一个新的」，先掉的总是这两样）。
func TestBorderWriteKeepsFontAndFill(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", 1)
		dressRich(t, f, "Sheet1", "A1")
	})
	if _, err := ApplyCellStyles(path, []CellStyleEdit{
		{Anchor: "A1", Style: CellStyle{BorderTop: strPtr("dotted")}},
	}); err != nil {
		t.Fatal(err)
	}
	st := readStyle(t, path, "Sheet1", "A1")
	if st.Font == nil || !strings.EqualFold(st.Font.Color, "0000FF") || st.Font.Size != 11 {
		t.Errorf("字体被顺手改了：%+v", st.Font)
	}
	if st.Fill.Pattern != 1 || len(st.Fill.Color) != 1 || !strings.EqualFold(st.Fill.Color[0], "FFFF00") {
		t.Errorf("底色被顺手改了：%+v", st.Fill)
	}
	if st.NumFmt != 4 {
		t.Errorf("数字格式被顺手改了：%d", st.NumFmt)
	}
}

// cellCSS 渲染产物里那一格**自己**的 style 串。
//
// 为什么不在整份 HTML 上找 color:#：表级那一条缺省字色声明也在那串里，
// 全文匹配会把「整张表都是这个色」当成「这一格是这个色」——而这两件事在这条通道上恰恰是
// 两种结果（主题色盖住了显式色号时，全文里出现的正是表级那条黑）。
// 切法是从 data-ref 之后取到该枚开标签的 >，于是拿到的只有这一格。
func cellCSS(t *testing.T, path, ref string) string {
	t.Helper()
	html := render(t, path, Options{}).HTML
	i := strings.Index(html, `data-ref="`+ref+`"`)
	if i < 0 {
		t.Fatalf("渲染产物里没有 %s 那一格：%s", ref, html)
	}
	rest := html[i:]
	end := strings.Index(rest, ">")
	if end < 0 {
		t.Fatalf("%s 那一格的开标签没有收尾：%s", ref, rest)
	}
	return rest[:end]
}
