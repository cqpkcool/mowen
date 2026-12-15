// 读侧：把一份 OOXML Excel 逐格读成 xv-* 网格 HTML。
//
// 借的是 excelize 的读侧 API（GetCellValue / GetStyle / GetMergeCells / 行列可见性），
// 产出的是本包自己那套 DOM；sheetproc/html.go 那份 ws-* 的版式纸面一概不复用。
// 不自己解 worksheet XML 的理由是对照项目那本一样的：样式号→衣服的解码只有 GetStyle 一个出口，
// 自己重写 cellXfs 就得连 theme/indexed 颜色一起重做一遍，少一把尺子的价值更大。
package xlsxview

import (
	"fmt"
	"html"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/xuri/excelize/v2"
)

// 一次画全的闸。与 docTarget 那道 8MB 体积闸是两件事：那道挡读不读整包，
// 这两道挡「一次同步响应里塞得下多少格」。撞了在 Warnings 里点名第几行/第几列起没画。
const (
	MaxRows = 300
	MaxCols = 40
)

// OOXML 五形：与旧版式读者那张 Family 清单是同一套包内部件，但清单在本包自己这里，
// 不通过调用那个包来问「这文件归不归我」——新预览的路由不依赖旧预览的读者表。
var ooxmlExts = map[string]bool{
	"xlsx": true, "xlsm": true, "xlt": true, "xltm": true, "xlam": true,
}

// Owns 这一份文件归不归本包画（六形：OOXML 五形 + 旧版二进制 .xls）。
func Owns(path string) bool {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
	return ooxmlExts[ext] || ext == "xls"
}

// Read 是这一格的唯一入口。按扩展名分岔：OOXML 五形走本包的 readOOXML，
// 旧版 .xls 走 legacy.go 借 BIFF8 读者转画；其余扩展名直接拒绝。
func Read(abs string) (*Result, error) {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(abs), "."))
	if ext == "xls" {
		return readLegacy(abs)
	}
	if !ooxmlExts[ext] {
		return nil, fmt.Errorf("xlsxview 只画 Excel（收到 .%s，认得的是 .xlsx/.xlsm/.xlt/.xltm/.xlam/.xls）", ext)
	}
	return readOOXML(abs)
}

// 只认正好六位或八位（ARGB）的十六进制色，别的一律不落进 style 属性。
// 文件是外部输入，色号那一串会被拼进 CSS；白名单比「trim 一下加个 #」安全。
var reHexColor = regexp.MustCompile(`^#?([0-9A-Fa-f]{8}|[0-9A-Fa-f]{6})$`)

func cssColor(s string) string {
	m := reHexColor.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return ""
	}
	h := m[1]
	if len(h) == 8 {
		h = h[2:] // 去掉 ARGB 的 alpha：CSS 的 #RRGGBB 不吃前两位
	}
	return "#" + h
}

// style 攒一串 inline 声明。与 sheetproc/css.go 同形状、各留一份是有意的：
// 那边是包私有的解码器，抽成公共包会让「预览的 CSS 拼装」多出一个跨格式的共同依赖。
type style struct{ parts []string }

func (s *style) add(prop, val string) {
	if val != "" {
		s.parts = append(s.parts, prop+":"+val)
	}
}
func (s *style) String() string { return strings.Join(s.parts, ";") }

// cellStyle 把 excelize 的 Style 解成一串 inline CSS。
// NumFmt 不在这一层处理：GetCellValue 已经把格式化后的值递出来了（日期、百分比、货币都是它算的），
// 这里再按 numFmtId 排一遍就是第二把尺子。
func cellStyle(st *excelize.Style) string {
	if st == nil {
		return ""
	}
	var s style
	if f := st.Font; f != nil {
		if f.Bold {
			s.add("font-weight", "bold")
		}
		if f.Italic {
			s.add("font-style", "italic")
		}
		if f.Underline != "" && f.Underline != "none" {
			s.add("text-decoration", "underline")
		}
		if f.Strike {
			s.add("text-decoration", "line-through")
		}
		if f.Size > 0 {
			s.add("font-size", fmt.Sprintf("%.2fpt", f.Size))
		}
		if c := cssColor(f.Color); c != "" {
			s.add("color", c)
		}
	}
	if st.Fill.Type == "pattern" && st.Fill.Pattern == 1 && len(st.Fill.Color) > 0 {
		if c := cssColor(st.Fill.Color[0]); c != "" {
			s.add("background-color", c)
		}
	}
	if a := st.Alignment; a != nil {
		switch strings.ToLower(a.Horizontal) {
		case "left":
			s.add("text-align", "left")
		case "center", "centercontinuous":
			s.add("text-align", "center")
		case "right":
			s.add("text-align", "right")
		case "justify", "distributed":
			s.add("text-align", "justify")
		}
		switch strings.ToLower(a.Vertical) {
		case "top":
			s.add("vertical-align", "top")
		case "center":
			s.add("vertical-align", "middle")
		case "bottom":
			s.add("vertical-align", "bottom")
		}
		if a.WrapText {
			s.add("white-space", "normal")
		}
	}
	for _, bd := range st.Border {
		if bd.Style <= 0 {
			continue
		}
		side := strings.ToLower(bd.Type)
		if side != "left" && side != "right" && side != "top" && side != "bottom" {
			continue
		}
		c := cssColor(bd.Color)
		if c == "" {
			c = "#d0d0d0"
		}
		width := "1px"
		if bd.Style >= 2 {
			width = "2px"
		}
		s.add("border-"+side, width+" solid "+c)
	}
	return s.String()
}

// colName 由 excelize 现算（AA/AB 那一族自己写容易错一位）。
func colName(n int) string {
	s, _ := excelize.CoordinatesToCellName(n, 1)
	return strings.TrimRight(s, "0123456789")
}

type mergeSpan struct{ endCol, endRow int }
type mergeKey struct{ row, col int }

// readOOXML 一本工作簿一次画全：每张表一节 xv-sheet，节里一张 table。
func readOOXML(abs string) (*Result, error) {
	f, err := excelize.OpenFile(abs)
	if err != nil {
		return nil, fmt.Errorf("打开 Excel 失败（不是有效的 .xlsx/.xlsm/.xlt/.xltm/.xlam 包）：%w", err)
	}
	defer f.Close()

	out := &Result{}
	names := f.GetSheetList()
	if len(names) == 0 {
		out.Warn("这份工作簿里没有工作表")
	}
	var b strings.Builder
	b.WriteString(`<div class="xv-book">`)
	for idx, name := range names {
		renderSheet(f, name, idx, out, &b)
	}
	b.WriteString(`</div>`)
	out.HTML = b.String()
	return out, nil
}

// renderSheet 一张表：先定画得到的行/列轨道，再逐格写 td。
func renderSheet(f *excelize.File, name string, idx int, out *Result, b *strings.Builder) {
	brief := SheetBrief{Name: name}
	vis, verr := f.GetSheetVisible(name)
	brief.Hidden = verr == nil && !vis
	if p, perr := f.GetPanes(name); perr == nil && p.Freeze && (p.XSplit > 0 || p.YSplit > 0) {
		brief.Frozen = true
		brief.FrozenAnchor = p.TopLeftCell
	}

	// GetSheetDimension 在 excelize 写出的文件里常只报 A1（SetCellValue 不回写 dimension），
	// 拿它当上界会把整张表裁成一格。真正的已用区只能现取一趟 GetRows：它按行给出
	// 格式化后的值，末尾的空列已被裁掉，所以逐行数出最长的一行就是最后一列。
	rowsVals, rerr := f.GetRows(name)
	if rerr != nil {
		rowsVals = nil
	}
	lastRow, lastCol := len(rowsVals), 0
	for _, rv := range rowsVals {
		if len(rv) > lastCol {
			lastCol = len(rv)
		}
	}
	// 合并区可能伸到全空的行/列之外（起点有字、右下角没有），也把它算进上界。
	if merges, merr := f.GetMergeCells(name, true); merr == nil {
		for _, m := range merges {
			if c, r, e := excelize.CellNameToCoordinates(m.GetEndAxis()); e == nil {
				if c > lastCol {
					lastCol = c
				}
				if r > lastRow {
					lastRow = r
				}
			}
		}
	}
	if lastRow < 1 {
		lastRow = 1
	}
	if lastCol < 1 {
		lastCol = 1
	}
	maxRow, maxCol := lastRow, lastCol
	if maxRow > MaxRows {
		maxRow = MaxRows
		brief.Truncated, brief.TruncRow = true, maxRow+1
		out.Warn("工作表 %s 的行超过一次画全的闸（%d 行）：自第 %d 行起没画；要看全部就在 Excel 里把表拆小。", name, MaxRows, maxRow+1)
	}
	if maxCol > MaxCols {
		maxCol = MaxCols
		brief.Truncated, brief.TruncCol = true, maxCol+1
		out.Warn("工作表 %s 的列超过闸（%d 列）：自 %s 列起没画。", name, MaxCols, colName(maxCol+1))
	}

	// 轨道：隐藏的行与列不占地面，但行号照旧按 Excel 的行号写，看得出少了哪几行。
	cols := make([]int, 0, maxCol)
	colWidth := map[int]float64{}
	hiddenCols := 0
	for c := 1; c <= maxCol; c++ {
		cn := colName(c)
		if ok, e := f.GetColVisible(name, cn); e == nil && !ok {
			hiddenCols++
			continue
		}
		cols = append(cols, c)
		w, e := f.GetColWidth(name, cn)
		if e != nil || w <= 0 {
			w = 9.140625 // excelize 的缺省列宽（字符数）
		}
		colWidth[c] = w
	}
	rows := make([]int, 0, maxRow)
	rowHeight := map[int]float64{}
	hiddenRows := 0
	for r := 1; r <= maxRow; r++ {
		if ok, e := f.GetRowVisible(name, r); e == nil && !ok {
			hiddenRows++
			continue
		}
		rows = append(rows, r)
		h, e := f.GetRowHeight(name, r)
		if e != nil || h <= 0 {
			h = 15 // 缺省行高（磅）
		}
		rowHeight[r] = h
	}
	if hiddenRows > 0 {
		out.Warn("工作表 %s 有 %d 行在文件里被隐藏，预览按 Excel 的样子跳过（行号照旧点名）。", name, hiddenRows)
	}
	if hiddenCols > 0 {
		out.Warn("工作表 %s 有 %d 列在文件里被隐藏，预览同样跳过。", name, hiddenCols)
	}
	if brief.Frozen {
		out.Warn("工作表 %s 在 %s 冻结窗格；这一格把行列坐标槽做成固定表头，滚动时始终可见。", name, brief.FrozenAnchor)
	}
	brief.Rows, brief.Cols = len(rows), len(cols)
	out.Sheets = append(out.Sheets, brief)

	// 合并区：起点记跨度，被接管的格整枚不画（Excel 里它没有自己的边框）。
	span := map[mergeKey]mergeSpan{}
	covered := map[mergeKey]bool{}
	if merges, merr := f.GetMergeCells(name, true); merr == nil {
		for _, m := range merges {
			sc, sr, e1 := excelize.CellNameToCoordinates(m.GetStartAxis())
			ec, er, e2 := excelize.CellNameToCoordinates(m.GetEndAxis())
			if e1 != nil || e2 != nil || sc > lastCol || sr > lastRow {
				continue
			}
			if ec > maxCol {
				ec = maxCol
			}
			if er > maxRow {
				er = maxRow
			}
			span[mergeKey{sr, sc}] = mergeSpan{endCol: ec, endRow: er}
			for r := sr; r <= er; r++ {
				for c := sc; c <= ec; c++ {
					if r == sr && c == sc {
						continue
					}
					covered[mergeKey{r, c}] = true
				}
			}
		}
	}
	// 跨度按「画得到的轨道」数，不按 Excel 坐标差：中间藏着一列时后者会多占一格。
	colIndex := map[int]int{}
	for i, c := range cols {
		colIndex[c] = i
	}
	rowIndex := map[int]int{}
	for i, r := range rows {
		rowIndex[r] = i
	}
	spanOf := func(k mergeKey, m mergeSpan) (int, int) {
		cs, rs := 1, 1
		for c := k.col + 1; c <= m.endCol; c++ {
			if _, ok := colIndex[c]; ok {
				cs++
			}
		}
		for r := k.row + 1; r <= m.endRow; r++ {
			if _, ok := rowIndex[r]; ok {
				rs++
			}
		}
		return cs, rs
	}

	b.WriteString(`<section class="xv-sheet" data-xv-sheet="` + html.EscapeString(name) + `" data-xv-index="` + strconv.Itoa(idx) + `"`)
	if brief.Hidden {
		b.WriteString(` data-xv-hidden="1"`)
	}
	b.WriteString(`><table class="xv-tbl"><colgroup><col class="xv-gutter">`)
	for _, c := range cols {
		fmt.Fprintf(b, `<col class="xv-col" style="width:calc(%.4fch + 5px)">`, colWidth[c])
	}
	b.WriteString(`</colgroup><thead class="xv-head"><tr class="xv-row"><th class="xv-corner"></th>`)
	for _, c := range cols {
		b.WriteString(`<th class="xv-col-head">` + colName(c) + `</th>`)
	}
	b.WriteString(`</tr></thead><tbody>`)
	for _, r := range rows {
		fmt.Fprintf(b, `<tr class="xv-row" style="height:%.2fpt"><th class="xv-row-head">%d</th>`, rowHeight[r], r)
		for _, c := range cols {
			k := mergeKey{r, c}
			if covered[k] {
				continue
			}
			ref, _ := excelize.CoordinatesToCellName(c, r)
			val, _ := f.GetCellValue(name, ref)
			var cs style
			if sid, serr := f.GetCellStyle(name, ref); serr == nil {
				if st, gerr := f.GetStyle(sid); gerr == nil {
					if s := cellStyle(st); s != "" {
						cs.parts = append(cs.parts, strings.Split(s, ";")...)
					}
				}
			}
			b.WriteString(`<td class="xv-cell" data-xv-ref="` + ref + `"`)
			if m, ok := span[k]; ok {
				cspan, rspan := spanOf(k, m)
				if cspan > 1 {
					fmt.Fprintf(b, ` colspan="%d"`, cspan)
				}
				if rspan > 1 {
					fmt.Fprintf(b, ` rowspan="%d"`, rspan)
				}
			}
			if s := cs.String(); s != "" {
				b.WriteString(` style="` + html.EscapeString(s) + `"`)
			}
			b.WriteString(`>`)
			if val != "" {
				b.WriteString(html.EscapeString(val))
				out.Words += utf8.RuneCountInString(val)
			}
			out.Cells++
			b.WriteString(`</td>`)
		}
		b.WriteString(`</tr>`)
	}
	b.WriteString(`</tbody></table></section>`)
}
