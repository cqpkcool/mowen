// 样式号 → 衣服：把 excelize 的 Style 解成这一族自己用的那一份，并顺手把三种颜色写法收成一个 hex。
package sheetproc

import (
	"strings"

	"github.com/xuri/excelize/v2"
)

// cellStyle 一格落到 CSS 上需要的全部事实。空字符串／0 一律表示「文件里没说」，
// 那时对应的声明就不写出去——写一个猜出来的值，用户会当成文件里真有这么个数。
type cellStyle struct {
	bold, italic, underline, strike bool
	sizePt                          float64
	family                          string
	color                           string // 6 位 hex，不含 #
	fill                            string // 同上
	halign                          string // left / center / right / justify / distributed / fill / general
	valign                          string // top / center / bottom / justify / distributed
	wrap                            bool
	indent                          int
	// numfmtIsNumeric：这个数字格式是不是数的格式（不是 @ 那种文本格式）。
	// general 对齐下该不该靠右要用它，见 alignsRightGeneral。
	numfmtIsNumeric bool
	// numfmtCode 这一格实际用着的那一条格式码（文件的码优先，其次内置号表，两处都没有＝"General"）。
	// 只有两枚增减小数位钮用它，而且只在渲染出口当场算成两条成品码发出去（见 numfmtstep.go 那段），
	// 页面上不许出现第二份「数那几个 0」的实现。
	numfmtCode string
	// border 四边：下标 0 左、1 右、2 上、3 下，值形如 "1px solid #aabbcc"；空＝这条边文件里没写。
	border [4]string
}

// sideIdx 与 borderCSS 表里的边名一一对应，也直接对上 excelize 的 Border.Type
// （它把 x:left/right/top/bottom 原样填进 Type，对角线是 diagonalUp/diagonalDown）。
const (
	sideLeft = iota
	sideRight
	sideTop
	sideBottom
)

// borderCSS 把 xlsx 的线型序号换成 CSS 能表达的宽度与虚线型。
//
// 下标就是 excelize 的 Border.Style，而那个值是 excelize 按它自己那串 styleBorders
// （styles.go:1060：none, thin, medium, dashed, dotted, thick, double, hair, mediumDashed,
// dashDot, mediumDashDot, dashDotDot, mediumDashDotDot, slantDashDot）数出来的序号。
// 这张表与那串的顺序必须一致——它由 styles_test.go 里那条 NewStyle→GetStyle 的往返钉住：
// 写 "thin" 造一格、解回来必须落在第 1 行。对不上时那条测试会红，而不是页面上悄悄换一种线。
//
// 磅值不自己算：xlsx 的边框没有磅值，只有线型名，Excel 给每种线型的宽度是产品事实，
// 这里落在整像素上（hair 靠颜色不靠更细的线，CSS 的 1px 已是下限）。
var borderCSS = []struct {
	width, style string
	// dashDot 为真＝CSS 里没有这一型（点划族），画成近似的虚线并记账。
	dashDot bool
}{
	0:  {"", "", false},
	1:  {"1px", "solid", false}, // thin
	2:  {"2px", "solid", false}, // medium
	3:  {"1px", "dashed", false},
	4:  {"1px", "dotted", false},
	5:  {"3px", "solid", false}, // thick
	6:  {"3px", "double", false},
	7:  {"1px", "solid", false}, // hair
	8:  {"2px", "dashed", true}, // mediumDashed
	9:  {"1px", "dashed", true}, // dashDot
	10: {"2px", "dashed", true}, // mediumDashDot
	11: {"1px", "dashed", true}, // dashDotDot
	12: {"2px", "dashed", true}, // mediumDashDotDot
	13: {"1px", "dashed", true}, // slantDashDot
}

// styleLedger 两种 Excel 文件共用的一笔账：哪些衣服画不出来、各有多少处。
//
// 这本账必须整份共用而不分格式各记一份：页面上那几句「为什么看着和 Excel 不一样」只有这一处出口，
// .xlsx 与 .xls 各写一段的话，同一类损失会在两个分支里说法不同，而用户看不出自己该信哪一句。
type styleLedger struct {
	diagonal  int // 斜线边框条数：整族不画
	dashDot   int // 点划族线型条数：画成近似虚线
	gradient  int // 渐变填充处数：取首色
	patternFx int // 非纯色图案填充处数：取那一个颜色
	// fillNoColor：文件给这一格设了实心/图案底色，但解出来的色值是空的（最常见的原因是
	// 包里没有 theme part，见 fillOf 上面那段）。
	// 单独记一笔而不是并进 patternFx：那一族是「画成了一个颜色而不是图案」，这一族是「一个颜色都没画上」。
	fillNoColor     int
	unresolvedColor int // 色号写着却解不出色值：.xlsx 是只写遗留索引而包里没有调色板，.xls 是写着 64/65 那两枚系统色或越界号
	// 只走文字色与边框色两支。底色那一族不走这一笔——它由 fillNoColor 那一账说，两种文件同一句话
	// （源: biff_style.go 的 fillOf 与这里的 fillAccount）。同一格记两笔的症状是页面上两处损失说成四处。
	// superscript：字体写着上标或下标（BIFF 的 escapement、xlsx 的 vertAlign）处数。
	// 单独记一笔而不是悄悄当普通文字：那一格在 Excel 里字是浮起来的，页面上浮不起来这件事必须说出口。
	superscript int
	// rawNumber / rawDate：文件为这一格写着一条**不是常规**的数字格式码，而预览把文件里存的那个
	// 数本身画了出来（档 B 的口径：只有一种折法，见 biff_numfmt.go 顶部）。两笔按**格**计，不按衣服计。
	//
	// 为什么必须记：.xlsx 那一路的显示串是 excelize 的取数按格式码折出来的
	// （源: excelize.go:84 那条 RawCellValue 的定义，本包调的 f.Rows 不带选项，因此走的是折形那一支），
	// 而 .xls 这一路没有那台格式化器。同一份工作簿里两种文件对同一类格子的说法会不同，
	// 这件事只有这两笔账能在页面上说出口；悄悄画过去，用户会以为预览里的「45000」是文件里就写着 45000。
	//
	// .xlsx 那一路两笔恒为 0（它压根不走这里的折法）——这一条不是假设，钉在
	// biff_numfmt_test.go 的 TestXlsxNeverCountsRawNumbers 里（同一本还钉着那边折出的两串字）。
	rawNumber int
	rawDate   int
}

// styler 页面那一侧唯一需要的能力：按文件里的样式号取一件衣服，外加问「这一行以外那一格穿几号」。
//
// 为什么要有这一层：HTML 那一侧只有一把尺子（.xlsx 与 .xls 画出来的网格必须同形），
// 而两件衣服的来源完全不同——一个走 excelize 的 GetStyle，一个走 BIFF 的 XF/FONT/PALETTE 表。
// 把差别关在这两个方法里，样式表的生成路径就仍然只有一条；
// 少了这一层，页面要么只认得 .xlsx，要么得再写一份 HTML（那份永远会和这份长得不一样）。
type styler interface {
	// get 解第 id 件衣服；越界或读不出时回缺省那件，不硬报失败（理由见各实现）。
	get(id int) *cellStyle
	// xfAt 文件里名为 ref 的那一格穿的样式号。页面问的是**这一行以外**的邻格：
	// 行尾之后的空白格在 Excel 里照样可能有色，挡不挡得住溢出要回文件问。
	xfAt(ref string) int
	// ledger 这笔「画不出来」的账，由渲染出口一次性说给用户。
	ledger() *styleLedger
}

// styleDecoder .xlsx 那一侧的 styler：一次渲染共用一件衣服的缓存。
//
// 缓存是必需的而非优化：一张表上千格往往只穿三五件衣服，逐格调 GetStyle 会把
// theme/tint 那套解析重复做几千遍。
type styleDecoder struct {
	styleLedger
	f     *excelize.File
	sheet string
	byID  map[int]*cellStyle
}

// xfAt 走 excelize 的按坐标问样式；取不到当 0 号（那正是 xlsx 自己的缺省语义）。
func (d *styleDecoder) xfAt(ref string) int { return xfOf(d.f, d.sheet, ref) }

// ledger 这一族的账本。
func (d *styleDecoder) ledger() *styleLedger { return &d.styleLedger }

// get 解一件衣服。GetStyle 报错（越界的样式号）时回缺省那件，不硬报失败：
// 非法号在 Excel 里也当缺省处理，而预览的职责是把这张表画完。
func (d *styleDecoder) get(id int) *cellStyle {
	if s, ok := d.byID[id]; ok {
		return s
	}
	st, err := d.f.GetStyle(id)
	s := &cellStyle{}
	if err != nil || st == nil {
		d.byID[id] = s
		return s
	}

	if f := st.Font; f != nil {
		s.bold, s.italic, s.strike = f.Bold, f.Italic, f.Strike
		s.underline = f.Underline != ""
		s.sizePt, s.family = f.Size, f.Family
		s.color = d.colorOf(f.Color, f.ColorIndexed, f.ColorTheme, f.ColorTint)
		if f.VertAlign == "superscript" || f.VertAlign == "subscript" {
			d.superscript++ // 与 .xls 的 escapement 同一笔账：画不出来，但必须数得出
		}
	}
	s.fill = d.fillOf(st.Fill)
	if a := st.Alignment; a != nil {
		s.halign, s.valign = a.Horizontal, a.Vertical
		s.wrap, s.indent = a.WrapText, a.Indent
	}
	// 数字格式：走两种文件共用的那把尺子（见 numfmtNumeric）。码串同一次解出来，
	// 两枚增减小数位的成品由渲染出口现算（numfmtstep.go）。
	s.numfmtCode = numfmtCodeOf(st.NumFmt, derefStr(st.CustomNumFmt))
	s.numfmtIsNumeric = numfmtNumeric(st.NumFmt, derefStr(st.CustomNumFmt))
	for _, b := range st.Border {
		// 对角线只有「有没有」，CSS 的边框没有这一型；画不出但必须数得出。
		if b.Type == "diagonalUp" || b.Type == "diagonalDown" {
			d.diagonal++
			continue
		}
		i := -1
		switch b.Type {
		case "left":
			i = sideLeft
		case "right":
			i = sideRight
		case "top":
			i = sideTop
		case "bottom":
			i = sideBottom
		}
		if i < 0 || b.Style < 0 || b.Style >= len(borderCSS) {
			continue // 认不出的边名或线型号：不猜，留给上面那条越界保护
		}
		cell := borderCSS[b.Style]
		if cell.width == "" {
			continue // none：这一格这一边本来就没线
		}
		if cell.dashDot {
			d.dashDot++
		}
		col := d.colorOf(b.Color, 0, nil, 0)
		if col == "" {
			col = "000000" // Excel 的边框没写颜色时是黑，这一条是线型自带的缺省
		}
		s.border[i] = cell.width + " " + cell.style + " #" + col
	}
	d.byID[id] = s
	return s
}

// fillAccount 底色那两笔共用账：该有色却解不到（fillNoColor），与图案型只能画成一个色（patternFx）。
//
// 两种文件走同一个判据，页面上同一类损失才是同一句话。.xlsx 的 pattern 值与 BIFF8 XF 的
// fill_pattern 用的是同一套编号（1=solid、2..16=斜纹/网格那一族、17/18=gray125/gray0625），
// 所以这里不必按格式分叉——分叉才会让同一张表在两种文件里报出不同的账。
// 调用方负责先把 pattern==0（文件明写着「不填」）挡在外面：那一种本来就无色可画，不该报。
func (l *styleLedger) fillAccount(pattern int, col string) {
	if col == "" {
		if pattern >= 1 && pattern <= 16 {
			l.fillNoColor++
		}
		return
	}
	if pattern > 1 {
		l.patternFx++ // 斜纹/网格那一族只有一个颜色可用
	}
}

// fillOf 底色。xlsx 的填充是 patternType + 一个颜色，solid 才有实心；
// patternType=none 在文件里是「不填」，把它当颜色画会凭空多出一块底色。
//
// 判「读不到色值」量的是解出来的那串 hex，不是 Color 切片的长度：包里没有 theme part 时
// excelize 的 getThemeColor 对**任何**写法（rgb、主题号、遗留索引）都回空串，
// 而切片照旧是 [""]——按长度判就漏掉了最常见的那一种（本机实测：一份手工造的 xlsx 全表无色，
// 页面上只有警告里那句「图案填充」在，底色一条都没提）。
func (d *styleDecoder) fillOf(fl excelize.Fill) string {
	col := ""
	if len(fl.Color) > 0 {
		col = normHex(fl.Color[0])
	}
	switch fl.Type {
	case "gradient":
		d.gradient++ // 取首色：颜色是真的，渐变那层不重造
		return col
	case "pattern":
		if fl.Pattern == 0 {
			return "" // none：文件里明写着「不填」
		}
		d.fillAccount(fl.Pattern, col)
		return col
	default:
		return ""
	}
}

// colorOf 把 xlsx 的三种颜色写法收成 6 位 hex，用的就是 excelize 自己给填色与边框那两条
// 用的函数（GetBaseColor + ThemeColor，见 extractFills/extractBorders 的调用点）——
// 同一件事在同一个包里出现两把尺子，迟早是字体一个色、底色另一个色。
//
// 「没声明颜色」判的是三个字段全空：Font.ColorIndexed 是 int，0 既是合法的索引色（黑）
// 也是零值，分不开。所以 indexed==0 且 hex=="" 且 theme==nil 时一律当「没说」处理，
// 让这一格沿用语网的缺省色——此时硬解出来那个黑，是替文件编一个它自己没写的声明。
func (d *styleDecoder) colorOf(hex string, indexed int, theme *int, tint float64) string {
	hex = normHex(hex)
	if hex == "" && theme == nil && indexed == 0 {
		return ""
	}
	base := d.f.GetBaseColor(hex, indexed, theme)
	if base == "" {
		d.unresolvedColor++
		return ""
	}
	return normHex(excelize.ThemeColor(base, tint))
}

// numfmtBuiltinTop 内置数字格式的号上界：0..163 是内置那一族，164 起才是文件自己写的码。
//
// 两种 Excel 文件用的是同一段号：xlsx 的 numFmtId 与 BIFF 的 format_key 都把内置号停在 163
// （源: [MS-XLS] 2.4.126 FORMAT 与 xlrd/formatting.py:531 那句 `if fmt_key >= 164`；
// OOXML 那一份在 [ECMA-376] 的 numFmtId 表里同样是 164 起为自定义）。
const numfmtBuiltinTop = 164

// numfmtNumeric 两种 Excel 文件共用的那把尺子：general 对齐下这一格该不该靠右。
//
// 规则只有两条：内置号非 0 就必然是数或日期的格式（0 才是 General）；
// 自定义号（164 起）与 xlsx 那个 NumFmt==0 的分支同待处理——去看那串格式码像不像数的模板。
// 收成一个函数是为了让 .xlsx 与 .xls 在同一个判据上不可能分叉——两形各写一遍的话，改一处忘一处，
// 症状是同一列数字换个格式就一边一靠。
//
// 为什么必须走 164 那一条：BIFF 的衣服只带一个号，自定义码住在 FORMAT 表里，
// 所以「号非 0」在 .xls 这一侧根本分不开内置与自定义——不判这一支，
// 文件里明写着 "@"（文本）的那格会被当成数的格式，页面上把一串工号推到右边。
//
// 已知的一处共同偏差（两形一起偏，不是分叉）：内置号 49 是 "@" 那种文本格式，
// 按这一条会被当成数的格式。它只在「以文本存下来的数字」那一格上有后果，
// 与 alignsRightGeneral 那条注释里已经认下的同一族，代价仍远小于把整列普通数字画到左边。
func numfmtNumeric(key int, custom string) bool {
	if key != 0 && key < numfmtBuiltinTop {
		return true
	}
	return numericCustomFmt(&custom)
}

// derefStr 解 *string；nil 与指向空串在这里合成同一个空串（numfmtNumeric 两种都当「没说」）。
func derefStr(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// numericCustomFmt 自定义数字格式码像不像「数的格式」。
//
// 判据取 ECMA-376 那两条相反的事实：文本模板必带 @ 或把整串包在双引号里，
// 而数字模板必带 0 / # / ? 之一。两者都不带（例如只有颜色条件与字面文字）就当不是数的格式，
// 让那一格按文本靠左——猜错的代价只是一个对齐，比给一列文字强行靠右轻。
func numericCustomFmt(code *string) bool {
	if code == nil {
		return false
	}
	c := *code
	if c == "" || strings.Contains(c, "@") {
		return false
	}
	return strings.ContainsAny(c, "0#?")
}

// normHex 收成 6 位小写 hex。接受 RRGGBB 与 AARRGGBB，别的（含空串、含非十六进制字符）一律 ""。
// 之所以要判字符：这串要直接落进 CSS 的 style 属性，放任意串进去就是让文件内容改写样式表。
func normHex(s string) string {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) == 8 {
		s = s[2:]
	}
	if len(s) != 6 {
		return ""
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			return ""
		}
	}
	return strings.ToLower(s)
}
