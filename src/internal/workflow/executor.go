package workflow

import (
	"context"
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
	Status  string
	Summary string
}

// Execute 执行工作流并计时。
func (e *Executor) Execute(wf *Workflow, reason string) RunResult {
	start := time.Now()
	if e.runner == nil {
		return RunResult{Status: RunSkipped, Summary: "执行体未装配，跳过"}
	}
	st, sum := e.runner.RunWorkflow(context.Background(), wf, reason)
	_ = time.Since(start).Milliseconds()
	return RunResult{Status: st, Summary: sum}
}

// discardLog 默认丢弃日志。
type discardLog struct{}

func (discardLog) Infof(string, ...any) {}
func (discardLog) Warnf(string, ...any) {}
