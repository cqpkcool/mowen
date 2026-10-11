package common

import "testing"

// 事件序号是「按事件缓存派生读数」的唯一判新旧依据（状态流用它把 N 个标签页 × 每个事件
// 的重复计算塌成一次）。它成立的前提是自增发生在广播之前、与有没有订阅者无关。

// TestPublishBumpsVersionWithoutSubscribers 没有订阅者时也要自增。
//
// 反过来说法很常见（「没人听就不用记」），但这里不行：订阅是随时订上来的（页面一刷新
// 就是一条新流），而缓存里可能还躺着一条**上一次算出的**读数。跳过一次自增就等于让新连接
// 拿着一版过期状态推给浏览器 —— 表现是切回标签页时圆点不动，直到下一次变更才一起跳。
func TestPublishBumpsVersionWithoutSubscribers(t *testing.T) {
	b := NewWebEventBus()
	if v := b.Version(); v != 0 {
		t.Fatalf("空总线的版本该是 0（调用方据此判定「每次重算」），实际 %d", v)
	}
	b.Publish(WebEvent{Type: EventStatus, WorkerID: "w1"})
	b.Publish(WebEvent{Type: EventStatus, WorkerID: "w2"})
	if v := b.Version(); v != 2 {
		t.Fatalf("无订阅者的发布也要记版本：期望 2，实际 %d", v)
	}

	sub := b.Subscribe()
	defer b.Unsubscribe(sub)
	b.Publish(WebEvent{Type: EventStatus, WorkerID: "w3"})
	if v := b.Version(); v != 3 {
		t.Fatalf("订阅之后的发布没自增版本：%d", v)
	}
	// 订上来的这一次不改版本：它没带来任何数据变更，改了就等于让所有人重算一遍。
	if v := b.Version(); v != 3 {
		t.Fatalf("版本不该被订阅推进：%d", v)
	}
}

// TestPublishDropsForSlowSubscriberButStillCounts 非阻塞发布：慢订阅者丢帧，
// 但版本号照走 —— 缓存不能因为「这一帧没人收到」就认为世界没变。
func TestPublishDropsForSlowSubscriberButStillCounts(t *testing.T) {
	b := NewWebEventBus()
	sub := b.Subscribe()
	defer b.Unsubscribe(sub)
	for i := 0; i < cap(sub.Ch)+8; i++ {
		b.Publish(WebEvent{Type: EventStatus, WorkerID: "w1"})
	}
	if v := b.Version(); v != uint64(cap(sub.Ch)+8) {
		t.Fatalf("丢帧可以，版本号必须等于发布次数：期望 %d 实际 %d", cap(sub.Ch)+8, v)
	}
	if n := len(sub.Ch); n != cap(sub.Ch) {
		t.Fatalf("订阅者通道该是填满即止，实际收了 %d", n)
	}
}

// TestNilBusVersionIsZero nil 总线要报 0 而不是 panic：单测里构造的 handler 常不带总线，
// 而 statusSnapshot 把「版本一直不涨」当成「每次重算」的开关，0 正是它的语义。
func TestNilBusVersionIsZero(t *testing.T) {
	var b *WebEventBus
	if b.Version() != 0 {
		t.Fatal("nil 总线的版本必须是 0")
	}
}
