package impl

// 小红书原生工具族单测：只验证元数据与注册形状，不触碰浏览器/网络。
// XhsTools() 构造的 tool 只持有 service 空壳闭包，不会启动 rod。

import (
	"strings"
	"testing"

	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

func TestXhsTools_CountAndNames(t *testing.T) {
	tools := XhsTools()
	if len(tools) != 21 {
		t.Fatalf("期望 21 枚原生工具，实际 %d", len(tools))
	}
	wantRead := map[string]bool{
		"xhs_check_login_status": true, "xhs_get_login_qrcode": true,
		"xhs_list_feeds": true, "xhs_search_feeds": true, "xhs_get_feed_detail": true,
		"xhs_user_profile": true, "xhs_get_my_profile": true,
		"xhs_get_unread_count": true, "xhs_list_notifications": true,
	}
	seen := map[string]bool{}
	for _, tool := range tools {
		name := tool.Name()
		if seen[name] {
			t.Errorf("工具名重复: %s", name)
		}
		seen[name] = true
		if strings.HasPrefix(name, "mcp__") {
			t.Errorf("%s 不应带 mcp__ 前缀", name)
		}
		if tool.Group() != "xhs" {
			t.Errorf("%s 分组应为 xhs，实际 %s", name, tool.Group())
		}
		if tool.ReadOnly() != wantRead[name] {
			t.Errorf("%s readOnly=%v，期望 %v", name, tool.ReadOnly(), wantRead[name])
		}
		if tool.Description() == "" {
			t.Errorf("%s 缺描述", name)
		}
	}
}

func TestXhsTools_ParamsSchemaShape(t *testing.T) {
	byName := map[string]tsvc.Tool{}
	for _, tool := range XhsTools() {
		byName[tool.Name()] = tool
	}
	// 搜索：keyword 必填、filters 为对象
	search := byName["xhs_search_feeds"].Parameters()
	if search.Str("type") != "object" {
		t.Errorf("search 参数根节点应是 object: %s", search.JSON())
	}
	req := search.Arr("required")
	if req.Size() != 1 || req.Str(0) != "keyword" {
		t.Errorf("search required 应为 [keyword]: %s", req.JSON())
	}
	// 发布图文：images 必填且为数组
	pub := byName["xhs_publish_content"].Parameters()
	props := pub.Obj("properties")
	if props.Obj("images").Str("type") != "array" {
		t.Errorf("publish images 应是 array: %s", props.JSON())
	}
	// Spec 产出 OpenAI tools 形状
	spec := byName["xhs_list_feeds"].Spec()
	if spec.Str("type") != "function" || spec.Obj("function").Str("name") != "xhs_list_feeds" {
		t.Errorf("Spec 形状不对: %s", spec.JSON())
	}
}

func TestRegisterXhsTools_IntoRegistry(t *testing.T) {
	reg := newTestRegistry()
	n := RegisterXhsTools(reg)
	if n != 21 {
		t.Fatalf("RegisterXhsTools 返回 %d，期望 21", n)
	}
	if reg.Get("xhs_publish_content") == nil {
		t.Error("注册后注册表取不到 xhs_publish_content")
	}
	if reg.Get("xhs_delete_comment") == nil {
		t.Error("注册后注册表取不到 xhs_delete_comment")
	}
	if reg.Get("xhs_delete_my_comments") == nil {
		t.Error("注册后注册表取不到 xhs_delete_my_comments（边查边删）")
	}
	// 注册表 Specs 里应能枚举到（/api/tools 的数据源）
	found := false
	for _, s := range reg.Specs(false).Objects() {
		if s.Obj("function").Str("name") == "xhs_search_feeds" {
			found = true
		}
	}
	if !found {
		t.Error("Specs 里枚举不到 xhs_search_feeds，/api/tools 不会显示")
	}
}

// newTestRegistry 用默认实现建一张空表（不依赖服务装配）。
func newTestRegistry() tsvc.ToolRegistry {
	return NewDefaultToolRegistry()
}
