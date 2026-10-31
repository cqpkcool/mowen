package impl

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/docproc"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/wordfix"
)

// 这一族工具是 docproc 的对外出口：读取结构化 Markdown、按锚点定点改写、由 Markdown 新建 docx。
//
// 与 media_doc.go 的 doc_extract_text 的分工要说清楚：那个是**扁平纯文本**（聊天附件、
// 无锚点、只供阅读），这三个带**锚点与回写**。两条链共用同一个 docproc 注册表，
// 所以「docx 里有什么」在两侧永远是一个答案，不会一处能改、另一处读不到。

// docPatchableExts 能被定点改写的格式。PDF 不在内：它是排版结果，没有可寻址的段落，
// 试着改只会产出一份看着对、实际损坏的文件。
// Excel 五形同批在列：改写走的是自家那套字节级 zip splice（只换 sharedStrings 里那段文字），
// 不是 excelize 的整包重写，所以宏与模板自带的 vbaProject.bin 照原样带着走——
// 收下 .xlsm 的代价不是「改得粗糙」，而是「顺手把宏丢了」，那条路在这里不走。
var docPatchableExts = []string{"docx", "xlsx", "xlsm", "xlt", "xltm", "xlam", "pptx"}

// docWriteExts 能被新建的格式。xlsx/pptx 明确出局：整表重写会掉公式、合并单元格与条件格式，
// 而新建一份能开的演示文稿要母版/版式/主题底包，本机没有 PowerPoint 可验收。
var docWriteExts = []string{"docx"}

// docAnchorHint 各格式的锚点记法。描述与实现必须同源：
// 模型照描述写锚点，写错了整条改写被跳过，而它看到的是「我按你说的写了」。
const docAnchorHint = "锚点记法：docx 用 p:N 或 p:N.r:M（段落序号，0 起；r 是该段内第几个文本 run）；" +
	"pptx 用 s:N.p:M 或 s:N.p:M.r:K（张号与段号都 1 起，与幻灯片界面一致；K 从 0 起）；" +
	"xlsx 直接用单元格坐标 B3，跨表写 Sheet1!B3。" +
	"N 与 M 都取自 doc_read 输出的 <!--…--> 注释。"

const docRunLevelHint = "段级锚点（不带 .r:）会把整段文本合并进第一个 run，段内局部加粗/斜体随之丢失；" +
	"要保住段内格式就用 run 级锚点。"

// ─────────────────────────────────────────────────────────── doc_read

type docReadTool struct{ *services.BaseTool }

// NewDocReadTool 文档 → 结构化 Markdown（带锚点，供定点改写）。
func NewDocReadTool() *docReadTool {
	return &docReadTool{BaseTool: services.NewBaseTool("doc_read",
		"把 word/excel/ppt/doc 读成结构化 Markdown：保留标题层级、列表编号、表格网格与幻灯片分节，"+
			"每块前缀一枚 <!--锚点--> 注释，锚点就是 doc_patch 的定位键（with_anchors=false 可去掉）。"+
			"旧版 Word 二进制 .doc 也能读（只读正文：页眉页脚、脚注正文与图不在其内，读到了什么缺什么会写进 warnings），"+
			"但它不能被 doc_patch 改写、也不能由 doc_write 新建——要改就另存为 .docx。.ppt/.xls 不支持。"+
			"PDF 不在本工具范围内：PDF 的结构化转换由 pdf_to_markdown 工具（大模型按需转写）完成，请用它读取 PDF。",
		true, "doc_proc",
		services.Schema(services.Obj(
			"path", services.Str("文档路径（docx/pptx/xlsx 与 xlsm/xlt/xltm/xlam/doc；PDF 请用 pdf_to_markdown 工具读取）"),
			"with_anchors", services.Bool("是否为每个块输出锚点注释，默认 true；只要纯阅读文本时传 false"),
			"max_blocks", services.Num("最多输出多少个块/行/页，0 或不传＝不限；超出会在 warnings 里说明从哪截断"),
		), "path"))}
}

func (t *docReadTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	// PDF 不走 doc_read：它的结构化转换由 pdf_to_markdown 工具（大模型按 5 页一段转写）按需完成，
	// doc_read 的锚点定点改写对 PDF 不适用（PDF 是排版结果，没有可寻址段落）。
	// 先按扩展名拦，避免在 mediaResolveInput 里把上传附件目录里那份 PDF 当成工作区文件去找、
	// 报出「找不到路径」这种与「不支持」无关的错，把模型引向 pdf_to_markdown。
	if strings.EqualFold(filepath.Ext(args.Str("path")), ".pdf") {
		// 这句话只说「用 pdf_to_markdown」会把模型推进死路：附件上传的 PDF 正文**已经**在它的
		// 上下文里（<file_contents> 块），而那枚工具在按能力收窄的节点上常常没被勾选
		// ——2026-10-22 用户那份简历就是停在这里：模型调 doc_read 被拒、被告知去找 pdf_to_markdown、
		// 列表里没有，于是回一句「我无法读取这份 PDF」，而正文其实就在它自己收到的那条消息里。
		return "doc_read 不支持读取 PDF。" +
			"用户随消息上传的 PDF，正文已内联在本轮用户消息的 <file_contents> 块里，直接基于那段正文继续，不需要任何读取工具；" +
			"工作目录里的 PDF 用 pdf_to_markdown 转成 Markdown（本节点没有这枚工具时照实说读不到，不要凭文件名猜内容）。", nil
	}
	inAbs, inRel, err := mediaResolveInput(ctx, args.Str("path"))
	if err != nil {
		return fmt.Sprintf("读取失败：%s", err), nil
	}
	res, err := docproc.Default().Read(inAbs, dpi.ReadOptions{
		MaxBlocks: args.Int("max_blocks"),
		Anchors:   args.BoolOr("with_anchors", true),
	})
	if err != nil {
		return fmt.Sprintf("读取失败：%s", docFriendly(err)), nil
	}
	return jsonResult(map[string]any{
		"path":    inRel,
		"engine":  res.Engine,
		"format":  res.Meta.Format,
		"blocks":  res.Meta.Blocks,
		"pages":   res.Meta.Pages,
		"slides":  res.Meta.Slides,
		"sheets":  res.Meta.Sheets,
		"anchors": args.BoolOr("with_anchors", true),
		// warnings 必须原样递出去：扫描件没有文字层、表格文字改不到、锚点可能错位——
		// 这几条都是「模型接着往下做会不会做错」的判断依据，藏起来就等于让它猜。
		"warnings": res.Meta.Warnings,
		"markdown": res.Markdown,
	}), nil
}

// ─────────────────────────────────────────────────────────── doc_patch

type docPatchTool struct{ *services.BaseTool }

// NewDocPatchTool 按锚点定点改写文档文字（保版式）。
func NewDocPatchTool() *docPatchTool {
	return &docPatchTool{BaseTool: services.NewBaseTool("doc_patch",
		"定点改写 word/excel/ppt：只替换锚点命中的文字，其余字节与版式一个都不动（不改样式表、不动图片与公式）。"+
			"先 doc_read(with_anchors=true) 拿锚点，再逐条给 edits。"+
			docAnchorHint+" "+docRunLevelHint+
			"锚点在当前文档里不存在或文字与 old_text 不符时该条被跳过并说明原因；old_text 填读到的原文是最稳的防错位手段。"+
			"PDF 不能改写；xlsx 的公式单元格会被拒（改了显示值就等于把公式丢了）。",
		false, "doc_proc",
		services.Schema(services.Obj(
			"path", services.Str("文档路径（docx/pptx/xlsx 与 xlsm/xlt/xltm/xlam）"),
			"edits", services.Arr("改写项数组，每项 {anchor, old_text, new_text}", services.Obj(
				"anchor", services.Str("锚点，取自 doc_read 的注释"),
				"old_text", services.Str("该位置当前文字（强烈建议给）；与文档不符则跳过"),
				"new_text", services.Str("替换后的文字；空串表示清空该块"),
			)),
		), "path", "edits"))}
}

func (t *docPatchTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	rawPath := strings.TrimSpace(args.Str("path"))
	if rawPath == "" {
		return "改写失败：path 参数不能为空", nil
	}
	edits, why := docEdits(args)
	if why != "" {
		return fmt.Sprintf("改写失败：%s", why), nil
	}
	// 写路径单独解析：改写会落盘，必须过沙箱与扩展名两道闸。
	// 用读的那条 Resolve 也能拿到绝对路径，但越界写就发生在这里——一旦放过就晚了。
	inAbs, inRel, err := mediaResolveOutput(ctx, rawPath, docPatchableExts)
	if err != nil {
		return fmt.Sprintf("改写失败：%s", err), nil
	}
	rep, err := docproc.Default().Patch(inAbs, edits)
	if err != nil {
		return docPatchErrText(err), nil
	}
	applied := make([]string, 0, len(rep.Applied))
	for _, a := range rep.Applied {
		applied = append(applied, a)
	}
	skipped := make([]map[string]string, 0, len(rep.Skipped))
	for _, s := range rep.Skipped {
		skipped = append(skipped, map[string]string{"anchor": s.Anchor, "reason": s.Reason})
	}
	return jsonResult(map[string]any{
		"path":          inRel,
		"applied":       applied,
		"skipped":       skipped,
		"changed_count": len(rep.Applied),
		// untouched 是给模型的那句「这份文件一个字节都没变」：
		// 一条都没落地时实现不会重写文件，修改时间都不动，所以这不是安慰话。
		"file_untouched": len(rep.Applied) == 0,
		"hint":           "跳过项请按 reason 修正后重发；若锚点已过期，重新 doc_read 取一次锚点。",
	}), nil
}

// docEdits 解析改写清单。缺 new_text 键与空锚点都要当场说清楚，
// 而不是默默少改几块——用户看到的是「改了一部分」，而报告里数着全部。
func docEdits(args jsonx.Object) ([]dpi.Edit, string) {
	items := args.Arr("edits")
	if len(items) == 0 {
		return nil, "edits 不能为空：至少给一条 {anchor, new_text}"
	}
	out := make([]dpi.Edit, 0, len(items))
	for i, v := range items {
		o := jsonx.ToObject(v)
		anchor := strings.TrimSpace(o.Str("anchor"))
		if anchor == "" {
			return nil, fmt.Sprintf("第 %d 条改写项没有 anchor", i+1)
		}
		if !o.Has("new_text") {
			// 省略与写空串是两回事：省略多半是手滑，而空串是有意的「清空这块」。
			return nil, fmt.Sprintf("改写项 %s 缺少 new_text（要清空就显式写空串）", anchor)
		}
		out = append(out, dpi.Edit{Anchor: anchor, OldText: o.Str("old_text"), NewText: o.Str("new_text")})
	}
	return out, ""
}

// docPatchErrText 把哨兵错误翻成下一步能做的动作。
//
// 过期（文档被并发改过）与「压根不支持这档操作」必须分头说：前者是重读一次锚点，
// 后者是换格式或换工具，混成一句「改写入失败」模型就只能重试同一件做不到的事。
func docPatchErrText(err error) string {
	switch {
	case errors.Is(err, dpi.ErrAnchorStale):
		return fmt.Sprintf("未做任何修改：%s\n锚点位置的文字与 old_text 不一致（文档可能在别处被改过）。"+
			"请重新 doc_read 拿最新锚点与原文再发改写。", err.Error())
	case errors.Is(err, dpi.ErrUnsupportedCap):
		return fmt.Sprintf("改写失败：%s", err.Error())
	case errors.Is(err, dpi.ErrAnchorNotFound):
		return fmt.Sprintf("改写失败：%s", err.Error())
	default:
		return fmt.Sprintf("改写失败：%s", docFriendly(err))
	}
}

// ─────────────────────────────────────────────────────────── doc_write

type docWriteTool struct{ *services.BaseTool }

// NewDocWriteTool Markdown → 新建文档。
func NewDocWriteTool() *docWriteTool {
	return &docWriteTool{BaseTool: services.NewBaseTool("doc_write",
		"由 Markdown 新建一份 Word 文档（.docx）：标题层级、列表、表格、粗斜体与链接都会转成对应样式，"+
			"单独占一行的 [TOC] 会落成一枚 Word 真目录域（页码由 Word 刷新时填，本层不排版面也不猜页码）。"+
			"新建只支持 .docx：xlsx 整表重写会掉公式与条件格式，pptx 新建需要母版/版式底包且本机无法用 PowerPoint 验收，"+
			"两者一律明说不做，而不是产出一份「只有我们能读」的文件。"+
			"要改已有文档请用 doc_patch，不要用本工具整篇覆盖。",
		false, WordToolGroup,
		services.Schema(services.Obj(
			"path", services.Str("新文档路径，扩展名必须是 docx"),
			"markdown", services.Str("文档内容（Markdown）；单独占一行的 [TOC] 会落成 Word 真目录域（页码交给 Word 刷新时填）；"+
				"文中 <!--锚点--> 注释会被剥掉，不会留在用户看得见的正文里"),
			"title", services.Str("文档标题（写进属性，可省略）"),
		), "path", "markdown"))}
}

func (t *docWriteTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	outAbs, outRel, err := mediaResolveOutput(ctx, args.Str("path"), docWriteExts)
	if err != nil {
		return fmt.Sprintf("生成失败：%s", err), nil
	}
	md := args.Str("markdown")
	if strings.TrimSpace(md) == "" {
		return "生成失败：markdown 参数不能为空", nil
	}
	// 锚点注释必须先剥：写出去就进了用户打开就看见的正文，而它对我们只对 doc_patch 有意义。
	if err := docproc.Default().Write(dpi.StripAnchors(md), outAbs, dpi.WriteOptions{Title: args.Str("title")}); err != nil {
		return fmt.Sprintf("生成失败：%s", docFriendly(err)), nil
	}
	// 写完这一下是本仓唯一会产出「脏域」的地方（[TOC] 那一路），所以收尾也挂在这里：
	// 用本机 Word 静默刷新一次域再存回，交付件打开时就不会被问「是否更新这些域」。
	// 收尾是**尽力而为**：没装 Word、文件被占用、超时都只写日志，原文件一个字节没动，
	// 用户打开时照旧点一次「是」就有目录——这条降级路径比一份半成品重要得多。
	if oc := wordfix.Finish(outAbs); oc.Err != nil {
		common.LogOf("DocWrite").Warnf("%s 收尾未生效（原文件未改动）：%v", outAbs, oc.Err)
	} else if oc.Applied {
		common.LogOf("DocWrite").Infof("%s %s", outAbs, oc.Note)
	}
	return jsonResult(map[string]any{"path": outRel, "format": "docx", "written": true}), nil
}

// docFriendly 把底层错误里对用户没用的部分去掉，保留「下一步做什么」的线索。
func docFriendly(err error) string {
	msg := strings.TrimSpace(err.Error())
	msg = strings.TrimPrefix(msg, "docproc: ")
	return msg
}
