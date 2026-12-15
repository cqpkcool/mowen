package web

// 三形首页标签式预览「菜单命令总线」的静态围栏（2026-11-06）。
//
// 为什么需要：三套「开始」页共约 120 枚 data-*-a、七枚非开始页签约 160 枚示意钮，
// 以前只有十来枚 TOGGLES 亮一下，其余点了什么也不发生。用户裁定「不许画假旋钮」，
// 于是它们统一走 16r 的 ovExec → OV_SPECS / OV_TAB_MAP → 16o~16t 的执行器。
// 「每一枚都接上了」没有编译期信号：加一枚按钮忘了在表里登记，或表里留了一枚
// 没有按钮的死命令，都只会在用户点下去那一刻静默地坏。
//
// 四组双向核对（外壳 act / 示意 label / 执行族 / 委托接线）+ 一组死样式核对
// + 一组录入光标链路核对 + 一组「插入族必须是真执行器」核对 + 正对照数量级：
//   · 双向是刻意的：漏接（表少一条）比幻觉（多一条）更危险，清理时会被当成死码；
//   · 正对照防「标题改名 → 切出空集 → 两边都空 → 假绿」，与 function_map_fence 同一口径；
//   · 只静态核对「接线完整」。点下去是否真有可见效果由 e2e/run_view_actions.sh 逐枚量。
//   · ⑦ 是 2026-11-06 用户点名「插入分页符没有真正的分页，插入菜单下所有功能都不正常，
//     只有标识符号」之后加的：那一族以前统一走 ovInsert 画一枚［XX占位］芯片，
//     接线完整、回执也报，屏上却什么都没有。所以这一族既要对上真执行器，
//     又要把「占位」这条退路本身钉死——芯片的类名和函数名谁回来谁红。
//   · ⑧ 是 2026-11-07 复验「插入菜单整族不生效」之后加的：那五处坏法全在接线之后
//     （执行器被调用、回执照报、屏上没东西或改错对象），①~⑦ 一条都判不到，
//     所以这里逐条钉修复本身——每一条都有对应变异格。

import (
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

const (
	ovSpecsShard    = "static/split/app.js/16q-view-specs.js"
	ovDispatchShard = "static/split/app.js/16r-view-dispatch.js"
	ovDataShard     = "static/split/app.js/16s-view-data.js"
	ovSlideShard    = "static/split/app.js/16t-view-slides.js"
	ovInsertShard   = "static/split/app.js/16u-view-insert.js"
	ovDeckShard     = "static/split/app.js/16v-view-deck-data.js"
	ovFindShard     = "static/split/app.js/16p-view-find.js"
	ovCoreShard     = "static/split/app.js/16o-view-core.js"
	ovCSSShard      = "static/split/style.css/33-view-actions.css"
	// 三套非「开始」页功能区示意表的所在分片：一枚 label 要能被点到，前提是功能区真画了它。
	ovRibbonDvShard = "static/split/app.js/16l-docx-view.js"
	ovRibbonPvShard = "static/split/app.js/16m-pptx-view.js"
	ovRibbonXvShard = "static/split/app.js/16n-xlsx-view.js"
)

var (
	// 外壳「开始」页的按钮：data-dv-a="paste" / data-xv-a="sum" / data-pv-a="hide"。
	reOvShellAct = regexp.MustCompile(`data-(?:dv|xv|pv)-a="([^"]+)"`)
	// 命令表的 key：无引号的 paste: 与带引号的 'align-left': 都要吃。不能钉 ^：
	// 一行里常写两枚（'style-up': [...], 'style-down': [...]），只认行首会漏掉后半行。
	reOvSpecKey = regexp.MustCompile(`'?([\w-]+)'?\s*:\s*\[`)
	// 命令表里每一项的第一个元素＝执行族。
	reOvFamily = regexp.MustCompile(`:\s*\[\s*'([a-z]+)'`)
	// 示意钮的 label：DV_OTHER_TABS 里 items 的第二个元素 ['▤', '封面页']。
	reOvTabLabel = regexp.MustCompile(`\['[^']*', '([^']+)'\]`)
	// 示意钮映射表的 key 全是中文，带引号；同样不能钉 ^（一行多键）。
	reOvTabKey = regexp.MustCompile(`'([^']+)'\s*:\s*\[`)
	// ovExec 的 switch 分支。
	reOvCase = regexp.MustCompile(`case '([a-z]+)':`)
	// CSS 里定义的 class（本片只关心 ov- 前缀那族）。
	reOvCSSClass = regexp.MustCompile(`\.(ov-[A-Za-z0-9_-]+)`)
	// 「纸面录入那一枚」的聚焦规则：整条（选择器 + 声明块），用来逐条核对声明里只许 outline:none。
	reOvEditFocus = regexp.MustCompile(`([^\n]*\.ov-edit-active:focus[^\n]*)\{([^}]*)\}`)
	// 版式名字表里的类名：十条清单只从这张表现取，落点核对也按它走。
	reOvThemeClass = regexp.MustCompile(`'(ov-theme-[a-z-]+)'`)
	// 视图族三式在 OV_VIEW_NAMES 里的键（⑫ 的落点核对从这张表现取清单，不手抄）。
	reOvViewClass = regexp.MustCompile(`'(ov-view-[a-z-]+)'`)
)

// ovBetween 切 [start, end) 之间的正文；end 找不到时 Fatal 而不是返回空串，避免假绿。
func ovBetween(t *testing.T, src, start, end string) string {
	t.Helper()
	i := strings.Index(src, start)
	if i < 0 {
		t.Fatalf("找不到锚点 %q（改了命令表形状？围栏要跟着改，但别把它删掉）", start)
	}
	j := strings.Index(src[i+len(start):], end)
	if j < 0 {
		t.Fatalf("%q 之后找不到结束锚点 %q", start, end)
	}
	return src[i+len(start) : i+len(start)+j]
}

func ovSorted(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func ovSet(re *regexp.Regexp, src string, group int) map[string]bool {
	out := map[string]bool{}
	for _, m := range re.FindAllStringSubmatch(src, -1) {
		if m[group] != "" {
			out[m[group]] = true
		}
	}
	return out
}

// ovStripCommentLines 按行丢掉「整行都是注释」的那些行（// 、// 、* 、*/ 起头）。
// 只给「这段文案不许出现在代码里」这类判据用：它让注释能继续讲清来由，又不至于把
// 注释里的历史名词当成违规。行尾跟着代码的注释不在处理范围——那种位置本来就不写整句中文。
func ovStripCommentLines(src string) string {
	keep := make([]string, 0, strings.Count(src, "\n"))
	for _, line := range strings.Split(src, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "//") || strings.HasPrefix(t, "*") || strings.HasPrefix(t, "/*") {
			continue
		}
		keep = append(keep, line)
	}
	return strings.Join(keep, "\n")
}

// TestViewActionsShellButtonsMatchSpecs ① 三份外壳的「开始」页 act ⇔ OV_SPECS key，双向。
func TestViewActionsShellButtonsMatchSpecs(t *testing.T) {
	shell := ""
	for _, f := range []string{
		"static/split/index.html/01f-docx-view-shell",
		"static/split/index.html/01g-pptx-view-shell",
		"static/split/index.html/01h-xlsx-view-shell",
	} {
		shell += readRepoFile(t, f) + "\n"
	}
	acts := ovSet(reOvShellAct, shell, 1)
	// 三形共用同一批 act（paste/bold/find…），集合去重后就是命令表的规模。
	if len(acts) < 60 {
		t.Fatalf("正对照失败：三份外壳去重后只认出 %d 枚 data-*-a 按钮 —— 正则或模板形状变了", len(acts))
	}
	specs := ovSet(reOvSpecKey, ovBetween(t, readRepoFile(t, ovSpecsShard),
		"var OV_SPECS = {", "\n  };"), 1)
	if len(specs) < 60 {
		t.Fatalf("正对照失败：OV_SPECS 只认出 %d 条命令", len(specs))
	}
	for _, k := range ovSorted(acts) {
		if strings.HasPrefix(k, "tab:") {
			t.Errorf("外壳里出现 tab: 前缀的 %q：示意钮应由 16l/16m/16n 动态生成", k)
			continue
		}
		if !specs[k] {
			t.Errorf("外壳有按钮 %q，OV_SPECS 里没有 —— 点下去会落 default 只读回执，等同假旋钮", k)
		}
	}
	for _, k := range ovSorted(specs) {
		if !acts[k] {
			t.Errorf("OV_SPECS 有命令 %q，三份外壳一次都没写 —— 没有入口的死命令", k)
		}
	}
}

// TestViewActionsOtherTabsAreMapped ② 三套 *_OTHER_TABS 的每一枚示意 label 都在 OV_TAB_MAP 里。
func TestViewActionsOtherTabsAreMapped(t *testing.T) {
	labels := map[string]bool{}
	for _, f := range []string{
		"static/split/app.js/16l-docx-view.js",
		"static/split/app.js/16m-pptx-view.js",
		"static/split/app.js/16n-xlsx-view.js",
	} {
		src := readRepoFile(t, f)
		m := regexp.MustCompile(`var (?:DV|XV|PV)_OTHER_TABS = \{[\s\S]*?\n  \};`).FindString(src)
		if m == "" {
			t.Fatalf("%s 里认不出 *_OTHER_TABS 表：示意钮集合切不出来", f)
		}
		for k := range ovSet(reOvTabLabel, m, 1) {
			labels[k] = true
		}
	}
	if len(labels) < 100 {
		t.Fatalf("正对照失败：三套示意表只认出 %d 个 label", len(labels))
	}
	dispatch := readRepoFile(t, ovDispatchShard)
	keys := ovSet(reOvTabKey, ovBetween(t, dispatch, "var OV_TAB_MAP = {", "\n  };"), 1)
	if len(keys) < 100 {
		t.Fatalf("正对照失败：OV_TAB_MAP 只认出 %d 条映射", len(keys))
	}
	for _, k := range ovSorted(labels) {
		if !keys[k] {
			t.Errorf("示意钮「%s」在 OV_TAB_MAP 里没有对应动作 —— 会落到通用只读回执", k)
		}
	}
	// 反向不放宽到「键集合恰等于 label 集合」：几个键由「开始」页与表签栏共用
	// （新建工作表 / 隐藏幻灯片 / 查找 / 替换 …）。但至少要有一条下限，防止整表被删空。
	if len(keys) < len(labels) {
		t.Errorf("OV_TAB_MAP 只有 %d 条，示意 label 有 %d 个：必有漏登记", len(keys), len(labels))
	}
}

// TestViewActionsEveryFamilyHasAnExecutor ③ 两张表里出现的每个执行族都在 ovExec 的 switch 里。
func TestViewActionsEveryFamilyHasAnExecutor(t *testing.T) {
	specs := ovBetween(t, readRepoFile(t, ovSpecsShard), "var OV_SPECS = {", "\n  };")
	dispatch := readRepoFile(t, ovDispatchShard)
	tabs := ovBetween(t, dispatch, "var OV_TAB_MAP = {", "\n  };")
	families := ovSet(reOvFamily, specs+"\n"+tabs, 1)
	if len(families) < 12 {
		t.Fatalf("正对照失败：只认出 %d 个执行族", len(families))
	}
	body := ovBetween(t, dispatch, "function ovExec(kind, st, act, btn)", "\n  }\n")
	cases := ovSet(reOvCase, body, 1)
	for _, g := range ovSorted(families) {
		if !cases[g] {
			t.Errorf("执行族 %q 在命令表里被引用，ovExec 的 switch 里没有 case —— 点下去走 default", g)
		}
	}
	for _, g := range ovSorted(cases) {
		if !families[g] {
			t.Errorf("ovExec 有 case %q，两张命令表里一次都没用到（死实现）", g)
		}
	}
}

// TestViewActionsBindsDispatchToExec ④ 三形 bind 都把 data-*-a 委托给 ovExec，dispose 都清命令态。
func TestViewActionsBindsDispatchToExec(t *testing.T) {
	for _, f := range []string{
		"static/split/app.js/16l-docx-view.js",
		"static/split/app.js/16m-pptx-view.js",
		"static/split/app.js/16n-xlsx-view.js",
	} {
		src := readRepoFile(t, f)
		if !strings.Contains(src, "ovRememberFocus(panel, st.key, e)") {
			t.Errorf("%s 的 bind 没有记录选区主语：格式命令找不到作用对象", f)
		}
		if !strings.Contains(src, "ovExec(") {
			t.Errorf("%s 没把按钮委托给 ovExec —— 又回到「点一下亮一下」", f)
		}
		if !strings.Contains(src, "ovForget(key)") {
			t.Errorf("%s 的 dispose 没清命令态：关掉标签后 ovStates 留幽灵", f)
		}
		if !strings.Contains(src, "'tab:' + tab + ':'") {
			t.Errorf("%s 的示意钮没带 tab: 前缀的 data-*-a：点了不会进命令总线", f)
		}
	}
}

// TestViewActionsCSSClassesAreAllWritten ⑤ 本片 CSS 里每个 ov- class 都在 JS 里出现过（防死样式）。
// 反向（JS 写出的 class 必须有 CSS 规则）交给全局 TestNoUnstyledClassTokens——它按 class
// 位置精确取 token，比「凡字符串里出现 ov- 就算写出」准得多：后者会把 data-ov-last 这类
// 属性名、class:ov-list-bullet 这类指令值一起算成类名，既假红又与全局判据分叉。
func TestViewActionsCSSClassesAreAllWritten(t *testing.T) {
	css := readRepoFile(t, ovCSSShard)
	defined := ovSet(reOvCSSClass, css, 1)
	if len(defined) < 60 {
		t.Fatalf("正对照失败：33 片只认出 %d 个 ov- class（插入族那一大块没了？）", len(defined))
	}
	js := ""
	for _, f := range []string{ovCoreShard, ovFindShard, ovSpecsShard, ovDispatchShard, ovDataShard, ovSlideShard, ovInsertShard, ovDeckShard} {
		js += readRepoFile(t, f) + "\n"
	}
	for _, c := range ovSorted(defined) {
		if !strings.Contains(js, c) {
			t.Errorf("33 片定义了 .%s，但八个命令分片里一次都没出现（死样式）", c)
		}
	}
}

// TestViewActionsCaretEntryIsMeasured ⑥ 录入光标：CSS 的可见 caret、JS 的激活链、e2e 的量尺三处都在。
// 根层 user-select:none 会传导，缺任一段的症状都是「点进去了但光标看不见」。
func TestViewActionsCaretEntryIsMeasured(t *testing.T) {
	check := func(label, src string, needles ...string) {
		t.Helper()
		if len(strings.TrimSpace(src)) < 100 {
			t.Fatalf("%s 是空的：判据会退化成空集假绿", label)
		}
		for _, s := range needles {
			if !strings.Contains(src, s) {
				t.Errorf("%s 缺少 %q", label, s)
			}
		}
	}
	css := readRepoFile(t, ovCSSShard)
	check("33 片录入样式", css,
		"caret-color: #111", "user-select: text", "-webkit-user-select: text",
		"cursor: text", "outline: 2px solid", "animation: ov-caret-blink",
		"@keyframes ov-caret-blink", ".ov-edit-active",
		// 2026-11-06 用户裁定「录入不应该有这种外边框」，Word 先点名、随后整类跟上：
		// 三形纸面录入各钉一行 outline:none，可见性只由下面那条闪烁伪光标承担。
		".dv-root .ov-edit-active:focus { outline: none; }",
		".xv-root .ov-edit-active:focus { outline: none; }",
		".pv-root .ov-edit-active:focus { outline: none; }")
	// 反向钉子：外框不许以任何形式回到任何一形的纸面（把上面三行改回 2px solid 就红）。
	if strings.Contains(css, ".ov-edit-active:focus { outline: 2px") {
		t.Error("33 片又给纸面录入画回外框了（用户 2026-11-06 裁定：三形都不该有）")
	}
	// 逐条核对（比数次数狠）：凡是纸面录入那一枚的 :focus 规则，::after 那枚伪元素除外，
	// 声明块里只许 outline:none——新增第四形、或把其中一行改回 2px solid，都在这条上红。
	for _, m := range reOvEditFocus.FindAllStringSubmatch(css, -1) {
		if strings.Contains(m[1], "::after") {
			continue
		}
		if !strings.Contains(m[2], "outline: none") {
			t.Errorf("这条纸面录入聚焦规则画了外框：%s { %s }", strings.TrimSpace(m[1]), strings.TrimSpace(m[2]))
		}
	}
	if n := len(reOvEditFocus.FindAllString(css, -1)); n < 4 {
		t.Errorf("33 片里带 .ov-edit-active:focus 的规则只有 %d 条，期望 ≥4（三形各一条 none + 那条 ::after 伪光标）——判据会退化成空集假绿", n)
	}
	check("16o 录入焦点", readRepoFile(t, ovCoreShard),
		"var OV_EDIT_SEL", "function ovActivateEditable", "function ovPlaceCaret",
		"ovActivateEditable(panel, key, t)", "ov-edit-active", "plaintext-only")
	check("16p 查找条聚焦", readRepoFile(t, ovFindShard),
		"mode === 'replace' ? '.ov-bar-replace' : '.ov-bar-input'", "f.focus()")
	check("16n 编辑栏可录入", readRepoFile(t, "static/split/app.js/16n-xlsx-view.js"),
		"fx.removeAttribute('readonly')", "fx.readOnly = false")
	// e2e 那把尺子：纸面必须量到 outlineStyle==='none'，三形同一条判据。
	check("view_actions e2e", readRepoFile(t, filepath.Join(repoRootOf(t), "e2e/verify_view_actions.js")),
		"inputCaretVisible(docInput)", "c.outlineStyle === 'none'",
		"caretVisible(docEdit)", "caretVisible(xEdit)", "caretVisible(pEdit)", "ov-caret-blink")
}

// reOvTabPair 一次吃下 label 和它的执行族，所以「这枚钮接到哪一族」能逐条核对，
// 不必先把键集合与族集合各自切出来再靠顺序猜配对（一行两枚时顺序会错位）。
var reOvTabPair = regexp.MustCompile(`'([^']+)'\s*:\s*\[\s*'([a-z]+)'`)

// ovRealExecutors 登记「插入 / 引用 / 审阅 / 动画 / 切换」这一族每一枚命令的执行器：
// 族名 → (函数名, 该函数必须声明在哪一分片)。这一族是唯一容易被改回「只画个标记」的族，
// 所以既要求 case 行真的调用它，也要求函数体真的在盘上——两头缺一条都红。
var ovRealExecutors = []struct {
	family string
	fn     string
	shard  string
}{
	{"itbl", "ovInsTable", ovInsertShard},
	{"iimg", "ovInsImage", ovInsertShard},
	{"ishape", "ovInsShape", ovInsertShard},
	{"ishape", "ovShapeBar", ovDeckShard},
	{"itbox", "ovInsTextBox", ovInsertShard},
	{"page", "ovPage", ovInsertShard},
	{"hf", "ovHf", ovInsertShard},
	{"hf", "ovSheetHf", ovDeckShard},
	{"toc", "ovToc", ovInsertShard},
	{"refnote", "ovRefNote", ovInsertShard},
	{"chart", "ovChart", ovInsertShard},
	{"link", "ovInsLink", ovInsertShard},
	{"bkmk", "ovInsBookmark", ovInsertShard},
	{"xref", "ovCrossRef", ovInsertShard},
	{"diagram", "ovDiagram", ovInsertShard},
	{"wordart", "ovWordArt", ovInsertShard},
	{"capture", "ovCapture", ovInsertShard},
	{"arrange", "ovArrange", ovInsertShard},
	{"pivot", "ovPivot", ovDeckShard},
	{"anim", "ovAnim", ovDeckShard},
	{"trans", "ovTrans", ovDeckShard},
	{"cmt", "ovCommentBar", ovInsertShard},
	{"cmt", "ovCmtDel", ovDeckShard},
}

// ovRealTabLabels 是用户能点到的这一族示意钮名：每一枚都必须接到 ovRealExecutors 里的族，
// 接到 note（只读回执）就是「只有标识符号」那一版的复发。
var ovRealTabLabels = []string{
	"表格", "图片", "形状", "文本框", "分页", "空白页", "封面页", "图表",
	"页眉", "页脚", "页码", "页眉和页脚", "链接", "书签", "目录",
	"插入脚注", "插入尾注", "插入题注", "交叉引用", "新建批注", "添加文字", "删除",
	"艺术字", "SmartArt", "屏幕截图", "相册",
	"数据透视表", "柱形图", "折线图", "饼图",
	"效果选项", "动画样式", "动画窗格", "动画刷", "计时", "声音", "持续时间", "预览",
	"全部应用", "无", "淡出", "擦除",
	"位置", "文字环绕", "组合", "置于顶层",
}

// TestViewActionsInsertFamilyIsReal ⑦ 插入族每一枚都落到真执行器，且「占位芯片」这条退路整族封死。
func TestViewActionsInsertFamilyIsReal(t *testing.T) {
	dispatch := readRepoFile(t, ovDispatchShard)
	tabs := ovBetween(t, dispatch, "var OV_TAB_MAP = {", "\n  };")
	pairs := map[string]string{}
	for _, m := range reOvTabPair.FindAllStringSubmatch(tabs, -1) {
		if m[2] != "" {
			pairs[m[1]] = m[2]
		}
	}
	if len(pairs) < 100 {
		t.Fatalf("正对照失败：OV_TAB_MAP 只配出 %d 条 label→族，判据会退化成空集假绿", len(pairs))
	}
	real := map[string]bool{}
	for _, e := range ovRealExecutors {
		real[e.family] = true
	}
	if len(real) < 20 {
		t.Fatalf("正对照失败：登记表只圈出 %d 个真执行族，插入族大概被整体删掉了", len(real))
	}

	// ① 每一枚点得到的钮都接到真族，不许退回只读回执。
	for _, label := range ovRealTabLabels {
		g, ok := pairs[label]
		if !ok {
			t.Errorf("示意钮「%s」在 OV_TAB_MAP 里没有条目", label)
			continue
		}
		if !real[g] {
			t.Errorf("示意钮「%s」接到族 %q：这一族是只读回执，点下去屏上什么都不变（用户 2026-11-06 点名的就是它）", label, g)
		}
	}

	// ② 每一族的 case 行真的调用登记的那枚执行器，且该执行器在指定分片里声明。
	body := ovBetween(t, dispatch, "function ovExec(kind, st, act, btn)", "\n  }\n")
	for _, e := range ovRealExecutors {
		line := regexp.MustCompile(`case '` + e.family + `': [^\n]*`).FindString(body)
		if line == "" {
			t.Errorf("ovExec 的 switch 里没有 case '%s' —— 这一族会走 default 只报一句未识别", e.family)
			continue
		}
		if !strings.Contains(line, e.fn+"(") {
			t.Errorf("case '%s' 没调用 %s()：%s", e.family, e.fn, strings.TrimSpace(line))
		}
		src := readRepoFile(t, e.shard)
		if !strings.Contains(src, "function "+e.fn+"(") {
			t.Errorf("%s 说 %s() 住在这里，但函数声明不在了", e.shard, e.fn)
		}
	}

	// ③ 占位芯片整族封死：类名、函数名、以及「占位」二字在命令总线四片的正文里一次都不许出现。
	// 「正文」＝去掉整行注释之后那一份。这一族的注释里留着好几处「以前只画［XX占位］芯片」的
	// 来由说明，它们该留着；只有代码里真的又去画芯片才算坏，所以判据只看非注释行。
	for _, f := range []string{ovSpecsShard, ovDispatchShard, ovInsertShard, ovDeckShard} {
		src := ovStripCommentLines(readRepoFile(t, f))
		for _, banned := range []string{"ov-insert-box", "function ovInsert(", "占位"} {
			if strings.Contains(src, banned) {
				t.Errorf("%s 的正文里出现了 %q：插入族只画标记不改屏面，正是被裁定过的那个形状", f, banned)
			}
		}
	}
	if strings.Contains(readRepoFile(t, ovCSSShard), ".ov-insert-box") {
		t.Error("33 片还留着 .ov-insert-box 的皮：芯片没了，皮也该跟着走")
	}

	// ④ 这一族的「真生效」由 e2e 那本逐枚量：静态接线齐了不等于屏上有东西，
	//    所以插入族的判据本身也得被钉住——被人悄悄删回只读回执，这条先红。
	e2e := readRepoFile(t, filepath.Join(repoRootOf(t), "e2e/verify_view_actions.js"))
	for _, need := range []string{
		"function insertJudge", "async function runInsertTable",
		`'dv', [`, `'xv', [`, `'pv', [`,
		"分页符真把插入点之后的内容翻到下一页", "每张真纸一条",
		"熬过重排", ".ov-ins-tbl", ".ov-xv-table", ".ov-slide-hf",
	} {
		if !strings.Contains(e2e, need) {
			t.Errorf("view_actions e2e 缺 %q：插入族那一族没有逐枚量 DOM 增量的判据了", need)
		}
	}

	// ⑤ 每一枚 label 真的被功能区画了出来：OV_TAB_MAP 里有条目、执行器也在，但功能区
	//    没画那一枚，用户就还是点不到它（2026-11-07 补「文本框」「排列」那两组时的形状）。
	//    正对照：46 枚里至少要找到 40 枚，掉下来说明示意表的写法漂了、切出的是空集。
	ribbon := ""
	for _, f := range []string{ovRibbonDvShard, ovRibbonPvShard, ovRibbonXvShard} {
		ribbon += readRepoFile(t, f) + "\n"
	}
	ribbonHits := map[string]int{}
	for _, label := range ovRealTabLabels {
		ribbonHits[label] = strings.Count(ribbon, "'"+label+"'") + strings.Count(ribbon, `"`+label+`"`)
	}
	hits := 0
	for _, n := range ribbonHits {
		if n > 0 {
			hits++
		}
	}
	if hits < 40 {
		t.Fatalf("正对照失败：功能区三张示意表里只认出 %d/%d 枚 label——示意表的写法变了，这条会退化成空集假绿",
			hits, len(ovRealTabLabels))
	}
	for _, label := range ovRealTabLabels {
		if ribbonHits[label] == 0 {
			t.Errorf("示意钮「%s」在 16l/16m/16n 的功能区里根本没画出来：映射表和真执行器都配好了，用户却点不到它", label)
		}
	}
}

// TestViewActionsVisibleEffectChainIsPinned ⑧ 2026-11-07 那一轮修的五条「接线齐了但屏上没东西」的
// 链路，逐条钉住修复本身。
//
// 为什么还要这一组：①~⑦ 判的是「命令总线接没接上」，而这一轮的五处坏法全在接线之后——
// 执行器被调用、回执也报，屏上却什么都没变（或变错对象）。这五处各自只有一行承重，
// 被人当成冗余优化删掉，围栏前七组一条都不会红，用户看到的仍旧是 2026-11-06 那句话。
// 每条都配了「删掉它就红」的变异格，台账见 scratch/insertmut。
func TestViewActionsVisibleEffectChainIsPinned(t *testing.T) {
	ins := readRepoFile(t, ovInsertShard)
	deck := readRepoFile(t, ovDeckShard)

	// (1) Word 的块级插入物要爬到「直接挂在正文格下的那一枚块」再落。
	//     不爬的话，插入点在表格格子/文本框内那段文字里时分页符会被塞进那块肚子里，
	//     dvReflow 只搬正文格的直接子节点 ⇒ 那一枚按下去屏上什么都不变。
	//     切片只取 ovPlace 那一段：`if (kind === 'dv') {` 在 16u 里还有两处同形（别的分派），
	//     整片扫会让「把爬块那道闸改名」的变异体躲过去（台账 J4 第一轮就这么活下来的）。
	place := ovBetween(t, ins, "function ovPlace(panel, kind, key, node, inline)", "\n  }\n")
	for _, need := range []string{
		"if (kind === 'dv') {",
		"guard++ < 32 && anchor.parentNode",
		"anchor.parentNode.classList.contains('dv-doc')",
		"par.insertBefore(node, anchor.nextSibling)",
		"if (inline) { f.appendChild(node); return host; }",
	} {
		if !strings.Contains(place, need) {
			t.Errorf("16u 的 ovPlace 缺 %q：块级插入物会落回焦点块肚子里，分页符又不翻页了", need)
		}
	}

	// (2) 插入完必须走 ovDone 里的那一次重排：回执只是这句话，翻页/页码全在 dvReflow 里。
	done := ovBetween(t, ins, "function ovDone(panel, kind, key, msg, tone)", "\n  }\n")
	for _, need := range []string{"dvReflow(st);", "dvSetZoom(st, st.zoom);"} {
		if !strings.Contains(done, need) {
			t.Errorf("ovDone 缺 %q：插完不重排，新块不进纸面，页码也停在旧数", need)
		}
	}

	// (3) 批注的气泡由 dvAnnotate 在重排末尾画，所以回执要落在 ovDone（它会重排），
	//     落在 ovNote 上就是「锚点有了、气泡要等下一次别的人才显形」。
	if !strings.Contains(ins, "ovDone(panel, kind, key, '预览内已加一条批注") {
		t.Error("16u 的新建批注只报回执不收尾：气泡不会当场画出来")
	}

	// (4) 屏幕截图要即时给一句「正在请求授权」：navigator.mediaDevices 那条 promise
	//     在被拒绝/被取消之前屏上是空的，用户会当成「这枚钮没反应」。
	if !strings.Contains(ins, "ovNote(panel, kind, '正在请求屏幕授权") {
		t.Error("16u 的 ovCapture 少了授权前的即时回执：等浏览器弹选屏条那段时间屏上无声")
	}

	// (5) PPT 的动画读写主语必须是舞台上的当前那张，不是表纸栏里的 cloneNode 影子。
	//     不钉这一条，「效果选项/动画刷」改的是缩略图影子：屏上那张不动，读数还照旧报成功。
	if !strings.Contains(deck, "var PV_CUR = '.pv-stage .pv-slide.pv-current'") {
		t.Error("16v 少了 PV_CUR 这条主语选择器：动画那几枚会挑中表纸栏的影子纸")
	}
	for _, need := range []string{"PV_CUR + ' [data-ov-anim]'"} {
		if n := strings.Count(deck, need); n < 2 {
			t.Errorf("16v 里 %q 只出现 %d 次，期望至少 2 次（动画刷 + 效果选项各一枚）：漏一枚就改到影子纸", need, n)
		}
	}

	// (6) PPT 的「页眉和页脚」是整叠开关：状态存 st.slideHfOn，带子逐张铺，张号用真序号，
	//     并且铺完要重抄表纸栏的影子（影子是 cloneNode，不重抄就停在旧形状）。
	//     判「当前这张有没有带子」的话，翻过一张再点就成了「又加一条」——2026-11-07 e2e 抓到过。
	hf := ovBetween(t, deck, "function ovSheetHf(panel, kind, key, what)", "\n  }\n")
	for _, need := range []string{
		"var on = !os.slideHfOn;", "os.slideHfOn = on;",
		"String(slides.indexOf(s) + 1)", "pvSyncAllThumbs(panel);",
	} {
		if !strings.Contains(hf, need) {
			t.Errorf("16v 的 ovSheetHf（pv 分支）缺 %q：整叠页脚开关又回到逐张判存在，第二次点不是收回而是加长", need)
		}
	}
	if !strings.Contains(deck, "function pvSyncAllThumbs(panel)") {
		t.Error("16v 缺 pvSyncAllThumbs 的声明：整叠页脚铺完，表纸栏影子还是旧的")
	}
}

// ⑨ xlsx「公式」页那一族。全量差分扫描（2026-11-07，scratch/insertmut/sweep.js）实测：
// 插入函数／最近使用的函数／自动求和／立即计算 四枚钮屏上回执逐字相同
// （都念「自动求和：1 个数值合计 1234」），因为旧 ovSum 完全忽略 arg；其中「立即计算」
// 点下去连屏上都不改。这就是用户说的「只有标识符号」在 xlsx 侧的形状。
// 这一条钉修复本身的接线：四枚各有 arg、分派把 arg 传下去、执行器按 arg 分路、
// 结果格留下可重算的依据、内联栏能画下拉并在点开那一刻落一句属于自己的回执。
func TestViewActionsSumFamilyIsFourDistinctCommands(t *testing.T) {
	disp := readRepoFile(t, ovDispatchShard)
	data := readRepoFile(t, ovDataShard)
	ins := readRepoFile(t, ovInsertShard)

	// (1) 命令表里四枚各带一枚互不相同的 arg：两枚共用 arg 就等于共用一条回执。
	tabMap := ovBetween(t, disp, "var OV_TAB_MAP = {", "\n  };")
	seen := map[string]string{}
	for _, want := range []struct{ label, arg string }{
		{"自动求和", "sum"}, {"插入函数", "fn"},
		{"最近使用的函数", "recent"}, {"立即计算", "recalc"},
	} {
		re := regexp.MustCompile(`'` + want.label + `'\s*:\s*\[\s*'sum'\s*,\s*'([a-z]+)'`)
		m := re.FindStringSubmatch(tabMap)
		if m == nil {
			t.Fatalf("命令表里『%s』不再接 sum 族带 arg 的形状：一枚钮一条语义这条口径就断了", want.label)
		}
		if m[1] != want.arg {
			t.Errorf("『%s』的 arg 是 %q，期望 %q：四枚钮会念出别人的话", want.label, m[1], want.arg)
		}
		if prev, ok := seen[m[1]]; ok {
			t.Errorf("『%s』与『%s』共用 arg %q：共用 arg＝共用一条回执，标识与功能又脱钩", want.label, prev, m[1])
		}
		seen[m[1]] = want.label
	}

	// (2) 分派必须把 arg 递下去：漏掉 arg 的话四枚又回到同一条老路（老形状是 ovSum(panel, kind, key)）。
	if !strings.Contains(disp, "case 'sum': done = ovSum(panel, kind, key, arg); break;") {
		t.Error(`16r 的 case 'sum' 没把 arg 递给 ovSum：四枚钮会念同一句话`)
	}

	// (3) 执行器按 arg 分路，且不再拿「整表数值合计」当四枚共同的读数。
	sum := ovBetween(t, data, "function ovSum(panel, kind, key, arg)", "\n  }\n")
	for _, need := range []string{
		"OV_SUM_LABEL[arg]", "arg === 'recalc'", "ovRecalc(panel, kind, name)",
		"ovFnRun(map, ref, 0, -1)", "ovFnRun(map, ref, -1, 0)",
		"ovBar(panel, kind, name,", "os.fnRecent",
		"ovApplyFn(panel, kind, key, map, c, ref, 'SUM', name, run.range)",
	} {
		if !strings.Contains(sum, need) {
			t.Errorf("16s 的 ovSum 缺 %q：这一枚钮又回到没有自己语义的那条路", need)
		}
	}
	if strings.Contains(sum, "'.xv-cell, .ws-cell'") {
		t.Error("16s 的 ovSum 又在扫整张表的格子：那是四枚钮共用一条「合计」读数的老口径")
	}

	// (4) 结果格要留下重算的依据（函数名 + 吃的那段范围），否则「立即计算」无账可查。
	put := ovBetween(t, data, "function ovFnPut(map, cell, fn, range)", "\n  }\n")
	for _, need := range []string{"setAttribute('data-ov-fn', fn)", `setAttribute('data-ov-sum', fn + '(' + range + ')')`} {
		if !strings.Contains(put, need) {
			t.Errorf("16s 的 ovFnPut 缺 %q：写进本格的结果没有依赖记录，重算不了", need)
		}
	}

	// (5) 立即计算读的是记录下来的那段，绝不重新现取连续段：
	//     写进去的结果格自己也是数值，重取会把它再吃进下一轮 ⇒ 每点一次数就自己漂一次。
	rec := ovBetween(t, data, "function ovRecalc(panel, kind, name)", "\n  }\n")
	if strings.Contains(rec, "ovFnRun(") {
		t.Error("16s 的 ovRecalc 又去现取连续段：结果格自己已是数值，重算会把上一轮的结果再吃进去")
	}
	for _, need := range []string{"[data-ov-fn]", `/\(([^)]+)\)/`, "ovFnPut(map, c, fn, m[1])"} {
		if !strings.Contains(rec, need) {
			t.Errorf("16s 的 ovRecalc 缺 %q：按屏幕现在的字重算这一步没接上", need)
		}
	}
	if !strings.Contains(rec, "无账可重算") || !strings.Contains(rec, "先用「自动求和」或「插入函数」填一格") {
		t.Error("16s 的 ovRecalc 少了「屏上没有结果格」那句点名：无账可重算时会看起来像算过了")
	}

	// (6) 内联栏要能画下拉（插入函数／最近使用的函数挑函数名），并且点开那一刻就落一句自己的回执。
	//     留着上一条的字会让「打开一条栏」看起来像上一条命令又跑了一遍——假成功的一种形状。
	bar := ovBetween(t, ins, "function ovBar(panel, kind, title, fields, onOk)", "\n  }\n")
	for _, need := range []string{
		"fd.options ? 'select' : 'input'", "el('option', '', o)",
		"'已展开「' + title + '」的内联栏，填完按确定（不写入文件）'",
	} {
		if !strings.Contains(bar, need) {
			t.Errorf("16u 的 ovBar 缺 %q：函数族的下拉或当场那句回执就没了", need)
		}
	}

	// (7) 函数清单是这四处共用的唯一出处：下拉那一路必须把常量本身递下去。
	//     数出现次数不够——当场再抄一份中文串同样「至少两次」，K10 那一格最初就是这么活的。
	if !strings.Contains(sum, "arg === 'fn' ? OV_FN_CHOICES :") {
		t.Error("16s 的「插入函数」下拉没把 OV_FN_CHOICES 递下去：选项表与求值表会各写一套函数名")
	}
	if strings.Contains(sum, "'SUM 求和', 'AVERAGE 平均值'") {
		t.Error("16s 的 ovSum 里又抄了一份中文函数清单：选项的唯一出处应当是 OV_FN_CHOICES 那份")
	}
}

// ═══════════════════════════════════════════════════════════════
// ⑩ 「清除所有格式」这一枚的承重链（2026-11-07 全量差分扫描抓到的第二条空转钮）。
//
// 旧形状有两坏：clear 在 ovApplyFmt 开头被短路成「ovClearFmt(panel); return true」，
// 拆没拆到东西都不知道，分派那边照念模板句「预览内已应用」——回执说得通、屏上零实改；
// 而 ovClearFmt 早期那版是把整段换个标签，等于把整段从纸上抹掉。
// 现在这一枚的口径：两种形状分开拆（选区那层 span 拆壳留字、焦点块只摘格式类），
// 回执按真清掉的条数点名，零条时走错误语气，不许假亮。
// ═══════════════════════════════════════════════════════════════

func TestViewActionsClearFormattingIsCounted(t *testing.T) {
	core := readRepoFile(t, ovCoreShard)
	specs := readRepoFile(t, ovSpecsShard)
	dispatch := readRepoFile(t, ovDispatchShard)
	e2e := readRepoFile(t, filepath.Join(repoRootOf(t), "e2e/verify_view_actions.js"))

	// (1) 执行器要把条数数出来：不回报 n 就写不出「已清除 N 处」，只能念模板句。
	clearFn := ovBetween(t, core, "function ovClearFmt(panel)", "\n  }\n")
	for _, need := range []string{"var n = 0;", "n++;", "return n;"} {
		if !strings.Contains(clearFn, need) {
			t.Errorf("16o 的 ovClearFmt 缺 %q：清掉的条数没被数出来，回执就只能报一句空话", need)
		}
	}

	// (2) 两种形状分开处理：选区那层是 span 壳（拆壳把字留在原位），
	//     焦点块是挂类／写内联样式（只能摘类去 style——拆块等于把整段从纸上抹掉）。
	for _, need := range []string{
		"node.tagName === 'SPAN'", "par.insertBefore(node.firstChild, node)", "par.normalize();",
		"OV_IMMEDIATE_CLS.some", "node.removeAttribute('style')",
	} {
		if !strings.Contains(clearFn, need) {
			t.Errorf("16o 的 ovClearFmt 缺 %q：拆壳留字／只摘格式类这一步没了", need)
		}
	}
	// 拆壳只许发生在 SPAN 那一支：块那支出现 removeChild 就是把整段删了。
	if n := strings.Count(clearFn, "removeChild"); n != 1 {
		t.Errorf("16o 的 ovClearFmt 里有 %d 处 removeChild，期望 1 处（只拆 span 那一层壳）", n)
	}

	// (3) 只摘「即时格式」那一族类名：录入光标那一族也是 ov- 开头，一起抹就把焦点弄丢了。
	imm := ovBetween(t, core, "var OV_IMMEDIATE_CLS = [", "];")
	for _, need := range []string{"'ov-fmt'", "'ov-list-'", "'ov-style-'", "'ov-table-style'", "'ov-cell-style'"} {
		if !strings.Contains(imm, need) {
			t.Errorf("16o 的 OV_IMMEDIATE_CLS 缺 %q：这一族格式清不掉（清单要与 16q 的 class: 同串）", need)
		}
	}
	if strings.Contains(imm, "ov-edit") {
		t.Error("16o 的 OV_IMMEDIATE_CLS 又收了录入光标那一族：清除格式会把焦点与 caret 一起抹掉")
	}

	// (4) 16q 里那条短路必须没有：它报「成功」但不认拆没拆到东西，正是这轮判掉的假旋钮形状。
	apply := ovBetween(t, specs, "function ovApplyFmt(panel, kind, key, css)", "\n  }\n")
	if strings.Contains(apply, "clear") {
		t.Error("16q 的 ovApplyFmt 又短路了 clear：回执要由分派按 ovClearFmt 的条数点名")
	}

	// (5) 分派侧按条数说话：count>0 才算做成，0 条要走错误语气并点名前提。
	f := ovBetween(t, dispatch, "case 'fmt':", "break;")
	for _, need := range []string{
		"if (arg === 'clear') {", "var cleared = ovClearFmt(panel);", "done = cleared > 0;",
		"'已清除 ' + cleared + ' 处格式", "done ? '' : true",
	} {
		if !strings.Contains(f, need) {
			t.Errorf("16r 的 fmt 分派缺 %q：清除那一枚又不认条数了", need)
		}
	}

	// (6) e2e 那把尺子要量 DOM 计数而不是回执文案，且判据名不许被悄悄改掉（改名＝删判据）。
	for _, need := range []string{
		"'C11 清除所有格式真把两种形状都拆回去", "clearEff.left === 0",
		"clearEff.text === clearEff.before", "'C11c 回执按清掉的条数点名",
		"'C12 纸上没格式可清时要点名", "clearTwice.err",
	} {
		if !strings.Contains(e2e, need) {
			t.Errorf("e2e 缺 %q：这条空转钮的判据没了（屏上零实改就没人管了）", need)
		}
	}
}

// ═══════════════════════════════════════════════════════════════
// ⑪ 「回执念的是自己那条命令」整族核对（2026-11-07 语义差分扫描抓到的一族）。
//
// 这一族的三条病都在接线之后、①~⑩ 都判不到：
//
//	· 执行器把命令表里的实现键当文案打出去（数字格式念 accounting、显示族念 ov-marks-on）；
//	· 几条不同命令折成同一种行为（排序／筛选／删除重复项都走「按首列重排」，
//	  且方向随点击奇偶翻转——同一枚钮两次点出的回执不一样）；
//	· 十条版式共用一句「已切换该版式」，还整组互斥（改页边距会把字体抹掉），
//	  其中落在 xlsx 的那几条根本没有 CSS 落点＝零实改照报成功。
//
// 静态这一层钉「键不漏进文案 / arg 递得进来 / 只清同轴 / 授权的每条 CSS 真有落点」，
// 屏上真不真由 e2e/run_view_actions.sh 的 T 系列逐枚量。
func TestViewActionsReceiptsNameTheirOwnCommand(t *testing.T) {
	data := readRepoFile(t, ovDataShard)
	specs := readRepoFile(t, ovSpecsShard)
	dispatch := readRepoFile(t, ovDispatchShard)
	css := readRepoFile(t, ovCSSShard)
	e2e := readRepoFile(t, filepath.Join(repoRootOf(t), "e2e/verify_view_actions.js"))

	// (1) 数字格式：中文名表是唯一出处，回执现查这张表；把英文键打出去的那条模板要判死。
	numLabel := ovBetween(t, data, "var OV_NUM_LABEL = {", "};")
	for _, need := range []string{"'会计专用'", "'百分比'", "'千位分隔'", "'增加小数位数'", "'减少小数位数'"} {
		if !strings.Contains(numLabel, need) {
			t.Errorf("16s 的 OV_NUM_LABEL 缺 %q：回执就只能念命令表里的英文键", need)
		}
	}
	num := ovBetween(t, data, "function ovNumFmt(", "\n  }\n")
	if !strings.Contains(num, "OV_NUM_LABEL[op]") {
		t.Error("16s 的 ovNumFmt 没念 OV_NUM_LABEL：五枚钮的回执会重新各说各的英文键")
	}
	if strings.Contains(num, "' + op + '") {
		t.Error("16s 的 ovNumFmt 又把 op 直接拼进回执：用户看到的是 accounting 这种实现细节")
	}
	// 写法本来就是这样＝屏上零实改，必须点名，不许念「已套用」。
	for _, need := range []string{"if (out === raw) {", "已经是「'", "屏上没有可重排的东西', true)"} {
		if !strings.Contains(num, need) {
			t.Errorf("16s 的 ovNumFmt 缺 %q：重排没改动任何东西时它会假亮", need)
		}
	}

	// (2) 显示族：兜底不许念类名本身，编辑标记那枚要有中文名。
	chrome := ovBetween(t, dispatch, "function ovChrome(", "\n  }\n")
	if strings.Contains(chrome, "names[cls] || cls") {
		t.Error("16r 的 ovChrome 又把类名当兜底文案：状态栏上会出现 ov-marks-on 这种东西")
	}
	if !strings.Contains(chrome, "'ov-marks-on': '编辑标记'") {
		t.Error("16r 的 ovChrome 名字表缺 ov-marks-on：「显示/隐藏编辑标记」那枚会念类名")
	}

	// (3) 排序族三条各走各的：三条 arg 互不相同，arg 要真递进执行器，奇偶状态判死。
	tab := ovBetween(t, dispatch, "var OV_TAB_MAP = {", "\n  };")
	for _, need := range []string{"'排序': ['sort', 'asc']", "'筛选': ['sort', 'filter']", "'删除重复项': ['sort', 'dedupe']"} {
		if !strings.Contains(tab, need) {
			t.Errorf("16r 的 OV_TAB_MAP 缺 %q：这枚钮会退回和其它几枚同一条行为", need)
		}
	}
	if !strings.Contains(specs, "sort: ['sort', 'asc', '排序']") {
		t.Error("16q 的 sort 那条没给默认 arg：外壳上那枚「排序」会走进无方向分支")
	}
	sortCase := ovBetween(t, dispatch, "case 'sort':", "break;")
	if !strings.Contains(sortCase, "ovSort(panel, kind, key, arg)") {
		t.Error("16r 的 sort 分派没把 arg 递给 ovSort：三条出口会重新合成一条")
	}
	if strings.Contains(data, "sortAsc") {
		t.Error("16s 里又出现 sortAsc：方向随点击奇偶翻转，同一枚钮两次点出的回执不一样")
	}
	sortFn := ovBetween(t, data, "function ovSort(", "\n  }\n")
	for _, need := range []string{"op === 'filter'", "op === 'dedupe'", "ovFilterMark(panel, kind, key, table)",
		"没有重复行", "预览内已按首列升序"} {
		if !strings.Contains(sortFn, need) {
			t.Errorf("16s 的 ovSort 缺 %q：三条出口里有一条不再做自己名字那件事", need)
		}
	}
	// 筛选记号是画出来的元素，样式必须在这片 CSS 里（否则挂上去看不见＝另一种空转）。
	// 「首列」必须是数据列，「表头」必须是有名字的列——两样都会把钮变成空转。
	for _, need := range []string{"r.querySelector('td') || r.querySelector('th')",
		"blocks.slice().sort(cmpRow)", "ovNum(x), ny = ovNum(y)",
		"!h.classList.contains('ws-corner')", "!h.classList.contains('xv-corner')"} {
		if !strings.Contains(data, need) {
			t.Errorf("16s 缺 %q：排序会把行号坐标当首列，或筛选会把下拉画在不存在的列上", need)
		}
	}
	for _, banned := range []string{"r.querySelector('td, th')", "return head.length ? head : [];",
		"blocks.slice().sort(function (a, b) {"} {
		if strings.Contains(data, banned) {
			t.Errorf("16s 又出现旧形状 %q：排序会重新拿行号当首列（永远有序）、或给空白角格挂下拉", banned)
		}
	}

	if !strings.Contains(css, ".ov-filter-caret") {
		t.Error("33-view-actions.css 缺 .ov-filter-caret：筛选记号挂上了但画不出来")
	}

	// (4) 版式十条：名字表现取清单，回执按名字点名，只清同轴，旧模板与手抄清单都判死。
	names := ovBetween(t, dispatch, "var OV_THEME_NAMES = {", "\n  };")
	for _, need := range []string{"'ov-theme-warm': '暖色主题'", "'ov-theme-cool': '冷色主题'",
		"'ov-theme-watermark': '水印'", "'ov-theme-frame': '页面边框'", "'ov-theme-landscape': '横向纸张'",
		"'ov-theme-compact': '紧凑纸张'", "'ov-theme-columns': '两栏排版'", "'ov-theme-narrow': '窄页边距'",
		"'ov-theme-serif': '衬线字体'", "'ov-theme-wide': '宽屏比例'"} {
		if !strings.Contains(names, need) {
			t.Errorf("16r 的 OV_THEME_NAMES 缺 %q：这一枚的回执会念不成句（或干脆念类名）", need)
		}
	}
	if !strings.Contains(dispatch, "Object.keys(OV_THEME_NAMES)") {
		t.Error("16r 又手抄了一份版式清单（不走 Object.keys(OV_THEME_NAMES)）：改名字必漏改另一份")
	}
	theme := ovBetween(t, dispatch, "function ovTheme(", "\n  }\n")
	for _, banned := range []string{"已切换该版式", "var list = ["} {
		if strings.Contains(theme, banned) || (banned == "var list = [" && strings.Contains(dispatch, banned)) {
			t.Errorf("16r 的 ovTheme 又出现 %q：十条钮会重新共用一句模板、或把清单抄成第二份", banned)
		}
	}
	for _, need := range []string{"OV_THEME_AXIS[cls] || cls", "(OV_THEME_AXIS[c] || c) === axis",
		"OV_THEME_NAMES[cls]", "其余版式保持不变"} {
		if !strings.Contains(theme, need) {
			t.Errorf("16r 的 ovTheme 缺 %q：跨轴互抹或按名点名这一步没了", need)
		}
	}

	// (5) 落点核对（可复算）：OV_THEME_HOST 授权给某一形的每一条，CSS 必须真有落到那一形某层的规则。
	//     反过来，没授权的那条要走零实改点名——这正是 xlsx 那六枚旧形状的空转位。
	host := ovBetween(t, dispatch, "var OV_THEME_HOST = {", "\n  };")
	for _, cls := range ovSorted(ovSet(reOvThemeClass, names, 1)) {
		entry := ovThemeEntry(t, host, cls)
		for _, kind := range []string{"dv", "pv", "xv"} {
			granted := strings.Contains(entry, kind+": 1")
			drawn := strings.Contains(css, "."+cls+" ."+kind+"-")
			if granted && !drawn {
				t.Errorf("%s 授权给 %s 形，但 33-view-actions.css 里没有 .%s .%s- 的落点：点了屏上没东西",
					cls, kind, cls, kind)
			}
			if drawn && !granted {
				t.Errorf("CSS 画得出 %s 在 %s 形的落点，OV_THEME_HOST 却没授权：这枚会谎报「没有落点」", cls, kind)
			}
		}
	}
	for _, need := range []string{"OV_THEME_HOST[cls]", "上没有可显示的落点", "屏上未改动）', true)"} {
		if !strings.Contains(theme, need) {
			t.Errorf("16r 的 ovTheme 缺 %q：落不到的那一形会重新念「已套用」", need)
		}
	}

	// (6) e2e 那把尺子的判据名要钉住（改名＝删判据）。
	for _, need := range []string{
		"'T1 数字格式五枚留下五条各说各名的回执", "'T2 整数上点「减少小数位数」要点名",
		"'T3 任何回执都不许念出内部类名或命令键", "'T4 三条排序钮各做各的事",
		"'T5 十条版式的回执各点自己的名字", "'T6 跨轴不互抹", "'T7 落不到的那形要零实改点名",
	} {
		if !strings.Contains(e2e, need) {
			t.Errorf("e2e 缺 %q：这一族的语义判据没了", need)
		}
	}
}

// ovThemeEntry 从 OV_THEME_HOST 正文里现取某条版式自己那对花括号。
// 必须逐条切：从整张表往后扫，前一条会把后面几条的授权一起吃进去
// （watermark 那行之后还有 pv: 1，然后报一条不存在的落点缺失）。
// 表里查无这一条时返回空串 = 哪一形都落不到，那是合法配置，交给落点核对判。
func ovThemeEntry(t *testing.T, host, cls string) string {
	t.Helper()
	i := strings.Index(host, "'"+cls+"'")
	if i < 0 {
		return ""
	}
	open := strings.Index(host[i:], "{")
	end := strings.Index(host[i:], "}")
	if open < 0 || end < 0 || end < open {
		t.Fatalf("OV_THEME_HOST 里 %s 的那对不是 { ... } 形状：授权读不出来", cls)
	}
	return host[i+open : i+end]
}
