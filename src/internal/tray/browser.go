package tray

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
)

// 打开浏览器 / 起一个 app 模式窗口，是托盘唯一必须「离开本进程」的两个动作。
// 它们被刻意写成**纯命令构造器**（照 autostart.BuildPlan 的形状）：不 Stat、不 exec，
// 于是在任何一台主机上都能对三个 GOOS 分别断言「给的是哪条命令行」——
// 而这两条命令行错一个字符的表现是「点了没反应」，没有任何报错可看。

// DefaultBrowserCommand 用系统默认浏览器打开地址（装了 PWA 时，Windows 会直接开到那个应用窗口）。
func DefaultBrowserCommand(goos, url string) (string, []string, error) {
	if strings.TrimSpace(url) == "" {
		return "", nil, errors.New("没有地址可打开")
	}
	switch goos {
	case "windows":
		// rundll32 + url.dll,FileProtocolHandler 而不是 `cmd /c start`：后者要把整条命令行
		// 再交给一次 shell 解析，而 start 把**第一个带引号的参数当成窗口标题** ——
		// 地址里出现引号就会得到一个空标题窗口 + 没打开的页面。
		return "rundll32.exe", []string{"url.dll,FileProtocolHandler", url}, nil
	case "darwin":
		return "open", []string{url}, nil
	case "linux":
		return "xdg-open", []string{url}, nil
	default:
		return "", nil, fmt.Errorf("平台 %s 没有「用默认浏览器打开」的形态", goos)
	}
}

// mainWindowWidth/Height 是主界面那张 app 模式窗的初始尺寸，与原生壳那张窗同源
// （app 包里的 windowWidth/windowHeight），这一条由 app 包那条围栏钉着：原生窗与浏览器窗
// 两种尺寸的后果不是难看，是用户在原生窗与浏览器窗之间来回切时，同一个两栏界面
// 一次挤成一列一次摊开成两列 —— 而他不知道屏幕上有两种窗。
// 尺寸只写这一处：MainFlags 的尺寸旗与「居中」那枚参数（MainWindowPositionFlag）都从
// 这对常量算，两处各写一遍的话，改尺寸的人会忘掉居中那一份。
const (
	mainWindowWidth  = 1280
	mainWindowHeight = 860
)

// MainFlags 是主界面那一张 app 模式窗的固定参数。
var MainFlags = []string{
	"--no-first-run",
	"--no-default-browser-check",
	"--disable-sync",
	fmt.Sprintf("--window-size=%dx%d", mainWindowWidth, mainWindowHeight),
}

// MainWindowPositionFlag 返回把主界面窗居中放进主屏工作区的那一枚参数；读不到工作区
// （非 Windows、或读数失败）回空串，调用方就不带这枚参数 —— 让浏览器用它自己的默认位，
// 而不是按一个可能错得离谱的坐标把窗搬没了。
//
// 「弹出主界面 = 落在桌面中间」是 2026-10-19 按用户裁定加的：那扇窗此前开在浏览器自己
// 挑的位置（常常叠着上次那扇的错位），与「一下直达、摆在眼前」的期待相反。
func MainWindowPositionFlag() string {
	return mainWindowPositionFlag(mainWindowWidth, mainWindowHeight)
}

// AppWindowCommand 构造「用浏览器起一张 app 模式窗」的命令行；主界面窗走这一段。
//
// 为什么给一个**独立的 user-data-dir**（放在数据根下）而不是复用用户的浏览器配置：
// 一个独立配置目录意味着这一个进程就是我们自己的子进程，窗口因此有了确定的 pid ——
// 「再点一次托盘就复用同一个窗口、并把它带到前台」这件事才有依据。
// 复用默认配置的话，spawn 出去的命令会被已存在的浏览器进程接管并立刻退出，
// 我们手里的 pid 当场失效，第二次点击就会再开一个窗口，第三次又一个。
//
// 代价如实写在这里：独立目录是全新配置，首次弹出会慢一拍；它也不会带用户的书签和登录态。
// 换到的是「不重复开窗」—— 桌面应用里这一条比书签值钱。
//
// ⚠️ 独立配置目录是「窗口属于本进程、于是 pid 当数」的前提；写成 rootDir 本身（复用用户配置）
// 会让 spawn 出去的命令被已有浏览器进程接管并立刻退出，第二次点击就再开一扇窗。
func AppWindowCommand(exe, url, profileDir string, flags []string) ([]string, error) {
	if strings.TrimSpace(exe) == "" {
		return nil, errors.New("没有可用的浏览器可执行文件")
	}
	if strings.TrimSpace(url) == "" {
		return nil, errors.New("app 模式窗需要一个完整地址（含端口）才能起，否则弹出的是空白页")
	}
	if strings.TrimSpace(profileDir) == "" {
		return nil, errors.New("app 模式窗需要独立的配置目录，否则窗口不属于本进程")
	}
	args := []string{"--app=" + url, "--user-data-dir=" + profileDir}
	return append(args, flags...), nil
}

// MainCommand 构造「起一个主界面 app 模式窗」的命令行（形状见 AppWindowCommand）。
//
// 这一张窗就是「打开主界面」那一行的新形状：没有标签页、没有地址栏、没有扩展，
// 屏幕上是一张只装着本应用的浏览器窗 —— 与「在浏览器中打开」那一行给的**一个普通标签页**
// 是两件事，而这两行此前给的是同一个东西（这正是用户报的缺陷）。
func MainCommand(exe, url, profileDir string) ([]string, error) {
	return AppWindowCommand(exe, url, profileDir, MainFlags)
}

// MainProfileDir 主界面窗的配置目录落在数据根内 —— 与库、日志同生命周期，卸载/搬走时一起走。
func MainProfileDir(rootDir string) string {
	return filepath.Join(rootDir, "tray-profile-main")
}

// MainWindowURL 拼出主界面那一张窗要加载的地址：校验 http(s)，并**保证一个尾斜杠**。
//
// 补斜杠不是格式洁癖：`--app=http://127.0.0.1:8446`（只有源、没有路径）在 Chrome/Edge 里
// 会走搜索词那条分类，用户得到的是一扇搜索引擎结果的 app 窗。而 app 模式没有地址栏，
// 他看不出自己已经被带去别处 —— 这一格错了，症状是「点了主界面，出来一个陌生页面」。
//
// 校验与起窗那条同一条：拿不到 http(s) 就别起窗。
func MainWindowURL(baseURL string) (string, error) {
	base := strings.TrimSpace(baseURL)
	if base == "" {
		return "", errors.New("还没有服务地址，主界面没有可加载的页面")
	}
	if !strings.HasPrefix(base, "http://") && !strings.HasPrefix(base, "https://") {
		return "", errors.New("服务地址不是一个 http(s) 地址：" + base)
	}
	return strings.TrimRight(base, "/") + "/", nil
}

// BrowserFinder 是「本机到底有没有一个能用的浏览器」这件事的全部外部依赖。
// 三个钩子都可为 nil（nil 表示该途径拿不到），这样测试能精确造出各种残缺环境。
type BrowserFinder struct {
	// GOOS 决定查哪些固定安装位置。留空 = 用当前平台；测试里显式填 windows，
	// 才能在开发机上验证「Windows 那套候选目录」真的是按顺序试下来的 ——
	// 否则这条测试要么永远跑不到，要么只能跳过（跳过的测试不比没有测试更好）。
	GOOS string
	// Env 通常取 os.Environ() 折成的 map；测试里是一张假表。
	Env map[string]string
	// LookPath / Exists / AppPath 分别对应 PATH 查找、文件在不在、注册表 App Paths。
	LookPath func(name string) (string, error)
	Exists   func(path string) bool
	// AppPath 读 `...\App Paths\<name>` 里的安装路径；只有 Windows 那层会给非 nil
	// （registry 包在非 Windows 上根本不参与编译）。
	AppPath func(name string) (string, error)
}

// browserNames 是候选浏览器顺序，也是**产品裁定**：Edge 排第一，因为每个 Win10/11 都有它，
// 而且 PWA 安装走的是同一个 shell；把 Chrome 排前面会让「没装 Chrome 的机器」第一次点面板就落空。
var browserNames = []string{"msedge.exe", "chrome.exe"}

// Find 返回第一个真正存在的浏览器可执行文件路径。
//
// 每条途径都要过 Exists 才算数：App Paths 里的值可能是卸载残留，PATH 里的名字可能是个
// 0 字节的跳板 —— 拿去 spawn 的结果是「窗口没出现，托盘这边连错误都没有」。
func (f BrowserFinder) Find() (string, error) {
	for _, name := range browserNames {
		if p, err := f.resolveAppPath(name); err == nil && f.usable(p) {
			return p, nil
		}
		for _, dir := range f.fixedDirs() {
			p := filepath.Join(dir, name)
			if f.usable(p) {
				return p, nil
			}
		}
		if f.LookPath != nil {
			if p, err := f.LookPath(name); err == nil && f.usable(p) {
				return p, nil
			}
		}
	}
	return "", fmt.Errorf("本机找不到 Edge 或 Chrome，托盘「打开主界面」窗起不来（仍可用系统默认浏览器打开）")
}

func (f BrowserFinder) resolveAppPath(name string) (string, error) {
	if f.AppPath == nil {
		return "", errors.New("本平台没有 App Paths 这个途径")
	}
	v, err := f.AppPath(name)
	if err != nil {
		return "", err
	}
	return trimRegPath(v), nil
}

// trimRegPath 剥掉注册表值里的引号与前后空白。
//
// 安装器写 App Paths 时并不统一：有的直接写路径，有的写成一整条带引号的命令行。
// 带引号的那条照原样拿去 Exists 一律为假，或者直接 spawn 一个不存在的文件 ——
// 表现都是「按了面板那一行没反应」。规则放在纯函数层，Windows 那层和测试共用同一份。
func trimRegPath(v string) string {
	return strings.Trim(strings.TrimSpace(v), `"`)
}

func (f BrowserFinder) goos() string {
	if s := strings.TrimSpace(f.GOOS); s != "" {
		return s
	}
	return runtime.GOOS
}

// fixedDirs 是三个平台的常规安装位置。环境变量优先，缺省回落到硬编码路径 ——
// 非 C 盘安装、或者被策略改过 Program Files 位置的机器上，硬编码那几条就是兜底用的。
func (f BrowserFinder) fixedDirs() []string {
	get := func(k, def string) string {
		if v := strings.TrimSpace(f.Env[k]); v != "" {
			return v
		}
		return def
	}
	switch f.goos() {
	case "windows":
		return []string{
			get("PROGRAMFILES", `C:\Program Files (x86)\Microsoft\Edge\Application`),
			get("PROGRAMFILES(X86)", `C:\Program Files (x86)\Microsoft\Edge\Application`),
			filepath.Join(get("PROGRAMFILES", `C:\Program Files`), "Microsoft", "Edge", "Application"),
			filepath.Join(get("PROGRAMFILES", `C:\Program Files`), "Google", "Chrome", "Application"),
			filepath.Join(get("LOCALAPPDATA", "."), "Google", "Chrome", "Application"),
		}
	case "darwin":
		return []string{
			"/Applications/Microsoft Edge.app/Contents/MacOS",
			"/Applications/Google Chrome.app/Contents/MacOS",
		}
	default:
		return []string{"/usr/bin", "/snap/bin", "/var/lib/flatpak/exports/bin"}
	}
}

func (f BrowserFinder) usable(path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	if f.Exists == nil {
		return false
	}
	return f.Exists(path)
}
