package handler

import (
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// 这一组用例钉的是「轮询协程活得比那次 run 短」这条不变量。
// 所有断言都写成「在 D 毫秒内必须发生」或「关停之后再也不会发生」——
// 反过来（"至少要发生 N 次"/"必须慢于 X"）在慢机器上会自己变红，那种围栏等于没有。

// TestCancelPollerStopsForGood 关停函数返回后，report 再也不会被调用第二次。
//
// startCancelPoller 返回的闭包里 `<-exited` 就是为这条存在的：只 close(done) 不 join 的话，
// 调用方返回时协程可能正卡在最后一次 report 里 —— 于是「RunChat 已经返回了，引擎还在被
// 已结束的 run CancelByKey」，而 CancelKey 是按 (worker,session) 复用的，下一轮接手同一把钥匙
// 时就会被上一轮的幽灵轮询误杀。
func TestCancelPollerStopsForGood(t *testing.T) {
	var calls atomic.Int64
	stop := startCancelPoller(5*time.Millisecond, func() bool { return true }, func() { calls.Add(1) })

	deadline := time.Now().Add(2 * time.Second)
	for calls.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}
	if calls.Load() == 0 {
		t.Fatal("轮询协程压根没跑：cancelled 恒真却一次都没 report")
	}

	stop()
	after := calls.Load()
	time.Sleep(100 * time.Millisecond) // 给「没 join 干净」的写法留足够的暴露窗口
	if got := calls.Load(); got != after {
		t.Fatalf("关停返回后还在继续 report：%d → %d（协程没被 join）", after, got)
	}
}

// TestCancelPollerStopWaitsForInFlightReport 关停函数返回的那一刻，「正在途中的那一次转达」必须已经跑完。
//
// 上一条测的是空闲时不复发，这一条测的是忙时不截断：只 close(done) 不 <-exited 的写法
// 在 report 很轻时完全看不出问题（下一次 select 就退出了），而 report 走的是
// cancels 状态表上的一次写 —— 它可能正卡在里面。后果不是"多一次取消"那么简单：
// CancelKey 按 (worker,session) 复用，下一轮接手同一把钥匙时会被上一轮的幽灵转达误杀。
func TestCancelPollerStopWaitsForInFlightReport(t *testing.T) {
	var inReport atomic.Bool
	var started atomic.Bool
	stop := startCancelPoller(2*time.Millisecond, func() bool { return true }, func() {
		started.Store(true)
		inReport.Store(true)
		time.Sleep(80 * time.Millisecond) // 冒充一次不算快的 CancelByKey
		inReport.Store(false)
	})
	deadline := time.Now().Add(2 * time.Second)
	for !started.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	if !started.Load() {
		t.Fatal("前置条件坏了：轮询一次都没转达")
	}
	stop()
	if inReport.Load() {
		t.Fatal("stop() 返回时转达还在途中：调用方以为收工，引擎却仍在被已结束的 run 取消")
	}
}

// TestCancelPollerStopIsIdempotent 关停两次不许 panic。
// RunChat 的正常路径就是走两次：run 返回后先关一次，defer 再关一次。
func TestCancelPollerStopIsIdempotent(t *testing.T) {
	stop := startCancelPoller(5*time.Millisecond, func() bool { return false }, func() {})
	stop()
	stop()
}

// TestCancelPollerSilentWhenNotCancelled 没取消就一次都不该转达。
// 「取消标记可能先于注册置位」那条注释说的是**置了标记之后**要持续重试，不是没标记也去 CancelByKey。
func TestCancelPollerSilentWhenNotCancelled(t *testing.T) {
	var calls atomic.Int64
	stop := startCancelPoller(2*time.Millisecond, func() bool { return false }, func() { calls.Add(1) })
	time.Sleep(60 * time.Millisecond)
	stop()
	if got := calls.Load(); got != 0 {
		t.Fatalf("没取消却转达了 %d 次", got)
	}
}

// TestFence_RunChatDefersThePollerStop 静态面：轮询的关停必须既在正常路径上、也在 defer 上，
// 且 defer 必须在 RunForWorker 之前登记 —— 唯一真实的暴露面就是引擎 panic，而引擎是具体类型
// *loopsvc.Engine（测试里换不掉那个会 panic 的调用），所以这一条只能读源码来钉。
func TestFence_RunChatDefersThePollerStop(t *testing.T) {
	b, err := os.ReadFile("worker_handler.go")
	if err != nil {
		t.Fatal(err)
	}
	src := testFuncBody(t, string(b), "func (h *WorkerHandler) RunChat(")
	if !strings.Contains(src, "defer stopPoll()") {
		t.Fatal("RunChat 没有 defer 关停轮询：引擎 panic 时那个协程永久留着")
	}
	if !strings.Contains(src, "\n\tstopPoll()") {
		t.Fatal("RunChat 正常路径没在 run 返回后立刻关停轮询")
	}
	if strings.Contains(src, "close(done)") {
		t.Fatal("RunChat 里又出现裸的 close(done)：关停必须走 startCancelPoller 返回的幂等闭包")
	}
	at := strings.Index(src, "defer stopPoll()")
	run := strings.Index(src, "RunForWorker(")
	if run < 0 {
		t.Fatal("找不到 RunForWorker 调用点，这条围栏定位不到要看的位置")
	}
	if at > run {
		t.Fatalf("defer 登记晚于 RunForWorker（defer@%d run@%d）：panic 落在两者之间时轮询没人关", at, run)
	}
}
