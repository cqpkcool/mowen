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
	"github.com/mowen/mowen-go/src/internal/compaction"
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
	doom        *guard.DoomLoopDetector
	textLoop    *guard.TextLoopDetector
	pausedTools map[string]bool
	round       int
	maxRounds   int
	// retryMax 模型调用失败重试次数：worker 生效配置（全局默认叠加 workers.config 覆盖），
	// 会话创建时解析一次。0 也合法（不重试）；负值回退全局默认。
	// 配置 schema 已约束 0–10，引擎不再额外封顶（此前硬上限 3 会导致 UI 配 5 实际只重试 3 次）。
	retryMax      int
	lastTruncated bool
	// announcedEmptyRounds 连着几轮「模型自报在调工具、却没交出可执行的调用」。
	// 真收到一枚可执行调用就归零；上限见 ModelStep 里那一支的文案。
	announcedEmptyRounds int
	// debug 模型调用异常时的调试信息（供前端弹窗展示与复现）。
	debugModelSubmit jsonx.Object
	debugLastError   string
	debugRetryCount  int
	preLoopCount     int
	// lastReq 最近一次 ModelStep 组装出的模型请求（供可观测/测试探针读取，如 agent loop 的节点测试功能）。
	// 仅记录指针，不增加任何拷贝开销；生产链路不使用它。
	lastReq *model.ChatRequest
	// lastToolObs 最近一次 ToolStep 追加进会话历史的 role=tool 观察（供画布 [执行工具] 节点写回数据通道）。
	// 与 lastReq 同为探针字段：只留引用，不参与生产链路。
	lastToolObs []model.ChatMessage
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
	// 画布模型节点本轮的压缩口径：模式、合并后的生效配置、审计归属。
	//
	// 由该节点的执行器在 ModelStep 之前调 SetNodeCompaction 写入：节点交口径，会话决定何时动手
	//（动手点必须在「本轮用户文本已 append、请求尚未组装」这条安全边界上，只有会话看得到那一步）。
	// 每进一个新 model 节点都会重写，
	// 所以「上一个节点的旋钮」不会串到下一个节点——与 effSystemPrompt 同一套语义。
	// 零值 = 这一路没有画布归属（评估会话的一次性 ModelStep），此时三条腿回落 ctxCfg + auto。
	ncMode  string
	ncCfg   cfg.ConfigService
	ncScope compaction.Scope
	// lastNC 本轮 maybeCompactContext 的那份报告，等节点取走计数（取走即清零，同一笔钱不报两遍）。
	lastNC *compaction.Report
	// cs 运行期压缩的可复用状态与配置（loop 会话与 Agent.Run 主循环共用，见 context_compact.go）。
	cs *compaction.State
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
	// 上传附件（PDF 等）落在 <数据根>/work/uploads，工具（如 pdf_to_markdown）靠它在员工工作目录
	// 之外解析附件；同一枚 work 目录也是文件工具沙箱的第二圈（见 ToolContext.SetWorkRoot）。
	if a.config != nil {
		ctx.SetUploadsDir(a.config.UploadsDir())
		ctx.SetWorkRoot(a.config.WorkDir())
	}

	// 消息上下文：从会话历史构建（不含系统提示，由 buildmessage 在 BuildRequest 时注入）。
	// 上下文预算取 worker 生效值（全局默认叠加 workers.config 覆盖），与 Agent.Run 主循环路径对齐。
	effCfg := resolveContextConfig(a.config, req.Worker)
	// 语义压缩钩子：用模型自身对中段做摘要（P0）。构造失败返回 nil，压缩器退化为纯结构压缩。
	summarizer := newLLMSummarizer(a, req)
	history := a.memory.LoadContext(sessionID)
	// 兜底（与 ModelStep 那道防线**不同尺**，见 historyCarriesUserTurn 注释）：本轮这句必须在这里。
	// 契约是「先落库再调模型」，所以正常情况下它已经在 history 末尾；一旦那条写失败（只回一行 Warn，
	// 且记忆层返回的是自己生成的行 id，调用方看不出写失败），存在性判据会被**上一轮那句**满足，
	// 于是这一轮的提问整句缺席、模型答的是上一轮 —— 这里按正文核，把它补回上下文。
	if !historyCarriesUserTurn(history, req.UserText) {
		history = append(history, model.UserMessage(req.UserText))
		// 附件必须跟着正文一起补：这条分支走的是「这句没落库」那条路，而落库那份
		// （messages 表的 attachments 列）是附件唯一的落脚点。只补正文＝把附件丢了，
		// 症状是同一句话在聊天主链路里模型读得到 PDF 正文、手动运行画布时读不到。
		history[len(history)-1].Attachments = req.Attachments
	}
	messages, _, berr := a.contextBuilder().BuildContext(compaction.ContextRequest(
		effCfg, modelSpecOf(req.Model, req.Stream), req.Worker.SystemPrompt, history, summarizer))
	if berr != nil {
		return nil, common.ErrBadRequest("上下文构建失败：" + berr.Error())
	}
	// 这里过去有一行 compression.Record(...)：把会话构建期的压缩条数写进一份与表并存的进程内 map，
	// 面板再读那份 map。快照包退场后读数只有一个出处 —— 每次提交前量一次、落一行的
	// messages_compactions（见 submitPass）。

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
		cs:              compaction.NewState(effCfg),
		summarizer:      summarizer,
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
		// 独立会话（constraint / judge / intent…）的 UserText 是空的，会话历史里也没有本轮那句，
		// 于是**没有任何一条消息带着附件**：素材只挂在主会话那条用户消息上。
		// 症状是修复格与验收格全程看不见 PDF——修复时只能凭记忆重写，
		// 「中间那份完整简历」就是这么在最后一轮被覆盖成残缺版的。
		// 这里补一次（只补一次）：本会话还没有带附件的用户消息时，挂在本条上。
		if !s.hasAttachedUserMessage() && s.req != nil && len(s.req.Attachments) > 0 {
			s.messages[len(s.messages)-1].Attachments = s.req.Attachments
		}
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
	//（整段摘要是本项目最高失忆风险的动作）。详见 pruneToolOutputs 注释。
	if s.compactActs() {
		s.pruneToolOutputs(s.nodeCfg())
	}

	// 长任务上下文护栏：进入模型调用前，按需对循环内累积的消息重跑一次压缩。
	// 见 maybeCompactContext 注释（历史上 loop 路径只在会话启动时压缩一次）。
	//
	// 位置刻意留在「本轮用户文本已 append、请求尚未组装」这条安全边界上：压的水位必须算上这一轮
	// 要说的话，而画布节点只能把**口径**（模式 / 参数 / 归属）交进来，不能替会话决定何时动手。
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
	// 提交前压缩（方案 §2.1）：判据、快照与（必要时的）压缩动作都吃这份**真的会被发出去**的请求。
	// 必须排在落 request_json 与发出下游调用之前——面板与画布上记的那份，和模型实际收到的那份
	// 不能是两份数据，否则「水位 59.9% 却判据以为没超」这类矛盾又回来，只是换了个数。
	//
	// 与上面 maybeCompactContext 的分工（P1 期间两条并存）：那条压的是**会话内存里的历史**，
	// 它的收益是 s.messages 本身不再膨胀，于是下一轮不必从满水位重新压一遍（每轮白烧一次摘要调用）；
	// 这条补的是它看不见的三段（系统提示 / 召回块 / 全量工具声明），保证发出去的每一份都在预算内。
	// 两条同轮的代价是多一次判定：只有第一条没压够时第二条才会动手。
	subRep := s.submitPass(cr)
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
	// 两条压缩路径的读数在这一轮是两件不同的事（history 改内存里的 s.messages，submit 改发出去那份），
	// 所以各存一份而不是合成一个数——合成就等于回答「这轮省了多少」时把两次搬运算成一次。
	s.agent.recordRoundTrace(s.req, s.result, s.round, s.preLoopCount, s.messages, cr, resp, nil, "", s.out,
		roundCompactionReading(s.lastNC, &subRep))
	if dropped > 0 {
		tip := "上一次工具调用的参数因长度限制被截断（已丢弃 " + itoa(dropped) + " 个残缺调用），请用更小的参数重新调用，或直接回答。"
		s.agent.notice(s.sessionID, s.out, tip)
	}
	// 自报了 tool_calls 却没交出可执行的调用：上一段那条 tip 盖不到这一形（那是「调用发出来了、
	// 参数被截断」，这里是「一枚调用都没有」），而它俩的修法不同，所以各发各的。
	//
	// dropped == 0 这一半是「各发各的」的前提，不是可有可无的守卫：全部调用都残缺时被上一段摘空，
	// 这一形的判据此刻同样成立（结束原因说了 tool_calls、可执行调用为空），不加这道闸就会
	// 一轮里发两句「请重新调用」——两条口径还不一样，模型收到的是自相矛盾的指示。
	//
	// 这一支必须排在 assistant 消息落进 s.messages **之后**：提醒说的是「你上一轮声明要调工具」，
	// 那句话只有在那一轮真的排在前面时才成立。补到最前面就等于把话塞到模型自己那段输出之前——
	// 它读到的是「先被质问、后才有自己的发言」，整段对话的次序从此对不上。
	if dropped == 0 && resp.AnnouncedToolCalls() {
		s.announcedEmptyRounds++
		if s.announcedEmptyRounds <= maxAnnouncedEmptyRounds {
			nudge := model.UserMessage(announcedEmptyNudge(s.ToolNames()))
			// 名录取会话**声明给模型**的那一份（s.toolSpecs），不取本轮返回的名字：
			// 这一支的前提就是本轮没返回任何调用，那份名字恒空，写它等于永远不带名录。
			s.messages = append(s.messages, nudge)
			s.agent.notice(s.sessionID, s.out, nudge.Content)
		}
	} else {
		s.announcedEmptyRounds = 0
	}
	return resp, nil
}

// maxAnnouncedEmptyRounds 「自报调工具却没交出调用」最多连补几次。
//
// 取 2 与停滞护栏那枚 pauseLimit=3 同一档理由：补一次是提醒，补到底就是模型确实给不出
// 结构化调用（后端不支持原生 function calling 时最常见），再多只会白烧调用与轮次。
const maxAnnouncedEmptyRounds = 2

// announcedEmptyNudge 那一句提醒的正文（唯一出处：注入会话与展示给用户的是同一串）。
//
// 入参是**这一轮可以调用**的工具名（会话的声明清单），不是本轮返回的名字。
func announcedEmptyNudge(available []string) string {
	list := ""
	if len(available) > 0 {
		list = "（本轮可调用：" + strings.Join(available, "、") + "）"
	}
	return "你上一轮声明要调用工具，但没有交出任何一次可执行的工具调用" + list +
		"。请真的发出一次 function call，或者直接用正文回答；" +
		"不要把调用写成正文里的伪标签——那一条我们不会执行。"
}

// pruneToolOutputs 把「最近 N 轮之外」的大块旧工具结果替换为占位符（P0-2）。
//
// 与压缩的分工：压缩是「整段摘要」这种高失忆动作，prune 是「只抹掉已经不太可能被用到的原文」。
// 二者共用同一个安全边界（上一轮工具结果已回喂、本轮模型调用尚未发出），但 prune 先跑：
// 它常常能把上下文压回阈值内，于是压缩不被触发——这才是「不进上下文」路线的真正收益点。
//
// 配置取**当次生效的那一份**（入参）而不是 s.ctxCfg：画布节点覆盖了阈值时，两条腿必须按同一个
// 水位决定动不动手，否则「修剪把水位压回去了」与「压缩以为还没到」会各说一遍话。
//
// 副作用边界（与压缩一致）：只改内存里的 s.messages，**不落库**。
// 于是会话重建（刷新页面）后原文会从 DB 读回、prune 收益不持久——这是**有意的 fail-safe**：
// 比「把清理结果写死进历史、之后再也拿不回原文」安全得多（何况副仓已存了未截断原文）。
func (s *loopSessionState) pruneToolOutputs(c cfg.ConfigService) {
	if s == nil || s.agent == nil || len(s.messages) == 0 {
		return
	}
	if c == nil {
		return
	}
	opt := compaction.PruneOption{
		ProtectRecentTurns: c.ContextPruneProtectTurns(),
		MinChars:           c.ContextPruneMinChars(),
		MinGainTokens:      c.ContextPruneMinGainTokens(),
		// 失败信号保护**不设为可配**：清掉「已失败」这条信息会让模型重蹈覆辙，
		// 收益（省几千 token）远小于风险（反复重试同一条命令）。
		ProtectErrors: true,
	}
	out, rep := compaction.PruneToolOutputs(s.messages, opt)
	if !rep.Done {
		return
	}
	s.messages = out
	s.agent.dbg.Event(s.sessionID, "tool_prune",
		"round", s.round, "pruned", rep.Pruned, "gainTokens", rep.GainTokens, "keptErrors", rep.KeptErrors)
}

// compactActs 本轮这条模型调用是否真会动手整形上下文。
//
// detect / off 都是「零副作用」的承诺（前者只读水位、后者压根不接），修剪同样要跳过——
// 修剪虽然不删消息，但它改写内容，一个自称只读的入口悄悄改了历史就是说谎。
// 空模式 = 没有画布归属（评估会话的一次性 ModelStep），按默认的 auto 处理。
func (s *loopSessionState) compactActs() bool {
	switch s.ncMode {
	case "", compaction.ModeAuto, compaction.ModeForce:
		return true
	}
	return false
}

// SetNodeCompaction 接收画布 model 节点交来的压缩口径（模式 / 参数覆盖 / 审计归属）。
//
// 覆盖键刻意与 worker 面板**同名**（contextMaxTokens / contextTokenBudget / contextCharBudget /
// contextCompactTriggerPercent / contextHeadProtect / contextTailRatio / contextToolResultMaxChars），
// 用户不需要学第二套词汇，也让「填了是不是真生效」可直接对答案。
//
// 只记口径、不当场动手：真正压是在紧随其后的 ModelStep 里（见 maybeCompactContext）。
// 刻意不回写 s.ctxCfg——覆盖只对本节点这几次调用有效，下一个节点各自 set，节点之间互不影响。
//
// 合并只做一次、存在 s.ncCfg：判据（压历史）、修剪、提交前压缩三条腿读同一个对象，
// 「新增一条腿忘了接节点参数」就失去了藏身之处。
func (s *loopSessionState) SetNodeCompaction(in compaction.NodeConfig) {
	eff := s.ctxCfg
	if eff == nil {
		eff = s.agent.config
	}
	if !in.Overrides.IsEmpty() && eff != nil {
		eff = cfg.NewMergedConfig(eff, in.Overrides)
	}
	s.ncMode, s.ncCfg, s.ncScope = in.Mode, eff, in.Scope
}

// CompactionEffective 回显本轮生效的压缩参数（给节点的输入通道与审计行用同一份数）。
//
// 为什么节点要问会话而不是自己算：节点手上的覆盖是「键→值」，阈值、预算这些数只有配置层算得出来；
// 节点自己再算一遍就是第二份判据（见 judge.go 那句「唯一实现」）。
func (s *loopSessionState) CompactionEffective() compaction.Effective {
	return compaction.ParamsFromConfig(s.nodeCfg()).Effective()
}

// nodeCfg 本轮生效的上下文配置：节点覆盖过用合并结果，否则回落 worker/全局口径。
func (s *loopSessionState) nodeCfg() cfg.ConfigService {
	if s.ncCfg != nil {
		return s.ncCfg
	}
	if s.ctxCfg != nil {
		return s.ctxCfg
	}
	if s.agent != nil {
		return s.agent.config
	}
	return nil
}

// compactModeForNode 本轮压缩按哪个模式跑：画布没交就是 auto（与合并前的自动路径逐字相同）。
func (s *loopSessionState) compactModeForNode() string {
	if s.ncMode == "" {
		return compaction.ModeAuto
	}
	return s.ncMode
}

// maybeCompactContext 长任务上下文护栏：每轮模型调用前，按需对循环内累积的消息重跑一次压缩。
//
// 背景（2026-09-09 事故复盘）：loop 路径此前只在会话启动时 BuildContext 一次，之后每轮
// 仅 append 消息 + BuildRequest（BuildRequest 按设计「无压缩」）。一次 62 步的长任务跑下来
// 上下文涨到单请求约 97k tokens，最终上游网关报错、整轮失败；短任务无感，长任务必踩。
// 本方法把「压缩」从「每会话一次」提升为「每会话一次 + 运行期按需多次」。
//
// 判据、回滚与安全边界全部在 compaction.Service.CompactPass 里（画布入口与提交前护栏走同一份实现，
// 不存在两套口径）。模式 / 参数 / 归属取自本会话最近一次 SetNodeCompaction；
// 没有画布归属时是 auto + worker 口径 + 零值 scope（审计行的 run/node 两列为空，那是常态不是缺数据）。
func (s *loopSessionState) maybeCompactContext() compaction.Report {
	rep := s.compactPass(s.compactModeForNode(), s.nodeCfg(), s.ncScope)
	s.lastNC = &rep
	return rep
}

// TakeLastCompaction 取走并清空本轮压历史的报告（画布 model 节点据此把摘要调用计入 run 级上限）。
func (s *loopSessionState) TakeLastCompaction() *compaction.Report {
	r := s.lastNC
	s.lastNC = nil
	return r
}

// AppendCompactionAudit 落画布节点「压一份文本」的审计行（target=input）。
//
// 节点包不持有 DAO，只有这里能写：见 compaction.AuditReporter。sessionId 由会话兜底补齐，
// 其余归属（worker/run/node/round/前后两份内容与水位）只有节点知道，一律原样入库。
// fail-open：DAO 未注入或落库报错都不回传错误——记不下审计绝不能让画布节点失败。
func (s *loopSessionState) AppendCompactionAudit(row *daosvc.ContextCompactionRow) {
	if s == nil || row == nil || s.agent == nil || s.agent.conversationDao == nil {
		return
	}
	if row.SessionID == "" {
		row.SessionID = s.sessionID
	}
	s.agent.conversationDao.AppendCompaction(row)
}

var (
	_ compaction.Configurer    = (*loopSessionState)(nil)
	_ compaction.AuditReporter = (*loopSessionState)(nil)
)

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

// resolveUserMemory 解析「用户记忆」的 worker 生效值：worker 非空值 → 全局默认记忆 → 空。
//
// 为什么只有一处：这一栏的继承规则在前端已经是「与全局默认一致则留空」（见
// static/split/app.js/03-roles-dir-session-render.js 的 overrideText）。若运行期再写第二份
// 回落逻辑，两处一旦口径不同，用户在界面上看到的「继承」与实际送进模型的内容就会分叉——
// 而这正是本能力要根治的「存得下来但不起作用」。
//
// c 传的是 resolveContextConfig 的产物（mergedConfig），其 WorkerDefaults() 恒回落基底，
// 所以这里读到的全局默认就是「基础信息维护」里那一份，不受 worker 覆盖影响。
func resolveUserMemory(c cfg.ConfigService, w *daosvc.Worker) string {
	if c == nil {
		return ""
	}
	if w != nil && strings.TrimSpace(w.UserMemory) != "" {
		return w.UserMemory
	}
	if wd := c.WorkerDefaults(); wd != nil {
		return wd.Str("userMemory")
	}
	return ""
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
		s.lastToolObs = nil
		return false, "", nil
	}
	// 观察游标：handleToolCalls 会往 s.messages 尾部追加若干 role=tool 消息（外加护栏反馈那条
	// role=user），先记下长度，执行完只取这段增量，不去全量扫历史。
	obsFrom := len(s.messages)
	// 禁用黑名单：节点覆盖优先（effConfig），否则取 worker.config（disabledToolNames 已处理）。
	// 作为模型层过滤之外的兜底，worker 保存后立即生效——下一轮即使模型仍产出被禁工具调用也绝不执行。
	o := s.agent.handleToolCalls(s.req, s.result, s.out, s.ctx, &s.messages, calls,
		s.fingerprints, s.stagnation, s.pausedTools, s.round, disabledToolSet(s.disabledToolNames()), s.doom)
	s.lastToolObs = toolMessagesFrom(s.messages, obsFrom)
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

// LastToolObservations 返回最近一次 ToolStep 回喂给模型的工具观察原文。
// 实现 agentsvc.ToolObservationReader：画布 [执行工具] 节点据此把真实观察写回数据通道。
func (s *loopSessionState) LastToolObservations() string {
	return renderToolObservations(s.lastToolObs)
}

// toolMessagesFrom 取出下标 from 之后追加进历史的 role=tool 消息。
// 只认 role=tool：同一段增量里可能还有护栏反馈那条 role=user 的提醒，它不是工具观察。
func toolMessagesFrom(msgs []model.ChatMessage, from int) []model.ChatMessage {
	if from < 0 || from >= len(msgs) {
		return nil
	}
	var out []model.ChatMessage
	for _, m := range msgs[from:] {
		if m.Role == model.RoleTool {
			out = append(out, m)
		}
	}
	return out
}

// renderToolObservations 按「模型看到的那一份」渲染：每条以 [工具名] 起头，多条以空行分隔。
func renderToolObservations(obs []model.ChatMessage) string {
	parts := make([]string, 0, len(obs))
	for _, m := range obs {
		body := strings.TrimSpace(m.Content)
		if m.Name != "" {
			body = "[" + m.Name + "]\n" + body
		}
		parts = append(parts, body)
	}
	return strings.Join(parts, "\n\n")
}

var _ agentsvc.ToolObservationReader = (*loopSessionState)(nil)


// SetOnModelSubmit 注册/清除（传 nil）提交前回调。引擎在单节点内同步注册，无需并发保护。
func (s *loopSessionState) SetOnModelSubmit(fn func(*model.ChatRequest)) { s.onModelSubmit = fn }
