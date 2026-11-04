package handler

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/docproc"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/sheetproc"
	"github.com/mowen/mowen-go/src/internal/slideproc"
	"github.com/mowen/mowen-go/src/internal/tool/impl"
	"github.com/mowen/mowen-go/src/internal/web/services"
	"github.com/mowen/mowen-go/src/internal/wordproc"
	wspi "github.com/mowen/mowen-go/src/internal/wordproc/spi"
)

// 文档预览：docx/xlsx/pptx 用纯 Go 读成结构化 Markdown（前端既有 md() 渲染），
// PDF 原样流式返回（浏览器侧 PDF.js 画页面）。路径解析复用 FileHandler 的沙箱（fileCtxFor），
// 越权在 HTTP 层映射为 400。
//
// 这一族以前是「起一个外部转换器把文档转成 PDF 再渲染」，于是看一眼 word 里写了什么
// 变成整台服务端的外部程序前置条件（装没装、路径在哪、单实例画像锁、超时、转换产物落盘）。
// 现在复用的是工具层 doc_read 那同一个注册表（docproc.Default()），进程内调用、零前置条件。
//
// 代价说清楚：读侧能覆盖的是 OOXML 新格式，加一份 Word 97-2003 的 .doc（docproc/docbin 只读正文）。
// 旧二进制 .ppt/.xls、OpenDocument .odt/.ods/.odp 与 .rtf 一律没有读者，
// 现在明确回 400 说不支持，而不是等一次必然失败的转换再报内部错误。
// .doc 读得出正文，读不出页眉页脚、图片与注的正文——那几条由引擎写进 warnings，前端原样画出来。
//
// 读侧的注册表并存是有意的：docproc 管「写了什么字」（三种格式共用的 Markdown），
// 版式那一格管「长什么样」——三个读者按扩展名分（见下面 layoutReaders 那一条）：
// wordproc 排 docx 的页，sheetproc 画 xlsx 的网格，slideproc 画 pptx 的画布。
// 把版式塞进 docproc 会让它内部三台机器各挂四档「不支持」；把三个读者塞进 wordproc
// 又得为 xlsx/pptx 各造一台永远回「不支持」的 Edit/Format/Type/Measure。两边都是同一件事。

// docPreviewMaxBlocks 单次预览的块数上限（xlsx 按行计、pptx 按段计、pdf 按页计）。
// 超限由 docproc 在 warnings 里记「自哪一块起未输出」，前端原样画出来。
// 没有这道闸，一份千页 word 会把整篇 Markdown 塞进一次同步渲染。
const docPreviewMaxBlocks = 3000

// filesPdf PDF 直传端点：GET /:id/files/pdf?path=<相对工作区路径>。
// 只做「是 PDF 就原样吐字节」；非 PDF 回 400 并指一条能用的路——转换已经不在这儿了。
func (h *FileHandler) filesPdf(c *services.Ctx) error {
	abs, rel, info := h.docTarget(c)
	if strings.ToLower(strings.TrimPrefix(filepath.Ext(abs), ".")) != "pdf" {
		panic(common.ErrBadRequest("本端点只输出 PDF 原文件，Office 文档请走 files/doc: " + rel))
	}
	if info.Size() > maxRawFileBytes {
		panic(common.ErrBadRequest("PDF 过大，不支持预览（上限 30MB）: " + rel))
	}
	content, rerr := os.ReadFile(abs)
	if rerr != nil {
		rethrow(rerr, "读取文件失败")
	}
	c.W.Header().Set("Cache-Control", "no-store")
	c.Write(200, "application/pdf", content)
	return nil
}

// filesDoc 文档 → Markdown 端点：GET /:id/files/doc?path=<相对工作区路径>。
// 这条链没有任何外部程序可缺，所以「转换程序没装」那一族错误也一起退场了。
func (h *FileHandler) filesDoc(c *services.Ctx) error {
	abs, rel, info := h.docTarget(c)
	if info.Size() > maxFileReadBytes {
		panic(common.ErrBadRequest("文档过大，不支持预览（上限 8MB）: " + rel))
	}
	// 支不支持交给注册表判：这一把闸和 doc_read 用的是同一个 Pick。
	// 在这儿再抄一份扩展名清单，就多一次「工具能读而预览说不支持」的分叉机会。
	if _, err := docproc.Default().Pick(dpi.CapRead, dpi.ExtOf(abs)); err != nil {
		panic(common.ErrBadRequest(err.Error() + ": " + rel))
	}
	res, rerr := docproc.Default().Read(abs, dpi.ReadOptions{MaxBlocks: docPreviewMaxBlocks})
	if rerr != nil {
		panic(common.ErrInternal("文档解析失败: "+rerr.Error(), rerr))
	}
	data := jsonx.NewObject()
	data.Put("path", rel)
	// Anchors 不给（默认 false）⇒ 产出里没有 <!--p:12--> 这类锚点注释。
	// 预览不需要定位键，而注释留在正文里会被 md() 当 HTML 原样吐到用户眼前。
	data.Put("markdown", res.Markdown)
	data.Put("engine", res.Engine)
	data.Put("format", res.Meta.Format)
	data.Put("blocks", res.Meta.Blocks)
	data.Put("slides", res.Meta.Slides)
	data.Put("sheets", res.Meta.Sheets)
	// warnings 必须原样递出去，与 doc_read 同口径：样式无法识别、表格文字改不到、
	// 纯图片页没有文字层——收起来就等于让前端替用户猜。
	data.Put("warnings", res.Meta.Warnings)
	c.Ok(data)
	return nil
}

// layoutReaders 版式那格的三个读者：一个扩展名归一个包画，路由只在这张表上做一次。
//
// 为什么是一张表而不是三个 if：这张表同时供两处——分发，和「这个格式没有版式读数」那句拒绝语。
// 抄两份的代价是点开出 400 却说不出为什么，而后端明明有另外两个读者能画它。
//
// docx 那一条问 wordproc 自己（Supported 走注册表），不在这里写死 `.docx`：旧版 .doc
// 在 docproc 那边能读正文、在这一格没有读者，那把闸只有 wordproc 说得清。
//
// family 那一列是「这一位读者实际吃哪几枚扩展名」，只有拒绝语用它：Excel 那位吃两路共六形
// （OOXML 五形 + 旧版二进制的 .xls），清单由 sheetproc 自己报（Family() 与 LegacyFamily()），
// 在这一格再抄一遍字面就开了第二个出处——
// 抄错的形状是页面上说「只画 .xlsx」，而 .xlsm 其实点开就画得出。空＝就按 kind 那一枚。
//
// 两路都要列：只报 Family() 的那五形，手里那份 .xls 收到一句「没有版式读数」，
// 而它现在恰恰有读者（sheetproc 自己写的那一路 BIFF8）。
var layoutReaders = []struct {
	kind   string
	family []string
	owns   func(string) bool
}{
	{"docx", nil, func(p string) bool { return wordproc.Default().Supported(p) == nil }},
	{"xlsx", append(sheetproc.Family(), sheetproc.LegacyFamily()...), sheetproc.OwnsOOXML},
	{"pptx", nil, slideproc.Owns},
}

// layoutKind 这份文件归哪个读者画；没有读者回空串。
func layoutKind(abs string) string {
	for _, r := range layoutReaders {
		if r.owns(abs) {
			return r.kind
		}
	}
	return ""
}

// filesDocLayout 版式 HTML 端点：GET /:id/files/doc-layout?path=<相对工作区路径>。
//
// 这条是给预览页那枚「版式」用的：Markdown 天生表达不了字号、字体、边距、对齐与行距，
// 而 word_edit / word_format / word_typeset 改的正是这些属性——只给 Markdown，
// 用户改完看不见自己改了什么。xlsx 与 pptx 同一条理由：网格的列宽/合并/冻结、
// 幻灯片的绝对定位与主题色，Markdown 里一个都表达不出来。
//
// 为什么单独一个端点、不并进 files/doc：版式读数要把文档再解析一遍（读侧的第二趟），
// 而绝大多数点开是来看文字的。并进去等于让每次预览都付两趟解析的代价，
// 换来的是没人看的那一半响应体。
//
// 三条分支共用响应里那八个键（kind / path / html / warnings + 下面那四枚写侧可用态），
// 各自的结构字段只在自己那一条上出现：sheets 只在 xlsx、slides 只在 pptx、
// paraStyles/pages 只在 docx。前端按 kind 选渲染器，不去猜字段缺了什么。
//
// 那四枚写侧可用态（canUndo / canRedo / canPatch / canStyle）为什么三条分支都要给：
// 快照是整个文件的字节，与哪种格式无关——xlsx 改一格同样撤得回来，只在 docx 那一条上回的话，
// 另两形改完那两枚钮会一直灰着，而退路其实就在盘上。
// 而「这一份能不能改」要**按文件判而不是按形判**：Excel 这一形里旧版二进制的 .xls 没有定点改写引擎
// （docproc 那格只有 OOXML 五形），且它在这条版式（layout）路由上没有读者——改走 sheetproc 自己的
// BIFF8 网格，不进办公窗这枚分支；所以 .xls 在这一格里回一个干净的 400，而不是假装有网格。
// 前端自己去抄那张扩展名清单就是第二把尺子，抄错的形状是「输入框能打字，发出去回 400」。
func (h *FileHandler) filesDocLayout(c *services.Ctx) error {
	abs, rel, info := h.docTarget(c)
	if info.Size() > maxFileReadBytes {
		panic(common.ErrBadRequest("文档过大，不支持版式预览（上限 8MB）: " + rel))
	}
	switch layoutKind(abs) {
	case "xlsx":
		h.layoutGrid(c, abs, rel)
		return nil
	case "pptx":
		h.layoutDeck(c, abs, rel)
		return nil
	case "":
		// 拒绝语把清单全列出来，而不是只说「不支持」：用户要的是「换成哪种格式能看」。
		// 列的是各读者自报的 family，不是 kind——Excel 那五形只报 .xlsx 会让人把手里那份
		// .xlsm 另存一遍，而它本来就能直接看。
		var exts []string
		for _, r := range layoutReaders {
			list := r.family
			if len(list) == 0 {
				list = []string{r.kind}
			}
			for _, e := range list {
				exts = append(exts, "."+e)
			}
		}
		panic(common.ErrBadRequest("."+strings.TrimPrefix(filepath.Ext(abs), ".")+
			" 没有版式读数（这一格只画 " + strings.Join(exts, " / ") + "）: " + rel))
	}

	// ──── docx ────
	// MaxParagraphs 留 0＝用 spi.DefaultRenderMax（800 段）。上限的判决与「从哪一段起没画」
	// 都由实现记在 Warnings 里，下面原样递出去——这里再抄一个数就成了第二把尺子。
	got, rerr := wordproc.Default().RenderHTML(abs, wspi.RenderOptions{})
	if rerr != nil {
		panic(common.ErrBadRequest("版式预览不可用: "+rerr.Error()+" : "+rel))
	}
	data := h.layoutEnvelope("docx", abs, rel, got.HTML, got.Warnings)
	data.Put("blocks", got.Blocks)
	data.Put("sections", got.Sections)
	// 每节的版面读数：办公窗「布局」那一页的每枚下拉/每个开关都要先指着文件里真正写着的那一档。
	// 键名与写侧 PagePatch 逐字相同（见 appendPageSetups 那段理由），读回来的数能原样发回去。
	data.Put("pages", appendPageSetups(nil, got.Pages))
	// 文档默认值那一格：办公窗「设计」那一页的每一枚控件要先指着 styles.xml 里真写了的那一档。
	// 与 pages 同一个来源、同一个理由（见 appendDefaults），且同样只递写了的那些。
	data.Put("defaults", appendDefaults(got.Defaults))
	// 本文档的段落样式清单：预览页那枚「段落样式」下拉的选项。中文模板里 id 是 a3/1 这种
	// 代号，用户在 Word 里看到的名字住在 w:name 里，所以名字必须由读数一起递出来——
	// 前端自己去解 styles.xml 就成了第二把尺子。
	data.Put("paraStyles", appendStyles(nil, got.ParaStyles))
	// 两条历史快照与那条定点改写的可用态由 layoutEnvelope 一并递给**三条分支**（理由见那一段）。
	c.Ok(data)
	return nil
}

// layoutGrid xlsx 那一条：整份工作簿一次画全（用户拍的那一档，不做虚拟滚动）。
// 行/列上限与「自哪一行起没画」由 sheetproc 记在 Warnings 与各张表的 Trunc 字段里，这里原样递出。
func (h *FileHandler) layoutGrid(c *services.Ctx, abs, rel string) {
	got, rerr := sheetproc.Render(abs, sheetproc.Options{})
	if rerr != nil {
		// 读不出是文件自己的事实（不是有效的 .xlsx，或它是旧 .xls 二进制），
		// 回 400 带引擎原话：500 只会让用户以为预览坏了，而这里没有任何东西可修。
		panic(common.ErrBadRequest("表格版式预览不可用: "+rerr.Error()+" : "+rel))
	}
	data := h.layoutEnvelope("xlsx", abs, rel, got.HTML, got.Warnings)
	data.Put("cells", got.Cells)
	// 每张表一行：前端左边那一列的工作表名单照它画（含读失败、因而没画上纸的那些），
	// Truncated/TruncRow/TruncCol 让它能说清「这一张只画到第 N 行」，
	// 而不是把没画的那几千行当成文件里没有。
	data.Put("sheets", appendSheetBriefs(nil, got.Sheets))
	c.Ok(data)
}

// layoutDeck pptx 那一条：按放映序一次画全，每张是画布上的一组绝对定位元素。
func (h *FileHandler) layoutDeck(c *services.Ctx, abs, rel string) {
	got, rerr := slideproc.Render(abs, slideproc.Options{})
	if rerr != nil {
		panic(common.ErrBadRequest("幻灯片版式预览不可用: "+rerr.Error()+" : "+rel))
	}
	data := h.layoutEnvelope("pptx", abs, rel, got.HTML, got.Warnings)
	data.Put("shapes", got.Shapes)
	// 只递张的清单，不递画布尺寸：那一对磅已经烘在 HTML 里每一张的 width/height 上，
	// 而前端那档缩放是固定的六档、不按画布算——多递一遍就多一个没人读的字段，
	// 还会让人以为「改了它页面会跟着变」。
	data.Put("slides", appendSlideBriefs(nil, got.Slides))
	c.Ok(data)
}

// layoutEnvelope 三条分支共用的那八个键。收一处是为了让「kind 与 html/warnings 一定同在、
// 且写侧读数一定同在场」成为结构事实——前端那格先按 kind 选渲染器，渲染器再读 warnings，
// 少一个键就是整格空掉；少那三枚读数就是页面上那一排按得动的东西发不出请求。
//
// canPatch 问的是注册表此刻的答案（与 doc-format 那条分支同一个 Pick、同一个 ext），
// 不在这里抄「xlsx 能改」那张扩展名清单：清单在这儿抄一遍，就和写侧那道闸分叉的日期定了。
func (h *FileHandler) layoutEnvelope(kind, abs, rel, html string, warnings []string) jsonx.Object {
	data := jsonx.NewObject()
	data.Put("kind", kind)
	data.Put("path", rel)
	data.Put("html", html)
	data.Put("warnings", warnings)
	data.Put("canUndo", fileExists(docUndoPath(abs)))
	data.Put("canRedo", fileExists(docRedoPath(abs)))
	_, perr := docproc.Default().Pick(dpi.CapPatch, dpi.ExtOf(abs))
	data.Put("canPatch", perr == nil)
	// canStyle 问的是样式写侧此刻的答案（两把闸各问各自的引擎：sheetproc 管 Excel 的 OOXML 那一族，
	// slideproc 管 .pptx；旧版 .xls／.ppt 都回错，docx 两把都不认）。
	// 与 canPatch 同一个理由——前端抄一份扩展名清单就是第二把尺子，抄错的形状是
	// 「『开始』那一页画了一排钮，点下去回 400」。
	data.Put("canStyle", sheetproc.CanStyle(abs) == nil || slideproc.CanStyle(abs) == nil)
	return data
}

// docTarget 解析预览请求里的路径并做存在性校验，回绝对路径、相对路径与 stat。
// 越界 400、不存在或是目录 404——两个端点共用，别让体积闸之外的判据在两侧分叉。
func (h *FileHandler) docTarget(c *services.Ctx) (string, string, os.FileInfo) {
	w := h.owner.mustWorker(c)
	ctx := h.fileCtxFor(w)
	abs, err := ctx.Resolve(c.Require("path", "path"))
	if err != nil {
		panic(common.ErrBadRequest(err.Error()))
	}
	info, statErr := os.Stat(abs)
	if statErr != nil || info.IsDir() {
		panic(common.ErrNotFound("文件不存在: " + ctx.Rel(abs)))
	}
	return abs, ctx.Rel(abs), info
}

// filesDocFormat 版式预览页的编辑落盘端点：POST /:id/files/doc-format。
//
// 为什么要有这条（而不是让预览页去调 word_format 那枚工具）：工具层那条链是给模型用的，
// 走的是 agentloop 的工具调用——用户在预览里点一下「加粗」，不该变成一次 LLM 往返。
// 这条是同一份 wordproc 能力的 HTTP 直连：参数记法与 word_format / word_typeset 完全同源
// （共用 tool/impl 那两张字段表与校验，见 ParseFormatRequest 的注释），
// 于是「模型能改的记法，工具栏写了却被拒」这种分叉在结构上就没有出口。
//
// 一条请求里可以同时给 chars / paras / page：三族各自独立，但共用一次装载与落盘——
// 分三次发就是把同一份文件装载三遍，中途任一次失败会让前两次的改动留在半路上。
//
// 体：{path, chars:[{anchor,char:{…}}], paras:[{anchor,through,para:{…}}],
//      page:{…}, default_char:{…}, default_para:{…}, section:-1, undo:bool, redo:bool}
//      edit:{texts:[{anchor,old_text,new_text}],inserts:[{anchor,before,text,break}],deletes:[{anchor,old_text}]}
//      patch:[{anchor,old_text,new_text}]  ← 只有 xlsx/pptx 吃这一族（改字），docx 走上面那三族
//      cell:[{anchor,style:{bold,italic,underline,family,size_pt,color,fill,h_align,v_align,wrap}}]
//        ← 只有 Excel 的 OOXML 那一族吃（改单元格样式，见 docFormatCellStyles）
//      deck:[{anchor,style:{bold,italic,underline,strike,size_pt,family,color,align,
//             line_pct,space_before,space_after,bullet}}]
//        ← 只有 .pptx 吃（改段落样式，锚点是预览里那段 p 的 data-anchor，见 docFormatDeckStyles）
//      merge:[{anchor,unmerge}]  ← 只有 Excel 的 OOXML 那一族吃（合并／拆合，见 docFormatMerges）
// 只有 chars/paras 走 Format，page/default_* 走 Type，edit 走 Edit；三族各判各的「一条都没给」。
// patch／cell／deck／merge 给到非 docx 时各走自己的通道；同批给两族以上会被拒（排不出先后）。
// undo:true / redo:true 是**另一件事**：在两条字节快照之间倒一步（各只留一步，见下面那一段）。
func (h *FileHandler) filesDocFormat(c *services.Ctx) error {
	abs, rel, info := h.docTarget(c)
	if info.Size() > maxFileReadBytes {
		panic(common.ErrBadRequest("文档过大，不支持编辑（上限 8MB）: " + rel))
	}
	args := c.Body()

	// 撤销/重做：在两个快照之间倒一步。它排在格式闸**之前**，因为这一步根本不看格式——
	// 快照是整个文件的字节，回写也只是把字节放回去，xlsx/pptx 撤得回来与 docx 同价。
	// 放在闸后面的话，「xlsx 改一笔再撤回去」会在第二请求上吃一句「wordproc 不支持」，
	// 而那句是假话：那一步本来就没打算走 wordproc。
	// 与下面那条「改」互斥（同一次请求里又给 undo 又给补丁没有意义），所以先处理并直接返回。
	// 两个都给也一样拒：先撤再重做＝回到原地，而请求里表达不出「原地」这个意图。
	wantUndo, wantRedo := args.Bool("undo"), args.Bool("redo")
	if wantUndo || wantRedo {
		if wantUndo && wantRedo {
			panic(common.ErrBadRequest("undo 与 redo 不能同时给：它们各是「往哪边倒一步」，一起给没有含义"))
		}
		return h.docFormatUndoRedo(c, abs, rel, wantRedo)
	}

	// 先判格式：扩展名不归 wordproc 管（比如 .doc）在这儿一次性说清，
	// 免得下面两条分支各报一次「不支持」而在调用方看来像两种错。
	//
	// 但这一条闸只闸得住 wordproc 那三族（格式/排版/结构），闸不住 xlsx 与 pptx 的**改字**：
	// 那两形的定点改写能力一直在注册表里（docproc 的 CapPatch 两格各一台引擎，字节级 splice、
	// 只换那一枚 <c>／<a:t> 的文本），只是这条 HTTP 入口从没递过它。
	// 现在按「有没有给 patch 数组」分家：给了就走改字那一路，没给仍旧当场拒并说清是哪一种错——
	// 两族各判各的，报错文案不变（旧那条测试钉的就是它）。
	ext := dpi.ExtOf(abs)
	_, wordErr := wordproc.Default().Pick(ext)
	patchArgs := args.Arr("patch")
	cellArgs := args.Arr("cell")
	deckArgs := args.Arr("deck")
	mergeArgs := args.Arr("merge")
	if wordErr != nil && len(patchArgs) == 0 && len(cellArgs) == 0 && len(deckArgs) == 0 && len(mergeArgs) == 0 {
		panic(common.ErrBadRequest(wordErr.Error() + ": " + rel))
	}
	// docx 不吃 cell／deck／merge：那一形的字符与段落格式住在 chars／paras 那两族里，
	// 字段表由 wordproc 与 tool/impl 共持；合并/拆合则是 OOXML 那一族 spreadsheetML 的私有结构，
	// docx 的 OPC 包里压根没有 <mergeCell> 那一格记录。
	// 静默忽略比报错更坏——页面上那排钮按下去了，响应回 200 而文件没动。
	if wordErr == nil && len(cellArgs) > 0 {
		panic(common.ErrBadRequest("cell 那一路只有 Excel 的 OOXML 那一族吃（docx 的字符格式走 chars）: " + rel))
	}
	if wordErr == nil && len(deckArgs) > 0 {
		panic(common.ErrBadRequest("deck 那一路只有 .pptx 吃（docx 的段落格式走 paras）: " + rel))
	}
	if wordErr == nil && len(mergeArgs) > 0 {
		panic(common.ErrBadRequest("merge 那一路只有 Excel 的 OOXML 那一族吃（docx 没有合并单元格这一格结构）: " + rel))
	}

	// xlsx / pptx 到这里能落三族：改字（patch，docproc 的字节级 splice）、改单元格样式（cell，
	// sheetproc 那条读—改—存）、改段落样式（deck，slideproc 那条 splice）。上面那道 undo 已经
	// 把它们放行了（快照是整个文件的字节，与哪种格式无关），所以撤得回来这件事三形与 docx 同价。
	if wordErr != nil {
		// 三族不许同批发：三条通道的落盘方式不同（splice 只换那一枚 <c>、样式那条整包重存、
		// deck 那条只重写那一段的字节），同批给谁也说不清先落哪一步、失败时哪一半已经动了。
		// 分开两次请求，每步各有一条快照可撤。
		var given []string
		if len(patchArgs) > 0 {
			given = append(given, "patch")
		}
		if len(cellArgs) > 0 {
			given = append(given, "cell")
		}
		if len(deckArgs) > 0 {
			given = append(given, "deck")
		}
		if len(mergeArgs) > 0 {
			given = append(given, "merge")
		}
		if len(given) > 1 {
			panic(common.ErrBadRequest(strings.Join(given, " 与 ") + " 不要同批发：改字与改样式与合并是不同通道，同批给排不出先后"))
		}
		if len(mergeArgs) > 0 {
			return h.docFormatMerges(c, abs, rel, mergeArgs)
		}
		if len(deckArgs) > 0 {
			return h.docFormatDeckStyles(c, abs, rel, deckArgs)
		}
		if len(cellArgs) > 0 {
			return h.docFormatCellStyles(c, abs, rel, cellArgs)
		}
		return h.docFormatTextPatch(c, abs, rel, ext, patchArgs)
	}

	// 改动前留一份快照：撤销只有一步，所以每次改都把上一次快照覆盖掉——
	// 「连撤多步」属于任务回退（08c）那一族，不该在预览里另起一套版本管理。
	// 留不下就继续改（改是主职责），只是这一次撤不回去：canUndo 如实回 false。
	canUndo := fmtSnapshot(abs, docUndoPath(abs)) == nil
	// 新的一步改动把之前那条「重做」的路作废：文件已经不是撤销前的那一份了，
	// 留着那份快照，重做会把你带到一个从未存在过的版本上。
	_ = os.Remove(docRedoPath(abs))

	data := jsonx.NewObject()
	data.Put("path", rel)
	data.Put("canUndo", canUndo)
	data.Put("canRedo", false)
	var allWarnings, allApplied, allSkipped, allNotes []any

	// 字符/段落两族 → Format。空集不调（Format 的「一条都没给」是给工具层的拒法，
	// 这里 page 那一路单独成立时不该被它拦下）。
	if len(args.Arr("chars")) > 0 || len(args.Arr("paras")) > 0 {
		req, bad := impl.ParseFormatRequest(args)
		if len(bad) > 0 {
			panic(common.ErrBadRequest(strings.Join(bad, "；")))
		}
		rep, ferr := wordproc.Default().Format(abs, req)
		if ferr != nil {
			panic(common.ErrInternal("格式改动失败: "+ferr.Error(), ferr))
		}
		allWarnings = appendReport(allWarnings, rep.Warnings)
		allApplied = appendStrings(allApplied, rep.Applied)
		allSkipped = appendSkipped(allSkipped, rep.Skipped)
		allNotes = appendStrings(allNotes, rep.Notes)
	}

	// 页面设置 / 文档默认值 → Type。判据是「这一族里有没有一个字段真给了」，
	// 而不是「键在不在」——键在而值是空对象时，ParseTypesetRequest 会自己拒。
	if args.Has("page") || args.Has("default_char") || args.Has("default_para") {
		req, bad := impl.ParseTypesetRequest(args)
		if len(bad) > 0 {
			panic(common.ErrBadRequest(strings.Join(bad, "；")))
		}
		rep, terr := wordproc.Default().Type(abs, req)
		if terr != nil {
			panic(common.ErrInternal("排版失败: "+terr.Error(), terr))
		}
		allWarnings = appendReport(allWarnings, rep.Warnings)
		allApplied = appendStrings(allApplied, rep.Applied)
		allSkipped = appendSkipped(allSkipped, rep.Skipped)
		allNotes = appendStrings(allNotes, rep.Notes)
	}

	// 结构编辑（插入段落 / 分页符 / 分栏符 / 软回车 / 改文字 / 删段）→ Edit。
	//
	// 走的是 wordproc 那条已有的字节拼接（planParaInsert / planParaDelete / run 文字替换），
	// 记法与 word_edit 工具同一份解析器（impl.ParseEditRequest）——两出口共表，分叉就没有出口。
	// 上面的快照那一步对这一族同样成立：插进去的一段也撤得回来，因为快照是整个文件的字节。
	if args.Has("edit") {
		req, bad := impl.ParseEditRequest(args.Obj("edit"))
		if len(bad) > 0 {
			panic(common.ErrBadRequest(strings.Join(bad, "；")))
		}
		rep, eerr := wordproc.Default().Edit(abs, req)
		if eerr != nil {
			// 锚点过期与「三族全空」是**用户那一侧**的错：Edit 在落地之前就停了、文件一个字节没动，
			// 回 500 会让用户以为预览页坏了。真正算内部的只有「这份 docx 读不出来」那几类。
			if errors.Is(eerr, wspi.ErrTargetStale) || errors.Is(eerr, wspi.ErrNothingToApply) {
				panic(common.ErrBadRequest("结构编辑被拒（文件未改动）: " + eerr.Error()))
			}
			panic(common.ErrInternal("结构编辑失败: "+eerr.Error(), eerr))
		}
		allWarnings = appendReport(allWarnings, rep.Warnings)
		allApplied = appendStrings(allApplied, rep.Applied)
		allSkipped = appendSkipped(allSkipped, rep.Skipped)
		allNotes = appendStrings(allNotes, rep.Notes)
	}

	if len(allApplied) == 0 && len(allSkipped) == 0 {
		panic(common.ErrBadRequest("这次编辑一个字段都没给：chars / paras / page / default_char / default_para / edit 至少要有一项"))
	}
	data.Put("applied", allApplied)
	data.Put("skipped", allSkipped)
	data.Put("warnings", allWarnings)
	data.Put("notes", allNotes)
	if st, serr := os.Stat(abs); serr == nil {
		data.Put("mtime", st.ModTime().UnixMilli())
	}
	c.Ok(data)
	return nil
}

// docFormatTextPatch xlsx / pptx 的「改字」那一路：把预览页递来的 patch 交给 docproc 定点改写。
//
// 为什么要单开一条，而不是塞进上面那三族：xlsx/pptx 在 wordproc 的注册表里根本没有格子
// （wordproc 只管 docx），可它们在 docproc 那边**一直有** CapPatch——两台引擎各自做字节级
// splice，只换目标那一枚 `<c>`／`<a:t>` 里的文本，其余 part 一字不动。
// 于是症状是「表格点开能看、什么都改不动」，而改不动的真因是一条路由从没递过这台机器，
// 不是仓库里没有这台机器。
//
// 响应体与 docx 那一路逐键相同（path/canUndo/canRedo/applied/skipped/warnings/notes/mtime）：
// 前端那份回执只按键名渲染，两形各发一套就等于把同一个通知写成两种协议。
// warnings/notes 这一路恒空（PatchReport 只带 Applied/Skipped 两本账），留着键是让前端不必分支。
//
// 锚点记法由被改的那台引擎定，且都是版式读侧本来就往 DOM 里写的值：
// xlsx 收 A1 记法（可带表名 `销售!B3`，对应网格里的 `td[data-ref]`），
// pptx 收 `s:张号.段号`（对应画布里段落的 `data-anchor`）。前端不换写法就能命中。
func (h *FileHandler) docFormatTextPatch(c *services.Ctx, abs, rel string, ext dpi.Ext, patchArgs jsonx.Array) error {
	// 这一把闸与读侧同一个判法（问注册表，不在这儿抄扩展名清单）：
	// .doc 与 .pdf 在 CapPatch 那格没有引擎，走 Pick 就当场回「该格式不支持此操作」，
	// 而不是让 Patch 空跑一轮再报成 500——那是把用户侧的「这份改不了」伪装成「预览页坏了」。
	if _, err := docproc.Default().Pick(dpi.CapPatch, ext); err != nil {
		panic(common.ErrBadRequest(err.Error() + ": " + rel))
	}

	edits := make([]dpi.Edit, 0, len(patchArgs))
	var bad []string
	for i, v := range patchArgs {
		o := jsonx.ToObject(v)
		anchor := strings.TrimSpace(o.Str("anchor"))
		if anchor == "" {
			bad = append(bad, fmt.Sprintf("第 %d 条 patch 没有 anchor", i+1))
			continue
		}
		// new_text 判「在场」而不是「非空」：清空一格／一段是合法意图。
		// 按 Str() 的缺省值判会把「删掉内容」读成「没给字段」，症状是点了清空却什么都没发生也不报错。
		if !o.Has("new_text") {
			bad = append(bad, fmt.Sprintf("patch %s 缺少 new_text（要清空就显式写空串）", anchor))
			continue
		}
		edits = append(edits, dpi.Edit{
			Anchor:  anchor,
			OldText: o.Str("old_text"), // 空＝不校验；非空则由引擎比对**显示值**
			NewText: o.Str("new_text"),
		})
	}
	if len(bad) > 0 {
		panic(common.ErrBadRequest(strings.Join(bad, "；")))
	}
	if len(edits) == 0 {
		panic(common.ErrBadRequest("patch 里一条改写都没有：至少要给一枚 {anchor, new_text}"))
	}

	// 快照是整个文件的字节，与格式无关：所以 xlsx/pptx 的改字同样撤得回来，
	// 用的是 docx 那两条快照路径与同一个 undo 端点（上面那段分发在格式闸之前）。
	canUndo := fmtSnapshot(abs, docUndoPath(abs)) == nil
	_ = os.Remove(docRedoPath(abs))

	rep, perr := docproc.Default().Patch(abs, edits)
	if perr != nil {
		// 锚点过期／找不到是用户那一侧的错：引擎在落地之前就停了、原件一个字节没动，
		// 回 500 会让人以为预览页坏了。与 docx 的 ErrTargetStale 那条同一个判法。
		if errors.Is(perr, dpi.ErrAnchorStale) || errors.Is(perr, dpi.ErrAnchorNotFound) {
			panic(common.ErrBadRequest("改写被拒（文件未改动）: " + perr.Error()))
		}
		panic(common.ErrInternal("改写失败: "+perr.Error(), perr))
	}

	data := jsonx.NewObject()
	data.Put("path", rel)
	data.Put("canUndo", canUndo)
	// 重做恒关：与 docx 那一路同语义——新的一步把旧的重做作废了，而这里没有「原地」可回。
	data.Put("canRedo", false)
	data.Put("applied", appendStrings(nil, rep.Applied))
	data.Put("skipped", appendPatchSkipped(nil, rep.Skipped))
	// 恒空的两本账：键要在，前端那份回执渲染才不必按格式分支。
	var warnings, notes []any
	data.Put("warnings", warnings)
	data.Put("notes", notes)
	if st, serr := os.Stat(abs); serr == nil {
		data.Put("mtime", st.ModTime().UnixMilli())
	}
	c.Ok(data)
	return nil
}

// docFormatCellStyles xlsx 的「改样式」那一路：把办公窗「开始」那一页递来的 cell 数组
// 交给 sheetproc 的样式写侧。
//
// 为什么要单开一条而不并进 patch：patch 是**字节级 splice**，只换那一枚 `<c>` 里的文本；
// 样式根本不住在 `<c>` 里（它住在 xl/styles.xml，那一格只记一个样式号），splice 无从下手。
// 这一条走 excelize 的读—改—存：读回那一格现有的整件衣服、只覆盖被点名的几处、再把整包重存一次。
// 代价不同，所以页面上的说法与撤法也不同——两条通道各留一条快照，各撤各的那一步。
//
// 每一枚字段判「在场」而不是「非空」：引擎那边 nil＝这一项没被点名、空串＝明确取消
// （取消加粗、清除底色、下划线回无）。把「取消」读成「没给」，症状是点下去什么都不动而响应回 200。
//
// 响应体与 patch 那一路逐键相同（path/canUndo/canRedo/applied/skipped/warnings/notes/mtime）。
// skipped 这一路恒空：样式那条没有「跳过」这一档——任一条不成形就整批不落（见 ApplyCellStyles）。
func (h *FileHandler) docFormatCellStyles(c *services.Ctx, abs, rel string, cellArgs jsonx.Array) error {
	// 这一把闸用的是引擎自己那一条（不是这里抄的扩展名清单）：旧版 .xls 的样式住在 BIFF8 记录里，
	// 这一层没有写回那一族的机器，页面上就不该长那一排钮。
	if err := sheetproc.CanStyle(abs); err != nil {
		panic(common.ErrBadRequest(err.Error() + ": " + rel))
	}

	edits := make([]sheetproc.CellStyleEdit, 0, len(cellArgs))
	var bad []string
	for i, v := range cellArgs {
		o := jsonx.ToObject(v)
		anchor := strings.TrimSpace(o.Str("anchor"))
		if anchor == "" {
			bad = append(bad, fmt.Sprintf("第 %d 条 cell 没有 anchor", i+1))
			continue
		}
		st := o.Obj("style")
		if st.IsEmpty() {
			bad = append(bad, fmt.Sprintf("cell %s 的 style 里一个字段都没给（至少要点名一项：bold／fill／size_pt…）", anchor))
			continue
		}
		edits = append(edits, sheetproc.CellStyleEdit{Anchor: anchor, Style: cellStyleFrom(st)})
	}
	if len(bad) > 0 {
		panic(common.ErrBadRequest(strings.Join(bad, "；")))
	}
	if len(edits) == 0 {
		panic(common.ErrBadRequest("cell 里一条样式改动都没有：至少要给一枚 {anchor, style:{…}}"))
	}

	// 快照仍是整个文件的字节：这一路虽然只动样式，落盘的却是一份重存过的包，
	// 撤回去就是把改前那一份放回去——与 docx／patch 两条同一套退路。
	canUndo := fmtSnapshot(abs, docUndoPath(abs)) == nil
	_ = os.Remove(docRedoPath(abs))

	rep, serr := sheetproc.ApplyCellStyles(abs, edits)
	if serr != nil {
		// 锚点解不出／色号不成形／取值不在册：引擎在落地之前就停了、原件一个字节没动，
		// 回 500 会让人以为预览页坏了。真正算内部的只有「这份 Excel 读不出来」与「存不回去」。
		if errors.Is(serr, sheetproc.ErrStyleRejected) {
			panic(common.ErrBadRequest(serr.Error() + "（文件未改动）: " + rel))
		}
		panic(common.ErrInternal("样式改动失败: "+serr.Error(), serr))
	}

	data := jsonx.NewObject()
	data.Put("path", rel)
	data.Put("canUndo", canUndo)
	data.Put("canRedo", false)
	data.Put("applied", appendStrings(nil, rep.Applied))
	var skipped, notes []any
	warnings := appendStrings(nil, rep.Warnings)
	data.Put("skipped", skipped)
	data.Put("warnings", warnings)
	data.Put("notes", notes)
	if st, serr2 := os.Stat(abs); serr2 == nil {
		data.Put("mtime", st.ModTime().UnixMilli())
	}
	c.Ok(data)
	return nil
}

// docFormatMerges xlsx 的「合并／拆合」那一路：把办公窗「开始」那一页递来的 merge 数组
// 交给 sheetproc 的结构写侧（ApplyMerges）。
//
// 为什么是单独一条通道、不与 cell 同批：合并动的是 xl/worksheets 里的 <mergeCell> 记录（整片区域），
// 而 cell 动的是 xl/styles.xml 里的样式号——两者落盘的 part 不同，合一批就出现「先落哪一步」的问题，
// 失败时哪一半已经动了没人说得清；所以同批给两族会被上面那段「given」拦下。
//
// 这一族只有两枚字段：anchor（区域，A1:B2 那族形状，反着给／带 $／带表名前缀都收）与
// unmerge（true＝拆合、false＝合并）。不收「左上角 + 跨度」：读侧本来就把合并区的四条边现量出来了，
// 递整片区域能让锚点解错当场暴露成拒绝，而不是静默合并到别的位置上。
//
// 落盘前的全部判据（与现有区叠、区内除左上角有内容、超上限、反着给、表名不存在、单格合并…）
// 都在引擎里一次验完、任一不成形整批不落——所以响应没有 skipped 这一档（任一条拒就整批回 400，
// 见下面 ErrStyleRejected 那条）。响应体与 cell 那一路逐键相同（path/canUndo/canRedo/applied/
// skipped/warnings/notes/mtime），为的是前端那份回执渲染不必按格式分支（skipped/warnings/notes 恒空）。
func (h *FileHandler) docFormatMerges(c *services.Ctx, abs, rel string, mergeArgs jsonx.Array) error {
	// 这一把闸复用 CanStructure（它自己又复用了 CanStyle 那一条）：旧版 .xls 的结构住在 BIFF8 记录里，
	// 这一层没有写回那一族的机器；.pptx 也不在 OOXML 那五形里（它有自己的 slideproc 通道）。
	// 页面上不该给这两形长合并钮——而若真递了过来，这里回的是「这一格改不了」而不是 500。
	if err := sheetproc.CanStructure(abs); err != nil {
		panic(common.ErrBadRequest(err.Error() + ": " + rel))
	}

	edits := make([]sheetproc.MergeEdit, 0, len(mergeArgs))
	var bad []string
	for i, v := range mergeArgs {
		o := jsonx.ToObject(v)
		anchor := strings.TrimSpace(o.Str("anchor"))
		if anchor == "" {
			bad = append(bad, fmt.Sprintf("第 %d 条 merge 没有 anchor", i+1))
			continue
		}
		edits = append(edits, sheetproc.MergeEdit{Anchor: anchor, Unmerge: o.Bool("unmerge")})
	}
	if len(bad) > 0 {
		panic(common.ErrBadRequest(strings.Join(bad, "；")))
	}
	if len(edits) == 0 {
		panic(common.ErrBadRequest("merge 里一条合并改动都没有：至少要给一枚 {anchor, unmerge?}"))
	}

	// 快照是整个文件的字节：合并虽然只动 mergeCell 记录，落盘的却是一份重存过的包，
	// 撤回去就是把改前那一份放回去——与 cell／docx／patch 两条同一套退路。
	canUndo := fmtSnapshot(abs, docUndoPath(abs)) == nil
	_ = os.Remove(docRedoPath(abs))

	rep, serr := sheetproc.ApplyMerges(abs, edits)
	if serr != nil {
		// 与现有区叠／区内除左上角有内容／超上限／表名不存在／锚点解不出：引擎在落地之前就停了、
		// 原件一个字节没动，回 500 会让人以为预览页坏了。真正算内部的只有「这份 Excel 读不出来」与「存不回去」。
		if errors.Is(serr, sheetproc.ErrStyleRejected) {
			panic(common.ErrBadRequest(serr.Error() + "（文件未改动）: " + rel))
		}
		panic(common.ErrInternal("合并改动失败: "+serr.Error(), serr))
	}

	data := jsonx.NewObject()
	data.Put("path", rel)
	data.Put("canUndo", canUndo)
	data.Put("canRedo", false)
	data.Put("applied", appendStrings(nil, rep.Applied))
	var skipped, warnings, notes []any
	data.Put("skipped", skipped)
	data.Put("warnings", warnings)
	data.Put("notes", notes)
	if st, serr2 := os.Stat(abs); serr2 == nil {
		data.Put("mtime", st.ModTime().UnixMilli())
	}
	c.Ok(data)
	return nil
}

// cellStyleField 一条样式字段：请求里那枚键名 + 把它并进 CellStyle 的那一步。
type cellStyleField struct {
	name string
	// set 收到的 key 就是 name（闭包里再写一遍键名就会有两个出处，改名时只改一处会静默失配）。
	// 指针由调用方给：每一枚都是「键在场才给指针」，缺席留 nil＝这一项没被点名。
	set func(s *sheetproc.CellStyle, key string, o jsonx.Object)
}

// cellStyleFields 这条通道认得的字段清单——**键名只在这一处出现**。
// cellStyleFrom 按它读，CellStyleFieldNames 按它报，而办公窗「开始」那一页每一枚控件发的那枚名字
// 由围栏 ⑱（static_office_view_tab_fence_test.go）现问这一份清单比对。
// 抄一份期望值清单的那天就是它比代码更可信的那天：页面发了表里没有的名字，后端整条顶回去，
// 用户看到的是「点了没反应」；表里新增了名字而页面没跟上，那一档就成了暗参数。
//
// 每一枚写成 `{name: ..., set: ...}`（**具名字段**），不是位置化的 `{"bold", func...}`：
// 那条 `reGoLayoutReader`（static_doc_preview_fence_test.go:201）读的是同文件里 `^\t\{"[a-z]+", `
// 那族条目，位置化的写法会被它误认成第 4~10 条「后端 layoutReaders」。这一族条目与那一条路由表
// 的判据都是「^\t\{ 紧跟一枚只含小写字母的字符串」——两份表放在同一文件里时，具名字段是唯一
// 让两条不撞车的写法；把 cellStyleFields 挪到别的文件不算解决，那只是把这条撞车留给下一个人。
var cellStyleFields = []cellStyleField{
	{name: "bold", set: func(s *sheetproc.CellStyle, key string, o jsonx.Object) { v := o.Bool(key); s.Bold = &v }},
	{name: "italic", set: func(s *sheetproc.CellStyle, key string, o jsonx.Object) { v := o.Bool(key); s.Italic = &v }},
	{name: "wrap", set: func(s *sheetproc.CellStyle, key string, o jsonx.Object) { v := o.Bool(key); s.Wrap = &v }},
	{name: "underline", set: func(s *sheetproc.CellStyle, key string, o jsonx.Object) { v := o.Str(key); s.Underline = &v }},
	{name: "family", set: func(s *sheetproc.CellStyle, key string, o jsonx.Object) { v := o.Str(key); s.Family = &v }},
	{name: "color", set: func(s *sheetproc.CellStyle, key string, o jsonx.Object) { v := o.Str(key); s.Color = &v }},
	{name: "fill", set: func(s *sheetproc.CellStyle, key string, o jsonx.Object) { v := o.Str(key); s.Fill = &v }},
	{name: "h_align", set: func(s *sheetproc.CellStyle, key string, o jsonx.Object) { v := o.Str(key); s.HAlign = &v }},
	{name: "v_align", set: func(s *sheetproc.CellStyle, key string, o jsonx.Object) { v := o.Str(key); s.VAlign = &v }},
	{name: "size_pt", set: func(s *sheetproc.CellStyle, key string, o jsonx.Object) { v := o.Float(key); s.Size = &v }},
	{name: "num_fmt", set: func(s *sheetproc.CellStyle, key string, o jsonx.Object) { v := o.Str(key); s.NumFmt = &v }},
	// 四条边各一枚平铺键：值是那档线型名（thin／medium／…／none／空串）。
	// 与引擎里那四枚指针一一对上，前端那一排也是一枚钮管一条边——套一层对象就要为
	// 「对象在场而里面少一枚」再造第二套并档规则，这条通道的并档语义按「键在场」算，不扩。
	{name: "border_top", set: func(s *sheetproc.CellStyle, key string, o jsonx.Object) { v := o.Str(key); s.BorderTop = &v }},
	{name: "border_bottom", set: func(s *sheetproc.CellStyle, key string, o jsonx.Object) { v := o.Str(key); s.BorderBottom = &v }},
	{name: "border_left", set: func(s *sheetproc.CellStyle, key string, o jsonx.Object) { v := o.Str(key); s.BorderLeft = &v }},
	{name: "border_right", set: func(s *sheetproc.CellStyle, key string, o jsonx.Object) { v := o.Str(key); s.BorderRight = &v }},
}

// CellStyleFieldNames 这条通道认得的样式字段名（前端围栏比对用的那份清单）。
// 导出它而不是让测试去数源码：数源码的那一份会把注释里的 bold／fill 也算成键。
func CellStyleFieldNames() []string {
	out := make([]string, 0, len(cellStyleFields))
	for _, f := range cellStyleFields {
		out = append(out, f.name)
	}
	return out
}

// cellStyleFrom 把请求里那一份 style 摊成指针结构：**键在场才给指针**，不在场留 nil。
//
// 这一处是那条「在场 ≠ 非空」的闸口，所以每一枚都单独判 Has（Has 只在这一条循环里问一次）：
// 折成一个「把所有键都抄上」的循环会把 null 与缺席读成同一个东西，
// 而这两件事在这条通道上是两种意图（null/缺席＝不动，空串＝取消）。
func cellStyleFrom(o jsonx.Object) sheetproc.CellStyle {
	var s sheetproc.CellStyle
	for _, f := range cellStyleFields {
		if o.Has(f.name) {
			f.set(&s, f.name, o)
		}
	}
	return s
}

// appendPatchSkipped 把 docproc 的跳过清单摊成 {anchor,reason}（与 wordproc 那族同形）。
// 两个包各有一套 Skipped 类型，字段名逐字相同：并成一个 helper 就得让 handler 替引擎改类型，
// 那比多一个三行的摊平函数更糟。
func appendPatchSkipped(dst []any, src []dpi.SkippedEdit) []any {
	for _, s := range src {
		o := jsonx.NewObject()
		o.Put("anchor", s.Anchor)
		o.Put("reason", s.Reason)
		dst = append(dst, o)
	}
	return dst
}

// appendStrings 把 []string 追加成 []any（jsonx 的数组元素是 any）。
func appendStrings(dst []any, src []string) []any {
	for _, s := range src {
		dst = append(dst, s)
	}
	return dst
}

// ──── 撤销 / 重做：各留一步的字节快照 ────
//
// 快照落在文件**旁边**（<name>.docx.mowen-undo 与 .mowen-redo），不是内存里：
// 预览页与后端是两个进程，后端重启一次内存快照就没了，而用户点了撤销却发现「按钮灰着」会以为坏了。
// 落盘还顺手解决了「多份文件同时开着」——每份文件自己带一份快照，互不串。
//
// 为什么只留一步：再多就是版本管理，那属于任务回退（08c）那一族，而预览该做的是
// 「啊点错了，退回去」这一种最轻的后悔。一步够用，且栈不会无限长。
//
// 两条快照的语义（各存「另一边的文件长什么样」）：
//   .mowen-undo  = 上一次改动**之前**的字节
//   .mowen-redo  = 上一次撤销**之前**的字节
// 于是 undo/redo 是同一件事的两个方向：把当前字节存进对面那条快照，再把这边这条写回文件。
// 写成两个函数会让「当前字节该进哪条」这件事出现两个出口，而这一处写反的症状是
// 「重做之后又回到改动后」——按钮亮着、文件不变，最难查的一种。
//
// 快照文件本身会不会被预览列出来：filesList 不过滤，但它以 .mowen-undo/.mowen-redo 结尾，
// 不在任何预览/编辑的扩展名白名单里，点开只会说「不支持预览」——与其它杂文件同一个待遇。

// 快照文件的扩展名后缀（挂在原文件名之后）。
const (
	docUndoSuffix = ".mowen-undo"
	docRedoSuffix = ".mowen-redo"
)

func docUndoPath(abs string) string { return abs + docUndoSuffix }
func docRedoPath(abs string) string { return abs + docRedoSuffix }

// fmtSnapshot 把文件当前字节写进 dst（覆盖旧的）。写不成就回 err，调用方据此关掉那一侧的按钮。
func fmtSnapshot(abs, dst string) error {
	raw, err := os.ReadFile(abs)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, raw, 0o644)
}

// readSnapshot 读一条快照。读不出来时给的话术由调用方拼（撤销与重做各说各的）。
func readSnapshot(src string) ([]byte, error) { return os.ReadFile(src) }

// docFormatUndoRedo 在两条快照之间倒一步。
//
// 两边共用一个实现（dir 只决定「哪条是源、哪条是目标」）：撤销与重做在字节层面完全是同一件事，
// 各写一遍的话，「当前字节该进哪条快照」就有两个出口——那正是这一个函数唯一能写错的地方。
func (h *FileHandler) docFormatUndoRedo(c *services.Ctx, abs, rel string, redo bool) error {
	src, dst := docUndoPath(abs), docRedoPath(abs)
	if redo {
		src, dst = dst, src
	}
	raw, err := readSnapshot(src)
	if err != nil {
		if redo {
			panic(common.ErrBadRequest("没有可重做的改动（重做快照不在）: " + rel))
		}
		panic(common.ErrBadRequest("没有可撤销的上一步改动（快照不在）: " + rel))
	}
	// 先把当前字节存进对面那条快照：这一步失败就整个中止——快照没留住而文件已经变了，
	// 那一步就再也退不回来。留快照是这一趟唯一的「不可逆」前提。
	if serr := fmtSnapshot(abs, dst); serr != nil {
		rethrow(serr, "留快照失败")
	}
	if werr := os.WriteFile(abs, raw, 0o644); werr != nil {
		rethrow(werr, "写回失败")
	}
	// 源快照用掉就删：它描述的那个版本现在已经落在文件里了，留着会让「同一步能倒两次」。
	_ = os.Remove(src)

	data := jsonx.NewObject()
	data.Put("path", rel)
	// 倒一步之后，两边各还剩什么：倒过去的那一步成了「对面的下一步」，源这边空了。
	// 于是撤销之后 canRedo=true、canUndo=false，重做之后恰好相反——这正是按钮该有的状态。
	data.Put("undone", !redo)
	data.Put("redone", redo)
	data.Put("canUndo", fileExists(docUndoPath(abs)))
	data.Put("canRedo", fileExists(docRedoPath(abs)))
	if st, serr := os.Stat(abs); serr == nil {
		data.Put("mtime", st.ModTime().UnixMilli())
	}
	c.Ok(data)
	return nil
}

// fileExists 某条快照在不在（＝那一侧的按钮该不该亮）。
func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// appendReport 把报告里的警告追加进总账。
func appendReport(dst []any, src []string) []any { return appendStrings(dst, src) }

// appendStyles 把段落样式清单摊成 {id,name,default,outline} 对象数组（预览那枚下拉的选项）。
func appendStyles(dst []any, src []wspi.StyleBrief) []any {
	for _, s := range src {
		o := jsonx.NewObject()
		o.Put("id", s.ID)
		o.Put("name", s.Name)
		o.Put("default", s.Default)
		o.Put("outline", s.Outline)
		dst = append(dst, o)
	}
	return dst
}

// appendPageSetups 把每节的版面读数摊成对象数组（doc-layout 的 pages，与 sections 同长）。
//
// 键名**照抄写侧** wordPageFields 那 21 枚：读到的数与发回去的数用同一个名字，
// 「布局」那一页的下拉才能既显示当前档、又原样改一档。前端自己起一套驼峰名的话，
// 每次改字段表都要手动维护一张映射，分叉的症状是「下拉显示 A4、点下去写的是别的值」。
// has_doc_grid 是唯一一枚读侧独有的：文件里没画网格时 doc_grid_type 是空串，
// 前端需要分得开「没有网格」与「有网格但类型读不出」，否则那句说明只能写「类型：（空）」。
func appendPageSetups(dst []any, src []wspi.PageSetup) []any {
	for _, p := range src {
		o := jsonx.NewObject()
		o.Put("page_w_pt", p.PageWPt)
		o.Put("page_h_pt", p.PageHPt)
		o.Put("landscape", p.Landscape)
		o.Put("margin_top_pt", p.MarginTopPt)
		o.Put("margin_right_pt", p.MarginRightPt)
		o.Put("margin_bottom_pt", p.MarginBottomPt)
		o.Put("margin_left_pt", p.MarginLeftPt)
		o.Put("gutter_pt", p.GutterPt)
		o.Put("header_pt", p.HeaderPt)
		o.Put("footer_pt", p.FooterPt)
		o.Put("column_count", p.ColumnCount)
		o.Put("column_space_pt", p.ColumnSpacePt)
		o.Put("column_sep", p.ColumnSep)
		o.Put("section_start", p.SectionStart)
		o.Put("page_num_start", p.PageNumStart)
		o.Put("page_num_fmt", p.PageNumFmt)
		o.Put("vertical_align", p.VerticalAlign)
		o.Put("title_page", p.TitlePage)
		o.Put("has_doc_grid", p.HasDocGrid)
		o.Put("doc_grid_type", p.DocGridType)
		o.Put("doc_grid_line_pitch_pt", p.DocGridLinePitchPt)
		o.Put("doc_grid_char_space", p.DocGridCharSpace)
		dst = append(dst, o)
	}
	return dst
}

// appendDefaults 把文档默认值那一格（styles.xml 的 w:docDefaults）摊成对象（doc-layout 的 defaults）。
//
// 键名照抄写侧 wordCharFields / wordParaFields：办公窗「设计」那一页改的就是这两族，
// 读回来与发回去必须同名（与上面 appendPageSetups 同一条理由，抄第二份映射就是第二把尺子）。
// 只有这两族里「设计那一页画得出的那几枚」在这儿出现——判据不是「能不能读」而是「页面上有没有
// 那一枚控件」：递一枚页面读不到的键，下一个人会以为它有人用；缺一枚页面要读的键，那一框就永远空着。
//
// 只递样式表里**真写了**的那几枚，没写的一律不 Put：读数侧那一格本来就是 builtin=false 的形状，
// 零值就是「文件没说」。把 Word 的行为缺省（11pt、段后 0）当成文件内容递出去，页面上就会说
// 「这份文件写着 11 磅」——那是句假话，而且前端那排输入框分不开「读不出」与「真写了 0」。
func appendDefaults(d wspi.DefaultsRead) jsonx.Object {
	o := jsonx.NewObject()
	if s := d.Char.Font; s != "" {
		o.Put("font", s)
	}
	if s := d.Char.FontEastAsia; s != "" {
		o.Put("font_east_asia", s)
	}
	if d.Char.SizePt != 0 {
		o.Put("size_pt", d.Char.SizePt)
	}
	if d.Para.SpaceBeforePt != 0 {
		o.Put("space_before_pt", d.Para.SpaceBeforePt)
	}
	if d.Para.SpaceAfterPt != 0 {
		o.Put("space_after_pt", d.Para.SpaceAfterPt)
	}
	// 行距是一对（w:spacing 的 @w:line 与 @w:lineRule），单独一枚都不成立：
	// 写侧那句「与 line_value 必须一起给」说的就是这件事，读数侧成对递、页面侧成对发。
	if ln := d.Para.Line; ln != nil && ln.Rule != "" && ln.Value != 0 {
		o.Put("line_rule", ln.Rule)
		o.Put("line_value", ln.Value)
	}
	return o
}

// appendSheetBriefs 把每张工作表的概况摊成对象数组：前端那排工作表标签的选项。
// 三条 Trunc* 必须跟着出去——「这张表只画到第 3000 行」在界面上要说得出来，
// 不然用户会把没画的那几千行当成文件里没有。
func appendSheetBriefs(dst []any, src []sheetproc.SheetBrief) []any {
	for _, s := range src {
		o := jsonx.NewObject()
		o.Put("name", s.Name)
		o.Put("rows", s.Rows)
		o.Put("cols", s.Cols)
		o.Put("hidden", s.Hidden)
		o.Put("frozen", s.Frozen)
		o.Put("frozenAnchor", s.FrozenAnchor)
		o.Put("truncated", s.Truncated)
		o.Put("truncRow", s.TruncRow)
		o.Put("truncCol", s.TruncCol)
		dst = append(dst, o)
	}
	return dst
}

// appendSlideBriefs 把每张幻灯片的概况摊成对象数组：缩略图那一排与「第 N 张 / 共 M 张」的出处。
// Title 没读到就是空串（Named=false），前端要显示空的，不能显示猜的。
func appendSlideBriefs(dst []any, src []slideproc.SlideBrief) []any {
	for _, s := range src {
		o := jsonx.NewObject()
		o.Put("no", s.No)
		o.Put("part", s.Part)
		o.Put("title", s.Title)
		o.Put("named", s.Named)
		o.Put("hidden", s.Hidden)
		o.Put("shapes", s.Shapes)
		o.Put("truncated", s.Truncated)
		o.Put("truncAt", s.TruncAt)
		dst = append(dst, o)
	}
	return dst
}

// appendSkipped 把跳过的操作追加成 {anchor, reason} 对象数组——前端要逐条画原因。
func appendSkipped(dst []any, src []wspi.SkippedOp) []any {
	for _, s := range src {
		o := jsonx.NewObject()
		o.Put("anchor", s.Anchor)
		o.Put("reason", s.Reason)
		dst = append(dst, o)
	}
	return dst
}
