package impl

// 编辑：文字替换 + 段落插入 + 段落删除，一趟落盘。
//
// 为什么三族合在一趟而不是分三次读写：所有锚点都指在**操作之前**的段落编号上。
// 分三趟的话，第一趟插了一段之后，第二趟的 p:5 指的是原来编号的 p:4，
// 于是改写打到隔壁段落——文件合法、报错没有，用户只看见「改错了另一段」。
// 合在一趟就只需要把每个操作编译成字节替换项，最后从后往前一次 Splice
// （倒序应用是 ooxml.Splice 的不变量：偏移大的先落地，低位偏移永远不受高位替换影响）。
//
// 文字替换那一族与 docproc 的 Patch 同形（同一套 run 越界判据、同一套 stale 校验），
// 但不复用它的实现：Patch 自己装载、自己落盘，接进来就变成两趟读写，
// 正好破坏上面那条一趟前提。两族的锚点口径仍然同源——都走 docproc/ooxml.WordBlocks。

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
	"github.com/mowen/mowen-go/src/internal/wordproc/wml"
)

// Edit 执行一次结构编辑。返回的 Report 逐条给判决：没落地的操作必须带原因。
func (e *docxEngine) Edit(fileAbs string, req *spi.EditRequest) (*spi.Report, error) {
	if req == nil {
		return nil, fmt.Errorf("wordproc: Edit 没有请求体")
	}
	if len(req.Texts) == 0 && len(req.Inserts) == 0 && len(req.Deletes) == 0 {
		return nil, spi.ErrNothingToApply
	}
	d, err := loadDocument(fileAbs)
	if err != nil {
		return nil, err
	}
	rep := &spi.Report{}
	var reps []ooxml.Replacement
	for _, t := range req.Texts {
		added, err := planTextEdit(d, t, rep)
		if err != nil {
			return nil, err
		}
		reps = append(reps, added...)
	}
	for _, ins := range req.Inserts {
		added, err := planParaInsert(d, ins, rep)
		if err != nil {
			return nil, err
		}
		reps = append(reps, added...)
	}
	for _, del := range req.Deletes {
		added, err := planParaDelete(d, del, rep)
		if err != nil {
			return nil, err
		}
		reps = append(reps, added...)
	}
	if len(rep.Applied) == 0 {
		return rep, nil // 一条都没落地就不碰文件：宁可原样不动，也不写一个「什么都没改」的新副本
	}
	d.raw = ooxml.Splice(d.raw, reps)
	if err := d.save(); err != nil {
		return nil, err
	}
	return rep, nil
}

// planTextEdit 把一条文字替换算成字节替换项。
//
// 段级替换会把该段的文字全部并进**第一个 run**、其余 run 清空：
// 这是段级锚点的定义（用户点的是整段），段内局部加粗因此丢失。
// 要保格式就得用 p:N.r:M 的 run 级锚点——这条与 docproc 的段级改写同口径。
func planTextEdit(d *document, ed spi.TextEdit, rep *spi.Report) ([]ooxml.Replacement, error) {
	t, err := spi.ParseAnchor(ed.Anchor)
	if err != nil {
		rep.Skip(ed.Anchor, err.Error())
		return nil, nil
	}
	p, ok := d.para(t.Block)
	if !ok {
		rep.Skip(ed.Anchor, fmt.Sprintf("文档只有 %d 段，没有 %s", len(d.paras), ed.Anchor))
		return nil, nil
	}
	runs := d.runsIn(p)
	if len(runs) == 0 {
		rep.Skip(ed.Anchor, "该段落里没有文本节点（空段落，或只有图片/域代码），无法按文本改写")
		return nil, nil
	}
	if t.Run >= 0 {
		if t.Run >= len(runs) {
			// 越界绝不回落成 0：那会把改写悄悄打到该段第一个 run 上。
			rep.Skip(ed.Anchor, fmt.Sprintf("%s 这一段只有 %d 个文本 run，没有第 %d 个", ed.Anchor, len(runs), t.Run))
			return nil, nil
		}
		return planRunText(d, runs[t.Run], ed, rep)
	}
	var joined strings.Builder
	for _, r := range runs {
		joined.WriteString(r.Text)
	}
	if ed.OldText != "" && joined.String() != ed.OldText {
		return nil, fmt.Errorf("%w: %s 当前整段是 %q，与改写项里的 %q 不一致",
			spi.ErrTargetStale, ed.Anchor, joined.String(), ed.OldText)
	}
	out := make([]ooxml.Replacement, 0, len(runs))
	for i, r := range runs {
		text := ""
		if i == 0 {
			text = ed.NewText
		}
		repl, err := ooxml.ReplaceRunText(d.raw, r, text)
		if err != nil {
			return nil, err
		}
		out = append(out, repl)
	}
	rep.Apply(ed.Anchor)
	return out, nil
}

func planRunText(d *document, r ooxml.TextRun, ed spi.TextEdit, rep *spi.Report) ([]ooxml.Replacement, error) {
	if ed.OldText != "" && r.Text != ed.OldText {
		return nil, fmt.Errorf("%w: %s 当前是 %q，与改写项里的 %q 不一致",
			spi.ErrTargetStale, ed.Anchor, r.Text, ed.OldText)
	}
	repl, err := ooxml.ReplaceRunText(d.raw, r, ed.NewText)
	if err != nil {
		return nil, err
	}
	rep.Apply(ed.Anchor)
	return []ooxml.Replacement{repl}, nil
}

// planParaInsert 造出要插入的段落字节，插在锚点段之前或之后。
//
// 插入点选在锚点段的 Start 或 End，而不是「第 N 段之后按编号重算」：
// 偏移在装载时就定死了，一次 Splice 从后往前落地，中间不用重新数段落。
func planParaInsert(d *document, ins spi.ParaInsert, rep *spi.Report) ([]ooxml.Replacement, error) {
	t, err := spi.ParseAnchor(ins.Anchor)
	if err != nil {
		rep.Skip(ins.Anchor, err.Error())
		return nil, nil
	}
	if t.Run >= 0 {
		rep.Skip(ins.Anchor, "插入段落只能定位到段落（p:N）；带 .r: 的锚点说的是段内位置")
		return nil, nil
	}
	p, ok := d.para(t.Block)
	if !ok {
		rep.Skip(ins.Anchor, fmt.Sprintf("文档只有 %d 段，没有 %s", len(d.paras), ins.Anchor))
		return nil, nil
	}
	if !validBreak(ins.Break) {
		rep.Skip(ins.Anchor, "break="+strconv.Quote(ins.Break)+"（只有 line/page/column，或干脆不给）")
		return nil, nil
	}
	np := newPara{prefix: wml.PrefixOf(d.raw, p), para: patchOf(ins.Para),
		char: charPatchOf(ins.Char), text: ins.Text, brk: ins.Break}
	why := append(spi.ParaPatchProblems(np.para), spi.CharPatchProblems(np.char)...)
	if len(why) > 0 {
		rep.Skip(ins.Anchor, strings.Join(why, "；"))
		return nil, nil
	}
	at := p.End
	if ins.Before {
		at = p.Start
	}
	rep.Apply(ins.Anchor)
	return []ooxml.Replacement{{Start: at, End: at, Text: []byte(np.xml())}}, nil
}

// newPara 一段（或 text 里换行拆出的几段）待新建的段落。
//
// 为什么按换行拆成多段：段内的 \n 在 Word 里不是换段，而原样写进 w:t 之后
// 会被 XML 空白规则压成一个空格——用户看到的是两行黏成一行。
// 真要段内换行是 break:"line"（软回车），那是另一枚元素。
type newPara struct {
	prefix string
	para   spi.ParaPatch
	char   spi.CharPatch
	text   string
	brk    string
}

func (np newPara) xml() string {
	var b strings.Builder
	for i, ln := range strings.Split(strings.ReplaceAll(np.text, "\r\n", "\n"), "\n") {
		npFirst := np
		npFirst.brk = ""
		if i == 0 {
			npFirst.brk = np.brk // 换页只在整块的最前面来一次
		}
		b.WriteString(npFirst.one(ln))
	}
	return b.String()
}

func (np newPara) one(text string) string {
	var body strings.Builder
	if s := wml.SlotsXML(wml.ParaSlots(np.prefix, np.para, np.para), wml.PPrOrder); s != "" {
		body.WriteString(wml.ElWrap(np.prefix, "pPr", s))
	}
	if np.brk != "" {
		body.WriteString(wml.ElWrap(np.prefix, "r", wml.El(np.prefix, "br", breakAttrs(np.brk)...)))
	}
	if text != "" {
		body.WriteString(np.run(text))
	}
	return wml.ElWrap(np.prefix, "p", body.String())
}

func (np newPara) run(text string) string {
	var inner strings.Builder
	if s := wml.SlotsXML(wml.CharSlots(np.prefix, np.char, np.char), wml.RPrOrder); s != "" {
		inner.WriteString(wml.ElWrap(np.prefix, "rPr", s))
	}
	inner.WriteString(wml.ElText(np.prefix, "t", text))
	return wml.ElWrap(np.prefix, "r", inner.String())
}

// breakAttrs 换行的三种写法。line 是 w:br 的缺省（不写 type），page/column 要显式给。
// 出处：ECMA-376 ST_BrType；wordcraft 的段前分页走的是 pPr/pageBreakBefore，
// 这里两种都留着——插一段带分页的新内容用 br 更直观，pageBreakBefore 会跟着段落走。
func breakAttrs(b string) [][2]string {
	if b == "line" || b == "" {
		return nil
	}
	return [][2]string{{"type", b}}
}

func validBreak(b string) bool {
	switch b {
	case "", "line", "page", "column":
		return true
	}
	return false
}

// planParaDelete 删掉整段：替换项就是把那段字节换成空，或换成一枚空段落。
func planParaDelete(d *document, del spi.ParaDelete, rep *spi.Report) ([]ooxml.Replacement, error) {
	t, err := spi.ParseAnchor(del.Anchor)
	if err != nil {
		rep.Skip(del.Anchor, err.Error())
		return nil, nil
	}
	p, ok := d.para(t.Block)
	if !ok {
		rep.Skip(del.Anchor, fmt.Sprintf("文档只有 %d 段，没有 %s", len(d.paras), del.Anchor))
		return nil, nil
	}
	if del.OldText != "" {
		if cur := d.paragraphText(p); cur != del.OldText {
			return nil, fmt.Errorf("%w: %s 当前整段是 %q，与删除项里的 %q 不一致",
				spi.ErrTargetStale, del.Anchor, cur, del.OldText)
		}
	}
	n, err := d.node(p)
	if err != nil {
		return nil, err
	}
	if pp := n.Child("pPr"); pp != nil && pp.Child("sectPr") != nil {
		// 这条是我们自己加的，wordcraft 没有对应物：删掉带节定义的段落等于把这一节并进上一节，
		// 页面设置整片消失，而它在 Word 里的表现是「我的横页怎么变竖了」。
		rep.Skip(del.Anchor, "这一段带着自己那一节的页面定义（w:pPr/w:sectPr），删掉它会把这一节并进上一节；要先删请一并说明可以丢页面设置")
		return nil, nil
	}
	repl := ooxml.Replacement{Start: p.Start, End: p.End}
	if keep := emptyParaReason(n); keep != "" {
		// 按 wordcraft 的 remove_block 同一条规则补一枚空段落，见下面注释。
		repl.Text = []byte(wml.El(wml.PrefixOf(d.raw, p), ooxml.LocalWordBlock))
		rep.Note("%s 处保留了一枚空段落：%s", del.Anchor, keep)
	}
	rep.Apply(del.Anchor)
	return []ooxml.Replacement{repl}, nil
}

// emptyParaReason 返回「这段不能真删、必须换成空段落」的原因，可以删则返回空串。
//
// 两条规则同出处：wordcraft crates/doc/src/edit.rs:277 的 remove_block——
// 移除之后容器空了，或最后一个块是表格，就当场补一段（crates/doc/src/lib.rs:631
// 那句 "Every story must hold at least one paragraph, and every cell too" 是同一件事）。
// 表格那条不是洁癖：正文以 w:tbl 收尾时 Word 会在表后自动补一段，
// 而它补的那一段不带任何属性——与其让文件里凭空多出一段不受控内容，不如由我们写明。
func emptyParaReason(n *wml.Node) string {
	host := n.Parent
	if host == nil {
		return ""
	}
	if mustKeepOneParagraph(host.Local) && countParas(host) <= 1 {
		return host.Local + " 里只剩这一段，删空就不是合法的 Open XML 容器"
	}
	if isLastBlock(host, n) && prevSiblingIsTable(host, n) {
		return "它是容器最后一个块，前一块是表格"
	}
	return ""
}

// mustKeepOneParagraph 哪些元素是「必须至少含一个 w:p」的容器。
// 出处：wordcraft crates/doc/src/lib.rs:631（正文、表格格，以及承载块级内容的文本框/页眉页脚/脚注）。
func mustKeepOneParagraph(local string) bool {
	switch local {
	case "body", "tc", "txbxContent", "hdr", "ftr", "footnote", "endnote", "cell3D":
		return true
	}
	return false
}

func countParas(n *wml.Node) int {
	out := 0
	for _, c := range n.Children {
		if c.Local == ooxml.LocalWordBlock {
			out++
		}
	}
	return out
}

func isLastBlock(host, n *wml.Node) bool {
	for i := len(host.Children) - 1; i >= 0; i-- {
		// 跳过空白/注释这类不在元素表里的项不适用：children 里只有元素。
		// 但容器末尾的 w:sectPr（正文级节定义）也是子元素，它不算块级内容。
		if host.Children[i].Local == "sectPr" {
			continue
		}
		return host.Children[i] == n
	}
	return false
}

func prevSiblingIsTable(host, n *wml.Node) bool {
	for i, c := range host.Children {
		if c == n && i > 0 {
			return host.Children[i-1].Local == "tbl"
		}
	}
	return false
}

// patchOf / charPatchOf 把「可能没给」的补丁指针收成值：没给就是全 nil 的空补丁，
// 发射器据此一枚都不写。调用方不必在每个分支前判一次 nil。
func patchOf(p *spi.ParaPatch) spi.ParaPatch {
	if p == nil {
		return spi.ParaPatch{}
	}
	return *p
}

func charPatchOf(p *spi.CharPatch) spi.CharPatch {
	if p == nil {
		return spi.CharPatch{}
	}
	return *p
}
