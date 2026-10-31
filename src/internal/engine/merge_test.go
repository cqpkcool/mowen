package engine

import (
	"image"
	"testing"
)

// 这一族的用例全在合成数据上跑：合并层不吃像素、不吃模型，只吃两个矩形列表。
// 所以每一条判据都必须能给出**精确**的期望值 —— 一旦改成「拿真截图看个大概」，
// 这一层就再也没有东西能钉住它的算术了。

func blk(text string, x, y, w, h int, conf float32) TextBlock {
	return TextBlock{Text: text, X: x, Y: y, W: w, H: h, Confidence: conf}
}

func box(x, y, w, h int, conf float32) IconBox {
	return IconBox{Label: "icon", X: x, Y: y, W: w, H: h, Confidence: conf}
}

// TestRectIoUKnownValues 钉 IoU 的算术本身：四个已知值 + 边贴边那一格。
// 「交集为 0」与「IoU 为 0」不是一回事：两块只贴边时交集宽为 0，面积算出来也是 0，
// 但union 不为 0 —— 少了那条早退，除法照跑、结果一样是 0，所以这一格要靠**区间**而不是这一格来钉。
func TestRectIoUKnownValues(t *testing.T) {
	for _, tc := range []struct {
		name string
		a, b rect
		want float32
	}{
		{"同一块", rect{0, 0, 10, 10}, rect{0, 0, 10, 10}, 1.0},
		{"完全不相交", rect{0, 0, 10, 10}, rect{100, 100, 10, 10}, 0},
		{"贴边（交集宽为 0）", rect{0, 0, 10, 10}, rect{10, 0, 10, 10}, 0},
		{"一半重叠", rect{0, 0, 10, 10}, rect{5, 0, 10, 10}, 1.0 / 3.0},
		{"包含（小在大里）", rect{0, 0, 10, 10}, rect{2, 2, 4, 4}, 16.0 / 100.0},
	} {
		if got := rectIoU(tc.a, tc.b); got != tc.want {
			t.Errorf("%s：IoU 应为 %.6f，得到 %.6f", tc.name, tc.want, got)
		}
	}
}

// TestMergeThresholdIsStrict 钉判决线是**严格大于**：恰为 0.3 不合并。
// 三格是同一对尺寸只差一个平移量，把 > 写成 >= 只会让中间那格变红。
func TestMergeThresholdIsStrict(t *testing.T) {
	// a 与 b 都是 13x10（各 130），交集 = 平移后的重叠宽 * 10。
	// 平移 7 → 交集 60 → 60/200 = 0.3（恰等于阈值，不合并）
	// 平移 6 → 交集 70 → 70/210 ≈ 0.333（合并）
	// 平移 8 → 交集 50 → 50/210 ≈ 0.238（不合并）
	for _, tc := range []struct {
		shift int
		merge bool
	}{
		{7, false},
		{6, true},
		{8, false},
	} {
		got := Merge([]TextBlock{blk("确定", 0, 0, 13, 10, 0.9)}, []IconBox{box(tc.shift, 0, 13, 10, 0.8)})
		if !tc.merge {
			if len(got) != 2 {
				t.Errorf("平移 %d：不该合并，应留两条重影，得到 %d 条：%+v", tc.shift, len(got), got)
				continue
			}
			if got[0].Source != SourceOcr || got[1].Source != SourceIcon {
				t.Errorf("平移 %d：两条的来源应为 ocr 与 icon，得到 %q 与 %q", tc.shift, got[0].Source, got[1].Source)
			}
			continue
		}
		if len(got) != 1 {
			t.Errorf("平移 %d：应合并成一条，得到 %d 条：%+v", tc.shift, len(got), got)
			continue
		}
		if got[0].Source != SourceBoth {
			t.Errorf("平移 %d：应判为 both，得到 %q", tc.shift, got[0].Source)
		}
	}
}

// TestMergeTakesIconRectAndMeansConfidence 钉合并那条的两个读数：外接框取**图标那一条**、
// 置信度取两路的均值。两条各是一个后果：拿文字外接框会让点击偏到字上（按钮的图标区点不到），
// 只取一路的置信度会让模型看到比实际更高的把握。
func TestMergeTakesIconRectAndMeansConfidence(t *testing.T) {
	got := Merge([]TextBlock{blk("确定", 45, 45, 40, 25, 0.25)}, []IconBox{box(40, 40, 50, 30, 0.75)})
	if len(got) != 1 {
		t.Fatalf("应合并成一条，得到 %d 条：%+v", len(got), got)
	}
	e := got[0]
	if e.X != 40 || e.Y != 40 || e.W != 50 || e.H != 30 {
		t.Errorf("合并后的外接框应取图标那一条 (40,40,50,30)，得到 (%d,%d,%d,%d)", e.X, e.Y, e.W, e.H)
	}
	// 两路各取一个二进制可精确表示的值，均值 0.5 才是逐位可比的（float32 的 0.7 根本不存在）。
	if e.Confidence != 0.5 {
		t.Errorf("置信度应是两路均值 0.5，得到 %v", e.Confidence)
	}
	if e.Text != "确定" || e.Source != SourceBoth {
		t.Errorf("合并那条应带文字且来源为 both，得到 %+v", e)
	}
	if e.CenterX() != 65 || e.CenterY() != 55 {
		t.Errorf("中心点应按图标框算 (65,55)，得到 (%d,%d)", e.CenterX(), e.CenterY())
	}
}

// TestMergeGreedyBestUnused 钉「先到先得 + 一图框只配一次」这两半：
// 两块文字抢一枚图标框时，IoU 高的那块拿到；落选的那块留成独立的文字条，
// 而不是把已用过的框再分一次（那会让两条元素指向同一个可点区）。
func TestMergeGreedyBestUnused(t *testing.T) {
	// 图标框 20x20 在 (0,0)。文字 A 与它高度重合，文字 B 只蹭到一点。
	blocks := []TextBlock{blk("乙", 15, 15, 20, 20, 0.5), blk("甲", 1, 1, 18, 18, 0.5)}
	icons := []IconBox{box(0, 0, 20, 20, 0.9)}
	got := Merge(blocks, icons)
	if len(got) != 2 {
		t.Fatalf("应剩两条（一条合并、一条独立文字），得到 %d 条：%+v", len(got), got)
	}
	if got[0].Text != "乙" || got[0].Source != SourceOcr {
		t.Errorf("排在前面的那块应先挑，得到 %+v", got[0])
	}
	if got[1].Text != "甲" || got[1].Source != SourceBoth {
		t.Errorf("IoU 更高的那块才该拿到框，得到 %+v", got[1])
	}
	// id 是输出位置，不是输入下标：这里输出第 0 条对应输入下标 0、第 1 条对应输入下标 1，
	// 但顺序换了（blocks 里甲在后），所以 id 必须跟着输出走。
	if got[0].ID != 0 || got[1].ID != 1 {
		t.Errorf("id 应按输出顺序连续编号，得到 %d 与 %d", got[0].ID, got[1].ID)
	}
}

// TestMergePicksMostOverlappingIcon 钉「一块文字对着多枚图标时选重叠最高的那枚」。
//
// 上面那条贪心用例只给了**一枚**图标，所以它钉的是「挑的顺序」和「用过的不再抢」，
// 钉不到 best 那一步 —— 把 best 的更新拿掉（谁最后过线就选谁）在那条夹具里一字不差。
// 这一格补的就是那一步：A 完全重合、B 只重叠一半，且 A 排在前面，
// 于是「最高」与「最后过线」给出两个不同的答案。
//
// 后果是可见的：合并后那条元素的外接框取自图标框，选错一枚等于往隔壁图标上点。
func TestMergePicksMostOverlappingIcon(t *testing.T) {
	// 文字 (0,0,20,20)；A 与它完全重合（IoU=1），B 往左挪 8（重叠 12x20，IoU=240/560≈0.43）。
	got := Merge([]TextBlock{blk("提交", 0, 0, 20, 20, 0.8)},
		[]IconBox{box(0, 0, 20, 20, 0.9), box(-8, 0, 20, 20, 0.9)})
	if len(got) != 2 {
		t.Fatalf("应剩两条（一条合并、一枚没被抢走的图标），得到 %d 条：%+v", len(got), got)
	}
	if got[0].Source != SourceBoth || got[0].X != 0 || got[0].W != 20 {
		t.Errorf("合并那条应吃 A 那枚框（(0,0,20,20)），得到 %+v —— 贪心没记 best 时会选成最后过线的 B", got[0])
	}
	if got[1].Source != SourceIcon || got[1].X != -8 {
		t.Errorf("剩下的那枚应是没被抢走的 B（x=-8），得到 %+v", got[1])
	}
}

// TestMergeIdsAreOutputOrder 单独钉那一条：输入被打乱时 id 仍是 0..n-1 的输出序。
func TestMergeIdsAreOutputOrder(t *testing.T) {
	got := Merge([]TextBlock{blk("a", 0, 0, 10, 10, 1), blk("b", 100, 100, 10, 10, 1)},
		[]IconBox{box(300, 300, 20, 20, 1)})
	if len(got) != 3 {
		t.Fatalf("三块互不相交，应留三条，得到 %d", len(got))
	}
	for i, e := range got {
		if e.ID != i {
			t.Fatalf("第 %d 条的 id 应为 %d，得到 %d", i, i, e.ID)
		}
	}
}

// TestMergeIconOnlyHasNoText 钉「有框没字」那一条的形状：kind 是 icon、text 是空、
// 来源是 icon。空文字与「没有文字」在 JSON 里分不出来，靠的就是 source 这一格。
func TestMergeIconOnlyHasNoText(t *testing.T) {
	got := Merge(nil, []IconBox{box(1, 2, 3, 4, 0.55)})
	if len(got) != 1 {
		t.Fatalf("应有一条，得到 %d", len(got))
	}
	e := got[0]
	if e.Kind != KindIcon || e.Text != "" || e.Source != SourceIcon || e.Confidence != 0.55 {
		t.Errorf("图标独条形状不对：%+v", e)
	}
}

// TestMergeClampsNegativeSize 钉那处收口：负宽高会让面积为负，
// 而两个负面积的框做除法时**负负得正**，会把毫不相干的两块并成一条。
func TestMergeClampsNegativeSize(t *testing.T) {
	got := Merge([]TextBlock{blk("x", 0, 0, -100, -100, 1)}, []IconBox{box(500, 500, 10, 10, 1)})
	if len(got) != 2 {
		t.Fatalf("负尺寸的文字块与远处的图标框不该合并，得到 %d 条：%+v", len(got), got)
	}
	if got[0].W != 0 || got[0].H != 0 {
		t.Errorf("输出里不该留下负宽高，得到 %dx%d", got[0].W, got[0].H)
	}
}

// ───────────────────────── kind 推断 ─────────────────────────

func TestInferKindRules(t *testing.T) {
	for _, tc := range []struct {
		name, text string
		w, h       int
		want       ElementKind
	}{
		// 规则 1：长宽比 > 3 → 输入框。这一条要在关键词之前，否则下面那格「请输入」
		// 那种又长又窄的占位符会被后面的字数规则抢走。
		{"窄长条", "test", 300, 25, KindInput},
		{"比例恰为 3（不严格大于）", "ab", 30, 10, KindButton},
		// 规则 2：关键词。
		{"请输入内容", "请输入内容", 50, 30, KindInput},
		{"用户名标签", "用户名", 60, 20, KindInput},
		{"密码标签", "密码", 60, 20, KindInput},
		{"搜索框", "搜索", 20, 20, KindInput},
		{"英文大写 PASSWORD", "PASSWORD", 60, 20, KindInput},
		// 规则 3：1~4 字且不带标点 → 按钮。
		{"两字按钮", "确认", 40, 25, KindButton},
		{"四字按钮（上界内）", "立即提交", 60, 30, KindButton},
		{"五字（上界外一格：4 才是线，放成 5 这格就绿了）", "这是一行字", 80, 40, KindText},
		{"带全角句号", "确认。", 40, 25, KindText},
		{"带 ASCII 加号（Unicode 类别不算标点）", "确认+", 40, 25, KindText},
		{"带 ASCII 货币符（同样不在 Unicode 的标点类里）", "$100", 40, 25, KindText},
		{"带全角货币符（既不在 ASCII 段也不在列出的 16 枚里）", "￥100", 40, 25, KindButton},
		{"五字正文", "这是一行正文", 80, 40, KindText},
		{"空文字", "", 40, 25, KindText},
		{"只有空格", "   ", 40, 25, KindText},
	} {
		if got := inferKind(tc.text, tc.w, tc.h); got != tc.want {
			t.Errorf("%s：inferKind(%q, %dx%d) 应为 %q，得到 %q", tc.name, tc.text, tc.w, tc.h, tc.want, got)
		}
	}
}

// TestInferKindZeroHeight 钉那条除零闸：h=0 时长宽比根本不该算（除零给 +Inf 会把一切判成输入框）。
func TestInferKindZeroHeight(t *testing.T) {
	if got := inferKind("确认", 40, 0); got != KindButton {
		t.Errorf("h=0 时应跳过长宽比那条规则，得到 %q", got)
	}
}

// TestMergeDrivesKindFromIconRect 钉 kind 用的是**图标框**的尺寸，不是文字框的：
// 文字框 45x10（长宽比 4.5，按它算会判成输入框）、图标框 30x10（比值恰 3.0，不过那条线），
// 两块 IoU = 300/450 ≈ 0.67 会合并。kind 判成 button 才说明几何取的是图标那一份。
// 这一格是「合并那条取哪一份几何」在 kind 上的第二个读者（第一个是外接框本身）。
func TestMergeDrivesKindFromIconRect(t *testing.T) {
	got := Merge([]TextBlock{blk("确定", 0, 0, 45, 10, 0.9)}, []IconBox{box(0, 0, 30, 10, 0.9)})
	if len(got) != 1 {
		t.Fatalf("两块区域高度重合，应合并，得到 %+v", got)
	}
	if got[0].Kind != KindButton {
		t.Errorf("kind 应按图标框 (30x10) 判成 button，得到 %q", got[0].Kind)
	}
	if got[0].W != 30 || got[0].H != 10 {
		t.Errorf("外接框应取图标那一条 30x10，得到 %dx%d", got[0].W, got[0].H)
	}
}

// ───────────────────────── MergeDetect ─────────────────────────

// fakeOcr / fakeIcon 是这一层的两个假实现：只报预设好的结果，不碰任何模型或像素。
type fakeOcr struct {
	blocks []TextBlock
	err    error
	avail  bool
}

func (f fakeOcr) Name() string { return "fake-ocr" }

func (f fakeOcr) Available() bool { return f.avail }

func (f fakeOcr) Recognize(image.Image) ([]TextBlock, error) { return f.blocks, f.err }

type fakeIcon struct {
	boxes []IconBox
	err   error
	avail bool
}

func (f fakeIcon) Name() string { return "fake-icon" }

func (f fakeIcon) Available() bool { return f.avail }

func (f fakeIcon) Detect(image.Image) ([]IconBox, error) { return f.boxes, f.err }

func TestMergeDetectIconUnavailableKeepsOcr(t *testing.T) {
	ocr := fakeOcr{blocks: []TextBlock{blk("确定", 0, 0, 20, 20, 0.9)}, avail: true}
	merged, ocrCount, iconCount, ocrAvail, iconAvail, err := MergeDetect(nil, ocr, fakeIcon{avail: false})
	if err != nil {
		t.Fatalf("图标路不可用不该是错误：%v", err)
	}
	if len(merged) != 1 || merged[0].Source != SourceOcr {
		t.Errorf("应退化成只有 OCR 的那一路，得到 %+v", merged)
	}
	if ocrCount != 1 || iconCount != 0 {
		t.Errorf("读数应为 ocr=1 icon=0，得到 %d 与 %d", ocrCount, iconCount)
	}
	if !ocrAvail || iconAvail {
		t.Errorf("可用性应如实报 ocr=true icon=false，得到 %v 与 %v", ocrAvail, iconAvail)
	}
}

func TestMergeDetectMergesBothPaths(t *testing.T) {
	ocr := fakeOcr{blocks: []TextBlock{blk("确定", 2, 2, 16, 16, 0.9)}, avail: true}
	ic := fakeIcon{boxes: []IconBox{box(0, 0, 20, 20, 0.7)}, avail: true}
	merged, ocrCount, iconCount, _, iconAvail, err := MergeDetect(nil, ocr, ic)
	if err != nil {
		t.Fatalf("两路都可用时不该报错：%v", err)
	}
	if len(merged) != 1 || merged[0].Source != SourceBoth || merged[0].Kind != KindButton {
		t.Errorf("应合并成一条 button，得到 %+v", merged)
	}
	if ocrCount != 1 || iconCount != 1 || !iconAvail {
		t.Errorf("读数应为 ocr=1 icon=1 available=true，得到 %d/%d/%v", ocrCount, iconCount, iconAvail)
	}
}

// TestMergeDetectIconErrorStillReturnsOcr 钉那条「图标失败不带走文字」：
// 这一路是可选增强，它炸了调用方仍要拿到 OCR 的结果与一个错误读数（而不是空列表）。
func TestMergeDetectIconErrorStillReturnsOcr(t *testing.T) {
	ocr := fakeOcr{blocks: []TextBlock{blk("确定", 0, 0, 20, 20, 0.9)}, avail: true}
	merged, ocrCount, iconCount, _, iconAvail, err := MergeDetect(nil, ocr, fakeIcon{avail: true, err: image.ErrFormat})
	if err == nil {
		t.Fatalf("图标那一路的错误必须报出去")
	}
	if len(merged) != 1 || merged[0].Source != SourceOcr {
		t.Errorf("OCR 结果不能因图标失败而丢掉，得到 %+v", merged)
	}
	if ocrCount != 1 || iconCount != 0 || iconAvail {
		t.Errorf("读数应为 ocr=1 icon=0 available=false，得到 %d/%d/%v", ocrCount, iconCount, iconAvail)
	}
}

// TestMergeDetectOcrErrorPropagates 钉另一头：OCR 是承重的那一路，它失败就没有可给的东西了
// （返回空 + 错误，而不是静默返回一份只有图标的结果 —— 那份的 kind 全会被判成 icon）。
func TestMergeDetectOcrErrorPropagates(t *testing.T) {
	merged, _, _, _, _, err := MergeDetect(nil, fakeOcr{err: image.ErrFormat}, fakeIcon{avail: true})
	if err == nil {
		t.Fatalf("OCR 失败必须报错")
	}
	if merged != nil {
		t.Errorf("OCR 失败时不该给出任何合并结果，得到 %+v", merged)
	}
}

// TestStubIconDetectorReportsUnavailable 钉桩那一条与两个兄弟桩**相反**的口径：
// OCR/嵌入的桩 Available 为 true（它们有兜底语义），图标桩必须为 false ——
// 否则纯 Go 那份二进制会报「图标这一路可用」，模型据此得出「这窗口没按钮」。
func TestStubIconDetectorReportsUnavailable(t *testing.T) {
	var s StubIconDetector
	if s.Available() {
		t.Error("StubIconDetector.Available 应为 false")
	}
	boxes, err := s.Detect(nil)
	if err != nil || len(boxes) != 0 {
		t.Errorf("桩应返回空且不报错，得到 %+v / %v", boxes, err)
	}
	if s.Name() != "stub" {
		t.Errorf("桩的名字应是 stub，得到 %q", s.Name())
	}
}

// TestNewIconDetectorFallsBackToStub 钉工厂在无注册项时给出桩（调用方永远拿不到 nil）。
// 有注册项那一支在 onnx 子包那边，纯 Go 构建里结构上不可达，所以这里只能钉这一支。
func TestNewIconDetectorFallsBackToStub(t *testing.T) {
	if len(registeredIconDetectors()) != 0 {
		t.Skip("本构建里有注册的图标检测器，工厂不该给桩")
	}
	if d := NewIconDetector(); d.Available() || d.Name() != "stub" {
		t.Errorf("应降级到桩，得到 %T（available=%v）", d, d.Available())
	}
}
