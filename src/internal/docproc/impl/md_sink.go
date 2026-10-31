// 本文件是 Markdown 出口那台状态机的唯一出处：块序列 → Markdown 文本 + 锚点 + 代码围栏 + 上限。
//
// 为什么现在抽出来：格式族从一族变成两族（OOXML 的 docx/pptx/xlsx 与 Word 97-2003 的 .doc），
// 两族都要同一套形状——标题用 #、引用用 >、代码共用一个围栏、空段落照样领锚点、
// 达到 max_blocks 时点名从哪一块起没输出。留着两份实现就会分叉成
// 「同一个文档在两个入口里读出来块形状不一样」，而那正是本模块存在的理由反过来的样子。
//
// 刻意不放进来的：任何具体格式的遍历（谁领号、块从哪棵树来）与块样式判据
// （outlineLvl 优先于样式名，那在 styles 那一份里）。这两头留在各引擎自己手里。
package impl

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// mdSink 一份 Markdown 的产出状态。
//
// 字段就是那几件必须共享的事：builder 与块计数、段落计数器（锚点号的唯一来源）、
// 还开着的代码围栏、列表后的那个空行、上限触发与否。
type mdSink struct {
	b         strings.Builder
	opt       spi.ReadOptions
	blocks    int
	paraIdx   int // 已走过的段落数＝下一个块的锚点号；所有路径都经 takeAnchor 领号
	media     []string
	inCode    bool
	afterList bool
	stopped   bool
	// onWarn 非空时把 warning 交给引擎自己归集（docx 挂在文档上、.doc 挂在读取结果上），
	// 为空时落进本结构的 warnings。让 mdSink 直接持有 *docxDoc 就把格式族塞回共用状态机里了。
	onWarn   func(msg string)
	warnings []string
}

func (s *mdSink) warn(f string, args ...any) {
	msg := fmt.Sprintf(f, args...)
	if s.onWarn != nil {
		s.onWarn(msg)
		return
	}
	s.warnings = append(s.warnings, msg)
}

// docxAnchor 段落锚点串；run 级锚点在它后面接 .r:M。
func docxAnchor(idx int) string { return fmt.Sprintf("p:%d", idx) }

// takeAnchor 领下一个段落号。表格、单元格与兜底路径都走这里，保证只有一个计数器。
//
// 上限触发时号**照样领走**：退回它会让后续每个 p:N 全体错位一位，
// 而错位后的锚点看起来完全正常——只是指到别的段落上。
func (s *mdSink) takeAnchor() int {
	i := s.paraIdx
	s.paraIdx++
	return i
}

// overMax 上限是否已经挡住这一块。第一次挡住时点名从哪一块起没输出，之后静默。
func (s *mdSink) overMax(idx int) bool {
	if s.opt.MaxBlocks <= 0 || s.blocks < s.opt.MaxBlocks {
		return false
	}
	if !s.stopped {
		s.warn("已达 max_blocks=%d 上限，自 %s 起后续内容未输出", s.opt.MaxBlocks, docxAnchor(idx))
		s.stopped = true
	}
	return true
}

func (s *mdSink) anchor(idx int) {
	if s.opt.Anchors {
		fmt.Fprintf(&s.b, "<!--%s-->", docxAnchor(idx))
	}
}

// anchorText 给表格单元格用的锚点前缀（块级直接写进 builder，单元格只能拼进文本）。
func (s *mdSink) anchorText(idx int) string {
	if !s.opt.Anchors {
		return ""
	}
	return "<!--" + docxAnchor(idx) + "-->"
}

// openBlock 非列表项、非代码行的块开始前必须过这里：
// 关掉还开着的代码围栏，并补上列表后面那个必须存在的空行
// （列表项行与下一块之间不空行时，下一块会被 Markdown 认成上一个列表项的延续内容）。
func (s *mdSink) openBlock() {
	s.endCode()
	s.breakList()
}

func (s *mdSink) endCode() {
	if !s.inCode {
		return
	}
	s.b.WriteString("```\n\n")
	s.inCode = false
}

func (s *mdSink) breakList() {
	if !s.afterList {
		return
	}
	s.b.WriteString("\n")
	s.afterList = false
}

// codeLine 代码样式段落并入当前围栏。
//
// 一段一围栏会让一份十行代码在 Markdown 里变成十个围栏，读的人会以为那份代码本来
// 就被切得七零八落。围栏一直开到第一个非代码块为止。
func (s *mdSink) codeLine(idx int, inline string) {
	s.breakList()
	if !s.inCode {
		s.b.WriteString("```\n")
		s.inCode = true
	}
	s.anchor(idx)
	s.b.WriteString(inline + "\n")
}

// heading 一条 # 标题。级别由调用方判出（见 styles.HeadingLevel），这里只管形状。
func (s *mdSink) heading(idx, level int, inline string) {
	s.openBlock()
	s.anchor(idx)
	s.b.WriteString(strings.Repeat("#", clampLevel(level)) + " " + inline + "\n\n")
}

// quote 块引用：每行前缀 "> "，整块后空一行。
func (s *mdSink) quote(idx int, inline string) {
	s.openBlock()
	s.anchor(idx)
	for _, line := range strings.Split(inline, "\n") {
		s.b.WriteString("> " + line + "\n")
	}
	s.b.WriteString("\n")
}

// plain 普通段落。
//
// 空段落也要落锚点并占一行：省掉它会让其后所有 p:N 全体前移一位。
func (s *mdSink) plain(idx int, inline string) {
	s.openBlock()
	s.anchor(idx)
	if strings.TrimSpace(inline) == "" {
		s.b.WriteString("\n\n")
		return
	}
	s.b.WriteString(inline + "\n\n")
}

// table 一张已摊成行列的表 → pipe table，首行为表头。
//
// 行宽必须先补齐：Markdown 的表格分隔行决定列数，某行少一格时整张表在渲染器里散架，
// 而散架的位置看不出是哪一行的锅。
func (s *mdSink) table(rows [][]string) {
	width := 0
	for _, row := range rows {
		if len(row) > width {
			width = len(row)
		}
	}
	if len(rows) == 0 || width == 0 {
		return
	}
	for i := range rows {
		for len(rows[i]) < width {
			rows[i] = append(rows[i], "")
		}
	}
	s.openBlock()
	s.blocks++
	s.b.WriteString("| " + strings.Join(rows[0], " | ") + " |\n")
	s.b.WriteString("|" + strings.Repeat(" --- |", width) + "\n")
	for _, row := range rows[1:] {
		s.b.WriteString("| " + strings.Join(row, " | ") + " |\n")
	}
	s.b.WriteString("\n")
}
