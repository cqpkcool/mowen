package nodes

import (
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// ModelExecutor 模型节点：单步调 LLM。
// 仅生成回复并捕获 tool_calls，不执行工具——工具执行交给 ToolsExecutor。
// 每个 model 节点调用会自增 ctx.Calls，供引擎上限检查。
type ModelExecutor struct{}

func (e *ModelExecutor) Type() string { return loopdao.LoopNodeModel }

func (e *ModelExecutor) Execute(ctx *NodeContext) (string, string, error) {
	// 首节点注入任务；聊天主链路若已由调度器落库用户消息则传空串，避免重复落库。
	userText := ""
	if !*ctx.TaskInjected {
		if !ctx.UserPersisted {
			userText = ctx.Task
		}
		*ctx.TaskInjected = true
	}

	// 产生一次模型调用（计入上限）。
	if ctx.Calls != nil {
		*ctx.Calls++
	}

	// 注入本节点配置覆盖（workSystemPrompt/workMode/workConfig），使节点改动真正影响运行。
	// 注意：模型不做节点级覆盖——model/tools 节点始终使用 worker 当前生效模型（见 NodeModelOverride 文档）。
	ctx.ApplyNodeOverride(NodeModelOverride(ctx.Node, ctx.Req.Model))

	resp, err := ctx.LS.ModelStep(userText)
	// 详细日志：记录本次模型调用「提交给 LLM 的参数」（覆盖后的生效配置 + 本步注入的用户文本）
	// 与「返回的参数」（回复内容/工具调用/结束原因/用量）。请求在 ModelStep 内部组装，故在调用后读取。
	if exp, ok := ctx.LS.(lastRequestExposer); ok {
		logModelSubmit("model", ctx.Node, ctx.Run, userText, exp.LastRequest())
	}
	logModelReturn("model", ctx.Node, ctx.Run, resp, err)
	if err != nil {
		ctx.MarkError(err.Error())
		return "", "error", nil
	}
	if resp == nil {
		ctx.MarkError("模型返回空响应")
		return "", "error", nil
	}

	out := resp.Content
	ctx.SetLastOutput(out)
	ctx.SetLastToolCalls(resp.ToolCalls)
	ctx.NodeRun.Output = out
	ctx.MarkDone(out)
	return out, "passed", nil
}
