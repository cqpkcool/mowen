package common

// #88 的行为面：writer 已经走了，缓冲里还躺着一条 —— 收尾那半段必须把它捞出来。
//
// 为什么这一格必须存在（而不只有静态围栏）：那条竞态落在 writer 退出**之后**，
// 从 CloseLog 外面插不进去，所以 `finishLogClose` 才被外提成一个可以单独调用的函数。
// 这里就是那个「单独调用」：先把真状态造出来（无人再取的那条日志确实在缓冲里），
// 再跑收尾，量它到底落到了镜像文件没有。
//
// 两格各咬一条判据，互不重叠：
//   - `TestStrandedEntryIsSweptByTheCloseTail` 咬「有没有尾抽」：把两遍抽干都删掉，这条当场红。
//   - `TestFlagFlipMakesLaterEmitWriteThrough` 咬「有没有翻旗」：删掉 `logClosed.Store(true)`，
//     其后那条 emit 又投进无人消费的缓冲，这条红（而它删尾抽还照样绿）。
//
// 「两遍」而不是「一遍」抓不到行为证据 —— 造状态的那一条投在翻旗**之前**，
// 第二遍被删掉时它仍被第一遍捞走。所以那一条只能由静态围栏钉（见 log_lifecycle_fence_test.go
// 里的 TestCloseTailSweepsAroundTheFlag），这一族不去假证。
//
// 全流程不碰真数据根：两份日志文件都开在 t.TempDir 里，收尾用 finishLogClose 而不是再跑一次
// CloseLog —— 后者在「旗子没翻上」的那个变异体里会去 close 一个已关闭的 logStop 而 panic，
// panic 会把整包用例一起带走，看着像别的格子也红了。

import (
	"os"
	"strings"
	"testing"
)

const strandedText = "STRANDED-88 nobody is left to take this line"

// TestStrandedEntryIsSweptByTheCloseTail 是 #88 那条窄竞态的现场复刻。
func TestStrandedEntryIsSweptByTheCloseTail(t *testing.T) {
	CloseLog() // 无论 writer 是这一次被带走还是更早被带走，跑到这里它都不在了

	dir := t.TempDir()
	SetLogDir(dir)
	mirror := logMirrorOf(dir)

	// 造状态：直接往缓冲里放一条，绕开 emit（此刻旗子已立，emit 会同步直写，就不是那个状态了）。
	select {
	case logCh <- strandedText:
	default:
		t.Fatalf("logCh 缓冲已满，造不出「无人再取」那个状态")
	}
	// 反面对照：这一条此刻不该已经在文件里 —— 否则下面那句断言是白给的。
	if data, err := os.ReadFile(mirror); err == nil && strings.Contains(string(data), strandedText) {
		t.Fatalf("还没跑收尾，镜像里就已经有这一条：这一格没有量到尾巴做的事")
	}

	finishLogClose()

	assertMirrorHas(t, mirror, strandedText, "收尾之后")
	assertHandleReleased(t, mirror, "收尾（finishLogClose）")
}

// TestFlagFlipMakesLaterEmitWriteThrough 钉收尾的另一半：翻旗之后 emit 不再进缓冲，
// 而是同步直写到当前那份镜像。删掉 `logClosed.Store(true)` 时这条红。
//
// 这里**刻意不调** FlushLog：writer 已经不在了，能排空的只剩同步直写那一条路 ——
// 一旦为了「等它落盘」去插一句 FlushLog，就把这格要证的东西证反了。
func TestFlagFlipMakesLaterEmitWriteThrough(t *testing.T) {
	CloseLog()
	dir := t.TempDir()
	SetLogDir(dir)

	mark := "WRITTEN-THROUGH-88 after the flag"
	LogOf("Stranded").Info(mark)
	assertMirrorHas(t, logMirrorOf(dir), mark, "翻旗之后（没有 FlushLog 可等）")

	finishLogClose()
	assertHandleReleased(t, logMirrorOf(dir), "本格收尾")
}
