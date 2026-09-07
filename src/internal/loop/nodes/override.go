package nodes

import (
	"strings"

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

// modelsEqual 判断两个模型配置的「核心身份」是否一致（provider + model + baseUrl）。
// 用于区分「用户显式给该节点设了不同模型」vs「创建时自动拷贝自 worker（应跟随 worker 最新配置）」。
func modelsEqual(a, b cfg.ModelConfig) bool {
	return strings.EqualFold(a.Provider, b.Provider) &&
		strings.EqualFold(a.Model, b.Model) &&
		strings.EqualFold(a.BaseURL, b.BaseURL)
}

// NodeModelOverride 由 model / tools 节点的配置构造逐节点覆盖。
// 节点字段为空时对应项留空（ApplyNodeOverride 里回落到 worker 基线）。
//
// 【模型不覆盖】model / tools 节点的 WorkModelJSON 仅是创建时的信息拷贝（模板 seed 行为），
// 运行时始终使用 worker 当前的生效模型配置（workerModelCfg），不做节点级覆盖。
// 理由：用户改 worker 模型后期望所有「干活节点」立即生效；而 WorkModelJSON 是固化快照，
// 无法区分「自动拷贝已陈旧」vs「用户有意设了不同模型」，若按旧值覆盖反而导致新配置永不生效。
// 若需要节点级模型差异（如 judge 用便宜模型），应使用 NodeReflectOverride + ReflectModelJSON 独立字段。
func NodeModelOverride(n *loopdao.LoopNode, _ cfg.ModelConfig) *agentsvc.NodeModelOverride {
	o := &agentsvc.NodeModelOverride{}
	if n == nil {
		return o
	}
	if n.WorkSystemPrompt != "" {
		o.SystemPrompt = n.WorkSystemPrompt
		// 规划者节点：旧种子提示词过薄，模型易把用户需求原样复述成计划开头（看起来像「模型把我的话当回复吐出来」）。
		// 运行时对仍使用旧默认提示词的规划节点追加「禁止复述」约束，覆盖存量 worker，无需手动改画布或迁移 DB。
		// 新 seeds 的提示词已含该约束（plannerAntiEchoMarker），此处不会重复追加。
		if n.WorkRole == "规划者" && !strings.Contains(o.SystemPrompt, loopdao.PlannerAntiEchoMarker) {
			o.SystemPrompt = o.SystemPrompt + loopdao.PlannerAntiEchoSuffix()
		}
	}
	if n.WorkMode != "" {
		o.Mode = n.WorkMode
	}
	// 模型：不覆盖，始终跟随 worker 当前配置（见函数文档）。
	if c := n.WorkConfig(); c != nil {
		o.Config = c
	}
	return o
}

// NodeReflectOverride 由 judge / validate 节点的判定配置构造逐节点覆盖。
// 仅覆盖系统提示词与模型；模式沿用 worker 默认。
//
// 配置源由 enableReflect 决定：
//   - true（启用独立反思）：用反思配置 reflectPrompt / reflectModel——可换审查角色与审查模型；
//   - false：沿用该节点自己的干活配置 workSystemPrompt / workModel。
//
// 两种取值在默认形态下等价（模板 seeds 与新建节点都会把干活配置与反思配置一并复制自 worker），
// 因此本语义不会改变既有判定行为；只有用户显式配了不同的反思配置并打开开关时才会分叉。
// 默认模板 seeds 出的 judge / validate 节点一律置 enableReflect=true（见 loop/dao/templates.go）。
func NodeReflectOverride(n *loopdao.LoopNode, workerModelCfg cfg.ModelConfig) *agentsvc.NodeModelOverride {
	o := &agentsvc.NodeModelOverride{}
	if n == nil {
		return o
	}
	if !n.EnableReflect {
		// 未启用独立反思：判定就沿用干活配置。
		if n.WorkSystemPrompt != "" {
			o.SystemPrompt = n.WorkSystemPrompt
		}
		if n.WorkModelJSON != "" {
			nodeModel := cfg.DefaultModelConfig().Merge(n.WorkModel())
			if !modelsEqual(nodeModel, workerModelCfg) {
				o.Model = nodeModel
			}
		}
		return o
	}
	if n.ReflectPrompt != "" {
		o.SystemPrompt = n.ReflectPrompt
	}
	if n.ReflectModelJSON != "" {
		nodeModel := cfg.DefaultModelConfig().Merge(n.ReflectModel())
		if !modelsEqual(nodeModel, workerModelCfg) {
			o.Model = nodeModel
		}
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
