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
type RunResult struct {
	Status     string
	Summary    string
	DurationMs int64
}

// workflowRunTimeout 一轮执行的天花板：到点就把 ctx 取消，执行体必须自己收手。
//
// 没有它，一次挂在 node/浏览器子进程上的投递会永远占着 Scheduler.inflight 里那个位——
// 这条工作流从此不再自动触发，且界面上连「上一轮还在跑」都不说（那是给在飞轮次的跳过记录，
// 而卡死的这轮既不结束也不产出记录）。30 分钟按出厂画布的容量算：一轮至多 20 条投递，
// 每条起一次浏览器（Playwright 侧另有自己的命令超时）+ 至多 20 次简历定制模型调用。
// 做成包级变量是为了单测能把时限压到毫秒级，不必陪跑半小时。
var workflowRunTimeout = 30 * time.Minute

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
func (e *Executor) Execute(wf *Workflow, reason string) RunResult {
	start := time.Now()
	if e.runner == nil {
		return RunResult{Status: RunSkipped, Summary: "执行体未装配，跳过"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), workflowRunTimeout)
	defer cancel()

	// 包一层匿名函数只为让 recover 的作用域恰好等于「执行体那一次调用」，
	// 不包含上面取 ctx、也不包含下面写记录。
	st, sum, panicked := e.runProtected(ctx, wf, reason)
	if panicked {
		e.log.Warnf("[workflow] 工作流 %s 执行体崩溃：%s", wf.Name, sum)
		return RunResult{Status: RunFailed, Summary: sum, DurationMs: time.Since(start).Milliseconds()}
	}
	if st == RunOK && ctx.Err() != nil {
		// 执行体自己没把超时当回事（跑到 ctx 被取消仍回 ok）：那一轮是不完整的，不能记成成功。
		st = RunFailed
		sum = "执行超过 " + workflowRunTimeout.String() + " 被切断，这一轮结果不完整：" + sum
	}
	return RunResult{Status: st, Summary: sum, DurationMs: time.Since(start).Milliseconds()}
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
