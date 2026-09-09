package engine

// StubEmbedder 永远可用的空实现：本地嵌入引擎不可用时的最终降级，
// 保证调用方永远拿得到一个非 nil 的 EmbeddingEngine。向量维度为 0，Embed 返回空向量。
type StubEmbedder struct{}

// Name 实现 EmbeddingEngine。
func (StubEmbedder) Name() string { return "stub" }

// Available 实现 EmbeddingEngine：桩永远可用。
func (StubEmbedder) Available() bool { return true }

// Dim 实现 EmbeddingEngine：桩维度为 0。
func (StubEmbedder) Dim() int { return 0 }

// Embed 实现 EmbeddingEngine：返回空向量。
func (StubEmbedder) Embed(_ string) ([]float32, error) { return nil, nil }

// EmbedPassage 实现 EmbeddingEngine：返回空向量（桩与 Embed 等价）。
func (StubEmbedder) EmbedPassage(_ string) ([]float32, error) { return nil, nil }
