package uia

import (
	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// ToolDef 一条 uia 工具的静态元数据；与 nuphus.ToolDef 同形。
//
// 字段与 services.Tool 一一对应：名字、模型可见描述、是否只读（决定 ask/plan 模式下
// 是否可见）、OpenAI function-calling 风格的参数 schema，以及实际执行的 Handler。
type ToolDef struct {
	Name     string
	Desc     string
	ReadOnly bool
	Schema   jsonx.Object
	Handler  ToolHandler
}

// ToolHandler 工具实际执行体：由模型传入的参数 + 工具上下文，返回给模型的文本。
type ToolHandler func(args jsonx.Object, ctx *services.ToolContext) (string, error)

// defs 6 枚工具——4 读（dump/find/info/wait_for）+ 2 写（set_focus/click_element）。
//
// 每枚都按 (hwnd | title) 二选一定位一张窗口：优先认 hwnd（来自 desktop_windows_list，精确），
// hwnd 缺席时走 title 子串匹配（内部调 nuphus.FindWindow，与 desktop_window_screenshot 同源，
// 不再新长一条 EnumWindows 链）。两者都空才报错。这样模型既可以「列窗口 → 拿 hwnd → 操作」，
// 也可以「直接说 title 一步到位」，两条路径共用一份可见窗口口径。
//
// 选择器（control_type / name_eq / name_has / class_has / automation_id）在 4 枚非 dump 工具里同形：
// 命中规则唯一出处是 types.go 的 Selector.Match，避免「find 命中了 click 没命中」这种最难复现的偏差。
var defs = []ToolDef{
	{
		Name:     "uia_dump_tree",
		Desc:     "抓一张窗口的 UIA 控件树，输出 BFS 扁平数组（每项含 depth/path/name/class/control_type/control_type_id/automation_id/x/y/width/height/center_x/center_y/offscreen）。窗口用 hwnd 或 title 二选一：hwnd 来自 desktop_windows_list；title 走子串匹配（区分大小写 UTF-8）。max_depth 默认 14（上限 30），max_nodes 默认 8000（上限 50000）；只读。raw=true 走原始视图（更全但噪声多），默认走控件视图（剔除布局噪声）。",
		ReadOnly: true,
		Schema: services.Schema(services.Obj(
			"hwnd",      services.Num("窗口句柄（整数），来自 desktop_windows_list；与 title 二选一，优先按 hwnd"),
			"title",     services.Str("窗口标题子串（区分大小写）。hwnd 缺席时生效，走与 desktop_window_screenshot 同一条枚举链"),
			"raw",       services.Bool("true = 原始视图，默认 false = 控件视图"),
			"max_depth", services.Num("遍历的最大深度（默认 14，上限 30）"),
			"max_nodes", services.Num("最多采集多少个节点（默认 8000，上限 50000）"),
		)),
		Handler: uiaDumpTree,
	},
	{
		Name:     "uia_find_elements",
		Desc:     "在指定窗口的 UIA 子树里按选择器（control_type / name_eq / name_has / class_has / automation_id）BFS 命中所有元素，返回数组。窗口用 hwnd 或 title 二选一。至少给一条命中条件，否则拒。limit 默认 200。只读。",
		ReadOnly: true,
		Schema: services.Schema(services.Obj(
			"hwnd",          services.Num("窗口句柄；与 title 二选一"),
			"title",         services.Str("窗口标题子串（区分大小写）"),
			"raw",           services.Bool("true = 原始视图，默认 false = 控件视图"),
			"control_type",  services.Str("控件类型短名（Button/Edit/Text/List/Pane/Window/...）或 UIAutomationClient.h 的整数值字符串"),
			"name_eq",       services.Str("元素的 Name 全等匹配"),
			"name_has",      services.Str("元素的 Name 子串匹配（大小写不敏感）"),
			"class_has",     services.Str("元素的 ClassName 子串匹配（大小写不敏感）"),
			"automation_id", services.Str("元素的 AutomationId 全等匹配"),
			"max_depth",     services.Num("遍历的最大深度（默认 14）"),
			"max_nodes",     services.Num("遍历的最大节点数（默认 8000）"),
			"limit",         services.Num("最多返回多少条命中（默认 200）"),
		)),
		Handler: uiaFindElements,
	},
	{
		Name:     "uia_element_info",
		Desc:     "按选择器只取第一个命中的 UIA 元素快照（含 rect/center/offscreen），用于「先看一眼这个钮长在哪、是否可见」。未命中返回 found=false 不报错；选择器仍要至少给一条命中条件。窗口用 hwnd 或 title 二选一。只读。",
		ReadOnly: true,
		Schema: services.Schema(services.Obj(
			"hwnd",          services.Num("窗口句柄；与 title 二选一"),
			"title",         services.Str("窗口标题子串（区分大小写）"),
			"raw",           services.Bool("原始视图开关"),
			"control_type",  services.Str("控件类型"),
			"name_eq",       services.Str("Name 全等"),
			"name_has",      services.Str("Name 子串"),
			"class_has",     services.Str("ClassName 子串"),
			"automation_id", services.Str("AutomationId 全等"),
			"max_depth",     services.Num("深度上限"),
			"max_nodes",     services.Num("节点上限"),
		)),
		Handler: uiaElementInfo,
	},
	{
		Name:     "uia_set_focus",
		Desc:     "把 UIA 焦点交给选择器命中的第一个元素（IUIAutomationElement::SetFocus）。用于：接下来 desktop_input 的键盘事件要落到这枚控件，但当前焦点在错的地方。注意 SetFocus 只切元素焦点、不把窗口拉到前台——配合 desktop_input 时先 desktop_window_activate 再 uia_set_focus。不改鼠标、不改窗口。窗口用 hwnd 或 title 二选一。未命中返回 focused=false。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"hwnd",          services.Num("窗口句柄；与 title 二选一"),
			"title",         services.Str("窗口标题子串（区分大小写）"),
			"raw",           services.Bool("原始视图开关"),
			"control_type",  services.Str("控件类型"),
			"name_eq",       services.Str("Name 全等"),
			"name_has",      services.Str("Name 子串"),
			"class_has",     services.Str("ClassName 子串"),
			"automation_id", services.Str("AutomationId 全等"),
			"max_depth",     services.Num("深度上限"),
			"max_nodes",     services.Num("节点上限"),
		)),
		Handler: uiaSetFocus,
	},
	{
		Name:     "uia_click_element",
		Desc:     "按选择器找到第一个 UIA 元素，把它的 BoundingRectangle 中心作为坐标，走物理通道（SetCursorPos + SendInput）点下去。button 可选 left（默认）/right/middle，double=true 走双击。窗口用 hwnd 或 title 二选一。元素 offscreen 或矩形宽高为 0 时报错；未命中返回 clicked=false。坐标由本工具自己算，模型不用先读 rect 再调 desktop_mouse。",
		ReadOnly: false,
		Schema: services.Schema(services.Obj(
			"hwnd",          services.Num("窗口句柄；与 title 二选一"),
			"title",         services.Str("窗口标题子串（区分大小写）"),
			"raw",           services.Bool("原始视图开关"),
			"control_type",  services.Str("控件类型"),
			"name_eq",       services.Str("Name 全等"),
			"name_has",      services.Str("Name 子串"),
			"class_has",     services.Str("ClassName 子串"),
			"automation_id", services.Str("AutomationId 全等"),
			"button",        services.Str("left / right / middle，默认 left"),
			"double",        services.Bool("true = 双击，默认 false"),
			"max_depth",     services.Num("深度上限"),
			"max_nodes",     services.Num("节点上限"),
		)),
		Handler: uiaClickElement,
	},
	{
		Name:     "uia_wait_for",
		Desc:     "在同一张窗口上轮询 bfsWalk + 同一条 Selector.Match，直到选择器命中的元素出现（state=appear，默认）或消失（state=disappear）。用于「点了保存 → 等成功提示出现 → 再点关闭」这种异步过渡，别让模型自己反复 dump 整棵树判。timeout_ms 默认 5000（上限 30000），poll_ms 默认 250（下限 50、上限 2000），越界回退默认；命中/超时都不报错，靠返回体里 matched 判。会话被取消时提前退出、matched=false、reason=已取消。窗口用 hwnd 或 title 二选一。只读。",
		ReadOnly: true,
		Schema: services.Schema(services.Obj(
			"hwnd",          services.Num("窗口句柄；与 title 二选一"),
			"title",         services.Str("窗口标题子串（区分大小写）"),
			"raw",           services.Bool("原始视图开关"),
			"state",         services.Str("appear（默认）= 等命中；disappear = 等不再命中"),
			"control_type",  services.Str("控件类型"),
			"name_eq",       services.Str("Name 全等"),
			"name_has",      services.Str("Name 子串"),
			"class_has",     services.Str("ClassName 子串"),
			"automation_id", services.Str("AutomationId 全等"),
			"timeout_ms",    services.Num("轮询总预算（毫秒，默认 5000，上限 30000）"),
			"poll_ms",       services.Num("两次轮询之间的间隔（毫秒，默认 250，允许区间 [50,2000]）"),
			"max_depth",     services.Num("深度上限"),
			"max_nodes",     services.Num("节点上限"),
		)),
		Handler: uiaWaitFor,
	},
}
