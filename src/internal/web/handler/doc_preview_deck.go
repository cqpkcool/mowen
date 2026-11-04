// doc_preview_deck.go 是 files/doc-format 的第三条写侧通道：pptx 的段落样式（deck）。
//
// 与 doc_preview.go 分片的理由是体量（那一片钉着体量围栏的上限），不是职责：分发、快照
// 与另两条通道（改字 patch、单元样式 cell）仍然住在那一片，这里只有 deck 自己的闸、
// 字段表与摊平。真正不能搬走的是 cellStyleFields 那张表——它与同文件的 layoutReaders
// 共用一条正则判据（见那里的注释），搬走只会把撞车留给下一个人。
package handler

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/slideproc"
	"github.com/mowen/mowen-go/src/internal/web/services"
)

// docFormatDeckStyles pptx 的「改段落样式」那一路：把办公窗「开始」那一页递来的 deck 数组
// 交给 slideproc 的样式写侧。
//
// 为什么它是第三条通道而不是 cell 的 pptx 版：两形的样式住的地方完全不同。
// Excel 那一族的样式号记在 `<c>` 上、衣服本体在 xl/styles.xml，所以走 excelize 的读—改—存
// （整包重存）；pptx 的样式就写在段落自己的 `<a:pPr>`／`<a:rPr>` 里，
// 于是这一条只重写命中那几段的字节、其余 part 一字不动（见 ApplyParagraphStyles）。
// 落盘方式不同，所以两条各配一条快照、各撤各的那一步。
//
// 与 cell 那一路同形的三条纪律：每一枚字段判「在场」而不是「非空」（nil＝没点名，
// ""／false＝明确取消，见 ParaStyle 的注释）；任一条不成形就整批不落、原件一个字节没动；
// 响应体与 patch／cell 两路逐键相同（path/canUndo/canRedo/applied/skipped/warnings/notes/mtime），
// 前端那份回执只按键名渲染。skipped 这一路恒空：样式那条没有「跳过」这一档。
func (h *FileHandler) docFormatDeckStyles(c *services.Ctx, abs, rel string, deckArgs jsonx.Array) error {
	// 闸问引擎自己那一条（不是这里抄的扩展名清单）：旧版 .ppt 的样式住在二进制记录里，
	// 这一层没有写回那一族的机器，页面上就不该长那一排钮。
	if err := slideproc.CanStyle(abs); err != nil {
		panic(common.ErrBadRequest(err.Error() + ": " + rel))
	}

	edits := make([]slideproc.ParaStyleEdit, 0, len(deckArgs))
	var bad []string
	for i, v := range deckArgs {
		o := jsonx.ToObject(v)
		anchor := strings.TrimSpace(o.Str("anchor"))
		if anchor == "" {
			bad = append(bad, fmt.Sprintf("第 %d 条 deck 没有 anchor", i+1))
			continue
		}
		st := o.Obj("style")
		if st.IsEmpty() {
			bad = append(bad, fmt.Sprintf("deck %s 的 style 里一个字段都没给（至少要点名一项：bold／align／line_pct…）", anchor))
			continue
		}
		edits = append(edits, slideproc.ParaStyleEdit{Anchor: anchor, Style: deckStyleFrom(st)})
	}
	if len(bad) > 0 {
		panic(common.ErrBadRequest(strings.Join(bad, "；")))
	}
	if len(edits) == 0 {
		panic(common.ErrBadRequest("deck 里一条样式改动都没有：至少要给一枚 {anchor, style:{…}}"))
	}

	// 快照仍是整个文件的字节：这一路只重写命中那几段，落盘的却是一份重打包，
	// 撤回去就是把改前那一份放回去——与 docx／patch／cell 几条同一套退路。
	canUndo := fmtSnapshot(abs, docUndoPath(abs)) == nil
	_ = os.Remove(docRedoPath(abs))

	rep, serr := slideproc.ApplyParagraphStyles(abs, edits)
	if serr != nil {
		// 锚点解不出／色号不成形／取值不在册：引擎在落地之前就停了、原件一个字节没动，
		// 回 500 会让人以为预览页坏了。真正算内部的只有「这份 pptx 读不出来」与「存不回去」。
		if errors.Is(serr, slideproc.ErrStyleRejected) {
			panic(common.ErrBadRequest(serr.Error() + "（文件未改动）: " + rel))
		}
		panic(common.ErrInternal("样式改动失败: "+serr.Error(), serr))
	}

	data := jsonx.NewObject()
	data.Put("path", rel)
	data.Put("canUndo", canUndo)
	data.Put("canRedo", false)
	data.Put("applied", appendStrings(nil, rep.Applied))
	var skipped, notes []any
	warnings := appendStrings(nil, rep.Warnings)
	data.Put("skipped", skipped)
	data.Put("warnings", warnings)
	data.Put("notes", notes)
	if st, serr2 := os.Stat(abs); serr2 == nil {
		data.Put("mtime", st.ModTime().UnixMilli())
	}
	c.Ok(data)
	return nil
}

// deckStyleField pptx 那一条通道的样式字段：请求里那枚键名 + 把它并进 ParaStyle 的那一步。
//
// 与 cellStyleField 分开写而不是共用量板：两套指针结构的字段名与币种都不同
// （cell 那一路有 fill／h_align，deck 那一路有 align／line_pct／bullet），
// 合成一套就要在共享类型里给两形各留一批永远用不上的槽。
type deckStyleField struct {
	name string
	// set 收到的 key 就是 name（闭包里再写一遍键名就会有两个出处，改名时只改一处会静默失配）。
	set func(s *slideproc.ParaStyle, key string, o jsonx.Object)
}

// deckStyleFields 这条通道认得的字段清单——**键名只在这一处出现**，理由与 cellStyleFields 同一条：
// 办公窗 pptx「开始」那一页每一枚控件发的那枚名字由围栏（static_office_view_tab_fence_test.go）
// 现问 DeckStyleFieldNames 比对，抄一份期望值清单的那天就是它比代码更可信的那天。
//
// 同样必须写成 `{name: ..., set: ...}`（**具名字段**）：`reGoLayoutReader`
// （static_doc_preview_fence_test.go）读的是同文件里 `^\t\{"[a-z]+", ` 那族条目，
// 位置化的写法会被它误认成后端 layoutReaders 那一条路由表。
var deckStyleFields = []deckStyleField{
	{name: "bold", set: func(s *slideproc.ParaStyle, key string, o jsonx.Object) { v := o.Bool(key); s.Bold = &v }},
	{name: "italic", set: func(s *slideproc.ParaStyle, key string, o jsonx.Object) { v := o.Bool(key); s.Italic = &v }},
	{name: "underline", set: func(s *slideproc.ParaStyle, key string, o jsonx.Object) { v := o.Str(key); s.Underline = &v }},
	{name: "strike", set: func(s *slideproc.ParaStyle, key string, o jsonx.Object) { v := o.Bool(key); s.Strike = &v }},
	{name: "size_pt", set: func(s *slideproc.ParaStyle, key string, o jsonx.Object) { v := o.Float(key); s.Size = &v }},
	{name: "family", set: func(s *slideproc.ParaStyle, key string, o jsonx.Object) { v := o.Str(key); s.Family = &v }},
	{name: "color", set: func(s *slideproc.ParaStyle, key string, o jsonx.Object) { v := o.Str(key); s.Color = &v }},
	{name: "align", set: func(s *slideproc.ParaStyle, key string, o jsonx.Object) { v := o.Str(key); s.Align = &v }},
	{name: "line_pct", set: func(s *slideproc.ParaStyle, key string, o jsonx.Object) { v := o.Float(key); s.LinePct = &v }},
	{name: "space_before", set: func(s *slideproc.ParaStyle, key string, o jsonx.Object) { v := o.Float(key); s.SpaceBefore = &v }},
	{name: "space_after", set: func(s *slideproc.ParaStyle, key string, o jsonx.Object) { v := o.Float(key); s.SpaceAfter = &v }},
	{name: "bullet", set: func(s *slideproc.ParaStyle, key string, o jsonx.Object) { v := o.Bool(key); s.Bullet = &v }},
	{name: "indent", set: func(s *slideproc.ParaStyle, key string, o jsonx.Object) { v := o.Float(key); s.Indent = &v }},
}

// DeckStyleFieldNames 这条通道认得的 pptx 样式字段名（前端围栏比对用的那份清单）。
// 与 CellStyleFieldNames 各报各的：两套字段表重合的只有五枚，合成一份清单会让围栏
// 把「pptx 没有底色」这类真话判成失配。
func DeckStyleFieldNames() []string {
	out := make([]string, 0, len(deckStyleFields))
	for _, f := range deckStyleFields {
		out = append(out, f.name)
	}
	return out
}

// deckStyleFrom 把请求里那一份 style 摊成指针结构：**键在场才给指针**，不在场留 nil。
// 与 cellStyleFrom 同一条闸口纪律——每一枚单独判 Has，缺席与 null 都是「不动」，
// 而 ""／false 是「明确取消」；折成一把循环把所有键都抄上，就把两种意图读成了同一种。
func deckStyleFrom(o jsonx.Object) slideproc.ParaStyle {
	var s slideproc.ParaStyle
	for _, f := range deckStyleFields {
		if o.Has(f.name) {
			f.set(&s, f.name, o)
		}
	}
	return s
}
