package uia

import (
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// groupName 全部 uia_* 工具挂在同一分组，前端能力面板按这一格列族。
const groupName = "uia"

// Tools 由 defs 构造全部 uia 工具实例（工厂方法）。
//
// 跨平台始终构造 + 始终注册：非 Windows 平台构造也成功，但调用时 handler 直接返回
// errUIAOnly（与 nuphus 桌面族同形）。这样 Linux/macOS/CI 不需要任何额外构建标记，
// 而模型在 Windows 会话里看到的清单始终完整。
func Tools() []services.Tool {
	out := make([]services.Tool, 0, len(defs))
	for i := range defs {
		d := &defs[i]
		out = append(out, &uiaTool{
			BaseTool: services.NewBaseTool(d.Name, d.Desc, d.ReadOnly, groupName, d.Schema),
			def:      d,
		})
	}
	return out
}

// Register 把全部 uia 工具注册进给定注册表。
func Register(reg services.ToolRegistry) {
	for _, t := range Tools() {
		reg.Register(t)
	}
}

// Count 工具总数（用于自检/日志）。
func Count() int { return len(defs) }
