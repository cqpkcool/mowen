// 选区族的「形状」一半：8 位格量化、四种合并模式、浮点域魔棒、抗锯齿、
// 套索（even-odd 多边形）、椭圆选框、单行/单列选框的那一条像素线。
//
// 选区在这里是一种独立类型而不是 Surface：源里选区是一张 GRAY8 的表面
// （单通道、按 256 像素瓦片存），本包的 Surface 是四通道浮点且没有瓦片分块，
// 所以选区用 Selection（flood.go:19-28）承载「Area 上的行主序覆盖率」。
// 瓦片那层是内存调度，不是算术——逐格写回的顺序与分块无关，因此不移植，
// 但「先打到 8 位格再读回来」这一步是算术，一条都没省（见 coverage8）。
//
// 源:crates/algo/src/selection.rs:18-36（SelectionMode）、:80-82（coverage8）、
// :138-157（combine）、:159-161（close）、:167-210（magic_wand）、:416-439（antialias）、
// :770-811（polygon）；crates/algo/src/selection/marquee.rs:19-30（encode8/decode8）、
// :32-82（Ellipse）；crates/ui-egui/src/canvas.rs:236-252（single_line_px）。
//
// 三处刻意没搬的东西，都在真值表之外点名：
//   - marquee.rs:97-124 的 row_span 与 :129-174 的整瓦片快通道：源自己的注释说它是
//     「按行的单调性跳过精确测试」的优化，结果与逐格 coverage 相同；本端口逐格算。
//   - selection.rs:39-76 的 LUT 与瓦片读写：那是 GRAY8 存储的实现，等价于本端的
//     coverage8/decode8 一对（80-82 与 marquee.rs:22/29 的 U8 分支）。
//   - selection.rs:913-1010 的 smooth / feather：走 selection_blur 的 DFT 高斯核，
//     属滤镜一族（任务 #12），接线时遇到羽化/平滑必须点名告警「未移植」。
package fx

import "math"

// SelectionMode 选区的四种合并模式。变体顺序照源（selection.rs:18-36），
// 顺序本身有判据：真值表 SCMB 的 mode 列按 0..3 就是这个顺序，写反了整批红。
type SelectionMode int

const (
	// SelReplace 替换：旧选区完全不看（源里连 prev 都不读）。
	SelReplace SelectionMode = iota
	// SelAdd 加选：取两者较大。
	SelAdd
	// SelSubtract 减选：旧值减去新值，负数折 0。
	SelSubtract
	// SelIntersect 交选：取两者较小。
	SelIntersect
)

// ParseSelectionMode 照源里的 SelectionMode::parse：认不出的字符串一律当 replace，
// 不报错也不回 false（源:selection.rs:79-87，工具栏传进来的是自由文本）。
func ParseSelectionMode(s string) SelectionMode {
	switch s {
	case "add":
		return SelAdd
	case "subtract":
		return SelSubtract
	case "intersect":
		return SelIntersect
	default:
		return SelReplace
	}
}

// coverage8 选区落到 8 位格的量化。源:crates/algo/src/selection.rs:80-82。
//
// 与 surface.go 的 quantizeU8 同式，因此不另写一遍算术，只给选区族一个对得上源文的名字。
// 两者的等价性在 NaN 上成立：Rust 的 `v.clamp(0,1)` 对 NaN 放行、随后 `NaN as u8` 饱和成 0；
// Go 的 clamp01 直接把 NaN 折成 0。两端都是 0，+-Inf 也都在夹取那一步并成 1 与 0。
func coverage8(v float32) uint8 { return quantizeU8(v) }

// decode8 把 8 位格读回浮点。源:marquee.rs:28-30（decode8）＝ color/lib.rs:111 的 U8 分支
// `b as f32 / 255.0`。除法在 float32 上做，先升 float64 再降回来末位会变。
func decode8(b uint8) float32 { return float32(b) / 255.0 }

// maskFromSelection 取选区在 area 上的那块覆盖率。
//
// 源:selection.rs:39-76 的「逐格读 GRAY8 瓦片」：按**文档坐标**读，
// area 之外读到的是缺失瓦片的默认像素（选区表面的默认像素是 0），
// prev 比 area 短（或 prev 自己的 Area 更小）时那几格同样读 0。没有选区（nil）整片是 0。
//
// 为什么按坐标而不是照着下标抄：真值表里每一行的 prev 都正好铺在 area 上，
// 两种写法在那张表上逐格相同；但接线的调用方会把「画布左上角那块旧选区」并进
// 「拖到右下角的新框」，按坐标读才是源的行为，按下标读会把它整体平移。
// 这一条映射由 selection_test.go 的 TestMaskFromSelectionReadsByDocumentCoord 自证
// ——它不是 golden（没有数值期望，只问下标映射），算术判据仍旧只认那张表。
func maskFromSelection(s *Selection, area Rect) []float32 {
	n := int(area.Width()) * int(area.Height())
	out := make([]float32, n)
	if s == nil || n == 0 {
		return out
	}
	w := int(area.Width())
	pw := int(s.Area.Width())
	for i := range out {
		x, y := area.X0+int32(i%w), area.Y0+int32(i/w)
		if !s.Area.Contains(x, y) {
			continue // 缺失瓦片：源里填默认像素 0
		}
		if pi := int(y-s.Area.Y0)*pw + int(x-s.Area.X0); pi >= 0 && pi < len(s.Cov) {
			out[i] = s.Cov[pi]
		}
	}
	return out
}

// CombineSelection 把一块新掩码按 mode 并进旧选区，返回一张新选区；
// 面积为空、或结果整片都是 0 时回 nil（源里 `Option<Surface>`，且 `tile_count()>0`
// 换成「有非零字节」——GRAY8 表面只存有非零字节的瓦片，两者等价）。
//
// 源:selection.rs:138-157。两个必须照抄的口径：
//   - 新掩码先过一遍 q（打到 8 位格再读回）才参与并集/差集/交集，
//     「不足半个 8 位台阶（<0.5/255）什么都不算」这条注释只有在 q 之后才成立；
//   - 合并完的结果还要再过一次 coverage8：源里 row 闭包写回的就是量化后的字节。
//     少这一步，Add 的 0.4+0.4 会变成 0.8 而不是 204/255，整表会红。
func CombineSelection(old *Selection, newCov []float32, area Rect, mode SelectionMode) *Selection {
	if area.IsEmpty() {
		return nil
	}
	q := func(v float32) float32 { return decode8(coverage8(v)) }
	// Replace 那一支源里传的是 None（根本不读 prev），这里用 nil 掩码同样读到 0。
	var prev []float32
	if mode != SelReplace {
		prev = maskFromSelection(old, area)
	}
	n := int(area.Width()) * int(area.Height())
	out := make([]float32, n)
	live := false
	for i := 0; i < n; i++ {
		var v float32
		if i < len(newCov) {
			v = newCov[i]
		}
		var merged float32
		switch mode {
		case SelReplace:
			merged = v
		case SelAdd:
			merged = maxF32(prev[i], q(v))
		case SelSubtract:
			merged = maxF32(prev[i]-q(v), 0)
		default:
			merged = minNumF32(prev[i], q(v))
		}
		out[i] = decode8(coverage8(merged))
		if out[i] != 0.0 {
			live = true
		}
	}
	if !live {
		return nil
	}
	return &Selection{Area: area, Cov: out}
}

// closePix 魔棒在浮点域的「相似」判定。源:selection.rs:159-161。
//
// 两条硬口径：逐通道比较、四个通道都比（含 alpha）；两边 alpha 都为 0 时无条件相似，
// 隐藏 RGB 不参与。容差是 8 位级的浮点量，比较前 +1e-3（与 8 位域那支 wand_region 的
// floor 折档不同，这一支不折档，所以 NaN 容差在这里是「谁都不像」，在那里是「只填同色」）。
//
// 比较写成 `!(d <= lim)` 而不是 `d > lim`：源里是 `d <= tol + 1e-3` 取 all()，
// 任一侧是 NaN（NaN 容差，或像点里带 NaN 通道）时那条比较为假 → 判「不像」。
// 用 `>` 取反在 Go 里对 NaN 恒假，会变成「谁都像」，真值表 W11 那行（tolerance=NaN）立刻红。
func closePix(a, b [4]float32, tol float32) bool {
	if a[3] == 0.0 && b[3] == 0.0 {
		return true
	}
	lim := tol + 1e-3
	for c := 0; c < 4; c++ {
		if !(absF32(a[c]-b[c])*255.0 <= lim) {
			return false
		}
	}
	return true
}

// absF32 浮点绝对值；NaN 原样是 NaN（与 Rust 的 f32::abs 同）。
func absF32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

// MagicWand 浮点域的魔棒：连通时是栈式四邻扩散，非连通时整片按行比对，
// 结束后按 antiAlias 走一遍 3×3 软化。种子在 area 之外回全 0 掩码。
//
// 源:selection.rs:167-210。它与 flood.go 的 WandRegion 不是重复实现：
// 这一支吃浮点像点、出浮点覆盖率，是选区工具自己那条路；那一条吃 8 位像素、出 Region，
// 是桶填那条路。两者在源里就并存（selection.rs:167 与 :255）。
//
// px 是 area 那一块，长度按 area 的宽×高算：area 允许带负偏移（文档坐标），
// 但下标全是相对量，所以源里 px[si] 直接按相对下标取——这一条与源一致，
// px 比 area 短会像源里一样越界 panic，调用方负责递对的长度。
func MagicWand(px [][4]float32, area Rect, seed [2]int32, tolerance float32, contiguous, antiAlias bool) []float32 {
	w, h := int(area.Width()), int(area.Height())
	m := make([]float32, w*h)
	if !area.Contains(seed[0], seed[1]) {
		return m
	}
	si := int(seed[1]-area.Y0)*w + int(seed[0]-area.X0)
	target := px[si]
	if contiguous {
		stack := []int{si}
		m[si] = 1.0
		for len(stack) > 0 {
			i := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			x, y := i%w, i/w
			visit := func(j int) {
				if m[j] == 0.0 && closePix(px[j], target, tolerance) {
					m[j] = 1.0
					stack = append(stack, j)
				}
			}
			if x > 0 {
				visit(i - 1)
			}
			if x+1 < w {
				visit(i + 1)
			}
			if y > 0 {
				visit(i - w)
			}
			if y+1 < h {
				visit(i + w)
			}
		}
	} else {
		// 源:`m.iter_mut().zip(px)`——长度不齐时只覆盖重叠部分（px 正常与 m 等长）。
		n := w * h
		if len(px) < n {
			n = len(px)
		}
		for i := 0; i < n; i++ {
			if closePix(px[i], target, tolerance) {
				m[i] = 1.0
			}
		}
	}
	if antiAlias {
		Antialias(m, w, h)
	}
	return m
}

// Antialias 把二值（或带边缘的）掩码原地软化：3×3 邻域均值，
// 只在「邻域里有和自己不同的格」时改这一格。源:selection.rs:416-439。
//
// 三个不显然的口径都有判据（真值表 SAAS 那七行）：
//   - 越界邻格读的是「自己」，所以图像边缘不会被当成一半透明的 fringe；
//   - 边缘判定用 `v != src[i]`，NaN 与自身不等 ⇒ 含 NaN 的掩码整圈都算边缘；
//   - 已选中的格（src>0.5）保留 0.5..1 的上半段，未选中的用 0..0.5 的下半段，
//     两支的系数差一个 0.5，写成一条就变成「选中的边缘被削一半」。
func Antialias(m []float32, w, h int) {
	src := make([]float32, len(m))
	copy(src, m)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := y*w + x
			var sum, cnt float32
			edge := false
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					xx, yy := x+dx, y+dy
					var v float32
					if xx < 0 || yy < 0 || xx >= w || yy >= h {
						v = src[i]
					} else {
						v = src[yy*w+xx]
					}
					if v != src[i] {
						edge = true
					}
					sum += v
					cnt += 1.0
				}
			}
			if edge {
				if src[i] > 0.5 {
					m[i] = 0.5 + 0.5*sum/cnt
				} else {
					m[i] = 0.5 * sum / cnt
				}
			}
		}
	}
}

// satUsize 把浮点折成下标：Rust 的 `f32 as usize` 是饱和转换，NaN 与非负下界折 0，
// 越过上界停在 int 的最大可用值。源:polygon 里的 `x0.floor() as usize`、`(x1.ceil() as usize).min(w)`。
func satUsize(v float32) int {
	if !(v > 0) { // NaN、负数、0 都落这里
		return 0
	}
	if v >= float32(math.MaxInt32) {
		return math.MaxInt32
	}
	return int(v)
}

// PolygonMask 套索（任意多边形）的覆盖率掩码，行主序铺在 area 上。
// 源:selection.rs:770-811。
//
// 逐行扫描线 + 奇偶配对（even-odd），所以五角星中心是空的，非零环绕那种填法不是它：
// `xs` 排序后两两成对，落单的最后一条交点被丢掉（`as_chunks::<2>().0` 的语义）。
// anti_alias 时每条扫描线取 4 次亚像素采样（sub=4），非 AA 时取格中心（sub=1）。
//
// 两处必须留原样的细节：
//   - 排序用 total_cmp 的序，NaN 排在所有数之后；换成普通 < 比较会让 NaN 交点
//     停在原位，配对就整体错一格（真值表 P9 那行拿的就是这个）；
//   - 覆盖率累加后统一 `min(1.0)`（源:810-812），不是每格夹——
//     自交多边形因此是「叠两次的地方封顶」，不是「叠两次各夹一次再相加」。
func PolygonMask(points [][2]float32, area Rect, antiAlias bool) []float32 {
	w, h := int(area.Width()), int(area.Height())
	m := make([]float32, w*h)
	if len(points) < 3 {
		return m
	}
	sub := 1
	if antiAlias {
		sub = 4
	}
	xs := make([]float32, 0, len(points))
	areaX0 := float32(area.X0)
	areaY0 := float32(area.Y0)
	wF := float32(w)
	subF := float32(sub)
	for py := 0; py < h; py++ {
		for s := 0; s < sub; s++ {
			y := areaY0 + float32(py) + (float32(s)+0.5)/subF
			xs = xs[:0]
			for i := range points {
				a := points[i]
				b := points[(i+1)%len(points)]
				if (a[1] <= y && b[1] > y) || (b[1] <= y && a[1] > y) {
					xs = append(xs, a[0]+(y-a[1])/(b[1]-a[1])*(b[0]-a[0]))
				}
			}
			sortF32Total(xs)
			// 两两成对：源里 `xs.as_chunks::<2>().0`，长度为奇数时最后一条不参与。
			for k := 0; k+1 < len(xs); k += 2 {
				x0 := maxF32(xs[k]-areaX0, 0)
				x1 := minNumF32(xs[k+1]-areaX0, wF)
				if !(x1 > x0) {
					continue
				}
				c0 := satUsize(floorF32(x0))
				c1 := minInt(satUsize(ceilF32(x1)), w)
				for cx := c0; cx < c1; cx++ {
					var cov float32
					if antiAlias {
						cov = minNumF32(float32(cx+1), x1) - maxF32(float32(cx), x0)
					} else {
						c := float32(cx) + 0.5
						cov = 0.0
						if c >= x0 && c < x1 {
							cov = 1.0
						}
					}
					m[py*w+cx] += maxF32(cov, 0) / subF
				}
			}
		}
	}
	for i, v := range m {
		m[i] = minNumF32(v, 1.0)
	}
	return m
}

// ceilF32 向上取整，结果仍是 float32（与 floorF32 同理：经 float64 往返无损）。
func ceilF32(v float32) float32 { return float32(math.Ceil(float64(v))) }

// ellipse 内切于一个矩形的椭圆，逐格判定在 float32 上做。
// 源:marquee.rs:32-82（结构体与 new/inside/full/coverage）。
//
// 「在 f32 上算」是源注释里明写的一条口径：椭圆选框一直这么算，
// 所以它的抗锯齿边缘字节才不会随 f64 改写而变——升到 double 会让边界格换一档。
type ellipse struct {
	cx, cy, rx, ry float32
}

// newEllipse 由外接矩形建椭圆。源:marquee.rs:55-62。
// 圆心用 i64 中间量相加再降 float32：两端都取 i32 极值时也不溢出。
func newEllipse(r Rect) ellipse {
	return ellipse{
		cx: float32(int64(r.X0)+int64(r.X1)) / 2.0,
		cy: float32(int64(r.Y0)+int64(r.Y1)) / 2.0,
		rx: float32(r.Width()) / 2.0,
		ry: float32(r.Height()) / 2.0,
	}
}

// inside 一个连续点是否在椭圆内。源:marquee.rs:64-67。
func (e ellipse) inside(x, y float32) bool {
	dx := (x - e.cx) / e.rx
	dy := (y - e.cy) / e.ry
	return dx*dx+dy*dy <= 1.0
}

// full 这一格被采样到的点是否全在椭圆内：AA 取四角，非 AA 只取中心。
// 源:marquee.rs:72-80。
func (e ellipse) full(x, y int32, aa bool) bool {
	fx, fy := float32(x), float32(y)
	if !aa {
		return e.inside(fx+0.5, fy+0.5)
	}
	return e.inside(fx, fy) && e.inside(fx+1.0, fy) && e.inside(fx, fy+1.0) && e.inside(fx+1.0, fy+1.0)
}

// coverage 这一格的覆盖率，以十六分位计（16 即整格）。源:marquee.rs:84-95。
// 非 AA 时只有 0 与 16 两档；AA 时数 4×4 亚采样里有几枚在Inside。
func (e ellipse) coverage(x, y int32, aa bool) uint8 {
	if e.full(x, y, aa) {
		return 16
	}
	if !aa {
		return 0
	}
	fx, fy := float32(x), float32(y)
	var n uint8
	for i := 0; i < 16; i++ {
		sx := fx + (float32(i%4)+0.5)/4.0
		sy := fy + (float32(i/4)+0.5)/4.0
		if e.inside(sx, sy) {
			n++
		}
	}
	return n
}

// ellipseEnc 十六分位 → 选区表面的 8 位格（再读回浮点）那张 17 项表。
// 源:marquee.rs:136 的 `enc: [u8;17] = from_fn(|n| encode8(n as f32/16))`
// 与 :166 的 `enc[n]`。逐项 decode8 是因为本端存浮点而不是字节。
//
// 这张表由真值表的 SENC 那一行钉死：源里就是「十六分位 → 8 位字节 → 读回浮点」的往返，
// 结果并不等于 n/16 本身（第一项是 0.0627451 而不是 0.0625，因为 encode8 取的是 +0.5 截断）。
// 所以 Go 侧只许用同一对 coverage8/decode8 构造它，不许顺手改成 n/16——
// 那会让椭圆抗锯齿边缘每一档都偏移小半个 8 位格。
var ellipseEnc = func() [17]float32 {
	var e [17]float32
	for n := 0; n <= 16; n++ {
		e[n] = decode8(coverage8(float32(n) / 16.0))
	}
	return e
}()

// EllipseMask 椭圆选框：内切于 r、裁到 clip 的那块选区覆盖率，
// 返回裁剪后的矩形与行主序掩码；两者不相交时回 RectEmpty 与空掩码。
//
// 源:marquee.rs:129-174（ellipse_surface）去掉瓦片存储与 row_span 快通道后的逐格形状：
// 每格取 enc[coverage(x,y,aa)]，整块落空的格留 0（源里 blank 瓦片的默认字节）。
// clip 的存在是因为工具层要把「拖出画布的框」裁回画布（真值表 L5e/L6e/L7e 三行）。
func EllipseMask(r, clip Rect, antiAlias bool) (Rect, []float32) {
	cut := r.Intersect(clip)
	if cut.IsEmpty() {
		return RectEmpty, nil
	}
	e := newEllipse(r)
	w := int(cut.Width())
	m := make([]float32, w*int(cut.Height()))
	i := 0
	for y := cut.Y0; y < cut.Y1; y++ {
		for x := cut.X0; x < cut.X1; x++ {
			m[i] = ellipseEnc[e.coverage(x, y, antiAlias)]
			i++
		}
	}
	return cut, m
}

// MarqueeLine 单行/单列选框这两类工具。源:canvas.rs:236-252 里 Tool 枚举中
// 与这条算术有关的两个变体；其余工具（矩形/椭圆/画笔…）在源里一律回 None，
// 本端口用「没有对应的 MarqueeLine 值」表达同一件事——调用方拿不到第三种取值，
// 也就没有「第三种取值走了哪一支」这种测不到的分支。
type MarqueeLine int

const (
	// LineSingleRow 一行选框：整幅宽、高 1 像素。
	LineSingleRow MarqueeLine = iota
	// LineSingleColumn 一列选框：整幅高、宽 1 像素。
	LineSingleColumn
)

// SingleLinePx 单行/单列选框在指针 p 处选中的那一条像素线，回连续坐标 [x0,y0,x1,y1]。
// 源:crates/ui-egui/src/canvas.rs:236-252（single_line_px）。
//
// 三条回 false 的条件照源：画布宽或高小于 1、p 的任一分量不是有限数（NaN 与 ±Inf）。
// 取整与夹取的顺序是 floor 之后再 clamp 到 [0, size-1]，反过来（先夹再取整）
// 在 24.5 这种值上会把行号送上越界那一档（真值表 N6 那行的判据）。
//
// 为什么从 ui-egui 切而不是本层重写：「像素行取整并夹进画布」这条规则就住在工具层，
// 选区算术层里没有它——不切进来就得由我复述一遍，那就不算真值了。
func SingleLinePx(kind MarqueeLine, size [2]uint32, p [2]float64) ([4]float64, bool) {
	w, h := float64(size[0]), float64(size[1])
	if w < 1.0 || h < 1.0 || !isFinite(p[0]) || !isFinite(p[1]) {
		return [4]float64{}, false
	}
	switch kind {
	case LineSingleRow:
		y := clampF64(math.Floor(p[1]), 0, h-1)
		return [4]float64{0, y, w, y + 1}, true
	default:
		x := clampF64(math.Floor(p[0]), 0, w-1)
		return [4]float64{x, 0, x + 1, h}, true
	}
}

// minNumF32 照 Rust 的 f32::min：任一方是 NaN 就取另一方。
//
// 为什么不用 raster.go 里已有的 minF32：那条是「比大小取小」，右操作数是 NaN 时回 NaN，
// 与 Rust 相反。raster.go 那一处（rowOut[i]=min(sum,1)）的输入域里没有 NaN，所以两者等价；
// 选区族这里 NaN 是明着进得来的（含 NaN 顶点的套索、NaN 容差），必须按 minNum。
func minNumF32(a, b float32) float32 {
	if math.IsNaN(float64(a)) {
		return b
	}
	if math.IsNaN(float64(b)) {
		return a
	}
	if a < b {
		return a
	}
	return b
}

// sortF32Total 按 Rust 的 f32::total_cmp 序原地升排。
// total_cmp 把 NaN 排在两端（-NaN 最小、+NaN 最大）、-0 排在 +0 之前，
// 与 < 比较的区别正好是套索那条扫描线配对的首判据。
// 源:polygon 里的 `xs.sort_by(|a, b| a.total_cmp(b))`；序的定义见 paint.go:176 的 totalCmpKey。
func sortF32Total(xs []float32) {
	for i := 1; i < len(xs); i++ {
		for j := i; j > 0 && totalCmpKey(xs[j-1]) > totalCmpKey(xs[j]); j-- {
			xs[j-1], xs[j] = xs[j], xs[j-1]
		}
	}
}
