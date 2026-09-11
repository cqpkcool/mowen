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
	"encoding/base64"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/agent/guard"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/compression"
	"github.com/mowen/mowen-go/src/internal/client/impl"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	msvc "github.com/mowen/mowen-go/src/internal/memory/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"

	bgpkg "github.com/mowen/mowen-go/src/internal/bg"
)

var log = common.LogOf("DefaultAgent")

// DefaultAgent agent 主循环实现。
type DefaultAgent struct {
	config          cfg.ConfigService
	conversationDao daosvc.IConversationDao
	memory          msvc.MemoryStore
	tools           tsvc.ToolRegistry
	dbg             *common.DebugLog
	// builder buildmessage 算法（最优实现）：负责历史压缩 + 消息组装，由工厂创建。
	builder buildmessage.MessageBuilder
}

// NewDefaultAgent 构造。
func NewDefaultAgent(config cfg.ConfigService,
	conversationDao daosvc.IConversationDao,
	memory msvc.MemoryStore,
	tools tsvc.ToolRegistry) *DefaultAgent {
	return &DefaultAgent{
		config:          config,
		conversationDao: conversationDao,
		memory:          memory,
		tools:           tools,
		dbg:             common.NewDebugLog(config.DebugLogEnabled(), config.RootDir()),
		builder:         buildmessage.Default(),
	}
}

// Run 执行对话。绝不抛异常：任何失败都收敛成 *ChatResult。
func (a *DefaultAgent) Run(req *agentsvc.AgentRequest, listener agentsvc.AgentListener) *agentsvc.ChatResult {
	out := listener
	if out == nil {
		out = agentsvc.NOOP
	}
	start := time.Now()

	result := &agentsvc.ChatResult{}
	if req != nil && req.Session != nil {
		result.SessionID = req.Session.ID
	}
	result.ExitCondition = agentsvc.EXIT_STOP
	result.Success = true
	result.TraceID = common.IDTrace()
	a.dbg.Event(result.SessionID, "run_start", "traceId", result.TraceID)

	// 运行期压缩共享状态与语义摘要钩子（与 loop 路径共用，消除 F2 路径不一致）。
	effCfg := resolveContextConfig(a.config, req.Worker)
	summarizer := newLLMSummarizer(a, req)
	cs := newCompactState(effCfg)
	messages, perr := a.prepareContext(req, result.SessionID, summarizer)
	if perr != nil {
		a.handleRunError(result, out, perr)
		a.finalizeResult(result, req, messages, start, out)
		return result
	}

	content := &strings.Builder{}
	reasoning := &strings.Builder{}

	exit, runErr := a.runAgentLoop(req, result, out, &messages, content, reasoning, cs, summarizer)
	if runErr != nil {
		a.handleRunError(result, out, runErr)
	}
	if !result.Success {
		// 已在循环内或 handleRunError 中通过 fail() 完成渲染（落库 error 消息 + 实时 ERROR 事件），
		// 直接收尾派发 DONE，避免对失败结果再做正常收尾逻辑（如填 Content/ExitCondition）。
		a.finalizeResult(result, req, messages, start, out)
		return result
	}
	maxRounds := maxIntLocal(1, a.config.MaxLoopRounds())
	if exit == agentsvc.EXIT_MAX_ROUNDS {
		a.notice(result.SessionID, out, "已达最大工具循环轮数（"+strconv.Itoa(maxRounds)+"），本轮对话强制收尾。")
	} else if exit == agentsvc.EXIT_CANCELLED {
		a.notice(result.SessionID, out, "已按用户请求停止。")
	}
	result.ExitCondition = exit
	result.Success = true
	result.Content = strings.TrimSpace(content.String())
	result.Reasoning = strings.TrimSpace(reasoning.String())
	// P5 可观测：把本次 Run 的运行期压缩次数与触发原因分布写入结果（等价文档所述 ChatResult.Meta），
	// 供 API 消费方 / SSE 结果读取，便于验证 P0~P2 效果。
	result.CompactCount = cs.compactCount
	if len(cs.reasons) > 0 {
		m := make(map[string]int, len(cs.reasons))
		for k, v := range cs.reasons {
			m[k] = v
		}
		result.CompactReasons = m
	}
	a.finalizeResult(result, req, messages, start, out)
	return result
}

// roundOutcome 一轮主循环的结果：结束原因 exit，以及是否需要 break（stop / cancelled / looped）。
type roundOutcome struct {
	Exit      string
	Stop      bool
	Cancelled bool
	Looped    bool
	Err       string // 原始错误文案（如 "Client.Timeout exceeded while reading body"），EXIT_ERROR 时透传给前端
}

// runErrStr 从 roundOutcome 中提取人类可读的错误描述。EXIT_ERROR 优先透传原始 error 文案，
// 让前端能区分"超时/网络/服务端错误"，而非永远显示泛化文案。
func runErrStr(o *roundOutcome) string {
	if o == nil || o.Exit == "" {
		return "未知错误"
	}
	switch o.Exit {
	case agentsvc.EXIT_ERROR:
		if o.Err != "" {
			return "模型调用失败（" + o.Err + "）"
		}
		return "模型调用失败（超时/网络/服务端错误）"
	default:
		return o.Exit
	}
}

// prepareContext 校验请求完整性、按需落库用户输入，并组装模型上下文（messages）。
func (a *DefaultAgent) prepareContext(req *agentsvc.AgentRequest, sessionID string, summarizer buildmessage.Summarizer) ([]model.ChatMessage, error) {
	if req == nil || req.Worker == nil || req.Session == nil {
		return nil, common.ErrBadRequest("对话请求不完整：worker 或 session 缺失")
	}
	// 通用文件附件：在用户正文落库前，把文本文件内容 / 非文本文件下载链接注入 userText。
	if len(req.Attachments) > 0 {
		if aug := a.injectAttachments(req.UserText, req.Attachments, a.config.AttachTextCap()); aug != "" {
			req.UserText = aug
		}
	}
	if strings.TrimSpace(req.UserText) == "" {
		return nil, common.ErrEmptyMessage()
	}
	// 用户输入先落库：模型无论怎么失败，这条消息都在。
	if !req.UserPersisted {
		a.memory.AppendUser(sessionID, req.UserText, req.Images, req.Attachments)
	}
	history := a.memory.LoadContext(sessionID)
	// 防御性兜底：极端情况下上下文里可能没有任何用户消息，此时直接把本轮 userText 作为 user 消息补入。
	if !hasUserMessage(history) {
		history = append(history, model.UserMessage(req.UserText))
	}
	// 最优 buildmessage 算法：压缩 + 归一化（系统提示在每轮 BuildRequest 时由会话级缓存注入）。
	// 上下文预算取 worker 生效值（全局默认叠加 workers.config 覆盖），使 worker 弹窗的上下文预算配置真正生效。
	effCfg := resolveContextConfig(a.config, req.Worker)
	messages, rpt, berr := a.builder.BuildContext(buildmessage.Request{
		SystemPrompt: req.Worker.SystemPrompt,
		History:      history,
		Model: buildmessage.ModelSpec{
			Model:           req.Model.Model,
			Temperature:     req.Model.Temperature,
			MaxTokens:       req.Model.MaxTokens,
			Thinking:        req.Model.Thinking,
			ReasoningEffort: req.Model.ReasoningEffort,
			ImageURLEnabled: req.Model.ImageURLEnabled,
			SupportsImages:  req.Model.ImageURLEnabled,
			Stream:          req.Stream,
		},
		CharBudget:    effCfg.ContextCharBudget(),
		TokenBudget:   effCfg.ContextTokenBudget(),
		HeadProtect:   effCfg.ContextHeadProtect(),
		TailRatio:     effCfg.ContextTailRatio(),
		ToolResultMax: effCfg.ContextToolResultMaxChars(),
		CompactMode:   effCfg.ContextCompactMode(),
		SummarizerInputBudget: effCfg.ContextCompactSummarizerBudget(),
		Summarizer:    summarizer,
	})
	if berr != nil {
		return nil, common.ErrBadRequest("上下文构建失败：" + berr.Error())
	}
	if rpt.Truncated {
		sizeUnit := "字符"
		budget := effCfg.ContextCharBudget()
		if effCfg.ContextTokenBudget() > 0 {
			sizeUnit = "token"
			budget = effCfg.ContextTokenBudget()
		}
		log.Info("上下文压缩：保留=" + strconv.Itoa(rpt.Kept) + " 丢弃=" + strconv.Itoa(rpt.Dropped) +
			" 工具折叠=" + strconv.Itoa(rpt.ToolResultsShrunk) + " 工具去重=" + strconv.Itoa(rpt.ToolResultsDeduped) +
			" 摘要折叠=" + strconv.Itoa(rpt.Compacted) + " 孤儿工具对修复=" + strconv.Itoa(rpt.OrphanToolPairsFixed) +
			" 估算尺寸=" + strconv.Itoa(rpt.EstimatedChars) + sizeUnit + " / 预算=" + strconv.Itoa(budget))
	}
	// 写入会话级压缩快照，供 /context-usage 面板回填真实的「自动压缩 N 次 / 本次折叠丢弃」信息。
	compression.Record(sessionID, rpt, effCfg.ContextCharBudget())
	return messages, nil
}

// runAgentLoop 跑完整的「模型回复 → 工具执行 → 回喂」多轮循环，返回结束原因（exit condition）。
func (a *DefaultAgent) runAgentLoop(req *agentsvc.AgentRequest, result *agentsvc.ChatResult, out agentsvc.AgentListener,
	messages *[]model.ChatMessage, content, reasoning *strings.Builder,
	cs *compactState, summarizer buildmessage.Summarizer) (string, error) {
	client, err := impl.Create(req.Model)
	if err != nil {
		return agentsvc.EXIT_ERROR, err
	}
	ctx := tsvc.New(a.workingDirOf(req.Worker), req.WorkerID(), result.SessionID,
		a.conversationDao, bgpkg.Instance(), out.Cancelled)
	// 工具策略：显式 ToolPolicy（如评审委员自定义）优先；否则按 Mode 推导（ask/plan→只读），
	// 再叠加 worker.config 的 tools/skills/mcp.disabled 黑名单，使 worker 能力面板"停用项"真正生效。
	var policy tsvc.ToolPolicy
	if req.ToolPolicy != nil {
		policy = req.ToolPolicy
	} else {
		policy = tsvc.PolicyFull
		if req.ReadOnlyTools() {
			policy = tsvc.PolicyReadOnly
		}
		if dn := toolDisabledNames(req); len(dn) > 0 {
			policy = tsvc.PolicyFilter(policy, dn)
		}
	}
	toolSpecs := a.tools.SpecsWithPolicy(policy)

	maxRounds := maxIntLocal(1, a.config.MaxLoopRounds())
	// 重试次数取 worker 生效配置（全局默认叠加 workers.config["modelRetryCount"]），与 loop 引擎路径对齐。
	modelRetryCount := resolveRetryMax(a.config, req.Worker)
	errCount := 0           // 本轮连续模型调用失败次数
	var lastErr *roundOutcome // 保留首次错误详情，用于最终终止文案
	fingerprints := map[string]int{}
	lastTruncated := false
	// 停滞护栏：签名含参数指纹+输出，避免不同参数调用但输出文案相同被误判；
	stagnation := guard.NewStagnationDetector(a.config.StagnationThreshold(),
		a.config.StagnationFeedbackAt(), a.config.StagnationFeedback())
	// 纯文本空转检测：与停滞检测复用同一套阈值配置，针对「无工具调用却反复输出相同文本」的跨轮空转
	textLoop := guard.NewTextLoopDetector(a.config.StagnationThreshold(),
		a.config.StagnationFeedbackAt(), a.config.StagnationFeedback())
	// 温和终止：达停滞阈值时先暂停该工具、给模型一次换路机会，而非直接杀掉整个任务。
	// pausedTools 跨轮存活（同一次用户请求内），被暂停的工具后续调用直接跳过执行、不重入停滞。
	pausedTools := map[string]bool{}
	// preLoopCount：Run 开始前已存在的消息数（来自 session 历史的 user/system/assistant），
	// 用于逐轮追踪里把「提交消息」标注来源（session:history vs loop:generated）。
	preLoopCount := len(*messages)

	for round := 1; round <= maxRounds; round++ {
	o := a.runRound(req, result, out, client, ctx, toolSpecs, messages, content, reasoning,
		fingerprints, &lastTruncated, stagnation, textLoop, pausedTools, maxRounds, round, &preLoopCount, cs, summarizer)
		if o.Cancelled || o.Looped || o.Stop {
			return o.Exit, nil
		}
		// EXIT_ERROR：模型调用失败（超时/网络/4xx-5xx）。
		// 按配置重试 modelRetryCount 次（默认 2），全部失败后才终止对话。
		if o.Exit == agentsvc.EXIT_ERROR {
			if lastErr == nil {
				lastErr = o
				a.dbg.Event(result.SessionID, "model_error", "round", round, "error", runErrStr(o))
			}
			errCount++
			if errCount <= modelRetryCount {
				// 重试前检查是否已取消（用户点了停止）
				if out.Cancelled() {
					// 用户主动停止：本轮 ERROR 视为取消的副作用，不派发 ERROR 事件也不落库 error，
					// 直接以 EXIT_CANCELLED 收尾。截图中的「⚠️ 模型调用失败，用户已停止尝试」就是这里的渲染产物。
					result.ExitCondition = agentsvc.EXIT_CANCELLED
					return agentsvc.EXIT_CANCELLED, nil
				}
				retryTip := "⚠️ 第 " + strconv.Itoa(round) + " 轮模型调用失败，正在重试（" + strconv.Itoa(errCount) + "/" + strconv.Itoa(modelRetryCount) + "）…"
				// detail 追加到落库文本第二行（供 renderHistory 展开后展示），SSE 事件单独传结构化字段
				fullContent := retryTip
				if o.Err != "" {
					fullContent = fullContent + "\n" + o.Err
				}
				a.memory.AppendNotice(result.SessionID, fullContent)
				out.OnEvent(agentsvc.Of(agentsvc.NOTICE, "text", retryTip, "detail", o.Err))
				// 可取消等待：每 500ms 检查一次停止信号，而非阻塞 2s
				for w := 0; w < 4; w++ {
					if out.Cancelled() {
						// 同上：用户主动停止时不再走 fail() 渲染错误消息。
						result.ExitCondition = agentsvc.EXIT_CANCELLED
						return agentsvc.EXIT_CANCELLED, nil
					}
					time.Sleep(500 * time.Millisecond)
				}
				continue
			}
			// 重试耗尽：交由 fail() 统一渲染（落库 error 消息 + 实时 ERROR 事件），返回 nil 避免 Run 再走 handleRunError 重复 fail
			// 提示口径统一为「秒」并指向模型配置本身（不再写 timeoutMs 这种毫秒字段名 —— 界面上
			// 超时以「秒」输入，说 timeoutMs 会让人以为要去配置表里填 120000 这样的毫秒大数）。
			tip := "❌ 模型调用连续失败 " + strconv.Itoa(errCount) + " 次（" + runErrStr(lastErr) +
				"），已终止本轮对话。可调大模型配置中的「超时（秒）」，或增加「模型调用失败重试次数」配置。"
			a.fail(result, out, tip)
			return o.Exit, nil
		}
		// 非错误轮次：重置「连续失败」计数。
		// 早期实现从不归零，语义与变量注释（「本轮连续」）不符：早期抖动 2 次后，
		// 之后任意一次单点失败都会立刻终止整个任务并报「连续失败 N 次」。
		// 同时清空 lastErr，避免最终提示里展示的「首次错误」是多轮之前的陈旧信息。
		errCount = 0
		lastErr = nil
	}
	return agentsvc.EXIT_MAX_ROUNDS, nil
}

// runRound 单轮：检查取消、发 ROUND 事件、调用模型，再交给 processResponse 处理响应。
func (a *DefaultAgent) runRound(req *agentsvc.AgentRequest, result *agentsvc.ChatResult, out agentsvc.AgentListener,
	client spi.ModelClient, ctx *tsvc.ToolContext, toolSpecs jsonx.Array,
	messages *[]model.ChatMessage, content, reasoning *strings.Builder,
	fingerprints map[string]int, lastTruncated *bool,
	stagnation *guard.StagnationDetector, textLoop *guard.TextLoopDetector,
	pausedTools map[string]bool, maxRounds, round int, preLoopCount *int,
	cs *compactState, summarizer buildmessage.Summarizer) *roundOutcome {

	o := &roundOutcome{}
	if out.Cancelled() {
		o.Exit = agentsvc.EXIT_CANCELLED
		o.Cancelled = true
		return o
	}
	result.Rounds = round
	out.OnEvent(agentsvc.Of(agentsvc.ROUND, "round", round, "max", maxRounds))
	a.dbg.Event(result.SessionID, "round_start", "loop_index", round, "max", maxRounds)

	// 长任务上下文护栏：进入模型调用前，运行期按需重跑一次压缩（与 loop 路径共用同一实现，消除 F2 路径不一致）。
	a.maybeCompactContext(cs, round, messages, req.Worker.SystemPrompt, req, out, result.SessionID, preLoopCount, summarizer)

	cr, berr := a.buildChatRequest(req, req.Worker.SystemPrompt, *messages, toolSpecs)
	if berr != nil {
		return &roundOutcome{Exit: agentsvc.EXIT_ERROR, Err: berr.Error()}
	}
	var (
		resp   *model.ChatResponse
		err    error
		firstT int64 = -1
	)
	if req.Stream {
		ft := newFirstTokenTimer(adapt(out))
		resp, err = client.ChatStream(cr, ft)
		firstT = ft.FirstTokenMs()
	} else {
		resp, err = a.callSync(client, cr, out)
	}
	if err != nil {
		return &roundOutcome{Exit: agentsvc.EXIT_ERROR, Err: err.Error()}
	}
	if a.config.SamplingLogEnabled() {
		a.recordSampling(result, req, cr, resp, req.Stream, firstT)
	}
	// 纯文本空转检测（仅无工具调用轮次观察）：先取重复基准，再观察得 verdict
	var tv *guard.TextLoopVerdict
	var loopPrev string
	if !resp.HasToolCalls() {
		loopPrev, _ = textLoop.PeekLast()
		tv = textLoop.Observe(resp.Content, resp.Reasoning)
	}
	// 逐轮追踪：模型返回后落库（始终记录，不受采样日志开关控制）
	a.recordRoundTrace(req, result, round, *preLoopCount, *messages, cr, resp, tv, loopPrev, out)
	return a.processResponse(req, result, out, ctx, messages, content, reasoning,
		fingerprints, lastTruncated, maxRounds, round, resp, tv, stagnation, pausedTools)
}

// processResponse 处理一次模型响应：累计用量、落库 assistant、处理截断/打转/工具调用，返回本轮结果。
// tv 为 runRound 在调用本方法前已计算的文本空转判定（无工具调用轮次才非 nil）。
func (a *DefaultAgent) processResponse(req *agentsvc.AgentRequest, result *agentsvc.ChatResult, out agentsvc.AgentListener, ctx *tsvc.ToolContext,
	messages *[]model.ChatMessage, content, reasoning *strings.Builder,
	fingerprints map[string]int, lastTruncated *bool, maxRounds, round int,
	resp *model.ChatResponse, tv *guard.TextLoopVerdict, stagnation *guard.StagnationDetector,
	pausedTools map[string]bool) *roundOutcome {

	o := &roundOutcome{}
	accumulateUsage(result, resp)
	appendText(reasoning, resp.Reasoning, false)

	dropped := resp.DropCorruptToolCalls()
	appendText(content, resp.Content, *lastTruncated)
	*lastTruncated = resp.Truncated()

	// assistant 落库必须在工具执行之前：工具跑一半崩了，上下文仍然自洽
	a.memory.AppendAssistant(result.SessionID, resp)
	*messages = append(*messages, resp.ToAssistantMessage())

	if !resp.HasToolCalls() && tv != nil {
		// 纯文本空转检测：跨轮追踪「无工具调用」时模型 content 是否重复（reasoning 不影响判定）
		// tv 已在 runRound 中由 textLoop.Observe 计算

		// [DEBUG] 临时日志：每轮输出 content/reasoning 长度和预览 + 检测结果，确认根因后移除
		log.Info("[TEXT-LOOP-OBSERVE] round="+strconv.Itoa(round)+
			" streak="+strconv.Itoa(tv.Streak)+" looped="+strconv.FormatBool(tv.Looped)+
			" contentLen="+strconv.Itoa(len(resp.Content))+
			" reasoningLen="+strconv.Itoa(len(resp.Reasoning))+
			" contentHead="+firstN(resp.Content, 80)+
			" reasoningHead="+firstN(resp.Reasoning, 80))

		// streak=2（首次检测到重复）：渲染前端可见告警（含重复内容预览 + 提交参数），不再只写后端日志
		if tv.DiagInfo != "" {
			excerpt := firstN(nz(resp.Reasoning), 160)
			if excerpt == "" {
				excerpt = firstN(nz(resp.Content), 160)
			}
			tip := "⚠️ 文本空转预警（第 " + strconv.Itoa(round) + " 轮）：模型连续 " + strconv.Itoa(tv.Streak) +
				" 轮输出了完全相同的内容，且未调用任何工具。若继续重复将在第 " + strconv.Itoa(a.config.StagnationThreshold()) +
				" 轮自动终止。\n模型=" + req.Model.Model + " ｜ worker=" + req.WorkerID() +
				"\n重复预览：「" + excerpt + "」"
			a.memory.AppendNotice(result.SessionID, tip)
			out.OnEvent(agentsvc.Of(agentsvc.TEXT_LOOP_WARNING, "message", tip, "streak", tv.Streak, "round", round,
				"model", req.Model.Model, "worker", req.WorkerID()))
		}

		if tv.Looped {
			tip := "⛔ 文本空转已终止：检测到连续 " + strconv.Itoa(tv.Streak) + " 轮模型输出了完全相同的内容且无工具调用，已终止本轮以避免空耗。"
			out.OnEvent(agentsvc.Of(agentsvc.TEXT_LOOP_ABORT, "message", tip, "streak", tv.Streak))
			a.memory.AppendNotice(result.SessionID, tip)
			*messages = append(*messages, model.UserMessage(tip))
			o.Exit = agentsvc.EXIT_STAGNATION
			o.Looped = true
			return o
		}
		// 残缺工具调用被丢弃：提示用更小参数重试，并可在自愈窗口内注入空转告警
		if dropped > 0 {
			tip := "上一次工具调用的参数因长度限制被截断（已丢弃 " + strconv.Itoa(dropped) +
				" 个残缺调用），请用更小的参数重新调用，或直接回答。"
			a.notice(result.SessionID, out, tip)
			*messages = append(*messages, model.UserMessage(tip))
			if tv.NeedsFeedback {
				fb := guard.FeedbackMessageText(tv.Streak)
				a.notice(result.SessionID, out, "触发文本空转提前反馈（连续重复，已提示 LLM 自愈）："+fb)
				*messages = append(*messages, model.UserMessage(fb))
			}
			return o // 继续下一轮
		}
		// 回复被截断：提示从截断处续写（但若已陷入相同文本空转，先注入告警让其换路）
		if resp.Truncated() && round < maxRounds && !out.Cancelled() {
			*messages = append(*messages, model.UserMessage("上一段回复因长度限制被截断，请从截断处继续，不要重复已输出的内容。"))
			if tv.NeedsFeedback {
				fb := guard.FeedbackMessageText(tv.Streak)
				a.notice(result.SessionID, out, "触发文本空转提前反馈（连续重复，已提示 LLM 自愈）："+fb)
				*messages = append(*messages, model.UserMessage(fb))
			}
			return o // 继续下一轮（续写）
		}
		o.Exit = agentsvc.EXIT_STOP
		o.Stop = true
		return o
	}
	return a.handleToolCalls(req, result, out, ctx, messages, resp.ToolCalls,
		fingerprints, stagnation, pausedTools, round)
}

// handleToolCalls 依次执行本轮的工具调用，检测打转/停滞/取消；返回是否需终止本轮循环。
func (a *DefaultAgent) handleToolCalls(req *agentsvc.AgentRequest, result *agentsvc.ChatResult, out agentsvc.AgentListener, ctx *tsvc.ToolContext,
	messages *[]model.ChatMessage, toolCalls []model.ToolCall,
	fingerprints map[string]int, stagnation *guard.StagnationDetector,
	pausedTools map[string]bool, round int) *roundOutcome {

	o := &roundOutcome{}
	// 诊断日志统一 tag：AgentLoop（与引擎层 run:start / run:exit 同 tag，便于 grep 一条 run 的完整链路）。
	loopLog := common.LogOf("AgentLoop")
	wid := ""
	if req != nil && req.Worker != nil {
		wid = req.Worker.ID
	}
	// 温和终止：被暂停的工具数达到此上限仍无法推进，判定真卡死 → 硬终止（安全兜底）
	const pauseLimit = 3
	// 累计本轮回话中需要回传给 LLM 的非致命告警（在工具循环结束后统一追加）。
	feedback := []string{}
	for _, tc := range toolCalls {
		if out.Cancelled() {
			// 诊断：用户取消触发的终止。
			loopLog.Infof("[loop:guard] worker=%s session=%s reason=cancelled(用户取消) 终止本轮", wid, result.SessionID)
			o.Exit = agentsvc.EXIT_CANCELLED
			o.Cancelled = true
			break
		}
		// 温和终止：已被暂停的工具不再执行，直接返回「已暂停」结果，避免重入停滞死循环
		if pausedTools[tc.Name] {
			loopLog.Infof("[loop:skip-paused] worker=%s session=%s tool=%s (已被暂停，本轮跳过执行)", wid, result.SessionID, tc.Name)
			tip := "工具「" + tc.Name + "」因连续产出相同结果已被暂停，本轮跳过执行，请改用其他工具或直接给出结论。"
			*messages = append(*messages, model.ToolMessage(tc.ID, tc.Name, tip))
			a.memory.AppendTool(result.SessionID, tc.ID, tc.Name, tip)
			continue
		}
		// 工具语义（只读/幂等 vs 变更型），用于决定「重复调用」是否构成打转。
		// 只读/幂等工具（如 browser_exec、网页读取）重复调用属正常重试，不应硬终止本轮。
		t := a.tools.Get(tc.Name)
		sem := tsvc.MUTATING
		if t != nil {
			sem = t.Semantics()
		}
		key := tc.Fingerprint()
		fingerprints[key]++
		seen := fingerprints[key]

		if seen >= a.config.LoopThreshold() {
			if sem == tsvc.READ_ONLY {
				// 只读/幂等工具重复调用：跳过硬终止，照常执行该工具调用。
				// 停滞护栏已对只读工具豁免，循环收敛交给引擎自身的调用/时长上限，避免把
				// 浏览器类重试误判为「打转」而把整个 agent loop 中断。
			} else {
				// 诊断：变更型工具被以相同参数重复调用达到阈值 → 指纹硬护栏触发，终止本轮。
				loopLog.Warnf("[loop:guard] worker=%s session=%s reason=loop_detected(工具重复调用达护栏阈值) tool=%s count=%d threshold=%d fp=%s",
					wid, result.SessionID, tc.Name, seen, a.config.LoopThreshold(), key)
				tip := "检测到重复调用「" + tc.Name + "」" + strconv.Itoa(seen) + " 次，已终止以避免打转。"
				a.notice(result.SessionID, out, tip)
				*messages = append(*messages, model.ToolMessage(tc.ID, tc.Name, tip))
				a.memory.AppendTool(result.SessionID, tc.ID, tc.Name, tip)
				o.Exit = agentsvc.EXIT_LOOP_DETECTED
				o.Looped = true
				break
			}
		}
		r := a.execTool(result, out, ctx, messages, tc)
		// 停滞护栏：使用 StagnationDetector 判定（签名含参数指纹+输出）。只读工具已在上游豁免。
		v := stagnation.Observe(tc, r, sem)

		// streak=2（首次检测到工具重复）：渲染前端可见告警（含工具/参数/输出预览），不再只写后端日志
		if v.DiagInfo != "" && !v.Skipped {
			tip := "⚠️ 工具停滞预警（第 " + strconv.Itoa(round) + " 轮）\n" + guard.FeedbackMessage(tc, v.Streak)
			out.OnEvent(agentsvc.Of(agentsvc.STAGNATION_WARNING, "message", tip, "tool", tc.Name, "streak", v.Streak, "round", round))
			a.memory.AppendNotice(result.SessionID, tip)
		}

		if v.Stagnated {
			// 温和终止：优先「暂停该工具 + 给模型一次换路机会」，而非直接杀掉整个任务
			if guard.ShouldHardTerminateOnStagnation(len(pausedTools), pauseLimit) {
				// 诊断：多个工具已被暂停仍无法推进 → 停滞硬终止。
				loopLog.Warnf("[loop:guard] worker=%s session=%s reason=stagnation(工具连续相同结果停滞,硬终止) tool=%s streak=%d paused=%d",
					wid, result.SessionID, tc.Name, v.Streak, len(pausedTools))
				tip := "⛔ 工具停滞已终止：检测到连续 " + strconv.Itoa(v.Streak) + " 次工具「" + tc.Name +
					"」产出完全相同的结果，且已有多个工具被暂停仍无法推进，已终止本轮。"
				out.OnEvent(agentsvc.Of(agentsvc.STAGNATION_ABORT, "message", tip, "tool", tc.Name, "streak", v.Streak))
				a.memory.AppendNotice(result.SessionID, tip)
				*messages = append(*messages, model.ToolMessage(tc.ID, tc.Name, tip))
				a.memory.AppendTool(result.SessionID, tc.ID, tc.Name, tip)
				o.Exit = agentsvc.EXIT_STAGNATION
				o.Looped = true
				break
			}
			// 暂停该工具 + 注入换路提示，continue 给模型下一轮恢复机会（不终止任务）
			pausedTools[tc.Name] = true
			loopLog.Infof("[loop:stagnation-paused] worker=%s session=%s tool=%s streak=%d paused=%d (暂停该工具，给模型一次换路机会)",
				wid, result.SessionID, tc.Name, v.Streak, len(pausedTools))
			pauseTip := "⏸️ 工具「" + tc.Name + "」已暂时禁用：检测到连续 " + strconv.Itoa(v.Streak) +
				" 次调用产出完全相同的结果，已给模型一次换路机会（已暂停 " + strconv.Itoa(len(pausedTools)) + " 个工具）。"
			out.OnEvent(agentsvc.Of(agentsvc.STAGNATION_PAUSED, "message", pauseTip, "tool", tc.Name, "streak", v.Streak))
			a.memory.AppendNotice(result.SessionID, pauseTip)
			*messages = append(*messages, model.ToolMessage(tc.ID, tc.Name, pauseTip))
			a.memory.AppendTool(result.SessionID, tc.ID, tc.Name, pauseTip)
			feedback = append(feedback, pauseTip)
			continue
		} else if v.NeedsFeedback {
			// 尚未达硬阈值，但已连续重复 —— 注入可操作告警让 LLM 下一轮自愈（不终止）
			feedback = append(feedback, guard.FeedbackMessage(tc, v.Streak))
		}
	}
	// 工具循环结束后，把告警作为一条 user 消息追加（位于全部 tool 结果之后）。
	if len(feedback) > 0 && !o.Looped && !o.Cancelled {
		w := strings.Join(feedback, "\n\n")
		*messages = append(*messages, model.UserMessage(w))
		a.notice(result.SessionID, out, "触发停滞提前反馈（连续重复，已提示 LLM 自愈）："+w)
	}
	return o
}

// buildChatRequest 按当前请求、上下文与工具清单构造一次模型调用参数。
func (a *DefaultAgent) buildChatRequest(req *agentsvc.AgentRequest, systemPrompt string, messages []model.ChatMessage, toolSpecs jsonx.Array) (*model.ChatRequest, error) {
	// 视觉模型：把用户消息里的图片引用读成 base64 data URL（无论模型能否访问本机地址都能识别）
	a.fillVisionDataUrls(messages, req.Model.ImageURLEnabled)
	// 统计消息中的图片数量（用于诊断）
	imgCount := 0
	for _, m := range messages {
		imgCount += len(m.Images)
	}
	if imgCount > 0 {
		log.Info("模型请求包含 " + strconv.Itoa(imgCount) + " 张图片, imageUrlEnabled=" + strconv.FormatBool(req.Model.ImageURLEnabled) +
			", model=" + req.Model.Model)
		for _, m := range messages {
			for _, im := range m.Images {
				if im.DataURL != "" {
					log.Info("  图片 dataUrl 前80字=" + firstN(im.DataURL, 80) + "... 总长度=" + strconv.Itoa(len(im.DataURL)))
				} else {
					log.Info("  图片无dataUrl! url=" + im.URL + " mime=" + im.MIME)
				}
			}
		}
	}
	// 最优 buildmessage 算法：轻量归一化（孤儿工具对修复 / 合并 user / 多模态降级）+ 系统提示缓存注入 + 组装。
	// systemPrompt 由调用方确定（worker 默认提示词，或画布节点逐节点覆盖后的提示词）。
	return a.builder.BuildRequest(messages, buildmessage.Request{
		SystemPrompt: systemPrompt,
		Model: buildmessage.ModelSpec{
			Model:           req.Model.Model,
			Temperature:     req.Model.Temperature,
			MaxTokens:       req.Model.MaxTokens,
			Thinking:        req.Model.Thinking,
			ReasoningEffort: req.Model.ReasoningEffort,
			ImageURLEnabled: req.Model.ImageURLEnabled,
			SupportsImages:  req.Model.ImageURLEnabled,
			Stream:          req.Stream,
		},
		ToolSpecs: toolSpecs,
	})
}

// fillVisionDataUrls 视觉模型：把用户消息里的图片引用读成 base64 data URL，供模型直接识别。
func (a *DefaultAgent) fillVisionDataUrls(messages []model.ChatMessage, vision bool) {
	if !vision {
		for _, m := range messages {
			if m.Role == model.RoleUser && len(m.Images) > 0 {
				log.Warn("消息含 " + strconv.Itoa(len(m.Images)) + " 张图片但 imageUrlEnabled=false，图片将以 URL 形式发送（模型可能无法识别）")
				break
			}
		}
		return
	}
	uploads := filepath.Join(a.config.RootDir(), "uploads")
	filled, skipped, failed := 0, 0, 0
	for i := range messages {
		m := &messages[i]
		if m.Role != model.RoleUser || len(m.Images) == 0 {
			continue
		}
		for j := range m.Images {
			im := &m.Images[j]
			if im.DataURL != "" {
				skipped++
				continue
			}
			du := readImageDataUrl(uploads, *im)
			if du != "" {
				im.DataURL = du
				filled++
			} else {
				failed++
			}
		}
	}
	if filled > 0 || failed > 0 {
		log.Info("视觉图片处理: 成功转base64=" + strconv.Itoa(filled) + " 跳过(已有)=" + strconv.Itoa(skipped) + " 读取失败=" + strconv.Itoa(failed))
	}
}

// readImageDataUrl 读图片文件转 base64 data URL。
func readImageDataUrl(uploads string, im model.ImageRef) string {
	file := resolveUploadFile(uploads, im.URL)
	if file == "" {
		log.Warn("图片文件不存在: url=" + im.URL + " uploadsDir=" + uploads)
		return ""
	}
	data, err := os.ReadFile(file)
	if err != nil {
		log.Warn("图片文件读取失败: path=" + file + " error=" + err.Error())
		return ""
	}
	mime := im.MIME
	if mime == "" {
		mime = probeMime(file)
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}

// resolveUploadFile 从 url 解析出 uploads 目录下的真实文件路径，越界或非常规文件返回 ""。
func resolveUploadFile(uploads, url string) string {
	if url == "" {
		return ""
	}
	var name string
	if idx := strings.Index(url, "/uploads/"); idx >= 0 {
		name = url[idx+len("/uploads/"):]
	} else if strings.HasPrefix(url, "/") {
		name = url[1:]
	} else {
		name = url
	}
	if q := strings.Index(name, "?"); q >= 0 {
		name = name[:q]
	}
	p := filepath.Clean(filepath.Join(uploads, name))
	if !common.IsWithin(uploads, p) || !isRegularFile(p) {
		return ""
	}
	return p
}

// probeMime 按扩展名探测 MIME。
func probeMime(file string) string {
	n := strings.ToLower(filepath.Base(file))
	switch {
	case strings.HasSuffix(n, ".png"):
		return "image/png"
	case strings.HasSuffix(n, ".jpg"), strings.HasSuffix(n, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(n, ".gif"):
		return "image/gif"
	case strings.HasSuffix(n, ".webp"):
		return "image/webp"
	case strings.HasSuffix(n, ".bmp"):
		return "image/bmp"
	default:
		return "application/octet-stream"
	}
}

// injectAttachments 把通用文件附件折叠进用户正文（参照 grok-build <file_contents> 模式）。
func (a *DefaultAgent) injectAttachments(text string, atts []jsonx.Object, attachTextCap int) string {
	if len(atts) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(text)
	touched := false
	for _, at := range atts {
		if at == nil {
			continue
		}
		kind := at.Str("kind")
		if kind == "image" {
			continue // 图片由视觉通道单独处理
		}
		name := at.Str("name")
		url := at.Str("url")
		content := at.Str("content")
		if content != "" {
			rc := []rune(content)
			body := content
			if len(rc) > attachTextCap {
				body = string(rc[:attachTextCap]) + "\n…（附件内容已截断，最大 " + strconv.Itoa(attachTextCap) + " 字符）"
			}
			// 按 grok-build 格式：逐行加行号前缀，包裹在 <file_contents> 标签中
			sb.WriteString("\n\n<file_contents name=\"")
			sb.WriteString(name)
			if url != "" {
				sb.WriteString("\" url=\"")
				sb.WriteString(url)
			}
			sb.WriteString("\">\n")
			lines := strings.Split(body, "\n")
			for i, line := range lines {
				if i > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString(strconv.Itoa(i + 1))
				sb.WriteString("→")
				sb.WriteString(line)
			}
			sb.WriteString("\n</file_contents>")
			touched = true
		} else if url != "" {
			sb.WriteString("\n[附件文件 ")
			sb.WriteString(name)
			sb.WriteString("](")
			sb.WriteString(url)
			sb.WriteString(")")
			touched = true
		}
	}
	if !touched {
		return ""
	}
	return sb.String()
}

// handleRunError 统一收尾异常：按类型补全错误信息并走 fail 收尾。
func (a *DefaultAgent) handleRunError(result *agentsvc.ChatResult, out agentsvc.AgentListener, err error) {
	if be := common.AsBizError(err); be != nil {
		a.fail(result, out, be.Code+": "+be.Msg)
		return
	}
	log.Errorf("agent 主循环异常 session=%s err=%v", result.SessionID, err)
	a.fail(result, out, "模型调用失败: "+common.Brief(err))
}

// finalizeResult 收尾：填耗时、派发 DONE 事件（SSE 必须有 DONE 收尾）；不再写一级调用追踪。
func (a *DefaultAgent) finalizeResult(result *agentsvc.ChatResult, req *agentsvc.AgentRequest,
	messages []model.ChatMessage, start time.Time, out agentsvc.AgentListener) {
	result.DurationMs = time.Since(start).Milliseconds()
	a.dbg.Event(result.SessionID, "run_end",
		"exit", result.ExitCondition, "success", result.Success,
		"rounds", result.Rounds, "durationMs", result.DurationMs,
		"tools", len(result.ToolsCalled))
	out.OnEvent(agentsvc.NewAgentEvent(agentsvc.DONE, result.ToJSON()))
}

// ------------------------------------------------------------ 工具执行

// execTool 执行一次工具调用并回喂模型上下文。
func (a *DefaultAgent) execTool(result *agentsvc.ChatResult, out agentsvc.AgentListener, ctx *tsvc.ToolContext,
	messages *[]model.ChatMessage, tc model.ToolCall) tsvc.ToolResult {
	args := tc.Args()
	out.OnEvent(agentsvc.Of(agentsvc.TOOL_START, "id", tc.ID, "name", tc.Name, "args", args))
	a.dbg.Event(result.SessionID, "tool_start", "id", tc.ID, "name", tc.Name)

	r := a.tools.Invoke(tc.Name, args, ctx)
	result.ToolsCalled = append(result.ToolsCalled, tc.Name)

	forModel := clip(r.Output, a.config.ToolOutputLimit())
	a.memory.AppendTool(result.SessionID, tc.ID, tc.Name, forModel)
	*messages = append(*messages, model.ToolMessage(tc.ID, tc.Name, forModel))

	out.OnEvent(agentsvc.Of(agentsvc.TOOL_END,
		"id", tc.ID,
		"name", tc.Name,
		"ok", r.Ok,
		"durationMs", r.DurationMs,
		"output", clip(r.Output, a.config.EventOutputLimit())))
	a.dbg.Event(result.SessionID, "tool_end", "id", tc.ID, "name", tc.Name,
		"ok", r.Ok, "durationMs", r.DurationMs)
	return r
}

// callSync 非流式调用：补发一次 delta，保证前端渲染路径与流式一致。
func (a *DefaultAgent) callSync(client spi.ModelClient, cr *model.ChatRequest, out agentsvc.AgentListener) (*model.ChatResponse, error) {
	resp, err := client.Chat(cr)
	if err != nil {
		return nil, err
	}
	if resp.Reasoning != "" {
		out.OnEvent(agentsvc.Reasoning(resp.Reasoning))
	}
	if resp.Content != "" {
		out.OnEvent(agentsvc.Delta(resp.Content))
	}
	return resp, nil
}

// adapt 把 AgentListener 包裹成流式监听器。
func adapt(out agentsvc.AgentListener) spi.StreamListener {
	return agentStreamListener{out: out}
}

// agentStreamListener AgentListener → spi.StreamListener 适配器。
type agentStreamListener struct {
	out agentsvc.AgentListener
}

func (l agentStreamListener) OnContent(delta string) {
	if delta != "" {
		l.out.OnEvent(agentsvc.Delta(delta))
	}
}

func (l agentStreamListener) OnReasoning(delta string) {
	if delta != "" {
		l.out.OnEvent(agentsvc.Reasoning(delta))
	}
}

func (l agentStreamListener) OnToolCallDelta(index int, snapshot model.ToolCall) {
	l.out.OnEvent(agentsvc.Of(agentsvc.TOOL_DELTA,
		"index", index, "id", snapshot.ID, "name", snapshot.Name, "arguments", snapshot.Arguments))
}

func (l agentStreamListener) Cancelled() bool {
	return l.out.Cancelled()
}

// firstTokenTimer 流式首 token 计时器：包裹真实 listener，记录首个内容分片相对请求发起的延迟。
type firstTokenTimer struct {
	delegate     spi.StreamListener
	base         time.Time
	mu           sync.Mutex
	firstTokenMs int64
}

func newFirstTokenTimer(delegate spi.StreamListener) *firstTokenTimer {
	if delegate == nil {
		delegate = spi.NopStreamListener{}
	}
	return &firstTokenTimer{delegate: delegate, base: time.Now(), firstTokenMs: -1}
}

func (f *firstTokenTimer) mark() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.firstTokenMs < 0 {
		f.firstTokenMs = time.Since(f.base).Milliseconds()
	}
}

func (f *firstTokenTimer) OnContent(delta string) {
	f.mark()
	f.delegate.OnContent(delta)
}

func (f *firstTokenTimer) OnReasoning(delta string) {
	f.mark()
	f.delegate.OnReasoning(delta)
}

func (f *firstTokenTimer) OnToolCallDelta(index int, snapshot model.ToolCall) {
	f.mark()
	f.delegate.OnToolCallDelta(index, snapshot)
}

func (f *firstTokenTimer) Cancelled() bool {
	return f.delegate.Cancelled()
}

func (f *firstTokenTimer) FirstTokenMs() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.firstTokenMs
}

// ------------------------------------------------------------ 内部

// workingDirOf worker 的工作目录；未指定时按 worker 名分配 ./.mowen/workspace/<拼音大写>。
func (a *DefaultAgent) workingDirOf(w *daosvc.Worker) string {
	var raw, name string
	if w != nil {
		raw = w.WorkingDir
		name = w.Name
	}
	return common.ResolveWorkerWorkingDir(raw, name, a.config.Workspace())
}

// toolDisabledNames 从 worker.config 的 tools/skills/mcp.disabled 收集工具黑名单，
// 供 ToolPolicy 收窄可见工具集（使 worker 能力面板"停用项"真正生效）。
// 工具名在注册表中可能带前缀（如 skill_<name>、mcp_<server>_<tool>），这里按原样收集，
// 命中即禁用；未命中的项保持默认放行，不影响其他工具。
func toolDisabledNames(req *agentsvc.AgentRequest) []string {
	if req == nil || req.Worker == nil {
		return nil
	}
	cfg := req.Worker.ConfigJSON()
	denied := make([]string, 0)
	for _, key := range []string{"tools", "skills", "mcp"} {
		sub := cfg.Obj(key)
		arr := sub.Arr("disabled")
		for i := 0; i < arr.Size(); i++ {
			if n := strings.TrimSpace(arr.Str(i)); n != "" {
				denied = append(denied, n)
			}
		}
	}
	return denied
}

// notice 发一条系统提示（展示 + 落库）。
func (a *DefaultAgent) notice(sessionID string, out agentsvc.AgentListener, text string) {
	a.memory.AppendNotice(sessionID, text)
	out.OnEvent(agentsvc.Of(agentsvc.NOTICE, "text", text))
}

// fail 收尾：填失败信息、写中断提示、派发 ERROR 事件。
func (a *DefaultAgent) fail(result *agentsvc.ChatResult, out agentsvc.AgentListener, message string) {
	result.Success = false
	result.ExitCondition = agentsvc.EXIT_ERROR
	result.Error = message
	// 失败原因以「异常消息」落库（role=error），刷新页面后仍以红色 error 气泡呈现，而非仅隐藏在日志里
	if result.SessionID != "" {
		func() {
			defer func() { _ = recover() }()
			a.memory.AppendError(result.SessionID, result.Error)
		}()
	}
	out.OnEvent(agentsvc.Of(agentsvc.ERROR, "message", result.Error))
	a.dbg.Event(result.SessionID, "error", "message", result.Error)
}


// recordSampling 录制一次 LLM 采样。任何写入异常静默吞掉，不阻断主链路。
func (a *DefaultAgent) recordSampling(result *agentsvc.ChatResult, req *agentsvc.AgentRequest, cr *model.ChatRequest,
	resp *model.ChatResponse, stream bool, firstTokenMs int64) {
	if result.SessionID == "" {
		return
	}
	defer func() { _ = recover() }()
	s := &daosvc.SamplingLog{}
	s.ID = common.IDOf("sm")
	s.SessionID = result.SessionID
	s.Seq = a.conversationDao.MaxSamplingSeq(result.SessionID) + 1
	s.CreatedAt = time.Now().UnixMilli()
	s.Provider = nz(req.Model.Provider)
	s.Model = nz(req.Model.Model)
	s.BaseURL = nz(req.Model.BaseURL)
	if stream {
		s.Kind = "stream"
	} else {
		s.Kind = "chat"
	}
	s.PromptTokens = resp.PromptTokens
	s.CompletionTokens = resp.CompletionTokens
	s.TotalTokens = resp.TotalTokens
	s.FirstTokenMs = firstTokenMs
	s.LatencyMs = resp.LatencyMs
	s.FinishReason = nz(resp.FinishReason)
	s.Success = true
	s.Error = ""
	s.Request = clip(cr.ToJSON().JSON(), 20000)
	s.Response = clip(resp.ToJSON().JSON(), 20000)
	a.conversationDao.AppendSampling(s)
}

// recordRoundTrace 录制一轮细粒度调用追踪（始终记录，不受采样日志开关控制）。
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
