package applypilot

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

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

// FindApplication 按 (候选人, 职位) 取那一条投递记录。三态口径见 Repo 接口注释：
// 库里没这一行 → (零值,false,nil)（真没投过）；这一行读不出来 → (零值,false,err)（别当成没投过）。
func (r *SQLiteRepo) FindApplication(cid, jid string) (Application, bool, error) {
	row := r.db.QueryRow(`SELECT id,candidate_id,job_id,job_snapshot_id,status,match_score,channel,notes,resume_version,applied_at,created_at FROM ap_applications WHERE candidate_id=? AND job_id=? LIMIT 1`, cid, jid)
	var a Application
	if err := scanApplication(row, &a); err != nil {
		return Application{}, false, appReadOutcome(err)
	}
	return a, true, nil
}

// FindApplicationByID 按投递记录主键取一条（人工审核闭环按 UI 传回的 id 定位）。
// 三态同 FindApplication：Approve 回 ErrAppNotFound 之前必须先排除「这一行读不出来」。
func (r *SQLiteRepo) FindApplicationByID(id string) (Application, bool, error) {
	row := r.db.QueryRow(`SELECT id,candidate_id,job_id,job_snapshot_id,status,match_score,channel,notes,resume_version,applied_at,created_at FROM ap_applications WHERE id=? LIMIT 1`, id)
	var a Application
	if err := scanApplication(row, &a); err != nil {
		return Application{}, false, appReadOutcome(err)
	}
	return a, true, nil
}

// appReadOutcome 给「按 id 取投递记录」那两支分档：sql.ErrNoRows（库里真没这一行）回 nil，
// 其余（Scan 失败、列里是坏值）包成点名病因。少了这一档，「读不出来」就只能冒充「不存在」。
func appReadOutcome(err error) error {
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return common.ErrInternal("投递记录读不出来", err)
}

// GetJob 按 id 取职位（审核通过后要拿到 ApplyURL/Company 才能真正投递与计数）。
// 三态口径同 Repo.GetJob：下面那句整行 Scan 失败时，「没这一行」与「这行读不出来」分两说
// （JobCompany 那支单列查询的存在理由就是这条，见其注释）。
func (r *SQLiteRepo) GetJob(id string) (JobPosting, bool, error) {
	row := r.db.QueryRow(`SELECT id,source,company,title,location,url,description,salary_min,salary_max,required_skills,apply_url,remote,posted_at,expired FROM ap_jobs WHERE id=? LIMIT 1`, id)
	var j JobPosting
	var req string
	var remote, expired int64
	if err := row.Scan(&j.ID, &j.Source, &j.Company, &j.Title, &j.Location, &j.URL, &j.Description,
		&j.SalaryMin, &j.SalaryMax, &req, &j.ApplyURL, &remote, &j.PostedAt, &expired); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return JobPosting{}, false, nil
		}
		return JobPosting{}, false, common.ErrInternal("职位快照读不出来", err)
	}
	if req != "" {
		// 解码成功才赋值：坏 JSON 会让 encoding/json 半途写入，交出去的是「半个技能清单」，
		// 评分把它当成完整的算（口径②：降级必须点名，不许交出一份看着正常的残缺值）。
		var tmp []string
		if err := json.Unmarshal([]byte(req), &tmp); err != nil {
			j.ColumnErrs = append(j.ColumnErrs, "职位 required_skills 列读不出来："+err.Error()+"（这条按没有硬性技能评分，分数偏低）")
		} else {
			j.RequiredSkills = tmp
		}
	}
	j.Remote = remote != 0
	j.Expired = expired != 0
	return j, true, nil
}

// JobCompany 只问这一条职位属于哪家公司（跨轮「每家公司投递上限」计数用）。
// 单列查询是有意的：GetJob 那种整行 Scan 会因无关列（快照 JSON 那几列）坏掉而回 ok=false，
// 那条路把「这一行读不出来」说成「职位不在库里」，上限还会少计——同一家就投过头了。
// 取值：库里没这一行 → ("", false, nil)（真没有）；有这一行但读不出来 → ("", false, err)（病因回给调用方）。
// 迭代中途断掉也算「读不出来」——少计一次上限，同一家公司就被投第二遍。
func (r *SQLiteRepo) JobCompany(id string) (string, bool, error) {
	rows, err := r.db.Query(`SELECT company FROM ap_jobs WHERE id=? LIMIT 1`, id)
	if err != nil {
		return "", false, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", false, err
		}
		return "", false, nil
	}
	var comp string
	if err := rows.Scan(&comp); err != nil {
		return "", false, err
	}
	return comp, true, nil
}

// GetCandidate 按 id 取候选人档案（审核通过后要拿到姓名/邮箱/简历路径才能真正投递）。
// GetCandidate 按 id 取候选人档案（已在上面那行注释里点名用途）。三态口径同 Repo.GetCandidate：
// 整行 Scan 失败与「库里没这份档案」必须分开——Approve 拿到的姓名/邮箱不可信时不许硬投。
func (r *SQLiteRepo) GetCandidate(id string) (*Candidate, bool, error) {
	row := r.db.QueryRow(`SELECT id,name,title,email,phone,location,years_exp,status,skills,resume_text,resume_path,preferences,created_at,updated_at FROM ap_candidates WHERE id=? LIMIT 1`, id)
	var c Candidate
	var skills, prefs string
	if err := row.Scan(&c.ID, &c.Name, &c.Title, &c.Email, &c.Phone, &c.Location, &c.YearsExp,
		&c.Status, &skills, &c.ResumeText, &c.ResumePath, &prefs, &c.CreatedAt, &c.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, nil
		}
		return nil, false, common.ErrInternal("候选人档案读不出来", err)
	}
	if skills != "" {
		// 先解进临时值、成功才赋值：技能清单参与重合度评分，半途写入的残缺清单会让分数悄悄变低。
		var tmp []string
		if err := json.Unmarshal([]byte(skills), &tmp); err != nil {
			c.ColumnErrs = append(c.ColumnErrs, "档案 skills 列读不出来："+err.Error()+"（本轮按没有技能算重合度，匹配分会偏低）")
		} else {
			c.Skills = tmp
		}
	}
	if prefs != "" {
		// preferences 一整列坏了 = 阈值 / 每轮条数闸门 / 偏好全按缺省，闸门就是缺省的 20 条，
		// 不是用户在档案里配的那个数——这句必须由病因带着，摘要才敢说（见 AutoPilotStatus.ProfileErrs）。
		var tmp Prefs
		if err := json.Unmarshal([]byte(prefs), &tmp); err != nil {
			c.ColumnErrs = append(c.ColumnErrs, "档案 preferences 列读不出来："+err.Error()+"（阈值与每轮条数闸门本轮按缺省，条数闸门按缺省 20 条，不是档案里配的 max_per_round）")
		} else {
			c.Preferences = tmp
		}
	}
	return &c, true, nil
}

func (r *SQLiteRepo) ListApplications() ([]Application, error) {
	rows, err := r.db.Query(`SELECT id,candidate_id,job_id,job_snapshot_id,status,match_score,channel,notes,resume_version,applied_at,created_at FROM ap_applications ORDER BY created_at DESC`)
	if err != nil {
		return nil, common.ErrInternal("投递记录整表读不出来", err)
	}
	defer rows.Close()
	var out []Application
	var bad int
	var firstErr error
	for rows.Next() {
		var a Application
		if err := scanApplication(rows, &a); err != nil {
			// 坏行不能当成「这条没投过」：跨轮去重吃的就是这份清单，漏一条就等于放行重投同一个职位。
			bad++
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		out = append(out, a)
	}
	if bad > 0 {
		return out, common.ErrInternal("投递记录有条目读不出来，跨轮去重与上限本轮不可信", firstErr)
	}
	return out, nil
}

// ListApplicationPage 按状态过滤 + 分页取投递记录（审核队列：一页只看待办，总数要看得见）。
//
// 过滤与分页都下推到 SQL：库里躺着几万条已投递记录时，把它们全读进内存再切页，
// 每刷新一次审核队列就是一次全表扫描。
// 排序 created_at DESC, id DESC ——同一毫秒落库的多条也有确定次序，翻页不会重复或漏条。
func (r *SQLiteRepo) ListApplicationPage(statuses []string, limit, offset int) ([]Application, int, error) {
	where, args := "", []any{}
	if kept := cleanStatuses(statuses); len(kept) > 0 {
		where = " WHERE status IN (" + strings.TrimSuffix(strings.Repeat("?,", len(kept)), ",") + ")"
		for _, s := range kept {
			args = append(args, s)
		}
	}
	var total int
	// COUNT 失败不再吞成 0：这一页的行照样交出去，但把「总数读不出来」作为病因上交。
	// 回 0 会让页面在旁边写「共 0 条」，而它自己正画着这一页十几条记录——两个读数互相打脸，
	// 且用户永远翻不到下一页（分页按钮按 total 决定禁用）。
	var totalErr error
	if err := r.db.QueryRow(`SELECT COUNT(1) FROM ap_applications`+where, args...).Scan(&total); err != nil {
		total = 0
		totalErr = common.ErrInternal("投递记录总数读不出来", err)
	}
	q := `SELECT id,candidate_id,job_id,job_snapshot_id,status,match_score,channel,notes,resume_version,applied_at,created_at FROM ap_applications` +
		where + ` ORDER BY created_at DESC, id DESC`
	pageArgs := args
	switch {
	case limit > 0 && offset > 0:
		q += ` LIMIT ? OFFSET ?`
		pageArgs = append(args, limit, offset)
	case limit > 0:
		q += ` LIMIT ?`
		pageArgs = append(args, limit)
	case offset > 0:
		q += ` LIMIT -1 OFFSET ?` // SQLite：-1 = 不限条数，只跳过
		pageArgs = append(args, offset)
	}
	rows, err := r.db.Query(q, pageArgs...)
	if err != nil {
		// 这一页根本没读出来：不能带着上面那句 total 回空表——「共 N 条 + 零行」会被读成
		// 「N 条都在别的页」，实际是队列没读出来。错误原样上交，页码读数一并归零。
		return nil, 0, common.ErrInternal("投递记录这一页读不出来", err)
	}
	defer rows.Close()
	var out []Application
	var bad int
	var firstErr error
	for rows.Next() {
		var a Application
		if err := scanApplication(rows, &a); err != nil {
			bad++
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		out = append(out, a)
	}
	// 坏行与本读数的病因各说各的：两条都在，才点得名的了是「条目读不出来」还是「总数读不出来」。
	if bad > 0 {
		msg := "投递记录有条目读不出来，这一页不完整"
		if totalErr != nil {
			msg += "；" + totalErr.Error()
		}
		return out, total, common.ErrInternal(msg, firstErr)
	}
	// 行是齐的，但总数可能没读出来：把 totalErr 原样上交（nil 就是完全可信）。
	// 这一页的行照旧交出去——读不出总数不该让人连已经读到的记录都看不到。
	return out, total, totalErr
}

// cleanStatuses 去掉空白与重复的状态值（IN 子句的占位符数量必须与实参个数一致）。
func cleanStatuses(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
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

// GetResumeVersion 按主键取一份定制简历：审核通过那一趟要能回答「上传的到底是这一份还是档案原件」。
//
// 三态是这条承诺的地基：回 ok=false 时 resumePath 要说清是「库里没这一版」还是「这一版读不出来」，
// 把后者说成「定制简历文件不可用」会让人去翻简历目录，而真凶在库里（裁定③）。
func (r *SQLiteRepo) GetResumeVersion(id string) (ResumeVersion, bool, error) {
	if id == "" {
		return ResumeVersion{}, false, nil
	}
	var rv ResumeVersion
	row := r.db.QueryRow(`SELECT id,candidate_id,format,content,storage_path,snapshot_of_job,created_at FROM ap_resume_versions WHERE id=? LIMIT 1`, id)
	if err := row.Scan(&rv.ID, &rv.CandidateID, &rv.Format, &rv.Content, &rv.StoragePath, &rv.SnapshotOfJob, &rv.CreatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return ResumeVersion{}, false, nil
		}
		return ResumeVersion{}, false, common.ErrInternal("定制简历记录读不出来", err)
	}
	return rv, true, nil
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
		// 评分快照坏了不能当成「这条 0 分」交出去：队列里的 0 分读起来是「匹配得最差」，
		// 而实际是我们读不出来。病因进 ColumnErrs，由审核队列并进备注点名（口径②）。
		var tmp MatchScore
		if err := json.Unmarshal([]byte(scoreJSON), &tmp); err != nil {
			a.ColumnErrs = append(a.ColumnErrs, "评分快照读不出来："+err.Error()+"（分数显示为 0，不代表它真是 0 分）")
		} else {
			a.Score = tmp
		}
	}
	return nil
}

func b2i(b bool) int64 {
	if b {
		return 1
	}
	return 0
}
