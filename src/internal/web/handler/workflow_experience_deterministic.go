package handler

// 确定性自愈：试跑前的流水线归一 + 失败后按病因裁剪。
//
// 为什么必须有这一层（2026-11-08 现场）：提炼时把上次执行的 35 次工具调用全量固化成
// 38 步，其中 list_dir 带着上次那个员工的绝对路径 D:\...\.mowen\workspace\KAIFAYUAN；
// 试跑换到另一个员工的工作目录，第 4 步就报「路径越权」。而修复器用的全局默认模型
// 指向本机 127.0.0.1:3425、当时没启动 ⇒ 拿不到补丁 ⇒ 3 次试跑是同一条坏流水线原样
// 重跑 3 遍。确定性自愈不依赖 LLM：模型全挂时也能把环境绑定的步骤收掉、把路径改相对，
// 让「生成前必须跑通一次」仍然收敛。LLM 补丁叠加在它上面，两者不互相替代。

import (
	"path"
	"regexp"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/workflow"
)

// envBoundTools 参数与「上一次执行那台机器/那个员工工作目录」强绑定的探索型工具。
// 这些是一次性摸索行为，固化进流水线后每一步都真跑，副作用大且换环境必然失败。
// 只在病因确实命中它们时才整类剥离，不做无差别删除（用户裁定「出错冗余的过程省略」）。
var envBoundTools = map[string]bool{
	"list_dir": true, "read_file": true, "write_file": true, "grep": true,
	"glob": true, "find": true, "run_terminal_cmd": true,
	"terminal_exec": true, "func_terminal_exec": true,
}

// toolStepFailureRe 对上执行器摘要里「第 N 步工具「X」失败：病因」那一格。
var toolStepFailureRe = regexp.MustCompile(`第\s*(\d+)\s*步工具[「"']([^」"']+)[」"']失败[：:]([^\n；;]*)`)

// absPathHint 绝对路径的形状：盘符、UNC、或 Unix 根起手。
var absPathHint = regexp.MustCompile(`^[a-zA-Z]:[\\/]|^\\\\|^/`)

// stepKey 连续重复调用的去重键：同一工具 + 同一份参数。
func stepKey(s workflow.PipelineStep) string {
	keys := make([]string, 0, len(s.Args))
	for k := range s.Args {
		keys = append(keys, k)
	}
	// map 无序会让同样的参数得到不同的键，先排一下。
	for i := 0; i < len(keys); i++ {
		for j := i + 1; j < len(keys); j++ {
			if keys[j] < keys[i] {
				keys[i], keys[j] = keys[j], keys[i]
			}
		}
	}
	var b strings.Builder
	b.WriteString(s.Tool)
	for _, k := range keys {
		b.WriteString("|")
		b.WriteString(k)
		b.WriteString("=")
		b.WriteString(s.Args[k])
	}
	return b.String()
}

// hasAbsArg 这一格的参数里是否带着绝对路径。
func hasAbsArg(s workflow.PipelineStep) bool {
	for _, v := range s.Args {
		if absPathHint.MatchString(strings.TrimSpace(v)) {
			return true
		}
	}
	return false
}

// relativizeArgs 把绝对路径参数收成相对这份工作目录的最短形式。
//
// 取最后一段而不是硬删前缀：不知道试跑那一刻的工作目录，任何「按上次前缀裁剪」都会
// 在换机器后重新拼出一个绝对路径。取 basename 后由工具的 Resolve 在当前工作目录里找，
// 找不到就由下一轮按病因整类剥离。
func relativizeArgs(args map[string]string) (map[string]string, bool) {
	out := make(map[string]string, len(args))
	changed := false
	for k, v := range args {
		t := strings.TrimSpace(v)
		if !absPathHint.MatchString(t) {
			out[k] = v
			continue
		}
		flat := strings.ReplaceAll(t, `\`, "/")
		base := path.Base(strings.TrimSuffix(flat, "/"))
		if base == "" || base == "." || base == "/" {
			out[k] = v
			continue
		}
		out[k] = base
		changed = true
	}
	return out, changed
}

// renumberExperienceSteps 重排 seq，并保住「第 1 格是入口、末尾有模型产出/产出格」。
// 返回 false 表示这份步骤已经被裁坏了，调用方必须退回上一份，不能拿去试跑。
func renumberExperienceSteps(steps []workflow.PipelineStep) ([]workflow.PipelineStep, bool) {
	out := make([]workflow.PipelineStep, 0, len(steps))
	for _, s := range steps {
		s.Seq = len(out)
		out = append(out, s)
	}
	if len(out) == 0 || out[0].Kind != workflow.StepKindInput {
		return out, false
	}
	hasTerminal := false
	for _, s := range out {
		if s.Kind == workflow.StepKindModel || s.Kind == workflow.StepKindOutput {
			hasTerminal = true
			break
		}
	}
	return out, hasTerminal
}

// splitActionCommandParts 把「一格塞了多条 agent-browser 动作命令」按 && 切开。
//
// 现场（2026-11-09）：轨迹里固化的那一格是
//
//	agent-browser --session job51 fill @e218 "Java" && agent-browser --session job51 click @e187
//
// 一旦前一条失败（一次性 ref 失效），&& 直接短路，搜索按钮从头到尾没被点过；
// 而且这种复合命令绕开了 run_terminal_cmd 层的开页去重钩子，重复试跑时每格都是
// 一次完整的新会话操作。拆成逐格单条后，每格独立调用、失败停在自己那一格，
// 后面的动作才有机会执行，流水线的「打开 → 填词 → 点击」也才真的成立。
//
// 只拆「每一段都是完整 agent-browser 动作命令」的情形：npm install && npm run build
// 之类普通 shell 串联一律原样保留，避免误改语义。智能参数格（Smart）不拆。
func splitActionCommandParts(s workflow.PipelineStep) (string, []string, bool) {
	if s.Kind != workflow.StepKindTool || !isActionCarrierTool(s.Tool) || len(s.Smart) > 0 {
		return "", nil, false
	}
	for _, key := range []string{"command", "cmd", "shell"} {
		raw := s.Args[key]
		if strings.TrimSpace(raw) == "" || !strings.Contains(raw, "&&") {
			continue
		}
		parts := strings.Split(raw, "&&")
		cmds := make([]string, 0, len(parts))
		for _, p := range parts {
			p = strings.TrimSpace(p)
			low := strings.ToLower(p)
			if !strings.Contains(low, "agent-browser") || !experienceActionVerbRe.MatchString(low) {
				return "", nil, false
			}
			cmds = append(cmds, p)
		}
		if len(cmds) < 2 {
			return "", nil, false
		}
		return key, cmds, true
	}
	return "", nil, false
}

// splitCompoundActionSteps 把复合动作格就地拆成逐格单条，并重排 seq。
// 原格那一次工具调用的返回只留在最后一格：中间格继承 Result 会让快照索引重复计数，
// 执行侧也会把半截输出当成核对基准。拆不动就原样退回，绝不静默改语义。
func splitCompoundActionSteps(steps []workflow.PipelineStep) ([]workflow.PipelineStep, []string) {
	out := make([]workflow.PipelineStep, 0, len(steps))
	notes := make([]string, 0, 2)
	changed := false
	for _, s := range steps {
		key, cmds, ok := splitActionCommandParts(s)
		if !ok {
			out = append(out, s)
			continue
		}
		changed = true
		for i, cmd := range cmds {
			ns := s
			args := make(map[string]string, len(s.Args))
			for k, v := range s.Args {
				args[k] = v
			}
			args[key] = cmd
			ns.Args = args
			ns.Label = strings.TrimSpace(s.Label) + "（" + strconv.Itoa(i+1) + "/" +
				strconv.Itoa(len(cmds)) + "）"
			if i < len(cmds)-1 {
				ns.Result, ns.Request, ns.Response = "", "", ""
			}
			out = append(out, ns)
		}
		notes = append(notes, "把第 "+strconv.Itoa(s.Seq)+" 格串了 "+strconv.Itoa(len(cmds))+
			" 条浏览器动作的复合命令拆成逐格单条（前一条失败不再短路掉后面的动作）")
	}
	if !changed {
		return steps, nil
	}
	renum, ok := renumberExperienceSteps(out)
	if !ok {
		return steps, nil
	}
	return renum, notes
}

// normalizeExperienceSteps 每轮试跑前的确定性归一（不依赖 LLM）：
//  1. 把 && 串联的浏览器动作拆成逐格单条；
//  2. 连续重复的 (工具, 参数) 只留第一格；
//  3. 绝对路径参数收成相对；
//  4. 一次性 @eNNN 换成语义定位；
//  5. seq 重排并校验形状。
//
// 它不删探索型工具：那些步骤是不是该留，交给模型思考；只有真的跑失败才按病因裁。
func normalizeExperienceSteps(steps []workflow.PipelineStep) ([]workflow.PipelineStep, []string) {
	return normalizeExperienceStepsWith(steps, "")
}

func normalizeExperienceStepsWith(steps []workflow.PipelineStep,
	extraSnapshot string) ([]workflow.PipelineStep, []string) {
	notes := make([]string, 0, 3)
	// 先拆再归一：拆完的格子才是「一次调用一个动作」，后面的重复去重、ref 语义化
	// 与 seq 重排都落在正确的格子上。第 1 轮试跑就能完整跑到点击，不必白跑一次。
	if split, splitNotes := splitCompoundActionSteps(steps); len(splitNotes) > 0 {
		steps = split
		notes = append(notes, splitNotes...)
	}
	out := make([]workflow.PipelineStep, 0, len(steps))
	last := ""
	for _, s := range steps {
		if s.Kind == workflow.StepKindTool {
			key := stepKey(s)
			if key == last {
				notes = append(notes, "去掉连续重复的 "+s.Tool+" 调用")
				continue
			}
			last = key
			if hasAbsArg(s) {
				args, changed := relativizeArgs(s.Args)
				if changed {
					s.Args = args
					notes = append(notes, "第 "+strconv.Itoa(s.Seq)+" 步 "+s.Tool+" 的绝对路径改成相对路径")
				}
			}
		} else {
			last = ""
		}
		out = append(out, s)
	}
	renum, ok := renumberExperienceSteps(out)
	if !ok {
		// 归一把形状弄坏了（一般不会）：原样退回，让试跑自己报错，绝不静默改语义。
		return steps, nil
	}
	// 一次性浏览器 ref 在重放时必然失效（页面重开一次编号全变）。这也是「整理」的一部分：
	// 生成时就把 @eNNN 换成按 role / 可访问名 / 文本定位的等价写法，动作与数据一字不改，
	// 免得第 1 轮试跑白跑一次。依据只取轨迹里真实返回过的快照行，查不到就不动。
	if relocated, extra := relocateExperienceRefsWith(renum, extraSnapshot); len(relocated) > 0 {
		renum = relocated
		notes = append(notes, extra...)
	}
	return renum, notes
}

// isDeterministicCause 这类病因不需要模型判断，可以直接按规则裁步骤。
//
// 只认「这一步本身带着跑不了的参数 / 工具名」两类。装配类病因（后台任务系统未初始化、
// 工具未装配）不是删步骤能修好的——那是 ToolContext 少了依赖，删掉步骤只会把产出也削没，
// 该交给 LLM 补丁或装配层处理（2026-11-08 已由 bg.Instance() 注入修好）。
func isDeterministicCause(cause string) bool {
	for _, needle := range []string{
		"路径越权", "路径不存在", "No such file", "no such file",
		"未知工具", "unknown tool", "Unknown tool",
	} {
		if strings.Contains(cause, needle) {
			return true
		}
	}
	return false
}

// deterministicFix 按试跑病因整类剥离环境绑定步骤。
//
// 一次处理一整类而不是只删报错那一格：38 步里 35 步是同一次摸索的连续工具调用，
// 一次只删一格的话 maxVerifyAttempts 根本轮不到真正的模型产出步就已经耗尽。
func deterministicFix(steps []workflow.PipelineStep, cause string) ([]workflow.PipelineStep, string) {
	return deterministicFixWith(steps, cause, "")
}

func deterministicFixWith(steps []workflow.PipelineStep, cause,
	extraSnapshot string) ([]workflow.PipelineStep, string) {
	// 「Unknown ref: eNNN」是一次性快照编号失效，不是「这枚工具不该存在」。
	// 优先按快照里记住的 role/名称把定位换语义化；换不成也绝不整类剥离工具格
	// （那会连带删掉 wait / screenshot，动作格又受保护不能删，只会剩一条残废链）。
	if isRefStaleCause(cause) {
		if next, note := relocateExperienceRefsWith(steps, extraSnapshot); len(next) > 0 {
			return next, "确定性自愈（一次性定位失效）：" + note[0]
		}
		return nil, ""
	}
	if !isDeterministicCause(cause) {
		return nil, ""
	}
	m := toolStepFailureRe.FindStringSubmatch(cause)
	badTool := ""
	badSeq := -1
	if len(m) == 4 {
		badSeq, _ = strconv.Atoi(m[1])
		badTool = strings.TrimSpace(m[2])
	}

	// 病因点名了工具：同一枚工具的所有探索型调用一起收掉；否则收掉所有带绝对路径的探索型调用。
	dropByTool := envBoundTools[badTool] || strings.Contains(cause, "未知工具") ||
		strings.Contains(cause, "unknown tool") || strings.Contains(cause, "Unknown tool")
	out := make([]workflow.PipelineStep, 0, len(steps))
	dropped := 0
	for _, s := range steps {
		if s.Kind != workflow.StepKindTool {
			out = append(out, s)
			continue
		}
		// ⚠ 用户任务里的真实 UI 动作不是「环境绑定的一次性探索」，整类剥离不许碰：
		// 2026-11-08 现场就是把 fill / click 连同其它终端命令一起删光，
		// 生成的工作流能打开，却再也不会执行「搜索 Java」这个动作。
		if isCriticalActionStep(s) {
			out = append(out, s)
			continue
		}
		hit := false
		if dropByTool && badTool != "" {
			hit = s.Tool == badTool
		} else {
			hit = envBoundTools[s.Tool] && (hasAbsArg(s) || s.Seq == badSeq)
		}
		if hit {
			dropped++
			continue
		}
		out = append(out, s)
	}
	if dropped == 0 {
		return nil, ""
	}
	renum, ok := renumberExperienceSteps(out)
	if !ok {
		return nil, ""
	}
	why := "确定性自愈：按「" + strings.TrimSpace(cause) + "」剥掉 " +
		strconv.Itoa(dropped) + " 格环境绑定/不可用的工具步骤（没动入口、模型与产出）"
	if len(why) > 220 {
		why = why[:220] + "…"
	}
	return renum, why
}
