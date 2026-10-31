// Package uia 把 Windows UI Automation（UIA）作为一组 function-calling 工具暴露给模型：
// 读出一张窗口的控件树、按选择器命中元素、把焦点交给它、点它的中心。
//
// 与 nuphus 的 desktop_* 一族的边界：那一族看像素（截图 + 视觉/OCR + 坐标点击），
// 这一族看控件树（控件名 / 类名 / AutomationId / BoundingRectangle / IsOffscreen）。
// 两者共用同一个 hwnd（int，由 desktop_windows_list 给出），点击也共用同一条
// SetCursorPos + SendInput 物理通道。
//
// 仅 Windows 平台提供真实能力；其他平台编译通过、调用时返回 errUIAOnly，
// 让 Linux/macOS/CI 不需要任何额外构建标记。
//
// 源对照 C:\Users\alen\Desktop\demo\python\wxbot\internal\winapi\uia_windows.go：
// COM vtable 直调，零 cgo，仅 stdlib + golang.org/x/sys/windows。
package uia

import (
	"strconv"
	"strings"
)

// Rect UIA 元素的屏幕矩形，与 Win32 UiaRect 二进制兼容（4 个 int32，按行优先）。
//
// 字段名保留 Win32 习惯（Left/Top/Right/Bottom），不要顺手改成 X/Y/W/H——
// client_windows.go 里 `get_CurrentBoundingRectangle` 直接按位拷到这个结构上。
type Rect struct {
	Left, Top, Right, Bottom int32
}

// Center 矩形中心点的整数坐标；用作点击坐标。
func (r Rect) Center() (int, int) {
	return int(r.Left+r.Right) / 2, int(r.Top+r.Bottom) / 2
}

// Snap 一份脱离 UIA 工作线程仍然有效的元素快照。
//
// UIA 客户端的 arena 在每次 Do() 返回时把所有元素 Release，Element 指针在闭包外就是悬垂；
// 因此所有跨闭包可见的数据都必须在 Do 内拷成这一份标量/字符串快照。
//
// Path 形如 "0/3/1"，是 BFS 时按「父路径 + 子节点序号」拼出来的稳定可人读路径——
// 模型拿到 path 之后下一次再 find 同一棵树，可以用 automation_id 锚定它（path 在结构变更时会漂）。
type Snap struct {
	Depth        int    `json:"depth"`
	Path         string `json:"path"`
	Name         string `json:"name"`
	Class        string `json:"class"`
	ControlType  int    `json:"control_type_id"`
	TypeName     string `json:"control_type"`
	AutomationID string `json:"automation_id"`
	Rect         Rect   `json:"rect"`
	Offscreen    bool   `json:"offscreen"`
}

// Selector 一棵窗口子树里的元素命中条件；全空 = 不过滤（视为非法输入，handler 会拒）。
//
// ControlType 接受 UIAutomationClient.h 里的短名（"Button" / "Edit" / "Text" / "List" 等，
// 大小写不敏感），也接受整数 id 的字符串形式（"50000"）。
type Selector struct {
	ControlType  string
	NameEq       string
	NameHas      string
	ClassHas     string
	AutomationID string
}

// Empty 选择器是否全空。
func (s Selector) Empty() bool {
	return s.ControlType == "" && s.NameEq == "" && s.NameHas == "" &&
		s.ClassHas == "" && s.AutomationID == ""
}

// Match 判断一份快照是否命中选择器；空字段视为通配。
//
// NameHas / ClassHas / ControlType（短名那一路）都是大小写不敏感子串匹配——
// UIA 的 ClassName 在不同控件来源（Win32 / WinUI / WPF）大小写不一致，全等会漏；
// NameEq / AutomationID 是全等，因为模型显式选择「就是这个」时应当字字对得上。
func (s Selector) Match(x Snap) bool {
	if s.ControlType != "" && !matchControlType(s.ControlType, x.ControlType, x.TypeName) {
		return false
	}
	if s.NameEq != "" && x.Name != s.NameEq {
		return false
	}
	if s.NameHas != "" && !strings.Contains(strings.ToLower(x.Name), strings.ToLower(s.NameHas)) {
		return false
	}
	if s.ClassHas != "" && !strings.Contains(strings.ToLower(x.Class), strings.ToLower(s.ClassHas)) {
		return false
	}
	if s.AutomationID != "" && x.AutomationID != s.AutomationID {
		return false
	}
	return true
}

// matchControlType 既认短名也认数字 id；短名走大小写不敏感子串。
func matchControlType(want string, id int, name string) bool {
	if n, err := strconv.Atoi(want); err == nil {
		return n == id
	}
	return strings.EqualFold(name, want) || strings.Contains(strings.ToLower(name), strings.ToLower(want))
}

// controlTypeName UIA 控件类型 id → 短名（与源对照 wxbot/types.go 的 ControlTypeName 一致）。
//
// 不全枚举：UIAutomationClient.h 里有 30+ 个 UIA_ControlTypeIds，这里覆盖在控件树里
// 出现频率高的 22 枚；其它 id 一律回 "Control"，让模型至少能按名字模式匹配到那一大族。
func controlTypeName(id int) string {
	switch id {
	case 50000:
		return "Button"
	case 50001:
		return "Calendar"
	case 50002:
		return "CheckBox"
	case 50003:
		return "ComboBox"
	case 50004:
		return "Edit"
	case 50005:
		return "Hyperlink"
	case 50006:
		return "Image"
	case 50007:
		return "ListItem"
	case 50008:
		return "List"
	case 50009:
		return "Menu"
	case 50010:
		return "MenuBar"
	case 50011:
		return "MenuItem"
	case 50012:
		return "ProgressBar"
	case 50013:
		return "RadioButton"
	case 50014:
		return "ScrollBar"
	case 50015:
		return "Slider"
	case 50016:
		return "Spinner"
	case 50017:
		return "StatusBar"
	case 50018:
		return "Tab"
	case 50019:
		return "TabItem"
	case 50020:
		return "Text"
	case 50021:
		return "ToolBar"
	case 50022:
		return "ToolTip"
	case 50023:
		return "Tree"
	case 50024:
		return "TreeItem"
	case 50025:
		return "Custom"
	case 50026:
		return "Group"
	case 50027:
		return "Thumb"
	case 50028:
		return "DataGrid"
	case 50029:
		return "DataItem"
	case 50030:
		return "Document"
	case 50031:
		return "SplitButton"
	case 50032:
		return "Window"
	case 50033:
		return "Pane"
	case 50034:
		return "Header"
	case 50035:
		return "HeaderItem"
	case 50036:
		return "Table"
	case 50037:
		return "TitleBar"
	case 50038:
		return "Separator"
	}
	return "Control"
}
