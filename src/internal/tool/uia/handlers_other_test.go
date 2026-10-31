//go:build !windows

package uia

import (
	"strings"
	"testing"
)

// TestNonWindowsHandlersReturnError 仅在非 Windows 平台跑：handler 一律短路到 errUIAOnly。
//
// 这条用例是「跨平台注册、非 Windows 调用必错」那一条承诺的判据——注册不报错但调用返回成功
// 是最坏形状（模型看到 clicked=true 实际什么都没发生，下一次 Windows 会话里才发现整族没在跑）。
// 判据用 substring 而不是相等，避免与 nuphus 那边的同类错误文案改动联动。
func TestNonWindowsHandlersReturnError(t *testing.T) {
	if !strings.Contains(errUIAOnly.Error(), "Windows") {
		t.Errorf("errUIAOnly 应点名 Windows 平台，得到 %q", errUIAOnly.Error())
	}
	cases := map[string]func() (string, error){
		"uia_dump_tree":     func() (string, error) { return uiaDumpTree(nil, nil) },
		"uia_find_elements": func() (string, error) { return uiaFindElements(nil, nil) },
		"uia_element_info":  func() (string, error) { return uiaElementInfo(nil, nil) },
		"uia_set_focus":     func() (string, error) { return uiaSetFocus(nil, nil) },
		"uia_click_element": func() (string, error) { return uiaClickElement(nil, nil) },
		"uia_wait_for":      func() (string, error) { return uiaWaitFor(nil, nil) },
	}
	for name, fn := range cases {
		out, err := fn()
		if err == nil {
			t.Errorf("%s 在非 Windows 平台不该返回 nil 错误（output=%q）", name, out)
			continue
		}
		if !strings.Contains(err.Error(), "Windows") {
			t.Errorf("%s 错误应点名 Windows，得到 %q", name, err.Error())
		}
		if out != "" {
			t.Errorf("%s 短路时不应有输出，得到 %q", name, out)
		}
	}
}
