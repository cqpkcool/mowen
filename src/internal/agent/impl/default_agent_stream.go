// Package impl agent 主循环实现。
//
// 一次 Run 覆盖「模型回复 → 工具执行 → 把工具结果回喂模型」的完整多轮过程，
// 直到模型不再请求工具、用户取消、判定打转，或达到最大轮数。
//
// 三条硬约束：
//  1. 绝不抛异常——任何失败都收敛成 success=false 的 *ChatResult，并派发 ERROR 事件；
//     SSE 通道必须始终收到 DONE 收尾，否则前端会一直转圈。
//  2. 先落库再调模型——用户消息在调用模型之前入库，模型挂掉也不会丢用户输入。
//  3. 截断不等于结束——finish_reason=length 时自动续写，参数被截断的工具调用直接丢弃并提示模型重来。
package impl

import (
	"sync"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/client/spi"
)

// callSync 非流式调用：补发一次 delta，保证前端渲染路径与流式一致。
func (a *DefaultAgent) callSync(client spi.ModelClient, cr *model.ChatRequest, out agentsvc.AgentListener) (*model.ChatResponse, error) {
	resp, err := client.Chat(cr)
	if err != nil {
		return nil, err
	}
	if resp.Reasoning != "" {
		out.OnEvent(agentsvc.Reasoning(resp.Reasoning))
	}
	if resp.Content != "" {
		out.OnEvent(agentsvc.Delta(resp.Content))
	}
	return resp, nil
}

// adapt 把 AgentListener 包裹成流式监听器。
func adapt(out agentsvc.AgentListener) spi.StreamListener {
	return agentStreamListener{out: out}
}

// agentStreamListener AgentListener → spi.StreamListener 适配器。
type agentStreamListener struct {
	out agentsvc.AgentListener
}

func (l agentStreamListener) OnContent(delta string) {
	if delta != "" {
		l.out.OnEvent(agentsvc.Delta(delta))
	}
}

func (l agentStreamListener) OnReasoning(delta string) {
	if delta != "" {
		l.out.OnEvent(agentsvc.Reasoning(delta))
	}
}

func (l agentStreamListener) OnToolCallDelta(index int, snapshot model.ToolCall) {
	l.out.OnEvent(agentsvc.Of(agentsvc.TOOL_DELTA,
		"index", index, "id", snapshot.ID, "name", snapshot.Name, "arguments", snapshot.Arguments))
}

func (l agentStreamListener) Cancelled() bool {
	return l.out.Cancelled()
}

// firstTokenTimer 流式首 token 计时器：包裹真实 listener，记录首个内容分片相对请求发起的延迟。
type firstTokenTimer struct {
	delegate     spi.StreamListener
	base         time.Time
	mu           sync.Mutex
	firstTokenMs int64
}

func newFirstTokenTimer(delegate spi.StreamListener) *firstTokenTimer {
	if delegate == nil {
		delegate = spi.NopStreamListener{}
	}
	return &firstTokenTimer{delegate: delegate, base: time.Now(), firstTokenMs: -1}
}

func (f *firstTokenTimer) mark() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.firstTokenMs < 0 {
		f.firstTokenMs = time.Since(f.base).Milliseconds()
	}
}

func (f *firstTokenTimer) OnContent(delta string) {
	f.mark()
	f.delegate.OnContent(delta)
}

func (f *firstTokenTimer) OnReasoning(delta string) {
	f.mark()
	f.delegate.OnReasoning(delta)
}

func (f *firstTokenTimer) OnToolCallDelta(index int, snapshot model.ToolCall) {
	f.mark()
	f.delegate.OnToolCallDelta(index, snapshot)
}

func (f *firstTokenTimer) Cancelled() bool {
	return f.delegate.Cancelled()
}

// FirstTokenMs 零引用但不删：它是 firstTokenMs 字段的唯一读者，删了方法就把
// 「测了首 token 延迟」变成纯写丢弃。要动它得连计时意图一起判，见 docs/project-function-map.md。
func (f *firstTokenTimer) FirstTokenMs() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.firstTokenMs
}

// ------------------------------------------------------------ 内部
