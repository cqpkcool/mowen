//go:build windows

package wechat

import (
	"strings"
	"testing"
)

// TestScreenUsableSessionGuard 锁屏/远程桌面断连时虚拟屏幕会塌到 640x480，
// 此时读屏仍然正常但键盘鼠标注入全部失效 —— 必须在 Status 里拦下来（见 screenUsable 注释）。
// 这里锁住判据本身，避免以后有人把阈值改丢。
func TestScreenUsableSessionGuard(t *testing.T) {
	cases := []struct {
		cx, cy int
		want   bool
	}{
		{1707, 1067, true}, // 正常桌面（150% 缩放下的逻辑尺寸）
		{2560, 1600, true}, // 正常桌面（100% 缩放的物理尺寸）
		{800, 600, true},   // 刚好在阈值上：仍算可用
		{640, 480, false},  // 会话断连/无显示器的固定特征
		{0, 0, false},      // 取不到屏幕指标
		{1024, 480, false}, // 单边塌了也要拦
	}
	for _, c := range cases {
		ok, why := screenUsable(c.cx, c.cy)
		if ok != c.want {
			t.Errorf("screenUsable(%d,%d) = %v, want %v (why=%q)", c.cx, c.cy, ok, c.want, why)
			continue
		}
		if !ok && !strings.Contains(why, "桌面会话不可交互") {
			t.Errorf("screenUsable(%d,%d) 未给出可诊断的原因: %q", c.cx, c.cy, why)
		}
	}
}
