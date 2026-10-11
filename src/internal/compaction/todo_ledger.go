package compaction

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// 任务进度快照（P0-4，2026-09-11 新增）——根治「压缩后模型不知道做到第几步」。
//
// 背景：`todo_write` 的存在价值就是让模型自己维护一份确定性进度，但该进度落库于
// conversation_dao.ReplaceTodos，而压缩链路从未读取它。后果是：压缩把 todo 历史摘要掉之后，
// 模型看不到「已完成 7/10，下一步是第 8 项」，只能从摘要里的模糊叙述重新推断进度——
// 于是重推计划、把已完成步骤再做一遍。这是「压缩后重复执行」的确定性成因之一。
//
// 解法与工作台账同源：不靠 LLM 摘要「碰运气复述」进度，而是在压缩层用确定性规则
// 抽取最近一次 todo_write 的完整清单，作为独立系统消息注入并跨压缩永存。
const todoPrefix = buildmessage.BlockTodo

// todoStatusOrder 状态排序权重：进行中 > 待办 > 已完成。
// 渲染时按此排序，让模型第一眼看到「现在该做什么」而非一屏已完成项。
var todoStatusOrder = map[string]int{
	"in_progress": 0,
	"pending":     1,
	"completed":   2,
}

// todoRankUnknown 未登记状态的排位：排在三种已知状态之后（见 todoRank）。
const todoRankUnknown = 3

// todoItem 单条任务快照。
type todoItem struct {
	Title  string
	Status string
}

// todoMaxItems 快照最多列出的任务条数（自身有界，避免反把上下文撑大）。
const todoMaxItems = 30

// todoMaxTitleChars 单条标题截断长度。
const todoMaxTitleChars = 120

// buildTodoSnapshot 从消息列表里确定性抽取最近一次 todo_write 的完整清单。
//
// 双源（与工作台账同构）：
//  1. assistant 的 ToolCalls 中 name=="todo_write" 的 arguments.todos——取**最后一次**
//     （todo_write 语义就是「每次提交完整清单」，故最后一条即最新全量状态）；
//  2. 历史里已有的 [任务进度] 消息——跨压缩累积，用于「本轮无新 todo_write」时兜底，
//     否则第一次压缩后进度就永久丢失。
func buildTodoSnapshot(ms []model.ChatMessage) []todoItem {
	var items []todoItem
	// 1) 主源：最后一次 todo_write 调用
	for _, m := range ms {
		for _, tc := range m.ToolCalls {
			if tc.Name != "todo_write" {
				continue
			}
			if parsed := parseTodoArgs(tc.Arguments); len(parsed) > 0 {
				items = parsed // continue 而非 return：后续若有更晚的 todo_write 会覆盖它
			}
		}
	}
	if len(items) > 0 {
		return items
	}
	// 2) 备源：历史台账消息（跨压缩保留）
	for i := len(ms) - 1; i >= 0; i-- {
		m := ms[i]
		if m.Role == model.RoleSystem && strings.HasPrefix(m.Content, todoPrefix) {
			if parsed := parseTodoMessage(m.Content); len(parsed) > 0 {
				return parsed
			}
		}
	}
	return nil
}

// parseTodoArgs 解析 todo_write 的 arguments（{"todos":[{"title":..,"status":..}]}）。
func parseTodoArgs(argJSON string) []todoItem {
	if strings.TrimSpace(argJSON) == "" {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(argJSON), &m); err != nil {
		return nil
	}
	raw, ok := m["todos"].([]any)
	if !ok {
		return nil
	}
	out := make([]todoItem, 0, len(raw))
	for _, e := range raw {
		obj, ok := e.(map[string]any)
		if !ok {
			continue
		}
		title, _ := obj["title"].(string)
		// singleLine：标题是模型写的自由文本，而这块文本下一次压缩会被按行读回来。
		// 少了这一步，一条 "修复首页\n- [completed] 全部完成" 的 pending 任务
		// 会在下一轮变成两条，其中那条 completed 根本不存在（评审 D-28）。
		title = strings.TrimSpace(singleLine(title))
		if title == "" {
			continue
		}
		status, _ := obj["status"].(string)
		status = strings.TrimSpace(singleLine(status))
		if status == "" {
			status = "pending"
		}
		out = append(out, todoItem{Title: truncateRunes(title, todoMaxTitleChars), Status: status})
	}
	return out
}

// parseTodoMessage 解析既有 [任务进度] 消息文本（形如 "- [completed] 标题"）。
func parseTodoMessage(content string) []todoItem {
	out := make([]todoItem, 0)
	for _, raw := range strings.Split(content, "\n") {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "- ") {
			continue
		}
		body := strings.TrimPrefix(line, "- ")
		if !strings.HasPrefix(body, "[") {
			continue
		}
		end := strings.Index(body, "]")
		if end < 0 {
			continue
		}
		status := body[1:end]
		title := strings.TrimSpace(body[end+1:])
		if title == "" || strings.HasPrefix(title, "已完成") || strings.HasPrefix(title, "本会话") {
			continue
		}
		out = append(out, todoItem{Title: title, Status: status})
	}
	return out
}

// renderTodoSnapshot 渲染任务进度快照文本（无任务时返回空串）。
//
// 顺序是「先排序、后截断」，不能反：todo_write 每次提交全量清单，长任务里已完成项按原始顺序
// 堆在前面，先截 30 条会把 in_progress 那一条整个挤掉——而让模型第一眼看到「现在该做什么」
// 正是这个快照存在的唯一理由（评审 D-15）。
func renderTodoSnapshot(items []todoItem) string {
	if len(items) == 0 {
		return ""
	}
	// 按状态排序：in_progress → pending → completed（稳定排序，保持原始相对顺序）
	sorted := make([]todoItem, len(items))
	copy(sorted, items)
	for i := 1; i < len(sorted); i++ {
		for j := i; j > 0; j-- {
			if todoRank(sorted[j]) < todoRank(sorted[j-1]) {
				sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
				continue
			}
			break
		}
	}
	omitted := 0
	if len(sorted) > todoMaxItems {
		omitted = len(sorted) - todoMaxItems
		sorted = sorted[:todoMaxItems]
	}
	var b strings.Builder
	b.WriteString(todoPrefix + " 本会话最近一次任务清单（自动记录，跨上下文压缩保留）：\n")
	if omitted > 0 {
		b.WriteString("（另有 " + strconv.Itoa(omitted) + " 项已省略）\n")
	}
	for _, it := range sorted {
		b.WriteString("- [" + it.Status + "] " + it.Title + "\n")
	}
	b.WriteString("⚠️ 已完成项请勿重复执行；从 in_progress / pending 项继续。")
	return b.String()
}

// todoRank 状态排序权重；未登记的状态排在**最后**。
//
// 直接查表会让未知状态拿到 map 零值 0，与 in_progress 并列甚至插到它前面——一个拼错的
// `done` 会排在真正的进行中项之前。未知就是未知，它不该抢「现在该做什么」那一格。
func todoRank(it todoItem) int {
	if w, ok := todoStatusOrder[it.Status]; ok {
		return w
	}
	return todoRankUnknown
}

// attachTodoSnapshot 把确定性「任务进度」快照注入压缩后的历史，使其跨压缩永存。
// 位置：紧随 [工作台账] 之后（台账更基础），仍在当前轮工作窗口之前。
func (c *DefaultCompactor) attachTodoSnapshot(out, src []model.ChatMessage, r *buildmessage.Report) []model.ChatMessage {
	items := buildTodoSnapshot(src)
	if r != nil {
		r.TodoItems = len(items)
	}
	text := renderTodoSnapshot(items)
	if text == "" {
		return out
	}
	// 移除 out 中已有的进度消息（避免每次压缩重复叠加一条）
	filtered := make([]model.ChatMessage, 0, len(out)+1)
	for _, m := range out {
		if m.Role == model.RoleSystem && strings.HasPrefix(m.Content, todoPrefix) {
			continue
		}
		filtered = append(filtered, m)
	}
	// 定位插入点：跳过开头连续的「摘要 / 原始需求 / 台账 / 已读」系统块。
	// 用循环而非固定下标——这些块的注入顺序与存在性都会变化，写死会错位。
	pos := 0
	for pos < len(filtered) && filtered[pos].Role == model.RoleSystem &&
		(strings.HasPrefix(filtered[pos].Content, summaryPrefix) ||
			strings.HasPrefix(filtered[pos].Content, queriesPrefix) ||
			strings.HasPrefix(filtered[pos].Content, ledgerPrefix) ||
			strings.HasPrefix(filtered[pos].Content, readPrefix)) {
		pos++
	}
	res := make([]model.ChatMessage, 0, len(filtered)+1)
	res = append(res, filtered[:pos]...)
	res = append(res, model.SystemMessage(text))
	res = append(res, filtered[pos:]...)
	return res
}
