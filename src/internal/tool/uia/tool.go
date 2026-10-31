package uia

import (
	"fmt"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// uiaTool 实现 services.Tool：嵌一份 *services.BaseTool 拿元数据，
// Execute 直接转发到 def.Handler（与 nuphus.nuphusTool 同形）。
type uiaTool struct {
	*services.BaseTool
	def *ToolDef
}

// Execute 实现 services.Tool：把模型传入的参数交给对应的处理器。
// 取消令牌短路在前；处理器缺席（def 没绑 Handler）按工具自身契约报错，
// 不靠注册表那层的 panic 兜底。
func (t *uiaTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	if ctx != nil && ctx.Cancelled() {
		return "", fmt.Errorf("工具执行已取消: %s", t.Name())
	}
	if t.def == nil || t.def.Handler == nil {
		return "", fmt.Errorf("工具 %s 未绑定处理器", t.Name())
	}
	return t.def.Handler(args, ctx)
}

// ensure 编译期确认 uiaTool 满足 services.Tool 接口。
var _ services.Tool = (*uiaTool)(nil)
