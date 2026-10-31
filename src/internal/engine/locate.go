package engine

import (
	"fmt"
	"image"
	"image/color"
	"strings"
)

// 本文件是「按图找位置」与「按色找位置」两条纯像素通道：没有模型、没有 CGO、没有网络，
// 因此每条判据都能在合成图像上量到精确坐标，不依赖任何环境是否就位。
//
// 与 OCR 通道的分工要写清楚（三者形状不同，别互相顶替）：
//   - OCR 认的是「屏幕上写着什么」，位置是文字外接框；
//   - 模板匹配认的是「这张小图出现在哪儿」，用于没有文字的东西（自绘图标、色块、状态灯）；
//   - 颜色扫描认的是「这个颜色第一次出现在哪儿」，用于连形状都不固定的单点（选中态、红点角标）。
// 后两条都不读模型，所以它们不会因为「交付包没带 ONNX」而失效 —— 这正是把它们放在核心层
// （而不是 onnx/ 子包）的理由。

// 滑窗匹配的形状参数。两个数字都是从参照实现逐字搬来的（nuphus-mcp
// crates/desktop-api/src/vision/locate.rs:59 的 THRESHOLD 与 COARSE_STEP），
// 不是本地调出来的：阈值一改，同一张截图上「找到 / 找不到」的边界就整体漂移，
// 而那种漂移在真机上表现为「偶尔点不到」，没有任何一处会报错。
const (
	// ImageMatchThreshold 是「平均逐通道绝对差」的判决线，单位是 0~255 的通道值。
	// 判据用的是严格小于（等于阈值算找不到）。
	ImageMatchThreshold = 30.0
	// ImageMatchCoarseStep 是粗扫的步长（像素）：粗扫定位到 4 像素邻域后再逐像素细扫。
	// 少了粗扫，一张 1920x1080 上找一枚 24x24 的模板要跑 200 万次窗口比对。
	ImageMatchCoarseStep = 4
)

// LocateMethod 标记结果出自哪条通道（随工具输出给模型看，便于人分辨「是哪种找法找到的」）。
type LocateMethod string

const (
	LocateImageMatch LocateMethod = "image_match"
	LocateColorScan  LocateMethod = "color_scan"
)

// LocateResult 是一次定位的结果。命中时 W/H 是命中区域尺寸（颜色扫描恒为 1x1 单点，
// 模板匹配是模板自身尺寸）；未命中时四个坐标与置信度都归零，而不是留一个「差一点点」的读数——
// 拿未命中的坐标去点击是这个族最贵的一类事故。
type LocateResult struct {
	Found      bool
	X, Y, W, H int
	Confidence float32
	Method     LocateMethod
}

// CenterX/CenterY 给出可直接点击的中心点。
func (r LocateResult) CenterX() int { return r.X + r.W/2 }
func (r LocateResult) CenterY() int { return r.Y + r.H/2 }

// DeltaColor 是**逐通道**的 RGB 容差，不是欧氏距离。
//
// 为什么不能用一个距离：截图里最常见的两种「看着一样」的颜色是抗锯齿后的浅灰与深色背景上的
// 彩色边，它们相对目标的偏差在三通道上完全不均匀。一个标量容差要么放过一大片不该放过的，
// 要么把该认的判掉。参照实现那条注释（DaMo 风格的 "203040" = dr/dg/db 三段）就是为这件事写的。
type DeltaColor struct {
	DR uint8 // R 通道允许的最大偏差
	DG uint8 // G 通道允许的最大偏差
	DB uint8 // B 通道允许的最大偏差
}

// NewDeltaColor 用同一个值铺满三通道（对应只给一个 tolerance 标量的旧接口）。
func NewDeltaColor(tolerance uint8) DeltaColor {
	return DeltaColor{DR: tolerance, DG: tolerance, DB: tolerance}
}

// ParseDeltaColor 解析 6 位十六进制的三段容差，例如 "203040" → DR=0x20, DG=0x30, DB=0x40。
//
// 长度必须是 6、每段两个十六进制字符；其余形状一律返回 false（不做「缺位补零」那种宽容，
// 因为 "30" 这种输入更可能是用户想给标量容差，静默按 dr=0x00 解释会把一次点击偏到别的控件上）。
func ParseDeltaColor(s string) (DeltaColor, bool) {
	if len(s) != 6 {
		return DeltaColor{}, false
	}
	var out [3]uint8
	for i := 0; i < 3; i++ {
		hi, ok1 := hexVal(s[i*2])
		lo, ok2 := hexVal(s[i*2+1])
		if !ok1 || !ok2 {
			return DeltaColor{}, false
		}
		out[i] = hi<<4 | lo
	}
	return DeltaColor{DR: out[0], DG: out[1], DB: out[2]}, true
}

func hexVal(c byte) (uint8, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	}
	return 0, false
}

// ParseHexRGB 解析 "#rrggbb" 或 "rrggbb" 为目标色，alpha 恒为 255。
//
// 与 ParseDeltaColor 同一口径：形状不对就返回 false，绝不做「缺位补零」那种宽容
// （"f00" 更可能是想写 "#ff0000" 少了一位，静默补全会点到屏幕上另一个颜色上）。
func ParseHexRGB(s string) (color.RGBA, bool) {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "#")
	if len(s) != 6 {
		return color.RGBA{}, false
	}
	var v [3]uint8
	for i := 0; i < 3; i++ {
		hi, ok1 := hexVal(s[i*2])
		lo, ok2 := hexVal(s[i*2+1])
		if !ok1 || !ok2 {
			return color.RGBA{}, false
		}
		v[i] = hi<<4 | lo
	}
	return color.RGBA{R: v[0], G: v[1], B: v[2], A: 255}, true
}

// Matches 判断实际色是否落在目标色的容差盒内（逐通道 absdiff，与参照实现同一口径）。
// 比较的是**闭区间**（偏差恰好等于容差算匹配）。alpha 不参与：截图里那层 alpha 多为 0，
// 拿它当条件会让「PrintWindow 没写 alpha」的正常截屏整幅判不匹配。
func (d DeltaColor) Matches(actual, target color.RGBA) bool {
	return absDiffU8(actual.R, target.R) <= d.DR &&
		absDiffU8(actual.G, target.G) <= d.DG &&
		absDiffU8(actual.B, target.B) <= d.DB
}

// ScanDirection 是颜色扫描的走位顺序。四个方向给出**不同**的首个命中点（图上有多处同色时，
// 谁先被扫到就是谁），所以这不是一个可以随便选的旋钮。
type ScanDirection int

const (
	// ScanLeftTop 左上→右下（默认，与参照实现一致）。
	ScanLeftTop ScanDirection = iota
	ScanRightTop
	ScanLeftBottom
	ScanRightBottom
)

// ParseScanDirection 收 ASCII 方向名（大小写无关）；未识别一律报错，不静默回落默认值——
// 「写了 bottom 却按 top 扫」在多行同色的列表里会点到错的那一行。
func ParseScanDirection(s string) (ScanDirection, error) {
	switch s {
	case "", "left_top", "lt", "default":
		return ScanLeftTop, nil
	case "right_top", "rt":
		return ScanRightTop, nil
	case "left_bottom", "lb":
		return ScanLeftBottom, nil
	case "right_bottom", "rb":
		return ScanRightBottom, nil
	}
	return ScanLeftTop, fmt.Errorf("无法识别的扫描方向 %q（可用：left_top / right_top / left_bottom / right_bottom）", s)
}

// FindImage 在 host 里找模板 tpl 的出现位置（滑窗平均绝对差，粗扫 + 邻域细扫）。
//
// 两条边界形状照参照实现：模板比画面大直接算找不到（不做缩放对齐——缩放一次就等于
// 承认了「屏幕 DPI 与截图来源不一致」，而那正是本仓另一条 DPI 硬事实在防的事）；
// 解码/尺寸异常由调用方在入口拦，这里只吃 image.Image。
func FindImage(host, tpl image.Image) LocateResult {
	method := LocateImageMatch
	h := asRGBA(host)
	t := asRGBA(tpl)
	tw, th := t.Bounds().Dx(), t.Bounds().Dy()
	hw, hh := h.Bounds().Dx(), h.Bounds().Dy()
	if tw <= 0 || th <= 0 || tw > hw || th > hh {
		return LocateResult{Method: method}
	}

	const step = ImageMatchCoarseStep
	bestX, bestY := 0, 0
	bestDiff := maxFloat32

	maxX := hw - tw // 合法起点是 0..=maxX（参照实现的 coarse_x_max 是 maxX+1）
	maxY := hh - th
	for cy := 0; cy <= maxY; cy += step {
		for cx := 0; cx <= maxX; cx += step {
			if d := windowDiff(h, t, cx, cy); d < bestDiff {
				bestDiff, bestX, bestY = d, cx, cy
			}
		}
	}

	// 细扫只在粗扫最优点的 ±step 邻域里逐像素走：粗扫的网格误差最多 step-1，
	// 所以这个邻域足够包住真解；改成全图逐像素只是把耗时乘上 step^2 而不会更准。
	fineX0, fineX1 := bestX-step, bestX+step
	if fineX0 < 0 {
		fineX0 = 0
	}
	if fineX1 > maxX {
		fineX1 = maxX
	}
	fineY0, fineY1 := bestY-step, bestY+step
	if fineY0 < 0 {
		fineY0 = 0
	}
	if fineY1 > maxY {
		fineY1 = maxY
	}
	for fy := fineY0; fy <= fineY1; fy++ {
		for fx := fineX0; fx <= fineX1; fx++ {
			if d := windowDiff(h, t, fx, fy); d < bestDiff {
				bestDiff, bestX, bestY = d, fx, fy
			}
		}
	}

	if bestDiff < ImageMatchThreshold {
		return LocateResult{
			Found:      true,
			X:          bestX,
			Y:          bestY,
			W:          tw,
			H:          th,
			Confidence: 1.0 - bestDiff/(2.0*ImageMatchThreshold),
			Method:     method,
		}
	}
	return LocateResult{Method: method}
}

// FindColor 按逐通道容差扫描首个命中点。
//
// 走位是「外层 y、内层 x」，两个轴各自按方向决定递增还是递减 —— 与参照实现同一形状：
// 换轴顺序会在多行同色的界面上给出不同的那一个，而调用方（模型）看不出区别。
func FindColor(img image.Image, target color.RGBA, delta DeltaColor, dir ScanDirection) LocateResult {
	method := LocateColorScan
	h := asRGBA(img)
	w, hh := h.Bounds().Dx(), h.Bounds().Dy()

	xs := axisRange(w, dirRightFirst(dir))
	ys := axisRange(hh, dirBottomFirst(dir))
	for _, y := range ys {
		for _, x := range xs {
			i := y*h.Stride + x*4
			c := color.RGBA{R: h.Pix[i], G: h.Pix[i+1], B: h.Pix[i+2], A: h.Pix[i+3]}
			if delta.Matches(c, target) {
				return LocateResult{Found: true, X: x, Y: y, W: 1, H: 1, Confidence: 1.0, Method: method}
			}
		}
	}
	return LocateResult{Method: method}
}

// FindColorTolerance 是只给一个标量容差的旧形状（三通道同值）。
func FindColorTolerance(img image.Image, target color.RGBA, tolerance uint8) LocateResult {
	return FindColor(img, target, NewDeltaColor(tolerance), ScanLeftTop)
}

// ───────────────────────── 内部 ─────────────────────────

// windowDiff 是窗口内「逐通道绝对差的均值」，分母是 像素数 * 3（通道数）。
// alpha 不参与（参照实现同样只取 +0/+1/+2 三个字节）。
func windowDiff(host, tpl *image.RGBA, x, y int) float32 {
	tw, th := tpl.Bounds().Dx(), tpl.Bounds().Dy()
	var total uint64
	for ty := 0; ty < th; ty++ {
		hi := (y+ty)*host.Stride + x*4
		ti := ty * tpl.Stride
		for tx := 0; tx < tw; tx++ {
			total += uint64(absDiffU8(host.Pix[hi], tpl.Pix[ti]))
			total += uint64(absDiffU8(host.Pix[hi+1], tpl.Pix[ti+1]))
			total += uint64(absDiffU8(host.Pix[hi+2], tpl.Pix[ti+2]))
			hi += 4
			ti += 4
		}
	}
	return float32(total) / (float32(tw*th) * 3.0)
}

// axisRange 产出 0..n-1 的正序或逆序切片（逆序 = 从右/从下往左/往上扫）。
func axisRange(n int, reverse bool) []int {
	out := make([]int, n)
	for i := 0; i < n; i++ {
		if reverse {
			out[i] = n - 1 - i
		} else {
			out[i] = i
		}
	}
	return out
}

func dirRightFirst(d ScanDirection) bool {
	return d == ScanRightTop || d == ScanRightBottom
}

func dirBottomFirst(d ScanDirection) bool {
	return d == ScanLeftBottom || d == ScanRightBottom
}

func absDiffU8(a, b uint8) uint8 {
	if a > b {
		return a - b
	}
	return b - a
}

const maxFloat32 = float32(3.4028234663852886e38)

// asRGBA 把任意 image.Image 归一成零起点、4 字节/像素的 *image.RGBA。
//
// 为什么要显式归一：滑窗那一路按 `y*Stride + x*4` 直接索引 Pix，而任意来源的图像
// Bounds().Min 可以不为零（解码器与子图都会带偏移）、非 RGBA 的具体类型也不是 4 字节布局。
// 先搬进一张 NewRGBA(rect(0,0,w,h)) 就把这两个自由度都收掉了。
func asRGBA(img image.Image) *image.RGBA {
	if r, ok := img.(*image.RGBA); ok {
		if r.Bounds().Min.X == 0 && r.Bounds().Min.Y == 0 {
			return r
		}
	}
	b := img.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	for y := 0; y < b.Dy(); y++ {
		for x := 0; x < b.Dx(); x++ {
			out.Set(x, y, img.At(b.Min.X+x, b.Min.Y+y))
		}
	}
	return out
}
