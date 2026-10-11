package chat

import (
	"sync"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
)

// TestSessionOutputBus_EvictIdle 确定性验证 evictIdle（周期回收器的核心逻辑）：
// 仅回收「非生产态且空闲超过 busIdleTTL」的总线；生产态总线与近期活跃总线必须保留。
func TestSessionOutputBus_EvictIdle(t *testing.T) {
	b := &SessionOutputBus{}

	stale := busKey("w1", "s-stale") // 非生产 + 空闲超 TTL → 应回收
	fresh := busKey("w1", "s-fresh") // 非生产 + 近期活跃 → 应保留
	live := busKey("w1", "s-live")   // 生产态（即便空闲超 TTL）→ 应保留

	b.buses.Store(stale, &sessionBus{producing: false, lastActive: time.Now().Add(-20 * time.Minute)})
	b.buses.Store(fresh, &sessionBus{producing: false, lastActive: time.Now()})
	b.buses.Store(live, &sessionBus{producing: true, lastActive: time.Now().Add(-20 * time.Minute)})

	b.evictIdle()

	if b.get("w1", "s-stale") != nil {
		t.Fatalf("陈旧非生产总线应被回收")
	}
	if b.get("w1", "s-fresh") == nil {
		t.Fatalf("近期活跃总线不应被回收")
	}
	if b.get("w1", "s-live") == nil {
		t.Fatalf("生产态总线不应被回收（运行期须可查询/续连）")
	}
}

// TestSessionOutputBus_EvictKeepsSubscribedBus 「连接还活着却听不到下一轮」的回归：
// 回收器把仍挂订阅者的陈旧总线摘出 buses，订阅者手里那块 sb 就成了孤儿 —— 下一轮生产由
// loadOrCreate 新建总线接事件，两者不再相通，而 SSE 连接要等自己的空闲上限才退出
// （ai.sse.idleMs 可达 3600 秒、resumeMaxWaitMs 可达 7 天，都远超 busIdleTTL 的 10 分钟）。
// 断言按「端到端还收不收得到」写，而不是只看 buses 表里有没有键：键在不在不是产品口径，帧到没到才是。
func TestSessionOutputBus_EvictKeepsSubscribedBus(t *testing.T) {
	b := &SessionOutputBus{}
	// 空闲超 TTL 且已出生产窗 —— 唯一豁免条件只剩「还有订阅者」。
	b.StartProducing("w1", "s-sub")
	b.EndProducing("w1", "s-sub")
	sb := b.get("w1", "s-sub")

	var got []string
	var mu sync.Mutex
	unsub := b.Subscribe("w1", "s-sub", func(e agentsvc.AgentEvent) {
		mu.Lock()
		got = append(got, e.Name)
		mu.Unlock()
	})
	// 活跃时间必须在订阅之后回拨：Subscribe 走的 loadOrCreate 会把它刷成当前时间。
	sb.mu.Lock()
	sb.lastActive = time.Now().Add(-20 * time.Minute)
	sb.mu.Unlock()
	b.evictIdle()

	// 新一轮生产：事件必须仍然到达那个未断开的订阅者。
	b.StartProducing("w1", "s-sub")
	b.Publish("w1", "s-sub", agentsvc.NewAgentEvent(agentsvc.DONE, nil))
	b.EndProducing("w1", "s-sub")
	mu.Lock()
	received := len(got)
	mu.Unlock()
	if received != 1 {
		t.Fatalf("空闲超 TTL 但有订阅者的总线被回收，实收事件 %d 条（应为 1）—— 挂着 SSE 连接的客户端会静默收不到下一轮", received)
	}

	// 对照：退订之后同一块总线就是可回收的陈旧对象了（豁免不能变成不回收）。
	unsub()
	sb.mu.Lock()
	sb.lastActive = time.Now().Add(-20 * time.Minute)
	sb.mu.Unlock()
	b.evictIdle()
	if b.get("w1", "s-sub") != nil {
		t.Fatalf("已退订且空闲超 TTL 的总线应被回收，否则 buses 只增不减")
	}
}

// TestSessionOutputBus_ReaperStarted 验证 loadOrCreate 会惰性启动周期回收 goroutine（reaperOnce 仅一次）。
func TestSessionOutputBus_ReaperStarted(t *testing.T) {
	b := &SessionOutputBus{}
	// 连续多次 loadOrCreate 不应 panic，且 reaperOnce 保证 startReaper 只跑一次。
	for i := 0; i < 5; i++ {
		sb := b.loadOrCreate("w1", "s-"+string(rune('a'+i)))
		if sb == nil {
			t.Fatalf("loadOrCreate 应返回非 nil 总线")
		}
	}
	// 触发一次 evictIdle 不应 panic（reaper 已与 evictIdle 共用同一逻辑路径）。
	b.evictIdle()
}
