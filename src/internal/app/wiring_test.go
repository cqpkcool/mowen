package app

import (
	"os"
	"strings"
	"testing"
)

// TestBuildWiresLoopStatusLockFixes 静态围栏：画布「运行中：只读」的两处修复必须真的被装配调用。
//
// 二者都是「实现了但没人调」最容易复发的形状——DAO 与引擎字段都在，行为却一点没变：
//   - ResetRunningToIdle：上次进程在 run 中途消失会留下永久 running，开机必须对账；
//   - NotifyLoopStatus：聊天主链路的 run 不经 web handler，没人替它发 agent_loops，
//     开着的画布弹窗就收不到解锁通知。
func TestBuildWiresLoopStatusLockFixes(t *testing.T) {
	raw, err := os.ReadFile("impl.go")
	if err != nil {
		t.Fatalf("读取 impl.go 失败: %v", err)
	}
	src := string(raw)
	for _, want := range []string{
		"ResetRunningToIdle()",
		"NotifyLoopStatus:",
		"common.EventAgentLoops",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("装配缺失：%s 未被调用/注入（画布只读锁的修复会静默失效）", want)
		}
	}
}
