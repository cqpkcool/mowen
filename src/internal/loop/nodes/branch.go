package nodes

import loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"

// BranchExecutor 分支节点：自身不执行模型，仅作为控制流路由点。
// 实际选边逻辑由引擎的 runGraph 根据 branchCondJson 完成。
type BranchExecutor struct{}

func (e *BranchExecutor) Type() string { return loopdao.LoopNodeBranch }

func (e *BranchExecutor) Execute(ctx *NodeContext) (string, string, error) {
	// 分支节点把上一节点输出原样透传给下游。
	ctx.MarkDone(ctx.LastOutputVal())
	return ctx.LastOutputVal(), "passed", nil
}
