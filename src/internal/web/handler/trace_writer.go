package handler

import (
	"runtime/debug"
	"sync"

	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// 执行轨迹行的异步写库通道。
//
// 为什么需要它：轨迹落库原先是在 traceRecorder 的 r.mu 里、在引擎的发布协程上同步做的。
// 模型节点每 500ms 刷一次产出，刷一次就把「到目前为止的整段输出」整条 UPDATE 回去 ——
// 一次写几百 KB 的 UPDATE 落在单连接的 SQLite 上（SetMaxOpenConns(1)），期间引擎的发布协程
// 是停着的，用户看到的直接症状就是流式输出卡一下。同时 r.mu 还被这场 I/O 占着，
// 其它节点的 node_run / tool_end 写入全被钉在后面。
//
// 三条设计选择，每条都有理由：
//
//  1. **FIFO，不做「同格只留最新」的合并**。合并会把「置完成」那一帧和「写尾段内容」那一帧
//     压成谁后到谁说了算 —— 轻则残留 status=1（刷新后节点一直在呼吸），重则尾段内容丢掉。
//     节流已经把入队频率钉在每节点 2 次/秒，量级根本不需要合并，不值得拿正确性去换。
//  2. **队列满时阻塞入队，而不是就地写**。就地写会跑到同一行的后续队列前面去，等于自己造反序。
//     真堵到这里说明 SQLite 才是瓶颈，那时慢的是该慢的，不该靠打乱顺序蒙过去。
//  3. **finish() 同步等排空，且排空之后才允许 RunChat 返回**。RunChat 一返回，调用方链路上
//     还有一串读这个会话的地方（SSE 泵停帧后的 loadHistory 对账、收尾补发 DONE 时的
//     historyJson → attachTraceRows、任务终态与明细面板）。收尾的写还在队列里，
//     那些读出来的就是缺尾段的轨迹。
//     这条是硬的：挪异步可以，「写比读先到」不能挪。
//     （引擎在 run 收尾时自己发的那一帧 DONE 读得更早 —— 总线的订阅者是内联调用的，
//     那一刻还在 RunForWorker 里面。那一帧的 history 本来就是尽力而为，
//     由 safeHistory 之后泵停时的 loadHistory 对账兜底，不归这条屏障管。）
//
// 第 4 条是回合 4 补上的（T-22）：**建行也走同一条队列**。上面那三条只把 UPDATE 挪了出去，
// 四条 `AppendChatLogRow` 留在 `r.mu` 里同步做 —— 它同样是单连接 SQLite 上的一次写
// （还要先 `sessionExists` 读一次），于是「锁内做 I/O」这个形状只治了一半。
// 挪出去之后顺序仍然成立：一行自己的回填必然排在它自己的建行之后（FIFO），
// 前提是回填**在执行时**才取行号（见 traceWrite.slot）。
type traceWrite struct {
	// slot 指向该行行号的存放处（traceNodeRecord 的字段）。建行帧把 AppendChatLogRow
	// 返回的 id 写进这一格，回填帧在**执行时**才读它。
	//
	// 为什么是指针而不是值：提交回填的那一刻，建行多半还在队列里，行号还不存在。
	// 旧形状靠「建行同步、所以行号已到手」勉强成立；建行进队之后那条前提就没了，
	// 按值取会提交一串空 rowID 的帧（表现：刷新后节点永远在呼吸、尾段内容不见）。
	// 读写这一格的只有消费协程自己（提交方只递指针），所以不再需要那把锁。
	slot *string
	// rowID 只服务「行号早已确定」的帧（测试直接喂行号）。slot 非空时以 slot 为准。
	rowID     string
	status    int
	content   string
	reasoning bool // true = 只回填 reasoning 列，不碰 status/content

	// insert 非空 = 一条建行帧：做一次 AppendChatLogRow，把返回的行号写进 slot（若有）。
	insert *daosvc.MessageRow

	// barrier 非空表示这不是一条写入，而是一枚「排到我这里为止」的哨兵：
	// 消费协程看到它就 close，提交方据此知道自己之前的所有写入都已落地。
	// FIFO 让这一件事成立；也因此哨兵绝不能与写入混在同一个值里（见 barrier()）。
	barrier chan struct{}
}

// traceWriter 一条 FIFO 写库队列 + 一个消费协程。零值不可用，必须经 newTraceWriter。
type traceWriter struct {
	apply func(traceWrite)

	mu     sync.Mutex
	ch     chan traceWrite
	closed bool
	wg     sync.WaitGroup
}

// newTraceWriter 起消费协程。apply 由调用方给，负责真正的 DAO 写入；
// 它会在**不持有 traceRecorder 锁**的情况下被调用，因此不要再在里面取那把锁。
func newTraceWriter(apply func(traceWrite)) *traceWriter {
	w := &traceWriter{apply: apply, ch: make(chan traceWrite, 64)}
	w.wg.Add(1)
	go func() {
		defer w.wg.Done()
		for t := range w.ch {
			if t.barrier != nil {
				// 哨兵不是写入：它只代表「排在我前面的都写完了」。队列是 FIFO，
				// 所以在这里 close 就是那条屏障语义。
				close(t.barrier)
				continue
			}
			w.applySafely(t)
		}
	}()
	return w
}

// applySafely 执行一帧写入，把这一帧自己的 panic 收在帧内。
//
// 为什么必须有：一条队列只有**一个**消费协程。apply 吃的是外部交进来的帧
// （DAO 写库、traceWrite.slot 解引用、insert 里的 jsonx 取值），它一 panic，
// `for t := range w.ch` 就地退出 —— 通道里剩下的帧永远不会再处理，barrier 也永远不会被 close：
//   - submit 从队列满（64 格）那一步开始阻塞，而且阻塞时**持着 w.mu**，于是所有提交方一起钉死；
//   - finish() 卡在 barrier 上等一个再也不会来的 close，RunChat 不返回；
//   - 直接症状是「引擎的发布协程停摆」，而不是「这一条轨迹没写进去」。
//
// 崩掉的那一帧必须说出口（带栈）：否则表现只剩「画布上少了一段输出」，无线索可查。
// 跳过这一帧不破坏 FIFO —— 其余帧仍按原顺序落地，只是这一帧的内容缺失。
func (w *traceWriter) applySafely(t traceWrite) {
	defer func() {
		if r := recover(); r != nil {
			common.LogOf("Trace").Errorf("轨迹写入崩在一帧上（跳过该帧，队列继续）：%v\n%s", r, debug.Stack())
		}
	}()
	w.apply(t)
}

// barrier 阻塞到「调用此刻之前提交的所有写入」都已经落到库里，队列本身继续可用。
//
// 生产侧的唯一用处是 finish()：先排空再关通道，比「关了再等」少一个
// 「关闭瞬间还有 submit 在飞」的判定。测试侧用它代替「写完立刻读」的假设 ——
// 异步化之后，逐帧断言必须先过一道屏障，否则读到的就是上一帧的状态（表现是
// 偶发红，而不是稳定红，最容易被骗过去）。
func (w *traceWriter) barrier() {
	if w == nil {
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return // 已经关队列 = 已经排空（finish 里 barrier 先于 close）
	}
	ch := make(chan struct{})
	w.ch <- traceWrite{barrier: ch}
	w.mu.Unlock()
	<-ch
}

// submit 排队一次写入。已经 finish 之后仍来的写入（不该发生，但兜住）就地同步执行，
// 保证不丢。持锁发送是有意的：这把锁同时是「closed 判定」和「入队」的线性化点，
// 放开去发送会有向已关闭通道发送的 panic 窗口。
func (w *traceWriter) submit(t traceWrite) {
	if w == nil {
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		w.applySafely(t) // 队列已关：这一条写在**调用方**的协程上，更要收住
		return
	}
	w.ch <- t
	w.mu.Unlock()
}

// finish 关闭队列并等消费协程把已排队的写入全部做完。可重复调用。
func (w *traceWriter) finish() {
	if w == nil {
		return
	}
	// 先排空再关：反过来（先 close 再 Wait）会留一个「已 closed 但提交方还没看到 closed」
	// 的窗口，那条 submit 就是 send on closed channel。barrier 自己持锁入队，
	// 与下面的 closed 判定共用同一把锁，窗口是关死的。
	w.barrier()
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	close(w.ch)
	w.mu.Unlock()
	w.wg.Wait()
}
