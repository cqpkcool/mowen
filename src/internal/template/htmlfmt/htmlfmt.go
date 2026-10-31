// Package htmlfmt 把「压成一行的 HTML」排成带缩进的多行文本，只服务于显示与手改，不改变渲染结果。
//
// 为什么需要这一包：模板库里出厂那 9 份与后台 agent 生成的那几份都是单行字节
// （`<!doctype html><html><head><style>…</style></head>…` 一整行几千字符），
// 「改模板」那一页的代码格直接显示它，用户既看不出结构、也没法手改一处配色。
//
// 三条承重口径：
//  1. **行内元素之间的空白不许动**：`<span>a</span> <span>b</span>` 中间那个空格真会渲染出来，
//     把它折行或删掉就把「a b」变成「ab」。所以只有块级边界才换行，一串行内内容永远留在一行上。
//  2. **不解析、不补全、不转义**：属性值、实体、注释内容一律照抄，只有元素边界才动。
//     这包是排版器不是 HTML 解析器——把它当解析器用会引入它自己都不保证的行为。
//  3. **幂等**：排过的文本再过一遍必须逐字节相同（显示读的是它、保存写回的也是它，
//     不幂等的话每存一次缩进就漂一层）。
package htmlfmt

import (
	"strings"
	"unicode"
)

// indentUnit 一档缩进几个空格。两格与常见编辑器默认一致，也够看清十层嵌套。
const indentUnit = "  "

// 节点种类（parse 产出、render 按种类决定「独占一行」还是「并进行内串」）。
const (
	kindText     = iota // 文本
	kindSpace           // 纯空白文本：自己不输出，只让相邻两段行内内容之间留一个空格
	kindTag             // 普通元素（有子节点与结束标签）
	kindVoid            // 空元素（br/img/input/meta/hr…），没有结束标签
	kindRaw             // 内容按字面读的元素（style/script/textarea），其中的 '<' 不当标签
	kindVerbatim        // 内容原样输出的元素（pre），空白有意义
	kindComment         // <!-- … -->
	kindDecl            // <!doctype …> 与其它 <! 开头的声明
)

// voidTags 空元素清单：它们不可能有结束标记，所以永远不往里缩进。
var voidTags = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true, "hr": true, "img": true,
	"input": true, "keygen": true, "link": true, "meta": true, "param": true,
	"source": true, "track": true, "wbr": true,
}

// inlineTags 行内元素：它们之间的空白会真的渲染成一个空格，因此一整串留在同一行。
// 清单按 HTML 的 phrasing content 给，另加 `title`（内容只有文字，独占一行比拆开好读）。
var inlineTags = map[string]bool{
	"a": true, "abbr": true, "b": true, "bdi": true, "bdo": true, "br": true, "cite": true,
	"code": true, "data": true, "dfn": true, "em": true, "i": true, "img": true, "input": true,
	"kbd": true, "label": true, "mark": true, "meter": true, "output": true, "q": true,
	"rp": true, "rt": true, "ruby": true, "s": true, "samp": true, "select": true, "small": true,
	"span": true, "strong": true, "sub": true, "sup": true, "textarea": true, "time": true,
	"title": true, "u": true, "var": true, "wbr": true,
}

// rawTextTags 内容按字面读到配对结束标签为止的元素名（其中的 '<' 不是标签）。
var rawTextTags = map[string]bool{"style": true, "script": true, "textarea": true}

// verbatimTags 内容原样输出的元素名：pre 里的换行与空格就是用户要看到的东西，折一行就变了。
var verbatimTags = map[string]bool{"pre": true}

// node 排版树里的一个节点。字段只在 parse 里写、render 里读，没有并发。
type node struct {
	kind     int
	name     string // 元素名（小写）；文本/声明/注释类为空
	open     string // 开标签原文，含 '<' 与 '>'（照抄，不重排属性）
	endTag   string // 结束标签原文（照抄；源里没有则由 closeOf 补一枚）
	text     string // 文本内容 / 原始内容 / 注释与声明的整段原文
	leadWS   bool   // 这段文本原文以空白开头（决定相邻行内片段之间要不要补一个空格）
	trailWS  bool   // 这段文本原文以空白结尾
	children []*node
}

// Format 把一坨 HTML 排成多行文本。空串与纯空白原样返回空串。
//
// 保证：只重排空白、不改字符（判据在测试里：去掉全部空白后与输入逐字节相同），且幂等。
func Format(src string) string {
	if strings.TrimSpace(src) == "" {
		return ""
	}
	var b strings.Builder
	renderList(&b, parse(src), 0)
	return strings.TrimRight(b.String(), "\n")
}

// ─────────────────────────────────────────────────────────── 读入

// parse 线性扫一遍源码建成排版树。它不是校验器：标签不配对时按「就近同名出栈」处理，
// 栈里找不到同名元素就丢弃那枚游离的结束标签（保住结构比保住那一串字节重要——源里本来就没这棵树）。
func parse(src string) []*node {
	var roots []*node
	var stack []*node
	add := func(n *node) {
		if p := last(stack); p != nil {
			p.children = append(p.children, n)
			return
		}
		roots = append(roots, n)
	}
	addText := func(s string) {
		if s == "" {
			return
		}
		n := &node{kind: kindText, text: s, leadWS: isSpace(rune(s[0])), trailWS: isSpace(rune(s[len(s)-1]))}
		if strings.TrimSpace(s) == "" {
			n.kind = kindSpace
		}
		add(n)
	}
	for i := 0; i < len(src); {
		lt := strings.IndexByte(src[i:], '<')
		if lt < 0 {
			addText(src[i:])
			break
		}
		addText(src[i : i+lt])
		i += lt
		if strings.HasPrefix(src[i:], "<!--") {
			end := strings.Index(src[i+4:], "-->")
			if end < 0 {
				addText(src[i:])
				break
			}
			add(&node{kind: kindComment, text: src[i : i+4+end+3]})
			i += 4 + end + 3
			continue
		}
		if strings.HasPrefix(src[i:], "<!") {
			end := findTagEnd(src, i)
			if end < 0 {
				addText(src[i:])
				break
			}
			add(&node{kind: kindDecl, text: src[i : end+1]})
			i = end + 1
			continue
		}
		tok, next, ok := scanTag(src, i)
		if !ok {
			// 一个不成标签的 '<'（正文里的「小于号」）：照抄成文本，指针只走一格，别把后面整段吞掉。
			addText(src[i : i+1])
			i++
			continue
		}
		if tok.close {
			if k := findOpen(stack, tok.name); k >= 0 {
				stack[k].endTag = tok.raw
				stack = stack[:k]
			}
			i = next
			continue
		}
		n := &node{kind: tok.kind, name: tok.name, open: tok.raw}
		add(n)
		switch n.kind {
		case kindRaw, kindVerbatim:
			// 原始文本元素：内容挂到自己身上，指针跳到配对结束标签之后（它从不入栈）。
			body, endTag, end := readRawBody(src, next, n.name)
			n.text = body
			n.endTag = endTag
			next = end
		case kindVoid:
		default:
			stack = append(stack, n)
		}
		i = next
	}
	return roots
}

// tagTok scanTag 切出来的一枚标签。
type tagTok struct {
	name  string // 小写元素名
	raw   string // 标签原文（含 '<' '>'，属性照抄）
	close bool   // 是不是结束标签
	kind  int    // kindTag / kindVoid / kindRaw / kindVerbatim
}

// scanTag 从 src[i]（必为 '<'）切出一枚标签。ok=false 表示这不是标签（'<x' 这种残串、或没有收尾的 '>'）。
func scanTag(src string, i int) (tagTok, int, bool) {
	j := i + 1
	isClose := false
	if j < len(src) && src[j] == '/' {
		isClose = true
		j++
	}
	k := j
	for k < len(src) && isNameByte(src[k]) {
		k++
	}
	if k == j {
		return tagTok{}, i, false
	}
	name := strings.ToLower(src[j:k])
	end := findTagEnd(src, i)
	if end < 0 {
		return tagTok{}, i, false
	}
	raw := src[i : end+1]
	tok := tagTok{name: name, raw: raw, close: isClose}
	switch {
	case isClose:
		tok.kind = kindTag
	case voidTags[name] || selfClosing(raw):
		tok.kind = kindVoid
	case rawTextTags[name]:
		tok.kind = kindRaw
	case verbatimTags[name]:
		tok.kind = kindVerbatim
	default:
		tok.kind = kindTag
	}
	return tok, end + 1, true
}

// selfClosing  XHTML 写法的 `<br/>`：'>' 之前（跳过空白）是 '/'。
func selfClosing(raw string) bool {
	body := strings.TrimRight(raw[:len(raw)-1], " \t\r\n")
	return strings.HasSuffix(body, "/")
}

// findTagEnd 找到这枚标签收尾的 '>'（跳过带引号的属性值里的 '>'，那不算结束）。找不到返回 -1。
func findTagEnd(src string, i int) int {
	var quote byte
	for j := i + 1; j < len(src); j++ {
		ch := src[j]
		switch {
		case quote != 0:
			if ch == quote {
				quote = 0
			}
		case ch == '"' || ch == '\'':
			quote = ch
		case ch == '>':
			return j
		}
	}
	return -1
}

// readRawBody 读原始文本元素（style / script / textarea）的内容与配对结束标签。
// 规范里这类元素合法的结束只有「</名字」这一种，所以这里不找 '>'、不认嵌套。
func readRawBody(src string, from int, name string) (body, endTag string, end int) {
	rest := src[from:]
	idx := indexFold(rest, "</"+name)
	if idx < 0 {
		return rest, "", len(src)
	}
	gt := strings.IndexByte(rest[idx:], '>')
	if gt < 0 {
		return rest[:idx], "", len(src)
	}
	return rest[:idx], rest[idx : idx+gt+1], from + idx + gt + 1
}

// findOpen 栈里最近一枚同名元素的层号（没有返回 -1）。
func findOpen(stack []*node, name string) int {
	for k := len(stack) - 1; k >= 0; k-- {
		if stack[k].name == name {
			return k
		}
	}
	return -1
}

// ─────────────────────────────────────────────────────────── 排出

// renderList 排一串兄弟节点：连续的行内片段并成一行，块级各占一行（并往里递归一层）。
func renderList(b *strings.Builder, list []*node, depth int) {
	var line strings.Builder
	flush := func() {
		if line.Len() > 0 {
			writeLine(b, depth, line.String())
			line.Reset()
		}
	}
	pendingSpace := false
	for _, n := range list {
		if n.kind == kindSpace {
			// 源里这段空白渲染出来就是一个空格：留到下一段行内内容前面补上。
			if line.Len() > 0 {
				pendingSpace = true
			}
			continue
		}
		if !isInline(n) {
			flush()
			pendingSpace = false
			renderBlock(b, n, depth)
			continue
		}
		if line.Len() > 0 && (pendingSpace || n.leadWS) {
			line.WriteString(" ")
		}
		pendingSpace = n.trailWS
		writeInline(&line, n)
	}
	flush()
}

// writeInline 把一段行内内容拼进当前行（元素自己递归收拢子节点，一整串不留换行）。
func writeInline(b *strings.Builder, n *node) {
	switch n.kind {
	case kindText:
		b.WriteString(collapseWS(n.text))
	case kindVoid:
		// 空元素没有结束标记，closeOf 那套「缺了就补一枚」对它不适用（补出来是 `</br>` 这种脏东西）。
		b.WriteString(inlineRun(n.open, n.children, n.endTag))
	case kindTag:
		b.WriteString(inlineRun(n.open, n.children, closeOf(n)))
	}
}

// inlineRun 把一串行内兄弟收拢成一行：开标签 + 内容 + 结束标签。
//
// 段与段之间要不要补那一格，判据与 renderList 完全一致（源里那段空白在不在），
// 两处各写一套就会有一处漏空格——`<b>张三</b> ｜ 岗位` 排出来变成 `</b>｜ 岗位`，
// 那是真的把「张三 ｜ 岗位」粘成了一坨（口径 1）。
func inlineRun(open string, list []*node, endTag string) string {
	var b strings.Builder
	b.WriteString(open)
	has := false
	pending := false
	for _, c := range list {
		if c.kind == kindSpace {
			if has {
				pending = true
			}
			continue
		}
		if has && (pending || c.leadWS) {
			b.WriteString(" ")
		}
		pending = c.trailWS
		writeInline(&b, c)
		has = true
	}
	b.WriteString(endTag)
	return b.String()
}

// renderBlock 排一枚块级节点：开标签一行、子节点递归一层、结束标签一行。
func renderBlock(b *strings.Builder, n *node, depth int) {
	switch n.kind {
	case kindDecl, kindComment:
		for _, l := range strings.Split(strings.TrimSpace(n.text), "\n") {
			writeLine(b, depth, strings.TrimSpace(l))
		}
	case kindVoid:
		writeLine(b, depth, n.open)
	case kindRaw:
		writeLine(b, depth, n.open)
		body := strings.TrimSpace(n.text)
		if body != "" {
			for _, l := range cssOrVerbatim(n.name, body) {
				writeLine(b, depth+1, l)
			}
		}
		writeLine(b, depth, closeOf(n))
	case kindVerbatim:
		// pre 里的空白有意义：整段原样落，只保证它自己那两枚标签各占一行。
		writeLine(b, depth, n.open)
		for _, l := range strings.Split(strings.TrimSuffix(n.text, "\n"), "\n") {
			b.WriteString(l + "\n")
		}
		writeLine(b, depth, closeOf(n))
	case kindTag:
		if inlineOnly(n.children) {
			// 整块只有行内内容（`<h1>张三</h1>`、`<td>2019</td>`）：拆成三行既读不出这是一句话，
			// 也让一屏放不下一份简历的正文；行内串永远留在一行上。
			writeLine(b, depth, inlineRun(n.open, n.children, closeOf(n)))
			return
		}
		writeLine(b, depth, n.open)
		renderList(b, n.children, depth+1)
		writeLine(b, depth, closeOf(n))
	}
}

// cssOrVerbatim 原始文本元素的内容怎么落行：style 走样式表排版，script 那类只去首尾空白。
func cssOrVerbatim(name, body string) []string {
	if name == "style" {
		return formatCSS(body)
	}
	return strings.Split(body, "\n")
}

// closeOf 结束标签原文；源里缺就按名字补一枚（输入本来就不是合法文档，补上只为输出合法）。
func closeOf(n *node) string {
	if n.endTag != "" {
		return n.endTag
	}
	return "</" + n.name + ">"
}

// isInline 这一段能不能并进当前行。flow-only 的元素（整棵子树没有块级）才算行内。
func isInline(n *node) bool {
	switch n.kind {
	case kindText, kindSpace:
		return true
	case kindVoid:
		return inlineTags[n.name]
	case kindTag:
		return inlineTags[n.name] && inlineOnly(n.children)
	default:
		return false
	}
}

// inlineOnly 这一串兄弟里是不是只有行内内容（夹着块级元素、注释、原始内容就不算）。
func inlineOnly(list []*node) bool {
	for _, c := range list {
		if !isInline(c) {
			return false
		}
	}
	return true
}

// writeLine 落一行：行内容为空就什么都不写（不产生只有缩进的空行）。
func writeLine(b *strings.Builder, depth int, line string) {
	line = strings.TrimRight(line, " \t")
	if line == "" {
		return
	}
	b.WriteString(strings.Repeat(indentUnit, depth))
	b.WriteString(line)
	b.WriteString("\n")
}

// ─────────────────────────────────────────────────────────── 样式表

// formatCSS 把一坨压成一行的样式表排成「一条声明一行、嵌套块往里缩一档」。
//
// 三条判据（都有用例钉着）：
//  1. **字符串与注释里一个字符都不动**：`content:"a;b"` 与 `url("x; y")` 里的分号不是分隔符；
//  2. **url(...) 不带引号时也整段照抄**：`url(a b.png)` 里的空格不能被折叠掉；
//  3. 只往「块边界、声明结束」这两处插换行，其余空白折叠成单格——CSS 本来就折叠空白，
//     所以这一步不改变任何一条规则的取值。
func formatCSS(css string) []string {
	var lines []string
	var cur strings.Builder
	depth := 0
	flush := func(ind int) {
		s := strings.TrimRight(cur.String(), " \t")
		cur.Reset()
		if s == "" {
			return
		}
		lines = append(lines, strings.Repeat(indentUnit, ind)+s)
	}
	rs := []rune(css)
	inStr := rune(0)
	inComment := false
	for i := 0; i < len(rs); i++ {
		ch := rs[i]
		switch {
		case inComment:
			cur.WriteRune(ch)
			if ch == '*' && i+1 < len(rs) && rs[i+1] == '/' {
				cur.WriteRune('/')
				i++
				inComment = false
			}
			continue
		case inStr != 0:
			cur.WriteRune(ch)
			if ch == '\\' && i+1 < len(rs) {
				cur.WriteRune(rs[i+1])
				i++
			} else if ch == inStr {
				inStr = 0
			}
			continue
		}
		switch {
		case ch == '/' && i+1 < len(rs) && rs[i+1] == '*':
			cur.WriteString("/*")
			i++
			inComment = true
		case ch == '"' || ch == '\'':
			inStr = ch
			cur.WriteRune(ch)
		case ch == 'u' || ch == 'U':
			// url( … )：括号内整段照抄（文件名里可能带空格）。
			lit, adv, ok := readURLPart(rs, i)
			if ok {
				cur.WriteString(lit)
				i += adv - 1
			} else {
				cur.WriteRune(ch)
			}
		case unicode.IsSpace(ch):
			if cur.Len() > 0 {
				// 只留一格，且挨着 { } ; 的空白直接丢（它们后面必定换行）。
				if n := i + 1; n < len(rs) && !unicode.IsSpace(rs[n]) && rs[n] != '{' && rs[n] != '}' && rs[n] != ';' {
					cur.WriteRune(' ')
				}
			}
		case ch == '{':
			cur.WriteString(" {")
			flush(depth)
			depth++
		case ch == '}':
			flush(depth)
			if depth > 0 {
				depth--
			}
			cur.WriteString("}")
			flush(depth)
		case ch == ';':
			cur.WriteString(";")
			flush(depth)
		default:
			cur.WriteRune(ch)
		}
	}
	flush(depth)
	return lines
}

// readURLPart 从 rs[i] 起读一段 `url(...)`（含括号，括号内原样），返回原文、消耗长度、是否成立。
func readURLPart(rs []rune, i int) (string, int, bool) {
	j := i
	for j < len(rs) && j < i+3 && (rs[j] == 'u' || rs[j] == 'U' || rs[j] == 'r' || rs[j] == 'R' ||
		rs[j] == 'l' || rs[j] == 'L') {
		j++
	}
	if j-i < 3 || j >= len(rs) || rs[j] != '(' {
		return "", 0, false
	}
	for k := j + 1; k < len(rs); k++ {
		if rs[k] == ')' {
			return string(rs[i : k+1]), k + 1 - i, true
		}
	}
	return "", 0, false
}

// ─────────────────────────────────────────────────────────── 小工具

// collapseWS 把一段文本里的连续空白收成单个空格并去首尾：HTML 自己就是这么折叠空白的，
// 所以这一步不改变渲染结果（`&nbsp;` 是实体、不是空白字符，原样留着）。
func collapseWS(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// last 栈顶元素（空栈返回 nil）。
func last(stack []*node) *node {
	if len(stack) == 0 {
		return nil
	}
	return stack[len(stack)-1]
}

// isNameByte 标签名字节（元素名与命名空间前缀用的那几种）。
func isNameByte(ch byte) bool {
	return ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' ||
		ch == '-' || ch == '_' || ch == ':'
}

// isSpace 一个字符是不是 HTML 意义上的空白。
func isSpace(ch rune) bool { return unicode.IsSpace(ch) }

// indexFold 大小写无关地找子串（结束标签写成 </STYLE> 也要认）。
func indexFold(s, sub string) int {
	return strings.Index(strings.ToLower(s), strings.ToLower(sub))
}
