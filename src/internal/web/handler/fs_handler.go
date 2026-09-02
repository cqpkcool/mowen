package handler

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// FsHandler 磁盘浏览路由 /api/fs/*：给「选择 worker 工作目录」用。只读，不做写入/删除。
// 对应 Java com.mowen.chatroom.web.handler.FsHandler。
type FsHandler struct {
	config cfg.ConfigService
}

func NewFsHandler(config cfg.ConfigService) *FsHandler {
	return &FsHandler{config: config}
}

func (h *FsHandler) Register(r *services.Router) {
	r.Get("/api/fs/drives", h.drives)
	r.Get("/api/fs/browse", h.browse)
	r.Get("/api/fs/workspace", h.workspace)
}

func (h *FsHandler) drives(c *services.Ctx) error {
	arr := jsonx.NewArray()
	for _, d := range listDrives() {
		_, err := os.Stat(d)
		o := jsonx.NewObject()
		o.Put("path", d)
		o.Put("name", d)
		if err == nil {
			o.Put("total", 0) // 体积探测跨平台成本高，目录浏览场景不需要
			o.Put("free", 0)
		}
		arr.Add(o)
	}
	data := jsonx.NewObject()
	data.Put("drives", arr)
	data.Put("home", homeDir())
	data.Put("cwd", cwdDir())
	data.Put("workspace", h.config.Workspace())
	c.Ok(data)
	return nil
}

func (h *FsHandler) browse(c *services.Ctx) error {
	raw := c.Q("path")
	var dir string
	if isBlank(raw) {
		dir = h.config.Workspace()
	} else {
		dir = filepath.Clean(raw)
	}
	// 【安全】目录浏览本就允许跨盘，但不应暴露系统敏感目录与凭据目录。
	// 配合 CORS 收敛（外部网页拿不到响应）形成纵深防御。
	if forbidden, why := common.IsForbiddenWorkingDir(dir); forbidden {
		panic(common.ErrForbidden("不允许浏览该目录（" + why + "）: " + dir))
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		panic(common.ErrNotFound("目录不存在: " + dir))
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		rethrow(err, "读取目录失败")
	}
	sort.Slice(entries, func(i, j int) bool {
		di, dj := entries[i].IsDir(), entries[j].IsDir()
		if di != dj {
			return dj
		}
		return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
	})
	arr := jsonx.NewArray()
	for _, e := range entries {
		fi, _ := e.Info()
		o := jsonx.NewObject()
		o.Put("name", e.Name())
		o.Put("path", filepath.Join(dir, e.Name()))
		o.Put("isDir", e.IsDir())
		o.Put("is_dir", e.IsDir())
		if fi != nil && !e.IsDir() {
			o.Put("size", fi.Size())
		}
		arr.Add(o)
	}
	data := jsonx.NewObject()
	data.Put("path", dir)
	if parent := filepath.Dir(dir); parent != dir {
		data.Put("parent", parent)
	} else {
		data.Put("parent", "")
	}
	data.Put("entries", arr)
	c.Ok(data)
	return nil
}

func (h *FsHandler) workspace(c *services.Ctx) error {
	data := jsonx.NewObject()
	ws := h.config.Workspace()
	data.Put("path", ws)
	data.Put("workspace", ws)
	data.Put("rootDir", h.config.RootDir())
	data.Put("mcpDir", h.config.McpDir())
	data.Put("skillsDir", h.config.SkillsDir())
	c.Ok(data)
	return nil
}

// ------------------------------------------------------------ 路径助手

func homeDir() string {
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return ""
}

func cwdDir() string {
	if d, err := os.Getwd(); err == nil {
		return d
	}
	return ""
}

// listDrives 枚举可用磁盘卷。Windows 下扫描 A-Z 盘，其余平台返回根目录与 workspace 卷。
func listDrives() []string {
	if runtime.GOOS == "windows" {
		var out []string
		for _, drive := range "ABCDEFGHIJKLMNOPQRSTUVWXYZ" {
			p := string(drive) + ":\\"
			if _, err := os.Stat(p); err == nil {
				out = append(out, p)
			}
		}
		return out
	}
	out := []string{"/"}
	if h := homeDir(); h != "" {
		out = append(out, h)
	}
	return out
}
