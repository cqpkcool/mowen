package handler

import (
	"sync"

	"github.com/mowen/mowen-go/src/internal/common"
	"github.com/mowen/mowen-go/src/internal/filesnap"
)

// 本轮工作区改动的测量：开工一张影子快照 + 收尾一张，diff 写进该会话最后一条 assistant 消息的
// files_json，两张快照的 tree 哈希写进 snap_from / snap_to —— 后者是「点开某个文件看它改了哪几行」
// 唯一的定位手段：没有它，事后只能算出「相对现在」的差异，会被后续轮次的写入混进来。
// 原先长在 worker_handler.go 里，那条已经顶到体量围栏的上沿，这部分又是自成一件事
// （只有 captureWorkspaceBefore 与 workspace-diff 两端碰它），所以拆出来。

// liveSnap 一次在飞轮次的开工端点：工作目录 + 开工那张快照的 tree 哈希。
//
// 为什么是指针、为什么自带一把小锁：workspace-diff 现在会在「影子库正被占用」时
// 回上一次的结果（见 filesnap.TryCapture），那份结果要存在这次轮询能看到的地方；
// 而 sync.Map 的 value 是按值存的，往一个从 sync.Map 里拷出来的结构体里写字段，
// 下一次读到的还是旧的 —— 缓存会永远不命中，表现成「忙碌期间芯片整段消失」。
type liveSnap struct {
	dir      string
	fromTree string

	mu   sync.Mutex
	last *lastMeasure // 最近一次**成功测量**的那一份：清单 + 它的收尾 tree 哈希
}

// lastMeasure 一次成功测量的两份产物，必须成对存。
//
// 为什么不能拆成两个字段分别更新：清单（芯片上的 +A −M）与收尾 tree 哈希（点开某行看逐行差异）
// 说的是**同一次测量**。分开写就可能出现「数字来自第 5 次轮询、diff 来自第 6 次」，
// 而那种不一致在界面上完全看不出来 —— 只会让人觉得 diff 算错了。
type lastMeasure struct {
	payload string // files_json 载荷；锁忙时原样回给前端
	toTree  string // 与 payload 同一次捕获的收尾 tree 哈希
}

// liveSnapOf 查某会话是否正在跑，以及它的开工快照。
func (h *WorkerHandler) liveSnapOf(sessionID string) (*liveSnap, bool) {
	if sessionID == "" {
		return nil, false
	}
	v, ok := h.snapLive.Load(sessionID)
	if !ok {
		return nil, false
	}
	l, ok := v.(*liveSnap)
	if !ok || l == nil {
		return nil, false
	}
	return l, true
}

// lastPayload 取缓存的改动清单（没有则空串）。
func (l *liveSnap) lastPayload() string {
	m := l.lastMeasure()
	if m == nil {
		return ""
	}
	return m.payload
}

// lastMeasure 取那一份缓存的测量（从没成功过则 nil）。
func (l *liveSnap) lastMeasure() *lastMeasure {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.last
}

// putLast 存本次算出的改动清单与它的收尾 tree 哈希，供下一次轮询/点击撞上锁忙时回退。
func (l *liveSnap) putLast(payload, toTree string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.last = &lastMeasure{payload: payload, toTree: toTree}
}

// captureWorkspaceBefore 给本轮对话的工作区改动测量起头：先拍一张影子快照，返回「本轮结束时」
// 的收尾函数（调用方 defer）。收尾把两次快照的 diff 写到该会话最后一条 assistant 消息的
// files_json —— SSE done 的权威 history 因此自带清单，刷新后芯片也还在。
//
// 三种情况一律「什么都不做」而不是报错：本机没有 git、worker 行取不到（工作目录无从确定）、
// 快照失败。芯片少出现一次可以接受，编一个数字不行。
//
// 已知边界：同一 worker 的两个并发轮次共用一个工作区，各自的 diff 会把对方的写入也算进来
// （快照本身按工作区串行，不会互相踩索引，所以只是交错、不是错乱）。本地单用户场景下如此，
// 不做假的精确化。
func (h *WorkerHandler) captureWorkspaceBefore(workerID, sid string) func() {
	noop := func() {}
	if h.fileSnap == nil || !h.fileSnap.Available() {
		return noop
	}
	w := h.WorkerByID(workerID)
	if w == nil {
		return noop
	}
	dir := common.ResolveWorkerWorkingDir(w.WorkingDir, w.Name, h.config.Workspace())
	// 开工这张走短超时：它同步跑在引擎启动之前，耗时就是用户等到首个内容帧的时间。
	// 拿不到基线只意味着本轮没有改动收据，不意味着本轮不该跑。
	from, err := h.fileSnap.CaptureForRoundStart(dir)
	if err != nil || from == "" {
		common.LogOf("FileSnap").Warnf("轮次开始快照失败，本轮不统计工作区改动：%v", err)
		return noop
	}
	// 登记开工端点，运行中的进度芯片据此问「这一轮到现在改了多少」。
	// 同一会话同时只有一个在飞轮次（调度器按会话串行），所以直接覆盖即可。
	live := &liveSnap{dir: dir, fromTree: from}
	h.snapLive.Store(sid, live)
	return func() {
		// RunChat 用 defer 调本闭包，panic 也会走到；这里再兜一层，保证任何早退都把登记摘掉，
		// 否则 workspace-diff 会拿着一张过期快照一直答「还在跑」。
		defer h.snapLive.Delete(sid)
		to, err := h.fileSnap.Capture(dir)
		if err != nil || to == "" {
			common.LogOf("FileSnap").Warnf("轮次结束快照失败，本轮不统计工作区改动：%v", err)
			return
		}
		cs, err := h.fileSnap.Diff(dir, from, to)
		if err != nil {
			common.LogOf("FileSnap").Warnf("工作区改动比对失败：%v", err)
			return
		}
		payload := filesnap.Encode(cs)
		// 顺手把这份清单留给轮询侧：在飞的那次 workspace-diff 若撞上锁忙，
		// 回的是这一份而不是「没有改动」。
		live.putLast(payload, to)
		if payload == "" {
			return // 一个文件也没动：不写库，前端也就不显示芯片
		}
		if !h.conversations.UpdateLastAssistantRound(sid, payload, from, to) {
			// 本轮没落 assistant 消息（引擎在建行前就失败）——清单无处可挂，静默丢弃。
			common.LogOf("FileSnap").Warn("工作区改动清单挂不上消息（会话无 assistant 消息）sessionId=" + sid)
		}
	}
}

// ChatHandler 取对话 handler（Register 之后可用），供装配层桥接调度钩子。
