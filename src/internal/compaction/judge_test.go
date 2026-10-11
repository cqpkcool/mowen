package compaction

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/config"
	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 本文件钉压缩**判据层**本身（decide 是纯函数，ModelStep 自动路径与画布节点共用它）。
//
// 判据只有一条：est > 预算 × 触发比例。这里逐格钉住「闸不再存在」——每一格的 est 都刻意选在
// 旧实现会因冷却/定期/规模下限而拒绝动手的位置，改回去任何一道闸都会有一格变红。

func thresholdParams(budget int, percent float64) Params {
	return Params{tokenBudget: budget, triggerPercent: percent}
}

func TestDecide_OnlyThreshold(t *testing.T) {
	cases := []struct {
		name        string
		p           Params
		est         int
		mode        string
		wantAct     bool
		wantBlocked string
		wantThold   int
	}{
		{
			name: "预算内不动手", p: thresholdParams(1000, 0.85), est: 800,
			mode: ModeAuto, wantBlocked: BlockedNotDue, wantThold: 850,
		},
		{
			// 边界：等于阈值不算越线。少一个等号就是「每轮都在临界点反复空转」的开关。
			name: "恰好等于阈值不动手", p: thresholdParams(1000, 0.85), est: 850,
			mode: ModeAuto, wantBlocked: BlockedNotDue, wantThold: 850,
		},
		{
			name: "刚越过阈值一个 token 就压", p: thresholdParams(1000, 0.85), est: 851,
			mode: ModeAuto, wantAct: true, wantThold: 850,
		},
		{
			// 截图那一格的真实数字：水位 131%（89178/68000）却报「未压缩（cooldown）」。
			name: "131%水位必压", p: thresholdParams(68000, 0.85), est: 89178,
			mode: ModeAuto, wantAct: true, wantThold: 57800,
		},
		{
			// 规模下限（min_compactable_tokens）已退出：几十条消息的小会话，越线照样压。
			name: "小会话越线也压", p: thresholdParams(100, 0.85), est: 90,
			mode: ModeAuto, wantAct: true, wantThold: 85,
		},
		{
			name: "未越线时 force 明确要压", p: thresholdParams(1_000_000, 0.85), est: 10,
			mode: ModeForce, wantAct: true, wantThold: 850000,
		},
		{
			// 预算<=0 不是「一道闸」，而是「没有阈值可比」：任何模式下都不动，且报得清楚。
			name: "无预算时 auto 不动", p: thresholdParams(0, 0.85), est: 99999,
			mode: ModeAuto, wantBlocked: BlockedBudgetOff,
		},
		{
			name: "无预算时 force 也不动", p: thresholdParams(0, 0.85), est: 99999,
			mode: ModeForce, wantBlocked: BlockedBudgetOff,
		},
		{
			name: "配置缺失（参数为零值）等同关闭", p: Params{}, est: 1,
			mode: ModeAuto, wantBlocked: BlockedBudgetOff,
		},
	}
	for _, c := range cases {
		d := decide(c.p, c.est, c.mode)
		if d.Actionable != c.wantAct {
			t.Fatalf("%s：Actionable 应为 %v，实际 %v（Blocked=%s）", c.name, c.wantAct, d.Actionable, d.Blocked)
		}
		if d.Blocked != c.wantBlocked {
			t.Fatalf("%s：Blocked 应为 %q，实际 %q", c.name, c.wantBlocked, d.Blocked)
		}
		if d.Threshold != c.wantThold {
			t.Fatalf("%s：阈值应为 %d，实际 %d", c.name, c.wantThold, d.Threshold)
		}
		// 动手与「未动手的原因」互斥：报出来的原因必须是「因为没压才需要解释」。
		if d.Actionable && d.Blocked != "" {
			t.Fatalf("%s：动手了却还带 Blocked=%s", c.name, d.Blocked)
		}
	}
}

// TestParamsFromConfigFeedsDecide 参数快照 → 判据的接线：注入的配置（节点覆盖合并后的 ConfigService）
// 必须一路走到阈值算术里。曾经的病灶是「面板改了指纹、代码仍读全局」，这条就是那条病灶的显影剂。
func TestParamsFromConfigFeedsDecide(t *testing.T) {
	if got := ParamsFromConfig(nil).TokenBudget(); got != 0 {
		t.Fatalf("nil 配置应等效关闭，got TokenBudget=%d", got)
	}
	base := config.NewAiManagementConfig(t.TempDir())
	patch := jsonx.NewObject().Put("contextTokenBudget", 4000).Put("contextCompactTriggerPercent", 0.5)
	p := ParamsFromConfig(config.NewMergedConfig(base, patch))
	if p.TokenBudget() != 4000 || p.Effective().ContextCompactTriggerPercent != 0.5 {
		t.Fatalf("注入配置未进到参数快照：budget=%d percent=%v", p.TokenBudget(), p.Effective().ContextCompactTriggerPercent)
	}
	d := decide(p, 2100, ModeAuto)
	if d.Threshold != 2000 || !d.Actionable {
		t.Fatalf("阈值应按 4000×0.5=2000 计算、est 2100 应动手，实际 Threshold=%d Actionable=%v", d.Threshold, d.Actionable)
	}
}

// TestReasonOf 触发原因只剩两种：越过阈值，或画布明确按下（force）。
// periodic / overBudget+periodic 随定期压缩一起退出——面板与落库都按这两个字面断言。
func TestReasonOf(t *testing.T) {
	if got := reasonOf(true); got != "overBudget" {
		t.Fatalf("越线的原因应为 overBudget，got %q", got)
	}
	if got := reasonOf(false); got != "manual" {
		t.Fatalf("未越线（只有 force 能到这里）应为 manual，got %q", got)
	}
}
