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

// PolicyReviewOnly 评审专用策略：比 PolicyReadOnly 更严格，禁用一切「探索型」只读工具。
//
// 设计动机（评审范围失控 B 缺陷修复）：评审委员的角色是「评审 worker 本次 task 的回复与产出」，
// 而非「巡检整个工作目录」。原 PolicyReadOnly 放行了 list_dir / grep / read_file 等只读工具，
// 评审员会自行 list_dir 扫描目录、read_file 读取无关老文件，导致「hello」这类纯对话也被误判 FAIL。
//
// 本策略：
//   - 禁用 list_dir（目录探索入口）与 grep（全局内容搜索）—— 评审员无从「发现」task 之外的文件；
//   - 保留 read_file —— 但调用方（reviewer agent）应叠加「产物白名单」校验，只允许读本 task 产出的文件；
//   - 其余工具的可见性继承 ReadOnly 判定（默认只读工具仍可透出，如需要可继续叠加 PolicyFilter 黑名单）。
var PolicyReviewOnly ToolPolicy = policy{"review-only", func(t Tool) bool {
	switch t.Name() {
	case "list_dir", "grep":
		return false
	default:
		return t.ReadOnly()
	}
}}

// PolicyNone 禁用全部工具（纯问答）。
var PolicyNone ToolPolicy = policy{"none", func(Tool) bool { return false }}

// PolicyFilter 在 outer 策略之上叠加「黑名单」：名单内的工具一律不可见/不可调用，
// 其余仍由 outer 决定是否放行。用于 per-session 工具收窄（如评审委员禁用某几个工具）。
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
