// Package engine 定义本地 AI 引擎的抽象层：OCR 与语义嵌入。
//
// 设计目标：用 Go 的 interface 原语实现「接口 + 实现类 + 工厂类」三件套，
// 使 mowen-go-v 能像 nuphus 那样拥有本地 PP-OCRv4（OCR）与本地语义向量
// （Candle 等价物）能力，但保持引擎可插拔、可降级。
//
// 引擎分两层：
//   - 本文件及同包非 cgo 文件为「核心层」：接口、注册表、工厂、BYOK 兜底、桩。
//     纯 Go，无 CGO，任何环境都能编译。
//   - onnx/ 子包（//go:build cgo）为「本地推理实现」：用 ONNX Runtime Go 绑定
//     忠实移植 PP-OCRv4 与 bge-small-zh。仅在具备 C 编译器（gcc）的环境编译。
//
// 工厂选型顺序（见 ocr_factory.go / embed_factory.go）：
//   本地 ONNX 引擎（若 cgo 构建且模型就绪） → BYOK 视觉兜底 → 桩（永远可用）。
package engine

import "image"

// TextBlock 是 OCR 识别出的带位置文本块。
type TextBlock struct {
	Text       string
	X, Y, W, H int
	Confidence float32
}

// OcrEngine 本地 OCR 引擎接口（接口原语）。
//
// 所有实现都必须能从一张内存图像识别文本块；Available 报告当前环境是否可用
// （例如本地模型是否就绪、BYOK 配置是否齐全），工厂据此降级。
type OcrEngine interface {
	// Name 返回引擎标识，用于日志与可观测。
	Name() string
	// Available 报告该引擎在当前环境是否可用。
	Available() bool
	// Recognize 对给定图像做 OCR，返回带位置的文本块。
	Recognize(img image.Image) ([]TextBlock, error)
}

// EmbeddingEngine 本地语义嵌入引擎接口（接口原语）。
//
// 把文本映射为定长向量，供余弦相似度做语义检索。Candle 在 nuphus 中即承担此职，
// 在 Go 侧由 ONNX BERT（bge-small-zh）等价实现。
type EmbeddingEngine interface {
	// Name 返回引擎标识。
	Name() string
	// Available 报告该引擎在当前环境是否可用。
	Available() bool
	// Dim 返回向量维度。
	Dim() int
	// Embed 把文本编码为归一化向量（作为「查询」：非对称检索模型会对文本加查询前缀）。
	Embed(text string) ([]float32, error)
	// EmbedPassage 把文本编码为归一化向量（作为「段落/候选」：非对称检索模型不加减查询前缀）。
	// 对称检索模型（如 SBERT）两种调用可等价；语义搜索的候选一律走 EmbedPassage。
	EmbedPassage(text string) ([]float32, error)
}

// Cosine 计算两个向量的余弦相似度；维度不一致或零向量返回 0。
func Cosine(a, b []float32) float32 {
	if len(a) == 0 || len(a) != len(b) {
		return 0
	}
	var dot, na, nb float32
	for i := range a {
		dot += a[i] * b[i]
		na += a[i] * a[i]
		nb += b[i] * b[i]
	}
	denom := sqrt(na) * sqrt(nb)
	if denom <= 0 {
		return 0
	}
	return dot / denom
}

func sqrt(x float32) float32 {
	if x < 0 {
		return 0
	}
	// 牛顿迭代，足够稳定且零依赖。
	guess := x
	if guess == 0 {
		return 0
	}
	for i := 0; i < 8; i++ {
		guess = 0.5 * (guess + x/guess)
	}
	return guess
}
