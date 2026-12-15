package docxview

import (
	"fmt"
	"strings"
)

// renderTable 一张表：逐行逐格，格内再套 renderPara。
// 合并单元格只按 gridSpan 画 colspan（vMerge 的纵向合并不复刻——那要把跨行的格结构重排，
// 属于完整排版；这里在提示条里点名这一处近似，预览仍能看到每一格里写了什么）。
func (r *Reader) renderTable(out *strings.Builder, tbl *xnode) {
	var merged bool
	out.WriteString(`<table class="dv-tbl"><tbody>`)
	for _, tr := range children(tbl, "tr") {
		out.WriteString("<tr>")
		for _, tc := range children(tr, "tc") {
			cs := 1
			if pr := child(tc, "tcPr"); pr != nil {
				if gs := child(pr, "gridSpan"); gs != nil {
					if v := int(num(gs, "val")); v > 1 {
						cs = v
					}
				}
				if vm := child(pr, "vMerge"); vm != nil {
					merged = true
				}
			}
			out.WriteString(`<td class="dv-td"`)
			if cs > 1 {
				out.WriteString(fmt.Sprintf(` colspan="%d"`, cs))
			}
			out.WriteString(">")
			paras := children(tc, "p")
			if len(paras) == 0 {
				out.WriteString("&nbsp;")
			}
			for _, p := range paras {
				r.renderPara(out, p, true)
			}
			out.WriteString("</td>")
		}
		out.WriteString("</tr>")
	}
	out.WriteString("</tbody></table>")
	if merged {
		r.warns = appendOnce(r.warns, "表格里有纵向合并单元格，预览按独立格展示（文字不丢，形状与 Word 不完全一致）")
	}
}

func appendOnce(xs []string, s string) []string {
	for _, x := range xs {
		if x == s {
			return xs
		}
	}
	return append(xs, s)
}
