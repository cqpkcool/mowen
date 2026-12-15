// Package applypilot 是「AI 自动投简历」工作流的核心领域引擎。
//
// 它把三个被参考项目（ApplyPilot / career-ops / AutoApply）反复出现的工程范式收敛成一份
// 与本项目（mowen-go-v）落地形态一致的 Go 实现：
//
//	· AI 求职员工数据库（Candidate / JobPosting / Application，见 models.go）
//	· 简历匹配评分（composite scoring，见 scoring.go，对齐 AutoApply 的 0.45/0.35/0.20 口径）
//	· 招聘站点插件化适配器（SiteAdapter + Registry，见 adapter.go，对齐 career-ops 的鸭子类型注册表）
//	· Playwright 自动投递引擎（BrowserEngine 接口 + 桩 + shell-out 驱动，见 browser.go）
//	· 人工审核 / 自动投递策略（Strategy，见 strategy.go，对齐「绝不代投、score 阈值 + 显式确认」）
//	· Agent Loop 与子 Agent 定义（见 agents.go，对齐 agentloop 默认画布的 开始→模型→分类→工具→结束）
//	· 无任值守、自我迭代的运行器（AutoPilot，见 autopilot.go）
//
// 设计红线：本包不依赖浏览器 / 大模型即可被单元测试（BrowserEngine / LLMRunner 都是接口，
// 测试用桩注入）；真实运行由 workflow 模块在后端进程内装配（见 src/internal/workflow）。
package applypilot

import (
	"encoding/json"
	"time"
)

// Candidate 一名「AI 求职员工」的档案（AI 求职员工数据库的主表）。
//
// 与三个被参考项目对齐：ApplyPilot 的 ~/.applypilot profile / career-ops 的 config/profile.yml /
// AutoApply 的 applicant_profile（JSONB）。本项目把它建模成结构化记录，便于匹配与复用。
type Candidate struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Email       string   `json:"email"`
	Phone       string   `json:"phone"`
	Location    string   `json:"location"`
	Title       string   `json:"title"`       // 当前 / 目标头衔
	YearsExp    int      `json:"years_exp"`   // 工作年限
	Skills      []string `json:"skills"`      // 技能标签（用于 skill overlap 评分）
	ResumeText  string   `json:"resume_text"` // 简历纯文本（用于 keyword similarity）
	ResumePath  string   `json:"resume_path"` // 简历本地文件路径（投递时上传）
	Preferences Prefs    `json:"preferences"` // 投递偏好（目标职位 / 地点 / 薪资 / 排除词）
	// ResumeData 简历的**结构化正文**（配套数据 JSON），形状＝模板引擎那份契约：
	// basic / experience / projects / customData / skillContent / selfEvaluationContent
	// （键名逐字取自 internal/template/render.ResumeRenderData 的 json tag，教育经历落在
	// customData 的某一栏——契约里没有专门的学历字段，也不许在这里手抄一份，见 contract.go
	// 「白名单不许手抄」那条）。
	//
	// 存原始字节而不是结构体，两件事是承重的：
	//  1. 渲染侧 render.RenderBytes 吃的正是 JSON 字节，转成结构体再解回来只是多一道会丢字段的来回；
	//  2. 「这份数据有哪些栏目」由**模板引用到什么**决定，这里钉一份结构体就是第二把尺。
	//
	// 与上面那几格平铺字段（name/email/…）的关系：录入表单是唯一的写手，保存那一刻
	// 由 basic 那一栏把平铺字段推出来（见 handler 的 deriveCandidateFlatFields）——
	// 姓名以录入为准，评分与投递读的平铺那几格因此永远不会和简历正文各说一套。
	ResumeData json.RawMessage `json:"resume_data,omitempty"`
	// ResumeTheme 预览与导出这份简历时用哪一套版式：模板库里的 id
	// （出厂那 9 枚交裸名 classic，用户上传的是库内相对路径）。留空按出厂缺省 classic 走。
	ResumeTheme string `json:"resume_theme,omitempty"`
	Status      string `json:"status"` // active / paused / archived
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
	// ColumnErrs 只在读侧存在（`json:"-"`，绝不落库）：档案里某一列的 JSON 坏掉时，这里点名
	// 「哪一列、为什么、因此本轮按什么算」。旧实现把解码错误直接丢掉，坏列读成零值，
	// 分数与闸门都跟着变，而界面上一句病因都没有（口径②）。
	ColumnErrs []string `json:"-"`
}

// Prefs 投递偏好（对齐 career-ops 的 filters.yml / AutoApply 的 search_profiles.yaml）。
type Prefs struct {
	TargetRoles   []string `json:"target_roles"`    // 目标职位名（模糊匹配 JD 标题）
	Locations     []string `json:"locations"`       // 可接受城市
	RemoteOK      bool     `json:"remote_ok"`       // 是否接受远程
	MinSalary     int      `json:"min_salary"`      // 最低年薪（0 = 不限）
	ExcludeWords  []string `json:"exclude_words"`   // 命中即跳过的排除词（签证/驻场/出差等）
	MinScore      float64  `json:"min_score"`       // 评分阈值：>= 才进入自动/半自动投递
	MaxPerCompany int      `json:"max_per_company"` // 每家公司最多投递份数
	// MaxPerRound 一轮最多「决策 + 投递 + 定制」几条职位（0 或负数 = 缺省 20）。
	// 画布上画了 wf_tailor 时，它就是这一轮最多花多少次模型的次数上限；
	// 抓取侧的条数另由 boards.json 每看板的 limit 管，两个旋钮各管一段，别混。
	MaxPerRound int `json:"max_per_round"`
}

// JobPosting 一条招聘信息（对齐 AutoApply 的 job_postings / ApplyPilot 的 jobs）。
type JobPosting struct {
	ID          string `json:"id"`
	Source      string `json:"source"` // 来自哪个适配器（greenhouse / lever / ashby / workday / board ...）
	Company     string `json:"company"`
	Title       string `json:"title"`
	Location    string `json:"location"`
	URL         string `json:"url"`
	Description string `json:"description"` // 全文（用于 keyword similarity）
	SalaryMin   int    `json:"salary_min"`
	SalaryMax   int    `json:"salary_max"`
	// SalaryUnreadable 站点这条**写了**薪资、但我们一个数都没读出来（"Competitive" 之类的文本形状）。
	// 与 SalaryMin/Max 都为 0 的「没披露」刻意分开：评分与闸门把 0 读成「未披露 ⇒ 不扣分、可自动投」，
	// 而写了读不出来时用户的 min_salary 下限压根没被核对过——混在一起就是替他做了他没做的决定。
	// `json:"-"` 且不入库（ap_jobs 没这一列）：它是这一次抓取的形状，下一轮重新抓取时照样能现算出来。
	SalaryUnreadable bool     `json:"-"`
	RequiredSkills   []string `json:"required_skills"` // 解析出的硬性技能
	ApplyURL         string   `json:"apply_url"`       // 投递入口（空 → 质量乘子降权）
	Remote           bool     `json:"remote"`
	PostedAt         int64    `json:"posted_at"`
	Expired          bool     `json:"expired"`
	// ColumnErrs 只在读侧存在（`json:"-"`，绝不落库）：required_skills 列坏掉时点名，
	// 否则这条职位会被当成「没有硬性技能」去评分，分数偏低却看不出原因。
	ColumnErrs []string `json:"-"`
}

// Application 一次投递记录（对齐 career-ops 的 data/applications.md / AutoApply 的 applications）。
//
// 状态机对齐三项目共识——「绝不代投」：submit 永远由人工确认或显式 auto_submit 触发，
// 运行器在 approved → applied 之前都停在 ReviewRequired。
const (
	AppPending    = "pending"     // 已匹配、待审核
	AppApproved   = "approved"    // 审核通过（人工或阈值自动）
	AppApplied    = "applied"     // 已投递
	AppRejected   = "rejected"    // 被拒 / 不合适
	AppStale      = "stale"       // 失效（JD 过期 / 重复）
	AppNeedsHuman = "needs_human" // 需人工介入（反爬 / 登录 / 筛查题）
)

// Application 一条投递记录。
type Application struct {
	ID            string     `json:"id"`
	CandidateID   string     `json:"candidate_id"`
	JobID         string     `json:"job_id"`
	JobSnapshotID string     `json:"job_snapshot_id"` // 钉死材料对应的 JD 版本（设计 §2.3，便于复现为何被筛）
	Score         MatchScore `json:"score"`           // 投递时的评分快照（含明细，便于审计）
	Status        string     `json:"status"`
	Channel       string     `json:"channel"`        // 投递渠道（适配器类型）
	Notes         string     `json:"notes"`          // 决策理由 / 人工备注
	ResumeVersion string     `json:"resume_version"` // 关联的定制简历版本 id（ap_resume_versions.id）
	AppliedAt     int64      `json:"applied_at"`
	CreatedAt     int64      `json:"created_at"`
	// ColumnErrs 只在读侧存在（`json:"-"`，绝不落库）：match_score 快照坏掉时在这里点名，
	// 由审核队列出回包时并进备注。不落库是刻意的——下一轮读还是坏的，落库就会重复追加同一条病因。
	ColumnErrs []string `json:"-"`
}

// ResumeVersion 一次定制生成的简历版本（对齐设计文档 §2.2 resume_version；与 Application 绑定，
// 审计「为何被筛 / 投了什么版本」）。content 为定制后的简历文本（若落地为文件则填 storage_path）。
type ResumeVersion struct {
	ID            string `json:"id"`
	CandidateID   string `json:"candidate_id"`
	Format        string `json:"format"`          // docx / pdf / markdown
	Content       string `json:"content"`         // 定制后的简历文本（可空，取决于落盘策略）
	StoragePath   string `json:"storage_path"`    // 落盘路径（<rootDir>/uploads/up_xxx.<ext>）
	SnapshotOfJob string `json:"snapshot_of_job"` // 由哪条 JD 定制（钉 job_id）
	CreatedAt     int64  `json:"created_at"`
}

// AutoPilotStatus 无任值守运行的一次「批次」状态（对齐 career-ops 的 status-log.tsv 思路）。
type AutoPilotStatus struct {
	Running      bool  `json:"running"`
	LastRunAt    int64 `json:"last_run_at"`
	JobsFetched  int   `json:"jobs_fetched"`
	AppliedCount int   `json:"applied_count"`
	HumanCount   int   `json:"human_count"`
	SkippedCount int   `json:"skipped_count"`
	// RoundCap 本轮生效的条数闸门（档案 max_per_round，未配时为缺省 20；0 = 这一轮没跑过）。
	// 单列一个字段而不是让调用方拿 JobsFetched 去猜：抓取多于闸门时，差额那几条**一条都没被评估**，
	// 摘要必须能说出这件事，否则「本轮新决策 3」会被读成「只有 3 条匹配得上」。
	RoundCap  int   `json:"round_cap"`
	UpdatedAt int64 `json:"updated_at"`
	// ProfileErrs 本轮那份档案的「列病因」（Candidate.ColumnErrs 的副本，空 = 档案全都读得出来）。
	// 单列一个字段：preferences 坏掉时本轮闸门是缺省 20，不是用户配的 max_per_round，
	// 摘要必须能把这句写出来，否则「本轮新决策 N 条」会被读成闸门按用户的数生效。
	ProfileErrs []string `json:"profile_errs"`
	// HistoryErr 本轮那份「跨轮去重 + 每家公司上限」读数的病因（空 = 读得出来）。
	// 非空时本轮一条都不自动投递（全转人工）：摘要必须说出这一点，否则「人工 N」会被读成
	// 模型没把握，而实际是我们不知道这些职位投没投过。
	HistoryErr string `json:"history_err"`
	// Unpersisted 本轮「已经处理过（真发过申请，或已排进审核队列）、但那条投递记录没写进库」的几条，
	// 每条一句：记录 id（状态）：病因。
	// 空 = 本轮没有这一档。它刻意不并进 HistoryErr：那一头是「读不出来，所以本轮不敢自动投」，
	// 这一头是「已经投了却记不住」——库里少那一行，下一轮的去重回问只会说「没投过」，同一个职位于是再投一遍。
	// 摘要必须点名它，否则「投递 N 条」里混着库里查无此条的申请。
	Unpersisted []string `json:"unpersisted"`
	// SourcesIssues 本轮配了、却一条都没接上的看板（逐条一句，空 = 全都接上了）。
	// 与 Cause 的分工：Cause 让整轮跳过，这一格是「接上了一部分」时那几条坏掉的——本轮照跑，
	// 但摘要必须带上：半夜那一轮抓回 5 条，用户第二天读到的不该只是一个「抓取 5」，
	// 那 3 家他配了却从来没被访问过。
	SourcesIssues []string `json:"sources_issues"`
}

// NowMs 统一毫秒时间戳（测试可替换）。
var nowFn = time.Now

func nowMs() int64 { return nowFn().UnixMilli() }
