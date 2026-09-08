package services

import "github.com/mowen/mowen-go/src/internal/jsonx"

// Team 持久化层实体：团队，对应 teams 表。
// 移植自 mowen-chatroom model.AiTeam；字段名对齐 mowen-go 约定（ManagerWorkerID / worker_id）。
type Team struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Description     string `json:"description"`
	SystemPrompt    string `json:"systemPrompt"`
	ManagerWorkerID string `json:"managerWorkerId"`
	MemberCount     int    `json:"memberCount"` // 非 DB 字段，由列表查询聚合
	CreatedAt       int64  `json:"createdAt"`
	UpdatedAt       int64  `json:"updatedAt"`
}

// ToJSON 对外完整 JSON（驼峰 + 下划线双键兼容）。
func (t *Team) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", t.ID)
	o.Put("name", t.Name)
	o.Put("description", t.Description)
	o.Put("systemPrompt", t.SystemPrompt)
	o.Put("system_prompt", t.SystemPrompt)
	o.Put("managerWorkerId", t.ManagerWorkerID)
	o.Put("manager_worker_id", t.ManagerWorkerID)
	o.Put("createdAt", t.CreatedAt)
	o.Put("updatedAt", t.UpdatedAt)
	return o
}

// Summary 列表态精简输出。
func (t *Team) Summary() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("id", t.ID)
	o.Put("name", t.Name)
	o.Put("description", t.Description)
	o.Put("managerWorkerId", t.ManagerWorkerID)
	o.Put("manager_worker_id", t.ManagerWorkerID)
	o.Put("memberCount", t.MemberCount)
	o.Put("member_count", t.MemberCount)
	o.Put("createdAt", t.CreatedAt)
	o.Put("updatedAt", t.UpdatedAt)
	return o
}

// TeamMember 持久化层实体：团队成员（worker），对应 team_members 表。
// 复合主键 (team_id, worker_id)；worker_id 引用 workers(id) ON DELETE RESTRICT。
type TeamMember struct {
	TeamID     string `json:"teamId"`
	WorkerID   string `json:"workerId"`
	RoleInTeam string `json:"roleInTeam"`
	Priority   int    `json:"priority"`
	JoinedAt   int64  `json:"joinedAt"`
}

// ToJSON 对外 JSON（驼峰 + 下划线双键兼容）。
func (m *TeamMember) ToJSON() jsonx.Object {
	o := jsonx.NewObject()
	o.Put("teamId", m.TeamID)
	o.Put("team_id", m.TeamID)
	o.Put("workerId", m.WorkerID)
	o.Put("worker_id", m.WorkerID)
	o.Put("roleInTeam", m.RoleInTeam)
	o.Put("role_in_team", m.RoleInTeam)
	o.Put("priority", m.Priority)
	o.Put("joinedAt", m.JoinedAt)
	o.Put("joined_at", m.JoinedAt)
	return o
}

// ITeamDao 持久化层契约：teams 表。
// 命名对齐 mowen-go 既有约定（Create 而非 Save）；name 重复返回 DUPLICATE_NAME，不存在返回 NOT_FOUND。
type ITeamDao interface {
	Create(t *Team) (*Team, error)
	FindByID(id string) *Team
	FindAll() []*Team
	Update(t *Team) (*Team, error)
	Delete(id string) error
	ExistsByName(name string) bool
	ExistsByID(id string) bool
}

// ITeamMemberDao 持久化层契约：team_members 表。
type ITeamMemberDao interface {
	Save(m *TeamMember)
	Delete(teamID, workerID string)
	Find(teamID, workerID string) *TeamMember
	ListByTeam(teamID string) []*TeamMember
	ListByWorker(workerID string) []*TeamMember
	Exists(teamID, workerID string) bool
	CountByTeam(teamID string) int
}
