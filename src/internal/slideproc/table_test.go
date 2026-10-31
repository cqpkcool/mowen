// DrawingML 表格：列宽吃 gridCol 的比例、合并吃 a:tc 自己的属性、锚定吃 a:tcPr。
//
// 这一本是从 objects_test.go 里拆出来的（那边的体量贴着仓库那道单文件 1,000 行围栏）。
// 分工照旧：样式链在 style_test.go，六层文字链在 text_test.go，放映序与占位符继承在 deck_test.go，
// 图片/图框/裁切与画不出那一族的点名在 objects_test.go，**表格里那些数怎么落进格子**在这一本。
// 取数的把手（tdTags / cellAround / colTags / paddingVals / wantNum / wantEMU）住在 objects_test.go，
// 同包可见，两本共用一份——同一把尺子量两张表，才不会一本量对了另一本量的是另一件事。
//
// 期望值两拨，逐条写明出处：**抄自本机那份真稿**（slide19 那张表）的是手算，
// 夹具造的按夹具的数手算。没有一条是拿实现跑出来的输出回填的。
package slideproc

import (
	"math"
	"strconv"
	"strings"
	"testing"
)

func tblDeck(inner string) fx {
	return fx{slides: []fxSlide{{spTree: fxFrame("表格", "", fxURITable, inner, fxFrameBox(50, 30, 400, 120))}}}
}

func TestTableColumnsAreGridColProportions(t *testing.T) {
	t.Run("按 gridCol 的比例", func(t *testing.T) {
		// 1:2:1 ⇒ 25% / 50% / 25%。列宽写的是 EMU，落进那枚版面框走的是比例而不是磅值：
		// 文件里那几列加起来可以比版面框宽（PowerPoint 按比例塞进框里），
		// 照抄磅值就画出一张比框宽的表。
		inner := fxTbl("", []int64{1270000, 2540000, 1270000},
			fxRow(20, fxTc("", "", "", fxP("", "", fxRun("甲", "")))))
		_, m, _ := deckAndSlide(t, tblDeck(inner))
		cols := onlyShape(t, m).tbl.cols
		for i, want := range []float64{0.25, 0.5, 0.25} {
			if math.Abs(cols[i]-want) > 1e-9 {
				t.Errorf("第 %d 列占比 %v，期望 %v", i+1, cols[i], want)
			}
		}
		html := fxRender(t, tblDeck(inner)).HTML
		colEls := colTags(t, html)
		if got := len(colEls); got != 3 {
			t.Fatalf("<col> 有 %d 条，期望 3 条", got)
		}
		for i, want := range []float64{25, 50, 25} {
			wantNum(t, "第 "+strconv.Itoa(i+1)+" 列宽", cssNum(t, colEls[i], "width"), want)
		}
		// 那三枚比例只有在 fixed 下才作数：auto 时浏览器按内容重排，gridCol 读出来的
		// 就成了建议值——页面上表仍是对齐的三列，而每一列的宽与文件里写的那一对数无关。
		ti := strings.Index(html, "<table ")
		if ti < 0 {
			t.Fatalf("页面上没有 <table>：%s", html)
		}
		// 结束下标要**加上 ti**：Index 量的是 html[ti:] 里的偏移，直接拿去当 html 的绝对下标用，
		// 切出来的是半截标签，判据会在页面其实写着 fixed 的时候报红。
		open := html[ti:]
		tag := open[:strings.Index(open, ">")+1]
		if !strings.Contains(tag, "table-layout:fixed") {
			t.Errorf("<table> 没写 table-layout:fixed：%s", tag)
		}
	})
	t.Run("列宽全是 0 时等分", func(t *testing.T) {
		_, m, _ := deckAndSlide(t, tblDeck(fxTbl("", []int64{0, 0}, fxRow(20))))
		for i, c := range onlyShape(t, m).tbl.cols {
			if math.Abs(c-0.5) > 1e-9 {
				t.Errorf("第 %d 列 %v，期望 0.5（合计为 0 时等分，不是画一张零宽的表）", i+1, c)
			}
		}
	})
	t.Run("没有 gridCol 就不写 colgroup", func(t *testing.T) {
		html := fxRender(t, tblDeck(`<a:tbl><a:tblPr/><a:tblGrid/><a:tr h="254000"><a:tc><a:txBody>`+
			`<a:bodyPr/><a:lstStyle/></a:txBody><a:tcPr/></a:tc></a:tr></a:tbl>`)).HTML
		if strings.Contains(html, "<colgroup>") {
			t.Errorf("列数为 0 还写了 colgroup：%s", html)
		}
	})
}

func TestTableRowHeightAndCellFont(t *testing.T) {
	inner := fxTbl("", []int64{1270000, 1270000},
		fxRow(20, fxTc("", "", "", fxP("", "", fxRun("甲", `sz="1000"`))),
			fxTc("", "", "", fxP("", "", fxRun("乙", "")))),
		fxRow(0, fxTc("", "", "", fxP("", "", fxRun("丙", ""))),
			fxTc("", "", "", fxP("", "", fxRun("丁", "")))))
	html := fxRender(t, tblDeck(inner)).HTML
	if got := strings.Count(html, `<tr style="height:20pt">`); got != 1 {
		t.Errorf("写了 h 的那一行没落到 20pt（命中 %d 次）：%s", got, html)
	}
	// 行高没写时落 0pt：浏览器把它当**下限**而不是定值，内容多高行就多高，
	// 这一条与 PowerPoint 一致，所以不需要额外说明。
	if !strings.Contains(html, `<tr style="height:0pt">`) {
		t.Errorf("没写 h 的那一行没落笔：%s", html)
	}
	if !strings.Contains(html, `font-size:10pt`) {
		t.Errorf("格里的 sz=1000（百分之一磅）没读成 10 磅：%s", html)
	}
}

func TestTableSpansAndMergesLiveOnTcNotTcPr(t *testing.T) {
	// 起点格写 gridSpan/rowSpan，被接管的格写 hMerge/vMerge —— 四枚属性全在 <a:tc> 自己上。
	// 这份稿子 slide19.xml 的 11 处 gridSpan="2" 与 11 处 hMerge="1" 就是这么写的，
	// 而紧挨着它们的 <a:tcPr/> 是空的：从 tcPr 取这一族的后果不是报错，是合并整族静默失效。
	one := fxTbl("", []int64{1270000, 1270000},
		fxRow(20, fxTc(`gridSpan="2"`, "", "", fxP("", "", fxRun("表头", ""))),
			fxTc(`hMerge="1"`, "", "", "")))
	_, m, _ := deckAndSlide(t, tblDeck(one))
	cells := onlyShape(t, m).tbl.rows[0].cells
	if cells[0].colSpan != 2 {
		t.Errorf("colSpan=%d，期望 2（gridSpan 写在 a:tc 上）", cells[0].colSpan)
	}
	if !cells[1].hMerge {
		t.Error("hMerge 没读到，被接管的那一格会再画一遍空格")
	}
	if got := len(tdTags(t, fxRender(t, tblDeck(one)).HTML)); got != 1 {
		t.Fatalf("这一行画了 %d 格，期望起点格 1 格", got)
	}
	if !strings.Contains(fxRender(t, tblDeck(one)).HTML, `colspan="2"`) {
		t.Error("没有 colspan=\"2\"")
	}

	// 纵向：第二行那一格被第一行的 rowSpan 接管，整格不该再出现。
	two := fxTbl("", []int64{1270000, 1270000},
		fxRow(20, fxTc(`rowSpan="2"`, "", "", fxP("", "", fxRun("合并", ""))),
			fxTc("", "", "", fxP("", "", fxRun("乙", "")))),
		fxRow(20, fxTc(`vMerge="1"`, "", "", ""), fxTc("", "", "", fxP("", "", fxRun("丁", "")))))
	html := fxRender(t, tblDeck(two)).HTML
	if got := len(tdTags(t, html)); got != 3 {
		t.Fatalf("<td> 共 %d 枚，期望 3（第二行只剩右边那一格）：%s", got, html)
	}
	if !strings.Contains(html, `rowspan="2"`) {
		t.Error("没有 rowspan=\"2\"")
	}

	// 反面对照：同一串属性写到 a:tcPr 上**不算数**。
	// 这条不是洁癖——「两个地方都读」也能让上面几条绿，却会把文件里没写的东西读出来，
	// 而规范与真文件都只把这几枚挂在 a:tc 上。
	wrong := fxTbl("", []int64{1270000, 1270000},
		fxRow(20, fxTc("", `gridSpan="2" hMerge="1"`, "", fxP("", "", fxRun("表头", ""))),
			fxTc("", "", "", fxP("", "", fxRun("次", "")))))
	_, mw, _ := deckAndSlide(t, tblDeck(wrong))
	if c := mw.shapes[0].tbl.rows[0].cells[0]; c.colSpan != 1 || c.hMerge {
		t.Errorf("从 tcPr 里读到了跨格/合并（colSpan=%d, hMerge=%v）——那不该算数", c.colSpan, c.hMerge)
	}
}

func TestTableCellAnchorInsetsAndFillComeFromTcPr(t *testing.T) {
	// 竖排锚定与四边内距才是 a:tcPr 的属性；格里的 a:bodyPr 在表格里恒是空的，
	// 所以这一处是唯一的出处。那份稿子给 64 枚格写着 anchor="ctr"、28 枚写着 mar*="6667"。
	inner := fxTbl("", []int64{1270000, 1270000},
		fxRow(20,
			fxTc("", `anchor="ctr" marL="6667" marR="6667" marT="6667"`, "", fxP("", "", fxRun("中", ""))),
			fxTc("", `marL="12700"`, `<a:solidFill><a:srgbClr val="FFC000"/></a:solidFill>`,
				fxP("", "", fxRun("底", "")))),
		fxRow(20, fxTc("", "", "", fxP("", "", fxRun("顶", ""))),
			fxTc("", `anchor="b"`, "", fxP("", "", fxRun("下", "")))))
	tags := tdTags(t, fxRender(t, tblDeck(inner)).HTML)
	if len(tags) != 4 {
		t.Fatalf("读到 %d 格", len(tags))
	}
	// 浏览器 td 的缺省是 vertical-align:middle，而链上没人写 anchor 时的读数是 t：
	// 不落笔就是把「文件说顶着」画成居中，且这条错会被 td 的缺省盖成「看着还行」。
	if !strings.Contains(tags[0], "vertical-align:middle") {
		t.Errorf("anchor=ctr 没落成 middle：%s", tags[0])
	}
	if !strings.Contains(tags[2], "vertical-align:top") {
		t.Errorf("没写 anchor 的那格该顶着：%s", tags[2])
	}
	if !strings.Contains(tags[3], "vertical-align:bottom") {
		t.Errorf("anchor=b 没落成 bottom：%s", tags[3])
	}

	p := paddingVals(t, tags[0])
	if len(p) != 4 {
		t.Fatalf("padding 只有 %d 个数：%v", len(p), p)
	}
	wantNum(t, "上内距(marT)", p[0], 0.5249606299212598)
	wantNum(t, "右内距(marR)", p[1], 0.5249606299212598)
	// marB 没写 ⇒ 沿用 a:bodyPr 的规范缺省 45720 EMU＝3.6 磅（不是 0，也不是 marT 那个数）。
	wantNum(t, "下内距(缺省)", p[2], 3.6)
	wantNum(t, "左内距(marL)", p[3], 0.5249606299212598)

	if !strings.Contains(tags[1], "background:#ffc000") {
		t.Errorf("tcPr 里的底色没落进这格：%s", tags[1])
	}
	if hasCSS(tags[2], "background") {
		t.Errorf("没写填充的格被涂了色：%s", tags[2])
	}
}

func TestTableStyleIdIsNamedNotApplied(t *testing.T) {
	inner := fxTbl("{5C22544A-7EE6-4342-B048-85BDC9FD1C3A}", []int64{1270000, 1270000},
		fxRow(20, fxTc("", "", "", fxP("", "", fxRun("甲", ""))),
			fxTc("", "", "", fxP("", "", fxRun("乙", "")))))
	f := tblDeck(inner)
	_, _, v := deckAndSlide(t, f)
	mustWarn(t, v, "1 张表格写着 tableStyleId")
	// 表样式没套用＝这一张表**没有**任何凭空的斑马纹与表头底色。
	html := fxRender(t, f).HTML
	for _, tag := range tdTags(t, html) {
		if hasCSS(tag, "background") {
			t.Errorf("表样式被套进了格子：%s", tag)
		}
	}
}
