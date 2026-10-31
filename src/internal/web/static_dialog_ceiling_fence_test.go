package web

// 确认框 / 输入框的层叠天花板围栏。
//
// 病形态（2026-10-28 用户截图报「删除功能不起作用」，实测复现）：模型配置值表里点「删除」，
// confirmDialog 建出来了却画在值表那张覆盖区（#modalModelTable z 122）底下——看不见也点不着，
// DELETE 请求从不发出；每点一次还在 DOM 里攒一张幽灵遮罩（点 3 下多 3 张，Esc 关掉宿主也不清）。
// 后端与路由都是好的，坏的是层序：那层遮罩当时只吃 .modal 的基线 50。
//
// 修法是一处中心改动而不是逐枚入口：给那两层遮罩单独一档 z（style.css/05 的 .modal.dialog-overlay），
// 压过任何**会吃点击**的宿主。于是这一族的所有入口一起好，包括当初因为「换过去更看不见」而登记在
// static_confirm_native_fence_test.go 里的那五处原生 confirm。
//
// 为什么要有这条静态围栏（e2e 那边 verify_maint_tables.js 的 T13 也在量运行时）：天花板是一个
// **全称**命题——「比它高的不许有吃点击的东西」。而它坏的方式恰好静默：谁将来给某张宿主新写一档
// z-index、或把 10002 改小，编译照过、页面照开，只有那几枚「删除」按钮从此没有反应。
// 全称命题只能靠把整目录扫一遍来钉，靠人记是记不住的（上一轮就是靠人数 confirm 的处数、漏了两处）。
//
// 判据只认 CSS 里写着的数，不去猜层叠上下文：本仓库的弹窗遮罩一律是 body 或 .layout 的直接子节点、
// 各自带自己的 z-index，同一层里比数就是它们之间的真相（2026-10-23 那趟七档探针逐档量过，量出来的
// 结论与这里读到的数一致：120/121/122/123/9999 五档当时全压过 50）。全仓没有任何 JS 或内联样式
// 写过 z-index（grep zIndex 与内联 z-index 均为零），所以扫 CSS 就是扫了全部出处。

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

const (
	// dialogCeilingCSS 天花板那一档住在哪份文件里（换了文件这条会 Fatalf，不会静默失明）。
	// 它不在 .modal 本体所在的 04，而在弹窗几何这一份 05：04 已经被在飞批次推到 998 行，
	// 再往上添就顶破 1,000 行体量围栏（repo_size_fence_test.go），拆一份新分片又要把功能地图一起改。
	dialogCeilingCSS = "static/split/style.css/05-fullscreen-config-tables.css"
	dialogJSFile     = "static/split/app.js/02-dialogs-ctx-usage.js"
	styleCSSDir      = "static/split/style.css"
	dialogOverlaySel = ".modal.dialog-overlay"
)

// dialogZExempt 允许比确认框更高、又确实吃点击的规则，按选择器精确登记，每条写清为什么不会同框。
// 条目失效（那条规则不再高于天花板）判红——这张表不许只增不减。
var dialogZExempt = map[string]string{
	".ui-ctx": "共用右键菜单（100000）：点条目时先 mowenCtxClose() 收起再分发回调（app.js/01b），" +
		"确认框建出来那一刻它已经不在屏上",
}

// cssZDecl 一条 z-index 声明：落在哪份文件第几行、选择器是什么、那一块有没有声明 pointer-events:none。
type cssZDecl struct {
	file       string
	line       int
	selector   string
	z          int
	clickFalse bool // pointer-events: none —— 这一层不吃点击，压过确认框也无所谓
}

var (
	cssCommentRe = regexp.MustCompile(`(?s)/\*.*?\*/`)
	cssZRe       = regexp.MustCompile(`z-index\s*:\s*([^;}]+)`)
	cssNoPE      = regexp.MustCompile(`pointer-events\s*:\s*none`)
)

// cssCommentsBlank 把 /* … */ 换成等量空格、换行原样留着（行号不漂，点名才点得准）。
// 必须剥注释：这一族的注释里到处写着「z-index 要压过弹窗」这类**说明**，不剥就是注释替代码说话。
func cssCommentsBlank(src string) string {
	return cssCommentRe.ReplaceAllStringFunc(src, func(m string) string {
		var b strings.Builder
		for _, r := range m {
			if r == '\n' {
				b.WriteRune('\n')
				continue
			}
			b.WriteRune(' ')
		}
		return b.String()
	})
}

// scanCSSZIndex 扫出 src 里每一条 z-index 声明。@media 那类嵌套容器按透明处理：
// 它自己不是一条规则，里面的规则要拿到**自己的**选择器，否则点名点不到该改的那一行。
func scanCSSZIndex(src, file string) []cssZDecl {
	type frame struct {
		sel  string
		body strings.Builder
		line int
	}
	var (
		stack   []*frame
		pending strings.Builder
		out     []cssZDecl
		line    = 1
	)
	for _, r := range src {
		switch r {
		case '\n':
			line++
			pending.WriteRune(r)
			if len(stack) > 0 {
				stack[len(stack)-1].body.WriteRune(r)
			}
		case '{':
			stack = append(stack, &frame{sel: pending.String(), line: line})
			pending.Reset()
		case '}':
			if len(stack) == 0 {
				pending.Reset()
				continue
			}
			f := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			pending.Reset()
			if strings.HasPrefix(strings.TrimSpace(f.sel), "@") {
				continue // at-rule：里面每条规则已经各自记过了
			}
			body := f.body.String()
			for _, m := range cssZRe.FindAllStringSubmatch(body, -1) {
				v := strings.TrimSpace(m[1])
				n, err := strconv.Atoi(v)
				if err != nil {
					// 读不懂也要留一条：跳过会让「比天花板高」那一格悄悄变成「看不见」。
					n = -1
				}
				out = append(out, cssZDecl{
					file: file, line: f.line, selector: strings.TrimSpace(f.sel), z: n,
					clickFalse: cssNoPE.MatchString(body),
				})
			}
		default:
			pending.WriteRune(r)
			if len(stack) > 0 {
				stack[len(stack)-1].body.WriteRune(r)
			}
		}
	}
	return out
}

// allStyleCSSDecls 把 style.css 的每一份分片都扫一遍，并保证「一片都没读到」不会被当成通过。
func allStyleCSSDecls(t *testing.T) []cssZDecl {
	t.Helper()
	entries, err := os.ReadDir(styleCSSDir)
	if err != nil {
		t.Fatalf("读取 %s 失败：%v——扫不到分片就等于整条围栏失明", styleCSSDir, err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	if len(names) == 0 {
		t.Fatalf("%s 一个分片都没有——围栏无从可数，判为失明", styleCSSDir)
	}
	sort.Strings(names)
	var all []cssZDecl
	for _, n := range names {
		b, err := os.ReadFile(filepath.Join(styleCSSDir, n))
		if err != nil {
			t.Fatalf("读取 %s/%s 失败：%v", styleCSSDir, n, err)
		}
		all = append(all, scanCSSZIndex(cssCommentsBlank(lf(string(b))), n)...)
	}
	if len(all) == 0 {
		t.Fatal("整目录一条 z-index 都没扫到——判据失明（正则或剥注释坏了），不许报绿")
	}
	return all
}

// dialogCeiling 取天花板那个数：必须恰好一条、且落在 04 那份里。
func dialogCeiling(t *testing.T, decls []cssZDecl) cssZDecl {
	t.Helper()
	var found []cssZDecl
	for _, d := range decls {
		if d.selector == dialogOverlaySel {
			found = append(found, d)
		}
	}
	if len(found) == 0 {
		t.Fatalf("%s 里找不到 %s 的 z-index：确认框又退回 .modal 的基线 50 了——"+
			"从比它高的宿主弹窗里点「删除/确认」会画在宿主底下，看不见也点不着", dialogCeilingCSS, dialogOverlaySel)
	}
	if len(found) > 1 {
		t.Fatalf("%s 声明了 %d 条 z-index（应为 1）：天花板有了第二处出处，改一处另一处还压在上面", dialogOverlaySel, len(found))
	}
	if found[0].z < 0 {
		t.Fatalf("%s 的 z-index 不是字面整数，没法比大小", dialogOverlaySel)
	}
	return found[0]
}

// TestDialogCeilingScannerBitesItself 先自证扫描器会咬，再谈判决。
// 三条都是这条判据的前提：咬得住「更高的吃点击层」、放过「不吃点击的层」、@media 里的规则
// 拿到的是自己的选择器（拿到「@media」那一串就点名点不到人）、注释里那句 z-index 不算数。
func TestDialogCeilingScannerBitesItself(t *testing.T) {
	src := cssCommentsBlank(`
/* z-index: 999999 这条写在注释里，不许被算进来 */
.a-host { position: fixed; z-index: 999999; }
.b-edges { position: fixed; z-index: 888888; pointer-events: none; }
@media (max-width: 900px) { .c-in-media { z-index: 777777; } }
.d-none { color: red; }
`)
	got := scanCSSZIndex(src, "probe.css")
	bySel := map[string]cssZDecl{}
	for _, d := range got {
		bySel[d.selector] = d
	}
	if len(got) != 3 {
		t.Fatalf("自检：夹具里应当扫出 3 条 z-index（注释里那条不算），实际 %d ——判据失明或把注释当成了代码", len(got))
	}
	if a, ok := bySel[".a-host"]; !ok || a.z != 999999 || a.clickFalse {
		t.Errorf("自检：.a-host 应当是「吃点击的超高层」，实际 %+v（%+v）", bySel[".a-host"], ok)
	}
	if b, ok := bySel[".b-edges"]; !ok || !b.clickFalse {
		t.Errorf("自检：.b-edges 带了 pointer-events:none，必须被认成不吃点击，实际 %+v", bySel[".b-edges"])
	}
	if c, ok := bySel[".c-in-media"]; !ok || c.z != 777777 {
		t.Errorf("自检：@media 里那条要拿到自己的选择器，实际 %+v（拿到的是 %q 就是点名点不到人）",
			bySel[".c-in-media"], bySel[".c-in-media"].selector)
	}
}

// TestDialogCeilingOutranksClickEatingLayers 全仓 style.css 里，比天花板更高又吃点击的规则
// 必须一条都不在（除 dialogZExempt 那张登记表，且登记表不许留死条目）。
func TestDialogCeilingOutranksClickEatingLayers(t *testing.T) {
	decls := allStyleCSSDecls(t)
	ceil := dialogCeiling(t, decls)
	hit := map[string]bool{}
	for _, d := range decls {
		if d.z < 0 {
			t.Errorf("%s:%d 的 %s 把 z-index 写成了非字面整数：这条比不了大小，改成字面数或把天花板挪到它上面",
				d.file, d.line, d.selector)
			continue
		}
		if d.z < ceil.z || d.selector == ceil.selector {
			continue
		}
		if d.clickFalse {
			continue // 不吃点击（无边框壳那八条缩放把手就是这一类）
		}
		if _, ok := dialogZExempt[d.selector]; ok {
			hit[d.selector] = true
			continue
		}
		t.Errorf("%s:%d 的 %s 写着 z-index %d，压过了确认框那一档 %d：从那张窗里点删除/确认会画在它底下，"+
			"看不见也点不着。要么降到天花板以下，要么在 dialogZExempt 里写清为什么两者不会同框",
			d.file, d.line, d.selector, d.z, ceil.z)
	}
	for sel, why := range dialogZExempt {
		if !hit[sel] {
			t.Errorf("登记表里 %s（理由：%s）此刻并不比天花板 %d 高：条目失效就删掉，留着就是死档", sel, why, ceil.z)
		}
	}
}

// TestDialogCeilingIsAboveTheKnownHosts 天花板必须真的高过那一族已知宿主（逐枚点名，不数个数）。
// 上面那条判的是「没有东西比它高」，这一条判的是「它自己没被人改小到宿主之下」——
// 只留前者会放过把 10002 改成 100 这种动作：全仓没人比它高，值表那张 122 却重新盖住了它。
func TestDialogCeilingIsAboveTheKnownHosts(t *testing.T) {
	decls := allStyleCSSDecls(t)
	ceil := dialogCeiling(t, decls)
	hosts := map[string]string{
		".qdrant-panel":     "120 那一档：Qdrant / 知识库面板里的那几枚删除",
		".modal.region":     "121 那一档：三张维护覆盖区（角色预设的删除住在这里）",
		"#modalModelTable":  "122 那一档：用户 2026-10-28 截图里那张值表",
		"#modalModelForm":   "123 那一档：值表的新建/编辑窗体",
		".fullscreen-modal": "9999 那一档：全屏文件弹窗（重命名 / 删文件 / 版式输入框）",
	}
	bySel := map[string]cssZDecl{}
	for _, d := range decls {
		if _, want := hosts[d.selector]; !want {
			continue
		}
		if prev, dup := bySel[d.selector]; dup {
			t.Fatalf("%s 声明了第二条 z-index（%s:%d 与 %s:%d）：那一档宿主有了第二个出处",
				d.selector, prev.file, prev.line, d.file, d.line)
		}
		bySel[d.selector] = d
	}
	for sel, why := range hosts {
		d, ok := bySel[sel]
		if !ok {
			t.Errorf("%s 不再声明 z-index：点名清单对不上了（它曾经是 %s），先确认那一档宿主还在不在", sel, why)
			continue
		}
		if d.z >= ceil.z {
			t.Errorf("%s 的 z-index %d 已经不低于天花板 %d：%s 里点确认又会看不见——"+
				"这一条与「没有东西比天花板高」那条判的是同一个洞的两半", sel, d.z, ceil.z, why)
		}
	}
}

// TestBothDialogBuildersCarryTheCeilingClass 两层对话框（confirmDialog / promptDialog）各自必须
// 真的挂上那一档类名，且 Escape 只收自己这一张。
//
// 逐函数判而不判全仓出现次数：只数个数会放过「改了 confirmDialog 忘了 promptDialog」——
// 那正是 2026-10-23 那条 promptDialog 没导出、模板库「新建目录」一点就 ReferenceError 的同族形状。
func TestBothDialogBuildersCarryTheCeilingClass(t *testing.T) {
	js := readRepoFile(t, dialogJSFile)
	for _, tc := range []struct {
		mark string
		what string
	}{
		{"function confirmDialog(msg) {", "确认框"},
		{"function promptDialog(msg, defaultVal) {", "输入框"},
	} {
		_, rest := cutAt(t, js, tc.mark, tc.what+"的函数头")
		body, _ := cutAt(t, rest, "\n  }", tc.what+"的函数收尾")
		if !strings.Contains(body, "className = 'modal dialog-overlay'") {
			t.Errorf("%s 那层遮罩没挂 dialog-overlay：它退回 .modal 的基线 50，从更高的宿主里点出来就画在宿主底下", tc.what)
		}
		if strings.Contains(body, "className = 'modal';") {
			t.Errorf("%s 里还留着 className = 'modal';：天花板那一档被换回去了", tc.what)
		}
		if !strings.Contains(body, "e.stopPropagation()") {
			t.Errorf("%s 的 Escape 不再 stopPropagation：bindModals 在 document 上那条「Esc 关掉所有 .modal」会连带把宿主窗一起关掉，"+
				"与库里「叠着那两层要各关各的」那条口径相反", tc.what)
		}
	}
}
