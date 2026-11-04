// 出口：把一张表的读数画成带内联样式的 HTML 网格。
//
// 与 docx 那一族同一条理由用内联而不是 class：这段要插进预览页那棵既有 DOM，
// 而那里的样式表属于整个应用；为这几枚元素再往全局 CSS 加一族选择子，
// 就把「改预览」变成了「改全站样式」。CSS 分片只负责 chrome（一张表是白底的身份、行列坐标
// 那两道灰槽、格线与缺省内距），文件里读出来的数一律住在这段字节里。
// 工作表的名单不在 CSS 里另开一族：它复用版式那一格左边的大纲栏（23-doc-nav.css 的 .fm-outline-item）。
package sheetproc

import (
	"fmt"
	"strconv"
	"strings"
)

// 这几枚常数是本族自己的**版式 chrome**，不是文件里的数，所以只在这一处出现一次：
// 页面那头的 CSS 分片不许再设这两个值，否则「冻结行顶到哪儿」就有了两把尺子。
const (
	// wsGutterChars 行号列的宽度，用与数据列同一个货币（字符数）写，
	// 这样冻结列的 left 才是一串同类项的和。
	wsGutterChars = 4
	// wsHeadHeightPt 列字母那一行的高度（磅）：冻结行的 top 要把它算进第一段。
	wsHeadHeightPt = 18
	// wsColPadPx 是 Excel 那条 px = round(N×mdw + 5) 里的加数，见包注释。
	wsColPadPx = 5
)

// sheetHTML 画一张表。同时把这表的概况与撞闸的说法记进 out。
//
// d 是 styler 而不是某个具体解码器：这段字节对 .xlsx 与 .xls 只有一条生成路径，
// 两件衣服的解法各在一边，而页面数的尺子只有一把。
func sheetHTML(m *sheetModel, d styler, out *Viewed) string {
	brief := SheetBrief{Name: m.name, Rows: len(m.rows), Cols: len(m.tracks),
		Hidden: !m.visible, Frozen: m.frozenRows > 0 || m.frozenCols > 0,
		FrozenAnchor: m.frozenAnchor}
	if m.rowCut > 0 {
		brief.Truncated, brief.TruncRow = true, m.rowCut
		out.Warn("工作表 %s 的行超过一次画全的闸（%d 行）：自第 %d 行起没画。这一族不做虚拟滚动——"+
			"要看全部就在 Excel 里把这张表拆小（拆成几张表，或删掉不要的行）。", m.name, m.maxRows, m.rowCut)
	}
	if m.colCut > 0 {
		letter, _ := excelizeColName(m.colCut)
		brief.Truncated, brief.TruncCol = true, m.colCut
		out.Warn("工作表 %s 的列超过闸（%d 列）：自 %s 列起没画。", m.name, m.maxCols, letter)
	}
	if m.hiddenRows > 0 {
		out.Warn("工作表 %s 有 %d 行在文件里被隐藏，预览按 Excel 的样子跳过它们（行号照旧点名，所以看得出少了哪几行）。",
			m.name, m.hiddenRows)
	}
	if m.hiddenCols > 0 {
		out.Warn("工作表 %s 有 %d 列在文件里被隐藏，预览同样跳过。", m.name, m.hiddenCols)
	}
	// 分级显示的读数：画了几枚折叠钮要说得出，一枚没画也要说得出为什么。
	// levelsRead 为假＝这一趟压根没读行层级（只有 .xls 那条路会这样：这一族本批只接了 xlsx），
	// 那种情况下沉默会让用户以为「表里没分组」，而真实原因是我们没接。
	// 这里不能用 rowLevels==nil 代判：空的 xlsx 同样是 nil，那句警告就会对着 xlsx 说。
	if !m.levelsRead {
		out.Warn("工作表 %s 的行分组层级（分级显示）这一族只在 xlsx 上接了，.xls 还没接："+
			"所以这里不会画折叠钮。要看或要改分组就在 Excel 里做。", m.name)
	} else if m.outlineRows > 0 {
		out.Warn("工作表 %s 有 %d 行写着分组层级，页面上给了 %d 枚折叠钮（折叠方向按文件里的 outlinePr@summaryBelow=%v）。",
			m.name, m.outlineRows, m.collapseBtns, m.summaryBelow)
		if m.collapsedGroups > 0 {
			// 这一句是必须的：Excel 里「分组」这一步默认就把明细藏了，所以真稿子里
			// 「有分组却没有钮」是常事。不点名的话用户只会以为我们没读。
			out.Warn("工作表 %s 另有 %d 组在文件里就是折叠状态：那些明细行没读进预览，"+
				"所以那几组没有钮（有钮才是假的——点开变不出内容）。要展开就在 Excel 里点那一组的加减号。",
				m.name, m.collapsedGroups)
		}
	}
	if m.indentCells > 0 {
		out.Warn("工作表 %s 有 %d 格写着缩进级数：Excel 的一级等于几个字宽没有可读的出处，预览不猜这一条，"+
			"所以那一格会贴着左边。", m.name, m.indentCells)
	}
	out.Sheets = append(out.Sheets, brief)

	var b strings.Builder
	// 0 号样式＝「不穿任何衣服的格子」穿的那件，整张表的缺省字体、字号与文字色都由它定。
	// 只从解码器取这一次：解码器已经把 theme/indexed 那套颜色解析收敛成一个出口，
	// 在这里再调一遍 GetStyle 并自己解颜色，就会出现两件衣服同色、解出来不同色的可能。
	def := d.get(0)
	m.defFamily, m.defSizePt, m.defColor = def.family, def.sizePt, def.color

	fmt.Fprintf(&b, `<section class="ws-sheet" data-sheet="%s" data-sheet-index="%d"`,
		escapeHTMLAttr(m.name), m.index)
	if !m.visible {
		b.WriteString(` data-sheet-hidden="1"`)
	}
	// 冻在哪一格由文件说了算，页面上要说得出：只有两道粗线的话，用户不知道文件里写的是 C3。
	if m.frozenAnchor != "" && (m.frozenRows > 0 || m.frozenCols > 0) {
		fmt.Fprintf(&b, ` data-frozen-anchor="%s" data-frozen-rows="%d" data-frozen-cols="%d"`,
			escapeHTMLAttr(m.frozenAnchor), m.frozenRows, m.frozenCols)
	}
	b.WriteString(">")

	ts := &style{}
	if fam := safeFontFamily(m.defFamily); fam != "" {
		ts.add("font-family", cssQuote(fam))
	}
	if m.defSizePt > 0 {
		ts.add("font-size", cssPt(m.defSizePt))
	}
	// 缺省文字色写在网格这一层，格子里就不重复：一件衣服发给几千格，
	// 每格都声明一次的话，响应里大半字节都在复述同一个色。
	if m.defColor != "" {
		ts.add("color", "#"+m.defColor)
	}
	// table-layout:fixed 是列宽能作数的唯一前提：auto 时浏览器只把 <col> 的宽度当建议，
	// 于是读出来的 9.140625 字符会被内容顶开，等于没读。
	ts.add("table-layout", "fixed")
	// 但 fixed 只在表的宽度**不是 auto** 时才真的走（CSS 2.1：width:auto 时退回 auto 算法）。
	// 少了这一句，本机量到的形状是文件写 42 字符的那一列画成 370px 而不是 299px——
	// 同一份工作簿在预览与 Excel 里长得不一样，而这正是本文件开头那条分工要防的事。
	if w, ok := totalWidthCSS(m); ok {
		ts.add("width", w)
	}
	fmt.Fprintf(&b, `<div class="ws-wrap"><table class="ws-tbl" style="%s">`, ts.String())

	// colgroup 里只摆画得出来的列：`<col>` 的个数必须与每行 `<td>` 的个数对得上，
	// 所以两处都从 m.tracks 走（隐藏列在 Excel 里就是不占地面）。
	// 列母行上的字母是 Excel 自己的坐标语言，用户从预览抄去当改写锚点靠的就是它。
	b.WriteString(`<colgroup><col class="ws-rh-col" style="width:` + widthCSS(wsGutterChars) + `">`)
	for _, t := range m.tracks {
		letter, err := excelizeColName(t + 1)
		if err != nil {
			continue
		}
		b.WriteString(`<col class="ws-col" data-col="` + escapeHTMLAttr(letter) + `"`)
		if frozenCol(m, t+1) {
			b.WriteString(` data-frozen="1"`)
		}
		if w := widthCSS(m.colWidthChars[t]); w != "" {
			fmt.Fprintf(&b, ` style="width:%s"`, w)
		}
		b.WriteString(">")
	}
	b.WriteString(`</colgroup>`)

	b.WriteString(`<thead><tr class="ws-head" style="height:` + cssPt(wsHeadHeightPt) + `">`)
	b.WriteString(`<th class="ws-corner"></th>`)
	for _, t := range m.tracks {
		letter, err := excelizeColName(t + 1)
		if err != nil {
			continue
		}
		fmt.Fprintf(&b, `<th class="ws-col-head" data-col="%s">%s</th>`, escapeHTMLAttr(letter), escapeHTMLAttr(letter))
	}
	b.WriteString(`</tr></thead><tbody>`)

	var topSum float64 // 冻结行的 sticky top：本行之前那些**画出来的**行的高度之和（全是磅，可加）
	// 折叠钮按汇总行号查。清单是 loadSheet 里按整张表的行层级算好的（那边才看得见被跳过的隐藏行），
	// 这一趟只负责落纸——在画的时候现算的话，手里只有当前这一行，每组会被重复数一遍。
	olBtn := make(map[int]collapseGroup, len(m.collapse))
	for _, g := range m.collapse {
		olBtn[g.SumRow] = g
	}
	for _, r := range m.rows {
		fr := frozenRow(m, r.num)
		rs := &style{}
		if r.heightPt > 0 {
			rs.add("height", cssPt(r.heightPt))
		}
		fmt.Fprintf(&b, `<tr data-row="%d"`, r.num)
		if fr {
			b.WriteString(` data-frozen="1"`)
		}
		if !rs.Empty() {
			fmt.Fprintf(&b, ` style="%s"`, rs.String())
		}
		b.WriteString(">")

		// 这一行的衣服先整排解出来：右边那格有没有底色决定文字溢不溢得出去（见 spillsRight），
		// 而那是邻格的事实，不能等画到邻格再回头改已经写出的这一格。
		sts := make([]*cellStyle, len(r.cells))
		for t := range r.cells {
			sts[t] = d.get(r.cells[t].xfID)
		}

		// 行号格自己就是那条道（gutter），所以它永远钉在 left:0；
		// 冻结行时它多钉一个 top，层级抬到数据格之上，两条边交叉的那个角就归它。
		hs := &style{}
		hs.force("position", "sticky")
		hs.force("left", "0")
		if fr {
			hs.force("top", cssPt(wsHeadHeightPt+topSum))
			hs.force("z-index", "3")
		} else {
			hs.force("z-index", "2")
		}
		// 行号格把 outlineLevel 一并递给页面：参考那边问层级是问内核（get_row_outline_level），
		// 纸面上没有别的出口能说出「这一行属于第几级」，而用户要能核对钮画得对不对。
		fmt.Fprintf(&b, `<th class="ws-row-head" style="%s" data-ol-level="%d">`, hs.String(), r.outline)
		b.WriteString(strconv.Itoa(r.num))
		// 钮只给「明细此刻看得见」的那一组（折叠钮的判据在 collapsePlan，方向按文件里的 summaryBelow）。
		// 位置照参考的画法：画在最左可见列、贴右边界、外边距 1px、垂直居中（源: main.rs:1869-1876）。
		// 尺寸取那条 clamp 的上界 16px——参考逐行量像素，浏览器这边行高由 CSS 定，没有可量的逐行像素。
		if g, ok := olBtn[r.num]; ok && !g.CollapsedInFile {
			fmt.Fprintf(&b, `<span class="ws-ol-btn" role="button" tabindex="0" aria-label="折叠第 %d 到 %d 行" `+
				`data-ol-sum="%d" data-ol-start="%d" data-ol-end="%d">−</span>`,
				g.Start, g.End, g.SumRow, g.Start, g.End)
		}
		b.WriteString(`</th>`)

		for p, tr := range m.tracks {
			if tr >= len(r.cells) {
				continue // 这一行比轨道窄（Excel 的行是稀疏的）：右侧本来就是空白，不必补空 td
			}
			c := &r.cells[tr]
			if c.covered {
				continue // 被左上那格接管：Excel 里这一格本来就不存在
			}
			fc := frozenCol(m, tr+1)
			pos := cellPos{
				rowNum:   r.num,
				colspan:  drawnColsIn(m.tracks, tr+1, c.mergeEndCol),
				rowspan:  drawnRowsIn(m.rowNums, r.num, c.mergeEndRow),
				frozen:   fr || fc,
				frozenCo: fc,
				frozenRo: fr,
				topPt:    wsHeadHeightPt + topSum,
				left:     leftOf(m, p),
			}
			b.WriteString(cellHTML(m, d, c, sts[tr], r.cells, sts, tr, pos))
		}
		b.WriteString(`</tr>`)
		if fr {
			topSum += r.heightPt
		}
	}
	b.WriteString(`</tbody></table></div></section>`)
	return b.String()
}

// cellPos 一格在页面上的位置事实，由 sheetHTML 按轨道算好后递进来。
type cellPos struct {
	rowNum           int // Excel 行号：溢出那一支要按行号去问文件里右邻那格
	colspan, rowspan int
	frozen           bool // 任一方向冻住＝要 sticky
	frozenCo         bool // 列方向：决定 left
	frozenRo         bool // 行方向：决定 top
	topPt            float64
	left             widthOffset
}

// cellHTML 一格。
//
// 一条 style 里同一个属性名绝不出现第二遍：后写的会整条顶掉前一条，而那种「两条都在、只有一条作数」
// 的形状在页面上看不出痕迹。所以要 sticky 的格子由 sticky 决定 position 与层级，
// 溢出那一支让位（见下面 spill 那个分支的判据）。
func cellHTML(m *sheetModel, d styler, c *gridCell, st *cellStyle, row []gridCell, sts []*cellStyle,
	t int, pos cellPos) string {
	s := &style{}
	sticky := pos.frozen
	if st.sizePt > 0 && st.sizePt != m.defSizePt {
		s.add("font-size", cssPt(st.sizePt))
	}
	if fam := safeFontFamily(st.family); fam != "" && fam != safeFontFamily(m.defFamily) {
		s.add("font-family", cssQuote(fam))
	}
	// 一条 text-decoration 里可以并多个装饰，所以先攒再落笔（分号写两遍同一个属性名会被后者整条顶掉）。
	dec := []string{}
	if st.bold {
		s.add("font-weight", "bold")
	}
	if st.italic {
		s.add("font-style", "italic")
	}
	if st.underline {
		dec = append(dec, "underline")
	}
	if st.strike {
		dec = append(dec, "line-through")
	}
	if len(dec) > 0 {
		s.add("text-decoration", strings.Join(dec, " "))
	}
	if st.color != "" && st.color != m.defColor {
		s.add("color", "#"+st.color)
	}
	if st.fill != "" {
		s.add("background", "#"+st.fill)
	}
	switch st.halign {
	case "center":
		s.add("text-align", "center")
	case "right":
		s.add("text-align", "right")
	case "justify":
		s.add("text-align", "justify")
	case "left":
		s.add("text-align", "left")
	case "distributed":
		// xlsx 的 distributed 是「两端撑开且两端留一格」，CSS 没有这一型；justify 是最接近的可读形状。
		s.add("text-align", "justify")
	case "fill", "general", "":
		if st.halign != "fill" && alignsRightGeneral(c.text, st) {
			s.add("text-align", "right")
		} // 否则不写：general 的文本本来就靠左
	}
	switch st.valign {
	case "top":
		s.add("vertical-align", "top")
	case "bottom":
		s.add("vertical-align", "bottom")
	case "center":
		s.add("vertical-align", "middle")
	case "justify", "distributed":
		s.add("vertical-align", "middle") // 同 distributed：CSS 里没有这两个型，取中间
	}
	if st.wrap {
		s.add("white-space", "pre-wrap")
		s.add("word-break", "break-word")
	} else {
		s.add("white-space", "nowrap")
		// Excel 让不折行的文字**溢进右边那格**（只要那格是空的且没有底色）。
		// 那格有底色时溢出会被它盖住，于是裁掉才是 Excel 的样子——判据来自右边那格的读数。
		if !sticky && spillsRight(d, pos.rowNum, row, sts, t) {
			s.force("position", "relative")
			s.force("z-index", "1")
		} else if !sticky {
			s.add("overflow", "hidden")
		}
	}
	if st.indent > 0 {
		m.indentCells++ // 计数走读数侧，见 sheetHTML 里那条警告
	}
	for i, side := range []string{"border-left", "border-right", "border-top", "border-bottom"} {
		if st.border[i] != "" {
			s.add(side, st.border[i])
		}
	}
	if sticky {
		s.force("position", "sticky")
		if pos.frozenCo {
			s.force("left", pos.left.css())
		}
		if pos.frozenRo {
			s.force("top", cssPt(pos.topPt))
		}
		s.force("z-index", "2")
	}

	var b strings.Builder
	fmt.Fprintf(&b, `<td class="ws-cell" data-ref="%s"`, escapeHTMLAttr(c.ref))
	if pos.colspan > 1 {
		fmt.Fprintf(&b, ` colspan="%d"`, pos.colspan)
	}
	if pos.rowspan > 1 {
		fmt.Fprintf(&b, ` rowspan="%d"`, pos.rowspan)
	}
	if !s.Empty() {
		fmt.Fprintf(&b, ` style="%s"`, s.String())
	}
	// 增减小数位那两枚钮**各自要发出去的那一整条码**，由这里的引擎现算好挂在格子上（见 numfmtstep.go）。
	// 为什么发成品而不是发当前码：那样页面就得自己数那几个 0——第二把尺子，而格式码有四族根本不该动
	// （分号多段、引号字面、@ 文本、日期与科学计数那带字母的）。
	// 为什么只在这一格「看得出是个数」时挂：普通文字与空白格挂上去，按下去改的是文件里的一个形状而
	// 屏上什么都不会变，那是这一族反对的另一类钮；而这一格里文件明写着数的格式（numfmtIsNumeric）
	// 或显示值本身是个数（general 对齐那条尺子用的同一个读数）时，那一位小数必然画得出来。
	// 两个方向各算一次，且**只有真的换出一个样子的才挂**：`0%` 减一位还是 `0%`、常规减一位等于没改，
	// 那时对应那一枚就不画（画一枚按下去文件里一个字节都不动的钮是本族反对的那类假旋钮）。
	// 参考项目在同样的场合是「按下去直接 return」（calc_home.rs:772），这里把它前移到页面上看不见。
	if st.numfmtIsNumeric || looksNumeric(c.text) {
		if plus, ok := stepDecimals(st.numfmtCode, 1); ok && plus != st.numfmtCode {
			fmt.Fprintf(&b, ` data-nf-plus="%s"`, escapeHTMLAttr(plus))
		}
		if minus, ok := stepDecimals(st.numfmtCode, -1); ok && minus != st.numfmtCode {
			fmt.Fprintf(&b, ` data-nf-minus="%s"`, escapeHTMLAttr(minus))
		}
	}
	fmt.Fprintf(&b, `>%s</td>`, escapeHTMLText(c.text))
	return b.String()
}

// alignsRightGeneral 判 general 对齐下这一格该不该靠右。
//
// Excel 的规则是「按数据类型：数靠右、字靠左」，而 excelize 的读侧不回单元格类型
// （没有公开的 GetCellInfo 一类 API），显示值把两者压成同一个字符串。
// 所以判据取两条真读数：数字格式号非 0（那必然是数或日期），或显示值本身是个数。
// 唯一会误判的一类是「以文本存下来的数字」（Excel 自己也在角上挂绿色三角提醒），
// 代价远小于把整列普通数字都画到左边。
func alignsRightGeneral(text string, st *cellStyle) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	if st.numfmtIsNumeric {
		return true
	}
	return looksNumeric(text)
}

// looksNumeric 一个显示值是否长成个数：可带正负号、千分位逗号、百分号与货币符（Excel 的
// 数字格式产出这些），除此之外出现任何字母或多余符号都不算。
// 货币符两种写法都收：¥（U+00A5）是 Excel 数字格式里那枚，￥（U+FFE5）是全角的同一枚，
// 只认一个的话，另一半会退回文本的靠左画。
func looksNumeric(s string) bool {
	s = strings.TrimSpace(s)
	s = strings.TrimLeft(s, "+-¥￥$€£ ")
	if s == "" {
		return false
	}
	s = strings.TrimRight(s, "%‰")
	if s == "" {
		return false
	}
	digits := 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= '0' && c <= '9':
			digits++
		case c == ',' || c == '.' || c == ' ' || c == '-' || c == '+':
			// 千分位、小数点、负号（会计格式把负数写成 (1,234) 也走这里）
		case c == '(' || c == ')':
		default:
			return false
		}
	}
	return digits > 0
}

// spillsRight 右边那一格是不是「空的且没底色」——只有那种情况下溢出去的文字还看得见。
// 走到行尾（没有右邻）也算可溢：Excel 里最后一列右侧是空白区。
// 被接管的格子没有自己的底色可挡，所以往后找第一个真正存在的格子为止。
//
// 「行尾」那一支必须回头问文件：excelize 的迭代把尾部连续空格直接丢掉，
// 而一格可以没写字却穿着有色衣服（整列刷底色就是这么来的）。不回去问，
// 那格挡不住溢出，预览上就会多出一截溢出的字。
func spillsRight(d styler, rowNum int, row []gridCell, sts []*cellStyle, t int) bool {
	for i := t + 1; i < len(row); i++ {
		if row[i].covered {
			continue
		}
		return strings.TrimSpace(row[i].text) == "" && (i >= len(sts) || sts[i] == nil || sts[i].fill == "")
	}
	if t >= len(row) {
		return true
	}
	ref, err := excelizeCellName(row[t].col+1, rowNum)
	if err != nil {
		return true
	}
	return d.get(d.xfAt(ref)).fill == ""
}

// frozenCol / frozenRow 判第 excelCol 列、第 excelRow 行是否落在冻结区里。
//
// 用**文件里的行列序**而不是页面轨道下标：YSplit=2 说的是「上面两行」，
// 若第一行被隐藏，按轨道数就会把冻结挂到第二行以外的格子上。
func frozenCol(m *sheetModel, excelCol int) bool {
	return m.frozenCols > 0 && excelCol <= m.frozenCols
}

func frozenRow(m *sheetModel, excelRow int) bool {
	return m.frozenRows > 0 && excelRow <= m.frozenRows
}

// widthOffset 一条 sticky left 偏移：它必须是「左边那些轨道各自的宽度」之和，
// 而每根轨道的宽度都是 calc(Nch + 5px) 那个形状，所以和式也只有这两项——
// 加数按轨道个数乘满，漏乘就等于把每列那 5 像素只算了一次，冻结列会压进左边那一列。
type widthOffset struct {
	chars  float64
	tracks int
}

func (w widthOffset) css() string {
	n := trimNum(w.chars)
	return "calc(" + n + "ch + " + strconv.Itoa(w.tracks*wsColPadPx) + "px)"
}

// totalWidthCSS 整张表该占的地面：把**画出来的**每一道（行号槽算第一道）各自的宽度加成一串同类项。
//
// 它不是一个新的读数，而是 colgroup 里那些 <col> 宽度的和，所以只可能由这一处算出来；
// 页面那头的 CSS 不许给它兜底（兜一次就有了第二个出处）。
// 有一道读不到宽度时整条不发：那一列本来就没写 <col> 的宽度，把「其余那些道的和」当总宽
// 会把读不到宽度的那一列压成 0 宽——那种文件让浏览器自己排，与 leftOf 同一口径（见它的注释）。
func totalWidthCSS(m *sheetModel) (string, bool) {
	o := widthOffset{chars: wsGutterChars, tracks: 1}
	for _, t := range m.tracks {
		w := m.colWidthChars[t]
		if w <= 0 {
			return "", false
		}
		o.chars += w
		o.tracks++
	}
	return o.css(), true
}

// leftOf 页面上第 p 根轨道（p 是 m.tracks 的下标）左边占多宽：行号道算第一根。
//
// 只数画得出来的轨道：隐藏列在 Excel 里就是不给地面，把它算进偏移会让冻结列压到左边那列上。
// 读不到宽度（-1）的轨道不进和式：那一列本来就没写 <col> 的宽度，交给了浏览器的 auto，
// 冻结偏移在这种文件上不可能算准——这是闸外的边角，不为它编一个宽度。
func leftOf(m *sheetModel, p int) widthOffset {
	w := widthOffset{chars: wsGutterChars, tracks: 1}
	for j := 0; j < p && j < len(m.tracks); j++ {
		if m.colWidthChars[m.tracks[j]] > 0 {
			w.chars += m.colWidthChars[m.tracks[j]]
		}
		w.tracks++
	}
	return w
}

// drawnColsIn / drawnRowsIn 合并区在 [from,to]（Excel 1-based，闭区间）里占几道地面。
//
// to 为 0＝这一格不是任何区的起点，回 1。区的右下角越出闸外时按画得出的部分收：
// 那几列本来就没摆上页面，把它们的宽度算进 colspan 会把整行的轨道推歪。
func drawnColsIn(tracks []int, from, to int) int {
	if to < from {
		return 1
	}
	n := 0
	for _, t := range tracks {
		if c := t + 1; c >= from && c <= to {
			n++
		}
	}
	if n == 0 {
		return 1 // 起点自己必然在这一道里；数出 0 只能是区间读歪，此时按单格画最不伤版面
	}
	return n
}

func drawnRowsIn(nums []int, from, to int) int {
	if to < from {
		return 1
	}
	n := 0
	for _, r := range nums {
		if r >= from && r <= to {
			n++
		}
	}
	if n == 0 {
		return 1
	}
	return n
}

// widthCSS 字符数 → Excel 那条公式的形状。负数＝读不到宽度，交回空串让浏览器自己排。
func widthCSS(chars float64) string {
	if chars < 0 || chars != chars || chars > 1e6 {
		return ""
	}
	return "calc(" + trimNum(chars) + "ch + " + strconv.Itoa(wsColPadPx) + "px)"
}

// trimNum 去掉浮点格式化留下的尾零，但不牺牲位数：9.140625（Excel 缺省列宽就是这个数）
// 必须原样落进 CSS，而 15.00 要写成 15。用 -1 精度＝「能round-trip 回同一个 float 的最短写法」，
// 定死 5 位的话会把 9.140625 修成 9.14062——那是替文件改一个它自己写的数。
func trimNum(v float64) string {
	s := strconv.FormatFloat(v, 'f', -1, 64)
	if !strings.ContainsRune(s, '.') {
		return s // 整数不能往下削：'0' 是 100 的合法尾巴，只有带小数点的才去尾零
	}
	// 带小数点的最短写法必然有一位非零数字，所以削到底也不会成空串或 "-0"。
	return strings.TrimRight(strings.TrimRight(s, "0"), ".")
}

// cssPt 磅值落 CSS。非有限值一律不落笔：NaN 进了 style 属性就是整条声明作废，
// 而那格看上去像「文件里没写」。位数与 trimNum 同一条（不替文件改它自己写的那个数）。
func cssPt(v float64) string {
	if v != v || v > 1e6 || v < -1e6 {
		return ""
	}
	return trimNum(v) + "pt"
}

// cssQuote 字体名落进 CSS 时包单引号，不用双引号：整串 CSS 自己要住在一个双引号属性里，
// 里面再出现双引号就提前把那条 style 关掉——文件里一个字体名就能替整张表改写样式。
func cssQuote(s string) string { return "'" + s + "'" }

// safeFontFamily 字体名要直接落进 style 属性，所以只留字母、数字、空格、CJK 与 -_，
// 别的一律丢：一个引号或分号就能替整张表改写样式，而那不该是文件内容能做到的事。
// 清空了就当没这个名字（沿用语网字体）。
func safeFontFamily(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r >= 0x2E80 && r <= 0x9FFF: // CJK 部首补充~统一汉字（等线/宋体这类名字）
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == ' ' || r == '-' || r == '_':
		default:
			continue
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// escapeHTMLAttr / escapeHTMLText 与 docx 那一族同样的四条替换，& 先转。
// 单元格文本来自文件：不转义的话一个 < 就能在预览里开一枚标签，而预览是同源文档，
// 那枚标签带着应用的身份跑。
func escapeHTMLAttr(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return strings.ReplaceAll(s, `"`, "&quot;")
}

func escapeHTMLText(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	return strings.ReplaceAll(s, ">", "&gt;")
}
