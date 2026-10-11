package config

import (
	"testing"

	"github.com/mowen/mowen-go/src/internal/jsonx"
)

// 微信自动回复的 worker 级覆盖：merged 配置按「前端 getter 名」键覆盖，缺失回落全局默认。
// 这是「worker 编辑窗运行参数 + 点启动」生效链路的配置读取侧（发起侧在 WorkerWechatHandler）。
func TestMergedConfigWechatOverrides(t *testing.T) {
	base := NewAiManagementConfig(t.TempDir())
	ov := jsonx.NewObject().
		Put("weChatEnabled", true).
		Put("weChatMode", "windows").
		Put("weChatPollIntervalMs", 1500).
		Put("weChatDryRun", true).
		Put("weChatMaxHistory", 5).
		Put("weChatAutoSend", false).
		Put("weChatTargetWorkerId", "w-target")
	m := NewMergedConfig(base, ov)

	if !m.WeChatEnabled() {
		t.Error("weChatEnabled 覆盖应生效")
	}
	if m.WeChatMode() != "windows" {
		t.Errorf("weChatMode 覆盖应生效，实际 %q", m.WeChatMode())
	}
	if m.WeChatPollIntervalMs() != 1500 {
		t.Errorf("weChatPollIntervalMs 覆盖应生效，实际 %d", m.WeChatPollIntervalMs())
	}
	if !m.WeChatDryRun() {
		t.Error("weChatDryRun 覆盖应生效")
	}
	if m.WeChatMaxHistory() != 5 {
		t.Errorf("weChatMaxHistory 覆盖应生效，实际 %d", m.WeChatMaxHistory())
	}
	if m.WeChatAutoSend() {
		t.Error("weChatAutoSend=false 覆盖应生效")
	}
	if m.WeChatTargetWorkerId() != "w-target" {
		t.Errorf("weChatTargetWorkerId 覆盖应生效，实际 %q", m.WeChatTargetWorkerId())
	}

	// 空覆盖（一键继承全局）：全部回落 base 默认
	inh := NewMergedConfig(base, jsonx.NewObject())
	if inh.WeChatEnabled() {
		t.Error("空覆盖时 weChatEnabled 应回落全局默认 false")
	}
	if inh.WeChatMode() != base.WeChatMode() {
		t.Errorf("空覆盖时 weChatMode 应回落全局，实际 %q", inh.WeChatMode())
	}
	if inh.WeChatPollIntervalMs() != base.WeChatPollIntervalMs() {
		t.Errorf("空覆盖时 weChatPollIntervalMs 应回落全局，实际 %d", inh.WeChatPollIntervalMs())
	}
	if inh.WeChatTargetWorkerId() != base.WeChatTargetWorkerId() {
		t.Errorf("空覆盖时 weChatTargetWorkerId 应回落全局，实际 %q", inh.WeChatTargetWorkerId())
	}
}

// 历史脏值兼容：早期前端把 string 类型字段落到 number 分支，空值经 Number("")=0 落库成数字 0，
// 导致 targetWorkerId="0" 去触发不存在的 worker（每轮 FK 约束失败、用户只看到「没回复」）。
// merged 读取侧必须把 0 / "0" / "false" 一律视作未配置。
func TestMergedConfigWeChatTargetIgnoresLegacyZero(t *testing.T) {
	base := NewAiManagementConfig(t.TempDir())
	for _, raw := range []any{0, "0", "false", "  ", ""} {
		ov := jsonx.NewObject().Put("weChatTargetWorkerId", raw)
		m := NewMergedConfig(base, ov)
		if got := m.WeChatTargetWorkerId(); got != "" {
			t.Errorf("脏值 %#v 应视作未配置，实际 %q", raw, got)
		}
	}
	// 正常 worker id 必须原样透传
	ov := jsonx.NewObject().Put("weChatTargetWorkerId", "w-abc123")
	if got := NewMergedConfig(base, ov).WeChatTargetWorkerId(); got != "w-abc123" {
		t.Errorf("正常 worker id 应透传，实际 %q", got)
	}
}
