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
func TestCloseLogReleasesHandlesOnBothPaths(t *testing.T) {
	fset, file := parseLogFile(t)
	fn := logFunc(t, file, "CloseLog")
	body := renderNode(t, fset, fn.Body)
	if n := strings.Count(body, "closeLogFile()"); n != 2 {
		t.Errorf("CloseLog 里 closeLogFile() 出现 %d 次（应为 2：已关掉那一支 + 刚关掉那一支）", n)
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
	// 锁要在闸门**之前**：查状态与翻状态之间不许被插进另一次调用。
	if lock := strings.Index(body, "logLifeMu.Lock()"); lock < 0 {
		t.Error("CloseLog 没拿 logLifeMu")
	} else if lock > strings.Index(body, "logClosed.Load()") {
		t.Error("CloseLog 先读状态后拿锁：两个周期可以同时在关掉与停 writer")
	}
	// Store(true) 必须在等到退出之后：先翻旗会把行投进没人消费的 channel。
	exitPos, storePos := token.Pos(0), token.Pos(0)
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if u, ok := n.(*ast.UnaryExpr); ok && u.Op == token.ARROW &&
			strings.Contains(renderNode(t, fset, u.X), "logExited") && exitPos == 0 {
			exitPos = u.Pos()
		}
		if c, ok := n.(*ast.CallExpr); ok &&
			strings.Contains(renderNode(t, fset, c), "logClosed.Store(true)") && storePos == 0 {
			storePos = c.Pos()
		}
		return true
	})
	if exitPos == 0 || storePos == 0 {
		t.Fatalf("CloseLog 里缺了等退出或翻旗那一步（recv=%v store=%v）", exitPos, storePos)
	}
	if storePos < exitPos {
		t.Error("CloseLog 在 writer 退出之前就把 logClosed 翻成 true")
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
