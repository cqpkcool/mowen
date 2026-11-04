package web

// static_office_deck_style_fence_test.go — 办公窗里'deck 那一条通道与两形共用的那枚颜色读数'这一族的契约围栏。
//
// 编号接在 static_office_view_tab_fence_test.go 的 ⑱ 之后（那一份钉 ⑦~⑫ 与 ⑱，本份钉 ⑲⑳㉑㉔）。
// 切出来单独立一份不是为省行：那一份额外加完 ⑱ 就顶到 1,000 行的体量闸，而这两格问的确实是另外两句话——
// ⑱ 问的是 xlsx 那一页发的样式字段与 sheetproc 那份清单对不对得上，
// ⑲ 问的是 pptx 那一页发的样式字段与 slideproc 那条通道对不对得上（**两份清单重合只有五枚**，
// 合成一份就把'pptx 没有底色'这类真话判成失配，所以两头各问各的），
// ⑳ 问的是两形那三枚色块递出去的是不是同一串币种——那是比字段名更下面的一层，
// 名字全对而值被原生控件静默丢弃，症状是'页面上永远显示黑色'，一句假话。
//
// 两格各钉一件：
//  ⑲ pptx 的'开始'那一页（15i）走的是**第四条**写侧：handler 的 deck 那一路 → slideproc 的段落样式写回。
//     这一格钉五件事：一是 15i 发出的每一枚键必须在那份 deckStyleFields 里、且那份里每一枚都有人发
//     （两头现问，不抄清单，与 ⑧⑱ 同一口径）；二是 'pptx:开始' 必须真登记在 15e 那张 builder 表上，
//     且它点名那位 builder 就住在 15i（登记与实现分家时症状是'那一排永远画不出'）；
//     三是主语不在场时 builder 必须交空数组（⑱ 那条'亮着的空行'的纪律在这一形同样成立）；
//     四是这一片绝不读 getComputedStyle（口径①：算出来的样式会把主题与母版说成文件里写着的）；
//     五是对齐那五枚发出去的词必须与引擎 deckAlign 那张表逐字互逆（现问 slideproc.DeckAlignWords()，
//     页面上多一枚或少一枚都在这条上红）。
//  ⑳ 色块读数那一族：每一枚 input[type=color] 递上去的值必须是 #rrggbb。
//     CSSOM 把颜色序列化成 rgb(...)，原生色块收到不认识的串**静默丢掉**、停在缺省的黑，
//     于是那一格在替文件调一种颜色。这一格钉三条：每一枚 officeCtlColor 的 value 都过 officeStyleHex；
//     officeStyleHex 只有一份且住在 15b（两形共用那把尺）；那三枚 of-st-* 类在 29 片皮上逐枚有规则、
//     皮上也不留没人挂的那一枚（改了类名而忘了搬皮，症状是色块行散成两行、字体框按不动）。
//  ㉔ #ofTabCtl 那一格里「一组」这一层怎么排（图1 的 RibbonGroup 形状）：工厂裹出的控件带、
//     21 片那条弹窗基态、29 片那四条 #ofTabCtl 声明与 .fm-fmt-* 的前缀纪律、15e 那一行
//     「档名 + 开/关」的形状，以及三枚 of-bool* 类与皮的双向配对。它问的不是字段也不是值，
//     是**一组之内谁在上、谁在下**——㉑ 量整行的横向溢出，这一格量组内的纵向分层，
//     两格合起来才是「屏上读得齐」。
//
// 与那两份同一条自我约束：这里不抄任何"期望值清单"，比的都是两侧现读的集合。
// 共用的读者（jsCode / officeJs / jsBlock / jsFnBody）住在本包第一份里，
// officeJsAll / officeCtlBuilderFns / reKindCompare / reOfficeStyleKey 住在 tab 那一份里。

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/slideproc"
	"github.com/mowen/mowen-go/src/internal/web/handler"
)

// reDeckStyleSendCall 15i 里每一次 officeDeckStyleSend 的第二个实参：那一对花括号里的样式字段清单。
// 与 reOfficeStyleSendCall 同一条形状（一层的字面量，里头不许再套花括号）：
// 这一族的每一枚发件都是 `{ 键: 三元或变量 }`，套了对象就要换切法，而换切法这件事本身该由这一格先发现。
// 不吃函数声明那一行：`function officeDeckStyleSend(anchor, style, what)` 的第二个实参不是花括号。
var reDeckStyleSendCall = regexp.MustCompile(`officeDeckStyleSend\([^,]+,\s*\{([^{}]+)\}`)

// reDeckAlignBtn 15i 里每一枚对齐钮发出去的那个词：alignBtn('left', …) 的第一个实参。
// 只认字面量，值那一侧那种 `on ? ” : word` 不吃（那一枚走的是同一批词，由 word 本身钉）。
var reDeckAlignBtn = regexp.MustCompile(`alignBtn\('([a-z][a-z-]*)'`)

// reOfficeStClassLit JS 侧挂出的一枚 of-st-* 类名：只从两处形状里读——
// `cls: 'of-st-…'`（控件自己指定的那一档）与 `className = 'of-st-…'`（构造器里写死的那两枚）。
// 不吃 `key: 'of-st-' + …`：那是 15e 里 docx 三态钮的元素键，不是类名，混进来会让这一格拿键去比皮。
var reOfficeStClassLit = regexp.MustCompile(`(?:cls:\s*|className\s*=\s*)'(of-st-[a-z-]+)'`)

// reOfficeStClassSel 皮上一枚选择子里的 of-st-* 类名（::-webkit-color-swatch 那一族带伪元素的也算同一枚类）。
var reOfficeStClassSel = regexp.MustCompile(`of-st-[a-z-]+`)

// TestStaticOfficeDeckStyleKeysMatchWriteSide 钉文件头那一条 ⑲。
func TestStaticOfficeDeckStyleKeysMatchWriteSide(t *testing.T) {
	deckStyle := officeJs(t, officeShards[8])
	tabs := officeJs(t, officeShards[4])
	all := officeJsAll(t)

	// ① 键名与 handler 那份 deckStyleFields 逐字对齐。
	got := map[string]int{}
	for _, m := range reDeckStyleSendCall.FindAllStringSubmatch(deckStyle, -1) {
		for _, k := range reOfficeStyleKey.FindAllStringSubmatch(m[1], -1) {
			got[k[1]]++
		}
	}
	want := map[string]bool{}
	for _, k := range handler.DeckStyleFieldNames() {
		want[k] = true
	}
	// 正对照：两头都必须非空——JS 侧读空时 unknown 与 missing 都是空，那圈循环就在'谁也不许发'上假绿。
	if len(got) < 5 || len(want) < 5 {
		t.Fatalf("正对照失败：15i 认出 %d 枚样式字段、后端 deckStyleFields 报 %d 枚（切法大概失效了）", len(got), len(want))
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
		t.Errorf("15i 发出的这几枚键不在 handler 那份 deckStyleFields 里：%v ——"+
			"后端会整批顶回一句'未知字段'，页面上是'点了没反应而请求发出去了'", unknown)
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		t.Errorf("handler 的 deckStyleFields 里这几枚键 15i 没画控件：%v ——"+
			"那一档在引擎里改得、在这一窗里说不出（暗参数）。要么补控件，要么在这一页那句'做不到'里点名它", missing)
	}

	// ② 登记与实现同处：'pptx:开始' 必须在 builder 表上，且它点名的那位就住在 15i。
	fns := officeCtlBuilderFns(t)
	fn, registered := fns["pptx:开始"]
	if !registered {
		t.Fatalf("OFFICE_TAB_CTL_BUILDERS 里没有 'pptx:开始'：15b 那句 showHomeCtl 的判据就吃这张表，" +
			"没登记时这一页永远不会画控件（只剩 15d 那条只读回显行）")
	}
	if !strings.Contains(deckStyle, "function "+fn+"(") {
		t.Errorf("'pptx:开始' 点名的 builder %q 不在 15i 里：登记指向别处，"+
			"改这一页的人会翻遍 pptx 那两片找不到它", fn)
	}
	// 反向：整份拼起来的 JS 里这一位只能有一位定义（两处定义时后写的静默盖掉前写的）。
	if n := strings.Count(all, "function "+fn+"("); n != 1 {
		t.Errorf("%q 在九片里定义了 %d 次：JS 里后定义的那一位会静默盖掉前面的，页面上按的是另一件事", fn, n)
	}
	// 表本身在这一片的注册行还在（officeCtlBuilderFns 读 15e，切不出注释里那句'住在 15i'的谎话，
	// 所以这里另问一次：注释说住哪儿不重要，**键写在哪一片**才决定画不画得出）。
	if !strings.Contains(tabs, "'pptx:开始': "+fn+",") {
		t.Errorf("15e 那张表里 'pptx:开始' 那一格不是直指 %s：包一层匿名函数就有第三个出处，"+
			"改名时只改一处会静默失配", fn)
	}

	// ③ 主语不在场时交空数组（⑱ 那条纪律在这一形同样成立：paint 靠这一句回假）。
	build := jsFnBody(t, all, fn, "15i-office-pptx-style.js")
	if !strings.Contains(build, "return [];") {
		t.Errorf("%s 里没有'主语不在场就交空数组'那一句：它现在靠什么说'这一页此刻没有能改的东西'？", fn)
	}
	target := jsFnBody(t, deckStyle, "officeDeckStyleTarget", "15i-office-pptx-style.js")
	if !strings.Contains(target, "st.canStyle") {
		t.Errorf("officeDeckStyleTarget 没问 canStyle：样式写侧有没有只由后端当场答（slideproc.CanStyle），" +
			"不问它就会对一份写不了的文件画一整排按得动的钮")
	}
	for _, l := range strings.Split(deckStyle, "\n") {
		if reKindCompare.MatchString(l) {
			t.Errorf("15i 里出现了按形判据（%s）：这一片本身就只由 'pptx:开始' 那一格调，"+
				"再判一遍形就有了第二把尺子——分叉的形状是'请求发出去，后端回一句样式写侧只认 .pptx'",
				strings.TrimSpace(l))
		}
	}

	// ④ 绝不读算出来的样式：口径①的那条链（烘焙在建行当场）一旦被 getComputedStyle 破掉，
	// 症状与 15b 那条注释写的一样——回显与按下态指着一条文件里根本没写的属性。
	if strings.Contains(deckStyle, "getComputedStyle") {
		t.Error("15i 里出现了 getComputedStyle：pptx 每一处读数必须走 officeInline/officeDeckStyleRead 那两把尺，" +
			"算出来的样式会把主题与母版说成文件里写着的")
	}
	// 正对照这一格：读数的确从这两把尺来（上面那条'不许'在整片零读数时也是恒绿的）。
	if !strings.Contains(deckStyle, "officeInline(") || !strings.Contains(deckStyle, "officeDeckStyleRead(") {
		t.Fatalf("正对照失败：15i 里既读不到 officeInline 也读不到 officeDeckStyleRead——这一片现在靠什么取值？")
	}

	// ⑤ 对齐那五枚发出去的词与引擎的表逐字互逆。
	words := map[string]bool{}
	for _, m := range reDeckAlignBtn.FindAllStringSubmatch(deckStyle, -1) {
		words[m[1]] = true
	}
	engine := slideproc.DeckAlignWords()
	if len(words) == 0 || len(engine) == 0 {
		t.Fatalf("正对照失败：15i 读出 %d 枚对齐词、引擎报 %d 枚（切法或那张表改了？）", len(words), len(engine))
	}
	var extra []string
	for _, e := range engine {
		if !words[e] {
			extra = append(extra, e)
		}
	}
	if len(extra) > 0 {
		t.Errorf("引擎的 deckAlign 认得这几枚对齐词，页面上没有对应那枚钮：%v ——"+
			"那一档改得而说不出（加钮，或在这页那句话里点名）", extra)
	}
	var ghost []string
	for w := range words {
		found := false
		for _, e := range engine {
			if e == w {
				found = true
				break
			}
		}
		if !found {
			ghost = append(ghost, w)
		}
	}
	if len(ghost) > 0 {
		sort.Strings(ghost)
		t.Errorf("页面上这几枚对齐钮发的词引擎不认：%v ——点下去必被拒一句'对齐只认…'，"+
			"是一枚按得动而落不了盘的假旋钮", ghost)
	}

	// ⑥ 发件的信封：deck / anchor / style 三枚键名在这一片只出现一遍（第二处的形状是改信封时只改一处）。
	if n := strings.Count(deckStyle, `{ deck: [{ anchor: anchor, style: style }] }`); n != 1 {
		t.Errorf("15i 里那一句发件信封出现 %d 次（应为 1）：deck/anchor/style 三枚键名有了第二个出处", n)
	}
}

// TestStaticOfficeStyleColorReadoutGoesThroughHex 钉文件头那一条 ⑳。
//
// 这一格管的是**值**而不是键：⑱⑲ 比的是字段名，字段名全对而值被控件静默丢弃时那两格都是绿的。
// 踩过的形状就在这里：officeInline 走 CSSOM，颜色回的是 rgb(34, 61, 154)，
// 而 input[type=color] 只认 #rrggbb——赋一个它认不出的串不报错、不留痕迹，色块停在 #000000，
// 于是那一格从'读数'变成了'替文件调一种颜色'。
func TestStaticOfficeStyleColorReadoutGoesThroughHex(t *testing.T) {
	xlsxStyle := officeJs(t, officeShards[7])
	deckStyle := officeJs(t, officeShards[8])
	ribbon := officeJs(t, officeShards[1])
	both := xlsxStyle + "\n" + deckStyle

	// ① 每一枚色块的 value 都过那把尺。
	callsites := strings.Count(both, "officeCtlColor({")
	hexed := strings.Count(both, "value: officeStyleHex(")
	// 正对照：三枚（xlsx 字色／xlsx 底色／pptx 字色）。读成 0 时下面两条计数都是恒绿。
	if callsites < 3 {
		t.Fatalf("正对照失败：15h+15i 里只数到 %d 枚 officeCtlColor 调用点（构造器换了写法？这一格没有对象可问）", callsites)
	}
	if hexed != callsites {
		t.Errorf("%d 枚色块里只有 %d 枚的 value 走了 officeStyleHex：没过那把尺的那一枚会把 rgb(...) 直接递给 "+
			"input[type=color]，浏览器静默丢掉、色块停在黑色——那一格在替文件调一种颜色", callsites, hexed)
	}
	for _, dead := range []string{"value: officeInline(", "value: officeXlsxCellStyle("} {
		if n := strings.Count(both, dead); n != 0 {
			t.Errorf("15h/15i 里有 %d 处 %s：色块的值不许是裸的 CSSOM 读数（它回的是 rgb(...)）", n, dead)
		}
	}

	// ② 那把尺只有一份，且住在两形共用的 15b（与 officeInline/officeAttrSel 同一条纪律）。
	if n := strings.Count(officeJsAll(t), "function officeStyleHex("); n != 1 {
		t.Errorf("officeStyleHex 定义了 %d 次：两形各一把尺，迟早有一把不认 rgba", n)
	}
	hexFn := jsFnBody(t, ribbon, "officeStyleHex", "15b-office-ribbon.js")
	if !strings.Contains(hexFn, "rgba?") {
		t.Errorf("officeStyleHex 不认 rgba(...)：读侧现在发的是 rgb，但这一族的颜色下一版就可能带 alpha，" +
			"到时候静默回空串＝色块又是一枚没有读数的空框")
	}
	// 认不出来的串必须回空串（回 'black' 或原样递出去都会让调用方那句 blank 兜不住）。
	if !strings.Contains(hexFn, "return ''") {
		t.Errorf("officeStyleHex 里没有'读不出就回空串'那一条：调用方靠空串走 blank 那一档，" +
			"回别的值就是让色块吃一个编出来的颜色")
	}

	// ③ 三枚 of-st-* 类与 29 片那几条规则双向配对（改类名而忘搬皮的形状：色块行散成两行）。
	used := map[string]bool{}
	for _, src := range []string{ribbon, xlsxStyle, deckStyle} {
		for _, m := range reOfficeStClassLit.FindAllStringSubmatch(src, -1) {
			used[m[1]] = true
		}
	}
	if len(used) < 3 {
		t.Fatalf("正对照失败：JS 侧只读出 %d 枚 of-st-* 类名（挂类的形状改了？这一格与皮那三条要一起搬）", len(used))
	}
	rules := officeCSSRules(t, officeCSSRel)
	declared := map[string]bool{}
	for _, r := range rules {
		for _, m := range reOfficeStClassSel.FindAllString(r.sel, -1) {
			declared[m] = true
		}
	}
	for cls := range used {
		if !declared[cls] {
			t.Errorf("JS 挂着 .%s，可 29 片里没有一条含它的规则：那一枚控件只吃到 .of-ctl-v 那一档的宽度，"+
				"色块与取消钮挤成两行——按得动，长得不对", cls)
		}
	}
	for cls := range declared {
		if !used[cls] {
			t.Errorf("29 片里有 .%s 这一条，可 15b/15h/15i 里没人挂它：那条规则是句死话（改名时只搬了一边）", cls)
		}
	}
}

// TestStaticOfficeRibbonCtlRowWraps 钉文件头那一条 ㉑：那一排控件行装不下时要**折行**，
// 不许把最右那一组推进横向滚动区。
//
// 这一格是 2026-11-03 那次真坏掉之后补的，症状与前面二十格都不同源：字段名全对、值也对、
// 落得了盘、控制台干净、e2e 一片绿——而 pptx 的'开始'那一屏四组撑到 1662 像素，视口只有 1400，
// 最右那一组（住的正是「这一页其余那五组本版做不到」那一句）整句被推出可视区。
// 那一格吃的是 21 片给 .fm-fmt-bar 的 overflow-x:auto，于是**溢出是静默的**：
// 不报错、不红、截图才看得出来。而"页面上有一句看不见的真话"与"少画那一句"在用户那一侧是同一件事。
//
// 三层各钉一条（缺一条就有一种坏法活得下来）：
//
//		① 皮：那一格的规则里确实写着 flex-wrap: wrap（删掉它＝回到那次症状）；
//	  ② 同一格：让这一格显形的三条根类（of-tab-ctl / of-start-ctl / of-home-ctl）点的都是 #ofTabCtl
//	     ——折行规则挂在容器上，容器换了名字它就管不着（多一处容器就是多一处没人管的溢出）；
//	  ③ 判据：e2e 那一本里确实有一条**量矩形**的腿（ribbonOverflow + N1/N2/N3），
//	     且它点的页签名单是从 #ofRibbonTabs 现读的。皮写对不等于屏上量得对，
//	     而这一格的红只证明文本在，不证明版式——所以两边都要有名字。
func TestStaticOfficeRibbonCtlRowWraps(t *testing.T) {
	rules := officeCSSRules(t, officeCSSRel)

	// ① 那一格自己写着折行。同一选择子的多条规则要**并起来**看（这一族的皮按判据分块写，
	//    基态那条只管 display，折行那条是后来补的；findRule 只回第一条，用它会把"分两条写"读成"没写"）。
	var merged officeCSSRule
	hits := 0
	for _, r := range rules {
		if r.sel == "#ofRibbon #ofTabCtl" {
			hits++
			merged.decls = append(merged.decls, r.decls...)
		}
	}
	if hits == 0 {
		t.Fatalf("29 片里没有 #ofRibbon #ofTabCtl 这一条：那一格的基态（display:none）都没了，折行更无从谈起")
	}
	if v := declOf(merged, "flex-wrap"); v != "wrap" {
		t.Errorf("那一格的 flex-wrap 是 %q（要的是 wrap）：不折行时它吃 21 片那条 overflow-x:auto，"+
			"最右那一组被静默推出可视区——而那一组住的正是这一页唯一那句'做不到'", v)
	}
	// 正对照：别用"把基态那条删了"来凑成折行——display:none 那一档是可见性唯一的出处（15b 口径①）。
	if v := declOf(merged, "display"); v != "none" {
		t.Errorf("那一格的基态 display 是 %q（要的是 none）：这一格的可见性只由根上那三条类换，"+
			"基态一旦不是 none，'开始'以外的页也会挂着一排空控件", v)
	}

	// ② 三条点亮这一格的根类，点的必须是同一个容器。
	wantRoots := map[string]bool{"of-tab-ctl": false, "of-start-ctl": false, "of-home-ctl": false}
	for _, r := range rules {
		for cls := range wantRoots {
			if strings.HasPrefix(r.sel, "#officeView."+cls+" ") && strings.HasSuffix(r.sel, "#ofRibbon #ofTabCtl") {
				wantRoots[cls] = true
			}
		}
	}
	for cls, ok := range wantRoots {
		if !ok {
			t.Errorf("根类 %s 没有一条指向 #ofRibbon #ofTabCtl 的规则：那一格由谁显形换了出处，"+
				"而折行那条只认这一格（换了容器就还有一条会静默溢出的一排）", cls)
		}
	}

	// ③ e2e 那一本里那条量矩形的腿还在，且它不抄页签名单。
	//    名单里最后一枚 `o.unjust` 是"多那一行是装不下才换的"那条判据的吃口：
	//    把它摘掉，折行规则怎么坏都不会红，而屏上会多出一行没人要的空白行。
	//    那句比较连**容差**一起钉（+ 0.01 而不是 + 1）：实测 2026-11-04 docx 布局页上一行右沿
	//    1218、余量 182、下一组宽 183，差 1 像素是真塞不下，旧容差会把它读成"多折了一行"。
	//    这条针脚只认字面量，为的是把 0.01 改回 1 会当场红，而不是等下一宽度变动冒假红。
	raw, err := os.ReadFile(filepath.Join(mustRepoRoot(t), "e2e", "verify_office_view.js"))
	if err != nil {
		t.Fatalf("读 e2e/verify_office_view.js 失败: %v", err)
	}
	suite := string(raw)
	for _, needle := range []string{"function ribbonOverflow(", "ofRibbonTabs button", "o.unjust",
		"lastRight + r.width <= br.right + 0.01", "'N1 ", "'N2 ", "'N3 "} {
		if !strings.Contains(suite, needle) {
			t.Errorf("e2e 那一本里少了 %s：这一格钉的皮与那条量矩形的腿是**两件事**，"+
				"腿没了就只剩文本在、屏上照样能看不见", needle)
		}
	}
}

// reOfficeBoolClassLit 15e 里挂出的那三枚布尔行类名（of-bools / of-bool-row / of-bool-k）。
// 只认 `className = '…'` 一种写法：这一族的类全在构造器里写死，没走 cls: 那一档。
var reOfficeBoolClassLit = regexp.MustCompile(`className = '(of-bool[a-z-]*)'`)

// reOfficeBoolClassSel 皮上一条选择子里的布尔行类名（与上面那枚配成一对，双向点名）。
var reOfficeBoolClassSel = regexp.MustCompile(`of-bool[a-z-]+`)

// TestStaticOfficeTabCtlGroupIsWordColumn 钉文件头那一条 ㉔：#ofTabCtl 那一格里「一组」这一层怎么排。
//
// 症状与 ㉑ 同源而不同层：㉑ 量的是那一整行装不装得下（横向溢出），这一格量的是**一组之内**
// 控件带与名字带谁在上、谁在下。图2 那句「明显没有对齐」坏的就是这一层——十枚长字钮
// （'与下段同页：开'）把一组撑到比邻居高三行，而名字带是绝对定位压在**各自那一组**的 88px 底缘，
// 于是折出来的第二、第三行的名字带盖在上一行的控件上，组与组的底边也对不齐。
// Word（图1）的形状是每组竖排：控件带在上、名字带落在本组下沿、组与组靠 stretch 共享一条底边。
//
// 六层各钉一条（缺一条就有一种坏法活得下来）：
//   ① 工厂（08h）：控件裹进 .fm-fmt-gbody，组只收「控件带 + 名字带」两层——没有这一层，
//      29 片把组竖排时每一枚控件各占一行（功能区那条从 88px 被顶到 300px 上下）；
//   ② 共用皮（21 片）：那条 gbody 基态还在、还是 inline-flex——弹窗那一路换了包装而观感一字不动；
//   ③ 办公皮（29 片）：#ofTabCtl 那四条承重声明齐（组 column + stretch、控件带折行、名字带回文档流），
//      且凡打在 .fm-fmt-* 上的规则一律带 #ofRibbon——这一片是全局加载的，漏一枚前缀就改到弹窗；
//   ④ 发件侧（15e）：一枚开关是**一行**「档名 + 开/关两枚短钮」且回**一枚**节点，
//      整组收进一枚 .of-bools 网格再作为**一个**孩子交给组（共享一条底边就靠这一句）；
//   ⑤ 那三枚类名与 29 片双向配对：⑳ 那条 of-st-* 配对刻意只读 15b/15h/15i，这一族得自己有一条；
//   ⑥ 一句灰字说明（.of-ctl-hint）住在组的下一层而不是控件带里（xlsx／pptx 那一屏散成两列的根因），
//      且 29 片里那条管它的规则带满 `#ofRibbon #ofTabCtl .fm-fmt-group >` 这一段前缀。
func TestStaticOfficeTabCtlGroupIsWordColumn(t *testing.T) {
	factory := officeJs(t, "split/app.js/08h-doc-ribbon-controls.js")
	fn := jsFnBody(t, factory, "fmFmtGroup", "08h-doc-ribbon-controls.js")

	// ① 控件进的是那一层控件带，不是组本身。
	if !strings.Contains(fn, "className = 'fm-fmt-gbody'") {
		t.Errorf("08h 的 fmFmtGroup 不再裹出 .fm-fmt-gbody：29 片把组竖排时每一枚控件各占一行，" +
			"功能区那条从 88px 被顶到 300px 上下")
	}
	if !strings.Contains(fn, "body.appendChild(c)") {
		t.Errorf("08h 的 fmFmtGroup 有了 .fm-fmt-gbody 却不往里放控件：那一层是个空壳，钮与读数各走各的")
	}
	if strings.Contains(fn, "g.appendChild(c)") {
		t.Errorf("08h 的 fmFmtGroup 又把控件直接挂到组上：组在 #ofTabCtl 里是 column，直挂＝一人一行（图2 那个高度）")
	}
	if !strings.Contains(fn, "g.appendChild(body)") {
		t.Errorf("08h 的 fmFmtGroup 造出控件带却没挂进组：那一组画不出任何一枚控件")
	}

	// ② 共用那片（21）的基态：弹窗那一路吃的仍是横排一行（裁定：原预览页外观一字不改）。
	shared := officeCSSRules(t, ribbonCSSRel)
	g := findRule(shared, ":is(#fmBodyLayout,#ofLayout) .fm-fmt-gbody")
	if g < 0 {
		t.Fatalf("%s 里读不到那条 .fm-fmt-gbody 的基态规则：没有它，文件弹窗那一组里的控件竖着排", ribbonCSSRel)
	}
	if v := declOf(shared[g], "display"); v != "inline-flex" {
		t.Errorf("%s 的 .fm-fmt-gbody 基态 display 是 %q，期望 inline-flex：弹窗那一格是一排控件", ribbonCSSRel, v)
	}

	// ③ #ofTabCtl 那四条承重声明。同一选择子分多条写时后写的赢，所以取最后一条里的值（㉑ 同一读法）。
	office := officeCSSRules(t, officeCSSRel)
	for _, w := range []struct{ sel, prop, val string }{
		{"#ofRibbon #ofTabCtl .fm-fmt-group", "flex-direction", "column"},
		{"#ofRibbon #ofTabCtl .fm-fmt-group", "align-items", "stretch"},
		{"#ofRibbon #ofTabCtl .fm-fmt-gbody", "flex-wrap", "wrap"},
		{"#ofRibbon #ofTabCtl .fm-fmt-gname", "position", "static"},
	} {
		got, n := "", 0
		for _, r := range office {
			if r.sel != w.sel {
				continue
			}
			n++
			if v := declOf(r, w.prop); v != "" {
				got = v
			}
		}
		if got != w.val {
			t.Errorf("29 片 [%s] 的 %s 是 %q（要的是 %q，读到 %d 条规则）：少了这一条，组里那一排与名字带"+
				"就回到图2 那种各压各的排法", w.sel, w.prop, got, w.val, n)
		}
	}
	// 前缀纪律：29 片全局加载，打在 .fm-fmt-* 上而不带 #ofRibbon 的规则会一并改到文件弹窗那条工具栏。
	scoped := 0
	for _, r := range office {
		if !strings.Contains(r.sel, ".fm-fmt-") {
			continue
		}
		if strings.Contains(r.sel, "#ofRibbon") {
			scoped++
			continue
		}
		t.Errorf("29 片的规则 [%s] 打在 .fm-fmt-* 上却没带 #ofRibbon：原预览页那条工具栏会跟着变", r.sel)
	}
	if scoped == 0 {
		t.Fatalf("正对照失败：29 片里没有一条带 #ofRibbon 的 .fm-fmt-* 规则——上面那条前缀纪律已经没对象了")
	}

	// ④ 发件侧：一枚开关是**一行**「档名 + 开/关两枚短钮」，回**一枚**节点。
	tabs := officeJs(t, officeShards[4])
	pair := jsFnBody(t, tabs, "officeStartBoolPair", "15e-office-docx-tabs.js")
	if !strings.Contains(pair, "className = 'of-bool-row'") {
		t.Errorf("officeStartBoolPair 不再裹出 .of-bool-row：档名与两枚钮各是一枚平铺的孩子，皮就管不了"+
			"「哪两枚是一对」——十枚长字钮横排正是图2 撑歪整组的最大来源")
	}
	if !strings.Contains(pair, "k.textContent = o.label") || !strings.Contains(pair, "row.appendChild(k)") {
		t.Errorf("officeStartBoolPair 没把档名那一格造出来并放进那一行：钮上只剩「开/关」，"+
			"页面上读不出这一行说的是哪一档")
	}
	if n := strings.Count(pair, "fmFmtButton("); n != 2 {
		t.Errorf("officeStartBoolPair 发了 %d 枚钮（要的是 2）：这一族一直是「明写 true / 明写 false」两档，"+
			"一枚会猜当前值的开关与三枚钮都是另一种口径", n)
	}
	for _, sfx := range []string{`'of-st-' + o.key + '-on'`, `'of-st-' + o.key + '-off'`} {
		if !strings.Contains(pair, sfx) {
			t.Errorf("officeStartBoolPair 少了 %s：派发键换了名字，⑧ 那条「钮名带 of- 前缀、与后端字段区分」就断了", sfx)
		}
	}
	if !strings.Contains(pair, "return row;") || strings.Contains(pair, "return [") {
		t.Errorf("officeStartBoolPair 回的不是一枚行节点：调用方按「一个孩子」排它，回数组会让那一列散成两列")
	}
	build := jsFnBody(t, tabs, "officeCtlBuildStart", "15e-office-docx-tabs.js")
	if !strings.Contains(build, "className = 'of-bools'") || !strings.Contains(build, "col.appendChild(bools[b])") {
		t.Errorf("officeCtlBuildStart 没把整组开关收进一枚 .of-bools 网格：一人一行地交给组，"+
			"同一组就没有共享的那条底边（名字带各压各的）")
	}
	if !strings.Contains(build, "kids.push(col)") {
		t.Errorf("officeCtlBuildStart 造了网格却没把它作为一个孩子交给组：那一组画不出任何一枚开关")
	}

	// ⑤ 三枚类名与 29 片双向配对（改类名而忘搬皮＝那一行散成两行；皮留死话＝没人知道自己改了什么）。
	used := map[string]bool{}
	for _, m := range reOfficeBoolClassLit.FindAllStringSubmatch(tabs, -1) {
		used[m[1]] = true
	}
	if len(used) < 3 {
		t.Fatalf("正对照失败：15e 里只读出 %d 枚 of-bool* 类名（挂类的形状改了？这一格与皮那三条要一起搬）", len(used))
	}
	declared := map[string]bool{}
	for _, r := range office {
		for _, m := range reOfficeBoolClassSel.FindAllString(r.sel, -1) {
			declared[m] = true
		}
	}
	for cls := range used {
		if !declared[cls] {
			t.Errorf("15e 挂着 .%s，可 29 片里没有一条含它的规则：那一行只吃到 .of-ctl-v 那一档的宽度，档名与两枚钮散成两行", cls)
		}
	}
	for cls := range declared {
		if !used[cls] {
			t.Errorf("29 片里有 .%s 这一条，可 15e 里没人挂它：那条规则是句死话（改名时只搬了一边）", cls)
		}
	}

	// ⑥ 一句灰字说明（.of-ctl-hint）不在控件带里，而在**组的下一层**。
	//    它挨在按钮右边时，xlsx 的「边框」那一组被撑到 597 宽、说明比按钮还高，
	//    那一屏就散成两列（用户：还是乱的）——组在 #ofTabCtl 里是 column，所以提到组的直接下一层
	//    就天然落在本组控件之下、与本组同宽，一句「这一组」指的就是头顶那一排。
	if !strings.Contains(fn, "contains('of-ctl-hint')") || !strings.Contains(fn, "notes.push(c)") {
		t.Errorf("08h 的 fmFmtGroup 不再把 .of-ctl-hint 从控件带里挑出来：说明又挨回按钮右边，"+
			"那一组被一句灰字撑成两列宽")
	}
	if !strings.Contains(fn, "g.appendChild(n)") {
		t.Errorf("08h 的 fmFmtGroup 挑出了说明却没挂到组上：那一句「本版做不到」从页面上消失，"+
			"而它是这一页唯一一句真话")
	}
	hintSel := "#ofRibbon #ofTabCtl .fm-fmt-group > .of-ctl-hint"
	if findRule(office, hintSel) < 0 {
		t.Errorf("29 片里读不到 [%s]：说明那一层的位置与外距换了出处，"+
			"而基态那条 .of-ctl-hint 是按「挨在按钮右边」写的（margin-left:10px）", hintSel)
	}
}
