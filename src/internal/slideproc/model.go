// 读数：一张幻灯片上每一枚形状的位置、衣服与文字。
//
// 一切都从文件来：位置与尺寸吃 a:xfrm 的 off/ext（EMU→磅），文字吃占位符那条
// 「本张 → 版式 → 母版」的继承链，底色与描边吃形状自己的填充或主题样式引用。
// 读不出的那一截一律记账并点名，不猜。
package slideproc

import (
	"math"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
)

const mathPI = 3.14159265358979323846

// frame 一枚形状的版面框（磅）。rot 是**已经叠好祖先旋转**的角度。
type frame struct {
	x, y, w, h float64
	rot        float64
	flipH      bool
	flipV      bool
}

// boxInfo 文件里写着的 a:xfrm。
type boxInfo struct {
	frm    frame
	child  frame // 组合的子空间（chOff/chExt）；非组合时不用
	hasBox bool  // off 与 ext 都在，且尺寸不是那个「继承」标记（0×0）
	isGrp  bool
}

// readXfrm 读一枚 a:xfrm。
//
// 0×0 那一支是 PowerPoint 的**继承标记**而不是真尺寸：占位符形状常常写成
// `<a:xfrm><a:off x="0" y="0"/><a:ext cx="0" cy="0"/></a:xfrm>`，意思是「位置按版式」。
// 把它当成真盒子画，整枚形状就叠在左上角。一条线（cx>0、cy=0）仍算真尺寸。
func readXfrm(n *ooxml.Node) *boxInfo {
	if n == nil {
		return nil
	}
	off, ext := n.FirstChild("off"), n.FirstChild("ext")
	cx, okx := ints(ext.Attr("cx"))
	cy, oky := ints(ext.Attr("cy"))
	b := &boxInfo{}
	if ox, ok := ints(off.Attr("x")); ok {
		b.frm.x = emuToPt(ox)
	}
	if oy, ok := ints(off.Attr("y")); ok {
		b.frm.y = emuToPt(oy)
	}
	b.frm.w, b.frm.h = emuToPt(cx), emuToPt(cy)
	b.hasBox = okx && oky && (cx > 0 || cy > 0)
	if r, ok := ints(n.Attr("rot")); ok {
		b.frm.rot = float64(r) / 60000.0 // rot 的单位是度的 60000 分之一
	}
	b.frm.flipH = flipOf(n.Attr("flipH"))
	b.frm.flipV = flipOf(n.Attr("flipV"))
	if chOff, chExt := n.FirstChild("chOff"), n.FirstChild("chExt"); chOff != nil && chExt != nil {
		b.isGrp = true
		x, _ := ints(chOff.Attr("x"))
		y, _ := ints(chOff.Attr("y"))
		cx, _ := ints(chExt.Attr("cx"))
		cy, _ := ints(chExt.Attr("cy"))
		b.child = frame{x: emuToPt(x), y: emuToPt(y), w: emuToPt(cx), h: emuToPt(cy)}
	}
	return b
}

// slideModel 一张幻灯片画得出来的全部依据。
type slideModel struct {
	no     int
	part   string
	hidden bool
	bg     string // 画布底色（CSS）
	shapes []shape
	drawn  int
	// truncAt 撞闸后第一枚**没画**的形状号（0＝没撞）。
	truncAt int
	title   string
}

// shape 一枚形状：几何 + 衣服 + 内容（文字 / 图 / 表 / 占位框 四选一）。
type shape struct {
	no   int
	name string
	kind string // text / geom / line / pic / table / hole
	// label 只在 kind=hole 上有值：占位框里写的那句「图表」/「SmartArt 图形」。
	label string
	ph    string // 占位符的 type（title/body/obj…）；空＝普通形状
	frm   frame
	// offSlide 整枚在画布外（PowerPoint 放映里看不见）。仍按文件位置画、由画布裁掉：
	// 静默丢掉才是替文件改了内容。这一枚的账记在 tally.offSlide，页面上那条说明由它出。
	offSlide bool

	fill   string // 底色 CSS
	line   string // 描边颜色 CSS
	lineW  float64
	radius string // border-radius 的值，空＝直角

	paras []paraRes
	tx    txBox
	pic   *picRes
	tbl   *tableRes
}

// txBox 文本框这一层的读数。
type txBox struct {
	anchor  string // t / ctr / b（文件里的枚举，直接落 CSS 时由 html.go 换算）
	lIns    float64
	tIns    float64
	rIns    float64
	bIns    float64
	nowrap  bool // bodyPr@wrap="none"：文字不折行，可溢出色框
	wrapSet bool // 上面那枚是不是链上真读到过（没读到＝沿用 PowerPoint 的 square）
	// scale normAutofit@fontScale 落 0..1：0.625＝PowerPoint 已经把字缩到 62.5% 并写进了文件。
	// 没读到（链上无人写 normAutofit）时是 1，落 CSS 就不乘。
	scale    float64
	scaleSet bool
}

// paraRes 一段。anchor 是 docproc 那侧的 s:N.p:M（同一份判据：ooxml.PptxAddressableParas）。
type paraRes struct {
	anchor    string
	align     string  // left / center / right / justify
	lnPct     float64 // 行距：lnPctPts 假时是百分比（120＝1.2 倍），真时是磅
	lnPctPts  bool    // true＝这一条来自 a:spcPts（绝对磅值）
	spcBef    float64 // 段前距
	spcBefPts bool    // true＝磅，false＝百分比
	spcAft    float64 // 段后距：与段前同一套币制，漏掉它时整篇的行距看着比放映紧一截
	spcAftPts bool
	bullet    string // 画得出来的符号本体；空＝这一段没有符号
	buColor   string
	defSize   float64 // 这一段继承到的缺省字号（磅）：autofit 与行高按它算
	marL      float64 // 本级左缩进（磅）
	indent    float64 // 悬挂缩进（磅，负＝首行凸出）
	runs      []runRes
}

type runRes struct {
	text   string
	br     bool // 段内换行（a:br）：它没有文字，只断一行
	size   float64
	bold   bool
	ital   bool
	under  bool
	strike bool
	color  string
	family string
}

// picRes 一张图。Data 为空就是画不出字节，Why 说得出为什么。
type picRes struct {
	data  []byte
	mime  string
	name  string
	why   string
	cropL int // 千分比×100：源图被裁掉的那四边
	cropT int
	cropR int
	cropB int
}

// tableRes 一张 DrawingML 表格。列宽按 gridCol 的比例落进那枚版面框。
//
// 这里没有「表样式」那一枚：tableStyleId 只记账不套用，而那笔账住在 deck 的 tally 上
// （页面上那条说明由它出）——读数里留一份没人读的 bool 就是留一份会和那条账各自漂移的副本。
type tableRes struct {
	cols []float64 // 每列占的比例（合计 1）
	rows []tableRow
}

type tableRow struct {
	h     float64 // 磅（文件写的行高；浏览器把它当下限）
	cells []tableCell
}

type tableCell struct {
	paras   []paraRes
	tx      cellTx
	colSpan int
	rowSpan int
	// hMerge/vMerge 是 DrawingML 的「延续上一格/上一行」标记：真值只出现在被合并那几格上，
	// 而**起点格**自己写的是 gridSpan/rowSpan。两者都要读，否则合并格会画成两遍空格。
	hMerge bool
	vMerge bool
	bg     string
}

// cellTx 一格文字框的内边距与锚定（文件没写时吃 a:bodyPr 的规范缺省，见 text.go）。
type cellTx struct {
	anchor string
	nowrap bool
	lIns   float64
	tIns   float64
	rIns   float64
	bIns   float64
}

// loadSlide 读一张幻灯片。
//
// z 序照 PowerPoint：母版装饰在最下、版式装饰居中、本张形状在最上。
// 装饰形状不吃占位符继承（它们本来就不是占位符），也不领 s:N.p:M 号。
func loadSlide(d *deck, ref ooxml.PresentationSlide, no int) (*slideModel, error) {
	root := d.tree(ref.Part)
	if root == nil {
		return nil, errNoPart
	}
	d.indexParas(ref.Part, root)
	m := &slideModel{no: no, part: ref.Part, hidden: ref.Hidden}
	cSld := root.FirstChild("cSld")
	lay := d.layoutOf(ref.Part)
	m.bg = resolveBG(d, cSld.FirstChild("bg"), lay)
	r := &reader{d: d, out: m, slideNo: no, part: ref.Part, lay: lay, pal: paletteOf(lay)}
	var deco []*ooxml.Node
	if lay != nil {
		if lay.master != nil && lay.showSp {
			deco = append(deco, lay.master.deco...)
		}
		deco = append(deco, lay.deco...)
	}
	if st := cSld.FirstChild("spTree"); st != nil {
		r.walk(st, deco, nil, true)
	}
	return m, nil
}

// paletteOf 一张幻灯片用谁的色板：它所用版式的母版。没有版式就没有主题，
// 那时全部颜色引用解不出、逐处点名，而不是替文件补一个色。
func paletteOf(lay *layout) *palette {
	if lay != nil && lay.master != nil && lay.master.pal != nil {
		return lay.master.pal
	}
	return emptyPalette
}

// reader 一张幻灯片的读取状态。
type reader struct {
	d       *deck
	out     *slideModel
	slideNo int
	// part 本张幻灯片的 part 名：段落号表与图片关系都按它查。
	part string
	// lay/pal 本张的版式与色板。色板 nil＝这份文件没带主题，一切颜色引用走「解不出」那条账。
	lay *layout
	pal *palette
	// stopped 撞了 maxShapes 那道闸：本张剩下的形状整枚不画。
	stopped bool
}

var errNoPart = &slideErr{"该幻灯片的 part 不在这份包里"}

type slideErr struct{ msg string }

func (e *slideErr) Error() string { return e.msg }

// coord 一枚组合对它子空间的位置关系：父空间里的框，加上子空间里的框。
type coord struct {
	parent frame
	child  frame
}

// walk 走一棵 spTree：先把装饰摆在最下（来自外部 part 的那几枚），再走本层的直接子形状。
//
// 组合（p:grpSp）在这里就地展开并把自己的框压进栈：子形状的坐标住在组合的「子空间」里，
// 不换算就整组偏位——那比「少画一枚」难查得多，页面上看着仍然是齐的。
//
// ownSlide 一路往下传，但**装饰那一拨恒按 false 走**：它们来自版式与母版，既不吃本张那道
// 形状闸，也不领 s:N.p:M 号。把两拨折进同一个 ownSlide，版式装饰就会占掉本张的名额。
func (r *reader) walk(spTree *ooxml.Node, deco []*ooxml.Node, stack []coord, ownSlide bool) {
	items := make([]item, 0, len(deco)+len(spTree.Children))
	for _, n := range deco {
		items = append(items, item{n: n})
	}
	for _, ch := range spTree.Children {
		switch ch.Local {
		case "sp", "grpSp", "pic", "graphicFrame", "cxnSp":
			items = append(items, item{n: ch, ownSlide: ownSlide})
		}
	}
	for _, it := range items {
		if r.stopped {
			return // 撞闸：后面的本张形状整枚不画，页面上点名第几枚起
		}
		if it.n.Local == "grpSp" {
			b := readXfrm(it.n.FirstChild("grpSpPr").FirstChild("xfrm"))
			pushed := b != nil && b.isGrp && b.hasBox && b.child.w > 0 && b.child.h > 0
			if pushed {
				stack = append(stack, coord{parent: b.frm, child: b.child})
			}
			r.walk(it.n, nil, stack, it.ownSlide)
			if pushed {
				stack = stack[:len(stack)-1]
			}
			continue
		}
		r.one(it.n, stack, it.ownSlide)
	}
}

// item 一棵 spTree 里等着走的一枚节点，连同它「是不是本张幻灯片自己的形状」。
type item struct {
	n        *ooxml.Node
	ownSlide bool
}

// one 一枚形状（非组合）。
func (r *reader) one(n *ooxml.Node, stack []coord, ownSlide bool) {
	switch n.Local {
	case "pic":
		r.picture(n, stack, ownSlide)
	case "graphicFrame":
		r.graphicFrame(n, stack, ownSlide)
	default: // sp / cxnSp
		r.textShape(n, stack, ownSlide)
	}
}

// emit 把一枚读好的形状收进模型：本张的形状领名额与形状号，装饰两者都不领。
// 返回 false＝撞了 maxShapes 那道闸，这一枚整枚不画。
//
// 为什么在**读完之后**才领名额：撞闸那枚的段落号已经发出去了，但它后面的本张形状
// 全被 stopped 拦住，于是页面上的锚点仍是 s:N.p:1..k 的一段连续前缀——
// 与 docproc 的编号错位比少画一枚难查得多，这里必须保证不错位。
func (r *reader) emit(sh shape, ownSlide bool) bool {
	if ownSlide {
		if r.out.drawn >= r.d.maxShapes {
			r.out.truncAt = r.out.drawn + 1 // 「从第几枚起没画」只有撞闸这一刻数得出来
			r.stopped = true
			return false
		}
		r.out.drawn++
		sh.no = r.out.drawn
		if isTitleType(sh.ph) && r.out.title == "" {
			r.out.title = paraText(sh.paras)
		}
	}
	// 记在闸门之后：没画的不能算进「被裁掉的」那笔账。装饰也记——它同样落在画布上、同样被裁。
	if sh.offSlide {
		r.d.offSlide++
	}
	r.out.shapes = append(r.out.shapes, sh)
	return true
}

// geomOf 一枚形状的版面框：先读本层的 a:xfrm，再沿占位符继承链往上问，最后把组合的映射叠上。
// 第二返回值＝整条链上都没有可依据的框（这一枚不画，并记进 noGeom）。
func (r *reader) geomOf(x *ooxml.Node, phPath []placeholder, stack []coord, isPh bool) (frame, bool) {
	b := readXfrm(x)
	var f frame
	var ok bool
	if b != nil && b.hasBox {
		f, ok = b.frm, true
	}
	if !ok && isPh {
		for _, p := range phPath { // 本张没写 → 版式 → 母版
			if p.xfrm != nil && p.xfrm.hasBox {
				f, ok = p.xfrm.frm, true
				if b != nil {
					// 旋转与翻转是本张自己写的：位置继承来了，角度仍照本张。
					f.rot, f.flipH, f.flipV = b.frm.rot, b.frm.flipH, b.frm.flipV
				}
				break
			}
		}
	}
	if !ok {
		return frame{}, false
	}
	return mapThrough(f, stack, r.d), true
}

// mapThrough 把一枚框从最内层组合的子空间一路映到幻灯片坐标。
func mapThrough(f frame, stack []coord, d *deck) frame {
	for i := len(stack) - 1; i >= 0; i-- {
		f = mapInto(stack[i], f, d)
	}
	return f
}

// mapInto 子空间里的那一枚框 → 组合所在父空间里的框。
//
// 三条叠加都要算：平移加缩放（PowerPoint 拖动组合边角时改的正是这一对）、
// 组合的翻转（子形状跟着镜像，自己的翻转取反）、组合的旋转（子形状中心绕组合中心转，
// 角度相加）。漏掉任何一条的症状都是「组合里的形状各归各，整组却不对」。
func mapInto(c coord, f frame, d *deck) frame {
	sx, sy := 1.0, 1.0
	if c.child.w > 0 {
		sx = c.parent.w / c.child.w
	}
	if c.child.h > 0 {
		sy = c.parent.h / c.child.h
	}
	out := frame{
		x:     c.parent.x + (f.x-c.child.x)*sx,
		y:     c.parent.y + (f.y-c.child.y)*sy,
		w:     f.w * sx,
		h:     f.h * sy,
		flipH: f.flipH,
		flipV: f.flipV,
	}
	if c.parent.flipH {
		out.x = c.parent.x + c.parent.w - (out.x - c.parent.x) - out.w
		out.flipH = !f.flipH
	}
	if c.parent.flipV {
		out.y = c.parent.y + c.parent.h - (out.y - c.parent.y) - out.h
		out.flipV = !f.flipV
	}
	out.rot = f.rot + c.parent.rot
	if c.parent.rot != 0 {
		if sx != sy {
			d.groupRot++ // 非等比缩放叠旋转：角度与轮廓不再严格保持，页面上如实点名
		}
		th := c.parent.rot * mathPI / 180
		cos, sin := math.Cos(th), math.Sin(th)
		dx := out.x + out.w/2 - (c.parent.x + c.parent.w/2)
		dy := out.y + out.h/2 - (c.parent.y + c.parent.h/2)
		nx := c.parent.x + c.parent.w/2 + dx*cos - dy*sin
		ny := c.parent.y + c.parent.h/2 + dx*sin + dy*cos
		out.x, out.y = nx-out.w/2, ny-out.h/2
	}
	return out
}
