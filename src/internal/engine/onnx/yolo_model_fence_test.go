//go:build cgo

package onnx

import (
	"image"
	"testing"

	"github.com/mowen/mowen-go/src/internal/engine"
	ort "github.com/yalue/onnxruntime_go"
)

// 这两条判据钉的是「本包对那枚模型形状的假设还成不成立」。
//
// 为什么只能钉在模型文件上、代码里接不住它：图标那一路的解码是按**通道主序**索引的
// （engine.DecodeYoloOutput 里那句 data[c*count+i]），而通道数与候选数是从模型输出形状读的。
// 换一枚导出（比如带 80 类的通用 YOLO）时，输出形状变成 (1,85,8400) —— 解码那段照样跑得动、
// 一个错也不报，只是把「第 4 通道」当成置信度读出来，于是屏幕上的每个框都带着一串类别分数。
// 那种失效在真机上的表现是「图标点不准」，不会有任何一处报错。

// 这两条判据都从**产品那一条** iconModelPath 拿模型路径，测试自己不重做一遍查找。
//
// 为什么必须是同源：本仓那枚 icon_detect.onnx 实测住在用户数据目录（第四档），而
// .mowen/models（第二档）里没有它。测试若按「.mowen/models 优先」去找，就会出现
// 「测试找到了模型、工厂却选桩」这种两边各自成立的样子 —— 判据照样全绿（走 skip），
// 而真机上那一路从来没跑过。路径同源之后，「模型在但工厂给桩」只剩一条出路：真的坏了，
// 所以它从 skip 改成了 fail（下面那条判据）。

// TestYoloModelTensorNamesAndShape 从模型文件里**读**出输入/输出张量名与形状，再拿它们要求本包。
// 判据形状是「读出来对常量」，不是把名字抄进测试：改名时这条会指出是模型变了还是常量漂了。
func TestYoloModelTensorNamesAndShape(t *testing.T) {
	p := iconModelPath()
	if p == "" {
		t.Skipf("本机没有 %s（可设 NUPHUS_MODELS_DIR 指向放了模型文件的目录）—— 无模型可核对，本条不适用", iconModelFile)
	}
	ins, outs, err := ort.GetInputOutputInfo(p)
	if err != nil {
		t.Fatalf("读 %s 的张量信息失败：%v", p, err)
	}
	if len(ins) != 1 || len(outs) != 1 {
		t.Fatalf("模型有 %d 个输入 / %d 个输出，本包只按单入单出接线（要改的是接线，不是本条判据）", len(ins), len(outs))
	}
	if ins[0].Name != yoloInName {
		t.Errorf("输入张量名漂了：模型给的是 %q，本包按 %q 接线 —— 建会话会直接失败", ins[0].Name, yoloInName)
	}
	if outs[0].Name != yoloOutName {
		t.Errorf("输出张量名漂了：模型给的是 %q，本包按 %q 读结果", outs[0].Name, yoloOutName)
	}

	// 输入必须是 1x3x640x640：预处理那段硬按这个形状铺张量（engine.YoloInputSize 与 3 通道）。
	wantIn := []int64{1, 3, int64(engine.YoloInputSize), int64(engine.YoloInputSize)}
	if !sameDims(ins[0].Dimensions, wantIn) {
		t.Errorf("输入形状是 %v，与本包铺的 %v 不一致 —— 换导出尺寸要连 preprocessYolo 一起改", ins[0].Dimensions, wantIn)
	}
	// 输出必须是 (1, C>=5, N)：C 是通道主序的那一维，5 是 cx/cy/w/h/conf。
	// 80 类的通用 YOLO 导出会给 C=85 —— 那条不报错但会把类别分数当置信度，所以这一格必须拦住。
	if len(outs[0].Dimensions) != 3 {
		t.Fatalf("输出维度是 %v，本包的解码只认 (1,C,N) 那一种形状", outs[0].Dimensions)
	}
	if ch := outs[0].Dimensions[1]; ch < 5 {
		t.Errorf("输出通道数是 %d（<5），那就没有 cx/cy/w/h/conf 五段可读", ch)
	} else if ch != 5 {
		t.Errorf("输出通道数是 %d 而不是 5：这枚导出带逐类概率，engine.DecodeYoloOutput 按「第 4 通道是置信度」读会读错 —— 需要的是单类 UI 模型", ch)
	}
	if n := outs[0].Dimensions[2]; n <= 0 {
		t.Errorf("候选数读出 %d", n)
	}
}

func sameDims(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestYoloDetectRunsOnRealModel 在真模型上跑一次前向，只钉两条**结构性**的判据：
// 每个框都落在画面内、宽高都至少 1。这两条是 preprocessYolo 与 DecodeYoloOutput 那对
// 逐轴缩放的反变换是否同源的唯一实测出口 —— 只在本包合成数据上测不到的那一半。
//
// 不钉「检出多少个框」：合成纯色图上模型给什么就是什么，钉数字等于钉一次运气。
func TestYoloDetectRunsOnRealModel(t *testing.T) {
	if iconModelPath() == "" {
		t.Skip("本机没有图标检测模型，本条不适用")
	}
	d := engine.NewIconDetector()
	if !d.Available() {
		t.Fatalf("模型文件在（iconModelPath 给得出），工厂却选中 %s —— 注册链或降级判据漂了", d.Name())
	}
	if d.Name() != (&YoloOnnx{}).Name() {
		t.Errorf("工厂选中的是 %s，不是本包那台 %s", d.Name(), (&YoloOnnx{}).Name())
	}
	const w, h = 320, 200
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	boxes, err := d.Detect(img)
	if err != nil {
		t.Fatalf("真模型上一次前向失败：%v", err)
	}
	for _, b := range boxes {
		if b.X < 0 || b.Y < 0 || b.W < 1 || b.H < 1 || b.X+b.W > w || b.Y+b.H > h {
			t.Errorf("框越界或尺寸为 0：(%d,%d,%d,%d) 不在 %dx%d 画面内（检测器 %s）", b.X, b.Y, b.W, b.H, w, h, d.Name())
		}
		if b.Confidence < engine.YoloConfThreshold {
			t.Errorf("检出框的置信度 %v 低于阈值 %v —— 阈值那一步漏了", b.Confidence, engine.YoloConfThreshold)
		}
	}
}
