//go:build cgo

package onnx

import (
	"fmt"
	"path/filepath"

	ort "github.com/yalue/onnxruntime_go"
)

// bge-small-zh 的模型文件名与张量名常量见 consts.go。
// bertOutName 等张量名需与你的 ONNX 导出核对（netron）后修改 consts.go。

// OnnxBertEmbedder 是 engine.EmbeddingEngine 的本地实现类（bge-small-zh，ONNX Runtime）。
// 这是 nuphus 中 Candle/BGE 语义引擎的 Go 等价物。
type OnnxBertEmbedder struct {
	session *ort.DynamicAdvancedSession
	vocab   *vocab
	dim     int // 向量维度（从模型实际输出探测，bge-small-zh=384，避免硬编码 512 出错）
}

// NewOnnxBertEmbedder 加载 BERT 模型与词表。模型缺失时返回明确错误。
func NewOnnxBertEmbedder() (*OnnxBertEmbedder, error) {
	if err := setupOrt(); err != nil {
		return nil, err
	}
	dir, err := resolveModelsDir()
	if err != nil {
		return nil, err
	}
	if err := validateEmbedModels(dir); err != nil {
		return nil, err
	}
	session, err := ort.NewDynamicAdvancedSession(
		filepath.Join(dir, embedModelFile),
		[]string{bertInIDs, bertInMask, bertInTType},
		[]string{bertOutName},
		nil,
	)
	if err != nil {
		return nil, fmt.Errorf("加载 BERT 模型失败: %w", err)
	}
	voc, err := loadVocab(filepath.Join(dir, vocabFile))
	if err != nil {
		return nil, err
	}
	// 探测模型真实输出维度（bge-small-zh=384），避免硬编码 512 导致张量形状不匹配。
	dim, err := embedOutputDim(filepath.Join(dir, embedModelFile))
	if err != nil {
		return nil, err
	}
	return &OnnxBertEmbedder{session: session, vocab: voc, dim: dim}, nil
}

// Name 实现 engine.EmbeddingEngine。
func (e *OnnxBertEmbedder) Name() string { return "bge-onnx" }

// Available 实现 engine.EmbeddingEngine。
func (e *OnnxBertEmbedder) Available() bool {
	dir, err := resolveModelsDir()
	if err != nil {
		return false
	}
	return validateEmbedModels(dir) == nil
}

// Dim 实现 engine.EmbeddingEngine。
func (e *OnnxBertEmbedder) Dim() int { return e.dim }

// Embed 实现 engine.EmbeddingEngine：加查询前缀（非对称检索），取 [CLS] 向量并 L2 归一化。
func (e *OnnxBertEmbedder) Embed(text string) ([]float32, error) {
	return e.embedInner(queryPrefix + text)
}

// EmbedPassage 索引段落（不加查询前缀）。
func (e *OnnxBertEmbedder) EmbedPassage(text string) ([]float32, error) {
	return e.embedInner(text)
}

func (e *OnnxBertEmbedder) embedInner(text string) ([]float32, error) {
	ids, mask, ttype := e.vocab.encode(text, maxSeqLen)
	n := int64(len(ids))

	idT, err := ort.NewTensor[int64](ort.NewShape(1, n), ids)
	if err != nil {
		return nil, fmt.Errorf("创建 input_ids 失败: %w", err)
	}
	maskT, err := ort.NewTensor[int64](ort.NewShape(1, n), mask)
	if err != nil {
		return nil, fmt.Errorf("创建 attention_mask 失败: %w", err)
	}
	ttT, err := ort.NewTensor[int64](ort.NewShape(1, n), ttype)
	if err != nil {
		return nil, fmt.Errorf("创建 token_type_ids 失败: %w", err)
	}
	// 输出形状 [1, seq, dim]；最后一维为模型真实维度 e.dim（探测得到），seq 取 n。
	outT, err := ort.NewEmptyTensor[float32](ort.NewShape(1, n, int64(e.dim)))
	if err != nil {
		return nil, fmt.Errorf("创建输出张量失败: %w", err)
	}
	if err := e.session.Run(
		[]ort.Value{idT, maskT, ttT},
		[]ort.Value{outT},
	); err != nil {
		return nil, fmt.Errorf("BERT 推理失败: %w", err)
	}
	raw := outT.GetData()
	dims := outT.GetShape()
	if len(dims) != 3 {
		return nil, fmt.Errorf("不支持的 BERT 输出维度: %v", dims)
	}
	// shape = [1, seq, dim]；取第 0 个 token（[CLS]）作为句向量
	dim := int(dims[2])
	vec := raw[:dim]
	return l2Normalize(vec), nil
}

func l2Normalize(v []float32) []float32 {
	var norm float32
	for _, x := range v {
		norm += x * x
	}
	if norm > 0 {
		norm = sqrt32(norm)
		for i := range v {
			v[i] /= norm
		}
	}
	return v
}

func sqrt32(x float32) float32 {
	if x < 0 {
		return 0
	}
	g := x
	for i := 0; i < 8; i++ {
		g = 0.5 * (g + x/g)
	}
	return g
}

// embedOutputDim 探测 BGE 模型输出张量的最后一维（向量维度）。
// 用 ort.GetInputOutputInfo 读取输出形状，动态维度（seq）为 -1，取第 3 维作为嵌入维度。
func embedOutputDim(modelPath string) (int, error) {
	_, outs, err := ort.GetInputOutputInfo(modelPath)
	if err != nil {
		return 0, fmt.Errorf("探测 BGE 输出维度失败: %w", err)
	}
	if len(outs) == 0 {
		return 0, fmt.Errorf("BGE 模型无输出张量")
	}
	d := outs[0].Dimensions
	if len(d) != 3 {
		return 0, fmt.Errorf("BGE 输出维度异常: %v", d)
	}
	dim := int(d[2])
	if dim <= 0 {
		return 0, fmt.Errorf("BGE 输出维度非法: %v", d)
	}
	return dim, nil
}
