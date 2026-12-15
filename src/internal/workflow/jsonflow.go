// 「jsonflow」——生成工作流之前的中间表示（用户 2026-11-08）。
//
// 之前 BuildPipeline 只做一件事：把一次成功执行压成一条可重放的线性流水线，
// 工具参数「这个值当初是模型按提示词想的还是固定模板」全都被丢掉，
// 于是提炼出来的流程只有一种（全固化录制式），换个输入也只会照旧跑。
//
// ⚠ 用户 2026-11-09 连续两轮裁定「推理过程不要」「最终答案这些也不要，能去的都去了」：
// jsonflow 现在**只保留生成工作流真正会读的字段**，一共三样：
//   - taskText：ClassifyParams 判「哪枚参数换任务要由 AI 重写」的唯一依据；
//   - steps[].seq / kind / tool / args：与流水线骨架一一对应的确切调用序列；
//   - steps[].params[].key / origin：每枚工具参数的来源初判（ai / fixed / env）。
// version 只是结构版本号，不含任何执行内容。
//
// 一律不产出：模型推理过程（reasoning / content / tool_decision）、被裁掉轮次（dropped）、
// 最终答复（finalAnswer）、来源 run id、工具清单、统计、每格的人类可读标签 / 轮号 /
// 文本 / 工具返回原文 / 模型数据标记，以及参数判定过程里的值与理由。
// 这些既不进预览回包，也不落 config.jsonFlow，更不进 AI 整理提示词——
// 它们不影响生成，留着只会给整理模型多塞一份可臆测的自由文本。
// 判断「为什么这么调」请读 steps 里的确切参数，不要靠模型自述。
//
// 它是纯数据：不读库、不调模型。生成接口把整份 jsonflow 交给 AI 整理，由 AI 判断
// 「哪些参数必须由它根据新提示词重新生成」「哪些步骤是错误或冗余该去掉」，
// 再派生出录制式与智能式两条流程。模型不可用时规则兜底照样能出两条（见 jsonflow_plan.go）。
package workflow

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

// 参数来源。ai＝当初由模型根据用户提示词生成（换任务必须重新生成）；
// fixed＝固定模板/语法/定位符（换任务也不变）；env＝环境绑定（绝对路径、会话名等）。
const (
	ParamOriginAI    = "ai"
	ParamOriginFixed = "fixed"
	ParamOriginEnv   = "env"

	// JSONFlowConfigKey jsonflow 原文挂在工作流入口节点的 config 里，界面可整份摊开核对。
	JSONFlowConfigKey = "jsonFlow"
	// JSONFlowPlanConfigKey AI 整理结论（哪些步骤删了、哪些参数改由 AI 生成）。
	JSONFlowPlanConfigKey = "jsonFlowPlan"
	// FlowKindConfigKey 这条是录制式还是智能式，挂在入口节点 config，wfJSON 下发给界面。
	FlowKindConfigKey = "flowKind"

	FlowKindRecorded = "recorded"
	FlowKindSmart    = "smart"
)

// JSONFlowParam 一枚工具参数的来源判定。只有 key + origin 会进 jsonflow：
// 值已在 args 里，理由只是判定过程的解释文字，两者都不影响生成（用户 2026-11-09）。
type JSONFlowParam struct {
	Key    string `json:"key"`
	Origin string `json:"origin"` // ai | fixed | env
}

// ParamVerdict ClassifyParams 的内部判定结果，不进 jsonflow 原文。
// Reason 只用来给智能步骤拼运行时 hint（见 jsonflow_plan.go），Value 只用来做匹配。
type ParamVerdict struct {
	Key    string
	Origin string
	Value  string
	Reason string
}

// JSONFlowStep 与流水线骨架一一对应的一步。Seq 与 PipelineStep.Seq 相同。
// 只留调用序列与参数：label / round / text / result / 模型原文一律不产出。
type JSONFlowStep struct {
	Seq    int               `json:"seq"`
	Kind   string            `json:"kind"`
	Tool   string            `json:"tool,omitempty"`
	Args   map[string]string `json:"args,omitempty"`
	Params []JSONFlowParam   `json:"params,omitempty"` // 仅 tool 步骤
}

// JSONFlow 一次成功执行的最小结构化记录：只含生成工作流会读的字段。
type JSONFlow struct {
	Version  int            `json:"version"`
	TaskText string         `json:"taskText"`
	Steps    []JSONFlowStep `json:"steps"`
}

// BuildJSONFlow 从已整理好的流水线骨架造一份最小 jsonflow。
//
// in 里**只读 TaskText**：逐轮轨迹、节点运行、工具事件、最终答复、来源 run id
// 一律不采集、不落盘（用户 2026-11-09「能去的都去了」）。骨架决定 Steps 的形状
// （一一对应，seq 不改）；bp 为 nil 时只产出抬头（供诊断）。
func BuildJSONFlow(in TrajectoryInput, bp *PipelineBlueprint) *JSONFlow {
	f := &JSONFlow{Version: 1, TaskText: strings.TrimSpace(in.TaskText)}
	if bp == nil {
		return f
	}
	for _, s := range bp.Steps {
		js := JSONFlowStep{Seq: s.Seq, Kind: s.Kind, Tool: s.Tool, Args: s.Args}
		if s.Kind == StepKindTool {
			for _, v := range ClassifyParams(f.TaskText, s.Tool, s.Args) {
				js.Params = append(js.Params, JSONFlowParam{Key: v.Key, Origin: v.Origin})
			}
		}
		f.Steps = append(f.Steps, js)
	}
	return f
}

// ClassifyParams 确定性判断每枚工具参数「当初是不是模型根据用户提示词想出来的」。
//
// 判据刻意保守：只有参数值里真的出现了任务原文里的实词（≥2 字符的英文/数字词，
// 或 ≥2 字的中文片段）才标 ai。语法骨架、定位符、路径、会话名、开关一律不标，
// 否则智能流程会把「@e218」「--session xxx」也交给模型重写，动作反而跑不通。
// AI 整理器可以在此基础上推翻/补充，见 jsonflow_plan.go 的 ValidateFlowPlan。
// 返回的是内部判定结果：只有 Key / Origin 会落进 jsonflow（见 BuildJSONFlow）。
func ClassifyParams(taskText, tool string, args map[string]string) []ParamVerdict {
	tokens := taskTokens(taskText)
	keys := make([]string, 0, len(args))
	for k := range args {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]ParamVerdict, 0, len(keys))
	for _, k := range keys {
		v := args[k]
		p := ParamVerdict{Key: k, Value: truncateText(v, 400), Origin: ParamOriginFixed,
			Reason: "固定语法 / 模板，换任务不变"}
		low := strings.ToLower(k)
		switch {
		case isEnvParamKey(low):
			p.Origin, p.Reason = ParamOriginEnv, "环境绑定（路径 / 会话 / 工作目录），换任务不该重写"
		case strings.TrimSpace(v) == "":
			p.Reason = "空值"
		case containsTaskToken(v, tokens):
			p.Origin = ParamOriginAI
			p.Reason = "值里含原任务关键词，当初由模型按提示词生成；换任务需重新生成"
		case isActionCommand(tool, low, v):
			p.Origin = ParamOriginAI
			p.Reason = "这是承载用户目标（站点 / 关键词 / 搜索词）的动作命令，换任务需按新目标重写"
		}
		out = append(out, p)
	}
	return out
}

func isEnvParamKey(low string) bool {
	for _, s := range []string{"path", "dir", "cwd", "session", "workdir", "work_root", "timeout", "uploads"} {
		if strings.Contains(low, s) {
			return true
		}
	}
	return false
}

// isActionCommand 认「动作命令」类参数：整条命令里含打开/搜索/填词/点击等动作，
// 且带 URL 或引号内容。这类值即使没命中任务关键词，也往往是 AI 拼出来的目标串。
func isActionCommand(tool, key, value string) bool {
	if !strings.Contains(key, "command") && !strings.Contains(key, "cmd") &&
		!strings.Contains(key, "script") && !strings.Contains(key, "text") {
		return false
	}
	low := strings.ToLower(value)
	for _, act := range []string{"open ", "fill ", "click ", "press ", "navigate", "search", "goto", "type "} {
		if strings.Contains(low, act) {
			return true
		}
	}
	return false
}

var taskTokenRe = regexp.MustCompile(`[A-Za-z0-9][A-Za-z0-9_-]{1,}|[\x{4e00}-\x{9fa5}]{2,}`)

// taskStopWords 任务里的动词/虚词不算「由提示词生成的目标值」。
var taskStopWords = map[string]bool{
	"打开": true, "搜索": true, "帮我": true, "一下": true, "相关": true, "工作": true,
	"任务": true, "进行": true, "查看": true, "使用": true, "执行": true, "页面": true,
	"然后": true, "并且": true, "以及": true, "这个": true, "那个": true, "需要": true,
	"the": true, "and": true, "for": true, "with": true, "open": true, "search": true,
	"please": true, "then": true, "find": true, "page": true, "www": true, "com": true,
	"http": true, "https": true,
}

// taskTokens 抽任务原文里的实词；中文长串再切成 2 字片段，才能对上命令里的关键词。
func taskTokens(task string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, 12)
	for _, m := range taskTokenRe.FindAllString(task, -1) {
		s := strings.ToLower(strings.TrimSpace(m))
		if len(s) < 2 || taskStopWords[s] || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
		// 中文串补 2 字滑窗：任务写「java相关工作」，命令里是 "Java"，靠整串也能命中。
		if isChinese(s) {
			for i := 0; i+2 <= len([]rune(s)); i++ {
				r := []rune(s)[i : i+2]
				pair := string(r)
				if !taskStopWords[pair] && !seen[pair] {
					seen[pair] = true
					out = append(out, pair)
				}
			}
		}
	}
	return out
}

func isChinese(s string) bool {
	for _, r := range s {
		if r >= 0x4e00 && r <= 0x9fa5 {
			return true
		}
	}
	return false
}

func containsTaskToken(value string, tokens []string) bool {
	low := strings.ToLower(value)
	for _, t := range tokens {
		if len(t) >= 2 && strings.Contains(low, t) {
			return true
		}
	}
	return false
}

// JSONFlowJSON 给 AI 与界面看的完整 JSON（原文，不截断字段）。
func JSONFlowJSON(f *JSONFlow) string {
	if f == nil {
		return "{}"
	}
	b, err := json.Marshal(f)
	if err != nil {
		return "{}"
	}
	return string(b)
}

// JSONFlowSummary 给提示词与画布用的紧凑版。jsonflow 现在本身就是最小集
// （只有 taskText + steps 的调用序列与参数来源），不必再逐字段截短：
// 整份原文一字不改地给出，AI 才能按 seq 引用确切步骤与参数。
func JSONFlowSummary(f *JSONFlow) string {
	return JSONFlowJSON(f)
}

// FlowConfig 落进 graph_json 的 jsonflow：最小结构化原文，不含推理、答复、统计与工具返回，
// 每次列表读取都要解析的画布里不会塞进几万字轨迹（与「附件正文不落工作流」同一条纪律）。
func FlowConfig(f *JSONFlow) map[string]any {
	if f == nil {
		return map[string]any{}
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(JSONFlowSummary(f)), &m); err != nil {
		return map[string]any{}
	}
	return m
}

// FlowKindOf 读入口节点上记的流程类型；老行没有这一格一律按录制式处理（向后兼容）。
func FlowKindOf(g WorkflowGraph) string {
	for _, n := range g.Nodes {
		if v, ok := n.Config[FlowKindConfigKey].(string); ok && v != "" {
			return v
		}
	}
	return FlowKindRecorded
}
