package wml

// 属性写侧：把（合并后的）补丁发射成 OOXML 元素。
//
// 两条规定这层形状的硬事实，出处都标在对应函数上：
//
//  1. **发射哪几枚**看 patch，**发射成什么值**看 merged。
//     patch 没点名的属性一枚都不写——写了就是一份「读回来再写回去」的直接格式，
//     它会把样式链上的继承全部压平，用户改一行距结果整段版式被钉死。
//  2. **打包元素整枚重写**。w:spacing / w:ind / w:rFonts / w:pgMar / w:cols / w:docGrid
//     一枚元素装多枚属性，而落地时同名旧元素是被整枚顶掉的（见 mergeSlots），
//     所以它的每一个属性都必须带上 merged 里的现值——只带新改的那一枚，
//     其余属性就跟着旧元素一起消失了。
//
// 布尔开关一律写成显式的 `<x/>` 或 `<x w:val="0"/>`（见 toggleSlots）：
// 省略是「继承样式」，那不等于「关掉」。

import (
	"strconv"

	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// slotBag 攒一次发射要落的子元素，同名只留最后一枚。
//
// 为什么必须去重：mergeSlots 是「替换第一个同名子元素」，两枚同 local 的 Slot
// 会把第一枚替换上去、第二枚再插入一份——而 OOXML 里同一属性出现两次时 Word 只认第一枚，
// 用户看到的正是「设了没生效」。打包元素（w:spacing 这类）本来就该只有一枚。
type slotBag struct {
	by    map[string]Slot
	order []string
}

func newBag() *slotBag { return &slotBag{by: map[string]Slot{}} }

func (b *slotBag) add(local, xml string) {
	if _, dup := b.by[local]; !dup {
		b.order = append(b.order, local)
	}
	b.by[local] = Slot{Local: local, XML: xml}
}

// addToggle 收下 toggleSlots 的产出（nil 时它什么都不加）。
func (b *slotBag) addToggle(prefix, local string, v *bool) {
	for _, s := range toggleSlots(prefix, local, v) {
		b.add(s.Local, s.XML)
	}
}

func (b *slotBag) slots() []Slot {
	out := make([]Slot, 0, len(b.order))
	for _, l := range b.order {
		out = append(out, b.by[l])
	}
	return out
}

// ──── 数值字面值 ────

func tws(pt float64) string { return strconv.FormatInt(spi.TwipsOf(pt), 10) }
func hps(pt float64) string { return strconv.FormatInt(spi.HalfPointsOf(pt), 10) }
func ivs(i int64) string    { return strconv.FormatInt(i, 10) }

// szAttr 字号字面值：半磅整数，最小 2（即 1 磅）。
// 出处：wordcraft crates/docx/src/write/props.rs:74 的 half()——clamp 到 1…1638 磅后再 .max(2)。
func szAttr(pt float64) string {
	h := spi.HalfPointsOf(pt)
	if h < 2 {
		h = 2
	}
	return ivs(h)
}

// charUnitAttr 「百分之几字符」的整数记法。
// 出处：wordcraft crates/docx/src/write/props.rs:336 的 hundredths()：先夹紧再乘 100 四舍五入。
func charUnitAttr(chars float64) string {
	return ivs(int64(spi.RoundF(spi.ClampPt(chars, 1584.0) * 100)))
}

// ──── 字符属性（CT_RPr）────

// charSlots 发射一枚 w:rPr 的内容。
//
// b/bCs、i/iCs、sz/szCs 成对写：Word 自己就是这么产出，而复杂文种（含中文的某些排法）
// 读的是 Cs 那一枚。只写单数的话，同一段里换个文种就掉回样式字号——
// 这是 wordcraft 把两者拆成两个字段的原因（props.rs:29-40 与 74-79），我们只有一个模型字段，
// 所以在这里显式补齐成对的那一半，并如实记在这儿。
func CharSlots(prefix string, patch, merged spi.CharPatch) []Slot {
	b := newBag()
	if patch.Font != nil || patch.FontEastAsia != nil {
		var a [][2]string
		if merged.Font != nil {
			// ascii 与 hAnsi 同值：hAnsi 只管高 ANSI 文种，分开写就会中西文两套字形。
			a = append(a, [2]string{"ascii", *merged.Font}, [2]string{"hAnsi", *merged.Font})
		}
		if merged.FontEastAsia != nil {
			a = append(a, [2]string{"eastAsia", *merged.FontEastAsia})
		}
		if len(a) > 0 {
			b.add("rFonts", El(prefix, "rFonts", a...))
		}
	}
	b.addToggle(prefix, "b", patch.Bold)
	b.addToggle(prefix, "bCs", patch.Bold)
	b.addToggle(prefix, "i", patch.Italic)
	b.addToggle(prefix, "iCs", patch.Italic)
	b.addToggle(prefix, "caps", patch.Caps)
	b.addToggle(prefix, "smallCaps", patch.SmallCaps)
	b.addToggle(prefix, "strike", patch.Strike)
	b.addToggle(prefix, "vanish", patch.Hidden)
	if patch.SizePt != nil {
		v := szAttr(*merged.SizePt)
		b.add("sz", El(prefix, "sz", [2]string{"val", v}))
		b.add("szCs", El(prefix, "szCs", [2]string{"val", v}))
	}
	if patch.Underline != nil {
		b.add("u", El(prefix, "u", [2]string{"val", *merged.Underline}))
	}
	if patch.Color != nil {
		b.add("color", El(prefix, "color", [2]string{"val", *merged.Color}))
	}
	if patch.Highlight != nil {
		b.add("highlight", El(prefix, "highlight", [2]string{"val", *merged.Highlight}))
	}
	if patch.VertAlign != nil {
		b.add("vertAlign", El(prefix, "vertAlign", [2]string{"val", *merged.VertAlign}))
	}
	if patch.SpacingPt != nil {
		b.add("spacing", El(prefix, "spacing", [2]string{"val", tws(*merged.SpacingPt)}))
	}
	if patch.ScalePct != nil {
		// 整数字面值：wordcraft 在 props.rs:65 走的是 n(round(clamp(1,600)))，夹紧已由 overlay 做完。
		b.add("w", El(prefix, "w", [2]string{"val", ivs(int64(spi.RoundF(*merged.ScalePct)))}))
	}
	if patch.KernPt != nil {
		b.add("kern", El(prefix, "kern", [2]string{"val", hps(*merged.KernPt)}))
	}
	return b.slots()
}

// ──── 段落属性（CT_PPrBase）────

func ParaSlots(prefix string, patch, merged spi.ParaPatch) []Slot {
	b := newBag()
	if patch.StyleID != nil {
		b.add("pStyle", El(prefix, "pStyle", [2]string{"val", *merged.StyleID}))
	}
	b.addToggle(prefix, "keepNext", patch.KeepNext)
	b.addToggle(prefix, "keepLines", patch.KeepLines)
	b.addToggle(prefix, "pageBreakBefore", patch.PageBreakBefore)
	b.addToggle(prefix, "widowControl", patch.WidowControl)
	b.addToggle(prefix, "kinsoku", patch.Kinsoku)
	b.addToggle(prefix, "wordWrap", patch.WordWrap)
	b.addToggle(prefix, "snapToGrid", patch.SnapToGrid)
	b.addToggle(prefix, "contextualSpacing", patch.ContextualSpacing)
	if patch.Line != nil || patch.SpaceBeforePt != nil || patch.SpaceAfterPt != nil {
		b.add("spacing", spacingXML(prefix, merged))
	}
	if anyIndent(patch) {
		b.add("ind", indXML(prefix, merged))
	}
	if patch.Align != nil {
		b.add("jc", El(prefix, "jc", [2]string{"val", *merged.Align}))
	}
	if patch.OutlineLevel != nil {
		b.add("outlineLvl", El(prefix, "outlineLvl", [2]string{"val", ivs(int64(*merged.OutlineLevel))}))
	}
	return b.slots()
}

// spacingXML 整枚 w:spacing。属性顺序：before、after、line、lineRule。
// 出处：wordcraft crates/docx/src/write/props.rs:304-326（那枚 Vec 的 push 顺序）。
func spacingXML(prefix string, p spi.ParaPatch) string {
	var a [][2]string
	if p.SpaceBeforePt != nil {
		a = append(a, [2]string{"before", tws(nonNeg(*p.SpaceBeforePt))})
	}
	if p.SpaceAfterPt != nil {
		a = append(a, [2]string{"after", tws(nonNeg(*p.SpaceAfterPt))})
	}
	if p.Line != nil {
		l := p.Line.Normalized()
		switch l.Rule {
		case spi.LineRuleExact, spi.LineRuleAtLeast:
			a = append(a, [2]string{"line", tws(absF(l.Value))})
		default:
			a = append(a, [2]string{"line", ivs(int64(spi.RoundF(l.Value * 240)))})
		}
		a = append(a, [2]string{"lineRule", l.Rule})
	}
	return El(prefix, "spacing", a...)
}

// indXML 整枚 w:ind。属性顺序与字面值形状出处：wordcraft crates/docx/src/write/props.rs:334-355：
// 先 *Chars 后磅值（同一根轴上两套单位都写时，Word 以 *Chars 为准），
// 而 firstLine 那一根轴按符号换名——负数写成 w:hanging / w:hangingChars，不是写个负值。
func indXML(prefix string, p spi.ParaPatch) string {
	var a [][2]string
	if p.IndentLeftChars != nil {
		a = append(a, [2]string{"leftChars", charUnitAttr(*p.IndentLeftChars)})
	}
	if p.IndentLeftPt != nil {
		a = append(a, [2]string{"left", tws(*p.IndentLeftPt)})
	}
	if p.IndentRightChars != nil {
		a = append(a, [2]string{"rightChars", charUnitAttr(*p.IndentRightChars)})
	}
	if p.IndentRightPt != nil {
		a = append(a, [2]string{"right", tws(*p.IndentRightPt)})
	}
	if v := p.IndentFirstChars; v != nil {
		name := "firstLineChars"
		if *v < 0 {
			name = "hangingChars"
		}
		a = append(a, [2]string{name, charUnitAttr(absF(*v))})
	}
	if v := p.IndentFirstPt; v != nil {
		name := "firstLine"
		if *v < 0 {
			name = "hanging"
		}
		a = append(a, [2]string{name, tws(absF(*v))})
	}
	return El(prefix, "ind", a...)
}

func anyIndent(p spi.ParaPatch) bool {
	return p.IndentLeftPt != nil || p.IndentRightPt != nil || p.IndentFirstPt != nil ||
		p.IndentLeftChars != nil || p.IndentRightChars != nil || p.IndentFirstChars != nil
}

// ──── 节属性（CT_SectPr）────

// pageSlots 发射一枚 w:sectPr 的内容。
//
// 页面尺寸的来源是 merged 的长宽加 landscape：只点名 landscape 的补丁（「这节改横向」）
// 会把长宽对调后再写 orient——Word 认的是「宽大于高 + orient=landscape」这一对，
// 只写 orient 不调尺寸的文件，Word 里看着还是竖的。
func PageSlots(prefix string, patch, merged spi.PagePatch) []Slot {
	b := newBag()
	if patch.PageWPt != nil || patch.PageHPt != nil || patch.Landscape != nil {
		w, h, land := pageDims(merged)
		a := [][2]string{{"w", tws(w)}, {"h", tws(h)}}
		if land {
			a = append(a, [2]string{"orient", "landscape"})
		}
		b.add("pgSz", El(prefix, "pgSz", a...))
	}
	if anyMargin(patch) {
		b.add("pgMar", marginXML(prefix, merged))
	}
	if patch.SectionStart != nil {
		b.add("type", El(prefix, "type", [2]string{"val", *merged.SectionStart}))
	}
	if patch.PageNumStart != nil || patch.PageNumFmt != nil {
		// 属性顺序 fmt 在前、start 在后，出处：wordcraft crates/docx/src/write/story.rs:1281。
		var a [][2]string
		if merged.PageNumFmt != nil {
			a = append(a, [2]string{"fmt", *merged.PageNumFmt})
		}
		if merged.PageNumStart != nil {
			a = append(a, [2]string{"start", ivs(int64(*merged.PageNumStart))})
		}
		b.add("pgNumType", El(prefix, "pgNumType", a...))
	}
	if patch.ColumnCount != nil || patch.ColumnSpacePt != nil || patch.ColumnSep != nil {
		// space 在前、num 在后，出处同上 story.rs:1289；sep 只在要分隔线时写 "1"。
		var a [][2]string
		if merged.ColumnSpacePt != nil {
			a = append(a, [2]string{"space", tws(nonNeg(*merged.ColumnSpacePt))})
		}
		if merged.ColumnCount != nil {
			a = append(a, [2]string{"num", ivs(int64(*merged.ColumnCount))})
		}
		if merged.ColumnSep != nil && *merged.ColumnSep {
			a = append(a, [2]string{"sep", "1"})
		}
		b.add("cols", El(prefix, "cols", a...))
	}
	if patch.VerticalAlign != nil {
		b.add("vAlign", El(prefix, "vAlign", [2]string{"val", *merged.VerticalAlign}))
	}
	if patch.TitlePage != nil {
		b.addToggle(prefix, "titlePg", patch.TitlePage)
	}
	if patch.DocGridType != nil || patch.DocGridLinePitchPt != nil || patch.DocGridCharSpace != nil {
		// type 在最前、charSpace 只在非 0 时写，出处同上 story.rs:1324。
		var a [][2]string
		if merged.DocGridType != nil {
			a = append(a, [2]string{"type", *merged.DocGridType})
		}
		if merged.DocGridLinePitchPt != nil {
			a = append(a, [2]string{"linePitch", tws(nonNeg(*merged.DocGridLinePitchPt))})
		}
		if c := merged.DocGridCharSpace; c != nil && *c != 0 {
			a = append(a, [2]string{"charSpace", ivs(int64(*c))})
		}
		b.add("docGrid", El(prefix, "docGrid", a...))
	}
	return b.slots()
}

// pageDims 按 merged 算出发射用的页宽页高与是否横向（磅，夹紧到 36…14400）。
func pageDims(p spi.PagePatch) (w, h float64, landscape bool) {
	if p.PageWPt != nil {
		w = *p.PageWPt
	}
	if p.PageHPt != nil {
		h = *p.PageHPt
	}
	landscape = p.Landscape != nil && *p.Landscape
	if landscape && w > 0 && h > 0 && w < h {
		w, h = h, w // 姿态与尺寸必须一起转，否则 Word 里还是竖页
	}
	return clampPageDim(w), clampPageDim(h), landscape
}

// clampPageDim 页宽页高的合法域。出处：wordcraft crates/docx/src/write/story.rs:1242
// ——clamp(36.0, MAX_LEN_PT)。零与负数都夹到 36 磅（半英寸），
// 因为 0 宽的一页在 OOXML 里是合法数值却没有可读形状，Word 会显示成空白页。
func clampPageDim(pt float64) float64 {
	v := spi.ClampPt(pt, spi.MaxLenPt)
	if v < 36 {
		return 36
	}
	return v
}

func marginXML(prefix string, p spi.PagePatch) string {
	// 属性顺序 top,right,bottom,left,header,footer,gutter。
	// 出处：wordcraft crates/docx/src/write/story.rs:1250（那七枚 push 的顺序）。
	// XML 属性本身无序，但顺序固定下来才能把「写进去的字节」做成可比对的判据。
	var a [][2]string
	add := func(name string, v *float64, clampNonNeg bool) {
		if v == nil {
			return
		}
		x := *v
		if clampNonNeg {
			x = nonNeg(x)
		}
		a = append(a, [2]string{name, tws(x)})
	}
	add("top", p.MarginTopPt, false)
	add("right", p.MarginRightPt, true)
	add("bottom", p.MarginBottomPt, false)
	add("left", p.MarginLeftPt, true)
	add("header", p.HeaderPt, true)
	add("footer", p.FooterPt, true)
	add("gutter", p.GutterPt, true)
	return El(prefix, "pgMar", a...)
}

func anyMargin(p spi.PagePatch) bool {
	return p.MarginTopPt != nil || p.MarginRightPt != nil || p.MarginBottomPt != nil ||
		p.MarginLeftPt != nil || p.GutterPt != nil || p.HeaderPt != nil || p.FooterPt != nil
}

func nonNeg(v float64) float64 {
	if v < 0 {
		return 0
	}
	return v
}

func absF(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
