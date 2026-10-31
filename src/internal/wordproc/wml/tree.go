// OOXML 属性合并底座：把「加一条 w:jc」变成落在正确位置的字节。
//
// 本文件的三条硬事实，缺一条就会产出「Word 打得开但格式不对」或「Word 直接拒开」的文件：
//
//  1. **子元素必须按 ECMA-376 的序列出现**。CT_PPrBase 是一个 xsd:sequence，
//     把 w:jc 写在 w:ind 之后就是非法文档。顺序表见下面三个 *Order 变量，
//     出处是 wordcraft 的那份真实现（它自己的注释就写着 "in ECMA-376 schema element order"）。
//  2. **前缀必须沿用文档自己声明的那个**。mc:Ignorable 是按前缀名引用的，
//     自己拼 "w:" 看着无害，遇到用别的后缀名绑定的文件就会引出一个没声明的前缀——
//     Word 判定损坏。所以每一枚新元素的前缀都从被改的那个元素身上现取。
//  3. **只拼接、不重编码**。沿用 docproc/ooxml 的 Splice：一次调用里攒齐全部替换项，
//     从后往前落地。decode→改→encode 会重排整份 part，见 ooxml/archive.go 包注释。
package wml

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
)

// WordprocessingML 命名空间。只用来判断「这个 part 是不是 word 正文」，不参与元素名拼装。
const WordprocessingMLNS = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"

// PPrOrder 段落属性子元素的合法顺序。
// 出处：wordcraft crates/docx/src/write/props.rs:200 ppr_inner() 的写出顺序，
// 与 ECMA-376 §17.3.1.10 CT_PPrBase / CT_PPr 一致。
// 表里没有的名字一律排到最后（见 mergeOrder）：那是 pPrChange、扩展元素这类「必须留在末尾」的形状。
var PPrOrder = []string{
	"pStyle", "keepNext", "keepLines", "pageBreakBefore", "framePr", "widowControl",
	"numPr", "suppressLineNumbers", "pBdr", "shd", "tabs", "suppressAutoHyphens",
	"kinsoku", "wordWrap", "overflowPunct", "topLinePunct", "autoSpaceDE", "autoSpaceDN",
	"bidi", "adjustRightInd", "snapToGrid", "spacing", "ind", "contextualSpacing",
	"mirrorIndents", "suppressOverlap", "jc", "textDirection", "textAlignment",
	"textboxTightWrap", "outlineLvl", "divId", "cnfStyle", "rPr", "sectPr", "pPrChange",
}

// slotsXML 把 slots 拼成容器内部，并按 ECMA-376 顺序表排好。
// mergeSlots 自己排过序，这里还要排是因为新建段落走整枚构造、不经过它。
func SlotsXML(slots []Slot, table []string) string {
	if len(slots) == 0 {
		return ""
	}
	sorted := append([]Slot(nil), slots...)
	SortSlots(sorted, table)
	var b strings.Builder
	for _, s := range sorted {
		b.WriteString(s.XML)
	}
	return b.String()
}

// RPrOrder 字符属性子元素的合法顺序。
// 出处：wordcraft crates/docx/src/write/props.rs:25 rpr_inner()，ECMA-376 §17.3.2.28 CT_RPr。
var RPrOrder = []string{
	"rStyle", "rFonts", "b", "bCs", "i", "iCs", "caps", "smallCaps", "strike", "dstrike",
	"outline", "shadow", "emboss", "imprint", "noProof", "snapToGrid", "vanish", "webHidden",
	"color", "spacing", "w", "kern", "position", "sz", "szCs", "highlight", "u", "effect",
	"bdr", "shd", "fitText", "vertAlign", "rtl", "cs", "em", "lang", "eastAsianLayout",
	"specVanish", "oMath", "rPrChange",
}

// SectPrOrder 节属性子元素的合法顺序。
// 出处：wordcraft crates/docx/src/write/story.rs:1205/1224（先页眉页脚引用，再 sectpr_body），
// ECMA-376 §17.6.17 CT_SectPr。
var SectPrOrder = []string{
	"headerReference", "footerReference", "footnotePr", "endnotePr", "type", "pgSz", "pgMar",
	"paperSrc", "pgBorders", "lnNumType", "pgNumType", "cols", "formProt", "vAlign",
	"noEndnote", "titlePg", "textDirection", "bidi", "rtl", "docGrid", "printerSettings",
	"sectPrChange",
}

// tblPrOrder / tcPrOrder 表格属性（本模块只读不写，读数时按同名规则定位用）。
var tblPrOrder = []string{"tblStyle", "tblpPr", "tblOverlap", "bidiVisual", "tblStyleRowBandSize",
	"tblStyleColBandSize", "tblW", "jc", "tblCellSpacing", "tblInd", "tblBorders", "shd",
	"tblLayout", "tblCellMar", "tblLook", "tblCaption", "tblDescription", "tblPrChange"}

// StyleOrder 一条命名样式内部的子元素合法顺序。
// 出处：ECMA-376 §17.7.30 CT_Style（xsd:sequence 逐枚点名）。
// 这里连不写的几枚（w:personal、w:rsid、w:tblStylePr）一起排，是因为它们真的会出现在
// Word 存出来的文件里：新加的 w:pPr 必须落在 w:rsid **之后**，
// 只按「我认识的那几枚」排序就会把它插到已有元素前面，文件当场判损坏。
var StyleOrder = []string{
	"name", "aliases", "basedOn", "next", "link", "autoRedefine", "hidden", "uiPriority",
	"semiHidden", "unhideWhenUsed", "qFormat", "locked", "personal", "personalCompose",
	"personalReply", "rsid", "pPr", "rPr", "tblPr", "trPr", "tcPr", "tblStylePr",
}

// DocDefaultsOrder 文档默认值容器（w:docDefaults）的子元素顺序。
// 出处：ECMA-376 CT_DocDefaults，与 wordcraft crates/docx/src/write/mod.rs:650-664
// 的写出顺序一致（rPrDefault 在前，pPrDefault 在后）。
var DocDefaultsOrder = []string{"rPrDefault", "pPrDefault"}

// StylesRootOrder w:styles 根元素的子元素顺序。
// 出处：ECMA-376 CT_Styles：docDefaults?、latentStyles?、style*。
// 表外的名字一律排到最后，正是这里要的判据：Word 还会在样式组后面写
// 样式关联与排序那一族（w:linked、w:followedBy、w:sortOrder），新样式必须排在它们之前。
var StylesRootOrder = []string{"docDefaults", "latentStyles", "style"}

// orderOf 查表给出 local 名的合法序号；表外＝+∞（新元素不许排到它后面）。
func OrderOf(table []string, local string) int {
	for i, n := range table {
		if n == local {
			return i
		}
	}
	return len(table) + 1000
}

// Slot 一枚待落地的子元素：local 名 + 完整 XML（含前缀与起止标签）。
type Slot struct {
	Local string
	XML   string
}

// mergeSlots 把 slots 合并进 parent 的内容区，返回字节替换项。
//
// 同名元素：替换第一个（OOXML 里同一属性出现两次时 Word 只认第一枚，留着第二枚就是
// 「改了但没生效」的成因；所以旧的那枚必须被新的整枚顶掉）。
// 新元素：插在第一个「合法序号比它大」的现有子元素之前；都比它小就贴在父元素结束标签前。
//
// 新来的这组要先按顺序表排一次再落地：调用方按字段顺序拼 slots，
// 而字段顺序是我写的、不是模式规定的—— jc 排在 spacing 前面时就非法了。
func MergeSlots(raw []byte, parent ooxml.Element, kids []*Node, table []string,
	slots []Slot) []ooxml.Replacement {
	if len(slots) == 0 {
		return nil
	}
	sorted := append([]Slot(nil), slots...)
	SortSlots(sorted, table)
	// 父元素是自闭合（<w:pPr/>）时没有「内部」可插：整枚重写成 <w:pPr>…</w:pPr>。
	// 不特判的话插入点会算到它起始标签的 '<' 上，新元素落到容器外面，
	// 而 w:pPr 必须是 w:p 的第一项——文件当场损坏。
	if IsSelfClosing(raw, parent) {
		var b strings.Builder
		for _, s := range sorted {
			b.WriteString(s.XML)
		}
		return []ooxml.Replacement{{Start: parent.Start, End: parent.End,
			Text: []byte(SelfClosingToPair(raw, parent, b.String()))}}
	}
	var out []ooxml.Replacement
	consumed := map[int]bool{} // 已被替换掉的旧子元素下标
	for _, s := range sorted {
		replaced := false
		for i, k := range kids {
			if consumed[i] || k.Local != s.Local {
				continue
			}
			out = append(out, ooxml.Replacement{Start: k.Start, End: k.End, Text: []byte(s.XML)})
			consumed[i] = true
			replaced = true
			break
		}
		if replaced {
			continue
		}
		at := closingTagStart(raw, parent)
		for i, k := range kids {
			if consumed[i] {
				continue
			}
			if OrderOf(table, k.Local) > OrderOf(table, s.Local) {
				at = k.Start
				break
			}
		}
		out = append(out, ooxml.Replacement{Start: at, End: at, Text: []byte(s.XML)})
	}
	return out
}

// sortSlots 按 ECMA-376 顺序表稳定排序（同序的保持调用方给的先后）。
func SortSlots(slots []Slot, table []string) {
	for i := 1; i < len(slots); i++ {
		for j := i; j > 0 && OrderOf(table, slots[j-1].Local) > OrderOf(table, slots[j].Local); j-- {
			slots[j-1], slots[j] = slots[j], slots[j-1]
		}
	}
}

// closingTagStart 找到父元素结束标签的 '<'。
// 用「从 End 往回找最后一个 '<'」而不是 End-len("</w:pPr>")：前缀长度本来就不该由我猜。
// 父元素写成自闭合（<w:pPr/>）时 End 就是内容区右界，往回找到的是起始标签里的 '/'，
// 那时应当整枚元素重写——这条由 ensureContainer 处理，不走这里。
func closingTagStart(raw []byte, parent ooxml.Element) int64 {
	i := bytes.LastIndexByte(raw[:parent.End], '<')
	if i < 0 {
		return parent.End
	}
	return int64(i)
}

// Node 一棵由 Scan 的扁平时序还原出来的元素树。
//
// 为什么需要树：给某个 w:pPr 加子元素时，必须知道它现在有哪些**直接**子元素、
// 各自排在第几位；而 Scan 给的是一维序列，靠 span 包含关系现场判会退化成 O(n²)。
// 这里按起始位置单调推进，一趟 O(n) 建树。
type Node struct {
	ooxml.Element
	Parent   *Node
	Children []*Node
}

// buildTree 把 Scan 出的元素序列还原成父子关系，返回根元素列表（正常只有一个）。
func BuildTree(elems []ooxml.Element) []*Node {
	var roots []*Node
	var stack []*Node
	for _, e := range elems {
		n := &Node{Element: e}
		for len(stack) > 0 && stack[len(stack)-1].End <= n.Start {
			stack = stack[:len(stack)-1]
		}
		if len(stack) > 0 {
			top := stack[len(stack)-1]
			if top.Start < n.Start && n.End <= top.End {
				top.Children = append(top.Children, n)
				n.Parent = top
			}
		}
		// 自闭合元素（End==Open）不压栈：它不可能有子元素。
		if n.End > n.Open {
			stack = append(stack, n)
		}
		if len(stack) == 0 || stack[0] == n {
			roots = append(roots, n)
		}
	}
	return roots
}

// indexTree 按起始偏移建索引，供「拿到一个 w:t 就要它的宿主 w:r」这类回问用。
// 键用 Start 而不是 End：同一份文档里两个元素的起始位置不可能相同，
// 而自闭合与空元素的 End 会撞在同一个数上。
func IndexTree(roots []*Node) map[int64]*Node {
	out := map[int64]*Node{}
	var walk func(ns []*Node)
	walk = func(ns []*Node) {
		for _, n := range ns {
			out[n.Start] = n
			walk(n.Children)
		}
	}
	walk(roots)
	return out
}

// ancestor 从父节点往上找第一个 local 名命中的节点，找不到返回 nil（不含自身）。
// 到了根就停，所以循环不会跑到根以外（根是 w:document，它没有 parent）。
func (n *Node) Ancestor(local string) *Node {
	for c := n.Parent; c != nil; c = c.Parent {
		if c.Local == local {
			return c
		}
	}
	return nil
}

// child 取某个节点的第一个直接子节点。
func (n *Node) Child(local string) *Node {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if c.Local == local {
			return c
		}
	}
	return nil
}

// kids 全部直接子节点的 local 名序列（诊断与判据用）。
func (n *Node) kids() []string {
	if n == nil {
		return nil
	}
	out := make([]string, 0, len(n.Children))
	for _, c := range n.Children {
		out = append(out, c.Local)
	}
	return out
}

// indexOf 找到与给定 span 完全相同的节点，供合并时取它的子节点。
func (n *Node) indexOf(e ooxml.Element) *Node {
	if n == nil {
		return nil
	}
	for _, c := range n.Children {
		if c.Start == e.Start && c.End == e.End {
			return c
		}
	}
	return nil
}

// prefixOf 从一个元素的起始标签里取前缀（含冒号；无前置时为空串）。
//
// 新写的每一枚元素都沿用被改元素的前缀，而不是硬写 "w:"：
// 前缀是文档自己声明的，猜错就引出一枚没有声明的前缀，Word 判定文档损坏。
func PrefixOf(raw []byte, e ooxml.Element) string {
	tag := raw[e.Start:e.Open]
	tag = bytes.TrimPrefix(tag, []byte("<"))
	i := bytes.IndexByte(tag, ':')
	j := bytes.IndexAny(tag, " \t\r\n/>")
	if i < 0 || (j >= 0 && j < i) {
		return "" // 没有冒号，或冒号出现在属性区之后（那就是默认命名空间）
	}
	return string(tag[:i+1])
}

// openTag 造出自闭合符之前的那半截：`<w:style w:type="paragraph" w:styleId="X"`。
// 属性名前都补宿主前缀，规则与 el 一致——写死 "w:" 会在前缀不是 w 的文档里引出一枚没声明的前缀。
func openTag(prefix, local string, attrs ...[2]string) string {
	var b strings.Builder
	b.WriteString("<")
	b.WriteString(prefix)
	b.WriteString(local)
	for _, a := range attrs {
		if a[1] == "" {
			continue
		}
		b.WriteString(" ")
		b.WriteString(prefix)
		b.WriteString(a[0])
		b.WriteString(`="`)
		b.WriteString(EscapeAttr(a[1]))
		b.WriteString(`"`)
	}
	return b.String()
}

// el 造一枚空元素或带属性的元素：`<p:color p:val="FF0000"/>`。
func El(prefix, local string, attrs ...[2]string) string {
	return openTag(prefix, local, attrs...) + "/>"
}

// elText 造一枚带文本的元素：`<w:t xml:space="preserve">…</w:t>`。
// 首尾空白必须补 xml:space="preserve"，否则 Word 按 XML 默认规则把空白吃掉——
// 这条与 docproc/ooxml.ReplaceRunText 同一个道理，两处不能一个补一个不补。
func ElText(prefix, local, text string) string {
	body := ooxml.EscapeXMLText(text)
	open := "<" + prefix + local
	if text != "" && (strings.ContainsAny(text[:1], " \t\n\r") ||
		strings.ContainsAny(text[len(text)-1:], " \t\n\r")) {
		open += ` xml:space="preserve"`
	}
	return open + ">" + body + "</" + prefix + local + ">"
}

// elWrap 造一枚带子元素的元素。
func ElWrap(prefix, local string, inner string) string {
	return ElWrapAttrs(prefix, local, nil, inner)
}

// elWrapAttrs 造一枚带属性又带子元素的元素——新建 w:style 全靠它：
// 那枚元素的 w:type 与 w:styleId 都在属性上，用不带属性的 elWrap 造出来是一条没 id 的样式，
// Word 会把它当成匿名样式丢弃，而文件照旧能打开——这正是最难发现的那种失效。
func ElWrapAttrs(prefix, local string, attrs [][2]string, inner string) string {
	if inner == "" {
		return El(prefix, local, attrs...)
	}
	return openTag(prefix, local, attrs...) + ">" + inner + "</" + prefix + local + ">"
}

// escapeAttr 属性值转义。引号与尖括号必须转，& 要先转——顺序错了会把 &quot; 再转一遍。
func EscapeAttr(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, `"`, "&quot;")
	return s
}

// ensureContainer 把 slots 落进 host 名下的容器元素（w:pPr / w:rPr 这类），容器不存在时先造出来。
//
// first=true 表示新容器必须是宿主的首个子元素——w:pPr 在 w:p 里、w:rPr 在 w:r 里
// 都是序列的第一项，插到末尾就是非法文档。
// 宿主写成自闭合（<w:p/>）时无法「往里插」，只能整枚重写成 <w:p>…</w:p>。
func EnsureContainer(raw []byte, host ooxml.Element, containerLocal string, first bool,
	slots []Slot, table []string, tree []*Node) ([]ooxml.Replacement, error) {
	if len(slots) == 0 {
		return nil, nil
	}
	prefix := PrefixOf(raw, host)
	inner := strings.Builder{}
	for _, s := range slots {
		inner.WriteString(s.XML)
	}
	hostNode, err := findNode(tree, host)
	if err != nil {
		return nil, err
	}
	existing := hostNode.Child(containerLocal)
	if existing == nil {
		wrap := ElWrap(prefix, containerLocal, inner.String())
		if IsSelfClosing(raw, host) {
			return []ooxml.Replacement{{Start: host.Start, End: host.End,
				Text: []byte(SelfClosingToPair(raw, host, wrap))}}, nil
		}
		at := host.Open
		if len(hostNode.Children) > 0 {
			if first {
				at = hostNode.Children[0].Start
			} else {
				at = closingTagStart(raw, host)
			}
		}
		return []ooxml.Replacement{{Start: at, End: at, Text: []byte(wrap)}}, nil
	}
	// 容器已存在：按顺序表把 slots 并进它内部。
	return MergeSlots(raw, existing.Element, existing.Children, table, slots), nil
}

// findNode 在树里找到 span 完全一致的那个节点。
//
// 找不到就报错，不许拿一个空壳节点继续往下走：树与扁平序列同源于一次 Scan，
// 对不上说明偏移已经失真，而失真的偏移照样能 Splice——改出来的是一份「合法但错位置」的文档。
func findNode(tree []*Node, e ooxml.Element) (*Node, error) {
	var found *Node
	var walk func(ns []*Node)
	walk = func(ns []*Node) {
		if found != nil {
			return
		}
		for _, n := range ns {
			if n.Start == e.Start && n.End == e.End {
				found = n
				return
			}
			walk(n.Children)
			if found != nil {
				return
			}
		}
	}
	walk(tree)
	if found == nil {
		return nil, fmt.Errorf("wordproc: 元素 %s（偏移 %d..%d）不在装载时建好的树上，拒绝按偏移改写",
			e.Local, e.Start, e.End)
	}
	return found, nil
}

func IsSelfClosing(raw []byte, e ooxml.Element) bool {
	return e.End == e.Open && e.Open >= 2 && bytes.HasSuffix(raw[e.Start:e.Open], []byte("/>"))
}

// selfClosingToPair 把 <w:p/> 变成 <w:p>inner</w:p>。
// 闭合标签从原始起始标签里取前缀与 local，不自己拼：自己拼会产出 <w:p>…</p> 这种不配对形状。
func SelfClosingToPair(raw []byte, e ooxml.Element, inner string) string {
	open := string(raw[e.Start:e.Open])
	open = strings.TrimSuffix(strings.TrimRight(open, " \t\r\n"), "/>")
	local := e.Local
	return open + ">" + inner + "</" + PrefixOf(raw, e) + local + ">"
}

// toggleSlots 布尔开关的三种写法：nil＝不动，true＝`<w:b/>`，false＝`<w:b w:val="0"/>`。
// 出处：wordcraft crates/docx/src/write/props.rs:11 toggle()。
// 「关」必须显式写 val="0" 而不是省略——省略是「继承样式」，写在样式表里的粗体并不会因此关掉。
func toggleSlots(prefix, local string, v *bool) []Slot {
	if v == nil {
		return nil
	}
	if *v {
		return []Slot{{Local: local, XML: El(prefix, local)}}
	}
	return []Slot{{Local: local, XML: El(prefix, local, [2]string{"val", "0"})}}
}
