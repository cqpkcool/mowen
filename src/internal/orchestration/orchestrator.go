// Package orchestration 团队编排（docs/team-module-tech-design.md §9.4）。
//
// 一次「与团队对话」= 一条 team_run：
//  1. 解析：团队必须有 manager 与成员，否则拒绝（不发起任何 LLM 调用）；
//  2. 派发：把需求下发给成员 worker，各自在**独立临时会话**里跑一次完整 agent.Run（Internal=true），
//     失败隔离（单个成员失败不影响其余），并发上限受控；
//  3. 汇总：manager 再跑一次 agent.Run，输入「原始需求 + 各成员产出」，产出最终答复。
//
// 设计要点：
//   - 直接复用 agentsvc.Agent.Run 作为最小委派单元，不经 HTTP/SSE，也不经 dispatcher
//     （dispatcher 以 (worker, session) 单飞，会把并发派发排队串行化）。
//   - SQLite 单连接：所有 DAO 写入集中在主协程，成员 goroutine 只做 LLM 调用并把产出送回 channel。
//   - 取消：通过自实现 AgentListener.Cancelled() 把外部探针透传给 agent 内部循环。
package orchestration

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/common"
	cfg "github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

const (
	// maxConcurrentMembers 同时派发的成员数上限。过大压垮本地推理服务，过小则慢。
	maxConcurrentMembers = 4
	// defaultRunListLimit 默认返回的历史派发条数。
	defaultRunListLimit = 20
)

// MemberTask 派发给单个成员的子任务。
type MemberTask struct {
	WorkerID    string
	Title       string
	Instruction string
}

// RunRequest 一次团队编排请求。
type RunRequest struct {
	// TeamID 目标团队（必填）。
	TeamID string
	// SessionID 用户所在会话（可空），仅用于取消探针与溯源，不作为成员会话。
	SessionID string
	// UserText 用户需求原文（必填）。
	UserText string
	// Members 显式子任务列表；为空则由引擎广播给全部成员（Phase 2a 默认行为）。
	Members []MemberTask
	// OnItem 进度回调：某个成员的派发项状态/产出落库后触发（在主协程中调用，可安全写库）。
	OnItem func(item *daosvc.TeamRunItem)
	// Cancel 取消探针（可空）：返回 true 时中止后续派发并标记 cancelled。
	Cancel func() bool
}

// RunResult 编排结果。
type RunResult struct {
	RunID   string
	Status  string
	Summary string
	Error   string
	Items   []*daosvc.TeamRunItem
}

// Orchestrator 团队编排器契约。
type Orchestrator interface {
	// Run 执行一次团队编排（派发 + 汇总），同步返回。
	Run(ctx context.Context, req *RunRequest) (*RunResult, error)
}

// Deps 编排器依赖（结构体传参，调用点自文档）。
type Deps struct {
	Teams    daosvc.ITeamDao
	Members  daosvc.ITeamMemberDao
	Workers  daosvc.IWorkersDao
	Sessions daosvc.IWorkerSessionDao
	Runs     daosvc.IOrchestrationDao
	Agent    agentsvc.Agent
	// ModelOf 解析 worker 生效模型配置。由 web 层注入（复用 WorkerHandler.MergeModelConfig），
	// 避免在此重复实现「worker 局部覆盖 + 全局默认」的合并与掩码清理逻辑。为 nil 时用零值配置。
	ModelOf func(w *daosvc.Worker) cfg.ModelConfig
}

// Engine 默认编排器实现。
type Engine struct {
	deps Deps
}

var _ Orchestrator = (*Engine)(nil)

// NewEngine 构造编排器。
func NewEngine(d Deps) *Engine { return &Engine{deps: d} }

// Run 执行编排。见包注释的三阶段流程。
func (e *Engine) Run(ctx context.Context, req *RunRequest) (*RunResult, error) {
	if req == nil || strings.TrimSpace(req.TeamID) == "" {
		return nil, common.ErrBadRequest("团队 id 不能为空")
	}
	text := strings.TrimSpace(req.UserText)
	if text == "" {
		return nil, common.ErrBadRequest("需求内容不能为空")
	}

	// ---- 阶段 1：解析 ----
	team := e.deps.Teams.FindByID(req.TeamID)
	if team == nil {
		return nil, common.ErrNotFound("团队不存在: " + req.TeamID)
	}
	if team.ManagerWorkerID == "" {
		return nil, common.ErrBadRequest("该团队尚未设置 Manager，无法开始团队对话")
	}
	manager, err := e.deps.Workers.FindByID(team.ManagerWorkerID)
	if err != nil || manager == nil {
		return nil, common.ErrBadRequest("manager 对应的员工不存在，请重新设置团队 Manager")
	}
	tasks := e.buildTasks(req, team)
	if len(tasks) == 0 {
		return nil, common.ErrBadRequest("该团队暂无成员，请先添加成员")
	}

	run, err := e.deps.Runs.CreateRun(&daosvc.TeamRun{
		TeamID:          team.ID,
		SessionID:       req.SessionID,
		ManagerWorkerID: manager.ID,
		UserText:        text,
		Status:          daosvc.RunStatusRunning,
	})
	if err != nil {
		return nil, common.ErrInternal("创建团队派发记录失败", err)
	}

	items := make([]*daosvc.TeamRunItem, 0, len(tasks))
	for i, t := range tasks {
		it, ie := e.deps.Runs.CreateItem(&daosvc.TeamRunItem{
			RunID: run.ID, WorkerID: t.WorkerID, Seq: i, Title: t.Title,
			Instruction: t.Instruction, Status: daosvc.ItemStatusPending,
		})
		if ie != nil {
			return nil, common.ErrInternal("创建派发项失败", ie)
		}
		items = append(items, it)
	}

	// ---- 阶段 2：派发 ----
	cancelled := e.dispatch(ctx, run, items, req)

	// ---- 阶段 3：汇总 ----
	summary, sumErr := "", ""
	if cancelled {
		run.Status = daosvc.RunStatusCancelled
	} else {
		summary, sumErr = e.summarize(ctx, run, manager, text, items)
		switch {
		case sumErr != "" && allFailed(items):
			run.Status = daosvc.RunStatusFailed
		case sumErr != "":
			// 汇总失败但成员有产出：仍算 done，错误如实记录，避免用户丢失已完成的成员工作。
			run.Status = daosvc.RunStatusDone
		default:
			run.Status = daosvc.RunStatusDone
		}
	}
	run.Summary = summary
	run.Error = sumErr
	if uerr := e.deps.Runs.UpdateRun(run); uerr != nil {
		common.LogOf("Orchestration").Warnf("更新派发状态失败 run=%s: %v", run.ID, uerr)
	}

	return &RunResult{RunID: run.ID, Status: run.Status, Summary: summary, Error: sumErr, Items: items}, nil
}

// buildTasks 构造子任务列表：显式传入优先，否则广播给全部成员（manager 也参与执行）。
func (e *Engine) buildTasks(req *RunRequest, team *daosvc.Team) []MemberTask {
	if len(req.Members) > 0 {
		return req.Members
	}
	ms := e.deps.Members.ListByTeam(team.ID)
	out := make([]MemberTask, 0, len(ms))
	for _, m := range ms {
		out = append(out, MemberTask{
			WorkerID:    m.WorkerID,
			Title:       firstNonBlank(m.RoleInTeam, "成员任务"),
			Instruction: req.UserText,
		})
	}
	return out
}

// dispatchResult 派发 goroutine 回传的产出（不含 DAO 写入）。
type dispatchResult struct {
	idx    int
	output string
	errMsg string
	status string
}

// dispatch 并发派发全部子任务。返回是否因取消而中止。
//
// 并发安全：goroutine 内只调 agent.Run（无 DAO 写），产出经 channel 回主协程，
// 由主协程串行 UpdateItem + OnItem，规避 SQLite 单连接写冲突。
func (e *Engine) dispatch(ctx context.Context, run *daosvc.TeamRun, items []*daosvc.TeamRunItem, req *RunRequest) bool {
	cancelled := false
	results := make(chan dispatchResult, len(items))
	sem := make(chan struct{}, maxConcurrentMembers)
	var wg sync.WaitGroup

	for i, it := range items {
		wg.Add(1)
		go func(idx int, item *daosvc.TeamRunItem) {
			defer wg.Done()
			if req.Cancel != nil && req.Cancel() {
				results <- dispatchResult{idx: idx, status: daosvc.ItemStatusCancelled}
				return
			}
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results <- dispatchResult{idx: idx, status: daosvc.ItemStatusCancelled}
				return
			}
			results <- e.runMember(ctx, idx, item)
		}(i, it)
	}
	wg.Wait()
	close(results)

	now := time.Now().UnixMilli()
	for r := range results {
		item := items[r.idx]
		item.Status = r.status
		item.Output = r.output
		item.Error = r.errMsg
		item.StartedAt = now
		item.FinishedAt = time.Now().UnixMilli()
		if r.status == daosvc.ItemStatusCancelled {
			cancelled = true
		}
		if uerr := e.deps.Runs.UpdateItem(item); uerr != nil {
			common.LogOf("Orchestration").Warnf("更新派发项失败 item=%s: %v", item.ID, uerr)
		}
		if req.OnItem != nil {
			req.OnItem(item)
		}
	}
	return cancelled
}

// runMember 单个成员的一次委派：建独立临时会话 → agent.Run → 取正文。
func (e *Engine) runMember(ctx context.Context, idx int, item *daosvc.TeamRunItem) dispatchResult {
	worker, err := e.deps.Workers.FindByID(item.WorkerID)
	if err != nil || worker == nil {
		return dispatchResult{idx: idx, status: daosvc.ItemStatusFailed, errMsg: "成员对应的员工不存在"}
	}
	sess := e.newDispatchSession(worker)
	if sess == nil {
		return dispatchResult{idx: idx, status: daosvc.ItemStatusFailed, errMsg: "为成员创建临时会话失败"}
	}
	req := &agentsvc.AgentRequest{
		Worker:   worker,
		Session:  sess,
		UserText: item.Instruction,
		Model:    e.modelOf(worker),
		Mode:     firstNonBlank(worker.Mode, "assistant"),
		// Internal=true：本次运行来自团队编排（模拟内部委派），不计入正常统计/状态快照。
		Internal: true,
	}
	res := e.deps.Agent.Run(req, &cancelListener{cancel: ctx.Done()})
	if res == nil {
		return dispatchResult{idx: idx, status: daosvc.ItemStatusFailed, errMsg: "成员执行无返回"}
	}
	if !res.Success {
		msg := firstNonBlank(res.Error, "成员执行失败")
		return dispatchResult{idx: idx, status: daosvc.ItemStatusFailed, errMsg: msg}
	}
	return dispatchResult{idx: idx, status: daosvc.ItemStatusDone, output: res.Content}
}

// summarize manager 汇总：输入原始需求 + 各成员产出，输出最终答复。
// 返回 (summary, errMsg)；两者都为空表示 manager 未产出（由调用方兜底）。
func (e *Engine) summarize(ctx context.Context, run *daosvc.TeamRun, manager *daosvc.Worker,
	text string, items []*daosvc.TeamRunItem) (string, string) {
	sess := e.newDispatchSession(manager)
	if sess == nil {
		return "", "为 Manager 创建临时会话失败"
	}
	req := &agentsvc.AgentRequest{
		Worker:   manager,
		Session:  sess,
		UserText: buildSummaryPrompt(text, items),
		Model:    e.modelOf(manager),
		Mode:     firstNonBlank(manager.Mode, "assistant"),
		Internal: true,
	}
	res := e.deps.Agent.Run(req, &cancelListener{cancel: ctx.Done()})
	if res == nil {
		return "", "Manager 汇总无返回"
	}
	if !res.Success {
		return "", firstNonBlank(res.Error, "Manager 汇总失败")
	}
	summary := strings.TrimSpace(res.Content)
	if summary == "" {
		return "", "Manager 汇总返回空内容"
	}
	return summary, ""
}

// newDispatchSession 为一次委派创建独立临时会话，避免污染用户会话与成员自身主会话。
func (e *Engine) newDispatchSession(w *daosvc.Worker) *daosvc.WorkerSession {
	if e.deps.Sessions == nil {
		return nil
	}
	now := time.Now().UnixMilli()
	return e.deps.Sessions.Insert(&daosvc.WorkerSession{
		WorkerID: w.ID,
		Title:    fmt.Sprintf("团队派发 · %s", time.UnixMilli(now).Format("01-02 15:04:05")),
		Mode:     firstNonBlank(w.Mode, "assistant"),
		Status:   daosvc.SessionStatusActive,
	})
}

func (e *Engine) modelOf(w *daosvc.Worker) cfg.ModelConfig {
	if e.deps.ModelOf == nil {
		return cfg.ModelConfig{}
	}
	return e.deps.ModelOf(w)
}

// buildSummaryPrompt 汇总阶段给 manager 的输入：原始需求 + 各成员产出（带成员名标注）。
func buildSummaryPrompt(text string, items []*daosvc.TeamRunItem) string {
	var b strings.Builder
	b.WriteString("你是团队 Manager。下面是用户的原始需求，以及各成员分别给出的产出。\n\n")
	b.WriteString("## 用户原始需求\n")
	b.WriteString(text)
	b.WriteString("\n\n## 各成员产出\n")
	for _, it := range items {
		name := it.WorkerID
		b.WriteString("\n### 成员 " + name)
		if it.Title != "" {
			b.WriteString("（" + it.Title + "）")
		}
		b.WriteString(" — " + statusLabel(it.Status) + "\n")
		if strings.TrimSpace(it.Output) != "" {
			b.WriteString(it.Output)
		} else if strings.TrimSpace(it.Error) != "" {
			b.WriteString("（该成员执行失败：" + it.Error + "）")
		} else {
			b.WriteString("（无产出）")
		}
		b.WriteString("\n")
	}
	b.WriteString("\n请综合以上产出，给出面向用户的最终答复（中文，直接给结论与下一步，不要罗列过程）。")
	return b.String()
}

func statusLabel(s string) string {
	switch s {
	case daosvc.ItemStatusDone:
		return "已完成"
	case daosvc.ItemStatusFailed:
		return "失败"
	case daosvc.ItemStatusCancelled:
		return "已取消"
	case daosvc.ItemStatusRunning:
		return "进行中"
	default:
		return "待执行"
	}
}

func allFailed(items []*daosvc.TeamRunItem) bool {
	if len(items) == 0 {
		return false
	}
	for _, it := range items {
		if it.Status != daosvc.ItemStatusFailed {
			return false
		}
	}
	return true
}

func firstNonBlank(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// cancelListener 把 context 取消透传给 agent 内部循环的停止探针。
// OnEvent 不需要（派发过程对用户不可见，2b 接 SSE 时再扩展）。
type cancelListener struct {
	cancel <-chan struct{}
}

func (l *cancelListener) OnEvent(agentsvc.AgentEvent) {}

func (l *cancelListener) Cancelled() bool {
	if l == nil || l.cancel == nil {
		return false
	}
	select {
	case <-l.cancel:
		return true
	default:
		return false
	}
}
