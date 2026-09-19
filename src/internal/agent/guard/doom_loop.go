package guard

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/client/model"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// DoomLoopDetector 「同工具 + 同参数」打转检测（P0-4，对齐 opencode DOOM_LOOP_THRESHOLD）。
//
// 与 StagnationDetector 的分工（两者并存，不可互相替代）：
//
//	┌────────────┬───────────────────────────┬───────┬──────────────┐
//	│ 检测器      │ 签名                       │ 阈值  │ 处置         │
//	├────────────┼───────────────────────────┼───────┼──────────────┤
//	│ DoomLoop   │ 工具名 + 参数（**不含输出**）│ 3     │ 告警 / 暂停  │
//	│ Stagnation │ 工具名 + 参数 + 输出        │ 12    │ 暂停 / 终止  │
//	└────────────┴───────────────────────────┴───────┴──────────────┘
//
// 为什么必须分离：真实打转的特征是「同参数、每次输出略有不同」——时间戳、随机序、
// 进度百分比都会让输出变化。StagnationDetector 的签名含输出，这类真打转**永远命中不了**；
// 而它的硬阈值又高达 20（20 × 20k 字符回喂之后才终止，上下文早已被撑爆）。
type DoomLoopDetector struct {
	// threshold 同工具同参数连续 N 次即触发（默认 3）。
	threshold int
	// action 触发后的动作："warn"（注入告警，把决定权留给模型）/"pause"（暂停该工具）。
	action string
	lastSig string
	streak  int
	// warned 本轮 streak 是否已告警过（同一 streak 只打扰模型一次）。
	warned bool
}

// doomLoopActionWarn / doomLoopActionPause 合法动作常量。
const (
	doomLoopActionWarn  = "warn"
	doomLoopActionPause = "pause"
)

// doomLoopRelaxedTools 天然会被连续多次调用的工具（增量编辑类）：
// 对它们放宽阈值，避免把「连续改同一文件的第 3、4、5 处」误判为打转。
var doomLoopRelaxedTools = map[string]bool{
	"search_replace":    true,
	"edit_file":         true,
	"apply_patch":       true,
	"str_replace_editor": true,
}

// doomLoopRelaxFactor 增量型工具的阈值放宽倍数。
const doomLoopRelaxFactor = 3

// NewDoomLoopDetector 构造 doom-loop 检测器。
// threshold 下限夹到 2（1 次不构成「连续」）；action 非法值回落 warn。
func NewDoomLoopDetector(threshold int, action string) *DoomLoopDetector {
	if threshold < 2 {
		threshold = 2
	}
	if action != doomLoopActionPause {
		action = doomLoopActionWarn
	}
	return &DoomLoopDetector{threshold: threshold, action: action}
}

// Action 当前动作（warn / pause）。
func (d *DoomLoopDetector) Action() string {
	if d == nil || d.action == "" {
		return doomLoopActionWarn
	}
	return d.action
}

// IsPause 是否为 pause 动作。
func (d *DoomLoopDetector) IsPause() bool { return d.Action() == doomLoopActionPause }

// Observe 观察一次工具调用，返回 (当前连续次数, 本次是否触发)。
//
// 签名 = 工具名 + 参数（**不含输出**）——这是它与 StagnationDetector 的本质区别。
// 只读工具豁免（反复读同一文件是正常行为，与 Stagnation 一致）。
// 同一 streak 只触发一次（warned 标记在签名变化时复位）。
func (d *DoomLoopDetector) Observe(tc model.ToolCall, sem tsvc.ToolSemantics) (int, bool) {
	if d == nil {
		return 0, false
	}
	if sem == tsvc.READ_ONLY {
		d.lastSig = ""
		d.streak = 0
		d.warned = false
		return 0, false
	}
	sig := tc.Fingerprint()
	if sig == d.lastSig {
		d.streak++
	} else {
		d.streak = 1
		d.lastSig = sig
		d.warned = false
	}
	if d.streak < d.effectiveThreshold(tc.Name) {
		return d.streak, false
	}
	if d.warned {
		return d.streak, false
	}
	d.warned = true
	return d.streak, true
}

// effectiveThreshold 该工具的实际触发阈值（增量编辑类工具放宽）。
func (d *DoomLoopDetector) effectiveThreshold(tool string) int {
	if doomLoopRelaxedTools[strings.ToLower(tool)] {
		return d.threshold * doomLoopRelaxFactor
	}
	return d.threshold
}

// Reset 重置状态（新会话 / 新轮次调用）。
func (d *DoomLoopDetector) Reset() {
	if d == nil {
		return
	}
	d.lastSig = ""
	d.streak = 0
	d.warned = false
}

// FeedbackMessage 生成告警文案。
//
// 与 stagnation 文案的关键区别：这里**给出三条明确出路**（换参数 / 换工具 / 给结论），
// 而不是泛化的「你重复了」——后者只会让模型再换一种方式重跑一次。
func (d *DoomLoopDetector) FeedbackMessage(tc model.ToolCall, streak int) string {
	if d == nil {
		return ""
	}
	peek := peekArgs(tc.Args())
	var sb strings.Builder
	sb.WriteString("[系统提示] 你已连续 ")
	sb.WriteString(fmt.Sprint(streak))
	sb.WriteString(" 次用完全相同的参数调用「")
	sb.WriteString(tc.Name)
	sb.WriteString("」")
	if peek != "" {
		sb.WriteString("（参数：")
		sb.WriteString(peek)
		sb.WriteString("）")
	}
	sb.WriteString("。这通常是卡住了，请：① 换一组参数（如缩小范围、改用别的关键词）；")
	sb.WriteString("② 换用其他工具获取信息；")
	sb.WriteString("③ 若信息已足够，直接给出结论并停止调用工具。")
	return sb.String()
}
