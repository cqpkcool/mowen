package handler

import (
	"github.com/mowen/mowen-go/src/internal/debug/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// DebugHandler 调试探针路由 /api/debug/*。
// 探针分发本身不抛异常（未知探针返回失败 JSON），统一以 200 + 包络返回。
// 对应 Java com.mowen.chatroom.web.handler.DebugHandler。
type DebugHandler struct {
	debug spi.DebugExtension
}

func NewDebugHandler(debug spi.DebugExtension) *DebugHandler {
	return &DebugHandler{debug: debug}
}

func (h *DebugHandler) Register(r *services.Router) {
	r.Get("/api/debug/probes", h.probes)
	r.Get("/api/debug/status", h.status)
	r.Post("/api/debug/reload", h.reload)
	r.Get("/api/debug/:name", h.dispatch)
	r.Post("/api/debug/:name", h.dispatch)
}

func (h *DebugHandler) probes(c *services.Ctx) error {
	o := jsonx.NewObject()
	o.Put("enabled", h.debug.Enabled())
	o.Put("count", h.debug.Count())
	arr := jsonx.NewArray()
	for _, p := range h.debug.All() {
		arr.Add(p.Meta().ToJSON())
	}
	o.Put("probes", arr)
	c.Ok(o)
	return nil
}

func (h *DebugHandler) status(c *services.Ctx) error {
	c.Ok(h.debug.Status())
	return nil
}

func (h *DebugHandler) reload(c *services.Ctx) error {
	h.debug.Reload()
	log.Info("调试探针已重建，共 " + itoa(h.debug.Count()) + " 个")
	c.Ok(h.debug.Status())
	return nil
}

// dispatch 执行探针。入参来源：请求体 JSON 优先；GET 无体时把常用过滤参数补进 args。
func (h *DebugHandler) dispatch(c *services.Ctx) error {
	name := c.Param("name")
	args := c.Body()
	if args.IsEmpty() {
		putIfPresent(args, c, "workerId")
		putIfPresent(args, c, "group")
		putIfPresent(args, c, "message")
		putIfPresent(args, c, "flag")
		putIfPresent(args, c, "value")
		putIfPresent(args, c, "sessionId")
		putIfPresent(args, c, "limit")
	}
	c.Ok(h.debug.Dispatch(name, args))
	return nil
}

func putIfPresent(args jsonx.Object, c *services.Ctx, key string) {
	v := c.Q(key)
	if v != "" {
		args.Put(key, v)
	}
}
