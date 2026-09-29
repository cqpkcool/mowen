//go:build !windows

package tray

import (
	"context"
	"errors"
	"os/exec"
	"runtime"
)

// Run 在非 Windows 上没有形态可给。返回 ErrUnsupported 而**不是** panic、也不是静返回 nil：
// 调用方据此记一行「本平台无托盘」然后照常起服务。
//
// 为什么不做 mac：systray 的 macOS 那一侧是 Objective-C（文件里有 #import，走 cgo）。
// 它一旦被引到没有构建约束的文件里，CGO_ENABLED=0 的三档交叉编译就全塌，
// 而为一个图标把 cgo 拉回来不值得 —— 这条边界由 TestSystrayImportIsWindowsOnly 钉着。
// 为什么这一批也不做 Linux：库确实有纯 Go 的 D-Bus StatusNotifierItem 实现（不需要 cgo），
// 但它要求会话总线加一个已登记的 StatusNotifierWatcher —— KDE 自带，GNOME 要装扩展，
// 少了那个 watcher 的表现恰好是最坏的那一种：不报错，只是没有图标。
// 而开发机是 Windows，这个形态一次都没被真跑过 —— 未验证的托盘比没有托盘更糟。
func Run(ctx context.Context, deps Deps) error {
	if err := deps.Validate(); err != nil {
		return err
	}
	return ErrUnsupported
}

// HideConsole 非 Windows 上没有控制台窗口可藏。
func HideConsole() error { return nil }

// ConsoleIsOwn 非 Windows 上没有「这张黑窗归谁」可问，恒回假。
//
// 回假的方向是安全的：调用方据此**不动窗口**（不藏、也不为启动失败多留一会儿），
// 而本平台本来也没有需要留的窗口。
func ConsoleIsOwn() bool { return false }

// ForegroundByPID 本平台没有「按进程 id 把窗口带到前台」的通用手段。
// 报错即可：面板管理器把「进程还活着」当成不必重开，于是第二次点击不会起第二个窗口。
func ForegroundByPID(pid int) error {
	return errors.New("本平台不支持把已有窗口带到前台")
}

// AllowForeground 本平台没有「把抢前台的权限交给另一个进程」这一档（那是 Windows 前台锁
// 独有的规则，也是它独有的解法）。报错即可：调用方（第二个实例的唤醒那一步）本来就
// 把这一句当尽力而为，对面会如实回「没抢到前台」。
func AllowForeground(pid int) error {
	return errors.New("本平台不支持把抢前台的权限交给另一个进程")
}

// DefaultFinder 用真实环境找浏览器。
func DefaultFinder() BrowserFinder { return FinderFromEnv() }

// CopyToClipboard 退回各平台的剪贴板命令；找不到工具就报错，
// 由调用方显示出来 —— 静默「以为复制了」比报错更坏。
func CopyToClipboard(text string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("pbcopy")
	default:
		cmd = exec.Command("xclip", "-selection", "clipboard")
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	_, _ = in.Write([]byte(text))
	_ = in.Close()
	return cmd.Wait()
}
