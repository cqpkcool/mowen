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
	// 落库失败必须回错误：吞掉它会给前端一个库里根本不存在的会话 id，之后每条消息静默不存
	if err := h.owner.sessions.Insert(s); err != nil {
		rethrow(err, "创建会话失败")
	}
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
	// 副仓（context_archives）必须跟着走。会话是**软删**、默认会话 id 又是确定性的
	// （common.DefaultSession = "default-"+workerID），而 WorkerSessionDao.Ensure 会把软删的行复活，
	// 所以留着副仓等于：用户删掉那个会话之后，下一次聊天的 [召回记忆] 里还能读到它里面的工具输出原文。
	// 全程没有日志、也没有任何读数会说「这里还有已删会话的内容」——形状上就是「删了但没真删」。
	//
	// 清失败只记 Error 不回 500：会话行此刻已经软删成功了，报「删除失败」是另一种说谎。
	// messages 行这一侧没跟着清是刻意的（那属于「删除到底删多深」的裁定，见
	// docs/memory-system-analysis.md 第十四节 D-9），本条只负责记忆侧。
	if _, err := h.owner.conversations.DropArchiveSession(sid); err != nil {
		log.Error("删除会话时清副仓失败 sid=" + sid + ": " + err.Error())
	}
	if sid == w.DefaultSessionID {
		if err := h.owner.workers.UpdateDefaultSession(w.ID, ""); err != nil {
			log.Warn("清空默认会话失败 " + w.ID + ": " + err.Error())
		} else {
			// 指针已经提交到库里，而 `w` 只是那份读穿缓存的副本：不失效的话，缓存会继续说
			// 「默认会话还是这张」，而下一次「保存员工设置」正是拿这份副本当整行写回的基座
			// ——刚删掉的会话会被静默写回默认指针。改库与改缓存必须同批发生。
			h.owner.InvalidateWorkerCache(w.ID)
		}
	}
	log.Info("软删会话 " + sid)
	c.OkEmpty()
	return nil
}
