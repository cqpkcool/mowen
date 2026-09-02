package guard

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// TextLoopDetector 纯文本空转检测（复盘 8.5）。
//
// 与 StagnationDetector（基于工具结果）互补：本检测器在「模型未发起任何工具调用」的轮次里，
// 对模型当轮产出的 content 做跨轮重复计数。reasoning 不影响重复判定（仅作诊断备注），
// 因为部分模型可能每轮 reasoning 不同但 content 完全一致——对用户而言这同样是空转。
//
// 复用停滞护栏的三项配置（stagnationThreshold / stagnationFeedbackAt / stagnationFeedback），
// 不再引入新配置字段与前端面板改动。
type TextLoopDetector struct {
	threshold       int
	feedbackAt      int
	feedbackEnabled bool

	// lastContent 上一轮 content 原文，用于重复判定（主指标）。
	lastContent string
	// lastReasoning 上一轮 reasoning 原文（诊断用，不影响判定）。
	lastReasoning string
	// streak 连续相同 content 的轮数（从 1 开始；首轮必为 1，属正常，不触发任何干预）。
	streak int
	// reasoningVarying 记录在 content 重复期间 reasoning 是否变化过（用于诊断）。
	reasoningVarying bool
}

// NewTextLoopDetector 构造。
func NewTextLoopDetector(threshold, feedbackAt int, feedbackEnabled bool) *TextLoopDetector {
	threshold = maxInt(2, threshold)
	fa := maxInt(1, feedbackAt)
	if fa >= threshold {
		fa = maxInt(1, threshold - 1)
	}
	return &TextLoopDetector{threshold: threshold, feedbackAt: fa, feedbackEnabled: feedbackEnabled}
}

// TextLoopVerdict 一轮检测结果的判定。
type TextLoopVerdict struct {
	// Streak 连续相同文本的轮数。
	Streak int
	// Looped 已达硬阈值，应终止本轮循环。
	Looped bool
	// NeedsFeedback 未达硬阈值、但已达反馈触发点，应注入非致命告警让模型自愈。
	NeedsFeedback bool
	// DiagInfo 首次重复（streak>=2）时的诊断信息；streak<2 时为空字符串。
	// 包含 content/reasoning 的截断预览，供调用方写入日志方便人工排查。
	DiagInfo string
}

// Observe 观察一轮「无工具调用」的模型输出。
//
// 判定指标：content 是否与上一轮完全相同。reasoning 不影响重复判定——
// 即使 reasoning 每轮变化，只要 content 连续重复就计入 streak。
// 这修复了「模型每轮 reasoning 不同但输出相同内容」无法被检测的盲区。
func (d *TextLoopDetector) Observe(content, reasoning string) *TextLoopVerdict {
	var diag string

	if nz(content) == d.lastContent {
		// content 重复 → 累加 streak
		d.streak++
		// 检测 reasoning 在 content 重复期间是否变化（诊断用）
		if nz(reasoning) != d.lastReasoning && !d.reasoningVarying {
			d.reasoningVarying = true
		}
		// streak 刚达到 2（首次检测到重复）：生成诊断信息
		if d.streak == 2 {
			diag = d.buildDiag(content, reasoning)
		}
	} else {
		// content 变化 → 重置 streak，记录新基准
		d.streak = 1
		d.lastContent = content
		d.lastReasoning = reasoning
		d.reasoningVarying = false
	}

	looped := d.streak >= d.threshold
	needsFeedback := d.feedbackEnabled && d.streak >= d.feedbackAt && !looped
	return &TextLoopVerdict{Streak: d.streak, Looped: looped, NeedsFeedback: needsFeedback, DiagInfo: diag}
}

// buildDiag 构建诊断信息：当首次检测到重复（streak=2）时，记录前后两轮的 content/reasoning 摘要。
func (d *TextLoopDetector) buildDiag(content, reasoning string) string {
	var sb strings.Builder
	sb.WriteString("=== 文本空转诊断（首次重复 streak=2）===\n")
	sb.WriteString(fmt.Sprintf("  content[%d] = %s\n", len(content), truncateForDiag(content)))
	sb.WriteString(fmt.Sprintf("reasoning[%d] = %s\n", len(reasoning), truncateForDiag(reasoning)))
	sb.WriteString(fmt.Sprintf("  prev_content[%d] = %s\n", len(d.lastContent), truncateForDiag(d.lastContent)))
	sb.WriteString(fmt.Sprintf("prev_reasoning[%d] = %s\n", len(d.lastReasoning), truncateForDiag(d.lastReasoning)))
	return sb.String()
}

// truncateForDiag 截断到 300 字符用于诊断日志（保留首尾各 150 字符，中间用 ... 省略）。
func truncateForDiag(s string) string {
	if len(s) <= 300 {
		return s
	}
	runes := []rune(s)
	if len(runes) <= 300 {
		return s
	}
	return string(runes[:150]) + " … [省略 " + itoa(len(runes)-300) + " 字符] … " + string(runes[len(runes)-150:])
}

// FeedbackMessage 生成可操作告警文本：提示模型停止重复、直接给结论或改用工具。
func FeedbackMessageText(streak int) string {
	return "[系统提示] 你已连续 " + itoa(streak) +
		" 轮输出了完全相同的内容（含推理/思考），却没有任何工具调用或实质进展。" +
		"请停止重复：要么直接给出最终结论回复用户，要么改用工具获取新信息后再继续。"
}

// Reset 重置内部状态（新会话/新轮次时调用）。
func (d *TextLoopDetector) Reset() {
	d.lastContent = ""
	d.lastReasoning = ""
	d.streak = 0
	d.reasoningVarying = false
}

// CurrentStreak 当前连续相同计数（用于日志/调试）。
func (d *TextLoopDetector) CurrentStreak() int { return d.streak }

// PeekLast 上一次观察到的内容预览（用于外部日志补充 request 参数）。
func (d *TextLoopDetector) PeekLast() (content, reasoning string) { return d.lastContent, d.lastReasoning }

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [24]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// ---- 以下辅助函数复用自 stagnation_detector.go，避免包内重复定义 ----

// peekArgsFromMap 从参数 map 中取前两个键值做简短预览（每值截断 40 字符），用于诊断日志。
func peekArgsFromMap(args map[string]interface{}) string {
	if args == nil || len(args) == 0 {
		return ""
	}
	var sb strings.Builder
	n := 0
	for k, v := range args {
		if n >= 2 {
			break
		}
		vs := fmt.Sprint(v)
		if len([]rune(vs)) > 40 {
			vs = string([]rune(vs)[:40]) + "…"
		}
		if sb.Len() > 0 {
			sb.WriteString(", ")
		}
		sb.WriteString(k)
		sb.WriteString("=")
		sb.WriteString(vs)
		n++
	}
	return sb.String()
}

// ArgsToMap 将 jsonx.Object 转为 map[string]interface{}（兼容 peekArgsFromMap）。
func ArgsToMap(o jsonx.Object) map[string]interface{} {
	if o == nil || o.IsEmpty() {
		return nil
	}
	m := make(map[string]interface{})
	for _, k := range o.Keys() {
		m[k] = o[k]
	}
	return m
}
