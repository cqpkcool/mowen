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
// 为什么不做 mac：NSStatusItem 只有 Objective-C 运行时，CGO_ENABLED=0 下拿不到，
// 而为一个图标把 cgo 拉回来会打破三平台交叉编译这条地基。
// 为什么这一批也不做 Linux：StatusNotifierItem 理论上能纯 Go 走 D-Bus，但开发机是 Windows，
// 那个形态一次都没被真跑过 —— 未验证的托盘比没有托盘更糟，它留下的正是
// 「图标在、点了没反应」这种我们最反感的样子。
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
