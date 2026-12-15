package handler

// 「技能编辑器右键菜单」的后端路由：目录/技能级增删改查、资源管理器定位、
// URL 安装与网上技能检索。全部挂在已有 SkillHandler 上（同 /api/skills/*）。
//
// 写侧一律经 impl 的 RelDirUnderRoot / safePath 收敛到主技能目录；只读来源只允许
// 「在资源管理器中定位」这一种零写入动作。下载走 skill_net.go 的 SSRF 闸门。

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/skill/impl"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// parentRel 右键菜单传的是树节点的绝对路径，统一在后端换算成相对可写根的斜杠路径。
func (h *SkillHandler) parentRel(c *services.Ctx) string {
	abs := c.Str("parentAbs", "parentPath")
	if strings.TrimSpace(abs) == "" {
		return ""
	}
	rel, err := impl.RelDirUnderRoot(h.writableRoot(), abs)
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	return rel
}

// joinRel 把「父目录相对路径 + 名称」拼成落盘用的相对路径。
func joinRel(parent, name string) string {
	if strings.TrimSpace(parent) == "" {
		return name
	}
	return strings.TrimSuffix(parent, "/") + "/" + name
}

// reveal 在系统资源管理器中打开目录（传 SKILL.md 则打开它所在目录）。
func (h *SkillHandler) reveal(c *services.Ctx) error {
	path := c.Require("path", "path")
	dir, err := impl.RevealDir(path, skillRoots(h.config))
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	if oerr := openInExplorer(dir); oerr != nil {
		panic(common.ErrInternal("skill_reveal", oerr))
	}
	o := jsonx.NewObject()
	o.Put("path", path)
	o.Put("dir", dir)
	c.Ok(o)
	return nil
}

// mkdirSkill 在指定父目录下新建一层或多层目录（空目录也会出现在技能树里）。
func (h *SkillHandler) mkdirSkill(c *services.Ctx) error {
	name := c.Require("name", "name")
	rel := joinRel(h.parentRel(c), name)
	abs, err := impl.MkdirSkill(h.writableRoot(), rel)
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	o := jsonx.NewObject()
	o.Put("path", abs)
	c.Ok(o)
	return nil
}

// renameEntry 重命名技能目录或普通目录；技能会同步改写 frontmatter 的 name。
func (h *SkillHandler) renameEntry(c *services.Ctx) error {
	path := c.Require("path", "path")
	name := c.Require("name", "name")
	abs, info, err := impl.RenameEntry(path, name, h.writableRoot(), h.maxNameLen(), h.maxDescLen())
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	h.afterWrite()
	o := jsonx.NewObject()
	o.Put("path", abs)
	if info != nil {
		o.Put("info", info.ToJson())
	}
	c.Ok(o)
	return nil
}

// copyEntry 复制一整个技能目录（含 scripts / references 等附属文件）并改写 name。
func (h *SkillHandler) copyEntry(c *services.Ctx) error {
	path := c.Require("path", "path")
	name := c.Require("name", "name")
	abs, info, err := impl.CopySkill(path, name, h.writableRoot(), h.parentRel(c), h.maxNameLen(), h.maxDescLen())
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	h.afterWrite()
	o := jsonx.NewObject()
	o.Put("path", abs)
	if info != nil {
		o.Put("info", info.ToJson())
	}
	c.Ok(o)
	return nil
}

// deleteDir 删除可写技能根内的一个子目录（含其下全部技能），根本身与只读来源一律拒绝。
func (h *SkillHandler) deleteDir(c *services.Ctx) error {
	path := c.Require("path", "path")
	if err := impl.DeleteSkillDir(path, h.writableRoot()); err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	h.afterWrite()
	c.OkEmpty()
	return nil
}

// installResult 把安装结果转成统一回包。
func installResult(res *impl.InstalledSkill) jsonx.Object {
	o := jsonx.NewObject()
	o.Put("path", res.SkillFile)
	o.Put("files", res.Files)
	if res.Info != nil {
		o.Put("info", res.Info.ToJson())
	}
	return o
}

// installFromURL 下载一份 SKILL.md 或 zip 安装包并落盘；GitHub 仓库页 / skills.sh
// 详情页会自动换成 raw 地址。
func (h *SkillHandler) installFromURL(c *services.Ctx) error {
	raw := c.Require("url", "url")
	rel := h.parentRel(c)
	name := c.Str("name")
	overwrite := c.Bool("overwrite", false)
	var last error
	for _, u := range installCandidates(raw) {
		body, err := fetchRemote(u)
		if err != nil {
			last = err
			continue
		}
		files, err := skillFilesFromPayload(body, u)
		if err != nil {
			last = err
			continue
		}
		res, err := impl.InstallSkillFiles(h.writableRoot(), rel, name, files, overwrite, h.maxNameLen(), h.maxDescLen())
		if err != nil {
			panic(common.ErrBadRequest(err.Error()))
		}
		h.afterWrite()
		c.Ok(installResult(res))
		return nil
	}
	panic(common.ErrBadRequest("安装失败：" + common.Brief(last)))
}

// installOnline 按 skills.sh 检索结果（source + skillId）安装，逐个试候选 raw 地址。
func (h *SkillHandler) installOnline(c *services.Ctx) error {
	source := c.Require("source", "source")
	skillID := c.Require("skillId", "skillId", "skill_id")
	urls, err := onlineSkillURLs(source, skillID)
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	rel := h.parentRel(c)
	name := c.Str("name")
	overwrite := c.Bool("overwrite", false)
	var last error
	for _, u := range urls {
		body, err := fetchRemote(u)
		if err != nil {
			last = err
			continue
		}
		files, err := skillFilesFromPayload(body, u)
		if err != nil {
			last = err
			continue
		}
		res, err := impl.InstallSkillFiles(h.writableRoot(), rel, name, files, overwrite, h.maxNameLen(), h.maxDescLen())
		if err != nil {
			panic(common.ErrBadRequest(err.Error()))
		}
		h.afterWrite()
		c.Ok(installResult(res))
		return nil
	}
	panic(common.ErrBadRequest("未能从仓库取到 SKILL.md：" + common.Brief(last)))
}

// searchOnline 代理 skills.sh 的检索接口（服务端出网，前端只拿规范化结果）。
func (h *SkillHandler) searchOnline(c *services.Ctx) error {
	q := c.Require("q", "q", "query", "keyword")
	limit := c.QInt("limit", 10)
	arr, err := onlineSkillSearch(q, limit)
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	o := jsonx.NewObject()
	o.Put("query", q)
	o.Put("skills", arr)
	c.Ok(o)
	return nil
}
