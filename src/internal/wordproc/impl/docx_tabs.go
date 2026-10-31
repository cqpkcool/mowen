package impl

// 制表位这一族：读 w:tabs、沿样式链累加、把段内的 <w:tab/> 标到 run 序列里。
//
// 这一族为什么单独成一个文件而不是并进 docx_props.go：属性读取那一位是**写侧稀疏补丁**的
// 形状（readParaPr 回 spi.ParaPatch），而制表位不进那个补丁——它是只递到预览的一份事实，
// 加进补丁就得同时配一枚发射器和一条校验（「改某段的制表位」不在这条链的需求里）。
// 于是这一族三件事各自独立：装载（readTabs）、取层（mergeTabs/resolveTabs）、定位（tabMarksIn）。
//
// 症状对得上的一句话：目录里「标题……页码」那一行在预览里塌成「标题页码」，
// 根因就是段内的 <w:tab/> 此前既不是文本节点也没进读数——它被整个丢掉了。

import (
	"math"
	"sort"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
	"github.com/mowen/mowen-go/src/internal/wordproc/wml"
)

// 一条样式里最多收几枚制表位，以及「同一枚位」的判定半径。
//
// 64 出自 wordcraft crates/docx/src/read/props.rs:285（.take(64)）：制表位是每段可写的列表，
// 上界挡住的是「一份坏文件把一次同步渲染撑爆」。
// 0.5pt 出自 crates/doc/src/resolve.rs:285（(a.pos - t.pos).abs() < 0.5）：
// 链上两枚位的差在这个数以内就按同一枚算，后写的顶掉先写的，而不是并排出两枚。
// 没有这道半径的话，「样式里 8296 twips、段里再写 414.8pt」会叠成两枚几乎重合的位，
// 而第一枚永远命中、第二枚永远轮不上——点线画在错的那一枚上。
const (
	maxTabStops  = 64
	tabDedupePt  = 0.5
	tabAlignLeft = "left"
)

// tabAlignOf 把 ST_TabVal 收进六个认得的档，表外（含没写）按 left。
//
// 收口的理由不只是好看：这一串值要原样进 HTML 的 data-tabs 属性，浏览器按它选对齐分支。
// 文档里写什么就透传什么，等于让一段任意属性值决定选择形状——而同一条链上
// w:color 那一族早就为此只认 RRGGBB（见 docx_html.go 的 runHTML）。
// 取值表出自 wordcraft crates/docx/src/read/props.rs:360-368，两处偏离写在名字上：
// start/num 归 left、end 归 right（那两个是同一档的另一种写法，不是新形状）。
func tabAlignOf(v string) string {
	switch v {
	case "center":
		return "center"
	case "right", "end":
		return "right"
	case "decimal":
		return "decimal"
	case "bar":
		return "bar"
	case "clear":
		return "clear"
	}
	return tabAlignLeft
}

// tabLeaderOf 把 ST_Leader 收成四枚前导字符的档，表外（含没写、none、space）回空串＝无线。
//
// heavy 归 underscore 与 underlineOf 同一条近似方向：CSS 里没有「粗下划线」这一档前导，
// 画成实线只是少画了厚度，不改内容。middleDot 单独留着：它画出来是居中圆点，
// 与英文句点的位置差半行高，目录里两种前导混着写时看得出差。
func tabLeaderOf(v string) string {
	switch v {
	case "dot":
		return "dot"
	case "hyphen":
		return "hyphen"
	case "underscore", "heavy":
		return "underscore"
	case "middleDot":
		return "middleDot"
	}
	return ""
}

// readTabs 一枚 w:pPr（docDefaults 的、样式的、或该段自己的）里写的制表位。
//
// 顺序原样保留而不在这里排序：排序发生在 resolveTabs（合并完的那一份），
// 而链上「谁顶掉谁」只按位置比，提前排会把「后写的赢」这条顺序改掉。
//
// 没写 w:pos 的那一枚整条丢掉，与 wordcraft 一致（tab_stop 里 tw(t,"w:pos")? 直接回 None）：
// schema 里 w:pos 是必填，缺了就没有落点，猜一个等于替作者改版式。
func readTabs(raw []byte, pPr *wml.Node) []spi.TabStop {
	if pPr == nil {
		return nil
	}
	tabs := pPr.Child("tabs")
	if tabs == nil {
		return nil
	}
	var out []spi.TabStop
	for _, c := range tabs.Children {
		if c.Local != "tab" || len(out) >= maxTabStops {
			continue
		}
		a := wml.AttrsOf(raw, c.Element)
		pos, ok := spi.MeasurePtFromTwipsAttr(a.Get("pos"))
		if !ok {
			continue
		}
		align := a.Get("val")
		if align == "" {
			align = tabAlignLeft // schema 里 w:val 的缺省就是 left（props.rs:360 unwrap_or("left")）
		}
		out = append(out, spi.TabStop{PosPt: pos, Align: tabAlignOf(align), Leader: tabLeaderOf(a.Get("leader"))})
	}
	return out
}

// mergeTabs 沿链累加一步：base 是被继承的那一串，add 是更近那一层写的。
//
// 出处 wordcraft crates/doc/src/resolve.rs:284-288 与 :316-318——样式链每一步一次、
// 直接格式再叠一次，两处同一个判据。与 spi.OverlayPara 那条「非 nil 才覆盖」的差别只有一处：
// 制表位是**列表**，不是单值，所以「写了一枚」不等于「清掉了链上其余的」。
func mergeTabs(base, add []spi.TabStop) []spi.TabStop {
	if len(add) == 0 {
		return base
	}
	out := make([]spi.TabStop, 0, len(base)+len(add))
	for _, t := range base {
		replaced := false
		for _, a := range add {
			if math.Abs(a.PosPt-t.PosPt) < tabDedupePt {
				replaced = true
				break
			}
		}
		if !replaced {
			out = append(out, t)
		}
	}
	return append(out, add...)
}

// resolveTabs 合并完之后交给预览的那一份：撤掉 clear，按位置升序。
//
// clear 被丢掉是这一族唯一一处「与 wordcraft 不同」：它把 clear 留在列表里，而它的排版器
// 把 TabAlign::Clear 与 Left 走同一条分支（crates/layout/src/para.rs:1681），于是那枚位
// 照样会把文字推过去。OOXML 里 w:val="clear" 说的是「这个位置上没有制表位」——
// mergeTabs 已经用它撤掉继承的那一枚，留到最后就成了凭空多出来的一个落点。
func resolveTabs(stops []spi.TabStop) []spi.TabStop {
	if len(stops) == 0 {
		return nil
	}
	out := make([]spi.TabStop, 0, len(stops))
	for _, t := range stops {
		if t.Align == "clear" {
			continue
		}
		out = append(out, t)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].PosPt < out[j].PosPt })
	return out
}

// tabMarksIn 该段里每一枚 <w:tab/> 落在第几个 run 之前，口径与 imagesFor 逐字相同
// （比的是偏移量，而不是「第几个 run 里含 tab」——一枚 run 可以连着跳两下）。
//
// runs 必须就是 measureParas 这一趟用的那一份，否则编号与读数里的 Run 锚点对不上。
func tabMarksIn(tabs []ooxml.Element, runs []ooxml.TextRun) []int {
	if len(tabs) == 0 {
		return nil
	}
	out := make([]int, 0, len(tabs))
	for _, t := range tabs {
		before := len(runs)
		for m, tr := range runs {
			if t.Start < tr.Start {
				before = m
				break
			}
		}
		out = append(out, before)
	}
	return out
}

// runTabs 全文的 run 级 <w:tab/>（按文档顺序）。
//
// 必须过一道 ancestor("tabs")：w:pPr/w:tabs 的孩子与正文里那枚跳位字符是**同一个元素名**，
// 只按 local 筛会把每一条制表位定义都数成一次跳位——那正好是「目录里每条都有了一枚多余的空串」
// 这种看不见的错，而它在下一次改样式时才会露出来。
func runTabs(d *document) []ooxml.Element {
	var out []ooxml.Element
	for _, e := range d.elems {
		if e.Local != "tab" {
			continue
		}
		n := d.index[e.Start]
		if n == nil || n.Ancestor("tabs") != nil {
			continue
		}
		out = append(out, e)
	}
	return out
}

// takeTabs 从按文档顺序的制表位序列上取走落在该段区间内的那几枚，并回推进后的游标。
//
// 段落区间与制表位序列都按文档顺序，所以一个游标一趟就把全文分完。每段重扫全文是
// O(段数×制表位数)，而一份两千段的文档每次打开预览都要付一次这个平方。
func takeTabs(tabs []ooxml.Element, i int, from, to int64) (seg []ooxml.Element, next int) {
	for i < len(tabs) && tabs[i].Start < from {
		i++
	}
	j := i
	for j < len(tabs) && tabs[j].Start < to {
		j++
	}
	return tabs[i:j], j
}
