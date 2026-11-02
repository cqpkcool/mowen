package nuphus

// T-24：浏览器单例的启动段不许抱着 m.mu，也不许把失败存成永久状态。
//
// 这两条都不可能在「真启动 Chrome」下验（这台机器上可能根本没装，而且慢），所以启动段
// 做成可注入的 m.launch。用例因此盯的是**接线形状**：
//   - 卡住的启动不能把别的调用（连 Shutdown 走的 close()）一起钉住；
//   - 一次失败之后，下一次调用必须真的重新去启动，而不是拿到一份缓存的坏消息或半成品。

import (
	"context"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// readManagerSource 读一份源码并归一行尾 + 剥行注释。文件名交给调用方，是为了让
// 行尾阳性对照能喂进 t.TempDir() 里那份 CRLF 副本（fence_line_ending_test.go）。
func readManagerSource(t *testing.T, name string) string {
	t.Helper()
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v", name, err)
	}
	src := strings.ReplaceAll(string(raw), "\r\n", "\n")
	// 剥掉行注释再判：本文件多处注释**就是在解释被禁的那个符号**（"旧形状把这段抱在 m.mu 里"），
	// 不剥的话围栏红在自己写下的说明上（同 dao/memory 两处围栏的口径）。
	var b strings.Builder
	for _, line := range strings.Split(src, "\n") {
		if i := strings.Index(line, "//"); i >= 0 {
			line = line[:i]
		}
		b.WriteString(line)
		b.WriteString("\n")
	}
	return b.String()
}

// funcBody 从签名行截到第一列的收尾花括号。
func funcBody(t *testing.T, src, sig string) string {
	t.Helper()
	i := strings.Index(src, sig)
	if i < 0 {
		t.Fatalf("源码里找不到 %s：本围栏的定位需要更新", sig)
	}
	rest := src[i:]
	j := strings.Index(rest, "\n}\n")
	if j < 0 {
		t.Fatalf("%s 的函数体没封口", sig)
	}
	return rest[:j]
}

// TestStuckLaunchDoesNotPinTheManager 判据①：启动卡住时，别的调用照样走得动。
//
// close() 是这里最狠的一条：进程收到 SIGINT/SIGTERM 时 Shutdown 就走它，
// 而旧形状下它排在一次永不返回的启动后面 ⇒ Ctrl-C 都退不干净。
func TestStuckLaunchDoesNotPinTheManager(t *testing.T) {
	entered := make(chan struct{}, 1)
	unblock := make(chan struct{})
	defer close(unblock)

	m := &browserMgr{launch: func() (browserSession, error) {
		bCtx, cancelBrowser := context.WithCancel(context.Background())
		aCtx, cancelAlloc := context.WithCancel(context.Background())
		select {
		case entered <- struct{}{}:
		default:
		}
		<-unblock
		return browserSession{allocCtx: aCtx, cancelAlloc: cancelAlloc, browserCtx: bCtx, cancelBrowser: cancelBrowser}, nil
	}}

	go func() { _ = m.ensure() }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("注入的启动从没被调用：ensure 的锁口径又变了")
	}

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		m.close()
	}()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("一次卡住的启动把 close() 钉住了：所有浏览器工具与进程退出通道一起冻在这里")
	}
}

// TestFailedLaunchIsRetried 判据②：失败不留痕 —— 下一次调用必须真去重启动。
func TestFailedLaunchIsRetried(t *testing.T) {
	var mu sync.Mutex
	attempts := 0
	m := &browserMgr{launch: func() (browserSession, error) {
		mu.Lock()
		attempts++
		first := attempts == 1
		mu.Unlock()
		if first {
			return browserSession{}, context.DeadlineExceeded
		}
		bCtx, cancelBrowser := context.WithCancel(context.Background())
		aCtx, cancelAlloc := context.WithCancel(context.Background())
		return browserSession{allocCtx: aCtx, cancelAlloc: cancelAlloc, browserCtx: bCtx, cancelBrowser: cancelBrowser}, nil
	}}

	if err := m.ensure(); err == nil {
		t.Fatal("首次启动应失败")
	}
	mu.Lock()
	halfBuilt := m.browserCtx
	mu.Unlock()
	if halfBuilt != nil {
		t.Fatal("启动失败却留下了 browserCtx：后续调用会把它当成连好的浏览器")
	}

	if err := m.ensure(); err != nil {
		t.Fatalf("第二次启动应成功，实际拿到缓存的失败：%v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if attempts != 2 {
		t.Fatalf("启动被调用 %d 次，期望 2：一次偶发失败把整族浏览器工具永久关掉", attempts)
	}
	if m.browserCtx == nil {
		t.Fatal("第二次成功后没有装上会话")
	}
	if len(m.tabs) != 1 {
		t.Fatalf("初始标签应有 1 个，实际 %d", len(m.tabs))
	}
}

// TestConcurrentEnsureKeepsExactlyOneSession 判据③：并发冷启动只留一份 Chrome。
//
// 「两次启动都进到 launcher 里」这一步同时是判据①的正向证据：旧形状下第二次
// 会卡在 m.mu 上，永远等不到第二个信号。
func TestConcurrentEnsureKeepsExactlyOneSession(t *testing.T) {
	const racers = 2
	entered := make(chan struct{}, racers)
	unblock := make(chan struct{})
	var release sync.Once
	releaseAll := func() { release.Do(func() { close(unblock) }) }
	defer releaseAll()

	var mu sync.Mutex
	var made []browserSession
	m := &browserMgr{launch: func() (browserSession, error) {
		bCtx, cancelBrowser := context.WithCancel(context.Background())
		aCtx, cancelAlloc := context.WithCancel(context.Background())
		mu.Lock()
		made = append(made, browserSession{allocCtx: aCtx, cancelAlloc: cancelAlloc, browserCtx: bCtx, cancelBrowser: cancelBrowser})
		mu.Unlock()
		select {
		case entered <- struct{}{}:
		default:
		}
		<-unblock
		return browserSession{allocCtx: aCtx, cancelAlloc: cancelAlloc, browserCtx: bCtx, cancelBrowser: cancelBrowser}, nil
	}}

	var wg sync.WaitGroup
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := m.ensure(); err != nil {
				t.Errorf("ensure 失败：%v", err)
			}
		}()
	}
	for i := 0; i < racers; i++ {
		select {
		case <-entered:
		case <-time.After(2 * time.Second):
			releaseAll()
			t.Fatalf("只有 %d 次启动进到 launcher：并发的那条又被锁钉住了", i)
		}
	}
	releaseAll()
	wg.Wait()

	mu.Lock()
	defer mu.Unlock()
	if len(made) != racers {
		t.Fatalf("launcher 返回 %d 次，期望 %d", len(made), racers)
	}
	cancelled := 0
	for _, s := range made {
		select {
		case <-s.browserCtx.Done():
			cancelled++
		default:
		}
	}
	if cancelled != racers-1 {
		t.Fatalf("%d 份会话被收掉，期望 %d：多出来的那份 Chrome 会挂在后台（0 = 双检没接住）",
			cancelled, racers-1)
	}
}

// TestAwaitWithDeadlineReleasesTheWorker 判据④：超时不留下卡死的协程（done 必须带缓冲）。
func TestAwaitWithDeadlineReleasesTheWorker(t *testing.T) {
	const rounds = 5
	base := runtime.NumGoroutine()

	for i := 0; i < rounds; i++ {
		unblock := make(chan struct{})
		timedOut := false
		err := awaitWithDeadline(func() error {
			<-unblock
			return nil
		}, 10*time.Millisecond, func() { timedOut = true })
		if err == nil || !strings.Contains(err.Error(), "没连上") {
			close(unblock)
			t.Fatalf("超时应当如实报错，实际 err=%v", err)
		}
		if !timedOut {
			close(unblock)
			t.Fatal("超时没有拆掉半成品")
		}
		close(unblock) // fn 在超时之后才回来：这条协程必须能收场
	}

	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > base && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > base {
		t.Fatalf("超时后还剩 %d-n=%d 条协程没退出：done 没缓冲，迟到的返回值没人接", n, n-base)
	}
}

// TestEnsureRelaunchesAfterBrowserDies 判据⑥：浏览器被用户关闭/崩溃后必须自愈重拉。
//
// 这是真实现场：首次执行正常（浏览器弹出），用户关掉窗口后，第二次执行整族浏览器工具
// 在 1ms 内报 context canceled。根因是旧 ensure 只查 `m.browserCtx != nil`——浏览器
// 进程退出会取消底层 context 但指针仍非 nil，于是把死掉的 context 交出去。
// 新 ensure 同时查 `m.browserCtx.Err() == nil`，并在检测到死浏览器时清掉陈旧句柄重拉。
func TestEnsureRelaunchesAfterBrowserDies(t *testing.T) {
	var mu sync.Mutex
	var made []browserSession
	m := &browserMgr{launch: func() (browserSession, error) {
		bCtx, cancelBrowser := context.WithCancel(context.Background())
		aCtx, cancelAlloc := context.WithCancel(context.Background())
		mu.Lock()
		made = append(made, browserSession{allocCtx: aCtx, cancelAlloc: cancelAlloc, browserCtx: bCtx, cancelBrowser: cancelBrowser})
		mu.Unlock()
		return browserSession{allocCtx: aCtx, cancelAlloc: cancelAlloc, browserCtx: bCtx, cancelBrowser: cancelBrowser}, nil
	}}

	if err := m.ensure(); err != nil {
		t.Fatalf("首次 ensure 应成功：%v", err)
	}
	// 模拟浏览器被用户关闭/崩溃：底层 context 被取消。
	mu.Lock()
	if len(made) == 0 {
		mu.Unlock()
		t.Fatal("从未启动过浏览器")
	}
	dead := made[0]
	mu.Unlock()
	dead.cancelBrowser()
	dead.cancelAlloc()

	// 第二次 ensure：必须检测到死浏览器并重拉，而不是返回一份死掉的上下文。
	if err := m.ensure(); err != nil {
		t.Fatalf("浏览器死后 ensure 应重拉成功：%v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if m.browserCtx == nil {
		t.Fatal("重拉后未装上会话")
	}
	if m.browserCtx.Err() != nil {
		t.Fatal("重拉后拿到的仍是死掉的 context：ensure 没检测到浏览器已死，旧现场会复现")
	}
	if len(made) != 2 {
		t.Fatalf("启动被调用 %d 次，期望 2：死浏览器没触发重拉", len(made))
	}
}

// TestFence_LaunchLivesOutsideEnsure 判据⑤：形状围栏。
//
// 行为用例抓不到「有人把 chromedp.Run 又搬回 ensure 里」——搬回去之后测试用的注入启动
// 仍然不进锁，只有真启动才会冻人。所以这里直接钉源码。
func TestFence_LaunchLivesOutsideEnsure(t *testing.T) {
	src := readManagerSource(t, "manager.go")
	body := funcBody(t, src, "func (m *browserMgr) ensure() error {")

	for _, forbid := range []string{"chromedp.Run(", "chromedp.NewContext(", "context.Background()"} {
		if strings.Contains(body, forbid) {
			t.Fatalf("ensure 里出现了 %s：启动段必须留在可注入的 launchChrome 里，锁只保护赋值", forbid)
		}
	}
	if strings.Contains(src, "m.err") {
		t.Fatal("manager.go 还在用 m.err：启动失败一旦进字段就只有 close() 能清，一次偶发失败会永久关掉 23 个浏览器工具")
	}
	if !strings.Contains(body, "m.launch()") {
		t.Fatal("ensure 没有走 m.launch()：启动段又变成不可注入的硬调用")
	}
}
