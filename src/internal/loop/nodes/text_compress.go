package nodes

import (
	"errors"
	"strings"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
)

// newNodeEvalSession 起一个「本节点自己用」的一次性评估会话，并套上节点级模型/提示词覆盖。
//
// 为什么单独一手：调 LLM 的节点里，有几个要在**同一次执行**里先用这个会话拿压缩口径
// （CompactionEffective 的回显只有配置层算得出，见 compress_config.go 那句「第二份判据」），
// 再把文本交给它压。一把梭的那一手拿不到会话，逼着调用方要么不起会话、要么起两个
// （第二个会话 = 白烧一次上下文组装）。
func newNodeEvalSession(ctx *NodeContext, evalID string) (agentsvc.LoopSession, error) {
	// 桩/试跑路径没注入会话工厂时如实报错，而不是 nil 函数一调就 panic：调用方（压缩入口）
	// 把「压不了」当成没发生，画布语义不该被一次护栏调用打死。
	if ctx == nil || ctx.NewEvalSession == nil {
		return nil, errors.New("压缩评估会话不可用：本节点未注入会话工厂")
	}
	evalReq := &agentsvc.AgentRequest{
		Worker:  ctx.Host,
		Session: ctx.Req.Session,
		Model:   ctx.Req.Model,
		Mode:    ctx.Req.Mode,
		Stream:  false,
	}
	ls, err := ctx.NewEvalSession(evalReq, evalListener(ctx), evalID)
	if err != nil {
		return nil, err
	}
	if nc, configurable := ls.(nodeConfigurable); configurable {
		nc.ApplyNodeOverride(NodeModelOverride(ctx.Node, ctx.Req.Model))
	}
	return ls, nil
}

// promptOnce 把提示词交给**已有**的会话跑一次，返回（正文, 是否真来自模型, error）。
//
// 三条返回口径：
//   - 真来自模型：第一条是模型正文（已 trim）；
//   - 模型没吐正文：第一条是 fallback、第二条 false（回退口径由调用方定，本函数不替它决定）；
//   - 报错：调用方未对内容通道做任何改写。
//
// recordRequest 决定这一次要不要占 node_run.request_json：
// 一个 node_run 只有一份 request_json，它该回答「本节点提交给模型的那一次吃了什么」，
// 而不是被顺手压了一份文本的那次调用盖掉。判定/摘要这类节点的请求是在调用**之前**记录的
// （那时 LastRequest 还是空的），压缩那一次若照写不误，面板上看到的就是错的那一份。
// 两种情况下日志都照记：排查「压缩为什么没压」时同样要看提交了什么参数。
func promptOnce(ctx *NodeContext, ls agentsvc.LoopSession, phase, prompt, fallback string, recordRequest bool) (string, bool, error) {
	// 这一次模型调用真实花了钱，必须计入 run 级次数——否则节点自称没调模型。
	if ctx.Calls != nil {
		*ctx.Calls++
	}
	resp, err := ls.ModelStep(prompt)
	logModelReturn(phase, ctx.Node, ctx.Run, resp, err)
	if exp, exposed := ls.(lastRequestExposer); exposed {
		req := exp.LastRequest()
		logModelSubmit(phase, ctx.Node, ctx.Run, prompt, req)
		if req != nil && ctx.NodeRun != nil && recordRequest {
			ctx.NodeRun.RequestJSON = req.ToJSON().JSON()
		}
	}
	if err != nil {
		return "", false, err
	}
	if resp == nil || strings.TrimSpace(resp.Content) == "" {
		return fallback, false, nil
	}
	return strings.TrimSpace(resp.Content), true, nil
}
