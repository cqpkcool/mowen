// Package tool 是工具模块的唯一出口：构建内置工具注册表。
package tool

import (
	"os"
	"runtime"

	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/tool/browserexec"
	"github.com/mowen/mowen-go/src/internal/tool/impl"
	"github.com/mowen/mowen-go/src/internal/tool/nuphus"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// IsWindows 当前是否运行在 Windows 平台。
func IsWindows() bool { return runtime.GOOS == "windows" }

// RunTerminalCmdTool 按当前运行平台选择 run_terminal_cmd 的实现（两个完全独立的 Tool）。
func RunTerminalCmdTool() tsvc.Tool {
	if IsWindows() {
		return impl.NewWindowsRunTerminalCmdTool()
	}
	return impl.NewLinuxRunTerminalCmdTool()
}

// CreateDefault 内置工具全集（仅文件类，无外部依赖，供冒烟 / 无 DAO 场景使用）。
func CreateDefault() tsvc.ToolRegistry { return Create(nil, nil, nil, nil) }

// Create 内置工具全集。
//
// 仅在提供了 config 与 workers 时注册 create_worker（依赖 DAO 创建 worker，
// 无 DAO 的场景如纯文件冒烟不暴露它）。
// 仅在提供了 rolePresets 时注册 create_role_preset（依赖 role_presets 表持久化角色预设，
// 无 DAO 的场景不暴露它）。
// 浏览器自动化仅当 backend 非 off 且 CLI 可用时注册。
func Create(config config.ConfigService, workers daosvc.IWorkersDao, modelConfigs daosvc.IModelConfigDao, rolePresets daosvc.IRolePresetDao) tsvc.ToolRegistry {
	reg := impl.NewDefaultToolRegistry()
	reg.Register(impl.NewReadFileTool(config))
	reg.Register(impl.NewWriteFileTool())
	// create_dirs / create_files 必须在 write_file 之后注册：批量建目录 / 空文件，参数都是路径数组（不含 content）。
	reg.Register(impl.NewCreateDirsTool())
	reg.Register(impl.NewCreateFilesTool())
	reg.Register(impl.NewListDirTool())
	reg.Register(impl.NewGrepTool())
	reg.Register(impl.NewSearchReplaceTool())
	reg.Register(RunTerminalCmdTool())
	reg.Register(impl.NewGetTaskOutputTool())
	reg.Register(impl.NewKillTaskTool())
	reg.Register(impl.NewListTasksTool())
	reg.Register(impl.NewTodoWriteTool())
	// recall_context：把副仓（context_archives）里被截断/清理掉的历史工具输出原文**寻址取回**。
	// 只读工具，DAO 从 ToolContext 拿（构造期无会话），因此始终注册。
	reg.Register(impl.NewRecallContextTool(config))
	if config != nil && workers != nil {
		reg.Register(impl.NewCreateWorkerTool(config, workers, modelConfigs))
	}
	if rolePresets != nil {
		reg.Register(impl.NewCreateRolePresetTool(rolePresets))
	}
	if bet := browserexec.NewBrowserExecTool(); bet.IsAvailable() {
		reg.Register(bet)
	}
	// ── 媒体处理工具（PDF / 图像 / 视频 / 音频 / 文档 转文本）──
	// 视频/音频走 ffmpeg；图像用标准库 image + golang.org/x/image；
	// PDF 用 pdfcpu + ledongthuc/pdf；文档(docx/pptx/xlsx)用标准库 OOXML 解析（零依赖）。
	reg.Register(impl.NewPdfMergeTool())
	reg.Register(impl.NewPdfCompressTool())
	reg.Register(impl.NewPdfPageCountTool())
	reg.Register(impl.NewPdfExtractTextTool())
	reg.Register(impl.NewPdfImagesToPdfTool())
	reg.Register(impl.NewPdfExtractPagesTool())
	reg.Register(impl.NewPdfRotateTool())
	reg.Register(impl.NewImageCompressTool())
	reg.Register(impl.NewImageConvertTool())
	reg.Register(impl.NewImageResizeTool())
	reg.Register(impl.NewImageInfoTool())
	reg.Register(impl.NewImageStitchTool())
	reg.Register(impl.NewImageCompressBatchTool())
	reg.Register(impl.NewImageResizeBatchTool())
	reg.Register(impl.NewImageConvertBatchTool())
	reg.Register(impl.NewVideoCompressTool())
	reg.Register(impl.NewVideoExtractAudioTool())
	reg.Register(impl.NewVideoExtractFramesTool())
	reg.Register(impl.NewVideoInfoTool())
	reg.Register(impl.NewVideoToGifTool())
	reg.Register(impl.NewVideoCutTool())
	reg.Register(impl.NewAudioConvertTool())
	reg.Register(impl.NewDocExtractTextTool())
	// ── 文档读写族（docproc 的对外出口：结构化读取 / 锚点定点改写 / Markdown 新建）──
	// doc_extract_text 保留：聊天附件那条链要的是无锚点纯文本，两者共用同一个注册表。
	reg.Register(impl.NewDocReadTool())
	reg.Register(impl.NewDocPatchTool())
	reg.Register(impl.NewDocWriteTool())
	// ── nuphus 桌面/浏览器工具（16 桌面 + 23 浏览器，共 39）──
	// 纯 Go 实现：桌面走 lxn/win + kbinani/screenshot，浏览器走 chromedp，
	// 视觉/perceive 走本地 AI 引擎（engine 包：BYOK 视觉兜底 / 本地 PP-OCRv4）。不再依赖外部执行文件，始终注册。
	nuphus.Register(reg)
	// 仅 e2e 护栏验证（配合 MOWEN_MOCK_LOOP 环境变量）注册测试工具，正常路径不暴露
	if os.Getenv("MOWEN_MOCK_LOOP") != "" {
		reg.Register(impl.NewMockEchoTool())
	}
	return reg
}

// ShutdownBrowser 回收浏览器工具族持有的外部进程（nuphus 那个常驻 Chrome）。
//
// 出口只有这一条，且必须由**宿主自己的收尾序列**调用：这个包不是常驻进程，谁用它谁负责收尸。
// 以前是 nuphus 自己在 init 里挂一条 signal.Notify —— 那是第二条退出路径，而桌面那两条出口
// （托盘按「退出」、关掉原生窗口）根本不产生真信号，于是进程退了、屏幕上一排 Chrome 还开着。
// 判据钉在 internal/app 那侧（见 browser_reap_fence_test.go）。
func ShutdownBrowser() { nuphus.Shutdown() }
