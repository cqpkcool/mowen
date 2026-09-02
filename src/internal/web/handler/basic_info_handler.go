package handler

import (
	cfg "github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// BasicInfoHandler 全局默认配置路由 /api/ai/config（整体快照与全量保存）。
// 对应 Java com.mowen.chatroom.web.handler.BasicInfoHandler。
type BasicInfoHandler struct {
	config cfg.ConfigService
}

func NewBasicInfoHandler(config cfg.ConfigService) *BasicInfoHandler {
	return &BasicInfoHandler{config: config}
}

func (h *BasicInfoHandler) Register(r *services.Router) {
	r.Get("/api/ai/config", h.getInfo)
	r.Put("/api/ai/config", h.putInfo)
	r.Post("/api/ai/config", h.putInfo)
}

func (h *BasicInfoHandler) getInfo(c *services.Ctx) error {
	c.Ok(h.config.AllConfig())
	return nil
}

func (h *BasicInfoHandler) putInfo(c *services.Ctx) error {
	h.config.UpdateConfig(c.Body())
	c.Ok(h.config.AllConfig())
	return nil
}
