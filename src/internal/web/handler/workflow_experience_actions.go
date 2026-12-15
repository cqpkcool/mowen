package handler

// 「用户任务关键动作」保真（2026-11-08 现场：生成的工作流能打开，但「搜索 java」没执行）。
//
// 提炼 agentloop 为了让试跑跑通，会把上次执行里「打开首页 → 快照定位 → 输入框填 Java →
// 点搜索」这一串真实 UI 动作，合并成一条直接打开结果页 URL 的命令。线性流水线要求
// 「每格＝那一次确切提交了什么数据」，动作被合并就等于动作没发生。
//
// 这里不规定模型怎么改参数（一次性 @eNNN 定位可以换成语义定位），只守住一件事：
// 初稿里出现过的用户动作动词，最终 steps 里必须还在。缺了先回喂模型让它自己补，
// 模型始终不补则由代码侧按初稿顺序插回原格 —— 不依赖 LLM 也能保住动作。

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/workflow"
)

// experienceActionVerbs 只列「与页面交互」的动词。装工具（npm/npx）、看文档（doctor/
// skills get）、探测 DOM（eval / probe）、取数（grep / find）都不在这张表里，
// 它们仍由模型按「一次性摸索」自由裁剪。
var experienceActionVerbs = []string{"open", "snapshot", "fill", "click", "press", "submit"}

var experienceActionVerbRe = regexp.MustCompile(`(?i)\b(open|snapshot|fill|click|press|submit)\b`)

// isActionCarrierTool 只有终端 / 浏览器类工具的命令参数才算动作载体；
// 写文件那格的 content 是脚本正文，里面的 .open() 不算一次「打开站点」。
func isActionCarrierTool(tool string) bool {
	n := strings.ToLower(strings.TrimSpace(tool))
	return strings.Contains(n, "terminal") || strings.Contains(n, "browser") ||
		strings.HasSuffix(n, "_cmd")
}

// experienceActionVerbsOf 取这一格命令里出现的交互动词（去重、按表顺序）。
func experienceActionVerbsOf(s workflow.PipelineStep) []string {
	if s.Kind != workflow.StepKindTool || !isActionCarrierTool(s.Tool) {
		return nil
	}
	var b strings.Builder
	for _, k := range []string{"command", "cmd", "shell"} {
		b.WriteString(" ")
		b.WriteString(s.Args[k])
	}
	found := experienceActionVerbRe.FindAllString(strings.ToLower(b.String()), -1)
	out := make([]string, 0, len(found))
	for _, want := range experienceActionVerbs {
		for _, v := range found {
			if v == want {
				out = append(out, want)
				break
			}
		}
	}
	return out
}

// isCriticalActionStep 这一格是不是承载了用户任务里的真实动作。
// 确定性自愈整类剥离环境绑定步骤时必须跳过它，否则会把搜索动作一起删光。
func isCriticalActionStep(s workflow.PipelineStep) bool {
	return len(experienceActionVerbsOf(s)) > 0
}

// actionVerbsIn 汇总一份步骤里出现过的全部动作动词。
func actionVerbsIn(steps []workflow.PipelineStep) map[string]bool {
	out := map[string]bool{}
	for _, s := range steps {
		for _, v := range experienceActionVerbsOf(s) {
			out[v] = true
		}
	}
	return out
}

// missingCriticalActions 初稿里有、最终 steps 里却没有的动作动词。
// 只比动词集合：模型把「填词 + 点击」合成一格、或把 @eNNN 换成语义定位，都算保住了动作。
func missingCriticalActions(refined, draft []workflow.PipelineStep) []string {
	have := actionVerbsIn(refined)
	want := actionVerbsIn(draft)
	missing := make([]string, 0, len(want))
	for _, v := range experienceActionVerbs {
		if want[v] && !have[v] {
			missing = append(missing, v)
		}
	}
	return missing
}

// restoreCriticalActions 把丢失的动作格按初稿顺序插回 refined（确定性兜底）。
// 插在第一个工具格之前：原始执行里「打开 → 快照 → 填词 → 点击」本来就在取数之前。
func restoreCriticalActions(refined, draft []workflow.PipelineStep) ([]workflow.PipelineStep, []string) {
	missing := missingCriticalActions(refined, draft)
	if len(missing) == 0 {
		return refined, nil
	}
	need := map[string]bool{}
	for _, v := range missing {
		need[v] = true
	}
	picks := make([]workflow.PipelineStep, 0, len(missing))
	seen := map[string]bool{}
	for _, s := range draft {
		hit := false
		for _, v := range experienceActionVerbsOf(s) {
			if need[v] {
				hit = true
			}
		}
		if !hit {
			continue
		}
		key := stepKey(s)
		if seen[key] {
			continue
		}
		seen[key] = true
		s.KeptBecause = "用户任务关键动作（代码侧保真，模型交回的版本缺了这一格）"
		picks = append(picks, s)
	}
	if len(picks) == 0 {
		return refined, nil
	}

	at := len(refined)
	for i, s := range refined {
		if s.Kind == workflow.StepKindTool {
			at = i
			break
		}
	}
	if at == 0 {
		at = 1 // 保住第 1 格 input
	}
	if at > len(refined) {
		at = len(refined)
	}
	out := make([]workflow.PipelineStep, 0, len(refined)+len(picks))
	out = append(out, refined[:at]...)
	out = append(out, picks...)
	out = append(out, refined[at:]...)
	renum, ok := renumberExperienceSteps(out)
	if !ok {
		return refined, nil
	}
	return renum, []string{"模型交回的 steps 丢了用户任务关键动作（" +
		strings.Join(missing, "、") + "），代码侧按初稿顺序补回 " + strconv.Itoa(len(picks)) + " 格"}
}
