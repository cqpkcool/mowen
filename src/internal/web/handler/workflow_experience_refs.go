package handler

// 「一次性浏览器 ref 的可重放化」（2026-11-08 现场：生成前试跑 3 次都死在 Unknown ref: e218）。
//
// 线性流水线固化的是「上一次那一次确切提交了什么」，而 agent-browser 的 @eNNN 是
// snapshot -i -c 当时给元素编的**一次性编号**：页面重开一次、快照重拍一次，编号全变
// （现场重跑时首页已是 e988，固化的仍是 e218）。流水线每格又是独立一次工具调用，
// 上一步 snapshot 的新输出不会注入下一步，于是「填 Java / 点搜索」这一步必然失败。
//
// 这里不删动作、不绕过动作，只把「按一次性编号定位」换成「按语义定位」：
// 快照输出行里本来就记着元素的 role 与可访问名（- textbox "请输入公司/职位" [ref=e218]），
// 拿它换写成 agent-browser 的 find role / find text 写法即可重新跑通，动作与数据一字不改。
// 依据全部来自固化轨迹里真实返回过的 Result，查不到就不改写，绝不凭空猜选择器。

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/workflow"
)

// snapshotRefLineRe 对上 agent-browser snapshot -i -c 的一行：
//
//   - textbox "请输入公司/职位" [ref=e218]
//   - generic "搜索" [ref=e187] clickable [cursor:pointer]
//   - link [ref=e126]
//
// 用「role + 行内任意内容 + [ref=eN]」的松散形状，容忍后面的 clickable / cursor 标记，
// 也容忍名称里带方括号（如 - generic "全国[切换]" [ref=e988]）。
var snapshotRefLineRe = regexp.MustCompile(`(?m)^[ \t]*-[ \t]*([a-zA-Z][\w-]*)\b([^\r\n]*?)\[ref=(e\d+)\]`)

var quotedRefNameRe = regexp.MustCompile(`"([^"]*)"`)

// commandRefRe 对上复合命令里的一段浏览器动作，值可选：
//
//	fill @e218 "Java"   /   click @e187   /   check @e3 "true"
//
// 只认 find 子命令原生支持的四种 action（click / fill / check / hover）；
// press / select / type / get text 不在表内，改写反而会生成无效命令，留给 LLM 判断。
var commandRefRe = regexp.MustCompile(`(?i)\b(fill|click|check|hover)[ \t]+@e(\d+)(?:[ \t]+("(?:[^"\\]|\\.)*"|'[^']*'))?`)

type snapshotRef struct {
	role string
	name string
}

// buildSnapshotRefIndex 扫全部步骤里真实返回过的快照输出，建 ref → (role, 可访问名)。
// 同一 ref 出现多次时优先留带名字的那条；没名字的不覆盖已有名字。
//
// extra 是兜底：BuildPipeline 把 _tv 的工具输出按序贴回各格 Result，一旦轨迹里有
// 额外的工具事件就会整体错位，快照那格的 Result 可能为空或被清空。生成侧额外把
// experienceEvidence.ToolEvents 里含 [ref= 的原文递进来，保证现场 38 步也能建出索引。
func buildSnapshotRefIndex(steps []workflow.PipelineStep, extra ...string) map[string]snapshotRef {
	out := map[string]snapshotRef{}
	texts := make([]string, 0, len(steps)+len(extra))
	for _, s := range steps {
		if text := strings.TrimSpace(s.Result); text != "" {
			texts = append(texts, text)
		}
	}
	for _, text := range extra {
		if strings.TrimSpace(text) != "" {
			texts = append(texts, text)
		}
	}
	for _, text := range texts {
		for _, m := range snapshotRefLineRe.FindAllStringSubmatch(text, -1) {
			d := snapshotRef{role: strings.ToLower(strings.TrimSpace(m[1]))}
			if q := quotedRefNameRe.FindStringSubmatch(m[2]); len(q) == 2 {
				d.name = strings.TrimSpace(q[1])
			}
			old, exists := out[m[3]]
			if !exists || (old.name == "" && d.name != "") {
				out[m[3]] = d
			}
		}
	}
	return out
}

// experienceSnapshotText 把这次执行的原始工具输出 / 聚合轨迹里带快照行的部分收成一份文本。
// 只读 [ref= 行，不把附件正文或大段模型答复塞进索引。
func experienceSnapshotText(ev *experienceEvidence) string {
	if ev == nil {
		return ""
	}
	var b strings.Builder
	for _, e := range ev.ToolEvents {
		if strings.Contains(e.Output, "[ref=") {
			b.WriteString(e.Output)
			b.WriteString("\n")
		}
	}
	if strings.Contains(ev.Text, "[ref=") {
		b.WriteString(ev.Text)
	}
	return b.String()
}

// shellQuoteRef 把可访问名包成命令行的双引号参数；内部反斜杠与双引号做最小转义。
func shellQuoteRef(s string) string {
	s = strings.ReplaceAll(strings.TrimSpace(s), `\`, `\\`)
	s = strings.ReplaceAll(s, `"`, `\"`)
	return `"` + s + `"`
}

// semanticRefCommand 按「role + 可访问名」生成一段可重放的 find 命令片段。
// 返回空串表示没有可靠依据，调用方必须保留原命令，不许瞎猜。
func semanticRefCommand(verb, value string, d snapshotRef) string {
	if strings.TrimSpace(d.name) == "" {
		return ""
	}
	name := shellQuoteRef(d.name)
	tail := ""
	if strings.TrimSpace(value) != "" {
		tail = " " + value
	}
	switch d.role {
	case "textbox", "searchbox", "combobox", "input":
		// role + accessible name 最通用：不假设这个名字一定来自 placeholder 属性。
		return "find role " + d.role + " " + verb + tail + " --name " + name
	case "button", "link", "checkbox", "radio", "menuitem", "tab":
		return "find role " + d.role + " " + verb + tail + " --name " + name
	default:
		// generic / 其它非 ARIA 角色：按可见文本定位。fill 没有可核对的名字时
		// 宁可不改写（避免填错输入框），只改点击 / 勾选 / 悬停这类确定性动作。
		if verb == "click" || verb == "check" || verb == "hover" {
			return "find text " + name + " " + verb + tail
		}
	}
	return ""
}

// relocateRefsInCommand 只替换「动作 + @eNNN」那一小段，前面的 --session 前缀、
// 后面的 && 串联与其它参数一律原样保留。返回替换后的命令与替换处数。
func relocateRefsInCommand(cmd string, idx map[string]snapshotRef) (string, int) {
	if len(idx) == 0 || !strings.Contains(strings.ToLower(cmd), "agent-browser") {
		return cmd, 0
	}
	n := 0
	out := commandRefRe.ReplaceAllStringFunc(cmd, func(hit string) string {
		m := commandRefRe.FindStringSubmatch(hit)
		if len(m) < 3 {
			return hit
		}
		d, ok := idx["e"+m[2]]
		if !ok {
			return hit
		}
		value := ""
		if len(m) == 4 {
			value = m[3]
		}
		rep := semanticRefCommand(strings.ToLower(m[1]), value, d)
		if rep == "" {
			return hit
		}
		n++
		return rep
	})
	return out, n
}

// relocateExperienceRefs 把整条流水线里的一次性 ref 换成语义定位。
//
// 只在「能从上一次真实返回的快照里查到这个 ref 的 role/名称」时改写；
// 命中不了就返回 nil，让 LLM 补丁或下一轮自愈接手。改写是幂等的：
// 新命令里没有 @eNNN，第二轮归一不会重复动它。
func relocateExperienceRefs(steps []workflow.PipelineStep) ([]workflow.PipelineStep, []string) {
	return relocateExperienceRefsWith(steps, "")
}

func relocateExperienceRefsWith(steps []workflow.PipelineStep,
	extraSnapshot string) ([]workflow.PipelineStep, []string) {
	idx := buildSnapshotRefIndex(steps, extraSnapshot)
	if len(idx) == 0 {
		return nil, nil
	}
	out := append([]workflow.PipelineStep(nil), steps...)
	changed := 0
	for i := range out {
		if out[i].Kind != workflow.StepKindTool || !isActionCarrierTool(out[i].Tool) {
			continue
		}
		for _, key := range []string{"command", "cmd", "shell"} {
			raw, ok := out[i].Args[key]
			if !ok || strings.TrimSpace(raw) == "" {
				continue
			}
			next, n := relocateRefsInCommand(raw, idx)
			if n == 0 || next == raw {
				continue
			}
			args := make(map[string]string, len(out[i].Args))
			for k, v := range out[i].Args {
				args[k] = v
			}
			args[key] = next
			out[i].Args = args
			changed += n
		}
	}
	if changed == 0 {
		return nil, nil
	}
	renum, ok := renumberExperienceSteps(out)
	if !ok {
		return nil, nil
	}
	return renum, []string{"把 " + strconv.Itoa(changed) +
		" 处一次性快照 ref(@eNNN)换成可重放的语义定位（role/可访问名/文本），动作与数据不变"}
}

// isRefStaleCause 试跑病因是不是「一次性定位失效」。
// 这类病因绝不走「整类剥离 envBoundTools」：那会把 wait / screenshot 等有用的格子
// 一起删掉，而动作格又被保护不能删，最后只会得到一条残废流水线。
func isRefStaleCause(cause string) bool {
	// ⚠ 不能拿 "ref=e" 当判据：试跑摘要里会原样带上本轮 snapshot 的产出（- ... [ref=e988]），
	// 那样任何失败都会被误判成定位失效。只认工具明确报出来的那几种错误 wording。
	lower := strings.ToLower(cause)
	for _, needle := range []string{
		"unknown ref", "unknown element", "element not found",
		"elements not found", "no element found", "no node found for ref",
		"stale ref", "找不到元素", "元素找不到",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}
