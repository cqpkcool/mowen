package handler

import (
	"bytes"
	"compress/gzip"
	"hash/fnv"
	"io/fs"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/web/webstatic"
)

// StaticHandler 静态资源：读嵌入的 static 目录（发布形态），支持 SPA 前端路由回退。
//
// 缓存策略：`Cache-Control: no-cache`（允许存副本，但每次必须带 ETag 回来校验）+
// If-None-Match → 304 空响应。前端 bundle 是 1MB 量级的纯文本，用 no-store 等于每次导航
// 全量重传；以启动时间做 ETag 已保证「go build 后旧缓存自动失效」，不必牺牲缓存。
//
// 压缩：embed 里的文件构建后不再变化，故首次请求时一次性预压缩并常驻，
// 之后每个请求零压缩 CPU（浏览器侧 gzip 后体积约为原文的 27%）。
type StaticHandler struct {
	fs fs.FS
	// bootAt 服务启动时间；以启动时间为版本号做 ETag，文件变更（go build）才会变 → 浏览器可缓存，
	// 升级后启动时间更新 → 旧缓存自动失效（避免用户一直加载过期 bundle 的痛）。
	bootAt int64

	mu     sync.Mutex
	assets map[string]*staticAsset
}

// gzipMinBytes 小于此体积的文件压缩收益低于开销，直接原样发。
const gzipMinBytes = 1024

type staticAsset struct {
	raw    []byte
	gz     []byte // nil = 不值得压或压缩后反而更大
	etag   string
	etagGz string
}

func NewStaticHandler(f fs.FS) *StaticHandler {
	return &StaticHandler{fs: f, bootAt: time.Now().Unix(), assets: map[string]*staticAsset{}}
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
	a, err := h.asset(rel)
	if err != nil {
		// SPA 前端路由回退：无扩展名视为前端路由，回退 index.html
		if strings.Contains(rel, ".") {
			c.Write(404, "text/plain; charset=utf-8", []byte("Not Found: "+path))
			return nil
		}
		a, err = h.asset("index.html")
		if err != nil {
			c.Write(404, "text/plain; charset=utf-8", []byte("Not Found: "+path))
			return nil
		}
		rel = "index.html"
	}

	wantGz := acceptsGzip(c.R) && a.gz != nil
	etag := a.etag
	if wantGz {
		etag = a.etagGz
	}

	hh := c.W.Header()
	hh.Set("Cache-Control", "no-cache")
	hh.Set("ETag", etag)
	hh.Set("Vary", "Accept-Encoding")
	if matchETag(c.R, etag) {
		c.Write(http.StatusNotModified, mimeOf(rel), nil)
		return nil
	}
	mime := mimeOf(rel)
	if wantGz {
		hh.Set("Content-Encoding", "gzip")
		c.Write(200, mime, a.gz)
		return nil
	}
	c.Write(200, mime, a.raw)
	return nil
}

// asset 取（并按需构建）某文件的响应体缓存。embed.FS 内容进程生命周期内不变，可安全常驻。
func (h *StaticHandler) asset(rel string) (*staticAsset, error) {
	key := "static/" + rel
	h.mu.Lock()
	if a, ok := h.assets[key]; ok {
		h.mu.Unlock()
		return a, nil
	}
	h.mu.Unlock()

	data, err := webstatic.Read(h.fs, key)
	if err != nil {
		return nil, err
	}
	a := &staticAsset{raw: data, etag: etagOf(rel, len(data), h.bootAt, "")}
	if len(data) >= gzipMinBytes {
		if gz := gzipBytes(data); len(gz) < len(data) {
			a.gz = gz
			a.etagGz = etagOf(rel, len(data), h.bootAt, "gz")
		}
	}
	h.mu.Lock()
	if old, ok := h.assets[key]; ok {
		h.mu.Unlock()
		return old, nil
	}
	h.assets[key] = a
	h.mu.Unlock()
	return a, nil
}

func gzipBytes(data []byte) []byte {
	var buf bytes.Buffer
	// BestCompression：启动后只算一次，换浏览器侧更小的首传体积。
	zw, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	_, _ = zw.Write(data)
	_ = zw.Close()
	return buf.Bytes()
}

func acceptsGzip(r *http.Request) bool {
	if r == nil {
		return false
	}
	for _, tok := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		name, q := tok, ""
		if i := strings.IndexByte(tok, ';'); i >= 0 {
			name = strings.TrimSpace(tok[:i])
			q = strings.TrimSpace(tok[i+1:])
		}
		if !strings.EqualFold(name, "gzip") {
			continue
		}
		// q=0 是显式拒绝（RFC 9110），此时必须回原文，否则等于无视客户端的协商结果
		if isQZero(q) {
			return false
		}
		return true
	}
	return false
}

func isQZero(param string) bool {
	for _, p := range strings.Split(param, ";") {
		p = strings.TrimSpace(p)
		if !strings.HasPrefix(strings.ToLower(p), "q=") {
			continue
		}
		v, err := strconv.ParseFloat(strings.TrimSpace(p[2:]), 64)
		return err == nil && v <= 0
	}
	return false
}

// matchETag If-None-Match 命中判定：支持 "*" 与逗号分隔的 ETag 列表。
func matchETag(r *http.Request, etag string) bool {
	if r == nil || etag == "" {
		return false
	}
	in := strings.TrimSpace(r.Header.Get("If-None-Match"))
	if in == "" {
		return false
	}
	if in == "*" {
		return true
	}
	for _, tok := range splitETags(in) {
		if tok == etag {
			return true
		}
		// 弱校验前缀 W/ 也要能对上：浏览器可能把强 ETag 以弱形式回传
		if strings.EqualFold(tok, "W/"+etag) || strings.EqualFold(etag, "W/"+tok) {
			return true
		}
	}
	return false
}

// splitETags 按逗号切，但不切断引号内的逗号。
func splitETags(s string) []string {
	var out []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch == '"':
			inQuote = !inQuote
			cur.WriteByte(ch)
		case ch == ',' && !inQuote:
			out = append(out, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteByte(ch)
		}
	}
	if cur.Len() > 0 {
		out = append(out, strings.TrimSpace(cur.String()))
	}
	return out
}

// etagOf 简单哈希：强 enough 充当缓存校验 key。比对失败就回 200 全量更新。
// variant 非空（如 "gz"）时并入哈希 —— 同一 URL 的不同编码必须用不同 ETag，
// 否则代理缓存可能把 gzip 副本发给不支持编码的客户端。
func etagOf(name string, size int, bootAt int64, variant string) string {
	h := fnv.New32a()
	h.Write([]byte(name))
	h.Write([]byte(variant))
	h.Write([]byte{byte(size), byte(size >> 8), byte(size >> 16), byte(size >> 24)})
	h.Write([]byte{byte(bootAt), byte(bootAt >> 8), byte(bootAt >> 16), byte(bootAt >> 24),
		byte(bootAt >> 24 >> 8), byte(bootAt >> 24 >> 16), byte(bootAt >> 24 >> 24), 0})
	return `"` + hex32(h.Sum32()) + `"`
}

func hex32(v uint32) string {
	const hex = "0123456789abcdef"
	out := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		out[i] = hex[v&0xf]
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
	case strings.HasSuffix(n, ".webmanifest"):
		// 桌面壳的安装清单（manifest.webmanifest）：Chrome 按 JSON 解析，但正确类型是专有的。
		return "application/manifest+json; charset=utf-8"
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
