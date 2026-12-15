package docxview

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// renderPara 一段。inCell=true 时段在表格格子里（不套标题字号，纸面外层已管）。
func (r *Reader) renderPara(out *strings.Builder, p *xnode, inCell bool) {
	ps := r.paraProps(p)
	cls := "dv-p"
	tag := "p"
	if !inCell && ps.outline >= 0 && ps.outline <= 6 {
		tag = "h" + fmt.Sprintf("%d", min(6, ps.outline+1))
		cls += " dv-h"
	}
	if ps.pageBreak {
		cls += " dv-break-before"
	}
	style := r.paraCSS(ps)
	out.WriteString("<" + tag + ` class="` + cls + `"`)
	if style != "" {
		out.WriteString(` style="` + esc(style) + `"`)
	}
	out.WriteString(">")
	if ps.numID != "" && ps.numID != "0" {
		out.WriteString(r.listMarker(ps))
	}
	var inner strings.Builder
	r.renderParaKids(&inner, p)
	txt := inner.String()
	if txt == "" {
		txt = "&nbsp;" // 空段要占一行，否则 Word 里的空行在预览里整片塌掉
	}
	out.WriteString(txt)
	out.WriteString("</" + tag + ">")
}

func (r *Reader) listMarker(ps paraStyle) string {
	if !r.numbering {
		return `<span class="dv-li">•&nbsp;</span>`
	}
	// 编号只按层级给一个稳的形状：真正的 numFmt/起始值要解 numbering.xml 的抽象编号链，
	// 那属于「把 docx 完整排版」而不是「预览写了什么」，按项目约定在提示条里点名这一处近似。
	if ps.numLvl%2 == 1 {
		return `<span class="dv-li">◦&nbsp;</span>`
	}
	return `<span class="dv-li">•&nbsp;</span>`
}

// renderParaKids 段落里混着 r / hyperlink / ins / smartTag：一律下钻找 r 与 drawing。
func (r *Reader) renderParaKids(out *strings.Builder, p *xnode) {
	for _, k := range p.kids {
		switch k.name {
		case "r":
			r.renderRun(out, k)
		case "hyperlink", "ins", "del", "smartTag", "sdt", "sdtContent", "fldSimple":
			if k.name == "fldSimple" && k.text != "" {
				r.addWords(k.text)
				out.WriteString(esc(k.text))
			}
			r.renderParaKids(out, k)
		case "bookmarkStart", "bookmarkEnd", "pPr", "proofErr":
			// 不画
		}
	}
}

// runStyle 一串 run 的直接格式。
type runStyle struct {
	bold, italic, underline, strike bool
	super, sub                      bool
	size                            float64 // px
	color, family, highlight, shade string
}

func (r *Reader) runProps(run *xnode) runStyle {
	rs := runStyle{}
	pr := child(run, "rPr")
	if pr == nil {
		return rs
	}
	rs.bold = truth(child(pr, "b")) || truth(child(pr, "bCs"))
	rs.italic = truth(child(pr, "i")) || truth(child(pr, "iCs"))
	rs.underline = truth(child(pr, "u"))
	rs.strike = truth(child(pr, "strike")) || truth(child(pr, "dstrike"))
	if va := child(pr, "vertAlign"); va != nil {
		switch strings.ToLower(attr(va, "val")) {
		case "superscript":
			rs.super = true
		case "subscript":
			rs.sub = true
		}
	}
	if sz := child(pr, "sz"); sz != nil {
		if v := num(sz, "val"); v > 0 {
			rs.size = halfPt2px(v)
		}
	}
	if c := child(pr, "color"); c != nil {
		rs.color = cssColor(attr(c, "val"))
	}
	if f := child(pr, "rFonts"); f != nil {
		for _, key := range []string{"eastAsia", "ascii", "hAnsi"} {
			if v := strings.TrimSpace(attr(f, key)); v != "" {
				rs.family = v
				break
			}
		}
	}
	if hl := child(pr, "highlight"); hl != nil {
		rs.highlight = highlightColor(attr(hl, "val"))
	}
	if shd := child(pr, "shd"); shd != nil {
		rs.shade = cssColor(attr(shd, "fill"))
	}
	return rs
}

func highlightColor(v string) string {
	m := map[string]string{
		"yellow": "#ffff00", "green": "#00ff00", "cyan": "#00ffff", "magenta": "#ff00ff",
		"blue": "#0000ff", "red": "#ff0000", "darkBlue": "#00008b", "darkCyan": "#008b8b",
		"darkGreen": "#006400", "darkMagenta": "#8b008b", "darkRed": "#8b0000",
		"darkYellow": "#808000", "darkGray": "#a9a9a9", "lightGray": "#d3d3d3",
		"black": "#000000", "white": "#ffffff",
	}
	return m[v]
}

func runCSS(rs runStyle) string {
	var s []string
	if rs.bold {
		s = append(s, "font-weight:700")
	}
	if rs.italic {
		s = append(s, "font-style:italic")
	}
	if rs.underline && rs.strike {
		s = append(s, "text-decoration:underline line-through")
	} else if rs.underline {
		s = append(s, "text-decoration:underline")
	} else if rs.strike {
		s = append(s, "text-decoration:line-through")
	}
	if rs.size > 0 {
		s = append(s, fmt.Sprintf("font-size:%.1fpx", rs.size))
	}
	if rs.color != "" {
		s = append(s, "color:"+rs.color)
	}
	if rs.family != "" {
		s = append(s, "font-family:"+esc(rs.family))
	}
	if rs.highlight != "" {
		s = append(s, "background:"+rs.highlight)
	} else if rs.shade != "" {
		s = append(s, "background:"+rs.shade)
	}
	if rs.super {
		s = append(s, "vertical-align:super;font-size:0.75em")
	}
	if rs.sub {
		s = append(s, "vertical-align:sub;font-size:0.75em")
	}
	return strings.Join(s, ";")
}

func (r *Reader) renderRun(out *strings.Builder, run *xnode) {
	rs := r.runProps(run)
	css := runCSS(rs)
	var body strings.Builder
	for _, k := range run.kids {
		switch k.name {
		case "t":
			r.addWords(k.text)
			body.WriteString(esc(k.text))
		case "tab":
			body.WriteString(`<span class="dv-tab">&nbsp;&nbsp;&nbsp;&nbsp;</span>`)
		case "br", "cr":
			if strings.EqualFold(attr(k, "type"), "page") {
				body.WriteString(`<span class="dv-page-break"></span>`)
			} else {
				body.WriteString("<br>")
			}
		case "noBreakHyphen":
			body.WriteString("-")
		case "softHyphen":
			body.WriteString("&shy;")
		case "drawing", "pict", "object":
			r.renderImage(&body, k)
		case "rPr", "instrText", "fldChar":
			// 域代码与格式节点不画
		default:
			if k.text != "" {
				r.addWords(k.text)
				body.WriteString(esc(k.text))
			}
		}
	}
	if body.Len() == 0 {
		return
	}
	if css != "" {
		out.WriteString(`<span style="` + esc(css) + `">`)
	}
	out.WriteString(body.String())
	if css != "" {
		out.WriteString("</span>")
	}
}

func (r *Reader) addWords(s string) {
	r.words += utf8.RuneCountInString(s)
}

func (r *Reader) renderImage(out *strings.Builder, host *xnode) {
	var rid string
	if blip := descendant(host, "blip"); blip != nil {
		rid = attr(blip, "embed")
	}
	if rid == "" {
		blip := descendant(host, "imagedata")
		if blip != nil {
			rid = attr(blip, "id")
		}
	}
	uri := r.images.uri(rid)
	if uri == "" {
		return // 图片没内联：提示条由 zip/imageBank 那两处记，这里不画破图占位
	}
	// 尺寸从 wp:extent（EMU）读，1px = 9525 EMU；没有就交给 CSS 的 max-width 兜底。
	var w, h float64
	if ext := descendant(host, "extent"); ext != nil {
		w = num(ext, "cx") / 9525
		h = num(ext, "cy") / 9525
	}
	style := "max-width:100%;height:auto"
	if w > 0 && h > 0 {
		style = fmt.Sprintf("width:%.1fpx;height:%.1fpx;max-width:100%%;object-fit:contain", w, h)
	}
	out.WriteString(`<img class="dv-img" alt="" style="` + esc(style) + `" src="` + uri + `">`)
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
