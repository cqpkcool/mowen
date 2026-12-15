package handler

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	skill "github.com/mowen/mowen-go/src/internal/skill"
	"github.com/mowen/mowen-go/src/internal/skill/impl"
	"github.com/mowen/mowen-go/src/internal/skill/model"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// skillRoots / skillScanDepth 收口到 skill 包出口，避免 handler 直接依赖 impl 的路径解析。
func skillRoots(c cfg.ConfigService) []string { return skill.Roots(c) }
func skillScanDepth() int                     { return skill.ScanDepth() }

// 本文件实现「可视化编辑技能」的写侧与目录树路由，挂在 SkillHandler 上（同 /api/skills/*）。
// 与 skill_handler.go 的只读路由合起来构成前端技能编辑器的完整后端。
// 所有落盘经 impl 的 safePath / resolveEditable 校验，只写配置内的技能目录。

func (h *SkillHandler) maxNameLen() int {
	if h.config == nil {
		return impl.MaxNameLen
	}
	return h.config.SkillMaxNameLen()
}

func (h *SkillHandler) maxDescLen() int {
	if h.config == nil {
		return impl.MaxDescLen
	}
	return h.config.SkillMaxDescLen()
}

func (h *SkillHandler) writableRoot() string {
	if h.config == nil {
		return ""
	}
	return h.config.SkillsDir()
}

// tree 返回「每根一棵」的技能目录树 + 根目录元信息，供左栏展示嵌套层次。
func (h *SkillHandler) tree(c *services.Ctx) error {
	roots := skillRoots(h.config)
	res := impl.ScanTree(roots, h.writableRoot(), h.maxNameLen(), h.maxDescLen(), skillScanDepth())
	c.Ok(scanTreeToJson(res))
	return nil
}

// scanTreeToJson 把扫描结果转成前端回包。skill 节点带完整元数据 + 源码可选（detail 另取）。
func scanTreeToJson(res impl.SkillTreeResult) jsonx.Object {
	o := jsonx.NewObject()
	o.Put("scanDepth", res.ScanDepth)
	roots := jsonx.NewArray()
	for _, r := range res.Roots {
		ro := jsonx.NewObject()
		ro.Put("path", r.Path)
		ro.Put("scope", r.Scope)
		ro.Put("writable", r.Writable)
		ro.Put("exists", r.Exists)
		roots.Add(ro)
	}
	o.Put("roots", roots)
	trees := jsonx.NewArray()
	for _, n := range res.Tree {
		trees.Add(nodeToJson(n))
	}
	o.Put("trees", trees)
	return o
}

func nodeToJson(n *impl.SkillTreeNode) jsonx.Object {
	o := jsonx.NewObject()
	o.Put("type", n.Type)
	o.Put("name", n.Name)
	o.Put("path", n.Path)
	o.Put("abs", n.Abs)
	o.Put("writable", n.Writable)
	if n.Type == "skill" && n.Info != nil {
		info := n.Info.ToJson()
		info.Put("abs", n.Abs)
		o.Put("info", info)
	} else if n.Type == "dir" {
		children := jsonx.NewArray()
		for _, ch := range n.Children {
			children.Add(nodeToJson(ch))
		}
		o.Put("children", children)
	}
	return o
}

// source 返回单个 SKILL.md 的原文与解析后的元数据（「源码」页签 / 表单初值）。
func (h *SkillHandler) source(c *services.Ctx) error {
	abs := c.Str("path")
	roots := skillRoots(h.config)
	// 打开已有技能允许只读来源（workspace / 用户级）：可查看/预览/导出，只是不能保存/删除。
	resolved, writable, err := impl.ResolveReadable(abs, roots, h.writableRoot())
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	content, info, perr := impl.ReadSource(resolved, h.maxNameLen(), h.maxDescLen())
	o := jsonx.NewObject()
	o.Put("path", resolved)
	o.Put("source", content)
	o.Put("writable", writable)
	if perr != nil {
		o.Put("parseError", common.Brief(perr))
	}
	if info != nil {
		o.Put("info", info.ToJson())
	}
	c.Ok(o)
	return nil
}

// preview 预览「当前正在编辑的源码」渲染结果，不落盘、不进注册表。
func (h *SkillHandler) preview(c *services.Ctx) error {
	src := c.Require("source", "source", "body")
	args := c.Str("args", "arguments")
	path := c.Str("path", "name")
	if strings.TrimSpace(path) == "" {
		path = "preview/SKILL.md"
	}
	o := jsonx.NewObject()
	o.Put("name", "preview")
	o.Put("args", args)
	func() {
		defer func() {
			if r := recover(); r != nil {
				o.Put("ok", false)
				o.Put("error", common.Brief(toErrValue(r)))
			}
		}()
		info, perr := impl.ParseContent(src, path, model.ScopeLocal, h.maxNameLen(), h.maxDescLen())
		if perr != nil {
			panic(common.ErrBadRequest("源码解析失败: " + perr.Error()))
		}
		sk := impl.NewDefaultSkill(info, &impl.DefaultSkillRenderer{})
		sc := model.OfSkillContext(path, c.Str("sessionId", "session_id"))
		o.Put("rendered", sk.Render(args, sc))
		o.Put("ok", true)
	}()
	c.Ok(o)
	return nil
}

// create 新建技能：在可写技能根下建 <dir>/<slug>/SKILL.md。
func (h *SkillHandler) createSkill(c *services.Ctx) error {
	name := c.Require("name", "name", "displayName")
	dir := c.Str("dir", "folder", "parent")
	// 右键菜单按树节点的绝对路径定位父目录：后端换算成相对可写根的路径，前端不必猜盘符/大小写。
	if parent := c.Str("parentAbs", "parentPath"); parent != "" {
		dir = h.parentRel(c)
	}
	src := c.Str("source", "content")
	abs, info, err := impl.CreateSkill(h.writableRoot(), dir, name, src, h.maxNameLen(), h.maxDescLen())
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	h.afterWrite()
	o := jsonx.NewObject()
	o.Put("path", abs)
	o.Put("name", name)
	if info != nil {
		o.Put("info", info.ToJson())
	}
	c.Ok(o)
	return nil
}

// save 保存技能：整体替换 SKILL.md（表单页签传 source，源码页签原样传）。
func (h *SkillHandler) saveSkill(c *services.Ctx) error {
	abs := c.Str("path")
	src := c.Require("source", "source", "content")
	roots := skillRoots(h.config)
	resolved, err := impl.ResolveEditable(abs, roots, h.writableRoot())
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	if werr := impl.WriteSource(resolved, src); werr != nil {
		panic(common.ErrInternal("skill_save", werr))
	}
	h.afterWrite()
	_, info, perr := impl.ReadSource(resolved, h.maxNameLen(), h.maxDescLen())
	o := jsonx.NewObject()
	o.Put("path", resolved)
	if perr != nil {
		o.Put("parseError", common.Brief(perr))
	}
	if info != nil {
		o.Put("info", info.ToJson())
	}
	c.Ok(o)
	return nil
}

// remove 删除技能：删 SKILL.md 并清理空目录，root 是同名方法冲突故名 remove。
func (h *SkillHandler) remove(c *services.Ctx) error {
	abs := c.Str("path")
	roots := skillRoots(h.config)
	resolved, err := impl.ResolveEditable(abs, roots, h.writableRoot())
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	if derr := impl.DeleteSource(resolved, h.writableRoot()); derr != nil {
		panic(common.ErrInternal("skill_delete", derr))
	}
	h.afterWrite()
	c.OkEmpty()
	return nil
}

// afterWrite 落盘后热刷注册表 + 重建桥接工具，让新建/改名/删除立刻对模型可见。
func (h *SkillHandler) afterWrite() {
	if h.skills == nil {
		return
	}
	h.skills.Reload()
	if h.tools != nil {
		h.tools.ReplaceGroup(SKILL_GROUP, h.skills.AllTools())
	}
}
