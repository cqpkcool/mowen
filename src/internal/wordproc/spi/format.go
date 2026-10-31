// 版式量值类型：字符、段落、页面三族的可选项。
//
// 每个字段都是指针——nil 表示「这一项不动」，而不是「把它设为零值」。
// 这条区分是这一层存在的理由：Word 的格式是继承链（文档默认值 → 样式 → 直接格式），
// 「不设」与「设为 0」在文件里是两个形状（前者干脆不写那个元素，后者写 w:val="0"），
// 合并成零值就会让一次「只改字号」的操作顺手把行距、缩进全刷成 0。
//
// 合法域与记法逐族标注了出处（wordcraft 的那份真实现），改这些值要一起改判据。
package spi

// Align 段落对齐。justify 在文件里叫 both——写 "justify" 的 docx  Word 不认。
// 出处：wordcraft crates/docx/src/write/props.rs:150 align_val()。
type Align string

const (
	AlignLeft       Align = "left"
	AlignCenter     Align = "center"
	AlignRight      Align = "right"
	AlignJustify    Align = "both"
	AlignDistribute Align = "distribute"
)

// ValidAlign 判定对齐名。工具层收的是字符串，模型会写 "justify"；
// 与其把它悄悄丢掉，不如当场拒——丢掉的那条会显示成「改了但没变」。
func ValidAlign(a string) bool {
	switch Align(a) {
	case AlignLeft, AlignCenter, AlignRight, AlignJustify, AlignDistribute:
		return true
	}
	return false
}

// Underline 下划线线型。记法取自 w:u/@w:val。
// 出处：wordcraft crates/doc/src/props.rs:102（11 枚，DoubleWave 写作 wavyDouble）。
type Underline string

const (
	UnderlineNone       Underline = "none"
	UnderlineSingle     Underline = "single"
	UnderlineWords      Underline = "words"
	UnderlineDouble     Underline = "double"
	UnderlineThick      Underline = "thick"
	UnderlineDotted     Underline = "dotted"
	UnderlineDash       Underline = "dash"
	UnderlineDotDash    Underline = "dotDash"
	UnderlineDotDotDash Underline = "dotDotDash"
	UnderlineWave       Underline = "wave"
	UnderlineDoubleWave Underline = "wavyDouble"
)

func ValidUnderline(u string) bool {
	switch Underline(u) {
	case UnderlineNone, UnderlineSingle, UnderlineWords, UnderlineDouble, UnderlineThick,
		UnderlineDotted, UnderlineDash, UnderlineDotDash, UnderlineDotDotDash,
		UnderlineWave, UnderlineDoubleWave:
		return true
	}
	return false
}

// Highlight 突出底色。这一族只有 22 枚固定色，不接受任意十六进制——
// Word 的高亮就是查表，写个 #123456 进去整份文档会被判损坏。
// 记法与色值出处：wordcraft crates/doc/src/props.rs:141/182/204（17 枚枚举 → OOXML 记法与屏幕色各一张表）。
type Highlight string

const (
	HiNone        Highlight = "none"
	HiYellow      Highlight = "yellow"
	HiBrightGreen Highlight = "green"
	HiTurquoise   Highlight = "cyan"
	HiPink        Highlight = "magenta"
	HiBlue        Highlight = "blue"
	HiRed         Highlight = "red"
	HiDarkBlue    Highlight = "darkBlue"
	HiTeal        Highlight = "darkCyan"
	HiGreen       Highlight = "darkGreen"
	HiViolet      Highlight = "darkMagenta"
	HiDarkRed     Highlight = "darkRed"
	HiDarkYellow  Highlight = "darkYellow"
	HiGray50      Highlight = "darkGray"
	HiGray25      Highlight = "lightGray"
	HiBlack       Highlight = "black"
	HiWhite       Highlight = "white"
)

// HighlightRGB 高亮名 → 屏幕色（预览侧画它的时候要用，Word 自己那张表与之一致）。
func HighlightRGB(h string) (uint32, bool) {
	switch Highlight(h) {
	case HiYellow:
		return 0xFFFF00, true
	case HiBrightGreen:
		return 0x00FF00, true
	case HiTurquoise:
		return 0x00FFFF, true
	case HiPink:
		return 0xFF00FF, true
	case HiBlue:
		return 0x0000FF, true
	case HiRed:
		return 0xFF0000, true
	case HiDarkBlue:
		return 0x000080, true
	case HiTeal:
		return 0x008080, true
	case HiGreen:
		return 0x008000, true
	case HiViolet:
		return 0x800080, true
	case HiDarkRed:
		return 0x800000, true
	case HiDarkYellow:
		return 0x808000, true
	case HiGray50:
		return 0x808080, true
	case HiGray25:
		return 0xC0C0C0, true
	case HiBlack:
		return 0x000000, true
	case HiWhite:
		return 0xFFFFFF, true
	}
	return 0, false
}

func ValidHighlight(h string) bool {
	_, ok := HighlightRGB(h)
	return ok || Highlight(h) == HiNone
}

// VertAlign 上/下标。出处：wordcraft crates/docx/src/write/props.rs:98。
type VertAlign string

const (
	VertBaseline    VertAlign = "baseline"
	VertSuperscript VertAlign = "superscript"
	VertSubscript   VertAlign = "subscript"
)

func ValidVertAlign(v string) bool {
	switch VertAlign(v) {
	case VertBaseline, VertSuperscript, VertSubscript:
		return true
	}
	return false
}

// 行距三态。auto 的值是「每 1/240 磅一行」的倍数（240＝单倍），
// atLeast/exact 的值是 twips——同一个属性换个 rule 就换个单位，这是文件层最坑的一处。
// 出处：wordcraft crates/docx/src/write/props.rs:307。
const (
	LineRuleAuto    = "auto"
	LineRuleAtLeast = "atLeast"
	LineRuleExact   = "exact"
)

// LineSpacing 行距。Rule 决定 Value 的读法：
// auto → Value 是倍数（1.5 倍就写 1.5）；atLeast/exact → Value 是磅。
type LineSpacing struct {
	Rule  string
	Value float64
}

// ValidLineRule 行距规则名。这三枚之外的一律非法：w:lineRule 是枚举，
// 写个 "fixed" 进去 Word 会当这条 spacing 没写——数值照旧存在却整个不生效。
func ValidLineRule(r string) bool {
	switch r {
	case LineRuleAuto, LineRuleAtLeast, LineRuleExact:
		return true
	}
	return false
}

// 合法域：倍数 0.06…132，固定值 0.7…1584 磅。出处同上（Multiple/Exactly 的 clamp）。
func (l LineSpacing) Normalized() LineSpacing {
	switch l.Rule {
	case LineRuleAtLeast:
		return LineSpacing{LineRuleAtLeast, clampSpacingPt(l.Value)}
	case LineRuleExact:
		v := l.Value
		if v < 0.7 {
			v = 0.7
		}
		return LineSpacing{LineRuleExact, ClampPt(v, maxBoxPt)}
	}
	v := Finite(l.Value)
	if v < 0.06 {
		v = 0.06
	}
	if v > 132 {
		v = 132
	}
	return LineSpacing{LineRuleAuto, v}
}

func clampSpacingPt(v float64) float64 {
	if v < 0 {
		v = -v // atLeast 在写侧取绝对值：负数在这里没有意义，Word 会当没写
	}
	return ClampPt(v, maxBoxPt)
}

// CharPatch 一次字符格式改动的可选项集。
//
// Font 与 FontEastAsia 必须分开设：中文字形走 eastAsia 那枚，
// 只写 ascii 的话中文一律还是默认宋体——用户看到的「设了字号没变字体」就是这个。
// 出处：wordcraft crates/docx/src/write/props.rs:29-40（rFonts 的 ascii/hAnsi/eastAsia/cs 四枚）。
type CharPatch struct {
	Font         *string  // 西文与「同族」字形（ascii+hAnsi 一起写）
	FontEastAsia *string  // 中日韩字形
	SizePt       *float64 // 字号（磅，1…1638）
	Bold         *bool
	Italic       *bool
	Strike       *bool
	Underline    *string // Underline 记法
	Color        *string // RRGGBB 或 "auto"
	Highlight    *string // Highlight 记法（固定表，非任意色）
	VertAlign    *string // 上/下标
	Caps         *bool
	SmallCaps    *bool
	Hidden       *bool
	SpacingPt    *float64 // 字符间距（磅，±1584）
	ScalePct     *float64 // 字符缩放（%，1…600）
	KernPt       *float64 //  kerning 起算字号（磅，0…1638；0＝关）
}

// Empty 一个字段都没动。调用方据此拒绝空操作，而不是写出一份「改过了」的空 pPr/rPr。
func (p CharPatch) Empty() bool {
	return p.Font == nil && p.FontEastAsia == nil && p.SizePt == nil && p.Bold == nil &&
		p.Italic == nil && p.Strike == nil && p.Underline == nil && p.Color == nil &&
		p.Highlight == nil && p.VertAlign == nil && p.Caps == nil && p.SmallCaps == nil &&
		p.Hidden == nil && p.SpacingPt == nil && p.ScalePct == nil && p.KernPt == nil
}

// ParaPatch 一次段落格式改动的可选项集。
//
// 缩进有两套单位：磅（*Pt）与「字符」（*Chars，1 字符＝当前字号的一字宽）。
// 中文文档的「首行缩进 2 字符」只能用后者——写成磅的话换个字号就不对齐，
// 而 Word 里那个「2 字符」的按钮写的就是 firstLineChars="200"。
// 出处：wordcraft crates/docx/src/write/props.rs:336。
type ParaPatch struct {
	StyleID           *string // pStyle：套用（或改指）某个段落样式
	Align             *string // Align 记法
	Line              *LineSpacing
	SpaceBeforePt     *float64
	SpaceAfterPt      *float64
	IndentLeftPt      *float64
	IndentRightPt     *float64
	IndentFirstPt     *float64 // 正＝首行缩进，负＝悬挂缩进（写出来是 w:hanging）
	IndentLeftChars   *float64
	IndentRightChars  *float64
	IndentFirstChars  *float64 // 正＝首行缩进几字符，负＝悬挂
	KeepNext          *bool
	KeepLines         *bool
	WidowControl      *bool
	PageBreakBefore   *bool
	OutlineLevel      *int  // 0…8；9＝升为正文文本（清掉级别）
	Kinsoku           *bool // 中文禁则标点（按行首/行尾禁则断行）
	WordWrap          *bool // 中文与西文混排时是否可在中文字符间断行
	SnapToGrid        *bool // 对齐到文档网格
	ContextualSpacing *bool // 同样式相邻段之间不叠加段后距
	// 段落边框四边（w:pBdr 的 top/bottom/left/right）。**只读**：写侧不产这一族、
	// 格式 API 也没有对应的旋钮（wordParaFields 里没有它们）。它们住在这里而不是另开一份结构，
	// 是因为「样式链 + 直接格式」的叠层只有一条路——OverlayPara，而中文模板的页眉底线
	// 恰恰写在 header 那枚样式的 pBdr 上（段自己一个字都没写），不走叠层就永远读不到。
	BorderTop    *Border
	BorderBottom *Border
	BorderLeft   *Border
	BorderRight  *Border
}

func (p ParaPatch) Empty() bool {
	// 四边边框**不进**这条判据，尽管它们确实是 ParaPatch 的字段。
	// 理由是 Empty() 的唯一用途：写侧拿它决定「这枚补丁有没有点名东西，要不要拒」。
	// 段落边框没有发射器（paraSlots 不产 w:pBdr），把只点边框的补丁判成「非空」，
	// 它就会穿过校验、在发射器里摊成零枚 slot——回执说「已应用」而文件一个字节没动，
	// 正是本文件顶部那条「什么都没改的 pPr」禁令。判成空则明确回一句「没东西可改」。
	return p.StyleID == nil && p.Align == nil && p.Line == nil && p.SpaceBeforePt == nil &&
		p.SpaceAfterPt == nil && p.IndentLeftPt == nil && p.IndentRightPt == nil &&
		p.IndentFirstPt == nil && p.IndentLeftChars == nil && p.IndentRightChars == nil &&
		p.IndentFirstChars == nil && p.KeepNext == nil && p.KeepLines == nil &&
		p.WidowControl == nil && p.PageBreakBefore == nil && p.OutlineLevel == nil &&
		p.Kinsoku == nil && p.WordWrap == nil && p.SnapToGrid == nil && p.ContextualSpacing == nil
}

// PagePatch 一次页面设置（一节的全部可选项）。
//
// 页面量全是磅：调用方不要自己乘 20。装订线与页眉页脚距离属于同一枚 w:pgMar，
// 所以它们和四边距一起写——分开写会产出两个 pgMar，Word 只认第一个。
// 元素与属性顺序出处：wordcraft crates/docx/src/write/story.rs:1250（pgMar 的七枚属性）。
type PagePatch struct {
	PageWPt            *float64
	PageHPt            *float64
	Landscape          *bool
	MarginTopPt        *float64
	MarginRightPt      *float64
	MarginBottomPt     *float64
	MarginLeftPt       *float64
	GutterPt           *float64
	HeaderPt           *float64
	FooterPt           *float64
	ColumnCount        *int // 1…45
	ColumnSpacePt      *float64
	ColumnSep          *bool
	DocGridType        *string // default/lines/linesAndChars/snapToChars
	DocGridLinePitchPt *float64
	DocGridCharSpace   *int // 1/4096 磅，整数记法
	PageNumStart       *int
	PageNumFmt         *string
	SectionStart       *string // nextPage/continuous/evenPage/oddPage/nextColumn
	VerticalAlign      *string // top/center/bottom（整页垂直对齐）
	TitlePage          *bool   // 首页不同
}

func (p PagePatch) Empty() bool {
	return p.PageWPt == nil && p.PageHPt == nil && p.Landscape == nil && p.MarginTopPt == nil &&
		p.MarginRightPt == nil && p.MarginBottomPt == nil && p.MarginLeftPt == nil &&
		p.GutterPt == nil && p.HeaderPt == nil && p.FooterPt == nil && p.ColumnCount == nil &&
		p.ColumnSpacePt == nil && p.ColumnSep == nil && p.DocGridType == nil &&
		p.DocGridLinePitchPt == nil && p.DocGridCharSpace == nil && p.PageNumStart == nil &&
		p.PageNumFmt == nil && p.SectionStart == nil && p.VerticalAlign == nil && p.TitlePage == nil
}

// 页面起始与页码格式的合法域。出处：wordcraft crates/docx/src/write/story.rs:1235 与 crates/doc/src/section.rs:158。
func ValidSectionStart(s string) bool {
	switch s {
	case "nextPage", "continuous", "evenPage", "oddPage", "nextColumn":
		return true
	}
	return false
}

// ValidPageNumFmt 页码格式名。OOXML 的 ST_ListFormatType 有五十多枚
// （wordcraft crates/doc/src/section.rs:158 那张表），这里只收 Word
// 「页码编号格式」下拉里真给用户的七枚——收下别的就等于允许模型写出 Word 画不出来的格式。
func ValidPageNumFmt(s string) bool {
	switch s {
	case "decimal", "upperRoman", "lowerRoman", "upperLetter", "lowerLetter", "chineseCounting", "none":
		return true
	}
	return false
}

func ValidDocGridType(s string) bool {
	switch s {
	case "default", "lines", "linesAndChars", "snapToChars":
		return true
	}
	return false
}

func ValidPageVAlign(s string) bool {
	switch s {
	case "top", "center", "bottom":
		return true
	}
	return false
}

// StyleDef 一条命名样式（styles.xml 的 w:style）。
//
// BasedOn 为空表示挂在文档默认值上；Next 决定回车后落到哪条样式。
// 改样式是「一次改整篇」的那条路——比逐段刷格式便宜得多，也危险得多，
// 所以它必须显式给样式 id，不接受「作用于所有段落」这种写法。
type StyleDef struct {
	ID      string
	Name    string
	BasedOn string
	Next    string
	IsPara  bool // true＝段落样式（w:type="paragraph"），false＝字符样式
	Para    ParaPatch
	Char    CharPatch
}

// 常用纸张（磅）。这些数字是纸张本身，不是页面设置里唯一被写下的那一面：
// 横向时由实现交换长宽并补 w:orient="landscape"，与 Word 的产出一致。
const (
	PageA4W, PageA4H         = 595.28, 841.89
	PageLetterW, PageLetterH = 612, 792
	PageLegalW, PageLegalH   = 612, 1008
	PageB5W, PageB5H         = 498.9, 708.7
	Page16KW, Page16KH       = 744.09, 1051.18 // B 级 16K（263×372mm），国内公文稿纸常用
)

// ──── 合并（overlay）────────────────────────────────────────────────────────
//
// 为什么这里必须有一个 merge：读回来的「现有版式」和「要改的版式」是同一个稀疏形状
// （*T，nil＝没意见），所以「只改行距」这件事在模型层就是一次字段级覆盖，
// 而不是重写整枚属性集。
//
// 后果落在文件层：OOXML 把多枚属性打包进同一枚元素的多个属性上
// （w:spacing 的 before/after/line/lineRule、w:ind 的六枚、w:rFonts 的四枚、
// w:pgMar 的七枚），发射器只能整枚重写。不先 overlay 就重写，等于把「这枚元素里
// 我没点名的那些属性」当没写处理——用户只想改行距，段前段后距顺手就没了。
//
// 合并完仍空的补丁（*Empty()）必须由调用方拒掉：发射器会为它产出一枚「什么都没改」
// 的 pPr/rPr/sectPr，文件字节变了而版式没变，这种改动在 diff 和 Word 里都看不见。

// OverlayChar 把 patch 里非 nil 的字段顶到 base 上，其余原样留着。
// 越界在这里就收敛掉：发射器不该再去猜一个 NaN 字号。
func OverlayChar(base, patch CharPatch) CharPatch {
	out := base
	if patch.Font != nil {
		out.Font = patch.Font
	}
	if patch.FontEastAsia != nil {
		out.FontEastAsia = patch.FontEastAsia
	}
	if patch.SizePt != nil {
		v := FontSizePt(*patch.SizePt)
		out.SizePt = &v
	}
	overlayBool(&out.Bold, patch.Bold)
	overlayBool(&out.Italic, patch.Italic)
	overlayBool(&out.Strike, patch.Strike)
	overlayBool(&out.Caps, patch.Caps)
	overlayBool(&out.SmallCaps, patch.SmallCaps)
	overlayBool(&out.Hidden, patch.Hidden)
	if patch.Underline != nil {
		out.Underline = patch.Underline
	}
	if patch.Color != nil {
		out.Color = patch.Color
	}
	if patch.Highlight != nil {
		out.Highlight = patch.Highlight
	}
	if patch.VertAlign != nil {
		out.VertAlign = patch.VertAlign
	}
	if patch.SpacingPt != nil {
		v := BoxPt(*patch.SpacingPt)
		out.SpacingPt = &v
	}
	if patch.ScalePct != nil {
		v := Finite(*patch.ScalePct)
		if v < 1 {
			v = 1
		}
		if v > 600 {
			v = 600
		}
		out.ScalePct = &v
	}
	if patch.KernPt != nil {
		// 合法域 0…1638：0 是「关掉 kerning」，所以这里绝不能像字号那样夹到最小 1 磅。
		// 出处：wordcraft crates/docx/src/write/props.rs:69（k.clamp(0.0, 1638.0)）。
		v := ClampPt(*patch.KernPt, 1638)
		if v < 0 {
			v = 0
		}
		out.KernPt = &v
	}
	return out
}

// OverlayPara 同上，外加缩进的那条互斥：磅与「字符」两套单位同时在场时，
// Word 会两个都写（w:firstLine 与 w:firstLineChars 并存），但读侧以 *Chars 为准，
// 于是老那套数值就成了隐形冲突。patch 点名了哪一套，就把另一套的同名槽清空。
func OverlayPara(base, patch ParaPatch) ParaPatch {
	out := base
	if patch.StyleID != nil {
		out.StyleID = patch.StyleID
	}
	if patch.Align != nil {
		out.Align = patch.Align
	}
	if patch.Line != nil {
		l := patch.Line.Normalized()
		out.Line = &l
	}
	overlayMeasure(&out.SpaceBeforePt, patch.SpaceBeforePt)
	overlayMeasure(&out.SpaceAfterPt, patch.SpaceAfterPt)
	overlayMeasure(&out.IndentLeftPt, patch.IndentLeftPt)
	overlayMeasure(&out.IndentRightPt, patch.IndentRightPt)
	overlayMeasure(&out.IndentFirstPt, patch.IndentFirstPt)
	overlayMeasure(&out.IndentLeftChars, patch.IndentLeftChars)
	overlayMeasure(&out.IndentRightChars, patch.IndentRightChars)
	overlayMeasure(&out.IndentFirstChars, patch.IndentFirstChars)
	overlayBool(&out.KeepNext, patch.KeepNext)
	overlayBool(&out.KeepLines, patch.KeepLines)
	overlayBool(&out.WidowControl, patch.WidowControl)
	overlayBool(&out.PageBreakBefore, patch.PageBreakBefore)
	overlayBool(&out.Kinsoku, patch.Kinsoku)
	overlayBool(&out.WordWrap, patch.WordWrap)
	overlayBool(&out.SnapToGrid, patch.SnapToGrid)
	overlayBool(&out.ContextualSpacing, patch.ContextualSpacing)
	overlayBorder(&out.BorderTop, patch.BorderTop)
	overlayBorder(&out.BorderBottom, patch.BorderBottom)
	overlayBorder(&out.BorderLeft, patch.BorderLeft)
	overlayBorder(&out.BorderRight, patch.BorderRight)
	if patch.OutlineLevel != nil {
		v := *patch.OutlineLevel
		if v < 0 {
			v = 0
		}
		if v > 9 {
			v = 9 // 9＝正文文本，即把级别清掉而不是夹紧成 8 级标题
		}
		out.OutlineLevel = &v
	}
	clearRivalIndent(&out, patch)
	return out
}

// clearRivalIndent 只在 patch 真的点了其中一套时才清空另一套。
// patch 没提缩进时，base 里两套并存的历史文件保持原样——那不是我这次改出来的冲突。
func clearRivalIndent(out *ParaPatch, patch ParaPatch) {
	if patch.IndentLeftPt != nil {
		out.IndentLeftChars = nil
	} else if patch.IndentLeftChars != nil {
		out.IndentLeftPt = nil
	}
	if patch.IndentRightPt != nil {
		out.IndentRightChars = nil
	} else if patch.IndentRightChars != nil {
		out.IndentRightPt = nil
	}
	if patch.IndentFirstPt != nil {
		out.IndentFirstChars = nil
	} else if patch.IndentFirstChars != nil {
		out.IndentFirstPt = nil
	}
}

// OverlayPage 只做字段覆盖。纸张长宽与 landscape 的配合留给写侧算：
// landscape 是个「姿态」而不是一对尺寸，只有尺寸被点名的 patch 不该顺手改姿态。
func OverlayPage(base, patch PagePatch) PagePatch {
	out := base
	overlayMeasure(&out.PageWPt, patch.PageWPt)
	overlayMeasure(&out.PageHPt, patch.PageHPt)
	overlayBool(&out.Landscape, patch.Landscape)
	overlayMeasure(&out.MarginTopPt, patch.MarginTopPt)
	overlayMeasure(&out.MarginRightPt, patch.MarginRightPt)
	overlayMeasure(&out.MarginBottomPt, patch.MarginBottomPt)
	overlayMeasure(&out.MarginLeftPt, patch.MarginLeftPt)
	overlayMeasure(&out.GutterPt, patch.GutterPt)
	overlayMeasure(&out.HeaderPt, patch.HeaderPt)
	overlayMeasure(&out.FooterPt, patch.FooterPt)
	overlayMeasure(&out.ColumnSpacePt, patch.ColumnSpacePt)
	overlayMeasure(&out.DocGridLinePitchPt, patch.DocGridLinePitchPt)
	overlayBool(&out.ColumnSep, patch.ColumnSep)
	overlayBool(&out.TitlePage, patch.TitlePage)
	if patch.ColumnCount != nil {
		v := *patch.ColumnCount
		if v < 1 {
			v = 1
		}
		if v > 45 {
			v = 45 // OOXML 的列数上限，出处：wordcraft crates/docx/src/write/story.rs:1289
		}
		out.ColumnCount = &v
	}
	if patch.DocGridCharSpace != nil {
		v := *patch.DocGridCharSpace
		if v < 0 {
			v = 0
		}
		out.DocGridCharSpace = &v
	}
	if patch.PageNumStart != nil {
		v := *patch.PageNumStart
		if v < 1 {
			v = 1
		}
		out.PageNumStart = &v
	}
	if patch.PageNumFmt != nil {
		out.PageNumFmt = patch.PageNumFmt
	}
	if patch.SectionStart != nil {
		out.SectionStart = patch.SectionStart
	}
	if patch.VerticalAlign != nil {
		out.VerticalAlign = patch.VerticalAlign
	}
	if patch.DocGridType != nil {
		out.DocGridType = patch.DocGridType
	}
	return out
}

// overlayBool / overlayMeasure：patch 非 nil 才顶掉目标。
// 夹紧不在这里做——磅值的合法域由发射器按 OOXML 元素各自的上限算（同一枚磅值
// 在页宽上是 36…14400，在段前距上是「非负」），模型层猜不到该用哪一条。
func overlayBool(dst **bool, src *bool) {
	if src != nil {
		*dst = src
	}
}

func overlayMeasure(dst **float64, src *float64) {
	if src != nil {
		*dst = src
	}
}

// overlayBorder 段落边框的一条边：patch 点了这一边（哪怕点的是 w:val="none"）才盖掉 base。
// 「点到了才盖」是这一族的关键：段自己没写 pBdr 时，页眉那条线还得从 header 样式里下来。
func overlayBorder(dst **Border, src *Border) {
	if src != nil {
		*dst = src
	}
}
