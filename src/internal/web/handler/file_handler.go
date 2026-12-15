package handler

import (
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/subproc"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// FileHandler worker 文件 dock 路由：列表、读取、写入、新建、删除、在资源管理器打开。
// 路径解析复用工具层的越权校验（ToolContext），越权在 HTTP 层映射为 400。
// 对应 Java com.mowen.chatroom.web.handler.FileHandler。
type FileHandler struct {
	owner *WorkerHandler
}

func NewFileHandler(owner *WorkerHandler) *FileHandler { return &FileHandler{owner: owner} }

func (h *FileHandler) register(r *services.Router) {
	for _, p := range PREFIXES {
		r.Get(p+"/:id/files", h.filesList)
		r.Post(p+"/:id/files", h.filesCreate)
		r.Get(p+"/:id/files/read", h.filesRead)
		r.Get(p+"/:id/files/raw", h.filesRaw)
		r.Get(p+"/:id/files/pdf", h.filesPdf)
		r.Get(p+"/:id/files/doc", h.filesDoc)
		r.Get(p+"/:id/files/doc-layout", h.filesDocLayout)
		r.Get(p+"/:id/files/docx-view", h.filesDocxView)
		r.Get(p+"/:id/files/pptx-view", h.filesPptxView)
		r.Get(p+"/:id/files/xlsx-view", h.filesXlsxView)
		r.Post(p+"/:id/files/doc-format", h.filesDocFormat)
		r.Post(p+"/:id/files/write", h.filesWrite)
		r.Post(p+"/:id/files/delete", h.filesDelete)
		r.Post(p+"/:id/files/open", h.filesOpen)
	}
	h.registerWorkspace(r)
}

// fileCtxFor 构造 worker 工作目录沙箱（workingDir 空时按 worker 名分配默认目录）。
func (h *FileHandler) fileCtxFor(w *daosvc.Worker) *tsvc.ToolContext {
	return tsvc.OfConfig(h.dirFor(w), h.owner.config)
}

// filesList 列目录。
func (h *FileHandler) filesList(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	ctx := h.fileCtxFor(w)
	raw := firstNonBlank(c.Q("path"), ".")
	abs, err := ctx.Resolve(raw)
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	info, statErr := os.Stat(abs)
	if statErr != nil || !info.IsDir() {
		panic(common.ErrNotFound("目录不存在: " + ctx.Rel(abs)))
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		rethrow(err, "读取目录失败")
	}
	sort.Slice(entries, func(i, j int) bool {
		di, dj := entries[i].IsDir(), entries[j].IsDir()
		if di != dj {
			return dj // 目录在前
		}
		return strings.ToLower(entries[i].Name()) < strings.ToLower(entries[j].Name())
	})
	arr := jsonx.NewArray()
	for _, e := range entries {
		fi, _ := e.Info()
		o := jsonx.NewObject()
		o.Put("name", e.Name())
		o.Put("path", ctx.Rel(filepath.Join(abs, e.Name())))
		o.Put("isDir", e.IsDir())
		o.Put("is_dir", e.IsDir())
		if fi != nil && !e.IsDir() {
			o.Put("size", fi.Size())
			o.Put("modifiedAt", fi.ModTime().UnixMilli())
		}
		arr.Add(o)
	}
	data := jsonx.NewObject()
	data.Put("path", ctx.Rel(abs))
	data.Put("workingDir", ctx.WorkingDir())
	data.Put("entries", arr)
	c.Ok(data)
	return nil
}

func (h *FileHandler) filesRead(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	ctx := h.fileCtxFor(w)
	abs, err := ctx.Resolve(c.Require("path", "path"))
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	info, statErr := os.Stat(abs)
	if statErr != nil || info.IsDir() {
		panic(common.ErrNotFound("文件不存在: " + ctx.Rel(abs)))
	}
	// 体积护栏：早期实现无条件 os.ReadFile 整文件，一个数 GB 的日志会把进程内存吃满，
	// 再整包序列化进 JSON 响应。超限改为只回前段并明确标注截断。
	if info.Size() > maxFileReadBytes {
		f, oerr := os.Open(abs)
		if oerr != nil {
			rethrow(oerr, "读取文件失败")
		}
		defer f.Close()
		buf := make([]byte, maxFileReadBytes)
		n, _ := io.ReadFull(f, buf)
		data := jsonx.NewObject()
		data.Put("path", ctx.Rel(abs))
		data.Put("content", string(buf[:n]))
		data.Put("size", n)
		data.Put("totalSize", info.Size())
		data.Put("truncated", true)
		data.Put("note", "文件过大，仅返回前 "+itoa(maxFileReadBytes)+" 字节（共 "+itoa(int(info.Size()))+" 字节）")
		c.Ok(data)
		return nil
	}
	content, rerr := os.ReadFile(abs)
	if rerr != nil {
		rethrow(rerr, "读取文件失败")
	}
	data := jsonx.NewObject()
	data.Put("path", ctx.Rel(abs))
	data.Put("content", string(content))
	data.Put("size", len(content))
	data.Put("totalSize", info.Size())
	data.Put("truncated", false)
	c.Ok(data)
	return nil
}

// maxFileReadBytes 单文件读取上限（8MB）。
const maxFileReadBytes = 8 << 20

// maxRawFileBytes 原始内容（图片预览）单文件上限（30MB）。
const maxRawFileBytes = 30 << 20

// imageContentTypes 图片扩展名 → HTTP Content-Type 白名单（小写扩展名，不含点）。
var imageContentTypes = map[string]string{
	"png":  "image/png",
	"jpg":  "image/jpeg",
	"jpeg": "image/jpeg",
	"gif":  "image/gif",
	"webp": "image/webp",
	"bmp":  "image/bmp",
	"svg":  "image/svg+xml",
	"ico":  "image/x-icon",
	"avif": "image/avif",
}

// filesRaw 以原始字节输出图片文件（供前端 <img> 预览）。
// 只放行图片扩展名白名单 + 体积护栏，路径解析复用工具层越权校验。
func (h *FileHandler) filesRaw(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	ctx := h.fileCtxFor(w)
	abs, err := ctx.Resolve(c.Require("path", "path"))
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	info, statErr := os.Stat(abs)
	if statErr != nil || info.IsDir() {
		panic(common.ErrNotFound("文件不存在: " + ctx.Rel(abs)))
	}
	ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(abs)), ".")
	contentType, ok := imageContentTypes[ext]
	if !ok {
		panic(common.ErrBadRequest("仅支持图片预览: " + ctx.Rel(abs)))
	}
	if info.Size() > maxRawFileBytes {
		panic(common.ErrBadRequest("文件过大，不支持预览（上限 30MB）: " + ctx.Rel(abs)))
	}
	content, rerr := os.ReadFile(abs)
	if rerr != nil {
		rethrow(rerr, "读取文件失败")
	}
	c.W.Header().Set("Cache-Control", "no-store")
	c.Write(200, contentType, content)
	return nil
}

func (h *FileHandler) filesWrite(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	ctx := h.fileCtxFor(w)
	abs, err := ctx.ResolveForWrite(c.Require("path", "path"))
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	if werr := os.WriteFile(abs, []byte(c.Str("content")), 0o644); werr != nil {
		rethrow(werr, "写入文件失败")
	}
	data := jsonx.NewObject()
	data.Put("path", ctx.Rel(abs))
	info, _ := os.Stat(abs)
	if info != nil {
		data.Put("size", info.Size())
	}
	c.Ok(data)
	return nil
}

func (h *FileHandler) filesCreate(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	ctx := h.fileCtxFor(w)
	raw := c.Require("path", "path")
	isDir := c.Body().Bool("isDir") || c.Body().Bool("is_dir")
	abs, err := ctx.ResolveForWrite(raw)
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	if isDir {
		if merr := os.MkdirAll(abs, 0o755); merr != nil {
			rethrow(merr, "创建目录失败")
		}
	} else if !existsPath(abs) {
		if werr := os.WriteFile(abs, []byte(c.Str("content")), 0o644); werr != nil {
			rethrow(werr, "创建文件失败")
		}
	}
	data := jsonx.NewObject()
	data.Put("path", ctx.Rel(abs))
	data.Put("isDir", isDir)
	c.Ok(data)
	return nil
}

func (h *FileHandler) filesDelete(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	ctx := h.fileCtxFor(w)
	raw := c.Require("path", "path")
	abs, err := ctx.Resolve(raw)
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	// 安全护栏：禁止删除 worker 工作目录根（相对 "." 或解析后等于 workingDir）。
	// 否则 os.RemoveAll 会整体清空工作目录；在共享 workspace 下会误删其它 worker 的数据。
	if abs == ctx.WorkingDir() {
		panic(common.ErrBadRequest("不能删除工作目录根: " + ctx.Rel(abs)))
	}
	if !existsPath(abs) {
		panic(common.ErrNotFound("路径不存在: " + ctx.Rel(abs)))
	}
	if info, _ := os.Stat(abs); info != nil && info.IsDir() {
		if rerr := os.RemoveAll(abs); rerr != nil {
			log.ErrorErr("删除目录失败 "+ctx.Rel(abs), rerr)
			rethrow(rerr, "删除目录失败")
		}
	} else if rerr := os.Remove(abs); rerr != nil {
		log.ErrorErr("删除文件失败 "+ctx.Rel(abs), rerr)
		rethrow(rerr, "删除文件失败")
	}
	c.OkEmpty()
	return nil
}

func (h *FileHandler) filesOpen(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	rawPath := c.Str("path")
	var abs string
	switch {
	case rawPath != "":
		// 直接给了员工工作区相对路径（右侧文件面板、分支弹层、聊天文件芯片带 path 的那一支）。
		ctx := h.fileCtxFor(w)
		a, err := ctx.Resolve(rawPath)
		if err != nil {
			panic(common.ErrBadRequest(err.Error()))
		}
		abs = a
	case c.Str("url") != "":
		// 聊天文件芯片只握着服务器地址（/uploads/xxx 或 .../files/raw?path=rel），没有本地绝对路径，
		// 先还原成磁盘路径，再打开它所在的目录。
		a, err := h.resolveServerFileURL(w, c.Str("url"), c.R.Host)
		if err != nil {
			panic(common.ErrBadRequest(err.Error()))
		}
		abs = a
	default:
		// 退路：什么定位都没给，就打开员工工作目录根（与旧版 path='.' 等价）。
		ctx := h.fileCtxFor(w)
		a, err := ctx.Resolve(".")
		if err != nil {
			panic(common.ErrBadRequest(err.Error()))
		}
		abs = a
	}
	target := abs
	if info, _ := os.Stat(abs); info != nil && !info.IsDir() {
		target = filepath.Dir(abs)
	}
	if oerr := openInExplorer(target); oerr != nil {
		panic(common.ErrInternal("无法打开资源管理器: "+oerr.Error(), oerr))
	}
	c.OkEmpty()
	return nil
}

// resolveServerFileURL 把聊天文件芯片握着的服务器地址还原成本地绝对路径。
//
// 三种形态：① /uploads/<name>（用户上传的附件，落在数据根下的 uploads 目录）；
// ② /api/ai/workers/:id/files/<op>?path=<rel>（员工工作区里的文件，rel 是相对工作目录的路径）；
// ③ 其它以 / 开头的路径，兜底当成员工工作区相对路径还原。
// 带主机名且不是本机环回的一律拒绝：这条口只认「自己页面上的文件地址」，不替外链起进程。
// 解析失败、落进沙箱外、或撞上非法的上传文件名都回 error，由调用方转成 400——
// 绝不开一个指向未知位置的资源管理器。
func (h *FileHandler) resolveServerFileURL(w *daosvc.Worker, raw string, selfHost string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Path == "" {
		return "", fmt.Errorf("无法识别的文件地址: %s", raw)
	}
	// 只认「本应用内的文件地址」：相对地址（无 host）、环回地址（localhost / 127.0.0.1 / ::1，
	// 带不带端口都行）、以及本服务自己监听的 host（局域网绑定场景，前端给的就是这个绝对地址）。
	// 带其它主机名的地址一律拒绝：这条口只认自己页面上的文件地址，不替外链起进程。
	if u.Host != "" && !loopbackHost(u.Host) && u.Host != selfHost {
		return "", fmt.Errorf("只支持本应用内的文件地址，外链不会在资源管理器打开: %s", raw)
	}
	switch {
	case strings.HasPrefix(u.Path, "/uploads/"):
		name := u.Path[len("/uploads/"):]
		if name == "" || strings.ContainsAny(name, `/\:`) || strings.Contains(name, "..") {
			return "", fmt.Errorf("非法的上传文件名: %s", name)
		}
		if i := strings.IndexAny(name, "?#"); i >= 0 {
			name = name[:i]
		}
		return filepath.Join(h.owner.config.UploadsDir(), name), nil
	case u.Query().Get("path") != "":
		rel := u.Query().Get("path")
		ctx := h.fileCtxFor(w)
		a, rerr := ctx.Resolve(rel)
		if rerr != nil {
			return "", rerr
		}
		return a, nil
	default:
		rel := strings.TrimPrefix(u.Path, "/")
		if rel == "" {
			return "", fmt.Errorf("无法识别的文件地址: %s", raw)
		}
		ctx := h.fileCtxFor(w)
		a, rerr := ctx.Resolve(rel)
		if rerr != nil {
			return "", rerr
		}
		return a, nil
	}
}

// existsPath 路径是否存在。
func existsPath(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// loopbackHost 判定一个 URL host 是不是环回地址（localhost / 127.0.0.1 / ::1，带不带端口都算）。
// 空串（相对地址）不算环回、但也在此之外单独放行，所以这里只对非空 host 调用。
func loopbackHost(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]") // 去掉 IPv6 的方括号：[::1] -> ::1
	switch host {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

// openInExplorer 在系统资源管理器中打开目录（尽力而为，失败返回 error）。
func openInExplorer(dir string) error {
	var cmd string
	var args []string
	switch {
	case strings.Contains(strings.ToLower(os.Getenv("OS")), "windows"):
		cmd = "explorer.exe"
		args = []string{dir}
	case runtime.GOOS == "darwin":
		cmd = "open"
		args = []string{dir}
	default:
		cmd = "xdg-open"
		args = []string{dir}
	}
	oc := exec.Command(cmd, args...)
	subproc.NoConsole(oc)
	return oc.Start()
}
