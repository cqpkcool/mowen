// 这一片是 styleedit.go 的下半：公共 API、锚点解析与批量落盘在那一片，这里只剩字节那一层。
//
// 切的位置在「谁定义这批改动」与「谁懂得把它写成字节」之间，不是按行数平均：
// 两片之间只有向下的引用（上面那片调这里的 rewriteElem），而这一族字节技巧（拆开始标签、
// 并属性、按 schema 次序重发子元素）自成一闭环，改读侧的人不用滚过公共 API 那一大段。
package slideproc

import (
	"sort"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
)

// ──── 字节那一层：把规格并进一枚元素，产出替换它整段的字节 ────

// rewriteElem 把 ed 并进 e 那一枚元素，返回**替换 [e.Start, e.End) 整段**的字节。
//
// 三件必须保住的事：
//   - 前缀不自己拼。新建的子元素用**被改写那枚元素自己的前缀**（a:pPr → a），
//     因为 pptx 头部按前缀名声明 mc:Ignorable，改前缀＝PowerPoint 判定文件损坏。
//     这也是 ooxml 那条不变量的另一面：允许替换元素自己的字节区间，不允许重排命名空间。
//   - 没点名的属性与子元素**逐字节原样搬**，所以一次加粗不会顺手抹掉字族、字符间距或超链接。
//   - 元素之间的空白跟着它后面那枚元素一起搬。PowerPoint 写的文件是一整行、没有空白，
//     但别家编辑器重存过的会缩进——丢了空白不影响放映，影响的是「其余字节不动」这句话还成不成立。
func rewriteElem(raw []byte, elems []ooxml.Element, e ooxml.Element, ed *nodeEdit) ([]byte, error) {
	if ed == nil {
		return append([]byte(nil), raw[e.Start:e.End]...), nil
	}
	name, attrs, selfClosing := splitOpenTag(raw[e.Start:e.Open])
	prefix := ""
	if i := strings.IndexByte(name, ':'); i >= 0 {
		prefix = name[:i]
	}
	next := applyAttrEdits(attrs, ed.attrs)

	bodyFrom := e.Open
	bodyTo := e.Open
	if !selfClosing {
		bodyTo = closeTagStart(raw, e)
	}

	type slot struct {
		rank int
		gap  []byte
		body []byte
	}
	var slots []slot
	prev := bodyFrom
	merged := map[string]bool{} // 非 each 的 merge 只并第一枚同名子元素
	for _, c := range directChildren(elems, e) {
		gap := raw[prev:c.Start]
		prev = c.End
		ce, matched := pickChildEdit(ed, c.Local)
		switch {
		case matched && ce.drop:
			merged[c.Local] = true
			slots = append(slots, slot{rank: rankOf(name, c.Local), gap: gap}) // body 空＝这一枚被删
		case matched && ce.merge != nil && (ce.each || !merged[c.Local]):
			merged[c.Local] = true
			body, err := rewriteElem(raw, elems, c, ce.merge)
			if err != nil {
				return nil, err
			}
			slots = append(slots, slot{rank: rankOf(name, c.Local), gap: gap, body: body})
		default:
			slots = append(slots, slot{rank: rankOf(name, c.Local), gap: gap, body: raw[c.Start:c.End]})
		}
	}
	tail := []byte(nil)
	if !selfClosing {
		tail = raw[prev:bodyTo]
	}

	// 规格里那些「文件里没有对应子元素」的：新建后按 schema 排位插入。
	// each 的那一类永远不新建（理由见 childEdit.each）；drop -only 的没有东西可补。
	for _, ce := range ed.children {
		if ce.merge == nil || ce.each || merged[ce.local] {
			continue
		}
		slots = append(slots, slot{rank: rankOf(name, ce.local), body: buildElem(prefix, ce.local, ce.merge)})
	}
	sort.SliceStable(slots, func(i, j int) bool { return slots[i].rank < slots[j].rank })

	var b []byte
	if len(slots) == 0 {
		b = append(b, renderOpenTag(name, next, true)...)
		return append(b, tail...), nil
	}
	b = append(b, renderOpenTag(name, next, false)...)
	for _, s := range slots {
		b = append(b, s.gap...)
		b = append(b, s.body...)
	}
	b = append(b, tail...)
	b = append(b, '<', '/')
	b = append(b, name...)
	b = append(b, '>')
	return b, nil
}

// buildElem 按规格新建一枚元素（没有原始字节可保留时走这一条）。
// 产出自闭合或带闭合标签两种形状，都由同一段拼装负责，不会写出 <a:x>…</a> 这种半截前缀。
func buildElem(prefix, local string, ed *nodeEdit) []byte {
	name := local
	if prefix != "" {
		name = prefix + ":" + local
	}
	var attrs []tagAttr
	for _, ae := range ed.attrs {
		if ae.drop {
			continue
		}
		attrs = append(attrs, tagAttr{name: ae.name, value: ae.value,
			raw: ae.name + `="` + escapeDeckAttr(ae.value) + `"`})
	}
	type slot struct {
		rank int
		body []byte
	}
	var slots []slot
	for _, ce := range ed.children {
		if ce.drop || ce.merge == nil {
			continue
		}
		slots = append(slots, slot{rank: rankOf(local, ce.local), body: buildElem(prefix, ce.local, ce.merge)})
	}
	sort.SliceStable(slots, func(i, j int) bool { return slots[i].rank < slots[j].rank })

	var b []byte
	if len(slots) == 0 {
		return renderOpenTag(name, attrs, true)
	}
	b = append(b, renderOpenTag(name, attrs, false)...)
	for _, s := range slots {
		b = append(b, s.body...)
	}
	b = append(b, '<', '/')
	b = append(b, name...)
	b = append(b, '>')
	return b
}

// tagAttr 起始标签里的一枚属性。raw 留着原文：只改被点名的那些值，
// 其余属性连写法一起搬回去，diff 里就只剩用户真的改过的那一枚。
type tagAttr struct{ name, value, raw string }

// splitOpenTag 拆 `<a:rPr b="1" sz="1800">`／`<a:buNone/>`。
//
// 按引号求值而不是按空格与尖括号切：属性值里可以合法出现 '>'（字体名里真有人打），
// 按尖括号切的解析会把一枚属性劈成两半，然后拼出一个谁也读不回的起始标签。
// 读到不成形的尾巴就停在这里：剩下的原样丢掉，总好过拼出非法标签再让 PowerPoint 拒开。
func splitOpenTag(open []byte) (name string, attrs []tagAttr, selfClosing bool) {
	s := strings.TrimSuffix(strings.TrimPrefix(string(open), "<"), ">")
	selfClosing = strings.HasSuffix(s, "/")
	s = strings.TrimSuffix(s, "/")
	i := 0
	for i < len(s) && !isSpaceByte(s[i]) {
		i++
	}
	name = strings.TrimSpace(s[:i])
	rest := s[i:]
	for {
		rest = strings.TrimLeft(rest, " \t\r\n")
		if rest == "" {
			return
		}
		j := strings.IndexByte(rest, '=')
		if j < 0 {
			return
		}
		key := strings.TrimSpace(rest[:j])
		rest = strings.TrimLeft(rest[j+1:], " \t\r\n")
		if rest == "" {
			return
		}
		q := rest[:1] // 单引号与双引号都合法
		rest = rest[1:]
		k := strings.Index(rest, q)
		if k < 0 {
			return
		}
		val := rest[:k]
		// 那枚等号必须留在 raw 里：漏掉它时**没被点名的属性**也会被重发成 `lang"zh-CN"`，
		// 于是整张 part 不再是合法 XML——而读侧的 Scan 会直接失败，症状看着像「预览打不开」。
		attrs = append(attrs, tagAttr{name: key, value: val, raw: key + "=" + q + val + q})
		rest = rest[k+1:]
	}
}

func isSpaceByte(c byte) bool { return c == ' ' || c == '\t' || c == '\r' || c == '\n' }

// applyAttrEdits 就地改值／删行／末尾补新行。原有顺序保住，新增的排在最后——
// XML 的属性没有顺序要求，跟着文件原本的样子改只留最小的 diff。
func applyAttrEdits(attrs []tagAttr, edits []attrEdit) []tagAttr {
	out := append([]tagAttr(nil), attrs...)
	for _, ae := range edits {
		found := -1
		for i := range out {
			if out[i].name == ae.name {
				found = i
				break
			}
		}
		if found >= 0 {
			if ae.drop {
				out = append(out[:found], out[found+1:]...)
				continue
			}
			out[found].value = ae.value
			out[found].raw = ae.name + `="` + escapeDeckAttr(ae.value) + `"`
			continue
		}
		if !ae.drop {
			out = append(out, tagAttr{name: ae.name, value: ae.value,
				raw: ae.name + `="` + escapeDeckAttr(ae.value) + `"`})
		}
	}
	return out
}

// escapeDeckAttr 属性值里必须转的三个字符。与 ooxml 那条文本转义同一族，多一枚引号。
func escapeDeckAttr(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	return strings.ReplaceAll(s, `"`, "&quot;")
}

// renderOpenTag 起始标签那串字节：`<name a="1" b="2">`，自闭合时 `<name a="1" b="2"/>`。
//
// 那枚斜杠必须在尖括号**之内**：先收尾 '>' 再接 "/>" 拼出的是 `<name>/>`——解析器把 '>' 当成
// 开标签结束、'/>' 成了正文，于是整棵子树挂错父亲。写坏的是我们自己的原件，且 PowerPoint 判损坏。
func renderOpenTag(name string, attrs []tagAttr, selfClosing bool) []byte {
	var b []byte
	b = append(b, '<')
	b = append(b, name...)
	for _, a := range attrs {
		b = append(b, ' ')
		b = append(b, a.raw...)
	}
	if selfClosing {
		b = append(b, '/')
	}
	return append(b, '>')
}

// closeTagStart 该元素闭合标签的起点。
//
// Scan 给自闭合元素的 End 就是 Open（没有闭合标签要配平），所以「End==Open」就是自闭合的记号；
// 非自闭合时闭合标签是 `</name>`，中间不可能再有别的尖括号，取 End 之前最后一个 '<' 即是。
func closeTagStart(raw []byte, e ooxml.Element) int64 {
	if e.End == e.Open {
		return e.Open
	}
	for i := e.End - 1; i >= e.Open; i-- {
		if raw[i] == '<' {
			return i
		}
	}
	return e.Open
}

// directChildren 该元素正文里的**直接**子元素（文档顺序，不含自身，也不含孙辈）。
//
// 判据是区间包含加一层栈：elems 是整份 part 的文档顺序，所以「还在某个已接受的子元素里」
// 等价于「起点小于栈顶那枚的终点」。写成「给每枚找最短包含者」要两重循环，
// 而这一族每一枚被改写的元素都要走一遍。
//
// 命名空间要一致：a: 与 p: 里都可能有 local 叫 nvPr 之类的邻居，只按 local 收会把别人家的
// 元素搬进这一段的字节里——那既不报错也不响，只是文件坏了。
func directChildren(elems []ooxml.Element, e ooxml.Element) []ooxml.Element {
	var out []ooxml.Element
	var stack []int64
	for _, c := range elems {
		if c.Start < e.Open || c.End > e.End {
			continue
		}
		if e.URI != "" && c.URI != "" && c.URI != e.URI {
			continue
		}
		for len(stack) > 0 && c.Start >= stack[len(stack)-1] {
			stack = stack[:len(stack)-1]
		}
		if len(stack) > 0 {
			continue // 孙辈
		}
		out = append(out, c)
		stack = append(stack, c.End)
	}
	return out
}

// pickChildEdit 这一类子元素归不归本次改动管。drop 与 merge 都算命中。
func pickChildEdit(ed *nodeEdit, local string) (childEdit, bool) {
	for _, ce := range ed.children {
		if ce.local == local {
			return ce, true
		}
	}
	return childEdit{}, false
}

// rankOf 子元素在父元素里的 schema 排位（ECMA-376 里这几族的序列顺序）。
// 认不出的落 9000：排在已知的那些之后，而未知成员之间仍按文档原序（SliceStable 保的正是这个）。
//
// 这一张表是承重墙：往 a:pPr 里把 buChar 排到 buFont 之前，PowerPoint 判定文件损坏，
// 而我们的预览照样画得出来——于是「改完了、预览也对了、文件打不开了」是最难归因的一种坏。
func rankOf(parentLocal, childLocal string) int {
	if i := strings.IndexByte(parentLocal, ':'); i >= 0 {
		parentLocal = parentLocal[i+1:]
	}
	var table map[string]int
	switch parentLocal {
	case "p":
		table = rankPara
	case "pPr":
		table = rankPPr
	case "rPr", "defRPr", "endParaRPr":
		table = rankRPr
	case "r", "fld", "br":
		table = rankRun
	case "solidFill", "gradFill", "ln", "noFill":
		table = rankFill
	}
	if table == nil {
		return 9000
	}
	if v, ok := table[childLocal]; ok {
		return v
	}
	return 9000
}

var (
	// a:p 之下：pPr 必须第一，endParaRPr 必须最后（br／r／fld 同档，彼此保持原序）。
	rankPara = map[string]int{"pPr": 1, "r": 2, "br": 2, "fld": 2, "regR": 2, "endParaRPr": 3}
	// a:pPr 之下：行距→段前→段后→符号颜色→符号大小→符号字体→符号本体→制表位→默认字→扩展。
	rankPPr = map[string]int{
		"lnSpc": 1, "spcBef": 2, "spcAft": 3,
		"buClrTx": 4, "buClr": 4,
		"buSzTx": 5, "buSzPct": 5, "buSzPts": 5,
		"buFontTx": 6, "buFont": 6,
		"buNone": 7, "buAutoNum": 7, "buChar": 7,
		"tabLst": 8, "defRPr": 9, "extLst": 99,
	}
	// a:rPr／a:defRPr 之下：轮廓→填充→效果→突出显示→下划线→下划线填充→三副字族→符号→链接→扩展。
	rankRPr = map[string]int{
		"ln":     1,
		"noFill": 2, "solidFill": 2, "gradFill": 2, "blipFill": 2, "pattFill": 2, "grpFill": 2,
		"effectLst": 3, "effectDag": 3, "highlight": 4,
		"uLnTx": 5, "uLn": 5, "uFillTx": 6, "uFill": 6,
		"latin": 7, "ea": 8, "cs": 9, "sym": 10,
		"hlinkClick": 11, "hlinkMouseOver": 12, "rtl": 13, "extLst": 99,
	}
	// 一个 run 里 rPr 在最前、t 紧随。
	rankRun = map[string]int{"rPr": 1, "t": 2, "err": 3}
	// 填充元素里的颜色选择子只有一枚，同档即可（它们的先后不参与判定，互斥由写侧的 drop 保证）。
	rankFill = map[string]int{
		"srgbClr": 1, "schemeClr": 1, "sysClr": 1, "prstClr": 1, "hslobClr": 1, "scrgbClr": 1,
		"alpha": 2, "alphaModFix": 2, "tint": 2, "shade": 2, "lumMod": 2, "lumOff": 2,
	}
)
