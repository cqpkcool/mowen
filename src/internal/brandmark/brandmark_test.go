package brandmark

import (
	"image/color"
	"math"
	"strings"
	"testing"
)

// 图标这一层只有四件事值得钉：形状对不对（尺寸、透明边、抗锯齿）、角标是不是**只**加在右下角、
// maskable 那一枚在被裁成圆之后还留不留得住字形、以及 favicon 的 SVG 是不是真的由同一组几何算出来。
// 像素级判据全部走**区域**而不是具体某个点 —— 换半径/改笔画不该打断围栏，
// 但「角标跑到左上角」「整枚图标变不透明」「SVG 里的数字是手抄的」必须打断。

func TestRenderGeometry(t *testing.T) {
	const size = 32
	img := Render(size, false)
	if img.Bounds().Dx() != size || img.Bounds().Dy() != size {
		t.Fatalf("尺寸不对：%dx%d", img.Bounds().Dx(), img.Bounds().Dy())
	}
	if a := img.NRGBAAt(0, 0).A; a != 0 {
		t.Errorf("左上角必须全透明（圆角方块之外的角不透明度会画出一个方框）：%d", a)
	}
	c := img.NRGBAAt(size/2, size/2)
	if c.A != 255 {
		t.Errorf("正中心必须实心，实际 alpha=%d", c.A)
	}
	accent := AccentRGB()
	// 品牌色取「方块内、离所有笔画都远」的一处探针：M 中间那一竖的下端正好落在正中心，
	// 拿中心点当品牌色探针会永远打不中（而换成任意一个具体点都迟早被字形改动打断，所以这里
	// 只在能算清楚的位置放探针，别处一律按区域判）。
	brand := img.NRGBAAt(size/2, size*17/20) // 0.85 那一点，用整数算免得常量浮点转换
	if brand.A != 255 || brand.R != accent[0] || brand.G != accent[1] || brand.B != accent[2] {
		t.Errorf("下部中心该是品牌色 %v 实心，实际 %v alpha=%d", accent, [3]uint8{brand.R, brand.G, brand.B}, brand.A)
	}
	// 中心线上有一批接近白色的像素 = M 的那几笔真的画出来了。
	var ink int
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			p := img.NRGBAAt(x, y)
			if p.A > 200 && p.R > 200 && p.G > 200 && p.B > 200 {
				ink++
			}
		}
	}
	if ink < size { // 32px 下 M 至少占一整个边长的像素数
		t.Errorf("白色笔画只占 %d 个像素，M 大概没画出来", ink)
	}
	// 抗锯齿：边缘必须存在半透明像素，否则 16px 的圆角是锯齿。
	var feather int
	for y := 0; y < size; y++ {
		p := img.NRGBAAt(size/2, y)
		if p.A > 0 && p.A < 255 {
			feather++
		}
	}
	if feather == 0 {
		t.Error("中心竖线上没有任何半透明像素：边缘羽化没生效")
	}
}

func TestRenderIsPureAndClampsTinySize(t *testing.T) {
	a := Render(24, true)
	b := Render(24, true)
	if !sameBytes(a.Pix, b.Pix) {
		t.Error("同一输入两次画出来不一样：纯函数这一层掺了别的东西")
	}
	if got := Render(0, false).Bounds().Dx(); got != 8 {
		t.Errorf("GetSystemMetrics 给 0 时必须兜到最小可读尺寸 8，实际 %d（0×0 位图的结果是图标位置一片空白）", got)
	}
	if got := Render(-5, false).Bounds().Dx(); got != 8 {
		t.Errorf("负数尺寸同样要兜住，实际 %d", got)
	}
}

func TestAlertBadgeStaysInBottomRight(t *testing.T) {
	size := 32 // 变量而非常量：探针坐标要按 badgeCx 这类浮点常量算，常量表达式会被编译器折成 int(浮点) 而拒编
	plain := Render(size, false)
	badged := Render(size, true)
	warn := WarnRGB()
	var diff, carved, badge int
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			before, after := plain.NRGBAAt(x, y), badged.NRGBAAt(x, y)
			if after.A > 200 && after.R == warn[0] && after.B == warn[2] {
				badge++
			}
			if before == after {
				continue
			}
			diff++
			if x < size/2 || y < size/2 {
				t.Fatalf("角标像素跑到了 (%d,%d)，它只该出现在右下象限", x, y)
			}
			if after.A == 0 && before.A > 0 {
				carved++
			}
		}
	}
	if diff == 0 {
		t.Fatal("挂角标前后一模一样：alert 参数根本没被用上")
	}
	// 镂空那一圈必须真的吃掉本体几个像素，否则红圆点只是「印」在品牌色上，读不出是后贴的。
	if carved == 0 {
		t.Error("角标与本体之间没有镂空圈：告警红会和品牌色糊成一团")
	}
	// 角标不能大过天：它盖掉本体的话，16px 下就只剩一团红、认不出这是我们的图标。
	if badge < 8 || badge*5 > size*size {
		t.Errorf("角标占了 %d 个像素（画布 %d），要么没画要么大过本体", badge, size*size)
	}
	// 角标本体必须是告警色（探针取角标正中，那里必定实心）。
	if p := badged.NRGBAAt(int(badgeCx*float64(size)), int(badgeCy*float64(size))); p != (color.NRGBA{warn[0], warn[1], warn[2], 255}) {
		t.Errorf("角标正中该是实心告警红 %v，实际 %v", warn, [3]uint8{p.R, p.G, p.B})
	}
}

// maskable 那一枚的判据全在「被裁形之后还剩什么」：满幅不透明 + 字形缩进安全圆。
func TestRenderFlatSurvivesSystemMasking(t *testing.T) {
	const size = 108 // Android 自适应图标画布就是 108dp，安全圆直径 66dp
	img := RenderFlat(size)
	accent := AccentRGB()
	for _, p := range []struct{ x, y int }{{0, 0}, {size - 1, 0}, {0, size - 1}, {size - 1, size - 1}, {size / 2, 0}} {
		if c := img.NRGBAAt(p.x, p.y); c.A != 255 {
			t.Fatalf("(%d,%d) 不透明度是 %d：maskable 图标留透明边，被裁成圆之后就是一圈缺口", p.x, p.y, c.A)
		}
	}
	// 四角必须还是品牌色（不是白、不是黑）：留白/圆角一旦被抄进来，裁形后透出的是桌面背景。
	if c := img.NRGBAAt(2, 2); c.R != accent[0] || c.G != accent[1] || c.B != accent[2] {
		t.Errorf("maskable 的四角该是实心品牌色 %v，实际 %v", accent, [3]uint8{c.R, c.G, c.B})
	}
	// 字形必须整个落在安全圆内：取每条笔画端点，缩放后的半径不能超过 33dp（66dp 直径的一半）。
	r := maxGlyphRadius(size)
	if r > 33 {
		t.Errorf("M 的最外沿离中心 %.1f dp，超出 66dp 安全圆的 33 dp：裁成圆形时会被啃掉笔画", r)
	}
	// 阳性对照：不缩放的话它确实会越界 —— 否则上面那条判据可以在空集上通过。
	if plain := maxGlyphRadiusAtScale(size, 1); plain <= 33 {
		t.Errorf("对照失败：按 1.0 画时最外沿 %.1f dp 本来就该超出 33 dp，说明这条判据测不到东西", plain)
	}
	// 缩了也得认得出是 M：白色像素不能少于一个边长。
	var ink int
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if p := img.NRGBAAt(x, y); p.R > 200 && p.G > 200 && p.B > 200 {
				ink++
			}
		}
	}
	if ink < size {
		t.Errorf("maskable 里只有 %d 个白色像素（画布 %d²）：字形缩过头，认不出了", ink, size)
	}
}

// maxGlyphRadius 返回缩放后的 M 各端点到画布中心的最大距离（dp）。
func maxGlyphRadius(size int) float64 { return maxGlyphRadiusAtScale(size, MaskableScale) }

func maxGlyphRadiusAtScale(size int, s float64) float64 {
	best := 0.0
	for _, seg := range GlyphSegments {
		for _, u := range [][2]float64{{seg[0], seg[1]}, {seg[2], seg[3]}} {
			dx := (u[0] - 0.5) * s * float64(size)
			dy := (u[1] - 0.5) * s * float64(size)
			if d := math.Hypot(dx, dy); d > best {
				best = d
			}
		}
	}
	return best
}

// favicon 那一行必须是**算出来的**，不是照着位图手抄的：抄的那份迟早和形状分叉。
// 这里把 SVG 里的数字读回来，逐个核对到几何常量上。
func TestFaviconSVGIsDerivedFromGeometry(t *testing.T) {
	const size = 32
	svg := FaviconSVG(size)
	if !strings.Contains(svg, "fill='"+AccentHex+"'") {
		t.Errorf("SVG 的填充色不是品牌色 %s：%v", AccentHex, svg)
	}
	if strings.Contains(svg, "\"") {
		t.Error("SVG 里出现了双引号：它要内联进 HTML 的 href 属性，双引号会截断属性")
	}
	// 圆角方块：x/y = Inset×边长，宽高 = 边长−2×Inset，rx = CornerRadius×边长。
	m := num(size*Inset)
	for _, want := range []string{"x='" + m + "'", "y='" + m + "'",
		"width='" + num(size-2*size*Inset) + "'", "rx='" + num(CornerRadius*size) + "'"} {
		if !strings.Contains(svg, want) {
			t.Errorf("SVG 缺 %q（这一串由几何常量算出，说明它不是算出来的）：\n%s", want, svg)
		}
	}
	// 笔画：每段折线都要在 d 里出现一次，端点坐标由 GlyphSegments 算。
	for _, seg := range GlyphSegments {
		want := "M" + num(seg[0]*size) + " " + num(seg[1]*size) + "L" + num(seg[2]*size) + " " + num(seg[3]*size)
		if !strings.Contains(svg, want) {
			t.Errorf("SVG 的 d 里缺一段笔画 %q", want)
		}
	}
	if !strings.Contains(svg, "stroke-width='"+num(StrokeWidth*size)+"'") {
		t.Error("SVG 的笔画粗细不是 StrokeWidth 算出来的")
	}
	// 距离场的笔画端点是圆的 ⇒ SVG 侧必须 round，否则 16px 下 M 的四个头是平的、和位图不是一枚。
	for _, need := range []string{"stroke-linecap='round'", "stroke-linejoin='round'"} {
		if !strings.Contains(svg, need) {
			t.Errorf("SVG 缺 %s：与位图那条距离场画法的端点形状不一致", need)
		}
	}
	// data-URI 那一行必须把 < > # 全转义掉：漏一个 '#' 浏览器会把颜色读成空、
	// 漏一个 '<' 则整行 HTML 从这里开始被重新解析。只查 href 里的值 —— 外层 <link> 自己就有尖括号。
	line := FaviconLinkTag(size)
	href := line[strings.Index(line, `href="`)+len(`href="`) : strings.LastIndex(line, `"`)]
	if strings.Count(href, "#")+strings.Count(href, "<")+strings.Count(href, ">") > 0 {
		t.Errorf("href 里还有裸的 '#'/'<'/'>'：%s", firstN(href, 120))
	}
	if !strings.HasPrefix(line, `<link rel="icon" href="data:image/svg+xml,%3Csvg`) {
		t.Errorf("link 行开头不对：%s", firstN(line, 60))
	}
}

func TestHexLiteralsParseToTheBrandColors(t *testing.T) {
	// 这两个值是「围栏拿它去比 CSS」的那一枚，解析错一位就是全站图标换个颜色。
	if got, want := AccentRGB(), [3]uint8{0x4A, 0x86, 0xE8}; got != want {
		t.Errorf("AccentHex %s 解析成 %v，应为 %v", AccentHex, got, want)
	}
	if got, want := WarnRGB(), [3]uint8{0xE5, 0x48, 0x4D}; got != want {
		t.Errorf("WarnHex %s 解析成 %v，应为 %v", WarnHex, got, want)
	}
}

func sameBytes(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func firstN(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
