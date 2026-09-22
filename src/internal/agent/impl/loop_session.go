package impl

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/agent/guard"
	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/impl"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/compression"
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
	agent        *DefaultAgent
	req          *agentsvc.AgentRequest
	out          agentsvc.AgentListener
	sessionID    string
	client       spi.ModelClient
	ctx          *tsvc.ToolContext
	toolSpecs    jsonx.Array
	result       *agentsvc.ChatResult
	messages     []model.ChatMessage
	content      *strings.Builder
	reasoning    *strings.Builder
	fingerprints map[string]int
	stagnation   *guard.StagnationDetector
	// doom P0-4：同工具 + 同参数的打转检测（签名不含输出，与 stagnation 职责分离）。
	doom         *guard.DoomLoopDetector
	textLoop     *guard.TextLoopDetector
	pausedTools  map[string]bool
	round        int
	maxRounds    int
	// retryMax 模型调用失败重试次数：worker 生效配置（全局默认叠加 workers.config 覆盖），
	// 会话创建时解析一次。0 也合法（不重试）；负值回退全局默认。
	// 配置 schema 已约束 0–10，引擎不再额外封顶（此前硬上限 3 会导致 UI 配 5 实际只重试 3 次）。
	retryMax      int
	lastTruncated bool
	// debug 模型调用异常时的调试信息（供前端弹窗展示与复现）。
	debugModelSubmit jsonx.Object
	debugLastError   string
	debugRetryCount  int
	preLoopCount     int
	// lastReq 最近一次 ModelStep 组装出的模型请求（供可观测/测试探针读取，如 agent loop 的节点测试功能）。
	// 仅记录指针，不增加任何拷贝开销；生产链路不使用它。
	lastReq *model.ChatRequest
	// onModelSubmit 模型请求「组装完成、尚未提交下游」时的回调（由画布 model 节点注册）。
	// 目的：把下游请求即时落库，使调试面板在模型生成期间即可查到本次提交，而非等返回后才可见。
	onModelSubmit func(*model.ChatRequest)
	// 逐节点覆盖层：节点执行器在每个 model/tools/judge/validate 节点执行 ModelStep 前注入，
	// 使「节点改了配置后真正影响运行」。节点字段为空时回落到基线（worker 默认），而非上一节点覆盖。
	effSystemPrompt string
	effConfig       jsonx.Object
	baseModel       cfg.ModelConfig
	baseMode        string
	// ctxCfg 生效的上下文预算配置（全局默认叠加 workers.config 覆盖）。
	// 长任务运行期压缩需复用同一套预算，避免与会话启动时的首次压缩口径不一致。
	ctxCfg cfg.ConfigService
	// cs 运行期压缩的可复用状态与配置（loop 会话与 Agent.Run 主循环共用，见 context_compact.go）。
	cs *compactState
	// summarizer 语义压缩钩子（可选）；nil 时退化为纯结构压缩。
	summarizer buildmessage.Summarizer
	// curNodeID / curNodeType / curNodeStep：当前正在执行的画布节点（model 节点流式期间由 ModelExecutor 设置），
	// 供把 delta / reasoning 帧打上节点标签，前端据此把模型输出归位到对应轨迹节点。
	// curNodeStep 为该节点本次执行的轮次（引擎 execCount），多轮反射循环里 step 不同，
	// 前端据此按「节点ID + 执行轮数」唯一定位本次产出。
	curNodeID   string
	curNodeType string
	curNodeStep int
}

// SetCurNode 标记当前正在执行的画布节点（供流式打标签）。
// step 为该节点本次执行的轮次（引擎 execCount），多轮反射循环里各不相同。
func (s *loopSessionState) SetCurNode(nodeID, nodeType string, step int) {
	s.curNodeID = nodeID
	s.curNodeType = nodeType
	s.curNodeStep = step
}

// ClearCurNode 清除当前节点标记（模型调用结束后复位）。
func (s *loopSessionState) ClearCurNode() {
	s.curNodeID = ""
	s.curNodeType = ""
	s.curNodeStep = 0
}

// nodeTaggingListener 把流式 delta / reasoning 帧打上当前节点标签（含执行轮次 step）后转发给下游 AgentListener。
// step 来自 nodeTaggingListener.step，由 callModelWithRetry 在包裹时从 s.curNodeStep 注入。
type nodeTaggingListener struct {
	out      agentsvc.AgentListener
	nodeID   string
	nodeType string
	step     int
}

func (l *nodeTaggingListener) OnContent(delta string) {
	if delta != "" {
		l.out.OnEvent(agentsvc.Of(agentsvc.DELTA, "text", delta, "nodeType", l.nodeType, "nodeId", l.nodeID, "step", l.step))
	}
}

func (l *nodeTaggingListener) OnReasoning(delta string) {
	if delta != "" {
		l.out.OnEvent(agentsvc.Of(agentsvc.REASONING, "text", delta, "nodeType", l.nodeType, "nodeId", l.nodeID, "step", l.step))
	}
}

func (l *nodeTaggingListener) OnToolCallDelta(index int, snapshot model.ToolCall) {
	l.out.OnEvent(agentsvc.Of(agentsvc.TOOL_DELTA,
		"index", index, "id", snapshot.ID, "name", snapshot.Name, "arguments", snapshot.Arguments))
}

func (l *nodeTaggingListener) Cancelled() bool { return l.out.Cancelled() }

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
		if dn := toolDisabledNames(req, a.tools); len(dn) > 0 {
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
	// 语义压缩钩子：用模型自身对中段做摘要（P0）。构造失败返回 nil，压缩器退化为纯结构压缩。
	summarizer := newLLMSummarizer(a, req)
	history := a.memory.LoadContext(sessionID)
	// 防御性兜底（与 prepareContext 同口径）：极端情况下历史里可能没有任何用户消息，
	// 此时直接把本轮输入作为 user 消息补入，避免聊天模板因缺少 user 角色而 400。
	if !hasUserMessage(history) && strings.TrimSpace(req.UserText) != "" {
		history = append(history, model.UserMessage(req.UserText))
	}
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
		CharBudget:            effCfg.ContextCharBudget(),
		TokenBudget:           effCfg.ContextTokenBudget(),
		HeadProtect:           effCfg.ContextHeadProtect(),
		TailRatio:             effCfg.ContextTailRatio(),
		ToolResultMax:         effCfg.ContextToolResultMaxChars(),
		CompactMode:           effCfg.ContextCompactMode(),
		SummarizerInputBudget: effCfg.ContextCompactSummarizerBudget(),
		SummaryMinKeepRate:    effCfg.ContextSummaryMinKeepRate(),
		Summarizer:            summarizer,
	})
	if berr != nil {
		return nil, common.ErrBadRequest("上下文构建失败：" + berr.Error())
	}
	// 写入会话级压缩快照，供 /context-usage 面板回填真实的「自动压缩 N 次 / 本次折叠丢弃」信息。
	compression.Record(sessionID, rpt, effCfg.ContextCharBudget())

	return &loopSessionState{
		agent:           a,
		req:             req,
		out:             o,
		sessionID:       sessionID,
		client:          client,
		ctx:             ctx,
		toolSpecs:       toolSpecs,
		result:          &agentsvc.ChatResult{SessionID: sessionID, ExitCondition: agentsvc.EXIT_STOP, Success: true, TraceID: common.IDTrace()},
		messages:        messages,
		content:         &strings.Builder{},
		reasoning:       &strings.Builder{},
		fingerprints:    map[string]int{},
		stagnation:      guard.NewStagnationDetector(effCfg.StagnationThreshold(), effCfg.StagnationFeedbackAt(), effCfg.StagnationFeedback()),
		doom:            guard.NewDoomLoopDetector(effCfg.DoomLoopThreshold(), effCfg.DoomLoopAction()),
		textLoop:        guard.NewTextLoopDetector(effCfg.StagnationThreshold(), effCfg.StagnationFeedbackAt(), effCfg.StagnationFeedback()),
		pausedTools:     map[string]bool{},
		maxRounds:       maxIntLocal(1, effCfg.MaxLoopRounds()),
		retryMax:        retryMax,
		preLoopCount:    len(messages),
		baseModel:       req.Model,
		baseMode:        req.Mode,
		effSystemPrompt: req.Worker.SystemPrompt,
		ctxCfg:          effCfg,
		cs:              newCompactState(effCfg),
		summarizer:      summarizer,
	}, nil
}

// resolveCompactEvery 解析「长任务上下文压缩间隔」的 worker 生效值（轮）。
// 0 或负 = 关闭定期压缩，仅按预算触发。config 为 nil 时返回 0（关闭）。
func resolveCompactEvery(c cfg.ConfigService) int {
	if c == nil {
		return 0
	}
	if n := c.ContextCompactEvery(); n > 0 {
		return n
	}
	return 0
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
	deniedN := 0
	if s.req.ToolPolicy != nil {
		policy = s.req.ToolPolicy
	} else {
		policy = tsvc.PolicyFull
		if s.req.ReadOnlyTools() {
			policy = tsvc.PolicyReadOnly
		}
		if dn := s.disabledToolNames(); len(dn) > 0 {
			deniedN = len(dn)
			policy = tsvc.PolicyFilter(policy, dn)
		}
	}
	s.toolSpecs = s.agent.tools.SpecsWithPolicy(policy)
	if deniedN > 0 {
		wid := ""
		if s.req.Worker != nil {
			wid = s.req.Worker.ID
		}
		log.Infof("[tool-specs][loop] worker=%s mode=%s 按能力选中项收窄：拒绝 %d 个，注册 %d 个",
			wid, s.req.Mode, deniedN, s.toolSpecs.Size())
	} else {
		wid := ""
		if s.req.Worker != nil {
			wid = s.req.Worker.ID
		}
		log.Infof("[tool-specs][loop] worker=%s mode=%s 未收窄（全量注册 %d 个）：worker 未配置 tools/skills/mcp 选中项",
			wid, s.req.Mode, s.toolSpecs.Size())
	}
}

// refreshWorker 运行中重新拉取最新 worker 配置并刷新工具规格（worker 保存后立即生效）。
// 依赖 Agent 注入的 workerReloader（读穿缓存 + 保存失效）；未注入（如单测）时为 no-op。
// 除工具规格外，同步刷新工具上下文的工作目录（file:// 解析等路径行为随配置变更而更新），
// 使 worker 保存后与该 worker 相关的全部运行期配置立即生效，而非仅单个字段。
func (s *loopSessionState) refreshWorker() {
	if s.agent.workerReloader == nil || s.req == nil || s.req.Worker == nil {
		return
	}
	if w := s.agent.workerReloader(s.req.Worker.ID); w != nil {
		s.req.Worker = w
		if w.Mode != "" {
			s.req.Mode = w.Mode
		}
	}
	if s.ctx != nil {
		s.ctx.SetWorkingDir(s.agent.workingDirOf(s.req.Worker))
	}
	s.recomputeToolSpecs()
}

// disabledToolNames 当前生效的工具禁用清单。
//
// 合并规则变更为「worker 能力为基准 + 节点显式声明才叠加」：节点 config 只包含运行参数
// （上下文预算等）时不再覆盖 worker 的 tools/skills/mcp，否则 worker 能力面板勾选的
// selected 会整体丢失、工具被全量注册（详见 mergeCapabilityConfig 注释）。
// 运行期不读取全局 ai.worker.defaults，只按 worker/节点保存的选中项构建注册数据。
func (s *loopSessionState) disabledToolNames() []string {
	var workerCfg jsonx.Object
	if s.req != nil && s.req.Worker != nil {
		workerCfg = s.req.Worker.ConfigJSON()
	}
	override := mergeCapabilityConfig(workerCfg, s.effConfig)
	var tools tsvc.ToolRegistry
	if s.agent != nil {
		tools = s.agent.tools
	}
	cfg := effectiveWorkerCapabilityConfig(override, tools)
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
	// 运行中保存的 worker 配置（如工具禁用列表）立即生效：每轮重新拉取最新配置并重算工具规格。
	s.refreshWorker()
	s.out.OnEvent(agentsvc.Of(agentsvc.ROUND, "round", s.round, "max", s.maxRounds))
	s.agent.dbg.Event(s.sessionID, "round_start", "loop_index", s.round, "max", s.maxRounds)

	// P0-2：先把「旧的大块工具结果」渐进瘦身为占位符（不删消息、不动 DB）。
	// 必须在压缩之前——多数情况下 prune 就能把上下文压回阈值内，从而**避免一次整段摘要**
	//（整段摘要是本项目最高失忆风险的动作）。详见 maybePruneToolOutputs 注释。
	s.maybePruneToolOutputs()

	// 长任务上下文护栏：进入模型调用前，按需对循环内累积的消息重跑一次压缩。
	// 见 maybeCompactContext 注释（历史上 loop 路径只在会话启动时压缩一次）。
	s.maybeCompactContext()

	// 最后防线：任何原因导致上下文失去 user 角色（压缩退化、历史异常等）都要补回，
	// 否则 OpenAI 兼容端报 "No user query found in messages." 直接判死整轮 loop。
	if !hasUserMessage(s.messages) && s.req != nil && strings.TrimSpace(s.req.UserText) != "" {
		s.messages = append(s.messages, model.UserMessage(s.req.UserText))
	}

	cr, berr := s.agent.buildChatRequest(s.req, s.effSystemPrompt, s.messages, s.toolSpecs)
	if berr != nil {
		return nil, berr
	}
	s.lastReq = cr
	// 「提交前」回调：请求已组装、尚未发出下游调用。画布 model 节点借此把 request_json 即时落库，
	// 使调试面板在模型生成期间即可查到本次提交（而非等返回后）。回调不得阻塞/改请求，仅做落库。
	if s.onModelSubmit != nil {
		s.onModelSubmit(cr)
	}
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

// maybePruneToolOutputs 每轮模型调用前，把「最近 N 轮之外」的大块旧工具结果替换为占位符（P0-2）。
//
// 与压缩的分工：压缩是「整段摘要」这种高失忆动作，prune 是「只抹掉已经不太可能被用到的原文」。
// 二者共用同一个安全边界（上一轮工具结果已回喂、本轮模型调用尚未发出），但 prune 先跑：
// 它常常能把上下文压回阈值内，于是压缩不被触发——这才是「不进上下文」路线的真正收益点。
//
// 副作用边界（与压缩一致）：只改内存里的 s.messages，**不落库**。
// 于是会话重建（刷新页面）后原文会从 DB 读回、prune 收益不持久——这是**有意的 fail-safe**：
// 比「把清理结果写死进历史、之后再也拿不回原文」安全得多（何况副仓已存了未截断原文）。
func (s *loopSessionState) maybePruneToolOutputs() {
	if s == nil || s.agent == nil || len(s.messages) == 0 {
		return
	}
	c := s.ctxCfg
	if c == nil {
		c = s.agent.config
	}
	if c == nil {
		return
	}
	opt := buildmessage.PruneOption{
		ProtectRecentTurns: c.ContextPruneProtectTurns(),
		MinChars:           c.ContextPruneMinChars(),
		MinGainTokens:      c.ContextPruneMinGainTokens(),
		// 失败信号保护**不设为可配**：清掉「已失败」这条信息会让模型重蹈覆辙，
		// 收益（省几千 token）远小于风险（反复重试同一条命令）。
		ProtectErrors: true,
	}
	out, rep := buildmessage.PruneToolOutputs(s.messages, opt)
	if !rep.Done {
		return
	}
	s.messages = out
	s.agent.dbg.Event(s.sessionID, "tool_prune",
		"round", s.round, "pruned", rep.Pruned, "gainTokens", rep.GainTokens, "keptErrors", rep.KeptErrors)
}

// maybeCompactContext 长任务上下文护栏：每轮模型调用前，按需对循环内累积的消息重跑一次压缩。
//
// 背景（2026-09-09 事故复盘）：loop 路径此前只在会话启动时 BuildContext 一次，之后每轮
// 仅 append 消息 + BuildRequest（BuildRequest 按设计「无压缩」）。一次 62 步的长任务跑下来
// 上下文涨到单请求约 97k tokens，最终上游网关报错、整轮失败；短任务无感，长任务必踩。
// 本方法把「压缩」从「每会话一次」提升为「每会话一次 + 运行期按需多次」。
//
// 判据、护栏与安全边界全部在 compactPass 里（画布压缩节点走同一份实现，不存在两套口径）。
func (s *loopSessionState) maybeCompactContext() {
	// 委托给 DefaultAgent 级共享实现，与 Agent.Run 主循环共用同一套触发/冷却/最小节省护栏（消除 F2 路径不一致）。
	s.agent.maybeCompactContext(s.cs, s.round, &s.messages, s.effSystemPrompt, s.req, s.out, s.sessionID, &s.preLoopCount, s.summarizer)
}

// CompactContext 供画布「上下文压缩」节点调用的导出入口：在当前节点位置压缩（或只检测）一次 s.messages。
//
// overrides 用与 worker 面板**同名**的键（contextTokenBudget / contextCompactTriggerPercent /
// contextCompactEvery / contextCompactMinNewTokens / contextCompactMinCompactableTokens /
// contextCompactMaxReductionRatio），叠加到当次生效的上下文配置之上，且**只作用于本次调用**：
// 不回写 s.ctxCfg，所以节点跑完后 ModelStep 的自动压缩仍回到全局/worker 口径——画布上某个节点的
// 旋钮不该有跨节点的副作用。
//
// 但状态计数（compactCount / lastCompactRound / lastCompactTokens / 冷却）确实写进共享的 s.cs：
// 节点压掉的那一次是真压缩，后续自动压缩必须知道「刚压过、现在多小」，否则会立刻再压一遍。
//
// mode 取 agentsvc.CompactModeAuto / Force / Detect；返回报告恒非 nil，未动手时看 Blocked 说明卡在哪道门。
func (s *loopSessionState) CompactContext(mode string, overrides jsonx.Object) *agentsvc.CompactReport {
	eff := s.ctxCfg
	if eff == nil {
		eff = s.agent.config
	}
	if !overrides.IsEmpty() && eff != nil {
		eff = cfg.NewMergedConfig(eff, overrides)
	}
	rep := s.agent.compactPass(compactArgs{
		cs:           s.cs,
		round:        s.round,
		messages:     &s.messages,
		systemPrompt: s.effSystemPrompt,
		req:          s.req,
		out:          s.out,
		sessionID:    s.sessionID,
		preLoopCount: &s.preLoopCount,
		summarizer:   s.summarizer,
		cfg:          eff,
		mode:         mode,
	})
	return &rep
}

// contextBuildRequest 组装一次「运行期压缩」所需的 buildmessage 请求（委托共享实现，见 context_compact.go）。
func (s *loopSessionState) contextBuildRequest() buildmessage.Request {
	return s.agent.contextBuildRequest(s.ctxCfg, s.effSystemPrompt, s.messages, s.req, s.summarizer)
}

// callModelWithRetry 对模型调用做有限次重试，仅针对「瞬时可重试」错误。
// 用户取消、鉴权 4xx 等确定性错误直接返回，不重试。
// 重试次数取 worker 生效配置（retryMax，会话创建时由全局默认叠加 workers.config["modelRetryCount"] 解析）。
// 配置 schema（ai.agent.modelRetryCount）已约束取值 0–10，引擎不额外封顶。
func (s *loopSessionState) callModelWithRetry(cr *model.ChatRequest) (*model.ChatResponse, error) {
	maxRetry := s.retryMax
	if maxRetry < 0 {
		// 兜底（正常不会触发）：按 worker 生效配置（全局默认叠加 workers.config 覆盖）取重试次数。
		maxRetry = resolveRetryMax(s.agent.config, s.req.Worker)
	}
	if maxRetry > 10 {
		// 防御性兜底（正常被 schema 拦截）：与配置上限保持一致。
		maxRetry = 10
	}
	// 保留最后一次提交参数，供前端调试弹窗复现使用。
	s.debugModelSubmit = cr.ToJSON()
	s.debugLastError = ""
	s.debugRetryCount = 0
	var lastErr error
	for attempt := 0; attempt <= maxRetry; attempt++ {
		if s.out.Cancelled() {
			return nil, common.ErrBadRequest("用户已取消")
		}
		if attempt > 0 {
			// 重试退避：等待「可配置间隔」（ai.agent.modelRetryBackoffMs / worker modelRetryBackoffMs），
			// 取代原先写死的「每 200ms 探一次取消、连等 10 次 = 固定 2s」。
			// 等待期间按小步长轮询取消信号，用户点「停止」可立即中断。0 表示即时重试（无退避）。
			backoffMs := resolveRetryBackoffMs(s.agent.config, s.req.Worker)
			step := 200 * time.Millisecond
			for slept := 0; slept < backoffMs; {
				if s.out.Cancelled() {
					return nil, common.ErrBadRequest("用户已取消")
				}
				rem := backoffMs - slept
				if rem < 200 {
					step = time.Duration(rem) * time.Millisecond
				}
				time.Sleep(step)
				slept += int(step.Milliseconds())
			}
		}
		var (
			resp *model.ChatResponse
			err  error
		)
		if s.req.Stream {
			// 若当前处于某画布节点（model 节点流式期间由 ModelExecutor 设置），
			// 把 delta / reasoning 帧打上节点标签，供前端把模型输出归位到对应轨迹节点。
			var streamListener spi.StreamListener = adapt(s.out)
			if s.curNodeType != "" {
				streamListener = &nodeTaggingListener{out: s.out, nodeID: s.curNodeID, nodeType: s.curNodeType, step: s.curNodeStep}
			}
			ft := newFirstTokenTimer(streamListener)
			resp, err = s.client.ChatStream(cr, ft)
		} else {
			resp, err = s.agent.callSync(s.client, cr, s.out)
		}
		if err == nil {
			// 某些高度量化模型在中断时会返回一长串无意义标点/符号（如 ||||||||||/!!!!!!!），
			// 对上游等价于一次瞬时失败：直接重试，避免把乱码落库/渲染到前端。
			if isModelOutputGarbage(resp) {
				preview := resp.Reasoning
				if preview == "" {
					preview = resp.Content
				}
				if len(preview) > 80 {
					preview = preview[:80]
				}
				err = fmt.Errorf("模型返回异常乱码（%s），触发重试", preview)
			} else {
				return resp, nil
			}
		}
		lastErr = err
		s.debugLastError = err.Error()
		s.debugRetryCount = attempt
		if !isRetryableModelError(err) {
			return nil, err
		}
		if attempt >= maxRetry {
			break
		}
		tip := "⚠️ 第 " + strconv.Itoa(attempt+1) + " 次模型调用失败（" + err.Error() + "），正在重试（" + strconv.Itoa(attempt+1) + "/" + strconv.Itoa(maxRetry) + "）…"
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

// resolveRetryBackoffMs 解析「模型调用失败重试退避间隔」的 worker 生效值：
// 全局默认（ai.agent.modelRetryBackoffMs）叠加 workers.config["modelRetryBackoffMs"] 覆盖；
// worker 为 nil 时回落全局。0 表示即时重试（无退避）；负值回退全局默认。
func resolveRetryBackoffMs(base cfg.ConfigService, w *daosvc.Worker) int {
	if base == nil {
		return 0
	}
	if w != nil {
		return cfg.NewMergedConfig(base, w.ConfigJSON()).ModelRetryBackoffMs()
	}
	return base.ModelRetryBackoffMs()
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
		// 后端推理服务（如 llama.cpp/vLLM）在请求中途卸载/切换模型：属于可重试瞬时错误。
		"being unloaded", "model is being unloaded", "is being unloaded",
		// 模型返回无意义乱码（如量化/MTP 中断残骸），视同可重试瞬时错误。
		"模型返回异常乱码",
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
	// 禁用黑名单：节点覆盖优先（effConfig），否则取 worker.config（disabledToolNames 已处理）。
	// 作为模型层过滤之外的兜底，worker 保存后立即生效——下一轮即使模型仍产出被禁工具调用也绝不执行。
	o := s.agent.handleToolCalls(s.req, s.result, s.out, s.ctx, &s.messages, calls,
		s.fingerprints, s.stagnation, s.pausedTools, s.round, disabledToolSet(s.disabledToolNames()), s.doom)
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

// ToolNames 返回当前生效的工具名称列表（按工具规格中的 function.name 提取），
// 供开始节点在调试面板展示「配置加载 → 工具列表」。非阻塞、无副作用。
func (s *loopSessionState) ToolNames() []string {
	names := make([]string, 0, s.toolSpecs.Size())
	for i := 0; i < s.toolSpecs.Size(); i++ {
		it := s.toolSpecs.Obj(i)
		if it == nil {
			continue
		}
		name := jsonx.ToObject(it.Get("function")).Str("name")
		if name == "" {
			name = it.Str("name")
		}
		if name != "" {
			names = append(names, name)
		}
	}
	return names
}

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

// modelSubmitHook 注册「模型请求组装完成、尚未提交下游」时的回调。
//
// 用途：画布 model 节点在提交前把该请求即时落库（agentloop_node_runs.request_json），
// 使调试面板在模型生成期间（乃至任务被中途停止时）就能查到「本次提交了什么」，
// 而不是等模型返回后节点结束时才可见。
//
// 故意不进 agentsvc.LoopSession 接口——测试桩无需实现，只有生产 loopSessionState 实现它。
type modelSubmitHook interface {
	SetOnModelSubmit(func(*model.ChatRequest))
}

// SetOnModelSubmit 注册/清除（传 nil）提交前回调。引擎在单节点内同步注册，无需并发保护。
func (s *loopSessionState) SetOnModelSubmit(fn func(*model.ChatRequest)) { s.onModelSubmit = fn }
