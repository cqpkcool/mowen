package nodes

import (
	"encoding/json"
	"regexp"
	"strings"

	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// ReplExecutor 代码执行节点（架构 8 CodeAct）：把上游 model 节点写出的代码
// 投进**同一个常驻内核进程**执行，stdout / 返回值 / 异常栈作为观察回喂下游模型。
//
// 与 tools 节点的分工：tools 走「JSON 描述单个工具调用」，一次一个进程；
// 本节点走「一段代码表达循环/条件/多工具组合」，且内核跨轮存活——
// 数据帧、已解析的对象、中间变量都留在内核里，上下文只看到摘要（文档 §8 的核心优势）。
//
// 本节点自身不调模型（0 次调用），只执行代码。
type ReplExecutor struct{}

// Type 节点类型。
func (e *ReplExecutor) Type() string { return loopdao.LoopNodeRepl }

// replWorkConfig repl 节点的 workConfig。
type replWorkConfig struct {
	// Kernel node / python，默认 node。
	Kernel string `json:"kernel"`
	// TimeoutMs 单次执行上限（毫秒），默认 30s；超时即强杀内核（命名空间丢失）。
	TimeoutMs int `json:"timeoutMs"`
	// WholeOutputAsCode 不把输出当散文找代码块，而是把上游整段输出当代码执行。
	WholeOutputAsCode bool `json:"wholeOutputAsCode"`
	// Language 整段代码时假定语言（python/js），仅在 WholeOutputAsCode 下用于挑内核。
	Language string `json:"language"`
}

func replCfg(n *loopdao.LoopNode) replWorkConfig {
	c := replWorkConfig{TimeoutMs: DefaultKernelTimeoutMs}
	if n == nil || strings.TrimSpace(n.WorkConfigJSON) == "" {
		return c
	}
	_ = json.Unmarshal([]byte(n.WorkConfigJSON), &c)
	if c.TimeoutMs <= 0 {
		c.TimeoutMs = DefaultKernelTimeoutMs
	}
	return c
}

// codeBlock 匹配 ```lang ... ``` 代码块（取语言与正文）。
var codeBlock = regexp.MustCompile("(?s)```([a-zA-Z0-9_+-]*)\\s*\\n(.*?)```")

// executableLangHint 本节点能执行的语言（面向模型与用户的措辞，与 kernelForLang 同源）。
const executableLangHint = "js / python"

// extractCode 从上游产出里取待执行代码。
//
// 优先代码块，并按语言块挑内核（python 块 → Python 内核）；模型偶尔会忘了围栏，
// 配 wholeOutputAsCode 时把整段输出当代码。都取不到则返回空串（本节点跳过、零成本透传）。
func extractCode(text string, cfg replWorkConfig) (code, kind string, ok bool) {
	kind = normalizeKernel(cfg.Kernel)
	if cfg.WholeOutputAsCode {
		t := strings.TrimSpace(text)
		if t == "" {
			return "", kind, false
		}
		if normalizeKernel(cfg.Language) != "" {
			kind = normalizeKernel(cfg.Language)
		}
		return t, kind, true
	}
	var best string
	bestKind := ""
	for _, m := range codeBlock.FindAllStringSubmatch(text, -1) {
		lang := strings.ToLower(strings.TrimSpace(m[1]))
		k := kernelForLang(lang)
		if k == "" {
			continue
		}
		body := strings.TrimSpace(m[2])
		if body == "" {
			continue
		}
		if best == "" || k == kind {
			best, bestKind = body, k
		}
	}
	if best == "" {
		return "", kind, false
	}
	return best, bestKind, true
}

// fenceLangs 列出上游产出里出现过的代码块语言标注（小写、去重、按出现顺序）。
// 用于 skip 时告诉模型「收到的是什么」——只说"没检测到代码"，模型下一轮往往原样再犯。
func fenceLangs(text string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, m := range codeBlock.FindAllStringSubmatch(text, -1) {
		lang := strings.ToLower(strings.TrimSpace(m[1]))
		if seen[lang] {
			continue
		}
		seen[lang] = true
		out = append(out, lang)
	}
	return out
}

// kernelForLang 代码块语言标注 → 内核类型（未知语言返回空串表示不执行）。
//
// 名单只收「投进内核真能跑起来」的写法：内核是裸 vm.Script / exec，没有转译步骤，
// 所以 ts / typescript 曾被收在这里却必然以语法错误收场——那份失败会被登记成
// 「代码跑挂了」（pass=false），把上游模型拖进一轮毫无意义的修复回环；
// 按不执行走 skip 才是诚实形状（跳过说明还会列出实际收到的围栏语言）。
func kernelForLang(lang string) string {
	switch lang {
	case "python", "py", "python3":
		return KernelPython
	case "", "js", "javascript", "node", "nodejs", "mjs":
		return KernelNode
	}
	return ""
}

// normalizeKernel 归一化内核名；无法识别时返回空串（由调用方决定默认值）。
func normalizeKernel(k string) string {
	switch strings.ToLower(strings.TrimSpace(k)) {
	case KernelPython, "python3", "py":
		return KernelPython
	case KernelNode, "nodejs", "js", "javascript":
		return KernelNode
	}
	return ""
}

// skipWith 本节点跳过的统一收尾（无代码 / 内核起不来 / 通信失败三处共用）。
//
// 三处的共同语义是「不是模型这段代码的缺陷」→ 记 skipped 而非 fail，避免无解的修复回环（R-16）。
// 刻意不回写 lastOutput：end 节点拿它当最终答案，覆盖成跳过说明会把用户要的交付物整段吞掉；
// 跳过原因改走两条可见通路——Inject（给下游模型）与节点产出 + JudgeJSON（给人看轨迹）。
func skipWith(ctx *NodeContext, reason, notice string) (string, string, error) {
	j := &Judgment{Pass: true, Skipped: true, SkipReason: reason}
	normalizeJudgment(j)
	ctx.SetLastJudge(j)
	ctx.Inject(notice)
	ctx.MarkDone(notice)
	if ctx.NodeRun != nil {
		b, _ := json.Marshal(j)
		ctx.NodeRun.JudgeJSON = string(b)
	}
	return notice, "passed", nil
}

func (e *ReplExecutor) Execute(ctx *NodeContext) (string, string, error) {
	last := ctx.LastOutputVal()
	cfg := replCfg(ctx.Node)
	code, kind, ok := extractCode(last, cfg)
	if !ok {
		// 上游这轮没给出代码：等价于「无产物则跳过 E2E」的同款零成本闸门。
		// 文案必须说清「收到的是什么语言、内核只认什么」：曾因只写「未检测到可执行代码」，
		// 用户要 HTML 页面时整张 codeact 画布静默退化成一次纯生成，无人知道为什么没跑代码。
		got := "没有任何代码围栏"
		if langs := fenceLangs(last); len(langs) > 0 {
			got = "代码块语言为 " + strings.Join(langs, "/")
		}
		notice := "（本轮未检测到可执行代码块，repl 节点跳过：内核只运行 " + executableLangHint +
			"，而" + got + "。若交付物本身不是可运行程序（HTML 页面 / 文案 / 配置 / SQL 等），" +
			"请直接给出交付物并结束，不要期待执行。）"
		return skipWith(ctx, "上游产出的不是 "+executableLangHint+" 代码（"+got+"）", notice)
	}

	ks := ctx.Kernel
	if ks == nil {
		ks = NewKernelState()
		ctx.Kernel = ks
	}
	k, restarted, err := ks.Acquire(ctx.Node.ID, kind, nil)
	if err != nil {
		// 解释器缺失/进程起不来属环境问题（本机没装对应解释器），不是代码缺陷。
		return skipWith(ctx, "内核启动失败: "+err.Error(), "内核启动失败："+err.Error())
	}
	res, err := k.Exec(code, cfg.TimeoutMs)
	if err != nil {
		return skipWith(ctx, "内核通信失败: "+err.Error(), "内核执行失败："+err.Error())
	}
	res.Restarted = res.Restarted || restarted
	obs := res.Render()

	// 判定产出：把「代码跑通了没」变成引擎可路由的事实——branch 用 verdict 规则选边，
	// 不必再靠「输出里有没有 Traceback」这类字符串匹配。
	j := &Judgment{Pass: res.OK, Score: 100}
	if !res.OK {
		j.Score = 20
		// 摘要而非栈首行：回灌给模型的是「错在哪」，不是 `repl.js:1` 这类位置头。
		j.Issues = []string{errorSummary(res.Error)}
		if j.Issues[0] == "" {
			j.Issues = []string{errorSummary(res.Logs)}
		}
	}
	applyPassScore(ctx.Node, j)
	ctx.SetLastJudge(j)
	if ctx.Reflect != nil {
		ctx.Reflect.Record(ctx.Node.ID, "代码执行:"+kind, j, ctx.Step)
	}
	if ctx.NodeRun != nil {
		b, _ := json.Marshal(j)
		ctx.NodeRun.JudgeJSON = string(b)
	}

	// 观察回喂：lastOutput 供 UI 与 output 规则，Inject 才是真正进模型上下文的那一份。
	ctx.SetLastOutput(obs)
	ctx.Inject(obs)
	if ctx.NodeRun != nil {
		b, _ := json.Marshal(map[string]any{
			"kernel": kind, "code": clip(code, 4000), "ok": res.OK,
			"logs": clip(res.Logs, 4000), "value": clip(res.Value, 2000),
			"error": clip(res.Error, 4000), "durationMs": res.DurationMs, "restarted": res.Restarted,
		})
		ctx.NodeRun.ResponseJSON = string(b)
		ctx.NodeRun.Output = obs
	}
	ctx.MarkDone(obs)
	return obs, "passed", nil
}
