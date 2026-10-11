// 「藏控制台」这一族在 2026-10-07 整族退场，这一份围栏钉它**不许回来**。
//
// 退场的理由只有一条，而它是硬的：交付的 exe 是 GUI 子系统（-H=windowsgui），Windows 不会
// 在 main 之前替它新建控制台，所以名下压根没有那张黑窗 —— 「先让它出现、再把它藏掉」那套机器
// 没有可藏的东西了。同一批还收掉了日志的 stdout/stderr 那一半，理由同源：GUI 子系统下双击起来时
// 那两个句柄是无效的（GetStdHandle 回 0），写进去的字一个都落不到任何屏幕上，而它看着像「有输出」。
//
// 钉三格，各有一个「不会编译失败、不会让任何单包用例变红」的失效形状：
//  1. 那六份文件不许再出现 —— 回潮最省力的形状就是把删掉的那份从历史里捡回来；
//  2. 那几个标识符不许再出现在产品码的**语法树**里 —— 本仓有十几处注释在交代这套机器为什么退场，
//     里面逐字写着 HideConsole / GetConsoleWindow，按文本查会把自己写下的解释当成接线
//     （同 subproc_drain_fence_test.go 顶注那条理由）；
//  3. `Run` 的第一句必须是 common.SetLogDir —— 日志现在只有文件这一个出口，而它排在
//     「启动失败」那几句之后才打开的话，那几句就一个字都不剩，连 server.log 里也没有。
//
// 第 3 格值得单钉的原因：它的失效形状是**早退路径静默**。--tray=maybe 被拒时那句
// 「启动失败: --tray 的取值只能是 true 或 false」是用户唯一能拿到的解释；SetLogDir 往后挪一句，
// 正常启动照样全绿，只有说错一个字母的那一次什么都不说。e2e/run_tray.sh 的第 0 格读的正是它。
package app

import (
	"bytes"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	// consoleFenceSrcRoot = src/。相对本包目录，与本文件里其它文本围栏同一个锚点口径。
	consoleFenceSrcRoot = "../.."
	// 两道下限闸：靶子是扫出来的，扫描本身必须能喊瞎（读不到源码、锚点写错、解析全失败
	// 都会让这类围栏永绿）。100 与 common 那份整类围栏同口径。
	minConsoleFenceGo = 100
)

// retiredConsoleFiles 是随这一族一起删掉的六份（相对 src/）。
//
// 名单写死在这里而**不是**扫出来的：这一格判的是「不存在」，扫不出来正是它要的结果，
// 所以下面配了一组反向对照（没退场的那几份必须还在）来证明扫描根没写错。
var retiredConsoleFiles = []string{
	"internal/app/startup_console.go",
	"internal/app/startup_console_test.go",
	"internal/tray/console.go",
	"internal/tray/console_test.go",
	"internal/tray/console_windows.go",
	"internal/tray/console_windows_test.go",
}

// retiredConsoleIdents 是不许再出现在产品码语法树里的标识符。
//
// OnStartup 不在这张表上：那是 wails 自己的回调，desktop_windows.go 用得好好的。退场的是本仓
// 自己那一个 OnReady（tray.Deps.OnReady / desktop.Spec.OnReady），它唯一的用途就是
// 「图标挂上之后把黑窗收掉」—— 没有黑窗，这个回调连存在的理由都没有了。
var retiredConsoleIdents = []string{
	"HideConsole",
	"ConsoleIsOwn",
	"GetConsoleWindow",
	"GetConsoleProcessList",
	"OnReady",
}

// mustSeeIdents 是第 2 格的**正向对照**：这一批标识符是退场那套机器的替代品，必须在扫描面里
// 真的看得见。看不见就说明扫描器瞎了（锚点漂了 / 解析全失败），那时「一个都没命中」是假绿。
var mustSeeIdents = []string{"SetLogDir", "ResolveRootDir", "NoConsole"}

// productGoFilesUnder 列出 root 下所有非测试 .go（相对 root 的斜杠路径）。
func productGoFilesUnder(t *testing.T, root string) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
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
		t.Fatalf("扫描 %s 失败：%v", root, err)
	}
	return files
}

func TestRetiredConsoleFilesStayDeleted(t *testing.T) {
	// 反向对照先跑：扫描根错了的话，下面那圈「不存在」会对所有路径都成立。
	for _, rel := range []string{
		"internal/tray/tray.go",
		"internal/tray/winapi_windows.go",
		"internal/common/log.go",
		"internal/app/impl.go",
	} {
		if _, err := os.Stat(filepath.Join(consoleFenceSrcRoot, filepath.FromSlash(rel))); err != nil {
			t.Fatalf("对照文件 %s 读不到（%v）：扫描根大概错了，下面那几条「不存在」全是假绿", rel, err)
		}
	}
	if len(retiredConsoleFiles) < 6 {
		t.Fatalf("退场清单只剩 %d 条：这份围栏被缩回去了，补回六条", len(retiredConsoleFiles))
	}
	for _, rel := range retiredConsoleFiles {
		if _, err := os.Stat(filepath.Join(consoleFenceSrcRoot, filepath.FromSlash(rel))); err == nil {
			t.Errorf("%s 又回来了：交付的 exe 是 GUI 子系统，名下没有控制台可藏（见本文件顶注）", rel)
		}
	}
}

func TestRetiredConsoleIdentsStayOutOfProductCode(t *testing.T) {
	files := productGoFilesUnder(t, consoleFenceSrcRoot)
	if len(files) < minConsoleFenceGo {
		t.Fatalf("整套 src/ 只扫到 %d 个非测试 .go（下限 %d）：扫描器已经失明，别改下限，查 WalkDir 的锚点", len(files), minConsoleFenceGo)
	}
	seen := map[string]bool{}
	var hits []string
	parsed := 0
	for _, rel := range files {
		full := filepath.Join(consoleFenceSrcRoot, filepath.FromSlash(rel))
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, full, nil, 0) // mode 0：注释进不了语法树
		if err != nil {
			t.Fatalf("解析 %s 失败：%v", rel, err)
		}
		parsed++
		ast.Inspect(f, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok {
				return true
			}
			seen[id.Name] = true
			for _, bad := range retiredConsoleIdents {
				if id.Name == bad {
					hits = append(hits, fmt.Sprintf("%s:%d %s", rel, fset.Position(id.Pos()).Line, bad))
				}
			}
			return true
		})
	}
	if parsed < minConsoleFenceGo {
		t.Fatalf("只解析成功 %d 份（下限 %d）：判据面塌了", parsed, minConsoleFenceGo)
	}
	for _, want := range mustSeeIdents {
		if !seen[want] {
			t.Fatalf("正向对照 %s 在 %d 份产品码里一个都没扫到：扫描器认不出标识符，上面「零命中」是假绿", want, parsed)
		}
	}
	if len(retiredConsoleIdents) < 5 {
		t.Fatalf("退场标识符清单只剩 %d 条：这份围栏被缩回去了", len(retiredConsoleIdents))
	}
	for _, h := range hits {
		t.Errorf("产品码里又出现了退场标识符：%s —— GUI 子系统下没有控制台可藏，也没有第二个日志出口可退", h)
	}
}

// parseAppFileWithPos 与 mustParseFile 的差别就在返回值里带 fset：第 3 格要按**语句序号**判，
// 也要能把那一句渲染回源码文本，两样都得有位置信息。
func parseAppFileWithPos(t *testing.T, file string) (*token.FileSet, *ast.File) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, nil, 0)
	if err != nil {
		t.Fatalf("解析 %s 失败：%v", file, err)
	}
	return fset, f
}

func renderAppNode(t *testing.T, fset *token.FileSet, n ast.Node) string {
	t.Helper()
	var buf bytes.Buffer
	if err := printer.Fprint(&buf, fset, n); err != nil {
		t.Fatalf("渲染语法节点失败：%v", err)
	}
	return buf.String()
}

func TestLogDirOpensBeforeTheFirstLogLine(t *testing.T) {
	fset, f := parseAppFileWithPos(t, "impl.go")
	var run *ast.FuncDecl
	for _, d := range f.Decls {
		fd, ok := d.(*ast.FuncDecl)
		if !ok || fd.Name.Name != "Run" || fd.Recv == nil {
			continue
		}
		run = fd
	}
	if run == nil {
		t.Fatal("impl.go 里没有带接收器的 Run：改名或删掉了，这条围栏已经失明")
	}
	if len(run.Body.List) == 0 {
		t.Fatal("Run 的函数体是空的")
	}
	first := renderAppNode(t, fset, run.Body.List[0])
	if !strings.Contains(first, "common.SetLogDir(") {
		t.Errorf("Run 的第一句不是 common.SetLogDir(...)，而是：%s —— 日志只有文件这一个出口，排在它之前的任何一句错误都没有去处（连 server.log 里也不会有）", collapseWS(first))
	}
	if !strings.Contains(first, "cfg.ResolveRootDir(") {
		t.Errorf("Run 的第一句不再用 cfg.ResolveRootDir 取数据根：%s —— 换成 CreateFromArgs 就会顺带建目录、改配置，而这一句只该问「根在哪」", collapseWS(first))
	}
}
