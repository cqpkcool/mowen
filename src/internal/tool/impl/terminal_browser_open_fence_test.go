package impl

import (
	"os"
	"strings"
	"testing"
)

// TestFence_BrowserOpenReuseIsWiredOnBothPlatforms 防回退：
// 幂等钩子必须同时挂在 Windows / Linux 两个 Execute 上——只挂一个平台，
// 现场那条 51job 流水线在另一平台上又会重复开标签。
func TestFence_BrowserOpenReuseIsWiredOnBothPlatforms(t *testing.T) {
	b, err := os.ReadFile("terminal_tools.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	if n := strings.Count(src, "withBrowserOpenReuse(cmd, ctx,"); n != 2 {
		t.Fatalf("两个平台的 Execute 都应挂幂等钩子，实际 %d 处", n)
	}
	hook, err := os.ReadFile("terminal_browser_open.go")
	if err != nil {
		t.Fatal(err)
	}
	h := string(hook)
	for _, needle := range []string{
		"func parseBrowserOpen(",
		"func decideBrowserOpen(",
		"func cleanupBlankTabs(",
		"MOWEN_BROWSER_OPEN_REUSE",
		"get url",
		"tab list --json",
	} {
		if !strings.Contains(h, needle) {
			t.Fatalf("幂等实现缺关键针脚 %q", needle)
		}
	}
}
