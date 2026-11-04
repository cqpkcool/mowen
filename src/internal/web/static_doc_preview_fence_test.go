package web

// 文档预览前端的契约围栏（2026-10-13 纯 Go 换掉外部转换器那批的同批，2026-10-15 补 PDF 那一批）。
//
// 钉九件事，每件都是「改了不会编译失败、只在用户点一下时才坏」的形状：
//  1. JS 里请求的路径、handler 注册的路径、RouteTable 声明的路径——三处必须拼出同一条，
//     少一处就是点了没反应（SPA 是 go:embed 的，前端调了后端没注册不会有任何编译期信号）；
//  2. Markdown 的渲染出口只有既有那一条 md()，预览不许自造一套渲染；
//  3. 文案不许再承诺「正在转换」——现在没有任何东西被转换。
//
// 余下四枚是 2026-10 那一批的：它把「版式」从只有 docx 扩到 xlsx / pptx，跨语言的缝因此多了两条，
// 而闸的那句文案同批改口、网格那一族的 CSS 分工由真浏览器量出两条坏法——四条各由文件里一枚围栏钉住：
//  4. 前端那张渲染器表的名字集合 == 后端路由表 layoutReaders 的名字集合，**加上**表里自己点名的
//     「字节那一路」（bytes: true＝输入不是 files/doc-layout 的 JSON，而是原样字节，现在是 pdf）
//     （少一条＝点开出 400，多一条＝点开空白一格）；
//  5. 渲染器表里用来配对纸面的那把钥匙（sel 的类名、data-sheet / data-slide）必须在**产出那棵 DOM 的
//     Go 文件**里真的存在——两侧不同名时名单全是空的，而页面照旧有内容，是最难看出的一种坏；
//  6. 撞闸那句警告不许指一条产品里没有出口的旋钮（见文件末尾那一条）；
//  7. 网格那一族的 CSS 只许碰文件头点名的那三样界面量——多写一条尺寸，同一份工作簿在预览与 Excel 里
//     就长得不一样（⑦那一条的两种坏法都是 2026-10-15 用真 Chromium 量出来的，见其上的注释）。
//
// 2026-10-15 那一批把 PDF 也搬进了「版式」这一格（连续滚动 + 缩略图 + 文字层），于是多两条要钉的缝：
//  8. files/pdf 同样三处同名（它此前只被一条旧形状的渲染函数间接请求，没人核过）；
//  9. PDF 不许出现在后端 layoutReaders 那张表里——同一份文件有两个读者时，症状是
//     「点开出的是另一套东西」，而两半各自都返回 200。

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/sheetproc"
	"github.com/mowen/mowen-go/src/internal/slideproc"
	"github.com/mowen/mowen-go/src/internal/wordproc"
)

// layoutOwnedExt 后端那张路由表（handler/doc_preview.go 的 layoutReaders）里三张 owns 有没有一位认这枚
// 扩展名。这里不调 handler.layoutKind：那一条是包内私有的，而本包不能反向 import handler
// （handler 那边要拿这一包的静态装配）。所以问的是表里**同一批函数**，不是第二把尺子——
// 表若换掉某一枚 owns，这一格与上面那条 kind 集合围栏会一起红。
func layoutOwnedExt(e string) bool {
	p := "t." + e
	return wordproc.Default().Supported(p) == nil || sheetproc.Owns(p) || slideproc.Owns(p)
}

// docPreviewShard 文档预览两条路（Markdown 与 PDF）住在的分片。
const docPreviewShard = "split/app.js/08-files-trace.js"

func TestStaticDocPreviewRouteWiredInThreePlaces(t *testing.T) {
	js := readStatic(t, docPreviewShard)
	handlerSrc := readRepoFile(t, "handler/file_handler.go")
	routesSrc := readRepoFile(t, "routes.go")

	// 阳性对照：三处读取都必须真的拿到内容，否则下面的「包含」判定在空串上恒假阳性。
	for name, src := range map[string]string{"app.js": js, "file_handler.go": handlerSrc, "routes.go": routesSrc} {
		if len(src) < 200 {
			t.Fatalf("%s 只读到 %d 字节，这一格的判定没有意义", name, len(src))
		}
	}
	if !strings.Contains(js, `'/files/doc?path='`) {
		t.Errorf("前端没有请求 files/doc（Markdown 预览的出口断了）：%s", docPreviewShard)
	}
	if !strings.Contains(handlerSrc, `r.Get(p+"/:id/files/doc", h.filesDoc)`) {
		t.Error("file_handler.go 没注册 files/doc —— 前端那点一下就是 404")
	}
	if !strings.Contains(routesSrc, `{"GET", "/api/ai/workers/:id/files/doc", "worker"}`) {
		t.Error("routes.go 的 RouteTable 没登记 files/doc（表↔装配审计对它空转）")
	}
}

// pdfShard 版式那格的 PDF 读者住在的分片。
// 按分片读而不是按整份 app.js 读：这一族的取字节路径（files/pdf）与另三族的取 JSON 路径
// （files/doc-layout）必须各自只有一处，整份语料比字符串会把另一族的合法命中算成自己人的。
const pdfShard = "split/app.js/08a-doc-pdf.js"

// TestStaticDocPdfBytesRouteWiredInThreePlaces 钉住文件头那两条（⑧ 与 ⑨）。
//
// ⑧：files/pdf 这条路此前只被一条旧形状的渲染函数间接请求过，三处里任何一处改名都不会有信号——
//
//	前端调了后端没注册 ⇒ 点开一条「加载失败」，而 RouteTable 的表↔装配审计只看已登记的行；
//	handler 注册了但 RouteTable 没登记 ⇒ 审计红，而那条审计报的是「缺登记」不是「预览坏了」。
//
// ⑨：PDF 不许进后端 layoutReaders 那张表。它进去之后两条路都返回 200，而 openDocLayout 先按扩展名
//
//	选渲染器、再按 bytes 选输入 ⇒ 谁赢取决于表里的次序，症状是「同一份文件有时是页面有时是别的」。
//
// 顺带禁旧形状回潮：旧那一版只造一枚 canvas（先把 pages 清空，再 appendChild 一次），
// 于是滚动条量的是空档，用户看到的正是「PDF 划不动翻页」；名字留着就说明有人又往那棵树上挂东西。
func TestStaticDocPdfBytesRouteWiredInThreePlaces(t *testing.T) {
	js := readStatic(t, pdfShard)
	handlerSrc := readRepoFile(t, "handler/file_handler.go")
	routesSrc := readRepoFile(t, "routes.go")
	previewSrc := readRepoFile(t, "handler/doc_preview.go")

	// 阳性对照：四份来源都得真的读到内容，否则这里的「包含 / 不包含」有一半在空串上恒真。
	for name, src := range map[string]string{"08a-doc-pdf.js": js, "file_handler.go": handlerSrc, "routes.go": routesSrc, "doc_preview.go": previewSrc} {
		if len(src) < 200 {
			t.Fatalf("%s 只读到 %d 字节，这一格的判定没有意义", name, len(src))
		}
	}

	if !strings.Contains(js, `'/files/pdf?path='`) {
		t.Errorf("PDF 读者没有请求 files/pdf（字节那一路的出口断了）：%s", pdfShard)
	}
	if !strings.Contains(handlerSrc, `r.Get(p+"/:id/files/pdf", h.filesPdf)`) {
		t.Error("file_handler.go 没注册 files/pdf —— 点开一份 PDF 就是 404")
	}
	if !strings.Contains(routesSrc, `{"GET", "/api/ai/workers/:id/files/pdf", "worker"}`) {
		t.Error("routes.go 的 RouteTable 没登记 files/pdf")
	}

	// 字节那一路不许同时去要 JSON：真去要了，症状是「页面空白而控制台里有 400」，
	// 而两条路都在同一份文件里，人只会先怀疑渲染器。
	if strings.Contains(js, "files/doc-layout") {
		t.Error("PDF 读者里去请求了 files/doc-layout —— 后端对一份 PDF 只会回「这一格没有对应的读者」")
	}
	// ⑨：后端那张表里出现 pdf，就等于同一份文件有两个读者。
	if strings.Contains(previewSrc, `{"pdf", `) {
		t.Error("layoutReaders 里多了 pdf：字节那一路与 JSON 那一路同时认领一份文件，谁赢取决于表次序")
	}

	// 旧形状的三枚名字不许回潮（整份语料比：它们本就该一处不剩）。
	app := readStatic(t, "app.js")
	for _, gone := range []string{"renderPdf", "fm-pdf-pages", "fm-pdf-bar"} {
		if strings.Contains(app, gone) {
			t.Errorf("前端还留着 %s：旧那一版只画一枚 canvas，那就是「划不动翻页」的形状本身", gone)
		}
	}
	// 反向对照：上面那三条禁句之所以有牙齿，是因为新形状的名字确实在语料里。
	// 新名字整族消失（分片被换掉）时，那三条禁句会在空语料上一直绿。
	for _, here := range []string{"fillDocPdf", "fmPdfBoxes", "fmPdfDraw"} {
		if !strings.Contains(app, here) {
			t.Errorf("语料里读不到 %s：这一格（含上面三条禁句）的判定已经没有对象了", here)
		}
	}
}

func TestStaticDocPreviewRendersWithSharedMd(t *testing.T) {
	js := readStatic(t, docPreviewShard)
	if !strings.Contains(js, "md(docMarkdownBody(d))") {
		t.Errorf("Markdown 预览没走共用的 md()，而是自造了一套渲染")
	}
	if !strings.Contains(js, `class="mowen-content md-preview"`) {
		t.Errorf("预览没挂进 .md-preview 那族样式：表格与引用块的样式宿主丢了")
	}
	// warnings 必须被画出来（后端原样递出，前端收起来就等于让用户猜这份预览准不准）。
	if !strings.Contains(js, "d.warnings") {
		t.Errorf("前端没读 warnings 字段：截断位置与「这格改不到」那几条会被静默吞掉")
	}
}

func TestStaticDocPreviewCopySaysNoConversion(t *testing.T) {
	js := readStatic(t, docPreviewShard)
	// 「正在转换」是外部转换器时代的文案；那条路已经不在这儿了，留着就是骗人。
	if strings.Contains(js, "正在转换") {
		t.Errorf("前端文案还在说「正在转换」，而 files/pdf 只做原样直传、files/doc 只做进程内解析")
	}
	// 正文那一路（files/doc → Markdown）此刻只收一种形状：旧版 .doc。
	// docx / Excel 那一族 / pptx 的清单不在这一行——它们由办公窗认领，形状与后端读者表同源，
	// 那一半由本文件下面几格拿 layoutReaderByName 与后端 layoutReaders 比。
	for _, re := range []string{`DOC_EXT_RE = /\.doc$/i`, `PDF_EXT_RE = /\.pdf$/i`} {
		if !strings.Contains(js, re) {
			t.Errorf("前端扩展名清单缺 %s —— 与后端实际支持的集合分叉，症状是点开出 400", re)
		}
	}
	// 三形不许回潮进这一条名单。这一格守的不是 400，是两枚宿主抢同一份文件：
	// 办公窗与弹窗共用同一套版式 machinery（08e/08f/08g 那 46 处按面取元素），
	// 一次只许一面活着；名单一放宽，同一份 docx 就同时归两条路，
	// 症状是在办公窗里改字号而画到那张看不见的弹窗纸上——两边都不报错。
	line := ""
	if at := strings.Index(js, "DOC_EXT_RE = "); at >= 0 {
		if nl := strings.Index(js[at:], "\n"); nl > 0 {
			line = js[at : at+nl]
		}
	} else {
		t.Fatal("读不到 DOC_EXT_RE 那一行：正文那一路的清单搬到别处去了，这一格要跟着搬")
	}
	if !strings.Contains(line, `\.doc$`) {
		t.Errorf("正对照失败：那一行连 .doc 都不收了（%q）——名单整条删掉的话，下面三条禁句会在空清单上一直绿", line)
	}
	for _, kind := range []string{"docx", "xlsx", "xls", "pptx"} {
		if strings.Contains(line, kind) {
			t.Errorf("正文那一路的名单还收 %s：%q —— 这一形已由办公窗认领，两处同时认领就是两枚宿主抢一次渲染", kind, line)
		}
	}
	for _, gone := range []string{"OFFICE_EXT_RE", "isOfficeFile"} {
		if strings.Contains(js, gone) {
			t.Errorf("前端还留着 %s：那个名字承诺的是「Office 文件都能预览」，而能力是一份点明了的扩展名清单", gone)
		}
	}
}

// reJSLayoutRow 前端渲染器表里那一行条目（从 `    docx: {` 到这一行的收尾 `}`）。
// 一行里没有嵌套的 `{}`（今天四行都是扁平的）——有了就会被这里截断，见 jsLayoutRows 那一段。
var reJSLayoutRow = regexp.MustCompile(`(?m)^    ([a-z]+): \{[^}]*\}`)

// reGoLayoutReader 后端路由表里那三条条目名（`	{"docx", …}`）。
// 只在 layoutReaders 那段里匹配：这一族的其余表不用这个形状（见下面对命中数的正对照）。
var reGoLayoutReader = regexp.MustCompile(`(?m)^\t\{"([a-z]+)", `)

// jsLayoutBlock 切出 LAYOUT_RENDERERS 那一段。
//
// 为什么要切而不是整篇扫：`^    name: {` 这个形状在 app.js 里不止这一张表有，
// 整篇扫会把别人的条目也算进「前端认的读者」，于是这条围栏因为读多了东西而红——
// 那种红会把人引去改表名，而错在判据自己。
func jsLayoutBlock(t *testing.T, js string) string {
	t.Helper()
	const head = "var LAYOUT_RENDERERS = {"
	at := strings.Index(js, head)
	if at < 0 {
		t.Fatalf("前端没有那张渲染器表（换读者的判据跑到别处去了）")
	}
	rest := js[at+len(head):]
	end := strings.Index(rest, "\n  };")
	if end < 0 {
		t.Fatalf("LAYOUT_RENDERERS 那张表的结尾读不到（缩进改了？判据要跟着搬）")
	}
	return rest[:end]
}

// namesOf 按正则收名字，去重后排序（比较集合而不是次序：两张表谁先列都行）。
func namesOf(t *testing.T, src string, re *regexp.Regexp, what string) []string {
	t.Helper()
	seen := map[string]bool{}
	var out []string
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		if !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	if len(out) == 0 {
		t.Fatalf("%s 里一条都没读到：判据本身读不到东西时，下面的集合比较会假绿", what)
	}
	sort.Strings(out)
	return out
}

// TestStaticDocLayoutReaderTablesMatch 版式那一格「认得哪些读者」这件事只有一处真相。
//
// 前端那张表（08e 的 LAYOUT_RENDERERS）按 kind 选渲染器，后端那张表（handler 的 layoutReaders）
// 按扩展名选读者。两张表分叉的两种症状都很难归因：
//
//	后端多一条 ⇒ 点开是空白一格（响应到了，没人渲染它）；
//	前端多一条 ⇒ 页签显形、点下去回 400（那一格压根没发出去）。
//
// 所以这里比的是**名字集合**，不是硬抄的几个字符串——抄那几个数等于把这条围栏变成第三张表。
//
// 2026-10-15 起这张表里有两类读者，所以判据是「后端读者 + 字节那一路」两半之和：
//
//	bytes: true ＝输入不是 files/doc-layout 的 JSON，而是原样字节（现在只有 pdf：
//	版面只有浏览器侧的 PDF.js 读得懂，Go 里没有任何东西能替它排一页）。
//
// 两半必须**不相交**：同一个扩展名既在后端那张表里、又在字节那一路里，就等于同一份文件有两条读法，
// 症状是「点开出的是另一套东西」，而两条路各自都返回 200——最难归因的那一类。
func TestStaticDocLayoutReaderTablesMatch(t *testing.T) {
	js := readStatic(t, "app.js")
	handlerSrc := readRepoFile(t, "handler/doc_preview.go")

	rows := jsLayoutRows(t, jsLayoutBlock(t, js))
	var front, bytesRows []string
	for k, row := range rows {
		front = append(front, k)
		if strings.Contains(row, "bytes: true") {
			bytesRows = append(bytesRows, k)
		}
	}
	sort.Strings(front)
	sort.Strings(bytesRows)
	back := namesOf(t, handlerSrc, reGoLayoutReader, "后端的 layoutReaders")

	// 正对照：后端那张表还在，且恰好三条（两边同时少一条而集合仍相等的写法要挡住）。
	if len(back) != 3 {
		t.Errorf("后端路由表有 %d 条，期望 3 条：%v", len(back), back)
	}
	// 字节那一路今天恰好一条、名字叫 pdf：判据里那条 `bytes: true` 一旦没人写（或被改名），
	// 这一格先红，而不是退化成「前端多出一条谁都不认的读者」。
	if strings.Join(bytesRows, ",") != "pdf" {
		t.Errorf("前端表里带 bytes: true 的读者是 %v，期望恰好一条 pdf（PDF 是唯一「浏览器出像素」的那一路）", bytesRows)
	}
	union := map[string]bool{}
	for _, k := range append(append([]string{}, back...), bytesRows...) {
		union[k] = true
	}
	if len(union) != len(back)+len(bytesRows) {
		t.Errorf("同一个名字既是后端读者又是字节读者（后端 %v / 字节 %v）——同一份文件就有了两条会打架的读法", back, bytesRows)
	}
	var want []string
	for k := range union {
		want = append(want, k)
	}
	sort.Strings(want)
	if strings.Join(front, ",") != strings.Join(want, ",") {
		t.Errorf("前端认的读者 %v 与「后端读者 %v + 字节那一路 %v」不同名", front, back, bytesRows)
	}

	// 扩展名到 kind 的那一步也必须核得住：它是**响应到达之前**唯一的判据（页签显不显形、
	// 状态栏先印哪句话都靠它），与表名分叉时页签会在没人渲染的扩展名上显形。
	// 那一串是 JS 正则字面量 /\.(docx|xlsx|...)$/i，所以这里要连反斜杠一起吃掉。
	exts := regexp.MustCompile(`var m = /\\\.\(([a-z|]+)\)\$/i`).FindAllStringSubmatch(js, -1)
	if len(exts) != 1 {
		t.Fatalf("整篇前端里这种「扩展名清单」有 %d 处，期望恰好一处（两处就是两把尺子，三处以上说明判据散开了）", len(exts))
	}
	got := strings.Split(exts[0][1], "|")
	sort.Strings(got)

	// 一对多的那几枚扩展名住在 LAYOUT_EXT_KIND（新版 Excel 五形共用 xlsx 那一行读者）。
	// 这张表必须被这条围栏一起核住，否则「加了一枚别名但正则没认它」与「正则认了但表里没映射」
	// 两种坏法都是静默的：前者页签永不开，后者 kind 落到没人渲染的那一枚。
	alias := jsExtKindMap(t, js)
	for _, e := range sortedAliasKeys(alias) {
		if !containsStr(got, e) {
			t.Errorf("别名表里的 .%s 没被那条扩展名正则认出来（映射写好了，门却开着不了）", e)
		}
		if e == alias[e] {
			t.Errorf("别名表里 %s: '%s' 是自己映射自己：与渲染器表同名的那些不该出现在这里，那是第二份出处", e, alias[e])
		}
		if _, ok := rows[alias[e]]; !ok {
			t.Errorf("别名表把 .%s 映射到 %q，而渲染器表里没有这一行（点开必然落进「kind 认不出来」那格报错）", e, alias[e])
		}
	}
	kindSet := map[string]bool{}
	for _, e := range got {
		if k, ok := alias[e]; ok {
			kindSet[k] = true
			continue
		}
		kindSet[e] = true
	}
	var mapped []string
	for k := range kindSet {
		mapped = append(mapped, k)
	}
	sort.Strings(mapped)
	if strings.Join(mapped, ",") != strings.Join(front, ",") {
		t.Errorf("扩展名经别名表映射出来的读者 %v 与渲染器表的键 %v 不同集合（正则清单：%v / 别名表：%v）",
			mapped, front, got, alias)
	}

	// 门与读者必须**两头**对齐（2026-10-27 补）。上面比的都是 kind 集合，因此漏得掉这一种坏：
	// .xls 在正则里没写、后端却已经认它——kind 集合照旧相等（xlsx 那一位读者本来就存在），
	// 页签却永远不显形；反过来（正则认了、三张 owns 都不认）是「页签开着一按 400」。
	// 两个方向都在这一格被钉住，因为这一族真实踩过前一种。
	for _, e := range got {
		if e == "pdf" {
			continue // 字节那一路：后端 layoutReaders 不许有它（文件头那条 ⑨），问了必然红
		}
		if !layoutOwnedExt(e) {
			t.Errorf("前端那条扩展名正则认下 .%s，后端三张 readers 表却都不认它（页签会显形，点下去必然 400）", e)
		}
	}
	// 反向只问 Excel 这一位读者：它一次报出两路清单（OOXML 五形 + 旧版 .xls），
	// 而 .xls 那一路正是「后端早就有读者、门却开着不了」的那一枚。docx/pptx 两族没有这种
	// 一对多的清单可对照（各自的 family 是 nil，拒绝语按 kind 那一枚列），列在这儿就成了假表。
	for _, e := range append(sheetproc.Family(), sheetproc.LegacyFamily()...) {
		if !containsStr(got, e) {
			t.Errorf("sheetproc 认 .%s 而那条扩展名正则里没有它：页签永不开，而这一点下去本来画得出", e)
		}
	}

	// 阳性对照：别名表自己那五枚必须真的被读出来，否则上面的定义域/值域两条可以在空表上一直绿。
	if jsExtKindMap(t, sampleExtKindMap)["xlsm"] != "xlsx" {
		t.Fatal("阳性对照失败：LAYOUT_EXT_KIND 的行切法失效了（读不出 xlsm→xlsx）")
	}
	// 旧版二进制那一枚单独点名：它是这张表里唯一「扩展名与 kind 不同族」（一边是 BIFF8、
	// 一边是 OOXML）的映射，读丢了不会让上面任何一条集合比较变红——正则里的 xls 会当成
	// 「直读渲染器表 xlsx」而那张表确实有 xlsx 那一行，两条判据都在形状上放过它。
	if alias["xls"] != "xlsx" {
		t.Errorf("别名表没把 .xls 映射到 xlsx（读到 %q）：旧版二进制点开就落进「kind 认不出来」那一支", alias["xls"])
	}

	// 别名表必须真的被那条函数走上去。只比两张表的形状会漏掉这一种坏：
	// 表照旧写着、查找改回 `LAYOUT_RENDERERS[m[1].toLowerCase()]`——于是 .xlsm 的页签
	// 按正则开了，落进的却是「kind 认不出来，整格报错」那一支。
	if !strings.Contains(js, "LAYOUT_EXT_KIND[ext]") {
		t.Errorf("layoutReaderByName 没有走那张别名表（扩展名直读渲染器表，五形必然落进没人渲染的那一枚）")
	}

	// 阳性对照：把「字节那一路」原封种回一段样表时必须认得出来，否则上面那条集合比较
	// 可以在 bytes 判据完全空转的情况下一直绿。
	if !strings.Contains(jsLayoutRows(t, sampleLayoutRows)["pdf"], "bytes: true") {
		t.Fatal("阳性对照失败：样表里那条 bytes: true 没被认出来（行切法失效了）")
	}

	// 退役的名字不许留下：isDocxFile 承诺的是「只有 Word 有版式」，而现在判据是那张表。
	if strings.Contains(js, "isDocxFile") {
		t.Errorf("前端还留着 isDocxFile：那个名字承诺的是「版式只有 docx 有」")
	}
}

// sampleLayoutRows 喂给上面那条阳性对照的样表：形状与 08e 那张表逐字一致（四格缩进、多行的一行、
// 以及 bytes 那一条）。
const sampleLayoutRows = `
    docx: {
      title: '大纲', render: fillDocPaper,
    },
    pdf: {
      title: '页面', render: fillDocPdf, bytes: true,
    },
`

// sampleExtKindMap 喂给上面那条阳性对照的样表：形状与 08e 那一行逐字一致（单行、成对的冒号）。
const sampleExtKindMap = `var LAYOUT_EXT_KIND = { xlsm: 'xlsx', xlt: 'xlsx' };`

// reJSExtKindPair 别名表里的一对（`xlsm: 'xlsx'`）。
var reJSExtKindPair = regexp.MustCompile(`([a-z]+): '([a-z]+)'`)

// jsExtKindMap 把 LAYOUT_EXT_KIND 那一行切成「扩展名 → kind」。
//
// 按行切而不是整篇扫：`x: 'y'` 这个形状在 app.js 里到处有，整篇扫会把别人的表算成别名表，
// 于是值域那条判据会在一份根本不存在的一对多映射上一直绿。
// 读不到任何一对时直接 Fatal：与 jsLayoutRows 同一条规矩——判据读不到东西不许绿。
func jsExtKindMap(t *testing.T, src string) map[string]string {
	t.Helper()
	const head = "var LAYOUT_EXT_KIND = {"
	at := strings.Index(src, head)
	if at < 0 {
		t.Fatal("前端没有那张别名表（新版 Excel 五形的映射跑到别处去了）")
	}
	body := src[at:]
	if end := strings.Index(body, "};"); end >= 0 {
		body = body[:end]
	}
	out := map[string]string{}
	for _, m := range reJSExtKindPair.FindAllStringSubmatch(body, -1) {
		out[m[1]] = m[2]
	}
	if len(out) == 0 {
		t.Fatal("别名表里一对都没读到：判据读不到东西时不许绿")
	}
	return out
}

// sortedAliasKeys 别名表键名的升序清单（包内已有的 sortedKeys 收的是 map[string]bool，这里不能复用）。
func sortedAliasKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// jsLayoutRows 把渲染器表切成「条目名 → 那一行的文本」。
//
// 为什么按行切：这张表里有两类读者，判据要能只看某一行的字段（bytes: true），
// 整张表一把抓会把「pdf 那一路是字节的」判成「这张表里出现过 bytes 字样」——
// 那种判据在任何一路被改名后仍然绿。
//
// 行内不许再嵌套 `{}`（今天四行都是扁平的）；哪天有人往里塞一枚对象，这里读到的行会被截断，
// 于是那条 `bytes` 判据静默失效——上面那格阳性对照就是防这一手的第二个出处。
func jsLayoutRows(t *testing.T, src string) map[string]string {
	t.Helper()
	rows := map[string]string{}
	for _, m := range reJSLayoutRow.FindAllStringSubmatch(src, -1) {
		rows[m[1]] = m[0]
	}
	if len(rows) == 0 {
		t.Fatal("渲染器表里一行都没读到：判据读不到东西时不许绿")
	}
	return rows
}

// layoutUnit 每个 kind「纸面上的一个单位」在产出侧的那一节：HTML 出处＋这一节的身份属性，
// 以及前端名单读的那枚属性（docx 是空串：它的名单从纸面上捡标题段，按 data-anchor 配对）。
//
// 三族共用版式那一格之后，左边那栏与纸面靠属性配对、滚动计数靠类名，所以这两样必须来自
// **同一个元素**，而且两侧读的必须是**同一个名字**——各自在文件里到处比一遍字符串是不够的
// （见台账里那两枚变异 M3 / M9）。
//
// pdf 故意不在这张表里：它没有 Go 产出侧。那枚 `data-page` 与 `.wp-pdf-page` 都是 08a 自己在
// 浏览器里造的（PDF.js 只给 viewport，页面壳由这一族写），所以「两侧同名」这件事只有一侧——
// 拿这张表去比它，比的是自己抄自己的字符串。它的配对与编号由 e2e 在真页面上量（见 run_pdf_scroll.sh）。
var layoutUnit = map[string]struct {
	producer string // 相对 src/internal
	attr     string
	jsAttr   string // 前端 getAttribute 里读的那一枚（不带 ="）
}{
	"docx": {"../wordproc/impl/docx_html.go", `data-section="`, ""}, // 一节纸
	"xlsx": {"../sheetproc/html.go", `data-sheet="`, "data-sheet"},  // 一张表
	"pptx": {"../slideproc/html.go", `data-slide="`, "data-slide"},  // 一张幻灯片
}

var reUnitClass = regexp.MustCompile(`class="([^"]*)"`)
var reClsAssign = regexp.MustCompile(`cls(?: \+=| :=) "([^"]+)"`)

// unitClassTokens 那一个单位根节点上挂的类名。
// 两种写法都收：类名直接写在同一行的 class="…" 里（docx / xlsx），或先装进 cls 变量再由
// %s 落笔（pptx 把 hidden 那一枚拼在类名里）。收不到东西就 Fatalf——判据读不到时不许绿。
func unitClassTokens(t *testing.T, prod, attr, rel string) []string {
	t.Helper()
	lines := strings.Split(prod, "\n")
	root := -1
	for i, l := range lines {
		if strings.Contains(l, attr) {
			root = i
			break
		}
	}
	if root < 0 {
		t.Fatalf("%s 的产出侧 %s 里没有任何一行带着 %s（配对的那一节没了）", attr, rel, attr)
	}
	set := map[string]bool{}
	collect := func(s string) {
		for _, tk := range strings.Fields(s) {
			if !strings.Contains(tk, "%") { // class="%s" 这种整段来自变量的写法，由上面那段补
				set[tk] = true
			}
		}
	}
	for _, m := range reUnitClass.FindAllStringSubmatch(lines[root], -1) {
		collect(m[1])
	}
	for i := root - 1; i >= 0 && i > root-7; i-- { // cls 变量的出处就在落笔之前那几行
		for _, m := range reClsAssign.FindAllStringSubmatch(lines[i], -1) {
			collect(m[1])
		}
	}
	if len(set) == 0 {
		t.Fatalf("%s：产出侧第 %d 行那一个单位根节点读不出类名（class 的写法变了？判据要跟着搬）", rel, root+1)
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// TestStaticDocLayoutNavKeysMatchHTMLProducers 前端表里那把钥匙必须落在产出侧「同一个元素」上。
//
// 为什么值得单钉一枚：这类分叉不会让任何一侧报错——querySelectorAll 回空 NodeList，
// 名单于是画不出来（或每一行都配不到节点、点下去什么也不动），而纸面内容照旧齐全。
// 「版式预览能打开、左边那一栏是空的」就是这样一条只会由人眼发现的缺陷。
func TestStaticDocLayoutNavKeysMatchHTMLProducers(t *testing.T) {
	js := readStatic(t, "app.js")
	table := jsLayoutBlock(t, js)
	var kinds []string
	for k := range layoutUnit {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds) // map 的遍历次序随机：判据红不红不该取决于这一轮先查哪一个
	readers := 0        // 走「名单配对」的读者数——它们每一路都必须问导航层要一次尺子
	for _, kind := range kinds {
		u := layoutUnit[kind]
		prod := readRepoFile(t, u.producer)
		// 前端这一行：`  xlsx: { title: '工作表', sel: '.ws-sheet', …`
		row := regexp.MustCompile(`(?m)^    ` + kind + `: \{[^}]*\}`).FindString(table)
		if row == "" {
			t.Fatalf("前端渲染器表里没有 %s 那一条", kind)
		}
		sel := regexp.MustCompile(`sel: '\.([a-z-]+)'`).FindStringSubmatch(row)
		if len(sel) != 2 {
			t.Fatalf("%s：那一条没有 sel 或写法变了（判据要跟着搬）：%s", kind, row)
		}
		classes := unitClassTokens(t, prod, u.attr, u.producer)
		if !strIn(classes, sel[1]) {
			t.Errorf("%s：前端 sel=.%s 不在产出侧那一个单位根节点的类名里（%v）——"+
				"按它数「第几个」量的不是那些节", kind, sel[1], classes)
		}
		// 名单配对读的那枚属性必须与产出侧同名：不同名时每行都配不到节点，
		// 症状是「名单列出来了、点下去什么也不动」，而两半各自都看着没错。
		if u.jsAttr != "" {
			if !strings.Contains(u.attr, u.jsAttr+`="`) {
				t.Fatalf("%s：layoutUnit 这张判据表自己就不自洽（attr=%q jsAttr=%q）", kind, u.attr, u.jsAttr)
			}
			// 只许读一次：配对那一处（fmGridMatch / fmDeckMatch）是唯一读者。
			// 多了＝有人又抄了一遍属性名（台账 M14 那条同理，只是抄的是属性不是类名），
			// 抄的那一处改名字时两处都不报错，症状只是状态栏一直报次序；
			// 少了＝配对读的已经不是产出侧那枚属性，每行都配不到节点。
			if n := strings.Count(js, `getAttribute('`+u.jsAttr+`')`); n != 1 {
				t.Errorf("%s：语料里 getAttribute('%s') 出现 %d 次，应当恰好 1 次（名单配对那一处）——"+
					"产出侧发的就是这枚属性，第二处就是第二个出处", kind, u.jsAttr, n)
			}
			// 带编号属性的那一家（pptx）：编号必须读的就是配对这一枚。名字不同就是两个出处，
			// 而 fmNavNo 从此永远回落到次序——撞过闸的那份会报「第 4 张」说的却是文件的第 6 张。
			if num := regexp.MustCompile(`num: '([a-z-]+)'`).FindStringSubmatch(row); len(num) == 2 {
				if num[1] != u.jsAttr {
					t.Errorf("%s：表里 num='%s' 与产出侧的配对属性 %s 不同名（fmNavNo 读的是纸面上不存在的属性）",
						kind, num[1], u.jsAttr)
				}
			}
		}
		// 渲染器本体也得真的存在：函数名写错时 querySelectorAll 不会替你报错。
		fn := regexp.MustCompile(`render: ([A-Za-z_$][\w$]*)`).FindStringSubmatch(row)
		if len(fn) != 2 || !strings.Contains(js, "function "+fn[1]+"(") {
			t.Errorf("%s：渲染器 %v 在语料里没有声明（分片改名或漏插？）", kind, fn)
			continue
		}
		// 名单用的那把尺子只能有一把：取单位根节点必须问导航层要 sel（fmNavUnitSel），
		// 不许在自己的分片里抄类名。抄了之后的分叉不报错——每一行都配不到纸面节点，
		// 点下去什么也不动。docx 那一路不在其列：它的纸面由翻页机器在管，本来就直接摸 .wp-sec。
		//
		// 这一条按「整份语料里有几次调用」来钉，不按渲染器函数体切：渲染器把取节点这一步
		// 交给自己的 helper（fmGridItems / fmDeckItems），按函数体切会切在 helper 之前，
		// 于是把两个真在问尺子的读者判成红——这条判据自己就先红过一轮，就是这么来的。
		if u.jsAttr == "" {
			continue
		}
		readers++
	}
	if got := strings.Count(js, "querySelectorAll(fmNavUnitSel())"); got != readers {
		t.Errorf("语料里 querySelectorAll(fmNavUnitSel()) 出现 %d 次，而走名单配对的读者有 %d 个——"+
			"少一次就是有一路自己抄了类名（两把尺子分叉时页面不报错，名单每一行都配不到节点）", got, readers)
	}
	// 尺子自己也得真的从表里取数：把它写成 return '.ws-sheet' 之后，调用点看着完全正常，
	// 而 pptx 那一路从此按 xlsx 的类名数「第几张」——名单永远配不到节点。
	acc := regexp.MustCompile(`function fmNavUnitSel\(\)\s*\{[^}]*\}`).FindString(js)
	if acc == "" {
		t.Fatal("读不到 fmNavUnitSel 的函数体（写法变了？判据要跟着搬）")
	}
	if !strings.Contains(acc, "FmNavState.nav.sel") {
		t.Errorf("fmNavUnitSel 没有从导航状态里取 sel（%s）——它就是那把尺子的唯一出处", acc)
	}
	if strings.ContainsAny(acc, `"'`) {
		t.Errorf("fmNavUnitSel 的函数体里出现了引号字面量（%s）——尺子的出处被写死成某一家类名了", acc)
	}
}

func strIn(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// TestGateWarningSentencesHaveNoKnobAdvice 撞闸那句警告只能指一条**真做得到**的路。
//
// max_rows / max_cols / max_slides / max_shapes、以及段落那一路的 MaxParagraphs 都只是 Go 侧
// Options 的字段，而版式这一条端点的三个调用点传的全是零值 Options——产品里没有任何路径能设它。
// 于是「要看全部就抬高 max_rows」在屏幕上是一条执行不了的指令（2026-10-15 那四句一起改口）。
// 这一枚负责不让它回潮，判的是**字符串字面量**而不是整份文件：字段名写在代码与注释里合法
// （那是那份 Options 自己的出处），只有出现在给人的话里才非法。
var gateSentenceFiles = []string{
	"../sheetproc/html.go", "../sheetproc/sheetproc.go",
	"../slideproc/html.go", "../slideproc/slideproc.go",
	"../wordproc/impl/docx_html.go",
	"handler/doc_preview.go",
	// pptx 段落样式那一条通道（deck）搬到了同包的另一片，它同样往页面递话，所以一起扫。
	"handler/doc_preview_deck.go",
}

// reGoStringLit 取 Go 源码里的双引号字面量（跳过反斜杠转义，不跨行）。
var reGoStringLit = regexp.MustCompile(`"(?:[^"\\n]|\.)*"`)

func knobNamedLiterals(src string) []string {
	var out []string
	for _, lit := range reGoStringLit.FindAllString(src, -1) {
		if strings.Contains(lit, "max_") {
			out = append(out, lit)
		}
	}
	return out
}

func TestGateWarningSentencesHaveNoKnobAdvice(t *testing.T) {
	handler := readRepoFile(t, "handler/doc_preview.go")
	// 前提本身也钉一条：三个调用点仍是零值 Options。哪天真把旋钮接到了端点上，
	// 这条会红——那时「不许在话里指旋钮」这一条该跟着放宽，而不是把闸门拆了。
	for _, call := range []string{
		`RenderHTML(abs, wspi.RenderOptions{})`,
		`sheetproc.Render(abs, sheetproc.Options{})`,
		`slideproc.Render(abs, slideproc.Options{})`,
	} {
		if !strings.Contains(handler, call) {
			t.Errorf("版式的调用点不再传零值 Options（读不到 %s）——这条围栏的前提变了，按上面那段决定要不要放宽", call)
		}
	}
	scanned := 0
	for _, rel := range gateSentenceFiles {
		src := readRepoFile(t, rel)
		lits := reGoStringLit.FindAllString(src, -1)
		scanned += len(lits)
		for _, lit := range knobNamedLiterals(src) {
			t.Errorf("%s：递给页面的字符串里点了一条没有出口的旋钮 %s", rel, lit)
		}
	}
	if scanned < 200 {
		t.Fatalf("正对照失败：这几份文件只认出 %d 段字符串字面量，正则大概没跟上写法", scanned)
	}
	// 阳性对照：那句话原封种回来时必须被认出，否则整条判据可以在空转。
	if got := knobNamedLiterals(`out.Warn("行超过闸：自第 3 行起没画。要看全部就抬高 max_rows，或把这张表切小。")`); len(got) != 1 {
		t.Fatalf("阳性对照失败：种下去的那一句没被认出（%v）", got)
	}
	// 阴性对照：注释与代码里的字段名不算（否则这一条会拦着正常的 Options 文档）。
	if got := knobNamedLiterals("// 要看全部就抬高 max_rows\nconst maxRows = 3000\n"); len(got) != 0 {
		t.Fatalf("阴性对照失败：注释/代码里的字段名被判成非法（%v）", got)
	}
}

// ─────────────────────── ⑦ 网格那一族的 CSS 只许碰文件头点名的那三样界面量 ───────────────────────
//
// 2026-10-15 用真 Chromium 量出来的两种坏法，都不是编译期能看见的，也不是 Go 侧单测能看见的
// （单测只有字节，没有布局），所以钉在 CSS 这一侧：
//   ① 数据格带了竖直内距、或整张表继承了本站排正文的行距 ⇒ 文件写 15 磅的行画成 26.47px，
//      整张表比 Excel 高一截，而读侧的数一条都没错；
//   ② 表没带总宽 ⇒ 浏览器只在 <table> 的 width 不是 auto 时才真走 table-layout:fixed，
//      于是文件写 42 字符的那一列画成 370px 而不是 299px。②那一条的判据住在 internal/sheetproc
//      （TestTableWidthMatchesItsColumns 拿产物自己那些列对账），这里钉①。
//
// 为什么钉「只许三样」而不是钉一组期望值：这一族的分工写的是「文件里的数住 inline」，
// 任何一条新的界面量落进 CSS 都是第二个出处，而它坏的时候没人会怀疑到全局样式头上。
// 所以文件头那三条例外必须逐条真在文件里，且除此之外不许出现尺寸。
const gridCSSRel = "static/split/style.css/24-doc-grid.css"

// 数据格那一支里，凡是「会替文件决定长什么样」的量都不许出现（界面量只有那三条例外）。
var gridCellForbidden = []string{"width", "height", "min-width", "max-width", "font-size", "line-height"}

type fenceCSSRule struct {
	sel   string
	decls [][2]string
}

// reFenceCSSComment 整段注释（含跨行）。切规则之前必须先剥掉它：文件头那一段里写着
// 「.ws-cell 的 padding」这样的字样，留着就会被当成一条声明。
var reFenceCSSComment = regexp.MustCompile(`(?s)/\*.*?\*/`)

func fenceCSSRules(t *testing.T, src, rel string) []fenceCSSRule {
	t.Helper()
	if strings.Contains(src, "@media") || strings.Contains(src, "@supports") {
		t.Fatalf("%s 里有 @media/@supports：这一枚围栏那套「按 } 切」的读法不认嵌套，" +
			"要么改成逐层读，要么把这一族挪进不嵌套的写法，别让它静默少扫", rel)
	}
	var out []fenceCSSRule
	for _, chunk := range strings.Split(reFenceCSSComment.ReplaceAllString(src, ""), "}") {
		li := strings.LastIndex(chunk, "{")
		if li < 0 {
			continue
		}
		var d [][2]string
		for _, line := range strings.Split(chunk[li+1:], ";") {
			k, v, found := strings.Cut(strings.TrimSpace(line), ":")
			if !found {
				continue
			}
			d = append(d, [2]string{strings.ToLower(strings.TrimSpace(k)), strings.TrimSpace(v)})
		}
		out = append(out, fenceCSSRule{sel: strings.Join(strings.Fields(chunk[:li]), " "), decls: d})
	}
	if len(out) < 6 {
		t.Fatalf("%s 只认出 %d 条规则，切法大概失效了（正对照）", rel, len(out))
	}
	// 反向自查：剥注释那一步要是没剥干净（上一版用的那条 C 注释正则一碰到注释里的 / 就整段失配，
	// 于是选择子里躺着半截文件头，三条判据全部落空还全绿），这里当场判红。
	for _, r := range out {
		if strings.Contains(r.sel, "/*") || strings.Contains(r.sel, "*/") ||
			strings.Contains(r.sel, "：") || strings.Contains(r.sel, "。") {
			t.Fatalf("%s 认出的选择子里还有注释残片（[%s]）——判据吃的不是真声明", rel, r.sel)
		}
	}
	return out
}

// fenceHostScopes 文档面这一族 CSS 规则的两代作用域前缀。老写法只钉文件弹窗那一格
// （#fmBodyLayout），新写法把它与办公窗那一格并成一条（:is(#fmBodyLayout,#ofLayout)）。
// 两代都要认：围栏读的是盘上的 CSS，改天再回成任一代都不该让判据静默落空。
const fenceHostScopePair = ":is(#fmBodyLayout,#ofLayout) "

// fenceSelParts 把一条选择子按顶层逗号切成几段，**不**切圆括号里面的逗号。
// 为什么不能退回 strings.Split(sel, ",")：并入宿主之后规则长成
// ":is(#fmBodyLayout,#ofLayout) .ws-cell"，按字面逗号切会把一条规则切成
// ":is(#fmBodyLayout" 与 "#ofLayout) .ws-cell" 两截——切完每一截都不等于 ".ws-cell"，
// 于是三条判据全落空，而落空的样子与「CSS 里真的没写」一模一样（假阴性）。
func fenceSelParts(sel string) []string {
	var out []string
	depth, start := 0, 0
	for i, r := range sel {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, sel[start:i])
				start = i + 1
			}
		}
	}
	return append(out, sel[start:])
}

// fenceStripHost 削掉一段复合选择子开头的作用域前缀，返回剩下的那一截（已去空白）。
// 不削的话比对的是 "#fmBodyLayout .ws-cell" 这样一个串，永远不等于 ".ws-cell"——
// 上一版围栏就是这么三条全落空的。
func fenceStripHost(p string) string {
	p = strings.TrimSpace(p)
	if rest, ok := strings.CutPrefix(p, fenceHostScopePair); ok {
		return strings.TrimSpace(rest)
	}
	if rest, ok := strings.CutPrefix(p, "#fmBodyLayout "); ok {
		return strings.TrimSpace(rest)
	}
	return p
}

// cellRuleSel 这一条选择子是不是打在数据格上：`.ws-cell` 本体与它的伪类算，
// 而坐标槽那三枚（.ws-row-head / .ws-col-head / .ws-corner）不算——它们是 Excel 的界面。
func cellRuleSel(sel string) bool {
	for _, part := range fenceSelParts(sel) {
		p := fenceStripHost(part)
		if p == ".ws-cell" || strings.HasPrefix(p, ".ws-cell:") {
			return true
		}
	}
	return false
}

// sheetRuleSel 这一条是不是**就**打在表格容器上（末段精确等于 .ws-sheet，不含伪类与后代）。
// 原来这里是 `r.sel == "#fmBodyLayout .ws-sheet"` 一句字面比对：宿主并入之后那条规则的
// 写法变了，字面比对会静默不命中，而 line-height 这一条判据一旦不命中就等价于「CSS 没写」——
// 正对照在下方 TestGridCssTouchesOnlyTheThreeDocumentedInsets 末尾那句点名里兜住。
func sheetRuleSel(sel string) bool {
	for _, part := range fenceSelParts(sel) {
		if fenceStripHost(part) == ".ws-sheet" {
			return true
		}
	}
	return false
}

func TestGridCssTouchesOnlyTheThreeDocumentedInsets(t *testing.T) {
	rules := fenceCSSRules(t, readRepoFile(t, gridCSSRel), gridCSSRel)
	saw := map[string]bool{}
	for _, r := range rules {
		for _, d := range r.decls {
			k, v := d[0], d[1]
			switch {
			case cellRuleSel(r.sel) && strIn(gridCellForbidden, k):
				t.Errorf("%s 在数据格那一支里写了 %s:%s——文件里的数就有第二个出处了"+
					"（要加例外就同时改文件头那三条例外）", gridCSSRel, k, v)
			case cellRuleSel(r.sel) && (k == "padding-top" || k == "padding-bottom") && !isCssZero(v):
				t.Errorf("%s 给数据格写了 %s:%s——竖直内距自己就把行高顶高（本机量的坏法：15 磅画成 26.47px）",
					gridCSSRel, k, v)
			case cellRuleSel(r.sel) && k == "padding" && !cellPaddingKeepsRows(v):
				t.Errorf("%s 数据格的 padding:%s 竖直分量不是 0，等于往行高上写尺寸", gridCSSRel, v)
			case cellRuleSel(r.sel) && k == "padding" && isCssZero(v):
				// 全 0 也判例外没兑现：文件头承诺的是「Excel 每格左右留约 2px」。
				t.Errorf("%s 数据格 padding:%s 左右也归零了，与文件头那条例外（约 2px 内距）不符", gridCSSRel, v)
			case cellRuleSel(r.sel) && k == "padding" && !isCssZero(v):
				saw["padding"] = true
			case cellRuleSel(r.sel) && k == "vertical-align" && v == "bottom":
				saw["vertical-align"] = true
			case sheetRuleSel(r.sel) && k == "line-height":
				f, ok := cssRatio(v)
				// normal 不算过关：本机量的那一枚就是 normal，雅黑下它把 20px 的行顶成 22px。
				// 1.3 这条线来自「缺省行高 15 磅 ÷ 缺省字号 11 磅 ≈ 1.36」——只有比它小，
				// 文件里写的那一个数才是先到的那一个。
				if !ok || f <= 0 || f > 1.3 {
					t.Errorf("%s .ws-sheet 的 line-height:%s 不作数（要一个 ≤1.3 的实数）：继承来的行距会替文件决定行高",
						gridCSSRel, v)
				} else {
					saw["line-height"] = true
				}
			}
		}
	}
	// 三条例外逐条点名：少任何一条，文件头那句话就成了空话（功能↔描述一致）。
	for _, want := range []string{"padding", "vertical-align", "line-height"} {
		if !saw[want] {
			t.Errorf("%s 里找不到文件头承诺的那条例外 %s——要么补回来，要么改文件头那句话", gridCSSRel, want)
		}
	}
}

func isCssZero(v string) bool { return strings.TrimSpace(v) == "0" }

// cellPaddingKeepsRows padding 简写的竖直分量（第一个数，或四数写法的第一/第三个）必须是 0。
func cellPaddingKeepsRows(v string) bool {
	parts := strings.Fields(v)
	if len(parts) == 0 {
		return false
	}
	if isCssZero(parts[0]) {
		return true
	}
	if len(parts) >= 4 {
		return isCssZero(parts[2])
	}
	return false
}

// cssRatio 无单位的行距倍数（1.2 / 120%）；px、normal 这类不是倍数，回 false。
func cssRatio(v string) (float64, bool) {
	v = strings.TrimSpace(v)
	if strings.HasSuffix(v, "%") {
		f, err := strconv.ParseFloat(strings.TrimSuffix(v, "%"), 64)
		return f / 100, err == nil
	}
	if strings.ContainsAny(v, "a-zA-Z") {
		return 0, false
	}
	f, err := strconv.ParseFloat(v, 64)
	return f, err == nil
}
