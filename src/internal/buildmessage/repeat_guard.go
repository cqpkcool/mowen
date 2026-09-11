package buildmessage

import (
	"sort"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/client/model"
)

// 反重复执行闭环检测（P2-1，2026-09-11 新增）——**纯诊断，绝不终止任务**。
//
// ⚠️ 红线：不要复活 DeliverableGuard 那种「判定重复就终止任务」的机制。它会把正常的
// 迭代精修误判为重复劳动，从而腰斩尚未完成的修改。判定「重复劳动」要看
// 「是否从零重建整个交付物」，而不是「同一文件被写了几次」。
// 本文件只产出信号（供日志观测与台账标注），不做任何终止/拦截动作。
//
// 检测信号：同一路径被「整份写入」（write_file / create_files）≥ 2 次，
// 且每次写入的规模相近——规模相近说明是**从零重建**（每次都是完整一份），
// 而非渐进增长（增量修改会让规模单调变化）。

// RepeatSignal 一次「疑似重复重建」信号。
type RepeatSignal struct {
	Path       string // 被反复整份写入的路径
	WriteCount int    // 整份写入次数
	Sizes      []int  // 各次写入的规模（优先取「行数」，其次「字符数」；解析不到则为 0）
	Similar    bool   // 各次规模是否相近（相近 = 更可能是从零重建）
}

// repeatSimilarRatio 判定「规模相近」的最大倍差。1.33 表示最大规模不超过最小的 1.33 倍。
const repeatSimilarRatio = 1.33

// DetectRepeatRebuild 扫描消息列表，返回所有「疑似从零重复重建」的信号（按路径升序，输出稳定）。
// 纯函数：不修改入参，无副作用。
func DetectRepeatRebuild(ms []model.ChatMessage) []RepeatSignal {
	// 1) tool_call_id → 工具结果文本（用于取规模）
	results := map[string]string{}
	for _, m := range ms {
		if m.Role == model.RoleTool && m.ToolCallID != "" {
			results[m.ToolCallID] = m.Content
		}
	}
	// 2) 只统计「整份写入」类工具（增量修改不算重建）
	type stat struct {
		count int
		sizes []int
	}
	byPath := map[string]*stat{}
	var order []string
	for _, m := range ms {
		for _, tc := range m.ToolCalls {
			isWrite, created := isLedgerWriteTool(tc.Name)
			if !isWrite || !created {
				continue
			}
			// 仅文件整份写入参与判定（终端/媒体/业务实体的语义不同，避免噪声）
			if tc.Name != "write_file" && tc.Name != "create_files" {
				continue
			}
			p := normalizeLedgerPath(ledgerPathFromArgs(tc.Arguments))
			if p == "" {
				continue
			}
			st := byPath[p]
			if st == nil {
				st = &stat{}
				byPath[p] = st
				order = append(order, p)
			}
			st.count++
			st.sizes = append(st.sizes, ledgerSizeOf(results[tc.ID]))
		}
	}
	// 3) 产出信号
	out := make([]RepeatSignal, 0)
	for _, p := range order {
		st := byPath[p]
		if st.count < 2 {
			continue
		}
		sig := RepeatSignal{Path: p, WriteCount: st.count, Sizes: st.sizes}
		sig.Similar = sizesSimilar(st.sizes)
		out = append(out, sig)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// sizesSimilar 判定各次规模是否相近：有效规模数 ≥ 2，且 max/min <= repeatSimilarRatio。
// 规模解析不到（全 0）时返回 false——宁可漏报也不误报（与台账同一原则）。
func sizesSimilar(sizes []int) bool {
	valid := make([]int, 0, len(sizes))
	for _, s := range sizes {
		if s > 0 {
			valid = append(valid, s)
		}
	}
	if len(valid) < 2 {
		return false
	}
	min, max := valid[0], valid[0]
	for _, v := range valid {
		if v < min {
			min = v
		}
		if v > max {
			max = v
		}
	}
	if min <= 0 {
		return false
	}
	return float64(max)/float64(min) <= repeatSimilarRatio
}

// ledgerSizeOf 从工具结果文本里解析产出规模：优先「共 N 行」，其次「N 字符」，
// 再次「N 行」。解析不到返回 0（宁可漏报也不误报，与台账同一原则）。
func ledgerSizeOf(content string) int {
	c := strings.TrimSpace(content)
	if c == "" {
		return 0
	}
	if n, ok := numberBetween(c, "共", "行"); ok {
		return n
	}
	if n, ok := numberBefore(c, "字符"); ok {
		return n
	}
	if n, ok := numberBefore(c, "行"); ok {
		return n
	}
	return 0
}

// numberBetween 取 open 与 close 之间的首个整数（如「共 858 行」→ 858）。
func numberBetween(s, open, close string) (int, bool) {
	i := strings.Index(s, open)
	if i < 0 {
		return 0, false
	}
	rest := s[i+len(open):]
	j := strings.Index(rest, close)
	if j < 0 {
		return 0, false
	}
	return firstInt(rest[:j])
}

// numberBefore 取 close 之前片段里的首个整数（如「38080 字符」→ 38080）。
func numberBefore(s, close string) (int, bool) {
	i := strings.Index(s, close)
	if i <= 0 {
		return 0, false
	}
	return firstInt(s[:i])
}

// firstInt 取片段里第一段连续数字。
func firstInt(s string) (int, bool) {
	start := -1
	for i := 0; i < len(s); i++ {
		if s[i] >= '0' && s[i] <= '9' {
			start = i
			break
		}
	}
	if start < 0 {
		return 0, false
	}
	end := start
	for end < len(s) && s[end] >= '0' && s[end] <= '9' {
		end++
	}
	n, err := strconv.Atoi(s[start:end])
	if err != nil {
		return 0, false
	}
	return n, true
}
