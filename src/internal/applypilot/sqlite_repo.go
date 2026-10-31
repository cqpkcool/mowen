package applypilot

import (
	"database/sql"
	"encoding/json"

	"github.com/mowen/mowen-go/src/internal/common"
)

// SQLiteRepo 基于全局单连接 *sql.DB 的 applypilot.Repo 实现（设计文档 §2「AI 求职员工数据库」）。
//
// 与 workflow.Store 同库、复用同一 *sql.DB（本项目 SQLite 单连接红线），表以 ap_ 前缀隔离。
// 关键实体均带状态机与审计轨迹（application.status / match_score 快照），并落地简历版本化
// （ap_resume_versions），使「为何被筛 / 投了什么版本」全程可复现——对齐三项目共识。
//
// 解耦于具体存储：AutoPilot 只依赖 Repo 接口，因此单测仍可注入 MemRepo / 桩；生产由本实现落库。
type SQLiteRepo struct {
	db *sql.DB
}

// NewSQLiteRepo 构造（db 为全局单连接；EnsureSchema 负责建表）。
func NewSQLiteRepo(db *sql.DB) *SQLiteRepo { return &SQLiteRepo{db: db} }

// EnsureSchema 建 ap_* 表（幂等）。
func (r *SQLiteRepo) EnsureSchema() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS ap_candidates (
			id TEXT PRIMARY KEY, name TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '',
			email TEXT NOT NULL DEFAULT '', phone TEXT NOT NULL DEFAULT '', location TEXT NOT NULL DEFAULT '',
			years_exp INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT '',
			skills TEXT NOT NULL DEFAULT '[]', resume_text TEXT NOT NULL DEFAULT '',
			resume_path TEXT NOT NULL DEFAULT '', preferences TEXT NOT NULL DEFAULT '{}',
			created_at INTEGER NOT NULL DEFAULT 0, updated_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS ap_jobs (
			id TEXT PRIMARY KEY, source TEXT NOT NULL DEFAULT '',
			company TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '', location TEXT NOT NULL DEFAULT '',
			url TEXT NOT NULL DEFAULT '', description TEXT NOT NULL DEFAULT '',
			salary_min INTEGER NOT NULL DEFAULT 0, salary_max INTEGER NOT NULL DEFAULT 0,
			required_skills TEXT NOT NULL DEFAULT '[]', apply_url TEXT NOT NULL DEFAULT '',
			remote INTEGER NOT NULL DEFAULT 0, posted_at INTEGER NOT NULL DEFAULT 0, expired INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS ap_job_snapshots (
			id TEXT PRIMARY KEY, job_id TEXT NOT NULL DEFAULT '', content TEXT NOT NULL DEFAULT '',
			snapshot_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS ap_applications (
			id TEXT PRIMARY KEY, candidate_id TEXT NOT NULL DEFAULT '', job_id TEXT NOT NULL DEFAULT '',
			job_snapshot_id TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT '',
			match_score TEXT NOT NULL DEFAULT '', channel TEXT NOT NULL DEFAULT '',
			notes TEXT NOT NULL DEFAULT '', resume_version TEXT NOT NULL DEFAULT '',
			applied_at INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE TABLE IF NOT EXISTS ap_resume_versions (
			id TEXT PRIMARY KEY, candidate_id TEXT NOT NULL DEFAULT '', format TEXT NOT NULL DEFAULT '',
			content TEXT NOT NULL DEFAULT '', storage_path TEXT NOT NULL DEFAULT '',
			snapshot_of_job TEXT NOT NULL DEFAULT '', created_at INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_ap_app_cj ON ap_applications(candidate_id, job_id)`,
		`CREATE INDEX IF NOT EXISTS idx_ap_app_status ON ap_applications(status)`,
	}
	for _, st := range stmts {
		if _, err := r.db.Exec(st); err != nil {
			return common.ErrInternal("建 applypilot 表失败: "+st, err)
		}
	}
	return nil
}

// ───────────────────────── Candidate ─────────────────────────

func (r *SQLiteRepo) SaveCandidate(c *Candidate) error {
	if c == nil {
		return nil
	}
	if c.ID == "" {
		c.ID = common.IDOf("cand")
	}
	now := nowMs()
	skills, _ := json.Marshal(c.Skills)
	prefs, _ := json.Marshal(c.Preferences)
	const upsert = `INSERT INTO ap_candidates
		(id,name,title,email,phone,location,years_exp,status,skills,resume_text,resume_path,preferences,created_at,updated_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
		name=excluded.name, title=excluded.title, email=excluded.email, phone=excluded.phone,
		location=excluded.location, years_exp=excluded.years_exp, status=excluded.status,
		skills=excluded.skills, resume_text=excluded.resume_text, resume_path=excluded.resume_path,
		preferences=excluded.preferences, updated_at=excluded.updated_at`
	_, err := r.db.Exec(upsert, c.ID, c.Name, c.Title, c.Email, c.Phone, c.Location, c.YearsExp,
		c.Status, string(skills), c.ResumeText, c.ResumePath, string(prefs), c.CreatedAt, now)
	if err != nil {
		return common.ErrInternal("保存候选人失败", err)
	}
	c.UpdatedAt = now
	return nil
}

// ───────────────────────── Job ─────────────────────────

func (r *SQLiteRepo) SaveJob(j JobPosting) error {
	if j.ID == "" {
		return nil
	}
	now := nowMs()
	req, _ := json.Marshal(j.RequiredSkills)
	const upsert = `INSERT INTO ap_jobs
		(id,source,company,title,location,url,description,salary_min,salary_max,required_skills,apply_url,remote,posted_at,expired)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
		source=excluded.source, company=excluded.company, title=excluded.title,
		location=excluded.location, url=excluded.url, description=excluded.description, salary_min=excluded.salary_min,
		salary_max=excluded.salary_max, required_skills=excluded.required_skills, apply_url=excluded.apply_url,
		remote=excluded.remote, posted_at=excluded.posted_at, expired=excluded.expired`
	_, err := r.db.Exec(upsert, j.ID, j.Source, j.Company, j.Title, j.Location, j.URL, j.Description,
		j.SalaryMin, j.SalaryMax, string(req), j.ApplyURL, b2i(j.Remote), j.PostedAt, b2i(j.Expired))
	if err != nil {
		return common.ErrInternal("保存职位失败", err)
	}
	// 同步写入 JD 快照（设计 §2.3：钉死材料对应的 JD 版本，便于复现「为何被筛 / 投了什么版本」）。
	// 以 job.ID 为快照主键，Application.job_snapshot_id 直接引用它，二者同源。
	if _, err := r.db.Exec(`INSERT INTO ap_job_snapshots (id, job_id, content, snapshot_at)
		VALUES (?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET content=excluded.content, snapshot_at=excluded.snapshot_at`,
		j.ID, j.ID, j.Description, now); err != nil {
		return common.ErrInternal("保存职位快照失败", err)
	}
	return nil
}

// ───────────────────────── Application ─────────────────────────

func (r *SQLiteRepo) SaveApplication(a Application) error {
	score, _ := json.Marshal(a.Score)
	const upsert = `INSERT INTO ap_applications
		(id,candidate_id,job_id,job_snapshot_id,status,match_score,channel,notes,resume_version,applied_at,created_at)
		VALUES (?,?,?,?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET
		candidate_id=excluded.candidate_id, job_id=excluded.job_id, job_snapshot_id=excluded.job_snapshot_id,
		status=excluded.status, match_score=excluded.match_score, channel=excluded.channel, notes=excluded.notes,
		resume_version=excluded.resume_version, applied_at=excluded.applied_at, created_at=excluded.created_at`
	_, err := r.db.Exec(upsert, a.ID, a.CandidateID, a.JobID, a.JobSnapshotID, a.Status, string(score),
		a.Channel, a.Notes, a.ResumeVersion, a.AppliedAt, a.CreatedAt)
	if err != nil {
		return common.ErrInternal("保存投递记录失败", err)
	}
	return nil
}

func (r *SQLiteRepo) FindApplication(cid, jid string) (Application, bool) {
	row := r.db.QueryRow(`SELECT id,candidate_id,job_id,job_snapshot_id,status,match_score,channel,notes,resume_version,applied_at,created_at FROM ap_applications WHERE candidate_id=? AND job_id=? LIMIT 1`, cid, jid)
	var a Application
	if err := scanApplication(row, &a); err != nil {
		return Application{}, false
	}
	return a, true
}

func (r *SQLiteRepo) ListApplications() []Application {
	rows, err := r.db.Query(`SELECT id,candidate_id,job_id,job_snapshot_id,status,match_score,channel,notes,resume_version,applied_at,created_at FROM ap_applications ORDER BY created_at DESC`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Application
	for rows.Next() {
		var a Application
		if err := scanApplication(rows, &a); err == nil {
			out = append(out, a)
		}
	}
	return out
}

// ───────────────────────── ResumeVersion ─────────────────────────

func (r *SQLiteRepo) SaveResumeVersion(rv ResumeVersion) error {
	if rv.ID == "" {
		rv.ID = common.IDOf("rv")
	}
	if rv.CreatedAt == 0 {
		rv.CreatedAt = nowMs()
	}
	_, err := r.db.Exec(`INSERT INTO ap_resume_versions
		(id,candidate_id,format,content,storage_path,snapshot_of_job,created_at)
		VALUES (?,?,?,?,?,?,?)`, rv.ID, rv.CandidateID, rv.Format, rv.Content, rv.StoragePath, rv.SnapshotOfJob, rv.CreatedAt)
	if err != nil {
		return common.ErrInternal("保存简历版本失败", err)
	}
	return nil
}

// ───────────────────────── 扫描辅助 ─────────────────────────

// scannable 兼容 *sql.Row 与 *sql.Rows 的 Scan 接口。
type scannable interface {
	Scan(dest ...any) error
}

func scanApplication(s scannable, a *Application) error {
	var scoreJSON, status, channel, notes, rv string
	var appliedAt, createdAt int64
	if err := s.Scan(&a.ID, &a.CandidateID, &a.JobID, &a.JobSnapshotID, &status, &scoreJSON,
		&channel, &notes, &rv, &appliedAt, &createdAt); err != nil {
		return err
	}
	a.Status = status
	a.Channel = channel
	a.Notes = notes
	a.ResumeVersion = rv
	a.AppliedAt = appliedAt
	a.CreatedAt = createdAt
	if scoreJSON != "" {
		_ = json.Unmarshal([]byte(scoreJSON), &a.Score)
	}
	return nil
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
