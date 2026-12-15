package handler

// 「提炼生成时先试跑一次；跑不通就把错误反馈给模型，让模型调整流水线再试」。
//
// 用户 2026-11-08 裁定：不是「跑不通就挡下」也不是「悄悄删掉了事」，而是让模型参与修复——
// 把「第几步 / 哪个工具 / 什么病因 / 当前整条流水线」原样交给 LLM，由它给出一份**补丁**，
// 校验后重建画布再跑，直到真跑通才落库。补丁只许动工具步骤，输入 / 模型 / 产出三格不许碰，
// 于是「固化真实调用轨迹」这条底线不会因为自动修复而变成模型臆造的一条流程。
//
// 试跑走 Scheduler.VerifyWorkflow（不写台账、不占 inflight、不推 next_run_at），
// 所以验证过程中那些失败尝试天然不会留在运行记录页，跑通后也无需再去删记录。

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	clientmodel "github.com/mowen/mowen-go/src/internal/client/model"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

// experienceFixMarker 修复请求的独有标记：假模型 / 日志据此把它与「归纳经验」「流水线重放」分开。
const experienceFixMarker = "【流水线修复器】"

// maxVerifyAttempts 一次生成最多试跑几轮（含第 1 轮原样）。
// 每一轮都会真的调工具与模型，不能让「直到跑通」变成无限副作用；做成包级变量便于单测压小。
// 2026-11-09 用户要求从 3 放宽到 8：复杂轨迹常要逐格剥离环境绑定步骤，3 轮还没轮到
// 模型产出步就报 EXPERIENCE_VERIFY_FAILED。上限仍是硬闸，不是「直到跑通」。
var maxVerifyAttempts = 8

// pipelineFixAction 模型能做的三件事。刻意不给「新增步骤 / 改模型 request / 改入口文本」：
// 那些会让固化链失去「上一次真实发生过」的依据。
type pipelineFixAction struct {
	Op   string            `json:"op"` // drop | set_args | set_tool
	Seq  int               `json:"seq"`
	Tool string            `json:"tool,omitempty"`
	Args map[string]string `json:"args,omitempty"`
}

type pipelineFix struct {
	Reason  string              `json:"reason"`
	Actions []pipelineFixAction `json:"actions"`
}

// verifyReport 生成回包里要给用户看的验证账：试了几次、模型怎么调的、最后那一轮的产出。
type verifyReport struct {
	Attempts     int
	Adjustments  []string
	FinalSummary string
	FirstCause   string
}

func experienceFixSystemPrompt() string {
	return experienceFixMarker + `你负责修复一条「线性调用流水线」，让它能在当前环境里真跑通一次。
这条流水线是从一次成功执行里固化出来的：每一步记录了当时提交了什么、返回了什么、调了什么工具。
试跑失败时你只能输出一个 JSON 补丁，格式为：
{"reason":"一句话说明判断","actions":[
  {"op":"drop","seq":1},
  {"op":"set_args","seq":2,"args":{"path":"."}},
  {"op":"set_tool","seq":2,"tool":"list_dir"}
]}
规则：
1. seq 指当前步骤列表里的 seq（从 0 开始）；只能修改 kind=tool 的步骤。
2. 不许 drop / 改写 kind=input、kind=model、kind=output 的步骤——模型那一步是本轮唯一产出，删了就不是「跑通」。
3. 不许编造轨迹里没出现过的模型请求或凭空新增步骤；参数只允许修正格式、路径、开关这类可核对的值。
4. ⚠ 用户任务里的动作格（命令含 open / snapshot / fill / click / press / submit）**不许 drop**。
   若病因是一次性定位失效（@eNNN、ref=eNNN、元素找不到），优先用 set_args 把定位换成
   按占位文字 / 可访问名称 / 文本定位的等价写法，让动作能在当前页面重新跑通；
   不许改成「直接打开结果页 URL」来绕过动作本身。
   代码侧已会按快照行把 @eNNN 换成 find role / find text；若病因仍是 Unknown ref，
   说明那次快照没记住元素名，请改用 find text "<能从上次返回里核对到的文字>" 或 CSS 选择器，
   不要把 @eNNN 原样写回去。
5. 当前环境明确不支持的工具（病因里写了「未初始化 / 不存在 / 没装配」）优先 drop，不要换个名字反复重试。
6. 已经试过且无效的调整不要再提；不要重复上一轮的补丁。
7. 只输出 JSON 对象本身，不要解释文字，不要夹带 Markdown 之外的内容。`
}

func experienceFixUserPrompt(bp *workflow.PipelineBlueprint, cause string,
	ev *experienceEvidence, history []string) string {
	var b strings.Builder
	task := ""
	if ev != nil {
		task = ev.TaskText
	}
	b.WriteString("原任务：" + task + "\n\n")
	b.WriteString("本次试跑失败摘要（原样）：\n" + strings.TrimSpace(cause) + "\n\n")
	b.WriteString("当前流水线（严格按序执行，失败即停）：\n")
	for _, s := range bp.Steps {
		b.WriteString("- seq=" + strconv.Itoa(s.Seq) + " kind=" + s.Kind)
		switch s.Kind {
		case workflow.StepKindTool:
			args, _ := json.Marshal(s.Args)
			b.WriteString(" tool=" + s.Tool + " args=" + truncateFix(string(args), 400))
			// 上一次这一格真实返回过什么，是判断「一次性 ref 失效 / 命令其实没跑通」
			// 最直接的证据；只给参数的话模型只能靠猜，容易反复提同一个无效补丁。
			if strings.TrimSpace(s.Result) != "" {
				flat := strings.ReplaceAll(strings.ReplaceAll(s.Result, "\r", ""), "\n", " ")
				b.WriteString(" 上次返回=" + truncateFix(strings.TrimSpace(flat), 240))
			}
		case workflow.StepKindModel:
			b.WriteString("（模型生成，用固化 request，本轮唯一产出，不许动）")
		default:
			b.WriteString("（入口 / 核对基准，不产生调用，不许动）")
		}
		b.WriteString("\n")
	}
	if len(history) > 0 {
		b.WriteString("\n已经试过的调整与结果（别重复）：\n")
		for _, h := range history {
			b.WriteString("- " + truncateFix(h, 300) + "\n")
		}
	}
	b.WriteString("\n请给出补丁 JSON。")
	return b.String()
}

func truncateFix(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// parsePipelineFix 容忍模型常见的 ```json 围栏与前后寒暄，只取第一个完整 JSON 对象。
func parsePipelineFix(raw string) (*pipelineFix, error) {
	s := strings.TrimSpace(raw)
	// 剥围栏：```json\n{...}\n```
	if i := strings.Index(s, "```"); i >= 0 {
		s = s[i+3:]
		if j := strings.Index(s, "```"); j >= 0 {
			s = s[:j]
		}
		if k := strings.Index(s, "{"); k > 0 {
			s = s[k:]
		}
	}
	i, j := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if i < 0 || j <= i {
		return nil, fmt.Errorf("模型没给出 JSON 补丁（实得 %q）", truncateFix(strings.TrimSpace(raw), 160))
	}
	var fix pipelineFix
	if err := json.Unmarshal([]byte(s[i:j+1]), &fix); err != nil {
		return nil, fmt.Errorf("补丁不是合法 JSON：%v", err)
	}
	if len(fix.Actions) == 0 {
		return nil, fmt.Errorf("补丁里一条动作都没有")
	}
	for _, a := range fix.Actions {
		switch a.Op {
		case "drop", "set_args", "set_tool":
		default:
			return nil, fmt.Errorf("不认识的动作 %q（只许 drop / set_args / set_tool）", a.Op)
		}
	}
	return &fix, nil
}

// applyPipelineFix 严格校验后应用补丁。任何越界 / 越权动作整份拒绝，
// 不让模型一次不合法输出把已经跑对的那几步也带坏。
func applyPipelineFix(steps []workflow.PipelineStep,
	fix *pipelineFix) ([]workflow.PipelineStep, error) {
	if fix == nil || len(fix.Actions) == 0 {
		return nil, fmt.Errorf("没有补丁")
	}
	next := append([]workflow.PipelineStep(nil), steps...)
	dropped := map[int]bool{}
	for _, a := range fix.Actions {
		if a.Seq < 0 || a.Seq >= len(next) {
			return nil, fmt.Errorf("seq=%d 越界（当前只有 %d 步）", a.Seq, len(next))
		}
		s := &next[a.Seq]
		if s.Kind != workflow.StepKindTool {
			return nil, fmt.Errorf("seq=%d 是 %s 步骤，补丁只许动工具步骤", a.Seq, s.Kind)
		}
		switch a.Op {
		case "drop":
			// 用户任务里的真实动作（打开 / 快照 / 填词 / 点击）不许靠删掉来「跑通」：
			// 2026-11-08 现场就是把搜索动作删了，工作流能打开却什么都没执行。
			if isCriticalActionStep(*s) {
				return nil, fmt.Errorf("seq=%d 是用户任务里的动作格，不许 drop；请用 set_args 把一次性定位换成可重放的写法", a.Seq)
			}
			dropped[a.Seq] = true
		case "set_args":
			if a.Args == nil {
				return nil, fmt.Errorf("seq=%d 的 set_args 没给 args", a.Seq)
			}
			s.Args = a.Args
		case "set_tool":
			name := strings.TrimSpace(a.Tool)
			if !validFixToolName(name) {
				return nil, fmt.Errorf("seq=%d 的工具名 %q 不合法", a.Seq, name)
			}
			s.Tool = name
		}
	}
	out := make([]workflow.PipelineStep, 0, len(next))
	for i, s := range next {
		if dropped[i] {
			continue
		}
		s.Seq = len(out)
		out = append(out, s)
	}
	if len(out) < 2 {
		return nil, fmt.Errorf("补丁把流水线删到只剩 %d 步，不能再叫一条调用链", len(out))
	}
	// 与 validateRefinedSteps / renumberExperienceSteps 同口径：产出格可以是 kind=model
	// （真调模型）也可以是 kind=output（上次已有最终文本，这轮不必再调模型）。
	// 现场那条「搜索 java」流水线就是 0 次模型调用，只按 hasModel 判会把补丁一律拒掉。
	hasTerminal := false
	for _, s := range out {
		if s.Kind == workflow.StepKindModel || s.Kind == workflow.StepKindOutput {
			hasTerminal = true
		}
	}
	if !hasTerminal {
		return nil, fmt.Errorf("补丁把唯一的产出步骤弄丢了，跑通也就没有意义")
	}
	return out, nil
}

func validFixToolName(name string) bool {
	if name == "" || len(name) > 128 {
		return false
	}
	for _, c := range name {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '_' || c == '-' || c == '.' {
			continue
		}
		return false
	}
	return true
}

func countPipelineTools(steps []workflow.PipelineStep) int {
	n := 0
	for _, s := range steps {
		if s.Kind == workflow.StepKindTool {
			n++
		}
	}
	return n
}

// askPipelineFix 把试跑病因交给 LLM，换一份补丁。失败不抛，转成一句可再反馈给模型的病因。
//
// workerID 决定模型候选顺序：会话员工那份优先、全局默认兜底，逐份真调、连不上就换。
// 2026-11-08 现场全局默认指向没启动的 127.0.0.1:3425，员工用的内网模型明明可用，
// 旧实现却只认全局默认，于是整轮自愈全是同一条 connection refused 空转。
func (x *WorkflowExperienceHandler) askPipelineFix(bp *workflow.PipelineBlueprint,
	cause string, ev *experienceEvidence, history []string, workerID string) (*pipelineFix, string) {
	if x == nil {
		return nil, "经验模块未装配"
	}
	candidates := x.experienceModelCandidates(workerID)
	if len(candidates) == 0 {
		// 没配全 baseUrl/model（单测夹具、或只填了 model 的旧配置）：仍按原来的
		// 单一路径试一次，让 stub / 兼容端点有机会回答，错误信息也照旧可读。
		mc := cfg.ModelConfig{}
		if x.modelCfg != nil {
			mc = x.modelCfg()
		}
		candidates = []cfg.ModelConfig{mc}
	}
	cr := &clientmodel.ChatRequest{
		Messages: []clientmodel.ChatMessage{
			clientmodel.SystemMessage(experienceFixSystemPrompt()),
			clientmodel.UserMessage(experienceFixUserPrompt(bp, cause, ev, history)),
		},
		Temperature: 0.1,
		MaxTokens:   1024,
	}
	var lastErr error
	tried := make([]string, 0, len(candidates))
	for _, mc := range candidates {
		cli, err := modelClientFactory(mc)
		if err != nil || cli == nil {
			if err != nil {
				lastErr = err
			} else {
				lastErr = fmt.Errorf("模型客户端起不来")
			}
			tried = append(tried, mc.Model)
			continue
		}
		cr.Model = mc.Model
		resp, err := cli.Chat(cr)
		if err != nil {
			lastErr = err
			tried = append(tried, mc.Model)
			continue
		}
		if resp == nil || strings.TrimSpace(resp.Content) == "" {
			lastErr = fmt.Errorf("修复模型没有返回内容")
			tried = append(tried, mc.Model)
			continue
		}
		fix, err := parsePipelineFix(resp.Content)
		if err != nil {
			// 模型回了内容但格式不对：换模型也还是同一份提示词，直接把病因交回去。
			return nil, err.Error()
		}
		return fix, ""
	}
	why := "修复模型调用失败"
	if lastErr != nil {
		why += "：" + lastErr.Error()
	}
	if len(tried) > 1 {
		why += "（已逐个尝试 " + strings.Join(tried, " / ") + "）"
	}
	return nil, why
}

// verifyAndHeal 落库前的整段验证：试跑 → 失败反馈 → 模型补丁 → 重建画布 → 再试跑。
// 返回的病因非空表示「始终没跑通」，调用方据此回 400 且不落库。
func (x *WorkflowExperienceHandler) verifyAndHeal(w *workflow.Workflow,
	bp *workflow.PipelineBlueprint, p *workflow.ExperiencePlaybook,
	ev *experienceEvidence) (*workflow.PipelineBlueprint, *verifyReport, string) {
	rep := &verifyReport{}
	if x == nil || x.verifyRun == nil {
		return nil, rep, "试跑器未装配：没法在生成前验证这条流水线能跑通一次"
	}
	if w == nil || p == nil || bp == nil || len(bp.Steps) == 0 {
		return nil, rep, "流水线是空的，没有可试跑的步骤"
	}
	history := make([]string, 0, maxVerifyAttempts)
	var lastCause string
	// 修复器与提炼 agentloop 同一口径：优先用「产这条轨迹那位员工」的模型。
	workerID := ""
	if w != nil {
		workerID = w.WorkerID
	}
	if ev != nil && strings.TrimSpace(ev.Source.WorkerID) != "" {
		workerID = ev.Source.WorkerID
	}
	// 快照行可能因为 _tv 事件错位没贴到对应步骤的 Result 上；把原始工具输出里
	// 带 [ref= 的原文一并递给确定性重定位，现场 38 步那种长链才不会漏。
	snapshotText := experienceSnapshotText(ev)
	for attempt := 1; attempt <= maxVerifyAttempts; attempt++ {
		// 试跑前先做不依赖 LLM 的归一：绝对路径收成相对、连续重复调用去重。
		// 2026-11-08 现场：整理器把上次那个员工的绝对路径原样固化，换个员工试跑
		// 第 4 步就报「路径越权」，而修复模型恰好连不上，上限轮数全是同一条坏流水线重跑。
		if norm, notes := normalizeExperienceStepsWith(bp.Steps, snapshotText); len(notes) > 0 {
			bp.Steps = norm
			bp.Cleanup.ToolCalls = countPipelineTools(norm)
			for _, n := range notes {
				rep.Adjustments = append(rep.Adjustments, "第 "+strconv.Itoa(attempt)+" 轮归一："+n)
			}
		}
		g, err := workflow.PipelineGraph(bp, p)
		if err != nil {
			return nil, rep, "重建线性画布失败：" + err.Error()
		}
		w.Graph = g
		entry := workflow.InputDefaultFromWorkflow(w)
		if entry == "" && ev != nil {
			entry = ev.TaskText
		}
		st, sum := x.verifyRun(w, entry)
		rep.Attempts = attempt
		rep.FinalSummary = sum
		if st == workflow.RunOK {
			return bp, rep, ""
		}
		if rep.FirstCause == "" {
			rep.FirstCause = sum
		}
		lastCause = "第 " + strconv.Itoa(attempt) + " 次试跑 " + st + "：" + sum
		history = append(history, lastCause)
		if attempt == maxVerifyAttempts {
			break
		}
		// 确定性自愈优先：模型全挂时也要收敛。命中病因就整类剥离环境绑定步骤，
		// 不再把这一轮浪费在「问一个连不上的模型要补丁」上。
		if next, note := deterministicFixWith(bp.Steps, sum, snapshotText); len(next) > 0 {
			bp.Steps = next
			bp.Cleanup.ToolCalls = countPipelineTools(next)
			rep.Adjustments = append(rep.Adjustments, note)
			history = append(history, note)
			continue
		}
		fix, fixCause := x.askPipelineFix(bp, sum, ev, history, workerID)
		if fixCause != "" {
			rep.Adjustments = append(rep.Adjustments,
				"第 "+strconv.Itoa(attempt)+" 轮没拿到可用补丁："+fixCause)
			history = append(history, "上一次修复输出不合法："+fixCause)
			continue
		}
		next, applyErr := applyPipelineFix(bp.Steps, fix)
		note := "第 " + strconv.Itoa(attempt) + " 轮调整：" + strings.TrimSpace(fix.Reason)
		if applyErr != nil {
			rep.Adjustments = append(rep.Adjustments, note+"（补丁被拒："+applyErr.Error()+"）")
			history = append(history, "上一次补丁被拒："+applyErr.Error())
			continue
		}
		bp.Steps = next
		bp.Cleanup.ToolCalls = countPipelineTools(next)
		for _, a := range fix.Actions {
			note += fmt.Sprintf(" [%s seq=%d]", a.Op, a.Seq)
		}
		rep.Adjustments = append(rep.Adjustments, note)
	}
	return nil, rep, "生成前试跑了 " + strconv.Itoa(rep.Attempts) +
		" 次都没跑通，这条工作流没有落库；最后一次病因：" + lastCause +
		"（模型调整记录：" + strings.Join(rep.Adjustments, " / ") + "）"
}
