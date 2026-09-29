package impl

// MCP 这一族收尾路径的静态围栏：读语法树而不是文本。
//
// 为什么必须用 AST（#86 那条同族教训在这里一样成立）：mcp_registry.go 的文档注释里就写着
// 「Kill 之后再 `<-readerDone`」这样的字样，用 grep 判「那句无上限的等待还在不在」会被注释
// 喂出假绿 —— 注释里同形的一句话不算接线。解析一律用 mode 0（注释不进语法树），
// 渲染用 printer 打**单个节点**，注释天然打不出来。

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"strings"
	"testing"
)

// 被扫的文件 = 从 Close/Stop 进去、到子进程为止的那一族。少扫一份就是给以后留洞。
var teardownFiles = []string{"stdio_transport.go", "mcp_registry.go", "default_mcp_client.go", "http_transport.go"}

// minTeardownFiles 是那份名单的下限，写成**常量**而不是 len(teardownFiles)：
// 拿清单自己当闸门，清单缩小时闸门跟着缩，那种围栏不会喊瞎（台账的 MC8 就是把名单缩成一份
// 文件之后照样全绿 —— 整类判据悄悄退回了单文件判据）。
const minTeardownFiles = 4

// blockingReceives 找出「一条裸的阻塞接收语句」：ExprStmt 里直接 <-某个通道，
// 既不是 select 的 case（那种有同伴可以先到），也不是为了 drain 而接收（那种通道已确认关闭）。
func blockingReceives(t *testing.T, file string) []string {
	t.Helper()
	fset := token.NewFileSet()
	root, err := parser.ParseFile(fset, file, nil, 0)
	if err != nil {
		t.Fatalf("解析 %s 失败：%v", file, err)
	}
	// select 的每条 case 写成 `case <-ch:` 时，语法树里正是一条 ExprStmt 包着 UnaryExpr，
	// 和裸等待**一模一样**。区别在于 case 有别的分支可以先到 —— 那正是「有上限」的写法。
	// 故先把这些 Comm 登记下来跳过；分支体仍然往下扫，别把「case 里再裸等一次」放过去。
	caseComm := map[ast.Node]bool{}
	ast.Inspect(root, func(n ast.Node) bool {
		if cc, ok := n.(*ast.CommClause); ok && cc.Comm != nil {
			caseComm[cc.Comm] = true
		}
		return true
	})

	var found []string
	ast.Inspect(root, func(n ast.Node) bool {
		stmt, ok := n.(*ast.ExprStmt)
		if !ok || caseComm[stmt] {
			return true
		}
		un, ok := stmt.X.(*ast.UnaryExpr)
		if !ok || un.Op != token.ARROW {
			return true
		}
		// `<-ch` 被当成表达式用在别处（赋值给 sink、函数调用参数）时也不是裸等待；
		// 走到这里说明确实是一条独立的接收语句。
		var b strings.Builder
		_ = printer.Fprint(&b, fset, stmt)
		found = append(found, file+": "+strings.TrimSpace(b.String()))
		return true
	})
	return found
}

// TestFenceNoUnboundedWaitOnTeardownPath 整类判据：这一族的收尾路径上不许有无上限的等待。
//
// 规矩本身在别处已经立过两次（chat 的 shutdownWaitBudget、托盘的 trayHandle.Shutdown），
// 这一格把它扩到 MCP 这一族：一次「子进程不给 EOF」就能让进程永远退不出去，
// 而那时屏幕上什么都没有了 —— 用户只能强杀，还得等下一次双击被自己的锁拒掉。
func TestFenceNoUnboundedWaitOnTeardownPath(t *testing.T) {
	var scanned, arrows int
	var dead []string
	if len(teardownFiles) < minTeardownFiles {
		t.Fatalf("靶子名单只剩 %d 份（下限 %d）：整类判据已经退回单文件判据", len(teardownFiles), minTeardownFiles)
	}
	for _, f := range teardownFiles {
		root, err := parser.ParseFile(token.NewFileSet(), f, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败：%v", f, err)
		}
		// 空集自废：这一族现在总共有若干条接收表达式（select 的两支也算）。扫到 0 条就说明
		// 扫描器已经看不见东西了（文件改名、解析失败、形状整删），那种围栏永绿等于没有。
		ast.Inspect(root, func(n ast.Node) bool {
			if un, ok := n.(*ast.UnaryExpr); ok && un.Op == token.ARROW {
				arrows++
			}
			return true
		})
		scanned++
		dead = append(dead, blockingReceives(t, f)...)
	}
	if scanned < len(teardownFiles) {
		t.Fatalf("只扫了 %d 份文件（应为 %d）：这份围栏已经看不见东西了", scanned, len(teardownFiles))
	}
	if arrows < 3 {
		t.Fatalf("整族只扫到 %d 条接收表达式：扫描器已经失明（这一族现有形状里 Close 与 Request 各有一对 select）", arrows)
	}
	if len(dead) > 0 {
		t.Errorf("收尾路径上有无上限的等待：一次卡住的子进程就能把「退出进程」交出去\n  %s",
			strings.Join(dead, "\n  "))
	}
}

// TestFenceStdioCloseWaitsWithAReceipt 接线形状：Close 里那句等待必须是「select 两条 case，
// 超时那一条要把话说出口」——只删等待、留下注释的那种写法（形状在、代码没了）在这里判红。
func TestFenceStdioCloseWaitsWithAReceipt(t *testing.T) {
	fset := token.NewFileSet()
	root, err := parser.ParseFile(fset, "stdio_transport.go", nil, 0)
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	var closeFn *ast.FuncDecl
	for _, d := range root.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Name.Name != "Close" || fn.Recv == nil {
			continue
		}
		closeFn = fn
	}
	if closeFn == nil {
		t.Fatal("找不到 func (*StdioTransport) Close：这条围栏的定位需要更新")
	}
	// 只取**函数体内**那一处 select：Request 里也有一条 select，把整份文件扫一遍就会拿它冒名顶替。
	var sel *ast.SelectStmt
	ast.Inspect(closeFn.Body, func(n ast.Node) bool {
		if s, ok := n.(*ast.SelectStmt); ok {
			sel = s
		}
		return true
	})
	if sel == nil {
		t.Fatal("Close 里没有 select：等读取协程收尾那一句没有上限")
	}

	var gotReader, gotTimer, gotNotice bool
	for _, cs := range sel.Body.List {
		cc, ok := cs.(*ast.CommClause)
		if !ok {
			continue
		}
		var b strings.Builder
		_ = printer.Fprint(&b, fset, cc)
		text := b.String()
		switch {
		case strings.Contains(text, "t.readerDone"):
			gotReader = true
		case strings.Contains(text, "time.After"):
			gotTimer = true
			if strings.Contains(text, "Warnf") || strings.Contains(text, "Errorf") {
				gotNotice = true
			}
		}
	}
	if !gotReader {
		t.Error("select 里没有等 t.readerDone 的那一支：上限被当成唯一出口，等于不再等子进程收尾")
	}
	if !gotTimer {
		t.Error("select 里没有带 time.After 的那一支：这一句等待还是没有上限")
	}
	if !gotNotice {
		t.Error("超时那一支什么都不说：用户只看到「等了很久还是没关」，而这一行是唯一能指向子进程的证据")
	}
}

// TestFenceCloseWaitIsTheDeclaredBudget 上限必须吃那个可调小的 var，而不是硬编码在语句里：
// 硬编码的话用例只能靠真实等满两秒来判，那种断言在一台忙起来的机器上会自己变红。
func TestFenceCloseWaitIsTheDeclaredBudget(t *testing.T) {
	b, err := os.ReadFile("stdio_transport.go")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(string(b), "\r\n", "\n") // 工作树可能是 CRLF：不归一就切不到函数封口，围栏会静默扩成整份文件
	if !strings.Contains(src, "var stdioCloseWait = ") {
		t.Fatal("stdioCloseWait 不是 var（测试调不小它，只能真等满上限）")
	}
	i := strings.Index(src, "func (t *StdioTransport) Close()")
	if i < 0 {
		t.Fatal("找不到 Close：这条围栏的定位需要更新")
	}
	body := src[i:]
	if j := strings.Index(body, "\n}\n"); j > 0 {
		body = body[:j]
	}
	if !strings.Contains(body, "time.After(stdioCloseWait)") {
		t.Fatal("Close 的上限没吃 stdioCloseWait：换了一个写死的时长就绕过了这条规矩")
	}
}
