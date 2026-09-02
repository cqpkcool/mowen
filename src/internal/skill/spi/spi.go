// Package spi 翻译 Java com.mowen.chatroom.skill.spi：Skill 扩展核心接口族（SPI）。
//
// 包括 Skill（实体）、SkillLoader（发现/解析来源）、SkillRegistry（聚合/去重/查询）、
// SkillRenderer（变量替换与信封封装）。对应 grok-build 中 Skill 工具所操作的契约。
package spi

import (
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/skill/model"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// Skill Skill 扩展核心接口（SPI），对应 Java com.mowen.chatroom.skill.spi.Skill。
//
// 一个 skill 是一个具名、可调用（由模型或用户）的提示词模板：持有元数据与 Markdown body，
// 并能按调用参数渲染出最终交给模型的指令正文。
//
// Go 无 default 方法，Java 接口里的默认实现（info/build/grop）在此显式声明，
// 由具体类型（如 DefaultSkill）实现；Group/Info 不强制所有实现都有特殊逻辑。
type Skill interface {
	// Name 规范化后的 skill 名（slug，模型/用户可见的调用标识）。
	Name() string
	// DisplayName 展示名（缺省回退 Name）。
	DisplayName() string
	// Description 一句话描述。
	Description() string
	// Body 指令正文（Markdown，不含 frontmatter）。
	Body() string
	// Scope 作用域/优先级。
	Scope() model.SkillScope
	// UserInvocable 是否允许用户通过斜杠命令 / 调试面板调用。
	UserInvocable() bool
	// DisableModelInvocation 是否禁止模型自动调用（仅用户可触发）。
	DisableModelInvocation() bool
	// Enabled 是否启用（禁用后不进入清单、不参与渲染）。
	Enabled() bool
	// WhenToUse 触发短语（供模型判断是否调用，与 description 不同）。
	WhenToUse() string
	// Path SKILL.md 文件路径。
	Path() string
	// Group 前端分组标识（默认 "skill"）。
	Group() string
	// Render 按调用参数渲染 skill，产出最终交给模型的指令正文（含 <skill> 信封）。
	Render(args string, ctx *model.SkillContext) string
	// Info 导出元数据。
	Info() *model.SkillInfo
}

// SkillLoader Skill 加载器（SPI），对应 Java com.mowen.chatroom.skill.spi.SkillLoader。
//
// 从某一来源（磁盘目录、远端仓库等）发现并解析 skill。多个加载器的结果由
// SkillRegistry 聚合与去重。解析失败的项应跳过而非抛出。
type SkillLoader interface {
	// Load 加载本来源下的全部 skill（解析成功者）。
	Load() []Skill
}

// SkillRegistry Skill 注册表（SPI），对应 Java com.mowen.chatroom.skill.spi.SkillRegistry。
//
// 聚合多个 SkillLoader 的发现结果，按 name 去重（保留更高优先级作用域），并提供查找、
// 列举、状态与 Tool 桥接。生命周期由 Start/Stop/Reload 管理，通常在服务启动时调用一次 Start。
type SkillRegistry interface {
	// Enabled 是否启用。关闭后不加载任何 skill。
	Enabled() bool
	// Start 启动加载（按来源发现并聚合去重）。可重复调用（幂等）。
	Start()
	// Stop 停止并清空。
	Stop()
	// Reload 停止后重新启动（配置热刷后调用）。
	Reload()
	// All 去重后的全部 skill（按作用域优先级合并）。
	All() []Skill
	// Get 按 name 查找（去重后最高优先级的那一个）。
	Get(name string) Skill
	// Count skill 数量（去重后）。
	Count() int
	// EnabledCount 已启用且允许模型调用的 skill 数量。
	EnabledCount() int
	// AllTools 桥接为 Mowen 内置 Tool（group=skill），供 Agent 工具清单合并与模型调用。
	AllTools() []tsvc.Tool
	// Status 连接与工具清单状态（供 /api/skills 展示）。
	Status() jsonx.Object
}

// SkillRenderer Skill 渲染器（SPI），对应 Java com.mowen.chatroom.skill.spi.SkillRenderer。
//
// 把 skill 的 Markdown body 按调用参数与上下文渲染为最终交给模型的指令正文
// （变量替换 + <skill> 信封包裹）。
type SkillRenderer interface {
	// Render 渲染指定 skill。
	Render(skill Skill, args string, ctx *model.SkillContext) string
}
