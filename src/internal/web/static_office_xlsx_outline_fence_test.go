// 围栏 ㉓：xlsx 行分组折叠钮的那一条契约——**钮的形状只由发射侧定义，15c 与皮只搬运**。
//
// 为什么独立一份：⑱（static_office_view_tab_fence_test.go）已经 956 行，再加一条腿就顶到全仓
// 「单文件 ≤1000 行」那道闸（TestNoOversizedSourceFiles 把测试文件一并计入）；㉒ 与这一份同例。
//
// 这一族与 ㉒ 问的不是同一句话：㉒ 问「格式码的算术只住在哪里」，这一份问「纸上那枚钮凭什么存在」。
// 折叠钮是这批里唯一一枚**不发补丁**的控件——它只改纸面上行的可见性，所以写侧那几道编译期与
// 契约信号一个都罩不住它：名字改一个字、皮少一条 position、JS 少一句「只折此刻看得见的行」，
// 页面上都不会出现一句报错，只会安静地变成一枚按下去没反应、或者把邻组明细一起放出来的装饰。
//
// 被钉的五件事（比的是两侧现读的名字与形状，一处期望值清单也不抄）：
//
//	① attribute 名单两侧逐字对得上：JS 读进来却从不自己写的那些（区间那一组）必须真由 html.go
//	  发射；引擎发射而 15c 不读的那些，必须至少被套件读一遍。两个方向落空分别是假旋钮与暗读数。
//	② 钮的类名一枚对三处（发射、点击那一路的选择器、键盘那一路的选择器）：两路用了不同的类，
//	  其中一路就是死的，而这一窗里没有任何东西会说出来。
//	③ 初始那一格的（字形, 说明句, 折叠位）三元组必须与 JS 状态机里「此刻没折」那一支同值——
//	  引擎画的其实是状态机的入口态。它和展开之后写回的那一支分叉，症状是「按一下钮换了个字形，
//	  再按回去却不是原来那个」。
//	④ 折叠那一路必须带着「这一行此刻看不见就跳过」那一句（源: 参考那边 collapse_group 把
//	  currently_hidden_fn 递进闭包，slint-shell/src/main.rs）。少它外层一折就把内层的归属抢走，
//	  再展开外层就把内层刚折的明细全放出来——这一族的假账形状，本轮实测抓到过。
//	⑤ 皮的分工：钮的定位父是行号格自己那条 inline position（源: html.go 无条件 force 那一句），
//	  所以 CSS 里不许再出现第二条 .ws-row-head 的 position；钮本身必须 position:absolute；
//	  而 tr[hidden] 要显式 display:none!important——这一层没有全局 [hidden] 兜底，
//	  hidden 单挂着只是「看不见的一个念头」。
package web

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

// olE2ERel 套件里跑这一族的那一份（① 的反方向要问它：发了却没人读＝暗读数）。
const olE2ERel = "../../../e2e/verify_office_view.js"

// olShardRel 折叠钮的 JS 住的那一片（15c：xlsx 那一形的纸面行为）。
const olShardRel = "split/app.js/15c-office-xlsx.js"

// olEmits 把 html.go 里每一条 fmt.Fprintf 语句拼成一行返回（只留带 data-ol- 的那些）。
// 必须按**语句**读而不是按行读：发射那一族的格式串是跨行拼接的——类名与 aria-label 在第一行，
// data-ol-sum 与字形在第二行。按行扫会把「发射手」与「发射物」读成两条互不相干的语句，
// ③ 要的三元组当场就少两样，而它红起来的样子像「字形正则没匹配上」，看不出色子是行切错的。
func olEmits(t *testing.T, src string) []string {
	t.Helper()
	var out []string
	var cur []string
	depth := 0
	for _, l := range strings.Split(lf(src), "\n") {
		tr := strings.TrimSpace(l)
		// 整行注释先丢掉：它们不参与括号配平（里面写的中文括号不算，ASCII 括号却会算错），
		// 且发射这一族的说明文字里就点名写着 data-ol-*，留着就是把解释当契约。
		if strings.HasPrefix(tr, "//") {
			continue
		}
		if depth == 0 {
			if !strings.HasPrefix(tr, "fmt.Fprintf(") {
				continue
			}
			cur = nil
		}
		cur = append(cur, tr)
		depth += strings.Count(tr, "(") - strings.Count(tr, ")")
		if depth <= 0 {
			depth = 0
			if joined := strings.Join(cur, " "); strings.Contains(joined, "data-ol-") {
				out = append(out, joined)
			}
		}
	}
	// 正对照：区间那一组三枚名字必须同在一句里读得到，否则下面每一条都在空集上绿。
	for _, s := range out {
		if strings.Contains(s, `data-ol-sum="%d"`) && strings.Contains(s, `data-ol-end="%d"`) {
			return out
		}
	}
	t.Fatalf("html.go 的 fmt.Fprintf 语句里拼不出「sum…end 同一句」的发射（认出 %d 句）——"+
		"olEmits 的读法已经不对，这一格比的两侧当场没了一侧", len(out))
	return nil
}

// olAttrNames 现读一份源码里被读／被写／被发射的 data-ol-* 名单（形状由调用方给正则决定）。
// 认空要 Fatal：这一族的判据全是「两侧对得上」，一侧读空时另一侧写什么都绿。
func olAttrNames(t *testing.T, src, re, what string) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for _, m := range regexp.MustCompile(re).FindAllStringSubmatch(src, -1) {
		out[m[1]] = true
	}
	if len(out) == 0 {
		t.Fatalf("%s 里一个 data-ol-* 也没认出（%s）——读法失效，下面的比对会在空集上假绿", what, re)
	}
	return out
}

// olNameBySuffix 从现读到的名单里按后缀认出一枚名字（认不出唯一一枚就 Fatal）。
// 不写死 data-ol-by / data-ol-start 这些串：名字的唯一出处是代码，写死就有第二把尺子。
func olNameBySuffix(t *testing.T, set map[string]bool, suffix string) string {
	t.Helper()
	var hits []string
	for n := range set {
		if strings.HasSuffix(n, suffix) {
			hits = append(hits, n)
		}
	}
	sort.Strings(hits)
	if len(hits) != 1 {
		t.Fatalf("按后缀 %s 认出 %d 枚名字（%v）：这一族每一枚只该有一个，两枚就是两本账", suffix, len(hits), hits)
	}
	return hits[0]
}

// TestStaticOfficeXlsxOutlineKnobContract 钉文件头那五条。
func TestStaticOfficeXlsxOutlineKnobContract(t *testing.T) {
	html := lf(readGo(t, sheetprocHTMLRel))
	js := officeJs(t, olShardRel)
	e2e := jsCode(t, olE2ERel, readRepoFile(t, olE2ERel))

	emits := olEmits(t, html)
	emitted := map[string]bool{}
	for _, s := range emits {
		for _, m := range regexp.MustCompile(`data-ol-[a-z]+`).FindAllString(s, -1) {
			emitted[m] = true
		}
	}
	reads := olAttrNames(t, js, `getAttribute\('(data-ol-[a-z]+)'\)`, olShardRel)
	writes := olAttrNames(t, js, `setAttribute\('(data-ol-[a-z]+)'`, olShardRel)
	e2eReads := olAttrNames(t, e2e, `getAttribute\('(data-ol-[a-z]+)'\)`, olE2ERel)

	// ① 两个方向。
	var phantom []string
	for n := range reads {
		if writes[n] || emitted[n] {
			continue // JS 自己写的那几枚（折叠位、归属、动了几行）引擎本来就不发
		}
		phantom = append(phantom, n)
	}
	sort.Strings(phantom)
	if len(phantom) > 0 {
		t.Errorf("15c 读了 %v 而 html.go 从不发射、这一片也没有一处 setAttribute：那枚钮永远读不到区间，"+
			"按下去什么也不动（假旋钮）。改名的是引擎还是这一片，要当场对上", phantom)
	}
	var dark []string
	for n := range emitted {
		if reads[n] || e2eReads[n] {
			continue
		}
		dark = append(dark, n)
	}
	sort.Strings(dark)
	if len(dark) > 0 {
		t.Errorf("html.go 发射了 %v 而 15c 与套件都不读它：那是一条上不了纸也进不了判据的读数（暗读数）。"+
			"要么让钮的读法接上它，要么把它从发射里摘掉", dark)
	}

	// ② 类名一枚对三处。
	knobs := map[string]bool{}
	for _, s := range emits {
		for _, m := range regexp.MustCompile(`<span class="([a-z0-9-]+)"`).FindAllStringSubmatch(s, -1) {
			knobs[m[1]] = true
		}
	}
	if len(knobs) != 1 {
		t.Fatalf("发射侧认出的钮类名有 %d 枚（%v）：这一族只有一枚钮，两枚就是两条尺子", len(knobs), knobs)
	}
	knobClass := olKeysOf(t, knobs)
	selSites := regexp.MustCompile(`closest\('span\.([a-z0-9-]+)'\)`).FindAllStringSubmatch(js, -1)
	if len(selSites) != 2 {
		t.Fatalf("%s 里按 span.<类名> 认钮的地方有 %d 处，要 2 处（点击那一路 + 键盘那一路）："+
			"少一路就是那一路的钮死了，而页面上没有任何一句话会说出来", olShardRel, len(selSites))
	}
	for _, m := range selSites {
		if m[1] != knobClass {
			t.Errorf("JS 的选择器用了 span.%s 而引擎发的是 .%s：那一路的点击永远落不到钮上", m[1], knobClass)
		}
	}
	css := readRepoFile(t, gridCSSRel)
	if !strings.Contains(reFenceCSSComment.ReplaceAllString(css, ""), "."+knobClass) {
		t.Errorf("%s 里没有任何 .%s 规则：引擎发的这枚 span 没有皮——它会跟着行号文字排，"+
			"而不是贴在这一行的右边界", gridCSSRel, knobClass)
	}

	// ③ 初始三元组 ⇔ 状态机「此刻没折」那一支。
	emitLine := ""
	for _, s := range emits {
		if strings.Contains(s, knobClass) {
			emitLine = s
		}
	}
	glyph := regexp.MustCompile(`>([^<>=\s]+)</span>`).FindStringSubmatch(emitLine)
	goLabel := regexp.MustCompile(`aria-label="([^"]*)"`).FindStringSubmatch(emitLine)
	if len(glyph) != 2 || len(goLabel) != 2 {
		t.Fatalf("发射那一句里读不到初始字形或初始说明句（glyph=%q label=%q）——③ 的两侧少了一侧", glyph, goLabel)
	}
	toggle := jsFnBody(t, js, "officeOutlineToggle", olShardRel)
	glyphTern := regexp.MustCompile(`\.textContent\s*=\s*(\w+)\s*\?\s*'([^']*)'\s*:\s*'([^']*)'`).FindStringSubmatch(toggle)
	labelTern := regexp.MustCompile(`\(\s*(\w+)\s*\?\s*'([^']*)'\s*:\s*'([^']*)'\s*\)\s*\+\s*(\w+)\s*\+\s*'([^']*)'\s*\+\s*(\w+)\s*\+\s*'([^']*)'`).FindStringSubmatch(toggle)
	collSet := regexp.MustCompile(`setAttribute\('data-ol-collapsed',\s*([^;]*)\);`).FindStringSubmatch(toggle)
	if glyphTern == nil || labelTern == nil || collSet == nil {
		t.Fatalf("状态机里那三支三元组读不全（字形 %v / 说明句 %v / 折叠位 %v）——写法换掉之后 ③ 无从可查，"+
			"这一格要跟着搬", glyphTern, labelTern, collSet)
	}
	sentTern := regexp.MustCompile(`^(\w+)\s*\?\s*'([^']*)'\s*:\s*'([^']*)'$`).FindStringSubmatch(strings.TrimSpace(collSet[1]))
	if sentTern == nil {
		t.Fatalf("折叠位写的那一句不是 `X ? 'a' : 'b'` 的形状（%q）——③ 判不了它读回来的哨兵", collSet[1])
	}
	// 三支要吃同一个状态变量：各读一个变量，就意味着「画的那一支」与「说的那一支」看着两次真实状态。
	if glyphTern[1] != labelTern[1] || glyphTern[1] != sentTern[1] {
		t.Errorf("字形按 %s 判、说明句按 %s 判、折叠位按 %s 判：一枚钮的三种表达各读一个状态变量，"+
			"它们什么时候会分叉没人说得清", glyphTern[1], labelTern[1], sentTern[1])
	}
	// 读回来的哨兵必须就是「这一趟把它折上」写进去的那个值，否则第二击不认得自己折过了。
	if !strings.Contains(toggle, "getAttribute('data-ol-collapsed') === '"+sentTern[3]+"'") {
		t.Errorf("折叠位写的是 %s ? %s : %s，可读回来的哨兵不是 %s：折上之后再按，钮不知道它已经折过，"+
			"于是第二下把同一组行又折一遍（读数不动，看着像没反应）",
			sentTern[1], "'"+sentTern[2]+"'", "'"+sentTern[3]+"'", "'"+sentTern[3]+"'")
	}
	// 引擎发的是「此刻没折」那一态；JS 的 folded 是**点击前**的状态，点击后的外观取 true 支，
	// 所以 true 支那三样必须与引擎画的那一格逐字同值。
	if glyphTern[2] != glyph[1] {
		t.Errorf("引擎画的初始字形是 %q 而状态机展开后写回的是 %q：按一次再按回去，钮就不是原来那个了",
			glyph[1], glyphTern[2])
	}
	if want := labelTern[2] + labelTern[5] + labelTern[7]; strings.ReplaceAll(goLabel[1], "%d", "") != want {
		t.Errorf("引擎那句说明「%s」与状态机展开后那句「%s」不是同一串：读屏与套件会拿到两套话",
			strings.ReplaceAll(goLabel[1], "%d", ""), want)
	}
	// 说明句报的那两个数，必须就是区间那两枚 attribute 现读进来的那两个。
	startName := olNameBySuffix(t, emitted, "-start")
	endName := olNameBySuffix(t, emitted, "-end")
	if !strings.Contains(toggle, "var "+labelTern[4]+" = parseInt(btn.getAttribute('"+startName+"'") ||
		!strings.Contains(toggle, "var "+labelTern[6]+" = parseInt(btn.getAttribute('"+endName+"'") {
		t.Errorf("说明句里拼的 %s 与 %s 不是从 %s / %s 现读的那两个数：aria-label 报的行号"+
			"和这枚钮真折的那些行可以各说一套", labelTern[4], labelTern[6], startName, endName)
	}

	// ④ 折叠那一路的「此刻看不见就跳过」，以及展开那一路的归属回问。
	rowVar := regexp.MustCompile(`var (\w+) = sec\.querySelector`).FindStringSubmatch(toggle)
	if rowVar == nil {
		t.Fatalf("%s 里读不到「按行号在这一张表里找 <tr>」那一句（sec.querySelector 的写法变了？）——"+
			"④ 的锚点要跟着搬", olShardRel)
	}
	gate := regexp.MustCompile(`if \(` + rowVar[1] + `\.hasAttribute\('hidden'\)\) continue;`).FindStringIndex(toggle)
	if gate == nil {
		t.Errorf("折叠那一路没有「这一行此刻看不见就跳过」那一句（要找 %s.hasAttribute('hidden') 配 continue）："+
			"少它外层一折就把内层那几行的归属改成外层，再展开外层就把内层刚折的明细全放出来"+
			"（源: 参考那边 collapse_group 递进去的 currently_hidden_fn）", rowVar[1])
	} else if bySet := strings.Index(toggle, "setAttribute('hidden'"); bySet >= 0 && gate[0] > bySet {
		t.Errorf("「此刻看不见就跳过」排在了 setAttribute('hidden') 之后：折叠那一支已经把行藏了才回头判，" +
			"这一句就成了死码（而它看着还在文件里）")
	}
	byName := olNameBySuffix(t, writes, "-by")
	if !strings.Contains(toggle, "getAttribute('"+byName+"')") {
		t.Errorf("展开那一路没有回问行上记的归属 %s：它会连「因为别的原因藏着」的行一起放出来"+
			"（源: CollapseTracker 的第二本账）", byName)
	}

	// ⑤ 皮的分工。正对照先问引擎那条 inline 真的在——否则「CSS 不许再写一份」会在两侧都没有时假绿。
	if !strings.Contains(html, `hs.force("position", "sticky")`) {
		t.Fatalf("%s 里行号格那条 inline position 不见了（正对照）：钮的定位父已经没了，"+
			"下面那条「CSS 不许再写一份」也就在替一个空档作证", sheetprocHTMLRel)
	}
	var knobPos []string
	hiddenRule := 0
	for _, r := range fenceCSSRules(t, css, gridCSSRel) {
		if strings.Contains(r.sel, ".ws-row-head") {
			for _, d := range r.decls {
				if d[0] == "position" {
					t.Errorf("%s 给 .ws-row-head 又写了一条 position:%s：那条钉的是 html.go 的 inline force，"+
						"这里再写一份就是两把尺子（谁盖谁取决于加载次序）", gridCSSRel, d[1])
				}
			}
		}
		// 折叠靠的是 tr[hidden]——它和钮是两条规则，所以判它不能嵌在下面那条类名闸里
		// （嵌进去的写法整段是死码，F11 那个「少了 !important」的变异体就是这么活下来的）。
		if strings.Contains(r.sel, "tr[hidden]") {
			hiddenRule++
			var disp string
			for _, d := range r.decls {
				if d[0] == "display" {
					disp = d[1]
				}
			}
			if !strings.HasPrefix(disp, "none") {
				t.Errorf("%s 里 tr[hidden] 的 display 是 %q，要 none：折叠改的就是 hidden 这一枚属性，"+
					"这一层没有全局 [hidden] 兜底", gridCSSRel, disp)
			}
			if !strings.Contains(disp, "!important") {
				t.Errorf("tr[hidden] 那条 display 没带 !important：表格行的 display 只要被哪条规则接走" +
					"（哪怕另一条带 !important 的 display:table-row），hidden 就只是「看不见的一个念头」")
			}
		}
		if !strings.Contains(r.sel, "."+knobClass) {
			continue
		}
		for _, d := range r.decls {
			if d[0] == "position" {
				knobPos = append(knobPos, d[1])
			}
		}
	}
	if hiddenRule != 1 {
		t.Fatalf("%s 里认出的 tr[hidden] 规则有 %d 条，要恰好 1 条：0 条＝折叠在皮上没有出口（改判据的读法或补规则），"+
			"多条＝两处各决定一次藏不藏", gridCSSRel, hiddenRule)
	}
	if len(knobPos) != 1 || knobPos[0] != "absolute" {
		t.Errorf(".%s 的 position 读数 %v，要且只有一条 absolute：钮要贴在这一行的右边界"+
			"（源: main.rs:1869-1876 的 bx_local = cw_px - btn_size - btn_margin，外边距 1px —— "+
			"绝对定位配 right:1px 就是那一条式子）。跟着文字排的话，行号是几位数就把它挪几位",
			knobClass, knobPos)
	}
}

// olKeysOf 取一枚单元素集合的键（多于一步就 Fatal，调用方已经保证长度）。
func olKeysOf(t *testing.T, m map[string]bool) string {
	t.Helper()
	var out string
	for k := range m {
		if out != "" {
			t.Fatalf("集合里不止一枚（%q 与 %q）", out, k)
		}
		out = k
	}
	return out
}
