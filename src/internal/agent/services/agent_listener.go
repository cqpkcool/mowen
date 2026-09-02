package services

// AgentListener agent 层契约：流式事件回调。非流式调用可传 NOOP。
//
// 对应 Java AgentListener。
type AgentListener interface {
	// OnEvent 收到一次事件。
	OnEvent(event AgentEvent)
	// Cancelled 用户是否已点「停止」。
	Cancelled() bool
}

// noopListener 空实现。
type noopListener struct{}

func (noopListener) OnEvent(AgentEvent) {}
func (noopListener) Cancelled() bool    { return false }

// NOOP 不做任何事的监听器。
var NOOP AgentListener = noopListener{}
