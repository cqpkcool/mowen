//go:build windows

package htmlprint

// 黑窗体的行为判据：把**本测试二进制自己**当假浏览器，让 chromedp 真的去起它，
// 判据只有一个原始数字——那枚假浏览器名下 GetConsoleWindow() 回回来的句柄。
//
// 为什么不能用真 Print 来量：判的是「起子进程那一刻 Windows 有没有给它配一张可见控制台」，
// 而 Windows 只在**父进程名下一张控制台都没有**时才现场新建一张（GUI 子系统的 server.exe 正是那一态）。
// go test 这个父进程本身就挂在一张控制台上（常常是一张没有窗的，IDE/代理/CI 那种跑法），
// 于是子进程只是继承它、报 0，与「挂了钩子」不可分辨 —— 判据会静默常绿。
// 复刻产品那一态的唯一办法是先 FreeConsole 把中间那层摘干净，再让它去起假浏览器
// （与 internal/subproc 那本同一形状，那一份的实测记录：摘不干净就退 91，绝不当成「量到了 0」）。
//
// 为什么用假浏览器而不是真 Chrome：钩子是挂在 chromedp 自己那把 cmd 上的
// （allocate.go:183 只在 modifyCmdFunc 非空时才碰 cmd），所以这一格必须让 chromedp 真的走
// 一次 Start；至于 Start 之后连不上 CDP、报什么错，与判据无关，全部忽略。
// 用假浏览器换来的是：不依赖本机装了哪一枚 Chrome、也不会顺手起一枚真浏览器抢标签页。

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/chromedp/chromedp"
)

const (
	// consoleRoleEnv 本测试二进制被起起来时该演哪一角：空 = 正常跑测试。
	consoleRoleEnv = "HTMLPRINT_CONSOLE_ROLE"
	// consoleRoleReport 假浏览器：写下自己名下控制台窗的句柄就退，不碰 Chrome 那套协议。
	consoleRoleReport = "report"
	// consoleRolePrint 中间层：先 FreeConsole，再按模式把假浏览器经 chromedp 起出去。
	consoleRolePrint = "print"
	// consoleHookEnv 中间层拿不拿那一条钩子（1 = 拿，与产品同一条；其它 = 不拿，对照腿）。
	consoleHookEnv = "HTMLPRINT_CONSOLE_HOOK"
	// consoleReportEnv 假浏览器把句柄写到哪儿（由父进程给，跑完由父进程读）。
	consoleReportEnv = "HTMLPRINT_CONSOLE_REPORT"
)

// printLegTimeout 一条腿最多让 chromedp 折腾多久。假浏览器一启动就退，正常远低于这个数；
// 它是逃生口：万一那枚 exe 因为别的原因挂住，这一格要红得有名字，而不是把整包测试钉死。
const printLegTimeout = 10 * time.Second

var kernel32 = syscall.NewLazyDLL("kernel32.dll")

// consoleWindowHandle 本进程名下的控制台窗口句柄：0 = 一张都没有。
//
// 只信这一个数，不信「进程是不是 console 子系统」：Go 编出来的测试二进制天生是 console 子系统，
// 但 CREATE_NO_WINDOW 的那一态它确实没有窗口（GetConsoleWindow 返回 NULL），那才是用户眼睛看见的差别。
func consoleWindowHandle() uintptr {
	h, _, _ := kernel32.NewProc("GetConsoleWindow").Call()
	return h
}

func TestMain(m *testing.M) {
	switch os.Getenv(consoleRoleEnv) {
	case consoleRoleReport:
		// 三个角色都跑在同一个二进制里，所以命令行上那些 chromedp 旗标（--headless、
		// --user-data-dir、about:blank 之类）一律不解析：直接演完这一角退出。
		_ = os.WriteFile(os.Getenv(consoleReportEnv),
			[]byte(strconv.FormatUint(uint64(consoleWindowHandle()), 16)), 0644)
		os.Exit(0)
	case consoleRolePrint:
		os.Exit(consolelessPrintLeg())
	}
	os.Exit(m.Run())
}

// consolelessPrintLeg 是那个中间层：把自己从控制台上摘下来（从此名下一张都没有，与 GUI 子系统的
// server.exe 同形），再把假浏览器交给**产品那一份 browserOpts** 起出去。
//
// 退出码是判据的一部分：0 = 真的量到了；90/91/92 各是一种「量不出来」，
// 调用方把它们当失败念出来，不许读成「句柄 = 0」（那正是这一族最容易假绿的形状）。
func consolelessPrintLeg() int {
	if ok, _, _ := kernel32.NewProc("FreeConsole").Call(); ok == 0 && consoleWindowHandle() != 0 {
		return 91
	}
	if consoleWindowHandle() != 0 {
		return 91
	}
	// 把角色改成「假浏览器」再往下走：这一层已经派发到这儿了，改自己名下的环境变量不会影响自己，
	// 但子进程拿到的正是这一份（exec 在 Start 那一刻才抄 os.Environ()）。
	// 不用 chromedp.Env 传：那份是 append 到继承来的 env 之后，同一个键会留下两枚值，
	// 谁生效取决于读法——判据不该押在这种事上。
	os.Setenv(consoleRoleEnv, consoleRoleReport)
	exe, err := os.Executable()
	if err != nil {
		return 90
	}
	// 必须走产品那一份选项构造，不能在这里另列一份：另列就等于测了我自己写的样例，
	// browserOpts 里那一行真接线被删掉时这一格照样绿。
	opts := browserOpts(exe, os.Getenv(consoleHookEnv) == "1")
	allocCtx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	defer cancelAlloc()
	browserCtx, cancelBrowser := chromedp.NewContext(allocCtx)
	defer cancelBrowser()
	runCtx, cancelRun := context.WithTimeout(browserCtx, printLegTimeout)
	defer cancelRun()
	// 一定失败：假浏览器不吐 websocket 调试地址。要的只是 Allocate 里那一次 cmd.Start。
	_ = chromedp.Run(runCtx, chromedp.Navigate("about:blank"))
	report := strings.TrimSpace(os.Getenv(consoleReportEnv))
	if report == "" {
		return 92
	}
	if _, err := os.Stat(report); err != nil {
		return 92
	}
	return 0
}

// spawnConsoleless 起一条腿，拿回假浏览器自报的控制台窗口句柄。
func spawnConsoleless(t *testing.T, withHook bool) uintptr {
	t.Helper()
	report := filepath.Join(t.TempDir(), "handle.txt")
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("拿不到本测试二进制的路径：%v", err)
	}
	cmd := exec.Command(exe, "-test.run=^NoSuchTest$")
	hook := "0"
	if withHook {
		hook = "1"
	}
	cmd.Env = append(os.Environ(),
		consoleRoleEnv+"="+consoleRolePrint,
		consoleHookEnv+"="+hook,
		consoleReportEnv+"="+report,
	)
	var errb strings.Builder
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		// 退出码本身就是判据的一部分：90/91/92 各是一种「量不出来」，必须念得出是哪一种。
		if ee, ok := err.(*exec.ExitError); ok {
			t.Fatalf("中间层退了 %d（90=拿不到自身路径 91=FreeConsole 摘不干净 92=假浏览器没回报），stderr %q",
				ee.ExitCode(), errb.String())
		}
		t.Fatalf("中间层没跑起来：%v（stderr %q）", err, errb.String())
	}
	b, err := os.ReadFile(report)
	if err != nil {
		t.Fatalf("读不到假浏览器的句柄回报：%v（stderr %q）", err, errb.String())
	}
	h, err := strconv.ParseUint(strings.TrimSpace(string(b)), 16, 64)
	if err != nil {
		t.Fatalf("句柄回报 %q 不是一个十六进制数：%v", string(b), err)
	}
	return uintptr(h)
}

// TestChromedpSpawnTakesNoConsoleWindow 同一个名下一张控制台都没有的父进程，
// 经 chromedp 起出来的那枚子进程「不挂钩子就有一张窗、挂上就没有」。
//
// 两条腿都要，理由与 internal/subproc 那一格相同：只有「挂了 = 0」这一腿的话，
// 把钩子写成空函数也可能绿（子进程本来就可能拿不到窗），所以「不挂 = 非 0」那一条是对照，
// 它先证明这把尺子在这台机器上量得出东西。跑对照那一条会真开出一张控制台窗闪一下 ——
// 那正是被判的症状本身，所以这一格不许被跳掉。
//
// 这一格量的是「选项到 CreateProcess 这一段真不真」；产品链路上「到底挂不挂」由
// htmlprint_test.go 的 TestPrintWiresTheConsoleHook 整行钉住，两格缺一格都有假绿形状。
func TestChromedpSpawnTakesNoConsoleWindow(t *testing.T) {
	if got := spawnConsoleless(t, false); got == 0 {
		t.Fatal("对照失效：不挂钩子那一条腿也报 0 —— 这把尺子在本机量不出那张黑窗，本格失去意义")
	}
	if got := spawnConsoleless(t, true); got != 0 {
		t.Errorf("挂了钩子那一条腿仍报控制台窗口句柄 %#x：CREATE_NO_WINDOW 没真送到 chromedp 起的那把 cmd", got)
	}
}
