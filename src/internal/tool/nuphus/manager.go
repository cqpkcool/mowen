package nuphus

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"sync"
	"syscall"

	"github.com/chromedp/chromedp"
	"github.com/chromedp/cdproto/target"
)

// browserMgr 管理一个常驻的 Chrome 实例（chromedp），供 23 个浏览器工具共享。
//
// 浏览器会话需跨多次工具调用保留，因此子进程惰性拉起、常驻；多标签用 chromedp 的
// context 机制管理。进程退出时由 Shutdown 回收。
type browserMgr struct {
	mu           sync.Mutex
	allocCtx     context.Context
	cancelAlloc  context.CancelFunc
	browserCtx   context.Context
	cancelBrowser context.CancelFunc
	tabs         []tabEntry
	current      int
	err          error
}

type tabEntry struct {
	ctx    context.Context
	cancel context.CancelFunc
}

var bm = &browserMgr{}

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
func (m *browserMgr) ensure() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	if m.browserCtx != nil {
		return nil
	}
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), browserOpts()...)
	browserCtx, cancelBrowser := chromedp.NewContext(allocCtx)
	if err := chromedp.Run(browserCtx); err != nil {
		cancelBrowser()
		cancelAlloc()
		m.err = fmt.Errorf("启动 Chrome 失败（请确认已安装 Chrome 且可被发现，或用 NUPHUS_CHROME_PATH 指定）: %w", err)
		return m.err
	}
	m.allocCtx = allocCtx
	m.cancelAlloc = cancelAlloc
	m.browserCtx = browserCtx
	m.cancelBrowser = cancelBrowser
	m.tabs = []tabEntry{{ctx: browserCtx, cancel: cancelBrowser}}
	m.current = 0
	return nil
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

// close 关闭浏览器并释放所有标签/分配器。
func (m *browserMgr) close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tabs {
		if t.cancel != nil {
			t.cancel()
		}
	}
	m.tabs = nil
	if m.cancelBrowser != nil {
		m.cancelBrowser()
	}
	if m.cancelAlloc != nil {
		m.cancelAlloc()
	}
	m.browserCtx = nil
	m.cancelBrowser = nil
	m.allocCtx = nil
	m.cancelAlloc = nil
	m.current = 0
	m.err = nil
}

// Shutdown 回收浏览器子进程（进程退出时调用）。
func Shutdown() {
	bm.close()
}

func init() {
	// 进程收到终止信号时回收 Chrome 子进程，避免遗留孤立窗口。
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sig
		Shutdown()
	}()
}
