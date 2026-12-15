package web

// find_tools（工具发现）的静态围栏。
//
// 这枚元工具的失效方式全是静默的：factory 少注册一行 → /api/tools 和能力面板里根本没有它，
// 模型只能靠「未知工具」报错回灌猜名字；能力树把 core 挪出 ops 大类 → 工具还在注册表里，
// 但用户勾不到；描述里少了「清单是注册全集、能否调用以本轮 tools 为准」→ 模型会去调用
// 自己根本没下发的工具。三处都不报错，所以在这里按源码原文逐条钉住。

import (
	"regexp"
	"strings"
	"testing"
)

// TestStatic_FindToolsRegistrationChain 注册 → 元数据 → 文档 → 前端能力树的四环同源。
func TestStatic_FindToolsRegistrationChain(t *testing.T) {
	factory := readGo(t, "../tool/factory.go")
	if n := strings.Count(factory, "reg.Register(impl.NewFindToolsTool(reg))"); n != 1 {
		t.Errorf("factory.go 里 find_tools 的注册行出现 %d 次，期望 1 次（传的必须是同一张 reg，拷快照会漏掉后注册的工具）", n)
	}

	src := readGo(t, "../tool/impl/find_tools_tool.go")
	for _, needle := range []string{
		`services.NewBaseTool("find_tools"`,
		`true, "core",`,
		`registry services.ToolRegistry`,
		`t.registry.List()`,
		`"name", services.Str(`,
		"function calling",
		"不会执行被查到的工具",
		"以本轮下发的 tools 为准",
	} {
		if !strings.Contains(src, needle) {
			t.Errorf("find_tools_tool.go 里缺少 %q", needle)
		}
	}
	// 七枚参数少一枚就是模型侧的检索能力静默缺一角。
	for _, key := range []string{"query", "name", "group", "read_only", "limit", "with_schema", "names_only"} {
		if !strings.Contains(src, `"`+key+`", services.`) {
			t.Errorf("参数 schema 里缺少 %q", key)
		}
	}

	doc := readRepoFile(t, "../../../docs/project-function-map.md")
	if !strings.Contains(doc, "| core | `find_tools`") {
		t.Error("docs/project-function-map.md §6 工具表没登记 find_tools")
	}

	js := readStatic(t, "app.js")
	// core 细分组必须仍挂在 ops 大类的 groups 里：找不到的工具会被 toolTreeParentOf 丢进「其它」。
	ops := regexp.MustCompile(`(?m)\{\s*key: 'ops'[^\n]*`).FindString(js)
	if ops == "" || !strings.Contains(ops, "'core'") {
		t.Errorf("能力树 ops 大类里找不到 core 分组（got %q）：find_tools 会从「运行与计划」里消失", ops)
	}
	if n := strings.Count(js, "core: '核心'"); n < 2 {
		t.Errorf("app.js 里 GROUP_LABELS 的 core 显示名只剩 %d 处，期望至少 2 处（能力自检 / 维护弹窗各一份）", n)
	}
}

// TestStatic_FindToolsStaysReadOnlyAndBounded 只读 + 输出封顶：这两条是它不撑爆上下文、
// 不产生副作用的保证，改常量/改 ReadOnly 都要有人来看这份围栏。
func TestStatic_FindToolsStaysReadOnlyAndBounded(t *testing.T) {
	src := readGo(t, "../tool/impl/find_tools_tool.go")
	for _, needle := range []string{
		"findToolsDefaultLimit = 20",
		"findToolsMaxLimit     = 50",
		"findToolsMaxNames     = 200",
		"findToolsSchemaHits   = 5",
		"sort.Slice(all, func(i, j int) bool { return all[i].Name() < all[j].Name() })",
	} {
		if !strings.Contains(src, needle) {
			t.Errorf("find_tools_tool.go 里缺少 %q（输出封顶或稳定排序被改动需同步本围栏）", needle)
		}
	}

	// 注册表 API 的只读用法：这枚工具不许 Register / ReplaceGroup / Invoke 任何工具。
	for _, forbidden := range []string{"t.registry.Register(", "t.registry.ReplaceGroup(", "t.registry.Invoke("} {
		if strings.Contains(src, forbidden) {
			t.Errorf("find_tools 调用了 %s：工具发现必须是纯读取，不得改注册表或代执行工具", forbidden)
		}
	}
}
