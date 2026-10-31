// 颜色：主题色板、母版的语义映射、DrawingML 的效果算子，以及主题样式引用里的底色与描边。
package slideproc

import (
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
)

// palette 一份主题的色板加上**这一张母版**的语义映射。
//
// clrMap 挂在母版上而不是主题上，而且不同母版可以映射得相反（bg1→dk1 的反色版式真存在）：
// 所以它跟着母版走，不并进色板。少了这一层，schemeClr val="bg1" 就只能按名字猜，
// 而猜出来的那一截在深色版式上正好差一次黑白颠倒。
type palette struct {
	slots  map[string]string // 色槽名（dk1/lt1/dk2/lt2/accent1..6/hlink/folHlink）→ 6 位 hex
	clrMap map[string]string // 语义名（bg1/tx1/bg2/tx2/hlink/folHlink）→ 色槽名
	fonts  fontScheme
	fills  []*ooxml.Node // a:fillStyleLst 的直接子元素，按写出顺序（样式引用吃的就是这个序号）
	lns    []*ooxml.Node // a:lnStyleLst
	bgs    []*ooxml.Node // a:bgFillStyleLst：p:bgRef 吃的那一组，与 fills 不是同一批
}

// fontScheme 主题的两套字体。ea/cs 单独留着：中文版的缺西文字体时 PowerPoint 用的正是 ea。
type fontScheme struct {
	majorLatin, majorEA string
	minorLatin, minorEA string
}

// colorRef 文件里写着的一枚颜色：指色槽、直接写死、或走遗留预设名，后面跟一串效果算子。
type colorRef struct {
	slot string // 色槽或语义名；写死的颜色留空
	hex  string // 6 位小写；slot 非空时留空
	ops  []colorOp
}

// colorOp 一个颜色算子。perm 是文件里那枚千分比×100（100000＝100%）。
//
// 算子**必须按文件里的写出顺序**依次作用：tint 与 lumMod 换个个儿结果就不同，
// 而 Office 正是按 XML 里子元素的次序应用的。收进字段而不是提前折叠成一个数，
// 为的是让「先算哪个」这件事有唯一一个出处。
type colorOp struct {
	kind string // tint / shade / lumMod / lumOff / alpha / inv
	perm int
}

func (c colorRef) zero() bool { return c.slot == "" && c.hex == "" }

// readColorRef 读一枚颜色元素（a:srgbClr、a:schemeClr、a:sysClr 这些）。
// 第二返回值＝这枚颜色这一层解不出来（预设名、HSL 色、认不出的元素），调用方记一笔账。
func readColorRef(n *ooxml.Node) (colorRef, bool) {
	if n == nil {
		return colorRef{}, false
	}
	c := colorRef{}
	switch n.Local {
	case "srgbClr":
		c.hex = normHex(n.Attr("val"))
	case "schemeClr":
		c.slot = strings.ToLower(strings.TrimSpace(n.Attr("val")))
	case "sysClr":
		// lastClr 是 PowerPoint 写下的「那台机器上这个系统色当时是什么」；
		// val 只有 window/windowText/... 几个名字，本机没有可问的窗口色板，所以取前者。
		// 两者都缺才判解不出。
		if h := normHex(n.Attr("lastClr")); h != "" {
			c.hex = h
		} else {
			return c, false
		}
	default:
		// prstClr（"green" 那批遗留预设名）与 hslobClr：这一层不替它们查表换算，
		// 换成任何一个数都是替文件编一个它没写的颜色。
		return c, false
	}
	for _, ch := range n.Children {
		v, ok := perm(ch.Attr("val"))
		if !ok {
			continue
		}
		switch ch.Local {
		case "tint", "shade", "lumMod", "lumOff", "alpha", "inv":
			c.ops = append(c.ops, colorOp{kind: ch.Local, perm: v})
		default:
			// grayBand / gamma / comp / duotone：认不出来，也不当成没写。
			// 这一条由调用方计数——「预览里的色与 PowerPoint 差一档」必须有地方说清。
		}
	}
	return c, true
}

// resolve 把一枚颜色算成页面上用的人眼色：底色 + 不透明度（0..100000）。
// 第二返回值＝解不出来（色槽查不到，或主题缺失）。
func (p *palette) resolve(c colorRef) (hex string, alpha int, ok bool) {
	base := c.hex
	if base == "" {
		if c.slot == "" {
			return "", 0, false
		}
		base = p.slotColor(c.slot)
		if base == "" {
			return "", 0, false
		}
	}
	alpha = 100000
	for _, op := range c.ops {
		switch op.kind {
		case "tint":
			base = tintChannel(base, op.perm)
		case "shade":
			base = shadeChannel(base, op.perm)
		case "lumMod", "lumOff":
			base = lumPair(base, op)
		case "alpha":
			alpha = alpha * op.perm / 100000
		case "inv":
			base = invertChannel(base)
		}
	}
	return base, alpha, true
}

// slotColor 色槽名 → 底色：语义名（bg1/tx1…）先过母版的 clrMap，再落色板。
//
// 映射只对语义名做一次：色板里的 dk1/lt1 本来就允许直接引用（schemeClr val="dk1" 很常见），
// 对它们再查一次表会把「已经映射过」当成「还没映射」，从而在 bg1→dk1 的版式上绕回 lt1。
func (p *palette) slotColor(name string) string {
	if mapped, has := p.clrMap[name]; has && mapped != "" {
		name = mapped
	}
	if h, has := p.slots[name]; has {
		return h
	}
	return ""
}

// fillCSS 底色落 CSS。解不出、或明说 noFill 时回空串＝这一条声明不写。
func (p *palette) fillCSS(n *ooxml.Node, t *tally) string {
	f, kind := fillParts(n)
	if f.zero() {
		return ""
	}
	switch kind {
	case "none":
		return "transparent"
	case "grad":
		t.gradient++ // 渐变取首色：这一层不重造渐变
	case "patt":
		t.pattern++ // 图案填充取前景色
	case "blip":
		t.shapePicFill++ // 形状的底纹是一整张图：不画
		return ""
	}
	hex, alpha, ok := p.resolve(f)
	if !ok {
		t.colorUnresolved++
		return ""
	}
	return cssColor(hex, alpha)
}

// fillParts 一枚填充元素 → （颜色，型）。kind 是 "solid"/"grad"/"patt"/"blip"/"none"。
func fillParts(n *ooxml.Node) (colorRef, string) {
	if n == nil {
		return colorRef{}, ""
	}
	switch n.Local {
	case "noFill":
		return colorRef{}, "none"
	case "solidFill":
		c, _ := readColorRef(firstColorNode(n))
		return c, "solid"
	case "gradFill":
		gs := n.FirstChild("gsLst").All("gs")
		if len(gs) == 0 {
			return colorRef{}, "grad"
		}
		c, _ := readColorRef(firstColorNode(gs[0]))
		return c, "grad"
	case "pattFill":
		c, _ := readColorRef(firstColorNode(n.FirstChild("fgClr")))
		return c, "patt"
	case "blipFill":
		return colorRef{}, "blip"
	case "gs": // 渐变里的一段，直接递进来时按它自己的颜色算
		c, _ := readColorRef(firstColorNode(n))
		return c, "grad"
	case "ln": // 描边元素的填充住在它自己里面
		return fillParts(fillOf(n))
	}
	// 递进来的就是一枚颜色元素（a:srgbClr / a:schemeClr）：样式引用那条路上常见。
	c, _ := readColorRef(n)
	return c, "solid"
}

// fillOf 一个元素里那枚填充子元素（a:spPr/a:solidFill 这类，只认直接子级）。
func fillOf(n *ooxml.Node) *ooxml.Node {
	for _, c := range n.Children {
		switch c.Local {
		case "solidFill", "gradFill", "pattFill", "blipFill", "noFill":
			return c
		}
	}
	return nil
}

// firstColorNode 一枚填充里的第一枚颜色元素（solidFill 只有一个，渐变的一段也只有一个）。
func firstColorNode(n *ooxml.Node) *ooxml.Node {
	for _, c := range n.Children {
		switch c.Local {
		case "srgbClr", "schemeClr", "sysClr", "prstClr", "hslobClr":
			return c
		}
	}
	return nil
}

// lineParts 一枚 a:ln 的描边：颜色与宽度（磅）。none=true 是文件**明说**了 noFill——
// 它与「这一条没写」必须分开：明说没描边的形状，样式引用那一条就不能再补上来。
func (p *palette) lineParts(ln *ooxml.Node, t *tally) (css string, widthPt float64, none bool) {
	if ln == nil {
		return "", 0, false
	}
	if w, ok := ints(ln.Attr("w")); ok {
		widthPt = emuToPt(w)
	}
	f := fillOf(ln)
	if f == nil {
		return "", widthPt, false
	}
	if f.Local == "noFill" {
		return "", widthPt, true
	}
	return p.fillCSS(f, t), widthPt, false
}

// styleFillRef 走主题样式引用（p:style/a:fillRef）拿底色。
//
// 为什么必须走它：Office 出厂主题里，一份**什么都没刷**的自选图形靠的就是这条引用拿到
// accent1 那档底色。不实现它，整个版面的矩形就全成了透明，而文件里明明写着颜色。
// idx 是 1 基；越界按最后一条收（PowerPoint 同一条：样式表只有三条时第四条起都落第三条）。
func (p *palette) styleFillRef(idx int, sc1 colorRef, t *tally) string {
	if len(p.fills) == 0 {
		return ""
	}
	n := p.fills[pickStyleIdx(idx, len(p.fills))]
	base, kind := fillParts(n)
	if base.zero() {
		return ""
	}
	if kind == "blip" {
		t.shapePicFill++
		return ""
	}
	if kind == "grad" {
		t.gradient++
	}
	if kind == "patt" {
		t.pattern++
	}
	// sc1 换的是**底色本身**，样式自带的 lumMod/lumOff 那些算子照旧作用在新底色上：
	// 这正是 PowerPoint 画「accent4 的矩形」与「accent1 的矩形」深浅一致、只换色相的原因。
	if !sc1.zero() {
		merged := sc1
		merged.ops = append(merged.ops, base.ops...)
		base = merged
	}
	hex, alpha, ok := p.resolve(base)
	if !ok {
		t.colorUnresolved++
		return ""
	}
	return cssColor(hex, alpha)
}

// styleLineRef 同上，走 a:lnRef 拿描边。
func (p *palette) styleLineRef(idx int, sc1 colorRef, t *tally) (css string, widthPt float64) {
	if len(p.lns) == 0 {
		return "", 0
	}
	n := p.lns[pickStyleIdx(idx, len(p.lns))]
	if w, ok := ints(n.Attr("w")); ok {
		widthPt = emuToPt(w)
	}
	base, _ := fillParts(fillOf(n))
	if base.zero() {
		return "", widthPt
	}
	if !sc1.zero() {
		merged := sc1
		merged.ops = append(merged.ops, base.ops...)
		base = merged
	}
	hex, alpha, ok := p.resolve(base)
	if !ok {
		t.colorUnresolved++
		return "", widthPt
	}
	return cssColor(hex, alpha), widthPt
}

// bgFillRef 走 p:bgRef 拿背景色：它数的是 a:bgFillStyleLst 那一批（与形状的 fillRef 不同组）。
//
// 这里的 idx 与 fillRef/lnRef **不是同一套编号**：真实文件写的是 1001 起
// （本机那份稿子的母版就是 `<p:bgRef idx="1001">`，而它的背景是纯白＝bgFillStyleLst 的第一条
// solidFill）。折错的后果不是报错而是「白底变灰底 + 一条凭空的渐变警告」，见 pickBgIdx。
//
// 现行 Office 主题的 bgFillStyleLst 第一条是 solidFill、第三条才是渐变，所以命中渐变那一支
// 时按「取首段色」降级是有意的——预览不重造渐变，而背景本身仍来自文件写下的那段颜色。
func (p *palette) bgFillRef(idx int, sc1 colorRef, t *tally) string {
	if idx == 0 || len(p.bgs) == 0 {
		return ""
	}
	n := p.bgs[pickBgIdx(idx, len(p.bgs))]
	base, kind := fillParts(n)
	if base.zero() {
		return ""
	}
	switch kind {
	case "grad":
		t.gradient++
	case "patt":
		t.pattern++
	case "blip":
		t.shapePicFill++
		return ""
	}
	if !sc1.zero() {
		merged := sc1
		merged.ops = append(merged.ops, base.ops...)
		base = merged
	}
	hex, alpha, ok := p.resolve(base)
	if !ok {
		t.colorUnresolved++
		return ""
	}
	return cssColor(hex, alpha)
}

// fontRefType a:fontRef/@idx → 主题字体那一对里的哪一族。
//
// 真实文件在这里写的是字面 token（"major" / "minor"），老文件写数字（1＝major、2＝minor，
// 与 fillRef/lnRef 那两族同一个 1 基）。认不出的值回空串＝这一档不写，而不是替它猜一个。
func (p *palette) fontRefType(idx string) string {
	switch idx {
	case "major", "1":
		return "major"
	case "minor", "2":
		return "minor"
	}
	return ""
}

// fontRefFamily a:fontRef/@idx → CSS 的一条字体名。
//
// 只落 latin 那一支：a:fontRef 说的是「整枚形状按主题的头（或脚）面来」，而它底下的
// lt/ea/cs 三型在 CSS 的 font-family 里没有对应的位置——与 typeface 把 cs 并进 latin
// 是同一条取舍。
func (p *palette) fontRefFamily(idx string) string {
	switch p.fontRefType(idx) {
	case "major":
		return p.fonts.majorLatin
	case "minor":
		return p.fonts.minorLatin
	}
	return ""
}

// typeface 把文件里写的字体名落成 CSS 能用的一条。
//
// "+mj-lt" / "+mn-lt" / "+mj-ea" 这些是**主题引用**而不是字体名：照字面写进 font-family
// 就得到一个不存在的面孔，浏览器静默回退，症状是「预览里的字比 PowerPoint 扁」。
// 拆开前缀换成 themeElements/fontScheme 里的那一套，是这一层的活。
// 未知前缀（真字体名）原样返回。
func (p *palette) typeface(name string) string {
	name = strings.TrimSpace(name)
	if !strings.HasPrefix(name, "+") {
		return name
	}
	rest := name[1:]
	// +mj-lt / +mn-lt / +mj-ea / +mn-cs：取 mj|mn 与后缀。
	if len(rest) < 5 {
		return name
	}
	// 前缀只认 mj 与 mn 两枚：认不出的（"+zz-lt" 这类）走下面那条「原样返回」，
	// 不能默认成 minor——那会把一个谁都不认识的名字悄悄换成 Calibri。
	isMajor := strings.HasPrefix(rest, "mj")
	if !isMajor && !strings.HasPrefix(rest, "mn") {
		return name
	}
	kind := rest[len(rest)-2:]
	switch kind {
	case "lt", "cs": // CSS 的 font-family 不分复杂文种，cs 落西文那一条
		if isMajor {
			return p.fonts.majorLatin
		}
		return p.fonts.minorLatin
	case "ea":
		if isMajor {
			return p.fonts.majorEA
		}
		return p.fonts.minorEA
	}
	return name
}

func pickStyleIdx(idx, n int) int {
	if idx < 1 {
		idx = 1
	}
	if idx > n {
		idx = n
	}
	return idx - 1
}

// pickBgIdx 把 p:bgRef/@idx 折成 bgFillStyleLst 的下标。
//
// 背景那一批的编号自成一族：真实文件写 1001/1002/1003，而不是 fillRef 那样的 1/2/3
// （本机那份稿子的母版写着 idx="1001"）。不折掉那一千，pickStyleIdx 会把 1001 当成越界
// 收到最后一条上——那份稿子的最后一条是一条渐变，于是白底画成灰底，
// 还顺带报一条「渐变画成了纯色」的假账。
// 折完仍走 pickStyleIdx：1 基与越界收口只有一份。
func pickBgIdx(idx, n int) int {
	if idx >= 1000 {
		idx -= 1000
	}
	return pickStyleIdx(idx, n)
}

// cssColor 6 位 hex + 千分比不透明度 → CSS 颜色。
// 不透明时走 #rrggbb（短、且与 sheetproc 那族同一个写法）；半透明只有 rgba() 一种写法可用。
func cssColor(hex string, alpha int) string {
	if hex == "" {
		return ""
	}
	if alpha >= 100000 {
		return "#" + hex
	}
	if alpha <= 0 {
		return "rgba(0,0,0,0)"
	}
	r, _ := strconv.ParseInt(hex[0:2], 16, 32)
	g, _ := strconv.ParseInt(hex[2:4], 16, 32)
	b, _ := strconv.ParseInt(hex[4:6], 16, 32)
	return "rgba(" + strconv.FormatInt(r, 10) + "," + strconv.FormatInt(g, 10) + "," +
		strconv.FormatInt(b, 10) + "," + trimNum(float64(alpha)/100000) + ")"
}

// tintChannel/shadeChannel：Office 对这两个算子的定义就是逐通道线性——
// tint 往白里走（c×p + 255×(1−p)），shade 往黑里走（c×p）。与 lumMod/lumOff 不同，
// 那一对走亮度通道（见 lumPair），换用逐通道会把深浅色画成褪色。
func tintChannel(hex string, perm int) string {
	p := float64(perm) / 100000
	return eachChannel(hex, func(v float64) float64 { return v*p + 255*(1-p) })
}

func shadeChannel(hex string, perm int) string {
	p := float64(perm) / 100000
	return eachChannel(hex, func(v float64) float64 { return v * p })
}

func invertChannel(hex string) string {
	return eachChannel(hex, func(v float64) float64 { return 255 - v })
}

// lumPair 作用 a:lumMod 与 a:lumOff。两者都是对 HSL 亮度通道的线性变换：
// L ← L×mod，随后 L ← L + (1−L)×off。
//
// 为什么不能像 tint/shade 那样逐通道算：accent1 的深浅变体在 Office 主题里**全靠这一对**
// （fillStyleLst 第三条就是 lumMod 75000 + lumOff 25000），逐通道算会把饱和度一起削掉，
// 预览里的色板看着就比 PowerPoint 灰一档。
func lumPair(hex string, op colorOp) string {
	f := float64(op.perm) / 100000
	h, s, l := rgbToHsl(hex)
	if op.kind == "lumMod" {
		l *= f
	} else {
		l = l + (1-l)*f
	}
	return hslToRGB(h, s, l)
}

func eachChannel(hex string, fn func(float64) float64) string {
	if len(hex) != 6 {
		return hex
	}
	var b strings.Builder
	for i := 0; i < 6; i += 2 {
		v, err := strconv.ParseInt(hex[i:i+2], 16, 32)
		if err != nil {
			return hex
		}
		out := fn(float64(v))
		if out < 0 {
			out = 0
		}
		if out > 255 {
			out = 255
		}
		b.WriteString(pad2(int(out + 0.5)))
	}
	return b.String()
}

// pad2 一枚通道值 → **两位十六进制**。
//
// 写成 strconv.Itoa 会给出十进制：黑底过一遍 lumOff 之后的 153 就落成了「153」而不是「99」，
// 拼出来的 #rrggbb 是一串谁都核对不了的文字，短的那一支（灰阶只有一个通道要写）甚至只有三位，
// 到 cssColor 里切片就当场越界。这一处是跑真文件才炸出来的，不是想出来的。
func pad2(v int) string {
	if v > 255 {
		v = 255
	}
	if v < 0 {
		v = 0
	}
	s := strconv.FormatInt(int64(v), 16)
	if len(s) == 1 {
		return "0" + s
	}
	return s
}

func rgbToHsl(hex string) (h, s, l float64) {
	r, g, b := channel3(hex)
	mx, mn := maxF(r, maxF(g, b)), minF(r, minF(g, b))
	l = (mx + mn) / 2
	if mx == mn {
		return 0, 0, l
	}
	d := mx - mn
	if l > 0.5 {
		s = d / (2 - mx - mn)
	} else {
		s = d / (mx + mn)
	}
	switch mx {
	case r:
		h = (g - b) / d
	case g:
		h = (b-r)/d + 2
	default:
		h = (r-g)/d + 4
	}
	h *= 60
	if h < 0 {
		h += 360
	}
	return h, s, l
}

func hslToRGB(h, s, l float64) string {
	if s <= 0 {
		// 灰阶：三个通道是同一个数，照样要各写一遍。
		// 只回两位的话，「lumOff 打完的黑白灰」就成了一串 #99 这样的短码，
		// 而 cssColor 那侧按六位取片会直接越界（真文件里 tx1 的 lumMod/lumOff 对就走这条）。
		v := clamp01(l)
		return chanHex(v) + chanHex(v) + chanHex(v)
	}
	q := l * (1 + s)
	if l >= 0.5 {
		q = l + s - l*s
	}
	p := 2*l - q
	hh := mathMod(h, 360) / 360
	var out [3]float64
	for i, off := range [3]float64{1.0 / 3, 0, -1.0 / 3} {
		t := hh + off
		if t < 0 {
			t += 1
		}
		if t > 1 {
			t -= 1
		}
		switch {
		case t < 1.0/6:
			out[i] = p + (q-p)*6*t
		case t < 0.5:
			out[i] = q
		case t < 2.0/3:
			out[i] = p + (q-p)*(2.0/3-t)*6
		default:
			out[i] = p
		}
	}
	return chanHex(out[0]) + chanHex(out[1]) + chanHex(out[2])
}

// chanHex 通道值（0..1）→ 两位十六进制。夹进 [0,1] 而不是取模：算子连乘后的越界
// 是文件里真会出现的形状（lumMod 200000 这类），越界部分按肉眼色收在最亮/最暗那一端。
// 名字里特意不写「pad」：它产出的是**两枚**十六进制数字，叫 pad3 会让人以为长度是三位。
func chanHex(v float64) string { return pad2(int(clamp01(v)*255 + 0.5)) }

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// channel3 一枚 hex 的三个通道，落在 **0..1**。
//
// 单位必须是 0..1 而不是 0..255：rgbToHsl 的饱和度分母是 (2−max−min)，
// 那一条只有在这个单位下才成立；递 0..255 进去，亮度就成了 165 这种数，
// 到 hslToRGB 那侧先被 clamp01 收成 1、再乘回 255 ⇒ 症状是
// 「凡是过 lumMod/lumOff 的颜色全成了白色」，而不是任何一条报错。
func channel3(hex string) (r, g, b float64) {
	if len(hex) != 6 {
		return 0, 0, 0
	}
	v, err := strconv.ParseInt(hex, 16, 64)
	if err != nil {
		return 0, 0, 0
	}
	return float64((v>>16)&0xFF) / 255, float64((v>>8)&0xFF) / 255, float64(v&0xFF) / 255
}

// normHex 把文件里的颜色串收成 6 位小写。
// 8 位 ARGB（PowerPoint 偶尔写 FF 前缀）去掉那两枚 alpha；3 位缩写补成 6 位；
// 其余（认不出的写法、空串）一律回空串——宁可让调用方报「解不出」，也不落一个猜出来的色。
func normHex(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	switch len(s) {
	case 6:
		if isHex(s) {
			return s
		}
	case 8:
		if isHex(s) {
			return s[2:]
		}
	case 3:
		if isHex(s) {
			return string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
		}
	}
	return ""
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return len(s) > 0
}

// perm 千分比×100 的属性值（100000＝100%）。越界的按读到的数原样递下去：
// 上面每个算子自己夹位，这里不替文件判它对不对。
func perm(s string) (int, bool) {
	v, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, false
	}
	return v, true
}

// themePalette 解一枚 theme part。主题缺失时回一份**空色板**而不是错误：
// 幻灯片自己写死 srgbClr 的部分照样画得出来，缺的那一条由调用方点名。
func themePalette(raw []byte) *palette {
	p := &palette{slots: map[string]string{}, clrMap: map[string]string{}}
	if len(raw) == 0 {
		return p
	}
	root, err := ooxml.ParseTree(raw)
	if err != nil {
		return p
	}
	te := root.FirstChild("themeElements")
	if cs := te.FirstChild("clrScheme"); cs != nil {
		for _, ch := range cs.Children {
			c, _ := readColorRef(firstColorNode(ch))
			if h, _, ok := p.resolve(c); ok {
				p.slots[strings.ToLower(ch.Local)] = h
			}
		}
	}
	if fs := te.FirstChild("fontScheme"); fs != nil {
		p.fonts.majorLatin, p.fonts.majorEA = typefaces(fs.FirstChild("majorFont"))
		p.fonts.minorLatin, p.fonts.minorEA = typefaces(fs.FirstChild("minorFont"))
	}
	if fs := te.FirstChild("fmtScheme"); fs != nil {
		p.fills = fs.FirstChild("fillStyleLst").Children
		p.lns = fs.FirstChild("lnStyleLst").Children
		// 第三组是**背景**专用：p:bgRef 的 idx 数的是这一批，不是 fillStyleLst 那三条。
		// 数错组的症状是「幻灯片底色变成了某个形状的底色」，两处都 still 有颜色，看不出错。
		p.bgs = fs.FirstChild("bgFillStyleLst").Children
	}
	return p
}

// typefaces 一套字体的 latin 与 ea 名。
func typefaces(n *ooxml.Node) (latin, ea string) {
	return n.FirstChild("latin").Attr("typeface"), n.FirstChild("ea").Attr("typeface")
}

// clrMapOf 母版的语义映射。缺省时补上 Office 出厂那一条（bg1=lt1、tx1=dk1）：
// 这不是替文件编内容——ECMA-376 把 p:clrMap 的这六条定义成了省略时的取值，
// 缺省值写在规范里而不是散在实现里，所以只在这一处出现，并且带这条出处。
func clrMapOf(n *ooxml.Node) map[string]string {
	out := map[string]string{"bg1": "lt1", "tx1": "dk1", "bg2": "lt2", "tx2": "dk2",
		"hlink": "hlink", "folHlink": "folHlink"}
	for _, kv := range [][2]string{{"bg1", "bg1"}, {"tx1", "tx1"}, {"bg2", "bg2"}, {"tx2", "tx2"},
		{"hlink", "hlink"}, {"folHlink", "folHlink"}} {
		if v := n.Attr(kv[1]); v != "" {
			out[kv[0]] = strings.ToLower(v)
		}
	}
	return out
}
