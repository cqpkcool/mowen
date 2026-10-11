package nodes

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// PlanExecutor 计划节点（架构 2 Plan-and-Execute 的队列驱动器）。
//
// 每次被走到时做三件事：
//  1. 结账——若已有队列且存在「进行中」的步骤，说明上游执行节点刚把它做完，
//     把上游产出记为该步结果并推进游标（进度从此是引擎里的事实，不再靠模型自己数）；
//  2. 取步——mode=generate/replan 时调一次 LLM 产出/修订步骤，mode=queue 时零调用直接取下一步；
//  3. 投递——把「当前该做第几步 + 完整清单」Inject 给下游 model 节点。
//
// 为什么要 Inject：model 节点只在首轮注入 task，之后传空串（见 nodes/model.go），
// 所以规划节点若只写 lastOutput，下游模型一个字都看不到——这正是旧 plan-execute 模板
// 「规划完就失忆、每轮从头重做」的根因。
type PlanExecutor struct{}

// Type 节点类型。
func (e *PlanExecutor) Type() string { return loopdao.LoopNodePlan }

// planWorkConfig plan 节点的 workConfig。
type planWorkConfig struct {
	// Mode generate（首次产出计划）/ queue（只取下一步，不调模型）/ replan（每轮回环都修订剩余计划）/
	// 空 = auto：队列空时 generate，之后按 queue。
	Mode string `json:"mode"`
	// MaxSteps 步骤数上限（文档 §2 工程要点：计划要可枚举、可核对）。
	MaxSteps int `json:"maxSteps"`
}

const (
	planModeGenerate = "generate"
	planModeQueue    = "queue"
	planModeReplan   = "replan"
)

// defaultMaxPlanSteps 默认步骤数上限。
const defaultMaxPlanSteps = 8

func planCfg(n *loopdao.LoopNode) planWorkConfig {
	c := planWorkConfig{MaxSteps: defaultMaxPlanSteps}
	if n == nil || strings.TrimSpace(n.WorkConfigJSON) == "" {
		return c
	}
	_ = json.Unmarshal([]byte(n.WorkConfigJSON), &c)
	if c.MaxSteps <= 0 {
		c.MaxSteps = defaultMaxPlanSteps
	}
	return c
}

func (e *PlanExecutor) Execute(ctx *NodeContext) (string, string, error) {
	last := ctx.LastOutputVal()
	p := ctx.Plan
	if p == nil {
		p = NewPlanState()
		ctx.Plan = p
	}
	cfg := planCfg(ctx.Node)

	// 1) 结账：回环再次进入本节点时，上游刚做完的就是「上一步」。
	if len(p.Steps) > 0 && p.Pending() != nil {
		p.Advance(last)
	}

	// 2) 决定本次是否要调模型产出/修订计划。
	mode := strings.TrimSpace(cfg.Mode)
	if mode == "" {
		mode = planModeAuto(p)
	}
	if mode == planModeGenerate || mode == planModeReplan {
		if out, finish, ok := e.buildSteps(ctx, p, mode, last); !ok {
			return out, finish, nil
		}
	}

	// 3) 投递当前进度。
	out := renderPlan(p)
	if out == "" {
		// 队列还没建立（mode=queue 而从未规划出步骤）时没有进度可投递。此时**必须原样透传**：
		// 把空串写进内容通道，end 节点就会拿空串当最终答案，上游产出被这个节点静默吞掉。
		// 与 repl / summarize 的跳过同一口径——没做事的节点不动 lastOutput。
		out = last
	} else {
		ctx.SetLastOutput(out)
		ctx.Inject(out)
	}
	if ctx.NodeRun != nil {
		// 合并而不是整格覆盖：buildSteps 那一侧已经把「本轮压没压这份流程数据」的读数写进来了，
		// 直接赋值会把压缩小节抹掉（steps/cursor/replans 三个键本来也没人和别人抢）。
		mergeNodeRunResponse(ctx, jsonx.NewObject().
			Put("steps", p.Steps).Put("cursor", p.Cursor).Put("replans", p.Replans))
		ctx.NodeRun.Output = out
	}
	ctx.MarkDone(out)
	return out, "passed", nil
}

// planModeAuto auto 模式：还没队列 → 生成；已有队列 → 纯取下一步（零调用）。
func planModeAuto(p *PlanState) string {
	if len(p.Steps) == 0 {
		return planModeGenerate
	}
	return planModeQueue
}

// buildSteps 用一次 LLM 调用产出（或修订）步骤队列。返回 (输出, finish, 是否成功)。
func (e *PlanExecutor) buildSteps(ctx *NodeContext, p *PlanState, mode, last string) (string, string, bool) {
	evalID := "plan-" + ctx.Run.ID + "-" + ctx.Node.ID
	evalReq := &agentsvc.AgentRequest{
		Worker:  ctx.Host,
		Session: ctx.Req.Session,
		Model:   ctx.Req.Model,
		Mode:    ctx.Req.Mode,
		Stream:  false,
	}
	ls, err := ctx.NewEvalSession(evalReq, evalListener(ctx), evalID)
	if err != nil {
		ctx.MarkError(err.Error())
		return "", "error", false
	}
	defer ls.Close()
	if nc, ok := ls.(nodeConfigurable); ok {
		nc.ApplyNodeOverride(NodeModelOverride(ctx.Node, ctx.Req.Model))
	}

	// 压缩入口（画布上点本节点图标开的那一格）。
	//
	// 会话必须先建、提示词后拼：口径要交给**真正跑这一次调用**的那条会话，而「要不要压、压到多少」
	// 的生效参数只有它回显得出来（见 compress_config.go 那句「第二份判据」）。
	// 压的是「已经做完的那段现场」（last）——计划节点要看的正是它，而队列越往后那份现场越大。
	tr := newNodeCompactionTrace(ctx)
	defer tr.record(ctx)
	tr.attach(ls)
	prompt := planPrompt(mode, ctx.Task, tr.flow(ctx, "plan-compact", last), p, planCfg(ctx.Node).MaxSteps)

	if ctx.Calls != nil {
		*ctx.Calls++
	}
	resp, err := ls.ModelStep(prompt)
	logModelReturn("plan", ctx.Node, ctx.Run, resp, err)
	if exp, ok := ls.(lastRequestExposer); ok {
		req := exp.LastRequest()
		logModelSubmit("plan", ctx.Node, ctx.Run, prompt, req)
		if req != nil && ctx.NodeRun != nil {
			ctx.NodeRun.RequestJSON = req.ToJSON().JSON()
		}
	}
	if err != nil {
		ctx.MarkError(err.Error())
		return "", "error", false
	}
	if resp == nil || strings.TrimSpace(resp.Content) == "" {
		ctx.MarkError("计划节点返回空内容")
		return "", "error", false
	}
	steps := parsePlanSteps(resp.Content, planCfg(ctx.Node).MaxSteps)
	if len(steps) == 0 {
		ctx.MarkError("计划节点输出无法解析为步骤清单")
		return "", "error", false
	}
	if mode == planModeReplan {
		p.NoteReplan()
	}
	p.SetSteps(steps)
	if ctx.NodeRun != nil {
		ctx.NodeRun.ResponseJSON = jsonField(ctx.NodeRun.ResponseJSON, "raw", resp.Content)
	}
	return "", "", true
}

// jsonField 往既有 JSON 对象里合并一个字段（解析失败则以 {} 为底）。
func jsonField(raw, key string, val any) string {
	obj := map[string]any{}
	if strings.TrimSpace(raw) != "" {
		_ = json.Unmarshal([]byte(raw), &obj)
	}
	obj[key] = val
	b, _ := json.Marshal(obj)
	return string(b)
}

// planPrompt 构造计划 prompt。replan 模式额外带上已完成步骤与其产出，
// 并明确要求「只修订剩余步骤、不要重做已完成的」——文档 §2 的 Replanner 语义。
func planPrompt(mode, task, last string, p *PlanState, maxSteps int) string {
	var sb strings.Builder
	if strings.TrimSpace(mode) == planModeReplan {
		sb.WriteString("你是重规划者（Replanner）。已完成的步骤不得重做，请只修订剩余步骤。\n\n")
	} else {
		sb.WriteString("你是规划者（Planner）。请把目标拆成可逐步执行的有序步骤清单。\n\n")
	}
	sb.WriteString("严格只输出一行 JSON，不要解释、不要 Markdown：\n")
	sb.WriteString(`{"steps":[{"title":"一句话动作","detail":"完成标准/产出物"}]}` + "\n")
	sb.WriteString("步骤数不超过 " + strconv.Itoa(maxSteps) + " 条；每条都要可验证（做完的标志是什么）。\n\n")
	if strings.TrimSpace(task) != "" {
		sb.WriteString("目标：\n" + clip(task, 2000) + "\n\n")
	}
	if done := renderDone(p); done != "" {
		sb.WriteString("已完成步骤（含产出摘要）：\n" + done + "\n")
	}
	if strings.TrimSpace(last) != "" {
		sb.WriteString("上一步刚产出的结果：\n" + clip(last, 2000) + "\n")
	}
	return sb.String()
}

// renderDone 已完成步骤 + 其产出摘要（供重规划与进度回看）。
func renderDone(p *PlanState) string {
	if p == nil {
		return ""
	}
	var sb strings.Builder
	for i, s := range p.Steps {
		if !s.Done && i >= p.Cursor {
			continue
		}
		sb.WriteString("- 第" + strconv.Itoa(i+1) + "步 " + s.Title)
		if s.Result != "" {
			sb.WriteString(" → " + strings.ReplaceAll(clip(s.Result, 200), "\n", " "))
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

// renderPlan 渲染交给下游执行节点的文本。
func renderPlan(p *PlanState) string {
	if p == nil {
		return ""
	}
	if cur := p.Pending(); cur != nil {
		head := "现在执行第 " + strconv.Itoa(p.Cursor+1) + "/" + strconv.Itoa(len(p.Steps)) +
			" 步：" + cur.Title
		if cur.Detail != "" {
			head += "\n该步的完成标准：" + cur.Detail
		}
		return head + "\n\n" + p.Render(true)
	}
	if len(p.Steps) == 0 {
		return ""
	}
	return "全部 " + strconv.Itoa(len(p.Steps)) + " 个步骤已执行完毕，请汇总产出。\n\n" + p.Render(true)
}

// numberedLine 匹配「1. / 1) / - / * / 步骤1：」等常见步骤行写法。
var numberedLine = regexp.MustCompile(`^\s*(?:\d+[.、)]|[-*•]\s*|步骤\s*\d*\s*[:：])?\s*(.+)$`)

// parsePlanSteps 解析模型给出的步骤清单。
//
// 容错是必需的而非锦上添花：模型经常无视「只输出 JSON」，改写成 Markdown 有序列表。
// 先试 JSON（对象数组 / 字符串数组两种 shape），失败再按行解析。
func parsePlanSteps(text string, max int) []PlanStep {
	s := strings.TrimSpace(text)
	if i, j := strings.Index(s, "{"), strings.LastIndex(s, "}"); i >= 0 && j > i {
		var obj struct {
			Steps []any `json:"steps"`
		}
		if err := json.Unmarshal([]byte(s[i:j+1]), &obj); err == nil && len(obj.Steps) > 0 {
			return normalizeSteps(obj.Steps, max)
		}
	}
	if i, j := strings.Index(s, "["), strings.LastIndex(s, "]"); i >= 0 && j > i {
		var arr []any
		if err := json.Unmarshal([]byte(s[i:j+1]), &arr); err == nil && len(arr) > 0 {
			return normalizeSteps(arr, max)
		}
	}
	var out []PlanStep
	for _, line := range strings.Split(s, "\n") {
		m := numberedLine.FindStringSubmatch(line)
		if m == nil {
			continue
		}
		t := strings.TrimSpace(m[1])
		if t == "" || strings.HasPrefix(t, "{") || strings.HasPrefix(t, "```") {
			continue
		}
		out = append(out, PlanStep{Title: clip(t, 120)})
		if max > 0 && len(out) >= max {
			break
		}
	}
	return out
}

// normalizeSteps 把 JSON 里的 steps 元素（对象或裸字符串）统一成 PlanStep。
func normalizeSteps(raw []any, max int) []PlanStep {
	var out []PlanStep
	for _, it := range raw {
		var st PlanStep
		switch v := it.(type) {
		case string:
			st.Title = strings.TrimSpace(v)
		case map[string]any:
			st.Title = strings.TrimSpace(anyStr(v["title"]))
			if st.Title == "" {
				st.Title = strings.TrimSpace(anyStr(v["name"]))
			}
			if st.Title == "" {
				st.Title = strings.TrimSpace(anyStr(v["step"]))
			}
			st.Detail = strings.TrimSpace(anyStr(v["detail"]))
		}
		if st.Title == "" {
			continue
		}
		out = append(out, PlanStep{Title: clip(st.Title, 120), Detail: clip(st.Detail, 300)})
		if max > 0 && len(out) >= max {
			break
		}
	}
	return out
}

// anyStr 宽松取字符串（非字符串按 JSON 文本化）。
func anyStr(v any) string {
	switch s := v.(type) {
	case nil:
		return ""
	case string:
		return s
	default:
		b, _ := json.Marshal(s)
		return string(b)
	}
}
