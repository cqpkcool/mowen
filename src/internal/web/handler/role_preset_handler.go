package handler

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// RolePresetHandler 角色预设 CRUD 路由 /api/ai/role-presets。
// 对应 Java com.mowen.chatroom.web.handler.RolePresetHandler。
type RolePresetHandler struct {
	presets daosvc.IRolePresetDao
	// owner 用于发布角色预设变更事件（SSE 驱动前端角色预设下拉框 / 维护面板即时刷新），
	// 与 ReviewHandler 同构；为 nil（单测隔离）时静默跳过发布。
	owner *WorkerHandler
	// tools 全局工具注册表：「AI 新建预设」既要把它当可选工具清单喂给模型，
	// 又要拿它把模型现编的工具名筛掉。为 nil（扩展未装配）时该路由给出可见错误而不是空转。
	tools tsvc.ToolRegistry
}

// PRESET_PREFIXES 路由前缀。
var PRESET_PREFIXES = []string{"/api/ai/role-presets"}

func NewRolePresetHandler(presets daosvc.IRolePresetDao, owner *WorkerHandler, tools tsvc.ToolRegistry) *RolePresetHandler {
	return &RolePresetHandler{presets: presets, owner: owner, tools: tools}
}

// emit 发布角色预设变更事件（SSE 驱动前端刷新），owner 未注入时静默跳过。
func (h *RolePresetHandler) emit() {
	if h.owner != nil {
		h.owner.PublishEvent(common.WebEvent{Type: common.EventRolePresets})
	}
}

func (h *RolePresetHandler) Register(r *services.Router) {
	for _, p := range PRESET_PREFIXES {
		r.Get(p, h.list)
		r.Post(p, h.create)
		// 只给一个角色名，其余字段（定位/提示词/模式/默认工具/画布类型）由一次 function calling 生成。
		r.Post(p+"/auto-generate", h.autoGenerate)
		// 13 类默认画布的 type + 中文 label 清单：维护面板要显示「画布」列、编辑弹窗要给单选，
		// 而这三处都不在某个员工名下——现成的那份清单挂在 /api/ai/workers/:workerId/agentloop/templates，
		// 拿它得先有一个 worker id，而维护预设的时候还没有员工。LoopTemplateTypes() 是纯函数，
		// 这里原样转一道，不复制第二份类型表。
		r.Get(p+"/loop-types", h.listLoopTypes)
		r.Put(p+"/:id", h.update)
		r.Delete(p+"/:id", h.remove)
	}
}

// listLoopTypes GET /api/ai/role-presets/loop-types。
func (h *RolePresetHandler) listLoopTypes(c *services.Ctx) error {
	arr := jsonx.NewArray()
	for _, m := range loopdao.LoopTemplateTypes() {
		arr.Add(jsonx.NewObject().Put("type", m.Type).Put("label", m.Label).Put("description", m.Description))
	}
	c.Ok(arr)
	return nil
}

// presetLoopTypeArg 收 loopType 这一格，区分「没表达」与「表达成不表态」。
//
// 两个读者：角色预设的 create/update（存这一列），以及新建员工（只取它当铺画布的类型，不落库）。
// 与 defaultTools 同一套三态口径：缺键 = 这一格没动（update 时保留原值），空串 = 主动选回「不表态」。
// 非空值必须是 13 类之一，否则直接报错而不是静默回落 standard——这一格是用户在编辑里手选的，
// 拼错的意思是「他以为选了 e2e-test，实际存成了标准循环」，那比保存失败难查得多。
func presetLoopTypeArg(b jsonx.Object) (string, bool) {
	if b == nil || !b.Has("loopType") {
		return "", false
	}
	v := strings.TrimSpace(b.StrOr("loopType", ""))
	if v == "" {
		return "", true
	}
	if !loopdao.IsValidLoopType(v) {
		panic(common.ErrBadRequest("不支持的画布类型「" + v + "」，请从下拉清单里选"))
	}
	return v, true
}

func (h *RolePresetHandler) list(c *services.Ctx) error {
	list, err := h.presets.List()
	if err != nil {
		rethrow(err, "列出角色预设失败")
	}
	arr := jsonx.NewArray()
	for _, rp := range list {
		arr.Add(rp.ToJSON())
	}
	c.Ok(arr)
	return nil
}

func (h *RolePresetHandler) create(c *services.Ctx) error {
	b := c.Body()
	rp := &daosvc.RolePreset{}
	rp.Name = c.Require("name", "name")
	rp.Role = b.StrOr("role", "")
	rp.SystemPrompt = b.StrOr("systemPrompt", b.StrOr("system_prompt", ""))
	rp.Mode = firstNonBlank(b.StrOr("mode", ""), "assistant")
	// defaultTools：缺键 = 不限制（nil）；显式空数组 = 限制但零工具。两者语义不同，不能合并处理。
	if b.Has("defaultTools") {
		rp.DefaultTools = b.StrList("defaultTools")
	}
	if v, ok := presetLoopTypeArg(b); ok {
		rp.LoopType = v
	}
	if b.Has("sortOrder") {
		rp.SortOrder = b.Int("sortOrder")
	}
	rp.BuiltIn = false // 通过 API 创建的永远不是内置
	if _, err := h.presets.Create(rp); err != nil {
		rethrow(err, "创建角色预设失败")
	}
	log.Info("创建角色预设 " + rp.ID + " / " + rp.Name)
	h.emit()
	c.Ok(rp.ToJSON())
	return nil
}

func (h *RolePresetHandler) update(c *services.Ctx) error {
	id := c.Param("id")
	rp := h.mustPreset(id)
	b := c.Body()
	if b.Has("name") {
		// 兼容多别名取值
		rp.Name = firstNonBlank(b.StrOr("name", ""), rp.Name)
	}
	if has(b, "role") {
		rp.Role = b.StrOr("role", rp.Role)
	}
	if has(b, "systemPrompt", "system_prompt") {
		rp.SystemPrompt = firstNonBlank(b.StrOr("systemPrompt", ""), b.StrOr("system_prompt", ""), rp.SystemPrompt)
	}
	if has(b, "mode") {
		rp.Mode = b.StrOr("mode", rp.Mode)
	}
	if b.Has("defaultTools") {
		rp.DefaultTools = b.StrList("defaultTools")
	}
	// 缺键时不动：rp 是从库里读出来的整行，而 Update 是全量写，静默回落会把用户上次选的画布抹平。
	if v, ok := presetLoopTypeArg(b); ok {
		rp.LoopType = v
	}
	if b.Has("sortOrder") {
		rp.SortOrder = b.Int("sortOrder")
	}
	if _, err := h.presets.Update(rp); err != nil {
		rethrow(err, "更新角色预设失败")
	}
	h.emit()
	c.Ok(rp.ToJSON())
	return nil
}

func (h *RolePresetHandler) remove(c *services.Ctx) error {
	id := c.Param("id")
	if err := h.presets.Delete(id); err != nil {
		rethrow(err, "删除角色预设失败")
	}
	log.Info("删除角色预设 " + id)
	h.emit()
	c.OkEmpty()
	return nil
}

func (h *RolePresetHandler) mustPreset(id string) *daosvc.RolePreset {
	rp, err := h.presets.FindByID(id)
	if err != nil || rp == nil {
		panic(common.ErrNotFound("角色预设不存在: " + id))
	}
	return rp
}
