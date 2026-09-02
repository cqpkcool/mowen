// Package skill 是 skill 模块唯一出口：按发现目录装配技能注册表。
//
// 与 tool 包对称——上层只依赖本包，SKILL.md 解析、frontmatter 读取、变量渲染等
// 细节锁在 internal/skill/{model,spi,impl}。对应 Java com.mowen.chatroom.skill 包
// （尤其 SkillFactory）。
package skill

// SkillError Skill 扩展异常：解析、发现、渲染或调用 skill 过程中的错误。
// 对应 Java com.mowen.chatroom.skill.exception.SkillException。
type SkillError struct {
	Msg   string
	Cause error
}

func (e *SkillError) Error() string { return e.Msg }

func (e *SkillError) Unwrap() error { return e.Cause }

// NewSkillError 构造错误（message）。
func NewSkillError(msg string) *SkillError {
	return &SkillError{Msg: msg}
}

// WrapSkillError 构造带 cause 的错误。
func WrapSkillError(msg string, cause error) *SkillError {
	return &SkillError{Msg: msg, Cause: cause}
}
