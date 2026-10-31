// 调色门面：把 fx 的调色一族接成「一张位图 + 一串调色 → 一张位图」的一次调用，
// 供工具层与画布节点直接使。它与绘图门面（draw.go）同一条分层口径：
// 工具层不 import fx，所以 kinds 与参数在这一层从「可读名 + 归一化数值」翻成 fx 的结构，
// 一条公式都不在这里重写——曲线、梯形权重、保亮度那三段的指数全住在 fx。
//
// 这一层只加四类东西：
//   - 文档条件（色调曲线 + 深刻度）的推导：从解码位图的具体类型判灰度、从 Bits 定档数；
//   - 每条调色之后的那次量化：Photoshop 把每个调整图层的结果落回文档刻度，
//     出处是 fx.Surface.Quantize（写法逐字照源），档位由 Tone.Quantum 给；
//   - 选区约束：按覆盖率把「改前」与「改后」混合（等于一张带遮罩的调整图层）；
//   - 取值域的报告：认不出的 kind、渐变映射缺色标，都回错误而不是静默画成别的。
//
// 三条口径写死在这里：
//   - 进出的数值都是 0..1 的直通浮点：界面刻度（0..255 的色阶、±100 的百分比、±180 的色相）
//     只住在工具层，换算一次；本层再除一遍就是两处货币；
//   - alpha 恒不动：源里 map_rgb 只写前三通道，混合也只混前三通道；
//   - 输出恒是 8 位（fx.Surface.ToNRGBA 那一条量化），所以「输入是几位」这条降级
//     由调用方按 Meta.BitDepth 报，本层拿不到来源位深这个事实。
package imgproc

import (
	"fmt"
	"image"
	"sort"
	"strings"

	"github.com/mowen/mowen-go/src/internal/imgproc/fx"
	"github.com/mowen/mowen-go/src/internal/imgproc/spi"
)

// AdjustKindNames 可选调色种类的可读名。
//
// 唯一出处：工具描述、参数校验与报错文案都从这一条取，不在那几处手抄清单——
// 抄一次就多一次「描述里有、fx 里认不出」的机会。清单本身住在 fx.adjustKindNames。
func AdjustKindNames() []string { return fx.AdjustKindNames() }

// DefaultLevelsSpec 一条没动过的色阶记录（0→0、1→1、gamma 1）。
//
// 工具层必须用它来填「这一条色阶没给全」的那几栏：fx.LevelsChannel 的零值是
// InWhite=0，跨度会塌到 1e-6 的下限、除完得无穷，配上非 1 的 gamma 就是 Inf·0=NaN，
// 一张好图被刷成黑。零值不等于出厂值，所以出厂值必须由这里给，不许工具层自己写死。
func DefaultLevelsSpec() LevelsSpec {
	c := fx.DefaultLevelsChannel()
	return LevelsSpec{InBlack: c.InBlack, InWhite: c.InWhite, Gamma: c.Gamma, OutBlack: c.OutBlack, OutWhite: c.OutWhite}
}

// DefaultHueRangesSpec 色相/饱和度六族颜色的出厂范围（中心 60i，全开 ±15°，淡出 ±45°）。
//
// 与上面同一条理由：HueRangeSpec 的零值是四枚范围滑块全 0，那是一条退化的梯形
// （b==a 且 d==c，源里这两支都回满权重 1.0），于是「只改了红色族」会变成六族全动。
func DefaultHueRangesSpec() [6]HueRangeSpec {
	in := fx.DefaultHueRanges()
	var out [6]HueRangeSpec
	for i, r := range in {
		out[i] = HueRangeSpec{Bounds: r.Bounds}
	}
	return out
}

// DefaultBWWeightsSpec 黑白那六枚滑块的出厂权重（红 40/黄 60/绿 40/青 60/蓝 20/品红 80）。
//
// 源里没有 Default 实现，这组数是从 fx 的文档注与两处测试抄来的出厂值（见 fx.DefaultBlackWhiteWeights），
// 所以工具层「没给权重」时必须填它，不能填零——填零会把所有颜色压成 min 通道那档灰。
func DefaultBWWeightsSpec() [6]float32 { return fx.DefaultBlackWhiteWeights() }

// LevelsSpec 一条色阶记录，五个值都是 0..1 的分数。源:fx.LevelsChannel。
type LevelsSpec struct {
	// InBlack 输入黑场：低于它的样点被夹成 0。
	InBlack float32
	// InWhite 输入白场：高于它的样点被夹成 1。
	InWhite float32
	// Gamma 中间调伽马（就是界面上那格 0.01..9.99，不再除任何刻度）；>1 提亮暗部。
	Gamma float32
	// OutBlack 输出黑场：结果重映射的下端。
	OutBlack float32
	// OutWhite 输出白场：结果重映射的上端。
	OutWhite float32
}

// CurvePointSpec 曲线的一枚锚点：输入与输出都是 0..1。源:fx.CurvePoint。
type CurvePointSpec struct {
	Input, Output float32
}

// HueRangeSpec 色相/饱和度面板里六族颜色之一的编辑量与范围。源:fx.HueSatRange。
type HueRangeSpec struct {
	// Hue 色相偏移（度，−180..180）。
	Hue float32
	// Saturation 饱和度变化（百分数，派发里 /100）。
	Saturation float32
	// Lightness 亮度变化（百分数）。
	Lightness float32
	// Bounds 四枚范围滑块（角度）：开始淡入、全开开始、全开结束、结束淡出，可以跨过 0/360。
	Bounds [4]float32
}

// HueSatSpec 色相/饱和度面板的全部旋钮。源:fx.HueSatParams。
type HueSatSpec struct {
	// Hue 主色相偏移（度）。
	Hue float32
	// Saturation 主饱和度（百分数）。
	Saturation float32
	// Lightness 主亮度（百分数）。
	Lightness float32
	// Colorize 着色：色相与饱和度变成「设定」而不是「偏移」，只有亮度仍是叠加；
	// 源在这一支连六族范围表都不读。
	Colorize bool
	// Ranges 六族颜色的编辑量；没给的族必须填 DefaultHueRangesSpec 的那一档。
	Ranges [6]HueRangeSpec
}

// GradientStopSpec 渐变映射的一枚色标：位置（按亮度，0..1）与该位置的 RGB（0..1）。
// 源:fx.GradientMapStop。
type GradientStopSpec struct {
	Pos float32
	RGB [3]float32
}

// AdjustSpec 一次调色：种类 + 该种类要用的旋钮，数值都已归一化。
//
// Kind 决定读哪几组字段，多余的字段不参与运算（工具层会把它们逐条点名）。
// 每条字段都在 fx.Adjustment 有同名对应，本层只做搬运与排序，不做任何二次换算——
// 唯一的例外是 GradStops 的排序（源按传入顺序解释色标，本端口把「必须先排序」这条前置
// 条件放在离 fx 最近的一处，见 toFx）。
type AdjustSpec struct {
	// Kind 调色种类的可读名，取值见 AdjustKindNames。
	Kind string

	// ThresholdLevel 阈值的分界（0..1）。只有 threshold 读。
	ThresholdLevel float32
	// PosterizeLevels 色调分离的档数；算的时候 fx 会夹到 2..255。只有 posterize 读。
	PosterizeLevels uint32

	// Brightness/Contrast 亮度与对比度。现代刻度 −150..150 与 −50..100，
	// Legacy 为真时是旧版那把直线的 −255..255 与 −100..99。只有 brightness_contrast 读。
	Brightness float32
	Contrast   float32
	// Legacy 旧版亮度/对比度：绕 128/255 的一条直线，不是现代那两条曲线。
	Legacy bool

	// MasterLevels 色阶的主记录（三条通道各自过完再走它）。只有 levels 读。
	MasterLevels LevelsSpec
	// ChannelLevels 色阶的 R、G、B 三条记录，顺序就是 R、G、B。
	ChannelLevels [3]LevelsSpec

	// MasterCurve 曲线的主记录节点。只有 curves 读。
	MasterCurve []CurvePointSpec
	// ChannelCurves 曲线的 R、G、B 三条节点表。
	ChannelCurves [3][]CurvePointSpec
	// Pencil 铅笔绘制的曲线：按折线而不是样条求值。
	Pencil bool

	// HueSat 色相/饱和度的全部旋钮。只有 hue_saturation 读。
	HueSat HueSatSpec

	// Vibrance/Saturation 自然饱和度面板的两枚滑块（百分数）。只有 vibrance 读。
	Vibrance   float32
	Saturation float32

	// BalanceTones 色彩平衡的三组滑块：[0]=阴影、[1]=中间调、[2]=高光，
	// 每组是（青−红、品−绿、黄−蓝）三枚 −100..100。只有 color_balance 读。
	BalanceTones [3][3]float32
	// PreserveLuminosity 色彩平衡的「保持亮度」。
	PreserveLuminosity bool

	// BWWeights 黑白的六色权重（红/黄/绿/青/蓝/品红，百分数）。只有 black_white 读。
	// 没给时必须填 DefaultBWWeightsSpec，零值不是出厂值。
	BWWeights [6]float32
	// BWTint 黑白的色调色（0..1 的 RGB）；nil 就落纯灰。
	BWTint *[3]float32

	// ExposureStops 曝光补偿（档 EV）。只有 exposure 读。
	ExposureStops float32
	// ExposureOffset 偏移，线性光上的加法（界面 −0.5..0.5）。
	ExposureOffset float32
	// ExposureGamma 伽马（>0，fx 再夹下限 0.01）。
	ExposureGamma float32

	// GradStops 渐变映射的色标；可以乱序传入，本层按位置排好再交给 fx。只有 gradient_map 读。
	GradStops []GradientStopSpec
	// GradReverse 反转映射：用 1−亮度去查渐变。
	GradReverse bool
	// GradDither 抖动：加 4×4 Bayer 有序噪声打断 8 位带状分层。
	GradDither bool
}

// toFx 把本层的规格翻成 fx.Adjustment。
//
// 两条搬运不是逐字段照抄，都在这里有自己的理由：
//   - GradStops 先按 Pos 升序排：源不排序，乱序会让中段被跳过（fx.gradientMapOp 的注），
//     所以「排好序」是进 fx 之前的前置条件，住在这一层才守得住；
//   - 排序用稳定排序：同位置的色标谁在前是调用方写下的顺序，不能被打乱。
func (a *AdjustSpec) toFx() (fx.Adjustment, error) {
	kind, ok := fx.AdjustKindByName(a.Kind)
	if !ok {
		return fx.Adjustment{}, unknownKindError(a.Kind)
	}
	adj := fx.Adjustment{
		Kind:               kind,
		ThresholdLevel:     a.ThresholdLevel,
		PosterizeLevels:    a.PosterizeLevels,
		Brightness:         a.Brightness,
		Contrast:           a.Contrast,
		Legacy:             a.Legacy,
		Pencil:             a.Pencil,
		Vibrance:           a.Vibrance,
		Saturation:         a.Saturation,
		BalanceTones:       a.BalanceTones,
		PreserveLuminosity: a.PreserveLuminosity,
		BWWeights:          a.BWWeights,
		BWTint:             a.BWTint,
		ExposureStops:      a.ExposureStops,
		ExposureOffset:     a.ExposureOffset,
		ExposureGamma:      a.ExposureGamma,
		GradReverse:        a.GradReverse,
		GradDither:         a.GradDither,
	}
	adj.MasterLevels = a.MasterLevels.toFx()
	for i := 0; i < 3; i++ {
		adj.ChannelLevels[i] = a.ChannelLevels[i].toFx()
		adj.ChannelCurves[i] = curvePointsFx(a.ChannelCurves[i])
	}
	adj.MasterCurve = curvePointsFx(a.MasterCurve)
	adj.HueSat = a.HueSat.toFx()
	if kind == fx.AdjustGradientMap {
		if len(a.GradStops) == 0 {
			// 空色标在 fx 里不是报错而是「按亮度铺灰」（gradient 的那一支 len==0），
			// 画面上看着像调色没生效——所以这里拦住：给了渐变映射就该有颜色可查。
			return fx.Adjustment{}, fmt.Errorf("渐变映射没给色标：色标至少 1 枚，位置与颜色都要给")
		}
		stops := make([]fx.GradientMapStop, len(a.GradStops))
		for i, s := range a.GradStops {
			stops[i] = fx.GradientMapStop{Pos: s.Pos, RGB: s.RGB}
		}
		sort.SliceStable(stops, func(i, j int) bool { return stops[i].Pos < stops[j].Pos })
		adj.GradStops = stops
	}
	return adj, nil
}

// toFx 一条色阶记录的逐字段搬运。
func (l LevelsSpec) toFx() fx.LevelsChannel {
	return fx.LevelsChannel{InBlack: l.InBlack, InWhite: l.InWhite, Gamma: l.Gamma, OutBlack: l.OutBlack, OutWhite: l.OutWhite}
}

// toFx 色相/饱和度旋钮的搬运，含六族范围表。
func (h HueSatSpec) toFx() fx.HueSatParams {
	out := fx.HueSatParams{Hue: h.Hue, Saturation: h.Saturation, Lightness: h.Lightness, Colorize: h.Colorize}
	for i, r := range h.Ranges {
		out.Ranges[i] = fx.HueSatRange{Hue: r.Hue, Saturation: r.Saturation, Lightness: r.Lightness, Bounds: r.Bounds}
	}
	return out
}

// curvePointsFx 节点表 → fx 的节点表；nil 与空表都原样交出去（fx 按「不足两点＝恒等」处理）。
func curvePointsFx(pts []CurvePointSpec) []fx.CurvePoint {
	if len(pts) == 0 {
		return nil
	}
	out := make([]fx.CurvePoint, len(pts))
	for i, p := range pts {
		out[i] = fx.CurvePoint{Input: p.Input, Output: p.Output}
	}
	return out
}

// AdjustRequest 一次调色的全部输入。
type AdjustRequest struct {
	// Src 要调的那张位图（工具层解码后的那张）；本层不碰盘，也不支持新建画布——
	// 调色没有「凭空调出一张图」这条路，空白图上全是透明像点，fx 的 map_rgb 会整个跳过它们。
	Src image.Image

	// Ops 调色指令，按数组顺序落地（后一条在前一条的结果上继续改）。
	Ops []AdjustSpec

	// Selections 一组选区，按顺序合并；每条的 Mode 空＝replace。
	// 与绘图门面同一条口径：掩码只按**进入时的那张图**取样一次（魔棒与色彩范围读的是原图像点），
	// 不随调色推进而变——Photoshop 的选区就是按下那一刻定下的。
	Selections []SelSpec
	// Modify 形变半径，施加在合并之后的整块选区上。
	Modify ModifySpec

	// Bits 文档深刻度：8、16 或 32。<=0 按 8 办。它决定三件事：
	//   - 每条调色之后量化的档数（fx.Tone.Quantum：255 / 32768 / 不量化）；
	//   - 色阶走「整档楼梯」还是浮点那条分支（levelsQ 与 levelsFloat）；
	//   - 32 位时曝光是线性光直通、自然饱和度的上界是正无穷。
	// 工具层负责把它拦成这三档，本层只保证不 panic。
	Bits int

	// Gray 文档是否只有亮度通道（灰度/双色/位图三类在源里共用点增益曲线）。
	// nil 表示「由本层按 Src 的具体类型判」，见 isGrayImage。
	Gray *bool
}

// AdjustReceipt 这次调色的账面。
type AdjustReceipt struct {
	Width, Height int
	// Applied 落地的调色条数。与绘图不同，这里不存在「参数对但没画上」的分支：
	// 调色是逐格函数，只要种类认得出就必然作用到非透明像点上，
	// 所以任何一条没落地都是错误、整次调用回 error，账面只会在成功时出现。
	Applied int
	// Bits 生效的深刻度（已经折过默认值）。
	Bits int
	// Gray 生效的灰度判定：为真时色调曲线走点增益 1.732，为假走 sRGB。
	// 说出来是必要的——JPEG 的灰度图解出来是 YCbCr，本层判不出，
	// 那一条路会走到彩色曲线，影响只落在曝光与自然饱和度两族。
	Gray bool
	// SelectedPixels 受影响的格数（覆盖率>0）；没给选区时是画布总格数。
	SelectedPixels int
	// Bounds 选区外接框 [x0,y0,x1,y1]；无选区时是整幅。
	Bounds [4]int32
}

// Adjust 按 req 在一张位图上跑完整串调色，回一张 8 位位图。
//
// 每一步都在源头对得上：fx.Adjust 是本族唯一的算子入口，量化只有 Surface.Quantize 一处，
// 选区只有 BuildSelection 一处。这里不重算任何一个数。
func Adjust(req AdjustRequest) (*spi.Bitmap, *AdjustReceipt, []string, error) {
	var warnings []string
	if req.Src == nil {
		return nil, nil, nil, fmt.Errorf("调色需要一张已有的图：给出 input_path（本条工具不新建画布）")
	}
	if len(req.Ops) == 0 {
		return nil, nil, nil, fmt.Errorf("ops 不能为空：至少要给一条调色（kind 取 %s）", strings.Join(AdjustKindNames(), " / "))
	}

	r := req.Src.Bounds()
	w, h := r.Dx(), r.Dy()
	bits := req.Bits
	if bits <= 0 {
		// 没填＝按 8：本族输出的真实刻度就是 8 位（收尾走 ToNRGBA），
		// 所以「省略」不是一条口径变更，不该占一条告警——工具层已经把显式的 bits 拦成三档了。
		bits = 8
	} else if bits != 8 && bits != 16 && bits != 32 {
		// 越界的正数才告警并折成 8：深刻度只是「量化落在哪一档」，
		// 按 8 档办与按 12 档办的差别只有楼梯密度，但那是调用方以为生效而实际没生效的一档。
		warnings = append(warnings, fmt.Sprintf("bits 给了 %d，不是 8/16/32 之一，按 8 位档处理", bits))
		bits = 8
	}
	gray := req.Gray != nil && *req.Gray
	if req.Gray == nil {
		gray = isGrayImage(req.Src)
	}
	tone := fx.Tone{Transfer: fx.ForDocument(gray, bits), Bits: bits}

	canvas := fx.FromImage(req.Src)
	var cov []float32
	rec := &AdjustReceipt{Width: w, Height: h, Bits: bits, Gray: gray}
	if len(req.Selections) > 0 || req.Modify != (ModifySpec{}) {
		// 选区取的是**进入时**的那张像点，与绘图门面同一条口径（画/调多少条都不重取样）。
		sel, stats, selWarns, err := BuildSelection(surfacePixels(canvas, w, h), w, h, req.Selections, req.Modify)
		if err != nil {
			return nil, nil, warnings, err
		}
		warnings = append(warnings, selWarns...)
		rec.SelectedPixels, rec.Bounds = stats.SelectedPixels, stats.Bounds
		if stats.Empty {
			warnings = append(warnings, "选区形变/合并之后是空的：这一批调色不会在图上留下任何改动")
			// 全 0 掩码往下走就是「每条都乘 0」，结果与不改一致；不提前返回是为了让
			// 账面（Applied）仍然如实报出「这几条确实执行了」。
		}
		cov = selCov(sel, w*h)
	} else {
		rec.SelectedPixels, rec.Bounds = w*h, [4]int32{0, 0, int32(w), int32(h)}
	}

	for i := range req.Ops {
		adj, err := req.Ops[i].toFx()
		if err != nil {
			return nil, nil, warnings, fmt.Errorf("第 %d 条调色：%w", i+1, err)
		}
		var before *fx.Surface
		if cov != nil {
			before = canvas.Clone()
		}
		fx.Adjust(canvas, &adj, tone)
		if cov != nil {
			mixByCoverage(canvas, before, cov)
		}
		// 每条之后落回文档刻度：源里每个调整图层的结果都要打回位深刻度
		// （fx.Surface.Quantize 的注：compose/lib.rs:616-622 对四个通道都循环）。
		// 32 位时 Quantum() 是 0，Quantize 直接原样返回。
		canvas.Quantize(tone.Quantum())
		rec.Applied++
	}
	out := canvas.ToNRGBA()
	return &spi.Bitmap{Image: out}, rec, warnings, nil
}

// unknownKindError 认不出的种类那一句报错，文案里带着权威清单（同一出处：AdjustKindNames）。
func unknownKindError(kind string) error {
	return fmt.Errorf("认不出的种类 %q（可用：%s）", kind, strings.Join(AdjustKindNames(), " / "))
}

// isGrayImage 解码位图是否只有亮度通道。
//
// 只认真认出来的那两种：*image.Gray 与 *image.Gray16（PNG/BMP/TIFF 的灰度图）。
// JPEG 的灰度图解出来是 *image.YCbCr，从类型上判不出来，这里不猜——
// 判不出的后果只是色调曲线走 sRGB 而不是点增益 1.732，且由回执的 gray 字段如实报出。
func isGrayImage(img image.Image) bool {
	switch img.(type) {
	case *image.Gray, *image.Gray16:
		return true
	default:
		return false
	}
}

// mixByCoverage 按覆盖率把改前与改后混合：out = before×(1−c) + after×c，只动三个原色通道。
//
// 覆盖率 1 的格子逐位等于改后（y×1 + x×0 是精确的），0 的格子逐位等于改前，
// 所以「全选区」与「不给选区」两条路的结果必须完全一致——那是本门面的一条判据。
// alpha 不参与混合：调色不该改变不透明度，源里的 map_rgb 也只写前三通道。
//
// cov 的长度恒等于画布格数：BuildSelection 出的掩码面积就是整幅（它的注），
// 而只有走了选区那一条路才会调到这里。
func mixByCoverage(after, before *fx.Surface, cov []float32) {
	for i, c := range cov {
		if c >= 1.0 {
			continue
		}
		p := i * fx.ChanNum
		if c <= 0.0 {
			after.Pix[p], after.Pix[p+1], after.Pix[p+2] = before.Pix[p], before.Pix[p+1], before.Pix[p+2]
			continue
		}
		for ch := 0; ch < 3; ch++ {
			after.Pix[p+ch] = before.Pix[p+ch] + (after.Pix[p+ch]-before.Pix[p+ch])*c
		}
	}
}
