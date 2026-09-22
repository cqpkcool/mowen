package nodes

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/e2erun"
)

// E2EExecutor 浏览器自动化 E2E 测试节点（**无节点内循环**）：
// 基于「上游节点真实产出的文件清单」让模型写一份确定性 spec 脚本，脚本由 e2erun 包驱动真实浏览器
// 执行并解析结构化结果；判据是「执行结果」而非模型自述。测试不通过则写回失败明细，由下游 branch
// 按 verdict 路由回 model 修复重测，直到通过 / 跳过 / 达迭代上限收敛。
//
// 一次执行只做一件事，两阶段由「spec 是否已在盘上」区分：
//   - ask：模型还没给 spec → 主会话一次模型调用，产出的工具调用**原样交给画布 [执行工具] 节点**
//     （ctx.SetLastToolCalls + 「测试收敛」branch 的 toolcalls:any 边），本节点不执行任何工具；
//   - run：spec 已在盘上 → 零模型调用，只跑 runner 并按断言结果定 verdict。
//
// 为什么不把 ModelStep+ToolStep 塞进本节点（旧实现）：那会另起一个独立 eval 会话、监听器传
// agentsvc.NOOP，写盘与修复既不落 node_run、也不发实时轨迹帧、还不计入调用次数——「E2E 节点
// 什么都没干」就是这么来的。摊成画布上的 [执行工具] 节点后，每一步都有 node_run、耗时与逐条结果。
//
// 三层护栏（防空转 / 防假通过）：
//  1. 零成本闸门（A 闸门）：本轮未产出任何可测产物 → 第一次置 **fail** 回炉（把「先去实现、
//     把文件写下来」喂回 model），第二次起才零成本 skipped——既不放过「什么都没实现却报完成」，
//     也不把 hello 这类纯问答任务拖进实现回环；
//  2. 环境闸门（P0）：本机无浏览器运行时（node/Chrome/playwright-core）→ 显式 skipped，
//     不伪装通过、不发起 LLM；
//  3. 迭代上限：按节点累计「进入本节点的次数」，达限强制收敛（skipped + 清空工具调用信号）；
//     另有 specAskAllowance 限制「催 spec」的次数（每次催都要真烧一次模型调用）。
//
// 收敛判据（P1）：由 e2e 测试 verdict 驱动「测试收敛」branch（pass/skip→end，fail→回 model 修复，
// 要来的工具调用→交 [执行工具] 落盘），不再依赖「本轮是否产出工具调用」间接信号——测没测、
// 过没过在画布上一目了然。
type E2EExecutor struct {
	// Probe / RunSpec 可注入（测试用）；生产为 nil 时回落 e2erun 真实实现。
	Probe   func() e2erun.EnvReport
	RunSpec func(e2erun.RunSpecRequest) (*e2erun.RunResult, error)
}

// defaultMaxE2EIterations 「配置缺失时的兜底」上限（正常路径由 ai.agent.e2eMaxIterations 配置决定，
// 默认 12，见 config/resources/ai-default-specs.properties）。
const defaultMaxE2EIterations = 12

// noArtifactReason A 闸门的根因原文：首轮 fail 与二轮 skip 共用同一句，避免两处文案漂移。
const noArtifactReason = "本轮未产出任何可测产物（无 write_file/create_files/search_replace/browser_* 调用），浏览器 E2E 无对象"

// noArtifactRetryAllowance A 闸门允许「回炉补实现」的次数：第 1 次置 fail、把「先去写文件」喂回
// model，超过后放行 skip。上限=1 的含义是「最多为『什么都没实现』买单一轮」——纯问答任务
// （hello）最多多走一次模型生成就结束，不会滚进实现回环；这正是当初加 A 闸门（R-18）要防的情形。
const noArtifactRetryAllowance = 1

// specAskAllowance 允许「向模型要一份 spec」的次数。要过一次仍没有 spec（工具被裁掉 / 模型不写文件）
// 就不再催第二遍，直接按未覆盖 skipped 收尾：内循环拆掉后，催 spec 是要花真金白银的模型调用的，
// 无配额地催等于把旧实现的空转搬到画布上。
const specAskAllowance = 1

func (e *E2EExecutor) Type() string { return loopdao.LoopNodeE2E }

func (e *E2EExecutor) probe() e2erun.EnvReport {
	if e.Probe != nil {
		return e.Probe()
	}
	return e2erun.ProbeEnv()
}

func (e *E2EExecutor) runSpec(req e2erun.RunSpecRequest) (*e2erun.RunResult, error) {
	if e.RunSpec != nil {
		return e.RunSpec(req)
	}
	return e2erun.RunSpec(req)
}

func (e *E2EExecutor) Execute(ctx *NodeContext) (string, string, error) {
	last := ctx.LastOutputVal()

	// R-18·A 闸门（零成本）：本轮从未产出任何可测产物（无 write_file/create_files/
	// search_replace/browser_* 调用），浏览器 E2E 无对象可测——两条路径都不建 eval 会话、不发 LLM：
	//   第 1 次命中 → 置 **fail** 并把「先去实现、把文件写下来」喂回 model（fail 边驱动重测）。
	//     旧行为是直接 skip，于是「model 一次没写文件 → 测试被零成本跳过 → 画布报完成」，
	//     用户看到的正是「没有工具执行、也没写 e2e 代码」的空画布。
	//   第 2 次起 → 保留 skip：这就是纯问答 / 纯分析任务的白名单，hello 不会被拖进实现回环。
	if ctx.ArtifactsProduced != nil && !*ctx.ArtifactsProduced {
		if strike := ctx.E2EState.BumpNoArtifact(ctx.Node.ID); strike <= noArtifactRetryAllowance {
			return e.gateNoArtifactBackToModel(ctx, last, strike)
		}
		j := &Judgment{
			Skipped:    true,
			SkipReason: noArtifactReason + "，已回炉要求实现过一次仍未产出，按纯问答/纯分析任务零成本跳过",
		}
		normalizeJudgment(j)
		ctx.SetLastJudge(j)
		ctx.SetLastToolCalls(nil)
		b, _ := json.Marshal(j)
		ctx.NodeRun.JudgeJSON = string(b)
		recordE2EGate(ctx, j.SkipReason)
		ctx.NodeRun.Output = last
		ctx.MarkDone(last)
		return last, "passed", nil
	}

	// 环境闸门（P0）：浏览器运行时不可用 → 显式 skipped，不伪装通过、不发起 LLM（属永久条件，不消耗迭代）。
	env := e.probe()
	if !env.OK {
		j := &Judgment{
			Skipped:    true,
			SkipReason: "浏览器运行时不可用，E2E 无法执行：" + env.Reason,
		}
		normalizeJudgment(j)
		ctx.SetLastJudge(j)
		ctx.SetLastToolCalls(nil)
		b, _ := json.Marshal(j)
		ctx.NodeRun.JudgeJSON = string(b)
		recordE2EGate(ctx, j.SkipReason)
		out := last + "\n\n[E2E] 跳过：浏览器运行时不可用（" + env.Reason + "）。"
		ctx.NodeRun.Output = out
		ctx.MarkDone(out)
		common.LogOf("E2E").Warnf("[e2e:env] run=%s node=%s 浏览器运行时不可用，跳过：%s", ctx.Run.ID, ctx.Node.ID, env.Reason)
		return out, "passed", nil
	}

	// 迭代计数（run 级共享，按 nodeID 维度）与上限。达限强制收敛：不再发起任何 LLM 调用，
	// 置 skipped 判定并清空工具调用信号，使下游「测试收敛」branch 走「结束」。
	iter := ctx.E2EState.BumpE2EIteration(ctx.Node.ID)
	maxIter := e2eMaxIterations(ctx.Node, ctx.E2EState.Max())
	if iter > maxIter {
		j := &Judgment{
			Skipped:    true,
			SkipReason: fmt.Sprintf("E2E 测试迭代已达上限 %d 轮，强制收敛结束（防测试自环空转）；如需继续请提高节点 maxIterations 配置", maxIter),
		}
		normalizeJudgment(j)
		ctx.SetLastJudge(j)
		ctx.SetLastToolCalls(nil)
		b, _ := json.Marshal(j)
		ctx.NodeRun.JudgeJSON = string(b)
		recordE2EGate(ctx, j.SkipReason)
		out := last + "\n\n[E2E] 测试迭代已达上限 " + strconv.Itoa(maxIter) + " 轮，强制收敛结束。"
		ctx.NodeRun.Output = out
		ctx.MarkDone(out)
		common.LogOf("E2E").Warnf("[e2e:cap] run=%s node=%s iter=%d > max=%d 强制收敛",
			ctx.Run.ID, ctx.Node.ID, iter, maxIter)
		return out, "passed", nil
	}

	// spec 路径由 run 决定（模型必须写到这个绝对路径，runner 只认这一个）。
	specPath, serr := e2erun.SpecPath(ctx.Run.ID)
	if serr != nil {
		ctx.MarkError(serr.Error())
		return "", "error", nil
	}

	// 构造待产清单 + baseURL（有 HTML 入口则起静态服务，否则 file:// 兜底）。
	// specPath 必须从清单里排除：ask 阶段之后 spec 自己也躺在产出清单里（write_file 写的），
	// 但它是测试工具、不是测试对象，留着会把「待测产物」污染成一个无关的 js 文件。
	manifest, baseURL, stop, mErr := e.prepareArtifacts(ctx, specPath)
	if stop != nil {
		defer stop()
	}
	if mErr != nil {
		common.LogOf("E2E").Warnf("[e2e] 起静态服务失败，改用 file:// 兜底：%v", mErr)
	}

	// 两阶段（2026-09-22 拆掉节点内循环）：spec 还没落盘 → 向模型「要」；已在盘上 → 真跑浏览器。
	if _, statErr := os.Stat(specPath); statErr != nil {
		return e.phaseAskSpec(ctx, last, specPath, manifest, baseURL, iter, maxIter)
	}
	return e.phaseRunSpec(ctx, last, specPath, manifest, baseURL, env, iter, maxIter)
}

// phaseAskSpec 「要 spec」阶段：本节点唯一的一次模型调用，且走**主会话**。
//
// 关键约束（这次改造的全部内容）：模型产出的工具调用**不在本节点内执行**，而是原样交给画布上的
// [执行工具] 节点（ctx.SetLastToolCalls + 「测试收敛」branch 的 toolcalls:any 边）。旧实现在这里
// 自建独立 eval 会话并 evalLS.ToolStep(calls)，监听器还是 agentsvc.NOOP——写盘与修复既不落
// node_run、不发实时轨迹帧、不计入 calls，用户看到的「E2E 节点什么都没干」正是这么来的。
// 现在「谁写了 spec」是轨迹里一个独立的 [执行工具] 节点，带耗时与逐条结果。
func (e *E2EExecutor) phaseAskSpec(ctx *NodeContext, last, specPath, manifest, baseURL string, iter, maxIter int) (string, string, error) {
	// 只催一次：上一轮已经要过 spec 却仍没落盘，说明模型不配合或工具被裁掉，再要一遍只会多烧
	// 一次调用。按「未覆盖」skipped 收尾（skipped→pass 边正常结束，不撞迭代上限）。
	if iter > specAskAllowance {
		reason := "已请求模型用 write_file 把 spec 写到 " + specPath + "，文件始终未出现（工具被禁用 / 模型未执行），按未覆盖收尾"
		j := &Judgment{Skipped: true, SkipReason: reason}
		normalizeJudgment(j)
		ctx.SetLastJudge(j)
		ctx.SetLastToolCalls(nil)
		b, _ := json.Marshal(j)
		ctx.NodeRun.JudgeJSON = string(b)
		recordE2EGate(ctx, reason)
		out := last + "\n\n[E2E] 跳过：" + reason
		ctx.NodeRun.Output = out
		ctx.MarkDone(out)
		common.LogOf("E2E").Warnf("[e2e:nospec] run=%s node=%s iter=%d spec 始终未落盘，按未覆盖收尾",
			ctx.Run.ID, ctx.Node.ID, iter)
		return out, "passed", nil
	}

	if ctx.Calls != nil {
		*ctx.Calls++
	}
	// 本节点的角色/提示词/工具白名单生效（与 model、tools 节点同范式：每个节点自己应用一次覆盖）。
	ctx.ApplyNodeOverride(NodeModelOverride(ctx.Node, ctx.Req.Model))
	// 实时可见：流式帧归位到本节点，且请求组装完即落库 request_json（模型卡在生成中也能看到吃了什么）。
	if tagger, ok := ctx.LS.(agentsvc.NodeTaggingSession); ok {
		tagger.SetCurNode(ctx.Node.ID, ctx.Node.Type, ctx.Step)
		defer tagger.ClearCurNode()
	}
	if h, ok := ctx.LS.(modelSubmitHookable); ok {
		h.SetOnModelSubmit(func(req *model.ChatRequest) {
			if req == nil || ctx.NodeRun == nil {
				return
			}
			ctx.NodeRun.RequestJSON = req.ToJSON().JSON()
			ctx.PersistNow()
		})
		defer h.SetOnModelSubmit(nil)
	}

	prevSummary := ""
	if ctx.E2EState != nil {
		prevSummary = ctx.E2EState.LastSummary[ctx.Node.ID]
	}
	prompt := e2ePrompt(e2ePromptArgs{
		LastOutput: last, Task: ctx.Task, Iter: iter, MaxIter: maxIter,
		Manifest: manifest, SpecPath: specPath, BaseURL: baseURL, PrevSummary: prevSummary,
	})
	resp, err := ctx.LS.ModelStep(prompt)
	// 「模型到底收到了什么」是排查「E2E 为什么没测起来」的第一手证据，失败路径同样要落。
	recordE2ERequest(ctx, ctx.LS)
	if err != nil {
		ctx.MarkError(err.Error())
		return "", "error", nil
	}
	if resp == nil {
		ctx.MarkError("模型返回空响应")
		return "", "error", nil
	}
	recordE2EResponse(ctx, resp, specPath, iter, maxIter)
	// 注意：本节点全程不回写 LastOutput——它是节点间的数据通道，测试对象必须恒定指向上游产出
	// （与 judge/validate 同范式），自身结论只写 NodeRun.Output 供详情面板展示。
	ctx.NodeRun.Output = resp.Content

	if len(resp.ToolCalls) == 0 {
		// 没给工具调用：按模型自述的 skipped / 「无 spec」收尾，交给 verdict 路由（不催、不判 fail）。
		j := buildE2EJudgment(nil, nil, resp.Content)
		applyPassScore(ctx.Node, j)
		normalizeJudgment(j)
		ctx.SetLastJudge(j)
		ctx.SetLastToolCalls(nil)
		b, _ := json.Marshal(j)
		ctx.NodeRun.JudgeJSON = string(b)
		out := resp.Content + "\n\n" + e2eResultSummary(nil, j, nil)
		ctx.NodeRun.Output = out
		ctx.MarkDone(out)
		return out, "passed", nil
	}

	names := make([]string, 0, len(resp.ToolCalls))
	for _, c := range resp.ToolCalls {
		names = append(names, c.Name)
	}
	ask := fmt.Sprintf("已把写 spec 的 %d 个工具调用（%s）交给画布 [执行工具] 节点落盘，spec 就位后本节点真跑浏览器并按执行结果判定",
		len(resp.ToolCalls), strings.Join(names, ", "))
	// fail 而非 pass：这一轮还没测过任何东西，不能报「通过」。真正决定去哪条边的是「测试收敛」
	// 出边的 seq（tools=1 先于 model=2，两轮同命中时先交工具）；fail 边（→model）是「画布上
	// 没有工具节点或工具调用为空」时的兜底。
	j := &Judgment{Pass: false, Issues: []string{ask}}
	ctx.SetLastJudge(j)
	ctx.SetLastToolCalls(resp.ToolCalls)
	b, _ := json.Marshal(j)
	ctx.NodeRun.JudgeJSON = string(b)
	out := resp.Content + "\n\n[E2E] " + ask
	ctx.NodeRun.Output = out
	ctx.MarkDone(out)
	common.LogOf("E2E").Infof("[e2e:ask] run=%s node=%s iter=%d 交画布执行 %d 个工具调用（%s）",
		ctx.Run.ID, ctx.Node.ID, iter, len(resp.ToolCalls), strings.Join(names, ","))
	return out, "passed", nil
}

// phaseRunSpec 「跑测试」阶段：零模型调用，只驱动 runner 执行已落盘的 spec 并按结果判定。
func (e *E2EExecutor) phaseRunSpec(ctx *NodeContext, last, specPath, manifest, baseURL string, env e2erun.EnvReport, iter, maxIter int) (string, string, error) {
	// tools 节点执行完不清空工具调用信号（它等下一 model 覆盖），而本节点之后是按 verdict 选边的
	// 「测试收敛」branch、其首条规则正是 toolcalls:any→[执行工具]。这里不清，spec 一落盘就
	// tools→model→e2e→tools 永远绕圈。
	ctx.SetLastToolCalls(nil)

	res, runErr := e.runSpecIfPresent(ctx.Node, specPath, baseURL, env)
	j := buildE2EJudgment(res, runErr, last)
	applyPassScore(ctx.Node, j)
	normalizeJudgment(j)
	ctx.SetLastJudge(j)
	if ctx.Reflect != nil {
		ctx.Reflect.Record(ctx.Node.ID, judgeSource(ctx.Node, "e2e"), j, ctx.Step)
	}
	b, _ := json.Marshal(j)
	ctx.NodeRun.JudgeJSON = string(b)
	// 本轮没有模型调用，resp 传 nil：responseJson 仍要落（artifacts / specWritten / 迭代轮次
	// 是详情面板「待测产物清单」一节的唯一来源）。
	recordE2EResponse(ctx, nil, specPath, iter, maxIter)

	summary := e2eResultSummary(res, j, runErr)
	out := last + "\n\n" + summary
	ctx.NodeRun.Output = out
	if ctx.E2EState != nil {
		ctx.E2EState.LastSummary[ctx.Node.ID] = summary
	}
	// 失败摘要投给下一次模型生成：e2e→branch→model 的修复回环走 PendingInject（Reflexion 归因贯通）。
	if ctx.Reflect != nil && !j.Pass && !j.Skipped {
		ctx.Inject(ctx.Reflect.Render())
	} else if !j.Pass && !j.Skipped {
		ctx.Inject(summary)
	}
	ctx.MarkDone(out)
	common.LogOf("E2E").Infof("[e2e:run] run=%s node=%s iter=%d 执行 spec=%s pass=%v skipped=%v",
		ctx.Run.ID, ctx.Node.ID, iter, specPath, j.Pass, j.Skipped)
	return out, "passed", nil
}

// gateNoArtifactBackToModel A 闸门首次命中：置 fail（不是 skip），并把「先去实现、用工具把文件写下来」
// 走已有的 Reflexion 通道喂回 model 节点，由「测试收敛」branch 的 fail 边驱动重测。
//
// 三条约束：
//   - 零成本照旧：不建 eval 会话、不发 LLM、不计入测试迭代上限（这次什么都没测，不该占测试额度）；
//   - 不污染 LastOutput：与其余路径同范式，自身结论只写 NodeRun.Output 供详情面板展示；
//   - 节点状态仍是 passed：判定结果走 judgeJson/verdict，节点本身执行成功，失败由 branch 表达。
func (e *E2EExecutor) gateNoArtifactBackToModel(ctx *NodeContext, last string, strike int) (string, string, error) {
	ask := noArtifactReason + "。请先用工具（write_file / create_files / search_replace）把要交付的文件真实写入工作区，再回来跑 E2E 测试。"
	j := &Judgment{Pass: false, Issues: []string{ask}}
	ctx.SetLastJudge(j)
	ctx.SetLastToolCalls(nil)
	b, _ := json.Marshal(j)
	ctx.NodeRun.JudgeJSON = string(b)
	recordE2EGate(ctx, ask)

	inject := ""
	if ctx.Reflect != nil {
		ctx.Reflect.Record(ctx.Node.ID, judgeSource(ctx.Node, "e2e"), j, ctx.Step)
		inject = ctx.Reflect.Render()
	}
	if inject == "" {
		inject = ask
	}
	ctx.Inject(inject)

	out := last + "\n\n[E2E] 不通过：本轮无任何可测产物，已把「先实现并写出文件」回喂上游模型（再空转一次将按纯问答任务跳过）。"
	ctx.NodeRun.Output = out
	ctx.MarkDone(out)
	common.LogOf("E2E").Warnf("[e2e:noartifact] run=%s node=%s strike=%d 无产物，置 fail 回炉 model",
		ctx.Run.ID, ctx.Node.ID, strike)
	return out, "passed", nil
}

// recordE2ERequest 把 eval 会话最近一次组装出的请求落到 NodeRun.RequestJSON。
// 会话不支持探测（测试桩）时静默跳过——落库纯属可观测性，不得影响执行。
func recordE2ERequest(ctx *NodeContext, ls agentsvc.LoopSession) {
	if ctx == nil || ctx.NodeRun == nil || ls == nil {
		return
	}
	exp, ok := ls.(lastRequestExposer)
	if !ok {
		return
	}
	if req := exp.LastRequest(); req != nil {
		ctx.NodeRun.RequestJSON = req.ToJSON().JSON()
	}
}

// recordE2EResponse 组装并落库 e2e 节点的 responseJson。
//
// 键口径与前端 app.js 的 e2e 分支一一对应（契约测试 TestStaticE2EResponseKeysRendered 双向钉住）：
//   - artifacts：本轮真实待测清单（由 tools 节点从工具参数别名表收集，见 nodes/tools.go）；
//   - artifactCalls：本次 eval 每个工具调用的 name + 它写入 / 创建的路径（Go 侧解析，前端不再猜参数名）；
//   - specWritten：模型是否按指示把 spec 落到了 specPath（决定「真跑了浏览器」还是「只给了结论」）；
//   - iteration / maxIterations：第几轮测试迭代，供排查自环收敛。
func recordE2EResponse(ctx *NodeContext, resp *model.ChatResponse, specPath string, iter, maxIter int) {
	if ctx == nil || ctx.NodeRun == nil {
		return
	}
	o := jsonx.NewObject()
	if resp != nil {
		o = resp.ToJSON()
	}
	arts := jsonx.NewArray()
	for _, p := range ctx.ArtifactsVal() {
		// spec 脚本自己不算待测产物（它是测试工具）：ask 阶段之后它就躺在 tools 节点收的清单里，
		// 不剔除的话面板会报「产物 = 那个 spec 文件」，看起来像测了个寂寞。
		if specPath != "" && filepath.Clean(p) == filepath.Clean(specPath) {
			continue
		}
		arts.Add(p)
	}
	o.Put("artifacts", arts)

	tcs := jsonx.NewArray()
	if resp != nil {
		for _, c := range resp.ToolCalls {
			paths := jsonx.NewArray()
			for _, p := range artifactPaths(c) {
				paths.Add(p)
			}
			item := jsonx.NewObject()
			item.Put("name", c.Name)
			item.Put("paths", paths)
			tcs.Add(item)
		}
	}
	o.Put("artifactCalls", tcs)

	_, statErr := os.Stat(specPath)
	o.Put("specWritten", statErr == nil)
	o.Put("specPath", specPath)
	o.Put("iteration", iter)
	o.Put("maxIterations", maxIter)
	ctx.NodeRun.ResponseJSON = o.JSON()
}

// recordE2EGate 早退闸门（零产物回炉 fail / 零产物 skip / 浏览器环境不可用 / 迭代达限）下也落一份
// responseJson。不落的话详情面板的「待测产物清单」会显示成「本轮无待测产物」——把「有产物但没开测」
// 误报成「没有产物」，正是这次要修的可见性缺口。
func recordE2EGate(ctx *NodeContext, reason string) {
	if ctx == nil || ctx.NodeRun == nil {
		return
	}
	o := jsonx.NewObject()
	arts := jsonx.NewArray()
	for _, p := range ctx.ArtifactsVal() {
		arts.Add(p)
	}
	o.Put("artifacts", arts)
	o.Put("skippedBeforeModel", true)
	o.Put("skipReason", reason)
	ctx.NodeRun.ResponseJSON = o.JSON()
}

// prepareArtifacts 由产出清单推导待测信息：列出绝对路径，若有 HTML 入口则起静态服务拿 baseURL。
// 返回 (manifest 文本, baseURL, stop 函数, 起服务错误)。baseURL 为空时提示模型用 file:// 绝对路径。
// exclude 是必须从清单里剔除的路径（调用方传 specPath：spec 脚本是测试工具不是测试对象）。
func (e *E2EExecutor) prepareArtifacts(ctx *NodeContext, exclude string) (string, string, func(), error) {
	var arts []string
	for _, p := range ctx.ArtifactsVal() {
		if exclude != "" && filepath.Clean(p) == filepath.Clean(exclude) {
			continue
		}
		arts = append(arts, p)
	}
	var htmlFiles []string
	for _, a := range arts {
		low := strings.ToLower(a)
		if strings.HasSuffix(low, ".html") || strings.HasSuffix(low, ".htm") {
			htmlFiles = append(htmlFiles, a)
		}
	}
	var baseURL string
	var stop func()
	var mErr error
	if len(htmlFiles) > 0 {
		root := filepath.Dir(htmlFiles[0])
		baseURL, stop, mErr = e2erun.ServeDir(root)
	}

	var sb strings.Builder
	sb.WriteString("【待测产物清单（绝对路径）】\n")
	if len(arts) == 0 {
		sb.WriteString("（本轮无具体产出文件，仅上游文本产出）\n")
	} else {
		for _, a := range arts {
			sb.WriteString("- " + a + "\n")
		}
	}
	if baseURL != "" && len(htmlFiles) > 0 {
		sb.WriteString("\n【可测入口】已为产出目录起静态服务：\n")
		sb.WriteString("baseURL = " + baseURL + "\n")
		sb.WriteString("首页 = " + baseURL + filepath.Base(htmlFiles[0]) + "\n")
		sb.WriteString("（相对资源 css/js 会经该服务加载；spec 中可用 goto(baseURL + 相对路径) 打开其他页面）\n")
	} else if len(htmlFiles) > 0 {
		sb.WriteString("\n（静态服务启动失败，请用 file:// 绝对路径直接打开产出文件：spec 中 goto('file://' + 绝对路径)）\n")
	} else {
		sb.WriteString("\n（无 HTML 入口，可用 file:// 绝对路径直接打开产出文件验证：spec 中 goto('file://' + 绝对路径)）\n")
	}
	return sb.String(), baseURL, stop, mErr
}

// runSpecIfPresent 仅当模型按指示把 spec 写入 specPath 时才执行；否则返回 (nil, nil)，
// 交由 buildE2EJudgment 回退到「解析模型结论 / 视为无 spec」。
func (e *E2EExecutor) runSpecIfPresent(n *loopdao.LoopNode, specPath, baseURL string, env e2erun.EnvReport) (*e2erun.RunResult, error) {
	if _, err := os.Stat(specPath); err != nil {
		return nil, nil
	}
	shot := specPath + ".png"
	return e.runSpec(e2erun.RunSpecRequest{
		SpecPath:       specPath,
		BaseURL:        baseURL,
		Env:            env,
		TimeoutMs:      e2eSpecTimeoutMs(n),
		ScreenshotPath: shot,
	})
}

// e2eSpecTimeoutMs 生效的 spec 执行上限（毫秒）：节点 WorkConfigJSON.timeoutMs（>0）优先，
// 否则回落 e2erun 的默认。断言多 / 页面重的产物需要更长的跑测时间——写死上限会让复杂 spec
// 永远跑不完，并被 buildE2EJudgment 当成「基础设施问题」静默跳过，反而比失败更危险。
func e2eSpecTimeoutMs(n *loopdao.LoopNode) int {
	if n == nil || n.WorkConfigJSON == "" {
		return e2erun.DefaultSpecTimeoutMs
	}
	var cfg struct {
		TimeoutMs int `json:"timeoutMs"`
	}
	if err := json.Unmarshal([]byte(n.WorkConfigJSON), &cfg); err != nil || cfg.TimeoutMs <= 0 {
		return e2erun.DefaultSpecTimeoutMs
	}
	return cfg.TimeoutMs
}

// buildE2EJudgment 由 runner 结果 / 模型结论构造判定三态。优先级：spec 执行结果 > 模型 skipped 结论。
//   - runner 自身出错（res.OK=false）或基础设施问题 → 视为 skipped（终止，避免误判 fail 触发无限回环）；
//   - spec 断言全过 → pass；有失败 → fail（收集 failures / consoleErrors / pageErrors 为 issues）；
//   - 无 spec 文件 → 解析模型结论，若为 skipped 则跳过，否则视为「未产出可测 spec」跳过。
func buildE2EJudgment(res *e2erun.RunResult, runErr error, modelContent string) *Judgment {
	j := &Judgment{}
	if runErr != nil {
		// 运行器调用失败（基础设施）：作为 skipped 终止，避免误判 fail 造成无限回环。
		j.Skipped = true
		j.SkipReason = "E2E 运行器调用失败（基础设施）：" + runErr.Error()
		j.Pass = true
		return j
	}
	if res == nil {
		// 模型未产出可测 spec：优先信任其 skipped 结论，否则判为「无覆盖」跳过。
		if sk := parseJudgment(modelContent); sk != nil && sk.Skipped {
			j.Skipped = true
			j.SkipReason = sk.SkipReason
			j.Pass = true
			j.Score = 0
			return j
		}
		j.Skipped = true
		j.SkipReason = "模型未产出可测 spec 文件，无法执行确定性 E2E"
		j.Pass = true
		return j
	}
	if !res.OK {
		j.Skipped = true
		j.SkipReason = "E2E 运行器内部错误：" + res.Error
		j.Pass = true
		return j
	}
	// res.OK == true：以断言结果为准。
	if res.Failed == 0 {
		j.Pass = true
		if res.Total == 0 {
			j.Score = 90
			j.SkipReason = "spec 未声明任何断言（total=0），视为通过但无覆盖"
		} else {
			j.Score = 100
		}
		return j
	}
	j.Pass = false
	j.Score = 0
	for _, f := range res.Failures {
		j.Issues = append(j.Issues, "断言失败["+f.Name+"]: "+f.Error)
	}
	for _, ce := range res.ConsoleErrors {
		j.Issues = append(j.Issues, "console.error: "+ce)
	}
	for _, pe := range res.PageErrors {
		j.Issues = append(j.Issues, "pageerror: "+pe)
	}
	if res.Screenshot != "" {
		j.Issues = append(j.Issues, "失败截图: "+res.Screenshot)
	}
	return j
}

// e2eResultSummary 把测试结果渲染成运行记录可展示的摘要文本。
func e2eResultSummary(res *e2erun.RunResult, j *Judgment, runErr error) string {
	var sb strings.Builder
	sb.WriteString("[E2E 测试结果] ")
	switch {
	case runErr != nil:
		sb.WriteString("运行器调用失败（基础设施）→ 跳过\n原因: " + runErr.Error())
	case res == nil:
		sb.WriteString("未执行 spec（模型未产出可测 spec / 返回跳过态）")
	case !res.OK:
		sb.WriteString("运行器内部错误 → 跳过\n" + res.Error)
	default:
		sb.WriteString(fmt.Sprintf("通过 %d / 共 %d，失败 %d", res.Passed, res.Total, res.Failed))
		if len(res.ConsoleErrors) > 0 {
			sb.WriteString(fmt.Sprintf("，控制台错误 %d", len(res.ConsoleErrors)))
		}
		if len(res.PageErrors) > 0 {
			sb.WriteString(fmt.Sprintf("，页面异常 %d", len(res.PageErrors)))
		}
		sb.WriteString("\n")
		for _, f := range res.Failures {
			sb.WriteString("- " + f.Name + ": " + f.Error + "\n")
		}
	}
	if j != nil {
		if j.Skipped {
			sb.WriteString("结论: 跳过（" + j.SkipReason + "）")
		} else if j.Pass {
			sb.WriteString("结论: 通过（score=" + strconv.Itoa(j.Score) + "）")
		} else {
			sb.WriteString("结论: 未通过（score=" + strconv.Itoa(j.Score) + "），将回到 E2E 节点修复重测")
		}
	}
	return sb.String()
}

// e2eMaxIterations 解析生效的迭代上限，优先级：
// 节点 WorkConfigJSON.maxIterations（>0） > 运行期配置（ai.agent.e2eMaxIterations，默认 12） > 兜底常量。
// fallback 由引擎按配置注入（E2EState.Max() 已做 nil 安全与兜底）。
func e2eMaxIterations(n *loopdao.LoopNode, fallback int) int {
	if fallback <= 0 {
		fallback = defaultMaxE2EIterations
	}
	if n == nil || n.WorkConfigJSON == "" {
		return fallback
	}
	var cfg struct {
		MaxIterations int `json:"maxIterations"`
	}
	if err := json.Unmarshal([]byte(n.WorkConfigJSON), &cfg); err != nil || cfg.MaxIterations <= 0 {
		return fallback
	}
	return cfg.MaxIterations
}

// e2ePromptArgs E2E 提示词入参。
type e2ePromptArgs struct {
	LastOutput  string // 上游节点产出文本（测试对象恒定，不漂移）
	Task        string // 用户原始任务（判断是否适用浏览器 E2E）
	Iter        int    // 当前迭代轮次（自 1 起）
	MaxIter     int    // 迭代上限
	Manifest    string // 待测产物清单 + baseURL 指引（由 prepareArtifacts 生成）
	SpecPath    string // 模型应把 spec 写入的绝对路径
	BaseURL     string // 待测页面 baseURL（可能为空）
	PrevSummary string // 上一轮测试结果摘要（iter>1 注入，驱动针对性修复）
}

// e2ePrompt 构造 E2E 测试提示词：要求模型对「上游节点真实产出的文件清单」写一份确定性 spec 脚本，
// 由外部 runner 驱动真实浏览器执行。test 对象从「输出文本」升级为「真实文件清单 + baseURL」，
// 收敛判据为「运行结果」而非模型自述。
//
// 2026-09-15 起：把「测试专家」定位升级为「测试与修复一体」——发现问题可直接调用工具修复，
// 由此驱动画布的「fail → 回 e2e 修复重测」收敛逻辑。
func e2ePrompt(a e2ePromptArgs) string {
	var sb strings.Builder
	sb.WriteString("你是一个浏览器自动化 E2E 测试与修复专家。请对下面的「待测产物」写一份确定性的端到端测试脚本，并运行它验证功能正确性与 UI 交互；发现问题直接修复产出文件后重新测试。\n\n")
	if a.Iter > 1 {
		sb.WriteString(fmt.Sprintf("【迭代上下文】这是同一测试会话的第 %d 轮迭代（上限 %d 轮）。上一轮测试结果如下，请针对其中列出的失败项直接修复产出文件，然后重写 spec 重新验证——不要从头重测、不要重复已通过的断言：\n%s\n\n", a.Iter, a.MaxIter, a.PrevSummary))
	}
	sb.WriteString("【用户原始任务（用于判断是否适用浏览器 E2E）】\n")
	sb.WriteString(a.Task)
	sb.WriteString("\n\n")
	sb.WriteString("【待测内容（上游节点产出文本，测试对象恒定不漂移）】\n")
	sb.WriteString(a.LastOutput)
	sb.WriteString("\n\n")
	sb.WriteString(a.Manifest)
	sb.WriteString("\n\n")
	sb.WriteString(`请按以下流程工作：
1. 分析待测产物，决定验证策略（打开哪个页面 / 验证哪些交互与边界）。
2. 把测试脚本写到文件：` + a.SpecPath + `（CommonJS 模块，导出 async 函数）。脚本契约：
   module.exports = async function ({ page, browser, baseURL, assert, goto }) {
     // 用 goto(url) 打开页面（url 可为 baseURL + 相对路径，或 'file://' + 绝对路径，或远程地址）
     // 用 assert(name, cond, detail) 声明一条断言；cond 为假即记为失败
     // 例：await goto(baseURL + 'index.html'); const t = await page.title(); assert('标题正确', t === '登录', 't=' + t);
   };
3. 用 write_file 工具把上面这个 spec 文件写入磁盘（路径必须严格等于 ` + a.SpecPath + `）。
4. 你的工具调用会被画布上的 [执行工具] 节点**真实执行**（这一步在轨迹里是独立节点，不是你内部完成的），
   执行完运行器才会跑这份 spec 并回报结构化结果（通过 / 失败 / 控制台错误 / 截图）。
5. 因此本轮的交付物只有 spec（外加你认为需要修复的产出文件）。**不要自述 pass / fail，
   也不要声称「已测试通过」——通过与否只由运行器执行 spec 的断言结果决定。**
6. 若上一轮运行结果列出了失败项，直接修复对应产出文件（write_file / search_replace），本轮可只交修复动作。

【重要：不要直接调用 browser_* 工具自行操作浏览器】
浏览器由外部 runner（playwright-core）统一驱动；你只需写出 spec 脚本并修复产出文件。

【重要：先判断是否适用，不适用不要判 fail】
在测试前，先结合「用户原始任务」与「待测产物」判断：本次评估是否有真实可用的浏览器验证对象——
典型不适用情形：用户的项目不是前端 / JS 项目，没有可被浏览器自动化验证的页面、UI 或可视化产物
（例如纯后端 API、CLI 工具、算法库、数据管道等）；或待测产物只是文本 / 说明而非可运行页面。
如果不适用，请不要强行写 spec 或判 pass / fail，直接返回跳过态（skip 不等于 fail，不会触发修复回环）：
{"skipped": true, "skipReason": "一句话说明为何不适用（如：非前端项目，无可测 UI 页面）", "score": 0}
只有当你确实能用浏览器对某个页面 / 交互做验证时，才写 spec（工具调用）交给运行器去跑。`)
	return sb.String()
}
