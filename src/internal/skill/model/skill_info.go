package model

import "github.com/mowen/mowen-go/src/internal/jsonx"

// SkillInfo Skill 元数据（值类型），对应 Java com.mowen.chatroom.skill.model.SkillInfo。
//
// 描述一个 skill 的身份、展示信息与开关。body（指令正文）单独持有，
// 由 spi.Skill#Body 提供，便于渲染时按需替换变量。
//
// 字段对齐 Java（camelCase→PascalCase）。Java 用 Builder 构造；Go 侧直接以结构体字面量
// 构造等价（见 impl 的 parser），默认值在构造处显式写出。
type SkillInfo struct {
	Name                   string
	DisplayName            string
	Description            string
	ShortDescription       string
	Author                 string
	ArgumentHint           string
	WhenToUse              string
	Path                   string
	Scope                  SkillScope
	UserInvocable          bool
	DisableModelInvocation bool
	Enabled                bool
	Body                   string
	Examples               []string
}

// DisplayNameOrDefault 展示名（缺省回退 Name）。对应 Java displayName()。
func (s *SkillInfo) DisplayNameOrDefault() string {
	if s.DisplayName != "" {
		return s.DisplayName
	}
	return s.Name
}

// ScopeOrDefault 作用域，空值回退 Local。
func (s *SkillInfo) ScopeOrDefault() SkillScope {
	if s.Scope == "" {
		return ScopeLocal
	}
	return s.Scope
}

// ToJson 转为前端展示用的 JSON。对应 Java SkillInfo.toJson()。
func (s *SkillInfo) ToJson() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("name", s.Name)
	o.Put("displayName", s.DisplayNameOrDefault())
	o.Put("description", s.Description)
	o.Put("shortDescription", s.ShortDescription)
	o.Put("author", s.Author)
	o.Put("argumentHint", s.ArgumentHint)
	o.Put("whenToUse", s.WhenToUse)
	o.Put("path", s.Path)
	o.Put("scope", s.ScopeOrDefault().Key())
	o.Put("userInvocable", s.UserInvocable)
	o.Put("disableModelInvocation", s.DisableModelInvocation)
	o.Put("enabled", s.Enabled)
	o.Put("hasBody", s.Body != "")
	examples := s.Examples
	if len(examples) == 0 {
		o.Put("examples", jsonx.NewArray())
	} else {
		arr := jsonx.NewArray()
		for _, e := range examples {
			arr.Add(e)
		}
		o.Put("examples", arr)
	}
	return o
}
