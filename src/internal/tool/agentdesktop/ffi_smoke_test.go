//go:build windows && desktop

// Package agentdesktop —— 固定可重复的 FFI 冒烟测试。
// 只在带 desktop 标签且 Windows 的构建下编译运行（与 server.exe 的 -tags "desktop production" 对齐）。
// 这是「连通性」这一层的自动化验收：验证 DLL 运行时加载、ABI 握手、version / adapter 可用；
// 不需要任何可见 GUI，因此可在本地以无头方式稳定跑。
// 无 DLL 或非桌面构建时整体 Skip（不报错），避免污染默认 go test ./...。
package agentdesktop

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// TestFFILoads 验证 agent_desktop_ffi.dll 能被运行时动态加载、ABI 握手成功，
// 且 version 查询与 adapter 创建/销毁可用。
//
// go test 的运行目录是临时构建目录、不在仓库根，LoadLibraryW 默认搜不到 DLL；
// 这里用源码位置反推 vendored DLL 目录（<repo>/.mowen/agent-desktop）并加进 PATH，
// 且必须在第一次 ffiReady() 之前完成——ad_loader.c 的 cad_do_load() 会缓存加载结果。
func TestFFILoads(t *testing.T) {
	if _, thisFile, _, ok := runtime.Caller(0); ok {
		// thisFile = <repo>/src/internal/tool/agentdesktop/ffi_smoke_test.go
		repoRoot := filepath.Join(filepath.Dir(thisFile), "..", "..", "..", "..")
		dllDir := filepath.Join(repoRoot, ".mowen", "agent-desktop")
		if abs, err := filepath.Abs(dllDir); err == nil {
			os.Setenv("PATH", abs+string(os.PathListSeparator)+os.Getenv("PATH"))
		}
	}

	if !ffiReady() {
		t.Skip("agent_desktop_ffi.dll 不可用（非 Windows、或 DLL 未放在 server.exe 同目录）：跳过 FFI 冒烟")
	}

	v, err := ffiVersion()
	if err != nil {
		t.Fatalf("ffiVersion 失败: %v", err)
	}
	t.Logf("agent_desktop version: %s", v)

	adapter, err := ffiAdapterCreate("smoke-test-session")
	if err != nil {
		t.Fatalf("ffiAdapterCreate 失败: %v", err)
	}
	if adapter == nil {
		t.Fatal("ffiAdapterCreate 返回 nil adapter")
	}
	ffiAdapterDestroy(adapter)
}
