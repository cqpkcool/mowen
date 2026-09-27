package tray

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// 这两条命令行（默认浏览器打开 / app 模式起面板）错一个字符的表现都是「点了没反应」，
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

func TestPanelCommandShape(t *testing.T) {
	args, err := PanelCommand(`C:\Edge\msedge.exe`, "http://127.0.0.1:8080/tray.html", `D:\mowen\tray-profile`)
	if err != nil {
		t.Fatal(err)
	}
	if args[0] != "--app=http://127.0.0.1:8080/tray.html" {
		t.Errorf("--app 必须是第一条参数且带完整地址，实际 %q", args[0])
	}
	joined := strings.Join(args, " ")
	for _, need := range []string{"--user-data-dir=D:\\mowen\\tray-profile", "--no-first-run", "--no-default-browser-check"} {
		if !strings.Contains(joined, need) {
			t.Errorf("面板命令行缺 %q：%s", need, joined)
		}
	}
	// --user-data-dir 是「面板进程属于本进程」的唯一凭据；漏了它，第二次点击必起第二个窗口。
	if strings.Contains(joined, "--user-data-dir") && !strings.Contains(joined, "--app=") {
		t.Error("只有配置目录没有 --app 会打开一个普通浏览器窗口")
	}
	for name, mut := range map[string]func() ([]string, error){
		"exe":     func() ([]string, error) { return PanelCommand("", "http://x/tray.html", "p") },
		"url":     func() ([]string, error) { return PanelCommand("msedge.exe", "", "p") },
		"profile": func() ([]string, error) { return PanelCommand("msedge.exe", "http://x/tray.html", "   ") },
	} {
		args, err := mut()
		if err == nil {
			t.Errorf("缺 %s 时 PanelCommand 该报错而不是给出一条必然弹空白窗的命令行：%v", name, args)
		}
	}
}

func TestPanelProfileDirLivesInDataRoot(t *testing.T) {
	// 用分隔符中性的根目录：这条规矩说的是「在数据根下面」，不是「长什么样」，
	// 把 Windows 的反斜杠写进断言会让这个跨平台文件在非 Windows 上假红。
	root := filepath.Join(string(filepath.Separator), "data", "root")
	got := PanelProfileDir(root)
	if filepath.Base(got) != "tray-profile" || filepath.Dir(got) != root {
		t.Errorf("面板配置目录必须直接落在数据根内（与库同生命周期）：%s", got)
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
	// 结果是「面板那一行按了没反应」。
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
	// 报错的话要说清楚**主界面仍然可用**：面板起不来不等于托盘起不来。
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
