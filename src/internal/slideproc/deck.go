// 演示文稿这一层：放映序、画布尺寸、主题/母版/版式那条继承链，以及「画不出来」的账。
package slideproc

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// tally 记「文件里确实有、这一层画不出来」的账。
//
// 逐条报会把一份三十页的稿子刷成三十行警告，而「少了两张图」与「每页都少一张」是两个结论：
// 条数才是那把尺。理由与 sheetproc 那族末尾那几条聚合同形。
type tally struct {
	gradient        int            // gradFill → 取了首色
	pattern         int            // pattFill → 取了前景色
	shapePicFill    int            // 形状的底纹是一整张图：不画
	colorUnresolved int            // 色槽查不到、或 prstClr/hslobClr 这一类认不出的颜色
	custGeom        int            // 自定义几何路径 → 按外接矩形画
	prst            map[string]int // 没映射进 CSS 的预设几何，按 prst 名分类
	effRef          int            // effectRef / effectLst：阴影、发光、棱面
	arrowHead       int            // a:headEnd/a:tailEnd：连接线的箭头
	charts          int            // c:chart
	diagrams        int            // SmartArt
	media           int            // 音视频
	ole             int            // 嵌入对象
	math            int            // 公式
	tableStyle      int            // 表格写着 tableStyleId：那套表样式没套用
	noGeom          int            // 整条继承链上都没有版面框
	picNoRef        int            // 图根本没有 r:embed/r:link 引用
	picNoPart       int            // 引用与关系都在，包里没有那个 part
	picExternal     int            // 图的关系在包外：不取字节
	picType         int            // 媒体类型不内联（emf/wmf 这一族）
	picTooBig       int            // 撞了字节闸
	notes           bool           // 带备注页 part
	custShow        bool           // 带自定义放映序列
	bgUnknown       bool           // 整条链上都没有背景色
	noSldSz         bool           // sldSz 缺席或非法，画布尺寸走的是规范缺省那一档
	groupRot        int            // 组合**同时**带旋转与非等比缩放：子形状的角度在那种映射下不精确
	offSlide        int            // 整枚在画布外：放映里看不见，画布会把它裁掉
}

// report 把账摊成几条说明。
func (t *tally) report(v *Viewed) {
	if t.charts > 0 {
		v.Warn("%d 处图表没画：图表的数据与坐标轴住在 chart part 里，这一层只做版式不做绘图，"+
			"页面上留了占位并点名张号。", t.charts)
	}
	if t.diagrams > 0 {
		v.Warn("%d 处 SmartArt 图形没画（那是 diagram parts 的一整棵树）：占位已点名。", t.diagrams)
	}
	if t.media > 0 {
		v.Warn("%d 处音频/视频没画：预览不播媒体。", t.media)
	}
	if t.ole > 0 {
		v.Warn("%d 处嵌入对象（OLE）没画：那是别的程序的文件，这一层不代它显示。", t.ole)
	}
	if t.math > 0 {
		v.Warn("%d 处公式没画：MML 排版不在这一层。", t.math)
	}
	if t.tableStyle > 0 {
		v.Warn("%d 张表格写着 tableStyleId，但那套表样式没套用（它住在 ppt/tableStyles.xml 的清单里，"+
			"这一层不读）：格子的底色只按 a:tcPr 里真写着的那一枚填充，没写的不涂——"+
			"PowerPoint 那里可能是斑马纹与表头底色。", t.tableStyle)
	}
	if n := sumPrst(t.prst) + t.custGeom; n > 0 {
		var named []string
		for k, c := range t.prst {
			named = append(named, fmt.Sprintf("%s×%d", k, c))
		}
		v.Warn("%d 枚形状的非矩形轮廓没按真实轮廓画（其中自定义几何 %d 枚，其余预设：%s）："+
			"这一层只把 CSS 画得出的三种（矩形、圆角矩形、椭圆）换了形状，别的一律按外接矩形，位置与尺寸照文件。",
			n, t.custGeom, strings.Join(named, "、"))
	}
	if t.effRef > 0 {
		v.Warn("%d 处阴影/发光/棱面（效果样式）没画：CSS 侧不重造那套效果。", t.effRef)
	}
	if t.arrowHead > 0 {
		v.Warn("%d 处描边写着箭头（a:headEnd/a:tailEnd）却没画：箭头的形状与大小在 CSS 里没有不改像素的等价写法，"+
			"补一枚就是替文件决定它长什么样。后果是页面上看不出这条线指向哪一头，线本身的位置与长度照文件。",
			t.arrowHead)
	}
	if t.gradient > 0 {
		v.Warn("%d 处渐变底画成了纯色（取渐变的首段）：这一层不重造渐变。", t.gradient)
	}
	if t.pattern > 0 {
		v.Warn("%d 处图案填充（斜纹那一族）画成了它的前景单色。", t.pattern)
	}
	if t.shapePicFill > 0 {
		v.Warn("%d 处形状用整张图当底纹，预览里没画那张底纹（形状本身的边框与文字照旧）。", t.shapePicFill)
	}
	if t.colorUnresolved > 0 {
		v.Warn("%d 处颜色这一层解不出（色槽在主题里查不到，或写的是 prstClr/hslobClr 这类认不出的型），"+
			"那一处沿用页面缺省色，不替它猜一个。", t.colorUnresolved)
	}
	if t.noGeom > 0 {
		v.Warn("%d 枚形状在「本张 → 版式 → 母版」这条继承链上都没写出版面框，预览里没有它："+
			"位置只能由文件给出，这一层不猜。", t.noGeom)
	}
	if t.picNoRef+t.picNoPart+t.picExternal+t.picType+t.picTooBig > 0 {
		v.Warn("%d 张图没画进字节（无媒体引用 %d、包里没那个 part %d、关系在包外 %d、类型不内联（emf/wmf 那一族）%d、撞字节闸 %d）："+
			"页面上按名字留占位框，位置与尺寸照文件。",
			t.picNoRef+t.picNoPart+t.picExternal+t.picType+t.picTooBig,
			t.picNoRef, t.picNoPart, t.picExternal, t.picType, t.picTooBig)
	}
	if t.offSlide > 0 {
		v.Warn("%d 枚形状整个写在画布外（PowerPoint 的放映里看不见它们）："+
			"预览仍按文件的位置画，由画布裁掉，所以画面上没有这一笔——不是没读进来。", t.offSlide)
	}
	if t.groupRot > 0 {
		v.Warn("%d 枚形状在**同时带旋转与非等比缩放**的组合里：那种情况下子形状的角度与轮廓不再严格保持，"+
			"预览按位置与尺寸换算、角度相加。只有旋转（等比）或只有非等比缩放都能精确映射，不记这一笔。",
			t.groupRot)
	}
	if t.notes {
		v.Warn("演讲者备注（notesSlides）没并入预览：它有自己的版面，且不在 s:N 锚点体系里。")
	}
	if t.custShow {
		v.Warn("这份文稿带自定义放映序列（custShowLst）：预览按**主放映序**画，自定义序列里的选页与次序没跟着走。")
	}
	if t.noSldSz {
		v.Warn("这份文稿没写画布尺寸（sldSz 缺席或不是合法的正数），预览按规范缺省的 10×7.5 英寸" +
			"（4:3）摆：PowerPoint 里可能是别的比例，那一整页的形状位置就会跟着比例一起偏。")
	}
	if t.bgUnknown {
		v.Warn("背景色在「本张 → 版式 → 母版 → 主题」这条链上都读不到，预览把画布留成透明：" +
			"于是那块显示的是预览页自己的底色，不是文件里的。")
	}
}

func sumPrst(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}

// placeholder 母版/版式里的一枚占位符：继承链上的一节。
type placeholder struct {
	sel    phSel
	xfrm   *boxInfo    // nil＝这一节没写版面框，继续往下问
	bodyPr *ooxml.Node // 内边距、锚定、自动缩排都在这
	lst    *ooxml.Node // a:lstStyle：各级的文字默认值
	ln     *ooxml.Node // p:style：占位符自己的样式引用（母版上的标题常靠它拿底色）
}

// phSel 占位符的身份证：type 与 idx。
//
// 匹配规则照 ECMA-376 与 PowerPoint 的实际行为：**有 idx 先按 idx 找**（一张版式上可以并排三枚
// type="obj" 的占位符，只靠 type 分不开），idx 没命中或没写再按 type 找。
// type 省略时规范定为 body，所以空串在这里补成 body，而不是当成「什么都匹配不上」。
type phSel struct {
	typ    string
	idx    int
	hasIdx bool
}

func phSelOf(sp *ooxml.Node) (phSel, bool) {
	// 非组合形状的 nv 元素名跟着形状型走：p:sp 是 nvSpPr、p:pic 是 nvPicPr、
	// p:graphicFrame 是 nvGraphicFramePr、p:grpSp 是 nvGrpSpPr。
	// 只认 nvSpPr 的话，版式上一枚作为占位符的**图片框**或表格框就查不到继承，
	// 症状是那一枚的位置与衣服整个丢（它仍在本张里，只是读成了普通形状）。
	var nv *ooxml.Node
	for _, name := range []string{"nvPr", "nvSpPr", "nvPicPr", "nvGraphicFramePr", "nvGrpSpPr", "nvCxnSpPr"} {
		if n := sp.FirstChild(name); n != nil {
			nv = n
			break
		}
	}
	if nv == nil {
		return phSel{}, false
	}
	// ph 挂在 nvXxxPr/nvPr 之下，不是 nvXxxPr 的直接子级：写成两层以下取不到，
	// 于是标题也走正文那条继承，症状是「标题的字比 PowerPoint 小一号」。
	ph := nv.FirstChild("nvPr").FirstChild("ph")
	if ph == nil {
		ph = nv.FirstChild("ph") // 上面那层就是 nvPr 本身（调用方直接递 nvPr 时）
	}
	if ph == nil {
		return phSel{}, false
	}
	typ := strings.ToLower(strings.TrimSpace(ph.Attr("type")))
	if typ == "" {
		typ = "body"
	}
	s := phSel{typ: typ}
	if v := strings.TrimSpace(ph.Attr("idx")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			s.idx, s.hasIdx = n, true
		}
	}
	return s, true
}

// isTitleType 占位符的 type 是不是「标题那一档」——母版的 txStyles 据此选 titleStyle，
// 幻灯片清单也据此认标题。
//
// 入参必须是 phSelOf 归一过的那个小写值，而字面量在这里也**必须全小写**：规范里的名字是驼峰的
// （ctrTitle），一旦照抄成 "ctrTitle" 这一条就永远不命中，症状不是报错而是居中标题那种版式
// 既进不了清单（预览的标题栏是空的）、又拿正文那一节的字号。
// 判据只写这一处：emit 认标题与 textKindOf 选 txStyles 走同一个函数，两者不会再分叉。
func isTitleType(typ string) bool {
	return typ == "title" || typ == "ctrtitle"
}

// phChain 一枚占位符在继承链上的几节，由近到远：本张的版式 → 版式的母版。
// 非占位符（sel 无效）回 nil：普通形状不吃任何继承。
func (d *deck) phChain(lay *layout, sel phSel, isPh bool) []placeholder {
	if !isPh || lay == nil {
		return nil
	}
	var out []placeholder
	if p, ok := match(lay.phs, sel); ok {
		out = append(out, p)
	}
	if lay.master != nil {
		if p, ok := match(lay.master.phs, sel); ok {
			out = append(out, p)
		}
	}
	return out
}

// paraIndexOf 这一段落在 s:N.p:M 里的那枚号（1 基）；不在锚点体系里回 0。
//
// 编号走 ooxml.PptxAddressableParas——docproc 的读取侧发号用的正是同一个函数，
// 于是「预览上的 data-anchor」与「模型抄去改写的锚点」结构上不可能分叉。
func (d *deck) paraIndexOf(part string, n *ooxml.Node) int {
	m := d.paraNo[part]
	if m == nil {
		return 0
	}
	return m[n]
}

// indexParas 建一张幻灯片的段落号表（按文档顺序，1 基）。
func (d *deck) indexParas(part string, root *ooxml.Node) {
	if root == nil || d.paraNo[part] != nil {
		return
	}
	m := map[*ooxml.Node]int{}
	for i, p := range ooxml.PptxAddressableParas(root) {
		m[p] = i + 1
	}
	d.paraNo[part] = m
}

// match 在一串占位符里找这一枚。
func match(list []placeholder, s phSel) (placeholder, bool) {
	if s.hasIdx {
		for _, p := range list {
			if p.sel.hasIdx && p.sel.idx == s.idx {
				return p, true
			}
		}
	}
	for _, p := range list {
		if p.sel.typ == s.typ {
			return p, true
		}
	}
	return placeholder{}, false
}

// master 一张母版：色板语义映射、文字默认、占位符与装饰形状。
type master struct {
	part     string
	pal      *palette
	clrMap   map[string]string
	txStyles *ooxml.Node // p:txStyles（titleStyle / bodyStyle / otherStyle）
	phs      []placeholder
	deco     []*ooxml.Node // 非占位符形状：用了这张母版的每张幻灯片都画它
	bg       *ooxml.Node
}

// layout 一张版式。
type layout struct {
	part   string
	master *master
	phs    []placeholder
	deco   []*ooxml.Node
	bg     *ooxml.Node
	showSp bool // p:sldLayout@showMasterSp（缺省为真）：母版装饰画不画
}

// deck 一份文稿的读侧状态。
type deck struct {
	a      *ooxml.Archive
	wPt    float64
	hPt    float64
	slides []ooxml.PresentationSlide
	// maxShapes 每张幻灯片画多少枚本张形状：由 Render 的闸递进来，
	// 留在 deck 上是因为撞闸那枚要停的是**整棵树的展开**，而不只调用它的那一枚形状。
	maxShapes int
	// bytes 已经内联进 HTML 的图片字节总数（闸见 objects.go 那两条常量）。
	// 记在 deck 上是因为它跨张累计：一份六十页的稿子每页都放行 1MB，总量就不是同步响应扛得住的。
	bytes int

	masters map[string]*master
	layouts map[string]*layout
	trees   map[string]*ooxml.Node // part → 解析好的树（母版/版式会被几十张幻灯片复用）
	// paraNo 段落节点 → 它在 s:N.p:M 里的那枚号（1 基），按 part 分桶。
	// 判据取自 ooxml.PptxAddressableParas，与 docproc 的读取侧同一个函数：
	// 两份排除清单各写一遍，只要有一处对「表里的段落算不算」判断不同，锚点就整体错位。
	paraNo map[string]map[*ooxml.Node]int

	tally
}

func newDeck(a *ooxml.Archive, maxShapes int) *deck {
	return &deck{a: a, maxShapes: maxShapes,
		masters: map[string]*master{}, layouts: map[string]*layout{},
		trees: map[string]*ooxml.Node{}, paraNo: map[string]map[*ooxml.Node]int{},
		tally: tally{prst: map[string]int{}}}
}

// tree 解析并缓存一枚 part 的树。读不到回 nil（调用方决定怎么说）。
func (d *deck) tree(part string) *ooxml.Node {
	if n, has := d.trees[part]; has {
		return n
	}
	raw, ok := d.a.Data(part)
	var n *ooxml.Node
	if ok {
		n, _ = ooxml.ParseTree(raw)
	}
	d.trees[part] = n
	return n
}

// relTarget 某 part 的一条关系目标折成的包内 part 名（按类型后缀找，rId 在这一层用不上）。
//
// 为什么按类型而不是按 rId：slide→layout、layout→master、master→theme 这三条只要认类型，
// 而各 part 的 rId 编号完全是历史遗留（同一份稿子里 slide1 的版式是 rId2、slide2 的是 rId7 很常见）。
// 按编号取就会在换一张版式时取到错的继承链上，症状是「这一页的字比 PowerPoint 大一号」。
func (d *deck) relTarget(part, typeSuffix string) string {
	raw, ok := d.a.Data(ooxml.RelPartPath(part))
	if !ok {
		return ""
	}
	for _, r := range ooxml.ParseRels(raw) {
		if !strings.HasSuffix(r.Type, "/"+typeSuffix) || strings.EqualFold(r.Mode, "External") {
			continue
		}
		return ooxml.RelPart(ooxml.PartDir(part), r.Target)
	}
	return ""
}

// relRids 某 part 的全部关系（图片、图表这些按 rId 取，编号由文件说了算，不能按类型猜）。
func (d *deck) rels(part string) ooxml.Rels {
	raw, ok := d.a.Data(ooxml.RelPartPath(part))
	if !ok {
		return ooxml.Rels{}
	}
	return ooxml.ParseRels(raw)
}

// openDeck 读放映序、画布尺寸与「画不出来的东西」的开局账。
func openDeck(a *ooxml.Archive, maxShapes int) (*deck, error) {
	d := newDeck(a, maxShapes)
	slides := ooxml.PresentationSlides(a)
	if len(slides) == 0 {
		return nil, fmt.Errorf("该 pptx 里排不出放映顺序（缺 %s 或其关系表，或 sldIdLst 为空）", ooxml.PartPresentation)
	}
	d.slides = slides

	if root := d.tree(ooxml.PartPresentation); root != nil {
		// sldSz 是画布本身：一张 16:9 的稿子读成 4:3，整页的比例就都错了，
		// 而不是「某一处偏了」。单位 EMU，落磅走 spi 那把尺（12700 EMU = 1 磅）。
		if sz := root.FirstChild("sldSz"); sz != nil {
			cx, okx := ints(sz.Attr("cx"))
			cy, oky := ints(sz.Attr("cy"))
			if okx && oky && cx > 0 && cy > 0 {
				d.wPt, d.hPt = emuToPt(cx), emuToPt(cy)
			}
		}
		d.custShow = root.FirstChild("custShowLst") != nil
	}
	if d.wPt == 0 || d.hPt == 0 {
		// 规范缺省（ST_SlideSize 的 screen4x3＝10×7.5 英寸），不是随手挑的一个数；
		// 但它是**我们替文件补的**，所以必须在页面上说：PowerPoint 里可能是别的比例。
		d.wPt, d.hPt = spi.PtFromEmu(9144000), spi.PtFromEmu(6858000)
		d.noSldSz = true
	}
	for _, n := range a.Names() {
		if strings.HasPrefix(n, "ppt/notesSlides/notesSlide") {
			d.notes = true
			break
		}
	}
	return d, nil
}

// layoutOf 取一张幻灯片用的版式（连带它的母版）。缓存按 part 名，一份稿子里几十页共用一张版式是常态。
func (d *deck) layoutOf(slidePart string) *layout {
	target := d.relTarget(slidePart, "slideLayout")
	if target == "" {
		return nil
	}
	if l, has := d.layouts[target]; has {
		return l
	}
	root := d.tree(target)
	if root == nil {
		return nil
	}
	l := &layout{part: target}
	cSld := root.FirstChild("cSld")
	l.bg = cSld.FirstChild("bg")
	l.phs, l.deco = splitTree(cSld.FirstChild("spTree"))
	mPart := d.relTarget(target, "slideMaster")
	l.master = d.masterOf(mPart)
	// showMasterSp 住在**版式自己的根元素**上（p:sldLayout@showMasterSp，CT_SlideLayout 的属性，
	// 缺省为真）。它不在 presentation.xml 也不在母版的 sldLayoutIdLst 里——那两处只有 id 与 r:id。
	// 地址读错的后果不是报错而是这一条永远是「真」：用户在版式上关掉「显示母版形状」之后，
	// 预览照样把母版的装饰一层层叠上去。
	l.showSp = onOff(root.Attr("showMasterSp"))
	d.layouts[target] = l
	return l
}

func (d *deck) masterOf(part string) *master {
	if part == "" {
		return nil
	}
	if m, has := d.masters[part]; has {
		return m
	}
	root := d.tree(part)
	if root == nil {
		return nil
	}
	m := &master{part: part}
	cSld := root.FirstChild("cSld")
	m.bg = cSld.FirstChild("bg")
	m.phs, m.deco = splitTree(cSld.FirstChild("spTree"))
	m.txStyles = root.FirstChild("txStyles")
	m.clrMap = clrMapOf(root.FirstChild("clrMap"))
	// 主题：母版的关系里那条；查不到就退回包里第一份 theme part。
	themePart := d.relTarget(part, "theme")
	if themePart == "" {
		themePart = d.firstPart("ppt/theme/", ".xml")
	}
	themeRaw, _ := d.a.Data(themePart)
	m.pal = themePalette(themeRaw)
	if themePart != "" {
		// clrMap 是母版对主题色槽的映射，映射表挂在色板上而不是母版上，
		// 是为了让 resolve 只有一个查色入口。
		m.pal.clrMap = m.clrMap
	}
	d.masters[part] = m
	return m
}

func (d *deck) firstPart(dir, ext string) string {
	for _, n := range d.a.Names() {
		if strings.HasPrefix(n, dir) && strings.HasSuffix(n, ext) {
			return n
		}
	}
	return ""
}

// splitTree 把一棵 spTree 分成「占位符」与「装饰形状」两拨。
//
// 母版与版式上的占位符**不单独画**：PowerPoint 只在本张幻灯片没有那枚占位符时也不显示它
// （界面上那句「单击此处添加标题」是提示文字，不在文件里）。画出来就成了预览比放映多一行字。
// 组合形状整枚留下：组合里既有占位符又有装饰的那种形状极少，拆开算反而把组合的版面框弄丢。
func splitTree(spTree *ooxml.Node) ([]placeholder, []*ooxml.Node) {
	if spTree == nil {
		return nil, nil
	}
	var phs []placeholder
	var deco []*ooxml.Node
	for _, ch := range spTree.Children {
		switch ch.Local {
		case "sp", "grpSp", "pic", "graphicFrame", "cxnSp":
		default:
			continue // nvGrpSpPr / grpSpPr 这些不承载形状
		}
		if sel, isPh := phSelOf(ch); isPh {
			phs = append(phs, placeholderOf(ch, sel))
			continue
		}
		deco = append(deco, ch)
	}
	return phs, deco
}

func placeholderOf(sp *ooxml.Node, sel phSel) placeholder {
	p := placeholder{sel: sel}
	spPr := sp.FirstChild("spPr")
	if x := readXfrm(spPr.FirstChild("xfrm")); x != nil {
		p.xfrm = x
	}
	tx := sp.FirstChild("txBody")
	p.bodyPr = tx.FirstChild("bodyPr")
	p.lst = tx.FirstChild("lstStyle")
	p.ln = sp.FirstChild("style")
	return p
}
