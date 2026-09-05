package handler

import (
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// SessionHandler worker 会话路由：列表、新建、重命名、软删（保留父行避免与在途对话并发外键错误）。
// 对应 Java com.mowen.chatroom.web.handler.SessionHandler。
type SessionHandler struct {
	owner *WorkerHandler
}

func NewSessionHandler(owner *WorkerHandler) *SessionHandler { return &SessionHandler{owner: owner} }

func (h *SessionHandler) register(r *services.Router) {
	for _, p := range PREFIXES {
		r.Get(p+"/:id/sessions", h.listSessions)
		r.Post(p+"/:id/sessions", h.createSession)
		r.Put(p+"/:id/sessions/:sid", h.renameSession)
		r.Delete(p+"/:id/sessions/:sid", h.deleteSession)
	}
}

func (h *SessionHandler) listSessions(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	list, err := h.owner.sessions.ListByWorker(w.ID)
	if err != nil {
		rethrow(err, "列出会话失败")
	}
	arr := jsonx.NewArray()
	for _, s := range list {
		if s.Mode == "reflect_scratch" {
			continue // 反思私有草稿会话，不暴露给前端会话列表
		}
		arr.Add(s.ToJSON())
	}
	c.Ok(arr)
	return nil
}

func (h *SessionHandler) createSession(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	s := &daosvc.WorkerSession{
		ID:        common.IDSession(),
		WorkerID:  w.ID,
		Title:     firstNonBlank(c.Str("title"), "新会话"),
		Mode:      firstNonBlank(c.Str("mode"), firstNonBlank(w.Mode, h.owner.config.DefaultMode())),
		Status:    daosvc.SessionStatusActive,
		CreatedAt: nowMs(),
		UpdatedAt: nowMs(),
	}
	h.owner.sessions.Insert(s)
	c.Ok(s.ToJSON())
	return nil
}

func (h *SessionHandler) renameSession(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.Param("sid")
	// 【安全】校验会话归属：早期只调 mustSession，用 A 的 workerId 可改 B 的会话标题
	h.owner.mustOwnedSession(c, w, sid)
	h.owner.sessions.Rename(sid, c.Require("title", "title"))
	s, err := h.owner.sessions.FindByID(sid)
	if err != nil || s == nil {
		rethrow(err, "重命名后查找会话失败")
	}
	c.Ok(s.ToJSON())
	return nil
}

func (h *SessionHandler) deleteSession(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.Param("sid")
	// 【安全】校验会话归属：早期只调 mustSession，用 A 的 workerId 可删 B 的会话（含级联删任务）
	h.owner.mustOwnedSession(c, w, sid)
	// 软删：保留父行，避免与「对话在途落库」并发触发外键错误。
	// 错误原样上抛：DAO 对「二次删除」返回 NOT_FOUND，包装成 INTERNAL 会把 404 误报成 500。
	if err := h.owner.sessions.Delete(sid); err != nil {
		panic(err)
	}
	// 先强制停止该会话正在执行的任务，再删 tasks 行
	h.owner.cancels.Cancel(sid)
	h.owner.tasks.DeleteBySession(w.ID, sid)
	if sid == w.DefaultSessionID {
		if err := h.owner.workers.UpdateDefaultSession(w.ID, ""); err != nil {
			log.Warn("清空默认会话失败 " + w.ID + ": " + err.Error())
		}
	}
	log.Info("软删会话 " + sid)
	c.OkEmpty()
	return nil
}
