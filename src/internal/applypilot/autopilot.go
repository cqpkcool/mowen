package applypilot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Repo 持久化接口（由 applypilot.SQLiteRepo / workflow.MemRepo 实现；测试注入内存桩）。
//
// 解耦于具体存储，保证 AutoPilot 在不触数据库时也能被单测（与本项目 SQLite 单连接红线无关，
// 因为调用方负责实现）。读方法（FindApplicationByID / GetJob / GetCandidate）供人工审核闭环
// 「按记录找到职位与候选人 → 真正投递」使用，没有它们审核通过只能改状态、不能发货。
// GetResumeVersion 同理：审核通过时要投的是那条记录钉住的定制简历文件，不是档案原件。
type Repo interface {
	SaveJob(job JobPosting) error
	SaveApplication(app Application) error
	// 下面四支「按 id 取一条」与同接口的 JobCompany / ListApplicationPage 同口径，一律三态：
	//   - (零值, false, nil)：库里确实没有这一行。
	//   - (值, true, nil)：读出来了。
	//   - (零值, false, err)：这一行读不出来（Scan 失败、列里是坏值）。
	// 收成两态就是把「读不出来」说成「不存在」：Approve 会回 404「记录不存在」，
	// 本轮去重会当「这条没投过」而把同一家同一职位投第二遍。
	FindApplication(candidateID, jobID string) (Application, bool, error)
	FindApplicationByID(id string) (Application, bool, error)
	GetJob(id string) (JobPosting, bool, error)
	GetCandidate(id string) (*Candidate, bool, error)
	// ListApplications 全量读投递记录，供本轮跨轮去重与每家公司上限计数。必须带 error：
	// 这条读坏着时每个职位都看着像「没投过」、上限看着像没配，于是同一批职位被投第二遍——
	// 对真实雇主做过两遍的事收不回来。逐行解码失败的坏行也算这条 error 的一部分。
	ListApplications() ([]Application, error)
	SaveCandidate(c *Candidate) error
	SaveResumeVersion(rv ResumeVersion) error
	// GetResumeVersion 三态同上：「库里没有这一版」与「这一版读不出来」不是一回事——
	// 并成两态就是把一次库故障说成「定制简历文件不可用」，人会去翻简历目录而真凶在库里。
	GetResumeVersion(id string) (ResumeVersion, bool, error)
	// ListApplicationPage 按状态过滤 + 分页取投递记录，返回本页（最新在前）与命中总数。
	//
	// statuses 为空 = 不限状态；limit <= 0 = 不分页（全给）；offset 跳过条数。
	// 排序口径写在仓储而不是 handler：两处各排一次迟早分叉，而「最新在前」是审核队列的读法。
	// error 有两种形状，caller 必须分开处理（把两种并成一支，就是拿「读不出来」冒充「没有待办」）：
	//   - (nil, 0, err)：这一页**根本没读出来**。handler 要 500，不许回空列表。
	//   - (若干条, total, err)：**部分读数**——有坏行被跳过，或那句总数查询自己坏了。
	//     已读到的条目正是人要操作的东西，handler 要照常渲染，但 total 不可信、病因要点名。
	ListApplicationPage(statuses []string, limit, offset int) ([]Application, int, error)
}

// 运行期错误（上层据此区分「跳过」与「失败」，不再把并发重叠/未配置源当成正常空跑）。
var (
	ErrAlreadyRunning  = errors.New("上一轮自动投递仍在运行，本轮跳过")
	ErrAppNotFound     = errors.New("投递记录不存在")
	ErrAppState        = errors.New("当前投递状态不允许该操作")
	ErrNothingToSubmit = errors.New("档案里没有可填进表单的字段，也没有可上传的简历文件，不投递空表")
)

// defaultMaxPerRound 档案没写 max_per_round 时一轮最多处理几条职位。
//
// 只写这一处：它同时决定「高分取前几条」和「画了定制节点时最多花几次模型」，
// 抄两份迟早分叉（分叉的症状是档案里改一个数、实际跑的条数是另一个）。
const defaultMaxPerRound = 20

// LLMRunner 可选的定制/撰写引擎（nil = 跳过 LLM 定制，仅记录决策）。
type LLMRunner interface {
	// Tailor 基于 JD 与候选人生成定制简历文本（返回空字符串表示跳过）。
	Tailor(ctx context.Context, c *Candidate, j *JobPosting) (resumeText string, err error)
}

// ResumeRenderer 把 Tailor 产出的简历文本落成可上传的文件（web 层用 docproc 的 Markdown→docx 实现）。
//
// 为什么单列一个接口：投递上传的是**文件**，模型给的是**文本**。没有这一层，「定制简历」
// 就只是库里一条记录，真发出去的仍是档案原件——设计与现场对不上，审计时看不出来。
// 返回空串表示「这份文本没落盘」，调用方必须回退到档案原件并如实记一笔，不许静默。
type ResumeRenderer interface {
	RenderResume(ctx context.Context, c *Candidate, j *JobPosting, markdown string) (path string, err error)
}

// Logger 极简日志接口（对齐 schedule 的 common.LogOf 形态）。
type Logger interface {
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
}

// AutoPilot 无任值守、自我迭代的运行器。
//
// 每跑一轮（Run）：发现职位 → 评分 → 决策 →（通过闸门则）投递 → 记录。多轮之间靠 Repo 去重与累计，
// 天然「自我迭代」：上一轮投过的不再投、状态会随跟进轮次推进（stale/needs_human 会重新评估）。
//
// 并发语义：runMu 是「整轮」互斥（TryLock，重叠的一轮直接返回 ErrAlreadyRunning，不做排队）；
// reviewMu 串行化「会真投递 + 会写整行」的那一段——人工的通过/跳过两侧都拿它（见 Approve/Skip），
// 一轮里的投递+写回也拿它（见 commit），避免同一条记录被人和机器各投一遍、或整行互相覆盖。
type AutoPilot struct {
	registry *Registry
	// boards 每轮现读招聘源（见 BoardSource）；nil 时只用上面那份装配期注册表。
	boards   BoardSource
	browser  BrowserEngine
	strategy Strategy
	repo     Repo
	// repoVolatile 是「记录库没落成持久化」那句病因（空 = 会落盘），由装配层填（见 Deps）。
	// 内存版仓库的每一条读都「成功」，所以口径 A 那条「快照读不出来就转人工」的闸永远不会响——
	// 跨轮去重与每家公司上限对着一份重启即忘的表说话，同一批职位就会被投第二遍（投出去收不回来）。
	repoVolatile string
	llm          LLMRunner
	renderer     ResumeRenderer
	log          Logger
	status       AutoPilotStatus
	mu           sync.Mutex

	runMu    sync.Mutex
	reviewMu sync.Mutex
}

// BoardsRead 一轮开跑前对 boards.json 的一次现读结果。
type BoardsRead struct {
	Registry *Registry
	// Cause 非空 = 这一轮**一个源都没接上**（文件读不出来，或写进去的几条全不认识）。
	// 整轮必须跳过并原样带出这句，不许并入 ErrNoSources 的「未配置任何招聘源」（见 ErrBoardsConfig）。
	Cause string
	// Issues 接上了一部分时，那些没接上的逐条病因：本轮照跑，但摘要与「招聘源」节点窗里那张表的读数都得看得见——
	// 半夜那一轮抓回 5 条时，用户第二天读到的不该只是一个「抓取 5」。
	Issues []string
}

// BoardSource 每轮取一次「当前可用的招聘源 + 接不上的说法」。
//
// 与 CandidateSource 同一条理由：boards.json 是盘上的一个文件，界面上「保存」只改盘、
// 不改内存里那份装配期注册表。旧形状下用户加完看板点「立即运行」照样回「未配置招聘源」，
// 只能重启进程——那格空档会被读成「界面保存没生效」，真凶是快照。
type BoardSource func() BoardsRead

// Deps AutoPilot 依赖装配。
type Deps struct {
	Registry *Registry
	// Boards 每轮现读招聘源；nil 时退回上面那份装配期注册表（单测与不接文件的调用方）。
	Boards   BoardSource
	Browser  BrowserEngine
	Strategy Strategy
	Repo     Repo
	// RepoVolatileCause：Repo 是内存版（建表失败回落）时点名它为什么没落成盘上的。非空即每一轮
	// 的自动提交一律降级成需人工，并把这句病因带进那条记录的备注与本轮摘要——见 AutoPilot.repoVolatile。
	RepoVolatileCause string
	LLM               LLMRunner
	// Renderer 定制简历落盘器：LLM 非空但它为空时，定制文本只入库、投递仍用档案原件（并如实记一笔）。
	Renderer ResumeRenderer
	Log      Logger
}

// New 构造。
func New(d Deps) *AutoPilot {
	b := d.Browser
	if b == nil {
		b = UnavailableBrowser{} // nil 不再假装能投：需要真实投递时必须显式装配浏览器
	}
	log := d.Log
	if log == nil {
		log = discardLogger{}
	}
	return &AutoPilot{
		registry:     d.Registry,
		boards:       d.Boards,
		browser:      b,
		strategy:     d.Strategy,
		repo:         d.Repo,
		repoVolatile: d.RepoVolatileCause,
		llm:          d.LLM,
		renderer:     d.Renderer,
		log:          log,
	}
}

// Run 跑一轮自动投递；返回本轮新产生的投递决策（含已记录的 Application）。
//
// 等价于 RunRound 带 Tailor=true：直接调用者（单测、按需触发）「该定制就定制」。
// 由画布驱动的调用方必须走 RunRound，把「图上有没有 wf_tailor 节点」如实带进来。
func (a *AutoPilot) Run(ctx context.Context, c *Candidate, q Query) ([]Application, error) {
	return a.RunRound(ctx, c, q, RoundOptions{Tailor: true})
}

// RoundOptions 一轮执行的开关。
type RoundOptions struct {
	// Tailor 是否花 token 定制简历；false 时即便装配了 LLM 也整段跳过。
	// 花钱由用户搭的那张图画了哪一步决定，不由「装配时有没有接上模型」决定。
	Tailor bool
}

// RunRound 跑一轮，定制步骤按 opt 开合。
func (a *AutoPilot) RunRound(ctx context.Context, c *Candidate, q Query, opt RoundOptions) ([]Application, error) {
	if c == nil {
		return nil, nil
	}
	// 招聘源每轮现读（接了 Boards 就用现读的，否则退回装配期那份快照）。
	reg, boardsCause, boardsIssues := a.registry, "", []string(nil)
	if a.boards != nil {
		rd := a.boards()
		reg, boardsCause, boardsIssues = rd.Registry, rd.Cause, rd.Issues
	}
	if boardsCause != "" {
		// 「文件在、一条都接不上」必须与「没配」分开说（见 ErrBoardsConfig）。
		// 排在 TryLock 之前：一个源都没接上的一轮不该把状态翻成 running 再翻回来，
		// 也不该占住整轮互斥——与 ErrAlreadyRunning 那条同一形状。
		return nil, fmt.Errorf("%w：%s", ErrBoardsConfig, boardsCause)
	}
	if reg == nil {
		return nil, ErrNoSources
	}
	if !a.runMu.TryLock() {
		a.log.Warnf("[applypilot] 跳过本轮：上一轮仍在运行")
		return nil, ErrAlreadyRunning
	}
	defer a.runMu.Unlock()

	fetched, applied, human, skipped := 0, 0, 0, 0
	// roundCap 本轮实际生效的条数闸门（在下面算出 capped 时同步）。它必须进状态：
	// 摘要要靠它区分「只匹配上 3 条」与「抓到 25 条但闸门只让看前 3 条」，后者那 22 条根本没被评估。
	roundCap := 0
	// historyErr 本轮那份「跨轮去重 + 每家公司上限」读数的病因（空 = 读得出来）。与 roundCap
	// 一样排在收尾的 setStatus 之前声明：状态是在 defer 里一次写全的。
	// 初值取装配层那句「记录库没落成持久化」：内存版的每一条读都成功，下面那道闸因此永远不响，
	// 而真相就是这份快照看不见上一轮——把它当成初值，降级与点名那条通路就一字不改地覆盖这种坏法。
	historyErr := a.repoVolatile
	// unpersisted 本轮那些「已经发出去、记录却没写进库」的条（收尾时一次写进状态）。
	var unpersisted []string
	a.setStatus(func(st *AutoPilotStatus) {
		st.Running = true
		st.UpdatedAt = nowMs()
	})
	defer func() {
		a.setStatus(func(st *AutoPilotStatus) {
			st.Running = false
			st.LastRunAt = nowMs()
			st.JobsFetched = fetched
			st.AppliedCount += applied
			st.HumanCount += human
			st.SkippedCount += skipped
			st.RoundCap = roundCap
			// 本轮这份档案的「列病因」要跟着状态走：摘要只从 Status() 读到它。没有这一行，
			// preferences 坏掉时闸门明明是缺省 20，摘要却会说「闸门来自档案 max_per_round」——那是句谎话。
			// 档案本轮读得出来时这里是空切片，正好把上一轮的病因清掉，不会跨轮残留。
			st.ProfileErrs = append([]string(nil), c.ColumnErrs...)
			// 那份快照的病因同理：本轮全部转人工这件事必须说得出原因，否则用户读成
			// 「模型这一轮没把握」，实际是我们不知道这些职位投没投过。读得出来时回空串，正好清掉。
			st.HistoryErr = historyErr
			// 落不进库的那几条同理跟着状态走：本轮全落库时它是 nil，正好把上一轮的账清掉，不跨轮残留。
			st.Unpersisted = unpersisted
			// 本轮那些「配了但没接上」的看板同理：一条都没配坏时是 nil，正好清掉上一轮的读数。
			st.SourcesIssues = boardsIssues
			st.UpdatedAt = nowMs()
		})
		a.log.Infof("[applypilot] 本轮：抓取 %d / 投递 %d / 人工 %d / 跳过 %d", fetched, applied, human, skipped)
	}()

	if a.repo != nil {
		if err := a.repo.SaveCandidate(c); err != nil {
			a.log.Warnf("[applypilot] 候选人档案写库失败（本轮照跑，重启后档案会退回旧版）：%v", err)
		}
	}
	jobs, err := reg.AutoApplying(ctx, nil, q)
	if err != nil {
		// 有源失败但别家取回了职位：那一份照用，失败原因必须看得见（否则读起来像「今天没职位」）。
		if len(jobs) == 0 {
			return nil, err
		}
		a.log.Warnf("[applypilot] 部分招聘源抓取失败，本轮按已取回的 %d 条继续：%v", len(jobs), err)
	}
	fetched = len(jobs)
	if a.repo != nil {
		for i := range jobs {
			// 职位快照写不进库要点名：审核通过时按 JobID 回捞职位，捞不到就投不出去，
			// 而那时界面只会说「职位缺少投递入口」——原因全指错了地方。
			if err := a.repo.SaveJob(jobs[i]); err != nil {
				a.log.Warnf("[applypilot] 职位快照写库失败（job=%s）：%v", jobs[i].ID, err)
			}
		}
	}

	// 评分 → 排序（Top-N 取前 N 条高分）。
	type scored struct {
		job   JobPosting
		score MatchScore
	}
	var ranked []scored
	for _, j := range jobs {
		ranked = append(ranked, scored{j, ScoreJob(c, &j)})
	}
	sort.SliceStable(ranked, func(i, k int) bool { return ranked[i].score.Final > ranked[k].score.Final })

	// 本轮处理条数上限：高分优先（ranked 已按分数降序），超出的一条都不碰——
	// 每条被碰过的职位都可能换来一次模型调用（画布上有 wf_tailor 时），所以这一格就是 token 支出的闸门。
	// 取值来自档案（与 MinScore / MaxPerCompany 同一配置面），0/负数沿用默认 20：老档案不写它行为逐字不变。
	capped := defaultMaxPerRound
	if c.Preferences.MaxPerRound > 0 {
		capped = c.Preferences.MaxPerRound
	}
	if len(ranked) > capped {
		ranked = ranked[:capped]
	}
	roundCap = capped

	// 候选人档案里的 MinScore 才是用户真正配置的阈值；Strategy 那份是装配默认值。
	strat := a.strategy
	if c.Preferences.MinScore > 0 {
		strat.Threshold = c.Preferences.MinScore
	}

	// 跨轮去重与每家公司上限共用**同一份快照**（原先每条职位各发一次 FindApplication，
	// 而那份读的「没有这条」与「没读出来」在调用点上分不开）。读失败时本轮照跑，但一条都不
	// 自动投递：去重与上限说的都是「我们已经对这家投过什么」，那份知识没了还继续自动投，
	// 就是把同一批职位再投一遍。
	maxPer := c.Preferences.MaxPerCompany
	perCompany := map[string]int{}
	settled := map[string]bool{}
	if a.repo != nil {
		apps, err := a.repo.ListApplications()
		if err != nil {
			historyErr = err.Error()
			a.log.Warnf("[applypilot] 跨轮去重与每家公司上限本轮读不出来，本轮不自动投递：%v", err)
		} else {
			for _, ex := range apps {
				if ex.CandidateID != c.ID {
					continue
				}
				if settledStatus(ex.Status) {
					settled[ex.JobID] = true
				}
				// 每家公司投递上限：跨轮累计（已投/已批/待审都算），而不是只在本轮内数。
				// 计数只问 company 一列（JobCompany）：整行读不出来时旧写法当「职位不在库里」跳过不数，
				// 上限就少计、同一家被投过头——现在把病因并进 historyErr，它会照口径 A 把本轮自动投转成需人工。
				if maxPer > 0 {
					switch ex.Status {
					case AppApplied, AppApproved, AppPending:
						if cr, hasNarrow := a.repo.(interface {
							JobCompany(string) (string, bool, error)
						}); hasNarrow {
							comp, found, cerr := cr.JobCompany(ex.JobID)
							if cerr != nil && historyErr == "" {
								historyErr = "每家公司的投递上限本轮数不准：" + cerr.Error() + "（这一轮不自动提交，转人工）"
							}
							if found && comp != "" {
								perCompany[comp]++
							}
						} else {
							j, found, jerr := a.repo.GetJob(ex.JobID)
							if jerr != nil && historyErr == "" {
								historyErr = "每家公司的投递上限本轮数不准：" + jerr.Error() + "（这一轮不自动提交，转人工）"
							}
							if found && j.Company != "" {
								perCompany[j.Company]++
							}
						}
					}
				}
			}
		}
	}

	var produced []Application
	for i, r := range ranked {
		// 本轮的钟到了就收手：后面那些职位一个都没碰过，硬走一遍只会在审核队列里堆出一串
		// 「context canceled / deadline exceeded」的假失败——那是我们自己的时限，不是站点拒了投递。
		// 整轮被判截断这件事由 workflow.Executor 统一写进运行记录，这里只负责不再制造噪声。
		if ctx.Err() != nil {
			a.log.Warnf("[applypilot] 本轮在 %d/%d 个职位处被时限切断，剩余未处理：%v",
				i, len(ranked), ctx.Err())
			break
		}
		// 去重 + 自我迭代：settledStatus 那几态本轮不再碰；stale/needs_human 下一轮重新评估
		// （对齐本文件顶部注释——一次性判定后再无机会翻盘是 bug）。
		if settled[r.job.ID] {
			continue
		}
		if maxPer > 0 && r.job.Company != "" && perCompany[r.job.Company] >= maxPer {
			continue
		}
		dec := strat.Decide(r.score, r.job, c)
		// 自动投递这道闸门吃的就是「这条以前没投过、这家还没投满」这份知识；快照读不出来时
		// 它并不成立，所以本轮所有 ActAuto 降级为需人工（用户 2026-11-02 裁定：照跑，但转人工并点名）。
		if historyErr != "" && dec.Action == ActAuto {
			dec = Decision{ActHuman, "跨轮去重与每家公司上限本轮读不出来，转人工：" + historyErr}
		}
		app := Application{
			ID:            "app_" + c.ID + "_" + r.job.ID,
			CandidateID:   c.ID,
			JobID:         r.job.ID,
			JobSnapshotID: r.job.ID, // 钉死材料对应的 JD 版本（设计 §2.3，便于复现为何被筛）
			Score:         r.score,
			Channel:       r.job.Source, // 适配器类型（greenhouse/lever/ashby…）比按 URL 反推更准确
			Notes:         dec.Reason,
			CreatedAt:     nowMs(),
		}
		// 定制步骤（设计 §3.2 tailor_resume）：只对值得投的职位（非 skip）跑，且排在投递**之前**——
		// 先投再定制，库里就存了一份从没被上传过的「定制简历」，审计看到的是有、现场用的是旧。
		// LLM 为 nil（缺省装配）或 opt.Tailor=false（画布上没有 wf_tailor）时整段跳过，行为逐字一致。
		resumePath := c.ResumePath
		if dec.Action != ActSkip && opt.Tailor && a.llm != nil {
			rt, terr := a.llm.Tailor(ctx, c, &r.job)
			switch {
			case terr != nil:
				// 定制失败不拦投递：档案原件照样能投，但这条记录必须点名为什么这一份不是定制的。
				a.log.Warnf("[applypilot] 简历定制失败（job=%s）：%v", r.job.ID, terr)
				app.Notes = appendNote(app.Notes, "简历定制未成功，本次上传档案原件："+terr.Error())
			case strings.TrimSpace(rt) != "":
				rv := ResumeVersion{
					ID:            "rv_" + c.ID + "_" + r.job.ID + "_" + strconv.FormatInt(nowMs(), 10),
					CandidateID:   c.ID,
					Format:        "markdown",
					Content:       strings.TrimSpace(rt),
					SnapshotOfJob: r.job.ID,
					CreatedAt:     nowMs(),
				}
				if a.renderer != nil {
					p, rerr := a.renderer.RenderResume(ctx, c, &r.job, rt)
					switch {
					case rerr != nil:
						a.log.Warnf("[applypilot] 定制简历落盘失败（rv=%s）：%v", rv.ID, rerr)
						app.Notes = appendNote(app.Notes, "定制简历落盘失败，本次上传档案原件："+rerr.Error())
					case strings.TrimSpace(p) != "":
						rv.StoragePath = p
						rv.Format = strings.TrimPrefix(strings.ToLower(filepath.Ext(p)), ".")
						resumePath = p
					}
				}
				if a.repo != nil {
					// 定制稿没进库也要看得见：app.ResumeVersion 已经指向这个 ID，
					// 库里少这一行时审核面板的「查看这一份简历」只会说找不到，而不会说写库失败过。
					if rerr := a.repo.SaveResumeVersion(rv); rerr != nil {
						a.log.Warnf("[applypilot] 定制简历记录写库失败（rv=%s）：%v", rv.ID, rerr)
						app.Notes = appendNote(app.Notes, "定制简历记录未入库："+rerr.Error())
					}
				}
				app.ResumeVersion = rv.ID
				if rv.StoragePath != "" {
					app.Notes = appendNote(app.Notes, "已生成定制简历并投递这一份("+rv.ID+")")
				} else {
					app.Notes = appendNote(app.Notes, "已生成定制简历("+rv.ID+")")
				}
			}
		}
		outcome, serr := a.commit(ctx, r.job, c, &app, dec, resumePath)
		if serr != nil {
			a.log.Warnf("[applypilot] 记录写库失败（app=%s）：%v", app.ID, serr)
			// 记录没进库，这一条的落账就不成立：摘要那四档是从本轮产出的记录现数的，把它算进去就是
			// 「投递 N 条」里混着库里查无此条的申请，而下一轮的去重回问对着那张空表会说「没投过」。
			// 所以不进 produced（四档与「本轮新决策」都数不到它），病名单独并进状态里点名。
			unpersisted = append(unpersisted, app.ID+"（"+app.Status+"）："+serr.Error())
			// 每家公司上限照旧吃掉这一格：申请真的发出去了（浏览器已经点过提交），少计就会在同一家再投一条。
			if maxPer > 0 && dec.Action != ActSkip && r.job.Company != "" {
				perCompany[r.job.Company]++
			}
			continue
		}
		switch outcome {
		case outcomeDropped:
			// 临界区内回问出这条已被人处理过：本轮既不投也不写，人工的决定优先。
			continue
		case outcomeApplied:
			applied++
		case outcomeHuman:
			human++
		case outcomeSkipped:
			skipped++
		}
		if maxPer > 0 && dec.Action != ActSkip && r.job.Company != "" {
			perCompany[r.job.Company]++
		}
		produced = append(produced, app)
	}
	return produced, nil
}

// commitOutcome 一条职位在本轮的落账结果（决定那四个计数往哪加、以及要不要写库）。
const (
	outcomeApplied = "applied"
	outcomeHuman   = "human"
	outcomeSkipped = "skipped"
	outcomeDropped = "dropped" // 已被人处理过：本轮不动这条记录
)

// commit 落一条本轮决定：定状态 →（该自动投的）真投 → 写回整行，整段与人工审核动作互斥。
//
// 锁为什么要盖住「投递 + 写回」而不只是写库那一句：一轮在「读出旧行」与「写回整行」之间隔着
// 几十秒（模型定制 + 驱动浏览器），这期间人可以点通过/跳过。不互斥就同时坏三件事——
//  1. 整行被本轮这份旧副本覆盖，刚点下的决定抹掉；
//  2. 人已经批过的那条又被投一遍（同一个职位两次真申请，雇主那边收到两份）；
//  3. 两次投递共用同一个 PlaywrightDriver 会话：后一次 Open 会清掉前一次排好的动作，
//     脚本把两个职位的字段混着填进同一张表单，两边都记成 applied。
//
// 锁内先回问一次状态：settledStatus（含人工跳过的 rejected）本轮就不写。
// 写库失败不许吞：投出去的那一份只有落在库里才不会在下一轮重投，丢记录等于重复申请。
func (a *AutoPilot) commit(ctx context.Context, job JobPosting, c *Candidate, app *Application, dec Decision, resumePath string) (string, error) {
	dedupeErr := ""
	if a.repo != nil {
		a.reviewMu.Lock()
		defer a.reviewMu.Unlock()
		ex, exists, ferr := a.repo.FindApplication(c.ID, job.ID)
		if ferr != nil {
			dedupeErr = ferr.Error()
		} else if exists && settledStatus(ex.Status) {
			return outcomeDropped, nil
		}
	}
	outcome := outcomeSkipped
	switch dec.Action {
	case ActReview:
		app.Status = AppPending
		outcome = outcomeHuman
	case ActSkip:
		app.Status = AppStale
	case ActAuto:
		if dedupeErr != "" {
			// 锁内那句回问读不出来 = 「这条以前没投过」这个前提本轮不成立（口径 A）：
			// 照投就是可能给同一家发第二份申请，而降级必须留在队列里看得见、写得回库。
			app.Status = AppNeedsHuman
			app.Notes = appendNote(app.Notes, "跨轮去重记录读不出来，本次不自动投递："+dedupeErr)
			outcome = outcomeHuman
			break
		}
		app.Status = AppApproved
		// 真正投递：用浏览器引擎（桩或 Playwright），上传的是上面那一份（定制成功则取定制件）。
		if err := a.deliver(ctx, job, c, app, resumePath); err == nil {
			app.Status = AppApplied
			app.AppliedAt = nowMs()
			outcome = outcomeApplied
		} else {
			app.Status = AppNeedsHuman
			app.Notes = "投递失败转人工：" + err.Error()
			outcome = outcomeHuman
		}
	default: // ActHuman
		app.Status = AppNeedsHuman
		outcome = outcomeHuman
	}
	if a.repo == nil {
		return outcome, nil
	}
	if err := a.repo.SaveApplication(*app); err != nil {
		app.Notes = appendNote(app.Notes, "投递记录写库失败，下一轮会重新评估这一条："+err.Error())
		return outcome, err
	}
	return outcome, nil
}

// settledStatus 这一条本轮不用再动：已投递 / 已批准待投 / 还在审核队列 / 人已明确跳过。
//
// rejected 必须在内——它是人点「跳过」留下的唯一痕迹。把它当成可重跑，下一轮就重新评分再决策：
// 开着自动投等于对同一个职位发第二份申请，开着审核等于把跳过按钮变成一次临时隐藏
// （记录带着新的 created_at 回到队列顶上，看起来像刚冒出来的新活儿）。
// stale（分数不够被自动跳过）与 needs_human（投递失败转人工）刻意不在内：它们要重评估。
func settledStatus(s string) bool {
	switch s {
	case AppApplied, AppApproved, AppPending, AppRejected:
		return true
	}
	return false
}

// Approve 人工确认一条待审/需人工的投递：真正执行投递，成功转 applied，失败留在 needs_human。
//
// 这是「绝不代投」闭环的最后一段：没有它，pending 记录只能躺在库里，人工审核在产品里并不存在。
func (a *AutoPilot) Approve(ctx context.Context, appID string) (Application, error) {
	if a.repo == nil {
		return Application{}, ErrAppNotFound
	}
	a.reviewMu.Lock()
	defer a.reviewMu.Unlock()
	app, found, ferr := a.repo.FindApplicationByID(appID)
	if ferr != nil {
		// 「这一条读不出来」不是「这条不存在」：回 ErrAppNotFound 会被 handler 映射成 404，
		// 而人要的是「这一条现在点不动，因为库里读不出它」——那是 500，重试或核对库。
		return Application{}, errors.New("投递记录读不出来，这一条点不动：" + ferr.Error())
	}
	if !found {
		return Application{}, ErrAppNotFound
	}
	switch app.Status {
	case AppPending, AppNeedsHuman, AppApproved:
	default:
		return app, ErrAppState
	}
	job, found, jerr := a.repo.GetJob(app.JobID)
	if jerr != nil {
		// 职位那一行读不出来：说成「快照不在库里」会把「重试可能好」误导成「这条记录是旧的」。
		return app, errors.New("职位快照读不出来（" + jerr.Error() + "），无法投递——这不是「库里没有这条职位」，重试或需人工核对")
	}
	if !found {
		// 职位快照压根不在库里（抓取那轮写库失败过）——这与「快照在、但站点没给入口」是两回事：
		// 前者下一轮重新抓到就能投，后者要人去找申请地址。说成同一句话会把前者误导成「这站点不行」。
		return app, errors.New("职位快照不在库里（这一条是旧记录，或当时写库失败），无法投递")
	}
	if job.ApplyURL == "" {
		return app, errors.New("职位缺少投递入口，无法投递")
	}
	c, found, cerr := a.repo.GetCandidate(app.CandidateID)
	if cerr != nil {
		// 同上：档案读不出来时姓名/邮箱本身不可信，硬填表单就是把空字段发给雇主。
		return app, errors.New("候选人档案读不出来（" + cerr.Error() + "），无法投递——这不是「档案不存在」")
	}
	if !found || c == nil {
		return app, errors.New("候选人档案不存在，无法投递")
	}
	// 审核通过这一趟上传哪一份必须写进备注：定制件与档案原件是两份不同的材料，
	// 「按定制版本投递」被悄悄降级成「按原件投递」在库里看不出来。
	resumePath, rvWhy := a.resumePath(app.ResumeVersion, c)
	if app.ResumeVersion != "" {
		// 回退原因（库坏了 / 库里没这版 / 没落盘 / 文件被清走是四件事）由 resumePath 点名，
		// 这里照原样写进备注——把四种并成一句「文件不可用」就是在替库故障编理由。
		if rvWhy == "" {
			app.Notes = appendNote(app.Notes, "上传定制简历 "+app.ResumeVersion)
		} else {
			app.Notes = appendNote(app.Notes, rvWhy)
		}
	}
	if err := a.deliver(ctx, job, c, &app, resumePath); err != nil {
		app.Status = AppNeedsHuman
		app.Notes = appendNote(app.Notes, "人工确认后投递失败："+err.Error())
		// 连「失败转人工」这个状态都写不回库，就必须一起说：否则队列里它还是 pending，
		// 人会以为刚才那一下没发生，再点一次——这一家就被投了两遍。
		if serr := a.repo.SaveApplication(app); serr != nil {
			a.log.Warnf("[applypilot] 失败状态写回失败（app=%s）：%v", app.ID, serr)
			return app, errors.New(err.Error() + "；而且失败状态也没写回库：" + serr.Error())
		}
		return app, err
	}
	now := nowMs()
	app.Status = AppApplied
	app.AppliedAt = now
	app.Notes = appendNote(app.Notes, "人工确认已投递")
	if err := a.repo.SaveApplication(app); err != nil {
		a.log.Warnf("[applypilot] 已投递但记录写回失败（app=%s）：%v", app.ID, err)
		return app, errors.New("投递已经发出，但这条记录没写回库（" + err.Error() +
			"）——请勿重复点击，需人工核对这一家是否收到")
	}
	a.setStatus(func(st *AutoPilotStatus) {
		st.AppliedCount++
		st.UpdatedAt = now
	})
	return app, nil
}

// Skip 人工跳过一条记录（不投递，转 rejected）。
func (a *AutoPilot) Skip(appID string) (Application, error) {
	if a.repo == nil {
		return Application{}, ErrAppNotFound
	}
	a.reviewMu.Lock()
	defer a.reviewMu.Unlock()
	app, found, ferr := a.repo.FindApplicationByID(appID)
	if ferr != nil {
		// 「这一条读不出来」不是「这条不存在」：回 ErrAppNotFound 会被 handler 映射成 404，
		// 而人要的是「这一条现在点不动，因为库里读不出它」——那是 500，重试或核对库。
		// 跳过这一下同样要落到库里才作数，所以点不动就是点不动，不许当成「没有这条待办」。
		return Application{}, errors.New("投递记录读不出来，这一条跳不动：" + ferr.Error())
	}
	if !found {
		return Application{}, ErrAppNotFound
	}
	switch app.Status {
	case AppPending, AppNeedsHuman, AppApproved:
	default:
		return app, ErrAppState
	}
	app.Status = AppRejected
	app.Notes = appendNote(app.Notes, "人工跳过")
	if err := a.repo.SaveApplication(app); err != nil {
		return app, err
	}
	return app, nil
}

// resumePath 定这一趟上传哪一份简历，并带回「为什么不是定制件」那一句（空串 = 用的就是钉住的那份）。
//
// 五种回退必须分头说：定制记录读不出来（库故障，重试可能好）／库里没有这一版（当时写库失败）／
// 这一版没落盘（渲染器没给路径）／文件已被清走（盘上确实没有）／文件读不到（Stat 自己坏了：
// 名字非法、没权限、IO 故障——东西在，是我们看不见）。并成一句「文件不可用」就是把库故障
// 伪装成材料问题（裁定③：批准轮用记录钉住的那份，文件没了才回退原件并说明）。
func (a *AutoPilot) resumePath(rvID string, c *Candidate) (string, string) {
	if rvID == "" {
		return c.ResumePath, ""
	}
	if a.repo == nil {
		a.log.Warnf("[applypilot] 未装配投递记录库，取不到定制简历（rv=%s），回退档案原件", rvID)
		return c.ResumePath, "未装配投递记录库，取不到定制简历，本次上传档案原件"
	}
	rv, ok, err := a.repo.GetResumeVersion(rvID)
	if err != nil {
		a.log.Warnf("[applypilot] 定制简历记录读不出来（rv=%s）：%v", rvID, err)
		return c.ResumePath, "定制简历记录读不出来（" + err.Error() + "），本次上传档案原件——这不是「文件被删了」"
	}
	if !ok {
		a.log.Warnf("[applypilot] 库里没有这一版定制简历（rv=%s），回退档案原件", rvID)
		return c.ResumePath, "库里没有这一版定制简历（" + rvID + "，当时可能没写进库），本次上传档案原件"
	}
	if strings.TrimSpace(rv.StoragePath) == "" {
		a.log.Warnf("[applypilot] 定制简历无落盘文件（rv=%s），回退档案原件", rvID)
		return c.ResumePath, "定制简历没有落盘文件（" + rvID + "），本次上传档案原件"
	}
	if _, err := os.Stat(rv.StoragePath); err != nil {
		if os.IsNotExist(err) {
			a.log.Warnf("[applypilot] 定制简历文件已不存在（rv=%s, path=%s）", rvID, rv.StoragePath)
			return c.ResumePath, "定制简历文件已不存在（" + rv.StoragePath + "），本次上传档案原件"
		}
		// Stat 失败还可能是名字非法／没权限／IO 坏了——那一刻文件很可能在盘上好好待着。
		// 说成「已被清走」会把人支去重传原件，而该查的是这一条路径为什么读不到（五档点名的最后一刀）。
		a.log.Warnf("[applypilot] 定制简历文件读不到（rv=%s, path=%s）：%v", rvID, rv.StoragePath, err)
		return c.ResumePath, "定制简历文件读不到（" + rv.StoragePath + "：" + err.Error() +
			"），本次上传档案原件——这不是「文件被删了」"
	}
	return rv.StoragePath, ""
}

// deliver 真正执行一次投递，三档优先级（对齐 AutoApply 的 adapter-first、browser-fallback）：
//
//  1. 站点适配器自带真实投递实现（注入了 submit 闭包）→ 交给它，各家自己最了解自己的表单；
//  2. 计划标了 Manual（Workday 那类多步向导/登录墙）→ 如实转人工，绝不在半路上抛「找不到控件」冒充投递失败；
//  3. 其余按该家 ATS 的表单计划驱动浏览器：逐格选择器填充 → 上传简历 → 按计划提交并校验成功确认。
//
// resumePath 由调用方定（Run 用本轮定制件、Approve 用记录钉住的版本），这里只负责「有就传、没有就不传」。
//
// 旧实现只有一条 generic FillForm({"name","email","phone","resume"})：Greenhouse 的字段是
// first_name/last_name，Ashby 带 _systemfield_ 前缀，Lever 用 name= 而不是 id= —— generic 那一份
// 在任何一家主流 ATS 上都会「一格没填成、按钮照点、页面照回」，把空申请表记成 applied。
func (a *AutoPilot) deliver(ctx context.Context, job JobPosting, c *Candidate, app *Application, resumePath string) error {
	plan := PlanFor(job)
	if a.registry != nil {
		if ad, ok := a.registry.Get(plan.Source); ok && hasSubmit(ad) {
			return ad.Apply(ctx, job, *app, resumePath)
		}
	}
	if plan.Manual {
		return ErrManualApplyRequired
	}
	if err := a.browser.Open(ctx, job.ApplyURL); err != nil {
		return err
	}
	filled, uploaded := 0, false
	for _, f := range plan.Fields {
		v := f.Value(c)
		if v == "" {
			continue // 档案里这格没填：跳过这一格，而不是拿空串去撞必填项
		}
		if err := a.browser.FillSelector(ctx, f.Selector, v); err != nil {
			return err
		}
		filled++
	}
	if plan.Upload != "" && resumePath != "" {
		if err := a.browser.UploadFile(ctx, plan.Upload, resumePath); err != nil {
			return err
		}
		uploaded = true
	}
	// 一格没填、简历也没得传时不许点提交：成功确认只是「点完之后的页面里出现那句文案」，
	// 而 thank you / submitted 这类字样在一张空申请表上本来就印着——空表照样能换到一个 applied，
	// 库里记了一条投递、雇主那边什么都没收到。这一条得由我们判，不能指望页面。
	if filled == 0 && !uploaded {
		return ErrNothingToSubmit
	}
	return a.browser.SubmitPlan(ctx, plan.Submit, plan.Success)
}

// ApplicationsPage 按状态过滤 + 分页取投递记录，回本页（最新在前）、命中总数与读数错误。
//
// 无仓储回 (nil, 0, nil)（那是「这套装配没有队列」，handler 另有 503 一支）；仓储报错时**原样上交**，
// 不许在这里换成空列表——「没有待办」与「队列没读出来」是两个读法。
//
// 全量读法（repo.ListApplications）只留给引擎内部的跨轮去重与公司上限计数：
// 审核队列要的是「这一页 + 一共几条」，库里躺着几千条历史记录时，全量读法会把每次刷新变成一次全表搬运。
func (a *AutoPilot) ApplicationsPage(statuses []string, limit, offset int) ([]Application, int, error) {
	if a.repo == nil {
		return nil, 0, nil
	}
	return a.repo.ListApplicationPage(statuses, limit, offset)
}

// Job 按 id 取职位快照（审核队列要展示公司 / 标题 / 投递入口）。
// 三态透传仓储：库里没这一行 → (零值,false,nil)；这一行读不出来 → (零值,false,err)。
func (a *AutoPilot) Job(id string) (JobPosting, bool, error) {
	if a.repo == nil {
		return JobPosting{}, false, nil
	}
	return a.repo.GetJob(id)
}

// TailorReady 是否真的能定制简历（装配了 LLMRunner）。
//
// 调用方（工作流 runner）拿它在摘要里说清「画布画了定制这一步，但这台机器还没接模型」，
// 而不是让人看见「定制 0」自己去猜是失败还是没配。
func (a *AutoPilot) TailorReady() bool {
	return a.llm != nil
}

// Status 返回最近一次运行状态快照。
func (a *AutoPilot) Status() AutoPilotStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.status
}

// setStatus 带锁改状态（运行期与审核期都会更新累计计数）。
func (a *AutoPilot) setStatus(fn func(*AutoPilotStatus)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	fn(&a.status)
}

// appendNote 追加审计备注（分号分隔；空串不留下前导分号）。
func appendNote(base, add string) string {
	if base == "" {
		return add
	}
	return base + "；" + add
}

// discardLogger 丢弃日志（默认）。
type discardLogger struct{}

func (discardLogger) Infof(string, ...any) {}
func (discardLogger) Warnf(string, ...any) {}
