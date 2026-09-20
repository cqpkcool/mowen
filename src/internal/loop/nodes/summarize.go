package nodes

import (
	"encoding/json"
	"strconv"
	"strings"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// SummarizeExecutor 观察摘要节点：把上游那份又长又杂的产出压成短结论，再交给下游模型。
//
// 服务两类失效模式（docs/8种ai agent架构.md）：
//   - ReAct §工程要点「工具返回值截断或摘要后再入上下文，避免单次返回撑爆窗口」；
//   - Peer §工程要点「讨论历史做滚动摘要，否则后期每个 Agent 的上下文都是满的」。
//
// mode=once 压本份产出；mode=rolling 把本份产出并入 run 级摘要（跨轮回环越滚越精炼，
// 而不是每轮重读全文）。上游产出本来就不长时零成本透传，不浪费一次调用。
type SummarizeExecutor struct{}

// Type 节点类型。
func (e *SummarizeExecutor) Type() string { return loopdao.LoopNodeSummarize }

// summarizeWorkConfig summarize 节点的 workConfig。
type summarizeWorkConfig struct {
	// Mode once（默认）/ rolling。
	Mode string `json:"mode"`
	// MaxChars 摘要目标长度上限（字符）。
	MaxChars int `json:"maxChars"`
	// Focus 摘要口径（只保留与什么有关的信息），可空。
	Focus string `json:"focus"`
}

const (
	// summarizeRollingMode 滚动摘要模式取值。
	summarizeRollingMode = "rolling"
	// defaultSummarizeChars 摘要目标长度。
	defaultSummarizeChars = 800
	// summarizeSkipChars 上游产出不超过这个长度就没必要花一次调用去压缩。
	summarizeSkipChars = 1200
)

func summarizeCfg(n *loopdao.LoopNode) summarizeWorkConfig {
	c := summarizeWorkConfig{MaxChars: defaultSummarizeChars}
	if n == nil || strings.TrimSpace(n.WorkConfigJSON) == "" {
		return c
	}
	_ = json.Unmarshal([]byte(n.WorkConfigJSON), &c)
	if c.MaxChars <= 0 {
		c.MaxChars = defaultSummarizeChars
	}
	return c
}

func (e *SummarizeExecutor) Execute(ctx *NodeContext) (string, string, error) {
	last := ctx.LastOutputVal()
	cfg := summarizeCfg(ctx.Node)
	if strings.TrimSpace(last) == "" {
		ctx.MarkDone(last)
		return last, "passed", nil
	}
	// 已经够短：透传，不烧调用。
	if len([]rune(last)) <= summarizeSkipChars && cfg.Mode != summarizeRollingMode {
		ctx.MarkDone(last)
		return last, "passed", nil
	}

	prompt := summarizePrompt(last, ctx.Dialog.digest(), cfg)
	evalID := "sum-" + ctx.Run.ID + "-" + ctx.Node.ID
	evalReq := &agentsvc.AgentRequest{
		Worker:  ctx.Host,
		Session: ctx.Req.Session,
		Model:   ctx.Req.Model,
		Mode:    ctx.Req.Mode,
		Stream:  false,
	}
	ls, err := ctx.NewEvalSession(evalReq, agentsvc.NOOP, evalID)
	if err != nil {
		ctx.MarkError(err.Error())
		return "", "error", nil
	}
	defer ls.Close()
	if nc, ok := ls.(nodeConfigurable); ok {
		nc.ApplyNodeOverride(NodeModelOverride(ctx.Node, ctx.Req.Model))
	}
	if ctx.Calls != nil {
		*ctx.Calls++
	}
	resp, err := ls.ModelStep(prompt)
	logModelReturn("summarize", ctx.Node, ctx.Run, resp, err)
	if exp, ok := ls.(lastRequestExposer); ok {
		req := exp.LastRequest()
		logModelSubmit("summarize", ctx.Node, ctx.Run, prompt, req)
		if req != nil && ctx.NodeRun != nil {
			ctx.NodeRun.RequestJSON = req.ToJSON().JSON()
		}
	}
	if err != nil {
		ctx.MarkError(err.Error())
		return "", "error", nil
	}
	if resp == nil || strings.TrimSpace(resp.Content) == "" {
		// 摘要失败不该把整轮判死：回退成「硬截断的原文」，下游至少拿到部分信息。
		fallback := clip(last, cfg.MaxChars)
		ctx.Inject(fallback)
		ctx.SetLastOutput(fallback)
		ctx.MarkDone(fallback)
		return fallback, "passed", nil
	}

	out := strings.TrimSpace(resp.Content)
	if cfg.Mode == summarizeRollingMode {
		// 滚动模式：新摘要留在 run 级状态里，下一轮回环时它就是「既有摘要」。
		if d := ctx.Dialog; d != nil {
			d.Digest = out
		}
	}
	// 压缩的本意就是替换内容通道：lastOutput 换成摘要，原文不再往下传。
	ctx.SetLastOutput(out)
	ctx.Inject(out)
	if ctx.NodeRun != nil {
		ctx.NodeRun.Output = out
		b, _ := json.Marshal(map[string]any{
			"mode": cfg.Mode, "fromChars": len([]rune(last)), "toChars": len([]rune(out)),
			"raw": clip(resp.Content, 4000),
		})
		ctx.NodeRun.ResponseJSON = string(b)
	}
	ctx.MarkDone(out)
	return out, "passed", nil
}

// summarizePrompt 构造摘要 prompt。rolling 模式要求「在既有摘要上并入新内容」，
// 并保留事实/数字/文件路径/失败原因这类下游决策要用的硬信息。
func summarizePrompt(text, prevDigest string, cfg summarizeWorkConfig) string {
	var sb strings.Builder
	if cfg.Mode == summarizeRollingMode {
		sb.WriteString("把「既有摘要」与「新增内容」合并成一份更完整的摘要（不是续写，是重写为一份）。\n")
		sb.WriteString("保留全部仍然有效的事实、数字、路径、结论与失败原因；已被新内容推翻的旧结论要改掉。\n\n")
		if prevDigest != "" {
			sb.WriteString("既有摘要：\n" + prevDigest + "\n\n")
		}
	} else {
		sb.WriteString("把下面的内容压缩成要点摘要，保留事实、数字、路径与结论，去掉寒暄与过程性描述。\n\n")
	}
	if strings.TrimSpace(cfg.Focus) != "" {
		sb.WriteString("摘要口径：" + strings.TrimSpace(cfg.Focus) + "\n\n")
	}
	sb.WriteString("长度不超过 " + strconv.Itoa(cfg.MaxChars) + " 字。直接输出摘要正文，不要前后缀。\n\n")
	sb.WriteString("新增内容：\n" + text)
	return sb.String()
}
