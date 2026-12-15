// 「把一次成功执行真实发生的调用过程整理成一条线性流水线」的纯数据层。
//
// 与 experience_replay.go 那套**配置图回放**是两代设计，别混用：
//
//	配置图回放（旧，已整体替换）：固化生成时刻员工那张 agentloop 画布（节点提示词 /
//	  工具白名单 / 分支规则 / 回边），运行时 GraphOverride 交回引擎，模型照旧重新思考、
//	  自主决定调什么工具。用户 2026-11-07 裁定：这等于把重复提示词再提交一次，不是回放。
//	执行轨迹流水线（本文件）：固化那一次执行**真实发生过的数据** —— 每个节点提交了什么
//	  messages 给模型、模型返回了什么 content / tool_calls、调了哪个工具的哪些参数、拿到什么结果。
//	  按发生顺序排成一条无回边的链；运行时按序执行，不再走 agentloop 的思考循环。
//
// 整理规则（用户裁定「如果必须调用模型的调用模型，不需要掉的就优化掉，出错冗余的过程省略掉」）：
//   - 模型某一轮只返回 tool_calls ⇒ 这次调用只是「决定调什么工具」，工具调用本身会被固化成
//     tool 步骤，故这一轮模型调用整轮优化掉，回放不再问模型；
//   - 模型某一轮返回的是给用户的文本 ⇒ 这一次产出必须调模型，保留为 model 步骤（带完整实发 request）；
//   - status != done、空转轮（round_traces.loop_detected）、不带数据的控制节点（start/end/branch）、
//     连续重复的 (tool,args) 一律省略；
//   - 每一步都带「上次那一格的确切数据」，既是回放依据，也是界面上能逐格核对的原文。
package workflow

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

const (
	StepKindInput  = "input"
	StepKindTool   = "tool"
	StepKindModel  = "model"
	StepKindOutput = "output"

	// PipelineStepConfigKey 每个流水线节点把自己那一步的完整数据放在 config 里。
	PipelineStepConfigKey = "pipelineStep"
	// PipelineCleanupConfigKey 整理报告（省掉了哪些轮、为什么）挂在入口节点。
	PipelineCleanupConfigKey = "pipelineCleanup"
	// PipelineTypePrefix 前端显示用的类型前缀。
	PipelineTypePrefix = "pipe_"

	FormatPipeline = "pipeline"
	FormatLegacy   = "legacy"
	FormatGeneric  = "generic"
)

// PipelineStep 线性流水线的一步。
//
// Request / Response 存的是 agentloop_node_runs 里那份**未经改写的原文**
// （ChatRequest.ToJSON / ChatResponse.ToJSON），前端可整份摊开、执行侧可整份反序列化。
// Result 是上次工具返回的原文，只作核对基准：回放时要真调工具，以本轮真结果为准。
type PipelineStep struct {
	Seq         int               `json:"seq"`
	Kind        string            `json:"kind"`
	Label       string            `json:"label"`
	NodeID      string            `json:"nodeId,omitempty"`
	NodeType    string            `json:"nodeType,omitempty"`
	Round       int               `json:"round,omitempty"`
	Text        string            `json:"text,omitempty"`
	Tool        string            `json:"tool,omitempty"`
	Args        map[string]string `json:"args,omitempty"`
	Result      string            `json:"result,omitempty"`
	Request     string            `json:"request,omitempty"`
	Response    string            `json:"response,omitempty"`
	KeptBecause string            `json:"keptBecause,omitempty"`
	// Smart 只在「智能流程」里出现：声明这一格的哪几枚参数由 AI 在运行时按新提示词生成。
	// 录制式流程此字段恒为空；旧行反序列化得到零值，执行路径与改动前逐字一致。
	Smart []PipelineSmartParam `json:"smart,omitempty"`
}

// PipelineSmartParam 一枚「需 AI 运行时生成」的工具参数。
// Key 必须在同一步的 Args 里存在；Original 是录制下来的上次值，既是模型参照也是兜底
// （模型不可用/输出不合法时按录制值执行，不让整条流程凭空断掉）。
type PipelineSmartParam struct {
	Key      string `json:"key"`
	Hint     string `json:"hint,omitempty"`
	Original string `json:"original,omitempty"`
}

// PipelineRound 整理器需要的逐轮判据（由 handler 从 round_traces 转换，避免领域包依赖 DAO 服务层）。
type PipelineRound struct {
	Round           int
	LoopDetected    bool
	ReturnedContent string
}

// PipelineToolEvent 一次工具调用的真实参数与返回（由 handler 从 chat_events 的 _tv 信封转换）。
type PipelineToolEvent struct {
	Name   string
	Args   string
	Output string
	OK     bool
}

// PipelineCleanup 整理报告：省掉了多少轮、为什么省。界面上要能看见「中间决策轮被优化掉」，
// 否则用户分不清「流水线漏了步骤」与「故意不调那几次模型」。
type PipelineCleanup struct {
	Dropped     int      `json:"dropped"`
	Reasons     []string `json:"reasons,omitempty"`
	ModelCalls  int      `json:"modelCalls"`
	ToolCalls   int      `json:"toolCalls"`
	SourceRunID string   `json:"sourceRunId,omitempty"`
	CapturedAt  int64    `json:"capturedAt"`
	TaskText    string   `json:"taskText,omitempty"`
	FinalAnswer string   `json:"finalAnswer,omitempty"`
}

// TrajectoryInput 整理器的输入：一次成功执行的运行期读数，不是生成时刻的画布配置。
type TrajectoryInput struct {
	TaskText    string
	FinalAnswer string
	SourceRunID string
	NodeRuns    []*loopdao.LoopNodeRun
	Rounds      []PipelineRound
	ToolEvents  []PipelineToolEvent
}

// Blueprint 整理产物：一条严格有序、无回边的流水线。
type PipelineBlueprint struct {
	Steps   []PipelineStep  `json:"steps"`
	Cleanup PipelineCleanup `json:"cleanup"`
}

// BuildPipeline 把一次成功执行的运行期轨迹整理成线性流水线。
//
// 纯函数：不读库、不调模型。判据全部落在「这一步是否真的产生了一次必须重放的调用」上，
// 不按节点定义猜，也不把 LLM 归纳出来的文字步骤当执行依据。
func BuildPipeline(in TrajectoryInput) (*PipelineBlueprint, error) {
	task := strings.TrimSpace(in.TaskText)
	bp := &PipelineBlueprint{Cleanup: PipelineCleanup{
		SourceRunID: in.SourceRunID,
		CapturedAt:  time.Now().UnixMilli(),
		TaskText:    task,
		FinalAnswer: strings.TrimSpace(in.FinalAnswer),
	}}
	add := func(s PipelineStep) {
		s.Seq = len(bp.Steps)
		bp.Steps = append(bp.Steps, s)
	}
	drop := func(why string) {
		bp.Cleanup.Dropped++
		if len(bp.Cleanup.Reasons) < 24 {
			bp.Cleanup.Reasons = append(bp.Cleanup.Reasons, why)
		}
	}

	// 第 1 步：入口。聊天录入改的就是这一格，其余步骤一律原样（用户裁定）。
	add(PipelineStep{
		Kind: StepKindInput, Label: "聊天录入", Text: task,
		KeptBecause: "入口文本：不改＝按原任务重放，改了＝新需求走同一条流水线",
	})

	loopRounds := map[int]bool{}
	for _, r := range in.Rounds {
		if r.LoopDetected {
			loopRounds[r.Round] = true
		}
	}

	ordered := make([]*loopdao.LoopNodeRun, 0, len(in.NodeRuns))
	for _, n := range in.NodeRuns {
		if n != nil {
			ordered = append(ordered, n)
		}
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].StartedAt != ordered[j].StartedAt {
			return ordered[i].StartedAt < ordered[j].StartedAt
		}
		return ordered[i].Round < ordered[j].Round
	})

	lastToolKey := ""
	for _, nr := range ordered {
		status := strings.TrimSpace(nr.Status)
		if status != "" && status != loopdao.LoopStatusDone {
			drop("第 " + itoa(nr.Round) + " 轮 " + nr.NodeType + " 节点没跑成（" + status + "），出错的过程不进流水线")
			continue
		}
		switch nr.NodeType {
		case loopdao.LoopNodeStart, loopdao.LoopNodeEnd, loopdao.LoopNodeBranch:
			// 控制节点不产生「提交了什么 / 返回了什么」，放进流水线只会多一格空步骤。
			drop(nr.NodeType + " 是控制节点，不产生数据")
			continue
		case loopdao.LoopNodeModel:
			if loopRounds[nr.Round] {
				drop("第 " + itoa(nr.Round) + " 轮被判为空转（loop_detected），整轮省略")
				continue
			}
			resp := jsonx.ParseObject(nr.ResponseJSON)
			calls := resp.Arr("toolCalls")
			if len(calls) > 0 {
				// 这一轮模型只做了「决定调哪个工具」。工具调用本身才是要重放的动作，
				// 固化为 tool 步骤即可；再调一次模型重新决策正是要优化掉的重复提示词。
				drop("第 " + itoa(nr.Round) + " 轮模型只返回了 " + itoa(len(calls)) +
					" 个工具调用（决策轮），已展开成工具步骤，不再重复调用模型")
				for _, raw := range calls {
					c := jsonx.ToObject(raw)
					fn := c.Obj("function")
					name := strings.TrimSpace(fn.Str("name"))
					if name == "" {
						name = strings.TrimSpace(c.Str("name"))
					}
					if name == "" {
						drop("第 " + itoa(nr.Round) + " 轮有个工具调用没有名字，跳过")
						continue
					}
					args := stringifyToolArgs(fn.Str("arguments"))
					key := name + "|" + argsJSON(args)
					if key == lastToolKey {
						drop("连续重复的 " + name + " 调用（同一份参数），冗余轮省略")
						continue
					}
					lastToolKey = key
					add(PipelineStep{
						Kind: StepKindTool, Label: name, NodeID: nr.NodeID, NodeType: nr.NodeType,
						Round: nr.Round, Tool: name, Args: args,
						KeptBecause: "第 " + itoa(nr.Round) + " 轮模型点名要调的工具；回放直接按这份参数执行，不再问模型",
					})
					bp.Cleanup.ToolCalls++
				}
				continue
			}
			content := strings.TrimSpace(resp.Str("content"))
			if content == "" {
				drop("第 " + itoa(nr.Round) + " 轮模型没返回内容也没调工具（空轮），省略")
				continue
			}
			// 唯一必须保留的模型调用：这次要生成给用户看的产出。request 原样固化，
			// 回放时只把第一条 user 文本换成本轮入口，其余 messages 一字不改。
			add(PipelineStep{
				Kind: StepKindModel, Label: "生成答复", NodeID: nr.NodeID, NodeType: nr.NodeType,
				Round: nr.Round, Request: nr.RequestJSON, Response: nr.ResponseJSON,
				KeptBecause: "第 " + itoa(nr.Round) + " 轮模型产出了给用户的文本，这一步必须真的调模型",
			})
			bp.Cleanup.ModelCalls++
		case loopdao.LoopNodeTools:
			// 工具结果由 _tv 事件统一贴回（见下方配对），这里只记一句来源，不新增步骤：
			// 一个 tools 节点可能对应多枚调用，把它当成一步会把「一次调用一格」冲掉。
			continue
		default:
			drop(nr.NodeType + " 节点不产生可重放的调用，省略")
		}
	}

	// 把 chat_events 里那段真实的工具返回按出现顺序贴到工具步骤上（只作核对基准）。
	ev := 0
	for i := range bp.Steps {
		if bp.Steps[i].Kind != StepKindTool {
			continue
		}
		if ev >= len(in.ToolEvents) {
			break
		}
		e := in.ToolEvents[ev]
		ev++
		if e.Name != "" && e.Name != bp.Steps[i].Tool {
			// 名字对不上就退回节点原文，绝不把别的工具的返回贴到这一步上。
			bp.Steps[i].Result = ""
			continue
		}
		bp.Steps[i].Result = e.Output
		if !e.OK && strings.TrimSpace(bp.Steps[i].Result) == "" {
			bp.Steps[i].Result = "上次这一枚工具返回了失败"
		}
	}

	// 收尾格：上次给用户的答复。它不产生调用，只是让流水线的终点在界面上看得见、可核对。
	if strings.TrimSpace(bp.Cleanup.FinalAnswer) != "" {
		add(PipelineStep{
			Kind: StepKindOutput, Label: "上次的产出", Text: bp.Cleanup.FinalAnswer,
			KeptBecause: "上次执行最终给用户的文本，作为回放结果的核对基准（不产生调用）",
		})
	}

	if len(bp.Steps) < 2 {
		return nil, fmt.Errorf("这次执行没整理出任何可重放的调用（只有入口一步）：" +
			"没有可固化的模型产出或工具调用，生成一条空流水线只会让「立即运行」什么都不做")
	}
	return bp, nil
}

// stringifyToolArgs 把 OpenAI 协议里那串 arguments JSON 摊成 map[string]string。
// 与 applypilot.siteStepArgs 同口径：数字/布尔保留文本形态，别把 "0012" 解析成 12。
func stringifyToolArgs(raw string) map[string]string {
	out := map[string]string{}
	s := strings.TrimSpace(raw)
	if s == "" {
		return out
	}
	o := jsonx.ParseObject(s)
	if len(o) == 0 {
		// 不是对象（数组 / 裸串）：原样留一格，界面与执行侧都还拿得到它。
		out["arguments"] = s
		return out
	}
	for k, v := range o {
		out[k] = jsonx.ToString(v)
	}
	return out
}

func argsJSON(args map[string]string) string {
	if len(args) == 0 {
		return "{}"
	}
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(args[k])
	}
	b.WriteByte('}')
	return b.String()
}

// PipelineGraph 把整理产物铺成一张严格线性的画布：一步一节点、首尾相连、无回边。
// 沿用 WorkflowGraph 的表达范式是为了让前端画布零改动也能画出来；语义与旧的 loop_* 图完全不同。
func PipelineGraph(bp *PipelineBlueprint, p *ExperiencePlaybook) (WorkflowGraph, error) {
	if bp == nil || len(bp.Steps) == 0 {
		return WorkflowGraph{}, fmt.Errorf("流水线是空的")
	}
	pbCfg, err := playbookConfig(p)
	if err != nil {
		return WorkflowGraph{}, err
	}
	g := WorkflowGraph{
		Nodes: make([]GraphNode, 0, len(bp.Steps)),
		Edges: make([]GraphEdge, 0, len(bp.Steps)-1),
	}
	for i, s := range bp.Steps {
		m, err := stepConfig(s)
		if err != nil {
			return WorkflowGraph{}, fmt.Errorf("第 %d 步序列化失败：%w", i, err)
		}
		c := map[string]any{PipelineStepConfigKey: m}
		typ := PipelineTypePrefix + s.Kind
		if s.Kind == StepKindInput {
			typ = NodeInput // 复用「聊天录入」节点：前端 wfInputRunDialog 只认这一型
			c[InputConfigKey] = s.Text
		}
		if i == 0 {
			for k, v := range pbCfg {
				c[k] = v
			}
			c[PipelineCleanupConfigKey] = cleanupConfig(bp.Cleanup)
		}
		g.Nodes = append(g.Nodes, GraphNode{
			ID: "ps_" + itoa(i) + "_" + s.Kind, Type: typ, Name: s.Label,
			X: 40 + i*220, Y: 40, Config: c,
		})
		if i > 0 {
			g.Edges = append(g.Edges, GraphEdge{
				ID: "pe_" + itoa(i), From: g.Nodes[i-1].ID, To: g.Nodes[i].ID, Seq: i,
			})
		}
	}
	return g, nil
}

func stepConfig(s PipelineStep) (map[string]any, error) {
	b, err := json.Marshal(s)
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func cleanupConfig(c PipelineCleanup) map[string]any {
	b, err := json.Marshal(c)
	if err != nil {
		return map[string]any{}
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return map[string]any{}
	}
	return m
}

func decodeStep(raw any) (PipelineStep, error) {
	var b []byte
	switch v := raw.(type) {
	case string:
		b = []byte(v)
	default:
		var err error
		b, err = json.Marshal(v)
		if err != nil {
			return PipelineStep{}, err
		}
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return PipelineStep{}, fmt.Errorf("这一格是空的")
	}
	var s PipelineStep
	if err := json.Unmarshal(b, &s); err != nil {
		return PipelineStep{}, err
	}
	return s, nil
}

// PipelineFromWorkflow 从画布还原流水线。返回 (nil, nil) = 这不是流水线工作流。
// 任一步坏了就整份报错：少一步的流水线会静默少调一个工具，比不跑更难查。
func PipelineFromWorkflow(wf *Workflow) (*PipelineBlueprint, error) {
	if wf == nil || wf.GraphUnreadable {
		return nil, nil
	}
	bp := &PipelineBlueprint{}
	for _, n := range wf.Graph.Nodes {
		raw, ok := n.Config[PipelineStepConfigKey]
		if !ok || raw == nil {
			continue
		}
		s, err := decodeStep(raw)
		if err != nil {
			return nil, fmt.Errorf("节点 %s 的流水线步骤读不出来：%w", n.ID, err)
		}
		bp.Steps = append(bp.Steps, s)
		if rawC, ok := n.Config[PipelineCleanupConfigKey]; ok {
			b, err := json.Marshal(rawC)
			if err == nil {
				_ = json.Unmarshal(b, &bp.Cleanup)
			}
		}
	}
	if len(bp.Steps) == 0 {
		return nil, nil
	}
	sort.SliceStable(bp.Steps, func(i, j int) bool { return bp.Steps[i].Seq < bp.Steps[j].Seq })
	return bp, nil
}

// WorkflowFormat 这条工作流是哪一代形状。界面据此把旧配置图行标成「旧格式」，
// 执行侧据此拒绝按旧图回放（用户裁定「整体替换」）。
func WorkflowFormat(wf *Workflow) string {
	if wf == nil {
		return FormatGeneric
	}
	for _, n := range wf.Graph.Nodes {
		if _, ok := n.Config[PipelineStepConfigKey]; ok {
			return FormatPipeline
		}
	}
	for _, n := range wf.Graph.Nodes {
		if _, ok := n.Config[ReplayNodeConfigKey]; ok {
			return FormatLegacy
		}
	}
	return FormatGeneric
}

// IsPipelineWorkflow 执行侧分派判据。
func IsPipelineWorkflow(wf *Workflow) bool {
	return WorkflowFormat(wf) == FormatPipeline
}
