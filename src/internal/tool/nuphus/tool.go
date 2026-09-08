package nuphus

import (
	"context"
	"fmt"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// nuphusTool 实现 services.Tool：由嵌入的 *services.BaseTool 提供元数据，
// Execute 直接转发到 def.Handler（纯 Go 实现，不再经过任何外部子进程）。
type nuphusTool struct {
	*services.BaseTool
	def *ToolDef
}

// Execute 实现 services.Tool：把模型传入的参数交给对应的纯 Go 处理器。
// jsonx.Object 底层即 map[string]any，处理器按名取值即可。
func (t *nuphusTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	if ctx != nil && ctx.Cancelled() {
		return "", fmt.Errorf("工具执行已取消: %s", t.Name())
	}
	if t.def == nil || t.def.Handler == nil {
		return "", fmt.Errorf("工具 %s 未绑定处理器", t.Name())
	}
	return t.def.Handler(args, ctx)
}

// ensure 编译期确认 nuphusTool 满足 services.Tool 接口。
var _ services.Tool = (*nuphusTool)(nil)

// compile-time guard：保留 context 包引用（Execute 未来可用于 ctx 透传）。
var _ = context.Background
