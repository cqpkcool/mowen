package engine

import (
	"image"
	"image/color"
	"testing"
)

// 合成夹具：一张 60x40 的灰底画面，上面贴一枚 8x6 的纯色补丁。
// 之所以全用纯色块而不是「画点噪声」：模板匹配的判决量是**平均逐通道绝对差**，
// 纯色夹具能让这个量算出一个精确的整数，于是阈值两侧各一格的用例是「量出来的」，
// 不是「看起来差不多」。
const (
	hostW, hostH   = 60, 40
	tplW, tplH     = 8, 6
	bg             = 200
	patchR         = 10
	patchG         = 20
	patchB         = 30
	patchX, patchY = 23, 11
)

func solidHost() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, hostW, hostH))
	for y := 0; y < hostH; y++ {
		for x := 0; x < hostW; x++ {
			img.Set(x, y, color.RGBA{bg, bg, bg, 255})
		}
	}
	return img
}

// patchValue 是偏移 k 时的补丁颜色（三通道同偏移，于是窗口平均绝对差恰好等于 k）。
func patchValue(k int) color.RGBA {
	return color.RGBA{uint8(patchR + k), uint8(patchG + k), uint8(patchB + k), 255}
}

// hostWithPatchAt 在 (x,y) 贴一枚**基准色**补丁（不随 k 变）；模板则由 templateOf(k) 生成，
// 两者逐通道各差 k，于是窗口平均绝对差恰好等于 k —— 阈值那三个位置是靠这个算出来的，不是猜的。
func hostWithPatchAt(x, y int) *image.RGBA {
	img := solidHost()
	p := patchValue(0)
	for ty := 0; ty < tplH; ty++ {
		for tx := 0; tx < tplW; tx++ {
			// 直接按 RGBA 的字节布局写回，避开 Set 走通用接口。
			i := (y+ty)*img.Stride + (x+tx)*4
			img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = p.R, p.G, p.B, p.A
		}
	}
	return img
}

func templateOf(k int) *image.RGBA {
	t := image.NewRGBA(image.Rect(0, 0, tplW, tplH))
	p := patchValue(k)
	for i := 0; i < len(t.Pix); i += 4 {
		t.Pix[i], t.Pix[i+1], t.Pix[i+2], t.Pix[i+3] = p.R, p.G, p.B, p.A
	}
	return t
}

// TestFindImageRecoversExactCoordinates 是这一族的主判据：藏在哪就必须报哪。
// 偏移取 k=5（远小于阈值），所以「找到」不靠运气，坐标也不许差一像素。
func TestFindImageRecoversExactCoordinates(t *testing.T) {
	got := FindImage(hostWithPatchAt(patchX, patchY), templateOf(5))
	if !got.Found {
		t.Fatalf("未命中：补丁就在 (%d,%d)，夹具尺寸 %dx%d", patchX, patchY, hostW, hostH)
	}
	if got.X != patchX || got.Y != patchY {
		t.Errorf("坐标偏了：得到 (%d,%d)，期望 (%d,%d)", got.X, got.Y, patchX, patchY)
	}
	if got.W != tplW || got.H != tplH {
		t.Errorf("命中区域应为模板自身尺寸 %dx%d，得到 %dx%d", tplW, tplH, got.W, got.H)
	}
	if got.Method != LocateImageMatch {
		t.Errorf("method 应为 %q，得到 %q", LocateImageMatch, got.Method)
	}
	if cx, cy := got.CenterX(), got.CenterY(); cx != patchX+tplW/2 || cy != patchY+tplH/2 {
		t.Errorf("中心点应为 (%d,%d)，得到 (%d,%d)", patchX+tplW/2, patchY+tplH/2, cx, cy)
	}
}

// TestFindImageThresholdSides 钉阈值那一条线的三个位置：29 过、30 不过、31 不过。
// 「等于阈值算不过」是严格小于的形状，只钉 29/31 两格会放行把 `<` 改成 `<=` 的写法 ——
// 那种改动的后果是阈值线整条上移一格，而任何一格用例都不会单独因此变红。
func TestFindImageThresholdSides(t *testing.T) {
	for _, k := range []int{0, 15, 29} {
		if got := FindImage(hostWithPatchAt(patchX, patchY), templateOf(k)); !got.Found {
			t.Errorf("偏移 %d 应在阈值 %v 之内（平均绝对差恰为 %d），却判成找不到", k, ImageMatchThreshold, k)
		}
	}
	for _, k := range []int{30, 31} {
		if got := FindImage(hostWithPatchAt(patchX, patchY), templateOf(k)); got.Found {
			t.Errorf("偏移 %d 已到/超过阈值 %v，不该判命中（判决线是严格小于）", k, ImageMatchThreshold)
		}
	}
}

// TestFindImageConfidenceIsTheFormula 钉 confidence 的算式本身：1 - diff/(2*阈值)。
// diff=0 → 1.0；diff=15 → 0.75；diff=20 → 0.666…（即 1-20/60）。
// 分母那个 2 一旦丢，15 那一格会从 0.75 变 0.5；写成 1-diff/阈值 的整数版会直接变 0。
func TestFindImageConfidenceIsTheFormula(t *testing.T) {
	for _, tc := range []struct {
		k    int
		want float32
	}{
		{0, 1.0},
		{15, 0.75},
		{20, 1 - 20.0/60.0},
	} {
		got := FindImage(hostWithPatchAt(patchX, patchY), templateOf(tc.k))
		if !got.Found {
			t.Fatalf("偏移 %d 应命中", tc.k)
		}
		if d := got.Confidence - tc.want; d > 1e-5 || d < -1e-5 {
			t.Errorf("偏移 %d 的置信度应为 %.6f（1-%d/(2*%v)），得到 %.6f", tc.k, tc.want, tc.k, ImageMatchThreshold, got.Confidence)
		}
	}
}

// TestFindImagePicksFirstOnTie 钉「严格小于才更新」带来的先后次序：
// 同一枚补丁贴两处，必须报扫描序里在前的那一个。把 `<` 写成 `<=` 会报后面那个。
func TestFindImagePicksFirstOnTie(t *testing.T) {
	host := hostWithPatchAt(5, 5)
	// 再贴一枚**一模一样**的补丁在更靠后的位置：两处窗口差都是 0，
	// 谁被报出来取决于「严格小于才更新」这条规则。
	p := patchValue(0)
	for ty := 0; ty < tplH; ty++ {
		for tx := 0; tx < tplW; tx++ {
			i := (5+ty)*host.Stride + (30+tx)*4
			host.Pix[i], host.Pix[i+1], host.Pix[i+2], host.Pix[i+3] = p.R, p.G, p.B, p.A
		}
	}
	got := FindImage(host, templateOf(0))
	if !got.Found {
		t.Fatal("两处都有同一枚补丁，不该判找不到")
	}
	if got.X != 5 || got.Y != 5 {
		t.Errorf("平手时应报扫描序第一个 (5,5)，得到 (%d,%d)：次序漂了会点到另一个控件", got.X, got.Y)
	}
}

// TestFindImageRejectsOversizedTemplate 模板比画面大时直接找不到，不许缩放硬配。
// 缩放一次就等于承认「截图 DPI 与模板来源不一致」，而本仓另一条 DPI 硬事实在防的正是这个。
func TestFindImageRejectsOversizedTemplate(t *testing.T) {
	if got := FindImage(solidHost(), bigTemplate(t)); got.Found {
		t.Error("模板比画面宽一像素时不该命中（也不许缩放硬配）")
	}
	if got := FindImage(solidHost(), image.NewRGBA(image.Rect(0, 0, 0, 0))); got.Found {
		t.Error("空模板不该命中")
	}
}

func bigTemplate(t *testing.T) *image.RGBA {
	t.Helper()
	return image.NewRGBA(image.Rect(0, 0, hostW+1, tplH))
}

// TestFindImageOnSubImageAndNRGBA 钉 asRGBA 那一步：非零起点子图与另一种像素布局
// 都必须给出同样的坐标 —— 滑窗按 y*Stride+x*4 直接索引，Min 不为零时会整体偏移。
func TestFindImageOnSubImageAndNRGBA(t *testing.T) {
	full := hostWithPatchAt(patchX, patchY)
	sub := full.SubImage(image.Rect(4, 2, hostW, hostH)) // Bounds().Min = (4,2)
	if sub.Bounds().Min.X == 0 {
		t.Skip("SubImage 没造出非零起点，本条判据失去靶子")
	}
	// 子图里补丁的真位置要减去被裁掉的左上角。
	got := FindImage(sub, templateOf(3))
	if !got.Found {
		t.Fatalf("非零起点子图里找不到补丁（期望 (%d,%d)）", patchX-4, patchY-2)
	}
	if got.X != patchX-4 || got.Y != patchY-2 {
		t.Errorf("非零起点子图坐标未归零：得到 (%d,%d)，期望 (%d,%d)", got.X, got.Y, patchX-4, patchY-2)
	}

	nrgba := image.NewNRGBA(image.Rect(0, 0, hostW, hostH))
	for y := 0; y < hostH; y++ {
		for x := 0; x < hostW; x++ {
			nrgba.Set(x, y, color.NRGBA{bg, bg, bg, 255})
		}
	}
	p := patchValue(0) // 画面里贴基准色，模板带 3 的偏移 → 窗口差恰为 3
	for ty := 0; ty < tplH; ty++ {
		for tx := 0; tx < tplW; tx++ {
			nrgba.Set(patchX+tx, patchY+ty, color.NRGBA{p.R, p.G, p.B, 255})
		}
	}
	if got := FindImage(nrgba, templateOf(3)); !got.Found || got.X != patchX || got.Y != patchY {
		t.Errorf("NRGBA 夹具（4 字节另一种布局）应命中 (%d,%d)，得到 found=%v (%d,%d)",
			patchX, patchY, got.Found, got.X, got.Y)
	}
}

// ───────────────────────── 颜色容差 ─────────────────────────

func TestParseDeltaColorThreeChannels(t *testing.T) {
	// "203040" 是参照实现注释里那个 DaMo 风格样例：三段各两个十六进制字符。
	d, ok := ParseDeltaColor("203040")
	if !ok {
		t.Fatal("解析 203040 失败")
	}
	if d.DR != 0x20 || d.DG != 0x30 || d.DB != 0x40 {
		t.Errorf("三段应分别为 0x20/0x30/0x40，得到 %+v", d)
	}
	if d, ok := ParseDeltaColor("ABCDEF"); !ok || d.DR != 0xAB || d.DG != 0xCD || d.DB != 0xEF {
		t.Errorf("大写字面应同样可解析，得到 %+v ok=%v", d, ok)
	}
	for _, bad := range []string{"", "30", "12345", "12345g", "0x1234", "1234567"} {
		if _, ok := ParseDeltaColor(bad); ok {
			t.Errorf("%q 不该解析成功：缺位补零会把一次点击偏到别的控件上", bad)
		}
	}
}

func TestDeltaColorPerChannelsAreIndependent(t *testing.T) {
	target := color.RGBA{100, 100, 100, 255}
	d := DeltaColor{DR: 30, DG: 0, DB: 0}
	// 只有 R 通道带容差：G/B 只要差一枚就判不过。这一格是把「逐通道」与
	// 「三通道同值的标量容差」分开的唯一办法 —— 把 DR/DG/DB 塌成一个标量的变异
	// 在任何同值夹具上都看不出来。
	if !d.Matches(color.RGBA{130, 100, 100, 255}, target) {
		t.Error("R 偏差 30 应落在 DR=30 的闭区间内")
	}
	if d.Matches(color.RGBA{100, 101, 100, 255}, target) {
		t.Error("DG=0 时 G 差一枚就该判不过")
	}
	if d.Matches(color.RGBA{100, 100, 101, 255}, target) {
		t.Error("DB=0 时 B 差一枚就该判不过")
	}
	if d.Matches(color.RGBA{131, 100, 100, 255}, target) {
		t.Error("R 偏差 31 超出 DR=30")
	}
	// alpha 不参与判定（PrintWindow 那一路常写回 0 alpha）。
	if !d.Matches(color.RGBA{100, 100, 100, 0}, target) {
		t.Error("alpha 不该影响判定")
	}
}

func TestNewDeltaColorFillsThreeChannels(t *testing.T) {
	d := NewDeltaColor(17)
	if d != (DeltaColor{17, 17, 17}) {
		t.Errorf("标量容差应铺满三通道，得到 %+v", d)
	}
}

// TestFindColorScanDirectionsDiffer 钉四个方向给出**四个不同**的命中点。
// 同色点排成 2x2 网格，方向若被塌成一个（或两个轴的增减写反），这一格立刻分辨不出「哪一个」。
func TestFindColorScanDirectionsDiffer(t *testing.T) {
	img := solidHost()
	hit := color.RGBA{255, 0, 0, 255}
	pts := [][2]int{{2, 3}, {10, 3}, {2, 7}, {10, 7}}
	for _, p := range pts {
		i := p[1]*img.Stride + p[0]*4
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = hit.R, hit.G, hit.B, hit.A
	}
	d := NewDeltaColor(0)

	for _, tc := range []struct {
		dir  ScanDirection
		want [2]int
	}{
		{ScanLeftTop, [2]int{2, 3}},
		{ScanRightTop, [2]int{10, 3}},
		{ScanLeftBottom, [2]int{2, 7}},
		{ScanRightBottom, [2]int{10, 7}},
	} {
		got := FindColor(img, hit, d, tc.dir)
		if !got.Found {
			t.Fatalf("方向 %v 找不到命中点（背景是 %d 灰、目标是红，夹具里应有 4 处）：%v 那枚不该被漏掉",
				tc.dir, bg, tc.want)
		}
		if got.X != tc.want[0] || got.Y != tc.want[1] {
			t.Errorf("方向 %v 应命中 %v，得到 (%d,%d)：轴的增减顺序写反时，多行同色的列表会点到错的那一行",
				tc.dir, tc.want, got.X, got.Y)
		}
		if got.W != 1 || got.H != 1 {
			t.Errorf("颜色扫描命中应是 1x1 单点，得到 %dx%d", got.W, got.H)
		}
		if got.Confidence != 1.0 {
			t.Errorf("颜色命中置信度应为 1.0，得到 %v", got.Confidence)
		}
		if got.Method != LocateColorScan {
			t.Errorf("method 应为 %q，得到 %q", LocateColorScan, got.Method)
		}
	}
	// 反向对照一：图里根本没有的颜色必须一处不命中。少了这半，「四个方向各报一个点」
	// 有可能只是在报「扫描压根没判色」的噪声。
	if got := FindColor(img, color.RGBA{1, 2, 3, 255}, DeltaColor{}, ScanLeftTop); got.Found {
		t.Errorf("图里没有 (1,2,3) 这个颜色，却报在 (%d,%d)", got.X, got.Y)
	}
	// 反向对照二：目标比那 4 枚红点只差 1（R 通道），零容差下四处全不命中，
	// 而只放开 DR=1 时必须命中扫描序第一个 —— 这一格是把「逐通道」钉在真像素上的做法，
	// 光靠 DeltaColor.Matches 的单测证不了扫描那一路真的用了逐通道比较。
	if got := FindColor(img, color.RGBA{254, 0, 0, 255}, DeltaColor{}, ScanLeftTop); got.Found {
		t.Errorf("零容差下 (254,0,0) 与图里的 (255,0,0) 差一枚，不该命中，得到 (%d,%d)", got.X, got.Y)
	}
	if got := FindColor(img, color.RGBA{254, 0, 0, 255}, DeltaColor{DR: 1, DG: 0, DB: 0}, ScanLeftTop); !got.Found || got.X != 2 || got.Y != 3 {
		t.Errorf("放开 DR=1 后应命中左上那枚红点 (2,3)，得到 found=%v (%d,%d)", got.Found, got.X, got.Y)
	}
}

// TestFindColorScansRowsFirst 钉「外层 y、内层 x」那个**嵌套顺序**本身。
//
// 为什么上面那条四方向的用例接不住它：那四枚点排成矩形（两行两列），把嵌套换成
// 「外层 x、内层 y」之后每个方向仍选中同一个点 —— 方向决定的是轴的增减，不是谁在外层，
// 矩形夹具对这两件事是等价的。这里把四枚点摆成「最上的那行不在最左/最右的列上、
// 最左的那列不在最上/最下的行上」，于是四种方向**每一个**的两个写法给出不同点：
// 外层写错时四个方向全掉到不同的另一枚上。
//
// 后果不是理论上的：多行同色的列表（一排状态点、一列图标）里，「第一个」由嵌套顺序决定，
// 换成列优先就会点到另一行，而调用方（模型）拿到的仍是一个 found=true 的坐标。
func TestFindColorScansRowsFirst(t *testing.T) {
	img := solidHost()
	hit := color.RGBA{255, 0, 0, 255}
	pts := [][2]int{{25, 5}, {5, 15}, {50, 20}, {30, 35}}
	for _, p := range pts {
		i := p[1]*img.Stride + p[0]*4
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = hit.R, hit.G, hit.B, hit.A
	}
	// 逐字写出期望，别拿夹具现推：现推的表会把「按列优先」那套一起算成对的。
	for _, tc := range []struct {
		dir  ScanDirection
		want [2]int
	}{
		{ScanLeftTop, [2]int{25, 5}},     // 外层 y 升 → 最上那行 (y=5)，只有 T
		{ScanRightTop, [2]int{25, 5}},    // 同上；那行里没有第二枚，x 的增减不参与
		{ScanLeftBottom, [2]int{30, 35}}, // 外层 y 降 → 最下那行 (y=35)，只有 B
		{ScanRightBottom, [2]int{30, 35}},
	} {
		got := FindColor(img, hit, NewDeltaColor(0), tc.dir)
		if !got.Found {
			t.Fatalf("方向 %v 一处都没命中（夹具里有 4 枚红点）", tc.dir)
		}
		if got.X != tc.want[0] || got.Y != tc.want[1] {
			t.Errorf("方向 %v 应命中 %v（行优先），得到 (%d,%d) —— 嵌套写成「外层 x」时就会这样选到另一行",
				tc.dir, tc.want, got.X, got.Y)
		}
	}
}

func TestFindColorMissesAndTolerance(t *testing.T) {
	img := solidHost() // 全图 (200,200,200)
	target := color.RGBA{200, 200, 200, 255}

	if got := FindColor(img, color.RGBA{0, 128, 255, 255}, NewDeltaColor(10), ScanLeftTop); got.Found {
		t.Error("图里没有这个颜色，不该命中")
	}
	if got := FindColorTolerance(img, target, 0); !got.Found || got.X != 0 || got.Y != 0 {
		t.Errorf("标量容差旧接口应命中左上角 (0,0)，得到 found=%v (%d,%d)", got.Found, got.X, got.Y)
	}
}

func TestParseScanDirectionRejectsUnknown(t *testing.T) {
	for _, s := range []string{"", "left_top", "lt", "default"} {
		if d, err := ParseScanDirection(s); err != nil || d != ScanLeftTop {
			t.Errorf("%q 应解析为左上且无错，得到 %v / %v", s, d, err)
		}
	}
	for _, s := range []string{"right_bottom", "rb"} {
		if d, err := ParseScanDirection(s); err != nil || d != ScanRightBottom {
			t.Errorf("%q 应解析为右下，得到 %v / %v", s, d, err)
		}
	}
	// 未识别值必须响，不许静默回落默认方向。
	if _, err := ParseScanDirection("bottom"); err == nil {
		t.Error("未识别的方向名被静默当成默认值：写错一个字就扫错一头，而调用方看不出区别")
	}
}
