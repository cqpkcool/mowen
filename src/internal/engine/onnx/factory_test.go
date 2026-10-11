//go:build cgo

package onnx

import (
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"testing"

	"github.com/mowen/mowen-go/src/internal/engine"
)

// ocrModelsReady 返回模型三件套是否就绪（未就绪时调用方跳过而非误报）。
func ocrModelsReady(t *testing.T) {
	t.Helper()
	dir, err := resolveModelsDir()
	if err != nil {
		t.Skipf("未找到模型目录，跳过（%v）", err)
	}
	if err := validateOcrModels(dir); err != nil {
		t.Skipf("OCR 模型未就绪，跳过（%v）", err)
	}
}

// TestFactorySelectsLocalOcr 验证模型三件套就绪时，工厂选型会选中本地 PP-OCRv4
// 而非 BYOK/桩。模型缺失时本测试跳过（此时工厂降级是预期行为，见 ocr_factory.go）。
func TestFactorySelectsLocalOcr(t *testing.T) {
	ocrModelsReady(t)
	ocr := engine.NewOcrEngine()
	if ocr.Name() != "paddle-ocr-onnx" {
		t.Fatalf("工厂应选中本地 PP-OCRv4，实际选中 %q", ocr.Name())
	}
}

// TestRecognizeRealImage 用真实截图验证「检测→识别→解码」全链路能产出非空文本。
// 默认跳过；设置 MOWEN_OCR_TEST_IMAGE=<图片路径> 后运行（避免 CI/无模型环境误报）。
func TestRecognizeRealImage(t *testing.T) {
	img := os.Getenv("MOWEN_OCR_TEST_IMAGE")
	if img == "" {
		t.Skip("未设置 MOWEN_OCR_TEST_IMAGE，跳过真图识别")
	}
	ocrModelsReady(t)
	f, err := os.Open(img)
	if err != nil {
		t.Fatalf("打开测试图片失败: %v", err)
	}
	defer f.Close()
	decoded, _, err := image.Decode(f)
	if err != nil {
		t.Fatalf("解码测试图片失败: %v", err)
	}
	ocr := engine.NewOcrEngine()
	if ocr.Name() != "paddle-ocr-onnx" {
		t.Fatalf("工厂应选中本地 PP-OCRv4，实际选中 %q", ocr.Name())
	}
	blocks, err := ocr.Recognize(decoded)
	if err != nil {
		t.Fatalf("识别失败: %v", err)
	}
	if len(blocks) == 0 {
		t.Fatal("识别结果为空（期望真实截图至少能识别出若干文本块）")
	}
	t.Logf("engine=%s blocks=%d 首块=%q", ocr.Name(), len(blocks), blocks[0].Text)
}
