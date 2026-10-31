// 渐变一族的真值判据：期望值全部来自 Rust oracle，不许由我复述规范。
//
// 真值怎么来的（唯一出处）：
//
//	scratch/psedit/oracle/extract_gradient_oracle.py   # 把 photocraft 的渐变叶子算术按行区间逐字节切片
//	rustc --edition 2021 -O gradient_oracle.rs -o gradient_oracle.exe
//	./gradient_oracle.exe > gradient_values.tsv        # 314 行真值
//
// 切片出来的函数就是被移植的那份实现本身（gradient_units / gradient_layout / gradient_t /
// midpoint_remap / sample_color / sample_opacity / sample_stops / dither / dither_noise），
// 只有两处文本改动：crate 引用换成本文件同名物、Paint::at 的渐变分支搬进 at()。
// 生成物逐字节拷进 fx/testdata/gradient_values.tsv（314 行，sha1 3833ff3f48f6ee76a1a0294243d7452c33a33984），
// 本文件只读那张表。为什么不走 testdata 而是内联：内联就是我手抄，手抄的账面会落后。
//
// 比较一律逐位（Float32bits / Float64bits），不是容差：oracle 打印的是「能原样读回的最短十进制」，
// 所以位相等是唯一正确的尺子，任何一位漂移都会被读到。两侧同为 NaN 算相等——NaN 的载荷位不属于规范。
// 唯一的例外是 gradientUnits 的两个 f64：Go 与 CRT 的 sin/cos 实测差最后 1 ulp，
// 那条例外被单独限定在「angle≠0」的行上，且往下 220 行像素仍是逐位对齐的。
package fx

import (
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
)

// oraclePath 真值表相对测试工作目录的位置。
const oraclePath = "testdata/gradient_values.tsv"

// oracleRows 取某个前缀的全部行（按字段切好的字符串）。
// 一条都没有就 Fatal：前缀写错会让整本 oracle 静默空跑，那比红更糟。
func oracleRows(t *testing.T, prefix string) [][]string {
	t.Helper()
	data, err := os.ReadFile(oraclePath)
	if err != nil {
		t.Fatalf("读 oracle %s: %v", oraclePath, err)
	}
	var out [][]string
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" {
			continue
		}
		cols := strings.Split(line, "\t")
		// 第一个字段全等比较，不用前缀：前缀 "EDGE" 会把 EDGEDUP/EDGE_EMPTY 也捞进来，
		// 那会让「单条色标」那段循环吃到全黑/全白的行，看着像产品算错。
		if cols[0] != prefix {
			continue
		}
		out = append(out, cols)
	}
	if len(out) == 0 {
		t.Fatalf("oracle 里没有 %s 行（表被换过？判据已失效）", prefix)
	}
	return out
}

// f32Of oracle 文本转 f32；非数字直接 Fatal（静默变 0 会放过一整列）。
func f32Of(t *testing.T, s, what string) float32 {
	t.Helper()
	v, err := strconv.ParseFloat(s, 32)
	if err != nil {
		t.Fatalf("%s: oracle 值 %q 读不进 float32: %v", what, s, err)
	}
	return float32(v)
}

// f64Of 同上，float64。
func f64Of(t *testing.T, s, what string) float64 {
	t.Helper()
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		t.Fatalf("%s: oracle 值 %q 读不进 float64: %v", what, s, err)
	}
	return v
}

// i32Of 同上，int32（oracle 里含 i32::MIN/MAX 两行，用来量 uint32 回绕）。
func i32Of(t *testing.T, s, what string) int32 {
	t.Helper()
	v, err := strconv.ParseInt(s, 10, 32)
	if err != nil {
		t.Fatalf("%s: oracle 值 %q 读不进 int32: %v", what, s, err)
	}
	return int32(v)
}

// sameF32 逐位相同？两侧同为 NaN 也算相同。
func sameF32(got float32, want float32) bool {
	if math.IsNaN(float64(want)) || math.IsNaN(float64(got)) {
		return math.IsNaN(float64(got)) && math.IsNaN(float64(want))
	}
	return math.Float32bits(got) == math.Float32bits(want)
}

// tuple2 oracle 的 Rust Debug 元组文本 "(a, b)"。
func tuple2(t *testing.T, s, what string) [2]float32 {
	t.Helper()
	parts := strings.Split(strings.Trim(strings.TrimSpace(s), "()"), ",")
	if len(parts) != 2 {
		t.Fatalf("%s: 元组 %q 不是两项", what, s)
	}
	return [2]float32{f32Of(t, strings.TrimSpace(parts[0]), what), f32Of(t, strings.TrimSpace(parts[1]), what)}
}

// rect4 oracle 的 Rust Debug 四元组文本 "(a, b, c, d)"（渐变帧）。
func rect4(t *testing.T, s, what string) [4]float64 {
	t.Helper()
	parts := strings.Split(strings.Trim(strings.TrimSpace(s), "()"), ",")
	if len(parts) != 4 {
		t.Fatalf("%s: 帧 %q 不是四项", what, s)
	}
	var out [4]float64
	for i, p := range parts {
		out[i] = f64Of(t, strings.TrimSpace(p), what)
	}
	return out
}

// styleOf 变体名到 GradientStyle；名字与源里的枚举逐字对应（crates/doc/src/effects.rs:15-22）。
func styleOf(t *testing.T, s string) GradientStyle {
	t.Helper()
	switch s {
	case "Linear":
		return GradLinear
	case "Radial":
		return GradRadial
	case "Angle":
		return GradAngle
	case "Reflected":
		return GradReflected
	case "Diamond":
		return GradDiamond
	}
	t.Fatalf("未知的 GradientStyle 名 %q", s)
	return GradLinear
}

// TestDitherNoiseMatchesOracle 位置哈希噪声逐位对齐源（crates/color/src/lib.rs:13-22）。
//
// 这九行里有 (i32::MIN, i32::MAX)：乘法的回绕、右移与「取低 16 位」全在这条上被钉住。
// 负坐标那两条钉的是 uint32(x) 的位模式——Go 的 int32→uint32 是同一套位，写错成先取绝对值就红。
func TestDitherNoiseMatchesOracle(t *testing.T) {
	for _, r := range oracleRows(t, "NOISE") {
		x, y := i32Of(t, r[1], "NOISE.x"), i32Of(t, r[2], "NOISE.y")
		want := f32Of(t, r[3], "NOISE")
		if got := ditherNoise(x, y); !sameF32(got, want) {
			t.Errorf("ditherNoise(%d,%d) = %v(%#08x)，oracle %v(%#08x)", x, y, got, math.Float32bits(got), want, math.Float32bits(want))
		}
	}
}

// TestGradientUnitsMatchesOracle (弦长, 对角线长) 对齐 oracle（源:lib.rs:307-315）。
//
// 这里的尺子和别处不一样，而且是量出来的：
//   - 非精确三角函数点允许 ≤2 ulp。Rust 的 sin_cos 在 windows-msvc 上落进 CRT，Go 的 math.Sincos
//     是自己的 fdlibm 移植，两者对同一个 f64 入参差最后 1 位。实测位模式
//     （scratch/psedit/oracle/libm_probe.{rs,go}）：sin(π/4) 3fe6a09e667f3bcd vs ...3bcc、
//     cos(0.5236) ...f74f vs ...f74e、sin(2) ...446 vs ...445。
//     (2,3,7) 的 length 差 2 ulp 而不是 1：那 1 位先被乘 7、再平方，开方后放大了一格——
//     所以这条例外只能按「测出来的传播上界」写，不能按「一次函数调用 1 ulp」写。
//     差的这三行都在 f64 层；往下走到 f32 颜色时被舍入吸收，220 行 PIXEL 仍然逐位相同。
//   - angle 为 0 的行必须逐位相同：sin(0)=0、cos(0)=1 是任何正确舍入实现都得给出的精确值，
//     这里没有 libm 的余地。而 0 恰好是 1e-6 除零守卫与 max(1.0) 地板唯一真正落进结果的地方
//     （(0, 1e9, 1) 的弦长 1e6 就是守卫给的；(0, 0.1, 0.1) 的两个 1 就是地板给的），
//     所以「允许 2 ulp」绝不可能放过把这两条守卫改掉的情形。
func TestGradientUnitsMatchesOracle(t *testing.T) {
	for _, r := range oracleRows(t, "UNITS") {
		a := f64Of(t, r[1], "UNITS.angle")
		w := f64Of(t, r[2], "UNITS.w")
		h := f64Of(t, r[3], "UNITS.h")
		exact := a == 0
		chord, length := gradientUnits(a, w, h)
		for _, c := range []struct {
			name      string
			got, want float64
		}{{"chord", chord, f64Of(t, r[4], "UNITS.chord")}, {"length", length, f64Of(t, r[5], "UNITS.len")}} {
			ulp := ulpsApart(c.got, c.want)
			if ulp == 0 {
				continue
			}
			if exact {
				t.Errorf("gradientUnits(%v,%v,%v) %s = %v，oracle %v：angle 0 的行差 %d ulp，这里必须逐位相同", a, w, h, c.name, c.got, c.want, ulp)
			} else if ulp > 2 {
				t.Errorf("gradientUnits(%v,%v,%v) %s = %v，oracle %v：差 %d ulp，超出 libm 之差放大后的上界", a, w, h, c.name, c.got, c.want, ulp)
			}
		}
	}
}

// ulpsApart 两个有限 f64 之间隔了几个 ulp（按位模式距离）；异号或任一侧非有限给一个极大值。
//
// 只用来把「平台 libm 的最后一位」和「真的算错了」分开，不是通用比较器。
func ulpsApart(a, b float64) int64 {
	bitsA, bitsB := math.Float64bits(a), math.Float64bits(b)
	if bitsA == bitsB {
		return 0
	}
	if bitsA>>63 != bitsB>>63 || !isFinite(a) || !isFinite(b) {
		return 1 << 40
	}
	d := int64(bitsA) - int64(bitsB)
	if d < 0 {
		d = -d
	}
	return d
}

// TestMidpointRemapMatchesOracle 段内位置按中点重映射，48 行逐位对齐（源:lib.rs:394-406）。
//
// m=NaN 那六行是这条判据最值钱的地方：Rust 的 f32::clamp 遇 NaN 不 panic、不贴边，
// 结果照旧是 NaN。我第一版把 clamp 写成「NaN 落 lo」，正好被这几行抓住。
// m=0 与 m=1.5 两行钉的是夹到 0.05..=0.95 之后分母不为 0。
func TestMidpointRemapMatchesOracle(t *testing.T) {
	for _, r := range oracleRows(t, "MID") {
		m := f32Of(t, r[1], "MID.m")
		u := f32Of(t, r[2], "MID.u")
		want := f32Of(t, r[3], "MID")
		if got := midpointRemap(u, m); !sameF32(got, want) {
			t.Errorf("midpointRemap(u=%v, m=%v) = %v，oracle %v", u, m, got, r[3])
		}
	}
}

// TestGradientLayoutMatchesOracle 整数像素折位后的 (角度, 倍率, 偏移) 逐位对齐（源:lib.rs:317-361）。
//
// 三条必须被点名：
//   - 0 度那几行出 angle = -0：符号位在 sameF32 下是判据的一部分，写成 0 就红。
//   - scale=0 那行：倍率被夹到 1e-3，折完跨度只剩 0.1px 的一半，退回的是「折过的」角度与非零倍率
//     ——oracle 给的是 -0 / 0.01 / (-0.005, 0)，即 snap 之后又算了一遍，不是原样返回。
//   - angle=NaN 那行：非有限入参在折位之前就退回，绝不去碰 floor(NaN)。
func TestGradientLayoutMatchesOracle(t *testing.T) {
	for _, r := range oracleRows(t, "LAYOUT") {
		st := styleOf(t, r[2])
		angle := f32Of(t, r[3], "LAYOUT.angle")
		scale := f32Of(t, r[4], "LAYOUT.scale")
		offset := tuple2(t, r[5], "LAYOUT.offset")
		frame := rect4(t, r[6], "LAYOUT.frame")
		gotAngle, gotScale, gotOffset := gradientLayout(st, angle, scale, offset, frame)
		if !sameF32(gotAngle, f32Of(t, r[7], "LAYOUT.out.angle")) {
			t.Errorf("gradientLayout(%v,%v,%v,%v,%v) 角度 = %v，oracle %v", st, angle, scale, offset, frame, gotAngle, r[7])
		}
		if !sameF32(gotScale, f32Of(t, r[8], "LAYOUT.out.scale")) {
			t.Errorf("gradientLayout(%v,%v,%v,%v,%v) 倍率 = %v，oracle %v", st, angle, scale, offset, frame, gotScale, r[8])
		}
		for k, want := range []string{r[9+1], r[9+2]} {
			if !sameF32(gotOffset[k], f32Of(t, want, "LAYOUT.out.offset")) {
				t.Errorf("gradientLayout(%v,...) 偏移[%d] = %v，oracle %v", st, k, gotOffset[k], want)
			}
		}
	}
}

// bwStops 黑→白两条色标，oracle 的 fixture 全用这一组（alpha 都是 1）。
func bwStops() []ColorStop {
	return []ColorStop{
		{Loc: 0.0, RGBA: [4]float32{0, 0, 0, 1}},
		{Loc: 1.0, RGBA: [4]float32{1, 1, 1, 1}},
	}
}

// oracleBounds oracle 里 lin() 固定的图层包盒：100×10。
var oracleBounds = [4]float64{0, 0, 100, 10}

// paintFixture 一个 fixture 名对应的 GradientSpec + 图层包盒 + 画布帧。
//
// bounds 是 oracle 里 compile() 的 bounds 参数（Align 真时才是渐变帧）；绝大多数 fixture
// 用 oracleBounds，只有 F13/F14 那种「薄得不足一像素的包盒」需要另给——那两行是给
// gradient_t / gradient_layout 的 w.max(1.0)、h.max(1.0) 两条地板当判据的。
//
// 名字与 tsv 的 PIXEL 行一一对应；表里出现的名字这里必须有，这里有的表里也必须出现
// （TestPaintAtMatchesOracle 两头都查，防止「加了 fixture 忘了跑」这种静默）。
type paintFixture struct {
	spec   GradientSpec
	bounds [4]float64
	canvas [4]float64
}

// paintFixtures 20 个 fixture，逐条对着 extract_gradient_oracle.py 的 fixtures 数组写。
// F1 线性黑白、F2 中点 0.25、F3 不透明度标 1→0.5、F4 中心偏移半帧、F5 乱序色标、
// F6a/F6b 对齐与不对齐（画布 200 宽）、F7 抖动径向、F7p 同一无抖动作对照、
// F8 菱形、F9 角度、F10 对称、F11 反向、F12 倍率 0、F13/F14 亚像素包盒、F15 径向倍率 0、
// F16 折位退回、F17 负区间抖动、F18 乱序不透明度标。
func paintFixtures() map[string]paintFixture {
	lin := func(f func(*GradientSpec)) paintFixture {
		ft := paintFixture{bounds: oracleBounds, canvas: [4]float64{0, 0, 100, 10}, spec: GradientSpec{
			Stops: bwStops(), Angle: 0, Scale: 1, Style: GradLinear, Align: true,
		}}
		f(&ft.spec)
		return ft
	}
	wide := func(f func(*GradientSpec)) paintFixture {
		ft := lin(f)
		// oracle 的 lin() 最后那个参数是画布帧，F6 两行给的是 200×10：
		// F6a 用 align 真（拿 100 宽的包盒）、F6b 用 align 假（拿 200 宽的画布），
		// 两者只差这一帧，所以这里必须真是 200，否则 F6b 的 t 恰好差整整一倍。
		ft.canvas = [4]float64{0, 0, 200, 10}
		return ft
	}
	diag := func(s GradientStyle) paintFixture {
		return lin(func(sp *GradientSpec) { sp.Style = s })
	}
	f7 := func(ditherOn bool) paintFixture {
		return lin(func(sp *GradientSpec) {
			sp.Style, sp.Angle, sp.Scale, sp.Offset, sp.Dither = GradRadial, 30, 1.3, [2]float32{0.1, -0.1}, ditherOn
		})
	}
	// thin 只换图层包盒、画布仍是 100×10（对应 oracle 里直接调 compile 的那两行）。
	// 亚像素的包盒不是臆想：RectPath 出来的形状层高就是控制包盒，一条横线的手感就是 0.5。
	thin := func(bounds [4]float64, f func(*GradientSpec)) paintFixture {
		ft := lin(f)
		ft.bounds = bounds
		return ft
	}
	return map[string]paintFixture{
		"F1": lin(func(_ *GradientSpec) {}),
		"F2": lin(func(sp *GradientSpec) { sp.Midpoints = []float32{0.25} }),
		"F3": lin(func(sp *GradientSpec) {
			sp.OpacityStops = []OpacityStop{{Loc: 0, Opacity: 1}, {Loc: 1, Opacity: 0.5}}
		}),
		"F4": lin(func(sp *GradientSpec) { sp.Offset = [2]float32{0.5, 0} }),
		"F5": lin(func(sp *GradientSpec) {
			sp.Stops = []ColorStop{{Loc: 1.0, RGBA: [4]float32{1, 1, 1, 1}}, {Loc: 0.0, RGBA: [4]float32{0, 0, 0, 1}}}
		}),
		"F6a": wide(func(_ *GradientSpec) {}),
		"F6b": wide(func(sp *GradientSpec) { sp.Align = false }),
		"F7":  f7(true),
		"F7p": f7(false),
		"F8":  diag(GradDiamond),
		"F9":  diag(GradAngle),
		"F10": diag(GradReflected),
		"F11": lin(func(sp *GradientSpec) { sp.Reverse = true }),
		// F12 倍率 0：gradient_layout 里 `scale` 那档地板——半跨度被算成 0.05px，
		// 于是整数折位真的发生（layout 把 scale 改写成 0.01、offset 挪了 -0.005）。
		"F12": lin(func(sp *GradientSpec) { sp.Scale = 0 }),
		// F13 包盒宽 0.5：gradient_t 的 `w.max(1.0)`。去掉地板 cx 从 0.5 掉到 0.25，
		// 左端那个像点的 t 就从 0 跳到 0.25（oracle 那行给的是 0）。
		"F13": thin([4]float64{0, 0, 0.5, 10}, func(_ *GradientSpec) {}),
		// F14 包盒高 0.5 且 90 度：gradient_layout 的 `h.max(1.0)`（折进 offset 那一截）。
		"F14": thin([4]float64{0, 0, 100, 0.5}, func(sp *GradientSpec) { sp.Angle = 90 }),
		// F15 径向 + 倍率 0 + 中心落在像点 (50.5,5.5)：gradient_t 的 `scale.max(1e-3)`。
		// 径向不参与整数折位，0 倍率能原样走到取样；到中心的距离恰好是 0，
		// 有地板拿 0（首色标），没地板是 0/0=NaN，NaN 穿过夹取落到最后一个色标（白）。
		"F15": lin(func(sp *GradientSpec) {
			sp.Style, sp.Scale, sp.Offset = GradRadial, 0, [2]float32{0.005, 0.05}
		}),
		// F16 倍率 1e-9 + 中心 (50.5,5.5)：gradient_layout 的 `length < 0.5` 退回。
		// 折完首尾重合，源选择不折，把 1e-9 原样递给 gradient_t 再由 scale 地板兜住；
		// 去掉退回这一支，折位会报出 scale=0、offset=(0,0)，x=50.5 那格从黑（饱和）变中点灰。
		"F16": lin(func(sp *GradientSpec) {
			sp.Scale, sp.Offset = 1e-9, [2]float32{0.005, 0.05}
		}),
		// F17 包盒起点为负 + 抖动：At 里喂给 dither 的是 floorToI32 而不是截断。
		// 图层整偏到画布左边时像点中心可以是 -0.5，floor 给 -1、截断给 0，噪声完全不同档。
		"F17": thin([4]float64{-10.5, 0, 90, 10}, func(sp *GradientSpec) { sp.Dither = true }),
		// F18 与 F3 同一组不透明度标，但按「末标在前」的乱序递进来：
		// 钉 sortOpacityStops。源里 compile() 对两组标都排 total_cmp，所以 F18 必须与 F3 逐行相同。
		"F18": lin(func(sp *GradientSpec) {
			sp.OpacityStops = []OpacityStop{{Loc: 1, Opacity: 0.5}, {Loc: 0, Opacity: 1}}
		}),
	}
}

// oraclePixels 像点中心取样顺序，与 oracle 的采样数组逐字相同。
//
// 末尾那对 (50.5, 5.5) 是给 F15 放的：径向倍率 0 的判据点是「到渐变中心距离恰好为 0」的那一格，
// 中心被 offset 挪到 (50.5, 5.5) 之后只有这一点能把 0/0 那条分支真的走到。
var oraclePixels = [][2]float64{{0.5, 0.5}, {1.5, 0.5}, {25.5, 0.5}, {50.5, 0.5}, {74.5, 0.5}, {75.5, 0.5}, {99.5, 0.5}, {50.5, 9.5}, {5.5, 5.5}, {50.5, 5.5}, {-0.5, 0.5}}

// TestPaintAtMatchesOracle 端到端：编译好的渐变颜料在 11 个像点中心的 RGBA，逐位对齐 oracle 的 220 行。
//
// 这一条吃的是整条链：GradientPaint 的取帧/排序/折位 → At 的 gradient_t → sample_stops → dither。
// F7 与 F7p 只差 dither 开关，两行同看才说明「抖动确实改了像素」而且只改三原色、不改 alpha。
func TestPaintAtMatchesOracle(t *testing.T) {
	fixtures := paintFixtures()
	seen := map[string]bool{}
	for _, r := range oracleRows(t, "PIXEL") {
		name := r[1]
		ft, ok := fixtures[name]
		if !ok {
			t.Fatalf("oracle 有 fixture %q，Go 侧没登记——判据被静默跳过", name)
		}
		seen[name] = true
		x, y := f64Of(t, r[2], "PIXEL.x"), f64Of(t, r[3], "PIXEL.y")
		p := GradientPaint(ft.spec, ft.bounds, ft.canvas)
		got := p.At(x, y)
		for ch, col := range r[4:] {
			if want := f32Of(t, col, "PIXEL"); !sameF32(got[ch], want) {
				t.Errorf("%s At(%v,%v) 通道%d = %v，oracle %v", name, x, y, ch, got[ch], col)
			}
		}
		// 采样点必须真是 oracle 那九个：换成别的坐标，整表就白抄了。
		if !oraclePixelListed(x, y) {
			t.Errorf("%s At(%v,%v)：这个坐标不在 Go 侧的取样表里", name, x, y)
		}
	}
	for name := range fixtures {
		if !seen[name] {
			t.Errorf("fixture %s 在 oracle 表里没有对应行（表没重跑？）", name)
		}
	}
}

// oraclePixelListed 该坐标是否就在 oraclePixels 里（顺序无关）。
func oraclePixelListed(x, y float64) bool {
	for _, p := range oraclePixels {
		if p[0] == x && p[1] == y {
			return true
		}
	}
	return false
}

// TestSampleStopsEdgesMatchOracle 色标/不透明度标的边界形状：空表、单条、同位置重复、t 落在标外。
//
// 这组不是像素取样，而是直接喂 sample_stops / sample_opacity——oracle 里对应 EDGE*、OPEMPTY、OPDUP 行。
// 关键是「同位置两条」：源的 windows 循环在 b.0 > a.0 为假时取 u=0，也就是取前一条颜色，
// EDGEDUP 0.5 那行给的是黑（前一条），写成 0.5 混色就红。
func TestSampleStopsEdgesMatchOracle(t *testing.T) {
	one := []ColorStop{{Loc: 0.3, RGBA: [4]float32{0.2, 0.4, 0.6, 0.8}}}
	for _, r := range oracleRows(t, "EDGE") {
		tt := f32Of(t, r[1], "EDGE.t")
		got := sampleStops(one, nil, nil, tt)
		for ch, col := range r[2:] {
			if want := f32Of(t, col, "EDGE"); !sameF32(got[ch], want) {
				t.Errorf("sampleStops 单条 t=%v 通道%d = %v，oracle %v", tt, ch, got[ch], col)
			}
		}
	}
	emptyRGBA := [4]float32{}
	for _, r := range oracleRows(t, "EDGE_EMPTY") {
		if got := sampleStops(nil, nil, nil, 0.5); got != emptyRGBA {
			t.Errorf("sampleStops 空表 = %v，oracle %v", got, r[1:])
		}
	}
	dup := []ColorStop{{Loc: 0.5, RGBA: [4]float32{0, 0, 0, 1}}, {Loc: 0.5, RGBA: [4]float32{1, 1, 1, 1}}}
	for _, r := range oracleRows(t, "EDGEDUP") {
		tt := f32Of(t, r[1], "EDGEDUP.t")
		got := sampleStops(dup, nil, nil, tt)
		for ch, col := range r[2:] {
			if want := f32Of(t, col, "EDGEDUP"); !sameF32(got[ch], want) {
				t.Errorf("sampleStops 同位置 t=%v 通道%d = %v，oracle %v", tt, ch, got[ch], col)
			}
		}
	}
	for _, r := range oracleRows(t, "OPEMPTY") {
		tt := f32Of(t, r[1], "OPEMPTY.t")
		if got := sampleOpacity(nil, tt); !sameF32(got, f32Of(t, r[2], "OPEMPTY")) {
			t.Errorf("sampleOpacity 空表 t=%v = %v，oracle %v", tt, got, r[2])
		}
	}
	op := []OpacityStop{{Loc: 0.2, Opacity: 0.25}, {Loc: 0.2, Opacity: 0.75}, {Loc: 0.8, Opacity: 1.0}}
	for _, r := range oracleRows(t, "OPDUP") {
		tt := f32Of(t, r[1], "OPDUP.t")
		if got := sampleOpacity(op, tt); !sameF32(got, f32Of(t, r[2], "OPDUP")) {
			t.Errorf("sampleOpacity 重复位置 t=%v = %v，oracle %v", tt, got, r[2])
		}
	}
}

// TestClampPropagatesNaN 夹子的 NaN 语义按 oracle 钉住：夹不住、不 panic、不贴边。
//
// 这不是防御代码，是源方言的一条硬事实（MID 的 NaN 行）。写成「NaN 落 lo」会把脏值洗成
// 一个看起来合法的中点 0.05，下游插值继续算，最后画出一张说得通但错的图。
func TestClampPropagatesNaN(t *testing.T) {
	nan := float32(0)
	nan = nan / nan // 不是常量表达式：常量除零在编译期就报错。
	if !math.IsNaN(float64(clampF32(nan, 0.05, 0.95))) {
		t.Errorf("clampF32(NaN) = %v，oracle 要求 NaN", clampF32(nan, 0.05, 0.95))
	}
	if !math.IsNaN(clampF64(float64(nan), 0, 1)) {
		t.Errorf("clampF64(NaN) = %v，oracle 要求 NaN", clampF64(float64(nan), 0, 1))
	}
	// 中点为 NaN 时整段取样都是 NaN，sample_color 落到「最后一个色标」而不是崩。
	got := sampleStops(bwStops(), []float32{nan}, nil, 0.5)
	if !math.IsNaN(float64(got[0])) {
		t.Errorf("中点 NaN 时取样 = %v，期望 NaN 传到底", got)
	}
}

// rectPath 取 RectPath 结果的指针：fx 的绘制入口都收 *Path。
// 源侧 Rust 传的是 &Path，这里同一件事。
func rectPath(x, y, w, h float64) *Path { p := RectPath(x, y, w, h); return &p }

// TestSolidPaintFillAlphaIsCoverage 实色颜料下 FillRGBA 的 alpha 就是覆盖率，RGB 不动。
// 源:lib.rs:513-523（p[3] *= cov 只有 alpha 被乘）。
func TestSolidPaintFillAlphaIsCoverage(t *testing.T) {
	// 故意不落在像素栅格上：整格对齐的矩形覆盖率非 0 即 1，那样「乘覆盖率」这件事根本没被走到
	// （下面 partial 那条闸就是为这个放的）。0.25 的偏移让四条边各留出一列 3/4 覆盖。
	path := rectPath(0.25, 0.25, 9.5, 9.5)
	rect := NewRect(0, 0, 10, 10)
	p := SolidPaint([4]float32{1, 0, 0, 0.5})
	got := FillRGBA(path, p, rect)
	cov := PathCoverage(path, rect)
	for i, c := range cov {
		if c <= 0 {
			if got[i] != ([4]float32{}) {
				t.Errorf("像点 %d 覆盖率为 0 却画出了 %v", i, got[i])
			}
			continue
		}
		if got[i][0] != 1 || got[i][1] != 0 || got[i][2] != 0 {
			t.Fatalf("像点 %d 颜色被动过：%v", i, got[i])
		}
		if !sameF32(got[i][3], 0.5*c) {
			t.Errorf("像点 %d alpha = %v，期望 0.5*覆盖率 %v", i, got[i][3], 0.5*c)
		}
	}
	// 半覆盖的那一格必须真的存在，否则上面这段可以整片是 0 也过。
	partial := 0
	for _, c := range cov {
		if c > 0 && c < 1 {
			partial++
		}
	}
	if partial == 0 {
		t.Error("夹具没有半覆盖像点，乘覆盖率的判据等于没测")
	}
}

// TestFillRGBAZeroCoverageStaysEmpty 覆盖率为 0 的格子留 [0,0,0,0]，连颜料都不取。
// 源:lib.rs:515 的 `if *c > 0.0`。
func TestFillRGBAZeroCoverageStaysEmpty(t *testing.T) {
	path := rectPath(0, 0, 10, 10)
	got := FillRGBA(path, SolidPaint([4]float32{1, 1, 1, 1}), NewRect(20, 20, 30, 30))
	for i, px := range got {
		if px != [4]float32{} {
			t.Fatalf("框外像点 %d 画出了 %v", i, px)
		}
	}
}

// TestPaintOverIsStraightAlphaSourceOver 描色压在填色上：直通 alpha 的 source-over，
// 笔画不透明度只乘进源的 alpha。源:lib.rs:533-547。
func TestPaintOverIsStraightAlphaSourceOver(t *testing.T) {
	dst := [][4]float32{{0, 1, 0, 0.5}, {0, 0, 0, 0}}
	cov := []float32{0.25, 0}
	// rect 宽 2：像点中心 (0.5,0.5) 与 (1.5,0.5)。颜料用实色红，半透明。
	// opacity 故意不给 1.0：那个参数是「整条笔画的不透明度」，写成 1 就等于没测它有没有往下乘。
	PaintOver(dst, SolidPaint([4]float32{1, 0, 0, 0.5}), cov, NewRect(0, 0, 2, 1), 0.6)
	sa := float32(0.5) * float32(cov[0]) * float32(0.6)
	da := float32(0.5)
	a := sa + da*(1.0-sa)
	if !sameF32(dst[0][3], a) {
		t.Errorf("alpha = %v，期望 source-over 的 %v", dst[0][3], a)
	}
	if !sameF32(dst[0][0], (1*sa+0*da*(1-sa))/a) {
		t.Errorf("R = %v，期望 %v", dst[0][0], (1*sa+0*da*(1-sa))/a)
	}
	if dst[1] != [4]float32{0, 0, 0, 0} {
		t.Errorf("覆盖率 0 的格子被写了：%v", dst[1])
	}
}

// TestRenderShapeSkipsNoPaint 描边颜料是 PaintNone 时一个像素都不压（源的 if let Some 那层）。
func TestRenderShapeSkipsNoPaint(t *testing.T) {
	fill := [][4]float32{{0, 0, 0, 1}}
	out := RenderShapeRGBA(fill, NoPaint(), []float32{1}, 1.0, NewRect(0, 0, 1, 1))
	if out[0] != (fill[0]) {
		t.Errorf("空颜料却改了像点：%v", out[0])
	}
	// 没有填充时按描边覆盖率的长度建满透明缓冲，而不是留下 nil 让上层越界。
	// 描边不透明度给 0.5：这一档要真的乘进源 alpha，形状层才谈得上「半透明的描」。
	out = RenderShapeRGBA(nil, SolidPaint([4]float32{1, 1, 0, 1}), []float32{1, 0}, 0.5, NewRect(0, 0, 2, 1))
	if len(out) != 2 {
		t.Fatalf("空填充时缓冲长度 = %d，期望 2", len(out))
	}
	if out[1] != ([4]float32{}) {
		t.Errorf("覆盖率 0 的那格被写了：%v", out[1])
	}
	if out[0][3] != 0.5 || out[0][0] != 1 || out[0][1] != 1 {
		t.Errorf("覆盖率 1 的那格没落色：%v，期望 {1,1,0,0.5}", out[0])
	}
}

// TestControlBoundsIsNotNull 控制点包盒必须真的把四个方向都收到（源:vector.rs:161-166 的 fold）。
//
// 这条是给 maxF64 准备的：它曾经写反，于是包盒的 x1/y1 收成「见过的最小值」，
// RectPath(10,10,20,4) 报出 (10,10,10,10)。形状层的渐变帧就是它，帧宽被 max(1.0) 兜成 1px，
// 结果整条渐变在形状左边缘一步到位——不崩、不 NaN，只是画错，所以必须有数值判据钉住。
func TestControlBoundsIsNotNull(t *testing.T) {
	path := rectPath(10, 10, 20, 4)
	x0, y0, x1, y1, ok := path.ControlBounds()
	if !ok {
		t.Fatal("非空路径回了 ok=false")
	}
	if x0 != 10 || y0 != 10 || x1 != 30 || y1 != 14 {
		t.Fatalf("包盒 = (%v,%v,%v,%v)，期望 (10,10,30,14)", x0, y0, x1, y1)
	}
	if x1 <= x0 || y1 <= y0 {
		t.Errorf("包盒退化：(%v,%v,%v,%v)", x0, y0, x1, y1)
	}
	// 曲线控制点也要算进来（那是「控制包盒」比真实范围大出来的那一截）。
	curve := &Path{Subpaths: []Subpath{{Closed: false, Knots: []Knot{
		{Anchor: Point{X: 0, Y: 0}, OutCtrl: Point{X: 5, Y: 9}},
		{Anchor: Point{X: 1, Y: 1}, InCtrl: Point{X: -3, Y: 2}},
	}}}}
	cx0, cy0, cx1, cy1, _ := curve.ControlBounds()
	if cx0 != -3 || cy0 != 0 || cx1 != 5 || cy1 != 9 {
		t.Errorf("带手柄的包盒 = (%v,%v,%v,%v)，期望 (−3,0,5,9)", cx0, cy0, cx1, cy1)
	}
}

// TestGradientPaintForPathUsesControlBounds 形状层的帧是路径自己的控制包盒（源:lib.rs:471-479）。
//
// 同一个像点、同一份参数，只换 align：
//   - 对齐（帧 = 包盒 10..30）：t = (x − 20 − 0.5)/20 + 0.5，左端 10.5 落在 0、中间 20.5 落在 0.5、
//     右端 29.5 落在 0.95（端点外才会被夹到 1，这里没到）。
//   - 不对齐（帧 = 画布 0..100）：t = (x − 50 − 0.5)/100 + 0.5，29.5 这里只有 0.29。
//
// 四个数都是手算得出、且两两不同，所以「帧取错了」一定会红。
func TestGradientPaintForPathUsesControlBounds(t *testing.T) {
	path := rectPath(10, 10, 20, 4)
	canvas := NewRect(0, 0, 100, 100)
	spec := GradientSpec{Stops: bwStops(), Scale: 1, Align: true}
	align := GradientPaintForPath(spec, path, canvas)
	for _, c := range []struct {
		x, want float64
	}{{10.5, 0}, {20.5, 0.5}, {29.5, 0.95}} {
		got := align.At(c.x, 12.0)
		if !sameF32(got[0], float32(c.want)) {
			t.Errorf("对齐帧 At(%v,12) = %v，期望灰度 %v", c.x, got, c.want)
		}
	}
	spec.Align = false
	over := GradientPaintForPath(spec, path, canvas)
	if got := over.At(29.5, 12.0); !sameF32(got[0], float32(0.29)) {
		t.Errorf("画布帧 At(29.5,12) = %v，期望 0.29（同一像点对齐帧给的是 0.95）", got)
	}
	if over.At(29.5, 12.0)[0] >= align.At(29.5, 12.0)[0] {
		t.Error("同一像点上画布帧不该比对齐帧更暗——两帧可能拿反了")
	}
}

// TestEmptyPathGradientPaintIsNotTofu 空路径的控制包盒退回 (0,0,0,0)：帧被 max(1.0) 兜住，
// 取样不算 NaN（源:control_bounds().unwrap_or((0,0,0,0)) 再进 gradient_units）。
func TestEmptyPathGradientPaintIsNotTofu(t *testing.T) {
	p := GradientPaintForPath(GradientSpec{Stops: bwStops(), Scale: 1, Align: true}, &Path{}, NewRect(0, 0, 8, 8))
	got := p.At(3.5, 3.5)
	for ch, v := range got {
		if math.IsNaN(float64(v)) {
			t.Errorf("空路径下通道 %d 出 NaN：%v", ch, got)
		}
	}
}
