package nodes

import (
	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// nodeConfigurable 底层 LoopSession 若支持「逐节点配置覆盖」则需满足的最小接口。
// 故意不把它塞进 agentsvc.LoopSession 接口——那样会逼着所有测试桩都实现 ApplyNodeOverride；
// 改为在节点执行器里做类型断言：生产环境的 loopSessionState 实现了它并真正生效，
// 测试桩未实现则该断言失败、自动跳过覆盖（行为不变），互不干扰。
type nodeConfigurable interface {
	ApplyNodeOverride(o *agentsvc.NodeModelOverride)
}

// NodeModelOverride 由 model / tools 节点的配置构造逐节点覆盖。
// 节点字段为空时对应项留空（ApplyNodeOverride 里回落到 worker 基线）。
func NodeModelOverride(n *loopdao.LoopNode) *agentsvc.NodeModelOverride {
	o := &agentsvc.NodeModelOverride{}
	if n == nil {
		return o
	}
	if n.WorkSystemPrompt != "" {
		o.SystemPrompt = n.WorkSystemPrompt
	}
	if n.WorkMode != "" {
		o.Mode = n.WorkMode
	}
	if n.WorkModelJSON != "" {
		o.Model = cfg.DefaultModelConfig().Merge(n.WorkModel())
	}
	if c := n.WorkConfig(); c != nil {
		o.Config = c
	}
	return o
}

// NodeReflectOverride 由 judge / validate 节点的判定配置构造逐节点覆盖。
// 仅覆盖系统提示词（reflectPrompt）与模型（reflectModel）；模式沿用 worker 默认。
func NodeReflectOverride(n *loopdao.LoopNode) *agentsvc.NodeModelOverride {
	o := &agentsvc.NodeModelOverride{}
	if n == nil {
		return o
	}
	if n.ReflectPrompt != "" {
		o.SystemPrompt = n.ReflectPrompt
	}
	if n.ReflectModelJSON != "" {
		o.Model = cfg.DefaultModelConfig().Merge(n.ReflectModel())
	}
	return o
}

// ApplyNodeOverride 把当前节点的配置覆盖注入底层会话（若底层会话支持）。
// 不支持（测试桩）时静默跳过，不报错。
func (c *NodeContext) ApplyNodeOverride(override *agentsvc.NodeModelOverride) {
	if c == nil || c.LS == nil {
		return
	}
	if nc, ok := c.LS.(nodeConfigurable); ok {
		nc.ApplyNodeOverride(override)
	}
}
