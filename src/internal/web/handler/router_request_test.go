package handler

// 路由级请求夹具：直接把 JSON 打进 handler 注册的 router，回 (状态码, 解析后的响应)。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/web/services"
)

// doReq 对已注册的 router 发一次请求；body 为空时不带请求体。
func doReq(t *testing.T, router *services.Router, method, path, body string) (int, map[string]any) {
	t.Helper()
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	var resp map[string]any
	if w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("响应 JSON 解析失败 code=%d body=%s: %v", w.Code, w.Body.String(), err)
		}
	}
	return w.Code, resp
}
