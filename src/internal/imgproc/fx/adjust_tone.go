// 色阶与曲线：两条共用一条查找表管线的调色族。
//
// 为什么先建表再逐像素查：源里 Photoshop 的这两族本来就是「每条通道一张 4096 点的表」，
// 逐像素调公式与查表在数学上等价，但表建一次能复用到整幅图，而且
// 「先各自通道、再主记录」这一层合成只有在表上才表达得干净（源:adjust.rs:345-348 的文档）。
//
// 32 位浮点文档例外：0..1 的表装不下带符号、无上界的样点，所以色阶在那儿按公式直算、
// 曲线在未编辑时原样透传（两条各有源注，见 adjustTone 与 floatToneIdentity）。
//
// 源对照：crates/compose/src/adjust.rs:641-662（LUT 与 lut）、
// 334-385（tone_luts*、float_tone_identity）、803-938（levels_q/levels_float/curve_lut/curve_map_lut）。
package fx

import (
	"math"
)

// LevelsChannel 一条色阶记录，五个值都是 0..1 的分数（界面 0..255 由工具层除以 255）。
// 源:doc/adjust.rs:77-90。
type LevelsChannel struct {
	// InBlack 输入黑场：低于它的样点被夹成 0。
	InBlack float32
	// InWhite 输入白场：高于它的样点被夹成 1。
	InWhite float32
	// Gamma 中间调伽马；>1 提亮暗部（带 Photoshop 那个软下趾），<=1 是纯幂。
	// 派发里夹下限 0.01（源:adjust.rs:821），这里存原值。
	Gamma float32
	// OutBlack 输出黑场：结果重映射的下端。
	OutBlack float32
	// OutWhite 输出白场：结果重映射的上端。
	OutWhite float32
}

// DefaultLevelsChannel 是不动的色阶记录（0→0、1→1、gamma 1）。
// 源:doc/adjust.rs:86-90 的 Default。判「这一条有没有被编辑过」就用它比，
// 比的是逐字段相等，NaN 自己与自己不等，所以带 NaN 的记录会被当作「已编辑」。
func DefaultLevelsChannel() LevelsChannel {
	return LevelsChannel{InBlack: 0, InWhite: 1, Gamma: 1, OutBlack: 0, OutWhite: 1}
}

// levelsQ 按整档楼梯算一条色阶。
//
// 源:adjust.rs:807-841。quantum<=0（或NaN/无穷）时是「不量化」的浮点色阶，
// 走 else 那一支；否则两件事必须照做，它们是 Photoshop 的楼梯而不是精度损失：
//  1. 先把输入 round 到整档（(v*q).round()/q，Rust 的 round 是 half 远离 0）；
//  2. 把输入区间的拉伸结果再 (+0.5+1e-3).floor() 回整档，然后才进中间调幂。
//
// 那枚 1e-3 是反 tie 余量：0..255 上 45,46,47,48 经 44..214 区间拉伸得 1.5,3,4.5,6，
// 少这一线余量 1.5 与 4.5 会因舍入掉到 1 与 4（源注:psd-tools levels_grayscale）。
func levelsQ(ch *LevelsChannel, v float32, quantum float32) float32 {
	span := maxF32(ch.InWhite-ch.InBlack, 1e-6)
	var u float32
	if quantum >= 1.0 && isFiniteF32(quantum) {
		v = roundF32(v*quantum) / quantum
		stretched := clampF32((v-ch.InBlack)/span, 0, 1) * quantum
		u = floorF32(stretched+0.5+1e-3) / quantum
	} else {
		u = clampF32((v-ch.InBlack)/span, 0, 1)
	}
	g := maxF32(ch.Gamma, 0.01)
	var t float32
	if g > 1.0 {
		// 伽马>1 时纯幂 u^(1/g) 在黑点处斜率无穷大，Photoshop 把它箍住，
		// 得到一个初速约 2^gamma 的软暗部下趾。这里用幂曲线与那条直线的软最小值
		//（p-范数）逼近：p 越大越接近硬 min，10.0 是在真值上拟合的（源:adjust.rs:834）。
		power := powF32(u, 1.0/g)
		line := 0.93 * powF32(2.0, g) * u
		if power <= 1e-6 || line <= 1e-6 {
			t = minF32(power, line)
		} else {
			p := float32(10.0)
			t = powF32(powF32(power, -p)+powF32(line, -p), -1.0/p)
		}
	} else {
		t = powF32(u, 1.0/g)
	}
	return ch.OutBlack + t*(ch.OutWhite-ch.OutBlack)
}

// levelsFloat 是 32 位文档里的色阶：既不夹输入也不夹输出，中间调是绕黑场镜像的纯幂。
//
// 源:adjust.rs:843-851。与 levelsQ 的区别都是承重的：
// 浮点文档允许样点在 0..1 之外（那是真的超亮/欠亮光），夹一次就把高光切平了；
// 而 gamma 那里用 signum·|t|^p 而不是 clamp 后的幂，否则负半轴会变成 NaN。
// 这里没有软下趾那一套——源就没有（真值 rgb32/gray32 levels.psd：夹断版本差 10/255）。
func levelsFloat(ch *LevelsChannel, v float32) float32 {
	t := (v - ch.InBlack) / maxF32(ch.InWhite-ch.InBlack, 1e-6)
	if ch.Gamma != 1.0 {
		t = signumF32(t) * powF32(absF32(t), 1.0/maxF32(ch.Gamma, 0.01))
	}
	return ch.OutBlack + t*(ch.OutWhite-ch.OutBlack)
}

// Levels 单个色阶记录的一次取值（浮点、不量化）。源:adjust.rs:803-805。
func Levels(ch *LevelsChannel, v float32) float32 { return levelsQ(ch, v, 0) }

// LevelsQ 暴露整档色阶给真值表用。源:adjust.rs:807-841。
func LevelsQ(ch *LevelsChannel, v float32, quantum float32) float32 { return levelsQ(ch, v, quantum) }

// LevelsFloat 暴露浮点色阶给真值表用。源:adjust.rs:843-851。
func LevelsFloat(ch *LevelsChannel, v float32) float32 { return levelsFloat(ch, v) }

// CurvePoint 曲线的一个节点：输入 0..1 → 输出 0..1（输出可以超出，样条会过冲，取值时才夹）。
// 源:doc/adjust.rs:6-11。
type CurvePoint struct {
	Input, Output float32
}

// IsIdentityCurve 这串节点是不是没动过的 0→0、1→1 直线（或短到不成曲线）。
// 源:doc/adjust.rs:14-20：只有「恰好两个节点且是那两个端点」或「节点少于两个」算恒等。
// 三个共线节点（0,0）(0.5,0.5)(1,1) 在这里返回 false——它画的确实是直线，
// 但 32 位文档的透传判据要的是「没编辑过」，不是「结果恒等」，所以宁可重算。
func IsIdentityCurve(points []CurvePoint) bool {
	if len(points) < 2 {
		return true
	}
	if len(points) == 2 {
		a, b := points[0], points[1]
		return a.Input == 0.0 && a.Output == 0.0 && b.Input == 1.0 && b.Output == 1.0
	}
	return false
}

// curveLut 把节点烘成一条 LUT_SIZE 点的曲线表。
//
// 源:adjust.rs:886-938。曲线是「自然三次样条」：端点二阶导为 0（m2 首末留 0），
// 中间由三对角方程组解出，所以节点之间允许过冲（Photoshop 的曲线也会），过冲值再夹 0..1。
// 两个节点退化成正比例段（n==2 时那个 for 循环一次都不进，m2 全 0，样条式子只剩线性项）。
// 三对角系数 h0/6、(h0+h1)/3、h1/6 与末项的 h*h/6 都是式子形状的一部分，改了就不是同一条曲线。
func curveLut(points []CurvePoint) []float32 {
	pts := make([][2]float32, len(points))
	for i, p := range points {
		pts[i] = [2]float32{p.Input, p.Output}
	}
	sortKnotsAsc(pts)
	pts = dedupKnots(pts, 1e-6)
	out := make([]float32, LUT_SIZE)
	if len(pts) < 2 {
		for k := 0; k < LUT_SIZE; k++ {
			out[k] = float32(k) / float32(LUT_SIZE-1)
		}
		return out
	}
	n := len(pts)
	m2 := make([]float64, n)
	if n > 2 {
		x := make([]float64, n)
		y := make([]float64, n)
		for i := 0; i < n; i++ {
			x[i] = float64(pts[i][0])
			y[i] = float64(pts[i][1])
		}
		c := make([]float64, n)
		d := make([]float64, n)
		for i := 1; i < n-1; i++ {
			h0 := x[i] - x[i-1]
			h1 := x[i+1] - x[i]
			a := h0 / 6.0
			b := (h0 + h1) / 3.0
			cc := h1 / 6.0
			r := (y[i+1]-y[i])/h1 - (y[i]-y[i-1])/h0
			denom := b - a*c[i-1]
			c[i] = cc / denom
			d[i] = (r - a*d[i-1]) / denom
		}
		for i := n - 2; i >= 1; i-- {
			m2[i] = d[i] - c[i]*m2[i+1]
		}
	}
	for k := 0; k < LUT_SIZE; k++ {
		xv := float32(k) / float32(LUT_SIZE-1)
		if xv <= pts[0][0] {
			out[k] = clampF32(pts[0][1], 0, 1)
			continue
		}
		if xv >= pts[n-1][0] {
			out[k] = clampF32(pts[n-1][1], 0, 1)
			continue
		}
		i := n - 2
		for w := 0; w < n-1; w++ {
			if xv <= pts[w+1][0] {
				i = w
				break
			}
		}
		x0, y0 := float64(pts[i][0]), float64(pts[i][1])
		x1, y1 := float64(pts[i+1][0]), float64(pts[i+1][1])
		h := x1 - x0
		t := float64(xv)
		a := (x1 - t) / h
		b := (t - x0) / h
		yy := a*y0 + b*y1 + ((a*a*a-a)*m2[i]+(b*b*b-b)*m2[i+1])*h*h/6.0
		out[k] = clampF32(float32(yy), 0, 1)
	}
	return out
}

// curveMapLut 铅笔曲线的表：节点之间是直线段，不是样条。
//
// 源:adjust.rs:853-884。与 curve_lut 的三处实质差别：
//   - 先把非有限的节点滤掉（铅笔表是 256 个整数档，个别档坏了不该让整张表成语法错误）；
//   - 排序用 total_cmp 而不是 partial_cmp（滤完之后没有 NaN，两者同结果，写法照源）；
//   - 段号 seg 随 k 单调前进（源里 seg 在闭包外），所以是 O(n) 的一次扫描。
//
// 没有节点时是恒等表；单节点时 first==last，取值落在「<=first」那一支，等于常量。
func curveMapLut(points []CurvePoint) []float32 {
	pts := make([][2]float32, 0, len(points))
	for _, p := range points {
		if isFiniteF32(p.Input) && isFiniteF32(p.Output) {
			pts = append(pts, [2]float32{p.Input, p.Output})
		}
	}
	sortKnotsAsc(pts)
	pts = dedupKnots(pts, 1e-6)
	out := make([]float32, LUT_SIZE)
	if len(pts) == 0 {
		for k := 0; k < LUT_SIZE; k++ {
			out[k] = float32(k) / float32(LUT_SIZE-1)
		}
		return out
	}
	first, last := pts[0], pts[len(pts)-1]
	seg := 0
	for k := 0; k < LUT_SIZE; k++ {
		xv := float32(k) / float32(LUT_SIZE-1)
		if xv <= first[0] {
			out[k] = clampF32(first[1], 0, 1)
			continue
		}
		if xv >= last[0] {
			out[k] = clampF32(last[1], 0, 1)
			continue
		}
		for seg+1 < len(pts) && pts[seg+1][0] < xv {
			seg++
		}
		if seg+1 >= len(pts) {
			out[k] = clampF32(last[1], 0, 1)
			continue
		}
		x0, y0 := pts[seg][0], pts[seg][1]
		x1, y1 := pts[seg+1][0], pts[seg+1][1]
		t := float32(0)
		if x1 > x0 {
			t = (xv - x0) / (x1 - x0)
		}
		out[k] = clampF32(y0+(y1-y0)*t, 0, 1)
	}
	return out
}

// CurveLutMode 按「是否铅笔」取一条曲线的表。源:adjust.rs:853-856 的 curve_lut_mode。
func CurveLutMode(points []CurvePoint, pencil bool) []float32 {
	if pencil {
		return curveMapLut(points)
	}
	return curveLut(points)
}

// CurveLut 样条曲线的表（非铅笔）。源:adjust.rs:886-938。
func CurveLut(points []CurvePoint) []float32 { return curveLut(points) }

// dedupKnots 丢掉与前一枚保留节点输入差小于 eps 的节点。
// 源:Rust 的 Vec::dedup_by(|a,b| (a.0-b.0).abs() < eps)——a 是当前元素、b 是最近保留的那枚，
// 所以比较基准会随保留的元素前进（三连等差 0.5eps 的节点只丢第二枚，不丢第三枚）。
func dedupKnots(pts [][2]float32, eps float32) [][2]float32 {
	if len(pts) == 0 {
		return pts
	}
	out := pts[:1]
	for _, p := range pts[1:] {
		last := out[len(out)-1]
		if absF32(p[0]-last[0]) < eps {
			continue
		}
		out = append(out, p)
	}
	return out
}

// toneLuts 出色阶/曲线的四张表：R、G、B 三条通道表在前，主（合成）记录已经叠在里面。
// 源:adjust.rs:345-371 的 tone_luts_q（不量化版本）。
//
// 第四行是 CMYK 的黑版通道；本端口只做 RGB 色调空间，mapRGB 只读前三行，那行从不被消费，
// 但形状要留着——源里的四行数组是 Photoshop 记录的物理个数，缺行会让读表下标错位。
// 注意它和前三行走同一个 row()，所以「出厂」时它恒等、主记录被编辑时它跟着动
// （32 位那条分支例外：那里第四行直接写成恒等表，因为黑版没有浮点公式可算）。
func toneLuts(adj *Adjustment, quantum float32) [4][]float32 {
	ident := func(k int) float32 { return float32(k) / float32(LUT_SIZE-1) }
	switch adj.Kind {
	case AdjustLevels:
		master := &adj.MasterLevels
		row := func(c *LevelsChannel) []float32 {
			out := make([]float32, LUT_SIZE)
			for k := 0; k < LUT_SIZE; k++ {
				x := ident(k)
				out[k] = levelsQ(master, levelsQ(c, x, quantum), quantum)
			}
			return out
		}
		d := DefaultLevelsChannel()
		black := &d
		return [4][]float32{row(&adj.ChannelLevels[0]), row(&adj.ChannelLevels[1]), row(&adj.ChannelLevels[2]), row(black)}
	case AdjustCurves:
		m := CurveLutMode(adj.MasterCurve, adj.Pencil)
		row := func(c []CurvePoint) []float32 {
			lutC := CurveLutMode(c, adj.Pencil)
			out := make([]float32, LUT_SIZE)
			for k := 0; k < LUT_SIZE; k++ {
				out[k] = lut(m, lutC[k])
			}
			return out
		}
		return [4][]float32{row(adj.ChannelCurves[0]), row(adj.ChannelCurves[1]), row(adj.ChannelCurves[2]), row(nil)}
	default:
		var out [4][]float32
		for r := 0; r < 4; r++ {
			t := make([]float32, LUT_SIZE)
			for k := 0; k < LUT_SIZE; k++ {
				t[k] = ident(k)
			}
			out[r] = t
		}
		return out
	}
}

// ToneLuts 给真值表与工具预览用的入口（不量化）。源:adjust.rs:345-348。
func ToneLuts(adj *Adjustment) [4][]float32 { return toneLuts(adj, 0) }

// toneLutsDepth 按位深取表：32 位色阶走 levels_float 采样（结果再夹回 0..1 供查表方用），
// 其余按 adjustment_quantum 的档数走整档楼梯。源:adjust.rs:373-386。
func toneLutsDepth(adj *Adjustment, tone Tone) [4][]float32 {
	if adj.Kind == AdjustLevels && tone.IsFloat() {
		var out [4][]float32
		master := &adj.MasterLevels
		rows := [3]*LevelsChannel{&adj.ChannelLevels[0], &adj.ChannelLevels[1], &adj.ChannelLevels[2]}
		for i := 0; i < 3; i++ {
			t := make([]float32, LUT_SIZE)
			for k := 0; k < LUT_SIZE; k++ {
				x := float32(k) / float32(LUT_SIZE-1)
				t[k] = clampF32(levelsFloat(master, levelsFloat(rows[i], x)), 0, 1)
			}
			out[i] = t
		}
		ident := make([]float32, LUT_SIZE)
		for k := 0; k < LUT_SIZE; k++ {
			ident[k] = float32(k) / float32(LUT_SIZE-1)
		}
		out[3] = ident
		return out
	}
	return toneLuts(adj, tone.Quantum())
}

// floatToneIdentity 标出「32 位文档里可以整条透传」的通道。
// 源:adjust.rs:334-343：只有曲线有这一说（浮点色阶本来就按公式直算，不经表）。
// 未编辑的曲线必须原样保留 0..1 之外的样点——查表会把它们夹回来，
// 那等于把 HDR 的高光削平；编辑过的曲线暂时仍走表，直到超范围外推有真值为止（源注）。
func floatToneIdentity(adj *Adjustment, tone Tone) [3]bool {
	var out [3]bool
	if adj.Kind == AdjustCurves && tone.IsFloat() {
		if IsIdentityCurve(adj.MasterCurve) {
			for i := 0; i < 3; i++ {
				out[i] = IsIdentityCurve(adj.ChannelCurves[i])
			}
		}
	}
	return out
}

// adjustTone 色阶与曲线的派发。源:adjust.rs:135-155。
func adjustTone(s *Surface, adj *Adjustment, tone Tone) {
	if adj.Kind == AdjustLevels && tone.IsFloat() {
		// 源 adjust.rs:135-147：0..1 的表装不下带符号、无上界的浮点样点，直接按公式算，
		// 每通道先算自己的记录，再过主记录。全都没编辑时整个跳过（不重算、不引入 powf 误差）。
		d := DefaultLevelsChannel()
		masterIdent := adj.MasterLevels == d
		var chanIdent [3]bool
		anyEdited := !masterIdent
		for i := 0; i < 3; i++ {
			chanIdent[i] = adj.ChannelLevels[i] == d
			if !chanIdent[i] {
				anyEdited = true
			}
		}
		if !anyEdited {
			return
		}
		master := adj.MasterLevels
		channels := adj.ChannelLevels
		mapRGB(s, func(c [3]float32) [3]float32 {
			var out [3]float32
			for i := 0; i < 3; i++ {
				v := c[i]
				if !chanIdent[i] {
					v = levelsFloat(&channels[i], v)
				}
				if !masterIdent {
					v = levelsFloat(&master, v)
				}
				out[i] = v
			}
			return out
		})
		return
	}
	luts := toneLutsDepth(adj, tone)
	identity := floatToneIdentity(adj, tone)
	mapRGB(s, func(c [3]float32) [3]float32 {
		var out [3]float32
		for i := 0; i < 3; i++ {
			if identity[i] {
				out[i] = c[i]
			} else {
				out[i] = lut(luts[i], c[i])
			}
		}
		return out
	})
}

// isFiniteF32 有限（非 NaN、非 ±Inf）。源:Rust 的 f32::is_finite。
func isFiniteF32(v float32) bool { return !math.IsNaN(float64(v)) && !math.IsInf(float64(v), 0) }
