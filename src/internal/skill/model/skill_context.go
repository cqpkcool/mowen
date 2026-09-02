package model

import (
	"path/filepath"
)

// SkillContext Skill 渲染上下文，对应 Java com.mowen.chatroom.skill.model.SkillContext
// （grok-build 的 SubstitutionContext）。
//
// 携带渲染变量替换所需的运行期信息：
//   - SkillDir — SKILL.md 所在目录（供 ${SKILL_DIR} 替换）；
//   - SessionID — 当前会话 id（供 ${SESSION_ID} 替换）；
//   - SkillName / SkillPath — 便于诊断。
type SkillContext struct {
	SkillName string
	SkillPath string
	SkillDir  string
	SessionID string
}

// OfSkillContext 由 SKILL.md 路径与会话 id 构造（自动推导所在目录）。
// 对应 Java SkillContext.of(String skillPath, String sessionId)。
//
// 语义陷阱：Java 中 name 取「父目录的文件名」(parent.getFileName())，即含 SKILL.md 的目录名；
// dir 取「父目录路径」。无父目录时两者回退空串。
func OfSkillContext(skillPath, sessionID string) *SkillContext {
	dir := ""
	name := ""
	if skillPath != "" {
		p := filepath.Clean(skillPath)
		parent := filepath.Dir(p)
		// 无真实父目录：与 Java getParent()==null 一致，回退空串。
		if parent != "" && parent != "." && parent != string(filepath.Separator) {
			dir = parent
			name = filepath.Base(parent)
		}
	}
	return &SkillContext{
		SkillName: name,
		SkillPath: skillPath,
		SkillDir:  dir,
		SessionID: sessionID,
	}
}

// SkillDir 所在目录，nil/空回退 ""。
func (c *SkillContext) SkillDirOrEmpty() string {
	if c == nil || c.SkillDir == "" {
		return ""
	}
	return c.SkillDir
}

// SessionID 会话 id，nil/空回退 ""。
func (c *SkillContext) SessionIDOrEmpty() string {
	if c == nil || c.SessionID == "" {
		return ""
	}
	return c.SessionID
}
