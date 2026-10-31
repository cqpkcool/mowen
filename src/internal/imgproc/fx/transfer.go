// 颜色传输曲线与 Photoshop 的文字混合 gamma 空间。
//
// 为什么单独成一份文件：sRGB ↔ 线性光这条分段曲线既服务文字层的覆盖率混合
// （TextEncode/TextDecode），也服务后面调色一族（曲线、曝光在线性光里算）。
// 同一条常数抄两遍迟早分叉，所以这里是唯一出处。
//
// 源:crates/color/src/convert.rs:150-158（srgb_to_linear / linear_to_srgb）
//
//	crates/compose/src/psblend.rs:252-292（TEXT_GAMMA / text_encode / text_decode）
package fx

import "math"

// SrgbToLinear 把 sRGB 编码值解成线性光。
//
// 分段点 0.04045 与斜率 12.92 / 幂 2.4 逐字抄自源文件；不要「顺手」换成纯幂 2.2，
// 那会在暗部把每一档都算亮一点，台账里对应的是曲线与曝光两族的结果整体偏移。
func SrgbToLinear(v float32) float32 {
	if v <= 0.04045 {
		return v / 12.92
	}
	return float32(math.Pow(float64((v+0.055)/1.055), 2.4))
}

// LinearToSrgb 把线性光编回 sRGB。SrgbToLinear 的逆。
//
// 注意它不做 0..1 夹取：和源实现一致，越界值原样带着幂跑出去，
// 「夹回 0..1」是 Surface.Clamp / ToNRGBA 那一次明确收尾，不是每个算子各自顺手做。
func LinearToSrgb(v float32) float32 {
	if v <= 0.0031308 {
		return v * 12.92
	}
	return float32(1.055*math.Pow(float64(v), 1.0/2.4) - 0.055)
}

// TextGamma 是 Photoshop「色彩设置 › 高级 › 使用 gamma 混合文字颜色」的出厂值 1.45。
//
// 源:crates/compose/src/psblend.rs:257。1 表示这个设置被关掉（直接混编码值）。
const TextGamma float32 = 1.45

// TextEncode 把一个编码值送进文字混合空间：先解成线性光，再取 1/gamma 次幂。
//
// 为什么要它：字形边缘的抗锯齿像素在 Photoshop 里比「直接混 0..1 值」更亮——
// 69% 覆盖的蓝色文字边缘压在灰 129 上，Photoshop 显示红 57，直接混只给 40
// （源:crates/compose/src/psblend.rs:252-256 的实测注）。
// 入参先按源实现取 max(v,0)：负数进 1/gamma 次幂会得到 NaN，而负值只可能来自
// 上一步 Linear Light 之类的中间态，落到 0 是「没有光」，落到 NaN 会污染整张图。
func TextEncode(v, gamma float32) float32 {
	return float32(math.Pow(float64(SrgbToLinear(atLeastZero(v))), float64(1.0/gamma)))
}

// TextDecode 是 TextEncode 的逆：先取 gamma 次幂回线性光，再编成 sRGB。
func TextDecode(v, gamma float32) float32 {
	return LinearToSrgb(float32(math.Pow(float64(atLeastZero(v)), float64(gamma))))
}

// atLeastZero 替 Rust 的 f32::max(0.0)：负数与 NaN 都收成 0。
//
// 不用 Go 的 builtin max：它对 NaN 是传播而不是取另一侧，语义和 Rust 的 f32::max 相反。
func atLeastZero(v float32) float32 {
	if !(v > 0) {
		return 0
	}
	return v
}
