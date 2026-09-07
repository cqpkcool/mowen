package impl

import (
	"strconv"
	"strings"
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
	// retryMax 模型调用失败重试次数：worker 生效配置（全局默认叠加 workers.config 覆盖），
	// 会话创建时解析一次。0 也合法（不重试）；负值回退全局默认。
	retryMax int
	lastTruncated bool
	preLoopCount  int
	// lastReq 最近一次 ModelStep 组装出的模型请求（供可观测/测试探针读取，如 agent loop 的节点测试功能）。
	// 仅记录指针，不增加任何拷贝开销；生产链路不使用它。
	lastReq *model.ChatRequest
	// 逐节点覆盖层：节点执行器在每个 model/tools/judge/validate 节点执行 ModelStep 前注入，
	// 使「节点改了配置后真正影响运行」。节点字段为空时回落到基线（worker 默认），而非上一节点覆盖。
	effSystemPrompt string
	effConfig       jsonx.Object
	baseModel       cfg.ModelConfig
	baseMode        string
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

	// 重试次数取 worker 生效配置（全局默认叠加 workers.config["modelRetryCount"] 覆盖），
	// 使 worker 弹窗里配置的「模型调用失败重试次数」对 agent loop 真正生效，而非恒用全局值。
	retryMax := resolveRetryMax(a.config, req.Worker)

	client, err := impl.Create(req.Model)
	if err != nil {
		return nil, err
	}
	ctx := tsvc.New(a.workingDirOf(req.Worker), req.WorkerID(), sessionID,
		a.conversationDao, bgpkg.Instance(), o.Cancelled)

	// 消息上下文：从会话历史构建（不含系统提示，由 buildmessage 在 BuildRequest 时注入）。
	// 上下文预算取 worker 生效值（全局默认叠加 workers.config 覆盖），与 Agent.Run 主循环路径对齐。
	effCfg := resolveContextConfig(a.config, req.Worker)
	history := a.memory.LoadContext(sessionID)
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
	})
	if berr != nil {
		return nil, common.ErrBadRequest("上下文构建失败：" + berr.Error())
	}
	// 写入会话级压缩快照，供 /context-usage 面板回填真实的「自动压缩 N 次 / 本次折叠丢弃」信息。
	compression.Record(sessionID, rpt, effCfg.ContextCharBudget())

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
		retryMax:    retryMax,
		preLoopCount: len(messages),
		baseModel:       req.Model,
		baseMode:        req.Mode,
		effSystemPrompt: req.Worker.SystemPrompt,
	}, nil
}

// ApplyNodeOverride 注入当前画布节点的配置覆盖（系统提示词 / 模型 / 模式 / 工具禁用清单），
// 使「节点改了配置后真正影响运行」。字段为空表示回落到 worker 基线（而非上一节点的覆盖），
// 保证每个节点配置相互独立。仅当模型与当前不同时才重建模型客户端，避免无意义的连接开合。
//
// 该方法挂在具体 loopSessionState 上（未进 agentsvc.LoopSession 接口），节点执行器通过小接口做类型断言调用，
// 因此测试桩即使未实现也不会破坏编译——这是刻意设计（见 src/internal/loop/nodes/override.go）。
func (s *loopSessionState) ApplyNodeOverride(o *agentsvc.NodeModelOverride) {
	if o == nil {
		return
	}
	// 系统提示词：节点有则覆盖，空则回落 worker 默认（不继承上一节点）。
	if o.SystemPrompt != "" {
		s.effSystemPrompt = o.SystemPrompt
	} else {
		s.effSystemPrompt = s.req.Worker.SystemPrompt
	}
	// 模式：节点有则覆盖，空则回落 worker 默认。
	if o.Mode != "" {
		s.req.Mode = o.Mode
	} else {
		s.req.Mode = s.baseMode
	}
	// 工具禁用清单：节点有则覆盖，空则回落 worker 配置。
	if o.Config != nil {
		s.effConfig = o.Config
	} else {
		s.effConfig = nil
	}
	// 模型：节点有则覆盖，空则回落 worker 基线模型。
	if o.Model.Model != "" || o.Model.BaseURL != "" {
		if o.Model.Model != s.req.Model.Model || o.Model.BaseURL != s.req.Model.BaseURL {
			if c, err := impl.Create(o.Model); err == nil {
				if old, ok := s.client.(interface{ Close() error }); ok {
					_ = old.Close()
				}
				s.client = c
			}
		}
		s.req.Model = o.Model
	} else {
		s.req.Model = s.baseModel
	}
	s.recomputeToolSpecs()
}

// recomputeToolSpecs 依据当前 req 的模式/工具策略重算工具规格（节点改了 mode/config 后需重算）。
func (s *loopSessionState) recomputeToolSpecs() {
	var policy tsvc.ToolPolicy
	if s.req.ToolPolicy != nil {
		policy = s.req.ToolPolicy
	} else {
		policy = tsvc.PolicyFull
		if s.req.ReadOnlyTools() {
			policy = tsvc.PolicyReadOnly
		}
		if dn := s.disabledToolNames(); len(dn) > 0 {
			policy = tsvc.PolicyFilter(policy, dn)
		}
	}
	s.toolSpecs = s.agent.tools.SpecsWithPolicy(policy)
}

// disabledToolNames 当前生效的工具禁用清单（节点覆盖优先，否则取 worker.config）。
func (s *loopSessionState) disabledToolNames() []string {
	cfg := s.req.Worker.ConfigJSON()
	if s.effConfig != nil {
		cfg = s.effConfig
	}
	denied := make([]string, 0)
	for _, key := range []string{"tools", "skills", "mcp"} {
		arr := cfg.Obj(key).Arr("disabled")
		for i := 0; i < arr.Size(); i++ {
			if n := strings.TrimSpace(arr.Str(i)); n != "" {
				denied = append(denied, n)
			}
		}
	}
	return denied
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

	cr, berr := s.agent.buildChatRequest(s.req, s.effSystemPrompt, s.messages, s.toolSpecs)
	if berr != nil {
		return nil, berr
	}
	s.lastReq = cr
	// 模型调用对「瞬时失败」做有限次重试（与 Agent.Run 的 ModelRetryCount 对齐）：
	// 一次模型瞬时卡顿（只发 keepalive 不吐 token / 网络抖动 / 5xx）不应把长达数十分钟的多步
	// agent loop 整轮打挂。用户取消、鉴权 4xx 等确定性错误不重试。
	resp, err := s.callModelWithRetry(cr)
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

// callModelWithRetry 对模型调用做有限次重试，仅针对「瞬时可重试」错误。
// 用户取消、鉴权 4xx 等确定性错误直接返回，不重试。
// 重试次数取 worker 生效配置（retryMax，会话创建时由全局默认叠加 workers.config["modelRetryCount"] 解析）。
func (s *loopSessionState) callModelWithRetry(cr *model.ChatRequest) (*model.ChatResponse, error) {
	maxRetry := s.retryMax
	if maxRetry < 0 {
		maxRetry = s.agent.config.ModelRetryCount()
	}
	var lastErr error
	for attempt := 0; attempt <= maxRetry; attempt++ {
		if s.out.Cancelled() {
			return nil, common.ErrBadRequest("用户已取消")
		}
		if attempt > 0 {
			// 退避：第 1 次重试前等 1s，第 2 次前等 2s，避免对仍卡死的上游疯狂重试。
			time.Sleep(time.Duration(attempt) * time.Second)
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
		if err == nil {
			// 录制 LLM 采样（与 Agent.Run 路径的 recordSampling 对齐），供 /context-usage 面板
			// 取真实 prompt_tokens 作为「实际发送量」（sentSource=usage）。此前 loop 引擎不写
			// sampling 表，导致走画布的会话只能回退到估算值。
			s.agent.recordSampling(s.result, s.req, cr, resp, s.req.Stream, 0)
			return resp, nil
		}
		lastErr = err
		if !isRetryableModelError(err) {
			return nil, err
		}
		tip := "⚠️ 第 " + strconv.Itoa(attempt+1) + " 次模型调用失败（" + err.Error() + "），正在重试（" + strconv.Itoa(attempt) + "/" + strconv.Itoa(maxRetry) + "）…"
		s.agent.notice(s.sessionID, s.out, tip)
		s.agent.dbg.Event(s.sessionID, "model_retry", "attempt", attempt+1, "max", maxRetry, "err", err.Error())
	}
	return nil, lastErr
}

// resolveRetryMax 解析「模型调用失败重试次数」的 worker 生效值：
// 全局默认（ai.agent.modelRetryCount）叠加 workers.config["modelRetryCount"] 覆盖。
// worker 为 nil 时返回全局值。两处调用点：loop 引擎（callModelWithRetry）与 Agent.Run 主循环。
func resolveRetryMax(base cfg.ConfigService, w *daosvc.Worker) int {
	if base == nil {
		return 0
	}
	if w != nil {
		return cfg.NewMergedConfig(base, w.ConfigJSON()).ModelRetryCount()
	}
	return base.ModelRetryCount()
}

// resolveContextConfig 解析「上下文预算相关运行期参数」的 worker 生效值：
// 以全局默认配置（ai.context.*）为基底，叠加 workers.config 覆盖（contextCharBudget /
// contextMaxTokens / contextTokenBudget / contextHeadProtect / contextTailRatio /
// contextToolResultMaxChars），使 worker 弹窗里配置的上下文预算对普通对话与 agent loop
// 真正生效，而非恒用全局值。worker 为 nil 时回落全局。
//
// 全局热更新（PUT /api/ai/config 就地改写 aiManagementConfig.props，不替换指针）对基底实时生效——
// mergedConfig 每次调用都实时读 base，不缓存任何值。两处调用点：prepareContext 与 NewLoopSession。
func resolveContextConfig(base cfg.ConfigService, w *daosvc.Worker) cfg.ConfigService {
	if base == nil {
		return base
	}
	if w != nil {
		return cfg.NewMergedConfig(base, w.ConfigJSON())
	}
	return base
}

// isRetryableModelError 判断模型调用错误是否值得重试。
// 仅「瞬时类」错误重试：网络抖动、5xx、限流；
// 空闲超时（模型假活 / 线路静默）、用户取消、鉴权/参数 4xx 等不重试。
func isRetryableModelError(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	if strings.Contains(msg, "用户已取消") || strings.Contains(msg, "context canceled") {
		return false
	}
	if strings.Contains(msg, "401") || strings.Contains(msg, "403") || strings.Contains(msg, "400") {
		return false
	}
	// 空闲超时（内容感知 / 线路静默）：属「模型长时间未产出任何内容」，重试不会让它突然吐字，
	// 只会按 3×阈值 造成数十分钟挂起；直接判死，由 WireIdleMs 看门狗兜底真正死连接。
	if strings.Contains(msg, "stream idle timeout") || strings.Contains(msg, "stream wire idle timeout") {
		return false
	}
	for _, k := range []string{
		"connection reset", "broken pipe", "i/o timeout",
		"EOF", "503", "502", "504", "429",
		"deadline",
		// 连接建立类瞬时错误（2026-09-07）：推理服务重启/抖动窗口。
		// Windows: "connectex: No connection could be made because the target machine actively refused it."
		// Linux:   "connect: connection refused" / "no such host" / "network is unreachable"
		"refused", "no connection could be made", "connectex",
		"no such host", "network is unreachable", "connection aborted",
	} {
		if strings.Contains(msg, k) {
			return true
		}
	}
	return false
}

// ToolStep 执行给定工具调用（通常来自上一次 ModelStep 的响应），落库工具结果。
// 实现 agentsvc.LoopSession。返回 stop=true 表示应终止本轮（停滞/取消）。
func (s *loopSessionState) ToolStep(calls []model.ToolCall) (bool, string, error) {
	if len(calls) == 0 {
		return false, "", nil
	}
	o := s.agent.handleToolCalls(s.req, s.result, s.out, s.ctx, &s.messages, calls,
		s.fingerprints, s.stagnation, s.pausedTools, s.round)
	if o.Cancelled {
		return true, agentsvc.EXIT_CANCELLED, nil
	}
	if o.Looped {
		// o.Exit 为具体终止原因（EXIT_LOOP_DETECTED / EXIT_STAGNATION），透传给上层，
		// 让引擎退出行与 server.log 能直接判定「agent loop 因何中断」。
		return true, o.Exit, nil
	}
	return false, "", nil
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

// chatRequestExposer 暴露「最近一次 ModelStep 组装出的请求」，供 agent loop 节点测试等可观测探针读取。
// 故意不进 agentsvc.LoopSession 接口——测试桩无需实现也不会破坏编译，只有生产 loopSessionState 实现它。
type chatRequestExposer interface {
	LastRequest() *model.ChatRequest
}

// LastRequest 返回最近一次 ModelStep 组装出的模型请求（未调用过 ModelStep 时为 nil）。
func (s *loopSessionState) LastRequest() *model.ChatRequest { return s.lastReq }
