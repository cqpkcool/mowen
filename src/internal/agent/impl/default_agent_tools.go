// Package impl agent 主循环实现。
//
// 一次 Run 覆盖「模型回复 → 工具执行 → 把工具结果回喂模型」的完整多轮过程，
// 直到模型不再请求工具、用户取消、判定打转，或达到最大轮数。
//
// 三条硬约束：
//  1. 绝不抛异常——任何失败都收敛成 success=false 的 *ChatResult，并派发 ERROR 事件；
//     SSE 通道必须始终收到 DONE 收尾，否则前端会一直转圈。
//  2. 先落库再调模型——用户消息在调用模型之前入库，模型挂掉也不会丢用户输入。
//  3. 截断不等于结束——finish_reason=length 时自动续写，参数被截断的工具调用直接丢弃并提示模型重来。
package impl

import (
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/agent/guard"
	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// disabledToolSet 把禁用名单转成 O(1) 查询集合（空名单返回 nil）。
func disabledToolSet(names []string) map[string]bool {
	if len(names) == 0 {
		return nil
	}
	set := make(map[string]bool, len(names))
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" {
			set[n] = true
		}
	}
	return set
}

// computeToolSpecs 依据当前 req 的模式/工具策略/worker 能力配置（选中项）算出下发给模型的工具规格。
//
// 只有 worker.config（或画布节点覆盖）里【勾选】的工具会被注册，未勾选的一律不下发。
// 一旦发生收窄就输出一条日志，便于运行期直接确认「能力配置是否真的生效」。
func (a *DefaultAgent) computeToolSpecs(req *agentsvc.AgentRequest) jsonx.Array {
	var policy tsvc.ToolPolicy
	deniedN := 0
	if req.ToolPolicy != nil {
		policy = req.ToolPolicy
	} else {
		policy = tsvc.PolicyFull
		if req.ReadOnlyTools() {
			policy = tsvc.PolicyReadOnly
		}
		if dn := toolDisabledNames(req, a.tools); len(dn) > 0 {
			deniedN = len(dn)
			policy = tsvc.PolicyFilter(policy, dn)
		}
	}
	specs := a.tools.SpecsWithPolicy(policy)
	if deniedN > 0 {
		wid := ""
		if req.Worker != nil {
			wid = req.Worker.ID
		}
		log.Infof("[tool-specs] worker=%s mode=%s 按能力选中项收窄：拒绝 %d 个，注册 %d 个",
			wid, req.Mode, deniedN, specs.Size())
	}
	return specs
}

// handleToolCalls 依次执行本轮的工具调用，检测打转/停滞/取消；返回是否需终止本轮循环。
// denied 为当前生效的工具禁用黑名单（worker.config 的 tools/skills/mcp.disabled）；非空时命中工具
// 一律跳过执行并回告「已被禁用」，作为模型层已过滤后的第二道保险——即便模型仍产出被禁工具的调用，
// 也绝不会真正执行（避免「worker 没勾选却被调用」）。denied 为 nil 表示不拦截。
func (a *DefaultAgent) handleToolCalls(req *agentsvc.AgentRequest, result *agentsvc.ChatResult, out agentsvc.AgentListener, ctx *tsvc.ToolContext,
	messages *[]model.ChatMessage, toolCalls []model.ToolCall,
	fingerprints map[string]int, stagnation *guard.StagnationDetector,
	pausedTools map[string]bool, round int, denied map[string]bool,
	doom *guard.DoomLoopDetector) *roundOutcome {

	// worker 生效配置（全局默认叠加 workers.config 覆盖）：打转阈值 / 工具输出截断上限按此读取。
	effCfg := resolveContextConfig(a.config, req.Worker)
	o := &roundOutcome{}
	// 诊断日志统一 tag：AgentLoop（与引擎层 run:start / run:exit 同 tag，便于 grep 一条 run 的完整链路）。
	loopLog := common.LogOf("AgentLoop")
	wid := ""
	if req != nil && req.Worker != nil {
		wid = req.Worker.ID
	}
	// 温和终止：被暂停的工具数达到此上限仍无法推进，判定真卡死 → 硬终止（安全兜底）
	const pauseLimit = 3
	// 累计本轮回话中需要回传给 LLM 的非致命告警（在工具循环结束后统一追加）。
	feedback := []string{}
	for _, tc := range toolCalls {
		if out.Cancelled() {
			// 诊断：用户取消触发的终止。
			loopLog.Infof("[loop:guard] worker=%s session=%s reason=cancelled(用户取消) 终止本轮", wid, result.SessionID)
			o.Exit = agentsvc.EXIT_CANCELLED
			o.Cancelled = true
			break
		}
		// 工具禁用黑名单（worker 能力面板「停用项」）：命中则跳过执行，回告模型已被禁用。
		// 这是模型层过滤之外的兜底——worker 保存后立即生效，运行中任务下一轮即不会执行被停用的工具。
		if denied != nil && denied[tc.Name] {
			loopLog.Infof("[loop:skip-disabled] worker=%s session=%s tool=%s (工具已被 worker 配置禁用，跳过执行)", wid, result.SessionID, tc.Name)
			tip := "工具「" + tc.Name + "」已在 worker 配置中被禁用，本次跳过执行。如需启用请在 worker 设置中勾选该工具。"
			*messages = append(*messages, model.ToolMessage(tc.ID, tc.Name, tip))
			a.memory.AppendTool(result.SessionID, tc.ID, tc.Name, tip)
			continue
		}
		// 温和终止：已被暂停的工具不再执行，直接返回「已暂停」结果，避免重入停滞死循环
		if pausedTools[tc.Name] {
			loopLog.Infof("[loop:skip-paused] worker=%s session=%s tool=%s (已被暂停，本轮跳过执行)", wid, result.SessionID, tc.Name)
			tip := "工具「" + tc.Name + "」因连续产出相同结果已被暂停，本轮跳过执行，请改用其他工具或直接给出结论。"
			*messages = append(*messages, model.ToolMessage(tc.ID, tc.Name, tip))
			a.memory.AppendTool(result.SessionID, tc.ID, tc.Name, tip)
			continue
		}
		// 工具语义（只读/幂等 vs 变更型），用于决定「重复调用」是否构成打转。
		// 只读/幂等工具（如 browser_exec、网页读取）重复调用属正常重试，不应硬终止本轮。
		t := a.tools.Get(tc.Name)
		sem := tsvc.MUTATING
		if t != nil {
			sem = t.Semantics()
		}
		key := tc.Fingerprint()
		fingerprints[key]++
		seen := fingerprints[key]

		if seen >= effCfg.LoopThreshold() {
			if sem == tsvc.READ_ONLY {
				// 只读/幂等工具重复调用：跳过硬终止，照常执行该工具调用。
				// 停滞护栏已对只读工具豁免，循环收敛交给引擎自身的调用/时长上限，避免把
				// 浏览器类重试误判为「打转」而把整个 agent loop 中断。
			} else {
				// 诊断：变更型工具被以相同参数重复调用达到阈值 → 指纹硬护栏触发，终止本轮。
				loopLog.Warnf("[loop:guard] worker=%s session=%s reason=loop_detected(工具重复调用达护栏阈值) tool=%s count=%d threshold=%d fp=%s",
					wid, result.SessionID, tc.Name, seen, effCfg.LoopThreshold(), key)
				tip := "检测到重复调用「" + tc.Name + "」" + strconv.Itoa(seen) + " 次，已终止以避免打转。"
				a.notice(result.SessionID, out, tip)
				*messages = append(*messages, model.ToolMessage(tc.ID, tc.Name, tip))
				a.memory.AppendTool(result.SessionID, tc.ID, tc.Name, tip)
				o.Exit = agentsvc.EXIT_LOOP_DETECTED
				o.Looped = true
				break
			}
		}
		r := a.execTool(result, out, ctx, messages, tc,
			effCfg.ToolOutputLimit(), effCfg.EventOutputLimit(), effCfg.ToolOutputMiddleRatio())
		// P0-4 doom-loop 护栏：签名 = 工具名 + 参数（**不含输出**），
		// 专抓「同参数反复重试但每次输出略有不同」的真打转——那类情况 StagnationDetector 永远命中不了。
		if doom != nil {
			if streak, hit := doom.Observe(tc, sem); hit {
				tip := doom.FeedbackMessage(tc, streak)
				loopLog.Infof("[loop:doom-loop] worker=%s session=%s tool=%s streak=%d action=%s",
					wid, result.SessionID, tc.Name, streak, doom.Action())
				if doom.IsPause() {
					// 与停滞暂停同构：暂停该工具，下一轮起跳过执行（本轮已执行，不重复回写 tool 结果）。
					pausedTools[tc.Name] = true
					tip = "⏸️ 工具「" + tc.Name + "」已暂时禁用：连续 " + strconv.Itoa(streak) +
						" 次用完全相同的参数调用，已给模型一次换路机会。"
					out.OnEvent(agentsvc.Of(agentsvc.STAGNATION_PAUSED, "message", tip, "tool", tc.Name, "streak", streak))
					a.memory.AppendNotice(result.SessionID, tip)
				}
				feedback = append(feedback, tip)
			}
		}
		// 停滞护栏：使用 StagnationDetector 判定（签名含参数指纹+输出）。只读工具已在上游豁免。
		v := stagnation.Observe(tc, r, sem)

		// streak=2（首次检测到工具重复）：渲染前端可见告警（含工具/参数/输出预览），不再只写后端日志
		if v.DiagInfo != "" && !v.Skipped {
			tip := "⚠️ 工具停滞预警（第 " + strconv.Itoa(round) + " 轮）\n" + guard.FeedbackMessage(tc, v.Streak)
			out.OnEvent(agentsvc.Of(agentsvc.STAGNATION_WARNING, "message", tip, "tool", tc.Name, "streak", v.Streak, "round", round))
			a.memory.AppendNotice(result.SessionID, tip)
		}

		if v.Stagnated {
			// 温和终止：优先「暂停该工具 + 给模型一次换路机会」，而非直接杀掉整个任务
			if guard.ShouldHardTerminateOnStagnation(len(pausedTools), pauseLimit) {
				// 诊断：多个工具已被暂停仍无法推进 → 停滞硬终止。
				loopLog.Warnf("[loop:guard] worker=%s session=%s reason=stagnation(工具连续相同结果停滞,硬终止) tool=%s streak=%d paused=%d",
					wid, result.SessionID, tc.Name, v.Streak, len(pausedTools))
				tip := "⛔ 工具停滞已终止：检测到连续 " + strconv.Itoa(v.Streak) + " 次工具「" + tc.Name +
					"」产出完全相同的结果，且已有多个工具被暂停仍无法推进，已终止本轮。"
				out.OnEvent(agentsvc.Of(agentsvc.STAGNATION_ABORT, "message", tip, "tool", tc.Name, "streak", v.Streak))
				a.memory.AppendNotice(result.SessionID, tip)
				*messages = append(*messages, model.ToolMessage(tc.ID, tc.Name, tip))
				a.memory.AppendTool(result.SessionID, tc.ID, tc.Name, tip)
				o.Exit = agentsvc.EXIT_STAGNATION
				o.Looped = true
				break
			}
			// 暂停该工具 + 注入换路提示，continue 给模型下一轮恢复机会（不终止任务）
			pausedTools[tc.Name] = true
			loopLog.Infof("[loop:stagnation-paused] worker=%s session=%s tool=%s streak=%d paused=%d (暂停该工具，给模型一次换路机会)",
				wid, result.SessionID, tc.Name, v.Streak, len(pausedTools))
			pauseTip := "⏸️ 工具「" + tc.Name + "」已暂时禁用：检测到连续 " + strconv.Itoa(v.Streak) +
				" 次调用产出完全相同的结果，已给模型一次换路机会（已暂停 " + strconv.Itoa(len(pausedTools)) + " 个工具）。"
			out.OnEvent(agentsvc.Of(agentsvc.STAGNATION_PAUSED, "message", pauseTip, "tool", tc.Name, "streak", v.Streak))
			a.memory.AppendNotice(result.SessionID, pauseTip)
			*messages = append(*messages, model.ToolMessage(tc.ID, tc.Name, pauseTip))
			a.memory.AppendTool(result.SessionID, tc.ID, tc.Name, pauseTip)
			feedback = append(feedback, pauseTip)
			continue
		} else if v.NeedsFeedback {
			// 尚未达硬阈值，但已连续重复 —— 注入可操作告警让 LLM 下一轮自愈（不终止）
			feedback = append(feedback, guard.FeedbackMessage(tc, v.Streak))
		}
	}
	// 工具循环结束后，把告警作为一条 user 消息追加（位于全部 tool 结果之后）。
	if len(feedback) > 0 && !o.Looped && !o.Cancelled {
		w := strings.Join(feedback, "\n\n")
		*messages = append(*messages, model.UserMessage(w))
		a.notice(result.SessionID, out, "触发停滞提前反馈（连续重复，已提示 LLM 自愈）："+w)
	}
	return o
}

// execTool 执行一次工具调用并回喂模型上下文。
//
// middleRatio 中段截断时「头部占比」的生效值（0 = 退回纯头部截断，等价旧 clip 行为）；
// 取 worker 生效配置（全局默认叠加 workers.config 覆盖），与 toolOutputLimit 同口径。
func (a *DefaultAgent) execTool(result *agentsvc.ChatResult, out agentsvc.AgentListener, ctx *tsvc.ToolContext,
	messages *[]model.ChatMessage, tc model.ToolCall, toolOutputLimit, eventOutputLimit, middleRatio int) tsvc.ToolResult {
	args := tc.Args()
	out.OnEvent(agentsvc.Of(agentsvc.TOOL_START, "id", tc.ID, "name", tc.Name, "args", args))
	a.dbg.Event(result.SessionID, "tool_start", "id", tc.ID, "name", tc.Name)

	r := a.tools.Invoke(tc.Name, args, ctx)
	result.ToolsCalled = append(result.ToolsCalled, tc.Name)

	// 防失忆 C1：把**完整原文**写入无损副仓，必须在截断之前。
	// 一旦用截断后的版本入库，被砍掉的部分就永久拿不回来了——后续「按意图召回」因此失去意义。
	// 配置取全局值（ai.context.archiveEnabled）：本调用点拿不到 worker 句柄，
	// 且「是否存档」属运维开关而非每员工差异化调参项，用全局配置语义更清晰。
	a.archiveToolOutput(result.SessionID, tc.ID, tc.Name, tc.Arguments, r.Output, a.config)

	// 工具结果截断取 worker 生效值（全局默认叠加 workers.config 覆盖），使 worker 弹窗配置生效。
	// P0-1：按工具语义分类型截断——终端/日志类保头 + 保尾（尾部是失败原因），
	// 代码/文档类保头。旧实现 clip() 一律保头丢尾，模型永远看不到错误堆栈，只能反复重跑同一条命令。
	forModel := buildmessage.TruncateToolOutput(r.Output, toolOutputLimit, buildmessage.ToolTruncateMode(tc.Name), middleRatio)
	a.memory.AppendTool(result.SessionID, tc.ID, tc.Name, forModel)
	*messages = append(*messages, model.ToolMessage(tc.ID, tc.Name, forModel))

	out.OnEvent(agentsvc.Of(agentsvc.TOOL_END,
		"id", tc.ID,
		"name", tc.Name,
		"ok", r.Ok,
		"durationMs", r.DurationMs,
		"output", clip(r.Output, eventOutputLimit)))
	a.dbg.Event(result.SessionID, "tool_end", "id", tc.ID, "name", tc.Name,
		"ok", r.Ok, "durationMs", r.DurationMs)
	return r
}

// workingDirOf worker 的工作目录；未指定时按 worker 名分配 ./.mowen/workspace/<拼音大写>。
func (a *DefaultAgent) workingDirOf(w *daosvc.Worker) string {
	var raw, name string
	if w != nil {
		raw = w.WorkingDir
		name = w.Name
	}
	return common.ResolveWorkerWorkingDir(raw, name, a.config.Workspace())
}

// toolDisabledNames 返回当前 worker（或画布节点）不应下发给模型的工具清单。
//
// 白名单语义（只按选中项注册）：运行期只读取 worker.config / 节点覆盖里保存的能力配置，
// 不再读取全局 ai.worker.defaults。能力配置解析为「拒绝清单」逻辑见
// effectiveWorkerCapabilityConfig：
//   - 含 selected 数组（白名单）：仅 selected 中的工具允许，其余（含注册表里存在但不在
//     selected 的工具）一律拒绝——即「只按选中项构建注册数据」。
//   - 兼容旧黑名单 disabled 数组：disabled 中的工具拒绝。
//   - enabled=false：该类别全部拒绝。
//   - 类别未配置（无 selected 也无 disabled）：向后兼容，全部允许。
func toolDisabledNames(req *agentsvc.AgentRequest, tools tsvc.ToolRegistry) []string {
	if req == nil || req.Worker == nil {
		return nil
	}
	cfg := effectiveWorkerCapabilityConfig(req.Worker.ConfigJSON(), tools)
	denied := make([]string, 0)
	for _, key := range []string{"tools", "skills", "mcp"} {
		arr := cfg.Obj(key).Arr("disabled")
		for i := 0; i < arr.Size(); i++ {
			if n := strings.TrimSpace(arr.Str(i)); n != "" {
				denied = append(denied, n)
			}
		}
	}
	return denied
}
