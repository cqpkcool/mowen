// 选区门面：把 fx 里已经落地的选区算术（选框/套索/魔棒/色彩范围/色相/色调/Lab 范围
// + 四种合并 + 扩展/收缩/边界）装配成「给一张图与一组参数，回一张覆盖率掩码」的一次调用。
//
// 为什么需要这一层：fx 那一档是逐函数的算术，签名是给 Go 调用方的（[][]float32、Rect、
// Option 指针）；工具与画布节点递出来的是 JSON。这一层只做三件事——
// 把参数折成 fx 的入参、把各条选区的掩码放到同一个文档坐标系上、把没移植的东西报成可见告警。
// 一条公式都不在这里重写：所有覆盖率都出自 fx 的那几只函数，判据在 fx 的真值表那边。
//
// 坐标口径（与 fx 一致，别在这一层改）：
//   - 文档坐标 = 画布左上角为 (0,0)，x 右 y 下；
//   - 掩码数组恒为整幅画布（宽×高，行主序），EllipseMask 那种「自带裁剪框」的返回值
//     在这里按文档坐标铺回整幅（源:selection.rs:39-76 的 mask_from_surface 就是按坐标取样，
//     照下标抄会把选区平移）；
//   - 覆盖率取值域 0..1，本层不夹（夹与不夹由 fx 各支自己决定，这里夹了就看不出谁没夹）。
package imgproc

import (
	"fmt"
	"math"

	"github.com/mowen/mowen-go/src/internal/imgproc/fx"
	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

// 选区 kinds 的取值域。每一个都必须对应 fx 里一只真的函数，
// 新增一档而 fx 没有对应实现，就必须落成一条可见告警而不是静默回全 0 掩码。
const (
	// SelRect 矩形选框：硬边（Photoshop 的选框本来就没有抗锯齿）。
	SelRect = "rect"
	// SelEllipse 椭圆选框：走 fx.EllipseMask，可选抗锯齿。
	SelEllipse = "ellipse"
	// SelPolygon 套索/多边形：走 fx.PolygonMask，顶点少于 3 回全 0（与源同）。
	SelPolygon = "polygon"
	// SelLineRow 单行选框：整幅宽、高 1 像素，走 fx.SingleLinePx。
	SelLineRow = "line_row"
	// SelLineColumn 单列选框：整幅高、宽 1 像素，走 fx.SingleLinePx。
	SelLineColumn = "line_column"
	// SelWand 魔棒：走 fx.MagicWand（在 8 位量化后的图上泛洪，与源同一条降位口径）。
	SelWand = "wand"
	// SelColorRange 色彩范围（RGB 域，吸管单色）：走 fx.ColorRange。
	SelColorRange = "color_range"
	// SelColorRangeSamples 色彩范围（多枚取样点，可选局部化半径）：走 fx.ColorRangeSamples。
	SelColorRangeSamples = "color_range_samples"
	// SelColorRangeLab 色彩范围（Lab 域）：走 fx.ColorRangeLab，像点由 fx.SrgbToLab 现算。
	SelColorRangeLab = "color_range_lab"
	// SelHueRange 色彩范围的六个色相预选（红/黄/绿/青/蓝/品红）：走 fx.HueRange。
	SelHueRange = "hue_range"
	// SelToneRange 色彩范围的三个色调预选（高光/中间调/阴影）：走 fx.ToneRange。
	SelToneRange = "tone_range"
	// SelInvert 反相选区：Select › Inverse，覆盖率逐格取 1−v。
	SelInvert = "invert"
)

// 合并模式的取值域，与 fx.SelectionMode 一一对应（顺序照源，写反整批错位）。
const (
	// SelModeReplace 替换：旧选区完全不看。
	SelModeReplace = "replace"
	// SelModeAdd 加选。
	SelModeAdd = "add"
	// SelModeSubtract 减选。
	SelModeSubtract = "subtract"
	// SelModeIntersect 交选。
	SelModeIntersect = "intersect"
)

// SelSample 色彩范围的一枚取样点：Color 是取到的颜色（0..1 直通 RGB），
// At 是取样位置的文档坐标；nil 表示「这一枚参与颜色判定但不参与局部化半径」。
// 源:selection.rs:458-462（at: Option<(f32,f32)>）。
type SelSample struct {
	Color [3]float32
	At    *[2]float32
}

// SelSpec 一条选区的参数。Kind 决定其余字段里哪几个被读，读不到的忽略并留一条告警
// （静默忽略参数是这一族最贵的错：模型以为设了容差，实际没有）。
//
// 颜色一律 0..1 浮点（fx 的数值底座），0..255 的换算住在工具层，只在那一侧做一次。
type SelSpec struct {
	// Kind 选区种类，取值见上面那组常量；认不出回 ErrUnsupportedCap 一类的错。
	Kind string
	// Mode 与已有选区的合并方式，空串＝replace（与 fx.ParseSelectionMode 的宽容默认一致）。
	Mode string

	// X/Y/W/H 选框的左上角与尺寸，文档像素（rect 与 ellipse 用；浮点是因为源里就是浮点框）。
	X, Y, W, H float64
	// Points 套索顶点，文档坐标（polygon 用；少于 3 点回全 0，与源同）。
	Points [][2]float32
	// Seed 魔棒种子像素的文档坐标（wand 用，取整后按 Contains 判在不在画布里）。
	Seed [2]int32
	// Point 单行/单列选框的落点（line_row 读 Y、line_column 读 X，浮点，源里 floor 后再夹）。
	Point [2]float64

	// Tolerance 魔棒容差（源里按 8 位格计价，0..255 量级）。
	Tolerance float32
	// Contiguous 魔棒是否只连（false＝全图同色，源里的 non-contiguous 一支）。
	Contiguous bool
	// AntiAlias 椭圆/套索/魔棒那三支的抗锯齿开关。
	AntiAlias bool

	// Color 色彩范围吸管的单色（color_range 用）。
	Color [3]float32
	// Fuzziness 色彩范围模糊度（源里 f = max(fuzziness,0)+1 的那枚入参）。
	Fuzziness float32
	// Samples 多枚取样点（color_range_samples 用）。
	Samples []SelSample
	// LocalizeRadius 局部化半径，文档像素；nil＝不局部化。
	LocalizeRadius *float32

	// HueCenter 色相族的角度（hue_range 用：0/60/120/180/240/300）。
	HueCenter float32
	// ToneLo/ToneHi 色调区间的两端（按 Rec.601 亮度、0..255），ToneFalloff 是区间外的衰减宽度。
	ToneLo, ToneHi, ToneFalloff float32

	// LabLo/LabHi Lab 范围（L 0..100，a/b 名义 −128..127），color_range_lab 用。
	LabLo, LabHi [3]float32
	// LabGrid8 是否先把 Lab 折到 8 位格再比（源里那个 grid8 开关，Photoshop 的
	// 「局部化颜色范围」默认走 8 位那一档）。
	LabGrid8 bool
}

// ModifySpec 选区形变的三个半径：任一为非零值就在那条选区合并完之后施加。
//
// Feather/Smooth 故意留在这里但**不实现**：源里那两支走 selection_blur 的 DFT 高斯核，
// 本包尚未移植。填了非零值必须落成一条可见告警并跳过，不能静默当 0——
// 静默就等于对模型说「羽化生效了」。
type ModifySpec struct {
	Expand   float32
	Contract float32
	Border   float32
	Feather  float32
	Smooth   float32
}

// SelectionStats 一张掩码的可见摘要：给工具回执用，不让模型自己去数像素。
type SelectionStats struct {
	// Bounds 覆盖率非零格的外接框（文档坐标 x0,y0,x1,y1）；整幅为空时四条都是 0 且 Empty 为真。
	Bounds [4]int32
	// Empty 掩码里一个非零格都没有。
	Empty bool
	// SelectedPixels 覆盖率 >0 的格数。
	SelectedPixels int
	// CoverageSum 全部覆盖率之和，即「等效选中像素数」（浮点，抗锯齿的半格在这里计半）。
	CoverageSum float64
	// FullPixels 画布总格数，用来判「全选」。
	FullPixels int
}

// BuildSelection 把一组 SelSpec 依次合并成一张整幅画布的选区，并按 ModifySpec 形变。
//
// px 是画布像点（行主序，长度必须＝w×h），供魔棒与色彩范围那几支取样。
// 返回的 Selection 的 Area 恒为整幅 (0,0,w,h)，所以它的 Cov 可以直接当掩码数组用。
// warnings 只装两类：「这个参数我没移植」与「这个取值域不对，我按哪一档办」，
// 真正的失败（认不出的 Kind、长度不符）回 error，不混进 warnings。
func BuildSelection(px [][4]float32, w, h int, specs []SelSpec, mod ModifySpec) (*fx.Selection, *SelectionStats, []string, error) {
	if w <= 0 || h <= 0 {
		return nil, nil, nil, fmt.Errorf("选区门面：画布尺寸 %dx%d 不合法（必须都大于 0）", w, h)
	}
	if len(px) != w*h {
		return nil, nil, nil, fmt.Errorf("选区门面：像点给了 %d 个，宽×高应为 %d", len(px), w*h)
	}
	canvas := fx.NewRect(0, 0, int32(w), int32(h))
	var warnings []string
	var sel *fx.Selection
	mergedEmpty := false
	for i, s := range specs {
		var cov []float32
		var err error
		if s.Kind == SelInvert {
			// Select › Inverse：对「已经合并到这里的那张掩码」逐格取 1−v，
			// 与 fx.Contract 那条减法同源；没有旧选区时反相＝全选。
			prev := selCov(sel, w*h)
			cov = make([]float32, len(prev))
			for k, v := range prev {
				cov[k] = 1.0 - v
			}
		} else {
			cov, err = coverageOf(s, px, w, h, canvas)
		}
		if err != nil {
			return nil, nil, warnings, fmt.Errorf("第 %d 条选区（%s）：%w", i+1, s.Kind, err)
		}
		mode := fx.ParseSelectionMode(s.Mode)
		if s.Mode != "" && mode == fx.SelReplace && s.Mode != SelModeReplace {
			// fx.ParseSelectionMode 按源是宽容的（认不出当 replace），但工具层的模型需要知道
			// 自己写错的那个词没有被生效，否则「add 写成 addon」会静默变成替换。
			warnings = append(warnings, fmt.Sprintf("第 %d 条选区的合并模式 %q 认不出，按 replace 办", i+1, s.Mode))
		}
		// 空面积在这里不可能出现（canvas 已经过尺寸闸），但「结果整片为 0」是常态：
		// fx.CombineSelection 按源在这里回 nil（Option<Surface>＝None，也就是 Photoshop
		// 「当前没有选区」），两点的套索、画布外的种子、两枚不相交框的交选都走到这一支。
		// 它不是失败：留一张全 0 掩码继续往下合并，下一条的 add/subtract 读它就等于
		// fx.maskFromSelection(nil) 读 0，与源同一条口径。当成错误返回的话，
		// 「选区被减空」会让工具整条报错，而模型需要的是那张空掩码。
		merged := fx.CombineSelection(sel, cov, canvas, mode)
		mergedEmpty = merged == nil
		if merged == nil {
			sel = &fx.Selection{Area: canvas, Cov: make([]float32, w*h)}
		} else {
			sel = merged
		}
	}
	if sel == nil {
		sel = &fx.Selection{Area: canvas, Cov: make([]float32, w*h)}
		warnings = append(warnings, "一条选区都没给，掩码按全空回")
	}
	if mod.Feather != 0 {
		warnings = append(warnings, fmt.Sprintf("羽化 %.3g 未生效：本包还没移植 selection_blur 的高斯核", mod.Feather))
	}
	if mod.Smooth != 0 {
		warnings = append(warnings, fmt.Sprintf("平滑 %.3g 未生效：同上，它走的也是那条高斯核", mod.Smooth))
	}
	cov := sel.Cov
	if mod.Expand != 0 {
		cov = fx.Expand(cov, w, h, mod.Expand)
	}
	if mod.Contract != 0 {
		cov = fx.Contract(cov, w, h, mod.Contract)
	}
	if mod.Border != 0 {
		cov = fx.Border(cov, w, h, mod.Border)
	}
	sel = &fx.Selection{Area: canvas, Cov: cov}
	st := statsOf(cov, w, h)
	// 两条「空」各有各的原因，各留一条：合并就空（交选不相交、两点套索、越界种子）与
	// 形变吃光（收缩/边界）。扩展不可能把掩码变小，所以它不参与后一条的判据。
	shrank := mod.Contract != 0 || mod.Border != 0
	if st.Empty && mergedEmpty && !shrank {
		warnings = append(warnings, "这批选区合并之后是空的（源里这就是「当前没有选区」）：掩码整幅为 0，不当成错误")
	} else if st.Empty && shrank {
		warnings = append(warnings, "形变之后掩码空了：收缩/边界把整块选区吃掉了（扩展只会加不会减）")
	}
	return sel, st, warnings, nil
}

// coverageOf 一条 SelSpec 的覆盖率数组，恒为整幅画布的长度。
//
// 三支的落位差异都在这一个函数里抹平，fx 那几支本身不动：
//   - EllipseMask 回的是「裁剪后的矩形＋该矩形的掩码」，这里按文档坐标铺回整幅；
//   - 单行/单列回的是浮点框（[4]float64），这里折成整数格并夹进画布；
//   - 需要取样的那几支（魔棒与色彩范围族）读的是画布像点，宽行幅传给 ColorRangeSamples。
func coverageOf(s SelSpec, px [][4]float32, w, h int, canvas fx.Rect) ([]float32, error) {
	full := func(v float32) []float32 {
		out := make([]float32, w*h)
		for i := range out {
			out[i] = v
		}
		return out
	}
	switch s.Kind {
	case SelRect:
		cov := full(0)
		x0, y0, x1, y1 := roundRectToCanvas(s.X, s.Y, s.W, s.H, w, h)
		for y := int(y0); y < int(y1); y++ {
			for x := int(x0); x < int(x1); x++ {
				cov[y*w+x] = 1.0
			}
		}
		return cov, nil
	case SelEllipse:
		r := fx.NewRect(i32Floor(s.X), i32Floor(s.Y), i32Ceil(s.X+s.W), i32Ceil(s.Y+s.H))
		cut, cov := fx.EllipseMask(r, canvas, s.AntiAlias)
		out := full(0)
		if cut.IsEmpty() {
			return out, nil
		}
		// 裁剪框到整幅的搬运按文档坐标做：cut 的左上角可能不是 (0,0)。
		for y := 0; y < int(cut.Height()); y++ {
			for x := 0; x < int(cut.Width()); x++ {
				dy := int(cut.Y0) + y
				dx := int(cut.X0) + x
				if dx < 0 || dy < 0 || dx >= w || dy >= h {
					continue
				}
				out[dy*w+dx] = cov[y*int(cut.Width())+x]
			}
		}
		return out, nil
	case SelPolygon:
		return fx.PolygonMask(s.Points, canvas, s.AntiAlias), nil
	case SelLineRow, SelLineColumn:
		kind := fx.LineSingleRow
		if s.Kind == SelLineColumn {
			kind = fx.LineSingleColumn
		}
		line, ok := fx.SingleLinePx(kind, [2]uint32{uint32(w), uint32(h)}, s.Point)
		out := full(0)
		if !ok {
			return out, nil
		}
		x0, y0, x1, y1 := int32(line[0]), int32(line[1]), int32(line[2]), int32(line[3])
		for y := int(y0); y < int(y1); y++ {
			for x := int(x0); x < int(x1); x++ {
				if x >= 0 && y >= 0 && x < w && y < h {
					out[y*w+x] = 1.0
				}
			}
		}
		return out, nil
	case SelWand:
		return fx.MagicWand(px, canvas, s.Seed, s.Tolerance, s.Contiguous, s.AntiAlias), nil
	case SelColorRange:
		return fx.ColorRange(px, s.Color, s.Fuzziness), nil
	case SelColorRangeSamples:
		samples := make([]fx.RangeSample, len(s.Samples))
		for i, sm := range s.Samples {
			var at *[2]float32
			if sm.At != nil {
				v := *sm.At
				at = &v
			}
			samples[i] = fx.RangeSample{Color: sm.Color, At: at}
		}
		// fx.ColorRangeSamples 是逐枚取样点看 `s.At != nil` 才乘局部化衰减的
		// （selection.rs:469-489），所以「给了半径但一枚位置都没有」在那边是静默不生效。
		// 与 color_range_lab 那一支同一条口径：半径不生效必须报错，不能让模型以为羽化过边缘了。
		if s.LocalizeRadius != nil {
			has := false
			for _, sm := range s.Samples {
				if sm.At != nil {
					has = true
					break
				}
			}
			if !has {
				return nil, fmt.Errorf("color_range_samples 给了局部化半径 %.3g，但没有一枚带坐标的取样点：局部化按取样点位置衰减，位置缺了就不生效", *s.LocalizeRadius)
			}
		}
		return fx.ColorRangeSamples(px, w, samples, s.Fuzziness, s.LocalizeRadius), nil
	case SelColorRangeLab:
		rangeSpec := fx.LabRange{Lo: s.LabLo, Hi: s.LabHi}
		lab := make([][4]float32, len(px))
		for i, p := range px {
			// fx.SrgbToLab 回 [3]float32（L,a,b）；alpha 不参与色域换算，原样带过去
			// （ColorRangeLab 靠它跳过透明格，「隐藏的彩色」不该被选中，源:selection.rs:640）。
			v := fx.SrgbToLab([3]float32{p[0], p[1], p[2]})
			lab[i] = [4]float32{v[0], v[1], v[2], p[3]}
		}
		// 局部化在这一支只读取样点的**位置**：Lab 盒（LabLo/LabHi）由取色那一步算好递进来，
		// 所以 samples 的 Color 字段对本支不起作用。fx 那边「有半径但没有位置」会被整条忽略
		// （ColorRangeLab 开头 localized.At 为空即置 nil），这里把它报成错误而不是静默照办——
		// 否则模型以为局部化生效了，实际拿到的是整幅的同色选区。
		var localized *fx.LocalizedRange
		if s.LocalizeRadius != nil {
			pts := make([][2]float32, 0, len(s.Samples))
			for _, sm := range s.Samples {
				if sm.At != nil {
					pts = append(pts, *sm.At)
				}
			}
			if len(pts) == 0 {
				return nil, fmt.Errorf("color_range_lab 给了局部化半径 %.3g，但没有一枚带坐标的取样点：这一支的局部化按位置衰减，位置缺了就不生效", *s.LocalizeRadius)
			}
			localized = &fx.LocalizedRange{Radius: *s.LocalizeRadius, At: pts}
		}
		return fx.ColorRangeLab(lab, w, &rangeSpec, s.Fuzziness, s.LabGrid8, localized), nil
	case SelHueRange:
		return fx.HueRange(px, s.HueCenter), nil
	case SelToneRange:
		return fx.ToneRange(px, s.ToneLo, s.ToneHi, s.ToneFalloff), nil
	case SelInvert:
		// 反相读的是「当前选区」而不是像点，所以不在这里算——由 BuildSelection 在合并那一步特判。
		// 走到这里只可能是调用方漏了那一层分派，回错而不是回全 1，免得把「整幅全选」当成反相。
		return nil, fmt.Errorf("invert 由合并那一步就地取反，不走单条掩码这条路")
	default:
		return nil, fmt.Errorf("认不出的选区种类 %q（可用的：%s）", s.Kind, selKindList)
	}
}

// selKindList 可选 kinds 的清单，只出现在报错文案里，与上面那组常量同源列出。
const selKindList = "rect / ellipse / polygon / line_row / line_column / wand / " +
	"color_range / color_range_samples / color_range_lab / hue_range / tone_range / invert"

// statsOf 数一张掩码的外接框、非零格数与覆盖率之和。
//
// 外接框按「>0」判定而不是「>=0.5」：抗锯齿的半格也是选中的一部，
// 只数过半的格会把选区框小一格（fx 的 Border 输出里有大量 0.08/0.17 这种值）。
func statsOf(cov []float32, w, h int) *SelectionStats {
	st := &SelectionStats{FullPixels: w * h}
	minX, minY, maxX, maxY := w, h, -1, -1
	for i, v := range cov {
		if v > 0 {
			st.SelectedPixels++
			st.CoverageSum += float64(v)
			x, y := i%w, i/w
			if x < minX {
				minX = x
			}
			if y < minY {
				minY = y
			}
			if x > maxX {
				maxX = x
			}
			if y > maxY {
				maxY = y
			}
		}
	}
	st.Empty = st.SelectedPixels == 0
	if st.Empty {
		return st
	}
	st.Bounds = [4]int32{int32(minX), int32(minY), int32(maxX + 1), int32(maxY + 1)}
	return st
}

// MaskSurface 把覆盖率画成一张灰度位图（r=g=b=覆盖率，alpha=1）。
//
// 量化走 fx.Surface.ToNRGBA 那一步（夹 0..1、×255、+0.5 截断），
// 与本族 8 位格的唯一出处同一条式子，所以这里不再自己乘一遍 255。
func MaskSurface(cov []float32, w, h int) *fx.Surface {
	s := fx.New(w, h)
	for i, v := range cov {
		p := i * fx.ChanNum
		s.Pix[p] = v
		s.Pix[p+1] = v
		s.Pix[p+2] = v
		s.Pix[p+3] = 1.0
	}
	return s
}

// MaskBitmap 覆盖率 → 8 位灰度位图（工具层落盘的那张掩码 PNG）。
//
// 这一条只是把 MaskSurface 与 ToNRGBA 接起来，让工具层不必 import fx：
// 量化仍是 ToNRGBA 那一步（夹 0..1、×255、+0.5 截断），alpha 恒 255，
// 所以这张图拿去当 placeLayer 的遮码时，红通道就是覆盖率（源:sample_channel(x,y,0)）。
func MaskBitmap(cov []float32, w, h int) *spi.Bitmap {
	return &spi.Bitmap{Image: MaskSurface(cov, w, h).ToNRGBA()}
}

// i32Floor/i32Ceil 浮点框到整数格的两个方向：源里的选框就是「向下取整定左上、
// 向上取整定右下」，写成 int(v) 截断会让右下角少一格。
func i32Floor(v float64) int32 { return int32(math.Floor(v)) }

func i32Ceil(v float64) int32 { return int32(math.Ceil(v)) }

// selCov 当前选区的掩码；nil（还没有选区）回整幅全 0。
func selCov(sel *fx.Selection, n int) []float32 {
	if sel == nil {
		return make([]float32, n)
	}
	return sel.Cov
}

// roundRectToCanvas 浮点框折成整数格并夹进画布，回 [x0,y0,x1,y1)（半开区间）。
func roundRectToCanvas(x, y, wd, ht float64, w, h int) (int32, int32, int32, int32) {
	x0 := i32Floor(x)
	y0 := i32Floor(y)
	x1 := i32Ceil(x + wd)
	y1 := i32Ceil(y + ht)
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > int32(w) {
		x1 = int32(w)
	}
	if y1 > int32(h) {
		y1 = int32(h)
	}
	if x1 < x0 {
		x1 = x0
	}
	if y1 < y0 {
		y1 = y0
	}
	return x0, y0, x1, y1
}
