package impl

// 装载：一份 docx 正文在内存里的形状。
//
// 为什么这里只有一份 Scan：锚点编号、元素树、文本节点三者必须同源于一次扫描。
// 分成两趟扫的话，两趟的偏移在「看起来一样」的文件上确实一样，
// 但只要有一侧的口径改动（比如开始认 w:instrText），锚点就会指向隔壁段落，
// 而指针错位不报错——读出来正常、写下去也正常，用户只看见改错了地方。

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/wml"
)

// document 装载好的正文：原始字节 + 元素序列 + 元素树 + 段落/文本节点 + 归档。
//
// a 与 raw 分开持有：改写只动 raw 的字节区间，落地时才 Put 回 a。
// 一趟操作里多个改动共用这一份 raw，正是因为 Splice 从后往前应用，
// 所有偏移都必须指在**同一份**未改动的字节上。
type document struct {
	a     *ooxml.Archive
	part  string // 这份 raw 来自归档的哪个 part，落地时放回哪里
	raw   []byte
	elems []ooxml.Element
	tree  []*wml.Node
	index map[int64]*wml.Node
	paras []ooxml.Element // 锚点序列：p:N 就是这里的第 N 项
	runs  []ooxml.TextRun

	// 样式表惰性读：一次操作里几十段补丁只解一遍 styles.xml。
	styleOnce bool
	styleIDs  map[string]bool
	styleErr  error

	// 批注惰性读：一次预览会按正文＋页眉＋页脚把同一个 part 问好几遍（见 docx_comments.go），
	// 而缺口那几句话只在出口打印一次，靠的就是这里只解一遍。
	cmtOnce bool
	cmt     *commentStore
}

func loadDocument(fileAbs string) (*document, error) {
	a, err := ooxml.Open(fileAbs)
	if err != nil {
		return nil, err
	}
	return loadPart(a, ooxml.PartDocument)
}

// loadPart 装载归档里的一个 part 并建成与正文同形状的对象。
//
// 为什么排版那一族要复用这个结构：w:docDefaults、w:style 与 w:sectPr 的改写
// 用的是同一套底座（一次 Scan 建树 + 按偏移拼接），而两棵树的偏移绝不能混用——
// 混了就是一次跨 part 的字节改写，产出的是「正文里长出样式元素」那种损坏文件。
// paras/runs 在样式表里没有意义（样式表里那几个 w:p 属于样例，不是锚点序列），
// 但留着不判：装载形状统一，才不会出现「这个对象和那个对象差在哪个字段上」。
func loadPart(a *ooxml.Archive, part string) (*document, error) {
	raw, ok := a.Data(part)
	if !ok {
		return nil, fmt.Errorf("wordproc: 该 docx 里没有 %s（文件残缺，或它不是 WordprocessingML）", part)
	}
	// 装载的组合（扫一遍 → 建树 → 建索引）在底座里只有一份：样式编辑那一族装的是
	// 同一个形状（wml.Sheet），两条装载路径并存的话，一侧改了扫描口径就会让另一侧的偏移失真。
	sh, err := wml.LoadSheet(raw)
	if err != nil {
		return nil, err
	}
	return &document{a: a, part: part, raw: sh.Raw, elems: sh.Elems, tree: sh.Tree,
		index: sh.Index, paras: sh.Paras, runs: sh.Runs}, nil
}

// para 取锚点序号对应的那个 w:p。
func (d *document) para(i int) (ooxml.Element, bool) {
	return ooxml.At(d.paras, i)
}

// paraNode 同上，但要的是树上那个节点（能问它的子元素与父元素）。
// 错误照实往上抛：偏移对不上树时，「找不到段落」与「树与扫描不同源」是两回事，
// 前者是用户的锚点错了，后者是我的装载错了，话术不能混。
func (d *document) paraNode(i int) (*wml.Node, ooxml.Element, error) {
	e, ok := d.para(i)
	if !ok {
		return nil, ooxml.Element{}, fmt.Errorf("wordproc: 文档只有 %d 段，没有第 %d 段", len(d.paras), i)
	}
	n, err := d.node(e)
	return n, e, err
}

// node 取某个元素在树上的对应节点。判据与样式表那族共用底座里的一条（wml.NodeAt）。
func (d *document) node(e ooxml.Element) (*wml.Node, error) { return wml.NodeAt(d.index, e) }

// childOf 宿主元素名下的第一个直接子元素节点。没有容器返回 nil（不是错误：
// 「还没有 pPr」是新增属性的正常起点，由 ensureContainer 负责把它造出来）。
func (d *document) childOf(host ooxml.Element, local string) *wml.Node {
	n := d.index[host.Start]
	if n == nil || n.End != host.End {
		return nil
	}
	return n.Child(local)
}

// runsIn 一段里的文本节点，按 docproc 的锚点口径取（RunsInSpan）。
//
// 这一行是整个模块的锚点承重：doc_read 报给模型的 p:N.r:M、doc_patch 改的 p:N.r:M、
// wordproc 刷格式的 p:N.r:M 必须是同一个 run。所以这里不自己Filter w:r，
// 而是沿用 docproc/impl/docx_patch.go 那一套「w:t 落在段落 span 内的第 M 个」。
func (d *document) runsIn(p ooxml.Element) []ooxml.TextRun {
	return ooxml.RunsInSpan(d.runs, p.Start, p.End)
}

// runOwner 文本节点所属的 w:r（字符属性就挂在它的 w:rPr 上）。
// 找不到 w:r 时返回该节点自己：那些直接挂在 w:p 下的孤立 w:t（手改过的文件里有），
// 属性只能往它自己的父元素上写，写不进去由调用方的报错兜住。
func (d *document) runOwner(t ooxml.TextRun) *wml.Node {
	n := d.index[t.Start]
	if n == nil {
		return nil
	}
	if r := n.Ancestor("r"); r != nil {
		return r
	}
	return n
}

// sections 全部 w:sectPr，按文档顺序。
//
// 一节的 sectPr 住在两处：中间节住在该节最后一段的 w:pPr 里，最后一节住在 w:body 末尾。
// 只认 body 末尾那份的话，「设置页面」就永远只作用于最后一节——多节文档里那就是改错地方。
func (d *document) sections() []*wml.Node {
	var out []*wml.Node
	for _, e := range ooxml.Filter(d.elems, "sectPr") {
		if n := d.index[e.Start]; n != nil && n.End == e.End {
			out = append(out, n)
		}
	}
	return out
}

// knownStyles 样式表里真实定义的 w:styleId 集合。
//
// 为什么必须查：w:pStyle 指到一个没定义的 id 时 Word 不报错，它静默回落到 Normal。
// 于是模型看见「设置成功」、用户看见「没变」，而这一条在文件里完全合法，事后无从追。
//
// 没有 styles.xml 时返回空集而不是「不设限」：那种文档里任何 pStyle 都会回落，
// 按定义就是「样式不存在」。
// 扫描失败当成错误往上抛——样式表读不动时，「这个 id 在不在」根本没有答案。
func (d *document) knownStyles() (map[string]bool, error) {
	if d.styleOnce {
		return d.styleIDs, d.styleErr
	}
	d.styleOnce = true
	raw, ok := d.a.Data(ooxml.PartStyles)
	if !ok {
		d.styleIDs = map[string]bool{}
		return d.styleIDs, nil
	}
	sh, err := wml.LoadSheet(raw)
	if err != nil {
		d.styleErr = fmt.Errorf("wordproc: 样式表 %s 读不出结构，无法校验样式 id：%w", ooxml.PartStyles, err)
		return nil, d.styleErr
	}
	// 「哪些 id 算定义过」的判据在 wml.Sheet.DefinedStyleIDs，只此一份：
	// 样式编辑那一族拿的是同一张集合，两处各数一遍就会有一处放过指错的 pStyle。
	d.styleIDs = sh.DefinedStyleIDs()
	return d.styleIDs, nil
}

// stash 把改完的 raw 放回归档原位，但不落盘。
// 一次排版会同时动正文（sectPr）与样式表（docDefaults/style），
// 两个 part 都备齐了再存一次盘——存两遍就是两份「改了一半」的中间状态。
func (d *document) stash() { d.a.Put(d.part, d.raw) }

// save 放回原位并落盘。落盘的原子性由 ooxml.Archive.Save 保证
// （先写同目录临时文件再改名），这里不重复实现一遍。
func (d *document) save() error {
	d.stash()
	return d.a.Save()
}

// paragraphText 一段的当前文字（各 run 拼接），用于 old_text 校验。
func (d *document) paragraphText(p ooxml.Element) string {
	var b strings.Builder
	for _, r := range d.runsIn(p) {
		b.WriteString(r.Text)
	}
	return b.String()
}
