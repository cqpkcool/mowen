package nuphus

// #90A 的行为判据：交还浏览器句柄那一段。
//
// 靶子（本机实测，探针 scratch/brkill/probea）：一次 chromedp 启动留下的 Chrome 是**真子进程**，
// 父进程退出时不会跟着走 —— 探针里父进程一退，屏幕上立刻留下 10 个 chrome.exe。
// 以前负责收它们的是 nuphus 自己在 init 里挂的一条 signal.Notify，而桌面那两条出口
// （托盘「退出」、关掉原生窗口）根本不产生真信号，于是那条注册从来没起过作用。
//
// 现在收尸挂在宿主唯一的收尾链上（接线由 internal/app/desktop_exit_fence_test.go 钉，
// 「别的包不许再挂一条信号注册」由同一份文件的整类判据钉）。这一份钉的是 close() 自己的
// 四条语义，它们各自对应一种会**静默**发生的坏形状：
//   ① 卡住的收尸不许钉住调用方 —— 否则「退出进程」这件事又交回给陌生子进程的心情；
//   ② 没起过浏览器时连一秒都不许花 —— 那是绝大多数启动路径；
//   ③ 交还只跑一次，句柄摘下来就清空；
//   ④ 交还有顺序 —— 分配器取消时等的是自己那批 target 协程收工。
//
// 全程不碰真 Chrome：启动段与收尸段本来就是可注入字段（与 manager_launch_test.go 同一个理由）。

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"
)

// withReapWait 临时调小收尾上限，用例结束后原样放回。
// 不调小的话判据①只能靠真等满三秒来验 —— 那种断言在一台忙起来的机器上会自己变红。
func withReapWait(t *testing.T, d time.Duration) {
	t.Helper()
	old := browserReapWait
	browserReapWait = d
	t.Cleanup(func() { browserReapWait = old })
}

// recorder 把「哪一份句柄被交还了、按什么顺序」记成一张表。
type recorder struct {
	mu    sync.Mutex
	order []string
}

func (r *recorder) note(name string) context.CancelFunc {
	return func() {
		r.mu.Lock()
		r.order = append(r.order, name)
		r.mu.Unlock()
	}
}

func (r *recorder) got() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string{}, r.order...)
}

// newStartedMgr 装配一个「起过一次浏览器」的 browserMgr：三份句柄（标签 / 浏览器 / 分配器）
// 各带一个记录器，reap 由用例给。
func newStartedMgr(t *testing.T, reap func(browserHandles), r *recorder) *browserMgr {
	bCtx, cancelBrowserReal := context.WithCancel(context.Background())
	aCtx, cancelAllocReal := context.WithCancel(context.Background())
	t.Cleanup(func() { cancelBrowserReal(); cancelAllocReal() })
	return &browserMgr{
		launch:        func() (browserSession, error) { panic("这条用例不该触发启动") },
		reap:          reap,
		tabs:          []tabEntry{{ctx: bCtx, cancel: r.note("tab")}},
		current:       0,
		browserCtx:    bCtx,
		cancelBrowser: r.note("browser"),
		allocCtx:      aCtx,
		cancelAlloc:   r.note("alloc"),
	}
}

// TestWedgedReapDoesNotPinTheCaller 判据①：收尸永不返回时，close() 必须到点就放手。
func TestWedgedReapDoesNotPinTheCaller(t *testing.T) {
	withReapWait(t, 200*time.Millisecond)
	var r recorder
	m := newStartedMgr(t, func(browserHandles) { select {} }, &r)

	done := make(chan struct{})
	go func() { defer close(done); m.close() }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("一次卡住的收尸把调用方钉住了：宿主整条退出序列冻在这里，用户只能强杀")
	}
	if got := r.got(); len(got) != 0 {
		t.Errorf("没等 reap 却自己把句柄取消了（%v）：close() 里藏了第二条收尸路径", got)
	}
}

// TestCloseWithoutHandlesDoesNotSpendTheWait 判据②：没起过浏览器时不进入等待。
//
// 这条看着像「优化」，其实不是：绝大多数进程这辈子没碰过浏览器工具，而收尾链上是**同步**的。
// 少了那个空集早退，要么每次退出白等一个上限，要么 reap 一卡就把整条链钉死。
func TestCloseWithoutHandlesDoesNotSpendTheWait(t *testing.T) {
	called := false
	m := &browserMgr{reap: func(browserHandles) { called = true; select {} }}

	started := time.Now()
	m.close()
	elapsed := time.Since(started)

	if called {
		t.Error("从没起过浏览器却仍然去收尸：close 的入参集合没判空")
	}
	if elapsed > 100*time.Millisecond {
		t.Fatalf("空集合也花了 %s：收尾链上白等一整个上限", elapsed)
	}
}

// TestCloseIsIdempotentAndReapsOnce 判据③：句柄摘下来就清空，第二次 close() 不再交还第二次。
//
// 幂等不是锦上添花：Shutdown 在宿主的退出序列里可能被多条路走到（信号、托盘、窗口关闭），
// 第二次若拿同一批 cancel 再走一遍，chromedp 的分配器会在已经删掉的 user-data-dir 上重来一次。
func TestCloseIsIdempotentAndReapsOnce(t *testing.T) {
	withReapWait(t, time.Second)
	var mu sync.Mutex
	var batches []int
	var r recorder
	m := newStartedMgr(t, func(h browserHandles) {
		mu.Lock()
		batches = append(batches, len(h.cancels))
		mu.Unlock()
	}, &r)

	m.close()
	m.close()

	mu.Lock()
	batchesSeen := append([]int{}, batches...)
	mu.Unlock()
	if len(batchesSeen) != 1 {
		t.Fatalf("收尸跑了 %d 次（应为 1）：%v —— 第二次拿的是没清空的旧句柄", len(batchesSeen), batchesSeen)
	}
	if batchesSeen[0] != 3 {
		t.Errorf("一次交还了 %d 份句柄（应为 3：标签、浏览器、分配器）", batchesSeen[0])
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tabs != nil || m.browserCtx != nil || m.cancelAlloc != nil {
		t.Error("close() 没清空字段：下一次 ensure 会拿到一个已经被取消掉的会话")
	}
}

// TestCancelAllReleasesChildrenBeforeAllocator 判据④：默认收尸按「标签 → 浏览器 → 分配器」取消。
// 分配器取消时等的是自己那批 target 协程收工；先收 parent 就是把那句话留给一个还挂着孩子的进程。
func TestCancelAllReleasesChildrenBeforeAllocator(t *testing.T) {
	withReapWait(t, time.Second)
	var r recorder
	m := newStartedMgr(t, cancelAll, &r)
	m.close()
	if got := r.got(); !reflect.DeepEqual(got, []string{"tab", "browser", "alloc"}) {
		t.Errorf("交还顺序是 %v，期望 [tab browser alloc]", got)
	}
}

// TestShutdownReapsTheSharedSingleton 判据⑤：包级那个 Shutdown 真的通向 bm。
// 这条断的是「导出入口 ↔ 单例」的接线：Shutdown 写成空函数时，本包其余用例全绿，
// 而桌面上那个 Chrome 一个都不会少。
func TestShutdownReapsTheSharedSingleton(t *testing.T) {
	withReapWait(t, time.Second)
	oldLaunch, oldReap := bm.launch, bm.reap
	oldTabs, oldBrowserCtx, oldCancelBrowser := bm.tabs, bm.browserCtx, bm.cancelBrowser
	oldAllocCtx, oldCancelAlloc := bm.allocCtx, bm.cancelAlloc
	var r recorder
	bm.launch = func() (browserSession, error) { panic("这条用例不该触发启动") }
	bm.reap = cancelAll
	bm.tabs = []tabEntry{{ctx: context.Background(), cancel: r.note("tab")}}
	bm.cancelBrowser = r.note("browser")
	bm.cancelAlloc = r.note("alloc")
	t.Cleanup(func() {
		bm.launch, bm.reap = oldLaunch, oldReap
		bm.tabs, bm.browserCtx, bm.cancelBrowser = oldTabs, oldBrowserCtx, oldCancelBrowser
		bm.allocCtx, bm.cancelAlloc = oldAllocCtx, oldCancelAlloc
	})

	Shutdown()

	if got := r.got(); !reflect.DeepEqual(got, []string{"tab", "browser", "alloc"}) {
		t.Errorf("Shutdown() 之后交还的是 %v，期望 [tab browser alloc]（空的话就是根本没通向 bm）", got)
	}
}
