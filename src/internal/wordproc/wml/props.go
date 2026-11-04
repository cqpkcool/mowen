package wml

// 属性读侧：把 pPr / rPr / sectPr 里真实写着的字节读回**稀疏补丁**。
//
// 为什么读侧要产出和写侧一样的 *T 形状：合并（overlay）就不需要第二套机制——
// 「现有版式」与「要改的版式」同形，patch 里非 nil 的字段顶掉 base 的同名字段即可。
// 更要命的是发射器只能整枚重写打包元素（w:spacing 一枚元素装四枚属性），
// 没有这份读侧，「只改行距」就会把该段的段前段后距顺手抹成「没写」。
//
// 只读文件真写了的那些：读侧一律不替 Word 补默认值。默认值属于读数（Layout）那一层，
// 混进补丁的话，一次「读→合并→写」就会把整篇的默认版式当成直接格式写进每一段。

import (
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// AttrSet 一枚起始标签上的属性表，键用 local 名（前缀丢掉）。
//
// 为什么不直接用 docproc/ooxml.Attr：那个函数按 `name="` 找子串，
// 传 "val" 时会连带命中 w:val、a:val 之外的任何 *val*（属性名以 val 结尾就中招）。
// 属性名必须整段配上，所以这里自己扫一遍标签——它只跑在属性元素上，一趟几十枚，不心疼。
type AttrSet struct {
	vals map[string]string
	// 同名两枚（带前缀与不带前缀）时带前缀的那枚占住 local 键。
	// 规则与 docproc/ooxml.ParseTree 的建树处一致，两处不能一个认前缀一个认裸名。
	spaced map[string]bool
}

func (a AttrSet) Get(local string) string  { return a.vals[local] }
func (a AttrSet) has(local string) bool    { _, ok := a.vals[local]; return ok }
func (a AttrSet) Num(local string) float64 { v, _ := a.NumOK(local); return v }

func (a AttrSet) NumOK(local string) (float64, bool) {
	s := strings.TrimSpace(a.vals[local])
	if s == "" {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return f, true
}

func (a AttrSet) IntOK(local string) (int, bool) {
	f, ok := a.NumOK(local)
	if !ok {
		return 0, false
	}
	return int(f), true // 属性里的整数不会有小数部分；有也按截断读，与 Word 一致
}

// attrsOf 解析一枚元素的起始标签。
func AttrsOf(raw []byte, e ooxml.Element) AttrSet {
	tag := raw[e.Start:e.Open]
	a := AttrSet{vals: map[string]string{}, spaced: map[string]bool{}}
	i := 0
	for i < len(tag) && !isSpaceByte(tag[i]) {
		i++ // '<' + 元素名
	}
	for i < len(tag) {
		for i < len(tag) && isSpaceByte(tag[i]) {
			i++
		}
		if i >= len(tag) || tag[i] == '/' || tag[i] == '>' {
			return a
		}
		nameStart := i
		for i < len(tag) && !isSpaceByte(tag[i]) && tag[i] != '=' {
			i++
		}
		name := string(tag[nameStart:i])
		for i < len(tag) && isSpaceByte(tag[i]) {
			i++
		}
		if i >= len(tag) || tag[i] != '=' {
			return a // 没有 '=' 就不是合法属性（严格 Word 文件不会出现），到此为止
		}
		i++
		val, next, ok := attrValue(tag, i)
		if !ok {
			return a
		}
		i = next
		if name == "xmlns" || strings.HasPrefix(name, "xmlns:") {
			continue // 命名空间声明不是属性表的一部分
		}
		local := name
		prefixed := false
		if c := strings.IndexByte(name, ':'); c >= 0 {
			local, prefixed = name[c+1:], true
		}
		if _, dup := a.vals[local]; dup && (!prefixed || a.spaced[local]) {
			continue // 已有带前缀的那枚不被裸名顶掉
		}
		a.vals[local] = ooxml.UnescapeXMLText(val)
		a.spaced[local] = prefixed
	}
	return a
}

// attrValue 从引号处往后取属性值，返回值与消费到的位置。
// 认双引号、单引号两种；没有引号的写法在这里不当合法，直接收摊。
func attrValue(tag []byte, i int) (string, int, bool) {
	if i >= len(tag) || (tag[i] != '"' && tag[i] != '\'') {
		return "", i, false
	}
	q := tag[i]
	i++
	start := i
	for i < len(tag) && tag[i] != q {
		i++
	}
	if i >= len(tag) {
		return "", i, false // 引号没闭合：文件坏了，别再往下猜
	}
	return string(tag[start:i]), i + 1, true
}

func isSpaceByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\r' || b == '\n'
}

// onOffOf 读一枚开关元素的 w:val。
// 出处：wordcraft crates/docx/src/units.rs:60 的 on_off——**没写 w:val 就是「开」**，
// 这正是 <w:b/> 与 <w:b w:val="0"/> 一对一对出现的原因。
func OnOffOf(a AttrSet) *bool {
	if !a.has("val") {
		return PBool(true)
	}
	return onOffValue(a.Get("val"))
}

// onOffValue 把一枚「开/关」字面值换成布尔。供 w:val 之外的开关属性用
// （w:cols 的 sep= 就是直接带值，没有 val 这一层）。
func onOffValue(s string) *bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "0", "false", "off", "no", "none":
		return PBool(false)
	default:
		return PBool(true)
	}
}

// childAttrs 取容器下某枚子元素的属性表。不存在返回第二个 false。
func ChildAttrs(raw []byte, container *Node, local string) (AttrSet, bool) {
	c := container.Child(local)
	if c == nil {
		return AttrSet{}, false
	}
	return AttrsOf(raw, c.Element), true
}

// toggleOf 把容器里的开关元素读成 *bool；容器或该元素不存在返回 nil（＝没意见）。
func toggleOf(raw []byte, container *Node, local string) *bool {
	if container == nil {
		return nil
	}
	a, ok := ChildAttrs(raw, container, local)
	if !ok {
		return nil
	}
	return OnOffOf(a)
}

// ──── 字符属性（CT_RPr）────

// latinFontOf 西文这一支的取层次序，逐条照被移植那份（源: wordcraft
// crates/docx/src/read/props.rs:145-165）：
// `asciiTheme` → `ascii` → `hAnsiTheme` → `hAnsi` → 按 `w:hint` 顶替那两枚别族字体名。
// 主题那一支解不出（没有 latinOf、或那一枚面是空串）就接着往下走，与那儿的 or_else 链同形。
//
// 最后那一支为什么要照搬：中文模板的 Normal 样式常常只写 `w:eastAsia` 与 `w:hint="eastAsia"`，
// 一个字面西文名都不给。丢掉这一支就会把「这格其实指了宋体」读成「什么都没指」，
// 于是整页落回浏览器的缺省面；而那一句注释在被移植那份里就写在代码上
// （props.rs:156-160：只有 hint 指过去时才让别族字体名顶上来）。
func latinFontOf(a AttrSet, latinOf func(string) string) string {
	themed := func(name string) string {
		if latinOf == nil {
			return ""
		}
		return latinOf(a.Get(name))
	}
	hinted := func() string {
		switch a.Get("hint") {
		case "eastAsia":
			return a.Get("eastAsia")
		case "cs":
			return a.Get("cs")
		}
		return ""
	}
	for _, step := range []func() string{
		func() string { return themed("asciiTheme") },
		func() string { return a.Get("ascii") },
		func() string { return themed("hAnsiTheme") },
		func() string { return a.Get("hAnsi") },
		hinted,
	} {
		if s := strings.TrimSpace(step()); s != "" {
			return s
		}
	}
	return ""
}

// ReadCharPr 一个 w:rPr 的字符属性读数，**不**解主题（西文那一支只看字面名）。
//
// 谁该用它：写侧的合并底（docx_format.go 那处）与任何「文件原本写了什么」的读数。
// 要按主题解出真字体名（预览、回显）用 ReadCharPrTheme。
func ReadCharPr(raw []byte, rPr *Node) spi.CharPatch {
	return ReadCharPrTheme(raw, rPr, nil)
}

// ReadCharPrTheme 与 ReadCharPr 同一条链，只多一枚主题解法。
//
// latinOf 把 `w:asciiTheme`／`w:hAnsiTheme` 那两枚记号解成字体名（解不出回空串）；传 nil 就是
// 「这份文件没有主题」，读出的形状与 ReadCharPr 逐字相同。为什么要分这两个入口而不是在
// ReadCharPr 里塞一个全局主题表：**写侧合并**用的是 ReadCharPr（docx_format.go 那处），
// 它要是拿到解出来的字面名，那么下一次 patch 点到字体那一族（例如只改中日韩那一支）时，
// 「等线」这样一枚 `w:ascii` 会被同一枚 w:rFonts 一起硬写进那一格——CharSlots 发射的是 merged 的全量
// （源: emit.go 那句 `if patch.Font != nil || patch.FontEastAsia != nil`）。
// 而文件原本说的是「跟着主题走」：改完主题名就跟着变的那种格，被钉死成一枚死字体。
// 读侧（版式与回显）才传 latinOf。
func ReadCharPrTheme(raw []byte, rPr *Node, latinOf func(string) string) spi.CharPatch {
	var p spi.CharPatch
	if rPr == nil {
		return p
	}
	if a, ok := ChildAttrs(raw, rPr, "rFonts"); ok {
		if s := latinFontOf(a, latinOf); s != "" {
			p.Font = PStr(s)
		}
		if s := a.Get("eastAsia"); s != "" {
			p.FontEastAsia = PStr(s)
		}
	}
	if a, ok := ChildAttrs(raw, rPr, "sz"); ok {
		if v, ok2 := a.NumOK("val"); ok2 {
			p.SizePt = PFloat(spi.PtFromHalfPoints(int64(v)))
		}
	}
	p.Bold = toggleOf(raw, rPr, "b")
	p.Italic = toggleOf(raw, rPr, "i")
	p.Strike = toggleOf(raw, rPr, "strike")
	p.Caps = toggleOf(raw, rPr, "caps")
	p.SmallCaps = toggleOf(raw, rPr, "smallCaps")
	p.Hidden = toggleOf(raw, rPr, "vanish")
	if a, ok := ChildAttrs(raw, rPr, "u"); ok {
		// <w:u/> 不带 val 时是「单下划线」，与开关元素同一条缺省规则。
		v := a.Get("val")
		if v == "" {
			v = "single"
		}
		p.Underline = PStr(v)
	}
	for _, q := range []struct {
		local string
		dst   **string
	}{
		{"color", &p.Color}, {"highlight", &p.Highlight}, {"vertAlign", &p.VertAlign},
	} {
		if a, ok := ChildAttrs(raw, rPr, q.local); ok {
			if s := a.Get("val"); s != "" {
				*q.dst = PStr(s)
			}
		}
	}
	if a, ok := ChildAttrs(raw, rPr, "spacing"); ok {
		if v, ok2 := a.NumOK("val"); ok2 {
			p.SpacingPt = PFloat(spi.PtFromTwips(int64(v)))
		}
	}
	if a, ok := ChildAttrs(raw, rPr, "w"); ok {
		if v, ok2 := a.NumOK("val"); ok2 {
			p.ScalePct = PFloat(v)
		}
	}
	if a, ok := ChildAttrs(raw, rPr, "kern"); ok {
		if v, ok2 := a.NumOK("val"); ok2 {
			p.KernPt = PFloat(spi.PtFromHalfPoints(int64(v)))
		}
	}
	return p
}

// ShadeFill 读一枚 w:shd 的实心底色，返回六位十六进制（不带 #）；读不出一句实话就回空串。
//
// 出处：ECMA-376 §17.3.2.28 的 CT_Shd 有三枚属性——w:val（图案名）、w:color（图案线色）、
// w:fill（底色）。Word 的「底纹」对话框往这三处写：实色那一档是 val="clear" + fill=色号。
// 这里只认实色那两档：val 缺省或 "clear" 才把 fill 当实心递出去；val 写着 pct25/diagStripe
// 这类图案时 Word 画的是**筛着那层色的点子**，不是一块实心——版式 HTML 的 background-color
// 只能表达实心，把图案冒充实色就是画假话，所以那种格子宁可不画。
//
// 取值还要过十六进制这道闸：这一串要直接落进 style 属性里，文件写着什么都不许越过那道闸。
// w:fill="auto"（按文字色自动配底）也不参与：那是 Word 自己的算法，我们算不出同一枚色。
func ShadeFill(raw []byte, parent *Node) string {
	a, ok := ChildAttrs(raw, parent, "shd")
	if !ok {
		return ""
	}
	if v := a.Get("val"); v != "" && !strings.EqualFold(v, "clear") {
		return ""
	}
	f := a.Get("fill")
	if len(f) != 6 || !isHex6(f) {
		return ""
	}
	return strings.ToUpper(f)
}

// isHex6 恰好六位十六进制数字。
func isHex6(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// ──── 段落属性（CT_PPrBase）────

func ReadParaPr(raw []byte, pPr *Node) spi.ParaPatch {
	var p spi.ParaPatch
	if pPr == nil {
		return p
	}
	if a, ok := ChildAttrs(raw, pPr, "pStyle"); ok {
		if s := a.Get("val"); s != "" {
			p.StyleID = PStr(s)
		}
	}
	if a, ok := ChildAttrs(raw, pPr, "jc"); ok {
		if s := a.Get("val"); s != "" {
			p.Align = PStr(s)
		}
	}
	if a, ok := ChildAttrs(raw, pPr, "spacing"); ok {
		if v, ok2 := a.NumOK("before"); ok2 {
			p.SpaceBeforePt = PFloat(spi.PtFromTwips(int64(v)))
		}
		if v, ok2 := a.NumOK("after"); ok2 {
			p.SpaceAfterPt = PFloat(spi.PtFromTwips(int64(v)))
		}
		if l, ok2 := a.NumOK("line"); ok2 {
			p.Line = pline(lineSpacingFrom(a.Get("lineRule"), l))
		}
	}
	if a, ok := ChildAttrs(raw, pPr, "ind"); ok {
		readIndent(a, &p)
	}
	p.KeepNext = toggleOf(raw, pPr, "keepNext")
	p.KeepLines = toggleOf(raw, pPr, "keepLines")
	p.WidowControl = toggleOf(raw, pPr, "widowControl")
	p.PageBreakBefore = toggleOf(raw, pPr, "pageBreakBefore")
	p.Kinsoku = toggleOf(raw, pPr, "kinsoku")
	p.WordWrap = toggleOf(raw, pPr, "wordWrap")
	p.SnapToGrid = toggleOf(raw, pPr, "snapToGrid")
	p.ContextualSpacing = toggleOf(raw, pPr, "contextualSpacing")
	if a, ok := ChildAttrs(raw, pPr, "outlineLvl"); ok {
		if v, ok2 := a.IntOK("val"); ok2 {
			p.OutlineLevel = PInt(v)
		}
	}
	readParaBorders(raw, pPr, &p)
	return p
}

// readParaBorders w:pBdr 的四条边，形状与 w:tcBorders 同一套元素名（top/bottom/left/right，
// start/end 是它们的同义写法）。
//
// 与格边框那条最关键的分歧：cellBordersOf 给缺席的边留的是**零值** spi.Border（Val==""，
// 后面靠 borderOr 拿表格内线补位）；这里缺席必须留 **nil 指针**——ParaPatch 是叠层的补丁形状，
// 「段自己没写这一边」与「段写了 w:val="none"」在 OverlayPara 里是两种意见：前者要让
// 样式链上那条线穿下来，后者要把链上那条盖掉。都填零值就等于每一段都对四边投了「没线」。
//
// w:space（线离文字多远）不读：本族文档里它是 0～1pt，而 CSS 的 border 本来就贴在行盒上，
// 差一磅看不出来，读进来反而要多养一枚没人用的字段。斜线那两枚（tl2br/tr2bl）CSS 画不出，
// 落在 switch 的默认分支上自然丢弃。
func readParaBorders(raw []byte, pPr *Node, p *spi.ParaPatch) {
	e := pPr.Child("pBdr")
	if e == nil {
		return
	}
	for _, k := range e.Children {
		dst := paraBorderSlot(p, k.Local)
		if dst == nil {
			continue
		}
		b := BorderOf(AttrsOf(raw, k.Element))
		*dst = &b
	}
}

// paraBorderSlot 段边框补丁里对应某一边的槽位；认不出来的名字返回 nil（＝不参与）。
// 写成函数而不是 spi.Border 的方法：与 borderOr 同一条理由，「怎么摊」属于读侧。
func paraBorderSlot(p *spi.ParaPatch, local string) **spi.Border {
	switch local {
	case "top":
		return &p.BorderTop
	case "bottom":
		return &p.BorderBottom
	case "left", "start":
		return &p.BorderLeft
	case "right", "end":
		return &p.BorderRight
	}
	return nil
}

// readIndent w:ind 的六枚属性。磅与字符两套单位同时在场时两套都读回来，
// 谁生效由 Word 判（它认 *Chars），读侧不自作主张丢一套——丢了就等于改了版式。
func readIndent(a AttrSet, p *spi.ParaPatch) {
	if v, ok := a.NumOK("left"); ok {
		p.IndentLeftPt = PFloat(spi.PtFromTwips(int64(v)))
	}
	if v, ok := a.NumOK("right"); ok {
		p.IndentRightPt = PFloat(spi.PtFromTwips(int64(v)))
	}
	// firstLine 与 hanging 是同一根轴的两个方向，读回来合成一枚带符号的值。
	if v, ok := a.NumOK("firstLine"); ok {
		p.IndentFirstPt = PFloat(spi.PtFromTwips(int64(v)))
	} else if v, ok := a.NumOK("hanging"); ok {
		p.IndentFirstPt = PFloat(-spi.PtFromTwips(int64(v)))
	}
	if v, ok := a.NumOK("leftChars"); ok {
		p.IndentLeftChars = PFloat(charsOf(v))
	}
	if v, ok := a.NumOK("rightChars"); ok {
		p.IndentRightChars = PFloat(charsOf(v))
	}
	if v, ok := a.NumOK("firstLineChars"); ok {
		p.IndentFirstChars = PFloat(charsOf(v))
	} else if v, ok := a.NumOK("hangingChars"); ok {
		p.IndentFirstChars = PFloat(-charsOf(v))
	}
}

// charsOf 把 *Chars 那套「百分之一字符」的整数记法换成字符数。
// 出处：wordcraft crates/docx/src/write/props.rs:336（hangingChars/firstLineChars 除以 100）。
func charsOf(hundredths float64) float64 { return hundredths / 100 }

// lineSpacingFrom 把 w:line 与 w:lineRule 还原成模型里的行距。
// 同一枚 w:line 在 auto 下是「每 1/240 磅」的倍数、在 exact/atLeast 下是 twips——
// 这就是为什么 LineSpacing 要带 Rule：只看数值无法判断单位。
// 出处：wordcraft crates/docx/src/write/props.rs:307。
func lineSpacingFrom(rule string, line float64) spi.LineSpacing {
	switch rule {
	case spi.LineRuleExact:
		return spi.LineSpacing{Rule: spi.LineRuleExact, Value: spi.PtFromTwips(int64(line))}
	case spi.LineRuleAtLeast:
		return spi.LineSpacing{Rule: spi.LineRuleAtLeast, Value: spi.PtFromTwips(int64(line))}
	default:
		return spi.LineSpacing{Rule: spi.LineRuleAuto, Value: line / 240}
	}
}

// ──── 节属性（CT_SectPr）────

func ReadSectPr(raw []byte, sect *Node) spi.PagePatch {
	var p spi.PagePatch
	if sect == nil {
		return p
	}
	if a, ok := ChildAttrs(raw, sect, "pgSz"); ok {
		if v, ok2 := a.NumOK("w"); ok2 {
			p.PageWPt = PFloat(spi.PtFromTwips(int64(v)))
		}
		if v, ok2 := a.NumOK("h"); ok2 {
			p.PageHPt = PFloat(spi.PtFromTwips(int64(v)))
		}
		if a.Get("orient") == "landscape" {
			p.Landscape = PBool(true)
		}
	}
	if a, ok := ChildAttrs(raw, sect, "pgMar"); ok {
		for _, q := range []struct {
			local string
			dst   **float64
		}{
			{"top", &p.MarginTopPt}, {"right", &p.MarginRightPt},
			{"bottom", &p.MarginBottomPt}, {"left", &p.MarginLeftPt},
			{"gutter", &p.GutterPt}, {"header", &p.HeaderPt}, {"footer", &p.FooterPt},
		} {
			if v, ok2 := a.NumOK(q.local); ok2 {
				*q.dst = PFloat(spi.PtFromTwips(int64(v)))
			}
		}
	}
	if a, ok := ChildAttrs(raw, sect, "cols"); ok {
		if v, ok2 := a.IntOK("num"); ok2 {
			p.ColumnCount = PInt(v)
		}
		if v, ok2 := a.NumOK("space"); ok2 {
			p.ColumnSpacePt = PFloat(spi.PtFromTwips(int64(v)))
		}
		if a.has("sep") {
			p.ColumnSep = onOffValue(a.Get("sep"))
		}
	}
	if a, ok := ChildAttrs(raw, sect, "type"); ok {
		if s := a.Get("val"); s != "" {
			p.SectionStart = PStr(s)
		}
	}
	if a, ok := ChildAttrs(raw, sect, "pgNumType"); ok {
		if v, ok2 := a.IntOK("start"); ok2 {
			p.PageNumStart = PInt(v)
		}
		if s := a.Get("fmt"); s != "" {
			p.PageNumFmt = PStr(s)
		}
	}
	if a, ok := ChildAttrs(raw, sect, "vAlign"); ok {
		if s := a.Get("val"); s != "" {
			p.VerticalAlign = PStr(s)
		}
	}
	if a, ok := ChildAttrs(raw, sect, "docGrid"); ok {
		if s := a.Get("type"); s != "" {
			p.DocGridType = PStr(s)
		}
		if v, ok2 := a.NumOK("linePitch"); ok2 {
			p.DocGridLinePitchPt = PFloat(spi.PtFromTwips(int64(v)))
		}
		if v, ok2 := a.IntOK("charSpace"); ok2 {
			p.DocGridCharSpace = PInt(v)
		}
	}
	if c := sect.Child("titlePg"); c != nil {
		p.TitlePage = OnOffOf(AttrsOf(raw, c.Element))
	}
	return p
}

// ──── 造指针的小工具：补丁字段全是 *T，读侧每填一枚都要有个可指向的变量 ────

func PBool(v bool) *bool                       { return &v }
func PStr(v string) *string                    { return &v }
func PInt(v int) *int                          { return &v }
func PFloat(v float64) *float64                { return &v }
func pline(v spi.LineSpacing) *spi.LineSpacing { return &v }

// borderOf 一枚边框元素 → spi.Border。缺省抄 wordcraft crates/docx/src/read/props.rs:392-399：
// val 缺省 single、sz 缺省 0.5pt（＝4 个 1/8 磅）并夹在 0..12pt，color 缺席留空。
func BorderOf(a AttrSet) spi.Border {
	val := a.Get("val")
	if val == "" {
		val = "single"
	}
	b := spi.Border{Val: val, Color: a.Get("color")}
	if sz, ok := a.NumOK("sz"); ok {
		b.SzEighthPt = min(max(sz, 0), 96) // 12pt 上限：同 wordcraft 那条 clamp(0.0, 12.0)
	} else {
		b.SzEighthPt = 4
	}
	return b
}
