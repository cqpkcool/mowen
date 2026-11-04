// 这一格管一件事：把一格的「衣服」改掉并落回原文件，其余属性一个字都不动。
//
// 为什么要在 sheetproc 里另开一条写侧，而不是等 docproc 那条 CapPatch 长大：
// CapPatch 是**字节级 splice**，只换那一枚 <c> 里的文本，整包不重排（见 docproc/impl/xlsx_read.go
// 那三行声明）。这条通道改的是**样式**，样式住在 xl/styles.xml 而格只记一个样式号，
// splice 改不动它——必须走 excelize 的读—改—存。两条通道的代价不同，所以页面上的说法也不同：
// 改字那一路原件其余字节不动，这一路整包由 excelize 重存一次（因此本包的那三条测试逐条钉住
// 合并区、冻结分界、隐藏行与公式在重存之后照旧）。
//
// 记法与 docproc 那条改字**同源**：锚点仍是 A1 记法，可带表名（工作表名!B3，Excel 的引号写法
// 'My Sheet'!B3 也认）。两边各写一份解析（那边在 docproc/impl/xlsx_model.go 的 parseXlsxRef，
// 这一格在 resolveStyleAnchor），钉住「同一枚锚点在两条通道上命中同一格」的判据住在
// web 包那条链上（同一个 handler 收两套键、同一份夹具改字再改样式，见 styleedit_test.go 与
// e2e 的 xlsx 那几条）——**这里不假装共用一枚函数**，共用的是记法与那一条测试。
//
// 为什么不收 .xls：旧版二进制的样式表是 BIFF8 那一路自己解码的（biff_style.go），
// 这一层没有写回 BIFF 的机器。CanStyle 对 .xls 明着回一句原因，页面上就不许长那排钮。
package sheetproc

import (
	"errors"
	"fmt"
	"strings"

	"github.com/xuri/excelize/v2"
)

// ErrStyleRejected 是「这一批改动是请求那一侧不成形」的记号：锚点解不出／表名不存在／
// 一个字段都没给／色号不成形／取值不在册，全都算这一类。
//
// 为什么要单独一个哨兵而不是让调用方去比字符串：这些错全部发生在**落盘之前**，文件一个字节没动。
// 调用方按它判 400 还是 500——回 500 会让人以为页面坏了，而那一步本该是「你说的这个我改不了」。
// 与 docproc 的 ErrAnchorStale、wordproc 的 ErrTargetStale 同一个判法。
var ErrStyleRejected = errors.New("样式改动被拒")

// rejectf 把一句原因套进那条记号里；原因照旧原样说，记号只挂在最外层。
func rejectf(f string, args ...any) error {
	return fmt.Errorf("%w：%s", ErrStyleRejected, fmt.Sprintf(f, args...))
}

// CellStyle 一格的样式改动。每一枚都是指针：nil＝这一项没被点名，原样留着。
//
// 为什么不用零值当「不改」：粗体关掉就是 false、字号没有 0、色号没有空串——真值与缺省撞在
// 一起时，「用户点了取消加粗」会被读成「这一项没给」，症状是点了不动而响应回 200。
type CellStyle struct {
	// Bold／Italic 是开关本体；nil 保持原状，true 写上，false 把那一行删掉（Excel 也这么记）。
	Bold   *bool
	Italic *bool
	// Underline 取值 ""（不加线，删属性）／"single"／"double"；nil＝不动。
	// 用的是 excelize 那一族的字面值，页面上的下拉与这里必须同一套币种。
	Underline *string
	// Family 字体名（如 宋体、Calibri）。nil＝不动。
	Family *string
	// Size 字号，单位磅——与本包行高、列宽那把尺子同一个单位口径。
	Size *float64
	// Color 字体色，#RRGGBB。nil＝不动。
	Color *string
	// Fill 底色，#RRGGBB；空串＝**明确清除**底色（这与 nil 是两件事）。
	Fill *string
	// HAlign／VAlign 对齐。水平认 left/center/right/justify，垂直认 top/center/bottom/justify。
	// 空串＝取消那一项（回工作簿缺省）。
	HAlign *string
	VAlign *string
	// Wrap 自动换行。
	Wrap *bool
	// NumFmt 数字格式串。nil＝不动；空串＝回常规（NumFmt=0, CustomNumFmt=nil）；
	// 非空串作为 Excel 的 formatCode 写入 numFmts 条目（如 "#,##0"、"0.00%"、"$#,##0.00"）。
	NumFmt *string
	// BorderTop／BorderBottom／BorderLeft／BorderRight 四条边**各自**的线型名（见 borderStyles 那十三档）。
	// nil＝这一边没被点名，原样留着；非空名＝把这一边换成那一档线；""与 "none"＝**明写取消这一边**
	// （删掉这一边的记录，与「没点名」是两件事——留着旧记录就是「按了没生效」）。
	// 为什么四条边拆成四枚平铺键而不是一枚对象：这条通道的并档语义按「键在场」算（handler 逐枚问 Has），
	// 前端也是一枚钮管一条边；套一层对象就得为「对象在场而里面少一枚」再造第二套并档规则。
	// 线色走 Excel 的缺省笔色（黑），与读侧 colorOf 那条「边框没写颜色时是黑」同一口径。
	BorderTop    *string
	BorderBottom *string
	BorderLeft   *string
	BorderRight  *string
}

// Empty 这一格里一个字段都没给。判它而不是让引擎空跑一轮：空改动也要重存整包的话，
// 文件的 mtime 会变而页面上什么都没变，那是最难查的一种「改了没反应」。
func (s CellStyle) Empty() bool {
	return s.Bold == nil && s.Italic == nil && s.Underline == nil && s.Family == nil &&
		s.Size == nil && s.Color == nil && s.Fill == nil && s.HAlign == nil && s.VAlign == nil && s.Wrap == nil && s.NumFmt == nil &&
		s.BorderTop == nil && s.BorderBottom == nil && s.BorderLeft == nil && s.BorderRight == nil
}

// CellStyleEdit 一条改动：锚点 + 那一份样式。
type CellStyleEdit struct {
	// Anchor A1 记法，可带表名（见本文件头）。
	Anchor string
	Style  CellStyle
}

// StyleReport 一次样式落盘的账。字段口径与 docproc/wordproc 那两本对齐（Applied + Warnings），
// 前端那份回执只按键名渲染，两形各发一套就等于把同一个通知写成两种协议。
type StyleReport struct {
	Applied  []string
	Warnings []string
}

// CanStyle 这一份文件能不能走样式写侧；回 nil 才算能。
//
// 判据只有一个出处：handler 把它折成版式响应里的 canStyle，前端按那一枚决定
// 「开始」那一页长真控件还是长那句说明。前端绝不许再抄一份扩展名清单——抄的那天就是
// 页面与引擎分叉的那天，而分叉不报错：钮照画，点下去引擎回「这一格画得了但改不了」。
func CanStyle(path string) error {
	ext := strings.ToLower(strings.TrimPrefix(lastExt(path), "."))
	if containsExt(legacyFamily, ext) {
		return fmt.Errorf("旧版 .xls 的样式住在 BIFF8 记录里，这一层没有写回那一族的机器")
	}
	if !containsExt(xlsxFamily, ext) {
		return fmt.Errorf("样式写侧只认 Excel 的 OOXML 那一族（收到 .%s）", ext)
	}
	return nil
}

// ApplyCellStyles 逐条把样式并进去，一次重存。
//
// 三条契约：
//   - 任一条锚点解不出来就**整批不落盘**（先全量校验再动文件）。半途而废的样子是「前两格改了
//     后三格没改」，而页面上只有一句错，没人看得出哪几格已经动了。
//   - 读—改—存：先取那一格**现有**的样式对象，只覆盖被点名的属性。用一份新样式整套盖上去会
//     顺手把没点名的边框、数字格式、缩进一并抹掉，那是拿一次加粗换掉一整件衣服。
//   - 落盘前留不下任何备份由调用方管（handler 那条快照就在调用点），本函数只负责改与存。
func ApplyCellStyles(fileAbs string, edits []CellStyleEdit) (*StyleReport, error) {
	if err := CanStyle(fileAbs); err != nil {
		return nil, err
	}
	if len(edits) == 0 {
		return nil, rejectf("一条样式改动都没给")
	}
	f, err := excelize.OpenFile(fileAbs)
	if err != nil {
		return nil, fmt.Errorf("打开 Excel 失败（不是有效的 Excel 包）：%w", err)
	}
	defer f.Close()

	// 第一趟只解析与定位：把「哪张表的哪一格」全部算出来，一条失败就当场停，
	// 此时一个字节都还没写。
	plan := make([]stylePlan, 0, len(edits))
	for _, e := range edits {
		sheet, cell, perr := resolveStyleAnchor(f, e)
		if perr != nil {
			// 直接递出去：错文里已经带着那枚锚点原文，再加一层「第 N 条」只会把哨兵的话挤到中间。
			return nil, perr
		}
		if e.Style.Empty() {
			return nil, rejectf("%s 那一条里一个字段都没给", e.Anchor)
		}
		plan = append(plan, stylePlan{sheet: sheet, cell: cell, style: e.Style, anchor: sheet + "!" + cell})
	}

	rep := &StyleReport{}
	for _, p := range plan {
		if aerr := applyOneStyle(f, p); aerr != nil {
			return nil, fmt.Errorf("改 %s 那一格：%w", p.anchor, aerr)
		}
		rep.Applied = append(rep.Applied, p.anchor)
	}
	if serr := f.Save(); serr != nil {
		return nil, fmt.Errorf("样式已并进内存但落盘失败（原件未改动）：%w", serr)
	}
	return rep, nil
}

// stylePlan 一条已经定位成功的改动：表名已定、坐标已大写去 $。
type stylePlan struct {
	sheet  string
	cell   string
	style  CellStyle
	anchor string
}

// resolveStyleAnchor 把锚点折成（工作表名, A1 坐标）。
//
// 表名的判法与 docproc 那条改字一致：带表名就用那一张，不带就落在**第一张**表上。
// 这里必须明说缺省落点，因为「没带表名」在两份簿子里指的可能是同一格也可能不是——
// 前端递的锚点一律现读自那枚格子的 data-ref 与当前表名，所以这一条只在工具层那条链上兜底。
func resolveStyleAnchor(f *excelize.File, e CellStyleEdit) (string, string, error) {
	s := strings.TrimSpace(e.Anchor)
	if s == "" {
		return "", "", rejectf("锚点为空")
	}
	var sheet, cell string
	if i := strings.LastIndex(s, "!"); i >= 0 {
		sheet, cell = s[:i], s[i+1:]
		if strings.Contains(sheet, "'") {
			sheet = strings.Trim(sheet, "'") // Excel 的引号写法：'My Sheet'!B3
		}
	} else {
		cell = s
	}
	cell = strings.ToUpper(strings.ReplaceAll(cell, "$", ""))
	if sheet == "" {
		list := f.GetSheetList()
		if len(list) == 0 {
			return "", "", rejectf("这份工作簿里没有工作表")
		}
		sheet = list[0]
	} else {
		idx, ierr := f.GetSheetIndex(sheet)
		if ierr != nil || idx < 0 {
			return "", "", rejectf("工作簿里没有名为 %s 的工作表（现有：%s）", sheet, strings.Join(f.GetSheetList(), " / "))
		}
	}
	if _, _, cerr := excelize.CellNameToCoordinates(cell); cerr != nil {
		return "", "", rejectf("锚点 %q 不是单元格坐标（应为 A1 记法，如 B3 或 工作表!B3）", e.Anchor)
	}
	return sheet, cell, nil
}

// applyOneStyle 读那一格现有的样式，只覆盖被点名的属性，再写回样式号。
//
// 走 GetStyle（拿**整个**样式对象）而不是 GetCellStyle（只拿属性清单），是因为后者只发得出
// 已经写了的那些项——「这一格本来没写粗体」与「用户这次没点粗体」在它的返回值里是同一个缺席，
// 并档时就会把没点名的属性读成缺省值。
func applyOneStyle(f *excelize.File, p stylePlan) error {
	id, err := f.GetCellStyle(p.sheet, p.cell)
	if err != nil {
		return err
	}
	st, err := f.GetStyle(id)
	if err != nil {
		return err
	}
	// GetStyle 回来的是一份新对象，改它不碰别的格共用的那一份——但 Nil 的三枚子结构要自己起。
	if st.Font == nil {
		st.Font = &excelize.Font{}
	}
	if p.style.Bold != nil {
		st.Font.Bold = *p.style.Bold
	}
	if p.style.Italic != nil {
		st.Font.Italic = *p.style.Italic
	}
	if p.style.Underline != nil {
		u := strings.TrimSpace(*p.style.Underline)
		switch u {
		case "", "none":
			st.Font.Underline = ""
		case "single", "double":
			st.Font.Underline = u
		default:
			return rejectf("下划线只认 single／double／空（收到 %q）", u)
		}
	}
	if p.style.Family != nil {
		fam := strings.TrimSpace(*p.style.Family)
		if fam == "" {
			return rejectf("字体名不能是空串（要回工作簿缺省就别点这一项）")
		}
		st.Font.Family = fam
	}
	if p.style.Size != nil {
		if *p.style.Size <= 0 || *p.style.Size > 409 {
			return rejectf("字号要在 1 到 409 磅之间（收到 %v）", *p.style.Size)
		}
		st.Font.Size = *p.style.Size
	}
	if p.style.Color != nil {
		// 空串＝回工作簿缺省字色（与 fill 的空串同一口径：取消是一件事，不是「没给字段」）。
		c := strings.TrimSpace(*p.style.Color)
		if c == "" {
			st.Font.Color = ""
			st.Font.ColorIndexed = 0
			st.Font.ColorTheme = nil
			st.Font.ColorTint = 0
		} else {
			hex, cerr := normalizeStyleColor(c)
			if cerr != nil {
				return rejectf("字体色：%s", cerr)
			}
			st.Font.Color = hex
			// 显式色号必须盖掉**继承来的**主题色：这一路是读—改—存，GetStyle 回来的那件衣服
			// 常常带着 style 0 的 ColorTheme（本机实测：新建簿的缺省字体带 theme=1）。
			// 而主题色在两边都比 rgb 优先——包侧写色时 theme 胜出，读侧 colorOf 也先解 theme，
			// 于是「用户点了蓝、那格照样黑」会静默成立，且响应的 applied 里写着这一格。
			st.Font.ColorIndexed = 0
			st.Font.ColorTheme = nil
			st.Font.ColorTint = 0
		}
	}
	if p.style.Fill != nil {
		// 空串＝清除底色：把 Pattern 归 0（无填充）并把色值清空，留着 solid＋旧色就是「按了没生效」。
		trimmed := strings.TrimSpace(*p.style.Fill)
		if trimmed == "" {
			st.Fill = excelize.Fill{Pattern: 0}
		} else {
			hex, ferr := normalizeStyleColor(trimmed)
			if ferr != nil {
				return rejectf("底色：%s", ferr)
			}
			st.Fill = excelize.Fill{Type: "pattern", Pattern: 1, Color: []string{hex}}
		}
	}
	if p.style.HAlign != nil || p.style.VAlign != nil || p.style.Wrap != nil {
		if st.Alignment == nil {
			st.Alignment = &excelize.Alignment{}
		}
		if p.style.HAlign != nil {
			h := strings.TrimSpace(*p.style.HAlign)
			switch h {
			case "", "left", "center", "right", "justify", "distributed":
				st.Alignment.Horizontal = h
			default:
				return rejectf("水平对齐只认 left／center／right／justify／distributed／空（收到 %q）", h)
			}
		}
		if p.style.VAlign != nil {
			v := strings.TrimSpace(*p.style.VAlign)
			switch v {
			case "", "top", "center", "bottom", "justify", "distributed":
				st.Alignment.Vertical = v
			default:
				return rejectf("垂直对齐只认 top／center／bottom／justify／distributed／空（收到 %q）", v)
			}
		}
		if p.style.Wrap != nil {
			st.Alignment.WrapText = *p.style.Wrap
		}
	}
	if p.style.NumFmt != nil {
		code := strings.TrimSpace(*p.style.NumFmt)
		if code == "" {
			// 回常规：NumFmt=0 (General)，CustomNumFmt=nil。
			st.NumFmt = 0
			st.CustomNumFmt = nil
		} else {
			// 自定义格式串走 CustomNumFmt，excelize 的 NewStyle 会为它分配 numFmtId（>=164）。
			st.NumFmt = 0
			st.CustomNumFmt = &code
		}
	}
	if berr := applyBorderEdits(st, p.style); berr != nil {
		return berr
	}
	newID, nerr := f.NewStyle(st)
	if nerr != nil {
		return nerr
	}
	return f.SetCellStyle(p.sheet, p.cell, p.cell, newID)
}

// borderStyles 线型名 → xlsx 的 border style 序号，逐行抄 styles.go 的 borderCSS
// （那张表的下标就是 excelize 的 Border.Style，每行注释写的正是这一档的名字）。
//
// 写成可枚举的切片而不是 map：页面上那一排与测试都要按次序点名每一档，而 map 的遍历次序不固定。
// 抄错一档的症状是「用户点粗线、纸上画出细线」——那不当成「序号由人数」的事：
// styleedit_test.go 的 TestEveryBorderStyleRendersItsRow 逐档现写、现渲染、现比那句 CSS 的宽度与虚线型，
// 对不上就红，而不是留一份看着整齐的表。
var borderStyles = []struct {
	name string
	id   int
}{
	{"thin", 1},
	{"medium", 2},
	{"dashed", 3},
	{"dotted", 4},
	{"thick", 5},
	{"double", 6},
	{"hair", 7},
	{"mediumDashed", 8},
	{"dashDot", 9},
	{"mediumDashDot", 10},
	{"dashDotDot", 11},
	{"mediumDashDotDot", 12},
	{"slantDashDot", 13},
}

// borderSideNames 四条边的名字，与 excelize 的 Border.Type 逐字相同（它把 x:left/right/top/bottom
// 原样填进 Type）。次序就是页面上那四枚钮的次序。
var borderSideNames = []string{"top", "bottom", "left", "right"}

// borderPenColor 这一路写边框用的笔色：Excel 的边框没写颜色时是黑，读侧 colorOf 那一条也这么补。
// 页面这一版不给线色出口（见 15h 那一组那句说明），所以这里只有一个常量而不是第五枚字段。
const borderPenColor = "000000"

// borderStyleID 线型名 → 序号；不在册回 false（大小写与拼写都要逐字对上 borderStyles）。
func borderStyleID(name string) (int, bool) {
	for _, b := range borderStyles {
		if b.name == name {
			return b.id, true
		}
	}
	return 0, false
}

// BorderStyleIDs 这一路认得的线型名 → 落进文件的 border style 序号。
//
// 导出它而不是让外面的测试抄一份序号表：抄的那一份与这张表分叉时，测的是「两处抄得一样」而不是
// 「链走对了」。这张表自身的对错由本包那条 TestEveryBorderStyleRendersItsRow 钉（它比的是渲染宽度，
// 也就是 borderCSS 那一行真画出来的样子）。外面要钉的是**配对**——请求里那枚 border_top 落到哪条边、
// 落的又是哪一档线，只有现问这一份才量得到。
func BorderStyleIDs() map[string]int {
	out := make(map[string]int, len(borderStyles))
	for _, b := range borderStyles {
		out[b.name] = b.id
	}
	return out
}

// applyBorderEdits 四条边各按点名的线型改写：nil 的边一条不动，对角线永远原样留着。
//
// 对角线为什么必须留着：本包画不出它（styleLedger 里那笔 diagonal 账），但文件里它是一条真记录——
// 「点一下下边框」换掉整副衣服、顺手把斜线抹了，那是拿一条边框换掉一整件衣服，
// 与 applyOneStyle 那条读—改—存的第一条契约同一个错法。
func applyBorderEdits(st *excelize.Style, s CellStyle) error {
	want := map[string]*string{
		"top": s.BorderTop, "bottom": s.BorderBottom, "left": s.BorderLeft, "right": s.BorderRight,
	}
	for _, side := range borderSideNames {
		v := want[side]
		if v == nil {
			continue
		}
		name := strings.TrimSpace(*v)
		if name == "" || name == "none" {
			st.Border = withoutBorderSide(st.Border, side)
			continue
		}
		id, ok := borderStyleID(name)
		if !ok {
			var names []string
			for _, b := range borderStyles {
				names = append(names, b.name)
			}
			return rejectf("%s 边的线型只认 %s／none／空（收到 %q）",
				side, strings.Join(names, "／"), *v)
		}
		st.Border = withBorderSide(st.Border, side, id)
	}
	return nil
}

// withoutBorderSide 删掉这一边的记录（其余边与对角线原样）。
func withoutBorderSide(in []excelize.Border, side string) []excelize.Border {
	out := make([]excelize.Border, 0, len(in))
	for _, b := range in {
		if b.Type == side {
			continue
		}
		out = append(out, b)
	}
	return out
}

// withBorderSide 把这一边换成那一档线：先删旧记录再挂新的。
//
// OOXML 的 <border> 每边只有一条，而 excelize 的内存样式表按边归一（实测：同一边挂两条时
// 读回来是一条，后写的那条赢——台账 A3 那条"去掉这一步"的变异因此是等价体，八格引擎判据同判）。
// 显式去重留在这里不是因为不去就画出旧线，而是因为「后写赢」是库的当前行为而不是文件格式的契约：
// 让写出的那一份文件自己就只有一条，比依赖下一个读者怎么挑要稳。
func withBorderSide(in []excelize.Border, side string, styleID int) []excelize.Border {
	return append(withoutBorderSide(in, side), excelize.Border{Type: side, Style: styleID, Color: borderPenColor})
}

// normalizeStyleColor 收 #RRGGBB、RRGGBB 与 Excel 那串 AARRGGBB，落成 **6 位** hex。
//
// 为什么落 6 位而不是 Excel 文件里的 8 位 ARGB：excelize 写颜色一律过 getPaletteColor，
// 那枚函数只认 6 位——递 8 位不报错，直接落成 000000（本机实测：底色写 FFFFFF00 解回来是 000000）。
// 于是「用户点了黄色、文件里落下黑色」这一类损失是静默的。读本包的另一支 normHex 走的是同一口径
// （8 位就剥掉前两位），两边同一把尺子，写出去的颜色才读得回来。
//
// 拒在入口而不是照原样写进去：样式里的色号一旦不成形，落进 styles.xml 之后预览那一路解不出色值
// （记进 styleLedger 的 unresolvedColor），而页面上的色块照旧显示用户刚打的那串字——
// 两句都「看着对」，其实文件里是一枚谁也不认的颜色。
func normalizeStyleColor(in string) (string, error) {
	s := strings.TrimSpace(strings.TrimPrefix(in, "#"))
	if len(s) == 8 {
		s = s[2:] // AARRGGBB：丢掉 alpha，与本包读侧 normHex 同一条折法
	}
	if len(s) != 6 {
		return "", fmt.Errorf("色号应为 #RRGGBB（收到 %q）", in)
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return "", fmt.Errorf("色号应为 #RRGGBB（收到 %q）", in)
		}
	}
	return strings.ToUpper(s), nil
}
