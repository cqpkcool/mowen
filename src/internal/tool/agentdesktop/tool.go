// Package agentdesktop 把 agent-desktop 的桌面自动化能力（无障碍树 observe → act → verify
// 循环）以一个分派工具暴露给模型：agent_desktop，按 action 字段选择具体能力。
//
// 传输层走 cgo FFI（agent_desktop_ffi.dll），由 loader_windows.go 在运行时动态加载，
// 不依赖链接期 DLL 存在。与 mowen 既有的 uia_*（Windows UIA 控件树）能力重叠，随 agent-desktop
// 接入将逐步替代 uia_* 成为跨平台主路径；当前仅 Windows 启用（见 loader_other.go）。
package agentdesktop

import (
	"fmt"
	"strings"
	"time"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

const toolName = "agent_desktop"

// AgentDesktopTool 单个分派工具：把 agent-desktop 的 observe/act/system 能力收进一个 action 字段。
type AgentDesktopTool struct {
	*services.BaseTool
}

// NewAgentDesktopTool 构造（描述里把可用的 action 枚举写清楚，便于模型直接选用）。
func NewAgentDesktopTool() *AgentDesktopTool {
	desc := "操作桌面应用的「计算机使用」工具：通过操作系统无障碍树读取并操控任意 GUI 程序，" +
		"走 observe → act → verify 循环（截图无像素匹配）。用 action 字段选择能力：\n" +
		"- version / status：查看 agent-desktop 版本与权限/健康状态；\n" +
		"- snapshot：对当前（或指定 app 的）聚焦窗口拍摄可操作元素快照，返回带 ref（@<snapshot_id>:eN）的 JSON 树；\n" +
		"- act：对 snapshot 得到的 ref 执行动作（op=click/type/set_value/toggle/scroll/press/drag/...），再 snapshot 校验；\n" +
		"- clipboard_get / clipboard_set / clipboard_clear：读写剪贴板；\n" +
		"- list_apps / launch / close_app：应用清单、启动、关闭；\n" +
		"- list_displays：显示器清单；\n" +
		"- wait：等待元素/窗口/文本出现或暂停；\n" +
		"- screenshot：保存当前屏幕截图到工作区文件；\n" +
		"- list_notifications / dismiss_notification / dismiss_all_notifications：通知清单与清除。\n" +
		"refs 属于其所属快照：UI 一旦变化需重新 snapshot 取新 ref。动作默认 headless（语义化、不抢焦点），" +
		"仅当确实需要物理输入时把 headed 置真。仅 Windows 支持。"
	return &AgentDesktopTool{
		BaseTool: services.NewBaseTool(toolName, desc, false, "agent_desktop",
			services.Schema(services.Obj(
				"action", services.Str("能力名：version | status | snapshot | act | clipboard_get | clipboard_set | clipboard_clear | list_apps | launch | close_app | list_displays | wait | screenshot | list_notifications | dismiss_notification | dismiss_all_notifications"),
				"app", services.Str("snapshot 目标应用名（如 Finder / 微信）；省略则对当前聚焦窗口快照"),
				"surface", services.Num("snapshot 目标面：0=窗口(默认) 1=聚焦 2=菜单 3=菜单栏 4=表单弹层 6=警告 7=桌面 8=任务栏 17=开始菜单 18=操作中心"),
				"max_depth", services.Num("snapshot 最大深度，0=整棵树"),
				"interactive_only", services.Bool("snapshot 只返回可交互元素（默认 true）"),
				"compact", services.Bool("snapshot 紧凑输出（默认 false）"),
				"ref_id", services.Str("act 的目标 ref，形如 @s8f3k2p9:e5（来自 snapshot）"),
				"op", services.Str("act 动作：click | double_click | right_click | type | set_value | set_focus | toggle | check | uncheck | select | expand | collapse | scroll | hover | press | drag | clear 等"),
				"text", services.Str("act 的文本：type/set_value 的填入内容，press 的按键名"),
				"modifiers", services.Arr("act 的修饰键数组：ctrl | alt | shift | meta", services.Str("ctrl|alt|shift|meta")),
				"scroll_direction", services.Num("act=scroll 方向：0=上 1=下 2=左 3=右"),
				"scroll_amount", services.Num("act=scroll 滚动量（像素）"),
				"drag_from_x", services.Float("act=drag 起点 x"),
				"drag_from_y", services.Float("act=drag 起点 y"),
				"drag_to_x", services.Float("act=drag 终点 x"),
				"drag_to_y", services.Float("act=drag 终点 y"),
				"drag_ms", services.Num("act=drag 时长毫秒，0=瞬时"),
				"headed", services.Bool("act 允许物理输入（移动光标/抢焦点），默认 false=headless"),
				"id", services.Str("launch/close_app 的目标（bundle id 或可执行路径）"),
				"timeout_ms", services.Num("launch 等待窗口的超时毫秒；wait 的超时毫秒"),
				"force", services.Bool("close_app 强制终止"),
				"app_filter", services.Str("notifications 按应用过滤"),
				"limit", services.Num("list_notifications 返回上限（0=不限制）"),
				"index", services.Num("dismiss_notification 的通知序号"),
				"expected_app", services.Str("dismiss_notification 期望应用名（指纹校验）"),
				"expected_title", services.Str("dismiss_notification 期望标题（指纹校验）"),
				"screenshot_kind", services.Num("screenshot 类型：0=屏幕(默认) 2=全屏"),
				"screen_index", services.Num("screenshot 屏幕序号（kind=0 时有效）"),
				"out_path", services.Str("screenshot 输出相对路径（落在工作目录内，省略则自动命名）"),
				"wait_mode", services.Str("wait 模式：element | window | text | pause"),
				"wait_element", services.Str("wait_mode=element 的目标 ref"),
				"wait_window", services.Str("wait_mode=window 的目标窗口标题"),
				"wait_text", services.Str("wait_mode=text 的目标文本"),
				"wait_pause_ms", services.Num("wait_mode=pause 的暂停毫秒"),
			), "action")),
	}
}

// Execute 分派到具体能力。
func (t *AgentDesktopTool) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	action := strings.TrimSpace(args.Str("action"))
	if action == "" {
		return "", fmt.Errorf("action 不能为空")
	}
	if !ffiReady() {
		return "", fmt.Errorf("agent_desktop 不可用：需要 Windows 平台且同目录存在 agent_desktop_ffi.dll（随包内嵌固定版本）。非 Windows 平台不支持")
	}

	adapter, err := ffiAdapterCreate(ctx.SessionID())
	if err != nil {
		return "", err
	}
	defer ffiAdapterDestroy(adapter)

	switch action {
	case "version":
		return ffiVersion()
	case "status":
		return ffiStatus(adapter)
	case "snapshot":
		app := args.Str("app")
		surface := int32(args.IntOr("surface", 0))
		maxDepth := uint8(args.IntOr("max_depth", 0))
		interactive := args.BoolOr("interactive_only", true)
		compact := args.BoolOr("compact", false)
		return ffiSnapshot(adapter, app, surface, maxDepth, interactive, compact)
	case "act":
		refID := strings.TrimSpace(args.Str("ref_id"))
		op := strings.TrimSpace(args.Str("op"))
		if refID == "" || op == "" {
			return "", fmt.Errorf("act 需要 ref_id 与 op")
		}
		text := args.Str("text")
		var mods []string
		if arr := args.Arr("modifiers"); arr != nil {
			for i := 0; i < arr.Size(); i++ {
				if m := strings.TrimSpace(arr.Str(i)); m != "" {
					mods = append(mods, m)
				}
			}
		}
		policy := int32(0)
		if args.BoolOr("headed", false) {
			policy = 2
		}
		return ffiAct(adapter, refID, op, text, mods,
			int32(args.IntOr("scroll_direction", 0)),
			uint32(args.IntOr("scroll_amount", 0)),
			args.Float("drag_from_x"), args.Float("drag_from_y"),
			args.Float("drag_to_x"), args.Float("drag_to_y"),
			uint64(args.IntOr("drag_ms", 0)),
			policy)
	case "clipboard_get":
		return ffiClipboardGet(adapter)
	case "clipboard_set":
		return "", ffiClipboardSet(adapter, args.Str("text"))
	case "clipboard_clear":
		return "", ffiClipboardClear(adapter)
	case "list_apps":
		return ffiListApps(adapter)
	case "launch":
		id := strings.TrimSpace(args.Str("id"))
		if id == "" {
			return "", fmt.Errorf("launch 需要 id")
		}
		if err := ffiLaunch(adapter, id, uint64(args.IntOr("timeout_ms", 5000))); err != nil {
			return "", err
		}
		return `{"ok":true}`, nil
	case "close_app":
		id := strings.TrimSpace(args.Str("id"))
		if id == "" {
			return "", fmt.Errorf("close_app 需要 id")
		}
		if err := ffiCloseApp(adapter, id, args.BoolOr("force", false)); err != nil {
			return "", err
		}
		return `{"ok":true}`, nil
	case "list_displays":
		return ffiListDisplays(adapter)
	case "wait":
		mode := strings.TrimSpace(args.Str("wait_mode"))
		var m int32
		switch mode {
		case "element":
			m = 1
		case "window":
			m = 2
		case "text":
			m = 3
		default:
			m = 0 // pause
		}
		return ffiWait(adapter, m,
			args.Str("wait_element"), args.Str("wait_window"), args.Str("wait_text"),
			uint64(args.IntOr("wait_pause_ms", 0)),
			uint64(args.IntOr("timeout_ms", 30000)),
			args.Str("app_filter"))
	case "screenshot":
		kind := int32(args.IntOr("screenshot_kind", 0))
		idx := uint64(args.IntOr("screen_index", 0))
		outPath := strings.TrimSpace(args.Str("out_path"))
		if outPath == "" {
			outPath = fmt.Sprintf("agent_desktop_screenshot_%d.png", time.Now().UnixNano())
		}
		resolved, err := ctx.ResolveForWrite(outPath)
		if err != nil {
			return "", fmt.Errorf("截图输出路径非法: %w", err)
		}
		return ffiScreenshot(adapter, kind, idx, resolved)
	case "list_notifications":
		return ffiListNotifications(adapter, args.Str("app_filter"), uint32(args.IntOr("limit", 0)))
	case "dismiss_notification":
		index := uint32(args.IntOr("index", 0))
		if err := ffiDismissNotification(adapter, index, args.Str("app_filter"), args.Str("expected_app"), args.Str("expected_title")); err != nil {
			return "", err
		}
		return `{"ok":true}`, nil
	case "dismiss_all_notifications":
		return ffiDismissAllNotifications(adapter, args.Str("app_filter"))
	default:
		return "", fmt.Errorf("未知 action: %s", action)
	}
}

// Register 把 agent_desktop 工具注册进给定注册表（带可用性门控）。
func Register(reg services.ToolRegistry) {
	if IsAvailable() {
		reg.Register(NewAgentDesktopTool())
	}
}

// IsAvailable 当前平台/环境是否可注册该工具（Windows 且 DLL 可用）。
func IsAvailable() bool {
	return ffiReady()
}
