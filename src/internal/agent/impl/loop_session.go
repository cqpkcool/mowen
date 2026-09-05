package impl

import (
	"strings"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/agent/guard"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/impl"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"

	bgpkg "github.com/mowen/mowen-go/src/internal/bg"
)

// loopSessionState 一次「画布可控」的 agent 运行会话状态。
//
// 与 runAgentLoop 的循环内局部状态对齐：模型客户端、工具上下文、工具规格、停滞/空转护栏、暂停工具集合、
// 指纹表、消息列表与逐轮追踪所需的计数。引擎每进入一个 model / tools 节点就调用对应 Step，
// 把「模型→工具→回喂」的循环控制权交给画布，而不是由 DefaultAgent.Run 一把跑完。
type loopSessionState struct {
	agent      *DefaultAgent
	req        *agentsvc.AgentRequest
	out        agentsvc.AgentListener
	sessionID  string
	client     spi.ModelClient
	ctx        *tsvc.ToolContext
	toolSpecs  jsonx.Array
	result     *agentsvc.ChatResult
	messages   []model.ChatMessage
	content    *strings.Builder
	reasoning  *strings.Builder
	fingerprints map[string]int
	stagnation *guard.StagnationDetector
	textLoop   *guard.TextLoopDetector
	pausedTools map[string]bool
	round      int
	maxRounds  int
	lastTruncated bool
	preLoopCount  int
}

// NewLoopSession 开启一次画布可控的 agent 运行会话（实现 agentsvc.LoopSession）。
//
// 与 Run/runAgentLoop 的 setup 段保持一致：构建工具策略、创建模型客户端、工具上下文、护栏与消息上下文。
// 不在此落库用户输入——由画布引擎按节点决定是否注入（聊天主链路已在调度器落库，手动运行由首个 model 节点注入）。
func (a *DefaultAgent) NewLoopSession(req *agentsvc.AgentRequest, out agentsvc.AgentListener, sessionID string) (agentsvc.LoopSession, error) {
	if req == nil || req.Worker == nil {
		return nil, common.ErrBadRequest("loop session 请求不完整：worker 缺失")
	}
	o := out
	if o == nil {
		o = agentsvc.NOOP
	}

	// 工具策略：与 runAgentLoop 一致（显式 ToolPolicy 优先，否则按 Mode 推导 + worker.config 收窄）。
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

	client, err := impl.Create(req.Model)
	if err != nil {
		return nil, err
	}
	ctx := tsvc.New(a.workingDirOf(req.Worker), req.WorkerID(), sessionID,
		a.conversationDao, bgpkg.Instance(), o.Cancelled)

	// 消息上下文：从会话历史构建（不含系统提示，由 buildmessage 在 BuildRequest 时注入）。
	history := a.memory.LoadContext(sessionID)
	messages, _, berr := a.builder.BuildContext(buildmessage.Request{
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
		CharBudget:    a.config.ContextCharBudget(),
		TokenBudget:   a.config.ContextTokenBudget(),
		HeadProtect:   a.config.ContextHeadProtect(),
		TailRatio:     a.config.ContextTailRatio(),
		ToolResultMax: a.config.ContextToolResultMaxChars(),
	})
	if berr != nil {
		return nil, common.ErrBadRequest("上下文构建失败：" + berr.Error())
	}

	return &loopSessionState{
		agent:      a,
		req:        req,
		out:        o,
		sessionID:  sessionID,
		client:     client,
		ctx:        ctx,
		toolSpecs:  toolSpecs,
		result:     &agentsvc.ChatResult{SessionID: sessionID, ExitCondition: agentsvc.EXIT_STOP, Success: true, TraceID: common.IDTrace()},
		messages:   messages,
		content:    &strings.Builder{},
		reasoning:  &strings.Builder{},
		fingerprints: map[string]int{},
		stagnation: guard.NewStagnationDetector(a.config.StagnationThreshold(), a.config.StagnationFeedbackAt(), a.config.StagnationFeedback()),
		textLoop:   guard.NewTextLoopDetector(a.config.StagnationThreshold(), a.config.StagnationFeedbackAt(), a.config.StagnationFeedback()),
		pausedTools:  map[string]bool{},
		maxRounds:   maxIntLocal(1, a.config.MaxLoopRounds()),
		preLoopCount: len(messages),
	}, nil
}

// ModelStep 单轮模型调用（不执行工具）。实现 agentsvc.LoopSession。
//
// userText 非空时先追加为用户消息（引擎在首个 model 节点注入任务；聊天主链路已落库，传空串避免重复）。
// 调用模型一次，落库 assistant，返回响应（可能携带工具调用）；模型调用失败返回 error。
func (s *loopSessionState) ModelStep(userText string) (*model.ChatResponse, error) {
	if userText != "" {
		s.messages = append(s.messages, model.UserMessage(userText))
	}
	s.round++
	if s.out.Cancelled() {
		return nil, common.ErrBadRequest("用户已取消")
	}
	s.out.OnEvent(agentsvc.Of(agentsvc.ROUND, "round", s.round, "max", s.maxRounds))
	s.agent.dbg.Event(s.sessionID, "round_start", "loop_index", s.round, "max", s.maxRounds)

	cr, berr := s.agent.buildChatRequest(s.req, s.messages, s.toolSpecs)
	if berr != nil {
		return nil, berr
	}
	var (
		resp *model.ChatResponse
		err  error
	)
	if s.req.Stream {
		ft := newFirstTokenTimer(adapt(s.out))
		resp, err = s.client.ChatStream(cr, ft)
	} else {
		resp, err = s.agent.callSync(s.client, cr, s.out)
	}
	if err != nil {
		return nil, err
	}

	accumulateUsage(s.result, resp)
	appendText(s.reasoning, resp.Reasoning, false)
	dropped := resp.DropCorruptToolCalls()
	appendText(s.content, resp.Content, s.lastTruncated)
	s.lastTruncated = resp.Truncated()

	// assistant 落库必须在工具执行之前：工具跑一半崩了，上下文仍然自洽。
	s.agent.memory.AppendAssistant(s.sessionID, resp)
	s.messages = append(s.messages, resp.ToAssistantMessage())

	// 逐轮追踪（与 runRound 对齐；文本空转检测交给引擎在 branch 节点上游控，此处传 nil）。
	s.agent.recordRoundTrace(s.req, s.result, s.round, s.preLoopCount, s.messages, cr, resp, nil, "", s.out)
	if dropped > 0 {
		tip := "上一次工具调用的参数因长度限制被截断（已丢弃 " + itoa(dropped) + " 个残缺调用），请用更小的参数重新调用，或直接回答。"
		s.agent.notice(s.sessionID, s.out, tip)
	}
	return resp, nil
}

// ToolStep 执行给定工具调用（通常来自上一次 ModelStep 的响应），落库工具结果。
// 实现 agentsvc.LoopSession。返回 stop=true 表示应终止本轮（停滞/取消）。
func (s *loopSessionState) ToolStep(calls []model.ToolCall) (bool, error) {
	if len(calls) == 0 {
		return false, nil
	}
	o := s.agent.handleToolCalls(s.req, s.result, s.out, s.ctx, &s.messages, calls,
		s.fingerprints, s.stagnation, s.pausedTools, s.round)
	if o.Cancelled {
		return true, nil
	}
	if o.Looped {
		return true, nil
	}
	return false, nil
}

// SessionID 底层会话 id。
func (s *loopSessionState) SessionID() string { return s.sessionID }

// Close 释放资源。
func (s *loopSessionState) Close() {
	if s.client != nil {
		if c, ok := s.client.(interface{ Close() error }); ok {
			_ = c.Close()
		}
	}
}

// itoa 小工具，避免为单次调用引入 strconv 依赖（保持与包内风格一致）。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	buf := [20]byte{}
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

var _ agentsvc.LoopSession = (*loopSessionState)(nil)
