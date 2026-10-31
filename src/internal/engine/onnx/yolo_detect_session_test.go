//go:build cgo

package onnx

import (
	"image"
	"image/color"
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/engine"
)

// TestYoloDetectSessionReadsModelFacts 通用检测会话从盘上那枚模型读出的三件事与登记表一致。
//
// 这一格兜的是「类名 / 输入尺寸 / 张量名都来自文件而不是常量」这条承诺：
// 类名读错时框照样画、只是名字语义全错；输入尺寸读错时所有框按错误的轴缩放。
func TestYoloDetectSessionReadsModelFacts(t *testing.T) {
	p := yoloModelOrSkip(t)
	s, err := NewYoloDetectSession(p)
	if err != nil {
		t.Fatalf("按 %s 建检测会话失败：%v", p, err)
	}
	defer s.Close()

	names := s.ClassNames()
	if len(names) != 1 || names[0] != yoloModelClassName {
		t.Errorf("类名表 = %v，登记的是 [%s]：元数据 names 那一项没读对", names, yoloModelClassName)
	}
	if w, h := s.InputSize(); w != engine.YoloInputSize || h != engine.YoloInputSize {
		t.Errorf("输入尺寸 = %dx%d，登记的是 %dx%d：预处理会按错的尺寸铺张量",
			w, h, engine.YoloInputSize, engine.YoloInputSize)
	}
	if s.inName != yoloInName || s.outName != yoloOutName {
		t.Errorf("张量名 = %s/%s，登记的是 %s/%s：名字来自模型文件，换模型时这里必须先红",
			s.inName, s.outName, yoloInName, yoloOutName)
	}
}

// TestYoloDetectSessionDetectContract 真模型跑一次前向：不承诺检出什么，
// 只承诺「不报错、每个框都落在画面内、名字来自类名表、分数不低于阈值」。
//
// 纯色画面上断言「零个框」会把模型准确率钉进判据 —— 那是模型的事，不是这段代码的事；
// 反过来，一条真实存在的「框跑到画面外」「名字都是空」的失效就没有任何判据拦得住，
// 所以下面按契约判，不按检出数量判。
func TestYoloDetectSessionDetectContract(t *testing.T) {
	p := yoloModelOrSkip(t)
	s, err := NewYoloDetectSession(p)
	if err != nil {
		t.Fatalf("建检测会话失败：%v", err)
	}
	defer s.Close()

	const fw, fh = 320, 180
	img := image.NewRGBA(image.Rect(0, 0, fw, fh))
	for y := 0; y < fh; y++ {
		for x := 0; x < fw; x++ {
			img.Set(x, y, color.RGBA{R: uint8(x), G: uint8(y), B: 128, A: 255})
		}
	}
	// 阈值取 0.01 而不是 0.25：这张合成图上没有真图标，阈值一高就是零个框，
	// 下面那圈契约断言一次都跑不到 —— 测试全绿但不证明任何事。压低阈值的目的是
	// 让解码、换坐标、补类名这三段都真的被执行到。
	const conf = float32(0.01)
	boxes, err := s.Detect(img, conf, engine.DefaultDetectNmsIoUThreshold)
	if err != nil {
		t.Fatalf("检测失败：%v", err)
	}
	t.Logf("在 %dx%d 的渐变噪声图上检出 %d 个框", fw, fh, len(boxes))
	if len(boxes) == 0 {
		t.Fatalf("阈值压到 %.2f 仍是零个框：解码或坐标还原那一段可能整段没跑", conf)
	}
	for i, b := range boxes {
		if b.W <= 0 || b.H <= 0 {
			t.Errorf("第 %d 个框宽高非正：%+v", i, b)
		}
		if b.X < 0 || b.Y < 0 || b.X+b.W > fw || b.Y+b.H > fh {
			t.Errorf("第 %d 个框跑出画面：%+v（画面 %dx%d）", i, b, fw, fh)
		}
		if b.Confidence < conf {
			t.Errorf("第 %d 个框分数 %.3f 低于阈值 %.2f：阈值那一层漏了", i, b.Confidence, conf)
		}
		if b.Label == "" {
			t.Errorf("第 %d 个框没有类名：ClassID=%d，类名表=%v", i, b.ClassID, s.ClassNames())
		}
	}
}

// TestYoloDetectSessionRejectsMissingModel 路径写错时在构造期报错（而不是首次推理时）。
func TestYoloDetectSessionRejectsMissingModel(t *testing.T) {
	if err := setupOrt(); err != nil {
		t.Skipf("本机 onnxruntime 不可用（%v），构造期错误这条不适用", err)
	}
	missing := filepath.Join(t.TempDir(), "not-a-model.onnx")
	if _, err := NewYoloDetectSession(missing); err == nil {
		t.Fatalf("路径 %s 不存在，构造却成功了：坏路径会活到首次推理才炸", missing)
	}
}

// TestYoloDetectSessionCloseIsIdempotent Close 重复调用安全，关闭后 Detect 显式报错。
//
// 工具层是 defer Close；一个 panic 的 Close 会让每次检测都多一条崩溃路径，
// 而「关掉之后还能跑」则意味着会话被悄悄重建，Close 那条内存承诺成了空话。
func TestYoloDetectSessionCloseIsIdempotent(t *testing.T) {
	p := yoloModelOrSkip(t)
	s, err := NewYoloDetectSession(p)
	if err != nil {
		t.Fatalf("建检测会话失败：%v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("首次 Close 报错：%v", err)
	}
	if err := s.Close(); err != nil {
		t.Fatalf("重复 Close 报错：%v", err)
	}
	if _, err := s.Detect(image.NewRGBA(image.Rect(0, 0, 32, 32)), 0.5, 0.45); err == nil {
		t.Fatalf("关闭后的会话仍能推理：Close 没有真的生效")
	}
}
