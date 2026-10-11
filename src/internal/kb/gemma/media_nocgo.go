//go:build !cgo

package gemma

// 纯 Go 构建里两个编码器的样子：与 runner_nocgo.go 同一个判据——
// 编译得过、能说清为什么不能用，但一次也不许「假装算出来」。
// 给图像/音频返回一组随机或零向量是最坏的一种可用：维度对、模长对，检索也返回结果，
// 只是结果与内容无关，而这句话在界面上看不出来。

import "errors"

// errNoOrtEncode 纯 Go 构建下编码媒体时的统一答复。
var errNoOrtEncode = errors.New("本二进制是 CGO_ENABLED=0 的纯 Go 构建，没有编进 ONNX Runtime，" +
	"跑不了图像/音频编码（多模态入库需要带 cgo 的那份 server 构建）")

func encodeVision(string, [][]float32, [][2]int64) ([][]float32, error) {
	return nil, errNoOrtEncode
}

func encodeAudio(string, [][]float32, []bool) ([][]float32, error) {
	return nil, errNoOrtEncode
}

// CloseEncoders 纯 Go 构建下无事可做。
func CloseEncoders() {}
