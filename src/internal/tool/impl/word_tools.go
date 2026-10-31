package impl

// 这一族工具是 wordproc 的对外出口：改 word 的文字与段落结构、改字符与段落格式、改版面。
//
// 与 doc_read / doc_patch 的分工要说清楚：doc_* 管「文档里有什么字」，这一族管
// 「这段字长什么样、排在哪儿」。两族**共用同一套段落锚点**（都走 docproc/ooxml 那份块定义），
// 所以模型拿 doc_read 数出来的 p:7 在 word_format 里指的就是同一段——这条同源是本族
// 存在的前提：两套序号并存时改错段落不会报错，只会静默发生。
//
// 三族都只写 OOXML 真有的属性：不算行、不算页，因此回执里不会出现「共 N 页」这种数。
// Go 侧没有字体度量，任何页数都是猜的，而猜出来的数字印在回执上就会被当成事实。

import (
	"errors"
	"fmt"
	"strings"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/wordproc"
	"github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// WordToolGroup Word 这一族 function calling 的独立分类名（前端按 group 折叠列族）。
//
// 为什么单独一类：三处面板（画布节点的工具白名单、能力页、模型表配置的「可用工具」）都按
// group 分组渲染，和 doc_proc 挤在一格时，想整族勾出 Word 排版能力就得逐枚认名字。
// 归类口径是**写侧只吃 .docx**：doc_write / word_edit / word_format / word_typeset 进这一类；
// doc_read 与 doc_patch 同时服务 xlsx/pptx/pdf，把它们标成「Word」是撒谎，所以留在 doc_proc。
// 分类只管展示，不参与能不能调用——能力分桶只认 skill / mcp（agent/impl/default_agent_capability.go）。
const WordToolGroup = "word_proc"

// wordDocxExts 能被版式操作改写的格式。
//
// 只有 docx：pptx 的段落住在形状里、xlsx 压根没有段落这套结构，而 .doc/.rtf 是旧二进制，
// 纯 Go 侧没有读者，更没有可寻址的 pPr/rPr/sectPr。
var wordDocxExts = []string{"docx"}

// wordAnchorHint 锚点记法。说明与解析必须同源：模型照这句写锚点，写错了整条被跳过，
// 而它看到的是「我按你说的写了」。
const wordAnchorHint = "锚点记法：p:N 指第 N 段（0 起），p:N.r:M 指该段内第 M 个文本 run（0 起）；" +
	"N 与 M 都取自 doc_read 输出的 <!--p:N--> 注释，两族数出来是同一段。"

// wordMergeRunHint 段级锚点的代价，编辑与格式两族共用一句。
const wordMergeRunHint = "段级锚点（不带 .r:）会把整段文字并进第一个 run，段内局部加粗/斜体随之丢失；" +
	"要保住段内格式就用 run 级锚点。"

// ─────────────────────────────────────────────────────────── word_edit

type wordEditTool struct{ *services.BaseTool }

// NewWordEditTool word 结构编辑：换文字、插段落、删段落。
func NewWordEditTool() *wordEditTool {
	return &wordEditTool{BaseTool: services.NewBaseTool("word_edit",
		"改 Word 文档的结构：按锚点替换文字、插入新段落、删除段落，三族合在一趟读写里落盘。"+
			wordAnchorHint+
			"所有锚点都按**本次操作之前**的段落编号计算：一次调用里既插又删时不要把编号往后顺延，"+
			"否则改动会打到隔壁段落上（文件照样能打开，用户只看见「改错了另一段」）。"+
			wordMergeRunHint+
			"只要有一条 old_text 与文档现状不符，整次调用一条都不落地、文件一个字节不改，错误里点名是哪一段。"+
			"只处理 .docx（旧版 .doc 请先另存）；改字号行距用 word_format，改页边距分栏用 word_typeset。",
		false, WordToolGroup,
		services.Schema(services.Obj(
			"path", services.Str("docx 路径（相对工作区）"),
			"texts", services.Arr("换文字，每项 {anchor, old_text, new_text}", services.Obj(
				"anchor", services.Str("p:N 或 p:N.r:M"),
				"old_text", services.Str("该位置当前文字；留空＝不校验，非空则必须逐字相等"),
				"new_text", services.Str("替换后的文字；空串＝清空该处"),
			)),
			"inserts", services.Arr("插新段落，每项 {anchor, before, text, break, para, char}", services.Obj(
				"anchor", services.Str("p:N（带 .r: 的会被跳过：插入只能定位到段落）"),
				"before", services.Bool("true＝插在该段之前，缺省 false＝之后"),
				"text", services.Str("新段落文字。按换行拆成多段（Word 里段内 \\n 不是换段，会黏成一行）"),
				"break", services.Str("段前先来一次换行：line 软回车 / page 分页 / column 分栏").
					Put("enum", jsonx.StrArray([]string{"line", "page", "column"})),
				"para", wordProps(wordParaFields),
				"char", wordProps(wordCharFields),
			)),
			"deletes", services.Arr("删整段，每项 {anchor, old_text}", services.Obj(
				"anchor", services.Str("p:N"),
				"old_text", services.Str("该段当前整段文字；留空＝不校验"),
			)),
		), "path"))}
}

func (t *wordEditTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	req, bad := wordEditRequest(args)
	if len(bad) > 0 {
		return wordParamReject(bad), nil
	}
	abs, rel, err := mediaResolveOutput(ctx, args.Str("path"), wordDocxExts)
	if err != nil {
		return fmt.Sprintf("编辑失败：%s", err), nil
	}
	rep, err := wordproc.Default().Edit(abs, req)
	if err != nil {
		return wordErrText(err), nil
	}
	return wordJSON(rel, rep, "跳过的项按 reason 修正后重发；锚点过期就重新 doc_read 取一次编号与原文。"), nil
}

// wordEditRequest 把 JSON 读成一次结构编辑请求，并点名读不下去的地方。
func wordEditRequest(args jsonx.Object) (*spi.EditRequest, []string) {
	req := &spi.EditRequest{}
	var bad []string
	for i, v := range args.Arr("texts") {
		o := jsonx.ToObject(v)
		anchor := strings.TrimSpace(o.Str("anchor"))
		if anchor == "" {
			bad = append(bad, fmt.Sprintf("第 %d 条 texts 没有 anchor", i+1))
			continue
		}
		if !o.Has("new_text") {
			// 省略与写空串是两回事：省略多半是手滑，而空串是有意的「清空这里」。
			bad = append(bad, fmt.Sprintf("texts %s 缺少 new_text（要清空就显式写空串）", anchor))
			continue
		}
		req.Texts = append(req.Texts, spi.TextEdit{
			Anchor: anchor, OldText: o.Str("old_text"), NewText: o.Str("new_text")})
	}
	for i, v := range args.Arr("inserts") {
		o := jsonx.ToObject(v)
		anchor := strings.TrimSpace(o.Str("anchor"))
		if anchor == "" {
			bad = append(bad, fmt.Sprintf("第 %d 条 inserts 没有 anchor", i+1))
			continue
		}
		if !o.Has("text") && !o.Has("break") {
			bad = append(bad, fmt.Sprintf("inserts %s 既没给 text 也没给 break：插一枚什么都不是的空段不是本意", anchor))
			continue
		}
		ins := spi.ParaInsert{Anchor: anchor, Before: o.Bool("before"),
			Text: o.Str("text"), Break: strings.TrimSpace(o.Str("break"))}
		// 段落与字符两族都是「可整族没意见」：插一段不带格式的正文是常见用法，
		// 此时指针留 nil，实现按零补丁处理，不会去动 rPr/pPr。
		para, why := wordPatch(o.Obj("para"), wordParaFields, "inserts "+anchor+" 的 para", false)
		if why != "" {
			bad = append(bad, why)
			continue
		}
		ch, why := wordPatch(o.Obj("char"), wordCharFields, "inserts "+anchor+" 的 char", false)
		if why != "" {
			bad = append(bad, why)
			continue
		}
		ins.Para, ins.Char = para, ch
		req.Inserts = append(req.Inserts, ins)
	}
	for i, v := range args.Arr("deletes") {
		o := jsonx.ToObject(v)
		anchor := strings.TrimSpace(o.Str("anchor"))
		if anchor == "" {
			bad = append(bad, fmt.Sprintf("第 %d 条 deletes 没有 anchor", i+1))
			continue
		}
		req.Deletes = append(req.Deletes, spi.ParaDelete{Anchor: anchor, OldText: o.Str("old_text")})
	}
	if len(bad) > 0 {
		return nil, bad
	}
	if len(req.Texts) == 0 && len(req.Inserts) == 0 && len(req.Deletes) == 0 {
		return nil, []string{"texts / inserts / deletes 至少要给一项"}
	}
	return req, nil
}

// ─────────────────────────────────────────────────────────── word_format

type wordFormatTool struct{ *services.BaseTool }

// NewWordFormatTool 字符与段落格式。
func NewWordFormatTool() *wordFormatTool {
	return &wordFormatTool{BaseTool: services.NewBaseTool("word_format",
		"改 Word 里字与段的样式：字体、字号、加粗斜体、下划线、颜色、突出底色、上/下标，"+
			"以及对齐、行距、段前后距、缩进、分页与孤行控制。字符与段落两族合在一趟读写里落盘。"+
			wordAnchorHint+
			"字符补丁不带 .r: 时动整段所有 run，带 .r: 只动那个 run；段落补丁可用 through 给闭区间范围。"+
			"每个字段都是「不动 / 设为这个值」两态：没写的字段原样留着，写 false 是明写关掉。"+
			"值只认 OOXML 的记法（两端对齐是 both 不是 justify、高亮只能从固定色表里选），"+
			"不合记法的整条跳过并给出原因，绝不写成一份 Word 判损坏的文件。"+
			"改整篇最便宜的路是 word_typeset 的默认值；逐段刷样式才用本工具。只处理 .docx。",
		false, WordToolGroup,
		services.Schema(services.Obj(
			"path", services.Str("docx 路径（相对工作区）"),
			"chars", services.Arr("字符格式，每项 {anchor, char:{…}}", services.Obj(
				"anchor", services.Str("p:N 或 p:N.r:M"),
				"char", wordProps(wordCharFields),
			)),
			"paras", services.Arr("段落格式，每项 {anchor, through, para:{…}}", services.Obj(
				"anchor", services.Str("起始锚点 p:N"),
				"through", services.Str("范围终点 p:N（闭区间，两端都含）；不给就只动 anchor 那一段"),
				"para", wordProps(wordParaFields),
			)),
		), "path"))}
}

func (t *wordFormatTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	req, bad := wordFormatRequest(args)
	if len(bad) > 0 {
		return wordParamReject(bad), nil
	}
	abs, rel, err := mediaResolveOutput(ctx, args.Str("path"), wordDocxExts)
	if err != nil {
		return fmt.Sprintf("格式改动失败：%s", err), nil
	}
	rep, err := wordproc.Default().Format(abs, req)
	if err != nil {
		return wordErrText(err), nil
	}
	return wordJSON(rel, rep, "被跳过的项按 reason 改记法或换锚点再发；样式表里的可用 id 已写在 reason 里。"), nil
}

func wordFormatRequest(args jsonx.Object) (*spi.FormatRequest, []string) {
	req := &spi.FormatRequest{}
	var bad []string
	for i, v := range args.Arr("chars") {
		o := jsonx.ToObject(v)
		anchor := strings.TrimSpace(o.Str("anchor"))
		if anchor == "" {
			bad = append(bad, fmt.Sprintf("第 %d 条 chars 没有 anchor", i+1))
			continue
		}
		ch, why := wordPatch(o.Obj("char"), wordCharFields, "chars "+anchor+" 的 char", true)
		if why != "" {
			bad = append(bad, why)
			continue
		}
		req.Chars = append(req.Chars, spi.CharEdit{Anchor: anchor, Patch: *ch})
	}
	for i, v := range args.Arr("paras") {
		o := jsonx.ToObject(v)
		anchor := strings.TrimSpace(o.Str("anchor"))
		if anchor == "" {
			bad = append(bad, fmt.Sprintf("第 %d 条 paras 没有 anchor", i+1))
			continue
		}
		para, why := wordPatch(o.Obj("para"), wordParaFields, "paras "+anchor+" 的 para", true)
		if why != "" {
			bad = append(bad, why)
			continue
		}
		req.Paras = append(req.Paras, spi.ParaEdit{
			Anchor: anchor, Through: strings.TrimSpace(o.Str("through")), Patch: *para})
	}
	if len(bad) > 0 {
		return nil, bad
	}
	if len(req.Chars) == 0 && len(req.Paras) == 0 {
		return nil, []string{"chars / paras 至少要给一项"}
	}
	return req, nil
}

// ─────────────────────────────────────────────────────────── word_typeset

type wordTypesetTool struct{ *services.BaseTool }

// NewWordTypesetTool 页面设置、文档默认值与命名样式。
func NewWordTypesetTool() *wordTypesetTool {
	return &wordTypesetTool{BaseTool: services.NewBaseTool("word_typeset",
		"排 Word 的版：一节的页面设置（纸张、四边距、装订线、页眉页脚距离、分栏、文档网格、"+
			"节起始、页码格式、整页垂直对齐、首页不同）、文档默认值与命名样式。"+
			"三族同趟落盘：「按公文格式排」这类一句话就是页边距 + 默认字号 + 标题样式，"+
			"分三趟就是三次装载，第一趟插了段落之后第二趟的节序号就整体错位。"+
			"section 是节序号：-1 或不给＝最后一节（普通文档就一节），其余从 0 计，与段落锚点同口径。"+
			"默认值是「一次改整篇」那条路：没写段落格式的段全跟着动；命名样式必须显式给 id，"+
			"不存在就新建、已存在就原地改（原地换段落/字符族会被拒，那会让全篇引用它的段落失效）。"+
			"只写 OOXML 真有的属性，不算行、不算页，所以回执里没有「共 N 页」。只处理 .docx。",
		false, WordToolGroup,
		services.Schema(services.Obj(
			"path", services.Str("docx 路径（相对工作区）"),
			"section", services.Num("要改的节序号：-1 或不给＝最后一节；0 起计"),
			"page", wordProps(wordPageFields),
			"default_char", wordProps(wordCharFields),
			"default_para", wordProps(wordParaFields),
			"styles", services.Arr("命名样式，每项 {id, name, type, based_on, next, para, char}", services.Obj(
				"id", services.Str("样式 id（段落用 style_id 引用它）"),
				"name", services.Str("样式显示名（Word 样式窗格里那行字）"),
				"type", services.Str("样式族，缺省 paragraph").Put("enum", jsonx.StrArray([]string{"paragraph", "character"})),
				"based_on", services.Str("继承自哪条样式 id；不给＝挂在文档默认值上"),
				"next", services.Str("回车后落到哪条样式 id"),
				"para", wordProps(wordParaFields),
				"char", wordProps(wordCharFields),
			)),
		), "path"))}
}

func (t *wordTypesetTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	req, bad := wordTypesetRequest(args)
	if len(bad) > 0 {
		return wordParamReject(bad), nil
	}
	abs, rel, err := mediaResolveOutput(ctx, args.Str("path"), wordDocxExts)
	if err != nil {
		return fmt.Sprintf("排版失败：%s", err), nil
	}
	rep, err := wordproc.Default().Type(abs, req)
	if err != nil {
		return wordErrText(err), nil
	}
	return wordJSON(rel, rep, "被跳过的项按 reason 修正；节序号越界就先数一次节（每节的 sectPr 各自一份）。"), nil
}

func wordTypesetRequest(args jsonx.Object) (*spi.TypesetRequest, []string) {
	req := &spi.TypesetRequest{Section: -1}
	var bad []string
	if args.Has("section") {
		req.Section = args.Int("section")
	}
	page, why := wordPatch(args.Obj("page"), wordPageFields, "page", false)
	if why != "" {
		bad = append(bad, why)
	}
	req.Page = page
	dchar, why := wordPatch(args.Obj("default_char"), wordCharFields, "default_char", false)
	if why != "" {
		bad = append(bad, why)
	}
	dpara, why := wordPatch(args.Obj("default_para"), wordParaFields, "default_para", false)
	if why != "" {
		bad = append(bad, why)
	}
	if dchar != nil || dpara != nil {
		// 两族各自可缺省，但只要带上这枚指针，实现就去装载并重写 styles.xml。
		// 两族都没意见时必须留 nil，否则产出一份「时间戳变了、内容没变」的文件。
		req.Defaults = &spi.DefaultsPatch{Char: wordDeref(dchar), Para: wordDeref(dpara)}
	}
	for _, v := range args.Arr("styles") {
		st, why := wordStyleDef(jsonx.ToObject(v))
		if why != "" {
			bad = append(bad, why)
			continue
		}
		req.Styles = append(req.Styles, st)
	}
	if len(bad) > 0 {
		return nil, bad
	}
	if req.Page == nil && req.Defaults == nil && len(req.Styles) == 0 {
		return nil, []string{"page / default_char / default_para / styles 至少要给一族的至少一个字段"}
	}
	return req, nil
}

// ─────────────────────────────────────────────────────────── word_apply_template

type wordApplyTemplateTool struct{ *services.BaseTool }

// NewWordApplyTemplateTool 把一份模板文档的样式整批套到另一份已生成的 .docx 上。
func NewWordApplyTemplateTool() *wordApplyTemplateTool {
	return &wordApplyTemplateTool{BaseTool: services.NewBaseTool("word_apply_template",
		"把一份模板文档的样式（文档默认值 + 命名样式，含读侧从正文直接格式实测出来的真实观感）"+
			"整批套到另一份已经生成内容的 .docx 上，让交付件的版式与模板纸面一致。"+
			"生成内容之后、交付之前调一次即可，不需要照着手抄样式清单——这一档直接读模板文件、"+
			"把它的实测样式表套上去，空壳命名样式也会长出真实观感。"+
			"template 是模板 .docx 路径（相对工作区），target 是要套用样式的已生成 .docx 路径（相对工作区）。"+
			"只处理 .docx。",
		false, WordToolGroup,
		services.Schema(services.Obj(
			"template", services.Str("模板 .docx 路径（相对工作区）；它的样式表会被整批套到 target 上"),
			"target", services.Str("已经生成内容的 .docx 路径（相对工作区）；这一份的版式会被改成与模板一致"),
		), "template"))}
}

func (t *wordApplyTemplateTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	tplAbs, _, err := mediaResolveOutput(ctx, args.Str("template"), wordDocxExts)
	if err != nil {
		return fmt.Sprintf("套用模板失败：%s", err), nil
	}
	tgtAbs, tgtRel, err := mediaResolveOutput(ctx, args.Str("target"), wordDocxExts)
	if err != nil {
		return fmt.Sprintf("套用模板失败：%s", err), nil
	}
	rep, err := wordproc.Default().ApplyTemplate(tgtAbs, tplAbs)
	if err != nil {
		return wordErrText(err), nil
	}
	return wordJSON(tgtRel, rep, "套用后若个别段落仍带着自己手写过的直接格式（例如模型单独加过的加粗/字号/项目符号），"+
		"那些会盖过套用的样式；要让整篇统一，先把这些手写格式清掉再套一次。"), nil
}

func wordDeref[T any](p *T) T {
	var z T
	if p == nil {
		return z
	}
	return *p
}

// wordStyleDef 读一条命名样式。id 是硬要求：改样式是「一次改整篇」，
// 没有 id 就不知道改哪条，而「作用于所有段落」这种写法在文件层没有对应物。
func wordStyleDef(o jsonx.Object) (spi.StyleDef, string) {
	var st spi.StyleDef
	st.ID = strings.TrimSpace(o.Str("id"))
	if st.ID == "" {
		return st, "有一条样式没给 id（样式必须显式给 id，不接受「作用于所有段落」这种写法）"
	}
	st.Name = o.Str("name")
	st.BasedOn = o.Str("based_on")
	st.Next = o.Str("next")
	// 段落样式是缺省那一档：一条只写了 para 字段的样式意图就是段落样式，
	// 而字符样式必须明说 type=character，否则它会以段落族的记法落地（w:type 写错无法原地改）。
	st.IsPara = o.Str("type") != "character"
	var left []string
	for _, k := range o.Keys() {
		switch k {
		case "id", "name", "based_on", "next", "type":
		case "para":
			left = append(left, wordApply(o.Obj(k), wordParaFields, &st.Para)...)
		case "char":
			left = append(left, wordApply(o.Obj(k), wordCharFields, &st.Char)...)
		default:
			left = append(left, k)
		}
	}
	if len(left) > 0 {
		return st, fmt.Sprintf("样式 %s 里没有这些字段：%s。可写的字段：%s、%s",
			st.ID, strings.Join(left, "、"),
			wordFieldKeys(wordParaFields), wordFieldKeys(wordCharFields))
	}
	if st.Para.Empty() && st.Char.Empty() {
		return st, fmt.Sprintf("样式 %s 一个格式字段都没给（para 与 char 两族都是空的）", st.ID)
	}
	return st, ""
}

// ─────────────────────────────────────────────────────────── 共用的回执与话术

// wordParamReject 参数读不下去时的答复：一个字都没改，这一点必须说在前面。
func wordParamReject(bad []string) string {
	return "参数有误，未做任何修改：" + strings.Join(bad, "；")
}

// wordJSON 逐条判决的产出。applied/skipped 的口径与 doc_patch 同形。
func wordJSON(rel string, rep *spi.Report, hint string) string {
	applied := append([]string{}, rep.Applied...)
	skipped := make([]map[string]string, 0, len(rep.Skipped))
	for _, s := range rep.Skipped {
		skipped = append(skipped, map[string]string{"anchor": s.Anchor, "reason": s.Reason})
	}
	return jsonResult(map[string]any{
		"path":     rel,
		"applied":  applied,
		"skipped":  skipped,
		"warnings": rep.Warnings,
		"notes":    rep.Notes,
		// untouched 是给模型的那句「这份文件一个字节都没变」：
		// 一条都没落地时实现不会重写文件，连修改时间都不动，所以这不是安慰话。
		"file_untouched": len(applied) == 0,
		"hint":           hint,
	})
}

// wordErrText 把哨兵错误翻成下一步能做的动作。
//
// 「锚点过期」「这格式压根没读者」「这份文档没有节」三族解法不同：重读一次、换格式、
// 换一份带节的文档。混成一句「操作失败」，模型就只能重试同一件做不到的事。
func wordErrText(err error) string {
	switch {
	case errors.Is(err, spi.ErrTargetStale):
		return fmt.Sprintf("未做任何修改：%s\n整次调用在落地之前就停了，文件一个字节没动。"+
			"请重新 doc_read 取一次最新段落序号与原文，再发这一条。", err.Error())
	case errors.Is(err, spi.ErrUnsupportedExt):
		return fmt.Sprintf("操作失败：%s\n本族只处理 .docx；旧版 .doc/.rtf 请先另存为 .docx。", err.Error())
	case errors.Is(err, spi.ErrNoSection):
		return fmt.Sprintf("排版失败：%s\n页面设置没有落脚的地方；这类文档要先补一节（doc_write 新建的文档自带一节）。", err.Error())
	case errors.Is(err, spi.ErrNothingToApply):
		return fmt.Sprintf("操作失败：%s\n至少要给出一个要改的字段。", err.Error())
	default:
		return fmt.Sprintf("操作失败：%s", strings.TrimSpace(err.Error()))
	}
}
