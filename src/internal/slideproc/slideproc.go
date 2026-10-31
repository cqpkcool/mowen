// Package slideproc 把一份 .pptx 画成带版式的 HTML：按 a:xfrm 的绝对定位、
// 占位符继承链上的字号与颜色、主题色板解出的底色与描边、以及包内媒体的图。
//
// 为什么单开一包：理由与 sheetproc 那条同形——wordproc 的一台 Engine 要同时交出
// Edit / Format / Type / Measure / RenderHTML 五档，而演示文稿在这一族里只有
// 「画出来」这一档有真读数（写侧的定点改写走 docproc，它认 s:N.p:M 锚点）。
// 并进去就得给另外四档各挂一台永远回「不支持」的机器。
//
// 与 docproc 的分工照旧两条：docproc 管「这一段的字写着什么」，这一包管
// 「这一段穿什么衣服、在画布的哪个位置、多大」。两边的段落记法必须同源，
// 否则预览上的锚点抄去改写就打偏——这一条钉在 html_test.go 的
// TestRenderedRefsMatchDocprocAnchors，判据本身住在 ooxml.PptxAddressableParas。
//
// 单位口径（一件事一把尺子）：EMU→磅只走 wordproc/spi 那一条（EmuPerPt=12700），
// 画布尺寸、版面框、内边距、线宽全用磅落 CSS。**字号是 DrawingML 的百分之一磅**，
// 与 docx 的半磅写法差一倍，所以换算只许住在 nums.go 的 hundredthsPt 那一处。
//
// 画不出来的东西一律点名，不静默：图表、SmartArt、音视频、OLE、公式、阴影与渐变、
// 非矩形轮廓、解不出的颜色、没有版面框的形状、撞闸的行数。理由与 docx 那一族同一条——
// 「预览里没有」与「文件里本来就没有」在界面上长得一样，而只有警告能把它俩分开。
package slideproc

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
)

// 一次画全的闸（用户拍的那一档：不做虚拟滚动，超限就在页面上点名）。
// 切的是**画出来的张数与每页的形状数**，与 filesDocLayout 那道 8MB 体积闸是两件事：
// 体积闸挡的是整包读不读，这两条挡的是「一次同步响应里塞得下多少枚绝对定位元素」。
const (
	// DefaultMaxSlides 一次最多画几张。一份两百多页的路演稿真存在，
	// 而每张是几十枚 div，全画完的 HTML 就不是一个能同步返回的响应了。
	DefaultMaxSlides = 120
	// DefaultMaxShapes 每张幻灯片最多画多少枚**本张**形状（版式与母版的装饰不吃这一道闸：
	// 它们每页都重复，闸若吃它们，第一页就会把后面的装饰全关掉）。
	DefaultMaxShapes = 300
)

// Options 一次渲染的旋钮。零值＝用上面两条缺省、画放映序里的全部幻灯片。
type Options struct {
	MaxSlides int
	MaxShapes int
	// Slide 非 0 时只画放映序里的第 N 张（1 基）。逐张出图比一次画完省一个量级，
	// 前端那排缩略图要的就是这一档：滚到哪儿画到哪儿，而不是先画一百张。
	Slide int
}

func (o Options) maxSlides() int {
	if o.MaxSlides > 0 {
		return o.MaxSlides
	}
	return DefaultMaxSlides
}

func (o Options) maxShapes() int {
	if o.MaxShapes > 0 {
		return o.MaxShapes
	}
	return DefaultMaxShapes
}

// SlideBrief 一张幻灯片的概况：前端左边那一列的张名单与「第 N 张 / 共 M 张」那条就照着它画。
type SlideBrief struct {
	No    int    // 放映序里的位置（1 基）。它与 part 名不一定对得上，见 ooxml.PresentationSlide。
	Part  string // 包内 part 名，逐张出图时按它取。
	Title string // 标题占位符里读到的那点文字；没读到就是空串（不替它编一个「幻灯片 3」）。
	// Named 是「文件里真写了标题」的意思：前端可以显示空标题，但不能显示猜的标题。
	Named     bool
	Hidden    bool // 放映里被跳过（p:sld@state="hidden" 或 sldId@show="0"）
	Shapes    int  // 画出来的本张形状数（装饰不计，它们每页重复）
	Truncated bool // 撞上 maxShapes 或 maxSlides
	TruncAt   int  // 自第几枚形状起没画（0＝没撞形状闸）
}

// Viewed 一次渲染的产出。字段口径与 wordproc 的 Rendered、sheetproc 的 Viewed 对齐
// （HTML + Warnings + 计数），这样版式那一格的前端只认一份形状，换渲染器不必换读法。
type Viewed struct {
	HTML     string
	Slides   []SlideBrief
	WidthPt  float64 // 画布尺寸：sldSz 读出来的那一对。HTML 里每一张的 width/height 就是它两个，
	HeightPt float64 // 所以它不再单独递到前端——递过去就成了第二个出处，而没人读它
	Shapes   int
	Warnings []string
}

// Warn 记一条渲染层面的说明。与另两族同一个理由：前端只拿得到这一份产出，
// 警告没处去就等于没说。
func (v *Viewed) Warn(f string, args ...any) {
	v.Warnings = append(v.Warnings, fmt.Sprintf(f, args...))
}

// Owns 这份文件归不归本包画。给调用方做路由用——Render 里那条拒绝语是给「用户把 .ppt 递进来」
// 这种场景解释用的，不该被当成查询接口拿错误当布尔用。
func Owns(path string) bool {
	return strings.EqualFold(strings.TrimPrefix(lastExt(path), "."), "pptx")
}

// Render 把一份 pptx 画成版式 HTML。
//
// 一趟读完整份：主题、母版、版式这三层会被几十张幻灯片复用，缓存住在 deck 上。
// 逐张各开一趟的话，同一张母版就被解几十遍，而 Measure 类工作在同步响应里跑。
func Render(fileAbs string, o Options) (*Viewed, error) {
	if !Owns(fileAbs) {
		return nil, fmt.Errorf("slideproc 只画 .pptx 的版式（收到 %s）：%s", fileAbs,
			"旧版 .ppt 是二进制格式、这一层没有读者；要读内容请用 docproc 那条，它会明确拒绝 .ppt")
	}
	a, err := ooxml.Open(fileAbs)
	if err != nil {
		return nil, err
	}
	d, err := openDeck(a, o.maxShapes())
	if err != nil {
		return nil, err
	}
	out := &Viewed{WidthPt: d.wPt, HeightPt: d.hPt}

	order := d.slides
	base := 0 // 逐张出图时 order 只是放映序的一个切片，页面上说的「第 N 张」得回到全局位置
	if o.Slide > 0 {
		if o.Slide > len(order) {
			return nil, fmt.Errorf("这份文稿一共 %d 张，没有第 %d 张", len(order), o.Slide)
		}
		base = o.Slide - 1
		order = order[base:o.Slide]
	}
	max := o.maxSlides()
	// 没画的几张先摘出来，**画完再追加**：清单的顺序就是放映序，前端照着它列左边那一栏与
	// 「第 N 张 / 共 M 张」。在画之前就把它们塞进清单，第 3 行会顶在第 1 行上面，
	// 而页面上每一行的页号都跟着错位——那是一条「看着像预览把顺序画乱了」的假象。
	var rest []ooxml.PresentationSlide
	if len(order) > max {
		out.Warn("放映序里有 %d 张，超过一次画全的闸（%d 张）：自第 %d 张起没画。"+
			"这一族不做虚拟滚动——要看全部就把这份演示文稿拆成几份。",
			len(order), max, base+max+1)
		rest = order[max:]
		order = order[:max]
	}

	var b strings.Builder
	b.WriteString(`<div class="ws-deck">`)
	for i, ref := range order {
		no := base + i + 1
		m, lerr := loadSlide(d, ref, no)
		if lerr != nil {
			// 一张读失败不该让整份预览空掉：其余张照样画，这张的名字与原因进警告。
			out.Warn("第 %d 张（%s）版式读取失败：%s", no, ref.Part, lerr)
			out.Slides = append(out.Slides, SlideBrief{No: no, Part: ref.Part, Hidden: ref.Hidden})
			continue
		}
		b.WriteString(slideHTML(m, d, out))
		out.Shapes += m.drawn
	}
	for i, ref := range rest {
		// 没画的那几张仍然进清单：前端的「共 M 张」与左边那一栏要有它们的位置，
		// 少一行就成了「这份稿子只有 120 张」——那是一条假读数。
		out.Slides = append(out.Slides, SlideBrief{
			No: base + max + i + 1, Part: ref.Part, Hidden: ref.Hidden, Truncated: true})
	}
	b.WriteString(`</div>`)
	d.report(out)
	out.HTML = b.String()
	return out, nil
}

// lastExt 取扩展名（带点）。与 sheetproc 同一条理由：路径里的反斜杠在本机是合法的，
// 而这里只关心「最后一个点之后的那截」。
func lastExt(p string) string {
	if i := strings.LastIndexByte(p, '.'); i >= 0 {
		return p[i:]
	}
	return ""
}
