package services

import (
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
)

// nowMs 当前毫秒时间戳（与 dao 包同义的实现，services 包内独立定义）。
func nowMs() int64 { return time.Now().UnixMilli() }

// cancelListener 把取消信号（channel 关闭）转成 AgentListener，供 agent loop 感知中止。
type cancelListener struct {
	ch     chan struct{}
	cancel bool
}

func (l *cancelListener) OnEvent(agentsvc.AgentEvent) {}

func (l *cancelListener) Cancelled() bool {
	if l.cancel {
		return true
	}
	select {
	case <-l.ch:
		l.cancel = true
		return true
	default:
		return false
	}
}

// newCancelListener 构造感知取消信道的监听器。
func newCancelListener(ch chan struct{}) agentsvc.AgentListener {
	return &cancelListener{ch: ch}
}
