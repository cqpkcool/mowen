package compaction

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// todoText 取消息列表里的任务进度文本（无则空串）。
func todoText(ms []model.ChatMessage) string {
	for _, m := range ms {
		if m.Role == model.RoleSystem && strings.HasPrefix(m.Content, todoPrefix) {
			return m.Content
		}
	}
	return ""
}

func todoArgs(items string) string {
	return `{"todos":` + items + `}`
}

// TestTodoSnapshot_FromToolCall 最近一次 todo_write 的完整清单应被确定性抽取并注入。
func TestTodoSnapshot_FromToolCall(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage("做个多步任务"),
		bigAssistant([]model.ToolCall{{
			ID: "t1", Name: "todo_write",
			Arguments: todoArgs(`[{"title":"分析压缩逻辑","status":"completed"},` +
				`{"title":"撰写分析文档","status":"completed"},` +
				`{"title":"提出优化方案","status":"in_progress"},` +
				`{"title":"补充验证方案","status":"pending"}]`),
		}}),
		model.ToolMessage("t1", "todo_write", "任务清单已更新"),
		bigAssistant([]model.ToolCall{{ID: "t2", Name: "write_file", Arguments: `{"file_path":"a.md"}`}}),
		model.ToolMessage("t2", "write_file", "已创建 a.md，共 10 行。"),
	}
	items := buildTodoSnapshot(hist)
	if len(items) != 4 {
		t.Fatalf("应解析出 4 条任务，got %d", len(items))
	}
	s := renderTodoSnapshot(items)
	if !strings.Contains(s, "[completed] 分析压缩逻辑") || !strings.Contains(s, "[in_progress] 提出优化方案") {
		t.Fatalf("快照应保留状态与标题，got %q", s)
	}
	if !strings.Contains(s, "已完成项请勿重复执行") {
		t.Fatalf("快照应含防重复提示，got %q", s)
	}
}

// TestTodoSnapshot_StatusOrdering 渲染顺序须为 in_progress → pending → completed，
// 让模型第一眼看到「现在该做什么」而非一屏已完成项。
func TestTodoSnapshot_StatusOrdering(t *testing.T) {
	items := []todoItem{
		{Title: "已完成项", Status: "completed"},
		{Title: "待办项", Status: "pending"},
		{Title: "进行中项", Status: "in_progress"},
	}
	s := renderTodoSnapshot(items)
	iDoing := strings.Index(s, "进行中项")
	iPending := strings.Index(s, "待办项")
	iDone := strings.Index(s, "已完成项")
	if !(iDoing < iPending && iPending < iDone) {
		t.Fatalf("排序应为 in_progress < pending < completed，got doing=%d pending=%d done=%d", iDoing, iPending, iDone)
	}
}

// TestTodoSnapshot_CrossCompression 本轮无新 todo_write 时，需从历史 [任务进度] 消息还原——
// 否则第一次压缩后进度就永久丢失，模型只能重推计划。
func TestTodoSnapshot_CrossCompression(t *testing.T) {
	prior := model.SystemMessage(todoPrefix + " 本会话最近一次任务清单（自动记录，跨上下文压缩保留）：\n" +
		"- [completed] 第一步\n- [in_progress] 第二步\n" +
		"⚠️ 已完成项请勿重复执行；从 in_progress / pending 项继续。")
	hist := []model.ChatMessage{
		prior,
		model.UserMessage("继续"),
		bigAssistant([]model.ToolCall{{ID: "t1", Name: "write_file", Arguments: `{"file_path":"b.md"}`}}),
		model.ToolMessage("t1", "write_file", "已创建 b.md，共 3 行。"),
	}
	items := buildTodoSnapshot(hist)
	if len(items) != 2 {
		t.Fatalf("应从历史快照还原 2 条任务，got %d：%v", len(items), items)
	}
	if items[0].Status != "completed" || items[1].Status != "in_progress" {
		t.Fatalf("还原应保留状态，got %v", items)
	}
}

// TestTodoSnapshot_LastWriteWins todo_write 语义是「每次提交完整清单」，故应取最后一次调用。
func TestTodoSnapshot_LastWriteWins(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage("多步"),
		bigAssistant([]model.ToolCall{{ID: "t1", Name: "todo_write",
			Arguments: todoArgs(`[{"title":"旧清单A","status":"pending"}]`)}}),
		model.ToolMessage("t1", "todo_write", "ok"),
		bigAssistant([]model.ToolCall{{ID: "t2", Name: "todo_write",
			Arguments: todoArgs(`[{"title":"新清单B","status":"in_progress"}]`)}}),
		model.ToolMessage("t2", "todo_write", "ok"),
	}
	items := buildTodoSnapshot(hist)
	if len(items) != 1 || items[0].Title != "新清单B" {
		t.Fatalf("应取最后一次 todo_write 的清单，got %v", items)
	}
}

// TestTodoSnapshot_NotInjectedWhenNoTodos 无任务清单时不应注入（避免噪声）。
func TestTodoSnapshot_NotInjectedWhenNoTodos(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage("只读查询"),
		bigAssistant([]model.ToolCall{{ID: "c1", Name: "read_file", Arguments: `{"path":"a.txt"}`}}),
		model.ToolMessage("c1", "read_file", "内容"),
	}
	out := (&DefaultCompactor{}).attachTodoSnapshot(hist, hist, nil)
	if todoText(out) != "" {
		t.Fatalf("无 todo 时不应注入进度快照")
	}
}

// TestTodoSnapshot_InjectedOnCompactEndToEnd 端到端：压缩后上下文必须仍含任务进度。
func TestTodoSnapshot_InjectedOnCompactEndToEnd(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage("做个多步任务"),
		bigAssistant([]model.ToolCall{{
			ID: "t1", Name: "todo_write",
			Arguments: todoArgs(`[{"title":"已完成项","status":"completed"},{"title":"下一步","status":"in_progress"}]`),
		}}),
		model.ToolMessage("t1", "todo_write", "任务清单已更新"),
		bigAssistant([]model.ToolCall{{ID: "t2", Name: "write_file", Arguments: `{"file_path":"big.md"}`}}),
		model.ToolMessage("t2", "write_file", strings.Repeat("很长的工具结果。", 400)),
	}
	req := buildmessage.Request{CharBudget: 500, CompactMode: buildmessage.CompactModeFullReplace, Summarizer: stubSummarizer{text: "摘要"}}
	out, rpt := NewDefaultCompactor().Compact(hist, req)
	if todoText(out) == "" {
		t.Fatalf("压缩后应仍含任务进度快照，out=%d 条", len(out))
	}
	if rpt == nil || rpt.TodoItems != 2 {
		t.Fatalf("buildmessage.Report.TodoItems 应为 2，got %v", rpt)
	}
}

// TestTodoSnapshot_NoDuplicateOnRepeatedCompact 重复压缩不得叠加多条进度消息。
func TestTodoSnapshot_NoDuplicateOnRepeatedCompact(t *testing.T) {
	hist := []model.ChatMessage{
		model.UserMessage("多步"),
		bigAssistant([]model.ToolCall{{
			ID: "t1", Name: "todo_write",
			Arguments: todoArgs(`[{"title":"A","status":"completed"},{"title":"B","status":"in_progress"}]`),
		}}),
		model.ToolMessage("t1", "todo_write", "ok"),
	}
	c := &DefaultCompactor{}
	once := c.attachTodoSnapshot(append([]model.ChatMessage(nil), hist...), hist, nil)
	twice := c.attachTodoSnapshot(once, once, nil)
	n := 0
	for _, m := range twice {
		if m.Role == model.RoleSystem && strings.HasPrefix(m.Content, todoPrefix) {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("重复压缩后应恰好 1 条进度消息，got %d", n)
	}
}
