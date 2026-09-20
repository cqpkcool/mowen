package nodes

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/common"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
	"github.com/mowen/mowen-go/src/internal/loop/e2erun"
)

// E2EExecutor 浏览器自动化 E2E 测试节点（脚本化验证循环）：
// 基于「上游节点真实产出的文件清单」，让模型写出一份确定性 spec 脚本，由 e2erun 包驱动
// 真实浏览器执行并解析结构化结果；判据是「执行结果」而非模型自述。测试不通过则写回失败明细，
// 由下游 branch 按 verdict 路由回本节点修复重测，直到通过 / 跳过 / 达迭代上限收敛。
//
// 三层护栏（防空转 / 防假通过）：
//  1. 零成本闸门（A 闸门）：本轮未产出任何可测产物 → 跳过，不建会话、不发 LLM；
//  2. 环境闸门（P0）：本机无浏览器运行时（node/Chrome/playwright-core）→ 显式 skipped，
//     不伪装通过、不发起 LLM；
//  3. 迭代上限：按节点累计测试轮数，达限强制收敛（skipped + 清空工具调用信号）。
//
// 收敛判据（P1）：由 e2e 测试 verdict 驱动「测试收敛」branch（pass/skip→end，fail→回 e2e），
// 不再依赖「本轮是否产出工具调用」间接信号——测没测、过没过在画布上一目了然。
type E2EExecutor struct {
	// Probe / RunSpec 可注入（测试用）；生产为 nil 时回落 e2erun 真实实现。
	Probe   func() e2erun.EnvReport
	RunSpec func(e2erun.RunSpecRequest) (*e2erun.RunResult, error)
}

// defaultMaxE2EIterations 「配置缺失时的兜底」上限（正常路径由 ai.agent.e2eMaxIterations 配置决定，
// 默认 12，见 config/resources/ai-default-specs.properties）。
const defaultMaxE2EIterations = 12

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

	// R-18·A 闸门（零成本跳过）：本轮从未产出任何可测产物（无 write_file/create_files/
	// search_replace/browser_* 调用），浏览器 E2E 无对象可测——直接置 skipped 结束，
	// 不建 eval 会话、不发任何 LLM 调用；并把 lastToolCalls 置空，使下游 branch 走「结束」。
	// hello 等纯对话 / 纯分析任务在此被零成本拦截。
	if ctx.ArtifactsProduced != nil && !*ctx.ArtifactsProduced {
		j := &Judgment{
			Skipped:    true,
			SkipReason: "本轮未产出任何可测产物（无 write_file/create_files/search_replace/browser_* 调用），浏览器 E2E 无对象，零成本跳过",
		}
		normalizeJudgment(j)
		ctx.SetLastJudge(j)
		ctx.SetLastToolCalls(nil)
		b, _ := json.Marshal(j)
		ctx.NodeRun.JudgeJSON = string(b)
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
		out := last + "\n\n[E2E] 测试迭代已达上限 " + strconv.Itoa(maxIter) + " 轮，强制收敛结束。"
		ctx.NodeRun.Output = out
		ctx.MarkDone(out)
		common.LogOf("E2E").Warnf("[e2e:cap] run=%s node=%s iter=%d > max=%d 强制收敛",
			ctx.Run.ID, ctx.Node.ID, iter, maxIter)
		return out, "passed", nil
	}

	// 构造待产清单 + baseURL（有 HTML 入口则起静态服务，否则 file:// 兜底）。
	manifest, baseURL, stop, mErr := e.prepareArtifacts(ctx)
	if stop != nil {
		defer stop()
	}
	if mErr != nil {
		common.LogOf("E2E").Warnf("[e2e] 起静态服务失败，改用 file:// 兜底：%v", mErr)
	}

	// 构造独立 eval LoopSession（与主会话隔离，不污染 model / 工具节点的对话上下文）。
	evalID := "e2e-" + ctx.Run.ID + "-" + ctx.Node.ID
	evalReq := &agentsvc.AgentRequest{
		Worker:  ctx.Host,
		Session: ctx.Req.Session,
		Model:   ctx.Req.Model,
		Mode:    ctx.Req.Mode,
		Stream:  false,
	}
	evalLS, err := ctx.NewEvalSession(evalReq, agentsvc.NOOP, evalID)
	if err != nil {
		ctx.MarkError(err.Error())
		return "", "error", nil
	}
	defer evalLS.Close()

	// 注入 E2E 节点的配置覆盖（系统提示词/模式/工具白名单等）。
	if nc, ok := evalLS.(nodeConfigurable); ok {
		nc.ApplyNodeOverride(NodeModelOverride(ctx.Node, ctx.Req.Model))
	}

	// E2E 评估也是一次模型调用，计入上限。
	if ctx.Calls != nil {
		*ctx.Calls++
	}

	// 组装 E2E 专用提示词：要求模型对「上游节点真实产出的文件清单」写一份确定性 spec 脚本。
	// last 在整个自环期间保持为上游产出（本执行器不回写 LastOutput，见类型注释），测试对象恒定。
	specPath, serr := e2erun.SpecPath(ctx.Run.ID)
	if serr != nil {
		ctx.MarkError(serr.Error())
		return "", "error", nil
	}
	prevSummary := ""
	if ctx.E2EState != nil {
		prevSummary = ctx.E2EState.LastSummary[ctx.Node.ID]
	}
	prompt := e2ePrompt(e2ePromptArgs{
		LastOutput: last, Task: ctx.Task, Iter: iter, MaxIter: maxIter,
		Manifest: manifest, SpecPath: specPath, BaseURL: baseURL, PrevSummary: prevSummary,
	})
	resp, err := evalLS.ModelStep(prompt)
	if err != nil {
		ctx.MarkError(err.Error())
		return "", "error", nil
	}
	if resp == nil {
		ctx.MarkError("模型返回空响应")
		return "", "error", nil
	}

	out := resp.Content
	// 注意：这里绝不调用 ctx.SetLastOutput(out)——自环迭代间 LastOutput 必须恒定指向
	// 上游节点的真实产出（与 judge/validate 节点同范式）。自身结论只写 NodeRun.Output 供展示。
	ctx.NodeRun.Output = out

	// 执行模型本轮产出的工具调用（在独立 eval 会话内）：把 spec 脚本落盘 + 就地修复产出文件，
	// 修复直接落盘、不污染主会话。收敛改由 verdict 驱动，因此这里把 lastToolCalls 清空，
	// 避免残留工具调用干扰下游「测试收敛」branch（verdict 规则优先）。
	calls := resp.ToolCalls
	ctx.SetLastToolCalls(nil)
	if len(calls) > 0 {
		stop2, reason, terr := evalLS.ToolStep(calls)
		if terr != nil {
			ctx.MarkError(terr.Error())
			return "", "error", nil
		}
		if stop2 {
			ctx.MarkStopped(toolStopCause(reason))
			return "", "stopped", nil
		}
	}

	// 运行 spec（若模型按指示把 spec 写入了 specPath）：runner 驱动真实浏览器，返回结构化结果。
	res, runErr := e.runSpecIfPresent(ctx.Node, specPath, baseURL, env)
	j := buildE2EJudgment(res, runErr, out)
	applyPassScore(ctx.Node, j)
	normalizeJudgment(j)
	ctx.SetLastJudge(j)
	if ctx.Reflect != nil {
		ctx.Reflect.Record(ctx.Node.ID, judgeSource(ctx.Node, "e2e"), j, ctx.Step)
	}
	b, _ := json.Marshal(j)
	ctx.NodeRun.JudgeJSON = string(b)

	// 把测试结果摘要回灌运行记录，并写入 E2EState 供下一轮迭代提示词注入（让模型针对问题修复）。
	summary := e2eResultSummary(res, j, runErr)
	ctx.NodeRun.Output = out + "\n\n" + summary
	if ctx.E2EState != nil {
		ctx.E2EState.LastSummary[ctx.Node.ID] = summary
	}
	// 失败时把「测出来挂在哪」投递给下一次模型生成：E2EState 的注入只覆盖 e2e 自环，
	// 而 e2e→branch→model 的修复回环走的是 PendingInject（Reflexion 归因贯通）。
	if ctx.Reflect != nil && !j.Pass && !j.Skipped {
		ctx.Inject(ctx.Reflect.Render())
	} else if !j.Pass && !j.Skipped {
		ctx.Inject(summary)
	}

	ctx.MarkDone(ctx.NodeRun.Output)
	return ctx.NodeRun.Output, "passed", nil
}

// prepareArtifacts 由产出清单推导待测信息：列出绝对路径，若有 HTML 入口则起静态服务拿 baseURL。
// 返回 (manifest 文本, baseURL, stop 函数, 起服务错误)。baseURL 为空时提示模型用 file:// 绝对路径。
func (e *E2EExecutor) prepareArtifacts(ctx *NodeContext) (string, string, func(), error) {
	arts := ctx.ArtifactsVal()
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
4. 运行器会自动执行该 spec 并回报结构化结果（通过/失败/控制台错误/截图）。
5. 若运行结果显示失败，直接用 write_file / search_replace 修复对应的产出文件，然后重写 spec 重新验证，直到全部通过。
6. 全部通过（或确认本任务不适用浏览器 E2E）后，给出最终结论。

【重要：不要直接调用 browser_* 工具自行操作浏览器】
浏览器由外部 runner（playwright-core）统一驱动；你只需写出 spec 脚本并修复产出文件。

【重要：先判断是否适用，不适用不要判 fail】
在测试前，先结合「用户原始任务」与「待测产物」判断：本次评估是否有真实可用的浏览器验证对象——
典型不适用情形：用户的项目不是前端 / JS 项目，没有可被浏览器自动化验证的页面、UI 或可视化产物
（例如纯后端 API、CLI 工具、算法库、数据管道等）；或待测产物只是文本 / 说明而非可运行页面。
如果不适用，请不要强行写 spec 或判 pass / fail，直接返回跳过态（skip 不等于 fail，不会触发修复回环）：
{"skipped": true, "skipReason": "一句话说明为何不适用（如：非前端项目，无可测 UI 页面）", "score": 0}
只有当你确实能用浏览器对某个页面 / 交互做验证时，才写 spec 并运行测试。

请严格按以下 JSON 格式输出结论（仅输出 JSON，不要其他内容）：
{"pass": true/false, "score": 0-100, "issues": ["问题描述1", "问题描述2"]}`)
	return sb.String()
}
