package spi

// 补丁合法域检查：把「值写不进 OOXML」的那些字段在落地之前挑出来。
//
// 为什么不在发射器里静默丢掉：非法记法（比如把对齐写成 "justify"）在 Word 里的表现是
// 「这条属性当没写」——文件保存成功、工具回报成功、用户看见没变。
// 那种三头都对上的错没法追，所以这里当场给出原因，让它进 Report.Skipped。
//
// 为什么住在契约层而不是某一族里：这些合法域是补丁类型自己的性质（"这组字段能不能发得出去"），
// 而补丁有两族读者——直接格式那一族（impl）与样式编辑那一族（styleedit）。
// 留在 impl 里，styleedit 要么反向 import impl（成环），要么抄第二份判据（必然漂移）。

import (
	"strconv"
	"strings"
)

func CharPatchProblems(p CharPatch) []string {
	var out []string
	if p.Font != nil && strings.TrimSpace(*p.Font) == "" {
		out = append(out, "font 是空串")
	}
	if p.FontEastAsia != nil && strings.TrimSpace(*p.FontEastAsia) == "" {
		out = append(out, "fontEastAsia 是空串")
	}
	if p.Underline != nil && !ValidUnderline(*p.Underline) {
		out = append(out, "underline="+strconv.Quote(*p.Underline))
	}
	if p.Highlight != nil && !ValidHighlight(*p.Highlight) {
		out = append(out, "highlight="+strconv.Quote(*p.Highlight))
	}
	if p.VertAlign != nil && !ValidVertAlign(*p.VertAlign) {
		out = append(out, "vertAlign="+strconv.Quote(*p.VertAlign))
	}
	if p.Color != nil && !IsColorVal(*p.Color) {
		out = append(out, "color="+strconv.Quote(*p.Color)+"（只认 auto 或 6 位十六进制）")
	}
	return out
}

func ParaPatchProblems(p ParaPatch) []string {
	var out []string
	if p.StyleID != nil && strings.TrimSpace(*p.StyleID) == "" {
		out = append(out, "styleId 是空串")
	}
	if p.Align != nil && !ValidAlign(*p.Align) {
		out = append(out, "align="+strconv.Quote(*p.Align)+
			"（两端对齐在文件里叫 both，写 justify 的 docx Word 不认）")
	}
	if p.Line != nil {
		if !ValidLineRule(p.Line.Rule) {
			out = append(out, "lineRule="+strconv.Quote(p.Line.Rule)+
				"（只有 auto/atLeast/exact 三种）")
		}
		// 数值这一档单独判：w:line 换了 rule 就换个单位，而 0 在两种单位下都是「这一行没有高度」。
		// 发射器那边有钳位（倍数 0.06…132、固定值取绝对值），钳完照样是能打开的文件，
		// 所以只有在这里拒才拦得住「设了没生效」。
		if p.Line.Value <= 0 {
			out = append(out, "lineValue="+strconv.FormatFloat(p.Line.Value, 'f', -1, 64)+
				"（必须是正数：auto 档是倍数、atLeast/exact 档是磅；0 会把行高压没）")
		}
	}
	return out
}

func PagePatchProblems(p PagePatch) []string {
	var out []string
	if p.SectionStart != nil && !ValidSectionStart(*p.SectionStart) {
		out = append(out, "sectionStart="+strconv.Quote(*p.SectionStart))
	}
	if p.PageNumFmt != nil && !ValidPageNumFmt(*p.PageNumFmt) {
		out = append(out, "pageNumFmt="+strconv.Quote(*p.PageNumFmt))
	}
	if p.DocGridType != nil && !ValidDocGridType(*p.DocGridType) {
		out = append(out, "docGridType="+strconv.Quote(*p.DocGridType))
	}
	if p.VerticalAlign != nil && !ValidPageVAlign(*p.VerticalAlign) {
		out = append(out, "verticalAlign="+strconv.Quote(*p.VerticalAlign))
	}
	return out
}

// IsColorVal 颜色只认两种写法：auto 或 RRGGBB。
// 出处：wordcraft crates/docx/src/write/props.rs:57-60（TextColor::Auto→"auto"，Rgb→hex()）。
func IsColorVal(s string) bool {
	if s == "auto" {
		return true
	}
	if len(s) != 6 {
		return false
	}
	return strings.IndexFunc(s, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F')
	}) < 0
}
