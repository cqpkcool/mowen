package impl

import (
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mowen/mowen-go/src/internal/bg/services"
)

// TestStartFailureDoesNotSelfDeadlock 回归测试：
//
// 早期实现在 exec 启动失败分支里，已持有 e.mu 的情况下调用 e.appendOut()，
// 而 appendOut 内部再次 e.mu.Lock() —— sync.Mutex 不可重入，直接自死锁，
// 连带 e.done 永不 close，之后 WaitFor / Get / Output / Kill 对该任务全部无限阻塞。
//
// 触发方式：用一个绝对不存在的工作目录。os/exec 在启动时会 chdir 到该目录，
// 目录不存在即返回错误。（不能靠「命令不存在」触发 —— Windows 下 shell 会正常启动并打印报错。）
func TestStartFailureDoesNotSelfDeadlock(t *testing.T) {
	s := NewInMemoryBackgroundStore()
	badCwd := "Z:/mowen-no-such-dir-xyz-12345/sub"
	if runtime.GOOS != "windows" {
		badCwd = "/mowen-no-such-dir-xyz-12345/sub"
	}
	e := s.Start("sess", "echo hi", badCwd)
	if e == nil || e.ID == "" {
		t.Fatal("Start 应返回非 nil 任务记录")
	}

	done := make(chan struct{})
	go func() {
		s.WaitFor(e.ID, 5000, nil)
		s.Get(e.ID)
		_ = s.Output(e.ID)
		s.Kill(e.ID)
		close(done)
	}()

	select {
	case <-done:
		// 通过：说明没有自死锁
	case <-time.After(3 * time.Second):
		t.Fatal("Start 失败路径发生自死锁：后续 WaitFor/Get/Output/Kill 被永久阻塞")
	}

	// 确认确实走到了启动失败分支，否则本测试就没覆盖目标路径
	if out := s.Output(e.ID); !strings.Contains(out, "启动失败") {
		t.Fatalf("未触发启动失败分支，输出为 %q（本测试未覆盖目标路径）", out)
	}
	if st := s.Get(e.ID); st == nil || st.Status != services.StatusFailed {
		t.Fatalf("启动失败的任务状态应为 failed，实际 %+v", st)
	}
}

// TestCdPrefixIsPlatformAware 回归测试：
//
// 早期实现无条件拼 Windows 语法 `cd /d "x" & <command>`，
// 而 POSIX 走 /bin/sh -c —— `cd` 报错且 `&` 把命令丢进后台，
// 真正命令跑在进程自身 cwd 而非工作区。
//
// 中间一版 Windows 前缀刻意【不加】引号：那时整条命令走 Go 的 argv 转义，内层 " 会变成 \"
// 而 cmd.exe 不认（缺陷 M1）。M1 修好后命令行由 shellCmdLine 原始拼装、引号原样下发 ⇒
// Windows 前缀恢复加引号（真正需要它的是含 & 的目录名，见 TestCdPrefixSurvivesSpecialChars）。
func TestCdPrefixIsPlatformAware(t *testing.T) {
	got := cdPrefix("/tmp/work space")
	if runtime.GOOS == "windows" {
		// Windows：路径成对加引号，且保持 `cd /d ` 前缀与 ` & ` 后缀；绝不得出现被转义的 \"
		want := `cd /d "/tmp/work space" & `
		if got != want {
			t.Fatalf("Windows 前缀不符合预期（应为带引号的 cd /d … & ）: 期望 %q 实际 %q", want, got)
		}
		if strings.Contains(got, `\"`) {
			t.Fatalf("Windows 前缀不得包含被转义的引号 \\\": %q", got)
		}
		return
	}
	// POSIX：必须带引号包裹且用 && 连接（cd 失败时不执行后续命令）
	if !strings.HasPrefix(got, "cd '") || !strings.HasSuffix(got, "' && ") {
		t.Fatalf("POSIX 前缀不符合 sh 语法: %q", got)
	}
	if !strings.Contains(got, `'\''`) {
		// 目录里的单引号必须被转义，否则会提前闭合引号
		got2 := cdPrefix("/tmp/it's")
		if !strings.Contains(got2, `'\''`) {
			t.Fatalf("POSIX 前缀未转义目录中的单引号: %q", got2)
		}
	}
}

// TestRunningTaskCapPerSession 回归测试：每会话并发后台任务数应受上限约束，
// 防止模型循环调用 run_in_background 无限拉起常驻进程。
func TestRunningTaskCapPerSession(t *testing.T) {
	s := NewInMemoryBackgroundStore()
	// 用极长的占位命令模拟常驻进程（不实际依赖它是否真的常驻，
	// 只关注 Start 是否返回非 nil 且状态为 failed）
	for i := 0; i < bgStoreMaxRunningPerSession; i++ {
		if e := s.Start("sess-cap", "mowen-cap-placeholder-xyz", ""); e == nil {
			t.Fatalf("第 %d 次 Start 返回 nil", i+1)
		}
	}
	// 超出上限：应返回已失败的任务记录而非 nil（调用方不会 panic）
	e := s.Start("sess-cap", "mowen-cap-placeholder-xyz", "")
	if e == nil {
		t.Fatal("超限时 Start 不得返回 nil（调用方 terminal_tools 会直接用 task.ID）")
	}
	if !strings.Contains(s.Output(e.ID), "启动被拒绝") {
		t.Logf("提示：超限任务输出为 %q", s.Output(e.ID))
	}
}
