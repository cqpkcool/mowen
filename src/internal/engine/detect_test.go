package engine

import (
	"math"
	"testing"
)

// chanMajor 铺一份通道主序的 (channels × count) 输出：rows[c][i] 是第 i 个候选的第 c 通道。
func chanMajor(channels, count int, rows [][]float32) []float32 {
	data := make([]float32, channels*count)
	for c := 0; c < channels; c++ {
		for i := 0; i < count; i++ {
			data[c*count+i] = rows[c][i]
		}
	}
	return data
}

// TestDecodeDetectionsNoObjectness 钉无 objectness 的布局（4+类数）：取最大类概率当分数。
//
// 夹具刻意用非方阵画面（1280×720）：逐轴缩放写错时会给出与真值不同的坐标，
// 方阵画面下两轴系数相同，那种错会逐位相同、杀不掉。
func TestDecodeDetectionsNoObjectness(t *testing.T) {
	// 两个候选：0 号是 class1(0.9)，1 号是 class0(0.8)，另加一个 0.1 的弱框。
	rows := [][]float32{
		{320, 160, 100}, // cx
		{320, 160, 100}, // cy
		{64, 32, 10},    // w
		{64, 32, 10},    // h
		{0.1, 0.8, 0.1}, // class0 prob
		{0.9, 0.1, 0.1}, // class1 prob
	}
	data := chanMajor(6, 3, rows)
	dets, err := DecodeDetections(data, DetectDecodeSpec{
		Channels: 6, Count: 3, ClassCount: 2,
		InputW: 640, InputH: 640, FrameW: 1280, FrameH: 720,
		ConfThreshold: 0.25,
	})
	if err != nil {
		t.Fatalf("解码失败：%v", err)
	}
	if len(dets) != 2 {
		t.Fatalf("应留下 2 个框（弱框被阈值丢掉），实际 %d：%+v", len(dets), dets)
	}
	if dets[0].ClassID != 1 || dets[0].Confidence != 0.9 {
		t.Errorf("首框应是 class1/0.9，实际 class=%d conf=%v", dets[0].ClassID, dets[0].Confidence)
	}
	// scaleX=2、scaleY=1.125：cx=320*2=640、cy=320*1.125=360、w=64*2=128、h=64*1.125=72
	// ⇒ 左上角 (576, 324)、宽高 (128, 72)。
	if dets[0].X != 576 || dets[0].Y != 324 || dets[0].W != 128 || dets[0].H != 72 {
		t.Errorf("坐标换算错（应逐轴缩放）：%+v", dets[0])
	}
	if dets[1].ClassID != 0 || dets[1].Confidence != 0.8 {
		t.Errorf("次框应是 class0/0.8，实际 class=%d conf=%v", dets[1].ClassID, dets[1].Confidence)
	}
	if got := dets[0].CenterX(); got != 576+64 {
		t.Errorf("CenterX=%d，期望 %d", got, 576+64)
	}
}

// TestDecodeDetectionsObjectness 钉 YOLOv5 一族的布局（5+类数）：分数 = obj × cls。
func TestDecodeDetectionsObjectness(t *testing.T) {
	rows := [][]float32{
		{320, 320},
		{320, 320},
		{64, 64},
		{64, 64},
		{0.9, 0.1}, // objectness
		{0.2, 0.9}, // class0
		{0.5, 0.9}, // class1
	}
	data := chanMajor(7, 2, rows)
	dets, err := DecodeDetections(data, DetectDecodeSpec{
		Channels: 7, Count: 2, ClassCount: 2,
		InputW: 640, InputH: 640, FrameW: 640, FrameH: 640,
		ConfThreshold: 0.25,
	})
	if err != nil {
		t.Fatalf("解码失败：%v", err)
	}
	// 0 号：0.9 × 0.5 = 0.45（留）；1 号：0.1 × 0.9 = 0.09（丢）。
	if len(dets) != 1 {
		t.Fatalf("Objectness 布局应只留 1 个框，实际 %d：%+v", len(dets), dets)
	}
	if dets[0].ClassID != 1 {
		t.Errorf("最大类应是 class1，实际 %d", dets[0].ClassID)
	}
	if math.Abs(float64(dets[0].Confidence)-0.45) > 1e-6 {
		t.Errorf("分数应为 obj×cls=0.45，实际 %v", dets[0].Confidence)
	}
}

// TestDecodeDetectionsInfersClassCount 元数据没给类数时按 Channels-4 反推（无 objectness）。
func TestDecodeDetectionsInfersClassCount(t *testing.T) {
	data := chanMajor(6, 1, [][]float32{
		{320}, {320}, {64}, {64}, {0.2}, {0.7},
	})
	dets, err := DecodeDetections(data, DetectDecodeSpec{
		Channels: 6, Count: 1, ClassCount: 0,
		InputW: 640, InputH: 640, FrameW: 640, FrameH: 640,
	})
	if err != nil || len(dets) != 1 || dets[0].ClassID != 1 {
		t.Fatalf("反推类数后应得 class1 一个框，err=%v dets=%+v", err, dets)
	}
}

// TestDecodeDetectionsRejectsMismatchedChannels 通道数与类数对不上必须报错，不许硬读。
func TestDecodeDetectionsRejectsMismatchedChannels(t *testing.T) {
	data := make([]float32, 6*1)
	if _, err := DecodeDetections(data, DetectDecodeSpec{
		Channels: 6, Count: 1, ClassCount: 3,
		InputW: 640, InputH: 640, FrameW: 640, FrameH: 640,
	}); err == nil {
		t.Fatal("通道 6 与类数 3 对不上（应为 7 或 8）必须报错")
	}
	if _, err := DecodeDetections(make([]float32, 4), DetectDecodeSpec{
		Channels: 4, Count: 1, ClassCount: 0,
		InputW: 640, InputH: 640, FrameW: 640, FrameH: 640,
	}); err == nil {
		t.Fatal("只有 cx/cy/w/h 没有类别通道时必须报错")
	}
}

// TestNMSDetectionsIsClassAware 按类抑制：不同类的同位置框都要留下，同类重影只留最强的。
func TestNMSDetectionsIsClassAware(t *testing.T) {
	boxes := []Detection{
		{ClassID: 0, X: 10, Y: 10, W: 100, H: 100, Confidence: 0.9},
		{ClassID: 0, X: 12, Y: 12, W: 100, H: 100, Confidence: 0.6}, // 与上一个同类的重影 → 丢
		{ClassID: 1, X: 10, Y: 10, W: 100, H: 100, Confidence: 0.8}, // 同类位置但另一类 → 留
		{ClassID: 0, X: 400, Y: 400, W: 60, H: 60, Confidence: 0.7}, // 远处 → 留
	}
	out := NMSDetections(boxes, 0.45)
	if len(out) != 3 {
		t.Fatalf("应留 3 个框（同类重影丢一个），实际 %d：%+v", len(out), out)
	}
	if out[0].Confidence < out[1].Confidence || out[1].Confidence < out[2].Confidence {
		t.Errorf("输出必须按置信度降序：%+v", out)
	}
	kept := map[int]int{}
	for _, d := range out {
		kept[d.ClassID]++
	}
	if kept[0] != 2 || kept[1] != 1 {
		t.Errorf("按类留下的分布应是 class0=2/class1=1，实际 %v", kept)
	}
}

// TestParseYoloClassNames 元数据 names 的两种写法都要解出来。
func TestParseYoloClassNames(t *testing.T) {
	if got := ParseYoloClassNames("{0: 'icon'}"); len(got) != 1 || got[0] != "icon" {
		t.Errorf("单类解析错：%v", got)
	}
	got := ParseYoloClassNames("{0: 'cat', 1: 'dog'}：一猫一狗")
	if len(got) != 2 || got[0] != "cat" || got[1] != "dog" {
		t.Errorf("多类解析错：%v", got)
	}
	if got := ParseYoloClassNames(""); len(got) != 0 {
		t.Errorf("空元数据应返回空清单，实际 %v", got)
	}
}

// TestParseYoloExportSize imgsz 按 [高, 宽] 写，返回时必须换成 (宽, 高)。
func TestParseYoloExportSize(t *testing.T) {
	cases := []struct {
		meta   string
		wantW  int
		wantH  int
		wantOK bool
	}{
		{"640", 640, 640, true},
		{"[640, 640]", 640, 640, true},
		{"[480, 640]", 640, 480, true}, // 非方阵：第一项是高
		{"[-1, -1]", 0, 0, false},
		{"", 0, 0, false},
	}
	for _, c := range cases {
		w, h, ok := ParseYoloExportSize(c.meta)
		if w != c.wantW || h != c.wantH || ok != c.wantOK {
			t.Errorf("ParseYoloExportSize(%q) = (%d,%d,%v)，期望 (%d,%d,%v)", c.meta, w, h, ok, c.wantW, c.wantH, c.wantOK)
		}
	}
}
