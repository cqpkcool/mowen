//go:build windows

package tray

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// ForegroundByPID 把该进程已有的顶层窗口带到前台（面板「再点一次 = 回到同一个窗口」）。
//
// 为什么按 pid 找而不是记下窗口句柄：浏览器不会把它的 app 窗口句柄告诉我们，
// 而我们唯一确定的是自己 spawn 的那个进程。取该 pid 名下**第一个可见**窗口即可 ——
// app 模式窗口天生是它唯一的主窗口，隐藏的那些（输入法、消息窗口）都不满足可见条件。
func ForegroundByPID(pid int) error {
	if pid <= 0 {
		return fmt.Errorf("面板进程没有有效 pid（收到 %d）", pid)
	}
	var found windows.Handle
	enumWindows(func(h windows.Handle) bool {
		if !isWindowVisible(h) {
			return true
		}
		if _, wpid := getWindowThreadProcessID(h); int(wpid) != pid {
			return true
		}
		found = h
		return false
	})
	if found == 0 {
		// 哨兵一起带出去：调用方（Panel.Show）据此重起一张窗，而不是把错误报给用户了事 ——
		// 留着这个 pid，此后每一次点击都落到同一次失败上（真机 2026-10-08 三连 WARN）。
		return fmt.Errorf("进程 %d 没有可见窗口，面板可能已经被关掉: %w", pid, ErrNoVisibleWindow)
	}
	if isIconic(found) {
		showWindow(found, swRestore) // 最小化时必须先还原，否则 SetForegroundWindow 只点亮任务栏图标
	}
	if !setForegroundWindow(found) {
		return fmt.Errorf("SetForegroundWindow 被拒绝（前台锁）：窗口 %d", found)
	}
	return nil
}

// DefaultFinder 除了 PATH / 常规安装目录，还查注册表的 App Paths ——
// 那是「这台机器上 Edge 到底装在哪」的权威答案（自定义安装目录、非 C 盘都靠它）。
func DefaultFinder() BrowserFinder {
	f := FinderFromEnv()
	f.AppPath = appPathFromRegistry
	return f
}

func appPathFromRegistry(name string) (string, error) {
	path := `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths\` + name
	var lastErr error
	// 32/64 两个视图都查：Edge/Chrome 的写入位置随安装方式与进程位数而变，
	// 只查一个视图的结果是「有时候找得到、有时候找不到」——最难复现的那类问题。
	for _, view := range []uint32{registry.WOW64_64KEY, registry.WOW64_32KEY} {
		for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
			k, err := registry.OpenKey(root, path, registry.QUERY_VALUE|view)
			if err != nil {
				lastErr = err
				continue
			}
			v, _, err := k.GetStringValue("") // App Paths 的默认值就是可执行文件全路径
			k.Close()
			if err != nil {
				lastErr = err
				continue
			}
			// 值里可能带引号或前后空格（安装器写得不一致）：不剥就会得到一个不存在的 exe。
			if p := trimRegPath(v); p != "" {
				return p, nil
			}
		}
	}
	if lastErr == nil {
		lastErr = errors.New("键不存在")
	}
	return "", fmt.Errorf("注册表 App Paths 里没有 %s: %w", name, lastErr)
}

// CopyToClipboard 写一段 UTF-16 文本到系统剪贴板。
func CopyToClipboard(text string) error {
	u, err := windows.UTF16FromString(text)
	if err != nil {
		return fmt.Errorf("文本里有 NUL，无法写进剪贴板: %w", err)
	}
	if !openClipboard(0) {
		// 最常见的原因是别的程序正开着剪贴板（远端桌面、密码管理器）。
		return errors.New("剪贴板被其它程序占用，稍后再试一次")
	}
	defer closeClipboard()
	emptyClipboard()

	nbytes := uintptr(len(u) * 2)
	mem := globalAlloc(uintptr(gmemMoveable), nbytes)
	if mem == 0 {
		return errors.New("GlobalAlloc 失败：剪贴板内存申请不下来")
	}
	dst := globalLock(mem)
	if dst == 0 {
		globalFree(mem)
		return errors.New("GlobalLock 失败")
	}
	moveMemory(dst, uintptr(unsafe.Pointer(&u[0])), nbytes)

	if setClipboardData(cfUnicodeText, mem) == 0 {
		// 失败才由我们负责释放：SetClipboardData 一旦成功，这块内存的归属就转给了系统，
		// 再 GlobalFree 是把别人的内存还给堆 —— 那是一次随机崩溃，而不是当场报错。
		globalFree(mem)
		return errors.New("SetClipboardData 失败")
	}
	return nil
}
