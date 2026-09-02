// Package bg 提供后台任务存储的进程级单例入口（对齐 Java bg.Backgrounds）。
//
// 工具在 ToolContext.Bg() 处取用，未初始化时返回 nil。
package bg

import (
	"sync"

	"github.com/mowen/mowen-go/src/internal/bg/impl"
	"github.com/mowen/mowen-go/src/internal/bg/services"
	"github.com/mowen/mowen-go/src/internal/common"
)

var (
	mu       sync.Mutex
	instance services.IBackgroundStore
)

// Instance 惰性创建并返回单例（默认 InMemoryBackgroundStore）。
func Instance() services.IBackgroundStore {
	mu.Lock()
	defer mu.Unlock()
	if instance == nil {
		instance = impl.NewInMemoryBackgroundStore()
	}
	return instance
}

// Set 注入自定义实现（测试用）。
func Set(store services.IBackgroundStore) {
	mu.Lock()
	defer mu.Unlock()
	instance = store
}

// SetEventBus 给默认进程内后台任务存储注入 web 事件总线，使任务生命周期变化（创建/完成/kill）
// 能经 SSE 推送给前端，替代面板定时轮询。仅对 *impl.InMemoryBackgroundStore 默认实现生效。
func SetEventBus(bus *common.WebEventBus) {
	if bus == nil {
		return
	}
	if s, ok := Instance().(*impl.InMemoryBackgroundStore); ok {
		s.SetEventBus(bus)
	}
}
