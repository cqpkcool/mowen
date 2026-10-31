package impl

// 修改：把字符格式与段落格式落到 pPr / rPr 上。
//
// 这一族的形状由「读→合并→发射」三步定死（见 spi 的 OverlayChar/OverlayPara）：
// 发射哪几枚看 patch，每枚写成什么值看 merged（该元素当前的样子叠上 patch）。
// 少了读那一步，一次「只改行距」就会把同一枚 w:spacing 里的段前段后距一起抹掉——
// OOXML 把这几枚属性打包在同一枚元素上，而落地时旧元素是被整枚顶掉的。

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
	"github.com/mowen/mowen-go/src/internal/wordproc/wml"
)

// Format 执行一次格式改动。字符与段落合在一趟读写里：两者的锚点口径相同，
// 分两趟就是两次装载、两份偏移世界。
func (e *docxEngine) Format(fileAbs string, req *spi.FormatRequest) (*spi.Report, error) {
	if req == nil {
		return nil, fmt.Errorf("wordproc: Format 没有请求体")
	}
	if len(req.Chars) == 0 && len(req.Paras) == 0 {
		return nil, spi.ErrNothingToApply
	}
	d, err := loadDocument(fileAbs)
	if err != nil {
		return nil, err
	}
	rep := &spi.Report{}
	var reps []ooxml.Replacement
	for _, ce := range req.Chars {
		added, err := planCharEdit(d, ce, rep)
		if err != nil {
			return nil, err
		}
		reps = append(reps, added...)
	}
	for _, pe := range req.Paras {
		added, err := planParaEdit(d, pe, rep)
		if err != nil {
			return nil, err
		}
		reps = append(reps, added...)
	}
	if len(rep.Applied) == 0 {
		return rep, nil
	}
	d.raw = ooxml.Splice(d.raw, reps)
	if err := d.save(); err != nil {
		return nil, err
	}
	return rep, nil
}

// planCharEdit 给一个 run（或整段的所有 run）套字符格式。
func planCharEdit(d *document, ce spi.CharEdit, rep *spi.Report) ([]ooxml.Replacement, error) {
	t, err := spi.ParseAnchor(ce.Anchor)
	if err != nil {
		rep.Skip(ce.Anchor, err.Error())
		return nil, nil
	}
	if bad := spi.CharPatchProblems(ce.Patch); len(bad) > 0 {
		rep.Skip(ce.Anchor, strings.Join(bad, "；"))
		return nil, nil
	}
	p, ok := d.para(t.Block)
	if !ok {
		rep.Skip(ce.Anchor, fmt.Sprintf("文档只有 %d 段，没有 %s", len(d.paras), ce.Anchor))
		return nil, nil
	}
	runs := d.runsIn(p)
	if len(runs) == 0 {
		rep.Skip(ce.Anchor, "该段落里没有文本节点，字符格式无处可写")
		return nil, nil
	}
	if t.Run >= 0 && t.Run >= len(runs) {
		rep.Skip(ce.Anchor, fmt.Sprintf("%s 这一段只有 %d 个文本 run，没有第 %d 个", ce.Anchor, len(runs), t.Run))
		return nil, nil
	}
	prefix := wml.PrefixOf(d.raw, p)
	var out []ooxml.Replacement
	targets := make(map[*wml.Node]bool) // 同一个 w:r 里可以放两枚 w:t，去重后才不会重复改同一段字节
	for _, r := range runs {
		if t.Run >= 0 && r != runs[t.Run] {
			continue
		}
		owner := d.runOwner(r)
		if owner == nil || owner.Local != "r" {
			// 字符属性只能挂在 w:rPr 上，而 w:rPr 的宿主是 w:r。
			// 孤立的 w:t（直接写在 w:p 下，手改的文件里有）没有这个宿主：
			// 硬造一枚 <w:t><w:rPr>…</w:rPr>文字</w:t> 是非法形状，
			// Word 要么忽略整段格式、要么判文档损坏。当场说清楚比写进去强。
			rep.Skip(ce.Anchor, "该段里的文本节点没有宿主 w:r（这种写法无处挂字符属性），整条未落地")
			return nil, nil
		}
		if targets[owner] {
			continue // 同一个 w:r 可以带两枚 w:t：去重，否则同一段字节被改两次
		}
		targets[owner] = true
		base := wml.ReadCharPr(d.raw, owner.Child("rPr"))
		merged := spi.OverlayChar(base, ce.Patch)
		added, err := wml.EnsureContainer(d.raw, owner.Element, "rPr", true,
			wml.CharSlots(prefix, ce.Patch, merged), wml.RPrOrder, d.tree)
		if err != nil {
			return nil, err
		}
		out = append(out, added...)
	}
	if len(out) == 0 {
		rep.Skip(ce.Anchor, "没有可改写的文本节点（锚点指向的位置是空的）")
		return nil, nil
	}
	rep.Apply(ce.Anchor)
	return out, nil
}

// planParaEdit 给一段或一段到另一段的范围套段落格式。
func planParaEdit(d *document, pe spi.ParaEdit, rep *spi.Report) ([]ooxml.Replacement, error) {
	from, err := spi.ParseAnchor(pe.Anchor)
	if err != nil {
		rep.Skip(pe.Anchor, err.Error())
		return nil, nil
	}
	to := from
	if pe.Through != "" {
		other, err := spi.ParseAnchor(pe.Through)
		if err != nil {
			rep.Skip(pe.Anchor, "范围终点 "+pe.Through+" 解析失败："+err.Error())
			return nil, nil
		}
		to = other
	}
	lo, hi, swapped := orderRange(from.Block, to.Block)
	if swapped {
		rep.Note("%s 到 %s 是反着给的，已按 %d…%d 处理", pe.Anchor, pe.Through, lo, hi)
	}
	if hi >= len(d.paras) {
		rep.Skip(pe.Anchor, fmt.Sprintf("文档只有 %d 段，范围末端 %d 越界", len(d.paras), hi))
		return nil, nil
	}
	if bad := spi.ParaPatchProblems(pe.Patch); len(bad) > 0 {
		rep.Skip(pe.Anchor, strings.Join(bad, "；"))
		return nil, nil
	}
	if pe.Patch.StyleID != nil {
		ids, err := d.knownStyles()
		if err != nil {
			return nil, err
		}
		if !ids[*pe.Patch.StyleID] {
			rep.Skip(pe.Anchor, spi.ErrStyleNotFound.Error()+
				fmt.Sprintf("（要给的是 %q）。", *pe.Patch.StyleID)+wml.StyleListHint(ids))
			return nil, nil
		}
	}
	var out []ooxml.Replacement
	for i := lo; i <= hi; i++ {
		p, ok := d.para(i)
		if !ok {
			continue
		}
		prefix := wml.PrefixOf(d.raw, p)
		base := wml.ReadParaPr(d.raw, d.childOf(p, "pPr"))
		merged := spi.OverlayPara(base, pe.Patch)
		added, err := wml.EnsureContainer(d.raw, p, "pPr", true,
			wml.ParaSlots(prefix, pe.Patch, merged), wml.PPrOrder, d.tree)
		if err != nil {
			return nil, err
		}
		out = append(out, added...)
	}
	if len(out) == 0 {
		rep.Skip(pe.Anchor, "这个范围里没有段落")
		return nil, nil
	}
	rep.Apply(pe.Anchor)
	return out, nil
}

// orderRange 把闭区间的两端排成正序。反向给不是错误：模型写「p:8 到 p:3」的意思
// 就是这六段，拒掉只会让它重试一次同样写法。判据是把排完的顺序如实 Note 出去。
func orderRange(a, b int) (lo, hi int, swapped bool) {
	if a <= b {
		return a, b, false
	}
	return b, a, true
}
