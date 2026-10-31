// Surface 级逐像素落地的用例：快速通道、透明跳过、溶解的分块不变性、压底色。
package fx

import (
	"math"
	"testing"
)

// solid 一张纯色不透明位图。
func solid(w, h int, c [3]float32) *Surface {
	s := New(w, h)
	for i := 0; i < w*h; i++ {
		s.Pix[i*ChanNum] = c[0]
		s.Pix[i*ChanNum+1] = c[1]
		s.Pix[i*ChanNum+2] = c[2]
		s.Pix[i*ChanNum+3] = 1.0
	}
	return s
}

// TestDissolveNoiseKnownPoints 溶解哈希的定点值。
//
// 期望值由一份独立转写（Python）算出，不是本端口跑出来的输出——两处实现都对着
// crates/compose/src/lib.rs:626-632 抄，逐位对上才算数。
// (h & 0xffff)/65536 是 16 位小数，float32 精确表示，所以比 ==。
func TestDissolveNoiseKnownPoints(t *testing.T) {
	cases := []struct {
		x, y int
		want float32
	}{
		{0, 0, 0.3241119384765625},
		{1, 0, 0.5513763427734375},
		{0, 1, 0.0139312744140625},
		{7, 13, 0.1605072021484375},
		{255, 255, 0.6184539794921875},
		{-1, 0, 0.211273193359375},
		{0, -1, 0.6217193603515625},
		{1234, 5678, 0.67022705078125},
	}
	for _, c := range cases {
		if got := DissolveNoise(c.x, c.y); got != c.want {
			t.Errorf("dissolveNoise(%d,%d)=%v，独立转写给 %v", c.x, c.y, got, c.want)
		}
	}
	// 值域：只可能落在 [0,1)，它要和 alpha 直接比大小。
	for x := -3; x < 3; x++ {
		for y := -3; y < 3; y++ {
			if v := DissolveNoise(x, y); !(v >= 0 && v < 1) {
				t.Fatalf("dissolveNoise(%d,%d) 出界：%v", x, y, v)
			}
		}
	}
}

// TestBlendIntoNormalFastPathEqualsComposite 快速通道必须与逐像素的 Composite 逐位相同。
//
// 这条不是可有可无：快速通道是为了省掉每像素一次的模式派发而存在的另一条实现，
// 它一旦和通用式分叉，PSD 里所有普通图层都会偏，而结果仍然「看起来正常」。
func TestBlendIntoNormalFastPathEqualsComposite(t *testing.T) {
	dst, src := solid(3, 3, [3]float32{0.2, 0.4, 0.6}), New(3, 3)
	for i := 0; i < 9; i++ {
		a := float32(i) / 8.0
		src.Pix[i*ChanNum] = 0.9
		src.Pix[i*ChanNum+1] = 0.1
		src.Pix[i*ChanNum+2] = 0.5
		src.Pix[i*ChanNum+3] = a
	}
	got := dst.Clone()
	BlendInto(got, src, BlendParams{Mode: ModeNormal, Opacity: 0.7, Fill: 1.0, Gamma: 1.0})
	want := dst.Clone()
	for i := 0; i < 9; i++ {
		b := pixelAt(want, i*ChanNum)
		s := pixelAt(src, i*ChanNum)
		if s[3] <= 0.0 {
			continue
		}
		setPixelAt(want, i*ChanNum, Composite(ModeNormal, b, s, 0.7))
	}
	for i := range got.Pix {
		if got.Pix[i] != want.Pix[i] {
			t.Fatalf("下标 %d 快速通道 %v 与通用式 %v 不一致", i, got.Pix[i], want.Pix[i])
		}
	}
	// 源层第一格 α=0：目标那一格必须一字未动（含 α）。
	for c := 0; c < ChanNum; c++ {
		if got.Pix[c] != dst.Pix[c] {
			t.Errorf("α=0 的源层改写了目标格：通道 %d %v → %v", c, dst.Pix[c], got.Pix[c])
		}
	}
}

// TestBlendIntoDissolveStableUnderTiling 溶解的分块不变性：按文档坐标取哈希，
// 所以「一张 3×3 整块叠」与「九张 1×1 各自按自己的文档坐标叠」必须逐位相同。
//
// 源:crates/compose/src/lib.rs:624-625 的注释是这条判据的存在理由（否则拼起来有接缝）。
func TestBlendIntoDissolveStableUnderTiling(t *testing.T) {
	w, h := 3, 3
	dst := solid(w, h, [3]float32{0.25, 0.5, 0.75})
	src := New(w, h)
	for i := 0; i < w*h; i++ {
		src.Pix[i*ChanNum] = 1.0
		src.Pix[i*ChanNum+3] = 0.5
	}
	whole := dst.Clone()
	BlendInto(whole, src, BlendParams{Mode: ModeDissolve, Opacity: 1.0, Fill: 1.0, Gamma: 1.0, OriginX: 4, OriginY: 7})

	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			singleDst := solid(1, 1, [3]float32{0.25, 0.5, 0.75})
			singleSrc := New(1, 1)
			singleSrc.Pix[0] = 1.0
			singleSrc.Pix[3] = 0.5
			BlendInto(singleDst, singleSrc, BlendParams{
				Mode: ModeDissolve, Opacity: 1.0, Fill: 1.0, Gamma: 1.0,
				OriginX: 4 + x, OriginY: 7 + y,
			})
			i := (y*w + x) * ChanNum
			for c := 0; c < ChanNum; c++ {
				if whole.Pix[i+c] != singleDst.Pix[c] {
					t.Fatalf("(%d,%d) 通道 %d：整块 %v，分块 %v —— 哈希没落在文档坐标上",
						x, y, c, whole.Pix[i+c], singleDst.Pix[c])
				}
			}
		}
	}
	// 溶解的孔是硬边：每一格要么是整个源色、要么是整个底色，绝不出现两者混出来的中间色。
	// （α 在这里帮不上忙——底色本身不透明，没命中的格子露出的是底色，α 照旧是 1。）
	// 命中图样来自同一份 Rust 式的独立转写（Python），不是本端口跑出来的输出。
	bg := [3]float32{0.25, 0.5, 0.75}
	hit := [3][3]int{{0, 1, 1}, {1, 1, 0}, {0, 0, 1}}
	hits := 0
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			i := (y*w + x) * ChanNum
			isHit := whole.Pix[i] == 1.0
			if isHit != (hit[y][x] == 1) {
				t.Errorf("(%d,%d) 命中判错：得 %v，独立转写给 %v", x, y, isHit, hit[y][x] == 1)
			}
			if !isHit && whole.Pix[i] != bg[0] {
				t.Errorf("(%d,%d) 没命中的格子混进了源色：%v", x, y, whole.Pix[i:i+3])
			}
			if isHit {
				hits++
			}
		}
	}
	if hits == 0 || hits == w*h {
		t.Errorf("α=0.5 的源层在 9 格里全命中或全不命中（%d 格），阈值或哈希有一头坏了", hits)
	}
}

// solid8 一张纯色不透明位图，颜色按 8 位升上来（与 px8 走同一条换算，避免两处 /255 的写法漂移）。
func solid8(w, h int, c [3]uint8) *Surface {
	p := px8(c[0], c[1], c[2])
	return solid(w, h, [3]float32{p[0], p[1], p[2]})
}

// TestBlendIntoFillUsesCompositeFill 逐像素那条路必须落在单像素那条路上，且分流规则照源：
// 特殊八种带 Fill → CompositeFill；其余（或 Fill=1）→ 把 Fill 折进不透明度后 CompositeGamma。
//
// Dissolve 从这条循环里排除：它不在特殊八种，但 blendIntoGamma 里有一条把 α 折成 0/1 的
// 专属分支，单像素侧没有对应式子可比；它由上面那条分块不变性的用例单独管。
// 源:crates/compose/src/lib.rs:1699-1708
func TestBlendIntoFillUsesCompositeFill(t *testing.T) {
	dst, src := solid8(2, 2, [3]uint8{200, 150, 100}), solid8(2, 2, [3]uint8{100, 180, 220})
	f := float32(128.0 / 255.0)
	for _, m := range LayerModes() {
		if m == ModeDissolve {
			continue
		}
		got := dst.Clone()
		BlendInto(got, src, BlendParams{Mode: m, Opacity: 1.0, Fill: f, Gamma: 1.0})
		want := dst.Clone()
		for i := 0; i < 4; i++ {
			b, s := pixelAt(dst, i*ChanNum), pixelAt(src, i*ChanNum)
			if FillIsSpecial(m) {
				setPixelAt(want, i*ChanNum, CompositeFill(m, b, s, 1.0, f, 1.0))
				continue
			}
			setPixelAt(want, i*ChanNum, CompositeGamma(m, b, s, 1.0*clamp01(f), 1.0))
		}
		for i := range got.Pix {
			if got.Pix[i] != want.Pix[i] {
				t.Fatalf("%v 下标 %d：BlendInto %v，单像素侧 %v", m, i, got.Pix[i], want.Pix[i])
			}
		}
	}
	// 非特殊模式：Fill 并进不透明度这一条也得在 Surface 级成立。
	f2 := float32(0.5)
	a, b := dst.Clone(), dst.Clone()
	BlendInto(a, src, BlendParams{Mode: ModeMultiply, Opacity: 0.8, Fill: f2, Gamma: 1.0})
	BlendInto(b, src, BlendParams{Mode: ModeMultiply, Opacity: 0.8 * f2, Fill: 1.0, Gamma: 1.0})
	for i := range a.Pix {
		if a.Pix[i] != b.Pix[i] {
			t.Fatalf("下标 %d：Fill 当覆盖率应等价于折进不透明度，实际 %v vs %v", i, a.Pix[i], b.Pix[i])
		}
	}
}

// TestBlendIntoGammaMatchesCompositeGamma 文字 gamma 在 Surface 级与单像素版一致。
func TestBlendIntoGammaMatchesCompositeGamma(t *testing.T) {
	dst, src := solid8(2, 2, [3]uint8{129, 129, 129}), New(2, 2)
	for i := 0; i < 4; i++ {
		src.Pix[i*ChanNum+1] = 0.2
		src.Pix[i*ChanNum+2] = 0.6
		src.Pix[i*ChanNum+3] = 0.686
	}
	got := dst.Clone()
	BlendInto(got, src, BlendParams{Mode: ModeNormal, Opacity: 1.0, Fill: 1.0, Gamma: TextGamma})
	for i := 0; i < 4; i++ {
		want := CompositeGamma(ModeNormal, pixelAt(dst, i*ChanNum), pixelAt(src, i*ChanNum), 1.0, TextGamma)
		for c := 0; c < 4; c++ {
			if math.Abs(float64(got.Pix[i*ChanNum+c]-want[c])) >= 1e-6 {
				t.Errorf("格 %d 通道 %d：Surface 级 %v，单像素 %v", i, c, got.Pix[i*ChanNum+c], want[c])
			}
		}
	}
}

// TestOverBackgroundKnownValues 压在不透明底色上：C = C·α + bg·(1−α)，α 归 1。
// 源:crates/compose/src/lib.rs:69-79
func TestOverBackgroundKnownValues(t *testing.T) {
	s := New(2, 1)
	s.Pix[0], s.Pix[1], s.Pix[2], s.Pix[3] = 0.5, 0.25, 1.0, 0.5
	// 第二格全透明：完全落底色。
	out := s.OverBackground([3]float32{0.2, 0.2, 0.2})
	if !(out.Pix[0] == 0.35 && out.Pix[1] == 0.225 && out.Pix[2] == 0.6 && out.Pix[3] == 1.0) {
		t.Errorf("半透明那格压底色算错：%v", out.Pix[:4])
	}
	if !(out.Pix[4] == 0.2 && out.Pix[5] == 0.2 && out.Pix[6] == 0.2 && out.Pix[7] == 1.0) {
		t.Errorf("全透明那格该整个落底色：%v", out.Pix[4:8])
	}
	// 原图不能被改写：源实现是先 clone 再改。
	if s.Pix[3] != 0.5 {
		t.Errorf("OverBackground 改了入参的 α：%v", s.Pix[3])
	}
}

// TestBlendParamsZeroFillIsNotSpecialPath 提醒一条真会踩的坑：Fill 留零值不等于「没有填充度」。
//
// BlendParams{} 的 Fill 是 0，特殊八种会把它读成「填充 0%」，其余模式则整层不落地。
// 这条用例把这个语义钉死，免得后来人以为零值是默认满填充——真出的图会「有的层画不上」，
// 且没有任何报错。用 Blend() 构造器才是满填充。
func TestBlendParamsZeroFillIsNotSpecialPath(t *testing.T) {
	dst, src := solid(1, 1, [3]float32{0.5, 0.5, 0.5}), solid(1, 1, [3]float32{1, 1, 1})
	got := dst.Clone()
	BlendInto(got, src, Blend(ModeNormal, 1.0))
	if got.Pix[0] == dst.Pix[0] {
		t.Errorf("Blend() 构造的满填充普通层什么都没画上：%v", got.Pix[:4])
	}
	zero := dst.Clone()
	BlendInto(zero, src, BlendParams{Mode: ModeNormal, Opacity: 1.0})
	if zero.Pix[0] != dst.Pix[0] {
		t.Errorf("Fill 留零值应当整层不落地（覆盖率 0），实际画上了：%v", zero.Pix[:4])
	}
}
