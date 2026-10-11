package buildmessage

import (
	"fmt"
	"strings"
)

// 本文件实现 P0-1「工具输出分类型截断」，是**回喂截断与副仓召回共用的唯一口径**。
//
// 原先住在 agent/impl：那时只有主循环一处调用者。召回工具（recall_context）同样要把
// 几万字符的存档原文裁到预算内，若各写一套就会分叉——而分叉的方向几乎必然是
// 「召回侧退回纯头部截断」，等于把这里根治掉的失效模式重新引进来。
//
// 背景（根因链 R1）：旧实现的 clip() 是纯头部截断——超过上限就砍掉后面全部内容。
// 而终端 / 测试 / 构建日志这类输出，模型真正需要的是「命令头（我在跑什么）+ 尾部失败原因」，
// 中间才是噪声。纯头部截断导致**模型永远看不到失败原因**，于是反复重跑同一条命令。
//
// 形态（对齐 codex truncate_middle_chars + pi tools/truncate.ts 的分类思想）：
//   - 代码/文档类工具：保头（开头是定义与结构，尾部往往是重复的收尾）；
//   - 终端/日志类工具：保头 + 保尾，砍中段——且切点对齐到整行，不切半行。
//
// 无论哪种形态都回传「原始规模 + 被砍掉多少」，让模型知道自己看的是残缺版本
// （codex 的 "Warning: truncated output" 思想），从而知道该重新调用还是该换路。

// TruncateMode 截断形态。
type TruncateMode int

const (
	// TruncateHead 保头部（代码 / 文档：开头是定义与结构）。
	TruncateHead TruncateMode = iota
	// TruncateMiddle 保头 + 保尾、砍中段（日志 / 测试 / 终端：尾部是失败原因与结果摘要）。
	TruncateMiddle
)

// truncateModeByTool 按工具语义分类。
// 命令行输出（默认形态）绝大多数是日志：头部是命令与开始部分，尾部是最终结果或错误。
var truncateModeByTool = map[string]TruncateMode{
	"read_file":        TruncateHead,
	"list_dir":         TruncateHead,
	"grep":             TruncateHead,
	"doc_extract_text": TruncateHead,
	// doc_read 产出整篇 Markdown：头部是「这是哪份文档、什么格式」与锚点形状，
	// 尾部只是最后一页——按中段截会把锚点切没，模型接着就按不存在的锚点发改写。
	"doc_read": TruncateHead,
	"pdf_extract_text": TruncateHead,
	"run_terminal_cmd": TruncateMiddle,
}

// defaultTruncateMode 未登记工具的默认形态：中段截断。
// 理由：未登记的多为命令/抓取类工具，其输出同样是「头=在做什么，尾=结果/报错」的日志形态；
// 而纯头部截断会砍掉错误信号，正是 R1 根因链的成因。
const defaultTruncateMode = TruncateMiddle

// ToolTruncateMode 取工具的截断形态（未登记则用默认形态）。
func ToolTruncateMode(name string) TruncateMode {
	if m, ok := truncateModeByTool[name]; ok {
		return m
	}
	return defaultTruncateMode
}

// TruncateToolOutput 按形态截断工具输出，并回传「原始规模 + 被砍掉多少」的元信息。
//
// headRatio 仅对 TruncateMiddle 生效：头部占比（0–100）。<=0 时退化为纯头部截断
// （等价于旧的 clip 行为，配置侧提供回退开关）。
//
// 不变量：
//  1. limit<=0 或内容本身未超限 → 原样返回（与 clip 一致，零开销）；
//  2. 中段截断的切点对齐到整行，绝不产生半行（半行会把错误前缀砍掉，等于白保尾部）；
//  3. 任何形态都附带「原始 N 字符 / M 行」元信息，模型据此判断是否需要重新调用。
func TruncateToolOutput(s string, limit int, mode TruncateMode, headRatio int) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	r := []rune(s)
	orig := len(r)
	if orig <= limit {
		return s
	}
	lines := strings.Count(s, "\n") + 1
	if mode != TruncateMiddle || headRatio <= 0 {
		return truncateHeadOnly(r, limit, orig, lines)
	}
	if headRatio > 100 {
		headRatio = 100
	}
	headN := limit * headRatio / 100
	tailN := limit - headN
	if tailN <= 0 {
		return truncateHeadOnly(r, limit, orig, lines)
	}
	head := cutToLastNewline(string(r[:headN]))
	tail := cutFromFirstNewline(string(r[orig-tailN:]))
	return head +
		fmt.Sprintf("\n…[中段已省略 %d 字符；原始共 %d 字符 / %d 行。\n"+
			"⚠️ 输出已截断：头部为命令/开始部分，尾部为最终结果或错误信息，中间为省略部分]",
			orig-limit, orig, lines) +
		"\n" + tail
}

// truncateHeadOnly 纯头部截断（保留 clip 的原有语义 + 元信息增强）。
func truncateHeadOnly(r []rune, limit, orig, lines int) string {
	return string(r[:limit]) + fmt.Sprintf(
		"\n…[已截断 %d 字符；原始共 %d 字符 / %d 行。如需查看其余部分，请缩小范围重新读取]",
		orig-limit, orig, lines)
}

// cutToLastNewline 回退到最后一个换行（保留该换行），避免头部以半行结尾。
func cutToLastNewline(s string) string {
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		return s[:i+1]
	}
	return s
}

// cutFromFirstNewline 前进到第一个换行之后，避免尾部以半行开头。
func cutFromFirstNewline(s string) string {
	if i := strings.Index(s, "\n"); i >= 0 {
		return s[i+1:]
	}
	return s
}
