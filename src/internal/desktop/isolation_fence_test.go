package desktop

// 桌面壳的构建隔离围栏。
//
// 这一族要钉的性质只有一句：**不带 desktop 标签的构建里，一行 Wails 代码都不应该有**。
// 它破了不会立刻怎样 —— 今天的默认构建照样全绿，坏的是另外两件事：
//   - linux/mac 的 `go build` 当场失败（Wails 在那些平台上要 cgo + webkit2gtk，
//     而本仓库全线 CGO_ENABLED=0 交叉编译），坏在打包机上而不是坏在测试里；
//   - 「裸 go build 就能出可用的 exe」这条已经写进文档的口径不再成立。
//
// 而且这类漂移是**加文件**加出来的，不是改代码改出来的：谁哪天补一个直接引 Wails 的
// linux 实现文件，全仓没有一处会红。所以判据不能是「本包的文件都带着约束」，
// 只能是「整个 src 下引 Wails 的文件都带着能挡住默认构建的约束」。
//
// 两条判据的分工：第一条管越界，第二条管空集 —— 把 Wails 的导入全删掉，第一条在没有
// 落点时是恒真的，那时 go mod tidy 会把依赖收走，下次再加就变成无人看守的第一次。
//
// 本文件后面还钉着壳的四条形状（只递地址不供页面 / 两个动作归壳认领 / 退出把手与锁线程的
// 成对、桩与实现导出口同源 / 带回调的菜单项必须在下拉里）。放在一起是因为它们共用同一件
// 工具：判据都读源码，而且判定的都是「带标签才编得到的那一份」—— 后者拿不到运行期证据，
// 就只能静态钉，而静态钉要剥注释、要防空集恒真，这两条教训在上面那两条里已经交过学费了。

import (
	"bytes"
	"errors"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// wailsPkg 是判据认的「Wails 代码」的导入前缀（含它自己的子包）。
const wailsPkg = "github.com/wailsapp/"

// isolationTag 是那道门的名字。改名属于整族重构：标签一没，下面第一条判据就会把所有
// 「引了 Wails 但表达式里不含它」的文件一起报出来，不会悄悄失效。
const isolationTag = "desktop"

// 判「关掉标签之后还可能被编到」要枚举的平台维度。不必穷举全部 GOOS/GOARCH：
// 约束表达式里除了这三个系统和两种架构之外不会有别的字面量，任何漏标标签的文件
// 都会在某一格上被判定为可编译。
var (
	fenceGOOS   = []string{"windows", "linux", "darwin"}
	fenceGOARCH = []string{"amd64", "arm64"}
)

func srcRootOf(t *testing.T) string {
	t.Helper()
	p, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(p, "internal", "desktop")); err != nil {
		t.Fatalf("src 目录定位成了 %s：它下面没有 internal/desktop，判据没有落点", p)
	}
	return p
}

// buildConstraintOf 取出文件里那一条构建约束。返回 nil 表示没有约束（= 任何平台都编）。
func buildConstraintOf(src string) (constraint.Expr, error) {
	for _, line := range strings.Split(src, "\n") {
		l := strings.TrimSpace(line)
		if !constraint.IsGoBuild(l) && !constraint.IsPlusBuild(l) {
			continue
		}
		return constraint.Parse(l)
	}
	return nil, nil
}

// importsWails 精确回答「这份源码 import 了 Wails 吗」。
//
// 不用整文件 Contains：本包的说明文字里就有 "github.com/wailsapp/" 这样的字面量
// （还有这条围栏自己），拿子串判会把「文档提到」当成「代码依赖」，
// 于是任何一份写了 Wails 路径的 .go 都会被要求加构建约束 —— 那是围栏在瞎指挥。
func importsWails(path, src string) (bool, error) {
	if !strings.Contains(src, wailsPkg) {
		return false, nil
	}
	f, err := parser.ParseFile(token.NewFileSet(), path, src, parser.ImportsOnly)
	if err != nil {
		return false, err
	}
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return false, err
		}
		if strings.HasPrefix(p, wailsPkg) {
			return true, nil
		}
	}
	return false, nil
}

// TestWailsCodeStaysBehindTheIsolationTag 扫全仓：引 Wails 的文件必须在「不带标签时永不为真」的约束后面。
func TestWailsCodeStaysBehindTheIsolationTag(t *testing.T) {
	var checked int
	scanWailsFiles(t, func(rel string, expr constraint.Expr, _ string) {
		checked++
		if expr == nil {
			t.Errorf("%s 引了 Wails 却没有构建约束：它会进所有平台的构建", rel)
			return
		}
		if bad := firstBuildableWithoutTag(expr); bad != "" {
			t.Errorf("%s 引了 Wails，约束是 %s，但 %s 这一次不带 %s 标签也照样编到它：linux/mac 的交叉编译会当场死（Wails 在那些平台要 cgo）",
				rel, expr, bad, isolationTag)
		}
	})
	if checked == 0 {
		t.Fatal("全仓没有一个文件引 Wails：这条围栏没有落点时是恒真的，而依赖还挂在 go.mod 上。" +
			"要么壳的实现文件被删了，要么导入前缀改了（判据成了摆设）—— 两种都得先修这里")
	}
}

// TestShellImplementationIsReachableWithTheTag 阳性对照：带着标签时，那份实现确实编得到。
//
// 与上一条相反的方向。桩与实现的约束写成同一组、或者把实现的约束写反（`!desktop`），
// 第一条都抓不到：它的判据是「关掉标签还能不能编到」，而约束反了的文件关掉标签编不到、
// 于是被当成干净。这条用 desktop=true 再走一遍，专治那个方向。
func TestShellImplementationIsReachableWithTheTag(t *testing.T) {
	var hit int
	scanWailsFiles(t, func(rel string, expr constraint.Expr, _ string) {
		if expr == nil {
			return
		}
		if !expr.Eval(func(tag string) bool { return tag == isolationTag || tag == "windows" || tag == "amd64" }) {
			return
		}
		hit++
	})
	if hit == 0 {
		t.Errorf("没有任何一份 Wails 实现能在 %s 标签 + windows 下编到：桌面壳从此是空壳（只剩桩）", isolationTag)
	}
}

// 窗口这一侧由壳认领的两个动作：id ↔ 覆盖语句 成对。
//
// 为什么要成对着钉：tray.Dispatch 只看 Actions 里有没有闭包，不认「这是给托盘的还是给窗口的」。
// 覆盖那一行被删掉的话，菜单上那行字还在、还能点，只是从此走宿主给的那份动作 ——
// 「打开主界面」会去叫外部浏览器，「退出」会直接把进程杀掉而不关服务。两种都不报错。
var shellOwnsActions = []string{
	"case tray.IDOpenMain:", "actions.OpenMain = func",
	"case tray.IDQuit:", "actions.Quit = func",
}

// TestShellOverridesTheWindowSideActions 钉住上面那对覆盖确实写在实现里。
func TestShellOverridesTheWindowSideActions(t *testing.T) {
	var body strings.Builder
	scanWailsFiles(t, func(_ string, _ constraint.Expr, src string) {
		body.WriteString(codeOnly(t, "shell", src))
	})
	code := body.String()
	for i := 0; i < len(shellOwnsActions); i += 2 {
		id, override := shellOwnsActions[i], shellOwnsActions[i+1]
		if !strings.Contains(code, id) || !strings.Contains(code, override) {
			t.Errorf("壳的实现里 %q 与 %q 不成对：那一行菜单会照宿主给的动作走，而那是为托盘写的", id, override)
		}
	}
}

// firstBuildableWithoutTag 返回第一组「关掉隔离标签仍然成立」的平台组合，空串表示一组都没有。
//
// 刻意不按字符串形状比「有没有 windows && desktop 这个写法」：约束写成 `desktop && windows`
// 或 `(windows && desktop) || (desktop && linux)` 都合法，按字面比会把这些判成越界，
// 然后有人为了过测试把约束改回最土的一种 —— 围栏反而在教人写坏代码。
func firstBuildableWithoutTag(expr constraint.Expr) string {
	for _, goos := range fenceGOOS {
		for _, arch := range fenceGOARCH {
			ok := func(tag string) bool {
				if tag == isolationTag {
					return false
				}
				return tag == goos || tag == arch
			}
			if expr.Eval(ok) {
				return goos + "/" + arch
			}
		}
	}
	return ""
}

// codeOnly 剥掉所有注释，只留代码文本。
//
// 本包的说明文字里就写着「assetserver」「Assets」这些词：按整文件 Contains 判的话，
// 任何一次好心地把这段缘由写得更详细的改动都会把围栏打红 —— 那种红会让人去删注释，
// 而注释才是这条判据的出处。所以先剥注释再比。
func codeOnly(t *testing.T, name, src string) string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, parser.ParseComments)
	if err != nil {
		t.Fatalf("源码解析失败，无法剥掉注释：%v", err)
	}
	var b strings.Builder
	prev := 0
	for _, g := range f.Comments {
		start := fset.Position(g.Pos()).Offset
		b.WriteString(src[prev:start])
		prev = fset.Position(g.End()).Offset
	}
	b.WriteString(src[prev:])
	return b.String()
}

// scanWailsFiles 遍历 src 下所有引了 Wails 的 .go 文件，把（相对路径, 构建约束, 源码）交给回调。
func scanWailsFiles(t *testing.T, visit func(rel string, expr constraint.Expr, src string)) {
	t.Helper()
	root := srcRootOf(t)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		// 这条围栏扫的是**整棵 src/**，而 `go test ./...` 各包并行：别的包那些现建现删的临时
		// 夹具（tool/services 里的 `_tc_symtest` 那一类）完全可能在遍历途中消失。那是别的包的
		// 正常生命周期，不是本族的越界证据 ⇒ 只把「没了」这一种跳过去，其余照旧上抛。
		// 「于是什么都没扫到」另有各调用点上的空集正对照兜着，不会因此变成假绿。
		if errors.Is(err, fs.ErrNotExist) {
			if d != nil && d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		src := string(raw)
		uses, err := importsWails(path, src)
		if err != nil {
			// 解析不了的文件不参与判定，但必须说出来：静默跳过等于给坏文件发通行证。
			rel, _ := filepath.Rel(root, path)
			t.Errorf("%s 解析失败，无法判定它引没引 Wails：%v", rel, err)
			return nil
		}
		if !uses {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		expr, err := buildConstraintOf(src)
		if err != nil {
			t.Errorf("%s 的构建约束行解析不了：%v", rel, err)
			expr = nil
		}
		visit(rel, expr, src)
		return nil
	})
	if err != nil {
		t.Fatalf("扫 %s 失败：%v", root, err)
	}
}

// 壳供页面的方式：必须成立的语句，和必须不成立的语句。
//
// 分成两组是因为「不该出现」的东西没法用 Contains 的正例表达，而它恰恰是这条围栏的意义。
var (
	shellMustHave = []string{
		`location.replace(%q)`,           // 跳转交给页面自己的脚本
		`Handler: redirectHandler(spec)`, // 只挂 Handler，那份 HTML 由它现算
	}
	shellMustNot = []string{
		"http.Redirect(", // 302 在 WebView2 的自定义资源通道上不被执行：窗口停在空页上
		"Assets:",        // 挂了 Assets 就等于把前端嵌进 exe 由 assetserver 供 —— SSE 必死
	}
)

// TestShellHandsThePageOverInsteadOfServingIt 钉住「壳只递地址，不亲自供页面」。
//
// 这条比上面两条更贴近产品：违反它不会编译失败、不会 404，只是「回答写完才一次性显示」——
// 而那句话是本批开工前专门跑了一次探针去实测的性质（Wails 在 Windows 上给 handler 的
// responseWriter 只有一个 bytes.Buffer、没有 Flush）。它一旦被人改回去，全仓没有别处会知道，
// 所以钉在语句层面：注释里写多少遍「不要走 assetserver」都挡不住一次好心的重构。
func TestShellHandsThePageOverInsteadOfServingIt(t *testing.T) {
	var parts []string
	n := 0
	scanWailsFiles(t, func(rel string, _ constraint.Expr, src string) {
		n++
		// 逐份剥注释，不能拼起来再剥：两份源码接在一起不是一个合法的 Go 文件，
		// 解析一失败整条判据就失去落点（第一轮变异实测到的正是这里）。
		parts = append(parts, codeOnly(t, rel, src))
	})
	if n == 0 {
		t.Fatalf("没有一份引 Wails 的实现可查：这条围栏在没有落点时恒真（另一条围栏会先红，这里再钉一次口径）")
	}
	src := strings.Join(parts, "\n")
	for _, need := range shellMustHave {
		if !strings.Contains(src, need) {
			t.Errorf("壳的实现里少了 %q：窗口可能停在壳自己供的那一页上，逐 token 流会变成一次性", need)
		}
	}
	for _, bad := range shellMustNot {
		if strings.Contains(src, bad) {
			t.Errorf("壳的实现里出现了 %q：页面不能再由 assetserver 供（SSE 会被攒到结束才吐，见本包说明）", bad)
		}
	}
}

// pinnedAdjacency 是实现里必须**紧邻成对**出现的两句。
//
// 为什么不各自钉在场：
//   - setActiveShell(app) / defer setActiveShell(nil)：只剩前一句，窗口关了以后 RequestQuit
//     仍会去叫那个消息循环已经不在了的壳；只剩后一句，那个变量从来没人写过，于是 Ctrl+C
//     和托盘上的「退出」再也关不掉窗口。两种都不报错，只是进程留在原地。
//   - runtime.LockOSThread() / wails.Run：锁线程与开窗口之间插进别的语句，插进来的那句可能
//     又被换到另一条线程上（本文件顶上记的那条：窗口建在哪条线程，泵就得在同一条线程）。
//
// 判「紧邻」而不是「同一函数体内」：后者要靠切函数体，而 go/printer 之外的形状差异会让切法
// 比被测的代码更脆弱。两句之间只允许出现空行（注释已经剥掉了）。
var pinnedAdjacency = [][2]string{
	{"setActiveShell(app)", "defer setActiveShell(nil)"},
	{"runtime.LockOSThread()", "runErr := wails.Run("},
}

// TestShellQuitHandleLivesAndDiesWithTheWindow 钉住「退出把手随窗口同生同灭」与「锁线程贴着开窗口」。
func TestShellQuitHandleLivesAndDiesWithTheWindow(t *testing.T) {
	var code string
	scanWailsFiles(t, func(rel string, expr constraint.Expr, src string) {
		// 只看「带标签才编」的那一份实现：没有标签、或者无标签也编得到的文件，上面两条围栏
		// 已经报过了，在这里再报一次只会把归因搅浑。
		if expr == nil || firstBuildableWithoutTag(expr) != "" {
			return
		}
		code += codeOnly(t, rel, src) + "\n"
	})
	if code == "" {
		t.Fatal("没有一份带标签的壳实现可查：这条围栏在空集上恒真")
	}
	for _, p := range pinnedAdjacency {
		if !adjacentStatement(code, p[0], p[1]) {
			t.Errorf("实现里 %q 之后紧跟的不是 %q：这两句是同一个动作的两半，拆开就各自失效", p[0], p[1])
		}
	}
}

// adjacentStatement 判 a 那一整句之后的第一条非空语句以 b 开头。
func adjacentStatement(code, a, b string) bool {
	lines := strings.Split(code, "\n")
	for i := range lines {
		if strings.TrimSpace(lines[i]) != a {
			continue
		}
		for j := i + 1; j < len(lines); j++ {
			t := strings.TrimSpace(lines[j])
			if t == "" {
				continue
			}
			return strings.HasPrefix(t, b)
		}
		return false
	}
	return false
}

// TestShellReadiesTheHostOnlyWhenTheWindowStayedUp 窗口那一侧的控制台回执：先建立上下文、
// 再补那一刀 Ctrl+C、**只有没在退出时**才通知宿主。
//
// 宿主拿这个回执做的事是「把控制台那张黑窗收掉」（app 那边的接线见 window_cli.go）。
// 三条顺序各有其失效样子：
//   - 排在 `s.ctx = ctx` 之前：藏窗口那一路将来若用到上下文（例如弹个框），拿到的是 nil；
//   - 排在补刀之前 / 补刀之后不 return：Ctrl+C 落在建窗口那几百毫秒里时，窗口立刻就走，
//     而它后面紧跟的一句把用户唯一的线索（那张黑窗，以及印在上面的「收到停止信号」）收掉了 ——
//     表现是「按了没反应，进程还在」，与这一族要消灭的症状同名。
//
// 判据读的是带标签的那份实现，所以本文件顶上那条口径同样适用：无标签构建连这个文件都不编，
// 没有第二处能拦。
func TestShellReadiesTheHostOnlyWhenTheWindowStayedUp(t *testing.T) {
	rel := filepath.Join("internal", "desktop", "desktop_windows.go")
	raw, err := os.ReadFile(filepath.Join(srcRootOf(t), rel))
	if err != nil {
		t.Fatalf("读 %s 失败：%v", rel, err)
	}
	code := codeOnly(t, rel, string(raw))
	ctx := strings.Index(code, "s.ctx = ctx")
	guard := strings.Index(code, "if pending {")
	ready := strings.Index(code, "s.spec.OnReady()")
	if ctx < 0 || guard < 0 || ready < 0 {
		t.Fatalf("回执接线认不出：建上下文=%d 补刀守卫=%d 通知=%d", ctx, guard, ready)
	}
	if !(ctx < guard && guard < ready) {
		t.Errorf("通知宿主不再排在「建立上下文 + 补那一刀」之后（%d/%d/%d）", ctx, guard, ready)
	}
	// 补刀那条路必须**收口**，不能记一笔继续往下走：接着往下走的那一句就是通知。
	if !adjacentStatement(code, "wailsruntime.Quit(ctx)", "return") {
		t.Error("Quit 之后没有立刻 return：正在退出的窗口照样会通知宿主，于是控制台被一起藏掉")
	}
	// 空守卫不是装饰：spec 由宿主拼，而桩构建里 Run 直接返回 ErrUnsupported，
	// 谁忘了接 OnReady 就该什么都不做，而不是炸在 Wails 的启动回调里。
	if !strings.Contains(code, "if s.spec.OnReady != nil {") {
		t.Error("通知少了 nil 守卫：漏接线的代价变成整个服务崩在启动回调里")
	}
}

// menuAdds 是 Wails 那三个「往菜单里加一行、最后一参数是点击回调」的构造口。
var menuAdds = map[string]bool{"AddText": true, "AddCheckbox": true, "AddRadio": true}

// TestNativeMenuClicksHangUnderASubmenu 带点击回调的菜单项必须挂在**下拉里**，不能挂在根上。
//
// 这条的出处是真机：三行菜单原本直接 m.AddText(...) 摆在菜单栏的根上，开出来是三个写着
// 标签的空方块 —— 点开是空的，也点不动。原因在 Wails 自己的 Windows 前端里（
// internal/frontend/desktop/windows/menu.go 的 processMenu）：它对每个根项只做
// mainMenu.AddSubMenu(menuItem.Label) 这一步，OnClick 只在 processMenuItem 里接，
// 而 processMenuItem 只处理子项。也就是说根项上的 Click 被静默丢掉。
//
// 判据按 AST 走而不是按字面 Contains：`drop := m.AddSubmenu(x)` 之后 `drop.AddText(..., func(){})`
// 和 `m.AddText(..., func(){})` 在文本上都含 "AddText"，只有接收者分得清对错；而且链式写法
// `m.AddSubmenu(x).AddText(...)` 同样合法，按字面比会把它误伤。
//
// 同一处另用文本钉两个小事实（AddSubmenu 在场、Checked 那一行走 SetChecked）：文本钉的强度
// 远不如上面那条，之所以还是钉，是因为「勾丢了」这个后果只有把窗口开起来才看得见，
// 而无标签构建连那份文件都不编 —— 没有别的地方能拦。两条都**只问真的在拼菜单的那份文件**：
// 引了 Wails 却不造菜单的文件（第二个实现、对照夹具）里没有 SetChecked 是天经地义的，
// 按「凡引 Wails 者都要有 SetChecked」判会在一片不相干的落点上一起红 —— 台账的 A2 第一轮
// 抓到的正是这个，而且红的是对照轮，不是被测轮。
func TestNativeMenuClicksHangUnderASubmenu(t *testing.T) {
	var seen, assemblers int
	scanWailsFiles(t, func(rel string, expr constraint.Expr, src string) {
		if expr == nil || firstBuildableWithoutTag(expr) != "" {
			return
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, rel, src, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败：%v", rel, err)
		}
		var adds int
		ast.Inspect(f, func(n ast.Node) bool {
			fn, ok := n.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				return true
			}
			adds += clickBearingAdds(t, fset, fn)
			return true
		})
		if adds == 0 {
			return
		}
		seen += adds
		assemblers++
		code := codeOnly(t, rel, src)
		if !strings.Contains(code, ".AddSubmenu(") {
			t.Errorf("%s 往菜单里加了带回调的行，却没有一处 AddSubmenu：那些行全摆在菜单栏的根上", rel)
		}
		if !strings.Contains(code, ".SetChecked(") {
			t.Errorf("%s 里没有 SetChecked：托盘那行开机自启有勾，窗口这一行没有勾 —— 两张脸对同一件事说假话", rel)
		}
	})
	if seen == 0 {
		t.Fatal("实现里一个带点击回调的菜单项都没有：这条围栏在空集上恒真")
	}
	if assemblers == 0 {
		t.Fatalf("有 %d 条带回调的加行，却没有一份文件被认成在拼菜单：上面两条文本判据没有落点", seen)
	}
}

// clickBearingAdds 检查这一个函数里所有「带闭包回调的加行」，返回找到的条数。
//
// 每个函数单独算一遍悬挂点：菜单只可能在一个函数里拼装，把范围收到函数内可以避免
// 别的函数里同名的局部变量把判定带偏。
func clickBearingAdds(t *testing.T, fset *token.FileSet, fn *ast.FuncDecl) int {
	// 先从赋值里挑出「由 AddSubmenu 得来的变量名」。
	handles := map[string]bool{}
	var adds []*ast.CallExpr
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if ok {
			for i, rhs := range as.Rhs {
				if !isMenuCall(rhs, "AddSubmenu") {
					continue
				}
				if i < len(as.Lhs) {
					if id, ok := as.Lhs[i].(*ast.Ident); ok {
						handles[id.Name] = true
					}
				}
			}
			return true
		}
		if call, ok := n.(*ast.CallExpr); ok && isMenuAddWithClick(call) {
			adds = append(adds, call)
		}
		return true
	})
	for _, call := range adds {
		if hangsUnderSubmenu(call, handles) {
			continue
		}
		t.Errorf("%s 的加行挂在菜单栏的根上：Wails 只给下拉里的项接 OnClick，这一行点下去不会有反应（真机形状：写着标签的空方块）",
			renderExpr(fset, call))
	}
	return len(adds)
}

// isMenuCall 判一个表达式是不是 `任意接收者.<name>(...)`。
func isMenuCall(x ast.Expr, name string) bool {
	call, ok := x.(*ast.CallExpr)
	if !ok {
		return false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	return ok && sel.Sel.Name == name
}

// isMenuAddWithClick 判一条加行是否带着点击闭包 —— 只有带回调的那些错了才真的看不见后果。
func isMenuAddWithClick(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || !menuAdds[sel.Sel.Name] {
		return false
	}
	for _, a := range call.Args {
		if _, ok := a.(*ast.FuncLit); ok {
			return true
		}
	}
	return false
}

// hangsUnderSubmenu 判接收者是「当场开出来的下拉」还是「存过变量的下拉」。
func hangsUnderSubmenu(call *ast.CallExpr, handles map[string]bool) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return false
	}
	if isMenuCall(sel.X, "AddSubmenu") {
		return true
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && handles[id.Name]
}

func renderExpr(fset *token.FileSet, x ast.Expr) string {
	var b bytes.Buffer
	if err := printer.Fprint(&b, fset, x); err != nil {
		return "<无法打印>"
	}
	return b.String()
}

// TestShellMeasuresForegroundInsteadOfAssumingIt 「窗口显示出来了」与「用户看见它了」必须分开答，
// 而后者必须是**量出来的**。
//
// 这一格钉的是 #54 那个谎不会再回来。原来的形状是 `wailsruntime.WindowShow(ctx)` 之后无条件
// `return true`：Wails 内部那一次 SetForegroundWindow 的返回值它自己不看（v2.16 frontend.go），
// 于是被 Windows 前台锁拒掉时，本包仍然报告成功，一路传到第二个实例的日志里就成了
// 「已把那个实例的窗口带回前台」—— 而屏幕上什么都没变。真机实测到的正是这个。
//
// 判据按文件名点名两份，而不是走 scanWailsFiles：量前台的那一份**不引 Wails**（它只碰 user32），
// 那条扫描根本走不到它。两份都读剥掉注释之后的源码；无标签构建连这两份文件都不编，没有别处能拦。
//
// 四条判据各管一个失效方向：
//   - show() 的返回语句整条钉住：第二格必须来自 raiseToForeground()，写死 true 或漏掉都算红；
//   - 「已经在前台就不必再动」那道短路必须排在抢前台之前：少了它，每一次唤醒都白调一次
//     SetForegroundWindow，而那次调用在已经成功的情形下反而可能把焦点抖一下；
//   - 抢前台那一句必须**同时**量返回值与量前台是谁：只看返回值不够（系统在「决定只闪一下」
//     那几档里也给 TRUE），只看前台是谁则读不出「我们到底有没有试过」；
//   - 失败那一步必须闪任务栏，且排在收口之前：那是用户手上唯一剩下的线索，
//     少了它，这一次失败在屏幕上就完全没有痕迹（回到「双击了，什么都没发生」）。
func TestShellMeasuresForegroundInsteadOfAssumingIt(t *testing.T) {
	code := taggedShellCode(t)
	if !strings.Contains(code, "return RevealResult{Shown: true, Foreground: raiseToForeground()}") {
		t.Error("show() 不再按「显示出来了 + 有没有真的到前台」两格回答：前台锁拒绝会被读成成功，" +
			"而那是 #54 的原身")
	}
	body := funcBodyOf(t, code, "func raiseToForeground() bool {")
	// 「已经在前台就不必再动」必须排在自己抢一次之前：反过来的话每一次唤醒都白调一次
	// SetForegroundWindow，而那次调用在已经成功的情形下反而可能把焦点抖一下。
	guard := strings.Index(body, "if foregroundWindow() == hwnd {")
	raise := strings.Index(body, "if setForegroundWindow(hwnd) && foregroundWindow() == hwnd {")
	if guard < 0 || raise < 0 {
		t.Fatalf("量前台的两句话认不出来了（短路=%d 抢前台=%d）：%s", guard, raise, body)
	}
	if guard > raise {
		t.Errorf("「已经在前台」那道短路排到了抢前台之后（%d > %d）：%s", guard, raise, body)
	}
	// 抢不到那一步：闪任务栏必须**紧跟着**收口。判紧邻而不是判在场 —— 函数体里另有两处
	// `return false`（找不到自己的窗口、以及闪完之后），按在场判的话「闪那一句被挪到别的分支里」
	// 这种改法照样全绿，而屏幕上从此没有任何痕迹。
	if !adjacentStatement(body, "flashTaskbar(hwnd)", "return false") {
		t.Errorf("抢不到前台之后没有紧跟着闪任务栏再收口：%s", body)
	}
}

// taggedShellFiles 是「带 desktop 标签才编得到」的那几份实现，按文件名点名。
//
// 不用 scanWailsFiles 的理由写在上面那条用例里：这一族里最要紧的一份（量前台的那一份）
// 压根不引 Wails。新增实现文件时要记得登记进来 —— 漏登记的后果是那一份没有围栏，
// 而不是围栏变红，所以这里同时钉一条「份数不许少于二」。
var taggedShellFiles = []string{
	filepath.Join("internal", "desktop", "desktop_windows.go"),
	filepath.Join("internal", "desktop", "foreground_windows.go"),
}

func taggedShellCode(t *testing.T) string {
	t.Helper()
	root := srcRootOf(t)
	var code string
	for _, rel := range taggedShellFiles {
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("读 %s 失败：%v", rel, err)
		}
		code += codeOnly(t, rel, string(raw)) + "\n"
	}
	if len(taggedShellFiles) < 2 {
		t.Fatal("带标签的实现只剩一份：量前台那一份没了，这条围栏就没有落点")
	}
	return code
}

// funcBodyOf 从一份源码里切出某个函数的函数体（按 gofmt 的形状：收在那个顶格的右花括号上）。
//
// 之所以要切而不是整份文件找：本包别处也写着 flashTaskbar / setForegroundWindow 这些名字
// （定义就在隔壁），整份文件里的先后顺序证明不了「在那一个函数里」的顺序。
func funcBodyOf(t *testing.T, code, header string) string {
	t.Helper()
	i := strings.Index(code, header)
	if i < 0 {
		t.Fatalf("找不到 %s：那一格函数没了，而它的判据全在下面几条里", header)
	}
	rest := code[i+len(header):]
	j := strings.Index(rest, "\n}")
	if j < 0 {
		t.Fatalf("%s 的函数体切不出来（没有顶格的右花括号）", header)
	}
	return rest[:j]
}

// TestStubNeverClaimsAForeground 桩那一份必须回零值：Shown 与 Foreground 都为假。
//
// 无壳构建里 Shown 为假是有用例的（TestRevealIsFalseWhenNoWindowIsAlive 两个构建都跑），
// 但 Foreground 那一格只有在桩写成 `RevealResult{Foreground: true}` 这种形状时才有人答错，
// 而那种写法编译得过、也不被任何一条运行期用例照到（调用方只在 Shown 为真时才读它）。
// 判据按 AST 走：函数体只许是一条 return 一个**空的** composite literal。
func TestStubNeverClaimsAForeground(t *testing.T) {
	rel := filepath.Join("internal", "desktop", "desktop_stub.go")
	raw, err := os.ReadFile(filepath.Join(srcRootOf(t), rel))
	if err != nil {
		t.Fatalf("读 %s 失败：%v", rel, err)
	}
	f, err := parser.ParseFile(token.NewFileSet(), rel, string(raw), 0)
	if err != nil {
		t.Fatalf("解析 %s 失败：%v", rel, err)
	}
	var found bool
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || fn.Name.Name != "Reveal" {
			continue
		}
		found = true
		if fn.Body == nil || len(fn.Body.List) != 1 {
			t.Errorf("%s 的 Reveal 不是一句 return：无壳构建里这一格不该有别的判断", rel)
			continue
		}
		ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
		if !ok || len(ret.Results) != 1 {
			t.Errorf("%s 的 Reveal 不是「return 一个值」：%s", rel, typeTextOf(ret))
			continue
		}
		lit, ok := ret.Results[0].(*ast.CompositeLit)
		if !ok || len(lit.Elts) != 0 {
			t.Errorf("%s 的 Reveal 回的不是零值：%s（无壳构建里说「抢到前台了」是凭空说的）",
				rel, typeTextOf(ret))
		}
	}
	if !found {
		t.Errorf("%s 里没有 Reveal：桩与实现的导出口少一半", rel)
	}
}

// shellDualFiles 是同一个导出口的两份实现：带标签的那份真开窗，另一份只回 ErrUnsupported。
//
// 桩不引 Wails，所以 scanWailsFiles 走不到它 —— 这一条判据要按名字点名两个文件。
var shellDualFiles = []string{
	filepath.Join("internal", "desktop", "desktop_windows.go"),
	filepath.Join("internal", "desktop", "desktop_stub.go"),
}

// TestShellStubAndImplShareOneSurface 桩与实现必须导出同一组签名。
//
// 为什么非要有这条：两个文件被互斥的构建标签隔开，任何一次 go build / go test 都只编到其中
// 一份，所以「一边改了签名另一边没改」在默认构建里是**绿的**。红的时候在打包机上，而且报的是
// 调用方（internal/app）里类型对不上 —— 离真正改坏的那一处隔了一个包。
//
// 比的是签名不是行为：桩本来就该只做校验那一件事，要求它的函数体与实现对齐是另一回事。
func TestShellStubAndImplShareOneSurface(t *testing.T) {
	root := srcRootOf(t)
	var got []map[string]string
	for _, rel := range shellDualFiles {
		raw, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("读 %s 失败：%v（两份对照物少一份，这条判据就没有落点了）", rel, err)
		}
		got = append(got, exportedFuncSigs(t, rel, string(raw)))
	}
	impl, stub := got[0], got[1]
	if len(impl) == 0 {
		t.Fatal("实现一份导出口都没有：空集会让下面两条判据同时恒真")
	}
	for name, sig := range impl {
		other, ok := stub[name]
		if !ok {
			t.Errorf("桩里没有 %s：无壳构建下调用方连编译都过不去", name)
			continue
		}
		if other != sig {
			t.Errorf("导出口 %s 两边签名不同（实现 %q / 桩 %q）：一次构建只编到一份，所以只有打包时会红", name, sig, other)
		}
	}
	for name := range stub {
		if _, ok := impl[name]; !ok {
			t.Errorf("桩多导出了 %s：调用方会以为两张构建下都有这个入口", name)
		}
	}
}

// TestShellBuiltAnswersOnlyTheBuildShape 钉住「这次的构建带不带壳」那一份事实的两半。
//
// 这个出口今天只有一个读者：app 那侧「裸启动（在资源管理器里双击图标）默认开一个窗口」的
// 那条默认。它答错的两个方向都不报错，而后果不对称：
//   - 桩那一份回真 ⇒ 无壳构建的裸启动会认定「窗口这一族在」，于是登录项里被登记进一条
//     `--window`（desktopFlagsOf 记的是「这一进程与开机默认不同的那一面」，而一个从来没
//     开起来的窗口正是这么一条差异）。下一次开机起来的仍是
//     没有窗口的后台服务，而界面上那个开关在登记的那一刻明明是绿的 —— 与 #37 那一族要治的
//     「开机起来一个什么脸都没有的服务」是同一类谎，只是方向反过来。
//   - 实现那一份回假 ⇒ 双击图标从此不出窗口，这一族存在的理由就此消失，而全仓只有这里知道。
//
// 判据走 AST 而不是文本：函数体只许是一条 `return <布尔字面量>`。写成 `return x != 0`
// 那种「看着像常量」的形状一律算不通过 —— 这一格里没有别的事实可以掺进来。
func TestShellBuiltAnswersOnlyTheBuildShape(t *testing.T) {
	want := []struct {
		rel   string
		value bool
	}{
		{filepath.Join("internal", "desktop", "desktop_windows.go"), true},
		{filepath.Join("internal", "desktop", "desktop_stub.go"), false},
	}
	root := srcRootOf(t)
	for _, tc := range want {
		raw, err := os.ReadFile(filepath.Join(root, tc.rel))
		if err != nil {
			t.Fatalf("读 %s 失败：%v", tc.rel, err)
		}
		f, err := parser.ParseFile(token.NewFileSet(), tc.rel, string(raw), 0)
		if err != nil {
			t.Fatalf("解析 %s 失败：%v", tc.rel, err)
		}
		var found bool
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Name.Name != "ShellBuilt" {
				continue
			}
			found = true
			if fn.Body == nil || len(fn.Body.List) != 1 {
				t.Errorf("%s 的 ShellBuilt 不是一句 return：这一格答的是构建形状，不该有别的判断", tc.rel)
				continue
			}
			ret, ok := fn.Body.List[0].(*ast.ReturnStmt)
			if !ok || len(ret.Results) != 1 {
				t.Errorf("%s 的 ShellBuilt 不是「return 一个值」：%s", tc.rel, typeTextOf(ret))
				continue
			}
			lit, ok := ret.Results[0].(*ast.Ident)
			if !ok || (lit.Name != "true" && lit.Name != "false") {
				t.Errorf("%s 的 ShellBuilt 回的不是布尔字面量：%s", tc.rel, typeTextOf(ret))
				continue
			}
			if (lit.Name == "true") != tc.value {
				t.Errorf("%s 的 ShellBuilt 回 %s：带标签那份要真、桩那份要假，反了的构建会在登录项里撒谎", tc.rel, lit.Name)
			}
		}
		if !found {
			t.Errorf("%s 里没有 ShellBuilt：桩与实现少一半导出口（同源那条判据也会红，这一格管的是它自己那份答案）", tc.rel)
		}
	}
}

// typeTextOf 把一段 AST 打成可读文本，只用于报错文案。
func typeTextOf(node ast.Node) string {
	var b bytes.Buffer
	_ = printer.Fprint(&b, token.NewFileSet(), node)
	if b.Len() == 0 {
		return "<空>"
	}
	return b.String()
}

// exportedFuncSigs 收一份文件里顶层（无接收者）导出函数的签名，形状如 "Run(Spec) error"。
//
// 刻意不含参数名：实现写 spec、桩写 s，对调用方毫无差别，把这种差别报成红只会教人去抄字面。
func exportedFuncSigs(t *testing.T, name, src string) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, src, 0)
	if err != nil {
		t.Fatalf("解析 %s 失败：%v", name, err)
	}
	out := map[string]string{}
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv != nil || !fn.Name.IsExported() {
			continue
		}
		out[fn.Name.Name] = signatureOf(fset, fn)
	}
	return out
}

// signatureOf 按位置展开参数与结果（`a, b int` 记成两个 int），这样改名与合并写法都不影响比对。
func signatureOf(fset *token.FileSet, fn *ast.FuncDecl) string {
	var b bytes.Buffer
	b.WriteString(fn.Name.Name)
	b.WriteString("(")
	if fn.Type.Params != nil {
		b.WriteString(joinTypes(fset, fn.Type.Params.List, ", "))
	}
	b.WriteString(")")
	if fn.Type.Results != nil && len(fn.Type.Results.List) > 0 {
		b.WriteString(" ")
		if len(fn.Type.Results.List) == 1 && len(fn.Type.Results.List[0].Names) <= 1 {
			b.WriteString(typeText(fset, fn.Type.Results.List[0].Type))
		} else {
			b.WriteString("(" + joinTypes(fset, fn.Type.Results.List, ", ") + ")")
		}
	}
	return b.String()
}

func joinTypes(fset *token.FileSet, fields []*ast.Field, sep string) string {
	var parts []string
	for _, fl := range fields {
		n := len(fl.Names)
		if n == 0 {
			n = 1
		}
		for i := 0; i < n; i++ {
			parts = append(parts, typeText(fset, fl.Type))
		}
	}
	return strings.Join(parts, sep)
}

func typeText(fset *token.FileSet, x ast.Expr) string {
	var b bytes.Buffer
	if err := printer.Fprint(&b, fset, x); err != nil {
		return "<无法打印>"
	}
	return b.String()
}
