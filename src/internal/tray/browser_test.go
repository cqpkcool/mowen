package tray

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// 这两条命令行（默认浏览器打开 / app 模式起主界面窗）错一个字符的表现都是「点了没反应」，
// 而且**只在真机上**暴露。所以判据写成纯构造器的对拍：不 exec、不 Stat，
// 在一台 Linux 容器里也能把三个平台的形状钉住。

func TestDefaultBrowserCommandPerPlatform(t *testing.T) {
	cases := []struct {
		goos     string
		wantExe  string
		wantArgs []string
	}{
		{"windows", "rundll32.exe", []string{"url.dll,FileProtocolHandler", "http://127.0.0.1:8080"}},
		{"darwin", "open", []string{"http://127.0.0.1:8080"}},
		{"linux", "xdg-open", []string{"http://127.0.0.1:8080"}},
	}
	for _, c := range cases {
		exe, args, err := DefaultBrowserCommand(c.goos, "http://127.0.0.1:8080")
		if err != nil {
			t.Fatalf("%s: %v", c.goos, err)
		}
		if exe != c.wantExe || strings.Join(args, "|") != strings.Join(c.wantArgs, "|") {
			t.Errorf("%s 命令行不对：%s %v，期望 %s %v", c.goos, exe, args, c.wantExe, c.wantArgs)
		}
	}
	if _, _, err := DefaultBrowserCommand("plan9", "http://x"); err == nil {
		t.Error("未知平台不该给出一个「看起来能用」的命令")
	}
	for _, bad := range []string{"", "   "} {
		if _, _, err := DefaultBrowserCommand("windows", bad); err == nil {
			t.Error("空地址必须报错，否则会打开一个空白浏览器窗口当成「主界面」")
		}
	}
}

func TestWindowsOpenDoesNotGoThroughCmdStart(t *testing.T) {
	// `cmd /c start <url>` 的第一个带引号参数被 cmd 当成**窗口标题**，
	// 于是得到一个空标题窗口 + 没打开的页面。这条围栏钉住我们没走那条路。
	_, args, err := DefaultBrowserCommand("windows", "http://127.0.0.1:8080")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, ban := range []string{"cmd", "/c", "start"} {
		if strings.Contains(joined, ban) {
			t.Errorf("Windows 上打开默认浏览器不该经过 shell（%q 出现在 %q 里）", ban, joined)
		}
	}
}

// TestMainProfileDirLivesInDataRoot 钉住主界面窗那份配置目录的出处。
//
// 独立的 --user-data-dir 是「窗口属于本进程、pid 可记账」的前提；写成数据根本身
// （复用用户配置）会让 spawn 出去的命令被已有浏览器进程接管并立刻退出，第二次点击就再开一扇。
func TestMainProfileDirLivesInDataRoot(t *testing.T) {
	// 用分隔符中性的根目录：这条规矩说的是「在数据根下面」，不是「长什么样」，
	// 把 Windows 的反斜杠写进断言会让这个跨平台文件在非 Windows 上假红。
	root := filepath.Join(string(filepath.Separator), "data", "root")
	got := MainProfileDir(root)
	if filepath.Base(got) != "tray-profile-main" || filepath.Dir(got) != root {
		t.Errorf("主界面配置目录必须直接落在数据根内（与库同生命周期，卸载/搬走时一起走）：%s", got)
	}
}

// TestMainCommandShape 是主界面窗那条命令行的判据。
func TestMainCommandShape(t *testing.T) {
	args, err := MainCommand(`C:\Edge\msedge.exe`, "http://127.0.0.1:8080/", `D:\mowen\tray-profile-main`)
	if err != nil {
		t.Fatal(err)
	}
	if args[0] != "--app=http://127.0.0.1:8080/" {
		t.Errorf("--app 必须是第一条参数且带完整地址，实际 %q", args[0])
	}
	joined := strings.Join(args, " ")
	for _, need := range []string{"--user-data-dir=D:\\mowen\\tray-profile-main", "--window-size=1280x860", "--no-first-run", "--no-default-browser-check", "--disable-sync"} {
		if !strings.Contains(joined, need) {
			t.Errorf("主界面命令行缺 %q：%s", need, joined)
		}
	}
	// MainFlags 里的杂音消除旗必须一条不少地落进命令行：分叉的表现是
	// 第一次弹主界面时先来一趟浏览器引导页，而那一页会占住整张 app 窗。
	for _, f := range MainFlags {
		if strings.HasPrefix(f, "--window-size") {
			continue
		}
		if !strings.Contains(joined, f) {
			t.Errorf("MainFlags 里的 %q 没落进命令行：%s", f, joined)
		}
	}
}

// TestMainCommandRefusesIncompleteInput 三条输入缺任何一条都要报错。
//
// 共用的校验住在 AppWindowCommand 里；以后谁给 MainCommand 另写一条不走校验的拼装，
// 本文件会红。
func TestMainCommandRefusesIncompleteInput(t *testing.T) {
	for name, args := range map[string]func() ([]string, error){
		"缺可执行文件": func() ([]string, error) { return MainCommand("", "http://x/", "p") },
		"缺地址":       func() ([]string, error) { return MainCommand("msedge.exe", "", "p") },
		"缺配置目录":     func() ([]string, error) { return MainCommand("msedge.exe", "http://x/", "   ") },
	} {
		got, err := args()
		if err == nil {
			t.Errorf("缺 %s 时 MainCommand 该报错而不是给出一条必然弹空白窗的命令行：%v", name, got)
		}
	}
}

// TestMainWindowURLAlwaysHasAPath 钉住「补一个尾斜杠」这一格。
//
// 这不是格式洁癖：`--app=http://127.0.0.1:8446`（只有源、没有路径）在 Chrome/Edge 里会被
// 归成搜索词，用户得到的是一扇搜索引擎的 app 窗 —— 而 app 模式没有地址栏，他看不出自己
// 被带去别处了。三种写法（带斜杠 / 不带 / 带一堆空白）都得落到同一个带路径的地址上。
func TestMainWindowURLAlwaysHasAPath(t *testing.T) {
	for _, in := range []string{"http://127.0.0.1:8446", "http://127.0.0.1:8446/", "  http://127.0.0.1:8446//  "} {
		got, err := MainWindowURL(in)
		if err != nil {
			t.Fatalf("%q 是合法地址：%v", in, err)
		}
		if got != "http://127.0.0.1:8446/" {
			t.Errorf("%q → %q，应为 http://127.0.0.1:8446/（不带路径会被浏览器当搜索词）", in, got)
		}
	}
	for _, bad := range []string{"", "   ", "127.0.0.1:8446", "file:///D:/x/index.html"} {
		if got, err := MainWindowURL(bad); err == nil {
			t.Errorf("空地址或非 http(s) 要报错，实际给出 %q", got)
		}
	}
}

func TestBrowserFinderPrefersAppPathsThenFixedThenPath(t *testing.T) {
	hits := map[string]bool{
		`C:\Edge\msedge.exe`:        true,
		`C:\Chrome\chrome.exe`:      true,
		`C:\Windows\System32\x.exe`: true,
	}
	exists := func(p string) bool { return hits[p] }

	f := BrowserFinder{
		GOOS:   "windows",
		Env:    map[string]string{"PROGRAMFILES": `C:\Program Files`},
		Exists: exists,
		LookPath: func(name string) (string, error) {
			return `C:\Windows\System32\x.exe`, nil
		},
		AppPath: func(name string) (string, error) {
			if name == "msedge.exe" {
				return `"C:\Edge\msedge.exe"`, nil // 带引号的值：安装器写得不一致
			}
			return "", errors.New("没有这个键")
		},
	}
	got, err := f.Find()
	if err != nil {
		t.Fatal(err)
	}
	if got != `C:\Edge\msedge.exe` {
		t.Errorf("App Paths 是权威答案，且引号必须剥掉（不剥就是一个不存在的 exe）：实际 %q", got)
	}
}

func TestBrowserFinderSkipsDeadAppPaths(t *testing.T) {
	// App Paths 里留着卸载后的死路径是常事：不查存在性就会 spawn 一个不存在的文件，
	// 结果是「打开主界面那一行按了没反应」。
	//
	// 期望路径按生产同一方式拼出来（不是照抄我脑补的 `C:\Chrome\chrome.exe`），
	// 这样这一格在 Linux/macOS 的开发机上跑的也是同一条判据，而不是靠平台差异蒙对。
	progFiles := `C:\Program Files`
	want := filepath.Join(progFiles, "Google", "Chrome", "Application", "chrome.exe")
	f := BrowserFinder{
		GOOS:   "windows",
		Env:    map[string]string{"PROGRAMFILES": progFiles},
		Exists: func(p string) bool { return p == want },
		LookPath: func(string) (string, error) {
			return "", errors.New("不在 PATH")
		},
		AppPath: func(name string) (string, error) {
			if name == "msedge.exe" {
				return `C:\Uninstalled\msedge.exe`, nil
			}
			return "", errors.New("没有这个键")
		},
	}
	got, err := f.Find()
	if err != nil {
		t.Fatalf("Edge 的路径是死的，应该继续找 Chrome：%v", err)
	}
	if got != want {
		t.Errorf("回落到固定安装目录失败：实际 %q，期望 %q", got, want)
	}
}

func TestBrowserFinderFailsLoudlyWithNothing(t *testing.T) {
	f := BrowserFinder{
		Env:      map[string]string{},
		Exists:   func(string) bool { return false },
		LookPath: func(string) (string, error) { return "", errors.New("x") },
		AppPath:  func(string) (string, error) { return "", errors.New("x") },
	}
	_, err := f.Find()
	if err == nil {
		t.Fatal("什么都找不到时必须报错 —— 静默返回空串会让上层拿空串去 spawn")
	}
	// 报错的话要说清楚**主界面仍然可用**：app 窗起不来不等于托盘起不来。
	if !strings.Contains(err.Error(), "主界面") {
		t.Errorf("错误信息该给出仍可用的那条路：%v", err)
	}
}

func TestBrowserFinderWithoutExistsFindsNothing(t *testing.T) {
	// 契约：Exists 缺失时一律判「不可用」，而不是拿注册表/PATH 的原文直接当真。
	f := BrowserFinder{AppPath: func(string) (string, error) { return `C:\Edge\msedge.exe`, nil }}
	if _, err := f.Find(); err == nil {
		t.Fatal("没注入 Exists 却找到了浏览器：这一格会放行卸载残留路径")
	}
}
