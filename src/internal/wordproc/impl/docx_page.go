package impl

// 排版：页面设置（一节）落在正文，文档默认值与命名样式交给 styleedit 那一族。
//
// 这一族一次可能动两个 part——页面设置写在正文的 w:sectPr 里，默认值与样式写在
// word/styles.xml 里。所以两边各自攒齐替换项、各自拼一次，最后**只存一次盘**：
// 中间存盘会留下一份「页面改了、样式没改」的文件，而那种半状态在 Word 里看着完全正常，
// 只能等用户发现版式不对再回头查。存盘这件事只住在本文件（装载与 Put/Save 都在这里），
// styleedit 只吃样式表的字节、吐改完的字节。
//
// 排版深度按裁定收在属性级：这里只写 OOXML 真有的那些量（页宽、边距、分栏、行距、字号…），
// 不算行、不算页。Go 侧没有字体度量，任何「共 N 页」都是猜出来的，而猜出来的数字一旦印在
// 回执上就会被当成事实——宁可不给。

import (
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/docproc/ooxml"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
	"github.com/mowen/mowen-go/src/internal/wordproc/styleedit"
	"github.com/mowen/mowen-go/src/internal/wordproc/wml"
)

// Type 执行一次排版：改一节的页面设置、改文档默认值、建或改命名样式。
//
// 三件事同趟做是因为它们常常来自同一句话（「按公文格式排」＝页边距 + 默认字号 + 标题样式），
// 而分三趟就是三次装载：第一趟插了段落，第二趟的节序号就整体错位。
func (e *docxEngine) Type(fileAbs string, req *spi.TypesetRequest) (*spi.Report, error) {
	if req == nil {
		return nil, fmt.Errorf("wordproc: Type 没有请求体")
	}
	if req.Page == nil && req.Defaults == nil && len(req.Styles) == 0 {
		return nil, spi.ErrNothingToApply
	}
	body, err := loadDocument(fileAbs)
	if err != nil {
		return nil, err
	}
	rep := &spi.Report{}

	// ① 页面设置：动正文。
	var bodyReps []ooxml.Replacement
	if req.Page != nil {
		if bodyReps, err = planPageSetup(body, req, rep); err != nil {
			return nil, err
		}
	}

	// ②③ 默认值与样式：动样式表，且只在真要动它时才装载那一个 part。
	// 装载与存盘留在这里（一次操作只存一次盘），怎么改样式表交给 styleedit 那一族。
	var styleOut []byte
	if req.Defaults != nil || len(req.Styles) > 0 {
		sd, err := loadPart(body.a, ooxml.PartStyles)
		if err != nil {
			return nil, err
		}
		out, applied, err := styleedit.Default().Apply(sd.raw,
			styleedit.Request{Defaults: req.Defaults, Styles: req.Styles}, rep)
		if err != nil {
			return nil, err
		}
		if applied {
			styleOut = out
		}
	}

	changed := false
	if len(bodyReps) > 0 {
		body.raw = ooxml.Splice(body.raw, bodyReps)
		body.stash()
		changed = true
	}
	if styleOut != nil {
		body.a.Put(ooxml.PartStyles, styleOut)
		changed = true
	}
	if !changed {
		return rep, nil // 全被跳过：不产「时间戳变了、内容一个字节没变」的文件
	}
	if err := body.a.Save(); err != nil {
		return nil, err
	}
	return rep, nil
}

// ──── 页面设置（CT_SectPr）────

// planPageSetup 把一版版面量落进指定节的 w:sectPr。
//
// 节序号的口径：-1＝最后一节（普通文档就一节，这就是那默认的一档），其余从 0 计。
// 与段落锚点同口径是刻意的——两套序号并存时，模型刚数完「第 3 段」又要数「第 4 节」，
// 错一位就把横竖页打到了隔壁节上，而文件照样能打开。
func planPageSetup(d *document, req *spi.TypesetRequest, rep *spi.Report) ([]ooxml.Replacement, error) {
	secs := d.sections()
	if len(secs) == 0 {
		return nil, fmt.Errorf("%w（该文档一个 w:sectPr 都没有）", spi.ErrNoSection)
	}
	idx := req.Section
	if idx < 0 {
		idx = len(secs) - 1
	}
	label := fmt.Sprintf("sect:%d", idx)
	if idx >= len(secs) {
		rep.Skip(label, fmt.Sprintf("这份文档只有 %d 节，没有第 %d 节（节序号从 0 起，-1 表示最后一节）",
			len(secs), idx))
		return nil, nil
	}
	if bad := spi.PagePatchProblems(*req.Page); len(bad) > 0 {
		rep.Skip(label, strings.Join(bad, "；"))
		return nil, nil
	}
	sect := secs[idx]
	base := wml.ReadSectPr(d.raw, sect)
	merged := spi.OverlayPage(base, *req.Page)
	slots := wml.PageSlots(wml.PrefixOf(d.raw, sect.Element), *req.Page, merged)
	if len(slots) == 0 {
		rep.Skip(label, spi.ErrNothingToApply.Error()+"（页面补丁里每个字段都是空的）")
		return nil, nil
	}
	if merged.PageWPt == nil || merged.PageHPt == nil {
		// 这一节原本没写 w:pgSz，而这次要凑不出一对尺寸：发射器会把它夹到 36 磅下限，
		// 那是合法数字却没有可读形状（Word 里是一张巴掌大的页）。说出来比静默写下去强。
		rep.Warn("%s 这一节原本没有页宽页高（无 w:pgSz），本次写出的尺寸按夹紧后的下限补齐；"+
			"要正常页面请在补丁里把 PageW/PageH 一起给", label)
	}
	rep.Apply(label)
	return wml.MergeSlots(d.raw, sect.Element, sect.Children, wml.SectPrOrder, slots), nil
}
