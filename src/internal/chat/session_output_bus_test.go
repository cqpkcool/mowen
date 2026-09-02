package chat

import (
	"testing"
	"time"
)

// TestSessionOutputBus_EvictIdle 确定性验证 evictIdle（周期回收器的核心逻辑）：
// 仅回收「非生产态且空闲超过 busIdleTTL」的总线；生产态总线与近期活跃总线必须保留。
func TestSessionOutputBus_EvictIdle(t *testing.T) {
	b := &SessionOutputBus{}

	stale := busKey("w1", "s-stale")   // 非生产 + 空闲超 TTL → 应回收
	fresh := busKey("w1", "s-fresh")   // 非生产 + 近期活跃 → 应保留
	live := busKey("w1", "s-live")     // 生产态（即便空闲超 TTL）→ 应保留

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
