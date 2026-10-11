package common

// #91 的整类围栏：任何用 exec.CommandContext 拉外部进程的地方，都必须在把进程拉起来之前
// 给它设上 WaitDelay。
//
// 为什么这条规矩值得整类钉一遍而不是各包各钉：漏掉它的那个形状**不会编译失败、不会让任何
// 单包用例变红**，只在用户按下「停止」或等一次超时的某一分钟里显形 —— 而那时屏幕上是没有任何
// 解释的。CommandContext 到点只 Kill 直接子进程；真正让 cmd.Wait() 回不来的是**还握着输出管道
// 写端的孙子**（browserexec 的 python/uvx 起的浏览器、git 的凭据管理器与 fsmonitor、任何
// 一个 fork 出去没跟着退的 helper）。Wait 不返回 ⇒ 「超时」「已取消」那两句人话永远说不出口，
// 调用方手里那格 worker 闸门、sem 名额和产出窗口一起吊死。
//
// 本机实测（探针 scratch/brkill/probe.go）：不设 WaitDelay 时 20 秒过去 Wait 还没返回；
// 设成 2s 后 4s 内返回且已收集的输出一个字节不少。
//
// 为什么放在 common 而不是各包自己写一份：判据是整类的，各包各钉会各写一份扫描器，
// 而每一份都可能只看得见自己那个文件（#89 的教训：整类判据不许缩回单文件判据）。
//
// 为什么必须用语法树：这一族的注释里就写着「补 WaitDelay」这样的字样，用 grep 判在不在
// 会被注释喂出假绿。解析一律 mode 0，注释进不了语法树。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// 两道下限闸门：靶子名单是**扫出来的**而不是写死的（写死的清单会被以后少登记一份悄悄缩回去），
// 但扫描本身必须能喊瞎 —— 读不到源码、路径写错、解析全失败都会让这类围栏永绿。
const (
	minDrainFiles = 6   // 现在带 CommandContext 的非测试文件数（browserexec/filesnap×2/tool.impl×2/kernel/e2erun）
	minDrainSites = 9   // 同名变量可以在一份文件里出现两次，按**绑定处**计而不是按文件计
	minScannedGo  = 100 // 整套 internal/ 的非测试 .go 数量下限
)

// drainHit 是一处带位置的记录：某个变量名上的 WaitDelay 赋值，或某次真正拉起进程的调用。
type drainHit struct {
	name string
	pos  token.Pos
}

// drainSite 是一处 `x := exec.CommandContext(...)` 绑定，配上归属于它的那一次运行。
type drainSite struct {
	file    string
	name    string
	bindPos token.Pos
	setPos  token.Pos // 没有赋值时为 NoPos
	runPos  token.Pos // 没有 Start/Run/Output 时为 NoPos
}

// nextDrainHit 找归属于绑定 (name, bindPos) 的那一处命中：位置在它之后，且早于下一处同名绑定。
//
// 按位置区间归属而不是按变量名建索引：browserexec 的两条 spawn 路径**都叫 ecmd**。
// 拿名字当 key 会把两处并成一处，「每一处都带上限」当场退化成「至少有一处带上限」——
// 那种围栏少改一处也不会喊。
func nextDrainHit(hits []drainHit, binds []drainHit, name string, bindPos token.Pos) token.Pos {
	var best token.Pos
	nextBind := token.Pos(int(^uint(0) >> 1))
	for _, b := range binds {
		if b.name == name && b.pos > bindPos && b.pos < nextBind {
			nextBind = b.pos
		}
	}
	for _, h := range hits {
		if h.name != name || h.pos <= bindPos || h.pos >= nextBind {
			continue
		}
		if best == token.NoPos || h.pos < best {
			best = h.pos
		}
	}
	return best
}

// drainSitesIn 扫一份文件里的所有 CommandContext 绑定。
func drainSitesIn(t *testing.T, root, rel string) []drainSite {
	t.Helper()
	fset := token.NewFileSet()
	root0, err := parser.ParseFile(fset, filepath.Join(root, filepath.FromSlash(rel)), nil, 0)
	if err != nil {
		t.Fatalf("解析 %s 失败：%v", rel, err)
	}
	var binds, sets, runs []drainHit
	ast.Inspect(root0, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.AssignStmt:
			// 绑定：`cmd := exec.CommandContext(...)` 或 `cmd, err := exec.CommandContext(...)`
			if x.Tok == token.DEFINE && len(x.Rhs) == 1 && len(x.Lhs) >= 1 {
				if call, ok := x.Rhs[0].(*ast.CallExpr); ok {
					if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "CommandContext" {
						if id, ok := x.Lhs[0].(*ast.Ident); ok {
							binds = append(binds, drainHit{id.Name, id.Pos()})
						}
					}
				}
			}
			// 赋值：`cmd.WaitDelay = …`
			if x.Tok == token.ASSIGN && len(x.Lhs) == 1 {
				if sel, ok := x.Lhs[0].(*ast.SelectorExpr); ok && sel.Sel.Name == "WaitDelay" {
					if id, ok := sel.X.(*ast.Ident); ok {
						sets = append(sets, drainHit{id.Name, x.Pos()})
					}
				}
			}
		case *ast.CallExpr:
			// 拉起：Start / Run / Output / CombinedOutput
			if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
				switch sel.Sel.Name {
				case "Start", "Run", "Output", "CombinedOutput":
					if id, ok := sel.X.(*ast.Ident); ok {
						runs = append(runs, drainHit{id.Name, x.Pos()})
					}
				}
			}
		}
		return true
	})
	var out []drainSite
	for _, b := range binds {
		out = append(out, drainSite{
			file:    rel,
			name:    b.name,
			bindPos: b.pos,
			setPos:  nextDrainHit(sets, binds, b.name, b.pos),
			runPos:  nextDrainHit(runs, binds, b.name, b.pos),
		})
	}
	return out
}

// internalGoFiles 列出 src/internal 下所有非测试 .go（相对 src/ 的斜杠路径）。
func internalGoFiles(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, e := filepath.Rel(root, p)
		if e != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if strings.HasSuffix(rel, ".go") && !strings.HasSuffix(rel, "_test.go") {
			files = append(files, rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("扫描 src/internal 失败：%v", err)
	}
	return files
}

// TestFenceEveryCommandContextCarriesWaitDelay 整类判据：每一处 CommandContext 都在拉起之前带上 WaitDelay。
func TestFenceEveryCommandContextCarriesWaitDelay(t *testing.T) {
	root, err := filepath.Abs("../..") // 模块根 = src/
	if err != nil {
		t.Fatalf("定位模块根失败：%v", err)
	}
	files := internalGoFiles(t, root)
	if len(files) < minScannedGo {
		t.Fatalf("整套 internal 只扫到 %d 个非测试 .go：扫描器已经失明（别改下限，查 WalkDir 的选路）", len(files))
	}
	var sites []drainSite
	siteFiles := map[string]bool{}
	for _, rel := range files {
		raw, e := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if e != nil {
			continue
		}
		// 先用「剥掉注释的正文」挑出候选文件（省下一份文件一次的解析），再用语法树判。
		if !strings.Contains(stripCommentsForFence(string(raw)), "exec.CommandContext(") {
			continue
		}
		got := drainSitesIn(t, root, rel)
		if len(got) == 0 {
			t.Errorf("%s 正文里写着 exec.CommandContext，语法树里却扫不出绑定：这条围栏在那份文件上失明", rel)
			continue
		}
		siteFiles[rel] = true
		sites = append(sites, got...)
	}
	if len(siteFiles) < minDrainFiles {
		t.Fatalf("只认到 %d 份带 CommandContext 的文件（下限 %d）：判据已经退回逐文件", len(siteFiles), minDrainFiles)
	}
	if len(sites) < minDrainSites {
		t.Fatalf("只扫到 %d 处 CommandContext 绑定（下限 %d）：某一处大概改名成 exec.Command 了", len(sites), minDrainSites)
	}
	for _, s := range sites {
		switch {
		case s.setPos == token.NoPos:
			t.Errorf("%s 的 %s 没设 WaitDelay：一次「直接子进程已退、孙子还握着管道」就能让那句超时永远说不出口", s.file, s.name)
		case s.runPos != token.NoPos && s.setPos > s.runPos:
			t.Errorf("%s 的 %s 把 WaitDelay 赋在 Start/Run/Output 之后：那一次运行读不到它", s.file, s.name)
		}
	}
}

// declaredDrainWaits 找 `var xxxDrainWait = N * time.Unit` 这一种声明。
//
// 只认这一族的名字（以 DrainWait 结尾）：kernel 那条叫 interpProbeWaitDelay、e2erun 那条吃配置里的
// graceMs，它们是各自族里已经立过的判据，混进来只会让这条闸门去管别人的账。
func declaredDrainWaits(t *testing.T, root string, files []string) map[string]time.Duration {
	got := map[string]time.Duration{}
	for _, rel := range files {
		fset := token.NewFileSet()
		parsed, err := parser.ParseFile(fset, filepath.Join(root, filepath.FromSlash(rel)), nil, 0)
		if err != nil {
			continue // 非 Go 文件或平台排除的，交给整类扫描那一格去喊
		}
		for _, d := range parsed.Decls {
			gd, ok := d.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok || len(vs.Names) != 1 || len(vs.Values) != 1 {
					continue
				}
				name := vs.Names[0].Name
				if !strings.HasSuffix(name, "DrainWait") {
					continue
				}
				bin, ok := vs.Values[0].(*ast.BinaryExpr)
				if !ok || bin.Op != token.MUL {
					continue
				}
				lit, ok := bin.X.(*ast.BasicLit)
				if !ok {
					continue
				}
				n, err := strconv.Atoi(lit.Value)
				if err != nil {
					continue
				}
				sel, ok := bin.Y.(*ast.SelectorExpr)
				if !ok {
					continue
				}
				unit, known := map[string]time.Duration{
					"Millisecond": time.Millisecond,
					"Second":      time.Second,
					"Minute":      time.Minute,
				}[sel.Sel.Name]
				if !known {
					continue
				}
				got[name] = time.Duration(n) * unit
			}
		}
	}
	return got
}

// TestFenceDrainWaitBudgetsAreExitSized 钉出厂值本身。
//
// 上限被调成 1ms 时，两个包里的行为用例照样全绿（它们自己会临时改小）—— 故出厂值只能静态量。
// 闸门留足余量（同 #89 那条「不许贴着量」）：短于一秒会误伤「还在正常输出中的进程」，
// 长过十秒就不是给退出序列兜底而是自己变成卡顿。
func TestFenceDrainWaitBudgetsAreExitSized(t *testing.T) {
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatalf("定位模块根失败：%v", err)
	}
	got := declaredDrainWaits(t, root, internalGoFiles(t, root))
	if len(got) < 3 {
		t.Fatalf("只认到 %d 个 *DrainWait 出厂值（应为 3：procDrainWait / gitDrainWait / subprocDrainWait）：声明形状一改这条闸门就失明", len(got))
	}
	for name, d := range got {
		if d < time.Second || d > 10*time.Second {
			t.Errorf("%s = %s：一个「进程已退、管道没退」的等待既不该短到一秒内就丢输出，也不该长到让退出序列看起来卡死", name, d)
		}
	}
}

// ── 子进程不许接到本进程的标准句柄上 ────────────────────────────────
//
// 这一格与上面那两格同族（都是 spawn 侧的整类判据），钉的是另一件事：任何 `cmd.Stdout = …`
// 都不许把 os.Stdout / os.Stderr / os.Stdin 交出去。
//
// 后果不是「多一张窗」，是**拉不起进程**。交付的 exe 是 GUI 子系统（-H=windowsgui），双击起来时
// 那两个句柄压根无效（GetStdHandle 回 0），把它们塞进 STARTUPINFO 会让 CreateProcess 直接失败
// （"The handle is invalid."）。2026-10-07 现场就是这一条：browserexec 的下载进度接到 os.Stdout 上，
// 于是「本地 Chromium 缺失」永远补不上，而日志里只剩一句「自动下载异常」—— 真正的失败原因
// （句柄无效）被吞在 err 里，看着像网络问题。
//
// 为什么只扫 src/internal 而连 src/cmd 一起放过：cmd/ 下那几份是开发态的二进制，照旧带控制台，
// 把子进程的输出接到自己 stdout 上正是它们该做的事。判据要划在「会被交付出去的那一半」上。
//
// 为什么用语法树而不是 grep：`os.Stdout` 这四个字在本仓的注释与测试里出现很多次，而这一族判的是
// **赋值右值**。文本查既会假红（注释），也会假绿（`cmd.Stdout = getSink()` 这种间接写法查不出来
// —— 那一类交给下面那条下限闸喊：右值不是 os.* 的赋值必须仍然被扫到，扫不到就是规则写窄了）。

// minStdSinkSites 是 internal/ 下 `.Stdout`/`.Stderr`/`.Stdin` 赋值的下限（现在 20 处，
// 分布在 bg/impl、filesnap×2、loop/e2erun、loop/nodes/kernel、browserexec×2、tool/impl×3、wechat）。
// 它是这一格的**正向对照**：这些赋值绝大多数是合法的（接到 bytes.Buffer / lineWriter 上），
// 一处都扫不到就说明规则认不出这个形状，那时「零违规」是假绿。
const minStdSinkSites = 15

// TestNoChildProcessIsWiredToOurStdHandles 整类判据：没有一处子进程的 std 字段指着本进程的句柄。
func TestNoChildProcessIsWiredToOurStdHandles(t *testing.T) {
	root, err := filepath.Abs("../..") // 模块根 = src/
	if err != nil {
		t.Fatalf("定位模块根失败：%v", err)
	}
	files := internalGoFiles(t, root)
	if len(files) < minScannedGo {
		t.Fatalf("整套 internal 只扫到 %d 个非测试 .go：扫描器已经失明", len(files))
	}
	stdFields := map[string]bool{"Stdout": true, "Stderr": true, "Stdin": true}
	isOurStdHandle := func(e ast.Expr) string {
		sel, ok := e.(*ast.SelectorExpr)
		if !ok {
			return ""
		}
		pkg, ok := sel.X.(*ast.Ident)
		if !ok || pkg.Name != "os" || !stdFields[sel.Sel.Name] {
			return ""
		}
		return "os." + sel.Sel.Name
	}
	sites, violations := 0, []string{}
	for _, rel := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, full, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败：%v", rel, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt: // cmd.Stdout = …
				for i, lhs := range x.Lhs {
					sel, ok := lhs.(*ast.SelectorExpr)
					if !ok || !stdFields[sel.Sel.Name] || i >= len(x.Rhs) {
						continue
					}
					sites++
					if bad := isOurStdHandle(x.Rhs[i]); bad != "" {
						violations = append(violations,
							filepath.ToSlash(rel)+":"+strconv.Itoa(fset.Position(x.Pos()).Line)+" ."+sel.Sel.Name+" = "+bad)
					}
				}
			case *ast.CompositeLit: // exec.Cmd{Stdout: os.Stdout, …}
				for _, el := range x.Elts {
					kv, ok := el.(*ast.KeyValueExpr)
					if !ok {
						continue
					}
					key, ok := kv.Key.(*ast.Ident)
					if !ok || !stdFields[key.Name] {
						continue
					}
					sites++
					if bad := isOurStdHandle(kv.Value); bad != "" {
						violations = append(violations,
							filepath.ToSlash(rel)+":"+strconv.Itoa(fset.Position(kv.Pos()).Line)+" "+key.Name+": "+bad)
					}
				}
			}
			return true
		})
	}
	if sites < minStdSinkSites {
		t.Fatalf("只扫到 %d 处 std 字段赋值（下限 %d）：规则认不出这个形状，下面「零违规」是假绿", sites, minStdSinkSites)
	}
	for _, v := range violations {
		t.Errorf("%s —— GUI 子系统下那个句柄无效，CreateProcess 会直接失败（\"The handle is invalid.\"），现场只剩一句含糊的异常。要留输出就收进缓冲，尾巴记进日志", v)
	}
}
