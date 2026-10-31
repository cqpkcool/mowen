package ooxml

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"strconv"
	"strings"
)

// Element 一个 XML 元素在原始字节里的位置。
//
// Start/End 覆盖整元素（含起止标签）；Open 是起始标签结束处的偏移，
// 要补属性（例如 xml:space="preserve"）只能改 [Start, Open) 那一段。
type Element struct {
	URI   string
	Local string
	Start int64
	Open  int64
	End   int64
}

// TextRun 一个文本节点（docx 的 <w:t>、pptx 的 <a:t>）。
//
// 内容区间是 [Open, TextEnd)：Open 紧跟起始标签，TextEnd 就是结束标签的起点。
// 定点改写只替换这一段字节，起始标签与兄弟节点一个字节都不动。
type TextRun struct {
	Element
	Text    string // 转义还原后的形状，模型看到的
	TextEnd int64
}

// frame 一对尚未配平的起止标签。
type frame struct {
	uri, local string
	start      int64
	open       int64
}

// isTextable 由调用方给出的判定：某个 local 名是不是承载文本的元素。
type isTextable func(local string) bool

// Scan 线性扫一遍 part，产出全部元素与文本节点（按文档顺序）。
//
// 偏移从哪来：Decoder.InputOffset() 给的是**刚读完的那个 token 之后**的位置，
// 所以每个 token 的起点只能取「上一个 token 的终点」，也就是这里的 prev。
// 把 prev 简化成 InputOffset() 会让每个 span 右移一个 token，而 span 右移是
// 静默的——读出来还能看，改下去就改错了地方。
func Scan(raw []byte, textable isTextable) (elems []Element, runs []TextRun, err error) {
	d := xml.NewDecoder(bytes.NewReader(raw))
	d.Strict = false
	var stack []frame
	prev := int64(0)
	for {
		tok, terr := d.Token()
		off := d.InputOffset()
		if terr == io.EOF {
			return elems, runs, nil
		}
		if terr != nil {
			return nil, nil, fmt.Errorf("解析 Open XML part 失败（偏移 %d）：%w", off, terr)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			f := frame{uri: t.Name.Space, local: t.Name.Local, start: prev, open: off}
			elems = append(elems, f.element())
			selfClosing := bytes.HasSuffix(raw[prev:off], []byte("/>"))
			if selfClosing {
				if textable != nil && textable(t.Name.Local) {
					runs = append(runs, TextRun{Element: f.element(), TextEnd: off})
				}
			} else {
				stack = append(stack, f)
			}
		case xml.EndElement:
			// 只从栈顶往下找同名开始标签：命中即配平，栈里更深的都已弹出。
			// 截断用 stack[:i]，写成 stack[i+1:] 会砍掉栈底、把外层元素的 span 全配平错。
			for i := len(stack) - 1; i >= 0; i-- {
				if stack[i].local != t.Name.Local {
					continue
				}
				f := stack[i]
				stack = stack[:i]
				el := f.element()
				el.End = off
				for j := len(elems) - 1; j >= 0; j-- {
					if elems[j].Start == f.start {
						elems[j].End = off
						break
					}
				}
				if textable != nil && textable(t.Name.Local) {
					runs = append(runs, TextRun{
						Element: el,
						Text:    unescapeXML(raw[f.open:prev]),
						TextEnd: prev,
					})
				}
				break
			}
		}
		prev = off
	}
}

func (f frame) element() Element {
	return Element{URI: f.uri, Local: f.local, Start: f.start, Open: f.open, End: f.open}
}

// InSpan 筛出完全落在 [from, to) 内的元素，保持文档顺序。
//
// 段落级锚点就是「第 N 个块元素」，取它内部所有 <w:t> 靠的就是这个过滤。
func InSpan(elems []Element, from, to int64) []Element {
	var out []Element
	for _, e := range elems {
		if e.Start >= from && e.End <= to {
			out = append(out, e)
		}
	}
	return out
}

// RunsInSpan 同上，作用于文本节点。
func RunsInSpan(runs []TextRun, from, to int64) []TextRun {
	var out []TextRun
	for _, r := range runs {
		if r.Start >= from && r.End <= to {
			out = append(out, r)
		}
	}
	return out
}

// Splice 按倒序（偏移从大到小）把若干替换落到 raw 上。
//
// 必须倒序：正序会让后面所有偏移整体错位。倒序时低位偏移永远不受高位替换影响，
// 所以越界判据要拿**原始 raw 的长度**来量——用正在缩短的 out 会把合法替换误杀。
func Splice(raw []byte, reps []Replacement) []byte {
	sorted := append([]Replacement(nil), reps...)
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0 && sorted[j-1].Start > sorted[j].Start; j-- {
			sorted[j-1], sorted[j] = sorted[j], sorted[j-1]
		}
	}
	out := append([]byte(nil), raw...)
	for i := len(sorted) - 1; i >= 0; i-- { // 倒序应用：偏移大的先落地
		r := sorted[i]
		if r.Start < 0 || r.End > int64(len(raw)) || r.Start > r.End {
			continue
		}
		tail := append([]byte(nil), out[r.End:]...)
		out = append(out[:r.Start], r.Text...)
		out = append(out, tail...)
	}
	return out
}

// Replacement 一段字节替换。
type Replacement struct {
	Start, End int64
	Text       []byte
}

// ReplaceRunText 生成把某个文本节点换成 newtext 的替换项。
//
// 新文本首尾带空白时必须给起始标签补 xml:space="preserve"，
// 否则 Word 按 XML 默认规则把首尾空白吃掉——用户看到的改动就是「改了但没生效」。
// 需要补属性时替换区间从 Start 起（连起始标签一起重写），否则只换正文。
func ReplaceRunText(raw []byte, r TextRun, newtext string) (Replacement, error) {
	body := escapeXML(newtext)
	if !needsPreserve(newtext) || hasPreserve(raw[r.Start:r.Open]) {
		return Replacement{Start: r.Open, End: r.TextEnd, Text: []byte(body)}, nil
	}
	openTag := raw[r.Start:r.Open]
	if !bytes.HasSuffix(openTag, []byte("/>")) {
		insert := len(openTag) - 1 // 落在结尾的 '>' 之前
		for i := len(openTag) - 2; i >= 0; i-- {
			if openTag[i] == '>' {
				insert = i
				break
			}
		}
		openTag = append(append(append([]byte(nil), openTag[:insert]...),
			[]byte(` xml:space="preserve"`)...), openTag[insert:]...)
	}
	// 闭合标签原样搬过来，不自己拼：自己拼会把带前缀的 </w:t> 写成 </t>，
	// 而 <w:t>…</t> 不配对，Word 直接判定文档损坏。
	var text []byte
	text = append(text, openTag...)
	text = append(text, body...)
	text = append(text, raw[r.TextEnd:r.End]...)
	return Replacement{Start: r.Start, End: r.End, Text: text}, nil
}

func needsPreserve(s string) bool {
	if s == "" {
		return false
	}
	return strings.ContainsAny(s[:1], " \t\n\r") || strings.ContainsAny(s[len(s)-1:], " \t\n\r")
}

// EscapeXMLText 导出给需要自己拼元素的实现（xlsx 改写时产出 <is><t> 文本）。
// 与包内用的是同一个转义：两处转义规则一旦分叉，写回去的字节就只有其中一处合法。
func EscapeXMLText(s string) string { return escapeXML(s) }

// UnescapeXMLText 是 EscapeXMLText 的反向，同样导出给上层实现（wordproc 读属性值）。
// 转义与还原必须同源：各自实现一份的话，属性值里一个 &apos; 就只有其中一侧认得，
// 读回来的文字与写回去的文字会差一层实体。
func UnescapeXMLText(s string) string { return unescapeXML([]byte(s)) }

func hasPreserve(openTag []byte) bool {
	return bytes.Contains(openTag, []byte(`xml:space="preserve"`))
}

// escapeXML 只转 XML 里必须转的三个字符。
// 不复用 html 包的转义：那会把中文标点之外的字符也按实体展开，写回后 Word 会看见一串 &times;。
func escapeXML(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// unescapeXML 还原实体。&quot; / &apos; 走手动，因为 html.UnescapeString 不认 XML 的单引号写法。
func unescapeXML(raw []byte) string {
	s := string(raw)
	if !strings.Contains(s, "&") {
		return s
	}
	s = strings.ReplaceAll(s, "&apos;", "'")
	s = html.UnescapeString(s)
	return s
}

// LocalNames 给一组 local 名做判定（<w:t> 与 <a:t> 与 <t> 都叫 t，靠 URI 区分，但取值形状一样）。
func LocalNames(names ...string) func(string) bool {
	set := make(map[string]bool, len(names))
	for _, n := range names {
		set[n] = true
	}
	return func(local string) bool { return set[local] }
}

// 元素 local 名常量：把「谁是块、谁是 run、谁承载文本」集中在这里，
// 免得各引擎文件里各写一份字符串而互相拼不上。
const ()

// Filter 返回 local 名命中集合的元素。
func Filter(elems []Element, local string) []Element {
	var out []Element
	for _, e := range elems {
		if e.Local == local {
			out = append(out, e)
		}
	}
	return out
}

// At 取第 idx 个元素（越界返回零值与 false），锚点解析全靠它把 "p:12" 变成一个 span。
func At(elems []Element, idx int) (Element, bool) {
	if idx < 0 || idx >= len(elems) {
		return Element{}, false
	}
	return elems[idx], true
}

// Attr 从一个起始标签字节里取属性值（只看 [Start, Open) 那一段，不重扫全文）。
func Attr(raw []byte, e Element, name string) string {
	open := raw[e.Start:e.Open]
	needle := name + "=\""
	i := bytes.Index(open, []byte(needle))
	if i < 0 {
		return ""
	}
	rest := open[i+len(needle):]
	j := bytes.IndexByte(rest, '"')
	if j < 0 {
		return ""
	}
	return string(rest[:j])
}

// ParseIndex 把锚点里的数字段转成整数。
// 解析失败必须报错，不许默认成 0——默认成 0 会把改写打到文档的第一个块上。
func ParseIndex(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("锚点缺少序号")
	}
	n, err := strconv.Atoi(s)
	if err != nil {
		return 0, fmt.Errorf("锚点序号 %q 不是整数：%w", s, err)
	}
	return n, nil
}
