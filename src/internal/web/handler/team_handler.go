package handler

import (
	"strings"

	"github.com/mowen/mowen-go/src/internal/chat"
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/orchestration"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

var teamLog = common.LogOf("TeamHandler")

// TeamHandler 团队 CRUD + 成员管理路由 /api/ai/teams。
// 移植自 mowen-chatroom AiTeamHandler；Phase 1 仅含团队实体与 worker 成员关系
// （team_member.worker_id 复用既有 workers 表），团队编排（manager 派发 / 任务分解）留待 Phase 2。
//
// worker（mowen-go 的「员工」）即 mowen-chatroom 的 AIEmployee，故 team_members 直接引用 workers(id)。
type TeamHandler struct {
	teams   daosvc.ITeamDao
	members daosvc.ITeamMemberDao
	workers daosvc.IWorkersDao
	// orch 团队编排器（Phase 2）。为 nil 时 /chat 与 /runs 路由不挂载。
	orch orchestration.Orchestrator
	// runs 派发记录 DAO（Phase 2）。为 nil 时历史查询路由不挂载。
	runs daosvc.IOrchestrationDao
	// cancels 取消登记处（可为 nil）：用户在原会话点「停止」时整队中断。
	cancels *chat.CancelRegistry
}

// TEAM_PREFIXES 路由前缀。
var TEAM_PREFIXES = []string{"/api/ai/teams"}

func NewTeamHandler(teams daosvc.ITeamDao, members daosvc.ITeamMemberDao, workers daosvc.IWorkersDao,
	orch orchestration.Orchestrator, runs daosvc.IOrchestrationDao, cancels *chat.CancelRegistry) *TeamHandler {
	return &TeamHandler{teams: teams, members: members, workers: workers, orch: orch, runs: runs, cancels: cancels}
}

// Register 绑定路由。
// 注意：新增 / 改名 / 删接口须同步 web/routes.go 的 RouteTable 与 route_table_test.go。
func (h *TeamHandler) Register(r *services.Router) {
	for _, p := range TEAM_PREFIXES {
		r.Get(p, h.list)
		r.Post(p, h.create)
		r.Get(p+"/:id", h.get)
		r.Put(p+"/:id", h.update)
		r.Delete(p+"/:id", h.remove)

		r.Get(p+"/:id/members", h.listMembers)
		r.Post(p+"/:id/members", h.addMember)
		r.Delete(p+"/:id/members/:workerId", h.removeMember)

	// 段数不同（5 vs 4），与上面的 /:id 不会互相命中；仍先注册更具体的路径以免后续改动踩坑。
	if h.orch != nil {
		r.Post(p+"/:id/chat", h.teamChat)
	}
	if h.runs != nil {
		r.Get(p+"/:id/runs", h.listRuns)
		r.Get(p+"/runs/:runId", h.getRun)
	}

		r.Put(p+"/:id/manager", h.setManager)
	}
}

// list 列出全部团队（倒序）。
func (h *TeamHandler) list(c *services.Ctx) error {
	list := h.teams.FindAll()
	arr := jsonx.NewArray()
	for _, t := range list {
		arr.Add(t.Summary())
	}
	c.Ok(arr)
	return nil
}

// create 创建团队。
func (h *TeamHandler) create(c *services.Ctx) error {
	b := c.Body()
	t := &daosvc.Team{
		Name:        c.Require("name", "name"),
		Description: b.StrOr("description", b.StrOr("desc", "")),
		SystemPrompt: b.StrOr("systemPrompt", b.StrOr("system_prompt", "")),
		ManagerWorkerID: b.StrOr("managerWorkerId", b.StrOr("manager_worker_id", "")),
	}
	if t.ManagerWorkerID != "" {
		h.mustWorker(t.ManagerWorkerID)
	}
	created, err := h.teams.Create(t)
	if err != nil {
		rethrow(err, "创建团队失败")
	}
	teamLog.Info("创建团队 " + created.ID + " / " + created.Name)
	c.Ok(created.ToJSON())
	return nil
}

// get 获取单个团队。
func (h *TeamHandler) get(c *services.Ctx) error {
	t := h.mustTeam(c.Param("id"))
	c.Ok(t.ToJSON())
	return nil
}

// update 全量更新团队（name 不可为空；manager 可一并改）。
func (h *TeamHandler) update(c *services.Ctx) error {
	id := c.Param("id")
	t := h.mustTeam(id)
	b := c.Body()
	if v := b.StrOr("name", ""); v != "" {
		t.Name = v
	}
	if has(b, "description", "desc") {
		t.Description = b.StrOr("description", b.StrOr("desc", t.Description))
	}
	if has(b, "systemPrompt", "system_prompt") {
		t.SystemPrompt = b.StrOr("systemPrompt", b.StrOr("system_prompt", t.SystemPrompt))
	}
	if has(b, "managerWorkerId", "manager_worker_id") {
		m := b.StrOr("managerWorkerId", b.StrOr("manager_worker_id", t.ManagerWorkerID))
		if m != "" {
			h.mustWorker(m)
		}
		t.ManagerWorkerID = m
	}
	updated, err := h.teams.Update(t)
	if err != nil {
		rethrow(err, "更新团队失败")
	}
	teamLog.Info("更新团队 " + updated.ID)
	c.Ok(updated.ToJSON())
	return nil
}

// remove 删除团队（team_members 经 FK CASCADE 级联清理）。
func (h *TeamHandler) remove(c *services.Ctx) error {
	id := c.Param("id")
	h.mustTeam(id)
	if err := h.teams.Delete(id); err != nil {
		rethrow(err, "删除团队失败")
	}
	teamLog.Info("删除团队 " + id)
	c.OkEmpty()
	return nil
}

// listMembers 列出团队全部成员，并关联 worker 信息（名称 / 角色 / 工作目录）便于前端复用 worker 卡片布局。
func (h *TeamHandler) listMembers(c *services.Ctx) error {
	teamID := c.Param("id")
	h.mustTeam(teamID)
	ms := h.members.ListByTeam(teamID)
	arr := jsonx.NewArray()
	for _, m := range ms {
		o := m.ToJSON()
		if w, _ := h.workers.FindByID(m.WorkerID); w != nil {
			o.Put("workerName", w.Name)
			o.Put("workerRole", w.Role)
			o.Put("workerWorkingDir", w.WorkingDir)
		}
		arr.Add(o)
	}
	c.Ok(arr)
	return nil
}

// addMember 新增或更新成员（ON CONFLICT(team_id,worker_id) DO UPDATE）。
//
// 自动推举（设计文档 §7 验收标准 3）：团队尚无 manager 时，首个加入的成员自动成为 manager。
// 已有 manager 的成员变更不动 manager，避免无声夺权。
func (h *TeamHandler) addMember(c *services.Ctx) error {
	teamID := c.Param("id")
	t := h.mustTeam(teamID)
	workerID := c.Require("workerId", "workerId", "worker_id")
	h.mustWorker(workerID)
	b := c.Body()
	m := &daosvc.TeamMember{
		TeamID:     teamID,
		WorkerID:   workerID,
		RoleInTeam: b.StrOr("roleInTeam", b.StrOr("role_in_team", "")),
		Priority:   b.Int("priority"),
	}
	h.members.Save(m)
	if promoted, err := h.promoteFirstMember(t); err != nil {
		rethrow(err, "设置团队 manager 失败")
	} else if promoted {
		teamLog.Info("首个成员自动成为 manager " + teamID + " -> " + workerID)
	}
	teamLog.Info("团队成员变更 " + teamID + " / " + workerID)
	c.Ok(m.ToJSON())
	return nil
}

// removeMember 移除成员。
//
// 自动继任（设计文档 §7 验收标准 4）：被移除者正是 manager 时，自动推举剩余成员中
// priority 最高者接任（同优先级按加入时间升序，与 ListByTeam 排序一致）；
// 已无剩余成员则 manager 置空。
func (h *TeamHandler) removeMember(c *services.Ctx) error {
	teamID := c.Param("id")
	workerID := c.Param("workerId")
	h.mustTeam(teamID)
	h.members.Delete(teamID, workerID)
	if t := h.teams.FindByID(teamID); t != nil && t.ManagerWorkerID == workerID {
		t.ManagerWorkerID = h.electManager(teamID)
		if _, err := h.teams.Update(t); err != nil {
			rethrow(err, "重选团队 manager 失败")
		}
		teamLog.Info("manager 继任 " + teamID + " -> " + t.ManagerWorkerID)
	}
	teamLog.Info("移除团队成员 " + teamID + " / " + workerID)
	c.OkEmpty()
	return nil
}

// promoteFirstMember 团队无 manager 时把当前首个成员（priority 最高、最早加入）扶正。
// 返回是否发生了扶正。
func (h *TeamHandler) promoteFirstMember(t *daosvc.Team) (bool, error) {
	if t == nil || t.ManagerWorkerID != "" {
		return false, nil
	}
	next := h.electManager(t.ID)
	if next == "" {
		return false, nil
	}
	t.ManagerWorkerID = next
	if _, err := h.teams.Update(t); err != nil {
		return false, err
	}
	return true, nil
}

// electManager 在团队现有成员中选出接任者：priority 降序、同优先级 joined_at 升序；
// 无成员返回空串（表示 manager 置空）。
func (h *TeamHandler) electManager(teamID string) string {
	ms := h.members.ListByTeam(teamID)
	if len(ms) == 0 {
		return ""
	}
	return ms[0].WorkerID
}

// setManager 设置 / 取消团队 manager（managerWorkerId 可置空以取消）。
func (h *TeamHandler) setManager(c *services.Ctx) error {
	id := c.Param("id")
	t := h.mustTeam(id)
	managerID := c.Str("managerWorkerId", "manager_worker_id")
	if managerID != "" {
		h.mustWorker(managerID)
	}
	t.ManagerWorkerID = managerID
	updated, err := h.teams.Update(t)
	if err != nil {
		rethrow(err, "设置团队 manager 失败")
	}
	teamLog.Info("设置团队 manager " + id + " -> " + managerID)
	c.Ok(updated.ToJSON())
	return nil
}

// ------------------------------------------------- Phase 2：团队编排对话

// teamChat 发起一次团队编排：manager 接住需求 → 派发成员 → 汇总。同步返回（SSE 留 2b）。
func (h *TeamHandler) teamChat(c *services.Ctx) error {
	id := c.Param("id")
	h.mustTeam(id)
	text := strings.TrimSpace(c.Require("text", "text", "userText", "user_text"))
	sessionID := c.Str("sessionId", "session_id")

	ctx := c.R.Context()
	// 取消探针：用户在原会话（或该 worker 任意会话）点「停止」即整队中断。
	// cancels 为 nil 时（单测 / 未装配）永不取消。
	var cancel func() bool
	if h.cancels != nil {
		cancel = func() bool { return h.cancels.Cancelled("", sessionID) }
	}

	res, err := h.orch.Run(ctx, &orchestration.RunRequest{
		TeamID:    id,
		SessionID: sessionID,
		UserText:  text,
		Cancel:    cancel,
	})
	if err != nil {
		rethrow(err, "团队编排失败")
	}

	o := jsonx.NewObject()
	o.Put("runId", res.RunID)
	o.Put("run_id", res.RunID)
	o.Put("status", res.Status)
	o.Put("summary", res.Summary)
	o.Put("error", res.Error)
	arr := jsonx.NewArray()
	for _, it := range res.Items {
		arr.Add(h.itemJSON(it))
	}
	o.Put("items", arr)
	c.Ok(o)
	return nil
}

// listRuns 列出团队的历史派发（倒序）。
func (h *TeamHandler) listRuns(c *services.Ctx) error {
	id := c.Param("id")
	h.mustTeam(id)
	limit := c.QInt("limit", 20)
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	arr := jsonx.NewArray()
	for _, r := range h.runs.ListRuns(id, limit) {
		o := r.ToJSON()
		o.Put("itemCount", h.runs.CountItems(r.ID))
		o.Put("item_count", h.runs.CountItems(r.ID))
		arr.Add(o)
	}
	c.Ok(arr)
	return nil
}

// getRun 单次派发详情（含各成员产出）。
func (h *TeamHandler) getRun(c *services.Ctx) error {
	runID := c.Param("runId")
	r := h.runs.FindRun(runID)
	if r == nil {
		panic(common.ErrNotFound("派发记录不存在: " + runID))
	}
	o := r.ToJSON()
	arr := jsonx.NewArray()
	for _, it := range h.runs.ListItems(runID) {
		arr.Add(h.itemJSON(it))
	}
	o.Put("items", arr)
	c.Ok(o)
	return nil
}

// itemJSON 派发项 JSON，补上 worker 名称便于前端直接渲染。
func (h *TeamHandler) itemJSON(it *daosvc.TeamRunItem) jsonx.Object {
	o := it.ToJSON()
	if w, err := h.workers.FindByID(it.WorkerID); err == nil && w != nil {
		o.Put("workerName", w.Name)
	}
	return o
}

// ------------------------------------------------------------ 内部助手

func (h *TeamHandler) mustTeam(id string) *daosvc.Team {
	t := h.teams.FindByID(id)
	if t == nil {
		panic(common.ErrNotFound("团队不存在: " + id))
	}
	return t
}

func (h *TeamHandler) mustWorker(id string) *daosvc.Worker {
	w, err := h.workers.FindByID(id)
	if err != nil {
		rethrow(err, "查询 worker 失败")
	}
	if w == nil {
		panic(common.ErrNotFound("worker 不存在: " + id))
	}
	return w
}
