package nodes

import (
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// toolListingSession 暴露当前生效的工具名称列表（供开始节点展示「配置加载 → 工具列表」）。
// 仅对实现了该方法的底层会话（生产 loopSessionState）生效；测试桩无此方法则自动跳过。
type toolListingSession interface {
	ToolNames() []string
}

// StartExecutor 开始节点：循环入口。
//
// 职责（调试可观测性）：把「会话创建/复用、任务注入、配置加载、上下文初始化」四类准备工作
// 写入本节点 node run 的 request_json / output，供节点执行明细面板的「开始节点」可视化。
//
// 注意：开始节点只做展示，不实际落库任务文本、不拼装模型请求——
// 真正的任务注入与上下文组装由首个 model 节点统一完成（避免重复落库 / 重复注入）。
type StartExecutor struct{}

func (e *StartExecutor) Type() string { return loopdao.LoopNodeStart }

func (e *StartExecutor) Execute(ctx *NodeContext) (string, string, error) {
	workerID := ""
	if ctx.Host != nil {
		workerID = ctx.Host.ID
	}
	sessionID := ""
	if ctx.LS != nil {
		sessionID = ctx.LS.SessionID()
	}

	// 配置加载：worker 系统提示词、模型配置（provider/model）、模式、工具列表。
	cfgObj := jsonx.NewObject()
	var modelName, provider, mode, sysPrompt string
	if ctx.Req != nil {
		modelName = ctx.Req.Model.Model
		provider = ctx.Req.Model.Provider
		mode = ctx.Req.Mode
		if ctx.Req.Worker != nil {
			sysPrompt = ctx.Req.Worker.SystemPrompt
		}
	}
	cfgObj.Put("model", modelName)
	cfgObj.Put("provider", provider)
	cfgObj.Put("mode", mode)
	cfgObj.Put("systemPromptLen", len(sysPrompt))
	var toolNames []string
	if tl, ok := ctx.LS.(toolListingSession); ok {
		toolNames = tl.ToolNames()
	}
	cfgObj.Put("toolCount", len(toolNames))
	cfgObj.Put("tools", jsonx.StrArray(toolNames))

	// 任务注入：开始节点只展示，不实际注入（由首个 model 节点统一注入，避免重复落库）。
	injected := ctx.TaskInjected != nil && *ctx.TaskInjected
	taskText := ctx.Task
	if injected || ctx.UserPersisted {
		// 已注入或已由调度器落库：不重复追加。
		taskText = ""
	}
	taskObj := jsonx.NewObject()
	taskObj.Put("injected", injected)
	taskObj.Put("userPersisted", ctx.UserPersisted)
	taskObj.Put("text", taskText)
	// text 与 task 分家：text 只装「本节点真正追加进上下文的那份」（未注入时才等于原文），
	// task 恒为本轮任务原文。少了后者，已注入的会话在面板「任务注入」那一节里就只剩一行状态、
	// 任务本身一个字都看不到——而那一节的名字承诺了它有任务。
	taskObj.Put("task", ctx.Task)

	// 上下文初始化：system + 首条 user（任务文本）；历史为空时即初始消息列表。
	ctxInit := jsonx.NewObject()
	ctxInit.Put("systemPrompt", sysPrompt)
	ctxInit.Put("user", taskText)

	// 输出：初始消息列表（预览），流向模型节点。
	var out string
	if sysPrompt != "" || taskText != "" {
		out = "[system] " + truncate(sysPrompt, 600)
		if taskText != "" {
			out += "\n[user] " + taskText
		} else {
			out += "\n[user] (已注入，不重复追加)"
		}
	} else {
		out = "(无系统提示词 / 任务文本)"
	}

	plan := jsonx.NewObject()
	plan.Put("session", jsonx.NewObject().
		Put("id", sessionID).
		Put("workerId", workerID).
		Put("reused", ctx.SessionReused))
	plan.Put("taskInjection", taskObj)
	plan.Put("config", cfgObj)
	plan.Put("contextInit", ctxInit)

	ctx.NodeRun.RequestJSON = plan.JSON()
	ctx.NodeRun.Output = out
	ctx.PersistNow()
	ctx.MarkDone(out)
	return out, "passed", nil
}

// truncate 截断过长文本用于展示（不影响落库数据）。
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "...(已截断)"
}
