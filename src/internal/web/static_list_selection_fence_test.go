package web

// 「列表选中那一行」底色唯一出处的围栏（2026-10-24 用户裁定「所有选中样式统一成 worker 列表那一档」）。
//
// 起因：同一个「这一条是当前选中项」在十一处列表上长过四种样子——
//   淡蓝底 + 左缘 3px 主蓝（.kbmp-doc / .ct-list-item 还多一条四边描边 + inset 阴影）、
//   --tab-active 那支蓝加 accent 描边（.wm-cat-item，而这一枚住在节点弹窗里时
//   弹窗局部把 --accent 定成橙，于是两张窗的「选中」干脆两种颜色）、
//   #eef2ff 一整块白（.slash-item，浅色主题残留）、rgba(255,105,0,.12) 橙底（.role-preset-item）。
// 收形后只剩一件事：整行铺 --list-active-bg 那一层 8% 白 + 6px 圆角，不描边、不加粗、不刷文字色。
// 唯一的两枚例外是模板库树与 dock 文件行——通栏行里「哪一条是当前项」还要一眼认得出，
// 那两处的**名字**仍吃 --list-sel 那一支蓝（底色照旧走同一枚 token）。
//
// 范围是 2026-10-24 当场裁的「列表/条目/分类栏这一类」：横排页签条不在内。
// 所以 .cap-sub-item 那两支（.wm-config 里那支 + 能力面板顶部那支）**故意不进登记表**——
// 它们是页签，active 必须与正文同底色才能连成一块，铺成淡白底会把页签从内容上撕下来
// （e2e/verify_maint_tables.js 的 T10f/T10g 就是钉这条等式的，改坏立刻红）。
//
// 四条判据各自挡什么：
//   ① token 只声明一次、值就是那一档 8% 白 —— 挡「值被人就地改掉」（改了字面值，全项目一起变，
//      而 e2e 是拿同一枚 token 的计算值比的，永远看不出）。
//   ② 登记表里每一条都读这枚 token，且块内不许出现第二份选中铺色 —— 挡「某一条偷偷退回蓝底/描边」。
//   ③ 反向：全语料里读这枚 token 的规则块**恰好**是登记表那几条 —— 挡 hover / :focus 之类也指过来
//      （hover 与选中同色就等于没有选中态，这是这一族最容易静默长出来的第二种坏）。
//   ④ 形状口径：非例外的条目块里不许出现 color / font-weight（worker 那一档只铺底），
//      两枚例外的名字色必须是 --list-sel 而不是 --accent。

import (
	"regexp"
	"strings"
	"testing"
)

// listSelToken 选中底色那枚 token 的名字与其**应然值**（值只在 ① 里出现一次，别处不许再抄）。
const listSelToken = "--list-active-bg"

// listSelTokenValue token 的字面值。改这一档要连这条一起改，且 e2e 那两处比的是计算值、不会假红。
const listSelTokenValue = "rgba(255, 255, 255, 0.08)"

// listSelRules 登记表：每一处「列表选中」的规则选择器，行首对齐、以 `{` 结尾前那段。
// 新增一处列表选中态必须先登记到这里——不登记，判据③ 会把它当成「多出来的一位读者」判红。
var listSelRules = []string{
	".wx-item.active",
	".session-item.active",
	".wm-cat-item.active",
	".ct-list-item.active",
	// 员工群聊左栏的当前群（2026-11-19）：与 worker 列表同一档选中底色。
	".gc-group-item.active",
	// 能力自检「工具调用」页签里被勾选的工具行（底色单独一条理由：整行是勾选态，不是当前项）。
	".ct-list-item.ct-li-picked",
	".kbmp-doc.active",
	".st-task-item.active",
	// 工作流列表的当前项（叶子沿用 .wf-task-item 底色）。
	".wf-task-item.active",
	// 工作流目录树（2026-11-04）的当前选中行：左栏那棵任意层级分类树，选中那一行整行铺同一枚 token。
	".wf-trow.wf-tsel",
	".slash-item.active",
	".qm-submenu .qm-sub-opt.selected",
	".role-preset-item.active",
	".file-item.sel",
	".resume-tpl-panel .rtp-item.on",
}

// listSelTextTint 两枚例外：整行铺底之外，名字仍转 --list-sel 那一支蓝。
var listSelTextTint = map[string]string{
	".file-item.sel .fname":                    "--list-sel",
	".resume-tpl-panel .rtp-item.on .rtp-name": "--list-sel",
}

// reCssComment CSS 块注释。扫之前先剥掉：注释里出现 token 名与色号是**说明**，不是第二份账，
// 但判据③ 数的是「谁读了这枚 token」，不剥就会把注释里那句「铺 --list-active-bg」也当成读者。
var reCssComment = regexp.MustCompile(`(?s)/\*.*?\*/`)

// reBlockColorDecl 块体里一枚**真正的** color 声明：行首 / `{` / `;` / 空白之后直接跟 `color`，
// 所以 `border-color` / `background-color` 这类合成属性名不会被误判（它们前面挨着的是 `-`）。
var reBlockColorDecl = regexp.MustCompile(`(^|[;{\s])color\s*:`)

// reBlockFontWeight 块体里的 font-weight 声明（同一档选中不许加粗）。
var reBlockFontWeight = regexp.MustCompile(`(^|[;{\s])font-weight\s*:`)

// reRuleAtCol0 取一条行首选择器的规则块体（本项目 CSS 分片的规则一律顶格写）。
func reRuleAtCol0(sel string) *regexp.Regexp {
	return regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(sel) + `\s*\{([^}]*)\}`)
}

// cssRuleBody 取某条选择器的规则块体；命中数为 0 时返回 ok=false（＝登记表里的名字在 CSS 里没了）。
// 多条同名选择器（不同分片各写一份）会把块体拼在一起看，所以「某一条没读 token」也算得出来。
func cssRuleBody(src, sel string) (string, bool) {
	ms := reRuleAtCol0(sel).FindAllStringSubmatch(src, -1)
	if len(ms) == 0 {
		return "", false
	}
	parts := make([]string, len(ms))
	for i, m := range ms {
		parts[i] = m[1]
	}
	return strings.Join(parts, "\n"), true
}

// TestListActiveBgTokenDeclaredOnce 判据①。
func TestListActiveBgTokenDeclaredOnce(t *testing.T) {
	src := strings.ReplaceAll(readStatic(t, "style.css"), "\r\n", "\n")
	src = reCssComment.ReplaceAllString(src, "")
	vals := regexp.MustCompile(`--list-active-bg:\s*([^;]+);`).FindAllStringSubmatch(src, -1)
	if len(vals) != 1 {
		t.Fatalf("%s 声明了 %d 次，应为恰好 1 次（这一档底色只许一个出处）", listSelToken, len(vals))
	}
	if got := strings.TrimSpace(vals[0][1]); got != listSelTokenValue {
		t.Fatalf("%s 的值是 %q，应为 %q（要改这一档请连本围栏一起改）", listSelToken, got, listSelTokenValue)
	}
	// 正对照：把上面那把尺子对着一段已知坏样本走一遍，否则「恰好 1 次」可能只是正则没吃进去。
	probe := ":root { --list-active-bg: rgba(255, 255, 255, 0.08); }\n.x { background: var(--list-active-bg); }"
	if n := len(regexp.MustCompile(`--list-active-bg:\s*([^;]+);`).FindAllStringSubmatch(probe, -1)); n != 1 {
		t.Fatalf("正对照失败：探针里明知只有 1 条声明，尺子认出 %d 条", n)
	}
}

// TestListSelectionUsesSingleToken 判据②③。
func TestListSelectionUsesSingleToken(t *testing.T) {
	src := strings.ReplaceAll(readStatic(t, "style.css"), "\r\n", "\n")
	src = reCssComment.ReplaceAllString(src, "")

	// ② 每一条都读 token，且块内没有第二份选中铺色。
	badPaint := []string{"--tab-active", "--accent-light", "--editor-bg", "#eef2ff",
		"rgba(74,134,232", "rgba(74, 134, 232", "rgba(255,105,0", "rgba(255, 105, 0"}
	for _, sel := range listSelRules {
		body, ok := cssRuleBody(src, sel)
		if !ok {
			t.Errorf("登记表里的 %s 在 style.css 里找不到规则块（被删了，还是改成了不顶格写？）", sel)
			continue
		}
		if !strings.Contains(body, "var("+listSelToken+")") {
			t.Errorf("%s 没读 %s：块体是 {%s}", sel, listSelToken, strings.TrimSpace(body))
		}
		for _, b := range badPaint {
			if strings.Contains(body, b) {
				t.Errorf("%s 的块里还有第二份选中铺色 %q：{%s}", sel, b, strings.TrimSpace(body))
			}
		}
		// ④ worker 那一档只铺底：不许染色、不许加粗（两枚例外走下面那条判据）。
		// 必须按**声明边界**找，不能按子串：`border-color:` 里也含 `color:`，
		// 而 .st-task-item.active 那句 `border-color: transparent` 只是把 base 上那圈边框取消掉，
		// 不是染色——按子串量会把一条正确写法判成红。
		if sel != ".file-item.sel" && sel != ".resume-tpl-panel .rtp-item.on" {
			for _, probe := range []*regexp.Regexp{reBlockColorDecl, reBlockFontWeight} {
				if got := probe.FindString(body); got != "" {
					t.Errorf("%s 的块里出现了声明 %q —— 那一档选中只有底色；要留文字例外请加进 listSelTextTint 并同步 e2e：{%s}",
						sel, strings.TrimSpace(got), strings.TrimSpace(body))
				}
			}
		}
	}

	// ③ 反向：读者名单必须与登记表逐字相同。多出来的那一个通常是 hover / focus —— 它会让选中态消失。
	readers := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^([^\n{}]*)\{([^}]*)\}`).FindAllStringSubmatch(src, -1) {
		if strings.Contains(m[2], "var("+listSelToken+")") {
			readers[strings.TrimSpace(m[1])] = true
		}
	}
	for _, sel := range listSelRules {
		delete(readers, sel)
	}
	for extra := range readers {
		t.Errorf("多出一处读 %s 的规则 %q：这一档只给「选中那一行」用，hover/焦点态指过来就等于没有选中态",
			listSelToken, extra)
	}
	if len(listSelRules) < 10 {
		t.Fatalf("正对照失败：登记表只有 %d 条，这一族（列表/条目/分类栏）至少应有 11 处选中态", len(listSelRules))
	}

	// ④ 两枚例外的名字色必须是 --list-sel（根上固化那支蓝），不能是弹窗里会变橙的 --accent。
	for sel, want := range listSelTextTint {
		body, ok := cssRuleBody(src, sel)
		if !ok {
			t.Errorf("例外条目 %s 在 style.css 里找不到规则块", sel)
			continue
		}
		if !strings.Contains(body, "var("+want+")") || strings.Contains(body, "var(--accent") {
			t.Errorf("例外条目 %s 的名字色必须念 var(%s)、不许念 --accent：{%s}",
				sel, want, strings.TrimSpace(body))
		}
	}
}
