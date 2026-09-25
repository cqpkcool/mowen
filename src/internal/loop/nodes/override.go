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

// NodeModelOverride 由 model / tools 节点的配置构造逐节点覆盖。
// 节点字段为空时对应项留空（ApplyNodeOverride 里回落到 worker 基线）。
//
// 【模型不覆盖】model / tools 节点的 WorkModelJSON 仅是创建时的信息拷贝（模板 seed 行为），
// 运行时始终使用 worker 当前的生效模型配置（workerModelCfg），不做节点级覆盖。
// 理由：用户改 worker 模型后期望所有「干活节点」立即生效；而 WorkModelJSON 是固化快照，
// 无法区分「自动拷贝已陈旧」vs「用户有意设了不同模型」，若按旧值覆盖反而导致新配置永不生效。
// judge / validate 的 NodeReflectOverride 同此口径：判定也只覆盖提示词，不覆盖模型。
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
// 只覆盖系统提示词（审查角色）；模型与模式一律沿用 worker 现行配置。
//
// 模型不覆盖的理由与 NodeModelOverride 同源，且这一路曾因覆盖而酿成真实失效：
// ReflectModelJSON / WorkModelJSON 都是播种那一刻从 worker 拷来的固化快照（见 templates.go Apply
// 的反思派生），之后改 worker 模型对它们永不生效，而反思模型的独立配置入口早已从面板移除。
// 于是「用户改了 worker 模型」时，干活的 model 节点跟随新模型、判定节点却仍用 modelsEqual 判出的
// 陈旧快照去覆盖会话模型（loop_session.go 会据此重建 client）——不是打到旧模型，
// 就是旧 provider 吊销后直接鉴权失败。这与面板「判定统一使用 worker 模型」的文案直接矛盾。
// eval 会话构造时本就带 ctx.Req.Model（worker 现行配置），不覆盖即为正确值。
//
// 审查提示词保留覆盖（enableReflect=true 用 ReflectPrompt）：它是判定角色的语义，
// 播种后不随 worker 漂移是可接受的，与「模型跟不跟随」是两回事。
func NodeReflectOverride(n *loopdao.LoopNode) *agentsvc.NodeModelOverride {
	o := &agentsvc.NodeModelOverride{}
	if n == nil {
		return o
	}
	if n.EnableReflect {
		if n.ReflectPrompt != "" {
			o.SystemPrompt = n.ReflectPrompt
		}
		return o
	}
	// 未启用独立反思：判定沿用本节点的干活提示词。
	if n.WorkSystemPrompt != "" {
		o.SystemPrompt = n.WorkSystemPrompt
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
