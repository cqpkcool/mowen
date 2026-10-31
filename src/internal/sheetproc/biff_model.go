// 几何的出口：把一张 BIFF 表接进与 .xlsx 同一份 sheetModel，让页面那一侧只有一把尺子。
//
// 为什么要有这一层而不是给 .xls 另画一套 HTML：列宽的单位（数字 0 的个数）、行高的单位（磅）、
// 轨道与格子的对应关系、合并区怎么数 colspan、撞闸怎么报——这些事实只该有一套口径。
// 两个读者各写一份的话，同一张表在 .xlsx 与 .xls 里会长得不一样，而那种差异在页面上
// 看起来永远像「数据读错了」而不是「几何换算错了」。
//
// 这一层只做映射，不做读数：格子、行、列、合并区、冻结都已经由 biff_sheet.go 落进 biffSheet，
// 这里只把它们排成页面要的那份形状（密排的 cells、按轨道下标的宽度、跳过的隐藏行列、撞闸的账）。
package sheetproc

import "fmt"

// biffFallbackWidthChars 梯子最底下那一格：三条缺省记录都没写时用的列宽（字符）。
//
// 这个数不是本层编的：被移植的那份实现在同一处回 8*256（源: xlrd/sheet.py:1744，
// 它自己的注释写着「8 is what Excel puts in a DEFCOLWIDTH record」），
// 而本机 22 份真机语料里凡是写了 DEFCOLWIDTH 的那几条，值也正是 8
// （取证：python scratch/xlsoracle/probe_defaults.py tmp/xlsfix/corpus）。
const biffFallbackWidthChars = 8

// biffDims 那三条「这一列/这一行没自己写尺寸时用什么」的记录。
//
// 落点量过：规范把它们登记在全局区，而真机 Excel 写在**每张表的子流**里
// （22 份语料里凡有者无一例外；取证脚本就是上面那条 probe_defaults.py，
// 它同时打印 xlrd 读到的值，所以落点与数值一趟量完）。
// 被移植的那份实现只在表位子流里读它们（源: xlrd/sheet.py:1045-1051、1241-1256），
// 而写入器两样都出过——所以两处都收，表子里那一份优先：那正是这张表自己说的尺寸。
type biffDims struct {
	defColWidthChars int // DEFCOLWIDTH：字符数（不是 256 分之一），0＝没写那条
	stdWidth256ths   int // STANDARDWIDTH：256 分之一字符，0＝没写那条
	defRowTwips      int // DEFAULTROWHEIGHT：缇，0＝没写那条
}

// read 把一条缺省尺寸记录落进这里；不是那三条就什么都不做。
//
// 同一条出现两遍时后写的算（与 biffSheet.putCell 同一个道理：Excel 改一次就重写一次，
// 畸形文件里同时存在两条只有「后面那条是新数据」这一种解释）。
// DEFAULTROWHEIGHT 的体有两种长度：MS-XLS 那份是 grbit(2)+缇(2)，而 xlrd 在只有 2 字节时
// 把整条当缇值（源: xlrd/sheet.py:1241-1250），这里照它两条都认。
// 那四条 grbit 不参与画图：被移植的那份实现把它存成 default_row_height_mismatch 之后
// 再没有在取高度的地方看过它（同处 :1256），而本机语料里它的取值恒为 0（同上那条取证）。
func (d *biffDims) read(op uint16, body []byte) {
	switch op {
	case opDefColWidth, opStandardWidth:
		if len(body) < 2 {
			return
		}
		if op == opDefColWidth {
			d.defColWidthChars = int(le16(body, 0))
		} else {
			d.stdWidth256ths = int(le16(body, 0))
		}
	case opDefRowHeight:
		switch {
		case len(body) >= 4:
			d.defRowTwips = int(le16(body, 2))
		case len(body) >= 2:
			d.defRowTwips = int(le16(body, 0))
		}
	}
}

// pick 逐字段定下这一张表用哪一份缺省：表子里写过就用它，没写过才用全局区那一条。
//
// 逐字段而不是整份挑的理由是「梯子次序不该由记录住在哪一段流里决定」：
// STANDARDWIDTH 那一环本来就压在 DEFCOLWIDTH 之上（colWidthChars 那条），整份挑会让
// 表子里那条 DEFCOLWIDTH 把全局区的 STANDARDWIDTH 挤掉，次序反过来。
// 这一形在本机语料里没有真件（凡是写了那几条的文件都把它们整组写在表子流里，取证见 biffDims），
// 所以它是由那条梯子推出来的读法，判据钉的是推导而不是观察。
func (d biffDims) pick(over biffDims) biffDims {
	out := d
	if over.defColWidthChars != 0 {
		out.defColWidthChars = over.defColWidthChars
	}
	if over.stdWidth256ths != 0 {
		out.stdWidth256ths = over.stdWidth256ths
	}
	if over.defRowTwips != 0 {
		out.defRowTwips = over.defRowTwips
	}
	return out
}

// colWidthChars 那一列在 Excel 里占几个字符宽。
//
// 取用次序就是被移植的那份实现的梯子（源: xlrd/sheet.py:1719-1744，BIFF8 那一段）：
// COLINFO → STANDARDWIDTH → DEFCOLWIDTH×256 → 8×256。
// 中间那一环不是摆设：语料里那份三张表的工作簿，第二、三张表没有任何 COLINFO，
// 它们的列宽全靠 STANDARDWIDTH=2304（也就是 9 字符）给出，跳过这一环就会把整张表画成 8 字符宽
// （现算：probe_defaults.py 打的 cw0 那两栏，一张 2304、另一张 2304 而不是 2048）。
//
// 单位在这条边界上换成字符：COLINFO 与 STANDARDWIDTH 存的是 256 分之一，DEFCOLWIDTH 存的是字符。
// 换算是**一次**而不是两次——读侧把那三条记录原样存着，只有这里才除。
func (b *biffBook) colWidthChars(sh *biffSheet, col int) float64 {
	if ci, ok := sh.cols[col]; ok {
		return ci.widthChars
	}
	d := b.dims.pick(sh.dims)
	if d.stdWidth256ths != 0 {
		return float64(d.stdWidth256ths) / 256
	}
	if d.defColWidthChars != 0 {
		return float64(d.defColWidthChars)
	}
	return biffFallbackWidthChars
}

// rowHeightPt 那一行在 Excel 里多高（磅）。
//
// ROW 记录写了高度就用它；写了但那一位置起（fGhost）或整条记录没有时，用 DEFAULTROWHEIGHT，
// 它也没有就回 0——0 在页面那一侧的意思是「交给浏览器按内容排」，与本包读 .xlsx 时
// GetRowHeight 问不到数那一支同一个口径（见 model.go 里那条「问不到就交给 CSS 自己排」）。
// 这里不替 Excel 编一个磅值：编出来的那一行高度会在页面上成为文件里没有的事实。
func (b *biffBook) rowHeightPt(sh *biffSheet, row int) float64 {
	if ri, ok := sh.rows[row]; ok && ri.hasHeight {
		return ri.heightPt
	}
	if tw := b.dims.pick(sh.dims).defRowTwips; tw > 0 {
		return float64(tw) / 20 // 缇 → 磅，与 readRow 里那一支同一个换算
	}
	return 0
}

// sheetModelOf 把一张读好的 BIFF 表接进页面模型。
//
// 排的次序与 .xlsx 那一侧的 loadSheet 逐段对应（矩形→列轨道→行轨道→合并区→冻结），
// 两边的差别只在「数据从哪来」，不在「页面怎么数」：
// 轨道、撞闸、隐藏计数这些账都由同一份结构记，页面上那份 HTML 也就只有一条生成路径。
//
// 数值格与布尔格的显示文字在这里填：那是数字格式那一层（本包的第二把尺子）的活，
// 而它只在**值落进格子的那一刻**记一次账——画 HTML 那一趟不再问格式族，
// 两处各问一遍的症状是一格被算成两处损失（见 biff_numfmt.go 的 numberText 那一条）。
// d 必须来自这份工作簿自己的衣服表：格式码住在全局区，换一个 d 就换一套折法。
func (b *biffBook) sheetModelOf(sh *biffSheet, idx, maxRows, maxCols int, d *biffStyler) *sheetModel {
	m := &sheetModel{
		name: sh.name, index: idx, visible: sh.visible,
		maxRows: maxRows, maxCols: maxCols,
		frozenRows: sh.frozenRows, frozenCols: sh.frozenCols, frozenAnchor: sh.frozenAnchor,
	}

	// 矩形：sh.maxCol 已经被 growToMerges 补到盖得住合并区，所以这里只 clamp 不另算。
	colCount := sh.maxCol + 1
	if colCount > maxCols {
		m.colCut = maxCols + 1
		colCount = maxCols
	}
	if colCount < 0 {
		colCount = 0
	}
	m.colCount = colCount

	// 合并区伸到哪些列：与 loadSheet 里那段同一个算法（整个区在闸外的直接丢，
	// 它的头都画不出，跨度自然不算）。
	mergePad := map[int]int{}
	for _, rg := range sh.merges {
		if rg.c2 > m.colCut && m.colCut > 0 {
			continue
		}
		for r := rg.r1; r <= rg.r2; r++ {
			if rg.c2 > mergePad[r] {
				mergePad[r] = minInt(rg.c2, maxCols)
			}
		}
	}

	// 列轨道：宽度走那条梯子，隐藏只看 COLINFO（没写 COLINFO 的列在 Excel 里就是可见的）。
	m.colWidthChars = make([]float64, colCount)
	m.colHidden = make([]bool, colCount)
	m.tracks = make([]int, 0, colCount)
	for i := 0; i < colCount; i++ {
		m.colWidthChars[i] = b.colWidthChars(sh, i)
		if ci, ok := sh.cols[i]; ok && ci.hidden {
			m.colHidden[i] = true
			m.hiddenCols++
			continue
		}
		m.tracks = append(m.tracks, i)
	}

	// 行轨道：0-based 的行下标一路走到 sh.maxRow，每行都占一道（与 .xlsx 那一侧一致——
	// 那边每一枚行号都会被迭代器走一步，没写 <row> 的也一样占一道）。
	rowLastCol := map[int]int{} // 这一行最右那格的 0-based 列下标
	for p := range sh.cells {
		if c, has := rowLastCol[p.row]; !has || p.col > c {
			rowLastCol[p.row] = p.col
		}
	}
	for rn := 0; rn <= sh.maxRow; rn++ {
		if ri, has := sh.rows[rn]; has && ri.hidden {
			m.hiddenRows++
			continue
		}
		if len(m.rows) >= maxRows {
			m.rowCut = rn + 1 // Excel 行号：第一道没画出来的行
			break
		}
		// 这一行最右那格在哪：没写过一格才落到下面那个「只被合并区占着地面」的分支。
		// 判据必须问「下标在不在表里」而不是取出来加一——取不到时零值是列 0，
		// 直接加一会把每一行空行都补成一道 A 列，页面上多出一列既没字也没衣服的格子。
		extent := 0
		if c, has := rowLastCol[rn]; has {
			extent = c + 1
		}
		if extent > colCount {
			extent = colCount
		}
		if extent == 0 {
			// 整行没格、只被合并区占着地面：与 .xlsx 那一侧同一种补法。
			// 那一份记的是 **Excel 行号**（合并区上下界本来就是 1-based），这里的路径上带着
			// 0-based 的行下标，所以取的时候加一——数错的症状是补出隔壁那一行的地面。
			extent = mergePad[rn+1]
		}
		row := gridRow{num: rn + 1, heightPt: b.rowHeightPt(sh, rn), cells: make([]gridCell, 0, extent)}
		for c := 0; c < extent; c++ {
			cell, has := sh.cells[biffPos{row: rn, col: c}]
			ref := biffCellName(c, rn)
			if ref == "" {
				continue // 坐标算不出来＝连锚点都没有，画了也没法定点改写（与 loadSheet 同一条）
			}
			g := gridCell{ref: ref, col: c + 1}
			if has {
				var drew bool // 这一格到底算不算「画出来的一格」（与 .xlsx 那一侧 cellsDrawn 同一条判据）
				g.xfID = cell.xf
				switch cell.kind {
				case cellNumber:
					// 档 B 只有一种折法（常规那一形），带格式码的那些格在这里记进账，
					// 出口那两句话由 warnUnpaintable 一次说清——页面上留下的仍是文件里那个数本身。
					g.text, drew = d.numberText(cell.xf, cell.num), true
				case cellBool:
					g.text, drew = boolText(cell.b), true
				case cellError:
					// 错误格的文字在读记录那一步就换好了（biffErrorText），这一层不再造第二串。
					g.text, drew = cell.text, true
				case cellText:
					g.text = cell.text
					drew = cell.text != ""
				}
				if drew {
					m.cellsDrawn++
				}
			}
			row.cells = append(row.cells, g)
		}
		m.rows = append(m.rows, row)
		m.rowNums = append(m.rowNums, rn+1)
	}

	applyMerges(m, sh.merges)
	return m
}

// biffSheetModel 一张表的读数：接进页面的模型（m）、它自己那份 BIFF 表（sh，渲染那一趟要拿它
// 换衣服号索引，见 biffStyler.useSheet），以及这一张读失败的原因（err 非空时 m 与 sh 都是 nil）。
//
// 为什么把「读失败」做成一张表一个值而不是一趟异常：单张表坏掉不该让整份预览空掉，
// 那与 .xlsx 那一路 Render 里的同一支完全同形（那张表的名字与原因进警告，其余表照画）。
type biffSheetModel struct {
	name string
	sh   *biffSheet
	m    *sheetModel
	err  error
}

// biffModels 读出这份工作簿里每一张能画的工作表，逐张接成页面模型（下标就是页面上那张表的序号）。
//
// 产品与判据走的就是这一个函数：接线那一趟（sheetproc.go 的 renderBiff）拿到的模型，
// 与 biff_model_test.go 里钉的那些是同一批对象，没有「测的是一条路、跑的是另一条」的余地。
// d 带进来是因为数值格的显示文字要按这份工作簿自己的衣服表折（见 sheetModelOf 那一条）。
func (b *biffBook) biffModels(d *biffStyler, maxRows, maxCols int) ([]biffSheetModel, error) {
	refs := b.worksheets()
	if len(refs) == 0 {
		// 登记在簿的全是图表页或宏表：它们没有格子网可画，而页面那一侧连一张表都摆不出来。
		return nil, fmt.Errorf("这份工作簿里没有可画的工作表（%d 张登记的都是图表页或宏表）", len(b.sheets))
	}
	out := make([]biffSheetModel, 0, len(refs))
	for i, ref := range refs {
		sh, err := b.readSheet(ref)
		if err != nil {
			out = append(out, biffSheetModel{name: ref.name, err: err})
			continue
		}
		out = append(out, biffSheetModel{name: ref.name, sh: sh, m: b.sheetModelOf(sh, i, maxRows, maxCols, d)})
	}
	return out, nil
}
