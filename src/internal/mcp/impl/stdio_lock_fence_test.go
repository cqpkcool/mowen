package impl

// 第 5 轮 · A2 的静态围栏：stdio_transport.go 必须真的把「状态」与「写管道」拆成两把锁。
//
// 行为判据在 stdio_write_lock_test.go，这一份补的是那些行为格子抓不到的形状：
//   - 谁把 pump / failAll / removePending 改成去拿写锁（今天全绿，因为那几个格子恰好没有并发的写）；
//   - 谁把 Close 里的通知改回「自己拿 writeMu」（那就又把 Kill 排在了一次堵死的写后面）；
//   - 谁把两把锁并回一把 mu（那种改动所有行为用例照旧绿，因为夹具里根本没有第二个读者在等）。
//
// 读语法树而不是 grep 文本：本文件的注释里就写着「持着 mu」「writeMu」这些字样，
// 用文本判「那句还在不在」会被注释喂出假绿（同 stdio_close_fence_test.go 开头那段理由）。
// 解析一律用 mode 0（注释不进语法树），渲染用 printer 打**单个节点**。

import (
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"strings"
	"testing"
)

// readFileForFence 读整份源码并把行尾折成 LF：工作树可能是 CRLF，不归一就切不到形状。
func readFileForFence(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// transportFuncs 把 stdio_transport.go 里的方法按「接收者 *StdioTransport」收成名字→渲染文本。
// 收不到任何一个点名要找的方法就判红：扫描器失明等于没有围栏（空集自废）。
func transportFuncs(t *testing.T) map[string]string {
	t.Helper()
	fset := token.NewFileSet()
	root, err := parser.ParseFile(fset, "stdio_transport.go", nil, 0)
	if err != nil {
		t.Fatalf("解析 stdio_transport.go 失败：%v", err)
	}
	out := map[string]string{}
	for _, d := range root.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Recv == nil || len(fn.Recv.List) != 1 {
			continue
		}
		var b strings.Builder
		if err := printer.Fprint(&b, fset, fn); err != nil {
			t.Fatalf("渲染 %s 失败：%v", fn.Name.Name, err)
		}
		out[fn.Name.Name] = b.String()
	}
	for _, name := range []string{"Open", "Close", "pump", "failAll", "removePending", "Request", "Notify",
		"writeFrame", "notifyExitWithin", "sendExitNotice"} {
		if _, ok := out[name]; !ok {
			t.Fatalf("语法树里没有方法 %s：要么被改名/删掉，要么扫描器已经看不见东西了（这条围栏随即失效，必须同步更新）", name)
		}
	}
	return out
}

// TestFenceStateAndWriteLocksAreSeparate 两把锁必须都在，且各守各的地方。
func TestFenceStateAndWriteLocksAreSeparate(t *testing.T) {
	src := readFileForFence(t, "stdio_transport.go")
	if !strings.Contains(src, "stateMu sync.Mutex") {
		t.Fatal("没有 stateMu：状态与写又并回一把锁了")
	}
	if !strings.Contains(src, "writeMu sync.Mutex") {
		t.Fatal("没有 writeMu：那一帧的写出没有自己的锁")
	}
	if strings.Contains(src, "mu         sync.Mutex") || strings.Contains(src, "mu sync.Mutex") {
		t.Fatal("旧的单锁 mu 又回来了")
	}

	fns := transportFuncs(t)
	// 只碰状态的地方一律不许排在那次写后面。
	for _, name := range []string{"pump", "failAll", "removePending", "Close"} {
		if strings.Contains(fns[name], "writeMu") {
			t.Errorf("%s 里出现了 writeMu：一次堵在满管道上的写会把它一起吞掉", name)
		}
	}
	// 写侧必须自己归还锁（defer），Close 弃权时才不会留下一把没人解的锁。
	if !strings.Contains(fns["writeFrame"], "t.writeMu.Lock()") ||
		!strings.Contains(fns["writeFrame"], "defer t.writeMu.Unlock()") {
		t.Error("writeFrame 不是「拿写锁 + defer 归还」：某一天的错误返回会把锁漏掉")
	}
	if !strings.Contains(fns["notifyExitWithin"], "defer t.writeMu.Unlock()") {
		t.Error("exit 通知协程不用 defer 归还写锁：Close 弃权那一路会留下永远没人解的锁")
	}
	// sendExitNotice 不自己拿锁（锁由调用方持有），否则会与 writeFrame 那条嵌套成死锁。
	if strings.Contains(fns["sendExitNotice"], "writeMu") {
		t.Error("sendExitNotice 自己拿写锁：它只允许在被持锁的上下文里调用")
	}
	// Close 的礼貌信必须走上限那一层，而不是裸等写锁。
	if !strings.Contains(fns["Close"], "notifyExitWithin(stdioExitTryWait)") {
		t.Error("Close 不再通过 notifyExitWithin(stdioExitTryWait) 发 exit：上限被绕过，退出时长又交回子进程手里")
	}
	// 上限写成 var 只为测试可调小（与 stdioCloseWait 同一族规矩）。
	if !strings.Contains(src, "var stdioExitTryWait = ") {
		t.Error("stdioExitTryWait 不是 var：用例调不小它，只能真等满上限")
	}
}

// TestFenceKillIsNotBehindTheWriteLock Close 里 Kill 的位置：它排在通知那一步之后，
// 而通知那一步现在是有上限的，所以 Kill 永远走得到。这里钉的是「Kill 不许被挪进任何锁里」。
func TestFenceKillIsNotBehindTheWriteLock(t *testing.T) {
	fns := transportFuncs(t)
	body := fns["Close"]
	i := strings.Index(body, "Process.Kill()")
	if i < 0 {
		t.Fatal("Close 里没有了 Process.Kill()：满管道上那次写再也没有别的手段解开")
	}
	// Kill 之前只允许出现「状态锁的取还」和一次带上限的通知，不允许出现任何裸的写锁取用。
	before := body[:i]
	for _, bad := range []string{"writeMu.Lock()", "<-t.readerDone"} {
		if strings.Contains(before, bad) {
			t.Errorf("Kill 之前出现了 %s：要么它排在堵死的写后面，要么它前面还有一段无上限的等待", bad)
		}
	}
}
