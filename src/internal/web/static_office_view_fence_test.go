package web

// static_office_view_fence_test.go — 办公窗（docx / xlsx / pptx 的整窗预览，2026-11-01 起）这一族的契约围栏。
//
// 这一族里没有任何一条判据会编译失败：六格钉的全是'改了没信号、用户点一下才坏'的形状，而坏法分两类缝：
//
//	A 类＝跨语言的缝。功能区给人按的那排钮、回显行读的那条属性，另一端住在 Go 里
//	（写侧是 files/doc-format 的格式闸，读数侧是 sheetproc / slideproc 的发射分支）。
//	两侧不同名时页面不报错：那一格永远回显'默认'，或者按下去后端回 400——两种都是假话。
//	B 类＝两枚宿主的缝。版式那一族的 machinery 现在同时服务文件弹窗与办公窗（门牌在 08l 那张表里），
//	而办公窗里那一行的可见性必须只由根上的类说了算（08f 的 fmFmtMount 每次挂载都写一次
//	bar.hidden = false）。分叉的症状是'停在'插入'那一页，工具栏却又自己冒出来'。
//
// 这一份钉的六件（下面是编号 ①~⑥，② 与 ③ 同住在一格测试里；编号与台账 scratch/officemut 逐条对得上）：
//  ① 宿主表里每一格，在**它那一枚宿主自己的 markup** 里真找得到——拼错门牌时 dsEl 静默回 null，
//     而 machinery 里那 46 处取元素全都写成 `if (el)`，于是一格都不画也不报错。
//  ② 功能区那一行的可见性只有'类'这一个开关（不许出现 #ofEcho / #ofTabNote / #ofRibbonBody 的
//     hidden 写法），且那四条 display 规则齐、次序对——两条特异度都是 (2,2,0) 时赢的是后写的那条。
//  ③ 回显行不挂在 08f 建与拆的那一格里面：挂进去就会被 bar.hidden 与 fmFmtBuildBar 的清空顺手盖掉。
//  ④ 分组名字带在弹窗里整条藏（用户裁定：原预览页外观一字不改）、在办公功能区里逐条放出；
//     且 .of-echo 之下那条 .fm-fmt-* 规则必须带 #ofRibbon——(0,2,0) 顶不过 (1,1,0)，会静默失效。
//  ⑤ 回显行的每个值只读文件里那条声明：不许碰 getComputedStyle（它会把 24 片那三条界面例外算成
//     文件说的），属性名必须在产出侧真的写得出（读一条发射器从不写的名字＝永远答'默认'），
//     那一排里不许出现按得动的东西（'按得动、什么都不做'与'一条空灰带'是同一类假话）。
//  ⑥ 入口只有一处、尺子只有一把：三形进办公窗这条路由 openFile 二选一，切面只发生在开与关两处。
//  ⑦~⑫ 那六格（写侧格式闸、docx 页面键名、说明表与控件表成对、说明句 vs 注册表、字符/段落两族入口、
//     放映页）住在同族的那一份文件 static_office_view_tab_fence_test.go 里，
//     ⑬~⑮（'视图'那一页那一族）住在 static_office_view_skin_fence_test.go 里，
//     ⑯⑰（15g 那片：'设计'那一页发的是文档默认值、'审阅'那一页一枚补丁都不发）住在
//     static_office_docx_default_fence_test.go 里——切在段落边界而不是往体量围栏
//     （repo_size_fence_test.go 的 maxFileLines）登记 allowlist：这些格问的确实是各件事，
//     与上面这六格问的'两枚宿主与回显怎么接上'不是一句。
//     共用的读者（jsCode / officeJs / jsBlock / jsFnBody）住在这一份，编号连续不重排。
//
// 一条自我约束：这里不抄任何"期望值清单"（页签有几枚、组名叫什么、属性有哪几条都不抄），
// 比的都是两侧现读的集合。抄一份就有了第三张表，而第三张表落后时没人会去改前两张。

import (
	"regexp"
	"sort"
	"strings"
	"testing"
)

// officeShards 办公窗这一族住的九片 JS（15 是骨架与开合，15b 功能区，15c/15d 两形各自读什么，
// 15e 是 docx 的'插入／布局'两页控件——那一片的键名正是 ⑧ 要比对的东西；
// 15f 是 pptx 的'幻灯片放映'那一页与放映本身，它一枚补丁都不发，改的是视图而不是文件；
// 15g 是 docx 的'设计／审阅'两页与'插入'那一页补的符号组——那一片发的字段名由 ⑯ 比对
// char／para 那两张表，与 ⑧ 比对 page 那张表同一件事；
// 15h 是 xlsx 的'开始'那一页真控件——那一片发的样式字段名由 ⑱ 现问 handler 那份清单比对；
// 15i 是 pptx 的'开始'那一页真控件——那一片发的样式字段名由 ⑲ 现问 handler 那份 deck 清单比对
// （两套字段表只重合五枚，合成一份清单会让围栏读不出'某一形少一枚控件'，所以两张表各问各的）。
var officeShards = []string{
	"split/app.js/15-office-view.js",
	"split/app.js/15b-office-ribbon.js",
	"split/app.js/15c-office-xlsx.js",
	"split/app.js/15d-office-deck.js",
	"split/app.js/15e-office-docx-tabs.js",
	"split/app.js/15f-office-show.js",
	"split/app.js/15g-office-docx-design-review.js",
	"split/app.js/15h-office-xlsx-style.js",
	"split/app.js/15i-office-pptx-style.js",
}

// officeMarkupRel / modalMarkupRel 两枚宿主各自的 markup 分片（按分片读而不是按整份 index.html 读：
// 这一格要比的是'这个 id 属于哪一枚宿主'，整份语料里两枚宿主的 id 都在，比什么都是恒真）。
const (
	officeMarkupRel = "static/split/index.html/03b-office-view"
	modalMarkupRel  = "static/split/index.html/03-modal-files-trace-review"
)

// officeCSSRel 办公窗那一层皮；ribbonCSSRel 是两面共用的工具栏那一片（名字带的基态住在里面）。
const (
	officeCSSRel = "static/split/style.css/29-office-view.css"
	ribbonCSSRel = "static/split/style.css/21-doc-edit.css"
)

// jsCode 剥掉注释之后的 JS：整行注释（// 与 JSDoc 的 * 续行）一律丢掉。
// 为什么必须剥：⑤ 那几条禁句（getComputedStyle、'button'）在文件头的口径里就作为
// '绝不做什么'被点名写着，不剥的话判据吃的是自己人的说明文字，一写下去就红。
// 只按整行丢、不做逐字符扫描：这几片里没有跨行的字符串常量，按行丢不会误伤代码。
// 末尾那条自查是防'锚点写错把整份文件当成注释'——那种错法会让下面每一格都在空串上假绿。
func jsCode(t *testing.T, rel, src string) string {
	t.Helper()
	var keep []string
	for _, l := range strings.Split(lf(src), "\n") {
		tr := strings.TrimSpace(l)
		if tr == "" || strings.HasPrefix(tr, "//") || strings.HasPrefix(tr, "*") || strings.HasPrefix(tr, "/*") {
			continue
		}
		keep = append(keep, l)
	}
	out := strings.Join(keep, "\n")
	if strings.Contains(src, "function ") && !strings.Contains(out, "function ") {
		t.Fatalf("%s：剥注释之后一行代码都不剩（读法已经不对，本文件的判据全会静默失真）", rel)
	}
	return out
}

// officeJs 读一片办公窗分片的代码（剥注释）。判据一律走这里，别处不许再各写一遍取法：
// 两格各读各的语料时，'那片里其实没写'与'那片被注释吃掉了'在报告里长同一个样。
func officeJs(t *testing.T, rel string) string {
	t.Helper()
	return jsCode(t, rel, readStatic(t, rel))
}

// jsBlock 切出 `var NAME = {` 到与之配对的 `\n  };` 那一段（这几张表都是 IIFE 内两格缩进的顶层 var）。
// 结尾读不到就 Fatal：判据吃不到东西时不许在空串上绿（这一族踩过一次——抄错的锚点会让整格静默空转）。
func jsBlock(t *testing.T, src, decl, what string) string {
	t.Helper()
	at := strings.Index(src, decl)
	if at < 0 {
		t.Fatalf("%s 读不到 %s（改名或挪片了？判据的锚点要跟着搬）", what, decl)
	}
	rest := src[at:]
	end := strings.Index(rest, "\n  };")
	if end < 0 {
		t.Fatalf("%s 里 %s 的结尾读不到（缩进变了？判据要跟着搬）", what, decl)
	}
	return rest[:end]
}

// jsFnBody 切出 `function NAME(` 到与之配对的右括号那一段（逐字符数配对，不假设函数体里没有嵌套块）。
// ⑤ 那两条'只在回显那一族里非法'的判据靠它划界：同一份文件里 officeTabButton 造 button 是合法的
// （页签要能按），同样的写法出现在 officeEchoItem 里就是假旋钮。
func jsFnBody(t *testing.T, src, name, what string) string {
	t.Helper()
	at := strings.Index(src, "function "+name+"(")
	if at < 0 {
		t.Fatalf("%s 里读不到 %s()（改名或删掉了？判据的锚点要跟着搬）", what, name)
	}
	open := strings.Index(src[at:], "{")
	if open < 0 {
		t.Fatalf("%s：%s() 的函数体读不到", what, name)
	}
	depth := 0
	for i := at + open; i < len(src); i++ {
		switch src[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return src[at : i+1]
			}
		}
	}
	t.Fatalf("%s：%s() 的函数体没有配对的右括号", what, name)
	return ""
}

// reSurfPair 宿主表里的一对（`paper: 'ofPaper',`），值只吃标识符，所以注释里的中文不会被误读成条目。
var reSurfPair = regexp.MustCompile(`(\w+): '([A-Za-z_][\w]*)'`)

// surfColumn 从 DOC_SURFACES 里切出一枚宿主的'语义名 → DOM id'。
// 按列切而不是整篇扫：整篇扫会把 modal 与 office 两列混成一份清单，
// 于是'两列撞了同一枚 id'这一种最坏的形状（同一页两枚同名门牌）反而查不出来。
func surfColumn(t *testing.T, src, col string) map[string]string {
	t.Helper()
	block := jsBlock(t, src, "var DOC_SURFACES = {", "08l-doc-surface.js")
	at := strings.Index(block, "\n    "+col+": {")
	if at < 0 {
		t.Fatalf("DOC_SURFACES 里没有 %s 那一列（换宿主的表被拆开了？）", col)
	}
	rest := block[at:]
	end := strings.Index(rest, "\n    },")
	if end < 0 {
		t.Fatalf("DOC_SURFACES.%s 那一列的结尾读不到", col)
	}
	out := map[string]string{}
	for _, m := range reSurfPair.FindAllStringSubmatch(rest[:end], -1) {
		out[m[1]] = m[2]
	}
	if len(out) < 15 {
		t.Fatalf("DOC_SURFACES.%s 只读出 %d 格，判据大概吃漏了（今天这一列有 17 格）", col, len(out))
	}
	return out
}

// TestStaticOfficeSurfaceTableResolvesInBothHosts 钉文件头那一条 ①。
//
// 08l 那张表是'同一套版式 machinery 挂在哪个宿主上'的唯一出处，而表里存的只是 id 字符串。
// 三种坏法都在这一格被抓住：
//
//	两列写成同一枚 id ⇒ 同一页两枚同名门牌，getElementById 只认第一枚，
//	  症状是'在办公窗里改字号，画到弹窗那张看不见的纸上'（两枚宿主的注释里各写着这一句）；
//	办公那一列拼错一个字母 ⇒ dsEl 回 null，而 machinery 那 46 处取元素全写成 `if (el)`，
//	  于是那一格什么都不画、也不报错（人只会看见'办公页是空的'）；
//	只在弹窗 markup 里有的那一格被当成两列共有 ⇒ 换面时办公窗里读不到元素，另一面照旧好。
//
// 判据不抄'哪几格是静态 markup'这份清单：它按'弹窗那一列的 id 在不在弹窗 markup 里'现推，
// 推出来是静态的就要求办公 markup 里也有，推出来不是的（warn / hint / findBox / findCount 那几格
// 由 machinery 现造）就要求 JS 里有 `x.id = dsId('键名')`。表与 markup 谁先改都会红。
func TestStaticOfficeSurfaceTableResolvesInBothHosts(t *testing.T) {
	surf := readStatic(t, "split/app.js/08l-doc-surface.js")
	modal := surfColumn(t, surf, "modal")
	office := surfColumn(t, surf, "office")

	var mk, ok []string
	for k := range modal {
		mk = append(mk, k)
	}
	for k := range office {
		ok = append(ok, k)
	}
	sort.Strings(mk)
	sort.Strings(ok)
	if strings.Join(mk, ",") != strings.Join(ok, ",") {
		t.Errorf("两枚宿主的语义名不同集合（弹窗 %v / 办公 %v）——换面时少的那一格 machinery 拿到空串，症状是那一格永远不画", mk, ok)
	}

	// 门牌不许撞：撞了就是在同一份文档里写了两枚相同 id，而这一族的全部承诺是'两格各自画各自的'。
	usedByID := map[string][]string{}
	for k, v := range modal {
		usedByID[v] = append(usedByID[v], "modal."+k)
	}
	for k, v := range office {
		usedByID[v] = append(usedByID[v], "office."+k)
	}
	for id, who := range usedByID {
		if len(who) > 1 {
			sort.Strings(who)
			t.Errorf("id %q 被 %v 同时用着：同一页两枚同名门牌，只有一枚取得到元素", id, who)
		}
	}

	modalMarkup := readRepoFile(t, modalMarkupRel)
	officeMarkup := readRepoFile(t, officeMarkupRel)
	js := readStatic(t, "app.js")
	statics := 0
	for _, k := range mk {
		mid, oid := modal[k], office[k]
		// 前面那一个空格是这一格的牙齿：写成 id="…" 的话 data-id="…" 也算命中，
		// 而'把 markup 里那枚属性改成别的属性、名字留着'正是变异台账 A3 那一格要抓的坏法
		// （第一版就是这么漏的：判据在子串上恒真，格子活了下来）。
		inModalMarkup := strings.Contains(modalMarkup, ` id="`+mid+`"`)
		inOfficeMarkup := strings.Contains(officeMarkup, ` id="`+oid+`"`)
		if inModalMarkup {
			statics++
			if !inOfficeMarkup {
				t.Errorf("%s：弹窗那一格 %q 写在 markup 里，办公那一格 %q 却没有——这一格在办公窗里永远画不出（dsEl 静默回 null）",
					k, mid, oid)
			}
			continue
		}
		// 现造的那几格：机器必须真的把 id 挂上去，而且两枚都要挂得出来（同一句 dsId 就是同一处判据）。
		if !strings.Contains(js, ".id = dsId('"+k+"')") {
			t.Errorf("%s：两列都不在各自 markup 里，JS 里也找不到 `.id = dsId('%s')`——这一格没人造，取元素必然 null", k, k)
		}
	}
	// 正对照：静态那一类必须占多数，否则上面那条'按弹窗推静态'的分派已经在空转
	//（比如 markup 分片被改名 ⇒ 全部落到现造那一支，而现造那一支只问 JS 里有没有 dsId）。
	if statics < 10 {
		t.Fatalf("正对照失败：17 格里只认出 %d 格是静态 markup，读法大概失效了（弹窗 markup 读到 %d 字节）",
			statics, len(modalMarkup))
	}
	// 反向自查：办公 markup 里出现过的 of* 门牌，反过来也必须在表里有个键——
	// 否则'HTML 加了一格、表里忘了加'这一种坏法没人问（这一格是 markup→表 的方向）。
	for _, m := range regexp.MustCompile(` id="(of[A-Za-z]+)"`).FindAllStringSubmatch(officeMarkup, -1) {
		id := m[1]
		if id == "officeView" || id == "ofTitlebar" || id == "ofTitle" || id == "ofClose" ||
			id == "ofRibbon" || id == "ofRibbonTabs" || id == "ofEcho" || id == "ofTabNote" ||
			id == "ofDesk" || id == "ofFormula" || id == "ofFormulaName" || id == "ofFormulaText" ||
			id == "ofSheetBar" || id == "ofBtnUndo" || id == "ofBtnRedo" || id == "ofTabCtl" ||
			id == "ofDocMain" || id == "ofDocStatus" ||
			id == "ofShow" || id == "ofShowStage" || id == "ofShowNo" ||
			id == "ofShowPrev" || id == "ofShowNext" || id == "ofShowExit" {
			continue // 这些是办公窗独有的（machinery 不认识它们）：两枚钮由 15 片自己绑、其余是纯布局容器。
			// ofTabCtl 也在这份名单里：它是 15e 那一片自己填的'页签控件行'容器，
			// 刻意不进 DOC_SURFACES——那张表的键在两枚宿主里各指一格，而这一格只有办公窗有
			// （文件弹窗那排工具栏是它的脸，一个字都不能变）。
			// ofShow* 这六枚同理：放映覆盖层整族由 15f 自己填、自己绑，弹窗那一格根本没有放映这件事，
			// 所以它没有'两枚宿主各指一格'的对应物，进表就是给 machinery 挂一枚它取不到的键。
			// 这份名单与上面那条判据同格维护：新加一枚办公窗独有的门牌而忘了列进来，这一格会红——
			// 那正是'该进表却只写在 markup 里'与'确实独有'两种形状必须分开判的地方。
		}
		found := false
		for _, v := range office {
			if v == id {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("办公 markup 里的 %q 不在 DOC_SURFACES.office 那一列里：要么该进表（machinery 取不到它），要么该进上面那份独有名单", id)
		}
	}
}

// officeCSSRule 一条 CSS 规则的选择子与声明（按源次序返回，② 那条'次序'判据要的就是这个次序）。
type officeCSSRule struct {
	sel   string
	decls [][2]string
}

// officeCSSRules 复用文档预览那本围栏的切法（同一族 CSS 判据，两个出处就会分叉）。
func officeCSSRules(t *testing.T, rel string) []officeCSSRule {
	t.Helper()
	rs := fenceCSSRules(t, readRepoFile(t, rel), rel)
	out := make([]officeCSSRule, 0, len(rs))
	for _, r := range rs {
		out = append(out, officeCSSRule{sel: r.sel, decls: r.decls})
	}
	return out
}

// findRule 按选择子精确找一条规则（找不到回 -1；选择子已被 fenceCSSRules 压成单空格）。
func findRule(rules []officeCSSRule, sel string) int {
	for i, r := range rules {
		if r.sel == sel {
			return i
		}
	}
	return -1
}

// declOf 那条规则里某个属性的值（没有则空串）。
func declOf(r officeCSSRule, k string) string {
	for _, d := range r.decls {
		if d[0] == k {
			return d[1]
		}
	}
	return ""
}

// TestStaticOfficeRibbonVisibilityIsRootClassOnly 钉文件头那两条 ② 与 ③。
//
// 这一格是整族里最容易'改完当下看不出、下一次点页签才坏'的地方：
// 08f 的 fmFmtMount 每次挂载都无条件写 bar.hidden = false，而版式重画之后它也会被调一次。
// 于是办公窗里只要有任何一处用 hidden 去管功能区那一行的可见性，两条链就打起来——
// 症状正是那条被反复写进注释的话：'停在'插入'那一页，工具栏却又自己冒出来'。
//
// 判据两头都问：JS 侧那三枚 id 不许出现在任何 `.hidden =` 的写法里（这一条按整行匹配，
// 因为写的人必然是先取元素再点属性）；CSS 侧那四条 display 规则必须齐、且次序对——
// of-echo-on 与 of-tab-alt 那两条打的是同一枚 .of-tab-note，特异度都是 (2,2,0)，
// 赢的是源码里后写的那一条，把两对调个次序就静默换脸（这一条是本轮真踩过的形状）。
func TestStaticOfficeRibbonVisibilityIsRootClassOnly(t *testing.T) {
	var code string
	for _, sh := range officeShards {
		code += officeJs(t, sh) + "\n"
	}
	// ② JS 侧：三枚 id 与 hidden 属性不许同现于一行（公式栏与表签条不在此列——那两枚归 15 片独写，
	// 08f 碰不到，用 hidden 是安全的，文件头口径②写的就是这一区分）。
	for _, id := range []string{"ofEcho", "ofTabNote", "ofRibbonBody"} {
		for _, l := range strings.Split(code, "\n") {
			if strings.Contains(l, id) && strings.Contains(l, ".hidden") {
				t.Errorf("办公窗这一族用 hidden 属性管 %s 的可见性：%s —— 那一枚属性归 08f 的 fmFmtMount 写，两处开关迟早分叉", id, strings.TrimSpace(l))
			}
		}
	}
	// 类必须由 officeTabApply 一处换（两个开关同一函数算完，别处再 toggle 就是第二个出处）。
	apply := jsFnBody(t, code, "officeTabApply", "15b-office-ribbon.js")
	for _, cls := range []string{"of-tab-alt", "of-echo-on"} {
		if !strings.Contains(apply, "toggle('"+cls+"'") {
			t.Errorf("officeTabApply 里没有 toggle('%s')：可见性的唯一算式断了", cls)
		}
	}
	if strings.Count(code, "of-echo-on") < 2 {
		t.Errorf("语料里 of-echo-on 只出现 %d 次：加一个类名要同时有算它的地方和拆它的地方，少一处就是换形之后留在屏上",
			strings.Count(code, "of-echo-on"))
	}

	// ② CSS 侧：四条规则齐、且回显那两条排在 of-tab-alt 那两条之后。
	rules := officeCSSRules(t, officeCSSRel)
	want := []struct {
		sel, prop, val string
	}{
		{"#officeView.of-tab-alt #ofRibbon .fm-fmt-bar", "display", "none"},
		{"#officeView.of-tab-alt #ofRibbon .of-tab-note", "display", "flex"},
		{"#officeView.of-echo-on #ofRibbon .of-echo", "display", "flex"},
		{"#officeView.of-echo-on #ofRibbon .of-tab-note", "display", "none"},
	}
	for _, w := range want {
		i := findRule(rules, w.sel)
		if i < 0 {
			t.Errorf("%s 里找不到规则 [%s]：这一窗的可见性整族是靠它换的", officeCSSRel, w.sel)
			continue
		}
		if got := declOf(rules[i], w.prop); got != w.val {
			t.Errorf("%s [%s] 的 %s 是 %q，期望 %q", officeCSSRel, w.sel, w.prop, got, w.val)
		}
	}
	altIdx, echoIdx := findRule(rules, want[1].sel), findRule(rules, want[3].sel)
	if altIdx >= 0 && echoIdx >= 0 && echoIdx < altIdx {
		t.Errorf("%s 里 of-echo-on 那条 [%s] 排在 of-tab-alt 那条之前：两条特异度都是 (2,2,0)，先写的被后写的顶掉，"+
			"症状是点过一格之后上一句只读说明还挂在回显上面", officeCSSRel, want[1].sel)
	}
	// 基态：回显行不显形（露不露只由根上那个类判），否则它会在'还没点过任何东西'时画一排'—'。
	base := findRule(rules, ".of-echo")
	if base < 0 {
		t.Fatalf("%s 里读不到 .of-echo 那条基态规则", officeCSSRel)
	}
	if got := declOf(rules[base], "display"); got != "none" {
		t.Errorf(".of-echo 的基态 display 是 %q，期望 none：回显行必须在'没点过'时不显形", got)
	}

	// ③ 回显行不许挂在 08f 建与拆的那一格里面：那一格的 hidden 与 innerHTML 都不归这一族管。
	//
	// 这一腿以前量的是'两枚 id 之间有没有落进一个 </div>'——那是**两枚元素紧邻时**才成立的代理。
	// 2026-11-02 在它们中间插了 #ofTabCtl 那一格（它自带一个 </div>），代理就此把'挂在里面'读成
	// '挂在外面'：变异台账 B6 那一格（把回显行挪进工具栏那一格）当场存活。所以改成现读 DOM 祖先链，
	// 中间隔几格都判得动，也不再需要'两枚 id 的次序'这种跟着排版变的锚点。
	anc := ocrHTMLAncestries(t, lf(readRepoFile(t, officeMarkupRel)))
	echo, has := anc["ofEcho"]
	if !has {
		t.Fatalf("办公 markup 里读不到 #ofEcho 的祖先链：那一格改名了，还是扫描的切法失效了？")
	}
	// 正对照：链子必须真读出东西——空链时上面那条判据在任何 markup 上都不会红，那就是装饰。
	if len(echo) == 0 {
		t.Fatalf("正对照失败：#ofEcho 的祖先链是空的（它读起来像 markup 的根），这一腿在任何形状上都不会红")
	}
	if containsStr(echo, "ofRibbonBody") {
		t.Errorf("#ofEcho 挂在 #ofRibbonBody 里面（祖先链 %v）：08f 的 fmFmtMount 每次挂载写 bar.hidden=false、"+
			"fmFmtBuildBar 每次重建清空它的子树，"+
			"回显行会在换形与重画两个时机被那一族顺手抹掉", echo)
	}
	// ③' 放映覆盖层挂在 #ofLayout **里面**：纸面那一张幻灯片的全部样式（画布身份、那根绝对
	// 定位的轴、图片裁切的位移公式）都写成 `:is(#fmBodyLayout,#ofLayout) .ws-slide` 一族，
	// 挂在外面（比如 #officeView 的直接子节点）时克隆进去就是一张没有版面的白纸——不报错、不红，
	// 只是放映画面上一个形状都没有。与上面那条同一把尺（现读祖先链，不数 </div>）。
	show, hasShow := anc["ofShow"]
	if !hasShow {
		t.Fatalf("办公 markup 里读不到 #ofShow 的祖先链：那一格改名了，还是没挂进 %s？", officeMarkupRel)
	}
	if !containsStr(show, "ofLayout") {
		t.Errorf("#ofShow 的祖先链 %v 里没有 ofLayout：放映的克隆吃不到 :is(#fmBodyLayout,#ofLayout) .ws-slide 那一族选择子，"+
			"画面上不会有形状", show)
	}

	// ②' 凡是自己写着 hidden、而 29 片给它这一类写过**基态 display** 的那一枚元素，
	// 都必须自带一条 `X[hidden]{display:none…}` 配对。
	// 全站没有 [hidden] 的兜底规则（这条实测坑记在'弹窗层叠天花板'那一份里），作者侧的 display
	// 会把 hidden 顶掉：症状是'关掉的那一层还在吃点击'——放映关掉之后整屏仍是黑的，
	// 而 JS 与 DOM 属性两边一切正确，只有鼠标知道。
	// 两头取交集而不是只扫 markup：#ofFormatNote 那一枚也带 hidden，可它这一族从没写过 display
	// （吃的是 UA 那一条），给它硬配一条规则就是替一条不存在的冲突补墙。
	hidden := officeHiddenClasses(t, lf(readRepoFile(t, officeMarkupRel)))
	checked := 0
	for _, c := range hidden {
		b := findRule(rules, "."+c)
		if b < 0 || declOf(rules[b], "display") == "" {
			continue // 这一片没给这一类写过 display：hidden 吃的是 UA 那一档，没有可顶的东西
		}
		checked++
		i := findRule(rules, "."+c+"[hidden]")
		if i < 0 {
			t.Errorf("%s 里没有 [%s][hidden] 这条规则：%s 的基态 display 是 %q，而那一类元素自己带着 hidden——"+
				"关掉之后那一层还在吃点击", officeCSSRel, c, c, declOf(rules[b], "display"))
			continue
		}
		if got := declOf(rules[i], "display"); !strings.HasPrefix(got, "none") {
			t.Errorf("%s [%s][hidden] 的 display 是 %q，开头必须是 none", officeCSSRel, c, got)
		}
	}
	// 正对照：交必须非空——三枚横栏（公式栏 / 表签条 / 放映）在 29 片里都有基态 display，
	// 一条都算不出来说明 markup 或那几条规则的形状漂了，这一腿就成了装饰。
	if checked == 0 {
		t.Fatalf("正对照失败：%s 里既找不到带 hidden 的元素、也找不到给它写的基态 display，这一腿没对象了", officeCSSRel)
	}
}

// reOfficeTagAny 一枚开标签（含属性串）。办公 markup 是手写的，标签名就是那五个。
var reOfficeTagAny = regexp.MustCompile(`(?s)<(div|span|input|button|aside)\b([^>]*)>`)

// reOfficeClassAttr 属性串里的 class="…"。
var reOfficeClassAttr = regexp.MustCompile(`(?i)class\s*=\s*"([^"]*)"`)

// reOfficeBareHidden 抹掉引号内容之后，一枚独立的 hidden 词（不吃 aria-hidden：它前面是连字符）。
var reOfficeBareHidden = regexp.MustCompile(`(^|[^\w-])hidden([^\w-]|$)`)

// officeHiddenClasses 办公 markup 里那些**自己带着 hidden 属性**的元素的类名（一枚多类则逐个给）。
// 抹掉引号里的东西再判 hidden：aria-label 的文案里将来出现'hidden'这个词时，判据不能吃它。
func officeHiddenClasses(t *testing.T, markup string) []string {
	t.Helper()
	var out []string
	for _, m := range reOfficeTagAny.FindAllStringSubmatch(markup, -1) {
		attrs := m[2]
		if reOfficeBareHidden.MatchString(regexp.MustCompile(`"[^"]*"`).ReplaceAllString(attrs, `""`)) {
			cm := reOfficeClassAttr.FindStringSubmatch(attrs)
			if cm == nil {
				t.Errorf("%s 里有一枚带 hidden 的元素没有 class：%s —— 那条 [hidden] 配对规则无处可写，"+
					"要么给它补类名，要么改用这一族别的开关", officeMarkupRel, strings.TrimSpace(attrs))
				continue
			}
			out = append(out, strings.Fields(cm[1])...)
		}
	}
	sort.Strings(out)
	return out
}

// TestStaticOfficeGroupCaptionScopedToRibbon 钉文件头那一条 ④。
//
// 分组名字带（.fm-fmt-gname）是 08h 那个工厂两面共发的，而用户裁定原预览页外观一字不改：
// 基态必须在共用那一片（21）里整条藏、且**不带** :is() 宿主前缀（带了就等于把办公窗也一起藏掉，
// 而办公窗那三页图上每组底下都写着组名）；放出来那一手只能在 29 里带 #ofRibbon 做。
//
// 第二条是本族真踩过的一种静默失效：`#ofRibbon .fm-fmt-group` 的特异度是 (1,1,0)，
// 在它后面写一条 `.of-echo .fm-fmt-group { gap: 0 }`（(0,2,0)）会被顶掉——不报错、不红，
// 只是那一排读数的组内缝照旧是 1px，把一组撑到下一组底下。所以凡打在 .of-echo 里的
// .fm-fmt-* 规则都必须带 #ofRibbon 前缀（这一条按'选择子里同时出现这两个类'判，不抄属性名）。
func TestStaticOfficeGroupCaptionScopedToRibbon(t *testing.T) {
	shared := officeCSSRules(t, ribbonCSSRel)
	i := findRule(shared, ".fm-fmt-gname")
	if i < 0 {
		t.Fatalf("%s 里读不到那条不带前缀的 .fm-fmt-gname 基态规则（弹窗那一格的名字带藏哪儿了？）", ribbonCSSRel)
	}
	if got := declOf(shared[i], "display"); got != "none" {
		t.Errorf("%s 的 .fm-fmt-gname 基态 display 是 %q，期望 none：原预览页会多出三页参考图上才有的名字带", ribbonCSSRel, got)
	}
	if strings.Contains(shared[i].sel, ":is(") {
		t.Errorf("%s 那条基态规则加了宿主前缀（[%s]）：办公窗里名字带会跟着一起被藏", ribbonCSSRel, shared[i].sel)
	}

	office := officeCSSRules(t, officeCSSRel)
	j := findRule(office, "#ofRibbon .fm-fmt-gname")
	if j < 0 {
		t.Fatalf("%s 里读不到 #ofRibbon .fm-fmt-gname 那一条（名字带放出在哪儿了？）", officeCSSRel)
	}
	if got := declOf(office[j], "display"); got != "block" {
		t.Errorf("%s #ofRibbon .fm-fmt-gname 的 display 是 %q，期望 block：它要在办公功能区里露出来", officeCSSRel, got)
	}
	for _, r := range office {
		if strings.Contains(r.sel, ".of-echo") && strings.Contains(r.sel, ".fm-fmt-") &&
			!strings.HasPrefix(r.sel, "#ofRibbon") {
			t.Errorf("%s 的规则 [%s] 打在回显行的 .fm-fmt-* 上却没带 #ofRibbon 前缀："+
				"`#ofRibbon .fm-fmt-group` 是 (1,1,0)，这条只有 (0,2,0)，会被静默顶掉", officeCSSRel, r.sel)
		}
	}
	// 正对照：上面那条判据的靶子必须真的存在（今天恰好一条），否则它可以对着空集一直绿。
	hit := 0
	for _, r := range office {
		if strings.HasPrefix(r.sel, "#ofRibbon .of-echo .fm-fmt-") {
			hit++
		}
	}
	if hit == 0 {
		t.Fatalf("正对照失败：%s 里一条 `#ofRibbon .of-echo .fm-fmt-*` 都没有——上面那条特异度判据已经没对象了", officeCSSRel)
	}
}

// reInlineProp officeInline(元素, '属性名') 那一次读。
var reInlineProp = regexp.MustCompile(`officeInline\([^,]+,\s*'([a-z-]+)'\)`)

// echoProducer 两形各自的'读数从哪来'：回显那一族读的 CSS 属性必须由产出侧真的写进 DOM。
// 读一条发射器从不写的名字不会报错——它永远回空串，于是那一格永远答'默认'，
// 而'默认'看着像一条真读数，这是这一族最难看出来的一种假话。
var echoProducer = map[string]string{
	"split/app.js/15c-office-xlsx.js": "../sheetproc/html.go",
	"split/app.js/15d-office-deck.js": "../slideproc/html.go",
}

// TestStaticOfficeEchoReadsOnlyWhatTheFileSays 钉文件头那一条 ⑤。
//
// 三件事一起钉，因为它们是同一条口径（'回显行说的是文件里写着什么'）的三个漏点：
//   - 不许碰 getComputedStyle：它会把全局样式算成文件说的（24 片那三条'文件里根本没有这一列数'
//     的界面例外就是那样被读成'Excel 里设过的'）；
//   - 每一条 officeInline 读的属性名必须在产出侧那份 Go 里以同名出现（add/force 的第一个参数）；
//   - 那一排里不许出现按得动的东西（button/input/select），也不许有 cursor：
//     它是读数不是控件，'按得动、什么都不做'与'一条空灰带'是同一类假话。
func TestStaticOfficeEchoReadsOnlyWhatTheFileSays(t *testing.T) {
	for _, sh := range officeShards {
		code := officeJs(t, sh)
		if strings.Contains(code, "getComputedStyle") {
			t.Errorf("%s 里读了 getComputedStyle：回显行会把全局样式当成文件里写的属性（口径⑤）", sh)
		}
	}
	// ① 每条读数都要走 officeInline：直接写 el.style.xxx 会绕过'去掉后端给字体名加的那对引号'那一步，
	// 于是回显行上的字体名带着一对引号，而引号是那条声明的皮不是值。
	for _, sh := range []string{"split/app.js/15c-office-xlsx.js", "split/app.js/15d-office-deck.js"} {
		code := officeJs(t, sh)
		// 缩略图那一族是这一片里唯一**写** style 的地方（按槽宽 scale 一档、槽高按比例定死），
		// 它读的是 offsetWidth/clientWidth 那几个盒子量，不读文件里的声明，所以先整段摘掉再判。
		if sh == "split/app.js/15d-office-deck.js" {
			code = strings.Replace(code, jsFnBody(t, code, "officeDeckDraw", sh), "", 1)
		}
		if i := strings.Index(code, ".style."); i >= 0 {
			t.Errorf("%s 里直接摸了 el.style.（…%q…）：读文件声明只有 officeInline() 一个出口，"+
				"绕开它就跳过了'去掉后端给字体名加的那对引号'那一步", sh, code[i:min(i+40, len(code))])
		}
		prod := readRepoFile(t, echoProducer[sh])
		props := map[string]bool{}
		for _, m := range reInlineProp.FindAllStringSubmatch(code, -1) {
			props[m[1]] = true
		}
		if len(props) < 6 {
			t.Fatalf("%s 只认出 %d 条属性读法，切法大概失效了（正对照）", sh, len(props))
		}
		var missing []string
		for p := range props {
			if !strings.Contains(prod, `"`+p+`"`) {
				missing = append(missing, p)
			}
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			t.Errorf("%s 读的这些属性在产出侧那份 Go 里以该名字根本不存在（%v）——那一格会永远答'默认'，"+
				"而'默认'看着像一条真读数", sh, missing)
		}
	}
	// ② 回显那一族里不许造按得动的东西。划界按函数体：同一份文件里 officeTabButton 造 button 合法。
	item := jsFnBody(t, officeJs(t, "split/app.js/15b-office-ribbon.js"), "officeEchoItem", "15b-office-ribbon.js")
	group := jsFnBody(t, officeJs(t, "split/app.js/15b-office-ribbon.js"), "officeEchoGroup", "15b-office-ribbon.js")
	for _, tag := range []string{"'button'", "'input'", "'select'", "'textarea'"} {
		if strings.Contains(item, tag) || strings.Contains(group, tag) {
			t.Errorf("回显行里造了 %s：那一排是读数，给它一枚按得动的控件就是假旋钮", tag)
		}
	}
	for _, r := range officeCSSRules(t, officeCSSRel) {
		if strings.Contains(r.sel, ".of-echo") && declOf(r, "cursor") != "" {
			t.Errorf("%s 的规则 [%s] 给回显那一族写了 cursor:%s：指针形状是在说'这里能按'，而它什么都按不动",
				officeCSSRel, r.sel, declOf(r, "cursor"))
		}
	}
	// ③ 值必须走 textContent（文件内容进 innerHTML 就是给自己造一条注入路径）。
	for _, fn := range []string{"officeEchoItem", "officeEchoGroup"} {
		body := jsFnBody(t, officeJs(t, "split/app.js/15b-office-ribbon.js"), fn, "15b-office-ribbon.js")
		if strings.Contains(body, "innerHTML") {
			t.Errorf("%s() 里用了 innerHTML：那一排画的是文件里的字符串", fn)
		}
	}
}

// reTabList OFFICE_RIBBON_TABS 里的一行名单（`    docx: ['开始', …],`）。
var reTabList = regexp.MustCompile(`(?m)^    (\w+): \[([^\]]*)\]`)

// reQuoted 一个 JS 字符串字面量里的内容。
var reQuoted = regexp.MustCompile(`'([^']+)'`)

// TestStaticOfficeEntryIsOneCallSiteAndOneRuler 钉文件头那一条 ⑥。
//
// 用户裁定是'点三形直接进办公窗，而 #fileModal 的外观与行为一个字都不改'。
// 这条裁定只有两个落点：入口那一处二选一，以及'哪几形进这一窗'的那把尺子。
// 两处都能长出新写点：
//
//	入口多一处 ⇒ 办公窗与弹窗同时开（两枚宿主的 id 不撞，所以两格同时画着同一份文件，
//	  而 machinery 只有一份状态——翻页翻的是看不见的那一格）；
//	尺子多一把 ⇒ 有人在这片里再写一遍扩展名正则，于是'页签开不开'与'后端有没有读者'分叉，
//	  症状是点下去 400，或反过来一份 xlsx 落进 Word 那一排工具栏里。
func TestStaticOfficeEntryIsOneCallSiteAndOneRuler(t *testing.T) {
	js := readStatic(t, "app.js")
	if n := strings.Count(js, "OfficeView.open("); n != 1 {
		t.Errorf("语料里 OfficeView.open( 出现 %d 次，期望恰好 1 次（openFile 那一处二选一）——"+
			"多一处就是两枚宿主同时开，而 machinery 的状态只有一份", n)
	}
	if n := strings.Count(js, "docSurfaceSet('"); n != 2 {
		t.Errorf("docSurfaceSet( 的调用点有 %d 处，期望恰好 2 处（开与关）——第三处一切，"+
			"就会出现'弹窗开着而办公页的纸面被它重画'", n)
	}
	skel := officeJs(t, officeShards[0])
	// 尺子只有一把：kind 必须由 layoutReaderByName 反查，这片里不许出现第二份扩展名判据。
	if !strings.Contains(skel, "layoutReaderByName(") {
		t.Error("officeKindByName 没走 layoutReaderByName（扩展名→kind 的唯一出处）——它自己判扩展名就是第二把尺子")
	}
	for _, forbidden := range []string{"DOC_EXT_RE", "LAYOUT_EXT_KIND[", `/\.(docx`} {
		if strings.Contains(skel, forbidden) {
			t.Errorf("15 片里出现了第二把尺子 %s：扩展名清单只许住在 08e 那张表与那条正则里", forbidden)
		}
	}

	// 两张表的定义域必须同一份名单：OFFICE_KIND_CLASS 是'进不进这一窗'，OFFICE_RIBBON_TABS 是
	// '这一窗里那一形的页签'。分叉的两种症状都是静默的——多出来的那一形没有页签行（功能区整条空），
	// 少掉的那一枚则永远取不到名单（officeRibbonTabs 走 null 那一支把两枚类都摘掉）。
	kinds := map[string]bool{}
	for _, m := range regexp.MustCompile(`([a-z]+): 'of-kind-`).FindAllStringSubmatch(skel, -1) {
		kinds[m[1]] = true
	}
	if len(kinds) != 3 {
		t.Fatalf("OFFICE_KIND_CLASS 读出 %d 形，期望 3 形（判据读不到东西时下面几条会假绿）", len(kinds))
	}
	ribbons := jsBlock(t, officeJs(t, officeShards[1]), "var OFFICE_RIBBON_TABS = {", "15b-office-ribbon.js")
	allTabs := map[string]bool{}
	listed := 0
	for _, m := range reTabList.FindAllStringSubmatch(ribbons, -1) {
		listed++
		if !kinds[m[1]] {
			t.Errorf("页签名单里有 %q 这一形，OFFICE_KIND_CLASS 却不认它（这一形进不了办公窗）", m[1])
		}
		for _, q := range reQuoted.FindAllStringSubmatch(m[2], -1) {
			allTabs[q[1]] = true
		}
		if q := reQuoted.FindAllStringSubmatch(m[2], -1); len(q) == 0 || q[0][1] != "开始" {
			t.Errorf("%s 那一形的页签名单第一个不是'开始'——选中态是按名单第 0 枚给的，换形就会亮在别处", m[1])
		}
	}
	if listed != len(kinds) {
		var want []string
		for k := range kinds {
			want = append(want, k)
		}
		sort.Strings(want)
		t.Errorf("页签名单有 %d 形，进窗名单有 %d 形（%v）——少的那一形功能区整条空", listed, len(kinds), want)
	}

	// 每一页那句话的查表里不许留着没人挂的页签：改名之后旧键就永远取不到，
	// 而取不到时回落到通用那一句——页面不报错，只是那一页的说法变模糊，没人会去查表。
	notes := jsBlock(t, officeJs(t, officeShards[1]), "var OFFICE_TAB_NOTE = {", "15b-office-ribbon.js")
	for _, m := range regexp.MustCompile(`(?m)^    ([^:']+): '`).FindAllStringSubmatch(notes, -1) {
		if !allTabs[m[1]] {
			t.Errorf("OFFICE_TAB_NOTE 里的 %q 不是任何一形的页签名：那句话说得再好也永远不会被读到", m[1])
		}
	}
	// 通用那一句必须真的接得住（名单里出现一条表里没有的页签时，它是唯一出口）。
	if !strings.Contains(js, "OFFICE_TAB_NOTE_FALLBACK") {
		t.Error("回落那句 OFFICE_TAB_NOTE_FALLBACK 没被用上：新加一页而忘了配一句话时，那一页会显示空白")
	}
}
