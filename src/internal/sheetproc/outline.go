package sheetproc

// 行分组（Excel 的「分级显示」）的区间算法。
//
// 源对照：参考项目 roe-desktop/crates/slint-shell/src/calc_outline.rs 里的
// scan_group_rows（那一份是同包内唯一自己算的那类：文件开头 :4 写明
// 「全部是纯函数/纯数据结构，不依赖 session 与 AppWindow」，零 use、零 FFI，
// 所以能单独编译成裁判逐格比对——见 testdata/outline_golden.txt 那条生成命令）。
// 参考的内核（roe/*）在盘外，盘上只有这一份算法与它的调用处 main.rs:1893-1952，
// 本文件照的就是那一份，不另发明规则。

// scanGroupRows 找出汇总行 sumRow 统领的明细区间 [start, end]（0-based 闭区间）。
//
// 语义照参考那份的注释（源: calc_outline.rs:9-19）：取 sumRow 自己的层级 L，
// 沿明细所在方向逐行扫，level > L 的行都属于这一组（含更深层明细与中间层子汇总），
// 遇到第一个 level <= L 的行就停。方向由 summaryBelow 决定：
// true＝汇总行在明细下方（向上扫，Excel 缺省）；false＝汇总行在明细上方（向下扫，最多到 maxRow）。
// 回 ok=false 表示这一行没有可折叠的明细（空分组、已在表顶/表底）。
//
// getLevel 由调用方给（本包用文件里读到的行层级；测试里换成一张表），
// 越界的行为与参考一致：参考的 main.rs:1939 那个闭包拿不到就回 0，本包同样把越界当 0。
func scanGroupRows(getLevel func(row int) int, sumRow int, summaryBelow bool, maxRow int) (start, end int, ok bool) {
	base := getLevel(sumRow)
	if summaryBelow {
		if sumRow == 0 {
			return 0, 0, false // 表顶没有上一行：这一行统领不了任何明细
		}
		endRow := sumRow - 1
		if getLevel(endRow) <= base {
			return 0, 0, false
		}
		r := endRow
		for {
			if r == 0 || getLevel(r-1) <= base {
				return r, endRow, true
			}
			r--
		}
	}
	startRow := sumRow + 1
	if startRow > maxRow || getLevel(startRow) <= base {
		return 0, 0, false
	}
	r := startRow
	for r < maxRow && getLevel(r+1) > base {
		r++
	}
	return startRow, r, true
}

// groupTrigger 问「汇总行 row（0-based）该不该画一枚钮」。
//
// 判据的上半支照参考的命中检测（源: main.rs:1905 那句 match (cur_level, next_level) 的
// (Some(cur), Some(next)) if cur < next）：本行层级严格小于下一行＝明细就在下面。
// 那是**汇总行在明细上方**（summaryBelow=false）的形状，也是参考那边唯一走得到的形状
// （它把方向写死成 false，源: main.rs:1949-1952 的 TODO）。
// 我们按文件里的 summaryBelow 走，所以补上对称的下半支：汇总行在明细下方时，
// 深度是在**上一行**那一边更深的——从上一行落进汇总行的那一刻就是这一组的开头。
// 两支都用「严格小于」而不是「不等于」：层级往上跳才意味着进入一组更深的明细，
// 而层级往下（从二级汇总回到一级汇总）那一行自己已归上一组管，再给它一枚钮就会重复折叠。
// row==0 时下半支直接否：表顶上面没有明细。
func groupTrigger(getLevel func(row int) int, row int, summaryBelow bool) bool {
	if summaryBelow {
		return row > 0 && getLevel(row) < getLevel(row-1)
	}
	return getLevel(row) < getLevel(row+1)
}

// setLevel 记下第 row 行（1-based 的 Excel 行号）在文件里写的 outlineLevel。
// 切片按下标＝行号-1 存，遇到稀疏行号时按需增长（越靠后的行先出现也不乱）。
func (m *sheetModel) setLevel(row, lvl int) {
	if row <= 0 {
		return
	}
	i := row - 1
	if i >= len(m.rowLevels) {
		grown := make([]int, i+1)
		copy(grown, m.rowLevels)
		m.rowLevels = grown
	}
	m.rowLevels[i] = lvl
}

// level 问第 row 行（1-based）的层级；没读过那一行回 0。
// 这一条「越界回 0」不是随手兜底：参考的 get_level 闭包拿不到数时同样回 0（源: main.rs:1941-1943
// 的 unwrap_or(0)），两边同口径才不会把「表外」读成「层级很深」。
func (m *sheetModel) level(row int) int {
	if row <= 0 || row > len(m.rowLevels) {
		return 0
	}
	return m.rowLevels[row-1]
}

// level0 是给 scanGroupRows 与 groupTrigger 的那把尺子：它们按参考的 0-based 行号问层级。
func (m *sheetModel) level0() func(int) int {
	return func(r int) int { return m.level(r + 1) }
}

// collapseGroup 一枚该画的折叠钮：汇总行的 Excel 行号（1-based）与它统领的明细区间（1-based 闭区间）。
type collapseGroup struct {
	SumRow int
	Start  int
	End    int
	// CollapsedInFile＝这一组的明细在文件里就整组藏着（那些行带 hidden="1"，预览按既有口径不画）。
	// 这一枚事实必须递给前端：钮要是能让用户点出「展开」的样子却什么也不多出，就是假旋钮。
	CollapsedInFile bool
}

// collapsePlan 数出这张表里所有该画折叠钮的行，按行号升序。
//
// 两半分开看：哪一行是汇总行由 groupTrigger 判（方向吃文件里的 summaryBelow，
// 其中汇总在上那一支逐字照参考 main.rs:1905），区间由 scanGroupRows 现算
// （源: calc_outline.rs:22-55，本文件逐行照搬并由 841 格差分钉住）。上界用扫到的最后一个行号，
// 与参考那边取 used range 同一个用途（源: main.rs:1934-1937 那句注释）。
func (m *sheetModel) collapsePlan() []collapseGroup {
	if m.outlineRows == 0 {
		return nil // 整张表没写过层级：一枚钮都不该有，也别去扫
	}
	maxRow0 := m.lastRowNum - 1
	if maxRow0 < 0 {
		return nil
	}
	get := m.level0()
	var out []collapseGroup
	for rn := 1; rn <= m.lastRowNum; rn++ {
		if !groupTrigger(get, rn-1, m.summaryBelow) {
			continue
		}
		s0, e0, ok := scanGroupRows(get, rn-1, m.summaryBelow, maxRow0)
		if !ok {
			continue
		}
		g := collapseGroup{SumRow: rn, Start: s0 + 1, End: e0 + 1}
		if len(m.hiddenRowNums) > 0 {
			g.CollapsedInFile = true
			for r := g.Start; r <= g.End; r++ {
				if !m.hiddenRowNums[r] {
					g.CollapsedInFile = false
					break
				}
			}
		}
		out = append(out, g)
	}
	return out
}
