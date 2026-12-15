package tool

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// TestFindToolsReachesTheRegistry 从工厂出口验收「工具发现」这一枚：
// 既要在注册表里（否则 /api/tools 与能力面板都看不见），又要真读得到同一张表
// （否则模型查出来的清单是构造期快照，漏掉后注册进来的 MCP / Skill / 经验工具）。
func TestFindToolsReachesTheRegistry(t *testing.T) {
	for _, tc := range []struct {
		name string
		reg  services.ToolRegistry
	}{
		{"CreateDefault", CreateDefault()},
		{"Create", Create(nil, nil, nil, nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tl := tc.reg.Get("find_tools")
			if tl == nil {
				t.Fatal("注册表里找不到 find_tools：factory.Create 没接上")
			}
			if !tl.ReadOnly() || tl.Group() != "core" {
				t.Errorf("find_tools 应为只读 core 工具，got readOnly=%v group=%s", tl.ReadOnly(), tl.Group())
			}
			if !strings.Contains(tl.Description(), "function calling") {
				t.Error("描述里没点明查的是 function calling 工具")
			}

			// 精确名查询要能取回一枚真实工具的完整参数 schema。
			out := tc.reg.Invoke("find_tools", jsonx.NewObject().Put("name", "read_file"), services.Of(t.TempDir()))
			if !out.Ok {
				t.Fatalf("find_tools 调用失败: %s", out.Output)
			}
			for _, w := range []string{"[工具详情]", `"name":"read_file"`, `"parameters"`, `"target_file"`} {
				if !strings.Contains(out.Output, w) {
					t.Errorf("精确查询 read_file 的结果里缺少 %q:\n%s", w, out.Output)
				}
			}

			// 列表查询必须列出注册表里真实存在的工具，而不是自己的快照。
			list := tc.reg.Invoke("find_tools", jsonx.NewObject().Put("query", "browser_click"), services.Of(t.TempDir()))
			if !list.Ok || !strings.Contains(list.Output, "browser_click") {
				t.Errorf("按浏览器关键词查不到真实工具: ok=%v out=%s", list.Ok, list.Output)
			}
		})
	}
}
