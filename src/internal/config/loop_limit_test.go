package config

import "testing"

// TestLoopLimits_48hDefaults 锁定「48 小时长任务」默认配置：
// ai.loop.timeLimitMs 默认 172800000ms（48h），ai.loop.maxModelCalls 默认 5000。
// 这两个值同时是 engine.Params 的兜底来源（app/impl.go 读取后注入引擎）。
func TestLoopLimits_48hDefaults(t *testing.T) {
	c := NewAiManagementConfig(t.TempDir())

	const wantMs = int64(48 * 60 * 60 * 1000)
	if got := c.LoopTimeLimitMs(); got != wantMs {
		t.Fatalf("LoopTimeLimitMs 应为 48h(%d ms)，got %d", wantMs, got)
	}
	if got := c.LoopMaxModelCalls(); got != 5000 {
		t.Fatalf("LoopMaxModelCalls 应为 5000，got %d", got)
	}
	// 用户可改上限不超过 7 天（schema max），但默认即 48h。
	if got := c.MaxLoopRounds(); got != 2000 {
		t.Fatalf("MaxLoopRounds 默认应为 2000（48h 长任务放宽），got %d", got)
	}
}

// TestMergedConfig_LoopLimitsPassthrough 验证 mergedConfig 回落基类 48h 默认。
func TestMergedConfig_LoopLimitsPassthrough(t *testing.T) {
	base := NewAiManagementConfig(t.TempDir())
	m := NewMergedConfig(base, nil)
	if m.LoopTimeLimitMs() != 48*60*60*1000 {
		t.Fatalf("merged LoopTimeLimitMs 应回落 48h，got %d", m.LoopTimeLimitMs())
	}
	if m.LoopMaxModelCalls() != 5000 {
		t.Fatalf("merged LoopMaxModelCalls 应回落 5000，got %d", m.LoopMaxModelCalls())
	}
}
