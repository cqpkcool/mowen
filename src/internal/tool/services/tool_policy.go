package services

// ToolPolicy 工具可用性策略（替代分散在各处的 readOnly 布尔判断）。
//
// 由调用方按会话模式选择，注册表据此过滤暴露给模型的工具清单。
type ToolPolicy interface {
	// ID 策略标识。
	ID() string
	// Allow 是否允许模型看到并调用该工具。
	Allow(tool Tool) bool
}

type policy struct {
	id    string
	allow func(Tool) bool
}

func (p policy) ID() string       { return p.id }
func (p policy) Allow(t Tool) bool { return p.allow(t) }

// PolicyFull 全量放行。
var PolicyFull ToolPolicy = policy{"full", func(Tool) bool { return true }}

// PolicyReadOnly 仅只读工具（ask / plan 模式）。
var PolicyReadOnly ToolPolicy = policy{"read-only", func(t Tool) bool { return t.ReadOnly() }}

// PolicyNone 禁用全部工具（纯问答）。
var PolicyNone ToolPolicy = policy{"none", func(Tool) bool { return false }}

// PolicyFilter 在 outer 策略之上叠加「黑名单」：名单内的工具一律不可见/不可调用，
// 其余仍由 outer 决定是否放行。用于 per-session 工具收窄。
// denied 为空时退回 outer 本身（零开销）。
func PolicyFilter(outer ToolPolicy, denied []string) ToolPolicy {
	if len(denied) == 0 {
		return outer
	}
	set := make(map[string]bool, len(denied))
	for _, n := range denied {
		set[n] = true
	}
	base := outer
	if base == nil {
		base = PolicyFull
	}
	return policy{"filter", func(t Tool) bool {
		if set[t.Name()] {
			return false
		}
		return base.Allow(t)
	}}
}
