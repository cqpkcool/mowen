// 文字：一段话在 PowerPoint 里长什么样，是由六层默认值叠出来的。
//
// 叠的次序照 ECMA-376 与 PowerPoint 的实际行为，**由近到远、先读到的人说了算**：
// 本段的 a:pPr → 本形状 txBody 的 a:lstStyle → 版式那枚占位符的 lstStyle →
// 母版那枚占位符的 lstStyle → 母版的 p:txStyles（title/body/other 三选一）→
// presentation.xml 的 defaultTextStyle。
//
// 为什么整条链都得走：一份什么都没刷过的稿子里，标题的 44 磅、正文的 32 磅、
// 项目符号那枚圆点，**一个字都不写在幻灯片上**——它们全在主题与母版里。
// 只读第一层的话，预览里每张幻灯片的字都是网页缺省的 16 磅黑字，
// 而那正是「预览看着像坏了」的形状。
//
// 一处必须说清的取舍：这里读的是**属性级**读数（字号、颜色、粗斜体、对齐、缩进、行距、段前段后距、符号），
// 不做字体度量，所以不数行、也不判「这段溢出文本框了吗」。
// autofit 的 fontScale 是文件里写好的既成事实（PowerPoint 自己折完落进去的数），照它乘；
// 而「再挤一挤放不放得下」要的是字形宽度，Go 侧没有那把尺。
package slideproc

import (
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
)

// tri 三态布尔：0＝文件没写（继续往下层问），1＝真，-1＝假。
//
// 为什么不能折成 bool：DrawingML 的 b/i 是可以**显式取消**的（母版把标题定成粗体，
// 本段写 b="0" 就是不要粗）。按「非真即假」读，取消与没写就分不开，
// 继承层那个真值会盖到明说不要的那一段上。
type tri int8

func (t tri) set() bool { return t != 0 }

func triOf(s string) tri {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "t", "y", "on":
		return 1
	case "0", "false", "f", "n", "off":
		return -1
	}
	return 0
}

// onOff 缺省为真的开关族：属性没写＝开，明写 0/false 才关。
func onOff(s string) bool { return triOf(s) != -1 }

// flipOf 缺省为假的开关族：DrawingML 的 flipH/flipV 与「写 1 才作数」的那几枚都走这条。
// 与 onOff 分成两个名字是刻意的——这两族在文件里长得一模一样，混用一次就整面镜像反了。
func flipOf(s string) bool { return triOf(s) > 0 }

// lvlStyle 某一段在它那一级的文字读数。带 Set 的字段＝链上已经有人写过它。
type lvlStyle struct {
	size      float64 // 0＝整条链没读到（字号没有合法的 0，不必加 Set）
	bold      tri
	ital      tri
	under     bool
	underSet  bool
	strike    bool
	strikeSet bool
	color     string // CSS；空＝没读到，或读了但解不出（后者由 tally 点名）
	family    string
	align     string
	marL      float64
	marLSet   bool
	indent    float64
	indentSet bool
	lnPct     float64
	lnPctPts  bool // true＝这一条是绝对磅值（a:spcPts），落 line-height: Npt
	lnPctSet  bool
	spcBef    float64
	spcBefPts bool
	spcBefSet bool
	spcAft    float64
	spcAftPts bool
	spcAftSet bool
	bullet    string
	bulletSet bool
	buColor   string
}

// textChain 一枚文本框的继承来源，按由近到远排好。
type textChain struct {
	// lvls 每一处是一个装 lvlNpPr 的容器（a:lstStyle、txStyles 的某一节、defaultTextStyle）。
	lvls []*ooxml.Node
	// bodies 每一处是一枚 a:bodyPr。
	bodies []*ooxml.Node
}

// styleSection 母版 p:txStyles 里的那一节。
//
// 非占位符走 otherStyle：这是 ECMA-376 定的（普通形状的文字默认吃 otherStyle），
// 也是 PowerPoint 的实际行为——出厂主题的 otherStyle 就定了正文字号，
// 不给这一层，插入的文本框就会全是网页缺省字。
func styleSection(txStyles *ooxml.Node, kind string) *ooxml.Node {
	if txStyles == nil {
		return nil
	}
	switch kind {
	case "title":
		return txStyles.FirstChild("titleStyle")
	case "body":
		return txStyles.FirstChild("bodyStyle")
	default:
		return txStyles.FirstChild("otherStyle")
	}
}

// chainOf 建一条文字继承链。isPh 决定要不要吃版式/母版的占位符那两层；
// kind 决定母版 txStyles 吃哪一节。
func (r *reader) chainOf(tb *ooxml.Node, phPath []placeholder, isPh bool, kind string) textChain {
	var c textChain
	if lst := tb.FirstChild("lstStyle"); lst != nil {
		c.lvls = append(c.lvls, lst)
	}
	if bp := tb.FirstChild("bodyPr"); bp != nil {
		c.bodies = append(c.bodies, bp)
	}
	if isPh {
		for _, p := range phPath {
			if p.lst != nil {
				c.lvls = append(c.lvls, p.lst)
			}
			if p.bodyPr != nil {
				c.bodies = append(c.bodies, p.bodyPr)
			}
		}
	}
	// 母版的 txStyles 排在占位符两层之后：占位符级写得更贴这一枚形状。
	// 普通形状同样要吃它（PowerPoint 就这么画），所以这一层不看 isPh。
	if m := r.master(); m != nil {
		if sec := styleSection(m.txStyles, kind); sec != nil {
			c.lvls = append(c.lvls, sec)
			if bp := sec.FirstChild("bodyPr"); bp != nil {
				c.bodies = append(c.bodies, bp)
			}
		}
	}
	if root := r.d.tree(ooxml.PartPresentation); root != nil {
		if dt := root.FirstChild("defaultTextStyle"); dt != nil {
			c.lvls = append(c.lvls, dt)
		}
	}
	return c
}

// master 本张幻灯片所依版式的母版（没有版式时没有母版，那条链就短两级）。
func (r *reader) master() *master {
	if r.lay != nil {
		return r.lay.master
	}
	return nil
}

// textOf 读一枚 a:txBody，连同继承链，给出段落与文本框读数。
//
// fontRef 是这一层的最后一档字体（来自 p:style/a:fontRef，见 themeFont）：链上谁都没写字体名时
// 才轮到它，写了就照近处的，不拿主题去盖用户的决定。
func (r *reader) textOf(tb *ooxml.Node, part string, phPath []placeholder, isPh bool, kind string, pal *palette, fontRef string) ([]paraRes, txBox) {
	if tb == nil {
		return nil, txBox{}
	}
	c := r.chainOf(tb, phPath, isPh, kind)
	box := r.bodyBox(c, pal)
	var paras []paraRes
	for _, p := range ooxml.PptxAddressableParas(tb) {
		lvl := ints0(p.FirstChild("pPr").Attr("lvl"), 0)
		st := r.paraStyle(p, c, lvl, pal)
		if st.family == "" {
			st.family = fontRef
		}
		pr := paraRes{
			align: st.align, lnPct: st.lnPct, lnPctPts: st.lnPctPts,
			spcBef: st.spcBef, spcBefPts: st.spcBefPts,
			spcAft: st.spcAft, spcAftPts: st.spcAftPts,
			defSize: st.size, bullet: st.bullet, buColor: st.buColor,
			marL: st.marL, indent: st.indent,
		}
		if n := r.d.paraIndexOf(part, p); n > 0 {
			pr.anchor = slideAnchor(r.slideNo, n)
		}
		for _, ch := range p.Children {
			switch ch.Local {
			case "r":
				pr.runs = append(pr.runs, r.run(ch, st, pal))
			case "br":
				pr.runs = append(pr.runs, runRes{br: true})
			case "fld": // 幻灯片机号/日期：用文件里那次刷新写下的缓存文本，不替它现算
				rr := r.run(ch, st, pal)
				rr.text = ch.FirstChild("t").Text
				if rr.text != "" {
					pr.runs = append(pr.runs, rr)
				}
			}
		}
		paras = append(paras, pr)
	}
	return paras, box
}

// paraStyle 一段的读数：先吃本段的 a:pPr，再沿链「先到先得」补齐。
func (r *reader) paraStyle(p *ooxml.Node, c textChain, lvl int, pal *palette) lvlStyle {
	var st lvlStyle
	r.lvlProps(&st, p.FirstChild("pPr"), pal)
	for _, src := range c.lvls {
		r.lvlProps(&st, findLvl(src, lvl), pal)
	}
	return st
}

// findLvl 在一个 lvlNpPr 容器里找第 lvl 级（文件里从 1 起，规范定到 9 级）。
func findLvl(container *ooxml.Node, lvl int) *ooxml.Node {
	if container == nil || lvl < 0 || lvl > 8 {
		return nil
	}
	return container.FirstChild("lvl" + strconv.Itoa(lvl+1) + "pPr")
}

// lvlProps 把一枚 lvlNpPr / pPr 叠进 st：只补 st 里还没读到的那几枚。
func (r *reader) lvlProps(st *lvlStyle, n *ooxml.Node, pal *palette) {
	if n == nil {
		return
	}
	if a := n.Attr("algn"); a != "" && st.align == "" {
		st.align = alignOf(a)
	}
	if v, ok := ints(n.Attr("marL")); ok && !st.marLSet {
		st.marL, st.marLSet = emuToPt(v), true
	}
	if v, ok := ints(n.Attr("indent")); ok && !st.indentSet {
		st.indent, st.indentSet = emuToPt(v), true
	}
	for _, c := range n.Children {
		switch c.Local {
		case "lnSpc":
			if !st.lnPctSet {
				st.lnPct, st.lnPctPts, st.lnPctSet = spacingOf(c)
			}
		case "spcBef":
			if !st.spcBefSet {
				st.spcBef, st.spcBefPts, st.spcBefSet = spacingOf(c)
			}
		case "spcAft":
			// 段后距与段前距是同一族的两枚：只读一枚的话，「段前 6 磅、段后 12 磅」那一段
			// 在预览里就只有一头的空隙，而文件里那一头确实写着。
			if !st.spcAftSet {
				st.spcAft, st.spcAftPts, st.spcAftSet = spacingOf(c)
			}
		case "buNone":
			// 「本层明说没有符号」也要占住这一格：不占住的话，更远的继承层那枚圆点
			// 会盖到用户显式关掉符号的那一段上——与 b="0" 同一件事。
			if !st.bulletSet {
				st.bulletSet = true
			}
		case "buChar":
			if !st.bulletSet {
				st.bullet, st.bulletSet = c.Attr("char"), true
			}
		case "buAutoNum":
			if !st.bulletSet {
				st.bullet, st.bulletSet = autoNumOf(c.Attr("type")), true
			}
		case "buClr":
			if st.buColor == "" {
				// 取 buClr **里面**那一枚填充：文件写的形状是 <a:buClr><a:solidFill><a:schemeClr…/>
				// 整枚 buClr 直接递进 fillCSS 时，它既不是 solidFill 也不是颜色元素，
				// 于是那一处判据走空——症状不是报错，是项目符号的颜色静静变回正文字色。
				st.buColor = pal.fillCSS(fillOf(c), &r.d.tally)
			}
		}
	}
	r.rPrProps(st, n.FirstChild("defRPr"), pal)
}

// spacingOf 一枚 a:lnSpc / a:spcBef / a:spcAft 里的数。两档币制：
// a:spcPct 是千分比×100（20000＝20），a:spcPts 是**磅×100**（600＝6 磅）。
// 第二返回值＝这一条是绝对磅值，落 CSS 时要带 pt 而不是百分比。
//
// 三族共用这一处是刻意的：它们的单位本来就同一对，各写一遍就会有一处把 spcPts 的
// 100 记成 1000，而那只让空隙小十倍、看着仍是一份正常稿子。
// 本机那份 25 页的《服务介绍》两档都真在用：幻灯片上的段前段后全写 spcPct，母版里有 9 处 spcPts。
func spacingOf(n *ooxml.Node) (float64, bool, bool) {
	if v, ok := percent(n.FirstChild("spcPct").Attr("val")); ok {
		return v * 100, false, true
	}
	if v, ok := ints(n.FirstChild("spcPts").Attr("val")); ok {
		return float64(v) / 100.0, true, true
	}
	return 0, false, false
}

// rPrProps 作用一枚 defRPr（段落级默认）。rPr 不吃这个（那一层是覆盖，见 run）。
func (r *reader) rPrProps(st *lvlStyle, n *ooxml.Node, pal *palette) {
	if n == nil {
		return
	}
	if v, ok := hundredthsPt(n.Attr("sz")); ok && st.size == 0 {
		st.size = v
	}
	if !st.bold.set() {
		st.bold = triOf(n.Attr("b"))
	}
	if !st.ital.set() {
		st.ital = triOf(n.Attr("i"))
	}
	if u := n.Attr("u"); u != "" && !st.underSet {
		st.under, st.underSet = uLine(u), true
	}
	if s := n.Attr("strike"); s != "" && !st.strikeSet {
		st.strike, st.strikeSet = strikeOf(s), true
	}
	if st.color == "" {
		if f := n.FirstChild("solidFill"); f != nil {
			st.color = pal.fillCSS(f, &r.d.tally)
		}
	}
	if st.family == "" {
		if f := pal.typeface(n.FirstChild("latin").Attr("typeface")); f != "" {
			st.family = f
		} else if f := pal.typeface(n.FirstChild("ea").Attr("typeface")); f != "" {
			st.family = f
		}
	}
}

// run 一枚 a:r / a:fld：run 上写的盖过段与继承层，所以这一层是**覆盖**而不是补齐。
func (r *reader) run(n *ooxml.Node, st lvlStyle, pal *palette) runRes {
	rr := runRes{text: n.FirstChild("t").Text, size: st.size, bold: st.bold > 0, ital: st.ital > 0,
		under: st.under, strike: st.strike, color: st.color, family: st.family}
	pr := n.FirstChild("rPr")
	if pr == nil {
		return rr
	}
	if v, ok := hundredthsPt(pr.Attr("sz")); ok {
		rr.size = v
	}
	if t := triOf(pr.Attr("b")); t.set() {
		rr.bold = t > 0
	}
	if t := triOf(pr.Attr("i")); t.set() {
		rr.ital = t > 0
	}
	if u := pr.Attr("u"); u != "" {
		rr.under = uLine(u)
	}
	if s := pr.Attr("strike"); s != "" {
		rr.strike = strikeOf(s)
	}
	if f := pr.FirstChild("solidFill"); f != nil {
		if css := pal.fillCSS(f, &r.d.tally); css != "" {
			rr.color = css
		}
	}
	if f := pal.typeface(pr.FirstChild("latin").Attr("typeface")); f != "" {
		rr.family = f
	} else if f := pal.typeface(pr.FirstChild("ea").Attr("typeface")); f != "" {
		rr.family = f
	}
	return rr
}

// bodyBox 文本框那一层：沿 bodyPr 链先到先得，最后补规范缺省。
//
// 四个内边距的缺省（91440/45720/91440/45720 EMU ＝ 7.2/3.6/7.2/3.6 磅）写在
// ECMA-376 的 a:bodyPr 属性定义里，不是随手挑的数；只有链上没人写过它们时才落笔。
func (r *reader) bodyBox(c textChain, pal *palette) txBox {
	b := txBox{anchor: "t", scale: 1}
	var lIns, tIns, rIns, bIns int64
	var hasL, hasT, hasR, hasB, hasAnchor bool
	for _, n := range c.bodies {
		if n == nil {
			continue
		}
		if v, ok := ints(n.Attr("lIns")); ok && !hasL {
			lIns, hasL = v, true
		}
		if v, ok := ints(n.Attr("tIns")); ok && !hasT {
			tIns, hasT = v, true
		}
		if v, ok := ints(n.Attr("rIns")); ok && !hasR {
			rIns, hasR = v, true
		}
		if v, ok := ints(n.Attr("bIns")); ok && !hasB {
			bIns, hasB = v, true
		}
		if a := n.Attr("anchor"); a != "" && !hasAnchor {
			b.anchor, hasAnchor = a, true
		}
		if w := n.Attr("wrap"); w != "" && !b.wrapSet {
			b.nowrap, b.wrapSet = w == "none", true
		}
		if af := n.FirstChild("normAutofit"); af != nil && !b.scaleSet {
			if v, ok := percent(af.Attr("fontScale")); ok {
				b.scale, b.scaleSet = v, true
			} else {
				// 写了 normAutofit 而没写比例＝PowerPoint 还没折过这一框，按 1 收。
				b.scale, b.scaleSet = 1, true
			}
		}
	}
	b.lIns, b.tIns, b.rIns, b.bIns = emuToPt(orInt(lIns, 91440, hasL)),
		emuToPt(orInt(tIns, 45720, hasT)),
		emuToPt(orInt(rIns, 91440, hasR)),
		emuToPt(orInt(bIns, 45720, hasB))
	return b
}

// orInt 链上读到过就用那个数，没读到就用规范缺省。
func orInt(v int64, def int64, has bool) int64 {
	if has {
		return v
	}
	return def
}

// uLine 下划线：DrawingML 的型比 docx 少，CSS 只画得出单线那一种
// （dbl 与波浪那几型也画成单线，页面上不另开一条声明）。
func uLine(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "none":
		return false
	}
	return true
}

// strikeOf 删除线：ST_TextStrikeType 里只有 noStrike 是「没有」。
// 比较的那一侧必须也是小写——规范里的 token 是驼峰的（noStrike / sngStrike），
// 拿 ToLower 过的串去比 "noStrike" 永远不中，症状是**每一处明说不要删除线的文字都带上删除线**，
// 而页面上看着只是一份普通的稿子。
func strikeOf(s string) bool {
	return strings.ToLower(strings.TrimSpace(s)) != "nostrike"
}

// alignOf DrawingML 的对齐枚举 → CSS 的写法。
func alignOf(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "ctr":
		return "center"
	case "r", "max":
		return "right"
	case "l", "min":
		return "left"
	case "just", "justLow", "both":
		return "justify"
	case "dist":
		return "space-between" // 两端分散：CSS 里只有这一档真把字撑开
	}
	return ""
}

// autoNumOf 自动编号的型 → 预览里那枚**静态**前缀。
//
// 这里不重算序号：编号要跟着同级重置规则走，而那一套判据在文件里没有对应的数可依据，
// 猜出来的号码印在预览上会被当成事实。所以 arabicPeriod 这一族回一个静态 "1."
// 只说明「这里有个编号」，真编号由放映时的 PowerPoint 算。
func autoNumOf(ty string) string {
	switch strings.ToLower(strings.TrimSpace(ty)) {
	case "arabicperiod", "arabicdot", "arabicparen", "circledbcomma", "circleromanbdbcomma":
		return "1."
	case "bulletdisc", "bulletcircle", "bulletsquaresolid", "star":
		return "•"
	}
	return ""
}

// paraText 一段接一段拼成 plain（幻灯片清单里那点标题用）。
func paraText(paras []paraRes) string {
	var out []string
	for _, p := range paras {
		var b strings.Builder
		for _, rr := range p.runs {
			b.WriteString(rr.text)
		}
		if t := strings.TrimSpace(b.String()); t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, " ")
}

// slideAnchor 与 docproc 的 pptx 侧同一条记法：s:张号.p:段号。
func slideAnchor(slideNo, paraNo int) string {
	return "s:" + strconv.Itoa(slideNo) + ".p:" + strconv.Itoa(paraNo)
}
