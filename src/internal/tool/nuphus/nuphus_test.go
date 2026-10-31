package nuphus

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

func TestToolsCount(t *testing.T) {
	if got := Count(); got != 42 {
		t.Fatalf("期望 42 个工具（17 桌面 + 23 浏览器 + 2 本地 AI 引擎），实际 %d", got)
	}
	ro := 0
	for _, d := range defs {
		if d.Name == "" {
			t.Fatalf("存在空名工具定义")
		}
		if d.Schema == nil {
			t.Fatalf("工具 %s 缺少 schema", d.Name)
		}
		if d.Handler == nil {
			t.Fatalf("工具 %s 未绑定 Handler", d.Name)
		}
		if d.ReadOnly {
			ro++
		}
	}
	if ro != 15 {
		t.Fatalf("期望 15 个只读工具（含 desktop_find / image_ocr / semantic_search），实际 %d", ro)
	}
}

func TestToolSpecShape(t *testing.T) {
	for _, tool := range Tools() {
		spec := tool.Spec()
		fn := spec.Get("function")
		if fn == nil {
			t.Fatalf("工具 %s 的 spec 缺少 function 字段", tool.Name())
		}
		g := tool.Group()
		want := "nuphus"
		switch {
		case strings.HasPrefix(tool.Name(), "browser_"):
			want = "nuphus_browser"
		case strings.HasPrefix(tool.Name(), "desktop_"):
			want = "nuphus_desktop"
		}
		if g != want {
			t.Fatalf("工具 %s 分组应为 %s，实际 %s", tool.Name(), want, g)
		}
	}
}

// TestImportCookiesUnavailable 验证纯 Go 下不可用工具返回明确错误而非崩溃。
func TestImportCookiesUnavailable(t *testing.T) {
	_, err := browserImportCookies(jsonx.NewObject(), nil)
	if err == nil {
		t.Fatalf("browser_import_cookies 应返回不可用错误")
	}
}

// TestToolExecuteDispatch 验证 nuphusTool.Execute 正确转发到 def.Handler。
func TestToolExecuteDispatch(t *testing.T) {
	var ic *ToolDef
	for i := range defs {
		if defs[i].Name == "browser_import_cookies" {
			ic = &defs[i]
		}
	}
	if ic == nil {
		t.Fatalf("未找到 browser_import_cookies 定义")
	}
	tool := &nuphusTool{
		BaseTool: services.NewBaseTool(ic.Name, ic.Desc, ic.ReadOnly, "nuphus", ic.Schema),
		def:      ic,
	}
	if _, err := tool.Execute(jsonx.NewObject(), services.Of(".")); err == nil {
		t.Fatalf("应返回错误")
	}
}
