// Package applypilot 是「AI 自动投简历」工作流的核心领域引擎。
//
// 它把三个被参考项目（ApplyPilot / career-ops / AutoApply）反复出现的工程范式收敛成一份
// 与本项目（mowen-go-v）落地形态一致的 Go 实现：
//   · AI 求职员工数据库（Candidate / JobPosting / Application，见 models.go）
//   · 简历匹配评分（composite scoring，见 scoring.go，对齐 AutoApply 的 0.45/0.35/0.20 口径）
//   · 招聘站点插件化适配器（SiteAdapter + Registry，见 adapter.go，对齐 career-ops 的鸭子类型注册表）
//   · Playwright 自动投递引擎（BrowserEngine 接口 + 桩 + shell-out 驱动，见 browser.go）
//   · 人工审核 / 自动投递策略（Strategy，见 strategy.go，对齐「绝不代投、score 阈值 + 显式确认」）
//   · Agent Loop 与子 Agent 定义（见 agents.go，对齐 agentloop 默认画布的 开始→模型→分类→工具→结束）
//   · 无任值守、自我迭代的运行器（AutoPilot，见 autopilot.go）
//
// 设计红线：本包不依赖浏览器 / 大模型即可被单元测试（BrowserEngine / LLMRunner 都是接口，
// 测试用桩注入）；真实运行由 workflow 模块在后端进程内装配（见 src/internal/workflow）。
package applypilot

import "time"

// Candidate 一名「AI 求职员工」的档案（AI 求职员工数据库的主表）。
//
// 与三个被参考项目对齐：ApplyPilot 的 ~/.applypilot profile / career-ops 的 config/profile.yml /
// AutoApply 的 applicant_profile（JSONB）。本项目把它建模成结构化记录，便于匹配与复用。
type Candidate struct {
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	Email       string    `json:"email"`
	Phone       string    `json:"phone"`
	Location    string    `json:"location"`
	Title       string    `json:"title"`       // 当前 / 目标头衔
	YearsExp    int       `json:"years_exp"`   // 工作年限
	Skills      []string  `json:"skills"`      // 技能标签（用于 skill overlap 评分）
	ResumeText  string    `json:"resume_text"` // 简历纯文本（用于 keyword similarity）
	ResumePath  string    `json:"resume_path"` // 简历本地文件路径（投递时上传）
	Preferences Prefs    `json:"preferences"`  // 投递偏好（目标职位 / 地点 / 薪资 / 排除词）
	Status      string    `json:"status"`      // active / paused / archived
	CreatedAt   int64     `json:"created_at"`
	UpdatedAt   int64     `json:"updated_at"`
}

// Prefs 投递偏好（对齐 career-ops 的 filters.yml / AutoApply 的 search_profiles.yaml）。
type Prefs struct {
	TargetRoles   []string `json:"target_roles"`   // 目标职位名（模糊匹配 JD 标题）
	Locations     []string `json:"locations"`      // 可接受城市
	RemoteOK      bool     `json:"remote_ok"`      // 是否接受远程
	MinSalary     int      `json:"min_salary"`     // 最低年薪（0 = 不限）
	ExcludeWords  []string `json:"exclude_words"`  // 命中即跳过的排除词（签证/驻场/出差等）
	MinScore      float64  `json:"min_score"`      // 评分阈值：>= 才进入自动/半自动投递
	MaxPerCompany int      `json:"max_per_company"` // 每家公司最多投递份数
}

// JobPosting 一条招聘信息（对齐 AutoApply 的 job_postings / ApplyPilot 的 jobs）。
type JobPosting struct {
	ID             string    `json:"id"`
	Source         string    `json:"source"`          // 来自哪个适配器（greenhouse / lever / ashby / workday / board ...）
	Company        string    `json:"company"`
	Title          string    `json:"title"`
	Location       string    `json:"location"`
	URL            string    `json:"url"`
	Description    string    `json:"description"`     // 全文（用于 keyword similarity）
	SalaryMin      int       `json:"salary_min"`
	SalaryMax      int       `json:"salary_max"`
	RequiredSkills []string  `json:"required_skills"` // 解析出的硬性技能
	ApplyURL       string    `json:"apply_url"`       // 投递入口（空 → 质量乘子降权）
	Remote        bool      `json:"remote"`
	PostedAt       int64     `json:"posted_at"`
	Expired       bool      `json:"expired"`
}

// Application 一次投递记录（对齐 career-ops 的 data/applications.md / AutoApply 的 applications）。
//
// 状态机对齐三项目共识——「绝不代投」：submit 永远由人工确认或显式 auto_submit 触发，
// 运行器在 approved → applied 之前都停在 ReviewRequired。
const (
	AppPending      = "pending"      // 已匹配、待审核
	AppApproved     = "approved"     // 审核通过（人工或阈值自动）
	AppApplied      = "applied"      // 已投递
	AppRejected     = "rejected"     // 被拒 / 不合适
	AppStale        = "stale"        // 失效（JD 过期 / 重复）
	AppNeedsHuman   = "needs_human"  // 需人工介入（反爬 / 登录 / 筛查题）
)

// Application 一条投递记录。
type Application struct {
	ID            string     `json:"id"`
	CandidateID   string     `json:"candidate_id"`
	JobID         string     `json:"job_id"`
	JobSnapshotID string     `json:"job_snapshot_id"` // 钉死材料对应的 JD 版本（设计 §2.3，便于复现为何被筛）
	Score         MatchScore `json:"score"`           // 投递时的评分快照（含明细，便于审计）
	Status        string     `json:"status"`
	Channel       string     `json:"channel"`         // 投递渠道（适配器类型）
	Notes         string     `json:"notes"`           // 决策理由 / 人工备注
	ResumeVersion string     `json:"resume_version"`  // 关联的定制简历版本 id（ap_resume_versions.id）
	AppliedAt     int64      `json:"applied_at"`
	CreatedAt     int64      `json:"created_at"`
}

// ResumeVersion 一次定制生成的简历版本（对齐设计文档 §2.2 resume_version；与 Application 绑定，
// 审计「为何被筛 / 投了什么版本」）。content 为定制后的简历文本（若落地为文件则填 storage_path）。
type ResumeVersion struct {
	ID            string `json:"id"`
	CandidateID   string `json:"candidate_id"`
	Format        string `json:"format"`         // docx / pdf / markdown
	Content       string `json:"content"`         // 定制后的简历文本（可空，取决于落盘策略）
	StoragePath   string `json:"storage_path"`    // 落盘路径（<rootDir>/uploads/up_xxx.<ext>）
	SnapshotOfJob string `json:"snapshot_of_job"` // 由哪条 JD 定制（钉 job_id）
	CreatedAt     int64  `json:"created_at"`
}

// AutoPilotStatus 无任值守运行的一次「批次」状态（对齐 career-ops 的 status-log.tsv 思路）。
type AutoPilotStatus struct {
	Running      bool      `json:"running"`
	LastRunAt    int64     `json:"last_run_at"`
	JobsFetched  int       `json:"jobs_fetched"`
	AppliedCount int       `json:"applied_count"`
	HumanCount   int       `json:"human_count"`
	SkippedCount int       `json:"skipped_count"`
	UpdatedAt    int64     `json:"updated_at"`
}

// NowMs 统一毫秒时间戳（测试可替换）。
var nowFn = time.Now

func nowMs() int64 { return nowFn().UnixMilli() }
