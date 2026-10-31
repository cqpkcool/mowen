package impl

// 套用模板：把一份模板文档的实测样式表整批套到另一份已生成的 .docx 上。
//
// 为什么要有这一档独立的能力：中文老模板的观感大量写在 document.xml 的每个段落直接格式上，
// styles.xml 里的命名样式反而是空壳（Normal 只有对齐与字号、heading 1 连加粗都没有）。
// 只把命名样式原样搬过去，目标文档复刻的是那份空壳，纸面与模板截然不同。
//
// 读侧已经把直接格式按样式分组实测出来（StyleTemplate.Direct，每条属性带「n/m 段」命中数、
// 过半才算数），这一档把它并进对应命名样式再发——空壳样式因此长出真实观感，
// 目标是让「套用模板」成为一次确定性调用，而不是让模型照着手抄一份样式清单。
//
// 落点规则（与读侧分组口径同源）：
//   - 每个命名样式，凡有同 id 的实测组，就用实测众数并过它自身定义（实测赢过样式壳）；
//   - 正文组（Kind=正文，其 StyleID 即默认段落样式 id）的众数并回默认段落样式，
//     没套任何样式的正文段因此也长成模板正文的样子；
//   - 文档默认值原样并入，作最底层兜底；只有「模板没有默认段落样式」这种反常情况下，
//     才把正文众数并回文档默认值（且仅并字符族，避免首行缩进/行距顺着继承链渗进标题）。

import (
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// ApplyTemplate 把 templateAbs 的实测样式表整批套到 targetAbs 上。
//
// 直接读模板文件本身（不走任何缓存的快照），所以哪怕模板快照是旧版上传的，
// 这一档拿到的也是读侧最新代码测出来的真实观感。
func (e *docxEngine) ApplyTemplate(targetAbs, templateAbs string) (*spi.Report, error) {
	tpl, err := e.ReadStyles(templateAbs)
	if err != nil {
		return nil, err
	}
	// 每个样式 id 对应的直接格式实测组；正文组的 StyleID 记为默认段落样式。
	directByID := make(map[string]spi.DirectSample, len(tpl.Direct))
	bodyID := ""
	for _, d := range tpl.Direct {
		directByID[d.StyleID] = d
		if d.Kind == spi.DirectKindBody {
			bodyID = d.StyleID
		}
	}
	// 命名样式：有对应实测组的，用实测众数并过样式自身定义（实测赢）。
	styles := make([]spi.StyleDef, 0, len(tpl.Styles))
	bodyMatched := false
	for _, st := range tpl.Styles {
		if d, ok := directByID[st.ID]; ok {
			st.Para = spi.OverlayPara(st.Para, d.Para)
			st.Char = spi.OverlayChar(st.Char, d.Char)
			if st.ID == bodyID {
				bodyMatched = true
			}
		}
		styles = append(styles, st)
	}
	// 文档默认值：原样并入，作最底层兜底。正文组的直接格式已经并回默认段落样式，
	// 这里不再重复并段落族，否则首行缩进/行距会顺着继承链渗进标题等本不该缩进的段落。
	dflt := tpl.Defaults
	if !bodyMatched && bodyID != "" {
		// 反常情况：模板没有默认段落样式可并，退而求其次只把字符族（字体）并回文档默认值。
		if d, ok := directByID[bodyID]; ok {
			dflt.Char = spi.OverlayChar(dflt.Char, d.Char)
		}
	}
	req := &spi.TypesetRequest{}
	if !dflt.Char.Empty() || !dflt.Para.Empty() {
		req.Defaults = &dflt
	}
	if len(styles) > 0 {
		req.Styles = styles
	}
	if req.Defaults == nil && len(req.Styles) == 0 {
		return &spi.Report{}, nil
	}
	return e.Type(targetAbs, req)
}
