package engine

import "testing"

// 这一族的用例全在合成张量上跑：喂进去的是「模型会给的那串数」，量出来的是屏幕坐标下的框。
// 所以每一条都必须能给出**精确**的期望值 —— 拿真截图看个大概在这一路是量不出偏位的：
// 框偏 3 个像素在肉眼下看不出问题，点上去却会落到隔壁控件上。

// yoloTensor 按 (1, channels, count) 的**通道主序**铺数据：第 c 通道第 i 个候选落在
// data[c*count+i]。测试里自己铺一遍是为了钉住这个布局 —— 若把 DecodeYoloOutput 改成
// 行主序（data[i*channels+c]）就读不到这些值，而不是读到「差不多的框」。
func yoloTensor(cands [][5]float32) []float32 {
	count := len(cands)
	data := make([]float32, 5*count)
	for i, c := range cands {
		for ch := 0; ch < 5; ch++ {
			data[ch*count+i] = c[ch]
		}
	}
	return data
}

// TestDecodeYoloLayoutIsChannelMajor 钉那处索引：一个已知候选要落到已知的屏幕上。
// 第二个候选的四个坐标全是一眼就能认出的数（900/900/100/100），且置信度低于阈值——
// 它存在的唯一目的就是把「读错布局」变成可见的错值，而不是让它顶着第一个候选的名字混过去。
func TestDecodeYoloLayoutIsChannelMajor(t *testing.T) {
	// 1280x720 的画面：scaleX=2、scaleY=1.125（逐轴，不是同一个因子）。
	data := yoloTensor([][5]float32{
		{320, 160, 64, 32, 0.9},
		{900, 900, 100, 100, 0.10},
	})
	got := DecodeYoloOutput(data, 5, 2, 1280, 720)
	if len(got) != 1 {
		t.Fatalf("第二个候选置信度低于阈值，应只出一条，得到 %+v", got)
	}
	b := got[0]
	// cx 640, cy 180, w 128, h 36 → x=576, y=162。
	if b.X != 576 || b.Y != 162 || b.W != 128 || b.H != 36 {
		t.Errorf("候选 0 应解成 (576,162,128,36)，得到 (%d,%d,%d,%d) —— 逐轴缩放或通道主序其中一处漂了", b.X, b.Y, b.W, b.H)
	}
	if b.Confidence != 0.9 {
		t.Errorf("置信度应取第 4 通道 0.9，得到 %v", b.Confidence)
	}
	if b.Label != YoloLabel {
		t.Errorf("标签应是 %q，得到 %q", YoloLabel, b.Label)
	}
}

// TestDecodeYoloConfThresholdSides 钉判决线两侧（严格小于才丢）：0.25 留、0.24 丢。
// 把 < 写成 <= 会当场少掉一整个「恰好卡在阈值上」的图标，而真机上这就是那些细线条按钮。
func TestDecodeYoloConfThresholdSides(t *testing.T) {
	for _, tc := range []struct {
		conf float32
		keep bool
	}{
		{0.24, false},
		{0.25, true},
		{0.26, true},
	} {
		got := DecodeYoloOutput(yoloTensor([][5]float32{{10, 10, 4, 4, tc.conf}}), 5, 1, 640, 640)
		if (len(got) == 1) != tc.keep {
			t.Errorf("置信度 %v 的取舍应为 %v，得到 %d 条", tc.conf, tc.keep, len(got))
		}
	}
}

// TestDecodeYoloClampsToFrame 钉那两处收口：越界的框要夹回画面内，且不许出现 0 宽高。
// 面积为 0 的框进了合并层会让 IoU 的并集为 0，那一路的读数是 0 —— 于是它谁也不合并、
// 还作为一条独立的图标留在输出里，模型照着那个 0 尺寸的中心点去点。
func TestDecodeYoloClampsToFrame(t *testing.T) {
	// 中心在画面左上角外侧、宽高很大：x/y 必须夹到 0，宽高夹到画面内。
	got := DecodeYoloOutput(yoloTensor([][5]float32{{0, 0, 400, 400, 0.9}}), 5, 1, 320, 200)
	if len(got) != 1 {
		t.Fatalf("应出一条，得到 %+v", got)
	}
	if got[0].X != 0 || got[0].Y != 0 {
		t.Errorf("左上角越界应夹到 (0,0)，得到 (%d,%d)", got[0].X, got[0].Y)
	}
	if got[0].W > 320 || got[0].H > 200 {
		t.Errorf("宽高不该超出画面：得到 %dx%d（画面 320x200）", got[0].W, got[0].H)
	}

	// 极窄（模型给 0 宽）：必须至少留 1 像素。
	got = DecodeYoloOutput(yoloTensor([][5]float32{{100, 100, 0, 1, 0.9}}), 5, 1, 640, 640)
	if len(got) != 1 || got[0].W < 1 || got[0].H < 1 {
		t.Errorf("0 宽必须夹到至少 1 像素，得到 %+v", got)
	}
}

// TestDecodeYoloRejectsBadShape 钉那四道闸：形状不对一律给空，而不是按下标越界 panic。
// 推理那一路（cgo 子包）报的是模型给出的形状，导出换了就会不一样 —— 这里必须拦住。
func TestDecodeYoloRejectsBadShape(t *testing.T) {
	good := yoloTensor([][5]float32{{10, 10, 4, 4, 0.9}})
	for _, tc := range []struct {
		name                            string
		data                            []float32
		channels, count, frameW, frameH int
	}{
		{"通道不足 5", good, 4, 1, 640, 640},
		{"候选数为 0", good, 5, 0, 640, 640},
		{"画面宽为 0", good, 5, 1, 0, 640},
		{"画面高为 0", good, 5, 1, 640, 0},
		{"数据长度不够", good[:4], 5, 1, 640, 640},
	} {
		if got := DecodeYoloOutput(tc.data, tc.channels, tc.count, tc.frameW, tc.frameH); got != nil {
			t.Errorf("%s：应返回 nil，得到 %+v", tc.name, got)
		}
	}
}

// ───────────────────────── NMS ─────────────────────────

// TestNmsKeepsStrongerDropsWeaker 钉「留强丢弱」这一条本体：两枚高度重合的框只留置信度高的那枚，
// 且它必须是输出里的第一条（模型按 id 回指，顺序换了就指错）。
func TestNmsKeepsStrongerDropsWeaker(t *testing.T) {
	weak := IconBox{Label: YoloLabel, X: 0, Y: 0, W: 20, H: 20, Confidence: 0.6}
	strong := IconBox{Label: YoloLabel, X: 2, Y: 2, W: 20, H: 20, Confidence: 0.9}
	// 故意把弱的那枚放在输入前面：排序读者是置信度，不是输入顺序。
	got := NMSBoxes([]IconBox{weak, strong}, YoloNmsIoUThreshold)
	if len(got) != 1 {
		t.Fatalf("两框几乎重合，应只留一枚，得到 %+v", got)
	}
	if got[0].Confidence != 0.9 {
		t.Errorf("应留下置信度 0.9 的那枚，得到 %v", got[0].Confidence)
	}
}

// TestNmsThresholdIsStrict 钉 IoU 判决线同样是严格大于。
// 两枚 29x1 的框错开 11 像素 → 交集 18、并集 40 → IoU 恰为 0.45（不抑制，留两枚）；
// 错开 10 像素 → 交集 19、并集 39 → 0.487（抑制，只剩一枚）。
func TestNmsThresholdIsStrict(t *testing.T) {
	a := IconBox{X: 0, Y: 0, W: 29, H: 1, Confidence: 0.9}
	for _, tc := range []struct {
		bx   int
		keep int
	}{
		{11, 2},
		{10, 1},
		{29, 2},
	} {
		got := NMSBoxes([]IconBox{a, {X: tc.bx, Y: 0, W: 29, H: 1, Confidence: 0.8}}, YoloNmsIoUThreshold)
		if len(got) != tc.keep {
			t.Errorf("第二枚放在 x=%d 时应留 %d 枚，得到 %d 枚：%+v", tc.bx, tc.keep, len(got), got)
		}
	}
}

// TestNmsOutputOrderIsConfidenceDesc 钉输出的次序就是置信度降序（与 id 的出处同源）。
func TestNmsOutputOrderIsConfidenceDesc(t *testing.T) {
	in := []IconBox{
		{X: 0, Y: 0, W: 10, H: 10, Confidence: 0.3},
		{X: 100, Y: 0, W: 10, H: 10, Confidence: 0.9},
		{X: 200, Y: 0, W: 10, H: 10, Confidence: 0.6},
	}
	got := NMSBoxes(in, YoloNmsIoUThreshold)
	if len(got) != 3 {
		t.Fatalf("三枚互不相交应全留，得到 %d 枚", len(got))
	}
	if got[0].Confidence != 0.9 || got[1].Confidence != 0.6 || got[2].Confidence != 0.3 {
		t.Errorf("输出应按置信度降序，得到 %v / %v / %v", got[0].Confidence, got[1].Confidence, got[2].Confidence)
	}
}

// TestNmsEmptyAndSingle 钉两个退化形状：空输入给空输出（不是 nil 崩溃），单框原样留下。
func TestNmsEmptyAndSingle(t *testing.T) {
	if got := NMSBoxes(nil, YoloNmsIoUThreshold); len(got) != 0 {
		t.Errorf("空输入应给空输出，得到 %+v", got)
	}
	one := IconBox{X: 5, Y: 5, W: 8, H: 8, Confidence: 0.5}
	got := NMSBoxes([]IconBox{one}, YoloNmsIoUThreshold)
	if len(got) != 1 || got[0] != one {
		t.Errorf("单框应原样留下，得到 %+v", got)
	}
}

// TestDecodeThenNmsPipeline 把两段接起来跑一次：三枚候选里两枚几乎重合、一枚在远处，
// 阈值以下那枚根本不该进到 NMS。这一格钉的是「两段的接口形状对得上」，
// 各自单测盖不住它：解码漏掉的框与 NMS 丢掉的框在单测里都会以「条数不对」出现，看不出是谁的锅。
func TestDecodeThenNmsPipeline(t *testing.T) {
	data := yoloTensor([][5]float32{
		{100, 100, 40, 40, 0.9}, // 强
		{104, 104, 40, 40, 0.5}, // 与上面那枚几乎重合
		{500, 500, 40, 40, 0.7}, // 远处
		{200, 200, 40, 40, 0.1}, // 阈值以下
	})
	got := NMSBoxes(DecodeYoloOutput(data, 5, 4, 640, 640), YoloNmsIoUThreshold)
	if len(got) != 2 {
		t.Fatalf("应剩两枚（重合的那对留强的 + 远处那枚），得到 %d 枚：%+v", len(got), got)
	}
	if got[0].Confidence != 0.9 || got[1].Confidence != 0.7 {
		t.Errorf("留下的应是 0.9 与 0.7，得到 %v 与 %v", got[0].Confidence, got[1].Confidence)
	}
}
