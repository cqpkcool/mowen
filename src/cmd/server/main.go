// Command server 是 mowen-go 的 Web 服务入口进程。
//
// 入口保持极简：仅把命令行参数交给 app.ServerApp（组合根）并据返回码退出。
// 所有模块装配与 serve / smoke 两种运行模式的细节都在 internal/app 包内实现
// （接口 ServerApp + 实现 serverApp + 工厂 NewServerApp）。
package main

import (
	"os"

	"github.com/mowen/mowen-go/src/internal/app"
	"github.com/mowen/mowen-go/src/internal/common"
)

func main() {
	var launcher app.ServerApp = app.NewServerApp()
	code := launcher.Run(os.Args[1:])
	// os.Exit 不会跑任何 defer，而运行日志是**异步**投给 writer 的：不等它就退，
	// <rootDir>/log/server.log 里一个字都不会留下（2026-10-07 起那份文件是唯一的出口，
	// 屏幕上本来也不再有字）。Run 里的几条早退路径（参数判非法、单实例锁非「已被占」、
	// Build 失败、端口绑定失败）走的正是这一类 —— 它们各有一句「启动失败: …」，
	// 而那一句恰恰是用户唯一需要的下一句话。
	//
	// 收在这里而不是每条 return 前各补一次，为的是「以后新增的早退路径不会漏」。
	// 这一句**真的**会排空：FlushLog 从 #86 起按 logClosed 判状态（旧接线是 sync.Once，
	// 点过一次之后每次都静默不冲）。正常收尾路径上 CloseLog 已排过一遍，writer 也退了，
	// 走到这里是空操作；而没走到 CloseLog 的那几条早退路径（参数判非法、Build 失败、
	// 端口绑定失败）全靠这一句把缓冲里最后那几句话带出来。
	common.FlushLog()
	os.Exit(code)
}
