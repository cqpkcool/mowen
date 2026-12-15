package common

import (
	"sync"
	"sync/atomic"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// WebEventType SSE 推送事件类型，供前端区分该刷新哪块数据。
type WebEventType string

const (
	// EventStatus worker 状态圆点 / chatStatus 有变化。
	EventStatus WebEventType = "status"
	// EventSessionTasks 会话任务列表（/session-tasks）有变化。
	EventSessionTasks WebEventType = "session_tasks"
	// EventBackgroundTasks 后台任务列表有变化。
	EventBackgroundTasks WebEventType = "background_tasks"
	// EventAgentLoops worker 的 agent loop 画布（节点/连线/运行）有变化。
	EventAgentLoops WebEventType = "agent_loops"
	// EventSessionMessages 某会话的消息/执行轨迹有变化（chat_log 追加了新行）。
	//
	// 为什么需要它：内容流（/chat/stream）是**客户端发起**的订阅，服务端空闲时那条连接会自己收尾。
	// 于是「没有客户端生产者」的运行（微信自动回复、异步画布运行）跑完也没人通知浏览器，
	// 前端只能等用户手动点 worker 刷新（重新拉历史）才看得到回复。
	// 本事件就是给这类运行的通告口：前端收到后重新拉一次该会话历史。
	EventSessionMessages WebEventType = "session_messages"
	// EventRolePresets 角色预设（/api/ai/role-presets）有变化（创建/更新/删除）。
	EventRolePresets WebEventType = "role_presets"
	// EventGroupChat 群聊账本有新行 / 轮次状态有变化（payload 带 groupId）。
	// 与 EventSessionMessages 同一用途：群发言是服务端发起的异步运行，没有客户端内容流，
	// 靠这一事件让打开着群聊面板的浏览器即时重拉账本。
	EventGroupChat WebEventType = "group_chat"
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
// 用途：把「跑次/任务/后台任务」等数据变更通知转成事件，
// 由唯一 SSE 长连接（/status-stream）消费并即时推送给浏览器，从而替代前端定时轮询。
//
// 设计约束：
//  - 非阻塞发布：若订阅者处理慢，事件会被丢弃而不是阻塞生产者。
//  - 无持久化：只服务在线连接，页面刷新后由初始快照补齐中间态。
//  - 线程安全：Subscribe / Unsubscribe / Publish 均可并发调用。
type WebEventBus struct {
	mu   sync.RWMutex
	subs map[*WebEventSub]struct{}

	// seq 每次 Publish 自增，用来给「按事件缓存的派生读数」判新旧。
	//
	// 为什么放在总线上而不是每个消费者自己算：状态流那条流每个连接都要算一遍
	// 全量 worker 快照（N 个标签页 × 每个事件），而它算的是**同一件事** ——
	// 一个版本号就能让 N 次塌成 1 次。用 atomic 而不是挤 mu：Publish 走的是 RLock，
	// 加写锁会把广播串行化，那是热路径。
	seq atomic.Uint64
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
	// 先自增再判订阅者：此刻没有订阅者，不代表缓存里没有旧读数 ——
	// 连接是随时订上来的，跳过一次自增就等于让它拿着一版过期状态。
	b.seq.Add(1)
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

// Version 当前事件序号。见 seq 的说明：判「两个时刻之间有没有播报过变更」用。
// nil 总线（单测里的隔离 handler）返回 0，调用方据此每次重算，行为与加缓存前一致。
func (b *WebEventBus) Version() uint64 {
	if b == nil {
		return 0
	}
	return b.seq.Load()
}
