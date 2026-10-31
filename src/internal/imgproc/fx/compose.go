// Photoshop 精确版混合与整条合成公式：这是 PSD 图层真正走的那一条。
//
// 与 blend.go 的分工照抄源项目的两层：blend.go 是「公开规范怎么写」，本文件是
// 「Photoshop 实际怎么算」。四个模式上两者边界不同（Color Burn / Color Dodge /
// Vivid Light / Hard Mix），差别只在 Edge 那个容差——看着小，实测能把角点差出 255 档
// （源:crates/compose/src/psblend.rs:27-30 的注释：本该是 1 的合成值可能落在比 1 差一档的位置）。
//
// 移植边界（照抄的取舍，不是漏抄）：
//   - 没有 LAB_MIX：Lab 文档的 Normal 在 CIELAB 里混（psblend.rs:74-78, 203-211），
//     本端口只写 RGB 文档，读侧遇到非 RGB 会告警。
//   - 没有 HDR：32 位文档不夹到 1（psblend.rs:79-82, 119），本端口只有 8/16 位。
//   - 源项目把这两个开关放在线程本地变量里；这里既然没有它们，也就不需要 with_hdr /
//     with_lab_mix 那对作用域函数，任何「按文档深度切换」的需求都该改成显式参数传进来。
//
// 源:crates/compose/src/psblend.rs:17-321
package fx

// Edge 是「贴着 0 或 1 就算恰好是 0 或 1」的容差，只服务于结果会跳到极值的那几个模式。
//
// 源:crates/compose/src/psblend.rs:27-30（pub const EDGE: f32 = 1e-4）。
const Edge float32 = 1e-4

// psVividLight 是 Photoshop 的鲜艳光：源的极值说话算数。
//
// Cs=0 给 0、Cs=1 给 1，即使底色是相反的极值——这一点和参照版派发给通用 Burn/Dodge 的结果不同。
// 源:crates/compose/src/psblend.rs:17-25。
func psVividLight(cb, cs float32) float32 {
	if cs <= 0.5 {
		if cs <= 0.0 {
			return 0.0
		}
		return 1.0 - min((1.0-cb)/(2.0*cs), 1.0)
	}
	if cs >= 1.0 {
		return 1.0
	}
	return min(cb/(2.0*(1.0-cs)), 1.0)
}

// psColorBurn 是带 Edge 容差的色相加深。源:crates/compose/src/psblend.rs:32-40。
func psColorBurn(cb, cs float32) float32 {
	if cb >= 1.0-Edge {
		return 1.0
	}
	if cs <= 0.0 {
		return 0.0
	}
	return 1.0 - min((1.0-cb)/cs, 1.0)
}

// psColorDodge 是带 Edge 容差的色相减淡。源:crates/compose/src/psblend.rs:42-50。
func psColorDodge(cb, cs float32) float32 {
	if cb <= Edge {
		return 0.0
	}
	if cs >= 1.0 {
		return 1.0
	}
	return min(cb/(1.0-cs), 1.0)
}

// psHardMix 硬混合：拿「带守卫的鲜艳光」比 0.5，够就 1 不够就 0。
//
// 界内值上这就是大家熟悉的 Cb+Cs>=1；不对称的角点（白底下的黑源给黑、黑底下的白源给白）
// 也是靠这条式子而不是靠阈值猜出来的。源:crates/compose/src/psblend.rs:70-72。
func psHardMix(cb, cs float32) float32 {
	if vividLightGuarded(cb, cs) >= 0.5-1e-6 {
		return 1.0
	}
	return 0.0
}

// BlendRGB 整像素混合 B(Cb, Cs)，走 Photoshop 的变体。PSD 合成链的唯一入口。
//
// 四个模式被就地换掉，其余全部转给 blend.go 的参照实现——顺序不能反：
// 派发放在最后，就把精确版又盖回参照版了。
// 源:crates/compose/src/psblend.rs:112-122（去掉 HDR 那一臂，见文件头）。
func BlendRGB(m Mode, cb, cs [3]float32) [3]float32 {
	switch m {
	case ModeVividLight:
		return [3]float32{psVividLight(cb[0], cs[0]), psVividLight(cb[1], cs[1]), psVividLight(cb[2], cs[2])}
	case ModeHardMix:
		return [3]float32{psHardMix(cb[0], cs[0]), psHardMix(cb[1], cs[1]), psHardMix(cb[2], cs[2])}
	case ModeColorBurn:
		return [3]float32{psColorBurn(cb[0], cs[0]), psColorBurn(cb[1], cs[1]), psColorBurn(cb[2], cs[2])}
	case ModeColorDodge:
		return [3]float32{psColorDodge(cb[0], cs[0]), psColorDodge(cb[1], cs[1]), psColorDodge(cb[2], cs[2])}
	default:
		return blendRGBGeneric(m, cb, cs)
	}
}

// FillIsSpecial 判该模式是否属于 Photoshop 的「特殊八种」：填充度(Fill) 对它们不是单纯减少覆盖率。
//
// 八种名单与顺序照源实现。Fill 低于 100% 时，Photoshop 用「把源层朝该模式的中性色拉近」
// 后的源层做满强度混合，中性色就是那种「留底色不变」的颜色；不透明度仍然只是混合强度。
// 这一条是 Photoshop 27.11 实测出来的（Fill 50%，八种，误差 ±1 档），不是推测。
//
// 源:crates/compose/src/psblend.rs:124-140。
func FillIsSpecial(m Mode) bool {
	switch m {
	case ModeColorBurn, ModeLinearBurn, ModeColorDodge, ModeLinearDodge,
		ModeVividLight, ModeLinearLight, ModeHardMix, ModeDifference:
		return true
	default:
		return false
	}
}

// BlendRGBFill 是填充度为 fill 的整像素混合：特殊八种在 Fill<100% 时改变混合本身，
// 其余模式（或 Fill>=1）就是普通的 BlendRGB。
//
// 源:crates/compose/src/psblend.rs:142-158。
func BlendRGBFill(m Mode, cb, cs [3]float32, fill float32) [3]float32 {
	f := clamp01(fill)
	if f >= 1.0 || !FillIsSpecial(m) {
		return BlendRGB(m, cb, cs)
	}
	// toward(neutral)：把源层朝中性色拉 f 成，f=0 就是中性色本身。
	toward := func(neutral float32) [3]float32 {
		return [3]float32{
			neutral + (cs[0]-neutral)*f,
			neutral + (cs[1]-neutral)*f,
			neutral + (cs[2]-neutral)*f,
		}
	}
	switch m {
	case ModeHardMix:
		// 硬混合有自己的一条式子：f=1 退回硬阈值（Cb+Cs>=1），f=0 退回底色。
		var out [3]float32
		for i := 0; i < 3; i++ {
			out[i] = clamp01((cb[i] - f*(1.0-cs[i])) / (1.0 - f))
		}
		return out
	case ModeColorBurn, ModeLinearBurn:
		return BlendRGB(m, cb, toward(1.0))
	case ModeVividLight, ModeLinearLight:
		return BlendRGB(m, cb, toward(0.5))
	default:
		return BlendRGB(m, cb, toward(0.0))
	}
}

// Composite 直通 alpha 的源层叠到底色上（W3C/PDF 通用式），混合用 BlendRGB。
//
//	αo = αs + αb(1−αs)
//	αo·Co = (1−αs)·αb·Cb + (1−αb)·αs·Cs + αs·αb·B(Cb,Cs)
//
// 加法顺序逐字照源实现：先把三项加起来再一次除以 αo，不是三项各除再相加。
// 看着等价，实际在 8 位深度上会把舍入挪到每一项上，特殊八种那一格的 ±1.5 档容差就是这么来的。
//
// Dissolve 不在这里处理：它要逐像素决定覆盖率，由调用方先落地（见 stamp.go 的 BlendInto）。
// 源:crates/compose/src/psblend.rs:194-227。
func Composite(m Mode, backdrop, source [4]float32, opacity float32) [4]float32 {
	ab := backdrop[3]
	as := source[3] * opacity
	if as <= 0.0 {
		return backdrop
	}
	ao := as + ab*(1.0-as)
	if m == ModeNormal {
		return normalRGB(backdrop, source, as, ao)
	}
	cb := [3]float32{backdrop[0], backdrop[1], backdrop[2]}
	cs := [3]float32{source[0], source[1], source[2]}
	b := BlendRGB(m, cb, cs)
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

// compositeNormal 是已经知道模式是 Normal 时的快捷入口：跳过整像素混合，也跳过 αo 的除法分支。
//
// 逐像素循环里每条指令都要乘一遍像素数，源项目专门为它留了 pub(crate) 的快速通道
// （psblend.rs:229-239）。语义与 Composite(ModeNormal, …) 必须完全相同。
func compositeNormal(backdrop, source [4]float32, opacity float32) [4]float32 {
	ab := backdrop[3]
	as := source[3] * opacity
	if as <= 0.0 {
		return backdrop
	}
	return normalRGB(backdrop, source, as, as+ab*(1.0-as))
}

// normalRGB 是 Normal 的代数本体：B(Cb,Cs)=Cs，但保持通用式的运算顺序与直通 alpha。
//
// 写成「乘 1/αo 的倒数」而不是「除 αo」，因为源实现就是这么写的（psblend.rs:241-250）。
// 这个差别不改语义，但改了逐位结果——台账里比对的是逐位相等，别「顺手化简」。
func normalRGB(backdrop, source [4]float32, as, ao float32) [4]float32 {
	if ao <= 0.0 {
		return [4]float32{}
	}
	kb := backdrop[3] * (1.0 - as)
	inv := 1.0 / ao
	return [4]float32{
		(kb*backdrop[0] + as*source[0]) * inv,
		(kb*backdrop[1] + as*source[1]) * inv,
		(kb*backdrop[2] + as*source[2]) * inv,
		ao,
	}
}

// CompositeGamma 是「覆盖率在文字混合空间里算」版本的 Composite。
//
// gamma==1 就是 Composite（该设置被关闭）。文字层用它：字形边缘的抗锯齿像素因此
// 比直接混 0..1 值更亮，实测数字见 transfer.go 的 TextEncode 注释。
// 权重三元组 (wb, ws, wbs) 与 Composite 的三项一一对应，只是各自先编码再混。
//
// 源:crates/compose/src/psblend.rs:294-321。
func CompositeGamma(m Mode, backdrop, source [4]float32, opacity, gamma float32) [4]float32 {
	if gamma == 1.0 {
		return Composite(m, backdrop, source, opacity)
	}
	ab := backdrop[3]
	as := source[3] * opacity
	if as <= 0.0 {
		return backdrop
	}
	ao := as + ab*(1.0-as)
	if ao <= 0.0 {
		return [4]float32{}
	}
	cb := [3]float32{backdrop[0], backdrop[1], backdrop[2]}
	cs := [3]float32{source[0], source[1], source[2]}
	b := BlendRGB(m, cb, cs)
	wb := (1.0 - as) * ab / ao
	ws := (1.0 - ab) * as / ao
	wbs := as * ab / ao
	var out [4]float32
	for i := 0; i < 3; i++ {
		out[i] = TextDecode(wb*TextEncode(cb[i], gamma)+ws*TextEncode(cs[i], gamma)+wbs*TextEncode(b[i], gamma), gamma)
	}
	out[3] = ao
	return out
}

// CompositeFill 是同时带 opacity 与 fill 的合成。
//
// 非特殊八种（或 fill>=1）：Fill 就是不透明度的一部分，直接 CompositeGamma(opacity*fill)。
// 特殊八种：对底色覆盖用 opacity、混合强度用 fill；叠在透明上时 Fill 又退回覆盖率，
// 于是「空背景上的一层」看起来和它过去一样。这三条都是 Photoshop 27.11 实测的判据。
//
// 源:crates/compose/src/psblend.rs:160-192。
func CompositeFill(m Mode, backdrop, source [4]float32, opacity, fill, gamma float32) [4]float32 {
	if fill >= 1.0 || !FillIsSpecial(m) {
		return CompositeGamma(m, backdrop, source, opacity*clamp01(fill), gamma)
	}
	ab := backdrop[3]
	over := source[3] * opacity
	alone := over * clamp01(fill)
	if over <= 0.0 {
		return backdrop
	}
	ao := ab + (1.0-ab)*alone
	if ao <= 0.0 {
		return [4]float32{}
	}
	cb := [3]float32{backdrop[0], backdrop[1], backdrop[2]}
	cs := [3]float32{source[0], source[1], source[2]}
	b := BlendRGBFill(m, cb, cs, fill)
	wb := ab * (1.0 - over) / ao
	wbs := ab * over / ao
	ws := (1.0 - ab) * alone / ao
	var out [4]float32
	for i := 0; i < 3; i++ {
		if gamma == 1.0 {
			out[i] = wb*cb[i] + wbs*b[i] + ws*cs[i]
			continue
		}
		out[i] = TextDecode(wb*TextEncode(cb[i], gamma)+wbs*TextEncode(b[i], gamma)+ws*TextEncode(cs[i], gamma), gamma)
	}
	out[3] = ao
	return out
}
