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
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// recordRoundTrace 录制一轮细粒度调用追踪（始终记录）。
// 任何写入异常静默吞掉，不阻断主链路。
// out 用于在落库后向前端推送 round_ready SSE 事件，供「逐轮追踪」面板自动刷新；可能为 nil（兼容旧调用点）。
// compactionJSON 是本轮两条压缩路径的读数（见 roundCompactionReading），空串 = 本轮没有压缩判定发生。
func (a *DefaultAgent) recordRoundTrace(req *agentsvc.AgentRequest, result *agentsvc.ChatResult,
	round, preLoopCount int, messages []model.ChatMessage, cr *model.ChatRequest,
	resp *model.ChatResponse, tv *guard.TextLoopVerdict, loopPrev string, out agentsvc.AgentListener,
	compactionJSON string) {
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
	// 关联当前任务：runOne 已通过 Memory().SetTaskID(sessionID, task.ID) 按会话登记；
	// chatHandler 直连路径无任务则为空。读数也按会话取——记忆层是进程级单例，
	// 跨 worker 的并发 run 各自登记各自的会话，取错会话就会串号。
	rt.TaskID = a.memory.TaskIDFor(result.SessionID)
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
	rt.CompactionJSON = compactionJSON
	rt.CreatedAt = time.Now().UnixMilli()
	a.conversationDao.AppendRoundTrace(rt)
	// 真实 promptTokens 回写用量行：面板顶部那个百分比的分子，也是下一轮提交前压缩的判据锚点
	// （messages_compactions.sent_tokens 一列两用，方案 §2.2）。
	// 落点选在这里而不是另找一处：这条要求「本次提交的响应已经拿到」，与逐轮追踪是同一个时点。
	// provider 没报 usage 时不写（DAO 对 tokens<=0 直接跳过），锚点停在上一条真有数的那次。
	a.conversationDao.SetContextUsageSentTokens(result.SessionID, resp.PromptTokens)
	// 通知前端「逐轮追踪」面板自动刷新：每轮模型调用结束立即落库与推送，避免 round 数据被下一轮 SSE 淹没。
	if out != nil {
		out.OnEvent(agentsvc.Of(agentsvc.ROUND_READY,
			"traceId", rt.TraceID, "sessionId", rt.SessionID, "round", rt.Round))
	}
}

// annotateSource 标注单条提交消息的构建来源，用于逐轮追踪中区分「session 历史 / 配置 / 输入 / 循环生成」。
//
// system 与 tool 两条先问 buildmessage.MessageSource：那一侧认得记忆块（[用户记忆]/[长期记忆]/
// [召回记忆]）与压缩块（[工作台账]/[已读文件]/[任务进度]/…）。旧判据只看角色，于是这些每轮
// 变动的注入块全被贴成 config:system_prompt —— 与真正的系统提示词同一个标签，读面板的人分不开。
func annotateSource(m model.ChatMessage, idx, preLoopCount int, req *agentsvc.AgentRequest) string {
	if s := buildmessage.MessageSource(m); s != "" {
		return s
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

// hasAttachedUserMessage 本会话里是否已经有带附件的用户消息。
//
// 只问「有没有」，不问「是哪一条」：素材挂一次就够，重复挂会让同一份 PDF 在请求里出现两次。
func (s *loopSessionState) hasAttachedUserMessage() bool {
	for _, m := range s.messages {
		if m.Role == model.RoleUser && len(m.Attachments) > 0 {
			return true
		}
	}
	return false
}

func hasUserMessage(history []model.ChatMessage) bool {
	for _, m := range history {
		if m.Role == model.RoleUser && strings.TrimSpace(m.Content) != "" {
			return true
		}
	}
	return false
}

// historyCarriesUserTurn 本轮这句提问是否已经在会话历史里（按**最后一条 user 消息的正文**核，不是「存在任意 user 消息」）。
//
// 为什么必须有这一把尺：会话链路的契约是「先落库、再调模型」，所以历史里本该已经有本轮这句；
// 而落库那条写失败时只回一行 Warn（会话行缺失、其它 DAO 错误整条吞掉），记忆层给调用方的
// 又是自己生成的行 id —— 于是「已落库」这个读数一直是真的。此时历史里只剩上一轮那句 user，
// 存在性判据为真、model 节点因 UserPersisted 又不注入，本轮的提问就**静默消失**，模型答的是上一轮。
//
// 口径取「最后一条 user」而不是「任一处出现过」：会话启动时本轮那句就落在末尾，位置是确定的；
// 而用户重复发同一句且这一条恰好没落库时，末尾那条是别的文本 ⇒ 判缺失并补回，补回来的文本与库里
// 更早那条逐字相同，模型无从分辨，远比「整句缺席」便宜。
//
// 空提问（只有图片/附件、以及画布那条路径）返回 true：调用点自己有 TrimSpace 守卫，这里只防有人绕过调用点把空串当缺失。
//
// 画布那一支不是「顺带跳过」，而是这条判据必须成立的前提：canvas run 建 AgentRequest 时不填 UserText
// （任务文本由 nodes/model.go 按 !UserPersisted 注进来），一旦有人给它填上，本函数会把任务文本再补一遍，
// 模型于是收到两条一模一样的 user。该耦合由 TestCanvasRunLeavesUserTextEmpty 钉住。
func historyCarriesUserTurn(history []model.ChatMessage, text string) bool {
	t := strings.TrimSpace(text)
	if t == "" {
		return true
	}
	for i := len(history) - 1; i >= 0; i-- {
		if history[i].Role != model.RoleUser {
			continue
		}
		return strings.TrimSpace(history[i].Content) == t
	}
	return false
}

func maxIntLocal(a, b int) int {
	if a > b {
		return a
	}
	return b
}
