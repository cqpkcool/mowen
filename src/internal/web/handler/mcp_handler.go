package handler

import (
	"os"
	"path/filepath"

	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	mcp "github.com/mowen/mowen-go/src/internal/mcp"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// McpHandler MCP 服务器路由 /api/mcp/*。
// 对应 Java com.mowen.chatroom.web.handler.McpHandler。
type McpHandler struct {
	config cfg.ConfigService
	tools  tsvc.ToolRegistry
	repo   mcp.Registry
}

// GROUP MCP 工具在全局注册表中的分组名。
const MCP_GROUP = "mcp"

func NewMcpHandler(config cfg.ConfigService, tools tsvc.ToolRegistry, repo mcp.Registry) *McpHandler {
	return &McpHandler{config: config, tools: tools, repo: repo}
}

func (h *McpHandler) Register(r *services.Router) {
	r.Get("/api/mcp/servers", h.servers)
	r.Get("/api/mcp/tools", h.mcpTools)
	r.Get("/api/mcp/config", h.getConfig)
	r.Put("/api/mcp/config", h.putConfig)
	r.Post("/api/mcp/config", h.putConfig)
	r.Post("/api/mcp/reload", h.reload)
}

func (h *McpHandler) servers(c *services.Ctx) error {
	c.Ok(h.repo.Status())
	return nil
}

func (h *McpHandler) mcpTools(c *services.Ctx) error {
	arr := jsonx.NewArray()
	for _, t := range h.tools.List() {
		if t.Group() != MCP_GROUP {
			continue
		}
		o := jsonx.NewObject()
		o.Put("name", t.Name())
		o.Put("group", t.Group())
		o.Put("readOnly", t.ReadOnly())
		o.Put("description", t.Description())
		arr.Add(o)
	}
	o := jsonx.NewObject()
	o.Put("count", arr.Size())
	o.Put("tools", arr)
	c.Ok(o)
	return nil
}

func (h *McpHandler) getConfig(c *services.Ctx) error {
	file := mcp.ConfigPath(h.config)
	o := jsonx.NewObject()
	o.Put("path", file)
	o.Put("exists", existsFile(file))
	o.Put("content", readText(file))
	c.Ok(o)
	return nil
}

// putConfig 写 mcp.json（校验合法 JSON 对象 + command/url 安全白名单）。
func (h *McpHandler) putConfig(c *services.Ctx) error {
	content := c.Str("content")
	if isBlank(content) {
		panic(common.ErrBadRequest("缺少参数: content"))
	}
	if jsonx.ParseObject(content) == nil {
		panic(common.ErrBadRequest("content 不是合法的 JSON 对象"))
	}
	// 【安全】白名单校验：mcp.json 里的 command 会被 exec.Command 直接拉起（reload 后生效），
	// 必须限制在已知 MCP 启动器集合内，否则等于开放本机任意命令执行。
	// url 同时做 scheme 与内网地址校验（防 SSRF / 云元数据探测）。
	if reason := mcp.ValidateConfigJSON(content); reason != "" {
		panic(common.ErrBadRequest(reason))
	}
	file := mcp.ConfigPath(h.config)
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		rethrow(err, "创建 mcp 目录失败")
	}
	if werr := os.WriteFile(file, []byte(content), 0o644); werr != nil {
		rethrow(werr, "写入 mcp.json 失败")
	}
	log.Info("已更新 MCP 配置 " + file)
	o := jsonx.NewObject()
	o.Put("path", file)
	o.Put("note", "调用 POST /api/mcp/reload 生效")
	c.Ok(o)
	return nil
}

// reload 按最新配置重建注册表并把工具同步进全局注册表。
func (h *McpHandler) reload(c *services.Ctx) error {
	// 【安全】reload 会按配置拉起子进程，属高危动作，仅允许可信本地来源触发。
	// 配合 CORS 收敛，切断「外部网页写配置 → 触发 reload → 本机命令执行」这条链。
	if !services.IsTrustedRequest(c.R) {
		panic(common.ErrForbidden("仅允许本机来源触发 MCP 重载"))
	}
	h.repo.Reload()
	n := h.tools.ReplaceGroup(MCP_GROUP, h.repo.AllTools())
	log.Info("MCP 已重载：连接 " + itoa(h.repo.ConnectedCount()) + "/" + itoa(h.repo.ServerCount()) +
		" 台，桥接工具 " + itoa(n) + " 个")
	o := h.repo.Status()
	o.Put("bridgedTools", n)
	c.Ok(o)
	return nil
}

func existsFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func readText(p string) string {
	if !existsFile(p) {
		return ""
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return string(b)
}
