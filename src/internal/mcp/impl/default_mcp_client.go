package impl

import (
	"sync"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/mcp"
	"github.com/mowen/mowen-go/src/internal/mcp/model"
	"github.com/mowen/mowen-go/src/internal/mcp/spi"
)

// protocolVersion MCP 协议版本（握手时声明）。
const protocolVersion = "2024-11-05"

// DefaultMcpClient MCP 客户端默认实现，对应 Java DefaultMcpClient。
//
// 通过注入的 McpTransport 完成：
//
//	connect()  → initialize + notifications/initialized
//	listTools()→ tools/list
//	callTool() → tools/call
//
// 握手时拉取的 tools/list 结果会被缓存；单次 tools/call 不缓存。
type DefaultMcpClient struct {
	def             *model.McpServerDef
	transport       spi.McpTransport
	connectTimeoutMs int64
	callTimeoutMs   int64

	mu         sync.Mutex
	connected  bool
	serverInfo jsonx.Object
	tools      []*model.McpToolMeta
}

// NewDefaultMcpClient 构造（超时 <=0 时取默认）。对应 Java DefaultMcpClient 构造器。
func NewDefaultMcpClient(def *model.McpServerDef, transport spi.McpTransport, connectTimeoutMs, callTimeoutMs int64) *DefaultMcpClient {
	if connectTimeoutMs <= 0 {
		connectTimeoutMs = defaultConnectTimeoutMs
	}
	if callTimeoutMs <= 0 {
		callTimeoutMs = defaultCallTimeoutMs
	}
	return &DefaultMcpClient{
		def:              def,
		transport:        transport,
		connectTimeoutMs: connectTimeoutMs,
		callTimeoutMs:    callTimeoutMs,
	}
}

// ServerID 归属服务器 id。
func (c *DefaultMcpClient) ServerID() string { return c.def.ID() }

// Connected 已连接。
func (c *DefaultMcpClient) Connected() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connected
}

// ServerInfo 服务器信息（未连接为 nil）。
func (c *DefaultMcpClient) ServerInfo() jsonx.Object {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.serverInfo
}

// Connect 完成 MCP 初始化握手（initialize + initialized 通知），并拉取工具清单缓存。
func (c *DefaultMcpClient) Connect() error {
	if err := c.transport.Open(); err != nil {
		return err
	}

	initReq := jsonx.NewObject().
		Put("method", "initialize").
		Put("protocolVersion", protocolVersion).
		Put("capabilities", jsonx.NewObject().Put("roots", jsonx.NewObject())).
		Put("clientInfo", jsonx.NewObject().Put("name", "mowen").Put("version", "0.1.0"))

	initResp, err := c.transport.Request(initReq, c.connectTimeoutMs)
	if err != nil {
		return err
	}
	if initResp == nil {
		return mcp.NewMcpError("MCP initialize 无响应: " + c.def.ID())
	}
	if e := initResp.Obj("error"); e != nil {
		return mcp.NewMcpError("MCP initialize 失败: " + e.JSON())
	}
	if result := initResp.Obj("result"); result != nil {
		c.mu.Lock()
		c.serverInfo = result.Obj("serverInfo")
		c.mu.Unlock()
	}

	// 发送 initialized 通知（无需响应），完成握手
	ready := jsonx.NewObject().
		Put("method", "notifications/initialized").
		Put("params", jsonx.NewObject())
	if err := c.transport.Notify(ready); err != nil {
		return err
	}

	// 拉取工具清单并缓存
	tools, err := c.fetchTools()
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.tools = tools
	c.connected = true
	c.mu.Unlock()
	return nil
}

// ListTools 列出服务器暴露的全部工具。
//
// 注意：未连接时返回缓存副本（此时通常为空）；已连接时重新拉取（对齐 Java 行为）。
func (c *DefaultMcpClient) ListTools() ([]*model.McpToolMeta, error) {
	c.mu.Lock()
	connected := c.connected
	cached := c.tools
	c.mu.Unlock()
	if !connected {
		out := make([]*model.McpToolMeta, len(cached))
		copy(out, cached)
		return out, nil
	}
	return c.fetchTools()
}

// fetchTools 拉取 tools/list 并解析为工具元信息。
func (c *DefaultMcpClient) fetchTools() ([]*model.McpToolMeta, error) {
	req := jsonx.NewObject().
		Put("method", "tools/list").
		Put("params", jsonx.NewObject())
	resp, err := c.transport.Request(req, c.connectTimeoutMs)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, mcp.NewMcpError("MCP tools/list 无响应: " + c.def.ID())
	}
	if e := resp.Obj("error"); e != nil {
		return nil, mcp.NewMcpError("MCP tools/list 失败: " + e.JSON())
	}
	result := resp.Obj("result")
	out := []*model.McpToolMeta{}
	if result != nil {
		for _, t := range result.Arr("tools").Objects() {
			if t == nil {
				continue
			}
			meta, err := model.ToolMetaFromJson(c.def.ID(), t)
			if err != nil {
				// 跳过非法工具，避免单个坏工具阻断整体
				continue
			}
			out = append(out, meta)
		}
	}
	return out, nil
}

// CallTool 调用工具并返回规约后的结果。
func (c *DefaultMcpClient) CallTool(name string, args jsonx.Object) (*model.McpCallResult, error) {
	if args == nil {
		args = jsonx.NewObject()
	}
	req := jsonx.NewObject().
		Put("method", "tools/call").
		Put("params", jsonx.NewObject().Put("name", name).Put("arguments", args))

	resp, err := c.transport.Request(req, c.callTimeoutMs)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, mcp.NewMcpError("MCP tools/call 无响应: " + c.def.ID() + "/" + name)
	}
	if e := resp.Obj("error"); e != nil {
		msg := e.Str("message")
		if msg == "" {
			msg = e.JSON()
		}
		return nil, mcp.NewMcpError("MCP tools/call 失败(" + c.def.ID() + "/" + name + "): " + msg)
	}
	result := resp.Obj("result")
	if result == nil {
		return model.McpCallResultOk(""), nil
	}
	return model.McpCallResultFromJson(result), nil
}

// Close 关闭底层传输。
func (c *DefaultMcpClient) Close() {
	c.transport.Close()
	c.mu.Lock()
	c.connected = false
	c.mu.Unlock()
}
