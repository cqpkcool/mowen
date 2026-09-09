//go:build cgo

package onnx

import "github.com/mowen/mowen-go/src/internal/engine"

// init 在 cgo 构建下把本地推理引擎注册到 engine 的工厂注册表。
// 注册时不强制模型就绪：Available() 会在工厂选型时被调用，缺失时工厂自动降级
// 到 BYOK 兜底（OCR）或桩（嵌入）。因此即使模型未下载，程序也能正常启动。
func init() {
	if ocr, err := NewPaddleOcrOnnx(); err == nil {
		engine.RegisterOcr(ocr)
	}
	if emb, err := NewOnnxBertEmbedder(); err == nil {
		engine.RegisterEmbedding(emb)
	}
}
