package mcp

import (
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 配置入口安全校验。
//
// 【背景】PUT /api/mcp/config 原先只校验「content 是合法 JSON 对象」就落盘，
// 紧接着 POST /api/mcp/reload 会用配置里的 command/args 调 exec.Command 拉起进程。
// 配合当时全站 `Access-Control-Allow-Origin: *` 且无任何鉴权，
// 任意第三方网页两步即可在本机执行任意命令。这里在写入入口做白名单拦截。

// allowedCommands 允许作为 MCP STDIO 服务器启动器的可执行文件名（不含路径与扩展名，小写）。
// 覆盖官方 MCP 生态的常见启动方式；新增启动器需显式加到这里。
var allowedCommands = map[string]bool{
	"npx": true, "npm": true, "pnpm": true, "yarn": true, "bun": true, "bunx": true,
	"node": true, "deno": true,
	"python": true, "python3": true, "uv": true, "uvx": true, "pipx": true,
	"go": true, "java": true, "docker": true,
}

// allowedCommandList 供错误提示展示。
const allowedCommandList = "npx/npm/pnpm/yarn/bun/bunx/node/deno/python/python3/uv/uvx/pipx/go/java/docker"

// ValidateConfigJSON 校验待写入的 mcp.json 内容，返回首个不合规原因（合规返回 ""）。
func ValidateConfigJSON(content string) string {
	root := jsonx.ParseObject(content)
	if root == nil {
		return "content 不是合法的 JSON 对象"
	}
	for _, s := range root.Arr("servers").Objects() {
		if reason := validateServerObject(s); reason != "" {
			name := s.Str("name")
			if name == "" {
				name = "(未命名)"
			}
			return "servers[" + name + "] 校验失败：" + reason
		}
	}
	return ""
}

// validateServerObject 校验单个 server 定义（url 与 command 二选一）。
func validateServerObject(s jsonx.Object) string {
	cmd := strings.TrimSpace(s.Str("command"))
	rawURL := strings.TrimSpace(s.Str("url"))
	if cmd == "" && rawURL == "" {
		return "必须提供 command（STDIO）或 url（HTTP/SSE）之一"
	}
	if cmd != "" {
		if reason := validateCommand(cmd); reason != "" {
			return reason
		}
	}
	if rawURL != "" {
		if blocked, why := common.IsBlockedURL(rawURL); blocked {
			return "url 不合规：" + why
		}
	}
	return ""
}

// validateCommand 校验启动命令：仅允许白名单内的可执行文件名。
func validateCommand(cmd string) string {
	base := filepath.Base(strings.TrimSpace(cmd))
	base = strings.TrimSuffix(base, filepath.Ext(base))
	key := strings.ToLower(strings.TrimSpace(base))
	if key == "" {
		return "command 为空"
	}
	if !allowedCommands[key] {
		return "command 不在允许列表内：" + key + "（仅允许 " + allowedCommandList + "）"
	}
	return ""
}
