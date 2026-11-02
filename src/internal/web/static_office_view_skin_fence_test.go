package web

// 办公窗"视图"那一族的契约围栏（编号 ⑬⑭⑮，接 static_office_view_tab_fence_test.go 的 ⑦~⑫）。
//
// 这三格问的是同一句话的三个侧面：那一页改的是**这一窗怎么看这份文件**，不是文件里写着什么。
//   ⑬ 那一页一枚补丁都不发，且只经 08g 那两个出口（收左栏 / 改倍数）；
//   ⑭ 那一页的收栏钮只许长在皮上真有左栏的那一形（现读 29 片那两条 of-kind-* 规则）；
//   ⑮ 属于 08g 之外的那一枚开关（xlsx 的网格线）必须两头成对——JS 挂类那一句与皮上改画那一条，
//      且改的是颜色不是几何。
// 三格都不抄期望值清单：比的都是两侧现读的集合。
//
// 为什么从同族那份里搬出来：那一份（⑦~⑫）加完这三格就顶过 1,000 行的体量闸
// （repo_size_fence_test.go 的 maxFileLines），而这一族本就是一条独立的话——视图那一页。

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

// reOfficeClassCollapse 左栏收起类自己的写法（classList 那三式都吃）。
// 只禁'把类写到元素上'这一面，不禁读 FmNavState.collapsed——那一枚是这一页的按下态该读的东西。
var reOfficeClassCollapse = regexp.MustCompile(`classList[.](?:toggle|add|remove)[(]\s*'collapsed'`)

// reOfficeZoomStateWrite 自己改缩放/收起状态的那一式（`FmNavState.collapsed =` 与 `FmNavState.zoom =`，
// 比较写法 === / == 不吃：吃等号后面不是等号，才分得开赋值与判断）。
var reOfficeZoomStateWrite = regexp.MustCompile(`FmNavState[.](?:collapsed|zoom)[^=
]=[^=]`)

// officeViewPageBuilders 从 builder 表里现读'哪一形的视图那一页有真控件'→ {形: builder 函数名}。
// 不抄三枚函数名：视图那一页会一形一形长上来（docx 是导航窗格＋缩放，pptx 是缩略图栏＋缩放，
// xlsx 是网格线＋缩放），抄死的清单落后时下面那些判据只在旧的那几形上跑，
// 新长出来的那一形静默没人问——正是这一族最擅长的那种错。
func officeViewPageBuilders(t *testing.T) map[string]string {
	out := map[string]string{}
	for key, fn := range officeCtlBuilderFns(t) {
		if kind, tab, ok := splitOfficePairKey(key); ok && tab == "视图" {
			out[kind] = fn
		}
	}
	return out
}

// TestStaticOfficeViewPagesArePatchlessAndNavDriven 钉文件头那一条 ⑬（逐形跑，不只跑 docx）。
//
// '视图'那一页与放映同族：它一枚补丁都不发，改的是**这一窗怎么看这份文件**（左栏收不收、
// 纸面放大到第几档）。文件一个字节都不动，所以它的全部真话押在'它改的是别人已有的那一层'上：
//
//	三枚缩放钮若自己写 --doc-zoom（或直接改 FmNavState.zoom），缩放就有了两份真相——
//	  上面那一排与右下角那一档各读各的，症状是'点了放大，右下角还写着 100%'，而两边都不报错。
//	收左栏那一枚若自己 toggle('collapsed')，收起态就住在两个地方：名单头上那一行（▾/▸）
//	  与那枚三角字符都不跟着变，下一次从那边点一下会先'没反应'一次。
//	三枚钮若接到同一档（例如'100%'也调 +1），屏上就是三枚一样的钮——画三枚的意义没了。
//	按完不重画这一页，那一枚的按下态会停在上一档：左栏已经收了而钮还亮着。
//
// 于是这一格逐形问四件：那一形登记的 builder 发不出任何补丁、没有落盘出口、三档缩放各点一次、
// 改完状态重画的是**自己那一形**那一页。全局那三条（--doc-zoom / collapsed 类 / FmNavState 写）
// 问的是办公窗那七片整份，不只问 builder——把 --doc-zoom 写到别的函数里再让钮去调它，
// 同样是第二份缩放真相。
func TestStaticOfficeViewPagesArePatchlessAndNavDriven(t *testing.T) {
	const what = "15e-office-docx-tabs.js"
	tabs := officeJs(t, officeShards[4])
	all := officeJsAll(t)
	pages := officeViewPageBuilders(t)
	// 正对照：三形各画了自己的视图那一页（少一形就是那一形的登记被摘掉，下面那圈循环会在残集上假绿）。
	if len(pages) < 3 {
		t.Fatalf("正对照失败：builder 表里只有 %d 形长了'视图'那一页（三形都要有；表或函数改了名？15e 与这一格的锚点要跟着搬）", len(pages))
	}

	for _, lit := range []string{"--doc-zoom", "--of-zoom"} {
		if strings.Contains(all, lit) {
			t.Errorf("办公窗那七片里出现了 %s：纸面倍数的唯一写侧是 08g 的 fmNavZoom，"+
				"这里再写一次就是第二把尺（右下角的读数与上面那一排会各说一个数）", lit)
		}
	}
	if m := reOfficeClassCollapse.FindString(all); m != "" {
		t.Errorf("办公窗那七片里自己改了左栏的收起类（%s）：那一格的类只归 08g 的 fmNavToggleCollapse 写，"+
			"这里写了就会漏掉头上的三角字符与 aria-expanded", m)
	}
	if m := reOfficeZoomStateWrite.FindString(all); m != "" {
		t.Errorf("办公窗那七片里直接改了导航状态（%s）：收起态与倍数都由 08g 那两个出口自己维护，"+
			"外面改一次就会与那边不同步", strings.TrimSpace(m))
	}

	for kind, fn := range pages {
		body := jsFnBody(t, tabs, fn, what)

		// ① 一枚补丁都不发。那一页灰字说的是'视图模式／标尺／母版／适应窗口做不到'，
		//    一旦里面塞出一枚真字段，那句话与屏上那排钮就成了自相矛盾（与放映那一格同一个理由）。
		if keys := officePatchKeys(body); len(keys) != 0 {
			var bad []string
			for k := range keys {
				bad = append(bad, k)
			}
			sort.Strings(bad)
			t.Errorf("'%s'的'视图'那一页发出了这些字段：%v —— 这一页改的是怎么看这份文件，不是文件里写着什么", kind, bad)
		}
		for _, dead := range []string{"fmFmtSend(", "officePatchSend(", "fmFmtApply"} {
			if strings.Contains(body, dead) {
				t.Errorf("%s 里出现 %s：视图那一页不该有落盘出口，一条写路两个出口就会有两份历史栈", fn, dead)
			}
		}

		// ② 三枚钮三个方向：+1 / -1 / 0 各一次。少一档就是那一枚与另一枚放同一件事。
		for _, call := range []string{"fmNavZoom(-1)", "fmNavZoom(0)", "fmNavZoom(1)"} {
			if !strings.Contains(body, call) {
				t.Errorf("%s 里没有 %s：缩小／回到 100%%／放大是三件事，"+
					"少一档就是屏上那三枚里有一枚按下去干的是另一枚的活", fn, call)
			}
		}

		// ③ 改完状态要重画自己那一页，且重画的是**这一形**：写成别的形会在屏上留下上一形的控件。
		if !strings.Contains(body, "officeTabCtlPaint('"+kind+"', '视图')") {
			t.Errorf("%s 里那枚收左栏的钮调完 fmNavToggleCollapse 没有重画 '%s:视图' 这一页："+
				"左栏已经收了而钮上的按下态还停在展开那一档，是屏上一句看得见的假话", fn, kind)
		}
	}
}

// officeRailHiddenKinds 从皮上现读'哪一形把左栏整栏藏掉'（29 片那两条 of-kind-* 规则）。
// 读的是**皮**而不是 JS：哪一形有没有那一栏是版式事实，判据住在 CSS 那一边（15 片文件头同一条口径）。
func officeRailHiddenKinds(t *testing.T) map[string]bool {
	rules := officeCSSRules(t, officeCSSRel)
	hidden := map[string]bool{}
	for kind := range officeTabsPerKind(t) {
		sel := "#officeView.of-kind-" + kind + " #ofLayout .fm-outline"
		if i := findRule(rules, sel); i >= 0 && strings.HasPrefix(declOf(rules[i], "display"), "none") {
			hidden[kind] = true
		}
	}
	return hidden
}

// TestStaticOfficeViewRailKnobMatchesSkin 钉文件头那一条 ⑭：收左栏那一枚只许长在真有左栏的那一形上。
//
// 这一格抓的是'两族各自都对、拼起来是句假话'那一类：15e 那一页的钮走的是唯一出口（⑬ 全绿），
// 而那一形在皮上根本没有那一栏——按下去确实改了 FmNavState.collapsed，屏上一个像素都不动。
// xlsx 就是这一档：它的 .fm-outline 是 display:none（表签那一排在底部），
// 所以把 docx 那一页整个复制给 xlsx 是唯一一种'复制粘贴看起来最像完成'的错法。
func TestStaticOfficeViewRailKnobMatchesSkin(t *testing.T) {
	const what = "15e-office-docx-tabs.js"
	tabs := officeJs(t, officeShards[4])
	pages := officeViewPageBuilders(t)
	hidden := officeRailHiddenKinds(t)
	if len(pages) == 0 {
		t.Fatalf("正对照失败：builder 表里没有一形长了'视图'那一页，这一格没有对象可问")
	}
	nHidden := 0
	for _, v := range hidden {
		if v {
			nHidden++
		}
	}
	// 皮上那一族规则改了名（或整条删掉）时 hidden 会全空，下面那条循环就在空集上恒绿。
	if nHidden == 0 {
		t.Fatalf("正对照失败：29 片里读不到任何一形把左栏藏掉（选择子改了名？这一格与那条规则要一起搬）")
	}
	for kind, fn := range pages {
		body := jsFnBody(t, tabs, fn, what)
		if hidden[kind] && strings.Contains(body, "fmNavToggleCollapse()") {
			t.Errorf("'%s'的'视图'那一页画了一枚收左栏的钮，可皮上那一形的 .fm-outline 是 display:none："+
				"那一枚按下去只改状态、屏上一个像素都不动，就是这一窗里最不该有的那种假旋钮（fn=%s）", kind, fn)
		}
	}
}

// reOfficeViewClassWrite 办公窗那七片里"往根上挂一枚视图类"的那一句：classList.toggle('of-no-…', …)。
// 只认这一式而不认整份 of-* 名单，是因为整族的看法开关都写成"这一枚现在不显"（of-no- 前缀），
// 而 of-kind-*、of-echo-on 那些另有归属（② 与 ⑭ 各管一族）。
var reOfficeViewClassWrite = regexp.MustCompile(`classList\.toggle\('(of-no-[a-z-]+)'`)

// reOfficeViewClassSel 皮上那族规则的开头：#officeView.of-no-… 。
var reOfficeViewClassSel = regexp.MustCompile(`#officeView\.(of-no-[a-z-]+)`)

// TestStaticOfficeSheetViewClassPairedWithSkin 钉文件头那一条 ⑮：视图那一页上每一枚
// "改看法而不改文件"的开关，都必须两头成对——JS 里挂那一枚根类的那一句，与皮上拿那一枚类改画的那一条规则。
//
// 为什么这一族要单独成格：⑬ 与 ⑭ 问的都是"改的是 08g 那两个出口"（左栏、倍数），
// 而 xlsx 那一页多了一枚不属于那两个出口的开关（网格线）。它唯一的危险是"只改了一边"：
// 只写 JS 那一侧 ⇒ 按下去状态翻了、屏上一个像素都不动（一枚假旋钮，而 ⑬ 抓不到它——它既不发补丁、
// 也不写 --doc-zoom）；只写皮那一侧 ⇒ 那条规则永远不亮，是 CSS 里一句谁也读不到的死话。
// 所以这一格现读两边的集合做双向差集，两边都不许硬编码类名。
//
// 第三条钉的是"改的必须是颜色，不是几何"：24 片那两道缺省线只管颜色，行列的宽与高是文件里的数，
// 收一次线就把网格重排的话，症状是"关掉网格线之后列宽变了"——那已经不是看法。
func TestStaticOfficeSheetViewClassPairedWithSkin(t *testing.T) {
	const what = "15e-office-docx-tabs.js"
	tabs := officeJs(t, officeShards[4])
	written := map[string]bool{}
	for _, m := range reOfficeViewClassWrite.FindAllStringSubmatch(officeJsAll(t), -1) {
		written[m[1]] = true
	}
	// 正对照：读空时下面两条循环全在空集上绿。
	if len(written) == 0 {
		t.Fatalf("正对照失败：办公窗那七片里读不到任何 of-no-* 的挂类写法（那一枚开关换了写法？这一格与 15e 的出口要一起搬）")
	}
	rules := officeCSSRules(t, officeCSSRel)
	paired := 0
	for cls := range written {
		sel := "#officeView." + cls + " #ofLayout .ws-cell"
		i := findRule(rules, sel)
		if i < 0 {
			t.Errorf("JS 往根上挂了 %s，可 29 片里没有一条 %s 的规则：按下去只翻了状态，屏上一个像素都不动——"+
				"正是一枚假旋钮", cls, sel)
			continue
		}
		paired++
		r := rules[i]
		for _, k := range []string{"border-right-color", "border-bottom-color"} {
			if v := declOf(r, k); !strings.Contains(v, "transparent") {
				t.Errorf("%s 里 %s 是 %q：那一枚开关说的是'只收文件没写的那两道缺省线'，颜色必须是 transparent", sel, k, v)
			}
		}
		for _, k := range []string{"border-right-width", "border-bottom-width",
			"border-right-style", "border-bottom-style", "border-spacing", "display"} {
			if v := declOf(r, k); v != "" {
				t.Errorf("%s 里写了 %s: %s：收格线只许改颜色。改粗细或样式会把网格重排，"+
					"而行高与列宽是文件里的数（24 片文件头那条'不许有第二个出处'）", sel, k, v)
			}
		}
	}
	// 反向：皮上那族 of-no-* 规则也得真有人挂——删掉 JS 那一句时这一条要红。
	for _, r := range rules {
		m := reOfficeViewClassSel.FindStringSubmatch(r.sel)
		if m == nil {
			continue
		}
		if !written[m[1]] {
			t.Errorf("29 片里有 %q 这一条，可办公窗那七片里没人挂那个类：那条规则是句死话，"+
				"而那一枚钮的按下态说的是另一件事", r.sel)
		}
	}
	if paired == 0 {
		t.Fatalf("正对照失败：%d 枚 of-no-* 类没有一枚在皮上找得到配对规则（选择子的形状改了？)", len(written))
	}

	// 那一枚钮只许调出口，不许自己挂类；出口只许改那一枚类，不许直接改样式。
	body := jsFnBody(t, tabs, "officeCtlBuildSheetView", what)
	if !strings.Contains(body, "officeSheetViewToggleGrid()") {
		t.Errorf("officeCtlBuildSheetView 里没有调 officeSheetViewToggleGrid()：那一页的网格线钮没接出口，" +
			"接的是别处就是第二个写侧")
	}
	if strings.Contains(body, "classList.toggle('of-no-") {
		t.Errorf("builder 自己往根上挂了视图类：那一枚类只归 officeSheetViewToggleGrid 写，两处写就有第三份状态")
	}
	if !strings.Contains(body, "officeTabCtlPaint('xlsx', '视图')") {
		t.Errorf("officeCtlBuildSheetView 按完没重画 xlsx 那一页：线已经收了而那一枚的按下态还停在显出那一档")
	}
	owner := jsFnBody(t, tabs, "officeSheetViewToggleGrid", what)
	for _, dead := range []string{".style.", "setProperty(", "innerHTML", "classList.add("} {
		if strings.Contains(owner, dead) {
			t.Errorf("出口函数里出现了 %s：看法只由那一枚根类的有无管，直接改样式或写死 add 就有了第二个画侧", dead)
		}
	}
	if strings.Count(owner, "classList.toggle(") != 1 {
		t.Errorf("出口函数里 classList.toggle 出现了 %d 次：那一枚视图类应当只有一句", strings.Count(owner, "classList.toggle("))
	}
}
