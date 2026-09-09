package engine

// NewEmbeddingEngine 是嵌入引擎的「工厂方法」：按优先级返回当前最佳可用实现。
//
// 选型顺序：
//  1. 注册表中的本地 ONNX 嵌入引擎（cgo 构建且模型就绪，由 onnx 子包 init 注册；
//     即 nuphus 中 Candle/BGE 的等价物）。
//  2. 桩（永远可用，返回空向量，保证调用方不拿到 nil）。
//
// 注：当前没有「远程 BYOK」嵌入兜底（语义向量无法用通用视觉/对话模型替代），
// 因此本地引擎缺失时直接落到桩。若后续接入 Ollama 等本地服务，可在此插入候选。
func NewEmbeddingEngine() EmbeddingEngine {
	for _, e := range registeredEmbedding() {
		if e.Available() {
			return e
		}
	}
	return StubEmbedder{}
}

// EmbedText 便捷函数：用工厂产出的嵌入引擎直接编码文本。
func EmbedText(text string) ([]float32, error) {
	return NewEmbeddingEngine().Embed(text)
}
