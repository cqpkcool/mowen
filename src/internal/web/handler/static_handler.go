package handler

import (
	"embed"
	"hash/fnv"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/web/services"
)

// StaticHandler 静态资源：优先读嵌入的 static 目录（发布形态），支持 SPA 前端路由回退。
// 对应 Java com.mowen.chatroom.web.handler.StaticHandler。
type StaticHandler struct {
	fs embed.FS
	// bootAt 服务启动时间；以启动时间为版本号做 ETag，文件变更（go build）才会变 → 浏览器可缓存，
	// 升级后启动时间更新 → 旧缓存自动失效（避免用户一直加载过期 bundle 的痛）。
	bootAt int64
}

func NewStaticHandler(f embed.FS) *StaticHandler {
	return &StaticHandler{fs: f, bootAt: time.Now().Unix()}
}

// Handle 兜底路由：未命中任何 API 时由 Router.Fallback 调用。
func (h *StaticHandler) Handle(c *services.Ctx) error {
	path := c.Path
	if strings.HasPrefix(path, "/api/") {
		// 交给路由的 404 包络
		return nil
	}
	rel := path
	if rel == "/" || rel == "" {
		rel = "index.html"
	} else {
		rel = strings.TrimPrefix(rel, "/")
		if strings.HasSuffix(rel, "/") {
			rel += "index.html"
		}
	}
	if strings.Contains(rel, "..") {
		c.Write(404, "text/plain; charset=utf-8", []byte("Not Found: "+path))
		return nil
	}
	data, err := h.fs.ReadFile("static/" + rel)
	if err != nil {
		// SPA 前端路由回退：无扩展名视为前端路由，回退 index.html
		if !strings.Contains(rel, ".") {
			if idx, e2 := h.fs.ReadFile("static/index.html"); e2 == nil {
				data = idx
				rel = "index.html"
			}
		}
	}
	if data == nil {
		c.Write(404, "text/plain; charset=utf-8", []byte("Not Found: "+path))
		return nil
	}
	c.W.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	c.W.Header().Set("Pragma", "no-cache")
	c.W.Header().Set("Expires", "0")
	// ETag 用文件大小 + 启动时间哈希：go build 后启动时间更新→所有静态资源 ETag 变化→浏览器自动重新拉
	c.W.Header().Set("ETag", etagOf(rel, len(data), h.bootAt))
	c.Write(200, mimeOf(rel), data)
	return nil
}

// etagOf 简单哈希：强 enough 充当缓存校验 key。比对失败就回 200 全量更新。
func etagOf(name string, size int, bootAt int64) string {
	h := fnv.New32a()
	h.Write([]byte(name))
	h.Write([]byte{byte(size), byte(size >> 8), byte(size >> 16), byte(size >> 24)})
	h.Write([]byte{byte(bootAt), byte(bootAt >> 8), byte(bootAt >> 16), byte(bootAt >> 24),
		byte(bootAt >> 24 >> 8), byte(bootAt >> 24 >> 16), byte(bootAt >> 24 >> 24), 0})
	return `"` + hex32(h.Sum32()) + `"`
}

func hex32(v uint32) string {
	const hex = "0123456789abcdef"
	out := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		out[i] = hex[v & 0xf]
		v >>= 4
	}
	return string(out)
}

// mimeOf 按文件名推断 MIME。
func mimeOf(name string) string {
	n := strings.ToLower(name)
	switch {
	case strings.HasSuffix(n, ".html"), strings.HasSuffix(n, ".htm"):
		return "text/html; charset=utf-8"
	case strings.HasSuffix(n, ".js"), strings.HasSuffix(n, ".mjs"):
		return "application/javascript; charset=utf-8"
	case strings.HasSuffix(n, ".css"):
		return "text/css; charset=utf-8"
	case strings.HasSuffix(n, ".json"):
		return "application/json; charset=utf-8"
	case strings.HasSuffix(n, ".svg"):
		return "image/svg+xml"
	case strings.HasSuffix(n, ".png"):
		return "image/png"
	case strings.HasSuffix(n, ".jpg"), strings.HasSuffix(n, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(n, ".gif"):
		return "image/gif"
	case strings.HasSuffix(n, ".webp"):
		return "image/webp"
	case strings.HasSuffix(n, ".ico"):
		return "image/x-icon"
	case strings.HasSuffix(n, ".woff2"):
		return "font/woff2"
	default:
		return "application/octet-stream"
	}
}
