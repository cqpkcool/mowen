// 直接改像点的调色族：阈值、色调分离、亮度/对比度、曝光、色彩平衡、黑白、渐变映射。
//
// 这一族全都在「编码显示值」上算（除曝光，它先解线性光），所以不需要任何色彩管理依赖，
// 也不与混合模式那族共用亮度权重——本文件里两处亮度各有出处：
// 阈值与渐变映射用 Rec.601 的 RgbToGray（0.299/0.587/0.114），
// 黑白的色调用混合模式那族的 Lum（0.3/0.59/0.11）。两组数不可互换，源里就是两套。
//
// 源对照：crates/compose/src/adjust.rs:82-90、114-134、181-217、241-248、462-535、537-588、765-801、975-992。
package fx

// LegacyPivot 旧版亮度/对比度绕以缩放的中点。
// 源:adjust.rs:1528-1530：Photoshop 27.11 实测对比度 80 时 128 仍是 128，
// 换成数学上更「顺眼」的 0.5 会把 128 挪到 130——这是一档的可见偏移，不是舍入。
const LegacyPivot float32 = 128.0 / 255.0

// BalanceLevels 色彩平衡里 ±100 的滑块把黑/白点推动的量。
// 源:adjust.rs:533-535（阴影 −100 让 255 中的 99.6 归黑、高光 +100 让 155.5 归白，实测值）。
const BalanceLevels float32 = 0.39

// threshold 阈值：整幅按 Rec.601 亮度比一刀，结果只剩纯黑或纯白。
//
// 源:adjust.rs:82-89。比较发生在 8 位格上——两边都先 round 到整数档再比：
// `round(level*255) >= round(gray*255)`。直接在浮点上比会在半档处出 tie，
// 而 Photoshop 的界面只能落在整数档，那半个 tie 就是差一格的像素。
func threshold(s *Surface, level float32) {
	t := roundF32(level * 255.0)
	mapRGB(s, func(c [3]float32) [3]float32 {
		v := float32(0.0)
		if roundF32(RgbToGray(c)*255.0) >= t {
			v = 1.0
		}
		return [3]float32{v, v, v}
	})
}

// Threshold 暴露给真值表与工具层。源:adjust.rs:82-89。
func Threshold(s *Surface, level float32) { threshold(s, level) }

// Posterize 色调分离：把每个通道折成有限档。
//
// 源:adjust.rs:796-801。三处形状都是实测出来的，不能「简化」：
//   - 档数夹 2..255：1 档会让分母 n-1 归零，0 档同理；
//   - 分箱用 256 而输出坡用 255（x*n/256 取整、bin*255/(n-1) 落地），
//     这一处不对称在 3/7/13/21 档的真值上是逐位对得上的，改成对称就错开末档；
//   - 输入先在 8 位格 round，输出再 floor，最后除回 0..1。
func Posterize(v float32, levels uint32) float32 {
	n := float32(clampU32(levels, 2, 255))
	x := roundF32(clampF32(v, 0, 1) * 255.0)
	bin := floorF32(x * n / 256.0)
	if bin > n-1.0 {
		bin = n - 1.0
	}
	return floorF32(bin*255.0/(n-1.0)) / 255.0
}

// clampU32 夹住无符号档数。源:levels.clamp(2, 255)（u32 的 saturating 语义在这里用不上，
// 因为下限就是 2，越界只可能从上面来）。
func clampU32(v, lo, hi uint32) uint32 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// legacyBrightnessContrast 旧版亮度/对比度的一条通道曲线。
//
// 源:adjust.rs:241-248。它是「先加亮度、再以 128/255 为中点缩放」的一根直线，
// 与下面现代版的两条曲线不是一回事：同一组滑块值会给出完全不同的图。
// 亮度按 /255 用（界面上的 −255..255），对比度夹 −100..99——
// 上界是 99 而不是 100，因为 c=100 时 1/(1−c/100) 要除零（源把那一边留给了下界分支）。
func legacyBrightnessContrast(brightness, contrast float32) func(float32) float32 {
	b := brightness / 255.0
	c := clampF32(contrast, -100.0, 99.0)
	var k, pre, post float32
	if c >= 0.0 {
		k = 1.0 / (1.0 - c/100.0)
		pre, post = b, 0.0
	} else {
		k = 1.0 + c/100.0
		pre, post = 0.0, b
	}
	return func(v float32) float32 {
		return clampF32((v+pre-LegacyPivot)*k+LegacyPivot+post, 0, 1)
	}
}

// modernBrightness 现代亮度曲线（一通道，brightness 取 −150..150）。
//
// 源:adjust.rs:767-779。过原点的一条斜率 s=1.375^(b/50) 的直线，
// 再乘 (1−s)·v^P 那一项把它「卷」回 (1,1)，于是纯黑纯白被钉住、中间调抬起来。
// P 随 |b| 变：正亮度是 4.5−0.013b（下限 2），负亮度是 5−0.072b（那是加负号所以更大）。
// b=0 必须原样返回 v：少这一句，powf 的 1.375^0 与浮点减法会在全图上引入末位差。
func modernBrightness(v float32, brightness float32) float32 {
	if brightness == 0.0 {
		return v
	}
	s := powF32(1.375, brightness/50.0)
	var p float32
	if brightness >= 0.0 {
		p = maxF32(4.5-0.013*brightness, 2.0)
	} else {
		p = 5.0 - 0.072*brightness
	}
	v = clampF32(v, 0, 1)
	return clampF32(s*v+(1.0-s)*powF32(v, p), 0, 1)
}

// modernContrast 现代对比度曲线（一通道，contrast 取 −50..100）。
//
// 源:adjust.rs:781-794。绕 0.5 对称的三次 Hermite S 形：端点斜率 1−c/128、中点斜率 1+c/128，
// 所以 0、0.5、1 三点被钉住，滑块只改中间的滚降形状。
// half(t) 那三项分别是「左端点值贡献 / 形状项 / 中点斜率贡献」，系数各带一个 0.5，
// 那是区间长度（[0,0.5]）而不是笔误——Hermite 基函数要乘区间长度。
// v>0.5 走镜像 1−half((1−v)/0.5)，这是对称性的唯一出处，改成直接外推会让高光硬切。
func modernContrast(v float32, contrast float32) float32 {
	if contrast == 0.0 {
		return v
	}
	k := contrast / 128.0
	end := 1.0 - k
	mid := 1.0 + k
	half := func(t float32) float32 {
		return end*0.5*(t*t*t-2.0*t*t+t) + (-2.0*t*t*t+3.0*t*t)*0.5 + mid*0.5*(t*t*t-t*t)
	}
	v = clampF32(v, 0, 1)
	if v <= 0.5 {
		return half(v / 0.5)
	}
	return 1.0 - half((1.0-v)/0.5)
}

// exposure 曝光：线性光上的 (lin·2^档 + 偏移)^(1/伽马)，再编回文档曲线。
//
// 源:adjust.rs:114-134。三点是这一族的全部特殊处：
//   - 解线性光走 transfer.ForExposure()，彩色文档因此用纯幂 2.2 而不是 sRGB 分段曲线（见 adjust.go 注）；
//   - 32 位文档存的已经是线性光，公式直接作用在原值上并且保负（signum·|x|^p），
//     因为那里小于 0 是有意义的欠曝，夹 0 会把暗部钉成一片黑；
//   - 非浮点分支先 max(0) 再幂，最后夹 0..1：中间态出界在这里就该被截掉。
//
// 伽马下限 0.01（源:adjust.rs:118）：γ→0 时 1/γ 爆炸，夹住只是让它「极亮」而不是 NaN。
func exposure(s *Surface, stops, offset, gamma float32, tone Tone) {
	m := powF32(2.0, stops)
	g := maxF32(gamma, 0.01)
	te := tone.Transfer.ForExposure()
	hdr := tone.IsFloat()
	mapRGB(s, func(c [3]float32) [3]float32 {
		var out [3]float32
		for i := 0; i < 3; i++ {
			if hdr {
				lin := c[i]*m + offset
				if g != 1.0 {
					lin = signumF32(lin) * powF32(absF32(lin), 1.0/g)
				}
				out[i] = lin
				continue
			}
			lin := maxF32(te.Decode(c[i])*m+offset, 0.0)
			if g != 1.0 {
				lin = powF32(lin, 1.0/g)
			}
			out[i] = clampF32(te.Encode(lin), 0, 1)
		}
		return out
	})
}

// Exposure 暴露给真值表。源:adjust.rs:114-134。
func Exposure(s *Surface, stops, offset, gamma float32, tone Tone) {
	exposure(s, stops, offset, gamma, tone)
}

// colorBalanceChannel 色彩平衡在某一通道上的一次取值。
//
// 源:adjust.rs:537-588，整段是从 Photoshop 27.11 黑盒反推的（灰阶与纯色过 ±25/±50/±100，
// 保亮度开关各一遍），单枚滑块的误差在 1 档以内。形状有三条硬规矩：
//   - 三段作用顺序是高光 → 阴影 → 中间调（源:553-554 的实测注，换顺序同一组值会差 2 档）；
//   - 不保亮度时，滑块只动自己那一条通道；保亮度时中间调对本通道用 2^(−a/2)、
//     另外两条用 2^(a/2)，靠「一半给这条、另一半还给别的」把亮度抵掉；
//   - 保亮度且非中间调时不看单枚滑块，看这一组三枚的差：本通道只推黑点/白点，
//     推动量是 (最大值 − 自己) 或 (自己 − 最小值)，所以同时抬高两枚阴影滑块只会压第三通道。
//
// 中间那个 `if a==0 || (!preserve && !own) { continue }` 是省算子：a=0 时 powf(x,1)=x，
// 但 powf 的末位不保证恒等，跳过它才让「没动的滑块真的没动」。
func colorBalanceChannel(tones [3][3]float32, preserveLuminosity bool, ch int, v float32) float32 {
	shadows, midtones, highlights := tones[0], tones[1], tones[2]
	black := func(v, b float32) float32 { return maxF32((v-b)/(1.0-b), 0.0) }
	white := func(v, w float32) float32 { return minF32(v/w, 1.0) }
	v = clampF32(v, 0, 1)
	for _, step := range [3]struct {
		tone    int
		sliders [3]float32
	}{{2, highlights}, {0, shadows}, {1, midtones}} {
		var a [3]float32
		for i := 0; i < 3; i++ {
			a[i] = clampF32(step.sliders[i]/100.0, -1, 1)
		}
		if preserveLuminosity && step.tone != 1 {
			own := a[ch]
			lo, hi := a[0], a[0]
			for i := 1; i < 3; i++ {
				lo = minF32(lo, a[i])
				hi = maxF32(hi, a[i])
			}
			if step.tone == 0 {
				v = black(v, BalanceLevels*(hi-own))
			} else {
				v = white(v, 1.0-BalanceLevels*(own-lo))
			}
			continue
		}
		for src := 0; src < 3; src++ {
			a := clampF32(step.sliders[src]/100.0, -1, 1)
			own := src == ch
			if a == 0.0 || (!preserveLuminosity && !own) {
				continue
			}
			switch {
			case step.tone == 1 && !preserveLuminosity:
				v = powF32(v, powF32(2.0, -a))
			case step.tone == 1 && preserveLuminosity:
				e := a
				if own {
					e = -a
				}
				v = powF32(v, powF32(2.0, e/2.0))
			case step.tone == 0 && !preserveLuminosity && a < 0.0:
				v = powF32(black(v, BalanceLevels*-a), powF32(2.0, -a/2.0))
			case step.tone == 0 && !preserveLuminosity:
				v = powF32(v, powF32(2.0, -a/2.0))
			case step.tone == 2 && !preserveLuminosity && a > 0.0:
				v = powF32(white(v, 1.0-BalanceLevels*a), powF32(2.0, -a/2.0))
			case step.tone == 2 && !preserveLuminosity:
				v = powF32(v, powF32(2.0, -a/2.0))
			default:
				// 保亮度 + 阴影/高光：上面那个分支已经整组处理过，逐滑块这一圈不参与。
			}
		}
	}
	return v
}

// ColorBalanceChannel 暴露给真值表与工具层。源:adjust.rs:537-588。
func ColorBalanceChannel(tones [3][3]float32, preserveLuminosity bool, ch int, v float32) float32 {
	return colorBalanceChannel(tones, preserveLuminosity, ch, v)
}

// blackWhiteGray 黑白调整的灰值。
//
// 源:adjust.rs:462-486。它把颜色拆成「灰底 + 次色分量 + 主色分量」三块再加权：
// min 是灰底，mid−min 是次色（黄/青/品红），max−mid 是主色（红/绿/蓝），
// 六枚滑块按 红0/黄1/绿2/青3/蓝4/品红5 索引这两块。
// 主色判据用的是「r≥g 且 r≥b」这种带等号的比较：三通道相等时落 primary=0、
// secondary=1，即纯灰按红色的权重走——灰的权重因此不是任意值，别改索引顺序。
// 最后夹 0..1：权重超 100 或负值会让灰跑到界外。
func blackWhiteGray(c [3]float32, weights *[6]float32) float32 {
	r, g, b := c[0], c[1], c[2]
	mx := maxF32(r, maxF32(g, b))
	mn := minF32(r, minF32(g, b))
	mid := r + g + b - mx - mn
	primary := 4
	switch {
	case r >= g && r >= b:
		primary = 0
	case g >= b:
		primary = 2
	}
	secondary := 5
	switch {
	case b <= r && b <= g:
		secondary = 1
	case r <= g:
		secondary = 3
	}
	v := mn + (mid-mn)*weights[secondary]/100.0 + (mx-mid)*weights[primary]/100.0
	return clampF32(v, 0, 1)
}

// BlackWhiteGray 暴露给真值表。源:adjust.rs:462-486。
func BlackWhiteGray(c [3]float32, weights *[6]float32) float32 { return blackWhiteGray(c, weights) }

// DefaultBlackWhiteWeights 是 Photoshop 出厂的六枚滑块（红/黄/绿/青/蓝/品红）。
// 源里没有 Default 实现，这一组数只出现在 black_white_gray 的文档注（adjust.rs:464-465）
// 和两处测试（adjust.rs:1382、1395）——所以它是抄来的出厂值，不是推出来的。
func DefaultBlackWhiteWeights() [6]float32 { return [6]float32{40, 60, 40, 60, 20, 80} }

// gradientMapOp 渐变映射：按 Rec.601 亮度查一条渐变，整幅换成渐变色。
//
// 源:adjust.rs:200-217。它不走 mapRGB 而是自己循环，因为抖动要按像点位置取 Bayer 相位；
// 索引 i 是像点序号（不是浮点数组下标），所以取 x/y 是 i%w 与 i/w，
// w 用 width().max(1) —— 空缓冲时源里也不除零，那一支只会走到 x=0,y=0。
// 色标「按传入顺序」解释，源不做排序（gradient 的 windows 扫 assumes 升序），
// 所以工具层必须先把色标按位置排好，否则中间段会被跳过——这条是本端口的前置条件。
func gradientMapOp(s *Surface, adj *Adjustment) {
	stops := adj.GradStops
	reverse := adj.GradReverse
	dither := adj.GradDither
	w := s.Width
	if w < 1 {
		w = 1
	}
	x0, y0 := adj.GradOrigin[0], adj.GradOrigin[1]
	n := s.Width * s.Height
	for i := 0; i < n; i++ {
		p := i * ChanNum
		if s.Pix[p+3] <= 0.0 {
			continue
		}
		t := RgbToGray([3]float32{s.Pix[p], s.Pix[p+1], s.Pix[p+2]})
		if reverse {
			t = 1.0 - t
		}
		o := gradient(stops, t)
		if dither {
			d := Bayer4(x0+int32(i%w), y0+int32(i/w)) / 255.0
			for c := 0; c < 3; c++ {
				o[c] = clampF32(o[c]+d, 0, 1)
			}
		}
		s.Pix[p], s.Pix[p+1], s.Pix[p+2] = o[0], o[1], o[2]
	}
}

// gradient 在色标表上取一个颜色：段内线性插值，首末之外取端点色。
//
// 源:adjust.rs:975-992（私有 fn）。空表回 [t,t,t]（等于按亮度铺灰），
// 单元素表恒为该色。位置相等或乱序时 `t <= w[1].0` 会在第一段就命中，
// 且 k 的分母用 `w[1].0 > w[0].0` 守卫（否则 0/0 = NaN 会把颜色洗成 NaN）。
func gradient(stops []GradientMapStop, t float32) [3]float32 {
	if len(stops) == 0 {
		return [3]float32{t, t, t}
	}
	if len(stops) == 1 {
		return stops[0].RGB
	}
	if t <= stops[0].Pos {
		return stops[0].RGB
	}
	for i := 0; i+1 < len(stops); i++ {
		if t <= stops[i+1].Pos {
			k := float32(0)
			if stops[i+1].Pos > stops[i].Pos {
				k = (t - stops[i].Pos) / (stops[i+1].Pos - stops[i].Pos)
			}
			return [3]float32{
				stops[i].RGB[0] + (stops[i+1].RGB[0]-stops[i].RGB[0])*k,
				stops[i].RGB[1] + (stops[i+1].RGB[1]-stops[i].RGB[1])*k,
				stops[i].RGB[2] + (stops[i+1].RGB[2]-stops[i].RGB[2])*k,
			}
		}
	}
	return stops[len(stops)-1].RGB
}

// Gradient 暴露色标插值给真值表。源:adjust.rs:975-992。
func Gradient(stops []GradientMapStop, t float32) [3]float32 { return gradient(stops, t) }
