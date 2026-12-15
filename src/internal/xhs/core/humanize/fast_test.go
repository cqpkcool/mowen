package humanize

import (
	"context"
	"testing"
	"time"
)

// 极速模式必须真正压缩拟人延迟，否则批删又退回 ~10s/条。
func TestFastModeCompressesDelay(t *testing.T) {
	// 基线：正常模式一次 AfterClick 延迟至少 150ms。
	start := time.Now()
	Delay(context.Background(), AfterClick)
	normal := time.Since(start)
	if normal < 100*time.Millisecond {
		t.Fatalf("正常模式延迟异常短：%v（基线失效）", normal)
	}

	exit := EnterFastMode()
	start = time.Now()
	Delay(context.Background(), AfterClick)
	fast := time.Since(start)
	exit()
	if fast > 100*time.Millisecond {
		t.Fatalf("极速模式延迟未压缩：%v（应约 %v）", fast, fastDelayMs)
	}
}

// 引用计数：嵌套开启后退出一次仍在极速模式，全部退出才复位。
func TestFastModeRefCount(t *testing.T) {
	exit1 := EnterFastMode()
	exit2 := EnterFastMode()
	exit1()
	if !isFast() {
		t.Fatal("还有一层未退出，不该复位")
	}
	exit2()
	if isFast() {
		t.Fatal("全部退出后应复位")
	}
	// 重复退出不应把计数减成负数
	exit1()
	exit2()
	if isFast() {
		t.Fatal("重复退出导致引用计数异常")
	}
}
