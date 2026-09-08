package buildmessage

import (
	"strings"
	"testing"

	"github.com/mowen/mowen-go/src/internal/client/model"
)

// TestEstimateTokensSingleSource EstimateTokens 是全项目唯一的 token 估算口径
// （面板 / 压缩器 / sizeOfMessage 共用，见 docs/context-usage-display-fix.md R5）。
// 这里锁定它与默认估算器同一实现，防止二者再次分叉。
func TestEstimateTokensSingleSource(t *testing.T) {
	c := NewDefaultCompactor()
	s := strings.Repeat("a", 200) // 200 ASCII 字节
	if got, want := EstimateTokens(s), 50; got != want {
		t.Fatalf("EstimateTokens(200 ASCII) = %d, want %d", got, want)
	}
	if got, want := defaultTokenEstimator(s), EstimateTokens(s); got != want {
		t.Fatalf("defaultTokenEstimator 与 EstimateTokens 分叉: %d vs %d", got, want)
	}
	// 压缩器内部也走同一个估算器：单条 200 字节消息应估 50 token
	one := []model.ChatMessage{model.UserMessage(s)}
	if got, want := c.sizeOfMessage(one[0]), 50; got != want {
		t.Fatalf("sizeOfMessage 未复用 EstimateTokens: got %d, want %d", got, want)
	}
	// 中文 3 字节/字：3 个汉字 = 9 字节 → (9+3)/4 = 3
	if got, want := EstimateTokens("你好啊"), 3; got != want {
		t.Fatalf("EstimateTokens(3 汉字) = %d, want %d", got, want)
	}
	if got := EstimateTokens(""); got != 0 {
		t.Fatalf("空串应为 0，got %d", got)
	}
}

// TestCompactRespectsCharBudget 超出字符预算时必须压缩，并把压缩后体量写进 Report，
// 使 compression.Record 能拿到真实的 LastEstimatedChars（面板「实际发送」来源）。
func TestCompactRespectsCharBudget(t *testing.T) {
	var hist []model.ChatMessage
	for i := 0; i < 60; i++ {
		hist = append(hist, model.UserMessage(strings.Repeat("x", 500)))
		hist = append(hist, model.AssistantMessage(strings.Repeat("y", 500), nil))
	}
	req := Request{CharBudget: 8000, HeadProtect: 2, TailRatio: 20, ToolResultMax: 200}
	c := NewDefaultCompactor()
	out, rpt := c.Compact(hist, req)
	if !rpt.Truncated {
		t.Fatal("超出预算应触发压缩")
	}
	if len(out) >= len(hist) {
		t.Fatalf("压缩后条数应减少: %d -> %d", len(hist), len(out))
	}
	if rpt.EstimatedChars <= 0 {
		t.Fatalf("Report 应给出压缩后体量，got %d", rpt.EstimatedChars)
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
	req := Request{CharBudget: 0, TokenBudget: 500, HeadProtect: 2, TailRatio: 20, ToolResultMax: 200}
	c := NewDefaultCompactor()
	_, rpt := c.Compact(hist, req)
	if !rpt.Truncated {
		t.Fatal("超出 token 预算应触发压缩")
	}
}
