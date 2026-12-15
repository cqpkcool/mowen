// 「把 jsonflow 交给 AI 整理」的产物与两条流程的派生（用户 2026-11-08）。
//
// 整理结论不是一段文字经验，而是一份能逐格核对的结构：
//   - SmartBySeq：第几步的哪几枚参数当初是 AI 按提示词想出来的 → 智能流程运行时重算；
//   - DropSeqs：AI 复核后判为错误 / 冗余 / 一次性探索的步骤 → 从流程里去掉；
//   - DroppedReasons：去掉了什么、为什么，界面原样上屏。
//
// 两条流程的语义（用户在选项里裁定「两条独立工作流」）：
//   - 录制式＝完整录制的调用序列，参数一字不改，换输入只替换入口文本；
//   - 智能式＝同一份序列去掉 AI 判定冗余的格子，且目标参数在运行时由 AI 按新提示词生成。
//
// 不信任模型自述：ValidateFlowPlan 会挡掉删入口/产出/模型格、删真实动作格、
// 编造不存在的参数名等越界结论；模型整个走不通时 RuleJSONFlowPlan 用确定性规则出两份。
package workflow

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

const (
	FlowPlanByLLM   = "llm"
	FlowPlanByRules = "rules"
)

// JSONFlowPlan AI 整理 jsonflow 的结论。只描述「改什么」，不重写步骤原文。
type JSONFlowPlan struct {
	Version        int                          `json:"version"`
	GeneratedBy    string                       `json:"generatedBy"`
	Reason         string                       `json:"reason,omitempty"`
	Cause          string                       `json:"cause,omitempty"`
	SmartBySeq     map[int][]PipelineSmartParam `json:"smartBySeq,omitempty"`
	DropSeqs       []int                        `json:"dropSeqs,omitempty"`
	DroppedReasons []string                     `json:"droppedReasons,omitempty"`
}

// PlanSmartStep 模型单步输出形状。
type PlanSmartStep struct {
	Seq    int                  `json:"seq"`
	Params []PipelineSmartParam `json:"params"`
}

// ParseFlowPlan 解析模型交回的 JSON；任何形状问题都转成 error 交回调用方走规则兜底。
func ParseFlowPlan(raw string) (*JSONFlowPlan, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, fmt.Errorf("整理器没有返回内容")
	}
	if i := strings.Index(s, "```"); i >= 0 {
		s = s[i+3:]
		if j := strings.Index(s, "```"); j >= 0 {
			s = s[:j]
		}
		if nl := strings.IndexByte(s, '\n'); nl >= 0 && !strings.HasPrefix(strings.TrimSpace(s), "{") {
			s = s[nl+1:]
		}
	}
	s = strings.TrimSpace(s)
	i, j := strings.IndexByte(s, '{'), strings.LastIndexByte(s, '}')
	if i < 0 || j <= i {
		return nil, fmt.Errorf("整理结果里找不到 JSON 对象")
	}
	var a struct {
		Reason         string          `json:"reason"`
		Smart          []PlanSmartStep `json:"smart"`
		DropSeqs       []int           `json:"dropSeqs"`
		DroppedReasons []string        `json:"droppedReasons"`
	}
	// 字段用宽松类型：模型爱把 seq 写成字符串、把数组写成单值。
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		return nil, fmt.Errorf("整理结果不是合法 JSON：%v", err)
	}
	a.Reason = strOf(m["reason"])
	a.DroppedReasons = strListOf(m["droppedReasons"])
	a.DropSeqs = intListOf(m["dropSeqs"])
	for _, rawStep := range anyListOf(m["smart"]) {
		sm, ok := rawStep.(map[string]any)
		if !ok {
			continue
		}
		st := PlanSmartStep{Seq: intOf(sm["seq"])}
		for _, rawP := range anyListOf(sm["params"]) {
			pm, ok := rawP.(map[string]any)
			if !ok {
				continue
			}
			st.Params = append(st.Params, PipelineSmartParam{
				Key: strOf(pm["key"]), Hint: strOf(pm["hint"]), Original: strOf(pm["original"]),
			})
		}
		a.Smart = append(a.Smart, st)
	}
	p := &JSONFlowPlan{Version: 1, GeneratedBy: FlowPlanByLLM, Reason: a.Reason,
		DroppedReasons: a.DroppedReasons, DropSeqs: a.DropSeqs,
		SmartBySeq: map[int][]PipelineSmartParam{}}
	for _, st := range a.Smart {
		p.SmartBySeq[st.Seq] = append(p.SmartBySeq[st.Seq], st.Params...)
	}
	return p, nil
}

// ValidateFlowPlan 不信任模型自述，按「动作保真」红线把越界结论挡掉。
// 返回被拒原因列表（上屏用），不整体报错——模型交回一份部分可用的整理结果仍比全退回规则强。
func ValidateFlowPlan(p *JSONFlowPlan, bp *PipelineBlueprint) []string {
	if p == nil || bp == nil {
		return nil
	}
	var rejected []string
	bySeq := map[int]PipelineStep{}
	for _, s := range bp.Steps {
		bySeq[s.Seq] = s
	}
	// 智能参数声明：seq 必须是真实存在的工具步骤，key 必须在 Args 里，不许重复。
	smart := map[int][]PipelineSmartParam{}
	for seq, params := range p.SmartBySeq {
		s, ok := bySeq[seq]
		if !ok || s.Kind != StepKindTool {
			rejected = append(rejected, fmt.Sprintf("第 %d 步不是工具步骤，忽略它的智能参数声明", seq))
			continue
		}
		seen := map[string]bool{}
		for _, pm := range params {
			key := strings.TrimSpace(pm.Key)
			if key == "" {
				continue
			}
			if _, exists := s.Args[key]; !exists {
				rejected = append(rejected, fmt.Sprintf("第 %d 步没有参数 %q，忽略", seq, key))
				continue
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			if pm.Original == "" {
				pm.Original = s.Args[key]
			}
			if pm.Hint == "" {
				pm.Hint = "按本轮用户任务重新生成这枚参数"
			}
			smart[seq] = append(smart[seq], pm)
		}
	}
	p.SmartBySeq = smart

	// 删步骤：不许动入口 / 模型产出 / 产出格，不许删承载用户真实动作的命令格。
	drops := map[int]bool{}
	for _, seq := range p.DropSeqs {
		s, ok := bySeq[seq]
		if !ok {
			rejected = append(rejected, fmt.Sprintf("第 %d 步不存在，忽略删除建议", seq))
			continue
		}
		if s.Kind != StepKindTool {
			rejected = append(rejected, fmt.Sprintf("第 %d 步是 %s，入口/产出/模型格不许删", seq, s.Kind))
			continue
		}
		if stepHasRealAction(s) {
			rejected = append(rejected, fmt.Sprintf("第 %d 步是真实动作（打开/填词/点击/快照），按动作保真红线不许删", seq))
			continue
		}
		drops[seq] = true
	}
	p.DropSeqs = sortedKeys(drops)
	return rejected
}

func sortedKeys(m map[int]bool) []int {
	out := make([]int, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Ints(out)
	return out
}

// stepHasRealAction 与提炼 agentloop 那条动作保真红线同口径：命令里出现 UI 动作就不许删。
func stepHasRealAction(s PipelineStep) bool {
	for k, v := range s.Args {
		low := strings.ToLower(k + " " + v)
		for _, act := range []string{"open ", "fill ", "click ", "press ", "snapshot", "navigate", "goto ", "type ", "submit"} {
			if strings.Contains(low, act) {
				return true
			}
		}
	}
	return false
}

// RuleJSONFlowPlan 模型不可用时的确定性兜底：参数来源取 ClassifyParams 的初判，
// 冗余步骤取「一次性环境探测」类工具（列目录 / 查版本 / 找命令），真实动作一格不动。
func RuleJSONFlowPlan(f *JSONFlow, bp *PipelineBlueprint) *JSONFlowPlan {
	p := &JSONFlowPlan{Version: 1, GeneratedBy: FlowPlanByRules,
		SmartBySeq: map[int][]PipelineSmartParam{}}
	if bp != nil {
		for _, s := range bp.Steps {
			if s.Kind != StepKindTool {
				continue
			}
			for _, pm := range ClassifyParams(taskTextOf(f), s.Tool, s.Args) {
				if pm.Origin != ParamOriginAI {
					continue
				}
				p.SmartBySeq[s.Seq] = append(p.SmartBySeq[s.Seq], PipelineSmartParam{
					Key: pm.Key, Original: s.Args[pm.Key],
					Hint: "按本轮用户任务重新生成（当初模型按提示词写入：" + pm.Reason + "）",
				})
			}
			if isProbeToolStep(s) {
				p.DropSeqs = append(p.DropSeqs, s.Seq)
			}
		}
		sort.Ints(p.DropSeqs)
	}
	// 删步原因只从整理结论自己判出的 DropSeqs 生成：jsonflow 不再带「被裁掉轮次」
	// 那段轨迹推理记录，这里不能再去读它（用户 2026-11-09）。
	for _, seq := range p.DropSeqs {
		if len(p.DroppedReasons) >= 24 {
			break
		}
		p.DroppedReasons = append(p.DroppedReasons, "第 "+itoa(seq)+" 步是一次性环境探索，去掉")
	}
	p.Reason = "模型未参与整理，已按轨迹确定性判出需 AI 生成的参数与一次性探索步骤"
	return p
}

func taskTextOf(f *JSONFlow) string {
	if f == nil {
		return ""
	}
	return f.TaskText
}

// isProbeToolStep 认「一次性环境摸索」：列目录、查版本、找命令、读临时文件。
// 这些与最终产出无关，且参数常带上次那台机器的绝对路径，换个员工必然越权。
func isProbeToolStep(s PipelineStep) bool {
	if stepHasRealAction(s) {
		return false
	}
	joined := strings.ToLower(s.Tool + " " + argsJSON(s.Args))
	for _, needle := range []string{"list_dir", "where ", "ver ", "which ", "probe", "doctor",
		"ping ", "echo ", "pwd", "ls ", "dir ", "find ", "cat ", "type ", "test -", "stat "} {
		if strings.Contains(joined, needle) {
			return true
		}
	}
	return false
}

// ApplyFlowPlan 从同一份清洗骨架派生出两条流程。
//   - recorded：录制式，Smart 一律清空（哪怕骨架里残留也抹掉），步骤一字不改；
//   - smart：智能式，去掉 DropSeqs 里的冗余格、重排 Seq，再按原 Seq 贴上智能参数声明。
//
// 返回的两份都做了深拷贝，调用方随后再怎么改其中一份都不会污染另一份。
func ApplyFlowPlan(bp *PipelineBlueprint, p *JSONFlowPlan) (recorded, smart *PipelineBlueprint, err error) {
	if bp == nil || len(bp.Steps) == 0 {
		return nil, nil, fmt.Errorf("流水线骨架是空的，整理不出流程")
	}
	if p == nil {
		p = &JSONFlowPlan{Version: 1, GeneratedBy: FlowPlanByRules}
	}
	recorded = cloneBlueprint(bp)
	for i := range recorded.Steps {
		recorded.Steps[i].Smart = nil
	}
	recorded.Cleanup.ToolCalls = countToolSteps(recorded.Steps)
	recorded.Cleanup.ModelCalls = countModelSteps(recorded.Steps)

	drops := map[int]bool{}
	for _, seq := range p.DropSeqs {
		drops[seq] = true
	}
	smart = &PipelineBlueprint{Cleanup: recorded.Cleanup}
	smart.Cleanup.Dropped += len(drops)
	for _, s := range bp.Steps {
		originSeq := s.Seq
		if drops[originSeq] {
			continue
		}
		copyStep := cloneStep(s)
		copyStep.Seq = len(smart.Steps)
		if params, ok := p.SmartBySeq[originSeq]; ok && len(params) > 0 {
			copyStep.Smart = append([]PipelineSmartParam(nil), params...)
			for i := range copyStep.Smart {
				// 删除冗余格会重排 Seq，但参数值仍取录制原文，这里补一次兜底值。
				if copyStep.Smart[i].Original == "" {
					copyStep.Smart[i].Original = copyStep.Args[copyStep.Smart[i].Key]
				}
			}
		}
		smart.Steps = append(smart.Steps, copyStep)
	}
	if len(smart.Steps) < 2 {
		return nil, nil, fmt.Errorf("AI 整理后智能流程只剩 %d 格，拒绝生成一条跑不出产出的流程", len(smart.Steps))
	}
	if smart.Steps[0].Kind != StepKindInput {
		return nil, nil, fmt.Errorf("整理把入口格弄丢了")
	}
	smart.Cleanup.ToolCalls = countToolSteps(smart.Steps)
	smart.Cleanup.ModelCalls = countModelSteps(smart.Steps)
	return recorded, smart, nil
}

// CloneBlueprintForFlow 给生成侧兜底用的深拷贝（不再删步骤时两条共用同一骨架）。
func CloneBlueprintForFlow(bp *PipelineBlueprint) *PipelineBlueprint {
	return cloneBlueprint(bp)
}

func cloneBlueprint(bp *PipelineBlueprint) *PipelineBlueprint {
	out := &PipelineBlueprint{Cleanup: bp.Cleanup}
	out.Cleanup.Reasons = append([]string(nil), bp.Cleanup.Reasons...)
	out.Steps = make([]PipelineStep, len(bp.Steps))
	for i, s := range bp.Steps {
		out.Steps[i] = cloneStep(s)
	}
	return out
}

func cloneStep(s PipelineStep) PipelineStep {
	out := s
	out.Args = make(map[string]string, len(s.Args))
	for k, v := range s.Args {
		out.Args[k] = v
	}
	out.Smart = append([]PipelineSmartParam(nil), s.Smart...)
	return out
}

func countToolSteps(steps []PipelineStep) int {
	n := 0
	for _, s := range steps {
		if s.Kind == StepKindTool {
			n++
		}
	}
	return n
}

func countModelSteps(steps []PipelineStep) int {
	n := 0
	for _, s := range steps {
		if s.Kind == StepKindModel {
			n++
		}
	}
	return n
}

// FlowPlanJSON 落进画布 config 的整理结论（界面可核对 AI 到底改了什么）。
func FlowPlanJSON(p *JSONFlowPlan) map[string]any {
	if p == nil {
		return map[string]any{}
	}
	b, err := marshalFlowPlan(p)
	if err != nil {
		return map[string]any{}
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		return map[string]any{}
	}
	return m
}

func marshalFlowPlan(p *JSONFlowPlan) ([]byte, error) {
	return json.Marshal(p)
}

// ── 宽松取值：模型常把数字写成字符串、把单值写成数组，这里逐类兜住 ──

func strOf(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case float64:
		if x == float64(int64(x)) {
			return fmt.Sprint(int64(x))
		}
		return fmt.Sprint(x)
	case json.Number:
		return x.String()
	default:
		return ""
	}
}

func intOf(v any) int {
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case json.Number:
		n, _ := x.Int64()
		return int(n)
	case string:
		var n int
		_, _ = fmt.Sscanf(strings.TrimSpace(x), "%d", &n)
		return n
	default:
		return -1
	}
}

func anyListOf(v any) []any {
	switch x := v.(type) {
	case []any:
		return x
	case nil:
		return nil
	default:
		return []any{x}
	}
}

func strListOf(v any) []string {
	out := make([]string, 0, 2)
	for _, raw := range anyListOf(v) {
		if s := strOf(raw); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func intListOf(v any) []int {
	out := make([]int, 0, 2)
	for _, raw := range anyListOf(v) {
		if n := intOf(raw); n >= 0 {
			out = append(out, n)
		}
	}
	return out
}
