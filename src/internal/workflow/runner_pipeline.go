package workflow

import (
	"context"
	"fmt"
	"strings"
	"time"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// PipelineExecutor 线性流水线唯一的两枚执行缝，真实现住在装配层（web/apply_*）。
//
// 刻意只有两种动作，没有「跑一个节点 / 走一条边 / 选分支」这类入口：
// 流水线里不存在 agentloop 的思考循环，工具就是直调、模型就是单次生成。
type PipelineExecutor interface {
	// InvokeTool 按固化参数直调一次工具，返回本轮真实结果。失败必须回 error，不许吞。
	InvokeTool(ctx context.Context, workerID, name string, args map[string]string) (string, error)
	// CallModel 用固化那份实发 request 单次调模型；entryText 只替换第一条 user 的内容。
	// 实现侧必须去掉 tools 声明，让这一轮只产出文本、不再返回 tool_calls 开启新一轮决策。
	CallModel(ctx context.Context, workerID, requestJSON, entryText string) (string, error)
}

// PipelineStepPlanner 是**可选**接口（用户 2026-11-08：智能流程每个智能步骤各调一次模型）。
//
// 刻意不塞进 PipelineExecutor：录制式流程、全部既有单测替身、裁剪构建都只实现上面两枚方法，
// 加方法会让它们集体编译不过。执行缝用类型断言判断，只有装配层那份真执行器实现它。
// 没实现时智能步骤不会被静默跳过——executePipeline 会明确报错，不 pretending 跑通。
//
// prevOutput 是前一步的真实结果（截短后给模型看），让「第 3 步该填什么」有上下文；
// 返回的 map 必须仍以同一批参数键为准，代码侧会逐键校验，不许模型顺手增删参数。
//
// note 是「智能没生效」的诚实记录：模型连不上 / 输出不合法时按录制参数继续执行，
// 但必须把病因带回运行摘要，绝不静默把降级说成「已按新任务生成参数」。
// 只有返回 error 才中断流程（ctx 取消、模型配置缺失这类硬错误由调用方判）。
type PipelineStepPlanner interface {
	PlanStepParams(ctx context.Context, workerID, taskText, tool string,
		args map[string]string, smart []PipelineSmartParam, prevOutput string) (map[string]string, string, error)
}

// runPipeline 按固化顺序执行一条调用流水线。
//
// 与 runReplay（旧）的根本差别：这里没有 GraphOverride、没有 agentloop 引擎、没有分支与回边。
// 每一步要么直调工具，要么用固化的确切 messages 调一次模型生成最终答复；
// 「模型决定调哪个工具」的那些轮次在生成时就被整理器优化掉了，回放不会再问模型。
//
// 台账：派发前登记 dispatched，真执行在后台 goroutine 上跑完再以合成 LoopRun 回调收终态，
// 于是「运行中 → 终态」与运行记录表沿用同一套闭环（与站点序列回放的同步收尾不同）。
func (r *ApplyPilotRunner) runPipeline(ctx context.Context, wf *Workflow, bp *PipelineBlueprint) (string, string) {
	if r.pipelineExec == nil {
		return RunFailed, "流水线执行器未装配（工具注册表 / 模型客户端没接进工作流），这一轮一步都没跑"
	}
	workerID := strings.TrimSpace(wf.WorkerID)
	if workerID == "" {
		return RunSkipped, "工作流没绑定员工（工具参数要按他的工作目录解析、模型要用他的配置），这一轮一步都没跑"
	}
	if bp == nil || len(bp.Steps) == 0 {
		return RunFailed, "这条流水线一步都没有，拒绝执行（否则「立即运行」会什么都不做却报成功）"
	}
	// 用户裁定：录入节点只替换第 1 步入口文本，后续步骤与参数一律按固化原文走。
	entry := strings.TrimSpace(RunInputFrom(ctx))
	if entry == "" {
		entry = InputDefaultFromWorkflow(wf)
	}

	smartSteps := countSmartSteps(bp.Steps)
	base := "已按 " + itoa(len(bp.Steps)) + " 步线性调用流水线执行「" + wf.Name + "」" +
		"（员工 " + workerID + "；直调工具 " + itoa(bp.Cleanup.ToolCalls) + " 次 / 必需模型调用 " + itoa(bp.Cleanup.ModelCalls) +
		" 次；生成时优化掉 " + itoa(bp.Cleanup.Dropped) + " 轮决策与冗余过程，不让模型重新思考）"
	if smartSteps > 0 {
		// 智能流程仍不进 agentloop：模型只在「这一格该填什么参数」上被问一次，
		// 步骤序列、工具选择、产出模型格全按录制骨架，不重新决策流程。
		base = strings.Replace(base, "）", "；智能流程另有 "+itoa(smartSteps)+
			" 格参数由 AI 按本轮提示词生成，每格各调一次模型、不改步骤序列）", 1)
	}
	base += "；本轮输入：" + workflowInputLabel(RunInputFrom(ctx))
	p := RunProgressFrom(ctx)
	if p == nil {
		// 没有台账句柄（直接调 runner 的单测 / 裁剪构建）：同步跑完据实回终态，
		// 绝不因为少一只句柄就把整条流水线吞掉，也不假装「已派发」。
		out, cause := r.executePipeline(ctx, workerID, entry, bp)
		if cause != "" {
			return RunFailed, base + "；" + cause
		}
		return RunOK, base + "；本轮产出：" + out
	}
	p.beginDispatch(base)
	// 合成一个运行 id 只为让台账、状态条、终态回调对得上；它不进 agentloop_runs 表，
	// 终止按钮因此对流水线不显形（见 16x 的 format 判据）。
	p.attach("pipe-"+p.ID, base)

	go func() {
		var out, cause string
		status := loopdao.LoopStatusDone
		// 后台协程的 panic 既会把服务带走，也会让台账永远悬在 dispatched：
		// 在唯一出口上收成一条 failed 终态，顺便触发挂载的 ctx 释放钩子。
		defer func() {
			if rec := recover(); rec != nil {
				out, cause, status = "",
					"流水线执行协程崩溃（服务未受影响）："+fmt.Sprint(rec),
					loopdao.LoopStatusError
			}
			if cause != "" {
				status = loopdao.LoopStatusError
			}
			p.finish(&loopdao.LoopRun{
				ID: "pipe-" + p.ID, WorkerID: workerID, TaskID: p.ID,
				Status: status, StartedAt: time.Now().UnixMilli(),
				LastOutput: out, ErrorMsg: cause,
			})
		}()
		out, cause = r.executePipeline(ctx, workerID, entry, bp)
	}()
	return RunDispatched, base + "；已派发，按序执行完才知道结果"
}

// executePipeline 真正按序跑的那一段。失败即停、不重试、不跳过：
// 已经点下去的工具动作撤不回来，接着往下跑只会把半截状态当成成功。
func (r *ApplyPilotRunner) executePipeline(ctx context.Context, workerID, entry string,
	bp *PipelineBlueprint) (string, string) {
	last := ""
	var smartNotes []string
	toolRuns, modelRuns := 0, 0
	for i, s := range bp.Steps {
		if err := ctx.Err(); err != nil {
			return last, "第 " + itoa(i+1) + " 步没开始：这一轮被停止或超时（" + err.Error() + "）"
		}
		switch s.Kind {
		case StepKindInput, StepKindOutput:
			// 入口只是文本替换位，产出格只是上次的核对基准，都不产生调用。
			continue
		case StepKindTool:
			if strings.TrimSpace(s.Tool) == "" {
				return last, "第 " + itoa(i+1) + " 步是工具调用却没有工具名，后面的步骤一步都没跑"
			}
			var out string
			var err error
			if len(s.Smart) > 0 {
				// 智能流程：只在这一格的「参数值」上问模型一次。录制式流程（Smart 为空）
				// 走下面那行原样的固化参数直调，一个字都不改。
				planner, ok := r.pipelineExec.(PipelineStepPlanner)
				if !ok {
					return last, fmt.Sprintf("第 %d 步声明了 %d 枚智能参数，但执行器不支持运行时参数生成；后面的步骤一步都没跑",
						i+1, len(s.Smart))
				}
				args, note, perr := planner.PlanStepParams(ctx, workerID, entry, s.Tool, s.Args, s.Smart, last)
				if perr != nil {
					return last, fmt.Sprintf("第 %d 步智能参数生成失败：%v；后面的步骤一步都没跑（已执行 %d 枚工具 / %d 次模型）",
						i+1, perr, toolRuns, modelRuns)
				}
				if note != "" {
					smartNotes = append(smartNotes, note)
				}
				out, err = r.pipelineExec.InvokeTool(ctx, workerID, s.Tool, args)
			} else {
				out, err = r.pipelineExec.InvokeTool(ctx, workerID, s.Tool, s.Args)
			}
			if err != nil {
				return last, fmt.Sprintf("第 %d 步工具「%s」失败：%v；后面的步骤一步都没跑（已执行 %d 枚工具 / %d 次模型）",
					i+1, s.Tool, err, toolRuns, modelRuns)
			}
			toolRuns++
			last = out
		case StepKindModel:
			out, err := r.pipelineExec.CallModel(ctx, workerID, s.Request, entry)
			if err != nil {
				return last, fmt.Sprintf("第 %d 步模型生成失败：%v；后面的步骤一步都没跑（已执行 %d 枚工具 / %d 次模型）",
					i+1, err, toolRuns, modelRuns)
			}
			modelRuns++
			last = out
		default:
			return last, "第 " + itoa(i+1) + " 步的类型「" + s.Kind + "」不认识，整条流水线停下"
		}
	}
	if strings.TrimSpace(last) == "" {
		return "", "流水线性跑完了，但没有产出（" + itoa(toolRuns) + " 枚工具 / " +
			itoa(modelRuns) + " 次模型都给了空结果）；这不算成功"
	}
	out := truncateText(strings.ReplaceAll(last, "\n", " "), 400)
	if len(smartNotes) > 0 {
		out = "［智能参数降级：" + strings.Join(smartNotes, "；") + "］" + out
	}
	return out, ""
}

func countSmartSteps(steps []PipelineStep) int {
	n := 0
	for _, s := range steps {
		if len(s.Smart) > 0 {
			n++
		}
	}
	return n
}
