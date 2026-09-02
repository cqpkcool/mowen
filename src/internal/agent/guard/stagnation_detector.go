// Package guard agent 层护栏：停滞 / 文本空转检测。
//
// 对应 Java com.mowen.chatroom.agent.guard。
package guard

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/client/model"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// nz null/空白安全取值（Go 无 null string，保留同名对齐 Java 调用点语义）。
func nz(s string) string { return s }

// StagnationDetector 停滞检测器——判断 agent 是否在「相同工具 + 相同参数 + 相同输出」的死循环中。
//
// 签名公式: fingerprint(name|arguments) + output。
// 只有当「工具名 + 调用参数 + 输出文本」三者完全一致时才计入连续相同次数，
// 避免像 search_replace 这种「每次改不同位置但返回文案相同」的场景被误判。
//
// 分级升级：
//   - streak 达到 feedbackAt（默认第 3 次）且工具返回无异常时，注入非致命告警让 LLM 自愈（不终止）；
//   - streak 达到 threshold（停滞硬阈值）时判定停滞并终止。
//
// 仅当工具返回「正常无异常」（r.Ok=true 且输出不含异常关键词）才注入提前反馈。
type StagnationDetector struct {
	// 输出文本中出现任一标记即视为「含异常」，不触发提前反馈。
	threshold       int
	feedbackAt      int
	feedbackEnabled bool
	lastSignature   string
	streak          int
}

// ABNORMAL_MARKERS 输出文本若出现任一标记即视为「含异常」，不触发提前反馈。
var abnormalMarkers = []string{
	// 英文强异常信号
	"Exception", "Traceback", "NullPointer", "StackOverflow",
	"Permission denied", "Access denied", "No such file", "Caused by",
	"at com.", "at java.", "at sun.", "denied", "not found",
	// 中文异常描述
	"拒绝访问", "无权", "异常", "报错", "错误", "失败", "不存在", "找不到", "无法访问",
}

// NewStagnationDetector 构造。
//
// threshold 停滞硬阈值（内部下限 2）；feedbackAt 提前反馈触发点（防御夹取到 [1, threshold-1]）；
// feedbackEnabled 是否启用提前反馈。
func NewStagnationDetector(threshold, feedbackAt int, feedbackEnabled bool) *StagnationDetector {
	threshold = maxInt(2, threshold)
	// 防御：反馈点必须 >=1 且 < threshold，否则退化为硬阈值前一步，避免永不触发
	fa := maxInt(1, feedbackAt)
	if fa >= threshold {
		fa = maxInt(1, threshold-1)
	}
	return &StagnationDetector{threshold: threshold, feedbackAt: fa, feedbackEnabled: feedbackEnabled}
}

// Verdict 一次观察的判定结果。
type Verdict struct {
	// Streak 当前连续相同次数（从 1 开始）。
	Streak int
	// Stagnated 是否已达停滞阈值。
	Stagnated bool
	// NeedsFeedback 是否需要在下一轮向 LLM 注入非致命告警（已连续重复且返回正常无异常，但尚未达硬阈值）。
	NeedsFeedback bool
	// ToolName 触发停滞/反馈的工具名（用于提示文案）。
	ToolName string
	// Signature 本次签名的完整内容（用于诊断日志）。
	Signature string
	// Skipped 是否因「只读/幂等工具」被豁免（相同结果属正常，不计入停滞）。
	Skipped bool
	// DiagInfo 首次重复（streak=2）时的诊断信息；streak<2 时为空字符串。
	DiagInfo string
}

// Observe 观察一次工具调用的输出，返回判定结果。
//
// 只读/幂等工具返回相同结果属正常（如反复读同一文件），不计入停滞检测；
// 同时重置 streak，避免污染后续变更型工具的重复计数。纯调用打转仍由 loop 检测器兜底。
func (d *StagnationDetector) Observe(tc model.ToolCall, result tsvc.ToolResult, semantics tsvc.ToolSemantics) *Verdict {
	if semantics == tsvc.READ_ONLY {
		d.lastSignature = ""
		d.streak = 0
		return &Verdict{Streak: 0, Stagnated: false, NeedsFeedback: false, ToolName: tc.Name, Signature: "", Skipped: true}
	}
	sig := tc.Fingerprint() + "\x01" + nz(result.Output)

	var diag string
	if sig == d.lastSignature {
		d.streak++
		if d.streak == 2 {
			diag = d.buildStagnationDiag(tc, result)
		}
	} else {
		d.streak = 1
		d.lastSignature = sig
	}

	stagnated := d.streak >= d.threshold
	// 提前反馈：启用 + 已达 feedbackAt + 尚未达硬阈值 + 返回正常无异常——给 LLM 一次自愈机会
	needsFeedback := d.feedbackEnabled && d.streak >= d.feedbackAt && !stagnated && isAbnormalFree(result)
	return &Verdict{Streak: d.streak, Stagnated: stagnated, NeedsFeedback: needsFeedback, ToolName: tc.Name, Signature: sig, Skipped: false, DiagInfo: diag}
}

// isAbnormalFree 工具返回是否「正常无异常」：r.Ok=true 且输出文本不含任何异常关键词。
// 用于决定是否注入提前反馈——工具已报错时不额外打扰（模型能从错误文本自救）。
func isAbnormalFree(r tsvc.ToolResult) bool {
	if !r.Ok {
		return false
	}
	if r.Output == "" {
		return true
	}
	for _, marker := range abnormalMarkers {
		if strings.Contains(r.Output, marker) {
			return false
		}
	}
	return true
}

// Reset 重置内部状态（新会话/新轮次时调用）。
func (d *StagnationDetector) Reset() {
	d.lastSignature = ""
	d.streak = 0
}

// ShouldHardTerminateOnStagnation 温和终止决策：已达停滞阈值时，若已被暂停的工具数达到上限，
// 说明已多次给模型换路机会仍无法推进，判定真正卡死→应硬终止；否则应先暂停当前工具、给模型一次换路机会。
func ShouldHardTerminateOnStagnation(pausedCount, pauseLimit int) bool {
	return pausedCount >= pauseLimit
}

// CurrentStreak 当前连续相同计数（用于日志/调试）。
func (d *StagnationDetector) CurrentStreak() int { return d.streak }

// buildStagnationDiag 构建停滞诊断信息：首次检测到工具重复调用（streak=2）时，记录工具名+参数+输出摘要。
func (d *StagnationDetector) buildStagnationDiag(tc model.ToolCall, result tsvc.ToolResult) string {
	var sb strings.Builder
	sb.WriteString("=== 停滞诊断（首次重复 streak=2）===\n")
	sb.WriteString("  tool=" + tc.Name + "\n")
	sb.WriteString("  args=" + peekArgs(tc.Args()) + "\n")
	output := nz(result.Output)
	if len(output) > 300 {
		runes := []rune(output)
		output = string(runes[:150]) + " … [省略 " + fmt.Sprint(len(runes)-300) + " 字符] … " + string(runes[len(runes)-150:])
	}
	sb.WriteString(" output[" + fmt.Sprint(len(nz(result.Output))) + "]=" + output + "\n")
	sb.WriteString("  ok=" + fmt.Sprint(result.Ok) + "\n")
	return sb.String()
}

// FeedbackMessage 生成可操作告警文本：含工具名 + 参数预览 + 换参/换工具建议，
// 让 LLM 下一轮能针对性地打破重复，而非收到一条泛化的「你重复了」。
func FeedbackMessage(tc model.ToolCall, streak int) string {
	var sb strings.Builder
	sb.WriteString("[系统提示] 你已连续 ")
	sb.WriteString(fmt.Sprint(streak))
	sb.WriteString(" 次用完全相同的参数调用工具「")
	sb.WriteString(tc.Name)
	sb.WriteString("」")
	peek := peekArgs(tc.Args())
	if peek != "" {
		sb.WriteString("（参数：")
		sb.WriteString(peek)
		sb.WriteString("）")
	}
	sb.WriteString("并得到完全相同的结果。请检查是否陷入重复：尝试更换参数、")
	sb.WriteString("换用其他工具，或直接给出最终结论；若确实无需继续，请停止调用工具并回复用户。")
	return sb.String()
}

// peekArgs 从工具参数中取前两个键值做简短预览（每值截断 40 字），用于可操作告警。
func peekArgs(args jsonx.Object) string {
	if args == nil || args.IsEmpty() {
		return ""
	}
	var sb strings.Builder
	n := 0
	for _, k := range args.Keys() {
		if n >= 2 {
			break
		}
		v := fmt.Sprint(args[k])
		if len([]rune(v)) > 40 {
			v = string([]rune(v)[:40]) + "…"
		}
		if sb.Len() > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(k)
		sb.WriteString("=")
		sb.WriteString(v)
		n++
	}
	return sb.String()
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
