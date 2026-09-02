package model

import (
	"errors"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// McpToolMeta MCP 服务器暴露的一个工具（方法）的元信息，对应 Java McpToolMeta。
//
// 对应 MCP tools/list 返回的 Tool 对象；inputSchema 即 OpenAI function-calling 的 parameters。
type McpToolMeta struct {
	serverID    string
	name        string
	title       string
	description string
	inputSchema jsonx.Object
}

// NewMcpToolMeta 直接构造。
func NewMcpToolMeta(serverID, name, title, description string, inputSchema jsonx.Object) *McpToolMeta {
	if inputSchema == nil {
		inputSchema = jsonx.NewObject()
	}
	return &McpToolMeta{
		serverID:    serverID,
		name:        name,
		title:       title,
		description: description,
		inputSchema: inputSchema,
	}
}

// ServerID 归属的 MCP 服务器 id。
func (m *McpToolMeta) ServerID() string { return m.serverID }

// Name MCP 服务器侧的工具名（调用 tools/call 时使用的名字）。
func (m *McpToolMeta) Name() string { return m.name }

// Title 展示用标题（可能为空）。
func (m *McpToolMeta) Title() string { return m.title }

// Description 工具描述（缺省为空串，对齐 Java description == null ? "" : description）。
func (m *McpToolMeta) Description() string {
	if m.description == "" {
		return ""
	}
	return m.description
}

// InputSchema JSON Schema 形式的参数定义。
func (m *McpToolMeta) InputSchema() jsonx.Object { return m.inputSchema }

// ToolMetaFromJson 由 tools/list 的单个工具对象解析；缺 name 返回错误。
func ToolMetaFromJson(serverID string, o jsonx.Object) (*McpToolMeta, error) {
	if o == nil {
		return nil, errors.New("MCP 工具元信息为空")
	}
	n := o.Str("name")
	if strings.TrimSpace(n) == "" {
		return nil, errors.New("MCP 工具缺少 name")
	}
	schema := o.Obj("inputSchema")
	if schema == nil {
		schema = jsonx.NewObject()
	}
	return NewMcpToolMeta(serverID, n, o.Str("title"), o.Str("description"), schema), nil
}

// ToFunction 转 OpenAI tools[].function 描述。
func (m *McpToolMeta) ToFunction() jsonx.Object {
	fn := jsonx.NewObject().Put("name", m.name)
	if strings.TrimSpace(m.title) != "" {
		fn.Put("title", m.title)
	}
	fn.Put("description", m.description)
	fn.Put("parameters", m.inputSchema)
	return fn
}

// ToSpec 转 OpenAI tools 数组中的一项（type=function）。
func (m *McpToolMeta) ToSpec() jsonx.Object {
	return jsonx.NewObject().Put("type", "function").Put("function", m.ToFunction())
}

// ToJson 序列化。
func (m *McpToolMeta) ToJson() jsonx.Object {
	return jsonx.NewObject().
		Put("serverId", m.serverID).
		Put("name", m.name).
		Put("title", m.title).
		Put("description", m.description).
		Put("inputSchema", m.inputSchema)
}
