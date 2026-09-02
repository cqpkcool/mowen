// Package impl 对应 Java com.mowen.chatroom.mcp.internal，承载 MCP 的实现细节：
// 配置加载、传输（stdio/http）、JSON-RPC 握手客户端、服务器注册表与桥接工具。
//
// 传输实现与握手细节锁在本包；上层（mcp 包 / web 层）只依赖 mcp.Registry 契约。
package impl

import (
	"os"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/mcp/model"
)

const (
	// defaultConnectTimeoutMs 建连（含握手 + tools/list）默认超时。
	defaultConnectTimeoutMs int64 = 30_000
	// defaultCallTimeoutMs 单次 tools/call 默认超时。
	defaultCallTimeoutMs int64 = 60_000
)

// McpConfig 对应 Java McpConfig：从 <rootDir>/mcp/mcp.json 读取服务器清单。
//
// 文件缺失或解析失败时不抛异常，仅返回「未启用 + 空清单」，保证服务可正常启动
// （MCP 是可选扩展，配置坏了不应拖垮主服务）。
type McpConfig struct {
	enabled          bool
	defs             []*model.McpServerDef
	connectTimeoutMs int64
	callTimeoutMs    int64
}

// Enabled 是否启用。
func (c *McpConfig) Enabled() bool { return c.enabled }

// Defs 服务器定义清单。
func (c *McpConfig) Defs() []*model.McpServerDef { return c.defs }

// ConnectTimeoutMs 建连超时。
func (c *McpConfig) ConnectTimeoutMs() int64 { return c.connectTimeoutMs }

// CallTimeoutMs 调用超时。
func (c *McpConfig) CallTimeoutMs() int64 { return c.callTimeoutMs }

func disabled() *McpConfig {
	return &McpConfig{
		enabled:          false,
		defs:             nil,
		connectTimeoutMs: defaultConnectTimeoutMs,
		callTimeoutMs:    defaultCallTimeoutMs,
	}
}

func orDefault(v, def int64) int64 {
	if v > 0 {
		return v
	}
	return def
}

// Load 从指定 mcp.json 读取配置；任何异常均降级为「未启用」。对应 Java McpConfig.load。
func Load(file string) *McpConfig {
	if file == "" {
		return disabled()
	}
	info, err := os.Stat(file)
	if err != nil || info.IsDir() {
		return disabled()
	}
	content, err := os.ReadFile(file)
	if err != nil {
		return disabled()
	}
	root := jsonx.ParseObject(string(content))
	if root == nil {
		return disabled()
	}
	enabled := root.Bool("enabled")
	connectTimeout := root.Long("startupTimeoutMs")
	callTimeout := root.Long("callTimeoutMs")

	defs := []*model.McpServerDef{}
	// root.Arr 缺键返回 nil；Objects() 对 nil 安全（返回空切片）
	for _, s := range root.Arr("servers").Objects() {
		d, err := model.ServerDefFromJson(s)
		if err != nil {
			// 跳过非法定义，避免单个坏配置阻断整体
			continue
		}
		defs = append(defs, d)
	}
	return &McpConfig{
		enabled:          enabled,
		defs:             defs,
		connectTimeoutMs: orDefault(connectTimeout, defaultConnectTimeoutMs),
		callTimeoutMs:    orDefault(callTimeout, defaultCallTimeoutMs),
	}
}
