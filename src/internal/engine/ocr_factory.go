package engine

import "image"

// NewOcrEngine 是 OCR 引擎的「工厂方法」：按优先级返回当前最佳可用实现。
//
// 选型顺序：
//  1. 注册表中的本地 ONNX 引擎（cgo 构建且模型就绪，由 onnx 子包 init 注册）。
//  2. BYOK 视觉模型兜底（环境变量已配置 API Key 与模型）。
//  3. 桩（永远可用，返回空结果，保证调用方不拿到 nil）。
//
// 调用方无需关心背后是本地 PP-OCRv4 还是远程视觉模型——统一通过 OcrEngine 接口交互。
func NewOcrEngine() OcrEngine {
	for _, e := range registeredOcr() {
		if e.Available() {
			return e
		}
	}
	if byok := NewByokVisionOcr(); byok.Available() {
		return byok
	}
	return StubOcr{}
}

// RecognizeImage 便捷函数：用工厂产出的 OCR 引擎直接识别一张图像。
func RecognizeImage(img image.Image) ([]TextBlock, error) {
	return NewOcrEngine().Recognize(img)
}
