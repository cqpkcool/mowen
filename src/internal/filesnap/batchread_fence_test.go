package filesnap

// #93 的接线围栏：读侧那道闸门必须**接在**这条链上，且被放弃的那一段必须碰不到用户文件。
//
// 为什么这几条只能静态判（行为面在 batchread_test.go 里已经各有一格）：
//   - 「br 到底包的是 guard 还是裸管道」—— 接错那一格只在**真卡住的那一次**才显形，
//     而本机没法让 git 真的卡住；用例喂的是自己造的 reader，接错线时它照样绿。
//   - 「协程读的是私有缓冲还是调用方那块缓冲」—— 判死之后那个协程睡醒往哪写，
//     行为面要撞上「睡醒的时点」才算量到，那是时序题不是判据。
//   - 「判死 = 整批作废」—— 少这一支的表现是「300 个文件全记成失败」，而静默那格用的批只有
//     两条，第二条正好是作废那一条，看不出记账与作废的差别。

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"strconv"
	"strings"
	"testing"
)

func parseSnap(t *testing.T, name string) (*token.FileSet, *ast.File) {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, name, nil, 0)
	if err != nil {
		t.Fatalf("解析 %s 失败：%v", name, err)
	}
	return fset, f
}

// snapFunc 取顶层函数；取不到就当场红 —— 围栏找不到判据本体时不许「没找到＝通过」。
func snapFunc(t *testing.T, file *ast.File, where, name string) *ast.FuncDecl {
	t.Helper()
	for _, d := range file.Decls {
		if fd, ok := d.(*ast.FuncDecl); ok && fd.Name.Name == name {
			return fd
		}
	}
	t.Fatalf("%s 里没有 %s：改名或删掉了，这条围栏已经失明", where, name)
	return nil
}

func renderSnap(t *testing.T, fset *token.FileSet, n ast.Node) string {
	t.Helper()
	var buf bytes.Buffer
	if err := printer.Fprint(&buf, fset, n); err != nil {
		t.Fatalf("渲染语法节点失败：%v", err)
	}
	return buf.String()
}

// TestBatchStdoutIsGuardedBeforeTheReader 钉 writeBlobs 里那一句 bufio.NewReader 的**入参**。
//
// 收成「读的是 guard 这个标识符」而不是「代码里出现过 newReadGuard」：后者在接错线时仍然成立
// —— 建了 guard 却把裸管道交给 bufio（最省事的写歪法），行为面一个字都不会报。
func TestBatchStdoutIsGuardedBeforeTheReader(t *testing.T) {
	fset, file := parseSnap(t, "restore.go")
	fn := snapFunc(t, file, "restore.go", "writeBlobs")

	guardName := ""
	readerArg := ""
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if x, ok := n.(*ast.AssignStmt); ok && x.Tok == token.DEFINE && len(x.Lhs) == 1 && len(x.Rhs) == 1 {
			if call, ok := x.Rhs[0].(*ast.CallExpr); ok {
				if id, ok := call.Fun.(*ast.Ident); ok && id.Name == "newReadGuard" {
					if lhs, ok := x.Lhs[0].(*ast.Ident); ok {
						guardName = lhs.Name
					}
				}
			}
		}
		if c, ok := n.(*ast.CallExpr); ok && len(c.Args) == 1 {
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "NewReader" {
				if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "bufio" {
					readerArg = renderSnap(t, fset, c.Args[0])
				}
			}
		}
		return true
	})
	if guardName == "" {
		t.Fatal("writeBlobs 没有把 stdout 交给 newReadGuard：读侧那道闸门根本没接上（#93 回来了）")
	}
	if readerArg != guardName {
		t.Errorf("bufio.NewReader 的入参是 %q，期望 %q —— guard 建了却没被读，静默上限白设", readerArg, guardName)
	}
}

// TestGuardReadsIntoItsOwnBuffer 钉「被放弃的协程碰不到调用方的缓冲」。
func TestGuardReadsIntoItsOwnBuffer(t *testing.T) {
	fset, file := parseSnap(t, "batchread.go")
	fn := snapFunc(t, file, "batchread.go", "Read")
	if fn.Recv == nil {
		t.Fatal("Read 不是方法了：这条围栏认不出它是 readGuard.Read")
	}
	body := renderSnap(t, fset, fn.Body)

	// 底层那次读取的**实参**必须是 make 出来的那份，不能是形参 p。
	lowerArg := ""
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if c, ok := n.(*ast.CallExpr); ok && len(c.Args) == 1 {
			if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Read" &&
				renderSnap(t, fset, sel.X) == "g.r" {
				lowerArg = renderSnap(t, fset, c.Args[0])
			}
		}
		return true
	})
	if lowerArg == "" {
		t.Fatal("guard 里找不到那次底层读取（g.r.Read(...)）：判据已经失明")
	}
	if lowerArg == "p" {
		t.Error("协程直接往调用方那块缓冲里读：判死之后它睡醒就会写进 bufio 的眼")
	}
	if !strings.Contains(body, "make([]byte, len(p))") {
		t.Errorf("没有那份私有缓冲（应写成 make([]byte, len(p))），实际底层入参=%q", lowerArg)
	}
	// 投递用的 channel 必须有缓冲：没缓冲的话那个协程睡醒会卡在发送上，管道也就永远不关。
	if !strings.Contains(body, "make(chan outcome, 1)") {
		t.Error("结果 channel 没留缓冲：被放弃的协程发送时会永远卡住，管道也就永远不关")
	}
}

// TestStalledBatchAbortsTheWholeBatch 钉「判死 = 整批作废」那一支，而不是逐文件记账。
func TestStalledBatchAbortsTheWholeBatch(t *testing.T) {
	fset, file := parseSnap(t, "restore.go")
	fn := snapFunc(t, file, "restore.go", "consumeBatch")
	returned, recorded := false, false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		if ifs, ok := n.(*ast.IfStmt); ok && strings.Contains(renderSnap(t, fset, ifs.Cond), "errReadStalled") {
			b := renderSnap(t, fset, ifs.Body)
			if strings.Contains(b, "return err") {
				returned = true
			}
			if strings.Contains(b, "rep.Failed[") {
				recorded = true
			}
		}
		return true
	})
	if !returned {
		t.Error("读侧判死没有让整批作废：剩下的每条都会撞上同一堵墙，用户会看到「N 个文件回退失败」")
	}
	if recorded {
		t.Error("判死那一条被记进 rep.Failed：那是单文件失败的账，与「这台机器的 git 卡住了」两种出路")
	}
}

// TestFinishBatchCarriesTheStalledProcessAway 钉收口那一段：判死必须先 Kill 再 Wait。
//
// 顺序在这里是有后果的：cmd.Wait() 在进程还活着时不会返回，而那条进程正是「握着管道不说话」
// 的那一位 —— 把 Kill 挪到 Wait 之后等于没挪。
func TestFinishBatchCarriesTheStalledProcessAway(t *testing.T) {
	fset, file := parseSnap(t, "restore.go")
	fn := snapFunc(t, file, "restore.go", "finishBatch")
	killPos, waitPos := token.NoPos, token.NoPos
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		switch r := renderSnap(t, fset, c); {
		case strings.HasSuffix(r, ".Kill()") && killPos == 0:
			killPos = c.Pos()
		case r == "cmd.Wait()" && waitPos == 0:
			waitPos = c.Pos()
		}
		return true
	})
	if killPos == 0 {
		t.Fatal("finishBatch 不再把卡住的进程带走：那句「到点没回话」说出口之后人还吊在 Wait 上")
	}
	if waitPos == 0 {
		t.Fatal("finishBatch 不再 Wait：退出码与残余输出没人收了")
	}
	if killPos > waitPos {
		t.Errorf("Kill 排在 Wait 之后（kill=%v wait=%v）：那条进程正是握着管道不说话的，Wait 等不到它", killPos, waitPos)
	}
	if !strings.Contains(renderSnap(t, fset, fn.Body), "errReadStalled") {
		t.Error("finishBatch 不再认 errReadStalled：静默会被混进「读取快照正文中断」那句，两个不同的出路合成一句")
	}
}

// TestReadIdleBoundIsABatchSizedNumber 钉出厂值本身（与 #89「默认值要有一格按默认值量」同条纪律）。
//
// 用例都会临时调小它，所以**出厂**那一格在行为面永远是绿的：调成 1ms 会误伤正常的大文件读，
// 调成一小时等于没有闸门 —— 两头都只能静态量。
func TestReadIdleBoundIsABatchSizedNumber(t *testing.T) {
	fset, file := parseSnap(t, "batchread.go")
	secs := -1
	for _, d := range file.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.VAR {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok || len(vs.Names) != 1 || vs.Names[0].Name != "batchReadIdleMax" || len(vs.Values) != 1 {
				continue
			}
			bin, ok := vs.Values[0].(*ast.BinaryExpr)
			if !ok || bin.Op != token.MUL {
				t.Fatalf("batchReadIdleMax 的声明形状变了：这条闸门认不出出厂值")
			}
			lit, ok := bin.X.(*ast.BasicLit)
			if !ok {
				t.Fatal("batchReadIdleMax 的秒数不是字面量")
			}
			n, err := strconv.Atoi(lit.Value)
			if err != nil {
				t.Fatalf("读不懂 batchReadIdleMax 的秒数：%v", err)
			}
			if unit := renderSnap(t, fset, bin.Y); unit != "time.Second" {
				t.Fatalf("batchReadIdleMax 的单位是 %q，这条闸门的量纲判据已经失明", unit)
			}
			secs = n
		}
	}
	if secs < 0 {
		t.Fatal("找不到 batchReadIdleMax 的 var 声明：改成 const 的话用例就调不动它了")
	}
	if secs < 3 || secs > 120 {
		t.Errorf("batchReadIdleMax 出厂 = %d 秒：短于 3 秒会把几百 MB 的正常正文读成超时，长于 120 秒等于没有闸门", secs)
	}
}
