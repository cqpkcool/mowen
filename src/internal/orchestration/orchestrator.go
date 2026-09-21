// Package orchestration 团队编排（docs/team-module-tech-design.md §9.4）。
//
// 一次「与团队对话」= 一次 manager 接需求 → 派发给成员 → 汇总：
//  1. 解析：团队必须有 manager 与成员，否则拒绝（不发起任何 LLM 调用）；
//  2. 派发：把需求下发给成员 worker，各自在**独立临时会话**里跑一次完整 agent.Run（Internal=true），
//     失败隔离（单个成员失败不影响其余），并发上限受控；
//  3. 汇总：manager 再跑一次 agent.Run，输入「原始需求 + 各成员产出」，产出最终答复。
//
// 设计要点：
//   - 委派不经 HTTP/SSE，也不经 dispatcher（dispatcher 以 (worker, session) 单飞，
//     会把并发派发排队串行化）；成员各自在独立临时会话里跑一次 agentloop 画布。
//   - 运行态只在内存：一次请求内完成派发与汇总，不落库（无历史派发查询入口）。
//   - 取消：RunRequest.Cancel 探针在派发前后各查一次，命中即整队标记 cancelled。
package orchestration

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	loopsvc "github.com/mowen/mowen-go/src/internal/loop/services"
)

const (
	// maxConcurrentMembers 同时派发的成员数上限。过大压垮本地推理服务，过小则慢。
	maxConcurrentMembers = 4
)

// 运行与派发项状态（docs/team-module-tech-design.md §9.3）。
const (
	StatusRunning   = "running"
	StatusDone      = "done"
	StatusFailed    = "failed"
	StatusCancelled = "cancelled"

	ItemPending   = "pending"
	ItemRunning   = "running"
	ItemDone      = "done"
	ItemFailed    = "failed"
	ItemCancelled = "cancelled"
)

// Run 一次「与团队对话」的运行态：manager 接住需求 → 派发给成员 → 汇总。
//
// 只在本次请求内存活、不落库：UI 只渲染这次派发的结果，没有「历史派发列表」入口，
// 因此曾有的 team_runs / team_run_items 两张落库表是无消费方的写路径（已删除）。
type Run struct {
	ID              string
	TeamID          string
	SessionID       string
	ManagerWorkerID string
	UserText        string
	Status          string
	Summary         string
	Error           string
	CreatedAt       int64
	UpdatedAt       int64
}

// Item 派发给单个成员的一次子执行。
type Item struct {
	ID          string
	RunID       string
	WorkerID    string
	Seq         int
	Title       string
	Instruction string
	Output      string
	Status      string
	Error       string
	StartedAt   int64
	EndedAt     int64
}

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
	// OnItem 进度回调：某个成员的派发项状态/产出更新后触发（在主协程中调用）。
	OnItem func(item *Item)
	// Cancel 取消探针（可空）：返回 true 时中止后续派发并标记 cancelled。
	Cancel func() bool
}

// RunResult 编排结果。
type RunResult struct {
	RunID   string
	Status  string
	Summary string
	Error   string
	Items   []*Item
}

// Orchestrator 团队编排器契约。
type Orchestrator interface {
	// Run 执行一次团队编排（派发 + 汇总），同步返回。
	Run(ctx context.Context, req *RunRequest) (*RunResult, error)
}

// LoopRunner 委派成员/汇总时驱动 worker agentloop 画布的最小契约。
//
// 由 web 层注入 agentloop 引擎（loop/services.Engine）。内置 Run 主循环删除后这是唯一执行路径，
// 因此为 nil 时派发直接失败并给出明确错误，不再回退任何第二套实现。
type LoopRunner interface {
	RunForWorker(workerID, task, chatSessionID string, opts loopsvc.RunOptions) (*loopdao.LoopRun, error)
	// CancelByKey 转达取消：opts.CancelKey 登记过的那个 run。幂等，可反复调用。
	CancelByKey(key string)
}

// Deps 编排器依赖（结构体传参，调用点自文档）。
type Deps struct {
	Teams   daosvc.ITeamDao
	Members daosvc.ITeamMemberDao
	Workers daosvc.IWorkersDao
	Sessions daosvc.IWorkerSessionDao
	// LoopEngine 委派执行器：驱动成员/Manager 的 agentloop 画布（唯一执行路径）。
	LoopEngine LoopRunner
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

	now := time.Now().UnixMilli()
	run := &Run{
		ID:              common.IDWorker(),
		TeamID:          team.ID,
		SessionID:       req.SessionID,
		ManagerWorkerID: manager.ID,
		UserText:        text,
		Status:          StatusRunning,
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	items := make([]*Item, 0, len(tasks))
	for i, t := range tasks {
		items = append(items, &Item{
			ID: common.IDWorker(), RunID: run.ID, WorkerID: t.WorkerID, Seq: i,
			Title: t.Title, Instruction: t.Instruction, Status: ItemPending,
		})
	}

	// ---- 阶段 2：派发 ----
	cancelled := e.dispatch(ctx, items, req)

	// ---- 阶段 3：汇总 ----
	summary, sumErr := "", ""
	if cancelled {
		run.Status = StatusCancelled
	} else {
		summary, sumErr = e.summarize(ctx, manager, text, items)
		switch {
		case sumErr != "" && allFailed(items):
			run.Status = StatusFailed
		case sumErr != "":
			// 汇总失败但成员有产出：仍算 done，错误如实记录，避免用户丢失已完成的成员工作。
			run.Status = StatusDone
		default:
			run.Status = StatusDone
		}
	}
	run.Summary = summary
	run.Error = sumErr
	run.UpdatedAt = time.Now().UnixMilli()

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

// dispatchResult 派发 goroutine 回传的产出（含该成员自身的起止时间）。
type dispatchResult struct {
	idx       int
	output    string
	errMsg    string
	status    string
	startedAt int64
	endedAt   int64
}

// dispatch 并发派发全部子任务。返回是否因取消而中止。
//
// 并发安全：goroutine 内只调 agent.Run（无共享态写），产出经 channel 回主协程，
// 由主协程串行更新 item + OnItem 回调。
func (e *Engine) dispatch(ctx context.Context, items []*Item, req *RunRequest) bool {
	cancelled := false
	results := make(chan dispatchResult, len(items))
	sem := make(chan struct{}, maxConcurrentMembers)
	var wg sync.WaitGroup

	for i, it := range items {
		wg.Add(1)
		go func(idx int, item *Item) {
			defer wg.Done()
			startedAt := time.Now().UnixMilli()
			abort := func() dispatchResult {
				return dispatchResult{idx: idx, status: ItemCancelled,
					startedAt: startedAt, endedAt: time.Now().UnixMilli()}
			}
			if req.Cancel != nil && req.Cancel() {
				results <- abort()
				return
			}
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results <- abort()
				return
			}
			results <- e.runMember(ctx, idx, item)
		}(i, it)
	}
	wg.Wait()
	close(results)

	for r := range results {
		item := items[r.idx]
		item.Status = r.status
		item.Output = r.output
		item.Error = r.errMsg
		item.StartedAt = r.startedAt
		item.EndedAt = r.endedAt
		if r.status == ItemCancelled {
			cancelled = true
		}
		if req.OnItem != nil {
			req.OnItem(item)
		}
	}
	return cancelled
}

// runMember 单个成员的一次委派：建独立临时会话 → 驱动该 worker 的 agentloop 画布 → 取正文。
func (e *Engine) runMember(ctx context.Context, idx int, item *Item) dispatchResult {
	startedAt := time.Now().UnixMilli()
	done := func(status, output, errMsg string) dispatchResult {
		return dispatchResult{idx: idx, status: status, output: output, errMsg: errMsg,
			startedAt: startedAt, endedAt: time.Now().UnixMilli()}
	}
	worker, err := e.deps.Workers.FindByID(item.WorkerID)
	if err != nil || worker == nil {
		return done(ItemFailed, "", "成员对应的员工不存在")
	}
	sess := e.newDispatchSession(worker)
	if sess == nil {
		return done(ItemFailed, "", "为成员创建临时会话失败")
	}
	out, errMsg := e.runOnCanvas(ctx, worker, sess.ID, item.Instruction)
	if errMsg != "" {
		return done(ItemFailed, "", errMsg)
	}
	return done(ItemDone, out, "")
}

// runOnCanvas 在目标 worker 的 agentloop 画布上跑一次委派，返回 (最终产出, 错误描述)。
//
// 内置 Run 主循环已移除，团队编排与聊天主链路共用同一条画布执行路径：
// 工具注册/能力配置/运行参数等只存在一份实现，不存在「改了一处漏一处」的死角。
func (e *Engine) runOnCanvas(ctx context.Context, worker *daosvc.Worker, sessionID, task string) (string, string) {
	if e.deps.LoopEngine == nil {
		return "", "编排器未注入 agentloop 引擎，无法执行委派"
	}
	cancelCh := make(chan struct{})
	// 取消信号只「转达」，不在这里 close：通道一旦有两个关闭者（本函数 + 对话区停止走的
	// loopEngine.CancelByWorker，同一个 run 都登记在案），撞上了就是
	// `panic: close of closed channel` 带走整个进程。关闭动作收拢给引擎（幂等）。
	key := loopsvc.CancelKey(worker.ID, sessionID)
	done := make(chan struct{})
	defer close(done)
	go func() {
		t := time.NewTicker(50 * time.Millisecond)
		defer t.Stop()
		pending := ctx.Done() // 置为 nil（永不就绪）= 已进入「持续转达取消」状态
		for {
			select {
			case <-done:
				return
			case <-pending:
				pending = nil
				e.deps.LoopEngine.CancelByKey(key)
			case <-t.C:
				if pending == nil {
					// 反复转达：取消可能早于引擎登记这个 run，那一次 CancelByKey 是空操作。
					e.deps.LoopEngine.CancelByKey(key)
				}
			}
		}
	}()
	run, err := e.deps.LoopEngine.RunForWorker(worker.ID, task, sessionID, loopsvc.RunOptions{
		CancelCh:  cancelCh,
		CancelKey: key,
	})
	if err != nil {
		return "", firstNonBlank(err.Error(), "画布执行失败")
	}
	if run == nil {
		return "", "画布执行无返回"
	}
	if run.Status != loopdao.LoopStatusDone {
		if cancelled(ctx.Done()) {
			return "", "用户已取消"
		}
		return "", firstNonBlank(run.ErrorMsg, "画布执行未正常完成（status="+run.Status+"）")
	}
	return strings.TrimSpace(run.LastOutput), ""
}

// cancelled 非阻塞判断 ctx 是否已取消。
func cancelled(done <-chan struct{}) bool {
	if done == nil {
		return false
	}
	select {
	case <-done:
		return true
	default:
		return false
	}
}

// summarize manager 汇总：输入原始需求 + 各成员产出，输出最终答复。
// 返回 (summary, errMsg)；两者都为空表示 manager 未产出（由调用方兜底）。
func (e *Engine) summarize(ctx context.Context, manager *daosvc.Worker,
	text string, items []*Item) (string, string) {
	sess := e.newDispatchSession(manager)
	if sess == nil {
		return "", "为 Manager 创建临时会话失败"
	}
	summary, errMsg := e.runOnCanvas(ctx, manager, sess.ID, buildSummaryPrompt(text, items))
	if errMsg != "" {
		return "", errMsg
	}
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

// buildSummaryPrompt 汇总阶段给 manager 的输入：原始需求 + 各成员产出（带成员名标注）。
func buildSummaryPrompt(text string, items []*Item) string {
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
	case ItemDone:
		return "已完成"
	case ItemFailed:
		return "失败"
	case ItemCancelled:
		return "已取消"
	case ItemRunning:
		return "进行中"
	default:
		return "待执行"
	}
}

func allFailed(items []*Item) bool {
	if len(items) == 0 {
		return false
	}
	for _, it := range items {
		if it.Status != ItemFailed {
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
