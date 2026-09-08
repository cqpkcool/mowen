package handler

import (
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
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
}

// TEAM_PREFIXES 路由前缀。
var TEAM_PREFIXES = []string{"/api/ai/teams"}

func NewTeamHandler(teams daosvc.ITeamDao, members daosvc.ITeamMemberDao, workers daosvc.IWorkersDao) *TeamHandler {
	return &TeamHandler{teams: teams, members: members, workers: workers}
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
func (h *TeamHandler) addMember(c *services.Ctx) error {
	teamID := c.Param("id")
	h.mustTeam(teamID)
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
	teamLog.Info("团队成员变更 " + teamID + " / " + workerID)
	c.Ok(m.ToJSON())
	return nil
}

// removeMember 移除成员（若该 worker 恰是团队 manager，则同步清空 manager_worker_id 保持引用完整）。
func (h *TeamHandler) removeMember(c *services.Ctx) error {
	teamID := c.Param("id")
	workerID := c.Param("workerId")
	h.mustTeam(teamID)
	h.members.Delete(teamID, workerID)
	if t := h.teams.FindByID(teamID); t != nil && t.ManagerWorkerID == workerID {
		t.ManagerWorkerID = ""
		if _, err := h.teams.Update(t); err != nil {
			rethrow(err, "清空团队 manager 失败")
		}
	}
	teamLog.Info("移除团队成员 " + teamID + " / " + workerID)
	c.OkEmpty()
	return nil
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
