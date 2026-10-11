package services

import (
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// RolePreset 持久化层实体：角色预设，对应 role_presets 表。
type RolePreset struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Role         string `json:"role"`
	SystemPrompt string `json:"systemPrompt"`
	Mode         string `json:"mode"`
	// DefaultTools 该角色的默认工具白名单（function calling 工具名）。
	// 空 = 不限制：预设不表态，套用它的 worker 保持原有工具勾选，运行期仍按 worker 自身配置注册。
	DefaultTools []string `json:"defaultTools"`
	SortOrder    int      `json:"sortOrder"`
	BuiltIn      bool     `json:"builtIn"`
	CreatedAt    int64    `json:"createdAt"`
}

// ToJSON 对外 JSON。
func (p *RolePreset) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", p.ID)
	o.Put("name", p.Name)
	o.Put("role", p.Role)
	o.Put("systemPrompt", p.SystemPrompt)
	o.Put("system_prompt", p.SystemPrompt)
	o.Put("mode", p.Mode)
	// 未限制时下发 null（而非空数组）：前端靠「是不是数组」区分「不限制」与「限制但一个都没勾」。
	var tools any
	if p.DefaultTools != nil {
		tools = jsonx.StrArray(p.DefaultTools)
	}
	o.Put("defaultTools", tools)
	o.Put("default_tools", tools)
	o.Put("sortOrder", p.SortOrder)
	o.Put("sort_order", p.SortOrder)
	o.Put("builtIn", p.BuiltIn)
	o.Put("built_in", p.BuiltIn)
	o.Put("createdAt", p.CreatedAt)
	return o
}

// IRolePresetDao 持久化层契约：role_presets 表。
type IRolePresetDao interface {
	// Create 插入；name 重复时返回 DUPLICATE_NAME。
	Create(p *RolePreset) (*RolePreset, error)
	// FindByID 按 id 查找，不存在返回 nil（数据库异常返回 error）。
	FindByID(id string) (*RolePreset, error)
	// List 列出全部预设（按 sort_order 升序）。
	List() ([]*RolePreset, error)
	// Update 全量更新（除 id / created_at / built_in）；不存在返回 NOT_FOUND。
	Update(p *RolePreset) (*RolePreset, error)
	// Delete 删除非内置预设；内置预设不允许删除（返回 BAD_REQUEST）；不存在返回 NOT_FOUND。
	Delete(id string) error
	// EnsureBuiltIns 确保内置预设已初始化（幂等）。
	EnsureBuiltIns()
}
