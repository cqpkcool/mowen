package web

// Function Graph · 左栏多级文件树 + 右键菜单围栏（2026-11-11 用户裁定）。
//
// 需求：左栏「我的画布」改成文件管理器式目录树（展开箭头 + 蓝色文件夹图标 + 文档图标），
// 可建任意层级的子目录，创建 / 重命名 / 删除走右键菜单。钉四层：
//   ① 前端树渲染与右键菜单的接线都在拼合产物里（分片拼接后仍看得到）；
//   ② 新皮肤的每个 class 都有 CSS，且旧的 ✕ 删除族不许回来；
//   ③ 后端 rename 路由三处登记（handler / RouteTable / 文档另由 F-1 双向围栏盯）；
//   ④ 多级目录的父存在性与防环校验不能删 —— 前端是递归渲染，环会直接爆栈。

import (
	"os"
	"strings"
	"testing"
)

func TestFGraphMultiLevelTreeAndContextMenuAreServed(t *testing.T) {
	html := readStatic(t, "index.html")
	for _, want := range []string{
		`class="fg-canvas-tree" id="fgCanvasTree"`,
		`class="fg-tree-foot"`,
		`class="wf-tabs fg-tabs"`, // 上一轮的两枚页签没被这次改造吃掉
	} {
		if !strings.Contains(html, want) {
			t.Errorf("index.html 少了左栏文件树结构 %q", want)
		}
	}

	app := readStatic(t, "app.js")
	for _, want := range []string{
		"function fgBindCanvasTree() {",
		"function fgRenderCanvasTree(folders, canvases) {",
		"function fgTreeRow(kind, item, depth) {",
		"function fgCtxItemsFor(row) {",
		"function fgShowCtxMenu(x, y, items) {",
		"function fgNewFolder(parentId) {",
		"function fgCreateCanvasIn(folderId) {",
		"function fgRenameItem(kind, id, oldName) {",
		"fgBindCanvasTree();",
		`host.addEventListener('contextmenu'`,
		`fgNewFolder(id);`,
		`'/api/ai/fgraph/rename'`,
		`FG_ICON_FOLDER`,
		`fg-fico-folder`,
		`fg-fgroup`,
		`setAttribute('data-fgt-toggle'`,
		`setAttribute('data-fgt-kind'`,
	} {
		if !strings.Contains(app, want) {
			t.Errorf("app.js 少了文件树/右键菜单接线 %q", want)
		}
	}
	for _, gone := range []string{
		"data-fg-del-canvas", "data-fg-del-folder", "data-fg-canvas-id", "fg-canvas-del",
	} {
		if strings.Contains(app, gone) {
			t.Errorf("app.js 又出现已退役的行内 ✕ 删除族 %q（删除统一走右键菜单）", gone)
		}
	}

	css := readStatic(t, "style.css")
	for _, want := range []string{
		".fg-fcaret {", ".fg-fico-folder {", ".fg-fico-doc {", ".fg-fname {",
		".fg-folder-row.fg-fsel {", ".fg-fgroup[hidden] { display: none !important; }",
		".fg-tree-foot {", ".fg-ctxmenu { position: fixed;", ".fg-ctxmenu-item {",
		".fg-ctxmenu-head {", ".fg-ctxmenu-sep {", ".fg-ctxmenu-danger {",
	} {
		if !strings.Contains(css, want) {
			t.Errorf("style.css 少了文件树/右键菜单规则 %q", want)
		}
	}
	for _, gone := range []string{".fg-caret {", ".fg-folder-name {", ".fg-canvas-ico {", ".fg-canvas-del {"} {
		if strings.Contains(css, gone) {
			t.Errorf("style.css 又出现已退役旧树规则 %q", gone)
		}
	}

	routes := readRepoFile(t, "routes.go")
	if !strings.Contains(routes, `{"POST", "/api/ai/fgraph/rename", "fgraph"}`) {
		t.Error("RouteTable 没登记 /api/ai/fgraph/rename：右键重命名会 404，且表↔装配围栏会红")
	}
	handler, err := os.ReadFile("handler/function_graph_handler.go")
	if err != nil {
		t.Fatalf("读 handler 失败：%v", err)
	}
	for _, want := range []string{
		`r.Post("/api/ai/fgraph/rename", h.renameItem)`,
		"h.store.RenameItem(id, kind, name)",
	} {
		if !strings.Contains(string(handler), want) {
			t.Errorf("handler 少了 rename 装配 %q", want)
		}
	}
	store, err := os.ReadFile("../functiongraph/store.go")
	if err != nil {
		t.Fatalf("读 store 失败：%v", err)
	}
	for _, want := range []string{
		"func (s *Store) RenameItem(", "func (s *Store) descendantIDs(",
		"父目录不存在", "目录不能挂到自己的子目录下",
	} {
		if !strings.Contains(string(store), want) {
			t.Errorf("store 少了多级目录保护 %q", want)
		}
	}
}
