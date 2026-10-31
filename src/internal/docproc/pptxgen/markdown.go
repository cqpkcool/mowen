// markdown.go：Markdown → 幻灯片结构，pptxgen 的文本侧前门。
//
// 为什么和 OOXML 同住一包：这一层从 tool/impl/ppt_write.go 搬过来，是因为现在有两个读者——
// LLM 侧的 ppt_write 工具（模型写的 Markdown）与画布侧的「文档转换」节点（由简历数据现搭的 Markdown）。
// 两处各写一遍切分规则，就会有一处认 `---`、另一处只认 `#`，同一份 md 出两片不同数量的幻灯片。
package pptxgen

import (
	"regexp"
	"strings"
)

// reOrdered 有序列表项（`1.` / `2)` + 空白 + 正文）。演示文稿里没有编号版式，有序项按项目符号渲染。
//
// 序号前缀与正文分成两组抓：正文那一组从第一个非空字符起，剥前缀时取它的**起点切片**，
// 不用「第一个空格/点/括号」的位置——那条老规则在 `1.` 里先命中的是点本身，
// 于是前缀没剥干净，留下 `". 做 X"` 这种观感（`2)` 同理留个括号）。
var reOrdered = regexp.MustCompile(`^(\d+[\.\)]\s+)(\S.*)$`)

// isLevelOneHeading 一级标题的判据：正好一枚 `#` 起头。
//
// 为什么 `##` 不算：工具文案与 ppt_write 的描述都写着「每个一级标题起一张新片、
// `##`/`###` 是片内小节」。把 `##` 也拿去切张，一份只有 `##` 的稿子会裂成一堆只剩标题的空片，
// 而片内小节的加粗版式根本没有机会生效——两张尺子（描述与解析）必须同一把。
func isLevelOneHeading(t string) bool {
	return strings.HasPrefix(t, "#") && !strings.HasPrefix(t, "##")
}

// ParseMarkdown 把 Markdown 切成若干张幻灯片。
//
// 两条切分规则，命中哪条用内容决定：出现 `---` 整行就按它切（最常见、最明确）；
// 否则按 `#` 一级标题切（`##` 及更深不切张，留给 parseSlide 当片内小节）。
// 两条都先按行扫一遍再决定，避免「既有 `---` 又有 `#`」时规则打架。
// 全空白块直接跳过；整篇没有内容时返回空切片（调用方据此报错，不许产出一份 0 张的 pptx）。
func ParseMarkdown(md string) []Slide {
	lines := strings.Split(md, "\n")
	hasRule := false
	for _, l := range lines {
		if strings.TrimSpace(l) == "---" {
			hasRule = true
			break
		}
	}
	var chunks []string
	var buf []string
	flush := func() {
		if len(buf) > 0 {
			chunks = append(chunks, strings.Join(buf, "\n"))
			buf = nil
		}
	}
	if hasRule {
		for _, l := range lines {
			if strings.TrimSpace(l) == "---" {
				flush()
				continue
			}
			buf = append(buf, l)
		}
		flush()
	} else {
		for _, l := range lines {
			t := strings.TrimSpace(l)
			if isLevelOneHeading(t) {
				flush()
				buf = append(buf, l)
				continue
			}
			buf = append(buf, l)
		}
		flush()
	}

	out := make([]Slide, 0, len(chunks))
	for _, c := range chunks {
		if strings.TrimSpace(c) == "" {
			continue
		}
		out = append(out, parseSlide(c))
	}
	return out
}

// parseSlide 把一张片的原始文本解析成「标题 + 块状内容」。
//
// 标题判定：片内第一个 `#` 前缀行（不限层级）当片头标题，其后的 `#` 行是片内小节；
// 整片没有任何 `#` 行时，退而拿第一个非空块当标题
// （一张只有项目符号的片，第一项被提为标题比留空标题更不容易被当成损坏）。
func parseSlide(s string) Slide {
	var slide Slide
	titleSet := false
	for _, l := range strings.Split(s, "\n") {
		t := strings.TrimSpace(l)
		if t == "" {
			continue
		}
		if strings.HasPrefix(t, "#") {
			level := 0
			for level < len(t) && t[level] == '#' {
				level++
			}
			text := strings.TrimSpace(t[level:])
			if text == "" {
				continue
			}
			if !titleSet {
				slide.Title = text
				titleSet = true
			} else {
				slide.Blocks = append(slide.Blocks, Block{Kind: KindHeading, Text: text})
			}
			continue
		}
		if strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ") || strings.HasPrefix(t, "• ") {
			slide.Blocks = append(slide.Blocks, Block{Kind: KindBullet, Text: strings.TrimSpace(t[2:])})
			continue
		}
		if g := reOrdered.FindStringSubmatch(t); g != nil {
			// 有序项按项目符号渲染：只把序号前缀那一段跳掉，正文整段留下（含第一个字符）。
			slide.Blocks = append(slide.Blocks, Block{Kind: KindBullet, Text: strings.TrimSpace(g[2])})
			continue
		}
		slide.Blocks = append(slide.Blocks, Block{Kind: KindText, Text: t})
	}
	if !titleSet && len(slide.Blocks) > 0 {
		first := slide.Blocks[0]
		slide.Title = first.Text
		slide.Blocks = slide.Blocks[1:]
	}
	return slide
}
