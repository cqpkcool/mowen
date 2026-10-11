package handler

import (
	"sync"
	"testing"
	"time"

	agentsvc "github.com/mowen/mowen-go/src/internal/agent/services"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// recLog 一条被应用过的写入（按应用顺序记录）。
type recLog struct {
	rowID   string
	status  int
	content string
	kind    string // "content" | "reasoning"
}

// writeTap 一个「可以按需卡住的 apply」+ 按序落地的流水。
//
// 没有令牌时消费协程就停在下一次写入上 —— 有了这个开关，
// 「异步 / 排队 / 排空」三件事才是可观测的事实，而不是读代码的印象。
type writeTap struct {
	mu     sync.Mutex
	logs   []recLog
	tok    chan struct{}
	paused bool // 闸门合上：之后的每一次写入都停在 apply 里，直到 resume
}

func newWriteTap() *writeTap { return &writeTap{tok: make(chan struct{}, 64)} }

func (w *writeTap) apply(t traceWrite) {
	<-w.tok
	for {
		w.mu.Lock()
		p := w.paused
		w.mu.Unlock()
		if !p {
			break
		}
		time.Sleep(time.Millisecond)
	}
	k := "content"
	if t.reasoning {
		k = "reasoning"
	}
	w.mu.Lock()
	w.logs = append(w.logs, recLog{t.rowID, t.status, t.content, k})
	w.mu.Unlock()
}

// release 放行 n 次写入。
func (w *writeTap) release(n int) {
	for i := 0; i < n; i++ {
		w.tok <- struct{}{}
	}
}

// pause 把闸门合上：之后的每一次写入都停在 apply 里，直到 resume。
//
// 为什么不是「把剩余令牌抽干净」：releaseForever 那条补令牌协程在 close(stop) 那一瞬
// 还可能再塞一枚进去，「抽干净」是个竞态。用来判「队列还开着吗」的闸门必须说话算话，
// 否则红绿就成了运气（表现是偶发红，最容易被当成环境噪声放过去）。
func (w *writeTap) pause() {
	w.mu.Lock()
	w.paused = true
	w.mu.Unlock()
}

// resume 重新放行；配合 t.Cleanup 用，失败路径上也不会留一条卡死的协程。
func (w *writeTap) resume() {
	w.mu.Lock()
	w.paused = false
	w.mu.Unlock()
}

// releaseForever 持续放行。返回的 stop 必须**晚于** finish() 调用，
// 否则 finish 会等最后一枚令牌而来不回来。
func (w *writeTap) releaseForever() func() {
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			case w.tok <- struct{}{}:
			}
		}
	}()
	return func() { close(stop) }
}

func (w *writeTap) got() []recLog {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]recLog(nil), w.logs...)
}

// newDBTappedRecorder 造一个录制器：写库前面加一道可控闸门，**放行之后真的写进 SQLite**。
//
// 「Finish 返回时库里已经是收尾那一版」这条契约只能在真库上验：闸门照旧卡住每一次写入
// （不等排空就必然读到旧值，红得稳定而不是偶发），只是被卡住的那一步最终会落进 SQLite。
//
// 建行也走队列之后（T-22），「只换 apply、不碰库」的那种 tap 已经没法再断言任何东西 ——
// 库里会一行轨迹都没有，所以这里只留真库这一版。
//
// 换的是**整只 writer**而不是它的 apply 字段：消费协程已经在读那个字段，
// 从测试里改它本身就是一次数据竞争（这台机器跑不了 -race，更不能在测试里埋）。
func newDBTappedRecorder(t *testing.T, conv daosvc.IConversationDao, sid string) (*traceRecorder, *writeTap) {
	t.Helper()
	rec := newTraceRecorder(conv, sid, "t")
	rec.flushEvery = 0
	write := traceApplyTo(conv)
	tap := newWriteTap()
	rec.w = newTraceWriter(func(w traceWrite) {
		tap.apply(w)
		write(w)
	})
	return rec, tap
}

// TestTraceWriterAppliesInOrder FIFO 是这套异步的命门：轨迹行的 status 只有 1→0 一个方向，
// 内容只有「越写越长」一个方向，一旦乱序，表现就是刷新后节点永远在呼吸、
// 或者尾段内容被前一帧的空串盖掉。这里连发同三帧，要求落地顺序与提交顺序一致。
func TestTraceWriterAppliesInOrder(t *testing.T) {
	tap := newWriteTap()
	tap.release(3)
	w := newTraceWriter(tap.apply)
	w.submit(traceWrite{rowID: "r1", status: daosvc.TraceRunning, content: "半句"})
	w.submit(traceWrite{rowID: "r1", status: daosvc.TraceRunning, content: "半句整句"})
	w.submit(traceWrite{rowID: "r1", status: daosvc.TraceDone, content: ""})
	w.finish()

	logs := tap.got()
	if len(logs) != 3 {
		t.Fatalf("三帧必须都落地（不做合并），实际 %d", len(logs))
	}
	if logs[0].content != "半句" || logs[1].content != "半句整句" {
		t.Fatalf("落地顺序反了/被合并了：%+v", logs)
	}
	if logs[2].status != daosvc.TraceDone {
		t.Fatalf("最后一帧不是置完成：%+v", logs[2])
	}
}

// TestTraceWriterDoesNotBlockSubmitter 提交方（引擎的发布协程）不能等 SQLite。
// 这正是这次改动的全部目的：一次几百 KB 的 UPDATE 压在发布协程上，
// 用户看到的直接症状就是流式输出卡一下。
func TestTraceWriterDoesNotBlockSubmitter(t *testing.T) {
	tap := newWriteTap() // 一枚令牌都不给：第一次写入会一直卡住
	w := newTraceWriter(tap.apply)
	w.submit(traceWrite{rowID: "r1", status: daosvc.TraceRunning, content: "x"})

	done := make(chan struct{})
	go func() {
		w.submit(traceWrite{rowID: "r2", status: daosvc.TraceDone, content: "y"})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("apply 还堵着，submit 就跟着堵了 —— 写库没有挪出提交方")
	}
	stop := tap.releaseForever()
	w.finish()
	stop()
}

// TestTraceWriterFinishDrains finish() 必须等已排队的写入全部落地：
// RunChat 返回之后调用方链路上还要读这个会话（泵停后的 loadHistory 对账、补发 DONE 时的
// historyJson、任务终态），收尾的写还在队列里，那些读出来就缺尾段 ——
// 这条契约不能被异步化悄悄废掉。（为什么不是「DONE 帧那一次读」：见 traceWriter 第 3 条。）
func TestTraceWriterFinishDrains(t *testing.T) {
	tap := newWriteTap()
	w := newTraceWriter(tap.apply)
	w.submit(traceWrite{rowID: "r1", status: daosvc.TraceRunning, content: "a"})
	w.submit(traceWrite{rowID: "r2", status: daosvc.TraceRunning, content: "b"})
	w.submit(traceWrite{rowID: "r3", status: daosvc.TraceRunning, content: "c"})
	stop := tap.releaseForever()
	w.finish() // 放行要一直开着，finish 自己会排空
	stop()

	if n := len(tap.got()); n != 3 {
		t.Fatalf("finish 没排空队列：%d/3 条落地", n)
	}
}

// TestTraceWriterIdempotentFinishAndPostFinishSubmit 收尾要能重复调（RunChat 的异常路径上
// 可能走到两次），且收尾之后再来的写入必须就地同步写 —— 排进已关闭的队列是 panic，
// 丢掉则是静默缺数据。
func TestTraceWriterIdempotentFinishAndPostFinishSubmit(t *testing.T) {
	tap := newWriteTap()
	tap.release(8)
	w := newTraceWriter(tap.apply)
	w.submit(traceWrite{rowID: "r1", status: daosvc.TraceRunning, content: "a"})
	w.finish()
	w.finish()
	w.submit(traceWrite{rowID: "r2", status: daosvc.TraceDone, content: "b"})

	logs := tap.got()
	if len(logs) != 2 || logs[1].rowID != "r2" {
		t.Fatalf("收尾后的写入没就地执行（或重复 finish 出了问题）：%+v", logs)
	}
}

// TestTraceRecorderDeltaPathReleasesLockBeforeWrite 这条是这次改动真正要防的回归：
// 轨迹写入原先是在 traceRecorder 那把 mu 里做的，于是一个模型节点的长输出会把
// 其它节点的 node_run / tool_end 一起钉住（它们全在同一个发布协程上排队等那把锁）。
//
// 判据：第一帧的写库还卡在令牌上时，后面的节点事件必须照常处理完；
// 处理完了才谈得上「没被钉住」，所以最后回到库里验两条输出各归各的节点。
func TestTraceRecorderDeltaPathReleasesLockBeforeWrite(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	// 数据源必须是真库：建行现在也在队列里（T-22），tap 版 apply 会把建行一起吞掉，
	// 于是最后那两句「各归各的节点」根本读不到行。
	rec, tap := newDBTappedRecorder(t, conv, sid)

	nodeRun := func(nodeID, name string, step int) {
		rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN, "runId", "r", "nodeId", nodeID,
			"nodeType", "model", "taskDesc", name, "status", "running", "step", step))
	}
	delta := func(nodeID, text string, step int) {
		rec.OnEvent(agentsvc.Of(agentsvc.DELTA, "text", text,
			"nodeType", "model", "nodeId", nodeID, "step", step))
	}

	nodeRun("n1", "模型一", 1) // 这一次写入此刻还卡着
	done := make(chan struct{})
	go func() {
		delta("n1", "输出中", 1)
		nodeRun("n2", "模型二", 2)
		delta("n2", "第二个节点也在输出", 2)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("一次还没落库的写入把后续事件钉住了 —— 锁还压着 I/O")
	}

	stop := tap.releaseForever()
	rec.Finish()
	stop()

	rows, err := conv.ListTraceRows(sid)
	if err != nil {
		t.Fatal(err)
	}
	var outs []string
	for _, r := range rows {
		if r.Role == daosvc.RoleTraceOutput {
			outs = append(outs, r.Content)
		}
	}
	if len(outs) != 2 {
		t.Fatalf("两个模型节点应各有一条输出子行，实际 %d 条（%v）", len(outs), outs)
	}
	if outs[0] != "输出中" || outs[1] != "第二个节点也在输出" {
		t.Fatalf("输出内容不对（丢帧或串了节点）：%q", outs)
	}
}

// TestTraceRecorderFinishWaitsForWrites Finish 必须等收尾写入真的落进库才返回。
// 与上一条是一对：一条钉「不该等的别等」，一条钉「该等的必须等」。
//
// 判据要能稳定红，不能靠"读得比写得快"：这里一枚令牌都不给，于是 Finish 若不排空就会
// 立刻返回（红），排了空就会一直堵在令牌上（不返回，也红得确定）；只有"放行 + 排空"
// 这一条路径走得通。数据源必须是真库 —— 这条契约的内容就是"库里那一版"。
func TestTraceRecorderFinishWaitsForWrites(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	rec, tap := newDBTappedRecorder(t, conv, sid)

	rec.OnEvent(agentsvc.Of(agentsvc.NODE_RUN, "runId", "r", "nodeId", "n1",
		"nodeType", "model", "taskDesc", "模型一", "status", "running", "step", 1))
	rec.OnEvent(agentsvc.Of(agentsvc.DELTA, "text", "尾段内容",
		"nodeType", "model", "nodeId", "n1", "step", 1))

	finished := make(chan struct{})
	go func() {
		rec.Finish()
		close(finished)
	}()
	select {
	case <-finished:
		t.Fatal("写库还堵在闸门上，Finish 就返回了：DONE 帧会读出一条缺尾段的轨迹")
	case <-time.After(300 * time.Millisecond):
	}

	stop := tap.releaseForever()
	defer stop()
	select {
	case <-finished:
	case <-time.After(60 * time.Second):
		t.Fatal("放行之后 Finish 仍不返回：排空没有真的等队列")
	}

	rows, err := conv.ListTraceRows(sid)
	if err != nil {
		t.Fatal(err)
	}
	var sawOut bool
	for _, r := range rows {
		if r.Role == daosvc.RoleTraceOutput {
			sawOut = true
			if r.Content != "尾段内容" || r.Status != daosvc.TraceDone {
				t.Fatalf("Finish 返回时收尾写入还没落地：content=%q status=%d", r.Content, r.Status)
			}
		}
	}
	if !sawOut {
		t.Fatal("没有输出子行")
	}
}

// TestTraceRecorderAwaitWritesWaits 屏障本身要能被证伪：awaitWrites 必须真的等，
// 否则「逐帧写、逐帧读」的那批用例全在读上一帧的状态（偶发红，最容易被骗过去的那种）。
//
// 这里刻意不靠"读得比写得快"去赌：闸门上一枚令牌都不给，于是 awaitWrites 不返回是**必然**，
// 它返回了就说明屏障没等。
func TestTraceRecorderAwaitWritesWaits(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	rec, tap := newDBTappedRecorder(t, conv, sid)
	ev := func(name string, kv ...any) {
		args := append([]any{"runId", "r", "nodeId", "n1", "nodeType", "model", "step", 1}, kv...)
		if name == agentsvc.NODE_RUN {
			args = append(args, "taskDesc", "模型一", "status", "running")
		}
		rec.OnEvent(agentsvc.Of(name, args...))
	}
	ev(agentsvc.NODE_RUN)
	ev(agentsvc.DELTA, "text", "前半") // 第一次刷：建行是同步的，还没有异步写
	ev(agentsvc.DELTA, "text", "后半") // 第二次刷：全文 UPDATE，此刻堵在闸门上

	returned := make(chan struct{})
	go func() {
		rec.awaitWrites()
		close(returned)
	}()
	select {
	case <-returned:
		t.Fatal("写库还压在闸门上，awaitWrites 就返回了：屏障是空的")
	case <-time.After(300 * time.Millisecond):
	}

	stop := tap.releaseForever()
	defer stop()
	select {
	case <-returned:
	case <-time.After(60 * time.Second):
		t.Fatal("放行之后 awaitWrites 仍不返回")
	}
	rows, err := conv.ListTraceRows(sid)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Role == daosvc.RoleTraceOutput {
			if r.Content != "前半后半" {
				t.Fatalf("屏障返回之后读到的还是上一帧：%q", r.Content)
			}
			return
		}
	}
	t.Fatal("没有输出子行")
}
