package handler

import (
	"errors"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/common"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// countingWorkerDao 只实现 List，并数它被调了几次 —— 这一层的被测点就是「查库次数」，
// 所以计数必须显式可见，不能靠读返回内容间接猜。
type countingWorkerDao struct {
	daosvc.IWorkersDao
	calls int
	list  []*daosvc.Worker
	err   error
}

func (d *countingWorkerDao) List() ([]*daosvc.Worker, error) { d.calls++; return d.list, d.err }

// TestBuildStatusRowsNeverReturnsNil 缓存拿 `statusRows != nil` 当「这个版本算过了没有」的判据，
// 所以这条必须成立：查不到 worker、甚至查询**报错**，都要返回非 nil 的空数组。
//
// 反过来（哪天 error 分支被改成 `return nil`）的表现不是崩溃而是静默降级：nil 会被序列化成
// `[]`，前端读到「一个员工都没有」，与真的没有员工同形 —— 而且缓存从此永远命中在 nil 上。
func TestBuildStatusRowsNeverReturnsNil(t *testing.T) {
	if rows := (&WorkerHandler{workers: &countingWorkerDao{}}).buildStatusRows(); rows == nil {
		t.Fatal("空 worker 表返回了 nil")
	}
	failing := &countingWorkerDao{err: errors.New("boom")}
	if rows := (&WorkerHandler{workers: failing}).buildStatusRows(); rows == nil {
		t.Fatal("查询失败返回了 nil：缓存的 nil 判据在这里会失效")
	}
}

// TestStatusSnapshotSharedPerEventVersion 状态流的读数按事件版本共享：
// 同一个版本里，无论多少个 SSE 连接、问多少遍，只查一遍库。
//
// 这条就是回合 2 的 N×(1+4W) 扇出的总闸：以前每个连接收同一个事件都要重算一遍全量，
// 本地多开几个标签页就能自己踩到。用**空 worker 表**是刻意的 ——
// 本用例只测「算几次」，把逐 worker 的 running/pending/reviewing 查询留在表外，
// 就不会有测试依赖 dispatcher/bus（它们在这个装配里是 nil，一碰就 panic）。
func TestStatusSnapshotSharedPerEventVersion(t *testing.T) {
	bus := common.NewWebEventBus()
	wd := &countingWorkerDao{}
	h := &WorkerHandler{workers: wd, events: bus}

	if h.statusSnapshot(false); wd.calls != 1 {
		t.Fatalf("第一次必算：查库 %d 次", wd.calls)
	}
	h.statusSnapshot(false)
	h.statusSnapshot(false)
	if wd.calls != 1 {
		t.Fatalf("同一版本里第 2、3 次要复用缓存，实际又查了库 %d 次", wd.calls)
	}

	// 版本一变必须重算：缓存的整个正当性来自「没播报过变更」，
	// 反过来「播报过还复用」就是把状态圆点钉死在旧值上。
	bus.Publish(common.WebEvent{Type: common.EventStatus, WorkerID: "w1"})
	h.statusSnapshot(false)
	if wd.calls != 2 {
		t.Fatalf("事件之后没重算（仍 %d 次）：状态流会停在过期读数", wd.calls)
	}

	// force=true 是「新连接的第一帧」专用：版本可能和上一条连接一样，
	// 但刷新页面必须立刻看到真实状态，不许复用。
	h.statusSnapshot(true)
	if wd.calls != 3 {
		t.Fatalf("force 没绕过缓存（仍 %d 次）", wd.calls)
	}
}

// TestStatusSnapshotNilBusAlwaysRecomputes 没有总线（单测里隔离装配的 handler）时
// 不能拿一个恒定 0 的版本当成「永远不变」：那样第一条事件之后的读数就再也不更新了。
// nil 总线下的正确行为是每次重算 —— 也即加缓存之前的行为。
func TestStatusSnapshotNilBusAlwaysRecomputes(t *testing.T) {
	wd := &countingWorkerDao{}
	h := &WorkerHandler{workers: wd} // events 故意留 nil
	h.statusSnapshot(false)
	h.statusSnapshot(false)
	if wd.calls != 2 {
		t.Fatalf("nil 总线时不该有缓存语义，应每次重算，实际查库 %d 次", wd.calls)
	}
}

// TestStatusQueryHasExactlyOneEntryPoint 静态围栏：整条流里查全量 worker 的入口只有一个，
// 且推送侧只消费读数。
//
// 为什么不能只靠上面那条计数用例：它测的是 statusSnapshot 自己，而回归发生在**调用点** ——
// 谁在 pushSnapshotWith 里补一句「顺手再查一次」，缓存就还在、用例还绿，扇出却回来了。
func TestStatusQueryHasExactlyOneEntryPoint(t *testing.T) {
	src := readSelf(t, "status_stream_handler.go")
	sig := "func (h *StatusStreamHandler) pushSnapshotWith("
	body := testFuncBody(t, src, sig)
	for _, banned := range []string{"h.owner.workers", "buildStatusRows", "statusSnapshot"} {
		if strings.Contains(body, banned) {
			t.Fatalf("pushSnapshotWith 里出现 %s：推送侧又开始查库了", banned)
		}
	}
	if n := strings.Count(src, "h.workers.List()"); n != 1 {
		t.Fatalf("全量 worker 查询必须只有一处出处，实际 %d 处", n)
	}
	// 两个调用点各有各的 force：初始那一次是 true（新连接不许复用上一个人的读数），
	// 事件那一次是 false（这才有缓存可言）。
	if !strings.Contains(src, "statusSnapshot(true)") || !strings.Contains(src, "statusSnapshot(false)") {
		t.Fatal("statusSnapshot 的 true/false 两个调用点少了一个")
	}
}

// testFuncBody 从源码里截出一个函数的正文：从签名行起，到第一列的收尾花括号止。
// 切到「下一个顶层 func」是不够的 —— 两个函数之间那段注释会被算进上一位的正文里，
// 而注释里恰好提到被禁的符号名（比如「本函数只经由 statusSnapshot 调用」）就是假红。
func testFuncBody(t *testing.T, src, sig string) string {
	t.Helper()
	// 整段归一行尾再定位：工作树可能是 CRLF（autocrlf），裸 "\n}\n" 找不到封口，
	// 而即便找到，正文里的 \r 也会让下游按 LF 书写的 Contains 断言假红
	// （同 dao/memory 两处围栏的口径）。
	src = strings.ReplaceAll(src, "\r\n", "\n")
	i := strings.Index(src, sig)
	if i < 0 {
		t.Fatalf("源码里找不到 %s：本围栏的定位需要更新", sig)
	}
	rest := src[i:]
	j := strings.Index(rest, "\n}\n")
	if j < 0 {
		t.Fatalf("%s 的函数体没封口", sig)
	}
	return rest[:j]
}
