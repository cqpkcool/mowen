package web

// 小红书自动化「原生工具」围栏。2026-11-21 用户裁定：把能力直接集成进系统、
// 以工作流方式编排，不要 MCP、不要独立工具台页面。本测试钉住这条架构红线，
// 防止回退成 /api/ai/xhs/* 代理 + 假 MCP 服务那套。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 21 枚原生工具名（与 xhs.Service 接口能力一一对应）。
var xhsNativeToolNames = []string{
	"xhs_check_login_status", "xhs_get_login_qrcode", "xhs_delete_cookies",
	"xhs_publish_content", "xhs_publish_with_video",
	"xhs_list_feeds", "xhs_search_feeds", "xhs_get_feed_detail",
	"xhs_user_profile", "xhs_get_my_profile",
	"xhs_like_feed", "xhs_favorite_feed", "xhs_post_comment", "xhs_reply_comment", "xhs_delete_comment", "xhs_delete_my_comments", "xhs_delete_all_my_comments",
	"xhs_get_unread_count", "xhs_list_notifications", "xhs_like_notification", "xhs_reply_notification",
}

// xhsRepoFile 从仓库根读文件（readRepoFile 的基准是包目录，这里显式拼根）。
func xhsRepoFile(t *testing.T, rel string) string {
	t.Helper()
	return readRepoFile(t, filepath.Join(repoRootOf(t), filepath.FromSlash(rel)))
}

func xhsRepoExists(t *testing.T, rel string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(repoRootOf(t), filepath.FromSlash(rel)))
	return err == nil
}

func TestXhsNativeToolsAreRegistered(t *testing.T) {
	factory := readRepoFile(t, "../tool/factory.go")
	countNeedle(t, factory, "impl.RegisterXhsTools(reg)", 1)

	reg := xhsRepoFile(t, "src/internal/tool/impl/xhs_tools.go")
	mut := xhsRepoFile(t, "src/internal/tool/impl/xhs_tools_mutating.go")
	all := reg + "\n" + mut
	for _, name := range xhsNativeToolNames {
		if !strings.Contains(all, `"`+name+`"`) {
			t.Errorf("工具实现缺 %s", name)
		}
	}
	if !strings.Contains(reg, `const xhsToolGroup = "xhs"`) {
		t.Error("xhs 工具族应有独立分组 xhs，不是 mcp")
	}
	if strings.Contains(all, "mcp__") {
		t.Error("原生工具不应带 mcp__ 前缀")
	}
	if !strings.Contains(all, "xhs.Service") {
		t.Error("工具层必须依赖 xhs.Service 接口（工程内独立包），不经 HTTP/MCP")
	}
}

// TestXhsIsInternalPackageWithLayers 钉死用户 2026-11-21 裁定：小红书能力以工程内
// 独立包集成（api 接口 / impl 实现 / factory 工厂三层），不再拷贝外部子模块 replace。
func TestXhsIsInternalPackageWithLayers(t *testing.T) {
	api := xhsRepoFile(t, "src/internal/xhs/api.go")
	impl := xhsRepoFile(t, "src/internal/xhs/impl.go")
	factory := xhsRepoFile(t, "src/internal/xhs/factory.go")
	if !strings.Contains(api, "type Service interface") {
		t.Error("xhs/api.go 必须定义 Service 接口")
	}
	if !strings.Contains(impl, "var _ Service = (*rodService)(nil)") {
		t.Error("xhs/impl.go 必须有 Service 接口的实现类")
	}
	// 边查边删是用户 2026-11-22 明确要求的能力，必须留在同一套 Service 接口/实现层，
	// 不许回退成工具层直接操作 rod 或写死一份前端模拟。
	if !strings.Contains(api, "DeleteMyCommentsLoop(") {
		t.Error("xhs.Service 缺 DeleteMyCommentsLoop 接口方法")
	}
	if !xhsRepoExists(t, "src/internal/xhs/delete_my_comments.go") {
		t.Error("xhs 独立包缺 delete_my_comments.go 实现文件")
	}
	if !strings.Contains(factory, "func (f *Factory) NewService() Service") {
		t.Error("xhs/factory.go 必须有工厂方法 NewService")
	}
	if !strings.Contains(factory, "func Default() Service") {
		t.Error("xhs/factory.go 必须有进程内单例 Default")
	}
	// 工具层不能出现任何外部子模块 import
	reg := xhsRepoFile(t, "src/internal/tool/impl/xhs_tools.go")
	mut := xhsRepoFile(t, "src/internal/tool/impl/xhs_tools_mutating.go")
	if strings.Contains(reg+mut, "xiaohongshu-mcp") {
		t.Error("工具层不许 import 外部 xiaohongshu-mcp 子模块")
	}
	gomod := xhsRepoFile(t, "go.mod")
	if strings.Contains(gomod, "replace github.com/xpzouying/xiaohongshu-mcp") {
		t.Error("go.mod 不许再有 xiaohongshu-mcp 的本地 replace（能力已内聚进 src/internal/xhs）")
	}
}

// TestXhsHasNoProxySurface 钉死「不要 MCP / 不要工具台页面」：
// 旧的 5 条 /api/ai/xhs/*、17-mowen-xhs.js、fake_xhs_mcp.js 一律不许回来。
func TestXhsHasNoProxySurface(t *testing.T) {
	routes := readRepoFile(t, "routes.go")
	for _, needle := range []string{"/api/ai/xhs/config", "/api/ai/xhs/probe", "/api/ai/xhs/tools", "/api/ai/xhs/call"} {
		if strings.Contains(routes, needle) {
			t.Errorf("不应存在 MCP 代理路由 %s", needle)
		}
	}
	for _, p := range []string{
		"src/internal/web/static/split/app.js/17-mowen-xhs.js",
		"src/internal/web/handler/xhs_handler.go",
		"src/internal/xhs/client.go",
		"e2e/fake_xhs_mcp.js",
	} {
		if xhsRepoExists(t, p) {
			t.Errorf("旧 MCP/工具台实现应已删除: %s", p)
		}
	}
}

// TestXhsBrowserReusesSystemChrome 钉住「不必先下载 140MB 浏览器」：
// 集成场景用现成系统 Chrome，独立部署仍保留内置下载兜底。
func TestXhsBrowserReusesSystemChrome(t *testing.T) {
	bin := xhsRepoFile(t, "src/internal/xhs/core/browser/bin.go")
	for _, needle := range []string{"XHS_CHROME_BIN", "systemChromeCandidates", "resolveBrowserBin"} {
		if !strings.Contains(bin, needle) {
			t.Errorf("core/browser/bin.go 缺系统浏览器复用标记 %s", needle)
		}
	}
	// 系统 Chrome 模式必须跳过指纹 flag，否则小红书导航报 -32000。
	br := xhsRepoFile(t, "src/internal/xhs/core/browser/browser.go")
	if !strings.Contains(br, "bundled") || !strings.Contains(br, "WithStealthJS(true)") {
		t.Error("系统 Chrome 分支必须跳过 fingerprint flag、改用 stealthJS")
	}
}

// TestXhsWorkflowEntryIsVisible 钉住用户 2026-11-21 的最终裁定：小红书就是 Function Graph
// 里的工具 + 模板，不再另起左下角菜单入口（那是与通用 #tsMenuFunctionGraph 重复的层，
// 用户明确否决）。可见性只在 FG 内成立：① 工具树有 xhs 大类（否则 19 枚掉进「其它」）；
// ② 内置模板库有小红书组；③ 离线模拟有 xhs 族。末尾反向钉死「专用菜单分片 / #tsMenuXhs
// 叶子」不许回来。
func TestXhsWorkflowEntryIsVisible(t *testing.T) {
	tree := readStatic(t, "app.js")
	// ① 工具树分组：xhs 大类 + 细分组标签，两处都在 14c（共用出处，能力自检树也应跟着变）。
	for _, needle := range []string{
		`{ key: 'xhs', label: '小红书自动化', groups: ['xhs'] }`,
		`xhs: '小红书自动化'`,
	} {
		if !strings.Contains(tree, needle) {
			t.Errorf("工具树缺小红书大类登记 %s：21 枚工具会掉进「其它」，用户翻不到", needle)
		}
	}
	// ② 模板库有小红书组（≤ 8 张模板），用户从通用 Function Graph 的「模板库」进去就能点。
	if n := strings.Count(tree, `"group":"小红书自动化"`); n < 3 {
		t.Errorf("Function Graph 内置模板里小红书组只有 %d 张（应 ≥3）：模板库看不到可跑的工作流", n)
	}
	// ③ 离线模拟归类：xhs 工具出现在模板里却没模拟族，离线跑出来没有可读结果。
	if !strings.Contains(tree, "xhs: 'xhs_check_login_status") {
		t.Error("FG_SIM_FAMILIES 缺 xhs 族：小红书模板离线跑无结果提示")
	}
	// ④ 反向：用户否决专用菜单入口。分片文件与拼合产物里的 #tsMenuXhs 叶子都不许复活。
	if xhsRepoExists(t, "src/internal/web/static/split/app.js/17-sxhs-entry.js") {
		t.Error("17-sxhs-entry.js 专用菜单入口已按用户裁定拆除，不许复活：与通用 Function Graph 入口重复")
	}
	if strings.Contains(tree, "tsMenuXhs") || strings.Contains(tree, "xhsInjectEntryMenu") {
		t.Error("拼合后的 app.js 不应再有小红书专用菜单叶子/注入：只在 Function Graph 里编排")
	}
	// 工具树大类登记仍需在（①已查分组本体），这里再确认通用 Function Graph 入口未被移除。
	if !strings.Contains(tree, "tsMenuFunctionGraph") {
		t.Error("通用 Function Graph 菜单入口缺失：小红书工具/模板将无处编排")
	}
}
