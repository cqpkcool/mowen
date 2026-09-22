package nodes

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	loopdao "github.com/mowen/mowen-go/src/internal/loop/dao"
)

// CompactExecutor 上下文压缩节点：在画布指定的位置压缩（或只检测）一次会话上下文。
//
// 与「观察摘要」节点的根本区别：summarize 压的是**内容通道**（lastOutput，节点之间传的那份文本），
// 它从不改变模型真正看到的历史；compact 压的是**会话消息本身**（s.messages），
// 压完下一轮 ModelStep 组装的请求就真的变小了。只做前者，长任务的窗口该爆还是爆。
//
// 为什么要有 detect：整段摘要是本系统最高失忆风险的动作，画布上必须能先把水位和判据结论看清楚
// （只读、零副作用、不调模型），再决定要不要在这里真的动手。
type CompactExecutor struct{}

// Type 节点类型。
func (e *CompactExecutor) Type() string { return loopdao.LoopNodeCompact }

// compactWorkConfig 压缩节点的 workConfig（只有 mode 是节点私有语义，其余键都是配置覆盖）。
type compactWorkConfig struct {
	// Mode auto（与 ModelStep 同判据）/ force（此处强制压一次）/ detect（只报水位，不动手）。
	Mode string `json:"mode"`
}

// compactOverrideKeys 节点可覆盖的压缩参数白名单。
//
// 键名刻意与「配置 getter 名 / worker 面板键名」三方同名：同一份参数在面板、worker.config、
// 画布节点上长得一样，用户不需要学第二套词汇，也让「填了是不是真生效」可直接对答案。
// 白名单同时是「哪些参数真的接到了线上」的声明：不在表里的键会被回显为 ignoredKeys，
// 不会出现「面板上有、代码里没有」的假旋钮。
var compactOverrideKeys = []string{
	// —— 决定「要不要压」 ——
	"contextTokenBudget",
	"contextCharBudget",
	"contextCompactTriggerPercent",
	"contextCompactEvery",
	"contextCompactMinNewTokens",
	// —— 决定「压成什么样 / 压不够就放弃」 ——
	"contextCompactMinCompactableTokens",
	"contextCompactMaxReductionRatio",
	"contextHeadProtect",
	"contextTailRatio",
	"contextToolResultMaxChars",
}

func compactCfg(n *loopdao.LoopNode) compactWorkConfig {
	c := compactWorkConfig{Mode: agentsvc.CompactModeAuto}
	if n == nil || strings.TrimSpace(n.WorkConfigJSON) == "" {
		return c
	}
	_ = json.Unmarshal([]byte(n.WorkConfigJSON), &c)
	c.Mode = strings.TrimSpace(c.Mode)
	if c.Mode == "" {
		c.Mode = agentsvc.CompactModeAuto
	}
	return c
}

// compactOverrides 从节点 workConfig 里挑出白名单参数，返回「有效覆盖 + 被忽略的键」。
//
// 被忽略的键必须回显给前端：否则用户在节点面板里拼错一个参数名（contextTokenBudgt），
// 节点照常跑完、水位照旧，谁也不会发现那个旋钮根本没接上线。
func compactOverrides(c jsonx.Object) (jsonx.Object, []string) {
	out := jsonx.NewObject()
	if c == nil {
		return out, nil
	}
	var ignored []string
	for _, k := range c.Keys() {
		if k == "mode" {
			continue
		}
		if !containsStr(compactOverrideKeys, k) {
			ignored = append(ignored, k)
			continue
		}
		v := c.Get(k)
		// 留空 = 继承全局：空串/ null 都不下覆盖，避免把「没填」当成「填了 0」而把预算关掉。
		if v == nil {
			continue
		}
		if s, ok := v.(string); ok && strings.TrimSpace(s) == "" {
			continue
		}
		out.Put(k, v)
	}
	sort.Strings(ignored)
	return out, ignored
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func (e *CompactExecutor) Execute(ctx *NodeContext) (string, string, error) {
	cfg := compactCfg(ctx.Node)
	switch cfg.Mode {
	case agentsvc.CompactModeAuto, agentsvc.CompactModeForce, agentsvc.CompactModeDetect:
	default:
		msg := "未知的压缩模式：" + cfg.Mode + "（可用：auto / force / detect）"
		ctx.MarkError(msg)
		return "", "error", nil
	}
	compactor, ok := ctx.LS.(agentsvc.ContextCompactor)
	if !ok || compactor == nil {
		msg := "当前会话不支持上下文压缩"
		ctx.MarkError(msg)
		return "", "error", nil
	}
	overrides, ignored := compactOverrides(ctx.Node.WorkConfig())
	rep := compactor.CompactContext(cfg.Mode, overrides)
	if rep == nil {
		// 包装会话（试跑探针）在被包装的真会话不支持时原样返回 nil：与「不支持」同一语义。
		msg := "当前会话不支持上下文压缩"
		ctx.MarkError(msg)
		return "", "error", nil
	}
	// 摘要器真实烧掉的 LLM 调用必须计入 run 级 calls（否则节点自称没调模型，实际每轮在花钱）。
	if ctx.Calls != nil && rep.SummaryCallCount > 0 {
		*ctx.Calls += rep.SummaryCallCount
	}
	human := compactHuman(*rep, ignored)
	if ctx.NodeRun != nil {
		ctx.NodeRun.Output = human
		var eff any
		if !overrides.IsEmpty() {
			eff = overrides
		}
		if b, err := json.Marshal(map[string]any{
			"report":       rep,
			"ignoredKeys":  ignored,
			"overrides":    eff,
			"humanSummary": human,
		}); err == nil {
			ctx.NodeRun.ResponseJSON = string(b)
		}
	}
	// 刻意不动 lastOutput：压缩改变的是历史，不是往下游传的那份文本。
	ctx.MarkDone(human)
	return human, "passed", nil
}

// compactHuman 把报告翻成人话（同时是节点在轨迹里展示的那一行）。
func compactHuman(rep agentsvc.CompactReport, ignored []string) string {
	var sb strings.Builder
	sb.WriteString(compactWaterLevel(rep))
	if len(ignored) > 0 {
		sb.WriteString("；未识别的参数已忽略：" + strings.Join(ignored, ", "))
	}
	return sb.String()
}

func compactWaterLevel(rep agentsvc.CompactReport) string {
	wl := "水位 " + pctText(rep.EstBefore, rep.Budget) +
		"（" + strconv.Itoa(rep.EstBefore) + "/" + strconv.Itoa(rep.Budget) + " token）"
	if rep.Mode == agentsvc.CompactModeDetect {
		// detect 永不动手：这里只回答「现在该不该压」。
		if rep.Blocked == "" {
			return "检测·" + wl + "，判据成立（" + rep.Reason + "），此处可压缩"
		}
		return "检测·" + wl + "，未达压缩条件（" + rep.Blocked + "）"
	}
	if rep.Acted {
		return "已压缩·" + wl + " → " + strconv.Itoa(rep.EstAfter) + " token，" +
			strconv.Itoa(rep.MessagesBefore) + " 条 → " + strconv.Itoa(rep.MessagesAfter) + " 条（" + rep.Reason + "）"
	}
	blocked := rep.Blocked
	if blocked == "" {
		blocked = "unknown"
	}
	return wl + "，未压缩（" + blocked + "）"
}

func pctText(est, budget int) string {
	if budget <= 0 {
		return "预算未设置"
	}
	p := est * 100 / budget
	if p > 999 {
		p = 999
	}
	return strconv.Itoa(p) + "%"
}
