package engine

// 本文件实现「工厂类」的注册表：cgo 构建下的 onnx 子包在 init() 时把本地推理
// 引擎注册进来；工厂按优先级从注册表挑选可用实现。非 cgo 构建时注册表为空，
// 工厂自动降级到 BYOK 兜底或桩。

// ocrRegistry 由 onnx 子包（//go:build cgo）填充的本地 OCR 引擎列表。
var ocrRegistry []OcrEngine

// embedRegistry 由 onnx 子包（//go:build cgo）填充的本地嵌入引擎列表。
var embedRegistry []EmbeddingEngine

// RegisterOcr 供 cgo 构建的本地 OCR 引擎在 init 时调用，注册自身。
func RegisterOcr(e OcrEngine) {
	ocrRegistry = append(ocrRegistry, e)
}

// RegisterEmbedding 供 cgo 构建的本地嵌入引擎在 init 时调用，注册自身。
func RegisterEmbedding(e EmbeddingEngine) {
	embedRegistry = append(embedRegistry, e)
}

// registeredOcr 返回已注册的本地 OCR 引擎（按注册顺序）。
func registeredOcr() []OcrEngine { return ocrRegistry }

// registeredEmbedding 返回已注册的本地嵌入引擎（按注册顺序）。
func registeredEmbedding() []EmbeddingEngine { return embedRegistry }
