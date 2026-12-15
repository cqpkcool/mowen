// Package tool 是工具模块的唯一出口：构建内置工具注册表。
package tool

import (
	"os"
	"runtime"

	"github.com/mowen/mowen-go/src/internal/config"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
	"github.com/mowen/mowen-go/src/internal/tool/agentdesktop"
	"github.com/mowen/mowen-go/src/internal/tool/browserexec"
	"github.com/mowen/mowen-go/src/internal/tool/impl"
	"github.com/mowen/mowen-go/src/internal/tool/nuphus"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
	"github.com/mowen/mowen-go/src/internal/tool/uia"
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
	// find_tools：工具发现（元工具），让模型按关键词/分组检索本表里的 function calling，
	// 或凭精确工具名取回完整参数 schema。传的是**同一张 reg**，所以后续 ReplaceGroup 灌进来的
	// mcp / skill 与 web 侧注册的经验四枚工具，运行期都能被它查到（构造期拷快照则查不到）。
	reg.Register(impl.NewFindToolsTool(reg))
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
	// 视频/音频走 ffmpeg；图像与 PSD/PSB 一律走 imgproc（后缀优先、文件头兜底的回退链与像素闸都在那一条出处）；
	// PDF 用 pdfcpu（合并/压缩/页面计数/抽取/旋转/图转 PDF）；PDF 文本抽取已移出本表（改走 pdf_to_markdown 工具，由大模型按需转写）；
	// 文档(docx/pptx/xlsx)用标准库 OOXML 解析（零依赖）。
	reg.Register(impl.NewPdfMergeTool())
	reg.Register(impl.NewPdfCompressTool())
	reg.Register(impl.NewPdfPageCountTool())
	reg.Register(impl.NewPdfImagesToPdfTool())
	reg.Register(impl.NewPdfExtractPagesTool())
	reg.Register(impl.NewPdfRotateTool())
	// pdf_to_markdown：把「上传的 PDF 附件」通过大模型转成结构化 Markdown（function calling 版，
	// 取代原先上传时服务端先转写那条路）。模型需要 PDF 内容时主动调用，按 attachment_id 定位 uploads 下的文件。
	reg.Register(impl.NewPdfToMarkdownTool(modelConfigs))
	reg.Register(impl.NewImageCompressTool())
	reg.Register(impl.NewImageConvertTool())
	reg.Register(impl.NewImageResizeTool())
	reg.Register(impl.NewImageInfoTool())
	reg.Register(impl.NewImageStitchTool())
	// 程序化绘制、选区掩码与调色：这三条是 imgproc 门面（Draw/BuildSelection/Adjust）唯一的工具出口，
	// 画布上的工具节点要靠它们出图，所以必须与上面那几条读侧工具一起注册，少一条就是节点递得出参数而注册表认不出。
	reg.Register(impl.NewImageDrawTool())
	reg.Register(impl.NewImageMaskTool())
	reg.Register(impl.NewImageAdjustTool())
	reg.Register(impl.NewImageCompressBatchTool())
	reg.Register(impl.NewImageResizeBatchTool())
	reg.Register(impl.NewImageConvertBatchTool())
	reg.Register(impl.NewPsdReadTool())
	reg.Register(impl.NewPsdLayerExportTool())
	reg.Register(impl.NewPsdEditTool())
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
	// 简历画布四格式的后两格：HTML（write_file）与 Word（doc_write）之外，
	// PDF（html_to_pdf：chromedp 无头打印）与 PPT（ppt_write：从零拼 OOXML）两条写侧出口也接上。
	reg.Register(impl.NewHtmlToPdfTool())
	reg.Register(impl.NewPptWriteTool())
	// 简历模板助手画布的核心出口：把 resume.json 用一份纯 HTML + Go 模板语法的模板
	// 渲染成单文件可打印的 resume.html（9 套内置主题，样式内联、@page A4、零外链，
	// 解决旧版「模型手写 HTML 不可控」的短板）。它必须进「简历模板助手」渲染环白名单、
	// 也必须真在工具表上（否则那一格能力静默消失），由 TestSeedResumeTemplateCanvas 与
	// TestCanvasToolContractMatchesSeededGraphs 逐枚点名。
	reg.Register(impl.NewRenderResumeTool())
	// ── Word 版式族（wordproc 的对外出口：结构编辑 / 字符与段落格式 / 页面与样式排版）──
	// 与 doc_patch 同一套段落锚点，所以两边指的必须是同一段——分流话术各说各的，别混成一个「失败」。
	reg.Register(impl.NewWordEditTool())
	reg.Register(impl.NewWordFormatTool())
	reg.Register(impl.NewWordTypesetTool())
	reg.Register(impl.NewWordApplyTemplateTool())
	// ── YOLO 目标检测与训练族（4 枚）──
	// 检测走 engine 的通用 YOLO 会话（cgo 构建下由 onnx 子包登记；非 cgo 构建如实报不可用），
	// 标注/数据集/训练三枚是纯 Go 的文件与子进程编排，训练那枚才真的起 python + Ultralytics。
	// 四枚同住 yolo 分组：前端树把它们并进「检索与感知」大类（见 14c-cap-tool-tree.js）。
	reg.Register(impl.NewYoloDetectTool())
	reg.Register(impl.NewYoloAnnotateTool())
	reg.Register(impl.NewYoloDatasetTool())
	reg.Register(impl.NewYoloTrainTool())
	// ── nuphus 桌面/浏览器/本地 AI 工具（17 桌面 + 29 浏览器 + 2 本地 AI，共 48）──
	// 纯 Go 实现：桌面走 lxn/win + kbinani/screenshot，浏览器走 chromedp，
	// 视觉/perceive 走 AI 引擎（engine 包：BYOK 视觉兜底 / 本地 PP-OCRv4 + YOLO 图标，两路按 IoU 合并），
	// 其中 OCR 那一路用哪只引擎由「全局配置 → 图像与 OCR」决定（见 nuphus.resolveOcr）。
	// 不再依赖外部执行文件，始终注册。
	// OCR 引擎按「全局配置 → 图像与 OCR」选型；远程那一档要按 id 回查 model_configs 那一行，
	// 所以先把 DAO 注进来再注册（nil 时远程档会如实报「取不到那一行」，local/off 两档不受影响）。
	nuphus.BindModelConfigs(modelConfigs)
	nuphus.Register(reg)
	// ── Windows UIA 控件树族（5 枚：dump/find/info/set_focus/click_element）──
	// 与 desktop_* 一族共用 hwnd 与物理点击通道，但走 UI Automation 的控件树读元素。
	// 跨平台始终注册：非 Windows 平台调用时 handler 返回「仅 Windows」错误。
	// 注：agent-desktop 接入后将逐步替代本族（见下方 agentdesktop.Register）。
	uia.Register(reg)
	// ── agent-desktop 桌面自动化（cgo FFI，单个分派工具 agent_desktop）──
	// 跨平台「计算机使用」能力：无障碍树 observe → act → verify 循环，随包内嵌固定版本 DLL。
	// 仅 Windows 启用（DLL 可用时注册）；随接入逐步替代 uia_*（后者为 Windows 专用 UIA 控件树）。
	agentdesktop.Register(reg)
	// ── 小红书自动化族（18 枚，xhs 分组）──
	// 进程内直接调用仓库根 xiaohongshu-mcp/xhslib 的能力（非 MCP / 非 HTTP 代理）：
	// 登录二维码 / cookies 复用、图文与视频发布、搜索、详情、互动、用户资料、通知。
	// 注册进同一张表后，/api/tools、Function Graph、agentloop、工作流 pipe_tool 均可选可调。
	impl.RegisterXhsTools(reg)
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

// ShutdownUIA 关停 uia 那两条常驻的 COM apartment worker（控件视图 + 原始视图）。
//
// 与 ShutdownBrowser 同形：宿主自己的收尾序列调用，本包不挂 signal.Notify。
// 不调也不会出大事——进程在退、COM apartment 随线程终止；留着不调就是漏，
// 而这条「打开/关闭」对称契约也是后续要在这两条 worker 上加缓存/订阅的前提。
func ShutdownUIA() { uia.Shutdown() }
