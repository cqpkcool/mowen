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
	// readOnlyHint 取自 MCP 工具 annotations 里的 readOnlyHint；服务器不给 annotations 时为 false。
	// 只认「显式 true」：这个字段的语义是服务器替我们担保「这个工具不写任何东西」，
	// 缺省当 true 会让一个真会写盘的工具通过只读策略那道门（见 tool/services/tool_policy.go）。
	readOnlyHint bool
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

// ReadOnlyHint 服务器有没有担保「这个工具只读」。只在解析 annotations 时产生，不做推断。
func (m *McpToolMeta) ReadOnlyHint() bool { return m.readOnlyHint }

// SetReadOnlyHint 置只读担保；由 ToolMetaFromJson 从 annotations 读出来后调用。
func (m *McpToolMeta) SetReadOnlyHint(v bool) { m.readOnlyHint = v }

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
	meta := NewMcpToolMeta(serverID, n, o.Str("title"), o.Str("description"), schema)
	// annotations 是 MCP 规范里的可选块（readOnlyHint / destructiveHint / openWorldHint / idempotentHint）。
	// 这一族只取 readOnlyHint 一枚，因为只有它有读者：桥成 BaseTool.readOnly 之后，
	// 只读策略那道门与前端那列「只读」标记才第一次能认出「这个 MCP 工具其实不写东西」。
	// 其余三枚不读——读者出现时再加，别先挂上没人看的字段。
	if ann := o.Obj("annotations"); ann != nil {
		meta.SetReadOnlyHint(ann.Bool("readOnlyHint"))
	}
	return meta, nil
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
