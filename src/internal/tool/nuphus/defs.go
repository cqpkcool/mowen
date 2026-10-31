package nuphus

import (
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// ToolDef 一条 nuphus 工具定义的静态元数据（由 TOOLS.zh-CN.md 翻译而来）。
//
// 字段与 services.Tool 一一对应：名字、模型可见描述、是否只读（决定 ask/plan 模式
// 下是否可见）、OpenAI function-calling 风格的参数 schema，以及实际执行的 Handler。
type ToolDef struct {
	Name     string
	Desc     string
	ReadOnly bool
	Schema   jsonx.Object
	Handler  ToolHandler
}

// ToolHandler 工具实际执行体：由模型传入的参数 + 工具上下文，返回给模型的文本。
type ToolHandler func(args jsonx.Object, ctx *services.ToolContext) (string, error)

// defs 全部 42 个工具（17 桌面 + 23 浏览器 + 2 本地 AI 引擎：image_ocr / semantic_search），
// 桌面那一路与参考文档 TOOLS.zh-CN.md 的 tools/list 对齐，另加本仓自有的 desktop_find。
//
// 只读集合（13 个对应文档 readOnlyHint=true）：desktop_screen_size /
// desktop_windows_list / desktop_window_info / desktop_vision / desktop_perceive /
// desktop_ocr / browser_snapshot / browser_extract / browser_cookies_get /
// browser_list_tabs / browser_list_downloads / browser_wait_for；文档之外只读的还有两枚本地
// AI 引擎（image_ocr / semantic_search）与 desktop_find（纯像素扫描，不改任何状态），
// 合计 15 枚只读。其余 27 个为变更型（destructiveHint）。
//
// 实现均为纯 Go：桌面走 golang.org/x/sys/windows 的 Win32 绑定 + kbinani/screenshot；
// 浏览器走 chromedp（常驻系统 Chrome）；视觉/perceive 走本地 AI 引擎（engine 包，
// 默认 BYOK 视觉模型兜底，cgo 构建且模型就绪时走本地 PP-OCRv4）。不再依赖任何外部执行文件。
var defs = []ToolDef{
	// ───────────────────────── 桌面工具（17） ─────────────────────────
	{
		Name:     "desktop_screen_size",
		Desc:     "获取屏幕分辨率（宽 × 高），无参数。",
		ReadOnly: true,
		Schema:   services.Schema(services.Obj()),
		Handler:  desktopScreenSize,
	},
	{
		Name:     "desktop_screenshot",
		Desc:     "全屏或区域截图，保存为 PNG（无损）；未传 path 时以 base64 内联返回。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"path", services.Str("保存路径（自动补 .png）；不传则返回 base64 内联数据"),
			"region", services.Obj(
				"x", services.Num("裁剪区域左上角 X 坐标（像素）"),
				"y", services.Num("裁剪区域左上角 Y 坐标（像素）"),
				"width", services.Num("裁剪区域宽度（像素）"),
				"height", services.Num("裁剪区域高度（像素）"),
			),
		)),
		Handler: desktopScreenshot,
	},
	{
		Name:     "desktop_windows_list",
		Desc:     "列出所有可见操作系统窗口（hwnd / 标题 / 位置），无参数。",
		ReadOnly: true,
		Schema:   services.Schema(services.Obj()),
		Handler:  desktopWindowsList,
	},
	{
		Name:     "desktop_window_activate",
		Desc:     "通过 hwnd 将窗口激活到前台（截图/点击/输入前必须先激活目标窗口）。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"hwnd", services.Num("来自 desktop_windows_list 的窗口句柄"),
		), "hwnd"),
		Handler: desktopWindowActivate,
	},
	{
		Name:     "desktop_window_screenshot",
		Desc:     "截取指定窗口保存为 PNG（通过 hwnd 或 title 定位，至少提供一个）；未传 path 时以 base64 返回。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"title", services.Str("窗口标题子串"),
			"hwnd", services.Num("来自 desktop_windows_list 的窗口句柄"),
			"path", services.Str("保存路径（自动补 .png）；不传则返回 base64 内联数据"),
		)),
		Handler: desktopWindowScreenshot,
	},
	{
		Name:     "desktop_window_move",
		Desc:     "移动窗口到指定屏幕坐标（保持大小与 Z 序并显示窗口）。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"hwnd", services.Num("来自 desktop_windows_list 的窗口句柄"),
			"x", services.Num("目标 X 屏幕坐标"),
			"y", services.Num("目标 Y 屏幕坐标"),
		), "hwnd", "x", "y"),
		Handler: desktopWindowMove,
	},
	{
		Name:     "desktop_window_resize",
		Desc:     "缩放窗口到指定 width × height（保持位置与 Z 序并显示窗口）。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"hwnd", services.Num("来自 desktop_windows_list 的窗口句柄"),
			"width", services.Num("新窗口宽度（像素，> 0）"),
			"height", services.Num("新窗口高度（像素，> 0）"),
		), "hwnd", "width", "height"),
		Handler: desktopWindowResize,
	},
	{
		Name:     "desktop_window_info",
		Desc:     "查询窗口详细信息：标题、可见性、最小化/最大化、窗口/客户区矩形、进程 ID/名与类名。只读。",
		ReadOnly: true,
		Schema: services.Schema(services.Obj(
			"hwnd", services.Num("来自 desktop_windows_list 的窗口句柄"),
		), "hwnd"),
		Handler: desktopWindowInfo,
	},
	{
		Name:     "desktop_vision",
		Desc:     "用你自己的视觉模型（BYOK，OpenAI 兼容或 Anthropic 原生）理解截图；未传 path 时先截全屏。需要 NUPHUS_MCP_VISION_API_KEY 与 NUPHUS_MCP_VISION_MODEL。",
		ReadOnly: true,
		Schema: services.Schema(services.Obj(
			"path", services.Str("图片文件路径（PNG）；不传则先截全屏"),
			"prompt", services.Str("给视觉模型的可选指令"),
		)),
		Handler: desktopVision,
	},
	{
		Name:     "desktop_perceive",
		Desc:     "对截图做 OCR 文本识别（引擎按「全局配置 → 图像与 OCR」选定：local=本地 PP-OCRv4，缺 BYOK 视觉兜底与桩；v6=本地 PP-OCRv6 那一本（三件套不在盘上就如实报错，不会改跑 v4）；windows=系统自带 OCR（零模型文件，仅 Windows，本机没有识别器时如实报错，不改用本地）；model=所选模型配置那一行的远程视觉模型，同样回带像素坐标；off=桩），返回 id/kind/text/rect/center/confidence 的 JSON 数组（kind 恒为 text）。远程档回不到可解析的 JSON 数组时报错并带回模型原文开头，不会静默返回空结果；空数组是「图上没文字」，仍算成功。未传 path 时先截全屏。",
		ReadOnly: true,
		Schema: services.Schema(services.Obj(
			"path", services.Str("图片文件路径（PNG/JPG/GIF）；不传则先截全屏"),
		)),
		Handler: desktopPerceive,
	},
	{
		Name:     "desktop_ocr",
		Desc:     "从图像识别文本块，返回每个文本块 text/rect/confidence；引擎按「全局配置 → 图像与 OCR」选定（local=本地 PP-OCRv4 → BYOK 视觉兜底 → 桩；v6=本地 PP-OCRv6 那一本，起不来就报错、不改跑 v4；windows=系统自带 OCR，仅 Windows，本机没有识别器时如实报错，不改用本地；model=所选模型配置那一行的远程视觉模型；off=桩），实际用了哪一只随结果里的 engine 字段报出。远程档回不到可解析的 JSON 数组时报错并带回模型原文开头，不会静默返回空结果；空数组是「图上没文字」，仍算成功。未传 path 时先截全屏。",
		ReadOnly: true,
		Schema: services.Schema(services.Obj(
			"path", services.Str("图片文件路径（PNG/JPG/GIF）；不传则先截全屏"),
		)),
		Handler: desktopOcr,
	},
	{
		Name:     "desktop_find",
		Desc:     "纯像素定位：mode=image 在画面里滑窗匹配一枚模板小图，mode=color 按逐通道容差扫描首个命中点。未传 image 时先截全屏。命中返回 x/y/w/h 与可直接点击的 center，未命中一律返回坐标 0 并说明原因。不读任何模型，本地 OCR 引擎缺席时仍可用。",
		ReadOnly: true,
		Schema: services.Schema(services.Obj(
			"mode", services.Str("image：模板匹配；color：颜色扫描"),
			"image", services.Str("被搜索的画面（PNG/JPG/GIF）；不传则先截全屏"),
			"template", services.Str("模板小图路径（mode=image 必填）；尺寸需与画面里那块的尺寸一致"),
			"color", services.Str("目标色 6 位十六进制，如 #ff0000（mode=color 必填）"),
			"delta", services.Str("逐通道容差，6 位十六进制分三段，如 203040 = dr=0x20 dg=0x30 db=0x40（优先于 tolerance）"),
			"tolerance", services.Num("三通道同值的标量容差 0~255（未给 delta 时用；两者都不给则为严格相等 0）"),
			"direction", services.Str("扫描走位：left_top（默认）/ right_top / left_bottom / right_bottom；图上有多处同色时决定命中哪一个"),
		), "mode"),
		Handler: desktopFind,
	},
	{
		Name:     "desktop_mouse",
		Desc:     "鼠标操作：click / double_click / hover / scroll / position / move 需要 (x, y)；position 为只读，返回当前光标位置。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"action", services.Str("鼠标动作：click / double_click / hover / scroll / position / move"),
			"x", services.Num("X 坐标（默认 0）"),
			"y", services.Num("Y 坐标（默认 0）"),
			"button", services.Str("click 的按键：left / right / middle"),
			"clicks", services.Num("点击次数（默认 1）"),
			"direction", services.Str("scroll 方向：up / down"),
			"amount", services.Num("scroll 滚动格数（默认 3）"),
		), "action"),
		Handler: desktopMouse,
	},
	{
		Name:     "desktop_mouse_drag",
		Desc:     "从起点坐标拖拽鼠标到终点坐标（验证码滑块、滑块验证等场景）。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"start_x", services.Num("起点 X 坐标"),
			"start_y", services.Num("起点 Y 坐标"),
			"end_x", services.Num("终点 X 坐标"),
			"end_y", services.Num("终点 Y 坐标"),
		), "start_x", "start_y", "end_x", "end_y"),
		Handler: desktopMouseDrag,
	},
	{
		Name:     "desktop_input",
		Desc:     "向窗口输入文本（自动 UTF-8 编码），可选附带后续按键；操作前需先 desktop_window_activate。普通文本直接输入，超过 500 字符走剪贴板。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"mode", services.Str("type：输入文本；hotkey：仅按键"),
			"hwnd", services.Num("目标窗口句柄（来自 desktop_windows_list）"),
			"text", services.Str("要输入的文本（mode=type 必填）"),
			"send", services.Str("输入后发送的按键：enter（默认）/ ctrl+enter / tab / none"),
			"keys", services.Arr("要按下的组合键（mode=hotkey 必填）", services.Str("按键名，如 ctrl / s")),
		), "mode", "hwnd"),
		Handler: desktopInput,
	},
	{
		Name:     "desktop_clipboard_clean",
		Desc:     "清空系统剪贴板（粘贴完敏感内容后必须调用，防止残留泄漏）。",
		ReadOnly: false,
		Schema:   services.Schema(services.Obj()),
		Handler: desktopClipboardClean,
	},
	{
		Name:     "desktop_clipboard_write",
		Desc:     "写入长文本（>500 字符）到剪贴板用于粘贴；粘贴后必须调用 desktop_clipboard_clean 清除残留。禁止用于密码/敏感数据。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"text", services.Str("要写入的文本"),
		), "text"),
		Handler: desktopClipboardWrite,
	},

	// ───────────────────────── 浏览器工具（23） ─────────────────────────
	{
		Name:     "browser_navigate",
		Desc:     "在浏览器中打开 URL。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"url", services.Str("要导航到的 URL"),
		), "url"),
		Handler: browserNavigate,
	},
	{
		Name:     "browser_snapshot",
		Desc:     "获取可见可交互元素的文本快照，输出 @N [role] \"name\" 格式，@N 可用于 browser_click/type。只读。",
		ReadOnly: true,
		Schema: services.Schema(services.Obj(
			"full", services.Bool("是否包含隐藏元素（默认 false）"),
			"selector", services.Str("限定快照范围的 CSS 选择器，只对该子树内元素编号"),
		)),
		Handler: browserSnapshot,
	},
	{
		Name:     "browser_exec",
		Desc:     "在页面内执行一段 JS 脚本并返回结果（纯 chromedp 下直接执行任意 JS，不再依赖 window.__nuphus 助手）。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"script", services.Str("要执行的 JavaScript 代码"),
		), "script"),
		Handler: browserExec,
	},
	{
		Name:     "browser_click",
		Desc:     "通过 CSS 选择器或快照引用 ID（@1 / @e0 / 'button'）点击元素（chromedp 默认即为可信 CDP 事件）。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"selector", services.Str("CSS 选择器或快照引用 ID（如 @1、@e0、'button'）"),
			"ref", services.Str("快照引用 ID；selector 的别名"),
			"trusted", services.Bool("派发真实可信 CDP 鼠标事件（产生用户激活），替代 JS 点击"),
			"button", services.Str("鼠标键：left / right / middle；右键和中键始终可信"),
			"snapshot", services.Bool("是否附带点击后页面快照（左键默认 true）"),
		)),
		Handler: browserClick,
	},
	{
		Name:     "browser_type",
		Desc:     "通过 CSS 选择器或快照引用 ID 向输入框输入文本。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"selector", services.Str("输入框的 CSS 选择器或快照引用 ID（如 @1、@e0）"),
			"ref", services.Str("快照引用 ID；selector 的别名"),
			"text", services.Str("要输入的文本"),
		), "text"),
		Handler: browserType,
	},
	{
		Name:     "browser_press",
		Desc:     "向当前聚焦的页面元素发送物理按键或组合键（isTrusted=true），用于终端/canvas 等原生按键通道。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"key", services.Str("命名键、单个字符或组合键，如 Enter / ArrowUp / Control+c / Shift+Tab"),
			"snapshot", services.Bool("是否附带按键后的页面快照（默认 false）"),
		), "key"),
		Handler: browserPress,
	},
	{
		Name:     "browser_scroll",
		Desc:     "按 N 像素向上/向下滚动页面。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"direction", services.Str("滚动方向：up / down"),
			"amount", services.Num("滚动像素数（默认 500）"),
		), "direction"),
		Handler: browserScroll,
	},
	{
		Name:     "browser_extract",
		Desc:     "提取当前页面可读文本（去除导航/广告）。只读。",
		ReadOnly: true,
		Schema: services.Schema(services.Obj(
			"max_chars", services.Num("最大提取字符数（默认 8000）"),
		)),
		Handler: browserExtract,
	},
	{
		Name:     "browser_screenshot",
		Desc:     "截取当前浏览器页面并保存为 PNG。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"path", services.Str("父目录已存在的 PNG 保存路径"),
		), "path"),
		Handler: browserScreenshot,
	},
	{
		Name:     "browser_close",
		Desc:     "关闭浏览器并释放资源，无参数。",
		ReadOnly: false,
		Schema:   services.Schema(services.Obj()),
		Handler: browserClose,
	},
	{
		Name:     "browser_evaluate",
		Desc:     "在当前页面执行任意 JavaScript。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"script", services.Str("JavaScript 代码"),
		), "script"),
		Handler: browserEvaluate,
	},
	{
		Name:     "browser_back",
		Desc:     "后退到浏览器历史上一页，无参数。",
		ReadOnly: false,
		Schema:   services.Schema(services.Obj()),
		Handler: browserBack,
	},
	{
		Name:     "browser_forward",
		Desc:     "前进到浏览器历史下一页，无参数。",
		ReadOnly: false,
		Schema:   services.Schema(services.Obj()),
		Handler: browserForward,
	},
	{
		Name:     "browser_wait_for",
		Desc:     "等待 CSS 选择器达到指定状态（最长 timeout_ms）。只读。",
		ReadOnly: true,
		Schema: services.Schema(services.Obj(
			"selector", services.Str("要等待的 CSS 选择器"),
			"timeout_ms", services.Num("最大等待毫秒数（默认 5000）"),
			"state", services.Str("目标状态：attached / visible / hidden（默认 attached）"),
		), "selector"),
		Handler: browserWaitFor,
	},
	{
		Name:     "browser_cookies_get",
		Desc:     "获取当前页面的全部 Cookie。只读。",
		ReadOnly: true,
		Schema:   services.Schema(services.Obj()),
		Handler: browserCookiesGet,
	},
	{
		Name:     "browser_cookies_set",
		Desc:     "为当前域名设置 Cookie。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"name", services.Str("Cookie 名称"),
			"value", services.Str("Cookie 值"),
			"domain", services.Str("Cookie 域名（默认当前域名）"),
			"path", services.Str("Cookie 路径"),
		), "name", "value"),
		Handler: browserCookiesSet,
	},
	{
		Name:     "browser_import_cookies",
		Desc:     "从用户 Chrome 配置导入 Cookie（需宿主环境注册 Cookie 数据源，纯 Go 实现下不可用，请用 browser_cookies_set）。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"domain", services.Str("可选域名过滤"),
		)),
		Handler: browserImportCookies,
	},
	{
		Name:     "browser_upload",
		Desc:     "向文件输入元素上传文件（文件必须真实存在）。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"selector", services.Str("文件输入的 CSS 选择器或 @N 引用"),
			"file_path", services.Str("要上传文件的绝对路径"),
		), "selector", "file_path"),
		Handler: browserUpload,
	},
	{
		Name:     "browser_drag_files",
		Desc:     "把一个或多个本地文件/目录上传到文件输入元素（纯 chromedp 退化为 SetUploadFiles 兜底；Drag&Drop 原生事件需 Chrome 原生支持）。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"selector", services.Str("放置目标的 CSS 选择器或快照引用"),
			"ref", services.Str("快照引用 ID；selector 的别名"),
			"file_paths", services.Arr("真实存在的本地文件或目录绝对路径", services.Str("文件或目录绝对路径")),
		), "file_paths"),
		Handler: browserDragFiles,
	},
	{
		Name:     "browser_list_downloads",
		Desc:     "列出浏览器下载目录中的文件。只读。",
		ReadOnly: true,
		Schema:   services.Schema(services.Obj()),
		Handler: browserListDownloads,
	},
	{
		Name:     "browser_new_tab",
		Desc:     "打开新的浏览器标签页。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"url", services.Str("新标签页要打开的 URL"),
		)),
		Handler: browserNewTab,
	},
	{
		Name:     "browser_list_tabs",
		Desc:     "列出所有打开的标签页（索引、URL、标题）。只读。",
		ReadOnly: true,
		Schema:   services.Schema(services.Obj()),
		Handler: browserListTabs,
	},
	{
		Name:     "browser_switch_tab",
		Desc:     "按索引切换标签页，并在可见 Chrome 窗口中真正置前。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"index", services.Num("来自 browser_list_tabs 的标签页索引"),
		), "index"),
		Handler: browserSwitchTab,
	},

	// ───────────────────────── 本地 AI 引擎（2） ─────────────────────────
	{
		Name:     "image_ocr",
		Desc:     "从图片识别文字，返回整段文本 text 与结构化文本块 blocks（text/rect/confidence）；未传 path 时先截全屏。引擎按「全局配置 → 图像与 OCR」选定：local（缺省）走本地 PP-OCRv4，缺席时自动回退 BYOK 视觉模型或桩；v6 走本地 PP-OCRv6 那一本（不在盘上就报错，不回退成 v4）；windows 走系统自带 OCR（仅 Windows，本机没有识别器时如实报错，不改用本地）；model 走所选模型配置那一行的远程视觉模型；off 走桩。实际用了哪一只随结果里的 engine 字段报出。远程档回不到可解析的 JSON 数组时报错并带回模型原文开头，不会静默返回空结果；空数组是「图上没文字」，仍算成功。",
		ReadOnly: true,
		Schema: services.Schema(services.Obj(
			"path", services.Str("图片文件路径（PNG/JPG/GIF）；不传则先截全屏"),
		)),
		Handler: imageOcr,
	},
	{
		Name:     "semantic_search",
		Desc:     "用语义向量（bge-small-zh）做语义检索：把 query 与候选文本做余弦相似度排序，返回最相关片段。两种用法二选一：① 传 scope（工作区内文件/目录路径），自动分块索引其中的文本文件；② 传 texts 数组（每项含 id 与 text），在给定片段内检索。limit 控制返回条数（默认 5）。依赖 bge 嵌入模型（.mowen/models 下的 bge-small-zh.onnx + vocab.txt）。",
		ReadOnly: true,
		Schema: services.Schema(services.Obj(
			"query", services.Str("要检索的查询文本"),
			"scope", services.Str("工作区内要检索的文件或目录路径（与 texts 二选一）"),
			"texts", services.Arr("内联候选文本数组，每项 {id, text}（与 scope 二选一）",
				services.Obj(
					"id", services.Str("片段标识（可选，缺省自动编号）"),
					"text", services.Str("候选文本片段"),
				)),
			"limit", services.Num("返回的最相似结果条数（默认 5，上限 50）"),
		), "query"),
		Handler: semanticSearch,
	},
}
