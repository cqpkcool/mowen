package chat

// 第 5 轮 · A1 的另一半：normalizeDoneFrame 有两侧读者，订阅侧传进来的就是总线上那份共享载荷。
//
// chat_session_manager.go 的 busListenerAdapter.OnEvent 在 **发布者协程内联回调**里调它，
// 参数 e.Data 同时还留在 SessionOutputBus 的重放缓冲里、也已被别的订阅者排进各自连接的泵队列
// （泵协程在那儿序列化这张 map）。旧写法在归一化时原地 Put/Remove：
//   1）并发读写同一张 map = fatal error: concurrent map read and map write，fatal 不可 recover，
//      整个进程直接没（可见后果＝同一会话开两个标签页或热重连重放到那条 DONE 时随机闪退）；
//   2）即便没撞上，重放缓冲里那条 DONE 也被永久剥掉 content——后来订阅者重放到的帧比原件少东西。
//
// 三条腿：原件不许被碰 / 拷贝上该补该剥照旧生效 / 返回值必须是另一张 map。
// 与 handler 包那条围栏不同，这里不需要钉形状——腿1 与腿3 在单连接下也一定红得起来。

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

func TestNormalizeDoneFrame_CopiesBeforeStripping(t *testing.T) {
	shared := jsonx.NewObject()
	shared.Put("sessionId", "s-done")
	shared.Put("content", "本轮正文")
	shared.Put("reasoning", "本轮想法")
	shared.Put("createdAt", int64(17))

	got := normalizeDoneFrame(shared, "s-done", "t-done")

	if shared.Str("content") != "本轮正文" || shared.Str("reasoning") != "本轮想法" {
		t.Fatalf("原地剥正文改掉了总线那份载荷：重放缓冲里那条 DONE 也一起空了（content=%q reasoning=%q）",
			shared.Str("content"), shared.Str("reasoning"))
	}
	if shared.Has("taskId") {
		t.Fatal("归一化补的 taskId 外溢到了共享载荷上")
	}

	if got.Str("taskId") != "t-done" || got.Str("sessionId") != "s-done" {
		t.Fatalf("拷贝上该补的没补齐：taskId=%q sessionId=%q", got.Str("taskId"), got.Str("sessionId"))
	}
	if got.Has("content") || got.Has("reasoning") {
		t.Fatalf("拷贝上该剥的没剥掉（帧体积会成倍放大）：content=%q reasoning=%q", got.Str("content"), got.Str("reasoning"))
	}

	got.Put("history", jsonx.NewObject())
	if shared.Has("history") {
		t.Fatal("返回的还是共享那张 map：后续给这一条连接补的键会立刻外溢给别的订阅者")
	}
}

// TestNormalizeDoneFrame_NilPayload 空载荷现造一份：兜底 DONE（agent 没显式下发）走的正是这条路。
func TestNormalizeDoneFrame_NilPayload(t *testing.T) {
	got := normalizeDoneFrame(nil, "s-nil", "t-nil")
	if got == nil || got.Str("sessionId") != "s-nil" || got.Str("taskId") != "t-nil" {
		t.Fatalf("nil 载荷应现造并补齐 sessionId/taskId：%v", got)
	}
}
