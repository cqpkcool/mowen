package handler

import (
	"bytes"
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mowen/mowen-go/src/internal/web/services"
)

// 静态资源的缓存与压缩契约。
//
// 为什么需要：前端 bundle 是 1MB 量级纯文本，且这套逻辑的失效方式全是静默的 ——
// no-store 写错只是每次都全量重传（没人报错）、gzip 判定写错只是白烧 CPU、
// ETag 不随编码变体变化则会让共享缓存把 gzip 副本发给不支持编码的客户端。

var bigJS = "var demo = 1;\n" + strings.Repeat("// padding to exceed the gzip threshold\n", 200)

// midCSS 刻意落在 gzipMinBytes 门槛以下，但压完确实更小 —— 只有门槛能拦住它。
var midCSS = strings.Repeat("a{color:red}", 20)

func newStaticFS() fstest.MapFS {
	return fstest.MapFS{
		"static/index.html":   {Data: []byte("<!doctype html><title>mowen</title>")},
		"static/app.js":       {Data: []byte(bigJS)},
		"static/tiny.css":     {Data: []byte("a{color:red}")},
		"static/mid.css":      {Data: []byte(midCSS)},
		"static/deep/page.js": {Data: []byte(bigJS)},
	}
}

func doStatic(t *testing.T, h *StaticHandler, path string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	c := services.NewCtx(httptest.NewRecorder(), r, path, nil)
	if err := h.Handle(c); err != nil {
		t.Fatalf("Handle(%s) 返回错误：%v", path, err)
	}
	return c.W.(*httptest.ResponseRecorder)
}

func TestStaticServesRawWithoutGzipSupport(t *testing.T) {
	h := NewStaticHandler(newStaticFS())
	rec := doStatic(t, h, "/app.js", nil)
	if rec.Code != 200 {
		t.Fatalf("状态码 = %d，期望 200", rec.Code)
	}
	if got := rec.Body.String(); got != bigJS {
		t.Fatalf("未支持 gzip 时应回原文：body %d 字节，期望 %d 字节", len(got), len(bigJS))
	}
	if ce := rec.Header().Get("Content-Encoding"); ce != "" {
		t.Fatalf("Content-Encoding = %q，期望不压缩", ce)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("Cache-Control = %q，期望 no-cache（可存副本但必须回源校验）", cc)
	}
	// ApplyCors 会在写出前最后一步写 Vary：这里必须确认它没把 Accept-Encoding 抹掉，
	// 否则共享缓存会把 gzip 副本发给不支持编码的客户端。
	if v := rec.Header().Get("Vary"); !varyHas(v, "Accept-Encoding") {
		t.Fatalf("Vary = %q，必须包含 Accept-Encoding", v)
	}
	if rec.Header().Get("ETag") == "" {
		t.Fatal("缺少 ETag，浏览器无法做条件请求")
	}
}

func TestStaticGzipsLargeAsset(t *testing.T) {
	h := NewStaticHandler(newStaticFS())
	rec := doStatic(t, h, "/app.js", map[string]string{"Accept-Encoding": "gzip"})
	if rec.Code != 200 {
		t.Fatalf("状态码 = %d", rec.Code)
	}
	if ce := rec.Header().Get("Content-Encoding"); ce != "gzip" {
		t.Fatalf("Content-Encoding = %q，期望 gzip", ce)
	}
	zr, err := gzip.NewReader(bytes.NewReader(rec.Body.Bytes()))
	if err != nil {
		t.Fatalf("响应体不是合法 gzip：%v", err)
	}
	out, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("解压失败：%v", err)
	}
	if string(out) != bigJS {
		t.Fatalf("解压后内容与原文件不一致（%d vs %d 字节）", len(out), len(bigJS))
	}
	// 体积必须真的变小，否则这份 CPU 白烧
	if rec.Body.Len() >= len(bigJS) {
		t.Fatalf("gzip 后 %d 字节 >= 原文 %d 字节", rec.Body.Len(), len(bigJS))
	}
}

func TestStaticETagDiffersPerEncodingVariant(t *testing.T) {
	h := NewStaticHandler(newStaticFS())
	plain := doStatic(t, h, "/app.js", nil).Header().Get("ETag")
	gz := doStatic(t, h, "/app.js", map[string]string{"Accept-Encoding": "gzip"}).Header().Get("ETag")
	if plain == gz {
		t.Fatalf("raw 与 gzip 变体共用 ETag %q：代理缓存会把 gzip 副本发给不支持编码的客户端", plain)
	}
}

func TestStaticRevalidatesOnIfNoneMatch(t *testing.T) {
	h := NewStaticHandler(newStaticFS())
	cases := []struct {
		name    string
		headers map[string]string
	}{
		{"raw 命中", map[string]string{"If-None-Match": doStatic(t, h, "/app.js", nil).Header().Get("ETag")}},
		{"gzip 命中", map[string]string{
			"Accept-Encoding": "gzip",
			"If-None-Match":   doStatic(t, h, "/app.js", map[string]string{"Accept-Encoding": "gzip"}).Header().Get("ETag"),
		}},
		{"星号", map[string]string{"If-None-Match": "*"}},
		{"弱校验前缀", map[string]string{"If-None-Match": "W/" + doStatic(t, h, "/app.js", nil).Header().Get("ETag")}},
		{"多值列表", map[string]string{"If-None-Match": `"deadbeef", ` + doStatic(t, h, "/app.js", nil).Header().Get("ETag")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := doStatic(t, h, "/app.js", tc.headers)
			if rec.Code != http.StatusNotModified {
				t.Fatalf("状态码 = %d，期望 304（头：%v）", rec.Code, tc.headers)
			}
			if rec.Body.Len() != 0 {
				t.Fatalf("304 响应带了 %d 字节 body", rec.Body.Len())
			}
			if rec.Header().Get("ETag") == "" {
				t.Fatal("304 必须回带 ETag")
			}
			if rec.Header().Get("Cache-Control") != "no-cache" {
				t.Fatal("304 也要带 Cache-Control，否则缓存不知道该存什么")
			}
		})
	}
}

func TestStaticMismatchedETagServesFullBody(t *testing.T) {
	h := NewStaticHandler(newStaticFS())
	gzETag := doStatic(t, h, "/app.js", map[string]string{"Accept-Encoding": "gzip"}).Header().Get("ETag")
	rec := doStatic(t, h, "/app.js", map[string]string{"If-None-Match": gzETag})
	if rec.Code != 200 {
		t.Fatalf("拿 gzip 的 ETag 去校验 raw 变体时必须全量回 200，实际 %d", rec.Code)
	}
	if rec.Body.String() != bigJS {
		t.Fatal("raw 变体内容不符")
	}
}

func TestStaticSkipsGzipForSmallAsset(t *testing.T) {
	h := NewStaticHandler(newStaticFS())
	rec := doStatic(t, h, "/mid.css", map[string]string{"Accept-Encoding": "gzip, deflate"})
	if ce := rec.Header().Get("Content-Encoding"); ce != "" {
		t.Fatalf("未达体积门槛的文件不该压缩，实际 Content-Encoding=%q", ce)
	}
	a, err := h.asset("mid.css")
	if err != nil {
		t.Fatal(err)
	}
	// 这条断言才真正锁住 gzipMinBytes：mid.css 压完确实更小，唯一不压的理由就是体积门槛
	if len(a.gz) != 0 {
		t.Fatalf("%d 字节文件低于门槛 %d，不应预压缩（白占常驻内存）", len(midCSS), gzipMinBytes)
	}
	// 夹具自检：mid.css 必须「压完更小」，否则它被门槛拦下是假象，本测试锁不住 gzipMinBytes。
	if z := gzipBytes([]byte(midCSS)); len(z) >= len(midCSS) {
		t.Fatalf("夹具失效：mid.css 压完 %d 字节 >= 原文 %d 字节，门槛变异无法检出", len(z), len(midCSS))
	}
	if a.etagGz != "" {
		t.Fatal("无 gzip 变体时不应有 gzip ETag")
	}
}

func TestStaticAssetCacheIsSharedAcrossVariants(t *testing.T) {
	h := NewStaticHandler(newStaticFS())
	if _, err := h.asset("app.js"); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	n := len(h.assets)
	h.mu.Unlock()
	if n != 1 {
		t.Fatalf("资源缓存条数 = %d，期望 1（预压缩必须只做一次）", n)
	}
	// 重复请求不得再读 embed，也不得产生新条目
	for i := 0; i < 3; i++ {
		doStatic(t, h, "/app.js", map[string]string{"Accept-Encoding": "gzip"})
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.assets) != 1 {
		t.Fatalf("重复请求后缓存条数 = %d", len(h.assets))
	}
}

func TestStaticSPAFallbackRevalidatesIndex(t *testing.T) {
	h := NewStaticHandler(newStaticFS())
	idxETag := doStatic(t, h, "/", nil).Header().Get("ETag")
	rec := doStatic(t, h, "/chat/session/abc", map[string]string{"If-None-Match": idxETag})
	if rec.Code != http.StatusNotModified {
		t.Fatalf("前端路由回退后应能与 index.html 共用校验，实际 %d", rec.Code)
	}
}

func TestStatic404ForUnknownAssetWithExtension(t *testing.T) {
	h := NewStaticHandler(newStaticFS())
	rec := doStatic(t, h, "/nope.js", nil)
	if rec.Code != 404 {
		t.Fatalf("状态码 = %d，期望 404", rec.Code)
	}
}

func TestStaticIgnoresAPIPrefix(t *testing.T) {
	h := NewStaticHandler(newStaticFS())
	rec := doStatic(t, h, "/api/not/here", nil)
	if rec.Code != 200 || rec.Body.Len() != 0 {
		t.Fatalf("API 前缀应交给路由的 404 包络，实际 code=%d body=%q", rec.Code, rec.Body.String())
	}
}

func TestStaticRejectsPathTraversal(t *testing.T) {
	h := NewStaticHandler(newStaticFS())
	rec := doStatic(t, h, "/../go.mod", nil)
	if rec.Code != 404 {
		t.Fatalf("状态码 = %d，期望 404", rec.Code)
	}
}

func TestAcceptsGzipParsing(t *testing.T) {
	cases := map[string]bool{
		"gzip":               true,
		"GZIP":               true,
		"br, gzip;q=0.8":     true,
		"identity, gzip":     true,
		"deflate, br":        false,
		"":                   false,
		"*":                  false,
		"gzipz":              false,
		"br;q=1.0, gzip;q=0": false, // q=0 是显式拒绝
		"gzip;q=0.5":         true,
	}
	for header, want := range cases {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		if header != "" {
			r.Header.Set("Accept-Encoding", header)
		}
		if got := acceptsGzip(r); got != want {
			t.Errorf("Accept-Encoding=%q → %v，期望 %v", header, got, want)
		}
	}
	if acceptsGzip(nil) {
		t.Error("nil 请求必须判为不支持 gzip")
	}
}

// varyHas 判定 Vary 头（逗号列表）是否含某维度。
func varyHas(v, token string) bool {
	for _, p := range strings.Split(v, ",") {
		if strings.EqualFold(strings.TrimSpace(p), token) {
			return true
		}
	}
	return false
}
