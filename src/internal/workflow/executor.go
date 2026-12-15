package workflow

import (
	"context"
	"fmt"
	"time"
)

// Runner 工作流的执行体（与 schedule 的 Runner 同形：由调用方注入真正的引擎）。
//
// 生产装配时：对「自动投简历」等内置工作流，Runner 内部驱动 applypilot.AutoPilot 真正跑一轮
// 自动投递；对自定义工作流，Runner 走通用图遍历记录执行。测试注入桩。
type Runner interface {
	// RunWorkflow 执行一次工作流，返回状态（ok/failed/skipped）与摘要。
	RunWorkflow(ctx context.Context, wf *Workflow, reason string) (status string, summary string)
}

// Executor 工作流执行器：包一层计时与状态归一（与 schedule.Executor 同形）。
type Executor struct {
	runner Runner
	log    interface {
		Infof(string, ...any)
		Warnf(string, ...any)
	}
}

// NewExecutor 构造。runner 为 nil 时退化为「仅记录 skipped」的空执行器（保证模块可降级）。
func NewExecutor(runner Runner) *Executor {
	return &Executor{
		runner: runner,
		log:    discardLog{},
	}
}

// SetLogger 注入日志（factory 装配时接 common.LogOf）。
func (e *Executor) SetLogger(l interface {
	Infof(string, ...any)
	Warnf(string, ...any)
}) *Executor {
	e.log = l
	return e
}

// RunResult 一次执行的结果。
//
// Progress 是这轮的在飞句柄：调度器据此判断「这是异步派发，状态还没定」还是
// 「执行体当场就跑完了」。同步路径（applypilot / 站点序列回放）不用它，但句柄一律创建，
// 这样调用方不必先知道执行体走哪条分支。
type RunResult struct {
	Status     string
	Summary    string
	DurationMs int64
	Progress   *RunProgress
}

// workflowRunTimeout 一轮执行的天花板：到点就把 ctx 取消，执行体必须自己收手。
//
// 没有它，一次挂在 node/浏览器子进程上的投递会永远占着 Scheduler.inflight 里那个位——
// 这条工作流从此不再自动触发，且界面上连「上一轮还在跑」都不说（那是给在飞轮次的跳过记录，
// 而卡死的这轮既不结束也不产出记录）。30 分钟按出厂画布的容量算：一轮至多 20 条投递，
// 每条起一次浏览器（Playwright 侧另有自己的命令超时）+ 至多 20 次简历定制模型调用。
// 做成包级变量是为了单测能把时限压到毫秒级，不必陪跑半小时。
var workflowRunTimeout = 30 * time.Minute

// verifyTimeout 「提炼生成时那一次试跑」等真终态的上限。
//
// 提炼是同步 HTTP：模型慢、工具卡住都会把「生成工作流」这个按钮钉死，所以比
// workflowRunTimeout 短得多。做成包级变量是为了单测能压到毫秒级。
var verifyTimeout = 90 * time.Second

// Execute 执行工作流并计时；执行体当场 panic 也归一成一条 failed 结果，绝不让它冒出这个函数。
//
// 这一层是本模块唯一的 panic 闸口，原因不是「我们代码会 panic」，而是这一轮要走进四样外来物：
// 第三方招聘看板的 JSON、模型客户端、docx 写手、node 浏览器子进程。工作流是**无任值守**跑的——
// 由定时器在没人看着的时候触发，一次 panic 会把整个服务带走（聊天会话、托盘、别的工作流全没），
// 而界面上连一条执行记录都不留：用户读成「这一轮没到点」，不是「这一轮崩了」。
// 全仓每个后台 goroutine 族（chat / tool registry / skill registry / engine_run / bg store）都有同形兜底，
// 这里不是新发明，是补上漏掉的那一族。
//
// 收成 RunResult 而不是继续往上抛：调用方（Scheduler.fire）随后照常推进 next_run_at 并落记录——
// 一条**每次都 panic** 的工作流因此按自己的节奏失败（每个周期一条点名记录），
// 而不是躺在过去某点上、每 15s 再崩一次把执行记录刷满。
func (e *Executor) Execute(wf *Workflow, reason string, input ...string) RunResult {
	start := time.Now()
	if e.runner == nil {
		return RunResult{Status: RunSkipped, Summary: "执行体未装配，跳过"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), workflowRunTimeout)
	// 在飞句柄必须在调执行体**之前**挂上：runner 派发时要把 loopRunID 与 OnComplete
	// 登记进来，调度器随后才拿得到这一轮的真实结果。
	p := newRunProgress()
	// ⚠ 这里绝不能无条件 defer cancel()：线性流水线 / agentloop 的执行体是**后台** goroutine，
	// Execute 一返回就 cancel，后台第一步立刻读到 context canceled，运行记录 1ms 收成 failed
	// （真机 e2e 实测：「第 1 步没开始：这一轮被停止或超时（context canceled）」）。
	// 异步轮次的 ctx 必须活到 finish / markInterrupted；同步轮次没有 dispatched，返回即释放。
	p.OnFinish(cancel)
	defer func() {
		if !p.WasDispatched() {
			cancel()
		}
	}()
	runCtx := withRunProgress(ctx, p)
	// 聊天录入节点的新需求只属于这一轮，挂 ctx 不落库（见 run_input.go）。
	if len(input) > 0 && input[0] != "" {
		runCtx = withRunInput(runCtx, input[0])
	}

	// 包一层匿名函数只为让 recover 的作用域恰好等于「执行体那一次调用」，
	// 不包含上面取 ctx、也不包含下面写记录。
	st, sum, panicked := e.runProtected(runCtx, wf, reason)
	if panicked {
		e.log.Warnf("[workflow] 工作流 %s 执行体崩溃：%s", wf.Name, sum)
		return RunResult{Status: RunFailed, Summary: sum, DurationMs: time.Since(start).Milliseconds(), Progress: p}
	}
	if st == RunOK && ctx.Err() != nil {
		// 执行体自己没把超时当回事（跑到 ctx 被取消仍回 ok）：那一轮是不完整的，不能记成成功。
		st = RunFailed
		sum = "执行超过 " + workflowRunTimeout.String() + " 被切断，这一轮结果不完整：" + sum
	}
	return RunResult{Status: st, Summary: sum, DurationMs: time.Since(start).Milliseconds(), Progress: p}
}

// Verify 同步试跑一次并等到**真终态**，专门给「提炼生成」用。
//
// 与 Scheduler.RunNow 的区别（刻意）：不写 workflow_runs、不占 inflight、不推 next_run_at、
// 不改变 last_status。生成时那一次是「验证能不能跑通」，不是用户点的一次「立即运行」；
// 把试跑混进台账会让运行记录页凭空多出几行失败，正是要在跑通后清掉的那种噪音。
//
// 仍复用 Execute 的完整执行链（时限 ctx / panic 闸 / RunProgress 在飞句柄），所以异步派发的
// 流水线会一直等到 finish 才返回；超时则经 markInterrupted 触发终态钩子把后台 ctx 掐掉，
// 不让挂住的 goroutine 脱离服务继续调工具与模型。
func (e *Executor) Verify(wf *Workflow, input string) (status, summary string) {
	if e == nil || e.runner == nil {
		return RunFailed, "执行体未装配，这条流水线一次都没跑"
	}
	res := e.Execute(wf, "verify", input)
	if res.Progress == nil || !res.Progress.WasDispatched() {
		return res.Status, res.Summary
	}
	select {
	case <-res.Progress.Done():
		st, sum, _, _ := res.Progress.Snapshot()
		return st, sum
	case <-time.After(verifyTimeout):
		cause := "试跑超过 " + verifyTimeout.String() + " 没跑完，这一轮不算验证通过"
		res.Progress.markInterrupted(cause)
		return RunFailed, cause
	}
}

// runProtected 调执行体，把当场 panic 换成「点名崩溃」的结果。
// 第三个返回值是真的崩了（此时第二个返回值是崩溃说明文本，不是执行体给的摘要）。
func (e *Executor) runProtected(ctx context.Context, wf *Workflow, reason string) (status, summary string, panicked bool) {
	defer func() {
		r := recover()
		if r == nil {
			return
		}
		// panic 值可能是任意类型（甚至 nil 之外的不可打印值），用 %v 取文本，绝不在这里再 panic 一次。
		status, summary, panicked = RunFailed, "执行体崩溃，这一轮中断：panic "+fmt.Sprint(r)+"（服务未受影响，其余工作流照常运行）", true
	}()
	st, sum := e.runner.RunWorkflow(ctx, wf, reason)
	return st, sum, false
}

// discardLog 默认丢弃日志。
type discardLog struct{}

func (discardLog) Infof(string, ...any) {}
func (discardLog) Warnf(string, ...any) {}
