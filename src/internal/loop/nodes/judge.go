package nodes

import (
	"encoding/json"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// JudgeExecutor 判定节点：在独立临时会话上跑单次模型评估，产出 pass/score/issues。
// 不污染主会话上下文；每个 eval 调用会计入 ctx.Calls。
type JudgeExecutor struct{}

func (e *JudgeExecutor) Type() string { return loopdao.LoopNodeJudge }

func (e *JudgeExecutor) Execute(ctx *NodeContext) (string, string, error) {
	return e.runEval(ctx, "judge")
}

func (e *JudgeExecutor) runEval(ctx *NodeContext, phase string) (string, string, error) {
	last := ctx.LastOutputVal()

	// 构造独立 eval LoopSession。
	evalID := "eval-" + ctx.Run.ID + "-" + ctx.Node.ID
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

	// 注入本判定节点的配置覆盖（reflectPrompt/reflectModel），使判定阶段使用独立的提示词与模型。
	if nc, ok := evalLS.(nodeConfigurable); ok {
		nc.ApplyNodeOverride(NodeReflectOverride(ctx.Node, ctx.Req.Model))
	}

	// eval 也是一次模型调用。
	if ctx.Calls != nil {
		*ctx.Calls++
	}

	// 详细日志：记录 eval 评估「提交给 LLM 的参数」（独立评估会话 + 判定提示）与「返回参数」。
	if exp, ok := evalLS.(lastRequestExposer); ok {
		req := exp.LastRequest()
		logModelSubmit(phase, ctx.Node, ctx.Run, judgePrompt(last), req)
		// 记录判定节点提交给 LLM 的请求详情
		if req != nil && ctx.NodeRun != nil {
			ctx.NodeRun.RequestJSON = req.ToJSON().JSON()
		}
	}
	resp, err := evalLS.ModelStep(judgePrompt(last))
	logModelReturn(phase, ctx.Node, ctx.Run, resp, err)
	if err != nil {
		ctx.MarkError(err.Error())
		return "", "error", nil
	}

	j := parseJudgment("")
	if resp != nil {
		j = parseJudgment(resp.Content)
	}
	// 应用节点通过阈值（passScore）：>0 时，模型虽判 pass 但分数不达标仍按不通过处理，
	// 从而驱动 branch 的 fail 分支回环重生成。0 表示不启用阈值（完全听模型的判定）——
	// 默认模板 seeds 出的判定节点即为 0，因此本改动对既有一切行为零影响。
	applyPassScore(ctx.Node, j)
	ctx.SetLastJudge(j)
	// 详细日志：记录 judge/validate 判定结果（pass/score/issues），供排查分支回环为何触发。
	logJudgeReturn(ctx.Node, ctx.Run, phase, j, nil)

	b, _ := json.Marshal(j)
	ctx.NodeRun.JudgeJSON = string(b)
	ctx.NodeRun.Output = last
	// 记录判定节点模型返回的完整响应详情
	if resp != nil && ctx.NodeRun != nil {
		ctx.NodeRun.ResponseJSON = resp.ToJSON().JSON()
	}
	ctx.MarkDone(last)
	return last, "passed", nil
}
