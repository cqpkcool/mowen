package impl

// 第 5 轮 · A2：一次堵在满管道上的 stdin 写，不许把 Close、pump 的响应派发、EOF 时的 failAll 一起吞掉。
//
// 旧接线是一把 `mu` 同时管「状态」和「写管道」。子进程不读 stdin 时（崩了但还活着、或正卡在
// 一个长工具调用里），OS 管道缓冲填满之后 Write 就不返回了，而那一次写是**持着 mu** 做的：
//   - Close 进不去（拿不到 mu）→ 走不到 Process.Kill()，而那才是唯一能把这次写解开的动作；
//   - pump 派发响应拿不到 mu → 已经在飞的请求既收不到回答也收不到失败；
//   - EOF 时 failAll 拿不到 mu → 挂起的调用连「连接没了」这个通知都收不到。
// 于是 Reload 与托盘退出那条收尾链整条卡死：屏幕上什么都没有了，进程死活不退出，还握着数据根的锁
// 和监听端口，此后每一次双击都被自己的单实例锁判成「已有实例在跑」（同 stdioCloseWait 那一族死法）。
//
// 现在 mu 拆成 stateMu（只护 closed/pending/lastLog）与 writeMu（只护那一帧的写出），
// Close 的礼貌通知改走 notifyExitWithin（上限 stdioExitTryWait）。
//
// 用假管道而不是真子进程：判据要「写一定堵着」当**前提**而不是运气，理由同 stalledTransport
// （拿真孙子进程跑那种格子，要么留进程在机上，要么静悄悄地不走超时那一支）。
// 时间断言一律写成「必须在 D 内答回来」，绝不写「至少花了 D」。

import (
	"bufio"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/mcp/model"
)

// oneLineThenStall 是「吐一行就不说话了」的那根假 stdout：pump 读到那一行会去派发，
// 之后再 Read 就永远阻塞（子进程还连着、只是不吭声），好让派发这一件事单独成为判据。
type oneLineThenStall struct {
	line    string
	i       int
	release chan struct{}
}

func (r *oneLineThenStall) Read(p []byte) (int, error) {
	if r.i < len(r.line) {
		n := copy(p, r.line[r.i:])
		r.i += n
		return n, nil
	}
	<-r.release
	return 0, io.ErrClosedPipe
}

// stallPipe 是「写进去就不返回」的那根假 stdin：填满的真 os.Pipe 就是这个形状。
type stallPipe struct {
	entered chan struct{} // 第一次进 Write 时报一声：写确实堵在里头了
	release chan struct{} // 放闸：让那一次写回工
}

func (p *stallPipe) Write(b []byte) (int, error) {
	select {
	case p.entered <- struct{}{}:
	default:
	}
	<-p.release
	return len(b), nil
}

// stalledWriteTransport 造一台「writer 已接上、但每一次写都堵死」的传输。
func stalledWriteTransport(t *testing.T) (*StdioTransport, *stallPipe) {
	t.Helper()
	pipe := &stallPipe{entered: make(chan struct{}, 1), release: make(chan struct{})}
	tr := NewStdioTransport(model.NewBuilder("stuck-write").Build())
	tr.writer = bufio.NewWriter(pipe)
	t.Cleanup(func() {
		select {
		case <-pipe.release:
		default:
			close(pipe.release) // 别在测试进程里留一个永远堵着的写协程
		}
	})
	return tr, pipe
}

// blockOneRequest 起一个「正堵在写里」的请求，并等到它真的进到那次写才算夹具铺开。
func blockOneRequest(t *testing.T, tr *StdioTransport, pipe *stallPipe) {
	t.Helper()
	go func() {
		_, _ = tr.Request(jsonx.NewObject().Put("method", "tools/call"), 60_000)
	}()
	select {
	case <-pipe.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("那个写根本没进到管道里：夹具没铺开，判决不作数")
	}
}

// TestCloseIsNotSwallowedByStuckStdinWrite 正身：满管道上有一个写时，Close 必须答得回来并真把 closed 记上。
//
// 上限不调小，按生产的 stdioExitTryWait 判：那一格的名头就是用户退出时白等的时长
// （台账的 MW3 把 stdioExitTryWait 改成五分钟，只有按默认值判的这一格会红）。
func TestCloseIsNotSwallowedByStuckStdinWrite(t *testing.T) {
	tr, pipe := stalledWriteTransport(t)
	blockOneRequest(t, tr, pipe)

	mustAnswerWithin(t, 3*time.Second, "StdioTransport.Close()（有一个写正堵在满管道上）", tr.Close)

	tr.stateMu.Lock()
	closed := tr.closed
	tr.stateMu.Unlock()
	if !closed {
		t.Error("Close 没把自己记成已关：第二次进来还要再走一轮")
	}

	// 第二道闸：Close 之后的新请求必须当场被拒，而不是排到那把堵死的写锁后面。
	rejected := make(chan error, 1)
	go func() {
		_, err := tr.Request(jsonx.NewObject().Put("method", "ping"), 10_000)
		rejected <- err
	}()
	select {
	case err := <-rejected:
		if err == nil || !strings.Contains(err.Error(), "已关闭") {
			t.Errorf("Close 之后的请求没有当场被拒，而是：%v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close 之后的新请求排到了那把堵死的写锁后面：满管道又吞掉了一条调用链")
	}
}

// TestEofFailAllIsNotSwallowedByStuckWrite pump 撞见 EOF 时的收尾只许碰状态：
// 它一旦被写锁排在后面，那些挂着等响应的调用就连「连接没了」这句都收不到。
func TestEofFailAllIsNotSwallowedByStuckWrite(t *testing.T) {
	tr, pipe := stalledWriteTransport(t)
	blockOneRequest(t, tr, pipe)
	mustAnswerWithin(t, 2*time.Second, "failAll()（pump 撞见 EOF 时的收尾）", tr.failAll)
}

// TestRealPumpDispatchesResponseWhileWriteIsStuck 走**真的** pump 协程：写还堵着的时候，
// 子进程先前那条回复必须照样投递得出去。
//
// 不在测试里重算 pump 的派发逻辑——那种格子对产品码永远是绿的（把 pump 改回一把锁它也照样绿），
// 所以这里把 reader 换成一根「给一行响应、之后不说话了」的假管道，让 pump 自己去取 pending。
func TestRealPumpDispatchesResponseWhileWriteIsStuck(t *testing.T) {
	tr, pipe := stalledWriteTransport(t)
	blockOneRequest(t, tr, pipe)

	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	tr.readerDone = make(chan struct{})
	tr.reader = bufio.NewReader(&oneLineThenStall{
		line:    `{"jsonrpc":"2.0","id":77,"result":{"ok":true}}` + "\n",
		release: release,
	})

	ch := make(chan jsonx.Object, 1)
	// 注册 pending 要拿状态锁，所以这一句也得上限：「写锁并回状态锁」那种变异体下
	// 这把锁正被一次堵死的写占着，裸拿会让整份文件挂到 go test 自己的超时，
	// 判决就成了台账不认的 INVALID。拿得上限之后它同时是一条判据——
	// 一把永远拿不到的锁，正是吞掉派发的那个东西。
	mustAnswerWithin(t, 2*time.Second, "把响应挂进 pending（要拿状态锁）", func() {
		tr.stateMu.Lock()
		defer tr.stateMu.Unlock()
		tr.pending[77] = ch
	})
	go tr.pump()

	select {
	case msg := <-ch:
		if msg == nil || !msg.Has("result") {
			t.Fatalf("派发到了但内容不对：%v", msg)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("pump 派发不了响应：它排在了一把堵死的写锁后面")
	}
}

// TestExitNoticeDoesNotLeakWriteLock Close 弃权之后，那封礼貌信不许把写锁永久占住。
//
// 这一格判的是 notifyExitWithin 里那句 `defer t.writeMu.Unlock()`：换成「由调用方归还」那种写法，
// 弃权那一路就留下一把永远没人解的锁，此后这条传输的每一次写都排在它后面。
// 放闸之后才判，是为了让那个通知协程真的拿到过锁（它拿锁→写→归还，全程在 within 之外）。
func TestExitNoticeDoesNotLeakWriteLock(t *testing.T) {
	tr, pipe := stalledWriteTransport(t)
	old := stdioExitTryWait
	stdioExitTryWait = 5 * time.Millisecond // 逼 Close 走弃权那一路
	t.Cleanup(func() { stdioExitTryWait = old })

	blockOneRequest(t, tr, pipe)
	// 这一句也带上限：弃权那一路的前提就是 Close 答得回来。
	// 「写锁并回状态锁」那一格的变异体会在这里把 Close 永远挂住，
	// 裸调的话 go test 只能等到自己的超时 panic，判决变成 INVALID——那是台账不认的。
	mustAnswerWithin(t, 2*time.Second, "Close()（通知上限 5ms，必须走弃权那一路）", tr.Close)
	close(pipe.release) // 管道松开了：堵着的写与通知协程先后回工

	done := make(chan error, 1)
	go func() { done <- tr.Notify(jsonx.NewObject().Put("method", "notifications/cancelled")) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("Close 弃权那一路把写锁吞了：后续每一次写都排在一把没人解的锁后面")
	}
}
