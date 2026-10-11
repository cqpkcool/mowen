package compaction

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/buildmessage"
	"github.com/mowen/mowen-go/src/internal/client/model"
)

// TestEstimateTokensSingleSource buildmessage.EstimateTokens 是全项目唯一的 token 估算口径
// （面板 / 压缩器 / sizeOfMessage 共用，见 docs/context-usage-display-fix.md R5）。
// 这里锁定它与默认估算器同一实现，防止二者再次分叉。
func TestEstimateTokensSingleSource(t *testing.T) {
	c := NewDefaultCompactor()
	s := strings.Repeat("a", 200) // 200 ASCII 字节
	if got, want := buildmessage.EstimateTokens(s), 50; got != want {
		t.Fatalf("buildmessage.EstimateTokens(200 ASCII) = %d, want %d", got, want)
	}
	if got, want := buildmessage.EstimateTokens(s), buildmessage.EstimateTokens(s); got != want {
		t.Fatalf("buildmessage.EstimateTokens 与 buildmessage.EstimateTokens 分叉: %d vs %d", got, want)
	}
	// 压缩器内部也走同一个估算器：单条 200 字节消息应估 50 token
	one := []model.ChatMessage{model.UserMessage(s)}
	if got, want := c.sizeOfMessage(one[0]), 50; got != want {
		t.Fatalf("sizeOfMessage 未复用 EstimateTokens: got %d, want %d", got, want)
	}
	// 中文 3 字节/字：3 个汉字 = 9 字节 → (9+3)/4 = 3
	if got, want := buildmessage.EstimateTokens("你好啊"), 3; got != want {
		t.Fatalf("buildmessage.EstimateTokens(3 汉字) = %d, want %d", got, want)
	}
	if got := buildmessage.EstimateTokens(""); got != 0 {
		t.Fatalf("空串应为 0，got %d", got)
	}
}

// TestCompactRespectsCharBudget 超出字符预算时必须压缩，并把压缩后体量写进 buildmessage.Report，
// 使 compression.Record 能拿到真实的 LastEstimatedChars（面板「实际发送」来源）。
func TestCompactRespectsCharBudget(t *testing.T) {
	var hist []model.ChatMessage
	for i := 0; i < 60; i++ {
		hist = append(hist, model.UserMessage(strings.Repeat("x", 500)))
		hist = append(hist, model.AssistantMessage(strings.Repeat("y", 500), nil))
	}
	req := buildmessage.Request{CharBudget: 8000, HeadProtect: 2, TailRatio: 20, ToolResultMax: 200}
	c := NewDefaultCompactor()
	out, rpt := c.Compact(hist, req)
	if !rpt.Truncated {
		t.Fatal("超出预算应触发压缩")
	}
	if len(out) >= len(hist) {
		t.Fatalf("压缩后条数应减少: %d -> %d", len(hist), len(out))
	}
	if rpt.EstimatedChars <= 0 {
		t.Fatalf("buildmessage.Report 应给出压缩后体量，got %d", rpt.EstimatedChars)
	}
	if rpt.EstimatedChars > req.CharBudget*2 {
		t.Fatalf("压缩后体量应逼近预算，got %d（预算 %d）", rpt.EstimatedChars, req.CharBudget)
	}
}

// TestCompactTokenBudgetMode token 预算模式下按 token 口径截断（与面板分母同单位）。
func TestCompactTokenBudgetMode(t *testing.T) {
	var hist []model.ChatMessage
	for i := 0; i < 40; i++ {
		hist = append(hist, model.UserMessage(strings.Repeat("x", 400)))
	}
	req := buildmessage.Request{CharBudget: 0, TokenBudget: 500, HeadProtect: 2, TailRatio: 20, ToolResultMax: 200}
	c := NewDefaultCompactor()
	_, rpt := c.Compact(hist, req)
	if !rpt.Truncated {
		t.Fatal("超出 token 预算应触发压缩")
	}
}

// countingSizer 返回一个「按元素访问量计数」的尺寸闭包：enforceBudget 的复杂度上界用例要用它
// 区分「每删一条就全量重扫」与「算一次总量再逐条扣除」——两者结果完全相同，只有访问量不同。
func countingSizer(sizeOf func(model.ChatMessage) int) (func([]model.ChatMessage) int, *int) {
	visits := 0
	return func(ms []model.ChatMessage) int {
		visits += len(ms)
		s := 0
		for _, m := range ms {
			s += sizeOf(m)
		}
		return s
	}, &visits
}

// TestEnforceBudgetScanIsLinear 兜底丢弃不得随会话规模退化为二次方。
//
// 这条测的是复杂度而非结果：改前（循环条件里写 size(assembled)）与改后产出**逐条相同**，
// 所以任何只看输出的用例都判不出回归 —— 只有访问量能区分。
// 1000 组工具消息、预算只够留几条：二次方实现访问量在 10^6 量级，线性实现在 10^4 量级。
//
// 两个子用例分别对应函数里的**两个**丢弃循环，缺一不可（本条曾只覆盖第二个）：
//   - tail 全是工具组 ⇒ countTail 把整段都算进保护区 ⇒ midEnd == keepFrom ⇒ 第一个循环一步不跑，只有第二段生效；
//   - 末尾补一条普通 user ⇒ 保护区长度 0 ⇒ 第一个循环（中段最旧侧）才是干活的那一段。
//
// 只测前者的后果不是"少测一段"，而是**那段一旦退回全量重扫，这条围栏照样绿** ——
// D-3 就是这样被记成已修、而线上千条级历史仍在二次方的。
func TestEnforceBudgetScanIsLinear(t *testing.T) {
	const groups = 1000
	sizeOf := func(m model.ChatMessage) int { return 10 }

	for _, tc := range []struct {
		name    string
		tailUse bool // 末尾是否补一条普通 user（决定第一个循环跑不跑）
	}{
		{"尾部全工具组：只有第二段丢弃", false},
		{"保护区为空：第一段丢弃承担全部工作", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ms := []model.ChatMessage{
				model.UserMessage("task"),
				model.SystemMessage("[历史摘要] prior"),
			}
			for i := 0; i < groups; i++ {
				ms = append(ms, model.AssistantMessage("", []model.ToolCall{{ID: "c", Name: "run", Arguments: "{}"}}))
				ms = append(ms, model.ToolMessage("c", "run", "result"))
			}
			if tc.tailUse {
				ms = append(ms, model.UserMessage("最新的一句话"))
			}
			n := len(ms)

			size, visits := countingSizer(sizeOf)
			budget := 200
			out := enforceBudget(ms, 2, budget, size)

			// 上界：初始全量扫一次(n) + 每条被删消息各算一次单元素规模(≤n) ⇒ 2n 量级；
			// 留 6n 的余量给保护区与工具组回看。二次方实现是 n²/2 = 5×10^5，远超此界。
			if limit := 6 * n; *visits > limit {
				t.Fatalf("兜底丢弃的规模访问量随消息数超线性：visits=%d limit=%d（n=%d）—— 退回「每删一条全量重扫」了", *visits, limit, n)
			}
			if size(out) > budget {
				t.Fatalf("丢弃后仍超预算：%d > %d", size(out), budget)
			}
			// 结果口径不变：工具组仍原子（opener 与其结果同进同出）。
			for i, m := range out {
				if m.Role == model.RoleTool {
					if i == 0 || !out[i-1].HasToolCalls() {
						t.Fatalf("第 %d 条 tool 结果前面没有它对应的 assistant：工具组被拆散", i)
					}
				}
			}
		})
	}
}
