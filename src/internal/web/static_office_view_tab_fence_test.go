package web

// static_office_view_tab_fence_test.go — 办公窗里'那一枚钮按下去落不落得盘'这一族的契约围栏。
//
// 这是 static_office_view_fence_test.go 的同族另一半：那一份钉两枚宿主怎么接上、回显读的是不是
// 文件里那条声明（编号 ①~⑥），这一份钉写侧那几族与页面上的入口／说法是否一致（编号 ⑦~⑫、⑱，
// 编号连续不重排）。切在段落边界而不是往体量围栏登记 allowlist，是因为这两族问的确实是两件事：
// 前一份坏了是'画错了'，这一份坏了是'按下去没反应，或页面说了一句假话'。
//
// '视图'那一页那一族（⑬⑭⑮）住在同目录的 static_office_view_skin_fence_test.go：
// 加完它这一份就顶到 1,000 行的体量闸，而它问的确实是另一句话——那一页改的是看法，不是文件。
//
// 七格各钉一件：
//  ⑦ '这一形的这一排按下去落不落得盘'必须与后端写侧的格式闸同判。写侧现在是两族：
//     docx 走 wordproc（格式/排版/结构三族，"开始"那排工具栏吃的就是它），
//     xlsx / pptx 走 docproc 的 CapPatch（只改已有格子的值／已有段落的文字，字节级 splice）。
//     这一格钉两头：一是"开始"那一排与 wordproc 同判，二是 CapPatch 那条通道在页面上
//     必须有一个真入口、且'这一份改不改得动'只从后端那条响应来（JS 里不许再算一遍）。
//  ⑧ docx "布局／插入"两页的键名必须在写侧那张字段表里（现问 toolimpl.PageFieldKeys()，不抄清单），
//     那张表里每一枚也都要在页面上有对应控件。
//  ⑨ 说明表与控件表要按 (形, 页) 成对：长了控件的那一页不许留着点名它的那句话，
//     而两张说明表里每一枚键都必须真的还能被某一形读到——读不到的那枚是句死话。
//  ⑩ 说明句里对某一形下的"写侧"断言必须现问注册表（TestStaticOfficeTabNotesMatchRegistryClaims）。
//  ⑪ docx 那两族字段（字符 16 枚 + 段落 21 枚）必须全部有**直接格式那一路**的页面入口，且在那一路里
//     每一枚只有一个入口：08f 那条共用工具栏画的那批 + 15e 在'开始'那一页补的那批，两头与 toolimpl
//     那两张表逐字对齐。（'设计'那一页也发同名的字段，但它写的是 w:docDefaults 另一个宿主、读的是
//     defaults 另一个源，所以它不归这一格管——那一页由 ⑯ 单独钉，住在 static_office_docx_default_fence_test.go。）
//  ⑫ pptx 的'幻灯片放映'那一页（15f）改的是视图而不是文件：它一枚补丁都不发、名单与序号现问
//     导航口径、覆盖层每一枚门牌都在办公 markup 里，且换文件与换形两路都收放映、Esc 不冒泡。
//  ⑱ xlsx 的'开始'那一页（15h）走 sheetproc 的样式写侧：每一枚 JS 发出的字段名必须与 handler 那份
//     cellStyleFields 现问的清单对上（不抄），canStyle 只从版式响应来（前端不再按扩展名判一遍），
//     且 builder 交空数组时 paint 必须回假——15b 的可见性判据在 paint 假时会退回只读回显行，
//     任何'留一条亮着的空行'的写法就是那条口径破的第一道缝。
//
// 'pptx 的'开始'那一页'与色块读数那一族（⑲⑳）住在同目录的
// static_office_deck_style_fence_test.go：加完 ⑱ 这一份就顶到 1,000 行的体量闸，
// 而它问的确实是另一句话——那两格钉的是 deck 那一条通道与两形共用的那枚颜色读数。
//
// 与那一份同一条自我约束：这里不抄任何"期望值清单"，比的都是两侧现读的集合。
// 共用的读者（jsCode / officeJs / jsBlock / jsFnBody）与九片名单（officeShards）住在那一份文件里，
// 建表与逐形名单的读者（officeCtlBuilderFns / officeCtlBuilderKeys / officeTabsPerKind /
// splitOfficePairKey / officePatchKeys）这一份与那一族（⑬⑭⑮）共用——搬格时把读者留下了。

import (
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/docproc"
	dpi "github.com/mowen/mowen-go/src/internal/docproc/spi"
	toolimpl "github.com/mowen/mowen-go/src/internal/tool/impl"
	"github.com/mowen/mowen-go/src/internal/web/handler"
	"github.com/mowen/mowen-go/src/internal/wordproc"
)

// officeJsAll 九片拼成一份代码。⑦ 要问的那几个函数分住在两片里（xlsx 的回车那一排在 15c、
// pptx 的改字在 15e），逐片拼一遍比在调用点各抄一份'哪个函数住哪一片'可靠——
// 那份清单同样会随挪片落后，而落后之后这一格只会在'函数读不到'上 Fatal，报的是切法不是形状。
func officeJsAll(t *testing.T) string {
	t.Helper()
	var b strings.Builder
	for _, sh := range officeShards {
		b.WriteString(officeJs(t, sh))
		b.WriteString("\n")
	}
	return b.String()
}

// reKindCompare JS 里那一枚'按形判'的写法（kind === 'docx' 与 kind !== 'docx' 两式都吃）。
var reKindCompare = regexp.MustCompile(`kind\s*[!=]==\s*'(docx|xlsx|pptx)'`)

// TestStaticOfficeKnobGateMatchesBackendWriteSide 钉文件头那一条 ⑦。
//
// 写侧现在有两族，两族的尺子都住在后端，而页面上各有各的出口：
//
//	wordproc（docx 的格式／排版／结构）——出口是 08f 那条挂在'开始'那一排的工具栏；
//	CapPatch（xlsx 的一格 / pptx 的一段）——出口是公式栏回车与'插入'那一页那枚钮。
//
// 三件事必须同时成立，缺一件都是页面上说不出口的那种错：
//
//	① '开始'那一排挂不挂，必须与 wordproc 的格式闸同判：JS 说有而后端顶回来 = 按下去回 400，
//	  后端认而 JS 不挂 = 一份改得动的 docx 在这一窗里成了只读。
//	② 后端有 CapPatch 的那一形，页面上必须真有一个入口指向 officePatchSend，
//	  而且那枚入口必须**挂在得到的一页上**（功能区某一页的 builder 引用它，或主体那一路有调用点）；
//	  通道接通了而界面说不出那一格，等于留了个暗参数。
//	③ '这一份文件改不改得动'只从版式响应里那枚 canPatch 来（layoutEnvelope 当场 Pick）。
//	  JS 若按 kind 或扩展名再算一遍就有了第二把尺子，分叉的形状是'输入框能打字，发出去回一句不支持'。
func TestStaticOfficeKnobGateMatchesBackendWriteSide(t *testing.T) {
	ribbon := officeJs(t, officeShards[1])
	skel := officeJs(t, officeShards[0])
	kinds := map[string]bool{}
	for _, m := range regexp.MustCompile(`([a-z]+): 'of-kind-`).FindAllStringSubmatch(skel, -1) {
		kinds[m[1]] = true
	}
	wordWrite := map[string]bool{}
	patchWrite := map[string]bool{}
	for k := range kinds {
		// 问的是两张注册表**此刻**的答案（各用与 handler 里同一句 Pick），不是第二把尺子：
		// 合成一个只带扩展名的假名字问 wordproc，再按扩展名问 docproc 的 CapPatch 那一格。
		wordWrite[k] = wordproc.Default().Supported("t."+k) == nil
		_, perr := docproc.Default().Pick(dpi.CapPatch, dpi.Ext(k))
		patchWrite[k] = perr == nil
	}

	// ① '开始'那一排：与 wordproc 同判。
	got := map[string]bool{}
	for _, m := range regexp.MustCompile(`kind === '([a-z]+)'`).FindAllStringSubmatch(
		jsFnBody(t, ribbon, "officeHomeHasControls", "15b-office-ribbon.js"), -1) {
		got[m[1]] = true
	}
	for k := range kinds {
		if got[k] != wordWrite[k] {
			t.Errorf("%s：功能区'开始'那一排挂不挂=%v，后端 wordproc 的格式闸认它=%v —— "+
				"两边不一致时那一排按下去必然 400，或者改得动的文件在这一窗里成了只读", k, got[k], wordWrite[k])
		}
	}
	// 正对照：两头都必须非空（全 false 时上面那条循环会在'后端零写侧'这一假设下假绿）。
	if len(got) == 0 || len(kinds) < 3 {
		t.Fatalf("正对照失败：officeHomeHasControls 认出 %d 形、进窗名单 %d 形", len(got), len(kinds))
	}
	anyWord := false
	for k := range wordWrite {
		if wordWrite[k] {
			anyWord = true
		}
	}
	if !anyWord {
		t.Fatal("正对照失败：三形里没有一形有 wordproc 写侧——那时上面那条循环全在比 false==false")
	}

	// ② 有 CapPatch 且**只能靠它**的每一形都要有一个真入口，而那个入口只走 officePatchSend 这一个出口。
	// '且只能靠它'与 handler 那句分家同判（doc_preview.go：wordproc.Pick 报错才走 docFormatTextPatch）：
	// docx 在 docproc 那格也声明了 CapPatch，但它的 patch 数组在这条 HTTP 入口上根本走不到——
	// 它的写侧是 wordproc 那三族，出口是 08f 那条工具栏与 15e 那两页控件（上面 ① 已经钉过）。
	entry := map[string]string{"xlsx": "officeCellCommit", "pptx": "officeCtlPptxRewrite"}
	all := officeJsAll(t)
	onlyPatch := 0
	for k := range kinds {
		if !patchWrite[k] || wordWrite[k] {
			continue
		}
		onlyPatch++
		fn, has := entry[k]
		if !has {
			t.Errorf("%s：后端有 CapPatch 那一格，这一窗里却没有指向它的入口——通道接通了而页面上说不出，就是暗参数", k)
			continue
		}
		body := jsFnBody(t, all, fn, "办公窗这一族")
		if !strings.Contains(body, "officePatchSend(") {
			t.Errorf("%s 那一形的入口 %s() 没走 officePatchSend：它自己拼 body 就是 patch 那几枚键名的第二个出处", k, fn)
		}
	}
	if onlyPatch < 2 {
		t.Fatalf("正对照失败：只有 %d 形是靠 CapPatch 这一条改动的（entry 那张表大概已经对不上注册表）", onlyPatch)
	}

	// ②' 上面那一圈只证明'入口函数存在且走对了出口'。它证明不了'页面上按得到它'：
	// 把 'pptx:插入' 从 OFFICE_TAB_CTL_BUILDERS 里整行删掉，officeCtlBuildPptx 与它那枚 onclick 都还在、
	// 都还走 officePatchSend，那一圈照旧全绿——而 pptx 的文字在这一窗里再也没有任何地方能改
	// （变异台账 G1 那一格就是这么活下来的）。所以按两类出口分别问一次可达性：
	//   · 长在功能区那一排的入口：那一形必须在表里有某一页，且那一页的 builder 函数体引用这枚入口；
	//   · 长在主体里的入口（xlsx 的公式栏）：表里没有它，就问'除了自己的定义之外还有没有调用点'。
	// 两张清单的成员不是抄来的：下面那条对照现问注册表，某一形改成'靠 CapPatch 却哪张清单都不在'就红。
	ribbonEntry := map[string]string{"pptx": "officeCtlPptxRewrite"}
	bodyEntry := map[string]string{"xlsx": "officeCellCommit"}
	builders := officeCtlBuilderFns(t)
	for k := range kinds {
		if !patchWrite[k] || wordWrite[k] {
			continue
		}
		if ribbonEntry[k] != "" || bodyEntry[k] != "" {
			continue
		}
		t.Errorf("%s 只靠 CapPatch 改动，却不在任何一张入口清单里（ribbonEntry / bodyEntry 都没有它）："+
			"要么页面上根本没有那一枚入口，要么这一格正在读一份对不上注册表的成员表", k)
	}
	for k, fn := range ribbonEntry {
		wired := 0
		for key, bfn := range builders {
			if !strings.HasPrefix(key, k+":") {
				continue
			}
			if strings.Contains(jsFnBody(t, all, bfn, "15e-office-docx-tabs.js"), fn) {
				wired++
			}
		}
		if wired == 0 {
			t.Errorf("%s 的 CapPatch 入口 %s() 没有挂在任何一页上（OFFICE_TAB_CTL_BUILDERS 里没有 %s:某页 那一格，"+
				"或那一格的 builder 不再引用它）：函数还在，但页面上没有一处按得动它", k, fn, k)
		}
	}
	for k, fn := range bodyEntry {
		// 定义那一处也写成 `fn(`（`function officeCellCommit() {`），同一条数会把它也算进去，所以门槛是 2。
		if strings.Count(all, fn+"(") < 2 {
			t.Errorf("%s 的 CapPatch 入口 %s() 在五片里除了自己的定义以外没有任何调用点："+
				"这一窗里改不动那一格，而后端那条通道接通着", k, fn)
		}
	}
	outlet := jsFnBody(t, all, "officePatchSend", "办公窗这一族")
	for _, key := range []string{"patch", "anchor", "new_text"} {
		if !strings.Contains(outlet, key+":") {
			t.Errorf("officePatchSend 的 body 里没有 %s：那几枚键名的唯一出处断了——抄第二处的第一天就是它与后端分叉的那天，"+
				"而分叉不报错：请求照发，后端回一句'patch 里一条改写都没有'", key)
		}
	}

	// ③ canPatch 只有一个来源：版式响应。凡写着它的行，不许同时按形再判一次。
	lines := 0
	for _, l := range strings.Split(all, "\n") {
		if !strings.Contains(l, "canPatch") {
			continue
		}
		lines++
		if reKindCompare.MatchString(l) {
			t.Errorf("这一行把 canPatch 与按形判据写在了一起（%s）：'这一份文件有没有定点改写引擎'是后端按文件当场答的，"+
				"JS 再算一遍就是第二把尺子，分叉的样子是'输入框能打字，发出去回一句不支持'", strings.TrimSpace(l))
		}
	}
	if lines < 3 {
		t.Fatalf("正对照失败：五片里只有 %d 行提到 canPatch（读法失效？还是响应那条链断了？）", lines)
	}
	if !strings.Contains(skel, "= !!(d && d.canPatch)") {
		t.Error("15 片里找不到'canPatch 从版式响应取'那一句：这一枚现在是从哪儿来的？")
	}
	// 另一面：OfficeView.state 里不许再留一枚按形现算的'改不改得动'。曾经那枚 editable 就是这样——
	// 没有人读它，而接通 CapPatch 之后它的字面意思也假了；死了的判据比没有更坏，因为它看着像一条尺子。
	if strings.Contains(skel, "editable: kind ===") {
		t.Error("OfficeView.state 里又长出一枚 editable（按形现算的'可编辑'）：读它的人是谁？" +
			"没有读者就是第二把尺子，有读者就与后端那枚 canPatch 打架")
	}
}

// reOfficeCtlKey 15e 两张页面表里的一枚字段键（`{ key: 'page_w_pt', group: …`）。
var reOfficeCtlKey = regexp.MustCompile(`\{ key: '([a-z_0-9]+)'`)

// reOfficeCtlButton fmFmtButton 的派发名（`fmFmtButton({ key: 'of-br-page', …`）。
// 那一族不是后端字段，是'哪枚钮被按了'的标签，所以它必须带 of- 前缀（见下面那条判据）。
var reOfficeCtlButton = regexp.MustCompile(`fmFmtButton\(\{ key: '([^']+)'`)

// reOfficeCtlBuilder OFFICE_TAB_CTL_BUILDERS 里的一行分派（`    'docx:布局': officeCtlBuildLayout,`）。
// 值那一侧是函数名（标识符，不带引号），所以引号只可能落在键上——注释里的中文不会被读成条目。
// 值也要读出来（第 2 组）：⑦ 那一条'入口挂不挂得上页面'问的就是这一枚函数名，
// 只读键的那一份读不出'某一行的 builder 此刻引用了谁'。
// 旧的判据读的是 officeTabCtlBuilder 函数体里那一层层 `tab === '布局'`：那张表就是把它们换掉的，
// 再按分派语句读就是钉着一份已经不存在了的形状。
var reOfficeCtlBuilder = regexp.MustCompile(`(?m)^\s*'([^']+)':\s*(\w+),`)

// reOfficeKindNote OFFICE_TAB_NOTE_KIND 里的一行（`    'xlsx:插入': '……',`）。
// 这一张表的键带着冒号与引号，reOfficeNoteKey 那一条读不了它（那条不允许键里有冒号）：
// 拿它读点名的表会把 'xlsx 拆成 xlsx 一枚键，于是每一枚点名句都被当成通用句——两种形状就此混掉。
var reOfficeKindNote = regexp.MustCompile(`(?m)^\s*'([^']+)':\s*'`)

// reOfficeNoteKey 说明表里一枚键名（一行的开头到冒号之间）。
// 必须**按键名比**而不是按子串比：OFFICE_TAB_NOTE 里有'页面布局'，
// 拿 strings.Contains 查'布局'会命中它——于是 xlsx 那一页的旧话会把 docx 同一页的新控件判成假话。
var reOfficeNoteKey = regexp.MustCompile(`(?m)^\s*([^:'\s]+):`)

// officeNoteKeys 切出说明表里每一枚键（去掉外面可能带的引号）。
func officeNoteKeys(blk string) map[string]bool {
	keys := map[string]bool{}
	for _, m := range reOfficeNoteKey.FindAllStringSubmatch(blk, -1) {
		keys[strings.Trim(m[1], "'")] = true
	}
	return keys
}

// jsArrayBlock 切出 `var NAME = [` 到与之配对的 `\n  ];` 那一段。
// 单独一个函数而不是给 jsBlock 加参数：那张表读到哪一行是这片文件的形状决定的，
// 传一个'结尾锚'进共用切法，调用点就各自抄了一份缩进当配置——出错时报的还是 jsBlock 那句话。
func jsArrayBlock(t *testing.T, src, decl, what string) string {
	t.Helper()
	at := strings.Index(src, decl)
	if at < 0 {
		t.Fatalf("%s 读不到 %s（改名或挪片了？判据的锚点要跟着搬）", what, decl)
	}
	rest := src[at:]
	end := strings.Index(rest, "\n  ];")
	if end < 0 {
		t.Fatalf("%s 里 %s 的结尾读不到（缩进变了？判据要跟着搬）", what, decl)
	}
	return rest[:end]
}

// TestStaticOfficeDocxPageKeysMatchWriteSide 钉文件头那一条 ⑧。
//
// '布局'那一页递回去的每一枚键，另一端住在 Go 里（impl 的 wordPageFields 那张表，
// 与 word_typeset 工具共用）。分叉有两个方向，两种都不报错：
//
//	页面写了表里没有的名字 ⇒ 后端那句'未知字段'把整条请求顶回去，用户看到的是点了没反应；
//	表里新增了字段而页面没跟上 ⇒ 那一档在 Word 里改得、在这一窗里说不出（暗参数）。
//
// 所以两头都比：**现问** toolimpl.PageFieldKeys()（那张表自己报的清单），而不是抄一份 21 个名字。
// 抄的那份会落后，而落后的清单在测试里比代码更可信——那是最难查的假绿。
func TestStaticOfficeDocxPageKeysMatchWriteSide(t *testing.T) {
	const what = "15e-office-docx-tabs.js"
	tabs := officeJs(t, officeShards[4])
	enumBlk := jsArrayBlock(t, tabs, "var OFFICE_PAGE_ENUMS = [", what)
	numBlk := jsArrayBlock(t, tabs, "var OFFICE_PAGE_NUMS = [", what)
	got := map[string]int{}
	for _, blk := range []string{enumBlk, numBlk} {
		for _, m := range reOfficeCtlKey.FindAllStringSubmatch(blk, -1) {
			got[m[1]]++
		}
	}
	// 同一枚键在两里各出现一次也算分叉（下拉与数字框对同一档各画一枚，回显与落盘就会各读各的）。
	var dup []string
	for k, n := range got {
		if n > 1 {
			dup = append(dup, k)
		}
	}
	if len(dup) > 0 {
		sort.Strings(dup)
		t.Errorf("15e 的页面表里有重复键 %v：两枚控件写同一档时，回显读的是其中一枚、发回去的是另一枚", dup)
	}

	want := map[string]bool{}
	for _, k := range toolimpl.PageFieldKeys() {
		want[k] = true
	}
	var unknown, missing []string
	for k := range got {
		if !want[k] {
			unknown = append(unknown, k)
		}
	}
	for k := range want {
		if _, has := got[k]; !has {
			missing = append(missing, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		t.Errorf("15e 递的这几枚键不在 wordPageFields 里：%v —— 后端会整条请求顶回去，页面上是'点了没反应'", unknown)
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Errorf("wordPageFields 里这几枚键'布局'一页没有控件：%v —— 那一档在 Word 里改得、在这一窗里说不出", missing)
	}
	// 正对照：两张表都必须真的读出东西（读空时上面两个集合都是空，判据恒绿）。
	if len(got) < 20 || len(want) < 20 {
		t.Fatalf("正对照失败：15e 认出 %d 枚页面键、后端表报 %d 枚", len(got), len(want))
	}

	// '插入'那一页的九枚钮发的是派发名，不是后端字段：它们必须带 of- 前缀。
	// 混进后端字段名的话，这一格就出现第二种'按得动但发错东西'的坏法而无人问。
	buttons := reOfficeCtlButton.FindAllStringSubmatch(tabs, -1)
	if len(buttons) < 5 {
		t.Fatalf("正对照失败：只认出 %d 枚 fmFmtButton，切法大概失效了", len(buttons))
	}
	for _, m := range buttons {
		if !strings.HasPrefix(m[1], "of-") {
			t.Errorf("钮的派发名 %q 不带 of- 前缀：它会与后端字段名同一个拼法，看不出'派发'与'字段'的区别", m[1])
		}
	}

	// 画了控件的那一页必须真的发得出请求：只造 DOM 不发一次 = 假旋钮（用户裁定的那一条口径）。
	calls := strings.Count(tabs, "fmFmtSend(")
	if calls < 2 {
		t.Errorf("15e 里 fmFmtSend( 只出现 %d 次：那一页挂了一排控件却几乎不发请求，就是按得动的假旋钮", calls)
	}

	// '这一页有控件'与'这一页还要说一句做不到'成不成对，住在下面那一格：
	// TestStaticOfficeTabCtlPagesMatchNotes 按 (形, 页) 走一遍 officeTabNoteText 的实际查表次序，
	// 而这一格只管键名与后端那张字段表。两格各管一件事，这里不重复读说明表。
}

// TestStaticOfficeTabNotesMatchRegistryClaims 钉文件头那一条 ⑩。
//
// 说明句里那句'xlsx 零写入'/'pptx 后端没有写侧'以前是真的（2026-11-02 接通 CapPatch 之前），
// 现在它是假话——而它不会编译失败、也不会让任何请求变红，只会让用户照着那句话放弃一次能成的编辑。
// 这一格因此不许那些句子消失，只许它们与注册表**现问出来的**答案对上：
//
//	一句里点名某一形并写着'零写入 / 没有写侧' ⇒ 该形此刻必须两头都没有写侧；
//	一句里点名某一形并写着'只改…' ⇒ 该形此刻必须**在这条 HTTP 出口上**靠 CapPatch 改动
//	（注册表声明了它，且 wordproc 没先把这一形接走——docx 声明了 CapPatch 却走不到）。
//
// kinds 现读 OFFICE_RIBBON_TABS 那张表（不在这里抄三形清单），正对照则要求上面两类断言各至少
// 被核到一次——抄错句子时那一圈可以在'一句都没命中'上假绿。
func TestStaticOfficeTabNotesMatchRegistryClaims(t *testing.T) {
	ribbon := officeJs(t, officeShards[1])
	kinds := map[string]bool{}
	for _, m := range reTabList.FindAllStringSubmatch(
		jsBlock(t, ribbon, "var OFFICE_RIBBON_TABS = {", "15b-office-ribbon.js"), -1) {
		kinds[m[1]] = true
	}
	if len(kinds) < 3 {
		t.Fatalf("正对照失败：OFFICE_RIBBON_TABS 只认出 %d 形", len(kinds))
	}
	var sentences []string
	for _, blk := range []string{
		jsBlock(t, ribbon, "var OFFICE_TAB_NOTE = {", "15b-office-ribbon.js"),
		jsBlock(t, ribbon, "var OFFICE_TAB_NOTE_KIND = {", "15b-office-ribbon.js"),
	} {
		for _, m := range regexp.MustCompile(`: '([^']+)'`).FindAllStringSubmatch(blk, -1) {
			sentences = append(sentences, m[1])
		}
	}
	if len(sentences) < 6 {
		t.Fatalf("正对照失败：两张说明表只读出 %d 句话，切法大概失效了", len(sentences))
	}

	// 两头都问一次：wordproc 的格式写侧 + docproc 的 CapPatch 定点改写。
	// 问的是注册表此刻的答案（不是'这条通道存不存在'的历史叙述）——句子与注册表分叉的
	// 那一天就是这一格变红的那一天，而它在页面上没有任何症状。
	//
	// 第三枚 patchOnly 承重：'那条通道只改…'这种句子说的不是'docproc 那格里有没有声明 CapPatch'，
	// 而是'从这一窗的出口发出去的那条 patch 数组走不走得到它'。docx 在 docproc 那格**也**声明了
	// CapPatch（registry_test 那条清单可查），可 handler 那句分家是 wordproc.Pick 成功就不看 patch
	// （doc_preview.go，另有 TestDocxPathDoesNotTakePatchBranch 钉着），所以把那句'只改格子里已有的值'
	// 安到 docx 头上是句假话——而只问 patchable 的判据读不出它（变异台账 J1 就是这么活下来的）。
	patchOnly := map[string]bool{}
	full := map[string]bool{}
	for k := range kinds {
		_, perr := docproc.Default().Pick(dpi.CapPatch, dpi.Ext(k))
		hasPatch := perr == nil
		patchOnly[k] = hasPatch && wordproc.Default().Supported("t."+k) != nil
		full[k] = wordproc.Default().Supported("t."+k) == nil || hasPatch
	}
	// 正对照：必须至少有一形是'只靠 CapPatch'的，否则上面那枚 patchOnly 全 false，
	// '只改'那条腿会在'谁的句子都不许写'上假绿。
	onlyPatch := 0
	for k := range kinds {
		if patchOnly[k] {
			onlyPatch++
		}
	}
	if onlyPatch < 1 {
		t.Fatalf("正对照失败：三形里没有一形是'只靠 CapPatch 改动'的（%v）——那条'只改…'判据此刻在禁止所有人说话", patchOnly)
	}
	checkedDeny, checkedOnly := 0, 0
	for _, s := range sentences {
		for k := range kinds {
			if !strings.Contains(s, k) {
				continue
			}
			if strings.Contains(s, "零写入") || strings.Contains(s, "没有写侧") {
				checkedDeny++
				if full[k] {
					t.Errorf("说明句写着 %q，可注册表此刻说 %s 有写侧——那句话会把一次改得动的编辑劝回去", s, k)
				}
			}
			if strings.Contains(s, "只改") {
				checkedOnly++
				if !patchOnly[k] {
					t.Errorf("说明句写着 %q，可 %s 在这一窗的出口上走不到 CapPatch 那条通道"+
						"（要么注册表没声明它，要么 wordproc 先接走了这一形，patch 数组根本不被读）——那句话指向一条不存在的出口", s, k)
				}
			}
		}
	}
	if checkedDeny+checkedOnly < 2 {
		t.Fatalf("正对照失败：这些句子里只核到 %d+%d 条对某一形写侧下的断言——句子改写之后这一格已经在空转",
			checkedDeny, checkedOnly)
	}
}

// officeCtlBuilderFns 现读'哪一形的哪一页由哪位 builder 造'那张表，返回 形:页 -> builder 函数名。
// 名单只在这一处读：15b 的可见性判据、下面这一格、以及页面上那一排钮问的都是同一张表。
// 切不出任何一行时 Fatal 而不是返回空表：⑦ 那条'入口必须挂在页面上'的判据在空表上会永远不红。
func officeCtlBuilderFns(t *testing.T) map[string]string {
	t.Helper()
	blk := jsBlock(t, officeJs(t, officeShards[4]), "var OFFICE_TAB_CTL_BUILDERS = {", "15e-office-docx-tabs.js")
	out := map[string]string{}
	for _, m := range reOfficeCtlBuilder.FindAllStringSubmatch(blk, -1) {
		out[m[1]] = m[2]
	}
	if len(out) < 3 {
		t.Fatalf("正对照失败：OFFICE_TAB_CTL_BUILDERS 只读出 %d 格（切法大概失效了，或那张表刚被清空）", len(out))
	}
	return out
}

// officeCtlBuilderKeys 那张表里'哪一形的哪一页长了真控件'的键名清单（形如 docx:布局）。
// 是上面那一份的投影，不再单独切一遍表：两处切法迟早对同一行给出不同答案。
func officeCtlBuilderKeys(t *testing.T) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for k := range officeCtlBuilderFns(t) {
		out[k] = true
	}
	return out
}

// officeTabsPerKind 现读三形各自的页签名单（同样不抄'哪几枚页签'这份清单）。
func officeTabsPerKind(t *testing.T) map[string][]string {
	blk := jsBlock(t, officeJs(t, officeShards[1]), "var OFFICE_RIBBON_TABS = {", "15b-office-ribbon.js")
	out := map[string][]string{}
	for _, m := range reTabList.FindAllStringSubmatch(blk, -1) {
		var names []string
		for _, q := range reQuoted.FindAllStringSubmatch(m[2], -1) {
			names = append(names, q[1])
		}
		out[m[1]] = names
	}
	if len(out) < 3 {
		t.Fatalf("正对照失败：OFFICE_RIBBON_TABS 只读出 %d 形", len(out))
	}
	return out
}

// splitOfficePairKey 把'形:页'那类键拆成两半；不含冒号或任一半为空则 ok=false。
func splitOfficePairKey(key string) (string, string, bool) {
	i := strings.Index(key, ":")
	if i <= 0 || i == len(key)-1 {
		return "", "", false
	}
	return key[:i], key[i+1:], true
}

// hasTab 一枚页签在不在那一形的名单里。
func hasTab(names []string, tab string) bool {
	for _, n := range names {
		if n == tab {
			return true
		}
	}
	return false
}

// TestStaticOfficeTabCtlPagesMatchNotes 钉文件头那一条 ⑨。
//
// '这一形的这一页有能落盘的控件'住在 15e 那张 builder 表里，'这一页还要不要说一句本版做不到'
// 住在 15b 那两张说明表里，而 officeTabNoteText 的查表次序是**先按形点名、再按页签通用、最后回落**。
// 三处任一处落后都不报错，只长出自相矛盾或死话：
//
//	新加一页控件而忘了删那句旧话 ⇒ 那一页一排按得动的钮，配一句'这一页落不了盘'；
//	页签改了名 ⇒ 点名那一枚再也查不到，静默退到通用那一句（症状只是'说法变模糊'）；
//	某一形所有页都长了控件 ⇒ 通用表里那一枚键谁也用不上，还留在源码里骗下一个人；
//	builder 表里多出一格而页签名单没有它 ⇒ of-tab-ctl 亮不起来，那一排控件永远画不出。
//
// 所以这一格按**每一形每一页**走一遍实际查表次序，记下每句话被谁读到：
// 只有'这一页没有控件'时那两张表才会被读到；一张表里每一枚键都必须至少被一对 (形,页) 读到一次，
// 而长了控件的那一对不许命中任何键。判据不抄'哪几页该有句话'——它按两张表与名单现推。
func TestStaticOfficeTabCtlPagesMatchNotes(t *testing.T) {
	const what = "15b-office-ribbon.js"
	tabs := officeTabsPerKind(t)
	ctl := officeCtlBuilderKeys(t)
	generic := officeNoteKeys(jsBlock(t, officeJs(t, officeShards[1]), "var OFFICE_TAB_NOTE = {", what))
	kindBlk := jsBlock(t, officeJs(t, officeShards[1]), "var OFFICE_TAB_NOTE_KIND = {", what)
	kindNote := map[string]bool{}
	for _, m := range reOfficeKindNote.FindAllStringSubmatch(kindBlk, -1) {
		kindNote[m[1]] = true
	}
	// 正对照：两张说明表与 builder 表都得读出东西——读空时下面那两条循环会在空集上恒绿。
	if len(generic) < 5 || len(kindNote) < 1 {
		t.Fatalf("正对照失败：通用说明表 %d 枚键、点名说明表 %d 枚键", len(generic), len(kindNote))
	}

	genericJob := map[string]int{}
	kindJob := map[string]int{}
	for kind, names := range tabs {
		for _, tab := range names {
			key := kind + ":" + tab
			if ctl[key] {
				// 这一页走 of-tab-ctl：那两张表里不许留着点名它的键。
				if kindNote[key] {
					t.Errorf("'%s'一页已经长了真控件，OFFICE_TAB_NOTE_KIND 里却还留着它那一句话："+
						"一排按得动的钮配一句'这一页落不了盘'，是这一窗里最难查的自相矛盾", key)
				}
				continue
			}
			if kindNote[key] {
				kindJob[key]++
				continue // 点名的那句盖掉通用那句（officeTabNoteText 的次序）
			}
			if generic[tab] {
				genericJob[tab]++
			}
		}
	}
	// ① 点名表每一枚键必须对得上某一形的某一页（页签改名之后旧键就成了一句永远读不到的话）。
	for key := range kindNote {
		kind, tab, ok := splitOfficePairKey(key)
		if !ok || !hasTab(tabs[kind], tab) {
			t.Errorf("OFFICE_TAB_NOTE_KIND 的键 %q 不对应任何一形的页签：那句话永远查不到，会静默退到通用那一句", key)
			continue
		}
		if kindJob[key] == 0 {
			t.Errorf("OFFICE_TAB_NOTE_KIND 的键 %q 谁也读不到：那一页此刻已经有控件，或那一形根本进不了这一窗", key)
		}
	}
	// ② 通用表每一枚键必须还有活干：至少一对 (形,页) 走到它——既没控件、也没被点名句盖掉。
	for tab := range generic {
		if genericJob[tab] == 0 {
			t.Errorf("OFFICE_TAB_NOTE 里的'%s'现在谁也读不到：三形里列着这一页的那些，"+
				"要么已经长了真控件、要么有按形点名的那句话——这一枚键是句死话（删掉它，或说明它服务哪一形）", tab)
		}
	}
	// ③ 反向：builder 表每一格都得是一形真有的页签，否则那一排控件画不到屏上。
	for key := range ctl {
		kind, tab, ok := splitOfficePairKey(key)
		if !ok || !hasTab(tabs[kind], tab) {
			t.Errorf("OFFICE_TAB_CTL_BUILDERS 里的 %q 不是任何一形的页签：那一排的控件永远不会被画上（页签改了名？15e 的键要跟着搬）", key)
		}
	}
}

// reOfficeCharParaLit 一条补丁片段：`char: { … }` / `para: { … }` / `patch: { … }` 后面那对花括号。
// 08f 那六张按钮表把'按钮长什么样'与'点下去发什么字段'写进同一行，靠的就是这一式；
// 只认花括号里没有再套花括号的那些枚——真嵌套了就先算读不到，宁可这格 Fatal 也不要静默少比一枚键。
var reOfficeCharParaLit = regexp.MustCompile(`\b(?:char|para|patch): \{([^{}]*)\}`)

// reOfficeApplyLit fmFmtApplyChar({ … }) / fmFmtApplyPara({ … }) 直接递进去的那对花括号。
// 字号步进、左缩增减、'本段前分页'那几枚都走这一式：它们没有表可挂，键名就写在调用点上。
var reOfficeApplyLit = regexp.MustCompile(`\bfmFmtApply(?:Char|Para)\(\{([^{}]*)\}`)

// reOfficeLitKey 补丁片段里的一枚字段名（`bold: true` 的左半边）。
var reOfficeLitKey = regexp.MustCompile(`([a-z][a-z_0-9]*)\s*:`)

// officePatchKeys 从一段代码里读出每一枚被当补丁发出去的字段名。
func officePatchKeys(code string) map[string]bool {
	got := map[string]bool{}
	for _, m := range reOfficeCharParaLit.FindAllStringSubmatch(code, -1) {
		for _, k := range reOfficeLitKey.FindAllStringSubmatch(m[1], -1) {
			got[k[1]] = true
		}
	}
	for _, m := range reOfficeApplyLit.FindAllStringSubmatch(code, -1) {
		for _, k := range reOfficeLitKey.FindAllStringSubmatch(m[1], -1) {
			got[k[1]] = true
		}
	}
	return got
}

// TestStaticOfficeCharParaKeysMatchWriteSide 钉文件头那一条 ⑪。
//
// ⑧ 比的是'布局'那一页与 wordPageFields，而 docx 另两族字段（字符 16 枚、段落 21 枚）此前没人问：
// 08f 那条共用工具栏只画了它自己那 10 枚字符 + 8 枚段落，剩下的 19 枚在后端改得动，
// 而在这一窗里没有任何入口——那就是'工具与模型能写、界面上说不出'的暗参数。
// 15e 在 docx'开始'那一页补了一排（OFFICE_START_* 那三张表），这一格因此两头都问：
//
//	表里有、页面上没有 ⇒ 那一档在 Word 里改得、在这一窗里说不出（这一格抓的就是它长回去）；
//	页面上发了、表里没有 ⇒ 后端那句'char 里没有这些字段'整条顶回，用户看到的是点了没反应。
//
// 判据两头吃的都是**现读**的集合：后端那两张表由 toolimpl.CharFieldKeys()/ParaFieldKeys() 自报，
// 页面上那些枚由 JS 的补丁字面量与那三张表切出来。没有一枚期望值是手抄的。
// 再钉一条'直接格式那一路一枚字段只许有一个入口'：同一枚在两处各画一枚控件时，回显读的是其中一处、
// 发回去的是另一处，那正是 ⑧ 里'重复键'那条判据在字符/段落这两族上的同一件事。
// 只有**同一路**才算重复：'设计'那一页（15g）发的 default_char / default_para 写的是 w:docDefaults
// 另一个宿主，officePatchKeys 那两条式子（char:/para: 字面量与 fmFmtApplyChar/Para 调用点）读不到它，
// 所以它不会把这一格判红，也不该被这一格判红——那一页的字段名、族别与回显源由 ⑯ 钉。
func TestStaticOfficeCharParaKeysMatchWriteSide(t *testing.T) {
	const what = "15e-office-docx-tabs.js"
	tabs := officeJs(t, officeShards[4])
	bar := officeJs(t, "split/app.js/08f-doc-edit.js")

	// 页面上发出去的：08f 那条工具栏 + 办公窗五片里所有补丁字面量。
	sent := officePatchKeys(bar)
	for _, sh := range officeShards {
		for k := range officePatchKeys(officeJs(t, sh)) {
			sent[k] = true
		}
	}
	// '开始'那一排补的十九枚：三张表各按 key 读（它们不发字面量，键名在表里）。
	start := map[string]bool{}
	for _, decl := range []string{
		"var OFFICE_START_PARA_NUMS = [", "var OFFICE_START_CHAR_NUMS = [", "var OFFICE_START_BOOLS = [",
	} {
		for _, m := range reOfficeCtlKey.FindAllStringSubmatch(jsArrayBlock(t, tabs, decl, what), -1) {
			start[m[1]] = true
		}
	}
	for k := range start {
		sent[k] = true
	}

	want := map[string]bool{}
	for _, k := range append(toolimpl.CharFieldKeys(), toolimpl.ParaFieldKeys()...) {
		want[k] = true
	}

	var dark, bogus []string
	for k := range want {
		if !sent[k] {
			dark = append(dark, k)
		}
	}
	for k := range sent {
		if !want[k] {
			bogus = append(bogus, k)
		}
	}
	sort.Strings(dark)
	sort.Strings(bogus)
	if len(dark) > 0 {
		t.Errorf("后端改得动而这一窗画不出的字段：%v —— 模型与 word_format/word_typeset 都能写它们，"+
			"界面上却说不出（暗参数）。补控件，或说明为什么不补", dark)
	}
	if len(bogus) > 0 {
		t.Errorf("页面上发的这几枚不在 wordCharFields/wordParaFields 里：%v —— 后端会整条顶回去，"+
			"症状是'点了没反应'，而提示条都不会出现", bogus)
	}

	// 一枚字段只许一个入口：'开始'那一排补的必须是工具栏没画的，否则两处控件写同一档。
	var twice []string
	for k := range start {
		if officePatchKeys(bar)[k] {
			twice = append(twice, k)
		}
	}
	sort.Strings(twice)
	if len(twice) > 0 {
		t.Errorf("15e 的'开始'补充排与 08f 那条工具栏写的是同一批字段：%v —— 同一枚两处控件时"+
			"回显读一处、发回另一处，先撞的就是'改了没生效'那一种错", twice)
	}

	// 正对照：三头都必须真读出东西，否则上面三条循环在空集上恒绿。
	if len(want) < 30 || len(start) < 19 || len(sent) < 30 {
		t.Fatalf("正对照失败：后端两张表 %d 枚、'开始'补充排 %d 枚、页面合计 %d 枚",
			len(want), len(start), len(sent))
	}
}

// reOfficeDollarId 一片 JS 里取办公窗门牌的写法（$('#ofShow') 与 $('#ofShowPrev') 那一族）。
var reOfficeDollarId = regexp.MustCompile(`\$\('#(of[A-Za-z]+)'\)`)

// reOfficeEscBranch officeShowKey 里 Escape 那一档自己的花括号（不吃嵌套：那一档里只有一句调用与 return）。
var reOfficeEscBranch = regexp.MustCompile(`(?s)if \(k === 'Escape'\) \{([^{}]*)\}`)

// TestStaticOfficeShowPageIsPaperDrivenAndPatchless 钉文件头那一条 ⑫。
//
// pptx 的'幻灯片放映'那一页与别页形状不同：它一枚补丁都不发，改的是**视图**（把纸面上那几张
// 克隆到覆盖层里放大）。它的全部真话押在三件事上，这一格逐件问：
//
//	那一页说'放映设置与隐藏幻灯片写不进文件' ⇒ 15f 里必须真的发不出任何字段。
//	  一旦有人往它里面塞一枚 patch，那句话就成了页面上最容易被漏掉的假话。
//	放映的名单说'放的是文件里上台的那几张' ⇒ 名单必须现问导航口径（单位类名、序号属性、
//	  当前哪一张都从 FmNavState 拿）。在这里抄一遍 '.ws-slide' 与 'data-slide' 就有了第三把尺，
//	  分叉的症状是'左边名单写着 5 张，放映放到第 6 张'。
//	覆盖层那几格说'这一排钮按得动' ⇒ 每一枚 $('#of…') 都得在办公 markup 里真存在，
//	  少一格就是绑到 null 上的一枚死钮。
//
// 另外钉两条生命周期：换文件与换形两路都点 officeShowStop（留着上一份的放映就是让下一次先闪旧画面），
// 以及放映里那一下 Esc 必须 stopPropagation——否则'退出放映'会顺路把整张办公窗也关掉。
func TestStaticOfficeShowPageIsPaperDrivenAndPatchless(t *testing.T) {
	show := officeJs(t, officeShards[5])
	skel := officeJs(t, officeShards[0])
	officeMarkup := lf(readRepoFile(t, officeMarkupRel))

	// ① 那一页的 builder 必须登记在表上并指向 15f 那一位：表在 15e，画在 15f，
	//    两处任一处改名，15b 的可见性判据会亮起 of-tab-ctl 而那一格是空的（空灰带）。
	if got := officeCtlBuilderFns(t)["pptx:幻灯片放映"]; got != "officeCtlBuildShow" {
		t.Errorf("OFFICE_TAB_CTL_BUILDERS 里 'pptx:幻灯片放映' 指的是 %q，不是 officeCtlBuildShow："+
			"那一页画不出两枚放映钮（或画的是别人）", got)
	}

	// ② 一枚补丁都不发。officePatchKeys 吃的是 char:/para:/patch: 三族字面量与 fmFmtApply* 的调用点。
	if keys := officePatchKeys(show); len(keys) != 0 {
		var bad []string
		for k := range keys {
			bad = append(bad, k)
		}
		sort.Strings(bad)
		t.Errorf("15f 里发出了这些字段：%v —— 那一页灰字写着'放映设置与隐藏幻灯片都写不进文件'，"+
			"于是那句话成了假话（要么删掉这些控件，要么把那句话改掉）", bad)
	}
	if strings.Contains(show, "officePatchSend(") {
		t.Errorf("15f 直接调了 officePatchSend：放映这一页改的是视图，写盘的通道不归它——" +
			"两边各一条写路就会有两份历史栈")
	}

	// ③ 名单与序号现问导航口径，不抄选择子。
	for _, lit := range []string{".ws-slide", "data-slide"} {
		if strings.Contains(show, lit) {
			t.Errorf("15f 的代码里出现了 %q 字面量：这就是第三把'放映里有谁'的尺（单位类名与序号属性"+
				"只该从 FmNavState.nav 的 sel / num 来，出处是 08e 那张读者表）", lit)
		}
	}
	for _, need := range []string{"officeShowUnitSel()", "ws-slide-hidden", "FmNavState.active"} {
		if !strings.Contains(show, need) {
			t.Errorf("15f 里读不到 %q：名单、跳过的那几张、或'当前是哪一张'这三处有一处不再问导航口径了"+
				"——放映与左边名单／状态栏会各说一个数", need)
		}
	}

	// ④ 每一枚门牌都得在办公 markup 里（缺一格就是绑到 null 的死钮）。
	seen := map[string]bool{}
	for _, m := range reOfficeDollarId.FindAllStringSubmatch(show, -1) {
		seen[m[1]] = true
	}
	for id := range seen {
		if !strings.Contains(officeMarkup, ` id="`+id+`"`) {
			t.Errorf("15f 取了 $('#%s') 这一格，办公 markup 里却没有它：监听与读数全落在 null 上，"+
				"页面上那排钮按下去不会有任何动静", id)
		}
	}
	// 正对照：六枚（覆盖层、槽、四枚 HUD）都得到场，读空时上面那条循环在空集上恒绿。
	if len(seen) < 6 {
		t.Fatalf("正对照失败：15f 只认出 %d 枚办公窗门牌（%v）——取元素的写法大概改了，这一格已经在空转",
			len(seen), seen)
	}

	// ⑤ 两枚钮各自接到 fromCurrent 的两档：只接一档的话另一枚就是画在屏上的假钮。
	build := jsFnBody(t, show, "officeCtlBuildShow", "15f-office-show.js")
	for _, call := range []string{"officeShowStart(false)", "officeShowStart(true)"} {
		if !strings.Contains(build, call) {
			t.Errorf("officeCtlBuildShow 里没有 %s 这个调用点：'从头开始'与'从当前开始'是两件事，"+
				"少一档就是那一枚按下去放了另一场", call)
		}
	}

	// ⑥ 生命周期与 Esc 的归属。
	if strings.Count(skel, "officeShowStop()") < 2 {
		t.Errorf("15 那片只点到 officeShowStop() %d 次：换文件（open）与换形/关窗（officeChrome）两路各点一次，"+
			"少一路就会留着上一份的放映在下一次开档时先闪出来", strings.Count(skel, "officeShowStop()"))
	}
	key := jsFnBody(t, show, "officeShowKey", "15f-office-show.js")
	// 问的是 **Escape 那一档自己**挡没挡冒泡，不是'这一函数里出现过 stopPropagation'——
	// 走张那两档也各挡一次，整函数级的包含判据会把 Esc 那一档的漏写放过（变异 M6 实测存活过一次）。
	esc := reOfficeEscBranch.FindStringSubmatch(key)
	if esc == nil {
		t.Fatalf("officeShowKey 里读不到 Escape 那一档（切法失效，或那一档被并进了别的分支）：这一格没有对象可问")
	}
	if !strings.Contains(esc[1], "stopPropagation") {
		t.Errorf("officeShowKey 的 Escape 那一档里 %q 没有 stopPropagation：放映里那一下 Esc 会冒泡到 "+
			"15 那片'Esc 关整张窗'那一条，退出放映顺带把编辑那一面也带走", strings.TrimSpace(esc[1]))
	}
}

// reOfficeStyleSendCall 15h 里每一次 officeStyleSend 的第二个实参：那一对花括号里的样式字段清单。
// 只吃'一层的字面量'（`{ key: expr, key: expr }`），里头不许再套花括号——嵌套就要走另一条切法，
// 而这一族的每一枚发件都是一层浅表（值要么是三元要么是变量，没有再嵌对象）。
var reOfficeStyleSendCall = regexp.MustCompile(`officeStyleSend\([^,]+,\s*\{([^{}]+)\}`)

// reOfficeStyleKey 一次发件里的一枚键名。首字符必须是字母：
// 值那一侧的三元里那种 `n > 2 ? 1 : 1` 会被 [a-z_0-9]+ 读成一枚键（`1:`），
// 而 handler 那份 cellStyleFields 的每一枚都以下划线开头的小写字母起头（bold/family/h_align/size_pt…）。
var reOfficeStyleKey = regexp.MustCompile(`([a-z][a-z_0-9]*)\s*:`)

// officeStyleSendKeys 现读 15h 里所有 officeStyleSend 发出的键集合，返回 键 -> 出现次数。
// 单独抽出以便正对照：切成空集合时判据循环根本不会跑，那一格就在'谁也不许发'上假绿。
func officeStyleSendKeys(t *testing.T, src string) map[string]int {
	t.Helper()
	out := map[string]int{}
	for _, m := range reOfficeStyleSendCall.FindAllStringSubmatch(src, -1) {
		for _, k := range reOfficeStyleKey.FindAllStringSubmatch(m[1], -1) {
			out[k[1]]++
		}
	}
	return out
}

// TestStaticOfficeXlsxStyleKeysMatchWriteSide 钉文件头那一条 ⑱。
//
// xlsx 的'开始'那一页（15h）走的是**第三条**写侧：既不是 docx 那条 wordproc 三族、也不是
// 另两形那条 docproc CapPatch，而是 sheetproc 的样式写回（handler 里那条 docFormatCellStyles）。
// 三族各有一份字段清单，而 15h 发的那一份住在 JS 里、后端那一份住在 Go 里，两处分叉都不报错——
// 后端读到未知字段就整批拒（"未知字段"），读到 15h 没发的字段就是"能改而页面上说不出"。
//
// 四件事必须同时成立，缺一件都是这一窗里说不出口的那种错：
//
//	① 键名与 handler 那份 cellStyleFields 现问的清单**逐字对齐**（比集合而不是抄清单，
//	  与 ⑧ 那份 wordPageFields 同一口径）；
//	② 这一份文件有没有样式写侧只从版式响应里那枚 canStyle 来（JS 里不许按扩展名或按 kind 再判一遍，
//	  与 ⑦ 那条 canPatch 的纪律同一条尺）；
//	③ 15h 的 builder 交空数组时 officeTabCtlPaint 必须回假——
//	  15b 的可见性判据（showHomeCtl）就吃这一句；paint 无条件回真的话，
//	  '还没点着一格'时会留下一条亮着的空行（空灰带与假旋钮是同一类东西）。
//	④ 15h 里定义好的每一组工厂都必须真的挂进 officeCtlBuildXlsxStart：① 只看发件里的键名，
//	  把某一组的调用从 builder 摘掉时键名一处不少——"接线在、灯没上"只有这一条腿抓得住。
func TestStaticOfficeXlsxStyleKeysMatchWriteSide(t *testing.T) {
	all := officeJsAll(t)
	skel := officeJs(t, officeShards[0])
	xlsxStyle := officeJs(t, officeShards[7])

	// ① 键名与 handler 那份清单逐字对齐。
	got := officeStyleSendKeys(t, xlsxStyle)
	want := map[string]bool{}
	for _, k := range handler.CellStyleFieldNames() {
		want[k] = true
	}
	// 正对照：两头都必须非空——JS 侧读空时 unknown 与 missing 都会是空，那圈循环就在'谁也不许发'上假绿。
	if len(got) < 5 || len(want) < 5 {
		t.Fatalf("正对照失败：15h 认出 %d 枚样式字段、后端 cellStyleFields 报 %d 枚", len(got), len(want))
	}
	var unknown, missing []string
	for k := range got {
		if !want[k] {
			unknown = append(unknown, k)
		}
	}
	for k := range want {
		if _, has := got[k]; !has {
			missing = append(missing, k)
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		t.Errorf("15h 发出的这几枚键不在 handler 那份 cellStyleFields 里：%v ——"+
			"后端会整批顶回一句'未知字段'，页面上是'点了没反应而请求发出去了'", unknown)
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Errorf("handler 的 cellStyleFields 里这几枚键 15h 没画控件：%v ——"+
			"那一档在引擎里改得、在这一窗里说不出（暗参数）", missing)
	}

	// ② canStyle 只从版式响应来：任何写着它的行不许同时按形再判一次。
	// 判据与 ⑦ 那条 canPatch 同一条尺（reKindCompare），因为这两枚都是"这一份文件有没有某一族写侧"，
	// 真相住在后端，前端按扩展名重算就是第二把尺子——分叉的形状是"这一排按得动，发出去回一句这一层没机器"。
	lines := 0
	for _, l := range strings.Split(all, "\n") {
		if !strings.Contains(l, "canStyle") {
			continue
		}
		lines++
		if reKindCompare.MatchString(l) {
			t.Errorf("这一行把 canStyle 与按形判据写在了一起（%s）：'这一份有没有样式写侧'是后端按文件当场答的"+
				"（sheetproc.CanStyle），JS 再算一遍就是第二把尺子", strings.TrimSpace(l))
		}
	}
	if lines < 2 {
		t.Fatalf("正对照失败：九片里只有 %d 行提到 canStyle（读法失效？还是响应那条链断了？）", lines)
	}
	if !strings.Contains(skel, "= !!(d && d.canStyle)") {
		t.Error("15 片里找不到'canStyle 从版式响应取'那一句：这一枚现在是从哪儿来的？")
	}

	// ③ paint 在空 build 上必须回假——不然 15b 那句 showHomeCtl = paint(...) 会永远为真，
	// 于是'还没点着一格'时 #ofTabCtl 亮着而里面空的（那条亮着的空行正是这一族最禁的一种假话）。
	paint := jsFnBody(t, all, "officeTabCtlPaint", "15e-office-docx-tabs.js")
	if !strings.Contains(paint, "if (!kids.length) return false") {
		t.Errorf("officeTabCtlPaint 里没有'builder 交空数组就回假'那一条：15h 的 builder 在没点着一格时交空数组，"+
			"而 paint 无条件回真的话，15b 的 showHomeCtl 会亮起 of-home-ctl 而那一格是空的——亮着的空行就是空灰带。\n读到的是：%s",
			strings.TrimSpace(paint))
	}
	// 正对照：15h 的 builder 必须真交空数组（而不是'造一堆按下去不动的东西'或'造一句提示顶上去'）。
	buildXlsx := jsFnBody(t, all, "officeCtlBuildXlsxStart", "15h-office-xlsx-style.js")
	if !strings.Contains(buildXlsx, "return [];") {
		t.Errorf("officeCtlBuildXlsxStart 里没有'主语不在场就交空数组'那一句：它现在靠什么说'这一页此刻没有能改的东西'？")
	}

	// ④ 定义了的每一组必须真的**挂进**'开始'那一排。① 比的是发件里的键名：把
	// `officeXlsxBorderGroup(td, anchor),` 从 builder 摘掉时函数体还在文件里，键名一处不少，
	// 于是「画了六枚钮而那一排永远不出现」这种坏法只有这一条腿抓得住。
	// 名单由文件自己报（现读 `function officeXlsx…Group(` 那一族）——加一组不必改这条，少挂一组当场红。
	reXlsxGroup := regexp.MustCompile(`(?m)^  function (officeXlsx\w*Group)\(`)
	defined := reXlsxGroup.FindAllStringSubmatch(xlsxStyle, -1)
	if len(defined) < 3 {
		t.Fatalf("正对照失败：15h 只认出 %d 组工厂（这一族的分组读法失效？），④ 这条腿无从比对", len(defined))
	}
	var orphans []string
	for _, m := range defined {
		if !strings.Contains(buildXlsx, m[1]+"(") {
			orphans = append(orphans, m[1])
		}
	}
	if len(orphans) > 0 {
		sort.Strings(orphans)
		t.Errorf("%v 在 15h 里定义好了却没挂进 officeCtlBuildXlsxStart：那一组的钮画不出，"+
			"而发件里的键名一处不少——① 查不出这种'接好线却没上灯'", orphans)
	}
}
