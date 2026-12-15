package workflow

import "context"

// 聊天录入节点本轮写进来的新需求，经 context 从 HTTP 层贯穿到执行体。
//
// 为什么不塞进 Workflow 落库：那句是「这一轮用户想做什么」，不是流程定义；写进 workflow_defs
// 会让「点一次运行」把流程本身改掉，下一次点「立即运行」就变成了上一次的新需求。
// 与 RunProgress 同一条 ctx 通道，自动触发（没有录入）拿到空串＝按默认内容重放。
type runInputKey struct{}

func withRunInput(ctx context.Context, input string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, runInputKey{}, input)
}

// RunInputFrom 取本轮录入文本；没录入返回空串。
func RunInputFrom(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(runInputKey{}).(string)
	return v
}
