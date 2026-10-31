// Package impl 各文档格式的引擎实现：docx / pptx / xlsx / pdf 的读取、新建与定点改写。
//
// 本文件是 OOXML 的三份「旁证」part——样式表、编号表、关系表。
// 读正文之前必须先把它们读明白，否则正文里的 w:pStyle w:val="1" 只是个字符串，
// 无从判断它到底是「标题 1」还是用户自定义的「我的粗体小标题」。
package impl

import (
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
)

// styleInfo word/styles.xml 里一条样式定义的关键事实。
type styleInfo struct {
	ID         string
	Name       string
	OutlineLvl int
	HasOutline bool
	BasedOn    string
	Type       string // paragraph / character / table / numbering
}

// styles 样式 ID → 定义。
type styles map[string]styleInfo

// parseStyles 读样式表。缺失该 part 时返回空表而不是报错：
// 空表会让所有段落按普通段落处理，这比整份文档读不出来更接近用户预期。
func parseStyles(raw []byte) styles {
	out := styles{}
	root, err := ooxml.ParseTree(raw)
	if err != nil {
		return out
	}
	for _, s := range root.All("style") {
		si := styleInfo{ID: s.Attr("styleId"), Type: s.Attr("type")}
		if n := s.FirstChild("name"); n != nil {
			si.Name = n.Attr("val")
		}
		if pPr := s.FirstChild("pPr"); pPr != nil {
			if ol := pPr.FirstChild("outlineLvl"); ol != nil {
				if v, err := strconv.Atoi(ol.Attr("val")); err == nil {
					si.OutlineLvl, si.HasOutline = v, true
				}
			}
		}
		if b := s.FirstChild("basedOn"); b != nil {
			si.BasedOn = b.Attr("val")
		}
		out[si.ID] = si
	}
	return out
}

// HeadingLevel 该样式是不是标题、几级。
//
// 判据顺序是这条链上最容易写错的一处：**先 outlineLvl，后样式名**。
// 中文文档里样式名是「标题 1」而不是 "Heading 1"，且大量文档套用自定义样式名
// （"报告标题"之类却设了大纲级别）。只按名字匹配的写法拿英文样本测试全绿，
// 换一份中文文档就整篇降级成普通段落——而且不报错，属于静默失效。
func (st styles) HeadingLevel(styleID string, seen int) (int, bool) {
	s, ok := st[styleID]
	if !ok {
		return 0, false
	}
	if s.HasOutline {
		if lvl, ok := outlineHeadingLevel(s.OutlineLvl); ok {
			return lvl, true
		}
		// 8 是正文级：它说的是「这段不进货架」，不是「标题 9」。这里不 return，
		// 继续按样式名判——一份设了正文级、名字却叫「标题 1」的样式仍是标题。
	}
	if lvl, ok := headingLevelByName(s.Name); ok {
		return lvl, true
	}
	// 样式没定义大纲级别时顺着 basedOn 往上找一层（自定义标题样式常基于 Heading N）。
	// 只走一层并且显式防环：basedOn 互相指向的样式表在真实文件里出现过，递归会当场栈溢出。
	if s.BasedOn != "" && seen < 1 {
		if lvl, ok := st.HeadingLevel(s.BasedOn, seen+1); ok {
			return lvl, true
		}
	}
	return 0, false
}

// outlineHeadingLevel 大纲级别 → Markdown 的 # 级数。
//
// 两个格式族在同一个数上表示同一件事：OOXML 的 <w:outlineLvl w:val="8"/> 与
// .doc 的 sprmPOutLvl=8 都是**正文级**（规范里 0..8，8 表示不进大纲）。
// 不夹这一把的话 val=8 会变成「######」——正文段落凭空多出六条 #，
// 而 docx 与 .doc 各自夹一次就会夹成两个不同的界。
const bodyOutlineLvl = 8

func outlineHeadingLevel(lvl int) (int, bool) {
	if lvl < 0 || lvl >= bodyOutlineLvl {
		return 0, false
	}
	return lvl + 1, true // OOXML 的 outlineLvl 从 0 起，Markdown 的 # 从 1 起
}

// headingLevelByName 样式名 → 级别，覆盖中英文名与本地化写法。
// 只有在样式没带 outlineLvl 时才走到这里（见 HeadingLevel 的判据顺序）。
func headingLevelByName(name string) (int, bool) {
	n := normalizeStyleName(name)
	for _, p := range []string{"heading", "标题", "章节标题", "副标题"} {
		if !strings.HasPrefix(n, p) {
			continue
		}
		if lvl, ok := levelToken(n[len(p):]); ok {
			return lvl, true
		}
	}
	if n == "title" || n == "文档标题" || n == "标题" {
		return 1, true
	}
	if n == "subtitle" || n == "副标题" {
		return 2, true
	}
	return 0, false
}

// normalizeStyleName 去空白、小写、全角数字转半角——样式名在人手里写过多少种形状都有可能，
// "Heading 1" / "heading1" / "标题　1"（全角空格）都得落到同一个判据上。
func normalizeStyleName(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(s)) {
		switch {
		case r == ' ' || r == '\t' || r == '\u3000' || r == '-':
			continue
		case r >= '０' && r <= '９':
			b.WriteRune(rune('0' + (r - '０')))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// levelToken 把样式名后缀解析成 1..6 级。
func levelToken(tok string) (int, bool) {
	if tok == "" {
		return 0, false
	}
	if n, err := strconv.Atoi(tok); err == nil && n >= 1 && n <= 6 {
		return n, true
	}
	// 汉字与罗马数字在中文模板里常见（"标题一"、"headingⅰ"）
	switch tok {
	case "一", "i", "ⅰ":
		return 1, true
	case "二", "ii", "ⅱ":
		return 2, true
	case "三", "iii", "ⅲ":
		return 3, true
	case "四", "iv", "ⅳ":
		return 4, true
	case "五", "v", "ⅴ":
		return 5, true
	case "六", "vi", "ⅵ":
		return 6, true
	}
	return 0, false
}

// BlockStyleKind 段落样式里除标题以外会影响 Markdown 形状的那几种。
type BlockStyleKind int

const (
	KindParagraph BlockStyleKind = iota
	KindQuote
	KindCode
)

// StyleKind 认块引用与代码块样式（同样中英双名）。
func (st styles) StyleKind(styleID string) BlockStyleKind {
	s, ok := st[styleID]
	if !ok {
		return KindParagraph
	}
	n := strings.ToLower(strings.TrimSpace(s.Name))
	switch n {
	case "quote", "intense quote", "blocktext", "块引用", "引用", "明显引用":
		return KindQuote
	case "sourcecode", "source code", "htmlpreformatted", "preformatted", "代码", "源代码":
		return KindCode
	}
	switch {
	case strings.Contains(n, "quote") || strings.Contains(n, "引用"):
		return KindQuote
	case strings.Contains(n, "code") || strings.Contains(n, "代码"):
		return KindCode
	}
	return KindParagraph
}

// numLevel 编号表里某一层级的画法。
type numLevel struct {
	NumFmt  string // bullet / decimal / lowerLetter / upperRoman / none …
	LvlText string // "%1." 这类模板，%1 是第 1 层序号
	Start   int
}

// numbering word/numbering.xml 的两级映射：numId → abstractNumId → 层级表。
type numbering struct {
	byNum     map[int][]numLevel
	byAbtract map[string][]numLevel
}

func parseNumbering(raw []byte) numbering {
	n := numbering{byNum: map[int][]numLevel{}, byAbtract: map[string][]numLevel{}}
	root, err := ooxml.ParseTree(raw)
	if err != nil {
		return n
	}
	for _, abs := range root.All("abstractNum") {
		id := abs.Attr("abstractNumId")
		var levels []numLevel
		for _, lvl := range abs.All("lvl") {
			i, _ := strconv.Atoi(lvl.Attr("ilvl"))
			l := numLevel{}
			if f := lvl.FirstChild("numFmt"); f != nil {
				l.NumFmt = f.Attr("val")
			}
			if t := lvl.FirstChild("lvlText"); t != nil {
				l.LvlText = t.Attr("val")
			}
			for len(levels) <= i {
				levels = append(levels, numLevel{})
			}
			levels[i] = l
		}
		n.byAbtract[id] = levels
	}
	for _, num := range root.All("num") {
		id, err := strconv.Atoi(num.Attr("numId"))
		if err != nil {
			continue
		}
		absRef := num.FirstChild("abstractNumId")
		if absRef == nil {
			continue
		}
		n.byNum[id] = n.byAbtract[absRef.Attr("val")]
	}
	return n
}

// Level 取某编号列在某层级的画法。
func (n numbering) Level(numID, ilvl int) (numLevel, bool) {
	levels, ok := n.byNum[numID]
	if !ok || ilvl < 0 || ilvl >= len(levels) {
		return numLevel{}, false
	}
	return levels[ilvl], true
}

// IsBullet 该层级画的是项目符号还是序号。
// 认不出来的时候按项目符号处理更安全：编号列表被画成 `-` 只是不够精确，
// 而项目符号被画成 `1.` 会在 Markdown 里造出一份并不存在的有序清单。
func (l numLevel) IsBullet() bool {
	switch strings.ToLower(l.NumFmt) {
	case "bullet", "none", "":
		return true
	case "decimal", "decimalzero", "decimalenclosedparen", "decimalfullstop",
		"lowerletter", "upperletter", "lowerroman", "upperroman":
		return false
	}
	return true
}

// Marker 从 lvlText 模板推出这一项的前缀。
//
// 真实编号（1. / a) / ⅰ.）由调用方按计数器传入，因为 lvlText 里的 %1 指的是
// 「第 1 层当前的计数」，那个状态只有遍历时才知道。
func (l numLevel) Marker(numAtLevel func(ilvl int) int) (string, bool) {
	if l.IsBullet() {
		return "-", true
	}
	tmpl := l.LvlText
	if tmpl == "" {
		tmpl = "%1."
	}
	var b strings.Builder
	for i := 0; i < len(tmpl); i++ {
		if tmpl[i] == '%' && i+1 < len(tmpl) {
			if d, err := strconv.Atoi(string(tmpl[i+1])); err == nil && d >= 1 {
				b.WriteString(strconv.Itoa(numAtLevel(d - 1)))
				i++
				continue
			}
		}
		b.WriteByte(tmpl[i])
	}
	return strings.TrimSpace(b.String()), true
}

// 关系表本身（rId → 目标/模式）与「把目标折成包内路径」都在 docproc/ooxml 那一份里：
// 本模块的读侧与 wordproc 的版式读数是同一张表的两个读者，两处各写一份折叠规则时
// "../media/image1.png" 就会一边折对、一边查不到。见 ooxml.RelPart 的注释。
