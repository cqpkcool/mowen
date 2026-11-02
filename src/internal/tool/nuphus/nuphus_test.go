package nuphus

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

func TestToolsCount(t *testing.T) {
	if got := Count(); got != 47 {
		t.Fatalf("期望 47 个工具（17 桌面 + 28 浏览器 + 2 本地 AI 引擎），实际 %d", got)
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
	if ro != 14 {
		t.Fatalf("期望 14 个只读工具（含 desktop_find / image_ocr / semantic_search），实际 %d", ro)
	}
}

// TestSnapshotToolIsGone 钉住「browser_snapshot 与其 ref=eN 引用体系已整体退场」。
//
// 退场理由（2026-11-02 裁定）：模型易误调该工具、且与 browser_screenshot 语义混淆，
// 页面理解改走 browser_extract / browser_evaluate，操作元素一律用 CSS 选择器。
// 这条是反向围栏 —— 谁把 snapshot 或 ref= 加回来，这里先红。
func TestSnapshotToolIsGone(t *testing.T) {
	for _, d := range defs {
		if d.Name == "browser_snapshot" {
			t.Fatal("browser_snapshot 不应再注册（模型易误调，已按裁定移除）")
		}
		if strings.Contains(d.Desc, "ref=eN") || strings.Contains(d.Desc, "快照引用") {
			t.Fatalf("工具 %s 的描述仍在引用已退场的 ref 体系：%s", d.Name, d.Desc)
		}
	}
	// ref 体系不得残留在任何 schema 里：既不许有 "ref" 参数名，
	// 也不许参数描述里再提 ref=eN / 快照引用（后者最容易溜回来）。
	for _, tool := range Tools() {
		spec := tool.Spec().JSON()
		for _, banned := range []string{`"ref"`, "ref=eN", "快照引用"} {
			if strings.Contains(spec, banned) {
				t.Fatalf("工具 %s 的 schema 仍带已退场的 ref 体系残留（%s）", tool.Name(), banned)
			}
		}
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
