package nodes

import loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"

// StartExecutor 开始节点：循环入口，仅做占位，不调用模型。
// 用户消息实际由首个 model 节点注入，避免重复落库。
type StartExecutor struct{}

func (e *StartExecutor) Type() string { return loopdao.LoopNodeStart }

func (e *StartExecutor) Execute(ctx *NodeContext) (string, string, error) {
	ctx.MarkDone("")
	return "", "passed", nil
}
