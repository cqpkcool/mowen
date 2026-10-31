// theme.go：从一份模板的 CSS 里把「版式取用值」读出来，交给 docx / pptx 两条出口。
//
// 为什么是**读 CSS** 而不是在 Go 里再抄一份九套主题的常量表：那九套 .html 是版式的唯一真源
// （页面渲出来什么样，全看里面那几行 CSS）。Go 侧另抄一份表，改一套主题就要记得改两处，
// 忘一处的结果是「网页换了色、Word 还是旧色」——两条出口各自显示成功，没人会归因到这张表。
// 现读还白捡一件事：用户上传的自定义模板不必登记就跟着走。
//
// 一条硬规矩：**取不到就用中性值，绝不报错**。这一层读不懂的 CSS 多得是（用户上传的那份可能
// 根本没有 .sec h2 这种选择器），而「Word 里没上色」与「转换节点整条失败」是两个量级的后果。
// 每个字段的缺席都只让它自己回落到 0（0 的语义见各字段注释），由写手侧决定「0＝不改」。
package render

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// ThemeSpec 一份模板的版式取用值。全部字段可缺省（零值＝没读到），字段名即用途。
//
// 颜色一律是 RRGGBB 六位大写、不带井号（docx 的 w:color 与 pptx 的 a:srgbClr 都吃这个形状）；
// 字号一律是磅（CSS 的 px 按 0.75 折算）；距离一律是缇（twip，Word 的 pgMar 单位）。
type ThemeSpec struct {
	// Accent 强调色：栏目名、姓名、公司名在网页里用的那一枚。
	// 出处判据是「border-bottom: Npx solid C」里的那个 C（九套内置模板的栏目标题都靠它画下划线），
	// 而不是「出现次数最多的彩色」——后者会被一枚大面积底色（如左右分栏的 sidebar）抢走。
	Accent string
	// Muted 次要色：联系方式与日期在网页里用的那一枚（灰）。取最频繁的灰。
	Muted string
	// BodyColor 正文色：body{color:...}。
	BodyColor string
	// FontLatin 西文字族名：body{font-family:...} 里第一枚非中日韩字族。
	FontLatin string
	// FontEastAsia 中文字族名：font-family 列表里第一枚中日韩字族；列表里一枚都没有时是缺省黑体。
	FontEastAsia string
	// BodyPt 正文字号（磅，13px→9.75）。0＝没读到，写手维持自己的缺省。
	BodyPt float64
	// LineHeight 行距倍数（CSS 的 line-height，只认无单位那一档）。0＝没读到。
	LineHeight float64
	// SectionPt 栏目标题字号（磅）。0＝没读到。
	SectionPt float64
	// NamePt 姓名那一枚标题的字号（磅）。0＝没读到。
	NamePt float64
	// RuleEighths 栏目标题下划线的粗细（单位：1/8 磅，Word 的边框就是这个单位）。0＝没读到。
	RuleEighths int
	// MarginTop/Right/Bottom/Left 页面内距（缇）：网页里 .page 那一层 padding 的换算结果。
	// 四枚都是 0＝没读到，写手维持自己的缺省（上下左右各 1 英寸）。
	MarginTop    int
	MarginRight  int
	MarginBottom int
	MarginLeft   int
	// CenterName 姓名在网页里是否居中（.hd{text-align:center}）。
	// 九套内置里只有 classic 居中；这一枚决定了 Word 的头一行要不要跟着居中。
	CenterName bool
}

// cssBlockRe 一份 HTML 里所有 <style> 块的正文。
var cssBlockRe = regexp.MustCompile(`(?s)<style[^>]*>(.*?)</style>`)

// cssRuleRe 一条 CSS 规则：选择器 + 声明块。
// 不处理嵌套（原生 CSS 没有嵌套，九套模板与常见上传件都是平铺的），也不处理 @media 里的规则——
// @media 那一段是窄屏形状，Word 页面用不上，混进来反而会把「窄屏才改的 padding」读成页面内距。
var cssRuleRe = regexp.MustCompile(`([^{}]+)\{([^{}]*)\}`)

// borderBottomRe 栏目标题那条下划线：border-bottom: 2px solid #1f3a5f。
var borderBottomRe = regexp.MustCompile(`(?i)border-bottom:\s*([0-9.]+)px\s+solid\s+(#[0-9a-fA-F]{3,8})`)

// fontSizeRe 声明里的 font-size: 15px。
var fontSizeRe = regexp.MustCompile(`(?i)font-size:\s*([0-9.]+)px`)

// lineHeightRe 声明里的 line-height。三种写法都收：无单位倍数、px、百分号。
var lineHeightRe = regexp.MustCompile(`(?i)line-height:\s*([0-9.]+)\s*(px|%)?`)

// unitlessLineHeight 行距倍数：只有「无单位」那一档能落成 Word 的 w:line（240＝单倍）。
//
// px 与百分号回 0（＝不改）：把 20px 当成倍数会写出 4800 的行距，那是一份每行一页的文档。
func unitlessLineHeight(decls string) float64 {
	m := lineHeightRe.FindStringSubmatch(decls)
	if m == nil || m[2] != "" {
		return 0
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil || v <= 0 {
		return 0
	}
	return v
}

// colorDeclRe 声明里的 color: #666（不含 background-color / border-color 那一族）。
var colorDeclRe = regexp.MustCompile(`(?:^|;)\s*color:\s*(#[0-9a-fA-F]{3,8})`)

// fontFamilyRe 声明里的 font-family: 'Noto Serif SC','Songti SC',serif。
var fontFamilyRe = regexp.MustCompile(`(?i)font-family:\s*([^;}]+)`)

// paddingRe 声明里的 padding: 18mm 16mm（只认 mm 与 pt 两种单位，px 那套留给屏幕形状）。
var paddingRe = regexp.MustCompile(`(?i)padding:\s*([0-9.]+)(mm|pt)(?:\s+([0-9.]+)(mm|pt))?(?:\s+[0-9.]+(?:mm|pt)\s+([0-9.]+)(mm|pt))?`)

// textAlignRe 声明里的 text-align: center。
var textAlignRe = regexp.MustCompile(`(?i)text-align:\s*(left|center|right)`)

// cssRule 一条已切开的 CSS 规则。
type cssRule struct {
	sel   string // 选择器原文（可能带逗号复合选择器）
	decls string // 声明块原文
}

// ExtractTheme 从一份 HTML（渲好的页面或模板本体都行）里读版式取用值。
//
// 契约：不返回 error。读不出的字段留零值，调用方据此「那一项不改」。
// 判据的次序有意义：同一件事在 CSS 里可能写两处（left-right 的 .page 先给 18mm 16mm、
// 后面又整条重写成一列 padding:0 配 .aside/.main），这里一律取**第一条命中的**——
// 内置那九套的页面内距都写在前面那条 width:210mm 的规则里。
func ExtractTheme(html []byte) ThemeSpec {
	rules := cssRulesOf(string(html))
	var t ThemeSpec
	if t.Accent, t.RuleEighths, t.SectionPt = accentOf(rules); t.Accent == "" {
		// 没有栏目标题下划线（自定义模板常如此）：退回「最频繁的彩色」这一把尺。
		t.Accent = dominantColor(rules, isChroma)
	}
	t.Muted = dominantColor(rules, isGray)
	applyBody(rules, &t)
	t.NamePt = namePtOf(rules)
	t.MarginTop, t.MarginRight, t.MarginBottom, t.MarginLeft = pageMarginsOf(rules)
	t.CenterName = centerNameOf(rules)
	return t
}

// cssRulesOf 取出所有 <style> 块并切成规则。没有 <style> 就没有规则（返回空切片）。
func cssRulesOf(html string) []cssRule {
	var out []cssRule
	for _, blk := range cssBlockRe.FindAllStringSubmatch(html, -1) {
		body := stripAtBlocks(blk[1])
		for _, m := range cssRuleRe.FindAllStringSubmatch(body, -1) {
			out = append(out, cssRule{sel: strings.TrimSpace(m[1]), decls: m[2]})
		}
	}
	return out
}

// stripAtBlocks 把 @media / @page / @supports 这类以 @ 开头的整段摘掉。
//
// 为什么必须摘，两条各有真实事故：
//   - 不摘 @media：里面的 `.page{padding:30px 22px}` 会被 cssRuleRe 当成一条平铺规则，
//     窄屏形状盖掉页面内距——而 Word 要的是「打印出来的 A4」那一枚。
//   - 不摘 @page：`@page{size:A4;margin:0}` 的那条规则没有嵌套，会被当成一条元素规则读进来。
//
// 做法：遇到 @ 就跳到它那一段的结束花括号（无嵌套的直接声明段以分号收尾）。
func stripAtBlocks(css string) string {
	var sb strings.Builder
	for i := 0; i < len(css); {
		if css[i] == '@' {
			i = skipAtBlock(css, i)
			continue
		}
		sb.WriteByte(css[i])
		i++
	}
	return sb.String()
}

// skipAtBlock 返回以 at 处 '@' 开头那一段的结束位置（紧随其右花括号之后；无嵌套则分号之后）。
func skipAtBlock(css string, at int) int {
	brace := strings.IndexByte(css[at:], '{')
	semi := strings.IndexByte(css[at:], ';')
	if brace < 0 {
		return len(css) // 一整段没有花括号的 @：连同剩余全部丢掉，宁可少读也不读错
	}
	if semi >= 0 && semi < brace {
		return at + semi + 1 // @import / @charset 那一族：分号收尾
	}
	depth := 0
	for j := at + brace; j < len(css); j++ {
		switch css[j] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return j + 1
			}
		}
	}
	return len(css)
}

// accentOf 栏目标题那一枚强调色，连同它的下划线粗细与标题字号。
//
// 只认「选择器落在 h2 上、且画了 border-bottom」的那条规则：内置九套的栏目标题都是 `.sec h2`，
// 而 swiss 的 `.hd` 也画一条 3px 同色线——那是头部分的另一种画法，不是栏目标题的粗细。
// 一条都没有时（用户上传的模板常不这么写）退回「画了 border-bottom 的颜色里出现最多的那枚」，
// 粗细与字号跟那条规则。
//
// 层叠按 CSS 的规矩来：**同一族规则后写的覆盖先写的**，所以取最后一条命中，不是第一条。
func accentOf(rules []cssRule) (color string, eighths int, sectionPt float64) {
	var hits []borderHit
	for _, r := range rules {
		m := borderBottomRe.FindStringSubmatch(r.decls)
		if m == nil {
			continue
		}
		c := normalizeHex(m[2])
		if c == "" {
			continue
		}
		hits = append(hits, borderHit{
			color: c, sel2: endsWithSelector(r.sel, "h2"),
			eigh: pxToEighths(m[1]), pt: firstFloat(fontSizeRe, r.decls),
		})
	}
	if len(hits) == 0 {
		return "", 0, 0
	}
	for i := len(hits) - 1; i >= 0; i-- {
		if hits[i].sel2 {
			return hits[i].color, hits[i].eigh, hits[i].pt
		}
	}
	// 没有 h2 可认：按颜色投票，平票取先出现的那枚；读数取该颜色最后一条（层叠）。
	best := hits[0].color
	bestN := 0
	for _, h := range hits {
		if h.color == best && bestN > 0 {
			continue
		}
		n := 0
		for _, x := range hits {
			if x.color == h.color {
				n++
			}
		}
		if n > bestN {
			best, bestN = h.color, n
		}
	}
	for i := len(hits) - 1; i >= 0; i-- {
		if hits[i].color == best {
			return best, hits[i].eigh, hits[i].pt
		}
	}
	return best, 0, 0
}

// borderHit 一条画了 border-bottom 的规则的读数。
type borderHit struct {
	color string  // 归一后的 RRGGBB
	sel2  bool    // 选择器是否落在 h2 上（栏目标题的那一族写法）
	eigh  int     // 线粗细（1/8 磅）
	pt    float64 // 该规则的 font-size（磅）
}

// pxToEighths CSS 像素 → Word 边框粗细单位（1/8 磅）：1px = 0.75pt ⇒ px*6。
func pxToEighths(num string) int {
	f, err := strconv.ParseFloat(num, 64)
	if err != nil {
		return 0
	}
	return int(f*6 + 0.5)
}

// endsWithSelector 这族选择器里是否有一枚**落在**某个名字上（".sec h2" 算 h2，".hd" 算 hd，
// 而 ".hd .sub" 两枚都不算——它是后代选择器，说的是子元素的事）。
//
// 类名带点、id 带井号，元素名不带：所以 "hd" 要能对上 ".hd"。不剥这一层的话
// 内置模板里那条 `.hd{text-align:center}` 就永远读不到，Word 的头一行会平白左对齐。
func endsWithSelector(sel, name string) bool {
	for _, part := range strings.Split(sel, ",") {
		fields := strings.Fields(part)
		if len(fields) == 0 {
			continue
		}
		last := strings.TrimLeft(fields[len(fields)-1], ".#")
		if last == name {
			return true
		}
	}
	return false
}

// bodyFacts 正文那一族的四枚读数（applyBody 的中间形状，字段名与 ThemeSpec 同名）。
type bodyFacts struct {
	color      string
	pt         float64
	lineHeight float64
	latin      string
	eastAsia   string
}

// applyBody 从 body 那条规则里读正文色、字号、行距与两枚字族名，落进 t。
//
// 只认「带 font-family 的那条 body」：@media print 里也有一条 body 规则，
// 它只写 -webkit-print-color-adjust，把它当正文出处会读出一片零值。
func applyBody(rules []cssRule, t *ThemeSpec) {
	for _, r := range rules {
		if !hasSelectorNamed(r.sel, "body") {
			continue
		}
		if fontFamilyRe.FindString(r.decls) == "" {
			continue
		}
		f := bodyFacts{
			color:      normalizeHex(firstSub(colorDeclRe, r.decls, 1)),
			pt:         firstFloat(fontSizeRe, r.decls),
			lineHeight: unitlessLineHeight(r.decls),
		}
		f.latin, f.eastAsia = splitFamilies(firstGroup(fontFamilyRe, r.decls))
		t.BodyColor, t.BodyPt, t.LineHeight, t.FontLatin, t.FontEastAsia =
			f.color, f.pt, f.lineHeight, f.latin, f.eastAsia
		return
	}
}

// namePtOf 姓名那一枚的字号：选择器落在 h1 上、且声明里带 font-size 的**最后**一条（层叠）。
//
// 为什么是最后一条：classic 在文件末尾另起一行 `.hd h1{font-size:30px}` 把前面的 26px 覆盖了，
// 页面上渲出来的就是 30px；取第一条会让 Word 的头一行比网页上的小一号。
func namePtOf(rules []cssRule) float64 {
	var v float64
	for _, r := range rules {
		if !endsWithSelector(r.sel, "h1") {
			continue
		}
		if n := firstFloat(fontSizeRe, r.decls); n > 0 {
			v = n
		}
	}
	return v
}

// pageMarginsOf 页面内距：第一条「声明里带 width:210mm」的规则里的 padding。
//
// 为什么用 width:210mm 认这一条：九套模板都拿它表示「这是一张 A4 纸」，而 Word 的页边距
// 要的正是这张纸的内缩。认选择器名（.page）会把左右分栏那套的 .aside/.main 读进来。
func pageMarginsOf(rules []cssRule) (top, right, bottom, left int) {
	for _, r := range rules {
		if !strings.Contains(r.decls, "width:210mm") {
			continue
		}
		m := paddingRe.FindStringSubmatch(r.decls)
		if m == nil {
			continue
		}
		v1 := toTwips(m[1], m[2])
		v2 := v1
		if m[3] != "" {
			v2 = toTwips(m[3], m[4])
		}
		v3 := v1
		if m[5] != "" {
			v3 = toTwips(m[5], m[6])
		}
		// CSS 的 padding 两值写法是「上下 左右」，四值写法才是「上右下左」。
		return v1, v2, v3, v2
	}
	return
}

// centerNameOf 姓名是否居中：选择器落在 .hd 或 h1 上、且写了 text-align 的**最后**一条说了算（层叠）。
//
// 为什么是最后一条：classic 把居中写在文件末尾那一行（`.hd{text-align:center}`），
// 与它同名的前一条只写了 margin-bottom。取第一条会漏掉它，Word 的头一行就变成左对齐。
func centerNameOf(rules []cssRule) bool {
	center := false
	for _, r := range rules {
		if !(endsWithSelector(r.sel, "hd") || endsWithSelector(r.sel, "h1")) {
			continue
		}
		switch strings.ToLower(firstGroup(textAlignRe, r.decls)) {
		case "center":
			center = true
		case "left", "right", "start", "end":
			center = false
		}
	}
	return center
}

// dominantColor 按尺子筛一遍所有 color: 声明，返回出现最多的那枚色；平票取先出现的。
func dominantColor(rules []cssRule, keep func(string) bool) string {
	count := map[string]int{}
	var order []string
	for _, r := range rules {
		for _, m := range colorDeclRe.FindAllStringSubmatch(r.decls, -1) {
			c := normalizeHex(m[1])
			if c == "" || !keep(c) {
				continue
			}
			if count[c] == 0 {
				order = append(order, c)
			}
			count[c]++
		}
	}
	sort.SliceStable(order, func(i, j int) bool { return count[order[i]] > count[order[j]] })
	if len(order) == 0 {
		return ""
	}
	return order[0]
}

// rgbOfHex 六位 RRGGBB → 三个 0…255 分量。
func rgbOfHex(hex string) (r, g, b int, ok bool) {
	if len(hex) != 6 {
		return 0, 0, 0, false
	}
	v, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return 0, 0, 0, false
	}
	return int(v >> 16 & 0xff), int(v >> 8 & 0xff), int(v & 0xff), true
}

// isChroma 有彩色：三通道极差够大（灰、白、黑都不算）。
func isChroma(hex string) bool {
	r, g, b, ok := rgbOfHex(hex)
	if !ok {
		return false
	}
	mx, mn := max3(r, g, b), min3(r, g, b)
	return mx-mn >= 40
}

// isGray 中性灰：既不是纸白也不是墨黑（那两枚是底色与正文色，不当「次要色」）。
func isGray(hex string) bool {
	r, g, b, ok := rgbOfHex(hex)
	if !ok || isChroma(hex) {
		return false
	}
	lum := (r*299 + g*587 + b*114) / 1000
	return lum >= 60 && lum <= 170
}

func max3(a, b, c int) int {
	if a > b {
		if a > c {
			return a
		}
		return c
	}
	if b > c {
		return b
	}
	return c
}

func min3(a, b, c int) int {
	if a < b {
		if a < c {
			return a
		}
		return c
	}
	if b < c {
		return b
	}
	return c
}

// normalizeHex #rgb 与 #rrggbb 都收成六位大写、不带井号；带 alpha 的八位取前六位。
func normalizeHex(s string) string {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	switch len(s) {
	case 3:
		for _, c := range s {
			if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
				return ""
			}
		}
		var sb strings.Builder
		for _, c := range strings.ToLower(s) {
			sb.WriteByte(byte(c))
			sb.WriteByte(byte(c))
		}
		return strings.ToUpper(sb.String())
	case 6, 8:
		s = strings.ToUpper(s[:6])
		for _, c := range s {
			if (c < '0' || c > '9') && (c < 'A' || c > 'F') {
				return ""
			}
		}
		return s
	}
	return ""
}

// cjkFamilies 中日韩字族的名字片段：命中任一即认作中文字族（'Noto Serif SC'、宋体、黑体…）。
//
// 片段一律取「至少三个字母」这一档：单字母的 "K" 会把 Franklin Gothic Book、Yu Gothic Book
// 这类西文族名认成中文字族，后果是那份模板的**西文**字族被整枚丢掉（ascii 落到黑体上）。
// 原先靠 "K" 捞的两种形状各自有精确片段：CJK（思源黑体那一族的族名后缀）与 Kai（楷体 Kaiti）。
var cjkFamilies = []string{"SC", "TC", "HK", "TW", "CJK", "Kai", "宋", "黑体", "楷体", "仿宋", "雅黑", "明体",
	"Songti", "PingFang", "Heiti", "YaHei", "SimSun", "SimHei", "Ming", "Yu Gothic", "Malgun"}

// splitFamilies font-family 列表 → 西文与中文两枚字族名。
//
// 拆不开就不必拆：Word 的 rFonts 本来就是 ascii/hAnsi 与 eastAsia 两族各指一个名字，
// 而 CSS 那份列表正是「按字符落到下一个」的同一件事。列表里一枚中文字族都没有时给缺省黑体
// （中文简历没有一个能读的中文字族名时，Word 会掉回 Calibri 的中文替代字形，那是最坏的默认）。
func splitFamilies(list string) (latin, eastAsia string) {
	const defaultEastAsia = "Microsoft YaHei"
	for _, raw := range strings.Split(list, ",") {
		name := strings.Trim(strings.TrimSpace(raw), `"'`)
		if name == "" || isGenericFamily(name) {
			continue
		}
		if isCJKFamily(name) {
			if eastAsia == "" {
				eastAsia = name
			}
			continue
		}
		if latin == "" {
			latin = name
		}
	}
	if eastAsia == "" && latin == "" {
		return "", "" // 列表里一枚能用的字族都没有：回两枚空，让写手维持自己的缺省
	}
	if eastAsia == "" {
		eastAsia = defaultEastAsia
	}
	if latin == "" {
		latin = eastAsia
	}
	return
}

// isGenericFamily CSS 的通用字族名（serif / sans-serif / monospace…），它们不是能写进 rFonts 的字体。
func isGenericFamily(name string) bool {
	switch strings.ToLower(name) {
	case "serif", "sans-serif", "monospace", "cursive", "fantasy", "system-ui", "ui-sans-serif",
		"ui-monospace", "ui-rounded", "ui-serif", "inherit", "initial", "revert", "unset":
		return true
	}
	return false
}

// isCJKFamily 这一枚字族名是否中/日/韩字族。
func isCJKFamily(name string) bool {
	low := strings.ToLower(name)
	for _, frag := range cjkFamilies {
		if strings.Contains(low, strings.ToLower(frag)) {
			return true
		}
	}
	return false
}

// toTwips 长度值 → 缇（1/20 磅）。mm 与 pt 两种单位够用：打印样式都用它们。
func toTwips(num, unit string) int {
	f, err := strconv.ParseFloat(num, 64)
	if err != nil {
		return 0
	}
	switch strings.ToLower(unit) {
	case "mm":
		return int(f*56.6929 + 0.5) // 1mm = 56.6929 twip
	case "pt":
		return int(f*20 + 0.5)
	}
	return 0
}

// pxToPt 屏幕像素 → 磅（CSS 的 1px 恒等于 1/96 英寸，与设备无关）。
func pxToPt(px float64) float64 { return px * 0.75 }

// hasSelectorNamed 选择器里是否有一枚以 name 结尾的简单选择器（body、.body 之外的裸 body）。
func hasSelectorNamed(sel, name string) bool {
	for _, part := range strings.Split(sel, ",") {
		if strings.TrimSpace(part) == name {
			return true
		}
	}
	return false
}

// firstGroup 正则的第一枚捕获组（无捕获组或未命中都回空串）。
func firstGroup(re *regexp.Regexp, s string) string {
	m := re.FindStringSubmatch(s)
	if len(m) < 2 {
		return ""
	}
	return m[1]
}

// firstSub 正则第 idx 枚捕获组。
func firstSub(re *regexp.Regexp, s string, idx int) string {
	m := re.FindStringSubmatch(s)
	if len(m) <= idx {
		return ""
	}
	return m[idx]
}

// firstFloat 正则第一枚捕获组转 float（转不动回 0）。
func firstFloat(re *regexp.Regexp, s string) float64 {
	m := re.FindStringSubmatch(s)
	if len(m) < 2 {
		return 0
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0
	}
	return v
}

// BodyHalfPoints 正文字号的「半磅」整数（docx 的 w:sz 就是这个单位）。0 回 0，由调用方决定缺省。
func (t ThemeSpec) BodyHalfPoints() int { return halfPoint(t.BodyPt) }

// SectionHalfPoints 栏目标题字号的半磅整数。
func (t ThemeSpec) SectionHalfPoints() int { return halfPoint(t.SectionPt) }

// NameHalfPoints 姓名字号的半磅整数。
func (t ThemeSpec) NameHalfPoints() int { return halfPoint(t.NamePt) }

// halfPoint 磅 → 半磅（四舍五入，Word 只认整数）。
func halfPoint(pt float64) int {
	if pt <= 0 {
		return 0
	}
	return int(pt*2 + 0.5)
}

// CSSPxToHalfPoints 把 CSS 像素换算成 docx 的半磅字号（导出层与测试都用它，别各写一遍乘除）。
func CSSPxToHalfPoints(px float64) int { return halfPoint(pxToPt(px)) }
