package handler

// 把「经验提炼」的四枚辅助能力做成 function calling 工具，注册进全局 ToolRegistry。
//
// 用户 2026-11-08 裁定：「提炼工作流、读取任务执行过程等辅助工作流提炼的功能，
// 可用写成一个 function calling，到管理工具中」。于是它们既能被模型按工具调用驱动
// （读轨迹 → 整理流水线 → 试跑 → 失败反馈 → 修复 → 再试跑），也会出现在工具管理面板里，
// 由用户按需勾选。生成接口里的自愈循环复用的是同一组能力的内部入口（同步 HTTP，
// 不要求模型支持 tool_calls），两边口径一致，不存在「另一套实现」。
//
// 放在 handler 包是因为 collect / pipelineOf / askPipelineFix / verifyRun 都在这里，
// 工具不需要另造一份 DAO 装配；tool/services 不依赖本包，不会成环。

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/workflow"
)

const experienceToolGroup = "experience"

type experienceTool struct {
	*tsvc.BaseTool
	run func(jsonx.Object, *tsvc.ToolContext) (string, error)
}

var _ tsvc.Tool = (*experienceTool)(nil)

func (t *experienceTool) Execute(args jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
	return t.run(args, ctx)
}

func newExperienceTool(name, desc string, readOnly bool, params jsonx.Object,
	run func(jsonx.Object, *tsvc.ToolContext) (string, error)) tsvc.Tool {
	return &experienceTool{
		BaseTool: tsvc.NewBaseTool(name, desc, readOnly, experienceToolGroup, params),
		run:      run,
	}
}

// ExperienceTools 四枚工具的定义。x 未装配时也照样返回，调用时各自点名缺哪个依赖。
func (x *WorkflowExperienceHandler) ExperienceTools() []tsvc.Tool {
	common := func(a jsonx.Object, ctx *tsvc.ToolContext) (string, string, string) {
		wid := strings.TrimSpace(a.Str("workerId"))
		if wid == "" && ctx != nil {
			wid = strings.TrimSpace(ctx.WorkerID())
		}
		return wid, strings.TrimSpace(a.Str("sessionId")), strings.TrimSpace(a.Str("taskId"))
	}
	locator := tsvc.Schema(tsvc.Obj(
		"workerId", tsvc.Str("轨迹所属员工 id；省略时取当前工具上下文里的员工"),
		"sessionId", tsvc.Str("会话 id；省略时取该员工最近一条成功任务"),
		"taskId", tsvc.Str("指定那一次成功任务的 id"),
	))

	read := newExperienceTool(
		"experience_read_trajectory",
		"读取一次成功任务的执行过程（节点实发请求/返回、逐轮轨迹、工具调用与结果），"+
			"返回结构化摘要，不含附件正文。经验提炼专用：普通对话任务不需要调用。",
		true, locator,
		func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
			wid, sid, tid := common(a, ctx)
			ev, err := x.collect(wid, sid, tid)
			if err != nil {
				return "", err
			}
			return jsonx.NewObject().
				Put("ok", true).
				Put("taskText", ev.TaskText).
				Put("finalAnswer", truncateFix(ev.FinalAnswer, 300)).
				Put("taskIds", jsonx.StrArray(ev.TaskIDs)).
				Put("tools", jsonx.StrArray(ev.Tools)).
				Put("rounds", ev.Rounds).
				Put("nodeRuns", len(ev.NodeRunRows)).
				Put("toolEvents", len(ev.ToolEvents)).
				Put("nodeRunCause", ev.NodeRunCause).
				Put("text", truncateFix(ev.Text, 1200)).JSON(), nil
		})

	build := newExperienceTool(
		"experience_build_pipeline",
		"把一次成功执行的真实调用轨迹整理成线性调用流水线（每格＝提交了什么 / 返回了什么 / 调了什么工具），"+
			"只返回蓝图不落库。经验提炼专用。",
		true, locator,
		func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
			bp, cause, err := x.toolBlueprint(a, ctx)
			if err != nil || bp == nil {
				if err != nil {
					return "", err
				}
				return experienceToolFailure(cause), nil
			}
			return experienceStepsJSON(bp.Steps, bp.Cleanup.ToolCalls, bp.Cleanup.ModelCalls), nil
		})

	verifyParams := tsvc.Schema(tsvc.Obj(
		"workerId", tsvc.Str("执行流水线用的员工 id"),
		"sessionId", tsvc.Str("会话 id；steps 省略时用来现场读轨迹"),
		"taskId", tsvc.Str("任务 id；steps 省略时用来现场读轨迹"),
		"name", tsvc.Str("流水线名称（只影响回显）"),
		"steps", tsvc.Str("线性流水线步骤的 JSON 数组；省略则现场从轨迹整理"),
	), "workerId")
	verify := newExperienceTool(
		"experience_verify_pipeline",
		"对一份线性流水线试跑一次：真调工具与模型，不写运行记录、不改工作流定义，"+
			"返回 ok / status / summary。失败时 summary 里带「第几步 / 哪个工具 / 什么病因」，"+
			"可直接交给修复工具。⚠ 有真实副作用（终端命令、文件、浏览器动作），普通任务不要调用。",
		false, verifyParams,
		func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
			if x == nil || x.verifyRun == nil {
				return experienceToolFailure("试跑器未装配"), nil
			}
			steps, err := experienceStepsArg(a, x, ctx)
			if err != nil {
				return "", err
			}
			name := strings.TrimSpace(a.Str("name"))
			if name == "" {
				name = "试跑中的经验流水线"
			}
			p := &workflow.ExperiencePlaybook{Version: 1, Title: name,
				Steps:  []string{"按固化调用链执行", "生成最终答复"},
				Source: workflow.ExperienceSource{TaskText: name}}
			bp := &workflow.PipelineBlueprint{Steps: steps,
				Cleanup: workflow.PipelineCleanup{ToolCalls: countPipelineTools(steps)}}
			g, gerr := workflow.PipelineGraph(bp, p)
			if gerr != nil {
				return "", gerr
			}
			wid, _, _ := common(a, ctx)
			w := &workflow.Workflow{Name: name, WorkerID: wid,
				Trigger: workflow.TriggerManual, Graph: g}
			entry := workflow.InputDefaultFromWorkflow(w)
			st, sum := x.verifyRun(w, entry)
			return jsonx.NewObject().
				Put("ok", st == workflow.RunOK).
				Put("status", st).
				Put("summary", truncateFix(sum, 1200)).JSON(), nil
		})

	fixParams := tsvc.Schema(tsvc.Obj(
		"steps", tsvc.Str("当前线性流水线步骤的 JSON 数组"),
		"cause", tsvc.Str("试跑失败摘要（第几步 / 哪个工具 / 什么病因）"),
		"taskText", tsvc.Str("原任务文本"),
		"history", tsvc.Str("已经试过的调整与结果，换行分隔，避免模型重复无效补丁"),
	), "steps", "cause")
	fix := newExperienceTool(
		"experience_fix_pipeline",
		"把试跑失败病因反馈给 LLM，产出并应用一份只改工具步骤的补丁"+
			"（drop 不可用工具 / set_args 修参数 / set_tool 换工具），返回调整后的步骤。"+
			"若病因是一次性快照 ref 失效（Unknown ref），先按快照里的 role / 名称确定性换成"+
			" find role / find text 语义定位，不劳模型也不删动作。经验提炼专用。",
		true, fixParams,
		func(a jsonx.Object, ctx *tsvc.ToolContext) (string, error) {
			steps, err := experienceStepsArg(a, x, ctx)
			if err != nil {
				return "", err
			}
			cause := strings.TrimSpace(a.Str("cause"))
			if cause == "" {
				return "", fmt.Errorf("没给试跑失败摘要，模型无从判断该修哪一步")
			}
			history := make([]string, 0, 3)
			for _, line := range strings.Split(a.Str("history"), "\n") {
				if s := strings.TrimSpace(line); s != "" {
					history = append(history, s)
				}
			}
			bp := &workflow.PipelineBlueprint{Steps: steps}
			// 与生成接口 verifyAndHeal 的 deterministicFix 同一套规则：一次性 ref 失效时
			// 直接按上次快照返回的 role/可访问名换成语义定位，不删动作、不绕过动作，
			// 也不消耗一次「问模型要补丁」（模型可能正连不上，见 3425 那次现场）。
			if isRefStaleCause(cause) {
				if next, note := relocateExperienceRefs(steps); len(next) > 0 {
					return jsonx.NewObject().Put("ok", true).
						Put("reason", note[0]).
						Put("steps", experienceStepsArray(next, true)).JSON(), nil
				}
			}
			wid, _, _ := common(a, ctx)
			patch, fixCause := x.askPipelineFix(bp, cause,
				&experienceEvidence{TaskText: a.Str("taskText")}, history, wid)
			if fixCause != "" {
				return experienceToolFailure(fixCause), nil
			}
			next, applyErr := applyPipelineFix(steps, patch)
			if applyErr != nil {
				return experienceToolFailure("补丁被拒：" + applyErr.Error()), nil
			}
			o := jsonx.NewObject().Put("ok", true).Put("reason", patch.Reason).
				Put("steps", experienceStepsArray(next, true))
			return o.JSON(), nil
		})

	return []tsvc.Tool{read, build, verify, fix}
}

func experienceToolFailure(cause string) string {
	return jsonx.NewObject().Put("ok", false).Put("cause", cause).JSON()
}

// toolBlueprint 现场读轨迹 → 整理蓝图（build 与 verify 两个工具共用）。
func (x *WorkflowExperienceHandler) toolBlueprint(a jsonx.Object,
	ctx *tsvc.ToolContext) (*workflow.PipelineBlueprint, string, error) {
	if x == nil {
		return nil, "经验提炼模块未装配", nil
	}
	wid := strings.TrimSpace(a.Str("workerId"))
	if wid == "" && ctx != nil {
		wid = strings.TrimSpace(ctx.WorkerID())
	}
	ev, err := x.collect(wid, a.Str("sessionId"), a.Str("taskId"))
	if err != nil {
		return nil, "", err
	}
	bp, cause := x.pipelineOf(ev)
	return bp, cause, nil
}

// experienceStepsArg 优先用调用方给的步骤；没给就现场从轨迹整理一份。
func experienceStepsArg(a jsonx.Object, x *WorkflowExperienceHandler,
	ctx *tsvc.ToolContext) ([]workflow.PipelineStep, error) {
	raw := strings.TrimSpace(a.Str("steps"))
	if raw == "" {
		bp, cause, err := x.toolBlueprint(a, ctx)
		if err != nil {
			return nil, err
		}
		if bp == nil {
			return nil, fmt.Errorf("整理不出流水线：%s", cause)
		}
		return bp.Steps, nil
	}
	var steps []workflow.PipelineStep
	if err := json.Unmarshal([]byte(raw), &steps); err != nil {
		return nil, fmt.Errorf("steps 不是合法的步骤 JSON 数组：%v", err)
	}
	if len(steps) == 0 {
		return nil, fmt.Errorf("steps 是空的")
	}
	for i := range steps {
		steps[i].Seq = i
	}
	return steps, nil
}

// experienceStepsArray full=false 只给模型看摘要（省 token）；full=true 一字不截，
// 因为修复工具返回的 steps 要能直接交回试跑工具重放——截断 request 会让那一轮假跑通。
func experienceStepsArray(steps []workflow.PipelineStep, full bool) jsonx.Array {
	arr := jsonx.NewArray()
	for _, s := range steps {
		args := jsonx.NewObject()
		for k, v := range s.Args {
			args.Put(k, v)
		}
		req, resp, text, result := s.Request, s.Response, s.Text, s.Result
		if !full {
			req = truncateFix(req, 200)
			resp = truncateFix(resp, 200)
			text = truncateFix(text, 120)
			// 上次这一格真实返回了什么（✓ Done / 页面标题 / 报错），是模型判断
			// 「哪些步骤其实没跑通、一次性 ref 该怎么换定位」的直接证据，别只给参数。
			result = truncateFix(result, 200)
		}
		arr.Add(jsonx.NewObject().
			Put("seq", s.Seq).Put("kind", s.Kind).Put("label", s.Label).
			Put("tool", s.Tool).Put("args", args).
			Put("request", req).Put("response", resp).Put("text", text).
			Put("result", result).Put("keptBecause", s.KeptBecause))
	}
	return arr
}

func experienceStepsJSON(steps []workflow.PipelineStep, tools, models int) string {
	return jsonx.NewObject().Put("ok", true).
		Put("steps", experienceStepsArray(steps, false)).
		Put("toolCalls", tools).Put("modelCalls", models).JSON()
}
