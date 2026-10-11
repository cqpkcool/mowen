package filesnap

// #93 的读侧闸门：一条 `cat-file --batch` 的 stdout，每次读取都要在限内等到回话。
//
// 为什么补在这一头（而不是 cmd.WaitDelay 或 ctx）：这三段等待是**不同**的等待 ——
//   - ctx 到点只 Kill 直接子进程（git），而把管道握着的往往是它拉起又没跟着走的 helper；
//   - WaitDelay 兜的是「等进程退出」那一句 cmd.Wait()；
//   - 而 StdoutPipe 那条路读到 EOF 之前**根本走不到** Wait —— 卡住的是读取本身，
//     前面两段闸门一道都够不着它。这才是登记在册的 #93。
//
// 本机为什么不能用更省事的两种写法（2026-10-07 实测口径，别当理论猜）：
//   - Windows 匿名管道的读端拒绝 SetReadDeadline（Go 的 os.Pipe 拿不到 IOCP 那个 overlapped 句柄），
//     所以没有「给句柄设个截止点」这条路；
//   - 把整段消费循环搬进协程、到点直接 return，会让那个协程在**调用方已经放掉该工作区锁之后**
//     继续 rename 用户文件 —— 那是比吊死更糟的坏法（用户会看到一半回退、且没人告诉他哪几个换了）。
//
// 于是这里搬进协程的只有「从管道里取一次原始字节」这一件事，**取到之后一律不经它的手**：
// 解析、落盘、rename 全留在调用方那一条协程上。到点没人回话就把这条流判死（之后每次读取
// 立刻回同一个错），调用方于是走已有的那条整批作废出口 —— 放弃之后不可能再写盘，
// 因为写盘的那几行代码压根不在被放弃的那一段里。
//
// 协程那一侧用的是**自己的**缓冲：判死之后它仍可能睡醒往那块私有缓冲里写字节，
// 但那块缓冲永远不会再被任何人读，也不会碰着 bufio 内部那份（否则就是两处同时写同一块内存）。

import (
	"errors"
	"io"
	"sync/atomic"
	"time"
)

// errReadStalled 读侧到点没回话。单独一个哨兵：调用方要拿它决定「先把进程带走再说」，
// 与「git 自己回了一句形状不对的东西」不是一类事（后者管道还活着，进程该由它自己收尾）。
var errReadStalled = errors.New("filesnap: 读侧到点没回话")

// batchReadIdleMax 是**两次字节之间**的静默上限，不是整批的总时限（总时限归 ctx 与
// restoreBatchTimeoutSec 管）。判据取「管道还在不在吐字节」而不是「这一条读了多久」：
// 一个几百 MB 的正文可以慢慢地流一整分钟，只要字节在动就不是卡住。
//
// 写成 var 而不是常量：用例要把它调小来判「到点真的返回」，而不是真等满十五秒
// （与 gitDrainWait 同一条纪律）。出厂值留足余量 —— 短了会把正常的大文件读成超时，
// 长了那条 revert 请求就白占着工作区锁。
var batchReadIdleMax = 15 * time.Second

// readGuard 给一条 reader 套上静默上限，并把「判死」记住。
type readGuard struct {
	r       io.Reader
	max     time.Duration
	stalled atomic.Bool
}

func newReadGuard(r io.Reader) *readGuard {
	return &readGuard{r: r, max: batchReadIdleMax}
}

// Read 一次读取，最多等 max。超时那一条路只可能走一次：判死之后每个调用立刻回同一个错。
//
// 判死之后不再往下读（而不是「再试一次」）：一旦某次静默，谁也不知道管道里接下来还会不会
// 吐出东西，而这条流的语义是按顺序切段的 —— 从这一格起后面的每一段都不可信，整批作废才是诚实的。
func (g *readGuard) Read(p []byte) (int, error) {
	if g.stalled.Load() {
		return 0, errReadStalled
	}
	type outcome struct {
		n   int
		err error
	}
	buf := make([]byte, len(p))
	ch := make(chan outcome, 1) // 容量 1：判死之后那个协程睡醒时不许因为没人收而卡在发送上
	go func() {
		n, err := g.r.Read(buf)
		ch <- outcome{n: n, err: err}
	}()
	timer := time.NewTimer(g.max)
	defer timer.Stop()
	select {
	case o := <-ch:
		if o.n > 0 {
			copy(p, buf[:o.n])
		}
		return o.n, o.err
	case <-timer.C:
		g.stalled.Store(true)
		return 0, errReadStalled
	}
}
