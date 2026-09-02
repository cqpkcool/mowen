// Package spi 对应 Java com.mowen.chatroom.mcp.spi，定义 MCP 的协议层契约（接口）。
//
// 实现可持有底层传输；注册表（internal/mcp/impl.McpRegistry）负责装配多个 client 的生命周期。
// 关联逻辑由实现内部持有，便于用 Mock 实现做单元测试（无需真实 MCP 服务器）。
package spi

import (
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/mcp/model"
)

// McpTransport 底层 JSON-RPC 2.0 传输层抽象，对应 Java McpTransport。
//
// 每条消息是一行 JSON；请求带 id、响应按 id 关联，不带 id 的是通知（notification）。
// 实现负责维护「请求 → 响应」关联与后台读取（如子进程、HTTP 会话）。
type McpTransport interface {
	// Open 建立连接并启动后台读取。
	Open() error
	// Request 发送一条 JSON-RPC 请求并阻塞等待响应。
	Request(req jsonx.Object, timeoutMs int64) (jsonx.Object, error)
	// Notify 发送一条通知（无 id，不等待响应）。
	Notify(note jsonx.Object) error
	// Close 关闭连接，释放底层资源。
	Close()
}

// McpClient 单个 MCP 服务器的客户端（面向协议语义的高层接口），对应 Java McpClient。
//
// 职责：connect 完成握手、listTools 拉取工具、callTool 调用工具、close 释放资源。
type McpClient interface {
	// ServerID 归属的服务器定义 id。
	ServerID() string
	// Connect 完成握手，使其进入可用状态。
	Connect() error
	// Connected 已连接并握手成功。
	Connected() bool
	// ListTools 列出服务器暴露的全部工具。
	ListTools() ([]*model.McpToolMeta, error)
	// CallTool 调用工具。
	CallTool(name string, args jsonx.Object) (*model.McpCallResult, error)
	// Close 关闭连接，释放底层资源。
	Close()
	// ServerInfo 服务器信息（握手时由服务器返回），未连接为 nil。
	ServerInfo() jsonx.Object
}
