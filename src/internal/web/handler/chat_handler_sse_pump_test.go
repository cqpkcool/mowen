package handler

import (
	"os"
	"strings"
	"testing"
)

// consumeStreamBody 取出 chat_handler.go 里 consumeStream 的函数体（源文件是 CRLF，先归一）。
func consumeStreamBody(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("chat_handler.go")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n")
	i := strings.Index(src, "func (h *ChatHandler) consumeStream(")
	if i < 0 {
		t.Fatal("找不到 consumeStream：对话 SSE 入口被改名或搬走，本围栏随即失效，必须同步更新")
	}
	rest := src[i+len("func (h *ChatHandler) consumeStream("):]
	if j := strings.Index(rest, "\nfunc "); j >= 0 {
		return rest[:j]
	}
	return rest
}

// TestConsumeStreamWiresSsePump 静态围栏：对话流必须起泵并在退出时收泵。
//
// 这条为什么值得钉住：去掉 StartPump 后一切照常编译、照常跑，症状只变成「某个客户端不再读
// socket 时，跑 agent loop 的 goroutine 被卡在写连接上」——run 永远 running、producing 窗口
// 不关、调度槽不返，要等真出现慢客户端才暴露。所以用源码围栏而不是行为用例来守。
//
// 顺序同样是契约：
//   - StartPump 必须早于 SubscribeAndReplayFrom：否则订阅回调里的第一批帧走同步内联写，慢客户端
//     照样能把发布者（此处即请求 goroutine）卡住。
//   - StopPump 的 defer 必须注册最早（→ 运行最晚）：收尾时队列里最后一帧才是带全量 history 的
//     DONE，先停泵会把 DONE 留在队列里丢掉。
func TestConsumeStreamWiresSsePump(t *testing.T) {
	body := consumeStreamBody(t)

	start := strings.Index(body, "sse.StartPump()")
	if start < 0 {
		t.Fatal("consumeStream 未起 SSE 写出泵：慢客户端会再次卡住发布者 goroutine")
	}
	stop := strings.Index(body, "sse.StopPump(")
	if stop < 0 {
		t.Fatal("consumeStream 未收泵：handler 返回后写出协程会泄漏，且队列尾部不保证落盘")
	}
	if !strings.Contains(body, "defer func() { sse.StopPump(") {
		t.Fatal("收泵必须在 defer 里：早退路径（未起流就出错）会漏收")
	}
	sub := strings.Index(body, "h.owner.bus.SubscribeAndReplayFrom(")
	if sub < 0 {
		t.Fatal("找不到总线订阅点，顺序围栏失效——请同步更新本用例")
	}
	if start > sub {
		t.Errorf("起泵（偏移 %d）必须早于订阅（偏移 %d）", start, sub)
	}
	unsub := strings.Index(body, "defer func() {\n\t\tsub()")
	if unsub < 0 {
		t.Fatal("找不到退订 defer，收尾顺序围栏失效——请同步更新本用例")
	}
	if stop > unsub {
		t.Errorf("停泵 defer（偏移 %d）必须注册在退订 defer（偏移 %d）之前，否则收尾时会丢掉最后一帧 DONE", stop, unsub)
	}
	// 泵超时收口必须走常量：写死一个时长会让「客户端太慢」无法被指标观测。
	if !strings.Contains(body, "sse.StopPump(sseFlushOnClose)") {
		t.Error("停泵超时应用常量 sseFlushOnClose，便于与文档口径一起调")
	}
}

// TestStatusStreamKeepsSyncWrites 未起泵的连接保持同步语义（与 sse_pump_test.go 的
// TestSse_WithoutPumpWritesInlineSynchronously 配对）：状态流自己就是那个「必须立刻写出」的
// 心跳，一旦给它起泵，keepalive 会被排在卡死的写后面，断链探测随之失效。
func TestStatusStreamKeepsSyncWrites(t *testing.T) {
	b, err := os.ReadFile("status_stream_handler.go")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n")
	if strings.Contains(src, "StartPump") {
		t.Fatal("状态流不应起泵：它的 keepalive 注释帧必须内联立即写出")
	}
}
