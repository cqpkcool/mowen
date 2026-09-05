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

	// 注入本节点配置覆盖（workSystemPrompt/workModel/workMode/workConfig），使节点改动真正影响运行。
	ctx.ApplyNodeOverride(NodeModelOverride(ctx.Node))

	resp, err := ctx.LS.ModelStep(userText)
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
