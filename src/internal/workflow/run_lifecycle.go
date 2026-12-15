// 执行台账的在飞句柄：把「派发成功」与「执行完成」这两件事在代码里分开。
//
// 背景（2026-11-07 语义收敛）：runner 的两条异步路径过去把 RunForWorkerAsync 返回的
// *LoopRun 直接丢掉、当场 return RunOK，于是 workflow_runs 在派发返回的那几毫秒就写成
// 终态「成功」。真正的模型/工具在另一条 goroutine 上跑，鉴权失败、节点报错、用户点
// 「终止执行」都只体现在 agentloop_runs 里，运行记录与 last_status 一律绿色 ok。
//
// 这里提供一个随 ctx 传递的句柄：派发时接住 loopRunID，引擎的 OnComplete 回调把
// agentloop 终态映射回台账状态，调度器在回调里收尾。引擎本身不改一行。
package workflow

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/mowen/mowen-go/src/internal/common"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// RunProgress 一次工作流触发的在飞句柄。同一实例从派发一直活到 OnComplete。
//
// 并发：finish 由引擎的 run goroutine 调；SetCompletion 由调度器在 Execute 返回后调。
// 极快的 run 可能先 finish，故 SetCompletion 必须检查「已经完成」并立刻补跑收尾。
type RunProgress struct {
	// ID 预先生成的 workflow_runs.id。同时用作 agentloop run 的 TaskID 与本轮会话后缀，
	// 让台账行、agentloop run、会话三者天然可关联，且每轮会话互不串味。
	ID string

	mu            sync.Mutex
	startedAt     int64
	loopRunID     string
	baseSummary   string
	dispatched    bool
	finished      bool
	loopStatus    string
	finalStatus   string
	finalSummary  string
	finishedAt    int64
	then          func(*RunProgress)
	done          chan struct{}
	completionSet bool
	// finishHooks 是「无论成功 / 失败 / 中断都要跑一次」的资源清理（例如释放本轮 ctx 的 cancel）。
	// 与 then 的区别：then 是调度器唯一的业务收尾回调、后注册会覆盖先注册；hooks 是追加语义，
	// 谁都顶不掉，也不会因为 SetCompletion 被别处调用而丢掉。
	finishHooks []func()
}

func newRunProgress() *RunProgress {
	return &RunProgress{
		ID:        common.IDOf("wr"),
		startedAt: time.Now().UnixMilli(),
		done:      make(chan struct{}),
	}
}

// SessionKey 本轮独立的会话 id。
//
// 过去恒为 "wf-"+wf.ID：WorkerSessionDao.Ensure 对同 id 返回旧行，第 N 轮起手就带着
// 前 N-1 轮全部问答与工具轨迹。site_flow_gen.go 在 2026-11-04 的 e2e 里实测过同形故障
// （模型照旧计划复述、一次浏览器都不碰）并改成每轮新 sid；执行侧这次跟上。
func (p *RunProgress) SessionKey(workflowID string) string {
	return "wf-" + workflowID + "-" + p.ID
}

// beginDispatch 在调引擎**之前**登记「这一轮要异步派发」与基础摘要。
//
// RunForWorkerAsync 一返回就可能已经起了一条 goroutine；极快的 run（假模型 / 缓存命中 /
// 一步都不用走就到 end）会在 attach 之前先回调 OnComplete。过去 dispatched/baseSummary
// 都在派发返回后才写，于是 finish 拿到空摘要、调度器又看到 dispatched=false，一轮就丢了。
// 把这两格提前，finish 与调度器无论谁先跑都读得到同一份口径。
func (p *RunProgress) beginDispatch(baseSummary string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.baseSummary = baseSummary
	p.dispatched = true
}

// attach 派发成功后接住被丢弃的 agentloop run id 与「派发出去了什么」这句基础摘要。
//
// 允许 OnComplete 先于 attach：迟到的基础摘要要补进已经算好的终态摘要，不能把
// 「已按 N 个节点回放」这一句凭空弄丢；已完成的句柄也不许被第二次 attach 改回在飞态。
func (p *RunProgress) attach(loopRunID, baseSummary string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.baseSummary == "" {
		p.baseSummary = baseSummary
	}
	if loopRunID != "" {
		p.loopRunID = loopRunID
	}
	p.dispatched = true
	if p.finished && p.baseSummary != "" && p.finalSummary != "" &&
		!strings.HasPrefix(p.finalSummary, p.baseSummary) {
		p.finalSummary = p.baseSummary + p.finalSummary
	}
}

// WasDispatched 这一轮是否真的异步派发过。
//
// ⚠ 调度器判「走异步收尾」必须用它，不能用 IsAsync()：后者要求 !finished，
// 而引擎的 OnComplete 完全可能在 Execute 返回之前就把 finished 置 true。
// 用 IsAsync() 会把已经跑完的一轮误判成同步，写出 phase=final/status=dispatched
// 这种永不能被 FinishRun 修复的僵尸行（界面永远显示派发中、last_status 也假绿）。
func (p *RunProgress) WasDispatched() bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dispatched
}

// IsAsync 这一轮是不是「已派发但还没跑完」。
func (p *RunProgress) IsAsync() bool {
	if p == nil {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.dispatched && !p.finished
}

// LoopRunID 供台账行落库（在飞行也能读到）。
func (p *RunProgress) LoopRunID() string {
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.loopRunID
}

// Done 在收尾后可等待（测试与可能的 drain 用）。
func (p *RunProgress) Done() <-chan struct{} {
	return p.done
}

// SetCompletion 注册收尾动作；回调里绝不抛（引擎在跑循环的协程上直接调它）。
// 句柄已经完成时立刻补跑一次，避免「run 太快，调度器还没注册回调」导致台账永远在飞。
func (p *RunProgress) SetCompletion(fn func(*RunProgress)) {
	if p == nil || fn == nil {
		return
	}
	p.mu.Lock()
	p.then = fn
	already := p.finished
	p.completionSet = true
	p.mu.Unlock()
	if already {
		fn(p)
	}
}

// OnFinish 追加一个终态清理钩子。句柄已经收敛时立刻执行，不许把清理动作挂到一个
// 永远不会再 finish 的句柄上。
//
// 主要用途（2026-11-07）：Executor.Execute 派生了带 30 分钟时限的 ctx，但线性流水线与
// agentloop 都是**后台**跑的。过去 Execute 一律 defer cancel()，派发返回那一刻 ctx 就死了，
// 后台第一步读到 context canceled，运行记录 1ms 收成 failed。现在把 cancel 挂到这里，
// 让它一直活到真终态（或超时 / 关停被 markInterrupted）。
func (p *RunProgress) OnFinish(fn func()) {
	if p == nil || fn == nil {
		return
	}
	p.mu.Lock()
	already := p.finished
	if !already {
		p.finishHooks = append(p.finishHooks, fn)
	}
	p.mu.Unlock()
	if already {
		fn()
	}
}

// finish 引擎 OnComplete：把 agentloop 终态映射成台账终态。
func (p *RunProgress) finish(run *loopdao.LoopRun) {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.finished {
		p.mu.Unlock()
		return
	}
	loopStatus := ""
	cause := ""
	answer := ""
	loopRunID := p.loopRunID
	if run != nil {
		loopStatus = run.Status
		cause = strings.TrimSpace(run.ErrorMsg)
		// 终态产出是「这一轮到底做成了什么」的唯一硬证据。过去运行记录只有
		// 「执行完成 / agentloop 终态 done」，用户点完「立即运行」对着一句状态猜结果，
		// 与聊天里能看到完整答复的原效果差得很远。截断后附进摘要，列表页直接看得见。
		answer = strings.TrimSpace(run.LastOutput)
		if run.ID != "" {
			loopRunID = run.ID
		}
	}
	status, note := mapLoopRunStatus(loopStatus)
	p.finalStatus = status
	p.finishedAt = time.Now().UnixMilli()
	p.finished = true
	p.loopStatus = loopStatus
	p.loopRunID = loopRunID
	elapsed := p.finishedAt - p.startedAt
	if elapsed < 0 {
		elapsed = 0
	}
	var b strings.Builder
	b.WriteString(p.baseSummary)
	b.WriteString("；")
	b.WriteString(note)
	if cause != "" {
		b.WriteString("（病因：" + truncateText(cause, 300) + "）")
	}
	if answer != "" {
		b.WriteString("；本轮产出：" + truncateText(strings.ReplaceAll(answer, "\n", " "), 200))
	}
	b.WriteString(fmt.Sprintf("；agentloop 终态 %s，耗时 %dms", loopStatus, elapsed))
	p.finalSummary = b.String()
	fn := p.then
	hooks := p.finishHooks
	p.finishHooks = nil
	p.mu.Unlock()
	close(p.done)
	// 业务收尾先跑、资源释放后跑：调度器写台账时不该看到一个半路被取消的 ctx。
	// 用 defer 包住，回调万一 panic 也照样释放。
	defer func() {
		for _, h := range hooks {
			h()
		}
	}()
	if fn != nil {
		fn(p)
	}
}

// markInterrupted 收尾动作没等到（执行超时 / 关停）时，由调度器把这一轮标成中断。
// 与 finish 互斥：迟到的 OnComplete 不许把已中断的一行改回「成功」。
func (p *RunProgress) markInterrupted(cause string) {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.finished {
		p.mu.Unlock()
		return
	}
	p.finalStatus = RunInterrupted
	p.finishedAt = time.Now().UnixMilli()
	p.finalSummary = p.baseSummary + "；" + cause
	p.finished = true
	p.loopStatus = "interrupted"
	fn := p.then
	hooks := p.finishHooks
	p.finishHooks = nil
	p.mu.Unlock()
	close(p.done)
	// 关停 / 超时要顺手把后台那轮掐掉，否则流水线会脱离服务继续调工具与模型。
	defer func() {
		for _, h := range hooks {
			h()
		}
	}()
	if fn != nil {
		fn(p)
	}
}

// Snapshot 收尾读数。DurationMs 是**真实执行耗时**（派发→OnComplete），不再是派发那 3ms。
func (p *RunProgress) Snapshot() (status, summary string, durationMs, finishedAt int64) {
	if p == nil {
		return RunInterrupted, "", 0, time.Now().UnixMilli()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.finalStatus, p.finalSummary, p.finishedAt - p.startedAt, p.finishedAt
}

// mapLoopRunStatus agentloop 终态 → 台账状态 + 一句人能读的说明。
// 与 engine_run.go 的 finalizeRun 那五档一一对应，不认识的终态一律按 failed 处理。
func mapLoopRunStatus(loopStatus string) (string, string) {
	switch loopStatus {
	case loopdao.LoopStatusDone:
		return RunOK, "执行完成"
	case loopdao.LoopStatusError:
		return RunFailed, "执行失败"
	case loopdao.LoopStatusAborted:
		return RunAborted, "已被终止"
	case loopdao.LoopStatusLimit:
		return RunLimit, "运行超限（调用次数或时长）"
	default:
		return RunFailed, "执行结束但终态未识别"
	}
}

func truncateText(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// runProgressCtxKey ctx 上挂在飞句柄的私有键（不导出，防止别处另造一份口径）。
type runProgressCtxKey struct{}

func withRunProgress(ctx context.Context, p *RunProgress) context.Context {
	return context.WithValue(ctx, runProgressCtxKey{}, p)
}

// RunProgressFrom 取出本轮在飞句柄；直接调用 runner 的旧代码没有这一格，返回 nil。
func RunProgressFrom(ctx context.Context) *RunProgress {
	if ctx == nil {
		return nil
	}
	p, _ := ctx.Value(runProgressCtxKey{}).(*RunProgress)
	return p
}
