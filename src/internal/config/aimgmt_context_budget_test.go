package config

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// TestContextTokenBudget_DerivesFromWindow P0-1（2026-09-11 修正）：
// 未显式配置 tokenBudget 时，压缩预算必须按**模型上下文窗口**推导（maxTokens × 0.85），
// 而不是旧的 charBudget/4。
//
// 历史坑：charBudget=48000 → 48000/4 = 12000，仅为 128k 窗口的 8%。上下文一越过
// 「预算 × 0.85」就被压一次，而每次压缩都是「模型失忆 → 把刚产出的交付物从头重建 →
// 上下文暴涨 → 再次压缩」死循环的扳机。
func TestContextTokenBudget_DerivesFromWindow(t *testing.T) {
	c := NewAiManagementConfig(t.TempDir())
	window := c.ContextMaxTokens()
	if window <= 0 {
		t.Fatalf("ContextMaxTokens 应 > 0，got %d", window)
	}
	want := int(float64(window) * 0.85)
	if got := c.ContextTokenBudget(); got != want {
		t.Fatalf("tokenBudget 应按窗口 %d × 0.85 = %d 推导，got %d", window, want, got)
	}
	// 显式反例：绝不能退回 charBudget/4（旧错误行为）
	if got := c.ContextCharBudget() / 4; c.ContextTokenBudget() == got {
		t.Fatalf("tokenBudget 不应再等于 charBudget/4(%d)", got)
	}
}

// TestContextTokenBudget_ExplicitOverrideWins 显式配置的 tokenBudget 优先级最高。
func TestContextTokenBudget_ExplicitOverrideWins(t *testing.T) {
	c := NewAiManagementConfig(t.TempDir())
	// 通过 merged 覆盖模拟 worker 级显式配置
	m := NewMergedConfig(c, jsonx.NewObject().Put("contextTokenBudget", 12345))
	if got := m.ContextTokenBudget(); got != 12345 {
		t.Fatalf("显式 contextTokenBudget 应优先，got %d", got)
	}
}

// TestContextTokenBudget_RespectsSmallWindow P0-1 的关键安全属性：
// 小窗口模型（32k）必须自动得到小预算，不能被 128k 的默认值撑爆。
// 这正是「按窗口推导」优于「在 properties 里硬编码 108800」的原因。
func TestContextTokenBudget_RespectsSmallWindow(t *testing.T) {
	base := NewAiManagementConfig(t.TempDir())
	m := NewMergedConfig(base, jsonx.NewObject().Put("contextMaxTokens", 32000))
	want := int(32000 * 0.85)
	if got := m.ContextTokenBudget(); got != want {
		t.Fatalf("32k 窗口模型的预算应为 %d，got %d", want, got)
	}
}

// TestContextCompactTriggerPercentDefault 判据收敛后，「要不要压」只剩这一条：默认 0.85，
// 且节点/worker 级覆盖必须真的改得到它（曾经的四个闸一并退出配置，见 aimgmt_drift_test 的 2b）。
func TestContextCompactTriggerPercentDefault(t *testing.T) {
	c := NewAiManagementConfig(t.TempDir())
	if got := c.ContextCompactTriggerPercent(); got != 0.85 {
		t.Fatalf("ContextCompactTriggerPercent 默认应为 0.85，got %v", got)
	}
	m := NewMergedConfig(c, jsonx.NewObject().Put("contextCompactTriggerPercent", 0.6))
	if got := m.ContextCompactTriggerPercent(); got != 0.6 {
		t.Fatalf("覆盖应改到触发阈值，got %v", got)
	}
}
