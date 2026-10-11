package app

// #90A 的接线围栏：桌面出口必须真的把浏览器族收掉。
//
// 靶子（本机实测过，探针 scratch/brkill/probea）：nuphus 的 Chrome 是包级单例、惰性拉起、
// 常驻不动。以前只有 nuphus 自己在 init 里挂一条 signal.Notify 来收它，而桌面那两条出口
// —— 托盘「退出」、原生窗口关掉 —— 走的是 nonBlockingQuit 往宿主自己那条通道里写值，
// **不产生真信号**。于是那条注册根本不会被触发：进程退了，屏幕上留着一排 Chrome 窗口。
// 探针跑出来的数字是父进程一退就有 10 个 chrome.exe 变成孤儿。
//
// 修法只有一处可钉：宿主那条唯一的收尾链（impl.go 的 cleanup）里必须真的调一次
// tool.ShutdownBrowser。这一格断的是**接线**，不是行为 —— 装配层少递一步时编译照过、
// nuphus 自己的包测试照绿（它测的是 close() 的语义，不是「谁在什么时候调它」），
// 表现恰恰就是「用户点了退出，窗口还开着」。同一件事在 #37 登录项那批已经赔过一次。

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// notifyHit 一处 `signal.Notify` 调用的落点（相对模块根的路径 + 行号，报错时指得回人）。
type notifyHit struct {
	file string
	line int
}

// cleanupLit 取「cleanup := func(){…}」那条赋值右边的函数字面量，也就是本进程唯一的收尾链。
func cleanupLit(t *testing.T, root *ast.File) *ast.FuncLit {
	t.Helper()
	var lit *ast.FuncLit
	ast.Inspect(root, func(n ast.Node) bool {
		as, ok := n.(*ast.AssignStmt)
		if !ok || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
			return true
		}
		id, ok := as.Lhs[0].(*ast.Ident)
		if !ok || id.Name != "cleanup" {
			return true
		}
		if fl, ok := as.Rhs[0].(*ast.FuncLit); ok {
			lit = fl
		}
		return true
	})
	if lit == nil {
		t.Fatal("找不到 `cleanup := func(){…}`：装配层的收尾链换了形状，这条围栏的定位需要更新")
	}
	return lit
}

// TestFenceCleanupChainReapsBrowser 钉两件事，缺一不可：
// ① 那段闭包里真有一句 tool.ShutdownBrowser() 调用；② Assembly.Cleanup 递的就是那段闭包。
// 只钉①的话，把闭包改名成没人用的死代码也照样绿。
func TestFenceCleanupChainReapsBrowser(t *testing.T) {
	fset := token.NewFileSet()
	root, err := parser.ParseFile(fset, "impl.go", nil, 0)
	if err != nil {
		t.Fatalf("解析 impl.go 失败：%v", err)
	}
	lit := cleanupLit(t, root)

	var called []string
	ast.Inspect(lit, func(n ast.Node) bool {
		if ce, ok := n.(*ast.CallExpr); ok {
			if sel, ok := ce.Fun.(*ast.SelectorExpr); ok {
				if pkg, ok := sel.X.(*ast.Ident); ok {
					called = append(called, pkg.Name+"."+sel.Sel.Name)
				}
			}
		}
		return true
	})
	var gotShutdownBrowser bool
	for _, c := range called {
		if c == "tool.ShutdownBrowser" {
			gotShutdownBrowser = true
		}
	}
	if !gotShutdownBrowser {
		t.Errorf("收尾链里没有 tool.ShutdownBrowser()，只有这些调用：%v —— 表现是进程退了而 Chrome 还开着", called)
	}

	// Assembly{…} 里 Cleanup 这一格必须是那个 cleanup 闭包本身。
	var assigned string
	ast.Inspect(root, func(n ast.Node) bool {
		cl, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		if id, ok := cl.Type.(*ast.Ident); !ok || id.Name != "Assembly" {
			return true
		}
		for _, e := range cl.Elts {
			kv, ok := e.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Cleanup" {
				if v, ok := kv.Value.(*ast.Ident); ok {
					assigned = v.Name
				}
			}
		}
		return true
	})
	if assigned != "cleanup" {
		t.Errorf("Assembly.Cleanup 递的是 %q，不是那个刚查过含 tool.ShutdownBrowser 的闭包：接上了也没人调它", assigned)
	}
}

// TestFenceSignalNotifyOnlyInTheOneExitPath 整类判据：`signal.Notify` 只许出现在 internal/app。
//
// 判的是「谁拥有本进程那一条唯一的退出路径」，不是「一共注册了几次」—— app 里现在只有一处
// （impl.go 那条进程级的），而**别的包**再挂一条，就是第二条会分叉的退出路径。nuphus 那一条
// 正是这么来的：它自己注册、自己等，桌面两条出口都不产生真信号，于是那条注册从来没起过作用。
// （第二处曾是 startup_console.go 里 waitForEnter 的局部注册、配了 signal.Stop，随「藏控制台」
// 整族在 2026-10-07 退场；判据不数条数，所以那一次退场没有动这一格。）
//
// 用 AST 而不是 grep：本文件与 window_cli.go 的注释里就写着「signal.Notify」这个词，
// 拿文本判会被注释喂出假绿（同族教训见 mcp/impl 的 stdio_close_fence_test.go 开头）。
func TestFenceSignalNotifyOnlyInTheOneExitPath(t *testing.T) {
	hits, scanned, err := scanSignalNotify("../..") // 模块根 = src/
	if err != nil {
		t.Fatalf("扫描 src/ 失败：%v", err)
	}
	// 空集真是这类围栏最坏的失败形状：读不到源码、路径写错、walk 选路被改，都会让它永远绿。
	if scanned < 200 {
		t.Fatalf("整套 src/ 只扫到 %d 个非测试 .go 文件，判据不可信（别改阈值，查扫描的选路）", scanned)
	}
	if len(hits) == 0 {
		t.Fatal("一个 signal.Notify 都没扫到：这条围栏已经失明（本进程确实需要一条注册）")
	}
	var stray []string
	for _, h := range hits {
		if !strings.HasPrefix(h.file, "internal/app/") {
			stray = append(stray, h.file+":"+strconv.Itoa(h.line))
		}
	}
	if len(stray) > 0 {
		t.Errorf("这些包自己挂了一条 signal.Notify：%v —— 两条退出路径必然分叉；桌面那两条出口（托盘、原生窗口）"+
			"根本不发真信号，挂在这里的注册永远不会被触发，需要回收的东西请交给 internal/app 那条唯一的收尾链", stray)
	}
}

// scanSignalNotify 走一遍模块根下的非测试 .go，交回所有 `signal.Notify` / `signal.NotifyContext`
// 调用的落点，以及**扫到多少份文件**（后者是失明闸门的数据源，绝不能省）。
func scanSignalNotify(root string) ([]notifyHit, int, error) {
	var hits []notifyHit
	scanned := 0
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			if err == nil && d.IsDir() && (d.Name() == "node_modules" || d.Name() == "vendor" || d.Name() == ".git") {
				return fs.SkipDir
			}
			return nil
		}
		rel, e := filepath.Rel(root, p)
		if e != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			return nil
		}
		fset := token.NewFileSet()
		file, e := parser.ParseFile(fset, p, nil, 0) // mode 0：注释不进语法树，同名的那句注释不算接线
		if e != nil {
			return e
		}
		scanned++
		ast.Inspect(file, func(n ast.Node) bool {
			ce, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := ce.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || pkg.Name != "signal" {
				return true
			}
			if !strings.HasPrefix(sel.Sel.Name, "Notify") {
				return true
			}
			hits = append(hits, notifyHit{file: rel, line: fset.Position(ce.Pos()).Line})
			return true
		})
		return nil
	})
	return hits, scanned, err
}
