// Package impl agent 主循环实现。
//
// 一次 Run 覆盖「模型回复 → 工具执行 → 把工具结果回喂模型」的完整多轮过程，
// 直到模型不再请求工具、用户取消、判定打转，或达到最大轮数。
//
// 三条硬约束：
//  1. 绝不抛异常——任何失败都收敛成 success=false 的 *ChatResult，并派发 ERROR 事件；
//     SSE 通道必须始终收到 DONE 收尾，否则前端会一直转圈。
//  2. 先落库再调模型——用户消息在调用模型之前入库，模型挂掉也不会丢用户输入。
//  3. 截断不等于结束——finish_reason=length 时自动续写，参数被截断的工具调用直接丢弃并提示模型重来。
package impl

import (
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/agent/guard"
	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// recordRoundTrace 录制一轮细粒度调用追踪（始终记录）。
// 任何写入异常静默吞掉，不阻断主链路。
// out 用于在落库后向前端推送 round_ready SSE 事件，供「逐轮追踪」面板自动刷新；可能为 nil（兼容旧调用点）。
func (a *DefaultAgent) recordRoundTrace(req *agentsvc.AgentRequest, result *agentsvc.ChatResult,
	round, preLoopCount int, messages []model.ChatMessage, cr *model.ChatRequest,
	resp *model.ChatResponse, tv *guard.TextLoopVerdict, loopPrev string, out agentsvc.AgentListener) {
	if result.SessionID == "" {
		return
	}
	defer func() { _ = recover() }()

	// 1) 提交消息（带来源标注）：session 历史 / 配置 system_prompt / 本轮输入 / 循环内生成
	subArr := jsonx.NewArray()
	for i, m := range messages {
		elm := jsonx.NewObject()
		elm.Put("role", m.Role)
		elm.Put("content", m.Content)
		elm.Put("source", annotateSource(m, i, preLoopCount, req))
		subArr.Add(elm)
	}
	// 2) 模型配置
	cfg := jsonx.NewObject()
	cfg.Put("model", cr.Model)
	cfg.Put("temperature", cr.Temperature)
	cfg.Put("maxTokens", cr.MaxTokens)
	cfg.Put("thinking", cr.Thinking)
	cfg.Put("reasoningEffort", cr.ReasoningEffort)
	cfg.Put("stream", cr.Stream)
	cfg.Put("toolsCount", toolSpecsCount(cr.Tools))
	// 3) 模型返回的工具调用
	tcArr := jsonx.NewArray()
	for _, tc := range resp.ToolCalls {
		tcObj := jsonx.NewObject()
		tcObj.Put("name", tc.Name)
		tcObj.Put("arguments", tc.Arguments)
		tcArr.Add(tcObj)
	}
	// 4) token 用量
	tok := jsonx.NewObject()
	tok.Put("prompt", resp.PromptTokens)
	tok.Put("completion", resp.CompletionTokens)
	tok.Put("total", resp.TotalTokens)

	loopDetected := false
	loopStreak := 0
	if tv != nil {
		loopDetected = tv.Streak >= 2
		loopStreak = tv.Streak
	}

	rt := &daosvc.RoundTrace{}
	rt.ID = common.IDOf("rt")
	rt.SessionID = result.SessionID
	rt.TraceID = result.TraceID
	// 关联当前任务：runOne 已通过 Memory().SetTaskID(task.ID) 设置；chatHandler 直连路径无任务则为空
	rt.TaskID = a.memory.CurrentTaskID()
	rt.Round = round
	rt.SubmittedMessages = subArr.JSON()
	rt.SubmittedConfig = cfg.JSON()
	rt.SubmittedTools = cr.Tools.JSON()
	rt.ReturnedContent = resp.Content
	rt.ReturnedReasoning = resp.Reasoning
	rt.ReturnedToolCalls = tcArr.JSON()
	rt.ReturnedFinishReason = resp.FinishReason
	rt.ReturnedTokens = tok.JSON()
	rt.LoopDetected = loopDetected
	rt.LoopStreak = loopStreak
	rt.LoopPrevContent = loopPrev
	rt.LoopCurContent = resp.Content
	// 本轮模型请求的工具（请求的而非已执行的；工具执行在 processResponse 后续进行）
	execArr := jsonx.NewArray()
	for _, tc := range resp.ToolCalls {
		execArr.Add(tc.Name)
	}
	rt.ToolsExecuted = execArr.JSON()
	rt.DurationMs = resp.LatencyMs
	rt.CreatedAt = time.Now().UnixMilli()
	a.conversationDao.AppendRoundTrace(rt)
	// 通知前端「逐轮追踪」面板自动刷新：每轮模型调用结束立即落库与推送，避免 round 数据被下一轮 SSE 淹没。
	if out != nil {
		out.OnEvent(agentsvc.Of(agentsvc.ROUND_READY,
			"traceId", rt.TraceID, "sessionId", rt.SessionID, "round", rt.Round))
	}
}

// annotateSource 标注单条提交消息的构建来源，用于逐轮追踪中区分「session 历史 / 配置 / 输入 / 循环生成」。
func annotateSource(m model.ChatMessage, idx, preLoopCount int, req *agentsvc.AgentRequest) string {
	switch m.Role {
	case model.RoleSystem:
		return "config:system_prompt"
	case model.RoleTool:
		return "loop:tool_result"
	}
	if idx < preLoopCount {
		if m.Role == model.RoleUser && m.Content == req.UserText {
			return "input:user_text"
		}
		return "session:history"
	}
	if m.Role == model.RoleUser {
		// 循环内追加的用户消息（工具结果回喂除外）极少见，归入循环生成
		return "loop:generated"
	}
	return "loop:generated"
}

// toolSpecsCount 统计工具声明数量。
func toolSpecsCount(tools jsonx.Array) int {
	if tools == nil {
		return 0
	}
	return tools.Size()
}

// clip 超过 limit 字符（按 rune 数）则截断，附上「已截断」中文标记，避免返回巨大原文把 SSE 卡死。
func clip(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + "\n…（已截断 " + strconv.Itoa(len(r)-limit) + " 字符）"
}

func nz(s string) string { return s }

func firstN(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func isRegularFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// accumulateUsage 累计 token 用量。
func accumulateUsage(r *agentsvc.ChatResult, resp *model.ChatResponse) {
	r.PromptTokens += resp.PromptTokens
	r.CompletionTokens += resp.CompletionTokens
	r.TotalTokens += resp.TotalTokens
}

// appendText 续写场景直接拼接，否则空行分段。
func appendText(sb *strings.Builder, text string, continuation bool) {
	if text == "" {
		return
	}
	if sb.Len() > 0 {
		if continuation {
			sb.WriteString(text)
			return
		}
		sb.WriteString("\n\n")
	}
	sb.WriteString(text)
}

func hasUserMessage(history []model.ChatMessage) bool {
	for _, m := range history {
		if m.Role == model.RoleUser && strings.TrimSpace(m.Content) != "" {
			return true
		}
	}
	return false
}

func maxIntLocal(a, b int) int {
	if a > b {
		return a
	}
	return b
}
