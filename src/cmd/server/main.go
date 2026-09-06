// Command server 是 mowen-go 的 Web 服务入口进程。
//
// 入口保持极简：仅把命令行参数交给 app.ServerApp（组合根）并据返回码退出。
// 所有模块装配与 serve / smoke 两种运行模式的细节都在 internal/app 包内实现
// （接口 ServerApp + 实现 serverApp + 工厂 NewServerApp）。
package main

import (
	"os"

	"github.com/mowen/mowen-go/src/internal/app"
)

func main() {
	var launcher app.ServerApp = app.NewServerApp()
	os.Exit(launcher.Run(os.Args[1:]))
}
