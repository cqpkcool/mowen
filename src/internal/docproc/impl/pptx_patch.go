// pptx 的定点改写：只换目标 a:t 的文本字节，其余 part 逐字节原样重写。
package impl

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/docproc/spi"
)

// pptxAnchor 段落锚点串（张号与段号都 1 基，与 PowerPoint 界面的「第几张第几段」对齐）。
func pptxAnchor(slideNo, paraIdx int) string {
	return fmt.Sprintf("s:%d.p:%d", slideNo, paraIdx)
}

// Patch 在包内定点改写幻灯片文字。
//
// 与 docx 同一条理由：不做 decode→改→encode。Go 的 xml.Encoder 会重新声明命名空间、
// 改写前缀，而 slide XML 头部的 mc:Ignorable 与 a/ p/ r 前缀是**按名字**引用的，
// 前缀一改 PowerPoint 直接判定文件损坏。所以这里只做字节级 splice。
func (e *pptxEngine) Patch(fileAbs string, edits []spi.Edit) (*spi.PatchReport, error) {
	if len(edits) == 0 {
		return nil, fmt.Errorf("docproc: 没有任何改写项")
	}
	a, err := ooxml.Open(fileAbs)
	if err != nil {
		return nil, err
	}
	parts := pptxSlideParts(a)
	if len(parts) == 0 {
		return nil, fmt.Errorf("该 pptx 里排不出放映顺序（缺 %s 或其关系表，或 sldIdLst 为空）", pptxPartPresentation)
	}
	p := &pptxPatcher{
		a:      a,
		parts:  parts,
		states: map[string]*pptxSlideState{},
		seen:   map[string]bool{},
		byPart: map[string][]ooxml.Replacement{},
		rep:    &spi.PatchReport{},
	}
	for _, ed := range edits {
		if err := p.plan(ed); err != nil {
			return nil, err
		}
	}
	if len(p.rep.Applied) == 0 {
		return p.rep, nil // 一条都没落地就不碰原件：宁可原样不动，也不写一个「什么都没改」的新副本
	}
	for part, reps := range p.byPart {
		raw, ok := a.Data(part)
		if !ok {
			return nil, fmt.Errorf("改写落点 %s 不在包里", part)
		}
		a.Put(part, ooxml.Splice(raw, reps))
	}
	if err := a.Save(); err != nil {
		return nil, err
	}
	return p.rep, nil
}

type pptxPatcher struct {
	a      *ooxml.Archive
	parts  []string
	states map[string]*pptxSlideState
	seen   map[string]bool
	byPart map[string][]ooxml.Replacement
	rep    *spi.PatchReport
}

// pptxSlideState 一张幻灯片的段落/文本节点枚举，按 part 缓存。
//
// 缓存的是**打开时**的字节快照：偏移一律对着原始 raw 算，落地时才整体 splice。
// 中途若有人拿改过的字节重算偏移，后面的替换就整体错位。
type pptxSlideState struct {
	paras  []ooxml.Element
	runs   []ooxml.TextRun
	errMsg string
}

func (p *pptxPatcher) state(slideNo int) (*pptxSlideState, string, bool) {
	part := p.parts[slideNo-1]
	if st, ok := p.states[part]; ok {
		return st, part, true
	}
	raw, ok := p.a.Data(part)
	if !ok {
		return nil, part, false
	}
	st := &pptxSlideState{}
	paras, runs, err := ooxml.PptxAddressableParaSpans(raw)
	if err != nil {
		st.errMsg = err.Error()
	}
	st.paras, st.runs = paras, runs
	p.states[part] = st
	return st, part, true
}

// plan 把一条改写算成替换项。锚点畸形、张号/段号越界都记成跳过；
// 只有「锚点在但文字不符」(ErrAnchorStale) 才往上抛错——那意味着文档已被并发改过，
// 继续改剩下的就是把这些改动打到已经不成立的位置上。
func (p *pptxPatcher) plan(ed spi.Edit) error {
	slideNo, paraNo, runIdx, err := parsePptxAnchor(ed.Anchor)
	if err != nil {
		p.rep.AddSkipped(ed.Anchor, err.Error())
		return nil
	}
	if slideNo > len(p.parts) {
		p.rep.AddSkipped(ed.Anchor, fmt.Sprintf("这份演示只有 %d 张幻灯片，没有 s:%d", len(p.parts), slideNo))
		return nil
	}
	st, part, ok := p.state(slideNo)
	if !ok {
		p.rep.AddSkipped(ed.Anchor, fmt.Sprintf("第 %d 张幻灯片的 part %s 不在这份包里", slideNo, part))
		return nil
	}
	if st.errMsg != "" {
		p.rep.AddSkipped(ed.Anchor, st.errMsg)
		return nil
	}
	if paraNo > len(st.paras) {
		p.rep.AddSkipped(ed.Anchor, fmt.Sprintf("第 %d 张只有 %d 个可改写段落，没有 %s",
			slideNo, len(st.paras), pptxAnchor(slideNo, paraNo)))
		return nil
	}
	para := st.paras[paraNo-1]
	inSpan := ooxml.RunsInSpan(st.runs, para.Start, para.End)
	if len(inSpan) == 0 {
		p.rep.AddSkipped(ed.Anchor, "该段落里没有文字（空段落，或只有换行/图片），无法按文本改写")
		return nil
	}
	if runIdx >= 0 && runIdx >= len(inSpan) {
		// 越界绝不回落成 0：那会把改写悄悄打到该段第一个 run 上，用户看到的是「改错了字」而不是报错。
		p.rep.AddSkipped(ed.Anchor, fmt.Sprintf("%s 这一段只有 %d 个文本 run，没有第 %d 个",
			pptxAnchor(slideNo, paraNo), len(inSpan), runIdx))
		return nil
	}
	key := fmt.Sprintf("%s#%d#%d", part, paraNo, runIdx)
	if p.seen[key] {
		p.rep.AddSkipped(ed.Anchor, "同一位置出现重复锚点：只认第一条，避免后一条把前一条的结果覆盖掉")
		return nil
	}
	raw, _ := p.a.Data(part)

	var reps []ooxml.Replacement
	if runIdx >= 0 {
		r := inSpan[runIdx]
		if ed.OldText != "" && r.Text != ed.OldText {
			return fmt.Errorf("%w: %s.r:%d 当前是 %q，与改写项里的 %q 不一致",
				spi.ErrAnchorStale, pptxAnchor(slideNo, paraNo), runIdx, r.Text, ed.OldText)
		}
		repl, err := ooxml.ReplaceRunText(raw, r, ed.NewText)
		if err != nil {
			return err
		}
		reps = []ooxml.Replacement{repl}
	} else {
		// 段级改写会**合并该段的 run**：新文本全部落到第一个 run，其余 run 清空。
		// 后果是段内局部加粗/斜体丢失——这是段级的定义，不是 bug，
		// 所以要保格式时必须改用 s:N.p:M.r:K 的 run 级锚点。
		joined := joinRunTexts(inSpan)
		if ed.OldText != "" && joined != ed.OldText {
			return fmt.Errorf("%w: %s 当前整段是 %q，与改写项里的 %q 不一致",
				spi.ErrAnchorStale, pptxAnchor(slideNo, paraNo), joined, ed.OldText)
		}
		for i, r := range inSpan {
			text := ""
			if i == 0 {
				text = ed.NewText
			}
			repl, err := ooxml.ReplaceRunText(raw, r, text)
			if err != nil {
				return err
			}
			reps = append(reps, repl)
		}
	}
	p.seen[key] = true
	p.byPart[part] = append(p.byPart[part], reps...)
	p.rep.AddApplied(ed.Anchor)
	return nil
}

// parsePptxAnchor 解析 s:N.p:M 或 s:N.p:M.r:K。张号与段号 1 基，run 号 0 基（与 docx 同）。
//
// 解析失败必须报错而不是猜：把 "s:2" 当成 "s:2.p:1" 会把改写打到每张的第一段上，
// 而改写是落盘的，用户不会收到第二次机会。
func parsePptxAnchor(a string) (int, int, int, error) {
	a = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(a), "<!--"))
	a = strings.TrimSuffix(a, "-->")
	if !strings.HasPrefix(a, "s"+spi.SepBlock) {
		return 0, 0, -1, fmt.Errorf("锚点 %q 形状不对，期望 s:N.p:M 或 s:N.p:M.r:K", a)
	}
	head, rest, hasPara := strings.Cut(a[len("s"+spi.SepBlock):], spi.SepSlide)
	slideNo, err := pptxPositiveInt(a, head, "幻灯片号")
	if err != nil {
		return 0, 0, -1, err
	}
	if !hasPara {
		return 0, 0, -1, fmt.Errorf("锚点 %q 没指到段落：一张幻灯片里有多个段落，改写必须写成 s:%d.p:M（M 从 1 开始）", a, slideNo)
	}
	paraPart, runPart, hasRun := strings.Cut(rest, spi.SepRun)
	paraNo, err := pptxPositiveInt(a, paraPart, "段落号")
	if err != nil {
		return 0, 0, -1, err
	}
	if !hasRun {
		return slideNo, paraNo, -1, nil
	}
	runIdx, err := strconv.Atoi(strings.TrimSpace(runPart))
	if err != nil {
		return 0, 0, -1, fmt.Errorf("锚点 %q 的 run 号不是整数：%w", a, err)
	}
	if runIdx < 0 {
		return 0, 0, -1, fmt.Errorf("锚点 %q 的 run 号不能为负", a)
	}
	return slideNo, paraNo, runIdx, nil
}

func pptxPositiveInt(anchor, s, what string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return 0, fmt.Errorf("锚点 %q 的%s不是整数：%w", anchor, what, err)
	}
	if n < 1 {
		return 0, fmt.Errorf("锚点 %q 的%s从 1 开始（与幻灯片界面编号一致），写成了 %d", anchor, what, n)
	}
	return n, nil
}
