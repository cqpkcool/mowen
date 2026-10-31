// 一张表的子流：格子、几何（列宽/行高/合并/冻结）与这张表自己的窗口选项。
//
// 值与形状一趟读完：BIFF 把它们混在同一条记录流里，分两趟就是多一次「第二趟读到一半断了」的风险。
package sheetproc

import (
	"fmt"
)

// biffCellKind 这一格里是什么。缺省值 0 是空格：稀疏存储里「没有记录」与「有记录但没写字」
// 要能分开（后者穿着衣服，页面上得有自己的底色与边框）。
type biffCellKind byte

const (
	cellBlank  biffCellKind = iota // 只有衣服，没有字
	cellText                       // 文字（含公式算出来的文字）
	cellNumber                     // 数（含公式算出来的数；显示形状由数字格式那一层决定）
	cellBool                       // 布尔
	cellError                      // 错误格，text 里放的是 #DIV/0! 那种文字
)

// biffCell 一格：坐标（0-based，BIFF 自己的记法）、衣服号与值。
type biffCell struct {
	row, col int
	xf       int
	kind     biffCellKind
	text     string
	num      float64
	b        bool
}

// biffRowInfo ROW 记录里画得着的那三件。
type biffRowInfo struct {
	heightPt  float64 // 缇 / 20；hasHeight 为假时是这张表的缺省行高
	hasHeight bool
	hidden    bool
	xf        int // 行级衣服：这一行里没自己穿衣服的格用它
	xfSet     bool
}

// biffColInfo COLINFO 记录里画得着的那三件。
type biffColInfo struct {
	widthChars float64 // 256 分之一字符 → 字符数，与 xlsx 那把尺子同一个单位
	hidden     bool
	xf         int // 列级衣服
}

// biffSheet 一张表的读数。它只到「记录里写了什么」为止，页面轨道与闸都在 sheetModel 那一侧长出来。
type biffSheet struct {
	name    string
	visible bool

	cells  map[biffPos]biffCell
	rows   map[int]biffRowInfo
	cols   map[int]biffColInfo
	merges []mergeBounds

	maxRow, maxCol int // 记录里见过的最大 0-based 下标（DIMENSION 不可信，见 readSheet 那条）

	frozen       bool // WINDOW2 的冻结位：PANE 记录到底说的是窗格还是普通分栏
	frozenRows   int  // PANE 的 YM 之上的行档数（只在 frozen 为真时算）
	frozenCols   int  // PANE 的 XM 之左的列档数
	frozenAnchor string
	gridLines    bool // 画不画网格线；没写 WINDOW2 时为真（缺省见 readSheet）

	// dims 这张表自己写的那三条缺省尺寸。COLINFO/ROW 没给尺寸的那些行列由它兜住，
	// 表子流没写时再退到工作簿那一份（见 biffDims 与 sheetModel 里那条梯子）。
	dims biffDims

	notes []string // 这一张表上「读到了但画不出来」的说明，由渲染层并进警告
}

// biffPos 格子的稀疏键。用结构体而不是 row<<16|col，是因为超过 65535 行的畸形文件
// 会把列号挤进同一个键里，两张不同的格合成一张。
type biffPos struct{ row, col int }

// readSheet 读一张表的子流。
//
// 矩形（maxRow/maxCol）只由真读到的记录撑：DIMENSION 不参与（它是不重算的历史矩形，
// 见下面那条 case），合并区是个例外，理由写在 growToMerges 那一条里。
func (b *biffBook) readSheet(ref biffSheetRef) (*biffSheet, error) {
	sh := &biffSheet{
		name:    ref.name,
		visible: ref.visible,
		cells:   map[biffPos]biffCell{},
		rows:    map[int]biffRowInfo{},
		cols:    map[int]biffColInfo{},
		// −1＝一张格子都没读到。留 0 的话，空表会被读成「有一行一列」，
		// 页面上就多出一道既没字也没衣服的轨道。
		maxRow: -1,
		maxCol: -1,
		// 没写 WINDOW2 的表按「网格线开着」：那正是 Excel 新建一张表的样子，
		// 写入器只在用户关掉网格线时才落下那条记录（源: xlrd/sheet.py:26 show_grid_lines 缺省 1）。
		// 留成关着的代价是页面上凭空少一片格线——比多画一片更难被发现。
		gridLines: true,
	}
	r := &biffReader{buf: b.stream}
	r.seek(ref.pos)
	rec, err := r.next()
	if err != nil {
		return nil, fmt.Errorf("工作表 %s 的子流读不到开头：%v", ref.name, err)
	}
	if rec.op != opBOF || le16(rec.body, 2) != bofTypeWorksheet {
		return nil, fmt.Errorf("工作表 %s 的偏移 0x%X 上不是一张工作表（BOF.dt=0x%04X）", ref.name, ref.pos, le16(rec.body, 2))
	}
	for {
		rec, err = r.next()
		if err != nil {
			if err == errBiffEOF {
				break
			}
			return nil, fmt.Errorf("工作表 %s 读到一半断了：%v", ref.name, err)
		}
		switch rec.op {
		case opEOF:
			sh.growToMerges()
			return sh, nil
		case opDimension:
			// DIMENSION 不参与矩形：它给的是「曾经用过的矩形」，写入器不重算、删过的格也算在内。
			// 被移植的那份实现（xlrd/sheet.py:621-631）也只在自己数出的矩形与它不一致时打一行日志。
			// 拿它撑轨道的代价是页面上多出一道既没字也没衣服的空轨。
		case opRow:
			sh.readRow(rec.body)
		case opColInfo:
			sh.readColInfo(rec.body)
		case opMergedCells:
			sh.merges = append(sh.merges, mergedCells(rec.body)...)
		case opWindow2:
			if len(rec.body) >= 2 {
				opt := le16(rec.body, 0)
				sh.gridLines = opt&0x02 != 0
				sh.frozen = opt&0x08 != 0 // 位 3 决定后面那条 PANE 说的是冻结窗格还是普通分栏
			}
		case opPane:
			if sh.frozen && len(rec.body) >= 8 {
				sh.frozenCols = int(le16(rec.body, 0))
				sh.frozenRows = int(le16(rec.body, 2))
				sh.frozenAnchor = biffCellName(int(le16(rec.body, 6)), int(le16(rec.body, 4)))
			}
		case opDefColWidth, opDefRowHeight, opStandardWidth:
			// 真机 Excel 把这三条写在表位子流里（取证见 biffDims），所以这里也要收一份；
			// 它比全局区那一条更贴近这张表——一张工作簿里每张表的列宽可以各不相同。
			sh.dims.read(rec.op, rec.body)
		case opNumber:
			if len(rec.body) < 14 {
				continue
			}
			sh.putCell(biffCell{row: int(le16(rec.body, 0)), col: int(le16(rec.body, 2)), xf: int(le16(rec.body, 4)),
				kind: cellNumber, num: f8(rec.body, 6)})
		case opRK:
			if len(rec.body) < 10 {
				continue
			}
			sh.putCell(biffCell{row: int(le16(rec.body, 0)), col: int(le16(rec.body, 2)), xf: int(le16(rec.body, 4)),
				kind: cellNumber, num: decodeRK(rec.body[6:10])})
		case opMulRK:
			sh.readMulRK(rec.body)
		case opLabelSST:
			if len(rec.body) < 10 {
				continue
			}
			isst := int(int32(le32(rec.body, 6)))
			txt, ok := b.stringAt(isst)
			cell := biffCell{row: int(le16(rec.body, 0)), col: int(le16(rec.body, 2)), xf: int(le16(rec.body, 4)), kind: cellText}
			if !ok {
				// 下标指到表外：这一格照画，文字留空并记一条话——静默跳过会让用户以为文件里那格本来就是空的。
				cell.text = ""
				sh.notes = append(sh.notes, fmt.Sprintf("有格子指着共享字符串表外头（第 %d 条），那几格画成空", isst))
			} else {
				cell.text = txt
			}
			sh.putCell(cell)
		case opLabel:
			if len(rec.body) < 6 {
				continue
			}
			segs := newSegments(rec.body[6:], nil)
			txt, terr := segs.readXLUnicodeString(2)
			if terr != nil {
				sh.notes = append(sh.notes, fmt.Sprintf("有 inline 文字读不出来（%v），那一格画成空", terr))
				txt = ""
			}
			sh.putCell(biffCell{row: int(le16(rec.body, 0)), col: int(le16(rec.body, 2)), xf: int(le16(rec.body, 4)),
				kind: cellText, text: txt})
		case opBlank:
			if len(rec.body) < 6 {
				continue
			}
			sh.putCell(biffCell{row: int(le16(rec.body, 0)), col: int(le16(rec.body, 2)), xf: int(le16(rec.body, 4)), kind: cellBlank})
		case opMulBlank:
			sh.readMulBlank(rec.body)
		case opBoolErr:
			if len(rec.body) < 8 {
				continue
			}
			cell := biffCell{row: int(le16(rec.body, 0)), col: int(le16(rec.body, 2)), xf: int(le16(rec.body, 4))}
			if rec.body[7]&1 != 0 {
				cell.kind, cell.text = cellError, biffErrorText(rec.body[6])
			} else {
				cell.kind, cell.b = cellBool, rec.body[6] != 0
			}
			sh.putCell(cell)
		case opFormula:
			if cell, ok := b.readFormula(r, rec.body); ok {
				sh.putCell(cell)
			} else {
				// 缓存结果读不出来的公式格：不画成「写过」，但要留话——用户看见空的一格而文件里
				// 明明有条 FORMULA，与页面少一列同样是错，只是后者更难查。
				sh.notes = append(sh.notes, "有公式格没带上可用的缓存结果，那一格画成空")
			}
		}
	}
	sh.growToMerges()
	return sh, nil
}

// growToMerges 把矩形补到盖得住所有合并区。
//
// 合并区常常比最后一格更靠右/下（合并出来的标题底下只有左上那一格有字）：不补的话
// 页面上那道跨列的格子会掉在轨道外，xlrd 的 tidy_dimensions（sheet.py:593-618）也是这么补的。
// mergeBounds 与 xlsx 那一侧一样是 1-based **闭**区间，所以合并区最后一格的 0-based 下标是它减一。
func (sh *biffSheet) growToMerges() {
	for _, m := range sh.merges {
		if m.r2-1 > sh.maxRow {
			sh.maxRow = m.r2 - 1
		}
		if m.c2-1 > sh.maxCol {
			sh.maxCol = m.c2 - 1
		}
	}
}

// putCell 落一格并把矩形撑大。同一坐标后写的算：Excel 改写一格时是先删后写，
// 而畸形文件里两条同坐标记录同时存在的可能性只有「后面那条是新数据」这一种解释。
func (sh *biffSheet) putCell(c biffCell) {
	sh.cells[biffPos{row: c.row, col: c.col}] = c
	if c.row > sh.maxRow {
		sh.maxRow = c.row
	}
	if c.col > sh.maxCol {
		sh.maxCol = c.col
	}
}

// readRow ROW 记录：行高（缇）、隐藏、行级衣服。
//
// 位段与偏移照 xlrd/sheet.py:881 那条 unpack `<H4xH4xi`：rw 在 0，hgt（位 15＝fGhost）在 6，
// 那一位段的整包在 12——不是 10。取错一个字节的症状是「隐藏行」读到隔壁那位上，
// 页面上少画或多画整行，而文件里根本没写那些标记。
//
// xf_index 那一支的极性以 xlrd 为准（sheet.py:905-922：has_default_xf_index 为 0 时把 xf 记成 −1）。
// MS-XLS 那份位段的字段名与它相反，而这一族承诺的是「与 xlrd 喂同一把尺子」：
// 真机文件的行级衣服由 biffStyles 那一侧再校，值层不靠它。
func (sh *biffSheet) readRow(body []byte) {
	if len(body) < 16 {
		return
	}
	row := int(le16(body, 0))
	bits1 := int(le16(body, 6))
	bits2 := int(le32(body, 12))
	info := biffRowInfo{
		heightPt:  float64(bits1&0x7FFF) / 20, // 缇 → 磅，Excel 自己也是这么给的
		hasHeight: bits1&0x8000 == 0,          // 位 15＝1 时这个高度不算数，用缺省
		hidden:    bits2&0x20 != 0,
	}
	if bits2&0x80 == 0 { // has_default_xf_index＝0：这一行没自己穿衣服
		info.xf, info.xfSet = -1, false
	} else {
		info.xf, info.xfSet = int((bits2>>16)&0xFFF), true
	}
	sh.rows[row] = info
}

// readColInfo COLINFO：一段列共用一件尺寸与衣服（源: xlrd/sheet.py:1008-1041）。
//
// 宽度单位是 256 分之一字符，落进这一层的「字符数」正好是 xlsx 那把尺子——
// 不需要第二次换算，页面上那一列于是与 Excel 里同一枚字体量出来的宽度对得上。
func (sh *biffSheet) readColInfo(body []byte) {
	if len(body) < 10 {
		return
	}
	first, last := int(le16(body, 0)), int(le16(body, 2))
	info := biffColInfo{
		widthChars: float64(le16(body, 4)) / 256,
		hidden:     le16(body, 8)&0x01 != 0,
		xf:         int(le16(body, 6)),
	}
	if first > last || last > 255 {
		last = minInt(last, 255) // Excel 自己会写到 256 那一列（源: xlrd 同处的注释），越界那半截丢掉
	}
	if first > last {
		return
	}
	for c := first; c <= last; c++ {
		sh.cols[c] = info
	}
}

// readMulRK 一段列上连续的数（源: xlrd/sheet.py:868-875）。
//
// 记录形状是「行号 + 首列 + 一串 (衣服, 数) + 末列」，末列在最后两字节，所以每一项六字节。
func (sh *biffSheet) readMulRK(body []byte) {
	if len(body) < 8 {
		return
	}
	row := int(le16(body, 0))
	first, last := int(le16(body, 2)), int(le16(body, len(body)-2))
	pos := 4
	for c := first; c <= last; c++ {
		if pos+6 > len(body) {
			return // 尾部截断：已落的那几格照旧，剩下的按没写过处理
		}
		sh.putCell(biffCell{row: row, col: c, xf: int(le16(body, pos)),
			kind: cellNumber, num: decodeRK(body[pos+2 : pos+6])})
		pos += 6
	}
}

// readMulBlank 一段列上连续的空格（源: xlrd/sheet.py:1072-1083）。
func (sh *biffSheet) readMulBlank(body []byte) {
	if len(body) < 6 {
		return
	}
	row := int(le16(body, 0))
	first, last := int(le16(body, 2)), int(le16(body, len(body)-2))
	pos := 4
	for c := first; c <= last; c++ {
		if pos+2 > len(body) {
			return
		}
		sh.putCell(biffCell{row: row, col: c, xf: int(le16(body, pos)), kind: cellBlank})
		pos += 2
	}
}

// readFormula 公式格：只取缓存结果，不重算（源: xlrd/sheet.py:929-995）。
//
// 缓存那 8 字节的第 7、8 字节全为 FF 时，前 1 字节说明结果是哪一类：
// 0＝文字（在后面的 STRING 记录里，中间可能夹着 SHRFMLA/ARRAY），1＝布尔，2＝错误，3＝空文字。
// 其余情况那 8 字节直接就是一个 double。
// 这一族绝不算公式：算一遍要再造一个表达式引擎，而预览看到的是上一次 Excel 保存时的值，
// 与 Excel 里显示的那个数是同一个来源。
func (b *biffBook) readFormula(r *biffReader, body []byte) (biffCell, bool) {
	if len(body) < 20 {
		return biffCell{}, false
	}
	cell := biffCell{row: int(le16(body, 0)), col: int(le16(body, 2)), xf: int(le16(body, 4))}
	res := body[6:14]
	if le16(res, 6) != 0xFFFF {
		cell.kind, cell.num = cellNumber, f8(res, 0)
		return cell, true
	}
	switch res[0] {
	case 1:
		cell.kind, cell.b = cellBool, res[2] != 0
		return cell, true
	case 2:
		cell.kind, cell.text = cellError, biffErrorText(res[2])
		return cell, true
	case 3:
		cell.kind = cellText // 空文字：不是「没写过」，页面上它仍穿着这件衣服
		return cell, true
	case 0:
		// 往后找那条 STRING：中间允许夹 SHRFMLA / ARRAY / TABLEOP 这几条「公式的续」。
		// 找不着时要把读位置退回去：被移植的那份实现在这儿直接抛错（整份文件开不开），
		// 而本层的口径是「能画多少画多少」——那条记录不属于这一格，把它吞掉就等于页面上少一格。
		at := r.pos
		for {
			rec, err := r.next()
			if err != nil {
				r.seek(at)
				return cell, false
			}
			switch rec.op {
			case opStringR:
				segs := newSegments(rec.body, r.continueBodies())
				// 这条记录就是 cch(2)+标志(1)+字符，没有规范里说的 rw/col/xf 那六个字节前缀：
				// 真机 Excel 与 xlrd（sheet.py:1510 从 offset=lenlen 起读）在这一条上彼此吻合，
				// 取证见 scratch/xlsoracle/probe_string_excel.py（它同时证了 FORMULA 自己是有前缀的）。
				txt, terr := segs.readXLUnicodeString(2)
				if terr != nil {
					return cell, false
				}
				cell.kind, cell.text = cellText, txt
				return cell, true
			case opShrfmla, opArray, opTableOp:
				continue
			default:
				r.seek(at)
				return cell, false // 没有 STRING 结果：这一格按「读过但算不出文字」处理
			}
		}
	}
	return cell, false
}

// mergedCells MERGEDCELLS：一条计数 + 每条 8 字节的矩形（源: xlrd/sheet.py:1260 unpack_cell_range_address_list）。
//
// 落成 1-based 的 mergeBounds（与 xlsx 那一侧同一个结构），因为跨度要到画的时候按轨道数，
// 两个读者必须给同一种坐标，否则合并区在两种文件里的画法会差一格。
//
// 文件里那四个数是 0-based 的**闭**区间：真机 Excel 把 B4:C6 合并后写出的体是 `03 00 05 00 01 00 02 00`
// （行 3..5、列 1..2，取证见 scratch/xlsoracle/probe_merges_excel.py）。xlrd 为了对外给排他上界，
// 读的时候各自加了一（它报 (3,6,1,3)）；本层四个数一律加一换成 1-based，闭不闭的口径跟着 xlsx 那一侧走。
func mergedCells(body []byte) []mergeBounds {
	if len(body) < 2 {
		return nil
	}
	n := int(le16(body, 0))
	out := make([]mergeBounds, 0, n)
	pos := 2
	for i := 0; i < n; i++ {
		if pos+8 > len(body) {
			break
		}
		r1, r2 := int(le16(body, pos)), int(le16(body, pos+2))
		c1, c2 := int(le16(body, pos+4)), int(le16(body, pos+6))
		out = append(out, mergeBounds{c1: c1 + 1, r1: r1 + 1, c2: c2 + 1, r2: r2 + 1})
		pos += 8
	}
	return out
}

// biffCellName 0-based 行列 → A1 记法。复用 excelize 那一个函数而不是自己拼字母：
// 改写锚点吃的就是它，两处各数一遍迟早分叉（见 model.go 里同名的那三条薄封装）。
func biffCellName(col, row int) string {
	name, err := excelizeCellName(col+1, row+1)
	if err != nil {
		return ""
	}
	return name
}
