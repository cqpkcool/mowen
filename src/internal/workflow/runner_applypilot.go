package workflow

import (
	"context"
	"strings"
	"sync"

	"github.com/mowen/mowen-go/src/internal/applypilot"
)

// applyStageTypes 属于「自动投简历」工具链的节点类型。工作流画布只要出现其中之一，
// 即视为投递工作流，交给 applypilot.AutoPilot 真正跑一轮。
//
// 注意：默认工作流的「执行工具」节点类型是 wf_discover（与自动投简历共用同一入口语义），
// 但它不同时具备下列更具体的节点，因此不会被误判为投递工作流——投递工作流必须至少包含
// match/tailor/review/apply/followup 之一。
var applyStageTypes = map[string]bool{
	NodeMatch:    true,
	NodeTailor:   true,
	NodeReview:   true,
	NodeApply:    true,
	NodeFollowUp: true,
}

// ApplyPilotRunner 把 applypilot 引擎接到 workflow.Executor：按画布语义驱动对应子 Agent。
//
// 两条路径：
//   - 投递工作流（含 match/tailor/review/apply/followup 之一）：调用 applypilot.AutoPilot.Run 真正跑
//     一轮「发现 → 评分 → 决策 →（闸口通过才）投递 → 记录」，全程受「绝不代投」策略约束。
//   - 通用工作流（默认工作流 / 用户自建骨架）：做一次轻量图遍历并汇总，不触外部副作用。
type ApplyPilotRunner struct {
	ap        *applypilot.AutoPilot
	candidate *applypilot.Candidate
	query     applypilot.Query
	log       runnerLog
}

// ApplyPilotRunnerDeps 装配依赖。
type ApplyPilotRunnerDeps struct {
	AutoPilot *applypilot.AutoPilot
	Candidate *applypilot.Candidate
	Query     applypilot.Query
	Log       runnerLog
}

// NewApplyPilotRunner 构造。
func NewApplyPilotRunner(d ApplyPilotRunnerDeps) *ApplyPilotRunner {
	return &ApplyPilotRunner{ap: d.AutoPilot, candidate: d.Candidate, query: d.Query, log: d.Log}
}

// runnerLog 极简日志（形态对齐 applypilot.Logger / schedule 的 common.LogOf）。
type runnerLog interface {
	Infof(format string, args ...any)
	Warnf(format string, args ...any)
}

// RunWorkflow 实现 workflow.Runner 接口。
func (r *ApplyPilotRunner) RunWorkflow(ctx context.Context, wf *Workflow, reason string) (string, string) {
	if r.isApplyWorkflow(wf) {
		return r.runApply(ctx, wf, reason)
	}
	return r.runGeneric(wf)
}

// isApplyWorkflow 是否包含自动投递工具链节点。
func (r *ApplyPilotRunner) isApplyWorkflow(wf *Workflow) bool {
	for _, n := range wf.Graph.Nodes {
		if applyStageTypes[n.Type] {
			return true
		}
	}
	return false
}

// runApply 真正跑一轮自动投递（无任值守核心）。
func (r *ApplyPilotRunner) runApply(ctx context.Context, wf *Workflow, reason string) (string, string) {
	if r.ap == nil {
		return RunSkipped, "执行体未装配，跳过"
	}
	if r.candidate == nil {
		return RunOK, "无候选人配置，跳过本轮（请在 <rootDir>/applypilot/candidate.json 配置 AI 求职员工档案）"
	}
	apps, err := r.ap.Run(ctx, r.candidate, r.query)
	if err != nil {
		return RunFailed, "自动投递执行失败：" + err.Error()
	}
	st := r.ap.Status()
	summary := buildApplySummary(wf.Name, st, len(apps))
	r.log.Infof("[workflow] 工作流「%s」自动投递完成：%s", wf.Name, summary)
	return RunOK, summary
}

// buildApplySummary 把一轮执行结果汇总成可人读摘要。
func buildApplySummary(name string, st applypilot.AutoPilotStatus, produced int) string {
	return "自动投递「" + name + "」：抓取 " + itoa(st.JobsFetched) +
		" / 投递 " + itoa(st.AppliedCount) +
		" / 人工 " + itoa(st.HumanCount) +
		" / 跳过 " + itoa(st.SkippedCount) +
		"（本轮新决策 " + itoa(produced) + " 条）"
}

// runGeneric 通用工作流：轻量图遍历汇总，不触外部副作用。
func (r *ApplyPilotRunner) runGeneric(wf *Workflow) (string, string) {
	counts := map[string]int{}
	order := []string{NodeStart, NodeModel, NodeClassify, NodeDiscover, NodeMatch, NodeTailor, NodeReview, NodeApply, NodeFollowUp, NodeEnd}
	for _, n := range wf.Graph.Nodes {
		counts[n.Type]++
	}
	var parts []string
	for _, t := range order {
		if c := counts[t]; c > 0 {
			parts = append(parts, t+"×"+itoa(c))
		}
	}
	summary := "通用工作流「" + wf.Name + "」模拟执行 " + itoa(len(wf.Graph.Nodes)) +
		" 个节点（" + strings.Join(parts, " ") + "）"
	return RunOK, summary
}

// itoa 整数转十进制字符串（避免为这点小事引入 strconv 语义差异，与 applypilot 保持一致）。
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var buf [12]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// ───────────────────────── applypilot.Repo 实现（v1：内存版） ─────────────────────────
//
// 注意：本仓储仅进程内有效，服务重启后历史清空。设计文档 §2 给出的是 SQLite 持久化方案
// （applicant_profile / job / application 等表，与 workflow 同库），作为后续落地项——届时把
// 本 MemRepo 换成基于 *sql.DB 的实现即可，applypilot 包无需改动（依赖倒置在接口上）。

// MemRepo 内存版 applypilot.Repo（v1 默认；跨进程重启不保留）。
type MemRepo struct {
	mu    sync.Mutex
	cands map[string]*applypilot.Candidate
	jobs  map[string]applypilot.JobPosting
	apps  map[string]applypilot.Application
	rvs   map[string]applypilot.ResumeVersion
}

// NewMemRepo 构造。
func NewMemRepo() *MemRepo {
	return &MemRepo{
		cands: map[string]*applypilot.Candidate{},
		jobs:  map[string]applypilot.JobPosting{},
		apps:  map[string]applypilot.Application{},
		rvs:   map[string]applypilot.ResumeVersion{},
	}
}

func (m *MemRepo) SaveCandidate(c *applypilot.Candidate) error {
	if c == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *c
	m.cands[c.ID] = &cp
	return nil
}

func (m *MemRepo) SaveJob(j applypilot.JobPosting) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.jobs[j.ID] = j
	return nil
}

func (m *MemRepo) SaveApplication(a applypilot.Application) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.apps[a.ID] = a
	return nil
}

func (m *MemRepo) FindApplication(cid, jid string) (applypilot.Application, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, a := range m.apps {
		if a.CandidateID == cid && a.JobID == jid {
			return a, true
		}
	}
	return applypilot.Application{}, false
}

func (m *MemRepo) ListApplications() []applypilot.Application {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]applypilot.Application, 0, len(m.apps))
	for _, a := range m.apps {
		out = append(out, a)
	}
	return out
}

func (m *MemRepo) SaveResumeVersion(rv applypilot.ResumeVersion) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rvs[rv.ID] = rv
	return nil
}
