package services

import (
	"net/http"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// jsonWrite 写出 JSON 响应（jsonx.Object 序列化为紧凑 JSON）。
func jsonWrite(w http.ResponseWriter, req *http.Request, status int, o jsonx.Object) {
	if o == nil {
		o = jsonx.NewObject()
	}
	jsonWriteBytes(w, req, status, "application/json; charset=utf-8", []byte(o.JSON()))
}

// jsonWriteBytes 写出原始字节响应。
//
// req 用于 CORS 来源判定：仅可信本地来源才回显 ACAO，
// 外部网页发起的跨域请求拿不到该头，浏览器会拦截响应。
func jsonWriteBytes(w http.ResponseWriter, req *http.Request, status int, contentType string, payload []byte) {
	h := w.Header()
	h.Set("Content-Type", contentType)
	ApplyCors(w, req)
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}
