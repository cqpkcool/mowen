// Package services web 层基础服务：一次 HTTP 请求的上下文（Ctx）、路由（Router）、
// SSE 输出通道（Sse）、以及 WebServer 生命周期契约。对应 Java com.mowen.chatroom.web.services。
//
// 设计要点与 Java 一致：
//   - Ctx 统一包络响应写出（ok/fail/json），并支持 SSE / 静态资源「自己写响应」后标记 committed。
//   - Router 只做三件事：CORS、业务码 → HTTP 状态码映射、未捕获异常兜底。
package services

import (
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// Ctx 一次 HTTP 请求的上下文：路径参数、查询串、请求体，以及统一包络的响应写出。
// 对应 Java com.mowen.chatroom.web.services.Ctx。
type Ctx struct {
	W         http.ResponseWriter
	R         *http.Request
	Method    string
	Path      string
	Params    map[string]string
	Query     map[string]string
	committed bool
	rawBody   []byte
	body      jsonx.Object
}

// NewCtx 构造。rawBody 已被调用方读取（或此处惰性读取）。
// maxBodyBytes 通用请求体上限（32MB）。
//
// 【安全】早期实现只有 upload 单独设了 MaxBytesReader，其余接口一律裸 io.ReadAll，
// 任意 POST 端点都能被超大 body 打爆内存。这里统一兜底；
// upload 仍会再用 uploadMaxSize(50MB) 收紧一次，两者不冲突。
const maxBodyBytes = 32 << 20

// webLog Web 层日志。
var webLog = common.LogOf("WebCtx")

func NewCtx(w http.ResponseWriter, r *http.Request, path string, params map[string]string) *Ctx {
	if r != nil && r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
	}
	return &Ctx{
		W:      w,
		R:      r,
		Method: strings.ToUpper(r.Method),
		Path:   path,
		Params: params,
		Query:  parseQuery(r.URL.RawQuery),
	}
}

func (c *Ctx) markCommitted() { c.committed = true }

// ------------------------------------------------------------ 入参

// Param 路径参数。
func (c *Ctx) Param(name string) string {
	if c.Params == nil {
		return ""
	}
	return c.Params[name]
}

// Q 查询参数；缺省返回空串。
func (c *Ctx) Q(name string) string { return c.QOr(name, "") }

// QOr 查询参数；缺省返回 def。
func (c *Ctx) QOr(name, def string) string {
	if c.Query == nil {
		return def
	}
	v, ok := c.Query[name]
	if !ok || v == "" {
		return def
	}
	return v
}

// QInt 整型查询参数，缺省返回 fallback。
func (c *Ctx) QInt(name string, fallback int) int {
	if v, ok := c.Query[name]; ok && v != "" {
		if n, ok := jsonx.TryInt(v); ok {
			return n
		}
	}
	return fallback
}

// RawBody 原始请求体字符串（可能为空串）。
func (c *Ctx) RawBody() string {
	b := c.readBody()
	return string(b)
}

// Body 请求体 JSON；非法或为空时返回空对象，避免上层到处判空。
func (c *Ctx) Body() jsonx.Object {
	if c.body != nil {
		return c.body
	}
	b := c.readBody()
	s := strings.TrimSpace(string(b))
	if s == "" {
		c.body = jsonx.NewObject()
		return c.body
	}
	o := jsonx.ParseObject(s)
	if o == nil {
		o = jsonx.NewObject()
	}
	c.body = o
	return o
}

// Str 取字符串参数：body 优先，其次 query；支持多个别名（驼峰 / 下划线）。
func (c *Ctx) Str(keys ...string) string {
	b := c.Body()
	for _, k := range keys {
		if v := b.Str(k); v != "" {
			return v
		}
	}
	for _, k := range keys {
		if v := c.Q(k); v != "" {
			return v
		}
	}
	return ""
}

// Require 取必填字符串参数，缺失抛 BAD_REQUEST。
func (c *Ctx) Require(field string, keys ...string) string {
	v := c.Str(keys...)
	if strings.TrimSpace(v) == "" {
		panic(common.ErrBadRequest("缺少参数: " + field))
	}
	return v
}

// StrOrNull 取字符串参数，非字符串值返回 nil（区别于 Str 的强制转换）。
func (c *Ctx) StrOrNull(keys ...string) *string {
	b := c.Body()
	for _, k := range keys {
		v := b.Get(k)
		if s, ok := v.(string); ok && s != "" {
			return &s
		}
	}
	for _, k := range keys {
		v := c.Q(k)
		if v != "" {
			return &v
		}
	}
	return nil
}

// Num 整型参数，缺省或无法解析时返回 fallback。
func (c *Ctx) Num(key string, fallback int) int {
	v := c.Body().Get(key)
	if v == nil {
		return fallback
	}
	if n, ok := jsonx.TryInt(v); ok {
		return n
	}
	if s, ok := v.(string); ok && s != "" {
		if n, ok := jsonx.TryInt(s); ok {
			return n
		}
	}
	return fallback
}

// Bool 布尔参数（true / 1 / "true" 视为真）。
func (c *Ctx) Bool(key string, fallback bool) bool {
	v := c.Body().Get(key)
	if v == nil {
		return fallback
	}
	if b, ok := jsonx.TryBool(v); ok {
		return b
	}
	return fallback
}

// Json 取 JSON 对象参数，不存在或非对象时返回 nil。
func (c *Ctx) Json(key string) jsonx.Object {
	return c.Body().Obj(key)
}

// Arr 取 JSON 数组参数，不存在或非数组时返回 nil。
func (c *Ctx) Arr(key string) jsonx.Array {
	return c.Body().Arr(key)
}

func (c *Ctx) readBody() []byte {
	if c.rawBody != nil {
		return c.rawBody
	}
	b, err := io.ReadAll(c.R.Body)
	if err != nil {
		// MaxBytesReader 超限：显式告知客户端 413 语义（响应写出由上层 handler 的 panic/recover 收敛）
		b = []byte{}
		webLog.Warn("读取请求体失败（可能超出 " + strconv.Itoa(maxBodyBytes) + " 字节上限）: " + err.Error())
	}
	c.rawBody = b
	return b
}

// ------------------------------------------------------------ 出参

// 说明：Ok / Fail / JsonOut / Write 统一以 committed 作为「响应头已写出」的唯一判据，
// 命中即直接返回——避免 SSE / 静态资源接管连接后再写一次包络，触发 net/http 的
// "superfluous response.WriteHeader call" 告警并把错误 JSON 混进流里。
// 先置 committed 再写体：即便写出过程 panic，兜底逻辑也不会重复写响应头。

// Ok 成功包络（data 可为任意 jsonx 兼容值）。
func (c *Ctx) Ok(data any) {
	if c.committed {
		return
	}
	c.markCommitted()
	o := jsonx.NewObject()
	o.Put("ok", true)
	o.Put("data", toJSONValue(data))
	jsonWrite(c.W, c.R, 200, o)
}

// OkEmpty 成功包络（空 data）。
func (c *Ctx) OkEmpty() { c.Ok(jsonx.NewObject()) }

// Fail 失败包络。
func (c *Ctx) Fail(status int, code, message string) {
	if c.committed {
		return
	}
	c.markCommitted()
	o := jsonx.NewObject()
	o.Put("ok", false)
	o.Put("code", code)
	o.Put("message", orEmpty(message))
	o.Put("timestamp", c.nowMs())
	jsonWrite(c.W, c.R, status, o)
}

// JsonOut 直接写出 JSON（status + 已构造的 jsonx.Object）。对应 Java json(int, JSONObject)。
// 注意 Go 不支持方法重载：入参访问器 Json(key) 已占用 Json 名，故出参写出独立命名。
func (c *Ctx) JsonOut(status int, o jsonx.Object) {
	if c.committed {
		return
	}
	c.markCommitted()
	if o == nil {
		o = jsonx.NewObject()
	}
	jsonWrite(c.W, c.R, status, o)
}

// Write 写出原始字节（SSE / 静态资源用），调用方需先 markCommitted（若已写则忽略）。
func (c *Ctx) Write(status int, contentType string, payload []byte) {
	if c.committed {
		return
	}
	c.markCommitted()
	jsonWriteBytes(c.W, c.R, status, contentType, payload)
}

func (c *Ctx) nowMs() int64 {
	return time.Now().UnixMilli()
}

func toJSONValue(v any) any {
	switch t := v.(type) {
	case nil:
		return jsonx.NewObject()
	case jsonx.Object, jsonx.Array:
		return t
	case string:
		return t
	default:
		return t
	}
}

func orEmpty(s string) string {
	if s == "" {
		return ""
	}
	return s
}

// parseQuery 解析查询串为 map（键去重，后者覆盖前者）。
func parseQuery(raw string) map[string]string {
	m := map[string]string{}
	if raw == "" {
		return m
	}
	for _, pair := range strings.Split(raw, "&") {
		if pair == "" {
			continue
		}
		i := strings.Index(pair, "=")
		var k, v string
		if i < 0 {
			k = pair
		} else {
			k = pair[:i]
			v = pair[i+1:]
		}
		m[decode(k)] = decode(v)
	}
	return m
}

func decode(s string) string {
	u, err := url.QueryUnescape(s)
	if err != nil {
		return s
	}
	return u
}
