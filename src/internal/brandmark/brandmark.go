// Package brandmark 画 Mowen 的品牌记号：一枚品牌色圆角方块 + 一个白色 M。
//
// 为什么单独成包：这个记号有四条交付路线 —— 托盘图标（运行时吃这里编出的 .ico 字节）、
// PWA 安装图标（static/icons/*.png，go:embed）、浏览器标签 favicon（index.html 里的 data-URI）、
// exe 文件图标（.ico → .syso，Windows 链接器吃进去）。四条路线此前各自持有一份形状，
// 结果是**同一个应用在不同位置是两枚不同的记号**（托盘用 #4A86E8 的几何 M，
// 网页与安装图标用 #2F6FEB 的字体 M）。收成一份之后：
//
//	形状/颜色只有这里能改；资产由 cmd/genicons 从这里重算；围栏逐字节比对资产与这里的输出。
//
// 也就是说「改了记号忘了重生成资产」和「只改了某一条路线」都会打红测试，而不是留下
// 一个肉眼要对比四张图才发现的不一致。
package brandmark

import (
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
)

// AccentHex 是记号的品牌色，也是前端主题里 --accent 的那个值。
// 两处必须同值：围栏拿它去比 style.css，比不上就是红。
const (
	AccentHex = "#4A86E8"
	// WarnHex 是告警角标的红：只用来标「登录项现在有问题」这一件事。
	WarnHex = "#E5484D"
)

// 记号的几何，全部按**画布边长的比例**给，所以任何尺寸下都是同一个形状。
// 导出是给 favicon 的 SVG 与围栏用的：SVG 里那些数字必须由这几个数算出来。
const (
	// CornerRadius 圆角半径 / 边长。
	CornerRadius = 0.22
	// StrokeWidth 白色笔画粗细 / 边长。
	StrokeWidth = 0.13
	// Inset 本体四周留白 / 边长。留边不只是为了好看：铺满画布时圆角的 1 像素羽化带
	// 会正好落在两行像素中心之间，覆盖率非 0 即 1，16px 下得到的是一枚锯齿图标。
	Inset = 0.06
	// MaskableScale maskable 图标的字形缩放。Android 会把图标裁进一个圆里，
	// 记号按 1.0 画时 M 的左下角到中心距离 0.354 边长，压在那条安全线外沿上；
	// 缩到 0.72 后是 0.255，落在 66% 安全圆内，被裁成圆形/圆角/六边形都不会掉笔画。
	MaskableScale = 0.72
)

// GlyphSegments 是 M 的四段折线，坐标在单位正方形内（y 轴向下，与像素一致）。
var GlyphSegments = [][4]float64{
	{0.24, 0.74, 0.24, 0.28},
	{0.24, 0.28, 0.50, 0.56},
	{0.50, 0.56, 0.76, 0.28},
	{0.76, 0.28, 0.76, 0.74},
}

var (
	accentRGB = mustHex(AccentHex)
	warnRGB   = mustHex(WarnHex)
)

type rgba struct{ r, g, b, a uint8 }

// Render 画一枚 size×size 的记号。alert=true 时右下角叠一枚告警角标。
//
// 返回非预乘的 NRGBA：怎么转成 Win32 的 DIB、怎么塞进 ICO 的 BMP 条目，都是编码层的事，
// 纯函数层不掺平台与格式色彩。
func Render(size int, alert bool) *image.NRGBA {
	// GetSystemMetrics(SM_CXSMICON) 在无桌面会话/奇怪会话里会给 0，
	// 而 0×0 位图建出来的结果是「图标位置一片空白」—— 比直接报错更难查，故兜到最小可读尺寸。
	if size < 8 {
		size = 8
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	side := float64(size)
	half := (side - 1) / 2
	margin := math.Max(1, side*Inset)
	ext := half - margin
	radius := CornerRadius * side

	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			cover := roundCoverage(px-half, py-half, ext, radius)
			if alert {
				// 角标是**独立一层**，不受圆角方块的覆盖裁剪：按桌面惯例它要压在本体边上、
				// 甚至探到方块外面一点，被方形轮廓切掉一半就成了角落里一团说不清的红。
				if c, ok := warnLayer(px, py, side); ok {
					img.SetNRGBA(x, y, c)
					continue
				}
			}
			if cover <= 0 {
				img.SetNRGBA(x, y, color.NRGBA{})
				continue
			}
			c := rgba{accentRGB[0], accentRGB[1], accentRGB[2], 255}
			// 白色笔画压在品牌色上；浓度由距离决定，等于自带抗锯齿。
			if ink := glyphCoverage(px, py, side, 1); ink > 0 {
				c = blend(c, rgba{255, 255, 255, 255}, ink)
			}
			c.a = uint8(math.Round(float64(c.a) * cover))
			img.SetNRGBA(x, y, color.NRGBA{c.r, c.g, c.b, c.a})
		}
	}
	return img
}

// RenderFlat 画 maskable 用的满幅版本：整张画布铺满品牌色、不带透明、字形缩小。
//
// 与 Render 的区别全部来自「会被系统裁形」这一个前提：留白和圆角在裁成圆形之后
// 变成一圈透明缺口，所以这里既不留边也不切圆角，改为把字形缩进安全圆。
func RenderFlat(size int) *image.NRGBA {
	if size < 8 {
		size = 8
	}
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	side := float64(size)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			px, py := float64(x)+0.5, float64(y)+0.5
			c := rgba{accentRGB[0], accentRGB[1], accentRGB[2], 255}
			if ink := glyphCoverage(px, py, side, MaskableScale); ink > 0 {
				c = blend(c, rgba{255, 255, 255, 255}, ink)
			}
			img.SetNRGBA(x, y, color.NRGBA{c.r, c.g, c.b, 255})
		}
	}
	return img
}

// 告警角标的位置与半径（单位坐标）。
const (
	badgeCx, badgeCy, badgeR = 0.74, 0.74, 0.17
	// badgeRing 是角标与图标本体之间那道镂空的宽度。
	// 没有它，红色就与品牌色糊成一团，读不出这是「后贴上去的一枚」。
	badgeRing = 0.05
)

// warnLayer 返回角标处该落的颜色，第二个返回值表示这个像素确实归角标管。
// 核心是告警红、外圈镂空透明，两者各自带 1 像素羽化。
func warnLayer(px, py, side float64) (color.NRGBA, bool) {
	d := centerDist(px, py, side, badgeCx, badgeCy)
	core := badgeR * side
	edge := (badgeR + badgeRing) * side
	switch {
	case d <= edge:
		if d > core { // 镂空圈：透出任务栏背景，才成立「另贴了一枚」
			return color.NRGBA{}, true
		}
		a := uint8(math.Round(255 * clamp01(core-d+0.5)))
		return color.NRGBA{warnRGB[0], warnRGB[1], warnRGB[2], a}, true
	}
	return color.NRGBA{}, false
}

// roundCoverage 返回该像素被圆角方块覆盖的比例（0..1）：用 SDF 做 1 像素羽化。
// ext 是方块半边长（像素），radius 是圆角半径。
func roundCoverage(px, py, ext, radius float64) float64 {
	qx := math.Abs(px) - (ext - radius)
	qy := math.Abs(py) - (ext - radius)
	out := math.Hypot(math.Max(qx, 0), math.Max(qy, 0))
	inner := math.Min(math.Max(qx, qy), 0)
	return clamp01(0.5 - (out + inner - radius))
}

// glyphCoverage 返回该点的白色笔画浓度（0..1）。
// 距离在**单位坐标**里算、再乘回尺寸并乘缩放 s ⇒ 笔画粗细随尺寸等比放大，各尺寸下是同一个形状。
func glyphCoverage(px, py, side, s float64) float64 {
	// 把采样点反向缩回单位字形空间：等价于把字形绕中心缩小 s 倍。
	// s==1 这条路刻意保持原样算（不绕 0.5 折一次）：托盘那枚记号历史上就是这么画的，
	// 一次 1 ULP 的往返误差会让羽化边缘某个像素在 254/255 之间翻，而围栏是逐像素比的。
	ux, uy := px/side, py/side
	if s != 1 {
		ux = 0.5 + (ux-0.5)/s
		uy = 0.5 + (uy-0.5)/s
	}
	halfStroke := StrokeWidth * side * s / 2
	best := math.Inf(1)
	for _, seg := range GlyphSegments {
		d := distToSegment(ux, uy, seg[0], seg[1], seg[2], seg[3]) * side * s
		if d < best {
			best = d
		}
	}
	return clamp01(halfStroke - best + 0.5)
}

func centerDist(px, py, side, ux, uy float64) float64 {
	return math.Hypot(px-ux*side, py-uy*side)
}

func distToSegment(px, py, ax, ay, bx, by float64) float64 {
	dx, dy := bx-ax, by-ay
	if dx == 0 && dy == 0 {
		return math.Hypot(px-ax, py-ay)
	}
	t := ((px-ax)*dx + (py-ay)*dy) / (dx*dx + dy*dy)
	t = math.Min(math.Max(t, 0), 1)
	return math.Hypot(px-(ax+t*dx), py-(ay+t*dy))
}

func blend(base, over rgba, t float64) rgba {
	if t <= 0 {
		return base
	}
	if t > 1 {
		t = 1
	}
	mix := func(a, b uint8) uint8 {
		return uint8(math.Round(float64(a) + (float64(b)-float64(a))*t))
	}
	return rgba{mix(base.r, over.r), mix(base.g, over.g), mix(base.b, over.b), 255}
}

func clamp01(v float64) float64 {
	switch {
	case v <= 0:
		return 0
	case v >= 1:
		return 1
	}
	return v
}

// AccentRGB 返回品牌色的三个通道（给「像素对不对」这类判据用）。
func AccentRGB() [3]uint8 { return accentRGB }

// WarnRGB 返回告警红的三个通道。
func WarnRGB() [3]uint8 { return warnRGB }

// FaviconSVG 用矢量把同一个记号描一遍，尺寸参数只决定 viewBox。
//
// 这里刻意不复用位图：标签页那枚 16px 由浏览器自己缩放矢量，比塞一张 PNG 少一次
// 「资产没进库」的失败模式。代价是形状得用另一套语言表达 —— 所以那些数字全部由
// CornerRadius / StrokeWidth / Inset / GlyphSegments 算出来，改几何不会漏改这一处。
// 距离场画出的笔画端点是圆的，SVG 侧对应 stroke-linecap/linejoin = round。
func FaviconSVG(size int) string {
	s := float64(size)
	m := s * Inset
	d := make([]string, 0, len(GlyphSegments))
	for _, seg := range GlyphSegments {
		d = append(d, "M"+num(seg[0]*s)+" "+num(seg[1]*s)+"L"+num(seg[2]*s)+" "+num(seg[3]*s))
	}
	var b strings.Builder
	b.WriteString("<svg xmlns='http://www.w3.org/2000/svg' viewBox='0 0 ")
	b.WriteString(num(s))
	b.WriteString(" ")
	b.WriteString(num(s))
	b.WriteString("'>")
	b.WriteString("<rect x='" + num(m) + "' y='" + num(m) + "' width='" + num(s-2*m) + "' height='" + num(s-2*m) + "' rx='" + num(CornerRadius*s) + "' fill='" + AccentHex + "'/>")
	b.WriteString("<path d='" + strings.Join(d, "") + "' fill='none' stroke='#FFFFFF' stroke-width='" + num(StrokeWidth*s) + "' stroke-linecap='round' stroke-linejoin='round'/>")
	b.WriteString("</svg>")
	return b.String()
}

// FaviconLinkTag 返回 index.html 头部那一整行 <link rel="icon">。
//
// 一整行而不是只给 href：围栏要拿它和头部那一行**逐字节**比，
// 差一个引号、差一个属性顺序都是红 —— 因为浏览器那边根本没有「差不多就行」。
func FaviconLinkTag(size int) string {
	return "<link rel=\"icon\" href=\"data:image/svg+xml," + svgEscape(FaviconSVG(size)) + "\">"
}

// svgEscape 只做 data-URI 里**必须**转义的三个字符：'<' '>' '#'。
// 单引号包属性 ⇒ 双引号不必转义；空格在 data URI 里浏览器容忍（与既有实现一致），
// 保持不转义能让这一行短一半，而这一行是内联在 HTML 里的。
func svgEscape(s string) string {
	s = strings.ReplaceAll(s, "<", "%3C")
	s = strings.ReplaceAll(s, ">", "%3E")
	return strings.ReplaceAll(s, "#", "%23")
}

// num 把坐标写成最短十进制形式（16 而不是 16.000000、1.92 而不是 1.9200000000000002）。
func num(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

// mustHex 把 "#RRGGBB" 折成三通道。字面量写错时宁可在这里炸，
// 也不要画出一枚黑方块还一路全绿 —— 那正是本包要消灭的那类缺陷。
func mustHex(h string) [3]uint8 {
	if len(h) != 7 || h[0] != '#' {
		panic("brandmark: 颜色字面量不是 #RRGGBB：" + h)
	}
	v, err := strconv.ParseUint(h[1:], 16, 32)
	if err != nil {
		panic("brandmark: 颜色字面量解析失败：" + h)
	}
	return [3]uint8{byte(v >> 16), byte(v >> 8), byte(v)}
}
