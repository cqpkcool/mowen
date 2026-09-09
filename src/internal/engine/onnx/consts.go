// 本文件为纯 Go（无 CGO），定义 onnx 子包共享的模型文件名与张量名常量，
// 使 download.go 在 CGO 禁用构建下也能独立编译（其余推理文件带 //go:build cgo）。

package onnx

// PP-OCRv4 模型文件名。
const (
	detModelFile = "ch_PP-OCRv4_det.onnx"
	recModelFile = "ch_PP-OCRv4_rec.onnx"
	dictFile     = "ch_PP-OCR_keys_v1.txt"

	embedModelFile = "bge-small-zh.onnx"
	vocabFile      = "vocab.txt"
)

// ONNX 张量名。下列名称已用 onnxruntime 的 GetInputOutputInfo 对实际下载模型
// （RapidAI/RapidOCR 导出的 PP-OCRv4 det/rec）核对过：
//   det: IN "x"            OUT "sigmoid_0.tmp_0"
//   rec: IN "x"            OUT "softmax_11.tmp_0"   ← 注意：不是 Paddle 原版
//                                                  "save_infer_model/scale_0.tmp_1"，
//                                                  RapidOCR 导出把输出改名为 softmax_11.tmp_0
//   bge: IN input_ids/attention_mask/token_type_ids  OUT "last_hidden_state"
// 若换用其他来源的导出模型，请先用 GetInputOutputInfo 核对再改这里。
const (
	detInName  = "x"
	detOutName = "sigmoid_0.tmp_0"
	recInName  = "x"
	recOutName = "softmax_11.tmp_0"

	bertInIDs   = "input_ids"
	bertInMask  = "attention_mask"
	bertInTType = "token_type_ids"
	bertOutName = "last_hidden_state"
)

// 嵌入相关常量。
//
// 注意：向量维度不再硬编码，而是在 NewOnnxBertEmbedder 时通过
// embedOutputDim 从模型实际输出探测（bge-small-zh=384），避免硬编码 512 导致张量形状不匹配。
const (
	maxSeqLen   = 512
	queryPrefix = "为这个句子生成表示以用于检索相关文章："
)
