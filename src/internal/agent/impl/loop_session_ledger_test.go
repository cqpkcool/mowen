package impl

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 本文件守护「工作台账 cross-compaction」（2026-09-10 事故根治）：
// 长任务里模型产出交付物（如整份 solar-system.html）后，上下文压缩会把「我刚创建了哪些文件」一并摘要掉，
// 模型因此失忆、把工作区里自己刚产出的文件当成「不存在 / 预存旧文件」，于是从头重建整个交付物
// （实测同一份 HTML 被从零重建 4 次）。修复：压缩层确定性抽取「已产出文件台账」并作为系统消息跨压缩保留。
//
// 回归点：无论走哪条压缩路径，压缩后 messages 中必须恰好保留 1 条列出已产出文件的 [工作台账]。

// bigWriteDialogue 生成 n 轮「assistant(write_file 调用) + tool 结果（已创建 xxx）」的对话。
func bigWriteDialogue(n, size int, path string) []model.ChatMessage {
	msgs := make([]model.ChatMessage, 0, n*2+1)
	msgs = append(msgs, model.UserMessage("用html模拟太阳系"))
	for i := 0; i < n; i++ {
		id := "wcall-" + itoa(i)
		msgs = append(msgs, model.ChatMessage{
			Role:      model.RoleAssistant,
			Content:   strings.Repeat("思", size/2),
			ToolCalls: []model.ToolCall{{ID: id, Type: "function", Name: "write_file", Arguments: `{"file_path":"` + path + `","content":"` + strings.Repeat("x", size) + `"}`}},
		})
		msgs = append(msgs, model.ToolMessage(id, "write_file", "已创建 "+path+"，共 900 行。"))
	}
	return msgs
}

// ledgerMessages 取消息列表里的工作台账消息。
func ledgerMessages(msgs []model.ChatMessage) []model.ChatMessage {
	var out []model.ChatMessage
	for _, m := range msgs {
		if m.Role == model.RoleSystem && strings.HasPrefix(m.Content, buildmessage.LedgerPrefix()) {
			out = append(out, m)
		}
	}
	return out
}

// TestMaybeCompactContext_KeepsWorkLedger 压缩后必须保留工作台账并列出已产出文件，
// 且二次压缩不产生重复台账——这是「压缩→失忆→重建整个交付物」根因的回归守护。
func TestMaybeCompactContext_KeepsWorkLedger(t *testing.T) {
	base := config.NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject()
	ov.Put("contextTokenBudget", 400) // 极小预算，强制超预算压缩
	ov.Put("contextCompactEvery", 0)  // 关闭定期，单独验证超预算分支
	cfgSvc := config.NewMergedConfig(base, ov)

	// 对话需超过 minCompactableTokens(5000) 下限，否则也会因「无需压缩」而跳过。
	msgs := bigWriteDialogue(12, 800, "solar-system.html")
	s := newCompactSession(cfgSvc, buildmessage.Default(), msgs)
	s.round = 1
	s.maybeCompactContext()

	if s.cs.compactCount != 1 {
		t.Fatalf("超预算应触发 1 次压缩，actual cs.compactCount=%d", s.cs.compactCount)
	}
	leds := ledgerMessages(s.messages)
	if len(leds) != 1 {
		t.Fatalf("压缩后应恰好保留 1 条工作台账，actual=%d", len(leds))
	}
	if !strings.Contains(leds[0].Content, "solar-system.html") {
		t.Fatalf("工作台账应列出已产出文件 solar-system.html，actual=%q", leds[0].Content)
	}
	// 台账必须与工具组原子性无关地存在（不得拆散 assistant tool_calls 与其结果）。
	assertNoOrphanToolResults(t, s.messages)

	// 二次压缩：台账保持恰好 1 条（不重复、不丢失）。
	s.round = 2
	s.maybeCompactContext()
	if n := len(ledgerMessages(s.messages)); n != 1 {
		t.Fatalf("二次压缩后工作台账应仍为 1 条，actual=%d", n)
	}
}
