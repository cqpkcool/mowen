package web

// 文档预览「落地页」（roe-office 那张白底页）的契约围栏。
//
// 2026-10-31 用户裁定：点开 docx / xlsx（含新版 Excel 的另外四形）/ pptx 时，预览那一格先落在一张
// 白底页上（标题 roe-office、一条「打开文件...」卡片、下面一行「最近文件」），点卡片才进真正的预览。
// 样板是仓库外 agent/doc/roe-desktop 的 crates/slint-shell/ui/app.slint:5842 那一节，尺寸与色值逐条照抄。
//
// 这条链全是「改了不会编译失败、只在用户点一下时才坏」的形状，所以钉四件事：
//  1. 进文档只有一条路：openFile 把 enter 递下去 → openDocMarkdown 只在 !enter 时盖白底页 →
//     fmRoLandingEnter 记最近文件、摘宿主类、再走 08 那条取正文的路。任一环断掉都只剩视觉症状：
//     点卡片没反应、或点了最近文件又回到白底页（永远进不去）。
//  2. 门必须问 08e 那张渲染器表（layoutReaderByName），不许在 08k 里抄第二份扩展名清单——
//     两份清单分叉时「页签开得、白底页不开」两处都不报错。.xls 与 PDF 单列在门外：
//     .xls 的正文那一格是 files/doc 的「不支持」（送上去等于把人送进那句错误），
//     PDF 一进来就是版式那一格（openFile 走 openDocument，压根不过这一条）。
//  3. 白底宿主类只加在 #fmBodyPreview 上，且进文档与关弹窗两处都要摘：摘晚了，下一份 Markdown
//     预览会顶着白底与居中盒子出来——那是全屋共用的一格。
//  4. 外观按样板逐值钉（24px/700 标题、64px 卡片、#f7f7fa 底 / #e5e7eb 描边 / 6px 圆角、
//     13px/600 的「最近文件」）。这些数是截图比对过的，改样式必须同批改这一格，不能只改一边。
//
// 为什么这条不并入 static_doc_preview_fence_test.go：那一份钉的是「后端画什么、前端怎么读」的
// 两条数据路（Markdown 与 PDF 字节），这一份钉的是「打开动作先落在哪」的入口顺序，夹具与失败原因都不同源。

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

// landingShard 白底落地页（画、记最近、进文档）住的分片。
const landingShard = "split/app.js/08k-rooffice-landing.js"

// landingCSSRel 白底落地页的样式分片（相对 src/internal）。
const landingCSSRel = "static/split/style.css/29-rooffice-landing.css"

// landingBoundary 顶层声明的边界：这些行一出现，上一个声明的函数体就结束了。
//
// 为什么不用 static_contract_test.go 的 jsFuncBody：那一份按「4 空格缩进的下一个 function」
// 切（画布弹窗工厂内部的写法），而这几个函数是 IIFE 顶层的 2 空格缩进——拿它切会一直切到文件尾，
// 于是「宿主类在关窗时被摘掉」这种包含判定会在整份语料上恒真（判据自己失去判别力）。
var landingBoundary = []string{"\n  function ", "\n  var ", "\n  // ====="}

// landingFuncBody 取 08k / 08 里一枚顶层函数的函数体（到下一个同级声明为止）。
// 定位不到直接 Fatal：改名必须让本围栏红，不能静默放行。
func landingFuncBody(t *testing.T, src, name string) string {
	t.Helper()
	head := "\n  function " + name + "("
	i := strings.Index(src, head)
	if i < 0 {
		t.Fatalf("未定位到前端函数 %s（改名或换分片需同步本测试）", name)
	}
	rest := src[i+1:]
	end := len(rest)
	for _, sep := range landingBoundary {
		if j := strings.Index(rest, sep); j >= 0 && j < end {
			end = j
		}
	}
	body := rest[:end]
	if len(body) < 40 {
		t.Fatalf("%s 的函数体只切到 %d 字节——边界读法失效了（判据要跟着搬）", name, len(body))
	}
	return body
}

// landingJS 白底页那一片的源码。
func landingJS(t *testing.T) string {
	t.Helper()
	src := readStatic(t, landingShard)
	if len(src) < 2000 {
		t.Fatalf("%s 只读到 %d 字节——这一格的判定没有意义", landingShard, len(src))
	}
	return src
}

// TestStaticDocLandingSingleEntryWiring 钉文件头第 ① ~ ② 条：入口只有一个，且「进」的必经三句都在。
//
// 断链的三种症状都只在点一下时出现：
//
//	openFile 不递 enter ⇒ 白底页上点最近文件又盖回白底页（永远进不去）；
//	openDocMarkdown 少了 !enter 的判断 ⇒ 从文件树点开的每一份都被白底页挡住（看起来像没打开）；
//	fmRoLandingEnter 里少一句 fmRoLandingExit ⇒ 正文顶着白底与居中盒子出来。
func TestStaticDocLandingSingleEntryWiring(t *testing.T) {
	files := readStatic(t, "split/app.js/08-files-trace.js")
	landing := landingJS(t)
	if len(files) < 5000 {
		t.Fatalf("08-files-trace.js 只读到 %d 字节，这一格的判定没有意义", len(files))
	}

	// ① openFile 是唯一的总入口：enter 必须原样递下去，不许在中间丢掉。
	if !strings.Contains(files, "if (isDocFile(path)) { openDocMarkdown(path, enter); return; }") {
		t.Errorf("openFile 没把 enter 递给 openDocMarkdown：点「最近文件」会再落回白底页，永远进不去文档")
	}

	openDoc := landingFuncBody(t, files, "openDocMarkdown")
	if !strings.Contains(openDoc, "roLandingKind(path)") {
		t.Errorf("openDocMarkdown 不问 roLandingKind：白底页的适用范围跑到别处去了")
	}
	if !strings.Contains(openDoc, "if (kind && !enter) { fmRoLandingMount(preview, path); return; }") {
		t.Errorf("openDocMarkdown 的落地分支不是「有读者 且 不是已决定的那一份」：要么白底页永不出现，要么永远挡住正文")
	}
	if !strings.Contains(openDoc, "if (kind) roRecentRemember(path);") {
		t.Errorf("从「最近文件」点进来的那一份没有挪到最前：第二次打开时它还在原位（或直接消失）")
	}
	if !strings.Contains(openDoc, "fmDocMarkdownLoad(path)") {
		t.Errorf("openDocMarkdown 没走 08 的取正文那一段（fmDocMarkdownLoad）：入口分叉成了两套取数逻辑")
	}

	// ② 「进」只有一条：声明一次 + 卡片 click 调一次。少一次＝卡片点了没反应，
	// 多一次＝第二张页自己另造了一个入口（两套取数逻辑从此各自漂）。
	if n := strings.Count(landing, "fmRoLandingEnter("); n != 2 {
		t.Errorf("%s 里 fmRoLandingEnter( 出现 %d 次，期望 2 次（声明 + 卡片 click）——多出来的就是第二个入口",
			landingShard, n)
	}

	enter := landingFuncBody(t, landing, "fmRoLandingEnter")
	for _, want := range []string{
		"FileModal.state",
		"st.path !== path",
		"roRecentRemember(path)",
		"fmRoLandingExit()",
		"fmDocMarkdownLoad(path)",
	} {
		if !strings.Contains(enter, want) {
			t.Errorf("fmRoLandingEnter 少了 %q：这条链上少一句就只剩视觉症状（卡片没反应 / 又回到白底页 / 正文顶着白底）", want)
		}
	}
}

// TestStaticDocLandingGateReusesLayoutTable 钉文件头第 ③ 条：这张页的适用范围只有一处出处。
//
// 在 08k 里再写一份 `docx|xlsx|pptx` 的扩展名清单，就会与 08e 那张渲染器表分叉：
// 后端加了读者、表也更新了，白底页却仍按旧清单放行/拦人——两半各自都返回 200，页面上只是
// 「有的文件先到白底页、有的直接进正文」，没有任何报错。所以这里禁的是清单本身，不是它的写法。
func TestStaticDocLandingGateReusesLayoutTable(t *testing.T) {
	landing := landingJS(t)
	gate := landingFuncBody(t, landing, "roLandingKind")

	if !strings.Contains(gate, "layoutReaderByName(p)") {
		t.Errorf("roLandingKind 没问 08e 的 layoutReaderByName：第二份扩展名清单要在这里长出来了")
	}
	// 阳性对照：那把尺子真的在语料里（分片被换掉时上面的包含判定会在空语料上一直绿）。
	if !strings.Contains(readStatic(t, "app.js"), "function layoutReaderByName(") {
		t.Fatal("整份前端里读不到 layoutReaderByName（08e 那张表被搬走了？这一格的判定已经没有对象）")
	}

	// 第二份清单的两种形状都不许出现：正则字面量，或一串带 | 的扩展名。
	if regexp.MustCompile(`\\\.\([a-z]+\|`).MatchString(gate) {
		t.Errorf("roLandingKind 里出现了扩展名正则清单：门的出处变成两份，表更新时这里不会跟着动")
	}

	// .xls 必须被单列拦下：它在 08e 的别名表里映射到 xlsx 那一行（所以 layoutReaderByName 认它），
	// 而正文那一路（files/doc）对旧二进制只回「不支持」——送上白底页，点卡片就是把人送进那句错误。
	if !strings.Contains(gate, `/\.xls$/i`) {
		t.Errorf("roLandingKind 没拦 .xls：点开一份旧二进制会落在白底页，再点卡片只得到 files/doc 的「不支持」")
	}
	// PDF 同样在门外：它本来就不走这一条（openFile 走 openDocument），把渲染器表里那一位放进来
	// 只会在将来有人把 PDF 接进 openDocMarkdown 时静默盖一张白底页。
	if !strings.Contains(gate, "r === LAYOUT_RENDERERS.pdf") {
		t.Errorf("roLandingKind 没把 PDF 那一枚排掉：字节那一路没有「先看正文」这回事")
	}
}

// TestStaticDocLandingHostClassLifecycle 钉文件头第 ④ 条：白底宿主类进得去、也出得来。
//
// 那一格（#fmBodyPreview）是全屋共用的：类留着不摘，下一份 Markdown 预览就顶着白底与居中盒子
// 出来——它不难看，只是「预览坏了」的形状。所以加一次、摘一次，且三处离场都走同一句。
func TestStaticDocLandingHostClassLifecycle(t *testing.T) {
	files := readStatic(t, "split/app.js/08-files-trace.js")
	landing := landingJS(t)

	if n := strings.Count(landing, "classList.add('fm-ro-start-body')"); n != 1 {
		t.Errorf("宿主类 fm-ro-start-body 的加挂有 %d 处，期望恰好 1 处（第二处就是第二个宿主）", n)
	}
	if n := strings.Count(landing, "classList.remove('fm-ro-start-body')"); n != 1 {
		t.Errorf("宿主类 fm-ro-start-body 的摘除有 %d 处，期望恰好 1 处（散开就有人漏摘）", n)
	}
	if !strings.Contains(landing, "function fmRoLandingExit()") {
		t.Fatalf("读不到 fmRoLandingExit（摘宿主类的唯一出口）")
	}

	// 进文档那条路（fmRoLandingEnter）与从文件树直接进正文那条路（openDocMarkdown）都必须摘。
	if !strings.Contains(landingFuncBody(t, landing, "fmRoLandingEnter"), "fmRoLandingExit()") {
		t.Errorf("fmRoLandingEnter 没摘宿主类：点开文件后正文顶着白底出来")
	}
	if !strings.Contains(landingFuncBody(t, files, "openDocMarkdown"), "fmRoLandingExit()") {
		t.Errorf("openDocMarkdown 没摘宿主类：上一份留下的白底会盖到下一份文件上")
	}
	// 关弹窗那条路：在 close 的函数体里。这里按 `close: function() {` 起、到下一个 4 空格 `},` 止。
	if i := strings.Index(files, "close: function() {"); i >= 0 {
		rest := files[i:]
		end := strings.Index(rest, "\n    },")
		if end < 0 {
			t.Fatalf("FileModal.close 的函数体读不到结尾（写法变了？判据要跟着搬）")
		}
		if !strings.Contains(rest[:end], "fmRoLandingExit()") {
			t.Errorf("FileModal.close 没摘宿主类：关掉一份带白底页的文档后，下一份预览整格是白的")
		}
	} else {
		t.Fatalf("读不到 FileModal.close（关窗清理那一支被改名了？）")
	}
}

// TestStaticDocLandingCSSMatchesScreenshot 钉文件头第 ⑤ 条：外观按样板逐值。
//
// 这些数（24px/700 标题、64px 卡片、#f7f7fa 底 / #e5e7eb 描边 / 6px 圆角、13px/600 的标签）
// 是从样板截图与 app.slint:5842 那一节逐条抄下来的。只钉「有这条规则」不钉值，下一次有人
// 把圆角改回 4px、把卡片压成 48px 时，页面会静静变得不像样板，而没有任何信号。
func TestStaticDocLandingCSSMatchesScreenshot(t *testing.T) {
	src := readRepoFile(t, landingCSSRel)
	if len(src) < 1200 {
		t.Fatalf("%s 只读到 %d 字节，这一格的判定没有意义", landingCSSRel, len(src))
	}
	rules := fenceCSSRules(t, src, landingCSSRel)
	bySel := map[string]map[string]string{}
	for _, r := range rules {
		decl := map[string]string{}
		for _, d := range r.decls {
			decl[d[0]] = d[1]
		}
		bySel[r.sel] = decl
	}

	// 宿主类：白底必须铺满整格（居中盒子那两条要改成 stretch / flex-start），否则白底只盖内容那么高。
	host, ok := bySel[".fullscreen-modal .modal-body.preview.fm-ro-start-body"]
	if !ok {
		t.Fatalf("%s 里没有宿主规则 .fullscreen-modal .modal-body.preview.fm-ro-start-body", landingCSSRel)
	}
	for k, want := range map[string]string{
		"align-items":     "stretch",
		"justify-content": "flex-start",
		"overflow":        "auto",
		"background":      "#ffffff",
	} {
		if host[k] != want {
			t.Errorf("宿主规则 %s 是 %q，期望 %q：白底页会被弹窗原本的居中盒子裁掉一块", k, host[k], want)
		}
	}

	want := []struct {
		sel  string
		decl map[string]string
		what string
	}{
		{".fm-ro-start", map[string]string{"padding": "24px 32px 40px", "gap": "16px", "background": "#ffffff"}, "内容列（样板 32px 左起、24px 上起）"},
		{".fm-ro-title", map[string]string{"font-size": "24px", "font-weight": "700", "color": "#333333"}, "标题 roe-office"},
		{".fm-ro-open", map[string]string{"height": "64px", "background": "#f7f7fa", "border": "1px solid #e5e7eb", "border-radius": "6px", "padding": "0 14px", "gap": "12px"}, "「打开文件...」卡片"},
		{".fm-ro-recent-head", map[string]string{"font-size": "13px", "font-weight": "600", "color": "#6b7280"}, "「最近文件」标签"},
	}
	for _, w := range want {
		decl, ok := bySel[w.sel]
		if !ok {
			t.Errorf("%s 里没有 %s（%s）这一条规则", landingCSSRel, w.sel, w.what)
			continue
		}
		for k, v := range w.decl {
			if decl[k] != v {
				t.Errorf("%s 的 %s 是 %q，期望 %q——照着样板抄的值不许各自漂", w.sel, k, decl[k], v)
			}
		}
	}

	// 空态那句「暂无最近文件」也必须有一条规则：没有它，空态是一条裸正文，
	// 在 13px 的标签下面看着像加载失败（样板给的是 #b0b0b8）。
	if decl, ok := bySel[".fm-ro-recent-empty"]; !ok {
		t.Errorf("%s 里没有空态 .fm-ro-recent-empty", landingCSSRel)
	} else if decl["color"] != "#b0b0b8" {
		t.Errorf(".fm-ro-recent-empty 的颜色是 %q，期望 #b0b0b8（样板空态那枚灰）", decl["color"])
	}
}

// TestStaticDocLandingClassesPaired 白底页写出的 class 与样式表里的规则必须一一对上。
//
// 与全局那条反向围栏（TestNoUnstyledClassTokens）的区别：那一条看整份语料，这条只看 08k 与 29
// 两片——白底页的 class 一旦写成 .fm-ro-recent-name 却漏了 CSS，全局围栏会把它当成别人的
// 生产者漏过去（名字只在 08k 出现，却没人给它规则），页面上就是一行没有缩排字号的裸文本。
func TestStaticDocLandingClassesPaired(t *testing.T) {
	landing := landingJS(t)
	css := readRepoFile(t, landingCSSRel)

	// 白底页写出的 fm-ro-* 类名（el 的第二个参数、classList 的参数、setAttribute 之外的写法）。
	produced := map[string]bool{}
	for _, re := range []*regexp.Regexp{
		regexp.MustCompile(`el\('[a-z]+', '([^']+)'`),
		regexp.MustCompile(`classList\.(?:add|remove)\('([^']+)'\)`),
	} {
		for _, m := range re.FindAllStringSubmatch(landing, -1) {
			for _, tk := range strings.Fields(m[1]) {
				if strings.HasPrefix(tk, "fm-ro-") {
					produced[tk] = true
				}
			}
		}
	}
	if len(produced) < 8 {
		t.Fatalf("白底页只认出 %d 个 fm-ro-* 类名，切法大概失效了（正对照）", len(produced))
	}

	defined := map[string]bool{}
	for _, m := range reCSSClass.FindAllStringSubmatch(css, -1) {
		defined[m[1]] = true
	}
	var missing, orphan []string
	for c := range produced {
		if !defined[c] {
			missing = append(missing, c)
		}
	}
	for c := range defined {
		if strings.HasPrefix(c, "fm-ro-") && !produced[c] {
			orphan = append(orphan, c)
		}
	}
	sort.Strings(missing)
	sort.Strings(orphan)
	if len(missing) > 0 {
		t.Errorf("白底页写出但没有规则的 class：%s（页面上是一段没有样式的裸 DOM）", strings.Join(missing, ", "))
	}
	if len(orphan) > 0 {
		t.Errorf("样式表里有规则但白底页不再写出的 class：%s（规则已成死码）", strings.Join(orphan, ", "))
	}
}

// TestStaticDocLandingRecentsStayLocal 钉文件头第 ⑥ 条：最近文件只存本机、按 worker 分开、有上限。
//
// 把它做成后端接口有两个后果：一是「这台机器上这个人打开过什么」被写进会话产物（换机器就丢、
// 别人也看得见），二是白底页多一次网络往返——它是启动动作，慢一拍就会先闪一下空白。
// 所以这里钉：键只在 08k 里出现一次、带着 worker id、最多 8 条、写失败不许把页面炸掉。
func TestStaticDocLandingRecentsStayLocal(t *testing.T) {
	app := readStatic(t, "app.js")
	landing := landingJS(t)

	if n := strings.Count(app, "'mowen.rooffice.recent'"); n != 1 {
		t.Errorf("最近文件的键在整份前端里出现 %d 次，期望恰好 1 次（两处键名＝两份清单）", n)
	}
	if !strings.Contains(landingFuncBody(t, landing, "roRecentKey"), "S.worker && S.worker.id") {
		t.Errorf("roRecentKey 没带 worker id：同一个浏览器里换工作区会看到对方的最近文件")
	}
	if !strings.Contains(landing, "var RO_RECENT_MAX = 8;") {
		t.Errorf("最近文件没有上限 8：这一栏是白底页上的点缀，不是文件管理器")
	}
	// 读写都吞异常（隐私模式 / 配额满 / JSON 坏了只是这一条记不住，页面照旧画）。
	for _, name := range []string{"roRecentList", "roRecentRemember"} {
		if !regexp.MustCompile(`(?s)try \{.*?\} catch \(e\)`).MatchString(landingFuncBody(t, landing, name)) {
			t.Errorf("%s 没有 try/catch：localStorage 抛一次就把整张白底页打不开", name)
		}
	}
}
