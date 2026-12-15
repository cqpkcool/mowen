package handler

import (
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	skill "github.com/mowen/mowen-go/src/internal/skill"
	"github.com/mowen/mowen-go/src/internal/skill/model"
	skillspi "github.com/mowen/mowen-go/src/internal/skill/spi"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// SkillHandler 技能路由 /api/skills/*。
// 对应 Java com.mowen.chatroom.web.handler.SkillHandler。
type SkillHandler struct {
	config cfg.ConfigService
	tools  tsvc.ToolRegistry
	skills skillspi.SkillRegistry
}

// SKILL_GROUP Skill 工具在全局注册表中的分组名。
const SKILL_GROUP = "skill"

func NewSkillHandler(config cfg.ConfigService, tools tsvc.ToolRegistry, skills skillspi.SkillRegistry) *SkillHandler {
	return &SkillHandler{config: config, tools: tools, skills: skills}
}

func (h *SkillHandler) Register(r *services.Router) {
	r.Get("/api/skills", h.list)
	r.Get("/api/skills/status", h.status)
	r.Get("/api/skills/dirs", h.dirs)
	// 可视化编辑：字面段必须排在 :name 通配之前，否则被当成 name。
	r.Get("/api/skills/tree", h.tree)
	r.Get("/api/skills/source", h.source)
	r.Post("/api/skills/preview", h.preview)
	r.Post("/api/skills/create", h.createSkill)
	r.Post("/api/skills/save", h.saveSkill)
	r.Post("/api/skills/delete", h.remove)
	// 右键菜单：目录/技能级动作、资源管理器定位、URL 安装与网上技能检索。
	r.Post("/api/skills/reveal", h.reveal)
	r.Post("/api/skills/mkdir", h.mkdirSkill)
	r.Post("/api/skills/rename", h.renameEntry)
	r.Post("/api/skills/copy", h.copyEntry)
	r.Post("/api/skills/delete-dir", h.deleteDir)
	r.Post("/api/skills/install-url", h.installFromURL)
	r.Post("/api/skills/install-online", h.installOnline)
	r.Get("/api/skills/search-online", h.searchOnline)
	r.Post("/api/skills/reload", h.reload)
	r.Post("/api/skills/:name/render", h.render)
	r.Get("/api/skills/:name", h.detail)
}

func (h *SkillHandler) list(c *services.Ctx) error {
	arr := jsonx.NewArray()
	for _, s := range h.skills.All() {
		o := s.Info().ToJson()
		o.Remove("body") // 清单不带正文
		arr.Add(o)
	}
	o := jsonx.NewObject()
	o.Put("enabled", h.skills.Enabled())
	o.Put("count", h.skills.Count())
	o.Put("enabledCount", h.skills.EnabledCount())
	o.Put("skills", arr)
	c.Ok(o)
	return nil
}

func (h *SkillHandler) status(c *services.Ctx) error {
	c.Ok(h.skills.Status())
	return nil
}

func (h *SkillHandler) dirs(c *services.Ctx) error {
	arr := jsonx.NewArray()
	for _, p := range skill.Roots(h.config) {
		o := jsonx.NewObject()
		o.Put("path", p)
		o.Put("exists", common.IsDir(p))
		arr.Add(o)
	}
	o := jsonx.NewObject()
	o.Put("scanDepth", skill.ScanDepth())
	o.Put("dirs", arr)
	c.Ok(o)
	return nil
}

func (h *SkillHandler) detail(c *services.Ctx) error {
	s := h.require(c.Param("name"))
	c.Ok(s.Info().ToJson())
	return nil
}

// render 预览渲染：等价于模型调用该 skill 工具时实际拿到的正文。
func (h *SkillHandler) render(c *services.Ctx) error {
	s := h.require(c.Param("name"))
	args := c.Str("args")
	sessionID := c.Str("sessionId", "session_id")
	sc := model.OfSkillContext(s.Path(), sessionID)
	o := jsonx.NewObject()
	o.Put("name", s.Name())
	o.Put("args", args)
	func() {
		defer func() {
			if r := recover(); r != nil {
				o.Put("ok", false)
				o.Put("error", common.Brief(toErrValue(r)))
			}
		}()
		o.Put("rendered", s.Render(args, sc))
		o.Put("ok", true)
	}()
	c.Ok(o)
	return nil
}

func (h *SkillHandler) reload(c *services.Ctx) error {
	h.skills.Reload()
	n := h.tools.ReplaceGroup(SKILL_GROUP, h.skills.AllTools())
	log.Info("技能已重载：发现 " + itoa(h.skills.Count()) + " 个，桥接工具 " + itoa(n) + " 个")
	o := h.skills.Status()
	o.Put("bridgedTools", n)
	c.Ok(o)
	return nil
}

func (h *SkillHandler) require(name string) skillspi.Skill {
	if isBlank(name) {
		panic(common.ErrBadRequest("缺少参数: name"))
	}
	s := h.skills.Get(name)
	if s == nil {
		panic(common.ErrNotFound("技能不存在: " + name))
	}
	return s
}

// toErrValue 把任意值规范为 error（供 recover 兜底）。
func toErrValue(rec any) error {
	if err, ok := rec.(error); ok {
		return err
	}
	return common.ErrInternal("panic", nil)
}
