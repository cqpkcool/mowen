package compaction

import (
	"regexp"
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

// repeatSignal 一次「疑似重复重建」信号。
type repeatSignal struct {
	Path       string      // 被反复整份写入的路径
	WriteCount int         // 整份写入次数
	Sizes      []writeSize // 各次写入的规模（单位跟着数字一起记，见 writeSize）
	Similar    bool        // 各次规模是否相近（相近 = 更可能是从零重建）
}

// repeatSimilarRatio 判定「规模相近」的最大倍差。1.33 表示最大规模不超过最小的 1.33 倍。
const repeatSimilarRatio = 1.33

// detectRepeatRebuild 扫描消息列表，返回所有「疑似从零重复重建」的信号（按路径升序，输出稳定）。
// 纯函数：不修改入参，无副作用。
func detectRepeatRebuild(ms []model.ChatMessage) []repeatSignal {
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
		sizes []writeSize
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
			st.sizes = append(st.sizes, parseWriteSize(results[tc.ID]))
		}
	}
	// 3) 产出信号
	out := make([]repeatSignal, 0)
	for _, p := range order {
		st := byPath[p]
		if st.count < 2 {
			continue
		}
		sig := repeatSignal{Path: p, WriteCount: st.count, Sizes: st.sizes}
		sig.Similar = sizesSimilar(st.sizes)
		out = append(out, sig)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// sizesSimilar 判定各次写入规模是否相近：**只在同一单位内**比 max/min。
//
// 单位不能混着比（评审 D-27）：「共 858 行 / 38080 字符」与「已截断…原始共 38080 字符 / 858 行」
// 是同一个文件的同一次重建，一个偏要说行数、一个偏要说字符数，比值 44 倍 —— 混在一起比
// 会让「从零重建」这个唯一的重复劳动信号在结果被截断过之后**静默失效**。
// 某个单位凑不满两个样本时按「宁可漏报也不误报」返回 false（与台账同一原则）。
func sizesSimilar(sizes []writeSize) bool {
	return similarInUnit(sizes, func(s writeSize) int { return s.chars }) ||
		similarInUnit(sizes, func(s writeSize) int { return s.lines })
}

// similarInUnit 取某一个单位下的全部有效规模，判 max/min 是否落在 repeatSimilarRatio 内。
func similarInUnit(sizes []writeSize, of func(writeSize) int) bool {
	valid := make([]int, 0, len(sizes))
	for _, s := range sizes {
		if v := of(s); v > 0 {
			valid = append(valid, v)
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

// writeSize 一次写入产出的规模。两个单位各记各的数，解析不到就是 0 ——
// 关键不是"取哪个"，而是**每个数字都带着它自己的单位**被取出（评审 D-27）。
type writeSize struct {
	chars int
	lines int
}

// writeSizePairRe 匹配「数字 + 紧跟其后的单位词」。旧写法是"在『共』和『行』之间找第一个整数"，
// 于是「原始共 38080 字符 / 858 行」里它抓到的是 38080 却按行数记 —— 单位是猜的。
var writeSizePairRe = regexp.MustCompile(`([0-9]+)\s*(字符|行)`)

// selfReportLookbackBytes 判断一个数字属不属于「自述规模」时往前看的字节数。
// 「原始 / 共」这类关键词紧贴数字之前，16 字节足够；按字节切可能切断前一个 rune，
// 但这里只做 strings.Contains，needle 完整落在窗口内才可能命中，不影响判定。
const selfReportLookbackBytes = 16

// parseWriteSize 从工具结果文本里解析出 (字符数, 行数)。
//
// 三种真实形态都要照顾到：
//   - 写工具一手结果：「已创建 a.html，共 858 行 / 38080 字符。」
//   - 全项目唯一截断器的自述：「…[已截断 4500 字符；原始共 38080 字符 / 858 行。…]」+ 尾部原文
//   - 阶梯第 1 级的折叠标记：「[工具结果已折叠，原文 38080 字符，需要原文可整条重取]」
//
// 同一单位有多个候选时，优先取**自述位置**的那个（前面 16 字节里出现「原始」或「共」），
// 这样被截断结果里那段尾部原文混进来的数字不会顶掉真正的规模自述。
func parseWriteSize(content string) writeSize {
	var out writeSize
	full := writeSizePairRe.FindAllStringSubmatchIndex(content, -1)
	if len(full) == 0 {
		return out
	}
	// 每个单位记两组候选：自述位置的优先，其次是最靠前的那个。
	best := map[string][3]int{} // unit -> {isSelfReport, index, value}
	for _, ix := range full {
		n, err := strconv.Atoi(content[ix[2]:ix[3]])
		if err != nil || n <= 0 {
			continue
		}
		unit := content[ix[4]:ix[5]]
		start := ix[0]
		preceding := content[maxInt(0, start-selfReportLookbackBytes):start]
		isSelf := 0
		if strings.Contains(preceding, "原始") || strings.Contains(preceding, "共") {
			isSelf = 1
		}
		cur, ok := best[unit]
		if !ok || (isSelf > cur[0]) {
			best[unit] = [3]int{isSelf, start, n}
		}
	}
	if v, ok := best["字符"]; ok {
		out.chars = v[2]
	}
	if v, ok := best["行"]; ok {
		out.lines = v[2]
	}
	return out
}
