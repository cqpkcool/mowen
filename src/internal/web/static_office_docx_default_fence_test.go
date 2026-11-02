package web

// static_office_docx_default_fence_test.go — 办公窗 docx 的'设计／审阅'两页与'插入'那一页
// 补的符号组（15g 那一片）的契约围栏。编号 ⑯⑰，接 static_office_view_tab_fence_test.go 的 ⑦~⑫
// 与 static_office_view_skin_fence_test.go 的 ⑬~⑮。
//
// 为什么单独成一本而不是加进 ⑦~⑫ 那一份：那一份已经 807 行，再加两格就顶过 repo_size_fence_test.go
// 那道 1,000 行的体量闸。切在段落边界而不是去登记 allowlist，是因为这一族问的确实是另一句话——
// ⑦~⑫ 问的是'某一枚钮落不落得盘'，这两格问的是'落的是哪一族的哪一个宿主，以及那句话是不是真话'：
//
//	⑯ '设计'那一页发的不是直接格式，是文档默认值：同一批字符／段落字段名走的是
//	  default_char / default_para 那两枚键、宿主是 w:docDefaults，回显源是 defaults 而不是某一节的页面读数。
//	  这三样任何一样分叉，症状都是'改完纸面不动'或'按下去回一句没有这些字段'。
//	⑰ '插入'那一页的符号与日期走的是整段重写（edit.texts），'审阅'那一页一枚补丁都不发、
//	  读的是纸面，而它的字数与右下角状态栏必须是同一把尺子。
//
// 与前几本同一条自我约束：这里不抄任何期望值清单——后端那两张字段表由 toolimpl 自报，
// '哪一形的哪一页长了真控件'由 15e 那张 builder 表自报，被复用的那三把尺子由 app.js 现读。

import (
	"regexp"
	"sort"
	"strings"
	"testing"

	toolimpl "github.com/mowen/mowen-go/src/internal/tool/impl"
)

// reOfficeDefRow 设计页两张默认值表里的一行（`{ key: 'font', group: 'char', …`）。
// 必须一次读到族别：那一枚 group 决定这份补丁挂在 default_char 还是 default_para 下面，
// 而挂在错的那枚下面后端不会报错——它会照字面把字符字段读成段落字段名，回一句'没有这些字段'，
// 或者更坏：两族真有的同名字段被静默收进另一族。
var reOfficeDefRow = regexp.MustCompile(`\{ key: '([a-z_0-9]+)', group: '([a-z]+)'`)

// reOfficeWireDefaultKey word_tools.go 里那两枚文档默认值的键名（后端权威的拼法）。
var reOfficeWireDefaultKey = regexp.MustCompile(`"(default_char|default_para)"`)

// officeDefaultRows 切出一张默认值表并按键名收其族别。
// 表的行数与带 group 的行数不等时直接 Fatal：那一格漏了 group 就等于这一整格在缺项上假绿，
// 而'漏了一行族别'正是这份表最可能长出的样子（添控件的人抄的是隔壁那行的 label，不是 group）。
func officeDefaultRows(t *testing.T, src, decl, what string) map[string]string {
	t.Helper()
	blk := jsArrayBlock(t, src, decl, what)
	rows := map[string]string{}
	keys := reOfficeCtlKey.FindAllStringSubmatch(blk, -1)
	for _, m := range reOfficeDefRow.FindAllStringSubmatch(blk, -1) {
		if old, dup := rows[m[1]]; dup {
			t.Errorf("%s 里 %s 出现两次（族别 %s / %s）：同一枚字段两处控件时回显读一处、发回另一处",
				what, m[1], old, m[2])
		}
		rows[m[1]] = m[2]
	}
	if len(keys) != len(rows) {
		t.Fatalf("正对照失败：%s 里 %d 枚 { key: … } 只读出 %d 枚带 group 的行（读法失效，还是那一行真漏了族别？）",
			what, len(keys), len(rows))
	}
	return rows
}

// TestStaticOfficeDesignPageWritesDocumentDefaults 钉文件头那一条 ⑯。
//
// '设计'那一页与'布局'那一页在页面上长得一样（同一族 of-ctl-* 的输入框与下拉），落到文件上是两个宿主：
// 这里写的是 styles.xml 的 w:docDefaults，改的是'没有直接格式的段落与 run 跟着动'那一整篇；
// 布局那一页写的是一节的页面设置。四条必须同时成立：
//
//	字段名在后端那两张表里（现问 toolimpl.CharFieldKeys()/ParaFieldKeys()，不抄清单）；
//	族别对——字符那几枚标 char、段落那几枚标 para，且一枚键名不许同时是另一族的合法字段
//	（两族真有的同名字段会让'标错族'没有任何症状）；
//	两枚请求键名与 word_tools.go 里那两枚逐字一致（JS 抄第二处的那天就是分叉的那天）；
//	回显只读 defaults 那一格——它若读了某一节的页面读数，屏上显示的就是另一件事的数。
func TestStaticOfficeDesignPageWritesDocumentDefaults(t *testing.T) {
	const what = "15g-office-docx-design-review.js"
	sh := officeJs(t, officeShards[6])

	charWant := map[string]bool{}
	for _, k := range toolimpl.CharFieldKeys() {
		charWant[k] = true
	}
	paraWant := map[string]bool{}
	for _, k := range toolimpl.ParaFieldKeys() {
		paraWant[k] = true
	}
	chars := officeDefaultRows(t, sh, "var OFFICE_DEFAULT_CHARS = [", what)
	paras := officeDefaultRows(t, sh, "var OFFICE_DEFAULT_PARAS = [", what)
	if len(chars) < 2 || len(paras) < 2 || len(charWant) < 10 || len(paraWant) < 10 {
		t.Fatalf("正对照失败：设计页两张表 %d+%d 枚、后端两张表 %d+%d 枚——任何一头读空时下面四条循环都会假绿",
			len(chars), len(paras), len(charWant), len(paraWant))
	}

	check := func(rows map[string]string, fam, otherName, tableName string, other map[string]bool, want map[string]bool) {
		var bogus, misfam, shared []string
		for k, g := range rows {
			if g != fam {
				misfam = append(misfam, k+"(group="+g+")")
			}
			if !want[k] {
				bogus = append(bogus, k)
			}
			if other[k] {
				shared = append(shared, k)
			}
		}
		for _, list := range [][]string{misfam, bogus, shared} {
			sort.Strings(list)
		}
		if len(misfam) > 0 {
			t.Errorf("%s 那一族的表里这几枚没标成 group=%s：%v —— 这一页按 group 决定挂在哪个请求键下面，"+
				"标错族时后端只会回一句'没有这些字段'，用户看到的是点了没反应", fam, fam, misfam)
		}
		if len(bogus) > 0 {
			t.Errorf("设计页发的这几枚不在 %s 里：%v —— 后端整条顶回去（症状同样是'点了没反应'），"+
				"而这一页与工具那一路共用同一张表，补字段请改那张表", tableName, bogus)
		}
		if len(shared) > 0 {
			t.Errorf("这几枚在字符与段落两张后端表里都有名字：%v（另一族是 %s）—— 此时 group 标错不会有任何症状，"+
				"这一格的判据就空转了：请把设计页那几枚换成只属于一族的字段", shared, otherName)
		}
	}
	check(chars, "char", "para", "wordCharFields", paraWant, charWant)
	check(paras, "para", "char", "wordParaFields", charWant, paraWant)

	// 发法：两枚请求键名、不带 section（默认值是文档级的事，没有'改哪一节'这一问）、出口只有一个。
	send := jsFnBody(t, sh, "officeDefSend", what)
	if !strings.Contains(send, "default_char") || !strings.Contains(send, "default_para") {
		t.Errorf("officeDefSend 里读不到 default_char 或 default_para：%s —— 那两枚键名的唯一出处断了，"+
			"而抄第二处的人不会报错：请求照发，后端回一句'一个字段都没给'", strings.TrimSpace(send))
	}
	if strings.Contains(send, "section") {
		t.Error("officeDefSend 带了 section：文档默认值住在 w:docDefaults，与'哪一节'无关。"+
			"带上它等于同一份请求里两套口径并存，后端会顺手改掉那一节的页面设置")
	}
	if !strings.Contains(send, "fmFmtSend(") {
		t.Error("officeDefSend 没走 fmFmtSend：它自己拼 body 就是那条写侧的第二个出口")
	}

	// 与后端那两枚键名逐字对齐（读 Go 源码，不抄期望值）。
	wire := map[string]bool{}
	for _, m := range reOfficeWireDefaultKey.FindAllStringSubmatch(
		goStripLineComments(readGo(t, "../tool/impl/word_tools.go")), -1) {
		wire[m[1]] = true
	}
	if len(wire) < 2 {
		t.Fatalf("正对照失败：word_tools.go 里只读到 %d 枚 default_* 键名（后端改名？那这一格与 15g 要一起搬）", len(wire))
	}
	for _, k := range []string{"default_char", "default_para"} {
		if !wire[k] {
			t.Errorf("JS 发的 %s 在后端 word_tools.go 里已经读不到：这一页按下去必然被整条顶回去", k)
		}
	}

	// 回显只认 defaults：它若读页面读数（某一节的），显示的就是另一件事的数。
	if !strings.Contains(jsFnBody(t, sh, "officeDefEcho", what), "FmtState.defaults") {
		t.Error("officeDefEcho 不读 FmtState.defaults：这一页的回显就没有出处，只会一直显示成占位词")
	}
	// 那几枚输入框的门牌只由 officeDefField 一处写：e2e 与回填都按它定位，
	// 而 data-of-key（15e 那趟页面读数回填的标记）绝不能挂在这里——挂上就会被某一节的数盖掉。
	if !strings.Contains(jsFnBody(t, sh, "officeDefField", what), "setAttribute('data-of-def', o.key)") {
		t.Error("officeDefField 不再给输入框打 data-of-def 门牌：e2e 就定位不到那一枚框，"+
			"而'设计'那一页的落盘判据会退化成只看请求发没发")
	}
	// 那两枚下拉的门牌与 15e 同一式**两枚**：data-of-def 记字段名（定位与族别的凭据），
	// data-of-cls 记它自己的类名（fmFmtEchoSelect 按类找控件）。合成一枚的下场是静默的两种：
	// 只留类名 ⇒ e2e 与围栏按字段名找不到那一枚下拉；只留字段名 ⇒ 回填根本找不到控件，
	// 那一档永远显示占位词，而文件里其实写了数。
	enu := jsFnBody(t, sh, "officeDefEnum", what)
	for _, need := range []string{"setAttribute('data-of-def', o.key)", "setAttribute('data-of-cls', o.cls)"} {
		if !strings.Contains(enu, need) {
			t.Errorf("officeDefEnum 不再写 %s：那一枚下拉的门牌断了一枚（见上一条注释里的两种静默下场）", need)
		}
	}
	if !strings.Contains(jsFnBody(t, sh, "officeCtlEchoValuesExtra", what), "getAttribute('data-of-cls')") {
		t.Error("补回填那趟不再按 data-of-cls 找控件：要么是当前这枚下拉回填不上，"+
			"是就是有人把它改成了按字段名找——那种改法找不到节点，屏上永远显示占位词")
	}
	for _, bad := range []string{"FmtState.pages", "data-of-key"} {
		if strings.Contains(sh, bad) {
			t.Errorf("15g 里出现了 %s：那是 15e 管页面读数的标记与源，混进这一片就会让默认值下拉显示成一节的数"+
				"（而这一页的控件本来就没读那一节）", bad)
		}
	}

	// 行距那一枚必须一次给两枚字段（后端那句'line_rule 与 line_value 必须一起给'）。
	line := jsFnBody(t, sh, "officeDefLineSelect", what)
	for _, k := range []string{"line_rule:", "line_value:"} {
		if !strings.Contains(line, k) {
			t.Errorf("默认行距那一枚没发 %s：单独给任何一枚都不成立，后端会拒并说明理由", k)
		}
	}

	// 这一页挂在页面上：builder 表里有 'docx:设计'，且页签名单里真有那么一页。
	if got := officeCtlBuilderFns(t)["docx:设计"]; got != "officeCtlBuildDesign" {
		t.Errorf("OFFICE_TAB_CTL_BUILDERS 里 'docx:设计' 指向 %q 而不是 officeCtlBuildDesign："+
			"函数还在而分派没了，等于那一页是空的——只剩一句说明", got)
	}
	var hasDesign bool
	for _, n := range officeTabsPerKind(t)["docx"] {
		if n == "设计" {
			hasDesign = true
		}
	}
	if !hasDesign {
		t.Error("OFFICE_RIBBON_TABS 的 docx 名单里没有'设计'那一页：造出来的控件没有地方画")
	}
}

// TestStaticOfficeInsertSymbolAndReviewPageTellTheTruth 钉文件头那一条 ⑰。
//
// 15g 里另外两件事各自押在一句话上，两句话都可能被单独改坏：
//
//	'插入'那一页说'符号与日期落到光标那一段的末尾' ⇒ 它只能走 edit.texts 那一条整段重写，
//	  而且必须带着'那一段有图片或链接就不发'那道闸（重写会把段内各 run 并到第一枚上，图与链接就此擦掉）。
//	'审阅'那一页说'数的是纸面上画出来的那些段，口径与状态栏同一把尺' ⇒ 它一枚补丁都不发，
//	  且必须复用 08g 那三件（fmFindLines / fmNavCountIn / FM_CJK）。自己起第二把尺时，
//	  两个数迟早各说一个，而'字数'这件事没人会去核。
//
// 最后一条是这一格唯一的真牙齿：被复用的那三件此刻还在不在 app.js 里。
// 不在的话上面几条照样全绿，而页面上那一行是运行时 ReferenceError——一片读一片的判据看不见跨片改名。
func TestStaticOfficeInsertSymbolAndReviewPageTellTheTruth(t *testing.T) {
	const what = "15g-office-docx-design-review.js"
	sh := officeJs(t, officeShards[6])
	all := officeJsAll(t)

	// 一、追加那一路：只走 edit.texts，带上锚点闸与图文闸，不碰任何别的出口。
	app := jsFnBody(t, sh, "officeCtlAppendParaText", what)
	for _, need := range []string{"officeCtlEditSend", "texts:", "img, a", "FmtState.caret"} {
		if !strings.Contains(app, need) {
			t.Errorf("officeCtlAppendParaText 里没有 %s：符号与日期那一枚现在靠它决定改哪一段、走哪条通道，"+
				"少了任何一样就是页面上那句'追加到光标那一段的末尾'成了假话", need)
		}
	}
	for _, bad := range []string{"officePatchSend", "fmFmtSend(", "officeDefSend"} {
		if strings.Contains(app, bad) {
			t.Errorf("officeCtlAppendParaText 里出现了 %s：追加文字只能走 edit.texts 那一条（整段重写）。"+
				"从别的出口发就等于给同一件事起第二个出处", bad)
		}
	}
	// 那一组在'插入'那一页上按得到：由 15e 的 builder 调用（表里那一格只管整页，管不到组）。
	if !strings.Contains(jsFnBody(t, all, "officeCtlBuildInsert", "办公窗这一族"), "officeCtlInsertSymbolGroup(") {
		t.Error("15e 的 officeCtlBuildInsert 不再调用 officeCtlInsertSymbolGroup()：符号与日期那两枚画不出来，"+
			"而函数还在——这一格抓的就是'入口存在而页面上没有'")
	}

	// 二、派发名与类名的前缀（⑧ 在 15e 上钉过同一条；这一片是新长的，那条读不到它）。
	btns := reOfficeCtlButton.FindAllStringSubmatch(sh, -1)
	for _, m := range btns {
		if !strings.HasPrefix(m[1], "of-") {
			t.Errorf("钮的派发名 %q 不带 of- 前缀：它会与后端字段名同一个拼法，看不出'派发'与'字段'的区别", m[1])
		}
	}
	for _, m := range regexp.MustCompile(`cls: '([a-z0-9-]+)'`).FindAllStringSubmatch(sh, -1) {
		if !strings.HasPrefix(m[1], "of-") {
			t.Errorf("控件的类名 %q 不带 of- 前缀：同上，且它会与工具栏那一条工具的类名撞", m[1])
		}
	}
	if len(btns) < 1 {
		t.Fatalf("正对照失败：15g 里读不到任何 fmFmtButton（切法失效？那一枚钮换了写法？）")
	}

	// 三、审阅那一页：零补丁，只读纸面。
	rv := jsFnBody(t, sh, "officeCtlBuildReview", what) + "\n" + jsFnBody(t, sh, "officeReviewCounts", what)
	for _, bad := range []string{"fmFmtSend", "officeCtlEditSend", "officePatchSend", "officeDefSend", "fmFmtApply"} {
		if strings.Contains(rv, bad) {
			t.Errorf("'审阅'那一页里出现了 %s：那一页说'读的是纸面、一个字节都不改'，"+
				"发一次补丁就得先落一份撤销快照——那句话当场成假话", bad)
		}
	}

	// 四、尺子只有一把：三件复用点在，字表与状态栏那个写点不许抄。
	cnt := jsFnBody(t, sh, "officeReviewCounts", what)
	for _, need := range []string{"fmNavPaper", "fmFindLines", "fmNavCountIn", "FM_CJK"} {
		if !strings.Contains(cnt, need) {
			t.Errorf("officeReviewCounts 里没有 %s：那一件是状态栏那枚'共几字'的尺子，"+
				"少一样就是功能区与右下角各算一个数", need)
		}
	}
	for _, bad := range []string{`\u3400`, "function fmNavCount", "function fmFind", "dsEl('words')"} {
		if strings.Contains(sh, bad) {
			t.Errorf("15g 里出现了 %s：CJK 的字表、计数的函数与状态栏那个写点都只许住在 08g。"+
				"字表抄一份的话同一个字会既算字又算词（计数直接翻倍）", bad)
		}
	}

	// 五、被复用的那三件此刻还在（跨片改名会让这一片运行时炸，而上面几条照样绿）。
	appJS := jsCode(t, "app.js", readStatic(t, "app.js"))
	for _, name := range []string{"fmNavPaper", "fmFindLines", "fmNavCountIn", "officeCtlEditSend", "officeStartParaEl"} {
		if !strings.Contains(appJS, "function "+name+"(") {
			t.Errorf("app.js 里已经读不到 function %s()：15g 还在调它，那一页一按就是 ReferenceError", name)
		}
	}
	if !strings.Contains(appJS, "var FM_CJK") {
		t.Error("app.js 里已经读不到 var FM_CJK：15g 的字数与状态栏就此各读各的字表")
	}
	// 正对照：这一片真发了补丁（不然上面'零补丁'那几条在空函数上恒绿）。
	if strings.Count(all, "officeCtlEditSend(") < 2 {
		t.Fatalf("正对照失败：整族里只有 %d 处 officeCtlEditSend( 调用——读法失效了，那一页的'零补丁'判据就在空集上", strings.Count(all, "officeCtlEditSend("))
	}
}
