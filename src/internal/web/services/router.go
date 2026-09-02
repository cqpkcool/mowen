package services

import (
	"log"
	"net/http"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// Router 极简路由：注册 METHOD + /a/:id/b 形式的模式，命中后交给 Route。
// 对应 Java com.mowen.chatroom.web.services.Router。
//
// 统一在这里做三件事，避免每个 handler 各写一遍：CORS、业务码 → HTTP 状态码映射、
// 未捕获异常兜底。错误码映射只此一处。
type Router struct {
	routes   []routeEntry
	fallback Route
}

// Route 路由处理器。允许 panic(common.BizError) 或返回 error，由路由统一转成错误包络。
type Route func(c *Ctx) error

type routeEntry struct {
	method  string
	segs    []string
	handler Route
}

// NewRouter 构造。
func NewRouter() *Router { return &Router{} }

// On 注册一条路由；pattern 中 :name 为路径参数。
func (r *Router) On(method, pattern string, route Route) *Router {
	r.routes = append(r.routes, routeEntry{
		method:  strings.ToUpper(method),
		segs:    splitPath(pattern),
		handler: route,
	})
	return r
}

// Get/Post/Put/Delete 便捷方法。
func (r *Router) Get(pattern string, route Route) *Router  { return r.On("GET", pattern, route) }
func (r *Router) Post(pattern string, route Route) *Router { return r.On("POST", pattern, route) }
func (r *Router) Put(pattern string, route Route) *Router  { return r.On("PUT", pattern, route) }
func (r *Router) Delete(pattern string, route Route) *Router {
	return r.On("DELETE", pattern, route)
}

// OnAll 同一处理器注册到多个前缀。
func (r *Router) OnAll(method string, route Route, patterns ...string) *Router {
	for _, p := range patterns {
		r.On(method, p, route)
	}
	return r
}

// RouteInfo 一条已注册路由的可读描述，供自省/审计使用。
type RouteInfo struct {
	Method   string
	Pattern  string
	SegCount int
}

// Routes 返回当前已注册的全部路由（按注册顺序）。
//
// 用途：前后端路由交叉审计。本项目前端是 go:embed 进二进制的单文件 SPA，
// 前端调了而后端没注册的接口不会有任何编译期或启动期报错，只会在点击时静默 404。
// 有这个只读导出后，就能把「运行期真实路由表」和「前端静态扫描出的调用」做程序化比对，
// 而不是靠人肉 grep（曾因此漏掉 /reviewers/:rid/toggle 从未注册）。
func (r *Router) Routes() []RouteInfo {
	out := make([]RouteInfo, 0, len(r.routes))
	for _, e := range r.routes {
		out = append(out, RouteInfo{
			Method:   e.method,
			Pattern:  "/" + strings.Join(e.segs, "/"),
			SegCount: len(e.segs),
		})
	}
	return out
}

// Fallback 未命中任何 API 路由时的兜底（静态资源）。
func (r *Router) Fallback(route Route) *Router {
	r.fallback = route
	return r
}

// ServeHTTP 实现 http.Handler：统一路由分发 + 异常兜底。
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	method := strings.ToUpper(req.Method)
	path := req.URL.Path

	// CORS 预检：仅可信本地来源回显 ACAO（不再无条件 `*`）。
	// 预检本身不触发副作用，因此统一放行 204，由 ACAO 头决定浏览器是否允许后续真实请求。
	if method == "OPTIONS" {
		ApplyCors(w, req)
		w.WriteHeader(204)
		return
	}

	segs := splitPath(path)
	for i := range r.routes {
		e := &r.routes[i]
		if e.method != method {
			continue
		}
		params := match(e.segs, segs)
		if params == nil {
			continue
		}
		c := NewCtx(w, req, path, params)
		// 命中路由：handler 未自行写响应时补一个空 ok 包络（对齐 Java 的 if (!c.committed()) c.ok()）
		r.dispatch(c, func() error { return e.handler(c) }, true)
		return
	}

	c := NewCtx(w, req, path, map[string]string{})
	if r.fallback != nil {
		// 兜底路由：不能自动 ok，否则未命中的 /api/** 会被当成成功空响应（Java 在此处判 404）
		r.dispatch(c, func() error { return r.fallback(c) }, false)
		if !c.committed {
			c.Fail(404, common.CodeNotFound, "接口不存在: "+method+" "+path)
		}
		return
	}
	c.Fail(404, common.CodeNotFound, "接口不存在: "+method+" "+path)
}

// dispatch 执行 fn 并统一兜底异常。autoOk 为 true 时，fn 未写响应则补空 ok 包络。
func (r *Router) dispatch(c *Ctx, fn func() error, autoOk bool) {
	defer func() {
		if rec := recover(); rec != nil {
			if c.committed {
				// B4：SSE / 静态已接管连接，panic 信息不可达前端；至少落日志便于排查（避免静默吞掉）
				log.Printf("[router] recovered panic after response committed (SSE/static took over): %v", rec)
				return
			}
			if be, ok := rec.(*common.BizError); ok {
				c.Fail(common.HTTPStatus(be.Code), be.Code, be.Msg)
				return
			}
			if err, ok := rec.(error); ok {
				status := common.ErrHTTPStatus(err)
				c.Fail(status, common.ErrCode(err), err.Error())
				return
			}
			c.Fail(500, common.CodeInternal, common.Brief(toErr(rec)))
		}
	}()
	if err := fn(); err != nil {
		if c.committed {
			return
		}
		status := common.ErrHTTPStatus(err)
		c.Fail(status, common.ErrCode(err), err.Error())
		return
	}
	if autoOk && !c.committed {
		c.Ok(jsonx.NewObject())
	}
}

// toErr 把任意 recover 值规范为 error。
func toErr(rec any) error {
	if err, ok := rec.(error); ok {
		return err
	}
	return common.ErrInternal("panic", nil)
}

// match 模式与实际路径匹配，返回路径参数；不匹配返回 nil。
func match(pattern, actual []string) map[string]string {
	if len(pattern) != len(actual) {
		return nil
	}
	params := map[string]string{}
	for i := range pattern {
		p := pattern[i]
		if strings.HasPrefix(p, ":") {
			params[p[1:]] = actual[i]
		} else if p != actual[i] {
			return nil
		}
	}
	return params
}

func splitPath(path string) []string {
	p := strings.TrimSpace(path)
	for strings.HasPrefix(p, "/") {
		p = p[1:]
	}
	for strings.HasSuffix(p, "/") {
		p = p[:len(p)-1]
	}
	if p == "" {
		return []string{}
	}
	return strings.Split(p, "/")
}
