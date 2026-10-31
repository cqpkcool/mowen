package impl

// 域（field）这一族只管一件事：目录（TOC）的**边界**。
//
// 我们不重算任何域——页码用的是文件里那份缓存结果（那是另一格账），指令文本也不执行。
// 但有一件 Word 的显示事实必须跟着边界走：目录条目带着 Hyperlink 那枚字符样式，
// 而 Word 画它们时把这一层摘掉了（不蓝、不下划线）。摘与不摘的判据是「这个 run 在不在
// 一枚 TOC 域里、且它在 w:hyperlink 名下」，所以这里要的只是域的字节区间。
//
// 出处：wordcraft crates/docx/src/read/mod.rs:394-406 的 unstyle_toc_links，
// 那句注释写明了它是在 Word for Windows 里量出来的，不是推测。
// 本仓另有一张对拍的基准图（那份中文文档第 2 页的 Word 截图）：目录八条全是黑字无下划线，
// 而页眉里那枚真超链接照旧蓝——同一份文件里两枚 run 吃的是同一条字符样式，
// 于是「摘不摘」只能由「在不在目录域里」来判。

import (
	"bytes"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/wml"
)

// styleNameHyperlink Word 内置那枚超链接字符样式的 w:name。
//
// 认 name 不认 id，这一处与 wordcraft 不同（它那句判据比的是 styleId：
// `c.style.as_deref() == Some("Hyperlink")`，read/mod.rs:402）。差别有实测根据：
// 基准图那份中文文档里这条样式的 id 是 "a6"、name 才是 "Hyperlink"，
// 按 id 判一次也不会触发，而 Word 截图里目录条目确实是黑色无下划线。
// id 是模板自己起的，name 才是 Word 认的那个。
const styleNameHyperlink = "Hyperlink"

// fieldRange 一枚复合域从 w:fldChar begin 到配对 end 的字节区间（两端都含）。
type fieldRange struct{ start, end int64 }

// has 一个偏移落不落在这枚域里。
func (r fieldRange) has(off int64) bool { return off >= r.start && off <= r.end }

// tocFieldRanges 走一遍元素序列，收出所有指令以 TOC 开头的域。
//
// 收的是边界而不是就地判：目录域的 begin 在第一段、end 在最后一段，跨整段目录；
// 而条目里还嵌着 PAGEREF 那种子域（它的 begin/instrText/end 整条都在 TOC 区间里）。
// 栈管嵌套——begin 压一层、end 弹一层，指令文本只往栈顶那一层记，
// 于是子域的 PAGEREF 不会污染父域的 TOC 判据。配不上 end（文件坏了）就不收那一层，不猜。
func tocFieldRanges(d *document) []fieldRange {
	type frame struct {
		start int64
		instr strings.Builder
	}
	var (
		out   []fieldRange
		stack []*frame
	)
	for _, e := range d.elems {
		switch e.Local {
		case "fldChar":
			switch wml.AttrsOf(d.raw, e).Get("fldCharType") {
			case "begin":
				stack = append(stack, &frame{start: e.Start})
			case "end":
				if len(stack) == 0 {
					continue
				}
				f := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if isTOCInstr(f.instr.String()) {
					out = append(out, fieldRange{start: f.start, end: e.End})
				}
			}
		case "instrText":
			if len(stack) > 0 {
				stack[len(stack)-1].instr.WriteString(elemInnerText(d.raw, e))
			}
		case "fldSimple":
			// 简式域：指令直接挂在属性上，整枚元素就是它的边界。
			if isTOCInstr(wml.AttrsOf(d.raw, e).Get("instr")) {
				out = append(out, fieldRange{start: e.Start, end: e.End})
			}
		}
	}
	return out
}

// elemInnerText 一枚元素的文字内容：起始标签之后、结束标签之前。
//
// 结束标签要从右往左找第一个 '<' 剪掉——Word 会把一条指令拆成好几段 w:instrText
// （中间那段常是 <w:instrText xml:space="preserve"> </w:instrText>），
// 不剪的话拼接结果里会夹进 "</w:instrText>TOC"，第一个词就不再是 TOC 了。
func elemInnerText(raw []byte, e ooxml.Element) string {
	s := raw[e.Open:e.End]
	if i := bytes.LastIndexByte(s, '<'); i >= 0 {
		s = s[:i]
	}
	return ooxml.UnescapeXMLText(string(s))
}

// isTOCInstr 一条域指令是不是目录。出处：wordcraft read/mod.rs:446——只看第一个词，认大小写。
func isTOCInstr(instr string) bool {
	f := strings.Fields(instr)
	return len(f) > 0 && strings.EqualFold(f[0], "TOC")
}

// inFieldRange 偏移落不落进这些域里的任意一枚。
func inFieldRange(ranges []fieldRange, off int64) bool {
	for _, r := range ranges {
		if r.has(off) {
			return true
		}
	}
	return false
}

// runCharStyle 这个 run 该套哪枚字符样式——文件写的那一枚，除非它是目录条目里的超链接。
//
// 三条同时成立才摘（与 Word 的显示对齐，判据出处见本文件顶部）：
//  1. run 落在某枚 TOC 域里；
//  2. 它挂在 w:hyperlink 名下——目录条目里也有不带链接的字（那条 3 与 4 之间的点线由域自己管），
//     域外、别的样式下、或直接格式下的超链接都照旧保留样子；
//  3. 那枚字符样式的 w:name 就是内置的 Hyperlink（逐字比较，理由见 styleNameHyperlink）。
//
// 摘的是「样式」这一层，不是链接本身：这一层的链接能不能点由 Href 那一路判，两处不相干。
//
// 第 2 条为什么不复用 objectsReader.hrefOf：那一位按产品的协议白名单发话，
// 而**文档内锚点**它故意回空串（预览里不画内跳）——目录条目恰恰全是锚点链接
// （w:hyperlink w:anchor="_Toc…"，没有 r:id），拿它当判据这条规则一次也不会触发。
// Word 这里只看「run 在不在一枚链接容器里」，与那个目标能不能点出去无关。
func runCharStyle(d *document, ss *styleSheet, toc []fieldRange, tr ooxml.TextRun, rPr *wml.Node) string {
	id := charStyleOf(d.raw, rPr)
	if id == "" || !inFieldRange(toc, tr.Start) {
		return id
	}
	n := d.index[tr.Start]
	if n == nil || n.Ancestor("hyperlink") == nil {
		return id
	}
	if ss.styleName(id) != styleNameHyperlink {
		return id
	}
	return ""
}
