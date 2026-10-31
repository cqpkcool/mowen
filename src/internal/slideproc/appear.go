// 衣服与轮廓：一枚形状的底色、描边、圆角，以及一张幻灯片画布的底色。
//
// 两条优先级写在这里，因为 PowerPoint 就是按这两条画的：
//
//  1. **本层写死的优先**：a:spPr 里有 a:solidFill / a:gradFill / a:noFill 时，那一处就是答案，
//     p:style 的样式引用不再补上来。明写 a:noFill 与「没写填充」必须分开——
//     前者是「用户主动点了无填充」，后者才是「去问样式引用」。
//  2. **样式引用兜底**：一份什么都没刷过的自选图形，它的 accent1 底色完全来自
//     p:style/a:fillRef 那枚序号。不实现这一条，出厂主题里的矩形就全成了透明。
//
// 轮廓只画 CSS 表达得出的三型（矩形、圆角矩形、椭圆），其余预设按**外接矩形**画并逐名点名。
// 这不是偷懒：把 penta 画成 rect 的位置与尺寸仍照文件，而按猜的路径画会连尺寸都不对。
package slideproc

import (
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
)

// styleRefs 一枚 p:style 里的四条引用（fill / ln / effect / font）。
type styleRefs struct {
	fillIdx, lnIdx int
	fillHas, lnHas bool
	fillClr, lnClr colorRef
	// font 是 a:fontRef/@idx 的**原文**，不是数字：真实文件里这一格写的是 "minor"/"major"
	// 这两个字面 token（本机那份 25 页的稿子枚枚如此），老文件才写 1/2。
	// 按数字读它会得到 0，于是主题字体那一档永远取不到、症状是「预览的字比 PowerPoint 扁一号」。
	font string
}

func readStyleRefs(n *ooxml.Node) styleRefs {
	var s styleRefs
	if n == nil {
		return s
	}
	if fr := n.FirstChild("fillRef"); fr != nil {
		s.fillIdx, s.fillHas = ints0(fr.Attr("idx"), 0), true
		s.fillClr, _ = readColorRef(firstColorNode(fr))
	}
	if lr := n.FirstChild("lnRef"); lr != nil {
		s.lnIdx, s.lnHas = ints0(lr.Attr("idx"), 0), true
		s.lnClr, _ = readColorRef(firstColorNode(lr))
	}
	s.font = strings.ToLower(strings.TrimSpace(n.FirstChild("fontRef").Attr("idx")))
	return s
}

// refSays 这一层的某条样式引用有没有**真的**说点什么：元素在、且 idx 不是 0。
//
// idx="0" 在样式引用这一族里是明写的答案（「这一格什么都不给」），不是「没写」：
// 本机那份稿子的 225 枚形状全部写着 effectRef idx="0"，把它记成「有一处阴影没画」
// 就是凭空报一笔账；换成 fillRef 则会把用户主动点的「无填充」读成「去问更远的继承层」。
func refSays(st *ooxml.Node, name string) bool {
	n := st.FirstChild(name)
	return n != nil && ints0(n.Attr("idx"), 0) != 0
}

// styleChainOf 一枚形状可用的 p:style，由近到远：本张自己写的 → 版式占位符 → 母版占位符。
//
// 占位符的样式为什么要递下来：版式上那枚标题占位符常带 fillRef（深色版式的标题条就靠它），
// 幻灯片上的文本框只写 `<p:ph type="title"/>` 而不写任何颜色。丢掉这一层，
// 预览里的标题就成了一块透明区域上的白字——而白字在透明的浅底上根本看不见。
func styleChainOf(styleNode *ooxml.Node, phPath []placeholder) []*ooxml.Node {
	var out []*ooxml.Node
	if styleNode != nil {
		out = append(out, styleNode)
	}
	for _, p := range phPath {
		if p.ln != nil {
			out = append(out, p.ln)
		}
	}
	return out
}

// themeFont 一枚形状沿样式链拿到的主题字体（p:style/a:fontRef）。
//
// 它是文字字体这条链的**最远一层**：run 上写的、段落 defRPr 写的、版式与母版 lstStyle 写的
// 都赢过它。放在这里而不是塞进 chainOf 的 lvl 链里，是因为 fontRef 不分 lvlN——
// 它对整枚形状生效，而 lvlProps 是逐级补齐的那一套。
func themeFont(styleNode *ooxml.Node, phPath []placeholder, pal *palette) string {
	if pal == nil {
		return ""
	}
	for _, st := range styleChainOf(styleNode, phPath) {
		refs := readStyleRefs(st)
		if refs.font == "" {
			continue // 这一层没写 fontRef：往远处问
		}
		// 写到了就是这一层的答案，包括 idx="0"（＝明说不用主题字体）：
		// 继续往远处问会让版式那层的字体盖到本张自己关掉它的那枚形状上。
		return pal.fontRefFamily(refs.font)
	}
	return ""
}

// clothes 一枚形状的衣服。返回的 CSS 值空串＝这一条声明不写（文件里没说，或说了 noFill）。
//
// w、h 只喂给圆角那一档换算（roundRect 的 adj 是**短边的百分比**，不是定值磅数）。
func (r *reader) clothes(spPr, styleNode *ooxml.Node, phPath []placeholder, pal *palette, w, h float64) (fill, line string, lineW float64) {
	t := &r.d.tally
	// ── 底色 ──
	if f := fillOf(spPr); f != nil {
		fill = pal.fillCSS(f, t)
	} else {
		for _, st := range styleChainOf(styleNode, phPath) {
			refs := readStyleRefs(st)
			if !refs.fillHas {
				continue // 这一层没写 fillRef，继续往远处问
			}
			// 写到了就由这一层定案：idx="0" 是明说的「无填充」，链条到此为止。
			if refs.fillIdx != 0 {
				fill = pal.styleFillRef(refs.fillIdx, refs.fillClr, t)
			}
			break
		}
	}
	// ── 描边 ──
	ln := spPr.FirstChild("ln")
	css, widthPt, none := pal.lineParts(ln, t)
	if !none {
		if css != "" {
			line = css
		} else {
			for _, st := range styleChainOf(styleNode, phPath) {
				refs := readStyleRefs(st)
				if !refs.lnHas {
					continue
				}
				if refs.lnIdx != 0 {
					c, wpt := pal.styleLineRef(refs.lnIdx, refs.lnClr, t)
					line = c
					if widthPt == 0 {
						widthPt = wpt
					}
				}
				break // 同 fillRef：写到了就是这一层的答案，idx="0"＝明说没描边
			}
		}
		if line != "" && widthPt == 0 {
			widthPt = 1 // 规范给 a:ln 定的缺省线宽是 1 磅（文件没写 w 时才落这一笔）
		}
	}
	// ── 效果的账 ──
	// 阴影/发光/棱面这三族在 CSS 里各有近似写法，但它们参数空间是 OOXML 自家的
	// （a:outerShdw 的 algn/rotWithShape、a:glow 的 radius 那一套）。在这一层重造一套近似画法，
	// 换来的是「预览里的阴影比 PowerPoint 重」这种没人能核对的差，所以一律不画、只点名。
	if spPr.FirstChild("effectLst") != nil || spPr.FirstChild("effectDag") != nil {
		t.effRef++
	}
	for _, st := range styleChainOf(styleNode, phPath) {
		if refSays(st, "effectRef") || refSays(st, "effectStyRef") {
			t.effRef++
			break
		}
	}
	// 箭头（a:headEnd/a:tailEnd）：线的两端在文件里写着是三角形还是箭头，这一层不画。
	// 与阴影同一条理由——要画就得替文件决定那一枚多大、什么形状，而那是改得动结论的自由度；
	// 后果是页面上看不出这条线指向哪头，所以必须点名（那份稿子 72 枚连接线里就有）。
	if ln.FirstChild("headEnd") != nil || ln.FirstChild("tailEnd") != nil {
		t.arrowHead++
	}
	return fill, line, widthPt
}

// geomShape 一枚形状的轮廓 → CSS 画得出的那一档。
//
// 返回值：kind 是 "rect" / "roundRect" / "ellipse" / "line"，radius 是给 border-radius 的值。
// 认不出的预设进 tally.prst（按名字分类，页面上点名时说得出是哪一型），仍按 rect 画。
func geomShape(spPr *ooxml.Node, w, h float64, d *deck) (kind, radius string) {
	pg := spPr.FirstChild("prstGeom")
	if pg == nil {
		if spPr.FirstChild("custGeom") != nil {
			d.custGeom++
		}
		return "rect", ""
	}
	prst := strings.ToLower(strings.TrimSpace(pg.Attr("prst")))
	// 分支标签一律小写：上面刚 ToLower，而规范里的名字是驼峰的（roundRect、straightConnector1）。
	// 拿 "roundRect" 去比 ToLower 过的串永远不中，症状不是报错而是**每一枚圆角矩形都变成直角**，
	// 外加一条「84 枚形状的轮廓没按真实轮廓画」的假账（本机那份稿子的 roundRect×6 就是这么冒出来的）。
	switch prst {
	case "", "rect":
		return "rect", ""
	case "roundrect":
		// adj 是**短边**的千分比×100（缺省 16667＝短边的 16.667%），不是定值磅数：
		// 写成磅数会让扁框的圆角比 PowerPoint 大出一截。
		a := adjVal(pg, 16667)
		r := a / 100000 * minF(w, h)
		return "roundRect", trimNum(r) + "pt"
	case "ellipse", "oval":
		return "ellipse", "50%"
	case "line", "straightconnector1", "bentconnector3", "curvedconnector3":
		return "line", ""
	}
	if d.prst == nil {
		d.prst = map[string]int{}
	}
	d.prst[pg.Attr("prst")]++
	return "rect", ""
}

// adjVal 预设几何的调整值（a:avLst/a:gd name="adj" fmla="val N"）。
// 读不到就回规范给的那一型缺省——**缺省写在形状这一处而不是散在 CSS 里**，
// 这样「圆角到底是几」只有一个答案。
func adjVal(pg *ooxml.Node, def int) float64 {
	if gd := pg.FirstChild("avLst").FirstChild("gd"); gd != nil {
		f := gd.Attr("fmla")
		if v, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(f), "val ")); err == nil {
			return float64(v)
		}
	}
	return float64(def)
}

// resolveBG 一张幻灯片的画布底色，沿「本张 → 版式 → 母版」这条链由近到远。
// 整条链上都没有时回空串并把 bgUnknown 记账——那块显示的是预览页自己的底色，
// 而这一条必须写在页面上，否则用户会把网页的深灰当成文件里的背景。
//
// 三处背景都用**这张幻灯片所用母版**的色板解：语义色（bg1/tx1）的映射表 p:clrMap 挂在母版上，
// 一张幻灯片只有一张母版。版式与母版自己写的 bgRef 也按同一份色板走——
// 各按「那个 part 所属的母版」去查色板的话，多母版文稿里版式那层会查到别的映射上。
func resolveBG(d *deck, bg *ooxml.Node, lay *layout) string {
	pal := paletteOf(lay)
	if c, ok := bgOf(pal, bg, &d.tally); ok {
		return c
	}
	if lay != nil {
		if c, ok := bgOf(pal, lay.bg, &d.tally); ok {
			return c
		}
		if lay.master != nil {
			if c, ok := bgOf(pal, lay.master.bg, &d.tally); ok {
				return c
			}
		}
	}
	d.bgUnknown = true
	return ""
}

// bgOf 一枚 p:bg。第二返回值＝这一处确实写了一个画得出来的背景。
func bgOf(pal *palette, bg *ooxml.Node, t *tally) (string, bool) {
	if bg == nil {
		return "", false
	}
	pr := bg.FirstChild("bgPr")
	if pr == nil {
		// 老形状：p:bg 下面直接是 p:bgRef（Office 2007 时代的文件真这么写）。
		if ref := bg.FirstChild("bgRef"); ref != nil {
			idx := ints0(ref.Attr("idx"), 0)
			sc, _ := readColorRef(firstColorNode(ref))
			if css := pal.bgFillRef(idx, sc, t); css != "" {
				return css, true
			}
		}
		return "", false
	}
	if f := fillOf(pr); f != nil {
		if f.Local == "noFill" {
			return "transparent", true
		}
		if css := pal.fillCSS(f, t); css != "" {
			return css, true
		}
	}
	if ref := pr.FirstChild("bgRef"); ref != nil {
		idx := ints0(ref.Attr("idx"), 0)
		sc, _ := readColorRef(firstColorNode(ref))
		if css := pal.bgFillRef(idx, sc, t); css != "" {
			return css, true
		}
	}
	return "", false
}

// emptyPalette 没有主题时的色板：所有引用解不出，由调用方点名，不替文件编一个底色。
var emptyPalette = &palette{slots: map[string]string{}, clrMap: map[string]string{}}
