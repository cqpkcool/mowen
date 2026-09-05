package nodes

import loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"

// EndExecutor 结束节点：循环出口，把上一节点输出作为最终答案。
type EndExecutor struct{}

func (e *EndExecutor) Type() string { return loopdao.LoopNodeEnd }

func (e *EndExecutor) Execute(ctx *NodeContext) (string, string, error) {
	out := ctx.LastOutputVal()
	ctx.MarkDone(out)
	return out, "passed", nil
}
