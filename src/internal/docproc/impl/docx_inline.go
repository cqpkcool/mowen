package impl

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
)

// inline 一个内联片段的样式与文本。
type inline struct {
	text        string
	bold        bool
	italic      bool
	underline   bool
	strike      bool
	mono        bool
	superscript bool
}

// inlineRuns 渲染一个段落里的全部内联内容。
//
// 关键一步是合并相邻同样式片段：Word 会因为拼写检查、rsid、格式边界
// 把「重要」两个字切成十几个 <w:r>。逐 run 加粗会产出 **重****要** 这种
// 在 Markdown 里渲染成碎片的垃圾，必须先并段再加标记。
func (r *docxRenderer) inlineRuns(p *ooxml.Node) string {
	var segs []inline
	for _, c := range p.Children {
		segs = r.collect(c, segs)
	}
	return renderSegments(mergeInline(segs))
}

// collect 递归收内联片段：run 直接产出，容器类（超链接、内容控件、插入修订）进子树。
func (r *docxRenderer) collect(n *ooxml.Node, segs []inline) []inline {
	switch n.Local {
	case "r":
		return append(segs, r.runInline(n)...)
	case "hyperlink":
		// 链接内层单独渲染成一段文本再包 [..](..)，不能直接并进外层片段：
		// 并进来会让链接前后的普通文字被一起吃进方括号。
		var inner []inline
		for _, c := range n.Children {
			inner = r.collect(c, inner)
		}
		text := strings.TrimSpace(renderSegments(mergeInline(inner)))
		if text == "" {
			return segs
		}
		// 文档内跳转的链接带的是 w:anchor（书签名），**没有** r:id：
		// 只认 r:id 的话，目录、交叉引用、图表标题这类内部链接会全部退化成纯文字，
		// 而且除了一行 warning 之外没有任何征兆。
		if anchor := n.Attr("anchor"); anchor != "" {
			return append(segs, inline{text: fmt.Sprintf("[%s](#%s)", text, anchor)})
		}
		return r.appendLink(text, n.Attr("id"), segs)
	case "sdt", "smartTag", "ins", "fldSimple", "oMath", "customXml", "dir", "bdo", "rubyBase":
		// ins（修订插入）里的内容按正常文本收；被删的走 del 分支，见下方 warning。
		return r.renderInner(n, segs)
	case "del":
		r.doc.warn("段落里有一段被标记删除的修订内容（w:del），已丢弃不并入 Markdown")
		return segs
	case "br":
		return append(segs, inline{text: "\n"})
	case "tab":
		return append(segs, inline{text: "\t"})
	case "noBreakHyphen":
		return append(segs, inline{text: "-"})
	case "softHyphen":
		return segs
	case "drawing", "pict", "object":
		return append(segs, r.imageInline(n)...)
	case "footnoteReference":
		id := n.Attr("id")
		if id == "" {
			return segs
		}
		return append(segs, inline{text: fmt.Sprintf("[^%s]", id)})
	case "endnoteReference":
		id := n.Attr("id")
		if id == "" {
			return segs
		}
		return append(segs, inline{text: fmt.Sprintf("[^^%s]", id)})
	default:
		return r.renderInner(n, segs)
	}
}

// renderInner 把子节点收进同一个片段序列（超链接与内容控件的内层都走这里）。
func (r *docxRenderer) renderInner(n *ooxml.Node, segs []inline) []inline {
	for _, c := range n.Children {
		segs = r.collect(c, segs)
	}
	return segs
}

// runInline 一个 <w:r> → 若干片段（文本、换行、制表、图片都可能出现在同一个 run 里）。
func (r *docxRenderer) runInline(run *ooxml.Node) []inline {
	rPr := run.FirstChild("rPr")
	st := styleOf(rPr)
	var out []inline
	for _, c := range run.Children {
		switch c.Local {
		case "t":
			if c.Text == "" {
				continue
			}
			s := st
			s.text = c.Text
			out = append(out, s)
		case "br":
			out = append(out, inline{text: "\n"})
		case "tab":
			out = append(out, inline{text: "\t"})
		case "drawing", "pict", "object":
			out = append(out, r.imageInline(c)...)
		case "rPr":
			continue
		default:
			if strings.TrimSpace(c.Text) != "" {
				s := st
				s.text = c.Text
				out = append(out, s)
			}
		}
	}
	return out
}

// styleOf 从 rPr 读出强调样式。<w:b/> 可能写成 <w:b w:val="0"/>，那是**关闭**加粗，
// 只判在不在会让取消过加粗的文字重新变粗。
func styleOf(rPr *ooxml.Node) inline {
	var st inline
	if rPr == nil {
		return st
	}
	on := func(local string) bool {
		n := rPr.FirstChild(local)
		if n == nil {
			return false
		}
		v := strings.ToLower(strings.TrimSpace(n.Attr("val")))
		return v == "" || v == "1" || v == "true" || v == "single"
	}
	st.bold = on("b")
	st.italic = on("i")
	st.strike = on("strike")
	st.underline = on("u")
	// 等宽判据：字符样式名里带 code/monospace，或显式设了等宽字体。
	// 只认 Consolas 一种字体名不够，中文文档常用「新宋体/Fira Code」当代码字体。
	if rs := rPr.FirstChild("rStyle"); rs != nil {
		v := strings.ToLower(rs.Attr("val"))
		st.mono = strings.Contains(v, "code") || strings.Contains(v, "mono")
	}
	if !st.mono {
		if f := rPr.FirstChild("rFonts"); f != nil {
			a := strings.ToLower(f.Attr("ascii"))
			st.mono = a == "consolas" || a == "courier new" || a == "fira code" || a == "monospace"
		}
	}
	if v := rPr.FirstChild("vertAlign"); v != nil {
		st.superscript = v.Attr("val") == "superscript"
	}
	return st
}

// imageInline 一张图 → ![…](…)。目标从 a:blip 的 r:embed 经关系表换成 word/media/… 的真实路径。
//
// 抽不抽文件由 AssetDir 决定：不抽时也必须产出一枚占位引用并记 warning，
// 因为「图不见了」和「图还没抽出来」对用户是两个结论。
func (r *docxRenderer) imageInline(n *ooxml.Node) []inline {
	blip := findDescLocal(n, "blip")
	if blip == nil {
		return nil
	}
	rid := blip.Attr("embed")
	if rid == "" {
		rid = blip.Attr("link")
	}
	name := "image"
	if dp := findDescLocal(n, "docPr"); dp != nil {
		if v := dp.Attr("name"); v != "" {
			name = v
		}
	}
	target := r.doc.rels.URL(rid)
	if target == "" {
		r.doc.warn("图片 %s 的关系（rId=%s）在关系表里找不到，Markdown 只留占位", name, rid)
		return []inline{{text: fmt.Sprintf("![%s](未取到图片)", name)}}
	}
	inZip := resolveWordPath(target)
	if r.opt.AssetDir == "" {
		return []inline{{text: fmt.Sprintf("![%s](%s)", name, filepath.ToSlash(inZip))}}
	}
	data, ok := r.arc.Data(inZip)
	if !ok {
		r.doc.warn("图片 part %s 在包里不存在", inZip)
		return []inline{{text: fmt.Sprintf("![%s](%s)", name, filepath.ToSlash(inZip))}}
	}
	out := filepath.Join(r.opt.AssetDir, filepath.Base(inZip))
	if err := os.MkdirAll(r.opt.AssetDir, 0o755); err != nil {
		r.doc.warn("建媒体目录失败：%v", err)
		return []inline{{text: fmt.Sprintf("![%s](%s)", name, filepath.ToSlash(inZip))}}
	}
	if err := os.WriteFile(out, data, 0o644); err != nil {
		r.doc.warn("写出媒体 %s 失败：%v", out, err)
		return []inline{{text: fmt.Sprintf("![%s](%s)", name, filepath.ToSlash(inZip))}}
	}
	rel := filepath.ToSlash(out)
	r.media = append(r.media, rel)
	return []inline{{text: fmt.Sprintf("![%s](%s)", name, rel)}}
}

// resolveWordPath 把关系表里的相对目标折成包内路径。
// 目标可能写成 "../media/image1.png" 或 "/word/media/image1.png" 或 "media/image1.png"，
// 三种都在真实文件里出现过；不折 ../ 的话查包必查不到。
func resolveWordPath(target string) string {
	t := strings.ReplaceAll(filepath.ToSlash(target), `\`, "/")
	t = strings.TrimPrefix(t, "/")
	if strings.HasPrefix(t, "word/") {
		return t
	}
	base := "word/"
	for strings.HasPrefix(t, "../") {
		t = t[3:]
		if idx := strings.LastIndex(strings.TrimSuffix(base, "/"), "/"); idx >= 0 {
			base = base[:idx+1]
		}
	}
	if strings.HasPrefix(t, "http://") || strings.HasPrefix(t, "https://") || strings.HasPrefix(t, "mailto:") {
		return t
	}
	return base + t
}

func findDescLocal(n *ooxml.Node, local string) *ooxml.Node {
	var found *ooxml.Node
	n.Walk(func(c *ooxml.Node) bool {
		if found != nil {
			return false
		}
		if c.Local == local {
			found = c
			return false
		}
		return true
	})
	return found
}

// appendLink 外部超链接：目标取自关系表。
//
// 只有 TargetMode="External" 的关系才是能点出去的地址；指向包内 part 的关系（书签、
// 嵌入对象）拼成 URL 会让 Markdown 里出现一条谁都打不开的链接，宁可只留文字并记 warning。
func (r *docxRenderer) appendLink(text, rid string, segs []inline) []inline {
	url, mode := r.doc.rels.Target(rid)
	if url == "" || mode != "External" {
		r.doc.warn("超链接 %s 没有外部目标（rId=%s，关系模式 %q），只保留链接文字", text, rid, mode)
		return append(segs, inline{text: text})
	}
	return append(segs, inline{text: fmt.Sprintf("[%s](%s)", text, url)})
}

// mergeInline 合并相邻同样式片段。
func mergeInline(segs []inline) []inline {
	var out []inline
	for _, s := range segs {
		if s.text == "" {
			continue
		}
		if n := len(out); n > 0 && sameStyle(out[n-1], s) {
			out[n-1].text += s.text
			continue
		}
		out = append(out, s)
	}
	return out
}

func sameStyle(a, b inline) bool {
	return a.bold == b.bold && a.italic == b.italic && a.underline == b.underline &&
		a.strike == b.strike && a.mono == b.mono && a.superscript == b.superscript
}

// renderSegments 给每段加 Markdown 标记。
//
// 首尾空白必须挪到标记**外面**：`**重要 **` 在 CommonMark 里不成强调，
// 而 Word 段落里「词后面跟一个空格」是常态——不挪的话十篇里能有八篇的加粗失效。
func renderSegments(segs []inline) string {
	var b strings.Builder
	for _, s := range segs {
		lead, body, trail := splitWhitespace(s.text)
		if body == "" {
			b.WriteString(s.text)
			continue
		}
		b.WriteString(lead)
		body = wrapEmphasis(body, s)
		b.WriteString(body)
		b.WriteString(trail)
	}
	return b.String()
}

func wrapEmphasis(body string, s inline) string {
	if s.mono {
		body = "`" + body + "`"
	}
	if s.superscript {
		body = "^" + body
	}
	switch {
	case s.bold && s.italic:
		body = "***" + body + "***"
	case s.bold:
		body = "**" + body + "**"
	case s.italic:
		body = "*" + body + "*"
	}
	if s.strike {
		body = "~~" + body + "~~"
	}
	if s.underline {
		body = "<u>" + body + "</u>"
	}
	return body
}

func splitWhitespace(s string) (lead, body, trail string) {
	i, j := 0, len(s)
	for i < j && isSpaceByte(s[i]) {
		i++
	}
	for j > i && isSpaceByte(s[j-1]) {
		j--
	}
	return s[:i], s[i:j], s[j:]
}

func isSpaceByte(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}
