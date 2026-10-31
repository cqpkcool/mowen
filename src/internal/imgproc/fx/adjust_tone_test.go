// 色阶与曲线的契约用例：整档楼梯、样条表的形状、通道先主记录后的合成顺序、32 位的两条例外。
//
// 判据类别沿用 adjust_test.go 文件头的三分法（A 实测锚点 / B 定义性质 / C 方言钉），
// 每条用例在第一行注明是哪一类。这一族没有逐位真值：表是 4096 点、取值走插值，
// 所以判据写成「落在哪一档」「与哪条参照差多少」，容差都标在断言里。
package fx

import (
	"math"
	"testing"
)

// lv 一条色阶记录的简写（源里五个字段全是 0..1 的分数，这里也按分数给）。
func lv(inBlack, inWhite, gamma, outBlack, outWhite float32) LevelsChannel {
	return LevelsChannel{InBlack: inBlack, InWhite: inWhite, Gamma: gamma, OutBlack: outBlack, OutWhite: outWhite}
}

// grid 第 k 个表点的横坐标，与 curveLut/levelsQ 建表时用的取样位置逐字同源
// （源:adjust.rs:356 的 `k as f32 / (LUT_SIZE-1)`）。
// 测试里的自变量一律由 k 生成，免得拿一个不落在格上的 x 去比表的第 k 格。
func grid(k int) float32 { return float32(k) / float32(LUT_SIZE-1) }

// distinctCount 一张表里取到的不同值个数（逐位比较，量化台阶天然是整数倍，不需要容差）。
// 用来判「档数有没有往下传」：整行扫描比单点比较抗巧合。
func distinctCount(table []float32) int {
	seen := make(map[float32]bool, len(table))
	for _, v := range table {
		seen[v] = true
	}
	return len(seen)
}

// TestLevelsQStaircase 整档楼梯：44..214 的输入区间把 45,46,47,48 折成 2,3,5,6 档。
// 判据类别：A（源 adjust.rs:807-811 的文档注，实测语料 psd-tools levels_grayscale）。
//
// 这四档是「先 round 输入、再把拉伸结果 (+0.5+1e-3).floor 回整档」两件事一起产生的：
// 拉伸值本身是 1.5, 3, 4.5, 6，所以 45 与 47 那两格正好卡在 tie 上——
// 那枚 1e-3 反 tie 余量被删掉时，float32 的 1.4999998 会被 floor 成 1、4.4999998 成 4。
func TestLevelsQStaircase(t *testing.T) {
	ch := lv(44.0/255.0, 214.0/255.0, 1.0, 0, 1)
	for in, want := range map[float32]float32{45: 2, 46: 3, 47: 5, 48: 6} {
		got := roundF32(LevelsQ(&ch, in/255.0, 255.0) * 255.0)
		if got != want {
			t.Errorf("%v 档应当落在 %v 档，得到 %v", in, want, got)
		}
	}
	// 同一条记录不量化时就是原始拉伸值：45 档给 1.5，证明上面那四档来自楼梯而不是区间斜率。
	if got := Levels(&ch, 45.0/255.0) * 255.0; math.Abs(float64(got)-1.5) > 1e-3 {
		t.Errorf("不量化时 45 档应当是 1.5，得到 %v", got)
	}
	// 输入先 round 到整档，才进楼梯：45.6 档 round 成 46，于是走 46 那一级得 3；
	// 少了这一次 round，45.6 的拉伸值是 2.4，加余量后 floor 成 2。
	if got := roundF32(LevelsQ(&ch, 45.6/255.0, 255.0) * 255.0); got != 3 {
		t.Errorf("45.6 档应当先 round 到 46 再走楼梯（得 3），得到 %v", got)
	}
	// quantum<1 或 NaN/无穷都走「不量化」那一支（源:adjust.rs:814 的 filter）。
	for _, q := range []float32{0, 0.5, float32(math.NaN()), float32(math.Inf(1))} {
		if got, want := LevelsQ(&ch, 0.4, q), Levels(&ch, 0.4); got != want {
			t.Errorf("quantum=%v 应当落进不量化分支：%v vs %v", q, got, want)
		}
	}
}

// TestLevelsShadowToe gamma>1 的软暗部下趾：初速被箍到 0.93·2^γ，而不是纯幂的无穷斜率。
// 判据类别：A（源 adjust.rs:823-834 的注：「initial slope ≈ 2^gamma，在真应用上验过」，
// 0.93 与 p=10 是在 levels_grayscale 与 0..255 斜坡上拟合的）。
func TestLevelsShadowToe(t *testing.T) {
	g := float32(2.0)
	ch := lv(0, 1, g, 0, 1)
	u := float32(0.001)
	got := Levels(&ch, u)
	line := float32(0.93) * float32(math.Pow(2.0, float64(g))) * u // 0.00372
	if math.Abs(float64(got-line)) > 1e-6 {
		t.Errorf("暗部应当贴着 0.93·2^γ·u=%v，得到 %v", line, got)
	}
	// 软最小值恒在两者之下，且不低于 min·2^(-1/p)=min·0.933（p 范数的定义性质）。
	power := float32(math.Pow(float64(u), 1.0/float64(g)))
	if got > line || got < line*0.933 {
		t.Errorf("软最小越界：got=%v line=%v power=%v", got, line, power)
	}
	// gamma<=1 那一支没有下趾：纯幂，逐点等于 u^(1/g)。
	ch2 := lv(0, 1, 0.5, 0, 1)
	for _, u := range []float32{0, 0.01, 0.25, 0.5, 1} {
		want := float32(math.Pow(float64(u), 2.0))
		if got := Levels(&ch2, u); math.Abs(float64(got-want)) > 1e-6 {
			t.Errorf("gamma 0.5 应当是 u^2，u=%v 得到 %v 期望 %v", u, got, want)
		}
	}
	// 输出重映射在最后：OutBlack/OutWhite 把结果线性铺到那段。
	ch3 := lv(0, 1, 1.0, 0.25, 0.75)
	if got := Levels(&ch3, 0.0); math.Abs(float64(got)-0.25) > 1e-6 {
		t.Errorf("输入 0 应当落在输出黑场 0.25，得到 %v", got)
	}
	if got := Levels(&ch3, 1.0); math.Abs(float64(got)-0.75) > 1e-6 {
		t.Errorf("输入 1 应当落在输出白场 0.75，得到 %v", got)
	}
}

// TestLevelsGammaFloorAndSpanEpsilon 伽马下限 0.01 与输入区间的 1e-6 地板。
// 判据类别：C（源 adjust.rs:813 的 range.max(1e-6)、adjust.rs:821 的 gamma.max(0.01)）。
// 两处都是「传进来一个退化值就会除零/产生 NaN」的地板，但源选择饱和而不是报错。
func TestLevelsGammaFloorAndSpanEpsilon(t *testing.T) {
	// gamma=0 → 夹成 0.01 → 幂 1/0.01=100，中间调塌向黑。
	// 判据是「比任何可用的滑块值都小、但严格大于 0」：0.5^100=7.89e-31。
	// 三条分岔都能被它分开——没有地板时是 0.5^0=1，地板 0.1 时是 9.77e-4，地板 0.01 才落进 1e-6 以下。
	// 断言不写「等于 0」：那条会把「clampF32 放行 NaN」和「powf 下溢成 0」都当成通过。
	ch := lv(0, 1, 0, 0, 1)
	if got := Levels(&ch, 0.5); math.IsNaN(float64(got)) || !(got > 0 && got < 1e-6) {
		t.Errorf("gamma 0 应当把 0.5 压到 1e-6 之下且不为 0（幂 100），得到 %v", got)
	}
	// 入白==入黑：区间被夹成 1e-6，任何输入都不越界、不 NaN。
	deg := lv(0.5, 0.5, 1, 0, 1)
	for _, v := range []float32{0, 0.4, 0.5, 0.6, 1} {
		if got := Levels(&deg, v); math.IsNaN(float64(got)) || got < 0 || got > 1 {
			t.Errorf("退化区间在 v=%v 处给出 %v", v, got)
		}
	}
	// 反向区间（入白<入黑）也走同一条地板：span=1e-6，夹断之后要么 0 要么 1。
	rev := lv(0.8, 0.2, 1, 0, 1)
	if got := Levels(&rev, 0.9); got != 1 {
		t.Errorf("v=0.9 在反向区间上应当夹到 1，得到 %v", got)
	}
	if got := Levels(&rev, 0.1); got != 0 {
		t.Errorf("v=0.1 在反向区间上应当夹到 0，得到 %v", got)
	}
}

// TestLevelsFloatNoClip 32 位文档的色阶：不夹输入、不夹输出，gamma 绕黑场镜像。
// 判据类别：A（源 adjust.rs:843-851 的注：rgb32/gray32 levels.psd 在 0.5/255 内，
// 夹断版本差 10/255）+ B（超亮样点是浮点文档的真实内容，夹一次就把高光切平）。
func TestLevelsFloatNoClip(t *testing.T) {
	ch := lv(0, 1, 1, 0, 1)
	if got := LevelsFloat(&ch, 1.5); got != 1.5 {
		t.Errorf("1.5 的超亮样点不该被夹，得到 %v", got)
	}
	if got := LevelsFloat(&ch, -0.5); got != -0.5 {
		t.Errorf("负的欠曝样点不该被夹，得到 %v", got)
	}
	// gamma 镜像：−0.5 在 gamma 2 下是 −√0.5 而不是 NaN。
	g2 := lv(0, 1, 2, 0, 1)
	if got := LevelsFloat(&g2, -0.5); math.Abs(float64(got)+0.70710678) > 1e-5 {
		t.Errorf("负半轴应当是 −0.5^0.5=−0.70711，得到 %v", got)
	}
	if got := LevelsFloat(&g2, 0.25); math.Abs(float64(got)-0.5) > 1e-6 {
		t.Errorf("正半轴应当是 0.25^0.5=0.5，得到 %v", got)
	}
	// 黑场是镜像的中心：InBlack=0.5、InWhite=1 ⇒ 拉伸值 (v−0.5)/0.5，
	// 0.875 与 0.125 落在 ±0.75，gamma 2 的开方给 ±√0.75=±0.8660254。
	// （中心不是 0.5 而是黑场本身，这正是源用 signum·|t|^p 而不是 clamp 的缘由。）
	mb := lv(0.5, 1.0, 2, 0, 1)
	hi, lo := LevelsFloat(&mb, 0.875), LevelsFloat(&mb, 0.125)
	if math.Abs(float64(hi)-0.8660254) > 1e-5 || math.Abs(float64(lo)+0.8660254) > 1e-5 {
		t.Errorf("绕黑场不对称：期望 ±0.8660254，得到 %v 与 %v", hi, lo)
	}
	// 输出场把结果线性铺开，但不夹（OutWhite<1 时超亮样点照样越出 OutWhite）。
	out := lv(0, 1, 1, 0, 0.5)
	if got := LevelsFloat(&out, 2.0); got != 1.0 {
		t.Errorf("2.0 铺到 0..0.5 应当得 1.0 而不是夹在 0.5，得到 %v", got)
	}
}

// TestLevelsFloatPreservesOutOfRange 32 位色阶走公式直算，表路径的夹断碰不到它。
// 判据类别：B（源 adjust.rs:135-147 的那条 if depth==F32 分支，注释原话是
// 「A 0..1 lookup table cannot represent signed, unbounded float samples」）。
func TestLevelsFloatPreservesOutOfRange(t *testing.T) {
	s := New(1, 1)
	s.Pix[0], s.Pix[1], s.Pix[2], s.Pix[3] = 1.5, -0.25, 0.5, 1
	adj := &Adjustment{Kind: AdjustLevels,
		ChannelLevels: [3]LevelsChannel{lv(0.2, 1, 1, 0, 1), lv(0.2, 1, 1, 0, 1), lv(0.2, 1, 1, 0, 1)},
		MasterLevels:  DefaultLevelsChannel()}
	Adjust(s, adj, Tone{Transfer: TransferGamma(1), Bits: 32})
	// 1.5 → (1.5−0.2)/0.8 = 1.625（查表路径会把它夹成 1）。
	if math.Abs(float64(s.Pix[0])-1.625) > 1e-5 {
		t.Errorf("超亮样点被表路径夹掉了：期望 1.625，得到 %v", s.Pix[0])
	}
	// −0.25 → (−0.25−0.2)/0.8 = −0.5625（源保留负值，不夹 0）。
	if math.Abs(float64(s.Pix[1])+0.5625) > 1e-5 {
		t.Errorf("欠曝样点被夹成 0：期望 −0.5625，得到 %v", s.Pix[1])
	}
	if math.Abs(float64(s.Pix[2])-0.375) > 1e-5 {
		t.Errorf("0.5 → 0.375，得到 %v", s.Pix[2])
	}
	// 全出厂时整条跳过：连 powf 的末位都不该动到样点。
	s2 := New(1, 1)
	s2.Pix[0], s2.Pix[1], s2.Pix[2], s2.Pix[3] = 0.3, 0.3, 0.3, 1
	Adjust(s2, &Adjustment{Kind: AdjustLevels,
		ChannelLevels: [3]LevelsChannel{DefaultLevelsChannel(), DefaultLevelsChannel(), DefaultLevelsChannel()},
		MasterLevels:  DefaultLevelsChannel()}, Tone{Transfer: TransferGamma(1), Bits: 32})
	if s2.Pix[0] != 0.3 {
		t.Errorf("出厂色阶不该重算，得到 %v", s2.Pix[0])
	}
}

// TestCurveLutShapes 样条表的五个形状性质：两点直线、共线仍是直线、界外恒值、界内过冲、少于两点恒等。
// 判据类别：B（源 adjust.rs:886-938 的注把这几条逐个写死了：自然三次样条、允许过冲、
// 首末节点外取常数、n==2 退化成直线、节点不足两条是恒等表）。
func TestCurveLutShapes(t *testing.T) {
	// 两点 (0,0)-(1,1)：m2 全 0，样条逐点等于恒等表。
	ident := CurveLut([]CurvePoint{{0, 0}, {1, 1}})
	for _, k := range []int{0, 1, 1024, 2047, 4094, 4095} {
		if ident[k] != grid(k) {
			t.Errorf("两点直线在第 %d 格不是恒等：%v vs %v", k, ident[k], grid(k))
		}
	}
	// 三点共线：三对角右端项 r 全为 0 ⇒ m2 全 0 ⇒ 仍然精确是直线。
	col := CurveLut([]CurvePoint{{0, 0}, {0.5, 0.5}, {1, 1}})
	for _, k := range []int{0, 700, 2000, 3900, 4095} {
		if math.Abs(float64(col[k])-float64(grid(k))) > 1e-6 {
			t.Errorf("共线三点在第 %d 格弯了：%v", k, col[k])
		}
	}
	// 首末节点之外取常数（不外推）：0.25 之前恒为 0.6，0.75 之后恒为 0.9。
	seg := CurveLut([]CurvePoint{{0.25, 0.6}, {0.75, 0.9}})
	for _, k := range []int{0, 100, 500, 1023} {
		if seg[k] != 0.6 {
			t.Errorf("第 %d 格（x=%v）在首节点之左，应当恒为 0.6，得到 %v", k, grid(k), seg[k])
		}
	}
	for _, k := range []int{3073, 3500, 4094, 4095} {
		if seg[k] != 0.9 {
			t.Errorf("第 %d 格（x=%v）在末节点之右，应当恒为 0.9，得到 %v", k, grid(k), seg[k])
		}
	}
	// 节点值本身必须被插中：样条与折线在格点上都等于 y。
	if math.Abs(float64(seg[1024])-0.6) > 1e-3 || math.Abs(float64(seg[3071])-0.9) > 1e-3 {
		t.Errorf("节点没有被插中：%v %v", seg[1024], seg[3071])
	}
	// 样条不是折线：同样三点，铅笔给的是直线段，两者在段中必须分开（三段非共线的三次样条不可能是折线）。
	pts := []CurvePoint{{0, 0}, {0.5, 0.8}, {1, 1}}
	spl, pen := CurveLutMode(pts, false), CurveLutMode(pts, true)
	maxDiff := float32(0)
	for k := 0; k < LUT_SIZE; k++ {
		if d := absF32(spl[k] - pen[k]); d > maxDiff {
			maxDiff = d
		}
	}
	if maxDiff < 1e-3 {
		t.Errorf("样条与折线没分开（最大差 %v）——curve_lut 退化成折线了", maxDiff)
	}
	// 界外节点值被夹：两点的 (0,−0.5)-(1,1.5) 在端点上就夹成 0 与 1。
	cl := CurveLut([]CurvePoint{{0, -0.5}, {1, 1.5}})
	if cl[0] != 0 || cl[LUT_SIZE-1] != 1 {
		t.Errorf("节点夹断没生效：%v %v", cl[0], cl[LUT_SIZE-1])
	}
	for k := 0; k < LUT_SIZE; k++ {
		if cl[k] < 0 || cl[k] > 1 {
			t.Fatalf("表点越界：第 %d 格 %v", k, cl[k])
		}
	}
	// 少于两点（含去重后只剩一点）是恒等表。
	for _, p := range [][]CurvePoint{nil, {{0.3, 0.7}}} {
		tt := CurveLut(p)
		if tt[1000] != grid(1000) || tt[4095] != 1 {
			t.Errorf("节点不足两条时应当是恒等表，得到 %v", tt[:3])
		}
	}
	// 节点乱序输入要排序：把中间节点写在最前面，表必须与升序写法逐格相同。
	unsorted := CurveLut([]CurvePoint{{1, 1}, {0, 0}, {0.5, 0.8}})
	for k := 0; k < LUT_SIZE; k++ {
		if unsorted[k] != spl[k] {
			t.Fatalf("排序没有生效：第 %d 格 %v vs %v", k, unsorted[k], spl[k])
		}
	}
}

// TestCurveLutKnotDedupEpsilon 节点去重的 1e-6 地板：贴得过近的节点丢掉而不是把样条炸开。
// 判据类别：C（源 adjust.rs:892 的 dedup_by(|a,b| (a.0-b.0).abs() < 1e-6)）。
// 留着那一枚 1e-7 的节点，h=x1−x0 会变成 1e-7，(a³−a)·m2·h²/6 那一项的量级就不再受控。
func TestCurveLutKnotDedupEpsilon(t *testing.T) {
	near := CurveLut([]CurvePoint{{0, 0}, {1e-7, 0.5}, {1, 1}})
	linear := CurveLut([]CurvePoint{{0, 0}, {1, 1}})
	for _, k := range []int{10, 500, 2000, 4000} {
		if math.Abs(float64(near[k])-float64(linear[k])) > 1e-6 {
			t.Errorf("第 %d 格：贴在一起的节点没有被丢掉（%v vs %v）", k, near[k], linear[k])
		}
	}
	// 比较基准随「最近保留的那枚」前进（Rust 的 dedup_by 语义）：
	// 三枚间距 0.5e-6 的节点只丢第二枚，第三枚与第一枚差 1e-6，不丢。
	if got := dedupKnots([][2]float32{{0, 0}, {0.5e-6, 0.5}, {1.0e-6, 0.9}}, 1e-6); len(got) != 2 {
		t.Errorf("去重的比较基准应当前移，得到 %d 条节点：%v", len(got), got)
	}
}

// TestCurveMapLutPencil 铅笔表：折线段、非有限节点被滤掉、无节点时恒等、段号单调前进。
// 判据类别：B（源 adjust.rs:853-884）+ C（filter(|p| p.input.is_finite() && p.output.is_finite())：
// 256 档铅笔表里坏一档不该让整张表成语法错误）。
func TestCurveMapLutPencil(t *testing.T) {
	pen := CurveLutMode([]CurvePoint{{0, 0}, {0.5, 1}, {1, 0}}, true)
	// 段中点：折线在 x=0.25 给 0.5（样条在这里会过冲，两者必须不同——上面那格已从反面证过）。
	// 取落在格上的 x：k=1023 → 0.24987546 → 折线值 = 2x = 0.49975092。
	if got, want := pen[1023], 2*float64(grid(1023)); math.Abs(float64(got)-want) > 1e-6 {
		t.Errorf("铅笔段中点应当落在折线上：%v vs %v", got, want)
	}
	// 界外恒值。
	if pen[0] != 0 {
		t.Errorf("x=0 处应当取首节点 0，得到 %v", pen[0])
	}
	// 非有限节点被滤掉：剩下的两条仍是有限点，表照常是折线，不产生 NaN。
	dirty := CurveLutMode([]CurvePoint{{0, 0}, {float32(math.NaN()), 0.5}, {1, 1}, {float32(math.Inf(1)), 0.2}}, true)
	for _, k := range []int{0, 1024, 2048, 4095} {
		if math.IsNaN(float64(dirty[k])) {
			t.Errorf("第 %d 格是 NaN——非有限节点没有被滤掉", k)
		}
	}
	if dirty[2048] < 0.49 || dirty[2048] > 0.51 {
		t.Errorf("滤掉坏节点后应当仍是 (0,0)-(1,1) 的直线，第 2048 格得到 %v", dirty[2048])
	}
	// 全被滤光 ⇒ 恒等表（源里那条 else 分支）。
	allBad := CurveLutMode([]CurvePoint{{float32(math.NaN()), 0.5}}, true)
	if allBad[1234] != grid(1234) {
		t.Errorf("没有可用节点时应当是恒等表，得到 %v", allBad[1234])
	}
	// 单节点 ⇒ 首==末 ⇒ 恒为该值。
	one := CurveLutMode([]CurvePoint{{0.5, 0.25}}, true)
	for _, k := range []int{0, 2048, 4095} {
		if one[k] != 0.25 {
			t.Errorf("单节点应当铺成常数 0.25，第 %d 格得到 %v", k, one[k])
		}
	}
}

// TestLutInterpNoExtrapolation 查表是插值不是外推：界外拿端点，界内线性。
// 判据类别：B（源 adjust.rs:655-662 先 clamp 再取样）。
func TestLutInterpNoExtrapolation(t *testing.T) {
	tab := []float32{0, 0.5, 1} // 恒等表：n=2，取样位置 v*2
	if got := lut(tab, 0.25); got != 0.25 {
		t.Errorf("0.25 应当插到 0.25，得到 %v", got)
	}
	if got := lut(tab, -0.2); got != 0 {
		t.Errorf("负输入应当拿表首，得到 %v", got)
	}
	if got := lut(tab, 1.5); got != 1 {
		t.Errorf("越上界的输入应当拿表末，得到 %v", got)
	}
	// 一条全 0 的表 + 一段陡坡：中间格取线性中点。
	ramp := []float32{0, 1}
	if got := lut(ramp, 0.375); got != 0.375 {
		t.Errorf("两点表应当是 v→v·1 的直线，得到 %v", got)
	}
	// NaN 输入：clampF32 放行 NaN，于是整个结果是 NaN（方言钉：这条与 Go 的 math.Max 不同）。
	if got := lut(tab, float32(math.NaN())); !math.IsNaN(float64(got)) {
		t.Errorf("NaN 输入应当传出 NaN，得到 %v", got)
	}
}

// TestToneLutsChannelThenMaster 表的合成顺序：每通道自己的记录先，主记录后。
// 判据类别：A（源 adjust.rs:345-348 的注：「each channel's record first, then the master,
// as Photoshop does」，语料 psd-tools levels_rgb.psd 与 curves_rgb.psd）。
//
// 选一对不交换的记录：色阶通道把 0..0.5 压黑、主记录把 0..0.5 之外切掉，
// 顺序反了结果会从 0.4 变成 1.0，差得肉眼可见。
func TestToneLutsChannelThenMaster(t *testing.T) {
	adj := &Adjustment{Kind: AdjustLevels,
		ChannelLevels: [3]LevelsChannel{lv(0.5, 1, 1, 0, 1), DefaultLevelsChannel(), DefaultLevelsChannel()},
		MasterLevels:  lv(0, 0.5, 1, 0, 1)}
	luts := ToneLuts(adj)
	if got := lut(luts[0], 0.6); math.Abs(float64(got)-0.4) > 1e-4 {
		t.Errorf("红通道 0.6 应当先过后得到 0.4，得到 %v（等于 1 就是顺序反了）", got)
	}
	// 出厂通道不是「跳过」而是「恒等输入再过主记录」：源里 row() 对四条通道一律套 master，
	// 所以未编辑的通道同样被主记录切掉 0.5 以上（0.37 → 0.37/0.5 = 0.74）。
	// 这一条是「主记录管全局」的直接后果：把它当成恒等表就会漏掉主色阶。
	if got := lut(luts[1], 0.37); math.Abs(float64(got)-0.74) > 1e-4 {
		t.Errorf("出厂通道也该过主记录：期望 0.74，得到 %v", got)
	}
	// 第四行（CMYK 黑版）同样是 master(默认记录(x))，本端口不读它，但形状要一起受主记录约束。
	for k := 0; k < LUT_SIZE; k += 511 {
		want := clampF32(2.0*grid(k), 0, 1)
		if math.Abs(float64(luts[3][k])-float64(want)) > 1e-4 {
			t.Fatalf("第四行应当是主记录作用在恒等输入上（2x 夹 0..1），第 %d 格 %v 期望 %v", k, luts[3][k], want)
		}
	}
	// 主记录出厂时第四行才是纯恒等表（源里那条 black 走的是 Default 记录）。
	def := ToneLuts(&Adjustment{Kind: AdjustLevels, MasterLevels: DefaultLevelsChannel(),
		ChannelLevels: [3]LevelsChannel{DefaultLevelsChannel(), DefaultLevelsChannel(), DefaultLevelsChannel()}})
	if v := def[3][700]; math.Abs(float64(v-grid(700))) > 1e-6 {
		t.Errorf("出厂主记录的第四行该是恒等表，得到 %v", v)
	}
	// 曲线族同理：铅笔表保证是折线，才敢用直线段算期望值。
	// 通道 (0,0)-(1,0.5) 折半，主 (0,0)-(0.5,1)-(1,1)：0.8 → 0.4 → 0.8；反序是 1 → 0.5。
	cadj := &Adjustment{Kind: AdjustCurves, Pencil: true,
		ChannelCurves: [3][]CurvePoint{{{0, 0}, {1, 0.5}}, nil, nil},
		MasterCurve:   []CurvePoint{{0, 0}, {0.5, 1}, {1, 1}}}
	cl := ToneLuts(cadj)
	if got := lut(cl[0], 0.8); math.Abs(float64(got)-0.8) > 1e-3 {
		t.Errorf("曲线通道先主记录后应当得 0.8，得到 %v（0.5 就是顺序反了）", got)
	}
	// 非色阶/曲线种类：四行都是恒等表（源里那条 `_ =>`）。
	oinv := ToneLuts(&Adjustment{Kind: AdjustInvert})
	for r := 0; r < 4; r++ {
		if oinv[r][1024] != grid(1024) {
			t.Errorf("第 %d 行不该是恒等表之外的任何东西：%v", r, oinv[r][1024])
		}
	}
}

// TestFloatToneIdentityBypass 32 位曲线的透传：未编辑的通道原样保留界外样点。
// 判据类别：B（源 adjust.rs:334-343 + 135-147 的注：查表会把 0..1 之外的样点夹回来，
// 那等于把 HDR 的高光削平；编辑过的曲线仍走表，直到超范围外推有真值为止）。
func TestFloatToneIdentityBypass(t *testing.T) {
	tone := Tone{Transfer: TransferGamma(1), Bits: 32}
	s := onePx([3]float32{1.5, 1.5, 1.5})
	adj := &Adjustment{Kind: AdjustCurves,
		MasterCurve:   []CurvePoint{{0, 0}, {1, 1}},
		ChannelCurves: [3][]CurvePoint{{}, {}, {}}}
	Adjust(s, adj, tone)
	if s.Pix[0] != 1.5 {
		t.Errorf("出厂曲线应当透传超亮样点，得到 %v", s.Pix[0])
	}
	// 主记录一旦编辑，三条通道全部走表 ⇒ 1.5 被夹成 1。
	s2 := onePx([3]float32{1.5, 1.5, 1.5})
	adj2 := &Adjustment{Kind: AdjustCurves,
		MasterCurve:   []CurvePoint{{0, 0}, {1, 1}, {0.5, 0.6}},
		ChannelCurves: [3][]CurvePoint{{}, {}, {}}}
	Adjust(s2, adj2, tone)
	if s2.Pix[0] != 1 {
		t.Errorf("编辑过的主曲线应当把超亮样点夹回 1，得到 %v", s2.Pix[0])
	}
	// 只有红通道被编辑 ⇒ 只有它走表，另两条仍透传（逐通道的布尔，不是一刀切）。
	s3 := onePx([3]float32{1.5, 1.5, 1.5})
	adj3 := &Adjustment{Kind: AdjustCurves,
		MasterCurve:   []CurvePoint{{0, 0}, {1, 1}},
		ChannelCurves: [3][]CurvePoint{{{0, 0}, {1, 1}, {0.5, 0.6}}, {}, {}}}
	Adjust(s3, adj3, tone)
	if s3.Pix[0] != 1 || s3.Pix[1] != 1.5 || s3.Pix[2] != 1.5 {
		t.Errorf("逐通道透传错了：%v", s3.Pix[:3])
	}
	// 三个共线节点算「已编辑」（源:is_identity_curve 只认两条端点），
	// 于是 8 位以外的路也重算表——这条区别是 32 位透传判据的形状。
	if IsIdentityCurve([]CurvePoint{{0, 0}, {0.5, 0.5}, {1, 1}}) {
		t.Errorf("三点共线被当成恒等，透传判据放宽了")
	}
	if !IsIdentityCurve([]CurvePoint{{0, 0}, {1, 1}}) || !IsIdentityCurve(nil) || !IsIdentityCurve([]CurvePoint{{0.2, 0.9}}) {
		t.Errorf("恒等曲线的取值域不对")
	}
	// 8 位文档没有透传这一说：同样出厂的曲线也走表。
	if got := floatToneIdentity(&Adjustment{Kind: AdjustCurves}, ToneSrgb8()); got != [3]bool{false, false, false} {
		t.Errorf("非浮点文档不该有透传通道：%v", got)
	}
}

// TestToneLutsDepthQuantum 表的位深刻度：8 位用 255 档楼梯、16 位用 32768 档、32 位色阶走公式。
// 判据类别：A（源 compose/lib.rs:608-614 的 adjustment_quantum，16 位是 32768 不是 65535）
// + B（源 adjust.rs:373-385 的那条 match 只在 Levels∧F32 时改路）。
func TestToneLutsDepthQuantum(t *testing.T) {
	if AdjustmentQuantum(8) != 255 || AdjustmentQuantum(16) != 32768 || AdjustmentQuantum(32) != 0 {
		t.Errorf("档数刻度被改动：%v %v %v", AdjustmentQuantum(8), AdjustmentQuantum(16), AdjustmentQuantum(32))
	}
	if ToneSrgb8().Quantum() != 255 || (Tone{Transfer: TransferSrgb, Bits: 16}).Quantum() != 32768 {
		t.Errorf("Tone.Quantum 与档数表不一致")
	}
	ch := lv(44.0 / 255.0, 214.0 / 255.0, 1, 0, 1)
	// 三条通道显式填出厂值：LevelsChannel{} 的零值不是出厂值（InWhite=0 会让区间塌成 1e-6、
	// 输出场塌成 0，再叠上 gamma!=1 的幂分支就出 Inf·0=NaN）。
	dflt := [3]LevelsChannel{DefaultLevelsChannel(), DefaultLevelsChannel(), DefaultLevelsChannel()}
	adj := &Adjustment{Kind: AdjustLevels, MasterLevels: ch, ChannelLevels: dflt}
	// 8 位：表是楼梯，所以整格取样点全部落在 1/255 的整数倍上。
	eight := toneLutsDepth(adj, ToneSrgb8())
	for _, k := range []int{0, 111, 555, 2048, 4095} {
		v := eight[0][k] * 255.0
		if math.Abs(float64(v-roundF32(v))) > 1e-3 {
			t.Errorf("8 位的表第 %d 格不在整档上：%v", k, eight[0][k])
		}
	}
	// 16 位：同一格落在 1/32768 的整数倍上。
	sixteen := toneLutsDepth(adj, Tone{Transfer: TransferSrgb, Bits: 16})
	v16 := sixteen[0][2048] * 32768.0
	if math.Abs(float64(v16-roundF32(v16))) > 1e-3 {
		t.Errorf("16 位的表第 2048 格不在 32768 档上：%v", sixteen[0][2048])
	}
	// 档数往下传的真正判据是「整行取到的不同值个数」：8 位不超过 256 级，16 位远超。
	// 单点比较会在两档恰好重合的格点上假绿，所以这里数的是整行。
	if n := distinctCount(eight[0]); n > 256 {
		t.Errorf("8 位的表只有 %d 级不同的值，楼梯没生效", n)
	}
	if n := distinctCount(sixteen[0]); n <= 256 {
		t.Errorf("16 位的表应当细于 256 级，只有 %d 级——档数没往下传", n)
	}
	// 不量化（ToneLuts 的入口）：出厂通道只剩主记录的线性拉伸，值落在两档之间。
	plain := ToneLuts(adj)
	want := (grid(2048) - 44.0/255.0) / ((214.0 - 44.0) / 255.0)
	if got := plain[0][2048]; math.Abs(float64(got-want)) > 1e-4 {
		t.Errorf("不量化的表应当是主记录的线性拉伸 %v，得到 %v", want, got)
	}
	if v := plain[0][2048] * 255.0; math.Abs(float64(v-roundF32(v))) < 1e-3 {
		t.Errorf("ToneLuts 不该带楼梯（%v 落在整档上）", v)
	}
	// 32 位色阶：表按 levels_float 采样后再夹 0..1（源 adjust.rs:373-385 明确 clamp 给「表的使用方」，
	// 真正渲染走公式直算，见 TestLevelsFloatPreservesOutOfRange）。
	f := lv(0, 0.5, 1, 0, 1)
	fadj := &Adjustment{Kind: AdjustLevels, MasterLevels: f, ChannelLevels: dflt}
	d := toneLutsDepth(fadj, Tone{Transfer: TransferGamma(1), Bits: 32})
	if d[0][LUT_SIZE-1] != 1 {
		t.Errorf("32 位的表末格应当被夹回 1，得到 %v", d[0][LUT_SIZE-1])
	}
	if d[0][2048] < 0 || d[0][2048] > 1 {
		t.Errorf("32 位的表越界：%v", d[0][2048])
	}
	if d[3][700] != grid(700) {
		t.Errorf("32 位的第四行应当是恒等表，得到 %v", d[3][700])
	}
}
