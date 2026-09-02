// Package impl 翻译 Java com.mowen.chatroom.skill.internal：Skill 的默认实现与装配细节。
package impl

import (
	"github.com/mowen/mowen-go/src/internal/skill/model"
	"github.com/mowen/mowen-go/src/internal/skill/spi"
)

// DefaultSkill Skill 默认实现，对应 Java com.mowen.chatroom.skill.internal.DefaultSkill。
//
// 持有 SkillInfo 与 SkillRenderer，并委托渲染（渲染器为 nil 时直接返回 body）。
type DefaultSkill struct {
	info     *model.SkillInfo
	renderer spi.SkillRenderer
}

// NewDefaultSkill 构造默认 skill。
func NewDefaultSkill(info *model.SkillInfo, renderer spi.SkillRenderer) *DefaultSkill {
	return &DefaultSkill{info: info, renderer: renderer}
}

func (s *DefaultSkill) Name() string { return s.info.Name }

func (s *DefaultSkill) DisplayName() string { return s.info.DisplayNameOrDefault() }

func (s *DefaultSkill) Description() string { return s.info.Description }

func (s *DefaultSkill) Body() string { return s.info.Body }

func (s *DefaultSkill) Scope() model.SkillScope { return s.info.ScopeOrDefault() }

func (s *DefaultSkill) UserInvocable() bool { return s.info.UserInvocable }

func (s *DefaultSkill) DisableModelInvocation() bool { return s.info.DisableModelInvocation }

func (s *DefaultSkill) Enabled() bool { return s.info.Enabled }

func (s *DefaultSkill) WhenToUse() string { return s.info.WhenToUse }

func (s *DefaultSkill) Path() string { return s.info.Path }

func (s *DefaultSkill) Group() string { return "skill" }

func (s *DefaultSkill) Render(args string, ctx *model.SkillContext) string {
	if s.renderer == nil {
		return s.info.Body
	}
	return s.renderer.Render(s, args, ctx)
}

// Info 导出元数据。对应 Java DefaultSkill.info()。
func (s *DefaultSkill) Info() *model.SkillInfo { return s.info }
