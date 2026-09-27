// Package app 是 mowen-go 进程的「组合根（Composition Root）」与启动入口，
// 对应 Java com.mowen.chatroom.web.WebFactory#main 的职责。
//
// 设计遵循「接口 + 实现类 + 工厂类 + 独立包」：
//   - ServerApp：启动入口接口（Run 解析参数并启动，返回进程退出码）
//   - serverApp：接口的具体实现，封装全部模块装配与 serve / smoke / 登录项登记三种运行模式
//   - NewServerApp：工厂方法，构造默认实现
//
// 本包是进程内唯一允许直接依赖全部内部模块的地方；cmd/server/main.go 仅负责把命令行
// 参数交给 ServerApp.Run，并由返回码决定进程状态，自身保持极简。
//
// 支持的命令行参数：--rootDir=<dir>（数据根目录）、--port=<n>（覆盖配置端口）、
// --debugLog、--smoke、--tray（挂系统托盘图标并藏起控制台，见 tray_cli.go）。
package app

// ServerApp 进程启动入口的抽象。
//
// Run 解析命令行参数并启动对应运行模式，返回进程退出码（0 成功 / 非 0 失败）。
// 调用方（main）据此决定 os.Exit 的退出码，从而把「进程语义」与「装配细节」解耦。
type ServerApp interface {
	// Run 解析 args 并启动对应模式，返回进程退出码。
	Run(args []string) int
}
