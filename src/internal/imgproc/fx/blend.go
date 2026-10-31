// 通用参考算术：逐通道混合函数 B(Cb, Cs) 与 W3C 的非分离模式助手。
//
// 这一层是「参照实现」，不是最终落地的那一层：Photoshop 在四个模式上有实测不同的边界
// （Color Burn / Color Dodge / Vivid Light / Hard Mix，见 compose.go 的 BlendRGB 派发）。
// 两份都留着而不是只留精确版，是因为源项目也留了两份——扁平图的调色链走参照版就够，
// PSD 图层合成必须走精确版；把两件事塞进一个函数，改边界条件时就会误伤另一条路。
//
// 移植边界（照抄的取舍，不是漏抄）：
//   - 没有 HDR 分支。源里 channel() 的 hi 参数只为 32 位文档放宽 Linear Dodge / Divide 的
//     上限（blend.rs:184-190, 429-433），本端口只做 8/16 位文档，hi 恒为 1。
//   - 没有 Paint.NET 的六个模式（Reflect / Glow / Negation / Xor / PN Burn / PN Dodge）：
//     它们在 PSD 里没有对应键（blend.rs:163-165 全部回落到 "norm"），读侧读不到，
//     所以 fx.Mode 表里就没有这几个枚举值（源:crates/color/src/blend.rs:41-46）。
//
// 源:crates/color/src/blend.rs:178-462（末尾那份 blendComposite 对应 :435-462）
package fx

import (
	"math"
	"sort"
)

// BlendChannel 逐通道混合 B(Cb, Cs)，只管可分离模式。
//
// 非分离的六个（Darker/Lighter Color、Hue/Saturation/Color/Luminosity）在这里回 Cs，
// 和源实现一样（blend.rs:266）——它们要整像素才能算，走 BlendRGB。
// ModeUnknown 也回 Cs：读侧遇到不认识的 PSD 私有键时必须已经发过告警
// （源:internal/imgproc/fx/mode.go 里 ModeUnknown 的注释），算术层不该再猜一次。
//
// 源:crates/color/src/blend.rs:194-268
func BlendChannel(m Mode, cb, cs float32) float32 {
	switch m {
	case ModeNormal, ModeDissolve, ModePassThrough, ModeUnknown:
		return cs
	case ModeDarken:
		return min(cb, cs)
	case ModeMultiply:
		return cb * cs
	case ModeColorBurn:
		return genericColorBurn(cb, cs)
	case ModeLinearBurn:
		return max(cb+cs-1.0, 0.0)
	case ModeLighten:
		return max(cb, cs)
	case ModeScreen:
		return cb + cs - cb*cs
	case ModeColorDodge:
		return genericColorDodge(cb, cs)
	case ModeLinearDodge:
		return min(cb+cs, 1.0)
	case ModeOverlay:
		// 注意实参是反的：Overlay 是「以 Cs 为源层的 Hard Light」。
		return hardLight(cs, cb)
	case ModeSoftLight:
		return softLightPS(cb, cs)
	case ModeHardLight:
		return hardLight(cb, cs)
	case ModeVividLight:
		// 参照版把源的极值放在最外层，中间的Burn/Dodge 用不带 Edge 容差的版本
		// （blend.rs:208-216 派发 + 295-314 的式子）。PSD 侧走 compose.go 的 psVividLight。
		if cs <= 0.0 {
			return 0.0
		}
		if cs >= 1.0 {
			return 1.0
		}
		if cs <= 0.5 {
			return genericColorBurn(cb, 2.0*cs)
		}
		return genericColorDodge(cb, 2.0*(cs-0.5))
	case ModeLinearLight:
		return clamp01(cb + 2.0*cs - 1.0)
	case ModePinLight:
		if cs <= 0.5 {
			return min(cb, 2.0*cs)
		}
		return max(cb, 2.0*cs-1.0)
	case ModeHardMix:
		if vividLightGuarded(cb, cs) >= 0.5-1e-6 {
			return 1.0
		}
		return 0.0
	case ModeDifference:
		return abs32(cb - cs)
	case ModeExclusion:
		return cb + cs - 2.0*cb*cs
	case ModeSubtract:
		return max(cb-cs, 0.0)
	case ModeDivide:
		if cs <= 0.0 {
			if cb <= 0.0 {
				return 0.0
			}
			return 1.0
		}
		return min(cb/cs, 1.0)
	default:
		return cs
	}
}

// genericColorBurn 参照版 Color Burn：只有 Cb 恰好等于 1 才算「白」。
//
// 与 psColorBurn 的差别就是 Edge 那个容差，源:blend.rs:295-303。
func genericColorBurn(cb, cs float32) float32 {
	if cb >= 1.0 {
		return 1.0
	}
	if cs <= 0.0 {
		return 0.0
	}
	return 1.0 - min((1.0-cb)/cs, 1.0)
}

// genericColorDodge 参照版 Color Dodge：只有 Cb 恰好等于 0 才算「黑」。源:blend.rs:306-314。
func genericColorDodge(cb, cs float32) float32 {
	if cb <= 0.0 {
		return 0.0
	}
	if cs >= 1.0 {
		return 1.0
	}
	return min(cb/(1.0-cs), 1.0)
}

// hardLight 硬光：Cs 决定用乘法还是筛查。源:blend.rs:317-324。
func hardLight(cb, cs float32) float32 {
	if cs <= 0.5 {
		return cb * 2.0 * cs
	}
	s := 2.0*cs - 1.0
	return cb + s - cb*s
}

// softLightPS 是 Photoshop 的柔光，上半段与 W3C/PDF 的定义不同（平方根那一项）。
//
// 平方根吃的必须是夹过 0 的 Cb：负数开方得 NaN，一个 NaN 像点会顺着合成链污染整张图。
// 源:blend.rs:328-330（`cb.max(0.0).sqrt()`）。
func softLightPS(cb, cs float32) float32 {
	if cs <= 0.5 {
		return 2.0*cb*cs + cb*cb*(1.0-2.0*cs)
	}
	return 2.0*cb*(1.0-cs) + sqrt0(cb)*(2.0*cs-1.0)
}

// vividLightGuarded 带「背景极值优先」守卫的鲜艳光，Hard Mix 的判据就是它。
//
// 源里这一条写了两遍且逐字相同：blend.rs:275-292 的 vivid_light_hard_mix
// 与 psblend.rs:52-68 的 vivid_light_generic。这里只留一处，两族共用——
// 抄两遍的话，改容差时必然只改到一半。
func vividLightGuarded(cb, cs float32) float32 {
	if cs <= 0.5 {
		if cb >= 1.0-Edge {
			return 1.0
		}
		if cs <= 0.0 {
			return 0.0
		}
		return 1.0 - min((1.0-cb)/(2.0*cs), 1.0)
	}
	if cb <= Edge {
		return 0.0
	}
	if cs >= 1.0 {
		return 1.0
	}
	return min(cb/(2.0*(1.0-cs)), 1.0)
}

// Lum 像素亮度。系数是 W3C / ISO 32000 的 0.3 / 0.59 / 0.11，不是 Rec.601 的 0.299 那一组。
//
// 源:crates/color/src/blend.rs:335-337。别「顺手」换成更精确的 Rec.709：
// 非分离模式的 SetLum 全靠这条式子对齐，换了整族四个模式的值都会偏。
func Lum(c [3]float32) float32 {
	return 0.3*c[0] + 0.59*c[1] + 0.11*c[2]
}

// clipColor 把 c 朝自己的灰（Lum）推，直到三个通道都落回 0..1，同时保住亮度。
//
// 两个比例因子 l/(l−min) 与 (1−l)/(max−l) 只有在亮度本身也落在 0..1 时才在 0..1 之间；
// 亮度出了界就不存在「同亮度的界内颜色」，源实现此时直接落成那个灰
// （blend.rs:339-367 的注释：按裸公式除进 max−l 的舍入噪声会把颜色翻成内外颠倒的一团）。
// 本端口只有 8/16 位文档，界内输入走不到出界那一支，但守卫必须留着——
// SetLum 加完 d 之后确实可能让某个通道变负，那时 n<0 这一支是真的会被走到。
//
// 源:crates/color/src/blend.rs:349-367（top 恒为 1.0，见文件头的移植边界）
func clipColor(c [3]float32) [3]float32 {
	l := Lum(c)
	n := min(c[0], min(c[1], c[2]))
	x := max(c[0], max(c[1], c[2]))
	out := c
	if n < 0.0 {
		d := l - n
		for i := 0; i < 3; i++ {
			if l > 0.0 && d > 0.0 {
				out[i] = l + (out[i]-l)*l/d
			} else {
				out[i] = l
			}
		}
	}
	if x > 1.0 {
		d := x - l
		for i := 0; i < 3; i++ {
			if l < 1.0 && d > 0.0 {
				out[i] = l + (out[i]-l)*(1.0-l)/d
			} else {
				out[i] = l
			}
		}
	}
	return out
}

// SetLum 把 c 的亮度搬到 l，出界的部分朝灰夹回来。Luminosity 模式的主体。
//
// 源:crates/color/src/blend.rs:371-379。
func SetLum(c [3]float32, l float32) [3]float32 {
	d := l - Lum(c)
	return clipColor([3]float32{c[0] + d, c[1] + d, c[2] + d})
}

// sat 饱和度 = 最大通道减最小通道。源:crates/color/src/blend.rs:381-383。
func sat(c [3]float32) float32 {
	return max(c[0], max(c[1], c[2])) - min(c[0], min(c[1], c[2]))
}

// setSat 把 c 的饱和度搬到 s，保持色相与亮度关系：最小通道归 0，
// 中间通道按它在「最小到最大」这段里的比例缩放，最大通道等于 s。
//
// 三通道相等（c[imax]==c[imin]）时整像素落成 0：分母为 0，源实现用 if 跳过而不除
// （blend.rs:390-393）。饱和度为 0 的源层因此把底色洗成黑灰，这是 W3C 的定义，别当 bug 修。
//
// 源:crates/color/src/blend.rs:385-396
func setSat(c [3]float32, s float32) [3]float32 {
	idx := []int{0, 1, 2}
	sort.SliceStable(idx, func(a, b int) bool { return c[idx[a]] < c[idx[b]] })
	imin, imid, imax := idx[0], idx[1], idx[2]
	var out [3]float32
	if c[imax] > c[imin] {
		out[imid] = (c[imid] - c[imin]) * s / (c[imax] - c[imin])
		out[imax] = s
	}
	out[imin] = 0.0
	return out
}

// isSeparable 该模式是否逐通道独立。非分离的六个要整像素算。
//
// 源:crates/color/src/blend.rs:173-175。
func isSeparable(m Mode) bool {
	switch m {
	case ModeHue, ModeSaturation, ModeColor, ModeLuminosity, ModeDarkerColor, ModeLighterColor:
		return false
	default:
		return true
	}
}

// blendRGBGeneric 参照实现的整像素混合 B(Cb, Cs)，含非分离模式。
//
// 源:crates/color/src/blend.rs:399-427（blend_rgb / blend_rgb_within 在 top=1 处）。
func blendRGBGeneric(m Mode, cb, cs [3]float32) [3]float32 {
	switch m {
	case ModeHue:
		return SetLum(setSat(cs, sat(cb)), Lum(cb))
	case ModeSaturation:
		return SetLum(setSat(cb, sat(cs)), Lum(cb))
	case ModeColor:
		return SetLum(cs, Lum(cb))
	case ModeLuminosity:
		return SetLum(cb, Lum(cs))
	case ModeDarkerColor:
		if Lum(cs) < Lum(cb) {
			return cs
		}
		return cb
	case ModeLighterColor:
		if Lum(cs) > Lum(cb) {
			return cs
		}
		return cb
	}
	return [3]float32{
		BlendChannel(m, cb[0], cs[0]),
		BlendChannel(m, cb[1], cs[1]),
		BlendChannel(m, cb[2], cs[2]),
	}
}

// abs32 浮点绝对值。写成一处而不是每处 import math.Abs 再转 float64。
func abs32(v float32) float32 {
	if v < 0 {
		return -v
	}
	return v
}

// sqrt0 先夹 0 再开方：负数开方得 NaN，一个 NaN 会污染整条合成链。
func sqrt0(v float32) float32 {
	return float32(math.Sqrt(float64(atLeastZero(v))))
}

// blendComposite 参照版的「整像素混合 + 直通 alpha 叠加」，即 W3C/PDF 通用式：
//
//	αo = αs + αb(1−αs)
//	αo·Co = (1−αs)·αb·Cb + (1−αb)·αs·Cs + αs·αb·B(Cb,Cs)
//
// 已经有 compose.go 的 Composite 了为什么还要这一份：源里就是两份。图层合成那份
// （psblend.rs:194-227）给 Normal 留了专用快通道，把三项代数化成
// (αb(1−αs)·Cb + αs·Cs)·(1/αo)（psblend.rs:241-250，本端口的 normalRGB 就是它）；
// 绘制族那份（blend.rs:441-462）按通用式三项各算完再一次除 αo。桶填与笔刷 dab 调的是后者
// （paint.rs:93、retouch.rs:141），照抄后者才谈得上逐位相同——
// 底色 alpha 不是 0/0.5/1 那几个整齐值时，两条在末位上真的分叉，所以这不是重复实现。
//
// B(Cb,Cs) 配的是 blendRGBGeneric（参照表），不是 BlendRGB（PS 精确表）：
// 源里这两份本来就是成对出现的。
//
// Dissolve 由调用方先落地成逐格覆盖率，同 Composite 的口径。
// 源:crates/color/src/blend.rs:435-462。
func blendComposite(m Mode, backdrop, source [4]float32, opacity float32) [4]float32 {
	ab := backdrop[3]
	as := source[3] * opacity
	if as <= 0.0 {
		return backdrop
	}
	cb := [3]float32{backdrop[0], backdrop[1], backdrop[2]}
	cs := [3]float32{source[0], source[1], source[2]}
	b := blendRGBGeneric(m, cb, cs)
	ao := as + ab*(1.0-as)
	if ao <= 0.0 {
		return [4]float32{}
	}
	var out [4]float32
	for i := 0; i < 3; i++ {
		out[i] = ((1.0-as)*ab*cb[i] + (1.0-ab)*as*cs[i] + as*ab*b[i]) / ao
	}
	out[3] = ao
	return out
}
