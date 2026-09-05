package nodes

import loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"

// ToolsExecutor 工具节点：执行上一 model 节点产出的工具调用。
// stop=true 表示工具执行触发停滞/取消，应终止本轮 loop。
type ToolsExecutor struct{}

func (e *ToolsExecutor) Type() string { return loopdao.LoopNodeTools }

func (e *ToolsExecutor) Execute(ctx *NodeContext) (string, string, error) {
	calls := ctx.LastToolCallsVal()
	if len(calls) == 0 {
		out := ctx.LastOutputVal()
		ctx.MarkDone(out)
		return out, "passed", nil
	}

	// 注入本节点配置覆盖（workSystemPrompt/workModel/workMode/workConfig），
	// 使工具执行阶段沿用该 tools 节点的模式/工具策略（而非上一节点的覆盖）。
	ctx.ApplyNodeOverride(NodeModelOverride(ctx.Node))

	stop, err := ctx.LS.ToolStep(calls)
	if err != nil {
		ctx.MarkError(err.Error())
		return "", "error", nil
	}
	if stop {
		ctx.MarkError("工具执行触发停滞或取消，已终止")
		return "", "error", nil
	}

	out := ctx.LastOutputVal()
	ctx.MarkDone(out)
	return out, "passed", nil
}
