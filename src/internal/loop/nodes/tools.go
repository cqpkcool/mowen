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
	ctx.ApplyNodeOverride(NodeModelOverride(ctx.Node, ctx.Req.Model))

	// 详细日志：记录工具节点提交执行的工具调用。
	logToolsSubmit(ctx.Node, ctx.Run, calls)
	stop, reason, err := ctx.LS.ToolStep(calls)
	// 详细日志：记录工具执行结果（stop=true 表示停滞/取消，终止本轮 loop；reason 为具体终止原因）。
	logToolsReturn(ctx.Node, ctx.Run, stop, reason, err)
	if err != nil {
		ctx.MarkError(err.Error())
		return "", "error", nil
	}
	if stop {
		// 工具护栏（重复调用/停滞/取消）触发的停止：属「正常终止」而非运行错误。
		// 以 stopped 收尾，让引擎把整轮 loop 标记为 aborted（带具体原因），避免一次工具护栏
		// 把整个 agent loop 判死（status=error）。模型已经收到护栏的反馈消息，可自行调整。
		ctx.MarkStopped(toolStopCause(reason))
		return "", "stopped", nil
	}

	out := ctx.LastOutputVal()
	ctx.MarkDone(out)
	return out, "passed", nil
}
