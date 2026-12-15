package impl

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/tool/services"
)

// findToolsStub 最小工具实现：只有元数据，Execute 不被本组用例触发。
type findToolsStub struct{ *services.BaseTool }

func (s *findToolsStub) Execute(args jsonx.Object, ctx *services.ToolContext) (string, error) {
	return "stub", nil
}

func newFindToolsStub(name, desc string, readOnly bool, group string, params jsonx.Object) *findToolsStub {
	return &findToolsStub{services.NewBaseTool(name, desc, readOnly, group, params)}
}

func newFindToolsFixture() (*DefaultToolRegistry, *findToolsTool) {
	reg := NewDefaultToolRegistry()
	reg.Register(newFindToolsStub("read_file", "读取文件内容，按路径取回文本", true, "file",
		services.Schema(services.Obj("path", services.Str("要读取的文件路径")), "path")))
	reg.Register(newFindToolsStub("write_file", "把内容写入文件", false, "file",
		services.Schema(services.Obj("path", services.Str("目标路径"), "content", services.Str("写入内容")), "path", "content")))
	reg.Register(newFindToolsStub("browser_click", "点击浏览器页面上的元素", false, "nuphus_browser",
		services.Schema(services.Obj("ref", services.Str("元素引用")), "ref")))
	ft := NewFindToolsTool(reg)
	reg.Register(ft)
	return reg, ft
}

func findToolsRun(t *testing.T, ft *findToolsTool, kv ...any) string {
	t.Helper()
	out, err := ft.Execute(services.Obj(kv...), services.Of(t.TempDir()))
	if err != nil {
		t.Fatalf("find_tools 返回错误: %v", err)
	}
	return out
}

func findToolsWant(t *testing.T, out string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(out, w) {
			t.Errorf("输出里缺少 %q\n----\n%s\n----", w, out)
		}
	}
}

func TestFindToolsQueryMatchesNameDescriptionAndParams(t *testing.T) {
	_, ft := newFindToolsFixture()

	// 工具名（英文）+ 中文说明 + 参数说明三条检索语料都要能命中。
	findToolsWant(t, findToolsRun(t, ft, "query", "read"), "read_file")
	findToolsWant(t, findToolsRun(t, ft, "query", "浏览器"), "browser_click")
	findToolsWant(t, findToolsRun(t, ft, "query", "文件"), "read_file", "write_file")
	byParam := findToolsRun(t, ft, "query", "元素引用")
	findToolsWant(t, byParam, "browser_click")
	if strings.Contains(byParam, "read_file") {
		t.Errorf("按参数说明检索「元素引用」不该命中 read_file:\n%s", byParam)
	}
	// 多词 AND：只给一个词命中，两个词必须同时在同一枚工具上成立。
	if strings.Contains(findToolsRun(t, ft, "query", "read 浏览器"), "read_file") {
		t.Error("query 多词没有按 AND 过滤")
	}
	// 参数摘要带类型与必填标记，模型据此组装调用。
	findToolsWant(t, findToolsRun(t, ft, "query", "read_file"), "path(string,必填", "只读")
}

func TestFindToolsFiltersGroupReadOnlyAndLimit(t *testing.T) {
	_, ft := newFindToolsFixture()

	byGroup := findToolsRun(t, ft, "group", "file")
	findToolsWant(t, byGroup, "read_file", "write_file")
	if strings.Contains(byGroup, "browser_click") {
		t.Errorf("group=file 仍混进了别的分组:\n%s", byGroup)
	}
	ro := findToolsRun(t, ft, "read_only", true)
	findToolsWant(t, ro, "read_file", "find_tools")
	if strings.Contains(ro, "write_file") {
		t.Errorf("read_only=true 仍列出了可写工具:\n%s", ro)
	}
	rw := findToolsRun(t, ft, "read_only", false)
	findToolsWant(t, rw, "write_file", "browser_click")
	if strings.Contains(rw, "1. read_file") {
		t.Errorf("read_only=false 仍列出了只读工具:\n%s", rw)
	}
	// limit 封顶：给 999 也只列 50 枚以内，且明确报出未列数量。
	limited := findToolsRun(t, ft, "limit", 1)
	findToolsWant(t, limited, "还有", "未列出")
	if strings.Count(limited, "\n1. ") != 1 {
		t.Errorf("limit=1 没有只列一枚:\n%s", limited)
	}
}

func TestFindToolsExactNameReturnsFullSchema(t *testing.T) {
	_, ft := newFindToolsFixture()
	out := findToolsRun(t, ft, "name", "browser_click")
	findToolsWant(t, out, "[工具详情]", `"name":"browser_click"`, `"parameters"`, `"ref"`, `"required"`)
	if strings.Contains(out, "2. ") {
		t.Errorf("name 精确查询不该再列清单:\n%s", out)
	}
	miss := findToolsRun(t, ft, "name", "browser_clik")
	findToolsWant(t, miss, "没有找到名为", "query", "names_only")
}

func TestFindToolsNamesOnlyAndNoHits(t *testing.T) {
	_, ft := newFindToolsFixture()
	names := findToolsRun(t, ft, "names_only", true)
	findToolsWant(t, names, "只看名称", "browser_click", "find_tools", "read_file", "下一步：把想用的工具名填进 name")

	none := findToolsRun(t, ft, "query", "根本不存在的关键词")
	findToolsWant(t, none, "没有命中的工具", "现有分组", "file(2)", "nuphus_browser(1)", "建议")
}

func TestFindToolsWithSchemaIsCapped(t *testing.T) {
	reg, ft := newFindToolsFixture()
	for i := 0; i < 8; i++ {
		reg.Register(newFindToolsStub("extra_tool_"+string(rune('a'+i)), "补充测试工具", true, "file", services.Schema(services.Obj())))
	}
	out := findToolsRun(t, ft, "with_schema", true, "limit", 50)
	findToolsWant(t, out, `"properties"`, "with_schema 只为前")
	if n := strings.Count(out, "   parameters："); n != findToolsSchemaHits {
		t.Errorf("with_schema 附了 %d 份完整 schema，期望恰好 %d 份", n, findToolsSchemaHits)
	}
}

func TestFindToolsSeesToolsRegisteredLater(t *testing.T) {
	reg, ft := newFindToolsFixture()
	// 模拟 MCP / Skill 桥接与经验工具：它们都是 Create() 之后才进同一张表的。
	reg.Register(newFindToolsStub("mcp__demo__search", "演示 MCP 检索工具", true, "mcp",
		services.Schema(services.Obj("q", services.Str("检索词")))))
	findToolsWant(t, findToolsRun(t, ft, "query", "演示 MCP"), "mcp__demo__search")
	findToolsWant(t, findToolsRun(t, ft, "group", "mcp"), "mcp__demo__search")
	if n := reg.ReplaceGroup("mcp", []services.Tool{
		newFindToolsStub("mcp__demo__fetch", "演示 MCP 抓取工具", true, "mcp", services.Schema(services.Obj())),
	}); n != 1 {
		t.Fatalf("ReplaceGroup 返回 %d，期望 1", n)
	}
	after := findToolsRun(t, ft, "group", "mcp")
	findToolsWant(t, after, "mcp__demo__fetch")
	if strings.Contains(after, "mcp__demo__search") {
		t.Errorf("ReplaceGroup 之后旧工具仍被查到（注册表被拷成快照了）:\n%s", after)
	}
}

func TestFindToolsMetadata(t *testing.T) {
	_, ft := newFindToolsFixture()
	if ft.Name() != "find_tools" || !ft.ReadOnly() || ft.Group() != "core" {
		t.Fatalf("元数据不对: name=%s readOnly=%v group=%s", ft.Name(), ft.ReadOnly(), ft.Group())
	}
	spec := ft.Spec().JSON()
	for _, w := range []string{`"type":"function"`, `"name":"find_tools"`, "function calling", `"query"`, `"name"`, `"group"`, `"read_only"`, `"limit"`, `"with_schema"`, `"names_only"`} {
		if !strings.Contains(spec, w) {
			t.Errorf("Spec 里缺少 %q", w)
		}
	}
	// 无注册表时软失败，不能把工具调用判死。
	orphan := NewFindToolsTool(nil)
	out, err := orphan.Execute(jsonx.NewObject(), nil)
	if err != nil || !strings.Contains(out, "不可用") {
		t.Fatalf("无注册表应软失败，got err=%v out=%q", err, out)
	}
}
