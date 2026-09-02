package spi

import "github.com/mowen/mowen-go/src/internal/jsonx"

// DebugExtension 调试扩展：按方法名路由分发到具体探针，并对外暴露探针清单与状态。
// 对应 Java com.mowen.chatroom.debug.spi.DebugExtension（等价于 grok-build 的 x.ai/debug/* 分发器）。
//
// Java 的 start() throws DebugException 在 Go 侧映射为返回 error（无受检异常）；
// 但探针为无状态 / 惰性，start 通常无副作用，调用方（factory.Start）会吞掉错误以保证不阻断启动。
type DebugExtension interface {
	// Enabled 是否启用（由配置 debug.enabled 决定；关闭时不注册任何探针）。
	Enabled() bool
	// Start 启动：注册 / 加载探针。
	Start() error
	// Stop 停止：清空探针集。
	Stop()
	// Reload 热刷：重建探针集。
	Reload()
	// Get 按名称取探针；不存在返回 nil。
	Get(name string) DebugProbe
	// All 全部已注册探针。
	All() []DebugProbe
	// Count 探针数量。
	Count() int
	// Dispatch 按方法名路由分发。name 不存在时返回 method-not-found 风格的失败 JSON（不抛异常），
	// 与 grok-build 的 Err(acp::Error::method_not_found()) 等价。
	Dispatch(name string, args jsonx.Object) jsonx.Object
	// Status 扩展状态：启用标志、探针数量、探针清单（含元信息）。
	Status() jsonx.Object
}
