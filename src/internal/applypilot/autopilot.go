package applypilot

import (
	"context"
	"sort"
	"strconv"
	"sync"
)

// Repo 持久化接口（由 workflow 模块用 SQLite 实现；测试注入内存桩）。
//
// 解耦于具体存储，保证 AutoPilot 在不触数据库时也能被单测（与本项目 SQLite 单连接红线无关，
// 因为调用方负责实现）。
type Repo interface {
	SaveJob(job JobPosting) error
	SaveApplication(app Application) error
	FindApplication(candidateID, jobID string) (Application, bool)
	ListApplications() []Application
	SaveCandidate(c *Candidate) error
	SaveResumeVersion(rv ResumeVersion) error
}

// LLMRunner 可选的定制/撰写引擎（nil = 跳过 LLM 定制，仅记录决策）。
type LLMRunner interface {
	// Tailor 基于 JD 与候选人生成定制简历文本（返回空字符串表示跳过）。
	Tailor(ctx context.Context, c *Candidate, j *JobPosting) (resumeText string, err error)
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
type AutoPilot struct {
	registry *Registry
	browser  BrowserEngine
	strategy Strategy
	repo     Repo
	llm      LLMRunner
	log      Logger
	status   AutoPilotStatus
	mu       sync.Mutex
}

// Deps AutoPilot 依赖装配。
type Deps struct {
	Registry *Registry
	Browser  BrowserEngine
	Strategy Strategy
	Repo     Repo
	LLM      LLMRunner
	Log      Logger
}

// New 构造。
func New(d Deps) *AutoPilot {
	b := d.Browser
	if b == nil {
		b = StubBrowser{}
	}
	log := d.Log
	if log == nil {
		log = discardLogger{}
	}
	return &AutoPilot{
		registry: d.Registry,
		browser:  b,
		strategy: d.Strategy,
		repo:     d.Repo,
		llm:      d.LLM,
		log:      log,
	}
}

// Run 跑一轮自动投递；返回本轮新产生的投递决策（含已记录的 Application）。
func (a *AutoPilot) Run(ctx context.Context, c *Candidate, q Query) ([]Application, error) {
	if c == nil {
		return nil, nil
	}
	if a.repo != nil {
		_ = a.repo.SaveCandidate(c)
	}
	jobs, err := a.registry.AutoApplying(ctx, nil, q)
	if err != nil {
		return nil, err
	}
	if a.repo != nil {
		for i := range jobs {
			_ = a.repo.SaveJob(jobs[i])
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

	const topN = 20
	if len(ranked) > topN {
		ranked = ranked[:topN]
	}

	var produced []Application
	applied, human, skipped := 0, 0, 0
	for _, r := range ranked {
		// 去重 + 自我迭代：终态（已投递/已审批/待审核）不重复处理；stale/needs_human 下一轮重新评估
		// （对齐本文件顶部注释的「stale/needs_human 会重新评估」——一次性判定后再无机会翻盘是 bug）。
		if a.repo != nil {
			if ex, exists := a.repo.FindApplication(c.ID, r.job.ID); exists {
				switch ex.Status {
				case AppApplied, AppApproved, AppPending:
					continue
				}
			}
		}
		dec := a.strategy.Decide(r.score, r.job, c)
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
		switch dec.Action {
		case ActReview:
			app.Status = AppPending
			human++
		case ActSkip:
			app.Status = AppStale
			skipped++
		case ActAuto:
			app.Status = AppApproved
			// 真正投递：用浏览器引擎（桩或 Playwright）。
			if err := a.deliver(ctx, r.job, c, &app); err == nil {
				app.Status = AppApplied
				app.AppliedAt = nowMs()
				applied++
			} else {
				app.Status = AppNeedsHuman
				app.Notes = "投递失败转人工：" + err.Error()
				human++
			}
		default: // ActHuman
			app.Status = AppNeedsHuman
			human++
		}
		// 定制步骤（设计 §3.2 tailor_resume）：仅对值得投的职位（非 skip）在 LLMRunner 非空时生成定制简历，
		// 落 ap_resume_versions 并在 Application 上钉版本号；LLM 为 nil（v1 默认）时整体跳过，行为不变。
		if dec.Action != ActSkip && a.llm != nil {
			if rt, terr := a.llm.Tailor(ctx, c, &r.job); terr == nil && rt != "" {
				rv := ResumeVersion{
					ID:            "rv_" + c.ID + "_" + r.job.ID + "_" + strconv.FormatInt(nowMs(), 10),
					CandidateID:   c.ID,
					Format:        "markdown",
					Content:       rt,
					SnapshotOfJob: r.job.ID,
					CreatedAt:     nowMs(),
				}
				if a.repo != nil {
					_ = a.repo.SaveResumeVersion(rv)
				}
				app.ResumeVersion = rv.ID
				if app.Notes != "" {
					app.Notes += "；"
				}
				app.Notes += "已生成定制简历(" + rv.ID + ")"
			}
		}
		if a.repo != nil {
			_ = a.repo.SaveApplication(app)
		}
		produced = append(produced, app)
	}

	a.mu.Lock()
	a.status.Running = false
	a.status.LastRunAt = nowMs()
	a.status.JobsFetched = len(jobs)
	a.status.AppliedCount += applied
	a.status.HumanCount += human
	a.status.SkippedCount += skipped
	a.status.UpdatedAt = nowMs()
	a.mu.Unlock()
	a.log.Infof("[applypilot] 本轮：抓取 %d / 投递 %d / 人工 %d / 跳过 %d", len(jobs), applied, human, skipped)
	return produced, nil
}

// deliver 真正执行一次投递（打开页 → 上传简历 → 提交）。
func (a *AutoPilot) deliver(ctx context.Context, job JobPosting, c *Candidate, app *Application) error {
	if err := a.browser.Open(ctx, job.ApplyURL); err != nil {
		return err
	}
	fields := map[string]string{
		"name":     c.Name,
		"email":    c.Email,
		"phone":    c.Phone,
		"resume":   c.Title,
	}
	if err := a.browser.FillForm(ctx, fields); err != nil {
		return err
	}
	if c.ResumePath != "" {
		if err := a.browser.UploadFile(ctx, "input[type=file]", c.ResumePath); err != nil {
			return err
		}
	}
	return a.browser.Submit(ctx)
}

// Status 返回最近一次运行状态快照。
func (a *AutoPilot) Status() AutoPilotStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.status
}

// discardLogger 丢弃日志（默认）。
type discardLogger struct{}

func (discardLogger) Infof(string, ...any) {}
func (discardLogger) Warnf(string, ...any) {}
