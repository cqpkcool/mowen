// HTTP 服务生命周期的行为用例。
//
// 这一格要验的是「退出时 HTTP 真的停了」—— 一句 Shutdown 是不够的：
// Shutdown 等的是「连接变 idle 或关闭」，而页面那条 EventSource（/api/status-stream，
// 全页生命周期）永远不 idle，于是它会耗尽预算**撒手返回，连接还活着**。
// 真机上的形状是「每次退出都白等满 2 秒，而服务并没有真的停」。
// 所以下面每一条判的都是**结果**（连接被关 / 端口不再应答），不是「调过 Stop 这件事」。
//
// 全部走随机端口（port 0），不起真服务、不读真库：这一族要验的是关停语义，
// 与路由、业务 handler 无关。

package impl

import (
	"errors"
	"net"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

// hangingHandler 一条永不 idle 的长连接：响应头写完就挂住，直到请求上下文被取消。
// 形状就是页面那条 SSE —— 它决定了 Shutdown 那一档预算必然被耗尽。
func hangingHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	<-r.Context().Done()
}

// dialStream 拨上去并把请求发出去，返回那条已经在处理中的连接。
//
// 判「请求已在处理中」靠的是读到响应头那一个字节：只发出请求不算 —— 那时连接在服务端
// 眼里还是 idle 的，Shutdown 会顺手把它收掉，这条用例就变成空转了。
func dialStream(t *testing.T, addr string) net.Conn {
	t.Helper()
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("连不上 %s：%v", addr, err)
	}
	req := "GET /hang HTTP/1.1\r\nHost: " + addr + "\r\n\r\n"
	if _, err := c.Write([]byte(req)); err != nil {
		_ = c.Close()
		t.Fatalf("请求写不进去：%v", err)
	}
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	one := make([]byte, 1)
	if _, err := c.Read(one); err != nil {
		_ = c.Close()
		t.Fatalf("没读到响应头（连接还没进入处理中，这条用例会空转）：%v", err)
	}
	_ = c.SetReadDeadline(time.Time{})
	return c
}

// TestStopReallyClosesLongLivedConnection 长连接必须在 Stop 之后被服务端关掉。
//
// 这条是整族的判据本体：少了 Stop 里那句 Close，这里读到的是**读超时**而不是 EOF ——
// 连接还开着，HTTP 就没有真的停。所以判的是错误的**种类**，不只是「有没有错误」。
func TestStopReallyClosesLongLivedConnection(t *testing.T) {
	srv := New("127.0.0.1", 0, http.HandlerFunc(hangingHandler), nil)
	if err := srv.Start(); err != nil {
		t.Fatalf("Start 失败：%v", err)
	}
	addr := srv.BaseURL()
	c := dialStream(t, addr[len("http://"):])
	defer func() { _ = c.Close() }()

	stopped := make(chan struct{})
	go func() { srv.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(stopGrace + stopServeWait + 2*time.Second):
		t.Fatal("Stop 没有在「优雅预算 + 等协程 + 2s 余量」内返回：整条退出链会被这一句挂住")
	}

	// 先把响应头剩下的那些字节读干净：它们还躺在内核缓冲区里，直接判第一次 Read 会读到
	// 残留数据而误报「连接还开着」。要判的是**最终**那个错误的种类。
	_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 512)
	var err error
	for {
		if _, err = c.Read(buf); err != nil {
			break
		}
	}
	if err == nil {
		t.Fatal("读不到头也读不到尾，这条用例没有区分力")
	}
	var nerr net.Error
	if errors.As(err, &nerr) && nerr.Timeout() {
		t.Fatal("Stop 之后长连接仍开着（读到的是超时而不是 EOF）：少了那句强制 Close，这一格就是原缺陷")
	}
}

// TestStopRunsHookAfterHttpIsDown 钩子必须跑在「端口已经没人应答」之后。
//
// 顺序反了的表现：关线程池时还有请求在往里投，池子收完才关 HTTP 的中间那段会漏掉收尾。
func TestStopRunsHookAfterHttpIsDown(t *testing.T) {
	srv := New("127.0.0.1", 0, http.HandlerFunc(hangingHandler), nil)
	if err := srv.Start(); err != nil {
		t.Fatalf("Start 失败：%v", err)
	}
	addr := srv.BaseURL()
	c := dialStream(t, addr[len("http://"):])
	defer func() { _ = c.Close() }()

	var answered atomic.Bool
	srv.onStop = func() {
		conn, err := net.DialTimeout("tcp", addr[len("http://"):], 300*time.Millisecond)
		if err == nil {
			answered.Store(true)
			_ = conn.Close()
		}
	}
	srv.Stop()
	if answered.Load() {
		t.Error("onStop 跑的时候端口还在应答：钩子排在 HTTP 收完之前，收尾顺序是反的")
	}
}

// TestStopIsIdempotent 幂等不是锦上添花：退出序列上 Stop 会被走到两次
// （收尾序列里那一次 + Start 之后挂着的那句 defer），钩子多跑一次就要关两次线程池。
func TestStopIsIdempotent(t *testing.T) {
	var calls int32
	srv := New("127.0.0.1", 0, http.HandlerFunc(hangingHandler), func() { atomic.AddInt32(&calls, 1) })
	if err := srv.Start(); err != nil {
		t.Fatalf("Start 失败：%v", err)
	}
	srv.Stop()
	srv.Stop()
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Errorf("onStop 跑了 %d 次，期望恰好 1 次（重复 Stop 必须空转）", got)
	}
	// 收完之后 BaseURL 仍要说得出刚才那个地址：「已停止」那句日志与晚到的状态读取要用它。
	if srv.BaseURL() == "http://127.0.0.1:0" {
		t.Error("Stop 之后 BaseURL 退化成端口 0：收尾日志与托盘那行状态会读到一个假地址")
	}
}

// TestStopWithoutStartIsSafe 没起过就收尾（启动失败那条路上 defer 会走到）：不许 panic、不许挂住。
func TestStopWithoutStartIsSafe(t *testing.T) {
	srv := New("127.0.0.1", 0, http.HandlerFunc(hangingHandler), nil)
	done := make(chan struct{})
	go func() { srv.Stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("没 Start 过的 Stop 挂住了：启动失败那条路会把进程钉在退出前")
	}
}
