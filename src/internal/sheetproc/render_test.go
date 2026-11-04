package sheetproc

// 版式读数 → HTML 的契约：页面上摆出来的每一个数，都必须能在文件里找到它自己那一笔出处。
//
// 这一族测试盯的错法有三类，都是「看着像预览丢了东西」的那一类：
//   - 坐标分叉：预览上抄回来的 B3 打不到 docproc 的同一格；
//   - 单位分叉：列宽被当成像素画，或者每列那 5 像素只算了一次；
//   - 静默省略：隐藏列/撞闸的行/画不出来的线型没在页面上说明，用户分不清「文件里没有」与「预览没画」。

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc"
	"github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/xuri/excelize/v2"
)

// TestRenderRefusesNonXlsx 认得的是新版那五形加旧版 .xls，其余形类的拒绝话要说清去哪条路。
//
// .xlsb 那一类最容易被当成「预览坏了」：它长得像 Excel 文件，而这一族（和 docproc 一样）
// 没有它的读者。报错必须点名 .xlsx 那条路，否则用户只看到一句 parse error。
// .xls 以前也在这个名单里，现在它有自己的 BIFF8 读者（见 render_xls_test.go），别再当拒绝形测。
func TestRenderRefusesNonXlsx(t *testing.T) {
	for _, name := range []string{"a.xlsb", "a.csv", "a.docx"} {
		if _, err := Render(filepath.Join(t.TempDir(), name), Options{}); err == nil {
			t.Errorf("%s 不该被接受", name)
		} else if !strings.Contains(err.Error(), ".xlsx") {
			t.Errorf("%s 的拒绝话术没说到 .xlsx：%v", name, err)
		}
	}
	// 大写扩展名必须照样画：文件名的大小写不是内容属性，拒掉它就是漏画一张表。
	upper := writeXlsx(t, func(f *excelize.File) { set(t, f, "Sheet1", "A1", "大写名") })
	dst := filepath.Join(filepath.Dir(upper), "UPPER.XLSX")
	if err := copyFile(dst, upper); err != nil {
		t.Fatal(err)
	}
	if v, err := Render(dst, Options{}); err != nil {
		t.Errorf("大写扩展名该被接受：%v", err)
	} else {
		mustContain(t, v.HTML, "大写名")
	}
}

// TestRendersEveryXlsxShapedExt 新版 Excel 五形都得**真画出来**，不是只进白名单。
//
// 判据取「纸上真有那句话」而不是 Owns 的返回值：白名单与读者是两处东西，只钉 Owns 的话，
// 把 excelize 那条路改坏（或给某一形配了不同的部件名）测试照旧绿，而用户点开是一格空白。
// 大小写各走一遍：文件名的大小写不是内容属性，拒掉它同样是漏画一张表。
func TestRendersEveryXlsxShapedExt(t *testing.T) {
	src := writeXlsx(t, func(f *excelize.File) { set(t, f, "Sheet1", "A1", "五形同一条路") })
	dir := filepath.Dir(src)
	for _, ext := range Family() {
		for _, name := range []string{"book." + ext, "BOOK." + strings.ToUpper(ext)} {
			dst := filepath.Join(dir, name)
			if err := copyFile(dst, src); err != nil {
				t.Fatal(err)
			}
			v, err := Render(dst, Options{})
			if err != nil {
				t.Errorf("%s 该被画出来：%v", name, err)
				continue
			}
			mustContain(t, v.HTML, "五形同一条路")
		}
	}
	// 清单自己也钉一格：Family 少一枚，页面上那句拒绝语与前端那条正则就同时短一截，
	// 而上面那个循环会跟着一起少跑一轮——只有这份字面清单能说出「本该是五枚」。
	if got := strings.Join(Family(), ","); got != "xlsx,xlsm,xlt,xltm,xlam" {
		t.Errorf("Excel 五形的清单变了（期望 xlsx,xlsm,xlt,xltm,xlam）：%s", got)
	}
}

// TestRenderGeometryReadouts 列宽、行高与缺省字号落到页面上的形状。
//
// 列宽必须写 ch 而不是像素：xlsx 存的是「数字 0 的个数」，而 CSS 的 ch 就是同一个量，
// 换算交给浏览器用真字体做。写死 7px 的话，换一枚字体（或用户放大）列宽就整体失真。
// 缺省字号取工作簿自己的那条（GetStyle(0)），不写常量 11——ch 的尺子跟着字号走。
func TestRenderGeometryReadouts(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		if err := f.SetColWidth("Sheet1", "A", "A", 20); err != nil {
			t.Fatal(err)
		}
		if err := f.SetRowHeight("Sheet1", 1, 30); err != nil {
			t.Fatal(err)
		}
		set(t, f, "Sheet1", "A1", "列宽二十字符")
		set(t, f, "Sheet1", "B2", "第二列")
	})
	v := render(t, path, Options{})
	h := v.HTML
	mustContain(t, h, `table-layout:fixed`)
	mustContain(t, h, `data-col="A" style="width:calc(20ch + 5px)"`)
	mustContain(t, h, `<tr data-row="1" style="height:30pt">`)

	// 网格那一层的字号＝工作簿缺省字号，且必须与解码器解出来的那件衣服同源。
	st0, err := func() (*excelize.Style, error) {
		f, e := excelize.OpenFile(path)
		if e != nil {
			return nil, e
		}
		defer f.Close()
		return f.GetStyle(0)
	}()
	if err != nil {
		t.Fatal(err)
	}
	want := "font-size:" + cssPt(st0.Font.Size) + ";"
	if !strings.Contains(h, want) {
		t.Errorf("网格缺省字号不是工作簿那条（缺 %s）\n实际表头：%s", want,
			h[strings.Index(h, "<table"):min(len(h), strings.Index(h, "<table")+220)])
	}
	// 行号道自己也要有宽度，而且是同一种货币——冻结列的 left 是把它们相加出来的。
	mustContain(t, h, `<col class="ws-rh-col" style="width:calc(4ch + 5px)">`)
}

// TestRenderRowNumbersFollowExcelNotTracks 空行与被隐藏的行都不占轨道，但行号照旧点名。
//
// 这一条是坐标同源的根基：A1 与 A3 之间没有第二格时，若按「第几趟迭代」数行号，
// A3 就成了第 2 行，预览上抄回来的 A3 会打到 docproc 的第 2 行上——报的是成功，改的是隔壁。
func TestRenderRowNumbersFollowExcelNotTracks(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", "第一行")
		set(t, f, "Sheet1", "A3", "第三行")
		set(t, f, "Sheet1", "C3", "跳到第三列")
	})
	h := render(t, path, Options{}).HTML
	mustContain(t, h, `<tr data-row="3"`)
	mustContain(t, h, `data-ref="A3"`)
	mustContain(t, h, `data-ref="C3"`)
	mustContain(t, h, `data-col="C"`)
	// 稀疏行右侧不补空格（Excel 那里本来就是空白区），但区中间的空格要留着带衣服：
	// 第 3 行有 A3 与 C3，所以这一行的轨道是 A、B、C 三格，B3 是中间那枚空格。
	mustCount(t, h, `<td class="ws-cell" data-ref="`, 4)
}

// TestRenderMergesUseDrawnTracks 合并区的 colspan/rowspan 按画得出来的轨道数，不按 xlsx 的格数。
//
// 隐藏列在 Excel 里不占地面：区跨 A:C 而 B 藏着时，页面上只有两根轨道，
// colspan 若照抄 3，这一行就会比 colgroup 多出一格，右侧所有列宽整体挪位。
func TestRenderMergesUseDrawnTracks(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", "跨三格两行")
		if err := f.MergeCell("Sheet1", "A1", "C2"); err != nil {
			t.Fatal(err)
		}
		set(t, f, "Sheet1", "D1", "区外")
	})
	h := render(t, path, Options{}).HTML
	mustContain(t, h, `data-ref="A1" colspan="3" rowspan="2"`)
	for _, covered := range []string{"B1", "C1", "A2", "B2", "C2"} {
		if strings.Contains(h, `data-ref="`+covered+`"`) {
			t.Errorf("被接管的格子还是画出来了：%s\n%s", covered, h)
		}
	}

	// 同一份区，中间藏一列：轨道只有 A、C 两根，colspan 必须跟着变成 2。
	hidden := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", "藏着 B 列的区")
		if err := f.MergeCell("Sheet1", "A1", "C2"); err != nil {
			t.Fatal(err)
		}
		if err := f.SetColVisible("Sheet1", "B", false); err != nil {
			t.Fatal(err)
		}
		set(t, f, "Sheet1", "D1", "区外")
	})
	hh := render(t, hidden, Options{}).HTML
	mustContain(t, hh, `data-ref="A1" colspan="2"`)
	mustAbsent(t, hh, `data-col="B"`)
	if got := strings.Count(hh, `<col class="ws-col"`); got != 3 { // A、C、D
		t.Errorf("<col> 轨道数 = %d，期望 3（B 列隐藏后不该留道）\n%s", got, hh)
	}
}

// TestRenderCellStyleDeclarations 字体、颜色、底色、对齐、换行各落一条声明。
func TestRenderCellStyleDeclarations(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		id := styleOf(t, f, &excelize.Style{
			Font: &excelize.Font{Bold: true, Italic: true, Underline: "single",
				Strike: true, Size: 14, Family: "微软雅黑", Color: "FFFF0000"},
			Fill:      excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"FFFF00"}},
			Alignment: &excelize.Alignment{Horizontal: "center", Vertical: "bottom", WrapText: true},
		})
		dress(t, f, "Sheet1", "B2", "B2", id)
		set(t, f, "Sheet1", "B2", "穿一身")
		set(t, f, "Sheet1", "A1", "裸格")
	})
	h := render(t, path, Options{}).HTML
	cell := tdAttr(t, h, "B2")
	for _, want := range []string{"font-weight:bold", "font-style:italic",
		"text-decoration:underline line-through", "font-size:14pt",
		`font-family:'微软雅黑'`, "color:#ff0000", "background:#ffff00",
		"text-align:center", "vertical-align:bottom", "white-space:pre-wrap"} {
		if !strings.Contains(cell, want) {
			t.Errorf("B2 的 style 里缺 %s\n实际 %s", want, cell)
		}
	}
	// 裸格不该顺带继承这些声明：一件衣服只发给穿它的那几格。
	naked := tdAttr(t, h, "A1")
	for _, not := range []string{"font-weight", "color:", "background", "text-align"} {
		if strings.Contains(naked, not) {
			t.Errorf("裸格 A1 被写上了 %s：%s", not, naked)
		}
	}
	if bad := duplicatePropNames(t, h); len(bad) > 0 {
		t.Errorf("同一条 style 里属性名重复：%s", strings.Join(bad, " | "))
	}
}

// TestRenderGeneralAlignment 没写对齐时，Excel 按类型分边：数靠右、字靠左。
func TestRenderGeneralAlignment(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", "文字")
		set(t, f, "Sheet1", "A2", 1234.5)
		nf, err := f.NewStyle(&excelize.Style{NumFmt: 3}) // #,##0 ——带千分位的数字格式
		if err != nil {
			t.Fatal(err)
		}
		set(t, f, "Sheet1", "A3", 1200)
		dress(t, f, "Sheet1", "A3", "A3", nf)
	})
	h := render(t, path, Options{}).HTML
	if strings.Contains(tdAttr(t, h, "A1"), "text-align:right") {
		t.Error("文字格被画到右边")
	}
	for _, ref := range []string{"A2", "A3"} {
		if !strings.Contains(tdAttr(t, h, ref), "text-align:right") {
			t.Errorf("%s 是数字却没靠右：%s", ref, tdAttr(t, h, ref))
		}
	}
}

// TestRenderSpillAndClip 不折行的文字：右边空且没底色才允许溢出去，否则裁掉。
//
// 判据来自邻格的读数，所以这一条同时钉住「邻格有底色时不许溢」——
// 那种情况下溢出的字会被邻格盖住，Excel 里就是裁掉的。
func TestRenderSpillAndClip(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", "溢出到隔壁")
		set(t, f, "Sheet1", "A2", "被底色挡住")
		id := styleOf(t, f, &excelize.Style{Fill: excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{"EEEEEE"}}})
		dress(t, f, "Sheet1", "B2", "B2", id)
	})
	h := render(t, path, Options{}).HTML
	spill, clip := tdAttr(t, h, "A1"), tdAttr(t, h, "A2")
	if !strings.Contains(spill, "position:relative") {
		t.Errorf("右边是空格却没让它溢出去：%s", spill)
	}
	if !strings.Contains(clip, "overflow:hidden") || strings.Contains(clip, "position:relative") {
		t.Errorf("右邻有底色时该裁掉而不是溢出：%s", clip)
	}
}

// TestRenderFrozenPaneOffsets 冻结的两条偏移各是一把尺子的和：列是 ch+5px 的累加，行是磅的累加。
//
// 每根轨道那 5 像素必须按轨道数乘满：只加一次的话，冻结的第二列会压进第一列里，
// 而这个偏差在页面上读起来像「列宽不对」，不会有人想到是偏移量少了 5 像素。
func TestRenderFrozenPaneOffsets(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		if err := f.SetColWidth("Sheet1", "A", "A", 10); err != nil {
			t.Fatal(err)
		}
		if err := f.SetColWidth("Sheet1", "B", "B", 20); err != nil {
			t.Fatal(err)
		}
		if err := f.SetRowHeight("Sheet1", 1, 30); err != nil {
			t.Fatal(err)
		}
		if err := f.SetPanes("Sheet1", &excelize.Panes{
			Freeze: true, Split: false, XSplit: 2, YSplit: 2,
			TopLeftCell: "C3", ActivePane: "bottomRight",
		}); err != nil {
			t.Fatal(err)
		}
		for r := 1; r <= 3; r++ {
			for c := 0; c < 3; c++ {
				set(t, f, "Sheet1", string(rune('A'+c))+itoa(r), "x")
			}
		}
	})
	v := render(t, path, Options{})
	h := v.HTML
	// 第一根数据轨道（A 列）左边只有行号道：4 字符 + 一根轨道的 5 像素。
	if got := tdAttr(t, h, "A1"); !strings.Contains(got, "left:calc(4ch + 5px)") {
		t.Errorf("A1 的 left = %s，期望含 calc(4ch + 5px)", got)
	}
	// B1 左边是行号道 + A 列：两条轨道 ⇒ 10 像素。
	if got := tdAttr(t, h, "B1"); !strings.Contains(got, "left:calc(14ch + 10px)") {
		t.Errorf("B1 的 left = %s，期望含 calc(14ch + 10px)", got)
	}
	// 冻结行的 top：列母行 18 磅起算，第二行再叠上第一行的 30 磅。
	if got := thAttr(t, h, 1); !strings.Contains(got, "top:18pt") {
		t.Errorf("第 1 行行号格的 top = %s", got)
	}
	if got := thAttr(t, h, 2); !strings.Contains(got, "top:48pt") {
		t.Errorf("第 2 行行号格的 top = %s，期望 18+30=48pt", got)
	}
	mustContain(t, h, `data-frozen-anchor`)
	if len(v.Sheets) != 1 || !v.Sheets[0].Frozen || v.Sheets[0].FrozenAnchor != "C3" {
		t.Errorf("冻结概况没记账：%+v", v.Sheets)
	}
	// 分界以下的格不冻：A3 在冻结的那两列里，所以要拿区外那一格（C3）来判。
	if strings.Contains(tdAttr(t, h, "C3"), "position:sticky") {
		t.Error("分界以下的格子被冻住了")
	}
	if !strings.Contains(tdAttr(t, h, "B3"), "position:sticky") {
		t.Error("冻结列里的格子没钉住")
	}

	// 只冻列、行方向没冻：XSplit/YSplit 互换那种错在对称夹具（冻成 2×2）上量不出来，
	// 因为两个值相等 ⇒ 这一半夹具才是判据。
	colOnly := writeXlsx(t, func(f *excelize.File) {
		if err := f.SetPanes("Sheet1", &excelize.Panes{
			Freeze: true, Split: false, XSplit: 2, YSplit: 0,
			TopLeftCell: "C1", ActivePane: "bottomRight",
		}); err != nil {
			t.Fatal(err)
		}
		set(t, f, "Sheet1", "A1", "冻住")
		set(t, f, "Sheet1", "C1", "不冻")
	})
	cv := render(t, colOnly, Options{})
	mustContain(t, cv.HTML, `data-frozen-rows="0" data-frozen-cols="2"`)
	if len(cv.Sheets) != 1 || cv.Sheets[0].FrozenAnchor != "C1" {
		t.Errorf("只冻列时概况没记全：%+v", cv.Sheets)
	}
	if got := tdAttr(t, cv.HTML, "A1"); !strings.Contains(got, "position:sticky") || strings.Contains(got, "top:") {
		t.Errorf("只冻列时 A1 的 style = %s，期望钉住左右但不钉 top", got)
	}
	if strings.Contains(tdAttr(t, cv.HTML, "C1"), "position:sticky") {
		t.Errorf("只冻列时区外那格也被钉住：%s", tdAttr(t, cv.HTML, "C1"))
	}
	if got := thAttr(t, cv.HTML, 1); strings.Contains(got, "top:") {
		t.Errorf("行方向没冻，第 1 行的行号格却拿到了 top（%s）：冻结的行数被读成了列数", got)
	}
	if !strings.Contains(cv.HTML, `data-frozen="1"`) {
		t.Error("只冻列时列轨道该带上 data-frozen")
	}
}

// TestRenderGateTruncationNamesTheLimit 撞闸要在页面上点名，且报的是这一趟生效的闸值。
func TestRenderGateTruncationNamesTheLimit(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		for r := 1; r <= 5; r++ {
			set(t, f, "Sheet1", "A"+itoa(r), itoa(r))
			set(t, f, "Sheet1", "B"+itoa(r), "行"+itoa(r))
		}
		set(t, f, "Sheet1", "D1", "第四列")
	})
	v := render(t, path, Options{MaxRows: 2, MaxCols: 1})
	w := joined(v.Warnings)
	if !strings.Contains(w, "闸（2 行）") || !strings.Contains(w, "自第 3 行起没画") {
		t.Errorf("行闸没点名生效值与起始行：%s\n%v", w, v.Warnings)
	}
	if !strings.Contains(w, "闸（1 列）") || !strings.Contains(w, "自 B 列起没画") {
		t.Errorf("列闸没点名生效值与起始列：%s\n%v", w, v.Warnings)
	}
	// 闸外的格子不进账：Cells 是「这一页画了多少格」的唯一出处，
	// 列闸漏放一列时页面上数不出来、账上却多两格，两边都对不上。
	if v.Cells != 2 {
		t.Errorf("撞闸时 Cells=%d，期望 2（闸外的列不该被数进来）", v.Cells)
	}
	for _, not := range []string{`data-row="4"`, `data-row="5"`, `data-col="B"`} {
		mustAbsent(t, v.HTML, not)
	}
	if !v.Sheets[0].Truncated || v.Sheets[0].TruncRow != 3 || v.Sheets[0].TruncCol != 2 {
		t.Errorf("概况没把截断记下来：%+v", v.Sheets[0])
	}
	// 缺省闸值必须真的是那两个常数（前端与出口都按它们说话）。
	full := render(t, path, Options{})
	if strings.Contains(joined(full.Warnings), "闸") {
		t.Errorf("这么小的表不该撞闸：%v", full.Warnings)
	}
	if DefaultMaxRows != 3000 || DefaultMaxCols != 80 {
		t.Errorf("闸值被改动过（%d 行 / %d 列）：前端与文档里那句得同步", DefaultMaxRows, DefaultMaxCols)
	}
}

// TestRenderHiddenRowsSkippedWithWarning 隐藏行跳得对，且必须说。
//
// 「预览里没有」与「文件里没有」在界面上长得一样，只有警告能把它俩分开——
// 而这里更狠：行被藏起来时用户会以为数据丢了。
func TestRenderHiddenRowsSkippedWithWarning(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		for r := 1; r <= 3; r++ {
			set(t, f, "Sheet1", "A"+itoa(r), "第"+itoa(r)+"行")
		}
		if err := f.SetRowVisible("Sheet1", 2, false); err != nil {
			t.Fatal(err)
		}
		if err := f.SetColVisible("Sheet1", "B", false); err != nil {
			t.Fatal(err)
		}
		set(t, f, "Sheet1", "B2", "藏起来的列里也有字")
	})
	v := render(t, path, Options{})
	mustAbsent(t, v.HTML, `data-row="2"`)
	mustContain(t, v.HTML, `data-row="3"`)
	w := joined(v.Warnings)
	if !strings.Contains(w, "1 行在文件里被隐藏") {
		t.Errorf("隐藏行没记账：%v", v.Warnings)
	}
	if !strings.Contains(w, "1 列在文件里被隐藏") {
		t.Errorf("隐藏列没记账：%v", v.Warnings)
	}
	if n := v.Sheets[0].Cols; n != 1 {
		t.Errorf("概况报 Cols=%d，隐藏列不该算进画出来的轨道", n)
	}
}

// TestRenderHiddenSheetFlagged 被隐藏的工作表照样画，但打上标记：
// 前端左边那一栏要据此在它名字后面点明「文件里被隐藏」，次序照文件、不重排
// （不画就更糟——用户会以为文件里少了一张表）。
func TestRenderHiddenSheetFlagged(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		if _, err := f.NewSheet("私密"); err != nil {
			t.Fatal(err)
		}
		set(t, f, "私密", "A1", "只有这一格")
		if err := f.SetSheetVisible("私密", false); err != nil {
			t.Fatal(err)
		}
	})
	v := render(t, path, Options{})
	mustContain(t, v.HTML, `data-sheet="私密" data-sheet-index="1" data-sheet-hidden="1"`)
	if len(v.Sheets) != 2 || !v.Sheets[1].Hidden {
		t.Errorf("隐藏表没记进概况：%+v", v.Sheets)
	}
}

// TestRenderSheetOption Picks one sheet by name, with the same notation as docproc's anchors.
func TestRenderSheetOption(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		if _, err := f.NewSheet("第二张"); err != nil {
			t.Fatal(err)
		}
		set(t, f, "Sheet1", "A1", "第一张")
		set(t, f, "第二张", "A1", "第二张")
	})
	v := render(t, path, Options{Sheet: "第二张"})
	if len(v.Sheets) != 1 || v.Sheets[0].Name != "第二张" {
		t.Errorf("只画一张表却没只交出一张：%+v", v.Sheets)
	}
	mustAbsent(t, v.HTML, "第一张")
	if _, err := Render(path, Options{Sheet: "不存在"}); err == nil {
		t.Error("点名一张没有的表该报错，不该静默交出空白")
	} else if !strings.Contains(err.Error(), "第二张") {
		t.Errorf("报错该把现有的表列出来：%v", err)
	}
}

// TestRenderEscapesHostileContent 单元格文本与工作表名都来自文件，必须先转义再落笔。
//
// 预览页与产品接口同源：一裸的 < 就能在预览里开一枚标签，而它带着应用的身份跑。
func TestRenderEscapesHostileContent(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", `<script>alert(1)</script>`)
		set(t, f, "Sheet1", "B1", `带"引号与'单引号`)
		if err := f.SetSheetName("Sheet1", `怪"名<x>`); err != nil {
			t.Fatal(err)
		}
	})
	h := render(t, path, Options{}).HTML
	mustAbsent(t, h, `<script`)
	mustContain(t, h, "&lt;script&gt;alert(1)&lt;/script&gt;")
	mustContain(t, h, `data-sheet="怪&quot;名&lt;x&gt;"`)
	if strings.Contains(h, `style="width:calc(20ch + 5px)" "`) {
		t.Error("属性值里冒出了游离的引号")
	}
}

// TestRenderedRefsMatchDocprocAnchors 预览上的坐标与 docproc 网格的坐标必须是同一套。
//
// 这是三形里最容易静默的一种分叉：docproc 用 GetRows 的下标数行列，这一族用迭代趟数，
// 两种数法在「中间空一行」或「跳列」的文件上会给出不同的 A1。分叉之后用户在预览里
// 抄下 C3 交给 doc_patch，打到的却是别的格，而两边都报告成功。
func TestRenderedRefsMatchDocprocAnchors(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", "左上")
		set(t, f, "Sheet1", "C3", "跳行跳列")
		set(t, f, "Sheet1", "B5", "第五行")
		set(t, f, "Sheet1", "A7", "第七行")
	})
	v := render(t, path, Options{})
	got := tdCells(v.HTML)
	want := docprocGrid(t, path)
	for ref, text := range want {
		if text == "" {
			continue
		}
		if g, has := got[ref]; !has {
			t.Errorf("docproc 网格里的 %s（%s）在预览上没有对应坐标", ref, text)
		} else if g != text {
			t.Errorf("%s 的值分叉：预览 %q，网格 %q", ref, g, text)
		}
	}
	for ref, text := range got {
		if text == "" {
			continue
		}
		if w, has := want[ref]; !has {
			t.Errorf("预览上的 %s（%s）在 docproc 网格里没有，坐标不是同一套", ref, text)
		} else if w != text {
			t.Errorf("%s 的值分叉：预览 %q，网格 %q", ref, text, w)
		}
	}
}

// TestRenderCountsAndEmptySheet 计数口径：Cells 只数有字的格，空表也要交出一段结构。
func TestRenderCountsAndEmptySheet(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		set(t, f, "Sheet1", "A1", "一")
		set(t, f, "Sheet1", "B1", "二")
	})
	v := render(t, path, Options{})
	if v.Cells != 2 {
		t.Errorf("Cells=%d，期望 2（空格不计入）", v.Cells)
	}
	if len(v.Sheets) != 1 || v.Sheets[0].Rows != 1 {
		t.Errorf("概况不对：%+v", v.Sheets)
	}

	empty := writeXlsx(t, func(f *excelize.File) {})
	ev := render(t, empty, Options{})
	mustContain(t, ev.HTML, `<table class="ws-tbl"`)
	if ev.Cells != 0 {
		t.Errorf("空表却数出了 %d 格", ev.Cells)
	}
}

// ──────────────────────── 夹具用的读法 ────────────────────────

// docprocGrid 走 docproc 那条读取，把 Markdown 网格还原成 坐标 → 文本。
func docprocGrid(t *testing.T, path string) map[string]string {
	t.Helper()
	res, err := docproc.Default().Read(path, spi.ReadOptions{})
	if err != nil {
		t.Fatalf("docproc 读取失败：%v", err)
	}
	out := map[string]string{}
	lines := strings.Split(res.Markdown, "\n")
	var letters []string
	for _, ln := range lines {
		if !strings.HasPrefix(ln, "|") {
			continue
		}
		cells := strings.Split(strings.Trim(ln, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if len(cells) == 0 {
			continue
		}
		if cells[0] == "行/列" {
			letters = cells[1:]
			continue
		}
		if strings.HasPrefix(cells[0], "---") || allDashes(cells[0]) {
			continue
		}
		rn := cells[0]
		if _, err := atoi(rn); err != nil {
			continue
		}
		for j, v := range cells[1:] {
			if j >= len(letters) {
				break
			}
			out[letters[j]+rn] = v
		}
	}
	return out
}

func allDashes(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	for _, r := range s {
		if r != '-' && r != ' ' {
			return false
		}
	}
	return true
}

// tdAttr / thAttr 取某一格写出去的那条 style（判据要打在具体格上，扫全文会把隔壁格的声明算进来）。
var tdRe = regexp.MustCompile(`<td class="ws-cell" data-ref="([A-Z]+[0-9]+)"([^>]*)>`)

func tdAttr(t *testing.T, html, ref string) string {
	t.Helper()
	for _, m := range tdRe.FindAllStringSubmatch(html, -1) {
		if m[1] == ref {
			return m[2]
		}
	}
	t.Fatalf("产物里没有 %s 这一格\n%s", ref, html)
	return ""
}

// 行号格从批次 50 起的形状是 style、data-ol-level、行号，末尾**可能**再多一枚折叠钮。
// 这条只负责「按行号找到那一格并取出 style」，所以收到行号为止，不写 </th>——
// 写上就得为带钮的那一格再开一条分支，而钮该不该有是 outline_test.go 的判据，不是这把尺子的活。
var thRe = regexp.MustCompile(`<th class="ws-row-head" style="([^"]*)" data-ol-level="([0-9]+)">([0-9]+)`)

func thAttr(t *testing.T, html string, rowNum int) string {
	t.Helper()
	for _, m := range thRe.FindAllStringSubmatch(html, -1) {
		if m[3] == itoa(rowNum) {
			return m[1]
		}
	}
	t.Fatalf("产物里没有第 %d 行的行号格\n%s", rowNum, html)
	return ""
}

// mustCount 数一枚子串出现的次数。写这条而不是手数，是为了把「稀疏行补了几格」
// 这种形状钉死：它一旦少补，后面的列全往左挪一格。
func mustCount(t *testing.T, html, want string, n int) {
	t.Helper()
	if got := strings.Count(html, want); got != n {
		t.Errorf("%q 出现 %d 次，期望 %d 次\n%s", want, got, n, html)
	}
}

// 表上那一个总宽必须等于 colgroup 里各列之和——这一格判的不是「发没发」，而是「发得对不对账」：
// 少了它，fixed 布局不生效、列被内容顶宽（本机量过：文件写 42 字符的列画成 370px 而不是 299px）；
// 而它一旦与列不合（漏算行号槽、每列那 5px 只乘了一次），列宽会整体缩，症状同样是「不像 Excel」。
// 期望值从产物自己算，不抄常数：抄回来的那一个连自己错了都不知道。
func TestTableWidthMatchesItsColumns(t *testing.T) {
	colRe := regexp.MustCompile(`<col class="ws-(?:col|rh-col)"([^>]*)>`)
	calcRe := regexp.MustCompile(`width:calc\(\s*([0-9.]+)ch \+ ([0-9]+)px\s*\)`)
	tblRe := regexp.MustCompile(`<table class="ws-tbl" style="([^"]*)">`)

	// 每一列都按「calc(Nch + Mpx)」发，M 恒为 Excel 那一条公式里的加数。
	// 有一列读不到宽度时整张表都不发总宽（判据与理由见 totalWidthCSS），所以两种形状都要认。
	for _, c := range []struct {
		name      string
		build     func(f *excelize.File)
		wantWidth bool
	}{
		{"两道各自设宽", func(f *excelize.File) {
			if err := f.SetColWidth("Sheet1", "A", "A", 20); err != nil {
				t.Fatal(err)
			}
			if err := f.SetColWidth("Sheet1", "B", "B", 8.5); err != nil {
				t.Fatal(err)
			}
			set(t, f, "Sheet1", "A1", "甲")
			set(t, f, "Sheet1", "B1", "乙")
		}, true},
		{"藏着一列也要对账", func(f *excelize.File) {
			if err := f.SetColWidth("Sheet1", "A", "C", 12); err != nil {
				t.Fatal(err)
			}
			if err := f.SetColVisible("Sheet1", "B", false); err != nil {
				t.Fatal(err)
			}
			set(t, f, "Sheet1", "A1", "甲")
			set(t, f, "Sheet1", "B1", "藏着")
			set(t, f, "Sheet1", "C1", "丙")
		}, true},
	} {
		h := render(t, writeXlsx(t, c.build), Options{}).HTML
		tm := tblRe.FindStringSubmatch(h)
		if tm == nil {
			t.Fatalf("%s：认不出那张 <table>，本围栏无从对账", c.name)
		}
		var chars, pads float64
		n, noWidth := 0, 0
		for _, m := range colRe.FindAllStringSubmatch(h, -1) {
			cm := calcRe.FindStringSubmatch(m[1])
			if cm == nil {
				noWidth++
				continue
			}
			chars += mustAtof(t, cm[1])
			pads += mustAtof(t, cm[2])
			n++
		}
		if n+noWidth < 2 {
			t.Fatalf("%s：正对照失败，只认出 %d 列（另有 %d 列没宽度）", c.name, n, noWidth)
		}
		got := strings.TrimSpace(cssProp(tm[1], "width"))
		if !c.wantWidth || noWidth > 0 {
			if got != "" {
				t.Errorf("%s：有 %d 列没写宽度，表上还发着总宽 %q——那会把没宽度的一列压成 0 宽", c.name, noWidth, got)
			}
			continue
		}
		want := "calc(" + trimNum(chars) + "ch + " + trimNum(pads) + "px)"
		if got != want {
			t.Errorf("%s：表宽 %q 与那些列的和 %s 不合（列数 %d）", c.name, got, want, n)
		}
	}
}

// cssProp 从一条 inline style 里取某一个属性的值（没有＝空串）。
func cssProp(style, prop string) string {
	for _, d := range strings.Split(style, ";") {
		k, v, found := strings.Cut(strings.TrimSpace(d), ":")
		if found && k == prop {
			return v
		}
	}
	return ""
}

func mustAtof(t *testing.T, s string) float64 {
	t.Helper()
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
