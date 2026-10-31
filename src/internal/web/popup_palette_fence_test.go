package web

// 托盘自绘弹层 ↔ 页面 CSS 的**同源围栏**（#99）。
//
// 【这一格为什么必须跨两个包】托盘那张菜单现在由 GDI 自己画（HMENU 那张换掉了，理由写在
// src/internal/tray/popup_windows.go 顶上），而它要「与主页面一致」——一致的不是感觉，是那一份
// 色板与那一组度量。用户在 #97 报的就是这两样分叉的现场：同一个应用从托盘里打开是一张白底
// 系统菜单，从页面里打开是一张深色卡片，两边看着都「没坏」，谁也不会去查。
//
// 于是这里钉的是**值相等**：tray 包里那七枚颜色和那五个有出处的数，逐个对到 style.css 里它
// 声称抄自的那一处。任一侧改动都撞：改 CSS 而忘了改弹层 ⇒ 两张脸回来了；改弹层而忘了改 CSS ⇒ 同样。
//
// 【2026-10-12：五格被明说改判，退出了这张表】用户拿微信托盘那张菜单定了托盘的新形状
// （纯文字左对齐、方角、行距收紧），而页面那张 `.tool-menu-popup` 按裁定**一个字不改**。
// 退出去的是 radius、itemRadius、iconSize、iconGap（四格在 Go 侧连字段都没了）与 itemPadV
// （7→4，Go 侧还在）。它们不是漏了，是明说的偏差 —— 与下面 box-shadow 同一处理方式：
// 「没有出处」不许伪装成「有出处」，那一格会假绿。
// 这五格由 popupMetricsFieldSet 那条**反向闸**登记：托盘侧再想加一枚没出处的数，必须在这里
// 点名并给理由，否则判红（口径同 #100 那张常量表的正反两查）。
//
// 【为什么写死映射而不是读 Go 侧的注释】popup_style.go 每条颜色后面都注了它对应的 CSS 变量名，
// 但那一句是人写的、不会随值一起改。判据若拿注释当表，把 popupBorder 挪去对 --border 也照样绿。
// 所以下面这张表把「哪枚变量、对哪条规则」全写在本文件里，与 popup_style.go 保持**独立**。
//
// 【box-shadow 不在表里】页面那条有投影，GDI 的 WS_POPUP 没有——这不是漏，是本轮明说的偏差，
// 偏差本体记在 popup_windows.go 的文件头。它进不了这张表（一个值都对不上），所以也不许用
// 「表里少一项」来判红。
//
// 【比不了值的那两格】字体的 font-family 是一串而 GDI 只吃一枚脸名；光标的 cursor 是一个关键字
// 而桌面那边是一枚编号。这两格做不了等值比较，于是钉的是**形状与出处**（指针↔手型、串↔单枚脸名），
// 侧别仍在同一份文件里：改页面而忘了托盘，撞的还是这一族的「两张脸」。

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

const (
	popupStyleFile = "../tray/popup_style.go"   // 决定：色板与度量（不带构建标签）
	popupImplFile  = "../tray/popup_windows.go" // 执行：调 CreateFont 与 SetCursor 的那一侧
)

// popupColorParity 是七枚颜色：Go 侧的名字 → CSS 变量名。
// 自 2026-10-10 起 --popup-* 整组换成页面 #ctxGaugePop（.chip-pop）那套深色卡片值，
// 托盘弹层与页面菜单同源改深色；:root 里的 --panel/--text 等变量仍供全局深色主题使用。
//
// 原来第八枚 popupAccent / --popup-accent 2026-10-12 随那枚勾整删：页面上它还在
// （--popup-accent 仍是 :root 的一条），但托盘侧没有任何东西再画它，留一行「Go 侧找不到」的
// 对照只会让这条围栏在 Fatal 上红，而不是在真正的分叉上红。
var popupColorParity = []struct{ goName, cssVar string }{
	{"popupPanel", "--popup-panel"},
	{"popupBorder", "--popup-border"},
	{"popupText", "--popup-text"},
	{"popupTextStrong", "--popup-text-strong"},
	{"popupTextDim", "--popup-text-dim"},
	{"popupHover", "--popup-hover-bg"},
	{"popupStrokeColor", "--popup-stroke"},
}

// TestTrayPopupColorsMatchTheTheme 逐个比色。
//
// 比对方向要说清楚：Go 侧存的是 rgb{r,g,b}，CSS 侧是 `#RRGGBB`。这里把 Go 那一枚**按分量**
// 读出来再拼成 #RRGGBB（而不是把 CSS 拆成三个数）——分量顺序是这条链上唯一会静默反向的东西，
// tray 侧那条按分量比的判据管的是 COLORREF，管不到「存的时候 r 与 g 写反」。
func TestTrayPopupColorsMatchTheTheme(t *testing.T) {
	// 下限闸：这张表自己就是靶子清单，而它最省事的坏法不是写错一行，是**删掉一行** ——
	// 剩下六枚照样逐一对齐，围栏照绿，第七枚从此没人比（口径同 #89 那一批的清单闸门）。
	// 2026-10-12 这一档从 8 降到 7：那是弹层**实际画出来的**颜色数，不是 CSS 里那组变量的数。
	if len(popupColorParity) < 7 {
		t.Fatalf("色板对照表只有 %d 行，弹层画的颜色有 7 枚：清单被删短了，这条同源就漏了那几枚", len(popupColorParity))
	}
	popupGo := readGo(t, popupStyleFile)
	css := readStatic(t, "style.css")
	root := cssBlock(t, css, ":root")

	for _, c := range popupColorParity {
		decl := regexp.MustCompile(`(?m)^\s*` + regexp.QuoteMeta(c.goName) + `\s*=\s*rgb\{([^}]*)\}`).FindStringSubmatch(popupGo)
		if decl == nil {
			t.Fatalf("%s 里找不到 %s 的 rgb 声明：Go 侧换了写法（改名/合并成表），这条同源就没人守了", popupStyleFile, c.goName)
		}
		var parts []string
		for _, f := range strings.Split(decl[1], ",") {
			if s := strings.TrimSpace(f); s != "" {
				parts = append(parts, s)
			}
		}
		if len(parts) != 3 {
			t.Fatalf("%s 的 rgb 字面量有 %d 个分量（应为 3）：%q", c.goName, len(parts), decl[1])
		}
		var hex strings.Builder
		for _, p := range parts {
			// base 0：字面量带 0x 前缀，而「去掉前缀再补一个 0」这种写法会把 0x2B 变成 02B
			// （八进制读法下那是另一个数）。ParseUint 自己认 0x。
			v, err := strconv.ParseUint(p, 0, 8)
			if err != nil {
				t.Fatalf("%s 的分量 %q 读不出一个字节：%v", c.goName, p, err)
			}
			fmt.Fprintf(&hex, "%02X", v)
		}
		want := cssVarValue(t, root, c.cssVar)
		if got := "#" + hex.String(); !strings.EqualFold(got, want) {
			t.Errorf("托盘弹层的 %s 是 %s，页面里 %s 是 %s：同一张菜单两张脸，而两边看着都没坏",
				c.goName, got, c.cssVar, want)
		}
	}
}

// popupMetricsSourced 是**有 CSS 出处**的那几格字段名，正面那张对照表与下面那条字段集闸共读它。
//
// 为什么单独列一份而不是让字段闸直接读对照表：对照表那一段要在块里解析 CSS 才知道 have 值，
// 而字段闸只想知道「哪些名字算有出处」。两份清单一旦靠人手抄对齐，就会漂移成
// 「对照表删了一格而字段闸还认它有出处」——那正好是最省事的绕过方式，所以这里用一条
// 集合相等的断言把它们焊死（见 TestTrayPopupMetricsMatchTheStylesheet 末尾那一格）。
var popupMetricsSourced = []string{"pad", "border", "itemPadH", "minWidth", "fontPx", "lineMul"}

// TestTrayPopupMetricsMatchTheStylesheet 逐个比尺寸。
//
// 这张表只留**指得出 CSS 出处**的那五格。刻意不在表里的：
//   - sepV：页面那张菜单**没有**分隔线，它没有可对的出处，是 tray 侧照 .ctx-item 的比例新造的
//     一格（见 popup_style.go 的 separatorHeight）。把「没有出处」伪装成「有出处」会让下面
//     那条字段集闸假绿；
//   - itemPadV：2026-10-12 用户裁定托盘行距收紧（7→4），页面仍是 7 —— 这是明说的偏差，不是漏；
//   - radius / itemRadius / iconSize / iconGap：同一批裁定里整族退场（方角、纯文字左对齐），
//     Go 侧连字段都删了，见下面 popupMetricsRetired 那一段。
func TestTrayPopupMetricsMatchTheStylesheet(t *testing.T) {
	popupGo := readGo(t, popupStyleFile)
	css := readStatic(t, "style.css")
	popup := cssBlock(t, css, ".tool-menu-popup")
	item := cssBlock(t, css, ".tool-menu-popup .ctx-item")
	body := cssBlock(t, css, "body")

	_, itemPadH := cssPaddingPair(t, item)
	cases := []struct {
		goField string
		have    int
		cssLit  string // CSS 里的原文，写死而不是再解析一次：这条判据要撞的是「值变了」
		where   string
	}{
		{"pad", cssPx(t, popup, "padding"), `padding: 4px`, ".tool-menu-popup"},
		{"border", cssBorderWidth(t, popup), `border: 1px solid`, ".tool-menu-popup"},
		{"minWidth", cssPx(t, popup, "min-width"), `min-width: 150px`, ".tool-menu-popup"},
		{"itemPadH", itemPadH, `padding: 7px 10px`, ".tool-menu-popup .ctx-item 的第二段"},
		{"fontPx", cssPx(t, item, "font-size"), `font-size: 12px`, ".tool-menu-popup .ctx-item"},
	}
	// 同一条下限闸：这五格是弹层全部有出处的度量，清单少一格就等于那一格度量重新变成
	// 「托盘自己发明的数」。
	if len(cases) < 5 {
		t.Fatalf("度量对照表只有 %d 行（应为 5 行）：清单被删短了，剩下来的照样逐一对齐", len(cases))
	}
	for _, c := range cases {
		got := goFieldInt(t, popupGo, c.goField)
		if got != c.have {
			t.Errorf("托盘弹层的 %s = %d，style.css 里 %s 是 %s：两张脸回来了", c.goField, got, c.where, c.cssLit)
		}
	}

	// 行高是 body 那条 `font: 13px/1.6` 的分母，Go 侧存的是 ×10 的整数（16）。
	if mul := goFieldInt(t, popupGo, "lineMul"); mul != 16 {
		t.Errorf("lineMul = %d，而页面继承的行高是 1.6（应存 16）：行高错一格等于每一行都差半个字", mul)
	}
	if m := regexp.MustCompile(`font:\s*13px/([0-9.]+)`).FindStringSubmatch(body); m == nil || m[1] != "1.6" {
		t.Errorf("body 那条 font 里的行高不再是 1.6（读到 %v）：改页面行高的人不会想到托盘也照着它算", m)
	}

	// 两份清单焊死：下面那条字段集闸认得「哪些格子算有出处」，靠的就是 popupMetricsSourced 这一份。
	// 它若和上面的 cases 漂移（最常见的漂法是 cases 删了一格而这份还留着名字），字段闸就会把
	// 那一格当「有出处」放行，而实际上再没有任何东西比过它 —— 于是「删一格」在两道闸上都绿。
	pinned := map[string]bool{"lineMul": true} // lineMul 不在 cases 里，由上面那两格单独钉
	for _, c := range cases {
		pinned[c.goField] = true
	}
	var missing []string
	for _, name := range popupMetricsSourced {
		if !pinned[name] {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		t.Errorf("popupMetricsSourced 里这些格子已经不在对照表上了：%s —— 字段集闸会把它们当有出处放行，"+
			"要么把格子加回 cases，要么把它挪进 popupMetricsRetired 并写清为什么", strings.Join(missing, ", "))
	}
}

// popupMetricsUnsourced 是 struct 里**现在还在、但没有 CSS 出处**的那两格，各自写明为什么。
var popupMetricsUnsourced = map[string]string{
	"itemPadV": "2026-10-12 裁定：托盘行距收小（页面 .ctx-item 仍是 7），这是明说的偏差",
	"sepV":     "页面那张菜单没有分隔线，这一格是照 .ctx-item 比例新造的（见 separatorHeight）",
}

// popupMetricsRetired 记的是 2026-10-12 换微信形状时整族退场、Go 侧**连字段都删掉**的那四格。
//
// 它不是历史备注，是一条**禁令**：下面那格闸认得这些名字，它们在 popupMetrics 里重新出现就判红。
// 为什么不留进上面那张 unsourced 表（那样最省事）：一旦留了，「把 radius 加回来」这道改动
// 就能拿一份现成的清单当通行证，而那张菜单到底是方角还是圆角 —— 用户 2026-10-12 拍的那一件事 ——
// 就再没有任何东西看守。改判要改的是这张表本身，不是偷偷往 struct 里加一格。
var popupMetricsRetired = map[string]string{
	"radius":     "方角是裁定（页面 .tool-menu-popup 仍是 8px）",
	"itemRadius": "悬停条同样方角",
	"iconSize":   "纯文字左对齐，不再留图标栏",
	"iconGap":    "同上",
}

// TestTrayPopupMetricFieldsAreAllAccountedFor 反着查一遍：popupMetrics 这个 struct 里
// 每一格都必须要么「有出处」（在对照表上）、要么「明说没有出处」（在 unsourced 表上），
// 而已经改判删掉的那四格不许回来。
//
// 为什么两面都要钉（口径同本仓库 procsByDLL 那一条）：上面那格只保证「列出的都对得上」，
// 它读不到 struct 声明，于是新加一枚字段而忘记进表 —— 恰好是这道围栏唯一真正的失效方式 ——
// 它一声不响，表现是托盘里多了一个页面里根本没有的数，而 #97 那批「两张脸」量的就是这个形状。
func TestTrayPopupMetricFieldsAreAllAccountedFor(t *testing.T) {
	src := goStripLineComments(readGo(t, popupStyleFile))
	blk := regexp.MustCompile(`(?s)type popupMetrics struct \{(.*?)\n\}`).FindStringSubmatch(src)
	if blk == nil {
		t.Fatal("找不到 popupMetrics 的 struct 声明：度量换了存法（拆成多个类型/改成常量），这条闸没有落点")
	}
	sourced := map[string]bool{}
	for _, name := range popupMetricsSourced {
		sourced[name] = true
	}
	var unknown, resurrected []string
	seen := 0
	for _, line := range strings.Split(blk[1], "\n") {
		m := regexp.MustCompile(`^\s*([a-zA-Z]\w*)\s+int\b`).FindStringSubmatch(line)
		if m == nil {
			continue
		}
		seen++
		f := m[1]
		if popupMetricsRetired[f] != "" {
			resurrected = append(resurrected, f+"（"+popupMetricsRetired[f]+"）")
		} else if !sourced[f] && popupMetricsUnsourced[f] == "" {
			unknown = append(unknown, f)
		}
	}
	if seen < 7 { // 正对照：换形后 struct 里至少还有 pad/border/itemPadV/itemPadH/sepV/minWidth/fontPx/lineMul
		t.Fatalf("从 popupMetrics 只认出 %d 格 int 字段：读法失效了，这一格正在检一个空集合", seen)
	}
	if len(resurrected) > 0 {
		t.Errorf("这些格子 2026-10-12 已经整删又回来了：%s —— 要恢复先改那张禁令表，别绕过当天那条裁定",
			strings.Join(resurrected, ", "))
	}
	if len(unknown) > 0 {
		t.Errorf("popupMetrics 里这些字段既不在同源表、也不在「没有出处」表：%s —— 托盘里出现了一枚没人对过 CSS 的数，"+
			"要么补进对照表，要么进 popupMetricsUnsourced 并写清为什么", strings.Join(unknown, ", "))
	}
}

// TestTrayPopupFontIsTheOneTheShellCanRender 钉住字体这一格与上面两条不同的性质。
//
// 页面的 font-family 是一串（浏览器**逐字**回退：拉丁走 Segoe UI、汉字走 YaHei），GDI 一枚 HFONT
// 只有一张脸，所以这里不可能做「等值」判据。能做的是钉住**别再抄一遍那一串**：有人把 Go 侧
// 改成那串逗号列表时，CreateFontW 会认不出脸名并退回系统默认字体，表现是菜单换了字、
// 宽度却还是按旧字体量出来的。
//
// 比对先剥整行注释：popup_windows.go 的文档注释里原样抄着那一串（它就是解释「为什么不抄」的
// 那一段），拿原文扫会在一条正确的注释上判红。
func TestTrayPopupFontIsTheOneTheShellCanRender(t *testing.T) {
	both := goStripLineComments(readGo(t, popupStyleFile) + readGo(t, popupImplFile))
	if strings.Contains(both, "-apple-system") || strings.Contains(both, `"Segoe UI",`) {
		t.Error("托盘侧把页面的 font-family 串整个抄进了代码：GDI 只吃一枚脸名，那一串会让 CreateFont 退回默认字体")
	}
	decl := regexp.MustCompile(`(?m)^\s*(?:const\s+)?popupFontFace\s*=\s*"([^"]+)"`).FindStringSubmatch(both)
	if decl == nil {
		t.Fatal("找不到弹层字体名那一格：换了写法（改名/挪文件/拼成变量），这条判据就没有落点了")
	}
	if !strings.Contains(decl[1], "YaHei") {
		t.Errorf("弹层字体是 %q，不含 YaHei：汉字会退回系统默认脸，与页面完全是两套字形", decl[1])
	}
}

// TestTrayPopupRowCursorMatchesTheStylesheet 把「菜单里一律手型」对到页面那一格
// （#101，用户裁定 2026-10-08 整层手型）。
//
// 【为什么这条要跨包】用户在页面上划过那张菜单，指针是手型；同一次划过在托盘里过去只在
// 可点行上是手型。两边看着都「没坏」，而这正是 #97 报的那种分叉——一致的不是感觉，是这一格。
//
// 【比的是语义，不是字面】CSS 那边是 `cursor: pointer`，桌面这边是 IDC_HAND，一个字符串一枚编号，
// 没有等值可谈。所以这一格钉的是「哪一侧改了必须带另一侧」：页面的关键字换了（pointer→default
// 或 not-allowed）⇒ 托盘的手型就成了错的；托盘不再整层给手型 ⇒ 同样撞。
// 手法与字体那一格一致：钉形状与出处，不钉值。
//
// 【整层的两处落点】页面是容器 `.tool-menu-popup` 本体声明 cursor（行上的 `.ctx-item` 那条保留，
// 两处都是 pointer）；托盘是 setCursor 只问 hitRow 的 inside、不问 hoverRow。以前是反过来的
// （行上才手型，容器不许声明），那是 #101 的形状，用户这次改成了整层，两侧判据同批翻。
func TestTrayPopupRowCursorMatchesTheStylesheet(t *testing.T) {
	item := cssBlock(t, readStatic(t, "style.css"), ".tool-menu-popup .ctx-item")
	// 页面那一侧的原文写死在这里：这一格撞的是「口径变了」，不是「有没有 cursor」。
	if have := cssCursor(t, item); have != "pointer" {
		t.Fatalf("style.css 里 .ctx-item 的 cursor 是 %q（应为 pointer）：页面这一侧改了口径，托盘那边要一起改，判据先把话说明", have)
	}
	// 整层的另一半：容器本体也必须是 pointer（留白与分隔线那一圈在页面侧没有行的概念，
	// 不声明这里，托盘整层手型在页面侧就没有对应）。
	container := cssBlock(t, readStatic(t, "style.css"), ".tool-menu-popup")
	if have := cssCursor(t, container); have != "pointer" {
		t.Fatalf("style.css 里 .tool-menu-popup 本体的 cursor 是 %q（应为 pointer）：整层手型缺了页面这一半，两张脸回来了", have)
	}
	// 注释先剥：popup_windows.go 的文档里正写着「cursor: pointer」这句话（它就是解释这一格的），
	// 拿原文扫会让这条判据在任何一次成功的注释修改后假绿或假红。
	body := regexp.MustCompile(`(?s)func \(p \*popupState\) setCursor\(\)[^{]*\{.*?\n\}`).
		FindString(goStripLineComments(readGo(t, popupImplFile)))
	if body == "" {
		t.Fatal("找不到 setCursor 那一个函数：托盘那一侧把手型挪到别处了，这条同源就没有落点（去 popup_windows.go 一起改，别把它改成「找不到就当没有」）")
	}
	// 手型挂在「在不在菜单里」（hitRow 的 inside）上，不挂在「这一行可不可点」（hoverRow）上。
	// 读 hoverRow 就是按可点行收窄，灰行/分隔线/留白退回箭头 —— 那是 #101 的旧形状。
	if !strings.Contains(body, "hitRow(") || !strings.Contains(body, "inside") {
		t.Error("托盘的手型不问 hitRow/inside：整层手型没有落点，指针在灰行与留白上会退回箭头")
	}
	if strings.Contains(body, "hoverRow(") {
		t.Error("托盘的手型又按可点行收窄（hoverRow）：灰行/分隔线/留白退回箭头，整层裁定落空")
	}
	arrow := strings.Index(body, "popupCursorArrow")
	hand := strings.Index(body, "popupCursorHand")
	if arrow < 0 || hand < 0 {
		t.Fatalf("setCursor 里认不出箭头（%d）或手型（%d）：两枚形状少一枚，页面那条 pointer 就没有对应的另一侧", arrow, hand)
	}
	// 先默认箭头、框里才升级成手型 —— 反过来写就是菜单外也手型，而窗外该是箭头。
	if arrow > hand {
		t.Error("setCursor 里手型排在箭头之前：默认形状变成了手型，菜单外也显示手型")
	}
}

// ───────────────────────── 取数的小工具 ─────────────────────────
// cssBlock 认出「选择器后面那一对花括号里的内容」。选择器按**精确整行开头**匹配，
// 因为 `.tool-menu-popup` 同时是 `.tool-menu-popup .ctx-item` 的前缀，按包含找会拿到错的块。
func cssBlock(t *testing.T, css, selector string) string {
	t.Helper()
	rx := regexp.MustCompile(`(?m)^[ \t]*` + regexp.QuoteMeta(selector) + `[^{]*\{([^}]*)\}`).FindStringSubmatch(css)
	if rx == nil {
		t.Fatalf("style.css 里找不到规则 %q：这一族的出处改了名字，判据要一起改（不许把它改成「找不到就当没有」）", selector)
	}
	return rx[1]
}

// cssVarValue 取 :root 里某个变量的值原文（含 #）。
func cssVarValue(t *testing.T, root, name string) string {
	t.Helper()
	m := regexp.MustCompile(regexp.QuoteMeta(name) + `:\s*(#[0-9A-Fa-f]{6})`).FindStringSubmatch(root)
	if m == nil {
		t.Fatalf(":root 里没有 %s（或它不再是 #RRGGBB）：主题改了口径，托盘这一侧要一起改", name)
	}
	return m[1]
}

// cssPx 取「属性: <n>px」。
func cssPx(t *testing.T, block, prop string) int {
	t.Helper()
	m := regexp.MustCompile(`(?:^|;|\s)` + regexp.QuoteMeta(prop) + `:\s*([0-9]+)px`).FindStringSubmatch(block)
	if m == nil {
		t.Fatalf("这段规则里没有 %s: Npx：判据没有落点（块内容：%q）", prop, strings.TrimSpace(block))
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("%s 的 px 数读不出：%v", prop, err)
	}
	return n
}

// cssCursor 取「cursor: <关键字>」里那个关键字（pointer / default / not-allowed / text / …）。
// 交回**原文**而不是归类：这条同源要撞的是「口径换了」，而把它折叠成「能不能点」就把
// pointer 与 text 那种区别抹平了。
func cssCursor(t *testing.T, block string) string {
	t.Helper()
	m := regexp.MustCompile(`(?:^|;|\s)cursor:\s*([a-z-]+)`).FindStringSubmatch(block)
	if m == nil {
		t.Fatalf("这段规则里没有 cursor 声明：判据没有落点（块内容：%q）", strings.TrimSpace(block))
	}
	return m[1]
}

// cssBorderWidth 从 `border: 1px solid var(--x)` 里取第一段宽度。
func cssBorderWidth(t *testing.T, block string) int {
	t.Helper()
	m := regexp.MustCompile(`border:\s*([0-9]+)px\s+solid`).FindStringSubmatch(block)
	if m == nil {
		t.Fatalf("这段规则里没有 `border: Npx solid`：判据没有落点（块内容：%q）", strings.TrimSpace(block))
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// cssPaddingPair 取 `padding: 7px 10px` 的两段（上下 / 左右）。
// 一段式的 `padding: 4px` 在这里是**不合格**的：那一格必须有 V 与 H 两个数，写成一个就是把
// 左右内衬悄悄改成了上下那个数，而托盘那侧是两个字段、对得上两个不同的数。
func cssPaddingPair(t *testing.T, block string) (int, int) {
	t.Helper()
	m := regexp.MustCompile(`padding:\s*([0-9]+)px\s+([0-9]+)px`).FindStringSubmatch(block)
	if m == nil {
		t.Fatalf("这段规则里的 padding 不是「上下 左右」两段式：判据没有落点（块内容：%q）", strings.TrimSpace(block))
	}
	a, _ := strconv.Atoi(m[1])
	b, _ := strconv.Atoi(m[2])
	return a, b
}

// goFieldInt 从 popup_style.go 里那一份 `popupMetricsCSS = popupMetrics{...}` 字面量取一个字段。
// 找不到就 Fatal：这条围栏最常见的失效方式不是比错，是**没认出字面量然后在空集上绿**。
func goFieldInt(t *testing.T, popupGo, field string) int {
	t.Helper()
	blk := regexp.MustCompile(`(?s)popupMetricsCSS\s*=\s*popupMetrics\{([^}]*)\}`).FindStringSubmatch(popupGo)
	if blk == nil {
		t.Fatal("找不到 popupMetricsCSS 那一份字面量：度量换了存法（拆成多个常量/函数），这条同源没人守了")
	}
	m := regexp.MustCompile(`(?:^|,|\{)\s*` + regexp.QuoteMeta(field) + `:\s*([0-9]+)`).FindStringSubmatch(blk[1])
	if m == nil {
		t.Fatalf("popupMetricsCSS 里没有 %s 这一格", field)
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		t.Fatalf("%s 的值读不出：%v", field, err)
	}
	return n
}
