package common

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"strings"
	"testing"
)

// 这一族读的是 `log.go` 的**语法树**，不是文本：注释里那些「旧接线用一把 sync.Once」
// 「Once 让第二次 CloseLog 永久空转」全是同形字样，按文本查会把它自己写下的解释当成接线。
// 用 AST 还顺带钉死另一头：把语句挪进注释里（同一段文字、零一行代码）当场红。

func parseLogFile(t *testing.T) (*token.FileSet, *ast.File) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "log.go", nil, 0)
	if err != nil {
		t.Fatalf("解析 log.go 失败：%v", err)
	}
	return fset, f
}

// logFunc 取顶层函数；取不到就当场红 —— 围栏找不到判据本体时不许「没找到＝通过」。
func logFunc(t *testing.T, f *ast.File, name string) *ast.FuncDecl {
	t.Helper()
	for _, d := range f.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == name {
			return fd
		}
	}
	t.Fatalf("log.go 里没有 %s：改名或删掉了，这条围栏已经失明", name)
	return nil
}

func renderNode(t *testing.T, fset *token.FileSet, n ast.Node) string {
	t.Helper()
	var buf bytes.Buffer
	if err := printer.Fprint(&buf, fset, n); err != nil {
		t.Fatalf("渲染语法节点失败：%v", err)
	}
	return buf.String()
}

// firstClosedGate 返回 fn 体内第一个「条件正好是 logClosed.Load()」的 if，没有就返回 nil。
//
// 这里要**正好**而不是「含着」：`!logClosed.Load()` 同样含着那句话，却把闸门的朝向翻了个面
// —— 那样 CloseLog 永远只走「已关掉」那一支，writer 一直不停，退出时的缓冲没人排。
func firstClosedGate(t *testing.T, fset *token.FileSet, fn *ast.FuncDecl) *ast.IfStmt {
	t.Helper()
	var guard *ast.IfStmt
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if guard != nil {
			return false
		}
		if ifs, ok := n.(*ast.IfStmt); ok &&
			strings.TrimSpace(renderNode(t, fset, ifs.Cond)) == "logClosed.Load()" {
			guard = ifs
			return false
		}
		return true
	})
	return guard
}

// TestFlushLogGatePrecedesTheHandoff 钉 FlushLog：先问 writer 在不在，再往里投递并等回执。
// 顺序倒了（或闸门整个被撤）就是「CloseLog 之后 FlushLog 挂死」，而它红在退出路径上。
func TestFlushLogGatePrecedesTheHandoff(t *testing.T) {
	fset, file := parseLogFile(t)
	fn := logFunc(t, file, "FlushLog")
	guard := firstClosedGate(t, fset, fn)
	if guard == nil {
		t.Fatal("FlushLog 里没有问 logClosed.Load() 的闸门：writer 已退出时它会等一个不来的回执")
	}
	if body := renderNode(t, fset, guard.Body); !strings.Contains(body, "return") {
		t.Errorf("FlushLog 的闸门里没有立刻返回：%s", body)
	}

	var sendPos token.Pos
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if s, ok := n.(*ast.SendStmt); ok && strings.Contains(renderNode(t, fset, s.Chan), "logFlushReq") {
			if sendPos == 0 {
				sendPos = s.Pos()
			}
		}
		return true
	})
	if sendPos == 0 {
		t.Fatal("FlushLog 里没有向 logFlushReq 的投递：排空这一步没人做了")
	}
	if guard.Pos() > sendPos {
		t.Error("FlushLog 的闸门排在投递之后：先投后问等于没问")
	}
	// 两个入口必须走同一把生命周期锁、且**先拿锁再读状态**，否则「查状态」与「翻状态」之间
	// 能被插进来：一次调用读到「还没关」，另一次已经把它关掉。
	fbody := renderNode(t, fset, fn.Body)
	lock := strings.Index(fbody, "logLifeMu.Lock()")
	if lock < 0 {
		t.Error("FlushLog 没拿 logLifeMu：它可以在 CloseLog 半途读到旧状态")
	} else if lock > strings.Index(fbody, "logClosed.Load()") {
		t.Error("FlushLog 先读状态后拿锁：读到「writer 还在」时它可能已经退了")
	}
}

// TestCloseLogReleasesHandlesOnBothPaths 钉 CloseLog 的两条出口都落到 closeLogFile。
// 只留「writer 还在」那一条 = 第二次周期白拿一个句柄，也就是这次修的那个缺陷本身。
//
// 「刚关掉」那一条出口自 #88 起住在 finishLogClose 里（收尾半段外提是为了能让测试开到那一步），
// 所以这一格数的是**两个函数合起来**的两处放句柄 —— 只数 CloseLog 体内那一次的话，
// 外提这一步本身就会把这条判据悄悄削成空话。
func TestCloseLogReleasesHandlesOnBothPaths(t *testing.T) {
	fset, file := parseLogFile(t)
	fn := logFunc(t, file, "CloseLog")
	tail := logFunc(t, file, "finishLogClose")
	body := renderNode(t, fset, fn.Body)
	if n := strings.Count(body, "closeLogFile()") + strings.Count(renderNode(t, fset, tail.Body), "closeLogFile()"); n != 2 {
		t.Errorf("CloseLog 与它的收尾半段里 closeLogFile() 共出现 %d 次（应为 2：已关掉那一支 + 刚关掉那一支）", n)
	}
	guard := firstClosedGate(t, fset, fn)
	if guard == nil {
		t.Fatal("CloseLog 里没有「正好问 logClosed.Load()」的闸门：退回单程闸、或把朝向翻成取反，都让第二个周期的句柄没人关")
	}
	if b := renderNode(t, fset, guard.Body); !strings.Contains(b, "closeLogFile()") {
		t.Errorf("CloseLog 的「已关掉」那一支不放句柄：%s", b)
	}
	if !strings.Contains(body, "<-logExited") {
		t.Error("CloseLog 不再等 writer 退出就关句柄：残余日志会丢")
	}
	// 收尾半段必须在等到退出**之后**才跑：在它之前抽干缓冲，抽的还是 writer 那份活儿，
	// 两边同时读同一个 channel 会把「谁排空」变成竞态。
	exitPos, callPos := token.Pos(0), token.Pos(0)
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if u, ok := n.(*ast.UnaryExpr); ok && u.Op == token.ARROW &&
			strings.Contains(renderNode(t, fset, u.X), "logExited") && exitPos == 0 {
			exitPos = u.Pos()
		}
		if c, ok := n.(*ast.CallExpr); ok &&
			strings.Contains(renderNode(t, fset, c), "finishLogClose()") && callPos == 0 {
			callPos = c.Pos()
		}
		return true
	})
	if callPos == 0 {
		t.Fatal("CloseLog 不再调用收尾半段 finishLogClose：那两遍尾抽与翻旗就没人做了")
	}
	if callPos < exitPos {
		t.Error("CloseLog 在等到 writer 退出之前就跑收尾半段：抽干缓冲的两件事必须排在 writer 走之后")
	}
	// 锁要在闸门**之前**：查状态与翻状态之间不许被插进另一次调用。
	if lock := strings.Index(body, "logLifeMu.Lock()"); lock < 0 {
		t.Error("CloseLog 没拿 logLifeMu")
	} else if lock > strings.Index(body, "logClosed.Load()") {
		t.Error("CloseLog 先读状态后拿锁：两个周期可以同时在关掉与停 writer")
	}
}

// TestCloseTailSweepsAroundTheFlag 钉 #88 那条尾抽的形状：翻旗前后各一遍，句柄最后放。
//
// 为什么只能静态判：尾抽抓的是「writer 已走、缓冲里还躺着一条」那个状态，
// 而那个状态的另一半（什么时候投进来）由调度决定，行为测试能证的是「抽得到」（见
// log_stranded_test.go），证不了「旗子前后各一遍、且第二遍没被删」。
// 少第二遍 = 翻旗那一刻正在飞的几条照旧丢，而行为测试恰好看不见（它造的那条在翻旗之前）。
func TestCloseTailSweepsAroundTheFlag(t *testing.T) {
	fset, file := parseLogFile(t)
	tail := logFunc(t, file, "finishLogClose")
	body := renderNode(t, fset, tail.Body)
	if n := strings.Count(body, "drainLog()"); n != 2 {
		t.Errorf("收尾半段里 drainLog() 出现 %d 次（应为 2：翻旗前后各一遍，少一遍就少一批在飞的）", n)
	}
	// 同一段里禁 defer：`defer drainLog()` 在语法树上是「在函数体里」，
	// 位置判据对它是瞎的，抽干的次序会变成运行时才知道的意外（本仓那条老账）。
	if strings.Contains(body, "defer drainLog(") {
		t.Error("收尾半段把尾抽写成了 defer：次序判据看不见 defer，两遍夹一翻的形状当场失效")
	}
	var storePos token.Pos
	var sweeps []token.Pos
	ast.Inspect(tail.Body, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok {
			switch {
			case strings.Contains(renderNode(t, fset, c), "logClosed.Store(true)"):
				if storePos == 0 {
					storePos = c.Pos()
				}
			case strings.Contains(renderNode(t, fset, c), "drainLog()"):
				sweeps = append(sweeps, c.Pos())
			}
		}
		return true
	})
	if storePos == 0 {
		t.Fatal("收尾半段不再翻 logClosed：emit 会一直往无人消费的缓冲里投")
	}
	if len(sweeps) != 2 {
		t.Fatalf("只扫到 %d 处尾抽调用点，与文本计数的 2 不一致（扫描面塌了）", len(sweeps))
	}
	if !(sweeps[0] < storePos && storePos < sweeps[1]) {
		t.Errorf("尾抽与翻旗的次序不是「前一遍—翻旗—后一遍」（sweep1=%v store=%v sweep2=%v）", sweeps[0], storePos, sweeps[1])
	}
	releasePos := token.Pos(0)
	ast.Inspect(tail.Body, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok && strings.Contains(renderNode(t, fset, c), "closeLogFile()") && releasePos == 0 {
			releasePos = c.Pos()
		}
		return true
	})
	if releasePos == 0 {
		t.Fatal("收尾半段不放句柄：Windows 上那份 log/server.log 就删不掉")
	}
	if releasePos < sweeps[1] {
		t.Error("收尾半段先放句柄、后抽第二遍：第二遍捞到的那几条就此没了去处（唯一的出口已经放掉），文件里没有它")
	}
}

// TestNoOnceGuardsLeftOnLogLifecycle 钉「Once 不回来」：按声明的类型查，注释怎么写都不算。
func TestNoOnceGuardsLeftOnLogLifecycle(t *testing.T) {
	fset, file := parseLogFile(t)
	var onceNames, logVars []string
	ast.Inspect(file, func(n ast.Node) bool {
		vs, ok := n.(*ast.ValueSpec)
		if !ok {
			return true
		}
		isOnce := vs.Type != nil && strings.Contains(renderNode(t, fset, vs.Type), "Once")
		for _, name := range vs.Names {
			if strings.HasPrefix(name.Name, "log") {
				logVars = append(logVars, name.Name)
			}
			if isOnce {
				onceNames = append(onceNames, name.Name)
			}
		}
		return true
	})
	// 空集自废：扫描面塌了（变量整批改名/文件读空）时上面那条会假绿。
	if len(logVars) < 6 {
		t.Fatalf("log.go 里以 log 打头的包级变量只扫到 %d 个：%v —— 扫描面塌了，这条围栏是假绿", len(logVars), logVars)
	}
	if len(onceNames) != 0 {
		t.Errorf("日志生命周期上还留着 sync.Once：%v —— 单程闸一回来，第二个周期的句柄就没人关", onceNames)
	}
	for _, v := range logVars {
		if v == "logFlushOnce" || v == "logCloseOnce" {
			t.Errorf("还包着 %s", v)
		}
	}
}

// TestSetLogDirReleasesPreviousReceiver 钉换接收器那一步：旧句柄先放，再指到新的。
func TestSetLogDirReleasesPreviousReceiver(t *testing.T) {
	fset, file := parseLogFile(t)
	fn := logFunc(t, file, "SetLogDir")
	body := renderNode(t, fset, fn.Body)
	assign := strings.Index(body, "logFile = f")
	release := strings.Index(body, "logFile.Close()")
	if assign < 0 {
		t.Fatal("SetLogDir 里没有把新句柄交给 logFile 的那一步")
	}
	if release < 0 {
		t.Fatal("SetLogDir 不再关旧那一份：换一次接收器就多一根永远放不掉的句柄")
	}
	if release > assign {
		t.Error("SetLogDir 先指新的、后关旧的：中间那一步并发写会打到已关闭的句柄")
	}
}

// ── 只有一个出口 ──────────────────────────────────────────────────
//
// 2026-10-07 之前 log.go 是双写的：一份进 <rootDir>/log/server.log，一份镜像到 stdout/stderr。
// 镜像那一半随「藏控制台」整族退场，理由是同一条硬事实 —— 交付的 exe 是 GUI 子系统
// （-H=windowsgui），Windows 不在 main 之前替它建控制台，双击起来时 os.Stdout / os.Stderr 那两个
// 句柄压根无效（GetStdHandle 回 0）。写进去的字一个都落不到任何屏幕上，而它在代码里看着像「有输出」，
// 于是「日志不见了」这种故障会先被怀疑到日志本身头上。
//
// 三格判据，各钉一个不会编译失败的失效形状：
//  1. 语法树里不许再出现 os.Stdout / os.Stderr / os.Stdin（按文本查会被顶注自己那段话喂出假红）；
//  2. fmt.Fprint* 只许有一处，而且第一个实参必须是 logFile —— 出口再多一个，「打开失败时静默丢弃」
//     那句交代就不成立了（那时是有第二个出口可退的）；
//  3. os.OpenFile 只许有一处 —— 第二个 sink 最省力的形状就是再开一份文件。
//
// 自废守卫按 logFile 的引用数来：文件被读空或整批改名时，上面三格会一起变成「零命中」的假绿。

// TestLoggerHasExactlyOneSink 钉「日志只有一个出口，就是那份文件」。
func TestLoggerHasExactlyOneSink(t *testing.T) {
	fset, file := parseLogFile(t)

	var stdHandles, fprints, openFiles, logFileRefs []string
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			if id, isIdent := n.(*ast.Ident); isIdent && id.Name == "logFile" {
				logFileRefs = append(logFileRefs, fset.Position(id.Pos()).String())
			}
			return true
		}
		pkg, isPkg := sel.X.(*ast.Ident)
		if !isPkg {
			return true
		}
		at := fset.Position(sel.Pos()).String()
		switch {
		case pkg.Name == "os" && (sel.Sel.Name == "Stdout" || sel.Sel.Name == "Stderr" || sel.Sel.Name == "Stdin"):
			stdHandles = append(stdHandles, at+" os."+sel.Sel.Name)
		case pkg.Name == "fmt" && strings.HasPrefix(sel.Sel.Name, "Fprint"):
			fprints = append(fprints, at)
		case pkg.Name == "os" && sel.Sel.Name == "OpenFile":
			openFiles = append(openFiles, at)
		}
		return true
	})

	if len(logFileRefs) < 4 {
		t.Fatalf("log.go 里 logFile 只被引用 %d 次（%v）：扫描面塌了，下面那几条「只有一个」全是假绿", len(logFileRefs), logFileRefs)
	}
	for _, h := range stdHandles {
		t.Errorf("日志又去摸标准句柄了：%s —— GUI 子系统下它无效，写进去的字谁都看不见，而它看着像「有输出」", h)
	}
	if len(fprints) != 1 {
		t.Errorf("fmt.Fprint* 有 %d 处（%v），应为一处：出口多一个，「打开失败时静默丢弃」那句交代就不成立", len(fprints), fprints)
	}
	if len(openFiles) != 1 {
		t.Errorf("os.OpenFile 有 %d 处（%v），应为一处：第二个 sink 最省力的形状就是再开一份文件", len(openFiles), openFiles)
	}

	// 那一处 Fprint 必须打在 logFile 上，而不是打在别的什么句柄上（那样上面三格照样全绿）。
	fn := logFunc(t, file, "writeEntry")
	var sink string
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) == 0 {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if pkg, isPkg := sel.X.(*ast.Ident); isPkg && pkg.Name == "fmt" && strings.HasPrefix(sel.Sel.Name, "Fprint") {
			sink = renderNode(t, fset, call.Args[0])
		}
		return true
	})
	if sink != "logFile" {
		t.Errorf("writeEntry 把日志打在 %q 上，不是 logFile：那一份文件不再是唯一的出口", sink)
	}
}
