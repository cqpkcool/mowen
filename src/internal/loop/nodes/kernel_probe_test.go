package nodes

// 解释器探活的「可卡死面」测试（P1-6）。
//
// 为什么要真起一个会挂的进程：`firstWorkingInterpreter` 早先的实现是
// `interpMu.Lock(); defer interpMu.Unlock()` 罩住整段，其中包括跑 `<interp> --version`。
// 于是一个挂住的解释器（Windows 的 python3 应用执行别名正是这种：LookPath 命中、进程一上去
// 就卡在商店占位程序里）会把**包级锁**永久握住，所有 worker 的所有 repl 节点一起停摆 ——
// 这不是「慢」，是整条 CodeAct 链路死锁。
//
// 光读代码证明不了它会红，所以这里把自己（测试二进制）复制成两个假解释器：
// 一个退出码 0、一个装死。假解释器靠 TestMain 里的文件名前缀分流，在真正跑测试之前就退出，
// 因此它们是「确定会挂 / 确定会成」的夹具，不依赖本机装了什么。

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

const (
	// hangProbeBase / okProbeBase 两个假解释器的文件名前缀（TestMain 用它分流）。
	hangProbeBase = "mowen-hang-probe"
	okProbeBase   = "mowen-ok-probe"
	// probeReadyEnv 假解释器把「我已经起来了」写到哪个文件（消除「子进程到底起没起」的轮询猜测）。
	probeReadyEnv = "MOWEN_PROBE_READY_FILE"
	// hangProbeTtl 装死进程的自我了断时间：必须远大于任何探测预算，又不能让它在测试失败后永活。
	hangProbeTtl = 30 * time.Second
)

// TestMain 把「被当成解释器调用」和「跑本包测试」分开。
func TestMain(m *testing.M) {
	base := filepath.Base(os.Args[0])
	switch {
	case strings.HasPrefix(base, hangProbeBase):
		// 探活要看到的是「进程起来了但永不返回」：先通报就绪，再装死。
		// 注意不能用 select{} 挂住主 goroutine —— 运行时死锁检测会直接把它 fatal 掉，
		// 表现成「立刻以非零码退出」，夹具就白造了。
		markProbeReady()
		time.Sleep(hangProbeTtl)
		os.Exit(0)
	case strings.HasPrefix(base, okProbeBase):
		markProbeReady()
		fmt.Fprintln(os.Stdout, "mowen-probe ok")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// markProbeReady 若被要求就落一个就绪标记文件（父测试以此确定子进程已经进入执行体）。
func markProbeReady() {
	if p := os.Getenv(probeReadyEnv); p != "" {
		_ = os.WriteFile(p, []byte("up"), 0o600)
	}
}

// installFakeInterpreters 把当前测试二进制复制到临时目录，得到两个假解释器，并把该目录放进 PATH 前面。
// 返回该目录（调用方可据此删文件，验证「缓存命中不再探活」）。
func installFakeInterpreters(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatalf("定位测试二进制失败：%v", err)
	}
	dir := t.TempDir()
	for _, base := range []string{hangProbeBase, okProbeBase} {
		dst := filepath.Join(dir, base+exeSuffix())
		src, err := os.OpenFile(self, os.O_RDONLY, 0)
		if err != nil {
			t.Fatalf("打开 %s 失败：%v", self, err)
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o700)
		if err != nil {
			src.Close()
			t.Fatalf("写 %s 失败：%v", dst, err)
		}
		if _, err := io.Copy(out, src); err != nil {
			src.Close()
			out.Close()
			t.Fatalf("复制 %s 失败：%v", dst, err)
		}
		src.Close()
		if err := out.Close(); err != nil {
			t.Fatalf("关闭 %s 失败：%v", dst, err)
		}
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return dir
}

func exeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// waitProbeStarted 等假解释器真的跑起来（它落在 readyFile 里的标记）。
// 没有这道屏障，第二条断言可能在第一条还没进入探活时就通过 —— 那是「测了个空」的经典假绿。
func waitProbeStarted(t *testing.T, readyFile string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(readyFile); err == nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("假解释器没有起来（缺 %s）：夹具失效，后面的断言全部无意义", readyFile)
}

// clearInterpCache 让本条测试从「没探过活」的状态开始。
//
// interpCache 是包级全局，而假解释器的文件名在多条测试间复用：不清缓存的话，第二条起就是
// 在断言一次根本没发生的探活（连进程都没起，却照样「通过」）。-count=N 重复跑时同理。
func clearInterpCache(t *testing.T) {
	t.Helper()
	interpMu.Lock()
	old := interpCache
	interpCache = map[string]string{}
	interpMu.Unlock()
	t.Cleanup(func() {
		interpMu.Lock()
		interpCache = old
		interpMu.Unlock()
	})
}

// withProbeBudget 临时改小探活预算，返回还原函数。
func withProbeBudget(t *testing.T, d time.Duration) {
	t.Helper()
	oldBudget, oldDelay := interpProbeBudget, interpProbeWaitDelay
	interpProbeBudget, interpProbeWaitDelay = d, d/2
	t.Cleanup(func() { interpProbeBudget, interpProbeWaitDelay = oldBudget, oldDelay })
}

// TestProbe_HangingInterpreterDoesNotStarveOtherLookups 一条挂住的探活不得让别的候选查询排队。
//
// 这是 P1-6 的直接回归测试：改回「interpMu 罩住整段」后，第二条查询必须等第一条的预算耗尽
// 才能拿到锁，于是耗时 ≥ budget，断言红。
func TestProbe_HangingInterpreterDoesNotStarveOtherLookups(t *testing.T) {
	const budget = 3 * time.Second
	withProbeBudget(t, budget)
	clearInterpCache(t)
	installFakeInterpreters(t)

	ready := filepath.Join(t.TempDir(), "hang-up.flag")
	t.Setenv(probeReadyEnv, ready)

	hanging := make(chan string, 1)
	go func() { hanging <- firstWorkingInterpreter(hangProbeBase) }()
	waitProbeStarted(t, ready)

	// 另一个候选（同包级锁的另一条 key）：必须不等挂住的那条就出结果。
	start := time.Now()
	got := firstWorkingInterpreter(okProbeBase)
	elapsed := time.Since(start)
	if got == "" {
		t.Fatalf("可用的假解释器应被探出，实际空串（耗时 %v）", elapsed)
	}
	// 上限取预算的一半：新实现只花一次进程启动（远小于此），旧实现必然 ≥ 整个预算。
	if limit := budget / 2; elapsed > limit {
		t.Errorf("挂住的探活把别的候选查询拖到了 %v（上限 %v）：说明 interpMu 又罩住了探活过程", elapsed, limit)
	}

	// 挂住的那条必须自己在预算内收手，并把「不可用」如实返回（不能永远不回）。
	select {
	case v := <-hanging:
		if v != "" {
			t.Errorf("永不返回的进程应判为不可用，实际 %q", v)
		}
	case <-time.After(budget + interpProbeWaitDelay + 5*time.Second):
		t.Fatalf("挂住的探活没有在预算内收手：CommandContext/WaitDelay 没有生效")
	}
}

// TestProbe_FailedProbeIsCached 不可用要缓存，且缓存命中后不再起进程。
func TestProbe_FailedProbeIsCached(t *testing.T) {
	withProbeBudget(t, 5*time.Second)
	clearInterpCache(t)
	dir := installFakeInterpreters(t)

	ready := filepath.Join(t.TempDir(), "ok-up.flag")
	t.Setenv(probeReadyEnv, ready)
	if firstWorkingInterpreter(okProbeBase) == "" {
		t.Fatalf("可用的假解释器应探成功")
	}
	if _, err := os.Stat(ready); err != nil {
		t.Fatalf("探活没有真的起进程：%v", err)
	}
	// 把可执行文件删掉再问一次：仍然返回旧路径 ⇒ 走的是缓存，没有第二次探活。
	_ = os.Remove(filepath.Join(dir, okProbeBase+exeSuffix()))
	_ = os.Remove(ready)
	if firstWorkingInterpreter(okProbeBase) == "" {
		t.Fatalf("结果应当被缓存（探活要起子进程，不该每次提交都做）")
	}
	if _, err := os.Stat(ready); err == nil {
		t.Fatalf("缓存命中却又起了进程：就绪标记被重新写了出来")
	}
}

// TestFence_InterpProbeNeverRunsUnderPackageLock 静态钉住锁的口径。
//
// 行为用例要撞时序才看得见；这条在读代码阶段拦住「顺手把 defer Unlock 加回函数开头」，
// 以及「探活退回没有期限的 exec.Command」。
func TestFence_InterpProbeNeverRunsUnderPackageLock(t *testing.T) {
	// 必须先剥整行注释再判：解释器探活的 doc comment 里就写着「interpMu 罩住整段」「WaitDelay」
	// 这些词，不剥的话删掉真代码后围栏仍然在注释里找到它 —— 恒绿的围栏等于没有围栏。
	src := stripLineComments(fenceNodeSource(t, "kernel.go"))

	entry := fenceFuncBody(t, src, "func firstWorkingInterpreter(")
	if strings.Contains(entry, "defer interpMu.Unlock()") {
		t.Errorf("firstWorkingInterpreter 不得用 defer 释放 interpMu：那等于把锁罩在探活上")
	}
	if strings.Contains(entry, "exec.") {
		t.Errorf("firstWorkingInterpreter 里不得出现 exec.：起子进程必须待在锁外（%s）", entry)
	}
	if n := strings.Count(entry, "interpMu.Lock()"); n < 2 {
		t.Errorf("读缓存与写缓存应各自一次短临界区，实际 %d 次", n)
	}

	group := fenceFuncBody(t, src, "func probeInterpreters(")
	if !strings.Contains(group, "context.WithTimeout") || !strings.Contains(group, "interpProbeBudget") {
		t.Errorf("整组候选必须共用一份预算（context.WithTimeout + interpProbeBudget）")
	}

	single := fenceFuncBody(t, src, "func probeInterpreter(")
	if strings.Contains(single, "exec.Command(") {
		t.Errorf("探活不得用无期限的 exec.Command")
	}
	for _, want := range []string{"exec.CommandContext", "WaitDelay"} {
		if !strings.Contains(single, want) {
			t.Errorf("探活缺少 %s：杀得掉进程不等于收得了尸，孙进程能一直吊住 Wait", want)
		}
	}
}

// fenceNodeSource 读本包一个非测试文件的源码（静态围栏用；CRLF 归一化，否则带 \n 的锚点静默不匹配）。
func fenceNodeSource(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatalf("Read %s: %v", name, err)
	}
	return strings.ReplaceAll(string(b), "\r\n", "\n")
}

// stripLineComments 去掉整行 `//` 注释（保留行尾代码），只留下围栏该看的代码。
func stripLineComments(src string) string {
	kept := make([]string, 0, strings.Count(src, "\n"))
	for _, line := range strings.Split(src, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

// fenceFuncBody 切出某个函数体（从签名到下一个顶层 func 之前）。
func fenceFuncBody(t *testing.T, src, sig string) string {
	t.Helper()
	i := strings.Index(src, sig)
	if i < 0 {
		t.Fatalf("找不到函数 %q：围栏的锚点已随重构失效", sig)
	}
	rest := src[i+len(sig):]
	if j := strings.Index(rest, "\nfunc "); j >= 0 {
		return rest[:j]
	}
	return rest
}
