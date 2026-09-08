package impl

import (
	"database/sql"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/dao/services"
)

const teamCols = "id,name,description,system_prompt,manager_worker_id,created_at,updated_at"

const teamMemberCols = "team_id,worker_id,role_in_team,priority,joined_at"

// TeamDao 持久化层实现：teams 表。
type TeamDao struct {
	ds *DataStore
}

var _ services.ITeamDao = (*TeamDao)(nil)

// NewTeamDao 构造。
func NewTeamDao(ds *DataStore) *TeamDao { return &TeamDao{ds: ds} }

// Create 插入；name 重复时返回 DUPLICATE_NAME。
func (d *TeamDao) Create(t *services.Team) (*services.Team, error) {
	now := time.Now().UnixMilli()
	if t.ID == "" {
		t.ID = common.IDWorker()
	}
	t.CreatedAt = now
	t.UpdatedAt = now
	err := d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec(
			"INSERT INTO teams("+teamCols+") VALUES(?,?,?,?,?,?,?)",
			t.ID, t.Name, t.Description, t.SystemPrompt, t.ManagerWorkerID, t.CreatedAt, t.UpdatedAt)
		return e
	})
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return nil, common.ErrDuplicateName(t.Name)
		}
		return nil, err
	}
	return t, nil
}

// FindByID 不存在返回 nil。
func (d *TeamDao) FindByID(id string) *services.Team {
	if id == "" {
		return nil
	}
	return d.queryTeam("SELECT "+teamCols+" FROM teams WHERE id=?", id)
}

// FindAll 列出全部团队（按 created_at 倒序）。
func (d *TeamDao) FindAll() []*services.Team {
	var out []*services.Team
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query("SELECT " + teamCols + ", (SELECT COUNT(*) FROM team_members tm WHERE tm.team_id = t.id) AS member_count FROM teams t ORDER BY t.created_at DESC")
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			t, e2 := mapTeamWithCount(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, t)
		}
		return rows.Err()
	})
	if err != nil {
		common.LogOf("TeamDao").Warnf("列出团队失败: %v", err)
		return nil
	}
	return out
}

// Update 全量更新（除 id / created_at）；name 重复时返回 DUPLICATE_NAME；不存在返回 NOT_FOUND。
func (d *TeamDao) Update(t *services.Team) (*services.Team, error) {
	t.UpdatedAt = time.Now().UnixMilli()
	var affected int64
	err := d.ds.Exec(func(db *sql.DB) error {
		res, e := db.Exec(
			"UPDATE teams SET name=?,description=?,system_prompt=?,manager_worker_id=?,updated_at=? WHERE id=?",
			t.Name, t.Description, t.SystemPrompt, t.ManagerWorkerID, t.UpdatedAt, t.ID)
		if e != nil {
			return e
		}
		affected, _ = res.RowsAffected()
		return nil
	})
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			return nil, common.ErrDuplicateName(t.Name)
		}
		return nil, err
	}
	if affected == 0 {
		return nil, common.ErrNotFound("团队不存在: " + t.ID)
	}
	return t, nil
}

// Delete 物理删除（team_members 经 FK CASCADE 级联清理）。
func (d *TeamDao) Delete(id string) error {
	var affected int64
	err := d.ds.Exec(func(db *sql.DB) error {
		res, e := db.Exec("DELETE FROM teams WHERE id=?", id)
		if e != nil {
			return e
		}
		affected, _ = res.RowsAffected()
		return nil
	})
	if err != nil {
		return err
	}
	if affected == 0 {
		return common.ErrNotFound("团队不存在: " + id)
	}
	return nil
}

// ExistsByName 名称是否已被占用。
func (d *TeamDao) ExistsByName(name string) bool {
	var n int
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT 1 FROM teams WHERE name=? LIMIT 1", name).Scan(&n)
	})
	return n > 0
}

// ExistsByID 团队是否存在。
func (d *TeamDao) ExistsByID(id string) bool {
	var n int
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT 1 FROM teams WHERE id=? LIMIT 1", id).Scan(&n)
	})
	return n > 0
}

func (d *TeamDao) queryTeam(query string, args ...any) *services.Team {
	var out *services.Team
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query(query, args...)
		if e != nil {
			return e
		}
		defer rows.Close()
		if rows.Next() {
			t, e2 := mapTeam(rows)
			if e2 != nil {
				return e2
			}
			out = t
		}
		return rows.Err()
	})
	if err != nil {
		common.LogOf("TeamDao").Warnf("查询团队失败: %v", err)
		return nil
	}
	return out
}

func mapTeam(rows *sql.Rows) (*services.Team, error) {
	var t services.Team
	err := rows.Scan(&t.ID, &t.Name, &t.Description, &t.SystemPrompt, &t.ManagerWorkerID, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

func mapTeamWithCount(rows *sql.Rows) (*services.Team, error) {
	var t services.Team
	err := rows.Scan(&t.ID, &t.Name, &t.Description, &t.SystemPrompt, &t.ManagerWorkerID, &t.CreatedAt, &t.UpdatedAt, &t.MemberCount)
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// ------------------------------------------------------------ TeamMember

// TeamMemberDao 持久化层实现：team_members 表。
type TeamMemberDao struct {
	ds *DataStore
}

var _ services.ITeamMemberDao = (*TeamMemberDao)(nil)

// NewTeamMemberDao 构造。
func NewTeamMemberDao(ds *DataStore) *TeamMemberDao { return &TeamMemberDao{ds: ds} }

// Save 插入或更新成员（ON CONFLICT(team_id,worker_id) DO UPDATE）。
func (d *TeamMemberDao) Save(m *services.TeamMember) {
	if m.JoinedAt == 0 {
		m.JoinedAt = time.Now().UnixMilli()
	}
	_ = d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec(
			"INSERT INTO team_members("+teamMemberCols+") VALUES(?,?,?,?,?) "+
				"ON CONFLICT(team_id,worker_id) DO UPDATE SET role_in_team=excluded.role_in_team, priority=excluded.priority",
			m.TeamID, m.WorkerID, m.RoleInTeam, m.Priority, m.JoinedAt)
		return e
	})
}

// Delete 删除成员（team_id + worker_id）。
func (d *TeamMemberDao) Delete(teamID, workerID string) {
	_ = d.ds.Exec(func(db *sql.DB) error {
		_, e := db.Exec("DELETE FROM team_members WHERE team_id=? AND worker_id=?", teamID, workerID)
		return e
	})
}

// Find 查单个成员。
func (d *TeamMemberDao) Find(teamID, workerID string) *services.TeamMember {
	var out *services.TeamMember
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query("SELECT "+teamMemberCols+" FROM team_members WHERE team_id=? AND worker_id=?", teamID, workerID)
		if e != nil {
			return e
		}
		defer rows.Close()
		if rows.Next() {
			m, e2 := mapTeamMember(rows)
			if e2 != nil {
				return e2
			}
			out = m
		}
		return rows.Err()
	})
	if err != nil {
		common.LogOf("TeamMemberDao").Warnf("查询团队成员失败: %v", err)
		return nil
	}
	return out
}

// ListByTeam 列出团队全部成员（priority 高者在前，同优先按加入时间升序）。
func (d *TeamMemberDao) ListByTeam(teamID string) []*services.TeamMember {
	var out []*services.TeamMember
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query("SELECT "+teamMemberCols+" FROM team_members WHERE team_id=? ORDER BY priority DESC, joined_at ASC", teamID)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			m, e2 := mapTeamMember(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		common.LogOf("TeamMemberDao").Warnf("列出团队成员失败: %v", err)
		return nil
	}
	return out
}

// ListByWorker 列出某 worker 所属的全部团队。
func (d *TeamMemberDao) ListByWorker(workerID string) []*services.TeamMember {
	var out []*services.TeamMember
	err := d.ds.Exec(func(db *sql.DB) error {
		rows, e := db.Query("SELECT "+teamMemberCols+" FROM team_members WHERE worker_id=?", workerID)
		if e != nil {
			return e
		}
		defer rows.Close()
		for rows.Next() {
			m, e2 := mapTeamMember(rows)
			if e2 != nil {
				return e2
			}
			out = append(out, m)
		}
		return rows.Err()
	})
	if err != nil {
		common.LogOf("TeamMemberDao").Warnf("查询 worker 所属团队失败: %v", err)
		return nil
	}
	return out
}

// Exists 成员关系是否存在。
func (d *TeamMemberDao) Exists(teamID, workerID string) bool {
	var n int
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT 1 FROM team_members WHERE team_id=? AND worker_id=? LIMIT 1", teamID, workerID).Scan(&n)
	})
	return n > 0
}

// CountByTeam 团队成员数。
func (d *TeamMemberDao) CountByTeam(teamID string) int {
	var n int
	_ = d.ds.Exec(func(db *sql.DB) error {
		return db.QueryRow("SELECT COUNT(*) FROM team_members WHERE team_id=?", teamID).Scan(&n)
	})
	return n
}

func mapTeamMember(rows *sql.Rows) (*services.TeamMember, error) {
	var m services.TeamMember
	err := rows.Scan(&m.TeamID, &m.WorkerID, &m.RoleInTeam, &m.Priority, &m.JoinedAt)
	if err != nil {
		return nil, err
	}
	return &m, nil
}
