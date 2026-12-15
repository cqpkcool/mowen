package handler

// 「提炼 agentloop」（2026-11-08 用户裁定）：提炼过程本身也让 LLM 跑一轮带工具的循环，
// 而不是「一次性 prompt 归纳 + 纯规则整理 + 固定三种补丁」。
//
// 为什么不用画布 agentloop 引擎（loopsvc.Engine / RunForWorkerAsync）：那份引擎的模型配置、
// 工具白名单都从员工行读，调用处无法覆盖；它还会写会话、消息、chat_events 与 loop_runs
// 台账。而这一轮要的是「模型连不上就自动换一份」「只开放经验工具」「不留提炼垃圾」。
// 所以这里用仓里现成的协议层零件自己组一轮同步循环：ChatRequest.Tools → resp.ToolCalls
// → ToolRegistry.Invoke → model.ToolMessage 回喂 → 再问，直到模型交出最终 steps。
// 与站点工作流生成器（workflow/site_flow_gen.go）的口径一致：不信任模型自述，
// 代码侧最后还要独立 VerifyWorkflow 把关，跑通才落库。

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

const (
	experienceLoopMarker    = "【流水线提炼器】"
	experienceLoopMaxRounds = 6
	// 试跑工具会真调流水线里的工具（可能有终端 / 文件副作用），agentloop 里硬限次数。
	experienceLoopVerifyBudget = 2
	// 初稿 JSON 在 user 提示里的边界：读侧（含 e2e 假模型）按标记取正文，不猜键顺序。
	experienceDraftBegin = "<<<初稿 JSON 开始>>>"
	experienceDraftEnd   = "<<<初稿 JSON 结束>>>"
)

type experienceLoopChat func(*clientmodel.ChatRequest) (*clientmodel.ChatResponse, error)

// experienceRefiner 一轮同步提炼循环。chat / specs / invoke 都收成字段，单测可塞 stub，
// 不必起真模型与真工具注册表。
type experienceRefiner struct {
	chat      experienceLoopChat
	specs     jsonx.Array
	invoke    func(string, jsonx.Object) (string, error)
	maxRounds int
	modelNote func() string
	// promptExtra 当前 agentloop 画布的取向段，追加在提炼器 system prompt 末尾。
	// 只影响「怎么取舍步骤」，不覆盖线性 / 动作保真这些硬约束。
	promptExtra string
}

// refineOutcome 这一轮的结果。Cause 非空表示「模型这条路没走通」，调用方退回规则初稿，
// 不阻断生成（确定性自愈仍在 verifyAndHeal 里兜底）。
type refineOutcome struct {
	Steps     []workflow.PipelineStep
	Rounds    int
	ToolCalls int
	Notes     []string
	ModelNote string
	Cause     string
}

// refineInput 一次提炼的输入：来源定位 + 规则整理器给出的初稿。
type refineInput struct {
	WorkerID  string
	SessionID string
	TaskID    string
	TaskText  string
	Draft     []workflow.PipelineStep
	// Canvas 本次提炼所依据的 agentloop 画布档案。nil 时由 refinePipelineWithLoop 现读，
	// 收成字段是为了「预览 / 生成」两端能共用同一份快照，单测也能塞一张固定画布。
	Canvas *experienceCanvasProfile
}

// experienceLoopSystemPrompt 把「该留什么、该删什么、最后交什么」一次说清。
func experienceLoopSystemPrompt() string {
	return experienceLoopMarker + `
你负责把一次成功执行的真实调用轨迹，整理成一条**能重放的线性调用流水线**。

你手上有四枚工具：
- experience_read_trajectory：读那次执行的逐轮轨迹与工具返回摘要；
- experience_build_pipeline：拿规则整理器给出的初稿步骤；
- experience_verify_pipeline：对一份步骤做**静态自检**，返回形状 / 动作格 / 命令可重放性问题（最多用 ` +
		fmt.Sprint(experienceLoopVerifyBudget) + ` 次；⚠ 它不执行任何工具，真试跑由生成环节在你交稿后统一做一次）；
- experience_fix_pipeline：把试跑病因交给修复器，拿一份补丁思路。

整理规则（这是重点，请真的思考，不要把初稿原样抄回来）：
1. 初稿是规则整理器全量展开的结果，里面常混着一次性摸索：列目录、找技能、试命令、
   读文件、写临时文件。它们与最终产出无关，且参数常带着上次那台机器的绝对路径，
   换个员工试跑必然「路径越权」。请删掉这些步骤，或把绝对路径改成相对路径。
2. 出错的过程、空轮、控制节点、连续重复的同一枚工具调用，一律不要。
3. 必须保留：第 1 格 kind=input（聊天录入，入口文本照旧）、以及最后一格真正产出结果的
   kind=model（带完整 request/response）或 kind=output。少了它们，跑通也没有产出。
4. 工具步骤的 tool 必须是真实存在的工具名、args 必须是字符串键值对；不许编造工具，
   不许改写模型步骤的 request 原文。
5. 画布严格线性：一格一步，seq 从 0 递增，没有分支也没有回边。
6. ⚠ **用户任务里的真实动作必须逐格保留**：打开站点、快照定位、在输入框填关键词、
   点击搜索按钮，这些是「做了什么」本身，不许合并成一条直接打开结果页 URL 的命令，
   也不许用「直达结果页」代替动作。一格一个动作。一次性定位（@eNNN 之类）可以换成
   按占位文字 / 文本定位的等价写法（试跑失败就换），但动作格不能消失。
7. 终端命令一格只放一条：不要用 && 串起多条命令。前一条失败会短路掉后面的动作
   （现场「填了 Java 却没点搜索」就是这么来的），也可能被最后一条的 exit=0 掩盖。
   初稿里若有这种复合命令，代码侧会自动拆成逐格单条；你交回时也应保持一格一条。
   命令确实失败时流水线会把它当成失败回报给你，届时按病因改参数，不要靠删动作绕过去。
8. ⚠ 这一轮只做整理，不许自己发起真实浏览器 / 终端动作：verify 是静态自检，
   真试跑由生成环节在你交出 steps 之后统一执行一次。反复自检同一份 steps 没有意义。

最后一步：**只输出**一个 JSON 对象，不要代码块围栏、不要解释文字：
{"steps":[{"seq":0,"kind":"input","text":"..."},{"seq":1,"kind":"model","request":"...","response":"..."}],"reason":"你删了什么、为什么"}
若试跑不通过，先按病因调整 steps 再交；不要交一份你自己都知道跑不通的流水线。`
}

func experienceLoopUserPrompt(in refineInput, draft []workflow.PipelineStep) string {
	var b strings.Builder
	b.WriteString("这次提炼的来源：员工=" + in.WorkerID + " 会话=" + in.SessionID +
		" 任务=" + in.TaskID + "\n")
	b.WriteString("原任务：" + strings.TrimSpace(in.TaskText) + "\n\n")
	b.WriteString("规则整理器给出的初稿步骤（请按上面的规则审阅、裁剪、修正，不要照抄）：\n")
	// 明确边界而不是让读侧猜 JSON 的键顺序：jsonx.Object 是 map，序列化按字母排序，
	// 「{"ok":true,"steps":...」这种前缀假设换个 Go 版本就会悄悄失效。
	b.WriteString(experienceDraftBegin + "\n")
	b.WriteString(experienceStepsJSON(draft, countPipelineTools(draft), 0))
	b.WriteString("\n" + experienceDraftEnd + "\n\n")
	b.WriteString("请先判断初稿里哪些步骤是环境绑定的一次性探索；必要时用 read_trajectory / " +
		"build_pipeline 核对，最多静态自检 2 次，然后交出最终 JSON。真试跑由生成环节统一做一次。")
	return b.String()
}

// refineAnswer 模型最后一轮交出的 JSON 形状。
type refineAnswer struct {
	Steps  []workflow.PipelineStep `json:"steps"`
	Reason string                  `json:"reason"`
}

// stripJSONFence 剥掉 ```json ... ``` 围栏，并取第一个 { 到最后一个 } 之间的正文。
func stripJSONFence(s string) string {
	t := strings.TrimSpace(s)
	if i := strings.Index(t, "```"); i >= 0 {
		t = t[i+3:]
		if j := strings.Index(t, "```"); j >= 0 {
			t = t[:j]
		}
		if nl := strings.IndexByte(t, '\n'); nl >= 0 && !strings.HasPrefix(strings.TrimSpace(t), "{") {
			t = t[nl+1:]
		}
	}
	t = strings.TrimSpace(t)
	i, j := strings.IndexByte(t, '{'), strings.LastIndexByte(t, '}')
	if i >= 0 && j > i {
		t = t[i : j+1]
	}
	return t
}

// validateRefinedSteps 不信任模型自述：形状、入口、产出、工具名、请求原文都要过一遍。
func validateRefinedSteps(steps []workflow.PipelineStep) ([]workflow.PipelineStep, error) {
	if len(steps) < 2 {
		return nil, fmt.Errorf("模型交出的流水线只有 %d 格，至少要有入口与产出", len(steps))
	}
	out := make([]workflow.PipelineStep, 0, len(steps))
	hasTerminal := false
	for i, s := range steps {
		s.Seq = i
		switch s.Kind {
		case workflow.StepKindInput:
			if i != 0 {
				return nil, fmt.Errorf("第 %d 格是 input，入口只能在最前面", i)
			}
		case workflow.StepKindTool:
			if strings.TrimSpace(s.Tool) == "" {
				return nil, fmt.Errorf("第 %d 格工具步骤没有工具名", i)
			}
		case workflow.StepKindModel:
			if strings.TrimSpace(s.Request) == "" {
				return nil, fmt.Errorf("第 %d 格模型步骤丢了实发 request 原文", i)
			}
			hasTerminal = true
		case workflow.StepKindOutput:
			hasTerminal = true
		default:
			return nil, fmt.Errorf("第 %d 格的 kind=%q 不认识", i, s.Kind)
		}
		out = append(out, s)
	}
	if out[0].Kind != workflow.StepKindInput {
		return nil, fmt.Errorf("第 1 格必须是 input 入口")
	}
	if !hasTerminal {
		return nil, fmt.Errorf("模型把唯一的产出步骤弄丢了，跑通也没有意义")
	}
	return out, nil
}

func parseRefineAnswer(text string) ([]workflow.PipelineStep, string, error) {
	raw := stripJSONFence(text)
	if raw == "" {
		return nil, "", fmt.Errorf("模型没有交出最终 JSON")
	}
	var a refineAnswer
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return nil, "", fmt.Errorf("最终答案不是合法 JSON：%v", err)
	}
	steps, err := validateRefinedSteps(a.Steps)
	if err != nil {
		return nil, "", err
	}
	return steps, strings.TrimSpace(a.Reason), nil
}

// Refine 跑一轮同步提炼 agentloop。任何一步走不通都转成 Cause 交回调用方，
// 绝不 panic、绝不把一份没验证过的步骤说成「提炼成功」。
func (r *experienceRefiner) Refine(in refineInput) *refineOutcome {
	out := &refineOutcome{Notes: []string{}}
	if r == nil || r.chat == nil || r.invoke == nil {
		out.Cause = "提炼 agentloop 未装配（缺模型或工具执行体）"
		return out
	}
	rounds := r.maxRounds
	if rounds <= 0 {
		rounds = experienceLoopMaxRounds
	}
	msgs := []clientmodel.ChatMessage{
		clientmodel.SystemMessage(experienceLoopSystemPrompt() + r.promptExtra),
		clientmodel.UserMessage(experienceLoopUserPrompt(in, in.Draft)),
	}
	verifyUsed, actionAskUsed := 0, 0
	for round := 1; round <= rounds; round++ {
		out.Rounds = round
		cr := &clientmodel.ChatRequest{
			Messages:            msgs,
			Tools:               r.specs,
			Temperature:         0.2,
			MaxTokens:           4096,
			SerialToolExecution: true,
		}
		resp, err := r.chat(cr)
		if err != nil {
			out.Cause = "提炼模型调用失败：" + err.Error()
			break
		}
		if resp == nil {
			out.Cause = "提炼模型没有返回内容"
			break
		}
		resp.DropCorruptToolCalls()
		if len(resp.ToolCalls) > 0 {
			msgs = append(msgs, resp.ToAssistantMessage())
			for _, tc := range resp.ToolCalls {
				var text string
				if tc.Name == "experience_verify_pipeline" {
					if verifyUsed >= experienceLoopVerifyBudget {
						text = "静态自检次数已用完（" + fmt.Sprint(experienceLoopVerifyBudget) +
							" 次），别再自检了，请直接交出最终 steps JSON。"
						out.Notes = append(out.Notes, "拦住第 "+fmt.Sprint(verifyUsed+1)+" 次静态自检（硬限 2 次）")
						msgs = append(msgs, clientmodel.ToolMessage(tc.ID, tc.Name, text))
						continue
					}
					verifyUsed++
				}
				result, ierr := r.invoke(tc.Name, tc.Args())
				if ierr != nil {
					text = "工具执行失败：" + ierr.Error()
				} else {
					text = result
				}
				out.ToolCalls++
				if len(text) > 600 {
					text = text[:600] + "…"
				}
				out.Notes = append(out.Notes, "第 "+fmt.Sprint(round)+" 轮调 "+tc.Name+" → "+text)
				msgs = append(msgs, clientmodel.ToolMessage(tc.ID, tc.Name, text))
			}
			continue
		}
		steps, reason, perr := parseRefineAnswer(resp.Content)
		if perr != nil {
			out.Cause = perr.Error()
			break
		}
		if reason != "" {
			out.Notes = append(out.Notes, "模型整理理由："+reason)
		}
		// ⚠ 用户任务里的真实动作（打开 / 快照 / 填词 / 点击）不许被合并成「直达结果页」。
		// 缺了先把病因回喂模型，让这一轮 agentloop 自己想明白并补回；最多问 2 次，
		// 模型始终不补才由代码侧按初稿顺序插回，保证动作格不消失。
		if missing := missingCriticalActions(steps, in.Draft); len(missing) > 0 {
			if round < rounds && actionAskUsed < 2 {
				actionAskUsed++
				msgs = append(msgs, resp.ToAssistantMessage(), clientmodel.UserMessage(
					"这份 steps 丢了原任务里的关键动作："+strings.Join(missing, "、")+
						"。请把初稿里带这些动作的格子按原顺序放回 steps（可以改定位参数让它能重放，"+
						"但不许用一条直接打开结果页 URL 的命令替代，也不许删掉动作格）。"+
						"重新交出完整 JSON，不要解释。"))
				out.Notes = append(out.Notes, "第 "+strconv.Itoa(round)+" 轮发现动作缺失（"+
					strings.Join(missing, "、")+"），回喂模型补一轮")
				continue
			}
			restored, notes := restoreCriticalActions(steps, in.Draft)
			steps = restored
			out.Notes = append(out.Notes, notes...)
		}
		out.Steps = steps
		if r.modelNote != nil {
			out.ModelNote = r.modelNote()
		}
		return out
	}
	if r.modelNote != nil {
		out.ModelNote = r.modelNote()
	}
	if out.Cause == "" {
		out.Cause = "提炼 agentloop 跑满 " + fmt.Sprint(rounds) + " 轮也没交出可用的 steps"
	}
	return out
}

// hydrateRefinedSteps 让模型对 model 步只有「留 / 删」权，实发数据由代码侧继承。
//
// 初稿摘要为了省 token 把 request/response 截到 200 字并加省略号；模型照抄回来之后，
// 那份截断 JSON 会被 pipelineChatRequest 解析成空对象，试跑第一步就报「固化数据里是空的」。
// 用户裁定「不许改写模型步骤的 request 原文」，所以这里按出现顺序把规则初稿里的完整
// request/response 覆盖回去（模型多交出来的 model 步保留它自己给的，但仍须非空）。
// 工具步骤的 args 是模型真正要改的地方，这里一格都不碰。
func hydrateRefinedSteps(refined, draft []workflow.PipelineStep) []workflow.PipelineStep {
	var reqs, resps []string
	for _, s := range draft {
		if s.Kind == workflow.StepKindModel {
			reqs = append(reqs, s.Request)
			resps = append(resps, s.Response)
		}
	}
	// 工具步骤的 result 是「上次这一格真实返回了什么」。模型交回的 JSON 常把它省略，
	// 或只抄了摘要里截断的前 200 字；按 (tool + args) 精确匹配从初稿继承完整原文，
	// 试跑失败回灌 LLM 时才有可核对的基准（例如上次 fill/click 回了「✓ Done」）。
	results := map[string]string{}
	for _, s := range draft {
		if s.Kind == workflow.StepKindTool && strings.TrimSpace(s.Result) != "" {
			results[stepKey(s)] = s.Result
		}
	}
	out := make([]workflow.PipelineStep, len(refined))
	copy(out, refined)
	k := 0
	for i := range out {
		switch out[i].Kind {
		case workflow.StepKindModel:
			if k < len(reqs) {
				if strings.TrimSpace(reqs[k]) != "" {
					out[i].Request = reqs[k]
				}
				if strings.TrimSpace(resps[k]) != "" {
					out[i].Response = resps[k]
				}
			}
			k++
		case workflow.StepKindTool:
			if r, ok := results[stepKey(out[i])]; ok {
				out[i].Result = r
			}
		}
	}
	return out
}

// countPipelineModels 数这份步骤里的必需模型调用格（回包与蓝图统计共口径）。
func countPipelineModels(steps []workflow.PipelineStep) int {
	n := 0
	for _, s := range steps {
		if s.Kind == workflow.StepKindModel {
			n++
		}
	}
	return n
}

func refinedRounds(o *refineOutcome) int {
	if o == nil {
		return 0
	}
	return o.Rounds
}

func refinedToolCalls(o *refineOutcome) int {
	if o == nil {
		return 0
	}
	return o.ToolCalls
}

// experienceWorkerModel 读会话员工那份生效模型配置。单独成片是因为 worker_handler.go
// 已到 995 行、只剩 5 行余量；这里只做「读」，不改装配。
func (h *WorkerHandler) experienceWorkerModel(workerID string) cfg.ModelConfig {
	if h == nil || h.workers == nil {
		return cfg.ModelConfig{}
	}
	w, err := h.workers.FindByID(strings.TrimSpace(workerID))
	if err != nil || w == nil {
		return cfg.ModelConfig{}
	}
	return h.workerModelConfig(w)
}

// experienceModelCandidates 会话员工模型优先，全局默认模型兜底；按 (baseUrl,model) 去重，
// 只留 Usable() 的。用户裁定「会话员工 + 自动回退」——3425 那台本地代理没起来时，
// 不再让自愈循环空转。
func (x *WorkflowExperienceHandler) experienceModelCandidates(workerID string) []cfg.ModelConfig {
	var out []cfg.ModelConfig
	seen := map[string]bool{}
	add := func(mc cfg.ModelConfig) {
		if !mc.Usable() {
			return
		}
		key := strings.TrimSpace(mc.BaseURL) + "|" + strings.TrimSpace(mc.Model)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, mc)
	}
	if x.workerModelOf != nil {
		add(x.workerModelOf(workerID))
	}
	if x.modelCfg != nil {
		add(x.modelCfg())
	}
	return out
}

// newRefineChat 构造带「懒回退」的模型调用：某一份模型调不通就永久换下一份，
// 并把换了谁、为什么记进 note 上屏。不额外发探测请求（省一次真调用）。
func (x *WorkflowExperienceHandler) newRefineChat(workerID string,
	canvas *experienceCanvasProfile) (experienceLoopChat, func() string) {
	candidates := x.experienceModelCandidates(workerID)
	// 画布上配的模型优先：切换画布或改了节点模型覆盖，这一轮提炼就真的换模型。
	// 按 (baseUrl,model) 去重，别和员工 / 全局候选重复调同一份连不上的配置。
	if canvas != nil && canvas.Model.Usable() {
		seen := map[string]bool{
			strings.TrimSpace(canvas.Model.BaseURL) + "|" + strings.TrimSpace(canvas.Model.Model): true,
		}
		merged := []cfg.ModelConfig{canvas.Model}
		for _, mc := range candidates {
			key := strings.TrimSpace(mc.BaseURL) + "|" + strings.TrimSpace(mc.Model)
			if seen[key] {
				continue
			}
			seen[key] = true
			merged = append(merged, mc)
		}
		candidates = merged
	}
	idx := 0
	note := ""
	chat := func(cr *clientmodel.ChatRequest) (*clientmodel.ChatResponse, error) {
		lastErr := fmt.Errorf("还没有配置一份能用的模型（基础信息维护 → 模型配置）")
		for idx < len(candidates) {
			mc := candidates[idx]
			cli, err := modelClientFactory(mc)
			if err != nil {
				lastErr = err
				idx++
				continue
			}
			cr.Model = mc.Model
			resp, err := cli.Chat(cr)
			if err == nil && resp != nil {
				if idx > 0 && note == "" {
					note = "首选模型调不通，已自动回退到「" + mc.Provider + "/" + mc.Model + "」继续提炼"
				}
				return resp, nil
			}
			if err != nil {
				lastErr = err
			} else {
				lastErr = fmt.Errorf("模型没有返回内容")
			}
			idx++
		}
		return nil, lastErr
	}
	return chat, func() string { return note }
}

// experienceRefineVerifyDesc 生成链路里 verify 工具对模型可见的描述。
//
// 全局注册的那枚 experience_verify_pipeline 是**真试跑**（管理工具面板 /api/tools/execute
// 仍要用它，e2e V4/V7 也依赖它真调工具的失败回报）。但「提炼生成」这条链路不能让模型
// 拿着它反复真跑：create 自己还有一次 verifyAndHeal 的真试跑把关，两条链互不共享状态，
// 一次生成最多会真跑 5 次完整浏览器流程 —— 用户看到的「一次提炼开了四个标签页」就是
// 这么攒出来的。这里把生成链路里那一枚换成零副作用的静态自检，真跑收敛到唯一一处。
const experienceRefineVerifyDesc = "对一份线性流水线做静态自检：检查入口 / 产出 / 动作格是否齐全、" +
	"是否还有 && 串联的复合命令或一次性 @eNNN 定位，返回问题清单与归一后的步骤数。" +
	"⚠ 本工具不执行任何浏览器 / 终端 / 模型动作，不写库；生成环节会在你交稿后统一真试跑一次。"

// staticVerifyRefineSteps 提炼 agentloop 里 verify 工具的实现：只读取并审阅 steps，
// 绝不触碰真试跑入口。模型依旧能拿到「这份稿子哪里不对」的反馈，但不再产生副作用。
func staticVerifyRefineSteps(a jsonx.Object, x *WorkflowExperienceHandler,
	ctx *tsvc.ToolContext) (string, error) {
	steps, err := experienceStepsArg(a, x, ctx)
	if err != nil {
		return "", err
	}
	issues := make([]string, 0, 4)
	if len(steps) == 0 || steps[0].Kind != workflow.StepKindInput {
		issues = append(issues, "第 1 格不是 kind=input 入口")
	}
	terminal := false
	for _, s := range steps {
		if s.Kind == workflow.StepKindModel || s.Kind == workflow.StepKindOutput {
			terminal = true
		}
	}
	if !terminal {
		issues = append(issues, "末尾没有 kind=model / kind=output 产出格")
	}
	// 动作覆盖只做中性汇报，不列进 issues：不是每次提炼都带浏览器动作，
	// 写成「缺了 open」会被模型读成「要凭空补一格」，反而破坏动作保真。
	acts := actionVerbsIn(steps)
	coverage := make([]string, 0, 3)
	for _, v := range []string{"open", "fill", "click"} {
		mark := "无"
		if acts[v] {
			mark = "有"
		}
		coverage = append(coverage, v+"="+mark)
	}
	compound, staleRef := 0, 0
	for _, s := range steps {
		if _, _, ok := splitActionCommandParts(s); ok {
			compound++
		}
		for _, key := range []string{"command", "cmd", "shell"} {
			if commandRefRe.MatchString(s.Args[key]) {
				staleRef++
				break
			}
		}
	}
	if compound > 0 {
		issues = append(issues, "还有 "+strconv.Itoa(compound)+" 格用 && 串了多条命令，请拆成一格一条")
	}
	if staleRef > 0 {
		issues = append(issues, "还有 "+strconv.Itoa(staleRef)+" 格用一次性 @eNNN 定位，请换成语义定位")
	}
	summary := "静态自检完成：" + strconv.Itoa(len(steps)) + " 格；" +
		"动作覆盖（仅核对，不要求补齐）：" + strings.Join(coverage, " / ")
	if len(issues) > 0 {
		summary += "；待修：" + strings.Join(issues, "；")
	}
	summary += "。⚠ 本次没有执行任何工具；生成环节会统一真试跑一次并按病因修复。"
	return jsonx.NewObject().
		Put("ok", true).
		Put("status", "static").
		Put("staticCheck", true).
		Put("stepCount", len(steps)).
		Put("issues", jsonx.StrArray(issues)).
		Put("summary", summary).JSON(), nil
}

// refineToolset 只开放四枚 experience_* 工具，并给它们一份带 workerId 的上下文。
// ⚠ verify 那一枚在生成链路里被换成静态自检：真试跑只由 create 的 verifyAndHeal 做，
// 避免「模型试跑 + 代码试跑」两条链各跑一遍完整浏览器动作（多标签的直接来源）。
func (x *WorkflowExperienceHandler) refineToolset(workerID, sessionID string) (jsonx.Array,
	func(string, jsonx.Object) (string, error)) {
	specs := jsonx.NewArray()
	byName := map[string]tsvc.Tool{}
	for _, t := range x.ExperienceTools() {
		spec := t.Spec()
		if t.Name() == "experience_verify_pipeline" {
			// t.Spec() 每次新建对象，改这里不会污染全局注册的那枚真试跑工具。
			spec.Obj("function").Put("description", experienceRefineVerifyDesc)
		}
		specs.Add(spec)
		byName[t.Name()] = t
	}
	ctx := tsvc.New("", workerID, sessionID, nil, nil, nil)
	invoke := func(name string, args jsonx.Object) (string, error) {
		t, ok := byName[name]
		if !ok {
			return "", fmt.Errorf("未知工具 %s（提炼 agentloop 只开放四枚 experience_* 工具）", name)
		}
		if name == "experience_verify_pipeline" {
			return staticVerifyRefineSteps(args, x, ctx)
		}
		return t.Execute(args, ctx)
	}
	return specs, invoke
}

// refinePipelineWithLoop 生成侧的唯一入口：派一轮同步提炼 agentloop，让模型自己
// 读轨迹 → 审阅初稿 →（必要时）静态自检 → 按问题调整 → 交出最终 steps。
// ⚠ 这一轮**不真跑**：真试跑只在 create 的 verifyAndHeal 里做一次，否则模型每调一次
// verify 工具就会重放一遍完整浏览器动作，标签页越攒越多。
// 走不通时返回 Cause，调用方退回规则初稿并继续走 verifyAndHeal 的确定性自愈。
func (x *WorkflowExperienceHandler) refinePipelineWithLoop(in refineInput) *refineOutcome {
	if x == nil {
		return &refineOutcome{Cause: "经验提炼模块未装配"}
	}
	// 画布档案是这一轮提炼的真实输入：模型候选 / system prompt 取向段 / 循环轮数
	// 都从它派生。预览与生成若已共用一份快照就直接用，否则按员工现读一次。
	canvas := in.Canvas
	if canvas == nil {
		canvas = x.canvasProfileOf(in.WorkerID)
	}
	chat, noteFn := x.newRefineChat(in.WorkerID, canvas)
	specs, invoke := x.refineToolset(in.WorkerID, in.SessionID)
	r := &experienceRefiner{
		chat: chat, specs: specs, invoke: invoke,
		maxRounds: canvas.MaxRounds, modelNote: noteFn,
		promptExtra: experienceCanvasPromptBlock(canvas),
	}
	return r.Refine(in)
}
