// Package mcp 是 mcp 模块的唯一出口，对应 Java com.mowen.chatroom.mcp 包与 McpFactory。
//
// 按 <rootDir>/mcp/mcp.json 装配并（可选）启动 MCP 服务器注册表。上层（web 层 / 未来冒烟）
// 只依赖本包的 Create / Start / ConfigPath 与 McpError；传输实现与 JSON-RPC 握手细节锁在
// internal/mcp/impl。注意：Create 只做装配不建连，需显式调用 Registry.Start()；
// 单台服务器连接失败不抛异常，错误记录在 Registry.Status() 里，不阻断服务启动。
package mcp

import (
	"github.com/mowen/mowen-go/src/internal/config"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// McpError MCP 协议 / 连接 / 调用相关的统一错误，对应 Java McpException（继承 Exception）。
//
// 上层（Agent 主循环、路由处理器）按 error 统一捕获；可用 errors.As(err, &McpError{}) 识别。
type McpError struct {
	msg   string
	cause error
}

// NewMcpError 构造（仅消息）。
func NewMcpError(msg string) *McpError { return &McpError{msg: msg} }

// NewMcpErrorCause 构造（带 cause）。
func NewMcpErrorCause(msg string, cause error) *McpError { return &McpError{msg: msg, cause: cause} }

// Error 实现 error 接口。
func (e *McpError) Error() string {
	if e.cause != nil {
		return e.msg + " :: " + e.cause.Error()
	}
	return e.msg
}

// Unwrap 支持 errors.Is / errors.As。
func (e *McpError) Unwrap() error { return e.cause }

// Registry 桥接自 Java McpRegistry 的对外契约（连接编排与生命周期管理）。
type Registry interface {
	// Enabled 是否启用。
	Enabled() bool
	// Start 批量建连并拉取工具；单台失败仅记入状态。
	Start()
	// Stop 关闭全部连接并清空状态。
	Stop()
	// Reload 重建并重启。
	Reload()
	// AllTools 全部已桥接的 MCP 工具（合并进 Agent 的 ToolRegistry）。
	AllTools() []tsvc.Tool
	// ServerCount 已定义的（启用）服务器数量。
	ServerCount() int
	// ConnectedCount 已成功连接的服务器数量。
	ConnectedCount() int
	// ToolCount 全部 MCP 工具数量。
	ToolCount() int
	// Status 连接与工具清单状态（供 /api/mcp/servers 展示）。
	Status() jsonx.Object
}

// factoryImpl 由 impl 包在 init 中注册，避免 mcp↔impl 循环依赖。
type factoryImpl struct {
	create     func(config.ConfigService) Registry
	createFile func(string) Registry
	configPath func(config.ConfigService) string
	start      func(config.ConfigService) Registry
}

// NewFactoryImpl 构造 factoryImpl（字段不导出，故由本包提供构造函数供 impl 调用）。
func NewFactoryImpl(create func(config.ConfigService) Registry, createFile func(string) Registry,
	configPath func(config.ConfigService) string, start func(config.ConfigService) Registry) *factoryImpl {
	return &factoryImpl{create: create, createFile: createFile, configPath: configPath, start: start}
}

// Register 由 impl 包调用，注入具体实现。
func Register(f *factoryImpl) { regFactory = f }

var regFactory *factoryImpl

// emptyRegistry 未注册（impl 未引入）时降级为空注册表，保证服务可启动。
type emptyRegistry struct{}

func (emptyRegistry) Enabled() bool                   { return false }
func (emptyRegistry) Start()                         {}
func (emptyRegistry) Stop()                          {}
func (emptyRegistry) Reload()                        {}
func (emptyRegistry) AllTools() []tsvc.Tool          { return nil }
func (emptyRegistry) ServerCount() int               { return 0 }
func (emptyRegistry) ConnectedCount() int            { return 0 }
func (emptyRegistry) ToolCount() int                 { return 0 }
func (emptyRegistry) Status() jsonx.Object {
	return jsonx.NewObject().
		Put("enabled", false).Put("started", false).
		Put("serverCount", 0).Put("connectedCount", 0).
		Put("toolCount", 0).Put("servers", jsonx.NewArray())
}

// Create 按配置装配注册表（不建连）。对应 Java McpFactory.create(ConfigService)。
func Create(cfg config.ConfigService) Registry {
	if regFactory == nil {
		return emptyRegistry{}
	}
	return regFactory.create(cfg)
}

// CreateFromFile 按指定配置文件装配注册表（不建连）。对应 Java McpFactory.create(Path)。
func CreateFromFile(path string) Registry {
	if regFactory == nil {
		return emptyRegistry{}
	}
	return regFactory.createFile(path)
}

// ConfigPath 配置文件绝对路径 <rootDir>/mcp/mcp.json。对应 Java McpFactory.configPath。
func ConfigPath(cfg config.ConfigService) string {
	if regFactory == nil {
		return ""
	}
	return regFactory.configPath(cfg)
}

// Start 装配并启动，失败降级为「空注册表」而非抛异常。对应 Java McpFactory.start。
func Start(cfg config.ConfigService) Registry {
	r := Create(cfg)
	r.Start()
	return r
}
