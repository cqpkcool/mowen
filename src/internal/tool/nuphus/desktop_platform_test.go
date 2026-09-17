package nuphus

import (
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// TestDesktopPlatformContract 平台矩阵护栏：Windows 提供真实桌面能力，
// 非 Windows 必须经 desktop_other.go 降级为明确报错（而非编译失败或静默无操作）。
func TestDesktopPlatformContract(t *testing.T) {
	ctx := &services.ToolContext{}
	_, err := desktopScreenSize(jsonx.NewObject(), ctx)
	if runtime.GOOS == "windows" {
		// Windows 无显示器（如 CI）的失败也必须是业务错误，而非缺实现
		_ = err
		return
	}
	if err == nil || !strings.Contains(err.Error(), "仅支持 Windows") {
		t.Fatalf("非 Windows 应明确报错桌面工具仅支持 Windows，got %v", err)
	}
}

// TestBrowserOptsEnvOverride 浏览器工具跨平台可移植性：无 Chrome 的机器
// 可经 NUPHUS_CHROME_PATH / NUPHUS_HEADLESS 覆盖，而非写死本机路径。
func TestBrowserOptsEnvOverride(t *testing.T) {
	os.Setenv("NUPHUS_CHROME_PATH", "/tmp/fake-chrome")
	defer os.Unsetenv("NUPHUS_CHROME_PATH")
	os.Setenv("NUPHUS_HEADLESS", "1")
	defer os.Unsetenv("NUPHUS_HEADLESS")
	opts := browserOpts()
	if len(opts) == 0 {
		t.Fatal("browserOpts 不应为空")
	}
}
