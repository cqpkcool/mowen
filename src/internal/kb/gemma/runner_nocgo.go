//go:build !cgo

package gemma

// 纯 Go 构建（CGO_ENABLED=0，桌面交付包目前就是这一份）里这一包的样子：
// 编译得过、能被注册、能在诊断里说清「为什么不能用」，但一次推理也做不成。
//
// 为什么不给一个「假向量」的兜底实现：那是最坏的一种可用性——它会产出维度正确、
// 数值自洽的向量并灌进 Qdrant，检索照样返回结果，只是结果与内容无关。
// 宁可让知识库节点直接报「这份二进制没有 ONNX」。

import (
	"github.com/mowen/mowen-go/src/internal/kb"
)

// ortBuild 告诉 engine.go：这份二进制里没有 ONNX Runtime，Available() 据此先答否。
const ortBuild = false

// newRunner 在纯 Go 构建里不存在可用的会话（runner 接口本身定义在 engine.go，两份构建共用）。
func newRunner(modelPaths) (runner, error) {
	return nil, kb.Unavailable("本二进制是 CGO_ENABLED=0 的纯 Go 构建，没有编进 ONNX Runtime，" +
		"跑不了本地嵌入（知识库节点需要带 cgo 的那份 server/desktop 构建）")
}
