package handler

import (
	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// 本文件是「上下文消息管理」那一族的 HTTP 层（用量面板 → 上下文消息弹窗）。
//
// 五个端点共用两道闸，各有一个不能省的理由：
//  1. sessionId 来自请求体/查询串，必须先校验归属（mustOwnedSession），否则传别人的
//     sessionId 就能改别人的上下文；
//  2. agent 不实现这个能力时明确报错，而不是当成「操作完成了」。
//
// 2026-10-08 用户裁定：这一族与 compact-now 不再判「本轮是否在跑」（此前那道 409 已删）。
// 原判据的理由 —— 中途增删改会让已经发出去的那份请求与「库里剩什么」分叉 —— 仍然成立，
// 只是被明确选掉了，且分叉被两件事兜住：改动从本轮的**后续**回合起生效（每回合
// LoadContext 重新查库，见 memory/impl 那一处），面板读数在同一次操作里按新上下文重量过
// （estBefore/estAfter 重算 + sent_tokens 归零），不会拿旧发送量冒充新请求。
// 分界线只在这里：context-restore（压缩前后对比里的「放回」）仍然判运行中。
//
// 读数口径：四个写端点的回包里 estBefore/estAfter/readingUpdated 与手动压缩 / 放回
// 逐字同源（都出自 refreshManualReading 那条漏斗），面板读数由前端在操作后统一重拉。

// ctxMsgBlockedText 「一条都没改到」的人话说法。未知取值原样带出，不翻译成成功也不翻译成失败
// （与 compactBlockedText / restoreBlockedText 同一条纪律）。
var ctxMsgBlockedText = map[string]string{
	"row_not_in_context": "点名的消息不在当前上下文里（可能已被移出、已删除，或属于别的会话）",
	"add_failed":         "新增没能落库（会话可能刚被删除），本次什么都没改",
	"nothing_to_trim":    "清单里没有首尾带空白的正文（整行都是空白的不在这一枚手里，走「清空空正文」）",
}

func ctxMsgBlockedTextOf(r *agentsvc.ContextMsgResult) string {
	if r == nil || r.Blocked == "" {
		return ""
	}
	if t := ctxMsgBlockedText[r.Blocked]; t != "" {
		return t
	}
	return r.Blocked
}

// ctxMsgManager 三道闸之后的共同出口：能力断言 + 一次调用。
func (h *WorkerQueryHandler) ctxMsgManager(c *services.Ctx) agentsvc.ContextMessageManager {
	mgr, ok := h.owner.agent.(agentsvc.ContextMessageManager)
	if !ok {
		rethrow(common.ErrInternal("当前 agent 实现不支持上下文消息管理", nil), "上下文消息管理不可用")
	}
	return mgr
}

// contextMessages 列出这个会话当前在上下文里的消息行（带未截断原文），供弹窗逐条管理。
// 与 context-usage 的分工同一口径：那一支按秒轮询只带计数，这一支只在弹窗打开时读一次，
// 所以敢把整段原文带回来。已移出的行不在这里——那族走 context-folded。
func (h *WorkerQueryHandler) contextMessages(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.QOr("sessionId", c.Q("session_id"))
	if isBlank(sid) {
		sid = h.owner.defaultSessionId(w)
	}
	h.owner.mustOwnedSession(c, w, sid)
	rows, err := h.owner.conversations.ListInContextRows(sid)
	if err != nil {
		rethrow(err, "列出上下文消息失败")
		return nil
	}
	arr := jsonx.NewArray()
	tokens := 0
	for _, m := range rows {
		arr.Add(m.ToJSON())
		tokens += m.Tokens
	}
	out := jsonx.NewObject()
	out.Put("sessionId", sid)
	out.Put("count", len(rows))
	out.Put("tokens", tokens)
	out.Put("items", arr)
	c.Ok(out)
	return nil
}

// contextMessageUpdate 编辑一条在上下文里的消息原文（tokens 由 agent 层按统一口径重算），
// 并同批重算面板读数。
func (h *WorkerQueryHandler) contextMessageUpdate(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.Str("sessionId", "session_id")
	if isBlank(sid) {
		sid = h.owner.defaultSessionId(w)
	}
	s := h.owner.mustOwnedSession(c, w, sid)
	id := c.Str("id")
	content := c.Str("content")
	if isBlank(id) {
		rethrow(common.ErrBadRequest("缺少消息 id"), "缺少消息 id")
	}
	res, err := h.ctxMsgManager(c).EditContextMessage(h.owner.compactRequest(w, s), id, content)
	if err != nil {
		rethrow(err, "编辑上下文消息失败")
		return nil
	}
	c.Ok(ctxMsgResultOut(sid, res))
	return nil
}

// contextMessageAdd 新增一条自定义上下文消息（不产生聊天气泡；要「发言」走聊天输入框），
// 并同批重算面板读数。
func (h *WorkerQueryHandler) contextMessageAdd(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.Str("sessionId", "session_id")
	if isBlank(sid) {
		sid = h.owner.defaultSessionId(w)
	}
	s := h.owner.mustOwnedSession(c, w, sid)
	role := c.Str("role")
	content := c.Str("content")
	if isBlank(role) || isBlank(content) {
		rethrow(common.ErrBadRequest("缺少 role 或 content"), "缺少 role 或 content")
	}
	res, err := h.ctxMsgManager(c).AddContextMessage(h.owner.compactRequest(w, s), role, content)
	if err != nil {
		rethrow(err, "新增上下文消息失败")
		return nil
	}
	c.Ok(ctxMsgResultOut(sid, res))
	return nil
}

// contextMessageRemove 把点名的那几条软移出上下文（行不删，可在压缩前后对比里逐条放回）。
func (h *WorkerQueryHandler) contextMessageRemove(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.Str("sessionId", "session_id")
	if isBlank(sid) {
		sid = h.owner.defaultSessionId(w)
	}
	s := h.owner.mustOwnedSession(c, w, sid)
	ids := ctxMsgIDs(c)
	if len(ids) == 0 {
		rethrow(common.ErrBadRequest("缺少要移出的消息 id"), "缺少要移出的消息 id")
	}
	res, err := h.ctxMsgManager(c).RemoveContextRows(h.owner.compactRequest(w, s), ids)
	if err != nil {
		rethrow(err, "移出上下文失败")
		return nil
	}
	c.Ok(ctxMsgResultOut(sid, res))
	return nil
}

// contextMessageDelete 彻底删除点名的一条或多条在上下文里的消息（真 DELETE，不可逆）。
// 界面侧已做二次确认；这里只负责把「删没删到」如实报回去并同批换读数。
//
// 单条与多选同一个端点：`id`（单条）与 `ids`（多选）都收，合起来去重后一起删。
// 多选不是新语义——同一件事做 N 次，所以 confirm=true 这道闸对两者一视同仁（少一条都不行）。
func (h *WorkerQueryHandler) contextMessageDelete(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.Str("sessionId", "session_id")
	if isBlank(sid) {
		sid = h.owner.defaultSessionId(w)
	}
	s := h.owner.mustOwnedSession(c, w, sid)
	ids := ctxMsgIDs(c)
	if id := c.Str("id"); id != "" {
		ids = append(ids, id)
	}
	ids = ctxMsgUnique(ids)
	if len(ids) == 0 {
		rethrow(common.ErrBadRequest("缺少消息 id"), "缺少消息 id")
	}
	// confirm 是前端那道二次确认在请求体里的落点：不带 confirm=true 的请求直接拒，
	// 防止误触发（或脚本误调）把不可逆的删除当普通操作执行。
	if !c.Bool("confirm", false) {
		rethrow(common.ErrBadRequest("彻底删除必须显式 confirm=true"), "缺少确认标记")
	}
	res, err := h.ctxMsgManager(c).DeleteContextRows(h.owner.compactRequest(w, s), ids)
	if err != nil {
		rethrow(err, "删除上下文消息失败")
		return nil
	}
	c.Ok(ctxMsgResultOut(sid, res))
	return nil
}

// contextMessageTrim 整表去掉这个会话在上下文里的每一行正文**首尾**空白（空格 / 制表 / 空行）。
//
// 这一支不收 ids：判据是「trim 前后不相等」一条，按内容点名。界面侧那枚按钮的可用态用同一把尺
// 现推（cmmTrimmableIDs），所以「亮着却按了个空」只可能来自两者分叉，而那会由 changed=0 时的
// blockedText 摆到副标题上——不静默。
// 与删除族的两处区别：行一条都不删（只改 content 与 tokens），且不需要 confirm 那道闸
// （去空白没有信息损失，正文中间一字不动）。
func (h *WorkerQueryHandler) contextMessageTrim(c *services.Ctx) error {
	w := h.owner.mustWorker(c)
	sid := c.Str("sessionId", "session_id")
	if isBlank(sid) {
		sid = h.owner.defaultSessionId(w)
	}
	s := h.owner.mustOwnedSession(c, w, sid)
	res, err := h.ctxMsgManager(c).TrimContextMessages(h.owner.compactRequest(w, s))
	if err != nil {
		rethrow(err, "去掉消息首尾空白失败")
		return nil
	}
	c.Ok(ctxMsgResultOut(sid, res))
	return nil
}

func ctxMsgIDs(c *services.Ctx) []string {
	arr := c.Arr("ids")
	ids := make([]string, 0, arr.Size())
	for i := 0; i < arr.Size(); i++ {
		if v := arr.Str(i); v != "" {
			ids = append(ids, v)
		}
	}
	return ids
}

// ctxMsgUnique 去掉重复 id，保持首次出现的顺序。
// 多选删除点名的是同一批行，重复点名的第二条本来就删不到（DAO 按 in_context=1 圈定，
// 第一遍删完第二遍就是 ErrNoRows），但让 DAO 白跑一趟没有意义——在边界上收干净。
func ctxMsgUnique(ids []string) []string {
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// ctxMsgResultOut 统一回包形状。changed=0 时 blockedText 必须说清为什么，
// 与 compact-now / context-restore 的回包纪律一致。
func ctxMsgResultOut(sid string, r *agentsvc.ContextMsgResult) jsonx.Object {
	out := jsonx.NewObject()
	out.Put("sessionId", sid)
	if r == nil {
		out.Put("changed", 0)
		out.Put("blockedText", "操作未返回读数")
		return out
	}
	out.Put("changed", r.Changed)
	out.Put("kept", r.Kept)
	out.Put("blocked", r.Blocked)
	out.Put("blockedText", ctxMsgBlockedTextOf(r))
	out.Put("estBefore", r.EstBefore)
	out.Put("estAfter", r.EstAfter)
	out.Put("readingUpdated", r.ReadingUpdated)
	return out
}
