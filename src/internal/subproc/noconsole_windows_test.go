//go:build windows

package subproc

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// 这一份测试把**本测试二进制自己**当成子进程与孙进程来用，判据只有一个原始数字：
// GetConsoleWindow() 的返回值，0 = 名下没有控制台窗，非 0 = 有一张。
//
// 为什么要绕到孙进程：跑测试的这台父进程往往**已经**挂在一张控制台上了 —— 而且常常是一张
// 没有窗口的（被 CREATE_NO_WINDOW 起起来的，比如 IDE / 代理 / CI 的那种跑法）。实测这一层
// 连 AllocConsole 都回 Access is denied，而那正是「已经 attached」的文档级错误码，不是没权限。
// 于是「不挂 NoConsole」的子进程只是继承了那张看不见的控制台、照样报 0 —— 与「挂了」不可分辨。
// 产品那个形状是另一回事：server.exe 是 GUI 子系统，名下**一张控制台都没有**，
// 每个不带 CREATE_NO_WINDOW 的控制台子进程都会自己新开一张窗，那就是用户报的「运行任务时一闪一闪」。
// 复刻它的唯一办法是先 FreeConsole 把中间那一层摘干净，再让它去起孙进程。
const (
	roleEnv    = "SUBPROC_CONSOLE_ROLE"
	roleReport = "report" // 只回报自己名下有没有控制台窗
	roleSpawn  = "spawn"  // 先 FreeConsole，再起一个 report 角色的孙进程，把它的回报原样转出去
	modeEnv    = "SUBPROC_CONSOLE_MODE"
)

var k32 = syscall.NewLazyDLL("kernel32.dll")

func consoleWindow() uintptr {
	h, _, _ := k32.NewProc("GetConsoleWindow").Call()
	return h
}

func TestMain(m *testing.M) {
	switch os.Getenv(roleEnv) {
	case roleReport:
		fmt.Fprintln(os.Stdout, "HANDLE="+strconv.FormatUint(uint64(consoleWindow()), 16))
		os.Exit(0)
	case roleSpawn:
		os.Exit(spawnAsConsolelessParent())
	}
	os.Exit(m.Run())
}

// spawnAsConsolelessParent 是那个中间层：把自己从控制台上摘下来，从此名下一张都没有，
// 与 GUI 子系统的 server.exe 同形，然后按 SUBPROC_CONSOLE_MODE 起孙进程。
//
// 退出码本身就是判据的一部分：0 = 正常转出了回报；90/91/92 各是一种「量不出来」，
// 调用方把它当失败念出来，不许当成「子进程报了 0」。
func spawnAsConsolelessParent() int {
	// 摘不下来（本来就没挂）也算达标：要的就是「名下没有控制台」这个状态。
	if ok, _, _ := k32.NewProc("FreeConsole").Call(); ok == 0 && consoleWindow() != 0 {
		return 91
	}
	if consoleWindow() != 0 {
		return 91
	}
	cmd := exec.Command(os.Args[0], "-test.run=^NoSuchTest$")
	cmd.Env = append(os.Environ(), roleEnv+"="+roleReport)
	if os.Getenv(modeEnv) == "noconsole" {
		NoConsole(cmd) // 必须走产品那一个函数，不然这一格量的就不是它
	}
	// 摘掉控制台之后 stdout 仍然是父进程给的那根管道（不是控制台句柄），所以还写得出东西。
	out, err := cmd.Output()
	if err != nil {
		fmt.Fprintf(os.Stderr, "孙进程没跑起来：%v\n", err)
		return 92
	}
	fmt.Print(string(out))
	return 0
}

// spawnReport 起一个中间层，拿回孙进程自报的控制台窗口句柄（十六进制字符串）。
func spawnReport(t *testing.T, noConsole bool) string {
	t.Helper()
	mode := "plain"
	if noConsole {
		mode = "noconsole"
	}
	cmd := exec.Command(os.Args[0], "-test.run=^NoSuchTest$")
	cmd.Env = append(os.Environ(), roleEnv+"="+roleSpawn, modeEnv+"="+mode)
	var out, errb strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		t.Fatalf("中间层没跑起来：%v（stderr %q）", err, errb.String())
	}
	got := strings.TrimSpace(out.String())
	if !strings.HasPrefix(got, "HANDLE=") {
		t.Fatalf("孙进程没回报句柄，输出是 %q（stderr %q）—— TestMain 那两格没走到，本格失去意义", got, errb.String())
	}
	return strings.TrimPrefix(got, "HANDLE=")
}

// TestNoConsoleReallyTakesTheConsoleAway 是这一族唯一的行为判据：同一个无控制台的父进程，
// 起出来的子进程「不挂 NoConsole 就有一张窗、挂上就没有」。
//
// 为什么这一格非行为不可：产品那一侧的症状是「任务跑起来屏幕上一闪一闪」，而闪的那一下
// 不写日志、不报错、不留痕迹。只钉「CreationFlags 里有那一位」的话，把常量写成
// CREATE_NEW_CONSOLE（0x10）也照样绿，症状却正好反过来 —— 每个子进程都新开一张窗。
//
// 两条腿都要：只有「挂了 = 0」这一腿的话，把 NoConsole 写成空函数也可能绿
// （子进程本来就可能拿不到控制台），所以「不挂 = 非 0」那一腿是它的对照，
// 它先证明这把尺子在这台机器上量得出东西。代价是跑这一腿会真开出一张控制台窗、闪一下 ——
// 那正好就是被判的那个症状本身，所以这一格不许被跳掉。
func TestNoConsoleReallyTakesTheConsoleAway(t *testing.T) {
	if got := spawnReport(t, false); got == "0" {
		t.Fatal("对照失效：无控制台的父进程起出来的子进程也报 0 —— 这把尺子在本机量不出那个「闪」，本格失去意义")
	}
	if got := spawnReport(t, true); got != "0" {
		t.Errorf("挂了 NoConsole 的子进程仍报控制台窗口句柄 %s：CREATE_NO_WINDOW 没真送到 CreateProcess", got)
	}
}

// TestNoConsoleMergesIntoAnExistingSysProcAttr 钉住调用顺序那个坑：调用方可能已经挂了一份
// SysProcAttr（后台 shell 那一条自己拼 CmdLine），本函数只能往里 |=，不能整份换掉。
func TestNoConsoleMergesIntoAnExistingSysProcAttr(t *testing.T) {
	cmd := exec.Command("cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `"cmd.exe" /c ver`}
	NoConsole(cmd)
	if cmd.SysProcAttr.CmdLine == "" {
		t.Error("调用方自己拼的那份命令行被整份换掉了：NoConsole 必须是 |= 进已有那份")
	}
	if cmd.SysProcAttr.CreationFlags&createNoWindow == 0 {
		t.Errorf("CreationFlags 里没有 CREATE_NO_WINDOW 那一位（实际 %#x）", cmd.SysProcAttr.CreationFlags)
	}
	if cmd.SysProcAttr.HideWindow {
		t.Error("HideWindow 被设上了：那会往 STARTUPINFO 写 SW_HIDE，连要给人看的浏览器窗口一起藏掉")
	}
}

// TestCreateNoWindowIsTheDocumentedValue 钉常量本身。winbase.h：CREATE_NO_WINDOW = 0x08000000。
// 邻位那几个都是真陷阱：CREATE_NEW_CONSOLE = 0x00000010（正好反过来，每个子进程新开一张窗）、
// DETACHED_PROCESS = 0x00000008。写错成 CREATE_NEW_CONSOLE，上面那格行为判据也会红 ——
// 这一格是让红得有名字。
func TestCreateNoWindowIsTheDocumentedValue(t *testing.T) {
	if createNoWindow != 0x08000000 {
		t.Errorf("createNoWindow = %#x，winbase.h 里的 CREATE_NO_WINDOW 是 0x08000000", createNoWindow)
	}
}
