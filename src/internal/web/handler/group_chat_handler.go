// GroupChatHandler 群聊 HTTP 出口（2026-11-18）。
//
// 只做薄薄一层：群的 CRUD + 发消息 + 读账本 + 停群 + 状态查询。
// 真正的编排全在 groupchat.Engine；worker 独立性、轮次、账本都在那一层。
//
// 装配：GroupChatEngine 由 factory 建好并注入 WorkerHandler（SetGroupChatEngine），
// 本 handler 从 WorkerHandler 取依赖——与 WorkflowExperienceHandler / FunctionGraphHandler
// 同一条理由：Register 是唯一装配点，nil 装配下各出口自己降级不阻断启动。

package handler

import (
	"strconv"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/groupchat"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// GroupChatHandler 群聊出口。
type GroupChatHandler struct {
	engine *groupchat.Engine
}

// NewGroupChatHandler 从主 handler 取已装配的群聊引擎。
func NewGroupChatHandler(h *WorkerHandler) *GroupChatHandler {
	return &GroupChatHandler{engine: h.groupEngine}
}

func (h *GroupChatHandler) register(r *services.Router) {
	r.Get("/api/ai/groups", h.list)
	r.Post("/api/ai/groups", h.create)
	r.Get("/api/ai/groups/:id", h.get)
	r.Put("/api/ai/groups/:id", h.update)
	r.Delete("/api/ai/groups/:id", h.remove)
	r.Post("/api/ai/groups/:id/post", h.post)
	r.Get("/api/ai/groups/:id/lines", h.lines)
	r.Post("/api/ai/groups/:id/stop", h.stop)
	r.Get("/api/ai/groups/:id/status", h.status)
}

// notReady 引擎未装配/存储不可用时统一 503，病因原样上屏。
func (h *GroupChatHandler) notReady(c *services.Ctx) bool {
	if h.engine == nil {
		c.Fail(503, common.CodeInternal, "群聊模块未装配")
		return true
	}
	return false
}

// list GET /api/ai/groups 列出全部群。
func (h *GroupChatHandler) list(c *services.Ctx) error {
	if h.notReady(c) {
		return nil
	}
	groups, err := h.engine.Store.ListGroups()
	if err != nil {
		c.Fail(500, common.CodeInternal, "读群列表失败: "+err.Error())
		return nil
	}
	arr := jsonx.NewArray()
	for _, g := range groups {
		arr.Add(g.ToJSON(h.memberNames(g)))
	}
	c.Ok(jsonx.NewObject().Put("groups", arr))
	return nil
}

// create POST /api/ai/groups {name, mode, adminId, notice, memberIds[]}
func (h *GroupChatHandler) create(c *services.Ctx) error {
	if h.notReady(c) {
		return nil
	}
	name := c.Str("name")
	if name == "" {
		name = "新群聊"
	}
	ids := jsonx.ToStrList(c.Arr("memberIds"))
	clean := []string{}
	seen := map[string]bool{}
	for _, id := range ids {
		if id == "" || seen[id] || !h.engine.Resolver.WorkerExists(id) {
			continue
		}
		seen[id] = true
		clean = append(clean, id)
	}
	if len(clean) < 2 {
		c.Fail(400, common.CodeBadRequest, "群聊至少需要 2 个有效成员")
		return nil
	}
	if len(clean) > groupchat.MaxMembers {
		c.Fail(400, common.CodeBadRequest, "群聊成员最多 "+strconv.Itoa(groupchat.MaxMembers)+" 个")
		return nil
	}
	adminID := c.Str("adminId")
	if adminID != "" && !containsStr(clean, adminID) {
		adminID = clean[0] // 管理员不在群里时退回第一个成员
	}
	mode := c.Str("mode")
	if mode != groupchat.ModeEveryone {
		mode = groupchat.ModeAdmin
	}
	g := groupchat.NewGroup(common.IDOf("gc"), name, mode, adminID, c.Str("notice"), clean, time.Now().UnixMilli())
	if err := h.engine.Store.CreateGroup(g); err != nil {
		c.Fail(500, common.CodeInternal, "建群失败: "+err.Error())
		return nil
	}
	// 建群问候：管理员作为 opener，开一轮 kickoff（DS-Bot 的 groupKickoff）。
	_, _ = h.engine.SaySystem(g, "群已创建，成员 "+strconv.Itoa(len(clean))+" 人。")
	c.Ok(g.ToJSON(h.memberNames(g)))
	return nil
}

// get GET /api/ai/groups/:id 群详情（不含账本全文，账本走 /lines）。
func (h *GroupChatHandler) get(c *services.Ctx) error {
	if h.notReady(c) {
		return nil
	}
	g, err := h.engine.Store.GetGroup(c.Param("id"))
	if err != nil || g == nil {
		c.Fail(404, common.CodeNotFound, "群不存在")
		return nil
	}
	c.Ok(g.ToJSON(h.memberNames(g)))
	return nil
}

// update PUT /api/ai/groups/:id 改群设置（名字/模式/管理员/公告/成员）。
func (h *GroupChatHandler) update(c *services.Ctx) error {
	if h.notReady(c) {
		return nil
	}
	g, err := h.engine.Store.GetGroup(c.Param("id"))
	if err != nil || g == nil {
		c.Fail(404, common.CodeNotFound, "群不存在")
		return nil
	}
	b := c.Body()
	if b.Has("name") {
		g.Name = c.Str("name")
	}
	if b.Has("notice") {
		g.Notice = c.Str("notice")
	}
	if b.Has("mode") {
		g.Mode = c.Str("mode")
		if g.Mode != groupchat.ModeEveryone {
			g.Mode = groupchat.ModeAdmin
		}
	}
	if b.Has("memberIds") {
		ids := jsonx.ToStrList(c.Arr("memberIds"))
		clean := []string{}
		seen := map[string]bool{}
		for _, id := range ids {
			if id == "" || seen[id] || !h.engine.Resolver.WorkerExists(id) {
				continue
			}
			seen[id] = true
			clean = append(clean, id)
		}
		if len(clean) >= 2 && len(clean) <= groupchat.MaxMembers {
			g.Members = clean
		}
	}
	if b.Has("adminId") {
		g.AdminID = c.Str("adminId")
		if g.AdminID != "" && !containsStr(g.Members, g.AdminID) {
			g.AdminID = ""
		}
	}
	g.UpdatedAt = time.Now().UnixMilli()
	if err := h.engine.Store.UpdateGroup(g); err != nil {
		c.Fail(500, common.CodeInternal, "保存群设置失败: "+err.Error())
		return nil
	}
	c.Ok(g.ToJSON(h.memberNames(g)))
	return nil
}

// remove DELETE /api/ai/groups/:id 删群及账本。
func (h *GroupChatHandler) remove(c *services.Ctx) error {
	if h.notReady(c) {
		return nil
	}
	h.engine.StopRound(c.Param("id"))
	if err := h.engine.Store.DeleteGroup(c.Param("id")); err != nil {
		c.Fail(500, common.CodeInternal, "删群失败: "+err.Error())
		return nil
	}
	c.OkEmpty()
	return nil
}

// post POST /api/ai/groups/:id/post {text} 用户发言 → 开/并一轮。
func (h *GroupChatHandler) post(c *services.Ctx) error {
	if h.notReady(c) {
		return nil
	}
	text := c.Str("text")
	if text == "" {
		c.Fail(400, common.CodeBadRequest, "消息不能为空")
		return nil
	}
	line, r, err := h.engine.Post(c.Param("id"), text)
	if err != nil {
		if be := common.AsBizError(err); be != nil && be.Code == common.CodeNotFound {
			c.Fail(404, common.CodeNotFound, "发言失败: "+err.Error())
		} else {
			c.Fail(500, common.CodeInternal, "发言失败: "+err.Error())
		}
		return nil
	}
	started := r != nil
	c.Ok(jsonx.NewObject().Put("line", line.ToJSON()).Put("started", started))
	return nil
}

// lines GET /api/ai/groups/:id/lines?since=N&limit=M 读账本增量。
func (h *GroupChatHandler) lines(c *services.Ctx) error {
	if h.notReady(c) {
		return nil
	}
	gid := c.Param("id")
	since := int64(c.QInt("since", 0))
	limit := c.QInt("limit", 0)
	lines, err := h.engine.Store.LinesSince(gid, since, limit)
	if err != nil {
		c.Fail(500, common.CodeInternal, "读账本失败: "+err.Error())
		return nil
	}
	arr := jsonx.NewArray()
	for _, l := range lines {
		arr.Add(l.ToJSON())
	}
	seq := int64(0)
	if len(lines) > 0 {
		seq = lines[len(lines)-1].Seq
	}
	c.Ok(jsonx.NewObject().Put("lines", arr).Put("lastSeq", seq))
	return nil
}

// stop POST /api/ai/groups/:id/stop 停当前轮。
func (h *GroupChatHandler) stop(c *services.Ctx) error {
	if h.notReady(c) {
		return nil
	}
	stopped := h.engine.StopRound(c.Param("id"))
	c.Ok(jsonx.NewObject().Put("stopped", stopped))
	return nil
}

// status GET /api/ai/groups/:id/status 当前轮与各成员状态。
func (h *GroupChatHandler) status(c *services.Ctx) error {
	if h.notReady(c) {
		return nil
	}
	roundID, slots := h.engine.Status(c.Param("id"))
	arr := jsonx.NewArray()
	for _, s := range slots {
		arr.Add(jsonx.NewObject().
			Put("workerId", s.WorkerID).Put("name", s.Name).
			Put("status", s.Status).Put("ordered", s.Ordered))
	}
	c.Ok(jsonx.NewObject().Put("roundId", roundID).Put("slots", arr))
	return nil
}

// memberNames 从引擎的 resolver 批量取成员名（回包里带名字，前端不用再查 worker）。
func (h *GroupChatHandler) memberNames(g *groupchat.Group) map[string]string {
	out := map[string]string{}
	for _, id := range g.Members {
		out[id] = h.engine.Resolver.WorkerName(id)
	}
	return out
}

func containsStr(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
