// Surface 级逐像素落地：把一张位图按模式/不透明度/填充度合成进另一张。
//
// 为什么单独一份：compose.go 算的是「一个像素」，本文件算的是「一整张」——
// 多了三件单像素没有的东西：Dissolve 需要文档坐标做哈希、Normal 有整条快速通道、
// 以及「源层透明就跳过」这条决定目标层 alpha 是否被改写的规则。
// 三件都只能在成对遍历像素时才看得见。
//
// 源:crates/compose/src/lib.rs:1692-1742（blend_into / blend_into_fill / blend_into_g）
//
//	crates/compose/src/lib.rs:624-632（dissolve_noise）
//	crates/compose/src/lib.rs:68-79（over_background）
package fx

// BlendParams 一次逐像素合成的全部旋钮。
//
// 零值不可用：Mode 的零值是 ModeUnknown。构造时要么显式给模式，要么走 Blend() 那个构造器。
type BlendParams struct {
	// Mode 混合模式。PassThrough 在图层栈遍历里就该被展开掉，落到这里等同于 Normal。
	Mode Mode
	// Opacity 图层不透明度 0..1。
	Opacity float32
	// Fill 图层填充度 0..1；填 1（或留零值走 All 的默认）表示「没有独立填充度」。
	// 只有 FillIsSpecial 那八种会把它带进混合算术，其余模式它只是覆盖率的一部分。
	Fill float32
	// Gamma 文字覆盖率混合空间；1 表示关闭（非文字层一律传 1）。
	Gamma float32
	// OriginX/OriginY 是 dst 左上角在文档坐标里的位置，只服务于 Dissolve 的哈希。
	// 必须是文档坐标而不是画布坐标：源项目按文档坐标取哈希，正是为了让分块渲染的
	// 每一块算出同一个结果（源:crates/compose/src/lib.rs:624-625）。
	OriginX int
	OriginY int
}

// Blend 给一个「只有模式与不透明度」的常用组合，Fill 与 Gamma 都取「关闭」那档。
func Blend(m Mode, opacity float32) BlendParams {
	return BlendParams{Mode: m, Opacity: opacity, Fill: 1.0, Gamma: 1.0}
}

// BlendInto 把 src 合成进 dst，两张位图尺寸必须相同（同一坐标原点逐像素配对）。
//
// 三条来自源的硬规则，改动任何一条都会让 PSD 扁平结果对不上：
//  1. 源像素 alpha<=0 直接跳过——目标那一格的 alpha 因此保持不变，而不是被写成 0；
//  2. Dissolve 先把覆盖率折成 0/1 再按 Normal 合成，之后仍走 Normal 的算术；
//  3. Fill 只在特殊八种上进入混合算术，其余模式等价于把不透明度乘上 Fill。
//
// 源:crates/compose/src/lib.rs:1697-1742。
func BlendInto(dst, src *Surface, p BlendParams) {
	if dst.Width != src.Width || dst.Height != src.Height {
		panic("fx.BlendInto: 两张位图尺寸必须相同")
	}
	// 非特殊八种或 Fill>=1：Fill 并进不透明度，走同一条逐像素通道。
	if p.Fill >= 1.0 || !FillIsSpecial(p.Mode) {
		blendIntoGamma(dst, src, p.Mode, p.Opacity*clamp01(p.Fill), p.Gamma, p.OriginX, p.OriginY)
		return
	}
	for i := 0; i < len(dst.Pix); i += ChanNum {
		s := pixelAt(src, i)
		if s[3] <= 0.0 {
			continue
		}
		setPixelAt(dst, i, CompositeFill(p.Mode, pixelAt(dst, i), s, p.Opacity, p.Fill, p.Gamma))
	}
}

// blendIntoGamma 是逐像素合成的本体：Normal 有整条快速通道，Dissolve 就地折覆盖率。
//
// 快速通道不是可选的优化：它把「每条像素都问一次混合空间」消掉。本端口没有线程本地开关，
// 所以这里省掉的是每像素一次的函数派发。两条通道必须算出同一个值，用例里逐位比对。
//
// 源:crates/compose/src/lib.rs:1711-1742。
func blendIntoGamma(dst, src *Surface, m Mode, opacity, gamma float32, ox, oy int) {
	w := dst.Width
	if m == ModeNormal && gamma == 1.0 {
		for i := 0; i < len(dst.Pix); i += ChanNum {
			s := pixelAt(src, i)
			if s[3] <= 0.0 {
				continue
			}
			setPixelAt(dst, i, compositeNormal(pixelAt(dst, i), s, opacity))
		}
		return
	}
	for i := 0; i < len(dst.Pix); i += ChanNum {
		s := pixelAt(src, i)
		if s[3] <= 0.0 {
			continue
		}
		b := pixelAt(dst, i)
		if m == ModeDissolve {
			x, y := ox+(i/ChanNum)%w, oy+i/ChanNum/w
			s[3] = boolCoverage(DissolveNoise(x, y) < s[3]*opacity)
			setPixelAt(dst, i, Composite(ModeNormal, b, s, 1.0))
			continue
		}
		setPixelAt(dst, i, CompositeGamma(m, b, s, opacity, gamma))
	}
}

// DissolveNoise 溶解模式用的确定性哈希，落在文档坐标上。
//
// 为什么按文档坐标：分块渲染时同一格必须算出同一个随机数，否则拼起来会有接缝。
// 常数（0x8da6b343、0xd8163841、0x9e3779b9、0x2c1b3c6d 与 15/12 两次右移）逐字照抄，
// 换一个就把整张图的溶解纹理挪到别的位置上——台账里那一格会比的是逐像素结果，不是统计量。
//
// 源:crates/compose/src/lib.rs:626-632。
func DissolveNoise(x, y int) float32 {
	h := uint32(x)*0x8da6b343 ^ uint32(y)*0xd8163841 ^ 0x9e3779b9
	h ^= h >> 15
	h *= 0x2c1b3c6d
	h ^= h >> 12
	return float32(h&0xffff) / 65536.0
}

// OverBackground 把一张带透明的位图压在不透明底色上，返回新图（alpha 全为 1）。
//
// 直通 alpha 的普通插值：C = C·α + bg·(1−α)。扁平化最后一步用它，
// 而不是「拿 Normal 模式合成一层纯色」——那条路会走完整合成公式，α 的除法会把舍入挪位。
//
// 源:crates/compose/src/lib.rs:69-79。
func (s *Surface) OverBackground(bg [3]float32) *Surface {
	out := s.Clone()
	for i := 0; i < len(out.Pix); i += ChanNum {
		a := out.Pix[i+3]
		for c := 0; c < 3; c++ {
			out.Pix[i+c] = out.Pix[i+c]*a + bg[c]*(1.0-a)
		}
		out.Pix[i+3] = 1.0
	}
	return out
}

// pixelAt 取第 i 个通道起点处的 4 通道像素（i 必须是 ChanNum 的整数倍）。
func pixelAt(s *Surface, i int) [4]float32 {
	return [4]float32{s.Pix[i], s.Pix[i+1], s.Pix[i+2], s.Pix[i+3]}
}

// setPixelAt 写回一个像素，与 pixelAt 成对。
func setPixelAt(s *Surface, i int, p [4]float32) {
	s.Pix[i], s.Pix[i+1], s.Pix[i+2], s.Pix[i+3] = p[0], p[1], p[2], p[3]
}

// boolCoverage 把溶解的命中判定落成 alpha 的 0/1。源:crates/compose/src/lib.rs:1735。
func boolCoverage(hit bool) float32 {
	if hit {
		return 1.0
	}
	return 0.0
}
