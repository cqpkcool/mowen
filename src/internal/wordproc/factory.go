package wordproc

// 工厂：把 impl 里的实现装进注册表，装配处不再抄一遍能力清单。

import (
	"sync"

	"github.com/mowen/mowen-go/src/internal/wordproc/impl"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// Engines 本模块的实现清单，按回退优先级排列。
//
// 现在每档只有一条纯 Go 实现，这张表仍是唯一出处：加一条外部兜底（例如命令行转换器）
// 只改这里，装配与测试都跟着走，不需要在调用方补 if。
func Engines() []spi.Engine {
	return []spi.Engine{
		impl.NewDocxEngine(),
	}
}

// NewDefault 装配一台注册表：每个实现挂在自己自报的扩展名那一格。
func NewDefault() *Registry {
	r := NewRegistry()
	for _, e := range Engines() {
		r.Register(e)
	}
	return r
}

var (
	defaultOnce   sync.Once
	defaultEngine *Registry
)

// Default 进程级注册表。
//
// 用一次性的构造而不是每次 NewDefault：注册表本身无状态，但反复装配会让
// 「同一文件两次操作走了不同实现」这类问题多一个无从排除的变量。
func Default() *Registry {
	defaultOnce.Do(func() { defaultEngine = NewDefault() })
	return defaultEngine
}
