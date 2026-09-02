// Package model 翻译 Java com.mowen.chatroom.skill.model：
// Skill 的元数据值类型（SkillInfo）、渲染上下文（SkillContext）与作用域（SkillScope）。
package model

import "strings"

// SkillScope 作用域（发现来源优先级）。对应 Java com.mowen.chatroom.skill.model.SkillScope。
//
// 数值越小优先级越高：Local（工作区就近）覆盖 Repo 覆盖 User，依次类推；
// Plugin 兜底。与 grok-build 的 SkillScope 对齐。
//
// Java 用 enum + int priority；这里用字符串常量承载 key（即 name().toLowerCase()），
// 另以 map 维护优先级数值，避免引入 enum 仿真层。
type SkillScope string

const (
	// ScopeLocal 工作区就近目录（如工作区/skills）。最高优先级。
	ScopeLocal SkillScope = "local"
	// ScopeRepo 仓库根目录（如仓库/.grok/skills）。
	ScopeRepo SkillScope = "repo"
	// ScopeUser 用户级目录（如 ~/.grok/skills）。
	ScopeUser SkillScope = "user"
	// ScopeServer 服务端同步目录。
	ScopeServer SkillScope = "server"
	// ScopeBundled 平台内置 skill。
	ScopeBundled SkillScope = "bundled"
	// ScopePlugin 插件提供的 skill。最低优先级。
	ScopePlugin SkillScope = "plugin"
)

// 优先级数值表（越小越高），与 Java 枚举的 priority() 对齐。
var scopePriority = map[SkillScope]int{
	ScopeLocal:   0,
	ScopeRepo:    1,
	ScopeUser:    2,
	ScopeServer:  3,
	ScopeBundled: 4,
	ScopePlugin:  5,
}

// Priority 优先级数值（越小越高）。未知作用域回退 Local(0)。
func (s SkillScope) Priority() int {
	if n, ok := scopePriority[s]; ok {
		return n
	}
	return scopePriority[ScopeLocal]
}

// Key 字符串键（小写，等价于 Java 的 name().toLowerCase()）。
func (s SkillScope) Key() string {
	return string(s)
}

// HigherThan 是否高于另一作用域（更小数值）。other 为 nil/空时恒为真。
func (s SkillScope) HigherThan(other SkillScope) bool {
	return s.Priority() < other.Priority()
}

// ScopeOf 由字符串解析（兼容小写/kebab）。未知值回退 Local。
// 对应 Java SkillScope.of(String)。
func ScopeOf(s string) SkillScope {
	if strings.TrimSpace(s) == "" {
		return ScopeLocal
	}
	t := strings.ToLower(strings.TrimSpace(s))
	switch SkillScope(t) {
	case ScopeLocal, ScopeRepo, ScopeUser, ScopeServer, ScopeBundled, ScopePlugin:
		return SkillScope(t)
	}
	return ScopeLocal
}
