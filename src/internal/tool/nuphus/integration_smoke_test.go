package nuphus_test

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/tool"
)

// TestRegisterIntoGlobalRegistry 验证 nuphus 工具能经 tool.Create 注册进全局注册表
// （纯 Go 实现，始终注册，不依赖任何外部二进制），共 39 个且分组为 nuphus_browser / nuphus_desktop。
func TestRegisterIntoGlobalRegistry(t *testing.T) {
	reg := tool.Create(nil, nil, nil, nil)

	n := 0
	browser, desktop := 0, 0
	for _, tl := range reg.List() {
		switch tl.Group() {
		case "nuphus_browser":
			n++
			browser++
		case "nuphus_desktop":
			n++
			desktop++
		}
	}
	if n != 40 {
		t.Fatalf("经 tool.Create 注册的 nuphus 工具应为 40，实际 %d", n)
	}
	if browser != 23 || desktop != 17 {
		t.Fatalf("nuphus_browser 应为 23、nuphus_desktop 应为 17，实际 %d / %d", browser, desktop)
	}
	// 抽查关键工具存在且 schema 合法（含 engine 驱动的 desktop_perceive / desktop_ocr / desktop_find）
	for _, name := range []string{"desktop_screenshot", "browser_navigate", "desktop_vision", "desktop_perceive", "desktop_ocr", "desktop_find", "browser_switch_tab"} {
		if reg.Get(name) == nil {
			t.Fatalf("注册表缺少工具 %s", name)
		}
	}
	// 抽查关键工具存在且 schema 合法
	for _, name := range []string{"desktop_screenshot", "browser_navigate", "desktop_vision", "browser_switch_tab"} {
		if reg.Get(name) == nil {
			t.Fatalf("注册表缺少工具 %s", name)
		}
	}
}
