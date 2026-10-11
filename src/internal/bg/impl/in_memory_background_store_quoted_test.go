package impl

// M1（带引号的命令在 Windows 上执行不了）的围栏。
//
// 缺陷形态：模型把解释器路径写成带引号的形式（路径含空格时只能这么写）——
//
//	"C:/Program Files/node.exe" hello.js
//
// 旧实现让 Go 的 syscall.makeCmdLine 组装命令行，它把内层 `"` 转义成 `\"`，而 cmd.exe 不按 `\"`
// 解析 ⇒ 报「不是内部或外部命令」（实测 exit=1）。修法是自己拼原始命令行（SysProcAttr.CmdLine）
// 并给 cmd.exe 加 /s。
//
// 三条断言各有分工，缺一条就会留下静默失效的口子：
//   · 拼装层（跨平台）：引号必须逐字保留、最外层恰好补一对、带 /s、绝不出现 \"。
//   · 接线层（仅 Windows）：newShellCommand 真的把那份命令行挂上了 SysProcAttr ——
//     拼装函数写得再对，调用点被「顺手简化」掉就等于没修，而拼装层的测试照样绿。
//   · 实况层（仅 Windows）：真起一次 cmd.exe，跑一个**路径含空格且带引号**的 .bat，
//     要看到它自己的 stdout 与退出码 0。只有这一条能证明 cmd.exe 认这条命令行。
import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// quotedMarkerBat 在含空格的目录里写一个 .bat，它把收到的参数原样打回来。
// 参数一起打回来是有意的：只验证「带引号的程序路径能被执行」还不够，
// 得同时证明引号后面的参数没被那对最外层引号吞掉。
func quotedMarkerBat(t *testing.T) (path string) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "with space")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建带空格目录失败：%v", err)
	}
	p := filepath.Join(dir, "marker.bat")
	body := "@echo off\r\necho MOWEN_QUOTED_OK %*\r\n"
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatalf("写 bat 失败：%v", err)
	}
	return p
}

// TestShellCmdLineKeepsInnerQuotes 拼装层：内部引号逐字保留，只补最外层那一对。
// argv 直接按 Windows 形状写死（shellCmdLine 本身与平台无关），这样非 Windows 上也能跑这条。
func TestShellCmdLineKeepsInnerQuotes(t *testing.T) {
	command := `"C:/Program Files/node.exe" hello.js`
	got := shellCmdLine(`C:\Windows\System32\cmd.exe`, []string{"cmd.exe", "/D", "/s", "/c", command})

	if strings.Contains(got, `\"`) {
		t.Fatalf("命令行里出现了被转义的引号 \\\"（正是 M1 的成因）：%q", got)
	}
	if !strings.Contains(got, `/D /s /c `) {
		t.Fatalf("缺 /D /s /c（/s 是让 cmd.exe 无条件剥掉最外层那一对引号）：%q", got)
	}
	// 整条命令被恰好一对引号包住：首尾各一个，且命令自身的引号数没变。
	wantTail := ` "` + command + `"`
	if !strings.HasSuffix(got, wantTail) {
		t.Fatalf("命令末尾应成对包最外层引号，期望后缀 %q 实际 %q", wantTail, got)
	}
	if n := strings.Count(got, `"`); n != strings.Count(command, `"`)+2 {
		t.Fatalf("引号总数不对（最外层只该多一对）：期望 %d 实际 %d，命令行 %q",
			strings.Count(command, `"`)+2, n, got)
	}
	// 解释器路径含空格时也要加引号，否则 CreateProcess 会把命令行首段解析错。
	if q := quoteCmdLiteral(`C:\Program Files\cmd.exe`); q != `"C:\Program Files\cmd.exe"` {
		t.Fatalf("含空白的可执行文件路径必须加引号，实际 %q", q)
	}
	if q := quoteCmdLiteral(`C:\Windows\System32\cmd.exe`); strings.Contains(q, `"`) {
		t.Fatalf("无空白的路径不该加引号，实际 %q", q)
	}
}

// TestShellArgvWindowsHasQuietAutoRunAndStrip 开关表：/D 禁 AutoRun（否则被注册表项踢到别的目录）、
// /s 剥最外层引号（新加的那一个）。少了任一条，另一条就不成立。
func TestShellArgvWindowsHasQuietAutoRunAndStrip(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("/D /s /c 是 cmd.exe 特有的开关表")
	}
	argv := shellArgv(`echo "hi"`)
	if len(argv) != 5 || argv[0] != "cmd.exe" || argv[1] != "/D" || argv[2] != "/s" || argv[3] != "/c" {
		t.Fatalf("Windows shell 参数应为 [cmd.exe /D /s /c <command>]，实际 %#v", argv)
	}
	if argv[4] != `echo "hi"` {
		t.Fatalf("命令必须原样作为最后一个参数（引号在 shellCmdLine 里才处理）：%q", argv[4])
	}
}

// TestQuotedCommandActuallyRuns 实况层：真起 cmd.exe 跑带引号的含空格路径。
// M1 未修时这一条必然红（cmd.exe 报「不是内部或外部命令」，exit=1，且没有那行 echo）。
func TestQuotedCommandActuallyRuns(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("M1 是 cmd.exe 的命令行转义缺陷")
	}
	bat := quotedMarkerBat(t)
	s := NewInMemoryBackgroundStore()

	// 模型的主流写法：整条命令就是一个带引号的路径 + 参数。
	e := s.Start("m1-quoted", `"`+bat+`" 2 + 3`, filepath.Dir(bat))
	s.WaitFor(e.ID, 20000, nil)
	out := s.Output(e.ID)
	task := s.Get(e.ID)
	if task == nil || task.ExitCode != 0 {
		t.Fatalf("带引号的命令应以 exit=0 结束，实际 %+v\n输出：%s", task, out)
	}
	// 参数没被最外层引号吞掉：`2 + 3` 得原样出现在 bat 自己打回的那行里。
	if !strings.Contains(out, "MOWEN_QUOTED_OK 2 + 3") {
		t.Fatalf("没看到 .bat 打回的参数（引号被吞或命令没执行）：\n%s", out)
	}
}

// TestCdPrefixSurvivesSpecialChars 实况层之二：cd 前缀把 cwd 包进引号，而整条命令外面还有一对
// 最外层引号 ⇒ 命令行里同时存在两对引号，要证明剥掉最外层之后里面那对仍然有效。
//
// 目录名里放的是 `&` 而不是空格：cmd 的 cd 会把行尾整段当参数（空格、括号实测都不需要引号），
// 真正会被劈开的是 `&` —— 不加引号时 cd 到截断的前半段，后半段被当成一条命令执行。
// 判据取「输出必须恰好只有当前目录这一行」：cmd 的报错是 GBK 字节，按文案匹配会随代码页翻车。
func TestCdPrefixSurvivesSpecialChars(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("cd /d 前缀是 cmd.exe 语法")
	}
	dir := filepath.Join(t.TempDir(), "amp & ws")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建含 & 的目录失败：%v", err)
	}
	s := NewInMemoryBackgroundStore()
	// 裸 `cd` 在【执行期】打印当前目录；不能用 `echo %CD%` —— 变量在解析期就展开了，打印的永远是起点目录。
	e := s.Start("m1-cd", "cd", dir)
	s.WaitFor(e.ID, 20000, nil)
	out := strings.TrimSpace(s.Output(e.ID))
	task := s.Get(e.ID)
	if task == nil || task.ExitCode != 0 {
		t.Fatalf("cd 前缀不该让命令失败，实际 %+v\n输出：%q", task, out)
	}
	if !strings.EqualFold(out, filepath.Clean(dir)) {
		t.Fatalf("输出应恰好只有切过去的那个目录（多出的一行就是 cmd 的报错）：期望 %q 实际 %q", dir, out)
	}
}

// TestQuotedCommandFailureStillReportsRealExitCode 反向兜底：命令确实错时，退出码非 0 且错误原文回得来。
// 没有这一条，「一律 exit=0」的错误实现（比如吞掉 cmd 的返回码）也能让上面几条绿。
func TestQuotedCommandFailureStillReportsRealExitCode(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("退出码语义按 cmd.exe 实测")
	}
	bat := quotedMarkerBat(t)
	s := NewInMemoryBackgroundStore()
	missing := filepath.Join(filepath.Dir(bat), "no_such_script.cmd")
	e := s.Start("m1-neg", `"`+missing+`" arg`, filepath.Dir(bat))
	s.WaitFor(e.ID, 20000, nil)
	task := s.Get(e.ID)
	if task == nil || task.ExitCode == 0 {
		t.Fatalf("不存在的脚本不该以 exit=0 收口，实际 %+v", task)
	}
	if !strings.Contains(s.Output(e.ID), "no_such_script") {
		t.Fatalf("cmd.exe 的错误原文没回喂：%s", s.Output(e.ID))
	}
	// 收口必须有界：WaitFor 已返回，这里再确认可在同一秒内取到记录（不留 running 僵尸）。
	done := make(chan struct{})
	go func() { s.WaitFor(e.ID, 3000, nil); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("已结束的任务再次 WaitFor 仍被阻塞")
	}
}
