package wml

// 编号引用：一枚 w:numPr 里真写着的只有两个值——层级（w:ilvl）与编号实例（w:numId）。
//
// 为什么底座只回这两枚、不回「解好的标记」：标记由**整套编号定义**（同一包里的
// word/numbering.xml）加上「这是文档里第几次出现」共同决定——同一个 numId 的连续段落共用
// 一套计数器，换一个 numId 就重新数。数数要按文档顺序走一遍全文，而属性读侧的契约是
// 「只看这一枚 pPr 里写了什么」。把全文视图塞进底座，属性读侧就再也不是纯函数了。
// 解引用与计数器住在 impl/docx_numbering.go（那里有正文的段落序列）。

import "strings"

// NumRef 一枚 w:numPr 读回来的两枚值。
type NumRef struct {
	// Ilvl 列表层级（0＝第一级）。w:ilvl 缺席按 0：Word 对只写 numId 的段就是这么落的，
	// 而 0 也是 ECMA-376 §17.3.1.13 那枚 ST_DecimalNumber 的缺省值。
	Ilvl int
	// NumID 编号实例的 id 字面值。**"0" 是「明说这一段不要编号」**，不是「没写」——
	// 两者在下一层是两种意见，所以这里保留字面串而不是整数。
	NumID string
}

// NumPrOf 从一枚 w:pPr 里读编号引用；第二个返回值 false＝**这一层没写**。
// 调用方拿这个信号去样式链上要那一份（docx_styles.go 的 numRefOf）：
// 在段落这一层把「没写」当成「没有编号」，样式自带的列表就永远画不出来，
// 而 Word 打开同一份文件时是有标记的。
//
// 只写了 w:ilvl 没写 w:numId 的文件（本仓既有夹具就是这个形状）判 false：没有实例
// 就没有 abstractNum，没有任何东西可以数。段落自己的那枚 numPr 仍然会把 Kind 判成
// list——那条走的是 `pPr.Child("numPr") != nil`（docx_measure.go 的 paraKind），与这里无关。
func NumPrOf(raw []byte, pPr *Node) (NumRef, bool) {
	n := pPr.Child("numPr")
	if n == nil {
		return NumRef{}, false
	}
	a, ok := ChildAttrs(raw, n, "numId")
	if !ok {
		return NumRef{}, false
	}
	id := strings.TrimSpace(a.Get("val"))
	if id == "" {
		return NumRef{}, false
	}
	ref := NumRef{NumID: id}
	if la, ok2 := ChildAttrs(raw, n, "ilvl"); ok2 {
		if v, ok3 := la.IntOK("val"); ok3 {
			ref.Ilvl = v
		}
	}
	return ref, true
}
