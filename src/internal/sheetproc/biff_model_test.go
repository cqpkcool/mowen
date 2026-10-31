package sheetproc

// 几何桥的判据：一张 BIFF 表接进 sheetModel 之后，轨道、宽度、高度、合并与撞闸该是什么形状。
//
// 这一族判据量的是「页面那一侧数得出来的东西」，而不是记录里的字节——字节层的对错
// 由 biff_test.go 与仓库外那趟 xlrd 比对管，这里钉的是换算：同一份读数喂进 .xlsx 与 .xls
// 两个读者后，页面上那三道轨道、那一列的宽度、那一行的高度必须是同一个数。

import "testing"

// biffModelList 测试侧的读法：把 biffModels 那份逐表结果收成模型名单，任何一张表读失败就直接判红。
//
// 判据量的是几何换算，所以这里不放「单张表读失败」过去：那一支（名字与原因进警告、其余表照画）
// 由真接线的判据在 render_xls_test.go 里量，两处各管一件事。
// styler 从这份工作簿自己的衣服表配出来——数值格的显示文字要按它折，换一份衣服表就换一套折法。
func biffModelList(t *testing.T, b *biffBook, maxRows, maxCols int) []*sheetModel {
	t.Helper()
	list, err := b.biffModels(newBiffStyler(b.styles), maxRows, maxCols)
	if err != nil {
		t.Fatalf("接不进模型：%v", err)
	}
	out := make([]*sheetModel, 0, len(list))
	for _, r := range list {
		if r.err != nil {
			t.Fatalf("工作表 %s 读失败：%v", r.name, r.err)
		}
		out = append(out, r.m)
	}
	return out
}

// oneModel 一张表的合成件 → 页面模型（夹具里只有一张可画的工作表时用它）。
func oneModel(t *testing.T, name string, workbook []byte) *sheetModel {
	t.Helper()
	ms := biffModelList(t, synth(t, name, workbook), DefaultMaxRows, DefaultMaxCols)
	if len(ms) != 1 {
		t.Fatalf("夹具本该只有一张可画的表，接到 %d 张", len(ms))
	}
	return ms[0]
}

// cellFor 按「Excel 行号 + 0-based 列下标」取模型里那一格。
// 行号不是下标：隐藏的行不占轨道，页面上却照样数得出它是第几行。
func cellFor(t *testing.T, m *sheetModel, excelRow, col int) gridCell {
	t.Helper()
	for _, r := range m.rows {
		if r.num != excelRow {
			continue
		}
		if col >= len(r.cells) {
			t.Fatalf("第 %d 行只画到第 %d 格，没有列下标 %d", r.num, len(r.cells), col)
		}
		return r.cells[col]
	}
	t.Fatalf("模型里没有第 %d 行", excelRow)
	return gridCell{}
}

// 列宽的梯子：COLINFO → STANDARDWIDTH → DEFCOLWIDTH → 8 字符（源: xlrd/sheet.py:1719-1744）。
// 四环各造一份文件：漏掉哪一环，整张表就在页面上被画成隔壁那一档的宽度，而文件里什么都没少。
func TestBiffModelColumnWidthLadder(t *testing.T) {
	// 第④环：三条缺省记录都没写，落在那份实现自己写死的 8。
	m := oneModel(t, "wd_fallback", single(1252, nil, rNumber(0, 0, 0, 1)))
	if got := m.colWidthChars[0]; got != 8 {
		t.Fatalf("三条缺省记录全无时列宽＝%v，要 8（梯子最底那一环）", got)
	}

	// 第③环：DEFCOLWIDTH 的单位是字符，不该再被除一次 256。
	m = oneModel(t, "wd_defcol", single(1252, nil, rDefColWidth(12), rNumber(0, 0, 0, 1)))
	if got := m.colWidthChars[0]; got != 12 {
		t.Fatalf("DEFCOLWIDTH=12 时列宽＝%v，要 12 个字符", got)
	}

	// 第②环：STANDARDWIDTH 压过 DEFCOLWIDTH（真机语料里那一形就是 2304 与 8 同现）。
	m = oneModel(t, "wd_std", single(1252, nil,
		rDefColWidth(12), rStandardWidth(2304), rNumber(0, 0, 0, 1)))
	if got := m.colWidthChars[0]; got != 9 {
		t.Fatalf("STANDARDWIDTH=2304 应压过 DEFCOLWIDTH，列宽＝%v，要 9", got)
	}

	// 第①环：COLINFO 只管它声明的那一段列，段外的照旧走上面三环。
	m = oneModel(t, "wd_colinfo", single(1252, nil,
		rDefColWidth(12), rColInfo(0, 0, 5120, 0, 0), rNumber(0, 1, 0, 1)))
	if m.colWidthChars[0] != 20 {
		t.Fatalf("COLINFO 写 5120 的那一列宽＝%v，要 20（5120/256）", m.colWidthChars[0])
	}
	if m.colWidthChars[1] != 12 {
		t.Fatalf("COLINFO 没管到的第二列宽＝%v，要退到 DEFCOLWIDTH 的 12", m.colWidthChars[1])
	}
}

// 那三条缺省尺寸写在全局区与写在表子里都作数，表子里那一支优先。
// 两处都读不是冗余：规范把它们登记在全局区，而本机真机语料把它们写在每张表的子流里
// （取证：python scratch/xlsoracle/probe_defaults.py tmp/xlsfix/corpus，凡有者无一例外落在表子里）。
func TestBiffModelDefaultsReadFromBothRegions(t *testing.T) {
	globals := func(extra ...[]byte) []byte {
		return cat(append([][]byte{rec(opBOF, bofBody(bofTypeWorkbook)), codepageRec(1252), styleRecords()},
			extra...)...)
	}
	// 只在全局区：漏掉这一支，列宽会一路掉到梯子最底下那个 8。
	stream := bookStream(globals(rDefColWidth(11)),
		sheetSpec{name: "全局档", visible: true, body: sheetStream(rNumber(0, 0, 0, 1))})
	if m := oneModel(t, "wd_globals_only", stream); m.colWidthChars[0] != 11 {
		t.Fatalf("全局区的 DEFCOLWIDTH=11 没读到，列宽＝%v", m.colWidthChars[0])
	}

	// 两处都有：表子里那条作数——一张工作簿里每张表的缺省宽本可以各不相同。
	stream = bookStream(globals(rDefColWidth(11)),
		sheetSpec{name: "表子流", visible: true, body: sheetStream(rDefColWidth(7), rNumber(0, 0, 0, 1))})
	if m := oneModel(t, "wd_sheet_wins", stream); m.colWidthChars[0] != 7 {
		t.Fatalf("表子里的 DEFCOLWIDTH=7 应压过全局区那条，列宽＝%v", m.colWidthChars[0])
	}

	// 两条缺省记录分住两段流时，梯子的次序说了算、不由落点说了算：
	// 全局区的 STANDARDWIDTH（2816＝11 字符）仍压过表子里的 DEFCOLWIDTH。
	// 这一形语料里没有真件（见 biffDims 那条），钉的是那条梯子本身的推导，不是观察。
	stream = bookStream(globals(rStandardWidth(2816)),
		sheetSpec{name: "分住两段", visible: true, body: sheetStream(rDefColWidth(7), rNumber(0, 0, 0, 1))})
	if m := oneModel(t, "wd_split_regions", stream); m.colWidthChars[0] != 11 {
		t.Fatalf("全局区 STANDARDWIDTH 应压过表子里的 DEFCOLWIDTH，列宽＝%v，要 11", m.colWidthChars[0])
	}
}

// 行高：写了就用它，没写（或那一位置起）用 DEFAULTROWHEIGHT，两条都没有就交给页面自己排。
func TestBiffModelRowHeight(t *testing.T) {
	m := oneModel(t, "ht_all", single(1252, nil,
		rDefRowHeight(300), // 缺省 15 磅
		rRow(0, 400, false, false, false, 0),
		rRow(1, 500, true, false, false, 0), // fGhost＝这一行没自己定高度，用缺省
		rNumber(0, 0, 0, 1), rNumber(2, 0, 0, 1)))
	if m.rows[0].heightPt != 20 {
		t.Fatalf("ROW 写 400 缇的那一行高＝%v，要 20 磅", m.rows[0].heightPt)
	}
	if m.rows[1].heightPt != 15 {
		t.Fatalf("fGhost 那一行该用缺省 300 缇＝15 磅，读到 %v", m.rows[1].heightPt)
	}
	if m.rows[2].heightPt != 15 {
		t.Fatalf("没有 ROW 记录的第三行该用缺省 15 磅，读到 %v", m.rows[2].heightPt)
	}

	// 缺省那条都没有＝一个磅值都不写：0 在页面那一侧是「按内容排」，不是「高 0」。
	m = oneModel(t, "ht_none", single(1252, nil, rNumber(0, 0, 0, 1)))
	if m.rows[0].heightPt != 0 {
		t.Fatalf("没写 DEFAULTROWHEIGHT 时行高＝%v，要 0（交给页面）", m.rows[0].heightPt)
	}

	// 只有两字节那一形：缇值就在头两字节（源: xlrd/sheet.py:1241-1250 那两条分支）。
	m = oneModel(t, "ht_short", single(1252, nil, rDefRowHeightShort(255), rNumber(0, 0, 0, 1)))
	if m.rows[0].heightPt != 12.75 {
		t.Fatalf("两字节那一形 255 缇＝12.75 磅，读到 %v", m.rows[0].heightPt)
	}
}

// 隐藏的行不占轨道但要把行号数出来；隐藏的列不进轨道，宽度那一份还留着 slot
// （页面上 `<col>` 与 `<td>` 必须数同一份轨道，否则一列隐藏就把后面所有格子挪一位）。
func TestBiffModelHiddenRowsAndCols(t *testing.T) {
	m := oneModel(t, "hid_row_col", single(1252, nil,
		rRow(1, 0, true, true, false, 0),
		rColInfo(0, 0, 5120, 0, 1), // 位 0＝这一列藏着
		rNumber(0, 0, 0, 1), rNumber(1, 1, 0, 2), rNumber(2, 1, 0, 3)))
	if len(m.rows) != 2 {
		t.Fatalf("藏着第 2 行却画了 %d 道：%v", len(m.rows), m.rows)
	}
	if m.hiddenRows != 1 {
		t.Fatalf("hiddenRows＝%d，要 1（页面上那句警告靠它）", m.hiddenRows)
	}
	if m.rows[0].num != 1 || m.rows[1].num != 3 || m.rowNums[1] != 3 {
		t.Fatalf("行号没按 Excel 数：两道是 %d、%d，要 1 与 3", m.rows[0].num, m.rows[1].num)
	}
	if len(m.tracks) != 1 || m.tracks[0] != 1 {
		t.Fatalf("轨道＝%v，要只剩列下标 1（第一列藏着）", m.tracks)
	}
	if m.hiddenCols != 1 || m.colCount != 2 {
		t.Fatalf("hiddenCols＝%d、colCount＝%d，要 1 与 2", m.hiddenCols, m.colCount)
	}
	// 藏着的那一列宽度照旧读出来：它只是不占地面，不是没写过尺寸。
	if m.colWidthChars[0] != 20 {
		t.Fatalf("隐藏列的宽度＝%v，要 20", m.colWidthChars[0])
	}
}

// 撞闸：行与列各切一刀，报出第一道没画的行号与列序，页面上那句警告就靠这两个数。
func TestBiffModelGates(t *testing.T) {
	stream := single(1252, nil,
		rNumber(0, 0, 0, 1), rNumber(1, 0, 0, 2), rNumber(2, 0, 0, 3), rNumber(0, 3, 0, 4))
	m := biffModelList(t, synth(t, "gate_row_col", stream), 2, 2)[0]
	if m.rowCut != 3 || len(m.rows) != 2 {
		t.Fatalf("行的闸＝自第 %d 行起没画、画了 %d 道，要 3 与 2", m.rowCut, len(m.rows))
	}
	if m.colCut != 3 || m.colCount != 2 {
		t.Fatalf("列的闸＝自第 %d 列起没画、colCount＝%d，要 3 与 2", m.colCut, m.colCount)
	}
	if m.maxRows != 2 || m.maxCols != 2 {
		t.Fatalf("闸值没带下去：%d/%d，警告语要报的是这一趟生效的那两个数", m.maxRows, m.maxCols)
	}
	// 闸切掉的那一列里的格子必须整个不见，而不是留下一截尾巴。
	for _, r := range m.rows {
		for _, c := range r.cells {
			if c.col > 2 {
				t.Fatalf("闸外的 %s 被画进了页面", c.ref)
			}
		}
	}
}

// BIFF 的格子是稀疏的，而页面那一侧按列下标直接取格：中间的缺口要补成空格，
// 否则整行会往左挪、抄下来的 A1 坐标也全打偏一位。
func TestBiffModelCellsAreDenseByExcelColumn(t *testing.T) {
	m := oneModel(t, "dense_gap", single(1252, [][]byte{xusHigh("甲")},
		rNumber(0, 3, 5, 1), rLabelSST(0, 0, 0, 0)))
	row := m.rows[0]
	if len(row.cells) != 4 {
		t.Fatalf("第 1 行画了 %d 格，要画到 D 列那格为止＝4", len(row.cells))
	}
	if row.cells[3].ref != "D1" || row.cells[3].xfID != 5 || row.cells[3].col != 4 {
		t.Fatalf("D1 的锚点/衣服/列序＝%s/%d/%d，要 D1/5/4", row.cells[3].ref, row.cells[3].xfID, row.cells[3].col)
	}
	for i := 1; i < 3; i++ {
		if c := row.cells[i]; c.text != "" || c.xfID != 0 || c.col != i+1 || c.ref != biffCellName(i, 0) {
			t.Fatalf("补出来的第 %d 列＝%+v，要空文字、衣服 0、列序 %d", i+1, c, i+1)
		}
	}
	// 带着值的格才进 cellsDrawn 那笔账：D1 的显示文字要到数字格式那一层才有，
	// 但它确实不是空格，算成空白格等于页面上少报一格。
	if m.cellsDrawn != 2 {
		t.Fatalf("cellsDrawn＝%d，要 2（A1 的文字与 D1 的数）", m.cellsDrawn)
	}
}

// 合并区：起点格记住右下角的 Excel 坐标，区里其余那些**画出来了的**格被接管。
//
// C1 不在模型里——那一行只写到 B 列，而 .xlsx 那一侧同样如此（内容行的宽度取自己最右那格，
// 合并区只补那些整行没有记录的行）。两边同形就是要同形：多补一道会叫页面往右错一格。
func TestBiffModelMergesCoverAndPad(t *testing.T) {
	m := oneModel(t, "merge_cover", single(1252, [][]byte{xusHigh("标题")},
		rLabelSST(0, 1, 0, 0),            // 只有 B1 有字
		rMerges([][4]int{{0, 1, 1, 2}}))) // 文件里那四个数＝行 0..1、列 1..2 → B1:C2
	if m.colCount != 3 || len(m.rows) != 2 {
		t.Fatalf("矩形没被合并区撑开：colCount=%d、行数=%d，要 3 与 2", m.colCount, len(m.rows))
	}
	start := cellFor(t, m, 1, 1)
	if start.mergeEndCol != 3 || start.mergeEndRow != 2 {
		t.Fatalf("B1 记住的区右下角＝%d/%d，要 3/2（1-based 闭区间，与 .xlsx 那一侧同一种坐标）",
			start.mergeEndCol, start.mergeEndRow)
	}
	for _, at := range [][2]int{{2, 1}, {2, 2}} { // 第二行整行没记录，由合并区补出地面
		if c := cellFor(t, m, at[0], at[1]); !c.covered {
			t.Fatalf("%s 该被 B1 接管，页面上不该自己占一道", c.ref)
		}
	}
	if len(m.rows[1].cells) != 3 {
		t.Fatalf("只被合并区占着的那一行补了 %d 格，要到 C 列＝3", len(m.rows[1].cells))
	}

	// 合并区住在第三行：中间那一行既没格也没区，地面不能被补过去。
	// 这一支专门钉「取地面那本账按 Excel 行号问」——上一段那个区横跨行 1..2，
	// 两档数值相同，把下标少数一也照样绿；只有让空行与区错开行号，那一位差才量得出来。
	m = oneModel(t, "merge_pad_gap", single(1252, [][]byte{xusHigh("标题")},
		rLabelSST(0, 0, 0, 0),            // 只有 A1 有字：行 1 由内容撑开，行 2 整行没记录
		rMerges([][4]int{{2, 2, 1, 2}}))) // 0-based 行 2、列 1..2 → B3:C3
	if len(m.rows) != 3 || m.rows[0].num != 1 || m.rows[2].num != 3 {
		t.Fatalf("矩形没被补到第三行：行数=%d、行号=%v", len(m.rows), m.rowNums)
	}
	if n := len(m.rows[1].cells); n != 0 {
		t.Fatalf("第二行（既没格也不在区里）补了 %d 格，要 0——地面被补到隔壁那一行去了", n)
	}
	if n := len(m.rows[2].cells); n != 3 {
		t.Fatalf("第三行由合并区补出 %d 格，要到 C 列＝3", n)
	}
	if c := cellFor(t, m, 3, 1); c.covered || c.mergeEndCol != 3 || c.mergeEndRow != 3 {
		t.Fatalf("B3 该是区的头（右下角 3/3、不被接管），读数是 covered=%v、%d/%d",
			c.covered, c.mergeEndCol, c.mergeEndRow)
	}
	if c := cellFor(t, m, 3, 2); !c.covered {
		t.Fatalf("C3 该被 B3 接管，页面上不该自己占一道")
	}
}

// 冻结：WINDOW2 那位加上 PANE 的两档与锚点，原样递给页面（SheetBrief 要说得出冻在第几格）。
func TestBiffModelFrozenPassthrough(t *testing.T) {
	m := oneModel(t, "frozen_pass", single(1252, nil,
		rWindow2(0x0A), rPane(2, 1, 1, 2), rNumber(0, 0, 0, 1)))
	if m.frozenRows != 1 || m.frozenCols != 2 || m.frozenAnchor != "C2" {
		t.Fatalf("冻结读数＝%d/%d/%q，要 1/2/C2", m.frozenRows, m.frozenCols, m.frozenAnchor)
	}
	// PANE 在但 WINDOW2 没说冻结：那条分栏说的是普通分栏，页面不该钉两道 sticky 边。
	m = oneModel(t, "frozen_off", single(1252, nil, rWindow2(0x02), rPane(2, 1, 1, 2), rNumber(0, 0, 0, 1)))
	if m.frozenRows != 0 || m.frozenCols != 0 || m.frozenAnchor != "" {
		t.Fatalf("WINDOW2 没写冻结位时读数＝%d/%d/%q，要全空", m.frozenRows, m.frozenCols, m.frozenAnchor)
	}
}

// 一张格子都没有的表：既没有轨道也没有行——留一道的话，页面上会多出一列既没字也没衣服的空白。
func TestBiffModelEmptySheetHasNoTracks(t *testing.T) {
	m := oneModel(t, "empty_model", single(1252, nil))
	if m.colCount != 0 || len(m.tracks) != 0 || len(m.rows) != 0 {
		t.Fatalf("空表读出 colCount=%d、轨道=%v、行=%d，要全 0", m.colCount, m.tracks, len(m.rows))
	}
}

// 多表工作簿：每张可画的表各得一份模型，下标就是它在名单里的序号；
// 全是图表页或宏表时要点名拒绝，而不是回一张连表名都没有的空页面。
func TestBiffModelPerSheetAndAllNonSheets(t *testing.T) {
	global := cat(rec(opBOF, bofBody(bofTypeWorkbook)), codepageRec(1252), styleRecords())
	stream := bookStream(global,
		sheetSpec{name: "甲", visible: true, kind: 0, body: sheetStream(rNumber(0, 0, 0, 1))},
		sheetSpec{name: "乙", visible: false, kind: 0, body: sheetStream(rNumber(0, 0, 0, 2), rNumber(1, 2, 0, 3))})
	ms := biffModelList(t, synth(t, "two_models", stream), DefaultMaxRows, DefaultMaxCols)
	if len(ms) != 2 || ms[0].name != "甲" || ms[0].index != 0 || ms[1].index != 1 {
		t.Fatalf("两张表没各得一份模型：%+v", ms)
	}
	if ms[1].visible || ms[1].cellsDrawn != 2 || ms[1].colCount != 3 {
		t.Fatalf("第二张表的读数走样了：visible=%v、cellsDrawn=%d、colCount=%d",
			ms[1].visible, ms[1].cellsDrawn, ms[1].colCount)
	}
	if ms[1].rows[0].cells[0].ref != "A1" || ms[1].rowNums[0] != 1 {
		t.Fatalf("第二张表第一格＝%+v，锚点要 A1", ms[1].rows[0].cells[0])
	}

	allCharts := bookStream(global, sheetSpec{name: "图表页", visible: true, kind: 2, body: sheetStream()})
	b := synth(t, "all_charts", allCharts)
	if _, err := b.biffModels(newBiffStyler(b.styles), DefaultMaxRows, DefaultMaxCols); err == nil {
		t.Fatal("整份工作簿只登记了图表页，却要它模型都不回——页面会是一张连表名都没有的空格")
	}
}
