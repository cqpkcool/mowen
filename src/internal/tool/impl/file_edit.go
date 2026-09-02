package impl

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"
)

// utf8BOM UTF-8 字节序标记，写回时需保留以避免破坏带 BOM 的文件。
var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// editMatch 是 content（已统一为 LF 的原文）中的一段字节区间 [start,end)。
// 替换时直接用 new_string 顶替该区间，因此对模糊/归一化策略也保持正确。
type editMatch struct {
	start, end int
}

// fuzzyFind 综合开源方案（codex/grok-build/hermes/opencode）的匹配链：
// 依次尝试越来越宽松的策略，命中即返回首个策略名与所有匹配区间。
// 策略均为「结构保持型」——只放宽空白/缩进/引号等表面差异，不改变代码语义。
func fuzzyFind(content, oldStr string, replaceAll bool) (string, []editMatch) {
	type strat struct {
		name string
		fn   func(string, string) []editMatch
	}
	strats := []strat{
		{"exact", findExact},
		{"line_trimmed", findLineTrimmed},
		{"whitespace", findWhitespace},
		{"unicode", findUnicode},
		{"trimmed_boundary", findTrimmedBoundary},
		{"escape", findEscape},
	}
	for _, s := range strats {
		if ms := s.fn(content, oldStr); len(ms) > 0 {
			// 命中。similarity 类策略禁 replace_all 由调用方负责；本实现策略均为结构保持，允许。
			return s.name, ms
		}
	}
	return "none", nil
}

// findExact 精确子串（字节级），非重叠。
func findExact(content, pat string) []editMatch {
	if pat == "" {
		return nil
	}
	var ms []editMatch
	start := 0
	for {
		i := strings.Index(content[start:], pat)
		if i < 0 {
			break
		}
		abs := start + i
		ms = append(ms, editMatch{abs, abs + len(pat)})
		start = abs + len(pat)
	}
	return ms
}

// findLineTrimmed 逐行 trim 后比较（忽略缩进与行尾空白），适合多行块且缩进漂移。
func findLineTrimmed(content, pat string) []editMatch {
	cl := strings.Split(content, "\n")
	pl := strings.Split(pat, "\n")
	if len(pl) == 0 {
		return nil
	}
	pt := make([]string, len(pl))
	for i, l := range pl {
		pt[i] = strings.TrimSpace(l)
	}
	offsets := lineOffsets(content, len(cl))
	var ms []editMatch
	for i := 0; i+len(pl) <= len(cl); i++ {
		ok := true
		for j := 0; j < len(pl); j++ {
			if strings.TrimSpace(cl[i+j]) != pt[j] {
				ok = false
				break
			}
		}
		if ok {
			ms = append(ms, editMatch{offsets[i], offsets[i+len(pl)]})
		}
	}
	return ms
}

// lineOffsets 返回第 k 行起始字节偏移；offsets[len] = 内容长度（含末尾无换行情况）。
func lineOffsets(content string, n int) []int {
	off := make([]int, n+1)
	idx := 0
	for k := 0; k < n; k++ {
		off[k] = idx
		nl := strings.IndexByte(content[idx:], '\n')
		if nl < 0 {
			idx = len(content)
			break
		}
		idx += nl + 1
	}
	off[n] = len(content)
	return off
}

// findWhitespace 将所有空白（空格/制表符/换行/全角空格等）连续段折叠为单个空格后匹配。
// 同时容忍缩进、空行、尾部空白等差异。
func findWhitespace(content, pat string) []editMatch {
	nc, cstarts := collapseWS(content)
	np, _ := collapseWS(pat)
	return mapNormMatches(nc, np, cstarts, "", false, nil)
}

// collapseWS 把连续空白折叠成单个空格，返回归一化串与每个归一化字符在原串中的起始偏移。
// starts 长度为 len(norm)+1，starts[len(norm)] = 原串长度，便于区间映射。
func collapseWS(s string) (string, []int) {
	var b strings.Builder
	starts := []int{}
	inWS := false
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		isWS := r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' || r == '\v'
		if isWS {
			if !inWS {
				starts = append(starts, i)
				b.WriteByte(' ')
				inWS = true
			}
		} else {
			starts = append(starts, i)
			b.WriteRune(r)
			inWS = false
		}
		i += size
	}
	starts = append(starts, len(s))
	return b.String(), starts
}

// findUnicode 把花体引号/破折号/特殊空格等「混淆字符」归一化为 ASCII 后匹配，
// 并对每个命中做 roundtrip 校验（grok-build 做法），避免把 -- 内部误当成 em-dash。
func findUnicode(content, pat string) []editMatch {
	nc, cstarts := normalizeWithMap(content, confusableKeep)
	np, _ := normalizeWithMap(pat, confusableKeep)
	return mapNormMatches(nc, np, cstarts, content, true, confusableKeep)
}

// confusableKeep 把常见「混淆字符」折叠为 ASCII 等价物，其它字符原样保留。
// 仅做 1:1 字符映射，便于 rune/byte 区间回映射。
func confusableKeep(r rune) (string, bool) {
	switch {
	case r == '\u2018' || r == '\u2019' || r == '\u201A' || r == '\u201B': // ‘ ’ ‚ ′
		return "'", true
	case r == '\u201C' || r == '\u201D' || r == '\u201E' || r == '\u201F': // “ ” „ ‟
		return "\"", true
	case r >= '\u2010' && r <= '\u2015' || r == '\u2212': // – — ― … 连字符/减号
		return "-", true
	case r == '\u2026': // …
		return "...", true
	case r == '\u00A0' || (r >= '\u2002' && r <= '\u200A') || r == '\u202F' || r == '\u205F' || r == '\u3000':
		return " ", true
	}
	return string(r), true
}

// normalizeWithMap 逐 rune 应用 f，保留被 f 接受的字符；返回归一化串与每个字符的起始偏移。
// starts 长度为 len(norm)+1，starts[len(norm)] = 原串长度。
func normalizeWithMap(s string, f func(rune) (string, bool)) (string, []int) {
	var b strings.Builder
	starts := []int{}
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		rep, keep := f(r)
		if keep {
			starts = append(starts, i)
			b.WriteString(rep)
		}
		i += size
	}
	starts = append(starts, len(s))
	return b.String(), starts
}

// mapNormMatches 在归一化串 nc 中查找归一化模式 np，并把命中区间映射回原 content 字节区间。
// validate=true 时，对每个命中回归一化原串切片并比对 np（roundtrip），不符则跳过。
func mapNormMatches(nc, np string, cstarts []int, content string, validate bool, normFn func(rune) (string, bool)) []editMatch {
	if np == "" {
		return nil
	}
	var ms []editMatch
	start := 0
	for {
		i := strings.Index(nc[start:], np)
		if i < 0 {
			break
		}
		abs := start + i
		cStart := cstarts[abs]
		cEnd := cstarts[abs+len(np)]
		if validate && content != "" {
			slice := content[cStart:cEnd]
			nn, _ := normalizeWithMap(slice, normFn)
			if nn != np {
				start = abs + len(np)
				continue
			}
		}
		ms = append(ms, editMatch{cStart, cEnd})
		start = abs + len(np)
	}
	return ms
}

// findTrimmedBoundary 仅 trim 整块首尾空白后匹配；命中需前后为边界（空白/换行/首尾）。
func findTrimmedBoundary(content, pat string) []editMatch {
	trimmed := strings.TrimSpace(pat)
	if trimmed == "" || trimmed == pat {
		return nil
	}
	var ms []editMatch
	start := 0
	for {
		i := strings.Index(content[start:], trimmed)
		if i < 0 {
			break
		}
		abs := start + i
		if isBoundary(byteAt(content, abs-1)) && isBoundary(byteAt(content, abs+len(trimmed))) {
			ms = append(ms, editMatch{abs, abs + len(trimmed)})
		}
		start = abs + len(trimmed)
	}
	return ms
}

// findEscape 把字面转义 \n \t \r 还原为真实字符后再精确匹配（应对模型把换行写成 \n 的情况）。
func findEscape(content, pat string) []editMatch {
	return findExact(unescapeWS(content), unescapeWS(pat))
}

func unescapeWS(s string) string {
	return strings.NewReplacer(`\n`, "\n", `\t`, "\t", `\r`, "\r").Replace(s)
}

func byteAt(s string, i int) byte {
	if i < 0 || i >= len(s) {
		return 0
	}
	return s[i]
}

func isBoundary(b byte) bool {
	return b == 0 || b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

// applyReplacementsAll 从右往左替换所有命中，避免前面替换改变后面偏移。
// matches 须按 start 升序。
func applyReplacementsAll(content string, matches []editMatch, newStr string) string {
	out := content
	for i := len(matches) - 1; i >= 0; i-- {
		m := matches[i]
		out = out[:m.start] + newStr + out[m.end:]
	}
	return out
}

// isDisproportionate 过大匹配守卫（opencode isDisproportionateMatch）：
// 模糊匹配可能吞掉远大于 old_string 的代码块，命中则拒绝替换。
func isDisproportionate(content string, m editMatch, oldStr string) bool {
	oldLines := strings.Count(oldStr, "\n") + 1
	searchLines := strings.Count(content[m.start:m.end], "\n") + 1
	if searchLines >= maxInt(oldLines+3, oldLines*2) {
		return true
	}
	if oldLines == 1 {
		return false
	}
	return (m.end - m.start) > maxInt(len(oldStr)+500, len(oldStr)*4)
}

// formatMatchLocations 给出每处命中的行号与片段，帮助模型消歧。
func formatMatchLocations(content string, matches []editMatch) string {
	var sb strings.Builder
	for i, m := range matches {
		if i >= 10 {
			sb.WriteString("  …（其余省略）\n")
			break
		}
		lineNo := strings.Count(content[:m.start], "\n") + 1
		snippet := content[m.start:m.end]
		if len(snippet) > 80 {
			snippet = snippet[:80] + "…"
		}
		snippet = strings.ReplaceAll(strings.ReplaceAll(snippet, "\n", "⏎"), "\t", "→")
		sb.WriteString(fmt.Sprintf("  L%d: %s\n", lineNo, snippet))
	}
	return sb.String()
}

// buildNoMatchHint 未匹配时的友好提示：展示首行空白可视化，并提示常见失败原因。
func buildNoMatchHint(content, oldStr, rel string) string {
	firstLine := oldStr
	if idx := strings.IndexByte(oldStr, '\n'); idx >= 0 {
		firstLine = oldStr[:idx]
	}
	vis := visualizeWhitespace(firstLine)
	return fmt.Sprintf("未在 %s 中找到 old_string。请先用 read_file 确认原文（含缩进与换行）。\n"+
		"old_string 首行可视化（·=空格 →=tab）：%s\n"+
		"常见原因：缩进/换行/引号（花体 ' \" 与直引号）不一致、多处空白、或内容已被其它编辑改动。", rel, vis)
}

func visualizeWhitespace(s string) string {
	return strings.Map(func(r rune) rune {
		switch r {
		case ' ':
			return '·'
		case '\t':
			return '→'
		}
		return r
	}, s)
}

// ensureNoStaleOverwrite 轻量级防丢失更新：写前比对磁盘当前内容与读取时一致；
// 若已被外部改动（mtime 不同），拒绝写入以免覆盖他人修改。
// 返回错误文案（空串表示可继续）。
func staleGuard(p string, readContent []byte) string {
	cur, err := os.ReadFile(p)
	if err != nil {
		return "" // 读取失败不阻断（保全原行为）
	}
	if !bytes.Equal(cur, readContent) {
		return "写入中止：文件在读取后被外部修改，为避免覆盖他人改动，请重新 read_file 后再编辑。"
	}
	return ""
}
