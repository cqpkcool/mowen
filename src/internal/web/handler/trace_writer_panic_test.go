package handler

// B3：轨迹写库队列只有一个消费协程 —— 一帧写入的 panic 不能带走它。
//
// 要防的真形态：apply 吃的是外部交进来的帧（DAO 写库、traceWrite.slot 解引用、insert 里的
// jsonx 取值）。它一 panic，`for t := range w.ch` 就地退出：剩下的帧永不处理、barrier 永不 close，
// 于是 submit 从队列满（64 格）那一步开始**持着 w.mu** 阻塞，finish() 卡在 barrier 上，
// RunChat 不返回。直接症状是「引擎的发布协程停摆」，而不是「这一条轨迹没写进去」。

import (
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// waitWithin 要求 fn 在 budget 内**返回**；不返回就是这条判据要抓的形状。
//
// 时间断言只写上界，绝不写「至少花了 budget」：后者在快机器上是假红，
// 而这里要防的正是「永不返回」，那种形状只有上界量得出来。
func waitWithin(t *testing.T, budget time.Duration, what string, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(budget):
		t.Fatalf("%s 在 %v 内没返回：那条协程（或屏障）已经不在了", what, budget)
	}
}

// TestTraceWriterKeepsDrainingAfterABadFrame 崩掉的那一帧跳过，后面的帧照旧按 FIFO 落地，
// 屏障与收尾都还活着。
func TestTraceWriterKeepsDrainingAfterABadFrame(t *testing.T) {
	var mu sync.Mutex
	var got []string
	panicked := atomic.Int32{}
	w := newTraceWriter(func(tv traceWrite) {
		if tv.rowID == "bomb" {
			panicked.Add(1)
			panic("模拟：一帧写入把 DAO 写崩了")
		}
		mu.Lock()
		got = append(got, tv.rowID)
		mu.Unlock()
	})

	w.submit(traceWrite{rowID: "r1", status: daosvc.TraceRunning, content: "前半"})
	w.submit(traceWrite{rowID: "bomb", status: daosvc.TraceRunning, content: "毒帧"})
	w.submit(traceWrite{rowID: "r2", status: daosvc.TraceDone, content: "尾段"})

	// 屏障必须答回来：消费协程还活着，barrier 才会被 close。
	waitWithin(t, 5*time.Second, "barrier()", w.barrier)
	// 收尾必须答回来：finish 先排空再关，卡在 barrier 上就等于 RunChat 不返回。
	waitWithin(t, 5*time.Second, "finish()", w.finish)

	mu.Lock()
	defer mu.Unlock()
	if n := panicked.Load(); n != 1 {
		t.Fatalf("毒帧只该崩一次（崩完之后队列继续），实际 %d", n)
	}
	if len(got) != 2 || got[0] != "r1" || got[1] != "r2" {
		t.Fatalf("毒帧之后的写入没落进来（顺序或存活被改坏）：%v", got)
	}
}

// TestTraceWriterBackfillContinuesAfterBadFrame 同一条真 DAO 通路上：建行落了、
// 中间一帧 UPDATE 崩了，最后一帧仍要写进**同一行**（库里的最终版是收尾那一版）。
//
// 这一条不许由上面那条 tap 版代替：tap 版的 apply 不碰库，验不了「崩一帧之后
// 真库里的行还是完整的那一版」——那正是 finish() 屏障要交付的东西。
func TestTraceWriterBackfillContinuesAfterBadFrame(t *testing.T) {
	conv, sid := newRecorderTestConv(t)
	base := traceApplyTo(conv)
	w := newTraceWriter(func(tv traceWrite) {
		if tv.content == "毒帧" {
			panic("模拟：一帧 UPDATE 崩在 DAO 里")
		}
		base(tv)
	})

	slot := ""
	w.submit(traceWrite{slot: &slot, insert: &daosvc.MessageRow{
		SessionID: sid, Role: daosvc.RoleTraceOutput, Content: "起"}})
	w.submit(traceWrite{slot: &slot, status: daosvc.TraceRunning, content: "毒帧"})
	w.submit(traceWrite{slot: &slot, status: daosvc.TraceDone, content: "尾段"})
	waitWithin(t, 10*time.Second, "finish()", w.finish)

	if slot == "" {
		t.Fatal("建行那一帧没落地：slot 至今是空，后面的回填没有对象")
	}
	rows, err := conv.ListTraceRows(sid)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rows {
		if r.Role != daosvc.RoleTraceOutput {
			continue
		}
		if r.Content != "尾段" || r.Status != daosvc.TraceDone {
			t.Fatalf("毒帧之后的回填没继续（或写到了别的行）：content=%q status=%d", r.Content, r.Status)
		}
		return
	}
	t.Fatal("库里没有输出子行")
}

// TestTraceWriterPostFinishPanicStaysInsideSubmit 队列已关之后的写入跑在**提交方**的协程上，
// 那一帧崩了同样不许把 panic 递回引擎的发布协程。
func TestTraceWriterPostFinishPanicStaysInsideSubmit(t *testing.T) {
	calls := atomic.Int32{}
	w := newTraceWriter(func(traceWrite) {
		calls.Add(1)
		panic("模拟：收尾之后的写入崩了")
	})
	w.finish()
	// panic 一旦逃出就是整个进程跟着崩（那正是回归的形态）；收住了才算通过。
	waitWithin(t, 5*time.Second, "finish 之后的 submit()", func() {
		w.submit(traceWrite{rowID: "r9", status: daosvc.TraceDone, content: "z"})
	})
	if calls.Load() != 1 {
		t.Fatalf("收尾后的写入没就地执行（或没走到崩溃那一步）：%d", calls.Load())
	}
}

// TestFence_TraceWritesGoThroughRecover 形状围栏：行为用例抓不到「只给消费协程加 recover、
// 把 submit 那条同步路忘了」之外的东西（不造毒帧的机器上照样全绿），所以源码层面钉住。
func TestFence_TraceWritesGoThroughRecover(t *testing.T) {
	raw, err := os.ReadFile("trace_writer.go")
	if err != nil {
		t.Fatalf("读取 trace_writer.go 失败：%v", err)
	}
	// 归一行尾再定位：工作树可能是 CRLF，裸 "\n}\n" 找不到封口（同 testFuncBody 的口径）。
	src := strings.ReplaceAll(string(raw), "\r\n", "\n")

	safely := testFuncBody(t, src, "func (w *traceWriter) applySafely(")
	for _, want := range []string{"recover()", "debug.Stack()", `LogOf("Trace")`} {
		if !strings.Contains(safely, want) {
			t.Fatalf("applySafely 缺少 %s：崩掉的那一帧必须说出口（带栈），否则只剩「画布少了一段输出」", want)
		}
	}
	if !strings.Contains(safely, "w.apply(t)") {
		t.Fatal("applySafely 不再调用 w.apply：那它守的不是这条队列")
	}

	consumer := testFuncBody(t, src, "func newTraceWriter(apply func(traceWrite)) *traceWriter {")
	if !strings.Contains(consumer, "w.applySafely(t)") {
		t.Fatal("消费协程还在裸调 w.apply：一帧 panic 就带走唯一那条协程，队列从此没人读")
	}
	submit := testFuncBody(t, src, "func (w *traceWriter) submit(")
	if !strings.Contains(submit, "w.applySafely(t)") {
		t.Fatal("submit 的收尾后同步路还在裸调 w.apply：那条 panic 会打死引擎的发布协程")
	}

	// 全文不许再有绕过 applySafely 的调用点（applySafely 自己那一处除外）。
	if n := strings.Count(src, "w.apply(t)"); n != 1 {
		t.Fatalf("w.apply(t) 出现 %d 次，期望只在 applySafely 里 1 次", n)
	}
}
