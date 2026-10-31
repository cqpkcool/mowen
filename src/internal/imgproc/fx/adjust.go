// 调色一族：Photoshop 调整图层在浮点 RGBA 上的算术，本文件是种类、文档色调与派发。
//
// 为什么值全是 float32 而不是 uint8：源里的调整从不跑在打包好的 8 位图上，
// 它们跑在「名义 0..1 的直通 alpha 浮点缓冲」上，整型位深靠每层调色之后把结果
// 打回位深刻度来模拟（见 Surface.Quantize 与 AdjustmentQuantum）。
// 若在这里提前量化成 0..255，曲线在暗部那一段的斜率就会把量化台阶放大成可见的
// 色带，而 Photoshop 的对照真值恰好就长在这一点上。
//
// 数值方言（三处都必须按 Rust 的语义而不是 Go 的默认来）：
//   - f32::max/min 会丢掉 NaN（取另一方）→ maxF32；
//   - f32::clamp 放行 NaN（两次比较都是 false）→ clampF32；
//   - f32 as usize 是饱和转换且 NaN 折 0 → satI32。
//     抄错的后果不是崩溃而是「NaN 悄悄变成 0」或「0 变成 NaN」，逐位真值表才会暴露。
//
// 超越函数（powf/exp/cbrt）走的是「升 float64 算完再降回 float32」，与源的 f32 硬件指令
// 不保证逐位相同，所以这几族的判据是有界绝对差（一档的 1/255 量级），逐位判据只给
// 纯算术那几族。这与 selrange.go 文件头记的口径一致。
//
// 源对照：crates/compose/src/adjust.rs（枚举、派发、Transfer、lut、map_rgb）、
// crates/color/src/convert.rs（sRGB/Rec.601）、crates/compose/src/lib.rs（量化档数）。
package fx

import (
	"math"
	"sort"
)

// LUT_SIZE 是 Levels/Curves 查找表的条目数。
// 源:adjust.rs:641 的 `const LUT_SIZE: usize = 4096`。表点的取样位置恒为 k/(LUT_SIZE-1)，
// 也就是 0 与 1 都精确落在格点上；改成 256 会让曲线在两个 8 位档之间多切出 3 档误差。
const LUT_SIZE = 4096

// DotGainGamma 是灰度文档的默认色调曲线，「Dot Gain 20%」灰档近似成纯幂。
// 源:adjust.rs:35。这个数是在语料上拟合出来的，不是标准值，别换成 1.8 或 2.2。
const DotGainGamma float32 = 1.732

// ExposureRgbGamma 是曝光一族把 RGB 文档解成线性光时用的幂。
// 源:adjust.rs:44（for_exposure 把 Srgb 换成 Gamma(2.2)）。
// 注意它与 SrgbToLinear 的分段曲线不是一回事：实测「偏移 0.1738 把 76 抬到 134 而不是 136」，
// 只有纯幂 2.2 能对上，所以曝光必须走这条而不是 sRGB 分段（源注:psd-tools adjustment_nested_composition_4）。
const ExposureRgbGamma float32 = 2.2

// Transfer 是文档的色调曲线：决定「哪些调色要先把值解成线性光」那几族怎么走。
// 源:adjust.rs:13-64 的 enum Transfer { Srgb, Gamma(f32) }。
type Transfer struct {
	// UseSrgb 为真时分段 sRGB 曲线生效，此时 Gamma 字段无意义。
	UseSrgb bool
	// Gamma 纯幂指数；1.0 表示恒等映射（32 位文档存的已经是线性光）。
	// 取值域：>0（0 与负数只会来自调用方的错，源不做守卫，本端口也不做——
	// powf(v, 0) 恒为 1，那会把整张图刷白，属于「错了就该看得见」的那类）。
	Gamma float32
}

// TransferSrgb 是彩色文档的默认曲线。源:adjust.rs:38 的 Transfer::Srgb。
var TransferSrgb = Transfer{UseSrgb: true}

// TransferGamma 建一条纯幂曲线。g=1.0 是恒等（32 位文档），g=DotGainGamma 是灰度文档。
func TransferGamma(g float32) Transfer { return Transfer{Gamma: g} }

// ForDocument 按颜色模式与位深取默认色调曲线。
//
// 源:adjust.rs:30-39。32 位文档存的是线性光，恒等映射；
// 灰度/双色/位图三类走点增益 gamma，其余（RGB/CMYK/Lab）走 sRGB。
// gray 布尔即「文档只有亮度通道」，是本端口对那三个模式的合并——
// 我们的位图与双色文档解码还没落地，落地时把它们的模式号并进这一条即可，公式不变。
func ForDocument(gray bool, bits int) Transfer {
	if bits == 32 {
		return TransferGamma(1.0)
	}
	if gray {
		return TransferGamma(DotGainGamma)
	}
	return TransferSrgb
}

// ForExposure 取曝光一族实际解线性光用的曲线：彩色文档换成纯幂 2.2，灰度保持点增益。
// 源:adjust.rs:41-47。
func (t Transfer) ForExposure() Transfer {
	if t.UseSrgb {
		return TransferGamma(ExposureRgbGamma)
	}
	return t
}

// Decode 色调编码值 → 线性光。源:adjust.rs:49-56。
// 先 max(0.0)：负值只可能来自上一步的中间态，落 0 是「没有光」，
// 带进分数次幂会得到 NaN 并污染整张图（Go 的 builtin max 会传播 NaN，故用 maxF32+atLeastZero）。
func (t Transfer) Decode(v float32) float32 {
	if t.UseSrgb {
		return SrgbToLinear(atLeastZero(v))
	}
	v = atLeastZero(v)
	if t.Gamma == 1.0 {
		return v
	}
	return powF32(v, t.Gamma)
}

// Encode 线性光 → 色调编码值，Decode 的逆。源:adjust.rs:58-64。
func (t Transfer) Encode(v float32) float32 {
	if t.UseSrgb {
		return LinearToSrgb(atLeastZero(v))
	}
	v = atLeastZero(v)
	if t.Gamma == 1.0 {
		return v
	}
	return powF32(v, 1.0/t.Gamma)
}

// Tone 一次调色所处的文档条件：色调曲线 + 位深。
// 源里这是两个散着的参数（transfer 与 depth: Option<SampleType>），本端口绑成一枚，
// 免得调用方递出「Gamma(1.0) 配 8 位」这种源里不存在的组合。
type Tone struct {
	// Transfer 哪些族要先解线性光按它走（曝光还会再过一次 ForExposure）。
	Transfer Transfer
	// Bits 位深刻度：8、16 或 32。它决定两件事——
	// Levels 是否走「整档楼梯」（levels_q 的量化分支）、以及是否按浮点文档处理（32）。
	Bits int
}

// ToneSrgb8 是彩色 8 位文档的条件，也是本工具族默认的取值。
func ToneSrgb8() Tone { return Tone{Transfer: TransferSrgb, Bits: 8} }

// Quantum 每单位样点的档数：8 位 255、16 位 32768、32 位 0（不量化）。
// 源:adjust.rs 用的 compose/lib.rs:602-614 的 adjustment_quantum。
//
// 16 位是 32768 而不是 65535：源里逐字写着 32768（compose/lib.rs:611），
// Photoshop 的 16 位文档把 0..1 铺在 32768 档上，最高档留作超亮余量。
// 这一条改错了不会有任何报错，只会让 16 位真值整体差一档。
func (t Tone) Quantum() float32 { return AdjustmentQuantum(t.Bits) }

// IsFloat 是否 32 位浮点文档（源里的 SampleType::F32）。
// 走三条只有浮点才成立的分叉：Levels 用 levels_float、曝光保负值、Vibrance 的上界是正无穷。
func (t Tone) IsFloat() bool { return t.Bits == 32 }

// AdjustmentQuantum 位深 → 档数，源:compose/lib.rs:608-614。0 表示不量化。
func AdjustmentQuantum(bits int) float32 {
	switch bits {
	case 8:
		return 255.0
	case 16:
		return 32768.0
	default:
		return 0
	}
}

// AdjustKind 调整的种类。源里是 Adjustment 枚举的判别式，本端口摊平成字段名，
// 因为 Go 没有带载荷的 enum，一份 Adjustment 结构带上全部字段、按 Kind 取用是哪一族。
type AdjustKind int

const (
	// AdjustInvert 反相：1-v，无参数。
	AdjustInvert AdjustKind = iota
	// AdjustThreshold 阈值：按 Rec.601 亮度在 8 位格上比一刀。
	AdjustThreshold
	// AdjustPosterize 色调分离：每通道折成有限档。
	AdjustPosterize
	// AdjustBrightnessContrast 亮度/对比度（旧版直线或现代两条曲线）。
	AdjustBrightnessContrast
	// AdjustLevels 色阶：输入夹断 + 中间调 gamma + 输出重映射。
	AdjustLevels
	// AdjustCurves 曲线：自然三次样条（或铅笔折线）烘进查找表。
	AdjustCurves
	// AdjustHueSaturation 色相/饱和度（含六族色相范围与着色）。
	AdjustHueSaturation
	// AdjustVibrance 自然饱和度：线性光里的 HSV 改动 + 饱和度。
	AdjustVibrance
	// AdjustColorBalance 色彩平衡：阴影/中间调/高光三组滑块。
	AdjustColorBalance
	// AdjustBlackWhite 黑白：六色权重求灰，可带上色调。
	AdjustBlackWhite
	// AdjustExposure 曝光：线性光的 (lin·2^e + 偏移)^(1/gamma)。
	AdjustExposure
	// AdjustGradientMap 渐变映射：按亮度查一条渐变。
	AdjustGradientMap
)

// adjustKindNames 种类 → 工具参数里用的可读数名（顺序与下面的常量一致）。
var adjustKindNames = []string{
	"invert", "threshold", "posterize", "brightness_contrast", "levels", "curves",
	"hue_saturation", "vibrance", "color_balance", "black_white", "exposure", "gradient_map",
}

// adjustKinds 可读数名 → 种类，Name 的反查表。
var adjustKinds = func() map[string]AdjustKind {
	m := make(map[string]AdjustKind, len(adjustKindNames))
	for i, n := range adjustKindNames {
		m[n] = AdjustKind(i)
	}
	return m
}()

// Name 种类的可读名；越界回 "unknown"。
func (k AdjustKind) Name() string {
	if int(k) < 0 || int(k) >= len(adjustKindNames) {
		return "unknown"
	}
	return adjustKindNames[k]
}

// AdjustKindByName 按可读数名取种类。源:工具层的 kind 字符串解析。
func AdjustKindByName(name string) (AdjustKind, bool) {
	k, ok := adjustKinds[name]
	return k, ok
}

// AdjustKindNames 全部种类名，按常量顺序。工具规格用它列取值域。
func AdjustKindNames() []string {
	out := make([]string, len(adjustKindNames))
	copy(out, adjustKindNames)
	return out
}

// Adjustment 一次调色：种类 + 该种类要用的参数。
//
// 源:adjust.rs 的 enum Adjustment 各变体的载荷。所有字段都是「归一化后的 f32」，
// Photoshop 界面上的 0..255 整数、±128 的色彩平衡、gamma 10.000 这类刻度
// 由工具层换算完再进来（那层换算在源的 psd 描述符读取里，属本端口 SKIP 名单）。
// 未被当前 Kind 使用的字段必须留零值——派发只看 Kind，读了别的字段就是接错线。
type Adjustment struct {
	// Kind 决定读下面哪几组字段。
	Kind AdjustKind

	// ThresholdLevel 阈值的分界，0..1（界面上的 0..255 除以 255 进来）。源:doc/adjust.rs:268-270。
	ThresholdLevel float32
	// PosterizeLevels 色调分离的档数，源在算的时候夹到 2..255（adjust.rs:797），这里存原值。
	PosterizeLevels uint32

	// Brightness 亮度，现代 −150..150、旧版 −255..255（旧版按 /255 用）。源:adjust.rs:767-769。
	Brightness float32
	// Contrast 对比度，现代 −50..100、旧版 −100..99（源在算的时候夹）。源:adjust.rs:781-783, 244。
	Contrast float32
	// Legacy 旧版亮度/对比度：绕 128/255 的一条直线，不是现代那两条曲线。
	Legacy bool

	// MasterLevels 色阶的主记录（所有通道之后再过一遍）。
	MasterLevels LevelsChannel
	// ChannelLevels 色阶的 R、G、B 三条记录，先各自过完再过主记录。
	ChannelLevels [3]LevelsChannel

	// MasterCurve 曲线的主记录（先各通道，后主）。
	MasterCurve []CurvePoint
	// ChannelCurves 曲线的 R、G、B 三条记录。
	ChannelCurves [3][]CurvePoint
	// Pencil 铅笔绘制的曲线：PSD 存的是 256 点映射表，按折线而不是样条求值。源:adjust.rs:853-884。
	Pencil bool

	// HueSat 色相/饱和度的全部旋钮。
	HueSat HueSatParams
	// Vibrance 自然饱和度滑块，百分数（派发里 /100）。源:doc/adjust.rs:219-222。
	Vibrance float32
	// Saturation 自然饱和度面板里的第二个滑块「饱和度」，百分数。
	Saturation float32

	// BalanceTones 色彩平衡的三组滑块：[0]=阴影、[1]=中间调、[2]=高光，
	// 每组是（青−红、品−绿、黄−蓝）三个 −100..100。源:doc/adjust.rs:232-237。
	BalanceTones [3][3]float32
	// PreserveLuminosity 色彩平衡/照片滤镜那类「保住亮度」的开关。
	PreserveLuminosity bool

	// BWWeights 黑白的六色权重（红/黄/绿/青/蓝/品红，百分数）。
	// Photoshop 出厂值 40 60 40 60 20 80，源没有 Default 实现，只在文档与测试里出现（adjust.rs:464-465, 1382）。
	BWWeights [6]float32
	// BWTint 黑白的色调色；nil 就落纯灰。源:doc/adjust.rs:238-241 的 Option<[f32;3]>。
	BWTint *[3]float32

	// ExposureStops 曝光补偿，单位是档（EV），乘法是 2^它。源:doc/adjust.rs:214-218。
	ExposureStops float32
	// ExposureOffset 偏移量，约 −0.5..0.5，是线性光上的加法。
	ExposureOffset float32
	// ExposureGamma 伽马，>0；派发里再夹一个下限 0.01。
	ExposureGamma float32

	// GradStops 渐变映射的色标，按位置升序传入（源不排序，见 gradientMap 的注）。
	GradStops []GradientMapStop
	// GradReverse 反转映射：用 1−亮度。
	GradReverse bool
	// GradDither 抖动：加 4×4 Bayer 有序噪声再夹回 0..1。
	GradDither bool
	// GradOrigin 缓冲左上角在文档里的坐标，抖动矩阵按它取相位。
	// 源:adjust.rs:200-201 用 buf.rect.x0/y0 而不是缓冲内坐标——
	// 同一张图贴在文档不同位置，网点相位不同。整幅图进来就是 (0,0)。
	GradOrigin [2]int32
}

// GradientMapStop 渐变映射的一枚色标：位置 0..1（亮度）与该位置的 RGB。
// 源:Adjustment::GradientMap 的 Vec<(f32, [f32;3])>（adjust.rs:200）。
type GradientMapStop struct {
	Pos float32
	RGB [3]float32
}

// Adjust 就地给一张表面做一次调色。
//
// 源:adjust.rs:80-248 的 apply_depth（本端口只支持 RGB 色调空间，
// CMYK/Lab 的两条分支在 SKIP 名单里：前者要 ICC 管理的 rgb↔cmyk 往返，后者是 Lab 文档专属）。
// alpha 通道一律不动：源里 map_rgb 只写回前三通道，且 alpha<=0 的像点整个跳过
// （adjust.rs:643-653——透明像点连公式都不进，这决定了「调色不会把全透明像素变成半透明」）。
func Adjust(s *Surface, adj *Adjustment, tone Tone) {
	switch adj.Kind {
	case AdjustInvert:
		mapRGB(s, func(c [3]float32) [3]float32 {
			return [3]float32{1.0 - c[0], 1.0 - c[1], 1.0 - c[2]}
		})
	case AdjustThreshold:
		threshold(s, adj.ThresholdLevel)
	case AdjustPosterize:
		mapRGB(s, func(c [3]float32) [3]float32 {
			return [3]float32{Posterize(c[0], adj.PosterizeLevels), Posterize(c[1], adj.PosterizeLevels), Posterize(c[2], adj.PosterizeLevels)}
		})
	case AdjustBrightnessContrast:
		curve := brightnessContrastCurve(adj)
		mapRGB(s, func(c [3]float32) [3]float32 { return [3]float32{curve(c[0]), curve(c[1]), curve(c[2])} })
	case AdjustLevels, AdjustCurves:
		adjustTone(s, adj, tone)
	case AdjustHueSaturation:
		hueSaturationOp(s, &adj.HueSat)
	case AdjustVibrance:
		v, sat := adj.Vibrance/100.0, adj.Saturation/100.0
		hi := float32(1.0)
		if tone.IsFloat() {
			hi = float32(math.Inf(1))
		}
		tr := tone.Transfer
		mapRGB(s, func(c [3]float32) [3]float32 { return vibrancePx(c, v, sat, tr, hi) })
	case AdjustColorBalance:
		tones := adj.BalanceTones
		preserve := adj.PreserveLuminosity
		mapRGB(s, func(c [3]float32) [3]float32 {
			var out [3]float32
			for ch := 0; ch < 3; ch++ {
				out[ch] = colorBalanceChannel(tones, preserve, ch, c[ch])
			}
			return out
		})
	case AdjustBlackWhite:
		weights := adj.BWWeights
		tint := adj.BWTint
		mapRGB(s, func(c [3]float32) [3]float32 {
			g := blackWhiteGray(c, &weights)
			if tint == nil {
				return [3]float32{g, g, g}
			}
			// 源:adjust.rs:191-196——色调按 Color 混合模式的算法上灰：
			// 把色调色的亮度搬到灰的亮度（SetLum + ClipColor），再逐通道夹 0..1。
			t := SetLum(*tint, g)
			return [3]float32{clampF32(t[0], 0, 1), clampF32(t[1], 0, 1), clampF32(t[2], 0, 1)}
		})
	case AdjustExposure:
		exposure(s, adj.ExposureStops, adj.ExposureOffset, adj.ExposureGamma, tone)
	case AdjustGradientMap:
		gradientMapOp(s, adj)
	}
}

// brightnessContrastCurve 出亮度/对比度的一通道曲线。
// 现代版先亮度后对比度（源 adjust.rs:112 的嵌套顺序），再夹一次 0..1。
func brightnessContrastCurve(adj *Adjustment) func(float32) float32 {
	b, c, legacy := adj.Brightness, adj.Contrast, adj.Legacy
	if legacy {
		return legacyBrightnessContrast(b, c)
	}
	return func(v float32) float32 {
		return clampF32(modernContrast(modernBrightness(v, b), c), 0, 1)
	}
}

// mapRGB 逐像点改三个原色通道，alpha 不动。
//
// 源:adjust.rs:643-653。alpha<=0 的像点整个跳过（NaN 的 alpha 比较为 false，
// 于是会照常处理——这与源一致，别「顺手」加 IsNaN 守卫，那会把 NaN 像点变成保留原色）。
func mapRGB(s *Surface, f func([3]float32) [3]float32) {
	for i := 0; i+ChanNum <= len(s.Pix); i += ChanNum {
		if s.Pix[i+3] <= 0.0 {
			continue
		}
		c := f([3]float32{s.Pix[i], s.Pix[i+1], s.Pix[i+2]})
		s.Pix[i], s.Pix[i+1], s.Pix[i+2] = c[0], c[1], c[2]
	}
}

// lut 在查找表上线性插值。
//
// 源:adjust.rs:655-662。入参先夹 0..1，所以表外没有外推：小于 0 一律拿表首、
// 大于 1 一律拿表末。这一步不量化，浮点表原样插。
// 下标用 satI32（NaN 折 0、越界饱和）对应 Rust 的 `x.floor() as usize`。
func lut(table []float32, v float32) float32 {
	n := len(table) - 1
	x := clampF32(v, 0, 1) * float32(n)
	i := int(floorToI32(float64(x)))
	if i < 0 {
		i = 0
	}
	j := i + 1
	if j > n {
		j = n
	}
	f := x - float32(i)
	return table[i]*(1.0-f) + table[j]*f
}

// RgbToGray 是 Photoshop「灰度」转换默认的 Rec.601 亮度。
//
// 源:convert.rs:211-214。系数 0.299/0.587/0.114，与混合模式那族的 Lum（0.3/0.59/0.11）
// 是两组不同的数，别合并：阈值与渐变映射走这一组，Color/Luminosity 模式走那一组。
// 入参是编码值（不解线性光）。
func RgbToGray(rgb [3]float32) float32 {
	return 0.299*rgb[0] + 0.587*rgb[1] + 0.114*rgb[2]
}

// Bayer4 4×4 有序抖动矩阵在文档像点 (x,y) 上的偏移，取值 −0.5..0.5。
//
// 源:adjust.rs:488-492。用法是 `+ Bayer4(x,y)/255.0` 再夹 0..1，
// 即偏移不超过一档的三分之一，所以它只改「压到 8 位时落在哪一档」，不改可见亮度。
// (x,y) 是文档坐标；矩阵下标用 y&3 与 x&3，负数也落在 0..3（两侧都是补码按位与，Go 与 Rust 同）。
//
// 注意这与形状族用的 ditherNoise 不是一条式子：那一枚是位置哈希出的伪随机噪声，
// 这一枚是 Photoshop 的网点相位，两者不可互换。
func Bayer4(x, y int32) float32 {
	m := [16]float32{0, 8, 2, 10, 12, 4, 14, 6, 3, 11, 1, 9, 15, 7, 13, 5}
	return (m[(y&3)*4+(x&3)]+0.5)/16.0 - 0.5
}

// powF32 / expF32 / signumF32 是调色一族用到的三个 f32 数学调用。
//
// powF32 走 float64 的 pow 再降回：源的 f32 硬件 powf 与它不保证逐位相同，
// 所以这几族的真值判据是绝对差上限（见文件头）。
// signumF32 逐字照 Rust 的 f32::signum：正数与 +0 得 1、负数与 −0 得 −1、NaN 得 NaN，
// 32 位文档的曝光与色阶要在负半轴镜像曲线，靠的就是它保住符号。

// powF32 幂。源:f32::powf。
func powF32(a, b float32) float32 { return float32(math.Pow(float64(a), float64(b))) }

// expF32 自然指数。源:f32::exp（Vibrance 的提亮拟合里那一枚）。
func expF32(a float32) float32 { return float32(math.Exp(float64(a))) }

// signumF32 取符号。源:f32::signum，含 ±0 与 NaN 的分岔。
func signumF32(v float32) float32 {
	if math.IsNaN(float64(v)) {
		return v
	}
	if v > 0 {
		return 1
	}
	if v < 0 {
		return -1
	}
	if math.Signbit(float64(v)) {
		return -1
	}
	return 1
}

// sortKnotsAsc 把曲线节点按输入升序稳定排序，逐位照 Rust 的两处写法：
// curve_lut 用 partial_cmp(...).unwrap_or(Equal)（NaN 视为相等，稳定排序即原序），
// curve_map_lut 用 total_cmp（先把非有限的滤掉了，此处输入必为有限）。
// 本函数取前者的语义，够用且只有一处。
func sortKnotsAsc(pts [][2]float32) {
	sort.SliceStable(pts, func(a, b int) bool {
		x, y := pts[a][0], pts[b][0]
		if x < y {
			return true
		}
		if y < x {
			return false
		}
		return false
	})
}
