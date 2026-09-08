package nuphus

import (
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// ----------------------------------------------------------------- 工厂类

// Tools 由 38 条工具定义构建全部 nuphus 工具实例。
//
// 纯 Go 实现：桌面工具走 golang.org/x/sys/windows 的 Win32 绑定 + kbinani/screenshot，
// 浏览器工具走 chromedp（常驻系统 Chrome，见 manager.go 的 browserMgr 单例）。
// 不再依赖任何外部执行文件（无 nuphus-mcp 子进程）。
func Tools() []services.Tool {
	out := make([]services.Tool, 0, len(defs))
	for i := range defs {
		d := &defs[i]
		out = append(out, &nuphusTool{
			BaseTool: services.NewBaseTool(d.Name, d.Desc, d.ReadOnly, "nuphus", d.Schema),
			def:      d,
		})
	}
	return out
}

// Register 把全部 nuphus 工具注册进给定注册表（工厂方法）。
func Register(reg services.ToolRegistry) {
	for _, t := range Tools() {
		reg.Register(t)
	}
}

// Count 工具总数（用于自检/日志）。
func Count() int { return len(defs) }
