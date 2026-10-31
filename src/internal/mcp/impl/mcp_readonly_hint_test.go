package impl

// 本文件盯的是：MCP 服务方自己声明的「这只工具只读」必须一路走到工具可见性闸门。
//
// 病形状：NewMcpTool 过去把 BaseTool 的 readOnly 位写死 false。于是「只给只读工具放行」这条
// 判据（tsvc.PolicyReadOnly，ask / plan 模式用的就是它）对 MCP 工具**永远不成立**——服务端
// 明明已经在 tools/list 的 annotations.readOnlyHint 里说了这只工具不写任何东西，本仓没读，
// 结果只读的检索、列目录一类 MCP 工具在 ask / plan 模式下全部不可见。
//
// 为什么一路测到策略闸门而不是只测解析：解析对了但没接进 NewBaseTool，症状与没修一模一样
//（面板与实跑脱钩）；只测解析还放得过「读了不用」这一形。

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	"github.com/mowen/mowen-go/src/internal/mcp/model"
	tsvc "github.com/mowen/mowen-go/src/internal/tool/services"
)

// readOnlyTool 从一枚 tools/list 条目建出桥接工具（走线上那条解析：ToolMetaFromJson）。
func readOnlyTool(t *testing.T, entry jsonx.Object) *McpTool {
	t.Helper()
	meta, err := model.ToolMetaFromJson("srv", entry)
	if err != nil {
		t.Fatalf("解析工具元信息失败：%v", err)
	}
	return NewMcpTool("srv", meta, newFakeClient("srv"))
}

// toolEntry 拼一枚 tools/list 返回的工具对象（annotations 传 nil = 那个可选组整个缺席）。
func toolEntry(name string, annotations jsonx.Object) jsonx.Object {
	o := jsonx.NewObject().Put("name", name).
		Put("description", "d").
		Put("inputSchema", jsonx.NewObject().Put("type", "object"))
	if annotations != nil {
		o.Put("annotations", annotations)
	}
	return o
}

// TestNewMcpTool_CarriesServerReadOnlyHint 只读位四形各钉一种读法。
//
// 「有组无键」与「整组缺席」都必须是 false：MCP 规范把 annotations 定成可选，缺省不是担保，
// 把缺省读成 true 等于给所有历史服务方发一张写操作的通行证。
func TestNewMcpTool_CarriesServerReadOnlyHint(t *testing.T) {
	cases := []struct {
		tag  string
		ann  jsonx.Object
		want bool
	}{
		{"显式 true", jsonx.ParseObject(`{"readOnlyHint":true}`), true},
		{"显式 false", jsonx.ParseObject(`{"readOnlyHint":false}`), false},
		{"有组无键", jsonx.ParseObject(`{"destructiveHint":false}`), false},
		{"整组缺席", nil, false},
	}
	for _, c := range cases {
		tr := readOnlyTool(t, toolEntry("search", c.ann))
		if got := tr.ReadOnly(); got != c.want {
			t.Errorf("%s：桥接工具的只读位 = %v，应为 %v", c.tag, got, c.want)
		}
	}
}

// TestPolicyReadOnly_GatesMcpToolsByServerHint 只读位真的决定 MCP 工具能不能进 ask / plan 模式。
//
// 这一格才是「有后果」那一半：上一格只证明字段被搬到了 BaseTool 上，这里证明闸门读它。
// PolicyFull 那条反向对照是防假绿用的——没有它，「工具压根没建出来」也会显示成「被策略挡了」。
func TestPolicyReadOnly_GatesMcpToolsByServerHint(t *testing.T) {
	readOnly := readOnlyTool(t, toolEntry("search", jsonx.ParseObject(`{"readOnlyHint":true}`)))
	unlabeled := readOnlyTool(t, toolEntry("create_issue", nil))

	if !tsvc.PolicyReadOnly.Allow(readOnly) {
		t.Error("服务方已声明只读的 MCP 工具仍被只读策略挡掉：annotations 读出来了但闸门没吃这个位")
	}
	if tsvc.PolicyReadOnly.Allow(unlabeled) {
		t.Error("没声明只读的 MCP 工具被放行了：缺省应当仍然是不可信")
	}
	if !tsvc.PolicyFull.Allow(unlabeled) {
		t.Fatal("反向对照失败：full 策略连没声明的工具都不放行，说明工具根本没建出来，上面两条判据不成立")
	}
}
