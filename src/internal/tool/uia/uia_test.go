package uia

import (
	"regexp"
	"testing"

	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// 这一族对跨平台编译的硬承诺：defs 表 + 工厂装配 + 选择器逻辑在 Linux/macOS 上也得成立。
// 真机 UIA 调用要 Windows + 桌面会话，归 scratch/ 下的探针管（与本仓 e2e 那条「跑过的就是仓库里的代码」一致）。

// TestUIAFactoryShape 钉工厂出口的形状：6 条 defs、名字全过正则、4 读 2 写、Group 一致。
//
// 名字正则是注册表的硬契约（^[a-zA-Z0-9_-]+$），错一位整族被注册器拒，前端工具页看不到；
// 只读那 4 枚是 ask/plan 模式能看到的全部——挂错边的后果是「模型根本拿不到这枚工具」。
// 这两条都只判装配层，所以放在跨平台用例里跑（与 nuphus 的 groupOf 同形）。
func TestUIAFactoryShape(t *testing.T) {
	if Count() != 6 {
		t.Fatalf("defs 应有 6 条，得到 %d", Count())
	}
	tools := Tools()
	if len(tools) != 6 {
		t.Fatalf("Tools() 长度应与 Count() 一致，得 %d", len(tools))
	}
	nameRe := regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
	byName := map[string]services.Tool{}
	var readOnly int
	for _, tl := range tools {
		if !nameRe.MatchString(tl.Name()) {
			t.Errorf("工具名不匹配注册表硬契约 ^[a-zA-Z0-9_-]+$：%q", tl.Name())
		}
		if tl.Group() != "uia" {
			t.Errorf("工具 %s 的 Group 应为 uia，得到 %q", tl.Name(), tl.Group())
		}
		if tl.ReadOnly() {
			readOnly++
		}
		byName[tl.Name()] = tl
	}
	if readOnly != 4 {
		t.Errorf("只读工具应恰为 4 枚（dump/find/info/wait_for），得 %d", readOnly)
	}
	for _, n := range []string{"uia_dump_tree", "uia_find_elements", "uia_element_info", "uia_set_focus", "uia_click_element", "uia_wait_for"} {
		if _, ok := byName[n]; !ok {
			t.Errorf("工具 %s 缺席（前端工具页将看不到整族）", n)
		}
	}
	if byName["uia_set_focus"].ReadOnly() {
		t.Error("uia_set_focus 会改焦点，不该在只读清单里")
	}
	if byName["uia_click_element"].ReadOnly() {
		t.Error("uia_click_element 走物理点击，不该在只读清单里")
	}
	if !byName["uia_wait_for"].ReadOnly() {
		t.Error("uia_wait_for 只轮询不改任何东西，必须在只读清单里（否则 ask/plan 模式拿不到）")
	}
}

// TestLocatorArgsShape 钉 5 枚工具的定位入参契约：schema 里必须同时挂 hwnd 与 title 两枚属性，
// 且 required 列表为空——「二选一」这条只能由 handler 在运行时判，走 schema 强制任一条都会让另一条
// 路径变成非法调用（模型只能记两种调用形状）。这条与 desktop_window_screenshot 的形状同源。
func TestLocatorArgsShape(t *testing.T) {
	for _, tl := range Tools() {
		p := tl.Parameters().Obj("properties")
		if p == nil {
			t.Fatalf("工具 %s 的 schema 没有 properties 这一层", tl.Name())
		}
		if !p.Has("hwnd") {
			t.Errorf("工具 %s 的 schema 缺 hwnd 属性", tl.Name())
		}
		if !p.Has("title") {
			t.Errorf("工具 %s 的 schema 缺 title 属性（模型只能靠列窗口拿 hwnd，多一次 round-trip）", tl.Name())
		}
		// required 必须是空数组：走 schema 硬约束会让 hwnd/title 里另一条变成非法调用。
		if r := tl.Parameters().Arr("required"); r.Size() != 0 {
			t.Errorf("工具 %s 的 required 应为空数组（hwnd/title 二选一运行时判），得长度 %d", tl.Name(), r.Size())
		}
	}
}

// TestSelectorMatchCases 钉选择器命中规则的 6 类输入；这条规则是「find 与 click 必须看同一棵视图」
// 那条硬约束的承载点（见 findFirst 注释）。
func TestSelectorMatchCases(t *testing.T) {
	snap := Snap{
		Name:         "发送(S)",
		Class:        "Chrome_RenderWidgetHostHWND",
		ControlType:  50000,
		TypeName:     "Button",
		AutomationID: "send_btn",
	}
	if (Selector{}).Empty() == false {
		t.Fatal("空 Selector.Empty() 必须为 true，否则非法输入闸门失效")
	}
	cases := []struct {
		name string
		sel  Selector
		want bool
	}{
		{"名字全等命中", Selector{NameEq: "发送(S)"}, true},
		{"名字全等不命中", Selector{NameEq: "发送"}, false},
		{"名字子串大小写不敏感", Selector{NameHas: "发送"}, true},
		{"类名子串", Selector{ClassHas: "renderwidget"}, true},
		{"控件类型短名（大小写不敏感）", Selector{ControlType: "button"}, true},
		{"控件类型数字 id", Selector{ControlType: "50000"}, true},
		{"控件类型错配", Selector{ControlType: "Edit"}, false},
		{"AutomationId 全等", Selector{AutomationID: "send_btn"}, true},
		{"多条件全过", Selector{ControlType: "Button", NameHas: "发送", ClassHas: "chrome"}, true},
		{"多条件其中一条不过", Selector{ControlType: "Button", NameHas: "撤回"}, false},
	}
	for _, c := range cases {
		if got := c.sel.Match(snap); got != c.want {
			t.Errorf("%s：期望 %v 得到 %v（选择器 %+v）", c.name, c.want, got, c.sel)
		}
	}
}

// TestControlTypeNameCoverage 钉那 22 枚短名映射：UIA 控件树里读出来 control_type_id 与 TypeName
// 必须同源。模型按短名筛时走的是这条映射的拼写，错了它要写两次才能摸到。
func TestControlTypeNameCoverage(t *testing.T) {
	for id, want := range map[int]string{
		50000: "Button",
		50002: "CheckBox",
		50003: "ComboBox",
		50004: "Edit",
		50006: "Image",
		50007: "ListItem",
		50008: "List",
		50019: "TabItem",
		50020: "Text",
		50025: "Custom",
		50026: "Group",
		50030: "Document",
		50032: "Window",
		50033: "Pane",
		50037: "TitleBar",
	} {
		if got := controlTypeName(id); got != want {
			t.Errorf("controlTypeName(%d) 期望 %q，得 %q", id, want, got)
		}
	}
	if got := controlTypeName(999999); got != "Control" {
		t.Errorf("未知 id 应回 Control 兜底，得 %q", got)
	}
}

// 注意：跨平台的「调用短路」承诺在 handlers_other_test.go 里钉（带 !windows 标记）；
// 这条用例在 Windows 上引用不到 errUIAOnly，所以放在 Windows 这一侧的测试里只做装配/选择器/映射。
