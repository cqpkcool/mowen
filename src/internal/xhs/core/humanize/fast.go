package humanize

// 极速模式：批删评论时打开，压缩所有拟人延迟与曲线鼠标移动，
// 但仍走 rod 的真实 CDP 鼠标事件（isTrusted=true），能触发页面 Vue 的删除逻辑。
//
// 为什么不用 JS 直接 dispatchEvent：小红书的「更多→删除评论」菜单由 Vue 事件驱动，
// 合成事件（isTrusted=false）点得动 DOM 却不会展开菜单；只有真实鼠标事件才行。
// 慢的根源是拟人延迟（每次点击 PointerSettle 200ms~1.2s + ClickHold + 每步 Delay
// 150ms~2s）和曲线移动，不是鼠标事件本身。关掉这些即可从 ~10s/条降到 ~1s/条。
//
// 引用计数而非裸 bool：并发 Op 可能同时开/关，必须最后一个离开者才复位，
// 否则一个任务提前把另一个还在跑的任务的极速模式关掉。

import (
	"sync"
	"time"
)

var (
	fastMu    sync.Mutex
	fastDepth int
)

// EnterFastMode 打开极速模式，返回的闭包负责退出（必须调用，建议 defer）。
// 可嵌套：只有最后一次退出才真正关闭。
func EnterFastMode() func() {
	fastMu.Lock()
	fastDepth++
	fastMu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			fastMu.Lock()
			fastDepth--
			fastMu.Unlock()
		})
	}
}

func isFast() bool {
	fastMu.Lock()
	defer fastMu.Unlock()
	return fastDepth > 0
}

// fastDelayMs 极速模式下每次拟人延迟压到 10ms：
// 保留一个极短间隔，让 Vue 的 click handler / 菜单渲染有机会在同一帧后执行，
// 但不引入秒级等待。
const fastDelayMs = 10 * time.Millisecond
