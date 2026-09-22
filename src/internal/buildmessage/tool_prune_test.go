package buildmessage

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
)

// 本文件锁定 P0-2「旧工具输出 prune」的五条不变量。对齐 opencode compaction.ts::prune，
// 并针对本项目的对话形态做了关键修正：**轮次按 assistant 消息计数而非 user**
// （长任务通常只有开头一条 user，按 user 划分会让保护窗口覆盖全部历史、prune 完全失效）。

// pruneFixture 构造「1 条 user + n 个 assistant(tool_calls) → tool 结果」的循环历史。
// big=true 时工具结果足够大（触发清理阈值），false 时很小（不该被清理）。
func pruneFixture(rounds int, body string) []model.ChatMessage {
	ms := []model.ChatMessage{model.UserMessage("原始任务：跑测试并修复失败")}
	for i := 0; i < rounds; i++ {
		id := "call-" + string(rune('a'+i%26))
		ms = append(ms, model.AssistantMessage("", []model.ToolCall{{ID: id, Name: "run_terminal_cmd", Arguments: `{"command":"npm test"}`}}))
		ms = append(ms, model.ToolMessage(id, "run_terminal_cmd", body))
	}
	return ms
}

// toolContents 取出所有 role=tool 的正文（按出现顺序）。
func toolContents(ms []model.ChatMessage) []string {
	var out []string
	for _, m := range ms {
		if m.Role == model.RoleTool {
			out = append(out, m.Content)
		}
	}
	return out
}

func TestPrune_ProtectsRecentTwoTurns(t *testing.T) {
	body := strings.Repeat("输出内容填充", 400) // 4800 字符 > MinChars
	ms := pruneFixture(6, body)
	opt := PruneOption{ProtectRecentTurns: 2, MinChars: 1500, MinGainTokens: 1000, ProtectErrors: true}
	out, rep := PruneToolOutputs(ms, opt)

	if !rep.Done {
		t.Fatalf("大块重复输出应当被清理（收益远超门槛），rep=%+v", rep)
	}
	cts := toolContents(out)
	if len(cts) != 6 {
		t.Fatalf("prune 绝不能删消息，工具结果应仍为 6 条，got %d", len(cts))
	}
	// 最近 2 轮（第 5、6 个工具结果）一字未改
	for i := 4; i < 6; i++ {
		if cts[i] != body {
			t.Fatalf("最近 2 轮的工具结果必须完整保留，第 %d 条被改动：%.40q", i+1, cts[i])
		}
	}
	// 更早的应被替换为占位符
	if !strings.HasPrefix(cts[0], prunePlaceholderPrefix) {
		t.Fatalf("第 1 条（最早）应被清理，got %.40q", cts[0])
	}
}

func TestPrune_ProtectsErrorResults(t *testing.T) {
	ok := strings.Repeat("正常输出填充", 400)
	bad := strings.Repeat("正常输出填充", 400) + "\nFATAL: ECONNREFUSED 127.0.0.1:6379"
	// 前 4 轮含失败信号，后 4 轮正常（最近 2 轮受保护）
	ms := []model.ChatMessage{model.UserMessage("任务")}
	for i := 0; i < 8; i++ {
		id := "call-x" + string(rune('a'+i))
		ms = append(ms, model.AssistantMessage("", []model.ToolCall{{ID: id, Name: "run_terminal_cmd"}}))
		if i < 4 {
			ms = append(ms, model.ToolMessage(id, "run_terminal_cmd", bad))
		} else {
			ms = append(ms, model.ToolMessage(id, "run_terminal_cmd", ok))
		}
	}
	out, rep := PruneToolOutputs(ms, PruneOption{ProtectRecentTurns: 2, MinChars: 1500, MinGainTokens: 1000, ProtectErrors: true})
	if !rep.Done {
		t.Fatalf("应发生清理，rep=%+v", rep)
	}
	if rep.KeptErrors < 4 {
		t.Fatalf("含 FATAL 的结果必须被保护（清掉会让模型重蹈覆辙），KeptErrors=%d", rep.KeptErrors)
	}
	cts := toolContents(out)
	for i := 0; i < 4; i++ {
		if cts[i] != bad {
			t.Fatalf("第 %d 条含失败信号，不得清理", i+1)
		}
	}
	// 中间的正常大块（第 5、6 条）应被清理
	if !strings.HasPrefix(cts[4], prunePlaceholderPrefix) {
		t.Fatalf("第 5 条（正常大块、超出保护窗口）应被清理，got %.40q", cts[4])
	}
}

func TestPrune_BelowGainNoop(t *testing.T) {
	body := strings.Repeat("输出内容填充", 400)
	ms := pruneFixture(4, body)
	// 门槛设得极大 → 收益不足 → 必须整体不动，且返回同一底层数组（零副作用）
	opt := PruneOption{ProtectRecentTurns: 2, MinChars: 1500, MinGainTokens: 10_000_000}
	out, rep := PruneToolOutputs(ms, opt)
	if rep.Done {
		t.Fatalf("收益不足门槛时不得动手，rep=%+v", rep)
	}
	if len(out) != len(ms) {
		t.Fatalf("返回条数应不变")
	}
	for i := range ms {
		if out[i].Content != ms[i].Content {
			t.Fatalf("收益不足时不得改动任何内容，第 %d 条被改", i)
		}
	}
}

func TestPrune_ToolGroupAtomic(t *testing.T) {
	body := strings.Repeat("输出内容填充", 400)
	ms := pruneFixture(6, body)
	out, rep := PruneToolOutputs(ms, PruneOption{ProtectRecentTurns: 2, MinChars: 1500, MinGainTokens: 1000})
	if !rep.Done {
		t.Fatalf("应发生清理")
	}
	// assistant.tool_calls 与其 tool 结果必须仍严格成对：每个带 tool_calls 的 assistant
	// 之后紧跟的 tool 结果的 ToolCallID 必须能在其 tool_calls 里找到。
	open := map[string]bool{}
	for _, m := range out {
		if m.Role == model.RoleAssistant && len(m.ToolCalls) > 0 {
			for _, tc := range m.ToolCalls {
				open[tc.ID] = true
			}
			continue
		}
		if m.Role == model.RoleTool {
			if !open[m.ToolCallID] {
				t.Fatalf("工具组被拆散：tool 结果 %s 找不到对应的 assistant.tool_calls", m.ToolCallID)
			}
		}
	}
	if len(out) != len(ms) {
		t.Fatalf("prune 不得增删消息：%d → %d", len(ms), len(out))
	}
}

func TestPrune_PlaceholderHasParams(t *testing.T) {
	body := strings.Repeat("输出内容填充", 400)
	ms := pruneFixture(6, body)
	out, _ := PruneToolOutputs(ms, PruneOption{ProtectRecentTurns: 2, MinChars: 1500, MinGainTokens: 1000})
	ph := toolContents(out)[0]
	if !strings.Contains(ph, "重新调用该工具") {
		t.Fatalf("占位符必须告诉模型「怎么拿回原文」，got %.60q", ph)
	}
	if !strings.Contains(ph, `"command":"npm test"`) {
		t.Fatalf("占位符必须带参数预览（否则模型只能瞎猜参数重放），got %.120q", ph)
	}
	if !strings.Contains(ph, "原始") || !strings.Contains(ph, "行") {
		t.Fatalf("占位符必须回传原始规模（字符/行数），got %.120q", ph)
	}
}

// TestPrune_YoungSessionNoOp 轮次不足（任务很年轻）时整体保护，不得动手。
func TestPrune_YoungSessionNoOp(t *testing.T) {
	body := strings.Repeat("输出内容填充", 400)
	ms := pruneFixture(2, body) // 仅 2 轮，全在保护窗口内
	out, rep := PruneToolOutputs(ms, PruneOption{ProtectRecentTurns: 2, MinChars: 1500, MinGainTokens: 0})
	if rep.Done {
		t.Fatalf("保护窗口覆盖全部历史时不得清理，rep=%+v", rep)
	}
	for i := range ms {
		if out[i].Content != ms[i].Content {
			t.Fatalf("第 %d 条被改动", i)
		}
	}
}

// TestPrune_PlaceholderPointsAtRecallTool 占位符的取回指引必须**首选 recall_context**，
// 「重新调用原工具」只能作为退路出现。
//
// 原因：被清理的多是 npm test / git commit / write_file 这类不幂等调用——重放要么改动状态、
// 要么复现不出当时的输出；而原文在截断前已完整进了副仓，本来就无需重放。
func TestPrune_PlaceholderPointsAtRecallTool(t *testing.T) {
	body := strings.Repeat("输出内容填充", 400)
	ms := pruneFixture(6, body)
	out, _ := PruneToolOutputs(ms, PruneOption{ProtectRecentTurns: 2, MinChars: 1500, MinGainTokens: 1000})
	ph := toolContents(out)[0]

	// 逐行定位：主指引行必须**同时**给出工具名、寻址键和续读参数，缺一不可——
	// 只提工具名不给 call_id，模型仍然无从下手。
	var primary, fallback = -1, -1
	for i, line := range strings.Split(ph, "\n") {
		hasTool, hasID := strings.Contains(line, "recall_context"), strings.Contains(line, `call_id="call-a"`)
		switch {
		case hasTool && hasID:
			if primary < 0 {
				primary = i
			}
			for _, want := range []string{"不会重新执行", "offset_line"} {
				if !strings.Contains(line, want) {
					t.Fatalf("主指引行缺少 %q，got:\n%s", want, line)
				}
			}
		case strings.Contains(line, "重新调用该工具"):
			if !strings.Contains(line, "若没有 recall_context") {
				t.Fatalf("「重新调用」必须写成 recall_context 不可用时的退路（带前提），got:\n%s", line)
			}
			if fallback < 0 {
				fallback = i
			}
		}
	}
	if primary < 0 {
		t.Fatalf("占位符没有给出「recall_context + call_id」的主指引，got:\n%s", ph)
	}
	if fallback >= 0 && fallback < primary {
		t.Fatalf("退路排在主指引之前，模型会优先重跑命令（primary=%d fallback=%d）\n%s", primary, fallback, ph)
	}
}

// TestPrune_PlaceholderWithoutCallIDKeepsFallback 没有 ToolCallID（非工具链路的消息）时，
// 不能给出一个空 call_id 的召回指引（模型照着调必然查不到），必须退回原有指引。
func TestPrune_PlaceholderWithoutCallIDKeepsFallback(t *testing.T) {
	ms := []model.ChatMessage{model.UserMessage("任务")}
	for i := 0; i < 6; i++ {
		id := "" // 无 call id
		ms = append(ms, model.AssistantMessage("", []model.ToolCall{{ID: id, Name: "grep", Arguments: `{"pattern":"abc"}`}}))
		ms = append(ms, model.ToolMessage(id, "grep", strings.Repeat("匹配行内容填充", 400)))
	}
	out, rep := PruneToolOutputs(ms, PruneOption{ProtectRecentTurns: 2, MinChars: 1500, MinGainTokens: 1000})
	if !rep.Done {
		t.Fatalf("应发生清理，rep=%+v", rep)
	}
	ph := toolContents(out)[0]
	if strings.Contains(ph, `call_id=""`) {
		t.Fatalf("无 call id 时不得给出空的 call_id 指引，got:\n%s", ph)
	}
	if !strings.Contains(ph, "重新调用该工具") {
		t.Fatalf("无 call id 时必须保留「重新调用」这条退路，got:\n%s", ph)
	}
}

// TestPrune_SkipsSmallResults 小结果不清理（换占位符是净亏损）。
func TestPrune_SkipsSmallResults(t *testing.T) {
	ms := pruneFixture(6, "ok") // 2 字符
	out, rep := PruneToolOutputs(ms, PruneOption{ProtectRecentTurns: 2, MinChars: 1500, MinGainTokens: 0})
	if rep.Done {
		t.Fatalf("全部低于 MinChars 时不应清理，rep=%+v", rep)
	}
	if toolContents(out)[0] != "ok" {
		t.Fatalf("小结果应保持原样")
	}
}
