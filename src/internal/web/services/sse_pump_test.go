package services

import (
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// sseTestWriter 可控写出端，用来确定性地模拟「客户端不再读 socket」和「连接已断」：
//   - block() 后 Write 挂住，直到 release()（等价于 TCP 窗口满且没有 RST）
//   - failAfter=n 后第 n+1 次 Write 返回 error（等价于对端已消失）
//
// 每个用例都用「进入 Write 即通报」这一同步点来固定时序，不靠 sleep 赌时机。
type sseTestWriter struct {
	mu        sync.Mutex
	frames    []string // 成功落盘的帧原文（按写出顺序）
	writes    int      // Write 调用次数（含失败的那次）
	failAfter int
	gate      chan struct{} // 非 nil = 下一次 Write 该挂住
	entered   chan string   // 每次进入 Write 时通报帧标签
}

func newSseWriter() *sseTestWriter {
	return &sseTestWriter{failAfter: -1, entered: make(chan string, 8192)}
}

func (w *sseTestWriter) Header() http.Header { return http.Header{} }
func (w *sseTestWriter) WriteHeader(int)     {}
func (w *sseTestWriter) Flush()              {}

func (w *sseTestWriter) Write(p []byte) (int, error) {
	text := string(p)
	w.entered <- frameLabel(text)
	w.mu.Lock()
	g := w.gate
	w.mu.Unlock()
	if g != nil {
		<-g
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.writes++
	if w.failAfter >= 0 && w.writes > w.failAfter {
		return 0, errors.New("connection reset by peer")
	}
	w.frames = append(w.frames, text)
	return len(p), nil
}

func (w *sseTestWriter) block() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.gate == nil {
		w.gate = make(chan struct{})
	}
}

func (w *sseTestWriter) release() {
	w.mu.Lock()
	g := w.gate
	w.gate = nil
	w.mu.Unlock()
	if g != nil {
		close(g)
	}
}

// failFrom 让第 n 次及以后的 Write 失败。写出协程正卡在 gate 上时调用，
// 它与 Write 里的读取同在 mu 内，所以不存在「设晚了」的竞态。
func (w *sseTestWriter) failFrom(n int) {
	w.mu.Lock()
	w.failAfter = n - 1
	w.mu.Unlock()
}

func (w *sseTestWriter) snapshot() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.frames...)
}

func (w *sseTestWriter) writeCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.writes
}

// drainEntered 取走全部「进入 Write」通报（调用时写出应已全部结束）。
func (w *sseTestWriter) drainEntered() []string {
	out := []string{}
	for {
		select {
		case l := <-w.entered:
			out = append(out, l)
		default:
			return out
		}
	}
}

// awaitLabels 轮询等到落盘 n 帧，返回标签序列；超时即 Fatal（挂住不是信号，红才是要的结果）。
func (w *sseTestWriter) awaitLabels(t *testing.T, n int) []string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		ls := labels(w.snapshot())
		if len(ls) == n {
			return ls
		}
		time.Sleep(2 * time.Millisecond)
	}
	ls := labels(w.snapshot())
	t.Fatalf("应落盘 %d 帧，实际 %d 帧：%v", n, len(ls), ls)
	return nil
}

// waitEntered 等下一帧真正进入 Write（带超时：卡住必须变红，不能变挂）。
// 返回后被测连接必定处于「首帧卡在写连接里」的状态，用例的时序由此固定，而不是靠 sleep。
func (w *sseTestWriter) waitEntered(t *testing.T) string {
	t.Helper()
	select {
	case l := <-w.entered:
		return l
	case <-time.After(5 * time.Second):
		t.Fatal("泵从未进入 Write：写出协程没起来或没取队列")
	}
	return ""
}

// awaitBroken 轮询等到泵把连接判为已断。
func awaitBroken(t *testing.T, s *Sse) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if s.Broken() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("写出失败后泵应尽快置 broken（否则 awaitTailEnd 探测不到断链，连接永不回收）")
}

// frameLabel 从一帧原文取事件名（注释帧取注释文本）。
func frameLabel(frame string) string {
	line := frame
	if i := strings.Index(line, "\n"); i >= 0 {
		line = line[:i]
	}
	line = strings.TrimPrefix(line, "event: ")
	line = strings.TrimPrefix(line, ": ")
	return line
}

func labels(frames []string) []string {
	out := make([]string, 0, len(frames))
	for _, f := range frames {
		out = append(out, frameLabel(f))
	}
	return out
}

func expectedLabels(from, to int) []string {
	out := make([]string, 0, to-from+1)
	for i := from; i <= to; i++ {
		out = append(out, fmt.Sprintf("e%d", i))
	}
	return out
}

// sendRange 连续发若干帧，返回整段耗时（用来断言「发送方绝不被卡住」）。
func sendRange(s *Sse, from, to int) time.Duration {
	start := time.Now()
	for i := from; i <= to; i++ {
		s.Send(fmt.Sprintf("e%d", i), nil)
	}
	return time.Since(start)
}

// sendWithin 在 limit 内发完 from..to，超时就判红。
//
// 为什么不直接量耗时：把泵拿掉之后第一次 Send 就永久卡在写连接上，量耗时的写法会让整个测试
// 二进制挂到 go test 的超时才失败——挂住不是信号，红才是要的结果。所以发送放在别的 goroutine
// 里，本 goroutine 只等一个带超时的回执（那个卡死的 goroutine 不影响进程退出）。
func sendWithin(t *testing.T, s *Sse, from, to int, limit time.Duration) {
	t.Helper()
	done := make(chan time.Duration, 1)
	go func() { done <- sendRange(s, from, to) }()
	select {
	case d := <-done:
		if d > limit {
			t.Fatalf("连发 %d 帧用了 %s：发送方被客户端拖住了（P0-2 要消灭的正是这个）", to-from+1, d)
		}
	case <-time.After(limit + 50*time.Millisecond):
		t.Fatalf("%s 内没发完 %d 帧：发送方卡在写连接上", limit, to-from+1)
	}
}

// eqLabels 逐元素比对（不是只比长度：漏一帧、重一帧、顺序错都要红）。
func eqLabels(t *testing.T, got, want []string, what string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s：帧数应为 %d，实际 %d\n实际=%v", what, len(want), len(got), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s：第 %d 帧应为 %s，实际 %s\n实际=%v", what, i+1, want[i], got[i], got)
		}
	}
}

// TestPump_BlockedClientCannotStallSender 是 P0-2 的核心契约：
// 客户端完全不读连接时，Send 必须只是入队，发布者（跑 agent loop 的那个 goroutine）不得被挂住。
// 去掉泵（或让队列满时回压）→ 本用例 200ms 内即红，而不是等十分钟。
func TestPump_BlockedClientCannotStallSender(t *testing.T) {
	w := newSseWriter()
	w.block()
	s := &Sse{w: w, f: w}
	s.StartPump()

	const total = 300
	sendWithin(t, s, 1, total, 200*time.Millisecond)
	if l := w.waitEntered(t); l != "e1" {
		t.Fatalf("泵应先取走首帧，实际进入 Write 的是 %s", l)
	}
	if n := len(w.snapshot()); n != 0 {
		t.Fatalf("客户端还没被放行，一帧都不该落盘，实际 %d 帧", n)
	}
	if s.Broken() {
		t.Fatal("慢客户端不等于断链：不该提前置 broken")
	}

	w.release()
	got := w.awaitLabels(t, total)
	eqLabels(t, got, expectedLabels(1, total), "放行后应按 FIFO 全量落盘")
	if d := s.PumpDropped(); d != 0 {
		t.Errorf("300 帧远小于队列深度，不该丢帧，实际 dropped=%d", d)
	}
	if clean := s.StopPump(2 * time.Second); !clean {
		t.Error("写通道已通畅，StopPump 该在 2s 内干净收尾")
	}
}

// TestPump_OverflowDropsOldestKeepsNewest 队列满时丢最旧、保最新，且丢帧可观测。
// 时序靠「首帧已进入 Write」固定：那一刻泵是唯一读者且正卡住，队列必然空，
// 之后每条入队分支都是确定的，因此能精确断言丢了哪几条。
func TestPump_OverflowDropsOldestKeepsNewest(t *testing.T) {
	w := newSseWriter()
	w.block()
	s := &Sse{w: w, f: w}
	s.StartPump()
	sendWithin(t, s, 1, 1, 200*time.Millisecond)
	w.waitEntered(t) // e1 已被泵取走并卡在 Write 里 ⇒ 此刻队列必然为空且只有一个读者

	const evicted = 50
	total := 1 + sseQueueDepth + evicted // e1..e(512+51)
	sendWithin(t, s, 2, total, 200*time.Millisecond)
	if got := s.PumpDropped(); got != evicted {
		t.Fatalf("应丢弃最旧 %d 帧，实际 dropped=%d", evicted, got)
	}

	w.release()
	want := append([]string{"e1"}, expectedLabels(1+evicted+1, total)...)
	got := w.awaitLabels(t, sseQueueDepth+1)
	eqLabels(t, got, want, "留下的应是首帧 + 最新 sseQueueDepth 帧")
	if last := got[len(got)-1]; last != fmt.Sprintf("e%d", total) {
		t.Errorf("最新一帧必须保住（它才带全量 history），实际末帧=%s", last)
	}
	s.StopPump(2 * time.Second)
}

// TestPump_WriteFailureStopsThePump 首写失败后泵必须立刻收手：置 broken、退出协程、
// 连队列里剩下的帧也一并放弃。
//
// 为什么不能「继续把队列写完」：awaitTailEnd 靠 Broken() 判断该不该退，而连接要等 handler 返回
// 才回收。吞掉失败、接着往死连接上怼帧，等于把断链探测和连接回收都推到对端超时之后。
func TestPump_WriteFailureStopsThePump(t *testing.T) {
	w := newSseWriter()
	w.block()
	s := &Sse{w: w, f: w}
	s.StartPump()
	sendWithin(t, s, 1, 1, 200*time.Millisecond)
	w.waitEntered(t) // e1 卡在写连接上
	sendWithin(t, s, 2, 4, 200*time.Millisecond)
	w.failFrom(1) // 放行后 e1 这一写就失败（对端已消失）
	w.release()

	awaitBroken(t, s)
	if n := w.writeCount(); n != 1 {
		t.Fatalf("首写失败后泵该收手，Write 应只发生 1 次，实际 %d 次：队列里的帧被推给了死连接", n)
	}
	if n := len(w.snapshot()); n != 0 {
		t.Errorf("没有任何一帧写成功，不该落盘，实际 %d 帧", n)
	}
	if !s.StopPump(2 * time.Second) {
		t.Error("写出协程已因失败退出，StopPump 该立即返回 true")
	}
	s.Send("e9", nil) // 断链后的新帧只允许被丢弃
	s.Comment("keepalive")
	if n := w.writeCount(); n != 1 {
		t.Errorf("置 broken 后不得再写连接：Write 从 1 增加到 %d", n)
	}
}

// TestPump_StartIdempotentAndStopFlushesTail 泵只能有一个写者，且收尾时队列尾部（含 DONE）不丢。
func TestPump_StartIdempotentAndStopFlushesTail(t *testing.T) {
	w := newSseWriter()
	s := &Sse{w: w, f: w}
	s.StartPump()
	s.StartPump() // 第二次必须无操作：两个写者会把同一帧劈开

	sendRange(s, 1, 40)
	s.Send("done", nil) // 最后一帧通常是带全量 history 的 DONE

	if !s.StopPump(2 * time.Second) {
		t.Fatal("通畅连接上的收尾不该超时")
	}
	got := labels(w.snapshot())
	want := append(expectedLabels(1, 40), "done")
	eqLabels(t, got, want, "StopPump 返回前应把队列全写完，每帧恰好一次")

	if !s.StopPump(time.Second) {
		t.Error("重复 StopPump 应是幂等空操作并返回 true")
	}
	if n := len(w.snapshot()); n != 41 {
		t.Fatalf("重复 StopPump 不该重放帧，实际落盘 %d 帧", n)
	}
	// 停泵是终态：handler 已返回或即将返回，此后迟到的发布者（退订与 Publish 快照遍历的
	// 竞态窗口）只允许被丢帧。交回同步内联写 = 往已归还 net/http 的 ResponseWriter 写字节，
	// 且慢/死客户端会把引擎协程重新 wedge —— 正是泵要消灭的东西。
	nBefore := w.writeCount()
	s.Send("after", nil)
	s.Comment("after-c")
	if got := len(w.snapshot()); got != 41 {
		t.Fatalf("停泵后 Send/Comment 应丢帧，落盘从 41 变成 %d", got)
	}
	if n := w.writeCount(); n != nBefore {
		t.Fatalf("停泵后不得再触碰 ResponseWriter：Write 从 %d 增加到 %d", nBefore, n)
	}
}

// TestPump_StopLeavesNoWriterGoroutine 每连接一个协程，泄漏就是「开几十个页面就涨几十个」：
// StopPump 返回后协程必须已经退出。
func TestPump_StopLeavesNoWriterGoroutine(t *testing.T) {
	time.Sleep(20 * time.Millisecond)
	runtime.GC()
	baseline := runtime.NumGoroutine()

	for i := 0; i < 50; i++ {
		w := newSseWriter()
		s := &Sse{w: w, f: w}
		s.StartPump()
		sendRange(s, 1, 5)
		if !s.StopPump(2 * time.Second) {
			t.Fatalf("第 %d 个连接收尾超时，协程还没退出", i+1)
		}
	}

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if n := runtime.NumGoroutine(); n <= baseline+2 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("50 个连接起停后协程未回收：baseline=%d 现在=%d", baseline, runtime.NumGoroutine())
}

// TestStopPump_DoesNotOutliveStuckWriter 反向契约：写出协程还卡在写连接上时 StopPump
// **不许**提前返回——handler 返回后仍有协程写 ResponseWriter 是 net/http 禁止的用法，
// 那个协程写的字节会落到已被复用的连接上（串台）。
func TestStopPump_DoesNotOutliveStuckWriter(t *testing.T) {
	w := newSseWriter()
	w.block()
	s := &Sse{w: w, f: w}
	s.StartPump()
	sendWithin(t, s, 1, 3, 200*time.Millisecond)
	w.waitEntered(t)

	ret := make(chan bool, 1)
	go func() { ret <- s.StopPump(20 * time.Millisecond) }()
	select {
	case clean := <-ret:
		t.Fatalf("写出协程还卡在 Write 里，StopPump 就返回了（clean=%v）", clean)
	case <-time.After(150 * time.Millisecond):
	}

	w.release()
	select {
	case clean := <-ret:
		if clean {
			t.Error("超过 within 才收尾，应报 clean=false 供调用方记指标")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("放行后 StopPump 仍未返回")
	}
	got := w.awaitLabels(t, 3)
	eqLabels(t, got, expectedLabels(1, 3), "收尾期间排队的帧要尽力写完")
}

// TestStopPump_ConcurrentSenderCannotShareTheWriter 收尾窗口里仍可能有发布者 in-flight
// （总线是在发布者自己的 goroutine 里内联回调订阅者的）。那一刻写出权必须还只属于泵：
// Send 一旦提前切回同步内联写，两个 goroutine 会同时往同一个 ResponseWriter 写字节，
// 帧被劈开 → 前端解析到半截 JSON。判据是「谁先进 Write」，所以这条能稳定变红。
func TestStopPump_ConcurrentSenderCannotShareTheWriter(t *testing.T) {
	w := newSseWriter()
	w.block()
	s := &Sse{w: w, f: w}
	s.StartPump()
	// 三帧都走带超时的发送：泵没起时这条必须在 250ms 内变红，而不是把测试二进制挂到 timeout。
	sendWithin(t, s, 1, 1, 200*time.Millisecond)
	first := w.waitEntered(t)
	if first != "e1" {
		t.Fatalf("泵应先取走 e1 并卡在写里，实际进入 Write 的是 %s", first)
	}
	sendWithin(t, s, 2, 2, 200*time.Millisecond) // 已排队，尚未写出

	stopRet := make(chan bool, 1)
	go func() { stopRet <- s.StopPump(20 * time.Millisecond) }()
	time.Sleep(120 * time.Millisecond) // 越过 within：StopPump 正处在「等协程退出」的收尾等待里
	select {
	case <-stopRet:
		t.Fatal("写还没放行，StopPump 就返回了")
	default:
	}

	// 泵还活着 —— 这一帧只允许进队列，不许自己上手写。
	// 用带超时的发送：实现若提前交还了写出权，这里会走同步内联写并卡在这个被gate住的连接上，
	// 那必须立刻变红，不能把测试二进制挂到 go test 超时。
	sendWithin(t, s, 3, 3, 200*time.Millisecond)

	w.release() // 放行卡住的那个写；此后泵应把 e2、e3 按序写完再退出
	select {
	case <-stopRet:
	case <-time.After(5 * time.Second):
		t.Fatal("放行后 StopPump 没有返回：收尾没等到位")
	}
	// first 已被 waitEntered 取出，接回来才是完整的写出顺序。
	entered := []string{first}
	entered = append(entered, w.drainEntered()...)
	if strings.Join(entered, ",") != "e1,e2,e3" {
		t.Fatalf("写出顺序必须是 e1,e2,e3（唯一写者），实际=%v —— e3 抢跑说明收尾期出现了第二个写者", entered)
	}
	eqLabels(t, labels(w.snapshot()), []string{"e1", "e2", "e3"}, "落盘帧序")
}

// TestSse_WithoutPumpWritesInlineSynchronously 未起泵的连接（状态流等）必须保持改造前的同步语义：
// Send 返回即落盘、无队列、无丢帧计数。这条同时也是「泵没有被默认打开」的守卫。
func TestSse_WithoutPumpWritesInlineSynchronously(t *testing.T) {
	w := newSseWriter()
	s := &Sse{w: w, f: w}

	s.Send("e1", nil)
	s.Comment("keepalive")
	eqLabels(t, labels(w.snapshot()), []string{"e1", "keepalive"}, "同步模式该立即落盘")
	if raw := w.snapshot()[0]; !strings.HasPrefix(raw, "event: e1\ndata: ") || !strings.HasSuffix(raw, "\n\n") {
		t.Fatalf("帧格式必须保持 event/data 双行 + 空行结尾，实际=%q", raw)
	}
	if raw := w.snapshot()[1]; raw != ": keepalive\n\n" {
		t.Fatalf("注释帧格式应为 \": text\\n\\n\"，实际=%q", raw)
	}
	if d := s.PumpDropped(); d != 0 {
		t.Errorf("未起泵不该有丢帧计数，实际 dropped=%d", d)
	}
	if n := w.writeCount(); n != 2 {
		t.Errorf("同步模式每帧一次 Write，实际 %d 次", n)
	}

	w.failFrom(3) // 第 3 次写（e3）失败
	s.Send("e3", nil)
	if !s.Broken() {
		t.Fatal("同步写失败应立刻置 broken")
	}
	s.Send("e4", nil)
	if n := len(w.snapshot()); n != 2 {
		t.Errorf("断链后不得再追加帧，实际落盘 %d 帧", n)
	}
}
