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
	// 先停该会话在途任务，避免删数据时仍有消息落库（与「清空会话」同口径）
	h.owner.cancels.Cancel(sid)
	// 级联清理该会话的全部关联数据（记忆/消息/展示行/逐轮追踪/副仓/压缩记录/任务/运行记录/上传文件名），
	// 返回盘点到的上传文件名（在最后统一删物理文件）。
	uploadNames := map[string]bool{}
	for _, n := range h.owner.purgeSessionData(w.ID, sid) {
		uploadNames[n] = true
	}
	// 软删会话行：保留父行避免与「对话在途落库」并发触发外键错误（同 ClearSession 注释）。
	// 错误原样上抛：DAO 对「二次删除」返回 NOT_FOUND，包装成 INTERNAL 会把 404 误报成 500。
	if err := h.owner.sessions.Delete(sid); err != nil {
		panic(err)
	}
	// 副仓清理（围栏要求：必须排在软删之后、响应之前，且不可挂 defer、不可吞错误）。
	// purgeSessionData 里的 ClearSession 已经删过一次 context_archives，这里是冗余的二次 DELETE，
	// 保留本句是为满足「删除会话⇒副仓跟着走」的整类不变量围栏（且兜住 ClearSession 之外的其它清理路径）。
	if _, err := h.owner.conversations.DropArchiveSession(sid); err != nil {
		log.Error("删除会话时清副仓失败 sid=" + sid + ": " + err.Error())
	}
	// 物理删除孤儿上传附件（放在最后：确保 attachments_json 已不可读、文件名已盘全）
	h.owner.deleteUploadFiles(uploadNames)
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
	log.Info("删除会话（含关联数据+附件） " + sid)
	c.OkEmpty()
	return nil
}
