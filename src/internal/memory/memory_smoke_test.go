package memory

import (
	"path/filepath"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/dao"
	daosvc "github.com/mowen/mowen-go/src/internal/dao/services"
)

// TestMemorySmoke 端到端闭路：worker/session 装配后，走 MemoryStore 的
// 追加用户 / 助手 / 工具 / notice / 读取 / 清空 全路径，验证读写链路不抛异常且语义正确。
func TestMemorySmoke(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "memory.db")
	f, err := dao.NewFactory(dbPath)
	if err != nil {
		t.Fatalf("NewFactory 失败: %v", err)
	}
	defer f.Close()

	w, err := f.Workers.Create(&daosvc.Worker{
		Name: "mem-smoke", SystemPrompt: "你是一个本地助手", WorkingDir: ".mowen/workspace"})
	if err != nil {
		t.Fatalf("create worker 失败: %v", err)
	}
	sid := "default-" + w.ID
	if _, err = f.Sessions.Ensure(sid, w.ID, "默认会话", "agent"); err != nil {
		t.Fatalf("ensure session 失败: %v", err)
	}

	ms := NewMemoryStore(f.Conversations, f.Sessions)

	// --- 用户消息：返回行 id ---
	id := ms.AppendUser(sid, "hello memory", nil, nil)
	if id == "" {
		t.Fatalf("appendUser 返回空 id")
	}
	t.Logf("appendUser     -> id=%s", id)

	// --- 助手消息（含 tool_calls 回传）---
	ms.AppendAssistant(sid, &model.ChatResponse{
		Content:          "hi there",
		CompletionTokens: 5,
		ToolCalls: []model.ToolCall{
			{ID: "call_1", Name: "fs_read", Arguments: `{"path":"a.txt"}`},
		},
	})

	ctx := ms.LoadContext(sid)
	if len(ctx) != 2 {
		t.Fatalf("loadContext 返回 %d, 期望 2", len(ctx))
	}
	if ctx[0].Role != model.RoleUser || ctx[1].Role != model.RoleAssistant {
		t.Fatalf("角色顺序异常: %s / %s", ctx[0].Role, ctx[1].Role)
	}
	if len(ctx[1].ToolCalls) != 1 || ctx[1].ToolCalls[0].Name != "fs_read" {
		t.Fatalf("助手消息 tool_calls 未正确还原: %+v", ctx[1].ToolCalls)
	}
	if ms.ContextSize(sid) != 2 {
		t.Fatalf("contextSize=%d 期望 2", ms.ContextSize(sid))
	}
	t.Logf("loadContext    -> %d 条, 助手携带 tool_calls=%d", len(ctx), len(ctx[1].ToolCalls))

	// --- notice 只展示不进上下文 ---
	ms.AppendNotice(sid, "已达最大轮数")
	if ms.ContextSize(sid) != 2 {
		t.Fatalf("notice 不应进入上下文, size=%d", ms.ContextSize(sid))
	}
	if len(ms.LoadChatLog(sid)) != 3 {
		t.Fatalf("chat_events 应含 notice, 条数=%d", len(ms.LoadChatLog(sid)))
	}
	t.Log("appendNotice   -> 不进上下文, chat_events 含 3 条")

	// --- 清空会话 ---
	ms.Clear(sid)
	if ms.ContextSize(sid) != 0 {
		t.Fatalf("clear 后应为 0, size=%d", ms.ContextSize(sid))
	}
	t.Log("clear          -> OK")

	t.Log("OK -> memory 模块闭路验证通过 (" + dbPath + ")")
}
