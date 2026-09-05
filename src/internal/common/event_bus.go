package common

import (
	"sync"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// WebEventType SSE 推送事件类型，供前端区分该刷新哪块数据。
type WebEventType string

const (
	// EventStatus worker 状态圆点 / chatStatus 有变化。
	EventStatus WebEventType = "status"
	// EventReviewers 评审员列表（/api/ai/workers/:id/reviewers）有变化。
	EventReviewers WebEventType = "reviewers"
	// EventReviewerRuns 评审跑次（/api/ai/workers/:id/reviewer-runs）有变化。
	EventReviewerRuns WebEventType = "reviewer_runs"
	// EventSessionTasks 会话任务列表（/session-tasks）有变化。
	EventSessionTasks WebEventType = "session_tasks"
	// EventBackgroundTasks 后台任务列表有变化。
	EventBackgroundTasks WebEventType = "background_tasks"
	// EventReflections 员工反思图 / 运行记录有变化（图列表、节点、运行列表）。
	EventReflections WebEventType = "reflections"
	// EventAgentLoops worker 的 agent loop 画布（节点/连线/运行）有变化。
	EventAgentLoops WebEventType = "agent_loops"
	// EventRolePresets 角色预设（/api/ai/role-presets）有变化（创建/更新/删除）。
	EventRolePresets WebEventType = "role_presets"
)

// WebEvent 服务端主动推送给前端的事件。
// 由 WebEventBus 统一广播，StatusStreamHandler 消费后转成 SSE 帧。
// Payload 可选：非空时表示服务端已把最新数据一并推送，前端可直接用其刷新 UI，
// 无需再发 GET 请求拉取。
type WebEvent struct {
	Type      WebEventType `json:"type"`
	WorkerID  string       `json:"workerId"`
	SessionID string       `json:"sessionId,omitempty"`
	Payload   jsonx.Object `json:"payload,omitempty"`
}

// WebEventBus 服务端内部事件总线（生产-消费模型）。
//
// 用途：把「评审员/跑次/任务/后台任务」等数据变更通知转成事件，
// 由唯一 SSE 长连接（/status-stream）消费并即时推送给浏览器，从而替代前端定时轮询。
//
// 设计约束：
//  - 非阻塞发布：若订阅者处理慢，事件会被丢弃而不是阻塞生产者。
//  - 无持久化：只服务在线连接，页面刷新后由初始快照补齐中间态。
//  - 线程安全：Subscribe / Unsubscribe / Publish 均可并发调用。
type WebEventBus struct {
	mu   sync.RWMutex
	subs map[*WebEventSub]struct{}
}

type WebEventSub struct {
	Ch chan WebEvent
}

// NewWebEventBus 创建空总线。
func NewWebEventBus() *WebEventBus {
	return &WebEventBus{subs: make(map[*WebEventSub]struct{})}
}

// Subscribe 订阅事件。返回的 sub 必须通过 Unsubscribe 释放，否则泄漏 goroutine。
func (b *WebEventBus) Subscribe() *WebEventSub {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.subs == nil {
		b.subs = make(map[*WebEventSub]struct{})
	}
	sub := &WebEventSub{Ch: make(chan WebEvent, 64)}
	b.subs[sub] = struct{}{}
	return sub
}

// Unsubscribe 取消订阅并关闭通道。
func (b *WebEventBus) Unsubscribe(sub *WebEventSub) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.subs == nil {
		return
	}
	if _, ok := b.subs[sub]; ok {
		delete(b.subs, sub)
		close(sub.Ch)
	}
}

// Publish 发布事件。订阅者若来不及消费，事件被丢弃（logged once）。
func (b *WebEventBus) Publish(ev WebEvent) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if len(b.subs) == 0 {
		return
	}
	for sub := range b.subs {
		select {
		case sub.Ch <- ev:
		default:
			// 订阅者处理慢，丢弃事件保生产端。SSE 有初始快照兜底，丢失一帧可接受。
		}
	}
}
