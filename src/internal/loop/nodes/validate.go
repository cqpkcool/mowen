package nodes

import loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"

// ValidateExecutor 校验闸门：语义等价于 judge，但语义上用于「通过/不通过」门禁。
// 实现上直接复用 JudgeExecutor 的 eval 逻辑。
type ValidateExecutor struct {
	JudgeExecutor
}

func (e *ValidateExecutor) Type() string { return loopdao.LoopNodeValidate }

func (e *ValidateExecutor) Execute(ctx *NodeContext) (string, string, error) {
	return e.runEval(ctx, "validate")
}
