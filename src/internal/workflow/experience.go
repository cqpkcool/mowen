// 「从任务 / 会话提取成功执行经验」的纯数据层。
//
// 与站点工作流（site_flow_gen.go）同形但不同物：那边抽的是「浏览器操作参数序列」，供回放时
// 完全绕开模型；这边抽的是「一次成功执行的方法论」（步骤 / 避坑点 / 用过的工具），落到
// workflow_defs 的一张普通画布里，由用户手动「应用到当前会话」后作为 system 指引进入上下文。
//
// 本文件刻意不碰数据库、不碰 HTTP、不碰模型客户端：经验形状、画布往返、JSON 归纳与规则兜底
// 全是纯函数，单测不需要装任何依赖。聚合轨迹与调模型在 web/handler/workflow_experience_handler.go。
package workflow

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
)

const (
	// ExperienceConfigKey playbook 挂在 wf_model 节点的 config 上。用节点 config 而不是给
	// workflow_defs 加列：加列要同步 DDL / 补列 / SELECT / scan / upsert 五处，且任何一处漏了都
	// 是「保存成功、读回来是空的」的静默杀伤。画布节点 config 本来就是自由 JSON 袋。
	ExperienceConfigKey = "playbook"
	// ExperienceVersion 形状版本；读侧只认这一版，避免以后改字段时把旧行读成新语义。
	ExperienceVersion = 1
	// ExperienceMarker 应用进会话的 system 消息统一前缀：撤销 / 幂等靠它精确认行，
	// 不许拿「所有 system 消息」当筛选条件（压缩摘要也是 system）。
	// 字面量取 buildmessage 的块总表：压缩侧按同一枚头部把它认成「要原样重建的块」，
	// 一次 fullReplace 之后指引不会凭空消失、撤销也不会变成静默空操作。
	ExperienceMarker = buildmessage.BlockExperienceGuidance

	GeneratedByLLM   = "llm"
	GeneratedByRules = "rules"
)

// ExperienceSource 这份经验从哪次成功执行里来的。落进画布后，列表与编辑器不用再回查任务表
// 就能说清「谁、哪个会话、哪条任务、多少轮」，删掉原会话后经验仍自带出处。
type ExperienceSource struct {
	WorkerID     string `json:"workerId"`
	SessionID    string `json:"sessionId"`
	SessionTitle string `json:"sessionTitle"`
	TaskID       string `json:"taskId"`
	TaskText     string `json:"taskText"`
	TaskCount    int    `json:"taskCount"`
	RoundCount   int    `json:"roundCount"`
	ProvenAt     int64  `json:"provenAt"`
	// Execution 回放执行包：生成时刻固化的输入与环境指纹。
	// 放在 Source 里而不是给 workflow_defs 加列，理由同 playbook——加列五处联动，
	// 漏一处就是「保存成功、读回来是空的」。旧行没有这一格时读出来是零值，一律按「旧格式」处理。
	Execution ExecutionBundle `json:"execution,omitempty"`
}

// ExecutionBundle 让「回放」说得出自己还原了什么、没还原什么。
//
// 项目从没存过运行期图快照，固化只能发生在生成工作流那一刻；模型密钥按规矩脱敏，
// 执行时恒取员工**当前**配置（nodes/override.go 明确不覆盖模型）。所以这份指纹不是用来
// 「强行还原模型」，而是用来在换模型/换工具后**点名漂移**，不让它静默发生。
type ExecutionBundle struct {
	SourceTaskIDs    []string `json:"sourceTaskIds,omitempty"`
	AttachmentNames  []string `json:"attachmentNames,omitempty"`
	ModelFingerprint string   `json:"modelFingerprint,omitempty"`
	ToolNames        []string `json:"toolNames,omitempty"`
	SnapshotTakenAt  int64    `json:"snapshotTakenAt,omitempty"`
	GraphNodeCount   int      `json:"graphNodeCount,omitempty"`
	GraphEdgeCount   int      `json:"graphEdgeCount,omitempty"`
	// Boundary 给界面的一段固定说明：哪些东西不会被快照还原。
	Boundary string `json:"boundary,omitempty"`
}

// ExecutionBoundary 单一出处：预览窗、编辑器与运行摘要都引这一句，不许各写一份。
const ExecutionBoundary = "快照摄于生成时刻（不是实跑那一刻）；执行时模型恒取员工当前配置，快照不含密钥；原任务的附件内容不随工作流保存。"

// ExperiencePlaybook 一份可复用的执行经验。
// Steps 是唯一必需的承重字段：没有步骤就不成其为「工作流」，只会是一段摘要。
type ExperiencePlaybook struct {
	Version     int              `json:"version"`
	Title       string           `json:"title"`
	Summary     string           `json:"summary"`
	Steps       []string         `json:"steps"`
	Pitfalls    []string         `json:"pitfalls"`
	Tools       []string         `json:"tools"`
	Source      ExperienceSource `json:"source"`
	GeneratedBy string           `json:"generatedBy"`
}

// ExperienceRuleInput 规则兜底的原料：模型没配置 / 调用失败 / 返回不合法时，直接由轨迹拼一份。
type ExperienceRuleInput struct {
	TaskText    string
	Tools       []string
	Rounds      int
	FinalAnswer string
	Source      ExperienceSource
}

// ExperienceGraph 构造「开始 → 经验 → 结束」三节点画布。
// 节点类型全部沿用既有词表（NodeStart/NodeModel/NodeEnd），不新增类型：前端 WF_NODE_META、
// runner 的分派与画布校验都不用改，生成出来的行与手建的行在列表里长得完全一样。
func ExperienceGraph(p *ExperiencePlaybook) (WorkflowGraph, error) {
	if p == nil {
		return WorkflowGraph{}, fmt.Errorf("经验为空，无法构造画布")
	}
	normalizePlaybook(p)
	cfg, err := playbookConfig(p)
	if err != nil {
		return WorkflowGraph{}, err
	}
	return WorkflowGraph{
		Nodes: []GraphNode{
			{ID: "n_start", Type: NodeStart, Name: "开始", X: 60, Y: 160, Config: map[string]any{}},
			{ID: "n_playbook", Type: NodeModel, Name: "成功执行经验", X: 320, Y: 160, Config: cfg},
			{ID: "n_end", Type: NodeEnd, Name: "结束", X: 580, Y: 160, Config: map[string]any{}},
		},
		Edges: []GraphEdge{
			{ID: "e1", From: "n_start", To: "n_playbook"},
			{ID: "e2", From: "n_playbook", To: "n_end"},
		},
	}, nil
}

// NewExperienceWorkflow 把经验包成一条普通工作流行。Enabled=true 但 Trigger=manual：
// 生成经验不是授权它无任值守地周期跑，用户要跑自己点「立即运行」。
//
// 不带画布快照的兜底形状（三节点 SOP）。HTTP 层走 NewExperienceWorkflowWithGraph，
// 那条带的是生成时刻固化下来的整张 workloop 画布，能按原节点原样回放。
func NewExperienceWorkflow(name, workerID, folderID string, p *ExperiencePlaybook) (*Workflow, error) {
	return NewExperienceWorkflowWithGraph(name, workerID, folderID, p, nil)
}

// PlaybookFromGraph 从画布读回 playbook。第二返回值 false 表示「这不是经验工作流」
// （手建的普通工作流、坏画布都走这一档），调用方据此决定要不要显示「应用到当前会话」。
func PlaybookFromGraph(g WorkflowGraph) (*ExperiencePlaybook, bool) {
	for _, n := range g.Nodes {
		raw, ok := n.Config[ExperienceConfigKey]
		if !ok || raw == nil {
			continue
		}
		p, err := decodePlaybook(raw)
		if err != nil {
			continue
		}
		return p, true
	}
	return nil, false
}

// ParsePlaybook 从 HTTP 请求体 / 画布 config 里读回一份经验并校验。
// 导出给 handler：预览结果回传创建接口时要能复用同一套校验，不能另写一份「看着像」的解析。
func ParsePlaybook(raw any) (*ExperiencePlaybook, error) {
	return decodePlaybook(raw)
}

// PlaybookFromWorkflow 见 PlaybookFromGraph；nil 输入安全。
func PlaybookFromWorkflow(w *Workflow) (*ExperiencePlaybook, bool) {
	if w == nil {
		return nil, false
	}
	return PlaybookFromGraph(w.Graph)
}

// IsExperienceWorkflow 列表徽标用。
func IsExperienceWorkflow(w *Workflow) bool {
	_, ok := PlaybookFromWorkflow(w)
	return ok
}

func playbookConfig(p *ExperiencePlaybook) (map[string]any, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return nil, fmt.Errorf("经验序列化失败：%w", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("经验转画布配置失败：%w", err)
	}
	return map[string]any{ExperienceConfigKey: m}, nil
}

// decodePlaybook 兼容两种落库形状：config.playbook 是对象（正常），或被人手动编辑成了
// JSON 字符串（画布编辑器里粘贴的文本）。后者不是错误，照读不误。
func decodePlaybook(raw any) (*ExperiencePlaybook, error) {
	var b []byte
	switch v := raw.(type) {
	case string:
		b = []byte(v)
	case map[string]any:
		var err error
		b, err = json.Marshal(v)
		if err != nil {
			return nil, err
		}
	default:
		var err error
		b, err = json.Marshal(v)
		if err != nil {
			return nil, err
		}
	}
	var p ExperiencePlaybook
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, err
	}
	if p.Version != ExperienceVersion {
		return nil, fmt.Errorf("经验版本 %d 不受支持", p.Version)
	}
	normalizePlaybook(&p)
	if len(p.Steps) == 0 {
		return nil, fmt.Errorf("经验没有步骤")
	}
	return &p, nil
}

// ExperienceSystemPrompt 归纳提示词。要求纯 JSON 是为了不引入 function calling：
// 一次 Chat 拿到文本即可，解析失败还有规则兜底，任何模型端点都能跑。
func ExperienceSystemPrompt() string {
	return strings.Join([]string{
		"你是「执行经验提炼器」。输入是一段已经成功完成的 AI 员工执行轨迹（任务原文、逐轮工具调用、最终答复）。",
		"请把它归纳成一份可复用的执行方法，供同类任务下次直接照着做，避免重新摸索。",
		"严格只输出一个 JSON 对象，不要 ``` 围栏、不要解释文字、不要 markdown。",
		`字段：{"title": "不超过 24 字的短标题", "summary": "一到两句说明这类任务的目标与成功判据",`,
		`"steps": ["按执行顺序的通用步骤，每条一句话，不要写具体文件路径/日期/一次性数值", ...],`,
		`"pitfalls": ["这次踩过或明确绕开的坑，没有就空数组", ...],`,
		`"tools": ["这次用到的工具名，按首次出现顺序去重", ...]}。`,
		"硬要求：steps 至少 2 条、至多 12 条；只写可复用的方法，不要把整段轨迹或最终答复原文抄进去；",
		"轨迹里没出现过的工具、结论、数字一律不要编。",
	}, "\n")
}

func ExperienceUserPrompt(taskText, evidence string) string {
	return "【任务原文】\n" + TruncateRunes(taskText, 2000) +
		"\n\n【成功执行轨迹】\n" + TruncateRunes(evidence, 16000) +
		"\n\n请按系统提示的 JSON 形状输出这份经验。"
}

// ParsePlaybookJSON 容错解析模型输出：剥围栏 → 取第一枚 { 到最后一枚 } → 反序列化 → 校验。
// 与 loop/nodes/model_constraint.go 的 extractJSONObject 同口径，独立一份是为了 workflow 包
// 不反向依赖 agent 内核。
func ParsePlaybookJSON(content string, src ExperienceSource, by string) (*ExperiencePlaybook, error) {
	s := strings.TrimSpace(content)
	if strings.Contains(s, "```") {
		s = strings.ReplaceAll(s, "```json", "```")
		best := ""
		for _, seg := range strings.Split(s, "```") {
			if len(strings.TrimSpace(seg)) > len(best) {
				best = strings.TrimSpace(seg)
			}
		}
		s = best
	}
	first, last := strings.Index(s, "{"), strings.LastIndex(s, "}")
	if first < 0 || last <= first {
		return nil, fmt.Errorf("模型输出里找不到 JSON 对象")
	}
	var p ExperiencePlaybook
	if err := json.Unmarshal([]byte(s[first:last+1]), &p); err != nil {
		return nil, fmt.Errorf("经验 JSON 解析失败：%w", err)
	}
	p.Version = ExperienceVersion
	p.Source = src
	p.GeneratedBy = by
	normalizePlaybook(&p)
	if len(p.Steps) == 0 {
		return nil, fmt.Errorf("模型给的经验没有步骤")
	}
	if p.Title == "" {
		return nil, fmt.Errorf("模型给的经验没有标题")
	}
	return &p, nil
}

// PlaybookFromRules 规则兜底：不调模型，把成功轨迹里的工具序列、轮次数与最终答复整理成步骤。
// 归纳性弱于模型，但形状完整、完全可复现 —— 没配模型的机器上「提炼」依然能生成一条工作流。
func PlaybookFromRules(in ExperienceRuleInput) *ExperiencePlaybook {
	tools := dedupNonBlank(in.Tools)
	task := strings.TrimSpace(in.TaskText)
	title := TruncateRunes(firstLine(task), 24)
	if title == "" {
		title = "已验证执行经验"
	}
	steps := make([]string, 0, len(tools)+2)
	steps = append(steps, "先读懂任务原文，确认产出物与成功判据，再开始动手")
	for _, t := range tools {
		steps = append(steps, "按轨迹调用 "+t+"，核对返回结果是否满足当前环节的要求")
	}
	steps = append(steps, "整理最终答复，逐条对照原始要求确认无遗漏后再收尾")
	if len(steps) > 12 {
		steps = steps[:12]
	}

	summary := "这份经验来自一次已成功完成的任务。"
	if task != "" {
		summary += "任务目标：" + TruncateRunes(task, 160) + "。"
	}
	if in.Rounds > 0 {
		summary += fmt.Sprintf("该次执行共 %d 轮模型调用。", in.Rounds)
	}
	answer := strings.TrimSpace(in.FinalAnswer)
	if answer != "" {
		summary += "最终答复要点：" + TruncateRunes(answer, 240)
	}
	p := &ExperiencePlaybook{
		Version:     ExperienceVersion,
		Title:       title,
		Summary:     summary,
		Steps:       steps,
		Pitfalls:    []string{},
		Tools:       tools,
		Source:      in.Source,
		GeneratedBy: GeneratedByRules,
	}
	normalizePlaybook(p)
	return p
}

// RenderExperienceGuidance 应用进会话的那条 system 消息正文。
// 第一行必须是 ExperienceMarker：撤销时按它精确认行，不能波及压缩摘要等其它 system 消息。
func RenderExperienceGuidance(p *ExperiencePlaybook, workflowID string) string {
	if p == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(ExperienceMarker)
	b.WriteString(" ")
	b.WriteString(p.Title)
	if workflowID != "" {
		b.WriteString("（工作流 " + workflowID + "）")
	}
	b.WriteString("\n")
	b.WriteString("以下是本会话此前成功验证过的同类任务执行方法。后续接到相似任务时，请优先照此推进，")
	b.WriteString("不要重新摸索一遍；若当前任务与这份经验明显不符，以当前实际情况为准，不要生搬硬套。\n")
	if p.Summary != "" {
		b.WriteString("\n目标与成功判据：" + p.Summary + "\n")
	}
	b.WriteString("\n推荐步骤：\n")
	for i, s := range p.Steps {
		fmt.Fprintf(&b, "%d. %s\n", i+1, s)
	}
	if len(p.Pitfalls) > 0 {
		b.WriteString("\n避坑点：\n")
		for _, s := range p.Pitfalls {
			b.WriteString("- " + s + "\n")
		}
	}
	if len(p.Tools) > 0 {
		b.WriteString("\n用过的工具：" + strings.Join(p.Tools, "、") + "\n")
	}
	if p.Source.TaskText != "" {
		b.WriteString("\n来源任务：" + TruncateRunes(firstLine(p.Source.TaskText), 120) + "\n")
	}
	return b.String()
}

// ExperienceMarkerMatch 判断一条消息是不是本功能写进上下文的经验指引。
func ExperienceMarkerMatch(content string) bool {
	return strings.HasPrefix(strings.TrimSpace(content), ExperienceMarker)
}

func normalizePlaybook(p *ExperiencePlaybook) {
	p.Title = strings.TrimSpace(TruncateRunes(p.Title, 60))
	p.Summary = strings.TrimSpace(TruncateRunes(p.Summary, 1200))
	p.Steps = cleanList(p.Steps, 12, 300)
	p.Pitfalls = cleanList(p.Pitfalls, 12, 300)
	p.Tools = dedupNonBlank(cleanList(p.Tools, 30, 80))
	if p.GeneratedBy == "" {
		p.GeneratedBy = GeneratedByLLM
	}
	if p.Source.ProvenAt == 0 {
		p.Source.ProvenAt = time.Now().UnixMilli()
	}
}

func cleanList(in []string, max, width int) []string {
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(TruncateRunes(s, width))
		if s == "" {
			continue
		}
		out = append(out, s)
		if len(out) >= max {
			break
		}
	}
	return out
}

func dedupNonBlank(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	return s
}

// TruncateRunes 按 rune 截断并加省略号 —— 按字节切会把中文切成半个字，
// 轨迹里全是中文，这函数被提示词与画布字段共用。
func TruncateRunes(s string, n int) string {
	if n <= 0 || utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}
