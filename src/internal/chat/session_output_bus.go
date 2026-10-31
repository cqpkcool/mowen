package chat

import (
	"strings"
	"sync"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
)

// maxBuffer 单 (worker,session) 缓冲上限，超过丢弃最旧事件；覆盖一次完整对话足够（内部安全上限，非配置项）。
// 取 800 而非 2000：一轮长对话的 delta 事件数通常 < 500，重连重放只需未 finalized 部分；
// 更大的缓冲只会让刷新重连时重放更慢、内存更高（每个事件含全文 tool 结果）。
const maxBuffer = 800

// busIdleTTL 已结束会话总线的最短保留时长；结束且空闲超过该时长的 *sessionBus 会被 evictIdle 回收，防止长期运行后 buses 无限增长。
const busIdleTTL = 10 * time.Minute

// busReapInterval 周期回收扫描周期（与 busIdleTTL 配合，保证低活跃期也能回收陈旧总线）。
const busReapInterval = 60 * time.Second

// sessionBus 单 (worker,session) 的总线状态。
type sessionBus struct {
	mu        sync.Mutex
	producing bool
	// idle 非 nil ⟺ 正在生产中：StartProducing 发、EndProducing 关并置 nil。
	// 它让「等窗口放开」成为事件驱动而不是轮询（见 ChatSessionManager.openProducingWindow）。
	idle       chan struct{}
	buffer     []agentsvc.AgentEvent
	subs       map[int]func(agentsvc.AgentEvent)
	nextSubID  int
	lastActive time.Time
	// finalized 已结束（其消息已落库、历史可重建）的任务 id 集合：重连重放时跳过这些任务的事件，
	// 避免「历史已展示 + 缓冲重放又流一遍」造成的重复气泡（P1-1 修 R-1）。
	finalized map[string]bool
}

// closeIdleLocked 关闭当前窗口信号（调用方须持 sb.mu）。未在窗口中时是空操作。
// 除 EndProducing 外，Remove / ClearAll 也必须走这里：会话被删除时若不关信号，
// 一个正在等它放开的 drain 会白等到自己的预算上限。
func (sb *sessionBus) closeIdleLocked() {
	if sb.idle != nil {
		close(sb.idle)
		sb.idle = nil
	}
}

// SessionOutputBus 按 (workerId, sessionId) 二元组隔离的「输出总线」：解耦 agent 主循环与具体 SSE 连接。
//
// 只有 workerId 与 sessionId 同时匹配的事件才进入同一个流的投递——这是「不能错流」的硬性保证。
// 事件经 publish 写入环形缓冲（供断线续连重放）并广播给所有存活订阅者。
// 与 CancelRegistry 分工：本类只管事件分发 / 重放，停止信号仍由 CancelRegistry 负责。
//
// 对应 Java chat.SessionOutputBus。
type SessionOutputBus struct {
	buses      sync.Map // key string -> *sessionBus
	reaperOnce sync.Once
}

func busKey(workerID, sessionID string) string { return workerID + "\x00" + sessionID }

func (b *SessionOutputBus) get(workerID, sessionID string) *sessionBus {
	if v, ok := b.buses.Load(busKey(workerID, sessionID)); ok {
		return v.(*sessionBus)
	}
	return nil
}

func (b *SessionOutputBus) loadOrCreate(workerID, sessionID string) *sessionBus {
	b.reaperOnce.Do(b.startReaper)
	key := busKey(workerID, sessionID)
	if v, ok := b.buses.Load(key); ok {
		sb := v.(*sessionBus)
		sb.mu.Lock()
		sb.lastActive = time.Now()
		sb.mu.Unlock()
		return sb
	}
	nb := &sessionBus{subs: map[int]func(agentsvc.AgentEvent){}, lastActive: time.Now()}
	actual, loaded := b.buses.LoadOrStore(key, nb)
	if loaded {
		// 其他 goroutine 抢先创建，复用之并刷新活跃时间
		sb := actual.(*sessionBus)
		sb.mu.Lock()
		sb.lastActive = time.Now()
		sb.mu.Unlock()
		return sb
	}
	// 本 goroutine 新创建：触发一次空闲回收，避免陈旧已结束会话无限堆积
	b.evictIdle()
	return nb
}

// evictIdle 回收「已结束生产且空闲超过 busIdleTTL」的会话总线，防止长期运行后 buses 无限增长。
// 仅针对非生产态总线：正在进行中的会话与结束 10 分钟内的会话不受影响（断线续连仍走 DB history，不依赖总线缓冲）。
//
// 仍挂着订阅者的总线一律不回收：buses 这张表是「事件路由的唯一寻址」，把键删掉并不影响已经
// 拿到 sb 指针的订阅者 —— 它继续听那块已被摘出表的孤儿，而下一轮生产由 loadOrCreate 新建的
// 总线接事件，两者不再相通。实际后果是「连接还活着、心跳照发、这一轮的字一个也看不见」，
// 且只有刷新页面才好（ai.sse.idleMs 上限 3600 秒、resumeMaxWaitMs 上限 7 天，都远超 busIdleTTL
// 的 10 分钟，所以这条路径是可达的，不是理论上的）。订阅者断开时 chat_handler 的 defer 必然退订，
// 因此这个豁免不会把内存留住。
func (b *SessionOutputBus) evictIdle() {
	var expired []string
	b.buses.Range(func(k, v any) bool {
		sb := v.(*sessionBus)
		sb.mu.Lock()
		producing := sb.producing
		at := sb.lastActive
		subscribed := len(sb.subs) > 0
		sb.mu.Unlock()
		if !producing && !subscribed && time.Since(at) > busIdleTTL {
			expired = append(expired, k.(string))
		}
		return true
	})
	for _, key := range expired {
		b.buses.Delete(key)
	}
}

// startReaper 启动后台周期回收 goroutine：周期性调用 evictIdle，回收「已结束生产且空闲超过
// busIdleTTL」的会话总线。仅 opportunistic 的 evictIdle（在 loadOrCreate 新建总线时触发）在长低活跃期
// 不会运行，故额外加定时回收，保证 buses 不会无限增长。recover 兜底，避免单点 panic 终止回收器。
func (b *SessionOutputBus) startReaper() {
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				log.Warnf("[bus] reaper panic recovered: %v", rec)
			}
		}()
		t := time.NewTicker(busReapInterval)
		defer t.Stop()
		for range t.C {
			b.evictIdle()
		}
	}()
}

// IsProducing 该 (worker,session) 是否正在被某个 agent.run 生产。
//
// 必须持锁读：`sb.producing` 由 EndProducing 在锁内写，裸读是数据竞争，而且坏在行为上 ——
// 调用方（SSE 续连的 awaitTailEnd、consumeStream 的补历史判据、Submit 的忙判定）拿到一个过期的
// false 就会提前收流 / 起一个必然撞窗的 drain。同文件的 IsProducingAny 一直是加锁的，
// 二者口径不同只因这里漏了一次。
func (b *SessionOutputBus) IsProducing(workerID, sessionID string) bool {
	sb := b.get(workerID, sessionID)
	if sb == nil {
		return false
	}
	sb.mu.Lock()
	defer sb.mu.Unlock()
	return sb.producing
}

// ProducingIdle 返回「本会话下一次关窗」时被关闭的信号；返回 nil 表示此刻并没有生产在跑
// （调用方应立刻重试 StartProducing，而不是等一个不会来的事件）。
//
// 用法上的时序约定：**必须在 StartProducing 返回 false 之后**再取本通道。两者各自在 sb.mu 内完成，
// 于是「取到的通道」一定晚于那次失败，其关闭一定还在将来 —— 不会等到一个已经过去的信号。
// 反过来（先取通道再 StartProducing）在通道刚被关闭的瞬间会错过本次关窗，白等一轮。
func (b *SessionOutputBus) ProducingIdle(workerID, sessionID string) <-chan struct{} {
	sb := b.get(workerID, sessionID)
	if sb == nil {
		return nil
	}
	sb.mu.Lock()
	defer sb.mu.Unlock()
	return sb.idle
}

// IsProducingAny 该 worker 下是否存在任一 (worker,session) 正在被生产。
// 用于状态流(per-worker 聚合)判断 busy：任务已 done 但仍在 producing 窗口内（流式收尾未落库），
// RunningItems 为空，须用此方法补判，否则会误报「空闲」（见审计 R-3）。
func (b *SessionOutputBus) IsProducingAny(workerID string) bool {
	prefix := workerID + "\x00"
	found := false
	b.buses.Range(func(k, v any) bool {
		if !strings.HasPrefix(k.(string), prefix) {
			return true
		}
		sb := v.(*sessionBus)
		sb.mu.Lock()
		producing := sb.producing
		sb.mu.Unlock()
		if producing {
			found = true
			return false
		}
		return true
	})
	return found
}

// HasBuffer 该 (worker,session) 是否有可重放的缓冲（仅生产窗口内才有）。
//
// 无生产侧调用点：chat_producing_window_test 的「产出读必须加锁」围栏按名钉住这一枚方法
// （它扫描源码文本断言 mu.Lock 存在），所以它是对外契约的一部分，不是死码。
func (b *SessionOutputBus) HasBuffer(workerID, sessionID string) bool {
	sb := b.get(workerID, sessionID)
	if sb == nil {
		return false
	}
	sb.mu.Lock()
	defer sb.mu.Unlock()
	return sb.producing && len(sb.buffer) > 0
}

// StartProducing 开始一次生产：置 producing 并清空上一轮缓冲。返回 false 表示该 (worker,session) 已在生产中（互斥）。
func (b *SessionOutputBus) StartProducing(workerID, sessionID string) bool {
	sb := b.loadOrCreate(workerID, sessionID)
	sb.mu.Lock()
	defer sb.mu.Unlock()
	if sb.producing {
		return false
	}
	sb.producing = true
	sb.idle = make(chan struct{})
	sb.buffer = nil
	sb.lastActive = time.Now()
	return true
}

// EndProducing 结束生产：置非生产并清空缓冲（已完成的会话以数据库 history 为准，无需保留旧缓冲）。
// 同时清空 finalized 映射，避免长会话反复生产-结束后该映射无限增长。
func (b *SessionOutputBus) EndProducing(workerID, sessionID string) {
	sb := b.get(workerID, sessionID)
	if sb == nil {
		return
	}
	sb.mu.Lock()
	defer sb.mu.Unlock()
	sb.producing = false
	sb.closeIdleLocked()
	sb.buffer = nil
	sb.finalized = nil
}

// Publish 发布一个事件：仅在生产窗口内追加缓冲并广播给所有订阅者。
func (b *SessionOutputBus) Publish(workerID, sessionID string, e agentsvc.AgentEvent) {
	sb := b.get(workerID, sessionID)
	if sb == nil {
		return
	}
	sb.mu.Lock()
	if !sb.producing {
		sb.mu.Unlock()
		return // 仅生产窗口内广播，避免向已结束的总线灌入孤儿事件
	}
	sb.buffer = append(sb.buffer, e)
	sb.lastActive = time.Now()
	if len(sb.buffer) > maxBuffer {
		sb.buffer = sb.buffer[len(sb.buffer)-maxBuffer:]
	}
	subs := make([]func(agentsvc.AgentEvent), 0, len(sb.subs))
	for _, sub := range sb.subs {
		subs = append(subs, sub)
	}
	sb.mu.Unlock()

	for _, sub := range subs {
		func() {
			defer func() { _ = recover() }() // 单个订阅者故障不影响其他
			sub(e)
		}()
	}
}

// Subscribe 仅订阅（不重放），返回退订句柄。
func (b *SessionOutputBus) Subscribe(workerID, sessionID string, sub func(agentsvc.AgentEvent)) func() {
	sb := b.loadOrCreate(workerID, sessionID)
	sb.mu.Lock()
	id := sb.nextSubID
	sb.nextSubID++
	sb.subs[id] = sub
	sb.mu.Unlock()
	return func() {
		sb.mu.Lock()
		delete(sb.subs, id)
		sb.mu.Unlock()
	}
}

// SubscribeAndReplay 订阅并原子地重放当前缓冲：持锁期间先登记订阅者再回放，保证重放与直播之间无重复无遗漏。
func (b *SessionOutputBus) SubscribeAndReplay(workerID, sessionID string, sub func(agentsvc.AgentEvent)) func() {
	sb := b.loadOrCreate(workerID, sessionID)
	sb.mu.Lock()
	id := sb.nextSubID
	sb.nextSubID++
	sb.subs[id] = sub
	replay := make([]agentsvc.AgentEvent, len(sb.buffer))
	copy(replay, sb.buffer)
	sb.mu.Unlock()
	for _, e := range replay {
		func() {
			defer func() { _ = recover() }()
			sub(e)
		}()
	}
	return func() {
		sb.mu.Lock()
		delete(sb.subs, id)
		sb.mu.Unlock()
	}
}

// SubscribeAndReplayFrom 订阅并按任务对齐重放（P1-1 修 R-1）：跳过重放「已 finalized 任务」的事件，
// 仅把仍在进行中（未落库）的任务事件与不带 TaskID 的会话级事件重放，避免与历史帧重复。
// 用法：消费端（切回 / 刷新重连）先收 history 帧（权威历史），再本方法续看，二者无重复。
func (b *SessionOutputBus) SubscribeAndReplayFrom(workerID, sessionID string, sub func(agentsvc.AgentEvent)) func() {
	sb := b.loadOrCreate(workerID, sessionID)
	sb.mu.Lock()
	id := sb.nextSubID
	sb.nextSubID++
	sb.subs[id] = sub
	replay := make([]agentsvc.AgentEvent, 0, len(sb.buffer))
	for _, e := range sb.buffer {
		if e.TaskID != "" && sb.finalized[e.TaskID] {
			continue // 该任务已结束（消息已落库、历史帧已含），重放会重复 → 跳过
		}
		replay = append(replay, e)
	}
	sb.mu.Unlock()
	for _, e := range replay {
		func() {
			defer func() { _ = recover() }()
			sub(e)
		}()
	}
	return func() {
		sb.mu.Lock()
		delete(sb.subs, id)
		sb.mu.Unlock()
	}
}

// MarkTaskFinalized 标记某任务已结束（其消息已落库，重连重放时其事件应跳过，见 P1-1）。
func (b *SessionOutputBus) MarkTaskFinalized(workerID, sessionID, taskID string) {
	if taskID == "" {
		return
	}
	sb := b.loadOrCreate(workerID, sessionID)
	sb.mu.Lock()
	if sb.finalized == nil {
		sb.finalized = map[string]bool{}
	}
	sb.finalized[taskID] = true
	sb.mu.Unlock()
}

// Remove 清空某个 (worker,session) 的全部状态（如会话删除时）。
// 删除前必须关掉仍开着的窗口信号：否则等它放开的 drain 只能等到自己的预算上限。
func (b *SessionOutputBus) Remove(workerID, sessionID string) {
	key := busKey(workerID, sessionID)
	if v, ok := b.buses.Load(key); ok {
		sb := v.(*sessionBus)
		sb.mu.Lock()
		sb.producing = false
		sb.closeIdleLocked()
		sb.mu.Unlock()
	}
	b.buses.Delete(key)
}

// ClearAll 清空全部状态（服务关闭时）。同样先关掉所有仍开着的窗口信号。
func (b *SessionOutputBus) ClearAll() {
	b.buses.Range(func(k, v any) bool {
		if sb, ok := v.(*sessionBus); ok {
			sb.mu.Lock()
			sb.producing = false
			sb.closeIdleLocked()
			sb.mu.Unlock()
		}
		b.buses.Delete(k)
		return true
	})
}
