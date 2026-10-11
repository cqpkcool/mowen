package impl

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// Patch 在包内定点改写正文文本，除目标 run 外一个字节都不动（保版式的实现级定义）。
//
// 不做 decode→改→encode：Go 的 xml.Encoder 会重新声明命名空间并改写前缀，
// 而 document.xml 头部的 mc:Ignorable="w14 wp14…" 是**按前缀名**引用的，
// 前缀一改 Word 直接判定文档损坏。所以这里只做字节级 splice。
func (e *docxEngine) Patch(fileAbs string, edits []spi.Edit) (*spi.PatchReport, error) {
	if len(edits) == 0 {
		return nil, fmt.Errorf("docproc: 没有任何改写项")
	}
	d, a, err := loadDocx(fileAbs)
	if err != nil {
		return nil, err
	}
	raw, ok := a.Data(docPart)
	if !ok {
		return nil, fmt.Errorf("该 docx 里没有 %s", docPart)
	}
	_, runs, err := docxParagraphs(raw)
	if err != nil {
		return nil, err
	}
	rep := &spi.PatchReport{}
	var reps []ooxml.Replacement
	for _, ed := range edits {
		added, err := planEdit(raw, d, runs, ed, rep)
		if err != nil {
			return nil, err
		}
		reps = append(reps, added...)
	}
	if len(rep.Applied) == 0 {
		return rep, nil // 一条都没落地就不碰文件：宁可原样不动，也不写一个「什么都没改」的新副本
	}
	a.Put(docPart, ooxml.Splice(raw, reps))
	if err := a.Save(); err != nil {
		return nil, err
	}
	return rep, nil
}

// planEdit 把一条改写算成若干字节替换项。
//
// 段级改写会**合并该段的 run**：新文本全部落到第一个 run，其余 run 清空。
// 后果是段内局部加粗/斜体丢失——这是段级的定义，不是 bug，
// 所以要保格式时工具层必须改用 p:N.r:M 的 run 级锚点。
func planEdit(raw []byte, d *docxDoc, allRuns []ooxml.TextRun, ed spi.Edit,
	rep *spi.PatchReport) ([]ooxml.Replacement, error) {
	paraIdx, runIdx, err := parseDocxAnchor(ed.Anchor)
	if err != nil {
		rep.AddSkipped(ed.Anchor, err.Error())
		return nil, nil
	}
	if paraIdx < 0 || paraIdx >= len(d.paras) {
		rep.AddSkipped(ed.Anchor, fmt.Sprintf("文档只有 %d 个段落，没有 %s", len(d.paras), ed.Anchor))
		return nil, nil
	}
	p := d.paras[paraIdx]
	inSpan := ooxml.RunsInSpan(allRuns, p.Start, p.End)
	if len(inSpan) == 0 {
		rep.AddSkipped(ed.Anchor, "该段落里没有文本节点（空段落，或只有图片/域代码），无法按文本改写")
		return nil, nil
	}
	if runIdx >= 0 {
		if runIdx >= len(inSpan) {
			// 越界绝不回落成 0：那会把改写悄悄打到该段第一个 run 上，用户看到的是「改错了字」而不是报错。
			rep.AddSkipped(ed.Anchor, fmt.Sprintf("%s 这一段只有 %d 个文本 run，没有第 %d 个", ed.Anchor, len(inSpan), runIdx))
			return nil, nil
		}
		return planRunEdit(raw, inSpan[runIdx], ed, rep)
	}
	return planParagraphEdit(raw, inSpan, ed, rep)
}

func planRunEdit(raw []byte, r ooxml.TextRun, ed spi.Edit, rep *spi.PatchReport) ([]ooxml.Replacement, error) {
	if r.Text != ed.OldText && ed.OldText != "" {
		return nil, fmt.Errorf("%w: %s 当前是 %q，与改写项里的 %q 不一致",
			spi.ErrAnchorStale, ed.Anchor, r.Text, ed.OldText)
	}
	rep.AddApplied(ed.Anchor)
	repl, err := ooxml.ReplaceRunText(raw, r, ed.NewText)
	if err != nil {
		return nil, err
	}
	return []ooxml.Replacement{repl}, nil
}

func planParagraphEdit(raw []byte, inSpan []ooxml.TextRun, ed spi.Edit, rep *spi.PatchReport) ([]ooxml.Replacement, error) {
	joined := joinRunTexts(inSpan)
	if ed.OldText != "" && joined != ed.OldText {
		return nil, fmt.Errorf("%w: %s 当前整段是 %q，与改写项里的 %q 不一致",
			spi.ErrAnchorStale, ed.Anchor, joined, ed.OldText)
	}
	out := make([]ooxml.Replacement, 0, len(inSpan))
	for i, r := range inSpan {
		text := ""
		if i == 0 {
			text = ed.NewText
		}
		repl, err := ooxml.ReplaceRunText(raw, r, text)
		if err != nil {
			return nil, err
		}
		out = append(out, repl)
	}
	rep.AddApplied(ed.Anchor)
	return out, nil
}

// parseDocxAnchor 解析锚点，返回 (段落号, run 号或 -1, 错误)。
//
// 解析失败必须报错而不是当 0 号处理：把 "p:3" 与 "p3" 混为一谈会改错段落，
// 而改写是落盘的，用户不会收到第二次机会。
func parseDocxAnchor(a string) (int, int, error) {
	a = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(a), "<!--"))
	a = strings.TrimSuffix(a, "-->")
	if !strings.HasPrefix(a, "p"+spi.SepBlock) {
		return 0, -1, fmt.Errorf("锚点 %q 形状不对，期望 p:N 或 p:N.r:M", a)
	}
	head, runPart, hasRun := strings.Cut(a[len("p"+spi.SepBlock):], spi.SepRun)
	pi, err := strconv.Atoi(strings.TrimSpace(head))
	if err != nil {
		return 0, -1, fmt.Errorf("锚点 %q 的段落号不是整数：%w", a, err)
	}
	if pi < 0 {
		return 0, -1, fmt.Errorf("锚点 %q 的段落号不能为负", a)
	}
	if !hasRun {
		return pi, -1, nil
	}
	ri, err := strconv.Atoi(strings.TrimSpace(runPart))
	if err != nil {
		return 0, -1, fmt.Errorf("锚点 %q 的 run 号不是整数：%w", a, err)
	}
	if ri < 0 {
		return 0, -1, fmt.Errorf("锚点 %q 的 run 号不能为负", a)
	}
	return pi, ri, nil
}

func joinRunTexts(runs []ooxml.TextRun) string {
	var b strings.Builder
	for _, r := range runs {
		b.WriteString(r.Text)
	}
	return b.String()
}
