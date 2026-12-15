package xhs

import (
	"sync"

	coresvc "github.com/mowen/mowen-go/src/internal/xhs/core/service"
)

// Options 工厂配置。所有字段可选，零值即用默认实现。
type Options struct {
	// Service 可注入自定义实现（单测桩 / 替身）。非空时 NewService 直接返回它。
	Service Service
}

// Factory 小红书服务工厂。按配置产出 Service 实现，进程内提供默认单例。
type Factory struct {
	opts Options
}

// NewFactory 建一个工厂。
func NewFactory(opts Options) *Factory { return &Factory{opts: opts} }

// NewService 按配置创建一个 Service 实例。
func (f *Factory) NewService() Service {
	if f.opts.Service != nil {
		return f.opts.Service
	}
	return newRodService(coresvc.NewXiaohongshuService())
}

// NewService 用默认配置创建一个 Service（便捷函数）。
func NewService() Service { return NewFactory(Options{}).NewService() }

// 进程内默认单例：cookies 落盘复用、登录会话表共享。工具层与工作流都用它。
var (
	defaultOnce sync.Once
	defaultSvc  Service
)

// Default 返回进程内共享的 Service 单例。第一次调用时才构造。
func Default() Service {
	defaultOnce.Do(func() { defaultSvc = NewService() })
	return defaultSvc
}

// SetDefault 供单测替换单例（须在首次 Default 之前调用）。
func SetDefault(s Service) {
	defaultOnce.Do(func() {})
	defaultSvc = s
}
