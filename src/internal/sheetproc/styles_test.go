package sheetproc

// 样式号 → 衣服 这一层的契约。
//
// 这里盯的错法只有一句话：**同一件事不许有两把尺子**。颜色走 excelize 自己的
// GetBaseColor/ThemeColor，线型序号走 excelize 自己的那串表，数字格式走它解出来的号。
// 一旦这一族自己再解一遍（比如直接抄 Font.Color 那串裸 hex），症状是
// 「字体一个色、底色另一个色」，而两个色看上去都挺合理。

import (
	"strings"
	"testing"

	"github.com/xuri/excelize/v2"
)

func openDec(t *testing.T, path string) (*excelize.File, *styleDecoder) {
	t.Helper()
	f, err := excelize.OpenFile(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return f, &styleDecoder{f: f, sheet: "Sheet1", byID: map[int]*cellStyle{}}
}

// TestBorderStyleTableIsIndexedByExcelizeNumber 线型序号往返：写进去 Style=n，读回来必须还是 n，
// 而 borderCSS 就是按这个 n 取行的。这条钉住「表的下标」这件事本身。
//
// 表与 excelize 内部那串 styleBorders（none, thin, medium, dashed, dotted, thick, double,
// hair, mediumDashed, dashDot, mediumDashDot, dashDotDot, mediumDashDotDot, slantDashDot）
// 的顺序必须一致；顺序改了这条会红，而不是页面上悄悄换一种线。
func TestBorderStyleTableIsIndexedByExcelizeNumber(t *testing.T) {
	if len(borderCSS) != 14 {
		t.Fatalf("borderCSS 有 %d 行，期望 14 行（xlsx 的线型一共 14 种，含 0＝none）", len(borderCSS))
	}
	if borderCSS[0].width != "" {
		t.Error("0 号线型不该画出一条线：那是 none")
	}
	path := writeXlsx(t, func(f *excelize.File) {
		for n := 1; n < len(borderCSS); n++ {
			id := styleOf(t, f, &excelize.Style{Border: []excelize.Border{
				{Type: "left", Style: n, Color: "000000"}}})
			set(t, f, "Sheet1", "A"+itoa(n), "线"+itoa(n))
			dress(t, f, "Sheet1", "A"+itoa(n), "A"+itoa(n), id)
		}
	})
	_, d := openDec(t, path)
	for n := 1; n < len(borderCSS); n++ {
		// 逐条 NewStyle→GetStyle：n 号解回来的就是 n 号那件衣服（号没被 excelize 挪位）
		st, err := d.f.GetStyle(styleIDOf(t, d, "A"+itoa(n)))
		if err != nil {
			t.Fatalf("第 %d 号线型读不回样式：%v", n, err)
		}
		if len(st.Border) != 1 || st.Border[0].Style != n {
			t.Fatalf("第 %d 号线型在往返中变成了 %+v：号的空间被动过，borderCSS 的下标不能再用", n, st.Border)
		}
		got := d.get(styleIDOf(t, d, "A"+itoa(n))).border[sideLeft]
		want := borderCSS[n].width + " " + borderCSS[n].style + " #000000"
		if got != want {
			t.Errorf("线型 %d 画成 %q，期望 %q", n, got, want)
		}
	}
	// 点划族那几行必须记账：CSS 里没有「点划」这一型，画成近似虚线要说明。
	v := render(t, path, Options{})
	if !strings.Contains(joined(v.Warnings), "点划线族") {
		t.Errorf("画了 6 条点划族却没记账：%v", v.Warnings)
	}
}

// styleIDOf 从格子上把样式号问回来（写夹具时用的号，读侧应当一模一样）。
func styleIDOf(t *testing.T, d *styleDecoder, ref string) int {
	t.Helper()
	id, err := d.f.GetCellStyle(d.sheet, ref)
	if err != nil {
		t.Fatalf("取 %s 的样式号失败：%v", ref, err)
	}
	return id
}

// TestColorGoesThroughExcelizeRuler 主题色 + tint 解出来的那个 hex，必须等于 excelize
// 给填色与边框用的同一条算式的结果。
//
// 这条不是「测个色号对不对」，而是钉住我们没有自己算一遍：Font.Color 里躺着的是
// 去掉 FF 的裸串，而 theme/tint 那两层不解就是错的色。
func TestColorGoesThroughExcelizeRuler(t *testing.T) {
	// 主题号取 1（dk1＝黑）而不是 0：0 号在缺省主题下是白，白加 tint 还是白，
	// 那条「有没有走 ThemeColor」的判据就成了空的。
	theme1, tint := 1, 0.5
	path := writeXlsx(t, func(f *excelize.File) {
		id := styleOf(t, f, &excelize.Style{Font: &excelize.Font{ColorTheme: &theme1, ColorTint: tint}})
		set(t, f, "Sheet1", "A1", "主题色")
		dress(t, f, "Sheet1", "A1", "A1", id)
	})
	f, d := openDec(t, path)
	got := d.get(styleIDOf(t, d, "A1")).color
	base := normHex(f.GetBaseColor("", 0, &theme1))
	want := normHex(excelize.ThemeColor(f.GetBaseColor("", 0, &theme1), tint))
	if want == "" {
		t.Fatal("夹具本身解不出颜色，判据成了空的")
	}
	if want == base {
		t.Fatalf("夹具退化：主题号 %d 在 tint=%v 下颜色不变（%s），这条判据量不到 tint", theme1, tint, want)
	}
	if got != want {
		t.Errorf("主题色解成 %q，excelize 那条算式给的是 %q", got, want)
	}
	h := render(t, path, Options{}).HTML
	if !strings.Contains(h, "color:#"+want) {
		t.Errorf("页面上没画出这个色（缺 #%s）\n%s", want, h)
	}
}

// TestUndeclaredFontColorIsNotInvented 只写着 indexed=0 的颜色＝「没说」，不许替文件编一个黑。
//
// Font.ColorIndexed 是 int，0 既是合法的索引色（黑）也是零值，两边分不开。
// 判成「说了黑」的后果是给整张表每一格都写一条 color:#000000——看着正常，
// 而它盖掉了语网那侧可能存在的深色主题。
func TestUndeclaredFontColorIsNotInvented(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		id := styleOf(t, f, &excelize.Style{Font: &excelize.Font{Size: 12}})
		set(t, f, "Sheet1", "A1", "只写了字号")
		dress(t, f, "Sheet1", "A1", "A1", id)
	})
	_, d := openDec(t, path)
	if c := d.get(styleIDOf(t, d, "A1")).color; c != "" {
		t.Errorf("文件没说颜色，却解出了 %q", c)
	}
	h := render(t, path, Options{}).HTML
	if strings.Contains(tdAttr(t, h, "A1"), "color:") {
		t.Errorf("裸格被写上了颜色：%s", tdAttr(t, h, "A1"))
	}
}

// TestIndexedColorResolvesOrIsAccounted 遗留索引色：要么解出颜色，要么记账，不许静默丢掉。
func TestIndexedColorResolvesOrIsAccounted(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		id := styleOf(t, f, &excelize.Style{Font: &excelize.Font{ColorIndexed: 5}})
		set(t, f, "Sheet1", "A1", "索引色 5")
		dress(t, f, "Sheet1", "A1", "A1", id)
	})
	_, d := openDec(t, path)
	c := d.get(styleIDOf(t, d, "A1")).color
	if c == "" && d.unresolvedColor == 0 {
		t.Error("索引色既没解出来也没记账")
	}
	if c != "" && len(c) != 6 {
		t.Errorf("解出来的颜色不合形状：%q", c)
	}
}

// TestFillKindsThatCssCannotDraw 渐变与非纯色图案：各取其色并计数，不许静默。
//
// 夹具里的颜色一律写 6 位 RGB：excelize 的写入侧是 "FF"+给定串（getPaletteColor），
// 而读侧把解出的 8 位串砍掉开头那两枚（getThemeColor 的 TrimPrefix "FF"）。
// 夹具里多写两位 alpha 就成了 10 位串，两头都对不上——那是夹具的错，不是这层的。
func TestFillKindsThatCssCannotDraw(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		solid := styleOf(t, f, &excelize.Style{Fill: excelize.Fill{
			Type: "pattern", Pattern: 1, Color: []string{"FFFF00"}}})
		fx := styleOf(t, f, &excelize.Style{Fill: excelize.Fill{
			Type: "pattern", Pattern: 2, Color: []string{"00FF00"}}})
		set(t, f, "Sheet1", "A1", "实心")
		set(t, f, "Sheet1", "A2", "斜纹")
		dress(t, f, "Sheet1", "A1", "A1", solid)
		dress(t, f, "Sheet1", "A2", "A2", fx)
	})
	_, d := openDec(t, path)
	if got := d.get(styleIDOf(t, d, "A1")).fill; got != "ffff00" {
		t.Errorf("实心底色解成 %q，期望 ffff00", got)
	}
	if got := d.get(styleIDOf(t, d, "A2")).fill; got != "00ff00" {
		t.Errorf("图案填充解成 %q，期望取它那一个颜色", got)
	}
	if d.patternFx != 1 {
		t.Errorf("非纯色图案记了 %d 笔，期望 1", d.patternFx)
	}
	v := render(t, path, Options{})
	if !strings.Contains(joined(v.Warnings), "图案填充") {
		t.Errorf("页面上没说明图案填充被画成纯色：%v", v.Warnings)
	}
	// 实心那格不该顺带把「图案填充」的账算到自己头上
	if !strings.Contains(tdAttr(t, v.HTML, "A1"), "background") {
		t.Error("实心底色没画出来")
	}
}

// TestDiagonalBorderIsAccountedNotDrawn 对角线：CSS 没有这一型，画不出但必须数得出。
func TestDiagonalBorderIsAccountedNotDrawn(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		id := styleOf(t, f, &excelize.Style{Border: []excelize.Border{
			{Type: "diagonalUp", Style: 1, Color: "000000"}}})
		set(t, f, "Sheet1", "A1", "斜线格")
		dress(t, f, "Sheet1", "A1", "A1", id)
	})
	_, d := openDec(t, path)
	st := d.get(styleIDOf(t, d, "A1"))
	for i, name := range []string{"左", "右", "上", "下"} {
		if st.border[i] != "" {
			t.Errorf("对角线被安到了第 %d 边（%s）：%q", i, name, st.border[i])
		}
	}
	if d.diagonal != 1 {
		t.Errorf("斜线记了 %d 笔，期望 1", d.diagonal)
	}
	if !strings.Contains(joined(render(t, path, Options{}).Warnings), "斜线边框") {
		t.Error("页面上没说斜线画不出来")
	}
}

// TestBorderNumberOutsideTheTableIsIgnored 越界的线型号不猜：认不出就不画这条边。
//
// 这一格是畸形文件的形状：把 99 号当 thin 画出去，用户会以为文件里真有一条线。
func TestBorderNumberOutsideTheTableIsIgnored(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		id := styleOf(t, f, &excelize.Style{Border: []excelize.Border{{Type: "left", Style: 99}}})
		set(t, f, "Sheet1", "A1", "畸形线型")
		dress(t, f, "Sheet1", "A1", "A1", id)
	})
	_, d := openDec(t, path)
	if got := d.get(styleIDOf(t, d, "A1")).border[sideLeft]; got != "" {
		t.Errorf("99 号线型被画成了 %q", got)
	}
}

// TestNumfmtDrivesGeneralAlignment 数字格式号决定 general 下该不该靠右。
//
// 内置号非 0 必然是数或日期；自定义号要避开 @ 与字面串。这里两条都过一遍，
// 因为 general 的判据只有这两条真读数可用（excelize 的读侧不回单元格类型）。
func TestNumfmtDrivesGeneralAlignment(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		num := styleOf(t, f, &excelize.Style{NumFmt: 3})
		txt := styleOf(t, f, &excelize.Style{CustomNumFmt: strPtr("@")})
		cus := styleOf(t, f, &excelize.Style{CustomNumFmt: strPtr("0.00")})
		set(t, f, "Sheet1", "A1", 1)
		set(t, f, "Sheet1", "A2", "文字")
		set(t, f, "Sheet1", "A3", 2)
		dress(t, f, "Sheet1", "A1", "A1", num)
		dress(t, f, "Sheet1", "A2", "A2", txt)
		dress(t, f, "Sheet1", "A3", "A3", cus)
	})
	_, d := openDec(t, path)
	if !d.get(styleIDOf(t, d, "A1")).numfmtIsNumeric {
		t.Error("内置 3 号（#,##0）被当成了文本格式")
	}
	if d.get(styleIDOf(t, d, "A2")).numfmtIsNumeric {
		t.Error("文本模板 @ 被当成了数的格式")
	}
	// 自定义号那一支必须真的经过解码器：excelize 把非内置号解成 CustomNumFmt 而 NumFmt 留 0
	// （本机实测），所以「内置号非 0」那半条判据对它没用，只有后半条能救。
	if !d.get(styleIDOf(t, d, "A3")).numfmtIsNumeric {
		t.Error("自定义号 0.00 在解码器这一层被当成了文本格式")
	}
	// 前提本身也要看得见：这一号的 NumFmt 必须是 0、码住在 CustomNumFmt 上，
	// 否则上面那条判据测的就不是「自定义号那一支」，而是内置号那条老路。
	if raw, err := d.f.GetStyle(styleIDOf(t, d, "A3")); err != nil {
		t.Fatal(err)
	} else if raw.NumFmt != 0 || raw.CustomNumFmt == nil || *raw.CustomNumFmt != "0.00" {
		t.Fatalf("夹具的自定义号被解成了 NumFmt=%d / CustomNumFmt=%+v，前提不成立", raw.NumFmt, raw.CustomNumFmt)
	}
	for code, want := range map[string]bool{
		"0.00":     true,
		"#,##0.00": true,
		"@":        false,
		"0000":     true, // 定长数字模板（工号那一类），仍是数的格式
		`"元"0.00`:  true,
	} {
		if got := numericCustomFmt(strPtr(code)); got != want {
			t.Errorf("自定义格式码 %q 判成 %v，期望 %v", code, got, want)
		}
	}
	if numericCustomFmt(nil) {
		t.Error("没有自定义码时不该判成数的格式")
	}
}

func strPtr(s string) *string { return &s }

// TestFillColorUnreadableIsNamed 底色读不到色值时必须在页面上点名，不许悄悄少一块。
//
// 这一条是被前端 e2e 逼出来的：一份没有主题表（xl/theme/*.xml）的工作簿——手工造的极简 xlsx
// 与不少第三方导出器都这么发——excelize 的 getThemeColor 对**任何**颜色写法都回空串，
// 于是 Fill.Color 是 [""]：切片非空而色值是空的。按长度判就整条漏掉，
// 症状是「预览能打开、B2 那块底色凭空没了」，而警告里只有别的那几句。
func TestFillColorUnreadableIsNamed(t *testing.T) {
	path := writeXlsx(t, func(f *excelize.File) {
		solid := styleOf(t, f, &excelize.Style{Fill: excelize.Fill{
			Type: "pattern", Pattern: 1, Color: []string{"1F4E79"}}})
		set(t, f, "Sheet1", "A1", "底色格")
		dress(t, f, "Sheet1", "A1", "A1", solid)
	})
	// 正向那半先走一遍：同一份包带着主题表时底色是画得出来的。
	// 少了这一半，下面那条红就分不清是「摘主题摘出了效果」还是「底色本来就没画」。
	with := render(t, path, Options{})
	if !strings.Contains(tdAttr(t, with.HTML, "A1"), "background") {
		t.Fatal("夹具退化：带主题表的那一份也没画出底色，这条判据量不到任何东西")
	}

	bare := dropThemePart(t, path)
	v := render(t, bare, Options{})
	if strings.Contains(tdAttr(t, v.HTML, "A1"), "background") {
		t.Errorf("没有主题表却画出了底色：那个色值是从哪来的？%s", tdAttr(t, v.HTML, "A1"))
	}
	if !strings.Contains(joined(v.Warnings), "读不到") {
		t.Errorf("底色整块没了却没点名：%v", v.Warnings)
	}
	if !strings.Contains(joined(v.Warnings), "1 处") {
		t.Errorf("没点名丢了几处：%v", v.Warnings)
	}
}

// TestFillKindsWithoutColorAreNotAllLosses 无色的那一族（none 与 gray125/gray0625）不该被算成损失。
//
// 这一条只能直接问 helper：excelize 的写入侧拒绝「Pattern>0 而不给颜色」
// （styles.go:147 的 ErrFillPatternColor），真包里造不出这几型。
// 反向那一半（solid 与斜纹族要记账）由上面那条真包的判据守着，两条合起来才是那 1..16 的界。
func TestFillKindsWithoutColorAreNotAllLosses(t *testing.T) {
	d := &styleDecoder{byID: map[int]*cellStyle{}}
	for _, p := range []int{0, 17, 18} {
		if got := d.fillOf(excelize.Fill{Type: "pattern", Pattern: p, Color: []string{""}}); got != "" {
			t.Errorf("%d 型解出了色值 %q，这几型本来无色", p, got)
		}
	}
	if d.fillNoColor != 0 {
		t.Errorf("无色的那一族被记了 %d 笔，期望 0 笔", d.fillNoColor)
	}
	for _, p := range []int{1, 2, 16} {
		if got := d.fillOf(excelize.Fill{Type: "pattern", Pattern: p, Color: []string{""}}); got != "" {
			t.Errorf("%d 型解出了色值 %q，手里没色就该回空", p, got)
		}
	}
	if d.fillNoColor != 3 {
		t.Errorf("实心与图案族记了 %d 笔，期望 3 笔", d.fillNoColor)
	}
}
