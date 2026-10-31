package handler

// 节点接口声明的 HTTP 出口。
//
// 这份交付只为一个目的存在：让「输入/输出接口变量」与「连线兼容判据」有一处真身。
// 判据表住在 src/internal/loop/dao/node_iface.go——前端拖线时查的是这里下发的**预计算矩阵**，
// 不在 JS 里再实现一遍「必需输入 ⊆ 上游产出」的算式；后端 createEdge 调的是同一个
// loopdao.EdgeVerdictOf。两条路读同一段代码，页签上的说明与实际拦不拦不可能对不上。

import (
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// nodeInterfaces 交付逐类节点的接口声明（输入表 / 输出表 / 可接上下游）与全对连线矩阵。
//
// 与 /templates 同一类：只读、纯静态、不落库，因此不 ensureLoop——画布还没建出来时
// 也要能取到（新建 worker 后第一次打开画布就是这个次序）。
func (h *AgentLoopHandler) nodeInterfaces(c *services.Ctx) error {
	c.Ok(loopdao.NodeInterfaceDocOf())
	return nil
}
