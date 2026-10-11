package nodes

import (
	"encoding/json"
	"strings"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// modelSpeaker 该 model 节点在多角色讨论中的发言者名字（workConfig.speaker）。
// 留空表示普通单角色节点，不做轮次标注。
func modelSpeaker(n *loopdao.LoopNode) string {
	if n == nil || strings.TrimSpace(n.WorkConfigJSON) == "" {
		return ""
	}
	var c struct {
		Speaker string `json:"speaker"`
	}
	_ = json.Unmarshal([]byte(n.WorkConfigJSON), &c)
	return strings.TrimSpace(c.Speaker)
}

// ModelExecutor 模型节点：单步调 LLM。
// 仅生成回复并捕获 tool_calls，不执行工具——工具执行交给 ToolsExecutor。
// 每个 model 节点调用会自增 ctx.Calls，供引擎上限检查。
//
// 本节点带「上下文压缩」入口（2026-09-24 用户裁定，此前是独立的 compact 节点）：
// workConfig 里的 compressMode 与七个同名参数决定「紧接本节点的这一次模型调用」怎么压，
// 见 compress_config.go。它与其余六类调 LLM 的节点共用同一套入口与同一份判据。
type ModelExecutor struct{}

func (e *ModelExecutor) Type() string { return loopdao.LoopNodeModel }

func (e *ModelExecutor) Execute(ctx *NodeContext) (string, string, error) {
	// 本节点的压缩入口（画布上点节点图标开的那一格）：先交口径，再压「本轮要交给模型的那份上游投递」。
	//
	// 顺序不能反：口径要先交给会话（三条腿——修剪 / 压历史 / 提交前压缩——都按它判水位），
	// 投递那份要在下面 TakeInject 之前压完，否则模型读到的仍是原文。
	tr := newNodeCompactionTrace(ctx)
	// record 必须最先登记：defer 是 LIFO，它要在 takeHistory 之后跑，才拿得到「本轮压过历史」那份读数。
	defer tr.record(ctx)
	tr.attach(ctx.LS)
	// 摘要器真实烧掉的 LLM 调用必须计入 run 级 calls（否则节点自称没调模型，实际每轮在花钱）。
	// 压历史发生在 ModelStep 内部（那里才是「本轮用户文本已进上下文」的安全边界），报告由会话递给这里。
	defer tr.takeHistory(ctx, ctx.LS)
	tr.injectAtOnce(ctx)

	// 首节点注入任务；聊天主链路若已由调度器落库用户消息则传空串，避免重复落库。
	userText := ""
	if !*ctx.TaskInjected {
		if !ctx.UserPersisted {
			userText = ctx.Task
		}
		*ctx.TaskInjected = true
	}
	// 上游节点投递的话（plan 的当前步骤、judge 的失败归因、repl 的执行观察、
	// summarize 的压缩要点、Peer 的角色轮转）必须在这里落到 userText 才真进得到模型：
	// lastOutput 本身从不进上下文，它只是节点间的数据通道。
	userText = joinText(userText, ctx.TakeInject())
	// 角色发言（架构 6 Peer）：登记轮次并把「上一位是谁、现在轮到你」投进去。
	if sp := modelSpeaker(ctx.Node); sp != "" {
		userText = joinText(userText, ctx.Dialog.NextTurn(sp))
	}

	// 产生一次模型调用（计入上限）。
	if ctx.Calls != nil {
		*ctx.Calls++
	}

	// 注入本节点配置覆盖（workSystemPrompt/workMode/workConfig），使节点改动真正影响运行。
	// 注意：模型不做节点级覆盖——model/tools 节点始终使用 worker 当前生效模型（见 NodeModelOverride 文档）。
	ctx.ApplyNodeOverride(NodeModelOverride(ctx.Node, ctx.Req.Model))

	// 标记当前节点：model 节点流式期间把 delta / reasoning 帧打上节点标签，
	// 供前端把模型输出归位到「模型思考」轨迹节点（仅 loopSessionState 实现该能力，测试桩自动跳过）。
	if tagger, ok := ctx.LS.(agentsvc.NodeTaggingSession); ok {
		tagger.SetCurNode(ctx.Node.ID, ctx.Node.Type, ctx.Step)
		defer tagger.ClearCurNode()
	}

	// 「提交前即时落库」：请求组装完成、尚未提交下游时，就把 request_json 写入本次 node run。
	// 目的：调试面板在模型生成期间（乃至任务被中途停止时）即可查到「本次提交了什么」，
	// 而不是等模型返回、节点结束时才可见（见 NodeContext.PersistNow 与 loopSessionState.SetOnModelSubmit）。
	// 仅对实现了该钩子的会话生效（生产 loopSessionState）；测试桩无此方法则自动跳过，行为不变。
	if h, ok := ctx.LS.(modelSubmitHookable); ok {
		h.SetOnModelSubmit(func(req *model.ChatRequest) {
			if req == nil || ctx.NodeRun == nil {
				return
			}
			ctx.NodeRun.RequestJSON = req.ToJSON().JSON()
			ctx.PersistNow()
		})
		defer h.SetOnModelSubmit(nil)
	}

	resp, err := ctx.LS.ModelStep(userText)
	// 详细日志：记录本次模型调用「提交给 LLM 的参数」（覆盖后的生效配置 + 本步注入的用户文本）
	// 与「返回的参数」（回复内容/工具调用/结束原因/用量）。请求在 ModelStep 内部组装，故在调用后读取。
	// （请求已在提交前落库；此处再读一次用于日志，并作为无钩子会话的兜底赋值。）
	if exp, ok := ctx.LS.(lastRequestExposer); ok {
		req := exp.LastRequest()
		logModelSubmit("model", ctx.Node, ctx.Run, userText, req)
		if req != nil && ctx.NodeRun != nil {
			ctx.NodeRun.RequestJSON = req.ToJSON().JSON()
		}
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
	// 记录模型返回的完整响应详情（content/tool_calls/reasoning/token）
	if ctx.NodeRun != nil {
		ctx.NodeRun.ResponseJSON = resp.ToJSON().JSON()
	}
	ctx.MarkDone(out)
	return out, "passed", nil
}
