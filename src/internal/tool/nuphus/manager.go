package nuphus

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/mowen/mowen-go/src/internal/common"
)

// browserHandles 一次成功启动交出来的、进程退出时必须还回去的外部资源。
//
// 收成一组而不是三个散字段：收尾要判的是「这一份到底有没有东西可收」，
// 一个空集合就是「这个进程从没碰过浏览器」，那种情况下连等一秒都不该花。
type browserHandles struct {
	cancels []context.CancelFunc
}

// cancelAll 是默认的收尸：按「标签 → 浏览器 → 分配器」的顺序逐个取消。
//
// 顺序要紧的是最后那一步：分配器（ExecAllocator）的取消会真的 Kill Chrome 并删掉临时
// user-data-dir，而它等的是自己那批 target 协程收工 —— 先收 children 才轮得到它。
func cancelAll(h browserHandles) {
	for _, c := range h.cancels {
		if c != nil {
			c()
		}
	}
}

// browserMgr 管理一个常驻的 Chrome 实例（chromedp），供 23 个浏览器工具共享。
//
// 浏览器会话需跨多次工具调用保留，因此子进程惰性拉起、常驻；多标签用 chromedp 的
// context 机制管理。进程退出时由宿主的收尾序列调用 Shutdown 回收（不是本包自己听信号）。
type browserMgr struct {
	// launch 是「拉起 Chrome 并连上初始标签」那一段，单列成字段只为一件事：用例可以注入
	// 一个永不返回的启动，来证明 ensure 没把它抱在锁里（真启动既慢又不可靠，等不到那个窗口）。
	launch func() (browserSession, error)
	// reap 是「交还一次启动留下的外部句柄」那一段，同理单列：用例可以注入一个永不返回的
	// 收尸，来证明 close() 不会把宿主整条退出序列钉住（真 Chrome 卡住没法复现）。
	reap func(browserHandles)

	mu            sync.Mutex
	allocCtx      context.Context
	cancelAlloc   context.CancelFunc
	browserCtx    context.Context
	cancelBrowser context.CancelFunc
	tabs          []tabEntry
	current       int
}

// browserSession 一次成功启动交回来的全部句柄；失败时什么都不返回（也就没有任何东西可缓存）。
type browserSession struct {
	allocCtx      context.Context
	cancelAlloc   context.CancelFunc
	browserCtx    context.Context
	cancelBrowser context.CancelFunc
}

type tabEntry struct {
	ctx    context.Context
	cancel context.CancelFunc
}

var bm = &browserMgr{launch: launchChrome, reap: cancelAll}

// browserOpts 构造 chromedp 执行分配器选项。
// 默认以可见窗口启动（便于用户观察自动化过程）；设 NUPHUS_HEADLESS=1 则 headless（适合服务端/测试面板）。
// 可用 NUPHUS_CHROME_PATH 指定 Chrome 可执行文件路径。
func browserOpts() []chromedp.ExecAllocatorOption {
	headless := os.Getenv("NUPHUS_HEADLESS") == "1" || os.Getenv("NUPHUS_HEADLESS") == "true"
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.Flag("headless", headless),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("no-first-run", true),
		chromedp.Flag("no-default-browser-check", true),
	)
	if p := os.Getenv("NUPHUS_CHROME_PATH"); p != "" {
		opts = append(opts, chromedp.ExecPath(p))
	}
	return opts
}

// ensure 惰性启动浏览器（含一个初始标签）。
//
// 锁只保护赋值，启动段一律在锁外：`bm` 是包级单例，23 个浏览器工具和所有 worker 共用它，
// 而一次冷启动可能几十秒都不返回（用户自己开着同一个 user-data-dir 时尤其久）。
// 旧形状把这段抱在 m.mu 里 ⇒ 卡住的不只是这一次调用：所有 ensure、所有 tab 操作、
// 连进程退出时的 Shutdown 一起钉死，而卡住的那个调用方手里还握着该 worker 的闸门、
// sem 名额和产出窗口，那一轮就再也回不来。
func (m *browserMgr) ensure() error {
	m.mu.Lock()
	// 光看指针非 nil 不够：用户手动关掉浏览器窗口（或浏览器崩溃）后，Chrome 进程退出，
	// chromedp 的分配器会取消 allocCtx 并级联取消 browserCtx，但 m.browserCtx 这个指针
	// 仍非 nil。此时若直接把它当「已就绪」交出去，chromedp.Run 会立刻返回 context canceled
	// （现象：首次执行正常、浏览器弹出，用户关掉后再跑整族浏览器工具 1ms 内全报
	// 「context canceled」）。必须同时确认底层 context 真的还活着。
	ready := m.browserCtx != nil && m.browserCtx.Err() == nil
	m.mu.Unlock()
	if ready {
		return nil
	}
	// 浏览器从未启动，或已被关闭/崩溃（context 已取消）→ 先清掉陈旧句柄再重拉，
	// 否则并发双检 `m.browserCtx != nil` 会误判、把新拉起的会话错杀成多余的 Chrome。
	m.mu.Lock()
	m.browserCtx = nil
	m.cancelBrowser = nil
	m.allocCtx = nil
	m.cancelAlloc = nil
	m.tabs = nil
	m.current = 0
	m.mu.Unlock()

	sess, err := m.launch()
	if err != nil {
		// 不写进字段：一次偶发的启动失败（Chrome 正在更新、上一次没退干净）
		// 不该把整族浏览器工具永久关掉 —— 旧形状存下 m.err 之后只有 close() 能清。
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.browserCtx != nil {
		// 并发下别人已经连上了：收掉自己这一份，别让第二个 Chrome 挂在后台。
		sess.cancelBrowser()
		sess.cancelAlloc()
		return nil
	}
	m.allocCtx, m.cancelAlloc = sess.allocCtx, sess.cancelAlloc
	m.browserCtx, m.cancelBrowser = sess.browserCtx, sess.cancelBrowser
	m.tabs = []tabEntry{{ctx: sess.browserCtx, cancel: sess.cancelBrowser}}
	m.current = 0
	return nil
}

// chromeLaunchTimeout 是「连上浏览器」这一段的上界。不是给用户调的旋钮（故不成配置项）：
// 定的是「一次冷启动最多让整族浏览器工具等多久」。60s 够容纳慢磁盘上的首次拉起，
// 又保证真卡住的启动最迟 60s 后如实报错，而不是让调用方永远回不来。
const chromeLaunchTimeout = 60 * time.Second

// browserReapWait 是「等 Chrome 真的退干净」这一段的上界，与上面那条启动上界配成一对：
// 启动慢是体验问题，收尾慢是**能不能退出进程**的问题。
//
// 为什么是 3s：chromedp 的分配器取消走的是「Kill 进程 + 删临时 user-data-dir」，正常一秒内完事；
// 三秒还没回来的一定是卡死（Chrome 自己挂着、目录被别的进程占着），那种情况下继续等多久都一样，
// 而用户手里已经没有别的把手了 —— 托盘、窗口、服务都在等同一条收尾序列。
//
// 写成 var 而不是常量：用例要能把它调小来判「到点真的会放人走」，而不是真等满三秒。
var browserReapWait = 3 * time.Second

// launchChrome 拉起 Chrome 并连上初始标签。
//
// 上界走「另起一条协程 + 到点把浏览器拆掉」，而不是 context.WithTimeout(browserCtx)：
// chromedp 自己在 Run 的注释里写明给**第一次** Run 加 ctx 超时是错的 —— 初始 target 的
// run 协程挂在同一个 ctx 上（attachTarget 里的 go c.Target.run(ctx)），超时一到整条浏览器就废了。
func launchChrome() (browserSession, error) {
	// 设了 NUPHUS_CDP_URL 就挂到已经运行的 Chrome（--remote-debugging-port 暴露的 DevTools 端点），
	// 不再自己拉起二进制——对应 agent-browser 的 AGENT_BROWSER_CDP 能力，纯 Go 实现。
	if url := os.Getenv("NUPHUS_CDP_URL"); url != "" {
		allocCtx, cancelAlloc := chromedp.NewRemoteAllocator(context.Background(), url)
		browserCtx, cancelBrowser := chromedp.NewContext(allocCtx)
		watchdog := func() {
			cancelBrowser()
			cancelAlloc()
		}
		if err := awaitWithDeadline(func() error { return chromedp.Run(browserCtx) }, chromeLaunchTimeout, watchdog); err != nil {
			watchdog()
			return browserSession{}, fmt.Errorf("连接已有 Chrome(%s) 失败（请确认该 Chrome 已带 --remote-debugging-port 启动）: %w", url, err)
		}
		return browserSession{allocCtx: allocCtx, cancelAlloc: cancelAlloc, browserCtx: browserCtx, cancelBrowser: cancelBrowser}, nil
	}

	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), browserOpts()...)
	browserCtx, cancelBrowser := chromedp.NewContext(allocCtx)
	watchdog := func() {
		cancelBrowser()
		cancelAlloc()
	}
	if err := awaitWithDeadline(func() error { return chromedp.Run(browserCtx) }, chromeLaunchTimeout, watchdog); err != nil {
		watchdog()
		return browserSession{}, fmt.Errorf("启动 Chrome 失败（请确认已安装 Chrome 且可被发现，或用 NUPHUS_CHROME_PATH 指定）: %w", err)
	}
	return browserSession{allocCtx: allocCtx, cancelAlloc: cancelAlloc, browserCtx: browserCtx, cancelBrowser: cancelBrowser}, nil
}

// awaitWithDeadline 在 deadline 内等 fn；超时先跑 onTimeout（把没连上的东西拆掉）再报超时。
// done 带缓冲：超时后 fn 迟到的返回值有人接，那条协程才不会永久挂着（同 T-25 的教训）。
func awaitWithDeadline(fn func() error, deadline time.Duration, onTimeout func()) error {
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(deadline):
		onTimeout()
		return fmt.Errorf("超过 %s 没连上，已放弃这次启动", deadline)
	}
}

// currentTab 返回当前标签的 chromedp context（确保浏览器已启动）。
func (m *browserMgr) currentTab() (context.Context, error) {
	if err := m.ensure(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.current < 0 || m.current >= len(m.tabs) {
		return nil, fmt.Errorf("当前标签索引越界")
	}
	return m.tabs[m.current].ctx, nil
}

// newTab 打开新标签（可选导航到 url），并切换为当前标签。
func (m *browserMgr) newTab(url string) (context.Context, error) {
	if err := m.ensure(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	tabCtx, cancel := chromedp.NewContext(m.browserCtx)
	m.tabs = append(m.tabs, tabEntry{ctx: tabCtx, cancel: cancel})
	m.current = len(m.tabs) - 1
	m.mu.Unlock()
	if url != "" {
		if err := chromedp.Run(tabCtx, chromedp.Navigate(url)); err != nil {
			return nil, err
		}
	}
	return tabCtx, nil
}

// listTabs 列举所有标签（索引、URL、标题）。
func (m *browserMgr) listTabs() ([]map[string]any, error) {
	if err := m.ensure(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	browserCtx := m.browserCtx
	m.mu.Unlock()
	var infos []*target.Info
	if err := chromedp.Run(browserCtx, chromedp.ActionFunc(func(ctx context.Context) error {
		var err error
		infos, err = target.GetTargets().Do(ctx)
		return err
	})); err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(infos))
	for i, t := range infos {
		if t.Type != "page" {
			continue
		}
		out = append(out, map[string]any{
			"index": i,
			"url":   t.URL,
			"title": t.Title,
		})
	}
	return out, nil
}

// switchTab 按索引切换到已有标签。
func (m *browserMgr) switchTab(index int) error {
	if err := m.ensure(); err != nil {
		return err
	}
	m.mu.Lock()
	browserCtx := m.browserCtx
	m.mu.Unlock()
	var infos []*target.Info
	if err := chromedp.Run(browserCtx, chromedp.ActionFunc(func(ctx context.Context) error {
		var err error
		infos, err = target.GetTargets().Do(ctx)
		return err
	})); err != nil {
		return err
	}
	pages := make([]target.ID, 0)
	for _, t := range infos {
		if t.Type == "page" {
			pages = append(pages, t.TargetID)
		}
	}
	if index < 0 || index >= len(pages) {
		return fmt.Errorf("标签索引越界: %d（共 %d 个）", index, len(pages))
	}
	tabCtx, cancel := chromedp.NewContext(browserCtx, chromedp.WithTargetID(pages[index]))
	m.mu.Lock()
	m.tabs = append(m.tabs, tabEntry{ctx: tabCtx, cancel: cancel})
	m.current = len(m.tabs) - 1
	m.mu.Unlock()
	return nil
}

// activateTabByURL 实现「已打开就复用、不新开标签」的开页规则（用户 2026-11-08）：
// 浏览器健康且已存在同 URL 的页面标签 → 激活它并返回其 chromedp context（reused=true），
// 不新建标签；否则返回 (nil,false,nil)，由调用方决定导航当前标签还是新建标签。
//
// 不走 switchTab：listTabs 返回的 index 是原始 infos 下标，而 switchTab 把它当
// 过滤后的 pages 下标，两者不一致会切错标签；这里直接按 TargetID 激活，绕开该坑。
func (m *browserMgr) activateTabByURL(rawURL string) (context.Context, bool, error) {
	m.mu.Lock()
	browserCtx := m.browserCtx
	m.mu.Unlock()
	if browserCtx == nil || browserCtx.Err() != nil {
		return nil, false, nil
	}
	var infos []*target.Info
	if err := chromedp.Run(browserCtx, chromedp.ActionFunc(func(ctx context.Context) error {
		var e error
		infos, e = target.GetTargets().Do(ctx)
		return e
	})); err != nil {
		// 探测失败不致命：交给调用方新建（等同于「失联则关闭重新打开」的兜底）
		return nil, false, nil
	}
	for _, t := range infos {
		if t.Type != "page" {
			continue
		}
		if sameTabURL(t.URL, rawURL) {
			if err := chromedp.Run(browserCtx, chromedp.ActionFunc(func(ctx context.Context) error {
				return target.ActivateTarget(t.TargetID).Do(ctx)
			})); err != nil {
				continue
			}
			tabCtx, cancel := chromedp.NewContext(browserCtx, chromedp.WithTargetID(t.TargetID))
			m.mu.Lock()
			m.tabs = append(m.tabs, tabEntry{ctx: tabCtx, cancel: cancel})
			m.current = len(m.tabs) - 1
			m.mu.Unlock()
			return tabCtx, true, nil
		}
	}
	return nil, false, nil
}

// close 交还一次启动留下的全部外部句柄，并保证调用方一定回得来。
//
// 两件事都是这一族的规矩，不是风格：
//
//  1. 锁只保护「把句柄摘下来并把字段清空」，取消本身在锁外跑。旧形状把 cancel 抱在 m.mu 里，
//     而 chromedp 的分配器取消要等它自己那批 target 协程收工 —— 一次卡住的 Chrome 就把
//     所有 tab 操作、连下一次 ensure 一起钉死（和启动段抱锁是同一件事的两个方向）。
//  2. 等收尸要有上限（browserReapWait）。#89 那条在这里一字不改地成立：收尾链上没有上限的
//     等待 = 把「退出进程」这件事交给一个陌生子进程的心情。
//
// 清空字段顺带给了幂等：第二次 close() 拿到的是空集合，一句「没起过浏览器」都不必说。
func (m *browserMgr) close() {
	m.mu.Lock()
	h := browserHandles{}
	for _, t := range m.tabs {
		if t.cancel != nil {
			h.cancels = append(h.cancels, t.cancel)
		}
	}
	if m.cancelBrowser != nil {
		h.cancels = append(h.cancels, m.cancelBrowser)
	}
	if m.cancelAlloc != nil {
		h.cancels = append(h.cancels, m.cancelAlloc)
	}
	m.tabs = nil
	m.browserCtx = nil
	m.cancelBrowser = nil
	m.allocCtx = nil
	m.cancelAlloc = nil
	m.current = 0
	m.mu.Unlock()

	if len(h.cancels) == 0 {
		return
	}
	// 上限走那一条已经存在的机制（awaitWithDeadline：另起协程 + 到点如实报），而不是这里再写第二条
	// select —— 同一族里两套「有上限的等待」必然只会剩下其中一套被加固。onTimeout 是空的：
	// 要拆的东西正是这段没跑完的收尸本身，到点之后没有别的东西可拆，只是不再等它。
	if err := awaitWithDeadline(func() error { m.reap(h); return nil }, browserReapWait, func() {}); err != nil {
		// 宁可留一个孤立的 Chrome 窗口，也不能让整台机器退不出去 —— 而这一行日志是唯一能把
		// 「屏幕上那个还开着的窗口是谁留下的」指认出来的证据。
		common.LogOf("Nuphus").Warnf("[browser] %s 内没能让 Chrome 退干净，先收工了；屏幕上可能还留着一个浏览器窗口，可以手动关掉", browserReapWait)
	}
}

// Shutdown 回收浏览器子进程。
//
// 调用方是宿主的收尾序列，而且**只有它**（见 internal/tool/factory.go 的 ShutdownBrowser
// 与 internal/app/impl.go 的 cleanup）。这里以前自己挂一条 signal.Notify：托盘上按「退出」
// 与关掉原生窗口这两条桌面出口都不产生真信号（tray_cli.go 的 nonBlockingQuit 是往宿主自己
// 那条通道里写值），于是进程退出了、屏幕上一排 Chrome 还开着。另开一条注册就是第二条退出路径，
// 两条路径必然分叉 —— 窗口那一族那条注释里写的教训在这里一模一样。
func Shutdown() {
	bm.close()
}
