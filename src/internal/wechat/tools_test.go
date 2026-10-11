package wechat

import (
	"strings"
	"sync"
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
	services "github.com/mowen/mowen-go/src/internal/tool/services"
)

// fakeRegistry 实现 ToolRegistry 的最小替身，仅记录 Register 进来的工具。
type fakeRegistry struct {
	mu    sync.Mutex
	tools []services.Tool
}

func (r *fakeRegistry) Register(t services.Tool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tools = append(r.tools, t)
}

func (r *fakeRegistry) Get(name string) services.Tool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, t := range r.tools {
		if t.Name() == name {
			return t
		}
	}
	return nil
}

func (r *fakeRegistry) List() []services.Tool {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := make([]services.Tool, len(r.tools))
	copy(cp, r.tools)
	return cp
}

func (r *fakeRegistry) ReplaceGroup(group string, tools []services.Tool) int { return 0 }
func (r *fakeRegistry) Specs(readOnlyOnly bool) jsonx.Array                  { return jsonx.NewArray() }
func (r *fakeRegistry) SpecsWithPolicy(policy services.ToolPolicy) jsonx.Array {
	return jsonx.NewArray()
}
func (r *fakeRegistry) Invoke(name string, args jsonx.Object, ctx *services.ToolContext) services.ToolResult {
	return services.NewToolResult(name, false, "", 0)
}

// Register 把 3 个工具注册进 wechat 分组。
func TestRegisterWiresThreeTools(t *testing.T) {
	reg := &fakeRegistry{}
	cli := NewMockClient(Config{Mode: "mock"})
	Register(reg, cli)

	names := map[string]bool{}
	for _, tt := range reg.List() {
		names[tt.Name()] = true
		if tt.Group() != "wechat" {
			t.Errorf("工具 %s 分组应为 wechat，实际 %q", tt.Name(), tt.Group())
		}
	}
	for _, want := range []string{"wechat_read_messages", "wechat_send_message", "wechat_get_history"} {
		if !names[want] {
			t.Errorf("缺少注册工具 %q", want)
		}
	}
}

// 读取工具返回 mock 客户端里的客户消息。
func TestReadToolReturnsMessages(t *testing.T) {
	cli := NewMockClient(Config{Mode: "mock"})
	cli.PushInbox("peerA", "张三", "在吗？")
	tool := NewReadTool(cli)
	out, err := tool.Execute(jsonx.NewObject().Put("limit", 10), nil)
	if err != nil {
		t.Fatalf("读取工具不应报错: %v", err)
	}
	if !strings.Contains(out, "peerA") || !strings.Contains(out, "在吗？") {
		t.Fatalf("读取结果缺少 peer_id/内容：\n%s", out)
	}
}

// 发送工具在 AutoSend=true 时真正调用 Client.Send，并记录到 mock。
func TestSendToolCallsClientSend(t *testing.T) {
	cli := NewMockClient(Config{Mode: "mock", AutoSend: true})
	tool := NewSendTool(cli)
	out, err := tool.Execute(jsonx.NewObject().Put("peer_id", "peerA").Put("text", "马上为您查"), nil)
	if err != nil {
		t.Fatalf("发送工具不应报错: %v", err)
	}
	if !strings.Contains(out, "已提交发送") {
		t.Fatalf("发送成功文案缺失：%s", out)
	}
	recs := cli.SentRecords()
	if len(recs) != 1 || recs[0].PeerID != "peerA" || recs[0].Text != "马上为您查" {
		t.Fatalf("Client.Send 未被正确调用：%v", recs)
	}
}

// 发送工具缺 peer_id 时软失败（不调用 Client.Send）。
func TestSendToolMissingPeerID(t *testing.T) {
	cli := NewMockClient(Config{Mode: "mock", AutoSend: true})
	tool := NewSendTool(cli)
	out, _ := tool.Execute(jsonx.NewObject().Put("text", "x"), nil)
	if !strings.Contains(out, "缺少 peer_id") {
		t.Fatalf("缺 peer_id 时应软失败：%s", out)
	}
	if len(cli.SentRecords()) != 0 {
		t.Fatalf("缺 peer_id 不应触发任何发送")
	}
}

// AutoSend=false 时发送被客户端拦截，工具返回失败文案。
func TestSendToolAutoSendOff(t *testing.T) {
	cli := NewMockClient(Config{Mode: "mock", AutoSend: false})
	tool := NewSendTool(cli)
	out, _ := tool.Execute(jsonx.NewObject().Put("peer_id", "peerA").Put("text", "hi"), nil)
	if !strings.Contains(out, "发送失败") {
		t.Fatalf("autoSend 关闭时应返回发送失败文案：%s", out)
	}
	if len(cli.SentRecords()) != 0 {
		t.Fatalf("autoSend 关闭不应真正发送")
	}
}

// 历史工具复用 Client.History：先发送、再查历史能拿到我方回复。
func TestHistoryToolReturnsContext(t *testing.T) {
	cli := NewMockClient(Config{Mode: "mock", AutoSend: true})
	_, _ = NewSendTool(cli).Execute(jsonx.NewObject().Put("peer_id", "peerA").Put("text", "已为您登记"), nil)
	tool := NewHistoryTool(cli)
	out, err := tool.Execute(jsonx.NewObject().Put("peer_id", "peerA").Put("n", 5), nil)
	if err != nil {
		t.Fatalf("历史工具不应报错: %v", err)
	}
	if !strings.Contains(out, "已为您登记") || !strings.Contains(out, "peerA") {
		t.Fatalf("历史结果缺少我方回复/peer_id：\n%s", out)
	}
}
