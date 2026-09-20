package nodes

import (
	"encoding/json"
	"strings"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// IntentExecutor 意图分流节点（Router 架构）：单次 LLM 调用把上游文本归类到有限个意图标签之一，
// 产出写入 lastJudge.Intent，供引擎按 branch_cond_json 的 intent 规则把不同意图路由到不同下游流程。
//
// 与 judge/validate 同范式：在独立 eval 会话上跑单次调用（不污染主会话上下文），自增 ctx.Calls；
// 绝不回写 lastOutput（下游各流程仍需完整原文，与被分类的意图标签解耦）。
//
// 意图标签集来自本节点 branch_cond_json.rules 中 type=="intent" 的规则 is 值（去重）——
// 分类域即路由域，二者由同一份配置驱动，避免「分类标签」与「分支条件」两处漂移。
type IntentExecutor struct{}

func (e *IntentExecutor) Type() string { return loopdao.LoopNodeIntent }

// intentLabels 从分支条件里收集本节点声明的全部意图标签（type=="intent" 的 is 值，按序去重）。
func intentLabels(condJSON string) []string {
	var c struct {
		Rules []struct {
			Type string `json:"type"`
			Is   string `json:"is"`
		} `json:"rules"`
	}
	_ = json.Unmarshal([]byte(condJSON), &c)
	seen := map[string]bool{}
	out := []string{}
	for _, r := range c.Rules {
		if r.Type != "intent" {
			continue
		}
		lbl := strings.TrimSpace(r.Is)
		if lbl == "" || seen[lbl] {
			continue
		}
		seen[lbl] = true
		out = append(out, lbl)
	}
	return out
}

// intentPrompt 构造意图分类 prompt：限定候选标签集，要求严格输出一行 JSON。
// extraInstruction 为节点级自定义分类口径（workSystemPrompt），可空。
func intentPrompt(labels []string, text, extraInstruction string) string {
	var sb strings.Builder
	if strings.TrimSpace(extraInstruction) != "" {
		sb.WriteString(strings.TrimSpace(extraInstruction) + "\n\n")
	}
	sb.WriteString("请把下面的「输入」归类到以下意图标签之一，只能选一个，严格只输出一行 JSON，不要解释：\n")
	sb.WriteString(`{"intent":"选中的标签"}` + "\n\n")
	sb.WriteString("可选意图标签：\n")
	for _, l := range labels {
		sb.WriteString("- " + l + "\n")
	}
	sb.WriteString("\n输入：\n" + text)
	return sb.String()
}

// parseIntent 解析模型输出的分类 JSON，取 intent 字段并归一到候选标签集。
// 容错：模型可能在标签外附加解释、大小写或首尾空格差异——先精确匹配，再退化到
// 「输出文本里包含哪个候选标签」的子串匹配；都不中则返回空串（视为未识别）。
func parseIntent(content string, labels []string) string {
	raw := strings.TrimSpace(content)
	// 优先解析 JSON 的 intent 字段。
	label := ""
	if s, e := strings.Index(raw, "{"), strings.LastIndex(raw, "}"); s >= 0 && e > s {
		var j struct {
			Intent string `json:"intent"`
		}
		if err := json.Unmarshal([]byte(raw[s:e+1]), &j); err == nil {
			label = strings.TrimSpace(j.Intent)
		}
	}
	if label == "" {
		label = raw
	}
	// 精确（忽略大小写）匹配候选集。
	for _, l := range labels {
		if strings.EqualFold(l, label) {
			return l
		}
	}
	// 子串兜底：模型输出「意图：bug_fix」之类带前后缀时，命中唯一包含的候选标签。
	for _, l := range labels {
		if l != "" && strings.Contains(strings.ToLower(label), strings.ToLower(l)) {
			return l
		}
	}
	return ""
}

// intentSource 取待分类文本。
//
// 画布入口紧跟 start 时，上游产出是 start 的调试预览「[system] …\n[user] …」——整段拿去分类，
// 600 字的系统提示词会抢走注意力（意图路由误判的主要来源）。故只取其中的 user 段；
// 该段是「已注入，不重复追加」占位时改回本次任务原文。其余情形（分类上游节点的产出）原样使用。
// 注意：本函数只影响送进分类 prompt 的内容，绝不改动 lastOutput（下游流程仍需完整原文）。
func intentSource(ctx *NodeContext) string {
	last := ctx.LastOutputVal()
	if i := strings.LastIndex(last, "\n[user] "); i >= 0 {
		body := strings.TrimSpace(last[i+len("\n[user] "):])
		if (body == "" || strings.HasPrefix(body, "(已注入")) && strings.TrimSpace(ctx.Task) != "" {
			return ctx.Task
		}
		return body
	}
	return last
}

func (e *IntentExecutor) Execute(ctx *NodeContext) (string, string, error) {
	last := ctx.LastOutputVal()

	labels := intentLabels(ctx.Node.BranchCondJSON)
	// 未声明任何意图规则：无可分类目标，透传上游文本、不消耗 LLM 调用（等价直连）。
	// 引擎侧因无 intent 规则命中而走 default/首条边。
	if len(labels) == 0 {
		ctx.MarkDone(last)
		return last, "passed", nil
	}

	// 独立 eval 会话，避免污染主会话上下文（与 judge/validate 一致）。
	evalID := "intent-" + ctx.Run.ID + "-" + ctx.Node.ID
	evalReq := &agentsvc.AgentRequest{
		Worker:  ctx.Host,
		Session: ctx.Req.Session,
		Model:   ctx.Req.Model,
		Mode:    ctx.Req.Mode,
		Stream:  false,
	}
	evalLS, err := ctx.NewEvalSession(evalReq, agentsvc.NOOP, evalID)
	if err != nil {
		ctx.MarkError(err.Error())
		return "", "error", nil
	}
	defer evalLS.Close()

	// 注入节点分类口径（workSystemPrompt 复用为自定义分类指令）。
	if nc, ok := evalLS.(nodeConfigurable); ok {
		nc.ApplyNodeOverride(NodeModelOverride(ctx.Node, ctx.Req.Model))
	}

	// 分类也是一次模型调用，计入上限。
	if ctx.Calls != nil {
		*ctx.Calls++
	}

	prompt := intentPrompt(labels, intentSource(ctx), ctx.Node.WorkSystemPrompt)
	resp, err := evalLS.ModelStep(prompt)
	logModelReturn("intent", ctx.Node, ctx.Run, resp, err)
	if err != nil {
		ctx.MarkError(err.Error())
		return "", "error", nil
	}
	if resp == nil {
		ctx.MarkError("意图分类返回空响应")
		return "", "error", nil
	}
	// 提交后落库真实请求（会话暴露上次请求时优先用它，与 model/judge 节点同法）。
	if exp, ok := evalLS.(lastRequestExposer); ok {
		req := exp.LastRequest()
		logModelSubmit("intent", ctx.Node, ctx.Run, prompt, req)
		if req != nil && ctx.NodeRun != nil {
			ctx.NodeRun.RequestJSON = req.ToJSON().JSON()
		}
	} else if ctx.NodeRun != nil {
		b, _ := json.Marshal(map[string]any{"prompt": prompt, "labels": labels})
		ctx.NodeRun.RequestJSON = string(b)
	}

	label := parseIntent(resp.Content, labels)
	// 产出：把意图标签写入判定通道（Pass 置 true，使无 intent 规则命中时 default/首条边兜底），
	// 不回写 lastOutput——下游各流程需要完整原文，分类结果只用于路由。
	ctx.SetLastJudge(&Judgment{Intent: label, Pass: true, Score: 100})
	if ctx.NodeRun != nil {
		b, _ := json.Marshal(map[string]any{"intent": label, "raw": resp.Content})
		ctx.NodeRun.JudgeJSON = string(b)
		ctx.NodeRun.ResponseJSON = resp.ToJSON().JSON()
		ctx.NodeRun.Output = last
	}
	logJudgeReturn(ctx.Node, ctx.Run, "intent", &Judgment{Intent: label, Pass: true}, nil)
	ctx.MarkDone(last)
	return last, "passed", nil
}
