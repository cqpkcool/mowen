package impl

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/mcp/model"
	"github.com/mowen/mowen-go/src/internal/mcp/spi"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// McpTool 把 MCP 服务器上的一个工具桥接为 Mowen 的 tsvc.Tool，对应 Java McpTool。
//
// 桥接后，MCP 工具与内置工具一样出现在模型的 function-calling 清单里；模型调用时，
// Execute 把参数透传给对应 MCP 服务器，并把返回的文本回填给模型。
//
// 工具名采用 mcp__<serverId>__<toolName> 的命名，避免不同服务器间的名字冲突，
// 同时仍满足 OpenAI 工具名 ^[a-zA-Z0-9_-]+$ 的约束。
type McpTool struct {
	*tsvc.BaseTool
	serverID       string
	meta           *model.McpToolMeta
	client         spi.McpClient
	underlyingName string
}

// NewMcpTool 构造桥接工具。
func NewMcpTool(serverID string, meta *model.McpToolMeta, client spi.McpClient) *McpTool {
	name := "mcp__" + sanitize(serverID) + "__" + sanitize(meta.Name())
	prefix := "[MCP:" + serverID + "] "
	desc := prefix + meta.Description()
	if title := strings.TrimSpace(meta.Title()); title != "" {
		desc = prefix + title + " — " + meta.Description()
	}
	// 只读位跟着服务器的担保走（原来写死 false）：写死时任何 MCP 工具都过不了只读策略那道门，
	// 而前端那一列「只读」对全部 MCP 工具都是错的。判据只认 annotations 里显式的 true。
	bt := tsvc.NewBaseTool(name, desc, meta.ReadOnlyHint(), "mcp", meta.InputSchema())
	return &McpTool{
		BaseTool:       bt,
		serverID:       serverID,
		meta:           meta,
		client:         client,
		underlyingName: meta.Name(),
	}
}

// ServerID 归属的 MCP 服务器 id。
func (t *McpTool) ServerID() string { return t.serverID }


// Execute 执行；把参数透传给 MCP 服务器并回填文本。对应 Java McpTool.execute。
func (t *McpTool) Execute(args jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
	r, err := t.client.CallTool(t.meta.Name(), args)
	if err != nil {
		return "", err
	}
	if r.IsError() {
		return "MCP 工具执行失败(" + t.serverID + "/" + t.meta.Name() + "): " + r.Text(), nil
	}
	text := r.Text()
	if text == "" {
		return "(工具无文本返回)", nil
	}
	return text, nil
}

// sanitize 将任意字符串规约为 OpenAI 工具名允许的字符集（非法字符转 _）。
func sanitize(s string) string {
	if s == "" {
		return "x"
	}
	var sb strings.Builder
	for _, c := range s {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '_' || c == '-' {
			sb.WriteRune(c)
		} else {
			sb.WriteRune('_')
		}
	}
	if sb.Len() == 0 {
		return "x"
	}
	return sb.String()
}
