package common

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 「镜像」是 2026-10-07 之前的叫法：那时这份文件是 stdout/stderr 之外的一份拷贝，
// 现在它是唯一的出口（见 log.go 顶注），而下面这些 helper 的名字沿用旧的。
//
// 这一族钉的是那份文件的**生命周期可重复**：一个进程里第二次 SetLogDir 之后开的那个句柄，
// 也要有人关。旧接线用两把 sync.Once 守着 flush/close，Once 点过之后 CloseLog 就永久空转，
// 于是第二个句柄一直握到进程结束 —— 而它只在「同一个进程里跑第二个周期」时才露头，
// 单跑（-count=1）永远是绿的，旧的那条用例正是这样漏掉的。
//
// 判据不吃时序，只吃一个 Windows 硬事实：Go 打开文件时只给 READ|WRITE 共享，不给
// FILE_SHARE_DELETE，所以只要本进程还握着句柄，os.Remove 就当场失败。删得掉＝放掉了。

func logMirrorOf(dir string) string { return filepath.Join(dir, "log", "server.log") }

// assertMirrorHas 读回那份文件并核对里头有一句什么。
func assertMirrorHas(t *testing.T, path, want, stage string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s：读 %s 失败：%v", stage, path, err)
	}
	if !strings.Contains(string(data), want) {
		t.Errorf("%s：镜像里没有 %q", stage, want)
	}
}

// assertHandleReleased 用「删得掉」观测句柄是否放掉。删的都是本用例临时目录里那一份。
func assertHandleReleased(t *testing.T, path, stage string) {
	t.Helper()
	if err := os.Remove(path); err != nil {
		t.Fatalf("%s 之后 %s 仍删不掉 —— 文件句柄没放掉：%v", stage, path, err)
	}
}

// TestCloseLogReleasesTheMirrorHandle 是第一轮：关掉之后那份文件必须立刻删得掉。
func TestCloseLogReleasesTheMirrorHandle(t *testing.T) {
	dir := t.TempDir()
	SetLogDir(dir)
	LogOf("Lifecycle").Info("into the mirror")
	FlushLog()
	assertMirrorHas(t, logMirrorOf(dir), "into the mirror", "CloseLog 之前")
	CloseLog()
	assertHandleReleased(t, logMirrorOf(dir), "CloseLog")
}

// TestSecondLogDirCycleClosesItsHandleToo 是这一族的正身：同一个进程里跑两个完整周期。
// 旧接线在这一格里红 —— 第二次的 CloseLog 被 Once 吃掉，第二个句柄没人关。
func TestSecondLogDirCycleClosesItsHandleToo(t *testing.T) {
	first := t.TempDir()
	SetLogDir(first)
	LogOf("Cycle1").Info("first cycle line")
	FlushLog()
	assertMirrorHas(t, logMirrorOf(first), "first cycle line", "第一轮")
	CloseLog()
	assertHandleReleased(t, logMirrorOf(first), "第一轮 CloseLog")

	second := t.TempDir()
	SetLogDir(second)
	LogOf("Cycle2").Info("second cycle line")
	FlushLog()
	assertMirrorHas(t, logMirrorOf(second), "second cycle line", "第二轮")
	CloseLog()
	assertHandleReleased(t, logMirrorOf(second), "第二轮 CloseLog")
}

// TestFlushLogAfterCloseReturnsAnyway 钉的是另一头：writer 已经不在了，
// 「排空缓冲」就没有可等的对象 —— 它必须立刻返回，而不是把退出路径挂住。
// 旧接线靠 Once 恰好也立刻返回，所以这一格是反证格：它红说明改动把这条性质弄丢了。
func TestFlushLogAfterCloseReturnsAnyway(t *testing.T) {
	dir := t.TempDir()
	SetLogDir(dir)
	LogOf("FlushAfterClose").Info("line before close")
	CloseLog()

	done := make(chan struct{})
	go func() {
		FlushLog()
		FlushLog() // 连着两次都要返回：这里不再由 Once 兜着
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("CloseLog 之后 FlushLog 挂住：退出路径会卡在这里")
	}
	assertHandleReleased(t, logMirrorOf(dir), "CloseLog（这一格收尾）")
}

// TestMirrorKeepsWorkingAfterACloseThenOpen 钉住第二个周期**真的在镜像**：
// CloseLog 之后 writer 不再回来（emit 走同步直写那一档），新开的这一份仍要吃到行，
// 否则「关掉再开」只剩一个空句柄。
func TestMirrorKeepsWorkingAfterACloseThenOpen(t *testing.T) {
	first := t.TempDir()
	SetLogDir(first)
	CloseLog()

	second := t.TempDir()
	SetLogDir(second)
	LogOf("SecondMirror").Info("line into the second mirror")
	assertMirrorHas(t, logMirrorOf(second), "line into the second mirror", "第二个周期")
	CloseLog()
	assertHandleReleased(t, logMirrorOf(second), "第二个周期收尾")

	// 换接收器之后回看第一份：它不该再多出一行（第二个周期的行只进新的那一份）。
	if data, err := os.ReadFile(logMirrorOf(first)); err == nil &&
		strings.Contains(string(data), "line into the second mirror") {
		t.Error("第二个周期的行同时落进了第一份：两份接收器都在写")
	}
}

// TestSwitchingLogDirReleasesThePreviousHandle 钉的是不换 CloseLog 而直接换接收器那一格：
// SetLogDir 里「旧那一份先关掉」的那一句被删掉时，前一根句柄就一直握着。
// 生产路径一次进程只 SetLogDir 一次，看不出这一格；它和上面几格守的是同一条规矩
// ——「开新镜像之前，先把上一根的句柄放掉」。
func TestSwitchingLogDirReleasesThePreviousHandle(t *testing.T) {
	first := t.TempDir()
	SetLogDir(first)
	LogOf("Switch1").Info("line into the first mirror")
	FlushLog()
	assertMirrorHas(t, logMirrorOf(first), "line into the first mirror", "换接收器之前")

	second := t.TempDir()
	SetLogDir(second) // 这里就把第一份的句柄放掉（CloseLog 还没跑过）
	assertHandleReleased(t, logMirrorOf(first), "SetLogDir 换接收器")

	LogOf("Switch2").Info("line into the new mirror")
	FlushLog()
	assertMirrorHas(t, logMirrorOf(second), "line into the new mirror", "换接收器之后")
	CloseLog()
	assertHandleReleased(t, logMirrorOf(second), "这一格收尾")
}
